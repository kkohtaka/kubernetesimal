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

// This file holds TestEtcdMinorUpgrade (issue #736), the end-to-end test of an update of the etcd of a Cluster object
// to the next minor version: ETCD-207, ETCD-208, ETCD-210 with ETCD-239, ETCD-240, and ETCD-243, and the end-to-end
// claim of CLUSTER-157, followed by the smoke subset of the conformance tests.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	"github.com/kkohtaka/kubernetesimal/test/e2e/minorupgrade"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// etcdUpgradeClusterName is the Cluster object of the test, and so its Etcd and its ControlPlane object. It
	// differs from the objects of the other tests, so that 'make e2e-local', which runs every group on one cluster,
	// never mixes them.
	etcdUpgradeClusterName = "etcd-upgrade"
	// etcdUpgradePoolName is the NodePool object of the sample, which the smoke subset runs on.
	etcdUpgradePoolName = etcdUpgradeClusterName + "-workers"
	// etcdUpgradeReplicas is the number of etcd members: ETCD-210 holds for three or more.
	etcdUpgradeReplicas = 3
	// etcdUpgradeFromEnv names the environment variable with the minor version of etcd to update from, such as 3.5.
	// It is 3.6 by default. The update from 3.5 is run by hand (docs/specs/etcd/plan.md, the row of ETCD-207).
	etcdUpgradeFromEnv = "E2E_ETCD_UPGRADE_FROM"
	// etcdUpgradeDefaultFrom is the minor version of etcd that the test updates from by default.
	etcdUpgradeDefaultFrom = "3.6"
	// etcdUpgradeChangeTimeout is how long each change of the version may take until it has spec.replicas members
	// of the new specification. The experiment of #719 took 8 to 15 minutes for a whole update.
	etcdUpgradeChangeTimeout = 25 * time.Minute
	// etcdUpgradeCompleteTimeout is how long an update may take to be complete (ETCD-206) once the members are
	// replaced: etcd raises its cluster version, and the operator shows it within one minute.
	etcdUpgradeCompleteTimeout = 5 * time.Minute
	// etcdUpgradeWorkloadNamespace is the namespace of the workload cluster with the objects that the test writes
	// before the update.
	etcdUpgradeWorkloadNamespace = "e2e-etcd-upgrade"
	// etcdUpgradeDiagnostics is the directory under keptOperatorLogs into which a failed run of the test writes the
	// journal of etcd of every member, the events, and the log of the operator.
	etcdUpgradeDiagnostics = "etcd-minor-upgrade"
	// memberListInterval is how long the recorder of the member list sleeps between two requests. A learner stays a
	// learner for several seconds at least: its etcd starts only after it was added (ETCD-151).
	memberListInterval = "0.3"
)

// etcdUpgradeVersions returns the versions that the test updates between: the latest supported version of the minor
// version of etcdUpgradeFromEnv, and the latest supported version of the next minor version.
func etcdUpgradeVersions(t *testing.T) (string, string) {
	t.Helper()
	minor := os.Getenv(etcdUpgradeFromEnv)
	if minor == "" {
		minor = etcdUpgradeDefaultFrom
	}
	from, to, err := minorupgrade.Versions(slices.Collect(maps.Keys(etcdrelease.Checksums)), minor)
	if err != nil {
		t.Fatalf("%s=%s: %v", etcdUpgradeFromEnv, minor, err)
	}
	return from, to
}

// etcdUpgradeObject is what the test reads of the Etcd object or of the Cluster object.
type etcdUpgradeObject struct {
	Metadata struct {
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		Version string `json:"version"`
		Etcd    struct {
			Version string `json:"version"`
		} `json:"etcd"`
	} `json:"spec"`
	Status struct {
		Version     string            `json:"version"`
		EtcdVersion string            `json:"etcdVersion"`
		Conditions  []objectCondition `json:"conditions"`
	} `json:"status"`
}

// readEtcdUpgradeObject reads the object of a kind of etcdNamespace.
func readEtcdUpgradeObject(t *testing.T, kind, name string) etcdUpgradeObject {
	t.Helper()
	var obj etcdUpgradeObject
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", kind, name, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		t.Fatalf("the %s object %s cannot be read: %v\n%s", kind, name, err, raw)
	}
	return obj
}

