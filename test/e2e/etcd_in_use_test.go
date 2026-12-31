//go:build e2e

/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// This file has what the tests need for the requirements of docs/specs/etcd/spec.md on removing a member of etcd while
// the cluster is in use (issue #838): the client of ETCD-210, which sends a request to list ConfigMaps and a request
// to patch a ConfigMap once a second to the API server of a control plane, and checks the exception of ETCD-239 and
// ETCD-240 against what it saw; and the check of ETCD-247, that an etcd that the operator stopped starts again by
// itself.

const (
	// writeProbeTimeout is how long one request of the client of ETCD-210 may take before it counts as failed.
	writeProbeTimeout = 10 * time.Second
	// writeProbeNamespace is the namespace of the workload cluster in which the client of ETCD-210 lists and patches
	// ConfigMaps.
	writeProbeNamespace = "etcd-in-use"
	// writeProbeConfigMap is the ConfigMap that the client of ETCD-210 patches, one key of its own for each request.
	writeProbeConfigMap = "probe"
	// leaderObservationSlack is how much later than a request a change of the leader may be seen, since the test
	// asks the members who leads about once a second, and each look takes a moment.
	leaderObservationSlack = 5 * time.Second
	// comebackEarliest and comebackLatest bound when an etcd that the script of ETCD-244 stopped answers again
	// (ETCD-247). The end-to-end test allows half a minute more than three minutes for the looks of the test.
	comebackEarliest = 100 * time.Second
	comebackLatest   = 3*time.Minute + 30*time.Second
)

// writeProbe is the client of ETCD-210: a loop in the client with the administrator's kubeconfig that sends, once a
// second, a request to list the ConfigMaps of writeProbeNamespace and a request to patch writeProbeConfigMap with a
// key of its own, each with a connection of its own, and writes one line for each to a file when it is answered: the
// time it was sent in seconds by the clock of the Pod, the kind, the key, OK or FAILED, the time it was answered, and
// the error.
type writeProbe struct {
	admin clientPod
	file  string
	// offset is the clock of the Pod minus the clock of the test, in seconds.
	offset int64
}

// writeProbeResult is one request of a writeProbe.
type writeProbeResult struct {
	sent, answered int64
	kind, key      string
	ok             bool
	error          string
}

