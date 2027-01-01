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

// This file holds TestClusterUpgrade (issue #743), the end-to-end test of an upgrade of a Cluster object by one
// Kubernetes minor version with one change: UPG-060, UPG-062 to UPG-066, and UPG-068 of docs/specs/upgrade/spec.md,
// with NP-141 and NP-143 of docs/specs/nodepool/spec.md and CLUSTER-176 of docs/specs/cluster/spec.md, followed by the
// smoke subset of the conformance tests. The checks of the samples are in test/e2e/clusterupgrade.
package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kkohtaka/kubernetesimal/test/e2e/clusterupgrade"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// clusterUpgradeName is the Cluster object of the test, and so its Etcd and its ControlPlane object. It differs
	// from the objects of the other tests, so that 'make e2e-local', which runs every group on one cluster, never
	// mixes them.
	clusterUpgradeName = "cluster-upgrade"
	// clusterUpgradePool is the NodePool object of the entry workers of the sample, which the test upgrades.
	clusterUpgradePool = clusterUpgradeName + "-workers"
	// clusterUpgradePreviousEntry is the entry of spec.nodePools that the test adds once the upgrade is complete, with
	// the node image of the minor version before (UPG-066, NP-143), and clusterUpgradePreviousPool its NodePool object.
	clusterUpgradePreviousEntry = "previous"
	clusterUpgradePreviousPool  = clusterUpgradeName + "-" + clusterUpgradePreviousEntry
	// previousNodeImageDockerfile names the node image of the minor version before that of the control plane of the
	// tests, which the cluster starts from.
	previousNodeImageDockerfile = "hack/e2e/node-image-previous/Dockerfile"
	// clusterUpgradeEtcdReplicas is the number of etcd members: one, as TestCluster has, so that the members, the two
	// nodes, and the third node of a replacement fit in 16 GB.
	clusterUpgradeEtcdReplicas = 1
	// clusterUpgradeNamespace is the namespace of the workload cluster with the Deployment of UPG-064.
	clusterUpgradeNamespace = "e2e-cluster-upgrade"
	// clusterUpgradeApp is the Deployment of UPG-064, and of its PodDisruptionBudget, with clusterUpgradeAppReplicas
	// Pods of which the budget keeps clusterUpgradeBudget available, as the plan of upgrades says.
	clusterUpgradeApp         = "web"
	clusterUpgradeAppReplicas = 4
	clusterUpgradeBudget      = 3
	// clusterUpgradeWithin is how long the upgrade may take until it is complete: up to ten minutes for the control
	// plane (CP-273), and then two replacements of a node, each of which boots a virtual machine, joins it, and drains
	// an old node (NP-031). The experiment of #738 took 380 and 604 seconds for the control plane and two nodes.
	clusterUpgradeWithin = 45 * time.Minute
	// clusterUpgradeStays is how long the test watches the node of the minor version before once it has joined the
	// control plane of the new one (UPG-066 says without a time limit).
	clusterUpgradeStays = 3 * time.Minute
	// konnectivityServerImage is the image of the konnectivity servers without its tag: each Pod of the API server
	// runs one next to it (CP-171), and a Kubernetes upgrade keeps its version (UPG-068).
	konnectivityServerImage = "registry.k8s.io/kas-network-proxy/proxy-server"
	// clusterUpgradeMeasureEvery is how many rounds the test takes between two readings of the memory requests.
	clusterUpgradeMeasureEvery = 20
	// clusterUpgradeDiagnostics is the directory under keptOperatorLogs into which a failed run writes every sample.
	clusterUpgradeDiagnostics = "cluster-upgrade"
)

// nodeImageVersion returns the Kubernetes version that a node image of the workflow node-image is of: the tag of the
// image names it before the day of the build, as v1.36.8-20261230.
func nodeImageVersion(t *testing.T, image string) string {
	t.Helper()
	named, _, _ := strings.Cut(image, "@")
	tag := named[strings.LastIndex(named, ":")+1:]
	version, _, _ := strings.Cut(tag, "-")
	if _, _, ok := clusterupgrade.MinorOf(version); !ok {
		t.Fatalf("the node image %s names no Kubernetes version in its tag", image)
	}
	return version
}

// upgradeRound is what the test reads in one round: the Cluster, the ControlPlane, and the NodePool object, then the
// Pods of the control plane and the WorkerNode objects of the pool, and then the workload cluster.
type upgradeRound struct {
	sample            clusterupgrade.Sample
	at                time.Time
	clusterGeneration int64
	// kubernetesVersion, ready, and available are conditions of the Cluster object.
	kubernetesVersion, ready, available objectCondition
	poolReadyReplicas                   int
	poolReady                           objectCondition
	// workerNodes are the WorkerNode objects of the pool, and controlPlane the Pods of the control plane, for the
	// probe of UPG-022.
	workerNodes  []workerNode
	controlPlane []componentPod
}

