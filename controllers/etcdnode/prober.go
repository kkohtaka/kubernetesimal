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
	stderrors "errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_vmi "github.com/kkohtaka/kubernetesimal/k8s/vmi"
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

	// SecondTryDelay is how long the prober waits after a health check of a ready member failed before it makes the
	// second one (ETCD-251). Zero means the default of one second.
	SecondTryDelay time.Duration
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances,verbs=get;list;watch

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
	if stderrors.Is(err, errProbeCancelled) {
		// Nothing is written: the first failure of a ready member is not a result (ETCD-251).
		logger.V(2).Info("Probing an etcd member was cancelled before its second health check.")
		return ctrl.Result{RequeueAfter: r.secondTryDelay()}, nil
	}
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

	if unschedulable, err := machineUnschedulable(ctx, r.Client, obj, status); err != nil {
		return status, err
	} else if unschedulable {
		// Said before any other check, whether the member was set up or not (ETCD-230). The text of the scheduler is
		// not copied, since it can differ from one attempt to the next (ETCD-115).
		status.WithReady(obj.GetGeneration(), false, unschedulableMessage).DeepCopyInto(status)
		return status, nil
	}

	if !status.IsProvisioned() {
		// A member that was never set up is not ready either, and says so (ETCD-115). Its health is not checked.
		logger.V(4).Info("EtcdNode is not provisioned yet")
		status.WithReady(obj.GetGeneration(), false, "the etcd member has not been set up yet").DeepCopyInto(status)
		return status, nil
	}

	if reason, err := notSetUpInItsMachine(ctx, r.Client, obj, status); err != nil {
		return status, err
	} else if reason != "" {
		// The member is not ready until it is set up in its current virtual machine, with the peer URL of its
		// address (ETCD-175, ETCD-177, ETCD-178).
		status.WithReady(obj.GetGeneration(), false, reason).DeepCopyInto(status)
		return status, nil
	}

	// The message of a member that is not ready says why (ETCD-115).
	probed, why, err := r.probe(ctx, obj, spec, status)
	switch {
	case stderrors.Is(err, errProbeCancelled):
		return status, err
	case stderrors.Is(err, errMemberIsLearner):
		// A learner is not ready (the term "ready"). That is a state of the member, not an error of the operator.
		status.WithReady(obj.GetGeneration(), false, why).DeepCopyInto(status)
	case err != nil:
		if why == "" {
			why = err.Error()
		}
		status.WithReady(obj.GetGeneration(), false, why).DeepCopyInto(status)
		return status, fmt.Errorf("unable to probe an etcd member: %w", err)
	default:
		if probed {
			logger.V(4).Info("Probing an etcd member was succeeded.")
			why = ""
		} else {
			logger.V(4).Info("Probing an etcd member was failed.", "reason", why)
		}
		status.WithReady(obj.GetGeneration(), probed, why).DeepCopyInto(status)
	}
	return status, nil
}

// defaultSecondTryDelay is how long the prober waits after a health check of a ready member failed before it makes the
// second one, unless SecondTryDelay says otherwise (ETCD-251, decision 145).
const defaultSecondTryDelay = time.Second

// errProbeCancelled is returned when the context of a probe is cancelled while the prober waits for the second health
// check of a ready member. The probe then has no result, and nothing is written.
var errProbeCancelled = stderrors.New("probing an etcd member was cancelled before its second health check")

func (r *Prober) secondTryDelay() time.Duration {
	if r.SecondTryDelay > 0 {
		return r.SecondTryDelay
	}
	return defaultSecondTryDelay
}

