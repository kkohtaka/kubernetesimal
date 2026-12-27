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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-120 to NP-124, the status of a node pool. The reasons JoinFailed and DrainBlocked of NP-121
// need the join and the drain, and their specs come with them (issues #525 and #526).

// holdFinalizer is a finalizer of the tests that keeps an object that is being deleted, as KubeVirt keeps a
// VirtualMachineInstance until its virtual machine has stopped.
const holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"

var _ = Describe("The status of a node pool", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// holdMachines keeps the VirtualMachineInstances of a node pool while they are being deleted, until release is
	// called.
	holdMachines := func(pool *kubernetesimalv1alpha1.NodePool) (release func()) {
		names, err := nptest.MachineNames(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		change := func(name string, change func(client.Object) bool) {
			Eventually(func() error {
				var vmi kubevirtv1.VirtualMachineInstance
				if err := harness.K8sClient.Get(
					ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi,
				); err != nil {
					return client.IgnoreNotFound(err)
				}
				if !change(&vmi) {
					return nil
				}
				return client.IgnoreNotFound(harness.K8sClient.Update(ctx, &vmi))
			}, harness.Timeout, harness.Interval).Should(Succeed())
		}
		for _, name := range names {
			change(name, func(o client.Object) bool { return controllerutil.AddFinalizer(o, holdFinalizer) })
		}
		return func() {
			for _, name := range names {
				change(name, func(o client.Object) bool { return controllerutil.RemoveFinalizer(o, holdFinalizer) })
			}
		}
	}

	It("[NP-120] [NP-121] [NP-123] counts the nodes and the ready nodes, and reports why the pool is not ready, "+
		"within a minute", func() {
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
				ContainSubstring(nptest.ControlPlaneName),
			),
		))

		nptest.ServedControlPlane(ctx, namespace)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(0, 0),
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable,
				ContainSubstring(nptest.ControlPlaneName),
			),
		))

		nptest.MakeAvailable(ctx, namespace)
		names := nptest.WaitForMachines(ctx, pool, 2)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady,
				SatisfyAll(ContainSubstring(names[0]), ContainSubstring(names[1]))),
		))

		nptest.MarkReady(ctx, names[0])
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady,
				SatisfyAll(ContainSubstring(names[1]), Not(ContainSubstring(names[0])))),
		))

		nptest.MarkReady(ctx, names[1])
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))

		// The operator cannot create the third node: fewer nodes than desired, and all of them ready.
		harness.Writes.Fail(namespace, "WorkerNode")
		nptest.Scale(ctx, pool, 3)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonScalingUp, Not(BeNil())),
		))
		harness.Writes.Reset()
		names = nptest.WaitForMachines(ctx, pool, 3)
		nptest.MarkReady(ctx, names...)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(3, 3),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))

		// A node that is being removed is not counted, and the pool is scaling down until it is gone.
		release := holdMachines(pool)
		nptest.Scale(ctx, pool, 2)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonScalingDown, Not(BeNil())),
		))
		release()
		Eventually(nptest.MachineNames(ctx, pool), nptest.Within, harness.Interval).Should(HaveLen(2))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})

	It("[NP-121] reports the first reason of the table that applies, also when every node is ready", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)

		nptest.MakeUnavailable(ctx, namespace)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable,
				ContainSubstring(nptest.ControlPlaneName),
			),
		))
		nptest.MakeAvailable(ctx, namespace)

		// A node that is not ready comes before fewer nodes than desired, and before a node that is being removed.
		nptest.MarkNode(ctx, names[0], false)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, ContainSubstring(names[0])),
		))
		harness.Writes.Fail(namespace, "WorkerNode")
		nptest.Scale(ctx, pool, 3)
		Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, ContainSubstring(names[0])))
		harness.Writes.Reset()
		nptest.Scale(ctx, pool, 2)

		// A ControlPlane object that is being deleted counts as one that does not exist, and comes first.
		var cp kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: nptest.ControlPlaneName}, &cp)).
			To(Succeed())
		controllerutil.AddFinalizer(&cp, holdFinalizer)
		Expect(harness.K8sClient.Update(ctx, &cp)).To(Succeed())
		DeferCleanup(func() {
			Eventually(func() error {
				var current kubernetesimalv1alpha1.ControlPlane
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&cp), &current); err != nil {
					return client.IgnoreNotFound(err)
				}
				controllerutil.RemoveFinalizer(&current, holdFinalizer)
				return harness.K8sClient.Update(ctx, &current)
			}, harness.Timeout, harness.Interval).Should(Succeed())
		})
		Expect(harness.K8sClient.Delete(ctx, &cp)).To(Succeed())
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
				ContainSubstring(nptest.ControlPlaneName),
			))
	})

	It("[NP-121] reports a node that is not ready before a node that is being removed", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 3)
		nptest.MarkNode(ctx, names[0], false)
		nptest.MarkNode(ctx, names[1], false)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(3, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady,
				SatisfyAll(ContainSubstring(names[0]), ContainSubstring(names[1]))),
		))

		// One of the nodes that are not ready is removed, and is held while it is being removed. The other one is
		// still not ready, which comes first.
		release := holdMachines(pool)
		DeferCleanup(release)
		nptest.Scale(ctx, pool, 2)
		Eventually(func() (int, error) {
			var nodes kubernetesimalv1alpha1.WorkerNodeList
			if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
				return 0, err
			}
			deleting := 0
			for i := range nodes.Items {
				if !nodes.Items[i].DeletionTimestamp.IsZero() {
					deleting++
				}
			}
			return deleting, nil
		}, nptest.Within, harness.Interval).Should(Equal(1), "no node is being removed")
		Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady,
				Or(ContainSubstring(names[0]), ContainSubstring(names[1]))))
	})

	It("[NP-121] names up to ten nodes that are not ready", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 11, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 11)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(11, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodeNotReady, Not(BeEmpty())),
		))
		status, err := nptest.PoolStatus(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		message := condition(status, kubernetesimalv1alpha1.NodePoolConditionTypeReady).Message
		named := 0
		for _, name := range names {
			if strings.Contains(message, name) {
				named++
			}
		}
		Expect(named).To(Equal(10), "the message names %d nodes: %s", named, message)
	})

	It("[NP-122] changes lastTransitionTime when the status of a condition changes", func() {
		conditionOf := func(pool *kubernetesimalv1alpha1.NodePool, conditionType string) func() (*metav1.Condition, error) {
			return func() (*metav1.Condition, error) {
				status, err := nptest.PoolStatus(ctx, pool)()
				if err != nil {
					return nil, err
				}
				return condition(status, conditionType), nil
			}
		}
		nptest.AvailableControlPlane(ctx, namespace)
		foreign := foreignSecret(namespace, "pool-"+namespace+"-ssh-keypair")
		foreign.create(ctx)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict), nptest.Within,
			harness.Interval).Should(HaveField("Status", metav1.ConditionTrue))
		conflict, err := conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict)()
		Expect(err).NotTo(HaveOccurred())

		// lastTransitionTime has a precision of a second, so a change of it shows after one.
		time.Sleep(1100 * time.Millisecond)
		foreign.remove(ctx)
		Eventually(conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict), nptest.Within,
			harness.Interval).Should(SatisfyAll(
			HaveField("Status", metav1.ConditionFalse),
			HaveField("LastTransitionTime.Time", BeTemporally(">", conflict.LastTransitionTime.Time)),
		))

		names := nptest.WaitForMachines(ctx, pool, 1)
		Eventually(conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeReady), nptest.Within,
			harness.Interval).Should(HaveField("Reason", kubernetesimalv1alpha1.NodePoolReasonNodeNotReady))
		notReady, err := conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeReady)()
		Expect(err).NotTo(HaveOccurred())
		Expect(notReady.Status).To(Equal(metav1.ConditionFalse))

		time.Sleep(1100 * time.Millisecond)
		nptest.MarkReady(ctx, names...)
		Eventually(conditionOf(pool, kubernetesimalv1alpha1.NodePoolConditionTypeReady), nptest.Within,
			harness.Interval).Should(SatisfyAll(
			HaveField("Status", metav1.ConditionTrue),
			HaveField("LastTransitionTime.Time", BeTemporally(">", notReady.LastTransitionTime.Time)),
		))
	})

	It("[NP-122] gives every condition a reason, a message, a lastTransitionTime that changes only with the status, "+
		"and the generation that the operator acted on", func() {
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		var first *metav1.Condition
		Eventually(func() (*metav1.Condition, error) {
			status, err := nptest.PoolStatus(ctx, pool)()
			if err != nil {
				return nil, err
			}
			first = condition(status, kubernetesimalv1alpha1.NodePoolConditionTypeReady)
			return first, nil
		}, nptest.Within, harness.Interval).Should(SatisfyAll(
			Not(BeNil()),
			HaveField("Reason", kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound),
		))
		Expect(nptest.PoolStatus(ctx, pool)()).To(nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
			ContainSubstring(nptest.ControlPlaneName)))

		// lastTransitionTime has a precision of a second, so a change of it would show after one.
		time.Sleep(1100 * time.Millisecond)
		harness.NewControlPlane(ctx, namespace, nptest.ControlPlaneName, "absent", harness.WorkloadServiceCIDR)
		nptest.Scale(ctx, pool, 2)
		current, err := nptest.GetPool(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(HaveField("Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.NodePoolConditionTypeReady),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable),
					HaveField("Message", ContainSubstring(nptest.ControlPlaneName)),
					HaveField("LastTransitionTime", Equal(first.LastTransitionTime)),
					HaveField("ObservedGeneration", current.Generation),
				),
			)))
		Expect(current.Generation).To(BeNumerically(">", first.ObservedGeneration))
		status, err := nptest.PoolStatus(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		for _, c := range status.Conditions {
			Expect(c.Status).To(BeElementOf(metav1.ConditionTrue, metav1.ConditionFalse))
			Expect(c.Reason).NotTo(BeEmpty())
			Expect(c.LastTransitionTime.Time).NotTo(BeZero())
			Expect(c.ObservedGeneration).To(Equal(current.Generation))
		}
	})

	It("[NP-124] tries again until the status is written, and keeps running meanwhile", func() {
		harness.Writes.FailStatus(namespace, "NodePool")
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(func() int { return harness.Writes.StatusAttempts(namespace, "NodePool") }, nptest.Within,
			harness.Interval).Should(BeNumerically(">=", 3))
		Expect(nptest.PoolStatus(ctx, pool)()).To(HaveField("Conditions", BeEmpty()))

		// The node pool of another namespace gets its status meanwhile.
		other := nptest.NewPool(ctx, harness.NewNamespace(ctx), 1, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.PoolStatus(ctx, other), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
				ContainSubstring(nptest.ControlPlaneName),
			))

		harness.Writes.Reset()
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveReady(
				kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound,
				ContainSubstring(nptest.ControlPlaneName),
			))
	})
})
