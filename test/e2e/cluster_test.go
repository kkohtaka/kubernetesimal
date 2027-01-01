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

// The test of this file is the end-to-end test of the Cluster kind (issue #654): one manifest, the sample Cluster
// object of config/samples, creates a working cluster. It applies the sample, with one etcd member instead of three
// (clusterEtcdReplicas), and nothing else of the operator's kinds, and installs nothing in the workload cluster: the
// sample has the network plugin Cilium, which the operator installs (D2 of #656). It needs the operator, which
// TestInstall installs.
package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// clusterSamplePath is the sample Cluster object that the test applies.
	clusterSamplePath = "config/samples/kubernetesimal_v1alpha1_cluster.yaml"
	// clusterWithin is the minute within which CLUSTER-020, CLUSTER-040, and CLUSTER-091 say that something happens.
	clusterWithin = time.Minute
	// clusterEtcdReplicas is the number of etcd members of the cluster of TestCluster, one instead of the three of the
	// sample. With three, the Pods on the node of a hosted runner requested 97 % of the memory that it can allocate,
	// less than one virtual machine from not fitting, and on a local e2e virtual machine of the same size the third
	// member did not fit (#655). An etcd cluster of three members keeps its end-to-end tests through the Etcd kind.
	clusterEtcdReplicas = 1
	// clusterReadyTimeout is how long the cluster may take to become ready after the sample is applied: an etcd
	// member, a control plane, two nodes that boot and join, and Cilium, whose images the nodes pull.
	clusterReadyTimeout = 30 * time.Minute
	// clusterSettleTimeout is how long the node pool may take to be back at its declared nodes after a direct change.
	clusterSettleTimeout = nodeRemovalTimeout
	// clusterServiceTimeout is how long the Pods may take to reach each other through the Service.
	clusterServiceTimeout = 3 * time.Minute
	// clusterDeletionTimeout is how long deleting the Cluster object may take. E1 of #656 measured 35 to 64 seconds.
	clusterDeletionTimeout = 10 * time.Minute
	// clusterMembersTimeout is how long the etcd members may take to be all ready after the cluster became ready,
	// which it does with a quorum of them.
	clusterMembersTimeout = 10 * time.Minute
	// clusterReleaseTimeout is how long the Pods of the virtual machines of a cluster may take to be gone after the
	// Cluster object, so that their memory is free for the next cluster.
	clusterReleaseTimeout = 5 * time.Minute
	// clusterEchoNamespace is the namespace of the workload cluster with the Pods that reach each other.
	clusterEchoNamespace = "e2e-cluster"
	// clusterDirectAnnotation is the annotation that the direct change of a child sets, which CLUSTER-041 leaves.
	clusterDirectAnnotation = "e2e.kubernetesimal.kkohtaka.org/direct-change"
)

// clusterSample is the sample Cluster object as the test applies it, and what the test reads from it.
type clusterSample struct {
	// object is the sample, with metadata.namespace set to etcdNamespace.
	object map[string]any
	name   string
	// etcdReplicas is spec.etcd.replicas.
	etcdReplicas int
	// pools are the NodePool objects of spec.nodePools, by name, with their replicas.
	pools map[string]int
	// poolOrder is the names of the NodePool objects in the order of spec.nodePools.
	poolOrder []string
}

// nodes returns the number of nodes that the sample declares.
func (s clusterSample) nodes() int {
	n := 0
	for _, replicas := range s.pools {
		n += replicas
	}
	return n
}

// children returns the children of the cluster as "<kind> <name>", in the order Etcd, ControlPlane, and the node pools.
func (s clusterSample) children() []string {
	children := []string{"Etcd " + s.name, "ControlPlane " + s.name}
	for _, pool := range s.poolOrder {
		children = append(children, "NodePool "+pool)
	}
	return children
}

// readClusterSampleAs reads the sample Cluster object, with another name and another number of etcd members than the
// sample, unless they are empty. The tests apply it in etcdNamespace, where the helpers of the tests create their
// client Pods; the sample names a namespace of its own.
func readClusterSampleAs(t *testing.T, name string, etcdReplicas int) clusterSample {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot, clusterSamplePath))
	if err != nil {
		t.Fatalf("the sample Cluster object cannot be read: %v", err)
	}
	return parseClusterSampleAs(t, data, name, etcdReplicas)
}

// parseClusterSampleAs reads a sample Cluster object from data, as readClusterSampleAs does with the sample of this
// checkout.
func parseClusterSampleAs(t *testing.T, data []byte, name string, etcdReplicas int) clusterSample {
	t.Helper()
	raw, err := yaml.YAMLToJSON(data)
	if err != nil {
		t.Fatalf("the sample Cluster object is not YAML: %v", err)
	}
	s := clusterSample{pools: map[string]int{}}
	if err := json.Unmarshal(raw, &s.object); err != nil {
		t.Fatalf("the sample Cluster object cannot be read: %v", err)
	}
	metadata, _ := s.object["metadata"].(map[string]any)
	if metadata == nil {
		t.Fatalf("the sample Cluster object has no metadata")
	}
	t.Logf("the sample is applied in the namespace %s instead of %v", etcdNamespace, metadata["namespace"])
	metadata["namespace"] = etcdNamespace
	if name != "" {
		t.Logf("the sample is applied with the name %s instead of %v", name, metadata["name"])
		metadata["name"] = name
	}
	if etcd, ok := fieldAt(s.object, "spec", "etcd"); etcdReplicas > 0 && ok {
		spec := etcd.(map[string]any)
		t.Logf("the sample is applied with %d etcd members instead of %v", etcdReplicas, spec["replicas"])
		spec["replicas"] = etcdReplicas
	}
	s.name, _ = metadata["name"].(string)

	var spec struct {
		Version string `json:"version"`
		Etcd    struct {
			Replicas int `json:"replicas"`
		} `json:"etcd"`
		NodePools []struct {
			Name     string `json:"name"`
			Replicas int    `json:"replicas"`
		} `json:"nodePools"`
	}
	specRaw, _ := json.Marshal(s.object["spec"])
	if err := json.Unmarshal(specRaw, &spec); err != nil {
		t.Fatalf("the spec of the sample Cluster object cannot be read: %v", err)
	}
	s.etcdReplicas = spec.Etcd.Replicas
	for _, pool := range spec.NodePools {
		name := s.name + "-" + pool.Name
		s.pools[name] = pool.Replicas
		s.poolOrder = append(s.poolOrder, name)
	}
	// The client of the administrator downloads kubectl of controlPlaneVersion, and the echo servers are one on each
	// of nodePoolReplicas nodes.
	if spec.Version != controlPlaneVersion || s.name == "" || s.etcdReplicas == 0 || s.nodes() != nodePoolReplicas {
		t.Fatalf("the sample Cluster object %q has the version %s, %d etcd members, and %d nodes; the test needs a "+
			"name, %s, etcd members, and %d nodes", s.name, spec.Version, s.etcdReplicas, s.nodes(),
			controlPlaneVersion, nodePoolReplicas)
	}
	return s
}

