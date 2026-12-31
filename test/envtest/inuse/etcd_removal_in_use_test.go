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

package inuse

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on removing a member while the cluster is in use
// (ETCD-241 to ETCD-250, issue #838): the operator moves the leadership once in a change, to the oldest ready member
// of the present specification, or waits for one; it stops etcd in the member before it takes the member out of the
// member list, when the members that are left are a quorum; it gives up the stop after 90 seconds; and a restart of
// the operator in the middle of a removal neither repeats nor skips a step. The model of the cluster records the
// moves, the stops, the removals, and the deletions of virtual machines in order, and records a stop of the leader as
// a violation.

// byCreation returns the names of the EtcdNode objects of members, sorted by their creation, oldest first, and by name.
func byCreation(ctx context.Context, namespace string, names []string) []string {
	type created struct {
		name string
		at   time.Time
	}
	var nodes []created
	for _, name := range names {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		nodes = append(nodes, created{name: name, at: node.CreationTimestamp.Time})
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if !nodes[i].at.Equal(nodes[j].at) {
			return nodes[i].at.Before(nodes[j].at)
		}
		return nodes[i].name < nodes[j].name
	})
	var sorted []string
	for _, node := range nodes {
		sorted = append(sorted, node.name)
	}
	return sorted
}

// deletionOf waits until the EtcdNode of a member is being deleted, and returns its deletion timestamp, at which its
// removal began.
func deletionOf(ctx context.Context, namespace, name string) time.Time {
	var at time.Time
	EventuallyWithOffset(1, func() error {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return err
		}
		if node.DeletionTimestamp.IsZero() {
			return fmt.Errorf("the EtcdNode %s is not being deleted", name)
		}
		at = node.DeletionTimestamp.Time
		return nil
	}, harness.BuildWithin, harness.Interval).Should(Succeed())
	return at
}

// deleteNodeOf deletes the EtcdNode of a member, which begins its removal, and returns its deletion timestamp.
func deleteNodeOf(ctx context.Context, namespace, name string) time.Time {
	node, err := harness.GetNodeOf(ctx, namespace, name)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, node)).To(Succeed())
	return deletionOf(ctx, namespace, name)
}

// goneWithItsMachine returns an error until the member of a name has left the member list, and its EtcdNode and its
// virtual machine are gone.
func goneWithItsMachine(ctx context.Context, m *harness.MemberModel, name string) func() error {
	return func() error {
		if m.MemberOf(name) == nil {
			return fmt.Errorf("%s is still in the member list", name)
		}
		if _, err := harness.GetNodeOf(ctx, m.Namespace, name); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the EtcdNode %s is still there: %w", name, err)
		}
		vmis, err := harness.VirtualMachines(ctx, m.Namespace)
		if err != nil {
			return err
		}
		for i := range vmis {
			for _, owner := range vmis[i].OwnerReferences {
				if owner.Kind == "EtcdNode" && owner.Name == name {
					return fmt.Errorf("the virtual machine of %s is still there", name)
				}
			}
		}
		return nil
	}
}

// expectStoppedThenRemoved checks the order of ETCD-244 and ETCD-052 for a member: the script stopped its etcd, the
// cluster removed it less than ten seconds after that, and its virtual machine was deleted after that.
func expectStoppedThenRemoved(m *harness.MemberModel, name string) {
	stop, ok := m.EventOf(harness.EventStop, name)
	ExpectWithOffset(1, ok).To(BeTrue(), "the etcd of %s was not stopped", name)
	remove, ok := m.EventOf(harness.EventRemove, name)
	ExpectWithOffset(1, ok).To(BeTrue(), "%s was not removed through the cluster", name)
	deleted, ok := m.EventOf(harness.EventMachineDeleted, name)
	ExpectWithOffset(1, ok).To(BeTrue(), "the virtual machine of %s was not deleted", name)
	ExpectWithOffset(1, remove.At).To(BeTemporally(">=", stop.At), "%s was removed before its etcd was stopped", name)
	ExpectWithOffset(1, remove.At.Sub(stop.At)).To(BeNumerically("<", 10*time.Second),
		"%s was removed %s after its etcd was stopped", name, remove.At.Sub(stop.At))
	ExpectWithOffset(1, deleted.At).To(BeTemporally(">=", remove.At),
		"the virtual machine of %s was deleted before %s was removed", name, name)
}

