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

package drain_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kkohtaka/kubernetesimal/controller/drain"
)

const (
	nodeName   = "pool-a-1"
	fieldOwner = "drain-test"
)

// workload is a fake workload cluster that records what the drain writes, and refuses or fails the evictions it is
// told to.
type workload struct {
	client.Client

	// evicted are the Pods whose eviction was created, in the order of the calls.
	evicted []types.NamespacedName
	// evictionOwners are the field owners of the evictions, in the order of the calls.
	evictionOwners []string
	// patchOwners are the field owners of the patches of the Node, in the order of the calls.
	patchOwners []string
	// deleted are the Pods that were deleted other than through an eviction.
	deleted []types.NamespacedName
	// evictionErrors are the errors that the evictions of the Pods return, instead of evicting them.
	evictionErrors map[types.NamespacedName]error
}

func newWorkload(t *testing.T, objects ...client.Object) *workload {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	w := &workload{evictionErrors: map[types.NamespacedName]error{}}
	w.Client = fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(o client.Object) []string {
			return []string{o.(*corev1.Pod).Spec.NodeName}
		}).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(
				ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption,
			) error {
				if _, ok := obj.(*corev1.Node); ok {
					o := &client.PatchOptions{}
					o.ApplyOptions(opts)
					w.patchOwners = append(w.patchOwners, o.FieldManager)
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					w.deleted = append(w.deleted, client.ObjectKeyFromObject(obj))
				}
				return c.Delete(ctx, obj, opts...)
			},
			SubResourceCreate: func(
				ctx context.Context, c client.Client, subResource string, obj, sub client.Object,
				opts ...client.SubResourceCreateOption,
			) error {
				if subResource == "eviction" {
					eviction, ok := sub.(*policyv1.Eviction)
					require.True(t, ok, "the eviction is a policy/v1 Eviction")
					key := client.ObjectKeyFromObject(obj)
					assert.Equal(t, key, client.ObjectKeyFromObject(eviction), "the eviction names its Pod")
					o := &client.SubResourceCreateOptions{}
					o.ApplyOptions(opts)
					w.evicted = append(w.evicted, key)
					w.evictionOwners = append(w.evictionOwners, o.FieldManager)
					if err, ok := w.evictionErrors[key]; ok {
						return err
					}
				}
				return c.SubResource(subResource).Create(ctx, obj, sub, opts...)
			},
		}).
		Build()
	return w
}

func (w *workload) node(t *testing.T) *corev1.Node {
	t.Helper()
	var node corev1.Node
	require.NoError(t, w.Get(context.Background(), client.ObjectKey{Name: nodeName}, &node))
	return &node
}

func (w *workload) exists(t *testing.T, pod types.NamespacedName) bool {
	t.Helper()
	err := w.Get(context.Background(), pod, &corev1.Pod{})
	if apierrors.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

func newNode(ready corev1.ConditionStatus) *corev1.Node {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: nodeName}}
	if ready != "" {
		node.Status.Conditions = []corev1.NodeCondition{
			{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse},
			{Type: corev1.NodeReady, Status: ready},
		}
	}
	return node
}

func newPod(namespace, name, node string, mutate ...func(*corev1.Pod)) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec:       corev1.PodSpec{NodeName: node},
	}
	for _, m := range mutate {
		m(pod)
	}
	return pod
}

func ownedBy(apiVersion, kind string, controller bool) func(*corev1.Pod) {
	return func(pod *corev1.Pod) {
		pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{
			APIVersion: apiVersion,
			Kind:       kind,
			Name:       "owner",
			UID:        types.UID("uid-" + kind),
			Controller: ptr.To(controller),
		})
	}
}

func mirror(pod *corev1.Pod) {
	pod.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "hash"}
}

// terminating makes a Pod that an eviction does not remove at once, as a Pod whose containers are stopping.
func terminating(pod *corev1.Pod) {
	pod.Finalizers = append(pod.Finalizers, "example.com/stopping")
}

func key(pod *corev1.Pod) types.NamespacedName {
	return client.ObjectKeyFromObject(pod)
}

func tooManyRequests(message string) error {
	return apierrors.NewTooManyRequests(message, 10)
}

