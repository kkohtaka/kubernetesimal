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
)

const (
	// replicaLossBound is the time after the loss of a replica of the API server after which every request of the
	// client of CP-070 succeeds.
	replicaLossBound = 30 * time.Second
	// replicaLossObserved is how long after the loss of a replica of the API server the test keeps the client
	// asking at least, so that requests sent later than replicaLossBound are seen.
	replicaLossObserved = replicaLossBound + 20*time.Second
	// leaseMoveBound is the time within which CP-071 says that another replica holds the Lease.
	leaseMoveBound = time.Minute
	// replicaReplaceBound is the time within which CP-071 says that status.readyReplicas equals spec.replicas again.
	replicaReplaceBound = 5 * time.Minute
	// namespaceProbeTimeout is how long one request of the client of CP-070 may take before it counts as failed.
	namespaceProbeTimeout = 10 * time.Second
)

// componentLeases are the Leases of CP-042 by the component that holds them.
var componentLeases = map[string]string{"controller-manager": "kube-controller-manager", "scheduler": "kube-scheduler"}

// namespaceProbe is the client of CP-070: a loop in the client with the administrator's kubeconfig that sends a request
// for the list of Namespaces once a second, each with a connection of its own, and writes one line for each to a file
// when it is answered: the time it was sent in seconds by the clock of the Pod, and OK, or FAILED and the error.
type namespaceProbe struct {
	admin clientPod
	file  string
}

// startNamespaceProbe starts a namespaceProbe and waits until it has had its first answers.
func startNamespaceProbe(t *testing.T, admin clientPod) namespaceProbe {
	t.Helper()
	p := namespaceProbe{admin: admin, file: fmt.Sprintf("/tmp/probe-%d", time.Now().UnixNano())}
	// Every request runs in the background, so that a slow one does not delay the next.
	loop := fmt.Sprintf(`while [ ! -e %[1]s.stop ]; do
  sent=$(date +%%s)
  ( if out=$(kubectl get namespaces -o name --request-timeout=%[2]ds 2>&1); then echo "${sent} OK";
    else echo "${sent} FAILED $(echo "${out}" | tr '\n' ' ')"; fi ) >>%[1]s &
  sleep 1
done`, p.file, int(namespaceProbeTimeout.Seconds()))
	admin.mustRun(t, "touch "+p.file)
	// The loop runs in the session of kubectl exec, which the test keeps open: a process that it left behind in the
	// background would end with the session. kubectl exec talks to the management cluster only, which the losses do
	// not touch.
	loopCmd := kubectl("-n", etcdNamespace, "exec", admin.name, "--", "sh", "-c", loop)
	var loopOutput bytes.Buffer
	loopCmd.Stdout = &loopOutput
	loopCmd.Stderr = &loopOutput
	if err := loopCmd.Start(); err != nil {
		t.Fatalf("the client that lists the Namespaces could not be started: %v", err)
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
			t.Logf("the session of the client that lists the Namespaces ended with %v, and printed:\n%s", err,
				loopOutput.String())
		}
	})

	deadline := time.Now().Add(time.Minute)
	for {
		var ok int
		for _, r := range p.results(t) {
			if r.ok {
				ok++
			}
		}
		if ok >= 3 {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("the client that lists the Namespaces once a second had no three answers within a minute:\n%s",
				p.admin.mustRun(t, "cat "+p.file))
		}
		time.Sleep(2 * time.Second)
	}
}

// probeResult is one request of a namespaceProbe.
type probeResult struct {
	sent  int64
	ok    bool
	error string
}

// results reads the requests of the probe that have been answered so far.
func (p namespaceProbe) results(t *testing.T) []probeResult {
	t.Helper()
	var results []probeResult
	for _, line := range strings.Split(p.admin.mustRun(t, "cat "+p.file), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(fields) < 2 {
			continue
		}
		sent, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			t.Fatalf("the client that lists the Namespaces wrote a line that cannot be read: %q", line)
		}
		r := probeResult{sent: sent, ok: fields[1] == "OK"}
		if len(fields) == 3 {
			r.error = fields[2]
		}
		results = append(results, r)
	}
	slices.SortFunc(results, func(a, b probeResult) int { return int(a.sent - b.sent) })
	return results
}

// podClock reads the time in seconds by the clock of the client with the administrator's kubeconfig, which the
// probe writes its times by. The test itself may run on another machine than the cluster.
func podClock(t *testing.T, admin clientPod) int64 {
	t.Helper()
	out := admin.mustRun(t, "date +%s")
	now, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		t.Fatalf("the clock of the Pod %s cannot be read: %q", admin.name, out)
	}
	return now
}

