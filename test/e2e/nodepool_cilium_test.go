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

// The checks of this file verify, in TestNodePool, what Cilium does on real nodes when the operator installs it:
// the network of the Pods (CP-205), NetworkPolicies (CP-206), and what Cilium writes, which the operator leaves
// alone (CP-191, CP-209).
package e2e

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// networkPolicyBound is the bound of CP-206 for a new or changed NetworkPolicy.
	networkPolicyBound = time.Minute
	// networkPolicyConnectTimeout is how long a client of the check of CP-206 waits for an answer, in seconds: "a
	// few seconds" of the plan of CP-206.
	networkPolicyConnectTimeout = 3
)

// ciliumCRDs are CustomResourceDefinitions that the Cilium agents wait for, which the Cilium operator creates
// (CP-209).
var ciliumCRDs = []string{
	"ciliumendpoints.cilium.io",
	"ciliumidentities.cilium.io",
	"ciliumnetworkpolicies.cilium.io",
	"ciliumnodes.cilium.io",
}

// controlPlaneConditionOf is a condition of the ControlPlane object.
type controlPlaneConditionOf struct {
	Status, Reason, Message string
}

// controlPlaneCondition returns a condition of the status of the ControlPlane object, or the zero value without one.
func controlPlaneCondition(status controlPlaneStatus, conditionType string) controlPlaneConditionOf {
	for _, c := range status.Conditions {
		if c.Type == conditionType {
			return controlPlaneConditionOf{Status: c.Status, Reason: c.Reason, Message: c.Message}
		}
	}
	return controlPlaneConditionOf{}
}

// nodeNetwork is spec.podCIDR and the internal address of a Node object of the workload cluster.
type nodeNetwork struct {
	podCIDR  netip.Prefix
	internal string
}

// readNodeNetwork reads spec.podCIDR and the internal address of a Node object of the workload cluster.
func readNodeNetwork(t *testing.T, admin clientPod, name string) nodeNetwork {
	t.Helper()
	out := strings.Fields(runWorkload(t, admin, "kubectl get node "+name+
		` -o jsonpath='{.spec.podCIDR} {.status.addresses[?(@.type=="InternalIP")].address}'`))
	if len(out) != 2 {
		t.Fatalf("the Node object %s has the range and the internal address %v", name, out)
	}
	prefix, err := netip.ParsePrefix(out[0])
	if err != nil {
		t.Fatalf("the Node object %s has the range %q: %v", name, out[0], err)
	}
	return nodeNetwork{podCIDR: prefix, internal: out[1]}
}

// createNetworkPods creates, in a namespace of the workload cluster, a Pod of a name on each node of the node pool
// nodePoolName, with the labels, a container shell that runs curl, and a container netexec that answers HTTP on port
// 8080, and waits until they are ready. It returns the names of the Pods, one for each node, in the order of the
// nodes.
func createNetworkPods(t *testing.T, admin clientPod, namespace, prefix string, labels map[string]string,
	nodes []machine) []string {
	t.Helper()
	var names []string
	for i, n := range nodes {
		name := fmt.Sprintf("%s-%d", prefix, i)
		names = append(names, name)
		applyWorkloadObject(t, admin, map[string]any{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": name, "namespace": namespace, "labels": labels},
			"spec": map[string]any{
				"nodeName": n.Name, "terminationGracePeriodSeconds": 0,
				"containers": []map[string]any{
					{"name": "shell", "image": etcdClientImage, "command": []string{"sleep", "3600"}},
					{
						"name": "netexec", "image": tunnelServerImage,
						"args":           []string{"netexec", "--http-port=8080", "--udp-port=-1"},
						"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
					},
				},
			},
		})
	}
	runWorkload(t, admin, "kubectl -n "+namespace+" wait pod "+strings.Join(names, " ")+
		" --for=condition=Ready --timeout=5m")
	return names
}

