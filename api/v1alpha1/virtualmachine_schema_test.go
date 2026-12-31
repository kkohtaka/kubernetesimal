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

// These tests claim ETCD-224 and ETCD-225 of docs/specs/etcd/spec.md, the field spec.virtualMachine of an Etcd object,
// and CLUSTER-160 of docs/specs/cluster/spec.md, the field spec.etcd.virtualMachine of a Cluster object. The operator
// never runs in this suite, which gives ETCD-006 and the last sentence of CLUSTER-160. Every case runs against both
// kinds with the same values, from one table.

// sizeKind is a kind that has the size of the members of an etcd cluster: the Etcd kind, and the Cluster kind.
type sizeKind struct {
	name string
	// field is the path of the field of the size.
	field []string
	// claims are the requirements of the kind that the cases claim.
	claims string
	// spec returns a valid spec of the kind with the size, or without it for nil.
	spec func(virtualMachine map[string]any) map[string]any
	// newObject returns an object of the kind with the spec.
	newObject func(spec map[string]any) *unstructured.Unstructured
}

var sizeKinds = []sizeKind{
	{
		name:   "Etcd",
		field:  []string{"spec", "virtualMachine"},
		claims: "[ETCD-224] [ETCD-225] [ETCD-006]",
		spec: func(virtualMachine map[string]any) map[string]any {
			if virtualMachine == nil {
				return validSpec()
			}
			return with("virtualMachine", virtualMachine)
		},
		newObject: newEtcdObject,
	},
	{
		name:   "Cluster",
		field:  []string{"spec", "etcd", "virtualMachine"},
		claims: "[CLUSTER-160]",
		spec: func(virtualMachine map[string]any) map[string]any {
			if virtualMachine == nil {
				return validClusterSpec()
			}
			return clusterSpecWith(virtualMachine, "etcd", "virtualMachine")
		},
		newObject: newClusterObject,
	},
}

// fieldName returns the name of a field of the size as an error names it, such as spec.etcd.virtualMachine.memory.
func (k sizeKind) fieldName(field string) string {
	return strings.Join(append(append([]string(nil), k.field...), field), ".")
}

// stored reads an object back and returns its size as the API server stores it, and whether it has one.
func (k sizeKind) stored(object *unstructured.Unstructured) (map[string]any, bool) {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	virtualMachine, found, err := unstructured.NestedMap(stored.Object, k.field...)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return virtualMachine, found
}

// expectRejected expects that an object with the size can neither be created, nor be the result of updating a valid
// object, with an error that names the field.
func (k sizeKind) expectRejected(virtualMachine map[string]any, field string) {
	By("creating the object")
	expectRejected(k8sClient.Create(ctx, k.newObject(k.spec(virtualMachine))), k.fieldName(field))

	By("updating an object to it")
	object := k.newObject(k.spec(nil))
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = k.spec(virtualMachine)
	expectRejected(k8sClient.Update(ctx, object), k.fieldName(field))
}

// expectStored expects that an object with the size is created, and that it is stored with the size want, and the
// same for an update of a valid object to the size.
func (k sizeKind) expectStored(virtualMachine, want map[string]any) {
	By("creating the object")
	object := k.newObject(k.spec(virtualMachine))
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	got, found := k.stored(object)
	ExpectWithOffset(1, found).To(BeTrue(), "the API server dropped the size")
	ExpectWithOffset(1, got).To(Equal(want))

	By("updating an object to it")
	object = k.newObject(k.spec(nil))
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = k.spec(virtualMachine)
	ExpectWithOffset(1, k8sClient.Update(ctx, object)).To(Succeed())
	got, found = k.stored(object)
	ExpectWithOffset(1, found).To(BeTrue(), "the API server dropped the size")
	ExpectWithOffset(1, got).To(Equal(want))
}

