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

// Package scaleup decides, from every change of the EtcdNode objects of a cluster while it grows, whether the operator
// started adding a member before the member before it was ready (ETCD-025).
//
// The end-to-end test watches the EtcdNode objects, and the API server sends their changes in the order in which it
// made them. The event that adds an EtcdNode object is the moment the operator started adding that member, and the
// state of the other objects at that event is their state at that moment. So the decision depends neither on how
// often the test polls nor on timestamps, which the API server keeps only to the second.
//
// Whether the member before stays ready afterwards is a different question, which ETCD-025 does not ask. It does not
// in a cluster of one member that a second member joins: once the second member is in the member list, the cluster
// has no quorum until the second member has started, and the first member answers its health check with an error.
// Issue #563 saw that once.
package scaleup

import (
	"fmt"
	"sort"
	"time"
)

// The types of the events of a watch.
const (
	Added    = "ADDED"
	Modified = "MODIFIED"
	Deleted  = "DELETED"
)

// Node is an EtcdNode object as one event shows it.
type Node struct {
	Name string
	// Created is the creation timestamp of the object. It orders only the members that were there before the watch.
	Created time.Time
	// Ready is whether the condition Ready is True.
	Ready bool
	// Deleting is whether the deletion of the object was requested.
	Deleting bool
}

// Order follows the EtcdNode objects of a cluster through the events of a watch, and checks for each member that is
// added while it follows them that the member before it was ready at that moment. The member before is the one that
// was added last before it and is not being deleted: an earlier member that the watch saw added, or else the newest
// member that was there before the watch.
type Order struct {
	nodes map[string]Node
	// initial holds the members that were there before the watch, oldest first.
	initial []string
	// added holds the members that the watch saw added, in that order.
	added []string
}

// NewOrder returns an Order for a cluster whose EtcdNode objects were nodes when the watch began. They are not
// checked: they were added before.
func NewOrder(nodes []Node) *Order {
	o := &Order{nodes: map[string]Node{}}
	sorted := append([]Node(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].Created.Equal(sorted[j].Created) {
			return sorted[i].Created.Before(sorted[j].Created)
		}
		return sorted[i].Name < sorted[j].Name
	})
	for _, n := range sorted {
		o.initial = append(o.initial, n.Name)
		o.nodes[n.Name] = n
	}
	return o
}

// Apply takes the next event of the watch, of the type eventType, about the object n. It returns a problem if the
// event adds a member while the member before it is not ready.
func (o *Order) Apply(eventType string, n Node) []string {
	if eventType == Deleted {
		delete(o.nodes, n.Name)
		return nil
	}
	var problems []string
	if !o.Seen(n.Name) {
		if before, ok := o.before(); ok && !before.Ready {
			problems = append(problems, fmt.Sprintf("the member %s was added while the member %s before it was "+
				"not ready", n.Name, before.Name))
		}
		o.added = append(o.added, n.Name)
	}
	o.nodes[n.Name] = n
	return problems
}

// Seen reports whether the Order has seen the member name, before the watch or in one of its events.
func (o *Order) Seen(name string) bool {
	for _, names := range [][]string{o.initial, o.added} {
		for _, s := range names {
			if s == name {
				return true
			}
		}
	}
	return false
}

// before returns the member that a member added now would come after.
func (o *Order) before() (Node, bool) {
	for _, names := range [][]string{o.added, o.initial} {
		for i := len(names) - 1; i >= 0; i-- {
			if n, ok := o.nodes[names[i]]; ok && !n.Deleting {
				return n, true
			}
		}
	}
	return Node{}, false
}
