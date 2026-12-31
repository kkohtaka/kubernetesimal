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

package cptest

import (
	"context"
	"fmt"
	"strings"

	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// SetRollingReplicas plays the management cluster: it writes the status of a Deployment as it is while it replaces its
// replicas, with replicas that count, of which updated are of its Pod template, and ready of them ready. A Deployment
// whose updated replicas are fewer than its replicas has replicas of an earlier Pod template.
func SetRollingReplicas(ctx context.Context, namespace, name string, replicas, updated, ready int32) {
	gomega.EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment,
		); err != nil {
			return err
		}
		deployment.Status = appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           replicas,
			UpdatedReplicas:    updated,
			ReadyReplicas:      ready,
			AvailableReplicas:  ready,
		}
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// WorkloadVersions returns a function that reads the version in the workload cluster, as the operator writes it: the
// tag of the image of the DaemonSet kube-proxy, and kubernetesVersion of the ClusterConfiguration in the ConfigMap
// kubeadm-config, keyed by the name of the object.
func WorkloadVersions(ctx context.Context) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		admin := harness.WorkloadClusters.Admin()
		var daemonSet appsv1.DaemonSet
		if err := admin.Get(ctx, types.NamespacedName{Namespace: "kube-system", Name: "kube-proxy"},
			&daemonSet); err != nil {
			return nil, err
		}
		if len(daemonSet.Spec.Template.Spec.Containers) != 1 {
			return nil, fmt.Errorf("the DaemonSet kube-proxy has %d containers",
				len(daemonSet.Spec.Template.Spec.Containers))
		}
		image := daemonSet.Spec.Template.Spec.Containers[0].Image
		var cm corev1.ConfigMap
		if err := admin.Get(ctx, types.NamespacedName{Namespace: "kube-system", Name: "kubeadm-config"},
			&cm); err != nil {
			return nil, err
		}
		var config struct {
			KubernetesVersion string `json:"kubernetesVersion"`
		}
		if err := yaml.Unmarshal([]byte(cm.Data["ClusterConfiguration"]), &config); err != nil {
			return nil, err
		}
		return map[string]string{
			"kube-proxy":     image[strings.LastIndex(image, ":")+1:],
			"kubeadm-config": config.KubernetesVersion,
		}, nil
	}
}

// HaveVersionUpToDate matches a status whose condition VersionUpToDate has a status and a reason.
func HaveVersionUpToDate(status metav1.ConditionStatus, reason string) gomega.OmegaMatcher {
	return gomega.WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
		return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
	}, gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("Status", status), gomega.HaveField("Reason", reason)))
}

// HaveNoVersionUpToDate matches a status without the condition VersionUpToDate.
func HaveNoVersionUpToDate() gomega.OmegaMatcher {
	return gomega.WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
		return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
	}, gomega.BeNil())
}

// VersionedControlPlane creates a ready Etcd object and the ControlPlane object "first" with a number of replicas,
// serves its workload cluster, plays every replica of every component of spec.version as there and ready and the API
// server answering, and waits until status.version shows spec.version.
func VersionedControlPlane(ctx context.Context, namespace string, replicas int32) {
	harness.WorkloadClusters.Serve(namespace, "first")
	ReadyControlPlane(ctx, namespace, replicas)
	gomega.EventuallyWithOffset(1, StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
		Should(gomega.HaveField("Version", gomega.HaveValue(gomega.Equal(harness.ControlPlaneVersion))))
}
