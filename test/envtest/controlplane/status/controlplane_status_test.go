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

package status

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the administrator's kubeconfig and the
// status of a control plane: CP-052, CP-060 to CP-066, CP-073, CP-074, and CP-080.
//
// envtest runs no Pods and no API server of a control plane. The tests play the management cluster by writing the
// status of the Deployments of the components, and the API server by the fake harness.APIServers, which presents the
// certificate that a test gives it and answers what the test decides.

// beInitialized matches a status with status.initialization.controlPlaneInitialized set to true.
func beInitialized() OmegaMatcher {
	return HaveField("Initialization", And(Not(BeNil()), HaveField("ControlPlaneInitialized", HaveValue(BeTrue()))))
}

// notBeInitialized matches a status without status.initialization.controlPlaneInitialized.
func notBeInitialized() OmegaMatcher {
	return Or(
		HaveField("Initialization", BeNil()),
		HaveField("Initialization.ControlPlaneInitialized", BeNil()),
	)
}

// hold adds cptest.HoldFinalizer to a ControlPlane object.
func hold(ctx context.Context, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		cp, err := cptest.ControlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return err
		}
		controllerutil.AddFinalizer(cp, cptest.HoldFinalizer)
		return harness.K8sClient.Update(ctx, cp)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// expectWellFormedConditions checks every condition of a ControlPlane object as CP-064 says, apart from the reasons,
// and returns them by type.
func expectWellFormedConditions(cp *kubernetesimalv1alpha1.ControlPlane) map[string]metav1.Condition {
	conditions := map[string]metav1.Condition{}
	for _, condition := range cp.Status.Conditions {
		ExpectWithOffset(1, conditions).NotTo(HaveKey(condition.Type), "two conditions have the type %s", condition.Type)
		conditions[condition.Type] = condition
		ExpectWithOffset(1, condition.Type).NotTo(BeEmpty())
		ExpectWithOffset(1, condition.Status).To(BeElementOf(metav1.ConditionTrue, metav1.ConditionFalse), condition.Type)
		ExpectWithOffset(1, condition.Reason).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.Message).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.LastTransitionTime.IsZero()).To(BeFalse(), condition.Type)
		ExpectWithOffset(1, condition.ObservedGeneration).To(Equal(cp.Generation), condition.Type)
	}
	return conditions
}

var _ = Describe("The administrator's kubeconfig of a control plane", func() {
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

	It("[CP-052] is a kubeconfig for the endpoint with a client certificate of kubernetes-admin in system:masters "+
		"that the cluster authority signed for 365 days, and needs nothing else", func() {
		from := time.Now()
		cp := harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, cptest.StatusServiceCIDR)
		secret := harness.WaitForSecret(ctx, namespace, "first"+cptest.KubeconfigSuffix)
		to := time.Now()

		By("reading the endpoint, which is written before the Secret is created")
		endpoint, err := cptest.EndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(endpoint).NotTo(BeNil())
		Expect(metav1.IsControlledBy(secret, cp)).To(BeTrue())

		By("loading the kubeconfig, which names no file and has a current context")
		server, authorityPEM, certificate := cptest.KubeconfigOf(secret)
		Expect(server).To(Equal(fmt.Sprintf("https://%s:%d", endpoint.Host, endpoint.Port)))

		By("comparing its authority with the cluster authority")
		authoritySecret := harness.GetSecret(ctx, namespace, "first-ca")
		Expect(authorityPEM).To(Equal(authoritySecret.Data[corev1.TLSCertKey]))
		authority, _ := cptest.KeyPairOf(authoritySecret)

		By("verifying the client certificate")
		Expect(certificate.Subject.CommonName).To(Equal("kubernetes-admin"))
		Expect(certificate.Subject.Organization).To(ConsistOf("system:masters"))
		Expect(cptest.Verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
		// A certificate holds its times in whole seconds.
		from, to = from.Truncate(time.Second), to.Truncate(time.Second).Add(time.Second)
		Expect(certificate.NotBefore).To(BeTemporally(">=", from.Add(-5*time.Minute)))
		Expect(certificate.NotBefore).To(BeTemporally("<=", to))
		Expect(certificate.NotAfter.Sub(certificate.NotBefore)).To(Equal(365 * 24 * time.Hour))

		By("making a client configuration of it and nothing else")
		config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data["value"])
		Expect(err).NotTo(HaveOccurred())
		Expect(config.Host).To(Equal(server))
		Expect(config.CAData).To(Equal(authorityPEM))
		Expect(config.CertData).NotTo(BeEmpty())
		Expect(config.KeyData).NotTo(BeEmpty())
	})
})

