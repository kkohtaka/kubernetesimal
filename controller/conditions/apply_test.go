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

package conditions_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kkohtaka/kubernetesimal/controller/conditions"
)

func TestApplyConfigurations(t *testing.T) {
	since := metav1.NewTime(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))
	all := []metav1.Condition{
		{Type: "A", Status: metav1.ConditionTrue, ObservedGeneration: 2, LastTransitionTime: since, Reason: "Yes", Message: "a"},
		{Type: "B", Status: metav1.ConditionFalse, ObservedGeneration: 3, LastTransitionTime: since, Reason: "No"},
		{Type: "C", Status: metav1.ConditionTrue, ObservedGeneration: 4, LastTransitionTime: since, Reason: "Yes"},
	}

	t.Run("returns the conditions of the types in their order, with every field", func(t *testing.T) {
		assert.Equal(t, []*metav1ac.ConditionApplyConfiguration{
			{
				Type: ptr.To("C"), Status: ptr.To(metav1.ConditionTrue), ObservedGeneration: ptr.To(int64(4)),
				LastTransitionTime: &since, Reason: ptr.To("Yes"), Message: ptr.To(""),
			},
			{
				Type: ptr.To("A"), Status: ptr.To(metav1.ConditionTrue), ObservedGeneration: ptr.To(int64(2)),
				LastTransitionTime: &since, Reason: ptr.To("Yes"), Message: ptr.To("a"),
			},
		}, conditions.ApplyConfigurations(all, "C", "A"))
	})

	t.Run("leaves out the types that the conditions do not have", func(t *testing.T) {
		assert.Empty(t, conditions.ApplyConfigurations(all, "D"))
		assert.Empty(t, conditions.ApplyConfigurations(nil, "A"))
	})
}
