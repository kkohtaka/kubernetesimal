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

package removal

import (
	"context"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the part of ETCD-061 of docs/specs/etcd/spec.md that depends on the leader of the cluster: the
// cluster never has fewer than spec.replicas ready members because of the replacement. etcd has no leader for a
// moment when its leader leaves the member list, and then no member answers a health check as ready. So the operator
// asks a member that it is about to remove, when it is the leader, to hand the leadership to another member first.
// The tests of ETCD-061, ETCD-063, and ETCD-065 in etcd_one_at_a_time_test.go check this as well, since the model of
// the cluster counts the removal of the leader as a moment without a ready member. The tests here also check that the
// leader does not hold up what the specification lets go on without it: removing a member that does not answer
// (ETCD-053) and deleting a cluster (ETCD-071). The test of ETCD-064 checks that the first member is removed without
// being asked about the leadership when no other member has joined.

// callsOf returns the requests of one kind that the operator made to etcd, to any target.
func callsOf(method string) []harness.EtcdCall {
	harness.EtcdCluster.Mu.Lock()
	defer harness.EtcdCluster.Mu.Unlock()
	var calls []harness.EtcdCall
	for _, call := range harness.EtcdCluster.Calls {
		if call.Method == method {
			calls = append(calls, call)
		}
	}
	return calls
}

// deletingNodes returns the names of the EtcdNodes of a namespace that are being deleted.
func deletingNodes(ctx context.Context, namespace string) ([]string, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var names []string
	for i := range nodes.Items {
		if !nodes.Items[i].DeletionTimestamp.IsZero() {
			names = append(names, nodes.Items[i].Name)
		}
	}
	return names, nil
}

var _ = Describe("The leader of an etcd cluster whose members change", func() {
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

	It("[ETCD-061] has the only member, which is the leader, hand the leadership to its replacement before it is "+
		"removed", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		old := m.Members()[0]
		Expect(m.LeaderNow()).To(Equal(old))

		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 1
			m.MaxMembers = 2
		})
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))

		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.6"))

		Expect(m.RecordedViolations()).To(BeEmpty())
		Expect(m.HandedOver()).To(ContainElement(old))
		Expect(m.LeftMembers()).To(ContainElement(old))
	})

	It("[ETCD-061] keeps a member that is the leader while it does not hand over the leadership, and removes it once "+
		"it does", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		leader := m.LeaderNow()

		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 1
			m.MaxMembers = 2
			m.RefuseLeaderMove = true
		})
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))

		// The replacement goes on until the operator is about to remove the leader.
		m.Drive(harness.AnyMember, func() error {
			deleting, err := deletingNodes(ctx, namespace)
			if err != nil {
				return err
			}
			for _, name := range deleting {
				if name == leader {
					return nil
				}
			}
			return fmt.Errorf("the EtcdNodes %v are being deleted, and %s is not among them", deleting, leader)
		})
		Consistently(func() error {
			if current := m.LeaderNow(); current != leader {
				return fmt.Errorf("the leader is %s, not %s", current, leader)
			}
			if err := m.MemberOf(leader); err != nil {
				return err
			}
			return nil
		}, 10*time.Second, harness.Interval).Should(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())

		m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = false })

		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.6"))
		Expect(m.RecordedViolations()).To(BeEmpty())
		Expect(m.HandedOver()).To(ContainElement(leader))
	})

	It("[ETCD-053] removes a member that does not answer without waiting for it to hand over the leadership", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))
		leader := m.LeaderNow()
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that.
		m.Set(func(m *harness.MemberModel) {
			m.RefuseLeaderMove = true
			m.Left = nil
			m.Removals = 0
		})
		harness.Machines.Answer(func(call harness.CommandCall) error {
			if m.NameAt(call.Address) == leader {
				return harness.Unreachable(call)
			}
			return m.Run(call)
		})
		// The leader stops answering. The cluster elects another leader, as etcd does.
		harness.MakeNotReady(ctx, m, leader)
		Expect(m.LeaderNow()).NotTo(Equal(leader))

		node, err := harness.GetNodeOf(ctx, namespace, leader)
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(m.Members, harness.Timeout, harness.Interval).ShouldNot(ContainElement(leader))
		Expect(m.LeftMembers()).To(Equal([]string{leader}))
		Expect(m.RemovedThroughTheCluster()).To(Equal(1))
	})

	It("[ETCD-071] deletes a cluster whose leader does not hand over the leadership", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = true })
		before := len(callsOf(harness.EtcdMethodMoveLeader))

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		Expect(harness.GoneAfterTheMachines(ctx, e, harness.Timeout)).To(Succeed())
		Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())
		Expect(callsOf(harness.EtcdMethodMoveLeader)).To(HaveLen(before))
	})
})
