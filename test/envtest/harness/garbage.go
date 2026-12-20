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
	"context"
	"slices"
	"sync"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// foregroundDeletion is the finalizer that the API server adds to an object that is deleted in the foreground, and
// that the garbage collector removes once the objects that the object owns are gone.
const foregroundDeletion = metav1.FinalizerDeleteDependents

// FakeGarbageCollector plays the part of the garbage collector of Kubernetes for Deployments, which envtest does not
// run. A Deployment that is deleted in the foreground is gone only when its Pods are, and envtest runs no Pods, so the
// fake finishes such a deletion as soon as it sees it, unless the namespace of the Deployment is held. A test that
// holds a namespace finishes the deletion of each Deployment itself, as when its last Pod stops.
type FakeGarbageCollector struct {
	mu   sync.Mutex
	held map[string]bool
}

func newFakeGarbageCollector() *FakeGarbageCollector {
	return &FakeGarbageCollector{held: map[string]bool{}}
}

// Hold keeps the deletions of the Deployments of a namespace from finishing, until Release or Finish is called.
func (g *FakeGarbageCollector) Hold(namespace string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held[namespace] = true
}

// Release lets the deletions of the Deployments of a namespace finish again, the ones that were held among them.
func (g *FakeGarbageCollector) Release(ctx context.Context, namespace string) error {
	g.mu.Lock()
	delete(g.held, namespace)
	g.mu.Unlock()

	var deployments appsv1.DeploymentList
	if err := K8sClient.List(ctx, &deployments, client.InNamespace(namespace)); err != nil {
		return err
	}
	for i := range deployments.Items {
		if err := g.Finish(ctx, namespace, deployments.Items[i].Name); err != nil {
			return err
		}
	}
	return nil
}

// Finish finishes the deletion of a Deployment in the foreground, as when its last Pod is gone, whether or not its
// namespace is held. A Deployment that is not being deleted in the foreground is left as it is.
func (g *FakeGarbageCollector) Finish(ctx context.Context, namespace, name string) error {
	var deployment appsv1.Deployment
	if err := K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &deployment); err != nil {
		return client.IgnoreNotFound(err)
	}
	if deployment.DeletionTimestamp.IsZero() || !slices.Contains(deployment.Finalizers, foregroundDeletion) {
		return nil
	}
	patch := client.MergeFromWithOptions(deployment.DeepCopy(), client.MergeFromWithOptimisticLock{})
	deployment.Finalizers = slices.DeleteFunc(deployment.Finalizers, func(f string) bool {
		return f == foregroundDeletion
	})
	return client.IgnoreNotFound(K8sClient.Patch(ctx, &deployment, patch))
}

func (g *FakeGarbageCollector) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held = map[string]bool{}
}

func (g *FakeGarbageCollector) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	g.mu.Lock()
	held := g.held[req.Namespace]
	g.mu.Unlock()
	if held {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{}, g.Finish(ctx, req.Namespace, req.Name)
}

func (g *FakeGarbageCollector) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("fake-garbage-collector").
		For(&appsv1.Deployment{}).
		Complete(g)
}