func (r upgradeRound) String() string {
	var nodes []string
	for _, n := range r.workerNodes {
		nodes = append(nodes, n.Metadata.Name+" "+conditionOf(n.Status.Conditions, "ImageChecked").Reason)
	}
	return fmt.Sprintf("%v; Cluster generation %d, %s, %s, %s; pool %d ready, %s; WorkerNodes %v", r.sample,
		r.clusterGeneration, r.kubernetesVersion, r.ready, r.available, r.poolReadyReplicas, r.poolReady, nodes)
}

// upgradeMonitor reads the cluster round after round.
type upgradeMonitor struct {
	admin clientPod
	// offset is the clock of the admin client minus that of the test, for the probe of UPG-022.
	offset int64
	rounds []upgradeRound
	// waiting is the first round in which a WorkerNode object of the pool waited for the control plane (NP-140).
	waiting string
	// peakMemory is the most memory that the Pods of the management cluster requested in one reading.
	peakMemory   resource.Quantity
	peakMemoryAt string
}

// upgradeWorkloadObjects is a list of Node and Pod objects of the workload cluster, as the test reads them.
type upgradeWorkloadObjects struct {
	Items []struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace         string            `json:"namespace"`
			Name              string            `json:"name"`
			UID               string            `json:"uid"`
			Labels            map[string]string `json:"labels"`
			DeletionTimestamp string            `json:"deletionTimestamp"`
			OwnerReferences   []struct {
				Kind       string `json:"kind"`
				Name       string `json:"name"`
				Controller bool   `json:"controller"`
			} `json:"ownerReferences"`
		} `json:"metadata"`
		Spec struct {
			Unschedulable bool   `json:"unschedulable"`
			NodeName      string `json:"nodeName"`
			Containers    []struct {
				Image string `json:"image"`
			} `json:"containers"`
		} `json:"spec"`
		Status struct {
			Conditions []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
			NodeInfo struct {
				KubeletVersion string `json:"kubeletVersion"`
			} `json:"nodeInfo"`
			ContainerStatuses []struct {
				RestartCount int `json:"restartCount"`
			} `json:"containerStatuses"`
		} `json:"status"`
	} `json:"items"`
}

// parseWorkloadObjects reads the Node and Pod objects of the workload cluster from the output of kubectl get.
func parseWorkloadObjects(raw string) ([]clusterupgrade.Node, []clusterupgrade.Pod, error) {
	var list upgradeWorkloadObjects
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, nil, err
	}
	var nodes []clusterupgrade.Node
	var pods []clusterupgrade.Pod
	for _, item := range list.Items {
		ready := false
		for _, c := range item.Status.Conditions {
			if c.Type == "Ready" {
				ready = c.Status == "True"
			}
		}
		switch item.Kind {
		case "Node":
			nodes = append(nodes, clusterupgrade.Node{Name: item.Metadata.Name,
				Version: item.Status.NodeInfo.KubeletVersion, Ready: ready, Unschedulable: item.Spec.Unschedulable})
		case "Pod":
			p := clusterupgrade.Pod{Namespace: item.Metadata.Namespace, Name: item.Metadata.Name, UID: item.Metadata.UID,
				Node: item.Spec.NodeName, Labels: item.Metadata.Labels, Ready: ready,
				Deleting: item.Metadata.DeletionTimestamp != ""}
			for _, o := range item.Metadata.OwnerReferences {
				if o.Controller {
					p.Owner = o.Kind + "/" + o.Name
				}
			}
			for _, c := range item.Spec.Containers {
				p.Images = append(p.Images, c.Image)
			}
			for _, c := range item.Status.ContainerStatuses {
				p.Restarts += c.RestartCount
			}
			pods = append(pods, p)
		}
	}
	return nodes, pods, nil
}

