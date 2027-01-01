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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim the rows of the table of CLUSTER-176 and their messages, and the independence of Available
// and Ready of CLUSTER-177, on the pure functions of status.go.

const (
	// kubernetesVersionUpToDateType is the type of the condition of CLUSTER-176.
	kubernetesVersionUpToDateType = "KubernetesVersionUpToDate"
	// versionNotAppliedMessage is the message of VersionNotApplied while the ControlPlane object web has v1.36.8 and
	// the Cluster object asks for v1.37.0.
	versionNotAppliedMessage = "The ControlPlane object web has spec.version v1.36.8, and spec.version of the Cluster " +
		"object is v1.37.0. The condition Ready reports it if the update of the ControlPlane object is rejected."
	// kubernetesUpToDateMessage is the message of UpToDate.
	kubernetesUpToDateMessage = "The control plane runs spec.version of the Cluster object."
)

// kubernetesVersionChildren returns the children of a cluster that asks for v1.37.0, with a ControlPlane object of
// spec.version version whose condition VersionUpToDate has reason and observed the generation observed, after change.
func kubernetesVersionChildren(version, reason string, observed int64, change func(*children)) func() children {
	return func() children {
		c := readyChildren()
		c.etcdCreated, c.controlPlaneCreated = true, true
		c.version = "v1.37.0"
		status := metav1.ConditionFalse
		if reason == kubernetesimalv1alpha1.ControlPlaneReasonUpToDate {
			status = metav1.ConditionTrue
		}
		cp := c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane)
		cp.Spec.Version = version
		cp.Status.Version = ptr.To("v1.36.8")
		cp.Status.Conditions = append(cp.Status.Conditions,
			condition(kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate, status, reason, observed))
		change(&c)
		return c
	}
}

func TestKubernetesVersionCondition(t *testing.T) {
	upToDate := kubernetesimalv1alpha1.ControlPlaneReasonUpToDate
	reported := func(reason string) string {
		return "The condition VersionUpToDate of the ControlPlane object web is False with the reason " + reason + "."
	}
	cases := []conditionCase{
		{"[CLUSTER-176] Deleting while the Cluster object is being deleted, before every other row",
			kubernetesVersionChildren("v1.36.8", upToDate, statusTestGeneration, func(c *children) {
				c.deleting = true
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-176] ControlPlaneLost while the ControlPlane object that existed is gone, and names it",
			kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(c *children) {
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it does not exist anymore."},
		{"[CLUSTER-176] ControlPlaneLost while the ControlPlane object that existed is not owned",
			kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(c *children) {
				c.controlPlane = notOwned(c.controlPlane.existing)
			}), metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-176] ControlPlaneLost while the ControlPlane object that existed is being deleted, before " +
			"VersionNotApplied", kubernetesVersionChildren("v1.36.8", upToDate, statusTestGeneration,
			func(c *children) {
				deleting(c.controlPlane)
			}), metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it is being deleted."},
		{"[CLUSTER-176] not ControlPlaneLost while only the Etcd object is lost, which Available and Ready report",
			kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(c *children) {
				c.etcd = missing(etcdObject())
			}), metav1.ConditionTrue, "UpToDate", kubernetesUpToDateMessage},
		{"[CLUSTER-176] VersionNotApplied while the ControlPlane object has another spec.version, with both " +
			"versions, before a condition that is up to date",
			kubernetesVersionChildren("v1.36.8", upToDate, statusTestGeneration, func(*children) {}),
			metav1.ConditionFalse, "VersionNotApplied", versionNotAppliedMessage},
		{"[CLUSTER-176] VersionNotApplied before a condition that is not current",
			kubernetesVersionChildren("v1.36.8", upToDate, 1, func(*children) {}),
			metav1.ConditionFalse, "VersionNotApplied", versionNotAppliedMessage},
		{"[CLUSTER-176] VersionNotApplied before a condition that is absent",
			kubernetesVersionChildren("v1.36.8", upToDate, statusTestGeneration, func(c *children) {
				*c = withoutControlPlaneCondition(*c, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
			}), metav1.ConditionFalse, "VersionNotApplied", versionNotAppliedMessage},
		{"[CLUSTER-176] VersionNotApplied before a reason of the ControlPlane object",
			kubernetesVersionChildren("v1.36.8", kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
				statusTestGeneration, func(*children) {}),
			metav1.ConditionFalse, "VersionNotApplied", versionNotAppliedMessage},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while the ControlPlane object does not exist yet",
			kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(c *children) {
				c.controlPlaneCreated = false
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionFalse, "NotReported", "The ControlPlane object web does not exist yet."},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while a ControlPlane object of the name is not owned, whatever " +
			"version it has", kubernetesVersionChildren("v1.36.8", upToDate, statusTestGeneration,
			func(c *children) {
				c.controlPlaneCreated = false
				c.controlPlane = notOwned(c.controlPlane.existing)
			}), metav1.ConditionFalse, "NotReported",
			"The ControlPlane object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while the condition VersionUpToDate is absent",
			kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(c *children) {
				*c = withoutControlPlaneCondition(*c, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
			}), metav1.ConditionFalse, "NotReported",
			"The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while a condition VersionUpToDate that is True is not current",
			kubernetesVersionChildren("v1.37.0", upToDate, 1, func(*children) {}),
			metav1.ConditionFalse, "NotReported", "The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while a condition VersionUpToDate that is False is not current",
			kubernetesVersionChildren("v1.37.0", kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer, 1,
				func(*children) {}),
			metav1.ConditionFalse, "NotReported", "The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-176] [CLUSTER-073] NotReported while the condition VersionUpToDate is False with a reason that " +
			"CP-267 does not give", kubernetesVersionChildren("v1.37.0", "SomethingElse", statusTestGeneration,
			func(*children) {}), metav1.ConditionFalse, "NotReported", reported("SomethingElse")},
	}
	for _, reason := range []string{
		kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
	} {
		cases = append(cases, conditionCase{
			"[CLUSTER-176] [CLUSTER-073] " + reason + ", the reason of the condition VersionUpToDate of the " +
				"ControlPlane object", kubernetesVersionChildren("v1.37.0", reason, statusTestGeneration,
				func(*children) {}), metav1.ConditionFalse, reason, reported(reason)})
	}
	cases = append(cases,
		conditionCase{"[CLUSTER-176] UpToDate while the condition VersionUpToDate of the ControlPlane object is true " +
			"and current", kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration, func(*children) {}),
			metav1.ConditionTrue, "UpToDate", kubernetesUpToDateMessage},
		conditionCase{"[CLUSTER-176] UpToDate also while a pool is not ready, because the condition says nothing " +
			"about the nodes", kubernetesVersionChildren("v1.37.0", upToDate, statusTestGeneration,
			func(c *children) {
				c.pools[0] = owned(poolObject("web-a"), condition(kubernetesimalv1alpha1.NodePoolConditionTypeReady,
					metav1.ConditionFalse, "WaitingForControlPlaneVersion", statusTestGeneration))
			}), metav1.ConditionTrue, "UpToDate", kubernetesUpToDateMessage},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, kubernetesVersionCondition(tc.children()), kubernetesVersionUpToDateType, tc)
		})
	}
}

