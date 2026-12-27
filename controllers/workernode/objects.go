/*
MIT License

Copyright (c) 2022 Kazumasa Kohtaka

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
*/

package workernode

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/internal/guest"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_vmi "github.com/kkohtaka/kubernetesimal/k8s/vmi"
)

const (
	// sshPort is the port of the SSH server of a node.
	sshPort = 22
	// userDataKey is the key of the Secret of the cloud-init data that KubeVirt reads.
	userDataKey = "userdata"
)

// userDataName returns the name of the Secret of the cloud-init data of a node.
func userDataName(node client.Object) string {
	return node.GetName() + "-userdata"
}

// hostKeyName returns the name of the Secret of the SSH host key of a node (NP-087).
func hostKeyName(node client.Object) string {
	return node.GetName() + "-ssh-host-keypair"
}

// getAuthorizedKey returns the public key of the SSH key pair of the node pool of a node. It is used only while the
// NodePool object controls its Secret.
func getAuthorizedKey(
	ctx context.Context,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
) (string, error) {
	var pool kubernetesimalv1alpha1.NodePool
	if err := c.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: node.Labels[nodepool.PoolLabel]}, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			return "", errors.NewRequeueError("waiting for the NodePool of the node").Wrap(err)
		}
		return "", fmt.Errorf("unable to get the NodePool of the node: %w", err)
	}
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: node.Spec.SSHPublicKeyRef.Name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", errors.NewRequeueError("waiting for the SSH key pair of the node pool").Wrap(err)
		}
		return "", fmt.Errorf("unable to get the SSH key pair of the node pool: %w", err)
	}
	if err := k8s_object.CheckOwned("Secret", &secret, &pool); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(secret.Data[node.Spec.SSHPublicKeyRef.Key])), nil
}

// reconcileUserData creates the Secret of the cloud-init data of a node unless it exists, and returns its name. The
// cloud-config sets the host name to the name of the node (NP-080), creates the login user (NP-086), and installs the
// host key (NP-087).
func reconcileUserData(
	ctx context.Context,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
	hostKey *guest.HostKey,
) (string, error) {
	authorizedKey, err := getAuthorizedKey(ctx, c, node)
	if err != nil {
		return "", err
	}
	config := guest.CloudConfig{
		Hostname:       node.Name,
		LoginUser:      guest.LoginUser,
		AuthorizedKeys: []string{authorizedKey},
	}
	if hostKey != nil {
		config.HostPrivateKey = string(hostKey.PrivateKey)
		config.HostPublicKey = strings.TrimSpace(string(hostKey.PublicKey))
	}
	cloudConfig, err := guest.RenderCloudConfig(&config)
	if err != nil {
		return "", err
	}
	secret, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		node,
		c,
		userDataName(node),
		node.Namespace,
		k8s_object.WithOwner(node, c.Scheme()),
		k8s_secret.WithDataWithKey(userDataKey, cloudConfig),
	)
	if err != nil {
		return "", err
	}
	return secret.Name, nil
}

// reconcileVirtualMachineInstance creates the VirtualMachineInstance of a node unless it exists, and returns its name.
// It boots from the containerDisk of the boot image (NP-010), or from a copy of its PersistentVolumeClaim (NP-011).
func reconcileVirtualMachineInstance(
	ctx context.Context,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
	userData string,
) (string, error) {
	// The schema of a boot image sets exactly one of its sources.
	var bootVolume k8s_object.ObjectOption
	if disk := node.Spec.BootImage.ContainerDisk; disk != nil {
		bootVolume = k8s_vmi.WithContainerDiskVolumeSource(disk.Image)
	} else {
		bootVolume = k8s_vmi.WithEphemeralVolumeSource(node.Spec.BootImage.PersistentVolumeClaim.Name)
	}
	_, vmi, err := k8s_vmi.CreateOnlyIfNotExist(
		ctx,
		node,
		c,
		node.Name,
		node.Namespace,
		k8s_object.WithLabel("app.kubernetes.io/name", "virtualmachineinstance"),
		k8s_object.WithLabel("app.kubernetes.io/instance", node.Name),
		k8s_object.WithLabel("app.kubernetes.io/part-of", node.Labels[nodepool.PoolLabel]),
		k8s_object.WithOwner(node, c.Scheme()),
		bootVolume,
		k8s_vmi.WithUserDataSecret(&corev1.LocalObjectReference{Name: userData}),
		k8s_vmi.WithReadinessTCPProbe(&corev1.TCPSocketAction{Port: intstr.FromInt(sshPort)}),
	)
	if err != nil {
		return "", err
	}
	return vmi.Name, nil
}

// finalizeMachine deletes the VirtualMachineInstance of a node, and returns a RequeueError until it is gone. A
// VirtualMachineInstance of the expected name that the node does not control is left as it is (NP-134). It is read
// with reader, from the API server rather than the cache, so that a virtual machine that the reconcile before created
// is not left behind.
func finalizeMachine(
	ctx context.Context,
	reader client.Reader,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
) error {
	var vmi kubevirtv1.VirtualMachineInstance
	vmiGone, err := deleteIfControlled(ctx, reader, c, node, node.Name, &vmi)
	if err != nil {
		return err
	}
	if !vmiGone {
		return errors.NewRequeueError("waiting for the VirtualMachineInstance to be deleted").WithDelay(5 * time.Second)
	}
	return nil
}

// finalizeSecrets deletes the Secrets of a node. A Secret of an expected name that the node does not control is left
// as it is (NP-134).
func finalizeSecrets(
	ctx context.Context,
	reader client.Reader,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
) error {
	for _, name := range []string{userDataName(node), hostKeyName(node)} {
		if _, err := deleteIfControlled(ctx, reader, c, node, name, &corev1.Secret{}); err != nil {
			return err
		}
	}
	return nil
}

// deleteIfControlled deletes the object of a name unless it is gone, is being deleted, or is not controlled by the
// node. It reports whether the object is gone or not the node's.
func deleteIfControlled(
	ctx context.Context,
	reader client.Reader,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
	name string,
	obj client.Object,
) (bool, error) {
	if err := reader.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: name}, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, fmt.Errorf("unable to get %s: %w", name, err)
	}
	if !metav1.IsControlledBy(obj, node) {
		log.FromContext(ctx).Info("An object of an expected name is not owned by the operator, and is left as it is.",
			"name", name)
		return true, nil
	}
	if obj.GetDeletionTimestamp().IsZero() {
		if err := c.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("unable to delete %s: %w", name, err)
		}
	}
	return false, nil
}
