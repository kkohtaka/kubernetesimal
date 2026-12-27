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

package certificates

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on the certificates of a member and on setting it up
// (ETCD-131 to ETCD-137 and ETCD-140 to ETCD-146), which the first pull request of #501 implements. The fake command
// runner receives the setup script on the standard input of the setup command, and the tests read what it says.

// memberTLSKeys are the keys of the Secret member-tls-<member>, by the files of /etc/etcd/pki that hold them.
var memberTLSKeys = map[string]string{
	"/etc/etcd/pki/ca.crt":     "ca.crt",
	"/etc/etcd/pki/server.crt": "server.crt",
	"/etc/etcd/pki/server.key": "server.key",
	"/etc/etcd/pki/peer.crt":   "peer.crt",
	"/etc/etcd/pki/peer.key":   "peer.key",
}

// setupScripts returns the setup scripts that the operator ran on the machine at an address, in order.
func setupScripts(address string) [][]byte {
	var scripts [][]byte
	for _, call := range harness.Machines.CallsTo(address) {
		if call.Command == harness.SetupCommand {
			scripts = append(scripts, call.Stdin)
		}
	}
	return scripts
}

// waitForSetup waits until the operator has run the setup script on the machine at an address, and returns the last
// one.
func waitForSetup(address string) []byte {
	var script []byte
	EventuallyWithOffset(1, func() int {
		scripts := setupScripts(address)
		if len(scripts) > 0 {
			script = scripts[len(scripts)-1]
		}
		return len(scripts)
	}, harness.Timeout, harness.Interval).Should(BeNumerically(">", 0), "the operator did not set up %s", address)
	return script
}

// certificatesOf returns every certificate of the Secrets of a namespace, by the name of the Secret and its key.
func certificatesOf(ctx context.Context, namespace string) map[string]*x509.Certificate {
	var secrets corev1.SecretList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace))).To(Succeed())
	certificates := map[string]*x509.Certificate{}
	for _, secret := range secrets.Items {
		for key, value := range secret.Data {
			block, _ := pem.Decode(value)
			if block == nil || block.Type != "CERTIFICATE" {
				continue
			}
			certificate, err := x509.ParseCertificate(block.Bytes)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			certificates[namespace+"/"+secret.Name+"/"+key] = certificate
		}
	}
	return certificates
}

// expectDistinctSerialNumbers checks the serial numbers of ETCD-135: positive, at most 20 octets long, not 2019, and
// distinct for distinct certificates. A certificate that is copied into another Secret, such as the certificate of
// the authority in the Secret of a member, is the same certificate.
func expectDistinctSerialNumbers(certificates map[string]*x509.Certificate) {
	seen := map[string]string{}
	for where, certificate := range certificates {
		serial := certificate.SerialNumber
		ExpectWithOffset(1, serial.Sign()).To(Equal(1), "the serial number of %s is not positive", where)
		ExpectWithOffset(1, len(serial.Bytes())).To(BeNumerically("<=", 20), "the serial number of %s is too long", where)
		ExpectWithOffset(1, serial.Cmp(big.NewInt(2019))).NotTo(BeZero(), "%s has the serial number 2019", where)
		if other, ok := seen[serial.String()]; ok {
			ExpectWithOffset(1, certificates[other].Raw).To(Equal(certificate.Raw),
				"%s and %s are different certificates with the serial number %s", where, other, serial)
			continue
		}
		seen[serial.String()] = where
	}
}

// virtualMachineOf returns the virtual machine of a member.
func virtualMachineOf(ctx context.Context, namespace, member string) *kubevirtv1.VirtualMachineInstance {
	var vmi kubevirtv1.VirtualMachineInstance
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: member}, &vmi)).
		To(Succeed())
	return &vmi
}

