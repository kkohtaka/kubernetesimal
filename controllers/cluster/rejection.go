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

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// A write of a child that the API server rejects is reported on the Cluster object (CLUSTER-130 to CLUSTER-136): the
// condition Ready gets the reason ChildWriteRejected, an event is recorded when the report begins or comes to be
// about another write, and the write is sent again at least once a minute, but no more often than once in 10 seconds
// while neither the Cluster object nor the child changes.

// The operations of a write of a child, as the message of a rejection names them (CLUSTER-131).
const (
	operationCreate = "create"
	operationUpdate = "update"
	operationDelete = "delete"
)

const (
	// maxRejectionText is how many characters of the text of the API server the message of Ready holds
	// (CLUSTER-131).
	maxRejectionText = 1024
	// maxNoteBytes is how many bytes the note of an event may have, which the API server checks.
	maxNoteBytes = 1024
	// resendAfter is how long a write that was rejected is not sent again while nothing changes (CLUSTER-134).
	resendAfter = 10 * time.Second
	// rejectionDelay is how long the controller waits before it looks again at a Cluster object while a write of a
	// child is rejected, so that the write is sent again at least once a minute (CLUSTER-134).
	rejectionDelay = 30 * time.Second
)

// isRejected says whether an error of a write is a rejection, an answer of the API server that says that the request
// is at fault: an HTTP status from 400 to 499 but 401, 404, 408, 409, and 429, which are about the moment and not
// about the request, and but the answer to an apply whose UID does not match, which means that the object was
// replaced since it was read (decision 49 of the plan). Every other error fails for a while (CLUSTER-136).
func isRejected(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	code := status.Status().Code
	if code < 400 || code > 499 {
		return false
	}
	switch code {
	case http.StatusUnauthorized, http.StatusNotFound, http.StatusRequestTimeout, http.StatusConflict,
		http.StatusTooManyRequests:
		return false
	}
	return !isUIDMismatch(err)
}

// rejectedError is a write of a child that the API server rejected: the operation, the kind and the name of the
// child, and the text of the answer, cut after its first 1,024 characters. kept is set instead of the text for a
// report that a round keeps from the status that it read: the message of Ready as it was read (CLUSTER-135).
type rejectedError struct {
	operation, kind, name string
	text                  string
	kept                  string
}

// newRejection returns the rejection of a write from the answer of the API server.
func newRejection(operation, kind, name string, err error) *rejectedError {
	text := err.Error()
	var status apierrors.APIStatus
	if errors.As(err, &status) && status.Status().Message != "" {
		text = status.Status().Message
	}
	if utf8.RuneCountInString(text) > maxRejectionText {
		text = string([]rune(text)[:maxRejectionText])
	}
	return &rejectedError{operation: operation, kind: kind, name: name, text: text}
}

func (e *rejectedError) Error() string {
	return e.message()
}

// rejectionPrefix is how the message of a rejection begins, which names the write.
func rejectionPrefix(operation, kind, name string) string {
	return fmt.Sprintf("The %s of the %s object %s was rejected: ", operation, kind, name)
}

// message returns the message of Ready for the rejection (CLUSTER-131): the operation, the kind, and the name of the
// child, the text of the API server, and for an update that no change of the child is applied meanwhile. It holds
// nothing else that differs between two attempts.
func (e *rejectedError) message() string {
	if e.kept != "" {
		return e.kept
	}
	message := rejectionPrefix(e.operation, e.kind, e.name) + e.text
	if e.operation == operationUpdate {
		if !strings.HasSuffix(message, ".") {
			message += "."
		}
		message += " No change of this object is applied until the update is accepted."
	}
	return message
}

// write returns what names the write, which is what the record of events compares (CLUSTER-132).
func (e *rejectedError) write() string {
	return e.operation + " " + e.kind + " " + e.name
}

// names says whether a condition Ready that was read reports this write as rejected.
func (e *rejectedError) names(ready *metav1.Condition) bool {
	return reports(ready, e.operation, e.kind, e.name)
}

// reports says whether a condition Ready that was read reports a write of a child as rejected.
func reports(ready *metav1.Condition, operation, kind, name string) bool {
	return ready != nil && ready.Reason == kubernetesimalv1alpha1.ClusterReasonChildWriteRejected &&
		strings.HasPrefix(ready.Message, rejectionPrefix(operation, kind, name))
}

// note returns the note of the event of the rejection, cut to what the API server accepts.
func (e *rejectedError) note() string {
	note := e.message()
	if len(note) <= maxNoteBytes {
		return note
	}
	note = note[:maxNoteBytes]
	for !utf8.ValidString(note) {
		note = note[:len(note)-1]
	}
	return note
}

// writeError is an error of a write of a child, with the operation, the kind, and the name of the child, so that a
// round can tell which writes failed.
type writeError struct {
	operation, kind, name string
	err                   error
}

func (e *writeError) Error() string {
	return e.err.Error()
}

func (e *writeError) Unwrap() error {
	return e.err
}

// failed returns err as an error of a write of a child, or nil.
func failed(operation, kind, name string, err error) error {
	if err == nil {
		return nil
	}
	return &writeError{operation: operation, kind: kind, name: name, err: err}
}

// flatten returns the errors that errs joins, in their order, with the errors that they join in turn.
func flatten(errs []error) []error {
	var flat []error
	for _, err := range errs {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			flat = append(flat, flatten(joined.Unwrap())...)
			continue
		}
		flat = append(flat, err)
	}
	return flat
}

