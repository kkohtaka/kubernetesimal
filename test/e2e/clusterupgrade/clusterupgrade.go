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

// Package clusterupgrade decides, from what the end-to-end test of an upgrade of a Cluster object by one Kubernetes
// minor version recorded (TestClusterUpgrade, issue #743), whether the upgrade was carried out as UPG-060 and UPG-062
// to UPG-065 and UPG-068 of docs/specs/upgrade/spec.md say. The test reads the cluster over and over while the upgrade
// runs, each time into a Sample, and these functions check the samples: each returns one line for every problem that
// it finds, and none when the samples show what the requirement asks for.
package clusterupgrade

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// KubeProxy is the owner of the Pods of kube-proxy, "<kind>/<name>", which an upgrade replaces (CP-266).
const KubeProxy = "DaemonSet/kube-proxy"

// Node is a Node object of the workload cluster.
type Node struct {
	Name string
	// Version is status.nodeInfo.kubeletVersion.
	Version       string
	Ready         bool
	Unschedulable bool
}

// Pod is a Pod of the workload cluster.
type Pod struct {
	Namespace, Name, UID string
	// Node is spec.nodeName.
	Node string
	// Owner is "<kind>/<name>" of the controller that owns the Pod, or empty.
	Owner string
	// Restarts is the sum of the restart counts of its containers.
	Restarts int
	// Images are the images of its containers.
	Images   []string
	Labels   map[string]string
	Ready    bool
	Deleting bool
}

// Key is "<namespace>/<name>" of the Pod.
func (p Pod) Key() string { return p.Namespace + "/" + p.Name }

// Sample is what the test read in one round. The ControlPlane and the Cluster object are read first, then the Pods
// of the API server, and then the workload cluster, so that a Node object of a sample is never older than the
// versions that the sample has of the control plane.
type Sample struct {
	// At is when the round began, in seconds.
	At int64
	// ClusterAvailable and ControlPlaneAvailable are the statuses of the condition Available of the Cluster and of
	// the ControlPlane object.
	ClusterAvailable, ControlPlaneAvailable string
	// ControlPlaneVersion is status.version of the ControlPlane object: the version that the control plane is at.
	ControlPlaneVersion string
	// APIServers are the versions of the Pods of the API server, the tags of their images.
	APIServers []string
	// KonnectivityServers are the images of the konnectivity servers, one for each Pod of the API server that runs
	// one next to it.
	KonnectivityServers []string
	// WorkloadRead is false when the workload cluster could not be read in the round: Nodes and Pods are then empty
	// and checked by nothing.
	WorkloadRead bool
	Nodes        []Node
	Pods         []Pod
}

// Upgrade is the upgrade that the samples are of.
type Upgrade struct {
	// From and To are the versions of the control plane before and after the upgrade.
	From, To string
	// Nodes is the desired number of nodes of the only node pool of the cluster.
	Nodes int
	// AppNamespace and AppLabels select the Pods of the Deployment of the workload, and Budget is minAvailable of
	// its PodDisruptionBudget.
	AppNamespace string
	AppLabels    map[string]string
	Budget       int
}

