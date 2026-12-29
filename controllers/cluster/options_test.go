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
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// TestRetryDelayIsAtMostAMinute checks that a Cluster object whose rounds fail for a long time is still tried again
// within a minute, so that a child whose deletion failed for a while is deleted soon after it can be (CLUSTER-120).
func TestRetryDelayIsAtMostAMinute(t *testing.T) {
	limiter := controllerOptions().RateLimiter
	item := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "web"}}
	first := limiter.When(item)
	if first > time.Second {
		t.Errorf("the first retry comes after %s, want at most a second", first)
	}
	var last time.Duration
	for range 50 {
		last = limiter.When(item)
	}
	if last > time.Minute {
		t.Errorf("after 50 failures the retry comes after %s, want at most a minute", last)
	}
	limiter.Forget(item)
	if again := limiter.When(item); again != first {
		t.Errorf("after a success the retry comes after %s, want %s", again, first)
	}
}
