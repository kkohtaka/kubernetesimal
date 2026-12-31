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

// These unit tests claim the rows of the table of CLUSTER-163, the messages of CLUSTER-164, and the independence of
// Available and Ready of CLUSTER-165, on the pure functions of status.go.

const (
	// membersHealthyMessage is the message of EtcdMembersHealthy when it is True.
	membersHealthyMessage = "The etcd cluster has the members that spec.etcd.replicas of the Cluster object asks " +
		"for, and each of them answers."
	// tooFewMembersMessage is the message of TooFewMembers for the Etcd object web.
	tooFewMembersMessage = "The status.readyReplicas of the Etcd object web is less than spec.etcd.replicas of the " +
		"Cluster object."
	// memberChangeAdvice is what the message of MemberMissing, MemberUnexpected, and MemberNotAnswering adds.
	memberChangeAdvice = " The condition is False in the same way for the minutes in which a member is added, " +
		"replaced, or removed. The condition Ready of the EtcdNode object of the member and the events of the Etcd " +
		"object say why a member does not come."
)

// copiedMessage is the message of EtcdMembersHealthy with a reason of the Etcd object web, without what the three
// reasons of a member add.
func copiedMessage(reason string) string {
	return "The condition MembersHealthy of the Etcd object web is False with the reason " + reason +
		", and its message names the member."
}

// membersChildren returns the children of a cluster that asks for replicas members of etcd, with an Etcd object of
// readyReplicas ready members whose condition MembersHealthy has reason and observed the generation observed, after
// change. An empty reason leaves the condition out.
func membersChildren(replicas, readyReplicas int32, reason string, observed int64, change func(*children)) func() children {
	return func() children {
		c := readyChildren()
		c.etcdCreated, c.controlPlaneCreated = true, true
		c.etcdReplicas = replicas
		etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		etcd.Status.ReadyReplicas = readyReplicas
		if reason != "" {
			status := metav1.ConditionFalse
			if reason == kubernetesimalv1alpha1.EtcdReasonMembersHealthy {
				status = metav1.ConditionTrue
			}
			etcd.Status.Conditions = append(etcd.Status.Conditions,
				condition(kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy, status, reason, observed))
		}
		change(&c)
		return c
	}
}

