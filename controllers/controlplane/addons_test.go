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
	"net/netip"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

func TestManagementAddressInRanges(t *testing.T) {
	spec := &kubernetesimalv1alpha1.ControlPlaneSpec{Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
		ServiceCIDR: "10.96.0.0/16", PodCIDR: "10.244.0.0/16",
	}}
	for _, tc := range []struct {
		name      string
		addresses []string
		want      []string
	}{
		{name: "none", addresses: nil},
		{name: "outside", addresses: []string{"192.0.2.1", "fd00::1"}},
		{name: "in the Service range", addresses: []string{"192.0.2.1", "10.96.0.10"},
			want: []string{"10.96.0.10", "spec.network.serviceCIDR"}},
		{name: "in the Pod range, as an IPv4-mapped address", addresses: []string{"::ffff:10.244.1.2"},
			want: []string{"10.244.1.2", "spec.network.podCIDR"}},
		{name: "in both, the Service range first", addresses: []string{"10.244.1.2", "10.96.0.1"},
			want: []string{"10.96.0.1", "spec.network.serviceCIDR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var addresses []netip.Addr
			for _, a := range tc.addresses {
				addresses = append(addresses, netip.MustParseAddr(a))
			}
			got := managementAddressInRanges(addresses, spec)
			if len(tc.want) == 0 && got != "" {
				t.Errorf("managementAddressInRanges() = %q, want none", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("managementAddressInRanges() = %q, want it to name %q", got, want)
				}
			}
		})
	}
}

func TestAddonsReady(t *testing.T) {
	node := func(name string, ready bool) corev1.Node {
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		return corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}},
		}
	}
	pod := func(name, node string, labels map[string]string, ready bool, statuses ...corev1.ContainerStatus) corev1.Pod {
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
			Spec:       corev1.PodSpec{NodeName: node},
			Status: corev1.PodStatus{
				Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: status}},
				ContainerStatuses: statuses,
			},
		}
	}
	running := corev1.ContainerStatus{Name: "c", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}

	for _, tc := range []struct {
		name   string
		nodes  []corev1.Node
		pods   []corev1.Pod
		status metav1.ConditionStatus
		reason string
		want   []string
	}{
		{
			name: "no node", status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonNoNodes,
		},
		{
			name:   "a Pod of kube-proxy that has not started a container, on a node with another Pod",
			nodes:  []corev1.Node{node("b", true), node("a", true)},
			pods:   []corev1.Pod{pod("p", "a", kubeProxyLabels, false), pod("q", "b", kubeProxyLabels, true)},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
			want: []string{"1 of 2 nodes", "a: the Pod p has not started"},
		},
		{
			name:  "a Pod of coredns that runs and is not ready, and a Pod of another app that is ready",
			nodes: []corev1.Node{node("a", true)},
			pods: []corev1.Pod{
				pod("p", "a", kubeProxyLabels, true),
				pod("d", "a", coreDNSLabels, false, running),
				pod("x", "a", map[string]string{"app": "x"}, true),
			},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
			want: []string{"d: the container of the Pod d runs"},
		},
		{
			name:  "one ready Pod of coredns of two",
			nodes: []corev1.Node{node("a", false)},
			pods: []corev1.Pod{
				pod("p", "a", kubeProxyLabels, true),
				pod("d", "a", coreDNSLabels, false),
				pod("e", "a", coreDNSLabels, true, running),
			},
			status: metav1.ConditionTrue, reason: kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady,
			want: []string{"1 of 2 Pods of the Deployment coredns are ready"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, reason, message := addonsReady(tc.nodes, tc.pods, kubernetesimalv1alpha1.NetworkPluginNone)
			if status != tc.status || reason != tc.reason {
				t.Errorf("addonsReady() = %s, %s, %q, want %s, %s", status, reason, message, tc.status, tc.reason)
			}
			for _, want := range tc.want {
				if !strings.Contains(message, want) {
					t.Errorf("addonsReady() message = %q, want it to contain %q", message, want)
				}
			}
		})
	}
}

func TestListed(t *testing.T) {
	var entries []string
	for _, name := range strings.Split("abcdefghijkl", "") {
		entries = append(entries, name+": why")
	}
	got := listed("summary", entries)
	if !strings.HasSuffix(got, "j: why; and 2 more") || strings.Contains(got, "k: why") {
		t.Errorf("listed() = %q, want ten entries and the number of the others", got)
	}
}
