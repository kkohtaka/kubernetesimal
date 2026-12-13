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

package members

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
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

var _ = Describe("The SSH host keys of members", func() {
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

	It("[ETCD-090] [ETCD-091] give the virtual machine an Ed25519 host key, whose public key is in the Secret "+
		"ssh-host-keypair-<member>", func() {
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)

		hostKey := harness.HostKeyOfVirtualMachine(ctx, node)

		secret := harness.GetSecret(ctx, namespace, harness.HostKeySecretName(node))
		Expect(harness.HostKeyOfSecret(secret).Marshal()).To(Equal(hostKey.Marshal()),
			"the Secret does not hold the host key that the virtual machine is given")

		// The key was generated before the virtual machine was created: it is in the user data that the machine was
		// created with, and the Secret that holds it is not younger than the machine.
		vmi := harness.GetVirtualMachine(ctx, node)
		Expect(secret.CreationTimestamp.Time).NotTo(BeTemporally(">", vmi.CreationTimestamp.Time))
	})

	It("[ETCD-090] [ETCD-091] differ between the members of a cluster and between clusters", func() {
		// The operator replaces the first member of a new cluster once (ETCD-065), and it can do that after the cluster
		// has reached its size, so the test waits until that is over.
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		members := m.Members()
		Expect(members).To(HaveLen(3))
		// The EtcdNode of the first member goes last when it is replaced, after its virtual machine.
		var nodes []kubernetesimalv1alpha1.EtcdNode
		Eventually(func() []string {
			nodes = harness.ListEtcdNodes(ctx, namespace)
			names := make([]string, 0, len(nodes))
			for i := range nodes {
				names = append(names, nodes[i].Name)
			}
			return names
		}, harness.Timeout, harness.Interval).Should(ConsistOf(members),
			"the EtcdNodes are not the members of the cluster")

		otherNamespace := harness.NewNamespace(ctx)
		harness.NewEtcd(ctx, otherNamespace)
		otherNode, _ := harness.WaitForNode(ctx, otherNamespace)
		nodes = append(nodes, *otherNode)

		seen := map[string]string{}
		for i := range nodes {
			node := &nodes[i]
			hostKey := harness.HostKeyOfVirtualMachine(ctx, node)
			secret := harness.GetSecret(ctx, node.Namespace, harness.HostKeySecretName(node))
			Expect(harness.HostKeyOfSecret(secret).Marshal()).To(Equal(hostKey.Marshal()),
				"the Secret of the member %s/%s does not hold the host key of its virtual machine",
				node.Namespace, node.Name)

			fingerprint := ssh.FingerprintSHA256(hostKey)
			Expect(seen).NotTo(HaveKey(fingerprint), "the members %s and %s/%s have the same host key",
				seen[fingerprint], node.Namespace, node.Name)
			seen[fingerprint] = fmt.Sprintf("%s/%s", node.Namespace, node.Name)
		}
	})

	It("[ETCD-091] keep their Secret unchanged while the member exists, and delete it with the member", func() {
		e := harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

		before := harness.GetSecret(ctx, namespace, harness.HostKeySecretName(node))
		Expect(before.Data).NotTo(BeEmpty())
		unchanged := func() (*corev1.Secret, error) {
			var current corev1.Secret
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(before), &current)
			return &current, err
		}
		beUnchanged := SatisfyAll(
			HaveField("UID", before.UID),
			HaveField("ResourceVersion", before.ResourceVersion),
			HaveField("Data", Equal(before.Data)),
		)

		By("reconciling the member again")
		for i := 0; i < 3; i++ {
			harness.ReconcileNode(ctx, node)
		}
		Consistently(unchanged, 3*time.Second, harness.Interval).Should(beUnchanged)

		By("restarting the operator")
		harness.RestartManager()
		harness.ReconcileNode(ctx, node)
		Consistently(unchanged, 3*time.Second, harness.Interval).Should(beUnchanged)

		By("deleting the member")
		// The cluster lets the member leave, so that the member goes as soon as the operator lets it.
		cluster := harness.GetClusterAddress(ctx, e)
		harness.EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
			if address != cluster {
				return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
			}
			return []etcdclient.Member{{ID: 1, Name: node.Name}}, nil
		})
		harness.EtcdCluster.AnswerMemberRemove(func(string, uint64) error { return nil })
		Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(func() bool {
			var current kubernetesimalv1alpha1.EtcdNode
			return apierrors.IsNotFound(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current))
		}, harness.Timeout, harness.Interval).Should(BeTrue(), "the member is not deleted")
		Eventually(func() bool {
			var current corev1.Secret
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: before.Name}, &current)
			return apierrors.IsNotFound(err)
		}, harness.Timeout, harness.Interval).Should(BeTrue(), "the Secret of the deleted member is still there")
	})
})
