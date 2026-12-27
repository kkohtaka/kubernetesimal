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

// Package nodepool holds the controller of NodePool objects, docs/specs/nodepool/spec.md. It keeps the SSH key pair of
// a node pool and its WorkerNodeDeployment, writes the status of the pool from its WorkerNode objects, and removes the
// nodes and the key pair when the NodePool object is deleted.
package nodepool

import (
	"context"
	"crypto/rand"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	"github.com/kkohtaka/kubernetesimal/intconv"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_workernodedeployment "github.com/kkohtaka/kubernetesimal/k8s/workernodedeployment"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// ReconcilerFieldManager is the field manager under which the controller writes the status of a NodePool object.
const ReconcilerFieldManager = "kubernetesimal-nodepool-reconciler"

const (
	// SSHPublicKeyKey is the key of the public key in the Secret of the SSH key pair of a node pool.
	SSHPublicKeyKey = "ssh-publickey"
	// conflictDelay is how long the controller waits before it looks again at an object with an expected name that
	// it does not own. Such an object is not watched.
	conflictDelay = 5 * time.Second
	// revisionHistoryLimit is the number of WorkerNodeSets of replaced nodes that a WorkerNodeDeployment keeps.
	revisionHistoryLimit int32 = 1
	// maxNamedNodes is how many nodes that are not ready the message of the condition Ready names (NP-121).
	maxNamedNodes = 10
)

// SSHKeyPairName returns the name of the Secret of the SSH key pair of a node pool (NP-088).
func SSHKeyPairName(pool client.Object) string {
	return pool.GetName() + "-ssh-keypair"
}

// Reconciler reconciles a NodePool object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// Recorder records the events of NodePool objects. Nil records none.
	Recorder events.EventRecorder

	// reported holds, for each NodePool object, the conflict that the last event was recorded for. The status says
	// the same, but the reconciler may read a status from its cache that is older than the one that it wrote last.
	reportedMu sync.Mutex
	reported   map[types.NamespacedName]reportedConflict
}

// reportedConflict is the conflict that the last event of a NodePool object was recorded for.
type reportedConflict struct {
	uid      types.UID
	conflict string
}

