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
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// This file verifies UPG-021, UPG-022, UPG-023, and UPG-024 of docs/specs/upgrade/spec.md on the control plane of
// TestControlPlane: the Pods of the API server, the controller manager, and the scheduler are replaced by a change of
// their Deployments, once with two replicas and once with one, while a client opens new connections five times a
// second and more, while a watch is open, while a slow request to a Pod of the API server that is being stopped is
// in flight, and while the holders of the Leases of the controller manager and the scheduler are read.

const (
	// rollProbeInterval is the time between two requests of the probe of UPG-022, each on a new connection: ten a
	// second, twice the rate that the requirement names.
	rollProbeInterval = "0.1"
	// rollProbeMinimumRate is the rate of requests a second that UPG-022 names, which the probe has to reach.
	rollProbeMinimumRate = 5.0
	// rollProbeTimeout is how long one request of the probe may take, as UPG-022 says.
	rollProbeTimeout = 5 * time.Second
	// rollWatchRestartTimeout is how long the new watch of UPG-023 is kept open to see where it starts.
	rollWatchRestartTimeout = 3 * time.Second
	// slowRequestPadding and slowRequestRate make the slow request of UPG-023: a body of about 12.5 kB sent at 500
	// bytes a second, so that the request takes about 25 seconds, longer than the Pod goes on accepting new requests
	// after it is asked to stop (10 seconds). kube-apiserver answers a create whose body takes 40 seconds to arrive
	// with 504 even when it is not stopping, and one of 30 seconds with 201.
	slowRequestPadding = 12500
	slowRequestRate    = 500
	// slowRequestMinimum is how long the slow request has to have taken, so that it was still in flight when the Pod
	// stopped accepting new requests: it is sent within a few seconds after the Pod is asked to stop.
	slowRequestMinimum = 15 * time.Second
	// rollComponents are the components of the control plane whose Deployments the test changes.
	rollComponents = "apiserver controller-manager scheduler"
)

// rollProbe is the client of UPG-022: a loop in the client with the administrator's kubeconfig that opens a new
// connection to the endpoint every rollProbeInterval, asks for the list of Namespaces, and writes one line for each
// request when it is answered: the time it was sent in seconds by the clock of the Pod, and OK, or FAILED with the exit
// code of curl, the HTTP status, and the error. Nothing is retried.
type rollProbe struct {
	admin clientPod
	file  string
	stop  func()
}

// startRollProbe starts a rollProbe and waits until it has had its first answers.
func startRollProbe(t *testing.T, admin clientPod) *rollProbe {
	t.Helper()
	p := &rollProbe{admin: admin, file: fmt.Sprintf("/tmp/roll-probe-%d", time.Now().UnixNano())}
	// Every request runs in the background, so that a slow one does not delay the next.
	loop := fmt.Sprintf(`server=$(cat /tmp/server)
while [ ! -e %[1]s.stop ]; do
  ( sent=$(date +%%s)
    out=$(curl -sS --max-time %[2]d --cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key \
      -o /dev/null -w '%%{http_code}' "${server}/api/v1/namespaces" 2>&1)
    code=$?
    if [ "${code}" = 0 ] && [ "${out}" = 200 ]; then echo "${sent} OK"
    else echo "${sent} FAILED curl=${code} $(echo "${out}" | tr '\n' ' ')"; fi ) >>%[1]s &
  sleep %[3]s
done`, p.file, int(rollProbeTimeout.Seconds()), rollProbeInterval)
	admin.mustRun(t, "touch "+p.file)
	p.stop = runInSession(t, admin, "the probe of UPG-022", loop, p.file+".stop")
	t.Cleanup(p.stop)

	deadline := time.Now().Add(time.Minute)
	for {
		var ok int
		for _, r := range p.results(t) {
			if r.ok {
				ok++
			}
		}
		if ok >= 10 {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("the probe of UPG-022 had no ten answers within a minute:\n%s", admin.mustRun(t, "cat "+p.file))
		}
		time.Sleep(time.Second)
	}
}

