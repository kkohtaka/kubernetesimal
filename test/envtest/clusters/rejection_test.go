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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about a write of a child that is rejected,
// CLUSTER-130 to CLUSTER-136. A ValidatingAdmissionPolicy of the test has the API server itself reject a write, as a
// rule of a kind or a policy of the management cluster would. Where a test needs answers that a policy cannot give,
// such as a text that differs with every attempt or a failure for a while, harness.Writes answers in place of the
// API server.

// policyMessage is the message with which the policies of these tests refuse a write.
const policyMessage = "the test refuses three members of etcd"

// refuseThreeMembers has the API server refuse every creation and update of an Etcd object of a namespace with
// three members.
func refuseThreeMembers(ctx context.Context, namespace string) *policy {
	return refuseEtcd(ctx, namespace,
		[]admissionregistrationv1.OperationType{admissionregistrationv1.Create, admissionregistrationv1.Update},
		"object.spec.replicas != 3", policyMessage, etcdProbe(3))
}

// etcdSpecOf returns a function that reads the spec and the generation of the Etcd object of a cluster.
func etcdSpecOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (etcdState, error) {
	return func() (etcdState, error) {
		var etcd kubernetesimalv1alpha1.Etcd
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd)
		return etcdState{Spec: etcd.Spec, Generation: etcd.Generation}, err
	}
}

type etcdState struct {
	Spec       kubernetesimalv1alpha1.EtcdSpec
	Generation int64
}

// rejectionEvents returns a function that reads the notes of the events ChildWriteRejected of a Cluster object.
func rejectionEvents(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return warningEvents(ctx, cluster, childWriteRejected)
}

// threeMembersAndMore changes a Cluster object to three members of etcd, another boot image of etcd, and another boot
// image of the pool a, in one update.
func threeMembersAndMore(c *kubernetesimalv1alpha1.Cluster) {
	c.Spec.Etcd.Replicas = ptr.To[int32](3)
	c.Spec.Etcd.BootImage = containerDisk(otherEtcdImage)
	c.Spec.NodePools[0].BootImage = containerDisk(otherNodeImage)
}

