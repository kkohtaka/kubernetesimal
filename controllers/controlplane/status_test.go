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
	"crypto/tls"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// fakeAPIServer answers the requests of the reconciler to an API server as a test decides, and records them.
type fakeAPIServer struct {
	ready      bool
	readyErr   error
	version    string
	versionErr error
	calls      int
}

func (f *fakeAPIServer) Ready(context.Context, string, *tls.Config) (bool, error) {
	f.calls++
	return f.ready, f.readyErr
}

func (f *fakeAPIServer) Version(context.Context, string, *tls.Config) (string, error) {
	f.calls++
	if f.version == "" && f.versionErr == nil {
		return "", errInjected
	}
	return f.version, f.versionErr
}

// LoadedEncryptionConfig counts the request, and answers that the server does not answer: the reconciler does not
// ask for it yet.
func (f *fakeAPIServer) LoadedEncryptionConfig(context.Context, string, string, *tls.Config) (string, error) {
	f.calls++
	return "", errInjected
}

// endpoint is the endpoint of the ControlPlane object of newControlPlane.
var endpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: "cp-apiserver.default.svc", Port: 6443}

// adminKubeconfigSecret returns a Secret <name>-kubeconfig of the ControlPlane object of newControlPlane with a
// kubeconfig, owned by that object unless owned is false.
func adminKubeconfigSecret(t *testing.T, kubeconfig []byte, owned bool) *corev1.Secret {
	t.Helper()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp" + adminKubeconfigSuffix},
		Data:       map[string][]byte{kubeconfigKey: kubeconfig},
	}
	if owned {
		secret.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "ControlPlane", Name: "cp",
			UID: "uid-cp", Controller: ptr.To(true),
		}}
	}
	return secret
}

// validKubeconfig returns a kubeconfig with a client certificate that an authority of its own signed.
func validKubeconfig(t *testing.T) []byte {
	t.Helper()
	caPEM, caKeyPEM, err := pki.CreateCertificateAuthority("test", pki.WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	caCert, caKey, err := parseAuthority(caPEM, caKeyPEM, "the test authority")
	if err != nil {
		t.Fatal(err)
	}
	certificate, key, err := pki.IssueClientCertificate(adminName, []string{adminGroup}, caCert, caKey,
		pki.WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	kubeconfig, err := pki.CreateKubeconfig("cp", adminName, endpointURL(endpoint), caPEM, certificate, key)
	if err != nil {
		t.Fatal(err)
	}
	return kubeconfig
}

func availableOf(status *kubernetesimalv1alpha1.ControlPlaneStatus) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
}

func TestObserveAPIServer(t *testing.T) {
	ctx := context.Background()
	spec := func(e *kubernetesimalv1alpha1.APIEndpoint) *kubernetesimalv1alpha1.ControlPlaneSpec {
		s := newControlPlane().Spec
		s.ControlPlaneEndpoint = e
		return &s
	}

	for _, tc := range []struct {
		name     string
		endpoint *kubernetesimalv1alpha1.APIEndpoint
		objs     []client.Object
		funcs    interceptor.Funcs
	}{
		{name: "without an endpoint"},
		{name: "without the Secret", endpoint: endpoint},
		{
			name:     "with a Secret that the ControlPlane object does not own",
			endpoint: endpoint,
			objs:     []client.Object{adminKubeconfigSecret(t, validKubeconfig(t), false)},
		},
		{
			name:     "when the Secret cannot be read",
			endpoint: endpoint,
			funcs: interceptor.Funcs{Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
			) error {
				return errInjected
			}},
		},
		{
			name:     "with a Secret that holds no kubeconfig",
			endpoint: endpoint,
			objs:     []client.Object{adminKubeconfigSecret(t, []byte("{"), true)},
		},
	} {
		t.Run("is not available "+tc.name, func(t *testing.T) {
			r := newReconciler(t, tc.funcs, tc.objs...)
			fake := &fakeAPIServer{ready: true, version: "v1.37.0"}
			r.APIServerClient = fake
			cp := newControlPlane()
			status := &kubernetesimalv1alpha1.ControlPlaneStatus{}
			r.observeAPIServer(ctx, cp, spec(tc.endpoint), status)
			condition := availableOf(status)
			if condition == nil || condition.Status != metav1.ConditionFalse ||
				condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady {
				t.Errorf("the condition Available is %v", condition)
			}
			if fake.calls != 0 || status.Version != nil {
				t.Errorf("the API server was asked %d times, and the version is %v", fake.calls, status.Version)
			}
		})
	}

	t.Run("is not available when the request fails, and keeps the version", func(t *testing.T) {
		r := newReconciler(t, interceptor.Funcs{}, adminKubeconfigSecret(t, validKubeconfig(t), true))
		r.APIServerClient = &fakeAPIServer{readyErr: errInjected}
		status := &kubernetesimalv1alpha1.ControlPlaneStatus{Version: ptr.To("v1.37.0")}
		if answered := r.observeAPIServer(ctx, newControlPlane(), spec(endpoint), status); answered != "" {
			t.Errorf("the answered version is %q", answered)
		}
		condition := availableOf(status)
		if condition == nil || condition.Status != metav1.ConditionFalse ||
			condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady {
			t.Errorf("the condition Available is %v", condition)
		}
		if ptr.Deref(status.Version, "") != "v1.37.0" {
			t.Errorf("the version is %v", status.Version)
		}
		if status.Initialization != nil {
			t.Errorf("the initialization is %v", status.Initialization)
		}
	})

	t.Run("is available, initialized, and returns the version when the API server answers", func(t *testing.T) {
		r := newReconciler(t, interceptor.Funcs{}, adminKubeconfigSecret(t, validKubeconfig(t), true))
		r.APIServerClient = &fakeAPIServer{ready: true, version: "v1.37.1"}
		status := &kubernetesimalv1alpha1.ControlPlaneStatus{}
		answered := r.observeAPIServer(ctx, newControlPlane(), spec(endpoint), status)
		condition := availableOf(status)
		if condition == nil || condition.Status != metav1.ConditionTrue ||
			condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady {
			t.Errorf("the condition Available is %v", condition)
		}
		// The answer is returned, and status.version is written only from what else holds (CP-061).
		if answered != "v1.37.1" || status.Version != nil {
			t.Errorf("the answered version is %q, and status.version is %v", answered, status.Version)
		}
		if status.Initialization == nil || !ptr.Deref(status.Initialization.ControlPlaneInitialized, false) {
			t.Errorf("the initialization is %v", status.Initialization)
		}
	})
}

