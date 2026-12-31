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

package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on removing members (ETCD-154) and on an upgrade from
// a version that set up members with etcdadm (ETCD-160 to ETCD-163).
//
// envtest cannot run v0.1.0, the version that set up members with etcdadm, so a test makes etcdadm members by stopping
// the operator, giving the members the user data and the lack of a Secret member-tls-<member> that v0.1.0 left them
// with (harness.MakeEtcdadmMembers), and starting the operator again, as an upgrade does. That etcdadm members and new
// members accept each other's peer connections in real virtual machines is shown by the manual upgrade that the pull
// request of this work describes.

// uidsOf returns the UIDs of the EtcdNode objects and of the virtual machines of a namespace, by kind and name.
func uidsOf(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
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
}

// peerServiceAddressOf returns the cluster address of the peer Service of a member, through which the operator reaches
// its machine and its etcd.
func peerServiceAddressOf(ctx context.Context, namespace, member string) string {
	node, err := harness.GetNodeOf(ctx, namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, node.Status.PeerServiceRef).NotTo(BeNil())
	var service corev1.Service
	ExpectWithOffset(1, harness.K8sClient.Get(
		ctx, types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name}, &service,
	)).To(Succeed())
	return service.Spec.ClusterIP
}

// commandCounts returns how many commands the operator has run on the machine of each member of a cluster so far.
func commandCounts(m *harness.MemberModel) map[string]int {
	counts := map[string]int{}
	for _, name := range m.CalledMembers() {
		counts[name] = len(m.CallsOf(name))
	}
	return counts
}

// noCommandSince returns an error when the operator has run a command on the machine of a member since commandCounts
// returned counts.
func noCommandSince(m *harness.MemberModel, counts map[string]int) func() error {
	return func() error {
		for _, name := range m.CalledMembers() {
			if calls := m.CallsOf(name)[counts[name]:]; len(calls) > 0 {
				return fmt.Errorf("the operator ran %v on the machine of %s", harness.Commands(calls), name)
			}
		}
		return nil
	}
}

// isStop reports whether a command is the one that stops the etcd of a member before its removal (ETCD-244).
func isStop(call harness.CommandCall) bool {
	return call.Command == harness.SetupCommand && harness.IsStopScript(call.Stdin)
}

// upgradeFromEtcdadm stops the operator, makes every member of a namespace an etcdadm member, and starts the operator
// again. It returns what commandCounts returned while the operator was stopped.
func upgradeFromEtcdadm(ctx context.Context, namespace string, m *harness.MemberModel) map[string]int {
	harness.StopManager()
	started := false
	DeferCleanup(func() {
		if !started {
			harness.StartManager()
		}
	})
	counts := commandCounts(m)
	harness.MakeEtcdadmMembers(ctx, namespace)
	harness.StartManager()
	started = true
	return counts
}

// expectSetUpAsNewMember checks that a member was set up as ETCD-131 to ETCD-146 and ETCD-150 to ETCD-152 say: it has
// its Secret member-tls-<member>, the operator ran the setup script on its machine, and the member joined the
// cluster as a learner that was promoted.
func expectSetUpAsNewMember(ctx context.Context, namespace string, m *harness.MemberModel, member string) {
	_, err := harness.MemberTLS(ctx, namespace, member)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "%s has no Secret member-tls", member)
	config := setupOf(ctx, namespace, member)
	ExpectWithOffset(1, config.Name).To(Equal(member))
	ExpectWithOffset(1, config.InitialClusterState).To(Equal("existing"))
	ExpectWithOffset(1, m.Added()).To(ContainElement(member), "%s was not added as a learner", member)
	ExpectWithOffset(1, m.Promoted()).To(ContainElement(member), "%s was not promoted", member)
}

