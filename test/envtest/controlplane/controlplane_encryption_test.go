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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the Secret with the encryption keys
// of a new control plane, as far as envtest can show them: CP-210 and CP-211. What the Pod template of the API server
// gives every replica for CP-212 is checked too, without a claim.
//
// No key is ever printed: a failure names the keys of the Secret, the names of the encryption keys, and lengths,
// never the data of the Secret. The tests read config.yaml with their own types, not with the package of the
// operator, so that they check the form that CP-210 gives and not what the operator's parser accepts.

const (
	// encryptionConfigPrefix is the prefix of the name of the Secret of CP-210.
	encryptionConfigPrefix = "encryption-config-"
	// encryptionConfigKey is the one key of the Secret of CP-210.
	encryptionConfigKey = "config.yaml"
	// retiredKeysAnnotation is the annotation of CP-210 that names the retired keys.
	retiredKeysAnnotation = "kubernetesimal.kkohtaka.org/retired-encryption-keys"
	// encryptionServiceCIDR is the range of Services of the control planes of these tests.
	encryptionServiceCIDR = "10.96.0.0/16"
)

// keyNamePattern is the form of the name of an encryption key of CP-211.
var keyNamePattern = regexp.MustCompile(`^([0-9]{14})-([0-9a-f]{16})$`)

// encryptionConfiguration is the part of an EncryptionConfiguration that CP-210 describes.
type encryptionConfiguration struct {
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Resources  []struct {
		Resources []string `json:"resources"`
		Providers []struct {
			Secretbox *struct {
				Keys []struct {
					Name   string `json:"name"`
					Secret string `json:"secret"`
				} `json:"keys"`
			} `json:"secretbox,omitempty"`
			Identity *struct{} `json:"identity,omitempty"`
		} `json:"providers"`
	} `json:"resources"`
}

// encryptionKey is an encryption key as a test sees it. It prints its name only.
type encryptionKey struct {
	name  string
	bytes []byte
}

// String returns the name of the key, so that a failure never prints its bytes.
func (k encryptionKey) String() string { return k.name }

// GoString returns the name of the key, so that a failure never prints its bytes.
func (k encryptionKey) GoString() string { return k.name }

// writeKeyForm is what the tests read from a configuration of the form WriteKey of CP-213.
type writeKeyForm struct {
	// providers are the kinds of the providers for *.*, in their order.
	providers []string
	// keys are the keys of the secretbox provider, in their order.
	keys []encryptionKey
}

// parseEncryptionConfig reads a config.yaml. Its errors never quote the data.
func parseEncryptionConfig(data []byte) (writeKeyForm, error) {
	var config encryptionConfiguration
	if err := yaml.UnmarshalStrict(data, &config); err != nil {
		return writeKeyForm{}, errors.New("config.yaml is not an EncryptionConfiguration of the expected form")
	}
	if config.Kind != "EncryptionConfiguration" || config.APIVersion != "apiserver.config.k8s.io/v1" {
		return writeKeyForm{}, fmt.Errorf("config.yaml is a %s of %s", config.Kind, config.APIVersion)
	}
	if len(config.Resources) != 1 {
		return writeKeyForm{}, fmt.Errorf("config.yaml has %d entries of resources", len(config.Resources))
	}
	if !slices.Equal(config.Resources[0].Resources, []string{"*.*"}) {
		return writeKeyForm{}, fmt.Errorf("config.yaml is for the resources %v", config.Resources[0].Resources)
	}
	var form writeKeyForm
	for _, provider := range config.Resources[0].Providers {
		switch {
		case provider.Secretbox != nil && provider.Identity == nil:
			form.providers = append(form.providers, "secretbox")
			for _, key := range provider.Secretbox.Keys {
				secret, err := base64.StdEncoding.DecodeString(key.Secret)
				if err != nil {
					return writeKeyForm{}, fmt.Errorf("the key %s is not in base64", key.Name)
				}
				form.keys = append(form.keys, encryptionKey{name: key.Name, bytes: secret})
			}
		case provider.Identity != nil && provider.Secretbox == nil:
			form.providers = append(form.providers, "identity")
		default:
			return writeKeyForm{}, errors.New("config.yaml has a provider that is neither secretbox nor identity")
		}
	}
	return form, nil
}

// encryptionSecretOf returns a function that reads the Secret of CP-210 of an Etcd object.
func encryptionSecretOf(ctx context.Context, namespace, etcdName string) func() (*corev1.Secret, error) {
	return func() (*corev1.Secret, error) {
		var secret corev1.Secret
		err := harness.K8sClient.Get(ctx,
			types.NamespacedName{Namespace: namespace, Name: encryptionConfigPrefix + etcdName}, &secret)
		return &secret, err
	}
}