// workloadPodIP reads the address of a Pod of the workload cluster.
func workloadPodIP(t *testing.T, admin clientPod, namespace, pod string) netip.Addr {
	t.Helper()
	raw := strings.TrimSpace(runWorkload(t, admin,
		"kubectl -n "+namespace+" get pod "+pod+" -o jsonpath='{.status.podIP}'"))
	address, err := netip.ParseAddr(raw)
	if err != nil {
		t.Fatalf("the Pod %s/%s of the workload cluster has the address %q: %v", namespace, pod, raw, err)
	}
	return address
}

// verifyPodNetwork verifies CP-205 on the two nodes of the node pool nodePoolName, which verifyNodesReady found ready
// with nothing installed by the test. No network plugin but Cilium runs: the only DaemonSets of the workload cluster
// are those of the add-ons, and the directory of the configuration of CNI of each node has only the configuration of
// Cilium, apart from files that Cilium renamed to end in .cilium_bak, which it does with the configuration of other
// plugins. A Pod on each node, not on the network of its node, has an address from spec.podCIDR of its node, reaches
// the Pod on the other node at its address, and reaches a Pod of the management cluster, which reports the internal
// address of the node of the client as the source.
func verifyPodNetwork(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace = "e2e-cp205"
	runWorkload(t, s.admin, "kubectl create namespace "+namespace)
	t.Cleanup(func() {
		_, _ = s.admin.run("kubectl delete namespace " + namespace + " --ignore-not-found --wait=false")
	})
	waitForWorkloadObject(t, s.admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")

	daemonSets := strings.Fields(runWorkload(t, s.admin, "kubectl get daemonsets --all-namespaces "+
		`-o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name}{"\n"}{end}'`))
	sort.Strings(daemonSets)
	if want := []string{"kube-system/cilium", "kube-system/konnectivity-agent", "kube-system/kube-proxy"}; !slices.Equal(
		daemonSets, want) {
		t.Errorf("the workload cluster has the DaemonSets %v, want %v", daemonSets, want)
	}
	nodes := poolMachines(t, nodePoolName)
	sessions := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser},
		"echo \"CNI $(sudo ls /etc/cni/net.d | tr '\\n' ' ')\"\n")
	for _, n := range nodes {
		files := fieldsAfter(sessions[n.Name][loginUser].output, "CNI")
		active := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return strings.HasSuffix(f, ".cilium_bak") })
		if !slices.Equal(active, []string{"05-cilium.conflist"}) {
			t.Errorf("/etc/cni/net.d of the node %s has %v, want only the configuration of Cilium", n.Name, files)
		}
	}

	_, server := startManagementPod(t, "cp205-http", map[string]any{
		"containers": []map[string]any{{
			"name": "http", "image": tunnelServerImage, "args": []string{"netexec", "--http-port=8080", "--udp-port=-1"},
			"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
		}},
	}, true)

	pods := createNetworkPods(t, s.admin, namespace, "peer", map[string]string{"app": "peer"}, nodes)
	addresses := make([]netip.Addr, len(pods))
	networks := make([]nodeNetwork, len(nodes))
	for i, pod := range pods {
		addresses[i] = workloadPodIP(t, s.admin, namespace, pod)
		networks[i] = readNodeNetwork(t, s.admin, nodes[i].Name)
		if !networks[i].podCIDR.Contains(addresses[i]) {
			t.Errorf("the Pod %s on the node %s has the address %s, outside spec.podCIDR %s of its node", pod,
				nodes[i].Name, addresses[i], networks[i].podCIDR)
		}
	}
	for i, pod := range pods {
		other := (i + 1) % len(pods)
		out := execInWorkloadPod(t, s.admin, namespace, pod, "shell", fmt.Sprintf(`
echo "PEER $(curl -sS --max-time 5 --retry 5 --retry-all-errors http://%s:8080/hostname 2>&1)"
echo "OUTSIDE $(curl -sS --max-time 5 --retry 5 --retry-all-errors http://%s:8080/clientip 2>&1)"
`, addresses[other], server))
		where := fmt.Sprintf("the Pod %s on the node %s", pod, nodes[i].Name)
		if got := fieldsAfter(out, "PEER"); !slices.Equal(got, []string{pods[other]}) {
			t.Errorf("%s was answered by %v at the address %s of the Pod %s on the node %s", where, got,
				addresses[other], pods[other], nodes[other].Name)
		}
		got := fieldsAfter(out, "OUTSIDE")
		source := ""
		if len(got) == 1 {
			if address, err := netip.ParseAddrPort(got[0]); err == nil {
				source = address.Addr().String()
			}
		}
		if source != networks[i].internal {
			t.Errorf("%s reached the Pod %s of the management cluster, which saw it as %v, not as the address %s "+
				"of its node", where, server, got, networks[i].internal)
		}
	}
}

