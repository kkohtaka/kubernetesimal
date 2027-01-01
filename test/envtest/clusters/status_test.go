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
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about the status of a Cluster object,
// CLUSTER-070 to CLUSTER-078, end to end with the controllers of the layers and the fakes of the harness. The unit
// tests of controllers/cluster/status_test.go claim each row of the tables of CLUSTER-071 and CLUSTER-072.

var _ = Describe("The conditions of a Cluster object", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-071] [CLUSTER-072] [CLUSTER-073] [CLUSTER-074] [CLUSTER-075] [CLUSTER-070] go through the rows "+
		"up to ClusterReady as the parts of the cluster come up, and follow a pool that is scaled, added, and removed",
		func() {
			m := harness.NewMemberModel(ctx, namespace)
			cluster := newCluster(ctx, namespace, "rows", withPools(pool("workers", 1)))
			harness.WorkloadClusters.Serve(namespace, cluster.Name)
			status := clusterStatus(ctx, cluster)

			By("etcd that is not ready")
			Eventually(status, within, harness.Interval).Should(SatisfyAll(
				available(metav1.ConditionFalse, "ControlPlaneNotAvailable",
					HavePrefix("The condition Available of the ControlPlane object rows is False with the reason ")),
				ready(metav1.ConditionFalse, "EtcdNotReady",
					MatchRegexp(`^The (condition Ready of the Etcd object rows is False with the reason \w+|Etcd `+
						`object rows has not reported on its latest spec yet)\.$`)),
			))
			expectWellFormedConditions(ctx, cluster)
			readySince := transitionOf(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeReady)

			By("an API server that does not answer")
			readyEtcdOf(ctx, m, cluster)
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse,
				"ControlPlaneNotAvailable",
				HavePrefix("The condition Available of the ControlPlane object rows is False with the reason ")))
			Expect(transitionOf(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeReady)).
				To(Equal(readySince), "lastTransitionTime changed without a change of the status")

			By("an API server that answers, and a node that has not joined")
			answerAPIServer(ctx, cluster, apiServerVersion)
			Eventually(status, within, harness.Interval).Should(SatisfyAll(
				available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
				ready(metav1.ConditionFalse, "NodePoolNotReady",
					HavePrefix("The condition Ready of the NodePool object rows-workers is False with the reason ")),
				HaveField("ControlPlaneEndpoint", HaveValue(Equal(*controlPlaneOf(ctx, cluster).Spec.ControlPlaneEndpoint))),
				HaveField("Version", HaveValue(Equal(apiServerVersion))),
			))

			By("a node that is ready, without kube-proxy")
			nodes := machinesOf(ctx, cluster, "workers", 1)
			first := nodes[0]
			readyNode(ctx, first)
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "AddonsNotReady",
				HavePrefix("The condition AddonsReady of the ControlPlane object rows is False with the reason ")))

			By("kube-proxy and CoreDNS, without the agent of the tunnel")
			runKubeProxy(ctx, nodes[0])
			runCoreDNS(ctx, nodes[0])
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "TunnelNotReady",
				HavePrefix("The condition TunnelReady of the ControlPlane object rows is False with the reason ")))

			By("the agent of the tunnel")
			runAgent(ctx, nodes[0])
			Eventually(status, within, harness.Interval).Should(SatisfyAll(
				available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
				ready(metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())),
			))
			expectWellFormedConditions(ctx, cluster)

			By("a new version of the control plane")
			reportControlPlaneVersion(ctx, cluster, "v1.37.1")
			Eventually(status, within, harness.Interval).Should(HaveField("Version", HaveValue(Equal("v1.37.1"))))

			By("a pool that is scaled up")
			changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
				c.Spec.NodePools[0].Replicas = ptr.To[int32](2)
			})
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "NodePoolNotReady",
				MatchRegexp(`^The (condition Ready of the NodePool object rows-workers is False with the reason \w+|`+
					`NodePool object rows-workers has not reported on its latest spec yet)\.( `+
					regexp.QuoteMeta(noPluginHint)+`)?$`)))
			nodes = machinesOf(ctx, cluster, "workers", 2)
			for _, node := range nodes {
				readyNode(ctx, node)
			}
			for _, node := range nodes {
				if node != first {
					runKubeProxy(ctx, node)
					runAgent(ctx, node)
				}
			}
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionTrue, "ClusterReady",
				Not(BeEmpty())))
			expectWellFormedConditions(ctx, cluster)

			By("a pool that is added and removed while its NodePool object is held")
			changeCluster(ctx, cluster, withPool(pool("extra", 0)))
			Eventually(ownedChild(ctx, cluster, child{"NodePool", "rows-extra"}), within, harness.Interval).
				ShouldNot(BeNil())
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionTrue, "ClusterReady",
				Not(BeEmpty())))
			held := holdObject(ctx, namespace, child{"NodePool", "rows-extra"})
			changeCluster(ctx, cluster, withoutPool("extra"))
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionFalse, "NodePoolBeingRemoved",
				HavePrefix("The NodePool object rows-extra is being removed")))
			releaseObject(ctx, held)
			Eventually(status, within, harness.Interval).Should(ready(metav1.ConditionTrue, "ClusterReady",
				Not(BeEmpty())))
		})

	It("[CLUSTER-072] [CLUSTER-077] say NoNodes for a cluster without a node, and do not count a NodePool object "+
		"that the Cluster object does not own", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "bare", withPools())
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		readyEtcdOf(ctx, m, cluster)
		answerAPIServer(ctx, cluster, apiServerVersion)

		By("a NodePool object of a user that names the ControlPlane object of the cluster, and never becomes ready")
		mine := &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "bare-mine"},
			Spec: kubernetesimalv1alpha1.NodePoolSpec{
				ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: cluster.Name},
				Replicas:        ptr.To[int32](1),
				BootImage:       containerDisk(nodeImage),
			},
		}
		Expect(harness.K8sClient.Create(ctx, mine)).To(Succeed())

		status := clusterStatus(ctx, cluster)
		noNodes := SatisfyAll(
			available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
			ready(metav1.ConditionFalse, "NoNodes",
				MatchRegexp(`^The condition (AddonsReady|TunnelReady) of the ControlPlane object bare is False with `+
					`the reason NoNodes\.$`)),
		)
		Eventually(status, within, harness.Interval).Should(noNodes)
		Consistently(status, noProgressFor, harness.Interval).Should(noNodes)
		expectWellFormedConditions(ctx, cluster)
	})

	It("[CLUSTER-075] and their rounds write nothing when nothing changes, also when the status of a child "+
		"changes, and come to rest", func() {
		// The count of rounds is shared by every Cluster object of the suite. The test runs alone, so it deletes the
		// Cluster objects of the other tests.
		var others kubernetesimalv1alpha1.ClusterList
		Expect(harness.K8sClient.List(ctx, &others)).To(Succeed())
		for i := range others.Items {
			Expect(client.IgnoreNotFound(harness.K8sClient.Delete(ctx, &others.Items[i]))).To(Succeed())
		}
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "rest", withPools(pool("workers", 0)))
		readyEtcdOf(ctx, m, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(ready(metav1.ConditionFalse,
			"ControlPlaneNotAvailable", Not(BeEmpty())))
		before := quietRounds()
		version, err := resourceVersionOf(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		By("a change of the status of a child that the conditions do not depend on")
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			obj, err := child{"NodePool", "rest-workers"}.get(ctx, namespace)
			if err != nil {
				return err
			}
			nodePool := obj.(*kubernetesimalv1alpha1.NodePool)
			nodePool.Status.Conditions = append(nodePool.Status.Conditions, metav1.Condition{
				Type: "TestStatusChange", Status: metav1.ConditionTrue, Reason: "Test", Message: "a change",
				ObservedGeneration: nodePool.Generation, LastTransitionTime: metav1.Now(),
			})
			return harness.K8sClient.Status().Update(ctx, nodePool, client.FieldOwner("test"))
		})).To(Succeed())

		Eventually(clusterRounds, within, harness.Interval).Should(BeNumerically(">", before),
			"the status of a child starts a round")
		quietRounds()
		Expect(resourceVersionOf(ctx, cluster)()).To(Equal(version), "a round that changes nothing wrote")
	})
})

