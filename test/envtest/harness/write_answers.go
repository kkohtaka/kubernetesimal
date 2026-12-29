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
	"encoding/json"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The operations of a Write.
const (
	WriteCreate = "create"
	WriteUpdate = "update"
	WritePatch  = "patch"
	WriteApply  = "apply"
	WriteDelete = "delete"
)

// Write is a write of an object, not of its status, that the operator sends and a test answers.
type Write struct {
	// Operation is one of WriteCreate, WriteUpdate, WritePatch, WriteApply, and WriteDelete.
	Operation string
	Name      string
	// FieldManager is the field manager that the write names, "" for a delete and for a write that names none.
	FieldManager string
	// Spec is the spec of the object as the write carries it: the whole spec for a create, an update, and a patch,
	// the fields that an apply sets, and nil for a delete.
	Spec map[string]any
	// Time is when the operator sent the write.
	Time time.Time
}

// Answer has every write of objects of a kind in a namespace answered by answer first, until Reset is called. The
// kind is the name of the Go type, such as "Etcd". A write for which answer returns an error is not sent to the API
// server, and the operator gets the error; one for which it returns nil is sent. A test builds the error as the API
// server would answer, such as with apierrors.NewInvalid, to stand for a rejection that it cannot bring about
// otherwise, and counts the writes in answer.
func (w *FakeWriteFailures) Answer(namespace, kind string, answer func(Write) error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answers[writeKey(namespace, kind)] = answer
}

// answer answers a write as Answer says. obj is the object or the apply configuration of the write, nil for a delete.
func (w *FakeWriteFailures) answer(operation, namespace, kind, name, fieldManager string, obj any) error {
	w.mu.Lock()
	answer := w.answers[writeKey(namespace, kind)]
	w.mu.Unlock()
	if answer == nil {
		return nil
	}
	write := Write{Operation: operation, Name: name, FieldManager: fieldManager, Time: time.Now()}
	if obj != nil {
		if body, err := json.Marshal(obj); err == nil {
			var decoded struct {
				Spec map[string]any `json:"spec"`
			}
			if json.Unmarshal(body, &decoded) == nil {
				write.Spec = decoded.Spec
			}
		}
	}
	return answer(write)
}

// createManager, updateManager, patchManager, and applyManager return the field manager that the options of a write
// name.
func createManager(opts []client.CreateOption) string {
	options := &client.CreateOptions{}
	options.ApplyOptions(opts)
	return options.FieldManager
}

func updateManager(opts []client.UpdateOption) string {
	options := &client.UpdateOptions{}
	options.ApplyOptions(opts)
	return options.FieldManager
}

func patchManager(opts []client.PatchOption) string {
	options := &client.PatchOptions{}
	options.ApplyOptions(opts)
	return options.FieldManager
}

func applyManager(opts []client.ApplyOption) string {
	options := &client.ApplyOptions{}
	options.ApplyOptions(opts)
	return options.FieldManager
}