// round reads one round. The management cluster has to answer; a round in which the workload cluster does not is
// kept without it, and the probe of UPG-022 is what shows whether its API server answers.
func (m *upgradeMonitor) round(t *testing.T) upgradeRound {
	t.Helper()
	r := upgradeRound{at: time.Now()}
	r.sample.At = r.at.Unix()
	r.readObjects(t)
	r.readControlPlanePods(t)
	var workers struct {
		Items []workerNode `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "workernodes", "-l", nodePoolLabel+"="+clusterUpgradePool,
		"-o", "json"))
	if err := json.Unmarshal([]byte(raw), &workers); err != nil {
		t.Fatalf("the WorkerNode objects cannot be read: %v\n%s", err, raw)
	}
	r.workerNodes = workers.Items

	out, err := m.admin.run("kubectl get nodes,pods --all-namespaces -o json")
	if err == nil {
		r.sample.Nodes, r.sample.Pods, err = parseWorkloadObjects(out)
	}
	if err != nil {
		t.Logf("the workload cluster could not be read at %s: %v", timeOf(r.at), err)
		r.sample.Nodes, r.sample.Pods = nil, nil
	} else {
		r.sample.WorkloadRead = true
	}

	for _, n := range r.workerNodes {
		if m.waiting == "" && conditionOf(n.Status.Conditions, "ImageChecked").Reason == "WaitingForControlPlaneVersion" {
			m.waiting = fmt.Sprintf("the WorkerNode object %s waited for the control plane: %v", n.Metadata.Name, r)
		}
	}
	m.rounds = append(m.rounds, r)
	if len(m.rounds)%clusterUpgradeMeasureEvery == 1 {
		if total, err := requestedMemory(); err == nil && total.Cmp(m.peakMemory) > 0 {
			m.peakMemory, m.peakMemoryAt = total, r.String()
		}
	}
	return r
}

// readObjects reads the Cluster, the ControlPlane, and the NodePool object into the round.
func (r *upgradeRound) readObjects(t *testing.T) {
	t.Helper()
	var objects struct {
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Generation int64 `json:"generation"`
			} `json:"metadata"`
			Status struct {
				Version       string            `json:"version"`
				ReadyReplicas int               `json:"readyReplicas"`
				Conditions    []objectCondition `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "cluster/"+clusterUpgradeName,
		"controlplane/"+clusterUpgradeName, "nodepool/"+clusterUpgradePool, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &objects); err != nil {
		t.Fatalf("the objects of the cluster cannot be read: %v\n%s", err, raw)
	}
	for _, o := range objects.Items {
		switch o.Kind {
		case "Cluster":
			r.clusterGeneration = o.Metadata.Generation
			r.kubernetesVersion = conditionOf(o.Status.Conditions, "KubernetesVersionUpToDate")
			r.ready = conditionOf(o.Status.Conditions, "Ready")
			r.available = conditionOf(o.Status.Conditions, "Available")
			r.sample.ClusterAvailable = r.available.Status
		case "ControlPlane":
			r.sample.ControlPlaneVersion = o.Status.Version
			r.sample.ControlPlaneAvailable = conditionOf(o.Status.Conditions, "Available").Status
		case "NodePool":
			r.poolReadyReplicas = o.Status.ReadyReplicas
			r.poolReady = conditionOf(o.Status.Conditions, "Ready")
		}
	}
}

// readControlPlanePods reads the Pods of the control plane into the round, and the versions of those of the API
// server.
func (r *upgradeRound) readControlPlanePods(t *testing.T) {
	t.Helper()
	var pods upgradeWorkloadObjects
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-l",
		controlPlaneInstanceLabel+"="+clusterUpgradeName, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &pods); err != nil {
		t.Fatalf("the Pods of the control plane cannot be read: %v\n%s", err, raw)
	}
	for _, item := range pods.Items {
		p := componentPod{Name: item.Metadata.Name, Component: item.Metadata.Labels[controlPlaneComponentLabel],
			Deleting: item.Metadata.DeletionTimestamp != ""}
		for _, c := range item.Status.Conditions {
			p.Ready = p.Ready || (c.Type == "Ready" && c.Status == "True")
		}
		r.controlPlane = append(r.controlPlane, p)
		for _, c := range item.Spec.Containers {
			if tag, ok := strings.CutPrefix(c.Image, versionChangeImages["apiserver"]+":"); ok && p.Component == "apiserver" {
				r.sample.APIServers = append(r.sample.APIServers, tag)
			}
			if strings.HasPrefix(c.Image, konnectivityServerImage+":") && p.Component == "apiserver" {
				r.sample.KonnectivityServers = append(r.sample.KonnectivityServers, c.Image)
			}
		}
	}
}

// until reads rounds until done holds for one, and returns it and true, or the last round and false when none does
// within the time. It does not fail the test, so that the checks of the samples still run.
func (m *upgradeMonitor) until(t *testing.T, within time.Duration, done func(upgradeRound) bool) (upgradeRound, bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		r := m.round(t)
		if done(r) {
			return r, true
		}
		if time.Now().After(deadline) {
			return r, false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// samples returns the samples of the rounds from index from on.
func (m *upgradeMonitor) samples(from int) []clusterupgrade.Sample {
	var samples []clusterupgrade.Sample
	for _, r := range m.rounds[from:] {
		samples = append(samples, r.sample)
	}
	return samples
}

// probeStates are the rounds from index from on as the states of the Pods of the control plane, by the clock of the
// probe, with which verifyRollProbe reports a failed request.
func (m *upgradeMonitor) probeStates(from int) []podState {
	var states []podState
	for _, r := range m.rounds[from:] {
		states = append(states, podState{at: r.sample.At + m.offset, pods: r.controlPlane})
	}
	return states
}

// keep writes every round into a directory of its own under keptOperatorLogs, which the main workflow uploads when a
// shard fails and hack/e2e/local.sh keeps for a failed run.
func (m *upgradeMonitor) keep(t *testing.T) {
	t.Helper()
	dir := filepath.Join(repositoryRoot, keptOperatorLogs, clusterUpgradeDiagnostics+"-"+
		time.Now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Logf("the rounds cannot be written: %v", err)
		return
	}
	var b strings.Builder
	for _, r := range m.rounds {
		b.WriteString(r.String())
		b.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "rounds.txt"), []byte(b.String()), 0o600); err != nil {
		t.Logf("the rounds cannot be written: %v", err)
		return
	}
	t.Logf("the %d rounds of the test are kept in %s", len(m.rounds), dir)
}

// addonSpecs reads the add-on objects of the workload cluster other than the DaemonSet kube-proxy, without their status
// and the metadata that the API server keeps, by "<kind> <namespace>/<name>", as the test of a change of the version of
// a control plane compares them.
func addonSpecs(t *testing.T, admin clientPod) map[string]string {
	t.Helper()
	var commands []string
	for _, object := range slices.Concat(addonObjects, ciliumObjects, tunnelObjects) {
		if object != "DaemonSet kube-system/kube-proxy" {
			commands = append(commands, "kubectl get "+strings.Join(workloadObjectArgs(object), " ")+" -o json")
		}
	}
	specs := map[string]string{}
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
		specs[name] = string(data)
	}
	if len(specs) != len(commands) {
		t.Fatalf("%d add-on objects were read from the workload cluster, want %d", len(specs), len(commands))
	}
	return specs
}