// managementObject reads an object of etcdNamespace, or returns nil when it does not exist.
func managementObject(t *testing.T, kind, name string) map[string]any {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", kind, name, "--ignore-not-found", "-o", "json"))
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		t.Fatalf("the %s %s cannot be read: %v\n%s", kind, name, err, raw)
	}
	return obj
}

// fieldAt returns the value of a field of an object at a path, and whether it is there.
func fieldAt(obj any, path ...string) (any, bool) {
	for _, key := range path {
		m, ok := obj.(map[string]any)
		if !ok {
			return nil, false
		}
		if obj, ok = m[key]; !ok {
			return nil, false
		}
	}
	return obj, true
}

// describeField describes the value of a field for a message.
func describeField(value any, ok bool) string {
	if !ok {
		return "absent"
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

// clusterObject is what the test reads of the Cluster object.
type clusterObject struct {
	Metadata struct {
		UID               string `json:"uid"`
		Generation        int64  `json:"generation"`
		DeletionTimestamp string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Conditions []objectCondition `json:"conditions"`
	} `json:"status"`
}

// String describes the conditions of a Cluster object in a line.
func (c clusterObject) String() string {
	return fmt.Sprintf("generation %d, %s; %s", c.Metadata.Generation,
		conditionOf(c.Status.Conditions, "Ready"), conditionOf(c.Status.Conditions, "Available"))
}

// readCluster reads the Cluster object name of etcdNamespace, and whether it exists.
func readCluster(t *testing.T, name string) (clusterObject, bool) {
	t.Helper()
	var c clusterObject
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "cluster", name, "--ignore-not-found", "-o", "json"))
	if strings.TrimSpace(raw) == "" {
		return c, false
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("the Cluster object %s cannot be read: %v\n%s", name, err, raw)
	}
	return c, true
}

// collectClusterDiagnostics logs the Cluster object, its children, and the objects and virtual machines below them.
func collectClusterDiagnostics(t *testing.T) {
	t.Helper()
	for _, args := range [][]string{
		{"get", "cluster,etcd,controlplane,nodepool", "-o", "yaml"},
		{"get", "etcdnodes,workernodes,virtualmachineinstances,persistentvolumeclaims", "-o", "wide"},
	} {
		out, _ := output(kubectl(append([]string{"-n", etcdNamespace}, args...)...))
		t.Logf("kubectl %s:\n%s", strings.Join(args, " "), out)
	}
}

