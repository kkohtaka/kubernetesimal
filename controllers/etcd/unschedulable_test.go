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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestUnschedulableRecordReport checks when the event of a member whose virtual machine cannot be scheduled is
// recorded, with a clock (ETCD-230).
func TestUnschedulableRecordReport(t *testing.T) {
	newEtcd := func(name string) *kubernetesimalv1alpha1.Etcd {
		return &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: name, UID: types.UID("uid-" + name),
		}}
	}
	newMember := func(name string, uid types.UID) *kubernetesimalv1alpha1.EtcdNode {
		return &kubernetesimalv1alpha1.EtcdNode{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: name, UID: uid,
		}}
	}
	start := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	t.Run("[ETCD-230] the event is recorded at once, not again within 30 minutes, and again after them",
		func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			var record unschedulableRecord
			e := newEtcd("a")
			member := newMember("a-xyz12", "uid-member")

			record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start)
			got := drained(recorder)
			if assert.Len(t, got, 1) {
				assert.Contains(t, got[0], "Warning "+MemberUnschedulableEventReason)
				assert.Equal(t, "MemberUnschedulable", MemberUnschedulableEventReason)
			}

			for _, after := range []time.Duration{5 * time.Second, time.Minute, 29*time.Minute + 59*time.Second} {
				record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(after))
				assert.Empty(t, drained(recorder), "an event was recorded again %s after the first", after)
			}

			record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(30*time.Minute))
			assert.Len(t, drained(recorder), 1)
			record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(45*time.Minute))
			assert.Empty(t, drained(recorder))
			record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(60*time.Minute))
			assert.Len(t, drained(recorder), 1)
		})

	t.Run("[ETCD-230] the event names the member and says what happens meanwhile and how the change goes on",
		func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			var record unschedulableRecord
			record.report(recorder, newEtcd("a"),
				[]*kubernetesimalv1alpha1.EtcdNode{newMember("a-xyz12", "uid-member")}, start)
			got := drained(recorder)
			if assert.Len(t, got, 1) {
				assert.Contains(t, got[0], "a-xyz12")
				assert.Contains(t, got[0], "virtual machine")
				assert.Contains(t, got[0], "cannot be scheduled")
				assert.Contains(t, got[0], "no room")
				assert.Contains(t, got[0], "size of the members")
				assert.Contains(t, got[0], "No member is removed")
				assert.Contains(t, got[0], "goes on once the virtual machine can be scheduled")
				assert.Contains(t, got[0], "specification")
			}
		})

	t.Run("[ETCD-230] each member has its own interval", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record unschedulableRecord
		e := newEtcd("a")
		first, second := newMember("a-first", "uid-first"), newMember("a-second", "uid-second")

		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{first}, start)
		assert.Len(t, drained(recorder), 1)
		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{first, second}, start.Add(time.Minute))
		got := drained(recorder)
		if assert.Len(t, got, 1) {
			assert.Contains(t, got[0], "a-second")
		}
		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{first, second}, start.Add(30*time.Minute))
		got = drained(recorder)
		if assert.Len(t, got, 1) {
			assert.Contains(t, got[0], "a-first")
		}
	})

	t.Run("[ETCD-230] a member that can be scheduled again gets the event at once when it cannot be scheduled "+
		"once more, and so does a new member of the same name", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record unschedulableRecord
		e := newEtcd("a")
		member := newMember("a-xyz12", "uid-member")

		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start)
		assert.Len(t, drained(recorder), 1)
		record.report(recorder, e, nil, start.Add(time.Minute))
		assert.Empty(t, drained(recorder))
		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(2*time.Minute))
		assert.Len(t, drained(recorder), 1)

		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{newMember("a-xyz12", "uid-new")},
			start.Add(3*time.Minute))
		assert.Len(t, drained(recorder), 1)
	})

	t.Run("[ETCD-230] the members of one cluster do not change the interval of another", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record unschedulableRecord
		a, b := newEtcd("a"), newEtcd("b")
		member := newMember("a-xyz12", "uid-member")

		record.report(recorder, a, []*kubernetesimalv1alpha1.EtcdNode{member}, start)
		assert.Len(t, drained(recorder), 1)
		record.report(recorder, b, nil, start.Add(time.Minute))
		record.report(recorder, a, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(2*time.Minute))
		assert.Empty(t, drained(recorder))
	})

	t.Run("[ETCD-230] a clock that went back records the event again rather than waiting", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record unschedulableRecord
		e := newEtcd("a")
		member := newMember("a-xyz12", "uid-member")

		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start)
		assert.Len(t, drained(recorder), 1)
		record.report(recorder, e, []*kubernetesimalv1alpha1.EtcdNode{member}, start.Add(-time.Hour))
		assert.Len(t, drained(recorder), 1)
	})

	t.Run("[ETCD-230] a nil recorder records nothing and does not fail", func(t *testing.T) {
		var record unschedulableRecord
		record.report(nil, newEtcd("a"), []*kubernetesimalv1alpha1.EtcdNode{newMember("a-xyz12", "uid")}, start)
	})
}