// etcdState is what UPG-068 says a Kubernetes upgrade does not change of etcd: the generation of the Etcd object and
// the EtcdNode objects, by name, with their UIDs.
func etcdState(t *testing.T) (int64, map[string]string) {
	t.Helper()
	generation := readEtcdUpgradeObject(t, "etcd", clusterUpgradeName).Metadata.Generation
	nodes := map[string]string{}
	for _, item := range listJSON(t, "-n", etcdNamespace, "get", "etcdnodes", "-l", partOfLabel+"="+clusterUpgradeName) {
		nodes[stringAt(item, "metadata", "name")] = stringAt(item, "metadata", "uid")
	}
	return generation, nodes
}

// startClusterUpgradeApp creates the Deployment of UPG-064 in a new namespace of the workload cluster: four Pods of
// agnhost netexec, ready when they accept connections, spread over the nodes as far as the scheduler can, with a
// PodDisruptionBudget of minAvailable three. It waits until all four are available and the budget allows one
// disruption.
func startClusterUpgradeApp(t *testing.T, admin clientPod) {
	t.Helper()
	runWorkload(t, admin, "kubectl create namespace "+clusterUpgradeNamespace)
	waitForWorkloadObject(t, admin, controlPlaneWithin+10*time.Second, "-n", clusterUpgradeNamespace,
		"serviceaccount default")
	labels := map[string]string{"app": clusterUpgradeApp}
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
		"metadata": map[string]string{"name": clusterUpgradeApp, "namespace": clusterUpgradeNamespace},
		"spec": map[string]any{"minAvailable": clusterUpgradeBudget,
			"selector": map[string]any{"matchLabels": labels}},
	})
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]string{"name": clusterUpgradeApp, "namespace": clusterUpgradeNamespace},
		"spec": map[string]any{
			"replicas": clusterUpgradeAppReplicas,
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"topologySpreadConstraints": []map[string]any{{
						"maxSkew": 1, "topologyKey": "kubernetes.io/hostname", "whenUnsatisfiable": "ScheduleAnyway",
						"labelSelector": map[string]any{"matchLabels": labels},
					}},
					"containers": []map[string]any{{
						"name": "web", "image": tunnelServerImage, "args": []string{"netexec", "--http-port=8080"},
						"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
					}},
				},
			},
		},
	})
	runWorkload(t, admin, "kubectl -n "+clusterUpgradeNamespace+" rollout status deployment/"+clusterUpgradeApp+
		" --timeout=5m")
	wait.Poll{What: "the PodDisruptionBudget to allow one disruption", Within: time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		out := runWorkload(t, admin, "kubectl -n "+clusterUpgradeNamespace+" get poddisruptionbudget "+
			clusterUpgradeApp+" -o jsonpath='{.status.currentHealthy} {.status.disruptionsAllowed}'")
		return strings.TrimSpace(out) == fmt.Sprintf("%d 1", clusterUpgradeAppReplicas), out
	})
	t.Logf("the Pods of the Deployment %s run on these nodes:\n%s", clusterUpgradeApp, runWorkload(t, admin,
		"kubectl -n "+clusterUpgradeNamespace+" get pods -o wide"))
}

// addonOwners returns the owners of the Pods of the add-ons other than kube-proxy among pods: CoreDNS, Cilium, and the
// agents of the tunnel.
func addonOwners(pods []clusterupgrade.Pod) []string {
	var owners []string
	for _, p := range pods {
		kind, name, _ := strings.Cut(p.Owner, "/")
		addon := (kind == "DaemonSet" && (name == "cilium" || name == "konnectivity-agent")) ||
			(kind == "ReplicaSet" && (strings.HasPrefix(name, "coredns-") || strings.HasPrefix(name, "cilium-operator-")))
		if p.Namespace == "kube-system" && addon && !slices.Contains(owners, p.Owner) {
			owners = append(owners, p.Owner)
		}
	}
	slices.Sort(owners)
	return owners
}

// reportedProblems is how many problems of one check reportProblemsOf reports one by one. A check that fails in
// every sample of a minute would otherwise print one line a second.
const reportedProblems = 10

// reportProblemsOf fails the test with the problems of a check, under the requirement: the first reportedProblems
// of them, and how many more there are.
func reportProblemsOf(t *testing.T, requirement string, problems []string) {
	t.Helper()
	for _, p := range problems[:min(len(problems), reportedProblems)] {
		t.Errorf("[%s] %s", requirement, p)
	}
	if len(problems) > reportedProblems {
		t.Errorf("[%s] and %d problems more, in the rounds that a failed run keeps", requirement,
			len(problems)-reportedProblems)
	}
}

