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

// Package workernode holds the controller of WorkerNode objects: one node of a node pool, docs/specs/nodepool/spec.md.
// It creates the SSH host key, the cloud-init data, and the virtual machine of a node, checks the image of the node in
// its virtual machine over SSH, joins the node to the workload cluster with kubeadm join and a bootstrap token, and
// reports whether the node is ready: whether it passed the check and the Node object of the node in the workload
// cluster is ready. It reports a node whose virtual machine is lost, so that the node is replaced, and when a node is
// removed, it drains the Node of the node before it deletes the virtual machine, and then deletes the Node.
package workernode

import (
	"context"
	"fmt"
	"io"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/conditions"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	"github.com/kkohtaka/kubernetesimal/controllers/internal/guest"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

// ReconcilerFieldManager is the field manager under which the controller writes the status of a WorkerNode object.
const ReconcilerFieldManager = "kubernetesimal-workernode-reconciler"

const (
	// pollInterval is how often the controller reads the Node object of a node in the workload cluster. It watches
	// nothing there, and the status of a node pool follows its nodes within a minute (NP-123).
	pollInterval = 30 * time.Second
	// waitDelay is how long the controller waits before it looks again at what it waits for and does not watch, such
	// as an object with an expected name that it does not own.
	waitDelay = 5 * time.Second
	// defaultMaxConcurrentReconciles is how many nodes are reconciled at the same time, unless told otherwise, as for
	// etcd members.
	defaultMaxConcurrentReconciles = 4
	// adminKubeconfigSuffix is the suffix of the name of the Secret with the administrator's kubeconfig of a control
	// plane.
	adminKubeconfigSuffix = "-kubeconfig"
)

// CommandRunner runs a command in the virtual machine of a node, with stdin as its standard input. user is the user
// that it logs in as, privateKey the key that it logs in with, and hostKey the public host key, as a line of an
// authorized_keys file, that the SSH server of the machine has to prove that it holds before anything is sent to it.
// It returns an ssh.HostKeyError when the server does not, an ssh.ConnectError when it cannot connect otherwise, and
// an ssh.CommandError when the command ran and failed. Output does what Run does, and returns what the command printed
// on its standard output, also when it failed. ssh.Runner is the implementation that main.go uses.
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
	Output(
		ctx context.Context,
		user string,
		privateKey, hostKey []byte,
		address string,
		port int,
		command string,
		stdin io.Reader,
	) (string, error)
}

// Reconciler reconciles a WorkerNode object.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Tracer trace.Tracer

	// CommandRunner is how the reconciler reaches the virtual machines of the nodes.
	CommandRunner CommandRunner

	// WorkloadClients gives the clients of the workload clusters, in which the reconciler reads the Node objects.
	WorkloadClients workloadclient.Interface

	// APIReader reads from the API server rather than from the cache. SetupWithManager sets it to the one of the
	// manager when it is nil.
	APIReader client.Reader

	// MaxConcurrentReconciles is how many nodes are reconciled at the same time. Zero means the default.
	MaxConcurrentReconciles int
}

//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=workernodes/finalizers,verbs=update
//+kubebuilder:rbac:groups=kubernetesimal.kkohtaka.org,resources=controlplanes,verbs=get;list;watch
//+kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=kubevirt.io,resources=virtualmachineinstances,verbs=get;list;watch;create;update;patch;delete

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("workernode", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	ctx = tracing.NewContext(ctx, r.Tracer)
	ctx, span := tracing.FromContext(ctx).Start(ctx, "Reconcile")
	defer span.End()

	// The node is read from the API server, not from the cache. The cache may not show yet the status write of the
	// last reconciliation, and the reconciler acts on its status: without status.virtualMachineInstanceRef, a
	// virtual machine that is lost right after it was created looks like one that was never created, and would be
	// created again (NP-100); without the last attempt to join, the node would be joined again before the delay
	// after it (NP-085). The status is applied with ForceOwnership, so the older values of a cached copy would also
	// be written back. The reconciliations of one node do not overlap, so this read shows the last one.
	var node kubernetesimalv1alpha1.WorkerNode
	if err := r.APIReader.Get(ctx, req.NamespacedName, &node); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	status, err := r.doReconcile(ctx, &node)
	// A status that could not be written fails the reconciliation, so that it is retried with backoff.
	err = errors.WithStatusError(err, r.applyStatus(ctx, &node, status))
	return errors.Result(ctx, err, waitDelay)
}

