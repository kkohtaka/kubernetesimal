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

// Package controlplane holds the controller of ControlPlane objects, which builds the control plane of a workload
// cluster as docs/specs/controlplane/spec.md says.
package controlplane

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// Reconciler reconciles a ControlPlane object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// KeySize is the size in bits of the RSA private keys that the reconciler creates. Zero means the default of
	// the pki package, 4096. The tests use a smaller size, which takes far less time to create.
	KeySize int
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes/finalizers,verbs=update
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete

// waitDelay is how long the reconciler waits before it looks again for something that it waits for, such as an
// object that is in the way and that the reconciler does not watch.
const waitDelay = 5 * time.Second

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("controlplane", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)

	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var cp kubernetesimalv1alpha1.ControlPlane
	if err := r.Get(ctx, req.NamespacedName, &cp); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	status, err := r.doReconcile(ctx, &cp, cp.Spec.DeepCopy(), cp.Status.DeepCopy())
	// A status that could not be written fails the reconciliation, so that it is retried with backoff.
	err = errors.WithStatusError(err, r.updateStatus(ctx, &cp, status))
	if err != nil {
		if errors.ShouldRequeue(err) {
			delay := errors.GetDelay(err)
			if delay <= 0 {
				delay = waitDelay
			}
			logger.V(2).Info("Reconciliation will be requeued.", "reason", err, "delay", delay)
			return ctrl.Result{RequeueAfter: delay}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// doReconcile takes a copy of the specification and of the status of a ControlPlane object, and returns its new
// status.
func (r *Reconciler) doReconcile(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()

	// Nothing is created for an object that is being deleted. What it owns is deleted with it.
	if !obj.GetDeletionTimestamp().IsZero() {
		return status, nil
	}

	if err := r.reconcileSecrets(ctx, obj, spec); err != nil {
		if k8s_object.AsNotOwned(err) != nil {
			// The object in the way is not one that the reconciler watches, so it looks again after a delay.
			return status, errors.NewRequeueError("waiting for an object that the operator does not own to be gone").
				Wrap(err).WithDelay(waitDelay)
		}
		return status, err
	}
	return status, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("controlplane-reconciler").
		For(
			&kubernetesimalv1alpha1.ControlPlane{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Owns(
			&corev1.Secret{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Complete(r)
}
