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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-216 to ETCD-222 of docs/specs/etcd/spec.md, the report of a certificate of the etcd layer that
// is not replaced, with the rows of CertificatesUpToDate of ETCD-113 and ETCD-112 for that condition.
//
// The tests of overdue certificates run the operator with a validity of three minutes, so that a certificate that is
// not replaced becomes overdue within the test. The fake command runner fails the installations of a member to keep
// its certificates from being replaced, as an SSH server that does not answer or a command that fails would.

var _ = Describe("The report of the certificates of an etcd cluster", func() {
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

	It("[ETCD-216] [ETCD-113] [ETCD-112] [ETCD-221] gives a new cluster the condition CertificatesUpToDate within "+
		"one minute after its client certificate exists, True with the reason UpToDate, keeps it True while the "+
		"members are set up, and an expiration time that does not change as time passes", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		sampler := sampleCondition(ctx, e)
		secret := harness.WaitForSecret(ctx, namespace, clientSecretName(e))
		Eventually(certificatesCondition(ctx, e), harness.Timeout, harness.Interval).Should(beUpToDate())
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		var current kubernetesimalv1alpha1.Etcd
		Eventually(func(g Gomega) {
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			g.Expect(current.Status.CertificatesExpirationTime).NotTo(BeNil())
		}, harness.Timeout, harness.Interval).Should(Succeed())
		seen := sampler.Stop()
		Expect(seen).NotTo(BeEmpty())
		Expect(seen).To(HaveEach(metav1.ConditionTrue), "the condition was not True while the members were set up")

		condition, err := certificatesCondition(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(condition).To(beUpToDate())
		Expect(condition.ObservedGeneration).To(Equal(current.Generation))
		Expect(condition.Message).NotTo(BeEmpty())
		Expect(condition.LastTransitionTime.Time).To(BeTemporally("<=",
			secret.CreationTimestamp.Add(reportWithin+time.Second)),
			"the condition came later than one minute after the client certificate")
		Expect(condition.LastTransitionTime.Time).To(BeTemporally(">=", secret.CreationTimestamp.Time))

		By("checking that status.certificatesExpirationTime is the end of the client certificate, which ends first")
		end, err := clientEnd(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(current.Status.CertificatesExpirationTime.Time).To(BeTemporally("==", end))
		Expect(end).To(BeTemporally("~", secret.CreationTimestamp.Add(365*day), time.Minute))

		By("checking that it does not change over the probes after a restart")
		harness.RestartManager()
		Consistently(func() (*metav1.Time, error) {
			status, err := harness.EtcdStatus(ctx, e)()
			if err != nil {
				return nil, err
			}
			return status.CertificatesExpirationTime, nil
		}, 15*time.Second, harness.Interval).Should(HaveValue(HaveField("Time", BeTemporally("==", end))))
	})

	It("[ETCD-217] [ETCD-218] [ETCD-219] [ETCD-222] [ETCD-220] [ETCD-221] reports the certificates of a member whose "+
		"installations fail once they are overdue, changes nothing else, and is True again once they are "+
		"installed", func() {
		e, m := newCluster(3)
		members := m.Members()
		first, second, third := members[0], members[1], members[2]
		calls := membershipCalls(ctx, e)

		By("failing every installation in " + first)
		firstEnd := failInstallations(m, first)
		firstOverdue := overdueAt(firstEnd)
		Expect(time.Now()).To(BeTemporally("<", firstOverdue), "the certificates were overdue before the test began")

		By("checking that the condition stays True until the certificates are overdue")
		Consistently(certificatesCondition(ctx, e), time.Until(firstOverdue)-2*time.Second, harness.Interval).
			Should(beUpToDate())

		By("waiting for the condition to name " + first + " within one minute after its certificates are overdue")
		Eventually(certificatesCondition(ctx, e), time.Until(firstOverdue)+reportWithin, harness.Interval).Should(
			beOverdue(kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, firstEnd, []string{first},
				[]string{second, third, clientSecretName(e)}))
		Expect(time.Now()).To(BeTemporally("<", firstEnd), "the report came after the certificates had expired")
		reported, err := certificatesCondition(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("checking that one event names " + first + " and the end")
		Eventually(overdueEvents(ctx, e), harness.Timeout, harness.Interval).Should(ConsistOf(SatisfyAll(
			ContainSubstring(first), ContainSubstring(formatEnd(firstEnd)), Not(ContainSubstring(second)),
			Not(ContainSubstring(third)))))

		By("checking that the Secret of " + first + " holds new certificates, which are not reported")
		_, serial, err := memberSecretEnd(ctx, namespace, first)
		Expect(err).NotTo(HaveOccurred())
		node, err := harness.GetNodeOf(ctx, namespace, first)
		Expect(err).NotTo(HaveOccurred())
		Expect(serial).NotTo(Equal(node.Status.InstalledCertificateSerial))

		By("checking that nothing else changed")
		status, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(status).To(harness.HaveReady(metav1.ConditionTrue))
		Expect(status.AreMembersHealthy()).To(BeTrue())
		Expect(status.Phase).To(Equal(kubernetesimalv1alpha1.EtcdPhaseRunning))
		Expect(status.ReadyReplicas).To(Equal(int32(3)))
		Expect(membershipCalls(ctx, e)).To(Equal(calls), "the member list was changed")
		Expect(m.Members()).To(ConsistOf(members))

		By("checking that two probes in a row leave the message and lastTransitionTime as they are")
		Consistently(certificatesCondition(ctx, e), 20*time.Second, harness.Interval).Should(SatisfyAll(
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Message", reported.Message),
			HaveField("LastTransitionTime", reported.LastTransitionTime),
		))
		Expect(overdueEvents(ctx, e)()).To(HaveLen(1))

		By("failing every installation in " + second + " as well")
		secondEnd := failInstallations(m, second)
		Eventually(certificatesCondition(ctx, e), time.Until(overdueAt(secondEnd))+reportWithin, harness.Interval).
			Should(beOverdue(kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, firstEnd,
				[]string{first, second}, []string{third, clientSecretName(e)}))
		Eventually(overdueEvents(ctx, e), harness.Timeout, harness.Interval).Should(ContainElement(SatisfyAll(
			ContainSubstring(first), ContainSubstring(second), ContainSubstring(formatEnd(firstEnd)))))
		Consistently(overdueEvents(ctx, e), 10*time.Second, harness.Interval).Should(HaveLen(2))

		By("letting the installations succeed again")
		m.Set(func(m *harness.MemberModel) {
			delete(m.FailRotations, first)
			delete(m.FailRotations, second)
		})
		before := time.Now()
		Eventually(certificatesCondition(ctx, e), clearWithin, harness.Interval).Should(beUpToDate())
		Expect(time.Since(before)).To(BeNumerically("<", clearWithin))
		Expect(overdueEvents(ctx, e)()).To(HaveLen(2), "an event was recorded when the condition became True")

		By("checking that status.certificatesExpirationTime is the earliest end of the reported certificates")
		Eventually(func(g Gomega) {
			want, err := clientEnd(ctx, e)
			g.Expect(err).NotTo(HaveOccurred())
			for _, member := range members {
				end, err := installedEnd(ctx, namespace, member)
				g.Expect(err).NotTo(HaveOccurred())
				if end.Before(want) {
					want = end
				}
			}
			status, err := harness.EtcdStatus(ctx, e)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(status.CertificatesExpirationTime).NotTo(BeNil())
			g.Expect(status.CertificatesExpirationTime.Time).To(BeTemporally("==", want))
		}, clearWithin, harness.Interval).Should(Succeed())
	})

	It("[ETCD-221] gives a new cluster the end of its client certificate until a member is set up, then the "+
		"earliest end among the client certificate and the members, which does not change as time passes", func() {
		harness.RestartManagerWithValidity(validity)
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
		node, _ := harness.WaitForNode(ctx, namespace)
		member := node.Name

		// expectExpiration waits until status.certificatesExpirationTime is the earliest end among the client
		// certificate and, when counted, the certificates that the member uses, and returns it.
		expectExpiration := func(within time.Duration, counted bool) time.Time {
			var want time.Time
			EventuallyWithOffset(1, func(g Gomega) {
				var err error
				want, err = clientEnd(ctx, e)
				g.Expect(err).NotTo(HaveOccurred())
				if counted {
					end, err := installedEnd(ctx, namespace, member)
					g.Expect(err).NotTo(HaveOccurred())
					if end.Before(want) {
						want = end
					}
				}
				status, err := harness.EtcdStatus(ctx, e)()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(status.CertificatesExpirationTime).NotTo(BeNil())
				g.Expect(status.CertificatesExpirationTime.Time).To(BeTemporally("==", want))
			}, within, harness.Interval).Should(Succeed())
			return want
		}

		By("checking the end of the client certificate while the member is not set up")
		expectExpiration(harness.Timeout, false)

		By("setting the member up")
		m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		Eventually(func() (time.Time, error) { return installedEnd(ctx, namespace, member) },
			harness.Timeout, harness.Interval).ShouldNot(BeZero())

		By("waiting for the client certificate to be replaced, after which the member ends first")
		var memberEnd time.Time
		Eventually(func(g Gomega) {
			client, err := clientEnd(ctx, e)
			g.Expect(err).NotTo(HaveOccurred())
			memberEnd, err = installedEnd(ctx, namespace, member)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(memberEnd).To(BeTemporally("<", client))
		}, validity, harness.Interval).Should(Succeed())
		Expect(expectExpiration(clearWithin, true)).To(BeTemporally("==", memberEnd))

	})
})
