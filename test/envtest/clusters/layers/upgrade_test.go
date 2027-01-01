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
	"fmt"
	"sort"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim UPG-061 to UPG-063 and UPG-066 to UPG-069 of docs/specs/upgrade/spec.md, and CLUSTER-175 of
// docs/specs/cluster/spec.md: the order of a Kubernetes upgrade that the layers keep, with and without a Cluster
// object. The end-to-end test TestClusterUpgrade of issue #743 claims the rest.

var _ = Describe("A Kubernetes upgrade of the layers without a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	for _, order := range []string{"the version first", "the image first", "both in one moment"} {
		It(fmt.Sprintf("[UPG-061] [UPG-062] [UPG-063] [UPG-068] becomes complete in the order of the layers when "+
			"spec.version of the ControlPlane object and the image of its NodePool object are changed, %s", order),
			func() {
				r := newLayersRig(ctx, namespace)
				unchanged := r.unchangedByTheUpgrade(ctx)
				before, err := unchanged()
				Expect(err).NotTo(HaveOccurred())
				w := startWatch(ctx, r)
				rollout := nptest.WatchRollout(ctx, r.pool(ctx), nodes)

				switch order {
				case "the version first":
					r.changeControlPlaneVersion(ctx, to)
					Eventually(r.at(ctx), upgradeWithin, harness.Interval).Should(Equal(to))
					// The nodes of from stay under a control plane of to until the image changes (UPG-066).
					Consistently(nptest.NodesFrom(ctx, r.pool(ctx), oldImage), noProgressFor, harness.Interval).
						Should(HaveLen(nodes))
					r.changePoolImage(ctx, newImage)
				case "the image first":
					r.player.holdAll(true)
					r.changePoolImage(ctx, newImage)
					added := nptest.WaitForNodesFrom(ctx, r.pool(ctx), newImage, 1)[0]
					Eventually(waitingFor(ctx, r, added), within, harness.Interval).Should(BeTrue())
					Consistently(nptest.NodesFrom(ctx, r.pool(ctx), oldImage), noProgressFor, harness.Interval).
						Should(HaveLen(nodes))
					r.player.holdAll(false)
					r.changeControlPlaneVersion(ctx, to)
				case "both in one moment":
					r.changeControlPlaneVersion(ctx, to)
					r.changePoolImage(ctx, newImage)
				}

				Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
				Expect(r.componentVersions(ctx)()).To(Equal(allAt(to)))
				w.expectNoViolation()
				w.expectNoEarlyJoin(ctx)
				rollout.Stop()
				rollout.ExpectNoViolation()
				Expect(unchanged()).To(Equal(before))
			})
	}
})

// waitingFor returns a function that says whether a node waits for the control plane: its condition ImageChecked is
// False with the reason WaitingForControlPlaneVersion.
func waitingFor(ctx context.Context, r *rig, name string) func() (bool, error) {
	return func() (bool, error) {
		node, err := nptest.WorkerNode(ctx, r.namespace, name)()
		if err != nil {
			return false, err
		}
		c := node.Status.ImageCheck()
		return c != nil && c.Status == metav1.ConditionFalse &&
			c.Reason == kubernetesimalv1alpha1.WorkerNodeReasonWaitingForControlPlaneVersion, nil
	}
}

