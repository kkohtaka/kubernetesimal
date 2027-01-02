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
	"net"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	k8s_endpointslice "github.com/kkohtaka/kubernetesimal/k8s/endpointslice"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

const (
	// DataEncryptedEventReason is the reason of the event that the operator records when the condition DataEncrypted
	// comes to have the reason Encrypted for the first time (CP-243).
	DataEncryptedEventReason = "DataEncrypted"
	// EncryptionStalledEventReason is the reason of the event that the operator records when a change of the
	// encryption configuration has waited for the same replica for stallDelay (CP-243).
	EncryptionStalledEventReason = "EncryptionStalled"

	// stallDelay is how long a change of the encryption configuration waits for the same replica before the
	// operator records the event EncryptionStalled (CP-243).
	stallDelay = 5 * time.Minute
	// namedReplicas is how many replicas the message of the condition names at most (CP-241).
	namedReplicas = 10
)

// replicaLoad is what a replica of the API server answered about the encryption configuration that it has loaded.
type replicaLoad struct {
	// pod is the name of the Pod of the replica.
	pod string
	// hash is the hash of the configuration that it reports, when it answered.
	hash     string
	answered bool
}

// checkSnapshot is what the operator remembers of the last check of the etcd cluster of a control plane.
type checkSnapshot struct {
	// hash is the hash of the configuration for which the check was begun.
	hash         string
	began, ended time.Time
	done         bool
	// stale is the number of values that it found that were not written with the write key. A check that ended
	// passed when it is zero.
	stale int64
	// counts says that it ended and began after every replica had loaded the configuration of hash (CP-224).
	counts bool
}

// passed reports whether the check ended and found every value written with the write key.
func (c *checkSnapshot) passed() bool { return c.done && c.stale == 0 }

// encryptionObservation is what one pass saw of the encryption of the data of a control plane.
type encryptionObservation struct {
	// secretName is the name of the Secret of CP-210.
	secretName string
	// config is the configuration that the Secret holds, and hash its hash, or nil when there is none that can be
	// read. retired are the names of the retired keys of the annotation of CP-233.
	config  *encryptionconfig.Configuration
	hash    string
	retired []string
	// withConfiguration says that the Deployment of the API server gives its replicas the configuration.
	withConfiguration bool
	// replicasCounted is status.replicas of the Deployment of the API server, and deploymentCurrent says whether the
	// Deployment controller has seen its latest generation.
	replicasCounted   int32
	deploymentCurrent bool
	// replicas are the replicas that the EndpointSlices of the Service of the API server list.
	replicas []replicaLoad
	// check is the last check of the etcd cluster, or nil.
	check *checkSnapshot
	// hold says why the pass did not use or create the Secret, or is nil (CP-236, CP-237).
	hold *encryptionHold
}

// notLoaded returns the Pods of the replicas that have not loaded the configuration of the Secret, and the number of
// replicas that the Deployment counts and no EndpointSlice lists.
func (o *encryptionObservation) notLoaded() ([]string, int) {
	var pods []string
	for _, replica := range o.replicas {
		if !replica.answered || replica.hash != o.hash {
			pods = append(pods, replica.pod)
		}
	}
	return pods, max(0, int(o.replicasCounted)-len(o.replicas))
}

// everyReplicaLoaded reports whether every replica of the API server has loaded the configuration of the Secret, and
// why not when it has not (CP-214). Every replica is every Pod that the EndpointSlices list, a stopping one included,
// and they have to be as many as the Deployment counts, so that a Pod without an address yet holds the step back too
// (decision 133).
func (o *encryptionObservation) everyReplicaLoaded() (bool, string) {
	switch {
	case o.config == nil:
		return false, "the Secret holds no configuration that can be read"
	case !o.deploymentCurrent || o.replicasCounted < 1:
		return false, "the Deployment of the API server counts no replica yet"
	}
	listed := make([]k8s_endpointslice.Replica, 0, len(o.replicas))
	for _, replica := range o.replicas {
		listed = append(listed, k8s_endpointslice.Replica{Pod: replica.pod})
	}
	if !k8s_endpointslice.AllListed(listed, o.replicasCounted) {
		return false, fmt.Sprintf("the EndpointSlices list %d replicas, and the Deployment counts %d",
			len(o.replicas), o.replicasCounted)
	}
	for _, replica := range o.replicas {
		if !replica.answered {
			return false, fmt.Sprintf("the replica %s does not answer", replica.pod)
		}
		if replica.hash != o.hash {
			return false, fmt.Sprintf("the replica %s has loaded another configuration", replica.pod)
		}
	}
	return true, ""
}

