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

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// The steps of the deletion of a control plane, in the order of CP-091.
const (
	stopControllerManagerAndScheduler = iota
	stopAPIServer
	deleteService
	deleteSecrets
	deletionSteps
)

// expectedObject is an object that the operator creates for a control plane under a name that is derived from the
// name of the ControlPlane object: an object with an expected name.
type expectedObject struct {
	// kind is the kind of the object, as a message names it.
	kind string
	// name is the name of the object.
	name string
	// newObject returns an empty object of the kind.
	newObject func() client.Object
	// step is the step of the deletion that deletes the object.
	step int
}

// expectedObjects returns the objects with expected names of a control plane, in the order in which the operator
// creates them.
func expectedObjects(obj client.Object) []expectedObject {
	name := obj.GetName()
	secret := func(suffix string) expectedObject {
		return expectedObject{
			kind:      "Secret",
			name:      name + suffix,
			newObject: func() client.Object { return &corev1.Secret{} },
			step:      deleteSecrets,
		}
	}
	deployment := func(component string, step int) expectedObject {
		return expectedObject{
			kind:      "Deployment",
			name:      name + "-" + component,
			newObject: func() client.Object { return &appsv1.Deployment{} },
			step:      step,
		}
	}
	return []expectedObject{
		secret(clusterAuthoritySuffix),
		secret(frontProxyAuthoritySuffix),
		secret(serviceAccountKeySuffix),
		secret(apiServerCertificateSuffix),
		secret(frontProxyClientSuffix),
		secret(controllerManagerKubeconfigSuffix),
		secret(schedulerKubeconfigSuffix),
		secret(kubeletClientSuffix),
		secret(konnectivityServerSuffix),
		{
			kind:      "Service",
			name:      name + apiServerServiceSuffix,
			newObject: func() client.Object { return &corev1.Service{} },
			step:      deleteService,
		},
		secret(adminKubeconfigSuffix),
		secret(etcdClientSuffix),
		// The egress configuration of the API server is one of the objects that run the components.
		secret(egressSelectorSuffix),
		deployment(apiServerComponent, stopAPIServer),
		deployment(controllerManagerComponent, stopControllerManagerAndScheduler),
		deployment(schedulerComponent, stopControllerManagerAndScheduler),
	}
}

// findNameConflict returns a k8s_object.NotOwnedError for the first object with an expected name of a control plane
// that exists and that the ControlPlane object does not own, in the order in which the operator creates them, and nil
// when there is none (CP-103).
func (r *Reconciler) findNameConflict(ctx context.Context, obj client.Object) (*k8s_object.NotOwnedError, error) {
	for _, expected := range expectedObjects(obj) {
		current := expected.newObject()
		if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: expected.name},
			current); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, fmt.Errorf("unable to get the %s %s: %w", expected.kind, expected.name, err)
		}
		if notOwned := k8s_object.AsNotOwned(k8s_object.CheckOwned(expected.kind, current, obj)); notOwned != nil {
			return notOwned, nil
		}
	}
	return nil, nil
}

// setNameConflict sets the condition NameConflict of a status: True with a message that names the object in the way,
// or False when there is none. A status that never had the condition does not get it without a conflict (CP-103).
func setNameConflict(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conflict *k8s_object.NotOwnedError,
) {
	condition := metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             kubernetesimalv1alpha1.ControlPlaneReasonNoConflict,
		Message:            "no object with an expected name is in the way",
	}
	if conflict != nil {
		condition.Status = metav1.ConditionTrue
		condition.Reason = kubernetesimalv1alpha1.ControlPlaneReasonObjectNotOwned
		condition.Message = conflict.Error()
	} else if meta.FindStatusCondition(status.Conditions, condition.Type) == nil {
		return
	}
	meta.SetStatusCondition(&status.Conditions, condition)
}

// nameConflictOf returns the message of the condition NameConflict of a status while it is True, and an empty string
// otherwise.
func nameConflictOf(status *kubernetesimalv1alpha1.ControlPlaneStatus) string {
	condition := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict)
	if condition == nil || condition.Status != metav1.ConditionTrue {
		return ""
	}
	return condition.Message
}

// reportedConflict is the conflict that the last event of a ControlPlane object was recorded for.
type reportedConflict struct {
	uid      types.UID
	conflict string
}

// recordNameConflict records an event for a ControlPlane object when the condition NameConflict of its new status
// becomes True, or comes to name another object (CP-103). The event is not recorded again for a conflict that the
// status that was read already names, as after a restart, or that the last event was recorded for.
func (r *Reconciler) recordNameConflict(
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) {
	conflict := nameConflictOf(status)
	key := client.ObjectKeyFromObject(cp)

	r.reportedMu.Lock()
	defer r.reportedMu.Unlock()
	if r.reported == nil {
		r.reported = map[types.NamespacedName]reportedConflict{}
	}
	last := r.reported[key]
	r.reported[key] = reportedConflict{uid: cp.UID, conflict: conflict}
	if r.Recorder == nil || conflict == "" || conflict == nameConflictOf(&cp.Status) {
		return
	}
	if last.uid == cp.UID && last.conflict == conflict {
		return
	}
	r.Recorder.Eventf(cp, nil, corev1.EventTypeWarning, "NameConflict", "Reconcile", "%s", conflict)
}

// forgetNameConflict forgets the conflict that was reported for a ControlPlane object that is gone.
func (r *Reconciler) forgetNameConflict(key types.NamespacedName) {
	r.reportedMu.Lock()
	defer r.reportedMu.Unlock()
	delete(r.reported, key)
}

// finalize deletes the objects with expected names of a control plane in the steps of CP-091, and returns a
// RequeueError until all of them are gone. A step starts only once every object of the step before is gone. The
// Deployments are deleted in the foreground, so that a Deployment is gone only once its Pods are. An object that the
// ControlPlane object does not own is left as it is, and counts as gone (CP-104). Nothing here reads the Etcd object
// or asks the API server of the control plane (CP-092).
func (r *Reconciler) finalize(ctx context.Context, obj client.Object) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalize")
	defer span.End()

	objects := expectedObjects(obj)
	for step := range deletionSteps {
		var waiting error
		for _, expected := range objects {
			if expected.step != step {
				continue
			}
			current := expected.newObject()
			var opts []client.DeleteOption
			if _, ok := current.(*appsv1.Deployment); ok {
				opts = append(opts, client.PropagationPolicy(metav1.DeletePropagationForeground))
			}
			err := finalizer.FinalizeObject(ctx, r.Client, obj, obj.GetNamespace(), expected.name, current, opts...)
			switch {
			case err == nil:
			case errors.ShouldRequeue(err):
				waiting = err
			default:
				return fmt.Errorf("unable to delete the %s %s: %w", expected.kind, expected.name, err)
			}
		}
		if waiting != nil {
			return waiting
		}
	}
	return nil
}