// TestCluster applies the sample Cluster object with clusterEtcdReplicas etcd members, and nothing else of the
// operator's kinds: no Etcd, no ControlPlane, and no NodePool object. It installs nothing in the workload cluster. It verifies the children of the Cluster
// object, waits for the condition Ready without changing the Cluster object, lists the nodes with the published
// kubeconfig, has a Pod reach a Pod on another node through the name of a Service, changes a child directly and sees
// the change put back, and deletes the Cluster object while a PodDisruptionBudget allows no eviction. The checks
// share the cluster, so their order matters.
func TestCluster(t *testing.T) {
	sample := readClusterSampleAs(t, "", clusterEtcdReplicas)
	cluster, applied := startCluster(t, sample)

	t.Run("[CLUSTER-020] [CLUSTER-021] [CLUSTER-112] within one minute, the Etcd, the ControlPlane, and the NodePool "+
		"object exist, owned by the Cluster object, with the fields of the sample, the network plugin Cilium among "+
		"them", func(t *testing.T) {
		verifyClusterChildren(t, sample, cluster, applied)
	})

	// A message that does not name its child fails the check, and the other checks still run on the ready cluster.
	ready := false
	t.Run("[CLUSTER-071] [CLUSTER-072] [CLUSTER-073] without any change of the Cluster object, Available and "+
		"Ready become True, and until then their messages name the child that they are about", func(t *testing.T) {
		waitForClusterReady(t, sample, cluster.Metadata.Generation, clusterReadyTimeout)
		ready = true
	})
	if !ready {
		t.Fatal("the cluster did not become ready, so nothing else can be verified")
	}
	t.Logf("the cluster became ready %v after the sample was applied", time.Since(applied).Round(time.Second))
	logResourceUsage(t)

	t.Run("[CLUSTER-163] with every member of etcd ready and answering, EtcdMembersHealthy is True within one minute",
		func(t *testing.T) {
			wait.Poll{What: fmt.Sprintf("the condition EtcdMembersHealthy of the Cluster object %s", sample.name),
				Within: clusterWithin, Every: 5 * time.Second}.Until(t, func() (bool, string) {
				c, ok := readCluster(t, sample.name)
				if !ok {
					t.Fatalf("the Cluster object %s is gone", sample.name)
				}
				condition := conditionOf(c.Status.Conditions, "EtcdMembersHealthy")
				return condition.Status == "True" && condition.Reason == "MembersHealthy", condition.String()
			})
		})

	// The Etcd object reports the database within five minutes of the size (ETCD-234), and the Cluster object copies
	// it within a minute, so the wait is that much longer than the others.
	t.Run("[CLUSTER-161] with a small database, EtcdDatabaseSizeWithinLimit is True with the reason WithinLimit",
		func(t *testing.T) {
			wait.Poll{What: fmt.Sprintf("the condition EtcdDatabaseSizeWithinLimit of the Cluster object %s",
				sample.name), Within: 6 * time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
				c, ok := readCluster(t, sample.name)
				if !ok {
					t.Fatalf("the Cluster object %s is gone", sample.name)
				}
				condition := conditionOf(c.Status.Conditions, "EtcdDatabaseSizeWithinLimit")
				return condition.Status == "True" && condition.Reason == "WithinLimit", condition.String()
			})
		})

	t.Run("[CLUSTER-141] DataEncrypted becomes True with the reason Encrypted of the condition of the ControlPlane "+
		"object, and names that condition in its message", func(t *testing.T) {
		want := fmt.Sprintf("The condition DataEncrypted of the ControlPlane object %s is True with the reason "+
			"Encrypted.", sample.name)
		wait.Poll{What: fmt.Sprintf("the condition DataEncrypted of the Cluster object %s", sample.name),
			Within: dataEncryptedWithin, Every: 10 * time.Second}.Until(t, func() (bool, string) {
			c, ok := readCluster(t, sample.name)
			if !ok {
				t.Fatalf("the Cluster object %s is gone", sample.name)
			}
			condition := conditionOf(c.Status.Conditions, "DataEncrypted")
			return condition.Status == "True" && condition.Reason == "Encrypted" && condition.Message == want,
				condition.String()
		})
	})

	admin := startAdminClientOf(t, sample.name)
	t.Cleanup(func() {
		if t.Failed() {
			collectWorkloadDiagnostics(t, admin)
		}
	})

	t.Run("[CLUSTER-022] kubectl get nodes with the kubeconfig of <cluster>-kubeconfig shows the declared nodes, all "+
		"ready, through the Service <cluster>-apiserver, and no Secret or Service is owned by the Cluster object",
		func(t *testing.T) {
			verifyClusterNodes(t, sample, admin)
		})

	t.Run("[CLUSTER-040] [CLUSTER-041] spec.replicas of the NodePool object changed directly is put back within one "+
		"minute, and its annotation, spec.controlPlaneEndpoint, and the kubeconfig are left", func(t *testing.T) {
		verifyClusterPutsBack(t, sample, cluster.Metadata.Generation)
	})

	createEchoServers(t, admin, clusterEchoNamespace)
	t.Run("[CLUSTER-072] with Ready True and no plugin that the test installs, a Pod on each node reaches the Pod on "+
		"the other node through the name of a Service", func(t *testing.T) {
		verifyClusterServiceNetwork(t, admin)
	})

	t.Run("[CLUSTER-090] [CLUSTER-091] [CLUSTER-092] [CLUSTER-093] deleting the Cluster object, while a "+
		"PodDisruptionBudget allows no eviction, deletes every child within one minute, with Ready Deleting naming "+
		"the children left, and the children, the virtual machines, the Secrets, the Services, and the claims of the "+
		"data disks are gone before the Cluster object", func(t *testing.T) {
		verifyClusterDeletion(t, sample, admin)
	})
}

// startCluster applies a Cluster object of readClusterSample in etcdNamespace, and the namespace, and returns the
// Cluster object as it was created and when it was applied. It does not wait for the cluster. When the test ends, it
// deletes the Cluster object if it still exists, and before that, if the test failed, logs the objects of the
// cluster. A cleanup that the test registers later runs before both. Last, it waits until the Pods of the virtual
// machines of the cluster are gone.
func startCluster(t *testing.T, sample clusterSample) (clusterObject, time.Time) {
	t.Helper()
	applyManagementObject(t, map[string]any{
		"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": etcdNamespace},
	})
	// Registered first, this runs last: after the Cluster object is gone, the Pods of its virtual machines are gone
	// too, so that the next test does not start a cluster while their memory is still requested.
	t.Cleanup(func() {
		waitForVirtualMachinePodsGone(t, sample.name, clusterReleaseTimeout)
	})
	// When the test ends before it deleted the Cluster object, the Cluster object is deleted with its children.
	t.Cleanup(func() {
		if out, err := output(kubectl("-n", etcdNamespace, "delete", "cluster", sample.name, "--ignore-not-found",
			"--timeout=15m")); err != nil {
			t.Logf("the Cluster object %s could not be deleted: %v\n%s", sample.name, err, out)
		}
	})
	t.Cleanup(func() {
		if t.Failed() {
			collectClusterDiagnostics(t)
		}
	})
	applyManagementObject(t, sample.object)
	applied := time.Now()
	cluster, ok := readCluster(t, sample.name)
	if !ok {
		t.Fatalf("the Cluster object %s does not exist after it was applied", sample.name)
	}
	logResourceUsage(t)
	return cluster, applied
}

// childField is a field of a child that CLUSTER-021 gives a value.
type childField struct {
	kind, name string
	path       []string
	want       any
	wantOK     bool
}

