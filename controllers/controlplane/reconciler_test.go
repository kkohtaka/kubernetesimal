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

package controlplane

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	stderrors "errors"
	"math/big"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace/noop"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

// These unit tests cover what the envtest suite of control planes does not reach: the errors of the API server, the
// contents of a Secret that cannot be read, and an object that is being deleted. The requirements are claimed by the
// suite in test/envtest/controlplane.

// testKeySize keeps the tests fast.
const testKeySize = 1024

// errInjected is the error that the fake API server returns where a test makes it fail.
var errInjected = stderrors.New("injected")

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func newControlPlane() *kubernetesimalv1alpha1.ControlPlane {
	return &kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp", UID: "uid-cp"},
		Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version: "v1.37.0",
			EtcdRef: kubernetesimalv1alpha1.LocalEtcdReference{Name: "etcd"},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: "10.96.0.0/16",
				PodCIDR:     "10.244.0.0/16",
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
		},
	}
}

// newControlPlaneWithEndpoint returns a ControlPlane object whose endpoint is written already. The fake API server
// applies a part of the specification of a ControlPlane object as the whole of it, which the real one does not, so a
// test that reconciles more than once past the endpoint starts with it.
func newControlPlaneWithEndpoint() *kubernetesimalv1alpha1.ControlPlane {
	cp := newControlPlane()
	cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: endpointHost(cp), Port: apiServerPort}
	return cp
}

// fakeWorkloadClients has no workload cluster: every client that it is asked for fails.
type fakeWorkloadClients struct {
	calls int
}

func (f *fakeWorkloadClients) Client(*corev1.Secret) (client.Client, error) {
	f.calls++
	return nil, errInjected
}

func (f *fakeWorkloadClients) Forget(types.NamespacedName) {}

// Objects counts the call, and gives nothing: the reconciler does not rewrite objects yet.
func (f *fakeWorkloadClients) Objects(*corev1.Secret) (workloadclient.Objects, error) {
	f.calls++
	return nil, errInjected
}

// newReconciler returns a reconciler with a fake API server that holds the objects.
func newReconciler(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) *Reconciler {
	t.Helper()
	scheme := newScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&kubernetesimalv1alpha1.ControlPlane{}).
		WithIndex(&kubernetesimalv1alpha1.ControlPlane{}, etcdRefIndex, etcdRefOf).
		WithInterceptorFuncs(funcs).
		Build()
	return &Reconciler{
		Client:          c,
		Scheme:          scheme,
		Tracer:          noop.NewTracerProvider().Tracer("test"),
		KeySize:         testKeySize,
		APIServerClient: &fakeAPIServer{},
		WorkloadClients: &fakeWorkloadClients{},
		EtcdClient:      emptyEtcd{},
	}
}

// emptyEtcd is an etcd cluster that holds no value, which the check of CP-235 finds before a key is created.
type emptyEtcd struct{ etcdclient.Interface }

func (emptyEtcd) Values(context.Context, string, *tls.Config, string, string, int64) (etcdclient.ValuesPage, error) {
	return etcdclient.ValuesPage{}, nil
}

// reconcileAfterCheck reconciles a control plane that has no replica yet: a first pass begins the check of its etcd
// cluster, which must end before a key is created or a replica started (CP-235), and a second pass goes on after it.
// An error of the first pass is returned as it is.
func reconcileAfterCheck(t *testing.T, r *Reconciler) (ctrl.Result, error) {
	t.Helper()
	if result, err := reconcile(t, r); err != nil {
		return result, err
	}
	key := types.NamespacedName{Namespace: "default", Name: "cp"}
	deadline := time.Now().Add(10 * time.Second)
	for check := r.checks().get(key); check == nil || !check.done; check = r.checks().get(key) {
		if time.Now().After(deadline) {
			t.Fatal("the check of the etcd cluster did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return reconcile(t, r)
}

func reconcile(t *testing.T, r *Reconciler) (ctrl.Result, error) {
	t.Helper()
	return r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "default", Name: "cp"},
	})
}

