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

package k8s

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func TestIsUnschedulable(t *testing.T) {
	withCondition := func(conditions ...kubevirtv1.VirtualMachineInstanceCondition) *kubevirtv1.VirtualMachineInstance {
		return &kubevirtv1.VirtualMachineInstance{Status: kubevirtv1.VirtualMachineInstanceStatus{
			Phase:      kubevirtv1.Pending,
			Conditions: conditions,
		}}
	}
	podScheduled := func(status corev1.ConditionStatus, reason string) kubevirtv1.VirtualMachineInstanceCondition {
		return kubevirtv1.VirtualMachineInstanceCondition{
			Type:    kubevirtv1.VirtualMachineInstanceConditionType(corev1.PodScheduled),
			Status:  status,
			Reason:  reason,
			Message: "0/3 nodes are available: 3 Insufficient memory.",
		}
	}

	for _, tc := range []struct {
		name string
		vmi  *kubevirtv1.VirtualMachineInstance
		want bool
	}{
		{
			name: "PodScheduled False with the reason Unschedulable",
			vmi:  withCondition(podScheduled(corev1.ConditionFalse, corev1.PodReasonUnschedulable)),
			want: true,
		},
		{
			name: "PodScheduled False with the reason Unschedulable after another condition",
			vmi: withCondition(
				kubevirtv1.VirtualMachineInstanceCondition{Type: kubevirtv1.VirtualMachineInstanceReady,
					Status: corev1.ConditionFalse},
				podScheduled(corev1.ConditionFalse, corev1.PodReasonUnschedulable),
			),
			want: true,
		},
		{
			name: "PodScheduled False with another reason",
			vmi:  withCondition(podScheduled(corev1.ConditionFalse, "SchedulingGated")),
			want: false,
		},
		{
			name: "PodScheduled True",
			vmi:  withCondition(podScheduled(corev1.ConditionTrue, "")),
			want: false,
		},
		{
			name: "no condition, as a virtual machine that is merely not running yet",
			vmi:  withCondition(),
			want: false,
		},
		{
			name: "no virtual machine",
			vmi:  nil,
			want: false,
		},
	} {
		t.Run("[ETCD-230] "+tc.name, func(t *testing.T) {
			if got := IsUnschedulable(tc.vmi); got != tc.want {
				t.Errorf("IsUnschedulable() = %v, want %v", got, tc.want)
			}
		})
	}
}