// clusterUpgradeRun is what the parts of TestClusterUpgrade share.
type clusterUpgradeRun struct {
	sample             clusterSample
	u                  clusterupgrade.Upgrade
	oldImage, newImage string
	admin              clientPod
	m                  *upgradeMonitor
	probe              *rollProbe

	// What was there before the update: the nodes of the pool, the Pods of the workload cluster and the owners of
	// those of the add-ons, the generation of the Etcd object and its EtcdNode objects, and the add-on objects.
	old            []string
	before         []clusterupgrade.Pod
	owners         []string
	etcdGeneration int64
	etcdNodes      map[string]string
	addons         map[string]string

	// generation is that of the update, updated when it was made, start the index of the first round of the
	// upgrade, and last the last round, in which the upgrade was complete when complete is true.
	generation int64
	updated    time.Time
	start      int
	last       upgradeRound
	complete   bool
	samples    []clusterupgrade.Sample
}

// prepareClusterUpgrade reads the sample Cluster object and the two node images, and returns the run with the sample
// at the version of the node image of the minor version before, with its nodes from that image.
func prepareClusterUpgrade(t *testing.T) *clusterUpgradeRun {
	t.Helper()
	c := &clusterUpgradeRun{sample: readClusterSampleAs(t, clusterUpgradeName, clusterUpgradeEtcdReplicas)}
	if len(c.sample.poolOrder) != 1 || c.sample.pools[clusterUpgradePool] != conformancePoolReplicas {
		t.Fatalf("the sample Cluster object has the node pools %v, want %d nodes in %s", c.sample.pools,
			conformancePoolReplicas, clusterUpgradePool)
	}
	entries, _ := fieldAt(c.sample.object, "spec", "nodePools")
	disk, _ := fieldAt(entries.([]any)[0], "bootImage", "containerDisk")
	c.newImage = disk.(map[string]any)["image"].(string)
	c.oldImage = nodeImageOf(t, previousNodeImageDockerfile)
	to, _ := fieldAt(c.sample.object, "spec", "version")
	c.u = clusterupgrade.Upgrade{From: nodeImageVersion(t, c.oldImage), To: to.(string), Nodes: conformancePoolReplicas,
		AppNamespace: clusterUpgradeNamespace, AppLabels: map[string]string{"app": clusterUpgradeApp},
		Budget: clusterUpgradeBudget}
	if nodeImageVersion(t, c.newImage) != c.u.To {
		t.Fatalf("the node image of the sample, %s, is not of spec.version %s", c.newImage, c.u.To)
	}
	major, minor, _ := clusterupgrade.MinorOf(c.u.From)
	if !strings.HasPrefix(c.u.To, fmt.Sprintf("v%d.%d.", major, minor+1)) {
		t.Fatalf("the image of %s is of %s, which is not of the minor version before %s", previousNodeImageDockerfile,
			c.u.From, c.u.To)
	}
	t.Logf("the test upgrades a cluster from %s with the node image %s to %s with the node image %s", c.u.From,
		c.oldImage, c.u.To, c.newImage)
	c.sample.object["spec"].(map[string]any)["version"] = c.u.From
	disk.(map[string]any)["image"] = c.oldImage
	return c
}

// update records what is there before the update, starts the probe of UPG-022, and changes spec.version and the
// bootImage of the pool in one update (UPG-060).
func (c *clusterUpgradeRun) update(t *testing.T) {
	t.Helper()
	c.etcdGeneration, c.etcdNodes = etcdState(t)
	c.addons = addonSpecs(t, c.admin)
	c.old = workerNodeNames(workerNodes(t, clusterUpgradePool))
	c.probe = startRollProbe(t, c.admin)
	c.start = len(c.m.rounds)
	first := c.m.round(t)
	if !first.sample.WorkloadRead {
		t.Fatalf("the workload cluster cannot be read before the upgrade: %v", first)
	}
	c.before = first.sample.Pods
	c.owners = addonOwners(c.before)
	t.Logf("the Pods of the add-ons of %v are watched", c.owners)

	out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "cluster", clusterUpgradeName, "--type=json", "-p",
		fmt.Sprintf(`[{"op": "replace", "path": "/spec/version", "value": %q},`+
			`{"op": "replace", "path": "/spec/nodePools/0/bootImage/containerDisk/image", "value": %q}]`, c.u.To,
			c.newImage), "-o", "jsonpath={.metadata.generation}"))
	if _, err := fmt.Sscan(strings.TrimSpace(out), &c.generation); err != nil {
		t.Fatalf("the generation of the Cluster object cannot be read after the update: %q", out)
	}
	c.updated = time.Now()
	t.Logf("spec.version and the bootImage of the pool were changed at %s, with the generation %d",
		timeOf(c.updated), c.generation)
}

