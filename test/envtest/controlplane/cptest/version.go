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
	"time"

	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

// EarlierVersionsAnnotation is the annotation of the Deployment of a component in which the operator records the
// versions that replicas of earlier Pod templates may run when it changes the version of the Pod template.
const EarlierVersionsAnnotation = "kubernetesimal.kkohtaka.org/earlier-versions"

// RecordEarlierVersions plays a Deployment whose earlier Pod templates named other versions: it records them in the
// Deployment as the operator does when it changes the version of the Pod template, so that replicas of an earlier Pod
// template may run one of them.
func RecordEarlierVersions(ctx context.Context, namespace, name string, versions string) {
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	harness.Change(ctx, harness.K8sClient, deployment, func() {
		annotations := deployment.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[EarlierVersionsAnnotation] = versions
		deployment.SetAnnotations(annotations)
	})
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

// NewControlPlaneAt creates the ControlPlane object "first" with a version, which names an Etcd object, as
// harness.NewControlPlane does. Its service network is that of the fake workload cluster, so that the operator can
// write every add-on object there.
func NewControlPlaneAt(ctx context.Context, namespace, etcdName, version string) *kubernetesimalv1alpha1.ControlPlane {
	cp := kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"},
		Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version: version,
			EtcdRef: kubernetesimalv1alpha1.LocalEtcdReference{Name: etcdName},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     harness.ControlPlanePodCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
		},
	}
	gomega.ExpectWithOffset(1, harness.K8sClient.Create(ctx, &cp)).To(gomega.Succeed())
	return &cp
}

// AnswerWith makes the fake API server of the control plane "first" present the certificate of CP-031, answer that
// it is ready, and answer with a version.
func AnswerWith(ctx context.Context, namespace, version string) {
	server := ServerOf(namespace)
	harness.APIServers.Present(server, ServingCertificateOf(ctx, namespace))
	harness.APIServers.AnswerReady(func(s string) bool { return s == server })
	harness.APIServers.AnswerVersion(func(s string) (string, error) {
		if s != server {
			return harness.NoVersion(s)
		}
		return version, nil
	})
}

// VersionedControlPlaneAt creates a ready Etcd object and the ControlPlane object "first" with a version and a number
// of replicas, serves its workload cluster, plays every replica of every component as there and ready and the API
// server answering with the version, and waits until status.version shows it and the condition VersionUpToDate is
// True.
func VersionedControlPlaneAt(ctx context.Context, namespace, version string, replicas int32) {
	harness.WorkloadClusters.Serve(namespace, "first")
	e := ReadyEtcd(ctx, namespace)
	NewControlPlaneAt(ctx, namespace, e.Name, version)
	SetReplicas(ctx, namespace, replicas)
	for _, c := range Components {
		gomega.EventuallyWithOffset(1, ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
			Should(gomega.HaveValue(gomega.Equal(replicas)), "first%s", c.Suffix)
		SetReadyReplicas(ctx, namespace, "first"+c.Suffix, replicas)
	}
	AnswerWith(ctx, namespace, version)
	gomega.EventuallyWithOffset(1, StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
		Should(gomega.SatisfyAll(
			gomega.HaveField("Version", gomega.HaveValue(gomega.Equal(version))),
			HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
		))
}

// ChangeVersion changes spec.version of the ControlPlane object "first".
func ChangeVersion(ctx context.Context, namespace, version string) {
	cp := &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"}}
	harness.Change(ctx, harness.K8sClient, cp, func() { cp.Spec.Version = version })
}

// Versions are the versions of a control plane that the operator writes: the tag of the image in the Pod template
// of the Deployment of each component, and the version in the workload cluster, which is "" when the two objects that
// carry it name different versions.
type Versions struct {
	APIServer, ControllerManager, Scheduler, Workload string
}

// VersionsOf returns a function that reads the versions of the control plane "first".
func VersionsOf(ctx context.Context, namespace string) func() (Versions, error) {
	return func() (Versions, error) {
		var v Versions
		for _, c := range []struct {
			suffix, container string
			into              *string
		}{
			{"-apiserver", "kube-apiserver", &v.APIServer},
			{"-controller-manager", "kube-controller-manager", &v.ControllerManager},
			{"-scheduler", "kube-scheduler", &v.Scheduler},
		} {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.suffix},
				&deployment); err != nil {
				return v, err
			}
			for _, container := range deployment.Spec.Template.Spec.Containers {
				if container.Name == c.container {
					*c.into = container.Image[strings.LastIndex(container.Image, ":")+1:]
				}
			}
		}
		workload, err := WorkloadVersions(ctx)()
		if err != nil {
			return v, err
		}
		if workload["kube-proxy"] == workload["kubeadm-config"] {
			v.Workload = workload["kube-proxy"]
		}
		return v, nil
	}
}

