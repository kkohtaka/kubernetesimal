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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controller/lastreport"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// Reconciler reconciles a Etcd object
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// Recorder records the events of Etcd objects. Nil records none.
	Recorder events.EventRecorder

	// nameConflicts holds, for each Etcd object, the conflict that the last event was recorded for.
	nameConflicts lastreport.Record

	// bootImageMissing holds, for each Etcd object without a boot image, when its last event was recorded (ETCD-214).
	bootImageMissing bootImageMissingRecord

	// KeySize is the size in bits of the RSA private keys of the certificates and of the SSH key pair that the
	// reconciler creates. Zero means 4096. The tests use a smaller size, which takes far less time to create.
	KeySize int

	// CertificateValidity is how long the client certificate of an Etcd object is valid (ETCD-190). The reconciler
	// replaces it once it is due for this validity (ETCD-192). Zero means pki.DefaultEtcdCertificateValidity.
	CertificateValidity time.Duration
}

// maxCertificateCheckDelay is the longest that the reconciler waits before it looks again whether a certificate is
// due, against jumps of the clock.
const maxCertificateCheckDelay = time.Hour

// certificateValidity returns the validity of the client certificate.
func (r *Reconciler) certificateValidity() time.Duration {
	if r.CertificateValidity <= 0 {
		return pki.DefaultEtcdCertificateValidity
	}
	return r.CertificateValidity
}

