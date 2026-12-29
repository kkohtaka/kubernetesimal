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

package etcdnode

import (
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
)

// maxSetupRetryDelay is the longest that the operator may wait before it tries again a setup of a member that failed
// (ETCD-147).
const maxSetupRetryDelay = 5 * time.Minute

func TestASetupThatFailedIsTriedAgainWithinFiveMinutes(t *testing.T) {
	t.Run("[ETCD-147] the controller waits at most five minutes after any failure in a row, and keeps trying",
		func(t *testing.T) {
			limiter := (&Reconciler{}).controllerOptions().RateLimiter
			if limiter == nil {
				// controller-runtime then uses its default limiter for the priority queue.
				limiter = workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](
					5*time.Millisecond, 1000*time.Second)
			}
			member := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "etcd-abcde"}}
			other := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "etcd-fghij"}}
			var last time.Duration
			for failure := 1; failure <= 100; failure++ {
				last = limiter.When(member)
				if last > maxSetupRetryDelay {
					t.Fatalf("after failure %d in a row, the next attempt comes after %v, more than %v",
						failure, last, maxSetupRetryDelay)
				}
			}
			if last != maxSetupRetryDelay {
				t.Errorf("after 100 failures in a row, the next attempt comes after %v, want %v", last,
					maxSetupRetryDelay)
			}
			if got := limiter.NumRequeues(member); got != 100 {
				t.Errorf("the limiter counted %d failures, want 100", got)
			}
			// The failures of one member do not make another one wait.
			if got := limiter.When(other); got >= time.Second {
				t.Errorf("after the first failure of another member, it waits %v", got)
			}
			// A pass that does not fail starts the count again.
			limiter.Forget(member)
			if got := limiter.When(member); got >= time.Second {
				t.Errorf("after a pass that did not fail, the next failure waits %v", got)
			}
		})

	t.Run("[ETCD-147] the failures of a setup that the reconciler waits for itself are tried again within five minutes",
		func(t *testing.T) {
			cause := errors.New("cause")
			for name, err := range map[string]error{
				"a machine that does not answer":       newUnreachableError(cause),
				"a refusal of etcd":                    newRefusedForNowError(cause),
				"an etcd cluster that does not answer": newClusterUnreachableError(actionAdd, cause),
			} {
				if !controllererrors.ShouldRequeue(err) {
					t.Errorf("%s is not waited for with a delay of its own", name)
					continue
				}
				if delay := controllererrors.GetDelay(err); delay <= 0 || delay > maxSetupRetryDelay {
					t.Errorf("%s is tried again after %v", name, delay)
				}
			}
			for name, delay := range map[string]time.Duration{
				"a data disk without data":            noDataRetryDelay,
				"a delay that the error does not say": waitDelay,
			} {
				if delay <= 0 || delay > maxSetupRetryDelay {
					t.Errorf("%s is tried again after %v", name, delay)
				}
			}
		})
}