// secretKeysOf returns a function that reads the keys of the data of the Secret of CP-210 of an Etcd object, so that
// a failure never prints its values.
func secretKeysOf(ctx context.Context, namespace, etcdName string) func() ([]string, error) {
	return func() ([]string, error) {
		secret, err := encryptionSecretOf(ctx, namespace, etcdName)()
		if err != nil {
			return nil, err
		}
		return dataKeysOf(secret), nil
	}
}

// secretVersionOf returns a function that reads the resourceVersion of the Secret of CP-210 of an Etcd object.
func secretVersionOf(ctx context.Context, namespace, etcdName string) func() (string, error) {
	return func() (string, error) {
		secret, err := encryptionSecretOf(ctx, namespace, etcdName)()
		if err != nil {
			return "", err
		}
		return secret.ResourceVersion, nil
	}
}

// dataKeysOf returns the keys of the data of a Secret, never its values.
func dataKeysOf(secret *corev1.Secret) []string {
	var keys []string
	for key := range secret.Data {
		keys = append(keys, key)
	}
	for key := range secret.StringData {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// keyOf returns the one encryption key of the Secret of CP-210 in the form WriteKey.
func keyOf(secret *corev1.Secret) encryptionKey {
	form, err := parseEncryptionConfig(secret.Data[encryptionConfigKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, form.providers).To(Equal([]string{"secretbox", "identity"}))
	ExpectWithOffset(1, form.keys).To(HaveLen(1))
	return form.keys[0]
}

var _ = Describe("The encryption keys of a new control plane", func() {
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
		var (
			e      *kubernetesimalv1alpha1.Etcd
			cp     *kubernetesimalv1alpha1.ControlPlane
			before time.Time
		)

		BeforeEach(func() {
			e = cptest.ReadyEtcd(ctx, namespace)
			// The names of the keys hold seconds only.
			before = time.Now().UTC().Truncate(time.Second)
			cp = harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		})

		It("[CP-210] creates the Secret encryption-config-<etcd> of the type Opaque, owned by the Etcd object alone, "+
			"with config.yaml and nothing else, before the first replica", func() {
			By("waiting for the Deployment of the API server, which starts the first replica")
			deployment := cptest.APIServerDeployment(ctx, namespace)

			By("reading the Secret, which exists by then")
			secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
			Expect(err).NotTo(HaveOccurred())
			Expect(secret.CreationTimestamp.Time).NotTo(BeTemporally(">", deployment.CreationTimestamp.Time))
			Expect(secret.Type).To(Equal(corev1.SecretTypeOpaque))
			Expect(dataKeysOf(secret)).To(Equal([]string{encryptionConfigKey}))

			By("checking that its one owner reference names the Etcd object as its controller")
			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			Expect(secret.OwnerReferences).To(HaveLen(1))
			owner := secret.OwnerReferences[0]
			Expect(owner.APIVersion).To(Equal(kubernetesimalv1alpha1.GroupVersion.String()))
			Expect(owner.Kind).To(Equal("Etcd"))
			Expect(owner.Name).To(Equal(current.Name))
			Expect(owner.UID).To(Equal(current.UID))
			Expect(owner.Controller).To(HaveValue(BeTrue()))
			Expect(owner.UID).NotTo(Equal(cp.UID))

			By("checking that it names no retired key")
			Expect(secret.Annotations).NotTo(HaveKey(retiredKeysAnnotation))
		})

		It("[CP-210] [CP-211] writes one secretbox key of 32 bytes, named after its creation time and its "+
			"SHA-256, followed by identity", func() {
			Eventually(secretKeysOf(ctx, namespace, e.Name), harness.Timeout, harness.Interval).
				Should(ContainElement(encryptionConfigKey))
			secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
			Expect(err).NotTo(HaveOccurred())
			after := time.Now().UTC()

			By("reading config.yaml as an EncryptionConfiguration for *.* with secretbox, then identity")
			key := keyOf(secret)

			By("checking the length of the key and its name")
			Expect(key.bytes).To(HaveLen(32), "the key %s", key.name)
			match := keyNamePattern.FindStringSubmatch(key.name)
			Expect(match).NotTo(BeNil(), "the name of the key %s", key.name)
			created, err := time.Parse("20060102150405", match[1])
			Expect(err).NotTo(HaveOccurred())
			Expect(created).To(BeTemporally(">=", before), "the key %s", key.name)
			Expect(created).To(BeTemporally("<=", after), "the key %s", key.name)
			sum := sha256.Sum256(key.bytes)
			Expect(match[2]).To(Equal(hex.EncodeToString(sum[:])[:16]), "the key %s", key.name)
		})

		It("[CP-210] keeps the Secret and its key while the control plane is reconciled again", func() {
			Eventually(secretKeysOf(ctx, namespace, e.Name), harness.Timeout, harness.Interval).
				Should(ContainElement(encryptionConfigKey))
			secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
			Expect(err).NotTo(HaveOccurred())
			key := keyOf(secret)

			By("changing the ControlPlane object, so that it is reconciled again")
			cptest.SetReplicas(ctx, namespace, 2)
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+cptest.APIServerSuffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(2))))

			Consistently(secretVersionOf(ctx, namespace, e.Name), 2*time.Second, harness.Interval).
				Should(Equal(secret.ResourceVersion))
			current, err := encryptionSecretOf(ctx, namespace, e.Name)()
			Expect(err).NotTo(HaveOccurred())
			Expect(keyOf(current).name).To(Equal(key.name))
		})

		// CP-212 is claimed by the end-to-end test, and the reload of a changed configuration by the tests of the step
		// that first changes it. This test only shows what the Pod template gives every replica.
		It("gives every replica the encryption configuration of the Secret, with the automatic reload turned on",
			func() {
				deployment := cptest.APIServerDeployment(ctx, namespace)
				template := &deployment.Spec.Template
				container := cptest.APIServerContainer(template)
				flags := cptest.FlagsOf(container)

				Expect(flags).To(HaveKeyWithValue("encryption-provider-config-automatic-reload", "true"))
				Expect(flags).To(HaveKey("encryption-provider-config"))
				Expect(cptest.FileSource(template, container, flags["encryption-provider-config"])).
					To(Equal(cptest.ProjectedKey{Secret: encryptionConfigPrefix + e.Name, Key: encryptionConfigKey}))
			})

		It("[CP-210] leaves the Secret to the control plane that has the etcd cluster", func() {
			Eventually(secretKeysOf(ctx, namespace, e.Name), harness.Timeout, harness.Interval).
				Should(ContainElement(encryptionConfigKey))
			secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
			Expect(err).NotTo(HaveOccurred())

			By("creating a second control plane on the same Etcd object")
			harness.NewControlPlane(ctx, namespace, "second", e.Name, encryptionServiceCIDR)
			Eventually(cptest.AvailableOf(ctx, namespace, "second"), harness.Timeout, harness.Interval).
				Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))

			By("checking that the Secret is not written again and that the second gets no API server")
			Consistently(secretVersionOf(ctx, namespace, e.Name), 2*time.Second, harness.Interval).
				Should(Equal(secret.ResourceVersion))
			var deployment appsv1.Deployment
			err = harness.K8sClient.Get(ctx,
				types.NamespacedName{Namespace: namespace, Name: "second" + cptest.APIServerSuffix}, &deployment)
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the Deployment of the second API server: %v", err)
		})
	})

	It("[CP-210] creates no Secret while the Etcd object is not ready", func() {
		e, _ := harness.NewEtcdWithModel(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		Eventually(cptest.AvailableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		Consistently(func() (bool, error) {
			return cptest.SecretExists(ctx, namespace, encryptionConfigPrefix+e.Name)
		}, 2*time.Second, harness.Interval).Should(BeFalse())
	})

	It("[CP-211] gives the control planes of two Etcd objects two different keys", func() {
		otherNamespace := harness.NewNamespace(ctx)
		var keys []encryptionKey
		for _, ns := range []string{namespace, otherNamespace} {
			e := cptest.ReadyEtcd(ctx, ns)
			harness.NewControlPlane(ctx, ns, "first", e.Name, encryptionServiceCIDR)
			Eventually(secretKeysOf(ctx, ns, e.Name), harness.Timeout, harness.Interval).
				Should(ContainElement(encryptionConfigKey))
			secret, err := encryptionSecretOf(ctx, ns, e.Name)()
			Expect(err).NotTo(HaveOccurred())
			keys = append(keys, keyOf(secret))
		}
		Expect(keys[0].name).NotTo(Equal(keys[1].name))
		// The bytes are compared without printing them.
		Expect(string(keys[0].bytes) == string(keys[1].bytes)).To(BeFalse(),
			"the keys %s and %s have the same bytes", keys[0].name, keys[1].name)
	})
})