// moveVirtualMachine gives the virtual machine of a member another address, as a virtual machine gets when it is
// started again on another node.
func moveVirtualMachine(ctx context.Context, namespace, member, address string) {
	EventuallyWithOffset(1, func() error {
		vmi := virtualMachineOf(ctx, namespace, member)
		vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{
			{Name: "default", IP: address, IPs: []string{address}},
		}
		return harness.K8sClient.Update(ctx, vmi)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// privateKeyForms returns the forms in which a private key could be found: its PEM file, the PEM file in base64,
// and a line from the middle of the PEM file, which is the key's DER in base64.
func privateKeyForms(key []byte) []string {
	lines := strings.Split(strings.TrimSpace(string(key)), "\n")
	ExpectWithOffset(1, len(lines)).To(BeNumerically(">", 4))
	return []string{string(key), base64.StdEncoding.EncodeToString(key), lines[len(lines)/2]}
}

// issueWithSerial2019 returns a certificate authority, and certificates for a client and a peer that it issued, all
// with the serial number 2019, as v0.1.0 issued them.
func issueWithSerial2019(name string) (caCert, caKey, clientCert, clientKey, peerCert, peerKey []byte) {
	encode := func(der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}) }
	encodeKey := func(key *rsa.PrivateKey) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	}
	newKey := func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		return key
	}
	authorityKey := newKey()
	authority := &x509.Certificate{
		SerialNumber:          big.NewInt(2019),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, authority, authority, &authorityKey.PublicKey, authorityKey)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	authority, err = x509.ParseCertificate(der)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	caCert, caKey = encode(der), encodeKey(authorityKey)

	leaf := func(commonName string) ([]byte, []byte) {
		key := newKey()
		template := &x509.Certificate{
			SerialNumber: big.NewInt(2019),
			Subject:      pkix.Name{CommonName: commonName},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, template, authority, &key.PublicKey, authorityKey)
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		return encode(der), encodeKey(key)
	}
	clientCert, clientKey = leaf("client")
	peerCert, peerKey = leaf("peer")
	return caCert, caKey, clientCert, clientKey, peerCert, peerKey
}