// replicaLoss is what the test saw of the loss of one replica.
type replicaLoss struct {
	component string
	pod       string
	// lost is when the Pod was deleted, by the clock of the probe. It is read right before the deletion, so that it
	// is never later than the loss.
	lost int64
	// observed is when the test stopped watching the loss, by the same clock.
	observed int64
}

// controlPlaneGeneration reads metadata.generation of the ControlPlane object of the test, which changes with its
// specification.
func controlPlaneGeneration(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "controlplane", controlPlaneName,
		"-o", "jsonpath={.metadata.generation}/{.spec.replicas}")))
}

// readyPodsOf returns the names of the Pods of a component that are ready and not being deleted.
func readyPodsOf(t *testing.T, component string) []string {
	t.Helper()
	var names []string
	for _, p := range componentPods(t, component) {
		if p.Ready && !p.Deleting {
			names = append(names, p.Name)
		}
	}
	return names
}

// holderPod returns the Pod name in the holder identity of a Lease, which is <hostname>_<id>.
func holderPod(l lease) string {
	name, _, _ := strings.Cut(l.Holder, "_")
	return name
}

// loseReplica deletes one ready Pod of a component, the holder of its Lease for the controller manager and the
// scheduler, and waits until another replica holds the Lease, as CP-071 says, and until the Pod is replaced and
// status.readyReplicas equals spec.replicas again.
func loseReplica(t *testing.T, admin clientPod, component string) replicaLoss {
	t.Helper()
	ready := readyPodsOf(t, component)
	if len(ready) != controlPlaneReplicas {
		t.Fatalf("the %s has the ready Pods %v before the loss, want %d", component, ready, controlPlaneReplicas)
	}
	generation := controlPlaneGeneration(t)
	leaseName, leaderElected := componentLeases[component]
	victim := ready[0]
	if leaderElected {
		victim = holderPod(readLease(t, admin, leaseName))
		if !slices.Contains(ready, victim) {
			t.Fatalf("the Lease %s is held by %q, which is none of the ready Pods %v", leaseName, victim, ready)
		}
	}

	loss := replicaLoss{component: component, pod: victim, lost: podClock(t, admin)}
	start := time.Now()
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "pod", victim, "--wait=false"))
	t.Logf("deleted the Pod %s of the %s", victim, component)

	leaseMoved := !leaderElected
	replaced := false
	var report time.Time
	for !leaseMoved || !replaced {
		if !leaseMoved {
			leaseMoved = leaseMovedAfter(t, admin, component, loss, start)
		}
		if !replaced {
			replaced = replacedAfter(t, component, victim, start)
		}
		if time.Since(report) >= 30*time.Second {
			report = time.Now()
			t.Logf("waiting %v after the loss of %s: Lease moved %v, replaced %v", time.Since(start).Round(time.Second),
				victim, leaseMoved, replaced)
		}
		time.Sleep(2 * time.Second)
	}

	if component == "apiserver" {
		for podClock(t, admin) < loss.lost+int64(replicaLossObserved.Seconds()) {
			time.Sleep(2 * time.Second)
		}
	}
	if after := controlPlaneGeneration(t); after != generation {
		t.Errorf("the generation and spec.replicas of the ControlPlane object changed from %s to %s during the loss",
			generation, after)
	}
	loss.observed = podClock(t, admin)
	return loss
}

// leaseMovedAfter reports whether another replica than the lost one holds the Lease of a component, and checks that
// it is a running replica that acquired the Lease within leaseMoveBound of the loss. It fails the test when the Lease
// has not moved long after that.
func leaseMovedAfter(t *testing.T, admin clientPod, component string, loss replicaLoss, start time.Time) bool {
	t.Helper()
	leaseName := componentLeases[component]
	l, ok := tryReadLease(admin, leaseName)
	if !ok || holderPod(l) == loss.pod || holderPod(l) == "" {
		if time.Since(start) > leaseMoveBound+30*time.Second {
			t.Fatalf("the Lease %s is still held by %q %v after its holder was deleted", leaseName,
				l.Holder, time.Since(start).Round(time.Second))
		}
		return false
	}
	running := slices.ContainsFunc(componentPods(t, component), func(p componentPod) bool {
		return p.Name == holderPod(l) && p.Running && !p.Deleting
	})
	if !running {
		t.Fatalf("the Lease %s moved to %q, which is no running replica of the %s", leaseName, l.Holder, component)
	}
	moved := l.AcquireTime.Unix() - loss.lost
	t.Logf("the Lease %s moved from %s to %s %ds after the loss, by its acquire time",
		leaseName, loss.pod, l.Holder, moved)
	if time.Duration(moved)*time.Second > leaseMoveBound {
		t.Errorf("another replica acquired the Lease %s %ds after the loss, later than %v",
			leaseName, moved, leaseMoveBound)
	}
	return true
}

