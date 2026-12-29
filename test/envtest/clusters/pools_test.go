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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about adding and removing node pools,
// CLUSTER-032 to CLUSTER-034, and that the operator leaves alone the NodePool objects that a Cluster object does not
// own when an entry is removed: CLUSTER-077 for "not changed" and "not deleted", and CLUSTER-103 for a removed entry.

// uidOf returns a function that reads the UID of a child, or an error when it is not there.
func uidOf(ctx context.Context, namespace string, c child) func() (types.UID, error) {
	return func() (types.UID, error) {
		obj, err := c.get(ctx, namespace)
		if err != nil {
			return "", err
		}
		return obj.GetUID(), nil
	}
}

// gone returns a function that says whether the object with the UID of obj is gone.
func gone(ctx context.Context, obj client.Object) func() (bool, error) {
	return func() (bool, error) {
		current := obj.DeepCopyObject().(client.Object)
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), current)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		return current.GetUID() != obj.GetUID(), nil
	}
}

// withoutPool removes the entry of spec.nodePools with the name.
func withoutPool(name string) func(*kubernetesimalv1alpha1.Cluster) {
	return func(c *kubernetesimalv1alpha1.Cluster) {
		var kept []kubernetesimalv1alpha1.ClusterNodePoolSpec
		for _, p := range c.Spec.NodePools {
			if p.Name != name {
				kept = append(kept, p)
			}
		}
		c.Spec.NodePools = kept
	}
}

// withPool adds an entry to spec.nodePools.
func withPool(p kubernetesimalv1alpha1.ClusterNodePoolSpec) func(*kubernetesimalv1alpha1.Cluster) {
	return func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.NodePools = append(c.Spec.NodePools, p)
	}
}

