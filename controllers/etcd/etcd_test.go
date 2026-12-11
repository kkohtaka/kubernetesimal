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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/pki"
)

func TestGetEtcdTLSConfigReportsAClientPrivateKeyThatIsNotPreparedYet(t *testing.T) {
	const namespace = "default"

	caCertificate, _, err := pki.CreateCACertificateAndPrivateKey("ca", pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	// The private key is checked before the certificate is loaded, so the certificate need not be one.
	clientCertificate := []byte("a client certificate")

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "ca"},
			Data:       map[string][]byte{corev1.TLSCertKey: caCertificate},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "client"},
			Data:       map[string][]byte{corev1.TLSCertKey: clientCertificate},
		},
	).Build()

	obj := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"}}
	status := &kubernetesimalv1alpha1.EtcdStatus{
		CACertificateRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "ca"},
			Key:                  corev1.TLSCertKey,
		},
		ClientCertificateRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "client"},
			Key:                  corev1.TLSCertKey,
		},
	}

	tlsConfig, err := getEtcdTLSConfig(context.Background(), c, obj, status, "etcd.default.svc")
	if err == nil || !strings.Contains(err.Error(), "client private key") {
		t.Errorf("got the error %v, want one that says that the client private key is not prepared yet", err)
	}
	if tlsConfig != nil {
		t.Errorf("got a TLS configuration without a client private key")
	}
}

// TestGetEtcdTLSConfigSkipsAMissingKey pins that a Secret that exists without the key that a reference names skips
// the probe, as a Secret that does not exist does, instead of failing on an empty value (issue #389).
func TestGetEtcdTLSConfigSkipsAMissingKey(t *testing.T) {
	const namespace = "default"

	caCertificate, _, err := pki.CreateCACertificateAndPrivateKey("ca", pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	selector := func(name, key string) *corev1.SecretKeySelector {
		return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
	}
	status := &kubernetesimalv1alpha1.EtcdStatus{
		CACertificateRef:     selector("ca", corev1.TLSCertKey),
		ClientCertificateRef: selector("client", corev1.TLSCertKey),
		ClientPrivateKeyRef:  selector("client", corev1.TLSPrivateKeyKey),
	}
	obj := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"}}

	for _, tc := range []struct {
		name       string
		ca, client map[string][]byte
	}{
		{name: "no key of the CA certificate", ca: map[string][]byte{}},
		{name: "no key of the client certificate", client: map[string][]byte{corev1.TLSPrivateKeyKey: []byte("key")}},
		{name: "no key of the client private key", client: map[string][]byte{corev1.TLSCertKey: []byte("certificate")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ca := tc.ca
			if ca == nil {
				ca = map[string][]byte{corev1.TLSCertKey: caCertificate}
			}
			scheme := runtime.NewScheme()
			if err := clientgoscheme.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "ca"}, Data: ca},
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "client"}, Data: tc.client},
			).Build()

			tlsConfig, err := getEtcdTLSConfig(context.Background(), c, obj, status, "etcd.default.svc")
			if err != nil || tlsConfig != nil {
				t.Errorf("got the TLS configuration %v and the error %v, want neither, so that the probe is skipped",
					tlsConfig, err)
			}
		})
	}
}
