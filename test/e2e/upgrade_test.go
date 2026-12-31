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

// The test of this file is the end-to-end test of upgrades of the operator (issue #731): it verifies
// docs/specs/upgrade on a cluster that the previous release created. The previous release is the one that
// test/previous-release names, by version and checksums. The test replaces the operator that TestInstall installed with
// that release, creates a Cluster object from the sample of that release, with one etcd member instead of three
// (clusterEtcdReplicas), starts a workload, applies the manifests of this checkout over those of the previous release,
// as a user who upgrades does, and watches the cluster until the upgrade has settled. Last, it changes the number of
// nodes and deletes the cluster. When it ends, the operator of this checkout is installed, as TestInstall left it.
package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/test/e2e/settle"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// previousReleaseFile names the previous release and the checksums of what the test takes from it.
	previousReleaseFile = "test/previous-release"
	// previousInstallURL and previousSampleURL are where the manifests and the sample Cluster object of a release are
	// published, for its version.
	previousInstallURL = "https://github.com/kkohtaka/kubernetesimal/releases/download/%s/install.yaml"
	previousSampleURL  = "https://raw.githubusercontent.com/kkohtaka/kubernetesimal/%s/" + clusterSamplePath
	// previousImage is the repository of the image of the operator that a release publishes.
	previousImage = "ghcr.io/kkohtaka/kubernetesimal/kubernetesimal"

	// upgradeClusterName is the name of the Cluster object of the test.
	upgradeClusterName = "upgrade"
	// upgradeWorkloadNamespace is the namespace of the workload cluster with the workload of the test.
	upgradeWorkloadNamespace = "e2e-upgrade"
	// operatorLease is the Lease of the leader election of the operator (CONF-004).
	operatorLease = "b197ccb6.kkohtaka.org"
	// controlPlaneFieldManager is the field manager under which the operator writes the objects of the control plane
	// into the workload cluster (CP-191), which names the add-ons.
	controlPlaneFieldManager = "kubernetesimal-controlplane-reconciler"

	// upgradeOperatorWithin is the time of UPG-001 within which the Deployment of the new operator is available.
	upgradeOperatorWithin = 5 * time.Minute
	// upgradeSettleWithin is the time of UPG-026 within which an upgrade that replaces no add-on has settled, and
	// upgradeAddonSettleWithin that of UPG-026 and UPG-033 for one that replaces an add-on.
	upgradeSettleWithin      = 10 * time.Minute
	upgradeAddonSettleWithin = 15 * time.Minute
	// upgradeLeaseWithin is the time of UPG-041 after the Pod of the new operator is ready.
	upgradeLeaseWithin = time.Minute
	// upgradeScaleTimeout is how long the node that is added after the upgrade may take to join and be ready.
	upgradeScaleTimeout = nodeJoinTimeout + nodeReadyTimeout
	// upgradeQuietFor is how long the test goes on watching the cluster after the new operator holds the Lease, in
	// which it is settled: the operator writes what a release changes within one minute after it starts (CP-190).
	upgradeQuietFor = 2 * time.Minute
	// upgradeSampleEvery is the least time between two observations of the cluster during the upgrade.
	upgradeSampleEvery = time.Second
)

// previousRelease is the line of test/previous-release.
type previousRelease struct {
	version string
	// checksums are the SHA-256 checksums by the name of what they are of, in hexadecimal.
	checksums map[string]string
}

var (
	releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	releaseSum     = regexp.MustCompile(`^(install\.yaml|image|cluster-sample)=sha256:([0-9a-f]{64})$`)
)

// readPreviousRelease reads test/previous-release: the one line that is not a comment, with the version and the
// checksums of install.yaml, the image, and the sample.
func readPreviousRelease(t *testing.T) previousRelease {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot, previousReleaseFile))
	if err != nil {
		t.Fatalf("%s cannot be read: %v", previousReleaseFile, err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("%s has %d lines that are not comments, want one", previousReleaseFile, len(lines))
	}
	fields := strings.Fields(lines[0])
	r := previousRelease{version: fields[0], checksums: map[string]string{}}
	if !releaseVersion.MatchString(r.version) {
		t.Fatalf("%s names the version %q, which is not vX.Y.Z", previousReleaseFile, r.version)
	}
	for _, field := range fields[1:] {
		m := releaseSum.FindStringSubmatch(field)
		if m == nil {
			t.Fatalf("%s has %q, which is not <name>=sha256:<checksum> of install.yaml, image, or cluster-sample",
				previousReleaseFile, field)
		}
		r.checksums[m[1]] = m[2]
	}
	for _, name := range []string{"install.yaml", "image", "cluster-sample"} {
		if r.checksums[name] == "" {
			t.Fatalf("%s has no checksum of %s", previousReleaseFile, name)
		}
	}
	return r
}

// downloadChecked downloads a URL with hack/e2e/download.sh, which tries again when a download fails, and fails the
// test unless what it downloaded has the SHA-256 checksum want.
func downloadChecked(t *testing.T, url, want string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), filepath.Base(url))
	mustOutput(t, command("hack/e2e/download.sh", url, path))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("%s has the SHA-256 checksum %s, but %s names %s", url, got, previousReleaseFile, want)
	}
	return data
}

// manifestObjects reads the objects of a set of manifests, and returns their names, as "<namespace>/<name>" or
// "<name>", by their kinds.
func manifestObjects(t *testing.T, what string, data []byte) map[string][]string {
	t.Helper()
	byKind := map[string][]string{}
	for _, doc := range regexp.MustCompile(`(?m)^---\s*$`).Split(string(data), -1) {
		raw, err := yaml.YAMLToJSON([]byte(doc))
		if err != nil {
			t.Fatalf("a document of %s is not YAML: %v", what, err)
		}
		var obj struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil || obj.Kind == "" {
			continue
		}
		name := obj.Metadata.Name
		if obj.Metadata.Namespace != "" {
			name = obj.Metadata.Namespace + "/" + name
		}
		byKind[obj.Kind] = append(byKind[obj.Kind], name)
	}
	for kind := range byKind {
		slices.Sort(byKind[kind])
	}
	return byKind
}

// operatorPod is what the test reads of a Pod of the operator.
type operatorPod struct {
	name, uid, image, imageID string
	ready, deleting           bool
	// readySince is the time at which the condition Ready of the Pod became True, if it is True.
	readySince time.Time
}

// readOperatorPods reads the Pods of the operator. It returns an error instead of failing, for the observations of the
// upgrade.
func readOperatorPods() ([]operatorPod, error) {
	raw, err := output(kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector, "-o", "json"))
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, raw)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				UID               string `json:"uid"`
				DeletionTimestamp string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				Conditions        []objectCondition `json:"conditions"`
				ContainerStatuses []struct {
					Name    string `json:"name"`
					ImageID string `json:"imageID"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	var pods []operatorPod
	for _, item := range list.Items {
		p := operatorPod{name: item.Metadata.Name, uid: item.Metadata.UID,
			deleting: item.Metadata.DeletionTimestamp != ""}
		for _, c := range item.Spec.Containers {
			if c.Name == operatorContainerName {
				p.image = c.Image
			}
		}
		for _, c := range item.Status.ContainerStatuses {
			if c.Name == operatorContainerName {
				p.imageID = c.ImageID
			}
		}
		if ready := conditionOf(item.Status.Conditions, "Ready"); ready.Status == "True" {
			p.ready, p.readySince = true, ready.LastTransitionTime
		}
		pods = append(pods, p)
	}
	return pods, nil
}

// operatorLeaseState is what the test reads of the Lease of the leader election of the operator.
type operatorLeaseState struct {
	holder      string
	transitions int
	acquired    time.Time
	renewed     time.Time
}

// readOperatorLease reads the Lease of the leader election of the operator, or returns an error.
func readOperatorLease() (operatorLeaseState, error) {
	raw, err := output(kubectl("-n", operatorNamespace, "get", "lease", operatorLease, "-o", "json"))
	if err != nil {
		return operatorLeaseState{}, fmt.Errorf("%w: %s", err, raw)
	}
	var obj struct {
		Spec struct {
			HolderIdentity   string    `json:"holderIdentity"`
			LeaseTransitions int       `json:"leaseTransitions"`
			AcquireTime      time.Time `json:"acquireTime"`
			RenewTime        time.Time `json:"renewTime"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return operatorLeaseState{}, err
	}
	return operatorLeaseState{holder: obj.Spec.HolderIdentity, transitions: obj.Spec.LeaseTransitions,
		acquired: obj.Spec.AcquireTime, renewed: obj.Spec.RenewTime}, nil
}

// operatorKinds lists the kinds that the operator's CustomResourceDefinitions define, by their plural names with the
// group, as kubectl takes them.
func operatorKinds(t *testing.T) []string {
	t.Helper()
	out := mustOutput(t, kubectl("get", "customresourcedefinitions", "-o",
		`jsonpath={range .items[?(@.spec.group=="kubernetesimal.kkohtaka.org")]}{.metadata.name}{"\n"}{end}`))
	return strings.Fields(out)
}