var _ = Describe("A Cluster object whose update of a child the API server rejects", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-130] [CLUSTER-131] [CLUSTER-132] [CLUSTER-133] [CLUSTER-135] reports the rejection, holds every "+
		"change of that child, and ends when the change is undone", func() {
		cluster := newCluster(ctx, namespace, "refused", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		settledIdentities(ctx, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(notRejected())
		availableBefore, err := conditionOf(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeAvailable)()
		Expect(err).NotTo(HaveOccurred())
		etcdBefore, err := etcdSpecOf(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		refuseThreeMembers(ctx, namespace)

		changeCluster(ctx, cluster, threeMembersAndMore)

		etcd := child{"Etcd", "refused"}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(rejectedWrite("update", etcd, policyMessage))
		// CLUSTER-133: nothing of the Etcd object changed, also the boot image that the API server would accept
		// alone. The change of the node pool in the same update arrived.
		Consistently(etcdSpecOf(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(etcdBefore))
		Eventually(func() (string, error) {
			var p kubernetesimalv1alpha1.NodePool
			err := harness.K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "refused-a"}, &p)
			if p.Spec.BootImage.ContainerDisk == nil {
				return "", err
			}
			return p.Spec.BootImage.ContainerDisk.Image, err
		}, within, harness.Interval).Should(Equal(otherNodeImage))
		// CLUSTER-130: Available is not changed by it.
		Expect(conditionOf(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeAvailable)()).
			To(Equal(availableBefore))
		// CLUSTER-132: one event that names the update of the Etcd object and holds the text of the API server.
		Eventually(rejectionEvents(ctx, cluster), within, harness.Interval).Should(ConsistOf(
			SatisfyAll(ContainSubstring("update"), naming(etcd), ContainSubstring(policyMessage))))

		// CLUSTER-133: a direct change of the Etcd object is not put back while its update is rejected. The change
		// starts another attempt, which records no further event (CLUSTER-132).
		changeChild(ctx, namespace, etcd, func(obj client.Object) {
			obj.(*kubernetesimalv1alpha1.Etcd).Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "login"}, Key: "password",
			}
		})
		Consistently(func() (*corev1.SecretKeySelector, error) {
			state, err := etcdSpecOf(ctx, cluster)()
			return state.Spec.LoginPasswordSecretKeySelector, err
		}, noProgressFor, harness.Interval).ShouldNot(BeNil())
		Expect(clusterStatus(ctx, cluster)()).To(rejectedWrite("update", etcd, policyMessage))
		Expect(rejectionEvents(ctx, cluster)()).To(HaveLen(1))

		// CLUSTER-135: once the change is undone, the update succeeds with every value of CLUSTER-021, also the
		// boot image that was held up, and the direct change is put back. No event is recorded for the end.
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](1) })
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(notRejected())
		Eventually(func() (kubernetesimalv1alpha1.EtcdSpec, error) {
			state, err := etcdSpecOf(ctx, cluster)()
			return state.Spec, err
		}, within, harness.Interval).Should(SatisfyAll(
			HaveField("Replicas", HaveValue(BeEquivalentTo(1))),
			HaveField("BootImage.ContainerDisk.Image", otherEtcdImage),
			HaveField("LoginPasswordSecretKeySelector", BeNil()),
		))
		Consistently(rejectionEvents(ctx, cluster), noProgressFor, harness.Interval).Should(HaveLen(1))
	})

	It("[CLUSTER-156] [CLUSTER-130] [CLUSTER-131] [CLUSTER-133] [CLUSTER-135] accepts a change back to a lower "+
		"minor version while status.etcdVersion is behind, and reports that the Etcd kind rejects it (ETCD-201), "+
		"the example of issue #790", func() {
		m := harness.NewMemberModel(ctx, namespace)
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.6.0" })
		cluster := newCluster(ctx, namespace, "lowered", withPools(pool("a", 0)), withEtcd("3.6.18", 1))
		readyEtcdOf(ctx, m, cluster)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(etcdVersionIs("3.6.18"))

		By("holding status.etcdVersion at 3.6.18 while the etcd cluster comes to 3.7.5")
		harness.Writes.FailStatus(namespace, "Cluster")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Version = "3.7.5" })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, etcdOf(ctx, cluster), 1, "3.7.5"))
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		Eventually(func() (string, error) {
			var etcd kubernetesimalv1alpha1.Etcd
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd)
			return etcd.Status.Version, err
		}, within, harness.Interval).Should(Equal("3.7.5"))
		Expect(clusterStatus(ctx, cluster)()).To(etcdVersionIs("3.6.18"))
		etcdBefore, err := etcdSpecOf(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		members := m.Members()

		By("changing spec.etcd.version back to 3.6.18, which the Cluster kind accepts by the copy that is behind")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.Version = "3.6.18"
			c.Spec.Etcd.Replicas = ptr.To[int32](3)
		})
		harness.Writes.StopFailingStatus(namespace, "Cluster")

		etcd := child{"Etcd", "lowered"}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
			rejectedWrite("update", etcd, "lowers the minor version: the cluster is at 3.7.5"),
			ready(metav1.ConditionFalse, childWriteRejected, ContainSubstring("spec.version")),
			etcdVersionIs("3.7.5")))
		Consistently(etcdSpecOf(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(etcdBefore))
		Expect(m.Members()).To(Equal(members), "a member was replaced")
		Expect(rejectionEvents(ctx, cluster)()).To(ConsistOf(
			SatisfyAll(naming(etcd), ContainSubstring("lowers the minor version"))))
		// The operator does not change spec.etcd.version itself.
		var current kubernetesimalv1alpha1.Cluster
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)).To(Succeed())
		Expect(current.Spec.Etcd.Version).To(Equal("3.6.18"))

		By("changing to another version that the Etcd kind rejects, which the Cluster kind now rejects too")
		expectEtcdVersionRejected(tryEtcdVersion(ctx, cluster, "3.6.17"),
			"lowers the minor version: the etcd cluster is at 3.7.5")

		By("changing to a version that the Etcd kind accepts, which ends the report, and the held number of " +
			"members arrives")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Version = "3.7.5" })
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(notRejected())
		Eventually(func() (kubernetesimalv1alpha1.EtcdSpec, error) {
			state, err := etcdSpecOf(ctx, cluster)()
			return state.Spec, err
		}, within, harness.Interval).Should(SatisfyAll(
			HaveField("Version", HaveValue(Equal("3.7.5"))),
			HaveField("Replicas", HaveValue(BeEquivalentTo(3))),
		))
	})

	It("[CLUSTER-134] [CLUSTER-135] goes on without a change of the Cluster object once the cause is gone", func() {
		cluster := newCluster(ctx, namespace, "unblocked", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		p := refuseThreeMembers(ctx, namespace)
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](3) })
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(rejectedWrite("update", child{"Etcd", "unblocked"}, policyMessage))

		p.remove(ctx)

		Eventually(func() (*int32, error) {
			state, err := etcdSpecOf(ctx, cluster)()
			return state.Spec.Replicas, err
		}, within, harness.Interval).Should(HaveValue(BeEquivalentTo(3)))
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(notRejected())
		Consistently(rejectionEvents(ctx, cluster), noProgressFor, harness.Interval).Should(HaveLen(1))
	})

	It("[CLUSTER-132] records another event when the write of another child comes first", func() {
		cluster := newCluster(ctx, namespace, "second", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		refused := &writes{}
		refused.answer(namespace, "ControlPlane", func(harness.Write) error {
			return invalid("ControlPlane", "second", "spec.replicas", "the test refuses the control plane")
		})
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
		})
		controlPlane := child{"ControlPlane", "second"}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(rejectedWrite("update", controlPlane, "the test refuses the control plane"))
		Eventually(rejectionEvents(ctx, cluster), within, harness.Interval).Should(ConsistOf(
			SatisfyAll(naming(controlPlane), ContainSubstring("the test refuses the control plane"))))

		refuseThreeMembers(ctx, namespace)
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](3) })
		etcd := child{"Etcd", "second"}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(rejectedWrite("update", etcd, policyMessage))
		Eventually(rejectionEvents(ctx, cluster), within, harness.Interval).Should(ConsistOf(
			SatisfyAll(naming(controlPlane), ContainSubstring("the test refuses the control plane")),
			SatisfyAll(naming(etcd), ContainSubstring(policyMessage))))
		Consistently(rejectionEvents(ctx, cluster), noProgressFor, harness.Interval).Should(HaveLen(2))
	})

	It("[CLUSTER-134] [CLUSTER-131] sends the write again at least once a minute, no more often than once in 10 "+
		"seconds while nothing changes, and at once with the values of a change", func() {
		cluster := newCluster(ctx, namespace, "attempts", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		var attempt atomic.Int32
		refused := &writes{}
		refused.answer(namespace, "Etcd", func(harness.Write) error {
			return invalid("Etcd", "attempts", "spec.replicas",
				fmt.Sprintf("the test refuses attempt %d", attempt.Add(1)))
		})
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](3) })

		Eventually(refused.count, within, harness.Interval).Should(BeNumerically(">=", 1))
		Eventually(refused.count, 2*within, harness.Interval).Should(BeNumerically(">=", 3))
		seen := refused.all()
		for i := 1; i < len(seen); i++ {
			gap := seen[i].Time.Sub(seen[i-1].Time)
			Expect(gap).To(BeNumerically(">=", 10*time.Second-500*time.Millisecond),
				"two attempts %s apart while nothing changed", gap)
			Expect(gap).To(BeNumerically("<=", within), "two attempts %s apart", gap)
		}
		for _, write := range seen {
			Expect(write.Spec).To(HaveKeyWithValue("replicas", BeEquivalentTo(3)))
		}
		// CLUSTER-131: the message holds the text of the latest attempt.
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(rejectedWrite("update",
			child{"Etcd", "attempts"}, fmt.Sprintf("the test refuses attempt %d", attempt.Load())))

		// A change of the Cluster object is sent within the bound, with the values that the Cluster object has then.
		before := refused.count()
		changed := time.Now()
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.BootImage = containerDisk(otherEtcdImage)
		})
		Eventually(func() []harness.Write { return refused.all()[before:] }, within, harness.Interval).
			Should(ContainElement(HaveField("Spec", HaveKeyWithValue("bootImage",
				HaveKeyWithValue("containerDisk", HaveKeyWithValue("image", otherEtcdImage))))))
		Expect(refused.all()[before].Time.Sub(changed)).To(BeNumerically("<", within))

		// So is a change of the child.
		before = refused.count()
		changeChild(ctx, namespace, child{"Etcd", "attempts"}, func(obj client.Object) {
			obj.(*kubernetesimalv1alpha1.Etcd).Spec.Replicas = ptr.To[int32](2)
		})
		Eventually(refused.count, within, harness.Interval).Should(BeNumerically(">", before))
	})

	It("[CLUSTER-135] keeps the report while a later attempt fails for a while", func() {
		cluster := newCluster(ctx, namespace, "flaky", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		var failing atomic.Bool
		refused := &writes{}
		refused.answer(namespace, "Etcd", func(harness.Write) error {
			if failing.Load() {
				return apierrors.NewInternalError(fmt.Errorf("the test makes this write fail for a while"))
			}
			return invalid("Etcd", "flaky", "spec.replicas", "the test refuses the update")
		})
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](3) })
		etcd := child{"Etcd", "flaky"}
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(rejectedWrite("update", etcd, "the test refuses the update"))

		failing.Store(true)
		before := refused.count()
		Eventually(refused.count, within, harness.Interval).Should(BeNumerically(">", before))
		Consistently(clusterStatus(ctx, cluster), noProgressFor, harness.Interval).
			Should(rejectedWrite("update", etcd, "the test refuses the update"))

		harness.Writes.Reset()
		Eventually(func() (*int32, error) {
			state, err := etcdSpecOf(ctx, cluster)()
			return state.Spec.Replicas, err
		}, within+retryDelayCap, harness.Interval).Should(HaveValue(BeEquivalentTo(3)))
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(notRejected())
	})
})

