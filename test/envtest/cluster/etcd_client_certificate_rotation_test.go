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

package cluster

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-190 for the client certificate, ETCD-192, and the part of ETCD-198 about an Etcd object that
// is being deleted, of docs/specs/etcd/spec.md. The certificates of members are claimed by the tests of step 2 of
// #505.

const (
	// day is 24 hours.
	day = 24 * time.Hour
	// defaultValidity is the validity of ETCD-190 without the flag.
	defaultValidity = 365 * day
	// backdate is how long before it is issued a certificate becomes valid (ETCD-190).
	backdate = 5 * time.Minute
	// rotationWithin is the time within which ETCD-192 says that a due certificate is replaced.
	rotationWithin = time.Minute
	// testFinalizer holds a Secret that a test watches while its Etcd object is deleted.
	testFinalizer = "test.kubernetesimal.kkohtaka.org/hold"
	// shortValidityWait is the longest that a test with a validity of one minute waits for a certificate: until one
	// minute after it becomes due, 40 seconds after it was issued, and some more for the time the test took to read it.
	shortValidityWait = 2 * time.Minute
)

// untilWithin returns how long a test waits for something that happens within a duration after a time, and no longer
// than shortValidityWait.
func untilWithin(at time.Time, within time.Duration) time.Duration {
	return min(time.Until(at)+within, shortValidityWait)
}

// clientSecretOf returns the name of the Secret of ETCD-011.
func clientSecretOf(e *kubernetesimalv1alpha1.Etcd) string {
	return "api-client-" + e.Name
}

// waitForTLSSecret waits for a Secret to exist with the keys of a TLS Secret and returns it.
func waitForTLSSecret(ctx context.Context, namespace, name string) *corev1.Secret {
	var secret corev1.Secret
	EventuallyWithOffset(1, func(g Gomega) {
		g.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)).
			To(Succeed())
		g.Expect(secret.Data).To(HaveKey(corev1.TLSCertKey))
		g.Expect(secret.Data).To(HaveKey(corev1.TLSPrivateKeyKey))
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return &secret
}

// expectIssuedWithin checks that a certificate is valid from five minutes before a moment between two times until the
// validity after that moment, as ETCD-190 says. A certificate holds its times in whole seconds.
func expectIssuedWithin(certificate *x509.Certificate, before, after time.Time, validity time.Duration) {
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally(">=", before.Truncate(time.Second).Add(-backdate)))
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally("<=", after.Add(-backdate)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally(">=", before.Truncate(time.Second).Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally("<=", after.Add(validity)))
	ExpectWithOffset(1, certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(backdate + validity))
}

