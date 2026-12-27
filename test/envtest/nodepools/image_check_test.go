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

package nodepools

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim what envtest can show of booting a node and checking its image: NP-020 to NP-022, the check of
// the image; NP-080, the names of the nodes; NP-086, the login user; and NP-087, the host keys. The machines run the
// scripts of the operator on a fake image (package fakeimage), so a spec says what the image has, not what a script
// prints.

// runOnImage makes the machines of the nodes of a NodePool object run every command on an image, from now on. The
// commands of other machines succeed.
func runOnImage(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, image fakeimage.Image) {
	harness.Machines.Answer(func(call harness.CommandCall) error {
		addresses, err := nptest.NodeAddresses(ctx, pool)
		if err != nil {
			return err
		}
		if _, ok := addresses[call.Address]; !ok {
			return nil
		}
		return image.Answer(ctx, call.Stdin)
	})
}

// cloudConfigOf returns the cloud-config that the virtual machine of a node gets: the user data of the Secret that its
// VirtualMachineInstance names.
func cloudConfigOf(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, name string) (string, map[string]any) {
	found, err := nptest.Machines(ctx, pool)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, found).To(HaveKey(name))
	var secretName string
	for _, volume := range found[name].Spec.Volumes {
		if volume.CloudInitNoCloud != nil && volume.CloudInitNoCloud.UserDataSecretRef != nil {
			secretName = volume.CloudInitNoCloud.UserDataSecretRef.Name
		}
	}
	ExpectWithOffset(1, secretName).NotTo(BeEmpty(), "the virtual machine of %s gets no cloud-init data", name)
	var secret corev1.Secret
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: pool.Namespace, Name: secretName},
		&secret)).To(Succeed())
	raw := string(secret.Data["userdata"])
	ExpectWithOffset(1, raw).To(HavePrefix("#cloud-config\n"))
	var config map[string]any
	ExpectWithOffset(1, yaml.Unmarshal([]byte(raw), &config)).To(Succeed())
	return raw, config
}

// keyPairOf returns the Secret <name>-ssh-keypair of a NodePool object.
func keyPairOf(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) *corev1.Secret {
	return harness.WaitForSecret(ctx, pool.Namespace, pool.Name+"-ssh-keypair")
}

// hostKeySecretOf returns the Secret <node>-ssh-host-keypair of a node.
func hostKeySecretOf(ctx context.Context, namespace, name string) *corev1.Secret {
	return harness.WaitForSecret(ctx, namespace, name+"-ssh-host-keypair")
}

var _ = Describe("Checking the image of a node", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// failingPool creates an available control plane and a node pool of one node whose image fails the check, makes
	// the Node object of the node ready, and waits until the node has failed the check.
	failingPool := func(image fakeimage.Image) (*kubernetesimalv1alpha1.NodePool, string) {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		runOnImage(ctx, pool, image)
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)
		EventuallyWithOffset(1, func() (*metav1.Condition, error) {
			node, err := nptest.WorkerNode(ctx, namespace, name)()
			if err != nil {
				return nil, err
			}
			return node.Status.ImageCheck(), nil
		}, nptest.Within, harness.Interval).Should(And(Not(BeNil()), HaveField("Status", metav1.ConditionFalse)))
		return pool, name
	}

	It("[NP-020] makes a node ready only after its virtual machine has passed the check of its image", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		runOnImage(ctx, pool, fakeimage.Good(harness.ControlPlaneVersion))
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()).To(BeNumerically(">=", 1),
			"the node became ready without a check of its image")
	})

	It("[NP-020] does not make a node ready whose kubelet and kubeadm report another version than the control plane, "+
		"even when its Node object is ready", func() {
		pool, name := failingPool(fakeimage.Good("v1.36.0"))

		node, err := nptest.WorkerNode(ctx, namespace, name)()
		Expect(err).NotTo(HaveOccurred())
		Expect(node.Status.ImageCheck().Message).To(SatisfyAll(ContainSubstring("kubelet"), ContainSubstring("kubeadm")))
		Expect(node.Status.ImageCheck().Message).NotTo(ContainSubstring("cgroup"))
		Expect(node.Status.ImageCheck().Message).NotTo(ContainSubstring("containerd"))
		Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, ContainSubstring(name)),
		))
		Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeZero(), "a node that failed the check was joined")
	})

	for _, tc := range []struct {
		what  string
		image fakeimage.Image
		check string
	}{
		{"has cgroup v1", fakeimage.Image{CgroupFS: "tmpfs", Containerd: true,
			KubeletVersion: harness.ControlPlaneVersion, KubeadmVersion: harness.ControlPlaneVersion}, "cgroup"},
		{"has no containerd that answers", fakeimage.Image{CgroupFS: "cgroup2fs",
			KubeletVersion: harness.ControlPlaneVersion, KubeadmVersion: harness.ControlPlaneVersion}, "containerd"},
		{"has no kubelet and no kubeadm", fakeimage.Stock(), "kubelet"},
	} {
		It(fmt.Sprintf("[NP-020] does not make a node ready whose image %s", tc.what), func() {
			pool, name := failingPool(tc.image)

			node, err := nptest.WorkerNode(ctx, namespace, name)()
			Expect(err).NotTo(HaveOccurred())
			Expect(node.Status.ImageCheck().Message).To(ContainSubstring(tc.check))
			Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(nptest.HaveCounts(1, 0))
			Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeZero(), "a node that failed the check was joined")
		})
	}

	It("[NP-021] keeps a node that failed the check, and its virtual machine", func() {
		pool, name := failingPool(fakeimage.Stock())
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		Consistently(nptest.MachineUIDs(ctx, pool), 2*nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
		Expect(nptest.WorkerNode(ctx, namespace, name)()).To(HaveField("Status.Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked),
			HaveField("Status", metav1.ConditionFalse),
		))))
	})

	It("[NP-022] creates no further node from an image while a node from it has failed the check", func() {
		pool, name := failingPool(fakeimage.Stock())

		nptest.Scale(ctx, pool, 3)
		Consistently(nptest.MachineNames(ctx, pool), 2*nptest.NoProgressFor, harness.Interval).Should(Equal([]string{name}))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(HaveLen(1))
	})
})