// completeIn reports whether the upgrade is complete in a round, as UPG-060 and CLUSTER-176 say: the Cluster object
// has KubernetesVersionUpToDate, Ready, and Available True for the generation of the update, the pool has its nodes,
// none of them old, all ready, and the workload cluster shows what CheckComplete asks for.
func (c *clusterUpgradeRun) completeIn(r upgradeRound) bool {
	current := workerNodeNames(r.workerNodes)
	for _, name := range current {
		if slices.Contains(c.old, name) {
			return false
		}
	}
	trueFor := func(condition objectCondition, reason string) bool {
		return condition.Status == "True" && condition.Reason == reason && condition.ObservedGeneration == c.generation
	}
	return r.clusterGeneration == c.generation && len(current) == c.u.Nodes &&
		trueFor(r.kubernetesVersion, "UpToDate") && trueFor(r.ready, "ClusterReady") &&
		trueFor(r.available, "ControlPlaneAvailable") && r.poolReadyReplicas == c.u.Nodes &&
		r.poolReady.Status == "True" && len(clusterupgrade.CheckComplete(c.u, r.sample)) == 0
}

// follow reads rounds until the upgrade is complete or clusterUpgradeWithin has passed, and stops the probe.
func (c *clusterUpgradeRun) follow(t *testing.T) {
	t.Helper()
	var controlPlaneAt time.Time
	c.last, c.complete = c.m.until(t, clusterUpgradeWithin, func(r upgradeRound) bool {
		if controlPlaneAt.IsZero() && r.sample.ControlPlaneVersion == c.u.To {
			controlPlaneAt = r.at
			t.Logf("the control plane is at %s %v after the update", c.u.To, r.at.Sub(c.updated).Round(time.Second))
		}
		return c.completeIn(r)
	})
	c.probe.stop()
	c.samples = c.m.samples(c.start)
	t.Logf("the upgrade was complete %t %v after the update, in %d rounds, at most %d seconds apart: %v", c.complete,
		c.last.at.Sub(c.updated).Round(time.Second), len(c.samples), clusterupgrade.LongestGap(c.samples), c.last)
	if c.m.waiting != "" {
		t.Logf("[NP-140] %s", c.m.waiting)
	} else {
		t.Logf("[NP-140] no new node was seen waiting for the control plane")
	}
	t.Logf("the Pods of the management cluster requested %s of memory at most, with %s", c.m.peakMemory.String(),
		c.m.peakMemoryAt)
	logResourceUsage(t)
}

// verifyComplete verifies UPG-060 and CLUSTER-176 at the end of the upgrade.
func (c *clusterUpgradeRun) verifyComplete(t *testing.T) {
	t.Helper()
	if !c.complete {
		t.Fatalf("the upgrade was not complete within %v: %v\n%s", clusterUpgradeWithin, c.last,
			strings.Join(clusterupgrade.CheckComplete(c.u, c.last.sample), "\n"))
	}
	for _, machine := range poolMachines(t, clusterUpgradePool) {
		verifyNodeBootImage(t, machine, c.newImage)
	}
}

// verifyPods verifies UPG-064.
func (c *clusterUpgradeRun) verifyPods(t *testing.T) {
	t.Helper()
	reportProblemsOf(t, "UPG-064", clusterupgrade.CheckPodsKept(c.before, c.samples))
	reportProblemsOf(t, "UPG-064", clusterupgrade.CheckBudget(c.u, c.samples))
	app := clusterupgrade.AppPods(c.u, c.before)
	if moved := clusterupgrade.Replaced(app, c.samples); len(moved) == 0 {
		t.Errorf("[UPG-064] no Pod of the Deployment was moved by the replacement of the nodes, so the budget was "+
			"not put to the test: %v", app)
	} else {
		t.Logf("the drains moved the Pods %v of the Deployment", moved)
	}
}

// verifyUnchanged verifies UPG-068.
func (c *clusterUpgradeRun) verifyUnchanged(t *testing.T) {
	t.Helper()
	reportProblemsOf(t, "UPG-068", clusterupgrade.CheckAddonPods(c.before, c.owners, c.samples))
	if servers := c.samples[0].KonnectivityServers; len(servers) == 0 {
		t.Errorf("[UPG-068] no konnectivity server was seen next to the API server before the upgrade: %v", c.samples[0])
	} else {
		reportProblemsOf(t, "UPG-068", clusterupgrade.CheckKonnectivityServers(servers[0], c.samples))
	}
	generation, nodes := etcdState(t)
	if generation != c.etcdGeneration {
		t.Errorf("[UPG-068] the Etcd object has the generation %d, and had %d before the upgrade", generation,
			c.etcdGeneration)
	}
	if !maps.Equal(nodes, c.etcdNodes) {
		t.Errorf("[UPG-068] the EtcdNode objects are %v, and were %v before the upgrade", nodes, c.etcdNodes)
	}
	after := addonSpecs(t, c.admin)
	for name, spec := range c.addons {
		if after[name] != spec {
			t.Errorf("[UPG-068] the add-on object %s changed:\nbefore: %s\nafter:  %s", name, spec, after[name])
		}
	}
}

