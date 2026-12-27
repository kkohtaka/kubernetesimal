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
//
// A drain runs in rounds. Each call of Node runs one round and does not wait: the caller calls it again, for example
// by requeueing, until the result is done.
package drain

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// podNodeNameField is the field selector of the Pods that are bound to a Node.
const podNodeNameField = "spec.nodeName"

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

// Option changes how a round of a drain runs.
type Option func(*options)

type options struct {
	// notReady treats the Node as one whose condition Ready is not True.
	notReady bool
}

// AsNotReady makes a round treat the Node as one whose condition Ready is not True, whatever the condition says: it
// does not wait for the Pods that it evicts to terminate. It is for a Node whose machine is known to be gone, whose
// condition Ready may still say True until the workload cluster notices.
func AsNotReady() Option {
	return func(o *options) { o.notReady = true }
}

// Done reports whether the drain has nothing left to wait for.
func (r Result) Done() bool {
	return len(r.Left) == 0
}

// Node runs one round of the drain of the Node of the given name, through a client of the workload cluster. It writes
// under fieldOwner.
//
// The round marks the Node unschedulable, unless it is already, and evicts every Pod bound to the Node through the
// Eviction API, except Pods whose controller is a DaemonSet and static Pods. Pods that no controller owns are evicted
// too. A Pod that is already being deleted is not evicted again.
//
// On a Node whose condition Ready is True, the Pods that are evicted are left until a later round finds them gone. On
// any other Node, whose kubelet may never confirm that a Pod has stopped, a Pod is left only while its eviction is
// refused. An eviction that the API server refuses with 429 Too Many Requests, which is how it refuses an eviction that
// a PodDisruptionBudget does not allow, is left and reported in Refused, and is tried again in the next round. Any
// other error stops the round and is returned.
//
// A Node that does not exist has nothing to drain: the round changes nothing and is done.
func Node(ctx context.Context, c client.Client, name string, fieldOwner string, opts ...Option) (Result, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	var node corev1.Node
	if err := c.Get(ctx, client.ObjectKey{Name: name}, &node); err != nil {
		if apierrors.IsNotFound(err) {
			return Result{}, nil
		}
		return Result{}, fmt.Errorf("unable to get the Node %s: %w", name, err)
	}
	if err := cordon(ctx, c, &node, fieldOwner); err != nil {
		return Result{}, err
	}
	ready := isReady(&node) && !o.notReady

	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.MatchingFields{podNodeNameField: name}); err != nil {
		return Result{}, fmt.Errorf("unable to list the Pods of the Node %s: %w", name, err)
	}

	var result Result
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Spec.NodeName != name || !evictable(pod) {
			continue
		}
		key := client.ObjectKeyFromObject(pod)
		if pod.DeletionTimestamp != nil {
			if ready {
				result.Left = append(result.Left, key)
			}
			continue
		}
		err := c.SubResource("eviction").Create(ctx, pod, &policyv1.Eviction{
			ObjectMeta: metav1.ObjectMeta{Namespace: pod.Namespace, Name: pod.Name},
		}, client.FieldOwner(fieldOwner))
		switch {
		case err == nil:
			if ready {
				result.Left = append(result.Left, key)
			}
		case apierrors.IsNotFound(err):
		case apierrors.IsTooManyRequests(err):
			result.Left = append(result.Left, key)
			result.Refused = append(result.Refused, Refusal{Pod: key, Message: err.Error()})
		default:
			return Result{}, fmt.Errorf("unable to evict the Pod %s: %w", key, err)
		}
	}
	slices.SortFunc(result.Left, compareKeys)
	slices.SortFunc(result.Refused, func(a, b Refusal) int { return compareKeys(a.Pod, b.Pod) })
	return result, nil
}

// cordon marks the Node unschedulable, unless it is already, with a patch of that field alone.
func cordon(ctx context.Context, c client.Client, node *corev1.Node, fieldOwner string) error {
	if node.Spec.Unschedulable {
		return nil
	}
	patch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"unschedulable":true}}`))
	if err := c.Patch(ctx, node, patch, client.FieldOwner(fieldOwner)); err != nil {
		return fmt.Errorf("unable to mark the Node %s unschedulable: %w", node.Name, err)
	}
	return nil
}

// isReady reports whether the Node has the condition Ready with the status True.
func isReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// evictable reports whether the drain evicts the Pod: it is neither a static Pod nor a Pod whose controller is a
// DaemonSet.
func evictable(pod *corev1.Pod) bool {
	if _, static := pod.Annotations[corev1.MirrorPodAnnotationKey]; static {
		return false
	}
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.Kind != "DaemonSet" {
		return true
	}
	gv, err := schema.ParseGroupVersion(owner.APIVersion)
	return err != nil || gv.Group != appsv1.GroupName
}

func compareKeys(a, b types.NamespacedName) int {
	if n := strings.Compare(a.Namespace, b.Namespace); n != 0 {
		return n
	}
	return strings.Compare(a.Name, b.Name)
}
