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

package nodepool

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestSetBootImageUpToDateMessages checks the condition BootImageUpToDate (NP-050) of a node pool that is being
// deleted, whose desired number is zero, and that its messages read well with no node, with one node, and with more:
// a scale-down or a scale-up says how many nodes exist for how many desired, and does not read like a replacement.
func TestSetBootImageUpToDateMessages(t *testing.T) {
	const (
		upToDate  = kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate
		replacing = kubernetesimalv1alpha1.NodePoolReasonReplacing
	)
	for _, tc := range []struct {
		name string
		// desired is spec.replicas, and deleting says whether the NodePool object is being deleted.
		desired  int32
		deleting bool
		// active is the number of nodes that are not being removed, all the number of nodes that exist, and fresh
		// the number of them that boot from spec.bootImage and are ready.
		active, all, fresh int
		wantStatus         metav1.ConditionStatus
		wantReason         string
		wantMessage        string
	}{
		{
			name: "all nodes up to date", desired: 2, active: 2, all: 2, fresh: 2,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "all 2 nodes boot from spec.bootImage and are ready",
		},
		{
			name: "the only node up to date", desired: 1, active: 1, all: 1, fresh: 1,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "the 1 node boots from spec.bootImage and is ready",
		},
		{
			name: "no node desired and none exists", desired: 0, active: 0, all: 0, fresh: 0,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "no node is desired, and none exists",
		},
		{
			name: "a scale-down", desired: 1, active: 3, all: 3, fresh: 3,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "3 nodes exist for 1 desired, and all of them boot from spec.bootImage and are ready",
		},
		{
			name: "a scale-up from one node", desired: 3, active: 1, all: 1, fresh: 1,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "1 node exists for 3 desired, and it boots from spec.bootImage and is ready",
		},
		{
			name: "a scale-up from no node", desired: 1, active: 0, all: 0, fresh: 0,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "no node exists for 1 desired",
		},
		{
			name: "the only node from an old image", desired: 1, active: 1, all: 1, fresh: 0,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "1 node exists for 1 desired, and it does not boot from spec.bootImage",
		},
		{
			name: "every node from an old image", desired: 2, active: 2, all: 2, fresh: 0,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "2 nodes exist for 2 desired, and none of them boots from spec.bootImage",
		},
		{
			name: "a replacement with one new node", desired: 1, active: 1, all: 2, fresh: 1,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "2 nodes exist for 1 desired, and 1 of them boots from spec.bootImage and is ready",
		},
		{
			name: "a replacement with two new nodes", desired: 2, active: 2, all: 3, fresh: 2,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "3 nodes exist for 2 desired, and 2 of them boot from spec.bootImage and are ready",
		},
		{
			name: "[NP-050] a deletion that has removed every node", desired: 1, deleting: true,
			active: 0, all: 0, fresh: 0,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "no node is desired, and none exists",
		},
		{
			name: "[NP-050] a deletion with one node left", desired: 1, deleting: true, active: 0, all: 1, fresh: 1,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "no node is desired, and the 1 node that is being removed boots from spec.bootImage and is ready",
		},
		{
			name: "[NP-050] a deletion with two nodes left", desired: 3, deleting: true, active: 0, all: 2, fresh: 2,
			wantStatus: metav1.ConditionTrue, wantReason: upToDate,
			wantMessage: "no node is desired, and the 2 nodes that are being removed boot from spec.bootImage and are " +
				"ready",
		},
		{
			name: "[NP-050] a deletion that has not started to remove the nodes", desired: 1, deleting: true,
			active: 1, all: 1, fresh: 1,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "1 node exists for 0 desired, and it boots from spec.bootImage and is ready",
		},
		{
			name: "[NP-050] a deletion in the middle of a replacement", desired: 1, deleting: true,
			active: 0, all: 2, fresh: 1,
			wantStatus: metav1.ConditionFalse, wantReason: replacing,
			wantMessage: "2 nodes exist for 0 desired, and 1 of them boots from spec.bootImage and is ready",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &kubernetesimalv1alpha1.NodePool{
				ObjectMeta: metav1.ObjectMeta{Name: "pool", Generation: 4},
				Spec:       kubernetesimalv1alpha1.NodePoolSpec{Replicas: ptr.To(tc.desired)},
			}
			if tc.deleting {
				pool.DeletionTimestamp = ptr.To(metav1.Now())
			}
			counts := &nodeCounts{
				active:    tc.active,
				deleting:  tc.all - tc.active,
				bootImage: bootImageCounts{upToDate: tc.fresh, all: tc.all},
			}
			status := &kubernetesimalv1alpha1.NodePoolStatus{}

			setBootImageUpToDate(status, pool, true, counts)

			got := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate)
			if got == nil {
				t.Fatal("the condition BootImageUpToDate is not set")
			}
			if got.Status != tc.wantStatus || got.Reason != tc.wantReason || got.Message != tc.wantMessage {
				t.Errorf("BootImageUpToDate = %s/%s %q, want %s/%s %q",
					got.Status, got.Reason, got.Message, tc.wantStatus, tc.wantReason, tc.wantMessage)
			}
			if got.ObservedGeneration != pool.Generation {
				t.Errorf("observedGeneration = %d, want %d", got.ObservedGeneration, pool.Generation)
			}
		})
	}
}
