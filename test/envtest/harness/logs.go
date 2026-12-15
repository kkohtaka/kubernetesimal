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

package harness

import (
	"fmt"
	"sync"

	"github.com/go-logr/logr"
)

// LoggedError is one error that the operator logged, with every key and value that its logger carried.
type LoggedError struct {
	Message       string
	Err           error
	KeysAndValues []any
}

// Has reports whether the error was logged with a key whose value prints as the given text.
func (e LoggedError) Has(key, value string) bool {
	for i := 0; i+1 < len(e.KeysAndValues); i += 2 {
		if k, ok := e.KeysAndValues[i].(string); ok && k == key && fmt.Sprint(e.KeysAndValues[i+1]) == value {
			return true
		}
	}
	return false
}

func (e LoggedError) String() string {
	return fmt.Sprintf("%s: %v %v", e.Message, e.Err, e.KeysAndValues)
}

// ErrorRecorder records the errors that the operator logs, while the logger it wraps writes them as before.
type ErrorRecorder struct {
	mu     sync.Mutex
	errors []LoggedError
}

// Wrap returns a logger that writes to a logger and records the errors that are logged through it.
func (r *ErrorRecorder) Wrap(logger logr.Logger) logr.Logger {
	return logr.New(&recordingSink{delegate: logger.GetSink(), recorder: r})
}

// Of returns the errors that the controller of a name logged about objects of a namespace.
func (r *ErrorRecorder) Of(controller, namespace string) []LoggedError {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found []LoggedError
	for _, e := range r.errors {
		if e.Has("controller", controller) && e.Has("namespace", namespace) {
			found = append(found, e)
		}
	}
	return found
}

func (r *ErrorRecorder) record(e LoggedError) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errors = append(r.errors, e)
}

// recordingSink passes everything on to the sink it wraps, and records errors with the values it carries.
type recordingSink struct {
	delegate logr.LogSink
	recorder *ErrorRecorder
	values   []any
}

var _ logr.LogSink = (*recordingSink)(nil)

func (s *recordingSink) Init(info logr.RuntimeInfo) {
	// The wrapper adds a frame of its own between the caller and the sink it wraps.
	info.CallDepth++
	s.delegate.Init(info)
}

func (s *recordingSink) Enabled(level int) bool {
	return s.delegate.Enabled(level)
}

func (s *recordingSink) Info(level int, msg string, keysAndValues ...any) {
	s.delegate.Info(level, msg, keysAndValues...)
}

func (s *recordingSink) Error(err error, msg string, keysAndValues ...any) {
	values := append(append([]any{}, s.values...), keysAndValues...)
	s.recorder.record(LoggedError{Message: msg, Err: err, KeysAndValues: values})
	s.delegate.Error(err, msg, keysAndValues...)
}

func (s *recordingSink) WithValues(keysAndValues ...any) logr.LogSink {
	return &recordingSink{
		delegate: s.delegate.WithValues(keysAndValues...),
		recorder: s.recorder,
		values:   append(append([]any{}, s.values...), keysAndValues...),
	}
}

func (s *recordingSink) WithName(name string) logr.LogSink {
	return &recordingSink{delegate: s.delegate.WithName(name), recorder: s.recorder, values: s.values}
}
