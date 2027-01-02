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
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about encryption keys that are lost: CP-235
// and the first clause of CP-216 for the check before the first replica and before a key is created, CP-236 and
// CP-237 for a control plane that is held, and the rows KeysMissing and ConfigurationInvalid of CP-240 and CP-241 with
// the event EncryptionStalled of CP-243 for them, CP-238 for a Secret that the user brings back without owner
// references, and CP-239 for the keys of a ControlPlane object that is deleted and created again.

// testKey is an encryption key of CP-211 that a test makes: 32 bytes of one value, named after a time and the
// fingerprint of the bytes.
func testKey(fill byte, created string) encryptionKey {
	raw := bytes.Repeat([]byte{fill}, 32)
	sum := sha256.Sum256(raw)
	return encryptionKey{name: created + "-" + hex.EncodeToString(sum[:])[:16], bytes: raw}
}

// configYAML writes a config.yaml of CP-210: the form WriteKey with identity after the keys, or the form Encrypted
// without it.
func configYAML(identity bool, keys ...encryptionKey) []byte {
	var b strings.Builder
	b.WriteString("kind: EncryptionConfiguration\napiVersion: apiserver.config.k8s.io/v1\nresources:\n")
	b.WriteString("- resources:\n  - '*.*'\n  providers:\n  - secretbox:\n      keys:\n")
	for _, key := range keys {
		fmt.Fprintf(&b, "      - name: %s\n        secret: %s\n", key.name, base64.StdEncoding.EncodeToString(key.bytes))
	}
	if identity {
		b.WriteString("  - identity: {}\n")
	}
	return []byte(b.String())
}

// sealedWith is how a value of the workload cluster begins that the API server wrote with a key of secretbox.
func sealedWith(key string) []byte {
	return []byte("k8s:enc:secretbox:v1:" + key + ":" + "sealed bytes of the test")
}