// probe makes the health check of a member, and reports whether the member is ready as probeEtcdMember does. When the
// member was ready and the health check fails, it makes the whole health check a second time, after a wait, with what
// the Service and the Secrets hold then, and the second one is the result (ETCD-251, ETCD-252). A member that was not
// ready, and a member whose Service or Secrets cannot be read, get one health check or none (ETCD-253).
func (r *Prober) probe(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (bool, string, error) {
	wasReady := status.IsReady()
	target, why, err := memberHealthTarget(ctx, r.Client, obj, spec, status)
	if err != nil {
		return false, why, err
	}
	ready, why, err := checkMemberHealth(ctx, r.EtcdClient, target)
	if ready || !wasReady {
		return ready, why, err
	}

	reason := why
	if err != nil {
		reason = err.Error()
	}
	log.FromContext(ctx).Info("The health check of a ready etcd member failed, and is made a second time.",
		"reason", reason)
	timer := time.NewTimer(r.secondTryDelay())
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, "", fmt.Errorf("%w: %w", errProbeCancelled, ctx.Err())
	case <-timer.C:
	}

	// The TLS configuration is built again, so that a client certificate that was replaced in the meantime is the one
	// that the second health check presents.
	target, why, err = memberHealthTarget(ctx, r.Client, obj, spec, status)
	if err != nil {
		return false, why, err
	}
	return checkMemberHealth(ctx, r.EtcdClient, target)
}

// unschedulableMessage is the message of the condition Ready of a member whose virtual machine cannot be scheduled
// (ETCD-230).
const unschedulableMessage = "the virtual machine of the etcd member cannot be scheduled"

// machineUnschedulable reports whether the virtual machine of a member cannot be scheduled (ETCD-229). A member
// without a virtual machine has none that cannot be scheduled.
func machineUnschedulable(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (bool, error) {
	if status.VirtualMachineInstanceRef == nil {
		return false, nil
	}
	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.VirtualMachineInstanceRef.Name},
		&vmi,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("unable to get the VirtualMachineInstance of an etcd member: %w", err)
	}
	return k8s_vmi.IsUnschedulable(&vmi), nil
}

// notSetUpInItsMachine returns why a member that was set up is not set up in its current virtual machine, or nothing
// when it is. The reconciler records the UID of the virtual machine that a member was set up in only once it is set
// up and has the peer URL of its address, so a member whose virtual machine was created again is not ready until then.
// A member that records no UID was set up by a version before this one, and its reconciler records the UID of its
// virtual machine without a setup (decision 56).
func notSetUpInItsMachine(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (string, error) {
	if status.ProvisionedVirtualMachineInstanceUID == "" || status.VirtualMachineInstanceRef == nil {
		return "", nil
	}
	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.VirtualMachineInstanceRef.Name},
		&vmi,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return "the virtual machine of the etcd member is gone", nil
		}
		return "", fmt.Errorf("unable to get the VirtualMachineInstance of an etcd member: %w", err)
	}
	if vmi.UID != status.ProvisionedVirtualMachineInstanceUID {
		return "the etcd member has not been set up in its current virtual machine", nil
	}
	return "", nil
}

func (r *Prober) updateStatus(
	ctx context.Context,
	en *kubernetesimalv1alpha1.EtcdNode,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
	return applyStatus(ctx, r.Client, en, status, ProberFieldManager, proberStatus)
}

// SetupWithManager sets up the controller with the Manager.
func (r *Prober) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("etcdnode-prober").
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.MaxConcurrentReconciles)}).
		For(&kubernetesimalv1alpha1.EtcdNode{}, builder.WithPredicates(probeTriggers())).
		Watches(
			&kubevirtv1.VirtualMachineInstance{},
			handler.EnqueueRequestForOwner(
				mgr.GetScheme(), mgr.GetRESTMapper(), &kubernetesimalv1alpha1.EtcdNode{}, handler.OnlyControllerOwner()),
			builder.WithPredicates(machineTriggers()),
		).
		Complete(r)
}

// machineTriggers is what makes the prober probe a member at once when something happens to its virtual machine: the
// virtual machine is created, deleted, changes its phase, or comes to be or stops being unschedulable (ETCD-230). A member whose virtual machine is gone, or is a new one
// that it has not been set up in, is then not ready at once, rather than at the end of the interval of a ready member.
func machineTriggers() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(event.CreateEvent) bool { return true },
		DeleteFunc: func(event.DeleteEvent) bool { return true },
		UpdateFunc: func(e event.UpdateEvent) bool {
			before, ok := e.ObjectOld.(*kubevirtv1.VirtualMachineInstance)
			if !ok {
				return false
			}
			after, ok := e.ObjectNew.(*kubevirtv1.VirtualMachineInstance)
			return ok && (before.Status.Phase != after.Status.Phase ||
				k8s_vmi.IsUnschedulable(before) != k8s_vmi.IsUnschedulable(after))
		},
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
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
