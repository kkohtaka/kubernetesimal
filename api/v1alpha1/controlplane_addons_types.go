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

package v1alpha1

// The condition AddonsReady of a control plane says whether kube-proxy and cluster DNS run in its workload cluster
// (CP-180). It exists once the condition Available has been True for the first time.
const (
	// ControlPlaneConditionTypeAddonsReady is True while every node of the workload cluster has a ready Pod of
	// kube-proxy and a Pod of CoreDNS is ready.
	ControlPlaneConditionTypeAddonsReady = "AddonsReady"
)

// The reasons of the condition AddonsReady (CP-180). Deleting is ControlPlaneReasonDeleting.
const (
	// ControlPlaneReasonWorkloadUnreachable is the reason while the condition Available is False.
	ControlPlaneReasonWorkloadUnreachable = "WorkloadUnreachable"
	// ControlPlaneReasonAddressRangeOverlap is the reason while spec.network.serviceCIDR or spec.network.podCIDR
	// contains an address of the management cluster that the operator sees (CP-163).
	ControlPlaneReasonAddressRangeOverlap = "AddressRangeOverlap"
	// ControlPlaneReasonNoNodes is the reason while the workload cluster has no node.
	ControlPlaneReasonNoNodes = "NoNodes"
	// ControlPlaneReasonKubeProxyNotReady is the reason while a node has no ready Pod of the DaemonSet kube-proxy.
	ControlPlaneReasonKubeProxyNotReady = "KubeProxyNotReady"
	// ControlPlaneReasonNetworkPluginNotReady is the reason while spec.network.plugin is Cilium and a node has no ready
	// Pod of the DaemonSet cilium, or no Pod of the Deployment cilium-operator is ready.
	ControlPlaneReasonNetworkPluginNotReady = "NetworkPluginNotReady"
	// ControlPlaneReasonClusterDNSNotReady is the reason while no Pod of the Deployment coredns is ready.
	ControlPlaneReasonClusterDNSNotReady = "ClusterDNSNotReady"
	// ControlPlaneReasonAddonsReady is the reason of AddonsReady when it is True.
	ControlPlaneReasonAddonsReady = "AddonsReady"
)

// The condition TunnelReady of a control plane says whether the agents of the tunnel run on every node of its workload
// cluster (CP-180). It exists once the condition Available has been True for the first time. Its reasons are those of
// AddonsReady while the object is being deleted, while Available is False, while a range contains a management
// address, and while there is no node, and these.
const (
	// ControlPlaneConditionTypeTunnelReady is True while every node of the workload cluster has a ready Pod of the
	// DaemonSet konnectivity-agent.
	ControlPlaneConditionTypeTunnelReady = "TunnelReady"
	// ControlPlaneReasonAgentsNotReady is the reason of TunnelReady while a node has no ready Pod of the DaemonSet
	// konnectivity-agent.
	ControlPlaneReasonAgentsNotReady = "AgentsNotReady"
	// ControlPlaneReasonAgentsReady is the reason of TunnelReady when it is True.
	ControlPlaneReasonAgentsReady = "AgentsReady"
)
