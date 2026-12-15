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
	"fmt"
	"time"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// GetSecret waits for a Secret and returns it.
func GetSecret(ctx context.Context, namespace, name string) *corev1.Secret {
	var secret corev1.Secret
	gomega.EventuallyWithOffset(1, func() error {
		return K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)
	}, Timeout, Interval).Should(gomega.Succeed())
	return &secret
}

// GetVirtualMachine returns the VirtualMachineInstance of an EtcdNode.
func GetVirtualMachine(
	ctx context.Context,
	node *kubernetesimalv1alpha1.EtcdNode,
) *kubevirtv1.VirtualMachineInstance {
	var vmi kubevirtv1.VirtualMachineInstance
	gomega.ExpectWithOffset(1, K8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: node.Namespace, Name: node.Status.VirtualMachineInstanceRef.Name},
		&vmi,
	)).To(gomega.Succeed())
	return &vmi
}

// GetCloudConfig returns the cloud-init user data that a virtual machine is given, parsed as the cloud-config that it
// has to be.
func GetCloudConfig(ctx context.Context, vmi *kubevirtv1.VirtualMachineInstance) map[string]any {
	var secretName string
	for _, volume := range vmi.Spec.Volumes {
		if volume.CloudInitNoCloud != nil {
			gomega.ExpectWithOffset(1, volume.CloudInitNoCloud.UserDataSecretRef).NotTo(gomega.BeNil())
			secretName = volume.CloudInitNoCloud.UserDataSecretRef.Name
		}
	}
	gomega.ExpectWithOffset(1, secretName).NotTo(gomega.BeEmpty(), "the virtual machine is given no cloud-init data")

	// KubeVirt reads the user data from the key "userdata" of the Secret.
	userData := GetSecret(ctx, vmi.Namespace, secretName).Data["userdata"]
	gomega.ExpectWithOffset(1, string(userData)).To(gomega.MatchRegexp(`^\s*#cloud-config\n`))

	var config map[string]any
	gomega.ExpectWithOffset(1, yaml.Unmarshal(userData, &config)).To(gomega.Succeed())
	return config
}

// AnswerForMember makes the fake etcd answer for one member, and for nothing else.
func AnswerForMember(memberAddress string) {
	EtcdCluster.AnswerHealth(func(address string) (bool, error) {
		return address == memberAddress, nil
	})
}

// GetClusterAddress waits for the cluster Service and returns where the operator reaches the cluster through it.
func GetClusterAddress(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) string {
	var service corev1.Service
	gomega.EventuallyWithOffset(1, func() (string, error) {
		err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
		return service.Spec.ClusterIP, err
	}, Timeout, Interval).ShouldNot(gomega.BeEmpty())
	return fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
}

// ReconciledStatus reads the status of an Etcd object after asking the operator to reconcile the object.
//
// The operator does not reconcile an Etcd object when its members change, only when the object itself changes. That
// is a known difference from ETCD-047 and ETCD-048, which say how soon the status follows the members. The
// requirements that these tests claim say what the status is, not when, so the tests ask for the reconciliation
// themselves, by changing an annotation.
func ReconciledStatus(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
) func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
	return func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
		var current kubernetesimalv1alpha1.Etcd
		if err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return nil, err
		}
		patch := client.MergeFrom(current.DeepCopy())
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations["test.kubernetesimal.kkohtaka.org/reconcile"] = time.Now().Format(time.RFC3339Nano)
		if err := K8sClient.Patch(ctx, &current, patch); err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

// HaveReady matches a status whose condition Ready has the given value, with the reason that ETCD-113 gives it, and
// the lastTransitionTime and observedGeneration of ETCD-112.
func HaveReady(status metav1.ConditionStatus) gomega.OmegaMatcher {
	reason := kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.EtcdReasonHealthCheckSucceeded
	}
	return gomega.HaveField("Conditions", gomega.ContainElement(gomega.SatisfyAll(
		gomega.HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
		gomega.HaveField("Status", status),
		gomega.HaveField("Reason", reason),
		gomega.HaveField("LastTransitionTime.Time", gomega.Not(gomega.BeZero())),
		gomega.HaveField("ObservedGeneration", gomega.BeNumerically(">", 0)),
	)))
}

// GetNodeOf returns the EtcdNode of a name.
func GetNodeOf(ctx context.Context, namespace, name string) (*kubernetesimalv1alpha1.EtcdNode, error) {
	var node kubernetesimalv1alpha1.EtcdNode
	if err := K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
		return nil, err
	}
	return &node, nil
}
