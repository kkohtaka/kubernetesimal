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

package election

import (
	"strings"
	"testing"
	"time"
)

// The failed request of issue #637: a Put of the client of ETCD-195 that waited five seconds while the cluster had no
// leader. AuthInfo 'tls' only says that the connection was a TLS connection.
const deadlineExceeded = `round 1: {"level":"warn","ts":"2026-12-28T00:14:42.003Z","logger":"etcd-client",` +
	`"caller":"v3/retry_interceptor.go:68","msg":"retrying of unary invoker failed",` +
	`"target":"etcd-endpoints://0xc000/cp-etcd.e2e-etcd.svc:2379","peer":"Peer{Addr: 'cluster-service:2379', ` +
	`LocalAddr: 'client-pod:45006', AuthInfo: 'tls'}","method":"/etcdserverpb.KV/Put","attempt":0,` +
	`"error":"rpc error: code = DeadlineExceeded desc = context deadline exceeded"} ` +
	`Error: context deadline exceeded`

// The client of ETCD-195 waits five seconds for an answer.
const etcdctlWait = 5 * time.Second

// at is a time on 2026-12-28 in UTC, in hours, minutes, and seconds.
func at(clock string) time.Time {
	t, err := time.Parse(time.DateTime, "2026-12-28 "+clock)
	if err != nil {
		panic(err)
	}
	return t
}

// requests are requests of a client, one a line: the time it was sent, and OK or the error.
func requests(lines ...string) []Request {
	var rs []Request
	for _, line := range lines {
		clock, result, _ := strings.Cut(line, " ")
		r := Request{Sent: at(clock).Unix(), OK: result == "OK"}
		if !r.OK {
			r.Error = result
		}
		rs = append(rs, r)
	}
	return rs
}

var (
	// before and after are the readings of the raft terms of #637, at the start and at the end of the replacement.
	before = Terms{At: at("00:11:13"), Terms: []string{"3", "3", "3"}}
	after  = Terms{At: at("00:19:00"), Terms: []string{"4", "4", "4"}}
	// failedOnce are the requests of #637 around its failure.
	failedOnce = requests("00:14:35 OK", "00:14:36 "+deadlineExceeded, "00:14:43 OK", "00:14:44 OK")
)

