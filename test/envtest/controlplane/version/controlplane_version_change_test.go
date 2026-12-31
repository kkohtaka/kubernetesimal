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

package version

import (
	"context"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about a change of the Kubernetes version of a
// control plane: CP-061, CP-264 to CP-269, CP-271, CP-272, and CP-274.
//
// envtest runs no Pods. The tests play the management cluster: they write the status of the Deployments of the
// components, as the Deployment controller does while it replaces their replicas, and the EndpointSlices of the
// Service of the API server. They read the versions that the operator writes: the tag of the image in the Pod template
// of each Deployment, and the version in the workload cluster.

// errWorkloadRefused is what every request into a workload cluster fails with while a test refuses them.
var errWorkloadRefused = errors.New("the workload cluster refuses the request")

const (
	// from is the version of the control planes of these tests before a change, to the version of the next minor
	// version that a change raises them to.
	from = harness.ControlPlaneVersion
	to   = "v1.38.0"
	// replicas is spec.replicas of the control planes of these tests.
	replicas = 2
)

// expectVersions waits up to one minute, the bound of CP-265, until the control plane "first" has the versions.
func expectVersions(ctx context.Context, namespace string, want cptest.Versions) {
	EventuallyWithOffset(1, cptest.VersionsOf(ctx, namespace), time.Minute, harness.Interval).Should(Equal(want))
}

// holdVersions checks that the control plane "first" keeps the versions for a few passes of the operator.
func holdVersions(ctx context.Context, namespace string, want cptest.Versions) {
	EventuallyWithOffset(1, cptest.VersionsOf(ctx, namespace), time.Minute, harness.Interval).Should(Equal(want))
	ConsistentlyWithOffset(1, cptest.VersionsOf(ctx, namespace), "3s", harness.Interval).Should(Equal(want))
}

// all returns the versions of a control plane whose components and workload cluster all have a version.
func all(version string) cptest.Versions {
	return cptest.Versions{APIServer: version, ControllerManager: version, Scheduler: version, Workload: version}
}

// haveVersionUpToDate matches a status whose condition VersionUpToDate has a status and a reason, and a message that
// holds every one of parts.
func haveVersionUpToDate(status metav1.ConditionStatus, reason string, parts ...string) OmegaMatcher {
	matchers := []OmegaMatcher{Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason)}
	for _, part := range parts {
		matchers = append(matchers, HaveField("Message", ContainSubstring(part)))
	}
	return WithTransform(func(s *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
		return meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
	}, And(matchers...))
}

// statusVersion matches a status whose status.version is version.
func statusVersion(version string) OmegaMatcher {
	return HaveField("Version", HaveValue(Equal(version)))
}

// addonGenerations returns a function that reads the generation of each object that the operator writes into the
// workload cluster and that a change of the version leaves alone (CP-266), or its resourceVersion for a kind that has
// no generation, by kind and name.
func addonGenerations(ctx context.Context) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		generations := map[string]string{}
		for _, obj := range append(append(harness.ObjectsForJoining(), harness.AddonObjects()...),
			harness.TunnelObjects()...) {
			key := client.ObjectKeyFromObject(obj)
			if key.Name == "kubeadm-config" || (key.Name == "kube-proxy" && isDaemonSet(obj)) {
				continue
			}
			if err := harness.WorkloadClusters.Admin().Get(ctx, key, obj); err != nil {
				return nil, err
			}
			if obj.GetGeneration() != 0 {
				generations[harness.WorkloadObjectNameOf(obj)] = fmt.Sprintf("generation %d", obj.GetGeneration())
			} else {
				generations[harness.WorkloadObjectNameOf(obj)] = "resourceVersion " + obj.GetResourceVersion()
			}
		}
		return generations, nil
	}
}

// isDaemonSet reports whether an object is a DaemonSet.
func isDaemonSet(obj client.Object) bool {
	_, ok := obj.(*appsv1.DaemonSet)
	return ok
}

