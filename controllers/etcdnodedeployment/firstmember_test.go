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

package etcdnodedeployment

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// firstMemberFixture is an EtcdNodeDeployment of the template of one cluster, in a fake API server.
type firstMemberFixture struct {
	t          *testing.T
	c          client.Client
	deployment *kubernetesimalv1alpha1.EtcdNodeDeployment
}

func newFirstMemberFixture(t *testing.T, objects ...client.Object) *firstMemberFixture {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	deployment := &kubernetesimalv1alpha1.EtcdNodeDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd", UID: "deployment", Generation: 1},
		Spec: kubernetesimalv1alpha1.EtcdNodeDeploymentSpec{
			Replicas:             ptr.To[int32](1),
			RevisionHistoryLimit: ptr.To[int32](1),
			Template: kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "etcd"}},
				Spec:       kubernetesimalv1alpha1.EtcdNodeSpec{Version: "3.5.1"},
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(append([]client.Object{deployment}, objects...)...).
		WithStatusSubresource(&kubernetesimalv1alpha1.EtcdNodeDeployment{}, &kubernetesimalv1alpha1.EtcdNodeSet{}).
		Build()
	return &firstMemberFixture{t: t, c: c, deployment: deployment}
}

// reconcile reconciles the EtcdNodeSets of the deployment with the given replicas and mark, and returns the sets.
func (f *firstMemberFixture) reconcile(replicas int32, first bool) []kubernetesimalv1alpha1.EtcdNodeSet {
	f.t.Helper()
	spec := f.deployment.Spec.DeepCopy()
	spec.Replicas = ptr.To(replicas)
	spec.AsFirstNode = first
	if _, err := reconcileEtcdNodeSets(context.Background(), f.c, f.deployment, spec,
		&kubernetesimalv1alpha1.EtcdNodeDeploymentStatus{}); err != nil {
		f.t.Fatalf("reconcileEtcdNodeSets() returned an error: %v", err)
	}
	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	if err := f.c.List(context.Background(), &sets); err != nil {
		f.t.Fatal(err)
	}
	return sets.Items
}

// addNode adds an EtcdNode to an EtcdNodeSet, ready or not.
func (f *firstMemberFixture) addNode(set *kubernetesimalv1alpha1.EtcdNodeSet, name string, ready bool) {
	f.t.Helper()
	node := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: set.Namespace,
			Name:      name,
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(set, kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeSet")),
			},
		},
	}
	node.Status.WithReady(1, ready, "").DeepCopyInto(&node.Status)
	if err := f.c.Create(context.Background(), node); err != nil {
		f.t.Fatal(err)
	}
}

// TestTheMarkOfTheFirstMemberGoesToTheNewEtcdNodeSet checks that the EtcdNodeDeployment controller gives the new
// EtcdNodeSet the mark of the first member of the deployment, outside the template, so that the set stays the same
// when the mark goes, and that it leaves old sets alone (ETCD-028).
func TestTheMarkOfTheFirstMemberGoesToTheNewEtcdNodeSet(t *testing.T) {
	f := newFirstMemberFixture(t)

	sets := f.reconcile(1, true)
	t.Run("[ETCD-028] the new EtcdNodeSet is created with the mark and one replica", func(t *testing.T) {
		if len(sets) != 1 {
			t.Fatalf("the EtcdNodeSets are %d, want one", len(sets))
		}
		if !sets[0].Spec.AsFirstNode {
			t.Error("spec.asFirstNode of the new EtcdNodeSet is false")
		}
		if sets[0].Spec.Template.Spec.AsFirstNode {
			t.Error("the template of the new EtcdNodeSet has asFirstNode: true")
		}
		if got := ptr.Deref(sets[0].Spec.Replicas, 0); got != 1 {
			t.Errorf("spec.replicas of the new EtcdNodeSet is %d, want 1", got)
		}
	})
	first := sets[0]
	f.addNode(&first, "first", true)

	sets = f.reconcile(3, false)
	t.Run("[ETCD-028] the same EtcdNodeSet grows without the mark once the cluster has been ready", func(t *testing.T) {
		if len(sets) != 1 || sets[0].Name != first.Name {
			t.Fatalf("the EtcdNodeSets are %v, want only %s", sets, first.Name)
		}
		if sets[0].Spec.AsFirstNode {
			t.Error("spec.asFirstNode of the EtcdNodeSet is still true")
		}
		if got := ptr.Deref(sets[0].Spec.Replicas, 0); got != 2 {
			t.Errorf("spec.replicas of the EtcdNodeSet is %d, want 2", got)
		}
	})

	sets = f.reconcile(2, true)
	t.Run("[ETCD-028] the mark is written alone when the replicas stay", func(t *testing.T) {
		if len(sets) != 1 || sets[0].Name != first.Name {
			t.Fatalf("the EtcdNodeSets are %v, want only %s", sets, first.Name)
		}
		if !sets[0].Spec.AsFirstNode {
			t.Error("spec.asFirstNode of the EtcdNodeSet is false")
		}
		if got := ptr.Deref(sets[0].Spec.Replicas, 0); got != 2 {
			t.Errorf("spec.replicas of the EtcdNodeSet is %d, want 2", got)
		}
	})
}

