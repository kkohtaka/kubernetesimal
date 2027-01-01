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
	"crypto/tls"
	stderrors "errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// testGeneration is the metadata.generation of the Etcd object in these tests.
const testGeneration = 7

// probedCluster is what the fake etcd answers to the prober.
type probedCluster struct {
	etcdclient.Interface
	healthy   bool
	healthErr error
	members   []etcdclient.Member
	listErr   error
	silent    map[string]bool
	// statuses is what the member at each client URL answers about its database and the space alarms.
	statuses map[string]etcdclient.Status
	// clusterVersion is the cluster version that the fake etcd reports. When it is empty, the fake does not answer.
	clusterVersion string
}

func (c *probedCluster) ClusterVersion(context.Context, string, *tls.Config) (string, error) {
	if c.clusterVersion == "" {
		return "", stderrors.New("the fake cluster does not report its version")
	}
	return c.clusterVersion, nil
}

func (c *probedCluster) Health(context.Context, string, *tls.Config) (bool, string, error) {
	if c.healthy {
		return true, "", c.healthErr
	}
	return false, "the fake cluster is not healthy", c.healthErr
}

func (c *probedCluster) MemberList(context.Context, string, *tls.Config) ([]etcdclient.Member, error) {
	return c.members, c.listErr
}

func (c *probedCluster) MemberStatus(_ context.Context, url string, _ *tls.Config) (etcdclient.Status, error) {
	if c.silent[url] {
		return etcdclient.Status{}, stderrors.New("the fake member does not answer")
	}
	return c.statuses[url], nil
}

// member returns a member of the fake etcd of a name.
func member(name string) etcdclient.Member {
	return etcdclient.Member{Name: name, ClientURLs: []string{"https://" + name + ":2379"}}
}

// probedEtcd returns an Etcd object of the test generation, with its spec and a status that names its cluster
// Service, and a client that serves that Service and the EtcdNode objects of the given names.
func probedEtcd(t *testing.T, nodes ...string) (
	*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdSpec, *kubernetesimalv1alpha1.EtcdStatus, client.Client,
) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	e := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{
		Namespace: "default", Name: "etcd", Generation: testGeneration,
	}}
	objects := []client.Object{&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd"},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.0.0.1",
			Ports:     []corev1.ServicePort{{Name: "etcd", Port: 2379}},
		},
	}}
	for _, name := range nodes {
		objects = append(objects, &kubernetesimalv1alpha1.EtcdNode{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: name, Labels: membership.Labels(e.Name),
		}})
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	status := &kubernetesimalv1alpha1.EtcdStatus{ServiceRef: &corev1.LocalObjectReference{Name: "etcd"}}
	return e, e.Spec.DeepCopy(), status, c
}

// expectCondition fails unless a status has a condition of a type with the given status and reason, the generation
// of the test, and a lastTransitionTime.
func expectCondition(
	t *testing.T,
	status *kubernetesimalv1alpha1.EtcdStatus,
	conditionType string,
	want metav1.ConditionStatus,
	reason string,
) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(status.Conditions, conditionType)
	if condition == nil {
		t.Fatalf("no condition %s in %+v", conditionType, status.Conditions)
	}
	if condition.Status != want || condition.Reason != reason {
		t.Errorf("condition %s is %s with the reason %q, want %s with %q",
			conditionType, condition.Status, condition.Reason, want, reason)
	}
	if condition.ObservedGeneration != testGeneration {
		t.Errorf("condition %s observed the generation %d, want %d",
			conditionType, condition.ObservedGeneration, testGeneration)
	}
	if condition.LastTransitionTime.IsZero() {
		t.Errorf("condition %s has no lastTransitionTime", conditionType)
	}
	return condition
}

