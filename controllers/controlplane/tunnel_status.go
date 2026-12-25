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

package controlplane

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// setTunnelReady sets the condition TunnelReady of a status once the control plane has been Available, and leaves the
// status without it before then (CP-180). Its last transition time changes only when its status does (CP-064).
func setTunnelReady(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conditionStatus metav1.ConditionStatus,
	reason, message string,
) {
	if status.Initialization == nil || !ptr.Deref(status.Initialization.ControlPlaneInitialized, false) {
		return
	}
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady,
		Status:             conditionStatus,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// tunnelReady returns the status, the reason, and the message of TunnelReady for the nodes and the Pods of kube-system
// of a workload cluster, from the rows of the table of CP-180 that need the workload cluster (CP-181).
func tunnelReady(nodes []corev1.Node, pods []corev1.Pod) (metav1.ConditionStatus, string, string) {
	if len(nodes) == 0 {
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes,
			"the workload cluster has no node"
	}
	slices.SortFunc(nodes, func(a, b corev1.Node) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(pods, func(a, b corev1.Pod) int { return strings.Compare(a.Name, b.Name) })
	agents := labels.SelectorFromSet(agentLabels)

	var notReadyNodes []string
	for _, node := range nodes {
		var own []corev1.Pod
		for _, pod := range pods {
			if pod.Spec.NodeName == node.Name && pod.DeletionTimestamp == nil &&
				agents.Matches(labels.Set(pod.Labels)) {
				own = append(own, pod)
			}
		}
		if why := whyNoneReady(own, "it has no Pod of the DaemonSet "+agentName); why != "" {
			notReadyNodes = append(notReadyNodes, node.Name+": "+why)
		}
	}
	if len(notReadyNodes) > 0 {
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAgentsNotReady,
			listed(fmt.Sprintf("%d of %d nodes have no ready Pod of the DaemonSet %s", len(notReadyNodes), len(nodes),
				agentName), notReadyNodes)
	}
	return metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAgentsReady,
		fmt.Sprintf("every node has a ready Pod of the DaemonSet %s", agentName)
}
