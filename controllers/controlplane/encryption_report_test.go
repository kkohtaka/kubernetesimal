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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace/noop"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These unit tests claim the rows of the table of CP-240 that a new control plane goes through, the messages of
// CP-241, the fields of CP-242 that they set, and the decisions of CP-243 about when an event is recorded. The rows
// KeysMissing, ConfigurationInvalid, PlainDataLeft, RotatingKey, WaitingForBackup, and OldKeysLeft come with the steps
// of lost keys, the rewrite, the rotation, and the backups.

// reportKeys are the keys of the unit tests of the report, made from bytes that the tests know, so that they can look
// for them in what the report says.
type reportKeys struct {
	write, read       encryptionconfig.Key
	writeRaw, readRaw []byte
}

func newReportKeys(t *testing.T) reportKeys {
	t.Helper()
	writeRaw := bytes.Repeat([]byte{0x5a}, encryptionconfig.KeySize)
	readRaw := bytes.Repeat([]byte{0xa5}, encryptionconfig.KeySize)
	read, err := encryptionconfig.NewKey(bytes.NewReader(readRaw), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	write, err := encryptionconfig.NewKey(bytes.NewReader(writeRaw), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return reportKeys{write: write, read: read, writeRaw: writeRaw, readRaw: readRaw}
}

// configurationOf returns a configuration and its hash.
func configurationOf(t *testing.T, config encryptionconfig.Configuration) (*encryptionconfig.Configuration, string) {
	t.Helper()
	data, err := config.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return &config, encryptionconfig.Hash(data)
}

func encryptedOf(t *testing.T, write encryptionconfig.Key, read ...encryptionconfig.Key) encryptionconfig.Configuration {
	t.Helper()
	config, err := encryptionconfig.Encrypted(write, read...)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// expectNoKeyBytes fails when a text holds a key in any of the ways in which bytes are commonly written.
func expectNoKeyBytes(t *testing.T, what, text string, raws ...[]byte) {
	t.Helper()
	for _, raw := range raws {
		for _, form := range []string{string(raw), base64.StdEncoding.EncodeToString(raw), hex.EncodeToString(raw)} {
			if strings.Contains(text, form) {
				t.Errorf("%s holds a byte of a key: %q", what, text)
			}
		}
	}
}

func loadedBy(hash string, pods ...string) []replicaLoad {
	var loads []replicaLoad
	for _, pod := range pods {
		loads = append(loads, replicaLoad{pod: pod, hash: hash, answered: true})
	}
	return loads
}

func unanswered(pods ...string) []replicaLoad {
	var loads []replicaLoad
	for _, pod := range pods {
		loads = append(loads, replicaLoad{pod: pod})
	}
	return loads
}

func TestReportBeforeTheFirstReplica(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	for name, observation := range map[string]*encryptionObservation{
		"without a Deployment":               {config: config, hash: hash},
		"with a Deployment of no replica":    {config: config, hash: hash, withConfiguration: true},
		"without the Secret and no replicas": {},
	} {
		t.Run(name, func(t *testing.T) {
			report := reportEncryption(observation, nil)
			if report.status != metav1.ConditionFalse ||
				report.reason != kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer {
				t.Errorf("[CP-240] got %s %s, want False WaitingForAPIServer", report.status, report.reason)
			}
			if report.message == "" {
				t.Error("[CP-240] the message is empty")
			}
			if report.encryption != nil && report.encryption.PlainDataServed != nil {
				t.Errorf("[CP-242] plainDataServed is %v before the first replica", *report.encryption.PlainDataServed)
			}
		})
	}
}

func TestReportWithoutAConfiguration(t *testing.T) {
	report := reportEncryption(&encryptionObservation{
		replicasCounted: 2,
		replicas:        unanswered("first-apiserver-a", "first-apiserver-b"),
	}, nil)
	if report.status != metav1.ConditionFalse ||
		report.reason != kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration {
		t.Errorf("[CP-240] got %s %s, want False LoadingConfiguration", report.status, report.reason)
	}
	if !strings.Contains(report.message, "without an encryption configuration") {
		t.Errorf("[CP-241] the message %q does not say that the replicas run without a configuration", report.message)
	}
	if report.encryption == nil || !ptr.Deref(report.encryption.PlainDataServed, false) {
		t.Error("[CP-242] plainDataServed is not true while the replicas run without a configuration")
	}
}

func TestReportWhileAReplicaLoadsWriteKey(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	report := reportEncryption(&encryptionObservation{
		withConfiguration: true, config: config, hash: hash, replicasCounted: 3,
		replicas: append(append(loadedBy(hash, "first-apiserver-a"), unanswered("first-apiserver-b")...),
			replicaLoad{pod: "first-apiserver-c", hash: "sha256:another", answered: true}),
	}, nil)
	if report.status != metav1.ConditionFalse ||
		report.reason != kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration {
		t.Fatalf("[CP-240] got %s %s, want False LoadingConfiguration", report.status, report.reason)
	}
	for _, want := range []string{"WriteKey", "first-apiserver-b", "first-apiserver-c"} {
		if !strings.Contains(report.message, want) {
			t.Errorf("[CP-241] the message %q does not name %s", report.message, want)
		}
	}
	if strings.Contains(report.message, "first-apiserver-a") {
		t.Errorf("[CP-241] the message %q names a replica that has loaded the configuration", report.message)
	}
	if report.encryption == nil || !ptr.Deref(report.encryption.PlainDataServed, false) {
		t.Error("[CP-242] plainDataServed is not true while a replica has loaded WriteKey")
	}
	if report.encryption.WriteKey != nil {
		t.Errorf("[CP-242] writeKey is %s before every replica has loaded a configuration", *report.encryption.WriteKey)
	}
}

func TestReportNamesTenReplicasAtMost(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	var pods []string
	for i := range 12 {
		pods = append(pods, fmt.Sprintf("first-apiserver-%02d", i))
	}
	report := reportEncryption(&encryptionObservation{
		withConfiguration: true, config: config, hash: hash, replicasCounted: 13, replicas: unanswered(pods...),
	}, nil)
	named := 0
	for _, pod := range pods {
		if strings.Contains(report.message, pod) {
			named++
		}
	}
	if named != 10 {
		t.Errorf("[CP-241] the message names %d replicas, want 10: %q", named, report.message)
	}
	if !strings.Contains(report.message, "2 more") {
		t.Errorf("[CP-241] the message %q does not count the replicas that it does not name", report.message)
	}
	if !strings.Contains(report.message, "1 replica that no EndpointSlice lists yet") {
		t.Errorf("[CP-241] the message %q does not count the replica that is not listed", report.message)
	}
}

func TestReportWhileTheOperatorChecksPlainData(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	began := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	ended := began.Add(time.Minute)
	for name, check := range map[string]*checkSnapshot{
		"before a check ends": {hash: hash, began: began, counts: true},
		"after a failed one":  {hash: hash, began: began, ended: ended, done: true, stale: 3, counts: true},
	} {
		t.Run(name, func(t *testing.T) {
			report := reportEncryption(&encryptionObservation{
				withConfiguration: true, config: config, hash: hash, replicasCounted: 2,
				replicas: loadedBy(hash, "first-apiserver-a", "first-apiserver-b"), check: check,
			}, nil)
			if report.status != metav1.ConditionFalse ||
				report.reason != kubernetesimalv1alpha1.ControlPlaneReasonRewritingPlainData {
				t.Fatalf("[CP-240] got %s %s, want False RewritingPlainData", report.status, report.reason)
			}
			if !strings.Contains(report.message, "checks") {
				t.Errorf("[CP-241] the message %q does not say that the operator checks", report.message)
			}
			e := report.encryption
			if e == nil || ptr.Deref(e.WriteKey, "") != keys.write.Name() || len(e.ReadKeys) != 0 ||
				!ptr.Deref(e.PlainDataServed, false) {
				t.Errorf("[CP-242] got %+v, want the write key %s, no read key, and plain data served", e, keys.write)
			}
			if fmt.Sprint(e.KeysInUse) != fmt.Sprint([]string{keys.write.Name()}) {
				t.Errorf("[CP-242] keysInUse is %v, want the write key", e.KeysInUse)
			}
			if check.done {
				if e.LastCheckTime == nil || !e.LastCheckTime.Time.Equal(ended) || ptr.Deref(e.StaleValues, -1) != 3 {
					t.Errorf("[CP-242] got lastCheckTime %v and staleValues %v, want %s and 3", e.LastCheckTime,
						e.StaleValues, ended)
				}
			} else if e.LastCheckTime != nil || e.StaleValues != nil {
				t.Errorf("[CP-242] got lastCheckTime %v and staleValues %v before a check has ended", e.LastCheckTime,
					e.StaleValues)
			}
		})
	}
}

func TestReportWhileReplicasLoadEncrypted(t *testing.T) {
	keys := newReportKeys(t)
	_, previousHash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	config, hash := configurationOf(t, encryptedOf(t, keys.write))
	previous := &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
		WriteKey: ptr.To(keys.write.Name()), PlainDataServed: ptr.To(true),
	}
	report := reportEncryption(&encryptionObservation{
		withConfiguration: true, config: config, hash: hash, replicasCounted: 2,
		replicas: append(loadedBy(hash, "first-apiserver-a"), loadedBy(previousHash, "first-apiserver-b")...),
	}, previous)
	if report.status != metav1.ConditionFalse ||
		report.reason != kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration {
		t.Fatalf("[CP-240] got %s %s, want False LoadingConfiguration", report.status, report.reason)
	}
	if !strings.Contains(report.message, "Encrypted") || !strings.Contains(report.message, "first-apiserver-b") {
		t.Errorf("[CP-241] the message %q does not name the form Encrypted and the replica", report.message)
	}
	e := report.encryption
	if e == nil || !ptr.Deref(e.PlainDataServed, false) || ptr.Deref(e.WriteKey, "") != keys.write.Name() {
		t.Errorf("[CP-242] got %+v, want plain data served and the write key %s", e, keys.write)
	}
}

func TestReportOfAReplicaThatDoesNotAnswerAfterTheDataIsEncrypted(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptedOf(t, keys.write))
	previous := &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
		WriteKey: ptr.To(keys.write.Name()), PlainDataServed: ptr.To(false),
		LastCheckTime: &metav1.Time{Time: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)}, StaleValues: ptr.To[int64](0),
	}
	report := reportEncryption(&encryptionObservation{
		withConfiguration: true, config: config, hash: hash, replicasCounted: 2,
		replicas: append(loadedBy(hash, "first-apiserver-a"), unanswered("first-apiserver-c")...),
	}, previous)
	if report.status != metav1.ConditionFalse ||
		report.reason != kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration {
		t.Fatalf("[CP-240] got %s %s, want False LoadingConfiguration", report.status, report.reason)
	}
	if report.encryption == nil || ptr.Deref(report.encryption.PlainDataServed, true) {
		t.Error("[CP-242] plainDataServed is not false while no replica is known to serve plain data")
	}
}

