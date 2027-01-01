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
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

// This file is the end-to-end test "Version change" of the plan of docs/specs/controlplane: an Etcd object of one
// member and a ControlPlane object of two replicas at versionChangeFrom, whose spec.version the test changes first to
// a version whose image does not exist, then back to versionChangeFrom, and then to versionChangeTo. It reads the
// ControlPlane object, the version in the workload cluster, and the Pods of the three components over and over during
// the whole test, and checks every sample, while the probe of UPG-022 runs and a Namespace and a Pod are created in
// the workload cluster every ten seconds. It also logs its time, the memory that the Pods of the cluster request, and
// the size of the images and the volumes that it adds, which decided where it runs (D5 of #716).

const (
	// versionChangeFrom is the version that the control plane is created at: a patch version of the minor version
	// before versionChangeTo.
	versionChangeFrom = "v1.36.8"
	// versionChangeMissing is a version that CP-263 accepts from versionChangeFrom, whose images do not exist.
	versionChangeMissing = "v1.37.99"
	// versionChangeTo is the version that the control plane is changed to in the end.
	versionChangeTo = controlPlaneVersion
	// versionChangeEtcdReplicas is the number of members of the etcd cluster of the test.
	versionChangeEtcdReplicas = 1
	// versionChangeWithin is the time within which CP-273 says that a change is complete.
	versionChangeWithin = 10 * time.Minute
	// versionChangeHeld is how long the test watches the control plane once the image of versionChangeMissing failed
	// to be pulled: longer than the minute within which CP-265 says that the operator would begin the next part.
	versionChangeHeld = 90 * time.Second
	// versionChangeActivityInterval is the time between two Namespaces, and two Pods, of CP-270.
	versionChangeActivityInterval = 10 * time.Second
	// versionChangeNamespace is the namespace of the workload cluster that the Pods of CP-270 are created in, and the
	// prefix of the Namespaces of CP-270.
	versionChangeNamespace = "e2e-cp270"
	// versionChangeMeasureEvery is how many samples the test takes between two readings of the memory requests.
	versionChangeMeasureEvery = 10
)

// versionChangeImages are the repositories of the images of the components, by the value of controlPlaneComponentLabel.
var versionChangeImages = map[string]string{
	"apiserver":          "registry.k8s.io/kube-apiserver",
	"controller-manager": "registry.k8s.io/kube-controller-manager",
	"scheduler":          "registry.k8s.io/kube-scheduler",
}

// versionChangeReasons are the reasons of the condition VersionUpToDate during a change that raises the version, in
// the order of CP-264 and CP-267.
var versionChangeReasons = []string{
	"UpdatingAPIServer", "UpdatingControllerManagerAndScheduler", "UpdatingWorkloadCluster", "UpToDate",
}

// kubernetesVersion is a version of the form vMAJOR.MINOR.PATCH.
type kubernetesVersion [3]int

// parseKubernetesVersion parses a version of the form vMAJOR.MINOR.PATCH.
func parseKubernetesVersion(s string) (kubernetesVersion, bool) {
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if !strings.HasPrefix(s, "v") || len(parts) != 3 {
		return kubernetesVersion{}, false
	}
	var v kubernetesVersion
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return kubernetesVersion{}, false
		}
		v[i] = n
	}
	return v, true
}

