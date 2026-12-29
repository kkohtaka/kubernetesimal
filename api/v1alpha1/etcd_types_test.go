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

package v1alpha1

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The API server requires the version of every Etcd object and fills in its number of replicas, see the tests of
// ETCD-199 and ETCD-002. An object that the operator builds or reads in another way may still lack them.

func TestEtcdSpecVersionOrDefault(t *testing.T) {
	version := "3.5.6"
	assert.Equal(t, "3.5.6", (&EtcdSpec{Version: &version}).VersionOrDefault())
	assert.Equal(t, "3.5.1", (&EtcdSpec{}).VersionOrDefault())
}

func TestEtcdSpecReplicasOrDefault(t *testing.T) {
	replicas := int32(3)
	assert.Equal(t, int32(3), (&EtcdSpec{Replicas: &replicas}).ReplicasOrDefault())
	assert.Equal(t, int32(1), (&EtcdSpec{}).ReplicasOrDefault())
}

// requireEtcdCondition returns the condition of a type, and fails unless it has the given status, reason, and
// generation, and a lastTransitionTime.
func requireEtcdCondition(
	t *testing.T,
	status *EtcdStatus,
	conditionType string,
	want metav1.ConditionStatus,
	reason string,
	generation int64,
) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(status.Conditions, conditionType)
	require.NotNil(t, condition, "no condition %s", conditionType)
	assert.Equal(t, want, condition.Status)
	assert.Equal(t, reason, condition.Reason)
	assert.Equal(t, generation, condition.ObservedGeneration)
	assert.False(t, condition.LastTransitionTime.IsZero())
	return condition
}

