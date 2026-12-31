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

// The test of this file runs the Kubernetes conformance tests against a cluster that the operator built from one
// Cluster object (issues #530 and #655): the sample Cluster object with one etcd member instead of three, so a control
// plane of two replicas and a node pool of two nodes of the node image with Cilium, which the operator installs, as
// decision D13 of issue #495 sizes it. hack/conformance/run.sh
// runs the tests with hydrophone (ADR 0012); E2E_CONFORMANCE selects the smoke subset or the full suite. It needs the
// operator, which TestInstall installs.
package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// conformanceClusterName is the Cluster object of the conformance tests, and so its ControlPlane object. It
	// differs from the objects of the other tests, so that 'make e2e-local', which runs every group on one cluster,
	// never mixes them.
	conformanceClusterName = "conformance"
	// conformancePoolName is the NodePool object of the nodes that the conformance tests run on: that of the entry
	// workers of the sample.
	conformancePoolName = conformanceClusterName + "-workers"
	// conformancePoolReplicas is the number of nodes, as the sample has them: the suite needs at least two untainted
	// nodes.
	conformancePoolReplicas = 2
	// conformanceEtcdReplicas is the number of members of the etcd cluster of the control plane.
	conformanceEtcdReplicas = 1
	// conformanceDefaultDir is where hack/conformance/run.sh writes the results when E2E_CONFORMANCE_DIR is empty,
	// relative to the root of the repository.
	conformanceDefaultDir = "conformance-results"
	// conformanceJournalLines is how many lines of the journals of kubelet and containerd of each node the
	// diagnostics keep.
	conformanceJournalLines = 300
)

// conformanceDir returns the directory of the results, as hack/conformance/run.sh resolves it from the root of the
// repository.
func conformanceDir() string {
	dir := os.Getenv("E2E_CONFORMANCE_DIR")
	if dir == "" {
		dir = conformanceDefaultDir
	}
	dir = strings.TrimSuffix(dir, "/")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(repositoryRoot, dir)
	}
	// Absolute, since the tests run in test/e2e and the commands that they start in the root of the repository.
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return dir
}

// TestConformance creates one Cluster object, the sample with the name conformanceClusterName and one etcd member,
// and nothing else of the operator's kinds. The Cluster object has the network plugin Cilium, and the test installs no
// plugin. Once the Cluster object is ready, and so are the nodes and the add-ons, it runs hack/conformance/run.sh
// against its control plane, and fails when the script fails. The Cluster object is deleted when the test ends. On a
// failure, it writes diagnostics of the workload cluster and of the nodes into the directory of the results, where the
// checks for secrets of hack/conformance run on them too.
func TestConformance(t *testing.T) {
	sample := readClusterSampleAs(t, conformanceClusterName, conformanceEtcdReplicas)
	target := conformanceTarget{cluster: conformanceClusterName, pool: conformancePoolName,
		nodes: conformancePoolReplicas}
	if len(sample.poolOrder) != 1 || sample.pools[target.pool] != target.nodes {
		t.Fatalf("the sample Cluster object has the node pools %v, want %d nodes in %s", sample.pools,
			target.nodes, target.pool)
	}
	cluster, applied := startCluster(t, sample)
	waitForClusterReady(t, sample, cluster.Metadata.Generation, clusterReadyTimeout)
	t.Logf("the cluster became ready %v after the Cluster object was applied", time.Since(applied).Round(time.Second))
	logMemoryRequests(t)
	admin := startAdminClientOf(t, target.cluster)
	if err := runConformance(t, target, admin); err != nil {
		t.Errorf("the conformance tests failed (%v): %s/summary.md names the failed tests", err, conformanceDir())
	}
}

// conformanceTarget is the cluster that runConformance runs the conformance tests against: the Cluster object, its
// node pool, and the number of its nodes.
type conformanceTarget struct {
	cluster, pool string
	nodes         int
}

// runConformance waits until the nodes of the node pool of a ready cluster have joined and the cluster is ready for
// the conformance tests, runs hack/conformance/run.sh against its control plane, and returns how the script ended.
// After a failure of the script or of the test, it writes the diagnostics of collectConformanceDiagnostics.
func runConformance(t *testing.T, target conformanceTarget, admin clientPod) error {
	t.Helper()
	waitForJoinedNodes(t, admin, target.pool, target.nodes, nodeJoinTimeout)
	waitForConformanceCluster(t, admin, target)

	// The script prints only the progress and the result: the whole output goes to the results.
	run := command("hack/conformance/run.sh", etcdNamespace, target.cluster)
	run.Stdout = os.Stdout
	run.Stderr = os.Stderr
	recorder := startConformanceRecorder(t, target)
	started := time.Now()
	err := run.Run()
	t.Logf("hack/conformance/run.sh took %v", time.Since(started).Round(time.Second))
	recorded := recorder.stop(t)
	logResourceUsage(t)
	if err != nil || t.Failed() {
		collectConformanceDiagnostics(t, target, started, recorded)
	}
	return err
}

