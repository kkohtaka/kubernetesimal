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

package cpcertreport

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"sort"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim CP-250 and CP-251 of docs/specs/controlplane/spec.md: the report of an etcd client certificate of
// the API server that is not replaced, on the ControlPlane object.
//
// They run the operator with a validity of three minutes, as the tests of ETCD-216 to ETCD-223 do, so that a
// certificate that is not replaced becomes overdue within the test: due two minutes after it was issued, overdue 15
// seconds later, and expired after three minutes.

const (
	validity     = 3 * time.Minute
	gracePeriod  = validity / 12
	reportWithin = time.Minute
	eventReason  = "CertificateOverdue"
	// passes is how long a test watches for a second event: several passes of the reconciler, which runs every ten
	// seconds.
	passes = 35 * time.Second
	// controlPlane is the name of the ControlPlane object of cptest.ReadyControlPlane.
	controlPlane = "first"
)

// etcdClientEnd returns the end of the validity of the certificate in the Secret first-apiserver-etcd-client.
func etcdClientEnd(ctx context.Context, namespace string) (time.Time, error) {
	const name = controlPlane
	var secret corev1.Secret
	if err := harness.K8sClient.Get(ctx, ktypes.NamespacedName{Namespace: namespace, Name: name + cptest.EtcdClientSuffix},
		&secret); err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(secret.Data[corev1.TLSCertKey])
	ExpectWithOffset(1, block).NotTo(BeNil())
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate.NotAfter, nil
}

// clientCondition returns the condition EtcdClientCertificateUpToDate of the ControlPlane object "first", or nil while
// it has none.
func clientCondition(ctx context.Context, namespace string) func() (*metav1.Condition, error) {
	const name = controlPlane
	return func() (*metav1.Condition, error) {
		status, err := cptest.StatusOf(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate), nil
	}
}

// expirationOf returns status.etcdClientCertificateExpirationTime of the ControlPlane object "first".
func expirationOf(ctx context.Context, namespace string) func() (*metav1.Time, error) {
	const name = controlPlane
	return func() (*metav1.Time, error) {
		status, err := cptest.StatusOf(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return status.EtcdClientCertificateExpirationTime, nil
	}
}

// beOverdue matches a condition that is False with the reason CertificateOverdue, whose message names the Secret and
// gives the end of the validity, and says that the operator keeps trying and that the cause is in its log.
func beOverdue(secret string, end time.Time) types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionFalse),
		HaveField("Reason", kubernetesimalv1alpha1.ControlPlaneReasonCertificateOverdue),
		HaveField("Message", SatisfyAll(
			ContainSubstring(secret),
			ContainSubstring(end.UTC().Format(time.RFC3339)),
			ContainSubstring("the operator keeps trying"),
			ContainSubstring("its log has the cause"),
		)),
	)
}

// beUpToDate matches a condition that is True with the reason UpToDate.
func beUpToDate() types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionTrue),
		HaveField("Reason", kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
	)
}

// overdueEvents returns the notes of the events of the type Warning with the reason CertificateOverdue that were
// recorded for a ControlPlane object, a note once for each time that the event was recorded.
func overdueEvents(ctx context.Context, cp *kubernetesimalv1alpha1.ControlPlane) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(cp.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "ControlPlane" || event.Regarding.Name != cp.Name ||
				event.Regarding.UID != cp.UID {
				continue
			}
			if event.Type != corev1.EventTypeWarning || event.Reason != eventReason {
				continue
			}
			count := 1
			if event.Series != nil && int(event.Series.Count) > count {
				count = int(event.Series.Count)
			}
			for range count {
				notes = append(notes, event.Note)
			}
		}
		sort.Strings(notes)
		return notes, nil
	}
}

