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
	"crypto/tls"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// TestServingCertificate checks that ServingCertificate returns the certificate that the server at an address
// presents, verified under the ServerName of the TLS configuration and not under the address, as the operator reads
// the certificate of an etcdadm member through the address of its Service.
func TestServingCertificate(t *testing.T) {
	t.Run("returns the certificate that the server presents", func(t *testing.T) {
		address, roots := startNamedCluster(t, &cluster{})
		config := &tls.Config{RootCAs: roots, ServerName: serverName, MinVersion: tls.VersionTLS12}
		certificate, err := etcdclient.New().ServingCertificate(context.Background(), address, config)
		require.NoError(t, err)
		assert.Equal(t, []string{serverName}, certificate.DNSNames)
		assert.Empty(t, certificate.IPAddresses)
	})

	t.Run("refuses a server whose certificate is not valid for the ServerName", func(t *testing.T) {
		address, roots := startNamedCluster(t, &cluster{})
		config := &tls.Config{RootCAs: roots, ServerName: "other.example.svc", MinVersion: tls.VersionTLS12}
		_, err := etcdclient.New().ServingCertificate(context.Background(), address, config)
		assert.Error(t, err)
	})

	t.Run("returns an error when nothing answers", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := listener.Addr().String()
		require.NoError(t, listener.Close())
		_, err = etcdclient.New().ServingCertificate(context.Background(), address,
			&tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12})
		assert.Error(t, err)
	})
}
