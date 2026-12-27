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

package harness

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"time"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The helpers below are used by the specs of the package cluster and of its package certificates, which were one
// package before. Their bodies are those they had there, apart from the qualifier gomega., which a package that is
// not a test may not import with a dot, and the qualifier harness., which they no longer need.

const (
	// Day is 24 hours.
	Day = 24 * time.Hour
	// DefaultValidity is the validity of ETCD-190 without the flag.
	DefaultValidity = 365 * Day
)

// ParseCertificate reads the only certificate of a PEM file.
func ParseCertificate(data []byte) *x509.Certificate {
	block, rest := pem.Decode(data)
	gomega.ExpectWithOffset(1, block).NotTo(gomega.BeNil(), "the data is not PEM")
	gomega.ExpectWithOffset(1, block.Type).To(gomega.Equal("CERTIFICATE"))
	gomega.ExpectWithOffset(1, rest).To(gomega.BeEmpty(), "the data holds more than one PEM block")
	certificate, err := x509.ParseCertificate(block.Bytes)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	return certificate
}

// AuthorityOf returns the certificate authority of the Secret ca-<name> of an Etcd object, with its private key.
func AuthorityOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *CertificateAuthority {
	var secret corev1.Secret
	gomega.EventuallyWithOffset(1, func() error {
		return K8sClient.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: "ca-" + e.Name}, &secret)
	}, Timeout, Interval).Should(gomega.Succeed())
	keyPair, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue())
	return &CertificateAuthority{Certificate: certificate, Key: key}
}

// MemberTLS returns the Secret member-tls-<member> of a member, or an error while it does not exist.
func MemberTLS(ctx context.Context, namespace, member string) func() (*corev1.Secret, error) {
	return func() (*corev1.Secret, error) {
		var secret corev1.Secret
		err := K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "member-tls-" + member}, &secret)
		return &secret, err
	}
}
