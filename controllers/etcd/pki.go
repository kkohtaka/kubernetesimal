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

package etcd

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

func newCACertificateName(obj client.Object) string {
	return "ca-" + obj.GetName()
}

func newCACertificateIssuerName(obj client.Object) string {
	return obj.GetName()
}

func reconcileCACertificate(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	_ *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
	keySize int,
) (*corev1.SecretKeySelector, *corev1.SecretKeySelector, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileCACertificate")
	defer span.End()

	if status.CAPrivateKeyRef != nil {
		if name := status.CAPrivateKeyRef.Name; name != newCACertificateName(obj) {
			return nil, nil, fmt.Errorf("invalid Secret name %s to store a CA private key", name)
		}
	}
	if status.CACertificateRef != nil {
		if name := status.CACertificateRef.Name; name != newCACertificateName(obj) {
			return nil, nil, fmt.Errorf("invalid Secret name %s to store a CA certificate", name)
		}
	}

	var ca corev1.Secret
	if status.CAPrivateKeyRef != nil && status.CACertificateRef != nil {
		if err := c.Get(
			ctx,
			types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.CAPrivateKeyRef.Name},
			&ca,
		); err != nil {
			if !apierrors.IsNotFound(err) {
				return nil, nil, fmt.Errorf("unable to get a Secret for a CA certificate: %w", err)
			}
		} else if err := k8s_object.CheckOwned("Secret", &ca, obj); err != nil {
			return nil, nil, err
		} else {
			_, hasPublicKey := ca.Data[status.CACertificateRef.Key]
			_, hasPrivateKey := ca.Data[status.CAPrivateKeyRef.Key]
			if hasPublicKey && hasPrivateKey {
				return status.CACertificateRef, status.CAPrivateKeyRef, nil
			}
		}
	}

	certificate, privateKey, err := pki.CreateCertificateAuthority(newCACertificateIssuerName(obj), pki.WithKeySize(keySize))
	if err != nil {
		return nil, nil, fmt.Errorf("unable to create a CA certificate for etcd: %w", err)
	}
	if secret, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newCACertificateName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_secret.WithType(corev1.SecretTypeTLS),
		k8s_secret.WithDataWithKey(corev1.TLSCertKey, certificate),
		k8s_secret.WithDataWithKey(corev1.TLSPrivateKeyKey, privateKey),
	); err != nil {
		return nil, nil, fmt.Errorf("unable to prepare a Secret for a CA certificate for etcd: %w", err)
	} else {
		return &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secret.Name,
				},
				Key: corev1.TLSCertKey,
			},
			&corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secret.Name,
				},
				Key: corev1.TLSPrivateKeyKey,
			},
			nil
	}
}

func finalizeCACertificateSecret(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeCACertificateSecret")
	defer span.End()

	if finalized, err := finalizeSecretOfReferences(
		ctx, c, obj, &status.CACertificateRef, &status.CAPrivateKeyRef,
	); err != nil {
		return status, err
	} else if finalized {
		log.FromContext(ctx).Info("CA certificate was finalized.")
	}
	return status, nil
}

func newClientCertificateName(obj client.Object) string {
	return "api-client-" + obj.GetName()
}

func newPeerCertificateName(obj client.Object) string {
	return "peer-" + obj.GetName()
}

