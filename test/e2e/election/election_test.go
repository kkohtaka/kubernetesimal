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
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The clients of the end-to-end test wait this long for an answer: the client of ETCD-195 for each command of
// etcdctl, the client of CP-024 for each request of kubectl.
const (
	etcdctlWait  = 5 * time.Second
	creationWait = 10 * time.Second
)

// evidence reads the journals of the members and the log of the operator of a run from testdata/<day>.
func evidence(t *testing.T, day string) Evidence {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", day, "*.journal"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no journal in testdata/%s: %v", day, err)
	}
	var e Evidence
	for _, file := range files {
		e.Journals = append(e.Journals, Journal{
			Member: strings.TrimSuffix(filepath.Base(file), ".journal"),
			Read:   true,
			Lines:  readLines(t, file),
		})
	}
	e.Installations = Installations(readLines(t, filepath.Join("testdata", day, "operator.log")))
	return e
}

func readLines(t *testing.T, file string) []string {
	t.Helper()
	raw, err := fs.ReadFile(os.DirFS("."), filepath.ToSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// clock is a time of a day in UTC, such as "12:34:01", in seconds since the epoch.
func clock(t *testing.T, day, hms string) int64 {
	t.Helper()
	at, err := time.Parse(time.DateTime, day+" "+hms)
	if err != nil {
		t.Fatal(err)
	}
	return at.Unix()
}

var endedAt = regexp.MustCompile(`"ts":"([^"]+)"`)

// failedRequests reads the failed requests of a file of testdata/<day>, one a line as the test listed them: the time
// at which it was sent, and the error. A request ended at the time of the first "ts" in its error, if it has one.
func failedRequests(t *testing.T, day, file string) []Request {
	t.Helper()
	var rs []Request
	for _, line := range readLines(t, filepath.Join("testdata", day, file)) {
		hms, rest, _ := strings.Cut(line, " ")
		r := Request{Sent: clock(t, day, strings.TrimSuffix(hms, ":")), Error: rest}
		if m := endedAt.FindStringSubmatch(rest); m != nil {
			ended, err := time.Parse(time.RFC3339Nano, m[1])
			if err != nil {
				t.Fatal(err)
			}
			r.Ended = ended.Unix()
		}
		rs = append(rs, r)
	}
	return rs
}

// requests are the requests of a client that sent one every interval from first to last, by the clock of a day:
// the failed ones, and every other one succeeded.
func requests(t *testing.T, day, first, last string, interval time.Duration, failed ...Request) []Request {
	t.Helper()
	byTime := map[int64]Request{}
	for _, r := range failed {
		byTime[r.Sent] = r
	}
	var rs []Request
	for sent := clock(t, day, first); sent <= clock(t, day, last); sent += int64(interval / time.Second) {
		if r, ok := byTime[sent]; ok {
			rs = append(rs, r)
			delete(byTime, sent)
			continue
		}
		rs = append(rs, Request{Sent: sent, Ended: sent + 1, OK: true})
	}
	for _, r := range byTime {
		rs = append(rs, r)
	}
	return rs
}

// failure is a failed request of a client of ETCD-195 that waited for an answer from sent to ended, by the clock of
// 2026-12-29, and failed with a deadline, as the requests do that a stall fails.
func failure(t *testing.T, sent, ended string) Request {
	t.Helper()
	return Request{Sent: clock(t, day29, sent), Ended: clock(t, day29, ended),
		Error: "round 1: Error: context deadline exceeded"}
}

// withLines returns the evidence with lines added to the journal of a member.
func withLines(e Evidence, member string, lines ...string) Evidence {
	journals := make([]Journal, len(e.Journals))
	copy(journals, e.Journals)
	for i, j := range journals {
		if j.Member == member {
			journals[i].Lines = append(append([]string(nil), j.Lines...), lines...)
		}
	}
	e.Journals = journals
	return e
}

const (
	day28 = "2026-12-28"
	day29 = "2026-12-29"

	tbmwc = "cp-etcd-67f55b88f7-tbmwc"
	tj8gf = "cp-etcd-67f55b88f7-tj8gf"
	wmdjh = "cp-etcd-67f55b88f7-wmdjh"

	// rejected is a line that etcd logs when a TLS handshake fails, here of a peer that presents a certificate that
	// the member does not accept.
	rejected = `2026-12-29T12:37:41.101112+00:00 cp-etcd-67f55b88f7-tbmwc etcd[1757]: {"level":"warn",` +
		`"ts":"2026-12-29T12:37:41.100998Z","caller":"embed/config_logging.go:170","msg":"rejected connection on ` +
		`peer endpoint","remote-addr":"192.0.2.88:41234","server-name":"","error":"remote error: tls: bad certificate"}`
	// fdatasyncAroundInstallation is a slow fdatasync from 12:35:37.4 to 12:35:43.4 on 2026-12-29, made up: in the
	// seconds of the installation of the certificates of wmdjh, which the operator issued at 12:35:40.8 and installed
	// at 12:35:41.5.
	fdatasyncAroundInstallation = `2026-12-29T12:35:43.400101+00:00 cp-etcd-67f55b88f7-wmdjh etcd[1752]: ` +
		`{"level":"warn","ts":"2026-12-29T12:35:43.400001Z","caller":"wal/wal.go:885","msg":"slow fdatasync","took":"6s",` +
		`"expected-duration":"1s"}`
)

func TestExcused(t *testing.T) {
	failed28 := failedRequests(t, day28, "etcdctl.failed")
	failed29 := failedRequests(t, day29, "etcdctl.failed")
	creation29 := failedRequests(t, day29, "creation.failed")
	evidence28, evidence29 := evidence(t, day28), evidence(t, day29)
	for _, tc := range []struct {
		name     string
		requests []Request
		wait     time.Duration
		evidence Evidence
		// reason is what the reason of a request that is not excused says. Empty means that it is excused.
		reason string
	}{
		{
			name:     "accepted: the failure of 2026-12-28, in the election from the lost leader to the next one",
			requests: requests(t, day28, "00:10:05", "00:17:20", time.Second, failed28...),
			wait:     etcdctlWait, evidence: evidence28,
		},
		{
			name: "accepted: the three failures of the client of ETCD-195 on 2026-12-29, one in a slow fdatasync " +
				"without an election and two in elections",
			requests: requests(t, day29, "12:33:32", "12:41:20", time.Second, failed29...),
			wait:     etcdctlWait, evidence: evidence29,
		},
		{
			name:     "accepted: the failure of the client of CP-024 on 2026-12-29, in an election",
			requests: requests(t, day29, "12:33:33", "12:41:27", 3*time.Second, creation29...),
			wait:     creationWait, evidence: evidence29,
		},
		{
			name: "accepted: a failure that began two seconds after a slow fdatasync ended in a member, for the " +
				"clocks",
			requests: requests(t, day29, "12:34:00", "12:34:20", time.Second, failure(t, "12:34:10", "12:34:15")),
			wait:     etcdctlWait, evidence: evidence29,
		},
		{
			name:     "case 1: no member logged a stall while the request waited",
			requests: requests(t, day29, "12:38:00", "12:38:20", time.Second, failure(t, "12:38:10", "12:38:15")),
			wait:     etcdctlWait, evidence: evidence29,
			reason: "no member logged a slow fdatasync or a lost leader",
		},
		{
			name: "case 1: a request sent three seconds after a slow fdatasync ended, more than the difference of " +
				"the clocks",
			requests: requests(t, day29, "12:34:00", "12:34:20", time.Second, failure(t, "12:34:11", "12:34:16")),
			wait:     etcdctlWait, evidence: evidence29,
			reason: "no member logged a slow fdatasync or a lost leader",
		},
		{
			name: "case 1: one failure of 2026-12-29 explained and one that no stall explains",
			requests: requests(t, day29, "12:33:32", "12:41:20", time.Second,
				append(append([]Request(nil), failed29...), failure(t, "12:39:30", "12:39:35"))...),
			wait: etcdctlWait, evidence: evidence29,
			reason: "no member logged a slow fdatasync or a lost leader",
		},
		{
			name: "case 2: the request names TLS, in a stall",
			requests: requests(t, day29, "12:34:00", "12:34:20", time.Second, Request{
				Sent: clock(t, day29, "12:34:02"), Ended: clock(t, day29, "12:34:03"),
				Error: `round 1: {"level":"warn","msg":"retrying of unary invoker failed","error":"rpc error: ` +
					`code = Unavailable desc = connection error: desc = \"transport: authentication handshake ` +
					`failed: remote error: tls: bad certificate\""}`,
			}),
			wait: etcdctlWait, evidence: evidence29,
			reason: "names a certificate, TLS, or a refused connection",
		},
		{
			name: "case 2: the request names x509, in a stall",
			requests: requests(t, day29, "12:34:00", "12:34:20", 3*time.Second, Request{
				Sent: clock(t, day29, "12:34:03"), Error: "Unable to connect to the server: x509: certificate has expired",
			}),
			wait: creationWait, evidence: evidence29,
			reason: "names a certificate, TLS, or a refused connection",
		},
		{
			name: "case 2: the request names a handshake, in a stall",
			requests: requests(t, day29, "12:34:00", "12:34:20", 3*time.Second, Request{
				Sent: clock(t, day29, "12:34:03"), Error: "Unable to connect to the server: net/http: TLS handshake timeout",
			}),
			wait: creationWait, evidence: evidence29,
			reason: "names a certificate, TLS, or a refused connection",
		},
		{
			name: "case 2: the request names a refused connection, in a stall",
			requests: requests(t, day29, "12:34:00", "12:34:20", time.Second, Request{
				Sent: clock(t, day29, "12:34:02"), Ended: clock(t, day29, "12:34:02"),
				Error: `round 1: {"level":"warn","error":"rpc error: code = Unavailable desc = connection error: ` +
					`desc = \"transport: Error while dialing: dial tcp cluster-service:2379: connect: connection refused\""}`,
			}),
			wait: etcdctlWait, evidence: evidence29,
			reason: "names a certificate, TLS, or a refused connection",
		},
		{
			name:     "case 2: the journal of a member names TLS, with the failures of 2026-12-29 that stalls explain",
			requests: requests(t, day29, "12:33:32", "12:41:20", time.Second, failed29...),
			wait:     etcdctlWait, evidence: withLines(evidence29, tbmwc, rejected),
			reason: "names a certificate, TLS, or a refused connection",
		},
		{
			name: "case 3: a request sent in the seconds of an installation, in a stall",
			requests: requests(t, day29, "12:35:30", "12:35:50", time.Second,
				failure(t, "12:35:41", "12:35:46")),
			wait: etcdctlWait, evidence: withLines(evidence29, wmdjh, fdatasyncAroundInstallation),
			reason: "around the installation of the certificates of " + wmdjh,
		},
		{
			name: "case 3: a request sent less than five seconds before the certificates were issued, in a stall",
			requests: requests(t, day29, "12:35:30", "12:35:50", time.Second,
				failure(t, "12:35:36", "12:35:37")),
			wait: etcdctlWait, evidence: withLines(evidence29, wmdjh, fdatasyncAroundInstallation),
			reason: "around the installation of the certificates of " + wmdjh,
		},
		{
			name: "case 3: a request sent three seconds after the certificates were installed, in a stall",
			requests: requests(t, day29, "12:35:30", "12:35:50", time.Second,
				failure(t, "12:35:44", "12:35:45")),
			wait: etcdctlWait, evidence: withLines(evidence29, wmdjh, fdatasyncAroundInstallation),
			reason: "around the installation of the certificates of " + wmdjh,
		},
		{
			name: "accepted: a request sent more than three seconds after the certificates were installed, in a stall",
			requests: requests(t, day29, "12:35:30", "12:35:50", time.Second,
				failure(t, "12:35:45", "12:35:46")),
			wait: etcdctlWait, evidence: withLines(evidence29, wmdjh, fdatasyncAroundInstallation),
		},
		{
			name: "case 4: no request succeeded after the failure, in a stall",
			requests: requests(t, day29, "12:33:58", "12:34:01", time.Second,
				failure(t, "12:34:01", "12:34:06")),
			wait: etcdctlWait, evidence: evidence29,
			reason: "no request that was sent after it succeeded",
		},
		{
			name:     "the journal of a member could not be read",
			requests: requests(t, day29, "12:33:32", "12:41:20", time.Second, failed29...),
			wait:     etcdctlWait,
			evidence: Evidence{Journals: append([]Journal{{Member: "cp-etcd-67f55b88f7-x0000"}}, evidence29.Journals...),
				Installations: evidence29.Installations},
			reason: "could not be read",
		},
		{
			name:     "the log of the operator shows no installation into a member",
			requests: requests(t, day29, "12:33:32", "12:41:20", time.Second, failed29...),
			wait:     etcdctlWait,
			evidence: Evidence{Journals: evidence29.Journals, Installations: evidence29.Installations[1:]},
			reason:   "shows no installation of the certificates of",
		},
		{
			name:     "no request failed",
			requests: requests(t, day29, "12:33:32", "12:34:00", time.Second),
			wait:     etcdctlWait, evidence: evidence29,
			reason: "no request failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			excused, said := Excused(tc.requests, tc.wait, tc.evidence)
			t.Logf("Excused() = %t:\n%s", excused, said)
			if want := tc.reason == ""; excused != want {
				t.Fatalf("Excused() = %t, want %t", excused, want)
			}
			if !excused && !strings.Contains(said, tc.reason) {
				t.Errorf("Excused() gave the reason %q, want one that says %q", said, tc.reason)
			}
		})
	}
}

// TestExcusedSaysWhy checks that an excused request is named with the line of the journal that explains it.
func TestExcusedSaysWhy(t *testing.T) {
	excused, said := Excused(requests(t, day29, "12:33:32", "12:41:20", time.Second,
		failedRequests(t, day29, "etcdctl.failed")...), etcdctlWait, evidence(t, day29))
	if !excused {
		t.Fatalf("Excused() = false: %s", said)
	}
	for _, want := range []string{
		"12:34:01", "slow fdatasync",
		"12:34:48", "no leader",
		"12:35:14",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("Excused() said %q, which does not name %q", said, want)
		}
	}
}