func TestExcused(t *testing.T) {
	for _, tc := range []struct {
		name          string
		requests      []Request
		before, after Terms
		wait          time.Duration
		want          bool
		reason        string
	}{
		{
			name:     "the failure of #637",
			requests: failedOnce,
			before:   before, after: after, wait: etcdctlWait,
			want: true,
		},
		{
			name:     "two failures of the client of ETCD-195, six seconds apart, while the cluster had no leader",
			requests: requests("00:14:36 "+deadlineExceeded, "00:14:42 "+deadlineExceeded, "00:14:48 OK"),
			before:   before, after: after, wait: etcdctlWait,
			want: true,
		},
		{
			name: "failures of the client of CP-024 within twelve seconds",
			requests: requests("00:14:30 Unable to connect to the server: net/http: request canceled "+
				"(Client.Timeout exceeded while awaiting headers)", "00:14:33 OK",
				"00:14:36 Error from server: etcdserver: leader changed",
				"00:14:42 Error from server: etcdserver: request timed out, possibly due to connection lost",
				"00:14:45 OK"),
			before: before, after: after, wait: 10 * time.Second,
			want: true,
		},
		{
			name:     "the raft term did not change",
			requests: failedOnce,
			before:   before, after: Terms{At: after.At, Terms: []string{"3", "3", "3"}},
			wait:   etcdctlWait,
			reason: "the raft term",
		},
		{
			name:     "the raft term changed before the replacement started, and stayed the same during it",
			requests: failedOnce,
			before:   Terms{At: before.At, Terms: []string{"4", "4", "4"}}, after: after,
			wait:   etcdctlWait,
			reason: "the raft term",
		},
		{
			name:     "a member named no raft term before the replacement",
			requests: failedOnce,
			before:   Terms{At: before.At, Terms: []string{"3", "", "3"}}, after: after,
			wait:   etcdctlWait,
			reason: "the raft term",
		},
		{
			name:     "the members could not be asked after the replacement",
			requests: failedOnce,
			before:   before, after: Terms{At: after.At},
			wait:   etcdctlWait,
			reason: "the raft term",
		},
		{
			name:     "a member named a raft term that is not a number",
			requests: failedOnce,
			before:   before, after: Terms{At: after.At, Terms: []string{"4", "unknown", "4"}},
			wait:   etcdctlWait,
			reason: "the raft term",
		},
		{
			name: "the failures are spread over more than seven seconds",
			requests: requests("00:14:36 "+deadlineExceeded, "00:14:37 OK", "00:14:44 "+deadlineExceeded,
				"00:14:50 OK"),
			before: before, after: after, wait: etcdctlWait,
			reason: "seconds",
		},
		{
			name: "two windows of failures, each short",
			requests: requests("00:13:00 "+deadlineExceeded, "00:13:06 OK", "00:14:36 "+deadlineExceeded,
				"00:14:42 OK"),
			before: before, after: after, wait: etcdctlWait,
			reason: "seconds",
		},
		{
			name:     "a failure before the raft terms were read at the start",
			requests: requests("00:11:12 "+deadlineExceeded, "00:11:18 OK"),
			before:   before, after: after, wait: etcdctlWait,
			reason: "between",
		},
		{
			name:     "a failure after the raft terms were read at the end",
			requests: requests("00:19:01 "+deadlineExceeded, "00:19:07 OK"),
			before:   before, after: after, wait: etcdctlWait,
			reason: "between",
		},
		{
			name:     "no request succeeded after the failures",
			requests: requests("00:14:35 OK", "00:14:36 "+deadlineExceeded),
			before:   before, after: after, wait: etcdctlWait,
			reason: "succeeded after",
		},
		{
			name: "a failure that names TLS",
			requests: requests("00:14:36 round 1: {\"level\":\"warn\",\"msg\":\"retrying of unary invoker failed\","+
				"\"error\":\"rpc error: code = Unavailable desc = connection error: desc = \\\"transport: "+
				"authentication handshake failed: remote error: tls: bad certificate\\\"\"}",
				"00:14:42 OK"),
			before: before, after: after, wait: etcdctlWait,
			reason: "certificate or TLS",
		},
		{
			name:     "a failure that names a certificate",
			requests: requests("00:14:36 Unable to connect to the server: x509: certificate has expired", "00:14:42 OK"),
			before:   before, after: after, wait: 10 * time.Second,
			reason: "certificate or TLS",
		},
		{
			name:     "a failure of a TLS handshake that timed out",
			requests: requests("00:14:36 Unable to connect to the server: net/http: TLS handshake timeout", "00:14:42 OK"),
			before:   before, after: after, wait: 10 * time.Second,
			reason: "certificate or TLS",
		},
		{
			name:     "no request failed",
			requests: requests("00:14:35 OK", "00:14:36 OK"),
			before:   before, after: after, wait: etcdctlWait,
			reason: "no request failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := Excused(tc.requests, tc.before, tc.after, tc.wait)
			if got != tc.want {
				t.Fatalf("Excused() = %t (%s), want %t", got, reason, tc.want)
			}
			if !tc.want && !strings.Contains(reason, tc.reason) {
				t.Errorf("Excused() gave the reason %q, want one that says %q", reason, tc.reason)
			}
		})
	}
}

func TestPeriod(t *testing.T) {
	if got, want := Period(etcdctlWait), 7*time.Second; got != want {
		t.Errorf("Period(%v) = %v, want %v (ETCD-195)", etcdctlWait, got, want)
	}
	if got, want := Period(10*time.Second), 12*time.Second; got != want {
		t.Errorf("Period(10s) = %v, want %v (CP-024)", got, want)
	}
}