// patchClusterEtcdVersion changes spec.etcd.version of the Cluster object name, and returns the generation that the
// change gave it, and when it was made.
func patchClusterEtcdVersion(t *testing.T, name, version string) (int64, time.Time) {
	t.Helper()
	at := time.Now()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "cluster", name, "--type=merge", "-p",
		fmt.Sprintf(`{"spec": {"etcd": {"version": %q}}}`, version), "-o", "jsonpath={.metadata.generation}"))
	var generation int64
	if _, err := fmt.Sscan(strings.TrimSpace(out), &generation); err != nil {
		t.Fatalf("the generation of the Cluster object %s cannot be read after the change: %q", name, out)
	}
	t.Logf("spec.etcd.version of the Cluster object %s was changed to %s at %s, with the generation %d", name,
		version, timeOf(at), generation)
	return generation, at
}

// waitForEtcdVersion waits until the update of the Etcd object name to version is complete, as ETCD-206 says: the
// condition VersionUpToDate is True with the observedGeneration of the change of spec.version, which the Cluster object
// passed down. It also waits for status.version to be version (ETCD-205). It returns when it was complete.
func waitForEtcdVersion(t *testing.T, name, version string, within time.Duration) time.Time {
	t.Helper()
	generation := int64(0)
	wait.Poll{What: fmt.Sprintf("the update of the Etcd object %s to %s to be complete", name, version),
		Within: within, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		e := readEtcdUpgradeObject(t, "etcd", name)
		if e.Spec.Version != version {
			return false, fmt.Sprintf("spec.version is %s", e.Spec.Version)
		}
		if generation == 0 {
			generation = e.Metadata.Generation
		}
		c := conditionOf(e.Status.Conditions, "VersionUpToDate")
		state := fmt.Sprintf("generation %d of the change, status.version %q, %s", generation, e.Status.Version, c)
		return c.Status == "True" && c.ObservedGeneration == generation && e.Status.Version == version, state
	})
	return time.Now()
}

// waitForClusterEtcdVersion checks CLUSTER-157 at the end of an update of the etcd of the Cluster object name: the
// condition EtcdVersionUpToDate becomes True with the observedGeneration that the change of spec.etcd.version gave the
// Cluster object, and status.etcdVersion is then version. It returns the reasons of the condition that it saw in
// their order.
func waitForClusterEtcdVersion(t *testing.T, name, version string, generation int64) []string {
	t.Helper()
	var reasons []string
	wait.Poll{What: fmt.Sprintf("EtcdVersionUpToDate of the Cluster object %s for the generation %d", name,
		generation), Within: etcdUpgradeCompleteTimeout, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		c := readEtcdUpgradeObject(t, "cluster", name)
		condition := conditionOf(c.Status.Conditions, "EtcdVersionUpToDate")
		if len(reasons) == 0 || reasons[len(reasons)-1] != condition.Reason {
			reasons = append(reasons, condition.Reason)
		}
		state := fmt.Sprintf("generation %d, status.etcdVersion %q, %s", c.Metadata.Generation, c.Status.EtcdVersion,
			condition)
		return condition.Status == "True" && condition.Reason == "UpToDate" &&
			condition.ObservedGeneration == generation && c.Status.EtcdVersion == version, state
	})
	return reasons
}

// waitForClusterWithoutNodes waits until the Cluster object name, whose node pool has no node, is as far as it gets
// without one: Available is True with the reason ControlPlaneAvailable, and Ready is False with the reason NoNodes
// (CLUSTER-072), both for the generation that the object was created with.
func waitForClusterWithoutNodes(t *testing.T, name string, generation int64) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the Cluster object %s to be available, without nodes", name),
		Within: clusterReadyTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		c := readEtcdUpgradeObject(t, "cluster", name)
		available := conditionOf(c.Status.Conditions, "Available")
		ready := conditionOf(c.Status.Conditions, "Ready")
		return available.Status == "True" && available.Reason == "ControlPlaneAvailable" &&
				available.ObservedGeneration == generation && ready.Status == "False" && ready.Reason == "NoNodes" &&
				ready.ObservedGeneration == generation,
			fmt.Sprintf("%s; %s", available, ready)
	})
}

// askVersions asks every member of a member list that has started for /version, at the client URL that it
// advertises, and returns what each answered.
func askVersions(p clientPod, etcd string, members []listedMember, clientSecret string) []minorupgrade.VersionAnswer {
	var script strings.Builder
	for i, m := range members {
		if host := clientHost(m); host != "" {
			script.WriteString(curlCommand(fmt.Sprintf("VERSION %d", i), memberTarget(etcd, m.Name, host,
				"/version"), clientSecret))
		}
	}
	at := time.Now().Unix()
	out := ""
	if script.Len() > 0 {
		out, _ = p.run(script.String())
	}
	answers := make([]minorupgrade.VersionAnswer, 0, len(members))
	for i, m := range members {
		a := minorupgrade.VersionAnswer{At: at, Member: m.Name}
		if ok, response, _ := findResponse(out, fmt.Sprintf("VERSION %d", i)); ok {
			a.Server, a.Cluster, _ = minorupgrade.ParseVersion(response)
		}
		answers = append(answers, a)
	}
	return answers
}

