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

// Package membership holds the labels that tie an EtcdNode to the Etcd object that it is a member of. The EtcdNode
// is owned by an EtcdNodeSet, two levels below the Etcd object, so its owner references do not say which one it is.
package membership

import (
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The labels that the members of an Etcd object have.
const (
	partOfLabel    = "app.kubernetes.io/part-of"
	managedByLabel = "app.kubernetes.io/managed-by"
	managedByValue = "etcd.kubernetesimal.kkohtaka.org"
)

// Labels returns the labels that the members of the Etcd object of a name have.
func Labels(etcdName string) map[string]string {
	return map[string]string{
		partOfLabel:    etcdName,
		managedByLabel: managedByValue,
	}
}

// EtcdName returns the name of the Etcd object that an object is a member of, from its labels. The Etcd object is in
// the namespace of the object. It returns false when the labels do not name one.
func EtcdName(obj client.Object) (string, bool) {
	labels := obj.GetLabels()
	name := labels[partOfLabel]
	if name == "" || labels[managedByLabel] != managedByValue {
		return "", false
	}
	return name, true
}
