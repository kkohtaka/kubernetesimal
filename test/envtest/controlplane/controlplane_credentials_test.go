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
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the authorities, the keys, and the
// certificates of the components of a control plane: CP-010 to CP-014 and CP-016 to CP-019.
//
// The tests read the Secrets as a user can: they parse the certificates and the keys, verify the certificates with
// crypto/x509 against the authority that the requirement names, and load the kubeconfigs with client-go.

// suffixes are the suffixes of the names of the Secrets of CP-010 to CP-014, CP-016, CP-017, CP-140, and CP-170.
// CP-141 and CP-170 make the Secrets of CP-140 and CP-170 two of the Secrets that CP-018, CP-019, CP-090, CP-091, and
// CP-100 to CP-104 name, so every test that goes through these suffixes covers them as well.
var suffixes = []string{
	"-ca", "-proxy", "-sa", "-apiserver-tls", "-front-proxy-client", "-controller-manager", "-scheduler",
	"-apiserver-kubelet-client", "-konnectivity-server",
}

// keyPairOf parses the certificate and the private key of a Secret of the type kubernetes.io/tls, and checks that
// they match.
func keyPairOf(secret *corev1.Secret) (*x509.Certificate, crypto.Signer) {
	ExpectWithOffset(1, secret.Type).To(Equal(corev1.SecretTypeTLS))
	return parseKeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
}

// parseKeyPair parses a certificate and a private key in PEM, and checks that they match.
func parseKeyPair(certificatePEM, keyPEM []byte) (*x509.Certificate, crypto.Signer) {
	// tls.X509KeyPair fails unless the private key is the one of the certificate.
	keyPair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	ExpectWithOffset(2, keyPair.Certificate).To(HaveLen(1))
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	ExpectWithOffset(2, ok).To(BeTrue())
	return certificate, key
}

// publicKey is what a private key and a public key are compared by.
type publicKey interface {
	Equal(crypto.PublicKey) bool
}

// expectValidForTenYears checks that a certificate that was issued between from and to is valid from the time it was
// issued, or up to five minutes before, until ten years later.
func expectValidForTenYears(certificate *x509.Certificate, from, to time.Time) {
	// A certificate holds its times in whole seconds.
	from, to = from.Truncate(time.Second), to.Truncate(time.Second).Add(time.Second)
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally(">=", from.Add(-5*time.Minute)))
	ExpectWithOffset(1, certificate.NotBefore).To(BeTemporally("<=", to))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally(">=", from.AddDate(10, 0, 0)))
	ExpectWithOffset(1, certificate.NotAfter).To(BeTemporally("<=", to.AddDate(10, 0, 0)))
}

// expectSelfSignedAuthority checks that a certificate is a certificate authority that signed itself.
func expectSelfSignedAuthority(certificate *x509.Certificate) {
	ExpectWithOffset(1, certificate.IsCA).To(BeTrue())
	ExpectWithOffset(1, certificate.BasicConstraintsValid).To(BeTrue())
	ExpectWithOffset(1, certificate.KeyUsage&x509.KeyUsageCertSign).NotTo(BeZero())
	ExpectWithOffset(1, certificate.RawIssuer).To(Equal(certificate.RawSubject))
	ExpectWithOffset(1, certificate.CheckSignatureFrom(certificate)).To(Succeed())
}

// verify checks that a certificate is signed by an authority and valid for a usage, and, unless name is empty, for a
// name or an address.
func verify(certificate, authority *x509.Certificate, usage x509.ExtKeyUsage, name string) error {
	roots := x509.NewCertPool()
	roots.AddCert(authority)
	_, err := certificate.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     name,
		KeyUsages:   []x509.ExtKeyUsage{usage},
		CurrentTime: time.Now(),
	})
	return err
}

// privateKeysOf returns the private keys of every Secret of a namespace, by the name of the Secret and the key of the
// data. Values that are not a private key in PEM are left out.
func privateKeysOf(ctx context.Context, namespace string) map[string]crypto.Signer {
	var secrets corev1.SecretList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace))).To(Succeed())
	keys := map[string]crypto.Signer{}
	for _, secret := range secrets.Items {
		for k, value := range secret.Data {
			if key := parsePrivateKey(value); key != nil {
				keys[secret.Name+"/"+k] = key
			}
		}
	}
	return keys
}

