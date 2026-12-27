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

// Package workernodedeployment holds the controller of WorkerNodeDeployment objects, ported from the one of
// EtcdNodeDeployment objects (decision 34 of docs/specs/nodepool/plan.md). The revision bookkeeping is the same; the
// rules of a rollout differ, see stepRollout. A fix of either copy is to be checked against the other one.
package workernodedeployment

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// Reconciler reconciles a WorkerNodeDeployment object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodedeployments,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodedeployments/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodedeployments/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodesets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes,verbs=get;list;watch

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("workernodedeployment", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var deployment kubernetesimalv1alpha1.WorkerNodeDeployment
	if err := r.Get(ctx, req.NamespacedName, &deployment); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// The WorkerNodeSets of a WorkerNodeDeployment that is being deleted are deleted with it, through their owner
	// references.
	if !deployment.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	status, err := reconcileWorkerNodeSets(ctx, r.Client, &deployment, deployment.Status.DeepCopy())
	// A status that could not be written fails the reconciliation, so that it is retried with backoff.
	err = errors.WithStatusError(err, r.updateStatus(ctx, &deployment, status))
	if err != nil {
		if errors.ShouldRequeue(err) {
			return ctrl.Result{RequeueAfter: errors.GetDelay(err)}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) updateStatus(
	ctx context.Context,
	deployment *kubernetesimalv1alpha1.WorkerNodeDeployment,
	status *kubernetesimalv1alpha1.WorkerNodeDeploymentStatus,
) error {
	if status == nil || apiequality.Semantic.DeepEqual(status, &deployment.Status) {
		return nil
	}
	patch := client.MergeFrom(deployment.DeepCopy())
	status.DeepCopyInto(&deployment.Status)
	if err := r.Status().Patch(ctx, deployment, patch); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to patch the status: %w", err)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("workernodedeployment-reconciler").
		For(
			&kubernetesimalv1alpha1.WorkerNodeDeployment{},
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Owns(
			&kubernetesimalv1alpha1.WorkerNodeSet{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		// A rollout takes its next step when a WorkerNode becomes ready or is gone, which a WorkerNodeSet does not
		// always show in its status.
		Watches(
			&kubernetesimalv1alpha1.WorkerNode{},
			handler.EnqueueRequestsFromMapFunc(r.deploymentOf),
		).
		Complete(r)
}

// deploymentOf maps a WorkerNode to the WorkerNodeDeployment that controls its WorkerNodeSet.
func (r *Reconciler) deploymentOf(ctx context.Context, node client.Object) []reconcile.Request {
	setRef := metav1.GetControllerOf(node)
	if setRef == nil {
		return nil
	}
	var set kubernetesimalv1alpha1.WorkerNodeSet
	if err := r.Get(ctx, client.ObjectKey{Namespace: node.GetNamespace(), Name: setRef.Name}, &set); err != nil {
		return nil
	}
	deploymentRef := metav1.GetControllerOf(&set)
	if deploymentRef == nil {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: client.ObjectKey{Namespace: node.GetNamespace(), Name: deploymentRef.Name},
	}}
}

// collisionDelay is how long the controller waits before it tries again after a collision of the hash of a template.
const collisionDelay = time.Second
