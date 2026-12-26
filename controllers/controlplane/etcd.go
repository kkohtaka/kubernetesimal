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
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

const (
	// etcdClientSuffix is the suffix of the name of the Secret with the etcd client certificate of the API server.
	etcdClientSuffix = "-apiserver-etcd-client"
	// etcdClientName is the common name of the etcd client certificate of the API server.
	etcdClientName = "kube-apiserver-etcd-client"

	// etcdRefIndex is the name of the field index of ControlPlane objects by the name of the Etcd object that they
	// name.
	etcdRefIndex = "spec.etcdRef.name"
)

// etcdRefOf returns the value of the field index etcdRefIndex for a ControlPlane object.
func etcdRefOf(obj client.Object) []string {
	cp, ok := obj.(*kubernetesimalv1alpha1.ControlPlane)
	if !ok || cp.Spec.EtcdRef.Name == "" {
		return nil
	}
	return []string{cp.Spec.EtcdRef.Name}
}

// sharingEtcd returns the requests for the ControlPlane objects of a namespace that name an Etcd object.
func (r *Reconciler) sharingEtcd(ctx context.Context, namespace, etcdName string) []ctrl.Request {
	var cps kubernetesimalv1alpha1.ControlPlaneList
	if err := r.List(ctx, &cps, client.InNamespace(namespace), client.MatchingFields{etcdRefIndex: etcdName}); err != nil {
		log.FromContext(ctx).Error(err, "Unable to list the control planes of an Etcd object.",
			"namespace", namespace, "etcd", etcdName)
		return nil
	}
	requests := make([]ctrl.Request, 0, len(cps.Items))
	for i := range cps.Items {
		requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&cps.Items[i])})
	}
	return requests
}

// controlPlanesOfEtcd maps an Etcd object to the ControlPlane objects that name it.
func (r *Reconciler) controlPlanesOfEtcd(ctx context.Context, obj client.Object) []ctrl.Request {
	return r.sharingEtcd(ctx, obj.GetNamespace(), obj.GetName())
}

// controlPlanesOfSameEtcd maps a ControlPlane object to the ControlPlane objects that name the same Etcd object, so
// that the next one goes on when the one that has the etcd cluster is gone (CP-023).
func (r *Reconciler) controlPlanesOfSameEtcd(ctx context.Context, obj client.Object) []ctrl.Request {
	names := etcdRefOf(obj)
	if len(names) == 0 {
		return nil
	}
	var requests []ctrl.Request
	for _, request := range r.sharingEtcd(ctx, obj.GetNamespace(), names[0]) {
		if request.Name != obj.GetName() {
			requests = append(requests, request)
		}
	}
	return requests
}

// comesBefore returns whether a ControlPlane object comes before another one in the order of CP-023: the one that was
// created first, and among those created at the same time the one whose name comes first in byte order.
func comesBefore(a, b client.Object) bool {
	ta, tb := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if !ta.Equal(&tb) {
		return ta.Before(&tb)
	}
	return a.GetName() < b.GetName()
}

// etcdHolder returns the name of the ControlPlane object that has the etcd cluster that obj names (CP-023). It is the
// name of obj itself when obj has it.
func (r *Reconciler) etcdHolder(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) (string, error) {
	var cps kubernetesimalv1alpha1.ControlPlaneList
	if err := r.List(
		ctx, &cps, client.InNamespace(obj.GetNamespace()), client.MatchingFields{etcdRefIndex: spec.EtcdRef.Name},
	); err != nil {
		return "", fmt.Errorf("unable to list the control planes of the Etcd object %s: %w", spec.EtcdRef.Name, err)
	}
	holder := obj
	for i := range cps.Items {
		if cp := &cps.Items[i]; comesBefore(cp, holder) {
			holder = cp
		}
	}
	return holder.GetName(), nil
}

// etcdAuthority is the authority of an Etcd object, as its status names it.
type etcdAuthority struct {
	certificate, key *corev1.SecretKeySelector
}

// readyEtcd returns the authority of the Etcd object that a control plane names, or a message that says why the
// control plane waits for the Etcd object (CP-020).
func (r *Reconciler) readyEtcd(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) (*etcdAuthority, string, error) {
	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: spec.EtcdRef.Name}, &e); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("the Etcd object %s does not exist", spec.EtcdRef.Name), nil
		}
		return nil, "", fmt.Errorf("unable to get the Etcd object %s: %w", spec.EtcdRef.Name, err)
	}
	switch {
	case !e.Status.IsReady():
		return nil, fmt.Sprintf("the Etcd object %s is not ready", e.Name), nil
	case e.Status.ServiceRef == nil || e.Status.CACertificateRef == nil || e.Status.CAPrivateKeyRef == nil:
		return nil, fmt.Sprintf("the status of the Etcd object %s does not name its Service and its authority yet",
			e.Name), nil
	}
	return &etcdAuthority{certificate: e.Status.CACertificateRef, key: e.Status.CAPrivateKeyRef}, "", nil
}

