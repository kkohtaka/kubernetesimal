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

package etcd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// drained returns the events that recorder holds, and takes them out of it.
func drained(recorder *events.FakeRecorder) []string {
	var got []string
	for {
		select {
		case event := <-recorder.Events:
			got = append(got, event)
		default:
			return got
		}
	}
}

// TestBootImageMissingRecordWarn checks when the event of an object without a boot image is recorded, and how long
// the reconciler waits before it looks at the object again (ETCD-214).
func TestBootImageMissingRecordWarn(t *testing.T) {
	newEtcd := func(name string, uid types.UID) *kubernetesimalv1alpha1.Etcd {
		return &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, UID: uid}}
	}
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	t.Run("[ETCD-214] the event is recorded at once, not again within 30 minutes, and again after them", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record bootImageMissingRecord
		e := newEtcd("a", "uid-a")

		assert.Equal(t, 30*time.Minute, record.warn(recorder, e, start))
		got := drained(recorder)
		if assert.Len(t, got, 1) {
			assert.Contains(t, got[0], "Warning BootImageMissing")
			assert.Contains(t, got[0], "spec.bootImage.persistentVolumeClaim")
		}

		assert.Equal(t, 20*time.Minute, record.warn(recorder, e, start.Add(10*time.Minute)))
		assert.Empty(t, drained(recorder))

		assert.Equal(t, 30*time.Minute, record.warn(recorder, e, start.Add(30*time.Minute)))
		assert.Len(t, drained(recorder), 1)
	})

	t.Run("[ETCD-214] the reconciler is asked to look again within 30 minutes, and not at once", func(t *testing.T) {
		var record bootImageMissingRecord
		e := newEtcd("a", "uid-a")
		record.warn(nil, e, start)
		assert.Equal(t, time.Second, record.warn(nil, e, start.Add(30*time.Minute-time.Millisecond)))
		assert.Equal(t, 30*time.Minute, record.warn(nil, e, start.Add(-time.Hour)),
			"a clock that went back does not make the reconciler wait longer than the interval")
	})

	t.Run("[ETCD-214] each object has its own interval, and a new object of the same name starts again", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		var record bootImageMissingRecord
		a, b := newEtcd("a", "uid-a"), newEtcd("b", "uid-b")

		record.warn(recorder, a, start)
		record.warn(recorder, b, start.Add(time.Minute))
		assert.Len(t, drained(recorder), 2)

		record.warn(recorder, newEtcd("a", "uid-a2"), start.Add(2*time.Minute))
		assert.Len(t, drained(recorder), 1)

		record.forget(client.ObjectKeyFromObject(b))
		record.warn(recorder, b, start.Add(3*time.Minute))
		assert.Len(t, drained(recorder), 1)
	})
}

// TestReconcileResultWithoutABootImage checks that the reconciliation of an Etcd object without a boot image asks to be
// run again in time for the next event, also when its client certificate becomes due later or earlier (ETCD-214).
func TestReconcileResultWithoutABootImage(t *testing.T) {
	withBootImage := &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "with", UID: "uid-with"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{BootImage: &kubernetesimalv1alpha1.BootImage{
			PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: "image"},
		}},
	}
	without := &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "without", UID: "uid-without"},
	}
	deleting := without.DeepCopy()
	deleting.Name, deleting.UID = "deleting", "uid-deleting"
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}

	t.Run("[ETCD-214] only an object without a boot image that is not being deleted gets the event", func(t *testing.T) {
		recorder := events.NewFakeRecorder(10)
		r := &Reconciler{Recorder: recorder}
		assert.Zero(t, r.recordBootImageMissing(withBootImage))
		assert.Zero(t, r.recordBootImageMissing(deleting))
		assert.Empty(t, drained(recorder))
		assert.Equal(t, bootImageMissingInterval, r.recordBootImageMissing(without))
		assert.Len(t, drained(recorder), 1)
	})

	t.Run("[ETCD-214] the reconciliation is run again at the earlier of the two times", func(t *testing.T) {
		assert.Equal(t, time.Duration(0), resultAfter(time.Time{}, 0).RequeueAfter)
		assert.Equal(t, 30*time.Minute, resultAfter(time.Time{}, 30*time.Minute).RequeueAfter)
		assert.Equal(t, 30*time.Minute, resultAfter(time.Now().Add(50*time.Minute), 30*time.Minute).RequeueAfter)
		assert.InDelta(t, float64(10*time.Minute),
			float64(resultAfter(time.Now().Add(10*time.Minute), 30*time.Minute).RequeueAfter), float64(time.Second))
		assert.InDelta(t, float64(50*time.Minute),
			float64(resultAfter(time.Now().Add(50*time.Minute), 0).RequeueAfter), float64(time.Second))
	})
}
