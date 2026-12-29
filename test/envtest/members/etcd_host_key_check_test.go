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
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	kssh "github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests claim ETCD-092 and ETCD-093 of docs/specs/etcd/spec.md: the operator runs commands on the virtual
// machine of a member only after its SSH server proved that it holds the host key of the member, and a member whose
// SSH server does not, or that has no host key, is not set up. The tests of ETCD-094 are with the tests of removing
// members and of deleting clusters.
//
// envtest runs no virtual machine and no SSH server. The fake command runner records the host key that the operator
// expects of each machine, and the tests make a real SSH handshake with it against an SSH server in the test process.

// hostSignerOfVirtualMachine returns the private host key that the virtual machine of a member is given in its
// cloud-config, which is what its SSH server presents.
func hostSignerOfVirtualMachine(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) ssh.Signer {
	harness.HostKeyOfVirtualMachine(ctx, node)
	config := harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node))
	keys, ok := config["ssh_keys"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue())
	privateKey, ok := keys["ed25519_private"].(string)
	ExpectWithOffset(1, ok).To(BeTrue())
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return signer
}

// newHostSigner returns a new Ed25519 host key, which no member has.
func newHostSigner() ssh.Signer {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	signer, err := ssh.NewSignerFromKey(privateKey)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return signer
}

// sshServer is an SSH server in the test process. It presents one host key, lets in one login key, records every
// attempt to authenticate and every command, and answers every command with success.
type sshServer struct {
	host string
	port int

	mu       sync.Mutex
	auths    int
	commands []string
}

func (s *sshServer) authAttempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.auths
}

func (s *sshServer) recordedCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

// sshListeners are the listeners of the SSH servers that a test started, which closeSSHServers closes.
var (
	sshListenersMu sync.Mutex
	sshListeners   []net.Listener
)

// closeSSHServers stops the SSH servers that a test started.
func closeSSHServers() {
	sshListenersMu.Lock()
	defer sshListenersMu.Unlock()
	for _, listener := range sshListeners {
		_ = listener.Close()
	}
	sshListeners = nil
}

// startSSHServer starts an SSH server, which runs until closeSSHServers is called.
func startSSHServer(hostKey ssh.Signer, loginKey ssh.PublicKey) *sshServer {
	s := &sshServer{}
	config := &ssh.ServerConfig{
		AuthLogCallback: func(ssh.ConnMetadata, string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.auths++
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), loginKey.Marshal()) {
				return nil, errors.New("unknown public key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	config.AddHostKey(hostKey)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	sshListenersMu.Lock()
	sshListeners = append(sshListeners, listener)
	sshListenersMu.Unlock()
	addr, ok := listener.Addr().(*net.TCPAddr)
	ExpectWithOffset(1, ok).To(BeTrue())
	s.host, s.port = addr.IP.String(), addr.Port

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn, config)
		}
	}()
	return s
}

func (s *sshServer) serve(conn net.Conn, config *ssh.ServerConfig) {
	defer func() { _ = conn.Close() }()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			return
		}
		for request := range channelRequests {
			var payload struct{ Command string }
			if request.Type != "exec" || ssh.Unmarshal(request.Payload, &payload) != nil {
				_ = request.Reply(false, nil)
				continue
			}
			s.mu.Lock()
			s.commands = append(s.commands, payload.Command)
			s.mu.Unlock()
			_ = request.Reply(true, nil)
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	}
}

// loginKeyOf returns the public key of the private key that the operator logged in with.
func loginKeyOf(call harness.CommandCall) ssh.PublicKey {
	signer, err := ssh.ParsePrivateKey(call.PrivateKey)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return signer.PublicKey()
}

