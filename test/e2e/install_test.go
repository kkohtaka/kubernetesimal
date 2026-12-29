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

// Package e2e holds the end-to-end tests. They run against the cluster of the current kubeconfig, which
// hack/e2e/cluster.sh creates, and they change it: run them with 'make e2e', never against a cluster that matters.
//
// The tests of this file verify the specification in docs/specs/install. TestInstall comes first, because it
// installs the operator. The other tests read what a running operator does, and the workflow runs them after
// everything else, so that they see the whole run.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	repositoryRoot = "../.."
	// manifests is what the tests apply: config/default with the image of this test run.
	manifests = "hack/e2e"
	// repositoryManifests is what users apply from a checkout.
	repositoryManifests = "config/default"

	operatorNamespace  = "kubernetesimal"
	operatorDeployment = "kubernetesimal-controller-manager"
	operatorSelector   = "control-plane=controller-manager"

	// scratchNamespace holds what the tests create next to the operator.
	scratchNamespace = "e2e-install"
	clientImage      = "busybox:1.36"
)

// command prepares a command that runs in the root of the repository.
func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = repositoryRoot
	return cmd
}

// output runs a command and returns what it wrote to stdout and stderr together, and whether it succeeded.
func output(cmd *exec.Cmd) (string, error) {
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// mustOutput runs a command that the test cannot go on without.
func mustOutput(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s failed: %v\n%s%s", strings.Join(cmd.Args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func kubectl(args ...string) *exec.Cmd {
	return command("kubectl", args...)
}

// serviceAccountTimeout bounds the wait for the default ServiceAccount of a new namespace.
const serviceAccountTimeout = time.Minute

// ensureScratchNamespace creates the namespace for what the tests create, unless it exists, and waits until it can
// hold Pods. The ServiceAccount controller creates the default ServiceAccount of a namespace a moment after the
// namespace, and the API server refuses a Pod that names no ServiceAccount until it exists.
func ensureScratchNamespace(t *testing.T) {
	t.Helper()
	if _, err := output(kubectl("get", "namespace", scratchNamespace)); err != nil {
		mustOutput(t, kubectl("create", "namespace", scratchNamespace))
	}
	wait.Poll{What: fmt.Sprintf("the default ServiceAccount of the namespace %s", scratchNamespace),
		Within: serviceAccountTimeout, Every: time.Second}.Until(t, func() (bool, string) {
		out, err := output(kubectl("-n", scratchNamespace, "get", "serviceaccount", "default"))
		return err == nil, fmt.Sprintf("%v\n%s", err, out)
	})
}

// operatorLog returns everything the operator has logged, including what a container logged before a restart.
func operatorLog(t *testing.T) string {
	t.Helper()
	pods := strings.Fields(mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector,
		"-o", "jsonpath={.items[*].metadata.name}")))
	if len(pods) == 0 {
		t.Fatal("the operator has no Pod")
	}
	var log strings.Builder
	for _, pod := range pods {
		// The log of a previous container exists only after a restart.
		previous, _ := output(kubectl("-n", operatorNamespace, "logs", pod, "--all-containers", "--previous"))
		log.WriteString(previous)
		log.WriteString(mustOutput(t, kubectl("-n", operatorNamespace, "logs", pod, "--all-containers", "--tail=-1")))
	}
	if log.Len() == 0 {
		t.Fatal("the operator has logged nothing, so its log shows nothing")
	}
	return log.String()
}