// results reads the requests of the probe that have been answered so far, in the order they were sent.
func (p *rollProbe) results(t *testing.T) []probeResult {
	t.Helper()
	var results []probeResult
	for _, line := range strings.Split(p.admin.mustRun(t, "cat "+p.file), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(fields) < 2 {
			continue
		}
		sent, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			t.Fatalf("the probe of UPG-022 wrote a line that cannot be read: %q", line)
		}
		r := probeResult{sent: sent, ok: fields[1] == "OK"}
		if len(fields) == 3 {
			r.error = fields[2]
		}
		results = append(results, r)
	}
	slices.SortStableFunc(results, func(a, b probeResult) int { return int(a.sent - b.sent) })
	return results
}

// runInSession runs a shell script in the client Pod in a session of kubectl exec that the test keeps open, since a
// process that the session left behind in the background would end with it. The returned function asks the script to
// stop by creating the file stopFile, and waits for the session to end. kubectl exec talks to the management cluster
// only, which the roll does not touch.
func runInSession(t *testing.T, client clientPod, what, script, stopFile string) func() {
	t.Helper()
	cmd := kubectl("-n", etcdNamespace, "exec", client.name, "--", "sh", "-c", script)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s could not be started: %v", what, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	return func() {
		if stopped {
			return
		}
		stopped = true
		_, _ = client.run("touch " + stopFile)
		var err error
		select {
		case err = <-done:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			err = <-done
		}
		if err != nil || out.Len() > 0 {
			t.Logf("the session of %s ended with %v, and printed:\n%s", what, err, out.String())
		}
	}
}

// rollWatch is the watch of UPG-023: a watch of the Namespaces from the resource version of a list, in the client
// with the administrator's kubeconfig, whose events, exit code of curl, and errors are written to files. It asks for
// bookmarks, as the watches of client-go do, so that the resource version that it last saw is a recent one even when
// no Namespace changes: a new Pod of the API server cannot start a watch from a version older than its cache, and
// answers 410 Gone.
type rollWatch struct {
	admin           clientPod
	file            string
	resourceVersion string
	stop            func()
}

// resourceVersionPattern finds the resource versions in a list or in the events of a watch.
var resourceVersionPattern = regexp.MustCompile(`"resourceVersion": *"([0-9]+)"`)

// startRollWatch lists the Namespaces and starts a watch from the resource version of the list.
func startRollWatch(t *testing.T, admin clientPod) *rollWatch {
	t.Helper()
	w := &rollWatch{admin: admin, file: fmt.Sprintf("/tmp/roll-watch-%d", time.Now().UnixNano())}
	list := admin.mustRun(t, `curl -sS --max-time 10 --cacert /tmp/ca.crt --cert /tmp/admin.crt `+
		`--key /tmp/admin.key "$(cat /tmp/server)/api/v1/namespaces?limit=1"`)
	match := resourceVersionPattern.FindStringSubmatch(list)
	if match == nil {
		t.Fatalf("the list of the Namespaces has no resource version:\n%s", list)
	}
	w.resourceVersion = match[1]
	script := fmt.Sprintf(`curl -sS -N --cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key \
  "$(cat /tmp/server)/api/v1/namespaces?watch=1&allowWatchBookmarks=true&resourceVersion=%[2]s" >%[1]s 2>%[1]s.err
echo $? >%[1]s.exit`, w.file, w.resourceVersion)
	w.stop = runInSession(t, admin, "the watch of UPG-023", script, w.file+".stop")
	t.Cleanup(w.stop)
	return w
}

