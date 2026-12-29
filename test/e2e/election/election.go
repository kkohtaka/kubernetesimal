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

// Package election decides whether the requests that failed in the end-to-end checks of ETCD-195 and CP-024 failed
// at a time that those requirements except: while a member of the etcd cluster could not write to its disk, or while
// the cluster had no leader (decision 76 of docs/specs/etcd/plan.md).
//
// It asks the journals of etcd.service of the members. A member logs a slow fdatasync when a write to its disk took
// longer than a second, at the end of the write and with how long it took, and it logs that it lost the leader and,
// later, that a leader was elected. A failed request is excused when, in the time in which it waited, one of those
// shows in the journal of some member, with ClockMargin for the difference between the clocks of the virtual
// machines and of the client; when neither the request nor any journal names a certificate, TLS, or a refused
// connection; when it was not sent around the installation of certificates into a member; and when a request that was
// sent after it succeeded.
package election

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// ClockMargin is how far apart the clock of the virtual machines, which the journals are written by, and the
	// clock of the client may be.
	ClockMargin = 2 * time.Second
	// InstallationAfter is how long after the operator logged that it installed the certificates of a member a failed
	// request is still taken to be around the installation.
	InstallationAfter = 3 * time.Second
)

// tlsSigns mark a line, in lower case, that names a certificate, TLS, or a connection that was refused or rejected.
// "tls:" is how Go's TLS errors start; the word tls alone also appears in "AuthInfo: 'tls'", which etcdctl prints for
// any request over TLS. etcd logs "rejected connection" when a TLS handshake with it fails.
var tlsSigns = []string{"tls:", "x509", "certificate", "handshake", "connection refused", "rejected connection"}

// Request is one request of a client of an end-to-end test.
type Request struct {
	// Sent is when the request was sent, in whole seconds since the epoch by the clock of the client.
	Sent int64
	// Ended is when the client had the answer or gave up, in whole seconds by the clock of the client, or zero when
	// the client does not say; the request is then taken to have waited as long as the client waits.
	Ended int64
	// OK is whether the request succeeded, and Error what the client printed when it did not.
	OK    bool
	Error string
}

// waited returns the time in which a request of a client that waits for an answer for wait was waiting for it. The
// times of the client are whole seconds, so it ends a second later.
func (r Request) waited(wait time.Duration) (time.Time, time.Time) {
	from := time.Unix(r.Sent, 0)
	if r.Ended >= r.Sent {
		return from, time.Unix(r.Ended+1, 0)
	}
	return from, from.Add(wait + time.Second)
}

// Terms is a reading of the raft terms of the members of a cluster, which the end-to-end test logs.
type Terms struct {
	// At is when the members were asked.
	At time.Time
	// Terms holds the raft term that each member named, or nothing for a member that named none. It is empty when the
	// members could not be asked.
	Terms []string
}

// Journal is what etcd.service of one member logged while the client sent its requests.
type Journal struct {
	Member string
	// Read is whether the journal could be read; Lines are its lines in the format of journalctl -o
	// short-iso-precise.
	Read  bool
	Lines []string
}

// Installation is what the operator logged about the replacement of the certificates of one member.
type Installation struct {
	Member string
	// Issued is when it logged that it issued them again, and Installed when it logged that it installed them, by the
	// clock of the operator, which is the clock of the client. Installed is zero when it did not log that.
	Issued, Installed time.Time
}

// Evidence is what Excused decides with.
type Evidence struct {
	Journals      []Journal
	Installations []Installation
}

// Stall is a time in which a member could not write to its disk, or had no leader, as its journal says.
type Stall struct {
	Member string
	// What is "slow fdatasync" or "no leader".
	What string
	// From and To are the times of the stall by the clock of the virtual machine of the member. To is zero for a
	// lost leader after which the journal names no leader.
	From, To time.Time
	// Line is the line of the journal that shows the end of the stall, or the start when it has no end.
	Line string
}

var (
	jsonTS   = regexp.MustCompile(`"ts":"([^"]+)"`)
	jsonMsg  = regexp.MustCompile(`"msg":"([^"]+)"`)
	jsonTook = regexp.MustCompile(`"took":"([^"]+)"`)
	// jsonError finds the error of a line of etcd, whose value may hold quotes that are escaped.
	jsonError = regexp.MustCompile(`"error":"((?:[^"\\]|\\.)*)"`)
	// nodeName finds the name of the EtcdNode object in a line of the log of the operator.
	nodeName = regexp.MustCompile(`"EtcdNode": \{"name":"([^"]+)"`)
)

// loggedAt returns when etcd logged a line of the journal: the time in the line itself, which is when etcd wrote it,
// or else when the journal received it.
func loggedAt(line string) (time.Time, bool) {
	if m := jsonTS.FindStringSubmatch(line); m != nil {
		if at, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
			return at, true
		}
	}
	stamp, _, _ := strings.Cut(line, " ")
	at, err := time.Parse("2006-01-02T15:04:05.999999999-07:00", stamp)
	return at, err == nil
}