// MinorOf returns the major and the minor version of a version of the form vMAJOR.MINOR.PATCH, with anything after
// the patch version ignored, and whether it has that form.
func MinorOf(version string) (major, minor int, ok bool) {
	rest, found := strings.CutPrefix(version, "v")
	if !found {
		return 0, 0, false
	}
	parts := strings.SplitN(rest, ".", 3)
	if len(parts) != 3 {
		return 0, 0, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	minor, err = strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// newerMinor reports whether the minor version of a is higher than that of b. A version without the form is never
// newer, and is reported by the checks that need it.
func newerMinor(a, b string) bool {
	aMajor, aMinor, okA := MinorOf(a)
	bMajor, bMinor, okB := MinorOf(b)
	if !okA || !okB {
		return false
	}
	return aMajor > bMajor || (aMajor == bMajor && aMinor > bMinor)
}

// sameMinor reports whether a and b have the same major and minor version.
func sameMinor(a, b string) bool {
	aMajor, aMinor, okA := MinorOf(a)
	bMajor, bMinor, okB := MinorOf(b)
	return okA && okB && aMajor == bMajor && aMinor == bMinor
}

// String describes a sample in a line, for the problems.
func (s Sample) String() string {
	var nodes []string
	for _, n := range s.Nodes {
		nodes = append(nodes, fmt.Sprintf("%s(%s ready=%t unschedulable=%t)", n.Name, n.Version, n.Ready,
			n.Unschedulable))
	}
	return fmt.Sprintf("at %d: status.version %q, Available %s (ControlPlane) %s (Cluster), API servers %v, "+
		"nodes [%s]", s.At, s.ControlPlaneVersion, s.ControlPlaneAvailable, s.ClusterAvailable, s.APIServers,
		strings.Join(nodes, " "))
}

// CheckOrder checks UPG-062 in every sample: no node runs a kubelet of a higher minor version than a Pod of the API
// server, and no node of the minor version of u.To exists while the control plane is not at u.To.
func CheckOrder(u Upgrade, samples []Sample) []string {
	var problems []string
	for _, s := range samples {
		if !s.WorkloadRead {
			continue
		}
		for _, n := range s.Nodes {
			for _, a := range s.APIServers {
				if newerMinor(n.Version, a) {
					problems = append(problems, fmt.Sprintf("the node %s runs %s, a higher minor version than the "+
						"Pod of the API server of %s: %v", n.Name, n.Version, a, s))
					break
				}
			}
			if sameMinor(n.Version, u.To) && s.ControlPlaneVersion != u.To {
				problems = append(problems, fmt.Sprintf("the node %s of %s exists while the control plane is at %q: "+
					"%v", n.Name, n.Version, s.ControlPlaneVersion, s))
			}
		}
	}
	return problems
}

// CheckReplacement checks UPG-063, with NP-031 and NP-141, in every sample: no node is unschedulable before the
// control plane is at u.To; each node that is unschedulable has a ready node of the minor version of u.To that has
// come in its place; at least u.Nodes nodes are ready and schedulable; and at most u.Nodes plus one nodes are not
// being removed, that is, schedulable.
func CheckReplacement(u Upgrade, samples []Sample) []string {
	var problems []string
	for _, s := range samples {
		if !s.WorkloadRead {
			continue
		}
		var unschedulable, newReady, readySchedulable, schedulable int
		for _, n := range s.Nodes {
			if n.Unschedulable {
				unschedulable++
				if s.ControlPlaneVersion != u.To {
					problems = append(problems, fmt.Sprintf("the node %s is unschedulable while the control plane "+
						"is at %q: %v", n.Name, s.ControlPlaneVersion, s))
				}
				continue
			}
			schedulable++
			if n.Ready {
				readySchedulable++
				if sameMinor(n.Version, u.To) {
					newReady++
				}
			}
		}
		if unschedulable > newReady {
			problems = append(problems, fmt.Sprintf("%d nodes are unschedulable, and only %d ready nodes of the "+
				"minor version of %s are there in their place: %v", unschedulable, newReady, u.To, s))
		}
		if readySchedulable < u.Nodes {
			problems = append(problems, fmt.Sprintf("only %d nodes are ready and schedulable, want at least %d: %v",
				readySchedulable, u.Nodes, s))
		}
		if schedulable > u.Nodes+1 {
			problems = append(problems, fmt.Sprintf("%d nodes are not being removed, want at most %d: %v",
				schedulable, u.Nodes+1, s))
		}
	}
	return problems
}

// AppPods returns the Pods of the Deployment of the workload.
func AppPods(u Upgrade, pods []Pod) []Pod {
	var app []Pod
	for _, p := range pods {
		if p.Namespace != u.AppNamespace {
			continue
		}
		matches := true
		for k, v := range u.AppLabels {
			matches = matches && p.Labels[k] == v
		}
		if matches {
			app = append(app, p)
		}
	}
	return app
}

// available returns the Pods that a PodDisruptionBudget counts as healthy: ready, and not being deleted.
func available(pods []Pod) []Pod {
	var healthy []Pod
	for _, p := range pods {
		if p.Ready && !p.Deleting {
			healthy = append(healthy, p)
		}
	}
	return healthy
}

// CheckBudget checks the second half of UPG-064 in every sample: the Deployment of the workload never has fewer
// available Pods than its PodDisruptionBudget allows.
func CheckBudget(u Upgrade, samples []Sample) []string {
	var problems []string
	for _, s := range samples {
		if !s.WorkloadRead {
			continue
		}
		app := AppPods(u, s.Pods)
		if n := len(available(app)); n < u.Budget {
			var pods []string
			for _, p := range app {
				pods = append(pods, fmt.Sprintf("%s(node %s ready=%t deleting=%t)", p.Name, p.Node, p.Ready,
					p.Deleting))
			}
			problems = append(problems, fmt.Sprintf("only %d Pods of the Deployment are available, want at least "+
				"%d: %s; %v", n, u.Budget, strings.Join(pods, " "), s))
		}
	}
	return problems
}

// Replaced returns the keys of the Pods of before that are missing from a later sample, or are there with another
// UID, in any of the samples, in the order of before.
func Replaced(before []Pod, samples []Sample) []string {
	var replaced []string
	for _, b := range before {
		for _, s := range samples {
			if !s.WorkloadRead {
				continue
			}
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Key() == b.Key() })
			if i < 0 || s.Pods[i].UID != b.UID {
				replaced = append(replaced, b.Key())
				break
			}
		}
	}
	return replaced
}

