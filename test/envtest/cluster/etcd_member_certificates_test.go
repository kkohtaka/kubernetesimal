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
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"fmt"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md about the certificates that members present.
//
// For what the EtcdNode controller does, which step 2 of the plan's section on them is about: a member is ready only
// when it presents a certificate of the cluster's authority with its own name (ETCD-018), and a member is removed
// through the cluster Service only when the server behind it presents a certificate of that authority with the
// cluster's name (ETCD-017). A member that is the leader is asked to hand over the leadership before it is removed
// only when it presents a certificate of that authority with its own name (ETCD-018).
//
// For the probes of the Etcd controller, which step 3 is about: the condition Ready is True only when the server
// behind the cluster Service presents a certificate of the cluster's authority with the cluster's name, and the
// member list is read only from such a server (ETCD-017). The condition MembersHealthy is True only when each member
// presents a certificate of that authority with its own name, and names a member that does not (ETCD-018).
//
// An authority that the operating system trusts is no exception (ETCD-019).
//
// The servers are the fake etcd client's: it makes a real TLS handshake with the configuration that the operator gave
// it, and a server that presents the certificate that the test chooses.

// authorityOf returns the certificate authority of the Secret ca-<name> of an Etcd object, with its private key.
func authorityOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *harness.CertificateAuthority {
	var secret corev1.Secret
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: "ca-" + e.Name}, &secret)
	}, harness.Timeout, harness.Interval).Should(Succeed())
	keyPair, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	ExpectWithOffset(1, ok).To(BeTrue())
	return &harness.CertificateAuthority{Certificate: certificate, Key: key}
}

// newOtherAuthority creates a certificate authority that nothing trusts.
func newOtherAuthority() *harness.CertificateAuthority {
	authority, err := harness.NewCertificateAuthority("other")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return authority
}

// expectTrustedBySystem checks that the operating system trusts the authority that issued a certificate, for a name,
// so that a test that sees the certificate refused shows that the operator does not use what the system trusts.
func expectTrustedBySystem(certificate tls.Certificate, name string) {
	pool, err := x509.SystemCertPool()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	_, err = leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: name})
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