func TestReportOfTheFormEncrypted(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptedOf(t, keys.write, keys.read))
	checked := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	passedBefore := &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
		WriteKey: ptr.To(keys.write.Name()), PlainDataServed: ptr.To(true),
		LastCheckTime: &metav1.Time{Time: checked}, StaleValues: ptr.To[int64](0),
	}
	cases := []struct {
		name       string
		check      *checkSnapshot
		previous   *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus
		wantReason string
		wantStale  *int64
	}{
		{name: "after the check that passed before the change", previous: passedBefore,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonEncrypted, wantStale: ptr.To[int64](0)},
		{name: "with a check that passed", wantReason: kubernetesimalv1alpha1.ControlPlaneReasonEncrypted,
			check:     &checkSnapshot{hash: hash, began: checked, ended: checked, done: true, counts: true},
			wantStale: ptr.To[int64](0)},
		{name: "without a check", wantReason: kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys},
		{name: "with a check that found a stale value", wantReason: kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys,
			check:     &checkSnapshot{hash: hash, began: checked, ended: checked, done: true, stale: 1, counts: true},
			wantStale: ptr.To[int64](1)},
		{name: "with a check that passed but began too early",
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys,
			check:      &checkSnapshot{hash: hash, began: checked, ended: checked, done: true}, wantStale: ptr.To[int64](0)},
		{name: "after a check for another write key",
			previous: &kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
				WriteKey: ptr.To(keys.read.Name()), LastCheckTime: &metav1.Time{Time: checked}, StaleValues: ptr.To[int64](0),
			},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys, wantStale: ptr.To[int64](0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			report := reportEncryption(&encryptionObservation{
				withConfiguration: true, config: config, hash: hash, replicasCounted: 2,
				replicas: loadedBy(hash, "first-apiserver-a", "first-apiserver-b"), check: c.check,
				retired: []string{keys.read.Name()},
			}, c.previous)
			if report.status != metav1.ConditionTrue || report.reason != c.wantReason {
				t.Fatalf("[CP-240] got %s %s, want True %s", report.status, report.reason, c.wantReason)
			}
			if c.wantReason == kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys &&
				!strings.Contains(report.message, "checks") {
				t.Errorf("[CP-241] the message %q does not say that the operator checks", report.message)
			}
			e := report.encryption
			if e == nil || ptr.Deref(e.WriteKey, "") != keys.write.Name() ||
				fmt.Sprint(e.ReadKeys) != fmt.Sprint([]string{keys.read.Name()}) || ptr.Deref(e.PlainDataServed, true) {
				t.Errorf("[CP-242] got %+v, want the write key %s, the read key %s, and no plain data served", e,
					keys.write, keys.read)
			}
			if fmt.Sprint(e.KeysInUse) != fmt.Sprint([]string{keys.write.Name()}) {
				t.Errorf("[CP-242] keysInUse is %v, want the write key alone, as the read key is retired", e.KeysInUse)
			}
			if ptr.Deref(e.StaleValues, -1) != ptr.Deref(c.wantStale, -1) {
				t.Errorf("[CP-242] staleValues is %v, want %v", ptr.Deref(e.StaleValues, -1), ptr.Deref(c.wantStale, -1))
			}
			if e.NextRotationTime != nil {
				t.Errorf("[CP-242] nextRotationTime is %s, though no rotation is carried out yet", e.NextRotationTime)
			}
		})
	}
}

