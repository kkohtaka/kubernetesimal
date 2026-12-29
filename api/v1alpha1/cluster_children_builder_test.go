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

package v1alpha1_test

import (
	"encoding/json"

	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/cluster"
)

// This file hands the test of CLUSTER-011 in cluster_children_schema_test.go the functions with which the controller
// of Cluster objects builds the children of a Cluster object. It is in the package v1alpha1_test because the controller
// imports the package v1alpha1.

func init() {
	v1alpha1.SetClusterChildrenBuilder(childrenOfTheController)
}

// childrenOfTheController returns the children that the controller creates for a Cluster object of the given name,
// namespace, and spec, as the objects that it sends to the API server.
func childrenOfTheController(namespace, name string, spec map[string]any) []*unstructured.Unstructured {
	scheme := runtime.NewScheme()
	ExpectWithOffset(2, v1alpha1.AddToScheme(scheme)).To(Succeed())

	c := &v1alpha1.Cluster{}
	c.Namespace, c.Name = namespace, name
	data, err := json.Marshal(spec)
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	ExpectWithOffset(2, json.Unmarshal(data, &c.Spec)).To(Succeed())

	var children []*unstructured.Unstructured
	for _, child := range cluster.Children(c) {
		gvk, err := apiutil.GVKForObject(child, scheme)
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(child)
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		object := &unstructured.Unstructured{Object: content}
		object.SetGroupVersionKind(gvk)
		children = append(children, object)
	}
	return children
}
