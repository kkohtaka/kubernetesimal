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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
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

// certificateAuthority issues the certificates that the servers of the tests present.
type certificateAuthority struct {
	certificate *x509.Certificate
	key         crypto.Signer
}

// newCertificateAuthority creates a self-signed certificate authority.
func newCertificateAuthority(name string) (*certificateAuthority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &certificateAuthority{certificate: certificate, key: key}, nil
}

// authorityOf returns the certificate authority of the Secret ca-<name> of an Etcd object, with its private key.
func authorityOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *certificateAuthority {
	var secret corev1.Secret
	EventuallyWithOffset(1, func() error {
		return k8sClient.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: "ca-" + e.Name}, &secret)
	}, timeout, interval).Should(Succeed())
	keyPair, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	ExpectWithOffset(1, ok).To(BeTrue())
	return &certificateAuthority{certificate: certificate, key: key}
}

// newOtherAuthority creates a certificate authority that nothing trusts.
func newOtherAuthority() *certificateAuthority {
	authority, err := newCertificateAuthority("other")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return authority
}

// certificatePEM returns the certificate of the authority in PEM.
func (a *certificateAuthority) certificatePEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.certificate.Raw})
}

// issue returns a certificate for server authentication under some names, with its private key.
func (a *certificateAuthority) issue(names ...string) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.certificate, key.Public(), a.key)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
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
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	// svc returns the name under which a Service of the test's namespace is reached.
	svc := func(service string) string {
		return fmt.Sprintf("%s.%s.svc", service, namespace)
	}

	// refusedTwice makes the server at a target present a certificate, and waits until the operator has refused it
	// in two more requests of a kind, so that at least one of them was made after the server presented it.
	refusedTwice := func(method, target string, certificate tls.Certificate) {
		before := etcdCluster.RefusedCalls(method, target)
		etcdCluster.Present(target, certificate)
		EventuallyWithOffset(1, func() int {
			return etcdCluster.RefusedCalls(method, target)
		}, timeout, interval).Should(BeNumerically(">=", before+2))
	}

	// readinessOfOneMember creates an Etcd object of one member, whose etcd answers health checks once the operator
	// accepts its certificate. The member presents the certificate that first returns, given the Etcd object and the
	// name of the member, before its etcd answers at all, so that the member cannot become ready with no
	// certificate checked. It returns the EtcdNode, the address at which the operator reaches the member, and the
	// name of the member.
	readinessOfOneMember := func(
		first func(e *kubernetesimalv1alpha1.Etcd, member string) tls.Certificate,
	) (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, string, string) {
		e := newEtcd(ctx, namespace)
		node, address := waitForNode(ctx, namespace)
		memberAddress := fmt.Sprintf("%s:2379", address)
		member := node.Status.PeerServiceRef.Name
		etcdCluster.Present(memberAddress, first(e, member))
		etcdCluster.AnswerHealth(func(address string) (bool, error) {
			return address == memberAddress, nil
		})
		return e, node, memberAddress, member
	}

	// notReadyFor checks that a member is not ready and that its status says that its certificate was refused.
	notReadyFor := func(node *kubernetesimalv1alpha1.EtcdNode) {
		EventuallyWithOffset(1, nodeStatus(ctx, node), timeout, interval).Should(HaveField("Conditions",
			ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
				HaveField("Status", corev1.ConditionFalse),
				HaveField("Message", ContainSubstring("x509: certificate")),
			))))
		status, err := nodeStatus(ctx, node)()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, status.IsReady()).To(BeFalse())
	}

	It("[ETCD-018] makes a member ready only when it presents a certificate of the cluster's authority with its name",
		func() {
			// The first certificate is that of another member, which the first step below presents again.
			e, node, memberAddress, member := readinessOfOneMember(
				func(e *kubernetesimalv1alpha1.Etcd, _ string) tls.Certificate {
					return authorityOf(ctx, e).issue(svc(e.Name), svc(e.Name+"-other"))
				})
			authority := authorityOf(ctx, e)

			By("refusing the certificate of another member")
			refusedTwice(etcdMethodHealth, memberAddress, authority.issue(svc(e.Name), svc(e.Name+"-other")))
			notReadyFor(node)

			By("refusing a certificate with the name of the cluster only")
			refusedTwice(etcdMethodHealth, memberAddress, authority.issue(svc(e.Name)))
			notReadyFor(node)

			By("refusing a certificate with its name from another authority")
			refusedTwice(etcdMethodHealth, memberAddress, newOtherAuthority().issue(svc(e.Name), svc(member)))
			notReadyFor(node)

			By("accepting its own certificate from the cluster's authority")
			etcdCluster.Present(memberAddress, authority.issue(svc(e.Name), svc(member)))
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			calls := etcdCluster.CallsTo(etcdMethodHealth, memberAddress)
			Expect(calls[len(calls)-1].Refused).NotTo(HaveOccurred())
		})

	It("[ETCD-019] does not make a member ready when its certificate is of an authority the operating system trusts",
		func() {
			var trusted tls.Certificate
			e, node, memberAddress, member := readinessOfOneMember(
				func(e *kubernetesimalv1alpha1.Etcd, member string) tls.Certificate {
					trusted = systemAuthority.issue(svc(e.Name), svc(member))
					return trusted
				})
			expectTrustedBySystem(trusted, svc(member))

			refusedTwice(etcdMethodHealth, memberAddress, trusted)
			notReadyFor(node)

			By("accepting the same names from the cluster's authority")
			etcdCluster.Present(memberAddress, authorityOf(ctx, e).issue(svc(e.Name), svc(member)))
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
		})

	It("[ETCD-017] [ETCD-019] removes a member through the cluster Service only when the server there presents a "+
		"certificate of the cluster's authority with the cluster's name", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
		m.drive(anyMember, settledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that, so that it holds only what the test makes the operator do.
		m.set(func(m *memberModel) {
			m.left = nil
			m.removals = 0
			m.machinesDeleted = nil
		})
		authority := authorityOf(ctx, e)
		cluster := getClusterAddress(ctx, e)
		member := m.members()[0]
		trusted := systemAuthority.issue(svc(e.Name))
		expectTrustedBySystem(trusted, svc(e.Name))

		// The first certificate is presented before the operator starts removing a member, so that no request to
		// the cluster is accepted from then on.
		etcdCluster.Present(cluster, authority.issue(svc(member)))
		changeEtcd(ctx, e, withReplicas(2))

		// keptAllMembers checks that the operator has removed no member and deleted no virtual machine.
		keptAllMembers := func() {
			ExpectWithOffset(1, m.members()).To(HaveLen(3))
			ExpectWithOffset(1, m.removedThroughTheCluster()).To(BeZero())
			machineCount, err := countVirtualMachines(ctx, namespace)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			ExpectWithOffset(1, machineCount).To(Equal(3))
		}

		By("refusing a certificate with the name of a member only")
		refusedTwice(etcdMethodMemberList, cluster, authority.issue(svc(member)))
		keptAllMembers()

		By("refusing a certificate with the cluster's name from another authority")
		refusedTwice(etcdMethodMemberList, cluster, newOtherAuthority().issue(svc(e.Name)))
		keptAllMembers()

		By("refusing a certificate with the cluster's name from an authority the operating system trusts")
		refusedTwice(etcdMethodMemberList, cluster, trusted)
		keptAllMembers()

		By("removing the member once the server presents the cluster's name from the cluster's authority")
		etcdCluster.Present(cluster, authority.issue(svc(e.Name), svc(member)))
		m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.leftMembers()).To(HaveLen(1))
		Expect(m.removedThroughTheCluster()).To(Equal(1))
		removals := etcdCluster.CallsTo(etcdMethodMemberRemove, cluster)
		Expect(removals).NotTo(BeEmpty())
		Expect(removals[len(removals)-1].Refused).NotTo(HaveOccurred())
	})

	It("[ETCD-018] [ETCD-019] asks a leader that is removed about the leadership only when it presents a certificate "+
		"of the cluster's authority with its own name", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))
		authority := authorityOf(ctx, e)

		// removeLeader makes the leader present a certificate, deletes its EtcdNode, and waits until the member has
		// left. It returns the name of the member, and the requests about the leadership that were made to it.
		removeLeader := func(certificate func(leader string) tls.Certificate) (string, []etcdCall, []etcdCall) {
			leader := m.leaderNow()
			ExpectWithOffset(1, leader).NotTo(BeEmpty())
			etcdCluster.Present(memberURL(leader), certificate(leader))
			node, err := getNodeOf(ctx, namespace, leader)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			ExpectWithOffset(1, k8sClient.Delete(ctx, node)).To(Succeed())
			EventuallyWithOffset(1, m.members, timeout, interval).ShouldNot(ContainElement(leader))
			return leader,
				etcdCluster.CallsTo(etcdMethodLeader, memberURL(leader)),
				etcdCluster.CallsTo(etcdMethodMoveLeader, memberURL(leader))
		}
		// accepted returns the requests that the operator did not refuse.
		accepted := func(calls []etcdCall) []etcdCall {
			var result []etcdCall
			for _, call := range calls {
				if call.Refused == nil {
					result = append(result, call)
				}
			}
			return result
		}

		By("refusing the certificate of another member, which also names the cluster")
		leader, asked, moved := removeLeader(func(string) tls.Certificate {
			return authority.issue(svc(e.Name), svc(e.Name+"-other"))
		})
		Expect(asked).NotTo(BeEmpty())
		Expect(accepted(asked)).To(BeEmpty())
		Expect(moved).To(BeEmpty())
		Expect(m.handedOver()).NotTo(ContainElement(leader))
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))

		By("refusing its own names from an authority that the operating system trusts")
		leader, asked, moved = removeLeader(func(leader string) tls.Certificate {
			trusted := systemAuthority.issue(svc(e.Name), svc(leader))
			expectTrustedBySystem(trusted, svc(leader))
			return trusted
		})
		Expect(asked).NotTo(BeEmpty())
		Expect(accepted(asked)).To(BeEmpty())
		Expect(moved).To(BeEmpty())
		Expect(m.handedOver()).NotTo(ContainElement(leader))
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))

		By("accepting its own certificate from the cluster's authority")
		leader, asked, moved = removeLeader(func(leader string) tls.Certificate {
			return authority.issue(svc(e.Name), svc(leader))
		})
		Expect(accepted(asked)).NotTo(BeEmpty())
		Expect(accepted(moved)).NotTo(BeEmpty())
		Expect(m.handedOver()).To(ContainElement(leader))
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))
	})
	// notReadyThroughTheCluster checks that the condition Ready of an Etcd object is False because the certificate
	// of the server behind the cluster Service was refused.
	notReadyThroughTheCluster := func(e *kubernetesimalv1alpha1.Etcd) {
		EventuallyWithOffset(1, etcdStatus(ctx, e), timeout, interval).Should(HaveField("Conditions",
			ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
				HaveField("Status", corev1.ConditionFalse),
				HaveField("Message", ContainSubstring("x509: certificate")),
			))))
	}

	It("[ETCD-017] [ETCD-019] makes the cluster ready only when the server behind the cluster Service presents a "+
		"certificate of the cluster's authority with the cluster's name", func() {
		e := newEtcd(ctx, namespace)
		node, _ := waitForNode(ctx, namespace)
		authority := authorityOf(ctx, e)
		cluster := getClusterAddress(ctx, e)
		trusted := systemAuthority.issue(svc(e.Name))
		expectTrustedBySystem(trusted, svc(e.Name))

		// The first certificate is presented before the fake cluster answers, so that no request to the cluster is
		// accepted until the test presents the right certificate. The cluster answers as healthy, and lists the
		// one member, which answers.
		etcdCluster.Present(cluster, authority.issue(svc(node.Name)))
		members := &fakeMembers{clusterAddress: cluster, clusterHealthy: true, list: listing(node.Name)}
		members.answer()

		By("refusing a certificate with the name of a member only")
		refusedTwice(etcdMethodHealth, cluster, authority.issue(svc(node.Name)))
		notReadyThroughTheCluster(e)

		By("refusing a certificate with the cluster's name from another authority")
		refusedTwice(etcdMethodHealth, cluster, newOtherAuthority().issue(svc(e.Name)))
		notReadyThroughTheCluster(e)

		By("refusing a certificate with the cluster's name from an authority the operating system trusts")
		refusedTwice(etcdMethodHealth, cluster, trusted)
		notReadyThroughTheCluster(e)

		By("accepting the cluster's name from the cluster's authority")
		etcdCluster.Present(cluster, authority.issue(svc(e.Name)))
		Eventually(etcdStatus(ctx, e), timeout, interval).Should(SatisfyAll(
			haveReady(corev1.ConditionTrue),
			haveMembersHealthy(corev1.ConditionTrue, BeEmpty()),
		))
		for _, method := range []string{etcdMethodHealth, etcdMethodMemberList} {
			calls := etcdCluster.CallsTo(method, cluster)
			Expect(calls[len(calls)-1].Refused).NotTo(HaveOccurred())
		}

		// The prober reads the member list only after the health check has succeeded, so the server above never
		// refused a member list. The configuration with which the operator read it is tried against the same
		// certificates instead.
		By("reading the member list only from a server with the cluster's name from the cluster's authority")
		calls := etcdCluster.CallsTo(etcdMethodMemberList, cluster)
		memberList := calls[len(calls)-1].TLSConfig
		Expect(handshake(memberList, authority.issue(svc(node.Name)))).To(MatchError(ContainSubstring("x509")))
		Expect(handshake(memberList, newOtherAuthority().issue(svc(e.Name)))).To(MatchError(ContainSubstring("x509")))
		Expect(handshake(memberList, trusted)).To(MatchError(ContainSubstring("x509")))
		Expect(handshake(memberList, authority.issue(svc(e.Name)))).To(Succeed())
	})

	// membersHealthyOfOneMember creates an Etcd object of one member, which its cluster lists and which answers a
	// status request once the operator accepts its certificate. The cluster is never healthy as a whole, so that it
	// is never ready and the operator runs this one member throughout. It returns the Etcd object, the name of the
	// member, and the client URL at which the operator asks the member for its status.
	membersHealthyOfOneMember := func() (*kubernetesimalv1alpha1.Etcd, string, string) {
		e := newEtcd(ctx, namespace)
		node, _ := waitForNode(ctx, namespace)
		members := &fakeMembers{clusterAddress: getClusterAddress(ctx, e), list: listing(node.Name)}
		members.answer()
		return e, node.Name, memberURL(node.Name)
	}

	// healthyWith makes a member present a certificate, and checks that the condition MembersHealthy becomes True.
	healthyWith := func(e *kubernetesimalv1alpha1.Etcd, url string, certificate tls.Certificate) {
		etcdCluster.Present(url, certificate)
		EventuallyWithOffset(1, etcdStatus(ctx, e), timeout, interval).
			Should(haveMembersHealthy(corev1.ConditionTrue, BeEmpty()))
		calls := etcdCluster.CallsTo(etcdMethodMemberStatus, url)
		ExpectWithOffset(1, calls[len(calls)-1].Refused).NotTo(HaveOccurred())
	}

	// unhealthyWith makes a member present a certificate, and checks that the operator refuses it and that the
	// condition MembersHealthy becomes False with a message that names the member.
	unhealthyWith := func(e *kubernetesimalv1alpha1.Etcd, member, url string, certificate tls.Certificate) {
		refusedTwice(etcdMethodMemberStatus, url, certificate)
		EventuallyWithOffset(1, etcdStatus(ctx, e), timeout, interval).
			Should(haveMembersHealthy(corev1.ConditionFalse, ContainSubstring(fmt.Sprintf("%q", member))))
	}

	It("[ETCD-018] makes the members healthy only when each presents a certificate of the cluster's authority with "+
		"its own name", func() {
		e, member, url := membersHealthyOfOneMember()
		authority := authorityOf(ctx, e)
		own := authority.issue(svc(e.Name), svc(member))

		By("accepting its own certificate from the cluster's authority")
		healthyWith(e, url, own)

		By("refusing the certificate of another member")
		unhealthyWith(e, member, url, authority.issue(svc(e.Name), svc(e.Name+"-other")))
		healthyWith(e, url, own)

		By("refusing a certificate with the name of the cluster only")
		unhealthyWith(e, member, url, authority.issue(svc(e.Name)))
		healthyWith(e, url, own)

		By("refusing a certificate with its name from another authority")
		unhealthyWith(e, member, url, newOtherAuthority().issue(svc(e.Name), svc(member)))
		healthyWith(e, url, own)
	})

	It("[ETCD-018] [ETCD-019] does not make the members healthy when a member's certificate is of an authority the "+
		"operating system trusts", func() {
		e, member, url := membersHealthyOfOneMember()
		trusted := systemAuthority.issue(svc(e.Name), svc(member))
		expectTrustedBySystem(trusted, svc(member))

		unhealthyWith(e, member, url, trusted)

		By("accepting the same names from the cluster's authority")
		healthyWith(e, url, authorityOf(ctx, e).issue(svc(e.Name), svc(member)))
	})
})
