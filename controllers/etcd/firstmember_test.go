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

package etcd

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestReconcileEtcdNodeDeploymentMarksTheFirstMemberOutsideTheTemplate checks that the Etcd controller says whether
// the member that is created is the first one in the field asFirstNode of the EtcdNodeDeployment, and never in its
// template, so that the template, and with it the EtcdNodeSet, stays the same when the cluster becomes ready for the
// first time (ETCD-028).
func TestReconcileEtcdNodeDeploymentMarksTheFirstMemberOutsideTheTemplate(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	e := &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd", UID: "etcd"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:  ptr.To("3.5.1"),
			Replicas: ptr.To[int32](3),
		},
	}
	ref := func(name string) *corev1.SecretKeySelector {
		return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "k"}
	}
	status := &kubernetesimalv1alpha1.EtcdStatus{
		CACertificateRef:     ref("ca"),
		CAPrivateKeyRef:      ref("ca"),
		ClientCertificateRef: ref("client"),
		ClientPrivateKeyRef:  ref("client"),
		SSHPrivateKeyRef:     ref("ssh"),
		SSHPublicKeyRef:      ref("ssh"),
		ServiceRef:           &corev1.LocalObjectReference{Name: "etcd"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(e).Build()

	before, err := reconcileEtcdNodeDeployment(ctx, c, scheme, e, &e.Spec, status)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("[ETCD-028] before the first readiness, one replica marked as the first member, outside the template",
		func(t *testing.T) {
			if !before.Spec.AsFirstNode {
				t.Error("spec.asFirstNode of the EtcdNodeDeployment is false before the cluster has been ready")
			}
			if before.Spec.Template.Spec.AsFirstNode {
				t.Error("the template of the EtcdNodeDeployment has asFirstNode: true")
			}
			if got := ptr.Deref(before.Spec.Replicas, 0); got != 1 {
				t.Errorf("spec.replicas of the EtcdNodeDeployment is %d before the cluster has been ready, want 1", got)
			}
		})

	status.Initialization = &kubernetesimalv1alpha1.EtcdInitializationStatus{BecameReady: ptr.To(true)}
	after, err := reconcileEtcdNodeDeployment(ctx, c, scheme, e, &e.Spec, status)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("[ETCD-028] after the first readiness, spec.replicas without the mark, and the same template",
		func(t *testing.T) {
			if after.Spec.AsFirstNode {
				t.Error("spec.asFirstNode of the EtcdNodeDeployment is true after the cluster has been ready")
			}
			if got := ptr.Deref(after.Spec.Replicas, 0); got != 3 {
				t.Errorf("spec.replicas of the EtcdNodeDeployment is %d, want 3", got)
			}
			if !equality.Semantic.DeepEqual(before.Spec.Template, after.Spec.Template) {
				t.Errorf("the template changed from %+v to %+v", before.Spec.Template, after.Spec.Template)
			}
		})
}
