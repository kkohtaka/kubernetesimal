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

// The helpers below are copies of those of the package cluster that the specs of this package use. The specs of the
// rotation of the certificates of members run in a package of their own so that each package stays well under the
// timeout of `make test`.

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// backdate is how long before it is issued a certificate becomes valid (ETCD-190).
	backdate = 5 * time.Minute
	// shortValidityWait is the longest that a test with a validity of one minute waits for a certificate: until one
	// minute after it becomes due, 40 seconds after it was issued, and some more for the time the test took to read it.
	shortValidityWait = 2 * time.Minute
	day               = 24 * time.Hour
	// defaultValidity is the validity of ETCD-190 without the flag.
	defaultValidity = 365 * day
)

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

// expectIssuedWithin checks that a certificate is valid from five minutes before a moment between two times until the
// validity after that moment, as ETCD-190 says. A certificate holds its times in whole seconds.
func expectIssuedWithin(certificate *x509.Certificate, before, after time.Time, validity time.Duration) {
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally(">=", before.Truncate(time.Second).Add(-backdate)))
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally("<=", after.Add(-backdate)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally(">=", before.Truncate(time.Second).Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally("<=", after.Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(backdate + validity))
}

// memberTLS returns the Secret member-tls-<member> of a member, or an error while it does not exist.
func memberTLS(ctx context.Context, namespace, member string) func() (*corev1.Secret, error) {
	return func() (*corev1.Secret, error) {
		var secret corev1.Secret
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "member-tls-" + member}, &secret)
		return &secret, err
	}
}

// modeOf returns the permission bits of a file.
func modeOf(path string) os.FileMode {
	info, err := os.Stat(path)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return info.Mode().Perm()
}

// parseCertificate reads the only certificate of a PEM file.
func parseCertificate(data []byte) *x509.Certificate {
	block, rest := pem.Decode(data)
	ExpectWithOffset(1, block).NotTo(BeNil(), "the data is not PEM")
	ExpectWithOffset(1, block.Type).To(Equal("CERTIFICATE"))
	ExpectWithOffset(1, rest).To(BeEmpty(), "the data holds more than one PEM block")
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// privateKeyForms returns the forms in which a private key could be found: its PEM file, the PEM file in base64,
// and a line from the middle of the PEM file, which is the key's DER in base64.
func privateKeyForms(key []byte) []string {
	lines := strings.Split(strings.TrimSpace(string(key)), "\n")
	ExpectWithOffset(1, len(lines)).To(BeNumerically(">", 4))
	return []string{string(key), base64.StdEncoding.EncodeToString(key), lines[len(lines)/2]}
}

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

// untilWithin returns how long a test waits for something that happens within a duration after a time, and no longer
// than shortValidityWait.
func untilWithin(at time.Time, within time.Duration) time.Duration {
	return min(time.Until(at)+within, shortValidityWait)
}

// commandCounts returns how many commands the operator has run on the machine of each member of a cluster so far.
func commandCounts(m *harness.MemberModel) map[string]int {
	counts := map[string]int{}
	for _, name := range m.CalledMembers() {
		counts[name] = len(m.CallsOf(name))
	}
	return counts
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

// virtualMachineOf returns the virtual machine of a member.
func virtualMachineOf(ctx context.Context, namespace, member string) *kubevirtv1.VirtualMachineInstance {
	var vmi kubevirtv1.VirtualMachineInstance
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: member}, &vmi)).
		To(Succeed())
	return &vmi
}