// expectClientCertificate checks that a Secret holds a client certificate of the authority, with its private key, as
// ETCD-011 says.
func expectClientCertificate(secret *corev1.Secret, authority *x509.Certificate) *x509.Certificate {
	certificate := parseCertificate(secret.Data[corev1.TLSCertKey])
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	_, err := certificate.Verify(x509.VerifyOptions{
		Roots:     roots,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the certificate is not a client certificate of the authority")
	_, err = tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the private key does not match the certificate")
	return certificate
}

// clientCertificatesSentAfter returns the client certificates that the operator presented to etcd in the requests that
// it made to a target after a time, in DER.
func clientCertificatesSentAfter(target string, after time.Time) [][]byte {
	harness.EtcdCluster.Mu.Lock()
	defer harness.EtcdCluster.Mu.Unlock()
	var sent [][]byte
	for _, call := range harness.EtcdCluster.Calls {
		if call.Target != target || !call.At.After(after) || call.TLSConfig == nil {
			continue
		}
		for _, certificate := range call.TLSConfig.Certificates {
			if len(certificate.Certificate) > 0 {
				sent = append(sent, certificate.Certificate[0])
			}
		}
	}
	return sent
}

var _ = Describe("The client certificate of an etcd cluster", func() {
	var (
		ctx       context.Context
		namespace string
		restarted bool
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		restarted = false
	})

	AfterEach(func() {
		harness.ResetFakes()
		if restarted {
			harness.RestartManagerWithValidity(0)
		}
	})

	restartWithValidity := func(validity time.Duration) {
		restarted = true
		harness.RestartManagerWithValidity(validity)
	}

	// expectValidity creates an Etcd object and checks the times of its certificates, for the validity that the
	// operator runs with.
	expectValidity := func(validity time.Duration) {
		before := time.Now()
		e := harness.NewEtcd(ctx, namespace)
		clientSecret := waitForTLSSecret(ctx, namespace, clientSecretOf(e))
		after := time.Now()

		By("checking the client certificate of ETCD-011")
		expectIssuedWithin(parseCertificate(clientSecret.Data[corev1.TLSCertKey]), before, after, validity)

		By("checking that the authority and the certificate of peer-<name> stay valid for ten years")
		for _, name := range []string{"ca-" + e.Name, "peer-" + e.Name} {
			certificate := parseCertificate(waitForTLSSecret(ctx, namespace, name).Data[corev1.TLSCertKey])
			Expect(certificate.NotAfter).To(Equal(certificate.NotBefore.AddDate(10, 0, 0)), name)
		}
	}

	It("[ETCD-190] is valid from five minutes before it is issued until 365 days after, by default", func() {
		expectValidity(defaultValidity)
	})

	It("[ETCD-190] is valid from five minutes before it is issued until the validity that the operator is given "+
		"after", func() {
		restartWithValidity(time.Hour)
		expectValidity(time.Hour)
	})

	It("[ETCD-192] [ETCD-014] is replaced within one minute after it becomes due, in the same Secret, and the "+
		"operator presents the new certificate to etcd from then on", func() {
		const validity = time.Minute
		restartWithValidity(validity)
		e := harness.NewEtcd(ctx, namespace)
		clusterAddress := harness.GetClusterAddress(ctx, e)
		old := waitForTLSSecret(ctx, namespace, clientSecretOf(e))
		authority := parseCertificate(waitForTLSSecret(ctx, namespace, "ca-"+e.Name).Data[corev1.TLSCertKey])
		oldCertificate := expectClientCertificate(old, authority)
		Expect(oldCertificate.NotAfter.Sub(oldCertificate.NotBefore)).To(Equal(backdate+validity),
			"the certificate is not valid for the validity that the operator is given")
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			HaveField("ClientCertificateRef", Not(BeNil())),
			HaveField("ClientPrivateKeyRef", Not(BeNil())),
		))
		status, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		others := map[string]map[string][]byte{}
		for _, name := range []string{"ca-" + e.Name, "ssh-keypair-" + e.Name} {
			others[name] = harness.GetSecret(ctx, namespace, name).Data
		}
		var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
		Eventually(func() error {
			return harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)
		}, harness.Timeout, harness.Interval).Should(Succeed())

		dueAt := oldCertificate.NotAfter.Add(-validity / 3)
		By("waiting until within one minute after the certificate becomes due at " + dueAt.String())
		var replaced corev1.Secret
		Eventually(func(g Gomega) {
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &replaced)).To(Succeed())
			g.Expect(replaced.Data[corev1.TLSCertKey]).NotTo(Equal(old.Data[corev1.TLSCertKey]))
		}, untilWithin(dueAt, rotationWithin), harness.Interval).Should(Succeed())
		observed := time.Now()
		Expect(observed).To(BeTemporally("<=", dueAt.Add(rotationWithin)))

		By("checking the new certificate and its private key as ETCD-011 and ETCD-190 say")
		Expect(replaced.UID).To(Equal(old.UID), "the Secret was replaced instead of its contents")
		Expect(replaced.Type).To(Equal(corev1.SecretTypeTLS))
		certificate := expectClientCertificate(&replaced, authority)
		Expect(certificate.SerialNumber).NotTo(Equal(oldCertificate.SerialNumber))
		Expect(certificate.Subject.CommonName).To(Equal(oldCertificate.Subject.CommonName))
		Expect(certificate.PublicKey).NotTo(Equal(oldCertificate.PublicKey), "the private key was not replaced")
		Expect(replaced.Data[corev1.TLSPrivateKeyKey]).NotTo(Equal(old.Data[corev1.TLSPrivateKeyKey]))
		Expect(certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(backdate + validity))
		Expect(certificate.NotAfter).To(BeTemporally(">", oldCertificate.NotAfter))

		By("checking that the references of ETCD-013 and the other Secrets stay as they are")
		current, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(current.ClientCertificateRef).To(Equal(status.ClientCertificateRef))
		Expect(current.ClientPrivateKeyRef).To(Equal(status.ClientPrivateKeyRef))
		for name, data := range others {
			Expect(harness.GetSecret(ctx, namespace, name).Data).To(Equal(data), name)
		}
		var currentDeployment kubernetesimalv1alpha1.EtcdNodeDeployment
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &currentDeployment)).To(Succeed())
		Expect(currentDeployment.Spec.Template).To(Equal(deployment.Spec.Template),
			"the members were changed for the new certificate")

		By("checking that the operator presents the new certificate to etcd, and not the old one")
		Eventually(func() [][]byte {
			return clientCertificatesSentAfter(clusterAddress, observed)
		}, harness.Timeout, harness.Interval).Should(ContainElement(certificate.Raw))
		// The operator reads the Secret through its cache, which may follow the API server by a moment.
		for _, sent := range clientCertificatesSentAfter(clusterAddress, observed.Add(5*time.Second)) {
			Expect(bytes.Equal(sent, oldCertificate.Raw)).To(BeFalse(),
				"the operator presented the replaced certificate to etcd")
		}
	})

	It("[ETCD-192] is replaced at once when it is valid for longer than the validity that the operator is given",
		func() {
			e := harness.NewEtcd(ctx, namespace)
			old := waitForTLSSecret(ctx, namespace, clientSecretOf(e))
			oldCertificate := parseCertificate(old.Data[corev1.TLSCertKey])
			Expect(oldCertificate.NotAfter.Sub(oldCertificate.NotBefore)).To(BeNumerically(">", time.Hour))

			By("restarting the operator with a validity of one hour")
			restartedAt := time.Now()
			restartWithValidity(time.Hour)
			var replaced corev1.Secret
			Eventually(func(g Gomega) {
				g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &replaced)).To(Succeed())
				g.Expect(replaced.Data[corev1.TLSCertKey]).NotTo(Equal(old.Data[corev1.TLSCertKey]))
			}, rotationWithin, harness.Interval).Should(Succeed())
			expectIssuedWithin(parseCertificate(replaced.Data[corev1.TLSCertKey]), restartedAt, time.Now(), time.Hour)
			Expect(replaced.UID).To(Equal(old.UID), "the Secret was replaced instead of its contents")
		})

	It("[ETCD-198] is not replaced while the Etcd object is being deleted", func() {
		const validity = time.Minute
		restartWithValidity(validity)
		e := harness.NewEtcd(ctx, namespace)
		old := waitForTLSSecret(ctx, namespace, clientSecretOf(e))
		oldCertificate := parseCertificate(old.Data[corev1.TLSCertKey])
		Expect(oldCertificate.NotAfter.Sub(oldCertificate.NotBefore)).To(Equal(backdate+validity),
			"the certificate is not valid for the validity that the operator is given, so it would not become due")

		By("holding the Secret with a finalizer of the test, and deleting the Etcd object")
		var held corev1.Secret
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &held)).To(Succeed())
		Expect(held.Data[corev1.TLSCertKey]).To(Equal(old.Data[corev1.TLSCertKey]),
			"the certificate was replaced before the test held it")
		patch := client.MergeFrom(held.DeepCopy())
		controllerutil.AddFinalizer(&held, testFinalizer)
		Expect(harness.K8sClient.Patch(ctx, &held, patch)).To(Succeed())
		DeferCleanup(func() {
			var current corev1.Secret
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &current); err != nil {
				return
			}
			patch := client.MergeFrom(current.DeepCopy())
			controllerutil.RemoveFinalizer(&current, testFinalizer)
			Expect(harness.K8sClient.Patch(ctx, &current, patch)).To(Succeed())
		})
		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Eventually(func(g Gomega) {
			var current kubernetesimalv1alpha1.Etcd
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			g.Expect(current.DeletionTimestamp).NotTo(BeNil())
		}, harness.Timeout, harness.Interval).Should(Succeed())
		// The operator deletes the Secrets of an Etcd object that is being deleted, so the Secret that the test holds
		// is being deleted too. Both are, while the test watches.
		Eventually(func(g Gomega) {
			var current corev1.Secret
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &current)).To(Succeed())
			g.Expect(current.DeletionTimestamp).NotTo(BeNil())
		}, harness.Timeout, harness.Interval).Should(Succeed())

		dueAt := oldCertificate.NotAfter.Add(-validity / 3)
		By("watching the Secret until one minute after the certificate became due at " + dueAt.String())
		Consistently(func(g Gomega) {
			var current corev1.Secret
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(old), &current)).To(Succeed())
			g.Expect(current.Data[corev1.TLSCertKey]).To(Equal(old.Data[corev1.TLSCertKey]))
			g.Expect(current.Data[corev1.TLSPrivateKeyKey]).To(Equal(old.Data[corev1.TLSPrivateKeyKey]))
		}, untilWithin(dueAt, rotationWithin+5*time.Second), harness.Interval).Should(Succeed())
	})
})