// nodeCounts is what the controller counts of the WorkerNode objects of a node pool.
type nodeCounts struct {
	// active is the number of nodes, the WorkerNode objects that are not being deleted.
	active int
	// ready is the number of active WorkerNode objects that are ready.
	ready int
	// deleting is the number of WorkerNode objects that are being deleted.
	deleting int
	// notReady names the active WorkerNode objects that are not ready, in the order of their names.
	notReady []string
	// conflict is the conflict that the first WorkerNode object with one reports, or "".
	conflict string
	// joinFailed names the first active WorkerNode object, in the order of their names, that has not joined and whose
	// last attempt to join failed, and joinFailure is the message of that failure.
	joinFailed, joinFailure string
	// drainBlocked names the first WorkerNode object being deleted, in the order of their names, whose last eviction
	// of a Pod was refused, and drainBlockage is the message of its condition Draining.
	drainBlocked, drainBlockage string
	// bootImage is what the condition BootImageUpToDate counts.
	bootImage bootImageCounts
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=nodepools,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=nodepools/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=nodepools/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodedeployments,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodesets,verbs=get;list;watch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes,verbs=get;list;watch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("nodepool", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var pool kubernetesimalv1alpha1.NodePool
	if err := r.Get(ctx, req.NamespacedName, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			r.forgetNameConflict(req.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	var status *kubernetesimalv1alpha1.NodePoolStatus
	var err error
	switch {
	case !pool.DeletionTimestamp.IsZero() && !finalizer.HasFinalizer(&pool):
		return ctrl.Result{}, nil
	case !pool.DeletionTimestamp.IsZero():
		status, err = r.reconcileDeletion(ctx, &pool)
	default:
		status, err = r.doReconcile(ctx, &pool)
		r.recordNameConflict(&pool, status)
	}
	// A status that could not be written fails the reconciliation, so that it is retried with backoff (NP-124).
	err = controllererrors.WithStatusError(err, r.applyStatus(ctx, &pool, status))
	if err != nil {
		if controllererrors.ShouldRequeue(err) {
			logger.V(2).Info("Reconciliation will be requeued.", "reason", err)
			return ctrl.Result{RequeueAfter: controllererrors.GetDelay(err)}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) doReconcile(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
) (*kubernetesimalv1alpha1.NodePoolStatus, error) {
	status := pool.Status.DeepCopy()
	// The finalizer keeps the NodePool object until its nodes are removed (NP-110).
	if !finalizer.HasFinalizer(pool) {
		if err := finalizer.SetFinalizer(ctx, r.Client, pool); err != nil {
			if apierrors.IsNotFound(err) {
				return status, nil
			}
			return status, fmt.Errorf("unable to set finalizer: %w", err)
		}
	}

	keyPairConflict := ""
	if err := r.reconcileSSHKeyPair(ctx, pool); err != nil {
		notOwned := k8s_object.AsNotOwned(err)
		if notOwned == nil {
			return status, err
		}
		keyPairConflict = notOwned.Error()
	}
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

	// While the control plane is not available, no node is created and none is removed (NP-070). While the key pair
	// is not the operator's (NP-132) or the claim does not exist (NP-013), no node is created. The template is kept
	// meanwhile, so that no new node is created for a new template either.
	desired := *pool.Spec.Replicas
	replicas, hold := desired, false
	switch {
	case cpState != ControlPlaneAvailable:
		replicas, hold = intconv.ClampToInt32(counts.active), true
	case keyPairConflict != "" || !claimFound:
		replicas, hold = min(desired, intconv.ClampToInt32(counts.active)), true
	}
	// While the control plane is not available, the WorkerNodeDeployment is also paused: a rollout could otherwise
	// add a node to the number of nodes that exist, which this controller would then count and set again.
	if err := r.reconcileDeployment(ctx, pool, replicas, hold, cpState != ControlPlaneAvailable); err != nil {
		return status, err
	}

	status.Replicas = intconv.ClampToInt32(counts.active)
	status.ReadyReplicas = intconv.ClampToInt32(counts.ready)
	setReady(status, pool, cp, cpState, counts)
	setBootImageUpToDate(status, pool, claimFound, counts)
	conflict := keyPairConflict
	if conflict == "" {
		conflict = counts.conflict
	}
	setNameConflict(status, pool.Generation, conflict)
	if conflict != "" {
		// The object in the way is not one that the reconciler watches, so it looks again after a delay.
		return status, controllererrors.NewRequeueError("waiting for an object that the operator does not own to be gone").
			WithDelay(conflictDelay)
	}
	return status, nil
}

// reconcileSSHKeyPair creates the Secret of the SSH key pair of a node pool unless it exists (NP-088). The Secret is
// never changed. It returns a NotOwnedError when a Secret of that name is not the operator's.
func (r *Reconciler) reconcileSSHKeyPair(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) error {
	var secret corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: pool.Namespace, Name: SSHKeyPairName(pool)}, &secret)
	if err == nil {
		return k8s_object.CheckOwned("Secret", &secret, pool)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("unable to get the Secret of the SSH key pair: %w", err)
	}
	privateKey, publicKey, err := ssh.GenerateEd25519KeyPair(rand.Reader)
	if err != nil {
		return err
	}
	if _, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		pool,
		r.Client,
		SSHKeyPairName(pool),
		pool.Namespace,
		k8s_object.WithOwner(pool, r.Scheme),
		k8s_secret.WithType(corev1.SecretTypeSSHAuth),
		k8s_secret.WithDataWithKey(corev1.SSHAuthPrivateKey, privateKey),
		k8s_secret.WithDataWithKey(SSHPublicKeyKey, publicKey),
	); err != nil {
		return fmt.Errorf("unable to create the Secret of the SSH key pair: %w", err)
	}
	return nil
}

// bootImageClaimExists reports whether the PersistentVolumeClaim that the boot image of a node pool names exists. A
// boot image of a containerDisk names none, and counts as found.
func (r *Reconciler) bootImageClaimExists(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (bool, error) {
	claim := pool.Spec.BootImage.PersistentVolumeClaim
	if claim == nil {
		return true, nil
	}
	var pvc corev1.PersistentVolumeClaim
	if err := r.Get(ctx, client.ObjectKey{Namespace: pool.Namespace, Name: claim.Name}, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("unable to get the PersistentVolumeClaim %s: %w", claim.Name, err)
	}
	return true, nil
}

// countNodes counts the WorkerNode objects of a node pool.
func (r *Reconciler) countNodes(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (*nodeCounts, error) {
	var nodes kubernetesimalv1alpha1.WorkerNodeList
	if err := r.List(ctx, &nodes, client.InNamespace(pool.Namespace), client.MatchingLabels{PoolLabel: pool.Name}); err != nil {
		return nil, fmt.Errorf("unable to list WorkerNodes: %w", err)
	}
	sort.Slice(nodes.Items, func(i, j int) bool { return nodes.Items[i].Name < nodes.Items[j].Name })
	counts := &nodeCounts{}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if counts.conflict == "" {
			counts.conflict = node.Status.NameConflict()
		}
		counts.bootImage.add(pool, node)
		switch {
		case !node.DeletionTimestamp.IsZero():
			counts.deleting++
			if blocked := node.Status.DrainBlocked(); blocked != "" && counts.drainBlocked == "" {
				counts.drainBlocked, counts.drainBlockage = node.Name, blocked
			}
		case node.Status.IsReady():
			counts.active++
			counts.ready++
		default:
			counts.active++
			counts.notReady = append(counts.notReady, node.Name)
			if failure := node.Status.JoinFailure(); failure != "" && counts.joinFailed == "" {
				counts.joinFailed, counts.joinFailure = node.Name, failure
			}
		}
	}
	return counts, nil
}

// reconcileDeployment writes the WorkerNodeDeployment of a node pool, which has the name of the pool. While hold is
// set, a WorkerNodeDeployment that exists keeps its template. While paused is set, it creates and removes no node.
func (r *Reconciler) reconcileDeployment(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	replicas int32,
	hold, paused bool,
) error {
	template := kubernetesimalv1alpha1.WorkerNodeTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{PoolLabel: pool.Name}},
		Spec: kubernetesimalv1alpha1.WorkerNodeSpec{
			BootImage:       *pool.Spec.BootImage.DeepCopy(),
			ControlPlaneRef: pool.Spec.ControlPlaneRef,
			SSHPrivateKeyRef: corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: SSHKeyPairName(pool)},
				Key:                  corev1.SSHAuthPrivateKey,
			},
			SSHPublicKeyRef: corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: SSHKeyPairName(pool)},
				Key:                  SSHPublicKeyKey,
			},
		},
	}
	opts := []k8s_object.ObjectOption{
		k8s_object.WithLabel(PoolLabel, pool.Name),
		k8s_object.WithOwner(pool, r.Scheme),
		k8s_workernodedeployment.WithReplicas(replicas),
		k8s_workernodedeployment.WithRevisionHistoryLimit(revisionHistoryLimit),
		k8s_workernodedeployment.WithPaused(paused),
	}
	var existing kubernetesimalv1alpha1.WorkerNodeDeployment
	err := r.Get(ctx, client.ObjectKeyFromObject(pool), &existing)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("unable to get the WorkerNodeDeployment: %w", err)
	}
	if !hold || apierrors.IsNotFound(err) {
		opts = append(opts, k8s_workernodedeployment.WithTemplate(&template))
	}
	if _, _, err := k8s_workernodedeployment.Reconcile(ctx, pool, r.Client, pool.Name, pool.Namespace, opts...); err != nil {
		return fmt.Errorf("unable to reconcile the WorkerNodeDeployment: %w", err)
	}
	return nil
}

