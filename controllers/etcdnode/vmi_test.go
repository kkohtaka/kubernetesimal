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

package etcdnode

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

// The tests below pin how the virtual machine of a member is deleted with its EtcdNode. The requirements that it serves
// are claimed by the tests in envtest.

// vmiClients returns a client that reads from the API server, and one that reads from a cache that has not seen any
// VirtualMachineInstance yet. Both serve the objects. deleteErr, when set, is what a request to delete one returns.
// deleted records the requests to delete one, with the objects that they were made with.
func vmiClients(
	t *testing.T, deleteErr error, objects ...client.Object,
) (api client.Client, cached client.Client, deleted *[]*kubevirtv1.VirtualMachineInstance) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubevirtv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	deleted = &[]*kubevirtv1.VirtualMachineInstance{}
	api = fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if vmi, ok := obj.(*kubevirtv1.VirtualMachineInstance); ok {
					*deleted = append(*deleted, vmi.DeepCopy())
				}
				if deleteErr != nil {
					return deleteErr
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).
		Build()
	cached = interceptor.NewClient(api.(client.WithWatch), interceptor.Funcs{
		Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			if _, ok := obj.(*kubevirtv1.VirtualMachineInstance); ok {
				return apierrors.NewNotFound(schema.GroupResource{Group: "kubevirt.io", Resource: "virtualmachineinstances"},
					key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	return api, cached, deleted
}

func TestFinalizeVirtualMachineInstance(t *testing.T) {
	node, _, _ := testEtcdNode()
	machine := func() *kubevirtv1.VirtualMachineInstance {
		return &kubevirtv1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testNamespace,
				Name:      newVirtualMachineInstanceName(node),
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: kubernetesimalv1alpha1.GroupVersion.String(),
						Kind:       "EtcdNode",
						Name:       node.Name,
						UID:        node.UID,
						Controller: ptr.To(true),
					},
				},
			},
		}
	}
	// finalize finalizes the machine until it is done, and returns the status and the requeues before that.
	finalize := func(
		t *testing.T, api, cached client.Client, status *kubernetesimalv1alpha1.EtcdNodeStatus,
	) (*kubernetesimalv1alpha1.EtcdNodeStatus, int) {
		t.Helper()
		for requeues := 0; requeues < 3; requeues++ {
			newStatus, err := finalizeVirtualMachineInstance(context.Background(), api, cached, node, status)
			if err == nil {
				return newStatus, requeues
			}
			if !errors.ShouldRequeue(err) {
				t.Fatalf("pass %d: %v", requeues, err)
			}
			status = newStatus
		}
		t.Fatal("the machine was not finalized")
		return nil, 0
	}
	// checkDeleted checks that the machine is gone, and that it was deleted once, with its owner.
	checkDeleted := func(
		t *testing.T, api client.Client, deleted []*kubevirtv1.VirtualMachineInstance,
		status *kubernetesimalv1alpha1.EtcdNodeStatus, requeues int,
	) {
		t.Helper()
		if requeues == 0 {
			t.Error("the EtcdNode was let go before the machine was gone")
		}
		var vmi kubevirtv1.VirtualMachineInstance
		if err := api.Get(context.Background(), client.ObjectKeyFromObject(machine()), &vmi); !apierrors.IsNotFound(err) {
			t.Errorf("the machine is still there, or cannot be read: %v", err)
		}
		if len(deleted) != 1 || len(deleted[0].OwnerReferences) != 1 || deleted[0].OwnerReferences[0].Name != node.Name {
			t.Errorf("the machine was deleted with %v, want once with its owner", deleted)
		}
		if status.VirtualMachineInstanceRef != nil {
			t.Errorf("the status still names the machine %v", status.VirtualMachineInstanceRef)
		}
	}

	t.Run("the machine is deleted when neither the status nor the cache knows it", func(t *testing.T) {
		// The machine was created by the reconcile before this one, and the cache has seen neither it nor the
		// status that names it.
		api, cached, deleted := vmiClients(t, nil, machine())
		status, requeues := finalize(t, api, cached, &kubernetesimalv1alpha1.EtcdNodeStatus{})
		checkDeleted(t, api, *deleted, status, requeues)
	})

	t.Run("the machine named in the status is deleted", func(t *testing.T) {
		api, cached, deleted := vmiClients(t, nil, machine())
		status, requeues := finalize(t, api, cached, &kubernetesimalv1alpha1.EtcdNodeStatus{
			VirtualMachineInstanceRef: &corev1.LocalObjectReference{Name: newVirtualMachineInstanceName(node)},
		})
		checkDeleted(t, api, *deleted, status, requeues)
	})

	t.Run("a member without a machine is done at once", func(t *testing.T) {
		api, cached, deleted := vmiClients(t, nil)
		if _, requeues := finalize(t, api, cached, &kubernetesimalv1alpha1.EtcdNodeStatus{}); requeues != 0 {
			t.Errorf("got %d requeues, want none", requeues)
		}
		if len(*deleted) != 0 {
			t.Errorf("deleted %v, want nothing", *deleted)
		}
	})

	t.Run("a failure to delete the machine is returned", func(t *testing.T) {
		api, cached, _ := vmiClients(t, apierrors.NewInternalError(errFailing), machine())
		_, err := finalizeVirtualMachineInstance(context.Background(), api, cached, node,
			&kubernetesimalv1alpha1.EtcdNodeStatus{})
		checkError(t, err, errFailing.Error(), false)
	})

	t.Run("a failure to read the machine is returned", func(t *testing.T) {
		api, cached, deleted := vmiClients(t, nil, machine())
		failing := interceptor.NewClient(api.(client.WithWatch), interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return apierrors.NewInternalError(errFailing)
			},
		})
		_, err := finalizeVirtualMachineInstance(context.Background(), failing, cached, node,
			&kubernetesimalv1alpha1.EtcdNodeStatus{})
		checkError(t, err, errFailing.Error(), false)
		if len(*deleted) != 0 {
			t.Errorf("deleted %v, want nothing", *deleted)
		}
	})
}