var _ = Describe("Verifying the certificates of etcd members", func() {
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

	// svc returns the name under which a Service of the test's namespace is reached.
	svc := func(service string) string {
		return fmt.Sprintf("%s.%s.svc", service, namespace)
	}

	// refusedTwice makes the server at a target present a certificate, and waits until the operator has refused it
	// in two more requests of a kind, so that at least one of them was made after the server presented it.
	refusedTwice := func(method, target string, certificate tls.Certificate) {
		before := harness.EtcdCluster.RefusedCalls(method, target)
		harness.EtcdCluster.Present(target, certificate)
		EventuallyWithOffset(1, func() int {
			return harness.EtcdCluster.RefusedCalls(method, target)
		}, harness.Timeout, harness.Interval).Should(BeNumerically(">=", before+2))
	}

	// readinessOfOneMember creates an Etcd object of one member, whose etcd answers health checks once the operator
	// accepts its certificate. The member presents the certificate that first returns, given the Etcd object and the
	// name of the member, before its etcd answers at all, so that the member cannot become ready with no
	// certificate checked. It returns the EtcdNode, the address at which the operator reaches the member, and the
	// name of the member.
	readinessOfOneMember := func(
		first func(e *kubernetesimalv1alpha1.Etcd, member string) tls.Certificate,
	) (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, string, string) {
		e := harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)
		memberAddress := fmt.Sprintf("%s:2379", address)
		member := node.Status.PeerServiceRef.Name
		harness.EtcdCluster.Present(memberAddress, first(e, member))
		harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
			return address == memberAddress, nil
		})
		return e, node, memberAddress, member
	}

	// notReadyFor checks that a member is not ready and that its status says that its certificate was refused.
	notReadyFor := func(node *kubernetesimalv1alpha1.EtcdNode) {
		EventuallyWithOffset(
			1,
			harness.NodeStatus(ctx, node),
			harness.Timeout,
			harness.Interval,
		).Should(HaveField("Conditions",
			ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
				HaveField("Status", metav1.ConditionFalse),
				HaveField("Message", ContainSubstring("x509: certificate")),
			))))
		status, err := harness.NodeStatus(ctx, node)()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, status.IsReady()).To(BeFalse())
	}

	It("[ETCD-018] makes a member ready only when it presents a certificate of the cluster's authority with its name",
		func() {
			// The first certificate is that of another member, which the first step below presents again.
			e, node, memberAddress, member := readinessOfOneMember(
				func(e *kubernetesimalv1alpha1.Etcd, _ string) tls.Certificate {
					return authorityOf(ctx, e).Issue(svc(e.Name), svc(e.Name+"-other"))
				})
			authority := authorityOf(ctx, e)

			By("refusing the certificate of another member")
			refusedTwice(harness.EtcdMethodHealth, memberAddress, authority.Issue(svc(e.Name), svc(e.Name+"-other")))
			notReadyFor(node)

			By("refusing a certificate with the name of the cluster only")
			refusedTwice(harness.EtcdMethodHealth, memberAddress, authority.Issue(svc(e.Name)))
			notReadyFor(node)

			By("refusing a certificate with its name from another authority")
			refusedTwice(harness.EtcdMethodHealth, memberAddress, newOtherAuthority().Issue(svc(e.Name), svc(member)))
			notReadyFor(node)

			By("accepting its own certificate from the cluster's authority")
			harness.EtcdCluster.Present(memberAddress, authority.Issue(svc(e.Name), svc(member)))
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, memberAddress)
			Expect(calls[len(calls)-1].Refused).NotTo(HaveOccurred())
		})

	It("[ETCD-019] does not make a member ready when its certificate is of an authority the operating system trusts",
		func() {
			var trusted tls.Certificate
			e, node, memberAddress, member := readinessOfOneMember(
				func(e *kubernetesimalv1alpha1.Etcd, member string) tls.Certificate {
					trusted = harness.SystemAuthority.Issue(svc(e.Name), svc(member))
					return trusted
				})
			expectTrustedBySystem(trusted, svc(member))

			refusedTwice(harness.EtcdMethodHealth, memberAddress, trusted)
			notReadyFor(node)

			By("accepting the same names from the cluster's authority")
			harness.EtcdCluster.Present(memberAddress, authorityOf(ctx, e).Issue(svc(e.Name), svc(member)))
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
		})

	It("[ETCD-017] [ETCD-019] removes a member through the cluster Service only when the server there presents a "+
		"certificate of the cluster's authority with the cluster's name", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that, so that it holds only what the test makes the operator do.
		m.Set(func(m *harness.MemberModel) {
			m.Left = nil
			m.Removals = 0
			m.MachinesDeleted = nil
		})
		authority := authorityOf(ctx, e)
		cluster := harness.GetClusterAddress(ctx, e)
		member := m.Members()[0]
		trusted := harness.SystemAuthority.Issue(svc(e.Name))
		expectTrustedBySystem(trusted, svc(e.Name))

		// The first certificate is presented before the operator starts removing a member, so that no request to
		// the cluster is accepted from then on.
		harness.EtcdCluster.Present(cluster, authority.Issue(svc(member)))
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))

		// keptAllMembers checks that the operator has removed no member and deleted no virtual machine.
		keptAllMembers := func() {
			ExpectWithOffset(1, m.Members()).To(HaveLen(3))
			ExpectWithOffset(1, m.RemovedThroughTheCluster()).To(BeZero())
			machineCount, err := harness.CountVirtualMachines(ctx, namespace)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			ExpectWithOffset(1, machineCount).To(Equal(3))
		}

		By("refusing a certificate with the name of a member only")
		refusedTwice(harness.EtcdMethodMemberList, cluster, authority.Issue(svc(member)))
		keptAllMembers()

		By("refusing a certificate with the cluster's name from another authority")
		refusedTwice(harness.EtcdMethodMemberList, cluster, newOtherAuthority().Issue(svc(e.Name)))
		keptAllMembers()

		By("refusing a certificate with the cluster's name from an authority the operating system trusts")
		refusedTwice(harness.EtcdMethodMemberList, cluster, trusted)
		keptAllMembers()

		By("removing the member once the server presents the cluster's name from the cluster's authority")
		harness.EtcdCluster.Present(cluster, authority.Issue(svc(e.Name), svc(member)))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.LeftMembers()).To(HaveLen(1))
		Expect(m.RemovedThroughTheCluster()).To(Equal(1))
		removals := harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberRemove, cluster)
		Expect(removals).NotTo(BeEmpty())
		Expect(removals[len(removals)-1].Refused).NotTo(HaveOccurred())
	})

	It("[ETCD-018] [ETCD-019] asks a leader that is removed about the leadership only when it presents a certificate "+
		"of the cluster's authority with its own name", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		// The spec starts once the operator has replaced the first member (ETCD-065). Before that, the leader can be
		// the first member, which the operator is about to remove itself, and the requests about the leadership would
		// not all be the ones that the spec makes the operator send.
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		authority := authorityOf(ctx, e)

		// removeLeader makes the leader present a certificate, deletes its EtcdNode, and waits until the member has
		// left. It returns the name of the member, and the requests about the leadership that were made to it.
		removeLeader := func(
			certificate func(leader string) tls.Certificate,
		) (string, []harness.EtcdCall, []harness.EtcdCall) {
			leader := m.LeaderNow()
			ExpectWithOffset(1, leader).NotTo(BeEmpty())
			harness.EtcdCluster.Present(harness.MemberURL(leader), certificate(leader))
			node, err := harness.GetNodeOf(ctx, namespace, leader)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			ExpectWithOffset(1, harness.K8sClient.Delete(ctx, node)).To(Succeed())
			EventuallyWithOffset(1, m.Members, harness.Timeout, harness.Interval).ShouldNot(ContainElement(leader))
			return leader,
				harness.EtcdCluster.CallsTo(harness.EtcdMethodLeader, harness.MemberURL(leader)),
				harness.EtcdCluster.CallsTo(harness.EtcdMethodMoveLeader, harness.MemberURL(leader))
		}
		// accepted returns the requests that the operator did not refuse.
		accepted := func(calls []harness.EtcdCall) []harness.EtcdCall {
			var result []harness.EtcdCall
			for _, call := range calls {
				if call.Refused == nil {
					result = append(result, call)
				}
			}
			return result
		}

		By("refusing the certificate of another member, which also names the cluster")
		leader, asked, moved := removeLeader(func(string) tls.Certificate {
			return authority.Issue(svc(e.Name), svc(e.Name+"-other"))
		})
		Expect(asked).NotTo(BeEmpty())
		Expect(accepted(asked)).To(BeEmpty())
		Expect(moved).To(BeEmpty())
		Expect(m.HandedOver()).NotTo(ContainElement(leader))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		By("refusing its own names from an authority that the operating system trusts")
		leader, asked, moved = removeLeader(func(leader string) tls.Certificate {
			trusted := harness.SystemAuthority.Issue(svc(e.Name), svc(leader))
			expectTrustedBySystem(trusted, svc(leader))
			return trusted
		})
		Expect(asked).NotTo(BeEmpty())
		Expect(accepted(asked)).To(BeEmpty())
		Expect(moved).To(BeEmpty())
		Expect(m.HandedOver()).NotTo(ContainElement(leader))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		By("accepting its own certificate from the cluster's authority")
		leader, asked, moved = removeLeader(func(leader string) tls.Certificate {
			return authority.Issue(svc(e.Name), svc(leader))
		})
		Expect(accepted(asked)).NotTo(BeEmpty())
		Expect(accepted(moved)).NotTo(BeEmpty())
		Expect(m.HandedOver()).To(ContainElement(leader))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
	})
	// notReadyThroughTheCluster checks that the condition Ready of an Etcd object is False because the certificate
	// of the server behind the cluster Service was refused.
	notReadyThroughTheCluster := func(e *kubernetesimalv1alpha1.Etcd) {
		EventuallyWithOffset(
			1,
			harness.EtcdStatus(ctx, e),
			harness.Timeout,
			harness.Interval,
		).Should(HaveField("Conditions",
			ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
				HaveField("Status", metav1.ConditionFalse),
				HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed),
				HaveField("Message", ContainSubstring("x509: certificate")),
			))))
	}

	It("[ETCD-017] [ETCD-019] makes the cluster ready only when the server behind the cluster Service presents a "+
		"certificate of the cluster's authority with the cluster's name", func() {
		e := harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		authority := authorityOf(ctx, e)
		cluster := harness.GetClusterAddress(ctx, e)
		trusted := harness.SystemAuthority.Issue(svc(e.Name))
		expectTrustedBySystem(trusted, svc(e.Name))

		// The first certificate is presented before the fake cluster answers, so that no request to the cluster is
		// accepted until the test presents the right certificate. The cluster answers as healthy, and lists the
		// one member, which answers.
		harness.EtcdCluster.Present(cluster, authority.Issue(svc(node.Name)))
		members := &harness.FakeMembers{ClusterAddress: cluster, ClusterHealthy: true, List: harness.Listing(node.Name)}
		members.Answer()

		By("refusing a certificate with the name of a member only")
		refusedTwice(harness.EtcdMethodHealth, cluster, authority.Issue(svc(node.Name)))
		notReadyThroughTheCluster(e)

		By("refusing a certificate with the cluster's name from another authority")
		refusedTwice(harness.EtcdMethodHealth, cluster, newOtherAuthority().Issue(svc(e.Name)))
		notReadyThroughTheCluster(e)

		By("refusing a certificate with the cluster's name from an authority the operating system trusts")
		refusedTwice(harness.EtcdMethodHealth, cluster, trusted)
		notReadyThroughTheCluster(e)

		By("accepting the cluster's name from the cluster's authority")
		harness.EtcdCluster.Present(cluster, authority.Issue(svc(e.Name)))
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			harness.HaveReady(metav1.ConditionTrue),
			harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()),
		))
		for _, method := range []string{harness.EtcdMethodHealth, harness.EtcdMethodMemberList} {
			calls := harness.EtcdCluster.CallsTo(method, cluster)
			Expect(calls[len(calls)-1].Refused).NotTo(HaveOccurred())
		}

		// The prober reads the member list only after the health check has succeeded, so the server above never
		// refused a member list. The configuration with which the operator read it is tried against the same
		// certificates instead.
		By("reading the member list only from a server with the cluster's name from the cluster's authority")
		calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberList, cluster)
		memberList := calls[len(calls)-1].TLSConfig
		Expect(harness.Handshake(memberList, authority.Issue(svc(node.Name)))).To(MatchError(ContainSubstring("x509")))
		Expect(
			harness.Handshake(memberList, newOtherAuthority().Issue(svc(e.Name))),
		).To(MatchError(ContainSubstring("x509")))
		Expect(harness.Handshake(memberList, trusted)).To(MatchError(ContainSubstring("x509")))
		Expect(harness.Handshake(memberList, authority.Issue(svc(e.Name)))).To(Succeed())
	})

	// membersHealthyOfOneMember creates an Etcd object of one member, which its cluster lists and which answers a
	// status request once the operator accepts its certificate. The cluster is never healthy as a whole, so that it
	// is never ready and the operator runs this one member throughout. It returns the Etcd object, the name of the
	// member, and the client URL at which the operator asks the member for its status.
	membersHealthyOfOneMember := func() (*kubernetesimalv1alpha1.Etcd, string, string) {
		e := harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		members := &harness.FakeMembers{
			ClusterAddress: harness.GetClusterAddress(ctx, e),
			List:           harness.Listing(node.Name),
		}
		members.Answer()
		return e, node.Name, harness.MemberURL(node.Name)
	}

	// healthyWith makes a member present a certificate, and checks that the condition MembersHealthy becomes True.
	healthyWith := func(e *kubernetesimalv1alpha1.Etcd, url string, certificate tls.Certificate) {
		harness.EtcdCluster.Present(url, certificate)
		EventuallyWithOffset(1, harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()))
		calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberStatus, url)
		ExpectWithOffset(1, calls[len(calls)-1].Refused).NotTo(HaveOccurred())
	}

	// unhealthyWith makes a member present a certificate, and checks that the operator refuses it and that the
	// condition MembersHealthy becomes False with a message that names the member.
	unhealthyWith := func(e *kubernetesimalv1alpha1.Etcd, member, url string, certificate tls.Certificate) {
		refusedTwice(harness.EtcdMethodMemberStatus, url, certificate)
		EventuallyWithOffset(1, harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
				ContainSubstring(fmt.Sprintf("%q", member))))
	}

	It("[ETCD-018] makes the members healthy only when each presents a certificate of the cluster's authority with "+
		"its own name", func() {
		e, member, url := membersHealthyOfOneMember()
		authority := authorityOf(ctx, e)
		own := authority.Issue(svc(e.Name), svc(member))

		By("accepting its own certificate from the cluster's authority")
		healthyWith(e, url, own)

		By("refusing the certificate of another member")
		unhealthyWith(e, member, url, authority.Issue(svc(e.Name), svc(e.Name+"-other")))
		healthyWith(e, url, own)

		By("refusing a certificate with the name of the cluster only")
		unhealthyWith(e, member, url, authority.Issue(svc(e.Name)))
		healthyWith(e, url, own)

		By("refusing a certificate with its name from another authority")
		unhealthyWith(e, member, url, newOtherAuthority().Issue(svc(e.Name), svc(member)))
		healthyWith(e, url, own)
	})

	It("[ETCD-018] [ETCD-019] does not make the members healthy when a member's certificate is of an authority the "+
		"operating system trusts", func() {
		e, member, url := membersHealthyOfOneMember()
		trusted := harness.SystemAuthority.Issue(svc(e.Name), svc(member))
		expectTrustedBySystem(trusted, svc(member))

		unhealthyWith(e, member, url, trusted)

		By("accepting the same names from the cluster's authority")
		healthyWith(e, url, authorityOf(ctx, e).Issue(svc(e.Name), svc(member)))
	})
})