var _ = Describe("A Cluster object whose creation of a child the API server rejects", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-130] [CLUSTER-131] [CLUSTER-133] reports it, and creates no child that needs the Etcd object",
		func() {
			refuseEtcd(ctx, namespace, []admissionregistrationv1.OperationType{admissionregistrationv1.Create},
				"false", "the test refuses every Etcd object", etcdProbe(1))
			cluster := newCluster(ctx, namespace, "uncreated", withPools(pool("a", 0)))

			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
				Should(rejectedWrite("create", child{"Etcd", "uncreated"}, "the test refuses every Etcd object"))
			Consistently(func() (bool, error) {
				for _, c := range []child{{"Etcd", "uncreated"}, {"ControlPlane", "uncreated"},
					{"NodePool", "uncreated-a"}} {
					if found, err := exists(ctx, namespace, c)(); found || err != nil {
						return true, err
					}
				}
				return false, nil
			}, noProgressFor, harness.Interval).Should(BeFalse())
			Expect(clusterStatus(ctx, cluster)()).To(available(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ClusterReasonControlPlaneNotAvailable, Not(ContainSubstring("refuses"))))
		})
})

var _ = Describe("A Cluster object whose write of a child fails for a while", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	for _, tc := range []struct {
		name   string
		answer func() error
	}{
		{"500", func() error { return apierrors.NewInternalError(fmt.Errorf("the test makes this write fail")) }},
		{"409", func() error {
			return apierrors.NewConflict(schema.GroupResource{
				Group: kubernetesimalv1alpha1.GroupVersion.Group, Resource: "etcds",
			}, "transient", fmt.Errorf("the test makes this write conflict"))
		}},
	} {
		It("[CLUSTER-136] does not report it as rejected when the API server answers "+tc.name, func() {
			cluster := newCluster(ctx, namespace, "transient", withPools(pool("a", 0)))
			waitForChildren(ctx, cluster)
			refused := &writes{}
			refused.answer(namespace, "Etcd", func(harness.Write) error { return tc.answer() })
			changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
				c.Spec.Etcd.Replicas = ptr.To[int32](3)
			})

			Eventually(refused.count, within, harness.Interval).Should(BeNumerically(">=", 2))
			Consistently(clusterStatus(ctx, cluster), noProgressFor, harness.Interval).Should(notRejected())
			Expect(rejectionEvents(ctx, cluster)()).To(BeEmpty())

			harness.Writes.Reset()
			Eventually(func() (*int32, error) {
				state, err := etcdSpecOf(ctx, cluster)()
				return state.Spec.Replicas, err
			}, within+retryDelayCap, harness.Interval).Should(HaveValue(BeEquivalentTo(3)))
		})
	}
})

