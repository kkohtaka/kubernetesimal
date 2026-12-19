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

package deployment

import (
	"context"
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

var errInjected = errors.New("injected")

// owner is the object that owns the Deployments of the tests.
var owner = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "owner", UID: "uid-owner"}}

func newClient(funcs interceptor.Funcs, objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(clientgoscheme.Scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(funcs).
		Build()
}

func deployment(controller *corev1.ConfigMap) *appsv1.Deployment {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "d"}}
	if controller != nil {
		d.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "v1", Kind: "ConfigMap", Name: controller.Name, UID: controller.UID,
			Controller: new(true),
		}}
	}
	return d
}

func desired(replicas int32) *appsv1ac.DeploymentApplyConfiguration {
	labels := map[string]string{"app": "d"}
	return appsv1ac.Deployment("d", "default").
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion("v1").WithKind("ConfigMap").WithName(owner.Name).WithUID(owner.UID).WithController(true)).
		WithSpec(appsv1ac.DeploymentSpec().
			WithReplicas(replicas).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(labels)).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(labels).
				WithSpec(corev1ac.PodSpec().WithContainers(corev1ac.Container().WithName("c").WithImage("i")))))
}

func TestGet(t *testing.T) {
	ctx := context.Background()

	t.Run("returns nil for a Deployment that does not exist", func(t *testing.T) {
		got, err := Get(ctx, newClient(interceptor.Funcs{}), owner, "d", "default")
		if got != nil || err != nil {
			t.Errorf("Get returned %v, %v", got, err)
		}
	})

	t.Run("returns a Deployment that the owner controls", func(t *testing.T) {
		got, err := Get(ctx, newClient(interceptor.Funcs{}, deployment(owner)), owner, "d", "default")
		if got == nil || err != nil {
			t.Errorf("Get returned %v, %v", got, err)
		}
	})

	t.Run("returns a NotOwnedError for a Deployment of someone else", func(t *testing.T) {
		_, err := Get(ctx, newClient(interceptor.Funcs{}, deployment(nil)), owner, "d", "default")
		if k8s_object.AsNotOwned(err) == nil {
			t.Errorf("Get returned %v, want a NotOwnedError", err)
		}
	})

	t.Run("returns the error of the API server", func(t *testing.T) {
		c := newClient(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return errInjected
			},
		})
		if _, err := Get(ctx, c, owner, "d", "default"); !errors.Is(err, errInjected) {
			t.Errorf("Get returned %v, want the error of the API server", err)
		}
	})
}

func TestApply(t *testing.T) {
	ctx := context.Background()

	t.Run("creates and updates a Deployment", func(t *testing.T) {
		c := newClient(interceptor.Funcs{})
		for _, replicas := range []int32{1, 3} {
			if err := Apply(ctx, c, owner, desired(replicas), "test"); err != nil {
				t.Fatal(err)
			}
			var got appsv1.Deployment
			if err := c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "d"}, &got); err != nil {
				t.Fatal(err)
			}
			if got.Spec.Replicas == nil || *got.Spec.Replicas != replicas {
				t.Errorf("spec.replicas is %v, want %d", got.Spec.Replicas, replicas)
			}
		}
	})

	t.Run("leaves a Deployment of someone else as it is", func(t *testing.T) {
		theirs := deployment(nil)
		c := newClient(interceptor.Funcs{}, theirs)
		if err := Apply(ctx, c, owner, desired(1), "test"); k8s_object.AsNotOwned(err) == nil {
			t.Errorf("Apply returned %v, want a NotOwnedError", err)
		}
		var got appsv1.Deployment
		if err := c.Get(ctx, client.ObjectKeyFromObject(theirs), &got); err != nil {
			t.Fatal(err)
		}
		if got.Spec.Replicas != nil || len(got.OwnerReferences) != 0 {
			t.Errorf("the Deployment of someone else was changed: %v", got)
		}
	})

	t.Run("refuses a Deployment without a name", func(t *testing.T) {
		if err := Apply(ctx, newClient(interceptor.Funcs{}), owner, &appsv1ac.DeploymentApplyConfiguration{},
			"test"); err == nil {
			t.Error("Apply succeeded without a name")
		}
	})

	t.Run("returns the error of the API server", func(t *testing.T) {
		c := newClient(interceptor.Funcs{
			Apply: func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error {
				return errInjected
			},
		})
		if err := Apply(ctx, c, owner, desired(1), "test"); !errors.Is(err, errInjected) {
			t.Errorf("Apply returned %v, want the error of the API server", err)
		}
	})
}