// networkPolicyProbe is what a round of the clients of the check of CP-206 saw: for each client, whether the server
// answered it.
type networkPolicyProbe map[string]bool

// probeNetworkPolicy lets every client connect to the server at once, each waiting at most
// networkPolicyConnectTimeout seconds, and returns which of them the server answered.
func probeNetworkPolicy(t *testing.T, admin clientPod, namespace string, clients []string,
	server netip.Addr) networkPolicyProbe {
	t.Helper()
	var script strings.Builder
	for _, client := range clients {
		fmt.Fprintf(&script, "(echo \"%[1]s $(kubectl -n %[2]s exec %[1]s -c shell -- curl -s -o /dev/null "+
			"-w '%%{http_code}' --max-time %[3]d http://%[4]s:8080/hostname 2>/dev/null)\") &\n", client, namespace,
			networkPolicyConnectTimeout, server)
	}
	script.WriteString("wait\n")
	out := runWorkload(t, admin, script.String())
	probe := networkPolicyProbe{}
	for _, client := range clients {
		probe[client] = slices.Equal(fieldsAfter(out, client), []string{"200"})
	}
	return probe
}

// waitForNetworkPolicy waits until a round of the clients sees exactly the allowed clients answered, and returns how
// long that took since a time. It fails the test when the bound of CP-206 has passed by twice.
func waitForNetworkPolicy(t *testing.T, admin clientPod, namespace string, clients []string, server netip.Addr,
	allowed func(client string) bool, since time.Time, what string) time.Duration {
	t.Helper()
	var took time.Duration
	wait.Poll{What: "the clients to see " + what, Within: 2 * networkPolicyBound, Every: time.Second,
		Since: since}.Until(t, func() (bool, string) {
		probe := probeNetworkPolicy(t, admin, namespace, clients, server)
		var wrong []string
		for _, client := range clients {
			if probe[client] != allowed(client) {
				wrong = append(wrong, fmt.Sprintf("%s answered %v", client, probe[client]))
			}
		}
		took = time.Since(since)
		return len(wrong) == 0, strings.Join(wrong, ", ")
	})
	return took
}

