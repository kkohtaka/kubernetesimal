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
	"fmt"
	"net"
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the API server of a control plane and
// how it is reached, as far as envtest can show them: CP-021, CP-030, CP-031, CP-035, CP-036, CP-050,
// CP-051, and CP-055.
//
// envtest runs no Pods, so the tests read what the operator gives the API server to run: the Pod template of the
// Deployment <name>-apiserver, which the plan names as the seam of the management cluster. An argument that names a
// file is followed to the volume that holds the file and to the key of the Secret that the volume projects. That
// the API server really answers with that version, certificate, etcd cluster, and range of addresses is claimed by
// the end-to-end test of issue #447.

// apiServerService returns a function that reads the Service of CP-050 of the ControlPlane object "first".
func apiServerService(ctx context.Context, namespace string) func() (*corev1.Service, error) {
	const name = "first"
	return func() (*corev1.Service, error) {
		var service corev1.Service
		err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: name + cptest.APIServerSuffix}, &service)
		return &service, err
	}
}

// secretsOf returns the data of every Secret of a namespace, by name.
func secretsOf(ctx context.Context, namespace string) map[string]map[string][]byte {
	var secrets corev1.SecretList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace))).To(Succeed())
	data := map[string]map[string][]byte{}
	for _, secret := range secrets.Items {
		data[secret.Name] = secret.Data
	}
	return data
}

