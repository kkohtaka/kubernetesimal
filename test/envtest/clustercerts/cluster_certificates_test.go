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

package clustercerts

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These specs claim CLUSTER-142 to CLUSTER-145 end to end, with the controllers of the layers and the fakes of the
// harness: the children report their certificates as ETCD-216 to ETCD-223 and CP-250 and CP-251 say, under a
// validity of three minutes, and a rejected update of a Secret keeps a certificate from being replaced. The unit tests
// of controllers/cluster/certificates_test.go claim each row of the table of CLUSTER-142.

var _ = Describe("What a Cluster object shows of its certificates", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-142] [CLUSTER-143] [CLUSTER-144] [CLUSTER-145] is False while a certificate of each child is "+
		"overdue, with the cluster Ready and no event, and True again once they are replaced", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "both")
		status := clusterStatus(ctx, cluster)

		By("a new cluster")
		Eventually(status, within, harness.Interval).Should(certificates(metav1.ConditionFalse, "NotReported",
			Not(BeEmpty())))
		readyCluster(ctx, m, cluster)
		Eventually(status, within, harness.Interval).Should(upToDate())
		Eventually(func(g Gomega) { earlierOfChildren(g, ctx, cluster) }, within, harness.Interval).Should(Succeed())

		By("rejecting the updates of the client Secrets of both children")
		failSecrets(namespace, etcdClientSecret(cluster), controlPlaneClientSecret(cluster))
		etcdEnd := secretEnd(ctx, cluster, etcdClientSecret(cluster))
		cpEnd := secretEnd(ctx, cluster, controlPlaneClientSecret(cluster))
		last := overdueAt(etcdEnd)
		if overdueAt(cpEnd).After(last) {
			last = overdueAt(cpEnd)
		}
		before, err := generations(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		Eventually(status, time.Until(last)+within, harness.Interval).Should(certificates(metav1.ConditionFalse,
			"EtcdCertificatesOverdue", Equal(
				"The condition CertificatesUpToDate of the Etcd object both is False with the reason "+
					"ClientCertificateOverdue, and the condition EtcdClientCertificateUpToDate of the ControlPlane "+
					"object both is False with the reason CertificateOverdue. Their messages name the certificates "+
					"and the end of their validity.")))
		overdue := conditionOf(ctx, cluster, certificatesUpToDate)
		Expect(overdue.ObservedGeneration).To(Equal(before["Cluster"]))

		By("checking over further rounds that nothing else changes")
		Consistently(func(g Gomega) {
			current, err := status()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current).To(SatisfyAll(
				clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeAvailable, metav1.ConditionTrue,
					"ControlPlaneAvailable", Not(BeEmpty())),
				clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeReady, metav1.ConditionTrue,
					"ClusterReady", Not(BeEmpty())),
				certificates(metav1.ConditionFalse, "EtcdCertificatesOverdue", Equal(overdue.Message)),
			))
			g.Expect(conditionOf(ctx, cluster, certificatesUpToDate).LastTransitionTime).
				To(Equal(overdue.LastTransitionTime))
			g.Expect(generations(ctx, cluster)()).To(Equal(before))
			g.Expect(clusterEvents(ctx, cluster)()).To(BeEmpty())
		}, passes, harness.Interval).Should(Succeed())

		By("the field after the clock has passed the end of the first certificate")
		var end time.Time
		Eventually(func(g Gomega) { end = earlierOfChildren(g, ctx, cluster) }, within, harness.Interval).
			Should(Succeed())
		Expect(end).To(BeTemporally("<=", etcdEnd))
		time.Sleep(time.Until(end) + time.Second)
		current, err := status()
		Expect(err).NotTo(HaveOccurred())
		Expect(current.CertificatesExpirationTime).To(HaveValue(HaveField("Time", BeTemporally("==", end))))

		By("letting the updates succeed again")
		harness.Writes.Reset()
		Eventually(status, 2*within, harness.Interval).Should(upToDate())
		Eventually(func(g Gomega) {
			g.Expect(earlierOfChildren(g, ctx, cluster)).To(BeTemporally(">", end))
		}, within, harness.Interval).Should(Succeed())
		Expect(clusterEvents(ctx, cluster)()).To(BeEmpty())
	})

	It("[CLUSTER-142] [CLUSTER-143] [CLUSTER-144] is False while the certificate of the ControlPlane object is "+
		"overdue, and keeps its last transition time over a change of spec.etcd.replicas", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "cp")
		status := clusterStatus(ctx, cluster)
		readyEtcdOf(ctx, m, cluster)
		Eventually(status, within, harness.Interval).Should(upToDate())
		since := conditionOf(ctx, cluster, certificatesUpToDate).LastTransitionTime

		By("changing spec.etcd.replicas")
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current, err := clusterOf(ctx, cluster)()
			if err != nil {
				return err
			}
			current.Spec.Etcd.Replicas = ptr.To[int32](3)
			return harness.K8sClient.Update(ctx, current)
		})).To(Succeed())
		Eventually(func(g Gomega) {
			e, err := etcdOf(ctx, cluster)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(e.Spec.Replicas).To(HaveValue(BeEquivalentTo(3)))
		}, within, harness.Interval).Should(Succeed())
		Consistently(func(g Gomega) {
			g.Expect(status()).To(upToDate())
			g.Expect(conditionOf(ctx, cluster, certificatesUpToDate).LastTransitionTime).To(Equal(since))
		}, passes, harness.Interval).Should(Succeed())

		By("rejecting the updates of the etcd client Secret of the API server")
		failSecrets(namespace, controlPlaneClientSecret(cluster))
		cpEnd := secretEnd(ctx, cluster, controlPlaneClientSecret(cluster))
		Eventually(status, time.Until(overdueAt(cpEnd))+within, harness.Interval).Should(certificates(
			metav1.ConditionFalse, "ControlPlaneCertificateOverdue", Equal(
				"The condition EtcdClientCertificateUpToDate of the ControlPlane object cp is False with the reason "+
					"CertificateOverdue, and its message names the certificate and the end of its validity.")))
		Eventually(func(g Gomega) {
			g.Expect(earlierOfChildren(g, ctx, cluster)).To(BeTemporally("<=", cpEnd))
		}, within, harness.Interval).Should(Succeed())

		By("letting the updates succeed again")
		harness.Writes.Reset()
		Eventually(status, 2*within, harness.Interval).Should(upToDate())
		Eventually(func(g Gomega) {
			g.Expect(secretEnd(ctx, cluster, controlPlaneClientSecret(cluster))).To(BeTemporally(">", cpEnd))
			earlierOfChildren(g, ctx, cluster)
		}, within, harness.Interval).Should(Succeed())
	})

	It("[CLUSTER-145] gives a Cluster object of the previous release the condition and the field after an upgrade, "+
		"without a change of the Cluster object or of a child", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "upgrade")
		status := clusterStatus(ctx, cluster)
		readyEtcdOf(ctx, m, cluster)
		Eventually(status, within, harness.Interval).Should(upToDate())
		Eventually(func(g Gomega) { earlierOfChildren(g, ctx, cluster) }, within, harness.Interval).Should(Succeed())

		By("stopping the operator, and removing the condition and the field, as the previous release leaves them")
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current, err := clusterOf(ctx, cluster)()
			if err != nil {
				return err
			}
			var kept []metav1.Condition
			for _, c := range current.Status.Conditions {
				if c.Type != certificatesUpToDate {
					kept = append(kept, c)
				}
			}
			current.Status.Conditions = kept
			current.Status.CertificatesExpirationTime = nil
			return harness.K8sClient.Status().Update(ctx, current, client.FieldOwner("previous-release"))
		})).To(Succeed())
		Expect(status()).To(SatisfyAll(
			HaveField("CertificatesExpirationTime", BeNil()),
			Not(HaveField("Conditions", ContainElement(HaveField("Type", certificatesUpToDate)))),
		))
		before, err := generations(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		By("starting the new operator")
		harness.StartManager()
		started = true
		Eventually(status, within, harness.Interval).Should(upToDate())
		Eventually(func(g Gomega) { earlierOfChildren(g, ctx, cluster) }, within, harness.Interval).Should(Succeed())
		Expect(generations(ctx, cluster)()).To(Equal(before))
	})
})