// verifyNetworkPolicy verifies CP-206. A server Pod on the first node of the node pool nodePoolName, and on each node
// a client with the label access=a and a client with the label access=b, which all reach the server first. A
// NetworkPolicy that selects the server and allows ingress only from Pods with access=a keeps the clients with
// access=b out, whose connections fail within networkPolicyConnectTimeout seconds, and lets the clients with access=a
// in, within one minute after it is created. Once it changes to allow only access=b, the clients swap places within
// one minute. The clients run all the while.
func verifyNetworkPolicy(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	const namespace = "e2e-cp206"
	runWorkload(t, s.admin, "kubectl create namespace "+namespace)
	t.Cleanup(func() {
		_, _ = s.admin.run("kubectl delete namespace " + namespace + " --ignore-not-found --wait=false")
	})
	waitForWorkloadObject(t, s.admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")
	nodes := poolMachines(t, nodePoolName)
	server := createNetworkPods(t, s.admin, namespace, "server", map[string]string{"app": "server"}, nodes[:1])[0]
	serverIP := workloadPodIP(t, s.admin, namespace, server)

	var clients []string
	labels := map[string]string{}
	for _, access := range []string{"a", "b"} {
		for _, name := range createNetworkPods(t, s.admin, namespace, "client-"+access,
			map[string]string{"access": access}, nodes) {
			clients = append(clients, name)
			labels[name] = access
		}
	}
	t.Logf("the server %s at %s on the node %s, and the clients %v on the nodes %v", server, serverIP, nodes[0].Name,
		clients, workerNodeNamesOf(nodes))

	took := waitForNetworkPolicy(t, s.admin, namespace, clients, serverIP,
		func(string) bool { return true }, time.Now(), "the clients started")
	t.Logf("without a NetworkPolicy, every client reached the server within %v", took.Round(time.Second))

	policy := func(access string) map[string]any {
		return map[string]any{
			"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
			"metadata": map[string]any{"name": "server", "namespace": namespace},
			"spec": map[string]any{
				"podSelector": map[string]any{"matchLabels": map[string]string{"app": "server"}},
				"policyTypes": []string{"Ingress"},
				"ingress": []map[string]any{{
					"from": []map[string]any{{
						"podSelector": map[string]any{"matchLabels": map[string]string{"access": access}},
					}},
				}},
			},
		}
	}
	for _, access := range []string{"a", "b"} {
		action := "created"
		if access == "b" {
			action = "changed"
		}
		applyWorkloadObject(t, s.admin, policy(access))
		applied := time.Now()
		took := waitForNetworkPolicy(t, s.admin, namespace, clients, serverIP,
			func(client string) bool { return labels[client] == access }, applied,
			fmt.Sprintf("the NetworkPolicy was %s to allow access=%s", action, access))
		t.Logf("the NetworkPolicy that allows only access=%s was enforced %v after it was %s", access,
			took.Round(time.Second), action)
		if took > networkPolicyBound {
			t.Errorf("the NetworkPolicy that allows only access=%s was enforced %v after it was %s, more than %v",
				access, took.Round(time.Second), action, networkPolicyBound)
		}
	}
}

// workerNodeNamesOf returns the names of virtual machines.
func workerNodeNamesOf(machines []machine) []string {
	var names []string
	for _, m := range machines {
		names = append(names, m.Name)
	}
	return names
}

// verifyWritesWithCilium verifies CP-209 and CP-191 with the nodes of the node pool nodePoolName and a running Cilium,
// whose agents verifyNodesReady found ready. The CustomResourceDefinitions that the agents wait for exist, as does a
// CiliumNode for each node, which the agents and the Cilium operator create. No CustomResourceDefinition and no object
// of a kind of the API group cilium.io has an entry of the operator, and every object with one is an object of the
// control plane in the workload cluster.
func verifyWritesWithCilium(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	for _, crd := range ciliumCRDs {
		waitForWorkloadObject(t, s.admin, time.Minute, "customresourcedefinition", crd)
	}
	for _, n := range poolMachines(t, nodePoolName) {
		waitForWorkloadObject(t, s.admin, time.Minute, "ciliumnode", n.Name)
	}
	objects := workloadObjects(t, s.admin)
	var crds, ofCilium []string
	for _, object := range objects {
		group, _, _ := strings.Cut(object.APIVersion, "/")
		switch {
		case object.Kind == "CustomResourceDefinition":
			crds = append(crds, object.Metadata.Name)
		case group == "cilium.io":
			ofCilium = append(ofCilium, object.String())
		default:
			continue
		}
		if object.writtenByTheOperator() {
			t.Errorf("%s has an entry of the operator, and Cilium writes it", object)
		}
	}
	for _, crd := range ciliumCRDs {
		if !slices.Contains(crds, crd) {
			t.Errorf("the workload cluster lists no CustomResourceDefinition %s", crd)
		}
	}
	t.Logf("the workload cluster has %d CustomResourceDefinitions and %d objects of cilium.io: %v", len(crds),
		len(ofCilium), ofCilium)
	checkWritesOfTheOperator(t, objects)
}
