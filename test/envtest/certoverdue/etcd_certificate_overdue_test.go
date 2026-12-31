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

package certoverdue

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-216, ETCD-217, ETCD-219, and ETCD-220 of docs/specs/etcd/spec.md for other causes than an
// installation that fails: a rejected update of a Secret, an object that is not owned, an operator that is stopped, a
// member that is removed, and an Etcd object that is being deleted. The package certreport has the other tests of the
// report of a certificate of the etcd layer that is not replaced.
//
// The tests of overdue certificates run the operator with a validity of three minutes, so that a certificate that is
// not replaced becomes overdue within the test. The fake command runner fails the installations of a member to keep
// its certificates from being replaced, as an SSH server that does not answer or a command that fails would.

var _ = Describe("The report of the certificates of an etcd cluster, for other causes", func() {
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
		harness.RestartManagerWithValidity(0)
	})

	// newCluster creates an Etcd object of some members under the validity of the tests, and waits until it is set up
	// and its certificates are reported as up to date.
	newCluster := func(replicas int32) (*kubernetesimalv1alpha1.Etcd, *harness.MemberModel) {
		harness.RestartManagerWithValidity(validity)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(replicas))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, int(replicas), "3.5.1"))
		EventuallyWithOffset(1, certificatesCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beUpToDate())
		return e, m
	}

	// failInstallations makes every installation of new certificates in a member fail from now on, and returns the end
	// of the validity of the certificates that it uses.
	failInstallations := func(m *harness.MemberModel, member string) time.Time {
		m.Set(func(m *harness.MemberModel) { m.FailRotations[member] = 1 << 20 })
		var end time.Time
		EventuallyWithOffset(1, func() (err error) {
			end, err = installedEnd(ctx, namespace, member)
			return err
		}, harness.Timeout, harness.Interval).Should(Succeed())
		return end
	}

	// lastToEnd returns the member whose certificates end last, of those that the members use now.
	lastToEnd := func(m *harness.MemberModel) string {
		var last string
		EventuallyWithOffset(1, func() error {
			var lastEnd time.Time
			last = ""
			for _, member := range m.Members() {
				end, err := installedEnd(ctx, namespace, member)
				if err != nil {
					return err
				}
				if last == "" || end.After(lastEnd) {
					last, lastEnd = member, end
				}
			}
			return nil
		}, harness.Timeout, harness.Interval).Should(Succeed())
		return last
	}

	It("[ETCD-217] [ETCD-218] [ETCD-220] reports the client certificate while the update of its Secret is rejected",
		func() {
			e, _ := newCluster(1)
			name := clientSecretName(e)
			harness.Writes.FailNamed(namespace, "Secret", func(secret string) bool { return secret == name })
			end, err := clientEnd(ctx, e)
			Expect(err).NotTo(HaveOccurred())

			Eventually(certificatesCondition(ctx, e), time.Until(overdueAt(end))+reportWithin, harness.Interval).
				Should(beOverdue(kubernetesimalv1alpha1.EtcdReasonClientCertificateOverdue, end, []string{name}))
			Expect(harness.Writes.Attempts(namespace, "Secret")).To(BeNumerically(">", 0))
			Eventually(overdueEvents(ctx, e), harness.Timeout, harness.Interval).Should(ConsistOf(SatisfyAll(
				ContainSubstring(name), ContainSubstring(formatEnd(end)))))

			By("letting the update of the Secret succeed again")
			harness.Writes.Reset()
			Eventually(certificatesCondition(ctx, e), clearWithin, harness.Interval).Should(beUpToDate())
			Expect(overdueEvents(ctx, e)()).To(HaveLen(1))
		})

	It("[ETCD-217] reports the client certificate while an object with an expected name that is not owned keeps "+
		"the operator from making progress", func() {
		e, _ := newCluster(1)
		end, err := clientEnd(ctx, e)
		Expect(err).NotTo(HaveOccurred())

		By("taking the owner from the Secret of the authority")
		ca, err := secretOf(ctx, namespace, "ca-"+e.Name)
		Expect(err).NotTo(HaveOccurred())
		patch := client.MergeFrom(ca.DeepCopy())
		ca.OwnerReferences = nil
		Expect(harness.K8sClient.Patch(ctx, ca, patch)).To(Succeed())
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(
			WithTransform((*kubernetesimalv1alpha1.EtcdStatus).NameConflict, harness.Naming("Secret", ca.Name)))

		Eventually(certificatesCondition(ctx, e), time.Until(overdueAt(end))+reportWithin, harness.Interval).
			Should(beOverdue(kubernetesimalv1alpha1.EtcdReasonClientCertificateOverdue, end,
				[]string{clientSecretName(e)}))
		after, err := clientEnd(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(Equal(end), "the client certificate was replaced")
	})

	It("[ETCD-217] [ETCD-219] reports a certificate that became overdue while the operator did not run within one "+
		"minute after it runs again, and records no second event after a restart", func() {
		e, m := newCluster(3)
		// The certificates that are kept from being replaced are those that end last. Every other certificate that
		// is not replaced before the operator stops is then overdue when it runs again, so the first report names all
		// of them at once, and no later report names a certificate that the event did not name. Of a member whose
		// certificates end a few seconds later, the operator could not replace them within those seconds after it
		// started under load, and their report would be a second event, as ETCD-219 says.
		member := lastToEnd(m)
		end := failInstallations(m, member)

		By("stopping the operator until the certificates of " + member + " are overdue")
		Expect(time.Now()).To(BeTemporally("<", overdueAt(end)))
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		time.Sleep(time.Until(overdueAt(end)) + time.Second)
		Expect(certificatesCondition(ctx, e)()).To(beUpToDate())
		harness.StartManager()
		started = true

		Eventually(certificatesCondition(ctx, e), reportWithin, harness.Interval).Should(
			beOverdue(kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, end, []string{member}))
		Eventually(overdueEvents(ctx, e), harness.Timeout, harness.Interval).Should(HaveLen(1))

		By("restarting the operator")
		harness.RestartManagerWithValidity(validity)
		Consistently(overdueEvents(ctx, e), 30*time.Second, harness.Interval).Should(HaveLen(1))
		Expect(certificatesCondition(ctx, e)()).To(
			beOverdue(kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, end, []string{member}))
	})

	It("[ETCD-220] is True again once the member whose certificates are overdue is removed", func() {
		e, m := newCluster(3)
		var node *kubernetesimalv1alpha1.EtcdNode
		var removed string
		Eventually(func(g Gomega) {
			nodes := harness.ListEtcdNodes(ctx, namespace)
			g.Expect(nodes).To(HaveLen(3))
			// Lowering spec.replicas removes the newest member.
			newest := &nodes[0]
			for i := range nodes {
				if nodes[i].CreationTimestamp.After(newest.CreationTimestamp.Time) ||
					nodes[i].CreationTimestamp.Equal(&newest.CreationTimestamp) && nodes[i].Name > newest.Name {
					newest = &nodes[i]
				}
			}
			node, removed = newest, newest.Name
		}, harness.Timeout, harness.Interval).Should(Succeed())
		end := failInstallations(m, removed)
		Eventually(certificatesCondition(ctx, e), time.Until(overdueAt(end))+reportWithin, harness.Interval).Should(
			beOverdue(kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, end, []string{removed}))

		By("removing the member by lowering spec.replicas")
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		Eventually(func() bool {
			_, err := harness.GetNodeOf(ctx, namespace, node.Name)
			return err != nil
		}, clearWithin, harness.Interval).Should(BeTrue(), "the member %s was not removed", removed)
		Eventually(certificatesCondition(ctx, e), clearWithin, harness.Interval).Should(beUpToDate())
	})

	It("[ETCD-216] records no event for an Etcd object that is being deleted while a certificate is overdue",
		func() {
			e, m := newCluster(3)
			member := m.Members()[1]
			end := failInstallations(m, member)

			By("deleting the Etcd object, and holding its members")
			harness.Writes.Fail(namespace, "EtcdNodeDeployment")
			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Eventually(func(g Gomega) {
				var current kubernetesimalv1alpha1.Etcd
				g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
				g.Expect(current.DeletionTimestamp).NotTo(BeNil())
			}, harness.Timeout, harness.Interval).Should(Succeed())

			Consistently(overdueEvents(ctx, e), time.Until(overdueAt(end))+reportWithin, harness.Interval).
				Should(BeEmpty())
			var current kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: e.Name}, &current)).
				To(Succeed(), "the Etcd object is gone, so the test showed nothing")
		})
})