func TestEtcdStatusConditions(t *testing.T) {
	t.Run("[ETCD-112] [ETCD-113] Ready has the reason of the health check and the generation that was read",
		func(t *testing.T) {
			notReady := (&EtcdStatus{}).WithReady(1, false, "a Service is not prepared yet")
			condition := requireEtcdCondition(t, notReady, EtcdConditionTypeReady, metav1.ConditionFalse,
				EtcdReasonHealthCheckFailed, 1)
			assert.Equal(t, "a Service is not prepared yet", condition.Message)
			assert.False(t, notReady.IsReady())

			ready := notReady.WithReady(2, true, "")
			requireEtcdCondition(t, ready, EtcdConditionTypeReady, metav1.ConditionTrue,
				EtcdReasonHealthCheckSucceeded, 2)
			assert.True(t, ready.IsReady())
			assert.False(t, notReady.IsReady(), "the status that a change starts from changed as well")
		})

	t.Run("[ETCD-112] [ETCD-113] MembersHealthy has the reason of the case that applies", func(t *testing.T) {
		healthy := (&EtcdStatus{}).WithMembersHealthy(4, "")
		requireEtcdCondition(t, healthy, EtcdConditionTypeMembersHealthy, metav1.ConditionTrue,
			EtcdReasonMembersHealthy, 4)
		assert.True(t, healthy.AreMembersHealthy())

		for _, reason := range []string{
			EtcdReasonMemberListUnavailable,
			EtcdReasonMemberUnexpected,
			EtcdReasonMemberNotAnswering,
			EtcdReasonMemberMissing,
		} {
			unhealthy := healthy.WithMembersUnhealthy(5, reason, `a member "x"`)
			condition := requireEtcdCondition(t, unhealthy, EtcdConditionTypeMembersHealthy, metav1.ConditionFalse,
				reason, 5)
			assert.Equal(t, `a member "x"`, condition.Message)
			assert.False(t, unhealthy.AreMembersHealthy())
		}
		assert.Equal(t, []string{
			"MembersHealthy", "MemberListUnavailable", "MemberUnexpected", "MemberNotAnswering", "MemberMissing",
		}, []string{
			EtcdReasonMembersHealthy, EtcdReasonMemberListUnavailable, EtcdReasonMemberUnexpected,
			EtcdReasonMemberNotAnswering, EtcdReasonMemberMissing,
		})
	})

	t.Run("[ETCD-112] [ETCD-113] NameConflict has the reason ObjectNotOwned while there is a conflict, and "+
		"NoConflict once there is none", func(t *testing.T) {
		assert.Empty(t, (&EtcdStatus{}).WithNameConflict(1, "").Conditions,
			"a cluster that never had a conflict has the condition NameConflict")

		conflict := (&EtcdStatus{}).WithNameConflict(1, `the Secret "x" is not owned by the operator`)
		condition := requireEtcdCondition(t, conflict, EtcdConditionTypeNameConflict, metav1.ConditionTrue,
			EtcdReasonObjectNotOwned, 1)
		assert.Equal(t, `the Secret "x" is not owned by the operator`, condition.Message)
		assert.Equal(t, `the Secret "x" is not owned by the operator`, conflict.NameConflict())

		resolved := conflict.WithNameConflict(2, "")
		requireEtcdCondition(t, resolved, EtcdConditionTypeNameConflict, metav1.ConditionFalse,
			EtcdReasonNoConflict, 2)
		assert.Empty(t, resolved.NameConflict())
		assert.Equal(t, []string{"HealthCheckSucceeded", "HealthCheckFailed", "ObjectNotOwned", "NoConflict"},
			[]string{EtcdReasonHealthCheckSucceeded, EtcdReasonHealthCheckFailed, EtcdReasonObjectNotOwned,
				EtcdReasonNoConflict})
	})

	t.Run("[ETCD-112] lastTransitionTime changes only when the status of a condition changes", func(t *testing.T) {
		status := (&EtcdStatus{}).
			WithReady(1, true, "").
			WithMembersHealthy(1, "").
			WithNameConflict(1, "conflict")
		earlier := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
		for i := range status.Conditions {
			status.Conditions[i].LastTransitionTime = earlier
		}

		same := status.
			WithReady(2, true, "").
			WithMembersHealthy(2, "").
			WithNameConflict(2, "another conflict")
		for _, conditionType := range []string{
			EtcdConditionTypeReady, EtcdConditionTypeMembersHealthy, EtcdConditionTypeNameConflict,
		} {
			condition := meta.FindStatusCondition(same.Conditions, conditionType)
			require.NotNil(t, condition)
			assert.Equal(t, earlier, condition.LastTransitionTime, conditionType)
			assert.Equal(t, int64(2), condition.ObservedGeneration, conditionType)
		}

		changed := status.
			WithReady(2, false, "").
			WithMembersUnhealthy(2, EtcdReasonMemberMissing, "").
			WithNameConflict(2, "")
		for _, conditionType := range []string{
			EtcdConditionTypeReady, EtcdConditionTypeMembersHealthy, EtcdConditionTypeNameConflict,
		} {
			condition := meta.FindStatusCondition(changed.Conditions, conditionType)
			require.NotNil(t, condition)
			assert.True(t, condition.LastTransitionTime.After(earlier.Time), conditionType)
		}
		assert.Len(t, changed.Conditions, 3, "a condition was added twice")
	})

	t.Run("[ETCD-112] a message longer than the schema accepts is cut short", func(t *testing.T) {
		message := strings.Repeat("é", maxConditionMessageLength)
		condition := (&EtcdStatus{}).WithReady(1, false, message).Conditions[0]
		assert.LessOrEqual(t, len(condition.Message), maxConditionMessageLength)
		assert.True(t, utf8.ValidString(condition.Message))
	})
}

func TestEtcdStatusBecameReady(t *testing.T) {
	t.Run("[ETCD-114] becameReady is absent until Ready is True, and then true for good", func(t *testing.T) {
		notReady := (&EtcdStatus{}).WithReady(1, false, "")
		assert.Nil(t, notReady.Initialization)
		assert.False(t, notReady.HasBecomeReady())

		ready := notReady.WithReady(1, true, "")
		require.NotNil(t, ready.Initialization)
		require.NotNil(t, ready.Initialization.BecameReady)
		assert.True(t, *ready.Initialization.BecameReady)
		assert.True(t, ready.HasBecomeReady())

		again := ready.WithReady(2, false, "the cluster does not answer").WithReady(3, false, "")
		assert.False(t, again.IsReady())
		assert.True(t, again.HasBecomeReady(), "a cluster that was ready once is no longer one that has become ready")
		assert.True(t, again.WithReady(4, true, "").HasBecomeReady())
	})
}
