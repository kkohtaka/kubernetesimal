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
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the version that a control plane
// reports while its version does not change: CP-061, the rows UpToDate and Deleting of CP-267, and CP-274.
//
// The tests play the management cluster by writing the status of the Deployments of the components: a Deployment that
// has fewer updated replicas than replicas has replicas of an earlier Pod template, which may run another version.

// errWorkloadRefused is what every request into a workload cluster fails with while a test refuses them.
var errWorkloadRefused = errors.New("the workload cluster refuses the request")

var _ = Describe("The version of a control plane", func() {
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

	It("[CP-061] is written only once the API server answers with it, every replica runs it, and the workload "+
		"cluster names it", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		cptest.SetReplicas(ctx, namespace, 2)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), harness.Timeout, harness.Interval).
				Should(HaveValue(Equal(int32(2))))
		}
		noVersion := func() {
			cptest.WaitForCalls(harness.APIServerMethodVersion, server,
				len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
			Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).
				Should(HaveField("Version", BeNil()))
		}

		By("answering with spec.version, while no replica is reported and the workload cluster cannot be reached")
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))
		noVersion()

		By("reporting every replica, while the workload cluster still cannot be reached")
		for _, c := range cptest.Components {
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 2)
		}
		noVersion()

		By("serving the workload cluster, while the API server has a replica of an earlier Pod template")
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", 3, 2, 2)
		harness.WorkloadClusters.Serve(namespace, "first")
		Eventually(cptest.WorkloadVersions(ctx), harness.Timeout, harness.Interval).Should(Equal(map[string]string{
			"kube-proxy": harness.ControlPlaneVersion, "kubeadm-config": harness.ControlPlaneVersion,
		}))
		noVersion()

		By("leaving the scheduler with fewer replicas than spec.replicas")
		cptest.SetRollingReplicas(ctx, namespace, "first-scheduler", 1, 1, 1)
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", 2)
		noVersion()

		By("answering with a version that no replica runs, once every replica runs spec.version")
		harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.1", nil })
		cptest.WaitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", 2)
		noVersion()

		By("answering with spec.version from a server whose certificate another authority signed")
		other, err := harness.NewCertificateAuthority("other")
		Expect(err).NotTo(HaveOccurred())
		harness.APIServers.Present(server, other.Issue(fmt.Sprintf("first-apiserver.%s.svc", namespace)))
		harness.APIServers.AnswerVersion(func(string) (string, error) { return harness.ControlPlaneVersion, nil })
		noVersion()

		By("answering with spec.version again from the server of CP-031: within one minute status.version shows it")
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).
			Should(HaveField("Version", HaveValue(Equal(harness.ControlPlaneVersion))))
	})

	It("[CP-061] keeps the version that it has while replicas of an earlier Pod template are there, whatever the "+
		"API server answers, and while the workload cluster cannot be reached", func() {
		cptest.VersionedControlPlane(ctx, namespace, 2)
		keeps := func() {
			cptest.WaitForCalls(harness.APIServerMethodVersion, server,
				len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
			Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).
				Should(HaveField("Version", HaveValue(Equal(harness.ControlPlaneVersion))))
		}

		for _, c := range cptest.Components {
			By("replacing the replicas of " + c.Container + ", while the API server answers with another version")
			cptest.SetRollingReplicas(ctx, namespace, "first"+c.Suffix, 3, 1, 2)
			harness.APIServers.AnswerVersion(func(string) (string, error) { return "v1.37.1", nil })
			keeps()
			cptest.Answer(ctx, namespace)
			keeps()
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 2)
		}

		By("not answering, and refusing every request into the workload cluster")
		harness.APIServers.AnswerVersion(harness.NoVersion)
		harness.WorkloadClusters.Fail(errWorkloadRefused)
		keeps()
	})

	It("[CP-267] has no condition VersionUpToDate before status.version is written, is UpToDate once it is, and "+
		"Deleting while the ControlPlane object is being deleted", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		cptest.Answer(ctx, namespace)
		Eventually(cptest.StatusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady))

		By("waiting while status.version is not written")
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(SatisfyAll(
			HaveField("Version", BeNil()),
			cptest.HaveNoVersionUpToDate(),
		))

		By("letting status.version be written")
		harness.WorkloadClusters.Serve(namespace, "first")
		for _, c := range cptest.Components {
			cptest.SetReadyReplicas(ctx, namespace, "first"+c.Suffix, 1)
		}
		Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", HaveValue(Equal(harness.ControlPlaneVersion))),
			cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
		))
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		conditions := expectWellFormedConditions(cp)
		upToDate := conditions[kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate]

		By("keeping the condition while the workload cluster cannot be reached")
		harness.WorkloadClusters.Fail(errWorkloadRefused)
		cptest.WaitForCalls(harness.APIServerMethodVersion, server,
			len(harness.APIServers.CallsTo(harness.APIServerMethodVersion, server)))
		Consistently(cptest.StatusOf(ctx, namespace, "first"), "2s", harness.Interval).Should(
			cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate))
		harness.WorkloadClusters.Fail(nil)

		By("deleting the ControlPlane object, which a finalizer of the test keeps")
		hold(ctx, namespace, "first")
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(
			cptest.HaveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
		cp, err = cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		deleting := meta.FindStatusCondition(cp.Status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
		Expect(deleting.LastTransitionTime.Time).NotTo(BeTemporally("<", upToDate.LastTransitionTime.Time))
		Expect(deleting.ObservedGeneration).To(Equal(cp.Generation))
		Expect(deleting.Message).NotTo(BeEmpty())
		Expect(cp.Status.Version).To(HaveValue(Equal(harness.ControlPlaneVersion)))
	})

	It("[CP-267] shows within one minute that a replica of an earlier Pod template is there, and that it is gone",
		func() {
			cptest.VersionedControlPlane(ctx, namespace, 2)
			Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(
				cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate))

			By("replacing the replicas of the scheduler with replicas of the same version")
			cptest.SetRollingReplicas(ctx, namespace, "first-scheduler", 3, 1, 2)
			Consistently(cptest.StatusOf(ctx, namespace, "first"), "3s", harness.Interval).Should(
				cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate))

			By("replacing them while replicas of an earlier Pod template may run another version")
			cptest.RecordEarlierVersions(ctx, namespace, "first-scheduler", "v1.36.9")
			Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(
				cptest.HaveVersionUpToDate(metav1.ConditionFalse,
					kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler))

			By("finishing the replacement")
			cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", 2)
			Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(
				cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate))
		})

	It("[CP-274] keeps status.version of a control plane of the release before, replaces no replica, accepts an "+
		"update that leaves spec.version, and has the condition VersionUpToDate within one minute after the new "+
		"operator has started", func() {
		cptest.VersionedControlPlane(ctx, namespace, 2)

		By("stopping the operator, and leaving the status as the release before wrote it, without the condition")
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		meta.RemoveStatusCondition(&cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
		Expect(harness.K8sClient.Status().Update(ctx, cp)).To(Succeed())
		before, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		By("starting the operator of this release")
		harness.StartManager()
		started = true
		Eventually(cptest.StatusOf(ctx, namespace, "first"), time.Minute, harness.Interval).Should(SatisfyAll(
			cptest.HaveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			HaveField("Version", HaveValue(Equal(harness.ControlPlaneVersion))),
		))

		By("updating the ControlPlane object without changing spec.version")
		harness.Change(ctx, harness.K8sClient, cp, func() {
			if cp.Labels == nil {
				cp.Labels = map[string]string{}
			}
			cp.Labels["example.com/updated"] = "true"
		})

		By("checking that no replica was replaced and status.version was kept")
		Consistently(cptest.DeploymentsOf(ctx, namespace), "3s", harness.Interval).Should(Equal(before))
		Expect(cptest.StatusOf(ctx, namespace, "first")()).To(
			HaveField("Version", HaveValue(Equal(harness.ControlPlaneVersion))))
	})
})