// startWriteProbe creates the namespace and the ConfigMap of the client of ETCD-210 in the workload cluster, starts
// the client, and waits until it has had its first answers.
func startWriteProbe(t *testing.T, admin clientPod) writeProbe {
	t.Helper()
	admin.mustRun(t, fmt.Sprintf("kubectl create namespace %[1]s --dry-run=client -o yaml | kubectl apply -f - && "+
		"kubectl -n %[1]s create configmap %[2]s --dry-run=client -o yaml | kubectl apply -f -",
		writeProbeNamespace, writeProbeConfigMap))
	p := writeProbe{admin: admin, file: fmt.Sprintf("/tmp/write-probe-%d", time.Now().UnixNano())}
	// Every request runs in the background, so that a slow one does not delay the next.
	loop := fmt.Sprintf(`i=0
while [ ! -e %[1]s.stop ]; do
  i=$((i+1)); sent=$(date +%%s)
  ( if out=$(kubectl -n %[3]s patch configmap %[4]s --type merge -p "{\"data\":{\"k${i}\":\"${sent}\"}}" \
      --request-timeout=%[2]ds 2>&1); then echo "${sent} patch k${i} OK $(date +%%s)";
    else echo "${sent} patch k${i} FAILED $(date +%%s) $(echo "${out}" | tr '\n' ' ')"; fi ) >>%[1]s &
  ( if out=$(kubectl -n %[3]s get configmaps -o name --request-timeout=%[2]ds 2>&1); then
      echo "${sent} list - OK $(date +%%s)";
    else echo "${sent} list - FAILED $(date +%%s) $(echo "${out}" | tr '\n' ' ')"; fi ) >>%[1]s &
  sleep 1
done`, p.file, int(writeProbeTimeout.Seconds()), writeProbeNamespace, writeProbeConfigMap)
	admin.mustRun(t, "touch "+p.file)
	p.offset = podClock(t, admin) - time.Now().Unix()
	// The loop runs in the session of kubectl exec, which the test keeps open, as the loop of namespaceProbe does.
	loopCmd := kubectl("-n", etcdNamespace, "exec", admin.name, "--", "sh", "-c", loop)
	var loopOutput bytes.Buffer
	loopCmd.Stdout = &loopOutput
	loopCmd.Stderr = &loopOutput
	if err := loopCmd.Start(); err != nil {
		t.Fatalf("the client of ETCD-210 could not be started: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.run("touch " + p.file + ".stop")
		done := make(chan error, 1)
		go func() { done <- loopCmd.Wait() }()
		var err error
		select {
		case err = <-done:
		case <-time.After(30 * time.Second):
			_ = loopCmd.Process.Kill()
			err = <-done
		}
		if err != nil || loopOutput.Len() > 0 {
			t.Logf("the session of the client of ETCD-210 ended with %v, and printed:\n%s", err, loopOutput.String())
		}
	})

	wait.Poll{What: "the client of ETCD-210 to have its first answers", Within: time.Minute, Every: 2 * time.Second}.
		Until(t, func() (bool, string) {
			var ok int
			for _, r := range p.results(t) {
				if r.ok {
					ok++
				}
			}
			return ok >= 6, fmt.Sprintf("%d requests succeeded", ok)
		})
	return p
}

// stop stops the loop of the client, and waits until every request that it sent has been answered.
func (p writeProbe) stop(t *testing.T) {
	t.Helper()
	p.admin.mustRun(t, "touch "+p.file+".stop")
	time.Sleep(writeProbeTimeout + 5*time.Second)
}

// results reads the requests of the probe that have been answered so far, in the order in which they were sent.
func (p writeProbe) results(t *testing.T) []writeProbeResult {
	t.Helper()
	var results []writeProbeResult
	for _, line := range strings.Split(p.admin.mustRun(t, "cat "+p.file), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 6)
		if len(fields) < 5 {
			continue
		}
		sent, err1 := strconv.ParseInt(fields[0], 10, 64)
		answered, err2 := strconv.ParseInt(fields[4], 10, 64)
		if err1 != nil || err2 != nil {
			t.Fatalf("the client of ETCD-210 wrote a line that cannot be read: %q", line)
		}
		r := writeProbeResult{sent: sent, answered: answered, kind: fields[1], key: fields[2], ok: fields[3] == "OK"}
		if len(fields) == 6 {
			r.error = fields[5]
		}
		results = append(results, r)
	}
	slices.SortStableFunc(results, func(a, b writeProbeResult) int { return int(a.sent - b.sent) })
	return results
}

// testTime returns the time of the test of a time in seconds by the clock of the Pod of the probe.
func (p writeProbe) testTime(podSeconds int64) time.Time {
	return time.Unix(podSeconds-p.offset, 0)
}

// writeProbeCheck is what the client of ETCD-210 saw during one change, and what of ETCD-210, ETCD-239, and ETCD-240
// it broke.
type writeProbeCheck struct {
	patches, lists int
	failedPatches  []writeProbeResult
	failedLists    []writeProbeResult
	// problems holds what broke a requirement, by the requirement.
	problems map[string][]string
}

