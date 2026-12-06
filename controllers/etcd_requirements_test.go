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

package controllers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim requirements of docs/specs/etcd/spec.md that the operator is expected to meet already. They are
// step 2 of the plan of that specification.

// getSecret waits for a Secret and returns it.
func getSecret(ctx context.Context, namespace, name string) *corev1.Secret {
	var secret corev1.Secret
	EventuallyWithOffset(1, func() error {
		return k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)
	}, timeout, interval).Should(Succeed())
	return &secret
}

// parseCertificate reads the only certificate of a PEM file.
func parseCertificate(data []byte) *x509.Certificate {
	block, rest := pem.Decode(data)
	ExpectWithOffset(1, block).NotTo(BeNil(), "the data is not PEM")
	ExpectWithOffset(1, block.Type).To(Equal("CERTIFICATE"))
	ExpectWithOffset(1, rest).To(BeEmpty(), "the data holds more than one PEM block")
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// getVirtualMachine returns the VirtualMachineInstance of an EtcdNode.
func getVirtualMachine(
	ctx context.Context,
	node *kubernetesimalv1alpha1.EtcdNode,
) *kubevirtv1.VirtualMachineInstance {
	var vmi kubevirtv1.VirtualMachineInstance
	ExpectWithOffset(1, k8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: node.Namespace, Name: node.Status.VirtualMachineInstanceRef.Name},
		&vmi,
	)).To(Succeed())
	return &vmi
}

// getCloudConfig returns the cloud-init user data that a virtual machine is given, parsed as the cloud-config that it
// has to be.
func getCloudConfig(ctx context.Context, vmi *kubevirtv1.VirtualMachineInstance) map[string]any {
	var secretName string
	for _, volume := range vmi.Spec.Volumes {
		if volume.CloudInitNoCloud != nil {
			ExpectWithOffset(1, volume.CloudInitNoCloud.UserDataSecretRef).NotTo(BeNil())
			secretName = volume.CloudInitNoCloud.UserDataSecretRef.Name
		}
	}
	ExpectWithOffset(1, secretName).NotTo(BeEmpty(), "the virtual machine is given no cloud-init data")

	// KubeVirt reads the user data from the key "userdata" of the Secret.
	userData := getSecret(ctx, vmi.Namespace, secretName).Data["userdata"]
	ExpectWithOffset(1, string(userData)).To(MatchRegexp(`^\s*#cloud-config\n`))

	var config map[string]any
	ExpectWithOffset(1, yaml.Unmarshal(userData, &config)).To(Succeed())
	return config
}

// answerForMember makes the fake etcd answer for one member, and for nothing else.
func answerForMember(memberAddress string) {
	etcdCluster.AnswerHealth(func(address string) (bool, error) {
		return address == memberAddress, nil
	})
}

// answerForCluster makes the fake etcd answer for one member and for the cluster that it forms alone: the health
// check through the cluster Service succeeds, and the member list has that one member, which answers.
func answerForCluster(node *kubernetesimalv1alpha1.EtcdNode, memberAddress, clusterAddress string) {
	memberURL := fmt.Sprintf("https://%s", memberAddress)
	etcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		if address != clusterAddress {
			return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
		}
		return []etcdclient.Member{{Name: node.Name, ClientURLs: []string{memberURL}}}, nil
	})
	etcdCluster.AnswerMemberStatus(func(clientURL string) error {
		if clientURL != memberURL {
			return errors.New("the fake member does not answer")
		}
		return nil
	})
	etcdCluster.AnswerHealth(func(address string) (bool, error) {
		return address == memberAddress || address == clusterAddress, nil
	})
}

// getClusterAddress waits for the cluster Service and returns where the operator reaches the cluster through it.
func getClusterAddress(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) string {
	var service corev1.Service
	EventuallyWithOffset(1, func() (string, error) {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
		return service.Spec.ClusterIP, err
	}, timeout, interval).ShouldNot(BeEmpty())
	return fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
}

