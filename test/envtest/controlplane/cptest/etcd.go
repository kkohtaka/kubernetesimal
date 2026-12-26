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

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// EtcdClientSuffix is the suffix of the name of the Secret of CP-015.
const EtcdClientSuffix = "-apiserver-etcd-client"

// ReadyEtcd creates an Etcd object of one member, and waits until it is ready and its status names its cluster
// Service and its authority.
func ReadyEtcd(ctx context.Context, namespace string) *kubernetesimalv1alpha1.Etcd {
	e, m := harness.NewEtcdWithModel(ctx, namespace)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
	WaitForEtcdReady(ctx, e)
	return e
}

// WaitForEtcdReady waits until an Etcd object is ready and its status names its cluster Service and its authority.
func WaitForEtcdReady(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	gomega.EventuallyWithOffset(1, harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).
		Should(gomega.SatisfyAll(
			harness.HaveReady(metav1.ConditionTrue),
			gomega.HaveField("ServiceRef", gomega.Not(gomega.BeNil())),
			gomega.HaveField("CACertificateRef", gomega.Not(gomega.BeNil())),
			gomega.HaveField("CAPrivateKeyRef", gomega.Not(gomega.BeNil())),
		))
}

// SecretExists returns whether a Secret of a namespace exists.
func SecretExists(ctx context.Context, namespace, name string) (bool, error) {
	var secret corev1.Secret
	err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// AvailableOf returns a function that reads the condition Available of a ControlPlane object, or nil while it has
// none.
func AvailableOf(ctx context.Context, namespace, name string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp); err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable),
			nil
	}
}

// HaveFalse matches a condition whose status is False, with a reason.
func HaveFalse(reason string) gomega.OmegaMatcher {
	return gomega.And(
		gomega.Not(gomega.BeNil()),
		gomega.HaveField("Status", metav1.ConditionFalse),
		gomega.HaveField("Reason", reason),
	)
}