func TestProberWritesTheConditionsWithTheirReasons(t *testing.T) {
	ctx := context.Background()

	t.Run("[ETCD-112] [ETCD-113] Ready is False with HealthCheckFailed, and MembersHealthy False with "+
		"MemberListUnavailable, before there is a cluster Service", func(t *testing.T) {
		e, spec, status, c := probedEtcd(t)
		status.ServiceRef = nil
		prober := &Prober{Client: c, EtcdClient: &probedCluster{healthy: true}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed)
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable)
	})

	t.Run("[ETCD-112] [ETCD-113] Ready is False with HealthCheckFailed when the health check fails", func(t *testing.T) {
		e, spec, status, c := probedEtcd(t)
		prober := &Prober{Client: c, EtcdClient: &probedCluster{healthErr: stderrors.New("no answer")}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err == nil {
			t.Error("got no error, want the error of the health check")
		}
		condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeReady,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed)
		if condition.Message != "no answer" {
			t.Errorf("the message is %q, want the error", condition.Message)
		}
	})

	t.Run("[ETCD-112] [ETCD-113] MembersHealthy is False with MemberListUnavailable when the member list does not "+
		"come", func(t *testing.T) {
		e, spec, status, c := probedEtcd(t, "a")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{listErr: stderrors.New("unable to list etcd members")}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable)

		// A cluster that is ready waits for its member list, and the error is one of the operator.
		prober.EtcdClient = &probedCluster{healthy: true, listErr: stderrors.New("unable to list etcd members")}
		newStatus, err = prober.doReconcile(ctx, e, spec, status)
		if err == nil {
			t.Error("got no error, want the error of the member list")
		}
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable)
	})

	for _, tc := range []struct {
		name    string
		cluster *probedCluster
		reason  string
		message string
	}{
		{
			name:    "[ETCD-112] [ETCD-113] MembersHealthy is False with MemberUnexpected for a listed member that is not run",
			cluster: &probedCluster{healthy: true, members: []etcdclient.Member{member("a"), member("stranger")}},
			reason:  kubernetesimalv1alpha1.EtcdReasonMemberUnexpected,
			message: `"stranger"`,
		},
		{
			name: "[ETCD-112] [ETCD-113] MembersHealthy is False with MemberNotAnswering for a listed member that " +
				"does not answer",
			cluster: &probedCluster{
				healthy: true,
				members: []etcdclient.Member{member("a")},
				silent:  map[string]bool{"https://a:2379": true},
			},
			reason:  kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
			message: `"a"`,
		},
		{
			name:    "[ETCD-112] [ETCD-113] MembersHealthy is False with MemberMissing for a member that is run and not listed",
			cluster: &probedCluster{healthy: true},
			reason:  kubernetesimalv1alpha1.EtcdReasonMemberMissing,
			message: `"a"`,
		},
		{
			name:    "[ETCD-112] [ETCD-113] MembersHealthy is True with MembersHealthy when every member is listed and answers",
			cluster: &probedCluster{healthy: true, members: []etcdclient.Member{member("a")}},
			reason:  kubernetesimalv1alpha1.EtcdReasonMembersHealthy,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, spec, status, c := probedEtcd(t, "a")
			prober := &Prober{Client: c, EtcdClient: tc.cluster}
			newStatus, err := prober.doReconcile(ctx, e, spec, status)
			if err != nil {
				t.Fatal(err)
			}
			expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionTrue,
				kubernetesimalv1alpha1.EtcdReasonHealthCheckSucceeded)
			want := metav1.ConditionFalse
			if tc.message == "" {
				want = metav1.ConditionTrue
			}
			condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy, want,
				tc.reason)
			if tc.message != "" && !strings.Contains(condition.Message, tc.message) {
				t.Errorf("the message is %q, want one that names %s", condition.Message, tc.message)
			}
		})
	}
}

func TestProberRecordsThatTheClusterBecameReady(t *testing.T) {
	ctx := context.Background()
	e, spec, status, c := probedEtcd(t, "a")
	cluster := &probedCluster{members: []etcdclient.Member{member("a")}}
	prober := &Prober{Client: c, EtcdClient: cluster}

	t.Run("[ETCD-114] becameReady is absent while Ready has never been True", func(t *testing.T) {
		notReady, err := prober.doReconcile(ctx, e, spec, status.DeepCopy())
		if err != nil {
			t.Fatal(err)
		}
		if notReady.Initialization != nil || notReady.HasBecomeReady() {
			t.Errorf("initialization is %+v, want none", notReady.Initialization)
		}
	})

	cluster.healthy = true
	ready, err := prober.doReconcile(ctx, e, spec, status.DeepCopy())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("[ETCD-114] becameReady is true once Ready is True", func(t *testing.T) {
		if ready.Initialization == nil || ready.Initialization.BecameReady == nil || !*ready.Initialization.BecameReady {
			t.Errorf("initialization is %+v, want becameReady true", ready.Initialization)
		}
	})

	t.Run("[ETCD-114] becameReady stays true when Ready becomes False again", func(t *testing.T) {
		cluster.healthy = false
		notReady, err := prober.doReconcile(ctx, e, spec, ready.DeepCopy())
		if err != nil {
			t.Fatal(err)
		}
		if notReady.IsReady() || !notReady.HasBecomeReady() {
			t.Errorf("ready %v, became ready %v, want false and true", notReady.IsReady(), notReady.HasBecomeReady())
		}
		cluster.healthErr = stderrors.New("no answer")
		failed, _ := prober.doReconcile(ctx, e, spec, notReady.DeepCopy())
		if !failed.HasBecomeReady() {
			t.Error("a failed health check cleared becameReady")
		}
	})

	t.Run("[ETCD-114] becameReady stays true while the Etcd object is being deleted", func(t *testing.T) {
		deleting := e.DeepCopy()
		now := metav1.Now()
		deleting.DeletionTimestamp = &now
		newStatus, err := prober.doReconcile(ctx, deleting, spec, ready.DeepCopy())
		if err != nil {
			t.Fatal(err)
		}
		if !newStatus.HasBecomeReady() {
			t.Error("becameReady was cleared during the deletion")
		}
		// The prober wrote becameReady before the deletion, and the reconciler's write of the phase keeps it.
		deleting.Status = *ready.DeepCopy()
		reconciler := &Reconciler{Client: fakeEtcdClient(t, deleting)}
		if err := reconciler.updateStatus(ctx, deleting, newStatus.DeepCopy()); err != nil {
			t.Fatal(err)
		}
		var stored kubernetesimalv1alpha1.Etcd
		if err := reconciler.Get(ctx, client.ObjectKeyFromObject(deleting), &stored); err != nil {
			t.Fatal(err)
		}
		if !stored.Status.HasBecomeReady() || stored.Status.Phase != kubernetesimalv1alpha1.EtcdPhaseDeleting {
			t.Errorf("the stored status is %+v, want the phase Deleting and becameReady true", stored.Status)
		}
	})
}

