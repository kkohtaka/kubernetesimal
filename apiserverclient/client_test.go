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
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// newServer starts an HTTPS server that answers /readyz with a status and /version with a body, and returns it with a
// TLS configuration that trusts it.
func newServer(t *testing.T, readyStatus, versionStatus int, versionBody string) (*httptest.Server, *tls.Config) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(readyStatus)
		case "/version":
			w.WriteHeader(versionStatus)
			_, _ = fmt.Fprint(w, versionBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return server, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func TestReady(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		status int
		want   bool
	}{
		{name: "200 is ready", status: http.StatusOK, want: true},
		{name: "500 is not ready", status: http.StatusInternalServerError, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, config := newServer(t, tc.status, http.StatusOK, "{}")
			got, err := New().Ready(ctx, server.URL, config)
			if err != nil || got != tc.want {
				t.Errorf("Ready returned %v, %v, want %v", got, err, tc.want)
			}
		})
	}

}

// TestReadyOpensNewConnections verifies that each request for /readyz opens a connection of its own, so that a request
// that is made again can reach another replica behind the Service (CP-062).
func TestReadyOpensNewConnections(t *testing.T) {
	var mu sync.Mutex
	opened := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			mu.Lock()
			opened++
			mu.Unlock()
		}
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	config := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}

	c := New()
	for range 2 {
		if got, err := c.Ready(context.Background(), server.URL, config); err != nil || got {
			t.Fatalf("Ready returned %v, %v", got, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if opened != 2 {
		t.Errorf("[CP-062] two requests opened %d connections, want 2", opened)
	}
}

// TestReadyTimeout verifies that a request for /readyz that gets no answer within five seconds ends then (CP-062).
func TestReadyTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	began := time.Now()
	got, err := New().Ready(context.Background(), server.URL, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	took := time.Since(began)
	if err == nil || got || IsRefused(err) {
		t.Errorf("Ready returned %v, %v", got, err)
	}
	if took < 5*time.Second || took > 6*time.Second {
		t.Errorf("[CP-062] the request ended after %v, want five seconds", took)
	}
}

// TestReadyFailures verifies that a request for /readyz that gets no answer is not ready and returns an error, of
// which IsRefused says whether its connection was refused or reset (CP-062).
func TestReadyFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("[CP-062] a server that is not trusted is not ready, and is no refused connection", func(t *testing.T) {
		server, _ := newServer(t, http.StatusOK, http.StatusOK, "{}")
		got, err := New().Ready(ctx, server.URL, &tls.Config{MinVersion: tls.VersionTLS12})
		if err == nil || got || IsRefused(err) {
			t.Errorf("Ready returned %v, %v", got, err)
		}
	})

	t.Run("[CP-062] a connection that is refused is not ready, and is a refused connection", func(t *testing.T) {
		server, config := newServer(t, http.StatusOK, http.StatusOK, "{}")
		server.Close()
		got, err := New().Ready(ctx, server.URL, config)
		if err == nil || got || !IsRefused(err) {
			t.Errorf("Ready returned %v, %v", got, err)
		}
	})

	t.Run("[CP-062] a connection that is reset is not ready, and is a refused connection", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				// A linger of zero makes Close send a reset.
				_ = conn.(*net.TCPConn).SetLinger(0)
				_ = conn.Close()
			}
		}()
		got, err := New().Ready(ctx, "https://"+listener.Addr().String(), &tls.Config{MinVersion: tls.VersionTLS12})
		if err == nil || got || !IsRefused(err) {
			t.Errorf("Ready returned %v, %v", got, err)
		}
	})

	t.Run("[CP-062] a server that does not answer in time is not ready, and is no refused connection",
		func(t *testing.T) {
			release := make(chan struct{})
			server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				<-release
			}))
			t.Cleanup(server.Close)
			t.Cleanup(func() { close(release) })
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			c := &Client{timeout: 100 * time.Millisecond}
			got, err := c.Ready(ctx, server.URL, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
			if err == nil || got || IsRefused(err) {
				t.Errorf("Ready returned %v, %v", got, err)
			}
		})

	t.Run("a URL that cannot be requested is not ready", func(t *testing.T) {
		if got, err := New().Ready(ctx, "://", nil); err == nil || got || IsRefused(err) {
			t.Errorf("Ready returned %v, %v", got, err)
		}
	})
}

func TestVersion(t *testing.T) {
	ctx := context.Background()

	t.Run("returns the gitVersion", func(t *testing.T) {
		server, config := newServer(t, http.StatusOK, http.StatusOK, `{"major":"1","gitVersion":"v1.37.0"}`)
		got, err := New().Version(ctx, server.URL, config)
		if err != nil || got != "v1.37.0" {
			t.Errorf("Version returned %q, %v", got, err)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "fails on a status other than 200", status: http.StatusForbidden, body: `{"gitVersion":"v1.37.0"}`},
		{name: "fails on a body that is not JSON", status: http.StatusOK, body: "not json"},
		{name: "fails on a body without a gitVersion", status: http.StatusOK, body: `{"major":"1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, config := newServer(t, http.StatusOK, tc.status, tc.body)
			if got, err := New().Version(ctx, server.URL, config); err == nil {
				t.Errorf("Version returned %q without an error", got)
			}
		})
	}

	t.Run("fails on a server that is not trusted", func(t *testing.T) {
		server, _ := newServer(t, http.StatusOK, http.StatusOK, `{"gitVersion":"v1.37.0"}`)
		if got, err := New().Version(ctx, server.URL, &tls.Config{MinVersion: tls.VersionTLS12}); err == nil {
			t.Errorf("Version returned %q without an error", got)
		}
	})

	t.Run("fails on a URL that cannot be requested", func(t *testing.T) {
		if got, err := New().Version(ctx, "://", nil); err == nil {
			t.Errorf("Version returned %q without an error", got)
		}
	})
}
