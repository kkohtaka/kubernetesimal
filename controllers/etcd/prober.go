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

package etcd

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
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

	// EtcdClient is how the prober talks to the etcd cluster.
	EtcdClient etcdclient.Interface

	// MaxConcurrentReconciles is how many etcd clusters are probed at the same time. Zero means the default.
	MaxConcurrentReconciles int

	// Recorder records the events of Etcd objects. Nil records none.
	Recorder events.EventRecorder

	// CertificateValidity is the validity of the certificates of the etcd clusters (ETCD-190), from which the prober
	// tells when a certificate is overdue (ETCD-217). Zero means pki.DefaultEtcdCertificateValidity.
	CertificateValidity time.Duration

	// unschedulable holds when the event of each member whose virtual machine cannot be scheduled was last recorded
	// (ETCD-230).
	unschedulable unschedulableRecord
}

// defaultMaxConcurrentProbes is how many etcd clusters are probed at the same time, unless the prober is told
// otherwise. Probing a cluster that does not answer takes seconds, and with one worker every other cluster would
// wait as well.
const defaultMaxConcurrentProbes = 4

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances,verbs=get;list;watch
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *Prober) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("etcd", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, req.NamespacedName, &e); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// The certificates are reported first, from the cache alone, so that neither etcd nor a probe that fails keeps the
	// report from being written (ETCD-217). Nothing is reported for an object that is being deleted (ETCD-216).
	status := e.Status.DeepCopy()
	var notify bool
	var nextOverdue time.Time
	if e.DeletionTimestamp.IsZero() {
		notify, nextOverdue = r.reportCertificates(ctx, &e, status)
		// A member whose virtual machine cannot be scheduled is missing from the member list, so the cluster is
		// probed every few seconds meanwhile, within the minute of ETCD-230 (getProbeInterval).
		r.reportUnschedulable(ctx, &e, time.Now())
	}
	// The event of ETCD-236 compares the condition that is written with the one in the status that was read, whose
	// message names the members that an earlier event named, also before a restart.
	storedDatabase := meta.FindStatusCondition(e.Status.Conditions,
		kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit).DeepCopy()
	status, err := r.doReconcile(ctx, &e, e.Spec.DeepCopy(), status)
	if statusUpdateErr := r.updateStatus(ctx, &e, status); statusUpdateErr != nil {
		logger.Error(statusUpdateErr, "unable to update a status of an object")
		return ctrl.Result{}, statusUpdateErr
	}
	if notify && r.Recorder != nil {
		condition := meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate)
		r.Recorder.Eventf(&e, nil, corev1.EventTypeWarning, CertificatesOverdueEventReason, "Probe", "%s",
			condition.Message)
	}
	database := meta.FindStatusCondition(status.Conditions,
		kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
	if r.Recorder != nil && notifiesDatabase(storedDatabase, database) {
		r.Recorder.Eventf(&e, nil, corev1.EventTypeWarning, databaseEventReason(database.Reason), "Probe", "%s",
			database.Message)
	}
	delay := getProbeInterval(status)
	if err != nil {
		if errors.ShouldRequeue(err) {
			delay = errors.GetDelay(err)
			logger.V(2).Info(
				"Reconciliation will be requeued.",
				"reason", err,
				"delay", delay,
			)
		} else {
			logger.Error(err, "unable to process probing")
		}
	}
	return ctrl.Result{RequeueAfter: untilOverdue(delay, nextOverdue)}, nil
}

// untilOverdue returns a delay until the next probe that is not later than the time at which the next reported
// certificate becomes overdue, so that it is reported within the minute of ETCD-217. A zero time changes nothing.
func untilOverdue(delay time.Duration, nextOverdue time.Time) time.Duration {
	if nextOverdue.IsZero() {
		return delay
	}
	return min(delay, max(time.Until(nextOverdue), time.Second))
}

func (r *Prober) doReconcile(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()
	logger := log.FromContext(ctx)

	if !obj.GetDeletionTimestamp().IsZero() {
		logger.V(4).Info("Etcd is being deleted")
		return status, nil
	}

	// The version is probed whatever the health of the cluster, so that the condition VersionUpToDate follows a
	// change within the minute of ETCD-206 also while the cluster is not healthy.
	err := r.probeHealth(ctx, obj, spec, status)
	if versionErr := probeVersion(ctx, r.Client, r.EtcdClient, obj, spec, status); versionErr != nil && err == nil {
		err = fmt.Errorf("unable to probe the version of an etcd: %w", versionErr)
	}
	return status, err
}

