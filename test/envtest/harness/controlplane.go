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
	"context"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// ControlPlaneVersion is the Kubernetes version of the ControlPlane objects of the tests.
const ControlPlaneVersion = "v1.37.0"

// ControlPlanePodCIDR is spec.network.podCIDR of the ControlPlane objects of the tests. It overlaps none of the service
// networks that the tests use.
const ControlPlanePodCIDR = "10.244.0.0/16"

// NewControlPlane creates a ControlPlane object that names an Etcd object of its namespace and has the service
// network serviceCIDR, the Pod network ControlPlanePodCIDR, and the network plugin None, so that the operator writes no
// object of a network plugin into its workload cluster.
func NewControlPlane(
	ctx context.Context,
	namespace, name, etcdName, serviceCIDR string,
) *kubernetesimalv1alpha1.ControlPlane {
	return NewControlPlaneWithPlugin(ctx, namespace, name, etcdName, serviceCIDR,
		kubernetesimalv1alpha1.NetworkPluginNone)
}

// NewControlPlaneWithPlugin creates a ControlPlane object as NewControlPlane does, with the network plugin plugin.
func NewControlPlaneWithPlugin(
	ctx context.Context,
	namespace, name, etcdName, serviceCIDR string,
	plugin kubernetesimalv1alpha1.NetworkPlugin,
) *kubernetesimalv1alpha1.ControlPlane {
	cp := kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version: ControlPlaneVersion,
			EtcdRef: kubernetesimalv1alpha1.LocalEtcdReference{Name: etcdName},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: serviceCIDR,
				PodCIDR:     ControlPlanePodCIDR,
				Plugin:      plugin,
			},
		},
	}
	gomega.ExpectWithOffset(1, K8sClient.Create(ctx, &cp)).To(gomega.Succeed())
	return &cp
}

// WaitForSecret waits until a Secret of a namespace exists, and returns it.
func WaitForSecret(ctx context.Context, namespace, name string) *corev1.Secret {
	var secret corev1.Secret
	gomega.EventuallyWithOffset(1, func() error {
		return K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)
	}, Timeout, Interval).Should(gomega.Succeed())
	return &secret
}
