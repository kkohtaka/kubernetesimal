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

// These tests pin the reasons of the conditions of an EtcdNode, which the table in decision 16 of the plan of the
// specification of etcd clusters gives, and how the conditions change. They claim no requirement, because the kind
// is internal.

// requireCondition returns the condition of a type, and fails unless it has the given status and reason and the
// given generation.
func requireCondition(
	t *testing.T,
	status *EtcdNodeStatus,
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

func TestEtcdNodeStatusWithProvisioned(t *testing.T) {
	failed := (&EtcdNodeStatus{}).WithProvisioned(1, false, "the machine does not answer")
	condition := requireCondition(t, failed, EtcdNodeConditionTypeProvisioned, metav1.ConditionFalse,
		EtcdNodeReasonProvisioningFailed, 1)
	assert.Equal(t, "the machine does not answer", condition.Message)
	assert.False(t, failed.IsProvisioned())

	provisioned := failed.WithProvisioned(2, true, "")
	requireCondition(t, provisioned, EtcdNodeConditionTypeProvisioned, metav1.ConditionTrue,
		EtcdNodeReasonProvisioned, 2)
	assert.True(t, provisioned.IsProvisioned())
	assert.False(t, failed.IsProvisioned(), "the status that a change starts from changed as well")
}

func TestEtcdNodeStatusWithReady(t *testing.T) {
	notReady := (&EtcdNodeStatus{}).WithReady(1, false, "")
	requireCondition(t, notReady, EtcdNodeConditionTypeReady, metav1.ConditionFalse,
		EtcdNodeReasonHealthCheckFailed, 1)
	assert.False(t, notReady.IsReady())
	assert.False(t, notReady.HasBecomeReady())
	assert.Nil(t, notReady.Initialization)

	ready := notReady.WithReady(1, true, "")
	requireCondition(t, ready, EtcdNodeConditionTypeReady, metav1.ConditionTrue,
		EtcdNodeReasonHealthCheckSucceeded, 1)
	assert.True(t, ready.IsReady())
	assert.True(t, ready.HasBecomeReady())

	again := ready.WithReady(1, false, "").WithReady(1, false, "")
	assert.False(t, again.IsReady())
	assert.True(t, again.HasBecomeReady(), "a member that was ready once is no longer one that has become ready")
}

func TestEtcdNodeStatusKeepsTheTimeOfTheLastTransition(t *testing.T) {
	ready := (&EtcdNodeStatus{}).WithReady(1, true, "")
	transition := metav1.NewTime(ready.Conditions[0].LastTransitionTime.Add(-time.Hour))
	ready.Conditions[0].LastTransitionTime = transition

	assert.Equal(t, transition, ready.WithReady(2, true, "").Conditions[0].LastTransitionTime)
	assert.NotEqual(t, transition, ready.WithReady(2, false, "").Conditions[0].LastTransitionTime)
}

func TestEtcdNodeStatusWithMemberFinalized(t *testing.T) {
	failed := (&EtcdNodeStatus{}).WithMemberFinalized(1, false, "the cluster does not answer")
	requireCondition(t, failed, EtcdNodeConditionTypeMemberFinalized, metav1.ConditionFalse,
		EtcdNodeReasonMemberRemovalFailed, 1)
	assert.False(t, failed.IsMemberFinalized())

	finalized := failed.WithMemberFinalized(1, true, "")
	requireCondition(t, finalized, EtcdNodeConditionTypeMemberFinalized, metav1.ConditionTrue,
		EtcdNodeReasonMemberRemoved, 1)
	assert.True(t, finalized.IsMemberFinalized())
}

func TestEtcdNodeStatusWithNameConflict(t *testing.T) {
	assert.Empty(t, (&EtcdNodeStatus{}).WithNameConflict(1, "").Conditions,
		"a node that never had a conflict has the condition NameConflict")

	conflict := (&EtcdNodeStatus{}).WithNameConflict(1, `the Secret "x" is not owned by the operator`)
	condition := requireCondition(t, conflict, EtcdNodeConditionTypeNameConflict, metav1.ConditionTrue,
		EtcdNodeReasonObjectNotOwned, 1)
	assert.Equal(t, `the Secret "x" is not owned by the operator`, condition.Message)
	assert.Equal(t, `the Secret "x" is not owned by the operator`, conflict.NameConflict())

	resolved := conflict.WithNameConflict(1, "")
	requireCondition(t, resolved, EtcdNodeConditionTypeNameConflict, metav1.ConditionFalse,
		EtcdNodeReasonNoConflict, 1)
	assert.Empty(t, resolved.NameConflict())
}

func TestEtcdNodeStatusCutsAMessageThatIsTooLong(t *testing.T) {
	message := strings.Repeat("é", maxConditionMessageLength)
	condition := (&EtcdNodeStatus{}).WithProvisioned(1, false, message).Conditions[0]
	assert.LessOrEqual(t, len(condition.Message), maxConditionMessageLength)
	assert.True(t, utf8.ValidString(condition.Message))
	assert.True(t, strings.HasSuffix(condition.Message, "..."))

	short := (&EtcdNodeStatus{}).WithProvisioned(1, false, "short").Conditions[0]
	assert.Equal(t, "short", short.Message)
}
