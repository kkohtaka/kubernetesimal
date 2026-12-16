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

package members

import (
	"context"
	"fmt"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim ETCD-111 of docs/specs/etcd/spec.md: a write of one part of the status does not change another
// part, also when the two writes happen at the same time and each was computed from a copy of the status that does
// not show the other.
//
// Each test holds back a write of one part of the operator after the operator has computed it from the status that
// it had read, lets the other part write its own fields meanwhile, and then lets the held write through. What the API
// server answers the held write with is the status right after it, which must still show what the other part wrote.
//
// The part that checks the health of etcd writes the conditions Ready and MembersHealthy and
// status.initialization. The part that manages the objects writes everything else.

// etcdProberPart returns what of the status of an Etcd object the part of the operator that checks health writes.
func etcdProberPart(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	return &kubernetesimalv1alpha1.EtcdStatus{
		Initialization: status.Initialization,
		Conditions: conditionsOf(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeReady, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
	}
}

// etcdReconcilerPart returns what of the status of an Etcd object the part of the operator that manages the objects
// writes.
func etcdReconcilerPart(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	part := status.DeepCopy()
	part.Initialization = nil
	part.Conditions = conditionsOf(status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeNameConflict)
	return part
}

// nodeProberPart and nodeReconcilerPart are the same for the status of an EtcdNode object.
func nodeProberPart(status *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
	return &kubernetesimalv1alpha1.EtcdNodeStatus{
		Initialization: status.Initialization,
		Conditions:     conditionsOf(status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
	}
}

func nodeReconcilerPart(status *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
	part := status.DeepCopy()
	part.Initialization = nil
	part.Conditions = conditionsOf(status.Conditions,
		kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned,
		kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized,
		kubernetesimalv1alpha1.EtcdNodeConditionTypeNameConflict)
	return part
}

// conditionsOf returns the conditions of the given types, in the order of the types.
func conditionsOf(conditions []metav1.Condition, conditionTypes ...string) []metav1.Condition {
	var of []metav1.Condition
	for _, conditionType := range conditionTypes {
		if condition := meta.FindStatusCondition(conditions, conditionType); condition != nil {
			of = append(of, *condition)
		}
	}
	return of
}

// disownService takes the owner references off a Service of the operator, so that the operator finds a Service under
// the name that it uses and that it does not own, and reports a conflict of names. The change of the Service makes
// the operator look at it at once.
func disownService(ctx context.Context, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		var service corev1.Service
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &service); err != nil {
			return err
		}
		service.OwnerReferences = nil
		return harness.K8sClient.Update(ctx, &service)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// releaseHold lets a held write through, and waits until the API server has answered it.
func releaseHold(hold *harness.StatusWriteHold, obj client.Object) {
	hold.Release()
	EventuallyWithOffset(1, hold.Done, harness.Timeout, harness.Interval).Should(BeClosed())
	ExpectWithOffset(1, hold.Result(obj)).To(Succeed())
}

// notReadyCluster creates an Etcd object of one member that is provisioned, whose cluster and member do not answer a
// health check yet. It returns the Etcd object, its member, the address where the member answers, and the answers of
// the fake etcd, once the conditions Ready of both are False.
func notReadyCluster(
	ctx context.Context,
	namespace string,
) (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, string, *harness.FakeMembers) {
	e := harness.NewEtcd(ctx, namespace)
	node, ip := harness.WaitForNode(ctx, namespace)
	members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e)}
	members.Answer()
	EventuallyWithOffset(1, harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
		WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()),
		HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
			HaveField("Status", metav1.ConditionFalse),
		))),
	))
	EventuallyWithOffset(1, harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
		HaveField("ServiceRef", Not(BeNil())),
		HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
			HaveField("Status", metav1.ConditionFalse),
		))),
	))
	return e, node, fmt.Sprintf("%s:2379", ip), members
}

