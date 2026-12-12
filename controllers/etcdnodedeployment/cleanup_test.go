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

package etcdnodedeployment

import (
	"context"
	"slices"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestReconcileEtcdNodeSetsCleansUpOnTheStatusItComputes covers
// https://github.com/kkohtaka/kubernetesimal/issues/398. The status that an earlier reconcile stored still counts the
// replica of an old EtcdNodeSet that has since gone to zero. A change of the status of the deployment does not
// reconcile it again, so the reconcile that sees the old set at zero has to remove the old sets beyond the revision
// history limit itself.
func TestReconcileEtcdNodeSetsCleansUpOnTheStatusItComputes(t *testing.T) {
	ctx := context.Background()
	const namespace = "default"

	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	template := kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "etcd"}},
		Spec:       kubernetesimalv1alpha1.EtcdNodeSpec{Version: "3.5.7"},
	}
	deployment := &kubernetesimalv1alpha1.EtcdNodeDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd", UID: "deployment", Generation: 2},
		Spec: kubernetesimalv1alpha1.EtcdNodeDeploymentSpec{
			Replicas:             ptr.To[int32](1),
			RevisionHistoryLimit: ptr.To[int32](1),
			Selector:             metav1.SetAsLabelSelector(template.Labels),
			Template:             template,
		},
	}
	// The stored status is from the reconcile before the old EtcdNodeSet went to zero.
	staleStatus := kubernetesimalv1alpha1.EtcdNodeDeploymentStatus{
		ObservedGeneration: 2,
		Replicas:           2,
		UpdatedReplicas:    1,
		ReadyReplicas:      2,
		AvailableReplicas:  2,
		Revision:           ptr.To[int64](3),
	}

	controllerRef := *metav1.NewControllerRef(deployment, kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeDeployment"))
	newSetOf := func(name string, uid types.UID, revision, created int, version string, replicas int32) *kubernetesimalv1alpha1.EtcdNodeSet {
		setTemplate := *template.DeepCopy()
		setTemplate.Spec.Version = version
		return &kubernetesimalv1alpha1.EtcdNodeSet{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:         namespace,
				Name:              name,
				UID:               uid,
				Generation:        1,
				CreationTimestamp: metav1.Unix(int64(created), 0),
				Annotations:       map[string]string{RevisionAnnotation: strconv.Itoa(revision)},
				OwnerReferences:   []metav1.OwnerReference{controllerRef},
			},
			Spec: kubernetesimalv1alpha1.EtcdNodeSetSpec{
				Replicas: ptr.To(replicas),
				Selector: metav1.SetAsLabelSelector(template.Labels),
				Template: setTemplate,
			},
			Status: kubernetesimalv1alpha1.EtcdNodeSetStatus{
				Replicas:           replicas,
				ActiveReplicas:     replicas,
				ReadyReplicas:      replicas,
				AvailableReplicas:  replicas,
				ObservedGeneration: 1,
			},
		}
	}
	oldest := newSetOf("etcd-oldest", "oldest", 1, 1, "3.5.1", 0)
	previous := newSetOf("etcd-previous", "previous", 2, 2, "3.5.6", 0)
	current := newSetOf("etcd-current", "current", 3, 3, "3.5.7", 1)
	node := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      "etcd-current-node",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(current, kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeSet")),
			},
		},
		Status: kubernetesimalv1alpha1.EtcdNodeStatus{
			Conditions: []kubernetesimalv1alpha1.EtcdNodeCondition{
				{Type: kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, Status: corev1.ConditionTrue},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(deployment, oldest, previous, current, node).
		WithStatusSubresource(&kubernetesimalv1alpha1.EtcdNodeDeployment{}, &kubernetesimalv1alpha1.EtcdNodeSet{}).
		Build()

	status, err := reconcileEtcdNodeSets(ctx, c, deployment, deployment.Spec.DeepCopy(), staleStatus.DeepCopy())
	if err != nil {
		t.Fatalf("reconcileEtcdNodeSets() returned an error: %v", err)
	}
	if !deploymentComplete(deployment, &deployment.Spec, status) {
		t.Fatalf("reconcileEtcdNodeSets() returned a status of a deployment that is not complete: %+v", status)
	}

	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	if err := c.List(ctx, &sets, client.InNamespace(namespace)); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range sets.Items {
		names = append(names, sets.Items[i].Name)
	}
	if len(names) != 2 || !slices.Contains(names, current.Name) || !slices.Contains(names, previous.Name) {
		t.Errorf("EtcdNodeSets after the reconcile = %v, want %q and %q", names, current.Name, previous.Name)
	}
}