// installPreviousRelease replaces the operator that TestInstall installed from this checkout with the previous release:
// it deletes everything that the manifests of this checkout created, which no object of the operator's kinds may need
// any more, and applies the install.yaml of the previous release, as a user who installs it does. It waits until the
// Deployment of the operator is available, and checks that its Pod runs the image of the digest that
// test/previous-release names. When the test ends, the manifests of this checkout are applied again, so that the
// tests after it find the operator that TestInstall installed, whatever happened in between.
func installPreviousRelease(t *testing.T, previous previousRelease, install []byte) {
	t.Helper()
	if kinds := operatorKinds(t); len(kinds) > 0 {
		if left := strings.TrimSpace(mustOutput(t, kubectl("get", strings.Join(kinds, ","), "-A", "-o",
			"name"))); left != "" {
			t.Fatalf("objects of the operator's kinds exist, which deleting the operator of this checkout would leave "+
				"without an operator:\n%s", left)
		}
	}
	wantImage := previousImage + ":" + previous.version
	if !strings.Contains(string(install), "image: "+wantImage+"\n") {
		t.Fatalf("the install.yaml of %s does not name the image %s, whose digest %s names", previous.version,
			wantImage, previousReleaseFile)
	}
	file := filepath.Join(t.TempDir(), "install.yaml")
	if err := os.WriteFile(file, install, 0o600); err != nil {
		t.Fatal(err)
	}

	stop := keepOperatorLog(t, "before-installing-the-previous-release")
	mustOutput(t, kubectl("delete", "-k", manifests, "--ignore-not-found", "--wait=true", "--timeout=5m"))
	stop(time.Minute, true)
	// Registered first among the cleanups of the test, this runs last: after the Cluster object is gone.
	t.Cleanup(func() {
		if out, err := output(kubectl("apply", "-k", manifests)); err != nil {
			t.Errorf("the manifests of this checkout could not be applied again: %v\n%s", err, out)
			return
		}
		if out, err := output(kubectl("-n", operatorNamespace, "rollout", "status", "deployment",
			operatorDeployment, "--timeout=5m")); err != nil {
			t.Errorf("the operator of this checkout did not become available again: %v\n%s", err, out)
		}
	})

	t.Logf("the install.yaml of %s is applied", previous.version)
	mustOutput(t, kubectl("apply", "-f", file))
	mustOutput(t, kubectl("-n", operatorNamespace, "rollout", "status", "deployment", operatorDeployment,
		"--timeout=5m"))
	var pods []operatorPod
	wait.Poll{What: "the operator of the previous release to hold its Lease", Within: 2 * time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		var err error
		pods, err = readOperatorPods()
		if err != nil {
			return false, err.Error()
		}
		l, err := readOperatorLease()
		if err != nil {
			return false, err.Error()
		}
		return len(pods) == 1 && pods[0].ready && heldByPod(l.holder, pods[0].name),
			fmt.Sprintf("Pods %+v, Lease held by %q", pods, l.holder)
	})
	if want := "@sha256:" + previous.checksums["image"]; pods[0].image != wantImage ||
		!strings.HasSuffix(pods[0].imageID, want) {
		t.Fatalf("the operator of the previous release runs the image %s (%s), want %s%s", pods[0].image,
			pods[0].imageID, wantImage, want)
	}
	t.Logf("the operator of %s runs in the Pod %s, from %s", previous.version, pods[0].name, pods[0].imageID)
}

// waitForUpgradeClusterReady waits until the Cluster object has Ready and Available True for its generation, and its
// etcd members are all ready.
func waitForUpgradeClusterReady(t *testing.T, sample clusterSample, generation int64) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the Cluster object %s to become ready", sample.name), Within: clusterReadyTimeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		c, ok := readCluster(t, sample.name)
		if !ok {
			t.Fatalf("the Cluster object %s is gone", sample.name)
		}
		ready := conditionOf(c.Status.Conditions, "Ready")
		available := conditionOf(c.Status.Conditions, "Available")
		return ready.Status == "True" && ready.ObservedGeneration == generation && available.Status == "True" &&
			available.ObservedGeneration == generation, c.String()
	})
	waitForEtcdMembers(t, sample.name, sample.etcdReplicas, clusterMembersTimeout)
}

// startUpgradeWorkload starts the workload of the test in a new namespace of the workload cluster: the Deployment echo
// of two Pods of agnhost netexec, one on each node, the Service echo in front of them, and the Pod client, which asks
// the Service for the name of a Pod once a second and prints one line for each request: the time it was sent in
// seconds by its own clock, and OK with the name of the Pod that answered, or FAILED with the error. It waits until
// the client has had its first answer.
func startUpgradeWorkload(t *testing.T, admin clientPod) {
	t.Helper()
	runWorkload(t, admin, "kubectl create namespace "+upgradeWorkloadNamespace)
	waitForWorkloadObject(t, admin, controlPlaneWithin+10*time.Second, "-n", upgradeWorkloadNamespace,
		"serviceaccount default")
	labels := map[string]string{"app": "echo"}
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]string{"name": "echo", "namespace": upgradeWorkloadNamespace},
		"spec": map[string]any{
			"selector": labels, "ports": []map[string]any{{"name": "http", "port": 8080, "protocol": "TCP"}},
		},
	})
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]string{"name": "echo", "namespace": upgradeWorkloadNamespace},
		"spec": map[string]any{
			"replicas": nodePoolReplicas,
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"affinity": map[string]any{"podAntiAffinity": map[string]any{
						"requiredDuringSchedulingIgnoredDuringExecution": []map[string]any{{
							"labelSelector": map[string]any{"matchLabels": labels},
							"topologyKey":   "kubernetes.io/hostname",
						}},
					}},
					"containers": []map[string]any{{
						"name": "echo", "image": tunnelServerImage, "args": []string{"netexec", "--http-port=8080"},
						"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
					}},
				},
			},
		},
	})
	loop := fmt.Sprintf(`while true; do
  sent=$(date +%%s)
  if out=$(curl -sS --max-time 5 http://echo.%s.svc.cluster.local:8080/hostname 2>&1); then
    echo "${sent} OK ${out}"
  else
    echo "${sent} FAILED $(echo "${out}" | tr '\n' ' ')"
  fi
  sleep 1
done`, upgradeWorkloadNamespace)
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": "client", "namespace": upgradeWorkloadNamespace},
		"spec": map[string]any{
			"terminationGracePeriodSeconds": 0,
			"containers": []map[string]any{{
				"name": "client", "image": etcdClientImage, "command": []string{"sh", "-c", loop},
			}},
		},
	})
	runWorkload(t, admin, "kubectl -n "+upgradeWorkloadNamespace+" rollout status deployment/echo --timeout=5m\n"+
		"kubectl -n "+upgradeWorkloadNamespace+" wait pod client --for=condition=Ready --timeout=5m")
	wait.Poll{What: "the client of the workload to reach the Service echo", Within: time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		lines, err := readWorkloadClient(admin)
		if err != nil {
			return false, err.Error()
		}
		for _, l := range lines {
			if l.ok {
				return true, ""
			}
		}
		return false, fmt.Sprintf("the client printed %v", lines)
	})
}

// readWorkloadClient reads what the client of startUpgradeWorkload printed so far, or returns an error, such as when
// the client is gone.
func readWorkloadClient(admin clientPod) ([]probeResult, error) {
	out, err := admin.run("kubectl -n " + upgradeWorkloadNamespace + " logs client --tail=-1")
	if err != nil {
		return nil, err
	}
	var results []probeResult
	for line := range strings.Lines(out) {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(fields) < 2 {
			continue
		}
		sent, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		r := probeResult{sent: sent, ok: fields[1] == "OK"}
		if len(fields) == 3 {
			r.error = fields[2]
		}
		results = append(results, r)
	}
	return results, nil
}

// upgradeObject is what the test compares of an object before and after the upgrade.
type upgradeObject struct {
	uid        string
	generation int64
	// spec is the spec of the object, or the Pod template of a Deployment or a DaemonSet, as JSON.
	spec string
	// conditions are the statuses of the conditions of the object, by their types.
	conditions map[string]string
	// pods are the UIDs of the Pods of a Deployment or a DaemonSet, by their names.
	pods map[string]string
	// replicas is spec.replicas, for an EtcdNodeSet or a WorkerNodeSet.
	replicas int64
	// selector is spec.selector.matchLabels of a Deployment or a DaemonSet.
	selector map[string]string
}

// upgradeNode is what the test reads of a Node object of the workload cluster.
type upgradeNode struct {
	uid, bootID          string
	ready, unschedulable bool
}

// upgradeWorkloadPod is what the test reads of a Pod of the workload cluster.
type upgradeWorkloadPod struct {
	uid      string
	restarts int
	// addon is the "<kind>/<name>" of the add-on that the Pod belongs to, or empty.
	addon string
}

// upgradeSnapshot is the state of the cluster that the test compares before and after the upgrade.
type upgradeSnapshot struct {
	// objects are the Cluster, Etcd, ControlPlane, and NodePool objects, by "<kind> <name>".
	objects map[string]upgradeObject
	// machines are the VirtualMachineInstance, EtcdNode, and WorkerNode objects, by "<kind> <name>", with their UIDs,
	// and for a VirtualMachineInstance its spec.
	machines map[string]upgradeObject
	// sets are the EtcdNodeSet and WorkerNodeSet objects, by "<kind> <name>".
	sets map[string]upgradeObject
	// members are the identifiers of the members of etcd, sorted.
	members []string
	// nodes are the Node objects of the workload cluster, by name.
	nodes map[string]upgradeNode
	// deployments are the Deployments of the control plane, by name, with their Pods.
	deployments map[string]upgradeObject
	// addons are the DaemonSets and Deployments of the add-ons in the workload cluster, by "<kind>/<name>".
	addons map[string]upgradeObject
	// pods are the Pods of the workload cluster, by "<namespace>/<name>".
	pods map[string]upgradeWorkloadPod
	// secrets are the data of the Secrets of UPG-025, as JSON, by name.
	secrets map[string]string
}

