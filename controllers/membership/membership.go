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
// It also holds the label that says from which template an EtcdNode was built, which the EtcdNodeDeployment
// controller sets and the EtcdNode controller reads (ETCD-241).
package membership

import (
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TemplateHashLabel is the key of the label that the EtcdNodeDeployment controller adds to each EtcdNodeSet and to
// the template of its EtcdNodes. Its value is the hash of the template, which also makes the name of the EtcdNodeSet
// unique.
const TemplateHashLabel = "etcd-node-template-hash"

// EqualIgnoreHash reports whether two templates of EtcdNodes are the same, apart from the label TemplateHashLabel.
func EqualIgnoreHash(template1, template2 *kubernetesimalv1alpha1.EtcdNodeTemplateSpec) bool {
	t1Copy := template1.DeepCopy()
	t2Copy := template2.DeepCopy()
	delete(t1Copy.Labels, TemplateHashLabel)
	delete(t2Copy.Labels, TemplateHashLabel)
	return apiequality.Semantic.DeepEqual(t1Copy, t2Copy)
}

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
