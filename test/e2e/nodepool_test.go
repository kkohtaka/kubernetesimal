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

// The test of this file verifies the end-to-end rows of the plan of docs/specs/nodepool, and the requirements of
// docs/specs/controlplane that need real nodes (CP-162, CP-173, CP-175): a node pool of two nodes of the published
// node image joins a control plane of two replicas on an etcd cluster of one member, as decision D13 of issue #495
// sizes it, and is then changed, replaced, and deleted. nodepool_replacement_test.go has the checks of the replacement
// and what follows it. It needs the operator, which TestInstall installs.
package e2e

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// nodePoolName is the name of the NodePool object of the test, whose nodes boot from the node image.
	nodePoolName = "np"
	// nodePoolReplicas is spec.replicas of that NodePool object (decision D13 of issue #495).
	nodePoolReplicas = 2
	// stockPoolName is the name of the NodePool object whose node boots from the boot image of the etcd members, which
	// has no kubelet, so that it fails the check of NP-020.
	stockPoolName = "np-stock"
	// nodePoolEtcdReplicas is the number of members of the etcd cluster of the control plane of the test (D13).
	nodePoolEtcdReplicas = 1
	// nodePoolLabel is the label of a WorkerNode object whose value is the name of its NodePool object.
	nodePoolLabel = "kubernetesimal.kkohtaka.org/node-pool"
	// nodeImageDockerfile names the node image in its FROM line, by tag and digest.
	nodeImageDockerfile = "hack/e2e/node-image/Dockerfile"
	// nodeImageDefaultUser is the default user of the node image, which is built on Ubuntu (ADR 0014).
	nodeImageDefaultUser = "ubuntu"

	// externalName is a name outside cluster.local whose addresses do not change, for CP-162.
	externalName = "one.one.one.one"

	// nodeJoinTimeout is how long the nodes may take to join once the control plane is available. Issue #508
	// measured 147 seconds to boot and join on the local dev machine.
	nodeJoinTimeout = 15 * time.Minute
	// nodeReadyTimeout is how long a node may take to become ready once it has joined, which includes pulling the
	// images of Cilium, kube-proxy, and the agent.
	nodeReadyTimeout = 10 * time.Minute
	// nodeRemovalTimeout is how long removing nodes may take, their drains included.
	nodeRemovalTimeout = 10 * time.Minute
	// nodePoolWithin is the time within which NP-083 says that something happens.
	nodePoolWithin = time.Minute
	// keptFor is how long the test watches that something stays as it is.
	keptFor = time.Minute
	// clockSlack is what the test allows between its own clock and the clock of the API server of the workload
	// cluster, when it compares a time that it saw with one that the API server recorded.
	clockSlack = 10 * time.Second
)

// nodeImage returns the reference of the node image, as the FROM line of nodeImageDockerfile names it.
func nodeImage(t *testing.T) string {
	t.Helper()
	return nodeImageOf(t, nodeImageDockerfile)
}

// nodeImageOf returns the reference of the image that the FROM line of a Dockerfile names.
func nodeImageOf(t *testing.T, dockerfile string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot, dockerfile))
	if err != nil {
		t.Fatalf("the node image cannot be read: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "FROM" {
			return fields[1]
		}
	}
	t.Fatalf("%s names no image in a FROM line", dockerfile)
	return ""
}

// nodePoolSSHSecrets returns the Secrets of the SSH keys of the nodes of the NodePool object nodePoolName: the key
// pair <name>-ssh-keypair of NP-088, and the host key pair <node>-ssh-host-keypair of NP-087.
func nodePoolSSHSecrets() sshSecrets {
	return sshSecrets{
		keyPair:     nodePoolName + "-ssh-keypair",
		hostKeyPair: func(node string) string { return node + "-ssh-host-keypair" },
	}
}

// poolMachines lists the virtual machines of the nodes of the NodePool object name.
func poolMachines(t *testing.T, name string) []machine {
	t.Helper()
	return machinesWith(t, partOfLabel+"="+name)
}

// createNodePool creates a NodePool object of the control plane of the test, whose nodes boot from the containerDisk
// of an image.
func createNodePool(t *testing.T, name string, replicas int, image string) {
	t.Helper()
	applyManagementObject(t, map[string]any{
		"apiVersion": "kubernetesimal.kkohtaka.org/v1alpha1", "kind": "NodePool",
		"metadata": map[string]any{"name": name, "namespace": etcdNamespace},
		"spec": map[string]any{
			"controlPlaneRef": map[string]string{"name": controlPlaneName},
			"replicas":        replicas,
			"bootImage":       map[string]any{"containerDisk": map[string]string{"image": image}},
		},
	})
}

// setNodePoolReplicas sets spec.replicas of a NodePool object, and returns the generation that the change made.
func setNodePoolReplicas(t *testing.T, name string, replicas int) int64 {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "nodepool", name, "--type=merge",
		"-p", fmt.Sprintf(`{"spec": {"replicas": %d}}`, replicas), "-o", "jsonpath={.metadata.generation}"))
	var generation int64
	if _, err := fmt.Sscan(strings.TrimSpace(out), &generation); err != nil {
		t.Fatalf("the generation of the NodePool object %s cannot be read: %q", name, out)
	}
	return generation
}

// objectCondition is a condition of the status of an object.
type objectCondition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message"`
	ObservedGeneration int64     `json:"observedGeneration"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

// conditionOf returns the condition of a type, or an empty one.
func conditionOf(conditions []objectCondition, conditionType string) objectCondition {
	for _, c := range conditions {
		if c.Type == conditionType {
			return c
		}
	}
	return objectCondition{}
}

// String describes a condition in a line.
func (c objectCondition) String() string {
	return fmt.Sprintf("%s %q (%s, generation %d): %s", c.Type, c.Status, c.Reason, c.ObservedGeneration, c.Message)
}

// nodePoolObject is what the test reads of a NodePool object.
type nodePoolObject struct {
	Metadata struct {
		Generation        int64  `json:"generation"`
		DeletionTimestamp string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Replicas      int               `json:"replicas"`
		ReadyReplicas int               `json:"readyReplicas"`
		Conditions    []objectCondition `json:"conditions"`
	} `json:"status"`
}

// String describes the status of a NodePool object in a line.
func (p nodePoolObject) String() string {
	return fmt.Sprintf("generation %d, %d replicas, %d ready, %s; %s", p.Metadata.Generation, p.Status.Replicas,
		p.Status.ReadyReplicas, conditionOf(p.Status.Conditions, "Ready"),
		conditionOf(p.Status.Conditions, "BootImageUpToDate"))
}

// readNodePool reads a NodePool object of etcdNamespace, and whether it exists.
func readNodePool(t *testing.T, name string) (nodePoolObject, bool) {
	t.Helper()
	var pool nodePoolObject
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "nodepool", name, "--ignore-not-found", "-o", "json"))
	if strings.TrimSpace(raw) == "" {
		return pool, false
	}
	if err := json.Unmarshal([]byte(raw), &pool); err != nil {
		t.Fatalf("the NodePool object %s cannot be read: %v\n%s", name, err, raw)
	}
	return pool, true
}

// workerNode is what the test reads of a WorkerNode object, one node of a node pool.
type workerNode struct {
	Metadata struct {
		Name              string    `json:"name"`
		UID               string    `json:"uid"`
		CreationTimestamp time.Time `json:"creationTimestamp"`
		DeletionTimestamp string    `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Conditions []objectCondition `json:"conditions"`
	} `json:"status"`
}

// workerNodes lists the WorkerNode objects of the NodePool object pool, in the order of their creation.
func workerNodes(t *testing.T, pool string) []workerNode {
	t.Helper()
	var list struct {
		Items []workerNode `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "workernodes", "-l", nodePoolLabel+"="+pool, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the WorkerNode objects of %s cannot be read: %v", pool, err)
	}
	sort.SliceStable(list.Items, func(i, j int) bool {
		return list.Items[i].Metadata.CreationTimestamp.Before(list.Items[j].Metadata.CreationTimestamp)
	})
	return list.Items
}

// workerNodeNames returns the names of WorkerNode objects that are not being deleted.
func workerNodeNames(nodes []workerNode) []string {
	var names []string
	for _, n := range nodes {
		if n.Metadata.DeletionTimestamp == "" {
			names = append(names, n.Metadata.Name)
		}
	}
	return names
}

// describeWorkerNodes describes WorkerNode objects, one a line.
func describeWorkerNodes(nodes []workerNode) string {
	var lines []string
	for _, n := range nodes {
		line := n.Metadata.Name
		if n.Metadata.DeletionTimestamp != "" {
			line += " (being deleted)"
		}
		for _, c := range n.Status.Conditions {
			line += "; " + c.String()
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// workloadNode is what the test reads of a Node object of the workload cluster.
type workloadNode struct {
	Metadata struct {
		Name              string    `json:"name"`
		CreationTimestamp time.Time `json:"creationTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		NodeInfo struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
	} `json:"status"`
}

// ready reports whether a Node object has the condition Ready True.
func (n workloadNode) ready() bool {
	for _, c := range n.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// workloadNodes reads the Node objects of the workload cluster, by name.
func workloadNodes(t *testing.T, admin clientPod) map[string]workloadNode {
	t.Helper()
	var list struct {
		Items []workloadNode `json:"items"`
	}
	raw := runWorkload(t, admin, "kubectl get nodes -o json")
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the Node objects of the workload cluster cannot be read: %v", err)
	}
	nodes := map[string]workloadNode{}
	for _, n := range list.Items {
		nodes[n.Metadata.Name] = n
	}
	return nodes
}

