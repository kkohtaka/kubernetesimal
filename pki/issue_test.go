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

package pki

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net"
	"slices"
	"testing"
	"time"
)

// testKeySize keeps the tests fast. The size itself is checked by TestKeySize.
const testKeySize = 1024

// newTestCA returns a certificate authority for the tests.
func newTestCA(t *testing.T) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	certPEM, keyPEM, err := CreateCACertificateAndPrivateKey("ca", WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	return parseCA(t, certPEM, keyPEM)
}

// parseCertificate returns the certificate in PEM.
func parseCertificate(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("the certificate is not in PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// parsePrivateKey returns the RSA private key in PKCS #1 PEM.
func parsePrivateKey(t *testing.T, keyPEM []byte) *rsa.PrivateKey {
	t.Helper()
	block, _ := pem.Decode(keyPEM)
	if block == nil || block.Type != "RSA PRIVATE KEY" {
		t.Fatal("the private key is not in PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// verify checks that the certificate chains to the authority for the usage, and that the key is the certificate's.
func verify(
	t *testing.T,
	cert *x509.Certificate,
	key *rsa.PrivateKey,
	ca *x509.Certificate,
	usage x509.ExtKeyUsage,
	dnsName string,
) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     dnsName,
		KeyUsages:   []x509.ExtKeyUsage{usage},
		CurrentTime: cert.NotBefore.Add(time.Minute),
	}); err != nil {
		t.Errorf("the certificate does not verify: %v", err)
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		t.Error("the private key does not belong to the certificate")
	}
	if cert.IsCA {
		t.Error("the certificate is a certificate authority")
	}
}

func TestIssueServerCertificate(t *testing.T) {
	caCert, caKey := newTestCA(t)
	dnsNames := []string{"apiserver", "apiserver.default.svc"}
	ips := []net.IP{net.ParseIP("10.96.0.1"), net.ParseIP("127.0.0.1")}

	certPEM, keyPEM, err := IssueServerCertificate(
		"kube-apiserver", dnsNames, ips, caCert, caKey, WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	cert, key := parseCertificate(t, certPEM), parsePrivateKey(t, keyPEM)

	verify(t, cert, key, caCert, x509.ExtKeyUsageServerAuth, "apiserver.default.svc")
	if cert.Subject.CommonName != "kube-apiserver" {
		t.Errorf("the common name is %q, want %q", cert.Subject.CommonName, "kube-apiserver")
	}
	if !slices.Equal(cert.DNSNames, dnsNames) {
		t.Errorf("the DNS names are %v, want %v", cert.DNSNames, dnsNames)
	}
	if len(cert.IPAddresses) != len(ips) {
		t.Fatalf("the IP addresses are %v, want %v", cert.IPAddresses, ips)
	}
	for i := range ips {
		if !cert.IPAddresses[i].Equal(ips[i]) {
			t.Errorf("the IP addresses are %v, want %v", cert.IPAddresses, ips)
		}
	}
	if !slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}) {
		t.Errorf("the extended key usages are %v, want server authentication only", cert.ExtKeyUsage)
	}
	if cert.KeyUsage&x509.KeyUsageCertSign != 0 {
		t.Error("the certificate can sign certificates")
	}
}

func TestIssueClientCertificate(t *testing.T) {
	caCert, caKey := newTestCA(t)
	organizations := []string{"system:masters", "kubeadm:cluster-admins"}

	certPEM, keyPEM, err := IssueClientCertificate(
		"kubernetes-admin", organizations, caCert, caKey, WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	cert, key := parseCertificate(t, certPEM), parsePrivateKey(t, keyPEM)

	verify(t, cert, key, caCert, x509.ExtKeyUsageClientAuth, "")
	if cert.Subject.CommonName != "kubernetes-admin" {
		t.Errorf("the common name is %q, want %q", cert.Subject.CommonName, "kubernetes-admin")
	}
	if !slices.Equal(cert.Subject.Organization, organizations) {
		t.Errorf("the organizations are %v, want %v", cert.Subject.Organization, organizations)
	}
	if !slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		t.Errorf("the extended key usages are %v, want client authentication only", cert.ExtKeyUsage)
	}
	if cert.KeyUsage&x509.KeyUsageCertSign != 0 {
		t.Error("the certificate can sign certificates")
	}
}

// TestIssueAPIServerKubeletClientCertificate issues the certificate with which kube-apiserver authenticates to
// kubelets, as CP-140 of the control plane specification describes it: the common name
// kube-apiserver-kubelet-client, no organization, signed by the cluster authority, valid for ten years, and valid for
// client authentication, with its matching private key. The Secret that holds it is verified by the tests of the
// reconciler.
func TestIssueAPIServerKubeletClientCertificate(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	clock := WithClock(func() time.Time { return now })
	caCertPEM, caKeyPEM, err := CreateCertificateAuthority("kubernetes", WithKeySize(testKeySize), clock)
	if err != nil {
		t.Fatal(err)
	}
	caCert, caKey := parseCA(t, caCertPEM, caKeyPEM)

	certPEM, keyPEM, err := IssueClientCertificate(
		"kube-apiserver-kubelet-client", nil, caCert, caKey, WithKeySize(testKeySize), clock)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := parseCertificate(t, certPEM), parsePrivateKey(t, keyPEM)

	verify(t, cert, key, caCert, x509.ExtKeyUsageClientAuth, "")
	if cert.Subject.CommonName != "kube-apiserver-kubelet-client" {
		t.Errorf("the common name is %q, want %q", cert.Subject.CommonName, "kube-apiserver-kubelet-client")
	}
	if len(cert.Subject.Organization) != 0 {
		t.Errorf("the organizations are %v, want none", cert.Subject.Organization)
	}
	if !slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		t.Errorf("the extended key usages are %v, want client authentication only", cert.ExtKeyUsage)
	}
	if !cert.NotBefore.Equal(now) {
		t.Errorf("the certificate is valid from %v, want %v", cert.NotBefore, now)
	}
	if want := now.AddDate(10, 0, 0); !cert.NotAfter.Equal(want) {
		t.Errorf("the certificate is valid until %v, want %v", cert.NotAfter, want)
	}
	if cert.KeyUsage&x509.KeyUsageCertSign != 0 {
		t.Error("the certificate can sign certificates")
	}
}