// parsePrivateKey parses a private key in PEM, and returns nil for anything else.
func parsePrivateKey(value []byte) crypto.Signer {
	block, _ := pem.Decode(value)
	if block == nil {
		return nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if signer, ok := key.(crypto.Signer); ok {
			return signer
		}
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key
	}
	return nil
}

// expectKeyNotElsewhere checks that no Secret of a namespace other than the one named own holds the private key.
func expectKeyNotElsewhere(ctx context.Context, namespace, own string, key crypto.Signer) {
	public := key.Public().(publicKey)
	for name, other := range privateKeysOf(ctx, namespace) {
		if name == own {
			continue
		}
		ExpectWithOffset(1, public.Equal(other.Public())).To(BeFalse(), "the Secret %s has the same key", name)
	}
}

// kubeconfigOf loads the kubeconfig of a Secret of the type Opaque, and returns the server, the certificate of the
// authority, and the client certificate of its current context, after checking that the client certificate matches
// its key. It checks that the kubeconfig holds the
// certificates and the key themselves, and names no file.
func kubeconfigOf(secret *corev1.Secret) (string, []byte, *x509.Certificate) {
	ExpectWithOffset(1, secret.Type).To(Equal(corev1.SecretTypeOpaque))
	config, err := clientcmd.Load(secret.Data["value"])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	current, ok := config.Contexts[config.CurrentContext]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has no current context")
	cluster, ok := config.Clusters[current.Cluster]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has no cluster %q", current.Cluster)
	user, ok := config.AuthInfos[current.AuthInfo]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has no user %q", current.AuthInfo)

	ExpectWithOffset(1, cluster.CertificateAuthority).To(BeEmpty())
	ExpectWithOffset(1, user.ClientCertificate).To(BeEmpty())
	ExpectWithOffset(1, user.ClientKey).To(BeEmpty())
	ExpectWithOffset(1, user.TokenFile).To(BeEmpty())

	certificate, _ := parseKeyPair(user.ClientCertificateData, user.ClientKeyData)
	return cluster.Server, cluster.CertificateAuthorityData, certificate
}