// workloadPod is what the test reads of a Pod of the workload cluster.
type workloadPod struct {
	Metadata struct {
		Name            string `json:"name"`
		OwnerReferences []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		NodeName    string `json:"nodeName"`
		HostNetwork bool   `json:"hostNetwork"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

// ownedBy reports whether a Pod is owned by an object of a kind and a name.
func (p workloadPod) ownedBy(kind, name string) bool {
	for _, o := range p.Metadata.OwnerReferences {
		if o.Kind == kind && o.Name == name {
			return true
		}
	}
	return false
}

// ready reports whether a Pod has the condition Ready True.
func (p workloadPod) ready() bool {
	for _, c := range p.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// workloadPods reads the Pods of a namespace of the workload cluster.
func workloadPods(t *testing.T, admin clientPod, namespace string) []workloadPod {
	t.Helper()
	var list struct {
		Items []workloadPod `json:"items"`
	}
	raw := runWorkload(t, admin, "kubectl -n "+namespace+" get pods -o json")
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the Pods of the namespace %s of the workload cluster cannot be read: %v", namespace, err)
	}
	return list.Items
}

// execInWorkloadPod runs a shell script in a container of a Pod of the workload cluster, through the client with the
// administrator's kubeconfig, and returns what it printed. The test cannot go on when it fails.
func execInWorkloadPod(t *testing.T, admin clientPod, namespace, pod, container, script string) string {
	t.Helper()
	return runWorkload(t, admin, fmt.Sprintf("echo %s | base64 -d >/tmp/exec.sh\n"+
		"kubectl -n %s exec -i %s -c %s -- sh -s </tmp/exec.sh",
		base64.StdEncoding.EncodeToString([]byte(script)), namespace, pod, container))
}

// collectNodePoolDiagnostics logs the objects of the node pools of the test in the management cluster, and the
// virtual machines.
func collectNodePoolDiagnostics(t *testing.T) {
	t.Helper()
	for _, args := range [][]string{
		{"get", "nodepool,workernodedeployment,workernodeset,workernode", "-o", "yaml"},
		{"get", "virtualmachineinstances", "-o", "wide"},
	} {
		out, _ := output(kubectl(append([]string{"-n", etcdNamespace}, args...)...))
		t.Logf("kubectl %s:\n%s", strings.Join(args, " "), out)
	}
}

// collectWorkloadDiagnostics logs the nodes and the Pods of the workload cluster.
func collectWorkloadDiagnostics(t *testing.T, admin clientPod) {
	t.Helper()
	out, err := admin.run("kubectl get nodes -o wide; kubectl get pods -A -o wide; " +
		"kubectl get events -A --sort-by=.lastTimestamp | tail -n 100")
	t.Logf("the nodes, the Pods, and the last events of the workload cluster (%v):\n%s", err, out)
}

// nodePoolSuite is what the checks of TestNodePool share.
type nodePoolSuite struct {
	// admin is the client with the administrator's kubeconfig of the control plane: see startAdminClient.
	admin clientPod
	// tokens watches the bootstrap tokens of the workload cluster since before the control plane became available.
	tokens *tokenWatch
	// availableSince is when the control plane became available, by its condition Available.
	availableSince time.Time
	// image imports the second node image into nodeImageClaim, since imageSince.
	image      *imageImport
	imageSince time.Time
	// claimFingerprint is the fingerprint of the disk image in nodeImageClaim before any node used it.
	claimFingerprint string
	// claimDeleted is whether nodeImageClaim was deleted while nodes used it.
	claimDeleted bool
}

// TestNodePool creates an etcd cluster of one member, a control plane of two replicas on it, and a node pool of one
// node of an image without a kubelet, at the same time, and starts to import a second node image into a
// PersistentVolumeClaim. The control plane has the network plugin Cilium, and the test installs no plugin. Once the
// control plane is available, it creates a node pool of two nodes of the node image. It then verifies what the nodes
// do, and changes, replaces, and deletes the node pools. The checks share the cluster, so their order matters.
func TestNodePool(t *testing.T) {
	startControlPlane(t, nodePoolEtcdReplicas, "Cilium")
	// Registered after the deletion of the control plane, so that the node pools go first: their nodes are drained
	// while the control plane is available.
	t.Cleanup(func() {
		if out, err := output(kubectl("-n", etcdNamespace, "delete", "nodepool", nodePoolName, stockPoolName,
			"--ignore-not-found", "--timeout=10m")); err != nil {
			t.Logf("the NodePool objects could not be deleted: %v\n%s", err, out)
		}
	})
	t.Cleanup(func() {
		if t.Failed() {
			collectNodePoolDiagnostics(t)
		}
	})
	// The claim of the second node image is deleted before the node pools, if a check did not delete it. Nodes that
	// boot from it keep it until they are gone.
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "datavolume,persistentvolumeclaim", nodeImageClaim,
			"--ignore-not-found", "--wait=false"))
	})
	// The import runs while the control plane starts, and installs the Containerized Data Importer first, which CI
	// does not install.
	imageSince := time.Now()
	image := startImageImport(t)
	// The node pool of the image without a kubelet is created right after the control plane, before it is
	// available: the operator waits for it (NP-070).
	createNodePool(t, stockPoolName, 1, bootImage(t))
	waitUntilSettled(t, controlPlaneEtcd, nodePoolEtcdReplicas)

	// The client starts once the Secret of its kubeconfig is there, which can be as late as when the control plane
	// becomes available. The node pool of the node image is created only once the watch of the tokens has listed
	// them, so that the watch sees every token that the operator creates for its nodes (NP-083).
	s := &nodePoolSuite{admin: startAdminClient(t), image: image, imageSince: imageSince}
	t.Cleanup(func() {
		if t.Failed() {
			collectWorkloadDiagnostics(t, s.admin)
		}
	})
	s.tokens = startTokenWatch(t, s.admin)
	status := waitUntilAvailable(t, controlPlaneAvailableTimeout)
	_, _, s.availableSince = status.available()
	firstList := s.tokens.waitForList(t, controlPlaneReplaceTimeout)
	t.Logf("the control plane became available at %v, and the watch of the tokens first listed them at %v",
		s.availableSince, firstList)
	createNodePool(t, nodePoolName, nodePoolReplicas, nodeImage(t))
	logResourceUsage(t)

	if !t.Run("[NP-010] [NP-081] [NP-146] the nodes boot from the containerDisk of the node image by its digest, and "+
		"join the workload cluster with a bootstrap token of their own after they passed the check of their image, "+
		"which with Cilium looks for /opt/cni/bin/portmap",
		func(t *testing.T) {
			verifyNodesJoin(t, s)
		}) {
		t.Fatal("the nodes did not join, so nothing else can be verified")
	}

	t.Run("[NP-083] the bootstrap token of each node is deleted within one minute after the node joined",
		func(t *testing.T) {
			verifyTokensDeleted(t, s)
		})

	t.Run("[NP-086] [NP-087] the login user is the only user that logs in with the key of <name>-ssh-keypair, with "+
		"sudo and without passwords, and each node presents the host key of its <node>-ssh-host-keypair",
		func(t *testing.T) {
			verifyNodeLogin(t, s)
		})

	if !t.Run("[CP-173] [CP-180] with Cilium and no plugin that the test installs, the nodes become ready, and so do "+
		"the agent of the tunnel, kube-proxy, and the Cilium agent on each node, the Cilium operator, both replicas "+
		"of coredns, the node pool, and the condition AddonsReady", func(t *testing.T) {
		verifyNodesReady(t, s)
	}) {
		t.Fatal("the nodes did not become ready, so nothing else can be verified")
	}

	t.Run("[CP-205] with Cilium, the nodes are ready with no other network plugin, and a Pod on each node has an "+
		"address from the range of its node, reaches the Pod on the other node, and reaches a Pod of the management "+
		"cluster with the address of its node", func(t *testing.T) {
		verifyPodNetwork(t, s)
	})

	t.Run("[CP-162] a Pod on each node reaches a Service with TCP and UDP served from both nodes, resolves names of "+
		"Services, of a Pod, and outside the cluster, and reaches the API server with its ServiceAccount",
		func(t *testing.T) {
			verifyServiceNetwork(t, s)
		})

	t.Run("[CP-206] with Cilium, a NetworkPolicy that allows ingress only from Pods with a label keeps out a Pod "+
		"without it on each node and lets in a Pod with it, within one minute after it is created and after it "+
		"changes", func(t *testing.T) {
		verifyNetworkPolicy(t, s)
	})

	t.Run("[CP-252] [CP-253] with Cilium, a host port is reached at the address of its node from a Pod and from the "+
		"network of the other node and from its own node, at 127.0.0.1 from its node, over TCP and UDP, and at its "+
		"hostIP alone, and once its Pods are deleted it is no longer reached over TCP or UDP, and new Pods with it "+
		"are, ten times out of ten", func(t *testing.T) {
		verifyHostPorts(t, s)
	})

	t.Run("[CP-191] [CP-209] with nodes and a running Cilium, the CustomResourceDefinitions of cilium.io and the "+
		"objects of their kinds have no entry of the operator, and every object with one is an object of the "+
		"control plane in the workload cluster", func(t *testing.T) {
		verifyWritesWithCilium(t, s)
	})

	t.Run("[CP-036] a Pod reads the discovery document of the service account issuer, and the public key of "+
		"<name>-sa at its JWKS URL, with only the ca.crt and the token of its ServiceAccount", func(t *testing.T) {
		verifyIssuerDiscoveryFromPod(t, s)
	})

	t.Run("[CP-175] [CP-176] every replica of the API server reaches the kubelets, Pods, a Service, a webhook, and "+
		"an aggregated API server on the nodes through the agents of the nodes, the last two behind Services with a "+
		"selector", func(t *testing.T) {
		verifyTunnelToNodes(t, s)
	})

	t.Run("[CP-193] [CP-194] [CP-195] [CP-197] [UPG-032] when the operator starts with another configuration of "+
		"kube-proxy than the running Pods have, they are replaced one node at a time within 15 minutes, also while "+
		"the operator restarts, and run with its configuration, and the annotation of a restart by a user stays; "+
		"when it starts with another Pod template of CoreDNS, its Pods are replaced with one of them ready at every "+
		"moment",
		func(t *testing.T) {
			verifyAddonReplacement(t, s)
		})

	t.Run("[NP-020] [NP-021] [NP-022] [NP-146] a node of an image without a kubelet and without "+
		"/opt/cni/bin/portmap fails the check, does not join, is kept, and no second node is created from that image",
		func(t *testing.T) {
			verifyFailedImageCheck(t, s)
		})

	t.Run("[NP-090] [NP-091] [NP-040] a third node joins when spec.replicas grows, and when it shrinks again one "+
		"node is cordoned and drained before its virtual machine is deleted, and then its Node", func(t *testing.T) {
		verifyScaling(t, s)
	})

	if !t.Run("[NP-030] [NP-031] [NP-040] when spec.bootImage changes from the containerDisk to a "+
		"PersistentVolumeClaim of another image, both nodes are replaced, with two ready nodes and an available Pod "+
		"of a Deployment with a PodDisruptionBudget all the while", func(t *testing.T) {
		verifyReplacement(t, s)
	}) {
		t.Fatal("the nodes were not replaced, so nothing else can be verified")
	}

	t.Run("[NP-011] both new nodes run at the same time from copies of the PersistentVolumeClaim, which stays as it "+
		"was imported", func(t *testing.T) {
		verifyClaimBoot(t, s)
	})

	t.Run("[NP-100] [NP-012] when the virtual machine of a node is lost, the node is removed within one minute and "+
		"replaced by a new one, the virtual machine is not started again, and what the node wrote to its boot disk is "+
		"gone", func(t *testing.T) {
		verifyMachineLoss(t, s)
	})

	t.Run("[NP-014] deleting the PersistentVolumeClaim that the nodes boot from leaves them running", func(t *testing.T) {
		verifyClaimDeletion(t, s)
	})

	t.Run("[CP-173] the agents of the tunnel are ready with one konnectivity server, and not with none",
		func(t *testing.T) {
			verifyAgentsNeedServer(t, s)
		})

	t.Run("[NP-110] deleting the node pool drains its nodes at the same time, and deletes their virtual machines and "+
		"Secrets before the NodePool object, while the control plane stays available", func(t *testing.T) {
		verifyPoolDeletion(t, s)
	})
}

// waitForJoinedNodes waits until a NodePool object has n WorkerNode objects that are not being deleted, each with a
// Node object of the same name in the workload cluster, and returns them.
func waitForJoinedNodes(t *testing.T, admin clientPod, pool string, n int, timeout time.Duration) []workerNode {
	t.Helper()
	var nodes []workerNode
	var names []string
	wait.Poll{What: fmt.Sprintf("%d nodes of the NodePool object %s to join", n, pool), Within: timeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		nodes = workerNodes(t, pool)
		names = workerNodeNames(nodes)
		joined := workloadNodes(t, admin)
		var missing []string
		for _, name := range names {
			if _, ok := joined[name]; !ok {
				missing = append(missing, name)
			}
		}
		return len(names) == n && len(missing) == 0,
			fmt.Sprintf("WorkerNode objects:\n%s\nwithout a Node object: %v", describeWorkerNodes(nodes), missing)
	})
	t.Logf("the nodes %v of the NodePool object %s have joined", names, pool)
	return nodes
}

// waitForJoinedStatus waits until every WorkerNode object of a NodePool object that is not being deleted has the
// condition Joined True, and returns them. The kubelet of a node registers its Node object while the operator still
// runs kubeadm join, and the operator writes the conditions of the node, ImageChecked among them, only after that,
// within the minute that NP-123 allows.
func waitForJoinedStatus(t *testing.T, pool string, timeout time.Duration) []workerNode {
	t.Helper()
	var nodes []workerNode
	wait.Poll{What: fmt.Sprintf("the WorkerNode objects of %s to all have the condition Joined True after their "+
		"Node objects were created", pool), Within: timeout, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		nodes = workerNodes(t, pool)
		joined := true
		for _, n := range nodes {
			if n.Metadata.DeletionTimestamp == "" && conditionOf(n.Status.Conditions, "Joined").Status != "True" {
				joined = false
			}
		}
		return joined, "\n" + describeWorkerNodes(nodes)
	})
	return nodes
}

// verifyNodesJoin verifies NP-010 and NP-081 on the nodes of the node pool nodePoolName. Each virtual machine boots
// from the containerDisk of exactly the reference of the node image, and the container of that disk in the Pod of the
// virtual machine runs the image of its digest. Each node joins: the workload cluster has a Node object of its name,
// whose kubelet has the version of the control plane, and whose client certificate was requested with a bootstrap
// token that no other node used. Each node passed the check of its image before its Node object was created, and
// after the control plane became available.
func verifyNodesJoin(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	waitForJoinedNodes(t, s.admin, nodePoolName, nodePoolReplicas, nodeJoinTimeout)
	nodes := waitForJoinedStatus(t, nodePoolName, nodePoolWithin)

	image := nodeImage(t)
	machines := poolMachines(t, nodePoolName)
	if len(machines) != nodePoolReplicas {
		t.Errorf("the node pool has the virtual machines %v, want %d", machines, nodePoolReplicas)
	}
	for _, m := range machines {
		verifyNodeBootImage(t, m, image)
	}

	joined := workloadNodes(t, s.admin)
	requesters := bootstrapRequesters(t, s.admin)
	users := map[string]string{}
	for _, n := range nodes {
		name := n.Metadata.Name
		node := joined[name]
		if node.Status.NodeInfo.KubeletVersion != controlPlaneVersion {
			t.Errorf("the kubelet of the node %s has the version %q, want %s", name,
				node.Status.NodeInfo.KubeletVersion, controlPlaneVersion)
		}
		created := node.Metadata.CreationTimestamp
		checked := conditionOf(n.Status.Conditions, "ImageChecked")
		if checked.Status != "True" {
			t.Errorf("the node %s joined, and has the condition %s", name, checked)
		} else if !checked.LastTransitionTime.Before(created) {
			t.Errorf("the node %s passed the check of its image at %v, not before its Node object was created at %v",
				name, checked.LastTransitionTime, created)
		}
		if created.Before(s.availableSince) {
			t.Errorf("the Node object %s was created at %v, before the control plane became available at %v",
				name, created, s.availableSince)
		}
		if len(requesters[name]) == 0 {
			t.Errorf("no certificate signing request of the node %s was made with a bootstrap token", name)
		}
		for _, user := range requesters[name] {
			if other, ok := users[user]; ok && other != name {
				t.Errorf("the nodes %s and %s both requested a certificate as %s, with the same bootstrap token",
					other, name, user)
			}
			users[user] = name
		}
		t.Logf("the node %s passed the check of its image at %v, and its Node object was created at %v; its "+
			"certificate was requested as %v", name, checked.LastTransitionTime, created, requesters[name])
	}
}

// verifyNodeBootImage verifies NP-010 on one virtual machine: it boots from a containerDisk of exactly the reference
// image, attached as its first disk, and has no other boot volume; and every container of its Pod that runs that
// image runs it by the digest of the reference.
func verifyNodeBootImage(t *testing.T, m machine, image string) {
	t.Helper()
	named, digest, ok := strings.Cut(image, "@")
	if !ok {
		t.Fatalf("the node image %s has no digest", image)
	}
	repository := named
	if i := strings.LastIndex(named, ":"); i > strings.LastIndex(named, "/") {
		repository = named[:i]
	}

	var vmi struct {
		Spec struct {
			Domain struct {
				Devices struct {
					Disks []struct {
						Name string `json:"name"`
					} `json:"disks"`
				} `json:"devices"`
			} `json:"domain"`
			Volumes []struct {
				Name          string `json:"name"`
				ContainerDisk *struct {
					Image string `json:"image"`
				} `json:"containerDisk"`
				Ephemeral             any `json:"ephemeral"`
				PersistentVolumeClaim any `json:"persistentVolumeClaim"`
				DataVolume            any `json:"dataVolume"`
			} `json:"volumes"`
		} `json:"spec"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", m.Name, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &vmi); err != nil {
		t.Fatalf("the virtual machine %s cannot be read: %v", m.Name, err)
	}
	var disks []string
	for _, v := range vmi.Spec.Volumes {
		if v.Ephemeral != nil || v.PersistentVolumeClaim != nil || v.DataVolume != nil {
			t.Errorf("the virtual machine %s has the volume %s of a PersistentVolumeClaim", m.Name, v.Name)
		}
		if v.ContainerDisk == nil {
			continue
		}
		disks = append(disks, v.Name)
		if v.ContainerDisk.Image != image {
			t.Errorf("the virtual machine %s boots from %s, not %s", m.Name, v.ContainerDisk.Image, image)
		}
	}
	if len(disks) != 1 {
		t.Errorf("the virtual machine %s has %d containerDisk volumes %v, not one", m.Name, len(disks), disks)
	} else if d := vmi.Spec.Domain.Devices.Disks; len(d) == 0 || d[0].Name != disks[0] {
		t.Errorf("the first disk of the virtual machine %s is not the containerDisk %s", m.Name, disks[0])
	}

	var pods struct {
		Items []struct {
			Spec struct {
				InitContainers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"initContainers"`
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				InitContainerStatuses []struct {
					Name    string `json:"name"`
					ImageID string `json:"imageID"`
				} `json:"initContainerStatuses"`
				ContainerStatuses []struct {
					Name    string `json:"name"`
					ImageID string `json:"imageID"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	raw = mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-l", "kubevirt.io/created-by="+m.UID, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &pods); err != nil {
		t.Fatalf("the Pod of the virtual machine %s cannot be read: %v", m.Name, err)
	}
	if len(pods.Items) != 1 {
		t.Fatalf("the virtual machine %s has %d Pods, want one", m.Name, len(pods.Items))
	}
	pod := pods.Items[0]
	imageIDs := map[string]string{}
	for _, c := range pod.Status.InitContainerStatuses {
		imageIDs[c.Name] = c.ImageID
	}
	for _, c := range pod.Status.ContainerStatuses {
		imageIDs[c.Name] = c.ImageID
	}
	var running []string
	for _, c := range append(slices.Clone(pod.Spec.InitContainers), pod.Spec.Containers...) {
		if c.Image != image {
			continue
		}
		running = append(running, c.Name)
		if id := imageIDs[c.Name]; !strings.HasSuffix(id, repository+"@"+digest) {
			t.Errorf("the container %s of the virtual machine %s runs the image %q, not %s@%s", c.Name, m.Name, id,
				repository, digest)
		}
	}
	if len(running) == 0 {
		t.Errorf("no container of the Pod of the virtual machine %s runs the node image %s", m.Name, image)
	}
}

// bootstrapRequesters reads the certificate signing requests of the workload cluster for the client certificates of
// kubelets that were made with a bootstrap token, and returns the users that made them, system:bootstrap:<id>, by the
// node that each names.
func bootstrapRequesters(t *testing.T, admin clientPod) map[string][]string {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Username   string `json:"username"`
				SignerName string `json:"signerName"`
				Request    []byte `json:"request"`
			} `json:"spec"`
		} `json:"items"`
	}
	raw := runWorkload(t, admin, "kubectl get certificatesigningrequests -o json")
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("the certificate signing requests cannot be read: %v", err)
	}
	requesters := map[string][]string{}
	for _, item := range list.Items {
		if item.Spec.SignerName != "kubernetes.io/kube-apiserver-client-kubelet" ||
			!strings.HasPrefix(item.Spec.Username, "system:bootstrap:") {
			continue
		}
		block, _ := pem.Decode(item.Spec.Request)
		if block == nil {
			t.Errorf("the certificate signing request %s holds no request in PEM", item.Metadata.Name)
			continue
		}
		request, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil {
			t.Errorf("the certificate signing request %s cannot be parsed: %v", item.Metadata.Name, err)
			continue
		}
		node, ok := strings.CutPrefix(request.Subject.CommonName, "system:node:")
		if !ok {
			continue
		}
		if !slices.Contains(requesters[node], item.Spec.Username) {
			requesters[node] = append(requesters[node], item.Spec.Username)
		}
	}
	return requesters
}

