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

package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	nethttp "net/http"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kkohtaka/kubernetesimal/net/failure"
)

// maxAnswerLength is the most of the body of an answer that Probe reads to say why the answer is not the expected one.
const maxAnswerLength = 1024

type Prober struct {
	url                string
	expectedStatusCode int
	interval           time.Duration
	timeout            time.Duration
	tlsConfig          *tls.Config
	describeAnswer     func(statusCode int, body []byte) string
}

// WithAnswerDescriber makes Probe say why an answer with another status than the expected one is not, with describe,
// given the status and the start of the body. By default, Probe names the status.
func WithAnswerDescriber(describe func(statusCode int, body []byte) string) func(*Prober) {
	return func(p *Prober) {
		p.describeAnswer = describe
	}
}

// describeStatus names the status of an answer.
func describeStatus(statusCode int, _ []byte) string {
	return fmt.Sprintf("the answer has the HTTP status %d", statusCode)
}

func WithTimeout(timeout time.Duration) func(*Prober) {
	return func(p *Prober) {
		p.timeout = timeout
	}
}

func WithTLSConfig(tlsConfig *tls.Config) func(*Prober) {
	return func(p *Prober) {
		p.tlsConfig = tlsConfig
	}
}

func NewProber(
	url string,
	opts ...func(p *Prober),
) *Prober {
	p := &Prober{
		url:                url,
		expectedStatusCode: 200,
		interval:           5 * time.Second,
		timeout:            2 * time.Second,
		describeAnswer:     describeStatus,
	}
	for _, fn := range opts {
		fn(p)
	}
	return p
}

// Once reports whether the URL answers with the expected status. A URL that does not answer does not, and is not an
// error.
func (p *Prober) Once(ctx context.Context) (bool, error) {
	ok, _, err := p.Probe(ctx)
	return ok, err
}

// Probe is Once, and also says why the URL did not answer with the expected status, in words that stay the same while
// the cause stays the same (ETCD-115).
func (p *Prober) Probe(ctx context.Context) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, p.url, nil)
	if err != nil {
		return false, "", err
	}
	client := *nethttp.DefaultClient
	if p.tlsConfig != nil {
		// A transport of its own is used for one request only, so it keeps no connection open afterwards.
		transport := &nethttp.Transport{
			TLSClientConfig:   p.tlsConfig,
			DisableKeepAlives: true,
		}
		defer transport.CloseIdleConnections()
		client.Transport = transport
	}
	resp, err := client.Do(req)
	if err != nil {
		log.FromContext(ctx).Info(
			"Probing was failed.",
			"url", p.url,
			"reason", err,
		)
		return false, failure.Describe(err), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == p.expectedStatusCode {
		return true, "", nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswerLength))
	return false, p.describeAnswer(resp.StatusCode, body), nil
}