// secretNames returns the names of the Secrets that the fake API server holds.
func secretNames(t *testing.T, c client.Client) []string {
	t.Helper()
	var secrets corev1.SecretList
	if err := c.List(context.Background(), &secrets); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, secret := range secrets.Items {
		names = append(names, secret.Name)
	}
	return names
}

func TestReconcileCreatesTheSecrets(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlane())
	// Without an Etcd object, the reconciler creates the Secrets that do not wait for it, the administrator's
	// kubeconfig among them, and waits.
	if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
	// The Secrets of CP-010 to CP-014, CP-016, CP-017, CP-140, and CP-170, and the administrator's kubeconfig.
	if names := secretNames(t, r.Client); len(names) != 10 {
		t.Errorf("the Secrets are %v, want ten", names)
	}
}

func TestReconcileAnObjectThatIsGone(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{})
	if result, err := reconcile(t, r); err != nil || result != (ctrl.Result{}) {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
}

func TestReconcileFailsWhenTheObjectCannotBeRead(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errInjected
		},
	})
	if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
		t.Errorf("the reconciliation returned %v, want the error of the API server", err)
	}
}

func TestReconcileCreatesNothingForAnObjectThatIsBeingDeleted(t *testing.T) {
	cp := newControlPlane()
	cp.Finalizers = []string{"test"}
	cp.DeletionTimestamp = &metav1.Time{Time: metav1.Now().Time}
	r := newReconciler(t, interceptor.Funcs{}, cp)
	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	if names := secretNames(t, r.Client); len(names) != 0 {
		t.Errorf("the Secrets %v were created for an object that is being deleted", names)
	}
}

func TestReconcileWaitsForASecretThatIsNotOwned(t *testing.T) {
	theirs := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-ca"},
		Data:       map[string][]byte{"theirs": []byte("yes")},
	}
	r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), theirs)
	result, err := reconcile(t, r)
	if err != nil || result.RequeueAfter != waitDelay {
		t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
	}
	var secret corev1.Secret
	if err := r.Get(context.Background(), client.ObjectKeyFromObject(theirs), &secret); err != nil {
		t.Fatal(err)
	}
	if len(secret.OwnerReferences) != 0 || string(secret.Data["theirs"]) != "yes" || len(secret.Data) != 1 {
		t.Errorf("the Secret that is not owned was changed: %v", secret)
	}
}

// TestReconcileFailsOnEachSecret makes the API server fail on each Secret in turn, and checks that the
// reconciliation fails and creates no Secret after it.
func TestReconcileFailsOnEachSecret(t *testing.T) {
	for _, suffix := range []string{
		clusterAuthoritySuffix,
		frontProxyAuthoritySuffix,
		serviceAccountKeySuffix,
		apiServerCertificateSuffix,
		frontProxyClientSuffix,
		controllerManagerKubeconfigSuffix,
		schedulerKubeconfigSuffix,
	} {
		t.Run(suffix, func(t *testing.T) {
			failing := "cp" + suffix
			r := newReconciler(t, interceptor.Funcs{
				Get: func(
					ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
					opts ...client.GetOption,
				) error {
					if _, ok := obj.(*corev1.Secret); ok && key.Name == failing {
						return errInjected
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}, newControlPlane())
			if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
		})
	}
}

func TestReconcileFailsWhenTheContentsCannotBeCreated(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlane())
	r.KeySize = -1
	if _, err := reconcile(t, r); err == nil {
		t.Error("the reconciliation succeeded with keys of a negative size")
	}
}

func TestReconcileFailsOnAnInvalidServiceNetwork(t *testing.T) {
	cp := newControlPlane()
	cp.Spec.Network.ServiceCIDR = "not a network"
	r := newReconciler(t, interceptor.Funcs{}, cp)
	if _, err := reconcile(t, r); err == nil {
		t.Error("the reconciliation succeeded with an invalid service network")
	}
}

func TestReconcileFailsOnAnAuthorityThatCannotBeRead(t *testing.T) {
	cp := newControlPlane()
	for _, data := range []map[string][]byte{
		{corev1.TLSCertKey: []byte("garbage"), corev1.TLSPrivateKeyKey: []byte("garbage")},
		ecdsaAuthority(t),
	} {
		authority := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-ca"},
			Type:       corev1.SecretTypeTLS,
			Data:       data,
		}
		if err := ctrl.SetControllerReference(cp, authority, newScheme(t)); err != nil {
			t.Fatal(err)
		}
		r := newReconciler(t, interceptor.Funcs{}, cp.DeepCopy(), authority)
		if _, err := reconcile(t, r); err == nil {
			t.Error("the reconciliation succeeded with an authority that cannot be used")
		}
	}
}