// loginRecordsScript prints the user of every login that the SSH server of a node accepted since it booted, and
// every user that cloud-init added while it booted. The build of the node image cleans the logs of cloud-init (ADR
// 0014), so /var/log/cloud-init.log holds the boot of the node alone.
const loginRecordsScript = `sudo -n journalctl --no-pager -o cat | sed -n 's/^Accepted [^ ]* for \([^ ]*\) from .*/ACCEPTED=\1/p'
if sudo -n test -s /var/log/cloud-init.log; then echo "CLOUD_INIT_LOG=yes"; fi
sudo -n sed -n 's/.*Adding user \([^ ]*\).*/ADDED=\1/p' /var/log/cloud-init.log | sort -u
`

// permissionDenied finds the methods that an SSH server offers in what the client prints when it gives up.
var permissionDenied = regexp.MustCompile(`Permission denied \(([^)]*)\)`)

// verifyNodeLogin verifies NP-086 and NP-087 on the nodes of the node pool nodePoolName. As the login user, with the
// key of <name>-ssh-keypair, a command runs, sudo runs any command as root without a password, and that key is the
// only authorized key; as root, as the default user of the image, and as every other user with a shell, the key logs
// in nowhere. cloud-init added the login user and no other user while the node booted; the default user of the
// image may exist, since the build of the image made it. The SSH server offers no password authentication. Every login that the SSH servers accepted since they
// booted, those of the operator included, was as the login user. Each node presents the Ed25519 host key of its
// Secret <node>-ssh-host-keypair, which no other node and no etcd member presents, and which was created before the
// virtual machine.
func verifyNodeLogin(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	nodes := poolMachines(t, nodePoolName)
	if len(nodes) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", nodes, nodePoolReplicas)
	}
	secrets := nodePoolSSHSecrets()
	verifyLoginUserWith(t, secrets, nodeImageDefaultUser, false, nodes)
	verifyHostKeysWith(t, nodes, secrets.hostKeyPair)

	members := machines(t)
	if len(members) != nodePoolEtcdReplicas {
		t.Errorf("the etcd cluster has the virtual machines %v, want %d", members, nodePoolEtcdReplicas)
	}
	for _, n := range nodes {
		key := readPublicKey(t, secrets.hostKeyPair(n.Name))
		for _, m := range members {
			if string(readPublicKey(t, "ssh-host-keypair-"+m.Name).Marshal()) == string(key.Marshal()) {
				t.Errorf("the node %s has the host key of the etcd member %s", n.Name, m.Name)
			}
		}
		raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", secrets.hostKeyPair(n.Name),
			"-o", "jsonpath={.metadata.creationTimestamp}"))
		created, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if err != nil {
			t.Fatalf("the creation time of the Secret %s cannot be read: %q", secrets.hostKeyPair(n.Name), raw)
		}
		if created.After(n.Created) {
			t.Errorf("the Secret %s was created at %v, after the virtual machine %s at %v",
				secrets.hostKeyPair(n.Name), created, n.Name, n.Created)
		}
	}

	var script strings.Builder
	for _, n := range nodes {
		fmt.Fprintf(&script, "echo \"AUTH %s $(ssh -o BatchMode=yes -o PubkeyAuthentication=no "+
			"-o PreferredAuthentications=password,keyboard-interactive -o StrictHostKeyChecking=no "+
			"-o UserKnownHostsFile=/dev/null -o ConnectTimeout=30 %s@%s true 2>&1 | tr '\\n' ' ')\"\n",
			n.Name, loginUser, n.Address)
	}
	out := runPod(t, sshClientImage, script.String())
	for _, n := range nodes {
		var line string
		for _, l := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(l, "AUTH "+n.Name+" "); ok {
				line = rest
			}
		}
		match := permissionDenied.FindStringSubmatch(line)
		if match == nil {
			t.Errorf("logging in to the node %s with a password did not end with the methods that the server "+
				"offers: %q", n.Name, line)
			continue
		}
		for _, method := range strings.Split(match[1], ",") {
			if method == "password" || method == "keyboard-interactive" {
				t.Errorf("the SSH server of the node %s offers %s: %q", n.Name, method, line)
			}
		}
	}

	sessions := runOverSSHWith(t, secrets, nodes, []string{loginUser}, loginRecordsScript)
	for _, n := range nodes {
		session := sessions[n.Name][loginUser]
		var accepted, added []string
		for _, line := range strings.Split(session.output, "\n") {
			if user, ok := strings.CutPrefix(line, "ACCEPTED="); ok {
				accepted = append(accepted, user)
			}
			if user, ok := strings.CutPrefix(line, "ADDED="); ok {
				added = append(added, user)
			}
		}
		if logged, _ := session.valueOf("CLOUD_INIT_LOG"); logged != "yes" {
			t.Errorf("the node %s has no log of cloud-init, so the users that it added cannot be read:\n%s",
				n.Name, session.output)
		} else if !slices.Equal(added, []string{loginUser}) {
			t.Errorf("cloud-init added the users %v on the node %s, want only %s", added, n.Name, loginUser)
		}
		if session.exit != "0" || len(accepted) == 0 {
			t.Errorf("the logins that the SSH server of the node %s accepted cannot be read (exit %s):\n%s",
				n.Name, session.exit, session.output)
			continue
		}
		for _, user := range accepted {
			if user != loginUser {
				t.Errorf("the SSH server of the node %s accepted a login as %s", n.Name, user)
			}
		}
		t.Logf("the SSH server of the node %s accepted %d logins, all as %s", n.Name, len(accepted), loginUser)
	}
}

