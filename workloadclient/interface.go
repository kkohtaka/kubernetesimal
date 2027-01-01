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

// Package workloadclient is how the operator writes into the workload cluster of a control plane. The controllers use
// the interface, so that tests can replace the workload cluster.
package workloadclient

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Interface gives the operator clients of workload clusters.
type Interface interface {
	// Client returns a client of the workload cluster that the administrator's kubeconfig under the key "value" of a
	// Secret reaches, with the credentials of that kubeconfig. It makes no request to the workload cluster.
	Client(kubeconfig *corev1.Secret) (client.Client, error)
	// Forget drops what is kept for the Secret of a namespace and a name, once its control plane is gone. It makes no
	// request to the workload cluster.
	Forget(secret types.NamespacedName)
	// Objects returns what a rewrite of every object of the workload cluster needs (CP-221), reached with the
	// kubeconfig of the Secret as Client reaches it. It makes no request to the workload cluster.
	Objects(kubeconfig *corev1.Secret) (Objects, error)
}