// setReady sets the condition Ready of the status of a node pool, with the first reason of the table of NP-121 that
// applies.
func setReady(
	status *kubernetesimalv1alpha1.NodePoolStatus,
	pool *kubernetesimalv1alpha1.NodePool,
	cp *kubernetesimalv1alpha1.ControlPlane,
	cpState ControlPlaneState,
	counts *nodeCounts,
) {
	cpName := pool.Spec.ControlPlaneRef.Name
	desired := desiredNodes(pool)
	condition := metav1.Condition{
		Type:               kubernetesimalv1alpha1.NodePoolConditionTypeReady,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: pool.Generation,
	}
	switch {
	case cpState == ControlPlaneNotFound && cp == nil:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound
		condition.Message = fmt.Sprintf("the ControlPlane %s does not exist", cpName)
	case cpState == ControlPlaneNotFound:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound
		condition.Message = fmt.Sprintf("the ControlPlane %s is being deleted", cpName)
	case cpState == ControlPlaneNotAvailable:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable
		condition.Message = fmt.Sprintf("the ControlPlane %s is not available", cpName)
	case counts.joinFailed != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonJoinFailed
		condition.Message = fmt.Sprintf("the last attempt to join the node %s failed: %s",
			counts.joinFailed, counts.joinFailure)
	case counts.drainBlocked != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonDrainBlocked
		condition.Message = fmt.Sprintf("the drain of the node %s is blocked: %s",
			counts.drainBlocked, counts.drainBlockage)
	case len(counts.notReady) > 0:
		names := counts.notReady
		if len(names) > maxNamedNodes {
			names = names[:maxNamedNodes]
		}
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonNodeNotReady
		condition.Message = fmt.Sprintf("%d nodes are not ready: %s", len(counts.notReady), strings.Join(names, ", "))
	case counts.active < desired:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonScalingUp
		condition.Message = fmt.Sprintf("the node pool has %d of %d nodes", counts.active, desired)
	case counts.active > desired || counts.deleting > 0:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonScalingDown
		condition.Message = fmt.Sprintf("the node pool has %d nodes for %d, and %d being removed",
			counts.active, desired, counts.deleting)
	default:
		condition.Status = metav1.ConditionTrue
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonNodesReady
		condition.Message = fmt.Sprintf("all %d nodes are ready", counts.active)
	}
	meta.SetStatusCondition(&status.Conditions, condition)
}

