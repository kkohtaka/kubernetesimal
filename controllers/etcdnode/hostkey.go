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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"

	"go.opentelemetry.io/otel/trace"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// newHostKeySecretName returns the name of the Secret that holds the SSH host key of a member (ETCD-091).
func newHostKeySecretName(obj client.Object) string {
	return "ssh-host-keypair-" + obj.GetName()
}

// hostKey is the SSH host key of a member: the private key as an OpenSSH PEM block, and the public key as a line of
// an authorized_keys file.
type hostKey struct {
	privateKey []byte
	publicKey  []byte
}

// generateHostKey generates an Ed25519 SSH host key from the randomness of random.
func generateHostKey(random io.Reader) (*hostKey, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(random)
	if err != nil {
		return nil, fmt.Errorf("unable to generate an Ed25519 key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	if err != nil {
		return nil, fmt.Errorf("unable to encode an Ed25519 private key: %w", err)
	}
	sshPublicKey, err := ssh.NewPublicKey(publicKey)
	if err != nil {
		return nil, fmt.Errorf("unable to encode an Ed25519 public key: %w", err)
	}
	return &hostKey{
		privateKey: pem.EncodeToMemory(block),
		publicKey:  ssh.MarshalAuthorizedKey(sshPublicKey),
	}, nil
}

// reconcileHostKey returns the SSH host key of a member, from its Secret. While the member has no user data yet, it
// generates the key and creates the Secret first. Once the member has user data, the key in it is the one its
// virtual machine has, and a new key could never match it, so a missing Secret is not created again and no key is
// returned.
//
// The Secret is created only once and never changed, and it is created before the user data, so that a member
// whose user data exists has had its Secret.
func reconcileHostKey(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
) (*hostKey, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileHostKey")
	defer span.End()

	var secret corev1.Secret
	err := c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: newHostKeySecretName(obj)}, &secret)
	if err == nil {
		if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return nil, err
		}
		return hostKeyOfSecret(&secret), nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the Secret of the SSH host key: %w", err)
	}

	var userData corev1.Secret
	err = c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: newUserDataName(obj)}, &userData)
	if err == nil {
		if err := k8s_object.CheckOwned("Secret", &userData, obj); err != nil {
			return nil, err
		}
		log.FromContext(ctx).Info("The member has user data and no Secret of its SSH host key. No new key is created.")
		return nil, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the user data: %w", err)
	}

	key, err := generateHostKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	created, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newHostKeySecretName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_secret.WithType(corev1.SecretTypeSSHAuth),
		k8s_secret.WithDataWithKey(corev1.SSHAuthPrivateKey, key.privateKey),
		k8s_secret.WithDataWithKey(sshPublicKeyKey, key.publicKey),
	)
	if err != nil {
		return nil, fmt.Errorf("unable to create the Secret of the SSH host key: %w", err)
	}
	// Another pass may have created the Secret first. Its key is the one that counts.
	return hostKeyOfSecret(created), nil
}

// sshPublicKeyKey is the key of the public key in a Secret of the type kubernetes.io/ssh-auth, as the Secret of the
// SSH key pair of a cluster has it.
const sshPublicKeyKey = "ssh-publickey"

func hostKeyOfSecret(secret *corev1.Secret) *hostKey {
	return &hostKey{
		privateKey: secret.Data[corev1.SSHAuthPrivateKey],
		publicKey:  secret.Data[sshPublicKeyKey],
	}
}

// getHostPublicKey returns the public SSH host key of a member, as a line of an authorized_keys file, from its
// Secret. It returns an error that apierrors.IsNotFound recognizes when the Secret does not exist, and a NotOwnedError
// when the Secret is not the member's.
func getHostPublicKey(ctx context.Context, c client.Client, obj client.Object) ([]byte, error) {
	var secret corev1.Secret
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: newHostKeySecretName(obj)},
		&secret,
	); err != nil {
		return nil, err
	}
	if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
		return nil, err
	}
	return secret.Data[sshPublicKeyKey], nil
}

// finalizeHostKey deletes the Secret of the SSH host key of a member. The Secret is owned by the member, and the
// garbage collector would delete it after the member is gone. It is deleted here, like the virtual machine, so that
// the member is gone only once its key is. A Secret of that name that the member does not control is not the
// operator's (ETCD-104), and is left as it is.
func finalizeHostKey(ctx context.Context, c client.Client, obj client.Object) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeHostKey")
	defer span.End()

	var secret corev1.Secret
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: newHostKeySecretName(obj)},
		&secret,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to get the Secret of the SSH host key: %w", err)
	}
	if !metav1.IsControlledBy(&secret, obj) {
		log.FromContext(ctx).Info("The Secret of the SSH host key is not owned by the operator, and is left as it is.",
			"name", secret.Name)
		return nil
	}
	if err := c.Delete(ctx, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to delete the Secret of the SSH host key: %w", err)
	}
	log.FromContext(ctx).Info("The Secret of the SSH host key was deleted.", "name", secret.Name)
	return nil
}