// verifyNodesReady verifies the part of CP-173 that needs nodes, the part of CP-180 that needs nodes and a running
// Cilium, and what the other checks need: with nothing installed by the test, both nodes of the node pool
// nodePoolName become ready, and on each of them the Pods of the DaemonSets konnectivity-agent and cilium, on the
// network of the node, and the Pod of the DaemonSet kube-proxy become ready. An agent is ready while it is connected
// to a konnectivity server. The Cilium operator and both replicas of coredns become ready, the NodePool object reports
// its two ready nodes, and the ControlPlane object has the condition AddonsReady True with the reason AddonsReady.
func verifyNodesReady(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	wait.Poll{What: "the nodes to become ready", Within: nodeReadyTimeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		names := workerNodeNames(workerNodes(t, nodePoolName))
		joined := workloadNodes(t, s.admin)
		pods := workloadPods(t, s.admin, "kube-system")
		var problems []string
		if len(names) != nodePoolReplicas {
			problems = append(problems, fmt.Sprintf("the node pool has the nodes %v", names))
		}
		for _, name := range names {
			if node, ok := joined[name]; !ok || !node.ready() {
				problems = append(problems, "the node "+name+" is not ready")
			}
			for _, daemonSet := range []string{"konnectivity-agent", "kube-proxy", "cilium"} {
				found := false
				for _, p := range pods {
					if p.Spec.NodeName != name || !p.ownedBy("DaemonSet", daemonSet) {
						continue
					}
					found = true
					if !p.ready() {
						problems = append(problems, fmt.Sprintf("the Pod %s of %s on %s is not ready",
							p.Metadata.Name, daemonSet, name))
					}
					if daemonSet != "kube-proxy" && !p.Spec.HostNetwork {
						problems = append(problems, fmt.Sprintf("the Pod %s of %s is not on the network of the node",
							p.Metadata.Name, daemonSet))
					}
				}
				if !found {
					problems = append(problems, fmt.Sprintf("no Pod of %s runs on %s", daemonSet, name))
				}
			}
		}
		coreDNS := strings.TrimSpace(runWorkload(t, s.admin,
			"kubectl -n kube-system get deployment coredns -o jsonpath='{.status.readyReplicas}'"))
		if coreDNS != "2" {
			problems = append(problems, fmt.Sprintf("coredns has %q ready replicas", coreDNS))
		}
		ciliumOperator := strings.TrimSpace(runWorkload(t, s.admin,
			"kubectl -n kube-system get deployment cilium-operator -o jsonpath='{.status.readyReplicas}'"))
		if ciliumOperator != "1" {
			problems = append(problems, fmt.Sprintf("cilium-operator has %q ready replicas", ciliumOperator))
		}
		if addons := controlPlaneCondition(readControlPlaneStatus(t), "AddonsReady"); addons.Status != "True" ||
			addons.Reason != "AddonsReady" {
			problems = append(problems, fmt.Sprintf("the ControlPlane object has the condition AddonsReady %q (%s): %s",
				addons.Status, addons.Reason, addons.Message))
		}
		pool, _ := readNodePool(t, nodePoolName)
		ready, upToDate := conditionOf(pool.Status.Conditions, "Ready"),
			conditionOf(pool.Status.Conditions, "BootImageUpToDate")
		if pool.Status.ReadyReplicas != nodePoolReplicas || ready.Status != "True" || ready.Reason != "NodesReady" ||
			upToDate.Status != "True" || upToDate.Reason != "NodesUpToDate" {
			problems = append(problems, "the NodePool object has "+pool.String())
		}
		if len(problems) == 0 {
			t.Logf("the nodes %v are ready, and so are the agents, kube-proxy, Cilium, coredns, the NodePool object, "+
				"and AddonsReady, %v after the control plane became available: %s", names,
				time.Since(s.availableSince).Round(time.Second), pool)
			logResourceUsage(t)
		}
		return len(problems) == 0, "\n" + strings.Join(problems, "\n")
	})
}

