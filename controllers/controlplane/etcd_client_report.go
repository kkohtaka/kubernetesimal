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
	"crypto/x509"
	"encoding/pem"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// CertificateOverdueEventReason is the reason of the event that the reconciler records for a ControlPlane object when
// the etcd client certificate of its API server becomes overdue (CP-250).
const CertificateOverdueEventReason = "CertificateOverdue"

// etcdClientUpToDateMessage is the message of the condition EtcdClientCertificateUpToDate when it is True.
const etcdClientUpToDateMessage = "the etcd client certificate of the API server is not overdue"

// overdueEtcdClientMessage returns the message of the condition EtcdClientCertificateUpToDate when it is False: it
// names the Secret and gives the end of the validity in UTC, and holds nothing that changes from one check of the same
// certificate to the next (CP-250).
func overdueEtcdClientMessage(secret string, end time.Time) string {
	return "the etcd client certificate in the Secret " + secret + " has not been replaced: it expires at " +
		end.UTC().Format(time.RFC3339) + "; the operator keeps trying, and its log has the cause"
}

// reportEtcdClientCertificate sets the condition EtcdClientCertificateUpToDate and
// status.etcdClientCertificateExpirationTime of a status from the certificate in the Secret
// <name>-apiserver-etcd-client, as it is now (CP-250, CP-251). It reads only the cache, so that no step of the
// reconciliation that fails keeps it from being reported. While the Secret holds no certificate that can be read, it
// clears the field and leaves the condition as it is. It returns whether the event of CP-250 is to be recorded once
// the status is written.
func (r *Reconciler) reportEtcdClientCertificate(
	ctx context.Context,
	obj client.Object,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) bool {
	name := obj.GetName() + etcdClientSuffix
	var secret corev1.Secret
	var certificate *x509.Certificate
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret); err == nil &&
		k8s_object.CheckOwned("Secret", &secret, obj) == nil {
		certificate = parseCertificatePEM(secret.Data[corev1.TLSCertKey])
	}
	if certificate == nil {
		status.EtcdClientCertificateExpirationTime = nil
		return false
	}
	status.EtcdClientCertificateExpirationTime = &metav1.Time{Time: certificate.NotAfter}

	conditionType := kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate
	wasFalse := meta.IsStatusConditionFalse(status.Conditions, conditionType)
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: obj.GetGeneration(),
		Reason:             kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		Message:            etcdClientUpToDateMessage,
	}
	if pki.IsOverdue(certificate, r.etcdCertificateValidity(), time.Now()) {
		condition.Status = metav1.ConditionFalse
		condition.Reason = kubernetesimalv1alpha1.ControlPlaneReasonCertificateOverdue
		condition.Message = overdueEtcdClientMessage(name, certificate.NotAfter)
	}
	meta.SetStatusCondition(&status.Conditions, condition)
	return condition.Status == metav1.ConditionFalse && !wasFalse
}

// parseCertificatePEM returns the first certificate of PEM data, or nil when it holds none that parses.
func parseCertificatePEM(data []byte) *x509.Certificate {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return certificate
}
