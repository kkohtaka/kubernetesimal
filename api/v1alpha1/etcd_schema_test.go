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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim ETCD-001 to ETCD-009 of docs/specs/etcd/spec.md. Every one of them also claims ETCD-006, which
// says that the others hold while the operator is not running: in this suite it never runs.
//
// The objects are built as unstructured data, so that a test decides which fields the request contains. The Go type
// cannot leave out a field that is not a pointer.

var etcdSequence int

// newEtcdObject returns an Etcd object with a name of its own and the given spec.
func newEtcdObject(spec map[string]any) *unstructured.Unstructured {
	etcdSequence++
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GroupVersion.String(),
		"kind":       "Etcd",
		"metadata": map[string]any{
			"namespace": "default",
			"name":      fmt.Sprintf("example-%d", etcdSequence),
		},
		"spec": spec,
	}}
	return object
}

// validSpec returns a spec that sets every field that has a default or a rule.
func validSpec() map[string]any {
	return map[string]any{
		"version":                       "3.5.6",
		"replicas":                      int64(3),
		"imagePersistentVolumeClaimRef": map[string]any{"name": "boot-image"},
	}
}

// digest is a valid SHA-256 digest of 64 lower-case hexadecimal digits.
const digest = "9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"

// validImage is a reference of a containerDisk by tag and digest, which ETCD-008 accepts.
const validImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" + digest

// withBootImage returns a valid spec that names the boot image with spec.bootImage instead of
// spec.imagePersistentVolumeClaimRef.
func withBootImage(bootImage map[string]any) map[string]any {
	spec := with("imagePersistentVolumeClaimRef", nil)
	spec["bootImage"] = bootImage
	return spec
}

// withSource returns a valid spec without a boot image, with the fields of source added.
func withSource(source map[string]any) map[string]any {
	spec := with("imagePersistentVolumeClaimRef", nil)
	for field, value := range source {
		spec[field] = value
	}
	return spec
}

// with returns a valid spec with one field replaced, or removed when the value is nil.
func with(field string, value any) map[string]any {
	spec := validSpec()
	if value == nil {
		delete(spec, field)
	} else {
		spec[field] = value
	}
	return spec
}

// expectRejected expects that a request was refused as invalid, with an error that names a field.
func expectRejected(err error, field string) {
	ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
	ExpectWithOffset(1, err.Error()).To(ContainSubstring(field))
}