// etcdCertificateValidity returns the validity of the etcd client certificate of the API server.
func (r *Reconciler) etcdCertificateValidity() time.Duration {
	if r.CertificateValidity <= 0 {
		return pki.DefaultEtcdCertificateValidity
	}
	return r.CertificateValidity
}

// issueEtcdClient issues the etcd client certificate of the API server and its private key, signed by the authority
// of the Etcd object, valid as ETCD-190 says (CP-015).
func (r *Reconciler) issueEtcdClient(
	ctx context.Context,
	namespace string,
	authority *etcdAuthority,
) (map[string][]byte, error) {
	certificate, key, err := r.readAuthority(ctx, namespace, authority)
	if err != nil {
		return nil, err
	}
	opts := append(r.keyOptions(),
		pki.WithValidity(r.etcdCertificateValidity()), pki.WithBackdate(pki.EtcdCertificateBackdate))
	return tlsData(pki.IssueClientCertificate(etcdClientName, nil, certificate, key, opts...))
}

// reconcileEtcdClient creates the Secret with the etcd client certificate of the API server, signed by the authority
// of the Etcd object (CP-015), and replaces the certificate and its key in it once the certificate is due (CP-024). The
// Etcd object is read only when the certificate has to be issued, and the Secrets of the Etcd object are only read.
func (r *Reconciler) reconcileEtcdClient(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEtcdClient")
	defer span.End()

	secret, err := r.ensureSecret(ctx, obj, obj.GetName()+etcdClientSuffix, corev1.SecretTypeTLS,
		func() (map[string][]byte, error) {
			authority, waiting, err := r.readyEtcd(ctx, obj, spec)
			if err != nil {
				return nil, err
			}
			if authority == nil {
				return nil, errors.NewRequeueError(waiting).WithDelay(waitDelay)
			}
			return r.issueEtcdClient(ctx, obj.GetNamespace(), authority)
		})
	if err != nil {
		return err
	}
	if !secret.DeletionTimestamp.IsZero() {
		return nil
	}
	// The reconciler comes back every observeInterval, which is well within the minute of CP-024, so it needs no
	// delay of its own until the certificate becomes due.
	if due, _ := pki.IsDuePEM(secret.Data[corev1.TLSCertKey], r.etcdCertificateValidity(), time.Now()); !due {
		return nil
	}

	// The certificate is replaced also while the Etcd object is not ready (CP-024). While the Etcd object is gone or
	// names no authority, the certificate is left as it is, and the rest of the control plane goes on (CP-020).
	authority, err := r.etcdAuthority(ctx, obj, spec)
	if err != nil {
		return err
	}
	if authority == nil {
		log.FromContext(ctx).V(1).Info("The etcd client certificate of the API server is due, and waits for the "+
			"Etcd object to name its authority.", "secret", secret.Name, "etcd", spec.EtcdRef.Name)
		return nil
	}
	data, err := r.issueEtcdClient(ctx, obj.GetNamespace(), authority)
	if err != nil {
		return fmt.Errorf("unable to create the contents of the Secret %s: %w", secret.Name, err)
	}
	replaced := secret.DeepCopy()
	for key, value := range data {
		replaced.Data[key] = value
	}
	// With the resource version that it was read with, so that a change in between makes the reconciler read it again.
	if err := r.Update(ctx, replaced); err != nil {
		return fmt.Errorf("unable to update the Secret %s: %w", secret.Name, err)
	}
	log.FromContext(ctx).Info("The etcd client certificate of the API server was replaced.", "secret", secret.Name)
	return nil
}

// etcdAuthority returns the authority of the Etcd object that a control plane names, whether it is ready or not, or
// nil while the Etcd object does not exist or its status names no authority.
func (r *Reconciler) etcdAuthority(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) (*etcdAuthority, error) {
	var e kubernetesimalv1alpha1.Etcd
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: spec.EtcdRef.Name}, &e); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("unable to get the Etcd object %s: %w", spec.EtcdRef.Name, err)
	}
	if e.Status.CACertificateRef == nil || e.Status.CAPrivateKeyRef == nil {
		return nil, nil
	}
	return &etcdAuthority{certificate: e.Status.CACertificateRef, key: e.Status.CAPrivateKeyRef}, nil
}

// readAuthority reads the certificate and the private key of the authority of an Etcd object.
func (r *Reconciler) readAuthority(
	ctx context.Context,
	namespace string,
	authority *etcdAuthority,
) (*x509.Certificate, *rsa.PrivateKey, error) {
	read := func(ref *corev1.SecretKeySelector) ([]byte, error) {
		var secret corev1.Secret
		if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &secret); err != nil {
			return nil, fmt.Errorf("unable to get the Secret %s of the etcd authority: %w", ref.Name, err)
		}
		value, ok := secret.Data[ref.Key]
		if !ok {
			return nil, fmt.Errorf("the Secret %s of the etcd authority has no key %s", ref.Name, ref.Key)
		}
		return value, nil
	}
	certificatePEM, err := read(authority.certificate)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := read(authority.key)
	if err != nil {
		return nil, nil, err
	}
	return parseAuthority(certificatePEM, keyPEM, "the etcd authority")
}
