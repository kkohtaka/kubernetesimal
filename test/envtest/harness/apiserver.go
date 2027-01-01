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

package harness

import (
	"context"
	"crypto/tls"
	"errors"
	"sync"
	"time"

	"github.com/kkohtaka/kubernetesimal/apiserverclient"
)

const (
	APIServerMethodReady   = "Ready"
	APIServerMethodVersion = "Version"
	// APIServerMethodLoadedEncryptionConfig is the request for /metrics, from whose answer the operator reads the
	// hash of the encryption configuration that the server has loaded. Its APIServerCall.Server is the address of the
	// request, given as host:port.
	APIServerMethodLoadedEncryptionConfig = "LoadedEncryptionConfig"
)

// APIServerCall is one request that the operator made to the API server of a control plane. Server is the URL that
// it was made to. Refused is the error with which the operator refused the certificate that the server presented, or
// nil when no certificate was presented or the operator accepted it. At is when the request was made.
type APIServerCall struct {
	Method    string
	Server    string
	TLSConfig *tls.Config
	Refused   error
	At        time.Time
}

// errNoAnswer is what a request to an API server that does not answer fails with.
var errNoAnswer = errors.New("the fake API server does not answer")

// FakeAPIServer stands in for the API servers of the control planes, which envtest does not run. It records every
// request, and answers it with what the test decides. Until a test decides otherwise, nothing answers: no server is
// ready, and none answers with a version.
//
// As FakeEtcdClient does, it can make the server at a URL present a certificate. Every request to that URL then starts
// with a real TLS handshake, made with the TLS configuration that the operator passed. When the handshake fails, the
// request fails as it would with a real server, and the test's answer is not asked.
type FakeAPIServer struct {
	mu        sync.Mutex
	calls     []APIServerCall
	presented map[string]tls.Certificate
	ready     func(server string) bool
	version   func(server string) (string, error)
	loaded    func(address string) (string, error)
}

var _ apiserverclient.Interface = (*FakeAPIServer)(nil)

func newFakeAPIServer() *FakeAPIServer {
	return &FakeAPIServer{presented: map[string]tls.Certificate{}}
}

// record records a request, after making the TLS handshake with the server when it presents a certificate. It
// returns the error of a handshake that failed.
func (s *FakeAPIServer) record(method, server string, tlsConfig *tls.Config) error {
	at := time.Now()
	s.mu.Lock()
	certificate, presents := s.presented[server]
	s.mu.Unlock()

	var refused error
	if presents {
		refused = Handshake(tlsConfig, certificate)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, APIServerCall{
		Method:    method,
		Server:    server,
		TLSConfig: tlsConfig,
		Refused:   refused,
		At:        at,
	})
	return refused
}

// accepted records a request as record does, and returns whether the operator accepted the server.
func (s *FakeAPIServer) accepted(method, server string, tlsConfig *tls.Config) bool {
	return s.record(method, server, tlsConfig) == nil
}

// Ready answers whether the server is ready, as AnswerReady decides.
func (s *FakeAPIServer) Ready(_ context.Context, server string, tlsConfig *tls.Config) (bool, error) {
	// A server whose certificate is refused does not answer, which is not an error of Ready.
	if !s.accepted(APIServerMethodReady, server, tlsConfig) {
		return false, nil
	}
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	return ready != nil && ready(server), nil
}

// Version answers with a version, as AnswerVersion decides.
func (s *FakeAPIServer) Version(_ context.Context, server string, tlsConfig *tls.Config) (string, error) {
	if err := s.record(APIServerMethodVersion, server, tlsConfig); err != nil {
		return "", err
	}
	s.mu.Lock()
	version := s.version
	s.mu.Unlock()
	if version == nil {
		return "", errNoAnswer
	}
	return version(server)
}

// LoadedEncryptionConfig answers with the hash of a loaded encryption configuration, as AnswerLoadedEncryptionConfig
// decides. The server is the address, and the TLS configuration that is recorded is tlsConfig with serverName as its
// ServerName, as the operator verifies the server.
func (s *FakeAPIServer) LoadedEncryptionConfig(
	_ context.Context,
	address, serverName string,
	tlsConfig *tls.Config,
) (string, error) {
	verified := tlsConfig.Clone()
	if verified != nil {
		verified.ServerName = serverName
	}
	if err := s.record(APIServerMethodLoadedEncryptionConfig, address, verified); err != nil {
		return "", err
	}
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	if loaded == nil {
		return "", errNoAnswer
	}
	return loaded(address)
}

// AnswerLoadedEncryptionConfig decides what the server at an address, given as host:port, answers a request for the
// hash of its loaded encryption configuration with: a hash, "" for a server that reports none, or an error for one
// that does not answer. nil makes no server answer.
func (s *FakeAPIServer) AnswerLoadedEncryptionConfig(loaded func(address string) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded = loaded
}

// AnswerReady decides whether the server at a URL answers that it is ready. nil makes no server ready.
func (s *FakeAPIServer) AnswerReady(ready func(server string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = ready
}

// AnswerVersion decides what the server at a URL answers a request for its version with. nil makes no server answer.
func (s *FakeAPIServer) AnswerVersion(version func(server string) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version = version
}

// NoVersion is an answer of AnswerVersion: the server does not answer.
func NoVersion(string) (string, error) {
	return "", errNoAnswer
}

// Present makes the server at a URL present a certificate from now on.
func (s *FakeAPIServer) Present(server string, certificate tls.Certificate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.presented[server] = certificate
}

// StopPresenting makes no server present a certificate from now on.
func (s *FakeAPIServer) StopPresenting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.presented = map[string]tls.Certificate{}
}

// CallsTo returns the requests of a method that were made to the server at a URL, in the order they were made.
func (s *FakeAPIServer) CallsTo(method, server string) []APIServerCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var calls []APIServerCall
	for _, call := range s.calls {
		if call.Method == method && call.Server == server {
			calls = append(calls, call)
		}
	}
	return calls
}

// reset makes the fake answer as it does when the suite starts. It keeps what it recorded.
func (s *FakeAPIServer) reset() {
	s.AnswerReady(nil)
	s.AnswerVersion(nil)
	s.AnswerLoadedEncryptionConfig(nil)
	s.StopPresenting()
}