// Stalls returns the times in which a member could not write to its disk or had no leader, as its journal says, in
// the order in which they began: a slow fdatasync from the time at which it was logged back by the time that it took,
// and the time from a lost leader to the next leader that was elected.
func Stalls(j Journal) []Stall {
	var stalls []Stall
	var lost *Stall
	for _, line := range j.Lines {
		at, ok := loggedAt(line)
		m := jsonMsg.FindStringSubmatch(line)
		if !ok || m == nil {
			continue
		}
		msg := m[1]
		switch {
		case msg == "slow fdatasync":
			took := jsonTook.FindStringSubmatch(line)
			if took == nil {
				continue
			}
			d, err := time.ParseDuration(took[1])
			if err != nil {
				continue
			}
			stalls = append(stalls, Stall{Member: j.Member, What: "slow fdatasync", From: at.Add(-d), To: at, Line: line})
		case strings.Contains(msg, " lost leader "):
			if lost == nil {
				lost = &Stall{Member: j.Member, What: "no leader", From: at, Line: line}
			}
		case strings.Contains(msg, " elected leader ") || strings.Contains(msg, " changed leader from "):
			if lost != nil {
				lost.To, lost.Line = at, line
				stalls = append(stalls, *lost)
				lost = nil
			}
		}
	}
	if lost != nil {
		stalls = append(stalls, *lost)
	}
	slices.SortStableFunc(stalls, func(a, b Stall) int { return a.From.Compare(b.From) })
	return stalls
}