// SetProgressing plays the management cluster: it sets the condition Progressing of a Deployment, keeping the rest of
// its status. ProgressDeadlineExceeded says that the Deployment has not progressed within its deadline, and
// NewReplicaSetAvailable, at a time, that it completed its roll then.
func SetProgressing(ctx context.Context, namespace, name string, status corev1.ConditionStatus, reason string,
	at time.Time) {
	gomega.EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment,
		); err != nil {
			return err
		}
		var conditions []appsv1.DeploymentCondition
		for _, c := range deployment.Status.Conditions {
			if c.Type != appsv1.DeploymentProgressing {
				conditions = append(conditions, c)
			}
		}
		conditions = append(conditions, appsv1.DeploymentCondition{
			Type:               appsv1.DeploymentProgressing,
			Status:             status,
			Reason:             reason,
			Message:            "played by the test",
			LastUpdateTime:     metav1.NewTime(at),
			LastTransitionTime: metav1.NewTime(at),
		})
		deployment.Status.Conditions = conditions
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// SetStoppingAPIServer plays the EndpointSlice controller of the management cluster for the Service of the API
// server of "first": it lists a serving endpoint of a Pod of the current Pod template, and, while stopping is true, a
// terminating endpoint of a Pod of an earlier Pod template.
func SetStoppingAPIServer(ctx context.Context, namespace string, stopping bool) {
	endpoint := func(pod string, terminating bool) discoveryv1.Endpoint {
		return discoveryv1.Endpoint{
			Addresses: []string{"10.0.0.1"},
			Conditions: discoveryv1.EndpointConditions{
				Ready:       ptr.To(!terminating),
				Serving:     ptr.To(true),
				Terminating: ptr.To(terminating),
			},
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: namespace, Name: pod},
		}
	}
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      "first-apiserver-test",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "first-apiserver"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	gomega.EventuallyWithOffset(1, func() error {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(slice), slice); err != nil &&
			!apierrors.IsNotFound(err) {
			return err
		}
		slice.Endpoints = []discoveryv1.Endpoint{endpoint("first-apiserver-new-aaaaa", false)}
		if stopping {
			slice.Endpoints = append(slice.Endpoints, endpoint("first-apiserver-old-bbbbb", true))
		}
		if slice.ResourceVersion == "" {
			return harness.K8sClient.Create(ctx, slice)
		}
		return harness.K8sClient.Update(ctx, slice)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// VersionChangeEvents returns a function that reads the notes of the events of the type Warning with the reason
// VersionChangeNotProgressing that were recorded for the ControlPlane object "first", once for each time.
func VersionChangeEvents(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "ControlPlane" || event.Regarding.Name != "first" ||
				event.Type != corev1.EventTypeWarning || event.Reason != "VersionChangeNotProgressing" {
				continue
			}
			count := 1
			if event.Series != nil && int(event.Series.Count) > count {
				count = int(event.Series.Count)
			}
			for range count {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}
