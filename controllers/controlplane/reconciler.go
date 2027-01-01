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
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/apiserverclient"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controller/lastreport"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/managementaddress"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

// Reconciler reconciles a ControlPlane object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// Recorder records the events of ControlPlane objects. Nil records none.
	Recorder events.EventRecorder

	// nameConflicts holds, for each ControlPlane object, the conflict that the last event was recorded for.
	nameConflicts lastreport.Record

	// KeySize is the size in bits of the RSA private keys that the reconciler creates. Zero means the default of
	// the pki package, 4096. The tests use a smaller size, which takes far less time to create.
	KeySize int

	// APIServerClient asks the API server of a control plane whether it is ready and for its version, and each
	// replica for the encryption configuration that it has loaded.
	APIServerClient apiserverclient.Interface
	// EtcdClient reads the values of the etcd cluster of a control plane in a check (CP-220). Without it, the
	// encryption configuration is not changed.
	EtcdClient etcdclient.Interface
	// encryptionChecks runs the checks of the etcd clusters, and checksOnce creates it.
	encryptionChecks *encryptionChecks
	checksOnce       sync.Once

	// WorkloadClients gives the clients of the workload clusters, which the reconciler writes the objects for joining
	// with (CP-150 to CP-154, CP-156, and CP-191).
	WorkloadClients workloadclient.Interface

	// ManagementAddresses gives the addresses of the management cluster that the operator sees. No add-on object is
	// written while spec.network.serviceCIDR or spec.network.podCIDR contains one of them (CP-163).
	ManagementAddresses managementaddress.Interface

	// AddonSources replace the rendering of Cilium, the list of retired add-on objects, and the configuration of the
	// add-ons that the package embeds or builds. Nil, as main.go leaves it, means the package's own. Only tests set it.
	AddonSources *AddonSources

	// Clock is the clock that the reconciler reads to tell how long the administrator's client certificate is still
	// valid, and that it issues a new one from. nil means the real clock.
	Clock clock.PassiveClock

	// CertificateValidity is how long the etcd client certificate of the API server is valid (CP-015, ETCD-190). The
	// reconciler replaces it once it is due for this validity (CP-024), on the real clock, not on Clock. Zero means
	// pki.DefaultEtcdCertificateValidity.
	CertificateValidity time.Duration

	// readyRetryDelay is how long the reconciler waits before it asks /readyz again (CP-062). Zero means
	// defaultReadyRetryDelay. Only tests set it.
	readyRetryDelay time.Duration
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

