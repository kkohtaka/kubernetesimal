//go:build e2e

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

package e2e

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	"github.com/kkohtaka/kubernetesimal/test/e2e/election"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// The end-to-end test of ETCD-193 to ETCD-196 of docs/specs/etcd/spec.md, the test of #505: the serving and peer
// certificates of the members are replaced before they expire, without a restart of etcd or a failed request.
//
// It runs in TestControlPlane, on the etcd cluster of the control plane, which has three members and is created while
// the operator runs with rotationValidity: the certificates of its members become due and expire in the same minutes
// as the etcd client certificate of CP-024, so that both are seen with one wait.

const (
	// memberPollInterval is how often the watcher of the members reads their Secrets.
	memberPollInterval = 5 * time.Second
	// etcdctlStopMargin is how long before the client certificate that it read expires the client of ETCD-195 stops,
	// so that no request of it is made with an expired certificate.
	etcdctlStopMargin = 10 * time.Second
	// etcdctlWait is how long the client of ETCD-195 waits for each answer.
	etcdctlWait = 5 * time.Second
)

// memberChange is what the watcher saw of the replacement of the certificates of one member.
type memberChange struct {
	// replacedAt is when the watcher first saw other certificates in the Secret member-tls-<member>, and server and
	// peer are those certificates.
	replacedAt time.Time
	server     []byte
	peer       []byte
	// presentedAt is when the watcher first saw the member present them on port 2379 and port 2380.
	presentedAt time.Time
	// lastMismatch is what the watcher last saw the member present instead, while it did not present them.
	lastMismatch string
}

// memberRotation follows the replacement of the certificates of the members of an Etcd object (ETCD-193 to ETCD-196).
type memberRotation struct {
	// t is the test that the watcher logs to.
	t            *testing.T
	name         string
	clientSecret string
	members      []machine
	pod          clientPod

	// oldServer and oldPeer are the certificates of the Secret member-tls-<member> of each member when the test
	// started.
	oldServer map[string]*x509.Certificate
	oldPeer   map[string]*x509.Certificate
	// units are MainPID and NRestarts of etcd.service in each member when the test started.
	units map[string]string
	// ids are the identifiers of the members in the member list, by name, and vmis the UIDs of their virtual machines.
	ids  map[string]string
	vmis map[string]string
	// beforeKey is a key that the test wrote before the replacement, with the value beforeValue.
	beforeKey, beforeValue string
	// termsBefore are the raft terms that the members said that they were in before the replacement, read before the
	// client of ETCD-195 and the client of CP-024 start, with no terms when they could not be asked.
	termsBefore election.Terms

	// started is when the test started to follow the replacement.
	started time.Time

	mu sync.Mutex
	// ended is when the test stopped following the replacement, or zero until then.
	ended time.Time
	// journalsRead is whether the journals of etcd were read for election.Excused, which logs them.
	journalsRead bool
	// termsAfter are the raft terms that the members said that they were in after the replacement, read before the
	// clients stop, with no terms until then or when they could not be asked.
	termsAfter election.Terms
	changes    map[string]*memberChange
	lowest     int
	watchErr   []string
	stop       chan struct{}
	done       chan struct{}

	client *etcdctlClient
}

// unitStates reads MainPID and NRestarts of etcd.service in the virtual machine of every member, over SSH.
func unitStates(t *testing.T, name string, members []machine) map[string]string {
	t.Helper()
	sessions := runOverSSH(t, name, members, []string{loginUser},
		"systemctl show etcd.service -p MainPID -p NRestarts\necho \"SHOWN=$?\"\n")
	states := map[string]string{}
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		pid, _ := s.valueOf("MainPID")
		restarts, _ := s.valueOf("NRestarts")
		if shown, _ := s.valueOf("SHOWN"); shown != "0" || pid == "" || pid == "0" || restarts == "" {
			t.Fatalf("the unit etcd.service of the member %s cannot be read: exit %s\n%s", m.Name, s.exit, s.output)
		}
		states[m.Name] = fmt.Sprintf("MainPID=%s NRestarts=%s", pid, restarts)
	}
	return states
}

// virtualMachineUIDs returns the UIDs of the virtual machines in etcdNamespace, by name.
func virtualMachineUIDs(t *testing.T) map[string]string {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "vmi", "-o",
		`jsonpath={range .items[*]}{.metadata.name}={.metadata.uid}{"\n"}{end}`))
	uids := map[string]string{}
	for _, line := range strings.Fields(raw) {
		name, uid, _ := strings.Cut(line, "=")
		uids[name] = uid
	}
	return uids
}

