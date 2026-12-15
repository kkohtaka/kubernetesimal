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
	"bytes"
	"context"
	"testing"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The tests below pin how the host key of a member is created and read. The requirements that it serves are claimed
// by the tests in envtest.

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

func TestGenerateHostKey(t *testing.T) {
	key, err := generateHostKey(bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(key.privateKey)
	if err != nil {
		t.Fatalf("the private key cannot be read: %v", err)
	}
	publicKey, _, _, _, err := ssh.ParseAuthorizedKey(key.publicKey)
	if err != nil {
		t.Fatalf("the public key cannot be read: %v", err)
	}
	if publicKey.Type() != ssh.KeyAlgoED25519 || !bytes.Equal(publicKey.Marshal(), signer.PublicKey().Marshal()) {
		t.Errorf("got the public key %s for a private key of %s", ssh.FingerprintSHA256(publicKey),
			ssh.FingerprintSHA256(signer.PublicKey()))
	}

	if _, err := generateHostKey(bytes.NewReader(nil)); err == nil {
		t.Error("got no error without randomness")
	}
}

func TestReconcileHostKey(t *testing.T) {
	node, _, _ := testEtcdNode()
	scheme := hostKeyScheme(t)

	t.Run("a member without user data gets a new key, and keeps it", func(t *testing.T) {
		c := testClient(t, nil, "", "")
		first, err := reconcileHostKey(context.Background(), c, scheme, node)
		if err != nil || first == nil {
			t.Fatalf("got the key %v and the error %v", first, err)
		}
		second, err := reconcileHostKey(context.Background(), c, scheme, node)
		if err != nil || second == nil {
			t.Fatalf("got the key %v and the error %v", second, err)
		}
		if !bytes.Equal(first.privateKey, second.privateKey) || !bytes.Equal(first.publicKey, second.publicKey) {
			t.Error("the key changed")
		}
	})

	t.Run("a member with user data and no Secret gets no key", func(t *testing.T) {
		c := testClient(t, []client.Object{ownedByTestNode(testSecret(newUserDataName(node), "userdata", "#cloud-config"))}, "", "")
		key, err := reconcileHostKey(context.Background(), c, scheme, node)
		if err != nil || key != nil {
			t.Fatalf("got the key %v and the error %v, want neither", key, err)
		}
		var secret corev1.Secret
		err = c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: newHostKeySecretName(node)},
			&secret)
		if err == nil {
			t.Error("a Secret of a host key was created")
		}
	})

	for _, failing := range []string{newHostKeySecretName(node), newUserDataName(node)} {
		t.Run("reading "+failing+" fails", func(t *testing.T) {
			c := testClient(t, nil, "", failing)
			key, err := reconcileHostKey(context.Background(), c, scheme, node)
			if key != nil || !apierrors.IsInternalError(err) {
				t.Errorf("got the key %v and the error %v, want the error of the API server", key, err)
			}
		})
	}
}

func TestFinalizeHostKey(t *testing.T) {
	node, _, _ := testEtcdNode()
	c := testClient(t, []client.Object{ownedByTestNode(testSecret(newHostKeySecretName(node), sshPublicKeyKey, "key"))}, "", "")
	for i := 0; i < 2; i++ {
		if err := finalizeHostKey(context.Background(), c, node); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
	}
	var secret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: newHostKeySecretName(node)},
		&secret); err == nil {
		t.Error("the Secret is still there")
	}
}