const (
	// waitDelay is how long the reconciler waits before it looks again for something that it waits for, such as an
	// object that is in the way and that the reconciler does not watch.
	waitDelay = 5 * time.Second

	// observeInterval is how long the reconciler waits after a pass before the next one, which asks the API server
	// again whether it is ready and for its version (CP-065).
	observeInterval = 10 * time.Second

	// readyRequests is how many requests for /readyz the reconciler makes at most in one pass while the condition
	// Available is True, and defaultReadyRetryDelay is how long it waits between two of them (CP-062). A Pod of the
	// API server that is asked to stop answers /readyz with 500 at once, while kube-proxy still sends new connections
	// to it for about a second; a request two seconds later goes to another Pod.
	readyRequests          = 3
	defaultReadyRetryDelay = 2 * time.Second

	// maxConcurrentReconciles is how many control planes are reconciled at the same time, so that an API server that
	// does not answer does not hold up the others.
	maxConcurrentReconciles = 4

	// minRetryDelay and maxRetryDelay bound the delay before a reconciliation that failed is tried again. The delay
	// doubles with each failure in a row, as with the default rate limiter of controller-runtime, whose cap of 1000
	// seconds is lowered so that an etcd client certificate that becomes overdue while every pass fails is reported
	// within the minute of CP-250.
	minRetryDelay = 5 * time.Millisecond
	maxRetryDelay = 30 * time.Second
)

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
			r.nameConflicts.Forget(req.NamespacedName)
			r.checks().forget(req.NamespacedName)
			r.WorkloadClients.Forget(types.NamespacedName{
				Namespace: req.Namespace, Name: req.Name + adminKubeconfigSuffix,
			})
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// The etcd client certificate is reported first, from the cache alone, so that no step that fails keeps the
	// report from being written. It is reported also while the object is being deleted, so that the condition follows
	// the generation that the deletion sets (CP-064), but no event is recorded then (CP-250).
	status := cp.Status.DeepCopy()
	notProgressingBefore := versionNotProgressing(&cp.Status)
	overdue := r.reportEtcdClientCertificate(ctx, &cp, status) && cp.DeletionTimestamp.IsZero()
	status, err := r.doReconcile(ctx, &cp, cp.Spec.DeepCopy(), status)
	r.recordNameConflict(&cp, status)
	// A status that could not be written fails the reconciliation, so that it is retried with backoff.
	statusErr := r.updateStatus(ctx, &cp, status)
	if overdue && statusErr == nil && r.Recorder != nil {
		condition := meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate)
		r.Recorder.Eventf(&cp, nil, corev1.EventTypeWarning, CertificateOverdueEventReason, "Reconcile", "%s",
			condition.Message)
	}
	if !notProgressingBefore && versionNotProgressing(status) && cp.DeletionTimestamp.IsZero() &&
		statusErr == nil && r.Recorder != nil {
		condition := meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
		r.Recorder.Eventf(&cp, nil, corev1.EventTypeWarning, VersionChangeNotProgressingEventReason, "Reconcile",
			"%s", condition.Message)
	}
	if firstEncrypted(&cp.Status, status) && cp.DeletionTimestamp.IsZero() && statusErr == nil && r.Recorder != nil {
		condition := meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
		r.Recorder.Eventf(&cp, nil, corev1.EventTypeNormal, DataEncryptedEventReason, "Reconcile", "%s",
			condition.Message)
	}
	err = errors.WithStatusError(err, statusErr)
	if err != nil {
		return errors.Result(ctx, err, waitDelay)
	}
	if !cp.GetDeletionTimestamp().IsZero() {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: observeInterval}, nil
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

	// The condition NameConflict says whether an object with an expected name is in the way, wherever the pass stops
	// (CP-103).
	conflict, err := r.findNameConflict(ctx, obj)
	if err != nil {
		return status, err
	}
	setNameConflict(status, obj.GetGeneration(), conflict)

	// Nothing is created for an object that is being deleted. What it owns is deleted before it goes (CP-090).
	if !obj.GetDeletionTimestamp().IsZero() {
		// A check of the etcd cluster ends with the object (CP-246).
		r.checks().forget(client.ObjectKeyFromObject(obj))
		withAvailable(status, obj.GetGeneration(), kubernetesimalv1alpha1.ControlPlaneReasonDeleting,
			"the ControlPlane object is being deleted")
		setAddonsReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonDeleting, "the ControlPlane object is being deleted")
		setTunnelReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonDeleting, "the ControlPlane object is being deleted")
		setDataEncrypted(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonDeleting, "The ControlPlane object is being deleted.")
		if finalizer.HasFinalizer(obj) {
			err = r.finalize(ctx, obj)
			if err == nil {
				if unsetErr := finalizer.UnsetFinalizer(ctx, r.Client, obj); unsetErr != nil &&
					!apierrors.IsNotFound(unsetErr) {
					err = fmt.Errorf("unable to unset the finalizer: %w", unsetErr)
				}
			}
		}
		if replicasErr := r.observeReplicas(ctx, obj, status); err == nil {
			err = replicasErr
		}
		// The condition VersionUpToDate is there once status.version has been written (CP-267).
		if status.Version != nil {
			conditionStatus, reason, message := versionUpToDate("", "", 0, true, &versionObservation{})
			setVersionUpToDate(status, obj.GetGeneration(), conditionStatus, reason, message)
		}
		return status, err
	}

	if !finalizer.HasFinalizer(obj) {
		if err := finalizer.SetFinalizer(ctx, r.Client, obj); err != nil {
			if apierrors.IsNotFound(err) {
				return status, nil
			}
			return status, fmt.Errorf("unable to set the finalizer: %w", err)
		}
	}

	// A check that was begun for a deleted ControlPlane object of the same name, or for the Etcd object that the object
	// named before, ends.
	r.checks().forgetOther(client.ObjectKeyFromObject(obj), obj.GetUID(), spec.EtcdRef.Name)

	// Each part gets the version that CP-264 allows it now (CP-265).
	plan, before, err := r.planVersions(ctx, obj, spec, status)
	if err != nil {
		return status, err
	}
	var observed *encryptionObservation
	waiting, err := r.reconcileParts(ctx, obj, spec, status, conflict, plan, before, &observed)
	if replicasErr := r.observeReplicas(ctx, obj, status); err == nil {
		err = replicasErr
	}
	if reportErr := r.reportEncryptionAfter(ctx, obj, spec, status, observed); err == nil {
		err = reportErr
	}
	// While the control plane waits for the etcd cluster, the condition Available says so, whatever the API server
	// answers (CP-062).
	var answered string
	if !waiting {
		answered = r.observeAPIServer(ctx, obj, spec, status)
	}
	workloadVersion := plan.workload
	if workloadVersion == "" {
		// The version in the workload cluster stays as it is, also when an object that carries it is written again
		// (CP-266).
		workloadVersion = before.workload
		if workloadVersion == "" && status.Version != nil {
			workloadVersion = *status.Version
		}
	}
	workload := r.reconcileWorkloadCluster(ctx, obj, spec, status, workloadVersion)
	if versionErr := r.reportVersion(ctx, obj, spec, status, answered, workload); err == nil {
		err = versionErr
	}
	return status, err
}

