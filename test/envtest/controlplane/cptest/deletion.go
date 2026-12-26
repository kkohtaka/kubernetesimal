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

package cptest

import (
	"context"

	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// The states of an object during a deletion.
const (
	Absent   = "absent"
	Deleting = "deleting"
	Present  = "present"
)

// StateOf returns a function that tells whether an object exists, is being deleted, or is gone. obj names the object,
// and is overwritten with what is read.
func StateOf(ctx context.Context, obj client.Object) func() (string, error) {
	return func() (string, error) {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			if apierrors.IsNotFound(err) {
				return Absent, nil
			}
			return "", err
		}
		if !obj.GetDeletionTimestamp().IsZero() {
			return Deleting, nil
		}
		return Present, nil
	}
}

// DeploymentNamed returns a Deployment that names one of a namespace.
func DeploymentNamed(namespace, name string) client.Object {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// FirstControlPlane returns a ControlPlane object that names the ControlPlane object "first" of a namespace.
func FirstControlPlane(namespace string) client.Object {
	return &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"}}
}

// SetFinalizer adds HoldFinalizer to an object, or removes it.
func SetFinalizer(ctx context.Context, obj client.Object, held bool) {
	gomega.EventuallyWithOffset(1, func() error {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return err
		}
		if held {
			controllerutil.AddFinalizer(obj, HoldFinalizer)
		} else {
			controllerutil.RemoveFinalizer(obj, HoldFinalizer)
		}
		return harness.K8sClient.Update(ctx, obj)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// DeleteControlPlane deletes the ControlPlane object "first".
func DeleteControlPlane(ctx context.Context, namespace string) {
	gomega.ExpectWithOffset(1, harness.K8sClient.Delete(ctx, FirstControlPlane(namespace))).To(gomega.Succeed())
}
