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
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// maxNamedInMessage is how many nodes or Pods the message of AddonsReady names at most (CP-181).
const maxNamedInMessage = 10

// setAddonsReady sets the condition AddonsReady of a status once the control plane has been Available, and leaves the
// status without it before then (CP-180). Its last transition time changes only when its status does (CP-064).
func setAddonsReady(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conditionStatus metav1.ConditionStatus,
	reason, message string,
) {
	if status.Initialization == nil || !ptr.Deref(status.Initialization.ControlPlaneInitialized, false) {
		return
	}
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady,
		Status:             conditionStatus,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// observeAddons reads the nodes and the Pods of kube-system of the workload cluster from its API server, and sets the
// conditions AddonsReady and TunnelReady from them (CP-180, CP-181). A read that fails leaves the conditions as they
// were, and is retried on the next pass.
func (r *Reconciler) observeAddons(
	ctx context.Context,
	obj client.Object,
	plugin kubernetesimalv1alpha1.NetworkPlugin,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) error {
	workload, err := r.workloadClient(ctx, obj)
	if err != nil {
		return err
	}
	var nodes corev1.NodeList
	if err := workload.List(ctx, &nodes); err != nil {
		return fmt.Errorf("unable to list the nodes of the workload cluster: %w", err)
	}
	var pods corev1.PodList
	if err := workload.List(ctx, &pods, client.InNamespace(addonNamespace)); err != nil {
		return fmt.Errorf("unable to list the Pods of %s of the workload cluster: %w", addonNamespace, err)
	}
	conditionStatus, reason, message := addonsReady(nodes.Items, pods.Items, plugin)
	setAddonsReady(status, obj.GetGeneration(), conditionStatus, reason, message)
	conditionStatus, reason, message = tunnelReady(nodes.Items, pods.Items)
	setTunnelReady(status, obj.GetGeneration(), conditionStatus, reason, message)
	return nil
}

// addonsReady returns the status, the reason, and the message of AddonsReady for the nodes and the Pods of kube-system
// of a workload cluster with a network plugin, from the rows of the table of CP-180 that need the workload cluster.
func addonsReady(
	nodes []corev1.Node, pods []corev1.Pod, plugin kubernetesimalv1alpha1.NetworkPlugin,
) (metav1.ConditionStatus, string, string) {
	if len(nodes) == 0 {
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes,
			"the workload cluster has no node"
	}
	slices.SortFunc(nodes, func(a, b corev1.Node) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(pods, func(a, b corev1.Pod) int { return strings.Compare(a.Name, b.Name) })
	kubeProxy := labels.SelectorFromSet(kubeProxyLabels)
	coreDNS := labels.SelectorFromSet(coreDNSLabels)

	anyNodeReady := slices.ContainsFunc(nodes, func(node corev1.Node) bool { return nodeReady(&node) })
	if message := nodesWithoutReadyPod(nodes, pods, kubeProxy, kubeProxyName); message != "" {
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady, message
	}

	readyMessage := fmt.Sprintf("every node has a ready Pod of the DaemonSet %s", kubeProxyName)
	if plugin == kubernetesimalv1alpha1.NetworkPluginCilium {
		var problems []string
		if message := nodesWithoutReadyPod(nodes, pods, labels.SelectorFromSet(ciliumAgentLabels),
			ciliumAgentName); message != "" {
			problems = append(problems, message)
		}
		if message := noReadyPod(pods, labels.SelectorFromSet(ciliumOperatorLabels),
			ciliumOperatorName); message != "" {
			problems = append(problems, message)
		}
		if len(problems) > 0 {
			return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
				strings.Join(problems, ". ")
		}
		readyMessage = fmt.Sprintf("every node has a ready Pod of the DaemonSet %s and of the DaemonSet %s, a Pod "+
			"of the Deployment %s is ready", kubeProxyName, ciliumAgentName, ciliumOperatorName)
	}

	var dnsPods []corev1.Pod
	for _, pod := range pods {
		if coreDNS.Matches(labels.Set(pod.Labels)) {
			dnsPods = append(dnsPods, pod)
		}
	}
	ready := 0
	for _, pod := range dnsPods {
		if podReady(&pod) {
			ready++
		}
	}
	if ready == 0 {
		message := noReadyPod(dnsPods, labels.Everything(), coreDNSName)
		if !anyNodeReady && plugin != kubernetesimalv1alpha1.NetworkPluginCilium {
			message += ". No node is ready, so a network plugin may be missing"
		}
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady, message
	}
	return metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady,
		fmt.Sprintf("%s, and %d of %d Pods of the Deployment %s are ready", readyMessage, ready, len(dnsPods),
			coreDNSName)
}

// nodesWithoutReadyPod returns "" when every node has a ready Pod of the DaemonSet whose Pods the selector matches,
// and otherwise a message that names the nodes that have none and says why (CP-181).
func nodesWithoutReadyPod(nodes []corev1.Node, pods []corev1.Pod, selector labels.Selector, daemonSet string) string {
	var notReadyNodes []string
	for _, node := range nodes {
		var own []corev1.Pod
		for _, pod := range pods {
			if pod.Spec.NodeName == node.Name && selector.Matches(labels.Set(pod.Labels)) {
				own = append(own, pod)
			}
		}
		if why := whyNoneReady(own, "it has no Pod of the DaemonSet "+daemonSet); why != "" {
			notReadyNodes = append(notReadyNodes, node.Name+": "+why)
		}
	}
	if len(notReadyNodes) == 0 {
		return ""
	}
	return listed(fmt.Sprintf("%d of %d nodes have no ready Pod of the DaemonSet %s", len(notReadyNodes), len(nodes),
		daemonSet), notReadyNodes)
}

// noReadyPod returns "" when a Pod of the Deployment whose Pods the selector matches is ready, and otherwise a
// message that says that none is, and why (CP-181).
func noReadyPod(pods []corev1.Pod, selector labels.Selector, deployment string) string {
	var own []corev1.Pod
	for _, pod := range pods {
		if selector.Matches(labels.Set(pod.Labels)) {
			if podReady(&pod) {
				return ""
			}
			own = append(own, pod)
		}
	}
	if len(own) == 0 {
		return fmt.Sprintf("no Pod of the Deployment %s exists", deployment)
	}
	var why []string
	for _, pod := range own {
		why = append(why, pod.Name+": "+whyNotReady(&pod))
	}
	return listed(fmt.Sprintf("no Pod of the Deployment %s is ready", deployment), why)
}

// listed returns a summary followed by at most maxNamedInMessage entries.
func listed(summary string, entries []string) string {
	shown := entries
	if len(shown) > maxNamedInMessage {
		shown = shown[:maxNamedInMessage]
	}
	message := summary + ": " + strings.Join(shown, "; ")
	if more := len(entries) - len(shown); more > 0 {
		message += fmt.Sprintf("; and %d more", more)
	}
	return message
}

// whyNoneReady returns "" when one of the Pods is ready, none when there is no Pod, and otherwise why the first Pod
// is not ready.
func whyNoneReady(pods []corev1.Pod, none string) string {
	if len(pods) == 0 {
		return none
	}
	for _, pod := range pods {
		if podReady(&pod) {
			return ""
		}
	}
	return whyNotReady(&pods[0])
}

// whyNotReady says why a Pod that is not ready is not: the reason of the waiting or terminated state of a container,
// or that its containers run and it is not ready.
func whyNotReady(pod *corev1.Pod) string {
	for _, container := range pod.Status.ContainerStatuses {
		switch {
		case container.State.Waiting != nil:
			return fmt.Sprintf("the container %s waits with the reason %s", container.Name,
				container.State.Waiting.Reason)
		case container.State.Terminated != nil:
			return fmt.Sprintf("the container %s has terminated with the reason %s", container.Name,
				container.State.Terminated.Reason)
		}
	}
	if len(pod.Status.ContainerStatuses) == 0 {
		return fmt.Sprintf("the Pod %s has not started a container", pod.Name)
	}
	return fmt.Sprintf("the container of the Pod %s runs, and the Pod is not ready", pod.Name)
}

func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func nodeReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}