func TestIssuedCertificatesHaveDistinctRandomSerialNumbers(t *testing.T) {
	caCert, caKey := newTestCA(t)
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		for _, issue := range []func() ([]byte, []byte, error){
			func() ([]byte, []byte, error) {
				return IssueServerCertificate("s", nil, nil, caCert, caKey, WithKeySize(testKeySize))
			},
			func() ([]byte, []byte, error) {
				return IssueClientCertificate("c", nil, caCert, caKey, WithKeySize(testKeySize))
			},
		} {
			certPEM, _, err := issue()
			if err != nil {
				t.Fatal(err)
			}
			serial := parseCertificate(t, certPEM).SerialNumber
			if serial.Sign() <= 0 {
				t.Errorf("the serial number %v is not positive", serial)
			}
			if serial.BitLen() > 128 {
				t.Errorf("the serial number %v has %d bits, more than 128", serial, serial.BitLen())
			}
			if seen[serial.String()] {
				t.Errorf("the serial number %v was issued twice", serial)
			}
			seen[serial.String()] = true
		}
	}
}

func TestValidityAndClock(t *testing.T) {
	caCert, caKey := newTestCA(t)
	now := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	for _, tc := range []struct {
		name string
		opts []Option
		want time.Time
	}{
		{name: "by default", opts: []Option{WithClock(clock)}, want: now.AddDate(10, 0, 0)},
		{name: "with a validity of one year", opts: []Option{WithClock(clock), WithValidity(365 * 24 * time.Hour)},
			want: now.Add(365 * 24 * time.Hour)},
		{name: "with a validity of zero", opts: []Option{WithClock(clock), WithValidity(0)}, want: now.AddDate(10, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]Option{WithKeySize(testKeySize)}, tc.opts...)
			for name, create := range map[string]func() ([]byte, []byte, error){
				"server": func() ([]byte, []byte, error) {
					return IssueServerCertificate("s", nil, nil, caCert, caKey, opts...)
				},
				"client": func() ([]byte, []byte, error) {
					return IssueClientCertificate("c", nil, caCert, caKey, opts...)
				},
				"etcd client": func() ([]byte, []byte, error) {
					return CreateClientCertificateAndPrivateKey("c", caCert, caKey, opts...)
				},
				"authority": func() ([]byte, []byte, error) {
					return CreateCACertificateAndPrivateKey("ca", opts...)
				},
			} {
				certPEM, _, err := create()
				if err != nil {
					t.Fatal(err)
				}
				cert := parseCertificate(t, certPEM)
				if !cert.NotBefore.Equal(now) {
					t.Errorf("the %s certificate is valid from %v, want %v", name, cert.NotBefore, now)
				}
				if !cert.NotAfter.Equal(tc.want) {
					t.Errorf("the %s certificate is valid until %v, want %v", name, cert.NotAfter, tc.want)
				}
			}
		})
	}
}