// desiredNodes returns the desired number of nodes of a node pool that the conditions Ready and BootImageUpToDate
// report against: spec.replicas, and zero for a node pool that is being deleted, so that its nodes being removed are
// reported as a scale-down (NP-121, NP-050).
func desiredNodes(pool *kubernetesimalv1alpha1.NodePool) int {
	if !pool.DeletionTimestamp.IsZero() {
		return 0
	}
	return int(*pool.Spec.Replicas)
}

// setNameConflict sets the condition NameConflict of the status of a node pool: True with a message that names the
// object in the way, and False once there is none. A node pool that never had a conflict gets no condition (NP-133).
func setNameConflict(status *kubernetesimalv1alpha1.NodePoolStatus, generation int64, conflict string) {
	if conflict == "" &&
		meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict) == nil {
		return
	}
	condition := metav1.Condition{
		Type:               kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             kubernetesimalv1alpha1.NodePoolReasonNoConflict,
		Message:            conflict,
	}
	if conflict != "" {
		condition.Status = metav1.ConditionTrue
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonObjectNotOwned
	}
	meta.SetStatusCondition(&status.Conditions, condition)
}

// nameConflictOf returns the message of the condition NameConflict of a status while it is True, and "" otherwise.
func nameConflictOf(status *kubernetesimalv1alpha1.NodePoolStatus) string {
	condition := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict)
	if condition == nil || condition.Status != metav1.ConditionTrue {
		return ""
	}
	return condition.Message
}

// recordNameConflict records an event for a NodePool object when the condition NameConflict of its new status
// becomes True, or comes to name another object (NP-133). It is not recorded again for a conflict that the status
// that was read already names, as after a restart, or that the last event was recorded for.
func (r *Reconciler) recordNameConflict(
	pool *kubernetesimalv1alpha1.NodePool,
	status *kubernetesimalv1alpha1.NodePoolStatus,
) {
	conflict := nameConflictOf(status)
	key := client.ObjectKeyFromObject(pool)

	r.reportedMu.Lock()
	defer r.reportedMu.Unlock()
	if r.reported == nil {
		r.reported = map[types.NamespacedName]reportedConflict{}
	}
	last := r.reported[key]
	r.reported[key] = reportedConflict{uid: pool.UID, conflict: conflict}
	if r.Recorder == nil || conflict == "" || conflict == nameConflictOf(&pool.Status) {
		return
	}
	if last.uid == pool.UID && last.conflict == conflict {
		return
	}
	r.Recorder.Eventf(pool, nil, corev1.EventTypeWarning, "NameConflict", "Reconcile", "%s", conflict)
}

// forgetNameConflict forgets the conflict that was reported for a NodePool object that is gone.
func (r *Reconciler) forgetNameConflict(key types.NamespacedName) {
	r.reportedMu.Lock()
	defer r.reportedMu.Unlock()
	delete(r.reported, key)
}

