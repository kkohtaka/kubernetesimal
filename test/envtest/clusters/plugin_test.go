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

package clusters

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These tests claim CLUSTER-112 and CLUSTER-113 of docs/specs/cluster/spec.md, the network plugin of a Cluster object,
// against an API server with the operator running. The schema tests of api/v1alpha1 claim CLUSTER-110, CLUSTER-111,
// and CLUSTER-114, and the unit tests of controllers/cluster/plugin_test.go each case of the message of CLUSTER-113.

var _ = Describe("The network plugin of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	for _, plugin := range []kubernetesimalv1alpha1.NetworkPlugin{
		kubernetesimalv1alpha1.NetworkPluginCilium,
		kubernetesimalv1alpha1.NetworkPluginNone,
	} {
		It(fmt.Sprintf("[CLUSTER-112] [CLUSTER-021] is the network plugin of the ControlPlane object: %s", plugin),
			func() {
				cluster := newCluster(ctx, namespace, "plugin", withNetworkPlugin(plugin))
				waitForChildren(ctx, cluster)
				expectSpecsOfTheTable(ctx, cluster)
				Eventually(func() (kubernetesimalv1alpha1.NetworkPlugin, error) {
					var cp kubernetesimalv1alpha1.ControlPlane
					err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &cp)
					return cp.Spec.Network.Plugin, err
				}, within, harness.Interval).Should(Equal(plugin))
			})
	}

	It("[CLUSTER-112] [CLUSTER-040] keeps the value of the Cluster object in the ControlPlane object, which a direct "+
		"change cannot change", func() {
		cluster := newCluster(ctx, namespace, "direct-plugin",
			withNetworkPlugin(kubernetesimalv1alpha1.NetworkPluginCilium))
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)

		var cp kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &cp)).To(Succeed())
		cp.Spec.Network.Plugin = kubernetesimalv1alpha1.NetworkPluginNone
		err := harness.K8sClient.Update(ctx, &cp, client.FieldOwner("someone-else"))
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "the direct change was not rejected as invalid: %v", err)
		Expect(err.Error()).To(ContainSubstring("spec.network.plugin"))

		expectSpecsOfTheTable(ctx, cluster)
	})
})

var _ = Describe("The condition Ready of a Cluster object with the network plugin None", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-113] [CLUSTER-072] says that a network plugin has to be installed while the add-ons or the nodes "+
		"are not ready, and becomes ClusterReady once they are", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "noplugin",
			withNetworkPlugin(kubernetesimalv1alpha1.NetworkPluginNone), withPools(pool("workers", 1)))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		status := clusterStatus(ctx, cluster)
		readyEtcdOf(ctx, m, cluster)
		answerAPIServer(ctx, cluster, apiServerVersion)

		By("a node that is not ready, without kube-proxy and CoreDNS")
		node := machinesOf(ctx, cluster, "workers", 1)[0]
		nptest.MarkNode(ctx, node, false)
		Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "AddonsNotReady", And(
			HavePrefix("The condition AddonsReady of the ControlPlane object noplugin is False with the reason "),
			HaveSuffix(". "+noPluginHint),
		)))

		By("kube-proxy, CoreDNS, and the agent of the tunnel on the node that is not ready")
		runKubeProxy(ctx, node)
		runCoreDNS(ctx, node)
		runAgent(ctx, node)
		Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "NodePoolNotReady",
			Equal("The condition Ready of the NodePool object noplugin-workers is False with the reason "+
				"NodeNotReady. "+noPluginHint)))

		By("the node that becomes ready once the user has installed a network plugin")
		readyNode(ctx, node)
		Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionTrue, "ClusterReady",
			Equal("The cluster is as the Cluster object describes it.")))
		expectWellFormedConditions(ctx, cluster)
	})

	It("[CLUSTER-113] does not say it for a Cluster object with the network plugin Cilium", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "cilium",
			withNetworkPlugin(kubernetesimalv1alpha1.NetworkPluginCilium), withPools(pool("workers", 1)))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		status := clusterStatus(ctx, cluster)
		readyEtcdOf(ctx, m, cluster)
		answerAPIServer(ctx, cluster, apiServerVersion)

		node := machinesOf(ctx, cluster, "workers", 1)[0]
		nptest.MarkNode(ctx, node, false)
		Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "AddonsNotReady",
			HavePrefix("The condition AddonsReady of the ControlPlane object cilium is False with the reason ")))
		Consistently(status, noProgressFor/2, harness.Interval).Should(ready(metav1.ConditionFalse,
			"AddonsNotReady", Not(ContainSubstring("spec.network.plugin"))))
	})
})