var _ = Describe("The status of a control plane", func() {
	var (
		ctx       context.Context
		namespace string
		server    string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		server = cptest.ServerOf(namespace)
	})

	AfterEach(func() {
		harness.ResetFakes()
		cptest.Release(ctx, namespace, "first")
	})

	It("[CP-060] reports the smallest of the numbers of ready replicas of the three components", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		cptest.SetReplicas(ctx, namespace, 3)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(3))))
		}

		for _, step := range []struct {
			apiServer, controllerManager, scheduler, want int32
		}{
			{apiServer: 3, controllerManager: 2, scheduler: 3, want: 2},
			{apiServer: 3, controllerManager: 2, scheduler: 1, want: 1},
			{apiServer: 3, controllerManager: 3, scheduler: 3, want: 3},
			{apiServer: 2, controllerManager: 3, scheduler: 3, want: 2},
			{apiServer: 0, controllerManager: 3, scheduler: 3, want: 0},
		} {
			By(fmt.Sprintf("making %d, %d, and %d replicas ready", step.apiServer, step.controllerManager,
				step.scheduler))
			cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", step.apiServer)
			cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", step.controllerManager)
			cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", step.scheduler)
			Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", step.want))
			Consistently(cptest.StatusOf(ctx, namespace, "first"), "1s", harness.Interval).
				Should(HaveField("ReadyReplicas", step.want))
		}
	})

	It("[CP-061] reports the version that the API server last answered with, and none before it answered", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)

		By("asking an API server that does not answer")
		harness.APIServers.Present(server, cptest.ServingCertificateOf(ctx, namespace))
		harness.APIServers.AnswerReady(func(string) bool { return true })
		cptest.WaitForCalls(harness.APIServerMethodVersion, server, 0)
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(HaveField("Version", BeNil()))

		By("answering with a version")
		harness.APIServers.AnswerVersion(func(string) (string, error) { return cptest.AnsweredVersion, nil })
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Version", HaveValue(Equal(cptest.AnsweredVersion))))

		By("answering with another version")
		harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.0-answered.2", nil })
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))

		By("not answering any more")
		harness.APIServers.AnswerVersion(harness.NoVersion)
		cptest.WaitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))

		By("answering from a server whose certificate another authority signed")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, other.Issue(fmt.Sprintf("first-apiserver.%s.svc", namespace)))
		harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.0-answered.3", nil })
		cptest.WaitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))
	})

	It("[CP-062] is Available while /readyz at the endpoint answers 200 to the administrator's credentials from the "+
		"server of CP-031, whatever the controller manager and the scheduler do", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		host := fmt.Sprintf("first-apiserver.%s.svc", namespace)

		By("asking an API server that does not answer")
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))

		By("answering 200 from the server of CP-031, while no replica of any component is ready")
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		for _, c := range cptest.Components[1:] {
			var deployment appsv1.Deployment
			Expect(harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.Suffix}, &deployment,
			)).To(Succeed())
			Expect(deployment.Status.ReadyReplicas).To(BeZero())
		}

		By("checking that the request was made with the client certificate of the administrator's kubeconfig")
		calls := harness.APIServers.CallsTo(harness.APIServerMethodReady, server)
		Expect(calls).NotTo(BeEmpty())
		last := calls[len(calls)-1]
		Expect(last.Refused).NotTo(HaveOccurred())
		Expect(last.TLSConfig).NotTo(BeNil())
		Expect(last.TLSConfig.Certificates).To(HaveLen(1))
		_, _, administrator := cptest.KubeconfigOf(harness.GetSecret(ctx, namespace, "first"+cptest.KubeconfigSuffix))
		Expect(last.TLSConfig.Certificates[0].Certificate).NotTo(BeEmpty())
		Expect(last.TLSConfig.Certificates[0].Certificate[0]).To(Equal(administrator.Raw))

		By("answering 200 from a server whose certificate another authority signed for the endpoint name")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, other.Issue(host))
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		calls = harness.APIServers.CallsTo(harness.APIServerMethodReady, server)
		Expect(calls[len(calls)-1].Refused).To(HaveOccurred())

		By("answering 200 from a server whose certificate the cluster authority signed for another name")
		authoritySecret := harness.GetSecret(ctx, namespace, "first-ca")
		authority, authorityKey := cptest.KeyPairOf(authoritySecret)
		rsaKey, ok := authorityKey.(*rsa.PrivateKey)
		Expect(ok).To(BeTrue())
		certificatePEM, keyPEM, err := pki.IssueServerCertificate(
			"other", []string{"other." + namespace + ".svc"}, nil, authority, rsaKey, pki.WithKeySize(2048))
		Expect(err).NotTo(HaveOccurred())
		elsewhere, err := tls.X509KeyPair(certificatePEM, keyPEM)
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, cptest.ServingCertificateOf(ctx, namespace))
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		harness.APIServers.Present(server, elsewhere)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))

		By("answering otherwise than with 200 from the server of CP-031")
		harness.APIServers.Present(server, cptest.ServingCertificateOf(ctx, namespace))
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		harness.APIServers.AnswerReady(nil)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
	})

	It("[CP-062] [CP-064] is not Available while the operator waits for the Etcd object, whatever the API server "+
		"answers", func() {
		harness.APIServers.AnswerReady(func(string) bool { return true })
		harness.APIServers.AnswerVersion(func(string) (string, error) { return cptest.AnsweredVersion, nil })
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, cptest.StatusServiceCIDR)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "3s", harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
	})

	It("[CP-062] [CP-064] is not Available for a control plane whose etcd cluster another one has, whatever the API "+
		"server answers", func() {
		harness.APIServers.AnswerReady(func(string) bool { return true })
		harness.APIServers.AnswerVersion(func(string) (string, error) { return cptest.AnsweredVersion, nil })
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		Eventually(cptest.ControlPlaneOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Spec.ControlPlaneEndpoint", Not(BeNil())))
		harness.NewControlPlane(ctx, namespace, "second", e.Name, cptest.StatusServiceCIDR)
		Eventually(cptest.StatusOf(ctx, namespace, "second"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))
		Consistently(cptest.StatusOf(ctx, namespace, "second"), "3s", harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))
	})

	It("[CP-062] [CP-063] [CP-064] is not Available while the ControlPlane object is being deleted, and stays "+
		"initialized", func() {
		cptest.ReadyControlPlane(ctx, namespace, 1)
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(beInitialized())

		By("deleting the ControlPlane object, which a finalizer of the test keeps")
		hold(ctx, namespace, "first")
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "3s", harness.Interval).Should(SatisfyAll(
			cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting),
			beInitialized(),
		))
	})

	It("[CP-063] records that the control plane was initialized when it is Available for the first time, and keeps "+
		"it", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, cptest.StatusServiceCIDR)

		By("waiting for the Etcd object")
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(notBeInitialized())

		By("running the API server, which does not answer yet")
		cptest.ReadyEtcd(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(notBeInitialized())

		By("answering")
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).Should(SatisfyAll(
			cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			beInitialized(),
		))

		By("not answering any more")
		harness.APIServers.AnswerReady(nil)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "3s", harness.Interval).Should(beInitialized())
	})

	It("[CP-064] has well-formed conditions whose last transition time changes only with their status", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, cptest.StatusServiceCIDR)

		// available waits until the condition Available has a status and a reason, and every condition was set for
		// the generation of the object, checks every condition, and returns Available. The operator writes
		// spec.controlPlaneEndpoint in the same pass that sets a condition for the generation it read, so a condition
		// can name the generation before for as long as the next pass takes.
		available := func(status metav1.ConditionStatus, reason string) metav1.Condition {
			var cp *kubernetesimalv1alpha1.ControlPlane
			Eventually(func(g Gomega) {
				var err error
				cp, err = cptest.ControlPlaneOf(ctx, namespace, "first")()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(&cp.Status).To(cptest.HaveAvailable(status, reason))
				for _, condition := range cp.Status.Conditions {
					g.Expect(condition.ObservedGeneration).To(Equal(cp.Generation), condition.Type)
				}
			}, harness.Timeout, harness.Interval).Should(Succeed())
			conditions := expectWellFormedConditions(cp)
			Expect(conditions).To(HaveKey(kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable))
			return conditions[kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable]
		}

		// nextSecond waits until the second after a last transition time has begun. The API server keeps the time in
		// whole seconds, so a status that changes again within the same second would keep the same time, and the
		// spec could not tell that the time changed.
		nextSecond := func(after metav1.Time) {
			time.Sleep(time.Until(after.Add(time.Second)))
		}

		waiting := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd)

		By("making the Etcd object ready: the reason changes, and the status does not")
		cptest.ReadyEtcd(ctx, namespace)
		notReady := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady)
		Expect(notReady.LastTransitionTime).To(Equal(waiting.LastTransitionTime))

		By("answering: the status changes")
		nextSecond(notReady.LastTransitionTime)
		cptest.Answer(ctx, namespace)
		ready := available(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady)
		Expect(ready.LastTransitionTime.Time).To(BeTemporally(">", notReady.LastTransitionTime.Time))

		By("changing spec.replicas: the observed generation follows, and the status does not change")
		cptest.SetReplicas(ctx, namespace, 2)
		Eventually(func() (bool, error) {
			cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
			if err != nil {
				return false, err
			}
			condition := meta.FindStatusCondition(
				cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
			return condition != nil && condition.ObservedGeneration == cp.Generation, nil
		}, harness.Timeout, harness.Interval).Should(BeTrue())
		changed := available(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady)
		Expect(changed.LastTransitionTime).To(Equal(ready.LastTransitionTime))

		By("not answering: the status changes")
		nextSecond(ready.LastTransitionTime)
		harness.APIServers.AnswerReady(nil)
		stopped := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady)
		Expect(stopped.LastTransitionTime.Time).To(BeTemporally(">", ready.LastTransitionTime.Time))

		By("deleting the ControlPlane object: the reason changes, and the status does not")
		hold(ctx, namespace, "first")
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		deleting := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting)
		Expect(deleting.LastTransitionTime).To(Equal(stopped.LastTransitionTime))
	})

	It("[CP-065] shows within 30 seconds that the API server begins to answer and that replicas become and stop "+
		"being ready, and within one minute that the API server stops answering", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		cptest.SetReplicas(ctx, namespace, 2)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(2))))
		}
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		cptest.WaitForCalls(harness.APIServerMethodReady, server, 0)

		By("making the API server begin to answer")
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).Should(SatisfyAll(
			cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			HaveField("Version", HaveValue(Equal(cptest.AnsweredVersion))),
			beInitialized(),
		))

		By("making the replicas ready")
		for _, c := range cptest.Components {
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 2)
		}
		Eventually(cptest.StatusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).
			Should(HaveField("ReadyReplicas", int32(2)))

		By("making a replica stop being ready")
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", 1)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).
			Should(HaveField("ReadyReplicas", int32(1)))

		By("making the API server stop answering")
		harness.APIServers.AnswerReady(nil)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
	})

	It("[CP-066] is written again until the write succeeds, without any other change", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		cptest.WaitForCalls(harness.APIServerMethodReady, server, 0)

		By("making the writes of the status fail, and the API server answer")
		harness.Writes.FailStatus(namespace, "ControlPlane")
		cptest.Answer(ctx, namespace)
		caughtUp := func() (bool, error) {
			status, err := cptest.StatusOf(ctx, namespace, "first")()
			if err != nil {
				return false, err
			}
			condition := meta.FindStatusCondition(
				status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
			return condition != nil && condition.Status == metav1.ConditionTrue, nil
		}
		Eventually(func() int { return harness.Writes.StatusAttempts(namespace, "ControlPlane") },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
		Consistently(caughtUp, "3s", harness.Interval).Should(BeFalse())

		By("checking that the operator keeps trying, with nothing else changing")
		attempts := harness.Writes.StatusAttempts(namespace, "ControlPlane")
		Eventually(func() int { return harness.Writes.StatusAttempts(namespace, "ControlPlane") },
			harness.Timeout, harness.Interval).Should(BeNumerically(">", attempts))
		Expect(caughtUp()).To(BeFalse())

		By("letting the writes of the status through again")
		harness.Writes.Reset()
		Eventually(caughtUp, harness.Timeout, harness.Interval).Should(BeTrue())
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(SatisfyAll(
			HaveField("Version", HaveValue(Equal(cptest.AnsweredVersion))),
			beInitialized(),
		))
	})

	It("[CP-073] reports fewer ready replicas while a replica is lost, stays Available while the API server "+
		"answers, and changes neither the endpoint nor the Secrets", func() {
		cptest.ReadyControlPlane(ctx, namespace, 2)
		before, err := cptest.SecretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		for _, c := range cptest.Components {
			By("losing a replica of " + c.Container)
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 1)
			Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", int32(1)))
			Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(SatisfyAll(
				HaveField("ReadyReplicas", int32(1)),
				cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			))
			Expect(cptest.SecretsAndEndpointOf(ctx, namespace)()).To(Equal(before))

			By("replacing it")
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 2)
			Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", int32(2)))
		}
		Expect(cptest.SecretsAndEndpointOf(ctx, namespace)()).To(Equal(before))
	})

	It("[CP-074] keeps the control plane running when the operator restarts", func() {
		cptest.ReadyControlPlane(ctx, namespace, 2)
		deployments, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		secrets, err := cptest.SecretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(secrets).To(HaveKey("Secret first" + cptest.KubeconfigSuffix))

		By("restarting the operator")
		harness.RestartManager()
		cptest.WaitForCalls(harness.APIServerMethodReady, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodReady, server)))

		By("checking that no replica was stopped, restarted, or replaced, and that the Secrets and the endpoint " +
			"did not change")
		Consistently(cptest.DeploymentsOf(ctx, namespace), "12s", harness.Interval).Should(Equal(deployments))
		Expect(cptest.SecretsAndEndpointOf(ctx, namespace)()).To(Equal(secrets))
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(SatisfyAll(
			cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			HaveField("ReadyReplicas", int32(2)),
		))
	})

	It("[CP-080] gives every component the number of replicas in spec.replicas, and stays Available while it "+
		"changes between two and more", func() {
		cptest.ReadyControlPlane(ctx, namespace, 2)
		before, err := cptest.SecretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		deployments, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		// expectOnlyReplicasChanged checks that the Deployments are the same objects as before with the same
		// specification apart from spec.replicas. The Pod template and the rolling update stay as they are, so the
		// management cluster scales the replicas that run instead of replacing them: the ready ones are kept when the
		// number grows, and only the surplus is stopped when it shrinks.
		expectOnlyReplicasChanged := func() {
			current, err := cptest.DeploymentsOf(ctx, namespace)()
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			for _, c := range cptest.Components {
				was, is := deployments[c.Suffix], current[c.Suffix]
				ExpectWithOffset(1, is.UID).To(Equal(was.UID), "first%s was replaced", c.Suffix)
				was.Spec.Replicas, is.Spec.Replicas = nil, nil
				ExpectWithOffset(1, is.Spec).To(Equal(was.Spec), "more than spec.replicas of first%s changed", c.Suffix)
			}
		}

		// stillAvailable fails the test as soon as the condition Available is not True.
		stillAvailable := func() {
			Expect(cptest.StatusOf(ctx, namespace, "first")()).To(
				cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		}
		available := func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
			return cptest.StatusOf(ctx, namespace, "first")()
		}

		for _, replicas := range []int32{3, 2} {
			By(fmt.Sprintf("changing spec.replicas to %d", replicas))
			cptest.SetReplicas(ctx, namespace, replicas)
			for _, c := range cptest.Components {
				Eventually(func() (*int32, error) {
					stillAvailable()
					return cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix)()
				}, harness.Timeout, harness.Interval).Should(HaveValue(Equal(replicas)), "first%s", c.Suffix)
			}
			expectOnlyReplicasChanged()
			for _, c := range cptest.Components {
				cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, replicas)
			}
			Eventually(func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
				stillAvailable()
				return cptest.StatusOf(ctx, namespace, "first")()
			}, harness.Timeout, harness.Interval).Should(HaveField("ReadyReplicas", replicas))
			Consistently(available, "2s", harness.Interval).
				Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		}

		By("changing spec.replicas to 1")
		cptest.SetReplicas(ctx, namespace, 1)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(1))), "first%s", c.Suffix)
		}
		expectOnlyReplicasChanged()

		Expect(cptest.SecretsAndEndpointOf(ctx, namespace)()).To(Equal(before))
	})
})