func (r *Reconciler) doReconcile(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
) (*kubernetesimalv1alpha1.WorkerNodeStatus, error) {
	status := node.Status.DeepCopy()
	if !node.DeletionTimestamp.IsZero() {
		if !finalizer.HasFinalizer(node) {
			return status, nil
		}
		if err := r.finalize(ctx, node, status); err != nil {
			return status, err
		}
		if err := finalizer.UnsetFinalizer(ctx, r.Client, node); err != nil && !apierrors.IsNotFound(err) {
			return status, fmt.Errorf("unable to unset finalizer: %w", err)
		}
		return status, nil
	}
	if !finalizer.HasFinalizer(node) {
		if err := finalizer.SetFinalizer(ctx, r.Client, node); err != nil {
			if apierrors.IsNotFound(err) {
				return status, nil
			}
			return status, fmt.Errorf("unable to set finalizer: %w", err)
		}
		return status, errors.NewRequeueError("finalizer was set").WithDelay(time.Second)
	}

	lost, err := r.lostMachine(ctx, node, status)
	if err != nil {
		return status, err
	}
	if lost != "" {
		return status, r.reconcileLost(ctx, node, status, lost)
	}

	if err := r.reconcileObjects(ctx, node, status); err != nil {
		if notOwned := k8s_object.AsNotOwned(err); notOwned != nil {
			// The object in the way is not one that the reconciler watches, so it looks again after a delay.
			return status.WithNameConflict(node.Generation, notOwned.Error()),
				errors.NewRequeueError("waiting for an object that the operator does not own to be gone").Wrap(err)
		}
		return status, err
	}
	// Every object of the node up to its virtual machine is its own.
	status = status.WithNameConflict(node.Generation, "")

	cp, state, err := nodepool.GetControlPlane(ctx, r.Client, node.Namespace, node.Spec.ControlPlaneRef.Name)
	if err != nil {
		return status, err
	}
	if cp == nil {
		// The check needs the version of the control plane. The watch of the NodePool object does not reach the
		// node, so it looks again after a while.
		return status, errors.NewRequeueError("waiting for the ControlPlane object").WithDelay(pollInterval)
	}
	if err := r.reconcileImageCheck(ctx, node, cp, status); err != nil {
		if notOwned := k8s_object.AsNotOwned(err); notOwned != nil {
			return status.WithNameConflict(node.Generation, notOwned.Error()),
				errors.NewRequeueError("waiting for an object that the operator does not own to be gone").Wrap(err)
		}
		status.WithReady(node.Generation, false, "the image of the node has not been checked yet").DeepCopyInto(status)
		return status, err
	}
	if status.HasFailedImageCheck() {
		// The node is kept as it is (NP-021), and nothing changes it any more.
		status.WithReady(node.Generation, false, "the node failed the check of its image").DeepCopyInto(status)
		return status, nil
	}
	if status.WaitingForControlPlane() != "" {
		// The node keeps running and is checked again, until the control plane is at a version that accepts it
		// (NP-140). The watch of the NodePool object does not reach the node, so it looks again after a while.
		status.WithReady(node.Generation, false, "the node waits for its control plane").DeepCopyInto(status)
		return status, errors.NewRequeueError("waiting for the control plane to be at a version that accepts the node").
			WithDelay(pollInterval)
	}
	if state != nodepool.ControlPlaneAvailable {
		return status, errors.NewRequeueError("waiting for the control plane to be available").WithDelay(pollInterval)
	}

	return status, r.reconcileWorkload(ctx, node, cp, status)
}

// reconcileWorkload joins a node that has passed the check of its image to the workload cluster, and then sets its
// condition Ready from its Node object. It is called only while the control plane is available.
func (r *Reconciler) reconcileWorkload(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	workload, err := r.workloadClient(ctx, node)
	if err != nil {
		return err
	}
	joined, err := r.reconcileJoin(ctx, node, cp, workload, status)
	if err != nil || !joined {
		status.WithReady(node.Generation, false, "the node has not joined the workload cluster").DeepCopyInto(status)
		if err == nil {
			err = errors.NewRequeueError("waiting for the node to join").WithDelay(joinPollInterval)
		}
		return err
	}
	if err := r.reconcileReadiness(ctx, node, workload, status); err != nil {
		return err
	}
	return errors.NewRequeueError("polling the Node object").WithDelay(pollInterval)
}

