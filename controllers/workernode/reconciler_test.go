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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"testing"
	"time"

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
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	"github.com/kkohtaka/kubernetesimal/workloadclient"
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

// staleCache is a reconciler whose cache holds a WorkerNode that has no status.virtualMachineInstanceRef yet, while
// the API server holds what stored makes of it.
type staleCache struct {
	r     *Reconciler
	cache client.Client
	key   types.NamespacedName
	// created holds the names of the VirtualMachineInstances that the reconciler created. The fake client cannot
	// store one, so the test records them instead.
	created []string
}

func newStaleCache(t *testing.T, stored func(*kubernetesimalv1alpha1.WorkerNode) client.Object) *staleCache {
	t.Helper()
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
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: controlPlane.Name},
			SSHPrivateKeyRef: corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-privatekey",
			},
			SSHPublicKeyRef: corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-publickey",
			},
		},
	}

	s := &staleCache{key: client.ObjectKeyFromObject(cached)}
	s.cache = fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(pool, sshKey, controlPlane, cached).
		WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*kubevirtv1.VirtualMachineInstance); ok {
					s.created = append(s.created, obj.GetName())
					return nil
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		Build()
	objs := []client.Object{pool, sshKey, controlPlane}
	if obj := stored(cached.DeepCopy()); obj != nil {
		objs = append(objs, obj)
	}
	apiServer := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
		Build()
	s.r = &Reconciler{
		Client:    s.cache,
		Scheme:    scheme,
		Tracer:    noop.NewTracerProvider().Tracer("test"),
		APIReader: apiServer,
	}
	return s
}

func TestReconcileWithStaleCache(t *testing.T) {
	t.Run("[NP-100] does not start the virtual machine of a node again when the cache does not show yet that it "+
		"was created", func(t *testing.T) {
		ctx := context.Background()
		// The status write of the reconciliation that created the virtual machine has reached the API server, and
		// the cache does not show it yet. Then the virtual machine is deleted.
		s := newStaleCache(t, func(node *kubernetesimalv1alpha1.WorkerNode) client.Object {
			node.Status.UserDataRef = &corev1.LocalObjectReference{Name: userDataName(node)}
			node.Status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: node.Name}
			return node
		})

		if _, err := s.r.Reconcile(ctx, ctrl.Request{NamespacedName: s.key}); err != nil {
			t.Fatalf("Reconcile failed: %v", err)
		}

		if len(s.created) != 0 {
			t.Fatalf("the virtual machine of the node was started again: the VirtualMachineInstance %v was created",
				s.created)
		}
		var node kubernetesimalv1alpha1.WorkerNode
		if err := s.cache.Get(ctx, s.key, &node); err != nil {
			t.Fatal(err)
		}
		ready := meta.FindStatusCondition(node.Status.Conditions, kubernetesimalv1alpha1.WorkerNodeConditionTypeReady)
		if !node.Status.IsVMLost() {
			t.Errorf("the node is not marked lost to be removed; condition Ready: %+v", ready)
		}
		if ready != nil && ready.Message != "the VirtualMachineInstance "+s.key.Name+" no longer exists" {
			t.Errorf("the condition Ready has the message %q", ready.Message)
		}
	})

	t.Run("does nothing for a node that the cache still holds and the API server no longer does", func(t *testing.T) {
		s := newStaleCache(t, func(*kubernetesimalv1alpha1.WorkerNode) client.Object { return nil })

		if _, err := s.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: s.key}); err != nil {
			t.Fatalf("Reconcile failed: %v", err)
		}
		if len(s.created) != 0 {
			t.Errorf("the VirtualMachineInstance %v was created for a node that is gone", s.created)
		}
	})
}

