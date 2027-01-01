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

package etcd

import (
	"context"
	"fmt"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/conditions"
)

// The field managers of the two writers of the status of an Etcd object. Each of them applies only the fields that
// it owns, so that neither changes what the other wrote (ETCD-111).
const (
	// ReconcilerFieldManager owns the phase, the numbers of replicas, the references, and the condition
	// NameConflict.
	ReconcilerFieldManager = "kubernetesimal-etcd-reconciler"
	// ProberFieldManager owns the conditions Ready, MembersHealthy, VersionUpToDate, and CertificatesUpToDate,
	// status.version, status.certificatesExpirationTime, and status.initialization.
	ProberFieldManager = "kubernetesimal-etcd-prober"
)

// reconcilerStatus returns the fields of a status that the reconciler owns.
func reconcilerStatus(status *kubernetesimalv1alpha1.EtcdStatus) *ac.EtcdStatusApplyConfiguration {
	owned := ac.EtcdStatus().
		WithReplicas(status.Replicas).
		WithReadyReplicas(status.ReadyReplicas).
		WithConditions(conditions.ApplyConfigurations(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeNameConflict)...)
	if status.Phase != "" {
		owned.WithPhase(status.Phase)
	}
	owned.CACertificateRef = status.CACertificateRef
	owned.CAPrivateKeyRef = status.CAPrivateKeyRef
	owned.ClientCertificateRef = status.ClientCertificateRef
	owned.ClientPrivateKeyRef = status.ClientPrivateKeyRef
	owned.PeerCertificateRef = status.PeerCertificateRef
	owned.PeerPrivateKeyRef = status.PeerPrivateKeyRef
	owned.SSHPrivateKeyRef = status.SSHPrivateKeyRef
	owned.SSHPublicKeyRef = status.SSHPublicKeyRef
	owned.ServiceRef = status.ServiceRef
	owned.EndpointSliceRef = status.EndpointSliceRef
	return owned
}

// proberStatus returns the fields of a status that the prober owns.
func proberStatus(status *kubernetesimalv1alpha1.EtcdStatus) *ac.EtcdStatusApplyConfiguration {
	owned := ac.EtcdStatus().
		WithConditions(conditions.ApplyConfigurations(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeReady, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate,
			kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate,
			kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)...)
	if status.HasBecomeReady() {
		owned.WithInitialization(ac.EtcdInitializationStatus().WithBecameReady(true))
	}
	// status.version is never cleared once it is written (ETCD-205), so a status without it owns nothing of it.
	if status.Version != "" {
		owned.WithVersion(status.Version)
	}
	// The field is absent while there is no reported certificate (ETCD-221), so a status without it removes it.
	if status.CertificatesExpirationTime != nil {
		owned.WithCertificatesExpirationTime(*status.CertificatesExpirationTime)
	}
	return owned
}

// applyStatus applies the fields of a status that a field manager owns, given by owned, unless they are as the
// object that was read already has them. A status of an object that is gone is not written, and is no error.
func applyStatus(
	ctx context.Context,
	c client.Client,
	e *kubernetesimalv1alpha1.Etcd,
	status *kubernetesimalv1alpha1.EtcdStatus,
	fieldManager string,
	owned func(*kubernetesimalv1alpha1.EtcdStatus) *ac.EtcdStatusApplyConfiguration,
) error {
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&e.Status)) {
		return nil
	}
	if err := c.Status().Apply(
		ctx,
		ac.Etcd(e.Name, e.Namespace).WithStatus(want),
		client.FieldOwner(fieldManager),
		client.ForceOwnership,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to apply the status: %w", err)
	}
	log.FromContext(ctx).V(2).Info("Status was updated.")
	return nil
}