// waitForConformanceCluster waits until the node pool is ready, and so are, in the workload cluster, every Pod of
// kube-system, a Pod of konnectivity-agent, of kube-proxy, and of cilium on each node, and both replicas of coredns.
func waitForConformanceCluster(t *testing.T, admin clientPod, target conformanceTarget) {
	t.Helper()
	wait.Poll{What: "the cluster to become ready for the conformance tests", Within: nodeReadyTimeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		var problems []string
		pool, _ := readNodePool(t, target.pool)
		if ready := conditionOf(pool.Status.Conditions, "Ready"); pool.Status.ReadyReplicas != target.nodes ||
			ready.Status != "True" {
			problems = append(problems, "the NodePool object has "+pool.String())
		}
		nodes := workloadNodes(t, admin)
		for name, node := range nodes {
			if !node.ready() {
				problems = append(problems, "the node "+name+" is not ready")
			}
		}
		pods := workloadPods(t, admin, "kube-system")
		if len(pods) == 0 {
			problems = append(problems, "the namespace kube-system has no Pod")
		}
		for _, p := range pods {
			if !p.ready() {
				problems = append(problems, fmt.Sprintf("the Pod kube-system/%s is not ready", p.Metadata.Name))
			}
		}
		for name := range nodes {
			for _, daemonSet := range []string{"konnectivity-agent", "kube-proxy", "cilium"} {
				found := false
				for _, p := range pods {
					found = found || (p.Spec.NodeName == name && p.ownedBy("DaemonSet", daemonSet))
				}
				if !found {
					problems = append(problems, fmt.Sprintf("no Pod of %s runs on %s", daemonSet, name))
				}
			}
		}
		coreDNS := strings.TrimSpace(runWorkload(t, admin,
			"kubectl -n kube-system get deployment coredns -o jsonpath='{.status.readyReplicas}'"))
		if coreDNS != "2" {
			problems = append(problems, fmt.Sprintf("coredns has %q ready replicas", coreDNS))
		}
		if len(nodes) == target.nodes && len(problems) == 0 {
			t.Logf("the nodes, the add-ons, and the NodePool object are ready: %s", pool)
			logResourceUsage(t)
			return true, ""
		}
		return false, "\n" + strings.Join(problems, "\n")
	})
}

// collectConformanceDiagnostics writes, into the directory diagnostics of the results, the nodes, the Pods, the
// APIServices, and the events of the workload cluster, the logs of the Pods of kube-system (the
// whole logs of the konnectivity agents, the end of the others), the end of the journals of kubelet and containerd of
// each node, the lines of the logs of the API server since the run started that apiServerLogLine matches, and under
// recorded/ the files of the conformanceRecorder of the run. They go to files and not to the log of the test,
// because the log of a job on a self-hosted runner is public, and the checks for secrets of hack/conformance run on
// the files before anything uploads them. It starts a client of its own, since a full run outlives the client of the
// test.
func collectConformanceDiagnostics(t *testing.T, target conformanceTarget, started time.Time, recorded string) {
	t.Helper()
	dir := filepath.Join(conformanceDir(), "diagnostics")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Logf("the diagnostics cannot be written: %v", err)
		return
	}
	write := func(name, content string, err error) {
		if err != nil {
			content += fmt.Sprintf("\n(failed: %v)\n", err)
		}
		if werr := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); werr != nil {
			t.Logf("the diagnostics %s cannot be written: %v", name, werr)
		}
	}

	admin := startAdminClientOf(t, target.cluster)
	out, err := admin.run("kubectl get nodes -o wide; kubectl get pods -A -o wide")
	write("workload.txt", out, err)
	out, err = admin.run("kubectl get events -A --sort-by=.lastTimestamp")
	write("events.txt", out, err)
	// The APIServices without their spec, which holds a CA bundle: the conditions tell why one is unavailable.
	out, err = admin.run("kubectl get apiservices -o go-template='" + eachObject(recordedAPIServices) + "'")
	write("apiservices.txt", out, err)
	// The whole logs of the konnectivity agents, which carry every dial of the API server into the cluster.
	out, err = admin.run(`for pod in $(kubectl -n kube-system get pods -o name); do
  echo "=== kube-system ${pod}"
  case "${pod}" in pod/konnectivity-agent-*) tail=-1 ;; *) tail=500 ;; esac
  kubectl -n kube-system logs "${pod}" --all-containers --timestamps --tail="${tail}" 2>&1
done`)
	write("pod-logs.txt", out, err)

	write("journals.txt", nodeJournals(t, target.pool), nil)
	out, err = apiServerLogs(target.cluster, started)
	write("apiserver.txt", out, err)
	writeRecorded(t, recorded, dir)

	// The checks of run.sh ran before these files existed, so they run again.
	args := []string{"run", "./hack/conformance", "withhold", "-dir", conformanceDir(), "-to",
		conformanceDir() + ".withheld"}
	if denylist := os.Getenv("E2E_CONFORMANCE_DENYLIST"); denylist != "" {
		args = append(args, "-denylist", denylist)
	}
	if out, err := output(command("go", args...)); err != nil {
		t.Errorf("the diagnostics matched the checks for secrets: %v\n%s", err, out)
	}
	t.Logf("the diagnostics of the workload cluster and the nodes are in %s", dir)
}

