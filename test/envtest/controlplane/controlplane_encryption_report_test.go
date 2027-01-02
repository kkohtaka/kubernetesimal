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
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about what a new control plane reports of the
// encryption of its data: the rows of CP-240 that it goes through, the messages of CP-241, the fields of CP-242
// without nextRotationTime, the events of CP-243 that are not about lost keys, the rewrite, or a rotation, and CP-244
// to CP-246. They also claim the rest of CP-213, CP-214, and CP-217 for a new control plane: only the forms WriteKey
// and Encrypted, one change between them, and a restart and a change of the replicas in each step. The unit tests of
// controllers/controlplane/encryption_report_test.go claim each row and message on the pure function.

// reportWithin is the bound of CP-240 and CP-244.
const reportWithin = time.Minute

// dataEncryptedOf returns a function that reads the condition DataEncrypted of the ControlPlane object "first", or nil
// while it has none.
func dataEncryptedOf(ctx context.Context, namespace string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		status, err := cptest.StatusOf(ctx, namespace, "first")()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted),
			nil
	}
}

// haveDataEncrypted matches a condition with a status and a reason.
func haveDataEncrypted(status metav1.ConditionStatus, reason string) gomegatypes.GomegaMatcher {
	return And(Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason))
}

// encryptionStatusOf returns a function that reads status.encryption of the ControlPlane object "first".
func encryptionStatusOf(ctx context.Context, namespace string) func() (*kubernetesimalv1alpha1.ControlPlaneEncryptionStatus, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlaneEncryptionStatus, error) {
		status, err := cptest.StatusOf(ctx, namespace, "first")()
		if err != nil {
			return nil, err
		}
		return status.Encryption, nil
	}
}

// encryptionEvents returns a function that reads the notes of the events of a type and a reason that were recorded for
// the ControlPlane object "first", once for each time.
func encryptionEvents(ctx context.Context, namespace, eventType, reason string) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "ControlPlane" || event.Regarding.Name != "first" ||
				event.Type != eventType || event.Reason != reason {
				continue
			}
			count := 1
			if event.Series != nil && int(event.Series.Count) > count {
				count = int(event.Series.Count)
			}
			for range count {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}

// formWatch reads the Secret of CP-210 in the background and records each form that it holds, in their order, so
// that a test can tell that no other form was written and that no change was taken twice (CP-213).
type formWatch struct {
	mu    sync.Mutex
	forms [][]string
	stop  chan struct{}
	done  chan struct{}
}

