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
	"crypto/rand"
	"fmt"

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// encryptionConfigPrefix is the prefix of the name of the Secret with the encryption keys of the etcd cluster of
	// an Etcd object, whose name follows it (CP-210).
	encryptionConfigPrefix = "encryption-config-"
	// encryptionConfigVolume is the name of the volume of the API server with the encryption configuration.
	encryptionConfigVolume = "encryption-config"
)

// encryptionConfigName returns the name of the Secret with the encryption keys of the etcd cluster of a control
// plane (CP-210).
func encryptionConfigName(spec *kubernetesimalv1alpha1.ControlPlaneSpec) string {
	return encryptionConfigPrefix + spec.EtcdRef.Name
}

// encryptionConfigOfDeployment returns the name of the Secret whose encryption configuration the Pod template of a
// Deployment of the API server gives it, or "" when it gives it none, as one of an earlier release does.
func encryptionConfigOfDeployment(deployment *appsv1.Deployment) string {
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Name == encryptionConfigVolume && volume.Secret != nil {
			return volume.Secret.SecretName
		}
	}
	return ""
}

// reconcileEncryptionConfig returns the name of the Secret whose encryption configuration the API server of a
// control plane that has the etcd cluster (CP-023) reads, or "" when it reads none. deployment is the Deployment of
// the API server, or nil when there is none yet.
//
// Before the first replica of a control plane starts, a check of the etcd cluster has ended (CP-235). Without a
// Secret, it creates one in the form WriteKey, owned by the Etcd object, only when status.encryption names no key and
// the check found no encrypted value; a Secret that exists is used in the form that it holds (CP-210, CP-211,
// CP-213). An API server that runs without an encryption configuration keeps running without one: turning the
// encryption on for it is a later step of the plan (CP-215). It returns a RequeueError that wraps an encryptionHold
// while the Secret is missing a key that the control plane needs or cannot be used, and while a check runs, so that
// no key is created and no replica is started or changed (CP-236, CP-237).
func (r *Reconciler) reconcileEncryptionConfig(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	deployment *appsv1.Deployment,
	etcdAuthority *corev1.SecretKeySelector,
	previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus,
) (string, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEncryptionConfig")
	defer span.End()

	name := encryptionConfigName(spec)
	mounted := ""
	if deployment != nil {
		mounted = encryptionConfigOfDeployment(deployment)
		if mounted == "" {
			return "", nil
		}
	}

	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.decideWithoutSecret(ctx, obj, spec, etcdAuthority, previous, mounted != ""); err != nil {
			return "", err
		}
		return name, nil
	case err != nil:
		return "", fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}

	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: spec.EtcdRef.Name}, &e); err != nil {
		if apierrors.IsNotFound(err) && mounted != "" {
			// The API server keeps what it was started with, also without the Etcd object (CP-020).
			return mounted, nil
		}
		return "", fmt.Errorf("unable to get the Etcd object %s: %w", spec.EtcdRef.Name, err)
	}
	if !metav1.IsControlledBy(&secret, &e) {
		taken, err := r.takeOverEncryptionConfig(ctx, obj, spec, deployment, etcdAuthority, previous, &secret, &e)
		if err != nil {
			return "", err
		}
		if !taken {
			return "", &k8s_object.NotOwnedError{Kind: "Secret", Namespace: secret.Namespace, Name: secret.Name}
		}
	}
	config, err := encryptionconfig.Parse(secret.Data[encryptionconfig.ConfigKey])
	switch {
	case err != nil:
		return "", holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid, fmt.Sprintf(
			"The Secret %s holds no encryption configuration that the operator can use: %v. The operator changes "+
				"nothing of it and starts or changes no replica.", name, err))
	case len(secret.Data) != 1:
		return "", holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid, fmt.Sprintf(
			"The Secret %s has %d keys in its data, and an encryption configuration has config.yaml alone. The "+
				"operator changes nothing of it and starts or changes no replica.", name, len(secret.Data)))
	}

	// The check of a Secret that was missing says nothing about a later loss, which is checked again.
	check := r.lastKeyCheck(obj, spec)
	if check != nil && check.hash == keyCheckWithoutSecret && check.done {
		r.checks().forget(client.ObjectKeyFromObject(obj))
		check = nil
	}
	if deployment == nil {
		// A control plane without replicas learns what the values need from a check (CP-235).
		if check = r.keyCheck(ctx, obj, spec, etcdAuthority, keyCheckBeforeReplicas); check == nil {
			return "", holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer,
				"The control plane has no replica of the API server yet. The operator checks the values in etcd "+
					"before it starts the first replica.")
		}
	}
	if missing := missingKeys(neededKeys(previous, check), config.KeyNames()); len(missing) > 0 {
		return "", holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing,
			keysMissingMessage(name, true, missing, false))
	}
	return name, nil
}

// createEncryptionConfig creates the Secret with the encryption keys of the etcd cluster of a control plane, owned by
// the Etcd object, with one new key in the form WriteKey (CP-210, CP-211, CP-213). Only the name of the key is
// logged.
func (r *Reconciler) createEncryptionConfig(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: spec.EtcdRef.Name}, &e); err != nil {
		return fmt.Errorf("unable to get the Etcd object %s: %w", spec.EtcdRef.Name, err)
	}
	key, err := encryptionconfig.NewKey(rand.Reader, r.now())
	if err != nil {
		return fmt.Errorf("unable to create an encryption key: %w", err)
	}
	data, err := encryptionconfig.WriteKey(key).Marshal()
	if err != nil {
		return fmt.Errorf("unable to write the encryption configuration: %w", err)
	}
	secret := corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: obj.GetNamespace(), Name: encryptionConfigName(spec)},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{encryptionconfig.ConfigKey: data},
	}
	if err := ctrl.SetControllerReference(&e, &secret, r.Scheme); err != nil {
		return fmt.Errorf("unable to set the owner of the Secret %s: %w", secret.Name, err)
	}
	if err := r.Create(ctx, &secret); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Another pass created it, with another key. The next pass uses that one.
			return errors.NewRequeueError(fmt.Sprintf("the Secret %s was created meanwhile", secret.Name)).
				WithDelay(waitDelay)
		}
		return fmt.Errorf("unable to create the Secret %s: %w", secret.Name, err)
	}
	log.FromContext(ctx).Info("Created the Secret with the encryption keys of the etcd cluster.",
		"secret", secret.Name, "key", key.Name())
	return nil
}
