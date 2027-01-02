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
	"bytes"
	"context"
	"crypto/rand"
	stderrors "errors"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
)

// These unit tests cover what the envtest suite does not reach of the encryption configuration of a control plane:
// a control plane whose API server runs without one, as one of an earlier release does, a Secret that exists before
// the first replica, one that is in the way or cannot be read, one that is gone, and the errors of the API server of
// the management cluster. The requirements are claimed by the suite in test/envtest/controlplane. No test prints the
// data of a Secret.

// testEncryptionSecretName is the name of the Secret of CP-210 of the Etcd object of newReadyEtcd.
const testEncryptionSecretName = "encryption-config-etcd"

// newOwnedReadyEtcd returns the Etcd object of newReadyEtcd with a UID, which the owner reference of the Secret names.
func newOwnedReadyEtcd() *kubernetesimalv1alpha1.Etcd {
	e := newReadyEtcd()
	e.UID = "uid-etcd"
	return e
}

// getEncryptionSecret returns the Secret of CP-210 of the Etcd object of newReadyEtcd.
func getEncryptionSecret(t *testing.T, c client.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: testEncryptionSecretName}, &secret)
	return &secret, err
}

// newEncryptionSecret returns a Secret of CP-210 in the form WriteKey, owned by owner when it is not nil.
func newEncryptionSecret(t *testing.T, owner *kubernetesimalv1alpha1.Etcd) *corev1.Secret {
	t.Helper()
	key, err := encryptionconfig.NewKey(rand.Reader, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, err := encryptionconfig.WriteKey(key).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: testEncryptionSecretName},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{encryptionconfig.ConfigKey: data},
	}
	if owner != nil {
		secret.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Etcd", Name: owner.Name, UID: owner.UID,
			Controller: new(true), BlockOwnerDeletion: new(true),
		}}
	}
	return secret
}

// mountsEncryptionConfig returns whether the Pod template of a Deployment gives the API server an encryption
// configuration: a volume from the Secret of CP-210, or an argument that names one.
func mountsEncryptionConfig(deployment *appsv1.Deployment) bool {
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Secret != nil && volume.Secret.SecretName == testEncryptionSecretName {
			return true
		}
	}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		for _, arg := range slices.Concat(container.Command, container.Args) {
			if strings.HasPrefix(arg, "--encryption-provider-config") {
				return true
			}
		}
	}
	return false
}

func TestReconcileCreatesTheEncryptionConfigOfANewControlPlane(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlaneWithEndpoint(), newOwnedReadyEtcd(), newEtcdAuthority(t))
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}
	secret, err := getEncryptionSecret(t, r.Client)
	if err != nil {
		t.Fatalf("the Secret of the encryption configuration was not created: %v", err)
	}
	if !metav1.IsControlledBy(secret, newOwnedReadyEtcd()) || len(secret.OwnerReferences) != 1 {
		t.Errorf("the Secret is not owned by the Etcd object alone: %v", secret.OwnerReferences)
	}
	config, err := encryptionconfig.Parse(secret.Data[encryptionconfig.ConfigKey])
	if err != nil {
		t.Fatalf("the configuration cannot be parsed: %v", err)
	}
	if config.Form() != encryptionconfig.FormWriteKey {
		t.Errorf("the configuration has the form %v, want WriteKey", config.Form())
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if !mountsEncryptionConfig(deployment) {
		t.Error("the API server is not given the encryption configuration")
	}
}

// TestReconcileLeavesAnAPIServerWithoutEncryptionConfigAsItIs checks that a control plane whose API server runs
// without an encryption configuration, as one of an earlier release does, is not changed: the release with this
// step does not turn the encryption on for it (CP-215 is a later step).
func TestReconcileLeavesAnAPIServerWithoutEncryptionConfigAsItIs(t *testing.T) {
	cp := newControlPlane()
	cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: endpointHost(cp), Port: apiServerPort}
	r := newReconciler(t, interceptor.Funcs{}, cp, newOwnedReadyEtcd(), newEtcdAuthority(t))
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}

	// What a control plane of an earlier release has: the Deployment without the volume and the arguments, and no
	// Secret.
	ctx := context.Background()
	if err := r.Delete(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: testEncryptionSecretName},
	}); err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	withoutEncryption(deployment)
	if err := r.Update(ctx, deployment); err != nil {
		t.Fatal(err)
	}

	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	if _, err := getEncryptionSecret(t, r.Client); !apierrors.IsNotFound(err) {
		t.Errorf("the Secret of the encryption configuration was created for a running API server: %v", err)
	}
	deployment, err = getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if mountsEncryptionConfig(deployment) {
		t.Error("the API server of an earlier release was given an encryption configuration")
	}
}

// withoutEncryption takes the volume and the arguments of the encryption configuration out of a Deployment.
func withoutEncryption(deployment *appsv1.Deployment) {
	spec := &deployment.Spec.Template.Spec
	spec.Volumes = slices.DeleteFunc(spec.Volumes, func(volume corev1.Volume) bool {
		return volume.Secret != nil && volume.Secret.SecretName == testEncryptionSecretName
	})
	for i := range spec.Containers {
		container := &spec.Containers[i]
		container.Command = slices.DeleteFunc(container.Command, func(arg string) bool {
			return strings.HasPrefix(arg, "--encryption-provider-config")
		})
		container.VolumeMounts = slices.DeleteFunc(container.VolumeMounts, func(mount corev1.VolumeMount) bool {
			return strings.Contains(mount.Name, "encryption")
		})
	}
}