func watchForms(ctx context.Context, namespace, etcdName string) *formWatch {
	w := &formWatch{stop: make(chan struct{}), done: make(chan struct{})}
	read := formOf(ctx, namespace, etcdName)
	go func() {
		defer GinkgoRecover()
		defer close(w.done)
		for {
			if form, err := read(); err == nil {
				w.mu.Lock()
				if len(w.forms) == 0 || strings.Join(w.forms[len(w.forms)-1], ",") != strings.Join(form, ",") {
					w.forms = append(w.forms, form)
				}
				w.mu.Unlock()
			}
			select {
			case <-w.stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	return w
}

// seen stops the watch and returns the forms that it saw.
func (w *formWatch) seen() [][]string {
	close(w.stop)
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.forms
}

// observeDeployment plays the Deployment controller after a change of spec.replicas of the Deployment of the API
// server: status.observedGeneration follows the generation, and the replicas that status counts stay as they are.
func observeDeployment(ctx context.Context, namespace string) {
	EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(ctx,
			types.NamespacedName{Namespace: namespace, Name: "first" + cptest.APIServerSuffix}, &deployment); err != nil {
			return err
		}
		deployment.Status.ObservedGeneration = deployment.Generation
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

var _ = Describe("The condition DataEncrypted and status.encryption of a new control plane", func() {
	var (
		ctx          context.Context
		namespace    string
		etcdName     string
		etcdAddress  string
		writeKey     string
		writeKeyRaw  []byte
		hash         string
		loaded       *loadedConfigs
		writeKeyForm []string
		encrypted    []string
	)

	const (
		first  = "10.0.0.1"
		second = "10.0.0.2"
		third  = "10.0.0.3"

		podA = "first-apiserver-1-a"
		podB = "first-apiserver-1-b"
		podC = "first-apiserver-1-c"

		plainKey = "/registry/configmaps/default/plain"
	)

	writtenWith := func(key string) []byte {
		return []byte("k8s:enc:secretbox:v1:" + key + ":" + "sealed bytes of the test")
	}

	// newControlPlane creates a ready Etcd object and the ControlPlane object "first", and waits for the Secret of
	// CP-210.
	newControlPlane := func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		etcdName = e.Name
		etcdAddress = fmt.Sprintf("%s.%s.svc:2379", e.Name, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		cptest.APIServerDeployment(ctx, namespace)
		Eventually(secretKeysOf(ctx, namespace, e.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
		Expect(err).NotTo(HaveOccurred())
		key := keyOf(secret)
		writeKey = key.name
		writeKeyRaw = key.bytes
		hash = configHash(secret.Data[encryptionConfigKey])
		writeKeyForm = []string{"secretbox", "identity", "key " + writeKey}
		encrypted = []string{"secretbox", "key " + writeKey}
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/a", writtenWith(writeKey))
	}

	// encryptedHash returns the hash of the configuration of the Secret once it has the form Encrypted.
	encryptedHash := func() string {
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
		secret, err := encryptionSecretOf(ctx, namespace, etcdName)()
		Expect(err).NotTo(HaveOccurred())
		return configHash(secret.Data[encryptionConfigKey])
	}

	// expectNoKeyIn fails when the condition, status.encryption, or an event of the ControlPlane object holds the key.
	expectNoKeyIn := func() {
		status, err := cptest.StatusOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		var events eventsv1.EventList
		Expect(harness.K8sClient.List(ctx, &events, client.InNamespace(namespace))).To(Succeed())
		texts := []string{}
		for _, c := range status.Conditions {
			texts = append(texts, c.Message)
		}
		encryption, err := json.Marshal(status.Encryption)
		Expect(err).NotTo(HaveOccurred())
		texts = append(texts, string(encryption))
		for _, event := range events.Items {
			texts = append(texts, event.Note)
		}
		for _, text := range texts {
			Expect(text).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString(writeKeyRaw)))
			Expect(text).NotTo(ContainSubstring(string(writeKeyRaw)))
		}
	}

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		loaded = &loadedConfigs{answers: map[string]string{}}
		harness.APIServers.AnswerLoadedEncryptionConfig(loaded.answer)
	})

	AfterEach(func() {
		harness.APIServers.AnswerLoadedEncryptionConfig(nil)
		harness.ResetFakes()
	})

	It("[CP-240] is False with the reason WaitingForAPIServer within one minute after the ControlPlane object is "+
		"created, while the Etcd object is not ready", func() {
		e, _ := harness.NewEtcdWithModel(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer))
		Consistently(dataEncryptedOf(ctx, namespace), 3*time.Second, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer))
	})

	It("[CP-240] is False with the reason WaitingForAPIServer for a ControlPlane object while another one has the "+
		"etcd cluster", func() {
		newControlPlane()
		harness.NewControlPlane(ctx, namespace, "second", etcdName, encryptionServiceCIDR)
		Eventually(func() (*metav1.Condition, error) {
			status, err := cptest.StatusOf(ctx, namespace, "second")()
			if err != nil {
				return nil, err
			}
			return meta.FindStatusCondition(status.Conditions,
				kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted), nil
		}, reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer))
	})

	It("[CP-240] is False with the reason Deleting once deletion of the ControlPlane object has been requested",
		func() {
			newControlPlane()
			cptest.SetFinalizer(ctx, cptest.FirstControlPlane(namespace), true)
			cptest.DeleteControlPlane(ctx, namespace)
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
			cptest.SetFinalizer(ctx, cptest.FirstControlPlane(namespace), false)
		})

	It("[CP-213] [CP-240] [CP-241] [CP-242] [CP-243] [CP-244] goes from WaitingForAPIServer through "+
		"LoadingConfiguration and RewritingPlainData to Encrypted, with status.encryption, one event, and no key",
		func() {
			newControlPlane()
			forms := watchForms(ctx, namespace, etcdName)

			By("having no replica yet")
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer))

			By("having a replica that has loaded WriteKey and one that has not")
			harness.EtcdCluster.PutValue(etcdAddress, plainKey, []byte("k8s\x00plain"))
			listReplicas(ctx, namespace, 2,
				stepReplica{pod: podA, address: first}, stepReplica{pod: podB, address: second})
			loaded.set(first, hash)
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration),
				HaveField("Message", SatisfyAll(ContainSubstring("WriteKey"), ContainSubstring(podB),
					Not(ContainSubstring(podA)))),
			))
			Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				Not(BeNil()),
				HaveField("PlainDataServed", HaveValue(BeTrue())),
				HaveField("KeysInUse", Equal([]string{writeKey})),
			))

			By("having every replica load WriteKey while etcd holds a plain value")
			loaded.set(second, hash)
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData),
				HaveField("Message", ContainSubstring("checks")),
			))
			Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				Not(BeNil()),
				HaveField("WriteKey", HaveValue(Equal(writeKey))),
				HaveField("ReadKeys", BeEmpty()),
				HaveField("PlainDataServed", HaveValue(BeTrue())),
				HaveField("LastCheckTime", Not(BeNil())),
				HaveField("StaleValues", HaveValue(BeEquivalentTo(1))),
			))

			By("removing the plain value, which the check of ten minutes later does not find")
			harness.EtcdCluster.DeleteValue(etcdAddress, plainKey)
			harness.Clock.MoveTo(time.Now().Add(11 * time.Minute))
			encryptedConfig := encryptedHash()
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration),
				HaveField("Message", SatisfyAll(ContainSubstring("Encrypted"), ContainSubstring(podA),
					ContainSubstring(podB))),
			))

			By("having every replica load Encrypted")
			loaded.set(first, encryptedConfig)
			loaded.set(second, encryptedConfig)
			Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
				haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
			Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
				Not(BeNil()),
				HaveField("WriteKey", HaveValue(Equal(writeKey))),
				HaveField("ReadKeys", BeEmpty()),
				HaveField("KeysInUse", Equal([]string{writeKey})),
				HaveField("PlainDataServed", HaveValue(BeFalse())),
				HaveField("LastCheckTime", Not(BeNil())),
				HaveField("StaleValues", HaveValue(BeEquivalentTo(0))),
				HaveField("NextRotationTime", BeNil()),
			))
			Eventually(encryptionEvents(ctx, namespace, corev1.EventTypeNormal, "DataEncrypted"), reportWithin,
				harness.Interval).Should(HaveLen(1))
			Consistently(encryptionEvents(ctx, namespace, corev1.EventTypeNormal, "DataEncrypted"), 3*time.Second,
				harness.Interval).Should(HaveLen(1))

			By("having seen no form but WriteKey and then Encrypted, and no key anywhere")
			Expect(forms.seen()).To(Equal([][]string{writeKeyForm, encrypted}))
			expectNoKeyIn()
		})

	It("[CP-243] records the event EncryptionStalled once when a change has waited for the same replica for five "+
		"minutes", func() {
		newControlPlane()
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: podA, address: first}, stepReplica{pod: podB, address: second})
		loaded.set(first, hash)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration))
		stalled := encryptionEvents(ctx, namespace, corev1.EventTypeWarning, "EncryptionStalled")
		Consistently(stalled, 3*time.Second, harness.Interval).Should(BeEmpty())

		harness.Clock.MoveTo(time.Now().Add(6 * time.Minute))
		Eventually(stalled, reportWithin, harness.Interval).Should(ConsistOf(
			SatisfyAll(ContainSubstring(podB), ContainSubstring("WriteKey"), Not(ContainSubstring(podA)))))
		harness.Clock.MoveTo(time.Now().Add(12 * time.Minute))
		Consistently(stalled, 3*time.Second, harness.Interval).Should(HaveLen(1))
		expectNoKeyIn()
	})

	It("[CP-240] [CP-241] is True with the reason RewritingOldKeys while the form Encrypted has had no check that "+
		"passed, and Encrypted once one passes", func() {
		By("creating the Secret in the form Encrypted before the control plane, as the owner reference says")
		e := cptest.ReadyEtcd(ctx, namespace)
		etcdName = e.Name
		etcdAddress = fmt.Sprintf("%s.%s.svc:2379", e.Name, namespace)
		key, err := encryptionconfig.NewKey(rand.Reader, time.Now())
		Expect(err).NotTo(HaveOccurred())
		config, err := encryptionconfig.Encrypted(key)
		Expect(err).NotTo(HaveOccurred())
		data, err := config.Marshal()
		Expect(err).NotTo(HaveOccurred())
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: "encryption-config-" + e.Name,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Etcd", Name: e.Name, UID: e.UID,
					Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
				}},
			},
			Data: map[string][]byte{encryptionConfigKey: data},
		}
		Expect(harness.K8sClient.Create(ctx, secret)).To(Succeed())
		// A plain value is not written with the write key, and needs no key that the Secret lacks (CP-236).
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/old", []byte("k8s\x00plain"))
		harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		cptest.APIServerDeployment(ctx, namespace)
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		loaded.set(first, configHash(data))

		By("finding a value that was not written with the write key")
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys),
			HaveField("Message", ContainSubstring("checks")),
		))
		Eventually(encryptionStatusOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			Not(BeNil()),
			HaveField("WriteKey", HaveValue(Equal(key.Name()))),
			HaveField("PlainDataServed", HaveValue(BeFalse())),
			HaveField("StaleValues", HaveValue(BeEquivalentTo(1))),
		))

		By("removing that value, which the check of ten minutes later does not find")
		harness.EtcdCluster.DeleteValue(etcdAddress, "/registry/configmaps/default/old")
		harness.Clock.MoveTo(time.Now().Add(11 * time.Minute))
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		Eventually(encryptionEvents(ctx, namespace, corev1.EventTypeNormal, "DataEncrypted"), reportWithin,
			harness.Interval).Should(HaveLen(1))
		Expect(formOf(ctx, namespace, etcdName)()).To(Equal([]string{"secretbox", "key " + key.Name()}))
	})

	It("[CP-214] holds the change back while replicas load WriteKey one after the other", func() {
		newControlPlane()
		listReplicas(ctx, namespace, 3, stepReplica{pod: podA, address: first},
			stepReplica{pod: podB, address: second}, stepReplica{pod: podC, address: third})
		for _, address := range []string{first, second} {
			loaded.set(address, hash)
			Consistently(formOf(ctx, namespace, etcdName), 3*time.Second, harness.Interval).Should(Equal(writeKeyForm))
		}
		loaded.set(third, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-217] [CP-245] goes on through a restart and a change of the replicas in every step, while Available, "+
		"status.readyReplicas, and spec.replicas are as the other requirements say", func() {
		newControlPlane()
		forms := watchForms(ctx, namespace, etcdName)
		for _, c := range cptest.Components {
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 1)
		}
		cptest.Answer(ctx, namespace)

		// others checks what CP-245 says in a step, and changes spec.replicas, which the Deployments follow.
		replicas := int32(1)
		others := func() {
			Eventually(cptest.StatusOf(ctx, namespace, "first"), reportWithin, harness.Interval).Should(SatisfyAll(
				cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
				HaveField("ReadyReplicas", BeNumerically(">=", int32(1))),
			))
			replicas++
			cptest.SetReplicas(ctx, namespace, replicas)
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+cptest.APIServerSuffix), harness.Timeout,
				harness.Interval).Should(HaveValue(Equal(replicas)))
			observeDeployment(ctx, namespace)
		}

		By("LoadingConfiguration: a replica that has not loaded WriteKey, a restart, and its removal")
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: podA, address: first}, stepReplica{pod: podB, address: second})
		loaded.set(first, hash)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration))
		others()
		harness.RestartManager()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration))

		By("RewritingPlainData: a plain value, a restart, and a replica that is replaced")
		harness.EtcdCluster.PutValue(etcdAddress, plainKey, []byte("k8s\x00plain"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData))
		others()
		harness.RestartManager()
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData))
		loaded.unset(first)
		loaded.set(third, hash)
		listReplicas(ctx, namespace, 1, stepReplica{pod: podC, address: third})
		Consistently(formOf(ctx, namespace, etcdName), 3*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		By("Encrypted: no plain value, a restart, and a replica that is replaced")
		harness.EtcdCluster.DeleteValue(etcdAddress, plainKey)
		harness.Clock.MoveTo(time.Now().Add(11 * time.Minute))
		encryptedConfig := encryptedHash()
		loaded.set(third, encryptedConfig)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		others()
		harness.RestartManager()
		Consistently(dataEncryptedOf(ctx, namespace), 3*time.Second, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration))
		loaded.set(first, encryptedConfig)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		Consistently(encryptionEvents(ctx, namespace, corev1.EventTypeNormal, "DataEncrypted"), 3*time.Second,
			harness.Interval).Should(HaveLen(1))
		Expect(forms.seen()).To(Equal([][]string{writeKeyForm, encrypted}))
	})

	It("[CP-246] reads no value of the etcd cluster of an Etcd object that no ControlPlane object names", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		address := fmt.Sprintf("%s.%s.svc:2379", e.Name, namespace)
		harness.EtcdCluster.PutValue(address, "/registry/configmaps/default/a", []byte("k8s\x00plain"))
		Consistently(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, address)) },
			5*time.Second, harness.Interval).Should(BeZero())
		exists, err := cptest.SecretExists(ctx, namespace, "encryption-config-"+e.Name)
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeFalse())
	})

	// callsToFirst returns the requests of this test for the configuration that the replica at the address first has
	// loaded. The control planes of the other tests list their replicas at the same addresses and go on being
	// reconciled, so the requests are told apart by the name of the server, which holds the namespace.
	callsToFirst := func() []harness.APIServerCall {
		var calls []harness.APIServerCall
		for _, call := range harness.APIServers.CallsTo(harness.APIServerMethodLoadedEncryptionConfig,
			first+":6443") {
			if call.TLSConfig != nil && strings.Contains(call.TLSConfig.ServerName, "."+namespace+".") {
				calls = append(calls, call)
			}
		}
		return calls
	}
	// askedFirst counts the requests of callsToFirst.
	askedFirst := func() int { return len(callsToFirst()) }

	It("[CP-244] asks no replica again while the condition is Encrypted and nothing changes, and counts a replica "+
		"that is added within one minute, also after a restart", func() {
		newControlPlane()
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		loaded.set(first, hash)
		encryptedConfig := encryptedHash()
		loaded.set(first, encryptedConfig)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))

		By("making no request over several passes of the reconciler, every ten seconds")
		asked := askedFirst()
		Consistently(askedFirst, 35*time.Second, harness.Interval).Should(Equal(asked))

		By("asking the replica once after a restart of the operator, and then no more")
		harness.RestartManager()
		Eventually(askedFirst, reportWithin, harness.Interval).Should(BeNumerically(">", asked))
		asked = askedFirst()
		Consistently(askedFirst, 25*time.Second, harness.Interval).Should(Equal(asked))
		Expect(dataEncryptedOf(ctx, namespace)()).To(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))

		By("counting a replica that is added, first as one that has not loaded the configuration")
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: podA, address: first}, stepReplica{pod: podB, address: second})
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(SatisfyAll(
			haveDataEncrypted(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration),
			HaveField("Message", SatisfyAll(ContainSubstring(podB), Not(ContainSubstring(podA)))),
		))
		loaded.set(second, encryptedConfig)
		Eventually(dataEncryptedOf(ctx, namespace), reportWithin, harness.Interval).Should(
			haveDataEncrypted(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted))
		Expect(askedFirst()).To(Equal(asked), "the replica that had loaded the configuration was asked again")
	})

	It("asks a replica that has not loaded the configuration at most every 15 seconds", func() {
		newControlPlane()
		listReplicas(ctx, namespace, 1, stepReplica{pod: podA, address: first})
		Eventually(askedFirst, reportWithin, harness.Interval).Should(BeNumerically(">", 0))
		time.Sleep(50 * time.Second)

		calls := callsToFirst()
		Expect(len(calls)).To(BeNumerically(">=", 3), "the replica was not asked again while it had not loaded it")
		for i := 1; i < len(calls); i++ {
			Expect(calls[i].At.Sub(calls[i-1].At)).To(BeNumerically(">=", 15*time.Second-100*time.Millisecond),
				"request %d came %v after the one before", i, calls[i].At.Sub(calls[i-1].At))
		}
	})
})
