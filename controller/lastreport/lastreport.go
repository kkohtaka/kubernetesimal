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

// Package lastreport remembers, for each object, what the last warning event about it said, so that an event is
// emitted only when what there is to report changes.
package lastreport

import (
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Record remembers, for each object, the message that was last reported for it. The status of an object may say
// the same, but a reconciler may read a status from its cache that is older than the one that it wrote last. The
// zero value is ready to use, and a Record is safe for concurrent use.
type Record struct {
	mu   sync.Mutex
	last map[types.NamespacedName]entry
}

// entry is the message that was last reported for an object, and the UID of the object that it was reported for.
type entry struct {
	uid     types.UID
	message string
}

// Warn remembers message as what there is to report for obj now, and records a warning event with the reason,
// the action, and message on recorder when there is something new to report: message is not empty, it is not read,
// what the object as it was read already says, and it is not what was last reported for the same object. An object
// that was deleted and created again under the same name is another object. A nil recorder records no event, but
// the message is remembered all the same.
func (r *Record) Warn(recorder events.EventRecorder, obj client.Object, reason, action, read, message string) {
	r.WarnWithNote(recorder, obj, reason, action, read, message, message)
}

// WarnWithNote is Warn with a note of the event that is not what is compared: message says what there is to report,
// and note is what the event says of it. A note that changes while the message stays the same records nothing. It
// returns whether there was something new to report, also when recorder is nil.
func (r *Record) WarnWithNote(
	recorder events.EventRecorder, obj client.Object, reason, action, read, message, note string,
) bool {
	key := client.ObjectKeyFromObject(obj)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[types.NamespacedName]entry{}
	}
	last := r.last[key]
	r.last[key] = entry{uid: obj.GetUID(), message: message}
	if message == "" || message == read {
		return false
	}
	if last.uid == obj.GetUID() && last.message == message {
		return false
	}
	if recorder != nil {
		recorder.Eventf(obj, nil, corev1.EventTypeWarning, reason, action, "%s", note)
	}
	return true
}

// Forget forgets what was reported for the object with key, once it is gone.
func (r *Record) Forget(key types.NamespacedName) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.last, key)
}