// clusterChildFields returns the rows of the table of CLUSTER-021 for a Cluster object as the API server returned it.
func clusterChildFields(sample clusterSample, cluster map[string]any) []childField {
	from := func(path ...string) (any, bool) { return fieldAt(cluster, append([]string{"spec"}, path...)...) }
	var fields []childField
	add := func(kind, name string, path []string, want any, wantOK bool) {
		fields = append(fields, childField{kind: kind, name: name, path: path, want: want, wantOK: wantOK})
	}
	for _, row := range []struct {
		child, cluster []string
	}{
		{[]string{"version"}, []string{"etcd", "version"}},
		{[]string{"replicas"}, []string{"etcd", "replicas"}},
		{[]string{"bootImage"}, []string{"etcd", "bootImage"}},
		{[]string{"dataDisk"}, []string{"etcd", "dataDisk"}},
		{[]string{"loginPasswordSecretKeySelector"}, []string{"etcd", "loginPasswordSecretKeySelector"}},
	} {
		want, ok := from(row.cluster...)
		add("Etcd", sample.name, append([]string{"spec"}, row.child...), want, ok)
	}
	for _, row := range []struct {
		child, cluster []string
	}{
		{[]string{"version"}, []string{"version"}},
		{[]string{"replicas"}, []string{"controlPlane", "replicas"}},
		{[]string{"network", "serviceCIDR"}, []string{"network", "serviceCIDR"}},
		{[]string{"network", "podCIDR"}, []string{"network", "podCIDR"}},
		{[]string{"network", "plugin"}, []string{"network", "plugin"}},
	} {
		want, ok := from(row.cluster...)
		add("ControlPlane", sample.name, append([]string{"spec"}, row.child...), want, ok)
	}
	add("ControlPlane", sample.name, []string{"spec", "etcdRef", "name"}, sample.name, true)
	entries, _ := from("nodePools")
	list, _ := entries.([]any)
	for _, entry := range list {
		name, _ := fieldAt(entry, "name")
		pool := fmt.Sprintf("%s-%v", sample.name, name)
		add("NodePool", pool, []string{"spec", "controlPlaneRef", "name"}, sample.name, true)
		for _, field := range []string{"replicas", "bootImage"} {
			want, ok := fieldAt(entry, field)
			add("NodePool", pool, []string{"spec", field}, want, ok)
		}
	}
	return fields
}

// verifyClusterChildren verifies CLUSTER-020, CLUSTER-021, and CLUSTER-112: within one minute after the sample was
// applied, the Etcd and the ControlPlane object <cluster> and the NodePool object <cluster>-<pool> exist, each with an
// owner reference to the Cluster object as its controller, and with the values of the table of CLUSTER-021, among
// them the network plugin of the sample, Cilium, in the ControlPlane object.
func verifyClusterChildren(t *testing.T, sample clusterSample, cluster clusterObject, applied time.Time) {
	t.Helper()
	children := map[string]map[string]any{}
	wait.Poll{What: fmt.Sprintf("the children %v of the Cluster object", sample.children()), Within: clusterWithin,
		Every: 2 * time.Second, Since: applied}.Until(t, func() (bool, string) {
		var missing []string
		for _, child := range sample.children() {
			kind, name, _ := strings.Cut(child, " ")
			if obj := managementObject(t, kind, name); obj != nil {
				children[child] = obj
			} else {
				missing = append(missing, child)
			}
		}
		return len(missing) == 0, fmt.Sprintf("missing: %v", missing)
	})
	t.Logf("the children %v exist %v after the sample was applied", sample.children(),
		time.Since(applied).Round(time.Second))

	for child, obj := range children {
		refs, _ := fieldAt(obj, "metadata", "ownerReferences")
		owned := false
		list, _ := refs.([]any)
		for _, ref := range list {
			kind, _ := fieldAt(ref, "kind")
			uid, _ := fieldAt(ref, "uid")
			controller, _ := fieldAt(ref, "controller")
			apiVersion, _ := fieldAt(ref, "apiVersion")
			owned = owned || (kind == "Cluster" && uid == cluster.Metadata.UID && controller == true &&
				apiVersion == "kubernetesimal.kkohtaka.org/v1alpha1")
		}
		if !owned {
			t.Errorf("the %s is not owned by the Cluster object %s as its controller: %s", child, sample.name,
				describeField(refs, refs != nil))
		}
	}

	stored := managementObject(t, "cluster", sample.name)
	for _, f := range clusterChildFields(sample, stored) {
		got, ok := fieldAt(children[f.kind+" "+f.name], f.path...)
		if ok != f.wantOK || !reflect.DeepEqual(got, f.want) {
			t.Errorf("%s of the %s %s is %s, want %s", strings.Join(f.path, "."), f.kind, f.name,
				describeField(got, ok), describeField(f.want, f.wantOK))
		}
	}
	if plugin, _ := fieldAt(children["ControlPlane "+sample.name], "spec", "network", "plugin"); plugin != "Cilium" {
		t.Errorf("the ControlPlane object has the network plugin %v, want Cilium as the sample says", plugin)
	}
}

// clusterReasonChild names, for each reason of Available and Ready that names a child, the kind of that child.
var clusterReasonChild = map[string]string{
	"EtcdNotReady":             "Etcd",
	"ControlPlaneNotAvailable": "ControlPlane",
	"AddonsNotReady":           "ControlPlane",
	"TunnelNotReady":           "ControlPlane",
	"NoNodes":                  "ControlPlane",
	"NodePoolNotReady":         "NodePool",
}

// checkClusterMessage checks CLUSTER-073 on a condition of the Cluster object that is not True: its reason is one of
// those that a cluster on its way to Ready has, and its message names the kind and the name of the child of the
// reason. It returns the problem, or "".
func checkClusterMessage(sample clusterSample, c objectCondition) string {
	if c.Status == "" || c.Status == "True" {
		return ""
	}
	kind, ok := clusterReasonChild[c.Reason]
	if !ok {
		return fmt.Sprintf("the condition %s has the reason %s, which a new cluster does not have", c.Type, c.Reason)
	}
	names := []string{sample.name}
	if kind == "NodePool" {
		names = sample.poolOrder
	}
	for _, name := range names {
		if strings.Contains(c.Message, fmt.Sprintf("%s object %s ", kind, name)) {
			return ""
		}
	}
	return fmt.Sprintf("the message of the condition %s with the reason %s does not name the %s object %v: %q",
		c.Type, c.Reason, kind, names, c.Message)
}

