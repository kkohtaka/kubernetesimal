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

package etcd

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	k8s_etcdnodedeployment "github.com/kkohtaka/kubernetesimal/k8s/etcdnodedeployment"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// etcdNodeSetHistoryLimit is the number of EtcdNodeSets of replaced members that an EtcdNodeDeployment keeps. The
// operator never rolls back to an old EtcdNodeSet, so the one that is kept serves only to show what the members were
// before the latest replacement.
const etcdNodeSetHistoryLimit int32 = 1

func newEtcdNodeDeploymentName(e client.Object) string {
	return e.GetName()
}

func newEtcdNodeTemplateSpecLabels(e client.Object) map[string]string {
	return membership.Labels(e.GetName())
}

func reconcileEtcdNodeDeployment(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	e client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdNodeDeployment, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEtcdNodeDeployment")
	defer span.End()

	template := kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels: newEtcdNodeTemplateSpecLabels(e),
		},
		Spec: kubernetesimalv1alpha1.EtcdNodeSpec{
			Version:                        spec.VersionOrDefault(),
			ImagePersistentVolumeClaimRef:  corev1.LocalObjectReference{Name: spec.ImageClaimName()},
			ContainerDiskImage:             spec.ContainerDiskImage(),
			LoginPasswordSecretKeySelector: spec.LoginPasswordSecretKeySelector,
			CACertificateRef:               *status.CACertificateRef,
			CAPrivateKeyRef:                *status.CAPrivateKeyRef,
			ClientCertificateRef:           *status.ClientCertificateRef,
			ClientPrivateKeyRef:            *status.ClientPrivateKeyRef,
			SSHPrivateKeyRef:               *status.SSHPrivateKeyRef,
			SSHPublicKeyRef:                *status.SSHPublicKeyRef,
			ServiceRef:                     *status.ServiceRef,
			DataDisk:                       spec.DataDisk.DeepCopy(),
			// The size only when it is not the default size, in one form, so that the template of an object without
			// spec.virtualMachine is the one that an earlier version wrote (ETCD-232), and the default size written
			// out, or the same size written another way, makes no new EtcdNodeSet (ETCD-227).
			VirtualMachine: spec.VirtualMachine.Size().VirtualMachine(),
		},
	}

	// Create a single-node cluster before it becomes ready once, with its first member, and grow it to spec.replicas
	// afterwards. Whether the member is the first one is said outside the template, so that the template, and with it
	// the EtcdNodeSet and its first member, stays the same when the cluster becomes ready (ETCD-028). A change of the
	// spec before then is applied like any other, and the first member is replaced by one that is built from the
	// changed spec (ETCD-064).
	replicas, asFirstNode := spec.ReplicasOrDefault(), false
	if !status.HasBecomeReady() {
		replicas, asFirstNode = 1, true
	}

	if _, deployment, err := k8s_etcdnodedeployment.Reconcile(
		ctx,
		e,
		c,
		newEtcdNodeDeploymentName(e),
		e.GetNamespace(),
		k8s_object.WithOwner(e, scheme),
		k8s_etcdnodedeployment.WithReplicas(replicas),
		k8s_etcdnodedeployment.WithAsFirstNode(asFirstNode),
		k8s_etcdnodedeployment.WithTemplate(&template),
		k8s_etcdnodedeployment.WithRevisionHistoryLimit(ptr.To(etcdNodeSetHistoryLimit)),
	); err != nil {
		return nil, fmt.Errorf("unable to reconcile EtcdNodeDeployment: %w", err)
	} else {
		return deployment, nil
	}
}

// keptEtcdNodeDeploymentReadyReplicas returns the ready replicas of the EtcdNodeDeployment of an Etcd object without a
// boot image, which the operator leaves as it is (ETCD-213), or zero when the object has none.
func keptEtcdNodeDeploymentReadyReplicas(ctx context.Context, c client.Client, e client.Object) (int32, error) {
	var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
	key := client.ObjectKey{Namespace: e.GetNamespace(), Name: newEtcdNodeDeploymentName(e)}
	if err := c.Get(ctx, key, &deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("unable to get EtcdNodeDeployment: %w", err)
	}
	return deployment.Status.ReadyReplicas, nil
}

// finalizeEtcdNodeDeployments scales the members of an Etcd object to zero, waits until no EtcdNode of the object is
// left, and then deletes its EtcdNodeDeployment. An EtcdNode whose Etcd object is being deleted does not ask its member
// to leave the cluster, and is gone once its virtual machine is.
func finalizeEtcdNodeDeployments(
	ctx context.Context,
	c client.Client,
	e client.Object,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeEtcdNodeDeployments")
	defer span.End()

	if _, _, err := k8s_etcdnodedeployment.Update(
		ctx,
		e,
		c,
		newEtcdNodeDeploymentName(e),
		e.GetNamespace(),
		k8s_etcdnodedeployment.WithReplicas(0),
	); err != nil && !apierrors.IsNotFound(err) && k8s_object.AsNotOwned(err) == nil {
		return fmt.Errorf("unable to scale EtcdNodeDeployment to zero: %w", err)
	}

	nodes, err := getComponentEtcdNodes(ctx, c, e)
	if err != nil {
		return err
	}
	if len(nodes) > 0 {
		return errors.NewRequeueError("waiting for the EtcdNodes to be deleted").WithDelay(5 * time.Second)
	}

	return finalizer.FinalizeObject(
		ctx,
		c,
		e,
		e.GetNamespace(),
		newEtcdNodeDeploymentName(e),
		&kubernetesimalv1alpha1.EtcdNodeDeployment{},
	)
}