// verifyEnded checks that the watch has ended, without an error other than the end of the stream, and that a new watch
// from the last resource version that it saw starts from that version, or is refused with 410 Expired by a Pod of the
// API server whose cache begins later, after which a list and a watch from its version succeed (UPG-023). It waits
// until timeout for the end.
func (w *rollWatch) verifyEnded(t *testing.T, timeout time.Duration) {
	t.Helper()
	var exit string
	wait.Poll{What: "the end of the watch that was open while the Pods of the API server were replaced",
		Within: timeout, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		out, err := w.admin.run("cat " + w.file + ".exit")
		exit = strings.TrimSpace(out)
		return err == nil && exit != "", fmt.Sprintf("no exit code of curl yet (%v)", err)
	})
	errors := w.admin.mustRun(t, "cat "+w.file+".err")
	if exit != "0" || strings.TrimSpace(errors) != "" {
		t.Errorf("the watch ended with the exit code %s of curl and the error %q, want the end of the stream only",
			exit, errors)
	}
	events := w.admin.mustRun(t, "cat "+w.file)
	if strings.Contains(events, `"type":"ERROR"`) {
		t.Errorf("the watch got an error event before it ended:\n%s", events)
	}
	last := w.resourceVersion
	if matches := resourceVersionPattern.FindAllStringSubmatch(events, -1); len(matches) > 0 {
		last = matches[len(matches)-1][1]
	}
	t.Logf("the watch ended after %d bytes of events and bookmarks; it starts again from the resource version %s",
		len(events), last)

	// A Namespace created after the watch ended is a change after the version that it last saw: a new watch that
	// starts from that version delivers it, and one that starts somewhere later does not.
	marker := fmt.Sprintf("roll-watch-%d", time.Now().UnixNano())
	w.admin.mustRun(t, adminCurl(10, `-X POST -H 'Content-Type: application/json' `+
		`--data '{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": "`+marker+`"}}' -o /dev/null`,
		"/api/v1/namespaces"))
	t.Cleanup(func() { _, _ = w.admin.run(adminCurl(10, "-X DELETE -o /dev/null", "/api/v1/namespaces/"+marker)) })

	restart := w.watchFrom(t, last)
	if restart.status == 200 && !restart.refused() {
		if !restart.added(marker) {
			t.Errorf("a new watch from the resource version %s was accepted, but did not deliver the Namespace %s "+
				"that was created after it, so it did not start from that version:\n%s", last, marker, restart.out)
		}
		return
	}
	// UPG-023 allows one refusal: 410 Expired from a Pod of the API server whose cache begins at a later version.
	expired := tooOldPattern.FindStringSubmatch(restart.out)
	if !restart.expired() || expired == nil || expired[1] != last || !versionAfter(expired[2], last) {
		t.Errorf("a new watch from the resource version %s was not accepted, and the refusal is not 410 Expired "+
			"from a cache that begins after that version:\n%s", last, restart.out)
		return
	}
	t.Logf("a new watch from the resource version %s was refused by a Pod of the API server whose cache begins at %s; "+
		"the client lists again", last, expired[2])
	list := w.admin.mustRun(t, adminCurl(10, "", "/api/v1/namespaces"))
	match := resourceVersionPattern.FindStringSubmatch(list)
	if match == nil || !namePattern(marker).MatchString(list) {
		t.Errorf("the list after the refusal has no resource version or no Namespace %s:\n%s", marker, list)
		return
	}
	if again := w.watchFrom(t, match[1]); again.status != 200 || again.refused() {
		t.Errorf("a new watch from the resource version %s of the list after the refusal was not accepted:\n%s",
			match[1], again.out)
	}
}

// tooOldPattern finds the message of the refusal of a watch from a version older than the cache of the API server:
// the version asked for, and the version at which the cache begins.
var tooOldPattern = regexp.MustCompile(`too old resource version: ([0-9]+) \(([0-9]+)\)`)

// expiredReasonPattern and expiredCodePattern find the reason and the code of a Status of 410 Expired, written compactly
// in an event of a watch or indented in the body of an answer.
var (
	expiredReasonPattern = regexp.MustCompile(`"reason": *"Expired"`)
	expiredCodePattern   = regexp.MustCompile(`"code": *410\b`)
)