// upgradeSecrets are the Secrets of a control plane that UPG-025 names: those of CP-010 to CP-017, and the
// kubeconfig.
func upgradeSecrets(name string) []string {
	var secrets []string
	for _, suffix := range []string{"ca", "proxy", "sa", "apiserver-tls", "front-proxy-client",
		"apiserver-etcd-client", "controller-manager", "scheduler", "kubeconfig"} {
		secrets = append(secrets, name+"-"+suffix)
	}
	return secrets
}

// listJSON runs kubectl get with -o json, and returns the items.
func listJSON(t *testing.T, args ...string) []map[string]any {
	t.Helper()
	raw := mustOutput(t, kubectl(append(args, "-o", "json")...))
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("kubectl %s returned what cannot be read: %v", strings.Join(args, " "), err)
	}
	return list.Items
}

// stringAt returns a field of an object as a string, or "".
func stringAt(obj any, path ...string) string {
	v, _ := fieldAt(obj, path...)
	s, _ := v.(string)
	return s
}

// int64At returns a field of an object as an integer, or 0.
func int64At(obj any, path ...string) int64 {
	v, _ := fieldAt(obj, path...)
	f, _ := v.(float64)
	return int64(f)
}

// jsonAt returns a field of an object as JSON.
func jsonAt(obj any, path ...string) string {
	v, _ := fieldAt(obj, path...)
	raw, _ := json.Marshal(v)
	return string(raw)
}

// conditionStatuses returns the statuses of the conditions of an object by their types.
func conditionStatuses(obj any) map[string]string {
	statuses := map[string]string{}
	list, _ := fieldAt(obj, "status", "conditions")
	items, _ := list.([]any)
	for _, c := range items {
		statuses[stringAt(c, "type")] = stringAt(c, "status")
	}
	return statuses
}

// matchLabels returns spec.selector.matchLabels of an object.
func matchLabels(obj any) map[string]string {
	labels := map[string]string{}
	v, _ := fieldAt(obj, "spec", "selector", "matchLabels")
	m, _ := v.(map[string]any)
	for key, value := range m {
		labels[key], _ = value.(string)
	}
	return labels
}

// hasLabels reports whether an object has all the labels.
func hasLabels(obj any, labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	for key, value := range labels {
		if stringAt(obj, "metadata", "labels", key) != value {
			return false
		}
	}
	return true
}

// writtenBy reports whether a field manager has an entry in metadata.managedFields of an object.
func writtenBy(obj any, manager string) bool {
	v, _ := fieldAt(obj, "metadata", "managedFields")
	entries, _ := v.([]any)
	for _, e := range entries {
		if stringAt(e, "manager") == manager {
			return true
		}
	}
	return false
}

// workloadJSON runs kubectl get with -o json in the workload cluster, and returns the items.
func workloadJSON(t *testing.T, admin clientPod, args string) []map[string]any {
	t.Helper()
	raw := runWorkload(t, admin, "kubectl get "+args+" -o json")
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("kubectl get %s in the workload cluster returned what cannot be read: %v", args, err)
	}
	return list.Items
}

// parseUpgradeNodes reads the Node objects of the workload cluster from kubectl get nodes -o json.
func parseUpgradeNodes(raw string) (map[string]upgradeNode, error) {
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	nodes := map[string]upgradeNode{}
	for _, item := range list.Items {
		unschedulable, _ := fieldAt(item, "spec", "unschedulable")
		nodes[stringAt(item, "metadata", "name")] = upgradeNode{
			uid:           stringAt(item, "metadata", "uid"),
			bootID:        stringAt(item, "status", "nodeInfo", "bootID"),
			ready:         conditionStatuses(item)["Ready"] == "True",
			unschedulable: unschedulable == true,
		}
	}
	return nodes, nil
}

// takeUpgradeSnapshot reads the state of the cluster of the sample that the test compares before and after the
// upgrade.
func takeUpgradeSnapshot(t *testing.T, sample clusterSample, admin, etcdClient clientPod) upgradeSnapshot {
	t.Helper()
	s := upgradeSnapshot{objects: map[string]upgradeObject{}, machines: map[string]upgradeObject{},
		sets: map[string]upgradeObject{}, deployments: map[string]upgradeObject{}, addons: map[string]upgradeObject{},
		pods: map[string]upgradeWorkloadPod{}, secrets: map[string]string{}}
	for _, item := range listJSON(t, "-n", etcdNamespace, "get", "cluster,etcd,controlplane,nodepool") {
		s.objects[stringAt(item, "kind")+" "+stringAt(item, "metadata", "name")] = upgradeObject{
			uid: stringAt(item, "metadata", "uid"), generation: int64At(item, "metadata", "generation"),
			spec: jsonAt(item, "spec"), conditions: conditionStatuses(item),
		}
	}
	prefix := sample.name + "-"
	for _, item := range listJSON(t, "-n", etcdNamespace, "get",
		"virtualmachineinstances,etcdnodes,workernodes,etcdnodesets,workernodesets") {
		name := stringAt(item, "metadata", "name")
		if !strings.HasPrefix(name, prefix) || stringAt(item, "metadata", "deletionTimestamp") != "" {
			continue
		}
		kind := stringAt(item, "kind")
		o := upgradeObject{uid: stringAt(item, "metadata", "uid"), generation: int64At(item, "metadata", "generation")}
		switch kind {
		case "VirtualMachineInstance":
			o.spec = jsonAt(item, "spec")
			s.machines[kind+" "+name] = o
		case "EtcdNodeSet", "WorkerNodeSet":
			o.replicas = int64At(item, "spec", "replicas")
			s.sets[kind+" "+name] = o
		default:
			s.machines[kind+" "+name] = o
		}
	}
	members, err := readMemberList(etcdClient, sample.name, "api-client-"+sample.name)
	if err != nil {
		t.Fatalf("the member list of etcd cannot be read: %v", err)
	}
	for _, m := range members {
		s.members = append(s.members, m.ID)
	}
	slices.Sort(s.members)
	if s.nodes, err = parseUpgradeNodes(runWorkload(t, admin, "kubectl get nodes -o json")); err != nil {
		t.Fatalf("the Node objects cannot be read: %v", err)
	}

	pods := listJSON(t, "-n", etcdNamespace, "get", "pods", "-l", controlPlaneInstanceLabel+"="+sample.name)
	for _, item := range listJSON(t, "-n", etcdNamespace, "get", "deployments", "-l",
		controlPlaneInstanceLabel+"="+sample.name) {
		o := upgradeObject{uid: stringAt(item, "metadata", "uid"), generation: int64At(item, "metadata", "generation"),
			spec: jsonAt(item, "spec", "template"), selector: matchLabels(item), pods: map[string]string{}}
		for _, p := range pods {
			if hasLabels(p, o.selector) && stringAt(p, "metadata", "deletionTimestamp") == "" {
				o.pods[stringAt(p, "metadata", "name")] = stringAt(p, "metadata", "uid")
			}
		}
		s.deployments[stringAt(item, "metadata", "name")] = o
	}

	workloadPods := workloadJSON(t, admin, "pods -A")
	for _, item := range workloadJSON(t, admin, "-n kube-system daemonsets,deployments --show-managed-fields") {
		if !writtenBy(item, controlPlaneFieldManager) {
			continue
		}
		o := upgradeObject{uid: stringAt(item, "metadata", "uid"), generation: int64At(item, "metadata", "generation"),
			spec: jsonAt(item, "spec", "template"), selector: matchLabels(item), pods: map[string]string{}}
		s.addons[stringAt(item, "kind")+"/"+stringAt(item, "metadata", "name")] = o
	}
	for _, p := range workloadPods {
		key := stringAt(p, "metadata", "namespace") + "/" + stringAt(p, "metadata", "name")
		pod := upgradeWorkloadPod{uid: stringAt(p, "metadata", "uid")}
		statuses, _ := fieldAt(p, "status", "containerStatuses")
		list, _ := statuses.([]any)
		for _, c := range list {
			pod.restarts += int(int64At(c, "restartCount"))
		}
		if stringAt(p, "metadata", "namespace") == "kube-system" {
			for name, addon := range s.addons {
				if hasLabels(p, addon.selector) {
					pod.addon = name
					addon.pods[stringAt(p, "metadata", "name")] = pod.uid
				}
			}
		}
		s.pods[key] = pod
	}

	for _, secret := range upgradeSecrets(sample.name) {
		s.secrets[secret] = strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", secret,
			"-o", "jsonpath={.data}")))
	}
	return s
}