// reconcileClientCertificate creates the Secret with the client certificate of ETCD-011, and replaces the certificate
// and its private key in it once the certificate is due for the validity (ETCD-192). It returns the references to the
// certificate and to the key, and when the certificate becomes due.
func reconcileClientCertificate(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
	keySize int,
	validity time.Duration,
) (*corev1.SecretKeySelector, *corev1.SecretKeySelector, time.Time, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileClientCertificate")
	defer span.End()

	if status.ClientPrivateKeyRef != nil {
		if name := status.ClientPrivateKeyRef.Name; name != newClientCertificateName(obj) {
			return nil, nil, time.Time{}, fmt.Errorf("invalid Secret name %s to store a client private key", name)
		}
	}
	if status.ClientCertificateRef != nil {
		if name := status.ClientCertificateRef.Name; name != newClientCertificateName(obj) {
			return nil, nil, time.Time{}, fmt.Errorf("invalid Secret name %s to store a client certificate", name)
		}
	}

	var secret corev1.Secret
	if status.ClientPrivateKeyRef != nil && status.ClientCertificateRef != nil {
		if err := c.Get(
			ctx,
			types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.ClientPrivateKeyRef.Name},
			&secret,
		); err != nil {
			if !apierrors.IsNotFound(err) {
				return nil, nil, time.Time{}, fmt.Errorf("unable to get a Secret for a client certificate: %w", err)
			}
		} else if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return nil, nil, time.Time{}, err
		} else {
			certificatePEM, hasPublicKey := secret.Data[status.ClientCertificateRef.Key]
			_, hasPrivateKey := secret.Data[status.ClientPrivateKeyRef.Key]
			if hasPublicKey && hasPrivateKey {
				dueAt, err := replaceDueClientCertificate(
					ctx, c, obj, status, &secret, certificatePEM, keySize, validity)
				if err != nil {
					return nil, nil, time.Time{}, err
				}
				return status.ClientCertificateRef, status.ClientPrivateKeyRef, dueAt, nil
			}
		}
	}

	certificate, privateKey, err := issueClientCertificate(ctx, c, obj, status, keySize, validity)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	created, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newClientCertificateName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_secret.WithType(corev1.SecretTypeTLS),
		k8s_secret.WithDataWithKey(corev1.TLSCertKey, certificate),
		k8s_secret.WithDataWithKey(corev1.TLSPrivateKeyKey, privateKey),
	)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("unable to prepare a Secret for a client certificate for etcd: %w", err)
	}
	// The Secret may be one that existed already, whose certificate is looked at again when it becomes due.
	_, dueAt := pki.IsDuePEM(created.Data[corev1.TLSCertKey], validity, time.Now())
	return &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: created.Name},
			Key:                  corev1.TLSCertKey,
		},
		&corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: created.Name},
			Key:                  corev1.TLSPrivateKeyKey,
		},
		dueAt,
		nil
}

// replaceDueClientCertificate replaces the client certificate and its private key in the Secret of ETCD-011, which the
// Etcd object owns, when the certificate is due, and returns when the certificate that the Secret then holds becomes
// due. A Secret that is being deleted is left as it is, and the zero time is returned for it. The Secret is updated with
// the resource version that it was read with, so that a change in between makes the reconciler read it again.
func replaceDueClientCertificate(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
	secret *corev1.Secret,
	certificatePEM []byte,
	keySize int,
	validity time.Duration,
) (time.Time, error) {
	if !secret.DeletionTimestamp.IsZero() {
		return time.Time{}, nil
	}
	due, dueAt := pki.IsDuePEM(certificatePEM, validity, time.Now())
	if !due {
		return dueAt, nil
	}
	certificate, privateKey, err := issueClientCertificate(ctx, c, obj, status, keySize, validity)
	if err != nil {
		return time.Time{}, err
	}
	replaced := secret.DeepCopy()
	replaced.Data[status.ClientCertificateRef.Key] = certificate
	replaced.Data[status.ClientPrivateKeyRef.Key] = privateKey
	if err := c.Update(ctx, replaced); err != nil {
		return time.Time{}, fmt.Errorf("unable to replace the client certificate in the Secret %s: %w", secret.Name, err)
	}
	_, dueAt = pki.IsDuePEM(certificate, validity, time.Now())
	log.FromContext(ctx).Info("The client certificate was replaced.", "secret", secret.Name, "dueAt", dueAt)
	return dueAt, nil
}

// issueClientCertificate issues a client certificate of ETCD-011 and its private key, signed by the authority that the
// status names, valid as ETCD-190 says.
func issueClientCertificate(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
	keySize int,
	validity time.Duration,
) ([]byte, []byte, error) {
	caCert, err := k8s_secret.GetCertificateFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.CACertificateRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA certificate prepared")
		}
		return nil, nil, fmt.Errorf("unable to load a CA certificate from a Secret: %w", err)
	}

	caPrivateKey, err := k8s_secret.GetPrivateKeyFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.CAPrivateKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA private key prepared")
		}
		return nil, nil, fmt.Errorf("unable to load a CA private key from a Secret: %w", err)
	}

	certificate, privateKey, err := pki.IssueClientCertificate(
		newClientCertificateName(obj),
		nil,
		caCert,
		caPrivateKey,
		pki.WithKeySize(keySize),
		pki.WithValidity(validity),
		pki.WithBackdate(pki.EtcdCertificateBackdate),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to create a client certificate for etcd: %w", err)
	}
	return certificate, privateKey, nil
}

