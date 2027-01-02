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
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// newEtcdAuthority returns the Secret of an authority of an Etcd object named etcd, as the etcd controller keeps it.
func newEtcdAuthority(t *testing.T) *corev1.Secret {
	t.Helper()
	certificate, key, err := pki.CreateCertificateAuthority("etcd", pki.WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "ca-etcd"},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{corev1.TLSCertKey: certificate, corev1.TLSPrivateKeyKey: key},
	}
}

// newReadyEtcd returns an Etcd object named etcd that is ready and names its Service and its authority.
func newReadyEtcd() *kubernetesimalv1alpha1.Etcd {
	e := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd"}}
	e.Status.ServiceRef = &corev1.LocalObjectReference{Name: "etcd"}
	e.Status.CACertificateRef = &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "ca-etcd"}, Key: corev1.TLSCertKey,
	}
	e.Status.CAPrivateKeyRef = &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "ca-etcd"}, Key: corev1.TLSPrivateKeyKey,
	}
	e.Status.WithReady(0, true, "").DeepCopyInto(&e.Status)
	return e
}

// available returns the condition Available of the ControlPlane object cp.
func available(t *testing.T, c client.Client) *metav1.Condition {
	t.Helper()
	var cp kubernetesimalv1alpha1.ControlPlane
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "cp"}, &cp); err != nil {
		t.Fatal(err)
	}
	return meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
}

func TestReconcileIssuesTheEtcdClientCertificate(t *testing.T) {
	r := newReconciler(t, interceptor.Funcs{}, newControlPlaneWithEndpoint(), newReadyEtcd(), newEtcdAuthority(t))
	if result, err := reconcileAfterCheck(t, r); err != nil || result != (ctrl.Result{RequeueAfter: observeInterval}) {
		t.Fatalf("the reconciliation returned %v, %v", result, err)
	}
	if names := secretNames(t, r.Client); !slices.Contains(names, "cp"+etcdClientSuffix) {
		t.Errorf("the Secrets are %v, without the etcd client certificate", names)
	}
	if condition := available(t, r.Client); condition == nil ||
		condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady {
		t.Errorf("the condition Available is %v, want the reason APIServerNotReady", condition)
	}
}

func TestReconcileWaitsForTheEtcdObject(t *testing.T) {
	for name, tc := range map[string]struct {
		etcd    func() *kubernetesimalv1alpha1.Etcd
		message string
	}{
		"missing": {func() *kubernetesimalv1alpha1.Etcd { return nil }, "does not exist"},
		"not ready": {func() *kubernetesimalv1alpha1.Etcd {
			e := newReadyEtcd()
			e.Status.WithReady(0, false, "").DeepCopyInto(&e.Status)
			return e
		}, "is not ready"},
		"without a Service": {func() *kubernetesimalv1alpha1.Etcd {
			e := newReadyEtcd()
			e.Status.ServiceRef = nil
			return e
		}, "does not name"},
		"without the certificate of its authority": {func() *kubernetesimalv1alpha1.Etcd {
			e := newReadyEtcd()
			e.Status.CACertificateRef = nil
			return e
		}, "does not name"},
		"without the key of its authority": {func() *kubernetesimalv1alpha1.Etcd {
			e := newReadyEtcd()
			e.Status.CAPrivateKeyRef = nil
			return e
		}, "does not name"},
	} {
		t.Run(name, func(t *testing.T) {
			objs := []client.Object{newControlPlane(), newEtcdAuthority(t)}
			if e := tc.etcd(); e != nil {
				objs = append(objs, e)
			}
			r := newReconciler(t, interceptor.Funcs{}, objs...)
			if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
				t.Fatalf("the reconciliation returned %v, %v, want a requeue", result, err)
			}
			if names := secretNames(t, r.Client); slices.Contains(names, "cp"+etcdClientSuffix) {
				t.Error("the etcd client certificate was issued")
			}
			condition := available(t, r.Client)
			if condition == nil || condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd ||
				condition.Status != metav1.ConditionFalse || !strings.Contains(condition.Message, tc.message) {
				t.Errorf("the condition Available is %v, want WaitingForEtcd with %q", condition, tc.message)
			}
		})
	}
}

func TestReconcileLeavesTheEtcdClusterToAnOlderControlPlane(t *testing.T) {
	now := time.Now()
	older := newControlPlane()
	older.Name, older.UID = "older", "uid-older"
	older.CreationTimestamp = metav1.NewTime(now.Add(-time.Hour))
	cp := newControlPlane()
	cp.CreationTimestamp = metav1.NewTime(now)
	r := newReconciler(t, interceptor.Funcs{}, cp, older, newReadyEtcd(), newEtcdAuthority(t))
	if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
		t.Fatalf("the reconciliation returned %v, %v, want a requeue", result, err)
	}
	condition := available(t, r.Client)
	if condition == nil || condition.Reason != kubernetesimalv1alpha1.ControlPlaneReasonEtcdInUse ||
		!strings.Contains(condition.Message, "older") {
		t.Errorf("the condition Available is %v, want EtcdInUse naming older", condition)
	}
}