var _ = Describe("The certificates of a member and setting it up", func() {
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

	It("[ETCD-131] [ETCD-132] [ETCD-133] issues the certificates of a member once it has an address, signed by the "+
		"authority, and sets the member up with them", func() {
		harness.KubeVirt.Hold(namespace)
		e := harness.NewEtcd(ctx, namespace)
		var node *kubernetesimalv1alpha1.EtcdNode
		Eventually(func() (err error) {
			var nodes kubernetesimalv1alpha1.EtcdNodeList
			if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
				return err
			}
			if len(nodes.Items) != 1 || nodes.Items[0].Status.VirtualMachineInstanceRef == nil {
				return fmt.Errorf("the member has no virtual machine yet")
			}
			node = &nodes.Items[0]
			return nil
		}, harness.Timeout, harness.Interval).Should(Succeed())

		By("holding back the address of the virtual machine")
		Consistently(func() bool {
			_, err := harness.MemberTLS(ctx, namespace, node.Name)()
			return apierrors.IsNotFound(err)
		}, 3*time.Second, harness.Interval).Should(BeTrue(), "the Secret exists before the member has an address")

		By("giving the virtual machine an address")
		Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
		var secret *corev1.Secret
		Eventually(func() (err error) {
			secret, err = harness.MemberTLS(ctx, namespace, node.Name)()
			return err
		}, harness.Timeout, harness.Interval).Should(Succeed())
		address := harness.AddressOf(virtualMachineOf(ctx, namespace, node.Name))
		Expect(address).NotTo(BeEmpty())

		authority := harness.AuthorityOf(ctx, e)
		Expect(secret.Data["ca.crt"]).To(Equal(pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: authority.Certificate.Raw,
		})))
		roots := x509.NewCertPool()
		roots.AddCert(authority.Certificate)

		By("verifying the serving certificate")
		server := harness.ParseCertificate(secret.Data["server.crt"])
		for _, name := range []string{
			fmt.Sprintf("%s.%s.svc", e.Name, namespace),
			fmt.Sprintf("%s.%s.svc", node.Name, namespace),
		} {
			_, err := server.Verify(x509.VerifyOptions{
				Roots: roots, DNSName: name, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			Expect(err).NotTo(HaveOccurred(), "the serving certificate under %s", name)
		}
		_, err := tls.X509KeyPair(secret.Data["server.crt"], secret.Data["server.key"])
		Expect(err).NotTo(HaveOccurred(), "the private key of the serving certificate")

		By("verifying the peer certificate")
		peer := harness.ParseCertificate(secret.Data["peer.crt"])
		for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
			for _, name := range []string{fmt.Sprintf("%s.%s.svc", node.Name, namespace), address} {
				_, err := peer.Verify(x509.VerifyOptions{
					Roots: roots, DNSName: name, KeyUsages: []x509.ExtKeyUsage{usage},
				})
				Expect(err).NotTo(HaveOccurred(), "the peer certificate under %s for %v", name, usage)
			}
		}
		Expect(peer.IPAddresses).To(ContainElement(WithTransform(net.IP.String, Equal(address))))
		_, err = tls.X509KeyPair(secret.Data["peer.crt"], secret.Data["peer.key"])
		Expect(err).NotTo(HaveOccurred(), "the private key of the peer certificate")

		By("reading the files that the member is set up with")
		_, serviceAddress := harness.WaitForNode(ctx, namespace)
		_, script, err := harness.ParseSetup(waitForSetup(serviceAddress))
		Expect(err).NotTo(HaveOccurred())
		for path, key := range memberTLSKeys {
			Expect(script.Files).To(HaveKeyWithValue(path, HaveField("Content", Equal(secret.Data[key]))), path)
		}
	})

	It("[ETCD-135] gives every certificate that it issues for two clusters a serial number of its own", func() {
		var all = map[string]*x509.Certificate{}
		for _, ns := range []string{namespace, harness.NewNamespace(ctx)} {
			e, m := harness.NewEtcdWithModel(ctx, ns, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
			for _, member := range m.Members() {
				Eventually(func() error { _, err := harness.MemberTLS(ctx, ns, member)(); return err },
					harness.Timeout, harness.Interval).Should(Succeed())
			}
			certificates := certificatesOf(ctx, ns)
			for _, name := range []string{"ca-" + e.Name, "api-client-" + e.Name, "peer-" + e.Name} {
				Expect(certificates).To(HaveKey(ns + "/" + name + "/" + corev1.TLSCertKey))
			}
			members := 0
			for where := range certificates {
				if strings.Contains(where, "/member-tls-") && !strings.HasSuffix(where, "/ca.crt") {
					members++
				}
			}
			Expect(members).To(BeNumerically(">=", 6), "the serving and peer certificates of three members")
			for where, certificate := range certificates {
				all[where] = certificate
			}
			harness.ResetFakes()
		}
		expectDistinctSerialNumbers(all)
	})

	It("[ETCD-135] issues certificates with serial numbers of their own for the members of a cluster whose "+
		"certificates have the serial number 2019", func() {
		harness.KubeVirt.Hold(namespace)
		e := harness.NewEtcd(ctx, namespace)
		caCert, caKey, clientCert, clientKey, peerCert, peerKey := issueWithSerial2019(e.Name)
		for name, data := range map[string][2][]byte{
			"ca-" + e.Name:         {caCert, caKey},
			"api-client-" + e.Name: {clientCert, clientKey},
			"peer-" + e.Name:       {peerCert, peerKey},
		} {
			Eventually(func() error {
				var secret corev1.Secret
				if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret); err != nil {
					return err
				}
				secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey] = data[0], data[1]
				return harness.K8sClient.Update(ctx, &secret)
			}, harness.Timeout, harness.Interval).Should(Succeed(), name)
		}
		Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
		node, _ := harness.WaitForNode(ctx, namespace)

		var secret *corev1.Secret
		Eventually(func() (err error) {
			secret, err = harness.MemberTLS(ctx, namespace, node.Name)()
			return err
		}, harness.Timeout, harness.Interval).Should(Succeed())
		Expect(secret.Data["ca.crt"]).To(Equal(caCert), "the member's certificates come from the old authority")
		server, peer := harness.ParseCertificate(secret.Data["server.crt"]), harness.ParseCertificate(secret.Data["peer.crt"])
		expectDistinctSerialNumbers(map[string]*x509.Certificate{"server.crt": server, "peer.crt": peer})
		Expect(server.SerialNumber).NotTo(Equal(peer.SerialNumber))
	})

	Describe("the Secret member-tls of a member", func() {
		It("[ETCD-136] stays as it is once the member is set up, through reconciliations, a restart of the "+
			"operator, and a new address of the virtual machine", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
			member := m.Members()[0]
			before, err := harness.MemberTLS(ctx, namespace, member)()
			Expect(err).NotTo(HaveOccurred())
			unchanged := func() (string, error) {
				secret, err := harness.MemberTLS(ctx, namespace, member)()
				if err != nil {
					return "", err
				}
				if !equalData(secret.Data, before.Data) {
					return "", fmt.Errorf("the Secret changed")
				}
				return secret.ResourceVersion, nil
			}

			By("reconciling the member again")
			node, err := harness.GetNodeOf(ctx, namespace, member)
			Expect(err).NotTo(HaveOccurred())
			Eventually(func() error {
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), node); err != nil {
					return err
				}
				metav1.SetMetaDataAnnotation(&node.ObjectMeta, "test/touch", time.Now().String())
				return harness.K8sClient.Update(ctx, node)
			}, harness.Timeout, harness.Interval).Should(Succeed())
			Consistently(unchanged, 2*time.Second, harness.Interval).Should(Equal(before.ResourceVersion))

			By("restarting the operator")
			harness.RestartManager()
			Consistently(unchanged, 3*time.Second, harness.Interval).Should(Equal(before.ResourceVersion))

			By("giving the virtual machine another address")
			moveVirtualMachine(ctx, namespace, member, "10.244.250.250")
			Consistently(unchanged, 6*time.Second, harness.Interval).Should(Equal(before.ResourceVersion))
		})

		It("[ETCD-136] gets certificates for the new address of a member that is not set up yet", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
			node, serviceAddress := harness.WaitForNode(ctx, namespace)
			Eventually(func() error { _, err := harness.MemberTLS(ctx, namespace, node.Name)(); return err },
				harness.Timeout, harness.Interval).Should(Succeed())
			waitForSetup(serviceAddress)

			moved := "10.244.250.251"
			moveVirtualMachine(ctx, namespace, node.Name, moved)
			Eventually(func() ([]string, error) {
				secret, err := harness.MemberTLS(ctx, namespace, node.Name)()
				if err != nil {
					return nil, err
				}
				var addresses []string
				for _, ip := range harness.ParseCertificate(secret.Data["peer.crt"]).IPAddresses {
					addresses = append(addresses, ip.String())
				}
				return addresses, nil
			}, harness.Timeout, harness.Interval).Should(Equal([]string{moved}))

			m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
			config, script, err := harness.ParseSetup(waitForSetup(serviceAddress))
			Expect(err).NotTo(HaveOccurred())
			Expect(config.InitialAdvertisePeerURLs).To(Equal("https://" + moved + ":2380"))
			peer := harness.ParseCertificate(script.Files["/etc/etcd/pki/peer.crt"].Content)
			Expect(peer.IPAddresses).To(ConsistOf(WithTransform(net.IP.String, Equal(moved))))
		})

		It("[ETCD-136] is deleted with the member", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
			member := m.Members()[0]
			Eventually(func() error { _, err := harness.MemberTLS(ctx, namespace, member)(); return err },
				harness.Timeout, harness.Interval).Should(Succeed())

			// A change of the version replaces the member.
			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
			m.Drive(harness.AnyMember, func() error {
				if _, err := harness.GetNodeOf(ctx, namespace, member); !apierrors.IsNotFound(err) {
					return fmt.Errorf("%s is not removed yet: %w", member, err)
				}
				return nil
			})
			Eventually(func() bool {
				_, err := harness.MemberTLS(ctx, namespace, member)()
				return apierrors.IsNotFound(err)
			}, harness.Timeout, harness.Interval).Should(BeTrue(), "the Secret of the removed member is left")
		})
	})

	It("[ETCD-137] gives a member neither the private key of the authority nor that of the client certificate", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		var forms []string
		for _, name := range []string{"ca-" + e.Name, "api-client-" + e.Name} {
			forms = append(forms, privateKeyForms(harness.GetSecret(ctx, namespace, name).Data[corev1.TLSPrivateKeyKey])...)
		}
		for _, member := range m.Members() {
			node, err := harness.GetNodeOf(ctx, namespace, member)
			Expect(err).NotTo(HaveOccurred())
			Expect(node.Status.UserDataRef).NotTo(BeNil())
			userData := harness.GetSecret(ctx, namespace, node.Status.UserDataRef.Name)
			for key, value := range userData.Data {
				for _, form := range forms {
					Expect(string(value)).NotTo(ContainSubstring(form), "the key %s of the Secret %s", key, userData.Name)
				}
			}
			calls := m.CallsOf(member)
			Expect(calls).NotTo(BeEmpty())
			for _, call := range calls {
				for _, form := range forms {
					Expect(string(call.Stdin)).NotTo(ContainSubstring(form), "the standard input of %q", call.Command)
					Expect(call.Command).NotTo(ContainSubstring(form))
				}
			}
		}
	})

	It("[ETCD-140] [ETCD-141] sets a member up with its files, its configuration, and the unit etcd.service",
		func() {
			harness.NewEtcd(ctx, namespace)
			node, serviceAddress := harness.WaitForNode(ctx, namespace)
			script := waitForSetup(serviceAddress)
			secret, err := harness.MemberTLS(ctx, namespace, node.Name)()
			Expect(err).NotTo(HaveOccurred())
			address := harness.AddressOf(virtualMachineOf(ctx, namespace, node.Name))

			// The script runs as it would in the virtual machine, under a temporary root, with etcd of the version
			// already there, so that it downloads nothing (ETCD-143).
			guest, err := setupscript.NewGuest(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			Expect(guest.InstallEtcd("3.5.1")).To(Succeed())
			out, err := guest.Run(script)
			Expect(err).NotTo(HaveOccurred(), "the setup script failed:\n%s", out)

			for path, key := range memberTLSKeys {
				content, err := os.ReadFile(guest.Path(path))
				Expect(err).NotTo(HaveOccurred())
				Expect(content).To(Equal(secret.Data[key]), path)
				mode := os.FileMode(0o644)
				if strings.HasSuffix(path, ".key") {
					mode = 0o600
				}
				Expect(modeOf(guest.Path(path))).To(Equal(mode), path)
			}
			Expect(modeOf(guest.Path("/var/lib/etcd"))).To(Equal(os.FileMode(0o700)))

			data, err := os.ReadFile(guest.Path(harness.EtcdConfigPath))
			Expect(err).NotTo(HaveOccurred())
			var config map[string]any
			Expect(yaml.Unmarshal(data, &config)).To(Succeed())
			Expect(config).To(SatisfyAll(
				HaveKeyWithValue("name", node.Name),
				HaveKeyWithValue("data-dir", "/var/lib/etcd"),
				HaveKeyWithValue("advertise-client-urls", "https://"+address+":2379"),
				HaveKeyWithValue("initial-advertise-peer-urls", "https://"+address+":2380"),
			))
			for _, section := range []string{"client-transport-security", "peer-transport-security"} {
				Expect(config).To(HaveKeyWithValue(section, HaveKeyWithValue("client-cert-auth", true)), section)
			}

			unit, err := os.ReadFile(guest.Path("/etc/systemd/system/etcd.service"))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(unit)).To(SatisfyAll(
				ContainSubstring("ExecStart=/usr/local/bin/etcd --config-file=/etc/etcd/etcd.yaml\n"),
				ContainSubstring("Restart=on-failure\n"),
				ContainSubstring("WantedBy=multi-user.target\n"),
			))
			Expect(guest.Calls("systemctl")).To(ContainElement([]string{"enable", "--now", "etcd.service"}))
		})

	It("[ETCD-140] sets a member up only after its Secret member-tls exists, and only over SSH", func() {
		var setups, early atomic.Int32
		harness.Machines.Answer(func(call harness.CommandCall) error {
			if call.Command != harness.SetupCommand {
				return nil
			}
			setups.Add(1)
			name := harness.NameOfMachine(ctx, namespace, call.Address)
			if _, err := harness.MemberTLS(ctx, namespace, name)(); err != nil {
				early.Add(1)
			}
			return nil
		})
		harness.NewEtcd(ctx, namespace)
		_, serviceAddress := harness.WaitForNode(ctx, namespace)
		waitForSetup(serviceAddress)
		Expect(setups.Load()).To(BeNumerically(">", 0))
		Expect(early.Load()).To(BeZero(), "the member was set up before its Secret existed")
		// The setup script reaches the machine as the standard input of a command over SSH, which is what the fake
		// command runner stands for, and not in the cloud-init data of its virtual machine.
		Expect(harness.Commands(harness.Machines.CallsTo(serviceAddress))).To(HaveEach(harness.SetupCommand))
	})

	It("[ETCD-145] keeps one entry for a member and does not restart its etcd when it sets the member up again",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace)
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))

			// The operator cannot record that the next member is set up, once.
			// The members that are already there write that they are set up too, as the first member does when it
			// writes its status once its finalizer is gone, and that write can come after the wait above. Only a
			// member that is not set up yet can be the one whose write fails.
			known := map[string]bool{}
			for _, member := range m.CalledMembers() {
				known[member] = true
			}
			isNew := func(name string) bool { return !known[name] }
			provisionedNotReady := func(conditions []metav1.Condition) bool {
				provisioned := harness.SettingCondition(
					kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, metav1.ConditionTrue)
				ready := harness.SettingCondition(kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue)
				return provisioned(conditions) && !ready(conditions)
			}
			failed := harness.Writes.FailStatusOnce(namespace, "EtcdNode", isNew, provisionedNotReady)
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
			Eventually(failed, harness.Timeout).Should(BeClosed())

			var second string
			for _, member := range m.Members() {
				if len(setupScriptsOf(ctx, namespace, member)) > 1 {
					second = member
				}
			}
			Expect(second).NotTo(BeEmpty(), "no member was set up twice")
			Expect(m.RecordedViolations()).To(BeEmpty())

			Expect(m.Members()).To(HaveLen(2))
			added := 0
			for _, member := range m.Added() {
				if member == second {
					added++
				}
			}
			Expect(added).To(Equal(1), "the member was added more than once")

			// The same script runs again, and the unit test of the script shows that a second run restarts nothing.
			scripts := setupScriptsOf(ctx, namespace, second)
			Expect(scripts[len(scripts)-1]).To(Equal(scripts[0]))
		})

	It("[ETCD-146] gives a member its private keys only on the standard input of the setup command", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))

		for _, member := range m.Members() {
			secret, err := harness.MemberTLS(ctx, namespace, member)()
			Expect(err).NotTo(HaveOccurred())
			found := false
			for _, call := range m.CallsOf(member) {
				Expect(call.Command).NotTo(ContainSubstring("-----BEGIN"), "a command holds a PEM block")
				for _, key := range []string{"server.key", "peer.key"} {
					for _, form := range privateKeyForms(secret.Data[key]) {
						Expect(call.Command).NotTo(ContainSubstring(form))
					}
					if call.Command == harness.SetupCommand && bytes.Contains(call.Stdin,
						[]byte(base64.StdEncoding.EncodeToString(secret.Data[key])[:60])) {
						found = true
					}
				}
			}
			Expect(found).To(BeTrue(), "the private keys of %s did not reach it on the standard input", member)
		}
	})
})

// setupScriptsOf returns the setup scripts that the operator ran on the machine of a member, in order.
func setupScriptsOf(ctx context.Context, namespace, member string) [][]byte {
	node, err := harness.GetNodeOf(ctx, namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var service corev1.Service
	ExpectWithOffset(1, harness.K8sClient.Get(
		ctx, types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name}, &service,
	)).To(Succeed())
	return setupScripts(service.Spec.ClusterIP)
}

func modeOf(path string) os.FileMode {
	info, err := os.Stat(path)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return info.Mode().Perm()
}

func equalData(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if !bytes.Equal(value, b[key]) {
			return false
		}
	}
	return true
}
