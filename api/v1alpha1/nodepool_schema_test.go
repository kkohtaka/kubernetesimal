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

package v1alpha1

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim NP-001 to NP-005 and NP-060 to NP-065 of docs/specs/nodepool/spec.md. Every one of them also
// claims NP-005 or NP-065, which say that the others hold while the operator is not running: in this suite it never
// runs.
//
// The objects are built as unstructured data, so that a test decides which fields the request contains.

var nodePoolSequence int

// newNodePoolObjectNamed returns a NodePool object with the given name and spec. A nil spec leaves the spec out.
func newNodePoolObjectNamed(name string, spec map[string]any) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GroupVersion.String(),
		"kind":       "NodePool",
		"metadata": map[string]any{
			"namespace": "default",
			"name":      name,
		},
	}}
	if spec != nil {
		object.Object["spec"] = spec
	}
	return object
}

// newNodePoolObject returns a NodePool object with a name of its own and the given spec.
func newNodePoolObject(spec map[string]any) *unstructured.Unstructured {
	nodePoolSequence++
	return newNodePoolObjectNamed(fmt.Sprintf("node-pool-%d", nodePoolSequence), spec)
}

// validNodePoolSpec returns a spec that sets every field that has a default or a rule.
func validNodePoolSpec() map[string]any {
	return map[string]any{
		"controlPlaneRef": map[string]any{"name": "cluster"},
		"replicas":        int64(2),
		"bootImage":       map[string]any{"containerDisk": map[string]any{"image": validImage}},
	}
}

// nodePoolSpecWith returns a valid spec with one field replaced, or removed when the value is nil.
func nodePoolSpecWith(field string, value any) map[string]any {
	spec := validNodePoolSpec()
	if value == nil {
		delete(spec, field)
	} else {
		spec[field] = value
	}
	return spec
}

// nodePoolSpecWithBootImage returns a valid spec with the given spec.bootImage.
func nodePoolSpecWithBootImage(bootImage map[string]any) map[string]any {
	return nodePoolSpecWith("bootImage", bootImage)
}

