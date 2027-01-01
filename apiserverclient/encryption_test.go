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

package apiserverclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// theMetric is the metric that the experiment of issue #820 found, with the labels that kube-apiserver v1.37.0 gives
// it.
const theMetric = "apiserver_encryption_config_controller_last_config_info"

const loadedHash = "sha256:a54a6272f62ce0a1ebdb801a1cb19cdb34b59c3477d7ac8d6b617c6cc1e2c73e"

// metricsServer starts an HTTPS server that answers /metrics with a status and a body, and returns its address and a
// TLS configuration that trusts it without naming a server. The certificate of the server is valid for the name
// example.com. The server records the requests that it answers.
type metricsServer struct {
	address   string
	tlsConfig *tls.Config

	mu       sync.Mutex
	requests []*http.Request
}

func newMetricsServer(t *testing.T, status int, body func(w io.Writer)) *metricsServer {
	t.Helper()
	m := &metricsServer{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.requests = append(m.requests, r)
		m.mu.Unlock()
		if r.URL.Path != "/metrics" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(status)
		body(w)
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	m.address = strings.TrimPrefix(server.URL, "https://")
	m.tlsConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return m
}

func text(s string) func(w io.Writer) {
	return func(w io.Writer) { _, _ = io.WriteString(w, s) }
}

// otherMetrics are lines of /metrics around the metric, as kube-apiserver v1.37.0 answers them.
const otherMetrics = `# HELP apiserver_encryption_config_controller_automatic_reloads_total [ALPHA] Total number of reload successes and failures of encryption configuration split by apiserver identity.
# TYPE apiserver_encryption_config_controller_automatic_reloads_total counter
apiserver_encryption_config_controller_automatic_reloads_total{apiserver_id_hash="sha256:59fc4b3c",status="success"} 1
apiserver_request_total{code="200",component="apiserver",group="",resource="secrets",scope="resource",subresource="",verb="GET",version="v1"} 12
`

func TestLoadedEncryptionConfigReadsTheHashOfTheMetric(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, body, want string
	}{
		{
			name: "as kube-apiserver answers it",
			body: otherMetrics +
				"# HELP " + theMetric + " [ALPHA] Information about the last applied encryption configuration with hash as label, split by apiserver identity.\n" +
				"# TYPE " + theMetric + " gauge\n" +
				theMetric + `{apiserver_id_hash="sha256:59fc4b3c",hash="` + loadedHash + `"} 1` + "\n" +
				"process_open_fds 42\n",
			want: loadedHash,
		},
		{
			name: "with the labels in another order, spaces, and a label value with escapes",
			body: theMetric + `{ hash="` + loadedHash + `" , apiserver_id_hash="a \"b\" \\ hash=\"sha256:00\"\n"} 1` + "\n",
			want: loadedHash,
		},
		{
			name: "as the last line, without a line feed",
			body: otherMetrics + theMetric + `{apiserver_id_hash="x",hash="` + loadedHash + `"} 1`,
			want: loadedHash,
		},
		{
			name: "after a long answer",
			body: strings.Repeat(`apiserver_request_duration_seconds_bucket{component="apiserver",le="0.05",resource="configmaps",verb="LIST"} 3`+"\n", 30000) +
				theMetric + `{apiserver_id_hash="x",hash="` + loadedHash + `"} 1` + "\n",
			want: loadedHash,
		},
		{
			name: "without the metric, as a server without an encryption configuration answers",
			body: otherMetrics,
			want: "",
		},
		{
			name: "with only a metric whose name begins with that of the metric",
			body: theMetric + `_other{hash="sha256:00"} 1` + "\n",
			want: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newMetricsServer(t, http.StatusOK, text(tc.body))
			got, err := New().LoadedEncryptionConfig(ctx, server.address, "example.com", server.tlsConfig)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("the loaded configuration is %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadedEncryptionConfigAsksForMetricsInTheTextFormat(t *testing.T) {
	server := newMetricsServer(t, http.StatusOK, text(otherMetrics))
	if _, err := New().LoadedEncryptionConfig(context.Background(), server.address, "example.com",
		server.tlsConfig); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.requests) != 1 {
		t.Fatalf("the server got %d requests", len(server.requests))
	}
	request := server.requests[0]
	if request.Method != http.MethodGet || request.URL.Path != "/metrics" {
		t.Errorf("the request is %s %s, want GET /metrics", request.Method, request.URL.Path)
	}
	if accept := request.Header.Get("Accept"); !strings.HasPrefix(accept, "text/plain") {
		t.Errorf("the request accepts %q, want the text format", accept)
	}
}

func TestLoadedEncryptionConfigFailsWhenTheServerDoesNotAnswerWithItsMetrics(t *testing.T) {
	ctx := context.Background()
	series := theMetric + `{apiserver_id_hash="x",hash="` + loadedHash + `"} 1` + "\n"
	for _, tc := range []struct {
		name   string
		status int
		body   func(w io.Writer)
	}{
		{name: "an answer with the status 500", status: http.StatusInternalServerError, body: text(series)},
		{name: "an answer with the status 403", status: http.StatusForbidden, body: text(series)},
		{name: "two series of the metric", status: http.StatusOK, body: text(series + strings.Replace(series, `"x"`, `"y"`, 1))},
		{name: "the metric without the label hash", status: http.StatusOK,
			body: text(theMetric + `{apiserver_id_hash="x"} 1` + "\n")},
		{name: "the metric with a value that does not end", status: http.StatusOK,
			body: text(theMetric + `{apiserver_id_hash="x",hash="` + loadedHash + "\n")},
		{name: "a line longer than a mebibyte", status: http.StatusOK,
			body: text("# HELP x " + strings.Repeat("y", 2<<20) + "\n" + series)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newMetricsServer(t, tc.status, tc.body)
			got, err := New().LoadedEncryptionConfig(ctx, server.address, "example.com", server.tlsConfig)
			if err == nil {
				t.Errorf("the loaded configuration is %q, want an error", got)
			}
		})
	}

	t.Run("a server that does not answer", func(t *testing.T) {
		server := newMetricsServer(t, http.StatusOK, text(series))
		_, tlsConfig := server.address, server.tlsConfig
		if _, err := New().LoadedEncryptionConfig(ctx, "127.0.0.1:1", "example.com", tlsConfig); err == nil {
			t.Error("no error")
		}
	})
}

func TestLoadedEncryptionConfigVerifiesTheServerUnderTheServerName(t *testing.T) {
	ctx := context.Background()
	series := theMetric + `{apiserver_id_hash="x",hash="` + loadedHash + `"} 1` + "\n"
	server := newMetricsServer(t, http.StatusOK, text(series))

	if _, err := New().LoadedEncryptionConfig(ctx, server.address, "another.example.org", server.tlsConfig); err == nil {
		t.Error("a server whose certificate is not valid for the server name was accepted")
	}
	withAnotherName := server.tlsConfig.Clone()
	withAnotherName.ServerName = "another.example.org"
	got, err := New().LoadedEncryptionConfig(ctx, server.address, "example.com", withAnotherName)
	if err != nil {
		t.Fatalf("the server name of the TLS configuration was used in place of the one given: %v", err)
	}
	if got != loadedHash {
		t.Errorf("the loaded configuration is %q", got)
	}
	if withAnotherName.ServerName != "another.example.org" {
		t.Error("the TLS configuration that was passed was changed")
	}
	untrusted := &tls.Config{MinVersion: tls.VersionTLS12}
	if _, err := New().LoadedEncryptionConfig(ctx, server.address, "example.com", untrusted); err == nil {
		t.Error("a server whose certificate is not trusted was accepted")
	}
}
