/*
MIT License

# Copyright (c) 2022 Kazumasa Kohtaka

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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// These unit tests cover what the envtest suite does not reach of the controller manager and the scheduler: the
// errors of the API server of the management cluster and objects in the way. The requirements are claimed by the
// suite in test/envtest/controlplane.

func TestReconcileStartsTheControllerManagerAndTheScheduler(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlaneWithEndpoint(), newReadyEtcd(), newEtcdAuthority(t))
	if result, err := reconcileAfterCheck(t, r); err != nil || result != (ctrl.Result{RequeueAfter: observeInterval}) {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
	for _, name := range []string{"cp-controller-manager", "cp-scheduler"} {
		var deployment appsv1.Deployment
		if err := r.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: name}, &deployment); err != nil {
			t.Fatal(err)
		}
		if !metav1.IsControlledBy(&deployment, newControlPlane()) {
			t.Errorf("%s is not controlled by the ControlPlane object: %v", name, deployment.OwnerReferences)
		}
	}
}

func TestReconcileWaitsForComponentsThatAreNotOwned(t *testing.T) {
	for _, name := range []string{"cp-controller-manager", "cp-scheduler"} {
		t.Run(name, func(t *testing.T) {
			theirs := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
			r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), newReadyEtcd(), newEtcdAuthority(t), theirs)
			if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
				t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
			}
		})
	}
}

func TestReconcileFailsOnTheControllerManagerAndTheScheduler(t *testing.T) {
	for _, name := range []string{"cp-controller-manager", "cp-scheduler"} {
		t.Run(name, func(t *testing.T) {
			funcs := interceptor.Funcs{
				Apply: func(
					ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption,
				) error {
					if deployment, ok := obj.(*appsv1ac.DeploymentApplyConfiguration); ok && *deployment.Name == name {
						return errInjected
					}
					return c.Apply(ctx, obj, opts...)
				},
			}
			r := newReconciler(t, funcs, newControlPlaneWithEndpoint(), newReadyEtcd(), newEtcdAuthority(t))
			if _, err := reconcileAfterCheck(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
		})
	}
}
