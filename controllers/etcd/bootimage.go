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
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// bootImageMissingInterval is how often the event BootImageMissing of an Etcd object without a boot image is recorded
// (ETCD-214). The API server deletes an event one hour after it was last recorded by default, so an interval of half
// of that keeps an event there for as long as the object has no boot image.
const bootImageMissingInterval = 30 * time.Minute

// bootImageMissingNote is the note of the event BootImageMissing (ETCD-214).
const bootImageMissingNote = "spec.bootImage is not set. The object was created with spec.imagePersistentVolumeClaimRef, " +
	"which this release no longer has. The members are kept as they are until spec.bootImage is set. Setting " +
	"spec.bootImage.persistentVolumeClaim.name to the name of the PersistentVolumeClaim that the members boot from " +
	"replaces no member."

// bootImageMissingRecord holds, for each Etcd object without a boot image, when its event BootImageMissing was last
// recorded.
type bootImageMissingRecord struct {
	mu   sync.Mutex
	last map[types.NamespacedName]bootImageMissingEntry
}

type bootImageMissingEntry struct {
	uid types.UID
	at  time.Time
}

// warn records the event BootImageMissing for an Etcd object without a boot image, at the time now, unless it was
// recorded for the same object less than bootImageMissingInterval before. It returns how long the reconciler waits
// before it looks at the object again, so that the next event is recorded in time. A nil recorder records nothing.
func (r *bootImageMissingRecord) warn(recorder events.EventRecorder, obj client.Object, now time.Time) time.Duration {
	key := client.ObjectKeyFromObject(obj)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[types.NamespacedName]bootImageMissingEntry{}
	}
	if last, ok := r.last[key]; ok && last.uid == obj.GetUID() {
		// A clock that went back records the event again rather than waiting for longer than the interval.
		if elapsed := now.Sub(last.at); elapsed >= 0 && elapsed < bootImageMissingInterval {
			return max(bootImageMissingInterval-elapsed, time.Second)
		}
	}
	r.last[key] = bootImageMissingEntry{uid: obj.GetUID(), at: now}
	if recorder != nil {
		recorder.Eventf(obj, nil, corev1.EventTypeWarning, "BootImageMissing", "Reconcile", "%s", bootImageMissingNote)
	}
	return bootImageMissingInterval
}

// forget removes what the record holds for an object, once the object is gone or has a boot image again.
func (r *bootImageMissingRecord) forget(key types.NamespacedName) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.last, key)
}
