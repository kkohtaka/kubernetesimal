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
	"bytes"
	"context"
	"crypto/x509"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirement of docs/specs/controlplane/spec.md about the renewal of the administrator's
// client certificate: CP-054.
//
// The operator reads the fake harness.Clock, which the tests move forward to a day close to or past the end of the
// validity of the certificate, instead of waiting for a year.

const (
	// day is a day on the clock of the operator.
	day = 24 * time.Hour
	// renewalWait is how long a test waits for the operator to notice that the clock moved. It is shorter than the
	// ten minutes of CP-054, and longer than the time between two passes of the reconciler.
	renewalWait = harness.Timeout
	// steadyWait is how long a test watches that nothing else changes: more than the ten seconds between two passes
	// of a control plane that is ready.
	steadyWait = "12s"
)

// verifyAt verifies a client certificate against an authority at a time.
func verifyAt(certificate, authority *x509.Certificate, at time.Time) error {
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	_, err := certificate.Verify(x509.VerifyOptions{
		Roots:       roots,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		CurrentTime: at,
	})
	return err
}

var _ = Describe("The renewal of the administrator's client certificate of a control plane", func() {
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
		cptest.Release(ctx, namespace, "first")
	})

	// expectRenewal moves the clock of the operator to the time that moveTo returns for the client certificate of a
	// ready control plane, and checks that the certificate and its key are replaced as CP-054 says.
	expectRenewal := func(moveTo func(old *x509.Certificate) time.Time) {
		cptest.ReadyControlPlane(ctx, namespace, 2)
		name := "first" + cptest.KubeconfigSuffix
		secret := harness.WaitForSecret(ctx, namespace, name)
		server, authorityPEM, old := cptest.KubeconfigOf(secret)
		authority, _ := cptest.KeyPairOf(harness.GetSecret(ctx, namespace, "first-ca"))
		deployments, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		others, err := cptest.SecretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		delete(others, "Secret "+name)

		now := moveTo(old)
		By("moving the clock of the operator to " + now.String())
		harness.Clock.MoveTo(now)

		By("waiting for the operator to replace the kubeconfig")
		var renewed *corev1.Secret
		Eventually(func() ([]byte, error) {
			renewed = &corev1.Secret{}
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, renewed)
			return renewed.Data["value"], err
		}, renewalWait, harness.Interval).ShouldNot(Equal(secret.Data["value"]))
		moved := harness.Clock.Now()
		Expect(renewed.UID).To(Equal(secret.UID), "the Secret was replaced instead of its contents")

		By("checking the new certificate and its key as CP-052 describes them")
		renewedServer, renewedAuthorityPEM, certificate := cptest.KubeconfigOf(renewed)
		Expect(renewedServer).To(Equal(server))
		Expect(renewedAuthorityPEM).To(Equal(authorityPEM))
		Expect(certificate.Raw).NotTo(Equal(old.Raw))
		Expect(certificate.SerialNumber).NotTo(Equal(old.SerialNumber))
		Expect(certificate.PublicKey).NotTo(Equal(old.PublicKey), "the key was not replaced")
		Expect(certificate.Subject.CommonName).To(Equal("kubernetes-admin"))
		Expect(certificate.Subject.Organization).To(ConsistOf("system:masters"))
		Expect(verifyAt(certificate, authority, moved)).To(Succeed())
		// A certificate holds its times in whole seconds.
		Expect(certificate.NotBefore).To(BeTemporally(">=", now.Truncate(time.Second).Add(-5*time.Minute)))
		Expect(certificate.NotBefore).To(BeTemporally("<=", moved.Truncate(time.Second).Add(time.Second)))
		Expect(certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(365 * day))

		By("checking that nothing else of the control plane changes, and that the certificate is not replaced again")
		Consistently(func() (map[string]cptest.DeploymentSnapshot, error) {
			var current corev1.Secret
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &current)).
				To(Succeed())
			Expect(bytes.Equal(current.Data["value"], renewed.Data["value"])).To(BeTrue(),
				"the kubeconfig was replaced again")
			return cptest.DeploymentsOf(ctx, namespace)()
		}, steadyWait, harness.Interval).Should(Equal(deployments))
		after, err := cptest.SecretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		delete(after, "Secret "+name)
		Expect(after).To(Equal(others))

		By("checking that the certificate that was replaced is still good until it expires, because the cluster " +
			"authority that signed it did not change")
		Expect(verifyAt(old, authority, old.NotAfter.Add(-time.Second))).To(Succeed())
	}

	It("[CP-054] replaces the client certificate and its key in the kubeconfig when fewer than 180 days are left, "+
		"without changing anything else", func() {
		expectRenewal(func(old *x509.Certificate) time.Time {
			// 179 days are left.
			return old.NotBefore.Add(186 * day)
		})
	})

	It("[CP-054] replaces the client certificate and its key in the kubeconfig when it has expired, without "+
		"changing anything else", func() {
		expectRenewal(func(old *x509.Certificate) time.Time {
			return old.NotAfter.Add(day)
		})
	})
})