// applyStatus applies the status of a NodePool object, unless it is as the object that was read already has it. A
// status of an object that is gone is not written, and is no error.
func (r *Reconciler) applyStatus(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	status *kubernetesimalv1alpha1.NodePoolStatus,
) error {
	owned := func(s *kubernetesimalv1alpha1.NodePoolStatus) *ac.NodePoolStatusApplyConfiguration {
		return ac.NodePoolStatus().
			WithReplicas(s.Replicas).
			WithReadyReplicas(s.ReadyReplicas).
			WithConditions(conditions.ApplyConfigurations(s.Conditions,
				kubernetesimalv1alpha1.NodePoolConditionTypeReady,
				kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate,
				kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict)...)
	}
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&pool.Status)) {
		return nil
	}
	if err := r.Status().Apply(
		ctx,
		ac.NodePool(pool.Name, pool.Namespace).WithStatus(want),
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

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("nodepool-reconciler").
		For(&kubernetesimalv1alpha1.NodePool{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&corev1.Secret{}, builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Owns(&kubernetesimalv1alpha1.WorkerNodeDeployment{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Watches(&kubernetesimalv1alpha1.WorkerNode{}, handler.EnqueueRequestsFromMapFunc(poolOfLabel)).
		Watches(&kubernetesimalv1alpha1.ControlPlane{}, handler.EnqueueRequestsFromMapFunc(r.poolsOfControlPlane),
			builder.WithPredicates(controlPlaneStateChanged)).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(r.poolsOfClaim)).
		Complete(r)
}

// controlPlaneStateChanged passes the events of a ControlPlane object that can change what GetControlPlane returns:
// its creation and deletion, and an update that starts its deletion or changes its condition Available. A pool reads
// nothing else of the object, so the other updates, which the controller of control planes writes often, are dropped.
var controlPlaneStateChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		return controlPlaneStateOf(e.ObjectOld) != controlPlaneStateOf(e.ObjectNew)
	},
}

// controlPlaneStateOf returns the state of a ControlPlane object that exists.
func controlPlaneStateOf(obj client.Object) ControlPlaneState {
	cp, ok := obj.(*kubernetesimalv1alpha1.ControlPlane)
	switch {
	case !ok || !cp.DeletionTimestamp.IsZero():
		return ControlPlaneNotFound
	case meta.IsStatusConditionTrue(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable):
		return ControlPlaneAvailable
	default:
		return ControlPlaneNotAvailable
	}
}

// poolOfLabel maps an internal object of a node pool to the NodePool object that its label names.
func poolOfLabel(_ context.Context, obj client.Object) []reconcile.Request {
	name, ok := obj.GetLabels()[PoolLabel]
	if !ok {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
}

// poolsOfControlPlane maps a ControlPlane object to the NodePool objects that name it.
func (r *Reconciler) poolsOfControlPlane(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.poolsWhere(ctx, obj.GetNamespace(), func(pool *kubernetesimalv1alpha1.NodePool) bool {
		return pool.Spec.ControlPlaneRef.Name == obj.GetName()
	})
}

// poolsOfClaim maps a PersistentVolumeClaim to the NodePool objects whose boot image names it.
func (r *Reconciler) poolsOfClaim(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.poolsWhere(ctx, obj.GetNamespace(), func(pool *kubernetesimalv1alpha1.NodePool) bool {
		claim := pool.Spec.BootImage.PersistentVolumeClaim
		return claim != nil && claim.Name == obj.GetName()
	})
}

// poolsWhere returns the requests of the NodePool objects of a namespace that match.
func (r *Reconciler) poolsWhere(
	ctx context.Context,
	namespace string,
	match func(*kubernetesimalv1alpha1.NodePool) bool,
) []reconcile.Request {
	var pools kubernetesimalv1alpha1.NodePoolList
	if err := r.List(ctx, &pools, client.InNamespace(namespace)); err != nil {
		log.FromContext(ctx).Error(err, "Unable to list NodePools.")
		return nil
	}
	var requests []reconcile.Request
	for i := range pools.Items {
		if match(&pools.Items[i]) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&pools.Items[i])})
		}
	}
	return requests
}
