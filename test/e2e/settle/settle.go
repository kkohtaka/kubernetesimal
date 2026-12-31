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

// Package settle decides whether the conditions of an object after an upgrade of the operator are those that it had
// before, as "has settled" in docs/specs/upgrade says: every condition that the object had before the upgrade began
// is there with the same status. A condition whose type the object did not have before, because the new release adds
// it, does not keep the upgrade from having settled.
package settle

import (
	"maps"
	"slices"
)

// KeepsConditions reports whether after has every condition of before, by type, with the same status. A condition
// type that after has and before does not is allowed, whatever its status.
func KeepsConditions(before, after map[string]string) bool {
	for conditionType, status := range before {
		if got, ok := after[conditionType]; !ok || got != status {
			return false
		}
	}
	return true
}

// Added returns the types of the conditions that after has and before does not, sorted.
func Added(before, after map[string]string) []string {
	var added []string
	for _, conditionType := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[conditionType]; !ok {
			added = append(added, conditionType)
		}
	}
	return added
}