// expectRejectedOnCreateAndUpdate expects that an object with the given spec can neither be created, nor be the
// result of updating a valid object.
func expectRejectedOnCreateAndUpdate(spec map[string]any, field string) {
	By("creating the object")
	expectRejected(k8sClient.Create(ctx, newEtcdObject(spec)), field)

	By("updating an object to it")
	object := newEtcdObject(validSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = spec
	expectRejected(k8sClient.Update(ctx, object), field)
}

var _ = Describe("An Etcd object, while the operator is not running", func() {
	It("[ETCD-001] [ETCD-006] gets the version 3.5.1 when it is created without one", func() {
		object := newEtcdObject(with("version", nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		var stored Etcd
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), &stored)).To(Succeed())
		Expect(stored.Spec.Version).NotTo(BeNil())
		Expect(*stored.Spec.Version).To(Equal("3.5.1"))
	})

	It("[ETCD-002] [ETCD-006] gets one replica when it is created without a number of replicas", func() {
		object := newEtcdObject(with("replicas", nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		var stored Etcd
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), &stored)).To(Succeed())
		Expect(stored.Spec.Replicas).NotTo(BeNil())
		Expect(*stored.Spec.Replicas).To(Equal(int32(1)))
	})

	It("[ETCD-001] [ETCD-002] [ETCD-006] keeps a version and a number of replicas that it is created with", func() {
		object := newEtcdObject(validSpec())
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		var stored Etcd
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), &stored)).To(Succeed())
		Expect(*stored.Spec.Version).To(Equal("3.5.6"))
		Expect(*stored.Spec.Replicas).To(Equal(int32(3)))
	})

	Describe("[ETCD-003] [ETCD-006] with a version that is not of the form MAJOR.MINOR.PATCH", func() {
		for _, version := range []string{
			"",
			"3",
			"3.5",
			"3.5.6.1",
			"v3.5.6",
			"3.5.x",
			"3.5.6-rc.1",
			"3.5.6+build.1",
			"03.5.6",
			" 3.5.6",
			"latest",
		} {
			It(fmt.Sprintf("[ETCD-003] [ETCD-006] is rejected with the version %q", version), func() {
				expectRejectedOnCreateAndUpdate(with("version", version), "spec.version")
			})
		}

		// The form alone no longer makes a version acceptable: ETCD-130 accepts only the supported versions.
		for _, version := range []string{"3.5.6", "3.6.18", "3.7.5"} {
			It(fmt.Sprintf("[ETCD-003] [ETCD-006] is accepted with the version %q", version), func() {
				Expect(k8sClient.Create(ctx, newEtcdObject(with("version", version)))).To(Succeed())
			})
		}
	})

	Describe("[ETCD-004] [ETCD-006] without the name of the image", func() {
		It("[ETCD-004] [ETCD-006] is rejected with a reference that has no name", func() {
			expectRejectedOnCreateAndUpdate(
				with("imagePersistentVolumeClaimRef", map[string]any{}),
				"spec.imagePersistentVolumeClaimRef.name",
			)
		})

		It("[ETCD-004] [ETCD-006] is rejected with a reference that has an empty name", func() {
			expectRejectedOnCreateAndUpdate(
				with("imagePersistentVolumeClaimRef", map[string]any{"name": ""}),
				"spec.imagePersistentVolumeClaimRef.name",
			)
		})
	})

	Describe("[ETCD-007] [ETCD-006] with neither or both of the fields of the boot image", func() {
		It("[ETCD-007] [ETCD-006] is rejected with neither field, with an error that names both", func() {
			spec := with("imagePersistentVolumeClaimRef", nil)
			expectRejectedOnCreateAndUpdate(spec, "spec.imagePersistentVolumeClaimRef")
			expectRejectedOnCreateAndUpdate(spec, "spec.bootImage")
		})

		It("[ETCD-007] [ETCD-006] is rejected with both fields, with an error that names both", func() {
			spec := with("bootImage", map[string]any{"containerDisk": map[string]any{"image": validImage}})
			expectRejectedOnCreateAndUpdate(spec, "spec.imagePersistentVolumeClaimRef")
			expectRejectedOnCreateAndUpdate(spec, "spec.bootImage")
		})

		It("[ETCD-007] [ETCD-006] is rejected with both fields naming the same claim", func() {
			spec := with("bootImage", map[string]any{"persistentVolumeClaim": map[string]any{"name": "boot-image"}})
			expectRejectedOnCreateAndUpdate(spec, "spec.imagePersistentVolumeClaimRef")
			expectRejectedOnCreateAndUpdate(spec, "spec.bootImage")
		})
	})

	Describe("[ETCD-007] [ETCD-006] with a boot image that does not set exactly one source", func() {
		It("[ETCD-007] [ETCD-006] is rejected with neither source", func() {
			expectRejectedOnCreateAndUpdate(withBootImage(map[string]any{}), "spec.bootImage")
		})

		It("[ETCD-007] [ETCD-006] is rejected with both sources", func() {
			expectRejectedOnCreateAndUpdate(withBootImage(map[string]any{
				"containerDisk":         map[string]any{"image": validImage},
				"persistentVolumeClaim": map[string]any{"name": "boot-image"},
			}), "spec.bootImage")
		})
	})

	Describe("[ETCD-008] [ETCD-006] with a containerDisk that is not a reference by digest", func() {
		for _, image := range []string{
			"",
			"quay.io/containerdisks/ubuntu:26.04",
			"quay.io/containerdisks/ubuntu",
			"quay.io/containerdisks/ubuntu@sha256:" + strings.ToUpper(digest),
			"quay.io/containerdisks/ubuntu@sha256:" + digest[:63],
			"quay.io/containerdisks/ubuntu@sha256:" + digest + "0",
			"quay.io/containerdisks/ubuntu@sha512:" + digest,
			"Quay.io/containerdisks/ubuntu@sha256:" + digest,
			" quay.io/containerdisks/ubuntu@sha256:" + digest,
			"quay.io/containerdisks/ubuntu:26.04@sha256:" + digest + " ",
		} {
			It(fmt.Sprintf("[ETCD-008] [ETCD-006] is rejected with the image %q", image), func() {
				expectRejectedOnCreateAndUpdate(
					withBootImage(map[string]any{"containerDisk": map[string]any{"image": image}}),
					"spec.bootImage.containerDisk.image",
				)
			})
		}

		It("[ETCD-008] [ETCD-006] is rejected with a containerDisk without an image", func() {
			expectRejectedOnCreateAndUpdate(
				withBootImage(map[string]any{"containerDisk": map[string]any{}}),
				"spec.bootImage.containerDisk.image",
			)
		})

		It("[ETCD-008] [ETCD-006] is rejected with a reference of 513 characters, and accepted with one of 512", func() {
			suffix := "@sha256:" + digest
			// A host and one path component, which the pattern accepts at any length.
			repository := func(length int) string { return "quay.io/" + strings.Repeat("a", length-len("quay.io/")) }
			tooLong := repository(513-len(suffix)) + suffix
			Expect(tooLong).To(HaveLen(513))
			expectRejectedOnCreateAndUpdate(
				withBootImage(map[string]any{"containerDisk": map[string]any{"image": tooLong}}),
				"spec.bootImage.containerDisk.image",
			)

			longest := repository(512-len(suffix)) + suffix
			Expect(longest).To(HaveLen(512))
			Expect(k8sClient.Create(ctx, newEtcdObject(
				withBootImage(map[string]any{"containerDisk": map[string]any{"image": longest}}),
			))).To(Succeed())
		})

		for _, image := range []string{
			validImage,
			"quay.io/containerdisks/ubuntu@sha256:" + digest,
			"registry.example.com:5000/containerdisks/ubuntu:26.04@sha256:" + digest,
			"registry.example.com/team/images/containerdisks/ubuntu-cloud_image.v2:26.04-1@sha256:" + digest,
			"ubuntu@sha256:" + digest,
		} {
			It(fmt.Sprintf("[ETCD-008] [ETCD-006] is accepted with the image %q", image), func() {
				Expect(k8sClient.Create(ctx, newEtcdObject(
					withBootImage(map[string]any{"containerDisk": map[string]any{"image": image}}),
				))).To(Succeed())
			})
		}
	})

	Describe("[ETCD-008] [ETCD-006] with a claim of the boot image without a name", func() {
		It("[ETCD-008] [ETCD-006] is rejected with a claim that has no name", func() {
			expectRejectedOnCreateAndUpdate(
				withBootImage(map[string]any{"persistentVolumeClaim": map[string]any{}}),
				"spec.bootImage.persistentVolumeClaim.name",
			)
		})

		It("[ETCD-008] [ETCD-006] is rejected with a claim that has an empty name", func() {
			expectRejectedOnCreateAndUpdate(
				withBootImage(map[string]any{"persistentVolumeClaim": map[string]any{"name": ""}}),
				"spec.bootImage.persistentVolumeClaim.name",
			)
		})

		It("[ETCD-008] [ETCD-006] is accepted with a claim that has a name", func() {
			Expect(k8sClient.Create(ctx, newEtcdObject(
				withBootImage(map[string]any{"persistentVolumeClaim": map[string]any{"name": "boot-image"}}),
			))).To(Succeed())
		})
	})

	Describe("[ETCD-009] [ETCD-006] when it changes how it names the boot image", func() {
		claimRef := map[string]any{"imagePersistentVolumeClaimRef": map[string]any{"name": "boot-image"}}
		bootClaim := map[string]any{"bootImage": map[string]any{
			"persistentVolumeClaim": map[string]any{"name": "other-image"},
		}}
		bootDisk := map[string]any{"bootImage": map[string]any{
			"containerDisk": map[string]any{"image": validImage},
		}}
		otherDisk := map[string]any{"bootImage": map[string]any{
			"containerDisk": map[string]any{"image": "quay.io/containerdisks/fedora:45@sha256:" + digest},
		}}
		named := map[string]map[string]any{
			"spec.imagePersistentVolumeClaimRef":   claimRef,
			"spec.bootImage.persistentVolumeClaim": bootClaim,
			"spec.bootImage.containerDisk":         bootDisk,
			"another spec.bootImage.containerDisk": otherDisk,
		}
		for from, fromSource := range named {
			for to, toSource := range named {
				if from == to {
					continue
				}
				It(fmt.Sprintf("[ETCD-009] [ETCD-006] is updated from %s to %s", from, to), func() {
					object := newEtcdObject(withSource(fromSource))
					Expect(k8sClient.Create(ctx, object)).To(Succeed())
					object.Object["spec"] = withSource(toSource)
					Expect(k8sClient.Update(ctx, object)).To(Succeed())

					stored := &unstructured.Unstructured{}
					stored.SetGroupVersionKind(object.GroupVersionKind())
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
					spec, _, err := unstructured.NestedMap(stored.Object, "spec")
					Expect(err).NotTo(HaveOccurred())
					for field, value := range toSource {
						Expect(spec).To(HaveKeyWithValue(field, value))
					}
					Expect(spec).To(HaveLen(len(validSpec())))
				})
			}
		}
	})

	Describe("[ETCD-005] [ETCD-006] with less than one replica", func() {
		for _, replicas := range []int64{0, -1} {
			It(fmt.Sprintf("[ETCD-005] [ETCD-006] is rejected with %d replicas", replicas), func() {
				expectRejectedOnCreateAndUpdate(with("replicas", replicas), "spec.replicas")
			})
		}

		It("[ETCD-005] [ETCD-006] is accepted with one replica", func() {
			Expect(k8sClient.Create(ctx, newEtcdObject(with("replicas", int64(1))))).To(Succeed())
		})
	})
})