var _ = Describe("The names, the login user, and the host keys of the nodes", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-080] names each node after its node pool, and gives the virtual machine the name of the node as its host "+
		"name, for a name of 40 characters", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		// The longest name that NP-064 allows, unique in the suite.
		name := strings.Repeat("p", 40-len(namespace)-1) + "-" + namespace
		Expect(name).To(HaveLen(40))
		pool := &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: kubernetesimalv1alpha1.NodePoolSpec{
				ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: nptest.ControlPlaneName},
				Replicas:        ptr.To(int32(3)),
				BootImage:       nptest.ContainerDisk(nptest.NodeImage),
			},
		}
		Expect(harness.K8sClient.Create(ctx, pool)).To(Succeed())

		names := nptest.WaitForMachines(ctx, pool, 3)
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(nodes).To(HaveLen(3))
		label := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
		for _, node := range names {
			Expect(node).To(HavePrefix(name + "-"))
			Expect(len(node)).To(BeNumerically("<=", 63))
			Expect(node).To(MatchRegexp(label.String()))
			Expect(nodes).To(HaveKey(node), "the virtual machine has another name than its node")
			_, config := cloudConfigOf(ctx, pool, node)
			Expect(config).To(HaveKeyWithValue("hostname", node))
		}
	})

	It("[NP-086] gives every node the login user with the key of the node pool alone, and logs in as it with that key "+
		"alone", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 2)
		keyPair := keyPairOf(ctx, pool)

		for _, name := range names {
			raw, config := cloudConfigOf(ctx, pool, name)
			harness.ExpectOnlyTheLoginUser(config, keyPair.Data["ssh-publickey"])
			Expect(config).To(HaveKeyWithValue("ssh_pwauth", false), "the SSH server accepts passwords")
			Expect(raw).NotTo(ContainSubstring("password:"))

			Eventually(nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck), nptest.Within, harness.Interval).
				Should(BeNumerically(">=", 1))
			for _, call := range nptest.CallsToNode(ctx, pool, name) {
				Expect(call.User).To(Equal(harness.LoginUser))
				Expect(call.PrivateKey).To(Equal(keyPair.Data[corev1.SSHAuthPrivateKey]))
			}
		}
	})

	It("[NP-087] gives every node a host key of its own, and runs a command only on a machine that proves that it "+
		"holds it", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 2)

		seen := map[string]string{}
		for _, name := range names {
			secret := hostKeySecretOf(ctx, namespace, name)
			Expect(secret.Type).To(Equal(corev1.SecretTypeSSHAuth))
			hostKey := harness.HostKeyOfSecret(secret)
			Expect(hostKey.Type()).To(Equal(ssh.KeyAlgoED25519))
			fingerprint := ssh.FingerprintSHA256(hostKey)
			Expect(seen).NotTo(HaveKey(fingerprint), "two nodes have the same host key")
			seen[fingerprint] = name

			// The virtual machine gets the key of the Secret, and the operator expects that key of it.
			_, config := cloudConfigOf(ctx, pool, name)
			Expect(config).To(HaveKeyWithValue("ssh_keys", HaveKeyWithValue("ed25519_public",
				strings.TrimSpace(string(secret.Data["ssh-publickey"])))))
			Eventually(nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck), nptest.Within, harness.Interval).
				Should(BeNumerically(">=", 1))
			for _, call := range nptest.CallsToNode(ctx, pool, name) {
				Expect(call.HostKey).To(Equal(secret.Data["ssh-publickey"]))
			}
		}

		// No node has the host key of an etcd member.
		var secrets corev1.SecretList
		Expect(harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace))).To(Succeed())
		for i := range secrets.Items {
			if strings.HasPrefix(secrets.Items[i].Name, "ssh-host-keypair-") {
				Expect(seen).NotTo(HaveKey(ssh.FingerprintSHA256(harness.HostKeyOfSecret(&secrets.Items[i]))),
					"a node has the host key of the etcd member of %s", secrets.Items[i].Name)
			}
		}
	})

	It("[NP-087] does not check a node whose SSH server presents another host key, and tries again", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		harness.Machines.Answer(harness.HostKeyMismatch)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		// Every attempt is refused before any command runs, so the node is neither checked nor ready.
		attempts := nptest.CountCalls(ctx, pool, name, func(harness.CommandCall) bool { return true })
		Eventually(attempts, nptest.Within, harness.Interval).Should(BeNumerically(">=", 2), "the operator did not try again")
		Expect(nptest.WorkerNode(ctx, namespace, name)()).To(HaveField("Status.Conditions", Not(ContainElement(
			HaveField("Type", kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked)))))
		Expect(nptest.PoolStatus(ctx, pool)()).To(nptest.HaveCounts(1, 0))

		// Once the machine proves that it holds its key, the node is checked and becomes ready.
		runOnImage(ctx, pool, fakeimage.Good(harness.ControlPlaneVersion))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(1, 1))
	})
})