// higher reports whether the version a is higher than the version b. Both must have the form vMAJOR.MINOR.PATCH.
func higher(t *testing.T, a, b string) bool {
	t.Helper()
	x, okA := parseKubernetesVersion(a)
	y, okB := parseKubernetesVersion(b)
	if !okA || !okB {
		t.Fatalf("the versions %q and %q cannot be compared", a, b)
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// versionedPod is a Pod of a component of the control plane, with the version that it runs: the tag of the image of
// the component.
type versionedPod struct {
	componentPod
	Version string
	// Waiting is the reason for which the container of the component is waiting, such as ImagePullBackOff.
	Waiting string
	// Phase is the phase of the Pod, such as Running, or Succeeded or Failed once its containers have ended.
	Phase string
}

// versionedPods lists the Pods of the three components of the control plane of the test in one request, so that the
// list is the state of one moment.
func versionedPods(t *testing.T) []versionedPod {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				Labels            map[string]string `json:"labels"`
				DeletionTimestamp string            `json:"deletionTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				Phase      string `json:"phase"`
				PodIP      string `json:"podIP"`
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
				ContainerStatuses []struct {
					Name  string `json:"name"`
					State struct {
						Waiting struct {
							Reason string `json:"reason"`
						} `json:"waiting"`
					} `json:"state"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-l",
		controlPlaneInstanceLabel+"="+controlPlaneName, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	var pods []versionedPod
	for _, item := range list.Items {
		p := versionedPod{componentPod: componentPod{
			Name:      item.Metadata.Name,
			Component: item.Metadata.Labels[controlPlaneComponentLabel],
			Address:   item.Status.PodIP,
			Running:   item.Status.Phase == "Running",
			Deleting:  item.Metadata.DeletionTimestamp != "",
		}, Phase: item.Status.Phase}
		for _, c := range item.Status.Conditions {
			if c.Type == "Ready" {
				p.Ready = c.Status == "True"
			}
		}
		repository, ok := versionChangeImages[p.Component]
		if !ok {
			t.Fatalf("the Pod %s has the component %q, which the test does not know", p.Name, p.Component)
		}
		var container string
		for _, c := range item.Spec.Containers {
			if tag, found := strings.CutPrefix(c.Image, repository+":"); found {
				p.Version, container = tag, c.Name
			}
		}
		if p.Version == "" {
			t.Fatalf("the Pod %s has no container of the image %s", p.Name, repository)
		}
		for _, c := range item.Status.ContainerStatuses {
			if c.Name == container {
				p.Waiting = c.State.Waiting.Reason
			}
		}
		pods = append(pods, p)
	}
	return pods
}

// versionSample is what the test reads in one round: the ControlPlane object first, then the version in the workload
// cluster, and then the Pods of the components. Each is read after the one before, so that what CP-061 and CP-264 say
// holds between them: status.version is written only after the workload cluster has its version, and the workload
// cluster gets a version only after every replica runs it, and nothing goes back in a change that raises the version.
type versionSample struct {
	at    time.Time
	clock int64

	specVersion   string
	statusVersion string
	available     string
	upToDate      string
	reason        string
	message       string

	// workloadRead is false when the workload cluster could not be read in this round.
	workloadRead bool
	// proxyVersion is the tag of the image of the DaemonSet kube-proxy, and kubeadmVersion is kubernetesVersion of
	// the ConfigMap kubeadm-config.
	proxyVersion   string
	kubeadmVersion string

	pods []versionedPod
}

// readyOf returns the number of Pods of a component that are ready and not being deleted.
func (s versionSample) readyOf(component string) int {
	var n int
	for _, p := range s.pods {
		if p.Component == component && p.Ready && !p.Deleting {
			n++
		}
	}
	return n
}

// counts reports whether a Pod counts for the order of CP-264 and for CP-061: a Pod of the API server until it is gone,
// also while it is stopping, and one of the controller manager or the scheduler until it is asked to stop. A Pod whose
// containers have ended, in the phase Succeeded or Failed, runs no version any more, as the Terms define runs, so it
// does not count either, although its object is still listed for a moment.
func (p versionedPod) counts() bool {
	if p.Phase == "Succeeded" || p.Phase == "Failed" {
		return false
	}
	return p.Component == "apiserver" || !p.Deleting
}

// counting returns the Pods of the sample that count, as versionedPod.counts says.
func (s versionSample) counting() []versionedPod {
	var pods []versionedPod
	for _, p := range s.pods {
		if p.counts() {
			pods = append(pods, p)
		}
	}
	return pods
}

// countingOf returns the Pods of the components that count, as versionedPod.counts says.
func (s versionSample) countingOf(components ...string) []versionedPod {
	var pods []versionedPod
	for _, p := range s.counting() {
		if slices.Contains(components, p.Component) {
			pods = append(pods, p)
		}
	}
	return pods
}

// podsOf returns the Pods of the components.
func (s versionSample) podsOf(components ...string) []versionedPod {
	var pods []versionedPod
	for _, p := range s.pods {
		if slices.Contains(components, p.Component) {
			pods = append(pods, p)
		}
	}
	return pods
}

func (s versionSample) String() string {
	var pods []string
	for _, p := range s.pods {
		pods = append(pods, fmt.Sprintf("%s(%s %s ready=%t deleting=%t%s)", p.Name, p.Version, p.Phase, p.Ready,
			p.Deleting, map[bool]string{true: " " + p.Waiting, false: ""}[p.Waiting != ""]))
	}
	return fmt.Sprintf("%s: spec.version %s, status.version %q, Available %s, VersionUpToDate %s (%s: %s), "+
		"workload kube-proxy %q kubeadm-config %q (read %t), Pods %s",
		s.at.Format(time.RFC3339), s.specVersion, s.statusVersion, s.available, s.upToDate, s.reason, s.message,
		s.proxyVersion, s.kubeadmVersion, s.workloadRead, strings.Join(pods, " "))
}

// versionMonitor takes the samples of the test and checks every one of them.
type versionMonitor struct {
	admin  clientPod
	offset int64

	// samples are all the samples taken so far.
	samples []versionSample
	// mismatches is the number of samples in a row in which the DaemonSet kube-proxy and the ConfigMap
	// kubeadm-config named different versions.
	mismatches int
	// reported is true once status.version has been set, and raised once it has been versionChangeTo.
	reported bool
	raised   bool
	// peakMemory is the most memory that the Pods of the management cluster requested in one reading, with the
	// sample it was read with.
	peakMemory   resource.Quantity
	peakMemoryAt string
}

// sample takes one sample and checks it.
func (m *versionMonitor) sample(t *testing.T) versionSample {
	t.Helper()
	s := versionSample{at: time.Now()}
	s.clock = s.at.Unix() + m.offset

	var object struct {
		Spec struct {
			Version string `json:"version"`
		} `json:"spec"`
		Status controlPlaneStatus `json:"status"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "controlplane", controlPlaneName, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		t.Fatalf("the ControlPlane object %s cannot be read: %v\n%s", controlPlaneName, err, raw)
	}
	s.specVersion, s.statusVersion = object.Spec.Version, object.Status.Version
	s.available, _ = object.Status.condition("Available")
	for _, c := range object.Status.Conditions {
		if c.Type == "VersionUpToDate" {
			s.upToDate, s.reason, s.message = c.Status, c.Reason, c.Message
		}
	}

	out, err := m.admin.run(`kubectl -n kube-system get daemonset kube-proxy \
  -o jsonpath='{.spec.template.spec.containers[?(@.name=="kube-proxy")].image}'
echo
kubectl -n kube-system get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}' \
  | sed -n 's/^kubernetesVersion: *//p' | tr -d "\"'"`)
	if lines := strings.Split(strings.TrimSpace(out), "\n"); err == nil && len(lines) == 2 {
		s.workloadRead = true
		_, s.proxyVersion, _ = strings.Cut(strings.TrimSpace(lines[0]), "registry.k8s.io/kube-proxy:")
		s.kubeadmVersion = strings.TrimSpace(lines[1])
	} else {
		// The probe of UPG-022 is what shows that the API server answers; a sample without the workload cluster
		// is only checked for the rest.
		t.Logf("the version in the workload cluster could not be read: %v\n%s", err, out)
	}

	s.pods = versionedPods(t)
	m.check(t, s)
	m.samples = append(m.samples, s)
	if len(m.samples)%versionChangeMeasureEvery == 1 {
		m.measureMemory(t, s)
	}
	return s
}

// check checks what holds in every sample of the test.
func (m *versionMonitor) check(t *testing.T, s versionSample) {
	t.Helper()
	// [CP-264] No replica of the controller manager or of the scheduler runs a higher version than a replica of the
	// API server, and the version in the workload cluster is not higher than that of any replica. Only the replicas
	// that count are compared.
	for _, p := range s.countingOf("controller-manager", "scheduler") {
		for _, a := range s.countingOf("apiserver") {
			if higher(t, p.Version, a.Version) {
				t.Errorf("[CP-264] the Pod %s runs %s, higher than the Pod %s of the API server, which runs %s: %v",
					p.Name, p.Version, a.Name, a.Version, s)
			}
		}
	}
	if s.workloadRead {
		for _, p := range s.counting() {
			if higher(t, s.proxyVersion, p.Version) || higher(t, s.kubeadmVersion, p.Version) {
				t.Errorf("[CP-264] the version in the workload cluster is higher than %s, which the Pod %s runs: %v",
					p.Version, p.Name, s)
			}
		}
		// [CP-266] The DaemonSet and the ConfigMap name the same version. They are read one after the other, so a
		// sample may fall between the two writes of one pass of the operator; two samples in a row may not.
		if s.proxyVersion != s.kubeadmVersion {
			m.mismatches++
			if m.mismatches == 2 {
				t.Errorf("[CP-266] the DaemonSet kube-proxy and the ConfigMap kubeadm-config name different "+
					"versions in two samples in a row: %v", s)
			}
		} else {
			m.mismatches = 0
		}
	}

	// [CP-061] status.version is versionChangeFrom until it is versionChangeTo, and once it is, every replica that
	// counts runs versionChangeTo and the workload cluster names it.
	switch s.statusVersion {
	case "":
		if m.reported {
			t.Errorf("[CP-061] status.version was removed: %v", s)
		}
	case versionChangeFrom:
		m.reported = true
		if m.raised {
			t.Errorf("[CP-061] status.version went back to %s: %v", versionChangeFrom, s)
		}
	case versionChangeTo:
		m.reported, m.raised = true, true
		for _, p := range s.counting() {
			if p.Version != versionChangeTo {
				t.Errorf("[CP-061] status.version is %s while the Pod %s runs %s: %v", versionChangeTo, p.Name,
					p.Version, s)
			}
		}
		if s.workloadRead && (s.proxyVersion != versionChangeTo || s.kubeadmVersion != versionChangeTo) {
			t.Errorf("[CP-061] status.version is %s while the workload cluster names another version: %v",
				versionChangeTo, s)
		}
	default:
		t.Errorf("[CP-061] status.version is %q, want %s or %s: %v", s.statusVersion, versionChangeFrom,
			versionChangeTo, s)
	}

	// [CP-269] [CP-270] The control plane stays available, and every component keeps spec.replicas ready replicas
	// that are not being stopped, as UPG-021 says.
	if s.available != "True" {
		t.Errorf("[CP-270] the condition Available is %q: %v", s.available, s)
	}
	for _, component := range controlPlaneComponents {
		if n := s.readyOf(component); n < controlPlaneReplicas {
			t.Errorf("[CP-270] only %d Pods of the %s are ready and not being deleted, want at least %d: %v", n,
				component, controlPlaneReplicas, s)
		}
	}
}

// measureMemory reads the memory that the Pods of the management cluster that are not done request, and keeps the
// highest reading.
func (m *versionMonitor) measureMemory(t *testing.T, s versionSample) {
	t.Helper()
	total, err := requestedMemory()
	if err != nil {
		t.Logf("the memory requests could not be read: %v", err)
		return
	}
	if total.Cmp(m.peakMemory) > 0 {
		m.peakMemory, m.peakMemoryAt = total, s.String()
	}
}

// requestedMemory sums the memory requests of the Pods of every namespace of the management cluster that are not done,
// with their overhead.
func requestedMemory() (resource.Quantity, error) {
	var list struct {
		Items []struct {
			Spec struct {
				Containers []struct {
					Resources struct {
						Requests map[string]resource.Quantity `json:"requests"`
					} `json:"resources"`
				} `json:"containers"`
				Overhead map[string]resource.Quantity `json:"overhead"`
			} `json:"spec"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	raw, err := output(kubectl("get", "pods", "--all-namespaces", "-o", "json"))
	if err != nil {
		return resource.Quantity{}, err
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return resource.Quantity{}, err
	}
	var total resource.Quantity
	for _, item := range list.Items {
		if item.Status.Phase == "Succeeded" || item.Status.Phase == "Failed" {
			continue
		}
		for _, c := range item.Spec.Containers {
			if q, ok := c.Resources.Requests["memory"]; ok {
				total.Add(q)
			}
		}
		if q, ok := item.Spec.Overhead["memory"]; ok {
			total.Add(q)
		}
	}
	return total, nil
}

// until takes samples until done holds for one, and fails the test when none does within the time. check is called
// with every sample before done, for what holds only in a part of the test.
func (m *versionMonitor) until(t *testing.T, what string, within time.Duration, check func(versionSample),
	done func(versionSample) bool) versionSample {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		s := m.sample(t)
		if check != nil {
			check(s)
		}
		if done(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %v: %v", what, within, s)
		}
		time.Sleep(time.Second)
	}
}

// probeStates are the samples as the states of the Pods that verifyRollProbe reports a failed request with.
func (m *versionMonitor) probeStates() []podState {
	var states []podState
	for _, s := range m.samples {
		var pods []componentPod
		for _, p := range s.pods {
			pods = append(pods, p.componentPod)
		}
		states = append(states, podState{at: s.clock, pods: pods})
	}
	return states
}

// setVersion changes spec.version of the ControlPlane object of the test.
func setVersion(t *testing.T, version string) {
	t.Helper()
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "controlplane", controlPlaneName, "--type=merge",
		"-p", fmt.Sprintf(`{"spec": {"version": %q}}`, version)))
}

// activity creates a Namespace and a Pod in the workload cluster every versionChangeActivityInterval, for CP-270.
type activity struct {
	admin clientPod
	stop  chan struct{}
	done  chan struct{}

	mu     sync.Mutex
	n      int
	last   time.Time
	failed []string
}

// startActivity creates the namespace of the Pods and starts the loop.
func startActivity(t *testing.T, admin clientPod) *activity {
	t.Helper()
	runWorkload(t, admin, "kubectl create namespace "+versionChangeNamespace)
	// The API server refuses a Pod until the ServiceAccount of its namespace exists.
	waitForWorkloadObject(t, admin, controlPlaneWithin+10*time.Second, "-n", versionChangeNamespace,
		"serviceaccount default")
	a := &activity{admin: admin, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(a.done)
		ticker := time.NewTicker(versionChangeActivityInterval)
		defer ticker.Stop()
		for {
			a.create()
			select {
			case <-a.stop:
				return
			case <-ticker.C:
			}
		}
	}()
	t.Cleanup(a.end)
	return a
}

// create creates the next Namespace and Pod, and records what failed.
func (a *activity) create() {
	a.mu.Lock()
	a.n++
	n := a.n
	a.mu.Unlock()
	var failed []string
	if out, err := a.admin.run(fmt.Sprintf("kubectl create namespace %s-%d", versionChangeNamespace, n)); err != nil {
		failed = append(failed, fmt.Sprintf("the Namespace %s-%d could not be created: %v\n%s",
			versionChangeNamespace, n, err, out))
	}
	if out, err := a.admin.run(fmt.Sprintf("kubectl -n %s run pod-%d --restart=Never --image=%s",
		versionChangeNamespace, n, controlPlaneWorkloadImage)); err != nil {
		failed = append(failed, fmt.Sprintf("the Pod pod-%d could not be created: %v\n%s", n, err, out))
	}
	a.mu.Lock()
	a.last = time.Now()
	a.failed = append(a.failed, failed...)
	a.mu.Unlock()
}

// end stops the loop and waits for it.
func (a *activity) end() {
	select {
	case <-a.stop:
	default:
		close(a.stop)
	}
	<-a.done
}

// verify stops the loop, waits until the last Namespace and Pod have had a minute, and checks CP-040 and CP-041 for
// every one of them: a Namespace has its ServiceAccount default, and a Pod has the condition PodScheduled with the
// reason Unschedulable, since the workload cluster has no node, within one minute after it was created.
func (a *activity) verify(t *testing.T) {
	t.Helper()
	a.end()
	for _, f := range a.failed {
		t.Errorf("[CP-270] %s", f)
	}
	time.Sleep(time.Until(a.last.Add(controlPlaneWithin + 10*time.Second)))

	type object struct {
		Metadata struct {
			Name              string    `json:"name"`
			Namespace         string    `json:"namespace"`
			CreationTimestamp time.Time `json:"creationTimestamp"`
		} `json:"metadata"`
		Status struct {
			Conditions []struct {
				Type               string    `json:"type"`
				Status             string    `json:"status"`
				Reason             string    `json:"reason"`
				LastTransitionTime time.Time `json:"lastTransitionTime"`
			} `json:"conditions"`
		} `json:"status"`
	}
	read := func(args string) []object {
		var list struct {
			Items []object `json:"items"`
		}
		raw := runWorkload(t, a.admin, "kubectl get "+args+" -o json")
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatalf("kubectl get %s cannot be read: %v", args, err)
		}
		return list.Items
	}
	// The creation times have whole seconds, so one second more is allowed.
	limit := controlPlaneWithin + time.Second

	accounts := map[string]time.Time{}
	for _, sa := range read("serviceaccounts --all-namespaces --field-selector metadata.name=default") {
		accounts[sa.Metadata.Namespace] = sa.Metadata.CreationTimestamp
	}
	var namespaces, pods int
	for _, ns := range read("namespaces") {
		if !strings.HasPrefix(ns.Metadata.Name, versionChangeNamespace+"-") {
			continue
		}
		namespaces++
		created, ok := accounts[ns.Metadata.Name]
		if !ok {
			t.Errorf("[CP-270] the Namespace %s has no ServiceAccount default", ns.Metadata.Name)
		} else if after := created.Sub(ns.Metadata.CreationTimestamp); after > limit {
			t.Errorf("[CP-270] the Namespace %s got its ServiceAccount default %v after it was created",
				ns.Metadata.Name, after)
		}
	}
	for _, pod := range read("pods -n " + versionChangeNamespace) {
		pods++
		var scheduled bool
		for _, c := range pod.Status.Conditions {
			if c.Type != "PodScheduled" {
				continue
			}
			scheduled = true
			if c.Status != "False" || c.Reason != "Unschedulable" {
				t.Errorf("[CP-270] the Pod %s has the condition PodScheduled %s with the reason %q, want False and "+
					"Unschedulable", pod.Metadata.Name, c.Status, c.Reason)
			} else if after := c.LastTransitionTime.Sub(pod.Metadata.CreationTimestamp); after > limit {
				t.Errorf("[CP-270] the Pod %s became Unschedulable %v after it was created", pod.Metadata.Name,
					after)
			}
		}
		if !scheduled {
			t.Errorf("[CP-270] the Pod %s has no condition PodScheduled", pod.Metadata.Name)
		}
	}
	t.Logf("%d Namespaces and %d Pods were created in the workload cluster during the changes", namespaces, pods)
	if namespaces != a.n || pods != a.n {
		t.Errorf("[CP-270] the workload cluster has %d Namespaces and %d Pods of the test, want %d of each",
			namespaces, pods, a.n)
	}
}

// versionSnapshot is what CP-270 and CP-266 say a change of the version does not change, and what CP-271 says a
// change back leaves as it was.
type versionSnapshot struct {
	// secrets are the data of the Secrets of the control plane in the management cluster, by name.
	secrets map[string]string
	// service is the specification of the Service of the endpoint.
	service string
	// deployments are the specifications of the Deployments of the components, by name.
	deployments map[string]string
	// pods are the names of the Pods of the components.
	pods []string
	// addons are the add-on objects of the workload cluster other than the DaemonSet kube-proxy, without their
	// status and the metadata that the API server keeps, by name.
	addons map[string]string
	// proxy is the specification of the DaemonSet kube-proxy.
	proxy string
}

// snapshot reads a versionSnapshot.
func snapshot(t *testing.T, admin clientPod) versionSnapshot {
	t.Helper()
	s := versionSnapshot{secrets: map[string]string{}, deployments: map[string]string{}, addons: map[string]string{}}

	var secrets struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Type string            `json:"type"`
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secrets", "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &secrets); err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets.Items {
		name := secret.Metadata.Name
		if !strings.HasPrefix(name, controlPlaneName+"-") || strings.HasPrefix(name, controlPlaneEtcd) {
			continue
		}
		data, err := json.Marshal(secret)
		if err != nil {
			t.Fatal(err)
		}
		s.secrets[name] = string(data)
	}

	s.service = mustOutput(t, kubectl("-n", etcdNamespace, "get", "service", controlPlaneName+"-apiserver",
		"-o", "jsonpath={.spec}"))
	for _, component := range controlPlaneComponents {
		name := controlPlaneName + "-" + component
		s.deployments[name] = mustOutput(t, kubectl("-n", etcdNamespace, "get", "deployment", name,
			"-o", "jsonpath={.spec}"))
	}
	for _, p := range versionedPods(t) {
		s.pods = append(s.pods, p.Name)
	}
	slices.Sort(s.pods)

	var commands []string
	for _, object := range slices.Concat(addonObjects, ciliumObjects, tunnelObjects) {
		commands = append(commands, "kubectl get "+strings.Join(workloadObjectArgs(object), " ")+" -o json")
	}
	decoder := json.NewDecoder(strings.NewReader(runWorkload(t, admin, strings.Join(commands, "\n"))))
	for decoder.More() {
		var object map[string]any
		if err := decoder.Decode(&object); err != nil {
			t.Fatalf("the add-on objects of the workload cluster cannot be read: %v", err)
		}
		metadata, _ := object["metadata"].(map[string]any)
		name := fmt.Sprintf("%s %v/%v", object["kind"], metadata["namespace"], metadata["name"])
		delete(object, "status")
		object["metadata"] = map[string]any{
			"labels": metadata["labels"], "annotations": metadata["annotations"], "generation": metadata["generation"],
		}
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if name == "DaemonSet kube-system/kube-proxy" {
			spec, err := json.Marshal(object["spec"])
			if err != nil {
				t.Fatal(err)
			}
			s.proxy = string(spec)
			continue
		}
		s.addons[name] = string(data)
	}
	if len(s.addons) != len(addonObjects)+len(ciliumObjects)+len(tunnelObjects)-1 {
		t.Fatalf("%d add-on objects were read from the workload cluster, want %d", len(s.addons)+1,
			len(addonObjects)+len(ciliumObjects)+len(tunnelObjects))
	}
	return s
}

// withoutVersions replaces the versions of the test in a specification, so that two specifications compare equal
// when they differ in the version only.
func withoutVersions(spec string) string {
	for _, version := range []string{versionChangeFrom, versionChangeMissing, versionChangeTo} {
		spec = strings.ReplaceAll(spec, ":"+version+`"`, `:<version>"`)
	}
	return spec
}

// compareSnapshots reports every difference between two snapshots, except the Pods. With versions set, the
// specifications of the Deployments and of the DaemonSet kube-proxy are compared without the versions of the test.
func compareSnapshots(t *testing.T, requirement string, before, after versionSnapshot, versions bool) {
	t.Helper()
	for name, data := range before.secrets {
		if data != after.secrets[name] {
			t.Errorf("[%s] the Secret %s changed", requirement, name)
		}
	}
	for name := range after.secrets {
		if _, ok := before.secrets[name]; !ok {
			t.Errorf("[%s] the Secret %s appeared", requirement, name)
		}
	}
	if before.service != after.service {
		t.Errorf("[%s] the Service of the endpoint changed from %s to %s", requirement, before.service,
			after.service)
	}
	normalize := func(spec string) string { return spec }
	if versions {
		normalize = withoutVersions
	}
	for name, spec := range before.deployments {
		if normalize(spec) != normalize(after.deployments[name]) {
			t.Errorf("[%s] the Deployment %s changed in more than the version:\nbefore: %s\nafter:  %s", requirement,
				name, spec, after.deployments[name])
		}
	}
	if normalize(before.proxy) != normalize(after.proxy) {
		t.Errorf("[CP-266] the DaemonSet kube-proxy changed in more than the version:\nbefore: %s\nafter:  %s",
			before.proxy, after.proxy)
	}
	for name, object := range before.addons {
		if object != after.addons[name] {
			t.Errorf("[CP-266] the add-on object %s changed:\nbefore: %s\nafter:  %s", name, object,
				after.addons[name])
		}
	}
}

// waitForVersionUpToDate waits until status.version is version and the condition VersionUpToDate is True with the
// reason UpToDate.
func (m *versionMonitor) waitForVersionUpToDate(t *testing.T, version string, within time.Duration,
	check func(versionSample)) versionSample {
	t.Helper()
	return m.until(t, fmt.Sprintf("status.version %s with VersionUpToDate True", version), within, check,
		func(s versionSample) bool {
			return s.statusVersion == version && s.upToDate == "True" && s.reason == "UpToDate"
		})
}

// settledAt reports whether every component has spec.replicas Pods, all of version and ready.
func settledAt(s versionSample, version string) bool {
	if len(s.pods) != controlPlaneReplicas*len(controlPlaneComponents) {
		return false
	}
	for _, p := range s.pods {
		if p.Version != version || !p.Ready || p.Deleting {
			return false
		}
	}
	return true
}

// logImages logs the images of the components and of kube-proxy that the nodes of the management cluster report, with
// their sizes. A node reports at most 50 images, the largest first.
func logImages(t *testing.T, when string) {
	t.Helper()
	var nodes struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Images []struct {
					Names     []string `json:"names"`
					SizeBytes int64    `json:"sizeBytes"`
				} `json:"images"`
				Allocatable map[string]string `json:"allocatable"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("get", "nodes", "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &nodes); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes.Items {
		var total, versioned int64
		var names []string
		for _, image := range node.Status.Images {
			total += image.SizeBytes
			for _, name := range image.Names {
				if strings.Contains(name, ":"+versionChangeFrom) || strings.Contains(name, ":"+versionChangeTo) {
					versioned += image.SizeBytes
					names = append(names, fmt.Sprintf("%s (%d MB)", name, image.SizeBytes/1000000))
					break
				}
			}
		}
		t.Logf("%s: the node %s (allocatable memory %s) reports %d images of %d MB; those of %s and %s are %d MB: %s",
			when, node.Metadata.Name, node.Status.Allocatable["memory"], len(node.Status.Images), total/1000000,
			versionChangeFrom, versionChangeTo, versioned/1000000, strings.Join(names, ", "))
	}
}

// TestControlPlaneVersionChange verifies the change of the Kubernetes version of a control plane end to end: CP-061,
// CP-264 to CP-266, and CP-269 to CP-273, as the plan of docs/specs/controlplane says. It runs in the shard
// controlplane-version on every pull request, as the owner decided (D5 of #716).
func TestControlPlaneVersionChange(t *testing.T) {
	started := time.Now()
	logImages(t, "before the test")
	startControlPlaneAt(t, versionChangeEtcdReplicas, "Cilium", versionChangeFrom)
	waitUntilSettled(t, controlPlaneEtcd, versionChangeEtcdReplicas)
	waitUntilAvailable(t, controlPlaneAvailableTimeout)
	admin := startAdminClient(t)
	waitForWorkloadObject(t, admin, time.Minute, "-n", "kube-system", "daemonset", "kube-proxy")
	waitForWorkloadObject(t, admin, time.Minute, "-n", "kube-system", "configmap", "kubeadm-config")
	m := &versionMonitor{admin: admin, offset: podClock(t, admin) - time.Now().Unix()}
	m.waitForVersionUpToDate(t, versionChangeFrom, time.Minute, nil)
	m.until(t, "every replica to run "+versionChangeFrom, controlPlaneReplaceTimeout, nil,
		func(s versionSample) bool { return settledAt(s, versionChangeFrom) })
	before := snapshot(t, admin)
	t.Logf("the control plane is available at %s after %v", versionChangeFrom, time.Since(started).Round(time.Second))

	probe := startRollProbe(t, admin)
	activity := startActivity(t, admin)
	began := m.sample(t).clock

	t.Run("[CP-264] [CP-265] [CP-269] [CP-061] a version whose image does not exist holds every part back, and "+
		"nothing that works is taken away", func(t *testing.T) {
		setVersion(t, versionChangeMissing)
		changed := time.Now()
		// While the replica of the missing version does not start, the controller manager, the scheduler, the
		// workload cluster, and status.version keep their version, and the condition says that the change is at the
		// API server once it has shown the change (CP-267: within one minute).
		held := func(s versionSample) {
			for _, p := range s.podsOf("controller-manager", "scheduler") {
				if p.Version != versionChangeFrom {
					t.Errorf("[CP-269] the Pod %s runs %s: %v", p.Name, p.Version, s)
				}
			}
			for _, p := range s.podsOf("apiserver") {
				if p.Version == versionChangeMissing && p.Ready {
					t.Errorf("[CP-269] the Pod %s of %s is ready: %v", p.Name, versionChangeMissing, s)
				}
			}
			if s.workloadRead && (s.proxyVersion != versionChangeFrom || s.kubeadmVersion != versionChangeFrom) {
				t.Errorf("[CP-269] the workload cluster does not name %s: %v", versionChangeFrom, s)
			}
			if s.statusVersion != versionChangeFrom {
				t.Errorf("[CP-269] status.version is %q: %v", s.statusVersion, s)
			}
			if s.at.Sub(changed) > time.Minute && (s.upToDate != "False" || s.reason != "UpdatingAPIServer") {
				t.Errorf("[CP-267] the condition VersionUpToDate is %s (%s), want False (UpdatingAPIServer): %v",
					s.upToDate, s.reason, s)
			}
		}
		// [CP-265] The operator begins to change the API server within one minute.
		m.until(t, "a replica of the API server of "+versionChangeMissing, time.Minute+10*time.Second, held,
			func(s versionSample) bool {
				for _, p := range s.podsOf("apiserver") {
					if p.Version == versionChangeMissing {
						return true
					}
				}
				return false
			})
		s := m.until(t, "the image of "+versionChangeMissing+" to fail to be pulled", 3*time.Minute, held,
			func(s versionSample) bool {
				for _, p := range s.podsOf("apiserver") {
					if p.Version == versionChangeMissing && (p.Waiting == "ErrImagePull" ||
						p.Waiting == "ImagePullBackOff") {
						return true
					}
				}
				return false
			})
		t.Logf("the image of %s failed to be pulled %v after the change", versionChangeMissing,
			s.at.Sub(changed).Round(time.Second))
		watchedUntil := s.at.Add(versionChangeHeld)
		m.until(t, "the time the test watches the held change", versionChangeHeld+time.Minute, held,
			func(s versionSample) bool { return s.at.After(watchedUntil) })
	})

	t.Run("[CP-271] changing the version back while no replica of the new API server is ready leaves the control "+
		"plane as it was before the change", func(t *testing.T) {
		setVersion(t, versionChangeFrom)
		changed := time.Now()
		m.waitForVersionUpToDate(t, versionChangeFrom, controlPlaneReplaceTimeout, nil)
		s := m.until(t, "no replica of "+versionChangeMissing+" to be left", controlPlaneReplaceTimeout, nil,
			func(s versionSample) bool { return settledAt(s, versionChangeFrom) })
		t.Logf("the control plane is at %s again %v after the change back", versionChangeFrom,
			s.at.Sub(changed).Round(time.Second))
		back := snapshot(t, admin)
		if !slices.Equal(before.pods, back.pods) {
			t.Errorf("[CP-271] the Pods of the components were %v before the change, and are %v after the change "+
				"back", before.pods, back.pods)
		}
		compareSnapshots(t, "CP-271", before, back, false)
	})

	t.Run("[CP-264] [CP-265] [CP-266] [CP-061] [CP-273] a change to the next minor version raises the parts in "+
		"order, and is complete within ten minutes", func(t *testing.T) {
		setVersion(t, versionChangeTo)
		changed := time.Now()
		reason := 0
		ordered := func(s versionSample) {
			if s.at.Sub(changed) < time.Minute && s.reason == "UpToDate" && s.statusVersion == versionChangeFrom {
				// CP-267 allows a minute to show the change.
				return
			}
			i := slices.Index(versionChangeReasons, s.reason)
			switch {
			case s.upToDate == "True" && s.reason == "UpToDate" && s.statusVersion != versionChangeTo:
				t.Errorf("[CP-267] the condition VersionUpToDate is True before status.version is %s: %v",
					versionChangeTo, s)
			case i < 0:
				t.Errorf("[CP-267] the condition VersionUpToDate has the reason %q during the change: %v", s.reason,
					s)
			case i < reason:
				t.Errorf("[CP-267] the condition VersionUpToDate went back from %s to %s: %v",
					versionChangeReasons[reason], s.reason, s)
			default:
				reason = i
			}
		}
		s := m.waitForVersionUpToDate(t, versionChangeTo, versionChangeWithin, ordered)
		took := s.at.Sub(changed)
		t.Logf("[CP-273] the change from %s to %s was complete %v after it was made", versionChangeFrom,
			versionChangeTo, took.Round(time.Second))
		s = m.until(t, "every replica to run "+versionChangeTo, controlPlaneReplaceTimeout, nil,
			func(s versionSample) bool { return settledAt(s, versionChangeTo) })
		if !s.workloadRead || s.proxyVersion != versionChangeTo || s.kubeadmVersion != versionChangeTo {
			t.Errorf("[CP-266] the workload cluster does not name %s after the change: %v", versionChangeTo, s)
		}
		var version struct {
			ServerVersion struct {
				GitVersion string `json:"gitVersion"`
			} `json:"serverVersion"`
		}
		raw := runWorkload(t, admin, "kubectl version -o json")
		if err := json.Unmarshal([]byte(raw), &version); err != nil {
			t.Fatalf("the version of the API server cannot be read: %v\n%s", err, raw)
		}
		if version.ServerVersion.GitVersion != versionChangeTo {
			t.Errorf("[CP-030] the API server answers with %q after the change, want %s",
				version.ServerVersion.GitVersion, versionChangeTo)
		}
	})

	t.Run("[CP-270] the control plane served, its controllers worked, and its endpoint, Secrets, and settings did not "+
		"change during the changes", func(t *testing.T) {
		ended := m.sample(t).clock
		verifyRollProbe(t, probe, began, ended, m.probeStates())
		probe.stop()
		activity.verify(t)
		compareSnapshots(t, "CP-270", before, snapshot(t, admin), true)
	})

	logImages(t, "after the test")
	if out, err := output(kubectl("-n", etcdNamespace, "get", "persistentvolumeclaims", "-o",
		"custom-columns=NAME:.metadata.name,REQUEST:.spec.resources.requests.storage")); err == nil {
		t.Logf("the volumes of the test:\n%s", out)
	}
	t.Logf("the Pods of the management cluster requested %s of memory at most, with %v", m.peakMemory.String(),
		m.peakMemoryAt)
	t.Logf("the test took %v until the control plane is deleted, with %d samples",
		time.Since(started).Round(time.Second), len(m.samples))
}
