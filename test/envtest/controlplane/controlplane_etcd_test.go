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
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the etcd cluster of a control plane:
// CP-015, CP-020, and CP-023.
//
// The Etcd objects of these tests are reconciled by the etcd controllers of the operator, and their members are
// played by the model of the harness, so that an Etcd object becomes ready as it does for a user.

// etcdAuthorityOf returns the certificate of the authority of an Etcd object, as its status names it.
func etcdAuthorityOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *x509.Certificate {
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	ref := current.Status.CACertificateRef
	ExpectWithOffset(1, ref).NotTo(BeNil())
	var secret corev1.Secret
	ExpectWithOffset(1, harness.K8sClient.Get(
		ctx, types.NamespacedName{Namespace: e.Namespace, Name: ref.Name}, &secret,
	)).To(Succeed())
	certificate, err := x509.ParseCertificate(harness.DerOf(secret.Data[ref.Key]))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// etcdAuthorityKeyPairOf returns the certificate and the private key of the authority of an Etcd object, as its
// status names them, in PEM.
func etcdAuthorityKeyPairOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) ([]byte, []byte) {
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	read := func(ref *corev1.SecretKeySelector) []byte {
		ExpectWithOffset(2, ref).NotTo(BeNil())
		var secret corev1.Secret
		ExpectWithOffset(2, harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: e.Namespace, Name: ref.Name}, &secret,
		)).To(Succeed())
		return secret.Data[ref.Key]
	}
	return read(current.Status.CACertificateRef), read(current.Status.CAPrivateKeyRef)
}

// etcdSnapshot is what a user sees of an Etcd object and of the Secrets that belong to it, apart from the status,
// which the etcd controllers write.
type etcdSnapshot struct {
	Spec            kubernetesimalv1alpha1.EtcdSpec
	Generation      int64
	Labels          map[string]string
	Annotations     map[string]string
	Finalizers      []string
	OwnerReferences []metav1.OwnerReference
	// Secrets are the resource versions of the Secrets that the Etcd object owns, by name.
	Secrets map[string]string
}

// snapshotEtcd reads what a user sees of an Etcd object and of the Secrets that it owns.
func snapshotEtcd(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) (*etcdSnapshot, error) {
	var current kubernetesimalv1alpha1.Etcd
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
		return nil, err
	}
	snapshot := &etcdSnapshot{
		Spec:            current.Spec,
		Generation:      current.Generation,
		Labels:          current.Labels,
		Annotations:     current.Annotations,
		Finalizers:      current.Finalizers,
		OwnerReferences: current.OwnerReferences,
		Secrets:         map[string]string{},
	}
	var secrets corev1.SecretList
	if err := harness.K8sClient.List(ctx, &secrets, client.InNamespace(e.Namespace)); err != nil {
		return nil, err
	}
	for _, secret := range secrets.Items {
		if metav1.IsControlledBy(&secret, &current) {
			snapshot.Secrets[secret.Name] = secret.ResourceVersion
		}
	}
	return snapshot, nil
}

// handshakeWithClientAuthentication makes a TLS handshake between a client that presents a certificate and trusts an
// authority, and a server that presents a certificate signed by that authority and accepts only clients whose
// certificate is signed by it. It returns the error of the server.
func handshakeWithClientAuthentication(
	authority *x509.Certificate,
	server, clientCertificate tls.Certificate,
) error {
	pool := x509.NewCertPool()
	pool.AddCert(authority)
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{server},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	served := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			served <- err
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		served <- conn.(*tls.Conn).Handshake()
	}()

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", listener.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{clientCertificate},
		RootCAs:      pool,
		ServerName:   "etcd",
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		return fmt.Errorf("the client failed: %w", err)
	}
	// With TLS 1.3 the client learns that the server refused its certificate only when it reads.
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	_, readErr := conn.Read(make([]byte, 1))
	_ = conn.Close()
	if err := <-served; err != nil {
		return err
	}
	var netErr net.Error
	if readErr != nil && !errors.Is(readErr, io.EOF) && (!errors.As(readErr, &netErr) || !netErr.Timeout()) {
		return fmt.Errorf("the client failed: %w", readErr)
	}
	return nil
}