var _ = Describe("Two parts of the operator that write the status", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		DeferCleanup(harness.ResetFakes)
	})

	It("[ETCD-111] keep what the other writes when the health check writes Ready of an Etcd object", func() {
		e, _, _, members := notReadyCluster(ctx, namespace)

		By("holding back the write of the status that makes Ready True")
		hold := harness.Writes.HoldStatus(namespace, "Etcd",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionTrue))
		members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = true })
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the other part write the condition NameConflict meanwhile")
		disownService(ctx, namespace, e.Name)
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdStatus).NameConflict, naming("Service", e.Name)))
		before, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("letting the held write through")
		var written kubernetesimalv1alpha1.Etcd
		releaseHold(hold, &written)
		Expect(written.Status.IsReady()).To(BeTrue())
		Expect(written.Status.HasBecomeReady()).To(BeTrue())
		Expect(etcdReconcilerPart(&written.Status)).To(Equal(etcdReconcilerPart(before)))
	})

	It("[ETCD-111] keep what the other writes when the operator writes NameConflict of an Etcd object", func() {
		e, _, _, members := notReadyCluster(ctx, namespace)

		By("holding back the write of the status that makes NameConflict True")
		hold := harness.Writes.HoldStatus(namespace, "Etcd",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdConditionTypeNameConflict, metav1.ConditionTrue))
		disownService(ctx, namespace, e.Name)
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the health check write Ready meanwhile")
		members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = true })
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).IsReady, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).HasBecomeReady, BeTrue()),
		))
		before, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("letting the held write through")
		var written kubernetesimalv1alpha1.Etcd
		releaseHold(hold, &written)
		Expect(written.Status.NameConflict()).To(naming("Service", e.Name))
		Expect(etcdProberPart(&written.Status)).To(Equal(etcdProberPart(before)))
	})

	// The specification speaks about the Etcd kind only. The internal EtcdNode kind has two writers as well, and
	// behaves the same, which these tests show without claiming a requirement.

	It("keep what the other writes when the health check writes Ready of an EtcdNode object", func() {
		_, node, address, members := notReadyCluster(ctx, namespace)

		By("holding back the write of the status that makes Ready True")
		hold := harness.Writes.HoldStatus(namespace, "EtcdNode",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue))
		members.Set(func(m *harness.FakeMembers) { m.HealthyMember = address })
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the other part write the condition NameConflict meanwhile")
		disownService(ctx, namespace, node.Status.PeerServiceRef.Name)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).NameConflict,
				naming("Service", node.Status.PeerServiceRef.Name)))
		before, err := harness.NodeStatus(ctx, node)()
		Expect(err).NotTo(HaveOccurred())

		By("letting the held write through")
		var written kubernetesimalv1alpha1.EtcdNode
		releaseHold(hold, &written)
		Expect(written.Status.IsReady()).To(BeTrue())
		Expect(written.Status.HasBecomeReady()).To(BeTrue())
		Expect(nodeReconcilerPart(&written.Status)).To(Equal(nodeReconcilerPart(before)))
	})

	It("keep what the other writes when the operator writes NameConflict of an EtcdNode object", func() {
		_, node, address, members := notReadyCluster(ctx, namespace)

		By("holding back the write of the status that makes NameConflict True")
		hold := harness.Writes.HoldStatus(namespace, "EtcdNode",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdNodeConditionTypeNameConflict, metav1.ConditionTrue))
		disownService(ctx, namespace, node.Status.PeerServiceRef.Name)
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the health check write Ready meanwhile")
		members.Set(func(m *harness.FakeMembers) { m.HealthyMember = address })
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).HasBecomeReady, BeTrue()),
		))
		before, err := harness.NodeStatus(ctx, node)()
		Expect(err).NotTo(HaveOccurred())

		By("letting the held write through")
		var written kubernetesimalv1alpha1.EtcdNode
		releaseHold(hold, &written)
		Expect(written.Status.NameConflict()).To(naming("Service", node.Status.PeerServiceRef.Name))
		Expect(nodeProberPart(&written.Status)).To(Equal(nodeProberPart(before)))
	})
})
