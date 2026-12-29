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

// Package cluster holds the controller of Cluster objects, docs/specs/cluster/spec.md. It creates the Etcd, the
// ControlPlane, and the NodePool objects of a cluster, keeps them as the Cluster object describes them, deletes the
// NodePool objects of removed entries, and reports an object with the name of a child that the Cluster object does
// not own. Each layer then does what its own specification says: this controller reaches nothing but the
// API server of the management cluster.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/conditions"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/lastreport"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// ReconcilerFieldManager is the field manager under which the controller creates and writes the children of a
// Cluster object and writes its status.
const ReconcilerFieldManager = "kubernetesimal-cluster-reconciler"

// conflictDelay is how long the controller waits before it looks again at a Cluster object while an object with an
// expected name is not owned. The deletion of such an object also starts a reconciliation, through a watch.
const conflictDelay = 30 * time.Second

// Reconciler reconciles a Cluster object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// Recorder records the events of Cluster objects. Nil records none.
	Recorder events.EventRecorder

	// nameConflicts holds, for each Cluster object, the conflict that the last event was recorded for.
	nameConflicts lastreport.Record
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters/status,verbs=patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch;create;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch;create;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=nodepools,verbs=get;list;watch;create;patch;delete
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("cluster", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var cluster kubernetesimalv1alpha1.Cluster
	if err := r.Get(ctx, req.NamespacedName, &cluster); err != nil {
		if apierrors.IsNotFound(err) {
			r.nameConflicts.Forget(req.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	// Nothing is created for a Cluster object that is being deleted. The garbage collector deletes its children
	// through their owner references.
	if !cluster.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	status, err := r.doReconcile(ctx, &cluster)
	r.recordNameConflict(&cluster, status)
	// The status is written also when a child could not be written, so that a conflict is reported meanwhile. A status
	// that could not be written fails the reconciliation, so that it is retried with backoff.
	err = controllererrors.WithStatusError(err, r.applyStatus(ctx, &cluster, status))
	if err != nil {
		if controllererrors.ShouldRequeue(err) {
			logger.V(2).Info("Reconciliation will be requeued.", "reason", err)
			return ctrl.Result{RequeueAfter: controllererrors.GetDelay(err)}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// childState is what the controller found under the name of a child.
type childState int

const (
	// childMissing is a child that does not exist.
	childMissing childState = iota
	// childOwned is a child that exists and is owned by the Cluster object.
	childOwned
	// childNotOwned is an object with the name of a child that the Cluster object does not own.
	childNotOwned
)

// expected is a child of a Cluster object as the controller builds it, the kind to name it by, what was found under
// its name, and the object found there.
type expected struct {
	kind     string
	object   client.Object
	state    childState
	existing client.Object
}

func (r *Reconciler) doReconcile(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
) (*kubernetesimalv1alpha1.ClusterStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()

	status := cluster.Status.DeepCopy()

	etcd := &expected{kind: "Etcd", object: Etcd(cluster)}
	controlPlane := &expected{kind: "ControlPlane", object: ControlPlane(cluster)}
	all := []*expected{etcd, controlPlane}
	for i := range cluster.Spec.NodePools {
		all = append(all, &expected{kind: "NodePool", object: NodePool(cluster, &cluster.Spec.NodePools[i])})
	}

	// Every expected name is looked at first, so that the condition NameConflict names the first object that is not
	// owned, in the order of CLUSTER-102, whichever child the controller can create.
	conflict := ""
	for _, e := range all {
		if err := r.find(ctx, cluster, e); err != nil {
			return status, err
		}
		if e.state == childNotOwned && conflict == "" {
			conflict = (&k8s_object.NotOwnedError{
				Kind: e.kind, Namespace: cluster.Namespace, Name: e.object.GetName(),
			}).Error()
		}
	}
	setNameConflict(status, cluster.Generation, conflict)

	// A child is created only while the child that it names is owned by the Cluster object: the ControlPlane object
	// names the Etcd object, and a NodePool object the ControlPlane object (CLUSTER-101). An owned child is written
	// when it differs from the Cluster object (CLUSTER-030, CLUSTER-040), unless it is being deleted: a NodePool object
	// of an entry that was added again is created only after the old one is gone (CLUSTER-034). A failure to write one
	// child does not keep the controller from writing the others (CLUSTER-120).
	var errs []error
	write := func(e *expected) {
		var err error
		switch {
		case e.state == childMissing:
			err = r.create(ctx, cluster, e)
		case e.state == childOwned && e.existing.GetDeletionTimestamp().IsZero():
			err = r.update(ctx, e)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	write(etcd)
	if etcd.state == childOwned {
		write(controlPlane)
	}
	if controlPlane.state == childOwned {
		for _, e := range all[2:] {
			write(e)
		}
	}
	if err := r.deleteRemovedPools(ctx, cluster); err != nil {
		errs = append(errs, err)
	}
	// The conditions are set from what the round read and wrote, also when a child could not be written. Without the
	// list of the NodePool objects, a removed pool could not be told from none, and they are left as they are.
	var pools kubernetesimalv1alpha1.NodePoolList
	if err := r.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
		errs = append(errs, fmt.Errorf("unable to list NodePools: %w", err))
	} else {
		setStatus(status, cluster.Generation, children{
			etcd: etcd, controlPlane: controlPlane, pools: all[2:], removed: removedPools(cluster, pools.Items),
		})
	}

	if err := errors.Join(errs...); err != nil {
		return status, err
	}
	if conflict != "" {
		return status, controllererrors.NewRequeueError("waiting for an object that the Cluster object does not own " +
			"to be gone").WithDelay(conflictDelay)
	}
	return status, nil
}

// find reads the object under the name of a child, and records what it found.
func (r *Reconciler) find(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, e *expected) error {
	existing := e.object.DeepCopyObject().(client.Object)
	if err := r.Get(ctx, client.ObjectKeyFromObject(e.object), existing); err != nil {
		if apierrors.IsNotFound(err) {
			e.state = childMissing
			return nil
		}
		return fmt.Errorf("unable to get the %s %s: %w", e.kind, e.object.GetName(), err)
	}
	e.existing = existing
	if metav1.IsControlledBy(existing, cluster) {
		e.state = childOwned
	} else {
		e.state = childNotOwned
	}
	return nil
}

// create creates a child with an owner reference to the Cluster object. It is a Create and not an apply, so that an
// object that someone else created under the name since it was read is never written over or adopted (CLUSTER-100):
// the Create then fails, and the next reconciliation finds the object.
func (r *Reconciler) create(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, e *expected) error {
	if err := controllerutil.SetControllerReference(cluster, e.object, r.Scheme); err != nil {
		return fmt.Errorf("unable to set the owner reference of the %s %s: %w", e.kind, e.object.GetName(), err)
	}
	if err := r.Create(ctx, e.object, client.FieldOwner(ReconcilerFieldManager)); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return controllererrors.NewRequeueError(
				fmt.Sprintf("the %s %s was created by someone else", e.kind, e.object.GetName()))
		}
		return fmt.Errorf("unable to create the %s %s: %w", e.kind, e.object.GetName(), err)
	}
	log.FromContext(ctx).Info("Created a child of the Cluster object.", "kind", e.kind, "name", e.object.GetName())
	e.state = childOwned
	e.existing = e.object
	return nil
}

// deleteRemovedPools deletes every NodePool object of the namespace that the Cluster object owns and that no entry of
// spec.nodePools declares, with an ordinary delete and the UID that was read as a precondition (CLUSTER-033). A
// NodePool object that the Cluster object does not own is not deleted, whatever its name (CLUSTER-077, CLUSTER-103).
func (r *Reconciler) deleteRemovedPools(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) error {
	var pools kubernetesimalv1alpha1.NodePoolList
	if err := r.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
		return fmt.Errorf("unable to list NodePools: %w", err)
	}
	declared := map[string]bool{}
	for _, pool := range cluster.Spec.NodePools {
		declared[NodePoolName(cluster.Name, pool.Name)] = true
	}
	var errs []error
	for i := range pools.Items {
		pool := &pools.Items[i]
		if declared[pool.Name] || !metav1.IsControlledBy(pool, cluster) || !pool.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, pool, client.Preconditions{UID: &pool.UID}); err != nil {
			switch {
			case apierrors.IsNotFound(err):
			case apierrors.IsConflict(err):
				errs = append(errs, controllererrors.NewRequeueError(
					fmt.Sprintf("the NodePool %s was replaced since it was read", pool.Name)))
			default:
				errs = append(errs, fmt.Errorf("unable to delete the NodePool %s: %w", pool.Name, err))
			}
			continue
		}
		log.FromContext(ctx).Info("Deleted the NodePool of a removed entry.", "name", pool.Name)
	}
	return errors.Join(errs...)
}

// setNameConflict sets the condition NameConflict of the status of a Cluster object: True with a message that names
// the object in the way, and False once there is none. A Cluster object that never had a conflict gets no condition
// (CLUSTER-102).
func setNameConflict(status *kubernetesimalv1alpha1.ClusterStatus, generation int64, conflict string) {
	if conflict == "" &&
		meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeNameConflict) == nil {
		return
	}
	condition := metav1.Condition{
		Type:               kubernetesimalv1alpha1.ClusterConditionTypeNameConflict,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             kubernetesimalv1alpha1.ClusterReasonNoConflict,
		Message:            conflict,
	}
	if conflict != "" {
		condition.Status = metav1.ConditionTrue
		condition.Reason = kubernetesimalv1alpha1.ClusterReasonObjectNotOwned
	}
	meta.SetStatusCondition(&status.Conditions, condition)
}

// nameConflictOf returns the message of the condition NameConflict of a status while it is True, and "" otherwise.
func nameConflictOf(status *kubernetesimalv1alpha1.ClusterStatus) string {
	condition := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeNameConflict)
	if condition == nil || condition.Status != metav1.ConditionTrue {
		return ""
	}
	return condition.Message
}

// recordNameConflict records an event for a Cluster object when the condition NameConflict of its new status becomes
// True, or comes to name another object (CLUSTER-102).
func (r *Reconciler) recordNameConflict(
	cluster *kubernetesimalv1alpha1.Cluster,
	status *kubernetesimalv1alpha1.ClusterStatus,
) {
	r.nameConflicts.Warn(r.Recorder, cluster, kubernetesimalv1alpha1.ClusterEventReasonNameConflict, "Reconcile",
		nameConflictOf(&cluster.Status), nameConflictOf(status))
}

// applyStatus applies the fields of the status of a Cluster object that the controller owns, unless they are as the
// object that was read already has them, so that a round that changes nothing writes nothing. A field that is absent
// from the new status is left out of the apply, which removes it. A status of an object that is gone is not written,
// and is no error.
func (r *Reconciler) applyStatus(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	status *kubernetesimalv1alpha1.ClusterStatus,
) error {
	owned := func(s *kubernetesimalv1alpha1.ClusterStatus) *ac.ClusterStatusApplyConfiguration {
		applied := ac.ClusterStatus().WithConditions(conditions.ApplyConfigurations(s.Conditions,
			kubernetesimalv1alpha1.ClusterConditionTypeAvailable,
			kubernetesimalv1alpha1.ClusterConditionTypeReady,
			kubernetesimalv1alpha1.ClusterConditionTypeNameConflict)...)
		if e := s.ControlPlaneEndpoint; e != nil {
			applied.WithControlPlaneEndpoint(ac.APIEndpoint().WithHost(e.Host).WithPort(e.Port))
		}
		if s.Version != nil {
			applied.WithVersion(*s.Version)
		}
		return applied
	}
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&cluster.Status)) {
		return nil
	}
	if err := r.Status().Apply(
		ctx,
		ac.Cluster(cluster.Name, cluster.Namespace).WithStatus(want),
		client.FieldOwner(ReconcilerFieldManager),
		client.ForceOwnership,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to apply the status: %w", err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager. A Cluster object starts a reconciliation when its spec
// or its status changes, so that an emptied status is set again (CLUSTER-076). The children that a Cluster object
// owns start one on every change, so that a direct change of their spec is put back (CLUSTER-040) and the status
// follows theirs (CLUSTER-075). A round that changes nothing writes nothing, so its own writes do not start rounds
// without end.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("cluster-reconciler").
		For(&kubernetesimalv1alpha1.Cluster{}, builder.WithPredicates(
			predicate.Or[client.Object](predicate.GenerationChangedPredicate{}, statusChanged))).
		Owns(&kubernetesimalv1alpha1.Etcd{}).
		Owns(&kubernetesimalv1alpha1.ControlPlane{}).
		Owns(&kubernetesimalv1alpha1.NodePool{}).
		Watches(&kubernetesimalv1alpha1.Etcd{}, handler.EnqueueRequestsFromMapFunc(r.clustersExpecting),
			builder.WithPredicates(createdOrDeleted)).
		Watches(&kubernetesimalv1alpha1.ControlPlane{}, handler.EnqueueRequestsFromMapFunc(r.clustersExpecting),
			builder.WithPredicates(createdOrDeleted)).
		Watches(&kubernetesimalv1alpha1.NodePool{}, handler.EnqueueRequestsFromMapFunc(r.clustersExpecting),
			builder.WithPredicates(createdOrDeleted)).
		Complete(r)
}

