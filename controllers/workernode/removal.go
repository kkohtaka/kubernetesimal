/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package workernode

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/drain"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
)

// drainPollInterval is how often the controller runs a round of the drain of a node, until nothing is left to evict.
// A refused eviction is tried again after it (NP-042), and the status of a node pool follows the drain within a minute
// (NP-051, NP-123).
const drainPollInterval = 10 * time.Second

// lostMachine returns why the virtual machine of a node is lost, or "" while it is not (NP-100). The virtual machine
// of a node is lost once the controller has created it, and its VirtualMachineInstance no longer exists, is not the
// node's, or has the phase Succeeded or Failed: KubeVirt never starts a VirtualMachineInstance again. A node that was
// found lost stays so.
func (r *Reconciler) lostMachine(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) (string, error) {
	if status.IsVMLost() {
		return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.WorkerNodeConditionTypeReady).Message, nil
	}
	if status.VirtualMachineInstanceRef == nil {
		return "", nil
	}
	name := status.VirtualMachineInstanceRef.Name
	var vmi kubevirtv1.VirtualMachineInstance
	err := r.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: name}, &vmi)
	if apierrors.IsNotFound(err) {
		// The cache may not show a VirtualMachineInstance that was created a moment ago.
		err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: name}, &vmi)
	}
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Sprintf("the VirtualMachineInstance %s no longer exists", name), nil
	case err != nil:
		return "", fmt.Errorf("unable to get the VirtualMachineInstance %s: %w", name, err)
	case !metav1.IsControlledBy(&vmi, node):
		return fmt.Sprintf("the VirtualMachineInstance %s is no longer the one of the node", name), nil
	case vmi.Status.Phase == kubevirtv1.Succeeded || vmi.Status.Phase == kubevirtv1.Failed:
		return fmt.Sprintf("the VirtualMachineInstance %s has the phase %s", name, vmi.Status.Phase), nil
	}
	return "", nil
}

// reconcileLost records that the virtual machine of a node is lost, so that the node is removed and replaced (NP-100).
// The virtual machine is not created again. While the control plane is not available, nodes are neither removed nor
// created (NP-070), so the node is not marked lost before it is.
func (r *Reconciler) reconcileLost(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
	lost string,
) error {
	if status.IsVMLost() {
		return nil
	}
	_, state, err := nodepool.GetControlPlane(ctx, r.Client, node.Namespace, node.Spec.ControlPlaneRef.Name)
	if err != nil {
		return err
	}
	if state != nodepool.ControlPlaneAvailable {
		status.WithReady(node.Generation, false, lost).DeepCopyInto(status)
		return errors.NewRequeueError("waiting for the control plane to be available to replace the node").
			WithDelay(pollInterval)
	}
	log.FromContext(ctx).Info("The virtual machine of the node is lost, and the node is replaced.", "reason", lost)
	status.WithVMLost(node.Generation, lost).DeepCopyInto(status)
	return nil
}

// finalize removes a node whose WorkerNode object is being deleted: it drains the Node of the node (NP-040 to
// NP-042), deletes the virtual machine, and then the Node object and the bootstrap token of the node in the workload
// cluster (NP-043), and the Secrets of the node. It returns a RequeueError until it has finished.
//
// The drain and the writes into the workload cluster need the control plane to be available. While it is not, nothing
// is written into the workload cluster (NP-070), and a node that may have joined is removed without a drain only when
// its NodePool object is being deleted or is gone (NP-111). Otherwise it waits for the control plane. A node that
// never ran kubeadm join has nothing there, and is removed without a drain.
func (r *Reconciler) finalize(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	_, state, err := nodepool.GetControlPlane(ctx, r.Client, node.Namespace, node.Spec.ControlPlaneRef.Name)
	if err != nil {
		return err
	}
	available := state == nodepool.ControlPlaneAvailable
	notDrained := "the node has not joined the workload cluster"
	if !available && (status.HasJoined() || status.JoinAttempts > 0) {
		poolDeleted, err := nodepool.IsPoolDeleted(ctx, r.APIReader, node.Namespace, node.Labels[nodepool.PoolLabel])
		if err != nil {
			return err
		}
		if !poolDeleted {
			return errors.NewRequeueError("waiting for the control plane to be available to remove the node").
				WithDelay(pollInterval)
		}
		notDrained = "the node pool is being deleted while its control plane is not available"
	}
	var workload client.Client
	if available {
		if workload, err = r.workloadClient(ctx, node); err != nil {
			return err
		}
	}

	if !status.IsDrained() {
		if workload == nil {
			status.WithDrained(node.Generation, notDrained).DeepCopyInto(status)
		} else if err := r.drain(ctx, node, workload, status); err != nil {
			return err
		}
	}

	if err := finalizeMachine(ctx, r.APIReader, r.Client, node); err != nil {
		return err
	}

	if workload != nil {
		if err := deleteWorkloadNode(ctx, workload, node.Name); err != nil {
			return err
		}
		if status.BootstrapTokenID != "" {
			if err := deleteBootstrapToken(ctx, workload, status.BootstrapTokenID); err != nil {
				return err
			}
			status.BootstrapTokenID = ""
		}
	}
	return finalizeSecrets(ctx, r.APIReader, r.Client, node)
}

// drain runs one round of the drain of the Node of a node, and records it in the condition Draining. It returns a
// RequeueError until nothing is left to evict. The Node of a node whose virtual machine is lost is drained as one
// that is not ready (NP-101).
func (r *Reconciler) drain(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	workload client.Client,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	var opts []drain.Option
	if status.IsVMLost() {
		opts = append(opts, drain.AsNotReady())
	}
	result, err := drain.Node(ctx, workload, node.Name, WorkloadFieldManager, opts...)
	if err != nil {
		return fmt.Errorf("unable to drain the node: %w", err)
	}
	if result.Done() {
		log.FromContext(ctx).Info("The node has been drained.")
		status.WithDrained(node.Generation, "nothing is left to evict from the node").DeepCopyInto(status)
		return nil
	}
	blocked := ""
	if len(result.Refused) > 0 {
		pods := make([]string, 0, len(result.Refused))
		for _, refusal := range result.Refused {
			pods = append(pods, refusal.Pod.String())
		}
		blocked = fmt.Sprintf("the eviction of the Pods %s on the node %s was refused: %s",
			strings.Join(pods, ", "), node.Name, result.Refused[0].Message)
		log.FromContext(ctx).Info("The drain of the node is blocked.", "pods", pods)
	}
	status.WithDraining(node.Generation, blocked).DeepCopyInto(status)
	return errors.NewRequeueError("waiting for the Pods of the node to be evicted").WithDelay(drainPollInterval)
}

// deleteWorkloadNode deletes the Node object of a name from the workload cluster, unless it does not exist.
func deleteWorkloadNode(ctx context.Context, workload client.Client, name string) error {
	var node corev1.Node
	if err := workload.Get(ctx, client.ObjectKey{Name: name}, &node); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to get the Node %s: %w", name, err)
	}
	if err := workload.Delete(ctx, &node); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("unable to delete the Node %s: %w", name, err)
	}
	log.FromContext(ctx).Info("The Node was deleted from the workload cluster.")
	return nil
}
