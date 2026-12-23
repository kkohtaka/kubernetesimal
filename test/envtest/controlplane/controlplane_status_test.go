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

package controlplane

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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the administrator's kubeconfig and the
// status of a control plane: CP-052, CP-060 to CP-066, CP-073, CP-074, and CP-080.
//
// envtest runs no Pods and no API server of a control plane. The tests play the management cluster by writing the
// status of the Deployments of the components, and the API server by the fake harness.APIServers, which presents the
// certificate that a test gives it and answers what the test decides.

const (
	// kubeconfigSuffix is the suffix of the name of the Secret with the administrator's kubeconfig.
	kubeconfigSuffix = "-kubeconfig"
	// statusServiceCIDR is the service network of the control planes of these tests.
	statusServiceCIDR = "10.96.0.0/16"
	// answeredVersion is what the fake API server answers a request for /version with. It is not spec.version, so
	// that a test can tell the answer from a copy of the specification.
	answeredVersion = "v1.37.0-answered.1"
	// holdFinalizer is a finalizer of the tests that keeps a ControlPlane object that is being deleted.
	holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"
)

// serverOf returns the URL of the endpoint of the control plane "first", as CP-051 writes it.
func serverOf(namespace string) string {
	return fmt.Sprintf("https://first-apiserver.%s.svc:6443", namespace)
}

// controlPlaneOf returns a function that reads a ControlPlane object.
func controlPlaneOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlane, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlane, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp)
		return &cp, err
	}
}

// statusOf returns a function that reads the status of a ControlPlane object.
func statusOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
		cp, err := controlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return &cp.Status, nil
	}
}

// haveAvailable matches a status whose condition Available has a status and a reason.
func haveAvailable(status metav1.ConditionStatus, reason string) OmegaMatcher {
	return WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
		return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
	}, And(Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason)))
}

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

// setReplicas sets spec.replicas of the ControlPlane object "first".
func setReplicas(ctx context.Context, namespace string, replicas int32) {
	EventuallyWithOffset(1, func() error {
		cp, err := controlPlaneOf(ctx, namespace, "first")()
		if err != nil {
			return err
		}
		cp.Spec.Replicas = new(replicas)
		return harness.K8sClient.Update(ctx, cp)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// replicasOf returns a function that reads spec.replicas of a Deployment.
func replicasOf(ctx context.Context, namespace, name string) func() (*int32, error) {
	return func() (*int32, error) {
		var deployment appsv1.Deployment
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment)
		return deployment.Spec.Replicas, err
	}
}

// setReadyReplicas plays the management cluster: it writes the status of a Deployment as it is when a number of its
// replicas are ready.
func setReadyReplicas(ctx context.Context, namespace, name string, ready int32) {
	EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment,
		); err != nil {
			return err
		}
		replicas := max(ready, *deployment.Spec.Replicas)
		deployment.Status = appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           replicas,
			UpdatedReplicas:    replicas,
			ReadyReplicas:      ready,
			AvailableReplicas:  ready,
		}
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// servingCertificateOf returns the certificate of CP-013 of the control plane "first" with its key, which the API
// server presents on the endpoint (CP-031).
func servingCertificateOf(ctx context.Context, namespace string) tls.Certificate {
	secret := harness.WaitForSecret(ctx, namespace, "first-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// answer makes the fake API server of the control plane "first" present the certificate of CP-031, answer that it is
// ready, and answer answeredVersion.
func answer(ctx context.Context, namespace string) {
	server := serverOf(namespace)
	harness.APIServers.Present(server, servingCertificateOf(ctx, namespace))
	harness.APIServers.AnswerReady(func(s string) bool { return s == server })
	harness.APIServers.AnswerVersion(func(s string) (string, error) {
		if s != server {
			return harness.NoVersion(s)
		}
		return answeredVersion, nil
	})
}

// waitForCalls waits until the operator has made more requests of a method to a server than it had made before.
func waitForCalls(method, server string, before int) {
	EventuallyWithOffset(1, func() int { return len(harness.APIServers.CallsTo(method, server)) },
		harness.Timeout, harness.Interval).Should(BeNumerically(">", before))
}

// readyControlPlane creates a ready Etcd object and the ControlPlane object "first" with a number of replicas, plays
// every replica of every component ready and the API server answering, and waits until the status shows it.
func readyControlPlane(ctx context.Context, namespace string, replicas int32) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
	setReplicas(ctx, namespace, replicas)
	for _, c := range components {
		EventuallyWithOffset(1, replicasOf(ctx, namespace, "first"+c.suffix), harness.Timeout, harness.Interval).
			Should(HaveValue(Equal(replicas)), "first%s", c.suffix)
		setReadyReplicas(ctx, namespace, "first"+c.suffix, replicas)
	}
	answer(ctx, namespace)
	EventuallyWithOffset(1, statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).Should(SatisfyAll(
		haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
		HaveField("ReadyReplicas", replicas),
	))
}

// deploymentSnapshot is what shows that the replicas of a component were stopped, restarted, or replaced: a new
// Deployment, or a change of its specification.
type deploymentSnapshot struct {
	UID        types.UID
	Generation int64
	Spec       appsv1.DeploymentSpec
}

// deploymentsOf returns a function that takes a snapshot of the Deployments of the components of "first".
func deploymentsOf(ctx context.Context, namespace string) func() (map[string]deploymentSnapshot, error) {
	return func() (map[string]deploymentSnapshot, error) {
		snapshots := map[string]deploymentSnapshot{}
		for _, c := range components {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.suffix}, &deployment,
			); err != nil {
				return nil, err
			}
			snapshots[c.suffix] = deploymentSnapshot{
				UID:        deployment.UID,
				Generation: deployment.Generation,
				Spec:       deployment.Spec,
			}
		}
		return snapshots, nil
	}
}

