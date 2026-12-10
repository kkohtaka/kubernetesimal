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

package controllers

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo"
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
func callsOf(method string) []etcdCall {
	etcdCluster.mu.Lock()
	defer etcdCluster.mu.Unlock()
	var calls []etcdCall
	for _, call := range etcdCluster.calls {
		if call.Method == method {
			calls = append(calls, call)
		}
	}
	return calls
}

// deletingNodes returns the names of the EtcdNodes of a namespace that are being deleted.
func deletingNodes(ctx context.Context, namespace string) ([]string, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := k8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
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
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	It("[ETCD-061] has the only member, which is the leader, hand the leadership to its replacement before it is "+
		"removed", func() {
		e, m := newEtcdWithModel(ctx, namespace)
		m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.1"))
		old := m.members()[0]
		Expect(m.leaderNow()).To(Equal(old))

		m.set(func(m *memberModel) {
			m.minReady = 1
			m.maxMembers = 2
		})
		changeEtcd(ctx, e, withVersion("3.5.6"))

		m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.6"))

		Expect(m.recordedViolations()).To(BeEmpty())
		Expect(m.handedOver()).To(ContainElement(old))
		Expect(m.leftMembers()).To(ContainElement(old))
	})

	It("[ETCD-061] keeps a member that is the leader while it does not hand over the leadership, and removes it once "+
		"it does", func() {
		e, m := newEtcdWithModel(ctx, namespace)
		m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.1"))
		leader := m.leaderNow()

		m.set(func(m *memberModel) {
			m.minReady = 1
			m.maxMembers = 2
			m.refuseLeaderMove = true
		})
		changeEtcd(ctx, e, withVersion("3.5.6"))

		// The replacement goes on until the operator is about to remove the leader.
		m.drive(anyMember, func() error {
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
			if current := m.leaderNow(); current != leader {
				return fmt.Errorf("the leader is %s, not %s", current, leader)
			}
			if err := m.memberOf(leader); err != nil {
				return err
			}
			return nil
		}, 10*time.Second, interval).Should(Succeed())
		Expect(m.recordedViolations()).To(BeEmpty())

		m.set(func(m *memberModel) { m.refuseLeaderMove = false })

		m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.6"))
		Expect(m.recordedViolations()).To(BeEmpty())
		Expect(m.handedOver()).To(ContainElement(leader))
	})

	It("[ETCD-053] removes a member that does not answer without waiting for it to hand over the leadership", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(2))
		m.drive(anyMember, settledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))
		leader := m.leaderNow()
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that.
		m.set(func(m *memberModel) {
			m.refuseLeaderMove = true
			m.left = nil
			m.removals = 0
		})
		machines.Answer(func(call commandCall) error {
			if m.nameAt(call.Address) == leader {
				return unreachable(call)
			}
			return m.run(call)
		})
		// The leader stops answering. The cluster elects another leader, as etcd does.
		makeNotReady(ctx, m, leader)
		Expect(m.leaderNow()).NotTo(Equal(leader))

		node, err := getNodeOf(ctx, namespace, leader)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(m.members, timeout, interval).ShouldNot(ContainElement(leader))
		Expect(m.leftMembers()).To(Equal([]string{leader}))
		Expect(m.removedThroughTheCluster()).To(Equal(1))
	})

	It("[ETCD-071] deletes a cluster whose leader does not hand over the leadership", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(2))
		m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
		m.set(func(m *memberModel) { m.refuseLeaderMove = true })
		before := len(callsOf(etcdMethodMoveLeader))

		Expect(k8sClient.Delete(ctx, e)).To(Succeed())

		Expect(goneAfterTheMachines(ctx, e, timeout)).To(Succeed())
		Expect(virtualMachines(ctx, namespace)).To(BeEmpty())
		Expect(callsOf(etcdMethodMoveLeader)).To(HaveLen(before))
	})
})