func TestReportHoldsNoByteOfAKey(t *testing.T) {
	keys := newReportKeys(t)
	writeKey, writeKeyHash := configurationOf(t, encryptionconfig.WriteKey(keys.write))
	encrypted, encryptedHash := configurationOf(t, encryptedOf(t, keys.write, keys.read))
	checked := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	for name, observation := range map[string]*encryptionObservation{
		"loading": {withConfiguration: true, config: writeKey, hash: writeKeyHash, replicasCounted: 2,
			replicas: unanswered("first-apiserver-a")},
		"checking": {withConfiguration: true, config: writeKey, hash: writeKeyHash, replicasCounted: 1,
			replicas: loadedBy(writeKeyHash, "first-apiserver-a"),
			check:    &checkSnapshot{hash: writeKeyHash, began: checked, ended: checked, done: true, stale: 2, counts: true}},
		"encrypted": {withConfiguration: true, config: encrypted, hash: encryptedHash, replicasCounted: 1,
			replicas: loadedBy(encryptedHash, "first-apiserver-a"),
			check:    &checkSnapshot{hash: encryptedHash, began: checked, ended: checked, done: true, counts: true}},
	} {
		t.Run(name, func(t *testing.T) {
			report := reportEncryption(observation, nil)
			expectNoKeyBytes(t, "[CP-241] the message", report.message, keys.writeRaw, keys.readRaw)
			status, err := json.Marshal(report.encryption)
			if err != nil {
				t.Fatal(err)
			}
			expectNoKeyBytes(t, "[CP-242] status.encryption", string(status), keys.writeRaw, keys.readRaw)
		})
	}
}