// fakeEtcdClient returns a client that serves an Etcd object and its status.
func fakeEtcdClient(t *testing.T, e *kubernetesimalv1alpha1.Etcd) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubernetesimalv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	stored := e.DeepCopy()
	if !stored.DeletionTimestamp.IsZero() {
		stored.Finalizers = append(stored.Finalizers, "test.kubernetesimal.kkohtaka.org/hold")
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(stored).
		WithStatusSubresource(&kubernetesimalv1alpha1.Etcd{}).Build()
}

func TestProberIgnoresChangesOfTheStatus(t *testing.T) {
	triggers := probeTriggers()
	old := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Name: "etcd", Generation: 1}}

	statusChanged := old.DeepCopy()
	statusChanged.Status.Phase = kubernetesimalv1alpha1.EtcdPhaseRunning
	if triggers.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: statusChanged}) {
		t.Error("a change of the status starts a probe, want it not to")
	}

	specChanged := old.DeepCopy()
	specChanged.Generation = 2
	if !triggers.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: specChanged}) {
		t.Error("a change of the spec does not start a probe, want it to")
	}

	if !triggers.Create(event.CreateEvent{Object: old}) {
		t.Error("a new object does not start a probe, want it to")
	}
}

func TestProberProbesAgainWithoutAStoredProbeTime(t *testing.T) {
	ctx := context.Background()
	e, spec, status, c := probedEtcd(t, "a")
	checks := 0
	cluster := &countingCluster{probedCluster: probedCluster{healthy: true, members: []etcdclient.Member{member("a")}},
		checks: &checks}
	prober := &Prober{Client: c, EtcdClient: cluster}
	ready, err := prober.doReconcile(ctx, e, spec, status)
	if err != nil {
		t.Fatal(err)
	}
	again, err := prober.doReconcile(ctx, e, spec, ready.DeepCopy())
	if err != nil {
		t.Fatal(err)
	}
	if checks != 2 {
		t.Errorf("checked the health %d times, want 2", checks)
	}
	if !apiequality.Semantic.DeepEqual(ready, again) {
		t.Errorf("probing a ready cluster again changed its status from %+v to %+v", ready, again)
	}
}

type countingCluster struct {
	probedCluster
	checks *int
}

func (c *countingCluster) Health(ctx context.Context, address string, tlsConfig *tls.Config) (bool, string, error) {
	*c.checks++
	return c.probedCluster.Health(ctx, address, tlsConfig)
}

func TestPhaseOfACluster(t *testing.T) {
	replicas := int32(1)
	for _, tc := range []struct {
		name   string
		status *kubernetesimalv1alpha1.EtcdStatus
		want   kubernetesimalv1alpha1.EtcdPhase
	}{
		{
			name:   "never ready, members missing",
			status: (&kubernetesimalv1alpha1.EtcdStatus{}).WithReady(testGeneration, false, ""),
			want:   kubernetesimalv1alpha1.EtcdPhaseCreating,
		},
		{
			name: "[ETCD-045] not ready, members missing, after it has become ready",
			status: (&kubernetesimalv1alpha1.EtcdStatus{}).
				WithReady(testGeneration, true, "").
				WithReady(testGeneration, false, ""),
			want: kubernetesimalv1alpha1.EtcdPhaseError,
		},
		{
			name: "[ETCD-045] not ready after it has become ready, by becameReady alone",
			status: &kubernetesimalv1alpha1.EtcdStatus{
				Initialization: &kubernetesimalv1alpha1.EtcdInitializationStatus{BecameReady: ptrTo(true)},
				Conditions: []metav1.Condition{{
					Type: kubernetesimalv1alpha1.EtcdConditionTypeReady, Status: metav1.ConditionFalse,
					Reason: kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed, LastTransitionTime: metav1.Now(),
				}},
			},
			want: kubernetesimalv1alpha1.EtcdPhaseError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &kubernetesimalv1alpha1.Etcd{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd"},
				Spec:       kubernetesimalv1alpha1.EtcdSpec{Replicas: &replicas},
			}
			r := &Reconciler{Client: fakeEtcdClient(t, e)}
			if err := r.updateStatus(context.Background(), e, tc.status); err != nil {
				t.Fatal(err)
			}
			var stored kubernetesimalv1alpha1.Etcd
			if err := r.Get(context.Background(), client.ObjectKeyFromObject(e), &stored); err != nil {
				t.Fatal(err)
			}
			if stored.Status.Phase != tc.want {
				t.Errorf("the phase is %s, want %s", stored.Status.Phase, tc.want)
			}
		})
	}
}

func ptrTo[T any](v T) *T { return &v }