// upgradeSample is one observation of the cluster during the upgrade, at a time by the clock of the client with the
// administrator's kubeconfig.
type upgradeSample struct {
	at    int64
	lease operatorLeaseState
	pods  []operatorPod
	// deployment is the Deployment of the operator: whether it is available with Pods of its current template only.
	rolledOut bool
	// vmis are the UIDs of the VirtualMachineInstances of the cluster, by name.
	vmis map[string]string
	// conditions are the statuses of the conditions of the Cluster, Etcd, ControlPlane, and NodePool objects, by
	// "<kind> <name>" and type.
	conditions map[string]map[string]string
	// controlPlaneReplicas and controlPlaneReady are spec.replicas and status.readyReplicas of the ControlPlane
	// object.
	controlPlaneReplicas, controlPlaneReady int64
	// ready are the ready Pods of each component of the control plane that are not being deleted.
	ready map[string]int
	// nodes are the Node objects of the workload cluster.
	nodes map[string]upgradeNode
	// members are the identifiers of the members of etcd that a linearizable member list returned, sorted.
	members []string
	// problems are what could not be read.
	problems []string
}

// observeUpgrade takes an upgradeSample. It fails nothing: what cannot be read is a problem of the sample.
func observeUpgrade(sample clusterSample, admin, etcdClient clientPod, clock func() int64) upgradeSample {
	s := upgradeSample{at: clock(), vmis: map[string]string{}, conditions: map[string]map[string]string{},
		ready: map[string]int{}}
	var err error
	if s.lease, err = readOperatorLease(); err != nil {
		s.problems = append(s.problems, "the Lease of the operator: "+err.Error())
	}
	if s.pods, err = readOperatorPods(); err != nil {
		s.problems = append(s.problems, "the Pods of the operator: "+err.Error())
	}
	if raw, err := output(kubectl("-n", operatorNamespace, "get", "deployment", operatorDeployment, "-o",
		"json")); err != nil {
		s.problems = append(s.problems, "the Deployment of the operator: "+raw)
	} else {
		var d map[string]any
		_ = json.Unmarshal([]byte(raw), &d)
		replicas := int64At(d, "spec", "replicas")
		s.rolledOut = conditionStatuses(d)["Available"] == "True" &&
			int64At(d, "status", "observedGeneration") == int64At(d, "metadata", "generation") &&
			int64At(d, "status", "updatedReplicas") == replicas && int64At(d, "status", "replicas") == replicas &&
			int64At(d, "status", "availableReplicas") == replicas
	}
	list := func(what string, args ...string) []map[string]any {
		raw, err := output(kubectl(append(args, "-o", "json")...))
		if err != nil {
			s.problems = append(s.problems, what+": "+raw)
			return nil
		}
		var l struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			s.problems = append(s.problems, what+": "+err.Error())
		}
		return l.Items
	}
	for _, item := range list("the VirtualMachineInstances", "-n", etcdNamespace, "get", "virtualmachineinstances") {
		if name := stringAt(item, "metadata", "name"); strings.HasPrefix(name, sample.name+"-") {
			s.vmis[name] = stringAt(item, "metadata", "uid")
		}
	}
	for _, item := range list("the objects of the cluster", "-n", etcdNamespace, "get",
		"cluster,etcd,controlplane,nodepool") {
		s.conditions[stringAt(item, "kind")+" "+stringAt(item, "metadata", "name")] = conditionStatuses(item)
		if stringAt(item, "kind") == "ControlPlane" {
			s.controlPlaneReplicas = int64At(item, "spec", "replicas")
			s.controlPlaneReady = int64At(item, "status", "readyReplicas")
		}
	}
	for _, p := range list("the Pods of the control plane", "-n", etcdNamespace, "get", "pods", "-l",
		controlPlaneInstanceLabel+"="+sample.name) {
		if conditionStatuses(p)["Ready"] == "True" && stringAt(p, "metadata", "deletionTimestamp") == "" {
			s.ready[stringAt(p, "metadata", "labels", controlPlaneComponentLabel)]++
		}
	}
	if raw, err := admin.run("kubectl get nodes -o json"); err != nil {
		s.problems = append(s.problems, "the Node objects: "+err.Error())
	} else if s.nodes, err = parseUpgradeNodes(raw); err != nil {
		s.problems = append(s.problems, "the Node objects: "+err.Error())
	}
	if members, err := readMemberList(etcdClient, sample.name, "api-client-"+sample.name); err != nil {
		s.problems = append(s.problems, "the member list of etcd: "+err.Error())
	} else {
		for _, m := range members {
			s.members = append(s.members, m.ID)
		}
		slices.Sort(s.members)
	}
	return s
}

// upgradeRun is what the test saw of the upgrade.
type upgradeRun struct {
	// began is when the manifests were applied, and settled when the upgrade had settled and stayed so, or zero if
	// it did not, by the clock of the client; ended is when the test stopped watching.
	began, settled, ended int64
	// rolledOut is when the Deployment of the operator was first seen available with the new Pod only, or zero.
	rolledOut int64
	// applied is what kubectl apply printed, and applyErr its error.
	applied  string
	applyErr error
	// oldPods are the names of the Pods of the operator of the previous release, and newPod the Pod of the new one.
	oldPods []string
	newPod  operatorPod
	// held is when the new Pod was first seen holding the Lease, or zero.
	held int64
	// oldGone is when no Pod of the previous release was seen any more, or zero.
	oldGone int64
	samples []upgradeSample
	// before and after are the lease before the manifests were applied and after the upgrade had settled.
	leaseBefore, leaseAfter operatorLeaseState
}

// settledAfter reports whether a sample shows the upgrade settled: the Pod of the new operator is ready, no Pod of the
// previous release exists, every object has the conditions that it had before with the same statuses, and the control
// plane has all its replicas ready. A condition that the new release adds to an object does not count, whatever its
// status: verifyUpgradeSettled logs it.
func (r *upgradeRun) settledAfter(s upgradeSample, before upgradeSnapshot) bool {
	if len(s.problems) > 0 || r.newPod.name == "" || !r.newPod.ready {
		return false
	}
	for _, p := range s.pods {
		if slices.Contains(r.oldPods, p.name) {
			return false
		}
	}
	for key, o := range before.objects {
		if !settle.KeepsConditions(o.conditions, s.conditions[key]) {
			return false
		}
	}
	return s.controlPlaneReplicas > 0 && s.controlPlaneReady == s.controlPlaneReplicas
}

// upgradeOperator applies the manifests of this checkout over those of the previous release, and observes the cluster
// until the new Pod has held the Lease for upgradeQuietFor, all the while the upgrade has settled, for at most
// upgradeAddonSettleWithin and upgradeQuietFor. The upgrade settled at the first observation from which on every
// observation showed it settled. It fails nothing: the checks read the run.
func upgradeOperator(t *testing.T, sample clusterSample, admin, etcdClient clientPod, before upgradeSnapshot,
	clock func() int64) *upgradeRun {
	t.Helper()
	r := &upgradeRun{}
	pods, err := readOperatorPods()
	if err != nil {
		t.Fatalf("the Pods of the operator cannot be read: %v", err)
	}
	for _, p := range pods {
		r.oldPods = append(r.oldPods, p.name)
	}
	if r.leaseBefore, err = readOperatorLease(); err != nil {
		t.Fatalf("the Lease of the operator cannot be read: %v", err)
	}
	stop := keepOperatorLog(t, "before-the-upgrade")

	t.Logf("the manifests of this checkout are applied over those of the previous release")
	r.began = clock()
	r.applied, r.applyErr = output(kubectl("apply", "-k", manifests))
	settledSince := int64(0)
	for clock()-r.began < int64((upgradeAddonSettleWithin + upgradeQuietFor).Seconds()) {
		next := time.Now().Add(upgradeSampleEvery)
		s := observeUpgrade(sample, admin, etcdClient, clock)
		r.samples = append(r.samples, s)
		old := false
		for _, p := range s.pods {
			if slices.Contains(r.oldPods, p.name) {
				old = true
			} else if !p.deleting {
				r.newPod = p
			}
		}
		if !old && r.oldGone == 0 && len(s.problems) == 0 {
			r.oldGone = s.at
		}
		if s.rolledOut && !old && r.rolledOut == 0 && r.newPod.ready {
			r.rolledOut = s.at
		}
		switch {
		case !r.settledAfter(s, before):
			settledSince = 0
		case settledSince == 0:
			settledSince = s.at
		}
		if r.newPod.name != "" && heldByPod(s.lease.holder, r.newPod.name) && r.held == 0 {
			r.held = s.at
		}
		// The new operator acts once it holds the Lease, so the cluster is watched for a while after that.
		if settledSince != 0 && r.held != 0 && s.at-r.held >= int64(upgradeQuietFor.Seconds()) {
			r.settled = settledSince
			break
		}
		time.Sleep(time.Until(next))
	}
	r.ended = clock()
	stop(2*time.Minute, true)
	if r.leaseAfter, err = readOperatorLease(); err != nil {
		t.Errorf("the Lease of the operator cannot be read after the upgrade: %v", err)
	}
	t.Logf("the upgrade was watched for %ds in %d observations; it settled after %s", r.ended-r.began,
		len(r.samples), describeSince(r.began, r.settled))
	for _, s := range r.samples {
		if len(s.problems) > 0 {
			t.Logf("at %+ds, these could not be read: %v", s.at-r.began, s.problems)
		}
	}
	return r
}

// describeSince describes the seconds from began to at, or says that at never came.
func describeSince(began, at int64) string {
	if at == 0 {
		return "never"
	}
	return fmt.Sprintf("%ds", at-began)
}