// askVersionsNow reads the member list of the Etcd object name and asks each of its members for /version.
func askVersionsNow(t *testing.T, p clientPod, name string) []minorupgrade.VersionAnswer {
	t.Helper()
	members, err := readMemberList(p, name, "api-client-"+name)
	if err != nil {
		t.Fatalf("the member list of %s cannot be read: %v", name, err)
	}
	answers := askVersions(p, name, members, "api-client-"+name)
	t.Logf("the members answered /version: %+v", answers)
	return answers
}

// etcdNodeNames returns the names of the EtcdNode objects of the Etcd object name, sorted.
func etcdNodeNames(t *testing.T, name string) []string {
	t.Helper()
	var names []string
	for _, n := range etcdNodes(t, name) {
		names = append(names, n.Name)
	}
	sort.Strings(names)
	return names
}

// podLoop is a shell loop that runs in a client Pod, in the session of a kubectl exec that the test keeps open, and
// writes to a file of the Pod until a file next to it exists.
type podLoop struct {
	pod  clientPod
	file string
}

// startPodLoop starts a loop, which has to end once the file <file>.stop exists, in a client Pod. When the test ends,
// it stops the loop if it is still running.
func startPodLoop(t *testing.T, p clientPod, file, loop, what string) podLoop {
	t.Helper()
	p.mustRun(t, "touch "+file)
	cmd := kubectl("-n", etcdNamespace, "exec", p.name, "--", "sh", "-c", loop)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s could not be started: %v", what, err)
	}
	t.Cleanup(func() {
		_, _ = p.run("touch " + file + ".stop")
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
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
	})
	return podLoop{pod: p, file: file}
}

// stop stops the loop and waits a moment for its last line.
func (l podLoop) stop(t *testing.T) {
	t.Helper()
	l.pod.mustRun(t, "touch "+l.file+".stop")
	time.Sleep(5 * time.Second)
}

// read returns what the loop wrote so far.
func (l podLoop) read(t *testing.T) string {
	t.Helper()
	return l.pod.mustRun(t, "cat "+l.file)
}

// startMemberListRecorder starts a loop in the client Pod p that reads the member list of the Etcd object name
// through its cluster Service every memberListInterval seconds, linearizable, and writes each answer on a line, after
// the time in seconds. ETCD-151 asks that every new member is first a learner and then promoted, which a look every
// second at many things, as followChange takes, can miss.
func startMemberListRecorder(t *testing.T, p clientPod, name string) podLoop {
	t.Helper()
	file := fmt.Sprintf("/tmp/member-lists-%d", time.Now().UnixNano())
	to := clusterTarget(name, "/v3/cluster/member/list")
	loop := fmt.Sprintf(`while [ ! -e %[1]s.stop ]; do
  at=$(date +%%s)
  r=$(curl -sS --max-time 3 %[2]s--data '{"linearizable": true}' https://%[3]s:2379%[4]s 2>&1 | tr '\n' ' ')
  echo "${at} ${r}" >>%[1]s
  sleep %[5]s
done`, file, curlOptions(to, "api-client-"+name), to.host, to.path, memberListInterval)
	return startPodLoop(t, p, file, loop, "the recorder of the member list")
}

// etcdJournals follows the journal of etcd.service of every member of an Etcd object from a Pod of its own for each
// member, which runs journalctl over SSH from the moment the virtual machine has an address. The Pod keeps the
// journal in its log after the member and its virtual machine are gone, so that a failed run can keep the journal of
// a member that the update removed. The lines that look like they hold a private key are left out in the member.
type etcdJournals struct {
	t    *testing.T
	name string
	mu   sync.Mutex
	// pods holds the Pod of each member, by the name of the member.
	pods       map[string]string
	stop, done chan struct{}
}

