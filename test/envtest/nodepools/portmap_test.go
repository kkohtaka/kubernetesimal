/*
MIT License

Copyright (c) 2027 Kazumasa Kohtaka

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

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim NP-146 and NP-147: the check of the image looks for the CNI plugin portmap when the network plugin
// of the control plane is Cilium, and not when it is None. The machines run the script of the check on a fake image
// that has everything else of the contract.

// portmapFailure is what the message of a node whose portmap binary is not present says about it.
const portmapFailure = "portmap: /opt/cni/bin/portmap is not an executable file, and the network plugin Cilium needs it"

// withoutPortmap returns an image that meets the contract of a node image for the version of the control plane, except
// that it has no /opt/cni/bin/portmap.
func withoutPortmap() *fakeimage.Image {
	image := fakeimage.Good(harness.ControlPlaneVersion)
	image.Portmap = fakeimage.PortmapAbsent
	return &image
}

// expectPassedCheck expects that the image of a node was checked, and that the node passed.
func expectPassedCheck(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, name string) {
	ExpectWithOffset(1, nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()).To(BeNumerically(">=", 1),
		"the node became ready without a check of its image")
	node, err := nptest.WorkerNode(ctx, pool.Namespace, name)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, node.Status.ImageCheck()).To(SatisfyAll(
		HaveField("Status", metav1.ConditionTrue),
		HaveField("Reason", kubernetesimalv1alpha1.WorkerNodeReasonImageCheckPassed),
	))
}

var _ = Describe("Checking the CNI plugin portmap of a node", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-146] with Cilium, fails a node without /opt/cni/bin/portmap: it does not join, is kept, holds back "+
		"further nodes from its image, and the NodePool object says why", func() {
		nptest.AvailableControlPlaneWithPlugin(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return withoutPortmap() })
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed,
				SatisfyAll(ContainSubstring(name), ContainSubstring(portmapFailure))))
		node, err := nptest.WorkerNode(ctx, namespace, name)()
		Expect(err).NotTo(HaveOccurred())
		Expect(node.Status.ImageCheck()).To(SatisfyAll(
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", kubernetesimalv1alpha1.WorkerNodeReasonImageCheckFailed),
			HaveField("Message", "the image failed the check: "+portmapFailure),
		))

		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nptest.Scale(ctx, pool, 3)
		Consistently(func(g Gomega) {
			g.Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
			g.Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
				nptest.HaveCounts(1, 0),
				nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, ContainSubstring(name)),
			))
		}, 2*nptest.NoProgressFor, harness.Interval).Should(Succeed())
		Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeZero(), "a node without portmap was joined")
	})

	It("[NP-146] with Cilium, keeps the old nodes running when the new image has no /opt/cni/bin/portmap", func() {
		nptest.AvailableControlPlaneWithPlugin(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		nptest.RunImages(ctx, pool, func(image string, _ int) *fakeimage.Image {
			if image == nptest.LatestImage {
				return withoutPortmap()
			}
			return nil
		})
		old := nptest.WaitForMachines(ctx, pool, 2)
		nptest.MarkReady(ctx, old...)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(2, 2))

		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
			p.Spec.BootImage = nptest.ContainerDisk(nptest.LatestImage)
		})
		name := nptest.WaitForNodesFrom(ctx, pool, nptest.LatestImage, 1)[0]
		nptest.MarkReady(ctx, name)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed,
				SatisfyAll(ContainSubstring(name), ContainSubstring(portmapFailure))))
		Consistently(func(g Gomega) {
			g.Expect(nptest.NodesFrom(ctx, pool, nptest.NodeImage)()).To(ConsistOf(old))
			g.Expect(nptest.NodesFrom(ctx, pool, nptest.LatestImage)()).To(ConsistOf(name))
			g.Expect(nptest.PoolStatus(ctx, pool)()).To(nptest.HaveCounts(3, 2))
		}, 2*nptest.NoProgressFor, harness.Interval).Should(Succeed())
		for _, node := range old {
			Expect(nptest.NodeObject(ctx, node)()).To(nptest.BeSchedulable(), "the old node %s was drained", node)
		}
	})

	It("[NP-146] with Cilium, passes a node with /opt/cni/bin/portmap and makes it ready", func() {
		nptest.AvailableControlPlaneWithPlugin(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		runOnImage(ctx, pool, fakeimage.Good(harness.ControlPlaneVersion))
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		expectPassedCheck(ctx, pool, name)
	})

	It("[NP-147] with None, passes a node without /opt/cni/bin/portmap and makes it ready", func() {
		nptest.AvailableControlPlaneWithPlugin(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginNone)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return withoutPortmap() })
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		expectPassedCheck(ctx, pool, name)
	})
})
