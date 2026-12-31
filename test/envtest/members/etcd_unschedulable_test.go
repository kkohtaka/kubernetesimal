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

package members

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-230 and the part of ETCD-115 that it adds, of docs/specs/etcd/spec.md: while the virtual
// machine of a member cannot be scheduled, the condition Ready of its EtcdNode object says so, and the Etcd object has
// an event of the type Warning with the reason MemberUnschedulable. That the event is recorded again every 30 minutes
// is claimed by a unit test with a clock.
//
// envtest runs no scheduler and no KubeVirt. The fake KubeVirt is held, so that the virtual machine of the member does
// not start, and the tests give its VirtualMachineInstance what KubeVirt copies onto it from a Pod that the scheduler
// cannot place: the phase Pending and the condition PodScheduled False with the reason Unschedulable.

// unschedulableReason is the reason of the event of ETCD-230.
const unschedulableReason = "MemberUnschedulable"

// reportWithin is the time within which ETCD-230 says that the event is recorded.
const reportWithin = time.Minute

// setScheduling gives the VirtualMachineInstance of a member the phase Pending and, unless schedulerText is empty,
// the condition PodScheduled False with the reason Unschedulable and schedulerText as its message.
func setScheduling(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode, schedulerText string) {
	EventuallyWithOffset(1, func() error {
		vmi := harness.GetVirtualMachine(ctx, node)
		vmi.Status.Phase = kubevirtv1.Pending
		vmi.Status.Conditions = nil
		if schedulerText != "" {
			vmi.Status.Conditions = []kubevirtv1.VirtualMachineInstanceCondition{{
				Type:               kubevirtv1.VirtualMachineInstanceConditionType(corev1.PodScheduled),
				Status:             corev1.ConditionFalse,
				Reason:             corev1.PodReasonUnschedulable,
				Message:            schedulerText,
				LastTransitionTime: metav1.Now(),
			}}
		}
		return harness.K8sClient.Update(ctx, vmi)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// letRun takes the phase and the conditions off the VirtualMachineInstance of a member, as before KubeVirt saw it,
// and lets the fake KubeVirt start it.
func letRun(ctx context.Context, namespace string, node *kubernetesimalv1alpha1.EtcdNode) {
	EventuallyWithOffset(1, func() error {
		vmi := harness.GetVirtualMachine(ctx, node)
		vmi.Status.Phase = ""
		vmi.Status.Conditions = nil
		return harness.K8sClient.Update(ctx, vmi)
	}, harness.Timeout, harness.Interval).Should(Succeed())
	ExpectWithOffset(1, harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
}

// unschedulableEvents returns the notes of the events of the type Warning with the reason MemberUnschedulable that were
// recorded for an Etcd object, a note once for each time that the event was recorded.
func unschedulableEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(e.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Type != corev1.EventTypeWarning || event.Reason != unschedulableReason {
				continue
			}
			if event.Regarding.Kind != "Etcd" || event.Regarding.Name != e.Name || event.Regarding.UID != e.UID {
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
		return notes, nil
	}
}

// readyCondition returns the condition Ready of an EtcdNode object.
func readyCondition(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		status, err := harness.NodeStatus(ctx, node)()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady), nil
	}
}

const (
	schedulerText      = "0/1 nodes are available: 1 Insufficient memory."
	otherSchedulerText = "0/2 nodes are available: 1 Insufficient cpu, 1 Insufficient memory."
)

var _ = Describe("Reporting a member whose virtual machine cannot be scheduled", func() {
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

	It("[ETCD-230] [ETCD-115] says so in the condition Ready of the EtcdNode object and in an event of the Etcd "+
		"object within one minute, and goes on once the virtual machine can be scheduled", func() {
		harness.KubeVirt.Hold(namespace)
		e := harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		setScheduling(ctx, node, schedulerText)

		cannotBeScheduled := And(
			Not(BeNil()),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed),
			HaveField("Message", SatisfyAll(
				ContainSubstring("virtual machine"),
				ContainSubstring("cannot be scheduled"),
				Not(ContainSubstring("Insufficient")),
			)),
		)
		Eventually(readyCondition(ctx, node), reportWithin, harness.Interval).Should(cannotBeScheduled)
		Eventually(unschedulableEvents(ctx, e), reportWithin, harness.Interval).Should(ConsistOf(SatisfyAll(
			ContainSubstring(node.Name),
			ContainSubstring("cannot be scheduled"),
			ContainSubstring("No member is removed"),
			ContainSubstring("goes on once the virtual machine can be scheduled"),
		)))
		message := func() (string, error) {
			condition, err := readyCondition(ctx, node)()
			if err != nil || condition == nil {
				return "", err
			}
			return condition.Message, nil
		}
		before, err := message()
		Expect(err).NotTo(HaveOccurred())

		// Another text of the scheduler, for the same cause, changes neither the message nor the number of events,
		// over more than one probe.
		setScheduling(ctx, node, otherSchedulerText)
		Consistently(message, 12*time.Second, harness.Interval).Should(Equal(before))
		Expect(unschedulableEvents(ctx, e)()).To(HaveLen(1))
		Expect(harness.NodeStatus(ctx, node)()).
			To(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeFalse()))

		// The member starts the cluster, so etcd answers only from now on, as in the tests of ETCD-093: a cluster that
		// answered as healthy before its first member was created would make that member join a cluster instead.
		Expect(node.Spec.AsFirstNode).To(BeTrue(), "the member was created to join a cluster")
		harness.EtcdCluster.AnswerHealth(func(string) (bool, error) { return true, nil })
		letRun(ctx, namespace, node)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()),
		))
	})

	It("[ETCD-230] records no event, and says nothing of the scheduling, for a virtual machine that is merely not "+
		"running yet", func() {
		harness.KubeVirt.Hold(namespace)
		e := harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		setScheduling(ctx, node, "")

		Eventually(readyCondition(ctx, node), harness.Timeout, harness.Interval).
			Should(HaveField("Message", ContainSubstring("not been set up")))
		Consistently(func() ([]string, error) {
			condition, err := readyCondition(ctx, node)()
			if err != nil || condition == nil {
				return nil, err
			}
			notes, err := unschedulableEvents(ctx, e)()
			return append(notes, condition.Message), err
		}, 15*time.Second, harness.Interval).Should(And(
			HaveLen(1),
			Not(ContainElement(ContainSubstring("cannot be scheduled"))),
		))
	})
})