// waitForClusterReady verifies CLUSTER-071 to CLUSTER-073 while the cluster comes up: the Cluster object keeps the
// generation that it was created with, Available and Ready become True with the reasons ControlPlaneAvailable and
// ClusterReady for that generation, and until then every message names the child of its reason.
func waitForClusterReady(t *testing.T, sample clusterSample, generation int64, timeout time.Duration) {
	t.Helper()
	problems := map[string]bool{}
	reasons := []string{}
	wait.Poll{What: fmt.Sprintf("the Cluster object %s to become ready", sample.name), Within: timeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		c, ok := readCluster(t, sample.name)
		if !ok {
			t.Fatalf("the Cluster object %s is gone", sample.name)
		}
		if c.Metadata.Generation != generation {
			problems[fmt.Sprintf("the Cluster object has the generation %d, not %d as it was created",
				c.Metadata.Generation, generation)] = true
		}
		ready := conditionOf(c.Status.Conditions, "Ready")
		available := conditionOf(c.Status.Conditions, "Available")
		for _, condition := range []objectCondition{ready, available} {
			if problem := checkClusterMessage(sample, condition); problem != "" {
				problems[problem] = true
			}
		}
		if ready.Reason != "" && (len(reasons) == 0 || reasons[len(reasons)-1] != ready.Reason) {
			reasons = append(reasons, ready.Reason)
		}
		done := ready.Status == "True" && ready.Reason == "ClusterReady" && ready.ObservedGeneration == generation &&
			available.Status == "True" && available.Reason == "ControlPlaneAvailable" &&
			available.ObservedGeneration == generation
		return done, c.String()
	})
	t.Logf("the reasons of Ready were, in this order: %v", reasons)
	for _, problem := range slices.Sorted(mapKeys(problems)) {
		t.Error(problem)
	}
}

// mapKeys returns the keys of a set.
func mapKeys(set map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range set {
			if !yield(key) {
				return
			}
		}
	}
}

// verifyClusterNodes verifies CLUSTER-022 with the client of startAdminClientOf, which has nothing but the Secret
// <cluster>-kubeconfig: its server is the Service <cluster>-apiserver, and kubectl get nodes there shows the nodes of
// the node pools of the sample, as many as it declares, all ready. The Secret <cluster>-ca and the Service exist, and
// no Secret and no Service is owned by the Cluster object.
func verifyClusterNodes(t *testing.T, sample clusterSample, admin clientPod) {
	t.Helper()
	server := strings.TrimSpace(admin.mustRun(t, "cat /tmp/server"))
	if want := fmt.Sprintf("https://%s-apiserver.%s.svc:6443", sample.name, etcdNamespace); server != want {
		t.Errorf("the kubeconfig of %s-kubeconfig names the server %q, want %q", sample.name, server, want)
	}
	out := runWorkload(t, admin, "kubectl get nodes")
	t.Logf("kubectl get nodes with the kubeconfig of %s-kubeconfig:\n%s", sample.name, out)

	nodes := workloadNodes(t, admin)
	var want []string
	for _, pool := range sample.poolOrder {
		want = append(want, workerNodeNames(workerNodes(t, pool))...)
	}
	sort.Strings(want)
	got := slices.Sorted(func(yield func(string) bool) {
		for name := range nodes {
			if !yield(name) {
				return
			}
		}
	})
	if len(got) != sample.nodes() || !slices.Equal(got, want) {
		t.Errorf("the workload cluster has the nodes %v, want the %d nodes %v of the node pools", got, sample.nodes(),
			want)
	}
	for name, node := range nodes {
		if !node.ready() {
			t.Errorf("the node %s is not ready", name)
		}
	}

	for _, object := range [][2]string{
		{"secret", sample.name + "-ca"}, {"secret", sample.name + "-kubeconfig"}, {"service", sample.name + "-apiserver"},
	} {
		if !present(t, object[0], object[1]) {
			t.Errorf("the %s %s does not exist", object[0], object[1])
		}
	}
	owned := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secrets,services", "-o",
		`jsonpath={range .items[*]}{.kind} {.metadata.name} {.metadata.ownerReferences[*].kind}{"\n"}{end}`))
	for _, line := range strings.Split(owned, "\n") {
		if fields := strings.Fields(line); len(fields) > 2 && slices.Contains(fields[2:], "Cluster") {
			t.Errorf("the %s %s is owned by a Cluster object", fields[0], fields[1])
		}
	}
}

// verifyClusterPutsBack verifies CLUSTER-040 and CLUSTER-041 on the first node pool: spec.replicas of the NodePool
// object, changed with another field manager together with an annotation, is the replicas of the entry again within
// one minute, without any change of the Cluster object. The annotation, spec.controlPlaneEndpoint of the ControlPlane
// object, and the contents of the Secret <cluster>-kubeconfig are left. It then waits until the node pool has its
// declared nodes again and the Cluster object is ready.
func verifyClusterPutsBack(t *testing.T, sample clusterSample, generation int64) {
	t.Helper()
	pool := sample.poolOrder[0]
	replicas := sample.pools[pool]
	endpoint, _ := fieldAt(managementObject(t, "controlplane", sample.name), "spec", "controlPlaneEndpoint")
	if endpoint == nil {
		t.Fatalf("the ControlPlane object %s has no spec.controlPlaneEndpoint", sample.name)
	}
	kubeconfig := readSecretData(t, sample.name+"-kubeconfig", "value")

	patch := fmt.Sprintf(`{"metadata": {"annotations": {%q: "kept"}}, "spec": {"replicas": %d}}`,
		clusterDirectAnnotation, replicas+1)
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "nodepool", pool, "--type=merge", "-p", patch))
	patched := time.Now()
	wait.Poll{What: fmt.Sprintf("spec.replicas of the NodePool object %s to be %d again", pool, replicas),
		Within: clusterWithin, Every: time.Second, Since: patched}.Until(t, func() (bool, string) {
		got, _ := fieldAt(managementObject(t, "nodepool", pool), "spec", "replicas")
		return got == float64(replicas), fmt.Sprintf("spec.replicas is %v", got)
	})
	t.Logf("spec.replicas of the NodePool object %s was put back %v after the change", pool,
		time.Since(patched).Round(time.Second))

	wait.Poll{What: fmt.Sprintf("the node pool %s to have its %d nodes, and the cluster to be ready again", pool,
		replicas), Within: clusterSettleTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		nodes := workerNodes(t, pool)
		c, _ := readCluster(t, sample.name)
		ready := conditionOf(c.Status.Conditions, "Ready")
		return len(nodes) == replicas && len(workerNodeNames(nodes)) == replicas && ready.Status == "True" &&
				ready.ObservedGeneration == generation,
			fmt.Sprintf("WorkerNode objects:\n%s\nCluster object: %s", describeWorkerNodes(nodes), c)
	})

	obj := managementObject(t, "nodepool", pool)
	if got, _ := fieldAt(obj, "metadata", "annotations", clusterDirectAnnotation); got != "kept" {
		t.Errorf("the annotation %s of the NodePool object %s is %v, want kept", clusterDirectAnnotation, pool, got)
	}
	if got, _ := fieldAt(obj, "spec", "replicas"); got != float64(replicas) {
		t.Errorf("spec.replicas of the NodePool object %s is %v, want %d", pool, got, replicas)
	}
	if got, _ := fieldAt(managementObject(t, "controlplane", sample.name), "spec",
		"controlPlaneEndpoint"); !reflect.DeepEqual(got, endpoint) {
		t.Errorf("spec.controlPlaneEndpoint of the ControlPlane object is %v, and was %v", got, endpoint)
	}
	if got := readSecretData(t, sample.name+"-kubeconfig", "value"); string(got) != string(kubeconfig) {
		t.Errorf("the contents of the Secret %s-kubeconfig changed", sample.name)
	}
	if c, _ := readCluster(t, sample.name); c.Metadata.Generation != generation {
		t.Errorf("the Cluster object has the generation %d, not %d as it was created", c.Metadata.Generation,
			generation)
	}
}