func TestNode(t *testing.T) {
	ctx := context.Background()

	t.Run("marks the Node unschedulable under the field owner", func(t *testing.T) {
		w := newWorkload(t, newNode(corev1.ConditionTrue))

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.True(t, w.node(t).Spec.Unschedulable)
		assert.Equal(t, []string{fieldOwner}, w.patchOwners)
	})

	t.Run("does not patch a Node that is unschedulable already", func(t *testing.T) {
		node := newNode(corev1.ConditionTrue)
		node.Spec.Unschedulable = true
		w := newWorkload(t, node)

		_, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.True(t, w.node(t).Spec.Unschedulable)
		assert.Empty(t, w.patchOwners)
	})

	t.Run("keeps the rest of the Node as it is", func(t *testing.T) {
		node := newNode(corev1.ConditionTrue)
		node.Labels = map[string]string{"example.com/role": "worker"}
		node.Spec.Taints = []corev1.Taint{{Key: "example.com/dedicated", Effect: corev1.TaintEffectNoSchedule}}
		w := newWorkload(t, node)

		_, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		got := w.node(t)
		assert.Equal(t, node.Labels, got.Labels)
		assert.Equal(t, node.Spec.Taints, got.Spec.Taints)
	})

	t.Run("[NP-040] evicts every Pod on the Node through the Eviction API, except DaemonSet and static Pods", func(t *testing.T) {
		replicaSet := newPod("apps", "web-1", nodeName, ownedBy("apps/v1", "ReplicaSet", true))
		job := newPod("batch", "job-1", nodeName, ownedBy("batch/v1", "Job", true))
		bare := newPod("default", "bare", nodeName)
		nonControllerDaemonSet := newPod("default", "adopted", nodeName, ownedBy("apps/v1", "DaemonSet", false))
		otherGroupDaemonSet := newPod("default", "lookalike", nodeName, ownedBy("example.com/v1", "DaemonSet", true))
		completed := newPod("batch", "job-0", nodeName, ownedBy("batch/v1", "Job", true), func(p *corev1.Pod) {
			p.Status.Phase = corev1.PodSucceeded
		})
		daemonSet := newPod("kube-system", "kube-proxy-x", nodeName, ownedBy("apps/v1", "DaemonSet", true))
		static := newPod("kube-system", "static-"+nodeName, nodeName, mirror, ownedBy("v1", "Node", true))
		elsewhere := newPod("apps", "web-2", "pool-a-2", ownedBy("apps/v1", "ReplicaSet", true))
		unscheduled := newPod("apps", "web-3", "", ownedBy("apps/v1", "ReplicaSet", true))
		w := newWorkload(t, newNode(corev1.ConditionTrue),
			replicaSet, job, bare, nonControllerDaemonSet, otherGroupDaemonSet, completed,
			daemonSet, static, elsewhere, unscheduled)

		_, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.ElementsMatch(t, []types.NamespacedName{
			key(replicaSet), key(job), key(bare), key(nonControllerDaemonSet), key(otherGroupDaemonSet), key(completed),
		}, w.evicted)
		assert.Empty(t, w.deleted, "no Pod is deleted other than through an eviction")
		for _, owner := range w.evictionOwners {
			assert.Equal(t, fieldOwner, owner)
		}
		assert.True(t, w.exists(t, key(daemonSet)))
		assert.True(t, w.exists(t, key(static)))
		assert.True(t, w.exists(t, key(elsewhere)))
		assert.True(t, w.exists(t, key(unscheduled)))
	})

	t.Run("on a ready Node, waits until the evicted Pods are gone", func(t *testing.T) {
		stopping := newPod("apps", "web-1", nodeName, terminating)
		w := newWorkload(t, newNode(corev1.ConditionTrue), stopping)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)
		require.NoError(t, err)
		assert.Equal(t, []types.NamespacedName{key(stopping)}, w.evicted)
		assert.False(t, result.Done())
		assert.Equal(t, []types.NamespacedName{key(stopping)}, result.Left)
		assert.Empty(t, result.Refused)

		result, err = drain.Node(ctx, w, nodeName, fieldOwner)
		require.NoError(t, err)
		assert.False(t, result.Done(), "a Pod that is terminating is not gone")
		assert.Equal(t, []types.NamespacedName{key(stopping)}, result.Left)

		var pod corev1.Pod
		require.NoError(t, w.Get(ctx, key(stopping), &pod))
		pod.Finalizers = nil
		require.NoError(t, w.Update(ctx, &pod))

		result, err = drain.Node(ctx, w, nodeName, fieldOwner)
		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.Empty(t, result.Left)
	})

	t.Run("on a ready Node, is done when only DaemonSet and static Pods are left", func(t *testing.T) {
		w := newWorkload(t, newNode(corev1.ConditionTrue),
			newPod("kube-system", "kube-proxy-x", nodeName, ownedBy("apps/v1", "DaemonSet", true)),
			newPod("kube-system", "static-"+nodeName, nodeName, mirror))

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.Empty(t, w.evicted)
	})

	for _, ready := range []corev1.ConditionStatus{corev1.ConditionFalse, corev1.ConditionUnknown, ""} {
		name := "on a Node whose Ready is " + string(ready)
		if ready == "" {
			name = "on a Node without the condition Ready"
		}
		t.Run(name+", does not wait for the evicted Pods to terminate", func(t *testing.T) {
			stopping := newPod("apps", "web-1", nodeName, terminating)
			deleting := newPod("apps", "web-2", nodeName, terminating, func(p *corev1.Pod) {
				p.DeletionTimestamp = ptr.To(metav1.Now())
			})
			w := newWorkload(t, newNode(ready), stopping, deleting)

			result, err := drain.Node(ctx, w, nodeName, fieldOwner)

			require.NoError(t, err)
			assert.True(t, result.Done())
			assert.Empty(t, result.Left)
			assert.Contains(t, w.evicted, key(stopping))
			assert.True(t, w.exists(t, key(stopping)), "the Pod is still terminating")
			assert.True(t, w.node(t).Spec.Unschedulable)
		})

		t.Run(name+", waits for a refused eviction", func(t *testing.T) {
			blocked := newPod("apps", "web-1", nodeName)
			w := newWorkload(t, newNode(ready), blocked)
			w.evictionErrors[key(blocked)] = tooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.")

			result, err := drain.Node(ctx, w, nodeName, fieldOwner)

			require.NoError(t, err)
			assert.False(t, result.Done())
			assert.Equal(t, []types.NamespacedName{key(blocked)}, result.Left)
		})
	}

	t.Run("as not ready, on a ready Node, does not wait for the evicted Pods to terminate", func(t *testing.T) {
		stopping := newPod("apps", "web-1", nodeName, terminating)
		deleting := newPod("apps", "web-2", nodeName, terminating, func(p *corev1.Pod) {
			p.DeletionTimestamp = ptr.To(metav1.Now())
		})
		w := newWorkload(t, newNode(corev1.ConditionTrue), stopping, deleting)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner, drain.AsNotReady())

		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.Empty(t, result.Left)
		assert.Equal(t, []types.NamespacedName{key(stopping)}, w.evicted)
		assert.True(t, w.exists(t, key(stopping)), "the Pod is still terminating")
		assert.True(t, w.node(t).Spec.Unschedulable)
	})

	t.Run("as not ready, on a ready Node, waits for a refused eviction", func(t *testing.T) {
		blocked := newPod("apps", "web-1", nodeName)
		w := newWorkload(t, newNode(corev1.ConditionTrue), blocked)
		w.evictionErrors[key(blocked)] = tooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.")

		result, err := drain.Node(ctx, w, nodeName, fieldOwner, drain.AsNotReady())

		require.NoError(t, err)
		assert.False(t, result.Done())
		assert.Equal(t, []types.NamespacedName{key(blocked)}, result.Left)
		assert.Len(t, result.Refused, 1)
	})

	t.Run("reports a refused eviction, keeps the Pod, and evicts the others", func(t *testing.T) {
		blocked := newPod("apps", "db-0", nodeName, ownedBy("apps/v1", "StatefulSet", true))
		free := newPod("apps", "web-1", nodeName, ownedBy("apps/v1", "ReplicaSet", true))
		w := newWorkload(t, newNode(corev1.ConditionTrue), blocked, free)
		message := "Cannot evict pod as it would violate the pod's disruption budget."
		w.evictionErrors[key(blocked)] = tooManyRequests(message)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.False(t, result.Done())
		assert.ElementsMatch(t, []types.NamespacedName{key(blocked), key(free)}, w.evicted)
		assert.Contains(t, result.Left, key(blocked))
		require.Len(t, result.Refused, 1)
		assert.Equal(t, key(blocked), result.Refused[0].Pod)
		assert.Contains(t, result.Refused[0].Message, message)
		assert.True(t, w.exists(t, key(blocked)))
		assert.False(t, w.exists(t, key(free)))
		assert.Empty(t, w.deleted, "a refused eviction is not replaced by a deletion")
	})

	t.Run("tries a refused eviction again in the next round", func(t *testing.T) {
		blocked := newPod("apps", "db-0", nodeName)
		w := newWorkload(t, newNode(corev1.ConditionTrue), blocked)
		w.evictionErrors[key(blocked)] = tooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.")

		for range 3 {
			result, err := drain.Node(ctx, w, nodeName, fieldOwner)
			require.NoError(t, err)
			assert.False(t, result.Done())
		}
		assert.Equal(t, []types.NamespacedName{key(blocked), key(blocked), key(blocked)}, w.evicted)

		delete(w.evictionErrors, key(blocked))
		result, err := drain.Node(ctx, w, nodeName, fieldOwner)
		require.NoError(t, err)
		assert.False(t, w.exists(t, key(blocked)))
		assert.Equal(t, []types.NamespacedName{key(blocked)}, result.Left,
			"an eviction that was just accepted is waited on until a later round sees the Pod gone")

		result, err = drain.Node(ctx, w, nodeName, fieldOwner)
		require.NoError(t, err)
		assert.True(t, result.Done())
	})

	t.Run("does not evict a Pod that is being deleted again, and waits for it on a ready Node", func(t *testing.T) {
		deleting := newPod("apps", "web-1", nodeName, terminating, func(p *corev1.Pod) {
			p.DeletionTimestamp = ptr.To(metav1.Now())
		})
		w := newWorkload(t, newNode(corev1.ConditionTrue), deleting)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.Empty(t, w.evicted)
		assert.Equal(t, []types.NamespacedName{key(deleting)}, result.Left)
	})

	t.Run("does not wait for a Pod that is gone before its eviction", func(t *testing.T) {
		gone := newPod("apps", "web-1", nodeName)
		w := newWorkload(t, newNode(corev1.ConditionFalse), gone)
		w.evictionErrors[key(gone)] = apierrors.NewNotFound(corev1.Resource("pods"), gone.Name)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.Empty(t, result.Refused)
	})

	t.Run("returns an error when an eviction fails for another reason", func(t *testing.T) {
		broken := newPod("apps", "web-1", nodeName)
		w := newWorkload(t, newNode(corev1.ConditionTrue), broken)
		cause := apierrors.NewInternalError(errors.New("the Pod has more than one PodDisruptionBudget"))
		w.evictionErrors[key(broken)] = cause

		_, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.Error(t, err)
		assert.ErrorIs(t, err, cause)
		assert.True(t, w.exists(t, key(broken)))
	})

	t.Run("is done, and changes nothing, when the Node does not exist", func(t *testing.T) {
		orphan := newPod("apps", "web-1", nodeName)
		w := newWorkload(t, orphan)

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		assert.True(t, result.Done())
		assert.Empty(t, w.evicted)
		assert.Empty(t, w.patchOwners)
	})

	t.Run("sorts what is left by namespace and name", func(t *testing.T) {
		pods := []*corev1.Pod{
			newPod("b", "x", nodeName, terminating),
			newPod("a", "y", nodeName, terminating),
			newPod("a", "x", nodeName, terminating),
		}
		w := newWorkload(t, newNode(corev1.ConditionTrue), pods[0], pods[1], pods[2])
		for _, p := range pods {
			w.evictionErrors[key(p)] = tooManyRequests("refused " + p.Namespace + "/" + p.Name)
		}

		result, err := drain.Node(ctx, w, nodeName, fieldOwner)

		require.NoError(t, err)
		want := []types.NamespacedName{{Namespace: "a", Name: "x"}, {Namespace: "a", Name: "y"}, {Namespace: "b", Name: "x"}}
		assert.Equal(t, want, result.Left)
		require.Len(t, result.Refused, 3)
		for i, r := range result.Refused {
			assert.Equal(t, want[i], r.Pod)
		}
	})

	t.Run("returns an error when the Node cannot be read", func(t *testing.T) {
		cause := errors.New("connection refused")
		scheme := runtime.NewScheme()
		require.NoError(t, clientgoscheme.AddToScheme(scheme))
		c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return cause
			},
		}).Build()

		_, err := drain.Node(ctx, c, nodeName, fieldOwner)

		assert.ErrorIs(t, err, cause)
	})

	t.Run("returns an error when the Pods cannot be listed", func(t *testing.T) {
		cause := errors.New("connection refused")
		scheme := runtime.NewScheme()
		require.NoError(t, clientgoscheme.AddToScheme(scheme))
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newNode(corev1.ConditionTrue)).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
					return cause
				},
			}).Build()

		_, err := drain.Node(ctx, c, nodeName, fieldOwner)

		assert.ErrorIs(t, err, cause)
	})

	t.Run("returns an error when the Node cannot be marked unschedulable", func(t *testing.T) {
		cause := errors.New("connection refused")
		scheme := runtime.NewScheme()
		require.NoError(t, clientgoscheme.AddToScheme(scheme))
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newNode(corev1.ConditionTrue)).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
					return cause
				},
			}).Build()

		_, err := drain.Node(ctx, c, nodeName, fieldOwner)

		assert.ErrorIs(t, err, cause)
	})
}
