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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about a lost Etcd or ControlPlane object,
// CLUSTER-061 to CLUSTER-064, and the rows EtcdLost and ControlPlaneLost of CLUSTER-071 and CLUSTER-072.

// othersOf returns the identities of the children of a Cluster object other than one.
func othersOf(identities map[string]identity, c child) map[string]identity {
	others := map[string]identity{}
	for k, v := range identities {
		if k != c.String() {
			others[k] = v
		}
	}
	return others
}

// lostEventReason returns the reason of the event of CLUSTER-063 for the kind of a child.
func lostEventReason(c child) string {
	if c.kind == "Etcd" {
		return kubernetesimalv1alpha1.ClusterEventReasonEtcdLost
	}
	return kubernetesimalv1alpha1.ClusterEventReasonControlPlaneLost
}

var _ = Describe("An Etcd or a ControlPlane object of a Cluster object that is lost", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	// othersNow returns a function that reads the identities of the children of a Cluster object other than one.
	othersNow := func(cluster *kubernetesimalv1alpha1.Cluster, c child) func() (map[string]identity, error) {
		return func() (map[string]identity, error) {
			found := map[string]identity{}
			for _, other := range expectedChildren(cluster) {
				if other == c {
					continue
				}
				obj, err := other.get(ctx, cluster.Namespace)
				if err != nil {
					return nil, err
				}
				found[other.String()] = identity{UID: obj.GetUID(), Generation: obj.GetGeneration()}
			}
			return found, nil
		}
	}

	DescribeTable("[CLUSTER-061] [CLUSTER-063] [CLUSTER-064] [CLUSTER-071] [CLUSTER-072] is lost while it is "+
		"being deleted and once it is gone, is not created again, also after a restart of the operator, and the "+
		"other children stay as they are",
		func(kind string) {
			name := "lost-" + strings.ToLower(kind)
			cluster := newCluster(ctx, namespace, name, withPools(pool("workers", 0)))
			c := child{kind, name}
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
			before := othersOf(settledIdentities(ctx, cluster), c)

			By("deleting the object directly while a finalizer of the test holds it")
			held := holdObject(ctx, namespace, c)
			deleteChild(ctx, namespace, c)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(lost(c, "it is being deleted"))
			Eventually(warningEvents(ctx, cluster, lostEventReason(c)), within, harness.Interval).
				Should(Equal([]string{"The " + kind + " object " + name + " is lost."}))

			By("letting the object go")
			releaseObject(ctx, held)
			Eventually(gone(ctx, held), within, harness.Interval).Should(BeTrue())
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
				Should(lost(c, "it does not exist anymore"))
			Consistently(exists(ctx, namespace, c), noProgressFor, harness.Interval).Should(BeFalse(),
				"the lost object was created again")
			Expect(othersNow(cluster, c)()).To(Equal(before), "another child changed because of the loss")

			By("restarting the operator")
			harness.StopManager()
			harness.StartManager()
			Consistently(exists(ctx, namespace, c), noProgressFor, harness.Interval).Should(BeFalse(),
				"the lost object was created again after a restart")
			Expect(clusterStatus(ctx, cluster)()).To(SatisfyAll(lost(c, "it does not exist anymore"),
				created(true, true)))
			Expect(othersNow(cluster, c)()).To(Equal(before), "another child changed after the restart")
			Expect(warningEvents(ctx, cluster, lostEventReason(c))()).To(HaveLen(1),
				"the loss was recorded more than once")
		},
		Entry("the Etcd object", "Etcd"),
		Entry("the ControlPlane object", "ControlPlane"),
	)

	DescribeTable("[CLUSTER-061] [CLUSTER-063] [CLUSTER-064] [CLUSTER-100] is lost once its owner reference is "+
		"removed, and is left as it is",
		func(kind string) {
			name := "disowned-" + strings.ToLower(kind)
			cluster := newCluster(ctx, namespace, name, withPools(pool("workers", 0)))
			c := child{kind, name}
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
			before := othersOf(settledIdentities(ctx, cluster), c)

			obj := disown(ctx, namespace, c)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
				lost(c, "it exists and is not owned by the Cluster object"),
				haveNameConflict("True", naming(c)),
			))
			Eventually(warningEvents(ctx, cluster, lostEventReason(c)), within, harness.Interval).
				Should(Equal([]string{"The " + kind + " object " + name + " is lost."}))
			state, err := stateOf(ctx, obj)()
			Expect(err).NotTo(HaveOccurred())
			Consistently(stateOf(ctx, obj), noProgressFor, harness.Interval).Should(Equal(state),
				"the operator changed or deleted the object")
			Expect(othersNow(cluster, c)()).To(Equal(before), "another child changed because of the loss")
		},
		Entry("the Etcd object", "Etcd"),
		Entry("the ControlPlane object", "ControlPlane"),
	)

	It("[CLUSTER-061] [CLUSTER-064] keeps the other children while the Etcd object is lost: a change of the "+
		"Cluster object reaches them, and a NodePool object that is deleted directly is created again", func() {
		cluster := newCluster(ctx, namespace, "keeps", withPools(pool("workers", 0)))
		waitForChildren(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
		deleteChild(ctx, namespace, child{"Etcd", "keeps"})
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(lost(child{"Etcd", "keeps"}, "it does not exist anymore"))

		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
		})
		Eventually(func() (*int32, error) {
			return controlPlaneOf(ctx, cluster).Spec.Replicas, nil
		}, within, harness.Interval).Should(HaveValue(BeEquivalentTo(2)))

		old, err := child{"NodePool", "keeps-workers"}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		remove(ctx, old)
		Eventually(uidOf(ctx, namespace, child{"NodePool", "keeps-workers"}), within, harness.Interval).
			ShouldNot(SatisfyAny(BeEmpty(), Equal(old.GetUID())))
		Consistently(exists(ctx, namespace, child{"Etcd", "keeps"}), noProgressFor, harness.Interval).
			Should(BeFalse(), "the lost Etcd object was created again")
	})

	It("[CLUSTER-062] [CLUSTER-076] has status.initialization once the children exist, and again after the status "+
		"is emptied, while the children exist and while the Etcd object is lost and being deleted", func() {
		cluster := newCluster(ctx, namespace, "remembered", withPools(pool("workers", 0)))
		waitForChildren(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))

		By("emptying the status while the children exist")
		emptyStatus(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			created(true, true),
			HaveField("Conditions", ContainElement(HaveField("Type", "Available"))),
			HaveField("Conditions", ContainElement(HaveField("Type", "Ready"))),
		))

		By("emptying the status while the Etcd object is lost and being deleted")
		c := child{"Etcd", "remembered"}
		holdObject(ctx, namespace, c)
		deleteChild(ctx, namespace, c)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(lost(c, "it is being deleted"))
		emptyStatus(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			created(true, true),
			lost(c, "it is being deleted"),
		))
	})

	It("[CLUSTER-062] has no status.initialization for an Etcd object that it never created or owned", func() {
		foreignChild(ctx, namespace, child{"Etcd", "stranger"})
		cluster := newCluster(ctx, namespace, "stranger")
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(haveNameConflict("True",
			naming(child{"Etcd", "stranger"})))
		Consistently(clusterStatus(ctx, cluster), noProgressFor, harness.Interval).Should(created(false, false))
	})

	It("[CLUSTER-061] does not take a child that the cache does not show yet for a lost one, when the children are "+
		"created and after a restart of the operator", func() {
		var clusters []*kubernetesimalv1alpha1.Cluster
		for _, name := range []string{"fresh-a", "fresh-b", "fresh-c", "fresh-d"} {
			clusters = append(clusters, newCluster(ctx, namespace, name, withPools(pool("workers", 0))))
		}
		noLoss := func() error {
			for _, cluster := range clusters {
				for _, reason := range []string{"EtcdLost", "ControlPlaneLost"} {
					notes, err := warningEvents(ctx, cluster, reason)()
					if err != nil {
						return err
					}
					Expect(notes).To(BeEmpty(), "%s was reported for %s", reason, cluster.Name)
				}
				status, err := clusterStatus(ctx, cluster)()
				if err != nil {
					return err
				}
				for _, condition := range status.Conditions {
					Expect(condition.Reason).NotTo(BeElementOf("EtcdLost", "ControlPlaneLost"), "%s", cluster.Name)
				}
			}
			return nil
		}
		for _, cluster := range clusters {
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
		}
		Consistently(noLoss, noProgressFor, harness.Interval).Should(Succeed())

		harness.StopManager()
		harness.StartManager()
		Consistently(noLoss, noProgressFor, harness.Interval).Should(Succeed())
	})

	It("[CLUSTER-090] gives the finalizer to a Cluster object that does not have it, as a build of main left it",
		func() {
			cluster := newCluster(ctx, namespace, "unfinalized")
			finalizers := func() ([]string, error) {
				var current kubernetesimalv1alpha1.Cluster
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)
				return current.Finalizers, err
			}
			Eventually(finalizers, within, harness.Interval).Should(ContainElement(operatorFinalizer))
			changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Finalizers = nil })
			Eventually(finalizers, within, harness.Interval).Should(ContainElement(operatorFinalizer))
		})
})