// observeEncryption observes the encryption of the data of a control plane: the Secret of CP-210, the replicas of the
// API server and the configuration that each has loaded, and the last check of the etcd cluster. A replica that
// cannot be asked is taken for one that does not answer.
func (r *Reconciler) observeEncryption(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) (*encryptionObservation, error) {
	o := &encryptionObservation{secretName: encryptionConfigName(spec)}
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: o.secretName}, &secret)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, fmt.Errorf("unable to get the Secret %s: %w", o.secretName, err)
	default:
		data := secret.Data[encryptionconfig.ConfigKey]
		if config, err := encryptionconfig.Parse(data); err == nil {
			o.config, o.hash = &config, encryptionconfig.Hash(data)
			o.retired = encryptionconfig.ParseRetiredKeys(secret.Annotations[encryptionconfig.RetiredKeysAnnotation])
		}
	}

	deployment, err := k8s_deployment.Get(ctx, r.Client, obj, obj.GetName()+apiServerServiceSuffix,
		obj.GetNamespace())
	if err != nil && k8s_object.AsNotOwned(err) == nil {
		return nil, err
	}
	if deployment == nil {
		return o, nil
	}
	o.withConfiguration = encryptionConfigOfDeployment(deployment) != ""
	o.replicasCounted = deployment.Status.Replicas
	o.deploymentCurrent = deployment.Status.ObservedGeneration >= deployment.Generation
	if o.replicasCounted < 1 {
		return o, nil
	}

	var slices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &slices, client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{discoveryv1.LabelServiceName: obj.GetName() + apiServerServiceSuffix}); err != nil {
		return nil, fmt.Errorf("unable to list the EndpointSlices of the API server: %w", err)
	}
	replicas := k8s_endpointslice.Replicas(slices.Items)
	key := client.ObjectKeyFromObject(obj)
	// A replica is asked only when the pass needs its answer, so the TLS configuration is read once, on the first
	// request of the pass.
	ask := o.withConfiguration && o.config != nil && spec.ControlPlaneEndpoint != nil
	var tlsConfig *tls.Config
	tlsConfigRead := false
	listed := make(map[string]bool, len(replicas))
	for _, replica := range replicas {
		load := replicaLoad{pod: replica.Pod}
		if ask {
			address := net.JoinHostPort(replica.Address, strconv.Itoa(apiServerPort))
			listed[replica.Pod+"/"+address] = true
			load.hash, load.answered = r.checks().answer(key, o.hash, replica.Pod+"/"+address, r.now(),
				func() (string, bool) {
					if !tlsConfigRead {
						tlsConfig, tlsConfigRead = r.replicaTLSConfig(ctx, obj, spec, true), true
					}
					if tlsConfig == nil {
						return "", false
					}
					hash, err := r.APIServerClient.LoadedEncryptionConfig(ctx, address,
						spec.ControlPlaneEndpoint.Host, tlsConfig)
					return hash, err == nil
				})
		}
		o.replicas = append(o.replicas, load)
	}
	if ask {
		r.checks().keepAnswers(key, listed)
	}

	loaded, _ := o.everyReplicaLoaded()
	since := r.checks().observeLoaded(key, o.hash, loaded, r.now())
	if check := r.checks().get(key); check != nil {
		o.check = &checkSnapshot{
			hash: check.hash, began: check.began, ended: check.ended, done: check.done, stale: staleOf(check, o.config),
			counts: check.done && loaded && check.hash == o.hash && !check.began.Before(since),
		}
	}
	return o, nil
}

// staleOf returns the number of values that a check found not written with the write key. A check of the keys has
// no write key of its own, and is reported against the one of the configuration of the Secret (CP-242).
func staleOf(check *encryptionCheck, config *encryptionconfig.Configuration) int64 {
	if check.result.writeKey == "" && config != nil {
		if writeKey, ok := config.WriteKey(); ok {
			return check.result.staleAgainst(writeKey.Name())
		}
	}
	return check.result.stale()
}

// replicaTLSConfig returns the TLS configuration with which the replicas of the API server are asked, or nil when
// they are not to be asked or cannot be.
func (r *Reconciler) replicaTLSConfig(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	ask bool,
) *tls.Config {
	if !ask {
		return nil
	}
	tlsConfig, err := r.adminTLSConfig(ctx, obj, spec.ControlPlaneEndpoint)
	if err != nil {
		log.FromContext(ctx).V(1).Info("The replicas of the API server cannot be asked for their configuration.",
			"reason", err)
		return nil
	}
	return tlsConfig
}

// encryptionReport is what the condition DataEncrypted and status.encryption say after a pass.
type encryptionReport struct {
	status     metav1.ConditionStatus
	reason     string
	message    string
	encryption *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus
}