// memberIDs reads the identifiers of the members in the member list of an Etcd object, by name.
func memberIDs(t *testing.T, p clientPod, name, clientSecret string) map[string]string {
	t.Helper()
	var list []listedMember
	wait.Poll{What: "the member list of " + name,
		Within: time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		var err error
		list, err = readMemberList(p, name, clientSecret)
		return err == nil, fmt.Sprintf("it cannot be read: %v", err)
	})
	ids := map[string]string{}
	for _, m := range list {
		ids[m.Name] = m.ID
	}
	return ids
}

// startMemberRotation records the state of the members of an Etcd object, writes a key, and starts the watcher of the
// replacement and the client of ETCD-195.
func startMemberRotation(t *testing.T, name string, replicas int) *memberRotation {
	t.Helper()
	r := &memberRotation{
		t:            t,
		started:      time.Now(),
		name:         name,
		clientSecret: "api-client-" + name,
		oldServer:    map[string]*x509.Certificate{},
		oldPeer:      map[string]*x509.Certificate{},
		changes:      map[string]*memberChange{},
		lowest:       -1,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
	for _, m := range machines(t) {
		if !m.Deleting {
			r.members = append(r.members, m)
		}
	}
	if len(r.members) != replicas {
		t.Fatalf("the cluster %s has the members %v, want %d", name, r.members, replicas)
	}
	for _, m := range r.members {
		secret := memberTLSSecretOf(m.Name)
		r.oldServer[m.Name] = parseCertificatePEM(t, secret+" server.crt", readSecretData(t, secret, "server.crt"))
		r.oldPeer[m.Name] = parseCertificatePEM(t, secret+" peer.crt", readSecretData(t, secret, "peer.crt"))
		for key, certificate := range map[string]*x509.Certificate{
			"server.crt": r.oldServer[m.Name], "peer.crt": r.oldPeer[m.Name],
		} {
			if got, want := certificate.NotAfter.Sub(certificate.NotBefore), rotationBackdate+rotationValidity; got != want {
				t.Fatalf("%s of %s is valid for %v, want %v (ETCD-190 with %s=%v)", key, secret, got, want,
					validityFlag, rotationValidity)
			}
		}
	}
	r.pod = startClientPod(t, caSecretOf(name), r.clientSecret)
	r.units = unitStates(t, name, r.members)
	r.ids = memberIDs(t, r.pod, name, r.clientSecret)
	r.vmis = virtualMachineUIDs(t)
	t.Logf("before the replacement: units %v, members %v, virtual machines %v", r.units, r.ids, r.vmis)
	r.termsBefore = r.logLeaders("before the replacement")
	// Registered before the cleanups that stop the watcher and the client, so that they run after them.
	t.Cleanup(r.logOperatorIfFailed)
	t.Cleanup(r.logEtcdJournalIfNeeded)
	t.Cleanup(r.logSecondHealthChecks)

	r.client = startEtcdctlClient(t, r.pod, name, r.clientSecret)
	r.beforeKey = fmt.Sprintf("before-rotation-%d", time.Now().Unix())
	r.beforeValue = strconv.FormatInt(time.Now().UnixNano(), 10)
	r.pod.mustRun(t, r.client.command(r.client.firstDir, "put", r.beforeKey, r.beforeValue))

	go r.watch()
	t.Cleanup(r.stopWatching)
	return r
}

// stopWatching stops the watcher. It may be called more than once.
func (r *memberRotation) stopWatching() {
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	<-r.done
}

// watch reads the Secrets of the members and the status of the Etcd object every few seconds, until it is stopped.
// Once the Secret of a member holds other certificates, it checks what the member presents until it presents them.
func (r *memberRotation) watch() {
	defer close(r.done)
	for {
		r.observe()
		select {
		case <-r.stop:
			return
		case <-time.After(memberPollInterval):
		}
	}
}

func (r *memberRotation) observe() {
	sampled := time.Now()
	if raw, err := output(kubectl("-n", etcdNamespace, "get", "etcd", r.name, "-o",
		"jsonpath={.status.readyReplicas}")); err == nil {
		if ready, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			r.mu.Lock()
			if r.lowest < 0 || ready < r.lowest {
				r.lowest = ready
			}
			r.mu.Unlock()
			if ready < len(r.members) {
				r.t.Logf("the Etcd object %s had %d ready replicas at %s: %s", r.name, ready, timeOf(sampled),
					readyConditions(r.name))
			}
		}
	}
	for _, m := range r.members {
		r.mu.Lock()
		change := r.changes[m.Name]
		r.mu.Unlock()
		if change == nil {
			server, errServer := secretValue(memberTLSSecretOf(m.Name), "server.crt")
			peer, errPeer := secretValue(memberTLSSecretOf(m.Name), "peer.crt")
			if errServer != nil || errPeer != nil {
				r.recordError(fmt.Sprintf("the Secret of %s cannot be read: %v %v", m.Name, errServer, errPeer))
				continue
			}
			if certificateOf(server) == nil || bytes.Equal(certificateOf(server).Raw, r.oldServer[m.Name].Raw) {
				continue
			}
			change = &memberChange{replacedAt: time.Now(), server: server, peer: peer}
			r.mu.Lock()
			r.changes[m.Name] = change
			r.mu.Unlock()
		}
		if !change.presentedAt.IsZero() {
			continue
		}
		mismatch := r.presents(m, change.server, change.peer)
		r.mu.Lock()
		if mismatch == "" {
			change.presentedAt = time.Now()
		} else {
			change.lastMismatch = mismatch
		}
		r.mu.Unlock()
	}
}

