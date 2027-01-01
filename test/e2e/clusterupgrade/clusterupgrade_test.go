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

package clusterupgrade

import (
	"slices"
	"strings"
	"testing"
)

const (
	from = "v1.36.8"
	to   = "v1.37.0"
	// konnectivity is the image of the konnectivity servers, which the upgrade does not change.
	konnectivity = "registry.k8s.io/kas-network-proxy/proxy-server:v0.37.3"
)

var upgrade = Upgrade{From: from, To: to, Nodes: 2, AppNamespace: "app", AppLabels: map[string]string{"app": "web"},
	Budget: 3}

// pods returns the Pods of the workload on the nodes: two Pods of the Deployment on each node in nodes, and a Pod of
// kube-proxy, of Cilium, and of the agent on each, and CoreDNS on the first.
func pods(proxy string, nodes ...string) []Pod {
	var all []Pod
	for i, n := range nodes {
		for j := range 2 {
			all = append(all, Pod{Namespace: "app", Name: "web-" + n + "-" + string(rune('a'+j)), UID: "uid-web-" + n +
				string(rune('a'+j)), Node: n, Owner: "ReplicaSet/web-1", Labels: map[string]string{"app": "web"},
				Ready: true})
		}
		all = append(all,
			Pod{Namespace: "kube-system", Name: "kube-proxy-" + n, UID: "uid-proxy-" + proxy + "-" + n, Node: n,
				Owner: KubeProxy, Images: []string{"registry.k8s.io/kube-proxy:" + proxy}, Ready: true},
			Pod{Namespace: "kube-system", Name: "cilium-" + n, UID: "uid-cilium-" + n, Node: n,
				Owner: "DaemonSet/cilium", Ready: true},
			Pod{Namespace: "kube-system", Name: "konnectivity-agent-" + n, UID: "uid-agent-" + n, Node: n,
				Owner: "DaemonSet/konnectivity-agent", Ready: true})
		if i == 0 {
			all = append(all, Pod{Namespace: "kube-system", Name: "coredns-" + n, UID: "uid-coredns-" + n, Node: n,
				Owner: "ReplicaSet/coredns-1", Ready: true})
		}
	}
	return all
}

func node(name, version string) Node { return Node{Name: name, Version: version, Ready: true} }

// good returns the samples of an upgrade as the specification wants it: the control plane first, with kube-proxy
// replaced last, then the two nodes one at a time, each drained after a new one is ready.
func good() []Sample {
	old := []Node{node("old-a", from), node("old-b", from)}
	s := func(at int64, cp string, apiServers []string, nodes []Node, pods []Pod) Sample {
		servers := make([]string, len(apiServers))
		for i := range servers {
			servers[i] = konnectivity
		}
		return Sample{At: at, ClusterAvailable: "True", ControlPlaneAvailable: "True", ControlPlaneVersion: cp,
			APIServers: apiServers, KonnectivityServers: servers, WorkloadRead: true, Nodes: nodes, Pods: pods}
	}
	// The Pods of the Deployment that the drains move, one at a time.
	drainingA := pods(to, "old-a", "old-b")
	drainingA[0].Deleting = true
	movedA := slices.Concat(pods(to, "old-b"), []Pod{
		{Namespace: "app", Name: "web-new-a-a", UID: "uid-new-aa", Node: "new-a", Owner: "ReplicaSet/web-1",
			Labels: map[string]string{"app": "web"}, Ready: true},
		{Namespace: "app", Name: "web-new-a-b", UID: "uid-new-ab", Node: "new-a", Owner: "ReplicaSet/web-1",
			Labels: map[string]string{"app": "web"}, Ready: true},
	})
	movedAll := pods(to, "new-a", "new-b")
	return []Sample{
		s(0, from, []string{from, from}, old, pods(from, "old-a", "old-b")),
		s(1, from, []string{from, from, to}, old, pods(from, "old-a", "old-b")),
		s(2, from, []string{to, to}, old, pods(from, "old-a", "old-b")),
		s(3, from, []string{to, to}, old, pods(to, "old-a", "old-b")),
		s(4, to, []string{to, to}, old, pods(to, "old-a", "old-b")),
		s(5, to, []string{to, to}, append(slices.Clone(old), node("new-a", to)), pods(to, "old-a", "old-b")),
		s(6, to, []string{to, to}, []Node{{Name: "old-a", Version: from, Ready: true, Unschedulable: true},
			node("old-b", from), node("new-a", to)}, drainingA),
		s(7, to, []string{to, to}, []Node{node("old-b", from), node("new-a", to)}, movedA),
		s(8, to, []string{to, to}, []Node{node("old-b", from), node("new-a", to), node("new-b", to)}, movedA),
		s(9, to, []string{to, to}, []Node{{Name: "old-b", Version: from, Ready: true, Unschedulable: true},
			node("new-a", to), node("new-b", to)}, movedA),
		s(10, to, []string{to, to}, []Node{node("new-a", to), node("new-b", to)}, movedAll),
	}
}