// encryptedCheckPassed reports whether a check passed for the configuration of the Secret in the form Encrypted: the
// last check that the operator remembers for it, when there is one that ended, and otherwise the one that the status
// records, which ended when every replica wrote with the same write key.
func encryptedCheckPassed(o *encryptionObservation, previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus) bool {
	if o.config == nil {
		return false
	}
	writeKey, ok := o.config.WriteKey()
	if !ok {
		return false
	}
	if o.check != nil && o.check.done && o.check.hash == o.hash {
		return o.check.counts && o.check.passed()
	}
	return previous != nil && previous.LastCheckTime != nil && ptr.Deref(previous.StaleValues, -1) == 0 &&
		ptr.Deref(previous.WriteKey, "") == writeKey.Name()
}

// reportEncryption returns what the condition DataEncrypted and status.encryption say of an observation, as the
// table of CP-240 and CP-241 and CP-242 say, from the status that the last pass wrote. The rows of lost keys, of the
// rewrite, and of a rotation are not reached by a new control plane yet.
func reportEncryption(
	o *encryptionObservation,
	previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus,
) encryptionReport {
	encryption := &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{}
	if previous != nil {
		encryption = previous.DeepCopy()
	}
	if o.config != nil {
		encryption.KeysInUse = o.config.KeysInUse(o.retired)
	}
	if o.check != nil && o.check.done {
		// The API server keeps the time to the second, and the status is compared with what it keeps.
		encryption.LastCheckTime = ptr.To(metav1.NewTime(o.check.ended).Rfc3339Copy())
		encryption.StaleValues = ptr.To(o.check.stale)
	}
	report := func(status metav1.ConditionStatus, reason, message string) encryptionReport {
		if apiequalityEmpty(encryption) {
			encryption = nil
		}
		return encryptionReport{status: status, reason: reason, message: message, encryption: encryption}
	}

	if o.hold != nil {
		return report(metav1.ConditionFalse, o.hold.reason, o.hold.message)
	}
	if o.replicasCounted < 1 {
		return report(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer,
			"The control plane has no replica of the API server yet.")
	}
	encryption.PlainDataServed = ptr.To(servesPlainData(o))
	if !o.withConfiguration {
		return report(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration,
			"The replicas of the API server run without an encryption configuration, as those of a control plane "+
				"that an earlier release of the operator created do. This release does not turn the encryption on "+
				"for them.")
	}
	if o.config == nil {
		return report(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration,
			fmt.Sprintf("The Secret %s holds no encryption configuration that can be read.", o.secretName))
	}
	if pods, unlisted := o.notLoaded(); len(pods) > 0 || unlisted > 0 {
		return report(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration,
			loadingMessage(o.config.Form(), pods, unlisted))
	}

	// Every replica has loaded the configuration of the Secret.
	writeKey, hasWriteKey := o.config.WriteKey()
	if hasWriteKey {
		encryption.WriteKey = ptr.To(writeKey.Name())
	} else {
		encryption.WriteKey = nil
	}
	encryption.ReadKeys = o.config.ReadKeys()
	if o.config.ServesPlainData() {
		return report(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData,
			fmt.Sprintf("Every replica of the API server writes with the key %s and still reads plain data. The "+
				"operator checks the values in etcd, and takes identity out of the configuration once every value "+
				"is written with the key.", writeKey.Name()))
	}
	if !encryptedCheckPassed(o, previous) {
		return report(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys,
			fmt.Sprintf("Every replica of the API server writes with the key %s. The operator checks the values "+
				"in etcd.", writeKey.Name()))
	}
	return report(metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted,
		fmt.Sprintf("Every replica of the API server writes with the key %s, no replica serves plain data, and the "+
			"last check found every value written with it.", writeKey.Name()))
}

// servesPlainData reports whether a replica of the API server serves plain data: one that runs without a
// configuration, one that reports the configuration of the Secret when that has identity, and one that reports
// another configuration, which the operator cannot tell from one that has identity. A replica that does not answer is
// not counted.
func servesPlainData(o *encryptionObservation) bool {
	if !o.withConfiguration {
		return true
	}
	for _, replica := range o.replicas {
		if !replica.answered {
			continue
		}
		if replica.hash != o.hash || o.config == nil || o.config.ServesPlainData() {
			return true
		}
	}
	return false
}

// loadingMessage says which form is being loaded and which replicas have not loaded it, up to namedReplicas of them
// by the name of their Pod (CP-241).
func loadingMessage(form encryptionconfig.Form, pods []string, unlisted int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Waiting for every replica of the API server to load the form %s of the encryption configuration.",
		form)
	if len(pods) > 0 {
		named := pods[:min(len(pods), namedReplicas)]
		fmt.Fprintf(&b, " Not loaded by %s", strings.Join(named, ", "))
		if more := len(pods) - len(named); more > 0 {
			fmt.Fprintf(&b, " and %d more", more)
		}
		b.WriteString(".")
	}
	switch {
	case unlisted == 1:
		b.WriteString(" There is 1 replica that no EndpointSlice lists yet.")
	case unlisted > 1:
		fmt.Fprintf(&b, " There are %d replicas that no EndpointSlice lists yet.", unlisted)
	}
	return b.String()
}