// Installations reads the lines of the log of the operator, as kubectl logs --timestamps prints them, about the
// certificates of members that it issued again and installed. Each installation is the first line about issuing for a
// member, with the next line about installing for it after that. Other lines are skipped.
func Installations(lines []string) []Installation {
	var installations []Installation
	open := map[string]int{}
	for _, line := range lines {
		stamp, logged, _ := strings.Cut(line, " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		m := nodeName.FindStringSubmatch(logged)
		if err != nil || m == nil {
			continue
		}
		member := m[1]
		switch {
		case strings.Contains(logged, "were issued again"):
			if _, ok := open[member]; !ok {
				open[member] = len(installations)
				installations = append(installations, Installation{Member: member, Issued: at})
			}
		case strings.Contains(logged, "were installed"):
			if i, ok := open[member]; ok {
				installations[i].Installed = at
				delete(open, member)
			}
		}
	}
	return installations
}

// journalNamesTLS returns whether a line of a journal of etcd names a certificate, TLS, or a refused or rejected
// connection in what it says and in its error. The rest of a line is not looked at: a slow request names the key
// that it read, such as /registry/clusterrolebindings/kubeadm:node-autoapprove-certificate-rotation. A line that is
// not of etcd's format is looked at whole.
func journalNamesTLS(line string) bool {
	msg, errs := jsonMsg.FindStringSubmatch(line), jsonError.FindAllStringSubmatch(line, -1)
	if msg == nil && errs == nil {
		return namesTLS(line)
	}
	said := []string{}
	if msg != nil {
		said = append(said, msg[1])
	}
	for _, e := range errs {
		said = append(said, e[1])
	}
	return namesTLS(strings.Join(said, " "))
}

// namesTLS returns whether a line names a certificate, TLS, or a refused or rejected connection.
func namesTLS(line string) bool {
	lower := strings.ToLower(line)
	for _, sign := range tlsSigns {
		if strings.Contains(lower, sign) {
			return true
		}
	}
	return false
}

// overlaps returns whether the time from a to b and the time from c to d, where d may be zero for no end, have a
// moment in common.
func overlaps(a, b, c, d time.Time) bool {
	return !c.After(b) && (d.IsZero() || !d.Before(a))
}

// checkEvidence returns why the evidence cannot excuse any request, or nothing: a journal that could not be read, a
// member of whose certificates the log of the operator shows no installation, or a journal that names a certificate,
// TLS, or a refused or rejected connection.
func checkEvidence(e Evidence) string {
	for _, j := range e.Journals {
		if !j.Read {
			return fmt.Sprintf("the journal of etcd of the member %s could not be read", j.Member)
		}
		if !slices.ContainsFunc(e.Installations, func(i Installation) bool {
			return i.Member == j.Member && !i.Installed.IsZero()
		}) {
			return fmt.Sprintf("the log of the operator shows no installation of the certificates of the member %s, "+
				"so a failure around it cannot be told", j.Member)
		}
	}
	for _, j := range e.Journals {
		for _, line := range j.Lines {
			if journalNamesTLS(line) {
				return fmt.Sprintf("the journal of etcd of the member %s names a certificate, TLS, or a refused "+
					"connection: %s", j.Member, line)
			}
		}
	}
	return ""
}

// explain returns the stall that explains a failed request, or why none does.
func explain(r Request, requests []Request, wait time.Duration, e Evidence, stalls []Stall) (Stall, string) {
	sent := time.Unix(r.Sent, 0).UTC().Format(time.TimeOnly)
	if namesTLS(r.Error) {
		return Stall{}, fmt.Sprintf("the request sent at %s failed with an error that names a certificate, TLS, or a "+
			"refused connection: %s", sent, r.Error)
	}
	from, to := r.waited(wait)
	for _, i := range e.Installations {
		end := time.Time{}
		if !i.Installed.IsZero() {
			end = i.Installed.Add(InstallationAfter)
		}
		if overlaps(from, from, i.Issued.Add(-wait), end) || overlaps(from, to, i.Issued, end) {
			return Stall{}, fmt.Sprintf("the request sent at %s failed around the installation of the certificates "+
				"of %s, issued at %s and installed at %s", sent, i.Member, i.Issued.UTC().Format(time.StampMicro),
				i.Installed.UTC().Format(time.StampMicro))
		}
	}
	if !slices.ContainsFunc(requests, func(o Request) bool { return o.OK && o.Sent > r.Sent }) {
		return Stall{}, fmt.Sprintf("the request sent at %s failed, and no request that was sent after it succeeded",
			sent)
	}
	for _, s := range stalls {
		end := s.To
		if !end.IsZero() {
			end = end.Add(ClockMargin)
		}
		if overlaps(from, to, s.From.Add(-ClockMargin), end) {
			return s, ""
		}
	}
	return Stall{}, fmt.Sprintf("the request sent at %s failed, and no member logged a slow fdatasync or a lost "+
		"leader from %s to %s, within %v", sent, from.UTC().Format(time.TimeOnly), to.UTC().Format(time.TimeOnly),
		ClockMargin)
}

// Excused reports whether every failed request of a client that waits for an answer for wait failed at a time that
// ETCD-195 and CP-024 except, as the journals and the log of the operator in e show. When they are excused, it says
// which stall excuses each; when not, why not.
func Excused(requests []Request, wait time.Duration, e Evidence) (bool, string) {
	var failed []Request
	for _, r := range requests {
		if !r.OK {
			failed = append(failed, r)
		}
	}
	if len(failed) == 0 {
		return false, "no request failed"
	}
	if reason := checkEvidence(e); reason != "" {
		return false, reason
	}
	var stalls []Stall
	for _, j := range e.Journals {
		stalls = append(stalls, Stalls(j)...)
	}
	slices.SortStableFunc(stalls, func(a, b Stall) int { return a.From.Compare(b.From) })
	slices.SortFunc(failed, func(a, b Request) int { return int(a.Sent - b.Sent) })
	var said []string
	for _, r := range failed {
		s, reason := explain(r, requests, wait, e, stalls)
		if reason != "" {
			return false, reason
		}
		to := "the end of the journal"
		if !s.To.IsZero() {
			to = s.To.UTC().Format(time.StampMicro)
		}
		said = append(said, fmt.Sprintf("the request sent at %s: %s in the member %s from %s to %s: %s",
			time.Unix(r.Sent, 0).UTC().Format(time.TimeOnly), s.What, s.Member, s.From.UTC().Format(time.StampMicro),
			to, s.Line))
	}
	return true, strings.Join(said, "\n")
}

// journalLine selects the lines of a journal in the format of journalctl -o short-iso-precise, which start with their
// time.
var journalLine = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}`)

// ParseJournal reads the journal of a member from what an SSH session printed that ran journalctl and then printed
// JOURNAL= and how journalctl exited, and from how the session exited. The journal is read when both exited with 0.
func ParseJournal(member, exit, output string) Journal {
	j := Journal{Member: member}
	read := false
	for _, line := range strings.Split(output, "\n") {
		switch {
		case journalLine.MatchString(line):
			j.Lines = append(j.Lines, line)
		case line == "JOURNAL=0":
			read = true
		}
	}
	j.Read = exit == "0" && read
	return j
}

// ParseClientLine reads a line that the client of ETCD-195 wrote for a request: the time at which it was sent and
// OK, or FAILED, when the request ended as ended=<time>, and what the client printed. It reports false for a line of
// another kind.
func ParseClientLine(line string) (Request, bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return Request{}, false
	}
	sent, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return Request{}, false
	}
	r := Request{Sent: sent, OK: fields[1] == "OK"}
	if r.OK {
		return r, true
	}
	rest := fields[2:]
	if len(rest) > 0 && strings.HasPrefix(rest[0], "ended=") {
		r.Ended, _ = strconv.ParseInt(strings.TrimPrefix(rest[0], "ended="), 10, 64)
		rest = rest[1:]
	}
	r.Error = strings.Join(rest, " ")
	return r, true
}
