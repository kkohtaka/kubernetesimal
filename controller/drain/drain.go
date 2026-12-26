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

// Package drain drains a Node of a workload cluster: it marks the Node unschedulable and evicts its Pods through the
// Eviction API, except Pods that a DaemonSet owns and static Pods.
package drain

import (
	"context"
	"errors"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Result is what one round of a drain left.
type Result struct {
	// Left are the Pods that the drain still waits for, sorted by namespace and name.
	Left []types.NamespacedName
	// Refused are the Pods of Left whose eviction the API server refused in this round, sorted by namespace and name.
	Refused []Refusal
}

// Refusal is an eviction that the API server refused, for example because a PodDisruptionBudget does not allow it.
type Refusal struct {
	// Pod is the Pod whose eviction was refused.
	Pod types.NamespacedName
	// Message is the message of the API server.
	Message string
}

// Done reports whether the drain has nothing left to wait for.
func (r Result) Done() bool {
	return len(r.Left) == 0
}

// Node runs one round of the drain of the Node of the given name.
func Node(ctx context.Context, c client.Client, name string, fieldOwner string) (Result, error) {
	return Result{}, errors.New("not implemented")
}