// apiequalityEmpty reports whether a status.encryption has no field set.
func apiequalityEmpty(e *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus) bool {
	return e.WriteKey == nil && len(e.ReadKeys) == 0 && len(e.KeysInUse) == 0 && e.NextRotationTime == nil &&
		e.PlainDataServed == nil && e.LastCheckTime == nil && e.StaleValues == nil
}

// setDataEncrypted sets the condition DataEncrypted of a status. Its last transition time changes only when its
// status does (CP-064).
func setDataEncrypted(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conditionStatus metav1.ConditionStatus,
	reason, message string,
) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted,
		Status:             conditionStatus,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// reportEncryptionAfter sets the condition DataEncrypted and status.encryption of a status after the parts of a pass,
// from what the step of the encryption configuration observed, or from a new observation when the pass did not get
// to that step, so that the condition says what it says wherever the pass stopped, and nothing waits for it (CP-240,
// CP-245). An observation that fails leaves them as they are, and its error is returned.
func (r *Reconciler) reportEncryptionAfter(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	observed *encryptionObservation,
) error {
	if observed == nil {
		var err error
		if observed, err = r.observeEncryption(ctx, obj, spec); err != nil {
			return err
		}
	}
	r.reportEncryptionOf(obj, status, observed)
	return nil
}

// reportEncryptionOf sets the condition DataEncrypted and status.encryption of a status from an observation, and
// records the event EncryptionStalled for a replica that a change has waited for since stallDelay (CP-243).
func (r *Reconciler) reportEncryptionOf(
	obj client.Object,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	o *encryptionObservation,
) {
	report := reportEncryption(o, status.Encryption)
	setDataEncrypted(status, obj.GetGeneration(), report.status, report.reason, report.message)
	status.Encryption = report.encryption

	var waiting []string
	if report.reason == kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration && o.withConfiguration {
		waiting, _ = o.notLoaded()
	}
	stalled := r.checks().stalled(client.ObjectKeyFromObject(obj), o.hash, waiting, r.now())
	if len(stalled) > 0 && r.Recorder != nil {
		r.Recorder.Eventf(obj, nil, corev1.EventTypeWarning, EncryptionStalledEventReason, "Reconcile",
			"The change of the encryption configuration has waited for %s for %s. %s", strings.Join(stalled, ", "),
			stallDelay, report.message)
	}
}

// recordEncryptionEvents records the events of a change of the condition DataEncrypted from the status before to the
// status that was written: DataEncrypted when data comes to be encrypted (CP-243), and EncryptionStalled when the
// operator comes to hold the encryption configuration because keys are missing or the configuration is invalid
// (CP-243).
func (r *Reconciler) recordEncryptionEvents(
	obj client.Object,
	previous, current *kubernetesimalv1alpha1.ControlPlaneStatus,
) {
	if r.Recorder == nil {
		return
	}
	condition := meta.FindStatusCondition(current.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
	if condition == nil {
		return
	}
	if firstEncrypted(previous, current) {
		r.Recorder.Eventf(obj, nil, corev1.EventTypeNormal, DataEncryptedEventReason, "Reconcile", "%s",
			condition.Message)
		return
	}
	if condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing &&
		condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid {
		return
	}
	before := meta.FindStatusCondition(previous.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
	if before != nil && before.Reason == condition.Reason {
		return
	}
	r.Recorder.Eventf(obj, nil, corev1.EventTypeWarning, EncryptionStalledEventReason, "Reconcile", "%s",
		condition.Message)
}

// firstEncrypted reports whether the condition DataEncrypted of a status comes to have the reason Encrypted for the
// first time (CP-243): it has it now, the status before did not have it, and the status before does not show data
// that was encrypted already, with no replica known to serve plain data and a check that passed, as after a replica
// that did not answer for a while.
func firstEncrypted(previous, current *kubernetesimalv1alpha1.ControlPlaneStatus) bool {
	now := meta.FindStatusCondition(current.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
	if now == nil || now.Reason != kubernetesimalv1alpha1.ControlPlaneReasonEncrypted {
		return false
	}
	before := meta.FindStatusCondition(previous.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted)
	if before != nil && before.Reason == kubernetesimalv1alpha1.ControlPlaneReasonEncrypted {
		return false
	}
	e := previous.Encryption
	encryptedBefore := e != nil && e.PlainDataServed != nil && !*e.PlainDataServed && e.LastCheckTime != nil &&
		ptr.Deref(e.StaleValues, -1) == 0
	return !encryptedBefore
}
