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

package nodepool

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/intconv"
)

// deletionDelay is how long the controller waits before it looks again at the nodes of a node pool that is being
// deleted. The watch of the WorkerNode objects usually brings it back sooner.
const deletionDelay = 5 * time.Second

// IsPoolDeleted reports whether the NodePool object of a name in a namespace is being deleted or is gone. It reads with
// reader, which should read from the API server, so that a deletion that has just started is seen.
func IsPoolDeleted(ctx context.Context, reader client.Reader, namespace, name string) (bool, error) {
	var pool kubernetesimalv1alpha1.NodePool
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, fmt.Errorf("unable to get the NodePool %s/%s: %w", namespace, name, err)
	}
	return !pool.DeletionTimestamp.IsZero(), nil
}

// reconcileDeletion removes a node pool whose NodePool object is being deleted (NP-110). It deletes the
// WorkerNodeDeployment, the WorkerNodeSets, and the WorkerNode objects of the pool all at once, so that the nodes are
// drained at the same time, each in the finalizer of its WorkerNode, and waits until no WorkerNode is left, that is,
// until the virtual machines of all of the nodes are gone. Then it deletes the Secret of the SSH key pair, unless the
// operator does not own it (NP-134), and lets the NodePool object go. Meanwhile it keeps the status up to date,
// with the conditions Ready and BootImageUpToDate (NP-121, NP-050).
func (r *Reconciler) reconcileDeletion(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
) (*kubernetesimalv1alpha1.NodePoolStatus, error) {
	status := pool.Status.DeepCopy()
	cp, cpState, err := GetControlPlane(ctx, r.Client, pool.Namespace, pool.Spec.ControlPlaneRef.Name)
	if err != nil {
		return status, err
	}
	claimFound, err := r.bootImageClaimExists(ctx, pool)
	if err != nil {
		return status, err
	}
	counts, err := r.countNodes(ctx, pool)
	if err != nil {
		return status, err
	}
	status.Replicas = intconv.ClampToInt32(counts.active)
	status.ReadyReplicas = intconv.ClampToInt32(counts.ready)
	setReady(status, pool, cp, cpState, counts)
	setBootImageUpToDate(status, pool, claimFound, counts)

	left, err := r.deleteInternalObjects(ctx, pool)
	if err != nil {
		return status, err
	}
	if left > 0 {
		return status, controllererrors.NewRequeueError("waiting for the nodes of the node pool to be removed").
			WithDelay(deletionDelay)
	}
	if err := finalizer.FinalizeObject(
		ctx, r.Client, pool, pool.Namespace, SSHKeyPairName(pool), &corev1.Secret{},
	); err != nil {
		return status, err
	}
	if err := finalizer.UnsetFinalizer(ctx, r.Client, pool); err != nil && !apierrors.IsNotFound(err) {
		return status, fmt.Errorf("unable to unset finalizer: %w", err)
	}
	log.FromContext(ctx).Info("The node pool was deleted.")
	return status, nil
}

// deleteInternalObjects starts the deletion of the WorkerNodeDeployment, the WorkerNodeSets, and the WorkerNode objects
// of a node pool, in that order, so that none of them creates another, and returns how many of them are left. Only the
// operator creates objects of these kinds, which carry the label of the pool.
func (r *Reconciler) deleteInternalObjects(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (int, error) {
	inPool := []client.ListOption{client.InNamespace(pool.Namespace), client.MatchingLabels{PoolLabel: pool.Name}}
	var deployments kubernetesimalv1alpha1.WorkerNodeDeploymentList
	if err := r.List(ctx, &deployments, inPool...); err != nil {
		return 0, fmt.Errorf("unable to list WorkerNodeDeployments: %w", err)
	}
	var sets kubernetesimalv1alpha1.WorkerNodeSetList
	if err := r.List(ctx, &sets, inPool...); err != nil {
		return 0, fmt.Errorf("unable to list WorkerNodeSets: %w", err)
	}
	var nodes kubernetesimalv1alpha1.WorkerNodeList
	if err := r.List(ctx, &nodes, inPool...); err != nil {
		return 0, fmt.Errorf("unable to list WorkerNodes: %w", err)
	}
	var objects []client.Object
	for i := range deployments.Items {
		objects = append(objects, &deployments.Items[i])
	}
	for i := range sets.Items {
		objects = append(objects, &sets.Items[i])
	}
	for i := range nodes.Items {
		objects = append(objects, &nodes.Items[i])
	}
	for _, obj := range objects {
		if !obj.GetDeletionTimestamp().IsZero() {
			continue
		}
		if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return 0, fmt.Errorf("unable to delete %s: %w", obj.GetName(), err)
		}
	}
	return len(objects), nil
}