var _ = Describe("The API server of a control plane", func() {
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

	Context("when the Etcd object is ready", func() {
		// A range other than the usual one, so that the argument of CP-035 cannot be a default.
		const serviceCIDR = "10.100.16.0/20"

		var (
			e         *kubernetesimalv1alpha1.Etcd
			template  *corev1.PodTemplateSpec
			container *corev1.Container
			flags     map[string]string
		)

		BeforeEach(func() {
			e = cptest.ReadyEtcd(ctx, namespace)
			harness.NewControlPlane(ctx, namespace, "first", e.Name, serviceCIDR)
			deployment := cptest.APIServerDeployment(ctx, namespace)
			template = &deployment.Spec.Template
			container = cptest.APIServerContainer(template)
			flags = cptest.FlagsOf(container)
		})

		It("[CP-021] gives every replica of the API server the etcd cluster at https://<etcd>.<namespace>.svc:2379, "+
			"the certificate of the etcd authority without its private key, and the certificate of CP-015", func() {
			By("reading the URL of the etcd cluster")
			Expect(flags).To(HaveKeyWithValue("etcd-servers",
				fmt.Sprintf("https://%s.%s.svc:2379", e.Name, namespace)))

			By("following the authority that the API server trusts to the Secret that the Etcd object names")
			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			Expect(current.Status.CACertificateRef).NotTo(BeNil())
			Expect(flags).To(HaveKey("etcd-cafile"))
			authority, projected := cptest.SecretFile(template, container, flags["etcd-cafile"])
			Expect(authority).To(Equal(cptest.ProjectedKey{
				Secret: current.Status.CACertificateRef.Name, Key: current.Status.CACertificateRef.Key,
			}))
			By("checking that the private key of the etcd authority is not mounted")
			Expect(projected).To(ConsistOf(current.Status.CACertificateRef.Key))

			By("following the client certificate and its key to the Secret of CP-015")
			Expect(flags).To(HaveKey("etcd-certfile"))
			Expect(flags).To(HaveKey("etcd-keyfile"))
			Expect(cptest.FileSource(template, container, flags["etcd-certfile"])).
				To(Equal(cptest.ProjectedKey{Secret: "first" + cptest.EtcdClientSuffix, Key: corev1.TLSCertKey}))
			Expect(cptest.FileSource(template, container, flags["etcd-keyfile"])).
				To(Equal(cptest.ProjectedKey{Secret: "first" + cptest.EtcdClientSuffix, Key: corev1.TLSPrivateKeyKey}))
		})

		It("[CP-030] runs the API server of the version in spec.version", func() {
			Expect(container.Image).To(Equal("registry.k8s.io/kube-apiserver:" + harness.ControlPlaneVersion))
		})

		It("[CP-031] gives the API server the certificate of CP-013 to present", func() {
			Expect(flags).To(HaveKey("tls-cert-file"))
			Expect(flags).To(HaveKey("tls-private-key-file"))
			Expect(cptest.FileSource(template, container, flags["tls-cert-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-apiserver-tls", Key: corev1.TLSCertKey}))
			Expect(cptest.FileSource(template, container, flags["tls-private-key-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-apiserver-tls", Key: corev1.TLSPrivateKeyKey}))
		})

		It("[CP-035] gives the API server spec.network.serviceCIDR as the range of the addresses of Services", func() {
			Expect(flags).To(HaveKeyWithValue("service-cluster-ip-range", serviceCIDR))
		})

		It("[CP-036] gives the API server the issuer of CP-033 and a JWKS URL under a name that the certificate of "+
			"CP-013 covers, the same for every replica", func() {
			const issuer = "https://kubernetes.default.svc.cluster.local"
			Expect(flags).To(HaveKeyWithValue("service-account-issuer", issuer))
			Expect(flags).To(HaveKeyWithValue("service-account-jwks-uri", issuer+"/openid/v1/jwks"))

			By("checking that the URL names neither the address of a Pod nor anything that differs between replicas")
			jwks, err := url.Parse(flags["service-account-jwks-uri"])
			Expect(err).NotTo(HaveOccurred())
			Expect(jwks.Scheme).To(Equal("https"))
			Expect(jwks.Port()).To(BeEmpty(), "the Service kubernetes serves the API server on 443")
			Expect(net.ParseIP(jwks.Hostname())).To(BeNil(), "the URL names an address")
			Expect(jwks.String()).NotTo(ContainSubstring("$("), "the URL depends on the environment of the Pod")

			By("verifying the certificate of CP-013, which the API server presents, for the host of the URL")
			Expect(flags).To(HaveKey("tls-cert-file"))
			Expect(cptest.FileSource(template, container, flags["tls-cert-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-apiserver-tls", Key: corev1.TLSCertKey}))
			serving, _ := cptest.KeyPairOf(harness.WaitForSecret(ctx, namespace, "first-apiserver-tls"))
			authority, _ := cptest.KeyPairOf(harness.WaitForSecret(ctx, namespace, "first-ca"))
			Expect(cptest.Verify(serving, authority, x509.ExtKeyUsageServerAuth, jwks.Hostname())).To(Succeed())
		})
	})

	Context("whether or not the Etcd object exists", func() {
		const serviceCIDR = "10.96.0.0/16"

		BeforeEach(func() {
			// The Etcd object is never created, so no replica of the API server is ever started or ready.
			harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, serviceCIDR)
		})

		It("[CP-050] [CP-171] creates the Service <name>-apiserver of the type ClusterIP with the port https on 6443 "+
			"and the port konnectivity on 8132, without a node port or an external address", func() {
			Eventually(apiServerService(ctx, namespace), harness.Timeout, harness.Interval).Should(And(
				HaveField("Spec.Type", corev1.ServiceTypeClusterIP),
				HaveField("Spec.Ports", ConsistOf(
					And(
						HaveField("Name", "https"),
						HaveField("Port", int32(6443)),
						HaveField("NodePort", int32(0)),
					),
					And(
						HaveField("Name", "konnectivity"),
						HaveField("Port", int32(8132)),
						HaveField("Protocol", corev1.ProtocolTCP),
						HaveField("TargetPort.IntVal", int32(8132)),
						HaveField("NodePort", int32(0)),
					),
				)),
				HaveField("Spec.ExternalIPs", BeEmpty()),
				HaveField("Spec.LoadBalancerIP", BeEmpty()),
				HaveField("Spec.ExternalName", BeEmpty()),
				HaveField("Status.LoadBalancer.Ingress", BeEmpty()),
			))
		})

		It("[CP-051] writes spec.controlPlaneEndpoint once it has created the Service, without a ready replica of "+
			"the API server", func() {
			Eventually(cptest.EndpointOf(ctx, namespace), harness.Timeout, harness.Interval).Should(Equal(
				&kubernetesimalv1alpha1.APIEndpoint{Host: "first-apiserver." + namespace + ".svc", Port: 6443}))
			_, err := apiServerService(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred(), "the endpoint was written before the Service was created")
			By("checking that no replica of the API server exists to be ready")
			var deployment appsv1.Deployment
			Expect(harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: "first" + cptest.APIServerSuffix}, &deployment,
			)).To(Satisfy(apierrors.IsNotFound))
		})

		It("[CP-055] writes the endpoint again when something else changes or removes it, and creates the Service "+
			"again when it is deleted, without changing the endpoint, the certificates, or the kubeconfigs", func() {
			want := &kubernetesimalv1alpha1.APIEndpoint{Host: "first-apiserver." + namespace + ".svc", Port: 6443}
			Eventually(cptest.EndpointOf(ctx, namespace), harness.Timeout, harness.Interval).Should(Equal(want))
			// The administrator's kubeconfig is created after the endpoint is written, so it is waited for too, before
			// the Secrets are read.
			for _, suffix := range append(suffixes, "-kubeconfig") {
				harness.WaitForSecret(ctx, namespace, "first"+suffix)
			}
			secrets := secretsOf(ctx, namespace)

			By("changing the endpoint")
			var cp kubernetesimalv1alpha1.ControlPlane
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first"}, &cp)).
				To(Succeed())
			patch := client.MergeFrom(cp.DeepCopy())
			cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: "elsewhere.example.com", Port: 443}
			Expect(harness.K8sClient.Patch(ctx, &cp, patch)).To(Succeed())
			Eventually(cptest.EndpointOf(ctx, namespace), time.Minute, harness.Interval).Should(Equal(want))

			By("removing the endpoint")
			// The operator applies the status again after it has written the endpoint (CP-064), so an update with the
			// resource version that was just read can conflict with it. A merge patch carries no resource version.
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&cp), &cp)).To(Succeed())
			patch = client.MergeFrom(cp.DeepCopy())
			cp.Spec.ControlPlaneEndpoint = nil
			Expect(harness.K8sClient.Patch(ctx, &cp, patch)).To(Succeed())
			Expect(cp.Spec.ControlPlaneEndpoint).To(BeNil(), "the patch did not remove the endpoint")
			Eventually(cptest.EndpointOf(ctx, namespace), time.Minute, harness.Interval).Should(Equal(want))

			By("deleting the Service")
			old, err := apiServerService(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			Expect(harness.K8sClient.Delete(ctx, old)).To(Succeed())
			Eventually(func() (types.UID, error) {
				service, err := apiServerService(ctx, namespace)()
				if apierrors.IsNotFound(err) {
					return "", nil
				}
				return service.UID, err
			}, time.Minute, harness.Interval).Should(And(Not(BeEmpty()), Not(Equal(old.UID))))

			By("checking that the endpoint, the certificates, and the kubeconfigs stayed as they were")
			Consistently(cptest.EndpointOf(ctx, namespace), 5*time.Second, harness.Interval).Should(Equal(want))
			Expect(secretsOf(ctx, namespace)).To(Equal(secrets))
		})
	})
})