func TestFirstEncryptedEvent(t *testing.T) {
	checked := metav1.Time{Time: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)}
	withCondition := func(reason string, encryption *kubernetesimalv1alpha1.ControlPlaneEncryptionStatus) *kubernetesimalv1alpha1.ControlPlaneStatus {
		status := metav1.ConditionFalse
		if reason == kubernetesimalv1alpha1.ControlPlaneReasonEncrypted ||
			reason == kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys {
			status = metav1.ConditionTrue
		}
		return &kubernetesimalv1alpha1.ControlPlaneStatus{
			Conditions: []metav1.Condition{{
				Type: kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted, Status: status, Reason: reason,
			}},
			Encryption: encryption,
		}
	}
	encrypted := withCondition(kubernetesimalv1alpha1.ControlPlaneReasonEncrypted,
		&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
			PlainDataServed: ptr.To(false), LastCheckTime: &checked, StaleValues: ptr.To[int64](0),
		})
	cases := []struct {
		name     string
		previous *kubernetesimalv1alpha1.ControlPlaneStatus
		current  *kubernetesimalv1alpha1.ControlPlaneStatus
		want     bool
	}{
		{name: "after replicas served plain data", want: true, current: encrypted,
			previous: withCondition(kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration,
				&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{PlainDataServed: ptr.To(true)})},
		{name: "after the first check of the form Encrypted", want: true, current: encrypted,
			previous: withCondition(kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys,
				&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{PlainDataServed: ptr.To(false)})},
		{name: "after a first check that found a stale value", want: true, current: encrypted,
			previous: withCondition(kubernetesimalv1alpha1.ControlPlaneReasonRewritingOldKeys,
				&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
					PlainDataServed: ptr.To(false), LastCheckTime: &checked, StaleValues: ptr.To[int64](1),
				})},
		{name: "while it stays Encrypted", current: encrypted, previous: encrypted},
		{name: "after a replica that did not answer, once the data was encrypted", current: encrypted,
			previous: withCondition(kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration,
				&kubernetesimalv1alpha1.ControlPlaneEncryptionStatus{
					PlainDataServed: ptr.To(false), LastCheckTime: &checked, StaleValues: ptr.To[int64](0),
				})},
		{name: "while it is not Encrypted",
			previous: withCondition(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer, nil),
			current:  withCondition(kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration, nil)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := firstEncrypted(c.previous, c.current); got != c.want {
				t.Errorf("[CP-243] firstEncrypted is %v, want %v", got, c.want)
			}
		})
	}
}