var _ = Describe("The node pools of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-032] gets a NodePool object for an entry that is added, and the other children are not changed",
		func() {
			cluster := newCluster(ctx, namespace, "added", withPools(pool("workers", 1)))
			waitForChildren(ctx, cluster)
			before := settledIdentities(ctx, cluster)

			changeCluster(ctx, cluster, withPool(pool("extra", 2)))

			Eventually(ownedChild(ctx, cluster, child{"NodePool", "added-extra"}), within, harness.Interval).
				ShouldNot(BeNil())
			expectSpecsOfTheTable(ctx, cluster)
			Expect(identities(ctx, cluster)()).To(Equal(before))
			Expect(nodePoolsOf(ctx, cluster)()).To(Equal([]string{"added-extra", "added-workers"}))
		})

	It("[CLUSTER-033] deletes the NodePool object of an entry that is removed, with an ordinary delete, and the "+
		"other children are not changed", func() {
		cluster := newCluster(ctx, namespace, "removed", withPools(pool("workers", 1), pool("old", 0)))
		waitForChildren(ctx, cluster)
		before := settledIdentities(ctx, cluster)
		old := holdObject(ctx, namespace, child{"NodePool", "removed-old"})

		changeCluster(ctx, cluster, withoutPool("old"))

		Eventually(func() (*metav1.Time, error) {
			obj, err := child{"NodePool", "removed-old"}.get(ctx, namespace)
			return obj.GetDeletionTimestamp(), err
		}, within, harness.Interval).ShouldNot(BeNil())
		current, err := child{"NodePool", "removed-old"}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(current.GetUID()).To(Equal(old.GetUID()))
		Expect(current.GetFinalizers()).NotTo(ContainElement(metav1.FinalizerDeleteDependents),
			"the NodePool object was deleted in the foreground")
		Expect(current.GetFinalizers()).NotTo(ContainElement(metav1.FinalizerOrphanDependents),
			"the NodePool object was deleted with its dependents orphaned")

		releaseObject(ctx, old)
		Eventually(gone(ctx, old), within, harness.Interval).Should(BeTrue())
		Consistently(exists(ctx, namespace, child{"NodePool", "removed-old"}), noProgressFor/2, harness.Interval).
			Should(BeFalse(), "the NodePool object of the removed entry was created again")

		delete(before, "NodePool removed-old")
		var stored kubernetesimalv1alpha1.Cluster
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &stored)).To(Succeed())
		Expect(identities(ctx, &stored)()).To(Equal(before))
		Expect(nodePoolsOf(ctx, cluster)()).To(Equal([]string{"removed-workers"}))
	})

	It("[CLUSTER-033] takes an entry whose name is changed for a removed entry and an added one", func() {
		cluster := newCluster(ctx, namespace, "renamed", withPools(pool("workers", 0), pool("other", 0)))
		waitForChildren(ctx, cluster)
		before := settledIdentities(ctx, cluster)
		old, err := child{"NodePool", "renamed-workers"}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())

		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].Name = "builders"
		})

		Eventually(ownedChild(ctx, cluster, child{"NodePool", "renamed-builders"}), within, harness.Interval).
			ShouldNot(BeNil())
		Eventually(gone(ctx, old), within, harness.Interval).Should(BeTrue())
		Expect(nodePoolsOf(ctx, cluster)()).To(Equal([]string{"renamed-builders", "renamed-other"}))
		expectSpecsOfTheTable(ctx, cluster)
		other, err := child{"NodePool", "renamed-other"}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(identity{UID: other.GetUID(), Generation: other.GetGeneration()}).
			To(Equal(before["NodePool renamed-other"]))
	})

	It("[CLUSTER-033] deletes the NodePool object of an entry that is removed also while the ControlPlane object is "+
		"not owned", func() {
		cluster := newCluster(ctx, namespace, "gated", withPools(pool("workers", 0), pool("old", 0)))
		waitForChildren(ctx, cluster)
		old, err := child{"NodePool", "gated-old"}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())

		By("taking the controller reference away from the ControlPlane object, which makes it an object in the way")
		// Taking the reference away changes no generation, so the controller sees it with the next change of the
		// Cluster object, which removes the entry.
		changeChild(ctx, namespace, child{"ControlPlane", cluster.Name}, func(o client.Object) {
			o.SetOwnerReferences(nil)
		})
		changeCluster(ctx, cluster, withoutPool("old"))

		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"ControlPlane", cluster.Name})))
		Eventually(gone(ctx, old), within, harness.Interval).Should(BeTrue())
		Expect(nodePoolsOf(ctx, cluster)()).To(Equal([]string{"gated-workers"}))
	})

	It("[CLUSTER-034] creates the NodePool object of an added entry only after the old one of its name is gone, "+
		"and does not stop the deletion of the old one", func() {
		cluster := newCluster(ctx, namespace, "again", withPools(pool("workers", 0), pool("back", 0)))
		waitForChildren(ctx, cluster)
		c := child{"NodePool", "again-back"}
		old := holdObject(ctx, namespace, c)

		changeCluster(ctx, cluster, withoutPool("back"))
		Eventually(func() (*metav1.Time, error) {
			obj, err := c.get(ctx, namespace)
			return obj.GetDeletionTimestamp(), err
		}, within, harness.Interval).ShouldNot(BeNil())

		changeCluster(ctx, cluster, withPool(pool("back", 3)))
		Consistently(func() (bool, error) {
			obj, err := c.get(ctx, namespace)
			if err != nil {
				return false, err
			}
			return obj.GetUID() == old.GetUID() && obj.GetDeletionTimestamp() != nil, nil
		}, noProgressFor/2, harness.Interval).Should(BeTrue(), "the old NodePool object was replaced or kept")

		releaseObject(ctx, old)
		Eventually(func() (types.UID, error) {
			obj, err := ownedChild(ctx, cluster, c)()
			if err != nil {
				return "", err
			}
			return obj.GetUID(), nil
		}, within, harness.Interval).ShouldNot(Equal(old.GetUID()))
		expectSpecsOfTheTable(ctx, cluster)
		Expect(specOf(ctx, namespace, c)()).To(HaveKeyWithValue("replicas", BeEquivalentTo(3)))
	})
})

