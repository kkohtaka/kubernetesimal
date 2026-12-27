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

package bootimage

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim NP-050 and NP-051, the condition BootImageUpToDate: each reason of the table of NP-050, the order
// between them, and that the condition follows within a minute what it reports.

var _ = Describe("The condition BootImageUpToDate of a node pool", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	changeImage := func(pool *kubernetesimalv1alpha1.NodePool, image kubernetesimalv1alpha1.BootImage) {
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) { p.Spec.BootImage = image })
	}

	expectBootImage := func(pool *kubernetesimalv1alpha1.NodePool, reason string, message OmegaMatcher) {
		EventuallyWithOffset(1, nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(nptest.HaveBootImageUpToDate(reason, message))
	}

	// failingCheck makes the machines of the nodes of a pool from an image fail the check of their image, except the
	// first good ones of them.
	failingCheck := func(pool *kubernetesimalv1alpha1.NodePool, image string, good int) {
		stock := fakeimage.Stock()
		nptest.RunImages(ctx, pool, func(of string, order int) *fakeimage.Image {
			if of == image && order >= good {
				return &stock
			}
			return nil
		})
	}

	// drainBlocked returns a function that says whether a node is being drained and its last eviction was refused.
	drainBlocked := func(name string) func() (bool, error) {
		return func() (bool, error) {
			node, err := nptest.WorkerNode(ctx, namespace, name)()
			if err != nil {
				return false, err
			}
			return node.Status.DrainBlocked() != "", nil
		}
	}

	It("[NP-050] [NP-051] is True while the pool has the desired number of nodes, all of them from spec.bootImage "+
		"and ready, and NewNodeNotReady naming a new node that is not ready otherwise", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 1)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))

		nptest.Scale(ctx, pool, 2)
		added := nptest.WaitForNewMachine(ctx, pool, 2, olds...)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady, ContainSubstring(added))
		nptest.MarkReady(ctx, added)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		replacing := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady, ContainSubstring(replacing))
		Expect(nptest.PoolStatus(ctx, pool)()).To(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate),
			HaveField("ObservedGeneration", Equal(func() int64 {
				current, err := nptest.GetPool(ctx, pool)()
				Expect(err).NotTo(HaveOccurred())
				return current.Generation
			}())),
		))))
	})

	It("[NP-050] [NP-051] reports Replacing while an old node is being removed and no other reason applies", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 1)
		release := nptest.HoldMachine(ctx, namespace, olds[0])

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		added := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady, ContainSubstring(added))
		nptest.MarkReady(ctx, added)
		Eventually(nptest.MachineState(ctx, namespace, olds[0]), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineDeleting))
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonReplacing, Not(BeNil()))
		Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).
			Should(nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonReplacing, Not(BeNil())))

		release()
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))
	})

	It("[NP-050] [NP-051] reports Replacing during a scale-down with a message that says how many nodes exist for "+
		"how many desired", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 3)
		// The virtual machines stay while they stop, so that the first node that is removed stays for a while.
		var releases []func()
		for _, name := range names {
			releases = append(releases, nptest.HoldMachine(ctx, namespace, name))
		}

		nptest.Scale(ctx, pool, 1)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonReplacing,
			Equal("3 nodes exist for 1 desired, and all of them boot from spec.bootImage and are ready"))

		for _, release := range releases {
			release()
		}
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate,
			Equal("the 1 node boots from spec.bootImage and is ready"))
	})

	It("[NP-050] [NP-051] reports ImageCheckFailed naming the node and each check that failed", func() {
		pool, _ := nptest.ReadyPool(ctx, namespace, 1)
		failingCheck(pool, nptest.OtherImage, 0)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		failed := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		// The stock image has no containerd that answers, no kubelet, and no kubeadm, and has cgroup v2.
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, SatisfyAll(
			ContainSubstring(failed),
			ContainSubstring("containerd"),
			ContainSubstring("kubelet"),
			ContainSubstring("kubeadm"),
			Not(ContainSubstring("cgroup")),
		))
	})

	It("[NP-050] [NP-051] reports PersistentVolumeClaimNotFound naming the claim, and goes on within a minute after "+
		"the claim is created", func() {
		pool, _ := nptest.ReadyPool(ctx, namespace, 1)

		changeImage(pool, nptest.ClaimImage("node-image-next"))
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonPersistentVolumeClaimNotFound,
			ContainSubstring("node-image-next"))

		nptest.NewClaim(ctx, namespace, "node-image-next")
		added := nptest.WaitForNodesFrom(ctx, pool, "claim node-image-next", 1)[0]
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady, ContainSubstring(added))
	})

	It("[NP-050] [NP-051] reports DrainBlocked naming the node and the Pods while the drain of an old node is blocked", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 1)
		old := olds[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "guarded", old, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		nptest.MarkReady(ctx, nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)...)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonDrainBlocked,
			SatisfyAll(ContainSubstring(old), ContainSubstring(namespace+"/guarded")))

		nptest.UnblockEvictions(ctx, namespace, "guard")
		Eventually(nptest.PodState(ctx, namespace, "guarded"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "guarded")
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))
	})

	It("[NP-050] [NP-051] reports PersistentVolumeClaimNotFound before ImageCheckFailed", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		nptest.NewClaim(ctx, namespace, "node-image")
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ClaimImage("node-image"))
		nptest.MarkReady(ctx, nptest.WaitForMachines(ctx, pool, 1)...)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))

		failingCheck(pool, "claim node-image-next", 0)
		nptest.NewClaim(ctx, namespace, "node-image-next")
		changeImage(pool, nptest.ClaimImage("node-image-next"))
		failed := nptest.WaitForNodesFrom(ctx, pool, "claim node-image-next", 1)[0]
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, ContainSubstring(failed))

		// Both apply once the claim is gone, and the claim is reported.
		nptest.RemoveClaim(ctx, namespace, "node-image-next")
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonPersistentVolumeClaimNotFound,
			ContainSubstring("node-image-next"))
		Expect(nptest.WorkerNode(ctx, namespace, failed)()).To(HaveField("Status.Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked),
			HaveField("Status", metav1.ConditionFalse),
		))))

		nptest.NewClaim(ctx, namespace, "node-image-next")
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, ContainSubstring(failed))
	})

	// blockedReplacement creates a ready pool of two nodes with a Pod on each that a PodDisruptionBudget protects,
	// changes its image, and makes the first new node ready, so that the drain of an old node is blocked. It returns
	// the pool and the old node that is being drained.
	blockedReplacement := func(before func(*kubernetesimalv1alpha1.NodePool)) (*kubernetesimalv1alpha1.NodePool, string, []string) {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		nptest.WorkloadNamespace(ctx, namespace)
		for _, old := range olds {
			nptest.PodOn(ctx, namespace, "pod-"+old, old, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		}
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")
		before(pool)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		nptest.MarkReady(ctx, nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)...)
		var draining string
		EventuallyWithOffset(1, func() (string, error) {
			draining = ""
			for _, old := range olds {
				blocked, err := drainBlocked(old)()
				if err != nil {
					return "", err
				}
				if blocked {
					draining = old
				}
			}
			return draining, nil
		}, nptest.Within, harness.Interval).ShouldNot(BeEmpty())
		return pool, draining, olds
	}

	It("[NP-050] [NP-051] reports ImageCheckFailed before DrainBlocked", func() {
		pool, draining, _ := blockedReplacement(func(p *kubernetesimalv1alpha1.NodePool) {
			failingCheck(p, nptest.OtherImage, 1)
		})
		news := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 2)
		var failed string
		for _, name := range news {
			node, err := nptest.WorkerNode(ctx, namespace, name)()
			Expect(err).NotTo(HaveOccurred())
			if !node.Status.IsReady() {
				failed = name
			}
		}
		Expect(failed).NotTo(BeEmpty())
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, ContainSubstring(failed))
		Consistently(func(g Gomega) {
			g.Expect(drainBlocked(draining)()).To(BeTrue(), "the drain is no longer blocked")
			g.Expect(nptest.PoolStatus(ctx, pool)()).To(
				nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, ContainSubstring(failed)))
		}, nptest.NoProgressFor, harness.Interval).Should(Succeed())
	})

	It("[NP-050] [NP-051] reports DrainBlocked before NewNodeNotReady, and NewNodeNotReady once the drain is no "+
		"longer blocked", func() {
		pool, draining, olds := blockedReplacement(func(*kubernetesimalv1alpha1.NodePool) {})
		news := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 2)
		var notReady string
		for _, name := range news {
			node, err := nptest.WorkerNode(ctx, namespace, name)()
			Expect(err).NotTo(HaveOccurred())
			if !node.Status.IsReady() {
				notReady = name
			}
		}
		Expect(notReady).NotTo(BeEmpty())
		Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonDrainBlocked, ContainSubstring(draining)))

		nptest.UnblockEvictions(ctx, namespace, "guard")
		Eventually(nptest.PodState(ctx, namespace, "pod-"+draining), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "pod-"+draining)
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady, ContainSubstring(notReady))

		nptest.MarkReady(ctx, notReady)
		for _, old := range olds {
			if old != draining {
				Eventually(nptest.PodState(ctx, namespace, "pod-"+old), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
				nptest.RemovePod(ctx, namespace, "pod-"+old)
			}
		}
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, Not(BeNil()))
	})
})