func TestReconcileUsesTheEncryptionConfigThatExists(t *testing.T) {
	e := newOwnedReadyEtcd()
	existing := newEncryptionSecret(t, e)
	r := newReconciler(t, interceptor.Funcs{}, newControlPlaneWithEndpoint(), e, newEtcdAuthority(t), existing)
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}
	secret, err := getEncryptionSecret(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(secret.Data[encryptionconfig.ConfigKey], existing.Data[encryptionconfig.ConfigKey]) {
		t.Error("the configuration of the Secret that exists was changed")
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if !mountsEncryptionConfig(deployment) {
		t.Error("the API server is not given the encryption configuration")
	}
}

func TestReconcileWaitsForAnEncryptionConfigThatCannotBeUsed(t *testing.T) {
	e := newOwnedReadyEtcd()
	invalid := newEncryptionSecret(t, e)
	invalid.Data[encryptionconfig.ConfigKey] = []byte("kind: EncryptionConfiguration\n")
	foreign := newEncryptionSecret(t, nil)
	otherOwner := newEncryptionSecret(t, &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Name: "etcd", UID: "uid-an-earlier-etcd"},
	})
	for name, secret := range map[string]*corev1.Secret{
		"one that the operator does not own":    foreign,
		"one owned by an earlier Etcd object":   otherOwner,
		"one whose configuration is not a form": invalid,
	} {
		t.Run(name, func(t *testing.T) {
			r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), e, newEtcdAuthority(t), secret)
			if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
				t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
			}
			if _, err := getDeployment(t, r.Client); !apierrors.IsNotFound(err) {
				t.Errorf("the API server was started with a Secret that cannot be used: %v", err)
			}
			current, err := getEncryptionSecret(t, r.Client)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(current.Data[encryptionconfig.ConfigKey], secret.Data[encryptionconfig.ConfigKey]) {
				t.Error("the Secret was changed")
			}
		})
	}
}

// TestReconcileWaitsForTheEncryptionConfigOfAnEncryptedAPIServer checks that no new key is created for an API server
// that was started with an encryption configuration whose Secret is gone, because the data in etcd may need the key
// that is lost (CP-235 is a later step).
func TestReconcileWaitsForTheEncryptionConfigOfAnEncryptedAPIServer(t *testing.T) {
	cp := newControlPlane()
	cp.Spec.ControlPlaneEndpoint = &kubernetesimalv1alpha1.APIEndpoint{Host: endpointHost(cp), Port: apiServerPort}
	r := newReconciler(t, interceptor.Funcs{}, cp, newOwnedReadyEtcd(), newEtcdAuthority(t))
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: testEncryptionSecretName},
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
		t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
	}
	if _, err := getEncryptionSecret(t, r.Client); !apierrors.IsNotFound(err) {
		t.Errorf("a new Secret was created for an API server that had one: %v", err)
	}
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	if !mountsEncryptionConfig(deployment) {
		t.Error("the encryption configuration was taken away from the API server")
	}
}

func TestReconcileFailsOnTheEncryptionConfig(t *testing.T) {
	isEncryptionSecret := func(obj client.Object) bool {
		_, ok := obj.(*corev1.Secret)
		return ok && obj.GetName() == testEncryptionSecretName
	}
	for name, funcs := range map[string]interceptor.Funcs{
		"getting the Secret": {
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
				opts ...client.GetOption,
			) error {
				if _, ok := obj.(*corev1.Secret); ok && key.Name == testEncryptionSecretName {
					return errInjected
				}
				return c.Get(ctx, key, obj, opts...)
			},
		},
		"creating the Secret": {
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if isEncryptionSecret(obj) {
					return errInjected
				}
				return c.Create(ctx, obj, opts...)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReconciler(t, funcs, newControlPlaneWithEndpoint(), newOwnedReadyEtcd(), newEtcdAuthority(t))
			if _, err := reconcileAfterCheck(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
			if _, err := getDeployment(t, r.Client); !apierrors.IsNotFound(err) {
				t.Errorf("the API server was started without its encryption configuration: %v", err)
			}
		})
	}
}

// TestReconcileAppliesNoStatusWhileNothingChanges checks that a pass after the check of the etcd cluster applies no
// status when nothing changed since the last pass: the status that the last pass wrote reads back the same, the time
// of the last check among it, so that a pass that reads an older status from the cache does not write it back over
// what another writer wrote in between.
func TestReconcileAppliesNoStatusWhileNothingChanges(t *testing.T) {
	var applies int
	r := newReconciler(t, interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, subResource string,
			obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			applies++
			return c.SubResource(subResource).Apply(ctx, obj, opts...)
		},
	}, newControlPlaneWithEndpoint(), newOwnedReadyEtcd(), newEtcdAuthority(t))
	if _, err := reconcileAfterCheck(t, r); err != nil {
		t.Fatal(err)
	}
	// A replica that the Deployment counts, so that the status reports the check.
	deployment, err := getDeployment(t, r.Client)
	if err != nil {
		t.Fatal(err)
	}
	deployment.Status.Replicas = 1
	if err := r.Status().Update(context.Background(), deployment); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	var cp kubernetesimalv1alpha1.ControlPlane
	if err := r.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "cp"}, &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Status.Encryption == nil || cp.Status.Encryption.LastCheckTime == nil {
		t.Fatalf("the status does not record the check: %+v", cp.Status.Encryption)
	}

	applies = 0
	if _, err := reconcile(t, r); err != nil {
		t.Fatal(err)
	}
	if applies != 0 {
		t.Errorf("a pass applied the status %d times while nothing changed, want none", applies)
	}
}
