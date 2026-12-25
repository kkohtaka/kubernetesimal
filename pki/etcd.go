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
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"net"
)

// EtcdMember names one member of an etcd cluster for its certificates.
type EtcdMember struct {
	// Name is the name of the member, which is the common name of both certificates.
	Name string
	// Cluster is the name of the cluster, which its clients use through the Service of the same name.
	Cluster string
	// Namespace is the namespace of the member and of the cluster.
	Namespace string
	// Address is the IP address of the member, from which it serves and connects to its peers.
	Address net.IP
}

// EtcdMemberCertificates holds the certificates of one etcd member and their private keys, in PEM.
type EtcdMemberCertificates struct {
	// ServerCertificate is the certificate that the member presents to its clients.
	ServerCertificate []byte
	// ServerPrivateKey is the private key of ServerCertificate.
	ServerPrivateKey []byte
	// PeerCertificate is the certificate that the member presents to its peers, as a server and as a client.
	PeerCertificate []byte
	// PeerPrivateKey is the private key of PeerCertificate.
	PeerPrivateKey []byte
}

// IssueEtcdMemberCertificates issues the serving and the peer certificate of an etcd member, signed by the certificate
// authority, each with its own private key and a random serial number.
//
// The serving certificate is valid for server and client authentication, the latter because the gateway of etcd dials
// the client port of its own member. Its names are `<member>.<namespace>.svc`, `<member>.<namespace>`,
// `<cluster>.<namespace>.svc`, `<cluster>.<namespace>`, and `localhost`, and its addresses the address of the member
// and 127.0.0.1. The peer certificate is valid for server and client authentication, for the name
// `<member>.<namespace>.svc` and the address of the member only.
func IssueEtcdMemberCertificates(
	member EtcdMember,
	caCert *x509.Certificate,
	caPrivKey *rsa.PrivateKey,
	opts ...Option,
) (*EtcdMemberCertificates, error) {
	if member.Name == "" || member.Cluster == "" || member.Namespace == "" {
		return nil, errors.New("an etcd member needs a name, a cluster, and a namespace")
	}
	if member.Address.To16() == nil {
		return nil, fmt.Errorf("an etcd member needs an IP address, not %v", member.Address)
	}
	memberName := member.Name + "." + member.Namespace + ".svc"
	clusterName := member.Cluster + "." + member.Namespace + ".svc"
	usages := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}

	serverCert, serverKey, err := issueCertificate(&x509.Certificate{
		Subject: pkix.Name{CommonName: member.Name},
		DNSNames: []string{
			memberName, member.Name + "." + member.Namespace, clusterName, member.Cluster + "." + member.Namespace,
			"localhost",
		},
		IPAddresses: []net.IP{member.Address, net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: usages,
	}, caCert, caPrivKey, opts)
	if err != nil {
		return nil, fmt.Errorf("unable to issue the serving certificate of the etcd member %s: %w", member.Name, err)
	}
	peerCert, peerKey, err := issueCertificate(&x509.Certificate{
		Subject:     pkix.Name{CommonName: member.Name},
		DNSNames:    []string{memberName},
		IPAddresses: []net.IP{member.Address},
		ExtKeyUsage: usages,
	}, caCert, caPrivKey, opts)
	if err != nil {
		return nil, fmt.Errorf("unable to issue the peer certificate of the etcd member %s: %w", member.Name, err)
	}
	return &EtcdMemberCertificates{
		ServerCertificate: serverCert,
		ServerPrivateKey:  serverKey,
		PeerCertificate:   peerCert,
		PeerPrivateKey:    peerKey,
	}, nil
}