// checkWriteProbe checks the requests that the client of ETCD-210 sent between two times of the test, the change of
// the Etcd object and the end of the change, against the exception of ETCD-239, with the leaders that followChange
// recorded. A change that begins while no other change is in progress moves the leadership at most once (ETCD-243),
// so at most one request to patch fails.
func checkWriteProbe(t *testing.T, p writeProbe, results []writeProbeResult, from, until time.Time,
	record changeRecord) writeProbeCheck {
	t.Helper()
	c := writeProbeCheck{problems: map[string][]string{}}
	// Every check here is one of the exception of ETCD-239.
	note := func(format string, args ...any) {
		c.problems["ETCD-239"] = append(c.problems["ETCD-239"], fmt.Sprintf(format, args...))
	}
	var inWindow []writeProbeResult
	for _, r := range results {
		sent := p.testTime(r.sent)
		if sent.Before(from.Truncate(time.Second)) || sent.After(until) {
			continue
		}
		inWindow = append(inWindow, r)
		switch r.kind {
		case "patch":
			c.patches++
			if !r.ok {
				c.failedPatches = append(c.failedPatches, r)
			}
		case "list":
			c.lists++
			if !r.ok {
				c.failedLists = append(c.failedLists, r)
			}
		}
	}
	for _, r := range c.failedLists {
		note("a request to list sent at %s failed: %s", timeOf(p.testTime(r.sent)), r.error)
	}
	if len(c.failedPatches) > 1 {
		note("%d requests to patch failed in one change, more than the one of a move of the leadership: %v",
			len(c.failedPatches), c.failedPatches)
	}
	for _, r := range c.failedPatches {
		if r.answered-r.sent > int64(writeProbeTimeout.Seconds()) {
			note("a request to patch sent at %s was answered after %d seconds", timeOf(p.testTime(r.sent)),
				r.answered-r.sent)
		}
		if !strings.Contains(r.error, "Error from server") {
			note("a request to patch sent at %s failed without a server error: %s",
				timeOf(p.testTime(r.sent)), r.error)
		}
		// The leadership moved between the last request to patch that succeeded before and the first that succeeded
		// after: the leader that was seen at the first differs from the one that was seen a moment after the second.
		before, after := r.sent, r.answered
		for _, o := range inWindow {
			if o.kind != "patch" || !o.ok {
				continue
			}
			if o.sent < r.sent {
				before = o.sent
			}
			if o.sent > r.sent {
				after = o.answered
				break
			}
		}
		leaderBefore := record.leaderAt(p.testTime(before))
		leaderAfter := record.leaderAt(p.testTime(after).Add(leaderObservationSlack))
		if leaderBefore == "" || leaderBefore == leaderAfter {
			note("a request to patch sent at %s failed, and the leader was %q before and %q after it",
				timeOf(p.testTime(r.sent)), leaderBefore, leaderAfter)
		}
	}
	t.Logf("the client of ETCD-210 sent %d requests to patch and %d to list from %s to %s, of which %d and %d failed: "+
		"%v %v", c.patches, c.lists, timeOf(from), timeOf(until), len(c.failedPatches), len(c.failedLists),
		c.failedPatches, c.failedLists)
	return c
}

// checkWritesKept checks ETCD-240: every key that a request to patch that succeeded wrote is in the ConfigMap.
func checkWritesKept(t *testing.T, p writeProbe, results []writeProbeResult) {
	t.Helper()
	data := p.admin.mustRun(t, fmt.Sprintf("kubectl -n %s get configmap %s -o go-template="+
		"'{{range $k, $v := .data}}{{$k}}{{\"\\n\"}}{{end}}'", writeProbeNamespace, writeProbeConfigMap))
	keys := map[string]bool{}
	for _, key := range strings.Fields(data) {
		keys[key] = true
	}
	var missing []string
	succeeded := 0
	for _, r := range results {
		if r.kind != "patch" || !r.ok {
			continue
		}
		succeeded++
		if !keys[r.key] {
			missing = append(missing, r.key)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%d of the %d keys that requests to patch that succeeded wrote are missing: %v", len(missing),
			succeeded, missing)
	} else {
		t.Logf("all %d keys that requests to patch that succeeded wrote are in the ConfigMap", succeeded)
	}
}