// workloadClient returns a client of the workload cluster of a node, with the administrator's kubeconfig of its
// control plane.
func (r *Reconciler) workloadClient(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
) (client.Client, error) {
	var kubeconfig corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{
		Namespace: node.Namespace,
		Name:      node.Spec.ControlPlaneRef.Name + adminKubeconfigSuffix,
	}, &kubeconfig); err != nil {
		return nil, fmt.Errorf("unable to get the administrator's kubeconfig: %w", err)
	}
	workload, err := r.WorkloadClients.Client(&kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("unable to get a client of the workload cluster: %w", err)
	}
	return workload, nil
}

// reconcileObjects creates the SSH host key, the cloud-init data, and the virtual machine of a node, in that order,
// and records them in the status. The virtual machine is created only while the status names none.
func (r *Reconciler) reconcileObjects(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	hostKey, err := guest.ReconcileHostKey(ctx, r.Client, r.Scheme, node, hostKeyName(node), userDataName(node))
	if err != nil {
		return err
	}
	userData, err := reconcileUserData(ctx, r.Client, node, hostKey)
	if err != nil {
		return err
	}
	status.UserDataRef = &corev1.LocalObjectReference{Name: userData}
	if status.VirtualMachineInstanceRef != nil {
		// The virtual machine has been created, and lostMachine found it not lost. It is never created again
		// (NP-100): if it is gone by now, its deletion reached the cache after lostMachine read it, and the watch of
		// the VirtualMachineInstance wakes the reconciler, which then finds it lost.
		return nil
	}
	vmi, err := reconcileVirtualMachineInstance(ctx, r.Client, node, userData)
	if err != nil {
		return err
	}
	status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: vmi}
	return nil
}

// reconcileReadiness sets the condition Ready of a node that has passed the check of its image and joined from its Node
// object in the workload cluster. It is called only while the control plane is available.
func (r *Reconciler) reconcileReadiness(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	workload client.Client,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	var workloadNode corev1.Node
	if err := workload.Get(ctx, client.ObjectKey{Name: node.Name}, &workloadNode); err != nil {
		if apierrors.IsNotFound(err) {
			status.WithReady(node.Generation, false, "the node has not joined the workload cluster").DeepCopyInto(status)
			return nil
		}
		return fmt.Errorf("unable to get the Node %s: %w", node.Name, err)
	}
	for _, c := range workloadNode.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			status.WithReady(node.Generation, true, "").DeepCopyInto(status)
			return nil
		}
	}
	status.WithReady(node.Generation, false, "the Node is not ready").DeepCopyInto(status)
	return nil
}

// applyStatus applies the status of a WorkerNode object, unless it is as the object that was read already has it. A
// status of an object that is gone is not written, and is no error.
func (r *Reconciler) applyStatus(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	owned := func(s *kubernetesimalv1alpha1.WorkerNodeStatus) *ac.WorkerNodeStatusApplyConfiguration {
		configuration := ac.WorkerNodeStatus().WithConditions(conditions.ApplyConfigurations(s.Conditions,
			kubernetesimalv1alpha1.WorkerNodeConditionTypeReady,
			kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked,
			kubernetesimalv1alpha1.WorkerNodeConditionTypeJoined,
			kubernetesimalv1alpha1.WorkerNodeConditionTypeNameConflict,
			kubernetesimalv1alpha1.WorkerNodeConditionTypeDraining)...)
		configuration.UserDataRef = s.UserDataRef
		if s.BootstrapTokenID != "" {
			configuration.BootstrapTokenID = &s.BootstrapTokenID
		}
		if s.JoinAttempts != 0 {
			configuration.JoinAttempts = &s.JoinAttempts
		}
		configuration.LastJoinAttemptTime = s.LastJoinAttemptTime
		configuration.VirtualMachineInstanceRef = s.VirtualMachineInstanceRef
		return configuration
	}
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&node.Status)) {
		return nil
	}
	if err := r.Status().Apply(
		ctx,
		ac.WorkerNode(node.Name, node.Namespace).WithStatus(want),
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
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	concurrent := r.MaxConcurrentReconciles
	if concurrent <= 0 {
		concurrent = defaultMaxConcurrentReconciles
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("workernode-reconciler").
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrent}).
		For(&kubernetesimalv1alpha1.WorkerNode{}, builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Owns(&corev1.Secret{}, builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Owns(&kubevirtv1.VirtualMachineInstance{}, builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Complete(r)
}
