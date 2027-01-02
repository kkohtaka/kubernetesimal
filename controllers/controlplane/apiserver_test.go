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
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
)

// These unit tests cover what the envtest suite does not reach of the API server and its endpoint: the errors of the
// API server of the management cluster, objects in the way, and a Deployment that outlives its Etcd object. The
// requirements are claimed by the suite in test/envtest/controlplane.

func getDeployment(t *testing.T, c client.Client) (*appsv1.Deployment, error) {
	t.Helper()
	var deployment appsv1.Deployment
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "cp-apiserver"}, &deployment)
	return &deployment, err
}

func TestReconcileStartsTheAPIServer(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlaneWithEndpoint(), newReadyEtcd(), newEtcdAuthority(t))
	if result, err := reconcileAfterCheck(t, r); err != nil || result != (ctrl.Result{RequeueAfter: observeInterval}) {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if got := etcdAuthorityOfDeployment(deployment); got == nil || got.Name != "ca-etcd" ||
		got.Key != corev1.TLSCertKey {
		t.Errorf("the Deployment mounts the etcd authority %v", got)
	}
	if !metav1.IsControlledBy(deployment, newControlPlane()) {
		t.Errorf("the Deployment is not controlled by the ControlPlane object: %v", deployment.OwnerReferences)
	}
}

// TestReconcileKeepsTheAPIServerWithoutTheEtcdObject checks that the Deployment is updated with the authority that it
// was started with, once the Etcd object is gone.
func TestReconcileKeepsTheAPIServerWithoutTheEtcdObject(t *testing.T) {
	// The fake API server applies a part of the specification of a ControlPlane object as the whole of it, which the
	// real one does not, so the endpoint is written already and the test does not apply it.
	cp := newControlPlane()
	cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: endpointHost(cp), Port: apiServerPort}
	r := newReconciler(t, interceptor.Funcs{}, cp, newReadyEtcd(), newEtcdAuthority(t))
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := r.Delete(ctx, newReadyEtcd()); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, client.ObjectKeyFromObject(cp), cp); err != nil {
		t.Fatal(err)
	}
	cp.Spec.Replicas = new(int32(3))
	if err := r.Update(ctx, cp); err != nil {
		t.Fatal(err)
	}
	if result, err := reconcile(t, r); err != nil || result != (ctrl.Result{RequeueAfter: observeInterval}) {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if got := etcdAuthorityOfDeployment(deployment); got == nil || got.Name != "ca-etcd" {
		t.Errorf("the Deployment mounts the etcd authority %v", got)
	}
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 3 {
		t.Errorf("spec.replicas of the Deployment is %v, want 3", deployment.Spec.Replicas)
	}

	t.Run("and waits for it when the etcd client certificate is gone", func(t *testing.T) {
		if err := r.Delete(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp" + etcdClientSuffix},
		}); err != nil {
			t.Fatal(err)
		}
		if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
			t.Errorf("the reconciliation returned %v, %v, want a requeue", result, err)
		}
	})
}

func TestEtcdAuthorityOfDeployment(t *testing.T) {
	for name, volumes := range map[string][]corev1.Volume{
		"no volume":         nil,
		"another volume":    {{Name: "other", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{}}}},
		"not from a Secret": {{Name: etcdAuthorityVolume}},
		"every key mounted": {{Name: etcdAuthorityVolume, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "s"}}}},
	} {
		deployment := &appsv1.Deployment{}
		deployment.Spec.Template.Spec.Volumes = volumes
		if got := etcdAuthorityOfDeployment(deployment); got != nil {
			t.Errorf("%s: the authority is %v, want none", name, got)
		}
	}
}

func TestReconcileWaitsForObjectsThatAreNotOwned(t *testing.T) {
	for name, theirs := range map[string]client.Object{
		"the Service":    &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-apiserver"}},
		"the Deployment": &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-apiserver"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), newReadyEtcd(), newEtcdAuthority(t), theirs)
			if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
				t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
			}
			if _, ok := theirs.(*corev1.Service); ok {
				if _, err := getDeployment(t, r.Client); err == nil {
					t.Error("the Deployment was created while the Service is in the way")
				}
			}
		})
	}
}

// isControlPlane returns whether an apply configuration is the one of a ControlPlane object.
func isControlPlane(obj runtime.ApplyConfiguration) bool {
	_, ok := obj.(*ac.ControlPlaneApplyConfiguration)
	return ok
}

func TestReconcileFailsOnTheAPIServer(t *testing.T) {
	failApply := func(match func(runtime.ApplyConfiguration) bool) interceptor.Funcs {
		return interceptor.Funcs{
			Apply: func(
				ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption,
			) error {
				if match(obj) {
					return errInjected
				}
				return c.Apply(ctx, obj, opts...)
			},
		}
	}
	for name, funcs := range map[string]interceptor.Funcs{
		"writing the endpoint":    failApply(isControlPlane),
		"applying the Deployment": failApply(func(obj runtime.ApplyConfiguration) bool { return !isControlPlane(obj) }),
		"getting the Deployment": {
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
				opts ...client.GetOption,
			) error {
				if _, ok := obj.(*appsv1.Deployment); ok {
					return errInjected
				}
				return c.Get(ctx, key, obj, opts...)
			},
		},
		"creating the Service": {
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Service); ok {
					return errInjected
				}
				return c.Create(ctx, obj, opts...)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The endpoint is written in the first pass, before the check of CP-235, and the other objects after it.
			cp := newControlPlaneWithEndpoint()
			if name == "writing the endpoint" {
				cp = newControlPlane()
			}
			r := newReconciler(t, funcs, cp, newReadyEtcd(), newEtcdAuthority(t))
			if _, err := reconcileAfterCheck(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
		})
	}
}
