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

// These unit tests claim the rows of the table of CLUSTER-157 and their messages, status.etcdVersion of CLUSTER-150,
// and the independence of Available and Ready of CLUSTER-158, on the pure functions of status.go.

const (
	// notAppliedMessage is the message of VersionNotApplied while the Etcd object web has 3.6.18 and the Cluster
	// object asks for 3.7.5.
	notAppliedMessage = "The Etcd object web has spec.version 3.6.18, and spec.etcd.version of the Cluster object is " +
		"3.7.5. The condition Ready reports it if the update of the Etcd object is rejected."
	// upToDateMessage is the message of UpToDate.
	upToDateMessage = "The etcd cluster runs spec.etcd.version of the Cluster object."
	// higherAdvice is what the message of ClusterVersionHigher adds to the words of CLUSTER-073.
	higherAdvice = " The operator does not take the etcd cluster back to an earlier minor version: change " +
		"spec.etcd.version of the Cluster object to a version of the minor version that etcd reports, which the " +
		"condition VersionUpToDate of the Etcd object names."
)

// versionChildren returns the children of a cluster that asks for etcd 3.7.5, with an Etcd object of spec.version
// version whose condition VersionUpToDate has reason and observed the generation observed, after change.
func versionChildren(version, reason string, observed int64, change func(*children)) func() children {
	return func() children {
		c := readyChildren()
		c.etcdCreated, c.controlPlaneCreated = true, true
		c.etcdVersion = "3.7.5"
		status := metav1.ConditionFalse
		if reason == kubernetesimalv1alpha1.EtcdReasonUpToDate {
			status = metav1.ConditionTrue
		}
		etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		etcd.Spec.Version = ptr.To(version)
		etcd.Status.Version = "3.6.18"
		etcd.Status.Conditions = append(etcd.Status.Conditions,
			condition(kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate, status, reason, observed))
		change(&c)
		return c
	}
}

// unchanged leaves the children as versionChildren builds them.
func unchanged(*children) {}