// createEchoServers creates, in a new namespace of the workload cluster, the StatefulSet echo of two Pods of agnhost
// netexec, which answer the request hostname with their names on TCP port 8080 and UDP port 8081, one on each node;
// the Service echo of both ports; and the headless Service echo-headless, which gives each Pod a name. It waits until
// both Pods are ready, and deletes the namespace when the test ends.
func createEchoServers(t *testing.T, admin clientPod, namespace string) {
	t.Helper()
	runWorkload(t, admin, "kubectl create namespace "+namespace)
	t.Cleanup(func() {
		_, _ = admin.run("kubectl delete namespace " + namespace + " --ignore-not-found --wait=false")
	})
	waitForWorkloadObject(t, admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")
	labels := map[string]string{"app": "echo"}
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]string{"name": "echo-headless", "namespace": namespace},
		"spec": map[string]any{
			"clusterIP": "None", "selector": labels,
			"ports": []map[string]any{{"name": "http", "port": 8080}},
		},
	})
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]string{"name": "echo", "namespace": namespace},
		"spec": map[string]any{
			"selector": labels,
			"ports": []map[string]any{
				{"name": "http", "port": 8080, "protocol": "TCP"},
				{"name": "udp", "port": 8081, "protocol": "UDP"},
			},
		},
	})
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "apps/v1", "kind": "StatefulSet",
		"metadata": map[string]string{"name": "echo", "namespace": namespace},
		"spec": map[string]any{
			"serviceName": "echo-headless", "replicas": nodePoolReplicas, "podManagementPolicy": "Parallel",
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"terminationGracePeriodSeconds": 0,
					"affinity": map[string]any{"podAntiAffinity": map[string]any{
						"requiredDuringSchedulingIgnoredDuringExecution": []map[string]any{{
							"labelSelector": map[string]any{"matchLabels": labels},
							"topologyKey":   "kubernetes.io/hostname",
						}},
					}},
					"containers": []map[string]any{{
						"name": "echo", "image": tunnelServerImage,
						"args":           []string{"netexec", "--http-port=8080", "--udp-port=8081"},
						"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
					}},
				},
			},
		},
	})
	runWorkload(t, admin, "kubectl -n "+namespace+" rollout status statefulset/echo --timeout=5m")
}

// echoHosts reads the names of the Pods of the StatefulSet echo that answered the lines of a script with a prefix.
// An answer is the name of a Pod, or the JSON of the dial of netexec with that name among its responses.
func echoHosts(out, prefix string) (map[string]int, []string) {
	hosts := map[string]int{}
	var other []string
	for _, line := range strings.Split(out, "\n") {
		answer, ok := strings.CutPrefix(line, prefix+" ")
		if !ok {
			continue
		}
		answer = strings.TrimSpace(answer)
		var dial struct {
			Responses []string `json:"responses"`
		}
		if json.Unmarshal([]byte(answer), &dial) == nil && len(dial.Responses) == 1 {
			answer = dial.Responses[0]
		}
		if answer == "echo-0" || answer == "echo-1" {
			hosts[answer]++
		} else {
			other = append(other, answer)
		}
	}
	return hosts, other
}

// fieldsAfter returns the fields of the first line of out that starts with a prefix, after it.
func fieldsAfter(out, prefix string) []string {
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, prefix+" "); ok || line == prefix {
			fields := strings.Fields(rest)
			sort.Strings(fields)
			return fields
		}
	}
	return nil
}

// verifyServiceNetwork verifies CP-162. On each node, a client Pod with the default DNS policy reaches the Service
// echo at its address with TCP, and with UDP through netexec in the same Pod, and is answered by both Pods of the
// Service, one of which is on the other node; resolves the Service by its full name and by its short name to its
// address, and the names of both Pods behind the headless Service to their addresses; resolves externalName to the
// addresses that the node resolves it to; and calls https://kubernetes.default.svc, accepting its certificate with the
// ca.crt of its ServiceAccount, and is taken for that ServiceAccount.
func verifyServiceNetwork(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace = "e2e-cp162"
	createEchoServers(t, s.admin, namespace)
	nodes := poolMachines(t, nodePoolName)
	for i, n := range nodes {
		applyWorkloadObject(t, s.admin, map[string]any{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{
				"name": fmt.Sprintf("client-%d", i), "namespace": namespace,
				"labels": map[string]string{"role": "client"},
			},
			"spec": map[string]any{
				"nodeName": n.Name, "terminationGracePeriodSeconds": 0,
				"containers": []map[string]any{
					{"name": "shell", "image": etcdClientImage, "command": []string{"sleep", "3600"}},
					{
						"name": "netexec", "image": tunnelServerImage,
						"args":           []string{"netexec", "--http-port=8090", "--udp-port=-1"},
						"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8090}, "periodSeconds": 2},
					},
				},
			},
		})
	}
	runWorkload(t, s.admin, "kubectl -n "+namespace+" wait pod -l role=client --for=condition=Ready --timeout=5m")

	clusterIP := strings.TrimSpace(runWorkload(t, s.admin,
		"kubectl -n "+namespace+" get service echo -o jsonpath='{.spec.clusterIP}'"))
	podIPs := map[string]string{}
	for _, pod := range []string{"echo-0", "echo-1"} {
		podIPs[pod] = strings.TrimSpace(runWorkload(t, s.admin,
			"kubectl -n "+namespace+" get pod "+pod+" -o jsonpath='{.status.podIP}'"))
	}
	nodeAnswers := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser},
		"echo \"EXTERNAL $(getent ahostsv4 "+externalName+" | awk '{print $1}' | sort -u | tr '\\n' ' ')\"\n")

	const tries = 30
	script := fmt.Sprintf(`lookup() { getent hosts "$1" | awk '{print $1}' | sort -u | tr '\n' ' '; }
echo "FQDN $(lookup echo.%[1]s.svc.cluster.local)"
echo "SHORT $(lookup echo)"
echo "HEADLESS-0 $(lookup echo-0.echo-headless.%[1]s.svc.cluster.local)"
echo "HEADLESS-1 $(lookup echo-1.echo-headless.%[1]s.svc.cluster.local)"
echo "EXTERNAL $(nslookup -type=a %[2]s 2>/dev/null | awk '/^Address/ && $NF !~ /[:#]/ {print $NF}' | sort -u | tr '\n' ' ')"
i=0
while [ "$i" -lt %[3]d ]; do
  i=$((i + 1))
  echo "TCP $(curl -sS --max-time 5 http://%[4]s:8080/hostname 2>&1)"
  echo "UDP $(curl -sS --max-time 10 'http://127.0.0.1:8090/dial?request=hostname&protocol=udp&host=%[4]s&port=8081&tries=1' 2>&1)"
done
token=$(cat /var/run/secrets/kubernetes.io/serviceaccount/token)
echo "API $(curl -sS --max-time 10 --cacert /var/run/secrets/kubernetes.io/serviceaccount/ca.crt \
  -H "Authorization: Bearer ${token}" %[5]s https://kubernetes.default.svc%[6]s 2>&1 | tr -d '\n')"
`, namespace, externalName, tries, clusterIP, selfSubjectReview, selfSubjectReviewPath)

	for i, n := range nodes {
		pod := fmt.Sprintf("client-%d", i)
		out := execInWorkloadPod(t, s.admin, namespace, pod, "shell", script)
		where := fmt.Sprintf("the client %s on the node %s", pod, n.Name)

		for _, protocol := range []string{"TCP", "UDP"} {
			hosts, other := echoHosts(out, protocol)
			if len(other) > 0 {
				t.Errorf("%s did not reach the Service echo at %s with %s %d of %d times: %v", where, clusterIP,
					protocol, len(other), tries, other)
			}
			if hosts["echo-0"] == 0 || hosts["echo-1"] == 0 {
				t.Errorf("%s was answered with %s only by %v, not by both Pods, one on each node", where, protocol,
					hosts)
			}
		}
		for prefix, want := range map[string]string{
			"FQDN": clusterIP, "SHORT": clusterIP, "HEADLESS-0": podIPs["echo-0"], "HEADLESS-1": podIPs["echo-1"],
		} {
			if got := fieldsAfter(out, prefix); len(got) != 1 || got[0] != want {
				t.Errorf("%s resolved the name of %s to %v, want %s", where, prefix, got, want)
			}
		}
		external := fieldsAfter(out, "EXTERNAL")
		fromNode := fieldsAfter(nodeAnswers[n.Name][loginUser].output, "EXTERNAL")
		if len(external) == 0 || !slices.Equal(external, fromNode) {
			t.Errorf("%s resolved %s to %v, and the node to %v", where, externalName, external, fromNode)
		}
		var api string
		for _, line := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(line, "API "); ok {
				api = rest
			}
		}
		if user, _ := reviewedUserOf(api); user != "system:serviceaccount:"+namespace+":default" {
			t.Errorf("%s was taken by https://kubernetes.default.svc for %q: %s", where, user, api)
		}
	}
}