// TestAnOldEtcdNodeSetKeepsWhatAnEarlierVersionWrote checks that the EtcdNodeDeployment controller does not write the
// mark of the first member into an old EtcdNodeSet, such as the one that an earlier version made with asFirstNode in
// its template, which is an old set after the upgrade (ETCD-069).
func TestAnOldEtcdNodeSetKeepsWhatAnEarlierVersionWrote(t *testing.T) {
	old := &kubernetesimalv1alpha1.EtcdNodeSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   "default",
			Name:        "etcd-earlier",
			UID:         "earlier",
			Labels:      map[string]string{"app": "etcd"},
			Annotations: map[string]string{RevisionAnnotation: "1"},
		},
		Spec: kubernetesimalv1alpha1.EtcdNodeSetSpec{
			Replicas: ptr.To[int32](1),
			Template: kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "etcd"}},
				Spec:       kubernetesimalv1alpha1.EtcdNodeSpec{Version: "3.5.1", AsFirstNode: true},
			},
		},
	}
	f := newFirstMemberFixture(t)
	old.OwnerReferences = []metav1.OwnerReference{
		*metav1.NewControllerRef(f.deployment, kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeDeployment")),
	}
	if err := f.c.Create(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	f.addNode(old, "earlier-first", false)

	sets := f.reconcile(1, true)
	t.Run("[ETCD-069] a new EtcdNodeSet with the mark is made, and the old one is not marked", func(t *testing.T) {
		if len(sets) != 2 {
			t.Fatalf("the EtcdNodeSets are %v, want the old one and a new one", sets)
		}
		for _, set := range sets {
			switch set.Name {
			case old.Name:
				if set.Spec.AsFirstNode {
					t.Error("spec.asFirstNode of the old EtcdNodeSet was written")
				}
			default:
				if !set.Spec.AsFirstNode {
					t.Error("spec.asFirstNode of the new EtcdNodeSet is false")
				}
				if set.Spec.Template.Spec.AsFirstNode {
					t.Error("the template of the new EtcdNodeSet has asFirstNode: true")
				}
			}
		}
	})
}

// TestMayRemoveFromReadsTheMarkOfTheDeployment checks that the exemption of a cluster that has not been ready reads
// the mark of the first member of the EtcdNodeDeployment, and no longer the template of the new EtcdNodeSet
// (ETCD-064, ETCD-065).
func TestMayRemoveFromReadsTheMarkOfTheDeployment(t *testing.T) {
	notReady := &etcdNodeCounts{active: 1}
	marked := &kubernetesimalv1alpha1.EtcdNodeSet{}
	marked.Spec.Template.Spec.AsFirstNode = true

	for _, tc := range []struct {
		name  string
		first bool
		set   *kubernetesimalv1alpha1.EtcdNodeSet
		want  bool
	}{
		{name: "a deployment with the mark", first: true, set: &kubernetesimalv1alpha1.EtcdNodeSet{}, want: true},
		{name: "a deployment without the mark", first: false, set: &kubernetesimalv1alpha1.EtcdNodeSet{}, want: false},
		{name: "a new set whose template has the mark, of a deployment without it", first: false, set: marked,
			want: false},
	} {
		t.Run("[ETCD-065] "+tc.name, func(t *testing.T) {
			spec := &kubernetesimalv1alpha1.EtcdNodeDeploymentSpec{Replicas: ptr.To[int32](1), AsFirstNode: tc.first}
			if got := mayRemoveFrom(spec, tc.set, notReady, 0); got != tc.want {
				t.Errorf("mayRemoveFrom() = %v, want %v", got, tc.want)
			}
		})
	}
}
