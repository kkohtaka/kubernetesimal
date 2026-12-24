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

package scaleup

import (
	"slices"
	"testing"
	"time"
)

var start = time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)

func ready(name string) Node {
	return Node{Name: name, Ready: true}
}

func notReady(name string) Node {
	return Node{Name: name}
}

// event is one event of a watch.
type event struct {
	eventType string
	node      Node
}

func TestOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial []Node
		events  []event
		want    []string
	}{
		{
			// The run of issue #563: the existing member one was ready when two was added, and was not ready for a
			// moment while two joined the cluster. Then two became ready and three was added.
			name:    "the existing member is not ready for a moment while the second member joins",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Modified, notReady("one")},
				{Modified, ready("one")},
				{Modified, ready("two")},
				{Added, notReady("three")},
				{Modified, ready("three")},
			},
		},
		{
			// The same, with the first member not ready again before the third one is added: only the member
			// before, two, has to be ready.
			name:    "an older member that is not ready when the next member is added",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Modified, notReady("one")},
				{Modified, ready("two")},
				{Added, notReady("three")},
			},
		},
		{
			name:    "a member is added while the member before it has never been ready",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Added, notReady("three")},
			},
			want: []string{"the member three was added while the member two before it was not ready"},
		},
		{
			// A member that becomes ready right after the next one is added: polling or timestamps to the second
			// could not tell this from a member that was ready.
			name:    "a member becomes ready right after the next one is added",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Added, notReady("three")},
				{Modified, ready("two")},
			},
			want: []string{"the member three was added while the member two before it was not ready"},
		},
		{
			name:    "a member is added while the member before it is no longer ready",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Modified, ready("two")},
				{Modified, notReady("two")},
				{Added, notReady("three")},
			},
			want: []string{"the member three was added while the member two before it was not ready"},
		},
		{
			name:    "a member is added while the existing member is not ready",
			initial: []Node{notReady("one")},
			events:  []event{{Added, notReady("two")}},
			want:    []string{"the member two was added while the member one before it was not ready"},
		},
		{
			name: "the member before is the newest existing member",
			initial: []Node{
				{Name: "b", Created: start.Add(time.Minute), Ready: true},
				{Name: "a", Created: start},
			},
			events: []event{{Added, notReady("c")}},
		},
		{
			name: "members that existed before and were created in the same second are ordered by name",
			initial: []Node{
				{Name: "b", Created: start},
				{Name: "a", Created: start, Ready: true},
			},
			events: []event{{Added, notReady("c")}},
			want:   []string{"the member c was added while the member b before it was not ready"},
		},
		{
			name:    "a member that is being deleted is not the member before",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Modified, Node{Name: "two", Deleting: true}},
				{Added, notReady("three")},
			},
		},
		{
			name:    "a member that is gone is not the member before",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Deleted, notReady("two")},
				{Added, notReady("three")},
			},
		},
		{
			name:    "the first member of a new cluster has no member before it",
			initial: nil,
			events:  []event{{Added, notReady("one")}},
		},
		{
			name:    "changes of a member that was added are not additions",
			initial: []Node{ready("one")},
			events: []event{
				{Added, notReady("two")},
				{Modified, notReady("one")},
				{Modified, notReady("two")},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := NewOrder(tc.initial)
			var got []string
			for _, e := range tc.events {
				got = append(got, o.Apply(e.eventType, e.node)...)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got the problems %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOrderSeen(t *testing.T) {
	o := NewOrder([]Node{ready("one")})
	o.Apply(Added, notReady("two"))
	for name, want := range map[string]bool{"one": true, "two": true, "three": false} {
		if got := o.Seen(name); got != want {
			t.Errorf("Seen(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestNewOrderDoesNotChangeTheNodes(t *testing.T) {
	nodes := []Node{{Name: "b", Created: start.Add(time.Minute)}, {Name: "a", Created: start}}
	want := slices.Clone(nodes)
	NewOrder(nodes)
	if !slices.Equal(nodes, want) {
		t.Errorf("NewOrder changed the order of the nodes to %v", nodes)
	}
}
