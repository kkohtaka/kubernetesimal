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
	"fmt"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
)

// ReconcilerFieldManager is the field manager under which the reconciler writes the status of a ControlPlane object.
const ReconcilerFieldManager = "kubernetesimal-controlplane-reconciler"

// ownedStatus returns the fields of a status that the reconciler writes: the condition Available. The readiness, the
// version, and the initialization come with the parts of the control plane that they report on.
func ownedStatus(status *kubernetesimalv1alpha1.ControlPlaneStatus) *ac.ControlPlaneStatusApplyConfiguration {
	owned := ac.ControlPlaneStatus()
	if condition := meta.FindStatusCondition(
		status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
	); condition != nil {
		owned.WithConditions(metav1ac.Condition().
			WithType(condition.Type).
			WithStatus(condition.Status).
			WithObservedGeneration(condition.ObservedGeneration).
			WithLastTransitionTime(condition.LastTransitionTime).
			WithReason(condition.Reason).
			WithMessage(condition.Message))
	}
	return owned
}

// withAvailable sets the condition Available of a status to False, with a reason and a message. Its last transition
// time changes only when its value does.
func withAvailable(status *kubernetesimalv1alpha1.ControlPlaneStatus, generation int64, reason, message string) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// updateStatus writes the fields of a status that the reconciler owns.
func (r *Reconciler) updateStatus(
	ctx context.Context,
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) error {
	return applyStatus(ctx, r.Client, cp, status, ownedStatus)
}

// applyStatus applies the fields of a status that owned returns, unless they are as the object that was read already
// has them. A status of an object that is gone is not written, and is no error.
func applyStatus(
	ctx context.Context,
	c client.Client,
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	owned func(*kubernetesimalv1alpha1.ControlPlaneStatus) *ac.ControlPlaneStatusApplyConfiguration,
) error {
	want := owned(status)
	if apiequality.Semantic.DeepEqual(want, owned(&cp.Status)) {
		return nil
	}
	if err := c.Status().Apply(
		ctx,
		ac.ControlPlane(cp.Name, cp.Namespace).WithStatus(want),
		client.FieldOwner(ReconcilerFieldManager),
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