var _ = Describe("Upgrading from a version that set up members with etcdadm", func() {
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

	It("[ETCD-160] [ETCD-154] keeps the etcdadm members without replacing, removing, or creating any of them again, "+
		"runs no command in them while their certificates are not due, and runs none when the Etcd object is deleted",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
			members := m.Members()
			before, err := uidsOf(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before).To(HaveLen(6))
			left := len(m.LeftMembers())
			// The etcdadm members present certificates that etcdadm issued for one year, with 300 days left, which are
			// not due (ETCD-193).
			authority := harness.AuthorityOf(ctx, e)
			presented := map[string]string{}
			for _, member := range members {
				presented[member] = net.JoinHostPort(peerServiceAddressOf(ctx, namespace, member), "2379")
				notAfter := time.Now().Add(300 * harness.Day)
				harness.EtcdCluster.Present(presented[member], authority.IssueValid(
					notAfter.Add(-harness.DefaultValidity), notAfter, fmt.Sprintf("%s.%s.svc", member, namespace)))
			}

			counts := upgradeFromEtcdadm(ctx, namespace, m)
			for _, node := range harness.ListEtcdNodes(ctx, namespace) {
				harness.ReconcileNode(ctx, &node)
			}

			// A member that is not ready is probed every five seconds, and an EtcdNode is reconciled again within that
			// time. Three times that leaves the operator every chance to act.
			Consistently(func() error {
				after, err := uidsOf(ctx, namespace)()
				if err != nil {
					return err
				}
				if fmt.Sprint(after) != fmt.Sprint(before) {
					return fmt.Errorf("the objects changed from %v to %v", before, after)
				}
				for _, member := range members {
					if _, err := harness.MemberTLS(ctx, namespace, member)(); !apierrors.IsNotFound(err) {
						return fmt.Errorf("the operator made a Secret member-tls for %s: %w", member, err)
					}
				}
				return noCommandSince(m, counts)()
			}, 15*time.Second, harness.Interval).Should(Succeed())
			Expect(m.Members()).To(ConsistOf(members))
			Expect(m.LeftMembers()).To(HaveLen(left), "a member left the cluster after the upgrade")
			for _, member := range members {
				Expect(harness.EtcdCluster.CallsTo(harness.EtcdMethodServingCertificate, presented[member])).
					NotTo(BeEmpty(), "the operator did not read whether the certificate of %s is due", member)
			}
			Expect(harness.EtcdStatus(ctx, e)()).To(SatisfyAll(
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
				HaveField("ReadyReplicas", int32(3)),
			))

			By("deleting the Etcd object")
			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
			Expect(noCommandSince(m, counts)()).To(Succeed())
		})

	It("[ETCD-161] sets up an etcdadm member that was not set up at the upgrade as a new member, and makes it ready",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
			setUp := m.Members()

			By("adding a member whose virtual machine does not run yet")
			harness.KubeVirt.Hold(namespace)
			DeferCleanup(func() { _ = harness.KubeVirt.Release(ctx, namespace) })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))
			var pending string
			Eventually(func() error {
				for _, node := range harness.ListEtcdNodes(ctx, namespace) {
					if node.DeletionTimestamp == nil && node.Status.UserDataRef != nil &&
						node.Status.VirtualMachineInstanceRef != nil && !slices.Contains(setUp, node.Name) {
						pending = node.Name
						return nil
					}
				}
				return errors.New("the third member has no user data and virtual machine yet")
			}, harness.Timeout, harness.Interval).Should(Succeed())
			Expect(m.CallsOf(pending)).To(BeEmpty(), "the member %s was set up before the upgrade", pending)

			By("upgrading the operator")
			counts := upgradeFromEtcdadm(ctx, namespace, m)
			Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
			Expect(m.Members()).To(ContainElement(pending))
			expectSetUpAsNewMember(ctx, namespace, m, pending)
			for _, member := range setUp {
				Expect(m.CallsOf(member)[counts[member]:]).To(BeEmpty(), "a command ran on %s", member)
				_, err := harness.MemberTLS(ctx, namespace, member)()
				Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the etcdadm member %s got a Secret member-tls", member)
			}
		})

	// The fake etcd of envtest makes no peer connections, so this test does not show the clause of ETCD-162 that
	// etcdadm members and new members accept each other's peer connections. That clause rests on the manual upgrade
	// from v0.1.0 in real virtual machines that docs/specs/etcd/plan.md asks for, which the pull request of #501
	// that added this test describes.
	It("[ETCD-162] [ETCD-163] [ETCD-154] sets up the members that it adds to a cluster of etcdadm members as new "+
		"members, and removes the etcdadm members running no command in them but the one that stops etcd", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		etcdadmMembers := m.Members()
		counts := upgradeFromEtcdadm(ctx, namespace, m)

		By("increasing spec.replicas")
		m.Set(func(m *harness.MemberModel) { m.NoChangeWhileLearner = true })
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(4))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 4, "3.5.1"))
		var added []string
		for _, member := range m.Members() {
			if !slices.Contains(etcdadmMembers, member) {
				added = append(added, member)
			}
		}
		Expect(added).To(HaveLen(1))
		expectSetUpAsNewMember(ctx, namespace, m, added[0])
		for _, member := range etcdadmMembers {
			Expect(m.CallsOf(member)[counts[member]:]).To(BeEmpty(), "a command ran on %s", member)
		}

		By("changing spec.version, which replaces every member")
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 4
			m.MaxMembers = 5
			m.LeaveBeforeMachineGoes = true
		})
		old := m.Members()
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.2"))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 4, "3.5.2"))
		Expect(m.LeftMembers()).To(ContainElements(old))
		for _, member := range m.Members() {
			Expect(old).NotTo(ContainElement(member))
			expectSetUpAsNewMember(ctx, namespace, m, member)
		}
		for _, member := range etcdadmMembers {
			Expect(m.CallsOf(member)[counts[member]:]).To(SatisfyAll(
				Not(BeEmpty()),
				HaveEach(WithTransform(isStop, BeTrue())),
			), "the etcdadm member %s was not stopped, or a command other than the stop ran on it", member)
		}
		Expect(m.CallsOf(added[0])).To(HaveEach(HaveField("Command", harness.SetupCommand)),
			"a command other than the setup ran on %s", added[0])
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})