var _ = Describe("The etcd cluster of a control plane", func() {
	const serviceCIDR = "10.96.0.0/16"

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
	})

	It("[CP-015] issues the etcd client certificate of the API server in the Secret <name>-apiserver-etcd-client, "+
		"from the authority of the Etcd object, without changing the Etcd object", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		before, err := snapshotEtcd(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.Secrets).NotTo(BeEmpty())

		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", e.Name, serviceCIDR)
		etcdClient := harness.WaitForSecret(ctx, namespace, "first"+cptest.EtcdClientSuffix)
		to := time.Now()

		By("reading the certificate and its key")
		certificate, key := cptest.KeyPairOf(etcdClient)
		Expect(certificate.Subject.CommonName).To(Equal("kube-apiserver-etcd-client"))
		// Valid for the time that ETCD-190 gives the client certificate of an Etcd object.
		expectValidFor(certificate, from, to, etcdCertificateValidity)

		By("verifying the certificate against the authority of the Etcd object")
		authority := etcdAuthorityOf(ctx, e)
		Expect(cptest.Verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())

		By("comparing the key with those of the Etcd object, its client certificate included")
		expectKeyNotElsewhere(ctx, namespace, "first"+cptest.EtcdClientSuffix+"/"+corev1.TLSPrivateKeyKey, key)

		By("making a TLS handshake with a server that accepts only clients of the etcd authority")
		authorityPEM, authorityKeyPEM := etcdAuthorityKeyPairOf(ctx, e)
		authorityPair, err := tls.X509KeyPair(authorityPEM, authorityKeyPEM)
		Expect(err).NotTo(HaveOccurred())
		authorityCertificate, err := x509.ParseCertificate(authorityPair.Certificate[0])
		Expect(err).NotTo(HaveOccurred())
		authorityKey, ok := authorityPair.PrivateKey.(*rsa.PrivateKey)
		Expect(ok).To(BeTrue(), "the key of the etcd authority is not an RSA key")
		serverPEM, serverKeyPEM, err := pki.IssueServerCertificate(
			"etcd", []string{"etcd"}, nil, authorityCertificate, authorityKey, pki.WithKeySize(2048))
		Expect(err).NotTo(HaveOccurred())
		server, err := tls.X509KeyPair(serverPEM, serverKeyPEM)
		Expect(err).NotTo(HaveOccurred())
		clientPair, err := tls.X509KeyPair(etcdClient.Data[corev1.TLSCertKey], etcdClient.Data[corev1.TLSPrivateKeyKey])
		Expect(err).NotTo(HaveOccurred())
		Expect(handshakeWithClientAuthentication(authority, server, clientPair)).To(Succeed())

		By("checking that a certificate of another authority is refused by the same server, so the handshake tells")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		Expect(handshakeWithClientAuthentication(authority, server, other.Issue("kube-apiserver-etcd-client"))).
			NotTo(Succeed())

		By("comparing the Etcd object and its Secrets with what they were before the control plane")
		// The Secret with the encryption keys belongs to the Etcd object, and the operator creates it for the control
		// plane (CP-210). It is the one Secret that is added, and no Secret that was there before is changed.
		encryptionConfig := "encryption-config-" + e.Name
		Expect(before.Secrets).NotTo(HaveKey(encryptionConfig))
		Eventually(func() (bool, error) { return cptest.SecretExists(ctx, namespace, encryptionConfig) },
			harness.Timeout, harness.Interval).Should(BeTrue())
		Consistently(func() (*etcdSnapshot, error) {
			snapshot, err := snapshotEtcd(ctx, e)
			if err != nil {
				return nil, err
			}
			if _, ok := snapshot.Secrets[encryptionConfig]; !ok {
				return nil, fmt.Errorf("the Secret %s does not exist", encryptionConfig)
			}
			delete(snapshot.Secrets, encryptionConfig)
			return snapshot, nil
		}, 5*time.Second, harness.Interval).Should(Equal(before))
	})

	It("[CP-020] [CP-141] [CP-170] waits for the Etcd object to exist and to be ready before it issues the etcd client "+
		"certificate, and goes on within one minute without a change to the ControlPlane object", func() {
		etcdName := "etcd-" + namespace // The name that harness.NewEtcd gives the Etcd object.
		harness.NewControlPlane(ctx, namespace, "first", etcdName, serviceCIDR)
		etcdClientName := "first" + cptest.EtcdClientSuffix
		noEtcdClient := func() (bool, error) { return cptest.SecretExists(ctx, namespace, etcdClientName) }

		By("waiting while the Etcd object does not exist")
		Eventually(cptest.AvailableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		By("creating the Secrets that do not wait for the Etcd object")
		for _, suffix := range suffixes {
			harness.WaitForSecret(ctx, namespace, "first"+suffix)
		}
		Consistently(noEtcdClient, 5*time.Second, harness.Interval).Should(BeFalse())

		// The operator writes spec.controlPlaneEndpoint without waiting for the Etcd object (CP-051), so the object
		// that nothing may change is the one that waits, with the endpoint written.
		By("reading the ControlPlane object while it waits")
		var cp kubernetesimalv1alpha1.ControlPlane
		Eventually(func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first"}, &cp)
			return cp.Spec.ControlPlaneEndpoint, err
		}, harness.Timeout, harness.Interval).ShouldNot(BeNil())

		By("waiting while the Etcd object exists, names its authority, and is not ready")
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
			harness.HaveReady(metav1.ConditionFalse),
			HaveField("ServiceRef", Not(BeNil())),
			HaveField("CACertificateRef", Not(BeNil())),
			HaveField("CAPrivateKeyRef", Not(BeNil())),
		))
		Consistently(noEtcdClient, 5*time.Second, harness.Interval).Should(BeFalse())
		Expect(cptest.AvailableOf(ctx, namespace, "first")()).
			To(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))

		By("making the Etcd object ready")
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		cptest.WaitForEtcdReady(ctx, e)
		// The operator creates the Secret in a pass and writes the status of that pass at its end, so the Secret can
		// be there while Available still says WaitingForEtcd. Both are waited for within the one minute.
		Eventually(func(g Gomega) {
			g.Expect(noEtcdClient()).To(BeTrue())
			g.Expect(cptest.AvailableOf(ctx, namespace, "first")()).NotTo(
				cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		}, time.Minute, harness.Interval).Should(Succeed())

		By("checking that nothing changed the ControlPlane object")
		var current kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&cp), &current)).To(Succeed())
		Expect(current.Generation).To(Equal(cp.Generation))
		Expect(current.Spec).To(Equal(cp.Spec))
		Expect(current.Annotations).To(Equal(cp.Annotations))
		Expect(current.Labels).To(Equal(cp.Labels))
	})

	It("[CP-023] gives the etcd cluster to the ControlPlane object that was created first, and to the next one once "+
		"it is gone", func() {
		e := cptest.ReadyEtcd(ctx, namespace)

		By("creating a control plane, and later one whose name comes first in byte order")
		harness.NewControlPlane(ctx, namespace, "zeta", e.Name, serviceCIDR)
		holderClient := harness.WaitForSecret(ctx, namespace, "zeta"+cptest.EtcdClientSuffix)
		// Creation times are in whole seconds.
		time.Sleep(1100 * time.Millisecond)
		harness.NewControlPlane(ctx, namespace, "alpha", e.Name, serviceCIDR)

		By("reading the condition of the younger one")
		Eventually(cptest.AvailableOf(ctx, namespace, "alpha"), harness.Timeout, harness.Interval).Should(And(
			cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse),
			HaveField("Message", ContainSubstring("zeta")),
		))
		By("checking that the younger one gets no etcd client certificate and the older one is not affected")
		Consistently(func() (bool, error) {
			return cptest.SecretExists(ctx, namespace, "alpha"+cptest.EtcdClientSuffix)
		}, 5*time.Second, harness.Interval).Should(BeFalse())
		Expect(harness.WaitForSecret(ctx, namespace, "zeta"+cptest.EtcdClientSuffix).Data).To(Equal(holderClient.Data))
		Expect(cptest.AvailableOf(ctx, namespace, "zeta")()).NotTo(
			cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))

		By("deleting the older one")
		Expect(harness.K8sClient.Delete(ctx, &kubernetesimalv1alpha1.ControlPlane{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "zeta"},
		})).To(Succeed())
		Eventually(func() error {
			var cp kubernetesimalv1alpha1.ControlPlane
			return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "zeta"}, &cp)
		}, harness.Timeout, harness.Interval).Should(Satisfy(apierrors.IsNotFound))
		// The operator creates the Secret in the same pass as it writes the condition, but writes the condition at the
		// end of the pass, so the test waits for both within the minute.
		Eventually(func(g Gomega) {
			exists, err := cptest.SecretExists(ctx, namespace, "alpha"+cptest.EtcdClientSuffix)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(exists).To(BeTrue(), "the younger one has no etcd client certificate")
			g.Expect(cptest.AvailableOf(ctx, namespace, "alpha")()).NotTo(
				cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))
		}, time.Minute, harness.Interval).Should(Succeed())
	})

	It("[CP-023] gives the etcd cluster to the ControlPlane object whose name comes first in byte order, among "+
		"those created at the same time", func() {
		// The two objects are created at once, which is usually within the same second. When they are not, the
		// test tries again in a namespace of its own.
		for attempt := 0; ; attempt++ {
			Expect(attempt).To(BeNumerically("<", 10), "no two objects were created within the same second")
			ns := harness.NewNamespace(ctx)
			etcdName := "etcd-" + ns
			zeta := harness.NewControlPlane(ctx, ns, "zeta", etcdName, serviceCIDR)
			alpha := harness.NewControlPlane(ctx, ns, "alpha", etcdName, serviceCIDR)
			if !zeta.CreationTimestamp.Equal(&alpha.CreationTimestamp) {
				continue
			}

			Eventually(cptest.AvailableOf(ctx, ns, "zeta"), harness.Timeout, harness.Interval).Should(And(
				cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse),
				HaveField("Message", ContainSubstring("alpha")),
			))
			// The Etcd object does not exist, so the one that has the etcd cluster waits for it.
			Eventually(cptest.AvailableOf(ctx, ns, "alpha"), harness.Timeout, harness.Interval).
				Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
			return
		}
	})
})
