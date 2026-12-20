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

package controlplane

import (
	"context"
	stderrors "errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
)

// These unit tests cover the errors of the API server during the deletion and the search for objects that are not
// owned. The requirements are claimed by the suite in test/envtest/controlplane.

// operatorFinalizer is the finalizer that the operator adds to the objects that it reconciles.
const operatorFinalizer = "kubernetesimal.kkohtaka.org/finalizer"

// deletingControlPlane returns a ControlPlane object that is being deleted and that has the operator's finalizer.
func deletingControlPlane() *kubernetesimalv1alpha1.ControlPlane {
	cp := newControlPlane()
	cp.Finalizers = []string{operatorFinalizer}
	cp.DeletionTimestamp = &metav1.Time{Time: metav1.Now().Time}
	return cp
}

func TestReconcileAddsTheFinalizer(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlane())
	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	var cp kubernetesimalv1alpha1.ControlPlane
	if err := r.Get(context.Background(), client.ObjectKeyFromObject(newControlPlane()), &cp); err != nil {
		t.Fatal(err)
	}
	if !finalizer.HasFinalizer(&cp) {
		t.Errorf("the finalizers are %v", cp.Finalizers)
	}
}

func TestReconcileFailsWhenTheFinalizerCannotBeChanged(t *testing.T) {
	failingPatch := interceptor.Funcs{
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return errInjected
		},
	}
	for name, cp := range map[string]*kubernetesimalv1alpha1.ControlPlane{
		"set":   newControlPlane(),
		"unset": deletingControlPlane(),
	} {
		t.Run(name, func(t *testing.T) {
			r := newReconciler(t, failingPatch, cp)
			if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
		})
	}
}

func TestReconcileFailsWhenAnObjectWithAnExpectedNameCannotBeRead(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{
		Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			if _, ok := obj.(*appsv1.Deployment); ok {
				return errInjected
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}, newControlPlane())
	if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
		t.Errorf("the reconciliation returned %v, want the error of the API server", err)
	}
}

func TestReconcileFailsWhenAnObjectCannotBeDeleted(t *testing.T) {
	cp := deletingControlPlane()
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-ca"}}
	if err := ctrl.SetControllerReference(cp, secret, newScheme(t)); err != nil {
		t.Fatal(err)
	}
	r := newReconciler(t, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errInjected
		},
	}, cp, secret)
	if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
		t.Errorf("the reconciliation returned %v, want the error of the API server", err)
	}
}

func TestReconcileRemovesTheFinalizerOnceEverythingIsGone(t *testing.T) {
	cp := deletingControlPlane()
	// A finalizer of the test keeps the object, so that the test can see that the operator's is gone.
	cp.Finalizers = append(cp.Finalizers, "test")
	r := newReconciler(t, interceptor.Funcs{}, cp)
	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	var current kubernetesimalv1alpha1.ControlPlane
	if err := r.Get(context.Background(), client.ObjectKeyFromObject(cp), &current); err != nil {
		t.Fatal(err)
	}
	if finalizer.HasFinalizer(&current) {
		t.Errorf("the finalizers are %v", current.Finalizers)
	}
}