// verifyIssuerDiscoveryFromPod verifies CP-036 from a Pod on a node, as the conformance test of OIDC discovery does:
// with the ca.crt and the token of its ServiceAccount, it reads the discovery document under the name of the issuer,
// and then the keys at the jwks_uri that the document names. The Service kubernetes picks the replica.
func verifyIssuerDiscoveryFromPod(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace, pod = "e2e-cp036", "client"
	runWorkload(t, s.admin, "kubectl create namespace "+namespace)
	t.Cleanup(func() {
		_, _ = s.admin.run("kubectl delete namespace " + namespace + " --ignore-not-found --wait=false")
	})
	waitForWorkloadObject(t, s.admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")
	applyWorkloadObject(t, s.admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": pod, "namespace": namespace},
		"spec": map[string]any{
			"terminationGracePeriodSeconds": 0,
			"containers": []map[string]any{
				{"name": "shell", "image": etcdClientImage, "command": []string{"sleep", "3600"}},
			},
		},
	})
	runWorkload(t, s.admin, "kubectl -n "+namespace+" wait pod/"+pod+" --for=condition=Ready --timeout=5m")

	const credentials = `--cacert /var/run/secrets/kubernetes.io/serviceaccount/ca.crt ` +
		`-H "Authorization: Bearer $(cat /var/run/secrets/kubernetes.io/serviceaccount/token)" `
	out := execInWorkloadPod(t, s.admin, namespace, pod, "shell",
		httpCommand("DISCOVERY", credentials, serviceAccountIssuer+issuerDiscoveryPath))
	code, body := httpResponseOf(t, out, "DISCOVERY")
	if code != "200" {
		t.Fatalf("the Pod was answered %s %s for %s%s, want 200", code, body, serviceAccountIssuer,
			issuerDiscoveryPath)
	}
	jwksURI := jwksURIOf(t, "the API server that the Pod reached", body)
	if jwksURI != serviceAccountJWKSURI {
		return
	}
	out = execInWorkloadPod(t, s.admin, namespace, pod, "shell", httpCommand("JWKS", credentials, jwksURI))
	if code, body := httpResponseOf(t, out, "JWKS"); code != "200" {
		t.Errorf("the Pod was answered %s %s for %s, want 200", code, body, jwksURI)
	} else {
		expectOnlyKey(t, "the API server that the Pod reached", body,
			readSecretData(t, controlPlaneName+"-sa", "tls.crt"))
	}
}

// reviewedUserOf reads the user from the answer to a SelfSubjectReview, without failing the test.
func reviewedUserOf(body string) (string, error) {
	var review struct {
		Status struct {
			UserInfo struct {
				Username string `json:"username"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	err := json.Unmarshal([]byte(body), &review)
	return review.Status.UserInfo.Username, err
}

// verifyTunnelToNodes verifies CP-175 with the agents of the DaemonSet on the nodes: through every replica, the API
// server reaches the kubelet of each node for the logs of a Pod on it, each Pod of the StatefulSet echo for
// pods/proxy, the Service echo for services/proxy, a validating webhook that denies, and an aggregated API server,
// the last two served by agnhost in Pods on the nodes behind Services of the type ClusterIP with a selector, which the
// API server reaches at their endpoints (CP-176). Without the tunnel, none of them can be reached from the API server,
// which runs in the management cluster.
func verifyTunnelToNodes(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace = "e2e-cp175-nodes"
	createEchoServers(t, s.admin, namespace)
	webhookService, apiService := "webhook", "api"
	authority, certificatePEM, keyPEM := tunnelCertificate(t, webhookService+"."+namespace+".svc",
		apiService+"."+namespace+".svc")
	applyWorkloadObject(t, s.admin, map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls",
		"metadata":   map[string]any{"name": "serving", "namespace": namespace},
		"stringData": map[string]string{"tls.crt": certificatePEM, "tls.key": keyPEM},
	})
	for name, args := range map[string][]string{
		webhookService: {"webhook", "--port=8443", "--tls-cert-file=/serving/tls.crt",
			"--tls-private-key-file=/serving/tls.key"},
		apiService: {"netexec", "--http-port=8443", "--udp-port=-1", "--tls-cert-file=/serving/tls.crt",
			"--tls-private-key-file=/serving/tls.key"},
	} {
		labels := map[string]string{"app": name}
		applyWorkloadObject(t, s.admin, map[string]any{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": name, "namespace": namespace, "labels": labels},
			"spec": map[string]any{
				"terminationGracePeriodSeconds": 0,
				"containers": []map[string]any{{
					"name": name, "image": tunnelServerImage, "args": args,
					"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8443}, "periodSeconds": 2},
					"volumeMounts":   []map[string]any{{"name": "serving", "mountPath": "/serving", "readOnly": true}},
				}},
				"volumes": []map[string]any{{"name": "serving", "secret": map[string]any{"secretName": "serving"}}},
			},
		})
		applyWorkloadObject(t, s.admin, map[string]any{
			"apiVersion": "v1", "kind": "Service",
			"metadata": map[string]string{"name": name, "namespace": namespace},
			"spec":     map[string]any{"selector": labels, "ports": []map[string]any{{"port": 8443}}},
		})
	}
	runWorkload(t, s.admin, "kubectl -n "+namespace+" wait pod "+webhookService+" "+apiService+
		" --for=condition=Ready --timeout=5m")

	deniedNamespace := namespace + "-denied"
	apiGroup := "nodes." + tunnelAPIGroup
	t.Cleanup(func() {
		_, _ = s.admin.run("kubectl delete validatingwebhookconfiguration " + namespace + " --ignore-not-found; " +
			"kubectl delete apiservice v1." + apiGroup + " --ignore-not-found; " +
			"kubectl delete namespace " + deniedNamespace + " --ignore-not-found --wait=false")
	})
	runWorkload(t, s.admin, "kubectl create namespace "+deniedNamespace+" && kubectl label namespace "+
		deniedNamespace+" "+namespace+"=webhook")
	applyWorkloadObject(t, s.admin, map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "ValidatingWebhookConfiguration",
		"metadata": map[string]string{"name": namespace},
		"webhooks": []map[string]any{{
			"name": "deny." + apiGroup,
			"clientConfig": map[string]any{
				"service": map[string]any{
					"namespace": namespace, "name": webhookService, "path": "/always-deny", "port": 8443,
				},
				"caBundle": []byte(authority),
			},
			"rules": []map[string]any{{
				"operations": []string{"CREATE"}, "apiGroups": []string{""}, "apiVersions": []string{"v1"},
				"resources": []string{"configmaps"},
			}},
			"namespaceSelector":       map[string]any{"matchLabels": map[string]string{namespace: "webhook"}},
			"failurePolicy":           "Fail",
			"sideEffects":             "None",
			"admissionReviewVersions": []string{"v1"},
			"timeoutSeconds":          10,
		}},
	})
	applyWorkloadObject(t, s.admin, map[string]any{
		"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService",
		"metadata": map[string]string{"name": "v1." + apiGroup},
		"spec": map[string]any{
			"group": apiGroup, "version": "v1", "groupPriorityMinimum": 1000, "versionPriority": 15,
			"service":  map[string]any{"namespace": namespace, "name": apiService, "port": 8443},
			"caBundle": []byte(authority),
		},
	})

	admin := "--cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key "
	echoAnswered := func(code, body string) bool { return code == "200" && (body == "echo-0" || body == "echo-1") }
	var requests []tunnelRequest
	for _, pod := range []string{"echo-0", "echo-1"} {
		requests = append(requests, tunnelRequest{
			what: "the logs of the Pod " + pod, options: admin,
			path: fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/log", namespace, pod),
			reached: func(code, body string) bool {
				return code == "200" && strings.Contains(body, "Started HTTP server")
			},
		}, tunnelRequest{
			what: "pods/proxy to the Pod " + pod, options: admin,
			path: fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:8080/proxy/hostname", namespace, pod),
			reached: func(code, body string) bool {
				return code == "200" && body == pod
			},
		})
	}
	requests = append(requests, tunnelRequest{
		what: "services/proxy to the Service echo", options: admin,
		path:    fmt.Sprintf("/api/v1/namespaces/%s/services/echo:http/proxy/hostname", namespace),
		reached: echoAnswered,
	}, tunnelRequest{
		what: "a validating webhook that denies",
		options: admin + `-X POST -H 'Content-Type: application/json' --data '{"apiVersion": "v1", ` +
			`"kind": "ConfigMap", "metadata": {"generateName": "denied-"}}' `,
		path: fmt.Sprintf("/api/v1/namespaces/%s/configmaps", deniedNamespace),
		reached: func(code, body string) bool {
			return code == "400" && strings.Contains(body, `admission webhook \"deny.`+apiGroup+`\" denied the request`)
		},
	}, tunnelRequest{
		what: "an aggregated API server", options: admin,
		path: "/apis/" + apiGroup + "/v1",
		reached: func(code, body string) bool {
			return code == "200" && strings.HasPrefix(body, "NOW:")
		},
	})

	// The logs of a Pod are read from the kubelet of its node, so that both kubelets are reached.
	pods := readyAPIServers(t)
	ask := func() map[string]map[string][2]string {
		var script strings.Builder
		script.WriteString("SERVER=$(cat /tmp/server)\n")
		for i, p := range pods {
			for j, r := range requests {
				script.WriteString(httpCommand(fmt.Sprintf("R-%d-%d", i, j), r.options+resolveTo(p), "${SERVER}"+r.path))
			}
		}
		out := s.admin.mustRun(t, script.String())
		answers := map[string]map[string][2]string{}
		for i, p := range pods {
			answers[p.Name] = map[string][2]string{}
			for j, r := range requests {
				code, body := httpResponseOf(t, out, fmt.Sprintf("R-%d-%d", i, j))
				answers[p.Name][r.what] = [2]string{code, body}
			}
		}
		return answers
	}
	waitForTunnelRequests(t, ask, requests, true, 2*tunnelWithin,
		"these requests did not reach the kubelets, Pods, and Services of the nodes through the agents")
}

// verifyFailedImageCheck verifies NP-020 to NP-022 and NP-146 with the node pool stockPoolName, whose node boots from
// the boot image of the etcd members, which has neither containerd nor a kubelet nor kubeadm nor
// /opt/cni/bin/portmap. The control plane has the network plugin Cilium, so the node fails the check: the NodePool
// object says so with ImageCheckFailed, and names the node and each of those checks. The node is not ready,
// has no Node object, and never had a bootstrap token. Once spec.replicas is two and the status has followed the new
// generation, the node pool keeps its one virtual machine, the same one, for keptFor. The node pool is deleted
// afterwards, which frees its memory for the later checks.
func verifyFailedImageCheck(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	var (
		pool  nodePoolObject
		nodes []workerNode
	)
	wait.Poll{What: fmt.Sprintf("the NodePool object %s to report a failed check", stockPoolName),
		Within: nodeJoinTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		pool, _ = readNodePool(t, stockPoolName)
		nodes = workerNodes(t, stockPoolName)
		return conditionOf(pool.Status.Conditions, "BootImageUpToDate").Reason == "ImageCheckFailed" &&
			len(nodes) == 1, fmt.Sprintf("%s\n%s", pool, describeWorkerNodes(nodes))
	})
	node := nodes[0]
	name := node.Metadata.Name
	condition := conditionOf(pool.Status.Conditions, "BootImageUpToDate")
	if condition.Status != "False" {
		t.Errorf("the NodePool object %s has the condition %s", stockPoolName, condition)
	}
	for _, want := range []string{name, "containerd", "kubelet", "kubeadm",
		"portmap: /opt/cni/bin/portmap is not an executable file, and the network plugin Cilium needs it"} {
		if !strings.Contains(condition.Message, want) {
			t.Errorf("the condition %s does not name %s", condition, want)
		}
	}
	if c := conditionOf(node.Status.Conditions, "ImageChecked"); c.Status != "False" {
		t.Errorf("the node %s has the condition %s", name, c)
	}
	if c := conditionOf(node.Status.Conditions, "Ready"); c.Status != "False" {
		t.Errorf("the node %s failed the check of its image, and has the condition %s", name, c)
	}
	if pool.Status.ReadyReplicas != 0 {
		t.Errorf("the NodePool object %s has %d ready nodes, want none", stockPoolName, pool.Status.ReadyReplicas)
	}
	if _, joined := workloadNodes(t, s.admin)[name]; joined {
		t.Errorf("the node %s failed the check of its image, and has a Node object", name)
	}
	if records := s.tokens.read(t).ofNode(name); len(records) > 0 {
		t.Errorf("the node %s failed the check of its image, and had the bootstrap tokens %v", name, records)
	}
	before := poolMachines(t, stockPoolName)
	if len(before) != 1 {
		t.Fatalf("the NodePool object %s has the virtual machines %v, want one", stockPoolName, before)
	}

	t.Log("spec.replicas becomes two")
	generation := setNodePoolReplicas(t, stockPoolName, 2)
	wait.Poll{What: fmt.Sprintf("the status of the NodePool object %s to follow the generation %d", stockPoolName,
		generation), Within: nodePoolWithin + 30*time.Second, Every: 2 * time.Second}.Until(t, func() (bool, string) {
		pool, _ = readNodePool(t, stockPoolName)
		return conditionOf(pool.Status.Conditions, "Ready").ObservedGeneration >= generation &&
			conditionOf(pool.Status.Conditions, "BootImageUpToDate").ObservedGeneration >= generation, pool.String()
	})
	t.Logf("the status follows the generation %d: %s", generation, pool)
	until := time.Now().Add(keptFor)
	for time.Now().Before(until) {
		now := poolMachines(t, stockPoolName)
		if len(now) != 1 || now[0].UID != before[0].UID || now[0].Deleting {
			t.Fatalf("the NodePool object %s has the virtual machines %+v, want only %+v", stockPoolName, now,
				before[0])
		}
		if names := workerNodeNames(workerNodes(t, stockPoolName)); len(names) != 1 || names[0] != name {
			t.Fatalf("the NodePool object %s has the nodes %v, want only %s", stockPoolName, names, name)
		}
		time.Sleep(5 * time.Second)
	}

	t.Log("the NodePool object is deleted")
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "nodepool", stockPoolName, "--timeout=5m"))
}

