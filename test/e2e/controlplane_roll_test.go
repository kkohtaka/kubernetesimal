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
	"testing"
	"time"
)

// This file verifies UPG-021, UPG-022, and UPG-023 of docs/specs/upgrade/spec.md on the control plane of
// TestControlPlane: the Pods of the API server are replaced by a change of their Deployment, once with two replicas
// and once with one, while a client opens new connections five times a second and more, and while a watch is open.

const (
	// rollProbeInterval is the time between two requests of the probe of UPG-022, each on a new connection: ten a
	// second, twice the rate that the requirement names.
	rollProbeInterval = "0.1"
	// rollProbeMinimumRate is the rate of requests a second that UPG-022 names, which the probe has to reach.
	rollProbeMinimumRate = 5.0
	// rollProbeTimeout is how long one request of the probe may take, as UPG-022 says.
	rollProbeTimeout = 5 * time.Second
	// rollWatchRestartTimeout is how long the new watch of UPG-023 is kept open to see that it is accepted.
	rollWatchRestartTimeout = 3 * time.Second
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
// from the last resource version that it saw is accepted. It waits until timeout for the end.
func (w *rollWatch) verifyEnded(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var exit string
	for {
		out, err := w.admin.run("cat " + w.file + ".exit")
		if err == nil && strings.TrimSpace(out) != "" {
			exit = strings.TrimSpace(out)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the watch that was open while the Pods of the API server were replaced did not end within %v "+
				"after they were replaced", timeout)
		}
		time.Sleep(2 * time.Second)
	}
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

	// The new watch is open for a few seconds, and curl ends it with its own time limit, exit code 28.
	restart := w.admin.mustRun(t, fmt.Sprintf(`out=$(curl -sS -N --max-time %d --cacert /tmp/ca.crt `+
		`--cert /tmp/admin.crt --key /tmp/admin.key -w '\nHTTP %%{http_code}' `+
		`"$(cat /tmp/server)/api/v1/namespaces?watch=1&allowWatchBookmarks=true&resourceVersion=%s" 2>/dev/null); echo "${out}"`,
		int(rollWatchRestartTimeout.Seconds()), last))
	if !strings.HasSuffix(strings.TrimSpace(restart), "HTTP 200") || strings.Contains(restart, `"type":"ERROR"`) {
		t.Errorf("a new watch from the resource version %s was not accepted:\n%s", last, restart)
	}
}

// podState is the state of the Pods of the API server at one time of the roll, by the clock of the client.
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

// rollAPIServer changes the Deployment of the API server so that every Pod is replaced, the way that kubectl
// rollout restart does, and waits until every Pod that was there before is gone and replicas new ones are ready. It
// returns the state of the Pods as it was seen every second, by the clock of the client, and the times at which the
// roll began and ended by that clock. It fails when fewer ready Pods than replicas were seen at any time (UPG-021).
func rollAPIServer(t *testing.T, admin clientPod, replicas int) (int64, int64, []podState) {
	t.Helper()
	offset := podClock(t, admin) - time.Now().Unix()
	clock := func() int64 { return time.Now().Unix() + offset }
	before := map[string]bool{}
	for _, p := range componentPods(t, "apiserver") {
		before[p.Name] = true
	}
	began := clock()
	mustOutput(t, kubectl("-n", etcdNamespace, "rollout", "restart", "deployment", controlPlaneName+"-apiserver"))
	deadline := time.Now().Add(controlPlaneReplaceTimeout)
	var states []podState
	for {
		pods := componentPods(t, "apiserver")
		states = append(states, podState{at: clock(), pods: pods})
		var ready, old int
		for _, p := range pods {
			if p.Ready && !p.Deleting {
				ready++
			}
			if before[p.Name] {
				old++
			}
		}
		if ready < replicas {
			t.Errorf("only %d Pods of the API server were ready while they were replaced, want at least %d: %v",
				ready, replicas, states[len(states)-1])
		}
		if old == 0 && ready == replicas && len(pods) == replicas {
			ended := clock()
			t.Logf("the %d Pods of the API server were replaced in %ds", replicas, ended-began)
			return began, ended, states
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Pods of the API server were not replaced within %v: %v", controlPlaneReplaceTimeout,
				states[len(states)-1])
		}
		time.Sleep(time.Second)
	}
}

// verifyRollProbe checks UPG-022 for the requests of the probe that were sent from began to ended by the clock of the
// client: at least rollProbeMinimumRate a second, and none failed. A failed request is reported with the state of the
// Pods of the API server around the time it was sent.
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
		t.Errorf("a request sent at %d failed: %s; the Pods of the API server around it:\n%s", r.sent, r.error,
			strings.Join(around, "\n"))
	}
	seconds := ended - began + 1
	rate := float64(sent) / float64(seconds)
	t.Logf("the probe sent %d requests in %ds, %.1f a second, while the Pods of the API server were replaced; %d "+
		"failed", sent, seconds, rate, failed)
	if rate < rollProbeMinimumRate {
		t.Errorf("the probe sent %.1f requests a second while the Pods of the API server were replaced, want at "+
			"least %.0f", rate, rollProbeMinimumRate)
	}
}

// verifyRoll verifies UPG-021, UPG-022, and UPG-023: the Pods of the API server are replaced by a change of their
// Deployment with two replicas, and then with one, while the probe of UPG-022 runs and a watch is open, and spec.replicas
// is set back to two in the end.
func verifyRoll(t *testing.T, c controlPlaneClients) {
	t.Helper()
	waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneReplaceTimeout)
	probe := startRollProbe(t, c.admin)

	t.Logf("the %d Pods of the API server are replaced while a watch is open", controlPlaneReplicas)
	watch := startRollWatch(t, c.admin)
	began, ended, states := rollAPIServer(t, c.admin, controlPlaneReplicas)
	verifyRollProbe(t, probe, began, ended, states)
	watch.verifyEnded(t, controlPlaneReplaceTimeout)

	t.Log("spec.replicas becomes one, and the Pod of the API server is replaced while a watch is open")
	setControlPlaneReplicas(t, 1)
	t.Cleanup(func() {
		setControlPlaneReplicas(t, controlPlaneReplicas)
		waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneReplaceTimeout)
		waitUntilAvailable(t, controlPlaneReplaceTimeout)
	})
	waitForReadyAPIServers(t, 1, controlPlaneReplaceTimeout)
	watch = startRollWatch(t, c.admin)
	began, ended, states = rollAPIServer(t, c.admin, 1)
	verifyRollProbe(t, probe, began, ended, states)
	watch.verifyEnded(t, controlPlaneReplaceTimeout)
	probe.stop()
}
