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

package harness

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ObjectsForJoining returns an empty object of each object for joining of a workload cluster (CP-150 to CP-153),
// with its namespace and name.
func ObjectsForJoining() []client.Object {
	return []client.Object{
		named(&corev1.ConfigMap{}, "kube-public", "cluster-info"),
		named(&rbacv1.Role{}, "kube-public", "kubeadm:bootstrap-signer-clusterinfo"),
		named(&rbacv1.RoleBinding{}, "kube-public", "kubeadm:bootstrap-signer-clusterinfo"),
		named(&corev1.ConfigMap{}, "kube-system", "kubeadm-config"),
		named(&rbacv1.Role{}, "kube-system", "kubeadm:nodes-kubeadm-config"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubeadm:nodes-kubeadm-config"),
		named(&corev1.ConfigMap{}, "kube-system", "kubelet-config"),
		named(&rbacv1.Role{}, "kube-system", "kubeadm:kubelet-config"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubeadm:kubelet-config"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:kubelet-bootstrap"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-autoapprove-bootstrap"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-autoapprove-certificate-rotation"),
		named(&rbacv1.ClusterRole{}, "", "kubeadm:get-nodes"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:get-nodes"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubernetesimal:apiserver-kubelet-client"),
	}
}

// AddonObjects returns an empty object of each add-on object of kube-proxy and CoreDNS in a workload cluster
// (CP-160, CP-161), with its namespace and name.
func AddonObjects() []client.Object {
	return []client.Object{
		named(&corev1.ServiceAccount{}, "kube-system", "kube-proxy"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-proxier"),
		named(&corev1.ConfigMap{}, "kube-system", "kube-proxy"),
		named(&appsv1.DaemonSet{}, "kube-system", "kube-proxy"),
		named(&corev1.ServiceAccount{}, "kube-system", "coredns"),
		named(&rbacv1.ClusterRole{}, "", "system:coredns"),
		named(&rbacv1.ClusterRoleBinding{}, "", "system:coredns"),
		named(&corev1.ConfigMap{}, "kube-system", "coredns"),
		named(&appsv1.Deployment{}, "kube-system", "coredns"),
		named(&corev1.Service{}, "kube-system", "kube-dns"),
	}
}

// TunnelObjects returns an empty object of each add-on object of the tunnel in a workload cluster, the identity of the
// konnectivity servers (CP-172) and the agents (CP-173), with its namespace and name.
func TunnelObjects() []client.Object {
	return []client.Object{
		named(&rbacv1.ClusterRoleBinding{}, "", "kubernetesimal:konnectivity-server"),
		named(&rbacv1.Role{}, "kube-system", "kubernetesimal:konnectivity-server"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubernetesimal:konnectivity-server"),
		named(&corev1.ServiceAccount{}, "kube-system", "konnectivity-agent"),
		named(&rbacv1.Role{}, "kube-system", "kubernetesimal:konnectivity-agent"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubernetesimal:konnectivity-agent"),
		named(&corev1.ConfigMap{}, "kube-system", "konnectivity-agent"),
		named(&appsv1.DaemonSet{}, "kube-system", "konnectivity-agent"),
	}
}

// CiliumObjects returns an empty object of each object of Cilium in a workload cluster (CP-203), with its namespace
// and name, in the order of the rendering.
func CiliumObjects() []client.Object {
	return []client.Object{
		named(&corev1.Namespace{}, "", "cilium-secrets"),
		named(&corev1.ServiceAccount{}, "kube-system", "cilium"),
		named(&corev1.ServiceAccount{}, "kube-system", "cilium-operator"),
		named(&corev1.ConfigMap{}, "kube-system", "cilium-config"),
		named(&rbacv1.ClusterRole{}, "", "cilium"),
		named(&rbacv1.ClusterRole{}, "", "cilium-operator"),
		named(&rbacv1.ClusterRoleBinding{}, "", "cilium"),
		named(&rbacv1.ClusterRoleBinding{}, "", "cilium-operator"),
		named(&rbacv1.Role{}, "kube-system", "cilium-config-agent"),
		named(&rbacv1.Role{}, "cilium-secrets", "cilium-tlsinterception-secrets"),
		named(&rbacv1.Role{}, "kube-system", "cilium-operator-ztunnel"),
		named(&rbacv1.RoleBinding{}, "kube-system", "cilium-config-agent"),
		named(&rbacv1.RoleBinding{}, "cilium-secrets", "cilium-tlsinterception-secrets"),
		named(&rbacv1.RoleBinding{}, "kube-system", "cilium-operator-ztunnel"),
		named(&appsv1.DaemonSet{}, "kube-system", "cilium"),
		named(&appsv1.Deployment{}, "kube-system", "cilium-operator"),
	}
}

// WorkloadObjectNameOf returns how a WorkloadCall names an object of the workload cluster.
func WorkloadObjectNameOf(obj client.Object) string {
	return objectName(obj)
}

func named(obj client.Object, namespace, name string) client.Object {
	obj.SetNamespace(namespace)
	obj.SetName(name)
	return obj
}