var _ = Describe("Checking the SSH host keys of members", func() {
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
		closeSSHServers()
		harness.ResetFakes()
	})

	It("[ETCD-092] runs commands only on an SSH server that proves that it holds the host key of the member", func() {
		harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

		calls := harness.Machines.CallsTo(address)
		Expect(calls).NotTo(BeEmpty())
		hostKey := harness.HostKeyOfSecret(harness.GetSecret(ctx, namespace, harness.HostKeySecretName(node)))
		for _, call := range calls {
			expected, _, _, rest, err := ssh.ParseAuthorizedKey(call.HostKey)
			Expect(err).NotTo(HaveOccurred(), "the operator expected no host key, or one that cannot be read")
			Expect(rest).To(BeEmpty())
			Expect(expected.Marshal()).To(Equal(hostKey.Marshal()),
				"the operator expected another host key than the one of the member")
		}

		otherNamespace := harness.NewNamespace(ctx)
		harness.NewEtcd(ctx, otherNamespace)
		otherNode, _ := harness.WaitForNode(ctx, otherNamespace)

		call := calls[0]
		run := func(s *sshServer) error {
			return kssh.NewRunner().Run(ctx, call.User, call.PrivateKey, call.HostKey, s.host, s.port, call.Command, nil)
		}

		By("connecting to a server with the host key of the member")
		own := startSSHServer(hostSignerOfVirtualMachine(ctx, node), loginKeyOf(call))
		Expect(run(own)).To(Succeed())
		Expect(own.recordedCommands()).To(Equal([]string{call.Command}))

		for _, server := range []struct {
			name    string
			hostKey ssh.Signer
		}{
			{name: "the host key of another member", hostKey: hostSignerOfVirtualMachine(ctx, otherNode)},
			{name: "a host key of no member", hostKey: newHostSigner()},
		} {
			By("connecting to a server with " + server.name)
			s := startSSHServer(server.hostKey, loginKeyOf(call))
			err := run(s)
			Expect(err).To(HaveOccurred())
			var hostKeyErr *kssh.HostKeyError
			Expect(errors.As(err, &hostKeyErr)).To(BeTrue(), "got %v", err)
			Expect(s.authAttempts()).To(BeZero(), "the operator tried to authenticate to the server")
			Expect(s.recordedCommands()).To(BeEmpty())
		}
	})

	It("[ETCD-093] does not set up a member whose SSH server presents another host key, and sets it up once it "+
		"presents the right one", func() {
		harness.Machines.Answer(harness.HostKeyMismatch)
		e := harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)
		// The member starts the cluster. An Etcd object whose cluster answered as healthy before its first member was
		// created has become ready once, and its first member would be created to join a cluster instead, which no
		// fake etcd here lets join. So etcd answers only from now on.
		Expect(node.Spec.AsFirstNode).To(BeTrue(), "the member was created to join a cluster")
		// etcd would answer, so that only the SSH server keeps the member from being ready.
		harness.EtcdCluster.AnswerHealth(func(string) (bool, error) { return true, nil })

		// The operator tries again.
		Eventually(func() int { return len(harness.Machines.CallsTo(address)) }, harness.Timeout, harness.Interval).
			Should(BeNumerically(">=", 2))
		Consistently(harness.NodeStatus(ctx, node), 3*time.Second, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeFalse()),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeFalse()),
		))
		Expect(harness.ReconciledStatus(ctx, e)()).To(HaveField("ReadyReplicas", int32(0)))

		harness.Machines.Answer(nil)

		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()),
		))
		Eventually(
			harness.ReconciledStatus(ctx, e),
			harness.Timeout,
			time.Second,
		).Should(HaveField("ReadyReplicas", int32(1)))
	})

	It("[ETCD-093] does not log in to a member that has a virtual machine and no Secret of its host key, and creates "+
		"no new key", func() {
		// The virtual machine exists and does not run yet, so that the operator has not logged in to it.
		harness.KubeVirt.Hold(namespace)
		harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)
		harness.GetVirtualMachine(ctx, node)

		secret := harness.GetSecret(ctx, namespace, harness.HostKeySecretName(node))
		Expect(harness.K8sClient.Delete(ctx, secret)).To(Succeed())
		secretIsGone := func() bool {
			var current corev1.Secret
			return apierrors.IsNotFound(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(secret), &current))
		}
		Eventually(secretIsGone, harness.Timeout, harness.Interval).Should(BeTrue())

		Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
		harness.ReconcileNode(ctx, node)

		Consistently(
			func() []harness.CommandCall { return harness.Machines.CallsTo(address) },
			5*time.Second,
			harness.Interval,
		).
			Should(BeEmpty(), "the operator logged in to the member")
		Expect(secretIsGone()).To(BeTrue(), "the operator created a new host key")
		Expect(harness.NodeStatus(ctx, node)()).
			To(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeFalse()))
	})
})