func TestStalls(t *testing.T) {
	e := evidence(t, day29)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	var tbmwcJournal Journal
	for _, j := range e.Journals {
		if j.Member == tbmwc {
			tbmwcJournal = j
		}
	}
	got := Stalls(tbmwcJournal)
	want := []Stall{
		{Member: tbmwc, What: "slow fdatasync", From: at("2026-12-29T12:34:01.415826139Z"),
			To: at("2026-12-29T12:34:08.422275Z")},
		{Member: tbmwc, What: "no leader", From: at("2026-12-29T12:34:49.596613Z"),
			To: at("2026-12-29T12:34:52.366042Z")},
		{Member: tbmwc, What: "slow fdatasync", From: at("2026-12-29T12:34:49.596665532Z"),
			To: at("2026-12-29T12:34:52.337002Z")},
		{Member: tbmwc, What: "no leader", From: at("2026-12-29T12:35:15.804125Z"),
			To: at("2026-12-29T12:35:18.475508Z")},
	}
	if len(got) != len(want) {
		t.Fatalf("Stalls() = %+v, want %d stalls", got, len(want))
	}
	for i := range want {
		if got[i].Member != want[i].Member || got[i].What != want[i].What ||
			!got[i].From.Equal(want[i].From) || !got[i].To.Equal(want[i].To) {
			t.Errorf("stall %d is %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestStallsWithoutTheNextLeader(t *testing.T) {
	got := Stalls(Journal{Member: tbmwc, Read: true, Lines: []string{
		`2026-12-29T12:35:15.804311+00:00 cp-etcd-67f55b88f7-tbmwc etcd[1757]: {"level":"info",` +
			`"ts":"2026-12-29T12:35:15.804125Z","logger":"raft","caller":"v3@v3.7.0/node.go:376",` +
			`"msg":"raft.node: 1c696c2fe497ffb3 lost leader ed3777a7f632bbde at term 4"}`,
	}})
	if len(got) != 1 || got[0].What != "no leader" || !got[0].To.IsZero() {
		t.Fatalf("Stalls() = %+v, want one time without a leader that has no end", got)
	}
}

func TestInstallations(t *testing.T) {
	got := Installations(readLines(t, filepath.Join("testdata", day29, "operator.log")))
	if len(got) != 3 {
		t.Fatalf("Installations() = %+v, want 3", got)
	}
	first := got[0]
	if first.Member != wmdjh || first.Issued.Format(time.RFC3339Nano) != "2026-12-29T12:35:40.797090926Z" ||
		first.Installed.Format(time.RFC3339Nano) != "2026-12-29T12:35:41.542921285Z" {
		t.Errorf("the first installation is %+v", first)
	}
	if got := Installations([]string{"the log of the Pod cannot be read"}); len(got) != 0 {
		t.Errorf("Installations() of a line that is not of the operator = %+v", got)
	}
}

// quietSessions splits what the SSH client printed in a run in which no request failed, testdata/2026-12-29-quiet,
// into the output and the exit status of each member, as runOverSSH of test/e2e does.
func quietSessions(t *testing.T) (members []string, outputs, exits map[string]string) {
	t.Helper()
	outputs, exits = map[string]string{}, map[string]string{}
	var member string
	var lines []string
	for _, line := range readLines(t, filepath.Join("testdata", "2026-12-29-quiet", "journals.txt")) {
		switch fields := strings.Fields(line); {
		case len(fields) == 3 && fields[0] == "BEGIN":
			member, lines = fields[1], nil
		case len(fields) == 4 && fields[0] == "END" && fields[1] == member:
			members = append(members, member)
			outputs[member], exits[member] = strings.Join(lines, "\n"), fields[3]
			member = ""
		case member != "":
			lines = append(lines, line)
		}
	}
	if len(members) != 3 {
		t.Fatalf("testdata/2026-12-29-quiet/journals.txt has the members %v, want 3", members)
	}
	return members, outputs, exits
}

// quietEvidence is the evidence of the run in which no request failed: the journals as ParseJournal reads them, and
// the first installation into each member that the operator logged then.
func quietEvidence(t *testing.T) Evidence {
	t.Helper()
	members, outputs, exits := quietSessions(t)
	e := Evidence{Installations: []Installation{
		{Member: "cp-etcd-67f55b88f7-ss59c", Issued: time.Unix(1798556997, 167933410).UTC(),
			Installed: time.Unix(1798557000, 301283096).UTC()},
		{Member: "cp-etcd-67f55b88f7-mxw27", Issued: time.Unix(1798557082, 436322362).UTC(),
			Installed: time.Unix(1798557085, 366240268).UTC()},
		{Member: "cp-etcd-67f55b88f7-lm8ts", Issued: time.Unix(1798557201, 206118264).UTC(),
			Installed: time.Unix(1798557204, 495705043).UTC()},
	}}
	for _, m := range members {
		e.Journals = append(e.Journals, ParseJournal(m, exits[m], outputs[m]))
	}
	return e
}

func TestParseJournal(t *testing.T) {
	members, outputs, exits := quietSessions(t)
	want := map[string]int{"cp-etcd-67f55b88f7-lm8ts": 38, "cp-etcd-67f55b88f7-mxw27": 51, "cp-etcd-67f55b88f7-ss59c": 423}
	for _, m := range members {
		j := ParseJournal(m, exits[m], outputs[m])
		if j.Member != m || !j.Read || len(j.Lines) != want[m] {
			t.Errorf("ParseJournal(%s) = member %s, read %t, %d lines, want read and %d lines", m, j.Member, j.Read,
				len(j.Lines), want[m])
		}
		for _, line := range j.Lines {
			if !strings.HasPrefix(line, "2026-12-29T") {
				t.Errorf("ParseJournal(%s) kept a line that is not of the journal: %q", m, line)
			}
		}
	}
	m := members[0]
	for name, tc := range map[string]struct{ exit, output string }{
		"journalctl failed":       {exits[m], strings.Replace(outputs[m], "JOURNAL=0", "JOURNAL=1", 1)},
		"the SSH session failed":  {"255", outputs[m]},
		"journalctl said nothing": {exits[m], ""},
	} {
		if j := ParseJournal(m, tc.exit, tc.output); j.Read {
			t.Errorf("%s: ParseJournal() says that the journal was read", name)
		}
	}
}

func TestExcusedWithTheJournalsOfARealRun(t *testing.T) {
	e := quietEvidence(t)
	// 15:13:08 on 2026-12-29: a slow request in ss59c names a key with the word certificate, which is no error about
	// a certificate.
	const day = "2026-12-29"
	failed := Request{Sent: clock(t, day, "15:15:00"), Ended: clock(t, day, "15:15:05"),
		Error: "round 1: Error: context deadline exceeded"}
	rs := requests(t, day, "15:14:50", "15:15:10", time.Second, failed)

	if excused, said := Excused(rs, etcdctlWait, e); excused ||
		!strings.Contains(said, "no member logged a slow fdatasync or a lost leader") {
		t.Errorf("Excused() of a failure that no stall explains = %t (%s), want the reason that no member logged a "+
			"stall", excused, said)
	}
	stalled := withLines(e, "cp-etcd-67f55b88f7-mxw27", `2026-12-29T15:15:03.000101+00:00 cp-etcd-67f55b88f7-mxw27 `+
		`etcd[1760]: {"level":"warn","ts":"2026-12-29T15:15:03.000001Z","caller":"wal/wal.go:885",`+
		`"msg":"slow fdatasync","took":"4s","expected-duration":"1s"}`)
	if excused, said := Excused(rs, etcdctlWait, stalled); !excused {
		t.Errorf("Excused() of a failure in a slow fdatasync added to the journals of a real run = false: %s", said)
	}
	if excused, said := Excused(rs, etcdctlWait, withLines(stalled, "cp-etcd-67f55b88f7-mxw27", rejected)); excused ||
		!strings.Contains(said, "names a certificate, TLS, or a refused connection") {
		t.Errorf("Excused() with a rejected connection in a journal = %t (%s), want it to name TLS", excused, said)
	}
}

func TestParseClientLine(t *testing.T) {
	for _, tc := range []struct {
		line string
		want Request
		ok   bool
	}{
		{line: "1798547640 OK", want: Request{Sent: 1798547640, OK: true}, ok: true},
		{line: "1798547641 FAILED ended=1798547646 round 1: Error: etcdserver: request timed out",
			want: Request{Sent: 1798547641, Ended: 1798547646, Error: "round 1: Error: etcdserver: request timed out"},
			ok:   true},
		{line: "1798547641 FAILED round 1: Error: context deadline exceeded",
			want: Request{Sent: 1798547641, Error: "round 1: Error: context deadline exceeded"}, ok: true},
		{line: "round 2 of the client ended"},
		{line: ""},
	} {
		got, ok := ParseClientLine(tc.line)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseClientLine(%q) = %+v, %t, want %+v, %t", tc.line, got, ok, tc.want, tc.ok)
		}
	}
}