// reconcileWorkloadCluster writes the objects of the control plane into the workload cluster while the control plane
// is Available, and sets the conditions AddonsReady and TunnelReady. Nothing else waits for them, and a failure is
// retried on the next pass (CP-154, CP-182, CP-190). It returns the version in the workload cluster: the version that
// it wrote, when every write that carries it succeeded, the version that it reads back otherwise, or "" when it is not
// known (CP-061). The objects that carry the version are written with version, and not at all while it is "".
func (r *Reconciler) reconcileWorkloadCluster(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	version string,
) string {
	if !meta.IsStatusConditionTrue(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable) {
		setAddonsReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable, "the condition Available is False")
		setTunnelReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable, "the condition Available is False")
		return ""
	}
	logger := log.FromContext(ctx)
	if version == "" {
		r.reconcileAddons(ctx, obj, spec, status, false)
		return r.readWorkloadVersion(ctx, obj)
	}
	spec = withVersion(spec, version)
	if err := r.writeObjectsForJoining(ctx, obj, spec); err != nil {
		logger.Error(err, "The objects for joining could not be written to the workload cluster.")
		// The workload cluster is not reached, so it is not asked what it has either.
		r.reconcileAddons(ctx, obj, spec, status, true)
		return ""
	}
	if r.reconcileAddons(ctx, obj, spec, status, true) {
		return version
	}
	return r.readWorkloadVersion(ctx, obj)
}

// reconcileAddons writes the add-on objects and the objects of the tunnel into the workload cluster of a control plane
// that is Available, and sets the conditions AddonsReady and TunnelReady. The add-on objects, which carry the version,
// are written only when writeVersioned is true. It returns whether the add-on objects were all written.
func (r *Reconciler) reconcileAddons(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	writeVersioned bool,
) bool {
	logger := log.FromContext(ctx)
	// No add-on is installed while a range contains a management address (CP-163).
	if overlap := managementAddressInRanges(r.ManagementAddresses.Addresses(), spec); overlap != "" {
		setAddonsReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap, overlap)
		setTunnelReady(status, obj.GetGeneration(), metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap, overlap)
		return false
	}
	written := writeVersioned
	if !writeVersioned {
		logger.V(2).Info("The add-on objects are not written while the version in the workload cluster is not known.")
	} else if err := r.writeAddonObjects(ctx, obj, spec); err != nil {
		logger.Error(err, "The add-on objects could not be written to the workload cluster.")
		written = false
	}
	if err := r.writeTunnelObjects(ctx, obj, spec); err != nil {
		logger.Error(err, "The objects of the tunnel could not be written to the workload cluster.")
	}
	if err := r.observeAddons(ctx, obj, spec.Network.Plugin, status); err != nil {
		logger.V(2).Info("The add-ons of the workload cluster could not be read.", "reason", err)
	}
	return written
}

