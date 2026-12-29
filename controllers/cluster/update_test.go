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

package cluster

import (
	"context"
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
)

// These unit tests cover how the controller answers the errors of the API server when it writes or deletes a child,
// which the envtests reach only by a race. The envtests of test/envtest/clusters show the writes themselves.

var errInjected = errors.New("injected failure")

var groupResource = schema.GroupResource{Group: kubernetesimalv1alpha1.GroupVersion.Group, Resource: "nodepools"}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func testCluster() *kubernetesimalv1alpha1.Cluster {
	return &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web", UID: "uid-web"},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{Version: "3.6.18", Replicas: ptr.To[int32](1)},
			NodePools: []kubernetesimalv1alpha1.ClusterNodePoolSpec{
				{Name: "workers", Replicas: ptr.To[int32](1)},
			},
		},
	}
}

func uidMismatch() error {
	return apierrors.NewInvalid(schema.GroupKind{Group: groupResource.Group, Kind: "NodePool"}, "web-workers",
		field.ErrorList{field.Invalid(field.NewPath("metadata", "uid"), "uid-new", "field is immutable")})
}

func TestUpdateAnswersErrors(t *testing.T) {
	otherInvalid := apierrors.NewInvalid(schema.GroupKind{Group: groupResource.Group, Kind: "NodePool"},
		"web-workers", field.ErrorList{field.Invalid(field.NewPath("spec", "replicas"), -1, "must be positive")})
	for _, tc := range []struct {
		name    string
		err     error
		requeue bool
	}{
		{"an object that was replaced", uidMismatch(), true},
		{"an object that is gone", apierrors.NewConflict(groupResource, "web-workers", errInjected), true},
		{"an object that is not found", apierrors.NewNotFound(groupResource, "web-workers"), true},
		{"another invalid write", otherInvalid, false},
		{"another failure", errInjected, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cluster := testCluster()
			existing := NodePool(cluster, &cluster.Spec.NodePools[0])
			existing.UID = "uid-old"
			existing.Spec.Replicas = ptr.To[int32](5)
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithInterceptorFuncs(interceptor.Funcs{
				Apply: func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error {
					return tc.err
				},
			}).Build()
			r := &Reconciler{Client: c, Scheme: c.Scheme()}

			err := r.update(ctx, &expected{
				kind:     "NodePool",
				object:   NodePool(cluster, &cluster.Spec.NodePools[0]),
				state:    childOwned,
				existing: existing,
			})
			if err == nil {
				t.Fatal("update succeeded")
			}
			if got := controllererrors.ShouldRequeue(err); got != tc.requeue {
				t.Fatalf("ShouldRequeue(%v) = %v, want %v", err, got, tc.requeue)
			}
		})
	}
}

func TestUpdateWritesNothingForAMatchingChild(t *testing.T) {
	cluster := testCluster()
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithInterceptorFuncs(interceptor.Funcs{
		Apply: func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error {
			return errInjected
		},
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return errInjected
		},
	}).Build()
	r := &Reconciler{Client: c, Scheme: c.Scheme()}
	for _, desired := range Children(cluster) {
		existing := desired.DeepCopyObject().(client.Object)
		if cp, ok := existing.(*kubernetesimalv1alpha1.ControlPlane); ok {
			cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: "10.0.0.1", Port: 6443}
		}
		if err := r.update(context.Background(), &expected{object: desired, existing: existing}); err != nil {
			t.Errorf("%T: update wrote: %v", desired, err)
		}
	}
}

func TestMergePatchAnswersAConflict(t *testing.T) {
	cluster := testCluster()
	existing := Etcd(cluster)
	existing.Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return apierrors.NewConflict(groupResource, "web", errInjected)
		},
	}).Build()
	r := &Reconciler{Client: c, Scheme: c.Scheme()}
	err := r.update(context.Background(), &expected{kind: "Etcd", object: Etcd(cluster), existing: existing})
	if !controllererrors.ShouldRequeue(err) {
		t.Fatalf("update returned %v, want a requeue", err)
	}
}