// expect fails the test unless exactly the problems that contain each of want are reported, in any order, or none
// when want is empty.
func expect(t *testing.T, problems []string, want ...string) {
	t.Helper()
	if len(want) == 0 && len(problems) > 0 {
		t.Errorf("want no problem, got:\n%s", strings.Join(problems, "\n"))
	}
	for _, w := range want {
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, w) }) {
			t.Errorf("want a problem with %q, got:\n%s", w, strings.Join(problems, "\n"))
		}
	}
	if len(want) > 0 && len(problems) == 0 {
		t.Error("want problems, got none")
	}
}

func TestMinorOf(t *testing.T) {
	for _, c := range []struct {
		version      string
		major, minor int
		ok           bool
	}{
		{"v1.37.0", 1, 37, true},
		{"v1.36.8", 1, 36, true},
		{"v1.37.0-rc.1", 1, 37, true},
		{"1.37.0", 0, 0, false},
		{"v1.37", 0, 0, false},
		{"vx.37.0", 0, 0, false},
		{"v1.y.0", 0, 0, false},
		{"", 0, 0, false},
	} {
		major, minor, ok := MinorOf(c.version)
		if major != c.major || minor != c.minor || ok != c.ok {
			t.Errorf("MinorOf(%q) = %d, %d, %t, want %d, %d, %t", c.version, major, minor, ok, c.major, c.minor, c.ok)
		}
	}
}

func TestGoodUpgradeHasNoProblem(t *testing.T) {
	samples := good()
	before := samples[0].Pods
	expect(t, CheckOrder(upgrade, samples))
	expect(t, CheckReplacement(upgrade, samples))
	expect(t, CheckBudget(upgrade, samples))
	expect(t, CheckPodsKept(before, samples))
	expect(t, CheckAddonPods(before, []string{"DaemonSet/cilium", "DaemonSet/konnectivity-agent",
		"ReplicaSet/coredns-1"}, samples))
	expect(t, CheckAvailable(samples))
	expect(t, CheckComplete(upgrade, samples[len(samples)-1]))
	if got := Replaced(AppPods(upgrade, before), samples); len(got) != 4 {
		t.Errorf("Replaced = %v, want the four Pods of the Deployment", got)
	}
	if got := LongestGap(samples); got != 1 {
		t.Errorf("LongestGap = %d, want 1", got)
	}
}

// TestCheckOrder sees UPG-062 fail without the wait of NP-140: a node of the new minor version before the control
// plane is at it, and one newer than a Pod of the API server.
func TestCheckOrder(t *testing.T) {
	samples := good()
	samples[3].Nodes = append(slices.Clone(samples[3].Nodes), node("new-a", to))
	expect(t, CheckOrder(upgrade, samples), "the node new-a of v1.37.0 exists while the control plane is at \"v1.36.8\"")

	samples = good()
	samples[1].Nodes = append(slices.Clone(samples[1].Nodes), node("new-a", to))
	expect(t, CheckOrder(upgrade, samples),
		"the node new-a runs v1.37.0, a higher minor version than the Pod of the API server of v1.36.8",
		"exists while the control plane is at")

	samples = good()
	samples[1].Nodes = append(slices.Clone(samples[1].Nodes), node("new-a", to))
	samples[1].WorkloadRead = false
	expect(t, CheckOrder(upgrade, samples))
}