// statusChanged passes the updates of a Cluster object whose status changed. It is used with
// GenerationChangedPredicate, which already passes the other events.
var statusChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		before, ok := e.ObjectOld.(*kubernetesimalv1alpha1.Cluster)
		after, ok2 := e.ObjectNew.(*kubernetesimalv1alpha1.Cluster)
		return ok && ok2 && !apiequality.Semantic.DeepEqual(before.Status, after.Status)
	},
}

// createdOrDeleted passes the events of the creation and the deletion of an object, which are what can change what
// the controller finds under the name of a child.
var createdOrDeleted = predicate.Funcs{
	UpdateFunc:  func(event.UpdateEvent) bool { return false },
	GenericFunc: func(event.GenericEvent) bool { return false },
}

// clustersExpecting maps an Etcd, a ControlPlane, or a NodePool object to the Cluster objects of its namespace that
// have a child of its kind and name, whether they own the object or not.
func (r *Reconciler) clustersExpecting(ctx context.Context, obj client.Object) []reconcile.Request {
	var clusters kubernetesimalv1alpha1.ClusterList
	if err := r.List(ctx, &clusters, client.InNamespace(obj.GetNamespace())); err != nil {
		log.FromContext(ctx).Error(err, "Unable to list Clusters.")
		return nil
	}
	var requests []reconcile.Request
	for i := range clusters.Items {
		if expects(&clusters.Items[i], obj) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&clusters.Items[i])})
		}
	}
	return requests
}

// expects says whether a Cluster object has a child of the kind and the name of obj.
func expects(cluster *kubernetesimalv1alpha1.Cluster, obj client.Object) bool {
	switch obj.(type) {
	case *kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.ControlPlane:
		return obj.GetName() == cluster.Name
	case *kubernetesimalv1alpha1.NodePool:
		for _, pool := range cluster.Spec.NodePools {
			if obj.GetName() == NodePoolName(cluster.Name, pool.Name) {
				return true
			}
		}
	}
	return false
}