// TestInstall installs the operator into a fresh cluster. hack/e2e/cluster.sh gives the cluster a network plugin and
// KubeVirt, and nothing else.
func TestInstall(t *testing.T) {
	t.Run("[INST-003] every image that the manifests name can be pulled without credentials", func(t *testing.T) {
		rendered := mustOutput(t, kubectl("kustomize", repositoryManifests))
		images := map[string]bool{}
		// The value is on the same line as the key. A property of a CRD that is named image, such as
		// spec.bootImage.containerDisk.image of Etcd, has its schema on the next lines, which name no image.
		for _, match := range regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]+)?image:[ \t]*["']?([^\s"']+)`).
			FindAllStringSubmatch(rendered, -1) {
			images[match[1]] = true
		}
		if len(images) == 0 {
			t.Fatal("the manifests name no image")
		}
		// An empty configuration directory holds no credentials, whatever the machine is logged in to.
		config := t.TempDir()
		for image := range images {
			if out, err := output(command("docker", "--config", config, "pull", "--quiet", image)); err != nil {
				t.Errorf("%s cannot be pulled without credentials: %v\n%s", image, err, out)
			}
		}
	})

	t.Run("[INST-001] applying the manifests succeeds and the operator becomes available within five minutes",
		func(t *testing.T) {
			start := time.Now()
			if out, err := output(kubectl("apply", "-k", manifests)); err != nil {
				t.Fatalf("applying the manifests failed: %v\n%s", err, out)
			}
			remaining := 5*time.Minute - time.Since(start)
			out, err := output(kubectl("-n", operatorNamespace, "wait", "deployment", operatorDeployment,
				"--for=condition=Available", fmt.Sprintf("--timeout=%ds", int(remaining.Seconds()))))
			if err != nil {
				t.Fatalf("the Deployment of the operator did not become available within five minutes: %v\n%s",
					err, out)
			}
		})

	t.Run("[CONF-004] [CONF-005] as installed, the operator holds the Lease of leader election", func(t *testing.T) {
		const lease = "b197ccb6.kkohtaka.org"
		// The operator takes the Lease a moment after it starts, which may be after its Deployment became
		// available.
		wait.Poll{What: fmt.Sprintf("the Lease %s/%s to be held by a Pod of the operator", operatorNamespace, lease),
			Within: 2 * time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
			holder, _ := output(kubectl("-n", operatorNamespace, "get", "lease", lease,
				"-o", "jsonpath={.spec.holderIdentity}"))
			pods := mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector,
				"-o", "jsonpath={.items[*].metadata.name}"))
			return heldByPod(holder, pods), fmt.Sprintf("held by %q, want a holder identity that begins with "+
				"the name of one of the operator's Pods %q", holder, pods)
		})
	})

	t.Run("[INST-002] the operator is available in a cluster that has no cert-manager", func(t *testing.T) {
		// Whatever the manifests needed of cert-manager, they would need its kinds.
		groups := mustOutput(t, kubectl("get", "customresourcedefinitions", "-o",
			`jsonpath={range .items[*]}{.spec.group}{"\n"}{end}`))
		if strings.TrimSpace(groups) == "" {
			t.Fatal("the cluster has no CustomResourceDefinitions, not even the operator's")
		}
		for _, group := range strings.Fields(groups) {
			if group == "cert-manager.io" || strings.HasSuffix(group, ".cert-manager.io") {
				t.Errorf("the cluster has cert-manager: it serves the API group %q", group)
			}
		}
		if out, err := output(kubectl("get", "namespace", "cert-manager")); err == nil {
			t.Errorf("the cluster has cert-manager: it has the namespace\n%s", out)
		}

		// The Deployment may have become available for a moment and stopped. It has to be available now, with
		// every replica ready, and every object of the manifests has to exist.
		out, err := output(kubectl("-n", operatorNamespace, "wait", "deployment", operatorDeployment,
			"--for=condition=Available", "--timeout=60s"))
		if err != nil {
			t.Fatalf("the Deployment of the operator is not available: %v\n%s", err, out)
		}
		if out, err := output(kubectl("get", "-k", manifests, "-o", "name")); err != nil {
			t.Errorf("not every object of the manifests exists: %v\n%s", err, out)
		}
	})

	t.Run("[INST-009] applying the manifests a second time changes nothing and succeeds", func(t *testing.T) {
		snapshot := func() string {
			// The resource version of an object changes with every write to it, by anyone.
			return mustOutput(t, kubectl("get", "-k", manifests, "-o",
				`jsonpath={range .items[*]}{.kind}/{.metadata.name} {.metadata.resourceVersion}{"\n"}{end}`))
		}
		// Controllers of the cluster may still write to the objects after the first apply, as the one that fills in
		// the status of a Deployment does. Wait until the objects are at rest, so that a change can only come from
		// applying again.
		before := snapshot()
		for rest := time.Now(); time.Since(rest) < 30*time.Second; time.Sleep(5 * time.Second) {
			if now := snapshot(); now != before {
				before, rest = now, time.Now()
			}
		}

		// Applying again must not replace the Pod of the operator. If it did, its log would be lost.
		stop := keepOperatorLog(t, "before-applying-again")
		out, err := output(kubectl("apply", "-k", manifests))
		stop(0, false)
		if err != nil {
			t.Fatalf("applying the manifests a second time failed: %v\n%s", err, out)
		}
		// What kubectl prints does not tell: it reports an object as "configured" whenever it sends a patch, also
		// when the patch changes nothing. The resource versions tell whether anything was written.
		t.Logf("kubectl reported:\n%s", out)
		if after := snapshot(); after != before {
			t.Errorf("applying the manifests a second time changed objects.\nBefore:\n%s\nAfter:\n%s", before, after)
		}
	})
}