// reconciledStatus reads the status of an Etcd object after asking the operator to reconcile the object.
//
// The operator does not reconcile an Etcd object when its members change, only when the object itself changes. That
// is a known difference from ETCD-047 and ETCD-048, which say how soon the status follows the members. The
// requirements that these tests claim say what the status is, not when, so the tests ask for the reconciliation
// themselves, by changing an annotation.
func reconciledStatus(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
) func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
	return func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
		var current kubernetesimalv1alpha1.Etcd
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return nil, err
		}
		patch := client.MergeFrom(current.DeepCopy())
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations["test.kubernetesimal.kkohtaka.org/reconcile"] = time.Now().Format(time.RFC3339Nano)
		if err := k8sClient.Patch(ctx, &current, patch); err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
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
	c, err := client.NewWithWatch(testEnv.Config, client.Options{Scheme: k8sClient.Scheme()})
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

// haveReady matches a status whose condition Ready has the given value.
func haveReady(status corev1.ConditionStatus) OmegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
		HaveField("Status", status),
	)))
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

var _ = Describe("An etcd cluster", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	Describe("credentials", func() {
		It("[ETCD-010] has a Secret with a self-signed certificate authority and its private key", func() {
			e := newEtcd(ctx, namespace)

			secret := getSecret(ctx, namespace, "ca-"+e.Name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeTLS))

			authority := parseCertificate(secret.Data[corev1.TLSCertKey])
			Expect(authority.IsCA).To(BeTrue())
			Expect(authority.BasicConstraintsValid).To(BeTrue())
			Expect(authority.Subject.String()).To(Equal(authority.Issuer.String()))
			Expect(authority.CheckSignatureFrom(authority)).To(Succeed(), "the certificate is not signed by itself")

			_, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
			Expect(err).NotTo(HaveOccurred(), "the private key does not match the certificate")
		})

		It("[ETCD-011] has a Secret with a client certificate of that authority and its private key", func() {
			e := newEtcd(ctx, namespace)

			secret := getSecret(ctx, namespace, "api-client-"+e.Name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeTLS))

			authorities := x509.NewCertPool()
			authorities.AddCert(parseCertificate(getSecret(ctx, namespace, "ca-"+e.Name).Data[corev1.TLSCertKey]))

			_, err := parseCertificate(secret.Data[corev1.TLSCertKey]).Verify(x509.VerifyOptions{
				Roots:     authorities,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			})
			Expect(err).NotTo(HaveOccurred(), "the certificate is not a client certificate of the authority")

			_, err = tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
			Expect(err).NotTo(HaveOccurred(), "the private key does not match the certificate")
		})

		It("[ETCD-012] has a Secret with an SSH private key and the matching public key", func() {
			e := newEtcd(ctx, namespace)

			secret := getSecret(ctx, namespace, "ssh-keypair-"+e.Name)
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
			e := newEtcd(ctx, namespace)

			selector := func(name, key string) *corev1.SecretKeySelector {
				return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
			}
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(SatisfyAll(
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
				secret := getSecret(ctx, namespace, name)
				for _, key := range keys {
					Expect(secret.Data).To(HaveKey(key))
				}
			}
		})

		It("[ETCD-014] keeps the contents of the Secrets when the object is reconciled and changed", func() {
			e := newEtcd(ctx, namespace)
			waitForNode(ctx, namespace)

			names := []string{"ca-" + e.Name, "api-client-" + e.Name, "ssh-keypair-" + e.Name}
			contents := func() map[string]map[string][]byte {
				contents := map[string]map[string][]byte{}
				for _, name := range names {
					contents[name] = getSecret(ctx, namespace, name).Data
				}
				return contents
			}
			before := contents()
			for _, name := range names {
				Expect(before[name]).NotTo(BeEmpty())
			}

			By("reconciling the object without changing its specification")
			for i := 0; i < 3; i++ {
				_, err := reconciledStatus(ctx, e)()
				Expect(err).NotTo(HaveOccurred())
			}

			By("changing the number of replicas")
			var current kubernetesimalv1alpha1.Etcd
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch := client.MergeFrom(current.DeepCopy())
			replicas := int32(3)
			current.Spec.Replicas = &replicas
			Expect(k8sClient.Patch(ctx, &current, patch)).To(Succeed())
			// The status repeats the number, which shows that the operator has reconciled the change.
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(HaveField("Replicas", int32(3)))
			Expect(contents()).To(Equal(before))

			By("changing the version")
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch = client.MergeFrom(current.DeepCopy())
			version := "3.5.6"
			current.Spec.Version = &version
			Expect(k8sClient.Patch(ctx, &current, patch)).To(Succeed())
			// Nothing in the status of the Etcd object shows the version. The template of the members does, in
			// the object through which the operator manages them, and it changes when the operator has reconciled.
			Eventually(func() (string, error) {
				var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
				err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)
				return deployment.Spec.Template.Spec.Version, err
			}, timeout, interval).Should(Equal("3.5.6"))
			Expect(contents()).To(Equal(before))

			Consistently(contents, 3*time.Second, interval).Should(Equal(before))
		})
	})

	Describe("virtual machines", func() {
		It("[ETCD-022] boots members from a copy of the image, which they share and do not write to", func() {
			// The claim of the image. Nothing binds it in envtest, and the operator does not need it to be bound.
			image := corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: bootImage},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
			}
			Expect(k8sClient.Create(ctx, &image)).To(Succeed())

			e := newEtcd(ctx, namespace)
			node, address := waitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)

			// A cluster that has been ready gets a second member, see the known limitations of the specification.
			// The virtual machines of both then exist at the same time.
			answerForMember(memberAddress)
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			answerForCluster(node, memberAddress, getClusterAddress(ctx, e))

			var vmis kubevirtv1.VirtualMachineInstanceList
			Eventually(func() ([]kubevirtv1.VirtualMachineInstance, error) {
				err := k8sClient.List(ctx, &vmis, client.InNamespace(namespace))
				return vmis.Items, err
			}, timeout, interval).Should(HaveLen(2))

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
					Expect(volume.Ephemeral.PersistentVolumeClaim.ClaimName).To(Equal(bootImage))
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
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(&image), &current)).To(Succeed())
			Expect(current.UID).To(Equal(image.UID))
			Expect(current.ResourceVersion).To(Equal(image.ResourceVersion))
			Expect(current.DeletionTimestamp).To(BeNil())
		})

		It("[ETCD-023] [ETCD-024] sets the login password from the Secret, and keeps SSH from accepting it", func() {
			password := corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
				StringData: map[string]string{"password": "correct horse: battery #staple"},
			}
			Expect(k8sClient.Create(ctx, &password)).To(Succeed())

			newEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
				e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
					Key:                  "password",
				}
			})
			node, _ := waitForNode(ctx, namespace)
			config := getCloudConfig(ctx, getVirtualMachine(ctx, node))

			// "password" sets the password of the default user of the image, which is "fedora" for the images that
			// the specification asks for. It would expire at the first login without the setting below.
			Expect(config).To(HaveKeyWithValue("password", "correct horse: battery #staple"))
			Expect(config).To(HaveKeyWithValue("chpasswd", HaveKeyWithValue("expire", false)))

			Expect(config).To(HaveKeyWithValue("ssh_pwauth", false))
		})

		It("[ETCD-023] [ETCD-024] sets no password without a Secret, and keeps SSH from accepting one", func() {
			newEtcd(ctx, namespace)
			node, _ := waitForNode(ctx, namespace)
			config := getCloudConfig(ctx, getVirtualMachine(ctx, node))

			Expect(config).NotTo(HaveKey("password"))
			// The other ways in which a cloud-config can set a password.
			Expect(config).NotTo(HaveKey("users"))
			Expect(config).To(HaveKeyWithValue("chpasswd", Not(Or(HaveKey("list"), HaveKey("users")))))

			Expect(config).To(HaveKeyWithValue("ssh_pwauth", false))
		})
	})

	Describe("the cluster Service", func() {
		It("[ETCD-030] has the name of the object and a port named etcd on port 2379", func() {
			e := newEtcd(ctx, namespace)

			var service corev1.Service
			Eventually(func() error {
				return k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
			}, timeout, interval).Should(Succeed())
			Expect(service.Spec.Ports).To(ContainElement(SatisfyAll(
				HaveField("Name", "etcd"),
				HaveField("Port", int32(2379)),
			)))
		})

		It("[ETCD-033] is named in the status", func() {
			e := newEtcd(ctx, namespace)

			Eventually(etcdStatus(ctx, e), timeout, interval).
				Should(HaveField("ServiceRef", Equal(&corev1.LocalObjectReference{Name: e.Name})))

			var service corev1.Service
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)).To(Succeed())
		})
	})

	Describe("status", func() {
		It("[ETCD-040] counts the members that are ready", func() {
			e := newEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
				replicas := int32(3)
				e.Spec.Replicas = &replicas
			})
			first, address := waitForNode(ctx, namespace)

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
			etcdCluster.AnswerHealth(func(address string) (bool, error) {
				mu.Lock()
				defer mu.Unlock()
				return healthy[address], nil
			})
			haveReadyReplicas := func(n int32) OmegaMatcher { return HaveField("ReadyReplicas", n) }

			By("having no member that is ready")
			Eventually(nodeStatus(ctx, first), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))
			Consistently(reconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(0))

			By("having one member that is ready")
			answer(fmt.Sprintf("%s:2379", address))
			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(haveReadyReplicas(1))

			// notAnswered waits for a member that the operator added and that the fake etcd does not answer for yet,
			// and returns its address. The operator adds the next member only after the previous one is ready
			// (ETCD-025), so there is one such member at a time.
			notAnswered := func() string {
				var found string
				EventuallyWithOffset(1, func() (string, error) {
					var nodes kubernetesimalv1alpha1.EtcdNodeList
					if err := k8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
						return "", err
					}
					found = ""
					for i := range nodes.Items {
						node := &nodes.Items[i]
						if node.Name == first.Name || node.Status.PeerServiceRef == nil {
							continue
						}
						var service corev1.Service
						if err := k8sClient.Get(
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
				}, timeout, interval).ShouldNot(BeEmpty())
				return found
			}

			By("having more members, of which still one is ready")
			// The operator starts the other members once the cluster has been ready.
			answer(getClusterAddress(ctx, e))
			second := notAnswered()
			Consistently(reconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(1))

			By("having two members that are ready")
			answer(second)
			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(haveReadyReplicas(2))
			Consistently(reconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(2))

			By("having three members that are ready")
			answer(notAnswered())
			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(haveReadyReplicas(3))
			Consistently(reconciledStatus(ctx, e), 3*time.Second, time.Second).Should(haveReadyReplicas(3))
		})

		It("[ETCD-043] reports the phase Deleting once its deletion is requested, when it has not been ready", func() {
			e := newEtcd(ctx, namespace)
			waitForNode(ctx, namespace)

			statuses, stop := observedStatuses(ctx, e)
			defer stop()
			Expect(k8sClient.Delete(ctx, e)).To(Succeed())

			Eventually(statuses, timeout, interval).
				Should(ContainElement(HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting)))
		})

		It("[ETCD-043] [ETCD-044] reports Running when it is ready and all members are, and Deleting once deleted", func() {
			e := newEtcd(ctx, namespace)
			node, address := waitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)

			answerForMember(memberAddress)
			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(HaveField("ReadyReplicas", int32(1)))
			answerForCluster(node, memberAddress, getClusterAddress(ctx, e))

			Eventually(etcdStatus(ctx, e), timeout, interval).Should(SatisfyAll(
				haveReady(corev1.ConditionTrue),
				HaveField("ReadyReplicas", int32(1)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
			))

			By("requesting the deletion of an object whose phase would be Running")
			statuses, stop := observedStatuses(ctx, e)
			defer stop()
			Expect(k8sClient.Delete(ctx, e)).To(Succeed())

			Eventually(statuses, timeout, interval).Should(ContainElement(SatisfyAll(
				haveReady(corev1.ConditionTrue),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting),
			)))
		})

		It("[ETCD-043] [ETCD-045] reports Error when all members are ready and it is not, and Deleting once deleted", func() {
			e := newEtcd(ctx, namespace)
			_, address := waitForNode(ctx, namespace)

			answerForMember(fmt.Sprintf("%s:2379", address))

			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(SatisfyAll(
				haveReady(corev1.ConditionFalse),
				HaveField("ReadyReplicas", int32(1)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
			))

			By("requesting the deletion of an object whose phase would be Error")
			statuses, stop := observedStatuses(ctx, e)
			defer stop()
			Expect(k8sClient.Delete(ctx, e)).To(Succeed())

			Eventually(statuses, timeout, interval).Should(ContainElement(SatisfyAll(
				haveReady(corev1.ConditionFalse),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseDeleting),
			)))
		})

		It("[ETCD-045] [ETCD-046] reports Creating while members are missing, and Error once it was ready and is not",
			func() {
				// Two replicas, of which the operator starts one before the cluster has been ready. The fake etcd
				// answers for that one only, so the number of ready members stays below two.
				e := newEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
					replicas := int32(2)
					e.Spec.Replicas = &replicas
				})
				node, address := waitForNode(ctx, namespace)
				memberAddress := fmt.Sprintf("%s:2379", address)
				clusterAddress := getClusterAddress(ctx, e)

				By("being ready with a member missing")
				answerForMember(memberAddress)
				Eventually(nodeStatus(ctx, node), timeout, interval).
					Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
				// The health check of the cluster succeeds, and its member list does not answer. The operator
				// checks a cluster again after five seconds while its members are not healthy, and after three
				// minutes otherwise, which is longer than this test waits for the next step.
				etcdCluster.AnswerHealth(func(address string) (bool, error) {
					return address == memberAddress || address == clusterAddress, nil
				})

				Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(SatisfyAll(
					haveReady(corev1.ConditionTrue),
					HaveField("ReadyReplicas", BeNumerically("<", 2)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
				))

				By("not being ready any more")
				answerForMember(memberAddress)

				Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(SatisfyAll(
					haveReady(corev1.ConditionFalse),
					HaveField("ReadyReplicas", BeNumerically("<", 2)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
				))
			})

		It("[ETCD-046] reports the phase Creating while it has not been ready and members are missing", func() {
			e := newEtcd(ctx, namespace)
			node, _ := waitForNode(ctx, namespace)
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			Consistently(reconciledStatus(ctx, e), 3*time.Second, time.Second).Should(SatisfyAll(
				Not(haveReady(corev1.ConditionTrue)),
				HaveField("ReadyReplicas", int32(0)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
			))
		})
	})

	Describe("staying in operation", func() {
		// The operator tries a failed write again after a delay that grows with every failure, so the first few
		// attempts follow each other within a second.
		attemptsOf := func(kind string) func() int {
			return func() int { return writes.Attempts(namespace, kind) }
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
			It(fmt.Sprintf("[ETCD-080] tries again until it can create a %s, and keeps its status meanwhile", kind), func() {
				writes.Fail(namespace, kind)
				e := newEtcd(ctx, namespace)

				By("failing to create the object, more than once")
				Eventually(attemptsOf(kind), timeout, interval).Should(BeNumerically(">=", 2))
				// What the operator did before the write that fails is in the status, and nothing after it.
				Eventually(etcdStatus(ctx, e), timeout, interval).Should(SatisfyAll(status, haveBeenProbed()))
				before, err := etcdStatus(ctx, e)()
				Expect(err).NotTo(HaveOccurred())

				attempts := writes.Attempts(namespace, kind)
				Eventually(attemptsOf(kind), timeout, interval).Should(BeNumerically(">=", attempts+2))
				Expect(etcdStatus(ctx, e)()).To(Equal(before))

				By("creating the object once it can, without a change to the Etcd object")
				writes.Reset()
				waitForNode(ctx, namespace)
			})
		}

		It("[ETCD-080] tries again until it can update the EndpointSlice, and keeps its status meanwhile", func() {
			e := newEtcd(ctx, namespace)
			node, address := waitForNode(ctx, namespace)
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// The EndpointSlice of the cluster Service lists the member as not ready.
			readyEndpoints := func() ([]bool, error) {
				var slice discoveryv1.EndpointSlice
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &slice); err != nil {
					return nil, err
				}
				var ready []bool
				for _, endpoint := range slice.Endpoints {
					ready = append(ready, endpoint.Conditions.Ready != nil && *endpoint.Conditions.Ready)
				}
				return ready, nil
			}
			Eventually(func() ([]bool, error) {
				if _, err := reconciledStatus(ctx, e)(); err != nil {
					return nil, err
				}
				return readyEndpoints()
			}, timeout, time.Second).Should(Equal([]bool{false}))
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveBeenProbed())
			before, err := etcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.EndpointSliceRef).NotTo(BeNil())

			By("failing to list the member as ready, more than once")
			writes.Fail(namespace, "EndpointSlice")
			answerForMember(fmt.Sprintf("%s:2379", address))
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			_, err = reconciledStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())

			Eventually(attemptsOf("EndpointSlice"), timeout, interval).Should(BeNumerically(">=", 4))
			Expect(etcdStatus(ctx, e)()).To(Equal(before))
			Expect(readyEndpoints()).To(Equal([]bool{false}))

			By("listing the member as ready once it can, without another change to the Etcd object")
			writes.Reset()
			Eventually(readyEndpoints, timeout, interval).Should(Equal([]bool{true}))
		})

		It("[ETCD-080] tries again until it can update its members, and keeps its status meanwhile", func() {
			e := newEtcd(ctx, namespace)
			waitForNode(ctx, namespace)
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveBeenProbed())
			before, err := etcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.ServiceRef).NotTo(BeNil())

			By("failing to apply a new version to the members, more than once")
			writes.Fail(namespace, "EtcdNodeDeployment")
			var current kubernetesimalv1alpha1.Etcd
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			patch := client.MergeFrom(current.DeepCopy())
			version := "3.5.6"
			current.Spec.Version = &version
			Expect(k8sClient.Patch(ctx, &current, patch)).To(Succeed())

			Eventually(attemptsOf("EtcdNodeDeployment"), timeout, interval).Should(BeNumerically(">=", 4))
			Expect(etcdStatus(ctx, e)()).To(Equal(before))

			By("applying the version once it can, without another change to the Etcd object")
			writes.Reset()
			Eventually(func() (string, error) {
				var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
				err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)
				return deployment.Spec.Template.Spec.Version, err
			}, timeout, interval).Should(Equal("3.5.6"))
		})

		It("[ETCD-081] becomes ready while the machine of another cluster does not answer", func() {
			By("having a cluster whose machine accepts a command and never answers it")
			stuckNamespace := newNamespace(ctx)
			kubeVirt.Hold(stuckNamespace)
			newEtcd(ctx, stuckNamespace)
			_, stuckAddress := waitForNode(ctx, stuckNamespace)

			release := make(chan struct{})
			defer close(release)
			machines.Answer(func(call commandCall) error {
				if call.Address == stuckAddress {
					<-release
					return errors.New("unable to complete a command: the test let go of the machine")
				}
				return nil
			})
			Expect(kubeVirt.Release(ctx, stuckNamespace)).To(Succeed())
			Eventually(func() []commandCall { return machines.CallsTo(stuckAddress) }, timeout, interval).
				ShouldNot(BeEmpty())

			By("creating another cluster")
			e := newEtcd(ctx, namespace)
			node, address := waitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)
			answerForMember(memberAddress)
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			answerForCluster(node, memberAddress, getClusterAddress(ctx, e))

			Eventually(reconciledStatus(ctx, e), timeout, time.Second).Should(SatisfyAll(
				haveReady(corev1.ConditionTrue),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
			))

			// The first cluster was stuck the whole time.
			Expect(machines.CallsTo(stuckAddress)).To(HaveLen(1))
		})

		It("gives the downloads in the scripts of a machine a time limit", func() {
			newEtcd(ctx, namespace)
			node, _ := waitForNode(ctx, namespace)
			config := getCloudConfig(ctx, getVirtualMachine(ctx, node))

			files, ok := config["write_files"].([]any)
			Expect(ok).To(BeTrue(), "the cloud-config writes no files")
			var scripts int
			for _, entry := range files {
				file, ok := entry.(map[string]any)
				Expect(ok).To(BeTrue())
				path, _ := file["path"].(string)
				if !strings.HasSuffix(path, ".sh") {
					continue
				}
				scripts++
				content, _ := file["content"].(string)
				script, err := base64.StdEncoding.DecodeString(content)
				Expect(err).NotTo(HaveOccurred())

				for _, line := range strings.Split(string(script), "\n") {
					if !strings.Contains(line, "curl ") {
						continue
					}
					Expect(line).To(ContainSubstring("--connect-timeout "), "in %s", path)
					Expect(line).To(ContainSubstring("--max-time "), "in %s", path)
				}
			}
			Expect(scripts).To(Equal(3))
		})
	})
})
