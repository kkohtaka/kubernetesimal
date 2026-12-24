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

package workloadclient

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const kubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: workload
  cluster:
    server: https://cp-apiserver.default.svc:6443
contexts:
- name: admin@workload
  context:
    cluster: workload
    user: admin
current-context: admin@workload
users:
- name: admin
  user:
    token: not-a-real-token
`

func secret(resourceVersion string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cp-kubeconfig", ResourceVersion: resourceVersion},
		Data:       data,
	}
}

func TestClientIsKeptUntilTheSecretChanges(t *testing.T) {
	cache := New()
	first, err := cache.Client(secret("1", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	again, err := cache.Client(secret("1", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Error("a second client was built for a Secret that did not change")
	}
	renewed, err := cache.Client(secret("2", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	if renewed == first {
		t.Error("the client of a Secret that changed was kept")
	}
	cache.Forget(types.NamespacedName{Namespace: "default", Name: "cp-kubeconfig"})
	if _, ok := cache.clients[types.NamespacedName{Namespace: "default", Name: "cp-kubeconfig"}]; ok {
		t.Error("the client of a forgotten Secret was kept")
	}
}

func TestClientOfASecretWithoutAKubeconfig(t *testing.T) {
	for name, data := range map[string]map[string][]byte{
		"no key":           {},
		"not a kubeconfig": {kubeconfigKey: []byte("clusters: [")},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New().Client(secret("1", data)); err == nil {
				t.Error("a client was built")
			}
		})
	}
}
