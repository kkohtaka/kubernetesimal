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

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim the rows of the table of CLUSTER-161 and their messages, and the independence of Available
// and Ready of CLUSTER-162, on the pure functions of status.go.

const (
	// databaseSizeType is the type of the condition of CLUSTER-161.
	databaseSizeType = "EtcdDatabaseSizeWithinLimit"
	// withinLimitMessage is the message of EtcdDatabaseSizeWithinLimit when it is True.
	withinLimitMessage = "The database of the etcd cluster is below the size at which the operator warns."
	// nearLimitMessage is the message of NearLimit for the Etcd object web.
	nearLimitMessage = "The condition DatabaseSizeWithinLimit of the Etcd object web is False with the reason " +
		"NearLimit, and its message names the members. spec.etcd.virtualMachine.memory of the Cluster object " +
		"gives the members more memory."
	// quotaExceededMessage is the message of QuotaExceeded for the Etcd object web.
	quotaExceededMessage = "The condition DatabaseSizeWithinLimit of the Etcd object web is False with the reason " +
		"QuotaExceeded, and its message says for which members the space alarm of etcd is raised."
)

// databaseChildren returns the ready children of a cluster whose Etcd object has the condition
// DatabaseSizeWithinLimit with reason, which observed the generation observed, after change. An empty reason leaves
// the condition out.
func databaseChildren(reason string, observed int64, change func(*children)) func() children {
	return func() children {
		c := readyChildren()
		c.etcdCreated, c.controlPlaneCreated = true, true
		if reason != "" {
			status := metav1.ConditionFalse
			if reason == kubernetesimalv1alpha1.EtcdReasonWithinLimit {
				status = metav1.ConditionTrue
			}
			etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
			etcd.Status.Conditions = append(etcd.Status.Conditions,
				condition(kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit, status, reason, observed))
		}
		change(&c)
		return c
	}
}

func TestEtcdDatabaseSizeCondition(t *testing.T) {
	within := kubernetesimalv1alpha1.EtcdReasonWithinLimit
	near := kubernetesimalv1alpha1.EtcdReasonNearLimit
	quota := kubernetesimalv1alpha1.EtcdReasonQuotaExceeded
	for _, tc := range []conditionCase{
		{"[CLUSTER-161] Deleting while the Cluster object is being deleted, before every other row",
			databaseChildren(quota, statusTestGeneration, func(c *children) {
				c.deleting = true
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-161] Deleting while the Cluster object is being deleted and the database is within its limit",
			databaseChildren(within, statusTestGeneration, func(c *children) { c.deleting = true }),
			metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-161] EtcdLost while the Etcd object that existed is gone, and names it",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-161] EtcdLost while the Etcd object that existed is not owned",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "EtcdLost",
			"The Etcd object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-161] EtcdLost while the Etcd object that existed is being deleted, before its condition",
			databaseChildren(near, statusTestGeneration, func(c *children) {
				deleting(c.etcd)
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-161] [CLUSTER-073] NotReported while the Etcd object does not exist yet",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = missing(etcdObject())
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web does not exist yet."},
		{"[CLUSTER-161] [CLUSTER-073] NotReported while an Etcd object of the name is not owned",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				c.etcd = notOwned(c.etcd.existing)
			}), metav1.ConditionFalse, "NotReported",
			"The Etcd object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-161] [CLUSTER-073] NotReported while an Etcd object that was never owned is being deleted",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.etcdCreated = false
				deleting(c.etcd)
			}), metav1.ConditionFalse, "NotReported", "The Etcd object web is being deleted."},
		{"[CLUSTER-161] [CLUSTER-073] NotReported while the Etcd object does not have the condition, as before its " +
			"first member has answered", databaseChildren("", statusTestGeneration, unchanged),
			metav1.ConditionFalse, "NotReported",
			"The Etcd object web does not have the condition DatabaseSizeWithinLimit yet."},
		{"[CLUSTER-161] [CLUSTER-073] NotReported while the condition of the Etcd object is neither True nor False",
			databaseChildren("", statusTestGeneration, func(c *children) {
				etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
				etcd.Status.Conditions = append(etcd.Status.Conditions, condition(
					kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit, metav1.ConditionUnknown,
					"Probing", statusTestGeneration))
			}), metav1.ConditionFalse, "NotReported",
			"The Etcd object web does not have the condition DatabaseSizeWithinLimit yet."},
		{"[CLUSTER-161] [CLUSTER-073] NearLimit, copied, and the message says that " +
			"spec.etcd.virtualMachine.memory gives the members more memory",
			databaseChildren(near, statusTestGeneration, unchanged),
			metav1.ConditionFalse, "NearLimit", nearLimitMessage},
		{"[CLUSTER-161] [CLUSTER-073] QuotaExceeded, copied",
			databaseChildren(quota, statusTestGeneration, unchanged),
			metav1.ConditionFalse, "QuotaExceeded", quotaExceededMessage},
		{"[CLUSTER-161] a reason of the Etcd object that the table does not name is copied as it is, since there " +
			"is one source", databaseChildren("DatabaseSlow", statusTestGeneration, unchanged),
			metav1.ConditionFalse, "DatabaseSlow",
			"The condition DatabaseSizeWithinLimit of the Etcd object web is False with the reason DatabaseSlow."},
		{"[CLUSTER-161] NearLimit while the condition of the Etcd object is False and not current",
			databaseChildren(near, 1, unchanged),
			metav1.ConditionFalse, "NearLimit", nearLimitMessage},
		{"[CLUSTER-161] WithinLimit while the condition of the Etcd object is True",
			databaseChildren(within, statusTestGeneration, unchanged),
			metav1.ConditionTrue, "WithinLimit", withinLimitMessage},
		{"[CLUSTER-161] WithinLimit while the condition of the Etcd object is True and not current",
			databaseChildren(within, 1, unchanged),
			metav1.ConditionTrue, "WithinLimit", withinLimitMessage},
		{"[CLUSTER-161] WithinLimit also while the ControlPlane object is lost, which Available and Ready report",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionTrue, "WithinLimit", withinLimitMessage},
		{"[CLUSTER-161] WithinLimit also while the Etcd object is not ready",
			databaseChildren(within, statusTestGeneration, func(c *children) {
				etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
				etcd.Status.Conditions[0] = condition(kubernetesimalv1alpha1.EtcdConditionTypeReady,
					metav1.ConditionFalse, "HealthCheckFailed", statusTestGeneration)
			}), metav1.ConditionTrue, "WithinLimit", withinLimitMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, etcdDatabaseSizeCondition(tc.children()), databaseSizeType, tc)
		})
	}
}