func TestIsUIDMismatch(t *testing.T) {
	noDetails := &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonInvalid, Code: 422}}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"metadata.uid", uidMismatch(), true},
		{"invalid without details", noDetails, false},
		{"a conflict", apierrors.NewConflict(groupResource, "web", errInjected), false},
	} {
		if got := isUIDMismatch(tc.err); got != tc.want {
			t.Errorf("%s: isUIDMismatch = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDeleteRemovedPoolsAnswersErrors(t *testing.T) {
	removed := func(cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.NodePool {
		pool := NodePool(cluster, &kubernetesimalv1alpha1.ClusterNodePoolSpec{Name: "old"})
		pool.UID = "uid-old"
		pool.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name,
			UID: cluster.UID, Controller: ptr.To(true),
		}}
		return pool
	}
	for _, tc := range []struct {
		name    string
		funcs   interceptor.Funcs
		wantErr bool
		requeue bool
	}{
		{"a pool that is gone", interceptor.Funcs{
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				return apierrors.NewNotFound(groupResource, "web-old")
			},
		}, false, false},
		{"a pool that was replaced", interceptor.Funcs{
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				return apierrors.NewConflict(groupResource, "web-old", errInjected)
			},
		}, true, true},
		{"a failed delete", interceptor.Funcs{
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				return errInjected
			},
		}, true, false},
		{"a failed list", interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return errInjected
			},
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := testCluster()
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(removed(cluster)).
				WithInterceptorFuncs(tc.funcs).Build()
			r := &Reconciler{Client: c, Scheme: c.Scheme()}
			err := r.deleteRemovedPools(context.Background(), cluster)
			if (err != nil) != tc.wantErr {
				t.Fatalf("deleteRemovedPools returned %v", err)
			}
			if err != nil && controllererrors.ShouldRequeue(err) != tc.requeue {
				t.Fatalf("ShouldRequeue(%v) = %v, want %v", err, !tc.requeue, tc.requeue)
			}
		})
	}
}

func TestMethodFor(t *testing.T) {
	cluster := testCluster()
	cluster.Spec.ControlPlane.Replicas = ptr.To[int32](2)
	cluster.Spec.Etcd.BootImage = kubernetesimalv1alpha1.BootImage{
		ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: "etcd"},
	}
	cluster.Spec.NodePools[0].BootImage = kubernetesimalv1alpha1.BootImage{
		ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: "node"},
	}
	pvc := kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: "image"},
	}
	for _, tc := range []struct {
		name   string
		change func(client.Object)
		want   writeMethod
	}{
		{"an Etcd object as the table gives it", func(client.Object) {}, writeNone},
		{"an Etcd object with other replicas", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.Etcd).Spec.Replicas = ptr.To[int32](3)
		}, writeApply},
		{"an Etcd object with a data disk", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.Etcd).Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{}
		}, writeMergePatch},
		{"an Etcd object that boots from a PersistentVolumeClaim", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.Etcd).Spec.BootImage = pvc.DeepCopy()
		}, writeMergePatch},
		{"a ControlPlane object with its endpoint", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.ControlPlane).Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{
				Host: "10.0.0.1", Port: 6443,
			}
		}, writeNone},
		{"a ControlPlane object with other replicas", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.ControlPlane).Spec.Replicas = ptr.To[int32](5)
		}, writeApply},
		{"a NodePool object that boots from a PersistentVolumeClaim", func(o client.Object) {
			o.(*kubernetesimalv1alpha1.NodePool).Spec.BootImage = pvc
		}, writeMergePatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var desired client.Object
			switch {
			case strings.Contains(tc.name, "Etcd"):
				desired = Etcd(cluster)
			case strings.Contains(tc.name, "ControlPlane"):
				desired = ControlPlane(cluster)
			default:
				desired = NodePool(cluster, &cluster.Spec.NodePools[0])
			}
			existing := desired.DeepCopyObject().(client.Object)
			tc.change(existing)
			got, err := methodFor(existing, desired)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("methodFor = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergePatchRemovesTheOtherMemberOfAUnion(t *testing.T) {
	ctx := context.Background()
	cluster := testCluster()
	cluster.Spec.NodePools[0].BootImage = kubernetesimalv1alpha1.BootImage{
		ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: "node"},
	}
	existing := NodePool(cluster, &cluster.Spec.NodePools[0])
	existing.Spec.BootImage = kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: "image"},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(existing).Build()
	if err := c.Get(ctx, client.ObjectKeyFromObject(existing), existing); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: c.Scheme()}
	desired := NodePool(cluster, &cluster.Spec.NodePools[0])
	if err := r.update(ctx, &expected{kind: "NodePool", object: desired, existing: existing}); err != nil {
		t.Fatal(err)
	}
	var stored kubernetesimalv1alpha1.NodePool
	if err := c.Get(ctx, client.ObjectKeyFromObject(existing), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.BootImage.PersistentVolumeClaim != nil || stored.Spec.BootImage.ContainerDisk == nil {
		t.Fatalf("spec.bootImage = %+v", stored.Spec.BootImage)
	}
}
