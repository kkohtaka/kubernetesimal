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

package workernode

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/trace/noop"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
)

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme,
		kubernetesimalv1alpha1.AddToScheme,
		kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}

func TestReconcileWithStaleCache(t *testing.T) {
	t.Run("[NP-100] does not start the virtual machine of a node again when the cache does not show yet that it "+
		"was created", func(t *testing.T) {
		ctx := context.Background()
		scheme := newScheme(t)
		const namespace = "default"

		pool := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: "pool", UID: "pool-uid",
		}}
		sshKey := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "pool-ssh-keypair", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "NodePool", Name: pool.Name, UID: pool.UID,
				Controller: ptr.To(true),
			}}},
			Data: map[string][]byte{"ssh-publickey": []byte("ssh-ed25519 AAAA test")},
		}
		controlPlane := &kubernetesimalv1alpha1.ControlPlane{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cluster"},
			Status: kubernetesimalv1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{{
				Type: kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable, Status: metav1.ConditionTrue,
				Reason: "Available", LastTransitionTime: metav1.Now(),
			}}},
		}
		// The status write of the reconciliation that created the virtual machine has reached the API server, and
		// the cache does not show it yet. Then the virtual machine is deleted.
		cached := &kubernetesimalv1alpha1.WorkerNode{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: "pool-abc12-xyz34", UID: "node-uid",
				Labels:     map[string]string{nodepool.PoolLabel: pool.Name},
				Finalizers: []string{"kubernetesimal.kkohtaka.org/finalizer"},
			},
			Spec: kubernetesimalv1alpha1.WorkerNodeSpec{
				BootImage: kubernetesimalv1alpha1.BootImage{
					ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: "registry.example/node:v1"},
				},
				ControlPlaneRef:  kubernetesimalv1alpha1.LocalControlPlaneReference{Name: controlPlane.Name},
				SSHPrivateKeyRef: corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-privatekey"},
				SSHPublicKeyRef:  corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-publickey"},
			},
		}
		stored := cached.DeepCopy()
		stored.Status.UserDataRef = &corev1.LocalObjectReference{Name: userDataName(stored)}
		stored.Status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: stored.Name}

		// The fake client cannot store a VirtualMachineInstance, so the test records that one is created.
		var created []string
		cache := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(pool, sshKey, controlPlane, cached).
			WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*kubevirtv1.VirtualMachineInstance); ok {
						created = append(created, obj.GetName())
						return nil
					}
					return c.Create(ctx, obj, opts...)
				},
			}).
			Build()
		apiServer := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(pool, sshKey, controlPlane, stored).
			WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
			Build()
		r := &Reconciler{
			Client:    cache,
			Scheme:    scheme,
			Tracer:    noop.NewTracerProvider().Tracer("test"),
			APIReader: apiServer,
		}

		key := types.NamespacedName{Namespace: namespace, Name: cached.Name}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("Reconcile failed: %v", err)
		}

		if len(created) != 0 {
			t.Fatalf("the virtual machine of the node was started again: the VirtualMachineInstance %v was created", created)
		}
		var node kubernetesimalv1alpha1.WorkerNode
		if err := cache.Get(ctx, key, &node); err != nil {
			t.Fatal(err)
		}
		ready := meta.FindStatusCondition(node.Status.Conditions, kubernetesimalv1alpha1.WorkerNodeConditionTypeReady)
		if !node.Status.IsVMLost() {
			t.Errorf("the node is not marked lost to be removed; condition Ready: %+v", ready)
		}
		if ready != nil && ready.Message != "the VirtualMachineInstance "+cached.Name+" no longer exists" {
			t.Errorf("the condition Ready has the message %q", ready.Message)
		}
	})
}
