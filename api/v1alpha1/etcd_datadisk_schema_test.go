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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim ETCD-170 and ETCD-171 of docs/specs/etcd/spec.md, the field spec.dataDisk, and ETCD-006 for both:
// the operator never runs in this suite.

// withDataDisk returns a valid spec with spec.dataDisk set to dataDisk.
func withDataDisk(dataDisk map[string]any) map[string]any {
	return with("dataDisk", dataDisk)
}

// storedDataDisk reads an object back and returns its spec.dataDisk as the API server stores it, so that an accepted
// field that the schema does not know, and drops, is told apart from one that it keeps.
func storedDataDisk(object *unstructured.Unstructured) (map[string]any, bool) {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	dataDisk, found, err := unstructured.NestedMap(stored.Object, "spec", "dataDisk")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return dataDisk, found
}

// expectAccepted expects that an object with the given spec is created, and that it keeps spec.dataDisk as given.
func expectAcceptedWithDataDisk(spec map[string]any) {
	object := newEtcdObject(spec)
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	dataDisk, found := storedDataDisk(object)
	ExpectWithOffset(1, found).To(BeTrue(), "the API server dropped spec.dataDisk")
	ExpectWithOffset(1, dataDisk).To(Equal(spec["dataDisk"]))
}

var _ = Describe("An Etcd object with a data disk, while the operator is not running", func() {
	Describe("[ETCD-170] [ETCD-006] with a size that is missing, not a quantity, or less than 1Gi", func() {
		It("[ETCD-170] [ETCD-006] is rejected without a size", func() {
			expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{}), "spec.dataDisk.size")
		})

		It("[ETCD-170] [ETCD-006] is rejected with only a storage class", func() {
			expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{"storageClassName": "standard"}),
				"spec.dataDisk.size")
		})

		for _, size := range []any{"abc", "1Gb", "-4Gi"} {
			It(fmt.Sprintf("[ETCD-170] [ETCD-006] is rejected with the size %q, which is not a quantity or negative",
				size), func() {
				expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{"size": size}), "spec.dataDisk.size")
			})
		}

		for _, size := range []any{"0", int64(0), "1023Mi", "1073741823", int64(1073741823), "1G", "500M"} {
			It(fmt.Sprintf("[ETCD-170] [ETCD-006] is rejected with the size %v (%T), which is less than 1Gi", size,
				size), func() {
				expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{"size": size}), "spec.dataDisk.size")
			})
		}

		for _, size := range []any{"1Gi", "1073741824", int64(1073741824), "1024Mi", "4Gi", "2G", "1Ti"} {
			It(fmt.Sprintf("[ETCD-170] [ETCD-006] is accepted with the size %v (%T)", size, size), func() {
				expectAcceptedWithDataDisk(withDataDisk(map[string]any{"size": size}))
			})
		}
	})

	Describe("[ETCD-170] [ETCD-006] with a storage class that is empty or too long", func() {
		It("[ETCD-170] [ETCD-006] is rejected with an empty storage class", func() {
			expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{"size": "4Gi", "storageClassName": ""}),
				"spec.dataDisk.storageClassName")
		})

		It("[ETCD-170] [ETCD-006] is rejected with a storage class of 254 characters", func() {
			expectRejectedOnCreateAndUpdate(withDataDisk(map[string]any{
				"size":             "4Gi",
				"storageClassName": strings.Repeat("a", 254),
			}), "spec.dataDisk.storageClassName")
		})

		It("[ETCD-170] [ETCD-006] is accepted with a storage class of 253 characters", func() {
			expectAcceptedWithDataDisk(withDataDisk(map[string]any{
				"size":             "4Gi",
				"storageClassName": strings.Repeat("a", 253),
			}))
		})

		It("[ETCD-170] [ETCD-006] is accepted with a storage class of one character", func() {
			expectAcceptedWithDataDisk(withDataDisk(map[string]any{"size": "4Gi", "storageClassName": "a"}))
		})
	})

	Describe("[ETCD-171] [ETCD-006] when it is created and updated", func() {
		It("[ETCD-171] [ETCD-006] is created without a data disk", func() {
			object := newEtcdObject(validSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			_, found := storedDataDisk(object)
			Expect(found).To(BeFalse())
		})

		It("[ETCD-171] [ETCD-006] is created with a data disk", func() {
			expectAcceptedWithDataDisk(withDataDisk(map[string]any{"size": "4Gi"}))
		})

		It("[ETCD-171] [ETCD-006] is updated to set, change, and remove the data disk", func() {
			object := newEtcdObject(validSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			for _, step := range []struct {
				name     string
				dataDisk map[string]any
			}{
				{name: "setting it", dataDisk: map[string]any{"size": "4Gi"}},
				{name: "changing the size", dataDisk: map[string]any{"size": "8Gi"}},
				{name: "setting a storage class", dataDisk: map[string]any{"size": "8Gi", "storageClassName": "fast"}},
				{name: "changing the storage class", dataDisk: map[string]any{"size": "8Gi", "storageClassName": "slow"}},
				{name: "removing the storage class", dataDisk: map[string]any{"size": "1Gi"}},
				{name: "removing it"},
			} {
				By(step.name)
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				spec := validSpec()
				if step.dataDisk != nil {
					spec["dataDisk"] = step.dataDisk
				}
				object.Object["spec"] = spec
				Expect(k8sClient.Update(ctx, object)).To(Succeed())
				dataDisk, found := storedDataDisk(object)
				if step.dataDisk == nil {
					Expect(found).To(BeFalse(), "spec.dataDisk is still %v", dataDisk)
				} else {
					Expect(found).To(BeTrue(), "the API server dropped spec.dataDisk")
					Expect(dataDisk).To(Equal(step.dataDisk))
				}
			}
		})
	})
})
