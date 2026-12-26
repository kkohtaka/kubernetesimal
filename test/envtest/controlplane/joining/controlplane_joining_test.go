/*
MIT License

# Copyright (c) 2022 Kazumasa Kohtaka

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

package joining

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of the revision of M4 of docs/specs/controlplane/spec.md that change how the
// components run, as far as envtest can show them: CP-120 to CP-122, CP-130, CP-132, CP-133, CP-140, and CP-142.
// CP-141 is claimed by the tests of CP-018, CP-019, CP-020, CP-090, CP-091, and CP-100 to CP-104, which cover the
// Secret of CP-140 as they cover the Secrets of CP-010 to CP-017.
//
// envtest runs no Pods, so the tests read what the operator gives the components to run, as the tests of the API
// server do. That the API server accepts bootstrap tokens, that the controller manager signs, cleans, and writes
// tokens, and that the API server reaches kubelets with the certificate is claimed by the end-to-end test.

// kubeletClientSuffix is the suffix of the name of the Secret of CP-140.
const kubeletClientSuffix = "-apiserver-kubelet-client"

// mountedSecretKeys returns every key of a Secret that a Pod template makes a file of, as "<secret>/<key>". A volume
// that projects no items makes a file of every key of the Secret, so the Secret is read to know them.
func mountedSecretKeys(ctx context.Context, namespace string, template *corev1.PodTemplateSpec) []string {
	var keys []string
	for _, volume := range template.Spec.Volumes {
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				ExpectWithOffset(1, source.Secret).To(BeNil(), "the projected volume %s holds a Secret", volume.Name)
			}
		}
		if volume.Secret == nil {
			continue
		}
		if len(volume.Secret.Items) > 0 {
			for _, item := range volume.Secret.Items {
				keys = append(keys, volume.Secret.SecretName+"/"+item.Key)
			}
			continue
		}
		var secret corev1.Secret
		ExpectWithOffset(1, harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: volume.Secret.SecretName}, &secret,
		)).To(Succeed())
		for key := range secret.Data {
			keys = append(keys, volume.Secret.SecretName+"/"+key)
		}
	}
	return keys
}

// privateKeysIn returns every private key in PEM in a value, wherever it is in the value, such as in a cloud-config.
func privateKeysIn(value []byte) []crypto.Signer {
	var keys []crypto.Signer
	for {
		var block *pem.Block
		block, value = pem.Decode(value)
		if block == nil {
			return keys
		}
		if key := cptest.ParsePrivateKey(pem.EncodeToMemory(block)); key != nil {
			keys = append(keys, key)
		}
	}
}

// cloudInitOf returns everything that a virtual machine is given as cloud-init data, inline or from Secrets.
func cloudInitOf(ctx context.Context, vmi *kubevirtv1.VirtualMachineInstance) [][]byte {
	var values [][]byte
	fromSecret := func(ref *corev1.LocalObjectReference) {
		if ref == nil {
			return
		}
		var secret corev1.Secret
		ExpectWithOffset(2, harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: vmi.Namespace, Name: ref.Name}, &secret,
		)).To(Succeed())
		for _, value := range secret.Data {
			values = append(values, value)
		}
	}
	inline := func(data, base64Data string) {
		values = append(values, []byte(data))
		decoded, err := base64.StdEncoding.DecodeString(base64Data)
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		values = append(values, decoded)
	}
	for _, volume := range vmi.Spec.Volumes {
		if source := volume.CloudInitNoCloud; source != nil {
			inline(source.UserData, source.UserDataBase64)
			inline(source.NetworkData, source.NetworkDataBase64)
			fromSecret(source.UserDataSecretRef)
			fromSecret(source.NetworkDataSecretRef)
		}
		if source := volume.CloudInitConfigDrive; source != nil {
			inline(source.UserData, source.UserDataBase64)
			inline(source.NetworkData, source.NetworkDataBase64)
			fromSecret(source.UserDataSecretRef)
			fromSecret(source.NetworkDataSecretRef)
		}
	}
	return values
}

// secretValue reads the value of "<secret>/<key>" of a namespace, and returns nil when there is none.
func secretValue(ctx context.Context, namespace, secretKey string) []byte {
	name, key, _ := strings.Cut(secretKey, "/")
	var secret corev1.Secret
	if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret); err != nil {
		return nil
	}
	return secret.Data[key]
}

var _ = Describe("What the components of a control plane get so that nodes can join", func() {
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

	It("[CP-140] creates the API server's client certificate for kubelets in the Secret "+
		"<name>-apiserver-kubelet-client", func() {
		from := time.Now()
		harness.NewControlPlane(ctx, namespace, "first", "etcd", "10.96.0.0/16")
		kubeletClient := harness.WaitForSecret(ctx, namespace, "first"+kubeletClientSuffix)
		to := time.Now()
		authority, _ := cptest.KeyPairOf(harness.WaitForSecret(ctx, namespace, "first-ca"))

		By("reading the certificate and its key, which keyPairOf checks to match")
		certificate, _ := cptest.KeyPairOf(kubeletClient)
		Expect(certificate.Subject.CommonName).To(Equal("kube-apiserver-kubelet-client"))
		Expect(certificate.Subject.Organization).To(BeEmpty())
		cptest.ExpectValidForTenYears(certificate, from, to)
		Expect(cptest.Verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
	})

	Context("when the Etcd object is ready", func() {
		var (
			e *kubernetesimalv1alpha1.Etcd
			// apiServer and controllerManager are the Pod templates of the two components.
			apiServer, controllerManager *corev1.PodTemplateSpec
		)

		BeforeEach(func() {
			e = cptest.ReadyEtcd(ctx, namespace)
			harness.NewControlPlane(ctx, namespace, "first", e.Name, "10.96.0.0/16")
			apiServer = &cptest.APIServerDeployment(ctx, namespace).Spec.Template
			controllerManager = &componentDeployment(ctx, namespace, "-controller-manager").Spec.Template
		})

		It("[CP-120] [CP-121] lets the API server authenticate bootstrap tokens", func() {
			Expect(cptest.FlagsOf(cptest.APIServerContainer(apiServer))).
				To(HaveKeyWithValue("enable-bootstrap-token-auth", "true"))
		})

		It("[CP-122] runs the bootstrap signer in the controller manager, next to the token cleaner and the "+
			"controllers that run by default", func() {
			flags := cptest.FlagsOf(containerNamed(controllerManager, "kube-controller-manager"))
			Expect(flags).To(HaveKey("controllers"))
			Expect(strings.Split(flags["controllers"], ",")).To(ContainElements("*", "bootstrapsigner", "tokencleaner"))
			Expect(strings.Split(flags["controllers"], ",")).NotTo(ContainElement(HavePrefix("-")),
				"a controller is turned off")
		})

		It("[CP-130] gives the controller manager the certificate and the private key of the cluster authority to "+
			"sign with", func() {
			container := containerNamed(controllerManager, "kube-controller-manager")
			flags := cptest.FlagsOf(container)
			Expect(flags).To(HaveKey("cluster-signing-cert-file"))
			Expect(flags).To(HaveKey("cluster-signing-key-file"))
			Expect(cptest.FileSource(controllerManager, container, flags["cluster-signing-cert-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-ca", Key: corev1.TLSCertKey}))
			Expect(cptest.FileSource(controllerManager, container, flags["cluster-signing-key-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-ca", Key: corev1.TLSPrivateKeyKey}))
			By("checking that no other signer is configured, so that the cluster authority signs for every signer")
			for flag := range flags {
				Expect(flag).NotTo(HavePrefix("cluster-signing-kube"), "--%s is set", flag)
				Expect(flag).NotTo(HavePrefix("cluster-signing-kubelet"), "--%s is set", flag)
				Expect(flag).NotTo(HavePrefix("cluster-signing-legacy"), "--%s is set", flag)
			}
			Expect(flags).NotTo(HaveKey("cluster-signing-duration"))
		})

		It("[CP-133] gives the controller manager the private key of the service accounts", func() {
			container := containerNamed(controllerManager, "kube-controller-manager")
			flags := cptest.FlagsOf(container)
			Expect(flags).To(HaveKey("service-account-private-key-file"))
			Expect(cptest.FileSource(controllerManager, container, flags["service-account-private-key-file"])).
				To(Equal(cptest.ProjectedKey{Secret: "first-sa", Key: corev1.TLSPrivateKeyKey}))
			Expect(flags).To(HaveKeyWithValue("use-service-account-credentials", "true"))
		})

		It("[CP-142] gives the API server the certificate of CP-140 for kubelets, and the internal address of a "+
			"node first", func() {
			container := cptest.APIServerContainer(apiServer)
			flags := cptest.FlagsOf(container)
			Expect(flags).To(HaveKey("kubelet-client-certificate"))
			Expect(flags).To(HaveKey("kubelet-client-key"))
			Expect(cptest.FileSource(apiServer, container, flags["kubelet-client-certificate"])).
				To(Equal(cptest.ProjectedKey{Secret: "first" + kubeletClientSuffix, Key: corev1.TLSCertKey}))
			Expect(cptest.FileSource(apiServer, container, flags["kubelet-client-key"])).
				To(Equal(cptest.ProjectedKey{Secret: "first" + kubeletClientSuffix, Key: corev1.TLSPrivateKeyKey}))
			Expect(flags).To(HaveKeyWithValue("kubelet-preferred-address-types", "InternalIP,ExternalIP,Hostname"))
			Expect(flags).NotTo(HaveKey("kubelet-port"))
		})

		// This test replaces "mounts no private key of an authority into the controller manager or the scheduler",
		// which enforced decision 27 of the plan. The revision of M4 replaces that decision: the controller manager
		// gets the key of the cluster authority and the key of the service accounts (CP-132). The part about the
		// scheduler stays as it was.
		It("[CP-132] gives the controller manager the keys of the cluster authority and of the service accounts, "+
			"the API server the key of the service accounts, and no component any other key of an authority",
			func() {
				var current kubernetesimalv1alpha1.Etcd
				Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
				Expect(current.Status.CAPrivateKeyRef).NotTo(BeNil())
				etcdKey := current.Status.CAPrivateKeyRef.Name + "/" + current.Status.CAPrivateKeyRef.Key

				By("reading the private keys of the authorities and of the service accounts")
				guarded := map[string]crypto.Signer{}
				for _, name := range []string{
					"first-ca/" + corev1.TLSPrivateKeyKey,
					"first-proxy/" + corev1.TLSPrivateKeyKey,
					"first-sa/" + corev1.TLSPrivateKeyKey,
					etcdKey,
				} {
					key := cptest.ParsePrivateKey(secretValue(ctx, namespace, name))
					Expect(key).NotTo(BeNil(), "%s is not a private key", name)
					guarded[name] = key
				}
				// guardedIn returns the names of the guarded keys that a key of a Secret is, by its public key, so
				// that a copy in another Secret counts as well.
				guardedIn := func(secretKey string) []string {
					key := cptest.ParsePrivateKey(secretValue(ctx, namespace, secretKey))
					if key == nil {
						return nil
					}
					var names []string
					for name, g := range guarded {
						if key.Public().(cptest.PublicKey).Equal(g.Public()) {
							names = append(names, name)
						}
					}
					return names
				}

				want := map[string][]string{
					"-apiserver":          {"first-sa/" + corev1.TLSPrivateKeyKey},
					"-controller-manager": {"first-ca/" + corev1.TLSPrivateKeyKey, "first-sa/" + corev1.TLSPrivateKeyKey},
					"-scheduler":          nil,
				}
				for _, c := range cptest.Components {
					deployment := componentDeployment(ctx, namespace, c.Suffix)
					template := &deployment.Spec.Template

					By("collecting the guarded keys that the Pods of " + c.Container + " mount")
					var got []string
					for _, secretKey := range mountedSecretKeys(ctx, namespace, template) {
						got = append(got, guardedIn(secretKey)...)
					}
					if want[c.Suffix] == nil {
						Expect(got).To(BeEmpty(), "first%s mounts private keys of authorities", c.Suffix)
					} else {
						Expect(got).To(ConsistOf(want[c.Suffix]), "first%s", c.Suffix)
					}

					By("checking that no key is in an argument or an environment variable of " + c.Container)
					for _, container := range append(append([]corev1.Container{}, template.Spec.InitContainers...),
						template.Spec.Containers...) {
						for _, arg := range append(append([]string{}, container.Command...), container.Args...) {
							Expect(arg).NotTo(ContainSubstring("PRIVATE KEY"), "first%s", c.Suffix)
						}
						Expect(container.EnvFrom).To(BeEmpty(), "first%s", c.Suffix)
						for _, env := range container.Env {
							Expect(env.Value).NotTo(ContainSubstring("PRIVATE KEY"), "first%s", c.Suffix)
							if env.ValueFrom != nil {
								Expect(env.ValueFrom.SecretKeyRef).To(BeNil(), "first%s: %s", c.Suffix, env.Name)
							}
						}
					}
				}

				By("checking that the scheduler mounts nothing but its kubeconfig, as decision 27 had it")
				scheduler := componentDeployment(ctx, namespace, "-scheduler")
				for _, volume := range scheduler.Spec.Template.Spec.Volumes {
					if volume.Secret != nil {
						Expect(volume.Secret.SecretName).To(Equal("first-scheduler"))
					}
				}

				// The virtual machines of the namespace are those of the members of the Etcd object, since the operator
				// creates none for a control plane. The end-to-end test checks the objects of the workload cluster.
				By("checking that the cloud-init data of no virtual machine holds a guarded key")
				var vmis kubevirtv1.VirtualMachineInstanceList
				Expect(harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))).To(Succeed())
				Expect(vmis.Items).NotTo(BeEmpty(), "the Etcd object has no virtual machine to look at")
				for i := range vmis.Items {
					values := cloudInitOf(ctx, &vmis.Items[i])
					Expect(values).NotTo(BeEmpty(), "the virtual machine %s has no cloud-init data", vmis.Items[i].Name)
					for _, value := range values {
						for _, key := range privateKeysIn(value) {
							for name, g := range guarded {
								Expect(key.Public().(cptest.PublicKey).Equal(g.Public())).To(BeFalse(),
									"the virtual machine %s is given %s", vmis.Items[i].Name, name)
							}
						}
					}
				}
			})
	})
})