// TestCheckReplacement sees UPG-063 fail without the order and without NP-031.
func TestCheckReplacement(t *testing.T) {
	t.Run("a node drained before the control plane is at the new version", func(t *testing.T) {
		samples := good()
		samples[2].Nodes = []Node{{Name: "old-a", Version: from, Ready: true, Unschedulable: true}, node("old-b", from),
			node("new-a", to)}
		expect(t, CheckReplacement(upgrade, samples), "the node old-a is unschedulable while the control plane is at")
	})
	t.Run("a node drained before a new one is ready", func(t *testing.T) {
		samples := good()
		samples[5].Nodes = []Node{{Name: "old-a", Version: from, Ready: true, Unschedulable: true},
			node("old-b", from), {Name: "new-a", Version: to}}
		expect(t, CheckReplacement(upgrade, samples), "1 nodes are unschedulable, and only 0 ready nodes",
			"only 1 nodes are ready and schedulable, want at least 2")
	})
	t.Run("both old nodes drained with one new node", func(t *testing.T) {
		samples := good()
		samples[6].Nodes = []Node{{Name: "old-a", Version: from, Ready: true, Unschedulable: true},
			{Name: "old-b", Version: from, Ready: true, Unschedulable: true}, node("new-a", to)}
		expect(t, CheckReplacement(upgrade, samples), "2 nodes are unschedulable, and only 1 ready nodes")
	})
	t.Run("an old node that is not ready", func(t *testing.T) {
		samples := good()
		samples[2].Nodes = []Node{{Name: "old-a", Version: from}, node("old-b", from)}
		expect(t, CheckReplacement(upgrade, samples), "only 1 nodes are ready and schedulable")
	})
	t.Run("two new nodes at once", func(t *testing.T) {
		samples := good()
		samples[5].Nodes = append(slices.Clone(samples[5].Nodes), Node{Name: "new-b", Version: to})
		expect(t, CheckReplacement(upgrade, samples), "4 nodes are not being removed, want at most 3")
	})
	t.Run("a sample without the workload cluster", func(t *testing.T) {
		samples := good()
		samples[2].Nodes = nil
		samples[2].WorkloadRead = false
		expect(t, CheckReplacement(upgrade, samples))
	})
}

// TestCheckBudget sees the second half of UPG-064 fail when a drain does not respect the PodDisruptionBudget.
func TestCheckBudget(t *testing.T) {
	samples := good()
	samples[6].Pods[1].Deleting = true
	expect(t, CheckBudget(upgrade, samples), "only 2 Pods of the Deployment are available, want at least 3")

	samples = good()
	samples[7].Pods[0].Ready = false
	samples[7].Pods[1].Ready = false
	expect(t, CheckBudget(upgrade, samples), "only 2 Pods")

	samples = good()
	samples[7].Pods = samples[7].Pods[2:]
	samples[7].WorkloadRead = false
	expect(t, CheckBudget(upgrade, samples))
}

// TestCheckPodsKept sees UPG-064 fail, apart from the budget, when the upgrade deletes, evicts, replaces, or
// restarts a Pod other than by the drain of its node, and leaves the Pods of kube-proxy out.
func TestCheckPodsKept(t *testing.T) {
	before := good()[0].Pods
	for _, c := range []struct {
		what   string
		sample int
		change func(s *Sample)
		want   string
	}{
		{"a Pod is gone", 2, func(s *Sample) { s.Pods = s.Pods[1:] },
			"the Pod app/web-old-a-a of ReplicaSet/web-1 is deleted, evicted, or replaced while its node old-a is " +
				"schedulable"},
		{"a Pod is new", 2, func(s *Sample) { s.Pods[0].UID = "other" }, "the Pod app/web-old-a-a"},
		{"CoreDNS restarted", 2, func(s *Sample) { s.Pods[len(s.Pods)/2].Restarts = 1 }, "has 1 restarts instead of 0"},
		{"a Pod is being deleted", 2, func(s *Sample) { s.Pods[1].Deleting = true }, "app/web-old-a-b"},
		{"a Pod on the node that is not drained", 6, func(s *Sample) {
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Name == "web-old-b-a" })
			s.Pods[i].Deleting = true
		}, "the Pod app/web-old-b-a of ReplicaSet/web-1 is deleted, evicted, or replaced while its node old-b"},
		{"CoreDNS replaced after the control plane", 4, func(s *Sample) {
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Name == "coredns-old-a" })
			s.Pods[i].UID = "other"
		}, "the Pod kube-system/coredns-old-a"},
	} {
		t.Run(c.what, func(t *testing.T) {
			samples := good()
			samples[c.sample].Pods = slices.Clone(samples[c.sample].Pods)
			c.change(&samples[c.sample])
			expect(t, CheckPodsKept(before, samples), c.want)
		})
	}
	t.Run("the Pods of kube-proxy are replaced by the upgrade", func(t *testing.T) {
		samples := good()
		samples[2].Pods = slices.Clone(samples[2].Pods)
		samples[2].Pods[2].Restarts = 1
		samples[2].Pods[2].UID = "other"
		expect(t, CheckPodsKept(before, samples))
	})
	t.Run("once a Pod is reported, it is not reported again", func(t *testing.T) {
		samples := good()[:4]
		for i := range samples {
			samples[i].Pods = samples[i].Pods[1:]
		}
		if problems := CheckPodsKept(before, samples); len(problems) != 1 {
			t.Errorf("want one problem, got:\n%s", strings.Join(problems, "\n"))
		}
	})
	t.Run("a sample without the workload cluster", func(t *testing.T) {
		samples := good()
		samples[2].Pods = nil
		samples[2].WorkloadRead = false
		expect(t, CheckPodsKept(before, samples))
	})
}

