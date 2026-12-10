/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim ETCD-090 and ETCD-091 of docs/specs/etcd/spec.md: every member gets an SSH host key of its own,
// which the operator generates, keeps in a Secret, and gives to the virtual machine.
//
// envtest runs no virtual machine, so what the SSH server of a member presents is read from what decides it: the
// cloud-config that the virtual machine boots with. That cloud-init installs the key, and that the image's SSH
// server presents it, is shown by the end-to-end tests.

// hostKeySecretName is the name of the Secret that holds the host key of a member.
func hostKeySecretName(node *kubernetesimalv1alpha1.EtcdNode) string {
	return "ssh-host-keypair-" + node.Name
}

// hostKeyOfVirtualMachine returns the host key that the virtual machine of a member is given in its cloud-config.
// It fails unless the cloud-config gives exactly one host key, of the type Ed25519, with the matching public key,
// and has cloud-init remove every host key that the machine had before.
func hostKeyOfVirtualMachine(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) ssh.PublicKey {
	config := getCloudConfig(ctx, getVirtualMachine(ctx, node))

	// Without it, a key that the image brought along would stay next to the one of the operator.
	ExpectWithOffset(1, config).To(HaveKeyWithValue("ssh_deletekeys", true))

	ExpectWithOffset(1, config).To(HaveKey("ssh_keys"))
	keys, ok := config["ssh_keys"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "ssh_keys is not a map: %v", config["ssh_keys"])
	ExpectWithOffset(1, keys).To(HaveLen(2), "the cloud-config gives other host keys than one of the type Ed25519")
	ExpectWithOffset(1, keys).To(HaveKey("ed25519_private"))
	ExpectWithOffset(1, keys).To(HaveKey("ed25519_public"))

	privateKey, ok := keys["ed25519_private"].(string)
	ExpectWithOffset(1, ok).To(BeTrue())
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the private host key cannot be read")
	ExpectWithOffset(1, signer.PublicKey().Type()).To(Equal(ssh.KeyAlgoED25519))

	publicKey, ok := keys["ed25519_public"].(string)
	ExpectWithOffset(1, ok).To(BeTrue())
	parsed, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the public host key cannot be read")
	ExpectWithOffset(1, rest).To(BeEmpty())
	ExpectWithOffset(1, parsed.Marshal()).To(Equal(signer.PublicKey().Marshal()),
		"the public host key does not match the private one")

	return signer.PublicKey()
}

// hostKeyOfSecret returns the public key in the Secret of ETCD-091 of a member, which has to be one line of an
// authorized_keys file.
func hostKeyOfSecret(secret *corev1.Secret) ssh.PublicKey {
	ExpectWithOffset(1, secret.Data).To(HaveKey("ssh-publickey"))
	publicKey, _, _, rest, err := ssh.ParseAuthorizedKey(secret.Data["ssh-publickey"])
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "ssh-publickey is not a line of an authorized_keys file")
	ExpectWithOffset(1, rest).To(BeEmpty(), "ssh-publickey is more than one line")
	return publicKey
}

// listEtcdNodes returns the EtcdNode objects of a namespace.
func listEtcdNodes(ctx context.Context, namespace string) []kubernetesimalv1alpha1.EtcdNode {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	ExpectWithOffset(1, k8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(Succeed())
	return nodes.Items
}

// reconcileNode asks the operator to reconcile an EtcdNode, by changing an annotation.
func reconcileNode(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) {
	var current kubernetesimalv1alpha1.EtcdNode
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current)).To(Succeed())
	patch := client.MergeFrom(current.DeepCopy())
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations["test.kubernetesimal.kkohtaka.org/reconcile"] = time.Now().Format(time.RFC3339Nano)
	ExpectWithOffset(1, k8sClient.Patch(ctx, &current, patch)).To(Succeed())
}