// adminCurl is the command of curl in the client with the administrator's kubeconfig, for a path of the API server.
func adminCurl(timeout int, options, path string) string {
	return fmt.Sprintf(`curl -sS --max-time %d --cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key %s `+
		`"$(cat /tmp/server)%s"`, timeout, options, path)
}

// watchAnswer is what a watch of the Namespaces answered within rollWatchRestartTimeout: the HTTP status, and the
// events or the body followed by the status.
type watchAnswer struct {
	status int
	out    string
}

// watchFrom opens a watch of the Namespaces from the resource version rv for a few seconds, after which curl ends it
// with its own time limit, exit code 28.
func (w *rollWatch) watchFrom(t *testing.T, rv string) watchAnswer {
	t.Helper()
	out := w.admin.mustRun(t, fmt.Sprintf(`out=$(curl -sS -N --max-time %d --cacert /tmp/ca.crt `+
		`--cert /tmp/admin.crt --key /tmp/admin.key -w '\nHTTP %%{http_code}' `+
		`"$(cat /tmp/server)/api/v1/namespaces?watch=1&allowWatchBookmarks=true&resourceVersion=%s" 2>/dev/null); echo "${out}"`,
		int(rollWatchRestartTimeout.Seconds()), rv))
	a := watchAnswer{out: out}
	trimmed := strings.TrimSpace(out)
	if i := strings.LastIndex(trimmed, "HTTP "); i >= 0 {
		a.status, _ = strconv.Atoi(strings.TrimSpace(trimmed[i+len("HTTP "):]))
	}
	return a
}

// refused tells whether the API server refused the watch, with an error event or with an error status.
func (a watchAnswer) refused() bool {
	return a.status != 200 || strings.Contains(a.out, `"type":"ERROR"`)
}

// expired tells whether the refusal is 410 with the reason Expired, either as the error event of a watch or as the
// status of the answer.
func (a watchAnswer) expired() bool {
	return a.refused() && expiredReasonPattern.MatchString(a.out) && expiredCodePattern.MatchString(a.out)
}

// added tells whether the watch delivered the creation of the Namespace name.
func (a watchAnswer) added(name string) bool {
	for _, line := range strings.Split(a.out, "\n") {
		if strings.Contains(line, `"type":"ADDED"`) && namePattern(name).MatchString(line) {
			return true
		}
	}
	return false
}

// namePattern finds the name of an object in JSON, written compactly or indented as the API server answers curl.
func namePattern(name string) *regexp.Regexp {
	return regexp.MustCompile(`"name": *"` + regexp.QuoteMeta(name) + `"`)
}

// versionAfter tells whether the resource version a is later than b, both numbers as etcd writes them.
func versionAfter(a, b string) bool {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	return errA == nil && errB == nil && x > y
}

// podState is the state of the Pods of the control plane at one time, by the clock of the client.
type podState struct {
	at   int64
	pods []componentPod
}

func (s podState) String() string {
	var parts []string
	for _, p := range s.pods {
		parts = append(parts, fmt.Sprintf("%s(ready=%t deleting=%t)", p.Name, p.Ready, p.Deleting))
	}
	return fmt.Sprintf("%d: %s", s.at, strings.Join(parts, " "))
}

// slowRequest is the request of UPG-023 that is in flight while a Pod of the API server stops: a SelfSubjectReview
// whose body the client sends slowly, to the address of the Pod, which it starts once the Pod is being deleted.
type slowRequest struct {
	pod  string
	done chan string
}