var _ = Describe("The report of the etcd client certificate of a control plane", func() {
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

	It("[CP-250] [CP-251] is True with the end of the certificate within one minute after the Secret holds it, "+
		"False once it is overdue while the update of the Secret is rejected, and True again once it is replaced",
		func() {
			harness.RestartManagerWithValidity(validity)
			cptest.ReadyControlPlane(ctx, namespace, 1)
			cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
			Expect(err).NotTo(HaveOccurred())
			secretName := "first" + cptest.EtcdClientSuffix
			secret := harness.WaitForSecret(ctx, namespace, secretName)

			By("checking the condition and the field of a new control plane")
			Eventually(clientCondition(ctx, namespace), harness.Timeout, harness.Interval).
				Should(beUpToDate())
			condition, err := clientCondition(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			Expect(condition.LastTransitionTime.Time).To(BeTemporally("<=",
				secret.CreationTimestamp.Add(reportWithin+time.Second)))
			Expect(condition.ObservedGeneration).To(Equal(cp.Generation))
			end, err := etcdClientEnd(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			Eventually(expirationOf(ctx, namespace), harness.Timeout, harness.Interval).
				Should(HaveValue(HaveField("Time", BeTemporally("==", end))))

			By("rejecting every update of the Secret")
			harness.Writes.FailNamed(namespace, "Secret", func(name string) bool { return name == secretName })
			end, err = etcdClientEnd(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			overdueAt := end.Add(-validity/3 + gracePeriod)
			Expect(time.Now()).To(BeTemporally("<", overdueAt))
			deployments, err := cptest.DeploymentsOf(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			available, err := cptest.AvailableOf(ctx, namespace, "first")()
			Expect(err).NotTo(HaveOccurred())

			Consistently(clientCondition(ctx, namespace), time.Until(overdueAt)-2*time.Second,
				harness.Interval).Should(beUpToDate())
			Eventually(clientCondition(ctx, namespace), time.Until(overdueAt)+reportWithin, harness.Interval).
				Should(beOverdue(secretName, end))
			Expect(harness.Writes.Attempts(namespace, "Secret")).To(BeNumerically(">", 0))
			Eventually(overdueEvents(ctx, cp), harness.Timeout, harness.Interval).Should(ConsistOf(SatisfyAll(
				ContainSubstring(secretName), ContainSubstring(end.UTC().Format(time.RFC3339)))))
			reported, err := clientCondition(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())

			By("checking over further passes that nothing else changes and no second event is recorded")
			Consistently(func(g Gomega) {
				g.Expect(overdueEvents(ctx, cp)()).To(HaveLen(1))
				g.Expect(clientCondition(ctx, namespace)()).To(SatisfyAll(
					HaveField("Message", reported.Message),
					HaveField("LastTransitionTime", reported.LastTransitionTime),
				))
				g.Expect(expirationOf(ctx, namespace)()).
					To(HaveValue(HaveField("Time", BeTemporally("==", end))))
			}, passes, harness.Interval).Should(Succeed())
			Expect(cptest.AvailableOf(ctx, namespace, "first")()).To(SatisfyAll(
				HaveField("Status", available.Status),
				HaveField("Reason", available.Reason),
				HaveField("LastTransitionTime", available.LastTransitionTime),
			))
			Expect(cptest.DeploymentsOf(ctx, namespace)()).To(Equal(deployments))

			By("letting the update of the Secret succeed again")
			harness.Writes.Reset()
			Eventually(clientCondition(ctx, namespace), 2*reportWithin, harness.Interval).
				Should(beUpToDate())
			Eventually(func(g Gomega) {
				replaced, err := etcdClientEnd(ctx, namespace)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(replaced).To(BeTemporally(">", end))
				g.Expect(expirationOf(ctx, namespace)()).
					To(HaveValue(HaveField("Time", BeTemporally("==", replaced))))
			}, reportWithin, harness.Interval).Should(Succeed())
			Expect(overdueEvents(ctx, cp)()).To(HaveLen(1))
		})

	It("[CP-250] is False once the certificate is overdue while the Etcd object does not exist", func() {
		harness.RestartManagerWithValidity(validity)
		cptest.ReadyControlPlane(ctx, namespace, 1)
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Eventually(clientCondition(ctx, namespace), harness.Timeout, harness.Interval).Should(beUpToDate())

		By("deleting the Etcd object")
		var etcds kubernetesimalv1alpha1.EtcdList
		Expect(harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
		Expect(etcds.Items).To(HaveLen(1))
		Expect(harness.K8sClient.Delete(ctx, &etcds.Items[0])).To(Succeed())
		Eventually(func() bool {
			var e kubernetesimalv1alpha1.Etcd
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&etcds.Items[0]), &e)
			return err != nil
		}, 2*harness.Timeout, harness.Interval).Should(BeTrue(), "the Etcd object was not deleted")

		end, err := etcdClientEnd(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		overdueAt := end.Add(-validity/3 + gracePeriod)
		Eventually(clientCondition(ctx, namespace), time.Until(overdueAt)+reportWithin, harness.Interval).
			Should(beOverdue("first"+cptest.EtcdClientSuffix, end))
		Eventually(overdueEvents(ctx, cp), harness.Timeout, harness.Interval).Should(HaveLen(1))
	})

	It("[CP-250] is False once the certificate is overdue while the status of the Etcd object names no authority",
		func() {
			harness.RestartManagerWithValidity(validity)
			cptest.ReadyControlPlane(ctx, namespace, 1)
			cp, err := cptest.ControlPlaneOf(ctx, namespace, controlPlane)()
			Expect(err).NotTo(HaveOccurred())
			Eventually(clientCondition(ctx, namespace), harness.Timeout, harness.Interval).Should(beUpToDate())

			By("removing the authority from the status of the Etcd object, which the operator cannot write back")
			harness.Writes.FailStatus(namespace, "Etcd")
			var etcds kubernetesimalv1alpha1.EtcdList
			Expect(harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
			Expect(etcds.Items).To(HaveLen(1))
			e := &etcds.Items[0]
			patch := client.MergeFrom(e.DeepCopy())
			e.Status.CACertificateRef = nil
			e.Status.CAPrivateKeyRef = nil
			Expect(harness.K8sClient.Status().Patch(ctx, e, patch)).To(Succeed())

			end, err := etcdClientEnd(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			overdueAt := end.Add(-validity/3 + gracePeriod)
			Expect(time.Now()).To(BeTemporally("<", overdueAt))
			Eventually(clientCondition(ctx, namespace), time.Until(overdueAt)+reportWithin, harness.Interval).
				Should(beOverdue(controlPlane+cptest.EtcdClientSuffix, end))
			Eventually(overdueEvents(ctx, cp), harness.Timeout, harness.Interval).Should(HaveLen(1))

			By("checking that the Etcd object still names no authority")
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), e)).To(Succeed())
			Expect(e.Status.CACertificateRef).To(BeNil())
			Expect(e.Status.CAPrivateKeyRef).To(BeNil())
		})

	It("[CP-250] is False within one minute after the operator runs again when the certificate became overdue while "+
		"it did not run, with one event", func() {
		harness.RestartManagerWithValidity(validity)
		cptest.ReadyControlPlane(ctx, namespace, 1)
		cp, err := cptest.ControlPlaneOf(ctx, namespace, controlPlane)()
		Expect(err).NotTo(HaveOccurred())
		Eventually(clientCondition(ctx, namespace), harness.Timeout, harness.Interval).Should(beUpToDate())
		secretName := controlPlane + cptest.EtcdClientSuffix
		harness.Writes.FailNamed(namespace, "Secret", func(name string) bool { return name == secretName })
		end, err := etcdClientEnd(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		overdueAt := end.Add(-validity/3 + gracePeriod)
		Expect(time.Now()).To(BeTemporally("<", overdueAt))

		By("stopping the operator until the certificate is overdue")
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		time.Sleep(time.Until(overdueAt) + time.Second)
		Expect(clientCondition(ctx, namespace)()).To(beUpToDate())
		harness.StartManager()
		started = true

		Eventually(clientCondition(ctx, namespace), reportWithin, harness.Interval).Should(beOverdue(secretName, end))
		Eventually(overdueEvents(ctx, cp), harness.Timeout, harness.Interval).Should(HaveLen(1))
		Consistently(overdueEvents(ctx, cp), passes, harness.Interval).Should(HaveLen(1))
	})
})
