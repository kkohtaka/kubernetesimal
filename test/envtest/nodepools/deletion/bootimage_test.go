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

package deletion

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim the revision of NP-050 that the owner decided on 2026-12-28: while a node pool is being deleted,
// the condition BootImageUpToDate follows the nodes that are left, with the desired number of nodes taken as zero.

var _ = Describe("The condition BootImageUpToDate of a node pool that is being deleted", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	expectBootImage := func(pool *kubernetesimalv1alpha1.NodePool, reason, message string) {
		EventuallyWithOffset(1, nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveBootImageUpToDate(reason, Equal(message)),
		))
	}

	It("[NP-050] [NP-051] is True while every node that is left boots from spec.bootImage", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		release := nptest.HoldMachine(ctx, namespace, names[0])

		deletePool(ctx, pool)
		Eventually(nptest.MachineState(ctx, namespace, names[0]), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineDeleting))
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate,
			"no node is desired, and the 1 node that is being removed boots from spec.bootImage and is ready")

		release()
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
	})

	It("[NP-050] [NP-051] is Replacing while an old node is left in the middle of a replacement, and True once only "+
		"new nodes are left", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 1)
		releaseOld := nptest.HoldMachine(ctx, namespace, olds[0])
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
			p.Spec.BootImage = nptest.ContainerDisk(nptest.OtherImage)
		})
		added := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		releaseNew := nptest.HoldMachine(ctx, namespace, added)
		nptest.MarkReady(ctx, added)
		Eventually(nptest.MachineState(ctx, namespace, olds[0]), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineDeleting))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonReplacing, Not(BeNil())))

		deletePool(ctx, pool)
		Eventually(nptest.MachineState(ctx, namespace, added), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineDeleting))
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonReplacing,
			"2 nodes exist for 0 desired, and 1 of them boots from spec.bootImage and is ready")

		releaseOld()
		expectBootImage(pool, kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate,
			"no node is desired, and the 1 node that is being removed boots from spec.bootImage and is ready")

		releaseNew()
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
	})
})
