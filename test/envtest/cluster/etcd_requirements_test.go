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
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim requirements of docs/specs/etcd/spec.md that the operator is expected to meet already. They are
// step 2 of the plan of that specification.

// answerForCluster makes the fake etcd answer for one member and for the cluster that it forms alone: the health
// check through the cluster Service succeeds, and the member list has that one member, which answers.
func answerForCluster(node *kubernetesimalv1alpha1.EtcdNode, memberAddress, clusterAddress string) {
	memberURL := fmt.Sprintf("https://%s", memberAddress)
	harness.EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		if address != clusterAddress {
			return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
		}
		return []etcdclient.Member{{Name: node.Name, ClientURLs: []string{memberURL}}}, nil
	})
	harness.EtcdCluster.AnswerMemberStatus(func(clientURL string) error {
		if clientURL != memberURL {
			return errors.New("the fake member does not answer")
		}
		return nil
	})
	harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
		return address == memberAddress || address == clusterAddress, nil
	})
}

// observedStatuses records every status that an Etcd object has from now on. It returns a function that returns them
// in order, and one that stops recording.
//
// Deleting an object can take less time than a test needs to read it twice, so a test that polls can miss a status
// that the object had. A watch sees every version of it.
func observedStatuses(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
) (func() []kubernetesimalv1alpha1.EtcdStatus, func()) {
	c, err := client.NewWithWatch(harness.TestEnv.Config, client.Options{Scheme: harness.K8sClient.Scheme()})
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var list kubernetesimalv1alpha1.EtcdList
	w, err := c.Watch(
		ctx,
		&list,
		client.InNamespace(e.Namespace),
		client.MatchingFields{"metadata.name": e.Name},
	)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	var (
		mu       sync.Mutex
		statuses []kubernetesimalv1alpha1.EtcdStatus
	)
	go func() {
		for event := range w.ResultChan() {
			if current, ok := event.Object.(*kubernetesimalv1alpha1.Etcd); ok {
				mu.Lock()
				statuses = append(statuses, *current.Status.DeepCopy())
				mu.Unlock()
			}
		}
	}()
	return func() []kubernetesimalv1alpha1.EtcdStatus {
		mu.Lock()
		defer mu.Unlock()
		return append([]kubernetesimalv1alpha1.EtcdStatus(nil), statuses...)
	}, w.Stop
}

// haveBeenProbed matches a status that the prober has written since the status names the Service, if it names one.
//
// The prober runs on its own, every five seconds while the cluster is not ready, and writes the conditions Ready and
// MembersHealthy. Until it sees the Service, it says that the Service is not prepared yet, and its first run after
// that replaces those messages with the result of a probe. A test that compares the whole status of a cluster that
// is not ready takes its snapshot only after that run, so that the snapshot does not depend on when the prober runs.
// The prober writes both conditions in the same update, Ready first, so a MembersHealthy that was written after the
// Service appeared means that Ready was as well.
func haveBeenProbed() OmegaMatcher {
	return Satisfy(func(status *kubernetesimalv1alpha1.EtcdStatus) bool {
		for _, condition := range status.Conditions {
			if condition.Type == kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy {
				return status.ServiceRef == nil || condition.Message != "a Service is not prepared yet"
			}
		}
		return false
	})
}

// withoutObservedGenerations returns a status with the observedGeneration of every condition cleared, so that two
// statuses can be compared by their values when the generation of the object changed between them.
func withoutObservedGenerations(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	status = status.DeepCopy()
	for i := range status.Conditions {
		status.Conditions[i].ObservedGeneration = 0
	}
	return status
}

// withoutVersionUpToDate returns a status without the condition VersionUpToDate, which follows ETCD-206 also while
// the operator cannot update an object of the cluster (ETCD-080).
func withoutVersionUpToDate(status *kubernetesimalv1alpha1.EtcdStatus) *kubernetesimalv1alpha1.EtcdStatus {
	status = status.DeepCopy()
	meta.RemoveStatusCondition(&status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)
	return status
}

