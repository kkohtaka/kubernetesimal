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

package generate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// The files of a scenario, in the directory of the scenario.
const (
	// managementFile holds every object of the namespace of the scenario in the management cluster, but events.
	managementFile = "management.yaml"
	// workloadFile holds the Node objects and the Pods of kube-system of the workload cluster: what the kubelets and
	// the controllers of a workload cluster write, and the operator only reads. What the operator writes there, it
	// writes again when it starts.
	workloadFile = "workload.yaml"
	// writtenFile holds the objects of the workload cluster that the operator wrote: every object whose
	// metadata.managedFields has an entry of a field manager of the operator, such as the add-ons and the objects
	// for joining nodes of the control plane (CP-191).
	writtenFile = "written.yaml"
	// operatorFieldManagerPrefix begins the names of the field managers of the operator.
	operatorFieldManagerPrefix = "kubernetesimal-"
)

// write writes the stored objects of a scenario into a directory of its name under outDirectory.
func write(ctx context.Context, namespace string) {
	_, file, _, ok := runtime.Caller(0)
	Expect(ok).To(BeTrue())
	dir := filepath.Join(filepath.Dir(file), outDirectory, namespace)
	Expect(os.MkdirAll(dir, 0o750)).To(Succeed())

	management := namespacedObjects(ctx, harness.TestEnv.Config, namespace)
	Expect(os.WriteFile(filepath.Join(dir, managementFile), documents(management), 0o600)).To(Succeed())

	workload := dynamic.NewForConfigOrDie(harness.WorkloadClusters.Config())
	nodes, err := workload.Resource(schema.GroupVersionResource{Version: "v1", Resource: "nodes"}).
		List(ctx, metav1.ListOptions{})
	Expect(err).NotTo(HaveOccurred())
	pods, err := workload.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).
		Namespace("kube-system").List(ctx, metav1.ListOptions{})
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(filepath.Join(dir, workloadFile), documents(append(nodes.Items, pods.Items...)), 0o600)).
		To(Succeed())

	written := writtenObjects(ctx, harness.WorkloadClusters.Config())
	Expect(os.WriteFile(filepath.Join(dir, writtenFile), documents(written), 0o600)).To(Succeed())
}

// writtenObjects returns every object of an API server, of every namespace and of none, that a field manager of the
// operator wrote.
func writtenObjects(ctx context.Context, config *rest.Config) []unstructured.Unstructured {
	resources, err := discovery.NewDiscoveryClientForConfigOrDie(config).ServerPreferredResources()
	Expect(err).NotTo(HaveOccurred())
	client := dynamic.NewForConfigOrDie(config)
	var objects []unstructured.Unstructured
	for _, list := range resources {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		Expect(err).NotTo(HaveOccurred())
		for _, resource := range list.APIResources {
			if resource.Name == "events" || !canList(resource.Verbs) {
				continue
			}
			items, err := client.Resource(gv.WithResource(resource.Name)).List(ctx, metav1.ListOptions{})
			Expect(err).NotTo(HaveOccurred())
			for _, item := range items.Items {
				if writtenByOperator(&item) {
					objects = append(objects, item)
				}
			}
		}
	}
	return objects
}

// writtenByOperator tells whether a field manager of the operator wrote an object.
func writtenByOperator(obj *unstructured.Unstructured) bool {
	for _, entry := range obj.GetManagedFields() {
		if strings.HasPrefix(entry.Manager, operatorFieldManagerPrefix) {
			return true
		}
	}
	return false
}

// namespacedObjects returns every object of a namespace, of every resource that can be listed, but events.
func namespacedObjects(ctx context.Context, config *rest.Config, namespace string) []unstructured.Unstructured {
	resources, err := discovery.NewDiscoveryClientForConfigOrDie(config).ServerPreferredNamespacedResources()
	Expect(err).NotTo(HaveOccurred())
	client := dynamic.NewForConfigOrDie(config)
	var objects []unstructured.Unstructured
	for _, list := range resources {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		Expect(err).NotTo(HaveOccurred())
		for _, resource := range list.APIResources {
			if resource.Name == "events" || !canList(resource.Verbs) {
				continue
			}
			items, err := client.Resource(gv.WithResource(resource.Name)).Namespace(namespace).
				List(ctx, metav1.ListOptions{})
			Expect(err).NotTo(HaveOccurred())
			objects = append(objects, items.Items...)
		}
	}
	return objects
}

func canList(verbs []string) bool {
	for _, verb := range verbs {
		if verb == "list" {
			return true
		}
	}
	return false
}

// documents returns objects as YAML documents, ordered by kind and name, without their resourceVersion, which only
// the API server that stored them knows. Everything else is kept: the loader of the tests needs the UIDs to connect
// the owner references, and keeps metadata.managedFields.
func documents(objects []unstructured.Unstructured) []byte {
	sort.Slice(objects, func(i, j int) bool {
		a, b := objects[i], objects[j]
		if a.GetKind() != b.GetKind() {
			return a.GetKind() < b.GetKind()
		}
		return a.GetName() < b.GetName()
	})
	var buf bytes.Buffer
	for i := range objects {
		obj := objects[i].DeepCopy()
		obj.SetResourceVersion("")
		data, err := yaml.Marshal(obj.Object)
		Expect(err).NotTo(HaveOccurred())
		buf.WriteString("---\n")
		buf.Write(data)
	}
	return buf.Bytes()
}
