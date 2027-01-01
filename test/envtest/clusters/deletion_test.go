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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about deleting a Cluster object, CLUSTER-090 to
// CLUSTER-095, the deletion part of CLUSTER-103 and CLUSTER-120, and the row Deleting of CLUSTER-071 and
// CLUSTER-072.

// deletionBound is how long a test waits for a deletion that no requirement bounds to complete: the layers delete
// their virtual machines, Secrets, and Services first, which takes several rounds of theirs.
const deletionBound = 2 * within

// deletes records the children of a namespace that the operator deletes, in order.
type deletes struct {
	mu    sync.Mutex
	calls []child
}

// recordDeletes records the deletes of Etcd, ControlPlane, and NodePool objects of a namespace from now on.
func recordDeletes(namespace string) *deletes {
	d := &deletes{}
	harness.Writes.BeforeDelete(func(obj client.Object) {
		if obj.GetNamespace() != namespace {
			return
		}
		var kind string
		switch obj.(type) {
		case *kubernetesimalv1alpha1.Etcd:
			kind = "Etcd"
		case *kubernetesimalv1alpha1.ControlPlane:
			kind = "ControlPlane"
		case *kubernetesimalv1alpha1.NodePool:
			kind = "NodePool"
		default:
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.calls = append(d.calls, child{kind, obj.GetName()})
	})
	return d
}

// first returns the index of the first delete of a child, or -1.
func (d *deletes) first(c child) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, call := range d.calls {
		if call == c {
			return i
		}
	}
	return -1
}

