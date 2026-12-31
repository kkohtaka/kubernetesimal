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

// The check of this file replaces the Pods of kube-proxy and of CoreDNS in TestNodePool the way a release of the
// operator that writes another configuration or another Pod template does (CP-193, CP-194, CP-195, CP-197, and UPG-032
// of docs/specs/upgrade/spec.md), without a second build of the operator: it stops the operator, gives the workload
// cluster the state that such a release would have left, and starts the operator again.
package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// kubeProxyConfigzPort is the port at which kube-proxy serves /configz on the loopback address of its node.
	kubeProxyConfigzPort = 10249
	// configChecksumAnnotation is the annotation of the Pod template in which the operator says which configuration
	// the Pod template belongs to (decision 105 of docs/specs/controlplane/plan.md).
	configChecksumAnnotation = "kubernetesimal.kkohtaka.org/config-checksum"
	// restartedAtAnnotation is the annotation of the Pod template that `kubectl rollout restart` sets.
	restartedAtAnnotation = "kubectl.kubernetes.io/restartedAt"
	// otherConfigSyncPeriod is the value of configSyncPeriod in the configuration of kube-proxy that the test writes
	// as another release would. The operator does not write the field, so kube-proxy has its default, 15m0s, with the
	// configuration of the operator, and the field changes nothing else.
	otherConfigSyncPeriod = "14m0s"
	// otherConfigChecksum is the checksum that the test writes into the Pod template next to that configuration.
	otherConfigChecksum = "0000000000000000000000000000000000000000000000000000000000000000"
	// addonReplacementTimeout is the bound of CP-194 for up to ten nodes, counted from the write of the operator.
	addonReplacementTimeout = 15 * time.Minute
	// otherAddonReplacementTimeout bounds the replacement that the test makes itself before it starts the operator again.
	otherAddonReplacementTimeout = 10 * time.Minute
)

// addonDaemonSet is what the test reads of a DaemonSet of the workload cluster.
type addonDaemonSet struct {
	Metadata struct {
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		Template struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration     int64 `json:"observedGeneration"`
		DesiredNumberScheduled int   `json:"desiredNumberScheduled"`
		UpdatedNumberScheduled int   `json:"updatedNumberScheduled"`
		NumberReady            int   `json:"numberReady"`
		NumberAvailable        int   `json:"numberAvailable"`
	} `json:"status"`
}

// readKubeProxyDaemonSet reads the DaemonSet kube-proxy of the workload cluster.
func readKubeProxyDaemonSet(t *testing.T, s *nodePoolSuite) addonDaemonSet {
	t.Helper()
	var ds addonDaemonSet
	raw := runWorkload(t, s.admin, "kubectl -n kube-system get daemonset kube-proxy -o json")
	if err := json.Unmarshal([]byte(raw), &ds); err != nil {
		t.Fatalf("the DaemonSet kube-proxy cannot be read: %v", err)
	}
	return ds
}

