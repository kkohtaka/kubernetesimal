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

package etcdnode

import (
	"context"
	"embed"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/internal/guest"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_vmi "github.com/kkohtaka/kubernetesimal/k8s/vmi"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

var (
	//go:embed templates/*.tmpl
	cloudConfigTemplates embed.FS
)

// defaultEtcdVersion is the etcd version of a member whose spec names none.
const defaultEtcdVersion = "3.5.1"

const (
	// loginUser is the user that the cloud-config of a member creates, and that the operator logs in as (ETCD-120).
	loginUser = guest.LoginUser
	// earlierLoginUser is the default user of the images that the versions before the login user supported, which
	// they logged in as. The operator logs in to their members as that user (ETCD-124).
	earlierLoginUser = "fedora"

	// loginUserAnnotation records on the user data Secret of a member the user that its cloud-config sets up. A
	// user data Secret without it was created by a version before the login user.
	loginUserAnnotation = "kubernetesimal.kkohtaka.org/login-user"
)

func newUserDataName(obj client.Object) string {
	return "userdata-" + obj.GetName()
}

func newVirtualMachineInstanceName(obj client.Object) string {
	return obj.GetName()
}

func reconcileUserData(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (*corev1.LocalObjectReference, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileUserData")
	defer span.End()

	secrets, err := getUserDataSecrets(ctx, c, obj, spec)
	if err != nil {
		return nil, err
	}

	// The host key comes before the user data that holds it (ETCD-090).
	hostKey, err := reconcileHostKey(ctx, c, scheme, obj)
	if err != nil {
		return nil, err
	}
	var hostPrivateKey, hostPublicKey string
	if hostKey != nil {
		hostPrivateKey = string(hostKey.PrivateKey)
		hostPublicKey = strings.TrimSpace(string(hostKey.PublicKey))
	}

	// The cloud-config holds nothing of etcd: everything for etcd reaches the guest over SSH, once the member has an
	// address (ETCD-137, ETCD-140).
	cloudInit, err := guest.RenderCloudConfig(&guest.CloudConfig{
		LoginUser:      loginUser,
		LoginPassword:  secrets.loginPassword,
		AuthorizedKeys: []string{strings.TrimSpace(string(secrets.publicKey))},
		HostPrivateKey: hostPrivateKey,
		HostPublicKey:  hostPublicKey,
	})
	if err != nil {
		return nil, err
	}

	if secret, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newUserDataName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_object.WithAnnotation(loginUserAnnotation, loginUser),
		k8s_secret.WithDataWithKey("userdata", cloudInit),
	); err != nil {
		return nil, fmt.Errorf("unable to create Secret: %w", err)
	} else {
		return &corev1.LocalObjectReference{
			Name: secret.Name,
		}, nil
	}
}

// getLoginUser returns the user that the operator logs in as to the virtual machine of a member: the one that the
// user data Secret of the member records, or the user of the versions before the login user, for a member that one of
// them created. A user data Secret that the operator does not own is not read.
func getLoginUser(ctx context.Context, c client.Client, obj client.Object) (string, error) {
	var userData corev1.Secret
	if err := c.Get(
		ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: newUserDataName(obj)}, &userData,
	); err != nil {
		return "", err
	}
	if err := k8s_object.CheckOwned("Secret", &userData, obj); err != nil {
		return "", err
	}
	if user, ok := userData.Annotations[loginUserAnnotation]; ok && user != "" {
		return user, nil
	}
	return earlierLoginUser, nil
}

// userDataSecrets holds the values that the user data takes from Secrets.
type userDataSecrets struct {
	publicKey     []byte
	loginPassword string
}

// getUserDataSecrets reads the values that the user data takes from Secrets.
func getUserDataSecrets(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (userDataSecrets, error) {
	publicKey, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		&spec.SSHPublicKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return userDataSecrets{}, errors.NewRequeueError("waiting for an SSH public key prepared").Wrap(err)
		}
		return userDataSecrets{}, fmt.Errorf("unable to get an SSH public key: %w", err)
	}

	var loginPassword string
	if spec.LoginPasswordSecretKeySelector != nil {
		if v, err := k8s_secret.GetValueFromSecretKeySelector(
			ctx,
			c,
			obj.GetNamespace(),
			spec.LoginPasswordSecretKeySelector,
		); err != nil {
			if apierrors.IsNotFound(err) {
				return userDataSecrets{}, errors.NewRequeueError("waiting for a login password prepared").Wrap(err)
			}
			return userDataSecrets{}, fmt.Errorf("unable to get a login password: %w", err)
		} else {
			loginPassword = string(v)
		}
	}

	return userDataSecrets{
		publicKey:     publicKey,
		loginPassword: loginPassword,
	}, nil
}

