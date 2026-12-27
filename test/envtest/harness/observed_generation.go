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

package harness

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GenerationObserved returns an error unless the conditions of an object have observed its generation: every
// condition, or, when types are given, the condition of each of those types, which then has to exist.
//
// A spec needs it before it checks a condition right after a change to the object, its own or the operator's. Until
// a pass of the operator has acted on the new generation, the status can still be the one that a pass wrote for the
// generation before, and the spec would check that status instead, now and then. The operator also changes the spec
// of some objects itself, such as spec.controlPlaneEndpoint of a ControlPlane object, in a pass whose status names the
// generation that the pass read, so the conditions name the new generation only from the next pass on. A spec polls
// with it, for example inside Eventually.
func GenerationObserved(generation int64, conditions []metav1.Condition, types ...string) error {
	var lagging []string
	if len(types) == 0 {
		for _, condition := range conditions {
			if condition.ObservedGeneration != generation {
				lagging = append(lagging, fmt.Sprintf("the condition %s has observed the generation %d",
					condition.Type, condition.ObservedGeneration))
			}
		}
	}
	for _, conditionType := range types {
		condition := meta.FindStatusCondition(conditions, conditionType)
		switch {
		case condition == nil:
			lagging = append(lagging, fmt.Sprintf("there is no condition %s", conditionType))
		case condition.ObservedGeneration != generation:
			lagging = append(lagging, fmt.Sprintf("the condition %s has observed the generation %d",
				conditionType, condition.ObservedGeneration))
		}
	}
	if len(lagging) > 0 {
		return fmt.Errorf("the object has the generation %d, and %s", generation, strings.Join(lagging, ", and "))
	}
	return nil
}