func reconcilePeerCertificate(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	_ *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
	keySize int,
) (*corev1.SecretKeySelector, *corev1.SecretKeySelector, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcilePeerCertificate")
	defer span.End()

	if status.PeerPrivateKeyRef != nil {
		if name := status.PeerPrivateKeyRef.Name; name != newPeerCertificateName(obj) {
			return nil, nil, fmt.Errorf("invalid Secret name %s to store a private key for peer communication", name)
		}
	}
	if status.PeerCertificateRef != nil {
		if name := status.PeerCertificateRef.Name; name != newPeerCertificateName(obj) {
			return nil, nil, fmt.Errorf("invalid Secret name %s to store a certificate for peer communication", name)
		}
	}

	var secret corev1.Secret
	if status.PeerPrivateKeyRef != nil && status.PeerCertificateRef != nil {
		if err := c.Get(
			ctx,
			types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.PeerPrivateKeyRef.Name},
			&secret,
		); err != nil {
			if !apierrors.IsNotFound(err) {
				return nil, nil, fmt.Errorf("unable to get a Secret for a certificate for peer communication: %w", err)
			}
		} else if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return nil, nil, err
		} else {
			_, hasPublicKey := secret.Data[status.PeerCertificateRef.Key]
			_, hasPrivateKey := secret.Data[status.PeerPrivateKeyRef.Key]
			if hasPublicKey && hasPrivateKey {
				return status.PeerCertificateRef, status.PeerPrivateKeyRef, nil
			}
		}
	}

	caCert, err := k8s_secret.GetCertificateFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.CACertificateRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA certificate prepared")
		}
		return nil, nil, fmt.Errorf("unable to load a CA certificate from a Secret: %w", err)
	}

	caPrivateKey, err := k8s_secret.GetPrivateKeyFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.CAPrivateKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA private key prepared")
		}
		return nil, nil, fmt.Errorf("unable to load a CA private key from a Secret: %w", err)
	}

	certificate, privateKey, err := pki.IssueClientCertificate(
		newPeerCertificateName(obj),
		nil,
		caCert,
		caPrivateKey,
		pki.WithKeySize(keySize),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to create a certificate for etcd peer communication: %w", err)
	}
	if secret, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		newPeerCertificateName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_secret.WithType(corev1.SecretTypeTLS),
		k8s_secret.WithDataWithKey(corev1.TLSCertKey, certificate),
		k8s_secret.WithDataWithKey(corev1.TLSPrivateKeyKey, privateKey),
	); err != nil {
		return nil, nil, fmt.Errorf("unable to prepare a Secret for a certificate for etcd peer communication: %w", err)
	} else {
		return &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secret.Name,
				},
				Key: corev1.TLSCertKey,
			},
			&corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secret.Name,
				},
				Key: corev1.TLSPrivateKeyKey,
			},
			nil
	}
}

func finalizeClientCertificateSecret(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeClientCertificateSecret")
	defer span.End()

	if finalized, err := finalizeSecretOfReferences(
		ctx, c, obj, &status.ClientCertificateRef, &status.ClientPrivateKeyRef,
	); err != nil {
		return status, err
	} else if finalized {
		log.FromContext(ctx).Info("Client certificate was finalized.")
	}
	return status, nil
}

func finalizePeerCertificateSecret(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizePeerCertificateSecret")
	defer span.End()

	if finalized, err := finalizeSecretOfReferences(
		ctx, c, obj, &status.PeerCertificateRef, &status.PeerPrivateKeyRef,
	); err != nil {
		return status, err
	} else if finalized {
		log.FromContext(ctx).Info("Peer certificate was finalized.")
	}
	return status, nil
}

// finalizeSecretOfReferences deletes the Secrets that references in the status of an Etcd object name, such as the
// references to the certificate and to the private key of one Secret, and waits until they are gone. Only then does it
// clear the references, so that the status names no Secret that is gone and every Secret that is not. It reports
// whether there was a reference to clear: a call whose references are already cleared has nothing left to do.
func finalizeSecretOfReferences(
	ctx context.Context,
	c client.Client,
	owner client.Object,
	refs ...**corev1.SecretKeySelector,
) (bool, error) {
	set := false
	for _, ref := range refs {
		if *ref == nil {
			continue
		}
		set = true
		if err := finalizer.FinalizeSecret(ctx, c, owner, owner.GetNamespace(), (*ref).Name); err != nil {
			return false, err
		}
	}
	for _, ref := range refs {
		*ref = nil
	}
	return set, nil
}
