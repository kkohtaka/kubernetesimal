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

package nptest

import (
	"context"
	"fmt"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// samplePool sets harness.K8sClient to a fake client that holds a NodePool object of two desired nodes and a number
// of its nodes, none of them being removed, and returns the pool. raise, when it is set, is called after each list of
// the nodes.
func samplePool(t *testing.T, nodes int, raise func(ctx context.Context, c client.WithWatch)) *kubernetesimalv1alpha1.NodePool {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pool := &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "test", Generation: 1},
		Spec:       kubernetesimalv1alpha1.NodePoolSpec{Replicas: ptr.To[int32](2)},
	}
	objects := []client.Object{pool.DeepCopy()}
	for i := range nodes {
		objects = append(objects, &kubernetesimalv1alpha1.WorkerNode{ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("pool-%d", i),
			Namespace: pool.Namespace,
			Labels:    map[string]string{nodepool.PoolLabel: pool.Name},
		}})
	}
	builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...)
	if raise != nil {
		builder = builder.WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if err := c.List(ctx, list, opts...); err != nil {
					return err
				}
				raise(ctx, c)
				return nil
			},
		})
	}
	previous := harness.K8sClient
	harness.K8sClient = builder.Build()
	t.Cleanup(func() { harness.K8sClient = previous })
	return pool
}

// TestSampleDropsAChangeOfTheSpecification checks that a sample whose nodes were listed while spec.replicas was
// raised does not compare them with the number before the raise, and that the next sample compares them with the
// number after it.
func TestSampleDropsAChangeOfTheSpecification(t *testing.T) {
	ctx := context.Background()
	raised := false
	pool := samplePool(t, 4, func(ctx context.Context, c client.WithWatch) {
		if raised {
			return
		}
		raised = true
		var current kubernetesimalv1alpha1.NodePool
		if err := c.Get(ctx, client.ObjectKey{Namespace: "test", Name: "pool"}, &current); err != nil {
			t.Fatal(err)
		}
		current.Spec.Replicas = ptr.To[int32](3)
		current.Generation++
		if err := c.Update(ctx, &current); err != nil {
			t.Fatal(err)
		}
	})

	w := &RolloutWatch{}
	w.sample(ctx, pool, 0)
	if w.samples != 0 || len(w.violations) != 0 {
		t.Fatalf("the sample during the raise was kept: %d samples, violations %v", w.samples, w.violations)
	}
	w.sample(ctx, pool, 0)
	if w.samples != 1 || len(w.violations) != 0 {
		t.Fatalf("the sample after the raise: %d samples, violations %v", w.samples, w.violations)
	}
}

// TestSampleRecordsANodeTooMany checks that a sample records more nodes than the desired number plus one while the
// specification does not change.
func TestSampleRecordsANodeTooMany(t *testing.T) {
	ctx := context.Background()
	pool := samplePool(t, 4, nil)

	w := &RolloutWatch{}
	w.sample(ctx, pool, 0)
	want := "4 nodes for 2 desired: [pool-0 pool-1 pool-2 pool-3]"
	if w.samples != 1 || len(w.violations) != 1 || w.violations[0] != want {
		t.Fatalf("got %d samples and violations %v, want 1 sample and %q", w.samples, w.violations, want)
	}
}