func TestReconcileWhileTheMachineIsDeleted(t *testing.T) {
	t.Run("[NP-100] does not start the virtual machine of a node again when the cache shows that it is deleted in "+
		"the middle of a reconciliation", func(t *testing.T) {
		ctx := context.Background()
		const message = "the node has not joined the workload cluster"
		var vmiKey types.NamespacedName
		// vmiReads counts the reads of the VirtualMachineInstance from the cache.
		vmiReads := 0
		s := newStaleCache(t, func(node *kubernetesimalv1alpha1.WorkerNode) client.Object {
			// The API server holds the node as the reconciliation that created its virtual machine left it, and no
			// VirtualMachineInstance any more: it has been deleted.
			node.Status.UserDataRef = &corev1.LocalObjectReference{Name: userDataName(node)}
			node.Status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: node.Name}
			node.Status.WithReady(node.Generation, false, message).DeepCopyInto(&node.Status)
			vmiKey = types.NamespacedName{Namespace: node.Namespace, Name: node.Name}
			return node
		})
		// The cache still holds the VirtualMachineInstance when the reconciliation first reads it, and the event of
		// its deletion reaches the cache right after that read.
		vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
			Namespace: vmiKey.Namespace, Name: vmiKey.Name,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "WorkerNode", Name: vmiKey.Name,
				UID: "node-uid", Controller: ptr.To(true),
			}},
		}}
		s.r.Client = interceptor.NewClient(s.cache.(client.WithWatch), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
				opts ...client.GetOption) error {
				if _, ok := obj.(*kubevirtv1.VirtualMachineInstance); ok && key == vmiKey {
					vmiReads++
					if vmiReads == 1 {
						vmi.DeepCopyInto(obj.(*kubevirtv1.VirtualMachineInstance))
						return nil
					}
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})

		_, _ = s.r.Reconcile(ctx, ctrl.Request{NamespacedName: s.key})
		if len(s.created) != 0 {
			t.Fatalf("the virtual machine of the node was started again: the VirtualMachineInstance %v was created",
				s.created)
		}

		// The watch of the VirtualMachineInstance wakes the reconciler again, and the node is found lost.
		if _, err := s.r.Reconcile(ctx, ctrl.Request{NamespacedName: s.key}); err != nil {
			t.Fatalf("Reconcile failed: %v", err)
		}
		if len(s.created) != 0 {
			t.Fatalf("the virtual machine of the node was started again: the VirtualMachineInstance %v was created",
				s.created)
		}
		// The status is written through the client of the reconciler.
		var node kubernetesimalv1alpha1.WorkerNode
		if err := s.cache.Get(ctx, s.key, &node); err != nil {
			t.Fatal(err)
		}
		if !node.Status.IsVMLost() {
			t.Errorf("the node is not marked lost to be removed; conditions: %+v", node.Status.Conditions)
		}
	})
}

// recordingRunner is a CommandRunner that runs nothing and records the scripts that it is given.
type recordingRunner struct {
	scripts []string
}

func (r *recordingRunner) Run(
	_ context.Context, _ string, _, _ []byte, _ string, _ int, _ string, stdin io.Reader,
) error {
	script, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	r.scripts = append(r.scripts, string(script))
	return nil
}

func (r *recordingRunner) Output(
	ctx context.Context, user string, privateKey, hostKey []byte, address string, port int, command string,
	stdin io.Reader,
) (string, error) {
	return "", r.Run(ctx, user, privateKey, hostKey, address, port, command, stdin)
}

// fixedWorkload gives one client for every workload cluster.
type fixedWorkload struct {
	client client.Client
}

func (w fixedWorkload) Client(*corev1.Secret) (client.Client, error) { return w.client, nil }
func (fixedWorkload) Forget(types.NamespacedName)                    {}

// Objects gives nothing: the controller of WorkerNode objects does not rewrite objects.
func (fixedWorkload) Objects(*corev1.Secret) (workloadclient.Objects, error) {
	return nil, errors.New("fixedWorkload gives no Objects")
}

