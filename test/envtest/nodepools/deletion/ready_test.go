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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// This spec claims the revision of NP-121 that the owner decided on 2026-12-27: while a node pool is being deleted,
// its desired number of nodes is zero.

var _ = Describe("The condition Ready of a node pool that is being deleted", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-121] is ScalingDown, not ScalingUp, once all of its nodes are being removed", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		// The virtual machines stay while they stop, so that every node is being removed for a while.
		var releases []func()
		for _, name := range names {
			releases = append(releases, nptest.HoldMachine(ctx, namespace, name))
		}

		deletePool(ctx, pool)
		for _, name := range names {
			Eventually(nptest.MachineState(ctx, namespace, name), nptest.Within, harness.Interval).
				Should(Equal(nptest.MachineDeleting))
		}
		scalingDown := SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonScalingDown, Not(BeNil())),
		)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(scalingDown)
		Consistently(nptest.PoolStatus(ctx, pool), 3*time.Second, harness.Interval).Should(scalingDown)

		for _, release := range releases {
			release()
		}
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
	})
})
