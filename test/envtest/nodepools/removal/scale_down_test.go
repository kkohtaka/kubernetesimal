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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-091 to NP-094, removing nodes when spec.replicas is lowered. Each node is held while its
// virtual machine is being deleted, so that a spec sees which node is removed and that no other one is removed
// meanwhile.

// creationGap is how long a spec waits before it creates a node that is to be created after another one: the
// creation timestamps of objects have a precision of a second.
const creationGap = 1100 * time.Millisecond

var _ = Describe("Scaling a node pool down", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// expectRemovedAlone checks that a node is being removed and that the others are not touched: their Nodes are
	// schedulable and their virtual machines run. No node is created meanwhile.
	expectRemovedAlone := func(pool *kubernetesimalv1alpha1.NodePool, removed string, others ...string) {
		EventuallyWithOffset(1, nptest.MachineState(ctx, namespace, removed), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineDeleting))
		count := len(others) + 1
		ConsistentlyWithOffset(1, func(g Gomega) {
			for _, other := range others {
				g.Expect(nptest.MachineState(ctx, namespace, other)()).To(Equal(nptest.MachineRunning), "%s is being removed", other)
				g.Expect(nptest.NodeObject(ctx, other)()).To(nptest.BeSchedulable(), "%s is being drained", other)
			}
			g.Expect(nptest.MachineNames(ctx, pool)()).To(HaveLen(count), "a node was created")
		}, nptest.NoProgressFor, harness.Interval).Should(Succeed())
	}

	It("[NP-091] [NP-092] removes the nodes one at a time, first a node that is not ready, then the node that was "+
		"created last, and drains each", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		first := names[0]
		time.Sleep(creationGap)
		nptest.Scale(ctx, pool, 2)
		second := nptest.WaitForNewMachine(ctx, pool, 2, first)
		nptest.MarkReady(ctx, second)
		time.Sleep(creationGap)
		nptest.Scale(ctx, pool, 3)
		third := nptest.WaitForNewMachine(ctx, pool, 3, first, second)
		nptest.MarkReady(ctx, third)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(3, 3),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))

		nptest.WorkloadNamespace(ctx, namespace)
		for _, name := range []string{first, second, third} {
			nptest.PodOn(ctx, namespace, "pod-"+name, name, nptest.ReplicaSetPod)
		}
		releaseFirst := nptest.HoldMachine(ctx, namespace, first)
		nptest.HoldMachine(ctx, namespace, second)
		releaseThird := nptest.HoldMachine(ctx, namespace, third)
		// The oldest node is the one that is not ready.
		nptest.MarkNode(ctx, first, false)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(3, 2))

		nptest.Scale(ctx, pool, 1)
		// The node that is not ready goes first. Its Node is drained without waiting for its Pod.
		expectRemovedAlone(pool, first, second, third)
		Expect(nptest.NodeObject(ctx, first)()).To(nptest.BeCordoned())
		Expect(nptest.PodState(ctx, namespace, "pod-"+first)()).To(nptest.BeEvicted())
		releaseFirst()
		Eventually(nptest.MachineState(ctx, namespace, first), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		Eventually(nptest.NodeObject(ctx, first), nptest.Within, harness.Interval).Should(BeNil())

		// Then the node that was created last. Its virtual machine is deleted once its Pod is gone.
		Eventually(nptest.NodeObject(ctx, third), nptest.Within, harness.Interval).Should(nptest.BeCordoned())
		Eventually(nptest.PodState(ctx, namespace, "pod-"+third), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		Expect(nptest.MachineState(ctx, namespace, third)()).To(Equal(nptest.MachineRunning))
		nptest.RemovePod(ctx, namespace, "pod-"+third)
		expectRemovedAlone(pool, third, second)
		releaseThird()
		Eventually(nptest.MachineState(ctx, namespace, third), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		Eventually(nptest.NodeObject(ctx, third), nptest.Within, harness.Interval).Should(BeNil())

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(nptest.MachineNames(ctx, pool)()).To(Equal([]string{second}))
		Expect(nptest.PodState(ctx, namespace, "pod-"+second)()).To(nptest.BeUntouched())
	})

	It("[NP-093] removes every node when spec.replicas is zero, keeps the NodePool object, and creates nodes again "+
		"when spec.replicas is increased", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		releases := map[string]func(){}
		for _, name := range names {
			releases[name] = nptest.HoldMachine(ctx, namespace, name)
		}

		nptest.Scale(ctx, pool, 0)
		// One node at a time.
		var removed, kept string
		Eventually(func() (int, error) {
			deleting := 0
			for _, name := range names {
				state, err := nptest.MachineState(ctx, namespace, name)()
				if err != nil {
					return 0, err
				}
				if state == nptest.MachineDeleting {
					deleting++
					removed = name
				} else {
					kept = name
				}
			}
			return deleting, nil
		}, nptest.Within, harness.Interval).Should(Equal(1))
		Consistently(nptest.MachineState(ctx, namespace, kept), nptest.NoProgressFor, harness.Interval).Should(Equal(nptest.MachineRunning))
		Expect(nptest.NodeObject(ctx, kept)()).To(nptest.BeSchedulable())

		for _, name := range []string{removed, kept} {
			releases[name]()
		}
		Eventually(nptest.MachineNames(ctx, pool), nptest.Within, harness.Interval).Should(BeEmpty())
		Eventually(nptest.WorkerNodes(ctx, namespace), nptest.Within, harness.Interval).Should(BeEmpty())
		for _, name := range names {
			Eventually(nptest.NodeObject(ctx, name), nptest.Within, harness.Interval).Should(BeNil())
		}
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(nptest.GetPool(ctx, pool)()).To(HaveField("DeletionTimestamp", BeNil()))

		nptest.Scale(ctx, pool, 1)
		added := nptest.WaitForNewMachine(ctx, pool, 1, names...)
		nptest.MarkReady(ctx, added)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})

	It("[NP-092] [NP-094] ends up with the new desired number of nodes, all of them new, when spec.replicas is "+
		"lowered during a replacement, removing a node that is not ready first, then an old node", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)

		// The replacement creates a new node, and once it is ready, removes an old one and creates a second new one.
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) { p.Spec.BootImage = nptest.ContainerDisk(nptest.OtherImage) })
		newer := nptest.WaitForNewMachine(ctx, pool, 3, olds...)
		nptest.MarkReady(ctx, newer)
		var old, newest string
		Eventually(func(g Gomega) {
			sources, err := nptest.BootSources(ctx, pool)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(sources).To(HaveLen(3))
			old, newest = "", ""
			for name, source := range sources {
				switch {
				case source.ContainerDisk == nptest.NodeImage:
					old = name
				case name != newer:
					newest = name
				}
			}
			g.Expect(old).NotTo(BeEmpty())
			g.Expect(newest).NotTo(BeEmpty())
		}, nptest.Within, harness.Interval).Should(Succeed())
		releaseNewest := nptest.HoldMachine(ctx, namespace, newest)
		releaseOld := nptest.HoldMachine(ctx, namespace, old)
		nptest.HoldMachine(ctx, namespace, newer)

		// With one node desired, the pool may have two while an old node is left, and has three. The new node that
		// is not ready goes first, then the old node, although the other new node was created after it.
		nptest.Scale(ctx, pool, 1)
		expectRemovedAlone(pool, newest, old, newer)
		releaseNewest()
		Eventually(nptest.MachineState(ctx, namespace, newest), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))
		expectRemovedAlone(pool, old, newer)
		releaseOld()
		Eventually(nptest.MachineState(ctx, namespace, old), nptest.Within, harness.Interval).Should(Equal(nptest.MachineGone))

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Consistently(nptest.MachineNames(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal([]string{newer}))
		Expect(nptest.BootSources(ctx, pool)).To(HaveKeyWithValue(newer, HaveField("ContainerDisk", nptest.OtherImage)))
	})

	It("[NP-092] removes an old node before the new node that was created last when every node is ready", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		releases := map[string]func(){}
		for _, old := range olds {
			releases[old] = nptest.HoldMachine(ctx, namespace, old)
		}

		// The replacement creates a new node, and once it is ready, starts to remove an old one, which is held, and
		// creates a second new node meanwhile.
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
			p.Spec.BootImage = nptest.ContainerDisk(nptest.OtherImage)
		})
		newer := nptest.WaitForNewMachine(ctx, pool, 3, olds...)
		releases[newer] = nptest.HoldMachine(ctx, namespace, newer)
		time.Sleep(creationGap)
		nptest.MarkReady(ctx, newer)
		var removed, old string
		Eventually(func(g Gomega) {
			removed, old = "", ""
			for _, name := range olds {
				state, err := nptest.MachineState(ctx, namespace, name)()
				g.Expect(err).NotTo(HaveOccurred())
				if state == nptest.MachineDeleting {
					removed = name
				} else {
					old = name
				}
			}
			g.Expect(removed).NotTo(BeEmpty())
			g.Expect(old).NotTo(BeEmpty())
		}, nptest.Within, harness.Interval).Should(Succeed())
		newest := nptest.WaitForNewMachine(ctx, pool, 4, olds[0], olds[1], newer)
		releases[newest] = nptest.HoldMachine(ctx, namespace, newest)
		nptest.MarkReady(ctx, newest)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(3, 3))

		// With one node desired, the pool may have two while an old node is left. Of the three nodes, all of them
		// ready, the old one goes first, although both new ones were created after it, and then the new node that
		// was created last.
		nptest.Scale(ctx, pool, 1)
		releases[removed]()
		Eventually(nptest.MachineState(ctx, namespace, removed), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineGone))
		expectRemovedAlone(pool, old, newer, newest)
		releases[old]()
		Eventually(nptest.MachineState(ctx, namespace, old), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineGone))
		expectRemovedAlone(pool, newest, newer)
		releases[newest]()
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(nptest.MachineNames(ctx, pool)()).To(Equal([]string{newer}))
	})
})
