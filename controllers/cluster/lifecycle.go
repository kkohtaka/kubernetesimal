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

package cluster

import (
	"context"
	"errors"
	"fmt"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controller/lastreport"
)

// readInitialization reads status.initialization of a Cluster object from the API server, and takes a field that
// it says is true into status. The cache may hold a Cluster object from before the write of the status that recorded
// a child as created, and a lost child would then be created again.
func (r *Reconciler) readInitialization(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	status *kubernetesimalv1alpha1.ClusterStatus,
) error {
	var stored kubernetesimalv1alpha1.Cluster
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(cluster), &stored); err != nil {
		return fmt.Errorf("unable to read the Cluster object: %w", err)
	}
	storedEtcd, storedControlPlane := created(stored.Status.Initialization)
	etcd, controlPlane := created(status.Initialization)
	status.Initialization = initializationOf(status.Initialization,
		&expected{state: stateIf(storedEtcd || etcd)}, &expected{state: stateIf(storedControlPlane || controlPlane)})
	return nil
}

// stateIf returns childOwned for true, which initializationOf records as created, and childMissing otherwise.
func stateIf(created bool) childState {
	if created {
		return childOwned
	}
	return childMissing
}

// recordLoss records a Warning event for a Cluster object when its Etcd or ControlPlane object becomes lost
// (CLUSTER-063). The note names the object and not how it is lost, so that one loss is one event while the object
// goes from being deleted to gone. The status that was read already reports the loss when the reason of Available
// is the one of the loss, and then no event is recorded again, such as after a restart of the operator.
func (r *Reconciler) recordLoss(
	record *lastreport.Record,
	cluster *kubernetesimalv1alpha1.Cluster,
	eventReason, conditionReason string,
	e *expected,
	created bool,
) {
	message := ""
	if lostMessage(e, created, false) != "" {
		message = fmt.Sprintf("The %s object %s is lost.", e.kind, e.object.GetName())
	}
	read := ""
	if condition := meta.FindStatusCondition(cluster.Status.Conditions,
		kubernetesimalv1alpha1.ClusterConditionTypeAvailable); condition != nil && condition.Reason == conditionReason {
		read = message
	}
	record.Warn(r.Recorder, cluster, eventReason, "Reconcile", read, message)
}

// finalize is the round of a Cluster object that is being deleted and has the finalizer (CLUSTER-090 to
// CLUSTER-095). It reads the children from the API server, requests the deletion of every child that the Cluster
// object owns and that is not being deleted yet, the ControlPlane object first, then the Etcd object, then the
// NodePool objects, each with an ordinary delete and the UID that was read as a precondition, and removes the
// finalizer once no owned child is left. It creates and writes no child, and an object that the Cluster object does
// not own is neither deleted nor waited for. It returns the status to apply while a child is left, and nil once the
// finalizer is removed. A delete that failed fails the round, so that it is tried again with backoff (CLUSTER-120).
func (r *Reconciler) finalize(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
) (*kubernetesimalv1alpha1.ClusterStatus, error) {
	owned, err := r.ownedChildren(ctx, cluster)
	if err != nil {
		return nil, err
	}
	failedDeletes := map[client.Object]error{}
	for _, obj := range owned.inDeletionOrder() {
		if obj.GetDeletionTimestamp().IsZero() {
			if err := r.deleteChild(ctx, cluster, obj); err != nil {
				failedDeletes[obj] = err
			}
		}
	}
	// A deletion that is rejected is reported with an event, in the order of CLUSTER-130, and Ready stays as
	// CLUSTER-092 says (CLUSTER-132). It does not fail the round, which is tried again after rejectionDelay.
	var errs []error
	for _, obj := range owned.inReportOrder() {
		if err, ok := failedDeletes[obj]; ok {
			errs = append(errs, err)
		}
	}
	report, failures := r.report(ctx, cluster, errs, nil)
	if len(failures) == 0 && report != nil {
		failures = append(failures, controllererrors.NewRequeueError("waiting for a deletion of a child that the "+
			"API server rejects to be accepted").WithDelay(rejectionDelay))
	}
	left, err := r.ownedChildren(ctx, cluster)
	if err != nil {
		return nil, errors.Join(append(failures, err)...)
	}
	if left.empty() && len(errs) == 0 {
		if err := finalizer.UnsetFinalizer(ctx, r.Client, cluster); err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("unable to remove the finalizer: %w", err)
		}
		log.FromContext(ctx).Info("Removed the finalizer of the Cluster object, whose children are gone.")
		return nil, nil
	}

	status := cluster.Status.DeepCopy()
	etcd, controlPlane := left.expected(cluster)
	status.Initialization = initializationOf(status.Initialization, etcd, controlPlane)
	etcdCreated, controlPlaneCreated := created(status.Initialization)
	setStatus(status, cluster.Generation, children{
		etcd: etcd, controlPlane: controlPlane,
		etcdCreated: etcdCreated, controlPlaneCreated: controlPlaneCreated,
		deleting: true, left: left.names(), etcdVersion: cluster.Spec.Etcd.Version, version: cluster.Spec.Version,
		etcdReplicas: etcdReplicasOf(cluster),
	})
	// The watch of the children starts the next round when one of them is gone.
	return status, errors.Join(failures...)
}

