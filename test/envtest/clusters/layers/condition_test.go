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

package layers

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim CLUSTER-176 and CLUSTER-177 of docs/specs/cluster/spec.md end to end with the controllers of the
// layers and the fakes of the harness: the rows of the table of what a user sees of an upgrade, in their order. The
// unit tests of controllers/cluster claim each row of the table of CLUSTER-176 and its message.

var _ = Describe("The Kubernetes version of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-176] is reported within one minute after the Cluster object is created, before the control plane "+
		"answers", func() {
		r := &rig{namespace: namespace, name: namespace}
		cluster := &kubernetesimalv1alpha1.Cluster{}
		cluster.SetNamespace(namespace)
		cluster.SetName(namespace)
		cluster.Spec = kubernetesimalv1alpha1.ClusterSpec{
			Version: from,
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     harness.ControlPlanePodCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{
				Version: etcdVersion, Replicas: ptr.To[int32](1), BootImage: nptest.ContainerDisk(etcdImage),
			},
		}
		Expect(harness.K8sClient.Create(ctx, cluster)).To(Succeed())
		r.cluster = cluster
		Eventually(r.clusterStatus(ctx), within, harness.Interval).Should(kubernetesVersionUpToDate(
			metav1.ConditionFalse, "NotReported", Not(BeEmpty())))
		Expect(r.clusterStatus(ctx)()).To(HaveField("Version", BeNil()))
	})

	It("[CLUSTER-176] [CLUSTER-177] shows each moment of an upgrade with one update, in the order of the table, "+
		"while Available stays True and no event is recorded", func() {
		r := newClusterRig(ctx, namespace)
		status := r.clusterStatus(ctx)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(from),
			kubernetesVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
			clusterCondition("Ready", metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())),
		))
		eventsBefore, err := r.clusterEvents(ctx)()
		Expect(err).NotTo(HaveOccurred())
		w := startWatch(ctx, r)

		By("the update is accepted, and the ControlPlane object does not have it yet")
		harness.Writes.Fail(namespace, "ControlPlane")
		r.player.hold(true, "-apiserver")
		generation := r.upgradeCluster(ctx, to, newImage)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(from),
			kubernetesVersionUpToDate(metav1.ConditionFalse, "VersionNotApplied", SatisfyAll(
				ContainSubstring("ControlPlane object "+r.name), ContainSubstring(from), ContainSubstring(to),
				ContainSubstring("Ready"))),
		))

		By("the API server is replaced, and the first new node boots and waits")
		harness.Writes.StopFailing(namespace, "ControlPlane")
		added := nptest.WaitForNodesFrom(ctx, r.pool(ctx), newImage, 1)[0]
		Eventually(waitingFor(ctx, r, added), within, harness.Interval).Should(BeTrue())
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(from),
			kubernetesVersionUpToDate(metav1.ConditionFalse, "UpdatingAPIServer",
				Equal("The condition VersionUpToDate of the ControlPlane object "+r.name+
					" is False with the reason UpdatingAPIServer.")),
			clusterCondition("Ready", metav1.ConditionFalse, "NodePoolNotReady", Not(BeEmpty())),
		))

		By("the controller manager and the scheduler are replaced")
		r.player.hold(true, "-controller-manager", "-scheduler")
		r.player.hold(false, "-apiserver")
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(from),
			kubernetesVersionUpToDate(metav1.ConditionFalse, "UpdatingControllerManagerAndScheduler",
				Not(BeEmpty())),
			clusterCondition("Ready", metav1.ConditionFalse, "NodePoolNotReady", Not(BeEmpty())),
		))

		By("the workload cluster is told the version, which it refuses for a while")
		harness.WorkloadClusters.Fail(errors.New("the workload cluster refuses the request"))
		r.player.hold(false, "-controller-manager", "-scheduler")
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(from),
			kubernetesVersionUpToDate(metav1.ConditionFalse, "UpdatingWorkloadCluster", Not(BeEmpty())),
		))

		By("the control plane is at the new version, and the nodes are replaced")
		harness.WorkloadClusters.Fail(nil)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(to),
			currentCondition(kubernetesVersionUpToDateType, metav1.ConditionTrue, "UpToDate", generation),
		))

		By("every node is new and ready: the upgrade is complete")
		Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			statusVersion(to),
			currentCondition(kubernetesVersionUpToDateType, metav1.ConditionTrue, "UpToDate", generation),
			currentCondition("Ready", metav1.ConditionTrue, "ClusterReady", generation),
		))
		w.expectNoViolation()
		Expect(r.clusterEvents(ctx)()).To(Equal(eventsBefore))
	})
})

var _ = Describe("A change back of the Kubernetes version of a Cluster object while status.version is behind", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-174] [CLUSTER-011] is accepted for the Cluster object, rejected for the ControlPlane object and "+
		"reported, replaces no replica, and a pool whose image was changed in the same update gets it", func() {
		r := newClusterRig(ctx, namespace)
		status := r.clusterStatus(ctx)
		Eventually(status, within, harness.Interval).Should(statusVersion(from))

		By("holding status.version at the old version while the control plane comes to the new one")
		harness.Writes.FailStatus(namespace, "Cluster")
		DeferCleanup(harness.Writes.StopFailingStatus, namespace, "Cluster")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Version = to })
		Eventually(r.at(ctx), upgradeWithin, harness.Interval).Should(Equal(to))
		Expect(status()).To(statusVersion(from))
		deployments := r.componentGenerations(ctx)
		before, err := deployments()
		Expect(err).NotTo(HaveOccurred())

		By("changing spec.version back, with the image of the pool, which the Cluster kind accepts by the copy " +
			"that is behind")
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(r.cluster), r.cluster)).To(Succeed())
		r.upgradeCluster(ctx, from, newImage)
		harness.Writes.StopFailingStatus(namespace, "Cluster")

		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			clusterCondition("Ready", metav1.ConditionFalse, "ChildWriteRejected", SatisfyAll(
				ContainSubstring("ControlPlane"), ContainSubstring("spec.version"),
				ContainSubstring("lowers the minor version: the control plane is at "+to))),
			kubernetesVersionUpToDate(metav1.ConditionFalse, "VersionNotApplied", Not(BeEmpty())),
			statusVersion(to),
		))
		Consistently(func() (string, error) {
			cp, err := r.controlPlane(ctx)
			return cp.Spec.Version, err
		}, noProgressFor, harness.Interval).Should(Equal(to))
		Expect(deployments()).To(Equal(before), "a replica of the control plane was replaced")
		Eventually(func() string {
			return nptest.ImageName(r.pool(ctx).Spec.BootImage)
		}, within, harness.Interval).Should(Equal(newImage))
		// The operator does not change spec.version itself.
		var current kubernetesimalv1alpha1.Cluster
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(r.cluster), &current)).To(Succeed())
		Expect(current.Spec.Version).To(Equal(from))

		By("changing to the new version again, which ends the report")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Version = to })
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			kubernetesVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
			Not(clusterCondition("Ready", metav1.ConditionFalse, "ChildWriteRejected", Not(BeNil()))),
		))
		Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
	})
})
