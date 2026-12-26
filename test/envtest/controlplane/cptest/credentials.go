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

package cptest

import (
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"time"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/clientcmd"
)

// KeyPairOf parses the certificate and the private key of a Secret of the type kubernetes.io/tls, and checks that
// they match.
func KeyPairOf(secret *corev1.Secret) (*x509.Certificate, crypto.Signer) {
	gomega.ExpectWithOffset(1, secret.Type).To(gomega.Equal(corev1.SecretTypeTLS))
	return parseKeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
}

// parseKeyPair parses a certificate and a private key in PEM, and checks that they match.
func parseKeyPair(certificatePEM, keyPEM []byte) (*x509.Certificate, crypto.Signer) {
	// tls.X509KeyPair fails unless the private key is the one of the certificate.
	keyPair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
	gomega.ExpectWithOffset(2, keyPair.Certificate).To(gomega.HaveLen(1))
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	gomega.ExpectWithOffset(2, ok).To(gomega.BeTrue())
	return certificate, key
}

// PublicKey is what a private key and a public key are compared by.
type PublicKey interface {
	Equal(crypto.PublicKey) bool
}

// ExpectValidForTenYears checks that a certificate that was issued between from and to is valid from the time it was
// issued, or up to five minutes before, until ten years later.
func ExpectValidForTenYears(certificate *x509.Certificate, from, to time.Time) {
	// A certificate holds its times in whole seconds.
	from, to = from.Truncate(time.Second), to.Truncate(time.Second).Add(time.Second)
	gomega.ExpectWithOffset(1, certificate.NotBefore).To(gomega.BeTemporally(">=", from.Add(-5*time.Minute)))
	gomega.ExpectWithOffset(1, certificate.NotBefore).To(gomega.BeTemporally("<=", to))
	gomega.ExpectWithOffset(1, certificate.NotAfter).To(gomega.BeTemporally(">=", from.AddDate(10, 0, 0)))
	gomega.ExpectWithOffset(1, certificate.NotAfter).To(gomega.BeTemporally("<=", to.AddDate(10, 0, 0)))
}

// Verify checks that a certificate is signed by an authority and valid for a usage, and, unless name is empty, for a
// name or an address.
func Verify(certificate, authority *x509.Certificate, usage x509.ExtKeyUsage, name string) error {
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	_, err := certificate.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     name,
		KeyUsages:   []x509.ExtKeyUsage{usage},
		CurrentTime: time.Now(),
	})
	return err
}

// ParsePrivateKey parses a private key in PEM, and returns nil for anything else.
func ParsePrivateKey(value []byte) crypto.Signer {
	block, _ := pem.Decode(value)
	if block == nil {
		return nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if signer, ok := key.(crypto.Signer); ok {
			return signer
		}
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key
	}
	return nil
}

// KubeconfigOf loads the kubeconfig of a Secret of the type Opaque, and returns the server, the certificate of the
// authority, and the client certificate of its current context, after checking that the client certificate matches
// its key. It checks that the kubeconfig holds the
// certificates and the key themselves, and names no file.
func KubeconfigOf(secret *corev1.Secret) (string, []byte, *x509.Certificate) {
	gomega.ExpectWithOffset(1, secret.Type).To(gomega.Equal(corev1.SecretTypeOpaque))
	config, err := clientcmd.Load(secret.Data["value"])
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	current, ok := config.Contexts[config.CurrentContext]
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "the kubeconfig has no current context")
	cluster, ok := config.Clusters[current.Cluster]
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "the kubeconfig has no cluster %q", current.Cluster)
	user, ok := config.AuthInfos[current.AuthInfo]
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "the kubeconfig has no user %q", current.AuthInfo)

	gomega.ExpectWithOffset(1, cluster.CertificateAuthority).To(gomega.BeEmpty())
	gomega.ExpectWithOffset(1, user.ClientCertificate).To(gomega.BeEmpty())
	gomega.ExpectWithOffset(1, user.ClientKey).To(gomega.BeEmpty())
	gomega.ExpectWithOffset(1, user.TokenFile).To(gomega.BeEmpty())

	certificate, _ := parseKeyPair(user.ClientCertificateData, user.ClientKeyData)
	return cluster.Server, cluster.CertificateAuthorityData, certificate
}
