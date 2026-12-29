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

package errors_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

func TestResult(t *testing.T) {
	other := fmt.Errorf("an error")
	tests := []struct {
		name         string
		err          error
		defaultDelay time.Duration
		wantResult   ctrl.Result
		wantErr      error
	}{
		{
			name:         "no error",
			err:          nil,
			defaultDelay: 5 * time.Second,
			wantResult:   ctrl.Result{},
		},
		{
			name:         "an error that is not a RequeueError",
			err:          other,
			defaultDelay: 5 * time.Second,
			wantResult:   ctrl.Result{},
			wantErr:      other,
		},
		{
			name:         "a RequeueError with a delay",
			err:          errors.NewRequeueError("waiting").WithDelay(time.Second),
			defaultDelay: 5 * time.Second,
			wantResult:   ctrl.Result{RequeueAfter: time.Second},
		},
		{
			name:         "a wrapped RequeueError with a delay",
			err:          fmt.Errorf("wrapped: %w", errors.NewRequeueError("waiting").WithDelay(time.Second)),
			defaultDelay: 5 * time.Second,
			wantResult:   ctrl.Result{RequeueAfter: time.Second},
		},
		{
			name:         "a RequeueError without a delay",
			err:          errors.NewRequeueError("waiting"),
			defaultDelay: 5 * time.Second,
			wantResult:   ctrl.Result{RequeueAfter: 5 * time.Second},
		},
		{
			name:         "a RequeueError without a delay and no default delay",
			err:          errors.NewRequeueError("waiting"),
			defaultDelay: 0,
			wantResult:   ctrl.Result{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := errors.Result(context.Background(), tt.err, tt.defaultDelay)
			assert.Equal(t, tt.wantResult, result)
			assert.Equal(t, tt.wantErr, err)
		})
	}
}
