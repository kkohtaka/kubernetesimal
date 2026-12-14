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

package rollout

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 8 of its plan is about: members are added
// and removed one at a time (ETCD-025, ETCD-050, ETCD-051), a replacement adds before it removes (ETCD-061), and the
// cluster ends up built from the latest specification (ETCD-063, ETCD-064). They also claim that the first member is
// replaced in that order (ETCD-065), and that no member is removed while no other member is ready (ETCD-066).

// ofVersion lets the members of one etcd version become ready.
func ofVersion(ctx context.Context, namespace, version string) func(string) bool {
	return func(name string) bool {
		v, err := harness.MemberVersion(ctx, namespace, name)
		return err == nil && v == version
	}
}

// nodesKept returns an error once one of the EtcdNodes of the given names is gone or being deleted, or the member of
// one of them has left the member list.
func nodesKept(ctx context.Context, m *harness.MemberModel, names ...string) func() error {
	return func() error {
		for _, name := range names {
			var node kubernetesimalv1alpha1.EtcdNode
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &node); err != nil {
				return err
			}
			if !node.DeletionTimestamp.IsZero() {
				return fmt.Errorf("%s is being deleted", name)
			}
		}
		listed := m.Members()
		for _, name := range names {
			found := false
			for _, member := range listed {
				found = found || member == name
			}
			if !found {
				return fmt.Errorf("%s has left the member list %v", name, listed)
			}
		}
		return nil
	}
}