// TestClusterUpgrade creates a Cluster object from the sample, with one etcd member, at the version of the node image
// of previousNodeImageDockerfile, the minor version before that of the tests, with the two nodes of the sample from
// that image. It starts a Deployment of four Pods with a PodDisruptionBudget of three in the workload cluster and the
// probe of UPG-022, and changes spec.version to the version of the tests and the bootImage of the pool to the image of
// the sample in one update. It reads the cluster round after round until the upgrade is complete, and checks the
// rounds. Then it runs the smoke subset of the conformance tests, and adds a node pool of the image of the minor
// version before, whose node joins the control plane of the new minor version, is replaced when its virtual machine is
// lost, and stays.
func TestClusterUpgrade(t *testing.T) {
	began := time.Now()
	c := prepareClusterUpgrade(t)
	cluster, applied := startCluster(t, c.sample)
	waitForClusterReady(t, c.sample, cluster.Metadata.Generation, clusterReadyTimeout)
	t.Logf("the cluster became ready at %s %v after the Cluster object was applied", c.u.From,
		time.Since(applied).Round(time.Second))
	logMemoryRequests(t)
	c.admin = startAdminClientOf(t, clusterUpgradeName)
	c.m = &upgradeMonitor{admin: c.admin, offset: podClock(t, c.admin) - time.Now().Unix()}
	t.Cleanup(func() {
		if t.Failed() {
			collectWorkloadDiagnostics(t, c.admin)
			c.m.keep(t)
		}
	})
	// The rules of CLUSTER-170 to CLUSTER-173 judge the change by status.version, which the Cluster object has once the
	// control plane has reported its version.
	if r, ok := c.m.until(t, time.Minute, func(r upgradeRound) bool {
		return r.sample.ControlPlaneVersion == c.u.From && r.kubernetesVersion.Status == "True" &&
			r.kubernetesVersion.ObservedGeneration == cluster.Metadata.Generation
	}); !ok {
		t.Fatalf("the Cluster object does not report the control plane at %s: %v", c.u.From, r)
	}
	startClusterUpgradeApp(t, c.admin)
	c.update(t)
	c.follow(t)

	t.Run("[UPG-060] [CLUSTER-176] after one update of spec.version and the bootImage, the upgrade becomes complete: "+
		"KubernetesVersionUpToDate and Ready are True for its generation, every node is new, ready, of the new "+
		"version, and boots from the new image, and each has a ready Pod of kube-proxy of the new version",
		c.verifyComplete)
	t.Run("[UPG-062] no node of the new minor version exists before the control plane is at it, and no node is newer "+
		"than a Pod of the API server", func(t *testing.T) {
		reportProblemsOf(t, "UPG-062", clusterupgrade.CheckOrder(c.u, c.samples))
	})
	t.Run("[UPG-063] [NP-141] no node is made unschedulable before the control plane is at the new version and a new "+
		"node is ready in its place, and the pool always has two ready nodes", func(t *testing.T) {
		reportProblemsOf(t, "UPG-063", clusterupgrade.CheckReplacement(c.u, c.samples))
	})
	t.Run("[UPG-064] no Pod other than those of kube-proxy is deleted, evicted, or restarted while the control plane "+
		"is upgraded, a Pod leaves an old node only by its drain, and the Deployment never has fewer available Pods "+
		"than its PodDisruptionBudget allows",
		c.verifyPods)
	t.Run("[UPG-065] Available stays True on the ControlPlane and the Cluster object, and no request of the probe of "+
		"UPG-022 on a new connection fails", func(t *testing.T) {
		reportProblemsOf(t, "UPG-065", clusterupgrade.CheckAvailable(c.samples))
		verifyRollProbe(t, c.probe, c.samples[0].At+c.m.offset, c.last.sample.At+c.m.offset, c.m.probeStates(c.start))
	})
	t.Run("[UPG-068] the upgrade changes neither the Etcd object nor its members, neither the add-ons other than "+
		"kube-proxy nor their Pods, other than those of the nodes that are drained, nor the konnectivity servers, "+
		"which keep their image and are replaced only with the replicas of the API server", c.verifyUnchanged)
	if !c.complete {
		t.Fatal("the upgrade was not complete, so nothing else can be verified")
	}

	t.Run("the smoke subset of the conformance tests passes after the upgrade", func(t *testing.T) {
		target := conformanceTarget{cluster: clusterUpgradeName, pool: clusterUpgradePool, nodes: c.u.Nodes}
		if err := runConformance(t, target, c.admin); err != nil {
			t.Errorf("the conformance tests failed (%v): %s/summary.md names the failed tests", err, conformanceDir())
		}
	})
	t.Run("[UPG-066] [NP-143] a node pool of the image of the minor version before adds a node that joins the control "+
		"plane of the new minor version, replaces it when its virtual machine is lost, and the nodes stay ready",
		c.verifyPreviousNodes)
	t.Logf("the test took %v", time.Since(began).Round(time.Second))
}

