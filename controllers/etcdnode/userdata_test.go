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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

// The tests below pin how the inputs of the user data are read: which missing object requeues, and which failure
// is an error.

const testNamespace = "test"

func secretKeySelector(name, key string) corev1.SecretKeySelector {
	return corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
}

func testSecret(name, key, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name},
		Data:       map[string][]byte{key: []byte(value)},
	}
}

// testNodeUID is the UID of the EtcdNode of testEtcdNode.
const testNodeUID = "node-uid"

// ownedByTestNode gives an object the controller reference to the EtcdNode of testEtcdNode that the operator sets on
// the objects that it creates for the member.
func ownedByTestNode[T client.Object](obj T) T {
	obj.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: kubernetesimalv1alpha1.GroupVersion.String(),
		Kind:       "EtcdNode",
		Name:       "node",
		UID:        testNodeUID,
		Controller: ptr.To(true),
	}})
	return obj
}

func testService(name, clusterIP string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name},
		Spec:       corev1.ServiceSpec{ClusterIP: clusterIP},
	}
}

func testEtcdNode() (*kubernetesimalv1alpha1.EtcdNode, *kubernetesimalv1alpha1.EtcdNodeSpec, *kubernetesimalv1alpha1.EtcdNodeStatus) {
	node := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "node", UID: testNodeUID},
	}
	password := secretKeySelector("password", "password")
	spec := &kubernetesimalv1alpha1.EtcdNodeSpec{
		SSHPublicKeyRef:                secretKeySelector("ssh", "ssh.pub"),
		CACertificateRef:               secretKeySelector("ca-cert", "tls.crt"),
		CAPrivateKeyRef:                secretKeySelector("ca-key", "tls.key"),
		LoginPasswordSecretKeySelector: &password,
		ServiceRef:                     corev1.LocalObjectReference{Name: "etcd"},
	}
	status := &kubernetesimalv1alpha1.EtcdNodeStatus{
		PeerServiceRef: &corev1.LocalObjectReference{Name: "peer"},
	}
	return node, spec, status
}

// testClient serves objects, except those named in missing, and fails to get the one named failing.
func testClient(t *testing.T, objects []client.Object, missing, failing string) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	var served []client.Object
	for _, object := range objects {
		if object.GetName() != missing {
			served = append(served, object)
		}
	}
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(served...).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
			) error {
				if key.Name == failing {
					return apierrors.NewInternalError(errFailing)
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
}

var errFailing = &failingError{}

type failingError struct{}

func (*failingError) Error() string { return "the API server failed" }

// checkError fails t unless err is nil when want is empty, or contains want and requeues as wantRequeue says.
func checkError(t *testing.T, err error, want string, wantRequeue bool) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("got no error, want one that contains %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("got the error %q, want one that contains %q", err, want)
	}
	if got := errors.ShouldRequeue(err); got != wantRequeue {
		t.Errorf("the error %q requeues: %t, want %t", err, got, wantRequeue)
	}
}

func TestGetUserDataSecrets(t *testing.T) {
	objects := []client.Object{
		testSecret("ssh", "ssh.pub", "public key"),
		testSecret("ca-cert", "tls.crt", "certificate"),
		testSecret("ca-key", "tls.key", "private key"),
		testSecret("password", "password", "secret"),
	}
	for _, tc := range []struct {
		name             string
		missing, failing string
		missingKey       string
		want             string
		wantRequeue      bool
	}{
		{name: "all Secrets exist"},
		{name: "no SSH public key", missing: "ssh", want: "waiting for an SSH public key prepared", wantRequeue: true},
		{name: "the SSH public key fails", failing: "ssh", want: "unable to get an SSH public key"},
		{name: "no CA certificate", missing: "ca-cert", want: "waiting for a CA certificate prepared", wantRequeue: true},
		{name: "the CA certificate fails", failing: "ca-cert", want: "unable to get a CA certificate"},
		{name: "no CA private key", missing: "ca-key", want: "waiting for a CA private key prepared", wantRequeue: true},
		{name: "the CA private key fails", failing: "ca-key", want: "unable to get a CA private key"},
		// ETCD-026: a password Secret that does not exist yet is waited for, like the other Secrets.
		{name: "no login password", missing: "password", want: "waiting for a login password prepared", wantRequeue: true},
		{name: "the login password fails", failing: "password", want: "unable to get a login password"},
		// ETCD-026: so is a key that the password Secret does not have yet.
		{
			name: "no key of the login password", missingKey: "password",
			want: "waiting for a login password prepared", wantRequeue: true,
		},
		// The Secrets of the operator are read the same way, and a key that one of them lacks is waited for.
		{
			name: "no key of the SSH public key", missingKey: "ssh",
			want: "waiting for an SSH public key prepared", wantRequeue: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, spec, _ := testEtcdNode()
			served := objects
			if tc.missingKey != "" {
				served = nil
				for _, object := range objects {
					if object.GetName() == tc.missingKey {
						object = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: tc.missingKey}}
					}
					served = append(served, object)
				}
			}
			c := testClient(t, served, tc.missing, tc.failing)

			got, err := getUserDataSecrets(context.Background(), c, node, spec)
			checkError(t, err, tc.want, tc.wantRequeue)
			if tc.want != "" {
				return
			}
			want := userDataSecrets{
				publicKey:     []byte("public key"),
				caCertificate: []byte("certificate"),
				caPrivateKey:  []byte("private key"),
				loginPassword: "secret",
			}
			if string(got.publicKey) != string(want.publicKey) ||
				string(got.caCertificate) != string(want.caCertificate) ||
				string(got.caPrivateKey) != string(want.caPrivateKey) ||
				got.loginPassword != want.loginPassword {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}

	t.Run("no login password is asked for", func(t *testing.T) {
		node, spec, _ := testEtcdNode()
		spec.LoginPasswordSecretKeySelector = nil
		c := testClient(t, objects, "password", "")

		got, err := getUserDataSecrets(context.Background(), c, node, spec)
		checkError(t, err, "", false)
		if got.loginPassword != "" {
			t.Errorf("got the login password %q, want none", got.loginPassword)
		}
	})
}