// kubeProxyPod is what the test reads of a Pod of kube-proxy.
type kubeProxyPod struct {
	Metadata struct {
		Name              string            `json:"name"`
		Labels            map[string]string `json:"labels"`
		DeletionTimestamp string            `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		NodeName string `json:"nodeName"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

// revision is the hash of the Pod template of a DaemonSet that the Pod was created from.
func (p kubeProxyPod) revision() string {
	return p.Metadata.Labels["controller-revision-hash"]
}

// templateHash is the hash of the Pod template of a Deployment that the Pod was created from.
func (p kubeProxyPod) templateHash() string {
	return p.Metadata.Labels["pod-template-hash"]
}

// ready reports whether the Pod has the condition Ready True and is not being deleted.
func (p kubeProxyPod) ready() bool {
	if p.Metadata.DeletionTimestamp != "" {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// readKubeProxyPods reads the Pods of kube-proxy of the workload cluster.
func readKubeProxyPods(t *testing.T, s *nodePoolSuite) []kubeProxyPod {
	t.Helper()
	var list struct {
		Items []kubeProxyPod `json:"items"`
	}
	raw := runWorkload(t, s.admin, "kubectl -n kube-system get pods -l k8s-app=kube-proxy -o json")
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the Pods of kube-proxy cannot be read: %v", err)
	}
	return list.Items
}

// configSyncPeriods reads configSyncPeriod from /configz of kube-proxy on each node of the node pool, over SSH, by the
// name of the node. A node whose kube-proxy does not answer has the error that it printed.
func configSyncPeriods(t *testing.T, nodes []machine) map[string]string {
	t.Helper()
	sessions := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser},
		// /configz ends without a newline, which the line that ends the session needs.
		fmt.Sprintf("curl -sS --max-time 5 http://127.0.0.1:%d/configz\necho\n", kubeProxyConfigzPort))
	periods := map[string]string{}
	for _, n := range nodes {
		session := sessions[n.Name][loginUser]
		var configz map[string]struct {
			ConfigSyncPeriod string `json:"configSyncPeriod"`
		}
		if session.exit != "0" || json.Unmarshal([]byte(session.output), &configz) != nil {
			periods[n.Name] = "unreadable: " + strings.TrimSpace(session.output)
			continue
		}
		periods[n.Name] = configz["kubeproxy.config.k8s.io"].ConfigSyncPeriod
	}
	return periods
}

// waitForConfigSyncPeriod waits until kube-proxy on every node reports a configSyncPeriod in /configz.
func waitForConfigSyncPeriod(t *testing.T, nodes []machine, want string, timeout time.Duration) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("kube-proxy to report configSyncPeriod %s on every node", want), Within: timeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		periods := configSyncPeriods(t, nodes)
		done := true
		for _, period := range periods {
			done = done && period == want
		}
		return done, fmt.Sprint(periods)
	})
}

// operatorReplicas reads spec.replicas of the Deployment of the operator.
func operatorReplicas(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(mustOutput(t, kubectl("-n", operatorNamespace, "get", "deployment", operatorDeployment,
		"-o", "jsonpath={.spec.replicas}")))
}

// scaleOperator scales the Deployment of the operator, and waits until it has that many Pods, each ready.
func scaleOperator(t *testing.T, replicas string) {
	t.Helper()
	mustOutput(t, kubectl("-n", operatorNamespace, "scale", "deployment", operatorDeployment, "--replicas="+replicas))
	wait.Poll{What: fmt.Sprintf("the operator to have %s ready Pods and no other", replicas), Within: 5 * time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		pods := strings.Fields(mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector,
			"-o", `jsonpath={range .items[*]}{.metadata.name}:{.status.conditions[?(@.type=="Ready")].status}{" "}{end}`)))
		ready := 0
		for _, p := range pods {
			if strings.HasSuffix(p, ":True") {
				ready++
			}
		}
		return fmt.Sprint(len(pods)) == replicas && fmt.Sprint(ready) == replicas, fmt.Sprint(pods)
	})
}

// podEvent is an event of the watch of the Pods of an add-on, with the time at which the test read it.
type podEvent struct {
	at   time.Time
	kind string
	pod  kubeProxyPod
}

// podWatch watches the Pods of an add-on through the client with the administrator's kubeconfig.
type podWatch struct {
	app    string
	cmd    *exec.Cmd
	mu     sync.Mutex
	events []podEvent
	err    error
	done   chan struct{}
}