// verifyClusterServiceNetwork verifies that the workload cluster runs workloads with the plugin that the operator
// installed: a client Pod on each node reaches, through the name of the Service echo of createEchoServers, the Pod of
// echo on the other node.
func verifyClusterServiceNetwork(t *testing.T, admin clientPod) {
	t.Helper()
	echoNodes := map[string]string{}
	for _, p := range workloadPods(t, admin, clusterEchoNamespace) {
		if strings.HasPrefix(p.Metadata.Name, "echo-") {
			echoNodes[p.Metadata.Name] = p.Spec.NodeName
		}
	}
	if len(echoNodes) != 2 || echoNodes["echo-0"] == echoNodes["echo-1"] {
		t.Fatalf("the Pods of echo run on the nodes %v, want one on each of two nodes", echoNodes)
	}
	// Each client runs on the node of one Pod of echo, and has to reach the other.
	others := map[string]string{"client-0": "echo-1", "client-1": "echo-0"}
	nodeOf := map[string]string{"client-0": echoNodes["echo-0"], "client-1": echoNodes["echo-1"]}
	for client := range others {
		applyWorkloadObject(t, admin, map[string]any{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{
				"name": client, "namespace": clusterEchoNamespace, "labels": map[string]string{"role": "client"},
			},
			"spec": map[string]any{
				"nodeName": nodeOf[client], "terminationGracePeriodSeconds": 0,
				"containers": []map[string]any{
					{"name": "shell", "image": etcdClientImage, "command": []string{"sleep", "3600"}},
				},
			},
		})
	}
	runWorkload(t, admin, "kubectl -n "+clusterEchoNamespace+
		" wait pod -l role=client --for=condition=Ready --timeout=5m")

	url := fmt.Sprintf("http://echo.%s.svc.cluster.local:8080/hostname", clusterEchoNamespace)
	script := `i=0
while [ "$i" -lt 5 ]; do
  i=$((i + 1))
  echo "TCP $(curl -sS --max-time 5 ` + url + ` 2>&1)"
done
`
	reached := map[string]bool{}
	wait.Poll{What: "a client Pod on each node to reach the Pod of echo on the other node through " + url,
		Within: clusterServiceTimeout, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		var state []string
		for _, client := range slices.Sorted(func(yield func(string) bool) {
			for c := range others {
				if !yield(c) {
					return
				}
			}
		}) {
			if reached[client] {
				continue
			}
			out := execInWorkloadPod(t, admin, clusterEchoNamespace, client, "shell", script)
			hosts, other := echoHosts(out, "TCP")
			reached[client] = hosts[others[client]] > 0
			state = append(state, fmt.Sprintf("%s on %s, which has to reach %s, was answered by %v, and got %v",
				client, nodeOf[client], others[client], hosts, other))
		}
		return len(reached) == len(others) && reached["client-0"] && reached["client-1"], strings.Join(state, "; ")
	})
}

// clusterRemnants lists the virtual machines, Secrets, Services, and PersistentVolumeClaims of etcdNamespace whose
// names contain the name of the cluster, as "<kind> <name>": those of its etcd members, its control plane, and its
// nodes, and the claims data-<member> of the data disks.
func clusterRemnants(t *testing.T, cluster string) []string {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get",
		"virtualmachineinstances,secrets,services,persistentvolumeclaims", "-o",
		`jsonpath={range .items[*]}{.kind} {.metadata.name}{"\n"}{end}`))
	var remnants []string
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && strings.Contains(fields[1], cluster) {
			remnants = append(remnants, fields[0]+" "+fields[1])
		}
	}
	sort.Strings(remnants)
	return remnants
}

// countKind counts the entries of clusterRemnants of a kind whose names start with a prefix.
func countKind(remnants []string, kind, prefix string) int {
	n := 0
	for _, r := range remnants {
		if strings.HasPrefix(r, kind+" "+prefix) {
			n++
		}
	}
	return n
}