func TestEtcdVersionCondition(t *testing.T) {
	upToDate := kubernetesimalv1alpha1.EtcdReasonUpToDate
	for _, tc := range []conditionCase{
		{"[CLUSTER-157] Deleting while the Cluster object is being deleted, before every other row",
			versionChildren("3.6.18", upToDate, statusTestGeneration, func(c *children) {
				c.deleting = true
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-157] EtcdLost while the Etcd object that existed is gone, and names it",
			versionChildren("3.7.5", upToDate, statusTestGeneration, func(c *children) {
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-157] EtcdLost while the Etcd object that existed is not owned",
			versionChildren("3.7.5", upToDate, statusTestGeneration, func(c *children) {
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "EtcdLost",
			"The Etcd object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-157] EtcdLost while the Etcd object that existed is being deleted, before VersionNotApplied",
			versionChildren("3.6.18", upToDate, statusTestGeneration, func(c *children) {
				deleting(c.etcd)
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-157] VersionNotApplied while the Etcd object has another spec.version, with both versions, " +
			"before a condition that is up to date", versionChildren("3.6.18", upToDate, statusTestGeneration,
			unchanged), metav1.ConditionFalse, "VersionNotApplied", notAppliedMessage},
		{"[CLUSTER-157] VersionNotApplied before a condition that is not current",
			versionChildren("3.6.18", upToDate, 1, unchanged),
			metav1.ConditionFalse, "VersionNotApplied", notAppliedMessage},
		{"[CLUSTER-157] VersionNotApplied before a reason of the Etcd object",
			versionChildren("3.6.18", kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "VersionNotApplied", notAppliedMessage},
		{"[CLUSTER-157] [CLUSTER-073] NotReported while the Etcd object does not exist yet",
			versionChildren("3.7.5", upToDate, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web does not exist yet."},
		{"[CLUSTER-157] [CLUSTER-073] NotReported while an Etcd object of the name is not owned",
			versionChildren("3.6.18", upToDate, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "NotReported",
			"The Etcd object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-157] [CLUSTER-073] NotReported while the condition VersionUpToDate is absent",
			versionChildren("3.7.5", upToDate, statusTestGeneration, func(c *children) {
				etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
				meta.RemoveStatusCondition(&etcd.Status.Conditions,
					kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web has not reported on its latest spec yet."},
		{"[CLUSTER-157] [CLUSTER-073] NotReported while a condition VersionUpToDate that is True is not current",
			versionChildren("3.7.5", upToDate, 1, unchanged),
			metav1.ConditionFalse, "NotReported", "The Etcd object web has not reported on its latest spec yet."},
		{"[CLUSTER-157] [CLUSTER-073] NotReported while a condition VersionUpToDate that is False is not current",
			versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion, 1, unchanged),
			metav1.ConditionFalse, "NotReported", "The Etcd object web has not reported on its latest spec yet."},
		{"[CLUSTER-157] [CLUSTER-073] ClusterVersionHigher with the advice of ETCD-209",
			versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "ClusterVersionHigher",
			"The condition VersionUpToDate of the Etcd object web is False with the reason ClusterVersionHigher." +
				higherAdvice},
		{"[CLUSTER-157] [CLUSTER-073] MembersOfAnotherVersion",
			versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "MembersOfAnotherVersion",
			"The condition VersionUpToDate of the Etcd object web is False with the reason MembersOfAnotherVersion."},
		{"[CLUSTER-157] [CLUSTER-073] ClusterVersionNotReported",
			versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "ClusterVersionNotReported",
			"The condition VersionUpToDate of the Etcd object web is False with the reason " +
				"ClusterVersionNotReported."},
		{"[CLUSTER-157] UpToDate while the condition VersionUpToDate of the Etcd object is true and current",
			versionChildren("3.7.5", upToDate, statusTestGeneration, unchanged),
			metav1.ConditionTrue, "UpToDate", upToDateMessage},
		{"[CLUSTER-157] UpToDate also while another child is lost, which Available and Ready report",
			versionChildren("3.7.5", upToDate, statusTestGeneration, func(c *children) {
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionTrue, "UpToDate", upToDateMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, etcdVersionCondition(tc.children()), "EtcdVersionUpToDate", tc)
		})
	}
}

// TestEtcdVersionMessageDoesNotRepeatTheChild shows that the message of EtcdVersionUpToDate stays the same while the
// message of the condition of the Etcd object changes and its reason stays (CLUSTER-157, CLUSTER-073).
func TestEtcdVersionMessageDoesNotRepeatTheChild(t *testing.T) {
	build := func(message string) children {
		c := versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion, statusTestGeneration,
			unchanged)()
		etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		etcd.Status.Conditions[len(etcd.Status.Conditions)-1].Message = message
		return c
	}
	first := build("spec.version is 3.7.5: 1 member runs it, and 3 members run another version.")
	second := build("spec.version is 3.7.5: 2 members run it, and 2 members run another version.")
	if a, b := etcdVersionCondition(first), etcdVersionCondition(second); a.Message != b.Message {
		t.Errorf("[CLUSTER-157] [CLUSTER-073] the message follows the child: %q, %q", a.Message, b.Message)
	}
}

func TestEtcdVersionOf(t *testing.T) {
	withVersion := func(version string) *expected {
		e := owned(etcdObject())
		e.existing.(*kubernetesimalv1alpha1.Etcd).Status.Version = version
		return e
	}
	for _, tc := range []struct {
		name    string
		etcd    *expected
		version *string
	}{
		{"[CLUSTER-150] status.version of an owned Etcd object", withVersion("3.6.18"), ptr.To("3.6.18")},
		{"[CLUSTER-150] status.version of an owned Etcd object that is being deleted",
			deleting(withVersion("3.7.5")), ptr.To("3.7.5")},
		{"[CLUSTER-150] none of an Etcd object that does not have it", withVersion(""), nil},
		{"[CLUSTER-150] none while the Etcd object does not exist", missing(etcdObject()), nil},
		{"[CLUSTER-150] none while the Etcd object is not owned", func() *expected {
			e := withVersion("3.6.18")
			e.state = childNotOwned
			return e
		}(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := etcdVersionOf(tc.etcd)
			if (got == nil) != (tc.version == nil) || got != nil && *got != *tc.version {
				t.Errorf("status.etcdVersion %v, want %v", ptr.Deref(got, "<absent>"), ptr.Deref(tc.version, "<absent>"))
			}
		})
	}
}

// TestSetStatusOfTheVersionOfEtcd shows that setStatus writes status.etcdVersion and EtcdVersionUpToDate, with the
// generation of the Cluster object, and that Available and Ready are the same whatever EtcdVersionUpToDate is
// (CLUSTER-150, CLUSTER-157, CLUSTER-158).
func TestSetStatusOfTheVersionOfEtcd(t *testing.T) {
	var status kubernetesimalv1alpha1.ClusterStatus
	c := versionChildren("3.7.5", kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion, statusTestGeneration,
		unchanged)()
	setStatus(&status, 7, c)
	if got := ptr.Deref(status.EtcdVersion, "<absent>"); got != "3.6.18" {
		t.Errorf("[CLUSTER-150] status.etcdVersion is %s, want 3.6.18", got)
	}
	got := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeEtcdVersionUpToDate)
	if got == nil || got.Reason != "MembersOfAnotherVersion" || got.ObservedGeneration != 7 {
		t.Errorf("[CLUSTER-157] EtcdVersionUpToDate is %+v, want MembersOfAnotherVersion of generation 7", got)
	}

	for _, reason := range []string{
		kubernetesimalv1alpha1.EtcdReasonUpToDate,
		kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher,
		kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion,
		kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported,
	} {
		for _, version := range []string{"3.7.5", "3.6.18"} {
			c := versionChildren(version, reason, statusTestGeneration, unchanged)()
			if got := readyCondition(c); got.Status != metav1.ConditionTrue || got.Reason != "ClusterReady" {
				t.Errorf("[CLUSTER-158] Ready is %s %s with an Etcd object at %s that reports %s", got.Status,
					got.Reason, version, reason)
			}
			if got := availableCondition(c); got.Status != metav1.ConditionTrue {
				t.Errorf("[CLUSTER-158] Available is %s with an Etcd object at %s that reports %s", got.Status,
					version, reason)
			}
		}
	}
}
