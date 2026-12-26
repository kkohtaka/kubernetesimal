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
	"io"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// CommandRunner runs a command on the virtual machine of an etcd member, with stdin as its standard input. user is the
// user it logs in as, privateKey the key it logs in with, and hostKey the public host key that the machine is expected
// to have, as a line of an authorized_keys file. It returns an *ssh.ConnectError when the machine could not be
// reached, and another error when the command ran and failed.
type CommandRunner interface {
	Run(
		ctx context.Context,
		user string,
		privateKey, hostKey []byte,
		address string,
		port int,
		command string,
		stdin io.Reader,
	) error
}

// Reconciler reconciles a EtcdNode object
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// CommandRunner is how the reconciler reaches the virtual machines of etcd members.
	CommandRunner CommandRunner

	// EtcdClient is how the reconciler talks to etcd clusters, to remove members from them.
	EtcdClient etcdclient.Interface

	// KeySize is the size in bits of the RSA private keys of the certificates of members. Zero means the default of
	// the package pki.
	KeySize int

	// APIReader reads from the API server rather than from the cache. SetupWithManager sets it to the one of the
	// manager when it is nil.
	APIReader client.Reader

	// MaxConcurrentReconciles is how many etcd members are reconciled at the same time. Zero means the default.
	MaxConcurrentReconciles int
}

// defaultMaxConcurrentReconciles is how many objects a controller of this package works on at the same time, unless
// it is told otherwise. Reconciling an etcd member waits for its virtual machine, for minutes when the machine does
// not answer, and with one worker every other member would wait as well.
const defaultMaxConcurrentReconciles = 4

