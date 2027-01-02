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
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

// These unit tests cover the parts of the decision about lost keys that the envtest suite reaches only through whole
// control planes. The requirements are claimed by the suite in test/envtest/controlplane.

func TestKeysOfValues(t *testing.T) {
	names, other := keysOfValues(checkResult{values: map[string]int64{
		plainValues: 3, "k2": 1, "k1": 2, "k3": 0,
	}})
	if !slices.Equal(names, []string{"k1", "k2"}) || other {
		t.Errorf("the keys are %v and other %v, want [k1 k2] and no other", names, other)
	}
	if _, other := keysOfValues(checkResult{values: map[string]int64{otherValues: 1}}); !other {
		t.Error("a value of another provider was not reported")
	}
}

func TestNeededKeys(t *testing.T) {
	previous := &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
		WriteKey: new("k2"),
		ReadKeys: []string{"k1", "k2"},
	}
	done := &encryptionCheck{done: true, result: checkResult{values: map[string]int64{"k3": 1, "k1": 1}}}
	if got := neededKeys(previous, done); !slices.Equal(got, []string{"k1", "k2", "k3"}) {
		t.Errorf("the needed keys are %v, want [k1 k2 k3]", got)
	}
	// A check that did not end counts as none.
	running := &encryptionCheck{result: checkResult{values: map[string]int64{"k3": 1}}}
	if got := neededKeys(nil, running); len(got) != 0 {
		t.Errorf("the needed keys of a check that did not end are %v, want none", got)
	}
	if got := neededKeys(&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{WriteKey: new("")}, nil); len(got) != 0 {
		t.Errorf("the needed keys of an empty write key are %v, want none", got)
	}
}

func TestMissingKeys(t *testing.T) {
	if got := missingKeys([]string{"k1", "k2", "k3"}, []string{"k2"}); !slices.Equal(got, []string{"k1", "k3"}) {
		t.Errorf("the missing keys are %v, want [k1 k3]", got)
	}
	if got := missingKeys([]string{"k1"}, []string{"k1", "k2"}); len(got) != 0 {
		t.Errorf("the missing keys are %v, want none", got)
	}
}

func TestKeysMissingMessage(t *testing.T) {
	for _, tc := range []struct {
		exists  bool
		missing []string
		other   bool
		want    []string
	}{
		{missing: []string{"k1", "k2"}, want: []string{"The Secret s does not exist", "the keys k1, k2", "Create the Secret again"}},
		{exists: true, missing: []string{"k1"}, want: []string{"The Secret s lacks the keys k1"}},
		{other: true, want: []string{"another provider than secretbox"}},
		{missing: []string{"k1"}, other: true, want: []string{"the keys k1 and the key of values that another provider"}},
	} {
		got := keysMissingMessage("s", tc.exists, tc.missing, tc.other)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("the message %q does not say %q", got, want)
			}
		}
	}
}

func TestHoldEncryption(t *testing.T) {
	err := holdEncryption(kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing, "keys are missing")
	var hold *encryptionHold
	if !stderrors.As(err, &hold) || hold.reason != kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing ||
		hold.Error() != "keys are missing" {
		t.Errorf("the hold of %v is %v", err, hold)
	}
	var requeue *errors.RequeueError
	if !stderrors.As(err, &requeue) {
		t.Errorf("%v is no RequeueError", err)
	}
}

func TestEncryptionConfigHeldPassesOtherErrors(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{})
	var observed *encryptionObservation
	status := &kubernetesimalv1alpha1.ControlPlaneStatus{}
	if err := r.encryptionConfigHeld(context.Background(), newControlPlane(), &newControlPlane().Spec, status,
		&observed, errInjected); !stderrors.Is(err, errInjected) || observed != nil {
		t.Errorf("the error is %v and the observation %v, want the error as it is and none", err, observed)
	}
}

// withDataEncrypted returns a status whose condition DataEncrypted has a reason.
func withDataEncrypted(reason string) *kubernetesimalv1alpha1.ControlPlaneStatus {
	return &kubernetesimalv1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{{
		Type:    kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted,
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: "message of " + reason,
	}}}
}

func TestRecordEncryptionEvents(t *testing.T) {
	keysMissing := kubernetesimalv1alpha1.ControlPlaneReasonKeysMissing
	invalid := kubernetesimalv1alpha1.ControlPlaneReasonConfigurationInvalid
	loading := kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration
	for name, tc := range map[string]struct {
		previous, current *kubernetesimalv1alpha1.ControlPlaneStatus
		want              string
	}{
		"keys come to be missing":         {withDataEncrypted(loading), withDataEncrypted(keysMissing), EncryptionStalledEventReason},
		"the configuration becomes wrong": {withDataEncrypted(keysMissing), withDataEncrypted(invalid), EncryptionStalledEventReason},
		"keys stay missing":               {withDataEncrypted(keysMissing), withDataEncrypted(keysMissing), ""},
		"the keys are back":               {withDataEncrypted(keysMissing), withDataEncrypted(loading), ""},
		"no condition":                    {withDataEncrypted(loading), &kubernetesimalv1alpha1.ControlPlaneStatus{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			r := &Reconciler{Recorder: recorder}
			r.recordEncryptionEvents(newControlPlane(), tc.previous, tc.current)
			select {
			case e := <-recorder.Events:
				if tc.want == "" || !strings.Contains(e, tc.want) {
					t.Errorf("the event %q was recorded, want %q", e, tc.want)
				}
			default:
				if tc.want != "" {
					t.Errorf("no event was recorded, want %q", tc.want)
				}
			}
		})
	}
	// Without a recorder, nothing is recorded and nothing fails.
	(&Reconciler{}).recordEncryptionEvents(newControlPlane(), withDataEncrypted(loading), withDataEncrypted(keysMissing))
}
