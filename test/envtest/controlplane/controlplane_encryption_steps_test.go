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
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the change of the encryption
// configuration of a new control plane from the form WriteKey to the form Encrypted: CP-213 and CP-214 for that
// change, CP-217 for a restart of the operator and a replica that is added during it, CP-220 for the etcd cluster that
// a check reads and how, CP-224, CP-216 for a ControlPlane object that is created again under the name of a deleted
// one, and CP-246 for a check that runs when its ControlPlane object is deleted. The rewrite, the other changes of the
// table, and what the status and the condition say come with later steps.
//
// envtest runs no API server, so the tests list the replicas in an EndpointSlice of the Service <name>-apiserver, as
// the management cluster would, set status.replicas of the Deployment, tell the fake API servers which configuration
// each replica has loaded, and put the values of the etcd cluster into the fake etcd client.

// stepReplica is a Pod of the API server as the EndpointSlice of the test lists it.
type stepReplica struct {
	pod, address string
	terminating  bool
}

// loadedConfigs is what the fake API servers answer for each address: a hash, or an error for one that does not
// answer. An address that it does not name does not answer.
type loadedConfigs struct {
	mu      sync.Mutex
	answers map[string]string
}

func (l *loadedConfigs) set(address, hash string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.answers[address+":6443"] = hash
}

func (l *loadedConfigs) unset(address string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.answers, address+":6443")
}

func (l *loadedConfigs) answer(address string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	hash, ok := l.answers[address]
	if !ok {
		return "", errors.New("no answer")
	}
	return hash, nil
}

// configHash is the hash that a replica reports for a configuration: the SHA-256 of config.yaml.
func configHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// listReplicas writes the EndpointSlice of the Service first-apiserver with the replicas, and status.replicas of
// the Deployment.
func listReplicas(ctx context.Context, namespace string, statusReplicas int32, replicas ...stepReplica) {
	slice := discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      "first" + cptest.APIServerSuffix + "-test",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "first" + cptest.APIServerSuffix},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	for _, replica := range replicas {
		slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{
			Addresses: []string{replica.address},
			Conditions: discoveryv1.EndpointConditions{
				Ready:       ptr.To(!replica.terminating),
				Terminating: ptr.To(replica.terminating),
			},
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: namespace, Name: replica.pod},
		})
	}
	EventuallyWithOffset(1, func() error {
		var current discoveryv1.EndpointSlice
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&slice), &current)
		if err != nil {
			return harness.K8sClient.Create(ctx, slice.DeepCopy())
		}
		current.Endpoints = slice.Endpoints
		return harness.K8sClient.Update(ctx, &current)
	}, harness.Timeout, harness.Interval).Should(Succeed())

	EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(ctx,
			types.NamespacedName{Namespace: namespace, Name: "first" + cptest.APIServerSuffix}, &deployment); err != nil {
			return err
		}
		deployment.Status = appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           statusReplicas,
			UpdatedReplicas:    statusReplicas,
			ReadyReplicas:      statusReplicas,
			AvailableReplicas:  statusReplicas,
		}
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// formOf returns a function that reads the providers of the Secret of CP-210 and the names of its keys, never the keys.
func formOf(ctx context.Context, namespace, etcdName string) func() ([]string, error) {
	return func() ([]string, error) {
		secret, err := encryptionSecretOf(ctx, namespace, etcdName)()
		if err != nil {
			return nil, err
		}
		form, err := parseEncryptionConfig(secret.Data[encryptionConfigKey])
		if err != nil {
			return nil, err
		}
		described := append([]string{}, form.providers...)
		for _, key := range form.keys {
			described = append(described, "key "+key.name)
		}
		return described, nil
	}
}