// followEtcdJournals starts to follow the journals of the members of the Etcd object name, and looks for new members
// every two seconds until stopFollowing is called, so that a member that is removed soon after it was added is caught. When the test ends, the Pods are deleted.
func followEtcdJournals(t *testing.T, name string) *etcdJournals {
	t.Helper()
	j := &etcdJournals{t: t, name: name, pods: map[string]string{}, stop: make(chan struct{}),
		done: make(chan struct{})}
	t.Cleanup(func() {
		j.stopFollowing()
		for _, pod := range j.podNames() {
			_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", pod, "--wait=false"))
		}
	})
	j.look()
	go func() {
		defer close(j.done)
		for {
			select {
			case <-j.stop:
				return
			case <-time.After(2 * time.Second):
			}
			j.look()
		}
	}()
	return j
}

// look starts a Pod for every member that has an address and none yet, also for one whose virtual machine is being
// deleted, which may still answer. It runs in a goroutine, so it fails nothing.
func (j *etcdJournals) look() {
	raw, err := output(kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-l", etcdMachineSelector,
		"-o", "json"))
	if err != nil {
		return
	}
	current, err := parseMachines(raw)
	if err != nil {
		return
	}
	nodes, err := output(kubectl("-n", etcdNamespace, "get", "etcdnodes", "-l", partOfLabel+"="+j.name, "-o",
		"jsonpath={.items[*].metadata.name}"))
	if err != nil {
		return
	}
	members := map[string]bool{}
	for _, n := range strings.Fields(nodes) {
		members[n] = true
	}
	for _, m := range current {
		j.mu.Lock()
		_, started := j.pods[m.Name]
		j.mu.Unlock()
		if !members[m.Name] || started || m.Address == "" {
			continue
		}
		if pod, err := j.start(m); err == nil {
			j.mu.Lock()
			j.pods[m.Name] = pod
			j.mu.Unlock()
		}
	}
}