// reportOf returns the rejection that the condition Ready of a round reports, from the errors of the writes of the
// round in the order of CLUSTER-130, and the condition Ready that was read: the first write that was rejected, or a
// write that the condition that was read reports as rejected and that failed for a while in this round, which keeps
// the report as it was read (CLUSTER-135). It returns nil when there is none.
func reportOf(errs []error, ready *metav1.Condition) *rejectedError {
	for _, err := range errs {
		var rejection *rejectedError
		if errors.As(err, &rejection) {
			return rejection
		}
		var w *writeError
		if errors.As(err, &w) && reports(ready, w.operation, w.kind, w.name) {
			return &rejectedError{operation: w.operation, kind: w.kind, name: w.name, kept: ready.Message}
		}
	}
	return nil
}

// readyOf returns the condition Ready of a status, or nil.
func readyOf(status *kubernetesimalv1alpha1.ClusterStatus) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeReady)
}

// sentWrite is a write of a child that was rejected: what was sent, the generation of the child that was read, when
// it was sent, and the rejection.
type sentWrite struct {
	sent       string
	generation int64
	at         time.Time
	rejection  *rejectedError
}

// writeRecord remembers, for each Cluster object and each of its children, the last write that was rejected, so
// that the same write is not sent again within 10 seconds while neither the Cluster object nor the child changes
// (CLUSTER-134). A change of the Cluster object changes what is sent, and a change of the spec of the child its
// generation. The zero value is ready to use, and a writeRecord is safe for concurrent use.
type writeRecord struct {
	mu   sync.Mutex
	last map[types.NamespacedName]clusterWrites
}

// owner names the Cluster object that a write is for.
type owner struct {
	key types.NamespacedName
	uid types.UID
}

// ownerOf returns the Cluster object of a child that it owns, from its controller reference.
func ownerOf(child client.Object) owner {
	o := owner{key: types.NamespacedName{Namespace: child.GetNamespace()}}
	if ref := metav1.GetControllerOf(child); ref != nil {
		o.key.Name, o.uid = ref.Name, ref.UID
	}
	return o
}

// clusterOwner returns a Cluster object as the owner of its writes.
func clusterOwner(cluster client.Object) owner {
	return owner{key: client.ObjectKeyFromObject(cluster), uid: cluster.GetUID()}
}

// clusterWrites is the record of the writes of one Cluster object, by the key of the child.
type clusterWrites struct {
	uid    types.UID
	writes map[string]sentWrite
}

// remembered returns the rejection of the same write to the same child less than 10 seconds before now, or nil.
func (w *writeRecord) remembered(
	cluster owner, child, sent string, generation int64, now time.Time,
) *rejectedError {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.last[cluster.key]
	if !ok || record.uid != cluster.uid {
		return nil
	}
	last, ok := record.writes[child]
	if !ok || last.sent != sent || last.generation != generation || now.Sub(last.at) >= resendAfter {
		return nil
	}
	return last.rejection
}

// remember records a write to a child that was rejected, or forgets the last one when rejection is nil.
func (w *writeRecord) remember(
	cluster owner, child, sent string, generation int64, now time.Time, rejection *rejectedError,
) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.last[cluster.key]
	if !ok || record.uid != cluster.uid {
		if rejection == nil {
			return
		}
		record = clusterWrites{uid: cluster.uid, writes: map[string]sentWrite{}}
		if w.last == nil {
			w.last = map[types.NamespacedName]clusterWrites{}
		}
		w.last[cluster.key] = record
	}
	if rejection == nil {
		delete(record.writes, child)
		return
	}
	record.writes[child] = sentWrite{sent: sent, generation: generation, at: now, rejection: rejection}
}

// forget forgets the writes of a Cluster object, once it is gone.
func (w *writeRecord) forget(key types.NamespacedName) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.last, key)
}

// hashOf returns a hash of what a write sends.
func hashOf(v any) string {
	body, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// report returns the rejection that a round reports, as reportOf finds it in the errors of its writes, and the
// errors that are not rejections. It records the event of the rejection, and logs it once when it begins
// (decision 58 of the plan).
func (r *Reconciler) report(
	ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, errs []error, ready *metav1.Condition,
) (*rejectedError, []error) {
	errs = flatten(errs)
	report := reportOf(errs, ready)
	if r.recordRejection(cluster, report) {
		log.FromContext(ctx).Info("A write of a child of the Cluster object was rejected.",
			"write", report.write(), "answer", report.message())
	}
	var failures []error
	for _, err := range errs {
		var rejection *rejectedError
		if !errors.As(err, &rejection) {
			failures = append(failures, err)
		}
	}
	return report, failures
}

// recordRejection records a Warning event for a Cluster object when the write that its condition Ready reports as
// rejected comes to be rejected, or comes to be another write (CLUSTER-132). The write is what is compared, and the
// note holds the text of the API server, so that a text that changes records no further event. A write that the
// status that was read already reports records none, such as after a restart of the operator. It returns whether
// the report is new.
func (r *Reconciler) recordRejection(cluster *kubernetesimalv1alpha1.Cluster, report *rejectedError) bool {
	write, note, read := "", "", ""
	if report != nil {
		write, note = report.write(), report.note()
		if report.names(readyOf(&cluster.Status)) {
			read = write
		}
	}
	return r.rejections.WarnWithNote(r.Recorder, cluster, kubernetesimalv1alpha1.ClusterEventReasonChildWriteRejected,
		"Reconcile", read, write, note)
}
