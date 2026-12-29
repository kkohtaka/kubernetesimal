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

package etcdclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"time"
)

// clusterVersionTimeout is how long ClusterVersion waits for an answer, as long as a health check does.
const clusterVersionTimeout = 2 * time.Second

// maxVersionAnswerLength is the most of an answer of /version that ClusterVersion reads.
const maxVersionAnswerLength = 4096

func (c *Client) ClusterVersion(ctx context.Context, address string, tlsConfig *tls.Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, clusterVersionTimeout)
	defer cancel()
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, fmt.Sprintf("https://%s/version", address), nil)
	if err != nil {
		return "", err
	}
	// A transport of its own is used for one request only, so it keeps no connection open afterwards.
	transport := &nethttp.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&nethttp.Client{Transport: transport}).Do(req)
	if err != nil {
		return "", fmt.Errorf("unable to get the version of etcd: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != nethttp.StatusOK {
		return "", fmt.Errorf("unable to get the version of etcd: /version answered with the HTTP status %d",
			resp.StatusCode)
	}
	var answer struct {
		Cluster string `json:"etcdcluster"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxVersionAnswerLength)).Decode(&answer); err != nil {
		return "", fmt.Errorf("unable to read the answer of /version: %w", err)
	}
	return answer.Cluster, nil
}