var _ = Describe("An etcd cluster that changes one member at a time", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[ETCD-025] adds the members of a new cluster one at a time, each after the previous one is ready", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) { m.JoinOnlyWhenReady = true })

		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-050] adds members one at a time when the replicas are increased, and keeps the members that exist",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			// The first member is replaced right after the cluster becomes ready for the first time (ETCD-065). The
			// cluster has settled at one member only once that replacement is over, so the replicas are increased
			// after it, and the members added from then on are the ones of the increase.
			Eventually(m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
			first := m.Members()[0]
			m.Drive(harness.AnyMember, harness.HasLeft(m, first, harness.SettledAt(ctx, m, e, 1, "3.5.1")))
			existing := m.Members()
			leftBefore := m.LeftMembers()

			m.Set(func(m *harness.MemberModel) { m.JoinOnlyWhenReady = true })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(m.Members()).To(ContainElements(existing))
			Expect(m.LeftMembers()).To(Equal(leftBefore))
		})

	It("[ETCD-051] removes members one at a time when the replicas are decreased, each after the previous one left",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			// The replacement of the first member (ETCD-065) is over before the replicas are decreased, so that the
			// members removed from then on are the ones of the decrease.
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))

			// Leaving takes a while, so that the operator has the chance to remove a second member while the first
			// one is still in the member list.
			m.Set(func(m *harness.MemberModel) {
				m.LeaveTakes = 3 * time.Second
				m.LeaveOneAtATime = true
			})
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

			Expect(m.RecordedViolations()).To(BeEmpty())
		})

	It("[ETCD-061] adds a member and waits until it is ready before it removes an old one, while it replaces them",
		func() {
			// With four members, the operator used to let one member be unavailable during a replacement.
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(4))
			// The replacement of the first member (ETCD-065) is over before the version changes, so that the old
			// members are the ones that the change replaces.
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 4, "3.5.1"))
			old := m.Members()
			leader := m.LeaderNow()
			Expect(old).To(ContainElement(leader))

			m.Set(func(m *harness.MemberModel) {
				m.MinReady = 4
				m.MaxMembers = 5
			})
			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 4, "3.5.6"))

			Expect(m.RecordedViolations()).To(BeEmpty())
			for _, name := range old {
				Expect(m.Members()).NotTo(ContainElement(name))
			}
			// The leader was an old member, and handed the leadership to another member before it was removed.
			Expect(m.HandedOver()).To(ContainElement(leader))
		})

	It("[ETCD-063] ends up with members of the latest specification when it changes during a replacement", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		// The replacement of the first member (ETCD-065) is over before the version changes. Otherwise the first
		// member is one of the old members, and its replacement could pass for the one that the change starts.
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		old := m.Members()

		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))

		// The replacement is in progress once a member of the new version is ready and an old one has left.
		m.Drive(ofVersion(ctx, namespace, "3.5.6"), func() error {
			for _, name := range m.LeftMembers() {
				for _, o := range old {
					if name == o {
						return nil
					}
				}
			}
			return errors.New("no old member has left yet")
		})
		Expect(m.Members()).To(ContainElement(BeElementOf(old)))

		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.7"))

		m.Drive(ofVersion(ctx, namespace, "3.5.7"), harness.SettledAt(ctx, m, e, 3, "3.5.7"))

		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-065] replaces the first member by adding the new member and waiting until it is ready before it "+
		"removes the first one", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		// When the first member leaves, the replacement is in the member list and ready, and it is the only other
		// member. Health checks through the cluster Service are not checked.
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 1
			m.MaxMembers = 2
		})
		Eventually(m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
		first := m.Members()[0]

		m.Drive(harness.AnyMember, harness.HasLeft(m, first, harness.SettledAt(ctx, m, e, 1, "3.5.1")))

		Expect(m.RecordedViolations()).To(BeEmpty())
		Expect(m.LeftMembers()).To(Equal([]string{first}))
	})

	It("[ETCD-066] keeps the first member while it is not ready and its replacement is not ready yet", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		// No member leaves without leaving a ready member behind.
		m.Set(func(m *harness.MemberModel) { m.MinReady = 1 })
		Eventually(m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
		first := m.Members()[0]

		// The first member becomes ready, the cluster with it, and the operator adds the replacement of the first
		// member, which does not become ready yet.
		m.Drive(func(name string) bool { return name == first }, func() error {
			if members := m.Members(); len(members) != 2 {
				return fmt.Errorf("the member list is %v", members)
			}
			return nil
		})

		// The first member stops being ready for a while. The replacement is not ready either, so removing the first
		// member would leave the cluster without a ready member.
		harness.MakeNotReady(ctx, m, first)
		Consistently(nodesKept(ctx, m, first), 15*time.Second, harness.Interval).Should(Succeed())

		// The first member becomes ready again, and the replacement goes on.
		m.Set(func(m *harness.MemberModel) { m.Ready[first] = true })
		m.Drive(harness.AnyMember, harness.HasLeft(m, first, harness.SettledAt(ctx, m, e, 1, "3.5.1")))

		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-066] keeps the members while none of them is ready when the replicas are decreased", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		// The cluster can look settled at two members while the first member is still one of them, just before the
		// operator adds the next member and removes the first one (ETCD-065). Made not ready then, the two members
		// would keep that replacement from ever ending, so the spec starts only once the first member is gone.
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))
		members := m.Members()

		m.Set(func(m *harness.MemberModel) { m.MinReady = 1 })
		for _, name := range members {
			harness.MakeNotReady(ctx, m, name)
		}
		// The operator decides from its cache, which may not hold the new status of both EtcdNodes yet. While it
		// sees one member as ready, it may remove the other one, as ETCD-066 allows. The ready replicas of the Etcd
		// object come from that cache, so they drop to zero only once the operator sees both members as not ready.
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(HaveField("ReadyReplicas", BeZero()))
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		Consistently(nodesKept(ctx, m, members...), 15*time.Second, harness.Interval).Should(Succeed())

		// One member becomes ready again. The other one is not ready, and is removed now that a ready member
		// remains.
		kept := members[0]
		m.Set(func(m *harness.MemberModel) { m.Ready[kept] = true })
		m.Drive(func(name string) bool { return name == kept }, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

		Expect(m.RecordedViolations()).To(BeEmpty())
		Expect(m.Members()).To(Equal([]string{kept}))
	})

	It("[ETCD-064] builds the cluster from the latest specification when it changes before the first readiness",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))

			// The first member joins and never becomes ready.
			Eventually(m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
			first := m.Members()[0]
			Expect(harness.MemberVersion(ctx, namespace, first)).To(Equal("3.5.1"))
			Consistently(harness.EtcdStatus(ctx, e), 3*time.Second, harness.Interval).
				Should(HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating))

			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))

			m.Drive(ofVersion(ctx, namespace, "3.5.6"), harness.SettledAt(ctx, m, e, 3, "3.5.6"))

			Expect(m.Members()).NotTo(ContainElement(first))
			Expect(m.RecordedViolations()).To(BeEmpty())
			// No other member had joined, so the first member was not asked about the leadership.
			Expect(harness.EtcdCluster.CallsTo(harness.EtcdMethodLeader, harness.MemberURL(first))).To(BeEmpty())
			Expect(harness.EtcdCluster.CallsTo(harness.EtcdMethodMoveLeader, harness.MemberURL(first))).To(BeEmpty())
		})
})
