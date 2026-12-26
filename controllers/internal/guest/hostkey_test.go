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

package guest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The tests below pin how the host key of a virtual machine is created and read. The requirements that it serves are
// claimed by the tests in envtest.

const (
	testNamespace    = "test"
	testNodeUID      = "node-uid"
	testHostKeyName  = "ssh-host-keypair-node"
	testUserDataName = "userdata-node"
)

var errFailing = errors.New("the test makes this request fail")

func hostKeyScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func testEtcdNode() *kubernetesimalv1alpha1.EtcdNode {
	return &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "node", UID: testNodeUID},
	}
}

func testSecret(name, key, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name},
		Data:       map[string][]byte{key: []byte(value)},
	}
}

// ownedByTestNode gives an object the controller reference to the EtcdNode of testEtcdNode.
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

// testClient serves objects, and fails to get the one named failing.
func testClient(t *testing.T, objects []client.Object, failing string) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(hostKeyScheme(t)).
		WithObjects(objects...).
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

func TestGenerateHostKey(t *testing.T) {
	key, err := GenerateHostKey(bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(key.PrivateKey)
	if err != nil {
		t.Fatalf("the private key cannot be read: %v", err)
	}
	publicKey, _, _, _, err := ssh.ParseAuthorizedKey(key.PublicKey)
	if err != nil {
		t.Fatalf("the public key cannot be read: %v", err)
	}
	if publicKey.Type() != ssh.KeyAlgoED25519 || !bytes.Equal(publicKey.Marshal(), signer.PublicKey().Marshal()) {
		t.Errorf("got the public key %s for a private key of %s", ssh.FingerprintSHA256(publicKey),
			ssh.FingerprintSHA256(signer.PublicKey()))
	}

	if _, err := GenerateHostKey(bytes.NewReader(nil)); err == nil {
		t.Error("got no error without randomness")
	}
}

func TestReconcileHostKey(t *testing.T) {
	node := testEtcdNode()
	scheme := hostKeyScheme(t)

	t.Run("a machine without user data gets a new key, and keeps it", func(t *testing.T) {
		c := testClient(t, nil, "")
		first, err := ReconcileHostKey(context.Background(), c, scheme, node, testHostKeyName, testUserDataName)
		if err != nil || first == nil {
			t.Fatalf("got the key %v and the error %v", first, err)
		}
		second, err := ReconcileHostKey(context.Background(), c, scheme, node, testHostKeyName, testUserDataName)
		if err != nil || second == nil {
			t.Fatalf("got the key %v and the error %v", second, err)
		}
		if !bytes.Equal(first.PrivateKey, second.PrivateKey) || !bytes.Equal(first.PublicKey, second.PublicKey) {
			t.Error("the key changed")
		}
		public, err := GetHostPublicKey(context.Background(), c, node, testHostKeyName)
		if err != nil || !bytes.Equal(public, first.PublicKey) {
			t.Errorf("got the public key %q and the error %v, want %q", public, err, first.PublicKey)
		}
	})

	t.Run("a machine with user data and no Secret gets no key", func(t *testing.T) {
		c := testClient(t, []client.Object{ownedByTestNode(testSecret(testUserDataName, "userdata", "#cloud-config"))}, "")
		key, err := ReconcileHostKey(context.Background(), c, scheme, node, testHostKeyName, testUserDataName)
		if err != nil || key != nil {
			t.Fatalf("got the key %v and the error %v, want neither", key, err)
		}
		var secret corev1.Secret
		err = c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testHostKeyName}, &secret)
		if err == nil {
			t.Error("a Secret of a host key was created")
		}
	})

	for _, failing := range []string{testHostKeyName, testUserDataName} {
		t.Run("reading "+failing+" fails", func(t *testing.T) {
			c := testClient(t, nil, failing)
			key, err := ReconcileHostKey(context.Background(), c, scheme, node, testHostKeyName, testUserDataName)
			if key != nil || !apierrors.IsInternalError(err) {
				t.Errorf("got the key %v and the error %v, want the error of the API server", key, err)
			}
		})
	}
}

func TestFinalizeHostKey(t *testing.T) {
	node := testEtcdNode()
	c := testClient(t, []client.Object{ownedByTestNode(testSecret(testHostKeyName, SSHPublicKeyKey, "key"))}, "")
	for i := 0; i < 2; i++ {
		if err := FinalizeHostKey(context.Background(), c, node, testHostKeyName); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
	}
	var secret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testHostKeyName},
		&secret); err == nil {
		t.Error("the Secret is still there")
	}
}