// startSlowRequest starts the slow request to a Pod of the API server in the client, and returns at once. The client
// prints the times it was sent and answered, by its clock, the exit code of curl, and the HTTP status.
func startSlowRequest(admin clientPod, p componentPod) *slowRequest {
	script := fmt.Sprintf(`{ printf '{"apiVersion": "authentication.k8s.io/v1", "kind": "SelfSubjectReview"'
  head -c %[1]d /dev/zero | tr '\0' ' '; printf '}'; } >/tmp/slow-body-%[2]s
sent=$(date +%%s)
code=$(curl -sS --max-time 90 --limit-rate %[3]d %[4]s--cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key \
  -H 'Content-Type: application/json' --data-binary @/tmp/slow-body-%[2]s -o /dev/null -w '%%{http_code}' \
  "https://%[5]s:6443%[6]s" 2>&1)
exit=$?
echo "${sent} $(date +%%s) ${exit} $(echo "${code}" | tr '\n' ' ')"`,
		slowRequestPadding, p.Name, slowRequestRate, resolveTo(p), controlPlaneHost, selfSubjectReviewPath)
	r := &slowRequest{pod: p.Name, done: make(chan string, 1)}
	go func() {
		out, err := admin.run(script)
		if err != nil {
			out = fmt.Sprintf("%s (kubectl exec: %v)", out, err)
		}
		r.done <- out
	}()
	return r
}

// verify checks that the slow request was answered with 201, and that it took long enough to have been in flight when
// the Pod stopped accepting new requests.
func (r *slowRequest) verify(t *testing.T) {
	t.Helper()
	var out string
	select {
	case out = <-r.done:
	case <-time.After(2 * time.Minute):
		t.Errorf("the slow request to the Pod %s of the API server, which was being deleted, did not end", r.pod)
		return
	}
	fields := strings.Fields(out)
	if len(fields) < 4 {
		t.Errorf("the slow request to the Pod %s printed something that cannot be read: %q", r.pod, out)
		return
	}
	sent, _ := strconv.ParseInt(fields[0], 10, 64)
	answered, _ := strconv.ParseInt(fields[1], 10, 64)
	took := time.Duration(answered-sent) * time.Second
	t.Logf("the slow request to the Pod %s, sent after it was asked to stop, took %v: %s", r.pod, took, out)
	if fields[2] != "0" || fields[len(fields)-1] != "201" {
		t.Errorf("the slow request to the Pod %s of the API server, which it accepted while it was being deleted, "+
			"did not complete: %s", r.pod, out)
	}
	if took < slowRequestMinimum {
		t.Errorf("the slow request to the Pod %s took %v, less than %v, so it may have ended before the Pod stopped "+
			"accepting new requests", r.pod, took, slowRequestMinimum)
	}
}

// leaseSample is the holder of a Lease of CP-042 as the client read it, at a time by the clock of the client.
type leaseSample struct {
	at    int64
	lease lease
}

// leaseRecorder reads the Leases of CP-042 of the controller manager and the scheduler in the background, about once a
// second, for UPG-024.
type leaseRecorder struct {
	mu      sync.Mutex
	samples map[string][]leaseSample
	stop    chan struct{}
	done    chan struct{}
}