var _ = Describe("A NodePool object that a Cluster object does not own", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-077] is not changed and not deleted when the Cluster object changes and its entries are removed, "+
		"also when its name begins with the name of the cluster", func() {
		cluster := newCluster(ctx, namespace, "web", withPools(pool("workers", 0), pool("q", 0)))
		waitForChildren(ctx, cluster)

		By("creating a NodePool object of a user that names the ControlPlane object of the cluster")
		mine := &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      "web-mine",
				Labels:    map[string]string{foreignLabel: "true"},
			},
			Spec: kubernetesimalv1alpha1.NodePoolSpec{
				ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "web"},
				Replicas:        ptr.To[int32](0),
				BootImage:       containerDisk(nodeImage),
			},
		}
		Expect(harness.K8sClient.Create(ctx, mine)).To(Succeed())

		By("creating a NodePool object that refers to the Cluster object without being controlled by it")
		loose := foreignChild(ctx, namespace, child{"NodePool", "web-loose"})
		changeChild(ctx, namespace, child{"NodePool", "web-loose"}, func(o client.Object) {
			o.SetOwnerReferences([]metav1.OwnerReference{{
				APIVersion: kubernetesimalv1alpha1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       cluster.Name,
				UID:        cluster.UID,
			}})
		})

		By("creating the Cluster object web-x, whose pool q has a name that begins with the name of the cluster")
		other := newCluster(ctx, namespace, "web-x", withPools(pool("q", 0)))
		waitForChildren(ctx, other)
		otherPool := child{"NodePool", "web-x-q"}
		otherUID, err := uidOf(ctx, namespace, otherPool)()
		Expect(err).NotTo(HaveOccurred())

		strangers := []client.Object{mine, loose}
		states := map[string]*foreignState{}
		for _, s := range strangers {
			state, err := stateOf(ctx, s)()
			Expect(err).NotTo(HaveOccurred())
			states[s.GetName()] = state
		}
		otherState, err := stateOf(ctx, &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: otherPool.name},
		})()
		Expect(err).NotTo(HaveOccurred())

		By("changing the Cluster object web and removing its entries")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].Replicas = ptr.To[int32](2)
		})
		expectSpecsOfTheTable(ctx, cluster)
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.NodePools = nil })
		Eventually(nodePoolsOf(ctx, cluster), within, harness.Interval).Should(BeEmpty())

		for _, s := range strangers {
			Consistently(stateOf(ctx, s), noProgressFor, harness.Interval).Should(Equal(states[s.GetName()]),
				"the NodePool object %s", s.GetName())
			Expect(uidOf(ctx, namespace, child{"NodePool", s.GetName()})()).To(Equal(s.GetUID()))
		}
		Expect(stateOf(ctx, &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: otherPool.name},
		})()).To(Equal(otherState))
		Expect(uidOf(ctx, namespace, otherPool)()).To(Equal(otherUID))
		Expect(ownedChild(ctx, other, otherPool)()).NotTo(BeNil())
	})

	It("[CLUSTER-103] is not deleted when the entry of its name is removed, and stays as it is", func() {
		stranger := foreignChild(ctx, namespace, child{"NodePool", "held-taken"})
		state, err := stateOf(ctx, stranger)()
		Expect(err).NotTo(HaveOccurred())

		cluster := newCluster(ctx, namespace, "held", withPools(pool("workers", 0), pool("taken", 0)))
		Eventually(ownedChild(ctx, cluster, child{"NodePool", "held-workers"}), within, harness.Interval).
			ShouldNot(BeNil())
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"NodePool", "held-taken"})))

		changeCluster(ctx, cluster, withoutPool("taken"))
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))

		Consistently(stateOf(ctx, stranger), noProgressFor, harness.Interval).Should(Equal(state))
		Expect(uidOf(ctx, namespace, child{"NodePool", "held-taken"})()).To(Equal(stranger.GetUID()))
		Expect(nodePoolsOf(ctx, cluster)()).To(Equal([]string{"held-workers"}))
	})
})