// spreadDeployment creates, in a new namespace of the workload cluster, the Deployment spread of two Pods, one on each
// node, with a PodDisruptionBudget of minAvailable 1, and waits until both Pods are available. The namespace is
// deleted, and waited for, when the test ends.
func spreadDeployment(t *testing.T, admin clientPod, namespace string) {
	t.Helper()
	runWorkload(t, admin, "kubectl create namespace "+namespace)
	t.Cleanup(func() {
		if out, err := admin.run("kubectl delete namespace " + namespace + " --ignore-not-found --timeout=3m"); err != nil {
			t.Logf("the namespace %s could not be deleted: %v\n%s", namespace, err, out)
		}
	})
	waitForWorkloadObject(t, admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")
	labels := map[string]string{"app": "spread"}
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
		"metadata": map[string]string{"name": "spread", "namespace": namespace},
		"spec":     map[string]any{"minAvailable": 1, "selector": map[string]any{"matchLabels": labels}},
	})
	applyWorkloadObject(t, admin, map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]string{"name": "spread", "namespace": namespace},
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
					"containers": []map[string]any{{"name": "pause", "image": controlPlaneWorkloadImage}},
				},
			},
		},
	})
	runWorkload(t, admin, "kubectl -n "+namespace+" rollout status deployment/spread --timeout=5m")
}

// scaleDownSample is what the test saw of the node that is removed at one time.
type scaleDownSample struct {
	at                             time.Time
	nodeExists, nodeUnschedulable  bool
	podExists, podTerminating      bool
	machineExists, machineDeleting bool
	available                      string
	workerNodes                    int
}

// String describes a sample in a line.
func (s scaleDownSample) String() string {
	return fmt.Sprintf("%s: Node %v (unschedulable %v), Pod %v (terminating %v), virtual machine %v (deleting %v), "+
		"%d WorkerNode objects, %s available Pods of spread", s.at.Format(time.RFC3339), s.nodeExists,
		s.nodeUnschedulable, s.podExists, s.podTerminating, s.machineExists, s.machineDeleting, s.workerNodes,
		s.available)
}

// sampleScaleDown reads the Node object, the Pod slow of a namespace, and the virtual machine of the node that is
// removed. It returns false when one of them cannot be read.
func sampleScaleDown(t *testing.T, admin clientPod, node, namespace string) (scaleDownSample, bool) {
	t.Helper()
	sample := scaleDownSample{at: time.Now()}
	out, err := admin.run(fmt.Sprintf(`set -e
node=$(kubectl get node %[1]s --ignore-not-found -o jsonpath='{.metadata.name} {.spec.unschedulable}')
pod=$(kubectl -n %[2]s get pod slow --ignore-not-found -o jsonpath='{.metadata.name} {.metadata.deletionTimestamp}')
available=$(kubectl -n %[2]s get deployment spread -o jsonpath='{.status.availableReplicas}')
echo "NODE ${node}"
echo "POD ${pod}"
echo "AVAILABLE ${available}"
`, node, namespace))
	if err != nil {
		t.Logf("the workload cluster cannot be read: %v", err)
		return sample, false
	}
	nodeFields, podFields := fieldsAfterLine(out, "NODE"), fieldsAfterLine(out, "POD")
	sample.nodeExists = len(nodeFields) > 0 && nodeFields[0] == node
	sample.nodeUnschedulable = sample.nodeExists && len(nodeFields) > 1 && nodeFields[1] == "true"
	sample.podExists = len(podFields) > 0 && podFields[0] == "slow"
	sample.podTerminating = sample.podExists && len(podFields) > 1
	sample.available = strings.Join(fieldsAfterLine(out, "AVAILABLE"), "")
	vmi, err := output(kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", node, "--ignore-not-found",
		"-o", "jsonpath={.metadata.name} {.metadata.deletionTimestamp}"))
	if err != nil {
		t.Logf("the virtual machine %s cannot be read: %v", node, err)
		return sample, false
	}
	vmiFields := strings.Fields(vmi)
	sample.machineExists = len(vmiFields) > 0 && vmiFields[0] == node
	sample.machineDeleting = sample.machineExists && len(vmiFields) > 1
	sample.workerNodes = len(workerNodeNames(workerNodes(t, nodePoolName)))
	return sample, true
}