// verifyClusterDeletion verifies CLUSTER-090 to CLUSTER-093. A PodDisruptionBudget of maxUnavailable 0 covers both
// Pods of echo, one on each node, so that a drain of either node could not finish. The Cluster object is deleted with
// an ordinary delete. Within one minute every child is being deleted or gone, and the deletion of the ControlPlane
// object was requested no later than that of a node pool, to the second that the API server records. While the
// Cluster object is being deleted, Ready is False with the reason Deleting once the operator has seen the deletion,
// and its message names every child that still exists. The Cluster object is gone only after its children, the
// virtual machines, the Secrets, the Services, and the claims of the data disks.
func verifyClusterDeletion(t *testing.T, sample clusterSample, admin clientPod) {
	t.Helper()
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
		"metadata": map[string]string{"name": "echo", "namespace": clusterEchoNamespace},
		"spec": map[string]any{
			"maxUnavailable": 0, "selector": map[string]any{"matchLabels": map[string]string{"app": "echo"}},
		},
	})
	wait.Poll{What: "the PodDisruptionBudget echo to allow no disruption of the two Pods of echo",
		Within: clusterWithin, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		out := strings.TrimSpace(runWorkload(t, admin, "kubectl -n "+clusterEchoNamespace+
			" get poddisruptionbudget echo -o jsonpath='{.status.currentHealthy} {.status.disruptionsAllowed}'"))
		return out == "2 0", "currentHealthy and disruptionsAllowed are " + out
	})

	checkBeforeDeletion(t, sample)

	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "cluster", sample.name, "--wait=false"))
	deleted := time.Now()
	children := sample.children()
	deleting := map[string]time.Duration{}
	// requested is the deletionTimestamp of each child that was seen being deleted, which the API server records
	// in seconds, for the order of CLUSTER-091.
	requested := map[string]time.Time{}
	problems := map[string]bool{}
	sawDeleting := false
	wait.Poll{What: fmt.Sprintf("the Cluster object %s to be gone", sample.name), Within: clusterDeletionTimeout,
		Every: time.Second, Since: deleted}.Until(t, func() (bool, string) {
		// The Cluster object is read first: what exists afterwards existed while it did.
		c, exists := readCluster(t, sample.name)
		since := time.Since(deleted)
		var left []string
		for _, child := range children {
			kind, name, _ := strings.Cut(child, " ")
			obj := managementObject(t, kind, name)
			if obj != nil {
				left = append(left, child)
			}
			if _, ok := deleting[child]; ok {
				continue
			}
			if marked, ok := fieldAt(obj, "metadata", "deletionTimestamp"); obj == nil || ok {
				deleting[child] = since
				if at, err := time.Parse(time.RFC3339, fmt.Sprint(marked)); ok && err == nil {
					requested[child] = at
				}
			} else if since > clusterWithin {
				problems[fmt.Sprintf("the %s was not being deleted within %v after the Cluster object", child,
					clusterWithin)] = true
			}
		}
		remnants := clusterRemnants(t, sample.name)
		if !exists {
			if len(left) > 0 || len(remnants) > 0 {
				t.Fatalf("the Cluster object was gone %v after its deletion while these were left: %v %v",
					since.Round(time.Second), left, remnants)
			}
			return true, ""
		}
		ready := conditionOf(c.Status.Conditions, "Ready")
		switch {
		case ready.Reason == "Deleting":
			sawDeleting = true
			for _, child := range left {
				if !strings.Contains(ready.Message, child) {
					problems[fmt.Sprintf("the message of Ready does not name the %s, which is left: %q", child,
						ready.Message)] = true
				}
			}
		case sawDeleting || since > clusterWithin:
			problems[fmt.Sprintf("Ready is %s while the Cluster object is being deleted", ready)] = true
		}
		return false, fmt.Sprintf("%s; children left: %v; others left: %v", c, left, remnants)
	})
	t.Logf("the Cluster object was gone %v after its deletion; its children were being deleted after %v",
		time.Since(deleted).Round(time.Second), deleting)
	if !sawDeleting {
		t.Error("Ready never had the reason Deleting while the Cluster object was being deleted")
	}
	checkDeletionOrder(t, sample, requested)
	for _, problem := range slices.Sorted(mapKeys(problems)) {
		t.Error(problem)
	}
}

// checkDeletionOrder checks the order of CLUSTER-091 in the deletionTimestamps of the children: the deletion of the
// ControlPlane object was requested no later than that of each node pool.
func checkDeletionOrder(t *testing.T, sample clusterSample, requested map[string]time.Time) {
	t.Helper()
	t.Logf("the deletions were requested at %v", requested)
	controlPlane, ok := requested["ControlPlane "+sample.name]
	for _, pool := range sample.poolOrder {
		at, seen := requested["NodePool "+pool]
		switch {
		case !ok || !seen:
			t.Errorf("the deletion of the ControlPlane object and of the NodePool object %s were not both seen, so "+
				"their order is not known: %v", pool, requested)
		case controlPlane.After(at):
			t.Errorf("the deletion of the ControlPlane object was requested at %v, after that of the NodePool object "+
				"%s at %v", controlPlane, pool, at)
		}
	}
}

// checkBeforeDeletion checks that the virtual machines of the etcd members and of the nodes, and the claims of the data
// disks of the members, exist before the Cluster object is deleted, so that their deletion shows something.
func checkBeforeDeletion(t *testing.T, sample clusterSample) {
	t.Helper()
	logMemoryRequests(t)
	waitForEtcdMembers(t, sample.name, sample.etcdReplicas, clusterMembersTimeout)
	before := clusterRemnants(t, sample.name)
	t.Logf("before the deletion: %v", before)
	want := sample.etcdReplicas + sample.nodes()
	if got := countKind(before, "VirtualMachineInstance", sample.name); got != want {
		t.Errorf("%d virtual machines of the cluster exist before the deletion, want %d", got, want)
	}
	if got := countKind(before, "PersistentVolumeClaim", "data-"+sample.name); got != sample.etcdReplicas {
		t.Errorf("%d claims of data disks exist before the deletion, want %d", got, sample.etcdReplicas)
	}
}

// waitForEtcdMembers waits until the Etcd object of a cluster has as many ready members as it declares. The cluster is
// ready with a quorum of them, so a member that cannot be scheduled, for want of memory for one, would otherwise show
// only as a virtual machine too few. While a member is not ready, the wait says why: the phase and the condition Ready
// of the EtcdNode object, and the phase of its VirtualMachineInstance and why it is not scheduled.
func waitForEtcdMembers(t *testing.T, cluster string, replicas int, timeout time.Duration) {
	t.Helper()
	start := time.Now()
	wait.Poll{What: fmt.Sprintf("the %d etcd members of the Etcd object %s to be ready", replicas, cluster),
		Within: timeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		members := etcdMemberStates(t, cluster)
		var waiting []string
		for _, m := range members {
			if !m.ready {
				waiting = append(waiting, m.String())
			}
		}
		if len(members) == replicas && len(waiting) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("%d of %d members exist, these are not ready: %s", len(members), replicas,
			strings.Join(waiting, "; "))
	})
	t.Logf("the %d etcd members of the Etcd object %s were ready %v after the wait began", replicas, cluster,
		time.Since(start).Round(time.Second))
}