// startPodWatch starts a watch of the Pods of kube-system with the label k8s-app=app. It stops when the test ends.
func startPodWatch(t *testing.T, s *nodePoolSuite, app string) *podWatch {
	t.Helper()
	w := &podWatch{app: app, done: make(chan struct{})}
	w.cmd = kubectl("-n", etcdNamespace, "exec", s.admin.name, "--", "sh", "-c",
		"exec kubectl -n kube-system get pods -l k8s-app="+app+" --watch --output-watch-events -o json")
	stdout, err := w.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.cmd.Start(); err != nil {
		t.Fatalf("the watch of the Pods of %s could not be started: %v", app, err)
	}
	go func() {
		defer close(w.done)
		decoder := json.NewDecoder(stdout)
		for {
			var event struct {
				Type   string       `json:"type"`
				Object kubeProxyPod `json:"object"`
			}
			err := decoder.Decode(&event)
			w.mu.Lock()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					w.err = err
				} else {
					w.err = errors.New("the watch ended")
				}
				w.mu.Unlock()
				return
			}
			w.events = append(w.events, podEvent{at: time.Now(), kind: event.Type, pod: event.Object})
			w.mu.Unlock()
		}
	}()
	t.Cleanup(func() { w.stop() })
	return w
}

// stop ends the watch, and returns its events.
func (w *podWatch) stop() ([]podEvent, error) {
	if w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	<-w.done
	_ = w.cmd.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.events, w.err
}

// running reports whether the watch still runs, and why it ended if not.
func (w *podWatch) running() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// checkOneNodeAtATime checks the events of the watch against CP-195 for a DaemonSet on two nodes: at no moment is a
// node of nodes without a ready Pod while another one is without one too, and a Pod of the new revision on a node is
// created only once the Pod of the old revision on that node is gone.
func checkOneNodeAtATime(t *testing.T, events []podEvent, nodes []string, oldRevision string) {
	t.Helper()
	pods := map[string]kubeProxyPod{}
	created := map[string]bool{}
	for _, e := range events {
		switch e.kind {
		case "DELETED":
			delete(pods, e.pod.Metadata.Name)
		default:
			if _, ok := pods[e.pod.Metadata.Name]; !ok && !created[e.pod.Metadata.Name] &&
				e.pod.revision() != oldRevision {
				for _, other := range pods {
					if other.Spec.NodeName == e.pod.Spec.NodeName && other.revision() == oldRevision {
						t.Errorf("at %v the new Pod %s was created on %s while the old Pod %s was still there",
							e.at.Format(time.RFC3339Nano), e.pod.Metadata.Name, e.pod.Spec.NodeName,
							other.Metadata.Name)
					}
				}
			}
			created[e.pod.Metadata.Name] = true
			pods[e.pod.Metadata.Name] = e.pod
		}
		var without []string
		for _, node := range nodes {
			ready := false
			for _, p := range pods {
				ready = ready || (p.Spec.NodeName == node && p.ready())
			}
			if !ready {
				without = append(without, node)
			}
		}
		if len(without) > 1 {
			t.Errorf("at %v the nodes %v had no ready Pod of kube-proxy at the same time",
				e.at.Format(time.RFC3339Nano), without)
		}
	}
}

// coreDNSDeployment is what the test reads of the Deployment coredns of the workload cluster.
type coreDNSDeployment struct {
	Metadata struct {
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		Replicas int `json:"replicas"`
		Template struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"`
		Replicas           int   `json:"replicas"`
		UpdatedReplicas    int   `json:"updatedReplicas"`
		ReadyReplicas      int   `json:"readyReplicas"`
		AvailableReplicas  int   `json:"availableReplicas"`
	} `json:"status"`
}

// readCoreDNSDeployment reads the Deployment coredns of the workload cluster.
func readCoreDNSDeployment(t *testing.T, s *nodePoolSuite) coreDNSDeployment {
	t.Helper()
	var d coreDNSDeployment
	raw := runWorkload(t, s.admin, "kubectl -n kube-system get deployment coredns -o json")
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatalf("the Deployment coredns cannot be read: %v", err)
	}
	return d
}

// readCoreDNSPods reads the Pods of CoreDNS of the workload cluster.
func readCoreDNSPods(t *testing.T, s *nodePoolSuite) []kubeProxyPod {
	t.Helper()
	var list struct {
		Items []kubeProxyPod `json:"items"`
	}
	raw := runWorkload(t, s.admin, "kubectl -n kube-system get pods -l k8s-app=kube-dns -o json")
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the Pods of CoreDNS cannot be read: %v", err)
	}
	return list.Items
}