// expectNoStop checks that the operator ran the script that stops etcd on the machine of no member.
func expectNoStop(m *harness.MemberModel) {
	for _, name := range m.CalledMembers() {
		ExpectWithOffset(1, m.StopsOf(name)).To(BeEmpty(), "the etcd of %s was stopped", name)
	}
}

// movesSince returns the moves of the leadership that etcd carried out after the first before of them.
func movesSince(m *harness.MemberModel, before int) []harness.Event {
	return m.EventsOf(harness.EventMove)[before:]
}

// moveRequests returns how many times the operator asked etcd to move the leadership so far.
func moveRequests() int {
	return len(moveCalls())
}

// moveCalls returns the requests to move the leadership that the operator made so far, in order.
func moveCalls() []harness.EtcdCall {
	harness.EtcdCluster.Mu.Lock()
	defer harness.EtcdCluster.Mu.Unlock()
	var calls []harness.EtcdCall
	for _, call := range harness.EtcdCluster.Calls {
		if call.Method == harness.EtcdMethodMoveLeader {
			calls = append(calls, call)
		}
	}
	return calls
}

// settled builds an Etcd object of a number of members and waits until they are all ready.
func settled(ctx context.Context, namespace string, replicas int32) (*kubernetesimalv1alpha1.Etcd, *harness.MemberModel) {
	e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(replicas))
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, int(replicas), "3.5.1"))
	return e, m
}

// endpointOf returns whether the EndpointSlice of the cluster Service lists the address of a member, and whether as
// ready.
func endpointOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, name string) (listed, ready bool, err error) {
	var slice discoveryv1.EndpointSlice
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &slice); err != nil {
		return false, false, err
	}
	for _, endpoint := range slice.Endpoints {
		if endpoint.Hostname != nil && *endpoint.Hostname == name {
			return true, endpoint.Conditions.Ready != nil && *endpoint.Conditions.Ready, nil
		}
	}
	return false, false, nil
}

// nodeUIDs returns the UIDs of the EtcdNode objects and of the virtual machines of a namespace, by kind and name.
func nodeUIDs(ctx context.Context, namespace string) (map[string]types.UID, error) {
	uids := map[string]types.UID{}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range nodes.Items {
		uids["EtcdNode/"+nodes.Items[i].Name] = nodes.Items[i].UID
	}
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range vmis.Items {
		uids["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
	}
	return uids, nil
}

// readyNodes returns how many EtcdNode objects of a namespace have the condition Ready True.
func readyNodes(ctx context.Context, namespace string) (int, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return 0, err
	}
	ready := 0
	for i := range nodes.Items {
		if nodes.Items[i].Status.IsReady() {
			ready++
		}
	}
	return ready, nil
}