func TestTLSConfigOfKubeconfig(t *testing.T) {
	valid, err := tlsConfigOfKubeconfig(validKubeconfig(t), endpoint.Host)
	if err != nil {
		t.Fatal(err)
	}
	if valid.ServerName != endpoint.Host || len(valid.Certificates) != 1 || valid.RootCAs == nil {
		t.Errorf("the TLS configuration is %+v", valid)
	}

	for name, kubeconfig := range map[string]string{
		"not a kubeconfig":   "{",
		"no current context": "apiVersion: v1\nkind: Config\ncurrent-context: missing\n",
		"no cluster":         "apiVersion: v1\nkind: Config\ncurrent-context: c\ncontexts:\n- name: c\n  context:\n    cluster: x\n    user: u\n",
		"no user":            "apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- name: x\n  cluster:\n    server: https://x\ncontexts:\n- name: c\n  context:\n    cluster: x\n    user: u\n",
		"no authority":       "apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- name: x\n  cluster:\n    server: https://x\nusers:\n- name: u\n  user: {}\ncontexts:\n- name: c\n  context:\n    cluster: x\n    user: u\n",
	} {
		t.Run("fails on a kubeconfig with "+name, func(t *testing.T) {
			if _, err := tlsConfigOfKubeconfig([]byte(kubeconfig), endpoint.Host); err == nil {
				t.Error("tlsConfigOfKubeconfig returned no error")
			}
		})
	}

	t.Run("fails on a kubeconfig without a client certificate", func(t *testing.T) {
		caPEM, _, err := pki.CreateCertificateAuthority("test", pki.WithKeySize(testKeySize))
		if err != nil {
			t.Fatal(err)
		}
		kubeconfig, err := pki.CreateKubeconfig("cp", adminName, endpointURL(endpoint), caPEM, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tlsConfigOfKubeconfig(kubeconfig, endpoint.Host); err == nil {
			t.Error("tlsConfigOfKubeconfig returned no error")
		}
	})
}

func TestReconcileAdminKubeconfigNeedsTheEndpoint(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{})
	cp := newControlPlane()
	if err := r.reconcileAdminKubeconfig(context.Background(), cp, &cp.Spec); err == nil {
		t.Error("reconcileAdminKubeconfig returned no error")
	}
}

func TestObserveReplicas(t *testing.T) {
	ctx := context.Background()
	deployment := func(component string, ready int32, owned bool) *appsv1.Deployment {
		d := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-" + component},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: ready},
		}
		if owned {
			d.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "ControlPlane", Name: "cp",
				UID: "uid-cp", Controller: ptr.To(true),
			}}
		}
		return d
	}

	t.Run("counts no replica of a Deployment that the ControlPlane object does not own", func(t *testing.T) {
		r := newReconciler(t, interceptor.Funcs{},
			deployment(apiServerComponent, 2, true),
			deployment(controllerManagerComponent, 2, false),
			deployment(schedulerComponent, 2, true))
		status := &kubernetesimalv1alpha1.ControlPlaneStatus{ReadyReplicas: 2}
		if err := r.observeReplicas(ctx, newControlPlane(), status); err != nil {
			t.Fatal(err)
		}
		if status.ReadyReplicas != 0 {
			t.Errorf("the ready replicas are %d", status.ReadyReplicas)
		}
	})

	t.Run("fails when a Deployment cannot be read, and keeps the number", func(t *testing.T) {
		r := newReconciler(t, interceptor.Funcs{Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			return errInjected
		}})
		status := &kubernetesimalv1alpha1.ControlPlaneStatus{ReadyReplicas: 2}
		if err := r.observeReplicas(ctx, newControlPlane(), status); err == nil {
			t.Error("observeReplicas returned no error")
		}
		if status.ReadyReplicas != 2 {
			t.Errorf("the ready replicas are %d", status.ReadyReplicas)
		}
	})
}
