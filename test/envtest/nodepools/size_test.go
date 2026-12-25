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


package nodepools

import (
	"context"
	"crypto/ed25519"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These specs claim NP-088, the SSH key pair of a node pool, and NP-090, creating nodes up to the desired number.

var _ = Describe("The SSH key pair of a node pool", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[NP-088] is an Ed25519 key pair in a Secret of the type kubernetes.io/ssh-auth, which does not change", func() {
		pool := newPool(ctx, namespace, 1, containerDisk(nodeImage))

		secret := harness.GetSecret(ctx, namespace, pool.Name+"-ssh-keypair")
		Expect(secret.Type).To(Equal(corev1.SecretTypeSSHAuth))
		Expect(secret.Data).To(SatisfyAll(
			HaveLen(2),
			HaveKey(corev1.SSHAuthPrivateKey),
			HaveKey("ssh-publickey"),
		))

		privateKey, err := ssh.ParseRawPrivateKey(secret.Data[corev1.SSHAuthPrivateKey])
		Expect(err).NotTo(HaveOccurred())
		Expect(privateKey).To(BeAssignableToTypeOf(&ed25519.PrivateKey{}))
		publicKey, _, _, rest, err := ssh.ParseAuthorizedKey(secret.Data["ssh-publickey"])
		Expect(err).NotTo(HaveOccurred())
		Expect(rest).To(BeEmpty(), "ssh-publickey holds more than one line of an authorized_keys file")
		Expect(publicKey.Type()).To(Equal(ssh.KeyAlgoED25519))
		signer, err := ssh.NewSignerFromKey(privateKey)
		Expect(err).NotTo(HaveOccurred())
		Expect(publicKey.Marshal()).To(Equal(signer.PublicKey().Marshal()),
			"ssh-publickey is not the public key of ssh-privatekey")

		// Changes of the NodePool object, which the operator reconciles, leave the Secret as it is.
		scale(ctx, pool, 2)
		scale(ctx, pool, 1)
		Consistently(func() (*corev1.Secret, error) {
			var current corev1.Secret
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: secret.Name}, &current)
			return &current, err
		}, noProgressFor, harness.Interval).Should(SatisfyAll(
			HaveField("ResourceVersion", secret.ResourceVersion),
			HaveField("Data", Equal(secret.Data)),
		))
	})
})

var _ = Describe("Changing the size of a node pool", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[NP-090] creates the missing nodes without waiting for them to become ready, and keeps the nodes that exist",
		func() {
			pool, names := readyPool(ctx, namespace, 1)
			first, err := machineUIDs(ctx, pool)()
			Expect(err).NotTo(HaveOccurred())

			scale(ctx, pool, 3)
			// Both new nodes exist before either of them is ready: the test makes neither of them ready.
			Eventually(machineNames(ctx, pool), within, harness.Interval).Should(HaveLen(3))
			Expect(machineUIDs(ctx, pool)()).To(HaveKeyWithValue(names[0], first[names[0]]))
			Eventually(poolStatus(ctx, pool), within, harness.Interval).Should(SatisfyAll(
				haveCounts(3, 1),
				haveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, Not(ContainSubstring(names[0]))),
			))
		})

	It("[NP-090] creates and removes no node when the NodePool object is updated without a change of spec.replicas",
		func() {
			pool, _ := readyPool(ctx, namespace, 2)
			before, err := machineUIDs(ctx, pool)()
			Expect(err).NotTo(HaveOccurred())
			nodesBefore, err := workerNodes(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())

			// The same manifest, applied again, and a change of the metadata only.
			changePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
				p.Spec = *pool.Spec.DeepCopy()
			})
			changePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
				p.Labels = map[string]string{"test.kubernetesimal.kkohtaka.org/changed": "true"}
			})
			Consistently(machineUIDs(ctx, pool), noProgressFor, harness.Interval).Should(Equal(before))
			Expect(workerNodes(ctx, namespace)()).To(Equal(nodesBefore))
		})
})