// start creates the Pod that follows the journal of the member m.
func (j *etcdJournals) start(m machine) (string, error) {
	keyPair := "ssh-keypair-" + j.name
	hostKeyPair := "ssh-host-keypair-" + m.Name
	// The member filters the journal, with a grep that writes each line at once, so that what was read is in the
	// log of the Pod even while the session lasts.
	remote := fmt.Sprintf("sudo -n journalctl -u etcd.service -f -n all --no-pager -o short-iso-precise "+
		"--cursor-file=/tmp/e2e-etcd-journal-cursor 2>&1 | grep --line-buffered -vE \"%s\"",
		strings.Join(secretSigns, "|"))
	script := fmt.Sprintf(`install -m 0600 /secrets/%[1]s/ssh-privatekey /tmp/id
printf '%%s %%s\n' %[2]s "$(cat /secrets/%[3]s/ssh-publickey)" >/tmp/known_hosts
while true; do
  ssh -i /tmp/id -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes \
    -o UserKnownHostsFile=/tmp/known_hosts -o ConnectTimeout=10 -o ServerAliveInterval=5 \
    -o ServerAliveCountMax=3 %[4]s@%[2]s '%[5]s' 2>&1
  echo "=== the session to %[6]s ended at $(date -u +%%H:%%M:%%S), and starts again"
  sleep 5
done`, keyPair, m.Address, hostKeyPair, loginUser, remote, m.Name)
	encoded, err := json.Marshal(script)
	if err != nil {
		return "", err
	}
	pod := fmt.Sprintf("etcd-journal-%d", time.Now().UnixNano())
	manifest := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0, "automountServiceAccountToken": false,
			"containers": [{"name": "journal", "image": %q, "command": ["sh", "-c", %s],
				"resources": {"requests": {"memory": "16Mi"}},
				"volumeMounts": [{"name": "key", "mountPath": "/secrets/%s", "readOnly": true},
					{"name": "host", "mountPath": "/secrets/%s", "readOnly": true}]}],
			"volumes": [{"name": "key", "secret": {"secretName": %q}},
				{"name": "host", "secret": {"secretName": %q}}]}}`,
		pod, etcdNamespace, sshClientImage, encoded, keyPair, hostKeyPair, keyPair, hostKeyPair)
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(manifest)
	if _, err := output(apply); err != nil {
		return "", err
	}
	j.t.Logf("the journal of etcd of %s is followed by the Pod %s", m.Name, pod)
	return pod, nil
}

// stopFollowing stops looking for new members. The Pods keep following until the test ends.
func (j *etcdJournals) stopFollowing() {
	select {
	case <-j.stop:
	default:
		close(j.stop)
	}
	<-j.done
}

// podNames returns the Pods, by the name of their member.
func (j *etcdJournals) podNames() map[string]string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return maps.Clone(j.pods)
}

// keepEtcdUpgradeDiagnostics writes, into a directory of its own under keptOperatorLogs, which the main workflow
// uploads when a shard fails and hack/e2e/local.sh keeps for a failed run, what is needed to find the cause of a
// failure: the journal of etcd of every member that the test saw, the objects and the events of the management
// cluster, the events of the workload cluster, and the log of the operator. They go to files, since the journals of
// six members are too long for the log of the test.
func keepEtcdUpgradeDiagnostics(t *testing.T, journals *etcdJournals, admin clientPod) {
	t.Helper()
	dir := filepath.Join(repositoryRoot, keptOperatorLogs, etcdUpgradeDiagnostics+"-"+
		time.Now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Logf("the diagnostics cannot be written: %v", err)
		return
	}
	write := func(name, content string, err error) {
		if err != nil {
			content += fmt.Sprintf("\n(failed: %v)\n", err)
		}
		var kept strings.Builder
		for line := range strings.Lines(content) {
			if !containsAny(line, secretSigns) {
				kept.WriteString(line)
			}
		}
		if werr := os.WriteFile(filepath.Join(dir, name), []byte(kept.String()), 0o600); werr != nil {
			t.Logf("the diagnostics %s cannot be written: %v", name, werr)
		}
	}
	for member, pod := range journals.podNames() {
		out, err := output(kubectl("-n", etcdNamespace, "logs", pod, "--tail=-1"))
		write("journal-"+member+".log", out, err)
	}
	out, err := output(kubectl("-n", etcdNamespace, "get", "events", "--sort-by=.lastTimestamp"))
	write("events.txt", out, err)
	out, err = output(kubectl("-n", etcdNamespace, "get",
		"cluster,etcd,etcdnodedeployment,etcdnodeset,etcdnode,controlplane,nodepool,virtualmachineinstances",
		"-o", "yaml"))
	write("objects.yaml", out, err)
	out, err = admin.run("kubectl get events -A --sort-by=.lastTimestamp")
	write("workload-events.txt", out, err)
	write("operator.log", operatorLogBetween(time.Now().Add(-3*time.Hour), time.Time{},
		func(string) bool { return true }), nil)
	t.Logf("the journals of etcd, the events, and the log of the operator are kept in %s", dir)
}

// oneNewReadyOneOldGone returns whether an observation shows a member that is not one of old ready, and one of old
// gone from both the EtcdNode objects and the member list: the moment at which ETCD-208 changes the version back.
func oneNewReadyOneOldGone(old []string) func(o observation) bool {
	return func(o observation) bool {
		newReady, oldGone := false, false
		for _, n := range o.active {
			if !slices.Contains(old, n) && !slices.Contains(o.notReady, n) {
				newReady = true
			}
		}
		for _, n := range old {
			if o.listErr == nil && !slices.Contains(o.nodes, n) && !slices.Contains(o.listed, n) {
				oldGone = true
			}
		}
		return newReady && oldGone
	}
}

// leadersOf returns a record with the leaders that all records saw, in order, for changeRecord.leaderAt.
func leadersOf(records ...changeRecord) changeRecord {
	var merged changeRecord
	for _, r := range records {
		merged.leaders = append(merged.leaders, r.leaders...)
	}
	slices.SortStableFunc(merged.leaders, func(a, b leaderSeen) int { return a.at.Compare(b.at) })
	return merged
}

// etcdUpgradeChange is one change of spec.etcd.version of the test: from when the Cluster object was changed until
// the change was over, and what followChange saw meanwhile.
type etcdUpgradeChange struct {
	what        string
	from, until time.Time
	record      changeRecord
}

// TestEtcdMinorUpgrade creates a Cluster object from the sample, with one replica of the control plane, no node, and
// three etcd members at the latest supported 3.6
// (or the minor version of E2E_ETCD_UPGRADE_FROM), writes a key to etcd and objects to the workload cluster, and runs
// the client of ETCD-210 against its API server. It changes spec.etcd.version to the latest supported 3.7, changes it
// back once one member of 3.7 is ready and one of 3.6 is gone (ETCD-208), and, once that is complete, changes it to
// 3.7 again and lets the update complete (ETCD-207). Throughout, it follows the members, the leader, the member list,
// and /version of every member. Then it checks the requests of the client, the data, and the conditions, scales the
// node pool to the two nodes of the sample, and runs the smoke subset of the conformance tests against the cluster. When the test fails, it keeps the journal of etcd of
// every member, the events, and the log of the operator (keepEtcdUpgradeDiagnostics).
func TestEtcdMinorUpgrade(t *testing.T) {
	from, to := etcdUpgradeVersions(t)
	fromCluster, _ := minorupgrade.ClusterVersionOf(from)
	toCluster, _ := minorupgrade.ClusterVersionOf(to)
	t.Logf("the test updates etcd from %s to %s", from, to)
	began := time.Now()

	sample := readClusterSampleAs(t, etcdUpgradeClusterName, etcdUpgradeReplicas)
	etcd, _ := fieldAt(sample.object, "spec", "etcd")
	etcd.(map[string]any)["version"] = from
	if len(sample.poolOrder) != 1 || sample.pools[etcdUpgradePoolName] != conformancePoolReplicas {
		t.Fatalf("the sample Cluster object has the node pools %v, want %d nodes in %s", sample.pools,
			conformancePoolReplicas, etcdUpgradePoolName)
	}
	// Three members of etcd, a fourth during a replacement, and two nodes do not fit in the memory of a machine of
	// 16 GB, as a hosted runner and the virtual machine of 'make e2e-local' have: each virtual machine requests 2317
	// MiB, and KubeVirt, CDI, and the rest of the management cluster about 3.6 GiB of the 15.6 GiB that it can
	// allocate. So the cluster is updated with one replica of the control plane and no node, and the node pool is
	// scaled to its nodes for the smoke subset once the update is complete.
	controlPlane, _ := fieldAt(sample.object, "spec", "controlPlane")
	controlPlane.(map[string]any)["replicas"] = 1
	pools, _ := fieldAt(sample.object, "spec", "nodePools")
	pools.([]any)[0].(map[string]any)["replicas"] = 0
	name := sample.name
	clientSecret := "api-client-" + name
	cluster, applied := startCluster(t, sample)
	waitForClusterWithoutNodes(t, name, cluster.Metadata.Generation)
	waitForEtcdMembers(t, name, etcdUpgradeReplicas, clusterMembersTimeout)
	t.Logf("the cluster became ready %v after the Cluster object was applied", time.Since(applied).Round(time.Second))
	logMemoryRequests(t)
	logResourceUsage(t)

	admin := startAdminClientOf(t, name)
	watcher := startClientPod(t, caSecretOf(name), clientSecret)
	journals := followEtcdJournals(t, name)
	t.Cleanup(func() {
		if t.Failed() {
			keepEtcdUpgradeDiagnostics(t, journals, admin)
		}
	})
	// The rules of CLUSTER-151 to CLUSTER-154 judge the change by status.etcdVersion, which the operator writes once
	// the cluster reports its version.
	waitForEtcdVersion(t, name, from, clusterMembersTimeout)
	waitForClusterEtcdVersion(t, name, from, cluster.Metadata.Generation)
	waitUntilSettledFor(t, name, etcdUpgradeReplicas, changeSettleTime)

	const key, value = "e2e-minor-upgrade", "written before the update"
	putKey(t, watcher, name, key, value)
	runWorkload(t, admin, fmt.Sprintf(`kubectl create namespace %[1]s
