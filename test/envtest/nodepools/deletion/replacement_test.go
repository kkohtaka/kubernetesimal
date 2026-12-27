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
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs check that a node pool can be deleted in the middle of a replacement (NP-110), also while its
// WorkerNodeDeployment is paused because the control plane is not available (NP-111).

var _ = Describe("Deleting a node pool during a replacement", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// startReplacement changes the boot image of a ready pool and waits for the first new node.
	startReplacement := func(pool *kubernetesimalv1alpha1.NodePool, olds []string) string {
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
			p.Spec.BootImage = nptest.ContainerDisk(nptest.OtherImage)
		})
		return nptest.WaitForNewMachine(ctx, pool, len(olds)+1, olds...)
	}

	It("[NP-110] removes the old and the new nodes when the node pool is deleted in the middle of a replacement",
		func() {
			pool, olds := nptest.ReadyPool(ctx, namespace, 2)
			added := startReplacement(pool, olds)

			deletePool(ctx, pool)
			Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
			Expect(leftovers(ctx, pool)()).To(BeEmpty())
			for _, name := range append(olds, added) {
				Expect(nptest.MachineState(ctx, namespace, name)()).To(Equal(nptest.MachineGone))
			}
		})

	It("[NP-111] removes the nodes when the node pool is deleted in the middle of a replacement while the control "+
		"plane is not available and the rollout is paused", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		added := startReplacement(pool, olds)
		nptest.MakeUnavailable(ctx, namespace)
		Eventually(func() (bool, error) {
			var deployment kubernetesimalv1alpha1.WorkerNodeDeployment
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: pool.Name}, &deployment)
			return deployment.Spec.Paused, err
		}, nptest.Within, harness.Interval).Should(BeTrue())

		deletePool(ctx, pool)
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
		for _, name := range append(olds, added) {
			Expect(nptest.MachineState(ctx, namespace, name)()).To(Equal(nptest.MachineGone))
		}
	})
})
