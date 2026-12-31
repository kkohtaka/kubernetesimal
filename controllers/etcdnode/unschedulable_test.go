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

package etcdnode

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// pendingMachine returns the VirtualMachineInstance of the member of removalNode, in the phase Pending, with the
// condition PodScheduled of the given status and reason, as KubeVirt copies it from the Pod of the virtual machine, and
// with the text of the scheduler as its message.
func pendingMachine(status corev1.ConditionStatus, reason, schedulerText string) *kubevirtv1.VirtualMachineInstance {
	vmi := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "node", UID: "vmi-uid"},
		Status:     kubevirtv1.VirtualMachineInstanceStatus{Phase: kubevirtv1.Pending},
	}
	if status != "" {
		vmi.Status.Conditions = []kubevirtv1.VirtualMachineInstanceCondition{{
			Type:    kubevirtv1.VirtualMachineInstanceConditionType(corev1.PodScheduled),
			Status:  status,
			Reason:  reason,
			Message: schedulerText,
		}}
	}
	return vmi
}

// unschedulableMachine returns a VirtualMachineInstance of the member of removalNode that cannot be scheduled
// (ETCD-229), with a text of the scheduler.
func unschedulableMachine(schedulerText string) *kubevirtv1.VirtualMachineInstance {
	return pendingMachine(corev1.ConditionFalse, corev1.PodReasonUnschedulable, schedulerText)
}

// nodeWithMachine returns a provisioned EtcdNode as probedNode does, whose client serves a VirtualMachineInstance as
// well.
func nodeWithMachine(t *testing.T, vmi *kubevirtv1.VirtualMachineInstance) (
	*kubernetesimalv1alpha1.EtcdNode, *kubernetesimalv1alpha1.EtcdNodeSpec, *kubernetesimalv1alpha1.EtcdNodeStatus,
	client.Client,
) {
	t.Helper()
	node, spec, status := removalNode()
	node.Generation = testGeneration
	status.ProvisionedVirtualMachineInstanceUID = vmi.UID
	certificate, key := testCertificate(t)
	peer := testService("peer", "10.0.0.2")
	peer.Spec.Ports = []corev1.ServicePort{{Name: "etcd", Port: 2379}}
	c := removalClient(t, []client.Object{
		testSecret("ca", "tls.crt", string(certificate)),
		testSecret("client-cert", "tls.crt", string(certificate)),
		testSecret("client-key", "tls.key", string(key)),
		peer,
		vmi,
	}, "", "", false)
	return node, spec, status, c
}

const schedulerText = "0/3 nodes are available: 3 Insufficient memory. preemption: 0/3 nodes are available: " +
	"3 No preemption victims found for incoming pod."

func TestProberSaysThatTheVirtualMachineOfAMemberCannotBeScheduled(t *testing.T) {
	t.Run("[ETCD-230] [ETCD-115] a member that was never set up says that its virtual machine cannot be scheduled",
		func(t *testing.T) {
			node, spec, status, c := nodeWithMachine(t, unschedulableMachine(schedulerText))
			cluster := &healthCluster{healthy: true}
			prober := &Prober{Client: c, EtcdClient: cluster}
			message, _ := readyMessage(t, prober, node, spec, neverSetUp(status, false))
			if !strings.Contains(message, "virtual machine") || !strings.Contains(message, "cannot be scheduled") {
				t.Errorf("the message is %q, want one that says that the virtual machine cannot be scheduled", message)
			}
			if cluster.checks != 0 {
				t.Errorf("checked the health of the member %d times, want none", cluster.checks)
			}
		})

	t.Run("[ETCD-230] [ETCD-115] a member that was set up says so before its other checks", func(t *testing.T) {
		node, spec, status, c := nodeWithMachine(t, unschedulableMachine(schedulerText))
		cluster := &healthCluster{healthy: true}
		prober := &Prober{Client: c, EtcdClient: cluster}
		message, _ := readyMessage(t, prober, node, spec, status)
		if !strings.Contains(message, "cannot be scheduled") {
			t.Errorf("the message is %q, want one that says that the virtual machine cannot be scheduled", message)
		}
		if cluster.checks != 0 {
			t.Errorf("checked the health of the member %d times, want none", cluster.checks)
		}
	})

	t.Run("[ETCD-115] the message holds nothing of the text of the scheduler, and stays the same when that text "+
		"changes", func(t *testing.T) {
		var messages []string
		var statuses []*kubernetesimalv1alpha1.EtcdNodeStatus
		for _, text := range []string{schedulerText, "0/4 nodes are available: 1 Insufficient cpu, 3 Insufficient memory."} {
			node, spec, status, c := nodeWithMachine(t, unschedulableMachine(text))
			prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
			first := neverSetUp(status, false)
			if len(statuses) > 0 {
				first = statuses[0]
			}
			message, newStatus := readyMessage(t, prober, node, spec, first)
			if strings.Contains(message, "nodes are available") || strings.Contains(message, "Insufficient") {
				t.Errorf("the message %q holds the text of the scheduler", message)
			}
			messages = append(messages, message)
			statuses = append(statuses, newStatus)
		}
		if messages[0] != messages[1] {
			t.Errorf("the messages %q and %q differ for the same cause", messages[0], messages[1])
		}
		if !apiequality.Semantic.DeepEqual(statuses[0], statuses[1]) {
			t.Errorf("the status changed from %+v to %+v", statuses[0], statuses[1])
		}
	})

	for name, vmi := range map[string]*kubevirtv1.VirtualMachineInstance{
		"has no condition PodScheduled":                 pendingMachine("", "", ""),
		"has PodScheduled False with another reason":    pendingMachine(corev1.ConditionFalse, "SchedulingGated", "gated"),
		"has PodScheduled True and has not started yet": pendingMachine(corev1.ConditionTrue, "", ""),
	} {
		t.Run("[ETCD-230] a member whose virtual machine "+name+" does not say that it cannot be scheduled",
			func(t *testing.T) {
				node, spec, status, c := nodeWithMachine(t, vmi)
				prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
				message, _ := readyMessage(t, prober, node, spec, neverSetUp(status, false))
				if strings.Contains(message, "cannot be scheduled") {
					t.Errorf("the message is %q, want one that does not say that the virtual machine cannot be "+
						"scheduled", message)
				}
				if !strings.Contains(message, "not been set up") {
					t.Errorf("the message is %q, want one that says that the member has not been set up", message)
				}
			})
	}
}
