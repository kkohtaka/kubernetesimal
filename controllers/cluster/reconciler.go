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
	"slices"
	"time"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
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
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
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

	// APIReader reads from the API server rather than from the cache. SetupWithManager sets it to the one of the
	// manager unless it is set. A child that the cache does not show is read again through it before the controller
	// concludes that the child is missing, and a Cluster object that is being deleted has its children read through
	// it.
	APIReader client.Reader

	// nameConflicts holds, for each Cluster object, the conflict that the last event was recorded for.
	nameConflicts lastreport.Record
	// etcdLosses and controlPlaneLosses hold, for each Cluster object, the loss that the last event was recorded for.
	etcdLosses         lastreport.Record
	controlPlaneLosses lastreport.Record
	// rejections holds, for each Cluster object, the rejected write that the last event was recorded for.
	rejections lastreport.Record
	// sentWrites holds the writes of children that were rejected, so that they are not sent again too often.
	sentWrites writeRecord

	// clock tells the time of the record of the writes that were rejected. Nil is the clock of the machine.
	clock clock.PassiveClock
}

// now returns the time of the clock of the reconciler.
func (r *Reconciler) now() time.Time {
	if r.clock == nil {
		return time.Now()
	}
	return r.clock.Now()
}

// send sends a write of a child, unless the same write to the same child was rejected less than 10 seconds ago,
// and then returns that rejection without sending it (CLUSTER-134). child names the child, sent is a hash of what
// the write sends, and generation is the generation of the child that was read. A rejection is returned as a
// *rejectedError, and every other error as write returned it.
func (r *Reconciler) send(
	cluster owner, operation, kind, name, child, sent string, generation int64, write func() error,
) error {
	if rejection := r.sentWrites.remembered(cluster, child, sent, generation, r.now()); rejection != nil {
		return rejection
	}
	err := write()
	var rejection *rejectedError
	if err != nil && isRejected(err) {
		rejection = newRejection(operation, kind, name, err)
		err = rejection
	}
	r.sentWrites.remember(cluster, child, sent, generation, r.now(), rejection)
	return err
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters/status,verbs=patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=clusters/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch;create;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch;create;patch;delete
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
			r.etcdLosses.Forget(req.NamespacedName)
			r.controlPlaneLosses.Forget(req.NamespacedName)
			r.rejections.Forget(req.NamespacedName)
			r.sentWrites.forget(req.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	// A Cluster object that is being deleted has its children deleted, and keeps its finalizer until they are gone
	// (CLUSTER-090). Without the finalizer, nothing is left for the controller to do.
	if !cluster.DeletionTimestamp.IsZero() {
		if !finalizer.HasFinalizer(&cluster) {
			return ctrl.Result{}, nil
		}
		status, err := r.finalize(ctx, &cluster)
		if status != nil {
			err = controllererrors.WithStatusError(err, r.applyStatus(ctx, &cluster, status))
		}
		return result(ctx, err)
	}
	// A Cluster object gets the finalizer before it gets a child, also one that a build of main created without it.
	if !finalizer.HasFinalizer(&cluster) {
		if err := finalizer.SetFinalizer(ctx, r.Client, &cluster); err != nil {
			return result(ctx, fmt.Errorf("unable to set the finalizer: %w", err))
		}
		return ctrl.Result{}, nil
	}

	status, err := r.doReconcile(ctx, &cluster)
	r.recordNameConflict(&cluster, status)
	// The status is written also when a child could not be written, so that a conflict is reported meanwhile. A status
	// that could not be written fails the reconciliation, so that it is retried with backoff.
	err = controllererrors.WithStatusError(err, r.applyStatus(ctx, &cluster, status))
	return result(ctx, err)
}

// requeueDelay is the delay of a RequeueError that has none, such as the one of a child that changed since it was
// read. A result without a delay would not requeue the Cluster object at all, and the write would not be tried
// again unless something else started a round (CLUSTER-120, CLUSTER-136).
const requeueDelay = time.Second

// result turns the error of a round into its result with the shared controllererrors.Result: a RequeueError requeues
// the Cluster object after its delay, or after requeueDelay when it has none, and is not returned.
func result(ctx context.Context, err error) (ctrl.Result, error) {
	return controllererrors.Result(ctx, err, requeueDelay)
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

	conflict, err := r.findAll(ctx, cluster, all)
	if err != nil {
		return status, err
	}
	setNameConflict(status, cluster.Generation, conflict)
	etcdCreated, controlPlaneCreated, err := r.initialize(ctx, cluster, status, etcd, controlPlane)
	if err != nil {
		return status, err
	}

	// A child is created only while the child that it names is owned by the Cluster object: the ControlPlane object
	// names the Etcd object, and a NodePool object the ControlPlane object (CLUSTER-101). An owned child is written
	// when it differs from the Cluster object (CLUSTER-030, CLUSTER-040), unless it is being deleted: a NodePool object
	// of an entry that was added again is created only after the old one is gone (CLUSTER-034). A failure to write one
	// child does not keep the controller from writing the others (CLUSTER-120). The errors are collected in the order
	// of CLUSTER-130, in which the first rejection is reported.
	var errs []error
	write := func(e *expected, mayCreate bool) {
		var err error
		switch {
		case e.state == childMissing && mayCreate:
			err = failed(operationCreate, e.kind, e.object.GetName(), r.create(ctx, cluster, e))
		case e.state == childOwned && e.existing.GetDeletionTimestamp().IsZero():
			err = failed(operationUpdate, e.kind, e.object.GetName(), r.update(ctx, e))
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	// present says whether a child is owned and not being deleted, which a child that names it needs to be created.
	present := func(e *expected) bool {
		return e.state == childOwned && e.existing.GetDeletionTimestamp().IsZero()
	}
	r.recordLoss(&r.etcdLosses, cluster, kubernetesimalv1alpha1.ClusterEventReasonEtcdLost,
		kubernetesimalv1alpha1.ClusterReasonEtcdLost, etcd, etcdCreated)
	r.recordLoss(&r.controlPlaneLosses, cluster, kubernetesimalv1alpha1.ClusterEventReasonControlPlaneLost,
		kubernetesimalv1alpha1.ClusterReasonControlPlaneLost, controlPlane, controlPlaneCreated)

	write(etcd, !etcdCreated)
	write(controlPlane, !controlPlaneCreated && present(etcd))
	for _, e := range all[2:] {
		write(e, present(controlPlane))
	}
	status.Initialization = initializationOf(status.Initialization, etcd, controlPlane)
	etcdCreated, controlPlaneCreated = created(status.Initialization)
	if err := r.deleteRemovedPools(ctx, cluster); err != nil {
		errs = append(errs, err)
	}
	// A write that is rejected is reported, and does not fail the round: it is sent again after rejectionDelay
	// (CLUSTER-134). A write that failed for a while fails the round, so that it is tried again with backoff
	// (CLUSTER-120).
	report, failures := r.report(ctx, cluster, errs, readyOf(&cluster.Status))
	// The conditions are set from what the round read and wrote, also when a child could not be written. Without the
	// list of the NodePool objects, a removed pool could not be told from none, and they are left as they are.
	var pools kubernetesimalv1alpha1.NodePoolList
	if err := r.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
		failures = append(failures, fmt.Errorf("unable to list NodePools: %w", err))
	} else {
		c := children{
			etcd: etcd, controlPlane: controlPlane, pools: all[2:], removed: removedPools(cluster, pools.Items),
			etcdCreated: etcdCreated, controlPlaneCreated: controlPlaneCreated,
			plugin: cluster.Spec.Network.Plugin, etcdVersion: cluster.Spec.Etcd.Version, version: cluster.Spec.Version,
			etcdReplicas: etcdReplicasOf(cluster),
		}
		if report != nil {
			c.rejected = report.message()
		}
		setStatus(status, cluster.Generation, c)
	}

	if err := errors.Join(failures...); err != nil {
		return status, err
	}
	if report != nil {
		return status, controllererrors.NewRequeueError("waiting for a write of a child that the API server " +
			"rejects to be accepted").WithDelay(rejectionDelay)
	}
	if conflict != "" {
		return status, controllererrors.NewRequeueError("waiting for an object that the Cluster object does not own " +
			"to be gone").WithDelay(conflictDelay)
	}
	return status, nil
}

// findAll looks at every expected name first, so that the condition NameConflict names the first object that is not
// owned, in the order of CLUSTER-102, whichever child the controller can create. It returns the message of the
// conflict, or "".
func (r *Reconciler) findAll(
	ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, all []*expected,
) (string, error) {
	conflict := ""
	for _, e := range all {
		if err := r.find(ctx, cluster, e); err != nil {
			return "", err
		}
		if e.state == childNotOwned && conflict == "" {
			conflict = (&k8s_object.NotOwnedError{
				Kind: e.kind, Namespace: cluster.Namespace, Name: e.object.GetName(),
			}).Error()
		}
	}
	return conflict, nil
}

// initialize sets status.initialization from the children that were looked at, and returns whether the Etcd and the
// ControlPlane object were created. What it says decides which of them is lost (CLUSTER-061, CLUSTER-062): a lost
// Etcd or ControlPlane object is not created again.
func (r *Reconciler) initialize(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	status *kubernetesimalv1alpha1.ClusterStatus,
	etcd, controlPlane *expected,
) (bool, bool, error) {
	status.Initialization = initializationOf(status.Initialization, etcd, controlPlane)
	etcdCreated, controlPlaneCreated := created(status.Initialization)
	if etcdCreated && controlPlaneCreated {
		return true, true, nil
	}
	// The status may come from a cache that is behind the last write of the controller: a child that the controller
	// is about to create is looked up in the status as the API server has it.
	if err := r.readInitialization(ctx, cluster, status); err != nil {
		return false, false, err
	}
	etcdCreated, controlPlaneCreated = created(status.Initialization)
	return etcdCreated, controlPlaneCreated, nil
}

// find reads the object under the name of a child, and records what it found.
// A child that the cache does not show is read again from the API server: the cache may not show yet a child that was
// created a moment ago, and the controller would take it for lost, or try to create it twice (CLUSTER-061).
func (r *Reconciler) find(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, e *expected) error {
	existing := e.object.DeepCopyObject().(client.Object)
	key := client.ObjectKeyFromObject(e.object)
	err := r.Get(ctx, key, existing)
	if apierrors.IsNotFound(err) {
		err = r.APIReader.Get(ctx, key, existing)
	}
	if err != nil {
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
	err := r.send(clusterOwner(cluster), operationCreate, e.kind, e.object.GetName(),
		operationCreate+" "+e.kind+" "+e.object.GetName(), hashOf(specOf(e.object)), 0,
		func() error { return r.Create(ctx, e.object, client.FieldOwner(ReconcilerFieldManager)) })
	if err != nil {
		var rejection *rejectedError
		if errors.As(err, &rejection) {
			return err
		}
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
	var errs []error
	// In the byte order of the names, in which the first rejection is reported (CLUSTER-130).
	for _, pool := range removedPools(cluster, pools.Items) {
		if !pool.DeletionTimestamp.IsZero() {
			continue
		}
		err := r.send(clusterOwner(cluster), operationDelete, "NodePool", pool.Name,
			operationDelete+" "+string(pool.UID), "", pool.Generation,
			func() error { return r.Delete(ctx, pool, client.Preconditions{UID: &pool.UID}) })
		if err != nil {
			var rejection *rejectedError
			switch {
			case errors.As(err, &rejection):
				errs = append(errs, failed(operationDelete, "NodePool", pool.Name, err))
			case apierrors.IsNotFound(err):
			case apierrors.IsConflict(err):
				errs = append(errs, failed(operationDelete, "NodePool", pool.Name, controllererrors.NewRequeueError(
					fmt.Sprintf("the NodePool %s was replaced since it was read", pool.Name))))
			default:
				errs = append(errs, failed(operationDelete, "NodePool", pool.Name,
					fmt.Errorf("unable to delete the NodePool %s: %w", pool.Name, err)))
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
			kubernetesimalv1alpha1.ClusterConditionTypeNameConflict,
			kubernetesimalv1alpha1.ClusterConditionTypeEtcdVersionUpToDate,
			kubernetesimalv1alpha1.ClusterConditionTypeCertificatesUpToDate,
			kubernetesimalv1alpha1.ClusterConditionTypeEtcdMembersHealthy,
			kubernetesimalv1alpha1.ClusterConditionTypeEtcdDatabaseSizeWithinLimit,
			kubernetesimalv1alpha1.ClusterConditionTypeKubernetesVersionUpToDate,
			kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted)...)
		if t := s.CertificatesExpirationTime; t != nil {
			applied.WithCertificatesExpirationTime(*t)
		}
		if e := s.ControlPlaneEndpoint; e != nil {
			applied.WithControlPlaneEndpoint(ac.APIEndpoint().WithHost(e.Host).WithPort(e.Port))
		}
		if s.Version != nil {
			applied.WithVersion(*s.Version)
		}
		if s.EtcdVersion != nil {
			applied.WithEtcdVersion(*s.EtcdVersion)
		}
		if etcdCreated, controlPlaneCreated := created(s.Initialization); etcdCreated || controlPlaneCreated {
			initialization := ac.ClusterInitializationStatus()
			if etcdCreated {
				initialization.WithEtcdCreated(true)
			}
			if controlPlaneCreated {
				initialization.WithControlPlaneCreated(true)
			}
			applied.WithInitialization(initialization)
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
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("cluster-reconciler").
		WithOptions(controllerOptions()).
		For(&kubernetesimalv1alpha1.Cluster{}, builder.WithPredicates(
			predicate.Or[client.Object](predicate.GenerationChangedPredicate{}, statusChanged, deletionChanged))).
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

// The delays before a round that failed is tried again. The delay doubles with each failure in a row, as with the
// default rate limiter of controller-runtime, whose cap of 1000 seconds is lowered so that a child whose write or
// deletion failed for a while is tried again within a minute once it can succeed (CLUSTER-120).
const (
	minRetryDelay = 5 * time.Millisecond
	maxRetryDelay = time.Minute
)

// controllerOptions returns the options of the controller of Cluster objects.
func controllerOptions() controller.Options {
	return controller.Options{
		RateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](
			minRetryDelay, maxRetryDelay),
	}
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

// deletionChanged passes the updates of a Cluster object whose deletion was requested or whose finalizers changed,
// so that the children are deleted, and the finalizer is set again when someone removed it.
var deletionChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		return !e.ObjectOld.GetDeletionTimestamp().Equal(e.ObjectNew.GetDeletionTimestamp()) ||
			!slices.Equal(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers())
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