var _ = Describe("A Cluster object being deleted whose deletion of a child the API server rejects", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-132] records the event, and Ready stays as CLUSTER-092 says", func() {
		cluster := newCluster(ctx, namespace, "undeleted", withPools(pool("a", 0)))
		waitForChildren(ctx, cluster)
		var deletes atomic.Int32
		harness.Writes.Answer(namespace, "NodePool", func(write harness.Write) error {
			if write.Operation != harness.WriteDelete {
				return nil
			}
			deletes.Add(1)
			return apierrors.NewForbidden(schema.GroupResource{
				Group: kubernetesimalv1alpha1.GroupVersion.Group, Resource: "nodepools",
			}, write.Name, fmt.Errorf("the test refuses to delete node pools"))
		})
		deleteCluster(ctx, cluster)

		pool := child{"NodePool", "undeleted-a"}
		Eventually(rejectionEvents(ctx, cluster), within, harness.Interval).Should(ConsistOf(SatisfyAll(
			ContainSubstring("delete"), naming(pool), ContainSubstring("the test refuses to delete node pools"))))
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(beingDeleted(pool))
		Eventually(deletes.Load, within, harness.Interval).Should(BeNumerically(">=", 2))
		Expect(rejectionEvents(ctx, cluster)()).To(HaveLen(1))

		harness.Writes.Reset()
		Eventually(clusterGone(ctx, cluster), within+retryDelayCap, harness.Interval).Should(BeTrue())
	})
})

// invalid returns the answer of the API server to a write of an object that a rule of its kind refuses.
func invalid(kind, name, path, message string) error {
	return apierrors.NewInvalid(schema.GroupKind{Group: kubernetesimalv1alpha1.GroupVersion.Group, Kind: kind}, name,
		field.ErrorList{field.Invalid(field.NewPath(path), nil, message)})
}
