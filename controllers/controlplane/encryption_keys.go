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
	stderrors "errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

const (
	// keyCheckBeforeReplicas is the hash under which the operator remembers the check of the etcd cluster of a
	// control plane that has no replica yet, before it creates a key or starts the first replica (CP-235).
	keyCheckBeforeReplicas = "before-replicas"
	// keyCheckWithoutSecret is the hash under which the operator remembers the check of the etcd cluster of a control
	// plane whose replicas run while the Secret of CP-210 does not exist (CP-235, CP-236).
	keyCheckWithoutSecret = "without-secret"
)

// encryptionHold says why the encryption configuration of a control plane is not used or created in a pass, and
// what the condition DataEncrypted says meanwhile (CP-236, CP-237). Its message holds the names of keys, never a byte
// of one.
type encryptionHold struct {
	reason, message string
}

func (h *encryptionHold) Error() string { return h.message }

// holdEncryption returns the error with which reconcileEncryptionConfig holds a control plane: a RequeueError, so
// that the pass comes back, that wraps the hold, so that the report says it.
func holdEncryption(reason, message string) error {
	return errors.NewRequeueError("the encryption configuration is held").WithDelay(waitDelay).
		Wrap(&encryptionHold{reason: reason, message: message})
}

// keysOfValues returns the names of the keys that the values that a check counted were written with, in order, and
// whether it counted a value that another provider than secretbox wrote.
func keysOfValues(result checkResult) ([]string, bool) {
	var names []string
	for name, count := range result.values {
		if count > 0 && name != plainValues && name != otherValues {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, result.values[otherValues] > 0
}

// keysOfStatus returns the names of the keys that status.encryption names as the write key or a read key.
func keysOfStatus(previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus) []string {
	if previous == nil {
		return nil
	}
	var names []string
	if previous.WriteKey != nil && *previous.WriteKey != "" {
		names = append(names, *previous.WriteKey)
	}
	names = append(names, previous.ReadKeys...)
	return names
}

// neededKeys returns the names of the keys that a control plane needs, in order: those that status.encryption names
// as the write key or a read key, and those that the last check found a value written with (CP-235).
func neededKeys(previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus, check *encryptionCheck) []string {
	names := keysOfStatus(previous)
	if check != nil && check.done {
		found, _ := keysOfValues(check.result)
		names = append(names, found...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// missingKeys returns the names of the needed keys that a configuration does not hold.
func missingKeys(needed, held []string) []string {
	var missing []string
	for _, name := range needed {
		if !slices.Contains(held, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// keysMissingMessage is the message of KeysMissing for a Secret that does not exist or that lacks keys (CP-236).
func keysMissingMessage(secretName string, exists bool, missing []string, other bool) string {
	var what []string
	if len(missing) > 0 {
		what = append(what, fmt.Sprintf("the keys %s", strings.Join(missing, ", ")))
	}
	if other {
		what = append(what, "the key of values that another provider than secretbox wrote")
	}
	where := fmt.Sprintf("The Secret %s does not exist, and the values in etcd need %s", secretName,
		strings.Join(what, " and "))
	if exists {
		where = fmt.Sprintf("The Secret %s lacks %s, which the values in etcd need", secretName,
			strings.Join(what, " and "))
	}
	return where + ". The operator creates no key in their place and starts or changes no replica. Create the " +
		"Secret again from a copy that holds them."
}

// lastKeyCheck returns the check of the etcd cluster of a control plane that the operator remembers for the
// ControlPlane object and its Etcd object, or nil.
func (r *Reconciler) lastKeyCheck(obj client.Object, spec *kubernetesimalv1alpha1.ControlPlaneSpec) *encryptionCheck {
	check := r.checks().get(client.ObjectKeyFromObject(obj))
	if check == nil || check.uid != obj.GetUID() || check.etcd != spec.EtcdRef.Name {
		return nil
	}
	return check
}

// keyCheck returns a check of the etcd cluster of a control plane that ended under a hash, and begins one when there
// is none. It returns nil while the check runs or cannot begin: a check that fails, times out, or is stopped has not
// ended, and counts as none (CP-235).
func (r *Reconciler) keyCheck(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	hash string,
) *encryptionCheck {
	if r.EtcdClient == nil {
		return nil
	}
	of := checkOf{uid: obj.GetUID(), etcd: spec.EtcdRef.Name, hash: hash}
	check := r.checks().get(client.ObjectKeyFromObject(obj))
	if check != nil && check.checkOf == of {
		if check.done {
			return check
		}
		return nil
	}
	r.beginCheck(ctx, obj, spec, etcdAuthority, client.ObjectKeyFromObject(obj), of, "")
	return nil
}

// decideWithoutSecret decides for a control plane whose Secret of CP-210 does not exist whether the operator creates
// one with a new key: only when status.encryption names no key and a check that ended found no value that begins
// with k8s:enc: (CP-235). Otherwise it holds the control plane with KeysMissing (CP-236), or while the check runs.
// running says that replicas of the API server run.
func (r *Reconciler) decideWithoutSecret(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	previous *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus,
	running bool,
) error {
	name := encryptionConfigName(spec)
	if named := keysOfStatus(previous); len(named) > 0 {
		return holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing,
			keysMissingMessage(name, false, named, false))
	}
	hash, reason := keyCheckBeforeReplicas, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer
	message := "The control plane has no replica of the API server yet. The operator checks the values in etcd " +
		"before it creates a key and starts the first replica."
	if running {
		hash, reason = keyCheckWithoutSecret, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration
		message = fmt.Sprintf("The Secret %s does not exist. The operator checks the values in etcd before it "+
			"creates a key.", name)
	}
	check := r.keyCheck(ctx, obj, spec, etcdAuthority, hash)
	if check == nil {
		return holdEncryption(reason, message)
	}
	found, other := keysOfValues(check.result)
	if len(found) > 0 || other {
		return holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing,
			keysMissingMessage(name, false, found, other))
	}
	return r.createEncryptionConfig(ctx, obj, spec)
}

// encryptionConfigHeld returns what a pass returns when reconcileEncryptionConfig failed with err. A Secret of CP-210
// that the operator does not own sets the condition NameConflict (CP-101, CP-103). A hold is kept in the observation
// of the pass, so that the condition DataEncrypted says it (CP-240).
func (r *Reconciler) encryptionConfigHeld(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	observed **encryptionObservation,
	err error,
) error {
	if notOwned := k8s_object.AsNotOwned(err); notOwned != nil {
		setNameConflict(status, obj.GetGeneration(), notOwned)
		return notOwnedAsRequeue(err)
	}
	var hold *encryptionHold
	if !stderrors.As(err, &hold) {
		return err
	}
	o, observeErr := r.observeEncryption(ctx, obj, spec)
	if observeErr != nil {
		return observeErr
	}
	o.hold = hold
	*observed = o
	return err
}
