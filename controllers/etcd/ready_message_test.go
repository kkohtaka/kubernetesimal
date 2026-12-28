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

package etcd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// apiServerFailure is the text of an error of the API server in these tests, which no message may hold.
const apiServerFailure = "the API server failed at resourceVersion 12345"

// certifiedEtcd returns an Etcd object, its spec, and a status that names its cluster Service and the Secrets of its
// authority and its client certificate, and a client that serves them and fails to get the object named failing.
func certifiedEtcd(t *testing.T, failing string) (
	*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdSpec, *kubernetesimalv1alpha1.EtcdStatus, client.Client,
) {
	t.Helper()
	// The certificate of the authority and its key are a pair, so they serve as the client certificate too.
	certificate, key, err := pki.CreateCertificateAuthority("ca", pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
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
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd"},
			Spec: corev1.ServiceSpec{
				ClusterIP: "10.0.0.1",
				Ports:     []corev1.ServicePort{{Name: "etcd", Port: 2379}},
			},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "ca-etcd"},
			Data:       map[string][]byte{corev1.TLSCertKey: certificate},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "api-client-etcd"},
			Data:       map[string][]byte{corev1.TLSCertKey: certificate, corev1.TLSPrivateKeyKey: key},
		},
	).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			if key.Name == failing {
				return apierrors.NewInternalError(errors.New(apiServerFailure))
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	selector := func(name, key string) *corev1.SecretKeySelector {
		return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
	}
	status := &kubernetesimalv1alpha1.EtcdStatus{
		ServiceRef:           &corev1.LocalObjectReference{Name: "etcd"},
		CACertificateRef:     selector("ca-etcd", corev1.TLSCertKey),
		ClientCertificateRef: selector("api-client-etcd", corev1.TLSCertKey),
		ClientPrivateKeyRef:  selector("api-client-etcd", corev1.TLSPrivateKeyKey),
	}
	return e, e.Spec.DeepCopy(), status, c
}

// readyMessageOf probes a cluster and returns the message of its condition Ready, which it checks to be False with
// the reason HealthCheckFailed and a message that is not empty, and the status.
func readyMessageOf(
	t *testing.T,
	prober *Prober,
	e *kubernetesimalv1alpha1.Etcd,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (string, *kubernetesimalv1alpha1.EtcdStatus) {
	t.Helper()
	newStatus, _ := prober.doReconcile(context.Background(), e, spec, status.DeepCopy())
	condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionFalse,
		kubernetesimalv1alpha1.EtcdReasonHealthCheckFailed)
	if condition.Message == "" {
		t.Error("the message is empty, want one that names the cause")
	}
	if strings.Contains(condition.Message, apiServerFailure) || strings.Contains(condition.Message, "PRIVATE KEY") {
		t.Errorf("the message %q holds the error of the API server or a private key", condition.Message)
	}
	return condition.Message, newStatus
}

func TestProberSaysWhyTheClusterIsNotReady(t *testing.T) {
	t.Run("[ETCD-041] a failed health check gives its cause, after the name of the cluster Service", func(t *testing.T) {
		e, spec, status, c := certifiedEtcd(t, "")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		message, _ := readyMessageOf(t, prober, e, spec, status)
		if !strings.Contains(message, "the fake cluster is not healthy") || !strings.Contains(message, "etcd") {
			t.Errorf("the message is %q, want one that names the Service etcd and the cause", message)
		}
	})

	t.Run("[ETCD-041] a second failure for the same cause changes nothing in the status", func(t *testing.T) {
		e, spec, status, c := certifiedEtcd(t, "")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		_, first := readyMessageOf(t, prober, e, spec, status)
		_, second := readyMessageOf(t, prober, e, spec, first)
		if !apiequality.Semantic.DeepEqual(first.Conditions, second.Conditions) {
			t.Errorf("the conditions changed from %+v to %+v", first.Conditions, second.Conditions)
		}
	})

	t.Run("[ETCD-041] a cluster whose certificates are not prepared yet says so", func(t *testing.T) {
		e, spec, status, c := probedEtcd(t)
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		if message, _ := readyMessageOf(t, prober, e, spec, status); !strings.Contains(message, "not prepared") {
			t.Errorf("the message is %q, want one that says that the certificates are not prepared yet", message)
		}
	})

	t.Run("[ETCD-041] a cluster without its Service says so", func(t *testing.T) {
		e, spec, status, c := probedEtcd(t)
		status.ServiceRef = nil
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		if message, _ := readyMessageOf(t, prober, e, spec, status); !strings.Contains(message, "Service") {
			t.Errorf("the message is %q, want one that names the Service", message)
		}
	})

	t.Run("[ETCD-041] an error of the API server while the Service is read is not copied", func(t *testing.T) {
		e, spec, status, c := certifiedEtcd(t, "etcd")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		if message, _ := readyMessageOf(t, prober, e, spec, status); !strings.Contains(message, "Service etcd") {
			t.Errorf("the message is %q, want one that names the Service etcd", message)
		}
	})

	t.Run("[ETCD-041] an error of the API server while a Secret is read is not copied", func(t *testing.T) {
		e, spec, status, c := certifiedEtcd(t, "api-client-etcd")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		if message, _ := readyMessageOf(t, prober, e, spec, status); !strings.Contains(message, "client certificate") {
			t.Errorf("the message is %q, want one that names the client certificate", message)
		}
	})

	t.Run("[ETCD-041] lastTransitionTime changes only when the status of the condition changes", func(t *testing.T) {
		e, spec, status, c := certifiedEtcd(t, "")
		prober := &Prober{Client: c, EtcdClient: &probedCluster{}}
		_, failed := readyMessageOf(t, prober, e, spec, status)
		earlier := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
		meta.FindStatusCondition(failed.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeReady).
			LastTransitionTime = earlier

		// Another cause: the certificates are not readable any more.
		other := failed.DeepCopy()
		other.ClientCertificateRef = nil
		_, otherCause := readyMessageOf(t, prober, e, spec, other)
		condition := meta.FindStatusCondition(otherCause.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeReady)
		if !condition.LastTransitionTime.Equal(&earlier) {
			t.Errorf("lastTransitionTime changed from %v to %v with the cause alone", earlier,
				condition.LastTransitionTime)
		}

		prober.EtcdClient = &probedCluster{healthy: true}
		ready, _ := prober.doReconcile(context.Background(), e, spec, failed.DeepCopy())
		condition = expectCondition(t, ready, kubernetesimalv1alpha1.EtcdConditionTypeReady, metav1.ConditionTrue,
			kubernetesimalv1alpha1.EtcdReasonHealthCheckSucceeded)
		if condition.LastTransitionTime.Equal(&earlier) {
			t.Error("lastTransitionTime did not change when the condition became True")
		}
		if condition.Message != "" {
			t.Errorf("the message of a ready cluster is %q, want none", condition.Message)
		}
	})
}
