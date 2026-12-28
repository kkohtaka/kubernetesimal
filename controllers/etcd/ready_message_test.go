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
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	nethttp "net/http"
	"net/http/httptest"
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
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/net/failure"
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

// updateObject changes an object that a fake client serves.
func updateObject[T client.Object](t *testing.T, c client.Client, obj T, name string, change func(T)) {
	t.Helper()
	ctx := context.Background()
	if err := c.Get(ctx, client.ObjectKey{Namespace: "default", Name: name}, obj); err != nil {
		t.Fatal(err)
	}
	change(obj)
	if err := c.Update(ctx, obj); err != nil {
		t.Fatal(err)
	}
}

func TestProberSaysWhyTheClusterIsNotReadyOnEveryPath(t *testing.T) {
	_, otherKey, err := pki.CreateCertificateAuthority("other", pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		failing string
		change  func(*testing.T, client.Client, *kubernetesimalv1alpha1.EtcdStatus)
		want    []string
	}{
		{
			name: "a Service without a port named etcd",
			change: func(t *testing.T, c client.Client, _ *kubernetesimalv1alpha1.EtcdStatus) {
				updateObject(t, c, &corev1.Service{}, "etcd", func(s *corev1.Service) {
					s.Spec.Ports[0].Name = "other"
				})
			},
			want: []string{"Service etcd", "no port named etcd"},
		},
		{
			name:    "a CA certificate that cannot be read",
			failing: "ca-etcd",
			want:    []string{"CA certificate", "cannot be read"},
		},
		{
			name: "a CA certificate that does not load",
			change: func(t *testing.T, c client.Client, _ *kubernetesimalv1alpha1.EtcdStatus) {
				updateObject(t, c, &corev1.Secret{}, "ca-etcd", func(s *corev1.Secret) {
					s.Data[corev1.TLSCertKey] = []byte("not a certificate")
				})
			},
			want: []string{"CA certificate", "cannot be loaded"},
		},
		{
			name: "a client certificate that is not prepared yet",
			change: func(_ *testing.T, _ client.Client, status *kubernetesimalv1alpha1.EtcdStatus) {
				status.ClientCertificateRef = nil
			},
			want: []string{"client certificate", "not prepared yet"},
		},
		{
			name:    "a client certificate that cannot be read",
			failing: "api-client-etcd",
			want:    []string{"client certificate", "cannot be read"},
		},
		{
			name: "a client private key that is not prepared yet",
			change: func(_ *testing.T, _ client.Client, status *kubernetesimalv1alpha1.EtcdStatus) {
				status.ClientPrivateKeyRef = nil
			},
			want: []string{"private key", "not prepared yet"},
		},
		{
			name:    "a client private key that cannot be read",
			failing: "key-etcd",
			change: func(_ *testing.T, _ client.Client, status *kubernetesimalv1alpha1.EtcdStatus) {
				status.ClientPrivateKeyRef.Name = "key-etcd"
			},
			want: []string{"private key", "cannot be read"},
		},
		{
			name: "a client certificate and a private key that are not a pair",
			change: func(t *testing.T, c client.Client, _ *kubernetesimalv1alpha1.EtcdStatus) {
				updateObject(t, c, &corev1.Secret{}, "api-client-etcd", func(s *corev1.Secret) {
					s.Data[corev1.TLSPrivateKeyKey] = otherKey
				})
			},
			want: []string{"client certificate", "private key", "cannot be loaded"},
		},
		{
			name: "a Service whose address makes no URL",
			change: func(t *testing.T, c client.Client, _ *kubernetesimalv1alpha1.EtcdStatus) {
				updateObject(t, c, &corev1.Service{}, "etcd", func(s *corev1.Service) {
					s.Spec.ClusterIP = "not an address"
				})
			},
			// The message is the error of the client, which holds the address of the Service alone.
			want: []string{"not an address:2379"},
		},
	} {
		t.Run("[ETCD-041] "+tc.name+" is named, the same way at every check", func(t *testing.T) {
			e, spec, status, c := certifiedEtcd(t, tc.failing)
			if tc.change != nil {
				tc.change(t, c, status)
			}
			prober := &Prober{Client: c, EtcdClient: etcdclient.New()}
			message, first := readyMessageOf(t, prober, e, spec, status)
			for _, want := range tc.want {
				if !strings.Contains(message, want) {
					t.Errorf("the message is %q, want one that holds %q", message, want)
				}
			}
			if strings.Contains(message, "unable to") {
				t.Errorf("the message %q holds the text of an error", message)
			}
			if _, second := readyMessageOf(t, prober, e, spec, first); !apiequality.Semantic.DeepEqual(
				first.Conditions, second.Conditions) {
				t.Errorf("the conditions changed from %+v to %+v", first.Conditions, second.Conditions)
			}
		})
	}

	t.Run("[ETCD-041] an error that names no step of the certificates still names the certificates", func(t *testing.T) {
		if got := whyNoClusterTLSConfig(errors.New("something else")); !strings.Contains(got, "certificates") {
			t.Errorf("the message is %q, want one that names the certificates", got)
		}
	})
}