// fieldsAfterLine returns the fields of the first line of out that starts with a prefix, after it, in their order.
func fieldsAfterLine(out, prefix string) []string {
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, prefix+" "); ok || line == prefix {
			return strings.Fields(rest)
		}
	}
	return nil
}

// verifyScaling verifies NP-090, NP-091, and NP-040. With the Deployment spread on the two nodes, spec.replicas
// becomes three: a third node joins and becomes ready, and the virtual machines of the two nodes stay as they are.
// The Pod slow, which takes 20 seconds to stop, runs on the third node. spec.replicas becomes two again: the third
// node, which was created last, is removed. While the Pod slow is terminating, its Node object is unschedulable and
// the virtual machine is not being deleted yet; the Pod is gone before the virtual machine is deleted, and the virtual
// machine before the Node object. The Deployment always has an available Pod, and the two other nodes stay.
func verifyScaling(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace = "e2e-np090"
	spreadDeployment(t, s.admin, namespace)
	before := map[string]string{}
	for _, m := range poolMachines(t, nodePoolName) {
		before[m.Name] = m.UID
	}
	if len(before) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", before, nodePoolReplicas)
	}

	t.Log("spec.replicas becomes three")
	setNodePoolReplicas(t, nodePoolName, nodePoolReplicas+1)
	nodes := waitForJoinedNodes(t, s.admin, nodePoolName, nodePoolReplicas+1, nodeJoinTimeout)
	var third string
	for _, n := range nodes {
		if _, ok := before[n.Metadata.Name]; !ok {
			third = n.Metadata.Name
		}
	}
	if third == "" {
		t.Fatalf("no new node joined: %v", workerNodeNames(nodes))
	}
	wait.Poll{What: fmt.Sprintf("the new node %s to become ready", third), Within: nodeReadyTimeout,
		Every: 5 * time.Second}.Until(t, func() (bool, string) {
		return workloadNodes(t, s.admin)[third].ready(), "it is not ready"
	})
	t.Logf("the new node %s is ready", third)
	logResourceUsage(t)
	after := map[string]string{}
	for _, m := range poolMachines(t, nodePoolName) {
		after[m.Name] = m.UID
	}
	for name, uid := range before {
		if after[name] != uid {
			t.Errorf("the virtual machine %s of a node that existed was replaced or deleted when spec.replicas grew",
				name)
		}
	}

	applyWorkloadObject(t, s.admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": "slow", "namespace": namespace},
		"spec": map[string]any{
			"nodeName": third, "terminationGracePeriodSeconds": 60,
			"containers": []map[string]any{{
				"name": "slow", "image": etcdClientImage,
				"command": []string{"sh", "-c", `trap 'sleep 20; exit 0' TERM; while true; do sleep 1; done`},
			}},
		},
	})
	runWorkload(t, s.admin, "kubectl -n "+namespace+" wait pod slow --for=condition=Ready --timeout=5m")

	t.Log("spec.replicas becomes two again")
	setNodePoolReplicas(t, nodePoolName, nodePoolReplicas)
	var samples []scaleDownSample
	wait.Poll{What: fmt.Sprintf("the node %s to be removed", third), Within: nodeRemovalTimeout,
		Every: time.Second}.Until(t, func() (bool, string) {
		sample, ok := sampleScaleDown(t, s.admin, third, namespace)
		if ok {
			samples = append(samples, sample)
		}
		state := "no sample yet"
		if len(samples) > 0 {
			state = fmt.Sprint(samples[len(samples)-1:])
		}
		return ok && !sample.nodeExists && !sample.machineExists && sample.workerNodes == nodePoolReplicas, state
	})

	checkScaleDown(t, samples)
	final := map[string]string{}
	for _, m := range poolMachines(t, nodePoolName) {
		final[m.Name] = m.UID
	}
	if len(final) != nodePoolReplicas {
		t.Errorf("the node pool has the virtual machines %v after it shrank, want %d", final, nodePoolReplicas)
	}
	for name, uid := range before {
		if final[name] != uid {
			t.Errorf("the virtual machine %s of a node that existed before the third was removed instead", name)
		}
	}
}

// checkScaleDown checks the samples of the removal of a node for NP-040 and NP-091: the Deployment spread always has
// an available Pod; while the Pod slow is terminating, the Node object is unschedulable and the virtual machine is not
// being deleted; the Pod is gone before the virtual machine is deleted; and the virtual machine is gone before the
// Node object.
func checkScaleDown(t *testing.T, samples []scaleDownSample) {
	t.Helper()
	var terminating, machineGoing, nodeGone *scaleDownSample
	for i := range samples {
		sample := &samples[i]
		if sample.available == "" || sample.available == "0" {
			t.Errorf("the Deployment spread had no available Pod: %s", sample)
		}
		if sample.podTerminating {
			if terminating == nil {
				terminating = sample
			}
			if !sample.nodeUnschedulable || !sample.machineExists || sample.machineDeleting {
				t.Errorf("while the Pod slow was terminating, the Node object was not unschedulable, or the virtual "+
					"machine was being deleted: %s", sample)
			}
		}
		if machineGoing == nil && (!sample.machineExists || sample.machineDeleting) {
			machineGoing = sample
			if sample.podExists {
				t.Errorf("the virtual machine was being deleted while the Pod slow existed: %s", sample)
			}
		}
		if nodeGone == nil && !sample.nodeExists {
			nodeGone = sample
			if sample.machineExists {
				t.Errorf("the Node object was deleted before the virtual machine was gone: %s", sample)
			}
		}
	}
	if terminating == nil {
		t.Errorf("the Pod slow was never seen terminating, so it was not evicted before it was gone")
	}
	for _, sample := range []*scaleDownSample{terminating, machineGoing, nodeGone} {
		if sample != nil {
			t.Logf("%s", sample)
		}
	}
}

// verifyPoolDeletion verifies NP-110: once the NodePool object nodePoolName is deleted, both Node objects are
// unschedulable at the same time, so the nodes are drained at the same time and not one after the other. The virtual
// machines and Node objects of the nodes, the Secrets <name>-ssh-keypair, <node>-userdata, and
// <node>-ssh-host-keypair, and the bootstrap tokens are gone, and the NodePool object is never gone while a virtual
// machine of it is there. The ControlPlane object stays available all the while. The PersistentVolumeClaim that the
// nodes booted from, which was deleted while they ran, is gone once they are.
func verifyPoolDeletion(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	nodes := workerNodeNames(workerNodes(t, nodePoolName))
	if len(nodes) != nodePoolReplicas {
		t.Fatalf("the node pool has the nodes %v, want %d", nodes, nodePoolReplicas)
	}
	secrets := []string{nodePoolSSHSecrets().keyPair}
	for _, n := range nodes {
		secrets = append(secrets, n+"-userdata", nodePoolSSHSecrets().hostKeyPair(n))
	}
	for _, secret := range secrets {
		if !present(t, "secret", secret) {
			t.Errorf("the Secret %s does not exist before the NodePool object is deleted", secret)
		}
	}

	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "nodepool", nodePoolName, "--wait=false"))
	var (
		together      bool
		poolGoneFirst []string
		unavailable   []string
	)
	wait.Poll{What: "the NodePool object, its virtual machines, Node objects, and Secrets to be gone",
		Within: nodeRemovalTimeout, Every: time.Second}.Until(t, func() (bool, string) {
		_, poolExists := readNodePool(t, nodePoolName)
		machinesLeft := poolMachines(t, nodePoolName)
		available, reason, _ := readControlPlaneStatus(t).available()
		if available != "True" {
			unavailable = append(unavailable, fmt.Sprintf("%s (%s) at %v", available, reason, time.Now()))
		}
		if !poolExists && len(machinesLeft) > 0 {
			poolGoneFirst = append(poolGoneFirst, fmt.Sprintf("%v at %v", machinesLeft, time.Now()))
		}
		out, err := s.admin.run(`set -e
nodes=$(kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}={.spec.unschedulable}{" "}{end}')
echo "NODES ${nodes}"`)
		left := map[string]bool{}
		if err == nil {
			unschedulable := 0
			for _, field := range fieldsAfterLine(out, "NODES") {
				name, value, _ := strings.Cut(field, "=")
				if slices.Contains(nodes, name) {
					left[name] = true
					if value == "true" {
						unschedulable++
					}
				}
			}
			if unschedulable == len(nodes) && !together {
				together = true
				t.Logf("both Node objects are unschedulable at %v", time.Now())
			}
		}
		var secretsLeft []string
		for _, secret := range secrets {
			if present(t, "secret", secret) {
				secretsLeft = append(secretsLeft, secret)
			}
		}
		return err == nil && !poolExists && len(machinesLeft) == 0 && len(left) == 0 && len(secretsLeft) == 0,
			fmt.Sprintf("the NodePool object exists (%v), and so do the virtual machines %v, the Node objects %v, "+
				"and the Secrets %v", poolExists, machinesLeft, left, secretsLeft)
	})
	if !together {
		t.Errorf("the Node objects %v were never unschedulable at the same time, so they were not drained together",
			nodes)
	}
	if len(poolGoneFirst) > 0 {
		t.Errorf("the NodePool object was gone while its virtual machines were there: %v", poolGoneFirst)
	}
	if len(unavailable) > 0 {
		t.Errorf("the ControlPlane object was not available while the node pool was deleted: %v", unavailable)
	}
	s.tokens.waitForNoToken(t, 30*time.Second)
	if s.claimDeleted {
		// The claim that the nodes booted from was deleted while they used it, and goes once they are gone.
		if out, err := output(kubectl("-n", etcdNamespace, "wait", "persistentvolumeclaim", nodeImageClaim,
			"--for=delete", "--timeout=2m")); err != nil {
			t.Errorf("the PersistentVolumeClaim %s is still there after the nodes are gone: %v\n%s", nodeImageClaim,
				err, out)
		}
	}
	logResourceUsage(t)
}