func TestStalledReplicas(t *testing.T) {
	var checks encryptionChecks
	key := types.NamespacedName{Namespace: "test", Name: "first"}
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

	if got := checks.stalled(key, "sha256:a", []string{"p1", "p2"}, start); len(got) != 0 {
		t.Errorf("[CP-243] stalled at once: %v", got)
	}
	if got := checks.stalled(key, "sha256:a", []string{"p1", "p2"}, start.Add(4*time.Minute)); len(got) != 0 {
		t.Errorf("[CP-243] stalled after four minutes: %v", got)
	}
	// p2 has loaded it, and a replica p3 is added.
	if got := checks.stalled(key, "sha256:a", []string{"p1", "p3"}, start.Add(5*time.Minute)); fmt.Sprint(got) != "[p1]" {
		t.Errorf("[CP-243] stalled after five minutes: %v, want [p1]", got)
	}
	if got := checks.stalled(key, "sha256:a", []string{"p1", "p3"}, start.Add(8*time.Minute)); len(got) != 0 {
		t.Errorf("[CP-243] stalled again for the same replica: %v", got)
	}
	if got := checks.stalled(key, "sha256:a", []string{"p1", "p3"}, start.Add(10*time.Minute)); fmt.Sprint(got) != "[p3]" {
		t.Errorf("[CP-243] stalled for the added replica: %v, want [p3]", got)
	}
	// A new configuration starts the wait again.
	if got := checks.stalled(key, "sha256:b", []string{"p1"}, start.Add(11*time.Minute)); len(got) != 0 {
		t.Errorf("[CP-243] stalled at once for a new configuration: %v", got)
	}
	if got := checks.stalled(key, "sha256:b", []string{"p1"}, start.Add(16*time.Minute)); fmt.Sprint(got) != "[p1]" {
		t.Errorf("[CP-243] stalled for a new configuration: %v, want [p1]", got)
	}
}

func TestStalledReplicasAreForgottenWithTheControlPlane(t *testing.T) {
	var checks encryptionChecks
	key := types.NamespacedName{Namespace: "test", Name: "first"}
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

	checks.stalled(key, "sha256:a", []string{"p1"}, start)
	// The ControlPlane object is deleted, and one of the same name waits for a replica of the same name.
	checks.forget(key)
	if got := checks.stalled(key, "sha256:a", []string{"p1"}, start.Add(5*time.Minute)); len(got) != 0 {
		t.Errorf("a replica of a forgotten control plane has waited since before: %v", got)
	}
}

func TestTheFormEncryptedDoesNotTakeTheStepOfWriteKey(t *testing.T) {
	keys := newReportKeys(t)
	config, hash := configurationOf(t, encryptedOf(t, keys.write))
	obj := &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{
		Namespace: "default", Name: "cp", UID: "uid-1",
	}}
	spec := &kubernetesimalv1alpha1.ControlPlaneSpec{EtcdRef: kubernetesimalv1alpha1.LocalEtcdReference{Name: "etcd"}}
	r := &Reconciler{EtcdClient: struct{ etcdclient.Interface }{}, Tracer: noop.NewTracerProvider().Tracer("test")}
	key := client.ObjectKeyFromObject(obj)

	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	r.checks().observeLoaded(key, hash, true, at)
	done := make(chan struct{})
	r.checks().start(key, checkOf{uid: obj.UID, etcd: "etcd", hash: hash}, at.Add(time.Second),
		func(context.Context) (checkResult, error) {
			defer close(done)
			return checkResult{writeKey: keys.write.Name(), values: map[string]int64{keys.write.Name(): 1}}, nil
		}, func() time.Time { return at.Add(2 * time.Second) })
	<-done
	for r.checks().get(key) == nil || !r.checks().get(key).done {
		time.Sleep(time.Millisecond)
	}

	// The pass observed the check before it ended, so its snapshot has none, and the check passed since.
	o := &encryptionObservation{
		secretName: "encryption-config-etcd", config: config, hash: hash, withConfiguration: true,
		replicasCounted: 1, deploymentCurrent: true, replicas: loadedBy(hash, "cp-apiserver-1-a"),
	}
	if err := r.reconcileEncryptionStep(context.Background(), obj, spec, nil, o, nil); err != nil {
		t.Errorf("the step in the form Encrypted failed: %v", err)
	}
}