var _ = Describe("A control plane whose encryption keys are lost", func() {
	var (
		ctx         context.Context
		namespace   string
		etcd        *kubernetesimalv1alpha1.Etcd
		etcdAddress string
		loaded      *loadedConfigs
	)

	const (
		first = "10.0.0.1"
		podA  = "first-apiserver-1-a"

		configMapKey = "/registry/configmaps/default/a"
		secretKey    = "/registry/secrets/default/b"
	)

	// valuesRead counts the requests of a check for a page of the etcd cluster.
	valuesRead := func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) }

	// apiServerDeployment returns a function that reads the Deployment of the API server, or nil when there is none.
	apiServerDeployment := func() func() (*appsv1.Deployment, error) {
		return func() (*appsv1.Deployment, error) {
			var deployment appsv1.Deployment
			err := harness.K8sClient.Get(ctx,
				types.NamespacedName{Namespace: namespace, Name: "first" + cptest.APIServerSuffix}, &deployment)
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return &deployment, err
		}
	}

	// ownedBy returns the owner reference of CP-210 for the Etcd object, as a user writes it by hand.
	ownedBy := func() []metav1.OwnerReference {
		return []metav1.OwnerReference{{
			APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Etcd", Name: etcd.Name, UID: etcd.UID,
			Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
		}}
	}

	// createSecret creates the Secret of CP-210 with a config.yaml and owner references, as a user does.
	createSecret := func(data map[string][]byte, owners []metav1.OwnerReference) {
		secret := corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: encryptionConfigPrefix + etcd.Name, OwnerReferences: owners,
			},
			Type: corev1.SecretTypeOpaque,
			Data: data,
		}
		ExpectWithOffset(1, harness.K8sClient.Create(ctx, &secret)).To(Succeed())
	}

	// deleteSecret deletes the Secret of CP-210 and waits until it is gone.
	deleteSecret := func() {
		secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, harness.K8sClient.Delete(ctx, secret)).To(Succeed())
		EventuallyWithOffset(1, func() bool {
			_, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			return apierrors.IsNotFound(err)
		}, harness.Timeout, harness.Interval).Should(BeTrue())
	}

	// secretIsAbsent checks for a while that no Secret of CP-210 is created.
	secretIsAbsent := func() {
		ConsistentlyWithOffset(1, func() bool {
			_, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			return apierrors.IsNotFound(err)
		}, 5*time.Second, harness.Interval).Should(BeTrue(), "a Secret of the encryption keys was created")
	}

	// stalledEvents returns a function that reads the notes of the events EncryptionStalled.
	stalledEvents := func() func() ([]string, error) {
		return encryptionEvents(ctx, namespace, corev1.EventTypeWarning, "EncryptionStalled")
	}

	// newControlPlane creates the ControlPlane object "first" on the Etcd object.
	newControlPlane := func() {
		harness.NewControlPlane(ctx, namespace, "first", etcd.Name, encryptionServiceCIDR)
	}

	// runningReplica gives the control plane a Deployment of the API server with one listed replica, after the
	// operator created the Secret for an empty etcd cluster, and returns the Secret.
	runningReplica := func() *corev1.Secret {
		newControlPlane()
		cptest.APIServerDeployment(ctx, namespace)
		EventuallyWithOffset(1, secretKeysOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return secret
	}

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		loaded = &loadedConfigs{answers: map[string]string{}}
		harness.APIServers.AnswerLoadedEncryptionConfig(loaded.answer)
		etcd = cptest.ReadyEtcd(ctx, namespace)
		etcdAddress = fmt.Sprintf("%s.%s.svc:2379", etcd.Name, namespace)
	})

	AfterEach(func() {
		harness.APIServers.AnswerLoadedEncryptionConfig(nil)
		harness.ResetFakes()
	})

	It("[CP-216] [CP-235] starts no replica and creates no key before a check of the etcd cluster has ended, "+
		"also across a restart of the operator", func() {
		var mu sync.Mutex
		answering, timingOut := false, false
		harness.EtcdCluster.FailValues(func(address, _ string, _ *tls.Config) error {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case answering || address != etcdAddress:
				return nil
			case timingOut:
				// What the etcd client returns when a read of a page takes longer than its deadline.
				return fmt.Errorf("etcd answers too slowly: %w", context.DeadlineExceeded)
			default:
				return errors.New("etcd does not answer")
			}
		})
		newControlPlane()
		Eventually(valuesRead, harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
		secretIsAbsent()
		Expect(apiServerDeployment()()).To(BeNil(), "the API server was started before a check ended")
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer),
			HaveField("Message", ContainSubstring("checks")),
		))

		By("restarting the operator while etcd does not answer, which stops the check, and having etcd time out")
		mu.Lock()
		timingOut = true
		mu.Unlock()
		readBefore := valuesRead()
		harness.RestartManager()
		Eventually(valuesRead, harness.Timeout, harness.Interval).Should(BeNumerically(">", readBefore))
		secretIsAbsent()
		Expect(apiServerDeployment()()).To(BeNil(), "the API server was started after a restart without a check")

		By("having etcd answer, with plain values only")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, []byte("k8s\x00plain"))
		mu.Lock()
		answering = true
		mu.Unlock()
		Eventually(secretKeysOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		Eventually(apiServerDeployment(), harness.Timeout, harness.Interval).ShouldNot(BeNil())
	})

	It("[CP-235] gives a new control plane on an etcd cluster with plain values only a key in the form WriteKey, "+
		"which stays while the plain values are left", func() {
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, []byte("k8s\x00plain"))
		newControlPlane()
		Eventually(secretKeysOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		Expect(err).NotTo(HaveOccurred())
		key := keyOf(secret)

		cptest.APIServerDeployment(ctx, namespace)
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		loaded.set(first, configHash(secret.Data[encryptionConfigKey]))
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData))
		Consistently(formOf(ctx, namespace, etcd.Name), 5*time.Second, harness.Interval).Should(
			Equal([]string{"secretbox", "identity", "key " + key.name}))
	})

	It("[CP-235] [CP-236] [CP-240] [CP-241] [CP-243] holds a new control plane on an etcd cluster with encrypted "+
		"values and no Secret, and names the key that is missing", func() {
		lost := testKey(0x11, "20261201000000")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(lost.name))
		harness.EtcdCluster.PutValue(etcdAddress, secretKey, []byte("k8s\x00plain"))
		newControlPlane()

		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing),
			HaveField("Message", ContainSubstring(lost.name)),
		))
		secretIsAbsent()
		Expect(apiServerDeployment()()).To(BeNil(), "the API server was started without the key")

		By("recording the event EncryptionStalled once")
		Eventually(stalledEvents(), reportWithin, harness.Interval).Should(ConsistOf(ContainSubstring(lost.name)))
		Consistently(stalledEvents(), 5*time.Second, harness.Interval).Should(HaveLen(1))
	})

	It("[CP-235] [CP-236] holds a new control plane on an etcd cluster with values of another provider", func() {
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, []byte("k8s:enc:aescbc:v1:other:sealed"))
		newControlPlane()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing),
			HaveField("Message", ContainSubstring("another provider")),
		))
		secretIsAbsent()
		Expect(apiServerDeployment()()).To(BeNil())
	})

	It("[CP-236] [CP-240] [CP-241] holds a control plane whose Secret lacks one of the keys that the values need, "+
		"and names that key alone", func() {
		kept := testKey(0x22, "20261215000000")
		lost := testKey(0x33, "20261201000000")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(kept.name))
		harness.EtcdCluster.PutValue(etcdAddress, secretKey, sealedWith(lost.name))
		createSecret(map[string][]byte{encryptionConfigKey: configYAML(false, kept)}, ownedBy())
		newControlPlane()

		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing),
			HaveField("Message", SatisfyAll(ContainSubstring(lost.name), Not(ContainSubstring(kept.name)))),
		))
		Consistently(apiServerDeployment(), 5*time.Second, harness.Interval).Should(BeNil())
		Expect(formOf(ctx, namespace, etcd.Name)()).To(Equal([]string{"secretbox", "key " + kept.name}),
			"the Secret was changed")
	})

	It("[CP-236] [CP-243] holds a control plane whose Secret is deleted under running replicas, and names the key "+
		"that status.encryption names", func() {
		secret := runningReplica()
		key := keyOf(secret)
		loaded.set(first, configHash(secret.Data[encryptionConfigKey]))
		Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(
			HaveField("WriteKey", HaveValue(Equal(key.name))))
		before, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())

		deleteSecret()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing),
			HaveField("Message", ContainSubstring(key.name)),
		))
		secretIsAbsent()
		after, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Generation).To(Equal(before.Generation), "the replicas that run were changed")
		Eventually(stalledEvents(), reportWithin, harness.Interval).Should(HaveLen(1))
	})

	It("[CP-235] [CP-236] holds a control plane whose Secret is deleted under running replicas without a status, "+
		"when the check finds values of its key", func() {
		secret := runningReplica()
		key := keyOf(secret)
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(key.name))
		Expect(encryptionStatusOf(ctx, namespace)()).To(Or(BeNil(), HaveField("WriteKey", BeNil())))

		deleteSecret()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing),
			HaveField("Message", ContainSubstring(key.name)),
		))
		secretIsAbsent()
	})

	It("[CP-235] gives a control plane whose Secret is deleted under running replicas without a status a new key, "+
		"when the check finds plain values only", func() {
		secret := runningReplica()
		old := keyOf(secret)
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, []byte("k8s\x00plain"))
		before, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())

		deleteSecret()
		Eventually(secretKeysOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		created, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		Expect(err).NotTo(HaveOccurred())
		Expect(keyOf(created).name).NotTo(Equal(old.name))
		after, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Generation).To(Equal(before.Generation), "the replicas that run were changed")
	})

	It("[CP-237] [CP-240] [CP-241] [CP-243] holds a control plane whose Secret holds a configuration that cannot be "+
		"used, and says what is wrong without a byte of a key", func() {
		key := testKey(0x44, "20261201000000")
		misnamed := encryptionKey{name: "20261201000000-0000000000000000", bytes: key.bytes}
		createSecret(map[string][]byte{encryptionConfigKey: configYAML(true, misnamed)}, ownedBy())
		newControlPlane()

		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid),
			HaveField("Message", SatisfyAll(
				ContainSubstring(encryptionConfigPrefix+etcd.Name),
				Not(ContainSubstring(base64.StdEncoding.EncodeToString(key.bytes))),
				Not(ContainSubstring(string(key.bytes))),
			)),
		))
		Consistently(apiServerDeployment(), 5*time.Second, harness.Interval).Should(BeNil())
		Eventually(stalledEvents(), reportWithin, harness.Interval).Should(HaveLen(1))
		Consistently(stalledEvents(), 5*time.Second, harness.Interval).Should(HaveLen(1))
		notes, err := stalledEvents()()
		Expect(err).NotTo(HaveOccurred())
		for _, note := range notes {
			Expect(note).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString(key.bytes)))
		}

		By("holding a Secret with a key besides config.yaml as well")
		deleteSecret()
		createSecret(map[string][]byte{
			encryptionConfigKey: configYAML(true, key),
			"extra":             []byte("x"),
		}, ownedBy())
		// Only the new Secret has two keys in its data, so the message shows that the operator has read it.
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid),
			HaveField("Message", ContainSubstring("has 2 keys in its data")),
		))
		Consistently(dataEncryptedOf(ctx, namespace), 5*time.Second, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid))
		Expect(apiServerDeployment()()).To(BeNil())
	})

	It("[CP-240] reports a control plane of an earlier release without a Secret and without status.encryption as "+
		"before, not as KeysMissing", func() {
		secret := runningReplica()
		loaded.set(first, configHash(secret.Data[encryptionConfigKey]))
		// The Secret goes first: while it exists, the operator gives the Deployment its configuration back. Once
		// status.encryption names the write key, the operator holds the control plane without the Secret, and does
		// not create another one while the configuration is taken out.
		By("deleting the Secret, and then taking the encryption configuration out of the Deployment")
		Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(
			HaveField("WriteKey", Not(BeNil())))
		deleteSecret()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))
		Eventually(func() error {
			deployment, err := apiServerDeployment()()
			if err != nil {
				return err
			}
			spec := &deployment.Spec.Template.Spec
			var volumes []corev1.Volume
			for _, volume := range spec.Volumes {
				if volume.Name != "encryption-config" {
					volumes = append(volumes, volume)
				}
			}
			spec.Volumes = volumes
			for i := range spec.Containers {
				var args []string
				for _, arg := range spec.Containers[i].Command {
					if !strings.HasPrefix(arg, "--encryption-provider-config") {
						args = append(args, arg)
					}
				}
				spec.Containers[i].Command = args
				var mounts []corev1.VolumeMount
				for _, mount := range spec.Containers[i].VolumeMounts {
					if mount.Name != "encryption-config" {
						mounts = append(mounts, mount)
					}
				}
				spec.Containers[i].VolumeMounts = mounts
			}
			return harness.K8sClient.Update(ctx, deployment)
		}, harness.Timeout, harness.Interval).Should(Succeed())
		observeDeployment(ctx, namespace)
		By("clearing status.encryption, which an earlier release did not write")
		Eventually(func() error {
			var cp kubernetesimalv1alpha1.ControlPlane
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first"},
				&cp); err != nil {
				return err
			}
			cp.Status.Encryption = nil
			return harness.K8sClient.Status().Update(ctx, &cp)
		}, harness.Timeout, harness.Interval).Should(Succeed())

		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration),
			HaveField("Message", ContainSubstring("without an encryption configuration")),
		))
		Consistently(dataEncryptedOf(ctx, namespace), 5*time.Second, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration))
		secretIsAbsent()
	})

	It("takes a Secret that the user creates again with the owner reference of the Etcd object into use, and "+
		"holds one with the owner reference of another object with NameConflict", func() {
		lost := testKey(0x55, "20261201000000")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(lost.name))
		newControlPlane()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))

		By("creating the Secret from a copy with the owner reference of another object")
		copied := map[string][]byte{encryptionConfigKey: configYAML(false, lost)}
		createSecret(copied, []metav1.OwnerReference{{
			APIVersion: "v1", Kind: "ConfigMap", Name: "someone", UID: types.UID("uid-of-someone"),
		}})
		Eventually(cptest.StatusOf(ctx, namespace, "first"), reportWithin, harness.Interval).Should(
			WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
				return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict)
			}, SatisfyAll(Not(BeNil()), HaveField("Status", metav1.ConditionTrue),
				HaveField("Message", ContainSubstring(encryptionConfigPrefix+etcd.Name)))))
		Consistently(apiServerDeployment(), 5*time.Second, harness.Interval).Should(BeNil())

		By("creating it again with the owner reference of the Etcd object, with its UID")
		deleteSecret()
		createSecret(copied, ownedBy())
		Eventually(apiServerDeployment(), harness.Timeout, harness.Interval).ShouldNot(BeNil())
		Expect(formOf(ctx, namespace, etcd.Name)()).To(Equal([]string{"secretbox", "key " + lost.name}),
			"the Secret of the user was changed")
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).ShouldNot(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))
	})

	It("reports the replicas again as they were once a deleted Secret is brought back with the same contents",
		func() {
			secret := runningReplica()
			hash := configHash(secret.Data[encryptionConfigKey])
			loaded.set(first, hash)
			Eventually(formOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).Should(
				HaveLen(2), "the form did not come to Encrypted")
			encrypted, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			Expect(err).NotTo(HaveOccurred())
			loaded.set(first, configHash(encrypted.Data[encryptionConfigKey]))
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))

			deleteSecret()
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))
			createSecret(encrypted.Data, ownedBy())
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		})

	It("[CP-242] reports the check before the first replica with the number of values that are not written with "+
		"the write key of the Secret", func() {
		kept := testKey(0x71, "20261201000000")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(kept.name))
		harness.EtcdCluster.PutValue(etcdAddress, secretKey, []byte("k8s\x00plain"))
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/secrets/default/c", []byte("k8s\x00plain"))
		createSecret(map[string][]byte{encryptionConfigKey: configYAML(true, kept)}, ownedBy())
		newControlPlane()
		cptest.APIServerDeployment(ctx, namespace)
		// A replica that the Deployment counts and no EndpointSlice lists yet, so that no other check begins.
		listReplicas(ctx, namespace, 1)
		// The values are one written with the write key, and two plain.
		Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			Not(BeNil()),
			HaveField("LastCheckTime", Not(BeNil())),
			HaveField("StaleValues", HaveValue(BeEquivalentTo(2))),
		))
		Consistently(encryptionStatusOf(ctx, namespace), 3*time.Second, harness.Interval).Should(
			HaveField("StaleValues", HaveValue(BeEquivalentTo(2))))
	})

	// nameConflictOf returns a function that reads the condition NameConflict of the ControlPlane object "first".
	nameConflictOf := func() func() (*metav1.Condition, error) {
		return func() (*metav1.Condition, error) {
			status, err := cptest.StatusOf(ctx, namespace, "first")()
			if err != nil || status == nil {
				return nil, err
			}
			return meta.FindStatusCondition(status.Conditions,
				kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict), nil
		}
	}

	// isTakenOver says whether a Secret has the owner reference of CP-210 and nothing else in its owner references.
	isTakenOver := func(secret *corev1.Secret) bool {
		return len(secret.OwnerReferences) == 1 && metav1.IsControlledBy(secret, etcd)
	}

	It("[CP-238] takes over a Secret without owner references that holds every key that the control plane needs "+
		"within one minute, and changes nothing else of it", func() {
		lost := testKey(0x61, "20261201000000")
		other := testKey(0x62, "20261101000000")
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(lost.name))
		newControlPlane()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))

		By("creating the Secret from a copy, without owner references, with the annotation of retired keys")
		config := configYAML(false, lost, other)
		copied := corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: encryptionConfigPrefix + etcd.Name,
				Labels: map[string]string{"backup": "copy"},
				Annotations: map[string]string{
					retiredKeysAnnotation: other.name,
					"note":                "restored from a copy",
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{encryptionConfigKey: config},
		}
		Expect(harness.K8sClient.Create(ctx, &copied)).To(Succeed())

		Eventually(func() (bool, error) {
			secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			if err != nil {
				return false, err
			}
			return isTakenOver(secret), nil
		}, time.Minute, harness.Interval).Should(BeTrue(), "the Secret was not taken over within one minute")
		secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		Expect(err).NotTo(HaveOccurred())
		owner := secret.OwnerReferences[0]
		Expect(owner.UID).To(Equal(etcd.UID))
		Expect(owner.Controller).To(HaveValue(BeTrue()))
		Expect(secret.Annotations).NotTo(HaveKey(retiredKeysAnnotation))
		Expect(secret.Annotations).To(HaveKeyWithValue("note", "restored from a copy"))
		Expect(secret.Labels).To(Equal(map[string]string{"backup": "copy"}))
		Expect(secret.Type).To(Equal(corev1.SecretTypeOpaque))
		Expect(secret.Data).To(Equal(map[string][]byte{encryptionConfigKey: config}))

		By("going on from the form that it holds")
		deployment := cptest.APIServerDeployment(ctx, namespace)
		container := cptest.APIServerContainer(&deployment.Spec.Template)
		Expect(cptest.FileSource(&deployment.Spec.Template, container,
			cptest.FlagsOf(container)["encryption-provider-config"])).To(Equal(
			cptest.ProjectedKey{Secret: encryptionConfigPrefix + etcd.Name, Key: encryptionConfigKey}))
		Consistently(formOf(ctx, namespace, etcd.Name), 3*time.Second, harness.Interval).Should(
			Equal([]string{"secretbox", "key " + lost.name, "key " + other.name}))
		Eventually(nameConflictOf(), reportWithin, harness.Interval).ShouldNot(
			SatisfyAll(Not(BeNil()), HaveField("Status", metav1.ConditionTrue)))
	})

	It("[CP-238] leaves a Secret that the operator does not own and that does not meet every condition as it is, "+
		"with NameConflict", func() {
		lost := testKey(0x63, "20261201000000")
		needed := testKey(0x65, "20261101000000")
		misnamed := encryptionKey{name: "20261201000000-0000000000000000", bytes: lost.bytes}
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(lost.name))
		harness.EtcdCluster.PutValue(etcdAddress, secretKey, sealedWith(needed.name))
		newControlPlane()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))

		for _, tc := range []struct {
			what   string
			data   []byte
			owners []metav1.OwnerReference
		}{
			{what: "a copy that lacks a key that the values need", data: configYAML(false, lost)},
			{what: "a copy with a key whose name is not its fingerprint",
				data: configYAML(false, lost, needed, misnamed)},
			{what: "no configuration", data: []byte("kind: Secret\n")},
			{what: "an owner reference to another object", data: configYAML(false, lost, needed), owners: []metav1.OwnerReference{{
				APIVersion: "v1", Kind: "ConfigMap", Name: "someone", UID: types.UID("uid-of-someone"),
			}}},
		} {
			By("creating the Secret from " + tc.what)
			createSecret(map[string][]byte{encryptionConfigKey: tc.data}, tc.owners)
			Eventually(nameConflictOf(), reportWithin, harness.Interval).Should(SatisfyAll(
				Not(BeNil()), HaveField("Status", metav1.ConditionTrue),
				HaveField("Message", ContainSubstring(encryptionConfigPrefix+etcd.Name))))
			Consistently(func() ([]metav1.OwnerReference, error) {
				secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
				if err != nil {
					return nil, err
				}
				return secret.OwnerReferences, nil
			}, 5*time.Second, harness.Interval).Should(Equal(tc.owners), "the Secret was taken over")
			Expect(apiServerDeployment()()).To(BeNil(), "a replica was started past the Secret")
			deleteSecret()
		}
	})

	It("[CP-238] takes over no Secret while the control plane needs no key, whenever it was created", func() {
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, []byte("k8s\x00plain"))
		planted := testKey(0x64, "20261201000000")
		By("creating a Secret without owner references before the control plane")
		createSecret(map[string][]byte{encryptionConfigKey: configYAML(true, planted)}, nil)
		newControlPlane()
		Eventually(nameConflictOf(), reportWithin, harness.Interval).Should(SatisfyAll(
			Not(BeNil()), HaveField("Status", metav1.ConditionTrue)))
		Consistently(func() (int, error) {
			secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			if err != nil {
				return 0, err
			}
			return len(secret.OwnerReferences), nil
		}, 5*time.Second, harness.Interval).Should(BeZero(), "the Secret was taken over")
		Expect(apiServerDeployment()()).To(BeNil())

		By("creating it again after the control plane")
		deleteSecret()
		createSecret(map[string][]byte{encryptionConfigKey: configYAML(true, planted)}, nil)
		Consistently(func() (int, error) {
			secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			if err != nil {
				return 0, err
			}
			return len(secret.OwnerReferences), nil
		}, 5*time.Second, harness.Interval).Should(BeZero(), "the Secret was taken over")
		Expect(apiServerDeployment()()).To(BeNil())
	})

	It("[CP-238] takes over a Secret brought back with the same contents under running replicas, and reports "+
		"them as they were", func() {
		secret := runningReplica()
		loaded.set(first, configHash(secret.Data[encryptionConfigKey]))
		Eventually(formOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).Should(
			HaveLen(2), "the form did not come to Encrypted")
		encrypted, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		Expect(err).NotTo(HaveOccurred())
		loaded.set(first, configHash(encrypted.Data[encryptionConfigKey]))
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		before, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())

		deleteSecret()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))

		By("creating it again from a copy without owner references")
		createSecret(encrypted.Data, nil)
		Eventually(func() (bool, error) {
			secret, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			if err != nil {
				return false, err
			}
			return isTakenOver(secret), nil
		}, time.Minute, harness.Interval).Should(BeTrue(), "the Secret was not taken over within one minute")
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		after, err := apiServerDeployment()()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Generation).To(Equal(before.Generation), "the replicas that run were changed")
	})

	// deleteControlPlane deletes the ControlPlane object "first" and waits until it is gone.
	deleteControlPlane := func() {
		cptest.DeleteControlPlane(ctx, namespace)
		EventuallyWithOffset(1, cptest.StateOf(ctx, cptest.FirstControlPlane(namespace)), harness.Timeout,
			harness.Interval).Should(Equal(cptest.Absent))
	}

	// encryptedControlPlane runs the control plane "first" to the form Encrypted on an etcd cluster that holds a value
	// written with its key, and returns the Secret and the name of the key.
	encryptedControlPlane := func() (*corev1.Secret, string) {
		secret := runningReplica()
		key := keyOf(secret).name
		loaded.set(first, configHash(secret.Data[encryptionConfigKey]))
		EventuallyWithOffset(1, formOf(ctx, namespace, etcd.Name), harness.Timeout, harness.Interval).Should(
			HaveLen(2), "the form did not come to Encrypted")
		encrypted, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		harness.EtcdCluster.PutValue(etcdAddress, configMapKey, sealedWith(key))
		return encrypted, key
	}

	for _, name := range []string{"first", "second"} {
		It("[CP-239] keeps the Secret when the ControlPlane object is deleted, and a ControlPlane object named "+name+
			" that comes to have the etcd cluster afterwards creates no key and goes on from its form", func() {
			kept, key := encryptedControlPlane()

			By("deleting the ControlPlane object")
			deleteControlPlane()
			current, err := encryptionSecretOf(ctx, namespace, etcd.Name)()
			Expect(err).NotTo(HaveOccurred())
			Expect(current.ResourceVersion).To(Equal(kept.ResourceVersion), "the Secret was changed")
			Expect(current.DeletionTimestamp).To(BeNil(), "the Secret is being deleted")

			By("creating the ControlPlane object " + name)
			harness.NewControlPlane(ctx, namespace, name, etcd.Name, encryptionServiceCIDR)
			var deployment appsv1.Deployment
			Eventually(func() error {
				return harness.K8sClient.Get(ctx,
					types.NamespacedName{Namespace: namespace, Name: name + cptest.APIServerSuffix}, &deployment)
			}, harness.Timeout, harness.Interval).Should(Succeed())
			container := cptest.APIServerContainer(&deployment.Spec.Template)
			Expect(cptest.FileSource(&deployment.Spec.Template, container,
				cptest.FlagsOf(container)["encryption-provider-config"])).To(Equal(
				cptest.ProjectedKey{Secret: encryptionConfigPrefix + etcd.Name, Key: encryptionConfigKey}))
			Consistently(secretVersionOf(ctx, namespace, etcd.Name), 5*time.Second, harness.Interval).Should(
				Equal(kept.ResourceVersion), "a key was created or the Secret was changed")
			Expect(formOf(ctx, namespace, etcd.Name)()).To(Equal([]string{"secretbox", "key " + key}))
			Eventually(func() (string, error) {
				status, err := cptest.StatusOf(ctx, namespace, name)()
				if err != nil || status == nil {
					return "", err
				}
				condition := meta.FindStatusCondition(status.Conditions,
					kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
				if condition == nil {
					return "", nil
				}
				return condition.Reason, nil
			}, reportWithin, harness.Interval).Should(SatisfyAll(Not(BeEmpty()),
				Not(Equal(kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing))))
		})
	}
})