var _ = Describe("A change of the version of a control plane", func() {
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

	It("[CP-264] [CP-265] [CP-266] [CP-267] [CP-061] raises the API server first, then the controller manager and "+
		"the scheduler together, then the workload cluster, each once the part before is done", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		unchanged, err := addonGenerations(ctx)()
		Expect(err).NotTo(HaveOccurred())
		status := cptest.StatusOf(ctx, namespace, "first")

		By("changing spec.version: the API server is changed within one minute, and nothing else")
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
				to, from, "0 of 2"),
			statusVersion(from),
		))
		atAPIServer := cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from, Workload: from}

		By("replacing one replica of the API server, which answers with either version")
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)
		cptest.AnswerWith(ctx, namespace, to)
		holdVersions(ctx, namespace, atAPIServer)
		Eventually(status, time.Minute, harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer, "1 of 2"))
		Expect(status()).To(statusVersion(from))
		cptest.AnswerWith(ctx, namespace, from)
		holdVersions(ctx, namespace, atAPIServer)
		Expect(status()).To(statusVersion(from))

		By("replacing every replica of the API server, one of which is not ready")
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas, replicas, replicas-1)
		holdVersions(ctx, namespace, atAPIServer)

		By("making every new replica ready, while a replica of the old version is still stopping")
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
		cptest.SetStoppingAPIServer(ctx, namespace, true)
		holdVersions(ctx, namespace, atAPIServer)
		Expect(status()).To(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer))

		By("letting the old replica go: the controller manager and the scheduler are changed together")
		cptest.SetStoppingAPIServer(ctx, namespace, false)
		atComponents := cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to, Workload: from}
		expectVersions(ctx, namespace, atComponents)
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler),
			statusVersion(from),
		))

		By("replacing the controller manager, and the scheduler partly")
		cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas)
		cptest.SetRollingReplicas(ctx, namespace, "first-scheduler", replicas+1, 1, replicas)
		cptest.AnswerWith(ctx, namespace, to)
		holdVersions(ctx, namespace, atComponents)
		Expect(status()).To(statusVersion(from))

		By("replacing the scheduler: the workload cluster is told the version, and then status.version")
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)
		expectVersions(ctx, namespace, all(to))
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			statusVersion(to),
		))

		By("checking that nothing else in the workload cluster was changed")
		Expect(addonGenerations(ctx)()).To(Equal(unchanged))
	})

	It("[CP-264] [CP-265] [CP-267] lowers the workload cluster first, then the controller manager and the "+
		"scheduler, then the API server", func() {
		const higher, lower = "v1.37.2", "v1.37.1"
		cptest.VersionedControlPlaneAt(ctx, namespace, higher, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")

		By("lowering spec.version: the workload cluster is changed first")
		cptest.ChangeVersion(ctx, namespace, lower)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: higher, ControllerManager: lower,
			Scheduler: lower, Workload: lower})
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler, lower, higher),
			statusVersion(higher),
		))

		By("replacing the controller manager partly: the API server waits")
		cptest.SetRollingReplicas(ctx, namespace, "first-controller-manager", replicas+1, 1, replicas)
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)
		holdVersions(ctx, namespace, cptest.Versions{APIServer: higher, ControllerManager: lower, Scheduler: lower,
			Workload: lower})

		By("replacing the controller manager: the API server is changed last")
		cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas)
		expectVersions(ctx, namespace, all(lower))
		Eventually(status, time.Minute, harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer))

		By("replacing the API server")
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
		cptest.AnswerWith(ctx, namespace, lower)
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			statusVersion(lower),
		))
	})

	It("[CP-271] [CP-264] goes back while the API server is replaced, and replaces only the API server", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")
		before, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)

		By("changing spec.version back to the version that the control plane is at")
		cptest.ChangeVersion(ctx, namespace, from)
		expectVersions(ctx, namespace, all(from))
		Consistently(status, "3s", harness.Interval).Should(statusVersion(from))

		By("replacing the replicas of the abandoned version")
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			statusVersion(from),
		))
		after, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		for _, c := range cptest.Components[1:] {
			Expect(after[c.Suffix]).To(Equal(before[c.Suffix]), "the replicas of first%s were replaced", c.Suffix)
		}
	})

	It("[CP-271] [CP-264] goes back while the controller manager is replaced, in the order of a change that lowers",
		func() {
			cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
			status := cptest.StatusOf(ctx, namespace, "first")
			cptest.ChangeVersion(ctx, namespace, to)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
				Workload: from})
			cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to,
				Workload: from})
			cptest.SetRollingReplicas(ctx, namespace, "first-controller-manager", replicas+1, 1, replicas)

			By("changing spec.version back: the controller manager and the scheduler go back before the API server")
			cptest.ChangeVersion(ctx, namespace, from)
			holdVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
				Workload: from})

			By("replacing the controller manager and the scheduler: the API server goes back")
			cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas)
			cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)
			expectVersions(ctx, namespace, all(from))
			cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
			Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
				haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
				statusVersion(from),
			))
		})

	It("[CP-271] [CP-264] ends up at another patch version that spec.version is changed to in the middle of a change",
		func() {
			const other = "v1.38.1"
			cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
			status := cptest.StatusOf(ctx, namespace, "first")
			cptest.ChangeVersion(ctx, namespace, to)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
				Workload: from})
			cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to,
				Workload: from})
			cptest.SetRollingReplicas(ctx, namespace, "first-controller-manager", replicas+1, 1, replicas)

			By("changing spec.version to another patch version while the controller manager is replaced")
			cptest.ChangeVersion(ctx, namespace, other)
			holdVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to,
				Workload: from})

			By("replacing the controller manager and the scheduler: the API server is raised first")
			cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas)
			cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)
			holdVersions(ctx, namespace, cptest.Versions{APIServer: other, ControllerManager: to, Scheduler: to,
				Workload: from})

			By("replacing the API server: then the controller manager and the scheduler, then the workload cluster")
			cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: other, ControllerManager: other,
				Scheduler: other, Workload: from})
			cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas)
			cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)
			expectVersions(ctx, namespace, all(other))
			cptest.AnswerWith(ctx, namespace, other)
			Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
				haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
				statusVersion(other),
			))
		})

	It("[CP-269] holds every later part while a new replica of the API server does not become ready, and takes "+
		"nothing that works away", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})

		By("playing a new replica that never becomes ready, next to the old ones that serve")
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)
		Consistently(func(g Gomega) {
			versions, err := cptest.VersionsOf(ctx, namespace)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(versions).To(Equal(cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
				Workload: from}))
			s, err := status()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(s).To(SatisfyAll(
				statusVersion(from),
				cptest.HaveAvailable(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady),
			))
		}, "10s", harness.Interval).Should(Succeed())

		By("ending the change by going back")
		cptest.ChangeVersion(ctx, namespace, from)
		expectVersions(ctx, namespace, all(from))
	})

	It("[CP-268] [CP-267] reports NotProgressing with an event when the API server does not progress, also after "+
		"a restart, and the reason of the part again once it does", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)

		By("playing a Deployment of the API server that reports that it has not progressed within its deadline")
		cptest.SetProgressing(ctx, namespace, "first-apiserver", corev1.ConditionFalse, "ProgressDeadlineExceeded",
			time.Now())
		Eventually(status, time.Minute, harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing, "API server", "1 of 2",
			"namespace of the ControlPlane object"))
		Eventually(cptest.VersionChangeEvents(ctx, namespace), time.Minute, harness.Interval).Should(
			ConsistOf(ContainSubstring("API server")))

		By("restarting the operator")
		harness.RestartManager()
		Consistently(status, "5s", harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing))

		By("playing progress")
		cptest.SetProgressing(ctx, namespace, "first-apiserver", corev1.ConditionTrue, "ReplicaSetUpdated",
			time.Now())
		Eventually(status, time.Minute, harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer))
	})

	It("[CP-268] [CP-061] reports NotProgressing ten minutes after the scheduler was done while the workload "+
		"cluster cannot be written, and keeps status.version", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to,
			Workload: from})

		By("refusing every request into the workload cluster, and replacing the controller manager and the scheduler")
		harness.WorkloadClusters.Fail(errWorkloadRefused)
		done := time.Now()
		for _, name := range []string{"first-controller-manager", "first-scheduler"} {
			cptest.SetReadyReplicas(ctx, namespace, name, replicas)
			cptest.SetProgressing(ctx, namespace, name, corev1.ConditionTrue, "NewReplicaSetAvailable", done)
		}
		cptest.AnswerWith(ctx, namespace, to)
		Eventually(status, time.Minute, harness.Interval).Should(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster))
		Consistently(status, "3s", harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster),
			statusVersion(from),
		))

		By("moving the clock of the operator eleven minutes on")
		harness.Clock.MoveTo(done.Add(11 * time.Minute))
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
				"workload cluster"),
			statusVersion(from),
		))
		s, err := status()
		Expect(err).NotTo(HaveOccurred())
		addons := meta.FindStatusCondition(s.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady)
		Expect(addons).NotTo(BeNil())
		Expect(s).To(haveVersionUpToDate(metav1.ConditionFalse,
			kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing, addons.Reason))
		Eventually(cptest.VersionChangeEvents(ctx, namespace), time.Minute, harness.Interval).Should(
			ConsistOf(ContainSubstring("workload cluster")))

		By("letting the requests through: the change goes on to its end")
		harness.WorkloadClusters.Fail(nil)
		expectVersions(ctx, namespace, all(to))
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			statusVersion(to),
		))
	})

	It("[CP-272] goes on to its end across a restart of the operator, a lost replica, and a change of "+
		"spec.replicas, and the same manifest applied again starts nothing", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		status := cptest.StatusOf(ctx, namespace, "first")
		cptest.ChangeVersion(ctx, namespace, to)
		atAPIServer := cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from, Workload: from}
		expectVersions(ctx, namespace, atAPIServer)
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)

		By("restarting the operator while the API server is replaced")
		harness.RestartManager()
		holdVersions(ctx, namespace, atAPIServer)

		By("losing a replica of the scheduler, which runs the old version")
		cptest.SetRollingReplicas(ctx, namespace, "first-scheduler", replicas, replicas, replicas-1)
		holdVersions(ctx, namespace, atAPIServer)
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas)

		By("changing spec.replicas while the API server is replaced")
		cptest.SetReplicas(ctx, namespace, replicas+1)
		for _, c := range cptest.Components {
			Eventually(cptest.ReplicasOf(ctx, namespace, "first"+c.Suffix), time.Minute, harness.Interval).
				Should(HaveValue(Equal(int32(replicas + 1))))
		}
		holdVersions(ctx, namespace, atAPIServer)

		By("replacing the API server, and the controller manager and the scheduler")
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas+1)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: to, Scheduler: to,
			Workload: from})
		cptest.SetReadyReplicas(ctx, namespace, "first-controller-manager", replicas+1)
		cptest.SetReadyReplicas(ctx, namespace, "first-scheduler", replicas+1)
		cptest.AnswerWith(ctx, namespace, to)
		expectVersions(ctx, namespace, all(to))
		Eventually(status, time.Minute, harness.Interval).Should(SatisfyAll(
			haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate),
			statusVersion(to),
		))

		By("applying the same manifest again")
		before, err := cptest.DeploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		generation := cp.Generation
		Expect(harness.K8sClient.Update(ctx, cp)).To(Succeed())
		Expect(cp.Generation).To(Equal(generation))
		Consistently(cptest.DeploymentsOf(ctx, namespace), "3s", harness.Interval).Should(Equal(before))
	})

	It("[CP-272] deletes a control plane whose version is being changed, and does not carry the change on", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		cptest.ChangeVersion(ctx, namespace, to)
		expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
			Workload: from})
		cptest.SetReadyReplicas(ctx, namespace, "first-apiserver", replicas)

		cp, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.K8sClient.Delete(ctx, cp)).To(Succeed())
		Eventually(func() bool {
			_, err := cptest.ControlPlaneOf(ctx, namespace, "first")()
			return apierrors.IsNotFound(err)
		}, time.Minute, harness.Interval).Should(BeTrue())
	})

	It("[CP-266] writes a ConfigMap kubeadm-config that is deleted during a change again with the version that it "+
		"had", func() {
		cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)
		cptest.ChangeVersion(ctx, namespace, to)
		atAPIServer := cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from, Workload: from}
		expectVersions(ctx, namespace, atAPIServer)
		cptest.SetRollingReplicas(ctx, namespace, "first-apiserver", replicas+1, 1, replicas)

		By("deleting the ConfigMap kubeadm-config of the workload cluster")
		Expect(harness.WorkloadClusters.Admin().Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Namespace: "kube-system", Name: "kubeadm-config",
		}})).To(Succeed())
		Eventually(cptest.WorkloadVersions(ctx), time.Minute, harness.Interval).Should(Equal(map[string]string{
			"kube-proxy": from, "kubeadm-config": from,
		}))
		holdVersions(ctx, namespace, atAPIServer)
	})

	It("[CP-274] judges a change of spec.version of a control plane of the release before by CP-260 to CP-263",
		func() {
			cptest.VersionedControlPlaneAt(ctx, namespace, from, replicas)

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
			meta.RemoveStatusCondition(&cp.Status.Conditions,
				kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
			Expect(harness.K8sClient.Status().Update(ctx, cp)).To(Succeed())
			harness.StartManager()
			started = true

			By("skipping a minor version, which is rejected")
			cp.Spec.Version = "v1.39.0"
			err = harness.K8sClient.Update(ctx, cp)
			Expect(apierrors.IsInvalid(err)).To(BeTrue(), "the update was not rejected as invalid: %v", err)
			Expect(err.Error()).To(ContainSubstring("skips a minor version"))

			By("raising it by one minor version, which is accepted and carried out")
			cptest.ChangeVersion(ctx, namespace, to)
			expectVersions(ctx, namespace, cptest.Versions{APIServer: to, ControllerManager: from, Scheduler: from,
				Workload: from})
		})
})