var _ = Describe("Removing etcd members", func() {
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

	It("[ETCD-154] runs no command in the virtual machine of a member that is removed but the one that stops its "+
		"etcd, and none in that of any member when the Etcd object is deleted", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		counts := commandCounts(m)

		By("decreasing spec.replicas")
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.LeftMembers()).To(HaveLen(1))
		removed := m.LeftMembers()[0]
		for _, name := range m.CalledMembers() {
			calls := m.CallsOf(name)[counts[name]:]
			if name == removed {
				Expect(calls).To(SatisfyAll(Not(BeEmpty()), HaveEach(WithTransform(isStop, BeTrue()))),
					"%s was not stopped, or a command other than the stop ran on it", name)
			} else {
				Expect(calls).To(BeEmpty(), "a command ran on %s", name)
			}
		}
		counts = commandCounts(m)

		By("deleting the Etcd object")
		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
		Expect(noCommandSince(m, counts)()).To(Succeed())
	})
})

var _ = Describe("Upgrading the operator while etcd members are being removed", func() {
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

	// envtest cannot run an earlier version, so the test stops the operator and leaves two EtcdNode objects being
	// deleted as an earlier version leaves them: one whose member it took out of the member list and recorded as
	// finalized, and one whose member it had not done anything for yet, which leads. Every member is an etcdadm
	// member, as v0.1.0 set it up.
	It("[ETCD-249] [ETCD-163] carries on the removals that an earlier version began, with the steps of ETCD-241 "+
		"to ETCD-247 for a member that is still in the member list", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(4))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 4, "3.5.1"))
		cluster := harness.GetClusterAddress(ctx, e)
		members := m.Members()
		slices.Sort(members)
		finalized, removing := members[3], members[2]
		kept := members[:2]
		Expect(m.MakeLeader(removing)).To(Succeed())

		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		harness.MakeEtcdadmMembers(ctx, namespace)
		Expect(m.RemoveMember(cluster, m.IDs()[finalized])).To(Succeed())
		for _, name := range []string{finalized, removing} {
			node, err := harness.GetNodeOf(ctx, namespace, name)
			Expect(err).NotTo(HaveOccurred())
			if name == finalized {
				node.Status.WithMemberFinalized(node.Generation, true, "").DeepCopyInto(&node.Status)
				Expect(harness.K8sClient.Status().Update(ctx, node)).To(Succeed())
			}
			Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())
		}
		uids, err := uidsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		counts := commandCounts(m)
		moves := len(m.EventsOf(harness.EventMove))
		removals := m.RemovedThroughTheCluster()
		harness.StartManager()
		started = true

		for _, name := range []string{finalized, removing} {
			Eventually(func() bool {
				_, err := harness.GetNodeOf(ctx, namespace, name)
				return apierrors.IsNotFound(err)
			}, harness.BuildWithin, harness.Interval).Should(BeTrue(), "the EtcdNode %s is still there", name)
		}
		Expect(m.CallsOf(finalized)[counts[finalized]:]).To(BeEmpty())
		Expect(m.DeletedMachines()).To(ContainElements(finalized, removing))
		Expect(m.CallsOf(removing)[counts[removing]:]).To(SatisfyAll(
			HaveLen(1), HaveEach(WithTransform(isStop, BeTrue()))))
		Expect(m.EventsOf(harness.EventMove)[moves:]).To(HaveExactElements(SatisfyAll(
			HaveField("Name", removing), HaveField("To", BeElementOf(kept)))))
		Expect(m.RemovedThroughTheCluster() - removals).To(Equal(1))
		stop, _ := m.EventOf(harness.EventStop, removing)
		remove, _ := m.EventOf(harness.EventRemove, removing)
		Expect(remove.At).To(BeTemporally(">=", stop.At))
		for _, name := range kept {
			Expect(m.CallsOf(name)[counts[name]:]).To(BeEmpty(), "a command ran on %s", name)
		}
		now, err := uidsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		for key, uid := range uids {
			for _, name := range kept {
				if key == "EtcdNode/"+name {
					Expect(now).To(HaveKeyWithValue(key, uid))
				}
			}
		}
		for _, name := range kept {
			node, err := harness.GetNodeOf(ctx, namespace, name)
			Expect(err).NotTo(HaveOccurred())
			Expect(now).To(HaveKeyWithValue("VirtualMachineInstance/"+node.Status.VirtualMachineInstanceRef.Name,
				uids["VirtualMachineInstance/"+node.Status.VirtualMachineInstanceRef.Name]))
		}
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