// verifyPreviousNodes verifies UPG-066 and NP-143 on the upgraded cluster. It adds an entry of one node of the image
// of the minor version before to spec.nodePools, and waits until its node has joined with the kubelet of that version
// and the Cluster object is ready. It then deletes the virtual machine of that node, waits until a new node of the
// same version has joined in its place, and watches for clusterUpgradeStays that every node stays ready, the Pods of
// the Deployment keep running, and the Cluster object stays ready.
func (c *clusterUpgradeRun) verifyPreviousNodes(t *testing.T) {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "cluster", clusterUpgradeName, "--type=json", "-p",
		fmt.Sprintf(`[{"op": "add", "path": "/spec/nodePools/-", "value": {"name": %q, "replicas": 1, `+
			`"bootImage": {"containerDisk": {"image": %q}}}}]`, clusterUpgradePreviousEntry, c.oldImage),
		"-o", "jsonpath={.metadata.generation}"))
	var generation int64
	if _, err := fmt.Sscan(strings.TrimSpace(out), &generation); err != nil {
		t.Fatalf("the generation of the Cluster object cannot be read after the change: %q", out)
	}
	added := time.Now()
	first := c.waitForPreviousNode(t, generation, "")
	t.Logf("[NP-143] the node %s of %s joined the control plane of %s and became ready %v after the pool was added",
		first, c.u.From, c.u.To, time.Since(added).Round(time.Second))
	logMemoryRequests(t)

	t.Logf("the virtual machine %s is deleted", first)
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "virtualmachineinstance", first, "--wait=false"))
	lost := time.Now()
	second := c.waitForPreviousNode(t, generation, first)
	t.Logf("[NP-143] the node %s of %s replaced the lost %s %v after its virtual machine was deleted", second,
		c.u.From, first, time.Since(lost).Round(time.Second))
	for _, machine := range poolMachines(t, clusterUpgradePreviousPool) {
		verifyNodeBootImage(t, machine, c.oldImage)
	}
	c.watchSettled(t, generation)
}

// waitForPreviousNode waits until the pool of the minor version before has one node, other than lost, that has
// joined with the kubelet of that version and is ready, the Node object of lost is gone, and the Cluster object is
// ready for generation, and returns the node.
func (c *clusterUpgradeRun) waitForPreviousNode(t *testing.T, generation int64, lost string) string {
	t.Helper()
	var name string
	wait.Poll{What: "a node of " + c.u.From + " in the node pool " + clusterUpgradePreviousPool,
		Within: nodeJoinTimeout + nodeReadyTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		names := workerNodeNames(workerNodes(t, clusterUpgradePreviousPool))
		if len(names) != 1 || names[0] == lost {
			return false, fmt.Sprintf("the WorkerNode objects are %v", names)
		}
		name = names[0]
		nodes := workloadNodes(t, c.admin)
		node, ok := nodes[name]
		if !ok || !node.ready() || node.Status.NodeInfo.KubeletVersion != c.u.From {
			return false, fmt.Sprintf("the node %s has joined %t, ready %t, with the kubelet %q", name, ok,
				node.ready(), node.Status.NodeInfo.KubeletVersion)
		}
		if _, lostThere := nodes[lost]; lost != "" && lostThere {
			return false, "the Node object of the lost node " + lost + " is still there"
		}
		cluster, _ := readCluster(t, clusterUpgradeName)
		ready := conditionOf(cluster.Status.Conditions, "Ready")
		return ready.Status == "True" && ready.ObservedGeneration == generation, cluster.String()
	})
	return name
}

// watchSettled verifies UPG-066 for clusterUpgradeStays: every node stays ready and schedulable, the Pods of the
// Deployment keep running, and the Cluster object stays ready for generation.
func (c *clusterUpgradeRun) watchSettled(t *testing.T, generation int64) {
	t.Helper()
	appPods := func() map[string]string {
		pods := map[string]string{}
		for _, p := range workloadPods(t, c.admin, clusterUpgradeNamespace) {
			pods[p.Metadata.Name] = fmt.Sprint(p.ready())
		}
		return pods
	}
	kept := appPods()
	watchedUntil := time.Now().Add(clusterUpgradeStays)
	for time.Now().Before(watchedUntil) && !t.Failed() {
		nodes := workloadNodes(t, c.admin)
		if len(nodes) != c.u.Nodes+1 {
			t.Errorf("[UPG-066] the workload cluster has %d nodes, want %d", len(nodes), c.u.Nodes+1)
		}
		for name, n := range nodes {
			if !n.ready() || n.Spec.Unschedulable {
				t.Errorf("[UPG-066] the node %s is ready %t and unschedulable %t", name, n.ready(), n.Spec.Unschedulable)
			}
		}
		if pods := appPods(); !maps.Equal(pods, kept) {
			t.Errorf("[UPG-066] the Pods of the Deployment are %v, and were %v", pods, kept)
		}
		cluster, _ := readCluster(t, clusterUpgradeName)
		if ready := conditionOf(cluster.Status.Conditions, "Ready"); ready.Status != "True" ||
			ready.ObservedGeneration != generation {
			t.Errorf("[UPG-066] the Cluster object is not ready: %v", cluster)
		}
		time.Sleep(10 * time.Second)
	}
	if !t.Failed() {
		t.Logf("[UPG-066] the nodes, the Pods of the Deployment, and the Cluster object stayed ready for %v",
			clusterUpgradeStays)
	}
}
