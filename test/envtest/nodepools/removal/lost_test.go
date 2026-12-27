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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/ssh"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim NP-100 to NP-102, nodes whose virtual machines are lost, and nodes that are left alone.

var _ = Describe("A node whose virtual machine is lost", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// deleteMachine deletes the VirtualMachineInstance of a node, as a user or a failure of the management cluster
	// could.
	deleteMachine := func(name string) {
		vmi := kubevirtv1.VirtualMachineInstance{}
		ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi)).
			To(Succeed())
		ExpectWithOffset(1, harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())
	}

	// stopMachine gives the VirtualMachineInstance of a node a phase in which its virtual machine has stopped.
	stopMachine := func(name string, phase kubevirtv1.VirtualMachineInstancePhase) {
		EventuallyWithOffset(1, func() error {
			vmi := kubevirtv1.VirtualMachineInstance{}
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi); err != nil {
				return err
			}
			vmi.Status.Phase = phase
			return harness.K8sClient.Update(ctx, &vmi)
		}, harness.Timeout, harness.Interval).Should(Succeed())
	}

	// expectReplaced checks that a node is removed within a minute and that a new node is created in its place, from
	// the boot image of the pool, while its virtual machine is never created again. It returns the new node.
	expectReplaced := func(pool *kubernetesimalv1alpha1.NodePool, lost string, others ...string) string {
		EventuallyWithOffset(1, func(g Gomega) {
			g.Expect(nptest.MachineState(ctx, namespace, lost)()).NotTo(Equal(nptest.MachineRunning),
				"the virtual machine of %s was started again", lost)
			g.Expect(nptest.WorkerNodeExists(ctx, namespace, lost)()).To(BeFalse())
		}, nptest.Within, harness.Interval).Should(Succeed())
		added := nptest.WaitForNewMachine(ctx, pool, len(others)+1, append(others, lost)...)
		sources, err := nptest.BootSources(ctx, pool)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, sources).To(HaveKeyWithValue(added, HaveField("ContainerDisk", nptest.NodeImage)))
		return added
	}

	It("[NP-100] [NP-101] removes a joined node whose virtual machine was deleted, drains it as a node that is not "+
		"ready, deletes its Node, and creates a new node in its place", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		lost, kept := names[0], names[1]
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "web", lost, nptest.ReplicaSetPod)

		// The Node still says that it is ready, as it does until the workload cluster notices that its kubelet is gone.
		deleteMachine(lost)
		added := expectReplaced(pool, lost, kept)
		Expect(nptest.NodeObject(ctx, lost)()).To(BeNil())
		// The test never removed the Pod: it was accepted for eviction, and is still terminating.
		Expect(nptest.PodState(ctx, namespace, "web")()).To(nptest.BeEvicted())
		Expect(nptest.MachineUIDs(ctx, pool)()).To(HaveKeyWithValue(kept, uids[kept]))

		nptest.MarkReady(ctx, added)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})

	for _, phase := range []kubevirtv1.VirtualMachineInstancePhase{kubevirtv1.Failed, kubevirtv1.Succeeded} {
		It("[NP-100] [NP-101] removes a joined node whose virtual machine has the phase "+string(phase)+", drains it "+
			"as a node that is not ready, deletes its virtual machine and its Node, and creates a new node", func() {
			pool, names := nptest.ReadyPool(ctx, namespace, 1)
			lost := names[0]
			nptest.WorkloadNamespace(ctx, namespace)
			nptest.PodOn(ctx, namespace, "web", lost, nptest.ReplicaSetPod)

			stopMachine(lost, phase)
			expectReplaced(pool, lost)
			Expect(nptest.MachineState(ctx, namespace, lost)()).To(Equal(nptest.MachineGone))
			Expect(nptest.NodeObject(ctx, lost)()).To(BeNil())
			Expect(nptest.PodState(ctx, namespace, "web")()).To(nptest.BeEvicted())
		})
	}

	It("[NP-100] [NP-101] removes a node that has not joined without a drain", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		lost := nptest.WaitForMachines(ctx, pool, 1)[0]
		// kubeadm join succeeded, and the test makes no Node object: the node has not joined.
		Eventually(func() (bool, error) {
			node, err := nptest.WorkerNode(ctx, namespace, lost)()
			return node.Status.IsWaitingForNode(), err
		}, nptest.Within, harness.Interval).Should(BeTrue())

		deleteMachine(lost)
		expectReplaced(pool, lost)
		for _, write := range nptest.NodeWritesFor(namespace) {
			Expect(write.Object).NotTo(Equal(harness.WorkloadObjectName("Node", "", lost)),
				"the node controller wrote the Node %s", lost)
			Expect(write.Request).NotTo(Equal("SubResourceCreate"), "the node controller wrote %s", write.Object)
		}
	})

	It("[NP-100] [NP-070] does not replace a node whose virtual machine is lost while the control plane is not "+
		"available, and does within a minute after it is", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		lost := names[0]
		nptest.MakeUnavailable(ctx, namespace)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable, ContainSubstring(nptest.ControlPlaneName)))
		writes := len(nptest.WritesFor(namespace))

		deleteMachine(lost)
		Consistently(func(g Gomega) {
			g.Expect(nptest.MachineNames(ctx, pool)()).To(BeEmpty(), "a virtual machine was created")
			g.Expect(nptest.WorkerNodes(ctx, namespace)()).To(HaveKey(lost), "the node is being removed")
		}, nptest.NoProgressFor, harness.Interval).Should(Succeed())
		Expect(nptest.NodeObject(ctx, lost)()).NotTo(BeNil())
		Expect(nptest.WritesFor(namespace)).To(HaveLen(writes), "the operator wrote into the workload cluster")

		nptest.MakeAvailable(ctx, namespace)
		expectReplaced(pool, lost)
		Eventually(nptest.NodeObject(ctx, lost), nptest.Within, harness.Interval).Should(BeNil())
	})

	It("[NP-102] does not remove a node whose virtual machine runs and whose Node is not ready", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		nptest.MarkNode(ctx, names[0], false)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, ContainSubstring(names[0])),
		))
		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
		Expect(nptest.NodeObject(ctx, names[0])()).To(nptest.BeSchedulable())
	})

	It("[NP-102] does not remove a node whose virtual machine runs and whose join keeps failing", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		image := fakeimage.Good(harness.ControlPlaneVersion)
		image.JoinFailure = "couldn't validate the identity of the API Server"
		// Every machine runs its commands on the image, whose kubeadm join fails.
		harness.Machines.Answer(func(call harness.CommandCall) error {
			result, err := image.Run(ctx, call.Stdin)
			if err != nil {
				return err
			}
			if result.ExitCode != 0 {
				return &ssh.CommandError{
					Err:    fmt.Errorf("unable to complete a command: Process exited with status %d", result.ExitCode),
					Stderr: result.Stderr,
				}
			}
			return nil
		})
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 1)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonJoinFailed, ContainSubstring(names[0])))
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
	})
})