func TestDefaultClockIsTheCurrentTime(t *testing.T) {
	caCert, caKey := newTestCA(t)
	before := time.Now().Truncate(time.Second)
	certPEM, _, err := IssueClientCertificate("c", nil, caCert, caKey, WithKeySize(testKeySize), WithClock(nil))
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	cert := parseCertificate(t, certPEM)
	if cert.NotBefore.Before(before) || cert.NotBefore.After(after) {
		t.Errorf("the certificate is valid from %v, want between %v and %v", cert.NotBefore, before, after)
	}
}

func TestIssueFails(t *testing.T) {
	caCert, caKey := newTestCA(t)
	_, otherKey := newTestCA(t)
	if _, _, err := IssueClientCertificate("c", nil, caCert, otherKey, WithKeySize(testKeySize)); err == nil {
		t.Error("a certificate was issued with a private key that is not the authority's")
	}
	if _, _, err := IssueServerCertificate("s", nil, nil, caCert, caKey, WithKeySize(-1)); err == nil {
		t.Error("a certificate was issued with a key of a negative size")
	}
}

func TestCreateKeyPair(t *testing.T) {
	privPEM, pubPEM, err := CreateKeyPair(WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	key := parsePrivateKey(t, privPEM)
	if key.N.BitLen() != testKeySize {
		t.Errorf("the private key has %d bits, want %d", key.N.BitLen(), testKeySize)
	}
	block, _ := pem.Decode(pubPEM)
	if block == nil || block.Type != "PUBLIC KEY" {
		t.Fatal("the public key is not in PKIX PEM")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !key.PublicKey.Equal(pub) {
		t.Error("the public key does not belong to the private key")
	}

	if _, _, err := CreateKeyPair(WithKeySize(-1)); err == nil {
		t.Error("a key pair of a negative size was created")
	}
}

func TestCreateCertificateAuthority(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 30, 0, 0, time.UTC)
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		certPEM, keyPEM, err := CreateCertificateAuthority(
			"kubernetes", WithKeySize(testKeySize), WithClock(func() time.Time { return now }))
		if err != nil {
			t.Fatal(err)
		}
		cert, key := parseCA(t, certPEM, keyPEM)
		if cert.Subject.CommonName != "kubernetes" {
			t.Errorf("the common name is %q, want %q", cert.Subject.CommonName, "kubernetes")
		}
		if !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			t.Error("the certificate is not a certificate authority")
		}
		if err := cert.CheckSignatureFrom(cert); err != nil {
			t.Errorf("the certificate is not self-signed: %v", err)
		}
		if !key.PublicKey.Equal(cert.PublicKey) {
			t.Error("the private key does not belong to the certificate")
		}
		if !cert.NotBefore.Equal(now) || !cert.NotAfter.Equal(now.AddDate(10, 0, 0)) {
			t.Errorf("the certificate is valid from %v until %v, want ten years from %v", cert.NotBefore, cert.NotAfter, now)
		}

		// The authority signs certificates that verify against it.
		leafPEM, leafKeyPEM, err := IssueClientCertificate(
			"c", nil, cert, key, WithKeySize(testKeySize), WithClock(func() time.Time { return now }))
		if err != nil {
			t.Fatal(err)
		}
		verify(t, parseCertificate(t, leafPEM), parsePrivateKey(t, leafKeyPEM), cert, x509.ExtKeyUsageClientAuth, "")

		serial := cert.SerialNumber
		if serial.Sign() <= 0 || serial.BitLen() > 128 {
			t.Errorf("the serial number %v is not a positive number of up to 128 bits", serial)
		}
		if seen[serial.String()] {
			t.Errorf("the serial number %v was issued twice", serial)
		}
		seen[serial.String()] = true
	}

	if _, _, err := CreateCertificateAuthority("kubernetes", WithKeySize(-1)); err == nil {
		t.Error("an authority with a key of a negative size was created")
	}
}