// serveClusterAt points the cluster Service of a fake client at a local address.
func serveClusterAt(t *testing.T, c client.Client, address string) {
	t.Helper()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	updateObject(t, c, &corev1.Service{}, "etcd", func(s *corev1.Service) {
		s.Spec.ClusterIP = host
		if _, err := fmt.Sscan(port, &s.Spec.Ports[0].Port); err != nil {
			t.Fatal(err)
		}
	})
}

// clusterServingCertificate returns a serving certificate for the cluster Service, signed by the authority of the
// cluster that a fake client serves.
func clusterServingCertificate(t *testing.T, c client.Client) tls.Certificate {
	t.Helper()
	var secret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "api-client-etcd"},
		&secret); err != nil {
		t.Fatal(err)
	}
	return servingCertificate(t, secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
}

// servingCertificate returns a serving certificate for the cluster Service, signed by an authority in PEM.
func servingCertificate(t *testing.T, caCertificate, caKey []byte) tls.Certificate {
	t.Helper()
	pair, err := tls.X509KeyPair(caCertificate, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	certificate, key, err := pki.IssueServerCertificate("etcd", []string{"etcd.default.svc"}, nil, ca,
		pair.PrivateKey.(*rsa.PrivateKey), pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	serving, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		t.Fatal(err)
	}
	return serving
}

func TestProberSaysTheCauseOfARealHealthCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		serve func(*testing.T, client.Client) string
		want  string
	}{
		{
			name: "a refused connection",
			serve: func(t *testing.T, _ client.Client) string {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				address := listener.Addr().String()
				_ = listener.Close()
				return address
			},
			want: failure.Refused,
		},
		{
			name: "a cluster that does not answer",
			serve: func(t *testing.T, _ client.Client) string {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				go func() {
					for {
						conn, err := listener.Accept()
						if err != nil {
							return
						}
						t.Cleanup(func() { _ = conn.Close() })
					}
				}()
				return listener.Addr().String()
			},
			want: failure.NoAnswerInTime,
		},
		{
			// The certificate of httptest is valid for other names than that of the cluster Service.
			name: "a certificate for another name",
			serve: func(t *testing.T, _ client.Client) string {
				server := httptest.NewTLSServer(nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {}))
				t.Cleanup(server.Close)
				return server.Listener.Addr().String()
			},
			want: failure.WrongName,
		},
		{
			name: "a certificate of another authority",
			serve: func(t *testing.T, _ client.Client) string {
				caCertificate, caKey, err := pki.CreateCertificateAuthority("other", pki.WithKeySize(1024))
				if err != nil {
					t.Fatal(err)
				}
				server := httptest.NewUnstartedServer(nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {}))
				server.TLS = &tls.Config{Certificates: []tls.Certificate{servingCertificate(t, caCertificate, caKey)}}
				server.StartTLS()
				t.Cleanup(server.Close)
				return server.Listener.Addr().String()
			},
			want: failure.UnknownAuthority,
		},
		{
			name: "a cluster without a leader",
			serve: func(t *testing.T, c client.Client) string {
				server := httptest.NewUnstartedServer(nethttp.HandlerFunc(
					func(w nethttp.ResponseWriter, _ *nethttp.Request) {
						w.WriteHeader(nethttp.StatusServiceUnavailable)
						_, _ = w.Write([]byte(`{"health":"false","reason":"RAFT NO LEADER"}`))
					}))
				server.TLS = &tls.Config{Certificates: []tls.Certificate{clusterServingCertificate(t, c)}}
				server.StartTLS()
				t.Cleanup(server.Close)
				return server.Listener.Addr().String()
			},
			want: "no leader",
		},
	} {
		t.Run("[ETCD-041] "+tc.name+" is named, the same way at every check", func(t *testing.T) {
			e, spec, status, c := certifiedEtcd(t, "")
			serveClusterAt(t, c, tc.serve(t, c))
			prober := &Prober{Client: c, EtcdClient: etcdclient.New()}
			message, first := readyMessageOf(t, prober, e, spec, status)
			if !strings.Contains(message, tc.want) || !strings.Contains(message, "Service etcd") {
				t.Errorf("the message is %q, want one that names the Service etcd and holds %q", message, tc.want)
			}
			if _, second := readyMessageOf(t, prober, e, spec, first); !apiequality.Semantic.DeepEqual(
				first.Conditions, second.Conditions) {
				t.Errorf("the conditions changed from %+v to %+v", first.Conditions, second.Conditions)
			}
		})
	}
}
