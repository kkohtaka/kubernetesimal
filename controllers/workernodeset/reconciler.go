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

// Package workernodeset holds the controller of WorkerNodeSet objects, ported from the one of EtcdNodeSet objects
// (decision 34 of docs/specs/nodepool/plan.md). Unlike etcd members, nodes join a cluster independently, so a
// WorkerNodeSet creates all of its missing WorkerNode objects at once (NP-090).
package workernodeset

import (
	"context"
	"fmt"
	"sort"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
	"github.com/kkohtaka/kubernetesimal/intconv"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// Reconciler reconciles a WorkerNodeSet object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	Expectations *expectations.UIDTrackingControllerExpectations
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodesets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodesets/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodesets/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodedeployments,verbs=get;list;watch

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("workernodeset", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var set kubernetesimalv1alpha1.WorkerNodeSet
	if err := r.Get(ctx, req.NamespacedName, &set); err != nil {
		if apierrors.IsNotFound(err) {
			r.Expectations.DeleteExpectations(req.String())
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	if !set.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	status, err := r.reconcileWorkerNodes(ctx, &set)
	// A status that could not be written fails the reconciliation, so that it is retried with backoff.
	err = errors.WithStatusError(err, r.updateStatus(ctx, &set, status))
	if err != nil {
		if errors.ShouldRequeue(err) {
			return ctrl.Result{RequeueAfter: errors.GetDelay(err)}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// reconcileWorkerNodes brings the number of WorkerNode objects of a set to its replicas. It creates all of the missing
// ones at once. It deletes at most one, and only when none is being deleted, so that nodes are removed one at a time.
func (r *Reconciler) reconcileWorkerNodes(
	ctx context.Context,
	set *kubernetesimalv1alpha1.WorkerNodeSet,
) (*kubernetesimalv1alpha1.WorkerNodeSetStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "reconcileWorkerNodes")
	defer span.End()

	key := client.ObjectKeyFromObject(set).String()
	nodes, err := getControlledWorkerNodes(ctx, r.Client, set)
	if err != nil {
		return set.Status.DeepCopy(), err
	}
	var active []*kubernetesimalv1alpha1.WorkerNode
	deleting := 0
	for _, node := range nodes {
		if node.DeletionTimestamp.IsZero() {
			active = append(active, node)
		} else {
			deleting++
		}
	}
	if !r.Expectations.SatisfiedExpectations(key) {
		return syncStatus(set, active), nil
	}

	// A node whose virtual machine is lost is removed at once, whatever else is being removed (NP-100). The set
	// creates a node in its place once the removal has started.
	var lost []*kubernetesimalv1alpha1.WorkerNode
	for _, node := range active {
		if node.Status.IsVMLost() {
			lost = append(lost, node)
		}
	}
	if len(lost) > 0 {
		return syncStatus(set, active), r.deleteWorkerNodes(ctx, key, lost)
	}

	replicas := int(*set.Spec.Replicas)
	switch {
	case len(active) < replicas && hasFailedImageCheck(nodes):
		// The nodes of a set all boot from the image of its template, which a node has shown to be broken (NP-022).
		log.FromContext(ctx).V(2).Info("A node of the set has failed the check of its image. No node is created.")
		return syncStatus(set, active), nil
	case len(active) < replicas:
		current, err := r.isCurrent(ctx, set)
		if err != nil || !current {
			// An old set only shrinks: its WorkerNodeDeployment lowers its replicas to the nodes that are left, and
			// the nodes in place of the removed ones come from the new set, from the current boot image (NP-100).
			return syncStatus(set, active), err
		}
		created, err := r.createWorkerNodes(ctx, set, key, replicas-len(active))
		return syncStatus(set, append(active, created...)), err
	case len(active) > replicas && deleting == 0:
		return syncStatus(set, active), r.deleteWorkerNodes(ctx, key,
			[]*kubernetesimalv1alpha1.WorkerNode{pickWorkerNodeToDelete(active)})
	}
	return syncStatus(set, active), nil
}

// isCurrent reports whether a set has the template of its WorkerNodeDeployment, so that it is the set that new nodes
// come from. A set whose WorkerNodeDeployment does not exist is not current.
func (r *Reconciler) isCurrent(ctx context.Context, set *kubernetesimalv1alpha1.WorkerNodeSet) (bool, error) {
	owner := metav1.GetControllerOf(set)
	if owner == nil {
		return false, nil
	}
	var deployment kubernetesimalv1alpha1.WorkerNodeDeployment
	if err := r.Get(ctx, client.ObjectKey{Namespace: set.Namespace, Name: owner.Name}, &deployment); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if deployment.UID != owner.UID {
		return false, nil
	}
	return apiequality.Semantic.DeepEqual(set.Spec.Template.Spec, deployment.Spec.Template.Spec), nil
}

func (r *Reconciler) createWorkerNodes(
	ctx context.Context,
	set *kubernetesimalv1alpha1.WorkerNodeSet,
	key string,
	count int,
) ([]*kubernetesimalv1alpha1.WorkerNode, error) {
	if err := r.Expectations.ExpectCreations(key, count); err != nil {
		return nil, fmt.Errorf("unable to increment creation expectations: %w", err)
	}
	var created []*kubernetesimalv1alpha1.WorkerNode
	for i := 0; i < count; i++ {
		node := &kubernetesimalv1alpha1.WorkerNode{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: set.Name + "-",
				Namespace:    set.Namespace,
				Labels:       set.Spec.Template.Labels,
			},
			Spec: *set.Spec.Template.Spec.DeepCopy(),
		}
		if err := ctrl.SetControllerReference(set, node, r.Scheme); err != nil {
			return created, err
		}
		if err := r.Create(ctx, node); err != nil {
			// The creations that are left will not be observed, so the expectations are lowered here.
			for j := i; j < count; j++ {
				r.Expectations.CreationObserved(key)
			}
			return created, fmt.Errorf("unable to create WorkerNode: %w", err)
		}
		log.FromContext(ctx).Info("WorkerNode was created.", "node", node.Name)
		created = append(created, node)
	}
	return created, nil
}

// deleteWorkerNodes deletes WorkerNode objects of a set, and expects their deletions.
func (r *Reconciler) deleteWorkerNodes(
	ctx context.Context,
	key string,
	nodes []*kubernetesimalv1alpha1.WorkerNode,
) error {
	nodeKeys := make([]string, 0, len(nodes))
	for _, node := range nodes {
		nodeKeys = append(nodeKeys, client.ObjectKeyFromObject(node).String())
	}
	if err := r.Expectations.ExpectDeletions(key, nodeKeys); err != nil {
		return fmt.Errorf("unable to increment deletion expectations: %w", err)
	}
	for i, node := range nodes {
		if err := r.Delete(ctx, node); err != nil {
			// The deletions that are left will not be observed, so the expectations are lowered here.
			for _, nodeKey := range nodeKeys[i:] {
				r.Expectations.DeletionObserved(key, nodeKey)
			}
			return client.IgnoreNotFound(err)
		}
		log.FromContext(ctx).Info("WorkerNode is being deleted.", "node", nodeKeys[i])
	}
	return nil
}

// hasFailedImageCheck reports whether one of the nodes has failed the check of its image.
func hasFailedImageCheck(nodes []*kubernetesimalv1alpha1.WorkerNode) bool {
	for _, node := range nodes {
		if node.Status.HasFailedImageCheck() {
			return true
		}
	}
	return false
}

// pickWorkerNodeToDelete returns the WorkerNode to delete first: one that is not ready, and otherwise the newest one.
func pickWorkerNodeToDelete(nodes []*kubernetesimalv1alpha1.WorkerNode) *kubernetesimalv1alpha1.WorkerNode {
	sorted := append([]*kubernetesimalv1alpha1.WorkerNode(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Status.IsReady() != sorted[j].Status.IsReady() {
			return !sorted[i].Status.IsReady()
		}
		if !sorted[i].CreationTimestamp.Equal(&sorted[j].CreationTimestamp) {
			return sorted[j].CreationTimestamp.Before(&sorted[i].CreationTimestamp)
		}
		return sorted[i].Name > sorted[j].Name
	})
	return sorted[0]
}

// getControlledWorkerNodes returns the WorkerNode objects that a set controls, including the ones being deleted.
func getControlledWorkerNodes(
	ctx context.Context,
	c client.Client,
	set *kubernetesimalv1alpha1.WorkerNodeSet,
) ([]*kubernetesimalv1alpha1.WorkerNode, error) {
	var list kubernetesimalv1alpha1.WorkerNodeList
	if err := c.List(ctx, &list, client.InNamespace(set.Namespace)); err != nil {
		return nil, fmt.Errorf("unable to list WorkerNodes: %w", err)
	}
	var nodes []*kubernetesimalv1alpha1.WorkerNode
	for i := range list.Items {
		if metav1.IsControlledBy(&list.Items[i], set) {
			nodes = append(nodes, &list.Items[i])
		}
	}
	return nodes, nil
}

func syncStatus(
	set *kubernetesimalv1alpha1.WorkerNodeSet,
	active []*kubernetesimalv1alpha1.WorkerNode,
) *kubernetesimalv1alpha1.WorkerNodeSetStatus {
	status := &kubernetesimalv1alpha1.WorkerNodeSetStatus{
		Replicas:           intconv.ClampToInt32(len(active)),
		ObservedGeneration: set.Generation,
	}
	for _, node := range active {
		if node.Status.IsReady() {
			status.ReadyReplicas++
		}
	}
	return status
}

func (r *Reconciler) updateStatus(
	ctx context.Context,
	set *kubernetesimalv1alpha1.WorkerNodeSet,
	status *kubernetesimalv1alpha1.WorkerNodeSetStatus,
) error {
	if apiequality.Semantic.DeepEqual(status, &set.Status) {
		return nil
	}
	patch := client.MergeFrom(set.DeepCopy())
	status.DeepCopyInto(&set.Status)
	if err := r.Status().Patch(ctx, set, patch); err != nil {
		return client.IgnoreNotFound(err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("workernodeset-reconciler").
		For(
			&kubernetesimalv1alpha1.WorkerNodeSet{},
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Owns(
			&kubernetesimalv1alpha1.WorkerNode{},
			builder.WithPredicates(
				predicate.ResourceVersionChangedPredicate{},
				predicate.Funcs{
					CreateFunc: func(ce event.CreateEvent) bool {
						if ownerRef := metav1.GetControllerOf(ce.Object); ownerRef != nil {
							r.Expectations.CreationObserved(
								client.ObjectKey{Namespace: ce.Object.GetNamespace(), Name: ownerRef.Name}.String())
						}
						return true
					},
					// A WorkerNode keeps a finalizer while it is being removed. Its deletion is observed when it
					// starts, so that the set creates a node in place of a removed one meanwhile (NP-100).
					UpdateFunc: func(ue event.UpdateEvent) bool {
						if ue.ObjectOld.GetDeletionTimestamp() == nil && ue.ObjectNew.GetDeletionTimestamp() != nil {
							if ownerRef := metav1.GetControllerOf(ue.ObjectNew); ownerRef != nil {
								r.Expectations.DeletionObserved(
									client.ObjectKey{Namespace: ue.ObjectNew.GetNamespace(), Name: ownerRef.Name}.String(),
									client.ObjectKeyFromObject(ue.ObjectNew).String())
							}
						}
						return true
					},
					DeleteFunc: func(de event.DeleteEvent) bool {
						if ownerRef := metav1.GetControllerOf(de.Object); ownerRef != nil {
							r.Expectations.DeletionObserved(
								client.ObjectKey{Namespace: de.Object.GetNamespace(), Name: ownerRef.Name}.String(),
								client.ObjectKeyFromObject(de.Object).String())
						}
						return true
					},
				},
			),
		).
		Complete(r)
}