// reconcileVirtualMachineInstance creates the VirtualMachineInstance of a member, unless it exists, and returns a
// reference to it and the instance. An instance of a member with a data disk that has stopped is deleted, and a
// RequeueError is returned until it is gone (ETCD-174).
func reconcileVirtualMachineInstance(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*corev1.LocalObjectReference, *kubevirtv1.VirtualMachineInstance, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileVirtualMachineInstance")
	defer span.End()

	opts := []k8s_object.ObjectOption{
		k8s_object.WithLabel("app.kubernetes.io/name", "virtualmachineinstance"),
		k8s_object.WithLabel("app.kubernetes.io/instance", newVirtualMachineInstanceName(obj)),
		k8s_object.WithLabel("app.kubernetes.io/part-of", "etcd"),
		k8s_object.WithOwner(obj, scheme),
		bootVolumeSource(spec),
		k8s_vmi.WithUserDataSecret(status.UserDataRef),
		k8s_vmi.WithReadinessTCPProbe(&corev1.TCPSocketAction{
			Port: intstr.FromInt(serviceContainerPortSSH),
		}),
	}
	if status.DataDiskRef != nil {
		// The data disk comes after the boot disk and the cloud-init data, and the guest finds it by its serial
		// number (ETCD-172).
		opts = append(opts, k8s_vmi.WithDataDisk(status.DataDiskRef.Name))
	}
	if spec.VirtualMachine != nil {
		// A member of the default size gets the VirtualMachineInstance of earlier versions, field for field
		// (ETCD-226, ETCD-227). The VirtualMachineInstance is never updated, so a member keeps its size (ETCD-228).
		size := spec.VirtualMachine.Size()
		opts = append(opts,
			k8s_vmi.WithMemory(*resource.NewQuantity(size.Memory, resource.BinarySI)),
			k8s_vmi.WithCPUs(size.CPUs),
		)
	}
	_, vmi, err := k8s_vmi.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newVirtualMachineInstanceName(obj),
		obj.GetNamespace(),
		opts...,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to create VirtualMachineInstance: %w", err)
	}
	ref := &corev1.LocalObjectReference{Name: vmi.Name}
	if spec.DataDisk != nil && (vmi.Status.Phase == kubevirtv1.Failed || vmi.Status.Phase == kubevirtv1.Succeeded) {
		// KubeVirt never starts a VirtualMachineInstance that has stopped again. A member with a data disk comes back
		// in a new one, which the watch of the instance creates once this one is gone (ETCD-174).
		if vmi.DeletionTimestamp.IsZero() {
			if err := c.Delete(ctx, vmi, client.Preconditions{UID: &vmi.UID}); err != nil && !apierrors.IsNotFound(err) {
				return ref, nil, fmt.Errorf("unable to delete VirtualMachineInstance %s: %w", vmi.Name, err)
			}
			log.FromContext(ctx).Info("A VirtualMachineInstance of an etcd member with a data disk has stopped, and "+
				"was deleted so that the member comes back in a new one.", "object", vmi.Name, "phase", vmi.Status.Phase)
		}
		return ref, nil, errors.NewRequeueError("waiting for a VirtualMachineInstance that has stopped to be gone").
			WithDelay(5 * time.Second)
	}
	return ref, vmi, nil
}

// bootVolumeSource returns the boot volume of the virtual machine of an EtcdNode: the containerDisk of the spec when it
// names one, and else a copy of the PersistentVolumeClaim of the spec.
func bootVolumeSource(spec *kubernetesimalv1alpha1.EtcdNodeSpec) k8s_object.ObjectOption {
	if spec.ContainerDiskImage != "" {
		return k8s_vmi.WithContainerDiskVolumeSource(spec.ContainerDiskImage)
	}
	return k8s_vmi.WithEphemeralVolumeSource(spec.ImagePersistentVolumeClaimRef.Name)
}

// finalizeVirtualMachineInstance deletes the VirtualMachineInstance of an EtcdNode, and returns a RequeueError until it
// is gone.
//
// The machine is looked up by its name, whether or not the status names it, and with reader, which reads from the API
// server rather than the cache. The reconcile before this one may have created the machine just before the EtcdNode
// was deleted, and the cache may have seen neither the machine nor the status that names it. Going by them would let
// the EtcdNode go and leave the machine behind.
//
// A machine of that name that the EtcdNode does not control is not the operator's (ETCD-104). It is left as it is, and
// counts as gone.
func finalizeVirtualMachineInstance(
	ctx context.Context,
	reader client.Reader,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeVirtualMachineInstance")
	defer span.End()

	name := newVirtualMachineInstanceName(obj)
	logger := log.FromContext(ctx).WithValues(
		"object", name,
		"resource", "VirtualMachineInstance",
	)

	var vmi kubevirtv1.VirtualMachineInstance
	if err := reader.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &vmi); err != nil {
		if !apierrors.IsNotFound(err) {
			return status, fmt.Errorf("unable to get VirtualMachineInstance %s: %w", name, err)
		}
		status.VirtualMachineInstanceRef = nil
		logger.Info("VirtualMachineInstance was finalized.")
		return status, nil
	}
	if !metav1.IsControlledBy(&vmi, obj) {
		status.VirtualMachineInstanceRef = nil
		logger.Info("VirtualMachineInstance is not owned by the operator, and is left as it is.")
		return status, nil
	}
	if vmi.DeletionTimestamp.IsZero() {
		if err := c.Delete(ctx, &vmi); err != nil && !apierrors.IsNotFound(err) {
			return status, fmt.Errorf("unable to delete VirtualMachineInstance %s: %w", name, err)
		}
		logger.Info("The object has started to be deleted.")
	}
	return status, errors.NewRequeueError("waiting for an object deleted").WithDelay(5 * time.Second)
}