// The kinds below are how the operator is built, and not an interface for users. Nothing in the specification
// promises how they behave. These tests claim no requirement: they keep out the values that make a controller of
// the operator wait forever or panic.
var _ = Describe("The internal kinds, while the operator is not running", func() {
	newInternalObject := func(kind string, spec map[string]any) *unstructured.Unstructured {
		etcdSequence++
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": GroupVersion.String(),
			"kind":       kind,
			"metadata": map[string]any{
				"namespace": "default",
				"name":      fmt.Sprintf("internal-%d", etcdSequence),
			},
			"spec": spec,
		}}
	}

	for _, kind := range []string{"EtcdNodeSet", "EtcdNodeDeployment"} {
		It(fmt.Sprintf("reject an %s with a negative number of replicas", kind), func() {
			expectRejected(
				k8sClient.Create(ctx, newInternalObject(kind, map[string]any{"replicas": int64(-1)})),
				"spec.replicas",
			)
		})

		It(fmt.Sprintf("accept an %s with zero replicas", kind), func() {
			Expect(k8sClient.Create(ctx, newInternalObject(kind, map[string]any{"replicas": int64(0)}))).To(Succeed())
		})
	}

	It("reject an EtcdNodeDeployment with a negative limit of its history", func() {
		expectRejected(
			k8sClient.Create(ctx, newInternalObject("EtcdNodeDeployment", map[string]any{
				"revisionHistoryLimit": int64(-1),
			})),
			"spec.revisionHistoryLimit",
		)
	})

	It("accept an EtcdNodeDeployment that keeps no history", func() {
		Expect(k8sClient.Create(ctx, newInternalObject("EtcdNodeDeployment", map[string]any{
			"revisionHistoryLimit": int64(0),
		}))).To(Succeed())
	})
})
