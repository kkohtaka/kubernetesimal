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

package certreport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// This test claims ETCD-223 of docs/specs/etcd/spec.md: an upgrade of the operator from a version without the report
// of a certificate that is not replaced gives every Etcd object the condition and the field within five minutes,
// replaces nothing, and runs no command that ETCD-192 and ETCD-193 do not call for.
//
// The earlier version is played by removing what it did not write, with the operator stopped: the condition
// CertificatesUpToDate and status.certificatesExpirationTime of the Etcd object, and
// status.installedCertificateNotAfter of its EtcdNode objects. Unlike the test of ETCD-211, it serves no schema without
// the fields: the API server prunes the fields of an earlier schema from what it stores, which is what removing them
// leaves as well.

// peerServiceAddressOf returns the address on port 2379 of the peer Service of a member, through which the operator
// reaches its etcd.
func peerServiceAddressOf(ctx context.Context, namespace, member string) string {
	node, err := harness.GetNodeOf(ctx, namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, node.Status.PeerServiceRef).NotTo(BeNil())
	var service corev1.Service
	ExpectWithOffset(1, harness.K8sClient.Get(
		ctx, types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name}, &service,
	)).To(Succeed())
	return net.JoinHostPort(service.Spec.ClusterIP, "2379")
}

// pemOf returns a certificate and its private key in PEM.
func pemOf(certificate tls.Certificate) ([]byte, []byte) {
	key, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
}

// commandCounts returns how many commands the operator has run on the machine of each member so far.
func commandCounts(m *harness.MemberModel) map[string]int {
	counts := map[string]int{}
	for _, name := range m.CalledMembers() {
		counts[name] = len(m.CallsOf(name))
	}
	return counts
}

// uidsOf returns the UIDs of the EtcdNode objects and of the virtual machines of a namespace, by kind and name.
func uidsOf(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		uids := map[string]types.UID{}
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for i := range nodes.Items {
			uids["EtcdNode/"+nodes.Items[i].Name] = nodes.Items[i].UID
		}
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for i := range vmis.Items {
			uids["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
		}
		return uids, nil
	}
}

var _ = Describe("An upgrade from a version without the report of the certificates", func() {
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

	It("[ETCD-223] gives an Etcd object the condition and the field within five minutes, from the certificates "+
		"that were recorded as installed, and replaces nothing", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		Eventually(certificatesCondition(ctx, e), harness.Timeout, harness.Interval).Should(beUpToDate())
		members := m.Members()
		installing := members[1]

		By("making " + installing + " one whose installation was failing when the operator was upgraded")
		// The member presents the certificate that was installed, and its Secret holds new ones, which every
		// installation fails to install.
		recorded, err := harness.MemberTLS(ctx, namespace, installing)()
		Expect(err).NotTo(HaveOccurred())
		presented, err := tls.X509KeyPair(recorded.Data["server.crt"], recorded.Data["server.key"])
		Expect(err).NotTo(HaveOccurred())
		presentedEnd := parseCertificate(recorded.Data["server.crt"]).NotAfter
		harness.EtcdCluster.Present(peerServiceAddressOf(ctx, namespace, installing), presented)
		m.Set(func(m *harness.MemberModel) { m.FailRotations[installing] = 1 << 20 })

		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})

		authority := harness.AuthorityOf(ctx, e)
		names := []string{fmt.Sprintf("%s.%s.svc", installing, namespace), fmt.Sprintf("%s.%s.svc", e.Name, namespace)}
		// The new certificates end before the recorded ones, so that the end that counts tells which were read.
		newEnd := presentedEnd.Add(-day)
		server, serverKey := pemOf(authority.IssueValid(time.Now().Add(-time.Hour), newEnd, names...))
		peer, peerKey := pemOf(authority.IssueValid(time.Now().Add(-time.Hour), newEnd, names...))
		recorded.Data["server.crt"], recorded.Data["server.key"] = server, serverKey
		recorded.Data["peer.crt"], recorded.Data["peer.key"] = peer, peerKey
		Expect(harness.K8sClient.Update(ctx, recorded)).To(Succeed())

		By("removing what the earlier version did not write")
		Eventually(func() error {
			var current kubernetesimalv1alpha1.Etcd
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
				return err
			}
			meta.RemoveStatusCondition(&current.Status.Conditions,
				kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate)
			current.Status.CertificatesExpirationTime = nil
			return harness.K8sClient.Status().Update(ctx, &current)
		}, harness.Timeout, harness.Interval).Should(Succeed())
		for _, node := range harness.ListEtcdNodes(ctx, namespace) {
			Expect(harness.K8sClient.Status().Patch(ctx, &node, client.RawPatch(
				types.MergePatchType, []byte(`{"status":{"installedCertificateNotAfter":null}}`),
			))).To(Succeed())
		}
		status, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(status.CertificatesExpirationTime).To(BeNil())
		Expect(meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate)).To(BeNil())
		var generation int64
		var current kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
		generation = current.Generation

		counts := commandCounts(m)
		uids, err := uidsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		secrets := map[string]map[string][]byte{}
		for _, member := range members {
			secret, err := harness.MemberTLS(ctx, namespace, member)()
			Expect(err).NotTo(HaveOccurred())
			secrets[member] = secret.Data
		}

		By("starting the operator of this version")
		harness.StartManager()
		started = true

		Eventually(func(g Gomega) {
			want, err := clientEnd(ctx, e)
			g.Expect(err).NotTo(HaveOccurred())
			for _, member := range members {
				node, err := harness.GetNodeOf(ctx, namespace, member)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(node.Status.InstalledCertificateNotAfter).NotTo(BeNil(), member)
				end := node.Status.InstalledCertificateNotAfter.Time
				if member == installing {
					g.Expect(end).To(BeTemporally("==", presentedEnd),
						"the certificates in the Secret of %s were taken for installed", member)
				} else {
					secretEnd, _, err := memberSecretEnd(ctx, namespace, member)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(end).To(BeTemporally("==", secretEnd), member)
				}
				if end.Before(want) {
					want = end
				}
			}
			status, err := harness.EtcdStatus(ctx, e)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(meta.FindStatusCondition(status.Conditions,
				kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate)).To(beUpToDate())
			g.Expect(status.CertificatesExpirationTime).NotTo(BeNil())
			g.Expect(status.CertificatesExpirationTime.Time).To(BeTemporally("==", want))
		}, clearWithin, harness.Interval).Should(Succeed())

		By("checking that nothing was replaced, and that no command ran but the installation of ETCD-193")
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
		Expect(current.Generation).To(Equal(generation))
		Expect(uidsOf(ctx, namespace)()).To(Equal(uids))
		for _, member := range members {
			secret, err := harness.MemberTLS(ctx, namespace, member)()
			Expect(err).NotTo(HaveOccurred())
			Expect(secret.Data).To(Equal(secrets[member]), member)
			calls := m.CallsOf(member)
			if member != installing {
				Expect(calls).To(HaveLen(counts[member]), "the operator ran %v on %s",
					harness.Commands(calls[counts[member]:]), member)
				continue
			}
			for _, call := range calls[counts[member]:] {
				Expect(call.Command == harness.SetupCommand && setupscript.IsRotation(call.Stdin)).To(BeTrue(),
					"the operator ran another command than an installation on %s", member)
			}
		}
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