// CheckPodsKept checks UPG-064 apart from the budget, in every sample of the whole upgrade: no Pod of before, the
// Pods of the workload cluster when the upgrade began, other than those of kube-proxy, is restarted, and one is
// deleted, evicted, or replaced only when the node that it ran on is unschedulable or gone, that is, by the drain of
// NP-040 or with its node. Since CheckReplacement finds no node unschedulable before the control plane is at the new
// version, no such Pod may go at all while the control plane is upgraded.
func CheckPodsKept(before []Pod, samples []Sample) []string {
	return checkKept(before, func(p Pod) bool { return p.Owner != KubeProxy }, samples)
}

// CheckAddonPods checks the part of UPG-068 that is about the Pods of the add-ons other than kube-proxy, whose owners
// are owners, as CheckPodsKept does for every Pod: a Pod of an add-on of before is replaced or removed only by the
// drain of its node or with its node, and it is not restarted while it is there.
func CheckAddonPods(before []Pod, owners []string, samples []Sample) []string {
	return checkKept(before, func(p Pod) bool { return slices.Contains(owners, p.Owner) }, samples)
}

// checkKept checks the Pods of before for which watched holds, in every sample, as CheckPodsKept says. It reports
// each Pod once.
func checkKept(before []Pod, watched func(Pod) bool, samples []Sample) []string {
	var problems []string
	done := map[string]bool{}
	for _, s := range samples {
		if !s.WorkloadRead {
			continue
		}
		for _, b := range before {
			if !watched(b) || done[b.Key()] {
				continue
			}
			i := slices.IndexFunc(s.Pods, func(p Pod) bool { return p.Key() == b.Key() })
			if i >= 0 && s.Pods[i].UID == b.UID && !s.Pods[i].Deleting {
				if s.Pods[i].Restarts != b.Restarts {
					done[b.Key()] = true
					problems = append(problems, fmt.Sprintf("the Pod %s of %s has %d restarts instead of %d: %v",
						b.Key(), b.Owner, s.Pods[i].Restarts, b.Restarts, s))
				}
				continue
			}
			// Gone, replaced, or being deleted. What happens to the Pod later does not matter.
			done[b.Key()] = true
			j := slices.IndexFunc(s.Nodes, func(n Node) bool { return n.Name == b.Node })
			if j >= 0 && !s.Nodes[j].Unschedulable {
				problems = append(problems, fmt.Sprintf("the Pod %s of %s is deleted, evicted, or replaced while its "+
					"node %s is schedulable: %v", b.Key(), b.Owner, b.Node, s))
			}
		}
	}
	return problems
}

