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

package removal

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-040 to NP-043, the drain of a node that is removed, and the reason DrainBlocked of NP-121. They
// remove the node of a pool of one by setting spec.replicas to zero.

var _ = Describe("Draining a node", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-040] [NP-041] [NP-043] marks the Node unschedulable, evicts its Pods except DaemonSet and static Pods, "+
		"deletes the virtual machine once they are gone, and then the Node", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "web", node, nptest.ReplicaSetPod)
		nptest.PodOn(ctx, namespace, "bare", node)
		nptest.PodOn(ctx, namespace, "agent", node, nptest.DaemonSetPod)
		nptest.PodOn(ctx, namespace, "static", node, nptest.StaticPod)
		nptest.PodOn(ctx, namespace, "elsewhere", "other-"+namespace, nptest.ReplicaSetPod)
		release := nptest.HoldMachine(ctx, namespace, node)

		nptest.Scale(ctx, pool, 0)
		Eventually(nptest.NodeObject(ctx, node), nptest.Within, harness.Interval).Should(nptest.BeCordoned())
		Eventually(nptest.PodState(ctx, namespace, "web"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		Eventually(nptest.PodState(ctx, namespace, "bare"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		Expect(nptest.Evictions(namespace, namespace, "web")()).To(BeNumerically(">=", 1))
		Expect(nptest.Evictions(namespace, namespace, "bare")()).To(BeNumerically(">=", 1))
		Eventually(func() (*kubernetesimalv1alpha1.WorkerNodeStatus, error) {
			current, err := nptest.WorkerNode(ctx, namespace, node)()
			return &current.Status, err
		}, nptest.Within, harness.Interval).Should(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.WorkerNodeConditionTypeDraining),
			HaveField("Status", metav1.ConditionTrue),
			HaveField("Reason", kubernetesimalv1alpha1.WorkerNodeReasonDraining),
		))))

		// The Pods are terminating, and the virtual machine is kept until they are gone.
		Consistently(nptest.MachineState(ctx, namespace, node), nptest.NoProgressFor, harness.Interval).Should(Equal(nptest.MachineRunning))
		for _, name := range []string{"agent", "static", "elsewhere"} {
			Expect(nptest.PodState(ctx, namespace, name)()).To(nptest.BeUntouched(), "the Pod %s was evicted", name)
			Expect(nptest.Evictions(namespace, namespace, name)()).To(BeZero(), "the Pod %s was evicted", name)
		}

		// Once the kubelet has removed them, the virtual machine is deleted, and the Node stays until it is gone.
		nptest.RemovePod(ctx, namespace, "web")
		nptest.RemovePod(ctx, namespace, "bare")
		Eventually(nptest.MachineState(ctx, namespace, node), nptest.Within, harness.Interval).Should(Equal(nptest.MachineDeleting))
		Consistently(nptest.NodeObject(ctx, node), nptest.NoProgressFor, harness.Interval).Should(Not(BeNil()))
		release()
		Eventually(nptest.NodeObject(ctx, node), nptest.Within, harness.Interval).Should(BeNil())
		Expect(nptest.MachineState(ctx, namespace, node)()).To(Equal(nptest.MachineGone))
		Eventually(nptest.WorkerNodeExists(ctx, namespace, node), nptest.Within, harness.Interval).Should(BeFalse())
		nptest.ExpectNoPodDeleted(namespace)
	})

	It("[NP-040] [NP-042] [NP-121] keeps the node while a PodDisruptionBudget refuses an eviction, tries again, "+
		"reports DrainBlocked, and goes on once the user changes what blocks it", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "guarded", node, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")

		nptest.Scale(ctx, pool, 0)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonDrainBlocked,
			SatisfyAll(ContainSubstring(node), ContainSubstring(namespace+"/guarded")),
		))
		current, err := nptest.WorkerNode(ctx, namespace, node)()
		Expect(err).NotTo(HaveOccurred())
		Expect(current.Status.Conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.WorkerNodeConditionTypeDraining),
			HaveField("Status", metav1.ConditionTrue),
			HaveField("Reason", kubernetesimalv1alpha1.WorkerNodeReasonDrainBlocked),
			HaveField("Message", ContainSubstring(namespace+"/guarded")),
		)))
		Eventually(nptest.Evictions(namespace, namespace, "guarded"), nptest.Within, harness.Interval).Should(BeNumerically(">=", 2),
			"the refused eviction was not tried again")
		Consistently(nptest.MachineState(ctx, namespace, node), nptest.NoProgressFor, harness.Interval).Should(Equal(nptest.MachineRunning))
		Expect(nptest.PodState(ctx, namespace, "guarded")()).To(nptest.BeUntouched())
		Expect(nptest.NodeObject(ctx, node)()).To(nptest.BeCordoned())

		nptest.UnblockEvictions(ctx, namespace, "guard")
		Eventually(nptest.PodState(ctx, namespace, "guarded"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "guarded")
		Eventually(nptest.MachineState(ctx, namespace, node), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		Eventually(nptest.NodeObject(ctx, node), nptest.Within, harness.Interval).Should(BeNil())
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		nptest.ExpectNoPodDeleted(namespace)
	})

	It("[NP-041] does not wait for the Pods of a Node that is not ready to terminate", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "web", node, nptest.ReplicaSetPod)
		nptest.MarkNode(ctx, node, false)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(1, 0))

		nptest.Scale(ctx, pool, 0)
		Eventually(nptest.MachineState(ctx, namespace, node), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		Eventually(nptest.NodeObject(ctx, node), nptest.Within, harness.Interval).Should(BeNil())
		// The test never removed the Pod: it was accepted for eviction, and is still terminating.
		Expect(nptest.PodState(ctx, namespace, "web")()).To(nptest.BeEvicted())
		Expect(nptest.Evictions(namespace, namespace, "web")()).To(BeNumerically(">=", 1))
	})

	It("[NP-070] [NP-042] stops a drain while the control plane is not nptest.Available, and goes on once it is", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "guarded", node, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")
		nptest.Scale(ctx, pool, 0)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonDrainBlocked, ContainSubstring(node)))

		nptest.MakeUnavailable(ctx, namespace)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable, ContainSubstring(nptest.ControlPlaneName)))
		writes := len(nptest.WritesFor(namespace))
		// What blocked the drain is gone, and still nothing is evicted or deleted.
		nptest.UnblockEvictions(ctx, namespace, "guard")
		Consistently(nptest.MachineState(ctx, namespace, node), nptest.NoProgressFor, harness.Interval).Should(Equal(nptest.MachineRunning))
		Expect(nptest.PodState(ctx, namespace, "guarded")()).To(nptest.BeUntouched())
		Expect(nptest.WritesFor(namespace)).To(HaveLen(writes), "the operator wrote into the nptest.Workload cluster")

		nptest.MakeAvailable(ctx, namespace)
		Eventually(nptest.PodState(ctx, namespace, "guarded"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "guarded")
		Eventually(nptest.MachineState(ctx, namespace, node), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		Eventually(nptest.NodeObject(ctx, node), nptest.Within, harness.Interval).Should(BeNil())
	})
})