kubectl -n %[1]s create configmap kept --from-literal=key=%[2]s
kubectl -n %[1]s create secret generic kept --from-literal=key=%[2]s`, etcdUpgradeWorkloadNamespace, from))

	memberLists := startMemberListRecorder(t, watcher, name)
	probe := startWriteProbe(t, admin)
	first := etcdNodeNames(t, name)
	follow := func(replaced []string, stopEarly func(observation) bool) changeRecord {
		return followChange(t, name, watcher, change{replicas: etcdUpgradeReplicas, replaced: replaced,
			checkReplacement: true, within: etcdUpgradeChangeTimeout, stopEarly: stopEarly, askVersions: true})
	}

	// The update to the next minor version, which is changed back in the middle (ETCD-208).
	var changes []etcdUpgradeChange
	_, forwardAt := patchClusterEtcdVersion(t, name, to)
	forward := follow(first, oneNewReadyOneOldGone(first))
	created := etcdNodeNames(t, name)
	// interrupted holds the members of the next minor version that exist when the version is changed back, and
	// promoted those of them that are ready then. A member that is still being added may be removed before it is
	// promoted.
	var interrupted, promoted []string
	for _, n := range etcdNodes(t, name) {
		if !slices.Contains(first, n.Name) {
			interrupted = append(interrupted, n.Name)
			if n.Ready && !n.Deleting {
				promoted = append(promoted, n.Name)
			}
		}
	}
	backGeneration, backAt := patchClusterEtcdVersion(t, name, from)
	changes = append(changes, etcdUpgradeChange{what: "the update to " + to + " until it was changed back",
		from: forwardAt, until: backAt, record: forward})
	back := follow(interrupted, nil)
	backDone := waitForEtcdVersion(t, name, from, etcdUpgradeCompleteTimeout)
	changes = append(changes, etcdUpgradeChange{what: "the change back to " + from, from: backAt, until: backDone,
		record: back})
	backReasons := waitForClusterEtcdVersion(t, name, from, backGeneration)
	backVersions := askVersionsNow(t, watcher, name)
	second := etcdNodeNames(t, name)
	waitUntilSettledFor(t, name, etcdUpgradeReplicas, changeSettleTime)

	// The update to the next minor version, to its end (ETCD-207).
	updateGeneration, updateAt := patchClusterEtcdVersion(t, name, to)
	update := follow(second, nil)
	updateDone := waitForEtcdVersion(t, name, to, etcdUpgradeCompleteTimeout)
	changes = append(changes, etcdUpgradeChange{what: "the update to " + to, from: updateAt, until: updateDone,
		record: update})
	updateReasons := waitForClusterEtcdVersion(t, name, to, updateGeneration)
	members := waitUntilSettledFor(t, name, etcdUpgradeReplicas, changeSettleTime)
	finalVersions := askVersionsNow(t, watcher, name)
	final := etcdNodeNames(t, name)
	t.Logf("the update, its change back, and the update again took %v, from the first change to the end",
		updateDone.Sub(forwardAt).Round(time.Second))
	logResourceUsage(t)
	probe.stop(t)
	memberLists.stop(t)
	journals.stopFollowing()

	lists, failedLists, err := minorupgrade.ParseMemberLists(memberLists.read(t))
	if err != nil {
		t.Fatalf("the member lists cannot be read: %v", err)
	}
	t.Logf("the recorder read the member list %d times, and %d of its requests failed", len(lists), failedLists)

	t.Run("[ETCD-208] the version changed back while one member of the next minor version is "+
		"ready and one of the earlier one is gone ends with three members of the earlier version, every new one "+
		"added as a learner and promoted, the cluster version stays the earlier one, ETCD-061 holds, and the data "+
		"is kept", func(t *testing.T) {
		if len(promoted) == 0 {
			t.Errorf("no member of %s was ready when the version was changed back: the EtcdNode objects were %v", to,
				created)
		}
		for _, problem := range minorupgrade.CheckVersions(backVersions, second, from, fromCluster) {
			t.Error(problem)
		}
		for _, problem := range minorupgrade.CheckClusterVersionStays(
			append(slices.Clone(forward.versions), back.versions...), fromCluster) {
			t.Error(problem)
		}
		backCreated, _ := minorupgrade.NewMembers(second, first, interrupted)
		for _, problem := range minorupgrade.CheckLearners(lists, append(slices.Clone(promoted), backCreated...)) {
			t.Error(problem)
		}
		for _, r := range []changeRecord{forward, back} {
			reportProblems(t, "ETCD-061", r)
			for _, dip := range r.readinessDips {
				t.Error(dip)
			}
		}
		t.Logf("the members were %v, then %v, and %v after the change back; the reasons of EtcdVersionUpToDate "+
			"until it was True were %v", first, created, second, backReasons)
		if got, ok := getKey(t, watcher, name, key); !ok || got != value {
			t.Errorf("the key %s has the value %q (exists: %v) after the change back, want %q", key, got, ok, value)
		}
	})

	t.Run("[ETCD-207] the update to the next minor version replaces every member with a new "+
		"one, added as a learner and promoted, ETCD-061 holds, every member answers /version with the new version "+
		"and its cluster version, status.version is the new version, and the data is kept", func(t *testing.T) {
		updated, kept := minorupgrade.NewMembers(final, first, created, second)
		if len(kept) > 0 || len(updated) != etcdUpgradeReplicas {
			t.Errorf("the members after the update are %v, of which %v were there before it, want %d new members",
				final, kept, etcdUpgradeReplicas)
		}
		verifyReplaced(t, name, second, update, members)
		for _, problem := range minorupgrade.CheckLearners(lists, updated) {
			t.Error(problem)
		}
		reportProblems(t, "ETCD-061", update)
		for _, dip := range update.readinessDips {
			t.Error(dip)
		}
		for _, problem := range minorupgrade.CheckVersions(finalVersions, final, to, toCluster) {
			t.Error(problem)
		}
		if e := readEtcdUpgradeObject(t, "etcd", name); e.Status.Version != to || e.Spec.Version != to {
			t.Errorf("the Etcd object has spec.version %s and status.version %s, want %s", e.Spec.Version,
				e.Status.Version, to)
		}
		if got, ok := getKey(t, watcher, name, key); !ok || got != value {
			t.Errorf("the key %s has the value %q (exists: %v) after the update, want %q", key, got, ok, value)
		}
		out := runWorkload(t, admin, fmt.Sprintf(`echo "CONFIGMAP $(kubectl -n %[1]s get configmap kept -o jsonpath='{.data.key}')"
