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

package etcd

import (
	"context"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_vmi "github.com/kkohtaka/kubernetesimal/k8s/vmi"
)

// MemberUnschedulableEventReason is the reason of the event that the prober records for an Etcd object while the
// virtual machine of one of its members cannot be scheduled (ETCD-230).
const MemberUnschedulableEventReason = "MemberUnschedulable"

// unschedulableInterval is how often the event MemberUnschedulable of a member is recorded (ETCD-230). The API server
// deletes an event one hour after it was last recorded by default, so an interval of half of that keeps an event there
// for as long as the virtual machine cannot be scheduled, as for the event of ETCD-214.
const unschedulableInterval = 30 * time.Minute

// unschedulableNoteFormat is the note of the event MemberUnschedulable, with the name of the member (ETCD-230).
const unschedulableNoteFormat = "The virtual machine of the etcd member %s cannot be scheduled, as when the " +
	"management cluster has no room for a virtual machine of the size of the members. No member is removed " +
	"meanwhile. The change goes on once the virtual machine can be scheduled or the specification is changed."

// unschedulableRecord holds, for each member whose virtual machine cannot be scheduled, when its event
// MemberUnschedulable was last recorded. It is kept in memory only: after a restart of the operator, the event is
// recorded once more, which ETCD-230 allows.
type unschedulableRecord struct {
	mu   sync.Mutex
	last map[types.NamespacedName]map[string]unschedulableEntry
}

type unschedulableEntry struct {
	uid types.UID
	at  time.Time
}

// report records the event MemberUnschedulable for an Etcd object, at the time now, for each of its members whose
// virtual machine cannot be scheduled, unless it was recorded for the same member less than unschedulableInterval
// before. It forgets the other members of the object, so that one whose virtual machine cannot be scheduled again
// gets the event at once. A nil recorder records nothing.
func (r *unschedulableRecord) report(
	recorder events.EventRecorder,
	e client.Object,
	members []*kubernetesimalv1alpha1.EtcdNode,
	now time.Time,
) {
	key := client.ObjectKeyFromObject(e)
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.last[key]
	current := make(map[string]unschedulableEntry, len(members))
	for _, member := range members {
		if last, ok := previous[member.Name]; ok && last.uid == member.UID {
			// A clock that went back records the event again rather than waiting for longer than the interval.
			if elapsed := now.Sub(last.at); elapsed >= 0 && elapsed < unschedulableInterval {
				current[member.Name] = last
				continue
			}
		}
		current[member.Name] = unschedulableEntry{uid: member.UID, at: now}
		if recorder != nil {
			recorder.Eventf(e, nil, corev1.EventTypeWarning, MemberUnschedulableEventReason, "Probe",
				unschedulableNoteFormat, member.Name)
		}
	}
	if len(current) == 0 {
		delete(r.last, key)
		return
	}
	if r.last == nil {
		r.last = map[types.NamespacedName]map[string]unschedulableEntry{}
	}
	r.last[key] = current
}

// reportUnschedulable records the event MemberUnschedulable for each member of an Etcd object whose virtual machine
// cannot be scheduled (ETCD-230), from the cache alone. Members that are being removed are not reported. It reports
// nothing when the members or their virtual machines cannot be read, and leaves the record as it is then.
func (r *Prober) reportUnschedulable(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, now time.Time) {
	logger := log.FromContext(ctx)
	nodes, err := getComponentEtcdNodes(ctx, r.Client, e)
	if err != nil {
		logger.Error(err, "Unable to list the members to report those whose virtual machine cannot be scheduled.")
		return
	}
	var unschedulable []*kubernetesimalv1alpha1.EtcdNode
	for _, node := range nodes {
		if !node.DeletionTimestamp.IsZero() || node.Status.VirtualMachineInstanceRef == nil {
			continue
		}
		var vmi kubevirtv1.VirtualMachineInstance
		if err := r.Get(ctx, types.NamespacedName{
			Namespace: node.Namespace, Name: node.Status.VirtualMachineInstanceRef.Name,
		}, &vmi); err != nil {
			if client.IgnoreNotFound(err) == nil {
				continue
			}
			// Nothing is reported, and the record is kept, rather than recording the event again too early.
			logger.Error(err, "Unable to get the virtual machine of a member.", "member", node.Name)
			return
		}
		if k8s_vmi.IsUnschedulable(&vmi) {
			unschedulable = append(unschedulable, node)
		}
	}
	r.unschedulable.report(r.Recorder, e, unschedulable, now)
}
