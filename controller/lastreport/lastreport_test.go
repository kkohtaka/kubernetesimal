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

package lastreport_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"

	"github.com/kkohtaka/kubernetesimal/controller/lastreport"
)

// object returns an object with the name and the UID.
func object(name string, uid types.UID) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, UID: uid}}
}

// recorded returns the events that recorder holds, and takes them out of it.
func recorded(recorder *events.FakeRecorder) []string {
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

func TestRecordWarn(t *testing.T) {
	type report struct {
		obj     *corev1.ConfigMap
		read    string
		message string
	}
	a := object("a", "uid-a")
	b := object("b", "uid-b")
	tests := []struct {
		name    string
		reports []report
		want    []string
	}{
		{
			name:    "a new message is recorded",
			reports: []report{{obj: a, message: "one"}},
			want:    []string{"Warning Reason one"},
		},
		{
			name:    "the same message is recorded once",
			reports: []report{{obj: a, message: "one"}, {obj: a, message: "one"}},
			want:    []string{"Warning Reason one"},
		},
		{
			name:    "another message is recorded",
			reports: []report{{obj: a, message: "one"}, {obj: a, message: "two"}},
			want:    []string{"Warning Reason one", "Warning Reason two"},
		},
		{
			name:    "an empty message is not recorded",
			reports: []report{{obj: a, message: ""}},
		},
		{
			name:    "a message is recorded again after an empty one",
			reports: []report{{obj: a, message: "one"}, {obj: a, message: ""}, {obj: a, message: "one"}},
			want:    []string{"Warning Reason one", "Warning Reason one"},
		},
		{
			name:    "a message that the object as read already says is not recorded, but remembered",
			reports: []report{{obj: a, read: "one", message: "one"}, {obj: a, message: "one"}},
		},
		{
			name:    "each object has its own message",
			reports: []report{{obj: a, message: "one"}, {obj: b, message: "one"}},
			want:    []string{"Warning Reason one", "Warning Reason one"},
		},
		{
			name:    "an object created again under the same name is another object",
			reports: []report{{obj: a, message: "one"}, {obj: object("a", "uid-a2"), message: "one"}},
			want:    []string{"Warning Reason one", "Warning Reason one"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var record lastreport.Record
			recorder := events.NewFakeRecorder(len(tt.reports))
			for _, report := range tt.reports {
				record.Warn(recorder, report.obj, "Reason", "Action", report.read, report.message)
			}
			assert.Equal(t, tt.want, recorded(recorder))
		})
	}
}

func TestRecordWarnWithoutRecorder(t *testing.T) {
	var record lastreport.Record
	a := object("a", "uid-a")

	assert.NotPanics(t, func() { record.Warn(nil, a, "Reason", "Action", "", "one") })

	recorder := events.NewFakeRecorder(1)
	record.Warn(recorder, a, "Reason", "Action", "", "one")
	assert.Empty(t, recorded(recorder), "the message is remembered without a recorder")
}

func TestRecordForget(t *testing.T) {
	var record lastreport.Record
	a := object("a", "uid-a")
	recorder := events.NewFakeRecorder(2)

	record.Forget(types.NamespacedName{Namespace: "default", Name: "a"})
	record.Warn(recorder, a, "Reason", "Action", "", "one")
	record.Forget(types.NamespacedName{Namespace: "default", Name: "a"})
	record.Warn(recorder, a, "Reason", "Action", "", "one")

	assert.Equal(t, []string{"Warning Reason one", "Warning Reason one"}, recorded(recorder))
}

func TestRecordWarnWithNote(t *testing.T) {
	var record lastreport.Record
	a := object("a", "uid-a")
	recorder := events.NewFakeRecorder(3)

	assert.True(t, record.WarnWithNote(recorder, a, "Reason", "Action", "", "one", "the first text"))
	assert.False(t, record.WarnWithNote(recorder, a, "Reason", "Action", "", "one", "another text"),
		"a note that changes while the message stays the same records nothing")
	assert.True(t, record.WarnWithNote(recorder, a, "Reason", "Action", "", "two", "a text of two"))
	assert.False(t, record.WarnWithNote(recorder, a, "Reason", "Action", "", "", "no text"))
	assert.False(t, record.WarnWithNote(nil, a, "Reason", "Action", "two", "two", "read"),
		"a message that the object as read already says is nothing new")
	assert.True(t, record.WarnWithNote(nil, a, "Reason", "Action", "", "three", "without a recorder"))

	assert.Equal(t, []string{"Warning Reason the first text", "Warning Reason a text of two"}, recorded(recorder))
}
