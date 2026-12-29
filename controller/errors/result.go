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

package errors

import (
	"context"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Result returns what Reconcile returns for the error that a reconciliation ends with. Without an error, the object is
// not requeued. A RequeueError requeues the object after its delay, or after defaultDelay when it has none, and is not
// returned, so that it is not logged as an error; a delay of zero does not requeue the object. Any other error is
// returned, so that the object is requeued with backoff.
func Result(ctx context.Context, err error, defaultDelay time.Duration) (ctrl.Result, error) {
	if err == nil {
		return ctrl.Result{}, nil
	}
	if !ShouldRequeue(err) {
		return ctrl.Result{}, err
	}
	delay := GetDelay(err)
	if delay <= 0 {
		delay = defaultDelay
	}
	log.FromContext(ctx).V(2).Info("Reconciliation will be requeued.", "reason", err, "delay", delay)
	return ctrl.Result{RequeueAfter: delay}, nil
}