var _ = Describe("Deleting a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-090] [CLUSTER-091] [CLUSTER-092] [CLUSTER-071] [CLUSTER-072] requests the deletion of every child "+
		"at once with ordinary deletes, the ControlPlane object no later than a node pool, writes no child "+
		"meanwhile, and the Cluster object is gone only after its last child", func() {
		cluster := newCluster(ctx, namespace, "held", withPools(pool("a", 0), pool("b", 0)))
		waitForChildren(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
		children := expectedChildren(cluster)
		held := holdChildren(ctx, cluster)
		recorded := recordDeletes(namespace)

		deleteCluster(ctx, cluster)
		for _, c := range children {
			Eventually(deletionStateOf(ctx, namespace, c), within, harness.Interval).Should(beingDeletedOrGone(),
				"%s", c)
		}
		for _, pool := range children[2:] {
			Expect(recorded.first(child{"ControlPlane", "held"})).To(BeNumerically("<", recorded.first(pool)),
				"the deletion of %s was requested before the one of the ControlPlane object", pool)
		}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(beingDeleted(children...))

		By("changing the Cluster object while it is being deleted")
		// The controllers of the children write the children too (the ControlPlane controller sets its
		// spec.controlPlaneEndpoint), so what is compared is what the Cluster controller writes: its entries of
		// managedFields, and the fields that the change would set.
		writes, err := clusterWrites(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools = append(c.Spec.NodePools, pool("c", 0))
			c.Spec.NodePools[0].Replicas = ptr.To[int32](2)
			c.Spec.ControlPlane.Replicas = ptr.To[int32](3)
		})
		Consistently(func(g Gomega) {
			g.Expect(clusterWrites(ctx, cluster)()).To(Equal(writes), "a child was written while deleting")
			var cp kubernetesimalv1alpha1.ControlPlane
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "held"}, &cp)).
				To(Succeed())
			g.Expect(cp.Spec.Replicas).NotTo(HaveValue(BeEquivalentTo(3)), "the ControlPlane object was written")
			var np kubernetesimalv1alpha1.NodePool
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "held-a"}, &np)).
				To(Succeed())
			g.Expect(np.Spec.Replicas).NotTo(HaveValue(BeEquivalentTo(2)), "the NodePool object was written")
		}, noProgressFor, harness.Interval).Should(Succeed())
		Expect(exists(ctx, namespace, child{"NodePool", "held-c"})()).To(BeFalse(), "a child was created while deleting")
		Expect(clusterGone(ctx, cluster)()).To(BeFalse(), "the Cluster object went before its children")

		By("letting the children go one at a time")
		for i, c := range children {
			releaseObject(ctx, held[c])
			Eventually(exists(ctx, namespace, c), deletionBound, harness.Interval).Should(BeFalse(), "%s", c)
			if i < len(children)-1 {
				Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(beingDeleted(children[i+1:]...))
			}
		}
		Eventually(clusterGone(ctx, cluster), within, harness.Interval).Should(BeTrue())
	})

	It("[CLUSTER-090] leaves nothing of the cluster: the children, the virtual machines, the Secrets, the Services, "+
		"and the PersistentVolumeClaims of the data disks are gone, or wait only for the garbage collector, when the "+
		"Cluster object is gone", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "whole", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resource.MustParse("1Gi")}
		})
		readyEtcdOf(ctx, m, cluster)
		Eventually(leftOf(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			ContainElement(HavePrefix("PersistentVolumeClaim ")),
			ContainElement(HavePrefix("VirtualMachineInstance ")),
			ContainElement(HavePrefix("Secret whole-")),
			ContainElement(HavePrefix("Service whole")),
		))

		deleteCluster(ctx, cluster)
		Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
		// The objects of the members (their Secrets of user data and their Services) are owned by the EtcdNode
		// objects and removed by the garbage collector, which envtest does not run.
		Expect(leftOfButGarbage(ctx, cluster)()).To(BeEmpty())
	})

	DescribeTable("[CLUSTER-094] completes", func(prepare func(*kubernetesimalv1alpha1.Cluster)) {
		cluster := newCluster(ctx, namespace, "incomplete")
		prepare(cluster)
		deleteCluster(ctx, cluster)
		Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
		for _, c := range expectedChildren(cluster) {
			Expect(exists(ctx, namespace, c)()).To(BeFalse(), "%s", c)
		}
	},
		Entry("when its etcd cluster was never ready", func(cluster *kubernetesimalv1alpha1.Cluster) {
			waitForChildren(ctx, cluster)
		}),
		Entry("when its API server never answered", func(cluster *kubernetesimalv1alpha1.Cluster) {
			m := harness.NewMemberModel(ctx, namespace)
			readyEtcdOf(ctx, m, cluster)
			waitForChildren(ctx, cluster)
		}),
		Entry("when its Etcd object is lost", func(cluster *kubernetesimalv1alpha1.Cluster) {
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
			c := child{"Etcd", cluster.Name}
			old, err := c.get(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			remove(ctx, old)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
				Should(lost(c, "it does not exist anymore"))
		}),
		Entry("when its ControlPlane object is lost and still being deleted",
			func(cluster *kubernetesimalv1alpha1.Cluster) {
				waitForChildren(ctx, cluster)
				Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
				c := child{"ControlPlane", cluster.Name}
				held := holdObject(ctx, namespace, c)
				deleteChild(ctx, namespace, c)
				Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(lost(c, "it is being deleted"))
				go func() {
					defer GinkgoRecover()
					time.Sleep(noProgressFor)
					releaseObject(ctx, held)
				}()
			}),
	)

	DescribeTable("[CLUSTER-094] [CLUSTER-095] [CLUSTER-103] [CLUSTER-092] completes while an object with an "+
		"expected name is not owned, and leaves it and a NodePool object of a user as they are",
		func(stranger child, created []child) {
			foreign := foreignChild(ctx, namespace, stranger)
			cluster := newCluster(ctx, namespace, "crowded", withPools(pool("workers", 0)))
			for _, c := range created {
				Eventually(ownedChild(ctx, cluster, c), within, harness.Interval).ShouldNot(BeNil(), "%s", c)
			}
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(haveNameConflict("True",
				naming(stranger)))
			mine := userNodePool(ctx, cluster, "crowded-mine")
			strangerState, err := stateOf(ctx, foreign)()
			Expect(err).NotTo(HaveOccurred())
			mineState, err := stateOf(ctx, mine)()
			Expect(err).NotTo(HaveOccurred())

			deleteCluster(ctx, cluster)
			Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
			Expect(stateOf(ctx, foreign)()).To(Equal(strangerState))
			Expect(stateOf(ctx, mine)()).To(Equal(mineState))
			Expect(deletionStateOf(ctx, namespace, stranger)()).To(HaveField("Deleting", BeFalse()))
			Expect(deletionStateOf(ctx, namespace, child{"NodePool", "crowded-mine"})()).
				To(HaveField("Deleting", BeFalse()))
		},
		Entry("the Etcd object", child{"Etcd", "crowded"}, nil),
		Entry("the ControlPlane object", child{"ControlPlane", "crowded"}, []child{{"Etcd", "crowded"}}),
		Entry("a NodePool object", child{"NodePool", "crowded-workers"},
			[]child{{"Etcd", "crowded"}, {"ControlPlane", "crowded"}}),
	)

	It("[CLUSTER-095] [CLUSTER-103] does not delete an object that took the place of a child after the operator "+
		"read the child", func() {
		cluster := newCluster(ctx, namespace, "replaced", withPools(pool("workers", 0)))
		waitForChildren(ctx, cluster)
		c := child{"NodePool", "replaced-workers"}
		var once sync.Once
		var stranger client.Object
		harness.Writes.BeforeDelete(func(obj client.Object) {
			if obj.GetNamespace() != namespace || obj.GetName() != c.name {
				return
			}
			if _, ok := obj.(*kubernetesimalv1alpha1.NodePool); !ok {
				return
			}
			once.Do(func() {
				defer GinkgoRecover()
				// The child is replaced by an object of someone else between the read and the delete of the operator.
				var current client.Object
				Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
					var err error
					if current, err = c.get(ctx, namespace); err != nil {
						return err
					}
					current.SetFinalizers(nil)
					return harness.K8sClient.Update(ctx, current)
				})).To(Succeed())
				Expect(client.IgnoreNotFound(harness.K8sClient.Delete(ctx, current))).To(Succeed())
				Eventually(exists(ctx, namespace, c), within, harness.Interval).Should(BeFalse())
				stranger = foreignChild(ctx, namespace, c)
			})
		})

		deleteCluster(ctx, cluster)
		Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
		Expect(stranger).NotTo(BeNil(), "the operator did not delete the child")
		Expect(deletionStateOf(ctx, namespace, c)()).To(SatisfyAll(
			HaveField("Exists", BeTrue()),
			HaveField("Deleting", BeFalse()),
		), "the object that took the place of the child was deleted")
		Expect(stateOf(ctx, stranger)()).To(HaveField("OwnerReferences", BeEmpty()))
	})

	It("[CLUSTER-120] tries the deletion of a child again until it succeeds, and another Cluster object is not held "+
		"up", func() {
		cluster := newCluster(ctx, namespace, "retried", withPools(pool("workers", 0)))
		otherNamespace := harness.NewNamespace(ctx)
		other := newCluster(ctx, otherNamespace, "unhindered", withPools(pool("workers", 0)))
		waitForChildren(ctx, cluster)
		waitForChildren(ctx, other)
		harness.Writes.FailDelete(namespace, "NodePool")

		deleteCluster(ctx, cluster)
		deleteCluster(ctx, other)
		for _, c := range []child{{"Etcd", "retried"}, {"ControlPlane", "retried"}} {
			Eventually(deletionStateOf(ctx, namespace, c), within, harness.Interval).Should(beingDeletedOrGone(),
				"%s", c)
		}
		Eventually(clusterGone(ctx, other), deletionBound, harness.Interval).Should(BeTrue())
		Expect(harness.Writes.DeleteAttempts(namespace, "NodePool")).To(BeNumerically(">=", 2))
		Expect(clusterGone(ctx, cluster)()).To(BeFalse())
		// The ControlPlane object takes its own time to go.
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(beingDeleted(child{"NodePool", "retried-workers"}))
		Expect(clusterGone(ctx, cluster)()).To(BeFalse())

		harness.Writes.Reset()
		Eventually(clusterGone(ctx, cluster), deletionBound+retryDelayCap, harness.Interval).Should(BeTrue())
	})
})