var _ = Describe("The change of the encryption configuration of a new control plane to the form Encrypted", func() {
	var (
		ctx          context.Context
		namespace    string
		etcdName     string
		etcdAddress  string
		writeKey     string
		hash         string
		loaded       *loadedConfigs
		writeKeyForm []string
		encrypted    []string
	)

	const (
		first  = "10.0.0.1"
		second = "10.0.0.2"
	)

	writtenWith := func(key string) []byte {
		return []byte("k8s:enc:secretbox:v1:" + key + ":" + "sealed bytes of the test")
	}

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		loaded = &loadedConfigs{answers: map[string]string{}}
		harness.APIServers.AnswerLoadedEncryptionConfig(loaded.answer)

		e := cptest.ReadyEtcd(ctx, namespace)
		etcdName = e.Name
		etcdAddress = fmt.Sprintf("%s.%s.svc:2379", e.Name, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, encryptionServiceCIDR)
		cptest.APIServerDeployment(ctx, namespace)
		Eventually(secretKeysOf(ctx, namespace, e.Name), harness.Timeout, harness.Interval).
			Should(ContainElement(encryptionConfigKey))
		secret, err := encryptionSecretOf(ctx, namespace, e.Name)()
		Expect(err).NotTo(HaveOccurred())
		writeKey = keyOf(secret).name
		hash = configHash(secret.Data[encryptionConfigKey])
		writeKeyForm = []string{"secretbox", "identity", "key " + writeKey}
		encrypted = []string{"secretbox", "key " + writeKey}

		By("putting values of the workload cluster into etcd, all written with the write key")
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/a", writtenWith(writeKey))
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/secrets/kube-system/b", writtenWith(writeKey))
		// What the API server keeps that is no object is plain, and is no value of the workload cluster.
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/masterleases/"+first, []byte("plain"))
	})

	AfterEach(func() {
		harness.APIServers.AnswerLoadedEncryptionConfig(nil)
		harness.ResetFakes()
	})

	It("[CP-213] [CP-224] changes the form WriteKey to Encrypted with the same key once every replica has loaded "+
		"WriteKey and a check that began after that found no plain value", func() {
		By("keeping the form while no replica reports the configuration")
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: "first-apiserver-1-a", address: first},
			stepReplica{pod: "first-apiserver-1-b", address: second})
		Consistently(formOf(ctx, namespace, etcdName), 3*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		By("having every replica report the configuration of the Secret")
		since := time.Now()
		loaded.set(first, hash)
		loaded.set(second, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))

		By("checking that etcd was read only after every replica had loaded WriteKey")
		calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)
		Expect(calls).NotTo(BeEmpty())
		for _, call := range calls {
			Expect(call.At).To(BeTemporally(">=", since))
		}

		By("keeping the form Encrypted")
		Consistently(formOf(ctx, namespace, etcdName), 3*time.Second, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-214] holds the change back while a replica reports another configuration", func() {
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: "first-apiserver-1-a", address: first},
			stepReplica{pod: "first-apiserver-1-b", address: second})
		loaded.set(first, hash)
		loaded.set(second, configHash([]byte("another configuration")))
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		loaded.set(second, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-214] holds the change back while a replica does not answer", func() {
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: "first-apiserver-1-a", address: first},
			stepReplica{pod: "first-apiserver-1-b", address: second})
		loaded.set(first, hash)
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))
		Expect(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)).To(BeEmpty())

		loaded.set(second, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-214] holds the change back while a stopping replica has not loaded the configuration, until it is gone",
		func() {
			listReplicas(ctx, namespace, 1,
				stepReplica{pod: "first-apiserver-1-a", address: first},
				stepReplica{pod: "first-apiserver-0-b", address: second, terminating: true})
			loaded.set(first, hash)
			Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).
				Should(Equal(writeKeyForm))

			By("removing the stopping replica from the EndpointSlice")
			loaded.unset(second)
			listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
			Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
		})

	It("[CP-214] holds the change back while the Deployment counts a replica that no EndpointSlice lists yet", func() {
		listReplicas(ctx, namespace, 2, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		loaded.set(second, hash)
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: "first-apiserver-1-a", address: first},
			stepReplica{pod: "first-apiserver-1-b", address: second})
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-224] keeps identity while a check finds a plain value", func() {
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/plain", []byte("k8s\x00plain"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))
	})

	It("[CP-220] [CP-224] keeps identity while a check finds a value written with another key", func() {
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/old",
			writtenWith("20200101000000-0123456789abcdef"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))
	})

	It("[CP-220] reads etcd through the cluster Service of the Etcd object, with the certificate of CP-015", func() {
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))

		etcdClient := harness.WaitForSecret(ctx, namespace, "first"+cptest.EtcdClientSuffix)
		want, _ := cptest.KeyPairOf(etcdClient)
		calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)
		Expect(calls).NotTo(BeEmpty())
		for _, call := range calls {
			Expect(call.TLSConfig).NotTo(BeNil())
			Expect(call.TLSConfig.Certificates).To(HaveLen(1))
			presented, err := x509.ParseCertificate(call.TLSConfig.Certificates[0].Certificate[0])
			Expect(err).NotTo(HaveOccurred())
			Expect(presented.Equal(want)).To(BeTrue(), "the check presented %s", presented.Subject)
			Expect(call.TLSConfig.RootCAs).NotTo(BeNil())
		}
	})

	It("[CP-217] goes on from the form of the Secret after the operator restarts", func() {
		By("holding the step back with a plain value")
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/plain", []byte("k8s\x00plain"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
		Consistently(formOf(ctx, namespace, etcdName), 3*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		By("restarting the operator once the value is gone, which checks again")
		harness.EtcdCluster.DeleteValue(etcdAddress, "/registry/configmaps/default/plain")
		harness.RestartManager()
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-217] waits for a replica that is added during the step", func() {
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/plain", []byte("k8s\x00plain"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))

		By("adding a replica that has not loaded the configuration, and restarting so that a check is due")
		listReplicas(ctx, namespace, 2,
			stepReplica{pod: "first-apiserver-1-a", address: first},
			stepReplica{pod: "first-apiserver-1-b", address: second})
		harness.EtcdCluster.DeleteValue(etcdAddress, "/registry/configmaps/default/plain")
		harness.RestartManager()
		Consistently(formOf(ctx, namespace, etcdName), 5*time.Second, harness.Interval).Should(Equal(writeKeyForm))

		loaded.set(second, hash)
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-224] counts only a check that began after every replica had loaded WriteKey, also without a restart",
		func() {
			By("holding the first page of a check back while one replica has loaded the configuration")
			var mu sync.Mutex
			held := true
			harness.EtcdCluster.FailValues(func(address, _ string, _ *tls.Config) error {
				mu.Lock()
				defer mu.Unlock()
				if held && address == etcdAddress {
					return errors.New("etcd does not answer")
				}
				return nil
			})
			listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
			loaded.set(first, hash)
			Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
				harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))

			By("adding a replica that has not loaded the configuration, and letting the check pass")
			listReplicas(ctx, namespace, 2,
				stepReplica{pod: "first-apiserver-1-a", address: first},
				stepReplica{pod: "first-apiserver-1-b", address: second})
			mu.Lock()
			held = false
			mu.Unlock()
			// The check asks for the page again ten seconds after it failed, and then passes.
			Consistently(formOf(ctx, namespace, etcdName), 15*time.Second, harness.Interval).
				Should(Equal(writeKeyForm))

			By("having the added replica load the configuration")
			since := time.Now()
			loaded.set(second, hash)
			Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
			var after []harness.EtcdCall
			for _, call := range harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress) {
				if !call.At.Before(since) {
					after = append(after, call)
				}
			}
			Expect(after).NotTo(BeEmpty(), "the form was changed on a check that began before every replica had "+
				"loaded the configuration")
		})

	It("[CP-220] [CP-224] checks again ten minutes after a check that did not pass", func() {
		harness.EtcdCluster.PutValue(etcdAddress, "/registry/configmaps/default/plain", []byte("k8s\x00plain"))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))

		By("removing the plain value, which no check sees before ten minutes have passed")
		harness.EtcdCluster.DeleteValue(etcdAddress, "/registry/configmaps/default/plain")
		// The check of three values ends within a second.
		time.Sleep(time.Second)
		calls := len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress))
		Consistently(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			15*time.Second, harness.Interval).Should(Equal(calls))
		Expect(formOf(ctx, namespace, etcdName)()).To(Equal(writeKeyForm))

		By("moving the clock of the operator ten minutes on")
		harness.Clock.MoveTo(time.Now().Add(10 * time.Minute))
		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})

	It("[CP-246] reads the etcd cluster no more once the ControlPlane object is deleted during a check", func() {
		harness.EtcdCluster.FailValues(func(address, _ string, _ *tls.Config) error {
			if address == etcdAddress {
				return errors.New("etcd does not answer")
			}
			return nil
		})
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))

		cptest.DeleteControlPlane(ctx, namespace)
		Eventually(cptest.StateOf(ctx, cptest.FirstControlPlane(namespace)), harness.Timeout, harness.Interval).
			Should(Equal(cptest.Absent))

		By("checking that no page is asked for again, which a check does ten seconds after a failed page")
		calls := len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress))
		Consistently(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			15*time.Second, harness.Interval).Should(Equal(calls))
	})

	It("[CP-216] brings a ControlPlane object created again under the same name to the form Encrypted, although "+
		"the check of the deleted one was held up", func() {
		By("holding the check of the first ControlPlane object up: etcd refuses its client certificate")
		old := harness.WaitForSecret(ctx, namespace, "first"+cptest.EtcdClientSuffix)
		oldCertificate, _ := cptest.KeyPairOf(old)
		// An etcd cluster that no longer accepts the certificate, as one created again under the same name would not.
		harness.EtcdCluster.FailValues(func(address, _ string, tlsConfig *tls.Config) error {
			if address != etcdAddress || tlsConfig == nil || len(tlsConfig.Certificates) == 0 {
				return nil
			}
			presented, err := x509.ParseCertificate(tlsConfig.Certificates[0].Certificate[0])
			if err != nil || presented.Equal(oldCertificate) {
				return errors.New("the client certificate is not accepted")
			}
			return nil
		})
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})
		loaded.set(first, hash)
		Eventually(func() int { return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodValues, etcdAddress)) },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))

		By("deleting the ControlPlane object, and creating it again under the same name")
		cptest.DeleteControlPlane(ctx, namespace)
		Eventually(cptest.StateOf(ctx, cptest.FirstControlPlane(namespace)), harness.Timeout, harness.Interval).
			Should(Equal(cptest.Absent))
		harness.NewControlPlane(ctx, namespace, "first", etcdName, encryptionServiceCIDR)
		cptest.APIServerDeployment(ctx, namespace)
		Eventually(func() ([]byte, error) {
			var secret corev1.Secret
			if err := harness.K8sClient.Get(ctx,
				types.NamespacedName{Namespace: namespace, Name: "first" + cptest.EtcdClientSuffix},
				&secret); err != nil {
				return nil, err
			}
			return secret.Data[corev1.TLSCertKey], nil
		}, harness.Timeout, harness.Interval).ShouldNot(Or(BeNil(), Equal(old.Data[corev1.TLSCertKey])))
		listReplicas(ctx, namespace, 1, stepReplica{pod: "first-apiserver-1-a", address: first})

		Eventually(formOf(ctx, namespace, etcdName), harness.Timeout, harness.Interval).Should(Equal(encrypted))
	})
})