func TestEtcdMembersCondition(t *testing.T) {
	healthy := kubernetesimalv1alpha1.EtcdReasonMembersHealthy
	missingMember := kubernetesimalv1alpha1.EtcdReasonMemberMissing
	for _, tc := range []conditionCase{
		{"[CLUSTER-163] Deleting while the Cluster object is being deleted, before every other row",
			membersChildren(3, 1, missingMember, statusTestGeneration, func(c *children) {
				c.deleting = true
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-163] Deleting while the Cluster object is being deleted and the members are healthy",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) { c.deleting = true }),
			metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-163] EtcdLost while the Etcd object that existed is gone, and names it",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-163] EtcdLost while the Etcd object that existed is not owned",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "EtcdLost",
			"The Etcd object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-163] EtcdLost while the Etcd object that existed is being deleted, before its condition",
			membersChildren(3, 1, missingMember, statusTestGeneration, func(c *children) {
				deleting(c.etcd)
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-163] [CLUSTER-073] NotReported while the Etcd object does not exist yet",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web does not exist yet."},
		{"[CLUSTER-163] [CLUSTER-073] NotReported while an Etcd object of the name is not owned",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "NotReported",
			"The Etcd object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-163] [CLUSTER-073] NotReported while an Etcd object that was never owned is being deleted",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				deleting(c.etcd)
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web is being deleted."},
		{"[CLUSTER-163] [CLUSTER-073] NotReported while the Etcd object does not have the condition, before " +
			"TooFewMembers", membersChildren(3, 0, "", statusTestGeneration, unchanged),
			metav1.ConditionFalse, "NotReported", "The Etcd object web does not have the condition MembersHealthy yet."},
		{"[CLUSTER-163] [CLUSTER-073] NotReported while the condition of the Etcd object is neither True nor False",
			membersChildren(3, 3, "", statusTestGeneration, func(c *children) {
				etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
				etcd.Status.Conditions = append(etcd.Status.Conditions, condition(
					kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy, metav1.ConditionUnknown, "Probing",
					statusTestGeneration))
			}), metav1.ConditionFalse, "NotReported",
			"The Etcd object web does not have the condition MembersHealthy yet."},
		{"[CLUSTER-163] [CLUSTER-164] MemberListUnavailable, copied, before TooFewMembers",
			membersChildren(3, 0, kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "MemberListUnavailable",
			"The condition MembersHealthy of the Etcd object web is False with the reason MemberListUnavailable, " +
				"and its message names the member or says why the member list was not obtained."},
		{"[CLUSTER-163] [CLUSTER-164] MemberUnexpected, copied, before TooFewMembers",
			membersChildren(3, 1, kubernetesimalv1alpha1.EtcdReasonMemberUnexpected, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "MemberUnexpected",
			copiedMessage("MemberUnexpected") + memberChangeAdvice},
		{"[CLUSTER-163] [CLUSTER-164] MemberNotAnswering, copied, with every member ready",
			membersChildren(3, 3, kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering, statusTestGeneration,
				unchanged), metav1.ConditionFalse, "MemberNotAnswering",
			copiedMessage("MemberNotAnswering") + memberChangeAdvice},
		{"[CLUSTER-163] [CLUSTER-164] MemberMissing, copied, before TooFewMembers",
			membersChildren(3, 2, missingMember, statusTestGeneration, unchanged),
			metav1.ConditionFalse, "MemberMissing", copiedMessage("MemberMissing") + memberChangeAdvice},
		{"[CLUSTER-163] [CLUSTER-164] a reason of the Etcd object that the table does not name is copied as it is",
			membersChildren(3, 3, "MemberSlow", statusTestGeneration, unchanged),
			metav1.ConditionFalse, "MemberSlow", copiedMessage("MemberSlow")},
		{"[CLUSTER-163] a condition of the Etcd object that is False and not current is copied",
			membersChildren(3, 3, missingMember, 1, unchanged),
			metav1.ConditionFalse, "MemberMissing", copiedMessage("MemberMissing") + memberChangeAdvice},
		{"[CLUSTER-163] [CLUSTER-164] TooFewMembers while status.readyReplicas of the Etcd object is absent",
			membersChildren(3, 0, healthy, statusTestGeneration, unchanged),
			metav1.ConditionFalse, "TooFewMembers", tooFewMembersMessage},
		{"[CLUSTER-163] [CLUSTER-164] TooFewMembers while status.readyReplicas is less than spec.etcd.replicas",
			membersChildren(3, 2, healthy, statusTestGeneration, unchanged),
			metav1.ConditionFalse, "TooFewMembers", tooFewMembersMessage},
		{"[CLUSTER-163] [CLUSTER-164] TooFewMembers compares with spec.etcd.replicas of the Cluster object, not " +
			"with spec.replicas of the Etcd object", membersChildren(5, 3, healthy, statusTestGeneration,
			func(c *children) {
				c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Spec.Replicas = ptr.To[int32](3)
			}), metav1.ConditionFalse, "TooFewMembers", tooFewMembersMessage},
		{"[CLUSTER-163] MembersHealthy while status.readyReplicas is spec.etcd.replicas",
			membersChildren(3, 3, healthy, statusTestGeneration, unchanged),
			metav1.ConditionTrue, "MembersHealthy", membersHealthyMessage},
		{"[CLUSTER-163] MembersHealthy while status.readyReplicas is more than spec.etcd.replicas",
			membersChildren(3, 4, healthy, statusTestGeneration, unchanged),
			metav1.ConditionTrue, "MembersHealthy", membersHealthyMessage},
		{"[CLUSTER-163] MembersHealthy with a cluster of one member",
			membersChildren(1, 1, healthy, statusTestGeneration, unchanged),
			metav1.ConditionTrue, "MembersHealthy", membersHealthyMessage},
		{"[CLUSTER-163] MembersHealthy while the condition of the Etcd object is True and not current",
			membersChildren(3, 3, healthy, 1, unchanged),
			metav1.ConditionTrue, "MembersHealthy", membersHealthyMessage},
		{"[CLUSTER-163] MembersHealthy also while the ControlPlane object is lost, which Available and Ready report",
			membersChildren(3, 3, healthy, statusTestGeneration, func(c *children) {
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionTrue, "MembersHealthy", membersHealthyMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, etcdMembersCondition(tc.children()), "EtcdMembersHealthy", tc)
		})
	}
}

// TestTheMessageOfEtcdMembersIsStable shows that the message of EtcdMembersHealthy holds no name of a member and no
// number: it stays the same while the message of the condition of the Etcd object and the number of ready members
// change, and the case and the reason stay (CLUSTER-164).
func TestTheMessageOfEtcdMembersIsStable(t *testing.T) {
	build := func(reason string, readyReplicas int32, message string) children {
		c := membersChildren(5, readyReplicas, reason, statusTestGeneration, unchanged)()
		etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		etcd.Status.Conditions[len(etcd.Status.Conditions)-1].Message = message
		return c
	}
	for _, reason := range []string{
		kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
		kubernetesimalv1alpha1.EtcdReasonMemberUnexpected,
		kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
		kubernetesimalv1alpha1.EtcdReasonMemberMissing,
		kubernetesimalv1alpha1.EtcdReasonMembersHealthy,
	} {
		first := etcdMembersCondition(build(reason, 1, `the members "web-a" and "web-b" are not in the member list`))
		second := etcdMembersCondition(build(reason, 3, `the member "web-c" is not in the member list`))
		if first.Reason != second.Reason || first.Message != second.Message {
			t.Errorf("[CLUSTER-164] the message follows the Etcd object with %s: %s %q, %s %q", reason,
				first.Reason, first.Message, second.Reason, second.Message)
		}
		for _, text := range []string{"web-a", "web-b", "web-c", "1", "3", "5"} {
			for _, message := range []string{first.Message, second.Message} {
				if containsWord(message, text) {
					t.Errorf("[CLUSTER-164] the message with %s holds %q: %q", reason, text, message)
				}
			}
		}
	}
}

// containsWord says whether a message holds text as a word of its own, so that "web" of the name of the Etcd object
// does not count as "web-a".
func containsWord(message, text string) bool {
	word := ""
	for _, r := range message + " " {
		switch r {
		case ' ', ',', '.', '"':
			if word == text {
				return true
			}
			word = ""
		default:
			word += string(r)
		}
	}
	return false
}

// TestSetStatusOfTheMembersOfEtcd shows that setStatus writes EtcdMembersHealthy with the generation of the Cluster
// object (CLUSTER-163), and that Available and Ready are the same whatever EtcdMembersHealthy is (CLUSTER-165).
func TestSetStatusOfTheMembersOfEtcd(t *testing.T) {
	var status kubernetesimalv1alpha1.ClusterStatus
	setStatus(&status, 7, membersChildren(3, 2, kubernetesimalv1alpha1.EtcdReasonMemberMissing, statusTestGeneration,
		unchanged)())
	got := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeEtcdMembersHealthy)
	if got == nil || got.Status != metav1.ConditionFalse || got.Reason != "MemberMissing" || got.ObservedGeneration != 7 {
		t.Errorf("[CLUSTER-163] EtcdMembersHealthy is %+v, want False MemberMissing of generation 7", got)
	}

	for _, reason := range []string{
		"",
		kubernetesimalv1alpha1.EtcdReasonMembersHealthy,
		kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
		kubernetesimalv1alpha1.EtcdReasonMemberUnexpected,
		kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
		kubernetesimalv1alpha1.EtcdReasonMemberMissing,
	} {
		for _, readyReplicas := range []int32{0, 1, 3} {
			c := membersChildren(3, readyReplicas, reason, statusTestGeneration, unchanged)()
			if got := readyCondition(c); got.Status != metav1.ConditionTrue || got.Reason != "ClusterReady" {
				t.Errorf("[CLUSTER-165] Ready is %s %s with an Etcd object of %d ready members that reports %q",
					got.Status, got.Reason, readyReplicas, reason)
			}
			if got := availableCondition(c); got.Status != metav1.ConditionTrue {
				t.Errorf("[CLUSTER-165] Available is %s with an Etcd object of %d ready members that reports %q",
					got.Status, readyReplicas, reason)
			}
		}
	}
}
