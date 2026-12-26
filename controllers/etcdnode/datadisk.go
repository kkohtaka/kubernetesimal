/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_pvc "github.com/kkohtaka/kubernetesimal/k8s/pvc"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// newDataDiskName returns the name of the PersistentVolumeClaim of the data disk of a member, data-<member>
// (ETCD-172).
func newDataDiskName(obj client.Object) string {
	return "data-" + newPeerServiceName(obj)
}

// reconcileDataDisk creates the PersistentVolumeClaim of the data disk of a member whose spec asks for one, and returns
// a reference to it, or nothing when the spec asks for none (ETCD-172). The claim is created once and never updated.
// A claim of that name that the member does not control is a NotOwnedError (ETCD-102), which keeps the virtual machine
// from being created.
//
// A member that has started keeps its data on the claim, so a claim of such a member that is gone is not created
// again: an empty disk would hold none of its data. reconcileDataDisk then returns a RequeueError with a delay of one
// minute, which keeps the virtual machine from being created (ETCD-177).
func reconcileDataDisk(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*corev1.LocalObjectReference, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileDataDisk")
	defer span.End()

	if spec.DataDisk == nil {
		return nil, nil
	}
	name := newDataDiskName(obj)
	var existing corev1.PersistentVolumeClaim
	err := c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &existing)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get PersistentVolumeClaim %s: %w", name, err)
	}
	if apierrors.IsNotFound(err) {
		started, err := memberStarted(ctx, c, etcd, obj, spec, status)
		if err != nil {
			return nil, err
		}
		if started {
			log.FromContext(ctx).Info("The claim of the data disk of an etcd member that has started is gone, and "+
				"is not created again, since a new disk would not hold the data of the member.", "claim", name)
			return nil, errors.NewRequeueError("waiting for the claim of the data disk of an etcd member that has " +
				"started, which is gone").WithDelay(time.Minute)
		}
	}
	claim, err := k8s_pvc.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		name,
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_pvc.WithDisk(spec.DataDisk.Size, spec.DataDisk.StorageClassName),
	)
	if err != nil {
		return nil, err
	}
	return &corev1.LocalObjectReference{Name: claim.Name}, nil
}

// finalizeDataDisk deletes the PersistentVolumeClaim of the data disk of a member, and returns a RequeueError until it
// is gone (ETCD-179, ETCD-180). It runs after the virtual machine is gone, so that no Pod uses the claim any more.
//
// The claim is looked up by its name, whether or not the status names it, and with reader, which reads from the API
// server rather than the cache, for the reason that finalizeVirtualMachineInstance gives. A claim of that name that the
// member does not control is not the operator's (ETCD-104). It is left as it is, and counts as gone.
func finalizeDataDisk(
	ctx context.Context,
	reader client.Reader,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeDataDisk")
	defer span.End()

	name := newDataDiskName(obj)
	logger := log.FromContext(ctx).WithValues(
		"object", name,
		"resource", "PersistentVolumeClaim",
	)

	var claim corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &claim); err != nil {
		if !apierrors.IsNotFound(err) {
			return status, fmt.Errorf("unable to get PersistentVolumeClaim %s: %w", name, err)
		}
		if status.DataDiskRef != nil {
			logger.Info("PersistentVolumeClaim was finalized.")
		}
		status.DataDiskRef = nil
		return status, nil
	}
	if !metav1.IsControlledBy(&claim, obj) {
		status.DataDiskRef = nil
		logger.Info("PersistentVolumeClaim is not owned by the operator, and is left as it is.")
		return status, nil
	}
	if claim.DeletionTimestamp.IsZero() {
		if err := c.Delete(ctx, &claim); err != nil && !apierrors.IsNotFound(err) {
			return status, fmt.Errorf("unable to delete PersistentVolumeClaim %s: %w", name, err)
		}
		logger.Info("The object has started to be deleted.")
	}
	return status, errors.NewRequeueError("waiting for an object deleted").WithDelay(5 * time.Second)
}
