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

package readiness

import (
	"slices"
	"testing"
)

// The members of the cluster in the failure of issue #432: two members that stay, the member that is being removed,
// and the new member that replaces it.
var (
	stays1 = Member{ID: "1", Started: true, Ready: true}
	stays2 = Member{ID: "2", Started: true, Ready: true}
	// removedStopped is the member that is being removed, after it stopped.
	removedStopped = Member{ID: "3", Started: true}
	// newNotStarted is the new member, before it published its name.
	newNotStarted = Member{ID: "4"}
	// newStarted is the new member, after it published its name and before it was asked again.
	newStarted = Member{ID: "4", Started: true}
	// newReady is the new member, after it answered that it is healthy when it was asked again.
	newReady = Member{ID: "4", Started: true, Ready: true}
	// newUnhealthy is the new member, after it answered that it is not healthy when it was asked again.
	newUnhealthy = Member{ID: "4", Started: true}
)

func TestToAskAgain(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later []Member
		want           []string
	}{
		{
			name:    "a member that had not started and has started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newStarted},
			want:    []string{"4"},
		},
		{
			name:    "a member that has still not started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newNotStarted},
		},
		{
			name:    "a member that had started already",
			earlier: []Member{stays1, stays2, removedStopped, newStarted},
			later:   []Member{stays1, stays2, newStarted},
		},
		{
			name:    "a member that was not in the earlier list",
			earlier: []Member{stays1, stays2, removedStopped},
			later:   []Member{stays1, stays2, newStarted},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ToAskAgain(tc.earlier, tc.later); !slices.Equal(got, tc.want) {
				t.Errorf("ToAskAgain() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOutOfDate(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later []Member
		want           bool
	}{
		{
			name: "the failure of issue #432: the new member became ready and the old one was removed between " +
				"reading the member list and asking its members",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newReady},
			want:    true,
		},
		{
			name:    "a member that had started and is not ready is still in the member list",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, removedStopped, newReady},
		},
		{
			name:    "the old member is gone while the new one has not started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newNotStarted},
		},
		{
			name:    "the old member is gone while the new one has started and is not healthy",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newUnhealthy},
		},
		{
			name: "the remaining members answer that they are not healthy after the leader left, as in issue #367",
			earlier: []Member{
				{ID: "1", Started: true}, {ID: "2", Started: true}, removedStopped, newNotStarted,
			},
			later: []Member{{ID: "1", Started: true}, {ID: "2", Started: true}, newUnhealthy},
		},
		{
			name:    "a member that was ready has left the member list as well",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, newReady},
		},
		{
			name:    "a member that had started was not ready, and no member had not started",
			earlier: []Member{stays1, stays2, removedStopped},
			later:   []Member{stays1, stays2},
		},
		{
			name:    "the new member had started already and was not ready, and is still in the member list",
			earlier: []Member{stays1, stays2, removedStopped, newStarted},
			later:   []Member{stays1, stays2, newReady},
		},
		{
			name:    "the later member list cannot be read",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OutOfDate(3, tc.earlier, tc.later); got != tc.want {
				t.Errorf("OutOfDate() = %v, want %v", got, tc.want)
			}
		})
	}
}
