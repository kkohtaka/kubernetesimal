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

package nodepools

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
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
		namespace = setUp(ctx)
	})

	generation := func(pool *kubernetesimalv1alpha1.NodePool) func() (int64, error) {
		return func() (int64, error) {
			current, err := getPool(ctx, pool)()
			return current.Generation, err
		}
	}

	It("[NP-070] creates no node while the ControlPlane object does not exist, and continues within a minute after it "+
		"becomes available", func() {
		pool := newPool(ctx, namespace, 1, containerDisk(nodeImage))
		Consistently(machineNames(ctx, pool), noProgressFor, harness.Interval).Should(BeEmpty())
		Expect(workerNodes(ctx, namespace)()).To(BeEmpty())
		before, err := generation(pool)()
		Expect(err).NotTo(HaveOccurred())

		availableControlPlane(ctx, namespace)
		waitForMachines(ctx, pool, 1)
		Expect(generation(pool)()).To(Equal(before), "the test changed the NodePool object")
	})

	It("[NP-070] creates no node while the condition Available of the control plane is False, and continues within a "+
		"minute after it becomes True", func() {
		servedControlPlane(ctx, namespace)
		pool := newPool(ctx, namespace, 1, containerDisk(nodeImage))
		Eventually(available(ctx, namespace), harness.Timeout, harness.Interval).Should(Equal(metav1.ConditionFalse))
		Consistently(machineNames(ctx, pool), noProgressFor, harness.Interval).Should(BeEmpty())
		Expect(workerNodes(ctx, namespace)()).To(BeEmpty())
		before, err := generation(pool)()
		Expect(err).NotTo(HaveOccurred())

		makeAvailable(ctx, namespace)
		waitForMachines(ctx, pool, 1)
		Expect(generation(pool)()).To(Equal(before), "the test changed the NodePool object")
	})

	It("[NP-070] keeps the nodes that exist, creates and removes none, and writes nothing into the workload cluster "+
		"while the control plane is not available", func() {
		pool, names := readyPool(ctx, namespace, 2)
		uids, err := machineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())

		makeUnavailable(ctx, namespace)
		Eventually(poolStatus(ctx, pool), within, harness.Interval).Should(
			haveReady(kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable, ContainSubstring(controlPlaneName)))
		writes := len(writesFor(namespace))

		// Fewer replicas would remove a node that has joined, and more would create one.
		scale(ctx, pool, 1)
		Consistently(machineUIDs(ctx, pool), noProgressFor, harness.Interval).Should(Equal(uids))
		scale(ctx, pool, 3)
		Consistently(machineUIDs(ctx, pool), noProgressFor, harness.Interval).Should(Equal(uids))
		Expect(workerNodes(ctx, namespace)()).To(HaveLen(len(names)))
		Expect(writesFor(namespace)).To(HaveLen(writes), "the operator wrote into the workload cluster")

		// Once the control plane is available again, the pool goes on to the desired number without any other
		// change of the NodePool object.
		makeAvailable(ctx, namespace)
		Eventually(machineNames(ctx, pool), within, harness.Interval).Should(HaveLen(3))
		for name, uid := range uids {
			Expect(machineUIDs(ctx, pool)()).To(HaveKeyWithValue(name, uid))
		}
	})

	It("[NP-071] gives a node pool its nodes, and an Etcd object and a control plane their status, while other node "+
		"pools wait for their control planes or for their nodes", func() {
		// Two node pools of another namespace wait: one for a ControlPlane object that does not exist, and one for a
		// control plane that is not available because its Etcd object does not exist.
		waiting := harness.NewNamespace(ctx)
		missing := newPool(ctx, waiting, 2, containerDisk(nodeImage))
		other := harness.NewNamespace(ctx)
		harness.NewControlPlane(ctx, other, controlPlaneName, "absent", harness.WorkloadServiceCIDR)
		unavailable := newPool(ctx, other, 2, containerDisk(nodeImage))
		Eventually(poolStatus(ctx, missing), within, harness.Interval).Should(
			haveReady(kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound, ContainSubstring(controlPlaneName)))
		Eventually(poolStatus(ctx, unavailable), within, harness.Interval).Should(
			haveReady(kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable, ContainSubstring(controlPlaneName)))

		// A third node pool has its virtual machines, which accept a connection and never finish a command, so that
		// the check of their image never ends. The Node objects of its nodes are ready, so that only the check holds
		// them back.
		silent := harness.NewNamespace(ctx)
		availableControlPlane(ctx, silent)
		stuck := newPool(ctx, silent, 2, containerDisk(nodeImage))
		harness.Machines.Hang(func(call harness.CommandCall) bool {
			addresses, err := nodeAddresses(ctx, stuck)
			if err != nil {
				return false
			}
			_, ok := addresses[call.Address]
			return ok
		})
		stuckNodes := waitForMachines(ctx, stuck, 2)
		markReady(ctx, stuckNodes...)
		for _, name := range stuckNodes {
			Eventually(countCalls(ctx, stuck, name, isImageCheck), within, harness.Interval).Should(
				BeNumerically(">=", 1), "the operator did not try to check the virtual machine of %s", name)
		}
		Eventually(poolStatus(ctx, stuck), within, harness.Interval).Should(
			haveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, Not(BeEmpty())))

		// The Etcd object and the control plane of this namespace become ready, and its node pool gets its nodes.
		readyPool(ctx, namespace, 2)
		Expect(machineNames(ctx, missing)()).To(BeEmpty())
		Expect(machineNames(ctx, unavailable)()).To(BeEmpty())
		Expect(poolStatus(ctx, stuck)()).To(haveCounts(2, 0))
		var etcds kubernetesimalv1alpha1.EtcdList
		Expect(harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
		Expect(etcds.Items).To(HaveLen(1))
		Expect(harness.ReconciledStatus(ctx, &etcds.Items[0])()).To(harness.HaveReady(metav1.ConditionTrue))
		Expect(available(ctx, namespace)()).To(Equal(metav1.ConditionTrue))
	})

	It("[NP-072] creates, removes, and replaces no node because of a restart of the operator", func() {
		pool, _ := readyPool(ctx, namespace, 2)
		machinesBefore, err := machineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodesBefore, err := workerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		harness.StopManager()
		Consistently(machineUIDs(ctx, pool), noProgressFor/2, harness.Interval).Should(Equal(machinesBefore))
		harness.StartManager()

		Consistently(machineUIDs(ctx, pool), noProgressFor, harness.Interval).Should(Equal(machinesBefore))
		Expect(workerNodes(ctx, namespace)()).To(Equal(nodesBefore))
		Expect(poolStatus(ctx, pool)()).To(SatisfyAll(
			haveCounts(2, 2),
			haveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})
})