var _ = Describe("Deleting a Cluster object with nodes", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-093] completes while a PodDisruptionBudget allows no eviction, also for a pool that was being "+
		"removed with a blocked drain, and evicts nothing", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "drained", withPools(pool("workers", 1), pool("old", 1)))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		readyEtcdOf(ctx, m, cluster)
		answerAPIServer(ctx, cluster, apiServerVersion)
		kept := machinesOf(ctx, cluster, "workers", 1)[0]
		removed := machinesOf(ctx, cluster, "old", 1)[0]
		readyNode(ctx, kept)
		readyNode(ctx, removed)
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "kept", kept, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.PodOn(ctx, namespace, "guarded", removed, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")

		By("removing the pool old while the PodDisruptionBudget blocks its drain")
		changeCluster(ctx, cluster, withoutPool("old"))
		Eventually(func() (string, error) {
			obj, err := child{"NodePool", "drained-old"}.get(ctx, namespace)
			if err != nil {
				return "", err
			}
			condition := meta.FindStatusCondition(obj.(*kubernetesimalv1alpha1.NodePool).Status.Conditions,
				kubernetesimalv1alpha1.NodePoolConditionTypeReady)
			if condition == nil {
				return "", nil
			}
			return condition.Reason, nil
		}, within, harness.Interval).Should(Equal(kubernetesimalv1alpha1.NodePoolReasonDrainBlocked))
		evicted := nptest.Evictions(namespace, namespace, "guarded")()

		deleteCluster(ctx, cluster)
		Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
		Expect(nptest.Evictions(namespace, namespace, "kept")()).To(BeZero(), "a node of the cluster was drained")
		Expect(nptest.Evictions(namespace, namespace, "guarded")()).To(BeNumerically("<=", evicted+1),
			"the blocked drain went on after the deletion of the ControlPlane object began")
	})
})