// probeHealth sets the conditions Ready and MembersHealthy of a status.
func (r *Prober) probeHealth(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) error {
	logger := log.FromContext(ctx)

	if probed, message, err := probeEtcd(ctx, r.Client, r.EtcdClient, obj, spec, status); err != nil {
		if message == "" {
			message = err.Error()
		}
		status.WithReady(obj.GetGeneration(), false, message).DeepCopyInto(status)
		return fmt.Errorf("unable to probe an etcd: %w", err)
	} else {
		if probed {
			logger.V(4).Info("Probing an etcd was succeeded.")
		} else {
			logger.V(4).Info("Probing an etcd was failed.")
		}
		status.WithReady(obj.GetGeneration(), probed, message).DeepCopyInto(status)
	}

	probe, err := probeEtcdMembers(ctx, r.Client, r.EtcdClient, obj, spec, status)
	switch {
	case err != nil:
		status.WithMembersUnhealthy(obj.GetGeneration(), kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
			err.Error()).DeepCopyInto(status)
		return fmt.Errorf("unable to probe etcd members: %w", err)
	case probe.reason == kubernetesimalv1alpha1.EtcdReasonMembersHealthy:
		logger.V(4).Info("Probing etcd members was succeeded.")
		status.WithMembersHealthy(obj.GetGeneration(), probe.message).DeepCopyInto(status)
	default:
		logger.V(4).Info("Probing etcd members was failed.", "reason", probe.reason)
		status.WithMembersUnhealthy(obj.GetGeneration(), probe.reason, probe.message).DeepCopyInto(status)
	}

	// Without a counted member, the stored condition stays as it is (ETCD-233).
	stored := meta.FindStatusCondition(status.Conditions,
		kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
	if reason, message, ok := databaseReport(probe.counted, probe.runs, stored); ok {
		status.WithDatabaseSizeWithinLimit(obj.GetGeneration(), reason, message).DeepCopyInto(status)
	}
	return nil
}

func (r *Prober) updateStatus(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
	status *kubernetesimalv1alpha1.EtcdStatus,
) error {
	return applyStatus(ctx, r.Client, e, status, ProberFieldManager, proberStatus)
}

// SetupWithManager sets up the controller with the Manager.
func (r *Prober) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("etcd-prober").
		WithOptions(controller.Options{MaxConcurrentReconciles: r.maxConcurrentReconciles()}).
		For(&kubernetesimalv1alpha1.Etcd{}, builder.WithPredicates(probeTriggers())).
		Owns(&corev1.Secret{}, builder.WithPredicates(clientCertificateChanged())).
		Watches(&kubernetesimalv1alpha1.EtcdNode{}, handler.EnqueueRequestsFromMapFunc(etcdOfMember),
			builder.WithPredicates(installedCertificatesChanged())).
		Complete(r)
}

// probeTriggers is what makes the prober probe a cluster at once, rather than at the end of its interval: a new
// object, and a change of the spec. A change of the status does not, so that neither the prober's own writes nor
// those of the reconciler bring the next probe forward. The interval comes from RequeueAfter alone, and after a
// restart every cluster is probed once. Besides, a replaced client certificate and a member whose installed
// certificates change bring the next probe forward, so that the report of the certificates follows them (ETCD-217,
// ETCD-220).
func probeTriggers() predicate.Predicate {
	return predicate.GenerationChangedPredicate{}
}

func (r *Prober) maxConcurrentReconciles() int {
	if r.MaxConcurrentReconciles > 0 {
		return r.MaxConcurrentReconciles
	}
	return defaultMaxConcurrentProbes
}

func getProbeInterval(status *kubernetesimalv1alpha1.EtcdStatus) time.Duration {
	const (
		probeIntervalOnNotReady = 5 * time.Second
		probeInterval           = 3 * time.Minute
	)

	if !status.IsReady() {
		return probeIntervalOnNotReady
	}
	if !status.AreMembersHealthy() {
		return probeIntervalOnNotReady
	}
	// The removal of the last old member and the raise of the cluster version of etcd change no object that the
	// prober watches, so a cluster whose version is not up to date is probed often (ETCD-205, ETCD-206).
	if !status.IsVersionUpToDate() {
		return probeIntervalOnNotReady
	}
	return probeInterval
}