echo "SECRET $(kubectl -n %[1]s get secret kept -o jsonpath='{.data.key}' | base64 -d)"`,
			etcdUpgradeWorkloadNamespace))
		for _, want := range []string{"CONFIGMAP " + from, "SECRET " + from} {
			if !strings.Contains(out, want) {
				t.Errorf("the objects that were written to the workload cluster before the update are not as they "+
					"were, want %q:\n%s", want, out)
			}
		}
	})

	t.Run("[ETCD-210] [ETCD-239] [ETCD-240] [ETCD-243] during each change of the version, a client that lists "+
		"ConfigMaps and patches a ConfigMap once a second gets an answer to every request but at most one request "+
		"to patch, in the moment in which the leadership moves once, and every write that succeeded is kept",
		func(t *testing.T) {
			results := probe.results(t)
			leaders := leadersOf(forward, back, update)
			for _, c := range changes {
				t.Logf("%s, from %s to %s:", c.what, timeOf(c.from), timeOf(c.until))
				check := checkWriteProbe(t, probe, results, c.from, c.until, leaders)
				for requirement, problems := range check.problems {
					for _, problem := range problems {
						t.Errorf("%s, in %s: %s", requirement, c.what, problem)
					}
				}
				checkOneMove(t, c.record)
			}
			checkWritesKept(t, probe, results)
		})

	t.Run("[CLUSTER-157] EtcdVersionUpToDate of the Cluster object is True for the generation of the change once "+
		"the update is complete, status.etcdVersion is the new version, and a change back is then rejected",
		func(t *testing.T) {
			t.Logf("the reasons of EtcdVersionUpToDate until it was True were %v", updateReasons)
			c := readEtcdUpgradeObject(t, "cluster", name)
			condition := conditionOf(c.Status.Conditions, "EtcdVersionUpToDate")
			if condition.Status != "True" || condition.ObservedGeneration != updateGeneration ||
				c.Status.EtcdVersion != to {
				t.Errorf("the Cluster object has status.etcdVersion %q and %s, want %s and True for the generation %d",
					c.Status.EtcdVersion, condition, to, updateGeneration)
			}
			out, err := output(kubectl("-n", etcdNamespace, "patch", "cluster", name, "--type=merge", "-p",
				fmt.Sprintf(`{"spec": {"etcd": {"version": %q}}}`, from)))
			want := "lowers the minor version: the etcd cluster is at " + to
			if err == nil || !strings.Contains(out, "spec.etcd.version") || !strings.Contains(out, want) {
				t.Errorf("changing spec.etcd.version back to %s after the update ended with %v, want a rejection "+
					"of spec.etcd.version with %q:\n%s", from, err, want, out)
			}
		})

	t.Run("the smoke subset of the conformance tests passes after the update", func(t *testing.T) {
		out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "cluster", name, "--type=json", "-p",
			fmt.Sprintf(`[{"op": "replace", "path": "/spec/nodePools/0/replicas", "value": %d}]`,
				conformancePoolReplicas), "-o", "jsonpath={.metadata.generation}"))
		var generation int64
		if _, err := fmt.Sscan(strings.TrimSpace(out), &generation); err != nil {
			t.Fatalf("the generation of the Cluster object %s cannot be read after the change: %q", name, out)
		}
		scaled := time.Now()
		waitForClusterReady(t, sample, generation, clusterReadyTimeout)
		t.Logf("the cluster was ready with %d nodes %v after the node pool was scaled", conformancePoolReplicas,
			time.Since(scaled).Round(time.Second))
		logMemoryRequests(t)
		target := conformanceTarget{cluster: name, pool: etcdUpgradePoolName, nodes: conformancePoolReplicas}
		if err := runConformance(t, target, admin); err != nil {
			t.Errorf("the conformance tests failed (%v): %s/summary.md names the failed tests", err, conformanceDir())
		}
	})
	t.Logf("the test took %v", time.Since(began).Round(time.Second))
}