// secretsAndEndpointOf returns a function that reads the data of every Secret of a namespace and the endpoint of
// "first".
func secretsAndEndpointOf(ctx context.Context, namespace string) func() (map[string]any, error) {
	return func() (map[string]any, error) {
		endpoint, err := endpointOf(ctx, namespace)()
		if err != nil {
			return nil, err
		}
		var secrets corev1.SecretList
		if err := harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		snapshot := map[string]any{"endpoint": endpoint}
		for _, secret := range secrets.Items {
			snapshot["Secret "+secret.Name] = secret.Data
		}
		return snapshot, nil
	}
}

// hold adds holdFinalizer to a ControlPlane object.
func hold(ctx context.Context, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		cp, err := controlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return err
		}
		controllerutil.AddFinalizer(cp, holdFinalizer)
		return harness.K8sClient.Update(ctx, cp)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// release removes holdFinalizer from a ControlPlane object.
func release(ctx context.Context, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		cp, err := controlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return client.IgnoreNotFound(err)
		}
		if !controllerutil.RemoveFinalizer(cp, holdFinalizer) {
			return nil
		}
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
		cp := harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)
		secret := harness.WaitForSecret(ctx, namespace, "first"+kubeconfigSuffix)
		to := time.Now()

		By("reading the endpoint, which is written before the Secret is created")
		endpoint, err := endpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(endpoint).NotTo(BeNil())
		Expect(metav1.IsControlledBy(secret, cp)).To(BeTrue())

		By("loading the kubeconfig, which names no file and has a current context")
		server, authorityPEM, certificate := kubeconfigOf(secret)
		Expect(server).To(Equal(fmt.Sprintf("https://%s:%d", endpoint.Host, endpoint.Port)))

		By("comparing its authority with the cluster authority")
		authoritySecret := harness.GetSecret(ctx, namespace, "first-ca")
		Expect(authorityPEM).To(Equal(authoritySecret.Data[corev1.TLSCertKey]))
		authority, _ := keyPairOf(authoritySecret)

		By("verifying the client certificate")
		Expect(certificate.Subject.CommonName).To(Equal("kubernetes-admin"))
		Expect(certificate.Subject.Organization).To(ConsistOf("system:masters"))
		Expect(verify(certificate, authority, x509.ExtKeyUsageClientAuth, "")).To(Succeed())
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
		server = serverOf(namespace)
	})

	AfterEach(func() {
		harness.ResetFakes()
		release(ctx, namespace, "first")
	})

	It("[CP-060] reports the smallest of the numbers of ready replicas of the three components", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		setReplicas(ctx, namespace, 3)
		for _, c := range components {
			Eventually(replicasOf(ctx, namespace, "first"+c.suffix), harness.Timeout, harness.Interval).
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
			setReadyReplicas(ctx, namespace, "first-apiserver", step.apiServer)
			setReadyReplicas(ctx, namespace, "first-controller-manager", step.controllerManager)
			setReadyReplicas(ctx, namespace, "first-scheduler", step.scheduler)
			Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", step.want))
			Consistently(statusOf(ctx, namespace, "first"), "1s", harness.Interval).
				Should(HaveField("ReadyReplicas", step.want))
		}
	})

	It("[CP-061] reports the version that the API server last answered with, and none before it answered", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)

		By("asking an API server that does not answer")
		harness.APIServers.Present(server, servingCertificateOf(ctx, namespace))
		harness.APIServers.AnswerReady(func(string) bool { return true })
		waitForCalls(harness.APIServerMethodVersion, server, 0)
		Expect(statusOf(ctx, namespace, "first")()).To(HaveField("Version", BeNil()))

		By("answering with a version")
		harness.APIServers.AnswerVersion(func(string) (string, error) { return answeredVersion, nil })
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Version", HaveValue(Equal(answeredVersion))))

		By("answering with another version")
		harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.0-answered.2", nil })
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))

		By("not answering any more")
		harness.APIServers.AnswerVersion(harness.NoVersion)
		waitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		Consistently(statusOf(ctx, namespace, "first"), "2s", harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))

		By("answering from a server whose certificate another authority signed")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, other.Issue(fmt.Sprintf("first-apiserver.%s.svc", namespace)))
		harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.0-answered.3", nil })
		waitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		Consistently(statusOf(ctx, namespace, "first"), "2s", harness.Interval).
			Should(HaveField("Version", HaveValue(Equal("v1.37.0-answered.2"))))
	})

	It("[CP-062] is Available while /readyz at the endpoint answers 200 to the administrator's credentials from the "+
		"server of CP-031, whatever the controller manager and the scheduler do", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		host := fmt.Sprintf("first-apiserver.%s.svc", namespace)

		By("asking an API server that does not answer")
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))

		By("answering 200 from the server of CP-031, while no replica of any component is ready")
		answer(ctx, namespace)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		for _, c := range components[1:] {
			var deployment appsv1.Deployment
			Expect(harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.suffix}, &deployment,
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
		_, _, administrator := kubeconfigOf(harness.GetSecret(ctx, namespace, "first"+kubeconfigSuffix))
		Expect(last.TLSConfig.Certificates[0].Certificate).NotTo(BeEmpty())
		Expect(last.TLSConfig.Certificates[0].Certificate[0]).To(Equal(administrator.Raw))

		By("answering 200 from a server whose certificate another authority signed for the endpoint name")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, other.Issue(host))
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		calls = harness.APIServers.CallsTo(harness.APIServerMethodReady, server)
		Expect(calls[len(calls)-1].Refused).To(HaveOccurred())

		By("answering 200 from a server whose certificate the cluster authority signed for another name")
		authoritySecret := harness.GetSecret(ctx, namespace, "first-ca")
		authority, authorityKey := keyPairOf(authoritySecret)
		rsaKey, ok := authorityKey.(*rsa.PrivateKey)
		Expect(ok).To(BeTrue())
		certificatePEM, keyPEM, err := pki.IssueServerCertificate(
			"other", []string{"other." + namespace + ".svc"}, nil, authority, rsaKey, pki.WithKeySize(2048))
		Expect(err).NotTo(HaveOccurred())
		elsewhere, err := tls.X509KeyPair(certificatePEM, keyPEM)
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, servingCertificateOf(ctx, namespace))
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		harness.APIServers.Present(server, elsewhere)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))

		By("answering otherwise than with 200 from the server of CP-031")
		harness.APIServers.Present(server, servingCertificateOf(ctx, namespace))
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		harness.APIServers.AnswerReady(nil)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
	})

	It("[CP-062] [CP-064] is not Available while the operator waits for the Etcd object, whatever the API server "+
		"answers", func() {
		harness.APIServers.AnswerReady(func(string) bool { return true })
		harness.APIServers.AnswerVersion(func(string) (string, error) { return answeredVersion, nil })
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		Consistently(statusOf(ctx, namespace, "first"), "3s", harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
	})

	It("[CP-062] [CP-064] is not Available for a control plane whose etcd cluster another one has, whatever the API "+
		"server answers", func() {
		harness.APIServers.AnswerReady(func(string) bool { return true })
		harness.APIServers.AnswerVersion(func(string) (string, error) { return answeredVersion, nil })
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		Eventually(controlPlaneOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("Spec.ControlPlaneEndpoint", Not(BeNil())))
		harness.NewControlPlane(ctx, namespace, "second", e.Name, statusServiceCIDR)
		Eventually(statusOf(ctx, namespace, "second"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))
		Consistently(statusOf(ctx, namespace, "second"), "3s", harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse))
	})

	It("[CP-062] [CP-063] [CP-064] is not Available while the ControlPlane object is being deleted, and stays "+
		"initialized", func() {
		readyControlPlane(ctx, namespace, 1)
		Expect(statusOf(ctx, namespace, "first")()).To(beInitialized())

		By("deleting the ControlPlane object, which a finalizer of the test keeps")
		hold(ctx, namespace, "first")
		cp, err := controlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
		Consistently(statusOf(ctx, namespace, "first"), "3s", harness.Interval).Should(SatisfyAll(
			haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting),
			beInitialized(),
		))
	})

	It("[CP-063] records that the control plane was initialized when it is Available for the first time, and keeps "+
		"it", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)

		By("waiting for the Etcd object")
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		Expect(statusOf(ctx, namespace, "first")()).To(notBeInitialized())

		By("running the API server, which does not answer yet")
		readyEtcd(ctx, namespace)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		Consistently(statusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(notBeInitialized())

		By("answering")
		answer(ctx, namespace)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).Should(SatisfyAll(
			haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			beInitialized(),
		))

		By("not answering any more")
		harness.APIServers.AnswerReady(nil)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		Consistently(statusOf(ctx, namespace, "first"), "3s", harness.Interval).Should(beInitialized())
	})

	It("[CP-064] has well-formed conditions whose last transition time changes only with their status", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)

		// available waits until the condition Available has a status and a reason, and every condition was set for
		// the generation of the object, checks every condition, and returns Available. The operator writes
		// spec.controlPlaneEndpoint in the same pass that sets a condition for the generation it read, so a condition
		// can name the generation before for as long as the next pass takes.
		available := func(status metav1.ConditionStatus, reason string) metav1.Condition {
			var cp *kubernetesimalv1alpha1.ControlPlane
			Eventually(func(g Gomega) {
				var err error
				cp, err = controlPlaneOf(ctx, namespace, "first")()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(&cp.Status).To(haveAvailable(status, reason))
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
		readyEtcd(ctx, namespace)
		notReady := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady)
		Expect(notReady.LastTransitionTime).To(Equal(waiting.LastTransitionTime))

		By("answering: the status changes")
		nextSecond(notReady.LastTransitionTime)
		answer(ctx, namespace)
		ready := available(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady)
		Expect(ready.LastTransitionTime.Time).To(BeTemporally(">", notReady.LastTransitionTime.Time))

		By("changing spec.replicas: the observed generation follows, and the status does not change")
		setReplicas(ctx, namespace, 2)
		Eventually(func() (bool, error) {
			cp, err := controlPlaneOf(ctx, namespace, "first")()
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
		cp, err := controlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		deleting := available(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting)
		Expect(deleting.LastTransitionTime).To(Equal(stopped.LastTransitionTime))
	})

	It("[CP-065] shows within 30 seconds that the API server begins to answer and that replicas become and stop "+
		"being ready, and within one minute that the API server stops answering", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		setReplicas(ctx, namespace, 2)
		for _, c := range components {
			Eventually(replicasOf(ctx, namespace, "first"+c.suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(2))))
		}
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		waitForCalls(harness.APIServerMethodReady, server, 0)

		By("making the API server begin to answer")
		answer(ctx, namespace)
		Eventually(statusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).Should(SatisfyAll(
			haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			HaveField("Version", HaveValue(Equal(answeredVersion))),
			beInitialized(),
		))

		By("making the replicas ready")
		for _, c := range components {
			setReadyReplicas(ctx, namespace, "first"+c.suffix, 2)
		}
		Eventually(statusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).
			Should(HaveField("ReadyReplicas", int32(2)))

		By("making a replica stop being ready")
		setReadyReplicas(ctx, namespace, "first-scheduler", 1)
		Eventually(statusOf(ctx, namespace, "first"), 30*time.Second, harness.Interval).
			Should(HaveField("ReadyReplicas", int32(1)))

		By("making the API server stop answering")
		harness.APIServers.AnswerReady(nil)
		Eventually(statusOf(ctx, namespace, "first"), time.Minute, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
	})

	It("[CP-066] is written again until the write succeeds, without any other change", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveAvailable(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		waitForCalls(harness.APIServerMethodReady, server, 0)

		By("making the writes of the status fail, and the API server answer")
		harness.Writes.FailStatus(namespace, "ControlPlane")
		answer(ctx, namespace)
		caughtUp := func() (bool, error) {
			status, err := statusOf(ctx, namespace, "first")()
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
		Expect(statusOf(ctx, namespace, "first")()).To(SatisfyAll(
			HaveField("Version", HaveValue(Equal(answeredVersion))),
			beInitialized(),
		))
	})

	It("[CP-073] reports fewer ready replicas while a replica is lost, stays Available while the API server "+
		"answers, and changes neither the endpoint nor the Secrets", func() {
		readyControlPlane(ctx, namespace, 2)
		before, err := secretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		for _, c := range components {
			By("losing a replica of " + c.container)
			setReadyReplicas(ctx, namespace, "first"+c.suffix, 1)
			Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", int32(1)))
			Consistently(statusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(SatisfyAll(
				HaveField("ReadyReplicas", int32(1)),
				haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			))
			Expect(secretsAndEndpointOf(ctx, namespace)()).To(Equal(before))

			By("replacing it")
			setReadyReplicas(ctx, namespace, "first"+c.suffix, 2)
			Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(HaveField("ReadyReplicas", int32(2)))
		}
		Expect(secretsAndEndpointOf(ctx, namespace)()).To(Equal(before))
	})

	It("[CP-074] keeps the control plane running when the operator restarts", func() {
		readyControlPlane(ctx, namespace, 2)
		deployments, err := deploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		secrets, err := secretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(secrets).To(HaveKey("Secret first" + kubeconfigSuffix))

		By("restarting the operator")
		harness.RestartManager()
		waitForCalls(harness.APIServerMethodReady, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodReady, server)))

		By("checking that no replica was stopped, restarted, or replaced, and that the Secrets and the endpoint " +
			"did not change")
		Consistently(deploymentsOf(ctx, namespace), "12s", harness.Interval).Should(Equal(deployments))
		Expect(secretsAndEndpointOf(ctx, namespace)()).To(Equal(secrets))
		Expect(statusOf(ctx, namespace, "first")()).To(SatisfyAll(
			haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			HaveField("ReadyReplicas", int32(2)),
		))
	})

	It("[CP-080] gives every component the number of replicas in spec.replicas, and stays Available while it "+
		"changes between two and more", func() {
		readyControlPlane(ctx, namespace, 2)
		before, err := secretsAndEndpointOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		deployments, err := deploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		// expectOnlyReplicasChanged checks that the Deployments are the same objects as before with the same
		// specification apart from spec.replicas. The Pod template and the rolling update stay as they are, so the
		// management cluster scales the replicas that run instead of replacing them: the ready ones are kept when the
		// number grows, and only the surplus is stopped when it shrinks.
		expectOnlyReplicasChanged := func() {
			current, err := deploymentsOf(ctx, namespace)()
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			for _, c := range components {
				was, is := deployments[c.suffix], current[c.suffix]
				ExpectWithOffset(1, is.UID).To(Equal(was.UID), "first%s was replaced", c.suffix)
				was.Spec.Replicas, is.Spec.Replicas = nil, nil
				ExpectWithOffset(1, is.Spec).To(Equal(was.Spec), "more than spec.replicas of first%s changed", c.suffix)
			}
		}

		// stillAvailable fails the test as soon as the condition Available is not True.
		stillAvailable := func() {
			Expect(statusOf(ctx, namespace, "first")()).To(
				haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		}
		available := func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
			return statusOf(ctx, namespace, "first")()
		}

		for _, replicas := range []int32{3, 2} {
			By(fmt.Sprintf("changing spec.replicas to %d", replicas))
			setReplicas(ctx, namespace, replicas)
			for _, c := range components {
				Eventually(func() (*int32, error) {
					stillAvailable()
					return replicasOf(ctx, namespace, "first"+c.suffix)()
				}, harness.Timeout, harness.Interval).Should(HaveValue(Equal(replicas)), "first%s", c.suffix)
			}
			expectOnlyReplicasChanged()
			for _, c := range components {
				setReadyReplicas(ctx, namespace, "first"+c.suffix, replicas)
			}
			Eventually(func() (*kubernetesimalv1alpha1.ControlPlaneStatus, error) {
				stillAvailable()
				return statusOf(ctx, namespace, "first")()
			}, harness.Timeout, harness.Interval).Should(HaveField("ReadyReplicas", replicas))
			Consistently(available, "2s", harness.Interval).
				Should(haveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		}

		By("changing spec.replicas to 1")
		setReplicas(ctx, namespace, 1)
		for _, c := range components {
			Eventually(replicasOf(ctx, namespace, "first"+c.suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(1))), "first%s", c.suffix)
		}
		expectOnlyReplicasChanged()

		Expect(secretsAndEndpointOf(ctx, namespace)()).To(Equal(before))
	})
})