// testAuthority returns a self-signed certificate of a cluster authority, in PEM.
func testAuthority(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kubernetes"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestReconcileJoinWithStaleCache(t *testing.T) {
	t.Run("[NP-085] does not join a node again before the delay after an attempt that the cache does not show yet",
		func(t *testing.T) {
			ctx := context.Background()
			scheme := newScheme(t)
			const namespace = "default"

			pool := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: "pool", UID: "pool-uid",
			}}
			sshKey := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "pool-ssh-keypair",
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "NodePool", Name: pool.Name,
						UID: pool.UID, Controller: ptr.To(true),
					}}},
				Data: map[string][]byte{
					"ssh-publickey":  []byte("ssh-ed25519 AAAA test"),
					"ssh-privatekey": []byte("private key"),
				},
			}
			controlPlane := &kubernetesimalv1alpha1.ControlPlane{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cluster"},
				Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
					Version:              testVersion,
					ControlPlaneEndpoint: &kubernetesimalv1alpha1.APIEndpoint{Host: "cluster-apiserver", Port: 6443},
				},
				Status: kubernetesimalv1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{{
					Type: kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable, Status: metav1.ConditionTrue,
					Reason: "Available", LastTransitionTime: metav1.Now(),
				}}},
			}
			authority := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: controlPlane.Name + clusterAuthoritySuffix},
				Data:       map[string][]byte{corev1.TLSCertKey: testAuthority(t)},
			}
			kubeconfig := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace, Name: controlPlane.Name + adminKubeconfigSuffix,
			}}

			// The cache holds the node as it was after its first attempt to join, which failed 40 seconds ago: the
			// delay of 30 seconds after it is over.
			cached := &kubernetesimalv1alpha1.WorkerNode{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace, Name: "pool-abc12-xyz34", UID: "node-uid", Generation: 1,
					Labels:     map[string]string{nodepool.PoolLabel: pool.Name},
					Finalizers: []string{"kubernetesimal.kkohtaka.org/finalizer"},
				},
				Spec: kubernetesimalv1alpha1.WorkerNodeSpec{
					BootImage: kubernetesimalv1alpha1.BootImage{
						ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: "registry.example/node:v1"},
					},
					ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: controlPlane.Name},
					SSHPrivateKeyRef: corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-privatekey",
					},
					SSHPublicKeyRef: corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: sshKey.Name}, Key: "ssh-publickey",
					},
				},
			}
			const message = "the node has not joined the workload cluster"
			cached.Status.UserDataRef = &corev1.LocalObjectReference{Name: userDataName(cached)}
			cached.Status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: cached.Name}
			cached.Status.WithImageChecked(1, true, "").DeepCopyInto(&cached.Status)
			cached.Status.WithNameConflict(1, "").DeepCopyInto(&cached.Status)
			cached.Status.WithReady(1, false, message).DeepCopyInto(&cached.Status)
			cached.Status.WithJoinFailed(1, "kubeadm join failed").DeepCopyInto(&cached.Status)
			cached.Status.JoinAttempts = 1
			cached.Status.BootstrapTokenID = "aaaaaa"
			cached.Status.LastJoinAttemptTime = &metav1.Time{Time: time.Now().Add(-40 * time.Second).Truncate(time.Second)}

			// The API server holds the node after its second attempt, which has just failed: the next one is to
			// come one minute later.
			stored := cached.DeepCopy()
			stored.Status.JoinAttempts = 2
			stored.Status.BootstrapTokenID = "bbbbbb"
			stored.Status.LastJoinAttemptTime = &metav1.Time{Time: time.Now().Truncate(time.Second).Add(time.Second)}

			vmi := &kubevirtv1.VirtualMachineInstance{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: cached.Name,
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "WorkerNode", Name: cached.Name,
						UID: cached.UID, Controller: ptr.To(true),
					}}},
				Status: kubevirtv1.VirtualMachineInstanceStatus{Interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{{
					IPs: []string{"192.0.2.10"},
				}}},
			}

			// applied holds the status of every write of the reconciler.
			var applied []*ac.WorkerNodeStatusApplyConfiguration
			cache := fake.NewClientBuilder().WithScheme(scheme).
				WithObjects(pool, sshKey, controlPlane, authority, kubeconfig, vmi, cached).
				WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
				WithInterceptorFuncs(interceptor.Funcs{
					SubResourceApply: func(ctx context.Context, c client.Client, subResource string,
						obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
						if node, ok := obj.(*ac.WorkerNodeApplyConfiguration); ok {
							applied = append(applied, node.Status)
						}
						return c.SubResource(subResource).Apply(ctx, obj, opts...)
					},
				}).
				Build()
			apiServer := fake.NewClientBuilder().WithScheme(scheme).
				WithObjects(pool, sshKey, controlPlane, authority, kubeconfig, vmi, stored).
				WithStatusSubresource(&kubernetesimalv1alpha1.WorkerNode{}).
				Build()
			// The workload cluster holds the bootstrap token of the second attempt, and no Node of the node yet.
			workload := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: metav1.NamespaceSystem, Name: "bootstrap-token-bbbbbb"},
			}).Build()
			runner := &recordingRunner{}
			r := &Reconciler{
				Client:          cache,
				Scheme:          scheme,
				Tracer:          noop.NewTracerProvider().Tracer("test"),
				CommandRunner:   runner,
				WorkloadClients: fixedWorkload{client: workload},
				APIReader:       apiServer,
			}

			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cached)}); err != nil {
				t.Fatalf("Reconcile failed: %v", err)
			}

			// The image of the node has been checked, so every script that runs is a join.
			if len(runner.scripts) != 0 {
				t.Errorf("the node was joined again right after its second attempt, before the delay of one minute")
			}
			// The status counts every attempt: the two before and any that this reconciliation ran.
			want := int(stored.Status.JoinAttempts) + len(runner.scripts)
			for _, status := range applied {
				if got := int(ptr.Deref(status.JoinAttempts, 0)); got < want {
					t.Errorf("the status was written with %d attempts to join, after %d", got, want)
				}
			}
			var tokens corev1.SecretList
			if err := workload.List(ctx, &tokens, client.InNamespace(metav1.NamespaceSystem)); err != nil {
				t.Fatal(err)
			}
			if len(tokens.Items) > 1 {
				names := make([]string, 0, len(tokens.Items))
				for _, token := range tokens.Items {
					names = append(names, token.Name)
				}
				t.Errorf("the node has more than one bootstrap token: %v", names)
			}
		})
}