// haveBecomeReady matches a status whose field initialization.becameReady is true (ETCD-114).
func haveBecomeReady() OmegaMatcher {
	return HaveField("Initialization", SatisfyAll(
		Not(BeNil()),
		HaveField("BecameReady", HaveValue(BeTrue())),
	))
}

var _ = Describe("An etcd cluster", func() {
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

	Describe("credentials", func() {
		It("[ETCD-010] has a Secret with a self-signed certificate authority and its private key", func() {
			e := harness.NewEtcd(ctx, namespace)

			secret := harness.GetSecret(ctx, namespace, "ca-"+e.Name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeTLS))

			authority := harness.ParseCertificate(secret.Data[corev1.TLSCertKey])
			Expect(authority.IsCA).To(BeTrue())
			Expect(authority.BasicConstraintsValid).To(BeTrue())
			Expect(authority.Subject.String()).To(Equal(authority.Issuer.String()))
			Expect(authority.CheckSignatureFrom(authority)).To(Succeed(), "the certificate is not signed by itself")

			_, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
			Expect(err).NotTo(HaveOccurred(), "the private key does not match the certificate")
		})

		It("[ETCD-011] has a Secret with a client certificate of that authority and its private key", func() {
			e := harness.NewEtcd(ctx, namespace)

			secret := harness.GetSecret(ctx, namespace, "api-client-"+e.Name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeTLS))

			authorities := x509.NewCertPool()
			authorities.AddCert(
				harness.ParseCertificate(harness.GetSecret(ctx, namespace, "ca-"+e.Name).Data[corev1.TLSCertKey]),
			)

			_, err := harness.ParseCertificate(secret.Data[corev1.TLSCertKey]).Verify(x509.VerifyOptions{
				Roots:     authorities,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			})
			Expect(err).NotTo(HaveOccurred(), "the certificate is not a client certificate of the authority")

			_, err = tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
			Expect(err).NotTo(HaveOccurred(), "the private key does not match the certificate")
		})

		It("[ETCD-012] has a Secret with an SSH private key and the matching public key", func() {
			e := harness.NewEtcd(ctx, namespace)

			secret := harness.GetSecret(ctx, namespace, "ssh-keypair-"+e.Name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeSSHAuth))

			block, _ := pem.Decode(secret.Data["ssh-privatekey"])
			Expect(block).NotTo(BeNil(), "the private key is not in PEM format")
			signer, err := ssh.ParsePrivateKey(secret.Data["ssh-privatekey"])
			Expect(err).NotTo(HaveOccurred())

			publicKey, _, _, rest, err := ssh.ParseAuthorizedKey(secret.Data["ssh-publickey"])
			Expect(err).NotTo(HaveOccurred(), "the public key is not a line of an authorized_keys file")
			Expect(rest).To(BeEmpty(), "the public key is more than one line")
			Expect(publicKey.Marshal()).To(Equal(signer.PublicKey().Marshal()), "the keys do not match")
		})

		It("[ETCD-013] names the Secrets and their keys in its status", func() {
			e := harness.NewEtcd(ctx, namespace)

			selector := func(name, key string) *corev1.SecretKeySelector {
				return &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: name},
					Key:                  key,
				}
			}
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
				HaveField("CACertificateRef", Equal(selector("ca-"+e.Name, "tls.crt"))),
				HaveField("CAPrivateKeyRef", Equal(selector("ca-"+e.Name, "tls.key"))),
				HaveField("ClientCertificateRef", Equal(selector("api-client-"+e.Name, "tls.crt"))),
				HaveField("ClientPrivateKeyRef", Equal(selector("api-client-"+e.Name, "tls.key"))),
				HaveField("SSHPrivateKeyRef", Equal(selector("ssh-keypair-"+e.Name, "ssh-privatekey"))),
				HaveField("SSHPublicKeyRef", Equal(selector("ssh-keypair-"+e.Name, "ssh-publickey"))),
			))

			// The names in the status are names of Secrets that exist and have those keys.
			for name, keys := range map[string][]string{
				"ca-" + e.Name:          {"tls.crt", "tls.key"},
				"api-client-" + e.Name:  {"tls.crt", "tls.key"},
				"ssh-keypair-" + e.Name: {"ssh-privatekey", "ssh-publickey"},
			} {
				secret := harness.GetSecret(ctx, namespace, name)
				for _, key := range keys {
					Expect(secret.Data).To(HaveKey(key))
				}
			}
		})

		It("[ETCD-014] keeps the contents of the Secrets when the object is reconciled and changed", func() {
			e := harness.NewEtcd(ctx, namespace)
			harness.WaitForNode(ctx, namespace)

			names := []string{"ca-" + e.Name, "api-client-" + e.Name, "ssh-keypair-" + e.Name}
			contents := func() map[string]map[string][]byte {
				contents := map[string]map[string][]byte{}
				for _, name := range names {
					contents[name] = harness.GetSecret(ctx, namespace, name).Data
				}
				return contents
			}
			before := contents()
			for _, name := range names {
				Expect(before[name]).NotTo(BeEmpty())
			}

			By("reconciling the object without changing its specification")
			for i := 0; i < 3; i++ {
				_, err := harness.ReconciledStatus(ctx, e)()
				Expect(err).NotTo(HaveOccurred())
			}

			By("changing the number of replicas")
			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch := client.MergeFrom(current.DeepCopy())
			replicas := int32(3)
			current.Spec.Replicas = &replicas
			Expect(harness.K8sClient.Patch(ctx, &current, patch)).To(Succeed())
			// The status repeats the number, which shows that the operator has reconciled the change.
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(HaveField("Replicas", int32(3)))
			Expect(contents()).To(Equal(before))

			By("changing the version")
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch = client.MergeFrom(current.DeepCopy())
			version := "3.5.6"
			current.Spec.Version = &version
			Expect(harness.K8sClient.Patch(ctx, &current, patch)).To(Succeed())
			// Nothing in the status of the Etcd object shows the version. The template of the members does, in
			// the object through which the operator manages them, and it changes when the operator has reconciled.
			Eventually(func() (string, error) {
				var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)
				return deployment.Spec.Template.Spec.Version, err
			}, harness.Timeout, harness.Interval).Should(Equal("3.5.6"))
			Expect(contents()).To(Equal(before))

			Consistently(contents, 3*time.Second, harness.Interval).Should(Equal(before))
		})
	})

	Describe("virtual machines", func() {
		It("[ETCD-022] boots members from a copy of the image, which they share and do not write to", func() {
			// The claim of the image. Nothing binds it in envtest, and the operator does not need it to be bound.
			image := corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: harness.BootImage},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
			}
			Expect(harness.K8sClient.Create(ctx, &image)).To(Succeed())

			e := harness.NewEtcd(ctx, namespace, harness.WithReplicas(2))
			node, address := harness.WaitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)

			// The cluster gets its second member once it has been ready. The virtual machines of both then exist at
			// the same time.
			harness.AnswerForMember(memberAddress)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			answerForCluster(node, memberAddress, harness.GetClusterAddress(ctx, e))

			var vmis kubevirtv1.VirtualMachineInstanceList
			Eventually(func() ([]kubevirtv1.VirtualMachineInstance, error) {
				err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))
				return vmis.Items, err
			}, harness.Timeout, harness.Interval).Should(HaveLen(2))

			for i := range vmis.Items {
				vmi := &vmis.Items[i]
				Expect(vmi.DeletionTimestamp).To(BeNil(), "virtual machine %q is being deleted", vmi.Name)

				// An ephemeral volume is KubeVirt's copy-on-write layer over a PersistentVolumeClaim: the virtual
				// machine boots from the image and writes to a local file. The claim is mounted read-only, so it
				// is not changed, and several virtual machines can use it.
				var imageVolumes []string
				for _, volume := range vmi.Spec.Volumes {
					Expect(volume.PersistentVolumeClaim).To(BeNil(), "volume %q attaches a claim directly", volume.Name)
					Expect(volume.DataVolume).To(BeNil(), "volume %q attaches a data volume directly", volume.Name)
					if volume.Ephemeral == nil {
						continue
					}
					Expect(volume.Ephemeral.PersistentVolumeClaim).NotTo(BeNil())
					Expect(volume.Ephemeral.PersistentVolumeClaim.ClaimName).To(Equal(harness.BootImage))
					Expect(volume.Ephemeral.PersistentVolumeClaim.ReadOnly).To(BeTrue())
					imageVolumes = append(imageVolumes, volume.Name)
				}
				Expect(imageVolumes).To(HaveLen(1), "virtual machine %q", vmi.Name)

				// KubeVirt boots from the first disk, unless a disk is given a boot order.
				disks := vmi.Spec.Domain.Devices.Disks
				Expect(disks).NotTo(BeEmpty())
				Expect(disks[0].Name).To(Equal(imageVolumes[0]))
				for _, disk := range disks {
					Expect(disk.BootOrder).To(BeNil())
				}
			}

			// The operator has created two members from the claim and has not changed the claim itself. Nothing
			// else runs in envtest that could have.
			var current corev1.PersistentVolumeClaim
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&image), &current)).To(Succeed())
			Expect(current.UID).To(Equal(image.UID))
			Expect(current.ResourceVersion).To(Equal(image.ResourceVersion))
			Expect(current.DeletionTimestamp).To(BeNil())
		})

		// No requirement names the memory of a member. The reference image, Ubuntu 26.04, stopped at boot with a
		// kernel panic in two of three virtual machines of 1 GiB, and booted in every one of 2 GiB, see issue #497.
		It("gives the virtual machine of a member 2 GiB of memory", func() {
			harness.NewEtcd(ctx, namespace)

			var vmis kubevirtv1.VirtualMachineInstanceList
			Eventually(func() ([]kubevirtv1.VirtualMachineInstance, error) {
				err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))
				return vmis.Items, err
			}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())

			for _, vmi := range vmis.Items {
				memory := vmi.Spec.Domain.Resources.Requests[corev1.ResourceMemory]
				Expect(memory.Cmp(resource.MustParse("2Gi"))).To(BeZero(),
					"virtual machine %q requests %s of memory", vmi.Name, memory.String())
			}
		})

		It("[ETCD-023] [ETCD-024] sets the password of the login user from the Secret, and keeps SSH from accepting it",
			func() {
				password := corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
					StringData: map[string]string{"password": "correct horse: battery #staple"},
				}
				Expect(harness.K8sClient.Create(ctx, &password)).To(Succeed())

				harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
					e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
						Key:                  "password",
					}
				})
				node, _ := harness.WaitForNode(ctx, namespace)
				config := harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node))

				// chpasswd sets the password of the login user, as it is in the Secret. It would expire at the
				// first login without "expire: false".
				Expect(config).To(HaveKeyWithValue("chpasswd", SatisfyAll(
					HaveKeyWithValue("expire", false),
					HaveKeyWithValue("users", ConsistOf(SatisfyAll(
						HaveKeyWithValue("name", harness.LoginUser),
						HaveKeyWithValue("password", "correct horse: battery #staple"),
						HaveKeyWithValue("type", "text"),
					))),
					Not(HaveKey("list")),
				)))
				// The top-level password would go to the default user of the image.
				Expect(config).NotTo(HaveKey("password"))
				Expect(config).To(HaveKeyWithValue("users", HaveEach(Not(SatisfyAny(
					HaveKey("passwd"), HaveKey("hashed_passwd"), HaveKey("plain_text_passwd"),
				)))))

				Expect(config).To(HaveKeyWithValue("ssh_pwauth", false))
			})

		It("[ETCD-023] [ETCD-024] sets no password without a Secret, and keeps SSH from accepting one", func() {
			harness.NewEtcd(ctx, namespace)
			node, _ := harness.WaitForNode(ctx, namespace)
			config := harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node))

			Expect(config).NotTo(HaveKey("password"))
			// The other ways in which a cloud-config can set a password.
			Expect(config).To(HaveKeyWithValue("chpasswd", Not(Or(HaveKey("list"), HaveKey("users")))))
			if users, ok := config["users"]; ok {
				Expect(users).To(HaveEach(Not(SatisfyAny(
					HaveKey("passwd"), HaveKey("hashed_passwd"), HaveKey("plain_text_passwd"),
				))))
			}

			Expect(config).To(HaveKeyWithValue("ssh_pwauth", false))
		})

		It("[ETCD-120] [ETCD-122] sets up the login user with the key of the cluster, and no other user", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, _ := harness.WaitForNode(ctx, namespace)
			config := harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node))

			keyPair := harness.GetSecret(ctx, namespace, "ssh-keypair-"+e.Name)
			harness.ExpectOnlyTheLoginUser(config, keyPair.Data["ssh-publickey"])
		})
	})

	Describe("the cluster Service", func() {
		It("[ETCD-030] has the name of the object and a port named etcd on port 2379", func() {
			e := harness.NewEtcd(ctx, namespace)

			var service corev1.Service
			Eventually(func() error {
				return harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
			}, harness.Timeout, harness.Interval).Should(Succeed())
			Expect(service.Spec.Ports).To(ContainElement(SatisfyAll(
				HaveField("Name", "etcd"),
				HaveField("Port", int32(2379)),
			)))
		})

		It("[ETCD-033] is named in the status", func() {
			e := harness.NewEtcd(ctx, namespace)

			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(HaveField("ServiceRef", Equal(&corev1.LocalObjectReference{Name: e.Name})))

			var service corev1.Service
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)).To(Succeed())
		})
	})

	Describe("status", func() {
		It("[ETCD-040] counts the members that are ready", func() {
			e := harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
				replicas := int32(3)
				e.Spec.Replicas = &replicas
			})
			first, address := harness.WaitForNode(ctx, namespace)
			// The members after the first join as learners through the cluster, which lets them.
			harness.AcceptMembershipChanges()

			// The fake etcd answers for the addresses in this set, and the test adds to it one address at a time.
			var (
				mu      sync.Mutex
				healthy = map[string]bool{}
			)
			answer := func(address string) {
				mu.Lock()
				defer mu.Unlock()
				healthy[address] = true
			}
			harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
				mu.Lock()
				defer mu.Unlock()
				return healthy[address], nil
			})
			haveReadyReplicas := func(n int32) OmegaMatcher { return HaveField("ReadyReplicas", n) }

			By("having no member that is ready")
			Eventually(harness.NodeStatus(ctx, first), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))
			Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(0))

			By("having one member that is ready")
			answer(fmt.Sprintf("%s:2379", address))
			Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(haveReadyReplicas(1))

			// notAnswered waits for a member that the operator added and that the fake etcd does not answer for yet,
			// and returns its address. The operator adds the next member only after the previous one is ready
			// (ETCD-025), so there is one such member at a time.
			notAnswered := func() string {
				var found string
				EventuallyWithOffset(1, func() (string, error) {
					var nodes kubernetesimalv1alpha1.EtcdNodeList
					if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
						return "", err
					}
					found = ""
					for i := range nodes.Items {
						node := &nodes.Items[i]
						if node.Name == first.Name || node.Status.PeerServiceRef == nil {
							continue
						}
						var service corev1.Service
						if err := harness.K8sClient.Get(
							ctx,
							types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name},
							&service,
						); err != nil {
							return "", err
						}
						address := fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
						mu.Lock()
						answered := healthy[address]
						mu.Unlock()
						if !answered {
							found = address
						}
					}
					return found, nil
				}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
				return found
			}

			By("having more members, of which still one is ready")
			// The operator starts the other members once the cluster has been ready.
			answer(harness.GetClusterAddress(ctx, e))
			second := notAnswered()
			Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(1))

			By("having two members that are ready")
			answer(second)
			Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(haveReadyReplicas(2))
			Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(2))

			By("having three members that are ready")
			answer(notAnswered())
			Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(haveReadyReplicas(3))
			Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(3))
		})

		It("[ETCD-043] reports the phase Deleting once its deletion is requested, when it has not been ready", func() {
			e := harness.NewEtcd(ctx, namespace)
			harness.WaitForNode(ctx, namespace)

			statuses, stop := observedStatuses(ctx, e)
			defer stop()
			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

			Eventually(statuses, harness.Timeout, harness.Interval).
				Should(ContainElement(HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting)))
		})

		It(
			"[ETCD-043] [ETCD-044] reports Running when it is ready and all members are, and Deleting once deleted",
			func() {
				e := harness.NewEtcd(ctx, namespace)
				node, address := harness.WaitForNode(ctx, namespace)
				memberAddress := fmt.Sprintf("%s:2379", address)

				harness.AnswerForMember(memberAddress)
				Eventually(
					harness.ReconciledStatus(ctx, e),
					harness.Timeout,
					time.Second,
				).Should(HaveField("ReadyReplicas", int32(1)))
				answerForCluster(node, memberAddress, harness.GetClusterAddress(ctx, e))

				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionTrue),
					HaveField("ReadyReplicas", int32(1)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
				))

				By("requesting the deletion of an object whose phase would be Running")
				statuses, stop := observedStatuses(ctx, e)
				defer stop()
				Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

				Eventually(statuses, harness.Timeout, harness.Interval).Should(ContainElement(SatisfyAll(
					harness.HaveReady(metav1.ConditionTrue),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting),
				)))
			},
		)

		It(
			"[ETCD-043] [ETCD-045] [ETCD-114] reports Error when all members are ready and it is not, and Deleting "+
				"once deleted, without having become ready",
			func() {
				e := harness.NewEtcd(ctx, namespace)
				_, address := harness.WaitForNode(ctx, namespace)

				harness.AnswerForMember(fmt.Sprintf("%s:2379", address))

				Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionFalse),
					HaveField("ReadyReplicas", int32(1)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
					HaveField("Initialization", BeNil()),
				))

				By("requesting the deletion of an object whose phase would be Error")
				statuses, stop := observedStatuses(ctx, e)
				defer stop()
				Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

				Eventually(statuses, harness.Timeout, harness.Interval).Should(ContainElement(SatisfyAll(
					harness.HaveReady(metav1.ConditionFalse),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting),
				)))
			},
		)

		It("[ETCD-045] [ETCD-046] [ETCD-114] reports Creating while members are missing, and Error once it was ready "+
			"and is not, and keeps that it became ready",
			func() {
				// Two replicas, of which the operator starts one before the cluster has been ready. The fake etcd
				// answers for that one only, so the number of ready members stays below two.
				e := harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
					replicas := int32(2)
					e.Spec.Replicas = &replicas
				})
				node, address := harness.WaitForNode(ctx, namespace)
				memberAddress := fmt.Sprintf("%s:2379", address)
				clusterAddress := harness.GetClusterAddress(ctx, e)

				Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).
					Should(HaveField("Initialization", BeNil()))

				By("being ready with a member missing")
				harness.AnswerForMember(memberAddress)
				Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
					Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
				// The health check of the cluster succeeds, and its member list does not answer. The operator
				// checks a cluster again after five seconds while its members are not healthy, and after three
				// minutes otherwise, which is longer than this test waits for the next step.
				harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
					return address == memberAddress || address == clusterAddress, nil
				})

				Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionTrue),
					HaveField("ReadyReplicas", BeNumerically("<", 2)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
					haveBecomeReady(),
				))

				By("not being ready any more")
				harness.AnswerForMember(memberAddress)

				Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionFalse),
					HaveField("ReadyReplicas", BeNumerically("<", 2)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
					haveBecomeReady(),
				))
				Consistently(harness.EtcdStatus(ctx, e), 3*time.Second, harness.Interval).Should(haveBecomeReady())

				By("being deleted")
				statuses, stop := observedStatuses(ctx, e)
				defer stop()
				Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
				Eventually(statuses, harness.Timeout, harness.Interval).
					Should(ContainElement(HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting)))
				Expect(statuses()).To(HaveEach(haveBecomeReady()))
			})

		It("[ETCD-046] reports the phase Creating while it has not been ready and members are missing", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, _ := harness.WaitForNode(ctx, namespace)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			Consistently(harness.ReconciledStatus(ctx, e), 3*time.Second, time.Second).Should(SatisfyAll(
				Not(harness.HaveReady(metav1.ConditionTrue)),
				HaveField("ReadyReplicas", int32(0)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
			))
		})
	})

	Describe("staying in operation", func() {
		// The operator tries a failed write again after a delay that grows with every failure, so the first few
		// attempts follow each other within a second.
		attemptsOf := func(kind string) func() int {
			return func() int { return harness.Writes.Attempts(namespace, kind) }
		}

		// The kinds of the objects that belong to an Etcd object, in the order in which the operator creates them,
		// and what the status holds by the time the operator gets to each kind.
		for _, c := range []struct {
			kind   string
			status OmegaMatcher
		}{
			{"Secret", SatisfyAll(
				HaveField("CACertificateRef", BeNil()),
				HaveField("ClientCertificateRef", BeNil()),
				HaveField("SSHPrivateKeyRef", BeNil()),
				HaveField("ServiceRef", BeNil()),
			)},
			{"Service", SatisfyAll(
				HaveField("SSHPrivateKeyRef", Not(BeNil())),
				HaveField("ServiceRef", BeNil()),
			)},
			{"EndpointSlice", SatisfyAll(
				HaveField("ServiceRef", Not(BeNil())),
				HaveField("EndpointSliceRef", BeNil()),
			)},
			{"EtcdNodeDeployment", HaveField("EndpointSliceRef", Not(BeNil()))},
		} {
			kind, status := c.kind, c.status
			It(
				fmt.Sprintf("[ETCD-080] tries again until it can create a %s, and keeps its status meanwhile", kind),
				func() {
					harness.Writes.Fail(namespace, kind)
					e := harness.NewEtcd(ctx, namespace)

					By("failing to create the object, more than once")
					Eventually(attemptsOf(kind), harness.Timeout, harness.Interval).Should(BeNumerically(">=", 2))
					// What the operator did before the write that fails is in the status, and nothing after it.
					Eventually(
						harness.EtcdStatus(ctx, e),
						harness.Timeout,
						harness.Interval,
					).Should(SatisfyAll(status, haveBeenProbed()))
					before, err := harness.EtcdStatus(ctx, e)()
					Expect(err).NotTo(HaveOccurred())

					attempts := harness.Writes.Attempts(namespace, kind)
					Eventually(
						attemptsOf(kind),
						harness.Timeout,
						harness.Interval,
					).Should(BeNumerically(">=", attempts+2))
					Expect(harness.EtcdStatus(ctx, e)()).To(Equal(before))

					By("creating the object once it can, without a change to the Etcd object")
					harness.Writes.Reset()
					harness.WaitForNode(ctx, namespace)
				},
			)
		}

		It("[ETCD-080] tries again until it can update the EndpointSlice, and keeps its status meanwhile", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// The EndpointSlice of the cluster Service lists the member as not ready.
			readyEndpoints := func() ([]bool, error) {
				var slice discoveryv1.EndpointSlice
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &slice); err != nil {
					return nil, err
				}
				var ready []bool
				for _, endpoint := range slice.Endpoints {
					ready = append(ready, endpoint.Conditions.Ready != nil && *endpoint.Conditions.Ready)
				}
				return ready, nil
			}
			Eventually(func() ([]bool, error) {
				if _, err := harness.ReconciledStatus(ctx, e)(); err != nil {
					return nil, err
				}
				return readyEndpoints()
			}, harness.Timeout, time.Second).Should(Equal([]bool{false}))
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(haveBeenProbed())
			before, err := harness.EtcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.EndpointSliceRef).NotTo(BeNil())

			By("failing to list the member as ready, more than once")
			harness.Writes.Fail(namespace, "EndpointSlice")
			harness.AnswerForMember(fmt.Sprintf("%s:2379", address))
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			_, err = harness.ReconciledStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())

			Eventually(attemptsOf("EndpointSlice"), harness.Timeout, harness.Interval).Should(BeNumerically(">=", 4))
			Expect(harness.EtcdStatus(ctx, e)()).To(Equal(before))
			Expect(readyEndpoints()).To(Equal([]bool{false}))

			By("listing the member as ready once it can, without another change to the Etcd object")
			harness.Writes.Reset()
			Eventually(readyEndpoints, harness.Timeout, harness.Interval).Should(Equal([]bool{true}))
		})

		It("[ETCD-080] tries again until it can update its members, and keeps its status meanwhile", func() {
			e := harness.NewEtcd(ctx, namespace)
			harness.WaitForNode(ctx, namespace)
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(haveBeenProbed())
			before, err := harness.EtcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.ServiceRef).NotTo(BeNil())

			By("failing to apply a new version to the members, more than once")
			harness.Writes.Fail(namespace, "EtcdNodeDeployment")
			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch := client.MergeFrom(current.DeepCopy())
			version := "3.5.6"
			current.Spec.Version = &version
			Expect(harness.K8sClient.Patch(ctx, &current, patch)).To(Succeed())

			Eventually(
				attemptsOf("EtcdNodeDeployment"),
				harness.Timeout,
				harness.Interval,
			).Should(BeNumerically(">=", 4))
			// The prober checks the cluster again for the new generation, and its conditions say so in their
			// observedGeneration, as ETCD-112 requires. The condition VersionUpToDate shows the change of
			// spec.version, as ETCD-206 requires: the member runs another version than 3.5.6. Every other value of
			// the status stays as it was.
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
				HaveField("Conditions", HaveEach(HaveField("ObservedGeneration", current.Generation))),
				HaveField("Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion),
					HaveField("Message", ContainSubstring("3.5.6")),
				))),
			))
			after, err := harness.EtcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(withoutVersionUpToDate(withoutObservedGenerations(after))).
				To(Equal(withoutVersionUpToDate(withoutObservedGenerations(before))))

			By("applying the version once it can, without another change to the Etcd object")
			harness.Writes.Reset()
			Eventually(func() (string, error) {
				var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)
				return deployment.Spec.Template.Spec.Version, err
			}, harness.Timeout, harness.Interval).Should(Equal("3.5.6"))
		})

		It("[ETCD-081] becomes ready while the machine of another cluster does not answer", func() {
			By("having a cluster whose machine accepts a command and never answers it")
			stuckNamespace := harness.NewNamespace(ctx)
			harness.KubeVirt.Hold(stuckNamespace)
			harness.NewEtcd(ctx, stuckNamespace)
			_, stuckAddress := harness.WaitForNode(ctx, stuckNamespace)

			release := make(chan struct{})
			defer close(release)
			harness.Machines.Answer(func(call harness.CommandCall) error {
				if call.Address == stuckAddress {
					<-release
					return errors.New("unable to complete a command: the test let go of the machine")
				}
				return nil
			})
			Expect(harness.KubeVirt.Release(ctx, stuckNamespace)).To(Succeed())
			Eventually(
				func() []harness.CommandCall { return harness.Machines.CallsTo(stuckAddress) },
				harness.Timeout,
				harness.Interval,
			).
				ShouldNot(BeEmpty())

			By("creating another cluster")
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)
			harness.AnswerForMember(memberAddress)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			answerForCluster(node, memberAddress, harness.GetClusterAddress(ctx, e))

			Eventually(harness.ReconciledStatus(ctx, e), harness.Timeout, time.Second).Should(SatisfyAll(
				harness.HaveReady(metav1.ConditionTrue),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
			))

			// The first cluster was stuck the whole time.
			Expect(harness.Machines.CallsTo(stuckAddress)).To(HaveLen(1))
		})

		It("gives the downloads in the setup script of a machine a time limit", func() {
			harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)

			var script []byte
			Eventually(func() []byte {
				for _, call := range harness.Machines.CallsTo(address) {
					if call.Command == harness.SetupCommand {
						script = call.Stdin
					}
				}
				return script
			}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty(), "the operator did not set up %s", node.Name)

			var downloads int
			for _, line := range strings.Split(string(script), "\n") {
				if !strings.Contains(line, "curl ") {
					continue
				}
				downloads++
				Expect(line).To(ContainSubstring("--connect-timeout "))
				Expect(line).To(ContainSubstring("--max-time "))
			}
			Expect(downloads).To(Equal(1))
		})
	})
})