var _ = Describe("The size of the members of an etcd cluster, while the operator is not running", func() {
	for _, kind := range sizeKinds {
		Describe("on the "+kind.name+" kind", func() {
			for _, cpus := range []int64{0, -1} {
				It(fmt.Sprintf("%s is rejected with %d virtual CPUs", kind.claims, cpus), func() {
					kind.expectRejected(map[string]any{"cpus": cpus, "memory": "2Gi"}, "cpus")
				})
			}

			It(kind.claims+" is rejected with virtual CPUs that are not a number", func() {
				kind.expectRejected(map[string]any{"cpus": "two"}, "cpus")
			})

			for _, memory := range []any{"abc", "2Gb", "two"} {
				It(fmt.Sprintf("%s is rejected with the memory %q, which is not a quantity", kind.claims, memory),
					func() {
						kind.expectRejected(map[string]any{"memory": memory}, "memory")
					})
			}

			// 2147483648500m is more than 2Gi, so only the rule of a whole number of bytes rejects it.
			// 2147483648.000000001 is a whole number of bytes to a double, so a rule that compares doubles accepts it.
			for _, memory := range []any{"2147483648500m", "2147483648.5", "3.0000000001Gi", "2147483648.000000001",
				"4294967296001m"} {
				It(fmt.Sprintf("%s is rejected with the memory %q, which is not a whole number of bytes",
					kind.claims, memory), func() {
					kind.expectRejected(map[string]any{"memory": memory}, "memory")
				})
			}

			for _, memory := range []any{"0", "-4Gi", "1Gi", "2047Mi", "2147483647", int64(2147483647), "2G",
				"2147483647999m"} {
				It(fmt.Sprintf("%s is rejected with the memory %v (%T), which is less than 2Gi", kind.claims,
					memory, memory), func() {
					kind.expectRejected(map[string]any{"memory": memory}, "memory")
				})
			}

			// 2.5Gi and 1.5Ti are whole numbers of bytes that the API server holds in a decimal form, for which
			// isInteger() of the quantity library is false.
			for _, memory := range []any{"2Gi", "2048Mi", "2147483648", int64(2147483648), "2.5Gi", "1.5Ti", "3G",
				"3Gi", "64Gi", "1Ti", "2147483648000m"} {
				It(fmt.Sprintf("%s is accepted with the memory %v (%T), and keeps it as it is written",
					kind.claims, memory, memory), func() {
					kind.expectStored(map[string]any{"cpus": int64(1), "memory": memory},
						map[string]any{"cpus": int64(1), "memory": memory})
				})
			}

			for _, cpus := range []int64{1, 2, 64} {
				It(fmt.Sprintf("%s is accepted with %d virtual CPUs", kind.claims, cpus), func() {
					kind.expectStored(map[string]any{"cpus": cpus, "memory": "4Gi"},
						map[string]any{"cpus": cpus, "memory": "4Gi"})
				})
			}

			It(kind.claims+" gets one virtual CPU and 2Gi in an empty size", func() {
				kind.expectStored(map[string]any{}, map[string]any{"cpus": int64(1), "memory": "2Gi"})
			})

			It(kind.claims+" gets 2Gi when the size has only virtual CPUs, and the rules accept the default", func() {
				kind.expectStored(map[string]any{"cpus": int64(4)}, map[string]any{"cpus": int64(4), "memory": "2Gi"})
			})

			It(kind.claims+" gets one virtual CPU when the size has only the memory", func() {
				kind.expectStored(map[string]any{"memory": "8Gi"}, map[string]any{"cpus": int64(1), "memory": "8Gi"})
			})

			It(kind.claims+" is created without a size, and is stored and read without one", func() {
				object := kind.newObject(kind.spec(nil))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				got, found := kind.stored(object)
				Expect(found).To(BeFalse(), "the API server wrote the size %v into the object", got)

				By("updating the object without a change of the size")
				stored := &unstructured.Unstructured{}
				stored.SetGroupVersionKind(object.GroupVersionKind())
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
				stored.SetLabels(map[string]string{"example.com/touched": "true"})
				Expect(k8sClient.Update(ctx, stored)).To(Succeed())
				got, found = kind.stored(object)
				Expect(found).To(BeFalse(), "the API server wrote the size %v into the object", got)
			})

			It(kind.claims+" is updated to set, enlarge, shrink, write out the default, and remove the size", func() {
				object := kind.newObject(kind.spec(nil))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())

				for _, step := range []struct {
					name           string
					virtualMachine map[string]any
					want           map[string]any
				}{
					{name: "setting it", virtualMachine: map[string]any{"cpus": int64(2), "memory": "4Gi"},
						want: map[string]any{"cpus": int64(2), "memory": "4Gi"}},
					{name: "enlarging the memory", virtualMachine: map[string]any{"cpus": int64(2), "memory": "8Gi"},
						want: map[string]any{"cpus": int64(2), "memory": "8Gi"}},
					{name: "enlarging the virtual CPUs", virtualMachine: map[string]any{"cpus": int64(4), "memory": "8Gi"},
						want: map[string]any{"cpus": int64(4), "memory": "8Gi"}},
					{name: "shrinking both", virtualMachine: map[string]any{"cpus": int64(1), "memory": "3Gi"},
						want: map[string]any{"cpus": int64(1), "memory": "3Gi"}},
					{name: "shrinking to the default size", virtualMachine: map[string]any{"memory": "2Gi"},
						want: map[string]any{"cpus": int64(1), "memory": "2Gi"}},
					{name: "writing the default size another way", virtualMachine: map[string]any{"memory": "2048Mi"},
						want: map[string]any{"cpus": int64(1), "memory": "2048Mi"}},
					{name: "removing it"},
					{name: "setting it again", virtualMachine: map[string]any{"memory": "16Gi"},
						want: map[string]any{"cpus": int64(1), "memory": "16Gi"}},
					{name: "removing it again"},
				} {
					By(step.name)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
					object.Object["spec"] = kind.spec(step.virtualMachine)
					Expect(k8sClient.Update(ctx, object)).To(Succeed())
					got, found := kind.stored(object)
					if step.want == nil {
						Expect(found).To(BeFalse(), "the size is still %v", got)
					} else {
						Expect(found).To(BeTrue(), "the API server dropped the size")
						Expect(got).To(Equal(step.want))
					}
				}
			})
		})
	}
})
