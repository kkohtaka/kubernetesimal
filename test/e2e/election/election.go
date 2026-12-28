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

// Package election decides whether the requests that failed in the end-to-end checks of ETCD-195 and CP-024 are the
// election of a new leader that the replacement of certificates did not cause, which those requirements except: the
// raft term of the cluster changed while the certificates were replaced, all the failed requests were sent within one
// period of the client's wait for an answer plus twice the election timeout, a request that was sent after them
// succeeded, and none of them names a certificate or TLS.
//
// What it cannot tell: the raft terms are read once at the start and once at the end of the replacement, so a change
// of the term shows that an election took place during the replacement, not that it took place when the requests
// failed. The journal of etcd that the end-to-end test logs when the term changes shows when it took place. The times
// are whole seconds by the clock of the client, so the bounds are exact only to a second.
package election

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ElectionTimeout is the election timeout of the members: one second, etcd's default, because
// controllers/etcdnode/templates/etcd.yaml.tmpl does not set it. A member waits at most twice that long without
// hearing from the leader before it starts an election.
const ElectionTimeout = time.Second

// tlsSigns mark an error, in lower case, that names a certificate or TLS. "tls:" is how Go's TLS errors start;
// the word tls alone also appears in "AuthInfo: 'tls'", which etcdctl prints for any request over TLS.
var tlsSigns = []string{"tls:", "x509", "certificate", "handshake"}

// Request is one request of a client of an end-to-end test.
type Request struct {
	// Sent is when the request was sent, in whole seconds since the epoch by the clock of the client.
	Sent int64
	// OK is whether the request succeeded, and Error what the client printed when it did not.
	OK    bool
	Error string
}

// Terms is a reading of the raft terms of the members of a cluster.
type Terms struct {
	// At is when the members were asked.
	At time.Time
	// Terms holds the raft term that each member named, or nothing for a member that named none. It is empty when the
	// members could not be asked.
	Terms []string
}

// Period is the longest period over which the requests of a client that waits for an answer for wait may fail
// because of one election: a request that fails was still waiting when the leader was lost, so it was sent at most
// wait before, and the members start an election at most twice the election timeout after they last heard from the
// leader.
func Period(wait time.Duration) time.Duration {
	return wait + 2*ElectionTimeout
}

// highest returns the highest raft term of a reading, or why there is none: when the members could not be asked, or
// a member named no term or one that is not a number.
func highest(r Terms) (uint64, error) {
	if len(r.Terms) == 0 {
		return 0, fmt.Errorf("the members could not be asked")
	}
	var top uint64
	for i, term := range r.Terms {
		n, err := strconv.ParseUint(term, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("member %d named the raft term %q", i, term)
		}
		top = max(top, n)
	}
	return top, nil
}

// Excused reports whether the failed requests of a client that waits for an answer for wait are the election of a
// new leader that ETCD-195 and CP-024 except, given the raft terms read before the replacement, before the client
// sent its first request, and after it. When they are not, it says why.
func Excused(requests []Request, before, after Terms, wait time.Duration) (bool, string) {
	var failed []Request
	for _, r := range requests {
		if !r.OK {
			failed = append(failed, r)
		}
	}
	if len(failed) == 0 {
		return false, "no request failed"
	}

	termBefore, errBefore := highest(before)
	termAfter, errAfter := highest(after)
	switch {
	case errBefore != nil:
		return false, fmt.Sprintf("the raft term before the replacement is not known: %v", errBefore)
	case errAfter != nil:
		return false, fmt.Sprintf("the raft term after the replacement is not known: %v", errAfter)
	case termAfter <= termBefore:
		return false, fmt.Sprintf("the raft term did not change while the certificates were replaced: %d before, %d "+
			"after", termBefore, termAfter)
	}

	first, last := failed[0].Sent, failed[0].Sent
	for _, r := range failed {
		first, last = min(first, r.Sent), max(last, r.Sent)
		if lower := strings.ToLower(r.Error); containsAny(lower, tlsSigns) {
			return false, fmt.Sprintf("the request sent at %d failed with an error that names a certificate or TLS: %s",
				r.Sent, r.Error)
		}
	}
	if first < before.At.Unix() || last > after.At.Unix() {
		return false, fmt.Sprintf("requests failed from %d to %d, not only between the readings of the raft term at "+
			"%d and %d", first, last, before.At.Unix(), after.At.Unix())
	}
	if period := int64(Period(wait) / time.Second); last-first > period {
		return false, fmt.Sprintf("requests failed from %d to %d, over more than %d seconds", first, last, period)
	}
	for _, r := range requests {
		if r.OK && r.Sent > last {
			return true, ""
		}
	}
	return false, fmt.Sprintf("no request that was sent after the last failed request at %d succeeded after it", last)
}

func containsAny(s string, substrings []string) bool {
	for _, sub := range substrings {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