func (r *memberRotation) recordError(message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.watchErr) < 20 {
		r.watchErr = append(r.watchErr, message)
	}
}

// readyConditions says, for every EtcdNode object of the Etcd object name, the status, the message, and the last
// transition time of its condition Ready, or why it cannot read them. It does not fail the test, because the watcher
// calls it.
func readyConditions(name string) string {
	raw, err := output(kubectl("-n", etcdNamespace, "get", "etcdnodes", "-l", partOfLabel+"="+name, "-o", "json"))
	if err != nil {
		return fmt.Sprintf("the EtcdNode objects cannot be listed: %v", err)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type               string `json:"type"`
					Status             string `json:"status"`
					Message            string `json:"message"`
					LastTransitionTime string `json:"lastTransitionTime"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return fmt.Sprintf("the EtcdNode objects cannot be read: %v", err)
	}
	said := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		ready := "has no condition Ready"
		for _, c := range item.Status.Conditions {
			if c.Type == "Ready" {
				ready = fmt.Sprintf("is Ready=%s since %s with the message %q", c.Status, c.LastTransitionTime,
					c.Message)
			}
		}
		said = append(said, item.Metadata.Name+" "+ready)
	}
	return strings.Join(said, "; ")
}

// logLeaders logs which member each member of the cluster takes to be the leader, and in which raft term, or why it
// cannot, and returns the raft terms that the members said, at the time by the clock of the Pods of the clients
// before they were asked, which the clients write the times of their requests by. It returns no terms when it cannot
// read them or that time. It does not fail the test, because it only adds to what the test logs, and ETCD-195 and
// CP-024 excuse no failed request without the terms.
func (r *memberRotation) logLeaders(when string) election.Terms {
	clock, err := r.pod.run("date +%s")
	sent, errClock := strconv.ParseInt(strings.TrimSpace(clock), 10, 64)
	if err != nil || errClock != nil {
		r.t.Logf("%s, the clock of the Pod %s cannot be read: %v %v %q", when, r.pod.name, err, errClock, clock)
		return election.Terms{}
	}
	members, err := readMemberList(r.pod, r.name, r.clientSecret)
	if err != nil {
		r.t.Logf("%s, the member list of %s cannot be read to ask for the leader: %v", when, r.name, err)
		return election.Terms{}
	}
	answers, err := countReady(r.pod, r.name, members, r.clientSecret)
	if err != nil {
		r.t.Logf("%s, the members of %s cannot be asked for the leader: %v", when, r.name, err)
		return election.Terms{}
	}
	r.t.Logf("%s, the members of %s were asked at %s: %s", when, r.name, timeOf(answers.asked),
		strings.Join(answers.answers, ", "))
	return election.Terms{At: time.Unix(sent, 0), Terms: answers.terms}
}

// termChanged reports whether the raft terms that the members said after the replacement differ from those before
// it, or cannot be compared because the members could not be asked or said no term.
func termChanged(before, after []string) bool {
	said := func(terms []string) string {
		set := map[string]bool{}
		for _, term := range terms {
			if term != "" {
				set[term] = true
			}
		}
		keys := make([]string, 0, len(set))
		for term := range set {
			keys = append(keys, term)
		}
		sort.Strings(keys)
		return strings.Join(keys, ",")
	}
	b, a := said(before), said(after)
	return b == "" || a == "" || b != a
}

// journalScript is the script that readJournals runs in every member: it prints the whole journal of etcd.service
// from since to until, without a line that looks like it holds a private key, and how journalctl exited.
func journalScript(since, until time.Time) string {
	return fmt.Sprintf(`sudo -n journalctl -u etcd.service --since @%[1]d --until @%[2]d -o short-iso-precise \
  --no-pager -q 2>&1 | grep -vE '%[3]s'
echo "JOURNAL=${PIPESTATUS[0]}"
`, since.Unix(), until.Unix(), strings.Join(secretSigns, "|"))
}

// readJournals reads the whole journal of etcd.service of every member from the start of the test to until, over the
// SSH connection of unitStates. runOverSSH logs what it read.
func (r *memberRotation) readJournals(until time.Time) []election.Journal {
	sessions := runOverSSH(r.t, r.name, r.members, []string{loginUser}, journalScript(r.started, until))
	journals := make([]election.Journal, 0, len(r.members))
	for _, m := range r.members {
		s := sessions[m.Name][loginUser]
		journals = append(journals, election.ParseJournal(m.Name, s.exit, s.output))
	}
	r.mu.Lock()
	r.journalsRead = true
	r.mu.Unlock()
	return journals
}

// aboutInstallation reports whether a line of the log of the operator says that it issued the certificates of a
// member again or installed them.
func aboutInstallation(logged string) bool {
	return strings.Contains(logged, "were issued again") || strings.Contains(logged, "were installed")
}

// evidence reads what election.Excused decides with: the journals of etcd of every member from the start of the test
// until now, and what the operator logged about issuing and installing the certificates of the members.
func (r *memberRotation) evidence() election.Evidence {
	until := time.Now()
	installed := operatorLogBetween(r.started.Add(-time.Minute), until, aboutInstallation)
	return election.Evidence{
		Journals:      r.readJournals(until),
		Installations: election.Installations(strings.Split(installed, "\n")),
	}
}

// logEtcdJournalIfNeeded logs, when the test failed or when the raft term of the members changed while the test
// followed the replacement, the journal of etcd of every member in that time and the stalls that it shows, so that a
// failure can be told to come from a stalled machine or from the replacement, unless the test read the journals for
// a failed request already. It runs after the test has restarted etcd, but reads only the journal up to the end of
// the replacement.
func (r *memberRotation) logEtcdJournalIfNeeded() {
	r.mu.Lock()
	until, after, read := r.ended, r.termsAfter, r.journalsRead
	r.mu.Unlock()
	if until.IsZero() {
		until = time.Now()
	}
	changed := termChanged(r.termsBefore.Terms, after.Terms)
	if read || !r.t.Failed() && !changed {
		return
	}
	r.t.Logf("the test failed (%t) or the raft terms of the members changed from %v to %v (%t), so the journal "+
		"of etcd.service of every member is read from %s to %s", r.t.Failed(), r.termsBefore.Terms, after.Terms, changed,
		timeOf(r.started), timeOf(until))
	for _, j := range r.readJournals(until) {
		var stalls []string
		for _, stall := range election.Stalls(j) {
			to := "the end"
			if !stall.To.IsZero() {
				to = timeOf(stall.To)
			}
			stalls = append(stalls, fmt.Sprintf("%s from %s to %s", stall.What, timeOf(stall.From), to))
		}
		r.t.Logf("the journal of the member %s (read: %t) shows these stalls: %v", j.Member, j.Read, stalls)
	}
}

// aboutProbeOrCertificate reports whether a line of the log of the operator is about a probe that failed or about a
// certificate.
func aboutProbeOrCertificate(logged string) bool {
	lower := strings.ToLower(logged)
	return strings.Contains(lower, "certificate") ||
		strings.Contains(lower, "prob") && containsAny(lower, []string{"fail", "unable", "error"}) ||
		aboutSecondHealthCheck(logged)
}

// aboutSecondHealthCheck reports whether a line of the log of the operator says that a health check of a ready member
// failed, and that the member is asked a second time (ETCD-251).
func aboutSecondHealthCheck(logged string) bool {
	return strings.Contains(logged, "The health check of a ready etcd member failed, and is made a second time.")
}

// logSecondHealthChecks logs, whether the test failed or not, the lines in which the operator said that it asked a
// ready member a second time while the test followed the replacement, so that the runs in which the second health
// check of ETCD-251 was needed can be counted (issue #627). It runs before the cleanup of
// TestControlPlaneCertificateRotation restarts the operator, which loses that log.
func (r *memberRotation) logSecondHealthChecks() {
	since := r.started.Add(-time.Minute)
	r.mu.Lock()
	until := r.ended
	r.mu.Unlock()
	if until.IsZero() {
		until = time.Now()
	}
	logged := operatorLogBetween(since, until, aboutSecondHealthCheck)
	// operatorLogBetween returns why it cannot read the log in place of the lines, so only the lines are counted.
	count := 0
	for _, line := range strings.Split(logged, "\n") {
		if aboutSecondHealthCheck(line) {
			count++
		}
	}
	r.t.Logf("the operator asked a ready etcd member a second time %d times from %s to %s:\n%s", count,
		timeOf(since), timeOf(until), logged)
}

// logOperatorIfFailed logs, when the test failed, what the operator logged about failed probes and certificates while
// the test followed the replacement, so that a member that stopped being ready can be compared with what the
// operator did at the time. It must run before the cleanup of TestControlPlaneCertificateRotation restarts the
// operator, which loses that log.
func (r *memberRotation) logOperatorIfFailed() {
	if !r.t.Failed() {
		return
	}
	since := r.started.Add(-time.Minute)
	r.mu.Lock()
	until := r.ended
	r.mu.Unlock()
	if until.IsZero() {
		until = time.Now()
	}
	r.t.Logf("the operator logged about failed probes and certificates from %s to %s:\n%s", timeOf(since),
		timeOf(until), operatorLogBetween(since, until, aboutProbeOrCertificate))
}

// secretValue reads a key of a Secret in etcdNamespace without failing the test.
func secretValue(secret, key string) ([]byte, error) {
	raw, err := output(kubectl("-n", etcdNamespace, "get", "secret", secret, "-o",
		fmt.Sprintf("jsonpath={.data.%s}", strings.ReplaceAll(key, ".", `\.`))))
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
}

// certificateOf parses a certificate in PEM, or returns nil.
func certificateOf(data []byte) *x509.Certificate {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return certificate
}

// presents returns nothing when a member presents a serving certificate on port 2379 and a peer certificate on port
// 2380, both verified by curl against the authority at the current time under the name of the member, and else what
// it presents instead.
func (r *memberRotation) presents(m machine, server, peer []byte) string {
	to := memberTarget(r.name, m.Name, m.Address, "/version")
	out, err := r.pod.run(curlCertificatesCommand("CLIENT", to, r.clientSecret) +
		curlPeerCertificatesCommand("PEER", to, r.clientSecret))
	if err != nil {
		return err.Error()
	}
	var problems []string
	for label, want := range map[string][]byte{"CLIENT": server, "PEER": peer} {
		presented, err := presentedCertificate(out, label)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if expected := certificateOf(want); expected == nil || !bytes.Equal(presented.Raw, expected.Raw) {
			problems = append(problems, fmt.Sprintf("port %s presents the certificate with the serial number %x",
				map[string]string{"CLIENT": "2379", "PEER": "2380"}[label], presented.SerialNumber))
		}
	}
	return strings.Join(problems, "; ")
}

// verifyReplaced checks ETCD-193: the Secret of every member holds new certificates for it within one minute after
// the old ones became due, and the member presents them within one minute after that.
func (r *memberRotation) verifyReplaced(t *testing.T) {
	t.Helper()
	authority := readCACertificate(t, r.name)
	for _, m := range r.members {
		dueAt := r.oldServer[m.Name].NotAfter.Add(-rotationValidity / 3)
		deadline := dueAt.Add(rotationWithin + memberPollInterval + rotationPollSlack)
		var change memberChange
		for {
			r.mu.Lock()
			if c := r.changes[m.Name]; c != nil {
				change = *c
			}
			r.mu.Unlock()
			if !change.presentedAt.IsZero() {
				break
			}
			if change.replacedAt.IsZero() && time.Now().After(deadline) {
				t.Fatalf("the certificates of the member %s, due at %v, were not replaced in its Secret by %v",
					m.Name, dueAt, deadline)
			}
			if !change.replacedAt.IsZero() &&
				time.Now().After(change.replacedAt.Add(rotationWithin+2*memberPollInterval+rotationPollSlack)) {
				t.Fatalf("the member %s does not present the certificates that its Secret has held since %v: %s",
					m.Name, change.replacedAt, change.lastMismatch)
			}
			time.Sleep(time.Second)
		}
		t.Logf("the certificates of %s became due at %v, were seen in its Secret at %v, and presented at %v",
			m.Name, dueAt, change.replacedAt, change.presentedAt)
		if change.replacedAt.After(deadline) {
			t.Errorf("the certificates of %s were replaced in its Secret at %v, more than one minute after %v",
				m.Name, change.replacedAt, dueAt)
		}
		if limit := change.replacedAt.Add(rotationWithin + 2*memberPollInterval + rotationPollSlack); change.presentedAt.After(limit) {
			t.Errorf("the member %s presented the certificates of its Secret at %v, more than one minute after %v",
				m.Name, change.presentedAt, change.replacedAt)
		}
		server := certificateOf(change.server)
		peer := certificateOf(change.peer)
		for key, certificate := range map[string]*x509.Certificate{"server.crt": server, "peer.crt": peer} {
			if certificate == nil {
				t.Fatalf("%s of the member %s cannot be read", key, m.Name)
			}
			if err := certificate.CheckSignatureFrom(authority); err != nil {
				t.Errorf("the new %s of %s is not signed by the authority: %v", key, m.Name, err)
			}
			if got, want := certificate.NotAfter.Sub(certificate.NotBefore), rotationBackdate+rotationValidity; got != want {
				t.Errorf("the new %s of %s is valid for %v, want %v", key, m.Name, got, want)
			}
		}
		if bytes.Equal(server.RawSubjectPublicKeyInfo, r.oldServer[m.Name].RawSubjectPublicKeyInfo) ||
			bytes.Equal(peer.RawSubjectPublicKeyInfo, r.oldPeer[m.Name].RawSubjectPublicKeyInfo) {
			t.Errorf("the private keys of %s were not replaced", m.Name)
		}
		if !strings.Contains(fmt.Sprint(peer.IPAddresses), m.Address) {
			t.Errorf("the new peer certificate of %s names %v, not its address %s", m.Name, peer.IPAddresses, m.Address)
		}
	}
}

// latestExpiry returns when the last of the certificates that the members and the client of ETCD-195 started with
// expires.
func (r *memberRotation) latestExpiry() time.Time {
	latest := r.client.firstCertificate.NotAfter
	for _, m := range r.members {
		for _, certificate := range []*x509.Certificate{r.oldServer[m.Name], r.oldPeer[m.Name]} {
			if certificate.NotAfter.After(latest) {
				latest = certificate.NotAfter
			}
		}
	}
	return latest
}

// verifyAfterExpiry checks, once the certificates that the members and the client started with have expired,
// ETCD-194, ETCD-195, and the first part of ETCD-196.
func (r *memberRotation) verifyAfterExpiry(t *testing.T) {
	t.Helper()
	if wait := time.Until(r.latestExpiry().Add(30 * time.Second)); wait > 0 {
		t.Logf("waiting %v until the replaced certificates of the members have expired", wait.Round(time.Second))
		time.Sleep(wait)
	}
	r.stopWatching()
	r.mu.Lock()
	r.ended = time.Now()
	lowest, watchErr := r.lowest, append([]string(nil), r.watchErr...)
	r.mu.Unlock()
	terms := r.logLeaders("after the replacement")
	r.mu.Lock()
	r.termsAfter = terms
	r.mu.Unlock()
	if len(watchErr) > 0 {
		t.Logf("the watcher of the members could not read everything: %v", watchErr)
	}

	// ETCD-195: the client never failed, with the certificate that it read at its start and after, except while a
	// member could not write to its disk or the cluster had no leader.
	r.client.stopAndVerify(t, r.evidence)
	out := r.pod.mustRun(t, r.client.command(r.client.newDir(t), "get", r.beforeKey, "--print-value-only"))
	if strings.TrimSpace(out) != r.beforeValue {
		t.Errorf("the key written before the replacement reads %q, want %q", strings.TrimSpace(out), r.beforeValue)
	}

	// ETCD-194: nothing restarted, and nothing about the members changed.
	if after := unitStates(t, r.name, r.members); fmt.Sprint(after) != fmt.Sprint(r.units) {
		t.Errorf("etcd.service changed while the certificates were replaced: before %v, after %v", r.units, after)
	}
	if after := memberIDs(t, r.pod, r.name, r.clientSecret); fmt.Sprint(after) != fmt.Sprint(r.ids) {
		t.Errorf("the member list changed while the certificates were replaced: before %v, after %v", r.ids, after)
	}
	if after := virtualMachineUIDs(t); fmt.Sprint(after) != fmt.Sprint(r.vmis) {
		t.Errorf("the virtual machines changed while the certificates were replaced: before %v, after %v",
			r.vmis, after)
	}
	if lowest != len(r.members) {
		t.Errorf("the Etcd object had %d ready replicas at one time while the certificates were replaced, want %d",
			lowest, len(r.members))
	}

	// ETCD-196: every member answers a client that verifies its certificate at the current time, and the members
	// are healthy.
	for _, m := range r.members {
		server, _ := secretValue(memberTLSSecretOf(m.Name), "server.crt")
		peer, _ := secretValue(memberTLSSecretOf(m.Name), "peer.crt")
		if mismatch := r.presents(m, server, peer); mismatch != "" {
			t.Errorf("after the old certificates expired, the member %s: %s", m.Name, mismatch)
		}
	}
	if status := readEtcdStatus(t, r.name); status.condition("MembersHealthy") != "True" {
		t.Errorf("the condition MembersHealthy is %q after the old certificates expired", status.condition(
			"MembersHealthy"))
	}
}

// verifyIdentifiers checks the second part of ETCD-196, after etcd was restarted in the members: they have the names
// and the identifiers that they had.
func (r *memberRotation) verifyIdentifiers(t *testing.T) {
	t.Helper()
	if after := memberIDs(t, r.pod, r.name, r.clientSecret); fmt.Sprint(after) != fmt.Sprint(r.ids) {
		t.Errorf("the member list changed after etcd was restarted: before %v, after %v", r.ids, after)
	}
}

// etcdctlClient is the client of ETCD-195: in a Pod, etcdctl of the version of the cluster writes a new key through
// the cluster Service once a second and reads it back, with a copy of the client certificate that it made when it
// started. Once that certificate is about to expire, it makes a new copy, which holds the replaced certificate, and
// goes on with it.
type etcdctlClient struct {
	pod      clientPod
	endpoint string
	ca       string
	secret   string
	log      string

	firstDir         string
	firstCertificate *x509.Certificate

	mu     sync.Mutex
	rounds int
	errs   []string
	stop   chan struct{}
	done   chan struct{}
}

// startEtcdctlClient installs etcdctl of the version of TestControlPlane's etcd cluster in a Pod, makes the first copy
// of the client certificate, and starts the client.
func startEtcdctlClient(t *testing.T, p clientPod, name, clientSecret string) *etcdctlClient {
	t.Helper()
	checksum, ok := etcdrelease.Checksum(controlPlaneEtcdVersion)
	if !ok {
		t.Fatalf("no checksum is pinned for etcd %s", controlPlaneEtcdVersion)
	}
	archive := etcdrelease.ArchiveName(controlPlaneEtcdVersion)
	p.mustRun(t, fmt.Sprintf(`set -e
cd /tmp
curl -fsSL --retry 3 -o %[1]s %[2]s
echo "%[3]s  %[1]s" | sha256sum -c -
tar -xzf %[1]s
cp %[4]s/etcdctl /tmp/etcdctl
/tmp/etcdctl version`, archive, etcdrelease.ArchiveURL(controlPlaneEtcdVersion), checksum,
		strings.TrimSuffix(archive, ".tar.gz")))
	c := &etcdctlClient{
		pod:      p,
		endpoint: fmt.Sprintf("https://%s.%s.svc:2379", name, etcdNamespace),
		ca:       fmt.Sprintf("/secrets/%s/tls.crt", caSecretOf(name)),
		secret:   clientSecret,
		log:      fmt.Sprintf("/tmp/etcdctl-%d.log", time.Now().UnixNano()),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	p.mustRun(t, "touch "+c.log)
	c.firstDir = c.newDir(t)
	c.firstCertificate = c.certificateIn(t, c.firstDir)
	t.Logf("the client of ETCD-195 starts with the client certificate %x, which expires at %v",
		c.firstCertificate.SerialNumber, c.firstCertificate.NotAfter)
	go c.run(c.firstDir, c.firstCertificate)
	t.Cleanup(c.stopRounds)
	return c
}

// newDir copies the client certificate of the Secret volume into a directory of its own, and returns the directory.
func (c *etcdctlClient) newDir(t *testing.T) string {
	t.Helper()
	dir := fmt.Sprintf("/tmp/client-%d", time.Now().UnixNano())
	c.pod.mustRun(t, fmt.Sprintf("mkdir %[1]s && cp /secrets/%[2]s/tls.crt /secrets/%[2]s/tls.key %[1]s/", dir,
		c.secret))
	return dir
}

// certificateIn reads the client certificate of a directory of newDir.
func (c *etcdctlClient) certificateIn(t *testing.T, dir string) *x509.Certificate {
	t.Helper()
	return parseCertificatePEM(t, "the client certificate in "+dir, []byte(c.pod.mustRun(t, "cat "+dir+"/tls.crt")))
}

// command is a command line of etcdctl with the client certificate of a directory.
func (c *etcdctlClient) command(dir string, args ...string) string {
	return fmt.Sprintf("/tmp/etcdctl --endpoints=%s --cacert=%s --cert=%s/tls.crt --key=%s/tls.key "+
		"--dial-timeout=%[5]s --command-timeout=%[5]s %[6]s", c.endpoint, c.ca, dir, dir, etcdctlWait,
		strings.Join(args, " "))
}

// run runs rounds of the client, each with a copy of the client certificate, until it is stopped.
func (c *etcdctlClient) run(dir string, certificate *x509.Certificate) {
	defer close(c.done)
	for {
		c.mu.Lock()
		c.rounds++
		round := c.rounds
		c.mu.Unlock()
		end := certificate.NotAfter.Add(-etcdctlStopMargin)
		script := fmt.Sprintf(`i=0
while [ "$(date +%%s)" -lt %[1]d ] && [ ! -e %[2]s.stop ]; do
  i=$((i+1))
  sent=$(date +%%s)
  key="rotation-%[3]d-${i}"
  if out=$(%[4]s 2>&1) && got=$(%[5]s 2>&1) && [ "${got}" = "${sent}" ]; then
    echo "${sent} OK"
  else
    echo "${sent} FAILED ended=$(date +%%s) round %[3]d: $(echo "${out} ${got}" | tr '\n' ' ')"
  fi >>%[2]s
  sleep 1
done`, end.Unix(), c.log, round, c.command(dir, "put", "\"${key}\"", "\"${sent}\""),
			c.command(dir, "get", "\"${key}\"", "--print-value-only"))
		if _, err := c.pod.run(script); err != nil {
			c.recordError(fmt.Sprintf("round %d of the client ended: %v", round, err))
		}
		select {
		case <-c.stop:
			return
		default:
		}
		// The kubelet updates the Secret volume a minute or two after the Secret changes.
		next, nextCertificate, err := c.nextCopy()
		if err != nil {
			c.recordError(err.Error())
			return
		}
		dir, certificate = next, nextCertificate
	}
}

// nextCopy copies the client certificate of the Secret volume for a new round, once the volume holds one that does not
// expire within the next minute, and returns the directory and the certificate.
func (c *etcdctlClient) nextCopy() (string, *x509.Certificate, error) {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		dir := fmt.Sprintf("/tmp/client-%d", time.Now().UnixNano())
		out, err := c.pod.run(fmt.Sprintf("mkdir %[1]s && cp /secrets/%[2]s/tls.crt /secrets/%[2]s/tls.key %[1]s/ && "+
			"cat %[1]s/tls.crt", dir, c.secret))
		if err == nil {
			if certificate := certificateOf([]byte(out)); certificate != nil &&
				time.Until(certificate.NotAfter) > time.Minute {
				return dir, certificate, nil
			}
		}
		if time.Now().After(deadline) {
			return "", nil, fmt.Errorf("the Secret volume of the client held no client certificate for a new round "+
				"by %v: %v", deadline, err)
		}
		select {
		case <-c.stop:
			return "", nil, fmt.Errorf("the client was stopped while it waited for a new client certificate")
		case <-time.After(5 * time.Second):
		}
	}
}

func (c *etcdctlClient) recordError(message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errs = append(c.errs, message)
}

// stopRounds stops the client. It may be called more than once.
func (c *etcdctlClient) stopRounds() {
	select {
	case <-c.stop:
	default:
		close(c.stop)
		_, _ = c.pod.run("touch " + c.log + ".stop")
	}
	select {
	case <-c.done:
	case <-time.After(time.Minute):
	}
}

// expectExcused fails the test with a message and the failed requests, unless election.Excused says that every
// failed request of a client that waits for an answer for wait failed while a member could not write to its disk or
// the cluster had no leader, which ETCD-195 and CP-024 except, as the journals of etcd and the log of the operator
// that evidence reads show. Then it logs them with the stalls that explain them, so that an excused failure does not
// pass silently.
func expectExcused(t *testing.T, message string, failed []string, requests []election.Request, wait time.Duration,
	evidence func() election.Evidence) {
	t.Helper()
	excused, said := election.Excused(requests, wait, evidence())
	if !excused {
		t.Errorf("%s, and not only while a member could not write to its disk or the cluster had no leader (%s):\n%s",
			message, said, strings.Join(failed, "\n"))
		return
	}
	t.Logf("%s, each while a member could not write to its disk or the cluster had no leader, which ETCD-195 and "+
		"CP-024 except:\n%s\nThe failed requests:\n%s", message, said, strings.Join(failed, "\n"))
}

// stopAndVerify stops the client, and fails the test for every request that failed, unless ETCD-195 excepts them as
// expectExcused decides with the evidence, and when the client answered fewer requests than half of the seconds that
// it ran.
func (c *etcdctlClient) stopAndVerify(t *testing.T, evidence func() election.Evidence) {
	t.Helper()
	c.stopRounds()
	c.mu.Lock()
	errs, rounds := append([]string(nil), c.errs...), c.rounds
	c.mu.Unlock()
	for _, err := range errs {
		t.Error(err)
	}
	out := c.pod.mustRun(t, "cat "+c.log)
	var failed []string
	var requests []election.Request
	var first, last int64
	answers := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		request, ok := election.ParseClientLine(line)
		if !ok {
			continue
		}
		if first == 0 {
			first = request.Sent
		}
		last = request.Sent
		answers++
		requests = append(requests, request)
		if !request.OK {
			failed = append(failed, time.Unix(request.Sent, 0).UTC().Format(time.TimeOnly)+" "+
				strings.TrimPrefix(line, strings.Fields(line)[0]+" "))
		}
	}
	t.Logf("the client of ETCD-195 made %d requests in %d rounds from %v to %v", answers, rounds,
		time.Unix(first, 0).UTC(), time.Unix(last, 0).UTC())
	if len(failed) > 0 {
		expectExcused(t, fmt.Sprintf("%d of the %d writes and reads of the client failed", len(failed), answers),
			failed, requests, etcdctlWait, evidence)
	}
	if answers == 0 || int64(answers) < (last-first)/2 {
		t.Errorf("the client made %d requests in %d seconds", answers, last-first)
	}
	if time.Unix(last, 0).Before(c.firstCertificate.NotAfter.Add(-etcdctlStopMargin - 5*time.Second)) {
		t.Errorf("the client stopped at %v, before the certificate that it started with expired at %v",
			time.Unix(last, 0).UTC(), c.firstCertificate.NotAfter)
	}
}