// reconcileParts creates or updates the objects of a control plane in order, and stops at the first one that cannot
// be. It returns true when the control plane waits for the etcd cluster, which it has then set the condition
// Available for. When it gets to the step of the encryption configuration, it sets observed to what it observed of
// the encryption.
func (r *Reconciler) reconcileParts(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	conflict *k8s_object.NotOwnedError,
	plan versionPlan,
	before *versionObservation,
	observed **encryptionObservation,
) (bool, error) {
	if err := r.reconcileSecrets(ctx, obj, spec); err != nil {
		return false, notOwnedAsRequeue(err)
	}

	// The endpoint does not wait for the etcd cluster or for a replica of the API server (CP-051).
	if err := r.reconcileEndpoint(ctx, obj, spec); err != nil {
		return false, notOwnedAsRequeue(err)
	}

	// The administrator's kubeconfig needs the endpoint and nothing else (CP-052).
	if err := r.reconcileAdminKubeconfig(ctx, obj, spec); err != nil {
		return false, notOwnedAsRequeue(err)
	}

	// While an object with an expected name is in the way, no replica is started or changed (CP-102).
	if conflict != nil {
		return false, notOwnedAsRequeue(conflict)
	}

	// Only one control plane gets the etcd cluster of an Etcd object (CP-023).
	holder, err := r.etcdHolder(ctx, obj, spec)
	if err != nil {
		return false, err
	}
	if holder != obj.GetName() {
		// No check reads an etcd cluster that another control plane has.
		r.checks().forget(client.ObjectKeyFromObject(obj))
		withAvailable(status, obj.GetGeneration(), kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse,
			fmt.Sprintf("the ControlPlane object %s has the etcd cluster of the Etcd object %s", holder,
				spec.EtcdRef.Name))
		return true, errors.NewRequeueError("waiting for the etcd cluster").WithDelay(waitDelay)
	}

	// Once the API server has been started, it is neither stopped nor changed because of the Etcd object (CP-020):
	// the Deployment keeps the authority of the etcd cluster that it was started with.
	deployment, err := k8s_deployment.Get(ctx, r.Client, obj, obj.GetName()+apiServerServiceSuffix,
		obj.GetNamespace())
	if err != nil {
		return false, notOwnedAsRequeue(err)
	}
	var etcdAuthority *corev1.SecretKeySelector
	if deployment != nil {
		etcdAuthority = etcdAuthorityOfDeployment(deployment)
	}
	if etcdAuthority == nil {
		// Nothing that needs the etcd cluster is created before the Etcd object is ready (CP-020).
		authority, waiting, err := r.readyEtcd(ctx, obj, spec)
		if err != nil {
			return false, err
		}
		if authority == nil {
			withAvailable(status, obj.GetGeneration(), kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd,
				waiting)
			return true, errors.NewRequeueError(waiting).WithDelay(waitDelay)
		}
		etcdAuthority = authority.certificate
	}

	if err := r.reconcileEtcdClient(ctx, obj, spec); err != nil {
		return false, notOwnedAsRequeue(err)
	}

	// The encryption keys come before the first replica (CP-210).
	encryptionConfig, err := r.reconcileEncryptionConfig(ctx, obj, spec, deployment)
	if err != nil {
		return false, notOwnedAsRequeue(err)
	}

	if err := r.reconcileAPIServer(ctx, obj, withVersion(spec, plan.apiServer), etcdAuthority, encryptionConfig,
		earlierVersions(before.apiServer, plan.apiServer)); err != nil {
		return false, notOwnedAsRequeue(err)
	}
	if err := r.reconcileControllerManagerAndScheduler(ctx, obj, withVersion(spec, plan.controllerManager),
		withVersion(spec, plan.scheduler), earlierVersions(before.controllerManager, plan.controllerManager),
		earlierVersions(before.scheduler, plan.scheduler)); err != nil {
		return false, notOwnedAsRequeue(err)
	}
	if encryptionConfig != "" {
		o, err := r.observeEncryption(ctx, obj, spec)
		if err != nil {
			return false, err
		}
		*observed = o
		if err := r.reconcileEncryptionStep(ctx, obj, spec, etcdAuthority, o, status.Encryption); err != nil {
			return false, err
		}
	}
	return false, nil
}

// notOwnedAsRequeue turns an error about an object in the way that the ControlPlane object does not own into a
// RequeueError, because the reconciler does not watch that object and has to look again after a delay. Any other
// error is returned as it is.
func notOwnedAsRequeue(err error) error {
	if k8s_object.AsNotOwned(err) != nil {
		return errors.NewRequeueError("waiting for an object that the operator does not own to be gone").
			Wrap(err).WithDelay(waitDelay)
	}
	return err
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(
		context.Background(), &kubernetesimalv1alpha1.ControlPlane{}, etcdRefIndex, etcdRefOf,
	); err != nil {
		return err
	}
	// The checks of the etcd clusters run in the background, and stop with the manager.
	if err := mgr.Add(r.checks()); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("controlplane-reconciler").
		WithOptions(controller.Options{
			MaxConcurrentReconciles: maxConcurrentReconciles,
			RateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[ctrl.Request](
				minRetryDelay, maxRetryDelay),
		}).
		For(
			&kubernetesimalv1alpha1.ControlPlane{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Owns(
			&corev1.Secret{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Owns(
			&corev1.Service{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Owns(
			&appsv1.Deployment{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		// The others on the same Etcd object, for the one that goes on when the one that has it is gone (CP-023).
		Watches(
			&kubernetesimalv1alpha1.ControlPlane{},
			handler.EnqueueRequestsFromMapFunc(r.controlPlanesOfSameEtcd),
		).
		Watches(
			&kubernetesimalv1alpha1.Etcd{},
			handler.EnqueueRequestsFromMapFunc(r.controlPlanesOfEtcd),
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Complete(r)
}
