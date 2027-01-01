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

package etcdclient_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// serverName is the only name for which the certificate of startNamedCluster is valid.
const serverName = "member.example.svc"

// startNamedCluster serves the etcd API over TLS on 127.0.0.1 with a certificate that is valid for the name serverName
// and for no IP address, as the certificates that the operator issues to members are not valid for the address of a
// Service. It returns the address and the pool that trusts the certificate.
func startNamedCluster(t *testing.T, c *cluster) (string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: serverName},
		DNSNames:              []string{serverName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	parsed, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(parsed)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	serving := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: parsed}
	server := grpc.NewServer(grpc.Creds(credentials.NewServerTLSFromCert(&serving)))
	etcdserverpb.RegisterClusterServer(server, c)
	etcdserverpb.RegisterMaintenanceServer(server, c)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String(), roots
}

// TestEveryCallVerifiesTheServerUnderTheServerNameOfItsTLSConfiguration checks that each call over gRPC accepts the
// certificate of the server under the name in ServerName, and only under it, not under the address that it connects
// to. The operator reaches the cluster and each member through the address of a Service, and their certificates are
// valid for the names of the Services, not for those addresses.
func TestEveryCallVerifiesTheServerUnderTheServerNameOfItsTLSConfiguration(t *testing.T) {
	calls := map[string]func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error{
		"MemberList": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			_, err := c.MemberList(context.Background(), address, tlsConfig)
			return err
		},
		"MemberStatus": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			_, err := c.MemberStatus(context.Background(), "https://"+address, tlsConfig)
			return err
		},
		"MemberRemove": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			return c.MemberRemove(context.Background(), address, tlsConfig, 1)
		},
		"MemberAddAsLearner": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			_, err := c.MemberAddAsLearner(context.Background(), address, tlsConfig, []string{"https://192.0.2.1:2380"})
			return err
		},
		"MemberPromote": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			return c.MemberPromote(context.Background(), address, tlsConfig, 1)
		},
		"Learner": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			_, err := c.Learner(context.Background(), "https://"+address, tlsConfig)
			return err
		},
		"Leader": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			_, err := c.Leader(context.Background(), "https://"+address, tlsConfig)
			return err
		},
		"MoveLeader": func(c *etcdclient.Client, address string, tlsConfig *tls.Config) error {
			return c.MoveLeader(context.Background(), "https://"+address, tlsConfig, 1)
		},
	}
	for name, call := range calls {
		t.Run("[ETCD-017] [ETCD-018] "+name+" accepts a server whose certificate is valid for the ServerName",
			func(t *testing.T) {
				address, roots := startNamedCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1, IsLearner: true}}})
				config := &tls.Config{RootCAs: roots, ServerName: serverName, MinVersion: tls.VersionTLS12}
				assert.NoError(t, call(etcdclient.New(), address, config))
			})
		t.Run("[ETCD-017] [ETCD-018] "+name+" refuses a server whose certificate is not valid for the ServerName",
			func(t *testing.T) {
				address, roots := startNamedCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1, IsLearner: true}}})
				config := &tls.Config{RootCAs: roots, ServerName: "other.example.svc", MinVersion: tls.VersionTLS12}
				assert.Error(t, call(etcdclient.New(), address, config))
			})
	}
}