// heldByPod tells whether holder, the holder identity of a Lease, begins with the name of one of pods, a list of
// names separated by spaces.
func heldByPod(holder, pods string) bool {
	for _, pod := range strings.Fields(pods) {
		if strings.HasPrefix(holder, pod) {
			return true
		}
	}
	return false
}

// TestMetricsAreNotExposed asks for the metrics from a Pod in another namespace, on every address and port that the
// operator and its Services have.
func TestMetricsAreNotExposed(t *testing.T) {
	t.Run("[INST-007] the metrics cannot be read from another Pod without credentials", func(t *testing.T) {
		ensureScratchNamespace(t)

		var pods struct {
			Items []struct {
				Status struct {
					PodIP string `json:"podIP"`
				} `json:"status"`
				Spec struct {
					Containers []struct {
						Ports []struct {
							ContainerPort int `json:"containerPort"`
						} `json:"ports"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"items"`
		}
		raw := mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector, "-o", "json"))
		if err := json.Unmarshal([]byte(raw), &pods); err != nil {
			t.Fatal(err)
		}
		if len(pods.Items) == 0 {
			t.Fatal("the operator has no Pod")
		}

		var services struct {
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
				Spec struct {
					Ports []struct {
						Port int `json:"port"`
					} `json:"ports"`
				} `json:"spec"`
			} `json:"items"`
		}
		raw = mustOutput(t, kubectl("-n", operatorNamespace, "get", "services", "-o", "json"))
		if err := json.Unmarshal([]byte(raw), &services); err != nil {
			t.Fatal(err)
		}

		// Where controller-runtime serves metrics by default, where the proxy served them, and whatever the
		// Pods and the Services declare.
		var targets, healthz []string
		for _, pod := range pods.Items {
			ports := map[int]bool{8080: true, 8443: true}
			for _, container := range pod.Spec.Containers {
				for _, port := range container.Ports {
					ports[port.ContainerPort] = true
				}
			}
			for port := range ports {
				targets = append(targets, fmt.Sprintf("%s:%d", pod.Status.PodIP, port))
			}
			healthz = append(healthz, fmt.Sprintf("http://%s:8081/healthz", pod.Status.PodIP))
		}
		for _, service := range services.Items {
			for _, port := range service.Spec.Ports {
				targets = append(targets,
					fmt.Sprintf("%s.%s.svc:%d", service.Metadata.Name, operatorNamespace, port.Port))
			}
		}

		// The client prints one line per request. Reading the health endpoint shows that the client reaches the
		// operator at all: without that, not reaching the metrics would say nothing.
		var script strings.Builder
		for _, url := range healthz {
			fmt.Fprintf(&script, "wget -q -T 10 -O - %s > /dev/null && echo 'REACHED %s' || echo 'MISSED %s'\n",
				url, url, url)
		}
		for _, target := range targets {
			for _, scheme := range []string{"http", "https"} {
				url := fmt.Sprintf("%s://%s/metrics", scheme, target)
				fmt.Fprintf(&script,
					"wget -q -T 10 --no-check-certificate -O - %s > /dev/null 2>&1 && echo 'READ %s' || echo 'REFUSED %s'\n",
					url, url, url)
			}
		}

		name := fmt.Sprintf("metrics-client-%d", time.Now().Unix())
		// The log is read after the client has finished: attaching to it loses the end of what it prints.
		mustOutput(t, kubectl("-n", scratchNamespace, "run", name, "--image", clientImage,
			"--restart=Never", "--command", "--", "sh", "-c", script.String()))
		t.Cleanup(func() {
			_, _ = output(kubectl("-n", scratchNamespace, "delete", "pod", name, "--wait=false"))
		})
		mustOutput(t, kubectl("-n", scratchNamespace, "wait", "pod", name,
			"--for=jsonpath={.status.phase}=Succeeded", "--timeout=10m"))
		out := mustOutput(t, kubectl("-n", scratchNamespace, "logs", name, "--tail=-1"))
		t.Logf("the client reported:\n%s", out)

		for _, url := range healthz {
			if !strings.Contains(out, "REACHED "+url+"\n") {
				t.Errorf("the client did not reach the operator at %s, so this test shows nothing", url)
			}
		}
		if answered := strings.Count(out, "REFUSED ") + strings.Count(out, "READ "); answered != 2*len(targets) {
			t.Errorf("the client reported on %d requests for metrics, want %d", answered, 2*len(targets))
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "READ ") {
				t.Errorf("the metrics were read without credentials: %s", line)
			}
		}
	})
}