// TestCheckAddonPods sees the part of UPG-068 about the Pods fail when the upgrade replaces or restarts a Pod of an
// add-on on a node that is not drained.
func TestCheckAddonPods(t *testing.T) {
	owners := []string{"DaemonSet/cilium", "DaemonSet/konnectivity-agent", "ReplicaSet/coredns-1"}
	before := good()[0].Pods
	samples := good()
	i := slices.IndexFunc(samples[5].Pods, func(p Pod) bool { return p.Name == "cilium-old-b" })
	samples[5].Pods[i].UID = "other"
	expect(t, CheckAddonPods(before, owners, samples),
		"the Pod kube-system/cilium-old-b of DaemonSet/cilium is deleted, evicted, or replaced while its node old-b is schedulable")

	samples = good()
	i = slices.IndexFunc(samples[4].Pods, func(p Pod) bool { return p.Name == "coredns-old-a" })
	samples[4].Pods[i].Restarts = 2
	expect(t, CheckAddonPods(before, owners, samples), "has 2 restarts instead of 0")

	samples = good()
	i = slices.IndexFunc(samples[3].Pods, func(p Pod) bool { return p.Name == "konnectivity-agent-old-a" })
	samples[3].Pods = slices.Delete(slices.Clone(samples[3].Pods), i, i+1)
	expect(t, CheckAddonPods(before, owners, samples), "konnectivity-agent-old-a")

	samples = good()
	i = slices.IndexFunc(samples[3].Pods, func(p Pod) bool { return p.Name == "konnectivity-agent-old-a" })
	samples[3].Pods = slices.Delete(slices.Clone(samples[3].Pods), i, i+1)
	samples[3].WorkloadRead = false
	expect(t, CheckAddonPods(before, owners, samples))
}

// TestCheckAvailable sees the part of UPG-065 about Available fail on either object.
func TestCheckAvailable(t *testing.T) {
	samples := good()
	samples[3].ControlPlaneAvailable = "False"
	expect(t, CheckAvailable(samples), `the condition Available is "False" on the ControlPlane and "True"`)
	samples = good()
	samples[8].ClusterAvailable = ""
	expect(t, CheckAvailable(samples), `"True" on the ControlPlane and "" on the Cluster object`)
}

// TestCheckKonnectivityServers sees UPG-068 fail for a konnectivity server of another image, and for a Pod of the
// API server without one.
func TestCheckKonnectivityServers(t *testing.T) {
	samples := good()
	samples[3].KonnectivityServers[0] = "registry.k8s.io/kas-network-proxy/proxy-server:v0.99.0"
	expect(t, CheckKonnectivityServers(konnectivity, samples),
		"a konnectivity server runs registry.k8s.io/kas-network-proxy/proxy-server:v0.99.0, and all ran "+konnectivity)
	samples = good()
	samples[5].KonnectivityServers = samples[5].KonnectivityServers[1:]
	expect(t, CheckKonnectivityServers(konnectivity, samples), "Pods of the API server have 1 konnectivity servers")
}

// TestCheckComplete sees UPG-060 fail for each thing that it asks of the workload cluster.
func TestCheckComplete(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(s *Sample)
		want   string
	}{
		{"the control plane is behind", func(s *Sample) { s.ControlPlaneVersion = from }, "the control plane is at"},
		{"a node too few", func(s *Sample) { s.Nodes = s.Nodes[1:] }, "has 1 nodes, want 2"},
		{"an old node", func(s *Sample) { s.Nodes[0].Version = from }, "the node new-a runs v1.36.8"},
		{"a node not ready", func(s *Sample) { s.Nodes[1].Ready = false }, "the node new-b runs v1.37.0, ready=false"},
		{"an unschedulable node", func(s *Sample) { s.Nodes[1].Unschedulable = true }, "unschedulable=true"},
		{"kube-proxy of the old version", func(s *Sample) {
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Name == "kube-proxy-new-a" })
			s.Pods[i].Images = []string{"registry.k8s.io/kube-proxy:" + from}
		}, "the node new-a has no ready Pod of kube-proxy of v1.37.0"},
		{"kube-proxy not ready", func(s *Sample) {
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Name == "kube-proxy-new-b" })
			s.Pods[i].Ready = false
		}, "the node new-b has no ready Pod of kube-proxy"},
		{"the workload cluster unread", func(s *Sample) { s.WorkloadRead = false }, "could not be read"},
	} {
		t.Run(c.what, func(t *testing.T) {
			samples := good()
			last := samples[len(samples)-1]
			last.Nodes = slices.Clone(last.Nodes)
			last.Pods = slices.Clone(last.Pods)
			c.change(&last)
			expect(t, CheckComplete(upgrade, last), c.want)
		})
	}
}