var _ = Describe("Removing a member of an etcd cluster that is in use", func() {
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

	It("[ETCD-241] [ETCD-243] [ETCD-244] moves the leadership once in a replacement of three, to the oldest new "+
		"member, and stops each old member before it removes it", func() {
		e, m := settled(ctx, namespace, 3)
		old := byCreation(ctx, namespace, m.Members())
		leader := m.LeaderNow()
		// The leader is the oldest member, which the replacement removes last.
		Expect(leader).To(Equal(old[0]))
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
			m.LeaveBeforeMachineGoes = true
		})
		requests := moveRequests()

		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.6"))

		Expect(m.RecordedViolations()).To(BeEmpty())
		created := byCreation(ctx, namespace, m.Members())
		moves := movesSince(m, 0)
		Expect(moves).To(HaveLen(1))
		Expect(moves[0].Name).To(Equal(leader))
		Expect(moves[0].To).To(Equal(created[0]))
		Expect(moveRequests() - requests).To(Equal(1))
		for _, name := range old {
			expectStoppedThenRemoved(m, name)
		}
		stop, _ := m.EventOf(harness.EventStop, leader)
		Expect(moves[0].At).To(BeTemporally("<=", stop.At))
		for _, name := range created {
			Expect(m.StopsOf(name)).To(BeEmpty())
		}
	})

	It("[ETCD-244] stops a follower only once the EndpointSlice no longer lists it as ready, or 30 seconds after "+
		"its removal began", func() {
		e, m := settled(ctx, namespace, 3)
		m.Set(func(m *harness.MemberModel) { m.LeaveBeforeMachineGoes = true })
		follower := byCreation(ctx, namespace, m.Members())[2]
		Expect(m.LeaderNow()).NotTo(Equal(follower))
		// The EndpointSlice keeps listing the follower as ready, as one whose update has not come through.
		harness.Writes.Fail(namespace, "EndpointSlice")

		began := deleteNodeOf(ctx, namespace, follower)

		listed, ready, err := endpointOf(ctx, e, follower)
		Expect(err).NotTo(HaveOccurred())
		Expect(listed).To(BeTrue())
		Expect(ready).To(BeTrue())
		Consistently(func() []harness.CommandCall { return m.StopsOf(follower) },
			time.Until(began.Add(28*time.Second)), harness.Interval).Should(BeEmpty())
		Expect(m.MemberOf(follower)).To(Succeed())
		Expect(m.EventsOf(harness.EventRemove)).To(BeEmpty())

		Eventually(func() []harness.CommandCall { return m.StopsOf(follower) },
			harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
		Expect(m.StopsOf(follower)[0].At).To(BeTemporally(">=", began.Add(30*time.Second)))
		Eventually(goneWithItsMachine(ctx, m, follower), harness.Timeout, harness.Interval).Should(Succeed())
		expectStoppedThenRemoved(m, follower)
		Expect(movesSince(m, 0)).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-241] keeps a leader that does not move the leadership, asks again within ten seconds, and stops and "+
		"removes it once another member leads", func() {
		_, m := settled(ctx, namespace, 3)
		leader := m.LeaderNow()
		m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = true })
		requests := moveRequests()

		began := deleteNodeOf(ctx, namespace, leader)

		Consistently(func() error {
			if err := m.MemberOf(leader); err != nil {
				return err
			}
			if stops := m.StopsOf(leader); len(stops) > 0 {
				return fmt.Errorf("the etcd of %s was stopped", leader)
			}
			return nil
		}, 30*time.Second, harness.Interval).Should(Succeed())
		calls := moveCalls()[requests:]
		Expect(len(calls)).To(BeNumerically(">=", 3))
		Expect(calls[0].At.Sub(began)).To(BeNumerically("<", 11*time.Second))
		for i := 1; i < len(calls); i++ {
			Expect(calls[i].At.Sub(calls[i-1].At)).To(BeNumerically("<=", 10*time.Second))
		}

		m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = false })
		Eventually(goneWithItsMachine(ctx, m, leader), harness.Timeout, harness.Interval).Should(Succeed())
		moves := movesSince(m, 0)
		Expect(moves).To(HaveLen(1))
		Expect(moves[0].Name).To(Equal(leader))
		expectStoppedThenRemoved(m, leader)
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-241] [ETCD-245] removes the first member of a cluster that has not become ready without a move and "+
		"without a stop", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(1))
		Eventually(m.Members, harness.BuildWithin, harness.Interval).Should(HaveLen(1))
		first := m.Members()[0]
		requests := moveRequests()

		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
		m.Drive(func(name string) bool { return name != first }, harness.SettledAt(ctx, m, e, 1, "3.5.6"))

		Expect(m.Members()).NotTo(ContainElement(first))
		Expect(moveRequests() - requests).To(BeZero())
		expectNoStop(m)
	})

	It("[ETCD-242] removes the newest member first, one at a time, when spec.replicas is decreased", func() {
		e, m := settled(ctx, namespace, 3)
		members := byCreation(ctx, namespace, m.Members())
		m.Set(func(m *harness.MemberModel) { m.LeaveOneAtATime = true })

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

		var removed []string
		for _, event := range m.EventsOf(harness.EventRemove) {
			removed = append(removed, event.Name)
		}
		Expect(removed).To(Equal([]string{members[2], members[1]}))
		Expect(m.Members()).To(Equal([]string{members[0]}))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-243] [ETCD-242] does not move the leadership in a decrease from five to three whose leader is the "+
		"oldest member", func() {
		e, m := settled(ctx, namespace, 5)
		members := byCreation(ctx, namespace, m.Members())
		Expect(m.LeaderNow()).To(Equal(members[0]))
		requests := moveRequests()

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		Expect(m.Members()).To(ConsistOf(members[0], members[1], members[2]))
		Expect(movesSince(m, 0)).To(BeEmpty())
		Expect(moveRequests() - requests).To(BeZero())
		expectStoppedThenRemoved(m, members[4])
		expectStoppedThenRemoved(m, members[3])
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-243] [ETCD-241] moves the leadership once, to the oldest member, in a decrease from five to three "+
		"whose leader is the newest member", func() {
		e, m := settled(ctx, namespace, 5)
		members := byCreation(ctx, namespace, m.Members())
		Expect(m.MakeLeader(members[4])).To(Succeed())

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		moves := movesSince(m, 0)
		Expect(moves).To(HaveLen(1))
		Expect(moves[0].Name).To(Equal(members[4]))
		Expect(moves[0].To).To(Equal(members[0]))
		expectStoppedThenRemoved(m, members[4])
		expectStoppedThenRemoved(m, members[3])
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-243] [ETCD-241] moves the leadership twice in a change that begins while a replacement is in "+
		"progress, first to a started member and then to a member of the latest specification", func() {
		e, m := settled(ctx, namespace, 3)
		old := byCreation(ctx, namespace, m.Members())
		// The first new member becomes ready while the operator cannot delete an EtcdNode, so the specification
		// changes again while the cluster has four ready members, none of them of the latest specification.
		harness.Writes.Answer(namespace, "EtcdNode", func(w harness.Write) error {
			if w.Operation == harness.WriteDelete {
				return apierrors.NewServiceUnavailable("the test holds the deletion of EtcdNodes back")
			}
			return nil
		})
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.2"))
		m.Drive(harness.AnyMember, func() error {
			if members := m.Members(); len(members) != 4 {
				return fmt.Errorf("the member list is %v", members)
			}
			if ready, err := readyNodes(ctx, namespace); err != nil || ready != 4 {
				return fmt.Errorf("%d EtcdNodes are ready: %w", ready, err)
			}
			return nil
		})
		// The newest old member leads; the oldest set is scaled down first, and its newest member goes first.
		Expect(m.MakeLeader(old[2])).To(Succeed())
		before := len(m.EventsOf(harness.EventMove))

		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
		harness.Writes.Answer(namespace, "EtcdNode", nil)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.6"))

		latest := m.Members()
		moves := movesSince(m, before)
		Expect(moves).To(HaveLen(2))
		Expect(moves[0].Name).To(Equal(old[2]))
		Expect(latest).NotTo(ContainElement(moves[0].To))
		Expect(moves[1].Name).To(Equal(moves[0].To))
		Expect(latest).To(ContainElement(moves[1].To))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	Context("while the only new member of a replacement is not ready and the old leader is being removed", func() {
		var (
			e         *kubernetesimalv1alpha1.Etcd
			m         *harness.MemberModel
			leader    string
			newMember string
			requests  int
		)

		// The newest old member leads, so the replacement removes it first, while one new member exists. It refuses
		// to move the leadership until the test has made the new member not ready.
		BeforeEach(func() {
			e, m = settled(ctx, namespace, 3)
			old := byCreation(ctx, namespace, m.Members())
			leader = old[2]
			Expect(m.MakeLeader(leader)).To(Succeed())
			m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = true })

			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
			m.Drive(harness.AnyMember, func() error {
				node, err := harness.GetNodeOf(ctx, namespace, leader)
				if err != nil {
					return err
				}
				if node.DeletionTimestamp.IsZero() {
					return fmt.Errorf("the EtcdNode %s is not being deleted", leader)
				}
				return nil
			})
			for _, name := range m.Members() {
				if name != leader && name != old[0] && name != old[1] {
					newMember = name
				}
			}
			Expect(newMember).NotTo(BeEmpty())
			harness.MakeNotReady(ctx, m, newMember)
			m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = false })
			requests = moveRequests()
		})

		// expectWaiting checks ETCD-250 for a while: nothing happens to the leader, and nothing else changes.
		expectWaiting := func(d time.Duration) {
			uids, err := nodeUIDs(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			vmis := 0
			for key := range uids {
				if strings.HasPrefix(key, "VirtualMachineInstance/") {
					vmis++
				}
			}
			Expect(vmis).To(Equal(4))
			// The status of the Etcd object counts the new member as not ready once the operator has written it
			// again (ETCD-040), which takes a moment after the member stopped being ready.
			Eventually(func() error {
				status, err := harness.EtcdStatus(ctx, e)()
				if err != nil {
					return err
				}
				readyCount, err := readyNodes(ctx, namespace)
				if err != nil {
					return err
				}
				if int(status.ReadyReplicas) != readyCount {
					return fmt.Errorf("the status counts %d ready members of %d", status.ReadyReplicas, readyCount)
				}
				return nil
			}, harness.Timeout, harness.Interval).Should(Succeed())
			Consistently(func() error {
				if n := moveRequests() - requests; n > 0 {
					return fmt.Errorf("the operator asked for %d moves of the leadership", n)
				}
				if len(m.EventsOf(harness.EventMove)) > 0 {
					return errors.New("the leadership moved")
				}
				if m.LeaderNow() != leader {
					return fmt.Errorf("%s leads, not %s", m.LeaderNow(), leader)
				}
				if len(m.EventsOf(harness.EventRemove)) > 0 {
					return errors.New("a member was removed")
				}
				for _, name := range m.CalledMembers() {
					if stops := m.StopsOf(name); len(stops) > 0 {
						return fmt.Errorf("the etcd of %s was stopped", name)
					}
				}
				if now, err := nodeUIDs(ctx, namespace); err != nil || !equalUIDs(now, uids) {
					return fmt.Errorf("the EtcdNodes and virtual machines are %v, not %v: %w", now, uids, err)
				}
				listed, ready, err := endpointOf(ctx, e, leader)
				if err != nil || !listed || ready {
					return fmt.Errorf("the EndpointSlice lists %s: %t, as ready: %t, %w", leader, listed, ready, err)
				}
				status, err := harness.EtcdStatus(ctx, e)()
				if err != nil {
					return err
				}
				readyCount, err := readyNodes(ctx, namespace)
				if err != nil {
					return err
				}
				node, err := harness.GetNodeOf(ctx, namespace, newMember)
				if err != nil {
					return err
				}
				if node.Status.IsReady() || int(status.ReadyReplicas) != readyCount {
					return fmt.Errorf("the new member is ready: %t, and the status counts %d ready members of %d",
						node.Status.IsReady(), status.ReadyReplicas, readyCount)
				}
				return nil
			}, d, time.Second).Should(Succeed())
		}

		It("[ETCD-250] [ETCD-241] [ETCD-243] waits, and moves the leadership to the new member, stops the leader, "+
			"and removes it once the new member is ready", func() {
			expectWaiting(2 * time.Minute)

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.6"))

			moves := movesSince(m, 0)
			Expect(moves).To(HaveLen(1))
			Expect(moves[0].Name).To(Equal(leader))
			Expect(moves[0].To).To(Equal(newMember))
			expectStoppedThenRemoved(m, leader)
			Expect(m.RecordedViolations()).To(BeEmpty())
		})

		It("[ETCD-250] [ETCD-241] stops waiting when the specification changes again, and moves the leadership to "+
			"another started member", func() {
			expectWaiting(30 * time.Second)

			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.2"))
			Eventually(goneWithItsMachine(ctx, m, leader), harness.Timeout, harness.Interval).Should(Succeed())

			moves := movesSince(m, 0)
			Expect(moves).NotTo(BeEmpty())
			Expect(moves[0].Name).To(Equal(leader))
			Expect(moves[0].To).NotTo(Equal(leader))
			expectStoppedThenRemoved(m, leader)
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.2"))
			Expect(m.RecordedViolations()).To(BeEmpty())
		})

		It("[ETCD-250] stops waiting when the Etcd object is deleted, and deletes everything without a move", func() {
			expectWaiting(30 * time.Second)

			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())

			Expect(moveRequests() - requests).To(BeZero())
			Expect(movesSince(m, 0)).To(BeEmpty())
			expectNoStop(m)
		})
	})

	Context("when the etcd of the member is not stopped", func() {
		It("[ETCD-245] removes a member whose entry has no name, as its etcd has not started", func() {
			e, m := settled(ctx, namespace, 3)
			m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(4))
			Eventually(m.Added, harness.BuildWithin, harness.Interval).Should(HaveLen(3))
			learner := m.Added()[2]
			Eventually(m.Members, harness.Timeout, harness.Interval).Should(ContainElement(learner))
			Expect(m.Started(learner)).To(BeFalse())

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))
			Eventually(goneWithItsMachine(ctx, m, learner), harness.BuildWithin, harness.Interval).Should(Succeed())

			expectNoStop(m)
		})

		It("[ETCD-245] [ETCD-241] removes a member that does not answer without a move and without a stop", func() {
			e, m := settled(ctx, namespace, 3)
			silent := byCreation(ctx, namespace, m.Members())[2]
			m.Set(func(m *harness.MemberModel) { m.Silent[silent] = true })
			harness.MakeNotReady(ctx, m, silent)
			requests := moveRequests()

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			Eventually(goneWithItsMachine(ctx, m, silent), harness.BuildWithin, harness.Interval).Should(Succeed())

			expectNoStop(m)
			Expect(moveRequests() - requests).To(BeZero())
		})

		It("[ETCD-245] removes a member of a cluster of two voting members without a stop", func() {
			e, m := settled(ctx, namespace, 2)

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

			Expect(m.LeftMembers()).To(HaveLen(1))
			expectNoStop(m)
		})

		It("[ETCD-245] removes a member of a cluster of three without a stop when another member does not answer",
			func() {
				_, m := settled(ctx, namespace, 3)
				members := byCreation(ctx, namespace, m.Members())
				silent, removed := members[1], members[2]
				m.Set(func(m *harness.MemberModel) { m.Silent[silent] = true })
				harness.MakeNotReady(ctx, m, silent)

				deleteNodeOf(ctx, namespace, removed)
				Eventually(goneWithItsMachine(ctx, m, removed), harness.BuildWithin, harness.Interval).
					Should(Succeed())

				expectNoStop(m)
			})
	})

	Context("when the stop does not succeed", func() {
		// expectGivenUp checks ETCD-246 for a member whose removal began at a time: the script was tried more than
		// once, no attempt began later than 90 seconds after, and the member left the member list no later than 120
		// seconds after.
		expectGivenUp := func(m *harness.MemberModel, name string, began time.Time) {
			Eventually(goneWithItsMachine(ctx, m, name), 3*time.Minute, harness.Interval).Should(Succeed())
			stops := m.StopsOf(name)
			Expect(len(stops)).To(BeNumerically(">", 1))
			for _, stop := range stops {
				Expect(stop.At).To(BeTemporally("<=", began.Add(90*time.Second)))
			}
			remove, ok := m.EventOf(harness.EventRemove, name)
			Expect(ok).To(BeTrue())
			Expect(remove.At).To(BeTemporally("<=", began.Add(120*time.Second)))
			Expect(m.EtcdStopped(name)).To(BeFalse())
		}

		It("[ETCD-246] removes the member without the stop when the script keeps failing", func() {
			e, m := settled(ctx, namespace, 3)
			removed := byCreation(ctx, namespace, m.Members())[2]
			m.Set(func(m *harness.MemberModel) { m.StopFails = true })

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			began := deletionOf(ctx, namespace, removed)

			expectGivenUp(m, removed, began)
		})

		It("[ETCD-246] removes the member without the stop when the script does not return", func() {
			e, m := settled(ctx, namespace, 3)
			removed := byCreation(ctx, namespace, m.Members())[2]
			m.HangStops()

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			began := deletionOf(ctx, namespace, removed)

			expectGivenUp(m, removed, began)
		})

		It("[ETCD-246] still tries the stop once when the removal gets to it later than 90 seconds after it began",
			func() {
				_, m := settled(ctx, namespace, 3)
				leader := m.LeaderNow()
				m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = true })

				began := deleteNodeOf(ctx, namespace, leader)
				time.Sleep(time.Until(began.Add(95 * time.Second)))
				Expect(m.StopsOf(leader)).To(BeEmpty())
				m.Set(func(m *harness.MemberModel) { m.RefuseLeaderMove = false })

				Eventually(goneWithItsMachine(ctx, m, leader), harness.Timeout, harness.Interval).Should(Succeed())
				Expect(m.StopsOf(leader)).To(HaveLen(1))
				expectStoppedThenRemoved(m, leader)
			})
	})

	Context("when the operator restarts during the removal of a member that leads", func() {
		// expectCarriedOn checks ETCD-248 once the member is gone: one move, one removal, and no command after it.
		expectCarriedOn := func(m *harness.MemberModel, leader string, requests int) {
			Eventually(goneWithItsMachine(ctx, m, leader), harness.BuildWithin, harness.Interval).Should(Succeed())
			Expect(moveRequests() - requests).To(Equal(1))
			var moves, removals int
			for _, event := range m.Events() {
				switch {
				case event.Kind == harness.EventMove && event.Name == leader:
					moves++
				case event.Kind == harness.EventRemove && event.Name == leader:
					removals++
				}
			}
			Expect(moves).To(Equal(1))
			Expect(removals).To(Equal(1))
			remove, _ := m.EventOf(harness.EventRemove, leader)
			for _, call := range m.CallsOf(leader) {
				Expect(call.At).To(BeTemporally("<=", remove.At), "a command ran on %s after its removal", leader)
			}
			deleted, ok := m.EventOf(harness.EventMachineDeleted, leader)
			Expect(ok).To(BeTrue())
			Expect(deleted.At).To(BeTemporally(">=", remove.At))
			Expect(m.RecordedViolations()).To(BeEmpty())
		}

		It("[ETCD-248] carries on after a restart that follows the move", func() {
			_, m := settled(ctx, namespace, 3)
			leader := m.LeaderNow()
			requests := moveRequests()
			var once sync.Once
			moved := make(chan struct{})
			harness.EtcdCluster.AnswerMoveLeader(func(clientURL string, id uint64) error {
				if err := m.MoveLeader(clientURL, id); err != nil {
					return err
				}
				broke := false
				once.Do(func() { broke = true; close(moved) })
				if broke {
					return errors.New("the connection broke after etcd moved the leadership")
				}
				return nil
			})

			deleteNodeOf(ctx, namespace, leader)
			Eventually(moved, harness.Timeout).Should(BeClosed())
			harness.RestartManager()

			expectCarriedOn(m, leader, requests)
			expectStoppedThenRemoved(m, leader)
		})

		It("[ETCD-248] carries on after a restart that follows the stop", func() {
			_, m := settled(ctx, namespace, 3)
			leader := m.LeaderNow()
			requests := moveRequests()
			var once sync.Once
			stopped := make(chan struct{})
			harness.Machines.Answer(func(call harness.CommandCall) error {
				if err := m.Run(call); err != nil {
					return err
				}
				broke := false
				if harness.IsStopScript(call.Stdin) {
					once.Do(func() { broke = true; close(stopped) })
				}
				if broke {
					return errors.New("the connection broke after the script stopped etcd")
				}
				return nil
			})

			deleteNodeOf(ctx, namespace, leader)
			Eventually(stopped, harness.Timeout).Should(BeClosed())
			harness.RestartManager()

			expectCarriedOn(m, leader, requests)
			Expect(m.StopsOf(leader)).To(HaveLen(1))
			expectStoppedThenRemoved(m, leader)
		})

		It("[ETCD-248] carries on after a restart that follows the removal", func() {
			_, m := settled(ctx, namespace, 3)
			leader := m.LeaderNow()
			requests := moveRequests()
			var once sync.Once
			removed := make(chan struct{})
			harness.EtcdCluster.AnswerMemberRemove(func(address string, id uint64) error {
				if err := m.RemoveMember(address, id); err != nil {
					return err
				}
				broke := false
				once.Do(func() { broke = true; close(removed) })
				if broke {
					return errors.New("the connection broke after etcd removed the member")
				}
				return nil
			})

			deleteNodeOf(ctx, namespace, leader)
			Eventually(removed, harness.Timeout).Should(BeClosed())
			harness.RestartManager()

			expectCarriedOn(m, leader, requests)
			expectStoppedThenRemoved(m, leader)
		})
	})
})

// equalUIDs reports whether two maps of UIDs are the same.
func equalUIDs(a, b map[string]types.UID) bool {
	if len(a) != len(b) {
		return false
	}
	for key, uid := range a {
		if b[key] != uid {
			return false
		}
	}
	return true
}
