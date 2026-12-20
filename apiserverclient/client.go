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
)

// Interface is what the operator asks of the API server of a control plane. Each request is made to a server URL,
// such as https://host:6443, with a TLS configuration that says which server is accepted and how the operator
// authenticates.
type Interface interface {
	// Ready reports whether a request for /readyz at the server is answered with the HTTP status 200. A server that
	// does not answer, or that answers with another status, is not ready, and is not an error.
	Ready(ctx context.Context, server string, tlsConfig *tls.Config) (bool, error)

	// Version returns the gitVersion that a request for /version at the server is answered with. It returns an
	// error when the server does not answer with a version.
	Version(ctx context.Context, server string, tlsConfig *tls.Config) (string, error)
}