// TestNoTraces reads the log of the operator for signs of sending traces. Run it at the end, so that it sees
// everything the operator did.
func TestNoTraces(t *testing.T) {
	t.Run("[INST-005] as installed, the operator logs no errors about sending traces", func(t *testing.T) {
		ensureScratchNamespace(t)

		// The operator records a trace when it reconciles. Give it something to reconcile, so that it has
		// traces to send if it is configured to send any. The object does not have to become a cluster.
		etcd := fmt.Sprintf(`{"apiVersion": "kubernetesimal.kkohtaka.org/v1alpha1", "kind": "Etcd",
			"metadata": {"name": "traces", "namespace": %q},
			"spec": {"version": "3.5.6", "replicas": 1,
				"bootImage": {"persistentVolumeClaim": {"name": "missing"}},
				"loginPasswordSecretKeySelector": {"name": "missing", "key": "password"}}}`, scratchNamespace)
		apply := kubectl("apply", "-f", "-")
		apply.Stdin = strings.NewReader(etcd)
		mustOutput(t, apply)
		t.Cleanup(func() {
			// Whether the object goes away is not what this test is about.
			_, _ = output(kubectl("-n", scratchNamespace, "delete", "etcd", "traces", "--wait=false"))
		})

		// The status of the object shows that the operator has reconciled it.
		wait.Poll{What: "the operator to reconcile the Etcd object, without which its log shows nothing about traces",
			Within: 2 * time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
			status := mustOutput(t, kubectl("-n", scratchNamespace, "get", "etcd", "traces",
				"-o", "jsonpath={.status}{.metadata.finalizers}"))
			return strings.Trim(strings.TrimSpace(status), "{}[]") != "",
				fmt.Sprintf("status and finalizers %q", status)
		})
		// Traces are sent in batches every few seconds, and a failure is logged when sending times out.
		time.Sleep(time.Minute)

		problem := regexp.MustCompile(`(?i)traces? export|otlp|otel|opentelemetry|exporter`)
		for _, line := range strings.Split(operatorLog(t), "\n") {
			if problem.MatchString(line) {
				t.Errorf("the operator logged about sending traces: %s", line)
			}
		}
	})
}

// TestEtcdNoRefusedRequests reads the log of the operator for requests that the API server refused for lack of
// permission. Run it at the end, so that it sees everything the operator did. Every shard of the end-to-end tests runs
// it last: in the shards of etcd clusters, the operator has created, resized, and deleted clusters by then, and its log
// covers all of it since it was installed. Its name begins with TestEtcd so that a run of '-run ^TestEtcd', such as
// the workflow e2e-second-image, runs it after the tests of etcd clusters, which come first in the source files.
func TestEtcdNoRefusedRequests(t *testing.T) {
	t.Run("[INST-010] while it creates, resizes, and deletes an etcd cluster, the API server refuses none of the "+
		"operator's requests for lack of permission", func(t *testing.T) {
		for _, line := range refusedRequests(operatorLog(t)) {
			t.Errorf("the API server refused a request of the operator: %s", line)
		}
	})
}

// operatorContainer is the state of the operator's container at one moment.
type operatorContainer struct {
	Pod          string
	UID          string
	Node         string
	RestartCount int
	// LastState is how the previous container of the Pod ended, if it was restarted.
	LastState string
}