func TestGetUserDataServices(t *testing.T) {
	for _, tc := range []struct {
		name             string
		etcdIP, peerIP   string
		missing, failing string
		want             string
		wantRequeue      bool
	}{
		{name: "both Services have a cluster IP", etcdIP: "10.0.0.1", peerIP: "10.0.0.2"},
		{
			name: "no etcd Service", etcdIP: "10.0.0.1", peerIP: "10.0.0.2", missing: "etcd",
			want: "waiting for the etcd Service prepared", wantRequeue: true,
		},
		{
			name: "the etcd Service fails", etcdIP: "10.0.0.1", peerIP: "10.0.0.2", failing: "etcd",
			want: "unable to get a service test/etcd",
		},
		{
			name: "the etcd Service has no cluster IP", peerIP: "10.0.0.2",
			want: "waiting for a cluster IP of the etcd Service prepared", wantRequeue: true,
		},
		{
			name: "no peer Service", etcdIP: "10.0.0.1", peerIP: "10.0.0.2", missing: "peer",
			want: "waiting for the etcd peer Service prepared", wantRequeue: true,
		},
		{
			name: "the peer Service fails", etcdIP: "10.0.0.1", peerIP: "10.0.0.2", failing: "peer",
			want: "unable to get a peer service test/peer",
		},
		{
			name: "the peer Service has no cluster IP", etcdIP: "10.0.0.1",
			want: "waiting for a cluster IP of the etcd peer Service prepared", wantRequeue: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, spec, status := testEtcdNode()
			objects := []client.Object{testService("etcd", tc.etcdIP), testService("peer", tc.peerIP)}
			c := testClient(t, objects, tc.missing, tc.failing)

			service, peerService, err := getUserDataServices(context.Background(), c, node, spec, status)
			checkError(t, err, tc.want, tc.wantRequeue)
			if tc.want != "" {
				return
			}
			if service.Name != "etcd" || service.Spec.ClusterIP != tc.etcdIP {
				t.Errorf("got the Service %s with the cluster IP %q", service.Name, service.Spec.ClusterIP)
			}
			if peerService.Name != "peer" || peerService.Spec.ClusterIP != tc.peerIP {
				t.Errorf("got the peer Service %s with the cluster IP %q", peerService.Name, peerService.Spec.ClusterIP)
			}
		})
	}
}

func TestGetLoginUser(t *testing.T) {
	withAnnotation := func(secret *corev1.Secret, value string) *corev1.Secret {
		secret.Annotations = map[string]string{loginUserAnnotation: value}
		return secret
	}
	for _, tc := range []struct {
		name     string
		userData *corev1.Secret
		failing  string
		want     string
		wantErr  string
	}{
		{
			name:     "the user data records the login user",
			userData: withAnnotation(ownedByTestNode(testSecret("userdata-node", "userdata", "")), loginUser),
			want:     loginUser,
		},
		{
			name:     "the user data of an earlier member records no user",
			userData: ownedByTestNode(testSecret("userdata-node", "userdata", "")),
			want:     earlierLoginUser,
		},
		{
			name:     "the user data records an empty user",
			userData: withAnnotation(ownedByTestNode(testSecret("userdata-node", "userdata", "")), ""),
			want:     earlierLoginUser,
		},
		{
			name:     "the user data is not owned by the member",
			userData: withAnnotation(testSecret("userdata-node", "userdata", ""), "someone"),
			wantErr:  "not owned",
		},
		{
			name:    "there is no user data",
			wantErr: "not found",
		},
		{
			name:     "the user data cannot be read",
			userData: ownedByTestNode(testSecret("userdata-node", "userdata", "")),
			failing:  "userdata-node",
			wantErr:  "the API server failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, _, _ := testEtcdNode()
			var objects []client.Object
			if tc.userData != nil {
				objects = append(objects, tc.userData)
			}
			c := testClient(t, objects, "", tc.failing)

			got, err := getLoginUser(context.Background(), c, node)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got the user %q and the error %v, want an error that contains %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got the user %q, want %q", got, tc.want)
			}
		})
	}
}
