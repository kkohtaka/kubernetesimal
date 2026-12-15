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

package etcdnode

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// Prober reconciles a EtcdNode object
type Prober struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// EtcdClient is how the prober talks to the etcd member.
	EtcdClient etcdclient.Interface

	// MaxConcurrentReconciles is how many etcd members are probed at the same time. Zero means the default.
	MaxConcurrentReconciles int
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *Prober) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("etcdnode", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var en kubernetesimalv1alpha1.EtcdNode
	if err := r.Get(ctx, req.NamespacedName, &en); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	status, err := r.doReconcile(ctx, &en, en.Spec.DeepCopy(), en.Status.DeepCopy())
	if statusUpdateErr := r.updateStatus(ctx, &en, status); statusUpdateErr != nil {
		logger.Error(statusUpdateErr, "unable to update a status of an object")
		return ctrl.Result{}, statusUpdateErr
	}
	if err != nil {
		if errors.ShouldRequeue(err) {
			delay := errors.GetDelay(err)
			logger.V(2).Info(
				"Reconciliation will be requeued.",
				"reason", err,
				"delay", delay,
			)
			return ctrl.Result{
				RequeueAfter: delay,
			}, nil
		}
		logger.Error(err, "unable to process probing")
	}
	return ctrl.Result{RequeueAfter: getProbeInterval(status)}, nil
}

func (r *Prober) doReconcile(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()
	logger := log.FromContext(ctx)

	if !obj.GetDeletionTimestamp().IsZero() {
		logger.V(4).Info("EtcdNode is being deleted")
		return status, nil
	}

	if !status.IsProvisioned() {
		logger.V(4).Info("EtcdNode is not provisioned yet")
		return status, nil
	}

	if probed, err := probeEtcdMember(ctx, r.Client, r.EtcdClient, obj, spec, status); err != nil {
		status.WithReady(obj.GetGeneration(), false, err.Error()).DeepCopyInto(status)
		return status, fmt.Errorf("unable to probe an etcd member: %w", err)
	} else {
		if probed {
			logger.V(4).Info("Probing an etcd member was succeeded.")
		} else {
			logger.V(4).Info("Probing an etcd member was failed.")
		}
		status.WithReady(obj.GetGeneration(), probed, "").DeepCopyInto(status)
	}
	return status, nil
}

func (r *Prober) updateStatus(
	ctx context.Context,
	en *kubernetesimalv1alpha1.EtcdNode,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
	logger := log.FromContext(ctx)

	if !apiequality.Semantic.DeepEqual(status, &en.Status) {
		patch := client.MergeFrom(en.DeepCopy())
		status.DeepCopyInto(&en.Status)
		if err := r.Client.Status().Patch(ctx, en, patch); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("status couldn't be applied a patch: %w", err)
		}
		logger.V(2).Info("Status was updated.")
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Prober) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("etcdnode-prober").
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.MaxConcurrentReconciles)}).
		For(&kubernetesimalv1alpha1.EtcdNode{}, builder.WithPredicates(probeTriggers())).
		Complete(r)
}

// probeTriggers is what makes the prober probe a member at once, rather than at the end of its interval: a new
// object, and a change of the spec. A change of the status does not, so that neither the prober's own writes nor
// those of the reconciler bring the next probe forward. The interval comes from RequeueAfter alone, and after a
// restart every member is probed once.
func probeTriggers() predicate.Predicate {
	return predicate.GenerationChangedPredicate{}
}

func getProbeInterval(status *kubernetesimalv1alpha1.EtcdNodeStatus) time.Duration {
	const (
		probeIntervalOnNotReady = 5 * time.Second
		probeInterval           = 3 * time.Minute
	)

	if !status.IsReady() {
		return probeIntervalOnNotReady
	}
	return probeInterval
}
