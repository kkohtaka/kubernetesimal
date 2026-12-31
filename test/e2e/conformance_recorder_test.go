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

// The recorder of this file keeps what the conformance tests change and delete while they run (issue #699): the
// diagnostics that collectConformanceDiagnostics writes after a failure come too late for the objects of a test,
// which the test deletes when it ends.

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// recorderSampleSeconds is how often the recorder reads the CPU pressure and usage of each node.
	recorderSampleSeconds = 10
	// recorderWorkloadContainer is the container of the recorder that watches the workload cluster.
	recorderWorkloadContainer = "workload"
	// recorderNodesContainer is the container of the recorder that samples the nodes over SSH.
	recorderNodesContainer = "nodes"
	// recorderDir is the directory of the files of the recorder in its Pod.
	recorderDir = "/record"
)

// The templates of the watches of the recorder, for 'kubectl get --watch -o go-template': one line an object each time
// it changes, after a line for every object that exists when the watch starts. The recorder prefixes each line with
// the time it read it. They print the fields that tell why an aggregated API was unavailable, not whole objects: the
// spec of an APIService holds a CA bundle, and the fields of a Secret or a token are never part of them. They are Go
// templates and not JSONPath, because 'kubectl get --watch' stops at the first object that a JSONPath range does not
// fit, such as an APIService without conditions.
const (
	recordedAPIServices = `{{.metadata.name}}{{with .spec.service}} service={{.namespace}}/{{.name}}{{end}}` +
		`{{with .metadata.deletionTimestamp}} deleting={{.}}{{end}}` +
		`{{with .status}}{{range .conditions}} {{.type}}={{.status}} reason={{.reason}} since={{.lastTransitionTime}}` +
		` message={{.message}}{{end}}{{end}}{{"\n"}}`
	recordedEndpointSlices = `{{.metadata.namespace}}/{{.metadata.name}}` +
		`{{with .metadata.labels}} service={{index . "kubernetes.io/service-name"}}{{end}}` +
		`{{with .metadata.annotations}} changed={{index . "endpoints.kubernetes.io/last-change-trigger-time"}}{{end}}` +
		`{{with .metadata.deletionTimestamp}} deleting={{.}}{{end}}` +
		`{{range .endpoints}} [{{range .addresses}}{{.}} {{end}}{{with .nodeName}}node={{.}} {{end}}` +
		`{{with .targetRef}}{{.kind}}={{.name}} {{end}}{{with .conditions}}ready={{.ready}} serving={{.serving}}` +
		` terminating={{.terminating}}{{end}}]{{end}}{{"\n"}}`
	recordedEvents = `{{.metadata.namespace}} first={{.firstTimestamp}} last={{.lastTimestamp}} time={{.eventTime}}` +
		` count={{.count}} {{.type}} {{.reason}} {{.involvedObject.kind}}/{{.involvedObject.name}}: {{.message}}{{"\n"}}`
)

// eachObject returns a template that applies a template of the recorder to an object, or to each object of a list:
// 'kubectl get --watch' prints the events that exist when the watch starts as one list.
func eachObject(template string) string {
	return "{{if .items}}{{range .items}}" + template + "{{end}}{{else}}" + template + "{{end}}"
}

// recorderStamp defines the shell function stamp of the recorder, which prefixes each line of its input with the time
// in UTC, to the second, without starting a process for each line: the images of the recorder have the awk and the
// date of busybox, which print no fractions of a second.
const recorderStamp = `stamp() { TZ=UTC awk '{ print strftime("%Y-%m-%dT%H:%M:%SZ", systime()) " " $0; fflush() }'; }
`

// nodeSampler is the loop that the recorder runs on each node over SSH. Every recorderSampleSeconds, it prints the CPU
// pressure, the load average, and the line of all CPUs of /proc/stat, which holds the time stolen by the hypervisor,
// and, on a line "cost", the CPU time of its own shell and its children and of the SSH server that runs it (fields 14
// to 17 of /proc/PID/stat, in clock ticks), so that the files tell what sampling cost. A sample starts no process on
// the node, whose one CPU the tests need: it uses only builtins of the shell, which opens /proc/self/stat itself, and
// in bash, the login shell of the node image, it waits with a read that times out on a pipe that nobody writes to.
// Another shell, whose read has no timeout, waits with sleep. It holds no single quote, for sshCommand, and no "$$",
// which Kubernetes turns into "$" in the command of a container.
var nodeSampler = fmt.Sprintf(`[ -n "${BASH_VERSION:-}" ] && eval "exec 3<> <(:)"; `+
	`while :; do echo ==; while read -r l; do echo "$l"; done </proc/pressure/cpu; `+
	`read -r l </proc/loadavg; echo "$l"; read -r l </proc/stat; echo "$l"; `+
	`read -r s </proc/self/stat; set -- $s; shift 13; c="$1 $2 $3 $4"; `+
	`read -r s </proc/$PPID/stat; set -- $s; shift 13; echo "cost $c $1 $2 $3 $4"; `+
	`read -r -t %[1]d -u 3 _ 2>/dev/null; [ $? -gt 128 ] || sleep %[1]d; done`, recorderSampleSeconds)