// nodeJournals returns the end of the journals of kubelet and containerd of each node of the node pool, which it
// reads over SSH as the login user from a client Pod in etcdNamespace. Unlike runOverSSHWith, it never writes what
// the nodes print to the log of the test, and it reports a failure in what it returns instead of failing the test.
func nodeJournals(t *testing.T, pool string) string {
	t.Helper()
	machines := poolMachines(t, pool)
	if len(machines) == 0 {
		return "no virtual machine of the node pool exists\n"
	}
	setup, secrets := nodeSSHSetup(pool, machines)

	name := fmt.Sprintf("conformance-journals-%d", time.Now().UnixNano())
	var volumes, mounts []string
	for _, secret := range secrets {
		volumes = append(volumes, fmt.Sprintf(`{"name": %q, "secret": {"secretName": %q}}`, secret, secret))
		mounts = append(mounts, fmt.Sprintf(`{"name": %q, "mountPath": "/secrets/%s", "readOnly": true}`,
			secret, secret))
	}
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0, "automountServiceAccountToken": false,
			"containers": [{"name": "client", "image": %q, "command": ["sleep", "3600"], "volumeMounts": [%s]}],
			"volumes": [%s]}}`,
		name, etcdNamespace, sshClientImage, strings.Join(mounts, ","), strings.Join(volumes, ","))
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	if out, err := output(apply); err != nil {
		return fmt.Sprintf("the client Pod could not be created: %v\n%s", err, out)
	}
	defer func() { _, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false")) }()
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		return fmt.Sprintf("the client Pod did not start: %v\n%s", err, out)
	}

	script := fmt.Sprintf("for unit in kubelet containerd; do echo \"=== ${unit}\"; "+
		"sudo -n journalctl --no-pager -o short-iso -u \"${unit}\" -n %d; done", conformanceJournalLines)
	var b strings.Builder
	for _, m := range machines {
		client := setup + sshCommand(m, script) + " 2>&1"
		out, err := output(kubectl("-n", etcdNamespace, "exec", name, "--", "sh", "-c", client))
		fmt.Fprintf(&b, "##### %s (%v)\n%s\n", m.Name, err, out)
	}
	return b.String()
}

// nodeSSHSetup returns a shell script that, in a Pod that mounts the returned Secrets under /secrets/<name>, writes
// the private key of the node pool to /tmp/id and the host keys of the machines to /tmp/known_hosts, for sshCommand.
func nodeSSHSetup(pool string, machines []machine) (string, []string) {
	keyPair := pool + "-ssh-keypair"
	secrets := []string{keyPair}
	var setup strings.Builder
	fmt.Fprintf(&setup, "install -m 0600 /secrets/%s/ssh-privatekey /tmp/id\n: >/tmp/known_hosts\n", keyPair)
	for _, m := range machines {
		hostKeyPair := m.Name + "-ssh-host-keypair"
		secrets = append(secrets, hostKeyPair)
		fmt.Fprintf(&setup, "printf '%%s %%s\\n' %s \"$(cat /secrets/%s/ssh-publickey)\" >>/tmp/known_hosts\n",
			m.Address, hostKeyPair)
	}
	return setup.String(), secrets
}

// sshCommand returns the command that runs a script, which holds no single quote, on a machine as the login user,
// after the script of nodeSSHSetup.
func sshCommand(m machine, script string) string {
	return fmt.Sprintf("ssh -i /tmp/id -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes "+
		"-o UserKnownHostsFile=/tmp/known_hosts -o ConnectTimeout=30 %s@%s '%s'", loginUser, m.Address, script)
}