// TestKubernetesVersionMessageDoesNotRepeatTheChild shows that the message of KubernetesVersionUpToDate stays the same
// while the message of the condition of the ControlPlane object changes and its reason stays (CLUSTER-176,
// CLUSTER-073).
func TestKubernetesVersionMessageDoesNotRepeatTheChild(t *testing.T) {
	build := func(message string) children {
		c := kubernetesVersionChildren("v1.37.0", kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
			statusTestGeneration, func(*children) {})()
		cp := c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane)
		cp.Status.Conditions[len(cp.Status.Conditions)-1].Message = message
		return c
	}
	first := build("spec.version is v1.37.0: 0 of 2 replicas of the API server run it.")
	second := build("spec.version is v1.37.0: 1 of 2 replicas of the API server run it.")
	if a, b := kubernetesVersionCondition(first), kubernetesVersionCondition(second); a.Message != b.Message {
		t.Errorf("[CLUSTER-176] [CLUSTER-073] the message follows the child: %q, %q", a.Message, b.Message)
	}
}

// TestSetStatusOfTheKubernetesVersion shows that setStatus writes KubernetesVersionUpToDate with the generation of the
// Cluster object, keeps status.version the status.version of the ControlPlane object, and that Available and Ready are
// the same whatever KubernetesVersionUpToDate is (CLUSTER-176, CLUSTER-177).
func TestSetStatusOfTheKubernetesVersion(t *testing.T) {
	var status kubernetesimalv1alpha1.ClusterStatus
	c := kubernetesVersionChildren("v1.37.0", kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
		statusTestGeneration, func(*children) {})()
	setStatus(&status, 7, c)
	got := meta.FindStatusCondition(status.Conditions, kubernetesVersionUpToDateType)
	if got == nil || got.Reason != "UpdatingWorkloadCluster" || got.ObservedGeneration != 7 {
		t.Errorf("[CLUSTER-176] KubernetesVersionUpToDate is %+v, want UpdatingWorkloadCluster of generation 7", got)
	}
	if v := ptr.Deref(status.Version, "<absent>"); v != "v1.36.8" {
		t.Errorf("[CLUSTER-176] status.version is %s, want v1.36.8, the version that the control plane is at", v)
	}

	for _, reason := range []string{
		kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
	} {
		for _, version := range []string{"v1.37.0", "v1.36.8"} {
			c := kubernetesVersionChildren(version, reason, statusTestGeneration, func(*children) {})()
			if got := readyCondition(c); got.Status != metav1.ConditionTrue || got.Reason != "ClusterReady" {
				t.Errorf("[CLUSTER-177] Ready is %s %s with a ControlPlane object at %s that reports %s", got.Status,
					got.Reason, version, reason)
			}
			if got := availableCondition(c); got.Status != metav1.ConditionTrue {
				t.Errorf("[CLUSTER-177] Available is %s with a ControlPlane object at %s that reports %s", got.Status,
					version, reason)
			}
		}
	}
}