// CheckAvailable checks the part of UPG-065 that is about the condition Available: it is True on the ControlPlane
// and on the Cluster object in every sample.
func CheckAvailable(samples []Sample) []string {
	var problems []string
	for _, s := range samples {
		if s.ControlPlaneAvailable != "True" || s.ClusterAvailable != "True" {
			problems = append(problems, fmt.Sprintf("the condition Available is %q on the ControlPlane and %q on the "+
				"Cluster object: %v", s.ControlPlaneAvailable, s.ClusterAvailable, s))
		}
	}
	return problems
}

// CheckKonnectivityServers checks the part of UPG-068 that is about the konnectivity servers in every sample: each
// Pod of the API server has one next to it, so that it is replaced only together with that replica, and each has the
// image that they had before the upgrade.
func CheckKonnectivityServers(image string, samples []Sample) []string {
	var problems []string
	for _, s := range samples {
		if len(s.KonnectivityServers) != len(s.APIServers) {
			problems = append(problems, fmt.Sprintf("%d Pods of the API server have %d konnectivity servers: %v",
				len(s.APIServers), len(s.KonnectivityServers), s))
		}
		for _, i := range s.KonnectivityServers {
			if i != image {
				problems = append(problems, fmt.Sprintf("a konnectivity server runs %s, and all ran %s before the "+
					"upgrade: %v", i, image, s))
				break
			}
		}
	}
	return problems
}

// CheckComplete checks the part of UPG-060 that the workload cluster shows, in a sample taken once the upgrade is
// complete: u.Nodes nodes, all ready and schedulable, each with the kubelet of u.To, and each with a ready Pod of
// kube-proxy of u.To that is not being deleted.
func CheckComplete(u Upgrade, s Sample) []string {
	var problems []string
	if !s.WorkloadRead {
		return []string{fmt.Sprintf("the workload cluster could not be read: %v", s)}
	}
	if s.ControlPlaneVersion != u.To {
		problems = append(problems, fmt.Sprintf("the control plane is at %q, want %s: %v", s.ControlPlaneVersion,
			u.To, s))
	}
	if len(s.Nodes) != u.Nodes {
		problems = append(problems, fmt.Sprintf("the workload cluster has %d nodes, want %d: %v", len(s.Nodes),
			u.Nodes, s))
	}
	for _, n := range s.Nodes {
		if !n.Ready || n.Unschedulable || n.Version != u.To {
			problems = append(problems, fmt.Sprintf("the node %s runs %s, ready=%t, unschedulable=%t, want %s, "+
				"ready and schedulable", n.Name, n.Version, n.Ready, n.Unschedulable, u.To))
		}
		found := false
		for _, p := range s.Pods {
			if p.Owner == KubeProxy && p.Node == n.Name && p.Ready && !p.Deleting &&
				slices.ContainsFunc(p.Images, func(image string) bool { return strings.HasSuffix(image, ":"+u.To) }) {
				found = true
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("the node %s has no ready Pod of kube-proxy of %s", n.Name, u.To))
		}
	}
	return problems
}

// LongestGap returns the longest time between two samples, in seconds.
func LongestGap(samples []Sample) int64 {
	var longest int64
	for i := 1; i < len(samples); i++ {
		longest = max(longest, samples[i].At-samples[i-1].At)
	}
	return longest
}