// startLeaseRecorder starts a leaseRecorder. It stops when the test ends, if it was not stopped before.
func startLeaseRecorder(t *testing.T, admin clientPod, clock func() int64) *leaseRecorder {
	t.Helper()
	r := &leaseRecorder{samples: map[string][]leaseSample{}, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		for {
			for component, name := range componentLeases {
				if l, ok := tryReadLease(admin, name); ok {
					at := clock()
					r.mu.Lock()
					r.samples[component] = append(r.samples[component], leaseSample{at: at, lease: l})
					r.mu.Unlock()
				}
			}
			select {
			case <-r.stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	t.Cleanup(r.halt)
	return r
}

// read returns the samples of a component read so far, in the order they were read.
func (r *leaseRecorder) read(component string) []leaseSample {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.samples[component])
}

// halt stops the recorder and waits until it has stopped. It may be called more than once.
func (r *leaseRecorder) halt() {
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	<-r.done
}

// stoppedAt returns the first time by the clock of the client at which the Pod name was seen not running or gone in
// states, and whether it was.
func stoppedAt(states []podState, name string) (int64, bool) {
	for _, s := range states {
		running := slices.ContainsFunc(s.pods, func(p componentPod) bool { return p.Name == name && p.Running })
		if !running {
			return s.at, true
		}
	}
	return 0, false
}

// leaseHandover is what verifyLeaseHandovers found for one Pod that held a Lease of CP-042 and stopped.
type leaseHandover struct {
	component string
	pod       string
	stopped   int64
	next      string
	moved     int64
	found     bool
}

// findLeaseHandovers finds, for every Pod of old that the samples show holding the Lease of its component, when it
// stopped by states and which other Pod held the Lease next, if one did yet.
func findLeaseHandovers(t *testing.T, r *leaseRecorder, states []podState, old map[string]string) []leaseHandover {
	t.Helper()
	var handovers []leaseHandover
	for _, component := range slices.Sorted(mapKeysOf(componentLeases)) {
		samples := r.read(component)
		seen := map[string]bool{}
		for i, s := range samples {
			holder := holderPod(s.lease)
			if old[holder] != component || seen[holder] {
				continue
			}
			seen[holder] = true
			h := leaseHandover{component: component, pod: holder}
			var ok bool
			if h.stopped, ok = stoppedAt(states, holder); !ok {
				t.Errorf("the Pod %s, which held the Lease %s, was not seen stopping during the roll", holder,
					componentLeases[component])
				continue
			}
			for _, n := range samples[i+1:] {
				if next := holderPod(n.lease); next != "" && next != holder {
					h.next, h.moved, h.found = next, n.lease.AcquireTime.Unix()-h.stopped, true
					break
				}
			}
			handovers = append(handovers, h)
		}
		if len(seen) == 0 {
			t.Errorf("the Lease %s was never read held by a Pod of the %s from before the roll, so UPG-024 was not "+
				"seen: %v", componentLeases[component], component, samples)
		}
	}
	return handovers
}

// verifyLeaseHandovers checks UPG-024 for a roll: every Pod from before the roll that held the Lease of the controller
// manager or the scheduler stopped, and another Pod of the same component acquired the Lease within leaseMoveBound
// after it stopped, by the acquire time of the Lease. The time at which a Pod stopped is the first time the roll saw it
// not running or gone, so it is up to the interval of the roll later than the real stop. It waits for a handover
// that is still due once the roll is over, and stops the recorder.
func verifyLeaseHandovers(t *testing.T, r *leaseRecorder, states []podState, old map[string]string,
	clock func() int64) {
	t.Helper()
	defer r.halt()
	var handovers []leaseHandover
	for {
		handovers = findLeaseHandovers(t, r, states, old)
		pending := false
		for _, h := range handovers {
			if !h.found && clock() <= h.stopped+int64((leaseMoveBound+30*time.Second).Seconds()) {
				pending = true
			}
		}
		if !pending {
			break
		}
		time.Sleep(time.Second)
	}
	for _, h := range handovers {
		lease := componentLeases[h.component]
		if !h.found {
			t.Errorf("no other Pod of the %s held the Lease %s within %v after %s, which held it, stopped",
				h.component, lease, leaseMoveBound+30*time.Second, h.pod)
			continue
		}
		t.Logf("the Lease %s moved from %s to %s %ds after %s stopped, by its acquire time", lease, h.pod, h.next,
			h.moved, h.pod)
		if !slices.ContainsFunc(states, func(s podState) bool {
			return slices.ContainsFunc(s.pods, func(p componentPod) bool {
				return p.Name == h.next && p.Component == h.component
			})
		}) {
			t.Errorf("the Lease %s moved from %s to %q, which is no Pod of the %s", lease, h.pod, h.next, h.component)
		}
		if time.Duration(h.moved)*time.Second > leaseMoveBound {
			t.Errorf("another Pod of the %s acquired the Lease %s %ds after %s, which held it, stopped, later than %v",
				h.component, lease, h.moved, h.pod, leaseMoveBound)
		}
	}
}

// waitForLeaseHolders waits until the Lease of CP-042 of the controller manager and of the scheduler is each held by a
// Pod of its component that is there and not being deleted. After spec.replicas went down, a Lease can still name a
// Pod that was removed until it expires, and a roll that began then would see no Pod from before it hold the Lease, so
// UPG-024 could not be seen.
func waitForLeaseHolders(t *testing.T, admin clientPod, timeout time.Duration) {
	t.Helper()
	wait.Poll{What: "the Leases of the controller manager and the scheduler to be held by a Pod that is there",
		Within: timeout, Every: time.Second}.Until(t, func() (bool, string) {
		var held []string
		done := true
		for _, component := range slices.Sorted(mapKeysOf(componentLeases)) {
			l, ok := tryReadLease(admin, componentLeases[component])
			holder := holderPod(l)
			there := ok && slices.ContainsFunc(componentPods(t, component), func(p componentPod) bool {
				return p.Name == holder && p.Running && !p.Deleting
			})
			done = done && there
			held = append(held, fmt.Sprintf("%s held by %q (read %t, there %t)", componentLeases[component], holder,
				ok, there))
		}
		return done, strings.Join(held, ", ")
	})
}

// rollControlPlane waits until each Lease of the controller manager and the scheduler is held by a Pod that is there,
// and then changes the Deployments of the API server, the controller manager, and the scheduler so that every Pod is
// replaced, the way that kubectl rollout restart does, and waits until every Pod that was there before is gone
// and replicas new ones of each component are ready. It fails when fewer ready Pods of a component than replicas were
// seen at any time (UPG-021), looking once a second, and when the Lease of the controller manager or the scheduler
// does not move to another Pod of the component within a minute after the Pod that held it stopped (UPG-024). When
// the first Pod of the API server is being deleted, it sends the slow request to it. It returns the state of the Pods
// as it was seen, by the clock of the client, and the slow request.
func rollControlPlane(t *testing.T, admin clientPod, replicas int, clock func() int64) ([]podState, *slowRequest) {
	t.Helper()
	waitForLeaseHolders(t, admin, controlPlaneReplaceTimeout)
	before := map[string]bool{}
	old := map[string]string{}
	for _, p := range componentPods(t, "") {
		before[p.Name] = true
		old[p.Name] = p.Component
	}
	leases := startLeaseRecorder(t, admin, clock)
	began := clock()
	for _, component := range strings.Fields(rollComponents) {
		mustOutput(t, kubectl("-n", etcdNamespace, "rollout", "restart", "deployment",
			controlPlaneName+"-"+component))
	}
	var states []podState
	var slow *slowRequest
	wait.Poll{What: "the Pods of the control plane to be replaced", Within: controlPlaneReplaceTimeout,
		Every: time.Second}.Until(t, func() (bool, string) {
		pods := componentPods(t, "")
		states = append(states, podState{at: clock(), pods: pods})
		ready := map[string]int{}
		var old, all int
		for _, p := range pods {
			if p.Ready && !p.Deleting {
				ready[p.Component]++
			}
			if before[p.Name] {
				old++
			}
			if slow == nil && p.Component == "apiserver" && p.Deleting && p.Address != "" {
				slow = startSlowRequest(admin, p)
			}
			all++
		}
		done := old == 0 && all == replicas*len(strings.Fields(rollComponents))
		for _, component := range strings.Fields(rollComponents) {
			if ready[component] < replicas {
				t.Errorf("only %d Pods of the %s were ready while they were replaced, want at least %d: %v",
					ready[component], component, replicas, states[len(states)-1])
			}
			if ready[component] != replicas {
				done = false
			}
		}
		return done, fmt.Sprint(states[len(states)-1])
	})
	t.Logf("the Pods of the control plane, %d of each component, were replaced in %ds", replicas, clock()-began)
	verifyLeaseHandovers(t, leases, states, old, clock)
	if slow == nil {
		t.Errorf("no Pod of the API server was seen being deleted, so no slow request was sent")
	}
	return states, slow
}

// verifyRollProbe checks UPG-022 for the requests of the probe that were sent from began to ended by the clock of the
// client: at least rollProbeMinimumRate a second, and none failed. A failed request is reported with the state of the
// Pods of the control plane around the time it was sent.
func verifyRollProbe(t *testing.T, p *rollProbe, began, ended int64, states []podState) {
	t.Helper()
	var sent, failed int
	for _, r := range p.results(t) {
		if r.sent < began || r.sent > ended {
			continue
		}
		sent++
		if r.ok {
			continue
		}
		failed++
		var around []string
		for _, s := range states {
			if s.at >= r.sent-2 && s.at <= r.sent+2 {
				around = append(around, s.String())
			}
		}
		t.Errorf("a request sent at %d failed: %s; the Pods of the control plane around it:\n%s", r.sent, r.error,
			strings.Join(around, "\n"))
	}
	seconds := ended - began + 1
	rate := float64(sent) / float64(seconds)
	t.Logf("the probe sent %d requests in %ds, %.1f a second, from before the first change until the control plane "+
		"was available again after the last; %d failed", sent, seconds, rate, failed)
	if rate < rollProbeMinimumRate {
		t.Errorf("the probe sent %.1f requests a second, want at least %.0f", rate, rollProbeMinimumRate)
	}
}

// verifyRoll verifies UPG-021, UPG-022, UPG-023, and UPG-024: the Pods of the control plane are replaced by a change of their
// Deployments with two replicas, and then with one, while the probe of UPG-022 runs, a watch is open, and a slow
// request is in flight to a Pod of the API server that is being stopped. The probe counts every request from before
// the first change until the control plane is available again after the last, and spec.replicas is set back to two in
// the end.
func verifyRoll(t *testing.T, c controlPlaneClients) {
	t.Helper()
	waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneReplaceTimeout)
	offset := podClock(t, c.admin) - time.Now().Unix()
	clock := func() int64 { return time.Now().Unix() + offset }
	probe := startRollProbe(t, c.admin)
	began := clock()

	t.Logf("the Pods of the control plane, %d of each component, are replaced while a watch is open",
		controlPlaneReplicas)
	watch := startRollWatch(t, c.admin)
	states, slow := rollControlPlane(t, c.admin, controlPlaneReplicas, clock)
	watch.verifyEnded(t, controlPlaneReplaceTimeout)
	if slow != nil {
		slow.verify(t)
	}

	t.Log("spec.replicas becomes one, and the Pods of the control plane are replaced while a watch is open")
	setControlPlaneReplicas(t, 1)
	t.Cleanup(func() {
		setControlPlaneReplicas(t, controlPlaneReplicas)
		waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneReplaceTimeout)
		waitUntilAvailable(t, controlPlaneReplaceTimeout)
	})
	waitForReadyAPIServers(t, 1, controlPlaneReplaceTimeout)
	watch = startRollWatch(t, c.admin)
	more, slow := rollControlPlane(t, c.admin, 1, clock)
	states = append(states, more...)
	watch.verifyEnded(t, controlPlaneReplaceTimeout)
	if slow != nil {
		slow.verify(t)
	}

	waitUntilAvailableWith(t, 1, controlPlaneReplaceTimeout)
	ended := clock()
	verifyRollProbe(t, probe, began, ended, states)
	probe.stop()
}

// waitUntilAvailableWith waits until the ControlPlane object of the test has the condition Available True and
// status.readyReplicas equals replicas, as waitUntilAvailable does for controlPlaneReplicas.
func waitUntilAvailableWith(t *testing.T, replicas int, timeout time.Duration) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the ControlPlane object %s to become available with %d ready replicas",
		controlPlaneName, replicas), Within: timeout, Every: time.Second}.Until(t, func() (bool, string) {
		status := readControlPlaneStatus(t)
		available, reason, _ := status.available()
		return available == "True" && status.ReadyReplicas == replicas, fmt.Sprintf(
			"condition Available %q (%s), %d ready replicas", available, reason, status.ReadyReplicas)
	})
}
