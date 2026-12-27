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


package failure_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/kkohtaka/kubernetesimal/net/failure"
)

// dialError is the error of a connection from a port of the operator's end to a member that failed with errno.
func dialError(port int, errno syscall.Errno) error {
	return &url.Error{Op: "Get", URL: "https://10.0.0.2:2379/health", Err: &net.OpError{
		Op:     "dial",
		Net:    "tcp",
		Source: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: port},
		Addr:   &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 2379},
		Err:    os.NewSyscallError("connect", errno),
	}}
}

// grpcError is an error of gRPC, which carries the error of the connection only as text.
func grpcError(port int, cause string) error {
	return fmt.Errorf("unable to get the status of the etcd member at https://10.0.0.2:2379: rpc error: code = "+
		"Unavailable desc = connection error: desc = \"transport: Error while dialing: dial tcp 10.0.0.1:%d->"+
		"10.0.0.2:2379: %s\"", port, cause)
}

// expired is a certificate that has expired, at a time of the check.
func expired(now string) error {
	return &tls.CertificateVerificationError{Err: x509.CertificateInvalidError{
		Reason: x509.Expired,
		Detail: fmt.Sprintf("current time %s is after 2026-12-27T17:56:53Z", now),
	}}
}

func TestDescribeSaysWhyARequestFailed(t *testing.T) {
	for _, tc := range []struct {
		name string
		// errs are errors of the same cause, which differ in their ports or times.
		errs []error
		// want are words that the description has, and unwanted words that it does not have.
		want, unwanted []string
	}{
		{
			name: "[ETCD-115] a connection that was refused",
			errs: []error{
				dialError(54321, syscall.ECONNREFUSED), dialError(54322, syscall.ECONNREFUSED),
				grpcError(43210, "connect: connection refused"),
			},
			want:     []string{"refused"},
			unwanted: []string{"54321", "54322", "43210"},
		},
		{
			name: "[ETCD-115] no answer in time",
			errs: []error{
				context.DeadlineExceeded,
				&url.Error{Op: "Get", URL: "https://10.0.0.2:2379/health", Err: context.DeadlineExceeded},
				errors.New("rpc error: code = DeadlineExceeded desc = context deadline exceeded"),
				&net.OpError{Op: "read", Net: "tcp", Source: &net.TCPAddr{Port: 50000}, Err: os.ErrDeadlineExceeded},
			},
			want:     []string{"in time"},
			unwanted: []string{"50000"},
		},
		{
			name: "[ETCD-115] a certificate of the member that is not signed by the authority",
			errs: []error{
				&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
				grpcError(43211, "transport: authentication handshake failed: tls: failed to verify certificate: "+
					"x509: certificate signed by unknown authority"),
			},
			want:     []string{"certificate", "authority"},
			unwanted: []string{"43211"},
		},
		{
			name:     "[ETCD-115] a certificate of the member that has expired, checked at two times",
			errs:     []error{expired("2026-12-27T18:00:01Z"), expired("2026-12-27T18:00:06Z")},
			want:     []string{"certificate", "expired"},
			unwanted: []string{"18:00", "2026"},
		},
		{
			name: "[ETCD-115] a certificate of the member that is not valid for its name",
			errs: []error{
				&tls.CertificateVerificationError{Err: x509.HostnameError{
					Certificate: &x509.Certificate{DNSNames: []string{"other.ns.svc"}}, Host: "member.ns.svc",
				}},
				errors.New("tls: failed to verify certificate: x509: certificate is valid for other.ns.svc, " +
					"not member.ns.svc"),
			},
			want: []string{"certificate", "name"},
		},
		{
			name: "[ETCD-115] a client certificate that the member does not accept",
			errs: []error{
				&net.OpError{Op: "remote error", Source: &net.TCPAddr{Port: 50001}, Err: errors.New("tls: bad certificate")},
				errors.New("read tcp 10.0.0.1:50002->10.0.0.2:2379: remote error: tls: certificate required"),
				errors.New("remote error: tls: unknown certificate authority"),
			},
			want:     []string{"client certificate"},
			unwanted: []string{"50001", "50002"},
		},
		{
			name: "[ETCD-115] a connection that the member closed",
			errs: []error{
				dialError(54323, syscall.ECONNRESET),
				&url.Error{Op: "Get", URL: "https://10.0.0.2:2379/health", Err: io.EOF},
			},
			want:     []string{"closed"},
			unwanted: []string{"54323"},
		},
		{
			name:     "[ETCD-115] a member that cannot be reached",
			errs:     []error{dialError(54324, syscall.EHOSTUNREACH), dialError(54325, syscall.ENETUNREACH)},
			want:     []string{"reach"},
			unwanted: []string{"54324", "54325"},
		},
		{
			name: "[ETCD-115] an error of no known cause, which is left out",
			errs: []error{
				errors.New("something odd happened on 10.0.0.1:54326"),
				errors.New("something odd happened on 10.0.0.1:54327"),
			},
			want:     []string{"failed"},
			unwanted: []string{"54326", "54327", "odd"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := failure.Describe(tc.errs[0])
			for _, err := range tc.errs {
				got := failure.Describe(err)
				if got != first {
					t.Errorf("%q is described as %q, and %q as %q, want the same description for the same cause",
						tc.errs[0], first, err, got)
				}
			}
			for _, word := range tc.want {
				if !strings.Contains(first, word) {
					t.Errorf("the description %q does not say %q", first, word)
				}
			}
			for _, word := range tc.unwanted {
				if strings.Contains(first, word) {
					t.Errorf("the description %q has %q", first, word)
				}
			}
		})
	}
}

func TestDescribeOfNoErrorIsEmpty(t *testing.T) {
	if got := failure.Describe(nil); got != "" {
		t.Errorf("no error is described as %q, want nothing", got)
	}
}