// logMemoryRequests logs, for each node of the management cluster, the memory that its Pods request against the
// memory that it can allocate, as kubectl describe node sums them up. The scheduler places a virtual machine by these
// requests, not by the memory in use that logResourceUsage logs. It is for the record only and fails nothing.
func logMemoryRequests(t *testing.T) {
	t.Helper()
	for _, node := range strings.Fields(mustOutput(t, kubectl("get", "nodes", "-o",
		"jsonpath={.items[*].metadata.name}"))) {
		allocatable, err := output(kubectl("get", "node", node, "-o", "jsonpath={.status.allocatable.memory}"))
		if err != nil {
			t.Logf("the allocatable memory of the node %s cannot be read: %v", node, err)
			continue
		}
		described, err := output(kubectl("describe", "node", node))
		if err != nil {
			t.Logf("the node %s cannot be described: %v", node, err)
			continue
		}
		_, allocated, _ := strings.Cut(described, "Allocated resources:")
		requests := "unknown"
		for line := range strings.Lines(allocated) {
			if fields := strings.Fields(line); len(fields) >= 3 && fields[0] == "memory" {
				requests = fields[1] + " " + fields[2]
				break
			}
		}
		t.Logf("the Pods on the node %s request %s of the memory that it can allocate, %s", node, requests,
			strings.TrimSpace(allocatable))
	}
}

// etcdMemberState is an EtcdNode object of a cluster, and the VirtualMachineInstance that it names.
type etcdMemberState struct {
	name, phase string
	ready       bool
	condition   objectCondition
	vmi         string
	vmiPhase    string
	scheduled   objectCondition
}

// String says why the member is not ready, as far as the objects show it.
func (m etcdMemberState) String() string {
	s := fmt.Sprintf("the EtcdNode object %s is %s, %s", m.name, m.phase, m.condition)
	switch {
	case m.vmi == "":
		return s + ", and names no VirtualMachineInstance"
	case m.vmiPhase == "":
		return s + fmt.Sprintf(", and its VirtualMachineInstance %s does not exist", m.vmi)
	case m.scheduled.Type != "" && m.scheduled.Status != "True":
		return s + fmt.Sprintf(", and its VirtualMachineInstance %s is %s and not scheduled: %s", m.vmi, m.vmiPhase,
			m.scheduled)
	default:
		return s + fmt.Sprintf(", and its VirtualMachineInstance %s is %s", m.vmi, m.vmiPhase)
	}
}

// etcdMemberStates reads the EtcdNode objects of the Etcd object of a cluster that are not being deleted, and their
// VirtualMachineInstances.
func etcdMemberStates(t *testing.T, cluster string) []etcdMemberState {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				DeletionTimestamp string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase                     string            `json:"phase"`
				Conditions                []objectCondition `json:"conditions"`
				VirtualMachineInstanceRef *struct {
					Name string `json:"name"`
				} `json:"virtualMachineInstanceRef"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcdnodes", "-l", partOfLabel+"="+cluster, "-o",
		"json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the EtcdNode objects of %s cannot be read: %v", cluster, err)
	}
	var members []etcdMemberState
	for _, item := range list.Items {
		if item.Metadata.DeletionTimestamp != "" {
			continue
		}
		m := etcdMemberState{name: item.Metadata.Name, phase: item.Status.Phase,
			condition: conditionOf(item.Status.Conditions, "Ready")}
		m.ready = m.condition.Status == "True"
		if ref := item.Status.VirtualMachineInstanceRef; ref != nil && !m.ready {
			m.vmi = ref.Name
			m.vmiPhase, m.scheduled = virtualMachineInstanceState(t, ref.Name)
		}
		members = append(members, m)
	}
	return members
}

// virtualMachineInstanceState returns the phase of a VirtualMachineInstance in etcdNamespace and its condition
// PodScheduled, which KubeVirt copies from the Pod of the virtual machine, or an empty phase if it does not exist.
func virtualMachineInstanceState(t *testing.T, name string) (string, objectCondition) {
	t.Helper()
	var vmi struct {
		Status struct {
			Phase      string            `json:"phase"`
			Conditions []objectCondition `json:"conditions"`
		} `json:"status"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", name, "--ignore-not-found",
		"-o", "json"))
	if strings.TrimSpace(raw) == "" {
		return "", objectCondition{}
	}
	if err := json.Unmarshal([]byte(raw), &vmi); err != nil {
		t.Fatalf("the VirtualMachineInstance %s cannot be read: %v", name, err)
	}
	return vmi.Status.Phase, conditionOf(vmi.Status.Conditions, "PodScheduled")
}

// waitForVirtualMachinePodsGone waits until no Pod of a virtual machine of a cluster is left in etcdNamespace. The
// VirtualMachineInstances are gone before the Cluster object, but their Pods, which request the memory of the virtual
// machines, can take longer.
func waitForVirtualMachinePodsGone(t *testing.T, cluster string, timeout time.Duration) {
	t.Helper()
	prefix := "pod/virt-launcher-" + cluster + "-"
	start := time.Now()
	wait.Poll{What: fmt.Sprintf("the Pods of the virtual machines of the cluster %s to be gone", cluster),
		Within: timeout, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		out, err := output(kubectl("-n", etcdNamespace, "get", "pods", "-l", "kubevirt.io=virt-launcher", "-o",
			"name"))
		if err != nil {
			return false, fmt.Sprintf("the Pods cannot be listed: %v: %s", err, out)
		}
		var left []string
		for _, pod := range strings.Fields(out) {
			if strings.HasPrefix(pod, prefix) {
				left = append(left, pod)
			}
		}
		return len(left) == 0, fmt.Sprintf("left: %v", left)
	})
	t.Logf("the Pods of the virtual machines of the cluster %s were gone %v after the test ended", cluster,
		time.Since(start).Round(time.Second))
}
