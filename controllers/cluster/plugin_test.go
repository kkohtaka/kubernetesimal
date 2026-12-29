/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package cluster

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim CLUSTER-112 and CLUSTER-113 of docs/specs/cluster/spec.md: the network plugin that the
// ControlPlane object gets, and the hint in the message of Ready while a Cluster object has the network plugin None.

// noPluginHint is what CLUSTER-113 adds to the message of Ready: that spec.network.plugin is None, and that the nodes
// become ready only once a network plugin is installed in the workload cluster.
const noPluginHint = " The spec.network.plugin of the Cluster object is None, so the nodes become ready only once " +
	"a network plugin is installed in the workload cluster."

func TestControlPlaneHasTheNetworkPlugin(t *testing.T) {
	for _, plugin := range []kubernetesimalv1alpha1.NetworkPlugin{
		kubernetesimalv1alpha1.NetworkPluginCilium,
		kubernetesimalv1alpha1.NetworkPluginNone,
	} {
		t.Run(string(plugin), func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Network.Plugin = plugin
			if got := ControlPlane(cluster).Spec.Network.Plugin; got != plugin {
				t.Errorf("[CLUSTER-112] [CLUSTER-021] the ControlPlane object has the network plugin %q, want %q",
					got, plugin)
			}
		})
	}
}

func TestADifferentNetworkPluginIsWrittenBack(t *testing.T) {
	cluster := testCluster()
	cluster.Spec.Network.Plugin = kubernetesimalv1alpha1.NetworkPluginCilium
	desired := ControlPlane(cluster)
	existing := desired.DeepCopy()
	existing.Spec.Network.Plugin = kubernetesimalv1alpha1.NetworkPluginNone
	got, err := methodFor(existing, desired)
	if err != nil {
		t.Fatal(err)
	}
	if got != writeApply {
		t.Errorf("[CLUSTER-112] [CLUSTER-040] methodFor of a ControlPlane object with another network plugin = %v, "+
			"want %v", got, writeApply)
	}
}

func TestReadyHintsAtTheMissingNetworkPlugin(t *testing.T) {
	addons := kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady
	tunnel := kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady
	poolReady := kubernetesimalv1alpha1.NodePoolConditionTypeReady
	withPlugin := func(plugin kubernetesimalv1alpha1.NetworkPlugin, build func() children) func() children {
		return func() children {
			c := build()
			c.plugin = plugin
			return c
		}
	}
	addonsNotReady := func() children {
		return withControlPlaneCondition(readyChildren(),
			condition(addons, metav1.ConditionFalse, "ClusterDNSNotReady", statusTestGeneration))
	}
	addonsNotCurrent := func() children {
		return withControlPlaneCondition(readyChildren(),
			condition(addons, metav1.ConditionTrue, "AddonsReady", 3))
	}
	poolWith := func(e *expected) func() children {
		return func() children {
			c := readyChildren()
			c.pools[1] = e
			return c
		}
	}
	notReadyPool := func(reason string) func() children {
		return poolWith(owned(poolObject("web-b"),
			condition(poolReady, metav1.ConditionFalse, reason, statusTestGeneration)))
	}
	none, cilium := kubernetesimalv1alpha1.NetworkPluginNone, kubernetesimalv1alpha1.NetworkPluginCilium

	for _, tc := range []conditionCase{
		{"[CLUSTER-113] AddonsNotReady with None says that a network plugin has to be installed",
			withPlugin(none, addonsNotReady), metav1.ConditionFalse, "AddonsNotReady",
			"The condition AddonsReady of the ControlPlane object web is False with the reason ClusterDNSNotReady." +
				noPluginHint},
		{"[CLUSTER-113] AddonsNotReady with None says it also while AddonsReady is not current",
			withPlugin(none, addonsNotCurrent), metav1.ConditionFalse, "AddonsNotReady",
			"The ControlPlane object web has not reported on its latest spec yet." + noPluginHint},
		{"[CLUSTER-113] NodePoolNotReady with None says it for a pool whose reason is NodeNotReady",
			withPlugin(none, notReadyPool(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady)),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason NodeNotReady." + noPluginHint},
		{"[CLUSTER-113] NodePoolNotReady with None does not say it for a pool whose reason is ScalingUp",
			withPlugin(none, notReadyPool(kubernetesimalv1alpha1.NodePoolReasonScalingUp)),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason ScalingUp."},
		{"[CLUSTER-113] NodePoolNotReady with None does not say it for a pool whose reason is JoinFailed",
			withPlugin(none, notReadyPool(kubernetesimalv1alpha1.NodePoolReasonJoinFailed)),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason JoinFailed."},
		{"[CLUSTER-113] NodePoolNotReady with None does not say it for a pool that does not exist",
			withPlugin(none, poolWith(missing(poolObject("web-b")))), metav1.ConditionFalse, "NodePoolNotReady",
			"The NodePool object web-b does not exist yet."},
		{"[CLUSTER-113] NodePoolNotReady with None says it for a pool whose reason is NodeNotReady, also from an " +
			"older generation",
			withPlugin(none, poolWith(owned(poolObject("web-b"), condition(poolReady, metav1.ConditionFalse,
				kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, 3)))),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason NodeNotReady." + noPluginHint},
		{"[CLUSTER-113] TunnelNotReady with None does not say it",
			withPlugin(none, func() children {
				return withControlPlaneCondition(readyChildren(),
					condition(tunnel, metav1.ConditionFalse, "AgentsNotReady", statusTestGeneration))
			}), metav1.ConditionFalse, "TunnelNotReady",
			"The condition TunnelReady of the ControlPlane object web is False with the reason AgentsNotReady."},
		{"[CLUSTER-113] AddonsNotReady with Cilium does not say it",
			withPlugin(cilium, addonsNotReady), metav1.ConditionFalse, "AddonsNotReady",
			"The condition AddonsReady of the ControlPlane object web is False with the reason ClusterDNSNotReady."},
		{"[CLUSTER-113] NodePoolNotReady with Cilium does not say it",
			withPlugin(cilium, notReadyPool(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady)),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason NodeNotReady."},
		{"[CLUSTER-113] [CLUSTER-072] ClusterReady with None once the nodes and the add-ons are ready",
			withPlugin(none, readyChildren), metav1.ConditionTrue, "ClusterReady",
			"The cluster is as the Cluster object describes it."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, readyCondition(tc.children()), "Ready", tc)
		})
	}
}
