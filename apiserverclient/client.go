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

// Package apiserverclient is how the operator talks to the API server of a control plane. The controllers use the
// interface, so that tests can replace the API server.
package apiserverclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"syscall"
	"time"
)

// requestTimeout is how long a request to an API server may take, so that one that does not answer does not hold up
// the operator.
const requestTimeout = 5 * time.Second

// Interface is what the operator asks of the API server of a control plane. Each request is made to a server URL,
// such as https://host:6443, with a TLS configuration that says which server is accepted and how the operator
// authenticates.
type Interface interface {
	// Ready reports whether a request for /readyz at the server is answered with the HTTP status 200. A server that
	// answers with another status is not ready, and is not an error. A request that gets no answer, for whatever
	// reason, is not ready and returns an error, of which IsRefused says whether its connection was refused or reset.
	Ready(ctx context.Context, server string, tlsConfig *tls.Config) (bool, error)

	// Version returns the gitVersion that a request for /version at the server is answered with. It returns an
	// error when the server does not answer with a version.
	Version(ctx context.Context, server string, tlsConfig *tls.Config) (string, error)

	// LoadedEncryptionConfig returns the hash of the encryption configuration that the API server at an address,
	// given as host:port, reports that it has loaded, in the label hash of the metric
	// apiserver_encryption_config_controller_last_config_info of its /metrics, such as "sha256:<hexadecimal>". The
	// certificate of the server is verified under serverName. It returns "" when the server reports no such metric,
	// as a server that was started without an encryption configuration does, and an error when the server does not
	// answer with its metrics.
	LoadedEncryptionConfig(ctx context.Context, address, serverName string, tlsConfig *tls.Config) (string, error)
}

// Client talks to API servers over the network.
type Client struct {
	// timeout is how long a request for /readyz may take. Zero means requestTimeout.
	timeout time.Duration
}

var _ Interface = (*Client)(nil)

// New returns a Client.
func New() *Client {
	return &Client{}
}

func (c *Client) Ready(ctx context.Context, server string, tlsConfig *tls.Config) (bool, error) {
	timeout := c.timeout
	if timeout == 0 {
		timeout = requestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, server+"/readyz", nil)
	if err != nil {
		return false, err
	}
	// A transport of its own is used for one request only, so it keeps no connection open afterwards, and a request
	// that is made again opens a new connection.
	transport := &nethttp.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&nethttp.Client{Transport: transport}).Do(req)
	if err != nil {
		return false, fmt.Errorf("unable to ask %s whether it is ready: %w", server, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == nethttp.StatusOK, nil
}

// IsRefused reports whether an error of Ready says that the connection of the request was refused or reset, as a
// port that is closed, or that is being closed, refuses it.
func IsRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
}

func (c *Client) Version(ctx context.Context, server string, tlsConfig *tls.Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, server+"/version", nil)
	if err != nil {
		return "", err
	}
	// A transport of its own is used for one request only, so it keeps no connection open afterwards.
	transport := &nethttp.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&nethttp.Client{Transport: transport}).Do(req)
	if err != nil {
		return "", fmt.Errorf("unable to ask %s for its version: %w", server, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != nethttp.StatusOK {
		return "", fmt.Errorf("%s answered a request for its version with the HTTP status %d", server, resp.StatusCode)
	}
	var version struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&version); err != nil {
		return "", fmt.Errorf("unable to read the version that %s answered with: %w", server, err)
	}
	if version.GitVersion == "" {
		return "", errors.New(server + " answered a request for its version without a gitVersion")
	}
	return version.GitVersion, nil
}