// checkReadyAtEveryMoment checks the events of the watch of the Pods of a Deployment against UPG-032: after every
// event, at least one Pod is ready. It also checks that the watch saw the replacement: every Pod of a hash of oldHashes
// was deleted, and a Pod of another hash became ready.
func checkReadyAtEveryMoment(t *testing.T, events []podEvent, oldHashes map[string]bool) {
	t.Helper()
	pods := map[string]kubeProxyPod{}
	deleted := map[string]bool{}
	newReady := false
	for _, e := range events {
		if e.kind == "DELETED" {
			delete(pods, e.pod.Metadata.Name)
			deleted[e.pod.Metadata.Name] = true
		} else {
			pods[e.pod.Metadata.Name] = e.pod
			if !oldHashes[e.pod.templateHash()] && e.pod.ready() {
				newReady = true
			}
		}
		var ready []string
		for name, p := range pods {
			if p.ready() {
				ready = append(ready, name)
			}
		}
		if len(ready) == 0 {
			var all []string
			for name := range pods {
				all = append(all, name)
			}
			sort.Strings(all)
			t.Errorf("at %v no Pod of CoreDNS was ready; its Pods were %v", e.at.Format(time.RFC3339Nano), all)
		}
	}
	for _, e := range events {
		if oldHashes[e.pod.templateHash()] && !deleted[e.pod.Metadata.Name] {
			t.Errorf("the watch did not see the old Pod %s of CoreDNS deleted", e.pod.Metadata.Name)
			deleted[e.pod.Metadata.Name] = true
		}
	}
	if !newReady {
		t.Errorf("the watch did not see a Pod of the new Pod template of CoreDNS become ready")
	}
}

