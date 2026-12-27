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

package joining

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-070 to NP-072: what the operator does while the control plane of a node pool is not
// available, how node pools that wait hold up nothing else, and what a restart of the operator does to the nodes.

var _ = Describe("Waiting for the control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	generation := func(pool *kubernetesimalv1alpha1.NodePool) func() (int64, error) {
		return func() (int64, error) {
			current, err := nptest.GetPool(ctx, pool)()
			return current.Generation, err
		}
	}

	It("[NP-070] creates no node while the ControlPlane object does not exist, and continues within a minute after it "+
		"becomes available", func() {
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		Consistently(nptest.MachineNames(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(BeEmpty())
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(BeEmpty())
		before, err := generation(pool)()
		Expect(err).NotTo(HaveOccurred())

		nptest.AvailableControlPlane(ctx, namespace)
		nptest.WaitForMachines(ctx, pool, 1)
		Expect(generation(pool)()).To(Equal(before), "the test changed the NodePool object")
	})

	It("[NP-070] creates no node while the condition Available of the control plane is False, and continues within a "+
		"minute after it becomes True", func() {
		nptest.ServedControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.Available(ctx, namespace), harness.Timeout, harness.Interval).Should(Equal(metav1.ConditionFalse))
		Consistently(nptest.MachineNames(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(BeEmpty())
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(BeEmpty())
		before, err := generation(pool)()
		Expect(err).NotTo(HaveOccurred())

		nptest.MakeAvailable(ctx, namespace)
		nptest.WaitForMachines(ctx, pool, 1)
		Expect(generation(pool)()).To(Equal(before), "the test changed the NodePool object")
	})

	It("[NP-070] keeps the nodes that exist, creates and removes none, and writes nothing into the workload cluster "+
		"while the control plane is not available", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())

		nptest.MakeUnavailable(ctx, namespace)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable,
				ContainSubstring(nptest.ControlPlaneName),
			))
		writes := len(nptest.WritesFor(namespace))

		// Fewer replicas would remove a node that has joined, and more would create one.
		nptest.Scale(ctx, pool, 1)
		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		nptest.Scale(ctx, pool, 3)
		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(HaveLen(len(names)))
		Expect(nptest.WritesFor(namespace)).To(HaveLen(writes), "the operator wrote into the workload cluster")

		// Once the control plane is available again, the pool goes on to the desired number without any other
		// change of the NodePool object.
		nptest.MakeAvailable(ctx, namespace)
		Eventually(nptest.MachineNames(ctx, pool), nptest.Within, harness.Interval).Should(HaveLen(3))
		for name, uid := range uids {
			Expect(nptest.MachineUIDs(ctx, pool)()).To(HaveKeyWithValue(name, uid))
		}
	})

	It("[NP-071] gives a node pool its nodes, and an Etcd object and a control plane their status, while other node "+
		"pools wait for their control planes or for their nodes", func() {
		// Two node pools of another namespace wait: one for a ControlPlane object that does not exist, and one for a
		// control plane that is not available because its Etcd object does not exist.
		waiting := harness.NewNamespace(ctx)
		missing := nptest.NewPool(ctx, waiting, 2, nptest.ContainerDisk(nptest.NodeImage))
		other := harness.NewNamespace(ctx)
		harness.NewControlPlane(ctx, other, nptest.ControlPlaneName, "absent", harness.WorkloadServiceCIDR)
		unavailable := nptest.NewPool(ctx, other, 2, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.PoolStatus(ctx, missing), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
				ContainSubstring(nptest.ControlPlaneName),
			))
		Eventually(nptest.PoolStatus(ctx, unavailable), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable,
				ContainSubstring(nptest.ControlPlaneName),
			))

		// A third node pool has its virtual machines, which accept a connection and never finish a command, so that
		// the check of their image never ends. The Node objects of its nodes are ready, so that only the check holds
		// them back.
		silent := harness.NewNamespace(ctx)
		nptest.AvailableControlPlane(ctx, silent)
		stuck := nptest.NewPool(ctx, silent, 2, nptest.ContainerDisk(nptest.NodeImage))
		harness.Machines.Hang(func(call harness.CommandCall) bool {
			addresses, err := nptest.NodeAddresses(ctx, stuck)
			if err != nil {
				return false
			}
			_, ok := addresses[call.Address]
			return ok
		})
		stuckNodes := nptest.WaitForMachines(ctx, stuck, 2)
		nptest.MarkReady(ctx, stuckNodes...)
		for _, name := range stuckNodes {
			Eventually(nptest.CountCalls(ctx, stuck, name, nptest.IsImageCheck), nptest.Within, harness.Interval).Should(
				BeNumerically(">=", 1), "the operator did not try to check the virtual machine of %s", name)
		}
		Eventually(nptest.PoolStatus(ctx, stuck), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, Not(BeEmpty())))

		// The Etcd object and the control plane of this namespace become ready, and its node pool gets its nodes.
		nptest.ReadyPool(ctx, namespace, 2)
		Expect(nptest.MachineNames(ctx, missing)()).To(BeEmpty())
		Expect(nptest.MachineNames(ctx, unavailable)()).To(BeEmpty())
		Expect(nptest.PoolStatus(ctx, stuck)()).To(nptest.HaveCounts(2, 0))
		var etcds kubernetesimalv1alpha1.EtcdList
		Expect(harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
		Expect(etcds.Items).To(HaveLen(1))
		Expect(harness.ReconciledStatus(ctx, &etcds.Items[0])()).To(harness.HaveReady(metav1.ConditionTrue))
		Expect(nptest.Available(ctx, namespace)()).To(Equal(metav1.ConditionTrue))
	})

	It("[NP-072] creates, removes, and replaces no node because of a restart of the operator", func() {
		pool, _ := nptest.ReadyPool(ctx, namespace, 2)
		machinesBefore, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodesBefore, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		harness.StopManager()
		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor/2, harness.Interval).Should(Equal(machinesBefore))
		harness.StartManager()

		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(machinesBefore))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodesBefore))
		Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})
})
