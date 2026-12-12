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

package harness

import (
	"context"
	"time"

	"github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// HostKeySecretName is the name of the Secret that holds the host key of a member.
func HostKeySecretName(node *kubernetesimalv1alpha1.EtcdNode) string {
	return "ssh-host-keypair-" + node.Name
}

// HostKeyOfVirtualMachine returns the host key that the virtual machine of a member is given in its cloud-config.
// It fails unless the cloud-config gives exactly one host key, of the type Ed25519, with the matching public key,
// and has cloud-init remove every host key that the machine had before.
func HostKeyOfVirtualMachine(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) ssh.PublicKey {
	config := GetCloudConfig(ctx, GetVirtualMachine(ctx, node))

	// Without it, a key that the image brought along would stay next to the one of the operator.
	gomega.ExpectWithOffset(1, config).To(gomega.HaveKeyWithValue("ssh_deletekeys", true))

	gomega.ExpectWithOffset(1, config).To(gomega.HaveKey("ssh_keys"))
	keys, ok := config["ssh_keys"].(map[string]any)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "ssh_keys is not a map: %v", config["ssh_keys"])
	gomega.ExpectWithOffset(1, keys).
		To(gomega.HaveLen(2), "the cloud-config gives other host keys than one of the type Ed25519")
	gomega.ExpectWithOffset(1, keys).To(gomega.HaveKey("ed25519_private"))
	gomega.ExpectWithOffset(1, keys).To(gomega.HaveKey("ed25519_public"))

	privateKey, ok := keys["ed25519_private"].(string)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue())
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred(), "the private host key cannot be read")
	gomega.ExpectWithOffset(1, signer.PublicKey().Type()).To(gomega.Equal(ssh.KeyAlgoED25519))

	publicKey, ok := keys["ed25519_public"].(string)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue())
	parsed, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred(), "the public host key cannot be read")
	gomega.ExpectWithOffset(1, rest).To(gomega.BeEmpty())
	gomega.ExpectWithOffset(1, parsed.Marshal()).To(gomega.Equal(signer.PublicKey().Marshal()),
		"the public host key does not match the private one")

	return signer.PublicKey()
}

// HostKeyOfSecret returns the public key in the Secret of ETCD-091 of a member, which has to be one line of an
// authorized_keys file.
func HostKeyOfSecret(secret *corev1.Secret) ssh.PublicKey {
	gomega.ExpectWithOffset(1, secret.Data).To(gomega.HaveKey("ssh-publickey"))
	publicKey, _, _, rest, err := ssh.ParseAuthorizedKey(secret.Data["ssh-publickey"])
	gomega.ExpectWithOffset(1, err).
		NotTo(gomega.HaveOccurred(), "ssh-publickey is not a line of an authorized_keys file")
	gomega.ExpectWithOffset(1, rest).To(gomega.BeEmpty(), "ssh-publickey is more than one line")
	return publicKey
}

// ListEtcdNodes returns the EtcdNode objects of a namespace.
func ListEtcdNodes(ctx context.Context, namespace string) []kubernetesimalv1alpha1.EtcdNode {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	gomega.ExpectWithOffset(1, K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(gomega.Succeed())
	return nodes.Items
}

// ReconcileNode asks the operator to reconcile an EtcdNode, by changing an annotation.
func ReconcileNode(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) {
	var current kubernetesimalv1alpha1.EtcdNode
	gomega.ExpectWithOffset(1, K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current)).To(gomega.Succeed())
	patch := client.MergeFrom(current.DeepCopy())
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations["test.kubernetesimal.kkohtaka.org/reconcile"] = time.Now().Format(time.RFC3339Nano)
	gomega.ExpectWithOffset(1, K8sClient.Patch(ctx, &current, patch)).To(gomega.Succeed())
}
