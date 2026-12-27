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

package rotation

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// These tests claim ETCD-190 for the certificates of members, ETCD-193, ETCD-194 as far as envtest can show it,
// ETCD-197, ETCD-198 for members, and the revised ETCD-146 of docs/specs/etcd/spec.md, step 2 of #505.
//
// A test that needs certificates to become due builds its cluster with the default validity of 365 days, under which
// nothing becomes due, and then restarts the operator with a validity of one minute. Every certificate of 365 days is
// due then, since it ends more than one validity from now (the term "due"), so the operator replaces it at once, and
// the certificates that it issues instead become due 40 seconds later. That the members present the new certificates
// is shown by the end-to-end test of ETCD-193, since the fake etcd of envtest reads no files.

// memberRotationWithin is the time within which ETCD-193 says that the certificates of a member are replaced once
// they are due. A test allows a few seconds more for its own polling.
const memberRotationWithin = time.Minute

// memberCertificateKeys are the keys of the Secret member-tls-<member> that a replacement changes, which are also the
// names of the files that it writes in /etc/etcd/pki (ETCD-193).
var memberCertificateKeys = []string{"server.crt", "server.key", "peer.crt", "peer.key"}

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

// rotationOf reads the script of a command that replaced the certificates of a member.
func rotationOf(call harness.CommandCall) *setupscript.Rotation {
	rotation, err := setupscript.ParseRotation(call.Stdin)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return rotation
}

// secretData returns the data of the Secret member-tls-<member> of a member.
func secretData(ctx context.Context, namespace, member string) map[string][]byte {
	secret, err := memberTLS(ctx, namespace, member)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return secret.Data
}

// sameCertificates reports whether two sets of the certificates of a member hold the same certificates and keys.
func sameCertificates(a, b map[string][]byte) bool {
	for _, key := range memberCertificateKeys {
		if !bytes.Equal(a[key], b[key]) {
			return false
		}
	}
	return true
}

// filesOf returns the certificates and keys that a script that replaced the certificates of a member wrote, by the
// keys of the Secret member-tls-<member>.
func filesOf(rotation *setupscript.Rotation) map[string][]byte {
	files := map[string][]byte{}
	for name, file := range rotation.Files {
		files[name] = file.Content
	}
	return files
}

// expectMemberCertificates checks that a Secret member-tls-<member> holds a serving and a peer certificate of the
// authority for a member at an address, with their private keys, as ETCD-132 and ETCD-133 say, and returns them.
func expectMemberCertificates(
	data map[string][]byte,
	authority *x509.Certificate,
	e *kubernetesimalv1alpha1.Etcd,
	member, address string,
) (*x509.Certificate, *x509.Certificate) {
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	server := parseCertificate(data["server.crt"])
	for _, name := range []string{
		fmt.Sprintf("%s.%s.svc", e.Name, e.Namespace),
		fmt.Sprintf("%s.%s.svc", member, e.Namespace),
	} {
		_, err := server.Verify(x509.VerifyOptions{
			Roots: roots, DNSName: name, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		})
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the serving certificate of %s under %s", member, name)
	}
	_, err := tls.X509KeyPair(data["server.crt"], data["server.key"])
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the private key of the serving certificate of %s", member)

	peer := parseCertificate(data["peer.crt"])
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		for _, name := range []string{fmt.Sprintf("%s.%s.svc", member, e.Namespace), address} {
			_, err := peer.Verify(x509.VerifyOptions{Roots: roots, DNSName: name, KeyUsages: []x509.ExtKeyUsage{usage}})
			ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the peer certificate of %s under %s for %v", member, name,
				usage)
		}
	}
	ExpectWithOffset(1, peer.IPAddresses).To(ConsistOf(WithTransform(net.IP.String, Equal(address))))
	_, err = tls.X509KeyPair(data["peer.crt"], data["peer.key"])
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the private key of the peer certificate of %s", member)
	return server, peer
}

// readySampler records the lowest number of ready replicas of an Etcd object that it sees, every second, until it is
// stopped.
type readySampler struct {
	mu     sync.Mutex
	lowest int32
	stop   chan struct{}
	done   chan struct{}
}