// readOperatorContainer reads the state of the container of the operator. The operator runs one replica.
func readOperatorContainer(t *testing.T) operatorContainer {
	t.Helper()
	var pods struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				UID               string `json:"uid"`
				DeletionTimestamp string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Spec struct {
				NodeName string `json:"nodeName"`
			} `json:"spec"`
			Status struct {
				ContainerStatuses []struct {
					Name         string          `json:"name"`
					RestartCount int             `json:"restartCount"`
					LastState    json.RawMessage `json:"lastState"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &pods); err != nil {
		t.Fatal(err)
	}
	var containers []operatorContainer
	for _, pod := range pods.Items {
		if pod.Metadata.DeletionTimestamp != "" {
			continue
		}
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name != operatorContainerName {
				continue
			}
			containers = append(containers, operatorContainer{
				Pod:          pod.Metadata.Name,
				UID:          pod.Metadata.UID,
				Node:         pod.Spec.NodeName,
				RestartCount: status.RestartCount,
				LastState:    string(status.LastState),
			})
		}
	}
	if len(containers) != 1 {
		t.Fatalf("the operator has the containers %+v, want one", containers)
	}
	return containers[0]
}

// operatorContainerName is the name of the operator's container in its Pod.
const operatorContainerName = "manager"

// operatorUsage samples how much memory and CPU the operator's container uses, as the kubelet of its node reports
// them, until it is stopped. The samples are the measurement that the operator's requests and limits are set from.
type operatorUsage struct {
	once    sync.Once
	stopped chan struct{}
	done    chan struct{}
	samples int
	// peakMemory and peakCPU are the largest working set in bytes and the largest use of CPU in cores.
	peakMemory uint64
	peakCPU    float64
	failures   []string
}

// startOperatorUsage starts sampling the use of the operator's container every few seconds.
func startOperatorUsage(t *testing.T) *operatorUsage {
	t.Helper()
	container := readOperatorContainer(t)
	u := &operatorUsage{stopped: make(chan struct{}), done: make(chan struct{})}
	// A test that fails before it stops the sampling stops it here.
	t.Cleanup(u.halt)
	go func() {
		defer close(u.done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			u.sample(container)
			select {
			case <-u.stopped:
				return
			case <-ticker.C:
			}
		}
	}()
	return u
}

// halt stops the sampling and waits for the last sample.
func (u *operatorUsage) halt() {
	u.once.Do(func() { close(u.stopped) })
	<-u.done
}

func (u *operatorUsage) sample(container operatorContainer) {
	var summary struct {
		Pods []struct {
			PodRef struct {
				UID string `json:"uid"`
			} `json:"podRef"`
			Containers []struct {
				Name string `json:"name"`
				CPU  struct {
					UsageNanoCores uint64 `json:"usageNanoCores"`
				} `json:"cpu"`
				Memory struct {
					WorkingSetBytes uint64 `json:"workingSetBytes"`
				} `json:"memory"`
			} `json:"containers"`
		} `json:"pods"`
	}
	raw, err := output(kubectl("get", "--raw", "/api/v1/nodes/"+container.Node+"/proxy/stats/summary"))
	if err == nil {
		err = json.Unmarshal([]byte(raw), &summary)
	}
	if err != nil {
		u.failures = append(u.failures, err.Error())
		return
	}
	for _, pod := range summary.Pods {
		if pod.PodRef.UID != container.UID {
			continue
		}
		for _, c := range pod.Containers {
			if c.Name != operatorContainerName {
				continue
			}
			u.samples++
			u.peakMemory = max(u.peakMemory, c.Memory.WorkingSetBytes)
			u.peakCPU = max(u.peakCPU, float64(c.CPU.UsageNanoCores)/1e9)
		}
	}
}

// stop stops sampling and logs the peaks. The use is for the record: failing to read it fails nothing.
func (u *operatorUsage) stop(t *testing.T, during string) {
	t.Helper()
	u.halt()
	if len(u.failures) > 0 {
		t.Logf("the use of the operator's container could not be read %d times, first: %s", len(u.failures),
			u.failures[0])
	}
	const mebibyte = 1 << 20
	t.Logf("while %s, the operator's container used at most %.1f MiB of memory (working set) and %.3f CPUs, "+
		"in %d samples", during, float64(u.peakMemory)/mebibyte, u.peakCPU, u.samples)
}

// refusedRequests returns the lines of the operator's log that report a request that the API server refused for lack
// of permission. The API server answers such a request with the reason Forbidden, whose message is "<resource> is
// forbidden: User ... cannot <verb> resource ...". client-go logs it when a watch or a list fails, the controllers
// log it when a reconciliation fails, and the event recorder when an event is rejected.
func refusedRequests(log string) []string {
	var refused []string
	for _, line := range strings.Split(log, "\n") {
		if forbidden.MatchString(line) {
			refused = append(refused, line)
		}
	}
	return refused
}

var forbidden = regexp.MustCompile(`(?i)\bforbidden\b`)
