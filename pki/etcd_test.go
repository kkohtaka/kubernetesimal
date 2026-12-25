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
	"encoding/asn1"
	"fmt"
	"math/big"
	"net"
	"slices"
	"testing"
	"time"
)

// newTestEtcdCA returns an authority made as the Etcd controller makes it, with CreateCertificateAuthority.
func newTestEtcdCA(t *testing.T) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	certPEM, keyPEM, err := CreateCertificateAuthority("etcd-ca", WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	return parseCA(t, certPEM, keyPEM)
}

// testMember is a member "my-etcd-abcde" of the Etcd object "my-etcd" in the namespace "prod".
func testMember(address string) EtcdMember {
	return EtcdMember{
		Name:      "my-etcd-abcde",
		Cluster:   "my-etcd",
		Namespace: "prod",
		Address:   net.ParseIP(address),
	}
}

// issueTestMember issues the certificates of the member and parses them.
func issueTestMember(
	t *testing.T,
	member EtcdMember,
	caCert *x509.Certificate,
	caKey *rsa.PrivateKey,
	opts ...Option,
) (server *x509.Certificate, serverKey *rsa.PrivateKey, peer *x509.Certificate, peerKey *rsa.PrivateKey) {
	t.Helper()
	certs, err := IssueEtcdMemberCertificates(member, caCert, caKey, append([]Option{WithKeySize(testKeySize)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return parseCertificate(t, certs.ServerCertificate), parsePrivateKey(t, certs.ServerPrivateKey),
		parseCertificate(t, certs.PeerCertificate), parsePrivateKey(t, certs.PeerPrivateKey)
}

// verifies reports whether the certificate chains to the authority for the usage under the name, which is a DNS name
// or an IP address.
func verifies(cert, ca *x509.Certificate, usage x509.ExtKeyUsage, name string) error {
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	_, err := cert.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     name,
		KeyUsages:   []x509.ExtKeyUsage{usage},
		CurrentTime: cert.NotBefore.Add(time.Minute),
	})
	return err
}

// equalIPs reports whether the two lists hold the same addresses in the same order.
func equalIPs(a, b []net.IP) bool {
	return slices.EqualFunc(a, b, func(x, y net.IP) bool { return x.Equal(y) })
}

func TestEtcdMemberServingCertificate(t *testing.T) {
	caCert, caKey := newTestEtcdCA(t)
	for _, address := range []string{"10.244.1.7", "fd00:10:244::7"} {
		t.Run(address, func(t *testing.T) {
			server, serverKey, _, _ := issueTestMember(t, testMember(address), caCert, caKey)

			if !serverKey.PublicKey.Equal(server.PublicKey) {
				t.Error("the private key does not belong to the serving certificate")
			}
			if server.Subject.CommonName != "my-etcd-abcde" {
				t.Errorf("the common name is %q, want the name of the member", server.Subject.CommonName)
			}
			wantDNSNames := []string{
				"my-etcd-abcde.prod.svc", "my-etcd-abcde.prod", "my-etcd.prod.svc", "my-etcd.prod", "localhost",
			}
			if !slices.Equal(server.DNSNames, wantDNSNames) {
				t.Errorf("the DNS names are %v, want %v", server.DNSNames, wantDNSNames)
			}
			wantIPs := []net.IP{net.ParseIP(address), net.ParseIP("127.0.0.1")}
			if !equalIPs(server.IPAddresses, wantIPs) {
				t.Errorf("the IP addresses are %v, want %v", server.IPAddresses, wantIPs)
			}
			wantUsages := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
			if !slices.Equal(server.ExtKeyUsage, wantUsages) {
				t.Errorf("the extended key usages are %v, want server and client authentication", server.ExtKeyUsage)
			}
			// The names of ETCD-016 are the ones that the operator checks.
			for _, name := range append(wantDNSNames, address, "127.0.0.1") {
				if err := verifies(server, caCert, x509.ExtKeyUsageServerAuth, name); err != nil {
					t.Errorf("the serving certificate does not verify for server authentication under %q: %v", name, err)
				}
			}
			if err := verifies(server, caCert, x509.ExtKeyUsageClientAuth, ""); err != nil {
				t.Errorf("the serving certificate does not verify for client authentication: %v", err)
			}
			if err := verifies(server, caCert, x509.ExtKeyUsageServerAuth, "my-etcd-other.prod.svc"); err == nil {
				t.Error("the serving certificate verifies under the name of another member")
			}
			if server.IsCA || server.KeyUsage&x509.KeyUsageCertSign != 0 {
				t.Error("the serving certificate can sign certificates")
			}
		})
	}
}

func TestEtcdMemberPeerCertificate(t *testing.T) {
	caCert, caKey := newTestEtcdCA(t)
	for _, address := range []string{"10.244.1.7", "fd00:10:244::7"} {
		t.Run(address, func(t *testing.T) {
			server, serverKey, peer, peerKey := issueTestMember(t, testMember(address), caCert, caKey)

			if !peerKey.PublicKey.Equal(peer.PublicKey) {
				t.Error("the private key does not belong to the peer certificate")
			}
			if peerKey.Equal(serverKey) || peer.Equal(server) {
				t.Error("the peer certificate and the serving certificate share a key or are the same")
			}
			if peer.Subject.CommonName != "my-etcd-abcde" {
				t.Errorf("the common name is %q, want the name of the member", peer.Subject.CommonName)
			}
			if want := []string{"my-etcd-abcde.prod.svc"}; !slices.Equal(peer.DNSNames, want) {
				t.Errorf("the DNS names are %v, want %v", peer.DNSNames, want)
			}
			if want := []net.IP{net.ParseIP(address)}; !equalIPs(peer.IPAddresses, want) {
				t.Errorf("the IP addresses are %v, want %v", peer.IPAddresses, want)
			}
			wantUsages := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
			if !slices.Equal(peer.ExtKeyUsage, wantUsages) {
				t.Errorf("the extended key usages are %v, want server and client authentication", peer.ExtKeyUsage)
			}
			for _, name := range []string{"my-etcd-abcde.prod.svc", address} {
				if err := verifies(peer, caCert, x509.ExtKeyUsageServerAuth, name); err != nil {
					t.Errorf("the peer certificate does not verify for server authentication under %q: %v", name, err)
				}
			}
			if err := verifies(peer, caCert, x509.ExtKeyUsageClientAuth, ""); err != nil {
				t.Errorf("the peer certificate does not verify for client authentication: %v", err)
			}
			for _, name := range []string{"my-etcd.prod.svc", "localhost", "127.0.0.1", "10.244.1.8"} {
				if err := verifies(peer, caCert, x509.ExtKeyUsageServerAuth, name); err == nil {
					t.Errorf("the peer certificate verifies under %q", name)
				}
			}
			if peer.IsCA || peer.KeyUsage&x509.KeyUsageCertSign != 0 {
				t.Error("the peer certificate can sign certificates")
			}
		})
	}
}

func TestEtcdMemberCertificatesHaveDistinctRandomSerialNumbers(t *testing.T) {
	caCert, caKey := newTestEtcdCA(t)
	seen := map[string]bool{caCert.SerialNumber.String(): true}
	for i := 0; i < 8; i++ {
		member := testMember("10.244.1.7")
		if i%2 == 1 {
			// Members of another Etcd object, in another namespace.
			member = EtcdMember{Name: "other-xyz12", Cluster: "other", Namespace: "dev", Address: net.ParseIP("10.244.2.3")}
		}
		server, _, peer, _ := issueTestMember(t, member, caCert, caKey)
		for _, cert := range []*x509.Certificate{server, peer} {
			serial := cert.SerialNumber
			if serial.Sign() <= 0 {
				t.Errorf("the serial number %v is not positive", serial)
			}
			if serial.Cmp(caCert.SerialNumber) == 0 || serial.Cmp(big.NewInt(2019)) == 0 {
				t.Errorf("the serial number is %v", serial)
			}
			encoded, err := asn1.Marshal(serial)
			if err != nil {
				t.Fatal(err)
			}
			// The encoding is a tag, a length of one octet, and the content octets.
			if octets := len(encoded) - 2; octets > 20 {
				t.Errorf("the serial number %v is %d octets long, more than 20", serial, octets)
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

func TestEtcdMemberCertificatesOptions(t *testing.T) {
	caCert, caKey := newTestEtcdCA(t)
	now := time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("by default", func(t *testing.T) {
		server, _, peer, _ := issueTestMember(t, testMember("10.244.1.7"), caCert, caKey, WithClock(clock))
		for name, cert := range map[string]*x509.Certificate{"serving": server, "peer": peer} {
			if !cert.NotBefore.Equal(now) || !cert.NotAfter.Equal(now.AddDate(10, 0, 0)) {
				t.Errorf("the %s certificate is valid from %v until %v, want ten years from %v",
					name, cert.NotBefore, cert.NotAfter, now)
			}
		}
	})
	t.Run("with a validity of one year", func(t *testing.T) {
		year := 365 * 24 * time.Hour
		server, _, peer, _ := issueTestMember(t, testMember("10.244.1.7"), caCert, caKey,
			WithClock(clock), WithValidity(year))
		for name, cert := range map[string]*x509.Certificate{"serving": server, "peer": peer} {
			if !cert.NotBefore.Equal(now) || !cert.NotAfter.Equal(now.Add(year)) {
				t.Errorf("the %s certificate is valid from %v until %v, want one year from %v",
					name, cert.NotBefore, cert.NotAfter, now)
			}
		}
	})
	t.Run("with a key size", func(t *testing.T) {
		certs, err := IssueEtcdMemberCertificates(testMember("10.244.1.7"), caCert, caKey, WithKeySize(2048))
		if err != nil {
			t.Fatal(err)
		}
		for name, key := range map[string][]byte{"serving": certs.ServerPrivateKey, "peer": certs.PeerPrivateKey} {
			if got := keySizeOf(t, key); got != 2048 {
				t.Errorf("the private key of the %s certificate has %d bits, want 2048", name, got)
			}
		}
	})
}

func TestIssueEtcdMemberCertificatesFails(t *testing.T) {
	caCert, caKey := newTestEtcdCA(t)
	_, otherKey := newTestEtcdCA(t)
	valid := testMember("10.244.1.7")
	for _, tc := range []struct {
		name   string
		member func(m *EtcdMember)
		key    *rsa.PrivateKey
		opts   []Option
	}{
		{name: "without the name of the member", member: func(m *EtcdMember) { m.Name = "" }},
		{name: "without the name of the cluster", member: func(m *EtcdMember) { m.Cluster = "" }},
		{name: "without the namespace", member: func(m *EtcdMember) { m.Namespace = "" }},
		{name: "without an address", member: func(m *EtcdMember) { m.Address = nil }},
		{name: "with an address that is not one", member: func(m *EtcdMember) { m.Address = net.IP{1, 2, 3} }},
		{name: "with a private key that is not the authority's", key: otherKey},
		{name: "with a key of a negative size", opts: []Option{WithKeySize(-1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := valid
			if tc.member != nil {
				tc.member(&member)
			}
			key := caKey
			if tc.key != nil {
				key = tc.key
			}
			opts := append([]Option{WithKeySize(testKeySize)}, tc.opts...)
			if certs, err := IssueEtcdMemberCertificates(member, caCert, key, opts...); err == nil || certs != nil {
				t.Errorf("certificates were issued: %v, %v", certs, err)
			}
		})
	}
}

func TestEveryCertificateOfAnEtcdClusterGetsASerialNumberOfItsOwn(t *testing.T) {
	t.Run("[ETCD-135] authorities, client certificates, and the certificates of members issued in a row have "+
		"distinct, positive serial numbers of at most 20 octets, and none is 2019", func(t *testing.T) {
		seen := map[string]bool{}
		check := func(what string, cert *x509.Certificate) {
			t.Helper()
			serial := cert.SerialNumber
			encoded, err := asn1.Marshal(serial)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case serial.Sign() <= 0:
				t.Errorf("the serial number %v of %s is not positive", serial, what)
			case len(encoded)-2 > 20:
				t.Errorf("the serial number %v of %s is longer than 20 octets", serial, what)
			case serial.Cmp(big.NewInt(2019)) == 0:
				t.Errorf("%s has the serial number 2019", what)
			case seen[serial.String()]:
				t.Errorf("the serial number %v of %s was issued before", serial, what)
			}
			seen[serial.String()] = true
		}
		// Two Etcd objects, each with an authority, a client certificate, the certificate of peer-<name>, and three
		// members.
		for cluster := 0; cluster < 2; cluster++ {
			caCert, caKey := newTestEtcdCA(t)
			check("an authority", caCert)
			for _, name := range []string{"client", "peer"} {
				certPEM, _, err := IssueClientCertificate(name, nil, caCert, caKey, WithKeySize(testKeySize))
				if err != nil {
					t.Fatal(err)
				}
				check("the certificate "+name, parseCertificate(t, certPEM))
			}
			for member := 0; member < 3; member++ {
				server, _, peer, _ := issueTestMember(t, testMember(fmt.Sprintf("10.244.%d.%d", cluster, member+1)),
					caCert, caKey)
				check("a serving certificate", server)
				check("a peer certificate", peer)
			}
		}
	})
}
