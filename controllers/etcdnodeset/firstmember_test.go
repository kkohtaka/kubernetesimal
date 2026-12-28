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

package etcdnodeset

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
)

// TestTheEtcdNodeOfAMarkedSetIsTheFirstMember checks that the EtcdNodeSet controller marks the EtcdNode that it
// creates as the first member when the set says so outside its template (ETCD-028), or in its template, as a set that
// an earlier version made does (ETCD-069), and leaves it unmarked otherwise.
func TestTheEtcdNodeOfAMarkedSetIsTheFirstMember(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      bool
		template bool
		want     bool
	}{
		{name: "[ETCD-028] a set marked outside its template", set: true, want: true},
		{name: "[ETCD-028] a set without the mark", want: false},
		{name: "[ETCD-069] a set of an earlier version, marked in its template", template: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			set := &kubernetesimalv1alpha1.EtcdNodeSet{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd-set", UID: "set"},
				Spec: kubernetesimalv1alpha1.EtcdNodeSetSpec{
					Replicas:    ptr.To[int32](1),
					AsFirstNode: tc.set,
					Template: kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "etcd"}},
						Spec:       kubernetesimalv1alpha1.EtcdNodeSpec{Version: "3.5.1", AsFirstNode: tc.template},
					},
				},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(set).Build()
			exp := expectations.NewUIDTrackingControllerExpectations(expectations.NewControllerExpectations())

			if _, err := reconcileEtcdNodes(ctx, c, scheme, set, set.Spec.DeepCopy(), set.Status.DeepCopy(), exp); err != nil {
				t.Fatalf("reconcileEtcdNodes() returned an error: %v", err)
			}
			var nodes kubernetesimalv1alpha1.EtcdNodeList
			if err := c.List(ctx, &nodes, client.InNamespace("default")); err != nil {
				t.Fatal(err)
			}
			if len(nodes.Items) != 1 {
				t.Fatalf("the EtcdNodes are %d, want one", len(nodes.Items))
			}
			if got := nodes.Items[0].Spec.AsFirstNode; got != tc.want {
				t.Errorf("spec.asFirstNode of the EtcdNode = %v, want %v", got, tc.want)
			}
		})
	}
}