func TestApplyStatus(t *testing.T) {
	readyReplicas := func(status *kubernetesimalv1alpha1.ControlPlaneStatus) *ac.ControlPlaneStatusApplyConfiguration {
		return ac.ControlPlaneStatus().WithReadyReplicas(status.ReadyReplicas)
	}
	ctx := context.Background()

	t.Run("writes a field that changed", func(t *testing.T) {
		cp := newControlPlane()
		r := newReconciler(t, interceptor.Funcs{}, cp)
		if err := applyStatus(ctx, r.Client, cp, &kubernetesimalv1alpha1.ControlPlaneStatus{ReadyReplicas: 2},
			readyReplicas); err != nil {
			t.Fatal(err)
		}
		var current kubernetesimalv1alpha1.ControlPlane
		if err := r.Get(ctx, client.ObjectKeyFromObject(cp), &current); err != nil {
			t.Fatal(err)
		}
		if current.Status.ReadyReplicas != 2 {
			t.Errorf("status.readyReplicas is %d, want 2", current.Status.ReadyReplicas)
		}
	})

	failing := func(err error) interceptor.Funcs {
		return interceptor.Funcs{
			SubResourceApply: func(
				context.Context, client.Client, string, runtime.ApplyConfiguration, ...client.SubResourceApplyOption,
			) error {
				return err
			},
		}
	}

	t.Run("fails when the write fails", func(t *testing.T) {
		cp := newControlPlane()
		r := newReconciler(t, failing(errInjected), cp)
		if err := applyStatus(ctx, r.Client, cp, &kubernetesimalv1alpha1.ControlPlaneStatus{ReadyReplicas: 2},
			readyReplicas); !stderrors.Is(err, errInjected) {
			t.Errorf("applyStatus returned %v, want the error of the API server", err)
		}
	})

	t.Run("ignores an object that is gone", func(t *testing.T) {
		cp := newControlPlane()
		gone := apierrors.NewNotFound(schema.GroupResource{Resource: "controlplanes"}, cp.Name)
		r := newReconciler(t, failing(gone), cp)
		if err := applyStatus(ctx, r.Client, cp, &kubernetesimalv1alpha1.ControlPlaneStatus{ReadyReplicas: 2},
			readyReplicas); err != nil {
			t.Errorf("applyStatus returned %v for an object that is gone", err)
		}
	})

	t.Run("does not write what is unchanged", func(t *testing.T) {
		cp := newControlPlane()
		r := newReconciler(t, failing(errInjected), cp)
		if err := applyStatus(ctx, r.Client, cp, &kubernetesimalv1alpha1.ControlPlaneStatus{}, readyReplicas); err != nil {
			t.Errorf("applyStatus wrote a status that did not change: %v", err)
		}
	})
}

// ecdsaAuthority returns the data of a Secret with an authority whose key is not an RSA key.
func ecdsaAuthority(t *testing.T) map[string][]byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ecdsa"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		corev1.TLSCertKey:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		corev1.TLSPrivateKeyKey: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}
}
