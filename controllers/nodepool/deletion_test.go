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

package nodepool

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
)

const testNamespace = "default"

var errInjected = errors.New("injected failure")

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// deletedPool returns a NodePool object that is being deleted and holds the finalizer of the operator.
func deletedPool() *kubernetesimalv1alpha1.NodePool {
	return &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         testNamespace,
			Name:              "pool",
			UID:               "uid-pool",
			Finalizers:        []string{"kubernetesimal.kkohtaka.org/finalizer"},
			DeletionTimestamp: ptr.To(metav1.Now()),
		},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "cluster"},
			Replicas:        ptr.To(int32(1)),
		},
	}
}

func TestIsPoolDeleted(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	live := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "live"}}
	deleting := deletedPool()
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(live, deleting).Build()

	for _, tc := range []struct {
		name string
		want bool
	}{
		{"live", false},
		{deleting.Name, true},
		{"missing", true},
	} {
		got, err := IsPoolDeleted(ctx, c, testNamespace, tc.name)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: IsPoolDeleted = %v, want %v", tc.name, got, tc.want)
		}
	}

	failing := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errInjected
		},
	}).Build()
	if _, err := IsPoolDeleted(ctx, failing, testNamespace, "live"); !errors.Is(err, errInjected) {
		t.Errorf("IsPoolDeleted with a failing reader: err = %v, want the injected failure", err)
	}
}

// TestReconcileDeletionKeepsTheFinalizerOnFailure checks that the deletion of a node pool lets the NodePool object go
// only after every step succeeded: a failure to read or to delete an object of the pool keeps the finalizer and is
// returned, so that the deletion is tried again.
func TestReconcileDeletionKeepsTheFinalizerOnFailure(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	listFails := func(target client.ObjectList) interceptor.Funcs {
		return interceptor.Funcs{List: func(
			ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption,
		) error {
			switch list.(type) {
			case *kubernetesimalv1alpha1.WorkerNodeDeploymentList:
				if _, ok := target.(*kubernetesimalv1alpha1.WorkerNodeDeploymentList); ok {
					return errInjected
				}
			case *kubernetesimalv1alpha1.WorkerNodeSetList:
				if _, ok := target.(*kubernetesimalv1alpha1.WorkerNodeSetList); ok {
					return errInjected
				}
			case *kubernetesimalv1alpha1.WorkerNodeList:
				if _, ok := target.(*kubernetesimalv1alpha1.WorkerNodeList); ok {
					return errInjected
				}
			}
			return c.List(ctx, list, opts...)
		}}
	}
	getFails := func(target client.Object) interceptor.Funcs {
		return interceptor.Funcs{Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			switch obj.(type) {
			case *kubernetesimalv1alpha1.ControlPlane:
				if _, ok := target.(*kubernetesimalv1alpha1.ControlPlane); ok {
					return errInjected
				}
			case *corev1.Secret:
				if _, ok := target.(*corev1.Secret); ok {
					return errInjected
				}
			case *corev1.PersistentVolumeClaim:
				if _, ok := target.(*corev1.PersistentVolumeClaim); ok {
					return errInjected
				}
			}
			return c.Get(ctx, key, obj, opts...)
		}}
	}
	deleteFails := interceptor.Funcs{Delete: func(
		context.Context, client.WithWatch, client.Object, ...client.DeleteOption,
	) error {
		return errInjected
	}}

	for _, tc := range []struct {
		name  string
		funcs interceptor.Funcs
	}{
		{"the ControlPlane cannot be read", getFails(&kubernetesimalv1alpha1.ControlPlane{})},
		{"the WorkerNodeDeployments cannot be listed", listFails(&kubernetesimalv1alpha1.WorkerNodeDeploymentList{})},
		{"the WorkerNodeSets cannot be listed", listFails(&kubernetesimalv1alpha1.WorkerNodeSetList{})},
		{"the WorkerNodes cannot be listed", listFails(&kubernetesimalv1alpha1.WorkerNodeList{})},
		{"a WorkerNode cannot be deleted", deleteFails},
		{"the SSH key pair cannot be read", getFails(&corev1.Secret{})},
		{"the PersistentVolumeClaim of the boot image cannot be read", getFails(&corev1.PersistentVolumeClaim{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := deletedPool()
			pool.Spec.BootImage.PersistentVolumeClaim = &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: "image"}
			objects := []client.Object{pool}
			if tc.name == "a WorkerNode cannot be deleted" {
				objects = append(objects, &kubernetesimalv1alpha1.WorkerNode{ObjectMeta: metav1.ObjectMeta{
					Namespace: testNamespace,
					Name:      "pool-abc-xyz",
					Labels:    map[string]string{PoolLabel: pool.Name},
				}})
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
				WithInterceptorFuncs(tc.funcs).Build()
			r := &Reconciler{Client: c, Scheme: scheme}

			_, err := r.reconcileDeletion(ctx, pool)
			if !errors.Is(err, errInjected) {
				t.Fatalf("reconcileDeletion: err = %v, want the injected failure", err)
			}
			if controllererrors.ShouldRequeue(err) {
				t.Errorf("reconcileDeletion: err = %v is a RequeueError, which hides the failure", err)
			}
			var current kubernetesimalv1alpha1.NodePool
			if err := c.Get(ctx, client.ObjectKeyFromObject(pool), &current); err != nil {
				t.Fatalf("the NodePool object is gone: %v", err)
			}
			if !finalizer.HasFinalizer(&current) {
				t.Error("the finalizer was removed after a failure")
			}
		})
	}
}

// TestSetFinalizerOfAPoolThatIsGone checks that a NodePool object that is gone by the time the controller adds its
// finalizer ends the reconciliation without an error, and creates nothing for it.
func TestSetFinalizerOfAPoolThatIsGone(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	pool := deletedPool()
	pool.DeletionTimestamp = nil
	pool.Finalizers = nil

	if _, err := r.doReconcile(ctx, pool); err != nil {
		t.Fatalf("doReconcile: %v", err)
	}
	var secrets corev1.SecretList
	if err := c.List(ctx, &secrets); err != nil {
		t.Fatal(err)
	}
	if len(secrets.Items) != 0 {
		t.Errorf("the controller created %d Secrets for a NodePool object that is gone", len(secrets.Items))
	}
}