// verifyAddonReplacement verifies CP-193, CP-194, CP-195, and CP-197 for kube-proxy on the two nodes of the node pool
// nodePoolName. It restarts kube-proxy as a user does with `kubectl rollout restart`, stops the operator, and writes
// into the workload cluster what a release of the operator with another configuration of kube-proxy would have
// written: another configSyncPeriod in config.conf of the ConfigMap kube-proxy, and another checksum in the Pod
// template. Once both Pods run with it, it starts the operator again, which writes its own configuration and Pod
// template, and restarts the operator once more while the Pods are replaced. Within 15 minutes after the write,
// each node has one Pod of kube-proxy of the new Pod template, ready, and reporting the configSyncPeriod of the
// operator in /configz, with nothing else done by the test. A watch of the Pods sees one node at a time without a
// ready Pod, and the new Pod of a node created only after the old one is gone. The annotation of the restart is still
// there. The time of the replacement is logged.
//
// It verifies UPG-032 for both kinds of add-on: kube-proxy, which runs one Pod on every node, by the check of CP-195
// above, and CoreDNS, a Deployment of two replicas, whose Pod template the test writes with another checksum next to
// that of kube-proxy, as a release with another Pod template would have left it. Once the operator puts its own back,
// the Pods of CoreDNS are replaced, and a watch of them sees at least one ready Pod at every moment.
func verifyAddonReplacement(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	machines := poolMachines(t, nodePoolName)
	if len(machines) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", machines, nodePoolReplicas)
	}
	var nodes []string
	for _, m := range machines {
		nodes = append(nodes, m.Name)
	}
	sort.Strings(nodes)

	operatorConfig := strings.TrimSpace(runWorkload(t, s.admin,
		`kubectl -n kube-system get configmap kube-proxy -o jsonpath='{.data.config\.conf}'`))
	operatorPeriod := configSyncPeriods(t, machines)[machines[0].Name]
	if operatorPeriod == "" || strings.HasPrefix(operatorPeriod, "unreadable") || operatorPeriod == otherConfigSyncPeriod {
		t.Fatalf("kube-proxy reports configSyncPeriod %q with the configuration of the operator", operatorPeriod)
	}
	waitForConfigSyncPeriod(t, machines, operatorPeriod, time.Minute)
	operatorChecksum := readKubeProxyDaemonSet(t, s).Spec.Template.Metadata.Annotations[configChecksumAnnotation]
	if operatorChecksum == "" || operatorChecksum == otherConfigChecksum {
		t.Fatalf("the Pod template of kube-proxy has the checksum %q", operatorChecksum)
	}
	operatorDNS := readCoreDNSDeployment(t, s)
	operatorDNSChecksum := operatorDNS.Spec.Template.Metadata.Annotations[configChecksumAnnotation]
	if operatorDNSChecksum == "" || operatorDNSChecksum == otherConfigChecksum || operatorDNS.Spec.Replicas < 2 {
		t.Fatalf("the Deployment coredns has the checksum %q and %d replicas, want another checksum and at least two",
			operatorDNSChecksum, operatorDNS.Spec.Replicas)
	}

	By := func(format string, args ...any) { t.Logf("--- "+format, args...) }

	By("restarting kube-proxy as a user does")
	runWorkload(t, s.admin, "kubectl -n kube-system rollout restart daemonset kube-proxy\n"+
		"kubectl -n kube-system rollout status daemonset kube-proxy --timeout=10m")
	restartedAt := readKubeProxyDaemonSet(t, s).Spec.Template.Metadata.Annotations[restartedAtAnnotation]
	if restartedAt == "" {
		t.Fatalf("the Pod template of kube-proxy has no annotation %s after the restart", restartedAtAnnotation)
	}

	By("stopping the operator, and writing the configuration and the Pod template of another release")
	replicas := operatorReplicas(t)
	stop := keepOperatorLog(t, "before-the-replacement-of-kube-proxy")
	started := false
	t.Cleanup(func() {
		if !started {
			scaleOperator(t, replicas)
		}
	})
	scaleOperator(t, "0")
	stop(30*time.Second, true)
	otherConfig := operatorConfig + "\nconfigSyncPeriod: " + otherConfigSyncPeriod + "\n"
	configPatch, err := json.Marshal(map[string]any{"data": map[string]string{"config.conf": otherConfig}})
	if err != nil {
		t.Fatal(err)
	}
	templatePatch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`,
		configChecksumAnnotation, otherConfigChecksum)
	runWorkload(t, s.admin, fmt.Sprintf("kubectl -n kube-system patch configmap kube-proxy --type=merge -p '%s'\n"+
		"kubectl -n kube-system patch daemonset kube-proxy --type=merge -p '%s'\n"+
		"kubectl -n kube-system patch deployment coredns --type=merge -p '%[2]s'\n"+
		"kubectl -n kube-system rollout status daemonset kube-proxy --timeout=%[3]s\n"+
		"kubectl -n kube-system rollout status deployment coredns --timeout=%[3]s",
		configPatch, templatePatch, otherAddonReplacementTimeout))
	waitForConfigSyncPeriod(t, machines, otherConfigSyncPeriod, 2*time.Minute)
	oldPods := readKubeProxyPods(t, s)
	oldRevision := ""
	for _, p := range oldPods {
		oldRevision = p.revision()
	}
	t.Logf("both Pods of kube-proxy run with configSyncPeriod %s, of the revision %s", otherConfigSyncPeriod,
		oldRevision)

	// The Pods of the Pod template that the operator wrote may still be stopping after the rollout. The operator puts
	// that Pod template back, and the Deployment then uses its ReplicaSet again, so the old hash is the one of the
	// Pods that are left once they are gone.
	oldDNSHashes := map[string]bool{}
	wait.Poll{What: "the Pods of CoreDNS of the other Pod template to be the only ones", Within: 2 * time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		pods := readCoreDNSPods(t, s)
		clear(oldDNSHashes)
		var seen []string
		for _, p := range pods {
			oldDNSHashes[p.templateHash()] = true
			seen = append(seen, fmt.Sprintf("%s(ready=%t deleting=%t)", p.Metadata.Name, p.ready(),
				p.Metadata.DeletionTimestamp != ""))
		}
		return len(pods) == operatorDNS.Spec.Replicas && len(oldDNSHashes) == 1 &&
			!slices.ContainsFunc(pods, func(p kubeProxyPod) bool { return !p.ready() }), fmt.Sprint(seen)
	})
	t.Logf("CoreDNS runs with the checksum %s, of the hash %v", otherConfigChecksum,
		slices.Sorted(mapKeys(oldDNSHashes)))

	By("starting the operator again")
	watch := startPodWatch(t, s, "kube-proxy")
	dnsWatch := startPodWatch(t, s, "kube-dns")
	before := readKubeProxyDaemonSet(t, s).Metadata.Generation
	scaleOperator(t, replicas)
	started = true
	var written time.Time
	wait.Poll{What: "the operator to write its Pod template of kube-proxy after it started", Within: 2 * time.Minute,
		Every: time.Second}.Until(t, func() (bool, string) {
		ds := readKubeProxyDaemonSet(t, s)
		return ds.Metadata.Generation > before &&
			ds.Spec.Template.Metadata.Annotations[configChecksumAnnotation] == operatorChecksum, fmt.Sprintf("%+v", ds)
	})
	written = time.Now()
	t.Logf("the operator wrote its Pod template of kube-proxy at %v", written.Format(time.RFC3339))

	By("restarting the operator while the Pods are replaced")
	stop = keepOperatorLog(t, "while-kube-proxy-is-replaced")
	mustOutput(t, kubectl("-n", operatorNamespace, "delete", "pods", "-l", operatorSelector, "--wait=false"))
	scaleOperator(t, replicas)
	stop(30*time.Second, true)

	By("waiting for the replacement")
	var replaced time.Time
	wait.Poll{What: "the Pods of kube-proxy to be replaced after the write", Within: addonReplacementTimeout,
		Every: 2 * time.Second, Since: written}.Until(t, func() (bool, string) {
		ds := readKubeProxyDaemonSet(t, s)
		pods := readKubeProxyPods(t, s)
		var problems []string
		if ds.Status.ObservedGeneration < ds.Metadata.Generation || ds.Status.DesiredNumberScheduled != len(nodes) ||
			ds.Status.UpdatedNumberScheduled != len(nodes) || ds.Status.NumberAvailable != len(nodes) {
			problems = append(problems, fmt.Sprintf("the DaemonSet has the status %+v", ds.Status))
		}
		byNode := map[string][]kubeProxyPod{}
		for _, p := range pods {
			byNode[p.Spec.NodeName] = append(byNode[p.Spec.NodeName], p)
		}
		for _, node := range nodes {
			switch on := byNode[node]; {
			case len(on) != 1:
				problems = append(problems, fmt.Sprintf("%s has %d Pods of kube-proxy", node, len(on)))
			case on[0].revision() == oldRevision:
				problems = append(problems, fmt.Sprintf("%s has the old Pod %s", node, on[0].Metadata.Name))
			case !on[0].ready():
				problems = append(problems, fmt.Sprintf("the Pod %s on %s is not ready", on[0].Metadata.Name, node))
			}
		}
		if len(pods) != len(nodes) {
			problems = append(problems, fmt.Sprintf("kube-proxy has %d Pods", len(pods)))
		}
		if len(problems) == 0 {
			periods := configSyncPeriods(t, machines)
			for _, node := range nodes {
				if periods[node] != operatorPeriod {
					problems = append(problems, fmt.Sprintf("kube-proxy on %s reports configSyncPeriod %q", node,
						periods[node]))
				}
			}
		}
		if len(problems) == 0 {
			replaced = time.Now()
			return true, ""
		}
		if err := watch.running(); err != nil {
			t.Fatalf("the watch of the Pods of kube-proxy ended before the replacement did: %v", err)
		}
		return false, fmt.Sprint(problems)
	})
	t.Logf("the Pods of kube-proxy on %d nodes were replaced and run with configSyncPeriod %s %v after the "+
		"operator wrote", len(nodes), operatorPeriod, replaced.Sub(written).Round(time.Second))

	events, err := watch.stop()
	if err != nil && !strings.Contains(err.Error(), "the watch ended") && !strings.Contains(err.Error(), "signal") {
		t.Logf("the watch of the Pods of kube-proxy ended with %v", err)
	}
	checkOneNodeAtATime(t, events, nodes, oldRevision)

	By("waiting for the replacement of CoreDNS")
	verifyCoreDNSReplacement(t, s, dnsWatch, operatorDNSChecksum, oldDNSHashes, written)

	By("finding what the test and the user wrote as the operator leaves it")
	ds := readKubeProxyDaemonSet(t, s)
	if got := ds.Spec.Template.Metadata.Annotations[restartedAtAnnotation]; got != restartedAt {
		t.Errorf("the annotation %s of kube-proxy is %q, want %q", restartedAtAnnotation, got, restartedAt)
	}
	config := strings.TrimSpace(runWorkload(t, s.admin,
		`kubectl -n kube-system get configmap kube-proxy -o jsonpath='{.data.config\.conf}'`))
	if config != operatorConfig {
		t.Errorf("the ConfigMap kube-proxy has config.conf\n%s\nwant\n%s", config, operatorConfig)
	}
}

// verifyCoreDNSReplacement waits until the Pods of CoreDNS of a hash of oldHashes are replaced by Pods of the Pod
// template with the checksum of the operator, within addonReplacementTimeout after written, and checks the events of
// the watch of its Pods against UPG-032.
func verifyCoreDNSReplacement(t *testing.T, s *nodePoolSuite, dnsWatch *podWatch, checksum string,
	oldHashes map[string]bool, written time.Time) {
	t.Helper()
	wait.Poll{What: "the Pods of CoreDNS to be replaced after the write", Within: addonReplacementTimeout,
		Every: 2 * time.Second, Since: written}.Until(t, func() (bool, string) {
		d := readCoreDNSDeployment(t, s)
		pods := readCoreDNSPods(t, s)
		var problems []string
		if got := d.Spec.Template.Metadata.Annotations[configChecksumAnnotation]; got != checksum {
			problems = append(problems, fmt.Sprintf("the Pod template has the checksum %q", got))
		}
		if d.Status.ObservedGeneration < d.Metadata.Generation || d.Status.Replicas != d.Spec.Replicas ||
			d.Status.UpdatedReplicas != d.Spec.Replicas || d.Status.AvailableReplicas != d.Spec.Replicas {
			problems = append(problems, fmt.Sprintf("the Deployment has the status %+v", d.Status))
		}
		for _, p := range pods {
			if oldHashes[p.templateHash()] || !p.ready() {
				problems = append(problems, fmt.Sprintf("the Pod %s of the hash %s is ready: %t", p.Metadata.Name,
					p.templateHash(), p.ready()))
			}
		}
		if len(pods) != d.Spec.Replicas {
			problems = append(problems, fmt.Sprintf("CoreDNS has %d Pods", len(pods)))
		}
		if err := dnsWatch.running(); err != nil && len(problems) > 0 {
			t.Fatalf("the watch of the Pods of CoreDNS ended before the replacement did: %v", err)
		}
		return len(problems) == 0, fmt.Sprint(problems)
	})
	events, err := dnsWatch.stop()
	if err != nil && !strings.Contains(err.Error(), "the watch ended") && !strings.Contains(err.Error(), "signal") {
		t.Logf("the watch of the Pods of CoreDNS ended with %v", err)
	}
	checkReadyAtEveryMoment(t, events, oldHashes)
}