// checkOneMove checks ETCD-243 for a change that begins while no other change is in progress: the leadership moved
// at most once.
func checkOneMove(t *testing.T, record changeRecord) {
	t.Helper()
	for _, move := range record.leaderMoves {
		t.Logf("the leadership moved from %s to %s, seen at %s", move.from, move.to, timeOf(move.at))
	}
	if len(record.leaderMoves) > 1 {
		t.Errorf("the leadership moved %d times in one change, want at most once", len(record.leaderMoves))
	}
}

// verifyStoppedEtcdStartsAgain checks ETCD-247: with the operator stopped, the script that the operator runs to stop
// etcd before it removes a member (ETCD-244) is run in one member of a cluster of three as the operator would. The
// member stops answering, and answers again between comebackEarliest and comebackLatest later, by the timer in its
// virtual machine, while the other two members stay ready throughout. Then the operator starts again.
func verifyStoppedEtcdStartsAgain(t *testing.T, name string, members []machine, p clientPod, clientSecret string) {
	t.Helper()
	if len(members) != 3 {
		t.Fatalf("the cluster has the members %v, want three", members)
	}
	target := members[len(members)-1]
	// The member list is read before the stop: afterwards a request through the cluster Service can reach the
	// stopped member, which the EndpointSlice still lists while the operator does not run.
	listed, err := readMemberList(p, name, clientSecret)
	if err != nil {
		t.Fatalf("the member list of %s cannot be read: %v", name, err)
	}
	index := -1
	for i, m := range listed {
		if m.Name == target.Name {
			index = i
		}
	}
	if index < 0 {
		t.Fatalf("%s is not in the member list %v", target.Name, memberNames(listed))
	}
	replicas := operatorReplicas(t)
	stopOperator(t)
	defer scaleOperator(t, replicas)

	script := "sudo bash -s <<'KUBERNETESIMAL_STOP'\n" + string(etcdnode.StopEtcdScript()) + "KUBERNETESIMAL_STOP\n"
	began := time.Now()
	sessions := runOverSSH(t, name, []machine{target}, []string{loginUser}, script)
	s := sessions[target.Name][loginUser]
	if s.exit != "0" {
		t.Fatalf("the script that stops etcd exited with %s on %s:\n%s", s.exit, target.Name, s.output)
	}
	stopped := time.Now()
	t.Logf("the script stopped etcd on %s in %s:\n%s", target.Name, stopped.Sub(began).Round(time.Millisecond),
		s.output)

	silent := false
	var back time.Time
	wait.Poll{What: fmt.Sprintf("the etcd of %s to answer again", target.Name), Within: comebackLatest + time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		r, err := countReady(p, name, listed, clientSecret)
		if err != nil {
			return false, err.Error()
		}
		others := r.ready
		if r.healthy[index] {
			others--
		}
		if others < 2 {
			t.Errorf("only %d of the other members were ready at %s: %v", others, timeOf(r.asked), r.answers)
		}
		if !r.healthy[index] {
			silent = true
			return false, fmt.Sprintf("%s does not answer: %v", target.Name, r.answers)
		}
		if !silent {
			t.Fatalf("%s answered at %s, before it was seen not to: %v", target.Name, timeOf(r.asked), r.answers)
		}
		back = r.answered
		return true, ""
	})
	t.Logf("the etcd of %s answered again at %s, %s after the script began and %s after it returned", target.Name,
		timeOf(back), back.Sub(began).Round(time.Second), back.Sub(stopped).Round(time.Second))
	if back.Sub(stopped) < comebackEarliest {
		t.Errorf("the etcd of %s answered again %s after it was stopped, earlier than %s", target.Name,
			back.Sub(stopped), comebackEarliest)
	}
	if back.Sub(began) > comebackLatest {
		t.Errorf("the etcd of %s answered again %s after the script began, later than %s", target.Name,
			back.Sub(began), comebackLatest)
	}
}