var _ = Describe("The SSH host keys of members", func() {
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

	It("[ETCD-090] [ETCD-091] give the virtual machine an Ed25519 host key, whose public key is in the Secret "+
		"ssh-host-keypair-<member>", func() {
		newEtcd(ctx, namespace)
		node, _ := waitForNode(ctx, namespace)

		hostKey := hostKeyOfVirtualMachine(ctx, node)

		secret := getSecret(ctx, namespace, hostKeySecretName(node))
		Expect(hostKeyOfSecret(secret).Marshal()).To(Equal(hostKey.Marshal()),
			"the Secret does not hold the host key that the virtual machine is given")

		// The key was generated before the virtual machine was created: it is in the user data that the machine was
		// created with, and the Secret that holds it is not younger than the machine.
		vmi := getVirtualMachine(ctx, node)
		Expect(secret.CreationTimestamp.Time).NotTo(BeTemporally(">", vmi.CreationTimestamp.Time))
	})

	It("[ETCD-090] [ETCD-091] differ between the members of a cluster and between clusters", func() {
		buildThreeMembers(ctx, namespace)
		nodes := listEtcdNodes(ctx, namespace)
		Expect(nodes).To(HaveLen(3))

		otherNamespace := newNamespace(ctx)
		newEtcd(ctx, otherNamespace)
		otherNode, _ := waitForNode(ctx, otherNamespace)
		nodes = append(nodes, *otherNode)

		seen := map[string]string{}
		for i := range nodes {
			node := &nodes[i]
			hostKey := hostKeyOfVirtualMachine(ctx, node)
			secret := getSecret(ctx, node.Namespace, hostKeySecretName(node))
			Expect(hostKeyOfSecret(secret).Marshal()).To(Equal(hostKey.Marshal()),
				"the Secret of the member %s/%s does not hold the host key of its virtual machine",
				node.Namespace, node.Name)

			fingerprint := ssh.FingerprintSHA256(hostKey)
			Expect(seen).NotTo(HaveKey(fingerprint), "the members %s and %s/%s have the same host key",
				seen[fingerprint], node.Namespace, node.Name)
			seen[fingerprint] = fmt.Sprintf("%s/%s", node.Namespace, node.Name)
		}
	})

	It("[ETCD-091] keep their Secret unchanged while the member exists, and delete it with the member", func() {
		e := newEtcd(ctx, namespace)
		node, _ := waitForNode(ctx, namespace)
		Eventually(nodeStatus(ctx, node), timeout, interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

		before := getSecret(ctx, namespace, hostKeySecretName(node))
		Expect(before.Data).NotTo(BeEmpty())
		unchanged := func() (*corev1.Secret, error) {
			var current corev1.Secret
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(before), &current)
			return &current, err
		}
		beUnchanged := SatisfyAll(
			HaveField("UID", before.UID),
			HaveField("ResourceVersion", before.ResourceVersion),
			HaveField("Data", Equal(before.Data)),
		)

		By("reconciling the member again")
		for i := 0; i < 3; i++ {
			reconcileNode(ctx, node)
		}
		Consistently(unchanged, 3*time.Second, interval).Should(beUnchanged)

		By("restarting the operator")
		restartManager()
		reconcileNode(ctx, node)
		Consistently(unchanged, 3*time.Second, interval).Should(beUnchanged)

		By("deleting the member")
		// The cluster lets the member leave, so that the member goes as soon as the operator lets it.
		cluster := getClusterAddress(ctx, e)
		etcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
			if address != cluster {
				return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
			}
			return []etcdclient.Member{{ID: 1, Name: node.Name}}, nil
		})
		etcdCluster.AnswerMemberRemove(func(string, uint64) error { return nil })
		Expect(k8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(func() bool {
			var current kubernetesimalv1alpha1.EtcdNode
			return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current))
		}, timeout, interval).Should(BeTrue(), "the member is not deleted")
		Eventually(func() bool {
			var current corev1.Secret
			err := k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: before.Name}, &current)
			return apierrors.IsNotFound(err)
		}, timeout, interval).Should(BeTrue(), "the Secret of the deleted member is still there")
	})
})
