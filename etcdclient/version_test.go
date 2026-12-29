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
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// startVersionServer starts a server that answers /version with a status and a body, as etcd does.
func startVersionServer(t *testing.T, status int, body string) (string, *tls.Config) {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func TestClusterVersionIsTheClusterVersionThatEtcdAnswers(t *testing.T) {
	address, tlsConfig := startVersionServer(t, http.StatusOK, `{"etcdserver":"3.7.5","etcdcluster":"3.6.0"}`)

	version, err := etcdclient.New().ClusterVersion(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, "3.6.0", version)
}

func TestClusterVersionIsWhatEtcdAnswersWhenItHasNotDecided(t *testing.T) {
	address, tlsConfig := startVersionServer(t, http.StatusOK, `{"etcdserver":"3.6.18","etcdcluster":"not_decided"}`)

	version, err := etcdclient.New().ClusterVersion(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, "not_decided", version)
}

func TestClusterVersionFailsWhenTheAnswerIsNotOK(t *testing.T) {
	address, tlsConfig := startVersionServer(t, http.StatusServiceUnavailable, `{}`)

	_, err := etcdclient.New().ClusterVersion(context.Background(), address, tlsConfig)
	assert.Error(t, err)
}

func TestClusterVersionFailsWhenTheAnswerIsNotAVersion(t *testing.T) {
	address, tlsConfig := startVersionServer(t, http.StatusOK, `not json`)

	_, err := etcdclient.New().ClusterVersion(context.Background(), address, tlsConfig)
	assert.Error(t, err)
}

func TestClusterVersionFailsWhenNothingAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	_, err = etcdclient.New().ClusterVersion(context.Background(), address, nil)
	assert.Error(t, err)
}
