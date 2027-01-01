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
	"encoding/json"
	"fmt"
	"sort"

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
// The part that checks the health of etcd writes the conditions Ready, MembersHealthy, VersionUpToDate,
// CertificatesUpToDate, and DatabaseSizeWithinLimit, status.version, status.certificatesExpirationTime, and status.initialization. The part that
// manages the objects writes everything else.

// etcdProberPart returns what of the status of an Etcd object the part of the operator that checks health writes.
func etcdProberPart(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	return &kubernetesimalv1alpha1.EtcdStatus{
		Initialization:             status.Initialization,
		Version:                    status.Version,
		CertificatesExpirationTime: status.CertificatesExpirationTime,
		Conditions: conditionsOf(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeReady, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate,
			kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate,
			kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit),
	}
}

// etcdReconcilerPart returns what of the status of an Etcd object the part of the operator that manages the objects
// writes.
func etcdReconcilerPart(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	part := status.DeepCopy()
	part.Initialization = nil
	part.Version = ""
	part.CertificatesExpirationTime = nil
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

// statusManagers returns, for each field manager that applies the status of an object, the fields of the status that
// it owns, each as the path of metadata.managedFields, such as `f:status/f:phase`.
func statusManagers(obj client.Object) (map[string][]string, error) {
	managers := map[string][]string{}
	for _, entry := range obj.GetManagedFields() {
		if entry.Subresource != "status" || entry.FieldsV1 == nil {
			continue
		}
		if entry.Operation != metav1.ManagedFieldsOperationApply {
			return nil, fmt.Errorf("%s writes the status with %s, not with an apply", entry.Manager, entry.Operation)
		}
		var fields map[string]any
		if err := json.Unmarshal(entry.FieldsV1.GetRawBytes(), &fields); err != nil {
			return nil, err
		}
		paths := ownedPaths("", fields)
		sort.Strings(paths)
		managers[entry.Manager] = append(managers[entry.Manager], paths...)
	}
	return managers, nil
}

// ownedPaths returns the paths of the fields that a tree of metadata.managedFields owns. A field is owned when its
// node is empty, or has the member ".", as a list item does.
func ownedPaths(prefix string, tree map[string]any) []string {
	var paths []string
	for key, child := range tree {
		if key == "." {
			paths = append(paths, prefix)
			continue
		}
		path := key
		if prefix != "" {
			path = prefix + "/" + key
		}
		subtree, _ := child.(map[string]any)
		if len(subtree) == 0 {
			paths = append(paths, path)
			continue
		}
		paths = append(paths, ownedPaths(path, subtree)...)
	}
	return paths
}

// expectStatusOwners checks that the status of an object is applied by exactly two field managers, that each owns
// the fields that want says, among others of the same parent, and that no field is owned by both.
func expectStatusOwners(obj client.Object, want map[string][]string) {
	managers, err := statusManagers(obj)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	ExpectWithOffset(1, managers).To(HaveLen(len(want)), "the managers of the status: %v", managers)
	for _, name := range names {
		ExpectWithOffset(1, managers).To(HaveKey(name))
		for _, prefix := range want[name] {
			ExpectWithOffset(1, managers[name]).To(ContainElement(HavePrefix(prefix)),
				"%s does not own %s: %v", name, prefix, managers[name])
		}
	}
	owners := map[string]string{}
	for name, paths := range managers {
		for _, path := range paths {
			if other, ok := owners[path]; ok {
				Fail(fmt.Sprintf("%s and %s both own %s", other, name, path))
			}
			owners[path] = name
		}
	}
}

// conditionPath is the path of metadata.managedFields of a condition of a type.
func conditionPath(conditionType string) string {
	return fmt.Sprintf(`f:status/f:conditions/k:{"type":"%s"}`, conditionType)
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
		e, _, address, members := notReadyCluster(ctx, namespace)
		initial, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("holding back the write of the status that makes Ready True")
		hold := harness.Writes.HoldStatus(namespace, "Etcd",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionTrue))
		members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = true })
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the other part write readyReplicas and the phase meanwhile")
		members.Set(func(m *harness.FakeMembers) { m.HealthyMember = address })
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			HaveField("ReadyReplicas", int32(1)),
			HaveField("Phase", Not(Equal(initial.Phase))),
		))

		By("making the other part write the condition NameConflict as well")
		disownService(ctx, namespace, e.Name)
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdStatus).NameConflict, harness.Naming("Service", e.Name)))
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
		e, node, _, members := notReadyCluster(ctx, namespace)

		By("holding back the write of the status that makes NameConflict True")
		hold := harness.Writes.HoldStatus(namespace, "Etcd",
			harness.SettingCondition(kubernetesimalv1alpha1.EtcdConditionTypeNameConflict, metav1.ConditionTrue))
		disownService(ctx, namespace, e.Name)
		Eventually(hold.Held, harness.Timeout, harness.Interval).Should(BeClosed())

		By("making the health check write Ready, becameReady, MembersHealthy, VersionUpToDate, CertificatesUpToDate, " +
			"DatabaseSizeWithinLimit, the version, and certificatesExpirationTime meanwhile")
		members.Set(func(m *harness.FakeMembers) {
			m.ClusterHealthy = true
			m.List = harness.Listing(node.Name)
			m.ClusterVersion = "3.5.0"
		})
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).IsReady, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).HasBecomeReady, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).AreMembersHealthy, BeTrue()),
			HaveField("Version", "3.5.1"),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
				HaveField("Status", metav1.ConditionTrue),
			))),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate),
				HaveField("Status", metav1.ConditionTrue),
			))),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit),
				HaveField("Status", metav1.ConditionTrue),
			))),
			HaveField("CertificatesExpirationTime", Not(BeNil())),
		))
		before, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("letting the held write through")
		var written kubernetesimalv1alpha1.Etcd
		releaseHold(hold, &written)
		Expect(written.Status.NameConflict()).To(harness.Naming("Service", e.Name))
		Expect(etcdProberPart(&written.Status)).To(Equal(etcdProberPart(before)))
	})

	It("[ETCD-111] are two field managers that own fields of their own, for an Etcd object and an EtcdNode object",
		func() {
			e, node, address, members := notReadyCluster(ctx, namespace)
			members.Set(func(m *harness.FakeMembers) {
				m.ClusterHealthy = true
				m.HealthyMember = address
				m.List = harness.Listing(node.Name)
				m.ClusterVersion = "3.5.0"
			})
			disownService(ctx, namespace, e.Name)
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
				WithTransform((*kubernetesimalv1alpha1.EtcdStatus).IsReady, BeTrue()),
				WithTransform((*kubernetesimalv1alpha1.EtcdStatus).NameConflict, Not(BeEmpty())),
				HaveField("Version", "3.5.1"),
				HaveField("CertificatesExpirationTime", Not(BeNil())),
				HaveField("Conditions", ContainElement(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate))),
				HaveField("Conditions", ContainElement(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit))),
			))
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))

			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			expectStatusOwners(&current, map[string][]string{
				"kubernetesimal-etcd-reconciler": {
					"f:status/f:phase", "f:status/f:replicas", "f:status/f:readyReplicas", "f:status/f:serviceRef",
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeNameConflict),
				},
				"kubernetesimal-etcd-prober": {
					"f:status/f:initialization/f:becameReady", "f:status/f:version",
					"f:status/f:certificatesExpirationTime",
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeReady),
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate),
					conditionPath(kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit),
				},
			})

			var currentNode kubernetesimalv1alpha1.EtcdNode
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &currentNode)).To(Succeed())
			expectStatusOwners(&currentNode, map[string][]string{
				"kubernetesimal-etcdnode-reconciler": {
					"f:status/f:phase", "f:status/f:peerServiceRef",
					conditionPath(kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned),
				},
				"kubernetesimal-etcdnode-prober": {
					"f:status/f:initialization/f:becameReady",
					conditionPath(kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
				},
			})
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
				harness.Naming("Service", node.Status.PeerServiceRef.Name)))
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
		Expect(written.Status.NameConflict()).To(harness.Naming("Service", node.Status.PeerServiceRef.Name))
		Expect(nodeProberPart(&written.Status)).To(Equal(nodeProberPart(before)))
	})
})