// replacedAfter reports whether the lost Pod of a component was replaced by a ready one and status.readyReplicas
// equals spec.replicas again. It fails the test when that takes longer than replicaReplaceBound.
func replacedAfter(t *testing.T, component, victim string, start time.Time) bool {
	t.Helper()
	ready := readyPodsOf(t, component)
	if len(ready) == controlPlaneReplicas && !slices.Contains(ready, victim) {
		// The status is read after the replacement is ready, so a value that equals spec.replicas is not one from
		// before the loss.
		if status := readControlPlaneStatus(t); status.ReadyReplicas == controlPlaneReplicas {
			t.Logf("the Pod %s was replaced, and status.readyReplicas is %d again %v after the loss: %v",
				victim, status.ReadyReplicas, time.Since(start).Round(time.Second), ready)
			return true
		}
	}
	if time.Since(start) > replicaReplaceBound {
		t.Fatalf("status.readyReplicas did not equal spec.replicas again within %v after the Pod %s of the %s was "+
			"deleted: %d ready replicas, ready Pods %v", replicaReplaceBound, victim, component,
			readControlPlaneStatus(t).ReadyReplicas, ready)
	}
	return false
}

// tryReadLease reads a Lease like readLease, and reports whether it could, without failing the test.
func tryReadLease(admin clientPod, name string) (lease, bool) {
	raw, err := admin.run("kubectl -n kube-system get lease " + name + " -o json")
	if err != nil {
		return lease{}, false
	}
	l, err := parseLease(raw)
	return l, err == nil
}

// verifyProbeDuring checks the requests of the probe that may have been sent while the test watched a loss: those of
// the API server must succeed when they may have been sent later than replicaLossBound after the loss, and those of
// the other components must all succeed. A request is taken as sent after a time when the second it was sent in ends
// after it, which counts every request that may have been.
func verifyProbeDuring(t *testing.T, results []probeResult, loss replicaLoss) {
	t.Helper()
	from := loss.lost
	if loss.component == "apiserver" {
		from += int64(replicaLossBound.Seconds())
	}
	var asked, failed int
	var failures []string
	for _, r := range results {
		if r.sent+1 <= loss.lost || r.sent > loss.observed {
			continue
		}
		asked++
		if !r.ok {
			failed++
		}
		if r.sent+1 > from && !r.ok {
			failures = append(failures, fmt.Sprintf("sent %ds after the loss: %s", r.sent-loss.lost, r.error))
		}
	}
	t.Logf("the client listed the Namespaces %d times in the %ds after the loss of the Pod %s of the %s, and %d "+
		"failed", asked, loss.observed-loss.lost, loss.pod, loss.component, failed)
	if len(failures) > 0 {
		t.Errorf("after the loss of the Pod %s of the %s, %d requests for the Namespaces failed that must succeed:\n%s",
			loss.pod, loss.component, len(failures), strings.Join(failures, "\n"))
	}
	// The client asks once a second. Fewer answers than half of the seconds means that it stopped asking, and the
	// requests it did not send verified nothing.
	if seconds := loss.observed - loss.lost; int64(asked) < seconds/2 {
		t.Errorf("the client listed the Namespaces only %d times in the %ds after the loss of the Pod %s, not once "+
			"a second", asked, seconds, loss.pod)
	}
}

// verifyReplicaLoss verifies CP-070 and CP-071: it deletes one Pod of each component in turn while a client lists
// the Namespaces once a second.
func verifyReplicaLoss(t *testing.T, c controlPlaneClients) {
	t.Helper()
	probe := startNamespaceProbe(t, c.admin)
	var losses []replicaLoss
	for _, component := range controlPlaneComponents {
		losses = append(losses, loseReplica(t, c.admin, component))
	}
	// The last requests may still wait for their answers.
	time.Sleep(namespaceProbeTimeout + 2*time.Second)
	results := probe.results(t)
	for _, loss := range losses {
		verifyProbeDuring(t, results, loss)
	}
}