// TestTheMessageOfEtcdDatabaseSizeIsStable shows that the message of EtcdDatabaseSizeWithinLimit does not repeat the
// message of the condition of the Etcd object, which names the members and the warning size: it stays the same while
// that message changes, and the reason stays (CLUSTER-073).
func TestTheMessageOfEtcdDatabaseSizeIsStable(t *testing.T) {
	build := func(reason, message string) children {
		c := databaseChildren(reason, statusTestGeneration, unchanged)()
		etcd := c.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		etcd.Status.Conditions[len(etcd.Status.Conditions)-1].Message = message
		return c
	}
	for _, reason := range []string{
		kubernetesimalv1alpha1.EtcdReasonNearLimit,
		kubernetesimalv1alpha1.EtcdReasonQuotaExceeded,
		kubernetesimalv1alpha1.EtcdReasonWithinLimit,
	} {
		first := etcdDatabaseSizeCondition(build(reason, "the database of the member web-a is near 429496729 bytes"))
		second := etcdDatabaseSizeCondition(build(reason, "the database of the members web-b and web-c is near"))
		if first.Reason != second.Reason || first.Message != second.Message {
			t.Errorf("[CLUSTER-161] the message follows the Etcd object with %s: %s %q, %s %q", reason,
				first.Reason, first.Message, second.Reason, second.Message)
		}
		for _, text := range []string{"web-a", "web-b", "web-c", "429496729"} {
			if containsWord(first.Message, text) {
				t.Errorf("[CLUSTER-161] the message with %s holds %q: %q", reason, text, first.Message)
			}
		}
	}
}

// TestSetStatusOfTheDatabaseOfEtcd shows that setStatus writes EtcdDatabaseSizeWithinLimit with the generation of the
// Cluster object (CLUSTER-161), and that Available and Ready are the same whatever it is (CLUSTER-162).
func TestSetStatusOfTheDatabaseOfEtcd(t *testing.T) {
	var status kubernetesimalv1alpha1.ClusterStatus
	setStatus(&status, 7, databaseChildren(kubernetesimalv1alpha1.EtcdReasonNearLimit, statusTestGeneration,
		unchanged)())
	got := meta.FindStatusCondition(status.Conditions, databaseSizeType)
	if got == nil || got.Status != metav1.ConditionFalse || got.Reason != "NearLimit" || got.ObservedGeneration != 7 {
		t.Errorf("[CLUSTER-161] EtcdDatabaseSizeWithinLimit is %+v, want False NearLimit of generation 7", got)
	}

	for _, reason := range []string{
		"",
		kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		kubernetesimalv1alpha1.EtcdReasonNearLimit,
		kubernetesimalv1alpha1.EtcdReasonQuotaExceeded,
	} {
		c := databaseChildren(reason, statusTestGeneration, unchanged)()
		if got := readyCondition(c); got.Status != metav1.ConditionTrue || got.Reason != "ClusterReady" {
			t.Errorf("[CLUSTER-162] Ready is %s %s with an Etcd object that reports %q", got.Status, got.Reason,
				reason)
		}
		if got := availableCondition(c); got.Status != metav1.ConditionTrue {
			t.Errorf("[CLUSTER-162] Available is %s with an Etcd object that reports %q", got.Status, reason)
		}
	}
}