// apiServerLogLine matches the lines of the log of the API server that tell why an aggregated API was unavailable or
// why a request to it failed (issue #699): those of the availability controllers of the aggregator and of its proxy.
var apiServerLogLine = regexp.MustCompile(`available_controller\.go|handler_proxy\.go`)

// conformanceRecorder is a Pod of the management cluster that records, while the conformance tests run, the
// conditions of the APIServices, the EndpointSlices, and the events of the workload cluster with kubectl, and the CPU
// pressure and usage of each node over SSH. It runs in the management cluster so that recording adds no Pod and no
// load to the nodes but one shell loop each, which reads files of /proc every recorderSampleSeconds and reports how
// much CPU it used. The watches are served from the watch cache of the API server, which runs in the management
// cluster too.
type conformanceRecorder struct {
	pod     string
	started time.Time
	// startCPU is the CPU time that the containers had used when the Pod became ready, after it downloaded kubectl.
	startCPU float64
}

// startConformanceRecorder starts the recorder and waits until it runs. A recorder that does not start is logged and
// fails nothing, since it only keeps evidence for a failure.
func startConformanceRecorder(t *testing.T, target conformanceTarget) *conformanceRecorder {
	t.Helper()
	name := fmt.Sprintf("conformance-recorder-%d", time.Now().UnixNano())
	recorder := &conformanceRecorder{pod: name, started: time.Now()}

	machines := poolMachines(t, target.pool)
	setup, secrets := nodeSSHSetup(target.pool, machines)
	var nodes strings.Builder
	nodes.WriteString("set -u\n" + setup + recorderStamp)
	for _, m := range machines {
		file := fmt.Sprintf("%s/node-%s.txt", recorderDir, m.Name)
		fmt.Fprintf(&nodes, "while :; do %s 2>&1 | stamp >>%s; echo '(the SSH session ended, and starts again)' "+
			"| stamp >>%s; sleep %d; done &\n", sshCommand(m, nodeSampler), file, file, recorderSampleSeconds)
	}
	nodes.WriteString("wait\n")

	workload := `set -u
cd ` + recorderDir + `
` + recorderStamp + `
case "$(uname -m)" in aarch64|arm64) arch=arm64 ;; *) arch=amd64 ;; esac
mkdir -p /tmp/bin
if ! curl -fsSL --retry 5 -o /tmp/bin/kubectl "https://dl.k8s.io/release/` + controlPlaneVersion +
		`/bin/linux/${arch}/kubectl"; then
  echo "kubectl could not be downloaded, so nothing of the workload cluster is recorded" >errors.txt
  touch /tmp/ready
  exec sleep 86400
fi
chmod +x /tmp/bin/kubectl
# A watch ends when the API server closes it; it starts again, and lists every object again.
record() {
  file=$1
  shift
  while :; do
    kubectl get "$@" --watch 2>&1 | stamp >>"${file}"
    echo "(the watch ended, and starts again)" | stamp >>"${file}"
    sleep 5
  done
}
record apiservices.txt apiservices -o "go-template=$(cat /config/apiservices)" &
record endpointslices.txt endpointslices -A -o "go-template=$(cat /config/endpointslices)" &
record events.txt events -A -o "go-template=$(cat /config/events)" &
touch /tmp/ready
wait
`
	encode := func(s string) string {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var sshVolumes, sshMounts []string
	for _, secret := range secrets {
		sshVolumes = append(sshVolumes, fmt.Sprintf(`{"name": %q, "secret": {"secretName": %q}}`, secret, secret))
		sshMounts = append(sshMounts, fmt.Sprintf(`{"name": %q, "mountPath": "/secrets/%s", "readOnly": true}`,
			secret, secret))
	}
	recordMount := fmt.Sprintf(`{"name": "record", "mountPath": %q}`, recorderDir)
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"automountServiceAccountToken": false, "enableServiceLinks": false,
			"containers": [
				{"name": %q, "image": %q, "command": ["sh", "-c", %s],
					"env": [{"name": "KUBECONFIG", "value": "/kubeconfig/value"}, {"name": "HOME", "value": "/tmp"},
						{"name": "PATH", "value": "/tmp/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}],
					"readinessProbe": {"exec": {"command": ["test", "-e", "/tmp/ready"]}, "periodSeconds": 2},
					"volumeMounts": [{"name": "kubeconfig", "mountPath": "/kubeconfig", "readOnly": true},
						{"name": "config", "mountPath": "/config", "readOnly": true}, %s]},
				{"name": %q, "image": %q, "command": ["sh", "-c", %s], "volumeMounts": [%s, %s]}],
			"volumes": [{"name": "kubeconfig", "secret": {"secretName": %q}},
				{"name": "config", "configMap": {"name": %q}}, {"name": "record", "emptyDir": {}}, %s]}}`,
		name, etcdNamespace,
		recorderWorkloadContainer, etcdClientImage, encode(workload), recordMount,
		recorderNodesContainer, sshClientImage, encode(nodes.String()), recordMount, strings.Join(sshMounts, ","),
		target.cluster+"-kubeconfig", name, strings.Join(sshVolumes, ","))

	// The templates of the watches go in a ConfigMap, so that no shell quotes them.
	configMap := map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]string{"name": name, "namespace": etcdNamespace},
		"data": map[string]string{
			"apiservices": eachObject(recordedAPIServices), "endpointslices": eachObject(recordedEndpointSlices),
			"events": eachObject(recordedEvents),
		},
	}
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false", "--ignore-not-found"))
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "configmap", name, "--ignore-not-found"))
	})
	rawConfigMap, err := json.Marshal(configMap)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range []string{string(rawConfigMap), pod} {
		apply := kubectl("apply", "-f", "-")
		apply.Stdin = strings.NewReader(object)
		if out, err := output(apply); err != nil {
			t.Logf("the recorder of the conformance tests could not be created, so nothing is recorded: %v\n%s",
				err, out)
			return nil
		}
	}
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		t.Logf("the recorder of the conformance tests did not start, so nothing is recorded: %v\n%s", err, out)
		return nil
	}
	recorder.started = time.Now()
	recorder.startCPU, _ = recorder.cpuSeconds()
	t.Logf("the recorder %s records the APIServices, the EndpointSlices, the events, and the CPU of the nodes", name)
	return recorder
}

// stop copies the files of the recorder into a new directory, logs what recording cost, and deletes the recorder. It
// returns the directory, or "" when nothing could be copied. A nil recorder, which did not start, returns "".
func (r *conformanceRecorder) stop(t *testing.T) string {
	t.Helper()
	if r == nil {
		return ""
	}
	elapsed := time.Since(r.started)
	r.logCost(t, elapsed)
	// kubectl cp creates the directory, with the files of the recorder in it.
	dir := filepath.Join(t.TempDir(), "recorded")
	if out, err := output(kubectl("cp", "-c", recorderWorkloadContainer, etcdNamespace+"/"+r.pod+":"+recorderDir,
		dir)); err != nil {
		t.Logf("the files of the recorder could not be copied: %v\n%s", err, out)
		return ""
	}
	_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", r.pod, "--wait=false", "--ignore-not-found"))
	return dir
}

// cpuSeconds returns the CPU time that the containers of the recorder have used, from usage_usec of the cpu.stat of
// their cgroups.
func (r *conformanceRecorder) cpuSeconds() (float64, error) {
	var total float64
	for _, container := range []string{recorderWorkloadContainer, recorderNodesContainer} {
		out, err := output(kubectl("-n", etcdNamespace, "exec", r.pod, "-c", container, "--", "cat",
			"/sys/fs/cgroup/cpu.stat"))
		if err != nil {
			return 0, fmt.Errorf("%w: %s", err, out)
		}
		usage, ok := cgroupCPUUsage(out)
		if !ok {
			return 0, fmt.Errorf("the cpu.stat of the container %s has no usage_usec: %q", container, out)
		}
		total += usage
	}
	return total, nil
}

// cgroupCPUUsage reads usage_usec of a cpu.stat file of cgroup v2, in seconds.
func cgroupCPUUsage(stat string) (float64, bool) {
	for _, line := range strings.Split(stat, "\n") {
		if value, ok := strings.CutPrefix(line, "usage_usec "); ok {
			usec, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			return float64(usec) / 1e6, err == nil
		}
	}
	return 0, false
}

// logCost logs the CPU time that the recorder Pod used in the management cluster since it became ready, and the CPU
// time that its loop and SSH server used on each node, as the last sample of the loop reports it, with the highest
// CPU pressure of each node. They are numbers only, so they go to the log of the test, also when the tests pass.
func (r *conformanceRecorder) logCost(t *testing.T, elapsed time.Duration) {
	t.Helper()
	if used, err := r.cpuSeconds(); err != nil {
		t.Logf("the CPU time of the recorder cannot be read: %v", err)
	} else {
		used -= r.startCPU
		t.Logf("in %v, the recorder Pod used %.1f s of CPU in the management cluster (%.2f%% of one CPU)",
			elapsed.Round(time.Second), used, 100*used/elapsed.Seconds())
	}
	files, err := output(kubectl("-n", etcdNamespace, "exec", r.pod, "-c", recorderWorkloadContainer, "--", "sh",
		"-c", "cd "+recorderDir+" && for f in node-*.txt; do echo \"== ${f}\"; grep -E '^[^ ]+ (cost|some) ' \"${f}\"; done"))
	if err != nil {
		t.Logf("the samples of the nodes cannot be read: %v", err)
		return
	}
	for _, n := range parseNodeSamples(files) {
		t.Logf("on %s, %d samples; the loop of the recorder and its SSH server used %.2f s of CPU "+
			"(%.3f%% of the one CPU); the highest avg10 of the CPU pressure (some) was %.2f%%",
			n.file, n.samples, n.cpuSeconds, 100*n.cpuSeconds/elapsed.Seconds(), n.maxPressure)
	}
}

// nodeSamples is what the samples of one node say: how many there are, the CPU time that the loop and its SSH
// server used up to the last one, and the highest avg10 of the CPU pressure.
type nodeSamples struct {
	file        string
	samples     int
	cpuSeconds  float64
	maxPressure float64
}

// clockTicks is the unit of the CPU times of /proc/PID/stat on Linux.
const clockTicks = 100

// parseNodeSamples reads the lines "== FILE", and "TIME cost U S CU CS U S CU CS" and "TIME some avg10=..." of the
// file, that logCost selects from the files of the nodes.
func parseNodeSamples(out string) []nodeSamples {
	var result []nodeSamples
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()
		if file, ok := strings.CutPrefix(line, "== "); ok {
			result = append(result, nodeSamples{file: file})
			continue
		}
		if len(result) == 0 {
			continue
		}
		n := &result[len(result)-1]
		fields := strings.Fields(line)
		if len(fields) > 0 {
			fields = fields[1:]
		}
		switch {
		case len(fields) == 9 && fields[0] == "cost":
			ticks := 0
			for _, f := range fields[1:] {
				v, err := strconv.Atoi(f)
				if err != nil {
					ticks = -1
					break
				}
				ticks += v
			}
			if ticks >= 0 {
				n.samples++
				n.cpuSeconds = float64(ticks) / clockTicks
			}
		case len(fields) >= 2 && fields[0] == "some":
			if v, err := strconv.ParseFloat(strings.TrimPrefix(fields[1], "avg10="), 64); err == nil &&
				v > n.maxPressure {
				n.maxPressure = v
			}
		}
	}
	return result
}

// writeRecorded copies the files of the recorder into the directory of the diagnostics, under recorded/.
func writeRecorded(t *testing.T, recorded, dir string) {
	t.Helper()
	if recorded == "" {
		return
	}
	if err := os.CopyFS(filepath.Join(dir, "recorded"), os.DirFS(recorded)); err != nil {
		t.Logf("the recorded files cannot be written: %v", err)
	}
}

// apiServerLogs returns the lines of the logs of the replicas of the API server of the control plane since a time
// that apiServerLogLine matches, each under a line that names its Pod.
func apiServerLogs(cluster string, since time.Time) (string, error) {
	pods, err := output(kubectl("-n", etcdNamespace, "get", "pods", "-o", "name", "-l",
		"app.kubernetes.io/instance="+cluster+",app.kubernetes.io/component=apiserver"))
	if err != nil {
		return pods, err
	}
	var b strings.Builder
	for _, pod := range strings.Fields(pods) {
		fmt.Fprintf(&b, "=== %s\n", pod)
		cmd := kubectl("-n", etcdNamespace, "logs", pod, "-c", "kube-apiserver", "--timestamps",
			"--since-time="+since.UTC().Format(time.RFC3339))
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return b.String(), err
		}
		if err := cmd.Start(); err != nil {
			return b.String(), err
		}
		total, kept := 0, 0
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			total++
			if apiServerLogLine.MatchString(scanner.Text()) {
				kept++
				b.WriteString(scanner.Text() + "\n")
			}
		}
		err = cmd.Wait()
		fmt.Fprintf(&b, "(kept %d of %d lines; %v)\n", kept, total, err)
	}
	return b.String(), nil
}
