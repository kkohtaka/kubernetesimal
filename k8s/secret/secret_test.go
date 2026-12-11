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

package k8s

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGetValueFromSecretKeySelector(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "secret"},
		Data:       map[string][]byte{"key": []byte("value"), "empty": {}},
	}).Build()
	selector := func(name, key string) *corev1.SecretKeySelector {
		return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
	}

	for _, tc := range []struct {
		name         string
		selector     *corev1.SecretKeySelector
		want         string
		wantNotFound bool
	}{
		{name: "the key exists", selector: selector("secret", "key"), want: "value"},
		{name: "the key exists with an empty value", selector: selector("secret", "empty"), want: ""},
		// ETCD-026: a key that the Secret does not have yet is waited for like a Secret that does not exist yet, so
		// the error is one that the callers take as "not found".
		{name: "the key does not exist", selector: selector("secret", "other"), wantNotFound: true},
		{name: "the Secret does not exist", selector: selector("other", "key"), wantNotFound: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetValueFromSecretKeySelector(context.Background(), c, "test", tc.selector)
			if tc.wantNotFound {
				if !apierrors.IsNotFound(err) {
					t.Fatalf("got the value %q and the error %v, want an error that is not found", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestKeyNotFoundErrorNamesTheSecretAndTheKey(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "secret"},
	}).Build()

	_, err := GetValueFromSecretKeySelector(context.Background(), c, "test", &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "secret"}, Key: "password",
	})
	if err == nil {
		t.Fatal("got no error")
	}
	if want := `the Secret test/secret has no key "password"`; err.Error() != want {
		t.Errorf("got the error %q, want %q", err, want)
	}
}