// ownedSet is the children that a Cluster object owns, as they were read.
type ownedSet struct {
	etcd         *kubernetesimalv1alpha1.Etcd
	controlPlane *kubernetesimalv1alpha1.ControlPlane
	pools        []*kubernetesimalv1alpha1.NodePool
}

// ownedChildren reads, from the API server, the Etcd and the ControlPlane object of a Cluster object and the NodePool
// objects of its namespace, and returns those that the Cluster object owns.
func (r *Reconciler) ownedChildren(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) (*ownedSet, error) {
	set := &ownedSet{}
	etcd := Etcd(cluster)
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(etcd), etcd); err == nil {
		if metav1.IsControlledBy(etcd, cluster) {
			set.etcd = etcd
		}
	} else if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the Etcd %s: %w", etcd.Name, err)
	}
	controlPlane := ControlPlane(cluster)
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(controlPlane), controlPlane); err == nil {
		if metav1.IsControlledBy(controlPlane, cluster) {
			set.controlPlane = controlPlane
		}
	} else if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the ControlPlane %s: %w", controlPlane.Name, err)
	}
	var pools kubernetesimalv1alpha1.NodePoolList
	if err := r.APIReader.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
		return nil, fmt.Errorf("unable to list NodePools: %w", err)
	}
	for i := range pools.Items {
		if metav1.IsControlledBy(&pools.Items[i], cluster) {
			set.pools = append(set.pools, &pools.Items[i])
		}
	}
	sort.Slice(set.pools, func(i, j int) bool { return set.pools[i].Name < set.pools[j].Name })
	return set, nil
}

// inDeletionOrder returns the children in the order in which their deletion is requested: the ControlPlane object
// no later than a node pool (CLUSTER-091), so that the node pools find their control plane being deleted and remove
// their nodes without a drain (NP-111).
func (s *ownedSet) inDeletionOrder() []client.Object {
	var objects []client.Object
	if s.controlPlane != nil {
		objects = append(objects, s.controlPlane)
	}
	if s.etcd != nil {
		objects = append(objects, s.etcd)
	}
	for _, pool := range s.pools {
		objects = append(objects, pool)
	}
	return objects
}

// inReportOrder returns the children in the order of CLUSTER-130: the Etcd object, the ControlPlane object, and the
// NodePool objects in the byte order of their names.
func (s *ownedSet) inReportOrder() []client.Object {
	var objects []client.Object
	if s.etcd != nil {
		objects = append(objects, s.etcd)
	}
	if s.controlPlane != nil {
		objects = append(objects, s.controlPlane)
	}
	for _, pool := range s.pools {
		objects = append(objects, pool)
	}
	return objects
}

func (s *ownedSet) empty() bool {
	return s.etcd == nil && s.controlPlane == nil && len(s.pools) == 0
}

// names returns the children as "<kind> <name>", the Etcd object, the ControlPlane object, and the NodePool objects
// in the byte order of their names.
func (s *ownedSet) names() []string {
	var names []string
	if s.etcd != nil {
		names = append(names, "Etcd "+s.etcd.Name)
	}
	if s.controlPlane != nil {
		names = append(names, "ControlPlane "+s.controlPlane.Name)
	}
	for _, pool := range s.pools {
		names = append(names, "NodePool "+pool.Name)
	}
	return names
}

// expected returns the Etcd and the ControlPlane object of the set as the status functions take them.
func (s *ownedSet) expected(cluster *kubernetesimalv1alpha1.Cluster) (*expected, *expected) {
	etcd := &expected{kind: "Etcd", object: Etcd(cluster), state: childMissing}
	if s.etcd != nil {
		etcd.state, etcd.existing = childOwned, s.etcd
	}
	controlPlane := &expected{kind: "ControlPlane", object: ControlPlane(cluster), state: childMissing}
	if s.controlPlane != nil {
		controlPlane.state, controlPlane.existing = childOwned, s.controlPlane
	}
	return etcd, controlPlane
}

// deleteChild deletes a child that the Cluster object owns with an ordinary delete and the UID that was read as a
// precondition, so that an object that took its place since it was read is not deleted (CLUSTER-095). A child that
// is gone is no error. A deletion that the API server rejects is returned as a *rejectedError.
func (r *Reconciler) deleteChild(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, obj client.Object) error {
	uid := obj.GetUID()
	kind := kindName(obj)
	err := r.send(clusterOwner(cluster), operationDelete, kind, obj.GetName(), operationDelete+" "+string(uid), "",
		obj.GetGeneration(), func() error { return r.Delete(ctx, obj, client.Preconditions{UID: &uid}) })
	if err != nil {
		var rejection *rejectedError
		switch {
		case errors.As(err, &rejection):
			return failed(operationDelete, kind, obj.GetName(), err)
		case apierrors.IsNotFound(err):
			return nil
		case apierrors.IsConflict(err):
			return controllererrors.NewRequeueError(
				fmt.Sprintf("the %T %s was replaced since it was read", obj, obj.GetName()))
		}
		return fmt.Errorf("unable to delete the %T %s: %w", obj, obj.GetName(), err)
	}
	log.FromContext(ctx).Info("Requested the deletion of a child of the Cluster object.", "name", obj.GetName())
	return nil
}

// kindName returns the kind of a child of a Cluster object.
func kindName(obj client.Object) string {
	switch obj.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		return "Etcd"
	case *kubernetesimalv1alpha1.ControlPlane:
		return "ControlPlane"
	}
	return "NodePool"
}