// untilDue returns how long the reconciler waits before it looks again whether a certificate that becomes due at a
// time is due: until that time, and no longer than maxCertificateCheckDelay.
func untilDue(dueAt time.Time) time.Duration {
	delay := time.Until(dueAt)
	if delay > maxCertificateCheckDelay {
		return maxCertificateCheckDelay
	}
	if delay < time.Second {
		return time.Second
	}
	return delay
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds/finalizers,verbs=update
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodedeployments,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodedeployments/status,verbs=get
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes/status,verbs=get
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances,verbs=get;list;watch
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// waitDelay is how long the reconciler waits before it looks again for something that it waits for and that does not
// say how long to wait. Some of what it waits for, such as a Secret that the user creates, is not watched, and without
// a delay the reconciler would never look again.
const waitDelay = 5 * time.Second

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("etcd", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)

	ctx = tracing.NewContext(ctx, r.Tracer)
	tracer := tracing.FromContext(ctx)

	var span trace.Span
	ctx, span = tracer.Start(ctx, "Reconcile")
	defer span.End()

	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, req.NamespacedName, &e); err != nil {
		if apierrors.IsNotFound(err) {
			r.nameConflicts.Forget(req.NamespacedName)
			r.bootImageMissing.forget(req.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	status, dueAt, err := r.doReconcile(ctx, &e, e.Spec.DeepCopy(), e.Status.DeepCopy())
	r.recordNameConflict(&e, status)
	bootImageMissingDelay := r.recordBootImageMissing(&e)
	// A status that could not be written fails the reconciliation, so that it is retried with backoff (ETCD-110).
	err = errors.WithStatusError(err, r.updateStatus(ctx, &e, status))
	if err != nil {
		return errors.Result(ctx, err, waitDelay)
	}
	return resultAfter(dueAt, bootImageMissingDelay), nil
}

// resultAfter returns the result of a reconciliation that succeeded: the Etcd object is looked at again when its client
// certificate becomes due (ETCD-192), which is the zero time when that is not known, and, when bootImageMissingDelay
// is not zero, in time to record the event of an object without a boot image again (ETCD-214), whichever comes first.
func resultAfter(dueAt time.Time, bootImageMissingDelay time.Duration) ctrl.Result {
	var result ctrl.Result
	if !dueAt.IsZero() {
		result.RequeueAfter = untilDue(dueAt)
	}
	if bootImageMissingDelay > 0 && (result.RequeueAfter == 0 || bootImageMissingDelay < result.RequeueAfter) {
		result.RequeueAfter = bootImageMissingDelay
	}
	return result
}

// recordBootImageMissing records the event BootImageMissing for an Etcd object that has no boot image and is not
// being deleted, as often as ETCD-214 asks, and returns how long the reconciler waits before it looks at the object
// again for it, or zero when the object has a boot image.
func (r *Reconciler) recordBootImageMissing(e *kubernetesimalv1alpha1.Etcd) time.Duration {
	if e.Spec.BootImage != nil || !e.GetDeletionTimestamp().IsZero() {
		r.bootImageMissing.forget(client.ObjectKeyFromObject(e))
		return 0
	}
	return r.bootImageMissing.warn(r.Recorder, e, time.Now())
}

// doReconcile takes a copy of the specification and of the status of an Etcd object, and returns its new status, and
// when its client certificate becomes due, or the zero time when that is not known.
func (r *Reconciler) doReconcile(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, time.Time, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()

	if obj.GetDeletionTimestamp().IsZero() {
		if !finalizer.HasFinalizer(obj) {
			if err := finalizer.SetFinalizer(ctx, r.Client, obj); err != nil {
				if apierrors.IsNotFound(err) {
					return status, time.Time{}, nil
				}
				return status, time.Time{}, fmt.Errorf("unable to set finalizer: %w", err)
			}
			return status, time.Time{}, errors.NewRequeueError("finalizer was set").WithDelay(time.Second)
		}
	} else {
		if finalizer.HasFinalizer(obj) {
			if newStatus, err := r.finalizeExternalResources(ctx, obj, status); err != nil {
				return newStatus, time.Time{}, err
			} else {
				status = newStatus
			}

			if err := finalizer.UnsetFinalizer(ctx, r.Client, obj); err != nil {
				if apierrors.IsNotFound(err) {
					return status, time.Time{}, nil
				}
				return status, time.Time{}, fmt.Errorf("unable to unset finalizer: %w", err)
			}
			return status, time.Time{}, errors.NewRequeueError("finalizer was unset").WithDelay(time.Second)
		}
		return status, time.Time{}, nil
	}

	newStatus, dueAt, err := r.reconcileExternalResources(ctx, obj, spec, status)
	if err != nil {
		if notOwned := k8s_object.AsNotOwned(err); notOwned != nil {
			// The object in the way is not one that the reconciler watches, so it looks again after a delay.
			return newStatus.WithNameConflict(obj.GetGeneration(), notOwned.Error()), time.Time{},
				errors.NewRequeueError("waiting for an object that the operator does not own to be gone").Wrap(err)
		}
		return newStatus, time.Time{}, err
	}
	return newStatus, dueAt, nil
}

// recordNameConflict records an event for an Etcd object when the condition NameConflict of its new status becomes
// True, or comes to name another object (ETCD-103). The event is not recorded again for a conflict that the status
// that was read already names, as after a restart, or that the last event was recorded for.
func (r *Reconciler) recordNameConflict(e *kubernetesimalv1alpha1.Etcd, status *kubernetesimalv1alpha1.EtcdStatus) {
	r.nameConflicts.Warn(r.Recorder, e, "NameConflict", "Reconcile", e.Status.NameConflict(), status.NameConflict())
}

func (r *Reconciler) finalizeExternalResources(
	ctx context.Context,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeExternalResources")
	defer span.End()

	if err := finalizeEtcdNodeDeployments(ctx, r.Client, obj); err != nil {
		return status, err
	}

	if newStatus, err := finalizeService(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeEndpointSlice(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeCACertificateSecret(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeClientCertificateSecret(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizePeerCertificateSecret(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeSSHKeyPairSecret(ctx, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	return status, nil
}

func (r *Reconciler) reconcileExternalResources(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, time.Time, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileExternalResources")
	defer span.End()

	if certificateRef, privateKeyRef, err := reconcileCACertificate(
		ctx,
		r.Client,
		r.Scheme,
		obj,
		spec,
		status,
		r.KeySize,
	); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare a CA certificate: %w", err)
	} else {
		status.CAPrivateKeyRef = privateKeyRef
		status.CACertificateRef = certificateRef
	}

	certificateRef, privateKeyRef, clientCertificateDueAt, err := reconcileClientCertificate(
		ctx,
		r.Client,
		r.Scheme,
		obj,
		status,
		r.KeySize,
		r.certificateValidity(),
	)
	if err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare a client certificate: %w", err)
	}
	status.ClientPrivateKeyRef = privateKeyRef
	status.ClientCertificateRef = certificateRef

	if certificateRef, privateKeyRef, err := reconcilePeerCertificate(
		ctx,
		r.Client,
		r.Scheme,
		obj,
		spec,
		status,
		r.KeySize,
	); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare a certificate for peer communication: %w", err)
	} else {
		status.PeerPrivateKeyRef = privateKeyRef
		status.PeerCertificateRef = certificateRef
	}

	if sshPrivateKeyRef, sshPublicKeyRef, err := reconcileSSHKeyPair(
		ctx,
		r.Client,
		r.Scheme,
		obj,
		spec,
		status,
		r.KeySize,
	); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare an SSH key-pair: %w", err)
	} else {
		status.SSHPrivateKeyRef = sshPrivateKeyRef
		status.SSHPublicKeyRef = sshPublicKeyRef
	}

	if serviceRef, err := reconcileService(ctx, r.Client, r.Scheme, obj); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare a service: %w", err)
	} else {
		status.ServiceRef = serviceRef
	}

	if endpointSliceRef, err := reconcileEndpointSlice(ctx, r.Client, r.Scheme, obj, spec, status); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare an endpoint slice: %w", err)
	} else {
		status.EndpointSliceRef = endpointSliceRef
	}

	if spec.BootImage == nil {
		// Only an object that an earlier release created with spec.imagePersistentVolumeClaimRef, which the schema no
		// longer has, is without a boot image. Its members keep the boot image that they were built from, and nothing
		// changes them until spec.bootImage is set (ETCD-213).
		readyReplicas, err := keptEtcdNodeDeploymentReadyReplicas(ctx, r.Client, obj)
		if err != nil {
			return status, time.Time{}, err
		}
		status.ReadyReplicas = readyReplicas
	} else if deployment, err := reconcileEtcdNodeDeployment(ctx, r.Client, r.Scheme, obj, spec, status); err != nil {
		return status, time.Time{}, fmt.Errorf("unable to prepare EtcdNodeDeployment: %w", err)
	} else {
		status.ReadyReplicas = deployment.Status.ReadyReplicas
	}

	// Every object of the Etcd object is its own. What is left to report is an object of a member that is not.
	conflict, err := getMemberNameConflict(ctx, r.Client, obj)
	if err != nil {
		return status, time.Time{}, err
	}
	status.WithNameConflict(obj.GetGeneration(), conflict).DeepCopyInto(status)
	return status, clientCertificateDueAt, nil
}

func (r *Reconciler) updateStatus(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
	status *kubernetesimalv1alpha1.EtcdStatus,
) error {
	status.Replicas = e.Spec.ReplicasOrDefault()

	switch {
	case !e.GetDeletionTimestamp().IsZero():
		status.Phase = kubernetesimalv1alpha1.EtcdPhaseDeleting
	case status.ReadyReplicas != e.Spec.ReplicasOrDefault():
		if status.HasBecomeReady() && !status.IsReady() {
			status.Phase = kubernetesimalv1alpha1.EtcdPhaseError
		} else {
			status.Phase = kubernetesimalv1alpha1.EtcdPhaseCreating
		}
	case status.IsReady():
		status.Phase = kubernetesimalv1alpha1.EtcdPhaseRunning
	default:
		status.Phase = kubernetesimalv1alpha1.EtcdPhaseError
	}

	return applyStatus(ctx, r.Client, e, status, ReconcilerFieldManager, reconcilerStatus)
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("etcd-reconciler").
		For(
			&kubernetesimalv1alpha1.Etcd{},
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
			&kubernetesimalv1alpha1.EtcdNodeDeployment{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Watches(
			&kubernetesimalv1alpha1.EtcdNode{},
			handler.EnqueueRequestsFromMapFunc(etcdOfNode),
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		// The EndpointSlice of the cluster Service lists the addresses that the VirtualMachineInstances of the
		// members report, which change without a change to their EtcdNodes (ETCD-035).
		Watches(
			&kubevirtv1.VirtualMachineInstance{},
			handler.EnqueueRequestsFromMapFunc(etcdOfMachine(mgr.GetClient())),
			builder.WithPredicates(machineAddressChanged),
		).
		Complete(r)
}

// etcdOfNode maps an EtcdNode to the Etcd object that it is a member of.
func etcdOfNode(_ context.Context, node client.Object) []reconcile.Request {
	name, ok := membership.EtcdName(node)
	if !ok {
		return nil
	}
	return []reconcile.Request{
		{NamespacedName: types.NamespacedName{Namespace: node.GetNamespace(), Name: name}},
	}
}