func TestComesBefore(t *testing.T) {
	at := func(name string, created time.Time) client.Object {
		return &kubernetesimalv1alpha1.ControlPlane{
			ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(created)},
		}
	}
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		a, b client.Object
		want bool
	}{
		{at("b", now), at("a", now.Add(time.Second)), true},
		{at("a", now.Add(time.Second)), at("b", now), false},
		{at("a", now), at("b", now), true},
		{at("b", now), at("a", now), false},
	} {
		if got := comesBefore(tc.a, tc.b); got != tc.want {
			t.Errorf("comesBefore(%s at %v, %s at %v) is %v", tc.a.GetName(), tc.a.GetCreationTimestamp(),
				tc.b.GetName(), tc.b.GetCreationTimestamp(), got)
		}
	}
}

func TestReconcileFailsOnTheEtcdObject(t *testing.T) {
	for name, funcs := range map[string]interceptor.Funcs{
		"listing the control planes": {
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return errInjected
			},
		},
		"getting the Etcd object": {
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
				opts ...client.GetOption,
			) error {
				if _, ok := obj.(*kubernetesimalv1alpha1.Etcd); ok {
					return errInjected
				}
				return c.Get(ctx, key, obj, opts...)
			},
		},
		"getting the authority": {
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
				opts ...client.GetOption,
			) error {
				if key.Name == "ca-etcd" {
					return errInjected
				}
				return c.Get(ctx, key, obj, opts...)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReconciler(t, funcs, newControlPlane(), newReadyEtcd(), newEtcdAuthority(t))
			if _, err := reconcile(t, r); !stderrors.Is(err, errInjected) {
				t.Errorf("the reconciliation returned %v, want the error of the API server", err)
			}
		})
	}
}

func TestReconcileFailsOnAnEtcdAuthorityThatCannotBeUsed(t *testing.T) {
	for name, change := range map[string]func(*corev1.Secret){
		"without the certificate": func(s *corev1.Secret) { delete(s.Data, corev1.TLSCertKey) },
		"without the key":         func(s *corev1.Secret) { delete(s.Data, corev1.TLSPrivateKeyKey) },
		"garbage":                 func(s *corev1.Secret) { s.Data[corev1.TLSCertKey] = []byte("garbage") },
		"not RSA":                 func(s *corev1.Secret) { s.Data = ecdsaAuthority(t) },
	} {
		t.Run(name, func(t *testing.T) {
			authority := newEtcdAuthority(t)
			change(authority)
			r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), newReadyEtcd(), authority)
			if _, err := reconcile(t, r); err == nil {
				t.Error("the reconciliation succeeded with an etcd authority that cannot be used")
			}
			if names := secretNames(t, r.Client); slices.Contains(names, "cp"+etcdClientSuffix) {
				t.Error("the etcd client certificate was issued")
			}
		})
	}
}

func TestReconcileWaitsForAnEtcdClientSecretThatIsNotOwned(t *testing.T) {
	theirs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp" + etcdClientSuffix}}
	r := newReconciler(t, interceptor.Funcs{}, newControlPlane(), newReadyEtcd(), newEtcdAuthority(t), theirs)
	if result, err := reconcile(t, r); err != nil || result.RequeueAfter != waitDelay {
		t.Errorf("the reconciliation returned %v, %v, want a requeue after %v", result, err, waitDelay)
	}
}

func TestMappingToControlPlanes(t *testing.T) {
	other := newControlPlane()
	other.Name, other.UID = "other", "uid-other"
	elsewhere := newControlPlane()
	elsewhere.Name, elsewhere.UID, elsewhere.Spec.EtcdRef.Name = "elsewhere", "uid-elsewhere", "another"
	cp := newControlPlane()
	r := newReconciler(t, interceptor.Funcs{}, cp, other, elsewhere)
	ctx := context.Background()

	names := func(requests []ctrl.Request) []string {
		var names []string
		for _, request := range requests {
			names = append(names, request.Name)
		}
		slices.Sort(names)
		return names
	}
	if got := names(r.controlPlanesOfEtcd(ctx, newReadyEtcd())); !slices.Equal(got, []string{"cp", "other"}) {
		t.Errorf("the Etcd object maps to %v", got)
	}
	if got := names(r.controlPlanesOfSameEtcd(ctx, cp)); !slices.Equal(got, []string{"other"}) {
		t.Errorf("the ControlPlane object maps to %v", got)
	}
	if got := r.controlPlanesOfSameEtcd(ctx, newReadyEtcd()); len(got) != 0 {
		t.Errorf("an object that is not a ControlPlane object maps to %v", got)
	}

	failing := newReconciler(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errInjected
		},
	}, cp)
	if got := failing.controlPlanesOfEtcd(ctx, newReadyEtcd()); len(got) != 0 {
		t.Errorf("a failed list maps to %v", got)
	}
}
