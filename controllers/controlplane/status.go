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
	"crypto/tls"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/apiserverclient"
	"github.com/kkohtaka/kubernetesimal/controller/conditions"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// ReconcilerFieldManager is the field manager under which the reconciler writes the status of a ControlPlane object.
const ReconcilerFieldManager = "kubernetesimal-controlplane-reconciler"

// ownedStatus returns the fields of a status that the reconciler writes: the number of ready replicas, the version,
// the initialization, the end of the etcd client certificate, status.encryption, and the conditions Available,
// NameConflict, AddonsReady, TunnelReady, EtcdClientCertificateUpToDate, VersionUpToDate, and DataEncrypted. Every field that has been set once is sent again on
// every write, so that a write never removes it (CP-063, CP-180), except the end of the etcd client certificate, which
// is absent while the Secret holds no certificate (CP-251).
func ownedStatus(status *kubernetesimalv1alpha1.ControlPlaneStatus) *ac.ControlPlaneStatusApplyConfiguration {
	owned := ac.ControlPlaneStatus().WithReadyReplicas(status.ReadyReplicas)
	if status.Version != nil {
		owned.WithVersion(*status.Version)
	}
	if status.Initialization != nil && ptr.Deref(status.Initialization.ControlPlaneInitialized, false) {
		owned.WithInitialization(ac.ControlPlaneInitializationStatus().WithControlPlaneInitialized(true))
	}
	if status.EtcdClientCertificateExpirationTime != nil {
		owned.WithEtcdClientCertificateExpirationTime(*status.EtcdClientCertificateExpirationTime)
	}
	owned.WithConditions(conditions.ApplyConfigurations(status.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted,
	)...)
	if e := status.Encryption; e != nil {
		owned.WithEncryption(encryptionApplyConfiguration(e))
	}
	return owned
}

// encryptionApplyConfiguration returns the apply configuration of status.encryption (CP-242).
func encryptionApplyConfiguration(
	e *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus,
) *ac.ControlPlaneEncryptionStatusApplyConfiguration {
	applied := ac.ControlPlaneEncryptionStatus()
	if e.WriteKey != nil {
		applied.WithWriteKey(*e.WriteKey)
	}
	if len(e.ReadKeys) > 0 {
		applied.WithReadKeys(e.ReadKeys...)
	}
	if len(e.KeysInUse) > 0 {
		applied.WithKeysInUse(e.KeysInUse...)
	}
	if e.NextRotationTime != nil {
		applied.WithNextRotationTime(*e.NextRotationTime)
	}
	if e.PlainDataServed != nil {
		applied.WithPlainDataServed(*e.PlainDataServed)
	}
	if e.LastCheckTime != nil {
		applied.WithLastCheckTime(*e.LastCheckTime)
	}
	if e.StaleValues != nil {
		applied.WithStaleValues(*e.StaleValues)
	}
	return applied
}

// withAvailable sets the condition Available of a status to False, with a reason and a message.
func withAvailable(status *kubernetesimalv1alpha1.ControlPlaneStatus, generation int64, reason, message string) {
	setAvailable(status, generation, metav1.ConditionFalse, reason, message)
}

// setAvailable sets the condition Available of a status, with a reason and a message. Its last transition time changes
// only when its status does (CP-064). Once it is True, the control plane is recorded as initialized (CP-063).
func setAvailable(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conditionStatus metav1.ConditionStatus,
	reason, message string,
) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
		Status:             conditionStatus,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
	if conditionStatus == metav1.ConditionTrue {
		if status.Initialization == nil {
			status.Initialization = &kubernetesimalv1alpha1.ControlPlaneInitializationStatus{}
		}
		status.Initialization.ControlPlaneInitialized = ptr.To(true)
	}
}

// observeReplicas sets status.readyReplicas to the smallest number of ready replicas of the three components. A
// component whose Deployment does not exist, or is not owned by the ControlPlane object, has none (CP-060, CP-101).
func (r *Reconciler) observeReplicas(
	ctx context.Context,
	obj client.Object,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) error {
	var ready *int32
	for _, component := range []string{apiServerComponent, controllerManagerComponent, schedulerComponent} {
		deployment, err := k8s_deployment.Get(ctx, r.Client, obj, obj.GetName()+"-"+component, obj.GetNamespace())
		if err != nil && k8s_object.AsNotOwned(err) == nil {
			return err
		}
		n := int32(0)
		if deployment != nil {
			n = deployment.Status.ReadyReplicas
		}
		if ready == nil || n < *ready {
			ready = &n
		}
	}
	status.ReadyReplicas = *ready
	return nil
}

// observeAPIServer asks the API server of a control plane at its endpoint, with the credentials of the
// administrator's kubeconfig, whether it is ready and for its version, sets the condition Available from the answer
// (CP-062), and returns the version that the API server answered with, or "" when it did not answer.
func (r *Reconciler) observeAPIServer(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) string {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "observeAPIServer")
	defer span.End()

	notReady := func(message string) {
		withAvailable(status, obj.GetGeneration(), kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady, message)
	}
	endpoint := spec.ControlPlaneEndpoint
	if endpoint == nil {
		notReady("spec.controlPlaneEndpoint has not been written")
		return ""
	}
	tlsConfig, err := r.adminTLSConfig(ctx, obj, endpoint)
	if err != nil {
		notReady(fmt.Sprintf("the API server cannot be asked: %v", err))
		return ""
	}
	server := endpointURL(endpoint)

	version, err := r.APIServerClient.Version(ctx, server, tlsConfig)
	if err != nil {
		log.FromContext(ctx).V(2).Info("The API server did not answer with its version.", "reason", err)
		version = ""
	}

	ready, err := r.askReady(ctx, server, tlsConfig,
		meta.IsStatusConditionTrue(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable))
	switch {
	case !ready:
		// The text of an error can name a local port that differs on each look, so the message leaves it out and
		// does not change from one look to the next.
		if err != nil {
			log.FromContext(ctx).V(1).Info("The request for /readyz failed.", "server", server, "reason", err)
		}
		notReady(fmt.Sprintf("%s does not answer /readyz with the HTTP status 200", server))
	default:
		setAvailable(status, obj.GetGeneration(), metav1.ConditionTrue,
			kubernetesimalv1alpha1.ControlPlaneReasonAPIServerReady,
			fmt.Sprintf("%s answers /readyz with the HTTP status 200", server))
	}
	return version
}

// askReady asks the API server at server whether it is ready (CP-062). While the condition Available is True, a
// request that is answered with another status than 200, or whose connection is refused or reset, is followed by
// another one after the retry delay, up to readyRequests in all, so that the answer of a Pod that is being stopped,
// to which kube-proxy still sends new connections for a moment, does not make the control plane unavailable. A
// request that gets no answer in time ends the requests, and so does the end of ctx. It returns the last answer.
func (r *Reconciler) askReady(ctx context.Context, server string, tlsConfig *tls.Config, available bool) (bool, error) {
	delay := r.readyRetryDelay
	if delay == 0 {
		delay = defaultReadyRetryDelay
	}
	ready, err := r.APIServerClient.Ready(ctx, server, tlsConfig)
	for n := 1; available && !ready && n < readyRequests && (err == nil || apiserverclient.IsRefused(err)); n++ {
		log.FromContext(ctx).V(1).Info("The API server was not ready while the control plane was available; "+
			"asking again.", "server", server, "reason", err)
		select {
		case <-ctx.Done():
			return ready, err
		case <-time.After(delay):
		}
		ready, err = r.APIServerClient.Ready(ctx, server, tlsConfig)
	}
	return ready, err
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
