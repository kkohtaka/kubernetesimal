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
	"crypto/x509"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim CP-024 of docs/specs/controlplane/spec.md: the replacement of the etcd client certificate of the
// API server, with the validity of ETCD-190 of docs/specs/etcd/spec.md that CP-015 gives it.

const (
	// etcdCertificateBackdate is how long before it is issued the certificate of CP-015 becomes valid (ETCD-190).
	etcdCertificateBackdate = 5 * time.Minute
	// etcdCertificateValidity is the validity of ETCD-190 without the flag --etcd-certificate-validity.
	etcdCertificateValidity = 365 * day
	// etcdClientRotationWithin is the time within which CP-024 says that a due certificate is replaced.
	etcdClientRotationWithin = time.Minute
)

// expectValidFor checks that a certificate is valid from five minutes before a moment between two times until a
// validity after that moment, as ETCD-190 says for the certificate of CP-015.
func expectValidFor(certificate *x509.Certificate, from, to time.Time, validity time.Duration) {
	// A certificate holds its times in whole seconds.
	from = from.Truncate(time.Second)
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally(">=", from.Add(-etcdCertificateBackdate)))
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally("<=", to.Add(-etcdCertificateBackdate)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally(">=", from.Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally("<=", to.Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(etcdCertificateBackdate + validity))
}

var _ = Describe("The etcd client certificate of the API server of a control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
		harness.RestartManagerWithValidity(0)
	})

	It("[CP-024] is replaced within one minute after it becomes due, also while the Etcd object is not ready, "+
		"without a change to the replicas of the API server", func() {
		const validity = time.Minute
		harness.RestartManagerWithValidity(validity)

		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		cptest.WaitForEtcdReady(ctx, e)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		cptest.SetReplicas(ctx, namespace, 1)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(1))), "first%s", c.Suffix)
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 1)
		}
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).Should(
			cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))

		name := "first" + cptest.EtcdClientSuffix
		authority := etcdAuthorityOf(ctx, e)
		deployments, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		others := map[string]map[string][]byte{}
		for _, suffix := range suffixes {
			others["first"+suffix] = harness.WaitForSecret(ctx, namespace, "first"+suffix).Data
		}

		// expectReplaced waits for the certificate in the Secret to be replaced within one minute after the one
		// that it holds now becomes due, and checks the new one.
		expectReplaced := func(old *corev1.Secret) *corev1.Secret {
			oldCertificate, oldKey := cptest.KeyPairOf(old)
			ExpectWithOffset(1, oldCertificate.NotAfter.Sub(oldCertificate.NotBefore)).
				To(Equal(etcdCertificateBackdate+validity),
					"the certificate is not valid for the validity that the operator is given")
			dueAt := oldCertificate.NotAfter.Add(-validity / 3)
			By("waiting until within one minute after the certificate becomes due at " + dueAt.String())
			var replaced corev1.Secret
			EventuallyWithOffset(1, func(g Gomega) {
				g.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name},
					&replaced)).To(Succeed())
				g.Expect(replaced.Data[corev1.TLSCertKey]).NotTo(Equal(old.Data[corev1.TLSCertKey]))
			}, min(time.Until(dueAt)+etcdClientRotationWithin, 2*time.Minute), harness.Interval).Should(Succeed())
			observed := time.Now()

			By("checking the new certificate and its private key as CP-015 says")
			ExpectWithOffset(1, replaced.UID).To(Equal(old.UID), "the Secret was replaced instead of its contents")
			ExpectWithOffset(1, replaced.Type).To(Equal(corev1.SecretTypeTLS))
			certificate, key := cptest.KeyPairOf(&replaced)
			ExpectWithOffset(1, certificate.Subject.CommonName).To(Equal("kube-apiserver-etcd-client"))
			ExpectWithOffset(1, cptest.Verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
			ExpectWithOffset(1, certificate.SerialNumber).NotTo(Equal(oldCertificate.SerialNumber))
			ExpectWithOffset(1, key.Public()).NotTo(Equal(oldKey.Public()), "the private key was not replaced")
			expectValidFor(certificate, dueAt, observed, validity)
			return &replaced
		}

		By("replacing the certificate while the Etcd object is ready")
		replaced := expectReplaced(harness.WaitForSecret(ctx, namespace, name))

		By("making the etcd cluster unhealthy, so that the Etcd object is not ready")
		m.Set(func(m *harness.MemberModel) { m.ClusterDown = true })
		// The prober probes a ready cluster every three minutes, and every cluster once when the operator starts.
		harness.RestartManagerWithValidity(validity)
		Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(harness.HaveReady(metav1.ConditionFalse))
		replaced = expectReplaced(replaced)
		Expect(harness.EtcdStatus(ctx, e)()).To(harness.HaveReady(metav1.ConditionFalse),
			"the Etcd object became ready again")

		By("checking that the Deployments of the components and the other Secrets did not change")
		Expect(cptest.DeploymentsOf(ctx, namespace)()).To(Equal(deployments))
		for secret, data := range others {
			Expect(harness.GetSecret(ctx, namespace, secret).Data).To(Equal(data), secret)
		}
		Expect(harness.GetSecret(ctx, namespace, name).UID).To(Equal(replaced.UID))
	})
})
