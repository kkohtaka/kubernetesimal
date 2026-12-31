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
	"bytes"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
)

// The kinds of an Event.
const (
	// EventMove is a move of the leadership from the member Name to the member To, which etcd carried out.
	EventMove = "move"
	// EventStop is the stop of the etcd of the member Name by the script of ETCD-244.
	EventStop = "stop"
	// EventRemove is the removal of the member Name from the member list, which the cluster accepted.
	EventRemove = "remove"
	// EventMachineDeleted is the deletion of the virtual machine of the member Name by the operator.
	EventMachineDeleted = "machine-deleted"
)

// Event is one thing that happened to the cluster of a MemberModel, at a time.
type Event struct {
	Kind string
	Name string
	// To is the member that got the leadership, for an EventMove.
	To string
	At time.Time
}

// IsStopScript reports whether a script that the operator runs with SetupCommand is the one that stops the etcd of a
// member before its removal (ETCD-244), as the package etcdnode exports it.
func IsStopScript(script []byte) bool {
	stop := etcdnode.StopEtcdScript()
	return len(stop) > 0 && bytes.Equal(script, stop)
}

// stopEtcdLocked is what the script of ETCD-244 does on the machine of a member: etcd stops, so the member no longer
// answers and no longer votes. It stays in the member list. Stopping the leader is a violation, since ETCD-241 moves
// the leadership away first. The caller holds the lock.
func (m *MemberModel) stopEtcdLocked(name string, at time.Time) {
	if !m.listed[name] || !m.started[name] || m.etcdStopped[name] {
		return
	}
	if m.currentLeader() == name {
		m.violate("the etcd of %s was stopped while %s led the cluster", name, name)
	}
	m.etcdStopped[name] = true
	m.Ready[name] = false
	if m.leader == name {
		m.leader = ""
	}
	m.events = append(m.events, Event{Kind: EventStop, Name: name, At: at})
}

// Events returns what happened to the cluster, in order.
func (m *MemberModel) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Event(nil), m.events...)
}

// EventsOf returns the events of the kind that happened to the cluster, in order.
func (m *MemberModel) EventsOf(kind string) []Event {
	var events []Event
	for _, event := range m.Events() {
		if event.Kind == kind {
			events = append(events, event)
		}
	}
	return events
}

// EventOf returns the first event of a kind for the member of a name, and whether there is one.
func (m *MemberModel) EventOf(kind, name string) (Event, bool) {
	for _, event := range m.EventsOf(kind) {
		if event.Name == name {
			return event, true
		}
	}
	return Event{}, false
}

// StopsOf returns the scripts that stop etcd that the operator ran on the machine of a member, in order, whether or
// not they succeeded.
func (m *MemberModel) StopsOf(name string) []CommandCall {
	var stops []CommandCall
	for _, call := range m.CallsOf(name) {
		if call.Command == SetupCommand && IsStopScript(call.Stdin) {
			stops = append(stops, call)
		}
	}
	return stops
}

// EtcdStopped reports whether the etcd of a member was stopped by the script of ETCD-244.
func (m *MemberModel) EtcdStopped(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.etcdStopped[name]
}

// MakeLeader makes the member of a name the leader, as an election that the operator did not ask for does. The
// member has to be a ready voting member.
func (m *MemberModel) MakeLeader(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.votes(name) {
		return fmt.Errorf("%s is not a ready voting member", name)
	}
	m.leader = name
	return nil
}

// RemoveMember is what the cluster does when it is asked through its Service to remove the member of an ID, as
// AnswerMemberRemove gets it from the model. A test that wraps the answer calls it.
func (m *MemberModel) RemoveMember(address string, id uint64) error {
	return m.memberRemove(address, id)
}

// MoveLeader is what the member at a client URL does when it is asked to hand the leadership to another member, as
// AnswerMoveLeader gets it from the model. A test that wraps the answer calls it.
func (m *MemberModel) MoveLeader(clientURL string, transfereeID uint64) error {
	return m.moveLeader(clientURL, transfereeID)
}

// HangStops makes every run of the script of ETCD-244 never finish, from now on, and records it among the commands of
// the member, as StopsOf reads them. A command that hangs does not reach Run, which records the others.
func (m *MemberModel) HangStops() {
	Machines.Hang(func(call CommandCall) bool {
		if call.Command != SetupCommand || !IsStopScript(call.Stdin) {
			return false
		}
		if name := m.NameAt(call.Address); name != "" {
			m.mu.Lock()
			m.calls[name] = append(m.calls[name], call)
			m.mu.Unlock()
		}
		return true
	})
}
