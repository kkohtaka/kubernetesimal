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
	"crypto/tls"
	"fmt"

	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// KubeconfigSuffix is the suffix of the name of the Secret with the administrator's kubeconfig.
	KubeconfigSuffix = "-kubeconfig"
	// StatusServiceCIDR is the service network of the control planes of these tests.
	StatusServiceCIDR = "10.96.0.0/16"
	// AnsweredVersion is what the fake API server answers a request for /version with: spec.version, the version
	// that the replicas run, because status.version shows only a version that every replica runs (CP-061).
	AnsweredVersion = harness.ControlPlaneVersion
	// HoldFinalizer is a finalizer of the tests that keeps a ControlPlane object that is being deleted.
	HoldFinalizer = "test.kubernetesimal.kkohtaka.org/hold"
)

// ServerOf returns the URL of the endpoint of the control plane "first", as CP-051 writes it.
func ServerOf(namespace string) string {
	return fmt.Sprintf("https://first-apiserver.%s.svc:6443", namespace)
}

// ControlPlaneOf returns a function that reads a ControlPlane object.
func ControlPlaneOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlane, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlane, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp)
		return &cp, err
	}
}

// StatusOf returns a function that reads the status of a ControlPlane object.
func StatusOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
		cp, err := ControlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return &cp.Status, nil
	}
}

// HaveAvailable matches a status whose condition Available has a status and a reason.
func HaveAvailable(status metav1.ConditionStatus, reason string) gomega.OmegaMatcher {
	return gomega.WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
		return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
	}, gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("Status", status), gomega.HaveField("Reason", reason)))
}

// SetReplicas sets spec.replicas of the ControlPlane object "first".
func SetReplicas(ctx context.Context, namespace string, replicas int32) {
	gomega.EventuallyWithOffset(1, func() error {
		cp, err := ControlPlaneOf(ctx, namespace, "first")()
		if err != nil {
			return err
		}
		cp.Spec.Replicas = new(replicas)
		return harness.K8sClient.Update(ctx, cp)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// ReplicasOf returns a function that reads spec.replicas of a Deployment.
func ReplicasOf(ctx context.Context, namespace, name string) func() (*int32, error) {
	return func() (*int32, error) {
		var deployment appsv1.Deployment
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment)
		return deployment.Spec.Replicas, err
	}
}

// SetReadyReplicas plays the management cluster: it writes the status of a Deployment as it is when a number of its
// replicas are ready.
func SetReadyReplicas(ctx context.Context, namespace, name string, ready int32) {
	gomega.EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment,
		); err != nil {
			return err
		}
		replicas := max(ready, *deployment.Spec.Replicas)
		deployment.Status = appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           replicas,
			UpdatedReplicas:    replicas,
			ReadyReplicas:      ready,
			AvailableReplicas:  ready,
		}
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// ServingCertificateOf returns the certificate of CP-013 of the control plane "first" with its key, which the API
// server presents on the endpoint (CP-031).
func ServingCertificateOf(ctx context.Context, namespace string) tls.Certificate {
	secret := harness.WaitForSecret(ctx, namespace, "first-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	return certificate
}

// Answer makes the fake API server of the control plane "first" present the certificate of CP-031, answer that it is
// ready, and answer AnsweredVersion.
func Answer(ctx context.Context, namespace string) {
	server := ServerOf(namespace)
	harness.APIServers.Present(server, ServingCertificateOf(ctx, namespace))
	harness.APIServers.AnswerReady(func(s string) bool { return s == server })
	harness.APIServers.AnswerVersion(func(s string) (string, error) {
		if s != server {
			return harness.NoVersion(s)
		}
		return AnsweredVersion, nil
	})
}

// WaitForCalls waits until the operator has made more requests of a method to a server than it had made before.
func WaitForCalls(method, server string, before int) {
	gomega.EventuallyWithOffset(1, func() int { return len(harness.APIServers.CallsTo(method, server)) },
		harness.Timeout, harness.Interval).Should(gomega.BeNumerically(">", before))
}

// ReadyControlPlane creates a ready Etcd object and the ControlPlane object "first" with a number of replicas, plays
// every replica of every component ready and the API server answering, and waits until the status shows it.
func ReadyControlPlane(ctx context.Context, namespace string, replicas int32) {
	e := ReadyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, "first", e.Name, StatusServiceCIDR)
	SetReplicas(ctx, namespace, replicas)
	for _, c := range Components {
		gomega.EventuallyWithOffset(1, ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
			Should(gomega.HaveValue(gomega.Equal(replicas)), "first%s", c.Suffix)
		SetReadyReplicas(ctx, namespace, "first"+c.Suffix, replicas)
	}
	Answer(ctx, namespace)
	gomega.EventuallyWithOffset(1, StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
		Should(gomega.SatisfyAll(
			HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			gomega.HaveField("ReadyReplicas", replicas),
		))
}

// DeploymentSnapshot is what shows that the replicas of a component were stopped, restarted, or replaced: a new
// Deployment, or a change of its specification.
type DeploymentSnapshot struct {
	UID        types.UID
	Generation int64
	Spec       appsv1.DeploymentSpec
}

// DeploymentsOf returns a function that takes a snapshot of the Deployments of the components of "first".
func DeploymentsOf(ctx context.Context, namespace string) func() (map[string]DeploymentSnapshot, error) {
	return func() (map[string]DeploymentSnapshot, error) {
		snapshots := map[string]DeploymentSnapshot{}
		for _, c := range Components {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.Suffix}, &deployment,
			); err != nil {
				return nil, err
			}
			snapshots[c.Suffix] = DeploymentSnapshot{
				UID:        deployment.UID,
				Generation: deployment.Generation,
				Spec:       deployment.Spec,
			}
		}
		return snapshots, nil
	}
}

// SecretsAndEndpointOf returns a function that reads the data of every Secret of a namespace and the endpoint of
// "first".
func SecretsAndEndpointOf(ctx context.Context, namespace string) func() (map[string]any, error) {
	return func() (map[string]any, error) {
		endpoint, err := EndpointOf(ctx, namespace)()
		if err != nil {
			return nil, err
		}
		var secrets corev1.SecretList
		if err := harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		snapshot := map[string]any{"endpoint": endpoint}
		for _, secret := range secrets.Items {
			snapshot["Secret "+secret.Name] = secret.Data
		}
		return snapshot, nil
	}
}

// Release removes HoldFinalizer from a ControlPlane object.
func Release(ctx context.Context, namespace, name string) {
	gomega.EventuallyWithOffset(1, func() error {
		cp, err := ControlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return client.IgnoreNotFound(err)
		}
		if !controllerutil.RemoveFinalizer(cp, HoldFinalizer) {
			return nil
		}
		return harness.K8sClient.Update(ctx, cp)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}
