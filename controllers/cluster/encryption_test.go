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

package cluster

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim CLUSTER-141: each case of the condition DataEncrypted of a Cluster object, on the pure
// function of status.go, and that Available and Ready do not depend on it.

func TestDataEncryptedCondition(t *testing.T) {
	dataEncrypted := kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted
	withDataEncrypted := func(status metav1.ConditionStatus, reason string, observed int64) func() children {
		return func() children {
			return withControlPlaneCondition(readyChildren(), condition(dataEncrypted, status, reason, observed))
		}
	}
	cases := []conditionCase{
		{
			name:     "True while the condition of the ControlPlane object is True and current",
			children: withDataEncrypted(metav1.ConditionTrue, "Encrypted", statusTestGeneration),
			status:   metav1.ConditionTrue, reason: "Encrypted",
			message: "The condition DataEncrypted of the ControlPlane object web is True with the reason Encrypted.",
		},
		{
			name:     "True with the reason of a rotation",
			children: withDataEncrypted(metav1.ConditionTrue, "RewritingOldKeys", statusTestGeneration),
			status:   metav1.ConditionTrue, reason: "RewritingOldKeys",
			message: "The condition DataEncrypted of the ControlPlane object web is True with the reason " +
				"RewritingOldKeys.",
		},
		{
			name:     "False with the reason of the ControlPlane object while that is False and current",
			children: withDataEncrypted(metav1.ConditionFalse, "LoadingConfiguration", statusTestGeneration),
			status:   metav1.ConditionFalse, reason: "LoadingConfiguration",
			message: "The condition DataEncrypted of the ControlPlane object web is False with the reason " +
				"LoadingConfiguration.",
		},
		{
			name:     "NotReported while the condition of the ControlPlane object is not current",
			children: withDataEncrypted(metav1.ConditionTrue, "Encrypted", statusTestGeneration-1),
			status:   metav1.ConditionFalse, reason: "NotReported",
			message: "The ControlPlane object web has not reported on its latest spec yet.",
		},
		{
			name:     "NotReported while the ControlPlane object has no condition DataEncrypted",
			children: readyChildren,
			status:   metav1.ConditionFalse, reason: "NotReported",
			message: "The ControlPlane object web has not reported on its latest spec yet.",
		},
		{
			name: "NotReported while the ControlPlane object does not exist yet",
			children: func() children {
				c := readyChildren()
				c.controlPlane = missing(controlPlaneObject())
				return c
			},
			status: metav1.ConditionFalse, reason: "NotReported",
			message: "The ControlPlane object web does not exist yet.",
		},
		{
			name: "NotReported while the ControlPlane object is not owned",
			children: func() children {
				c := readyChildren()
				c.controlPlane = notOwned(controlPlaneObject())
				return c
			},
			status: metav1.ConditionFalse, reason: "NotReported",
			message: "The ControlPlane object web exists and is not owned by the Cluster object.",
		},
		{
			name: "ControlPlaneLost while the ControlPlane object is lost",
			children: func() children {
				c := withDataEncrypted(metav1.ConditionTrue, "Encrypted", statusTestGeneration)()
				c.controlPlane = missing(controlPlaneObject())
				c.controlPlaneCreated = true
				return c
			},
			status: metav1.ConditionFalse, reason: "ControlPlaneLost",
			message: "The ControlPlane object web is lost: it does not exist anymore.",
		},
		{
			name: "ControlPlaneLost while the ControlPlane object is being deleted and the Cluster object is not",
			children: func() children {
				c := withDataEncrypted(metav1.ConditionTrue, "Encrypted", statusTestGeneration)()
				c.controlPlane = deleting(c.controlPlane)
				c.controlPlaneCreated = true
				return c
			},
			status: metav1.ConditionFalse, reason: "ControlPlaneLost",
			message: "The ControlPlane object web is lost: it is being deleted.",
		},
		{
			name: "Deleting once deletion of the Cluster object has been requested",
			children: func() children {
				c := withDataEncrypted(metav1.ConditionTrue, "Encrypted", statusTestGeneration)()
				c.deleting = true
				c.controlPlaneCreated = true
				return c
			},
			status: metav1.ConditionFalse, reason: "Deleting",
			message: "The Cluster object is being deleted.",
		},
	}
	for _, tc := range cases {
		t.Run("[CLUSTER-141] "+tc.name, func(t *testing.T) {
			checkCondition(t, dataEncryptedCondition(tc.children()),
				kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted, tc)
		})
	}
}

func TestAvailableAndReadyDoNotDependOnDataEncrypted(t *testing.T) {
	for _, status := range []metav1.ConditionStatus{metav1.ConditionTrue, metav1.ConditionFalse} {
		c := withControlPlaneCondition(readyChildren(), condition(
			kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted, status, "LoadingConfiguration",
			statusTestGeneration))
		if got := availableCondition(c); got.Status != metav1.ConditionTrue {
			t.Errorf("[CLUSTER-141] Available is %s %s with DataEncrypted %s", got.Status, got.Reason, status)
		}
		if got := readyCondition(c); got.Status != metav1.ConditionTrue {
			t.Errorf("[CLUSTER-141] Ready is %s %s with DataEncrypted %s", got.Status, got.Reason, status)
		}
	}
}

func TestSetStatusSetsDataEncrypted(t *testing.T) {
	var status kubernetesimalv1alpha1.ClusterStatus
	c := withControlPlaneCondition(readyChildren(), condition(
		kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted, metav1.ConditionTrue, "Encrypted",
		statusTestGeneration))
	setStatus(&status, 7, c)
	for _, got := range status.Conditions {
		if got.Type == kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted {
			if got.Status != metav1.ConditionTrue || got.ObservedGeneration != 7 {
				t.Errorf("[CLUSTER-141] got %s with the observed generation %d, want True and 7", got.Status,
					got.ObservedGeneration)
			}
			return
		}
	}
	t.Error("[CLUSTER-141] the status has no condition DataEncrypted")
}