// expectNodePoolRejectedOnCreateAndUpdate expects that a NodePool object with the given spec can neither be
// created, nor be the result of updating a valid object. A nil spec leaves the spec out of both requests.
func expectNodePoolRejectedOnCreateAndUpdate(spec map[string]any, field string) {
	By("creating the object")
	expectRejected(k8sClient.Create(ctx, newNodePoolObject(spec)), field)

	By("updating an object to it")
	object := newNodePoolObject(validNodePoolSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	if spec == nil {
		delete(object.Object, "spec")
	} else {
		object.Object["spec"] = spec
	}
	expectRejected(k8sClient.Update(ctx, object), field)
}

// getNodePoolSpec returns the spec of the stored copy of a NodePool object.
func getNodePoolSpec(object *unstructured.Unstructured) map[string]any {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	spec, ok := stored.Object["spec"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "the stored object has no spec")
	return spec
}

const (
	// The words that the two errors of NP-064 are told apart by.
	nodePoolNameLengthMessage = "at most 40 characters"
	nodePoolNameFormMessage   = "lower-case letters, digits, and hyphens"
)

var _ = Describe("A NodePool object, while the operator is not running", func() {
	It("[NP-001] [NP-004] [NP-005] is accepted with each kind of boot image, as in the examples of the specification", func() {
		Expect(k8sClient.Create(ctx, newNodePoolObject(validNodePoolSpec()))).To(Succeed())
		Expect(k8sClient.Create(ctx, newNodePoolObject(nodePoolSpecWithBootImage(map[string]any{
			"persistentVolumeClaim": map[string]any{"name": "node-image-v1-37-0-20261219"},
		})))).To(Succeed())
	})

	Describe("[NP-001] [NP-005] without a boot image, or with one that does not set exactly one source", func() {
		It("[NP-001] [NP-005] is rejected without spec.bootImage", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nodePoolSpecWith("bootImage", nil), "spec.bootImage")
		})

		It("[NP-001] [NP-005] is rejected without a spec, with an error that names spec.bootImage", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nil, "spec.bootImage")
		})

		It("[NP-001] [NP-005] is rejected with neither source", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nodePoolSpecWithBootImage(map[string]any{}), "spec.bootImage")
		})

		It("[NP-001] [NP-005] is rejected with both sources", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nodePoolSpecWithBootImage(map[string]any{
				"containerDisk":         map[string]any{"image": validImage},
				"persistentVolumeClaim": map[string]any{"name": "node-image"},
			}), "spec.bootImage")
		})
	})

	Describe("[NP-002] [NP-005] with a containerDisk that is not a reference by digest", func() {
		for _, image := range []string{
			"",
			"quay.io/containerdisks/ubuntu:26.04",
			"ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261219",
			"quay.io/containerdisks/ubuntu",
			"quay.io/containerdisks/ubuntu@sha256:" + strings.ToUpper(digest),
			"quay.io/containerdisks/ubuntu@sha256:" + digest[:63],
			"quay.io/containerdisks/ubuntu@sha256:" + digest + "0",
			"quay.io/containerdisks/ubuntu@sha512:" + digest,
			"quay.io/containerdisks/ubuntu@" + digest,
			"quay.io/containerdisks/ubuntu:26.04@sha256:",
			"Quay.io/containerdisks/ubuntu@sha256:" + digest,
			" quay.io/containerdisks/ubuntu@sha256:" + digest,
			"quay.io/containerdisks/ubuntu:26.04@sha256:" + digest + " ",
		} {
			It(fmt.Sprintf("[NP-002] [NP-005] is rejected with the image %q", image), func() {
				expectNodePoolRejectedOnCreateAndUpdate(
					nodePoolSpecWithBootImage(map[string]any{"containerDisk": map[string]any{"image": image}}),
					"spec.bootImage.containerDisk.image",
				)
			})
		}

		It("[NP-002] [NP-005] is rejected with a containerDisk without an image", func() {
			expectNodePoolRejectedOnCreateAndUpdate(
				nodePoolSpecWithBootImage(map[string]any{"containerDisk": map[string]any{}}),
				"spec.bootImage.containerDisk.image",
			)
		})

		for _, image := range []string{
			validImage,
			"ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261219@sha256:" + digest,
			"quay.io/containerdisks/ubuntu@sha256:" + digest,
			"registry.example.com:5000/containerdisks/ubuntu:26.04@sha256:" + digest,
			"registry.example.com/team/images/containerdisks/ubuntu-cloud_image.v2:26.04-1@sha256:" + digest,
			"ubuntu@sha256:" + digest,
		} {
			It(fmt.Sprintf("[NP-002] [NP-005] is accepted with the image %q", image), func() {
				Expect(k8sClient.Create(ctx, newNodePoolObject(
					nodePoolSpecWithBootImage(map[string]any{"containerDisk": map[string]any{"image": image}}),
				))).To(Succeed())
			})
		}
	})

	Describe("[NP-003] [NP-005] with a claim of the boot image without a name", func() {
		It("[NP-003] [NP-005] is rejected with a claim that has no name", func() {
			expectNodePoolRejectedOnCreateAndUpdate(
				nodePoolSpecWithBootImage(map[string]any{"persistentVolumeClaim": map[string]any{}}),
				"spec.bootImage.persistentVolumeClaim.name",
			)
		})

		It("[NP-003] [NP-005] is rejected with a claim that has an empty name", func() {
			expectNodePoolRejectedOnCreateAndUpdate(
				nodePoolSpecWithBootImage(map[string]any{"persistentVolumeClaim": map[string]any{"name": ""}}),
				"spec.bootImage.persistentVolumeClaim.name",
			)
		})

		It("[NP-003] [NP-005] is accepted with a claim that has a name", func() {
			Expect(k8sClient.Create(ctx, newNodePoolObject(
				nodePoolSpecWithBootImage(map[string]any{"persistentVolumeClaim": map[string]any{"name": "node-image"}}),
			))).To(Succeed())
		})
	})

	Describe("[NP-004] [NP-005] when an update changes spec.bootImage", func() {
		named := map[string]map[string]any{
			"a containerDisk": {"containerDisk": map[string]any{"image": validImage}},
			"another containerDisk": {"containerDisk": map[string]any{
				"image": "ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.1-20261224@sha256:" + digest,
			}},
			"a claim":       {"persistentVolumeClaim": map[string]any{"name": "node-image"}},
			"another claim": {"persistentVolumeClaim": map[string]any{"name": "other-node-image"}},
		}
		for from, fromImage := range named {
			for to, toImage := range named {
				if from == to {
					continue
				}
				It(fmt.Sprintf("[NP-004] [NP-005] is updated from %s to %s", from, to), func() {
					object := newNodePoolObject(nodePoolSpecWithBootImage(fromImage))
					Expect(k8sClient.Create(ctx, object)).To(Succeed())
					object.Object["spec"] = nodePoolSpecWithBootImage(toImage)
					Expect(k8sClient.Update(ctx, object)).To(Succeed())

					spec := getNodePoolSpec(object)
					Expect(spec).To(HaveKeyWithValue("bootImage", toImage))
					Expect(spec).To(HaveLen(len(validNodePoolSpec())))
				})
			}
		}
	})

	It("[NP-060] [NP-065] gets one replica when it is created without a number of replicas", func() {
		object := newNodePoolObject(nodePoolSpecWith("replicas", nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		Expect(getNodePoolSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(1)))
	})

	Describe("[NP-061] [NP-065] with a number of replicas", func() {
		for _, replicas := range []int64{-1, -100} {
			It(fmt.Sprintf("[NP-061] [NP-065] is rejected with %d replicas", replicas), func() {
				expectNodePoolRejectedOnCreateAndUpdate(nodePoolSpecWith("replicas", replicas), "spec.replicas")
			})
		}

		for _, replicas := range []int64{0, 1, 5} {
			It(fmt.Sprintf("[NP-060] [NP-061] [NP-065] keeps %d replicas that it is created with", replicas), func() {
				object := newNodePoolObject(nodePoolSpecWith("replicas", replicas))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				Expect(getNodePoolSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(replicas)))
			})
		}

		It("[NP-061] [NP-065] accepts an update to zero replicas", func() {
			object := newNodePoolObject(validNodePoolSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			object.Object["spec"] = nodePoolSpecWith("replicas", int64(0))
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getNodePoolSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(0)))
		})
	})

	Describe("[NP-062] [NP-065] without the name of the control plane", func() {
		It("[NP-062] [NP-065] is rejected without spec.controlPlaneRef", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nodePoolSpecWith("controlPlaneRef", nil), "spec.controlPlaneRef")
		})

		It("[NP-062] [NP-065] is rejected without a spec, with an error that names spec.controlPlaneRef.name", func() {
			expectNodePoolRejectedOnCreateAndUpdate(nil, "spec.controlPlaneRef.name")
		})

		It("[NP-062] [NP-065] is rejected with a reference that has no name", func() {
			expectNodePoolRejectedOnCreateAndUpdate(
				nodePoolSpecWith("controlPlaneRef", map[string]any{}),
				"spec.controlPlaneRef.name",
			)
		})

		It("[NP-062] [NP-065] is rejected with a reference that has an empty name", func() {
			expectNodePoolRejectedOnCreateAndUpdate(
				nodePoolSpecWith("controlPlaneRef", map[string]any{"name": ""}),
				"spec.controlPlaneRef.name",
			)
		})
	})

	Describe("[NP-063] [NP-065] when an update changes spec.controlPlaneRef", func() {
		It("[NP-063] [NP-065] rejects a change of the name of the control plane", func() {
			object := newNodePoolObject(validNodePoolSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			object.Object["spec"] = nodePoolSpecWith("controlPlaneRef", map[string]any{"name": "another"})
			err := k8sClient.Update(ctx, object)
			expectRejected(err, "spec.controlPlaneRef")
			Expect(err.Error()).To(ContainSubstring("spec.controlPlaneRef cannot be changed"))
		})

		It("[NP-063] [NP-065] accepts an update that changes the number of replicas and the boot image", func() {
			object := newNodePoolObject(validNodePoolSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			spec := nodePoolSpecWith("replicas", int64(3))
			spec["bootImage"] = map[string]any{"persistentVolumeClaim": map[string]any{"name": "node-image"}}
			object.Object["spec"] = spec
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getNodePoolSpec(object)).To(HaveKeyWithValue("controlPlaneRef", map[string]any{"name": "cluster"}))
		})
	})

	Describe("[NP-064] [NP-065] with a name that is too long or not of the allowed form", func() {
		expectNameRejected := func(name, message, otherMessage string) {
			err := k8sClient.Create(ctx, newNodePoolObjectNamed(name, validNodePoolSpec()))
			ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
			ExpectWithOffset(1, err.Error()).To(ContainSubstring(message))
			ExpectWithOffset(1, err.Error()).NotTo(ContainSubstring(otherMessage))
		}

		for _, length := range []int{41, 63} {
			It(fmt.Sprintf("[NP-064] [NP-065] is rejected with a name of %d characters, which the error says", length),
				func() {
					expectNameRejected("a"+strings.Repeat("b", length-1), nodePoolNameLengthMessage, nodePoolNameFormMessage)
				})
		}

		for _, name := range []string{
			"-workers",
			"workers-",
			"workers.1",
			"Workers",
			"workErs",
			"workers_1",
		} {
			It(fmt.Sprintf("[NP-064] [NP-065] is rejected with the name %q, which the error says", name), func() {
				expectNameRejected(name, nodePoolNameFormMessage, nodePoolNameLengthMessage)
			})
		}

		It("[NP-064] [NP-065] says both when a name is too long and not of the allowed form", func() {
			err := k8sClient.Create(ctx, newNodePoolObjectNamed("-"+strings.Repeat("a", 40), validNodePoolSpec()))
			Expect(err).To(HaveOccurred(), "the request was accepted")
			Expect(err.Error()).To(ContainSubstring(nodePoolNameLengthMessage))
			Expect(err.Error()).To(ContainSubstring(nodePoolNameFormMessage))
		})

		for _, name := range []string{
			"a",
			"1",
			"1workers",
			"workers-1",
			"a" + strings.Repeat("b", 39),
		} {
			It(fmt.Sprintf("[NP-064] [NP-065] is accepted with the name %q", name), func() {
				Expect(k8sClient.Create(ctx, newNodePoolObjectNamed(name, validNodePoolSpec()))).To(Succeed())
			})
		}
	})
})