// certificatesOf returns every certificate in the data of a Secret, including those in a kubeconfig.
func certificatesOf(secret *corev1.Secret) []*x509.Certificate {
	var certificates []*x509.Certificate
	parse := func(value []byte) {
		for {
			var block *pem.Block
			block, value = pem.Decode(value)
			if block == nil {
				return
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			certificate, err := x509.ParseCertificate(block.Bytes)
			ExpectWithOffset(2, err).NotTo(HaveOccurred())
			certificates = append(certificates, certificate)
		}
	}
	for key, value := range secret.Data {
		if key == "value" {
			config, err := clientcmd.Load(value)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			for _, cluster := range config.Clusters {
				parse(cluster.CertificateAuthorityData)
			}
			for _, user := range config.AuthInfos {
				parse(user.ClientCertificateData)
			}
			continue
		}
		parse(value)
	}
	return certificates
}

var _ = Describe("The authorities and keys of a control plane", func() {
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

	// secret waits for the Secret of a namespace with a name.
	secret := func(name string) *corev1.Secret {
		return harness.WaitForSecret(ctx, namespace, name)
	}

	It("[CP-010] creates a self-signed authority in the Secret <name>-ca, valid for ten years, with a key of its own",
		func() {
			e := harness.NewEtcd(ctx, namespace)
			from := time.Now()
			harness.NewControlPlane(ctx, namespace, "first", e.Name, serviceCIDR)
			harness.NewControlPlane(ctx, namespace, "second", e.Name, serviceCIDR)
			first := secret("first-ca")
			to := time.Now()
			secret("second-ca")
			secret("ca-" + e.Name)
			secret("api-client-" + e.Name)
			secret("peer-" + e.Name)

			By("reading the authority and its key")
			certificate, key := keyPairOf(first)
			expectSelfSignedAuthority(certificate)
			expectValidForTenYears(certificate, from, to)

			By("comparing the key with those of the other control plane and of the Etcd object")
			expectKeyNotElsewhere(ctx, namespace, "first-ca/"+corev1.TLSPrivateKeyKey, key)
		})

	It("[CP-011] creates a self-signed authority in the Secret <name>-proxy, valid for ten years, with a key of "+
		"its own", func() {
		e := harness.NewEtcd(ctx, namespace)
		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", e.Name, serviceCIDR)
		harness.NewControlPlane(ctx, namespace, "second", e.Name, serviceCIDR)
		proxy := secret("first-proxy")
		to := time.Now()
		secret("first-ca")
		secret("second-ca")
		secret("second-proxy")
		secret("ca-" + e.Name)
		secret("api-client-" + e.Name)
		secret("peer-" + e.Name)

		By("reading the authority and its key")
		certificate, key := keyPairOf(proxy)
		expectSelfSignedAuthority(certificate)
		expectValidForTenYears(certificate, from, to)

		By("comparing the key with the cluster authority, the other control plane, and the Etcd object")
		expectKeyNotElsewhere(ctx, namespace, "first-proxy/"+corev1.TLSPrivateKeyKey, key)
	})

	It("[CP-012] creates the key pair of the service accounts in the Secret <name>-sa, without a certificate",
		func() {
			harness.NewControlPlane(ctx, namespace, "first", "etcd", serviceCIDR)
			sa := secret("first-sa")

			Expect(sa.Type).To(Equal(corev1.SecretTypeOpaque))
			By("reading the private key")
			key := parsePrivateKey(sa.Data[corev1.TLSPrivateKeyKey])
			Expect(key).NotTo(BeNil(), "tls.key is not a private key in PEM")

			By("reading the public key, which is the one of the private key")
			block, rest := pem.Decode(sa.Data[corev1.TLSCertKey])
			Expect(block).NotTo(BeNil(), "tls.crt is not in PEM")
			Expect(block.Type).To(Equal("PUBLIC KEY"))
			Expect(rest).To(BeEmpty())
			public, err := x509.ParsePKIXPublicKey(block.Bytes)
			Expect(err).NotTo(HaveOccurred())
			Expect(key.Public().(publicKey).Equal(public)).To(BeTrue())

			By("looking for a certificate")
			for k, value := range sa.Data {
				for {
					block, value = pem.Decode(value)
					if block == nil {
						break
					}
					Expect(block.Type).NotTo(Equal("CERTIFICATE"), "%s holds a certificate", k)
					_, err := x509.ParseCertificate(block.Bytes)
					Expect(err).To(HaveOccurred(), "%s holds a certificate", k)
				}
			}
		})

	It("[CP-013] creates the serving certificate of the API server in the Secret <name>-apiserver-tls", func() {
		// A network other than the usual one, so that the address follows from spec.serviceCIDR.
		const network, address = "172.20.32.0/20", "172.20.32.1"
		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", "etcd", network)
		serving := secret("first-apiserver-tls")
		to := time.Now()
		authority, _ := keyPairOf(secret("first-ca"))

		certificate, _ := keyPairOf(serving)
		expectValidForTenYears(certificate, from, to)
		for _, name := range []string{
			"first-apiserver",
			"first-apiserver." + namespace,
			"first-apiserver." + namespace + ".svc",
			"kubernetes",
			"kubernetes.default",
			"kubernetes.default.svc",
			"kubernetes.default.svc.cluster.local",
			address,
		} {
			Expect(verify(certificate, authority, x509.ExtKeyUsageServerAuth, name)).To(Succeed(), "for %s", name)
		}
	})

	It("[CP-014] creates the client certificate of the front proxy in the Secret <name>-front-proxy-client", func() {
		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", "etcd", serviceCIDR)
		frontProxyClient := secret("first-front-proxy-client")
		to := time.Now()
		authority, _ := keyPairOf(secret("first-proxy"))

		certificate, _ := keyPairOf(frontProxyClient)
		Expect(certificate.Subject.CommonName).To(Equal("front-proxy-client"))
		expectValidForTenYears(certificate, from, to)
		Expect(verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
	})

	// expectComponentKubeconfig checks the kubeconfig of a component in the Secret first<suffix>.
	expectComponentKubeconfig := func(suffix, commonName string) {
		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", "etcd", serviceCIDR)
		kubeconfig := secret("first" + suffix)
		to := time.Now()
		ca := secret("first-ca")
		authority, _ := keyPairOf(ca)

		server, authorityPEM, certificate := kubeconfigOf(kubeconfig)
		Expect(server).To(Equal(fmt.Sprintf("https://first-apiserver.%s.svc:6443", namespace)))
		Expect(authorityPEM).To(Equal(ca.Data[corev1.TLSCertKey]))
		Expect(certificate.Subject.CommonName).To(Equal(commonName))
		expectValidForTenYears(certificate, from, to)
		Expect(verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
	}

	It("[CP-016] creates the kubeconfig of the controller manager in the Secret <name>-controller-manager", func() {
		expectComponentKubeconfig("-controller-manager", "system:kube-controller-manager")
	})

	It("[CP-017] creates the kubeconfig of the scheduler in the Secret <name>-scheduler", func() {
		expectComponentKubeconfig("-scheduler", "system:kube-scheduler")
	})

	It("[CP-170] creates the kubeconfig of the konnectivity servers in the Secret <name>-konnectivity-server, of the "+
		"type Opaque, whose client certificate has no organization", func() {
		expectComponentKubeconfig("-konnectivity-server", "system:konnectivity-server")
		kubeconfig := secret("first-konnectivity-server")
		Expect(kubeconfig.Type).To(Equal(corev1.SecretTypeOpaque))
		_, _, certificate := kubeconfigOf(kubeconfig)
		Expect(certificate.Subject.Organization).To(BeEmpty())
	})

	It("[CP-018] [CP-141] [CP-170] gives every certificate of two control planes a serial number of its own", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd", serviceCIDR)
		harness.NewControlPlane(ctx, namespace, "second", "etcd", serviceCIDR)

		By("collecting the certificates of both control planes, each once")
		certificates := map[string]*x509.Certificate{}
		for _, name := range []string{"first", "second"} {
			for _, suffix := range suffixes {
				for _, certificate := range certificatesOf(secret(name + suffix)) {
					certificates[string(certificate.Raw)] = certificate
				}
			}
		}
		// Two authorities, the serving certificate, and five client certificates of each control plane.
		Expect(certificates).To(HaveLen(16))

		By("comparing their serial numbers")
		serials := map[string]bool{}
		for _, certificate := range certificates {
			serial := certificate.SerialNumber.String()
			Expect(serials).NotTo(HaveKey(serial), "two certificates have the serial number %s", serial)
			serials[serial] = true
		}
	})

	It("[CP-019] [CP-141] [CP-170] does not change the Secrets once they exist, however often the object is reconciled or changed",
		func() {
			cp := harness.NewControlPlane(ctx, namespace, "first", "etcd", serviceCIDR)
			before := map[string]*corev1.Secret{}
			for _, suffix := range suffixes {
				before[suffix] = secret("first" + suffix)
			}
			unchanged := func() error {
				for _, suffix := range suffixes {
					var current corev1.Secret
					if err := harness.K8sClient.Get(
						ctx, types.NamespacedName{Namespace: namespace, Name: "first" + suffix}, &current,
					); err != nil {
						return err
					}
					if current.Type != before[suffix].Type {
						return fmt.Errorf("the type of the Secret first%s changed", suffix)
					}
					if len(current.Data) != len(before[suffix].Data) {
						return fmt.Errorf("the keys of the Secret first%s changed", suffix)
					}
					for key, value := range before[suffix].Data {
						if string(current.Data[key]) != string(value) {
							return fmt.Errorf("the key %s of the Secret first%s changed", key, suffix)
						}
					}
				}
				return nil
			}

			By("changing spec.replicas and the metadata of the object, each a reconciliation")
			for i := range 5 {
				Eventually(func() error {
					var current kubernetesimalv1alpha1.ControlPlane
					if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), &current); err != nil {
						return err
					}
					current.Spec.Replicas = ptr.To(int32(i + 2))
					if current.Annotations == nil {
						current.Annotations = map[string]string{}
					}
					current.Annotations["test"] = fmt.Sprint(i)
					return harness.K8sClient.Update(ctx, &current)
				}, harness.Timeout, harness.Interval).Should(Succeed())
				Expect(unchanged()).To(Succeed())
			}
			Consistently(unchanged, 5*time.Second, harness.Interval).Should(Succeed())

			By("restarting the operator")
			harness.RestartManager()
			Consistently(unchanged, 10*time.Second, harness.Interval).Should(Succeed())
		})
})