// readyNodesFrom returns a function that returns the sorted names of the ready nodes of an image of the pool of a
// rig, which are not being removed.
func readyNodesFrom(ctx context.Context, r *rig, image string) func() ([]string, error) {
	return func() ([]string, error) {
		poolNodes, err := nptest.PoolNodes(ctx, r.pool(ctx))()
		if err != nil {
			return nil, err
		}
		var names []string
		for name, node := range poolNodes {
			if node.Image == image && !node.Removing && node.Ready {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		return names, nil
	}
}

// joins returns a function that counts the runs of kubeadm join on the nodes of an image of the pool of a rig.
func joins(ctx context.Context, r *rig, image string) func() (int, error) {
	return func() (int, error) {
		pool := r.pool(ctx)
		names, err := nptest.NodesFrom(ctx, pool, image)()
		if err != nil {
			return 0, err
		}
		count := 0
		for _, name := range names {
			count += nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()
		}
		return count, nil
	}
}

var _ = Describe("A Kubernetes upgrade of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-175] [UPG-062] [UPG-063] [UPG-068] passes the version and the image on at once, within one minute, "+
		"while the control plane is held at its first part, and no node of the new version joins before the control "+
		"plane is at it", func() {
		r := newClusterRig(ctx, namespace)
		unchanged := r.unchangedByTheUpgrade(ctx)
		before, err := unchanged()
		Expect(err).NotTo(HaveOccurred())
		w := startWatch(ctx, r)
		rollout := nptest.WatchRollout(ctx, r.pool(ctx), nodes)

		By("one update of the version and the image, while no replica of the API server is replaced")
		r.player.hold(true, "-apiserver")
		r.upgradeCluster(ctx, to, newImage)
		Eventually(func() (string, error) {
			cp, err := r.controlPlane(ctx)
			return cp.Spec.Version, err
		}, within, harness.Interval).Should(Equal(to))
		Eventually(func() (string, error) {
			return nptest.ImageName(r.pool(ctx).Spec.BootImage), nil
		}, within, harness.Interval).Should(Equal(newImage))
		Eventually(r.componentVersions(ctx), within, harness.Interval).Should(Equal(map[string]string{
			"-apiserver": to, "-controller-manager": from, "-scheduler": from}))

		By("the first new node boots and waits, and no node of the new version joins")
		added := nptest.WaitForNodesFrom(ctx, r.pool(ctx), newImage, 1)[0]
		Eventually(waitingFor(ctx, r, added), within, harness.Interval).Should(BeTrue())
		Consistently(joins(ctx, r, newImage), noProgressFor, harness.Interval).Should(BeZero())
		Expect(r.at(ctx)()).To(Equal(from))

		By("the control plane goes on, and the nodes are replaced")
		r.player.hold(false, "-apiserver")
		Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
		w.expectNoViolation()
		w.expectNoEarlyJoin(ctx)
		rollout.Stop()
		rollout.ExpectNoViolation()
		Expect(unchanged()).To(Equal(before))
	})

	It("[CLUSTER-175] [UPG-066] keeps every node after an update of the version alone, and adds and replaces nodes "+
		"of the image of the minor version before", func() {
		r := newClusterRig(ctx, namespace)
		workerNodes := nptest.WorkerNodes(ctx, namespace)
		uids, err := workerNodes()
		Expect(err).NotTo(HaveOccurred())
		Expect(uids).To(HaveLen(nodes))
		pool := r.pool(ctx)
		machines, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())

		By("an update of the version alone: the control plane comes to the new version, and the nodes stay")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Version = to })
		Eventually(r.at(ctx), upgradeWithin, harness.Interval).Should(Equal(to))
		Consistently(workerNodes, noProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(machines))
		Expect(r.settledAt(ctx, to, oldImage)()).To(Succeed())
		for name := range uids {
			Expect(nptest.NodeObject(ctx, name)()).To(nptest.BeSchedulable())
		}

		By("the pool is made larger: a node of the image of the minor version before joins")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.NodePools[0].Replicas = ptr.To[int32](3) })
		Eventually(func() (int32, error) {
			return r.pool(ctx).Status.ReadyReplicas, nil
		}, upgradeWithin, harness.Interval).Should(BeEquivalentTo(3))

		By("a virtual machine is lost: a node of the same image takes its place and joins")
		var lost string
		for name := range uids {
			lost = name
			break
		}
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: lost}, &vmi)).To(Succeed())
		Expect(harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())
		Eventually(func() ([]string, error) {
			names, err := nptest.MachineNames(ctx, r.pool(ctx))()
			return names, err
		}, upgradeWithin, harness.Interval).ShouldNot(ContainElement(lost))
		// The status of the pool still counts the lost node until a controller writes it again, so the nodes are
		// waited for first, and the status only after them.
		Eventually(readyNodesFrom(ctx, r, oldImage), upgradeWithin, harness.Interval).Should(
			SatisfyAll(HaveLen(3), Not(ContainElement(lost))))
		Eventually(func() (kubernetesimalv1alpha1.NodePoolStatus, error) {
			return r.pool(ctx).Status, nil
		}, upgradeWithin, harness.Interval).Should(SatisfyAll(
			HaveField("Replicas", BeEquivalentTo(3)), HaveField("ReadyReplicas", BeEquivalentTo(3))))
		Expect(nptest.NodesFrom(ctx, r.pool(ctx), oldImage)()).To(HaveLen(3))
		Expect(r.at(ctx)()).To(Equal(to))
	})

	It("[UPG-067] takes nothing away while a new replica of the API server never becomes ready, and ends when the "+
		"change is taken back", func() {
		r := newClusterRig(ctx, namespace)
		uids, err := nptest.MachineUIDs(ctx, r.pool(ctx))()
		Expect(err).NotTo(HaveOccurred())
		w := startWatch(ctx, r)

		By("an upgrade whose new API server never becomes ready")
		r.player.setNeverReady(true)
		r.upgradeCluster(ctx, to, newImage)
		added := nptest.WaitForNodesFrom(ctx, r.pool(ctx), newImage, 1)[0]
		Eventually(waitingFor(ctx, r, added), within, harness.Interval).Should(BeTrue())
		Consistently(func() (map[string]string, error) {
			return r.componentVersions(ctx)()
		}, noProgressFor, harness.Interval).Should(Equal(map[string]string{
			"-apiserver": to, "-controller-manager": from, "-scheduler": from}))
		Expect(joins(ctx, r, newImage)()).To(BeZero())
		Expect(r.at(ctx)()).To(Equal(from))
		for name := range uids {
			Expect(nptest.NodeObject(ctx, name)()).To(nptest.BeSchedulable())
		}

		By("taking the change back: the cluster is as before, with the same nodes")
		r.player.setNeverReady(false)
		r.upgradeCluster(ctx, from, oldImage)
		Eventually(r.settledAt(ctx, from, oldImage), upgradeWithin, harness.Interval).Should(Succeed())
		Eventually(r.componentVersions(ctx), within, harness.Interval).Should(Equal(allAt(from)))
		Expect(nptest.MachineUIDs(ctx, r.pool(ctx))()).To(Equal(uids))
		w.expectNoViolation()
	})

	It("[UPG-067] keeps the old nodes and the control plane at the new version while a new node fails its check, "+
		"and ends when the image is changed", func() {
		r := newClusterRig(ctx, namespace)
		const broken = "registry.example:5000/kubernetesimal/node-image:broken@" + nptest.ImageDigest
		r.images.set(broken, "v1.35.9")

		By("the control plane comes to the new version, and then the image of a wrong version is used")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Version = to })
		Eventually(r.at(ctx), upgradeWithin, harness.Interval).Should(Equal(to))
		old, err := nptest.MachineUIDs(ctx, r.pool(ctx))()
		Expect(err).NotTo(HaveOccurred())
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].BootImage = nptest.ContainerDisk(broken)
		})
		Eventually(func() (kubernetesimalv1alpha1.NodePoolStatus, error) {
			return r.pool(ctx).Status, nil
		}, upgradeWithin, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, Not(BeEmpty())))
		Consistently(func() (map[string]types.UID, error) {
			uids, err := nptest.MachineUIDs(ctx, r.pool(ctx))()
			for name := range uids {
				if _, ok := old[name]; !ok {
					delete(uids, name)
				}
			}
			return uids, err
		}, noProgressFor, harness.Interval).Should(Equal(old))
		Expect(r.pool(ctx).Status.ReadyReplicas).To(BeEquivalentTo(nodes))
		Expect(r.at(ctx)()).To(Equal(to))
		Expect(r.componentVersions(ctx)()).To(Equal(allAt(to)))

		By("changing the image to one of the new version ends it")
		r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].BootImage = nptest.ContainerDisk(newImage)
		})
		Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
	})

	It("[UPG-069] [UPG-062] [UPG-063] carries the upgrade on after a restart of the operator at each part", func() {
		r := newClusterRig(ctx, namespace)
		w := startWatch(ctx, r)
		rollout := nptest.WatchRollout(ctx, r.pool(ctx), nodes)
		restart := func() {
			harness.StopManager()
			time.Sleep(time.Second)
			harness.StartManager()
		}

		By("restarting while the API server is replaced")
		r.player.holdAll(true)
		r.upgradeCluster(ctx, to, newImage)
		Eventually(r.componentVersions(ctx), within, harness.Interval).Should(Equal(map[string]string{
			"-apiserver": to, "-controller-manager": from, "-scheduler": from}))
		restart()
		Consistently(r.componentVersions(ctx), noProgressFor/2, harness.Interval).Should(Equal(map[string]string{
			"-apiserver": to, "-controller-manager": from, "-scheduler": from}))

		By("restarting while the controller manager and the scheduler are replaced")
		r.player.hold(false, "-apiserver")
		Eventually(r.componentVersions(ctx), within, harness.Interval).Should(Equal(allAt(to)))
		restart()

		By("restarting while the workload cluster is told the version, which it refuses for a while")
		harness.WorkloadClusters.Fail(fmt.Errorf("the workload cluster refuses the request"))
		r.player.holdAll(false)
		Eventually(func() (string, error) {
			cp, err := r.controlPlane(ctx)
			if err != nil {
				return "", err
			}
			for _, c := range cp.Status.Conditions {
				if c.Type == kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate {
					return c.Reason, nil
				}
			}
			return "", nil
		}, within, harness.Interval).Should(Equal(kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster))
		restart()
		harness.WorkloadClusters.Fail(nil)

		By("restarting while a new node waits or the nodes are replaced")
		Eventually(r.at(ctx), upgradeWithin, harness.Interval).Should(Equal(to))
		nptest.WaitForNodesFrom(ctx, r.pool(ctx), newImage, 1)
		restart()
		Eventually(func() ([]string, error) {
			return nptest.NodesFrom(ctx, r.pool(ctx), oldImage)()
		}, upgradeWithin, harness.Interval).Should(HaveLen(1))
		restart()

		Eventually(r.settledAt(ctx, to, newImage), upgradeWithin, harness.Interval).Should(Succeed())
		w.expectNoViolation()
		w.expectNoEarlyJoin(ctx)
		rollout.Stop()
		rollout.ExpectNoViolation()
	})
})