// diffKeys returns the keys of a that b lacks, and those of b that a lacks, as "-<key>" and "+<key>".
func diffKeys[V any](a, b map[string]V) []string {
	var diff []string
	for key := range a {
		if _, ok := b[key]; !ok {
			diff = append(diff, "-"+key)
		}
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			diff = append(diff, "+"+key)
		}
	}
	slices.Sort(diff)
	return diff
}

// newPodLog reads the log of the Pod of the new operator, with the time of each line.
func newPodLog(t *testing.T, pod string) []string {
	t.Helper()
	return strings.Split(mustOutput(t, kubectl("-n", operatorNamespace, "logs", pod, "--all-containers",
		"--timestamps", "--tail=-1")), "\n")
}

// logTime reads the time that kubectl logs --timestamps put in front of a line.
func logTime(line string) (time.Time, bool) {
	stamp, _, _ := strings.Cut(line, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	return at, err == nil
}

// leaseAcquired and workersStarted find the lines of the log of the operator in which it acquired the Lease, and in
// which a controller started its workers.
var (
	leaseAcquired  = regexp.MustCompile(`(?i)successfully acquired lease`)
	workersStarted = regexp.MustCompile(`Starting (workers|Controller)`)
)

// scopeReconcilers are the controllers of the four kinds of the scope of docs/specs/upgrade.
var scopeReconcilers = []string{"cluster-reconciler", "etcd-reconciler", "controlplane-reconciler",
	"nodepool-reconciler"}

// upgradeCase is what the checks of TestOperatorUpgrade read.
type upgradeCase struct {
	previous previousRelease
	// install is the install.yaml of the previous release.
	install    []byte
	sample     clusterSample
	admin      clientPod
	etcdClient clientPod
	// token is a token of a ServiceAccount that the API server issued before the upgrade.
	token string
	run   *upgradeRun
	// before and after are the state of the cluster before the manifests were applied and after the upgrade had
	// settled.
	before, after upgradeSnapshot
	probe         *rollProbe
	// offset is the clock of the client with the administrator's kubeconfig less that of the test, and
	// workloadOffset that clock less the clock of the client of the workload, in seconds.
	offset, workloadOffset int64
	// workloadResults are the requests of the client of the workload, and workloadErr why they could not be read.
	workloadResults []probeResult
	workloadErr     error
	// settleWithin is the time of UPG-026 for the upgrade of the test.
	settleWithin time.Duration
}

// TestOperatorUpgrade verifies docs/specs/upgrade on a cluster of the previous release. See the comment of the file.
func TestOperatorUpgrade(t *testing.T) {
	started := time.Now()
	previous := readPreviousRelease(t)
	t.Logf("the previous release is %s", previous.version)
	install := downloadChecked(t, fmt.Sprintf(previousInstallURL, previous.version),
		previous.checksums["install.yaml"])
	sampleData := downloadChecked(t, fmt.Sprintf(previousSampleURL, previous.version),
		previous.checksums["cluster-sample"])
	installPreviousRelease(t, previous, install)

	sample := parseClusterSampleAs(t, sampleData, upgradeClusterName, clusterEtcdReplicas)
	cluster, applied := startCluster(t, sample)
	waitForUpgradeClusterReady(t, sample, cluster.Metadata.Generation)
	t.Logf("the cluster of %s became ready %v after the sample was applied", previous.version,
		time.Since(applied).Round(time.Second))

	admin := startAdminClientOf(t, sample.name)
	t.Cleanup(func() {
		if t.Failed() {
			collectWorkloadDiagnostics(t, admin)
		}
	})
	etcdClient := startClientPod(t, caSecretOf(sample.name), "api-client-"+sample.name)
	startUpgradeWorkload(t, admin)

	// What UPG-025 uses after the upgrade: a copy of the kubeconfig as it is now, and a token of a ServiceAccount that
	// the API server issues now.
	admin.mustRun(t, "cp /kubeconfig/value /tmp/kubeconfig-before")
	runWorkload(t, admin, "kubectl -n "+upgradeWorkloadNamespace+" create serviceaccount checker")
	token := strings.TrimSpace(runWorkload(t, admin, "kubectl -n "+upgradeWorkloadNamespace+
		" create token checker --duration=2h"))

	logResourceUsage(t)
	logMemoryRequests(t)
	before := takeUpgradeSnapshot(t, sample, admin, etcdClient)
	offset := podClock(t, admin) - time.Now().Unix()
	clock := func() int64 { return time.Now().Unix() + offset }
	workloadOffset := podClock(t, admin) - clientClock(t, admin)
	probe := startRollProbe(t, admin)

	run := upgradeOperator(t, sample, admin, etcdClient, before, clock)
	after := takeUpgradeSnapshot(t, sample, admin, etcdClient)
	probe.stop()
	workloadResults, workloadErr := readWorkloadClient(admin)
	logResourceUsage(t)
	replacedAddons := map[string]bool{}
	for name, o := range before.addons {
		if a, ok := after.addons[name]; ok && a.spec != o.spec {
			replacedAddons[name] = true
		}
	}
	settleWithin := upgradeSettleWithin
	if len(replacedAddons) > 0 {
		settleWithin = upgradeAddonSettleWithin
	}
	t.Logf("the add-ons whose Pod template the new release changed: %v", slices.Sorted(mapKeys(replacedAddons)))
	c := &upgradeCase{previous: previous, install: install, sample: sample, admin: admin, etcdClient: etcdClient,
		token: token, run: run, before: before, after: after, probe: probe, offset: offset,
		workloadOffset: workloadOffset, workloadResults: workloadResults, workloadErr: workloadErr,
		settleWithin: settleWithin}

	t.Run("[UPG-001] applying the manifests of this checkout over those of the previous release succeeds, and within "+
		"five minutes the Deployment of the operator is available with a Pod of this checkout only, under the "+
		"names of the previous release", func(t *testing.T) {
		verifyUpgradeOperator(t, c)
	})

	t.Run("[UPG-004] the Lease of the operator passes once from the Pod of the previous release to the new Pod, "+
		"which starts no controller before it holds the Lease", func(t *testing.T) {
		verifyUpgradeLease(t, c)
	})

	t.Run("[UPG-041] within 60 seconds after the new Pod is ready, it holds the Lease and starts the controllers of "+
		"the Cluster, Etcd, ControlPlane, and NodePool objects", func(t *testing.T) {
		verifyUpgradeLeaseTime(t, c)
	})

	t.Run("[UPG-026] Available of the ControlPlane and the Cluster object stays True throughout, and the upgrade "+
		"has settled within ten minutes, or 15 when an add-on is replaced", func(t *testing.T) {
		verifyUpgradeSettled(t, c)
	})

	t.Run("[UPG-003] the spec and the generation of the Cluster, Etcd, ControlPlane, and NodePool objects are those "+
		"of before the upgrade", func(t *testing.T) {
		verifyUpgradeSpecs(t, c)
	})

	t.Run("[UPG-010] the VirtualMachineInstances of the cluster are the same throughout, by name, UID, and spec, "+
		"and none is migrated", func(t *testing.T) {
		verifyUpgradeVirtualMachines(t, c)
	})

	t.Run("[UPG-011] the EtcdNode, WorkerNode, and Node objects and the members of etcd are the same, by name, UID, "+
		"member identifier, and boot ID", func(t *testing.T) {
		verifyUpgradeMachines(t, c)
	})

	t.Run("[UPG-012] the EtcdNodeSet and the WorkerNodeSet objects are the same, by name, UID, and replicas, and "+
		"no other is created", func(t *testing.T) {
		verifyUpgradeSets(t, c)
	})

	t.Run("[UPG-020] [UPG-021] a Deployment of the control plane changes only when its Pod template does, at most "+
		"once, and each component keeps its replicas ready throughout", func(t *testing.T) {
		verifyUpgradeControlPlane(t, c)
	})

	t.Run("[UPG-022] [UPG-040] a client on new connections to the API server, and a Pod of the workload cluster "+
		"that asks a Service, succeed every time from before the manifests were applied until the upgrade has "+
		"settled, also while no Pod of the operator held the Lease, during which the nodes stayed ready and etcd "+
		"answered", func(t *testing.T) {
		verifyUpgradeRequests(t, c)
	})

	t.Run("[UPG-025] the Secrets of the control plane are the same, and a kubeconfig and a token of a "+
		"ServiceAccount from before the upgrade work after it", func(t *testing.T) {
		verifyUpgradeSecrets(t, c)
	})

	t.Run("[UPG-030] no Pod of the workload cluster other than those of the add-ons is replaced or restarted, and no "+
		"node is cordoned", func(t *testing.T) {
		verifyUpgradeWorkload(t, c)
	})

	t.Run("[UPG-031] [UPG-033] the Pods of an add-on whose Pod template the new release writes as before keep their "+
		"UIDs, and once the upgrade has settled every Pod of every add-on is of its current Pod template and ready",
		func(t *testing.T) {
			verifyUpgradeAddons(t, c)
		})

	t.Run("[UPG-014] a node that is added after the upgrade joins the WorkerNodeSet that exists, and the machines "+
		"that exist are kept", func(t *testing.T) {
		verifyUpgradeScale(t, c)
	})

	t.Logf("TestOperatorUpgrade took %v before the cluster was deleted", time.Since(started).Round(time.Second))
}

// verifyUpgradeOperator checks UPG-001: kubectl apply succeeded, the Deployment of the operator was available with the
// new Pod only within five minutes, and the new manifests keep the namespace, the Deployment, and the
// CustomResourceDefinitions of the previous release.
func verifyUpgradeOperator(t *testing.T, c *upgradeCase) {
	t.Helper()
	if c.run.applyErr != nil {
		t.Errorf("applying the manifests failed: %v\n%s", c.run.applyErr, c.run.applied)
	}
	t.Logf("kubectl apply reported:\n%s", c.run.applied)
	if c.run.rolledOut == 0 || c.run.rolledOut-c.run.began > int64(upgradeOperatorWithin.Seconds()) {
		t.Errorf("the Deployment of the operator was available with the new Pod only after %s, want within %v",
			describeSince(c.run.began, c.run.rolledOut), upgradeOperatorWithin)
	} else {
		t.Logf("the Deployment of the operator was available with the new Pod only after %ds",
			c.run.rolledOut-c.run.began)
	}
	if c.run.newPod.image != "kubernetesimal:e2e" {
		t.Errorf("the new Pod %s runs the image %q, want the image of this checkout", c.run.newPod.name,
			c.run.newPod.image)
	}
	old := manifestObjects(t, "the install.yaml of "+c.previous.version, c.install)
	current := manifestObjects(t, "the manifests of this checkout",
		[]byte(mustOutput(t, kubectl("kustomize", manifests))))
	for _, kind := range []string{"Namespace", "Deployment", "CustomResourceDefinition"} {
		for _, name := range old[kind] {
			if !slices.Contains(current[kind], name) {
				t.Errorf("the %s %s of the previous release is not among the manifests of this checkout: %v",
					kind, name, current[kind])
			}
		}
	}
	if !slices.Contains(old["Deployment"], operatorNamespace+"/"+operatorDeployment) {
		t.Errorf("the previous release has the Deployments %v, not %s/%s", old["Deployment"], operatorNamespace,
			operatorDeployment)
	}
}

// verifyUpgradeLease checks UPG-004: the Lease passed once, from a Pod of the previous release to the new Pod, and
// never back, and the log of the new Pod shows no controller start before it acquired the Lease.
func verifyUpgradeLease(t *testing.T, c *upgradeCase) {
	t.Helper()
	if !heldByPod(c.run.leaseBefore.holder, strings.Join(c.run.oldPods, " ")) {
		t.Errorf("before the upgrade the Lease was held by %q, not by a Pod of the previous release %v",
			c.run.leaseBefore.holder, c.run.oldPods)
	}
	if !heldByPod(c.run.leaseAfter.holder, c.run.newPod.name) {
		t.Errorf("after the upgrade the Lease is held by %q, not by the new Pod %s", c.run.leaseAfter.holder,
			c.run.newPod.name)
	}
	if got := c.run.leaseAfter.transitions - c.run.leaseBefore.transitions; got != 1 {
		t.Errorf("the Lease changed its holder %d times during the upgrade, want once", got)
	}
	heldByNew := false
	for _, s := range c.run.samples {
		isNew := c.run.newPod.name != "" && heldByPod(s.lease.holder, c.run.newPod.name)
		if heldByNew && !isNew && s.lease.holder != "" {
			t.Errorf("at %+ds the Lease was held by %q again, after the new Pod had held it", s.at-c.run.began,
				s.lease.holder)
		}
		heldByNew = heldByNew || isNew
	}
	if c.run.newPod.name == "" {
		t.Fatal("no new Pod of the operator was seen, so its log shows nothing")
	}
	acquired := -1
	for i, line := range newPodLog(t, c.run.newPod.name) {
		if leaseAcquired.MatchString(line) {
			acquired = i
			break
		}
		if workersStarted.MatchString(line) {
			t.Errorf("the new Pod started a controller before it acquired the Lease: %s", line)
		}
	}
	if acquired < 0 {
		t.Errorf("the log of the new Pod %s does not say that it acquired the Lease", c.run.newPod.name)
	}
}

// verifyUpgradeLeaseTime checks UPG-041: the new Pod acquired the Lease, and the controllers of the four kinds of the
// scope started their workers, within 60 seconds after it was ready.
func verifyUpgradeLeaseTime(t *testing.T, c *upgradeCase) {
	t.Helper()
	if !c.run.newPod.ready {
		t.Fatalf("the new Pod %q was never seen ready", c.run.newPod.name)
	}
	ready := c.run.newPod.readySince
	if !heldByPod(c.run.leaseAfter.holder, c.run.newPod.name) {
		t.Fatalf("the Lease is held by %q, not by the new Pod %s", c.run.leaseAfter.holder, c.run.newPod.name)
	}
	// The condition Ready records seconds, so the Pod became ready up to a second after it says.
	if wait := c.run.leaseAfter.acquired.Sub(ready); wait > upgradeLeaseWithin+time.Second {
		t.Errorf("the new Pod acquired the Lease %v after it was ready at %v, want within %v", wait, ready,
			upgradeLeaseWithin)
	} else {
		t.Logf("the new Pod acquired the Lease %v after it was ready", wait.Round(time.Millisecond))
	}
	lines := newPodLog(t, c.run.newPod.name)
	for _, controller := range scopeReconcilers {
		pattern := regexp.MustCompile(`Starting workers.*"controller":\s*"` + controller + `"`)
		found := false
		for _, line := range lines {
			if !pattern.MatchString(line) {
				continue
			}
			found = true
			if at, ok := logTime(line); !ok || at.Sub(ready) > upgradeLeaseWithin+time.Second {
				t.Errorf("the controller %s started its workers at %v, more than %v after the Pod was ready at "+
					"%v", controller, at, upgradeLeaseWithin, ready)
			}
		}
		if !found {
			t.Errorf("the log of the new Pod does not show the controller %s start its workers", controller)
		}
	}
}

// verifyUpgradeSettled checks UPG-026: Available of the ControlPlane and the Cluster object was True in every
// observation, and the upgrade had settled in time.
func verifyUpgradeSettled(t *testing.T, c *upgradeCase) {
	t.Helper()
	controlPlane, clusterKey := "ControlPlane "+c.sample.name, "Cluster "+c.sample.name
	problems := &observedProblems{}
	defer problems.report(t)
	for _, s := range c.run.samples {
		for _, key := range []string{controlPlane, clusterKey} {
			if conditions, ok := s.conditions[key]; ok && conditions["Available"] != "True" {
				problems.add(s.at-c.run.began, "Available of the %s was %q", key, conditions["Available"])
			}
		}
	}
	if c.run.settled == 0 || c.run.settled-c.run.began > int64(c.settleWithin.Seconds()) {
		last := c.run.samples[len(c.run.samples)-1]
		t.Errorf("the upgrade had settled after %s, want within %v; at last the new Pod was %+v, the old Pods "+
			"%v, the conditions %v (before: %v), and the ControlPlane object had %d of %d replicas ready",
			describeSince(c.run.began, c.run.settled), c.settleWithin, c.run.newPod, c.run.oldPods, last.conditions,
			c.before.objects, last.controlPlaneReady, last.controlPlaneReplicas)
	}
	if c.run.settled != 0 {
		last := c.run.samples[len(c.run.samples)-1]
		for _, key := range slices.Sorted(maps.Keys(c.before.objects)) {
			before, after := c.before.objects[key].conditions, last.conditions[key]
			for _, conditionType := range settle.Added(before, after) {
				t.Logf("the %s has the condition %s, which it did not have before the upgrade, with the status %q",
					key, conditionType, after[conditionType])
			}
		}
	}
	cluster, _ := readCluster(t, c.sample.name)
	if ready := conditionOf(cluster.Status.Conditions, "Ready"); ready.Status != "True" {
		t.Errorf("the Cluster object is not ready after the upgrade: %s", ready)
	}
}

// verifyUpgradeSpecs checks UPG-003: the spec, the generation, and the UID of the Cluster, Etcd, ControlPlane, and
// NodePool objects are those of before.
func verifyUpgradeSpecs(t *testing.T, c *upgradeCase) {
	t.Helper()
	if diff := diffKeys(c.before.objects, c.after.objects); len(diff) > 0 || len(c.before.objects) != 3+len(c.sample.pools) {
		t.Errorf("the objects of the cluster changed: %v; before: %v", diff, slices.Sorted(mapKeysOf(c.before.objects)))
	}
	for key, o := range c.before.objects {
		a := c.after.objects[key]
		if a.spec != o.spec || a.generation != o.generation || a.uid != o.uid {
			t.Errorf("the %s changed: generation %d, spec %s, UID %s before; generation %d, spec %s, UID %s after",
				key, o.generation, o.spec, o.uid, a.generation, a.spec, a.uid)
		}
	}
}

// verifyUpgradeVirtualMachines checks UPG-010: every observation saw the VirtualMachineInstances of before, by name and
// UID, they have their specs of before, and none was migrated.
func verifyUpgradeVirtualMachines(t *testing.T, c *upgradeCase) {
	t.Helper()
	want := map[string]string{}
	for key, o := range c.before.machines {
		if name, ok := strings.CutPrefix(key, "VirtualMachineInstance "); ok {
			want[name] = o.uid
		}
	}
	if len(want) != c.sample.etcdReplicas+c.sample.nodes() {
		t.Errorf("the cluster had %d VirtualMachineInstances before the upgrade, want %d: %v", len(want),
			c.sample.etcdReplicas+c.sample.nodes(), want)
	}
	problems := &observedProblems{}
	for _, s := range c.run.samples {
		if len(s.vmis) > 0 && !reflect.DeepEqual(s.vmis, want) {
			problems.add(s.at-c.run.began, "the VirtualMachineInstances were %v, and before the upgrade %v", s.vmis,
				want)
		}
	}
	problems.report(t)
	for key, o := range c.before.machines {
		if !strings.HasPrefix(key, "VirtualMachineInstance ") {
			continue
		}
		if a := c.after.machines[key]; a.uid != o.uid || a.spec != o.spec {
			t.Errorf("the %s changed: UID %s and spec %s before, UID %s and spec %s after", key, o.uid, o.spec,
				a.uid, a.spec)
		}
	}
	for _, item := range listJSON(t, "-n", etcdNamespace, "get", "virtualmachineinstancemigrations") {
		t.Errorf("a VirtualMachineInstance was migrated: %s", jsonAt(item, "spec"))
	}
}

// verifyUpgradeMachines checks UPG-011: the EtcdNode, WorkerNode, and Node objects and the members of etcd are those of
// before.
func verifyUpgradeMachines(t *testing.T, c *upgradeCase) {
	t.Helper()
	for key, o := range c.before.machines {
		if strings.HasPrefix(key, "VirtualMachineInstance ") {
			continue
		}
		if a, ok := c.after.machines[key]; !ok || a.uid != o.uid {
			t.Errorf("the %s with the UID %s is gone or has another UID: %+v", key, o.uid, a)
		}
	}
	if diff := diffKeys(c.before.machines, c.after.machines); len(diff) > 0 {
		t.Errorf("the machines of the cluster changed: %v", diff)
	}
	if !slices.Equal(c.before.members, c.after.members) || len(c.before.members) != c.sample.etcdReplicas {
		t.Errorf("the members of etcd were %v before the upgrade and are %v after", c.before.members, c.after.members)
	}
	problems := &observedProblems{}
	for _, s := range c.run.samples {
		if s.members != nil && !slices.Equal(s.members, c.before.members) {
			problems.add(s.at-c.run.began, "the members of etcd were %v, and before the upgrade %v", s.members,
				c.before.members)
		}
	}
	problems.report(t)
	if len(c.before.nodes) != c.sample.nodes() {
		t.Errorf("the workload cluster had %d nodes before the upgrade, want %d", len(c.before.nodes), c.sample.nodes())
	}
	for name, n := range c.before.nodes {
		if a, ok := c.after.nodes[name]; !ok || a.uid != n.uid || a.bootID != n.bootID {
			t.Errorf("the node %s had the UID %s and the boot ID %s before the upgrade, and has %+v after", name,
				n.uid, n.bootID, a)
		}
	}
	if diff := diffKeys(c.before.nodes, c.after.nodes); len(diff) > 0 {
		t.Errorf("the nodes of the workload cluster changed: %v", diff)
	}
}

// verifyUpgradeSets checks UPG-012: the EtcdNodeSet and WorkerNodeSet objects are those of before, by name, UID, and
// replicas, and there is no other.
func verifyUpgradeSets(t *testing.T, c *upgradeCase) {
	t.Helper()
	if diff := diffKeys(c.before.sets, c.after.sets); len(diff) > 0 {
		t.Errorf("the sets changed: %v", diff)
	}
	kinds := map[string]int{}
	for key, o := range c.before.sets {
		kind, _, _ := strings.Cut(key, " ")
		kinds[kind]++
		if a := c.after.sets[key]; a.uid != o.uid || a.replicas != o.replicas {
			t.Errorf("the %s had the UID %s and %d replicas before the upgrade, and has %+v after", key, o.uid,
				o.replicas, a)
		}
	}
	if kinds["EtcdNodeSet"] != 1 || kinds["WorkerNodeSet"] != len(c.sample.pools) {
		t.Errorf("the cluster had the sets %v before the upgrade, want one EtcdNodeSet and one WorkerNodeSet "+
			"for each node pool", slices.Sorted(mapKeysOf(c.before.sets)))
	}
}

// verifyUpgradeControlPlane checks UPG-020 and UPG-021: a Deployment of the control plane whose Pod template is that of
// before kept its generation and its Pods, one with another Pod template changed once, and every observation saw
// spec.replicas ready Pods of each component.
func verifyUpgradeControlPlane(t *testing.T, c *upgradeCase) {
	t.Helper()
	if len(c.before.deployments) != 3 {
		t.Errorf("the control plane had the Deployments %v, want three", slices.Sorted(mapKeysOf(c.before.deployments)))
	}
	for name, o := range c.before.deployments {
		a := c.after.deployments[name]
		switch {
		case a.spec == o.spec && (a.generation != o.generation || !reflect.DeepEqual(a.pods, o.pods)):
			t.Errorf("the Deployment %s has the Pod template of before the upgrade, but went from generation %d "+
				"to %d, and from the Pods %v to %v", name, o.generation, a.generation, o.pods, a.pods)
		case a.spec != o.spec && a.generation != o.generation+1:
			t.Errorf("the Deployment %s got another Pod template and went from generation %d to %d, want once",
				name, o.generation, a.generation)
		case a.spec != o.spec:
			t.Logf("the new release changed the Pod template of the Deployment %s", name)
		}
	}
	problems := &observedProblems{}
	for _, s := range c.run.samples {
		for _, component := range strings.Fields(rollComponents) {
			if s.controlPlaneReplicas > 0 && int64(s.ready[component]) < s.controlPlaneReplicas &&
				!slices.ContainsFunc(s.problems, func(p string) bool { return strings.Contains(p, "control plane") }) {
				problems.add(s.at-c.run.began, "only %d Pods of the %s were ready, want %d", s.ready[component],
					component, s.controlPlaneReplicas)
			}
		}
	}
	problems.report(t)
}

// verifyUpgradeRequests checks UPG-022 and UPG-040: no request of the probe on new connections and of the client of the
// workload failed from before the manifests were applied until the upgrade had settled, and while no Pod of the
// operator held the Lease, etcd answered and the nodes were ready.
func verifyUpgradeRequests(t *testing.T, c *upgradeCase) {
	t.Helper()
	// The whole time that the test watched, which goes on for upgradeQuietFor after the upgrade has settled.
	ended := c.run.ended
	verifyRollProbe(t, c.probe, c.run.began, ended, nil)

	// The window without a holder: from when the Pod of the previous release was no longer seen ready, or gone,
	// until the new Pod acquired the Lease.
	windowStart := int64(0)
	for _, s := range c.run.samples {
		oldReady := false
		for _, p := range s.pods {
			oldReady = oldReady || (slices.Contains(c.run.oldPods, p.name) && p.ready && !p.deleting)
		}
		if !oldReady && len(s.problems) == 0 {
			windowStart = s.at
			break
		}
	}
	windowEnd := c.run.leaseAfter.acquired.Unix() + c.offset
	t.Logf("no Pod of the operator held the Lease from about %+ds to %+ds", windowStart-c.run.began,
		windowEnd-c.run.began)
	if windowStart == 0 || windowEnd < windowStart {
		t.Errorf("the time without a holder of the Lease was not seen: from %d to %d", windowStart, windowEnd)
	}

	var inWindow, workloadInWindow int
	problems := &observedProblems{}
	if c.workloadErr != nil {
		t.Errorf("what the client of the workload printed cannot be read: %v", c.workloadErr)
	}
	// The client asks once a second, so it has asked from before the manifests were applied until the end, unless
	// it was stopped.
	if n := len(c.workloadResults); n == 0 || c.workloadResults[0].sent+c.workloadOffset > c.run.began ||
		c.workloadResults[n-1].sent+c.workloadOffset < ended-10 {
		t.Errorf("the client of the workload did not ask from before the manifests were applied until the end of "+
			"the upgrade: %d requests", n)
	}
	for _, r := range c.workloadResults {
		at := r.sent + c.workloadOffset
		if at < c.run.began || at > ended {
			continue
		}
		if !r.ok {
			t.Errorf("at %+ds the client of the workload did not reach the Service echo: %s", at-c.run.began, r.error)
		}
		if at >= windowStart && at <= windowEnd {
			workloadInWindow++
		}
	}
	for _, s := range c.run.samples {
		if s.at < windowStart || s.at > windowEnd {
			continue
		}
		inWindow++
		if s.members == nil {
			problems.add(s.at-c.run.began, "without a holder of the Lease, etcd did not answer: %v", s.problems)
		}
		if len(s.nodes) != c.sample.nodes() {
			problems.add(s.at-c.run.began, "without a holder of the Lease, the nodes were %v: %v", s.nodes,
				s.problems)
		}
		for name, n := range s.nodes {
			if !n.ready {
				problems.add(s.at-c.run.began, "without a holder of the Lease, the node %s was not ready", name)
			}
		}
	}
	problems.report(t)
	t.Logf("without a holder of the Lease, %d observations of the cluster and %d requests of the workload were "+
		"made", inWindow, workloadInWindow)
	if inWindow == 0 || workloadInWindow == 0 {
		t.Errorf("nothing was observed while no Pod of the operator held the Lease, so this shows nothing")
	}
}

// verifyUpgradeSecrets checks UPG-025: the Secrets of the control plane are those of before, and a kubeconfig and a
// token of a ServiceAccount from before the upgrade work.
func verifyUpgradeSecrets(t *testing.T, c *upgradeCase) {
	t.Helper()
	for name, data := range c.before.secrets {
		if data == "" || c.after.secrets[name] != data {
			t.Errorf("the contents of the Secret %s changed, or it is empty", name)
		}
	}
	out := c.admin.mustRun(t, "KUBECONFIG=/tmp/kubeconfig-before kubectl get namespace "+upgradeWorkloadNamespace+
		" -o name")
	if strings.TrimSpace(out) != "namespace/"+upgradeWorkloadNamespace {
		t.Errorf("the kubeconfig of before the upgrade read %q", out)
	}
	answer := c.admin.mustRun(t, "curl -sS --max-time 10 --cacert /tmp/ca.crt -H 'Authorization: Bearer "+c.token+
		"' "+selfSubjectReview+" \"$(cat /tmp/server)"+selfSubjectReviewPath+"\"")
	if user, _ := reviewedUser(t, answer); user != "system:serviceaccount:"+upgradeWorkloadNamespace+":checker" {
		t.Errorf("the API server took the token of before the upgrade for %q: %s", user, answer)
	}
}

// verifyUpgradeWorkload checks UPG-030: the Pods of the workload cluster that are not of an add-on kept their UIDs and
// restart counts, and no observation saw a node cordoned.
func verifyUpgradeWorkload(t *testing.T, c *upgradeCase) {
	t.Helper()
	workload := 0
	for key, p := range c.before.pods {
		if p.addon != "" {
			continue
		}
		workload++
		if a, ok := c.after.pods[key]; !ok || a.uid != p.uid || a.restarts != p.restarts {
			t.Errorf("the Pod %s had the UID %s and %d restarts before the upgrade, and has %+v after", key, p.uid,
				p.restarts, a)
		}
	}
	// The Pods of echo and the client.
	if workload < nodePoolReplicas+1 {
		t.Errorf("the workload cluster had %d Pods that are not of an add-on, want at least %d", workload,
			nodePoolReplicas+1)
	}
	problems := &observedProblems{}
	for _, s := range c.run.samples {
		for name, n := range s.nodes {
			if n.unschedulable {
				problems.add(s.at-c.run.began, "the node %s was cordoned", name)
			}
		}
	}
	problems.report(t)
}

// verifyUpgradeAddons checks UPG-031 and UPG-033: the Pods of an add-on whose Pod template is that of before kept their
// UIDs, and every add-on runs its current Pod template on every Pod, all ready.
func verifyUpgradeAddons(t *testing.T, c *upgradeCase) {
	t.Helper()
	if len(c.before.addons) == 0 {
		t.Fatal("no add-on of the workload cluster was found, so this shows nothing")
	}
	for name, o := range c.before.addons {
		a, ok := c.after.addons[name]
		if !ok {
			t.Errorf("the add-on %s is gone", name)
			continue
		}
		if a.spec == o.spec && !reflect.DeepEqual(a.pods, o.pods) {
			t.Errorf("the add-on %s has the Pod template of before the upgrade, but its Pods went from %v to "+
				"%v", name, o.pods, a.pods)
		}
	}
	for _, item := range workloadJSON(t, c.admin, "-n kube-system daemonsets,deployments") {
		name := stringAt(item, "kind") + "/" + stringAt(item, "metadata", "name")
		if _, ok := c.before.addons[name]; !ok {
			continue
		}
		current := int64At(item, "status", "observedGeneration") == int64At(item, "metadata", "generation")
		var want, updated, ready, all int64
		if stringAt(item, "kind") == "DaemonSet" {
			want = int64At(item, "status", "desiredNumberScheduled")
			updated = int64At(item, "status", "updatedNumberScheduled")
			ready = int64At(item, "status", "numberReady")
			all = int64At(item, "status", "currentNumberScheduled")
		} else {
			want = int64At(item, "spec", "replicas")
			updated = int64At(item, "status", "updatedReplicas")
			ready = int64At(item, "status", "readyReplicas")
			all = int64At(item, "status", "replicas")
		}
		if !current || want == 0 || updated != want || ready != want || all != want {
			t.Errorf("the add-on %s is not of its current Pod template on every Pod: observed generation "+
				"current %v, %d wanted, %d updated, %d ready, %d in all", name, current, want, updated, ready, all)
		}
	}
}

// verifyUpgradeScale checks UPG-014: one node is added to the first node pool through the Cluster object, and joins the
// WorkerNodeSet that existed, while every machine of before is kept.
func verifyUpgradeScale(t *testing.T, c *upgradeCase) {
	t.Helper()
	pool := c.sample.poolOrder[0]
	replicas := c.sample.pools[pool] + 1
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "cluster", c.sample.name, "--type=json", "-p",
		fmt.Sprintf(`[{"op": "replace", "path": "/spec/nodePools/0/replicas", "value": %d}]`, replicas)))
	cluster, _ := readCluster(t, c.sample.name)
	scaled := time.Now()
	wait.Poll{What: fmt.Sprintf("the node pool %s to have %d ready nodes, and the cluster to be ready", pool,
		replicas), Within: upgradeScaleTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		nodes := workerNodes(t, pool)
		ready := 0
		for _, n := range nodes {
			if n.Metadata.DeletionTimestamp == "" && conditionOf(n.Status.Conditions, "Ready").Status == "True" {
				ready++
			}
		}
		now, _ := readCluster(t, c.sample.name)
		condition := conditionOf(now.Status.Conditions, "Ready")
		return len(nodes) == replicas && ready == replicas && condition.Status == "True" &&
				condition.ObservedGeneration == cluster.Metadata.Generation,
			fmt.Sprintf("WorkerNode objects:\n%s\nCluster object: %s", describeWorkerNodes(nodes), now)
	})
	t.Logf("the node pool %s had %d ready nodes %v after the change", pool, replicas,
		time.Since(scaled).Round(time.Second))
	logResourceUsage(t)
	logMemoryRequests(t)

	scaledUp := takeUpgradeSnapshot(t, c.sample, c.admin, c.etcdClient)
	if diff := diffKeys(c.before.sets, scaledUp.sets); len(diff) > 0 {
		t.Errorf("the sets changed when a node was added: %v", diff)
	}
	for key, o := range c.before.machines {
		if a := scaledUp.machines[key]; a.uid != o.uid {
			t.Errorf("the %s with the UID %s was not kept when a node was added: %+v", key, o.uid, a)
		}
	}
	var set string
	for key := range c.before.sets {
		if name, ok := strings.CutPrefix(key, "WorkerNodeSet "); ok {
			set = name
		}
	}
	for _, item := range listJSON(t, "-n", etcdNamespace, "get", "workernodes", "-l", nodePoolLabel+"="+pool) {
		name := stringAt(item, "metadata", "name")
		if _, existed := c.before.machines["WorkerNode "+name]; existed {
			continue
		}
		owner := ""
		refs, _ := fieldAt(item, "metadata", "ownerReferences")
		list, _ := refs.([]any)
		for _, ref := range list {
			if controller, _ := fieldAt(ref, "controller"); controller == true {
				owner = stringAt(ref, "kind") + " " + stringAt(ref, "name")
			}
		}
		if owner != "WorkerNodeSet "+set {
			t.Errorf("the new WorkerNode %s is controlled by %q, not by the WorkerNodeSet %s that existed", name,
				owner, set)
		} else {
			t.Logf("the new WorkerNode %s is controlled by the WorkerNodeSet %s that existed", name, set)
		}
	}
}