func maxConcurrentReconciles(configured int) int {
	if configured > 0 {
		return configured
	}
	return defaultMaxConcurrentReconciles
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcds,verbs=get;list;watch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=etcdnodes/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances/status,verbs=get
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch;create;delete

// waitDelay is how long the reconciler waits before it looks again for something that it waits for and that does not
// say how long to wait. Some of what it waits for, such as a Secret that the user creates, is not watched, and without
// a delay the reconciler would never look again.
const waitDelay = 5 * time.Second

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("etcd-node", req.NamespacedName)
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
	// A status that could not be written fails the reconciliation, so that it is retried with backoff (ETCD-110).
	err = errors.WithStatusError(err, r.updateStatus(ctx, &en, status))
	if err != nil {
		if errors.ShouldRequeue(err) {
			delay := errors.GetDelay(err)
			if delay <= 0 {
				delay = waitDelay
			}
			logger.V(2).Info(
				"Reconciliation will be requeued.",
				"reason", err,
				"delay", delay,
			)
			return ctrl.Result{
				RequeueAfter: delay,
			}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) doReconcile(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "doReconcile")
	defer span.End()

	if obj.GetDeletionTimestamp().IsZero() {
		if !finalizer.HasFinalizer(obj) {
			if err := finalizer.SetFinalizer(ctx, r.Client, obj); err != nil {
				if apierrors.IsNotFound(err) {
					return status, nil
				}
				return status, fmt.Errorf("unable to set finalizer: %w", err)
			}
			return status, errors.NewRequeueError("finalizer was set").WithDelay(time.Second)
		}
	} else {
		if finalizer.HasFinalizer(obj) {
			if newStatus, err := r.finalizeExternalResources(ctx, obj, spec, status); err != nil {
				return newStatus, err
			} else {
				status = newStatus
			}

			if err := finalizer.UnsetFinalizer(ctx, r.Client, obj); err != nil {
				if apierrors.IsNotFound(err) {
					return status, nil
				}
				return status, fmt.Errorf("unable to unset finalizer: %w", err)
			}
			return status, errors.NewRequeueError("finalizer was unset").WithDelay(time.Second)
		}
		return status, nil
	}

	if newStatus, err := r.reconcileExternalResources(ctx, obj, spec, status); err != nil {
		if notOwned := k8s_object.AsNotOwned(err); notOwned != nil {
			// The object in the way is not one that the reconciler watches, so it looks again after a delay.
			return newStatus.WithNameConflict(obj.GetGeneration(), notOwned.Error()),
				errors.NewRequeueError("waiting for an object that the operator does not own to be gone").Wrap(err)
		}
		return newStatus, err
	} else {
		status = newStatus
	}
	return status, nil
}

func (r *Reconciler) finalizeExternalResources(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeExternalResources")
	defer span.End()

	clusterDeleted, err := isClusterDeleted(ctx, r.Client, obj)
	if err != nil {
		return status, err
	}
	if clusterDeleted {
		// The cluster goes away as a whole, so its member is not asked to leave it. That would depend on the
		// machine and on the cluster, and neither may answer any more.
		log.FromContext(ctx).Info("Skip removing an etcd member since its Etcd object is being deleted.")
	} else if newStatus, err := finalizeEtcdMember(ctx, r.Client, r.EtcdClient, obj, spec, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeVirtualMachineInstance(ctx, r.APIReader, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if newStatus, err := finalizeDataDisk(ctx, r.APIReader, r.Client, obj, status); err != nil {
		return newStatus, err
	} else {
		status = newStatus
	}

	if err := finalizeHostKey(ctx, r.Client, obj); err != nil {
		return status, err
	}

	if err := finalizeMemberCertificates(ctx, r.Client, obj); err != nil {
		return status, err
	}

	return status, nil
}

// isClusterDeleted reports whether the Etcd object that an EtcdNode is a member of is being deleted or is gone. An
// EtcdNode whose labels name no Etcd object is not part of a cluster that is being deleted.
func isClusterDeleted(ctx context.Context, c client.Client, obj client.Object) (bool, error) {
	name, ok := membership.EtcdName(obj)
	if !ok {
		return false, nil
	}
	var e kubernetesimalv1alpha1.Etcd
	if err := c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &e); err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, fmt.Errorf("unable to get the Etcd object %s/%s: %w", obj.GetNamespace(), name, err)
	}
	return !e.DeletionTimestamp.IsZero(), nil
}

func (r *Reconciler) reconcileExternalResources(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileExternalResources")
	defer span.End()
	logger := log.FromContext(ctx)

	if serviceRef, err := reconcilePeerService(ctx, r.Client, r.Scheme, obj, spec, status); err != nil {
		return status, fmt.Errorf("unable to prepare a peer service: %w", err)
	} else {
		status.PeerServiceRef = serviceRef
	}

	if userDataRef, err := reconcileUserData(ctx, r.Client, r.Scheme, obj, spec); err != nil {
		return status, fmt.Errorf("unable to prepare a userdata: %w", err)
	} else {
		status.UserDataRef = userDataRef
	}

	if dataDiskRef, err := reconcileDataDisk(ctx, r.Client, r.Scheme, obj, spec); err != nil {
		return status, fmt.Errorf("unable to prepare a data disk: %w", err)
	} else {
		status.DataDiskRef = dataDiskRef
	}

	if vmiRef, err := reconcileVirtualMachineInstance(ctx, r.Client, r.Scheme, obj, spec, status); err != nil {
		return status, fmt.Errorf("unable to prepare a virtual machine instance: %w", err)
	} else {
		status.VirtualMachineInstanceRef = vmiRef
	}
	// Every object of the member up to its virtual machine is its own.
	status.WithNameConflict(obj.GetGeneration(), "").DeepCopyInto(status)

	if !status.IsProvisioned() {
		// The certificates of the member come before it is set up, and only then (ETCD-140, ETCD-160).
		tls, err := reconcileMemberCertificates(ctx, r.Client, r.Scheme, obj, spec, status, r.KeySize)
		if err != nil {
			if k8s_object.AsNotOwned(err) != nil {
				return status, err
			}
			status.WithProvisioned(obj.GetGeneration(), false, err.Error()).DeepCopyInto(status)
			return status, fmt.Errorf("unable to prepare the certificates of an etcd member: %w", err)
		}
		if err := provisionEtcdMember(ctx, r.Client, r.CommandRunner, r.EtcdClient, obj, spec, status, tls); err != nil {
			status.WithProvisioned(obj.GetGeneration(), false, err.Error()).DeepCopyInto(status)
			return status, fmt.Errorf("unable to provision an etcd member: %w", err)
		}
		status.WithProvisioned(obj.GetGeneration(), true, "").DeepCopyInto(status)
		logger.Info("Provisioning an etcd member was completed.")
	}

	return status, nil
}

func (r *Reconciler) updateStatus(
	ctx context.Context,
	en *kubernetesimalv1alpha1.EtcdNode,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
	switch {
	case !en.DeletionTimestamp.IsZero():
		status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseDeleting
	case status.IsReady():
		status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseRunning
	case status.HasBecomeReady():
		status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseError
	case status.IsProvisioned():
		status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseProvisioned
	default:
		status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseCreating
	}

	return applyStatus(ctx, r.Client, en, status, ReconcilerFieldManager, reconcilerStatus)
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("etcdnode-reconciler").
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.MaxConcurrentReconciles)}).
		For(
			&kubernetesimalv1alpha1.EtcdNode{},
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
			&corev1.PersistentVolumeClaim{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Owns(
			&kubevirtv1.VirtualMachineInstance{},
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Complete(r)
}
