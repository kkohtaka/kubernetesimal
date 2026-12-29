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

package v1alpha1

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// This test creates every object of config/samples, as `kubectl apply -f config/samples/` does, so that a change of
// the CustomResourceDefinitions that a sample no longer meets, such as a new required field, fails it. The samples
// are what a user is shown to start from, so each of them has to be accepted as it is.

// samplesDirectory is config/samples of the repository.
var samplesDirectory = os.DirFS(filepath.Join("testdata", "config", "samples"))

// readSamples returns the objects of every file of config/samples, by the name of the file.
func readSamples() map[string][]*unstructured.Unstructured {
	files, err := fs.Glob(samplesDirectory, "*.yaml")
	Expect(err).NotTo(HaveOccurred())
	Expect(files).NotTo(BeEmpty())
	samples := map[string][]*unstructured.Unstructured{}
	for _, file := range files {
		content, err := fs.ReadFile(samplesDirectory, file)
		Expect(err).NotTo(HaveOccurred())
		decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(content), 4096)
		for {
			var object map[string]any
			if err := decoder.Decode(&object); err != nil {
				Expect(errors.Is(err, io.EOF)).To(BeTrue(), "%s: %v", file, err)
				break
			}
			if object == nil {
				continue
			}
			samples[file] = append(samples[file], &unstructured.Unstructured{Object: object})
		}
		Expect(samples).To(HaveKey(file), "%s holds no object", file)
	}
	return samples
}

var _ = Describe("The samples of config/samples", func() {
	It("are only of the kinds that a user creates", func() {
		// The operator creates the EtcdNodeDeployment, EtcdNodeSet, and EtcdNode objects of an Etcd object, and the
		// WorkerNodeDeployment, WorkerNodeSet, and WorkerNode objects of a NodePool object; a user does not.
		for file, objects := range readSamples() {
			for _, object := range objects {
				Expect(object.GetAPIVersion()).To(Equal(GroupVersion.String()), "%s", file)
				Expect(object.GetKind()).To(BeElementOf("Cluster", "Etcd", "ControlPlane", "NodePool"), "%s", file)
			}
		}
	})

	It("are all accepted by an API server with the CustomResourceDefinitions", func() {
		samples := readSamples()

		By("creating the namespaces that the samples name")
		for _, objects := range samples {
			for _, object := range objects {
				if object.GetNamespace() == "" {
					continue
				}
				namespace := &unstructured.Unstructured{Object: map[string]any{
					"apiVersion": "v1",
					"kind":       "Namespace",
					"metadata":   map[string]any{"name": object.GetNamespace()},
				}}
				if err := k8sClient.Create(ctx, namespace); !apierrors.IsAlreadyExists(err) {
					Expect(err).NotTo(HaveOccurred())
				}
			}
		}

		By("creating every sample")
		for file, objects := range samples {
			for _, object := range objects {
				Expect(k8sClient.Create(ctx, object)).To(Succeed(), "the API server rejects %s %s of %s",
					object.GetKind(), object.GetName(), file)
				DeferCleanup(func() {
					Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
				})
			}
		}
	})
})
