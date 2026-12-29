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
	"fmt"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/conditions"
)

// The field managers of the two writers of the status of an EtcdNode object. Each of them applies only the fields
// that it owns, so that neither changes what the other wrote.
const (
	// ReconcilerFieldManager owns the phase, the references, the identifier of the member, the UID of the virtual
	// machine that it was set up in, the serial number and the end of the certificates that were installed in it,
	// and the conditions Provisioned, MemberFinalized, and NameConflict.
	ReconcilerFieldManager = "kubernetesimal-etcdnode-reconciler"
	// ProberFieldManager owns the condition Ready and status.initialization.
	ProberFieldManager = "kubernetesimal-etcdnode-prober"
)

// reconcilerStatus returns the fields of a status that the reconciler owns.
func reconcilerStatus(status *kubernetesimalv1alpha1.EtcdNodeStatus) *ac.EtcdNodeStatusApplyConfiguration {
	owned := ac.EtcdNodeStatus().
		WithConditions(conditions.ApplyConfigurations(status.Conditions,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeNameConflict)...)
	if status.Phase != "" {
		owned.WithPhase(status.Phase)
	}
	owned.UserDataRef = status.UserDataRef
	owned.VirtualMachineInstanceRef = status.VirtualMachineInstanceRef
	owned.PeerServiceRef = status.PeerServiceRef
	owned.DataDiskRef = status.DataDiskRef
	if status.MemberID != "" {
		owned.WithMemberID(status.MemberID)
	}
	if status.ProvisionedVirtualMachineInstanceUID != "" {
		owned.WithProvisionedVirtualMachineInstanceUID(status.ProvisionedVirtualMachineInstanceUID)
	}
	if status.InstalledCertificateSerial != "" {
		owned.WithInstalledCertificateSerial(status.InstalledCertificateSerial)
	}
	if status.InstalledCertificateNotAfter != nil {
		owned.WithInstalledCertificateNotAfter(*status.InstalledCertificateNotAfter)
	}
	return owned
}

// proberStatus returns the fields of a status that the prober owns.
func proberStatus(status *kubernetesimalv1alpha1.EtcdNodeStatus) *ac.EtcdNodeStatusApplyConfiguration {
	owned := ac.EtcdNodeStatus().
		WithConditions(conditions.ApplyConfigurations(status.Conditions,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)...)
	if status.HasBecomeReady() {
		owned.WithInitialization(ac.EtcdNodeInitializationStatus().WithBecameReady(true))
	}
	return owned
}

// applyStatus applies the fields of a status that a field manager owns, given by owned, unless they are as the
// object that was read already has them. A status of an object that is gone is not written, and is no error.
func applyStatus(
	ctx context.Context,
	c client.Client,
	en *kubernetesimalv1alpha1.EtcdNode,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	fieldManager string,
	owned func(*kubernetesimalv1alpha1.EtcdNodeStatus) *ac.EtcdNodeStatusApplyConfiguration,
) error {
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&en.Status)) {
		return nil
	}
	if err := c.Status().Apply(
		ctx,
		ac.EtcdNode(en.Name, en.Namespace).WithStatus(want),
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