func sampleReady(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *readySampler {
	s := &readySampler{lowest: -1, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer GinkgoRecover()
		defer close(s.done)
		for {
			if status, err := harness.EtcdStatus(ctx, e)(); err == nil {
				s.mu.Lock()
				if s.lowest < 0 || status.ReadyReplicas < s.lowest {
					s.lowest = status.ReadyReplicas
				}
				s.mu.Unlock()
			}
			select {
			case <-s.stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	return s
}

// Stop stops the sampler, and returns the lowest number of ready replicas that it saw.
func (s *readySampler) Stop() int32 {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lowest
}

// secretHistory records every set of certificates that the Secrets member-tls-<member> of some members hold, every
// half second, until it is stopped.
type secretHistory struct {
	mu   sync.Mutex
	seen map[string][]map[string][]byte
	stop chan struct{}
	done chan struct{}
}

func recordSecrets(ctx context.Context, namespace string, members []string) *secretHistory {
	h := &secretHistory{seen: map[string][]map[string][]byte{}, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer GinkgoRecover()
		defer close(h.done)
		for {
			for _, member := range members {
				if secret, err := memberTLS(ctx, namespace, member)(); err == nil && !h.held(member, secret.Data) {
					h.mu.Lock()
					h.seen[member] = append(h.seen[member], secret.Data)
					h.mu.Unlock()
				}
			}
			select {
			case <-h.stop:
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}()
	return h
}

// held reports whether the Secret of a member was seen to hold some certificates.
func (h *secretHistory) held(member string, data map[string][]byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, seen := range h.seen[member] {
		if sameCertificates(seen, data) {
			return true
		}
	}
	return false
}

// Stop stops the recording. It may be called more than once.
func (h *secretHistory) Stop() {
	select {
	case <-h.stop:
	default:
		close(h.stop)
	}
	<-h.done
}

// etcdMembershipCalls returns how many requests to add, promote, or remove a member the operator has made to the
// cluster at an address, which is where it makes them.
func etcdMembershipCalls(cluster string) int {
	count := 0
	for _, method := range []string{
		harness.EtcdMethodAddLearner, harness.EtcdMethodPromote, harness.EtcdMethodMemberRemove,
	} {
		count += len(harness.EtcdCluster.CallsTo(method, cluster))
	}
	return count
}

var _ = Describe("Rotating the certificates of etcd members", func() {
	var (
		ctx       context.Context
		namespace string
		restarted bool
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		restarted = false
	})

	AfterEach(func() {
		harness.ResetFakes()
		if restarted {
			harness.RestartManagerWithValidity(0)
		}
	})

	restartWithValidity := func(validity time.Duration) time.Time {
		restarted = true
		harness.RestartManagerWithValidity(validity)
		return time.Now()
	}

	// waitForRotationOtherThan waits until the operator has run a script that replaces the certificates of a member
	// with certificates other than every one of seen, and returns the first such script.
	// offset is the number of calls between the test and this function.
	waitForRotationOtherThan := func(offset int, m *harness.MemberModel, member string, within time.Duration,
		seen ...map[string][]byte,
	) (harness.CommandCall, *setupscript.Rotation) {
		var call harness.CommandCall
		var rotation *setupscript.Rotation
		EventuallyWithOffset(offset, func() error {
		calls:
			for _, c := range m.RotationsOf(member) {
				r, err := setupscript.ParseRotation(c.Stdin)
				if err != nil {
					return err
				}
				for _, old := range seen {
					if sameCertificates(filesOf(r), old) {
						continue calls
					}
				}
				call, rotation = c, r
				return nil
			}
			return fmt.Errorf("no new certificates were installed in %s", member)
		}, within, harness.Interval).Should(Succeed())
		return call, rotation
	}

	// waitForRotation waits until the operator has run a script that replaces the certificates of a member with
	// other certificates than old, and returns the first such script.
	waitForRotation := func(m *harness.MemberModel, member string, old map[string][]byte, within time.Duration) (
		harness.CommandCall, *setupscript.Rotation,
	) {
		return waitForRotationOtherThan(2, m, member, within, old)
	}

	// expectMemberValidity creates an Etcd object of one member and checks the times of the certificates of the
	// member, for the validity that the operator runs with.
	expectMemberValidity := func(validity time.Duration) {
		before := time.Now()
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		// The first member may be being replaced, and its Secret deleted, while the cluster has settled at one member.
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		after := time.Now()
		member := m.Members()[0]
		data := secretData(ctx, namespace, member)
		for _, key := range []string{"server.crt", "peer.crt"} {
			By("checking " + key)
			expectIssuedWithin(parseCertificate(data[key]), before, after, validity)
		}
	}

	It("[ETCD-190] gives the certificates of a member a validity from five minutes before they are issued until "+
		"365 days after, by default", func() {
		expectMemberValidity(defaultValidity)
	})

	It("[ETCD-190] gives the certificates of a member a validity from five minutes before they are issued until the "+
		"validity that the operator is given after", func() {
		restartWithValidity(time.Hour)
		expectMemberValidity(time.Hour)
	})

	It("[ETCD-193] [ETCD-194] replaces the certificates of every member within one minute after they become due, "+
		"in its Secret and in its virtual machine, without changing the members", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		// The first member is replaced once after the cluster becomes ready (ETCD-065). That replacement is not the
		// rotation's doing, and the spec checks that the rotation changes no member, so it waits until it is over.
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		members := m.Members()
		Expect(members).To(HaveLen(3))
		authority := authorityOf(ctx, e).Certificate
		old := map[string]map[string][]byte{}
		for _, member := range members {
			old[member] = secretData(ctx, namespace, member)
		}
		uids, err := uidsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		setups := map[string]int{}
		for _, member := range members {
			setups[member] = len(m.SetupsOf(member))
		}
		cluster := harness.GetClusterAddress(ctx, e)
		membershipCalls := etcdMembershipCalls(cluster)
		ready := sampleReady(ctx, e)
		history := recordSecrets(ctx, namespace, members)
		DeferCleanup(history.Stop)
		firstInstalled := map[string]map[string][]byte{}

		By("restarting the operator with a validity of one minute, under which every certificate is due")
		const validity = time.Minute
		dueAt := restartWithValidity(validity)

		for _, member := range members {
			By("waiting for the new certificates of " + member)
			call, rotation := waitForRotation(m, member, old[member], memberRotationWithin+10*time.Second)
			Expect(call.At).To(BeTemporally("<=", dueAt.Add(memberRotationWithin)))
			Expect(call.User).To(Equal(harness.LoginUser), "the certificates were installed as another user")
			Expect(call.Command).To(Equal(harness.SetupCommand))
			installed := filesOf(rotation)
			firstInstalled[member] = installed

			By("checking that the Secret held them first, and that they are for the member, with new keys")
			current := secretData(ctx, namespace, member)
			node, err := harness.GetNodeOf(ctx, namespace, member)
			Expect(err).NotTo(HaveOccurred())
			Expect(current["ca.crt"]).To(Equal(old[member]["ca.crt"]))
			address := harness.AddressOf(virtualMachineOf(ctx, namespace, node.Name))
			server, peer := expectMemberCertificates(installed, authority, e, member, address)
			for _, certificate := range []*x509.Certificate{server, peer} {
				Expect(certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(backdate + validity))
			}
			oldServer, oldPeer := parseCertificate(old[member]["server.crt"]), parseCertificate(old[member]["peer.crt"])
			Expect(server.PublicKey).NotTo(Equal(oldServer.PublicKey), "the serving key was not replaced")
			Expect(peer.PublicKey).NotTo(Equal(oldPeer.PublicKey), "the peer key was not replaced")
			// The recorder polls every half second, so the Secret may have been written and the files installed since
			// its last look. Give it a few polls; a later certificate would not match the installed files.
			Eventually(func() bool { return history.held(member, installed) }).WithTimeout(5*time.Second).
				WithPolling(100*time.Millisecond).Should(BeTrue(), "the Secret never held the installed certificates")
		}

		By("waiting for the replaced certificates of one member to become due and to be replaced again")
		member := members[0]
		// The second replacement is the first script that installs neither the old certificates nor those of the first
		// replacement, which on a slow run may have happened by now already.
		first := firstInstalled[member]
		secondDueAt := parseCertificate(first["server.crt"]).NotAfter.Add(-validity / 3)
		call, _ := waitForRotationOtherThan(1, m, member, untilWithin(secondDueAt, memberRotationWithin+10*time.Second),
			old[member], first)
		Expect(call.At).To(BeTemporally("<=", secondDueAt.Add(memberRotationWithin)))

		By("checking that nothing else changed (ETCD-194)")
		Expect(ready.Stop()).To(Equal(int32(3)), "a ready member stopped being ready")
		Expect(etcdMembershipCalls(cluster)).To(Equal(membershipCalls), "a member was added, promoted, or removed")
		for _, member := range members {
			Expect(m.SetupsOf(member)).To(HaveLen(setups[member]), "%s was set up again", member)
		}
		after, err := uidsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(Equal(uids), "a member or a virtual machine was created again")
		Expect(m.Members()).To(ConsistOf(members))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-193] installs the new certificates with a script that writes exactly the four files with their modes, "+
		"and writes nothing when one of them is missing", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		// A first member that is being replaced gets no new certificates (ETCD-198).
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		member := m.Members()[0]
		old := secretData(ctx, namespace, member)
		restartWithValidity(time.Minute)
		call, rotation := waitForRotation(m, member, old, memberRotationWithin+10*time.Second)
		Expect(rotation.Order).To(Equal([]string{"server.key", "server.crt", "peer.key", "peer.crt"}))

		// prepare makes a guest with the files that the setup wrote, the old certificates, except one.
		prepare := func(without string) *setupscript.Guest {
			guest, err := setupscript.NewGuest(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			Expect(os.MkdirAll(guest.Path("/etc/etcd/pki"), 0o750)).To(Succeed())
			for _, key := range append([]string{"ca.crt"}, memberCertificateKeys...) {
				if key == without {
					continue
				}
				Expect(os.WriteFile(guest.Path("/etc/etcd/pki/"+key), old[key], 0o600)).To(Succeed())
			}
			return guest
		}

		By("running the script under a temporary root")
		guest := prepare("")
		out, err := guest.Run(call.Stdin)
		Expect(err).NotTo(HaveOccurred(), "the script failed:\n%s", out)
		entries, err := os.ReadDir(guest.Path("/etc/etcd/pki"))
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		Expect(names).To(ConsistOf("ca.crt", "server.crt", "server.key", "peer.crt", "peer.key"),
			"the script left a file behind")
		installed := filesOf(rotation)
		for _, key := range memberCertificateKeys {
			path := guest.Path("/etc/etcd/pki/" + key)
			content, err := os.ReadFile(guest.Path("/etc/etcd/pki/" + key))
			Expect(err).NotTo(HaveOccurred())
			Expect(content).To(Equal(installed[key]), key)
			mode := os.FileMode(0o644)
			if filepath.Ext(key) == ".key" {
				mode = 0o600
			}
			Expect(modeOf(path)).To(Equal(mode), key)
		}
		ca, err := os.ReadFile(guest.Path("/etc/etcd/pki/ca.crt"))
		Expect(err).NotTo(HaveOccurred())
		Expect(ca).To(Equal(old["ca.crt"]), "the script changed the certificate of the authority")
		// Nothing restarts etcd (ETCD-194).
		Expect(guest.Calls("systemctl")).To(BeEmpty())

		By("running the script where peer.key is missing")
		guest = prepare("peer.key")
		out, err = guest.Run(call.Stdin)
		var exitErr interface{ ExitCode() int }
		Expect(errors.As(err, &exitErr)).To(BeTrue(), "the script did not fail:\n%s", out)
		Expect(exitErr.ExitCode()).To(Equal(3))
		for _, key := range []string{"server.crt", "server.key", "peer.crt"} {
			content, err := os.ReadFile(guest.Path("/etc/etcd/pki/" + key))
			Expect(err).NotTo(HaveOccurred())
			Expect(content).To(Equal(old[key]), "the script wrote %s before it failed", key)
		}
	})

	It("[ETCD-146] gives a member the private keys of its new certificates only on the standard input", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		// A first member that is being replaced gets no new certificates (ETCD-198).
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))
		old := map[string]map[string][]byte{}
		for _, member := range m.Members() {
			old[member] = secretData(ctx, namespace, member)
		}
		restartWithValidity(time.Minute)
		for _, member := range m.Members() {
			_, rotation := waitForRotation(m, member, old[member], memberRotationWithin+10*time.Second)
			installed := filesOf(rotation)
			for _, call := range m.RotationsOf(member) {
				Expect(call.Command).NotTo(ContainSubstring("-----BEGIN"), "a command holds a PEM block")
				for _, key := range []string{"server.key", "peer.key"} {
					for _, form := range privateKeyForms(installed[key]) {
						Expect(call.Command).NotTo(ContainSubstring(form))
					}
				}
			}
			found := false
			for _, call := range m.RotationsOf(member) {
				if bytes.Contains(call.Stdin, []byte(base64.StdEncoding.EncodeToString(installed["server.key"])[:60])) &&
					bytes.Contains(call.Stdin, []byte(base64.StdEncoding.EncodeToString(installed["peer.key"])[:60])) {
					found = true
				}
			}
			Expect(found).To(BeTrue(), "the new private keys of %s did not reach it on the standard input", member)
		}
	})

	It("[ETCD-193] keeps the new certificates in the Secret when installing them fails, and installs them again",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			// A first member that is being replaced gets no new certificates (ETCD-198).
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			member := m.Members()[1]
			old := secretData(ctx, namespace, member)
			m.Set(func(m *harness.MemberModel) { m.FailRotations[member] = 1 })
			restartWithValidity(time.Minute)

			failed, rotation := waitForRotation(m, member, old, memberRotationWithin+10*time.Second)
			Expect(m.RotationsOf(member)[0].At).To(Equal(failed.At), "the first installation was not the one that failed")
			installed := filesOf(rotation)

			By("checking that the Secret keeps the certificates that could not be installed")
			Eventually(func() map[string][]byte { return secretData(ctx, namespace, member) },
				harness.Timeout, harness.Interval).Should(Satisfy(func(data map[string][]byte) bool {
				return sameCertificates(data, installed)
			}))

			By("waiting for the same certificates to be installed again")
			Eventually(func() int {
				count := 0
				for _, call := range m.RotationsOf(member) {
					if sameCertificates(filesOf(rotationOf(call)), installed) {
						count++
					}
				}
				return count
			}, memberRotationWithin, harness.Interval).Should(BeNumerically(">=", 2))
		})

	It("[ETCD-193] creates the Secret of an etcdadm member whose certificate is due, and installs the certificates "+
		"in it as the user of the member", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		members := m.Members()
		authority := authorityOf(ctx, e)
		due := members[0]
		presented := map[string]string{}
		for _, member := range members {
			address := peerServiceAddressOf(ctx, namespace, member)
			presented[member] = net.JoinHostPort(address, "2379")
			// etcdadm issued the certificates of a member for one year. Those of one member have 30 days left, and
			// are due; those of the others have 300, and are not.
			notAfter := time.Now().Add(300 * day)
			if member == due {
				notAfter = time.Now().Add(30 * day)
			}
			harness.EtcdCluster.Present(presented[member], authority.IssueValid(
				notAfter.Add(-defaultValidity), notAfter, fmt.Sprintf("%s.%s.svc", member, namespace)))
		}
		counts := upgradeFromEtcdadm(ctx, namespace, m)

		By("waiting for the Secret of the member whose certificate is due")
		var secret *corev1.Secret
		Eventually(func() (err error) {
			secret, err = memberTLS(ctx, namespace, due)()
			return err
		}, memberRotationWithin+10*time.Second, harness.Interval).Should(Succeed())
		node, err := harness.GetNodeOf(ctx, namespace, due)
		Expect(err).NotTo(HaveOccurred())
		Expect(metav1.IsControlledBy(secret, node)).To(BeTrue(), "the EtcdNode does not own the Secret")
		Expect(secret.Data["ca.crt"]).To(Equal(authority.CertificatePEM()))
		address := harness.AddressOf(virtualMachineOf(ctx, namespace, due))
		expectMemberCertificates(secret.Data, authority.Certificate, e, due, address)

		By("waiting for the certificates to be installed as the user of an earlier member")
		call, rotation := waitForRotation(m, due, nil, memberRotationWithin+10*time.Second)
		Expect(call.User).To(Equal(harness.EarlierLoginUser))
		Expect(sameCertificates(filesOf(rotation), secret.Data)).To(BeTrue())

		By("checking that nothing was run in, or created for, the members whose certificates are not due")
		Consistently(func() error {
			for _, member := range members[1:] {
				if calls := m.CallsOf(member)[counts[member]:]; len(calls) > 0 {
					return fmt.Errorf("the operator ran %v on %s", harness.Commands(calls), member)
				}
				if _, err := memberTLS(ctx, namespace, member)(); !apierrors.IsNotFound(err) {
					return fmt.Errorf("the operator made a Secret member-tls for %s: %w", member, err)
				}
			}
			return nil
		}, 10*time.Second, harness.Interval).Should(Succeed())
		for _, member := range members[1:] {
			Expect(harness.EtcdCluster.CallsTo(harness.EtcdMethodServingCertificate, presented[member])).
				NotTo(BeEmpty(), "the operator did not read the certificate of %s", member)
		}
	})

	It("[ETCD-193] installs the certificates of an etcdadm member again when installing them the first time fails",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			members := m.Members()
			authority := authorityOf(ctx, e)
			due := members[0]
			for _, member := range members {
				// etcdadm issued the certificates for one year. Those of one member have 30 days left, and are due.
				notAfter := time.Now().Add(300 * day)
				if member == due {
					notAfter = time.Now().Add(30 * day)
				}
				harness.EtcdCluster.Present(net.JoinHostPort(peerServiceAddressOf(ctx, namespace, member), "2379"),
					authority.IssueValid(notAfter.Add(-defaultValidity), notAfter,
						fmt.Sprintf("%s.%s.svc", member, namespace)))
			}
			m.Set(func(m *harness.MemberModel) { m.FailRotations[due] = 1 })
			upgradeFromEtcdadm(ctx, namespace, m)

			By("waiting for the first installation, which fails")
			failed, rotation := waitForRotation(m, due, nil, memberRotationWithin+10*time.Second)
			Expect(m.RotationsOf(due)[0].At).To(Equal(failed.At), "the first installation was not the one that failed")
			installed := filesOf(rotation)
			secret, err := memberTLS(ctx, namespace, due)()
			Expect(err).NotTo(HaveOccurred())
			Expect(sameCertificates(secret.Data, installed)).To(BeTrue(), "the Secret does not hold what was installed")

			By("waiting for the same certificates to be installed again")
			Eventually(func() int {
				count := 0
				for _, call := range m.RotationsOf(due) {
					if sameCertificates(filesOf(rotationOf(call)), installed) {
						count++
					}
				}
				return count
			}, memberRotationWithin, harness.Interval).Should(BeNumerically(">=", 2))
		})

	It("[ETCD-197] issues the certificates of a member again before it sets the member up, when they are due",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
			node, _ := harness.WaitForNode(ctx, namespace)
			member := node.Name
			Eventually(func() []harness.CommandCall { return m.SetupsOf(member) },
				harness.Timeout, harness.Interval).ShouldNot(BeEmpty(), "the member was not tried to be set up")
			old := secretData(ctx, namespace, member)

			By("restarting the operator with a validity of one minute, under which the certificates are due")
			const validity = time.Minute
			restartedAt := restartWithValidity(validity)
			m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

			var after []harness.CommandCall
			for _, call := range m.SetupsOf(member) {
				if call.At.After(restartedAt) {
					after = append(after, call)
				}
			}
			Expect(after).NotTo(BeEmpty())
			for _, call := range after {
				_, script, err := harness.ParseSetup(call.Stdin)
				Expect(err).NotTo(HaveOccurred())
				for _, path := range []string{"/etc/etcd/pki/server.crt", "/etc/etcd/pki/peer.crt"} {
					content := script.Files[path].Content
					Expect(content).NotTo(Equal(old[filepath.Base(path)]), "%s was set up with due certificates", path)
					certificate := parseCertificate(content)
					Expect(certificate.NotAfter.Sub(call.At)).To(SatisfyAll(
						BeNumerically(">=", validity/3), BeNumerically("<=", validity)),
						"%s was due when the member was set up with it", path)
				}
			}
		})

	It("[ETCD-197] issues the certificates of a member that comes back again before it sets the member up, when "+
		"they are due", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", ""))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		member := m.Members()[1]
		old := secretData(ctx, namespace, member)
		setUp := len(m.SetupsOf(member))

		By("deleting the virtual machine of " + member + ", which comes back at its address, and failing its setup")
		vmi := virtualMachineOf(ctx, namespace, member)
		// At the same address, its certificates are issued again only because they are due (ETCD-175).
		harness.KubeVirt.ReuseAddress(namespace, member, harness.AddressOf(vmi))
		m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
		m.MachineGone(member)
		Expect(harness.K8sClient.Delete(ctx, vmi)).To(Succeed())
		Eventually(func() int { return len(m.SetupsOf(member)) }, harness.Timeout, harness.Interval).
			Should(BeNumerically(">", setUp), "the member was not tried to be set up again")

		By("restarting the operator with a validity of one minute, under which the certificates are due")
		const validity = time.Minute
		restartedAt := restartWithValidity(validity)
		m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
		m.Drive(harness.AnyMember, func() error {
			node, err := harness.GetNodeOf(ctx, namespace, member)
			if err != nil {
				return err
			}
			current := virtualMachineOf(ctx, namespace, member)
			if current.UID == vmi.UID || node.Status.ProvisionedVirtualMachineInstanceUID != current.UID {
				return fmt.Errorf("%s has not come back yet", member)
			}
			return harness.SettledAt(ctx, m, e, 3, "3.5.1")()
		})

		var after []harness.CommandCall
		for _, call := range m.SetupsOf(member) {
			if call.At.After(restartedAt) {
				after = append(after, call)
			}
		}
		Expect(after).NotTo(BeEmpty())
		for _, call := range after {
			_, script, err := harness.ParseSetup(call.Stdin)
			Expect(err).NotTo(HaveOccurred())
			Expect(script.ExpectData).To(BeTrue(), "the member was not set up as one that comes back")
			for _, path := range []string{"/etc/etcd/pki/server.crt", "/etc/etcd/pki/peer.crt"} {
				content := script.Files[path].Content
				Expect(content).NotTo(Equal(old[filepath.Base(path)]), "%s came back with due certificates", path)
				Expect(parseCertificate(content).NotAfter.Sub(call.At)).To(SatisfyAll(
					BeNumerically(">=", validity/3), BeNumerically("<=", validity)),
					"%s was due when the member came back with it", path)
			}
		}
	})

	Describe("a member whose certificates are not replaced", func() {
		// expectNoRotation checks for a while that the operator neither changes the Secret of a member nor runs a
		// script that replaces its certificates.
		expectNoRotation := func(m *harness.MemberModel, old map[string]map[string][]byte, d time.Duration) {
			rotations := map[string]int{}
			for member := range old {
				rotations[member] = len(m.RotationsOf(member))
			}
			ConsistentlyWithOffset(1, func() error {
				for member := range old {
					if calls := m.RotationsOf(member); len(calls) > rotations[member] {
						return fmt.Errorf("the certificates of %s were installed", member)
					}
					secret, err := memberTLS(ctx, namespace, member)()
					if err != nil {
						return err
					}
					if !sameCertificates(secret.Data, old[member]) {
						return fmt.Errorf("the Secret of %s changed", member)
					}
				}
				return nil
			}, d, harness.Interval).Should(Succeed())
		}

		It("[ETCD-198] gets no script that replaces its certificates while it is not set up", func() {
			_, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
			node, _ := harness.WaitForNode(ctx, namespace)
			Eventually(func() []harness.CommandCall { return m.SetupsOf(node.Name) },
				harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
			restartWithValidity(time.Minute)
			// A member that is not set up gets new certificates when it is set up (ETCD-197), so only the script is
			// checked for.
			Consistently(func() []harness.CommandCall { return m.RotationsOf(node.Name) },
				memberRotationWithin/2, harness.Interval).Should(BeEmpty())
		})

		It("[ETCD-198] is not replaced while the member is being removed", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			old := map[string]map[string][]byte{}
			for _, member := range m.Members() {
				old[member] = secretData(ctx, namespace, member)
			}

			By("removing a member that the cluster does not let go")
			m.Set(func(m *harness.MemberModel) { m.RefuseRemovals = 1 << 30 })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			var removed string
			Eventually(func() error {
				for _, node := range harness.ListEtcdNodes(ctx, namespace) {
					if node.DeletionTimestamp != nil {
						removed = node.Name
						return nil
					}
				}
				return errors.New("no member is being removed")
			}, harness.Timeout, harness.Interval).Should(Succeed())

			restartWithValidity(time.Minute)
			for member := range old {
				if member != removed {
					waitForRotation(m, member, old[member], memberRotationWithin+10*time.Second)
				}
			}
			expectNoRotation(m, map[string]map[string][]byte{removed: old[removed]}, 10*time.Second)
			node, err := harness.GetNodeOf(ctx, namespace, removed)
			Expect(err).NotTo(HaveOccurred())
			Expect(node.DeletionTimestamp).NotTo(BeNil(), "the member is no longer being removed")
		})

		It("[ETCD-198] is not replaced while the virtual machine of a member without a data disk was created again "+
			"after it had started", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			old := map[string]map[string][]byte{}
			for _, member := range m.Members() {
				old[member] = secretData(ctx, namespace, member)
			}
			gone := m.Members()[0]

			By("deleting the virtual machine of " + gone)
			vmi := virtualMachineOf(ctx, namespace, gone)
			m.MachineGone(gone)
			Expect(harness.K8sClient.Delete(ctx, vmi)).To(Succeed())
			Eventually(func() (types.UID, error) {
				var current kubevirtv1.VirtualMachineInstance
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(vmi), &current)
				return current.UID, err
			}, harness.Timeout, harness.Interval).ShouldNot(Equal(vmi.UID))

			restartWithValidity(time.Minute)
			for member := range old {
				if member != gone {
					waitForRotation(m, member, old[member], memberRotationWithin+10*time.Second)
				}
			}
			expectNoRotation(m, map[string]map[string][]byte{gone: old[gone]}, 10*time.Second)
			Expect(m.SetupsOf(gone)).To(HaveLen(1), "the member was set up again")
		})

		It("[ETCD-198] is not replaced while the Etcd object is being deleted", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			old := map[string]map[string][]byte{}
			for _, member := range m.Members() {
				old[member] = secretData(ctx, namespace, member)
			}

			By("deleting the Etcd object, and holding its members")
			// The operator scales the EtcdNodeDeployment of an Etcd object that is being deleted to zero before its
			// members go, so a failing update of it keeps every member, not being deleted itself.
			harness.Writes.Fail(namespace, "EtcdNodeDeployment")
			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Eventually(func(g Gomega) {
				var current kubernetesimalv1alpha1.Etcd
				g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
				g.Expect(current.DeletionTimestamp).NotTo(BeNil())
			}, harness.Timeout, harness.Interval).Should(Succeed())

			restartWithValidity(time.Minute)
			expectNoRotation(m, old, memberRotationWithin/2)
			for _, node := range harness.ListEtcdNodes(ctx, namespace) {
				Expect(node.DeletionTimestamp).To(BeNil(), "the member %s is being deleted", node.Name)
			}
		})
	})
})