var _ = Describe("The status of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-074] has the conditions Available and Ready within one minute after the Cluster object is created",
		func() {
			cluster := newCluster(ctx, namespace, "fresh")
			expectWellFormedConditions(ctx, cluster)
		})

	It("[CLUSTER-074] has conditions that observe the generation of the Cluster object after it changes", func() {
		cluster := newCluster(ctx, namespace, "changed")
		expectWellFormedConditions(ctx, cluster)
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].Replicas = ptr.To[int32](3)
		})
		expectWellFormedConditions(ctx, cluster)
	})

	It("[CLUSTER-070] [CLUSTER-075] has the endpoint of the ControlPlane object, and none while the ControlPlane "+
		"object is not owned", func() {
		cluster := newCluster(ctx, namespace, "endpoint")
		waitForEndpoint(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			HaveField("ControlPlaneEndpoint",
				HaveValue(Equal(*controlPlaneOf(ctx, cluster).Spec.ControlPlaneEndpoint))),
			HaveField("Version", BeNil()),
		))

		By("taking the controller reference away from the ControlPlane object")
		changeChild(ctx, namespace, child{"ControlPlane", cluster.Name}, func(o client.Object) {
			o.SetOwnerReferences(nil)
		})
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			HaveField("ControlPlaneEndpoint", BeNil()),
			// The operator created this ControlPlane object, so without its controller reference it is lost
			// (CLUSTER-061), and the row ControlPlaneLost comes before ControlPlaneNotAvailable (CLUSTER-071).
			available(metav1.ConditionFalse, "ControlPlaneLost",
				Equal("The ControlPlane object endpoint is lost: it exists and is not owned by the Cluster object.")),
		))
	})

	It("[CLUSTER-076] is the same again within one minute after it is emptied", func() {
		cluster := newCluster(ctx, namespace, "emptied")
		waitForEndpoint(ctx, cluster)
		expectWellFormedConditions(ctx, cluster)
		settledIdentities(ctx, cluster)
		reported := func() (map[string]any, error) {
			s, err := clusterStatus(ctx, cluster)()
			if err != nil {
				return nil, err
			}
			found := map[string]any{"endpoint": s.ControlPlaneEndpoint, "version": s.Version}
			for _, c := range s.Conditions {
				found[c.Type] = []string{string(c.Status), c.Reason, c.Message}
			}
			return found, nil
		}
		Eventually(reported, within, harness.Interval).Should(HaveKeyWithValue("endpoint", Not(BeNil())))
		before, err := reported()
		Expect(err).NotTo(HaveOccurred())

		// The answer to the update, not a read after it, shows that the update emptied the status: the operator may
		// have written it again before any read.
		emptied := emptyStatus(ctx, cluster)
		Expect(emptied.Status).To(Equal(kubernetesimalv1alpha1.ClusterStatus{}))

		Eventually(reported, within, harness.Interval).Should(Equal(before))
	})

	It("[CLUSTER-078] is written once the writes of the status go through again, and another Cluster object is "+
		"not held up meanwhile", func() {
		harness.Writes.FailStatus(namespace, "Cluster")
		cluster := newCluster(ctx, namespace, "unwritten")
		otherNamespace := harness.NewNamespace(ctx)
		other := newCluster(ctx, otherNamespace, "written")

		expectWellFormedConditions(ctx, other)
		Consistently(clusterStatus(ctx, cluster), failingFor, harness.Interval).
			Should(HaveField("Conditions", BeEmpty()))
		Expect(harness.Writes.StatusAttempts(namespace, "Cluster")).To(BeNumerically(">=", 2))

		harness.Writes.Reset()
		Eventually(clusterStatus(ctx, cluster), within+retryDelayCap, harness.Interval).
			ShouldNot(HaveField("Conditions", BeEmpty()))
		expectWellFormedConditions(ctx, cluster)
	})
})
