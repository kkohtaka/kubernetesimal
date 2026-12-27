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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// StatusWriteHold is a write of a status that a test holds back: the operator has computed it and sent it, and the
// API server has not received it yet. Meanwhile, the test lets other writes through, and then releases the write to
// see what it does to them.
type StatusWriteHold struct {
	namespace string
	kind      string
	match     func([]metav1.Condition) bool

	// Held is closed when the operator sends the write, and Done when the API server has answered it.
	Held chan struct{}
	Done chan struct{}

	release     chan struct{}
	releaseOnce sync.Once

	mu     sync.Mutex
	result []byte
	err    error
}

// HoldStatus holds back the next write of the status of an object of a kind in a namespace that sets the conditions
// that match accepts, until the hold is released. Writes that match does not accept go through. The kind is the name
// of the Go type, such as "Etcd".
func (w *FakeWriteFailures) HoldStatus(
	namespace, kind string,
	match func([]metav1.Condition) bool,
) *StatusWriteHold {
	hold := &StatusWriteHold{
		namespace: namespace,
		kind:      kind,
		match:     match,
		Held:      make(chan struct{}),
		Done:      make(chan struct{}),
		release:   make(chan struct{}),
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.holds = append(w.holds, hold)
	return hold
}

// SettingCondition accepts the conditions of a write that sets a condition of a type to a status.
func SettingCondition(conditionType string, status metav1.ConditionStatus) func([]metav1.Condition) bool {
	return func(conditions []metav1.Condition) bool {
		for _, condition := range conditions {
			if condition.Type == conditionType && condition.Status == status {
				return true
			}
		}
		return false
	}
}

// Release lets the held write through, or lets the next matching write through without holding it.
func (h *StatusWriteHold) Release() {
	h.releaseOnce.Do(func() { close(h.release) })
}

// Result decodes the object that the API server answered the held write with into obj, which is what the object
// was right after the write.
func (h *StatusWriteHold) Result(obj any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return fmt.Errorf("the held write failed: %w", h.err)
	}
	if h.result == nil {
		return errors.New("the held write has not been answered")
	}
	return json.Unmarshal(h.result, obj)
}

// takeHold returns the first hold that holds back a write of the given conditions, and takes it off the list.
func (w *FakeWriteFailures) takeHold(namespace, kind string, conditions []metav1.Condition) *StatusWriteHold {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, hold := range w.holds {
		if hold.namespace == namespace && hold.kind == kind && hold.match(conditions) {
			w.holds = append(w.holds[:i:i], w.holds[i+1:]...)
			return hold
		}
	}
	return nil
}

// hold holds back a write until the hold is released, then writes, and records what the API server answered.
func (h *StatusWriteHold) hold(ctx context.Context, written func() any, write func() error) error {
	close(h.Held)
	defer close(h.Done)
	select {
	case <-h.release:
	case <-ctx.Done():
		h.mu.Lock()
		h.err = ctx.Err()
		h.mu.Unlock()
		return ctx.Err()
	}
	err := write()
	var result []byte
	if err == nil {
		result, err = json.Marshal(written())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.result, h.err = result, err
	return err
}

// writtenConditions returns the conditions that the JSON body of a write of a status sets. A body that sets none,
// or that cannot be read, gives none.
func writtenConditions(body []byte) []metav1.Condition {
	var written struct {
		Status struct {
			Conditions []metav1.Condition `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal(body, &written); err != nil {
		return nil
	}
	return written.Status.Conditions
}

// applyTarget returns the namespace, the name, and the kind of the object of an apply configuration.
func applyTarget(obj runtime.ApplyConfiguration) (namespace, name, kind string, err error) {
	body, err := json.Marshal(obj)
	if err != nil {
		return "", "", "", err
	}
	var target struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &target); err != nil {
		return "", "", "", err
	}
	return target.Metadata.Namespace, target.Metadata.Name, target.Kind, nil
}
