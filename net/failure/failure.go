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

// Package failure says why a request to a server failed, in words that stay the same while the cause stays the same.
package failure

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
)

// The descriptions of the causes of a failed request. None of them holds a port, an address, or a time, so that two
// failures of the same cause are described alike (ETCD-115).
const (
	Refused           = "the connection to the member was refused"
	NoAnswerInTime    = "the member did not answer in time"
	UnknownAuthority  = "the member presented a certificate that is not signed by the authority of the cluster"
	Expired           = "the member presented a certificate that has expired or is not valid yet"
	WrongName         = "the member presented a certificate that is not valid for its name"
	CertificateRefuse = "the member presented a certificate that the operator does not accept"
	ClientRefused     = "the member did not accept the client certificate of the operator"
	HandshakeFailed   = "the TLS handshake with the member failed"
	Closed            = "the member closed the connection"
	Unreachable       = "the member cannot be reached"
	Cancelled         = "the request to the member was cancelled"
	Failed            = "the request to the member failed"
)

// cause is one cause of a failure: how it is recognized, by the errors that it wraps or by the text that its error
// holds, and how it is described. gRPC keeps only the text of the error of a connection, so a cause is recognized by
// either.
type cause struct {
	is          func(err error) bool
	texts       []string
	description string
}

// causes are the causes of a failure, the more specific first: a failure to connect that ends in a timeout is
// described by the failure to connect.
var causes = []cause{
	{
		is:          func(err error) bool { return errors.As(err, new(x509.UnknownAuthorityError)) },
		texts:       []string{"x509: certificate signed by unknown authority"},
		description: UnknownAuthority,
	},
	{
		is: func(err error) bool {
			var invalid x509.CertificateInvalidError
			return errors.As(err, &invalid) && invalid.Reason == x509.Expired
		},
		texts:       []string{"x509: certificate has expired or is not yet valid"},
		description: Expired,
	},
	{
		is:          func(err error) bool { return errors.As(err, new(x509.HostnameError)) },
		texts:       []string{"x509: certificate is valid for", "x509: certificate is not valid for any names"},
		description: WrongName,
	},
	{
		is:          func(err error) bool { return errors.As(err, new(x509.CertificateInvalidError)) },
		texts:       []string{"x509:", "tls: failed to verify certificate"},
		description: CertificateRefuse,
	},
	{
		is: func(err error) bool {
			alert := remoteAlert(err)
			for _, refused := range clientCertificateAlerts {
				if alert == refused {
					return true
				}
			}
			return false
		},
		texts:       prefixed("remote error: ", clientCertificateAlerts),
		description: ClientRefused,
	},
	{
		is:          func(err error) bool { return remoteAlert(err) != "" },
		texts:       []string{"remote error: tls:", "tls: handshake failure"},
		description: HandshakeFailed,
	},
	{
		is:          func(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) },
		texts:       []string{"connection refused"},
		description: Refused,
	},
	{
		is: func(err error) bool {
			return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		},
		texts:       []string{"connection reset by peer", "EOF", "broken pipe"},
		description: Closed,
	},
	{
		is: func(err error) bool {
			return errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH)
		},
		texts:       []string{"no route to host", "network is unreachable"},
		description: Unreachable,
	},
	{
		is: func(err error) bool {
			var netErr net.Error
			return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
				(errors.As(err, &netErr) && netErr.Timeout())
		},
		texts:       []string{"deadline exceeded", "DeadlineExceeded", "i/o timeout", "Timeout exceeded", "timeout"},
		description: NoAnswerInTime,
	},
	{
		is:          func(err error) bool { return errors.Is(err, context.Canceled) },
		texts:       []string{"context canceled", "code = Canceled"},
		description: Cancelled,
	},
}

// clientCertificateAlerts are the alerts with which a server that does not accept the client certificate ends a TLS
// handshake.
var clientCertificateAlerts = []string{
	"tls: bad certificate", "tls: certificate required", "tls: unknown certificate authority",
	"tls: expired certificate", "tls: unsupported certificate", "tls: certificate revoked",
}

// remoteAlert returns the alert with which the server ended a TLS handshake, which crypto/tls reports as a net.OpError
// of the operation "remote error", or nothing.
func remoteAlert(err error) string {
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "remote error" || op.Err == nil {
		return ""
	}
	return op.Err.Error()
}

// prefixed returns the texts, each with a prefix.
func prefixed(prefix string, texts []string) []string {
	result := make([]string, 0, len(texts))
	for _, t := range texts {
		result = append(result, prefix+t)
	}
	return result
}

// Describe says why a request failed. It returns the same text for two errors of the same cause, whatever ports,
// addresses of the client's end, or times they hold (ETCD-115). An error of no known cause is described as a request
// that failed, without its text, which may hold such values. No error is described as nothing.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	for _, c := range causes {
		if c.is != nil && c.is(err) {
			return c.description
		}
		for _, t := range c.texts {
			if strings.Contains(text, t) {
				return c.description
			}
		}
	}
	return Failed
}
