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
	stderrors "errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

func TestWithStatusError(t *testing.T) {
	reconcileErr := fmt.Errorf("unable to reconcile")
	statusErr := fmt.Errorf("unable to write the status")
	requeueErr := errors.NewRequeueError("waiting")

	t.Run("no error of the status keeps the error of the reconciliation", func(t *testing.T) {
		assert.NoError(t, errors.WithStatusError(nil, nil))
		assert.Same(t, reconcileErr, errors.WithStatusError(reconcileErr, nil))
		assert.Same(t, requeueErr, errors.WithStatusError(requeueErr, nil))
	})

	t.Run("an error of the status alone is returned", func(t *testing.T) {
		assert.Same(t, statusErr, errors.WithStatusError(nil, statusErr))
	})

	t.Run("an error of the status wins over a RequeueError", func(t *testing.T) {
		err := errors.WithStatusError(requeueErr, statusErr)
		assert.Same(t, statusErr, err)
		assert.False(t, errors.ShouldRequeue(err))
	})

	t.Run("an error of the status is returned together with the error of the reconciliation", func(t *testing.T) {
		err := errors.WithStatusError(reconcileErr, statusErr)
		assert.True(t, stderrors.Is(err, reconcileErr))
		assert.True(t, stderrors.Is(err, statusErr))
		assert.False(t, errors.ShouldRequeue(err))
	})
}