// observedProblems gathers what the observations of the upgrade show wrong, so that a problem that many observations
// show is reported once, with the first and the last of them.
type observedProblems struct {
	order []string
	seen  map[string]*observedProblem
}

// observedProblem is a problem of observedProblems: the seconds since the upgrade began of the first and the last
// observation that showed it, and their number.
type observedProblem struct {
	first, last int64
	count       int
}

// add adds a problem that the observation at seconds since the upgrade began shows.
func (p *observedProblems) add(at int64, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	if p.seen == nil {
		p.seen = map[string]*observedProblem{}
	}
	o, ok := p.seen[message]
	if !ok {
		o = &observedProblem{first: at}
		p.seen[message] = o
		p.order = append(p.order, message)
	}
	o.last = at
	o.count++
}

// report fails the test with each problem, in the order in which they were first seen.
func (p *observedProblems) report(t *testing.T) {
	t.Helper()
	for _, message := range p.order {
		o := p.seen[message]
		t.Errorf("%s: seen %d times, from %+ds to %+ds after the manifests were applied", message, o.count, o.first,
			o.last)
	}
}

// clientClock reads the time in seconds by the clock of the client of the workload, which it writes its times by.
func clientClock(t *testing.T, admin clientPod) int64 {
	t.Helper()
	out := runWorkload(t, admin, "kubectl -n "+upgradeWorkloadNamespace+" exec client -- date +%s")
	now, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		t.Fatalf("the clock of the client of the workload cannot be read: %q", out)
	}
	return now
}

// mapKeysOf returns the keys of a map.
func mapKeysOf[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range m {
			if !yield(key) {
				return
			}
		}
	}
}
