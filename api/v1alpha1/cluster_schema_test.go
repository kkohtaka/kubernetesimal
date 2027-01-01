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

// These tests claim CLUSTER-001 to CLUSTER-010, CLUSTER-110, and CLUSTER-111 of docs/specs/cluster/spec.md. Every one
// of them also claims CLUSTER-012 or CLUSTER-114, which say that the others hold while the operator is not running: in
// this suite it never runs.
//
// The objects are built as unstructured data, so that a test decides which fields the request contains.

var clusterSequence int

// newClusterObjectNamed returns a Cluster object with the given name and spec. A nil spec leaves the spec out.
func newClusterObjectNamed(name string, spec map[string]any) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GroupVersion.String(),
		"kind":       "Cluster",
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

// newClusterObjectInNewNamespace returns a Cluster object with the given name and spec in a namespace of its own, so
// that a name that several tests use does not collide.
func newClusterObjectInNewNamespace(name string, spec map[string]any) *unstructured.Unstructured {
	object := newClusterObjectNamed(name, spec)
	object.SetNamespace(newClusterNamespace())
	return object
}

// newClusterObject returns a Cluster object with a short name of its own and the given spec.
func newClusterObject(spec map[string]any) *unstructured.Unstructured {
	clusterSequence++
	return newClusterObjectNamed(fmt.Sprintf("c%d", clusterSequence), spec)
}

// validClusterSpec returns a spec that sets every field that has a default or a rule, with one node pool.
func validClusterSpec() map[string]any {
	return map[string]any{
		"version": "v1.37.0",
		"network": map[string]any{
			"serviceCIDR": "10.128.0.0/16",
			"podCIDR":     "10.244.0.0/16",
			"plugin":      "Cilium",
		},
		"etcd": map[string]any{
			"version":   "3.7.5",
			"replicas":  int64(3),
			"bootImage": map[string]any{"containerDisk": map[string]any{"image": validImage}},
			"dataDisk":  map[string]any{"size": "4Gi"},
			"loginPasswordSecretKeySelector": map[string]any{
				"name": "login-password",
				"key":  "password",
			},
		},
		"controlPlane": map[string]any{"replicas": int64(2)},
		"nodePools": []any{
			map[string]any{
				"name":      "workers",
				"replicas":  int64(2),
				"bootImage": map[string]any{"containerDisk": map[string]any{"image": validImage}},
			},
		},
	}
}

// clusterSpecWith returns a valid spec with the field at the given path replaced, or removed when the value is nil.
// The path names fields of nested objects, such as "etcd", "replicas". An element of spec.nodePools is named by its
// index, as an int.
func clusterSpecWith(value any, path ...any) map[string]any {
	spec := validClusterSpec()
	setPath(spec, value, path...)
	return spec
}

// setPath replaces, or removes when the value is nil, the field at the path in a tree of unstructured data.
func setPath(tree any, value any, path ...any) {
	for i, step := range path {
		last := i == len(path)-1
		switch key := step.(type) {
		case string:
			fields := tree.(map[string]any)
			if last {
				if value == nil {
					delete(fields, key)
				} else {
					fields[key] = value
				}
				return
			}
			if _, ok := fields[key]; !ok {
				fields[key] = map[string]any{}
			}
			tree = fields[key]
		case int:
			items := tree.([]any)
			if last {
				items[key] = value
				return
			}
			tree = items[key]
		default:
			panic(fmt.Sprintf("a step of a path is a string or an int, not %T", step))
		}
	}
}

// expectClusterRejectedOnCreateAndUpdate expects that a Cluster object with the given spec can neither be created,
// nor be the result of updating a valid object, with an error that names the given field. A nil spec leaves the spec
// out of both requests. On update of a field that cannot be changed, a cause on the field that only says so does not
// count.
func expectClusterRejectedOnCreateAndUpdate(spec map[string]any, field string) {
	By("creating the object")
	expectRejected(k8sClient.Create(ctx, newClusterObject(spec)), field)

	By("updating an object to it")
	object := newClusterObject(validClusterSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	if spec == nil {
		delete(object.Object, "spec")
		expectRejected(k8sClient.Update(ctx, object), field)
		return
	}
	object.Object["spec"] = spec
	if clusterImmutableFields[field] {
		expectRejectedByValueRule(k8sClient.Update(ctx, object), field)
		return
	}
	expectRejected(k8sClient.Update(ctx, object), field)
}

// clusterImmutableFields are the fields of a Cluster object that an update cannot change (CLUSTER-003, CLUSTER-111).
// spec.version can be changed since the revision of issue #739 (CLUSTER-002, CLUSTER-170 to CLUSTER-173).
var clusterImmutableFields = map[string]bool{
	"spec.network.serviceCIDR": true,
	"spec.network.podCIDR":     true,
	"spec.network.plugin":      true,
}

// expectClusterAcceptedOnCreateAndUpdate expects that a Cluster object with the given spec can be created, and be the
// result of updating a valid object.
func expectClusterAcceptedOnCreateAndUpdate(spec map[string]any) {
	By("creating the object")
	ExpectWithOffset(1, k8sClient.Create(ctx, newClusterObject(spec))).To(Succeed())

	By("updating an object to it")
	object := newClusterObject(validClusterSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = spec
	ExpectWithOffset(1, k8sClient.Update(ctx, object)).To(Succeed())
}

// clusterUpdate creates a valid Cluster object, changes the field at the path to the value, and returns the
// error of the update.
func clusterUpdate(value any, path ...any) error {
	object := newClusterObject(validClusterSpec())
	ExpectWithOffset(2, k8sClient.Create(ctx, object)).To(Succeed())
	setPath(object.Object["spec"], value, path...)
	return k8sClient.Update(ctx, object)
}

// getClusterSpec returns the spec of the stored copy of a Cluster object.
func getClusterSpec(object *unstructured.Unstructured) map[string]any {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	spec, ok := stored.Object["spec"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "the stored object has no spec")
	return spec
}

// nodePool returns an entry of spec.nodePools with the given name and a valid boot image.
func nodePool(name string) map[string]any {
	return map[string]any{
		"name":      name,
		"bootImage": map[string]any{"containerDisk": map[string]any{"image": validImage}},
	}
}

// nodePools returns entries of spec.nodePools with the given names.
func nodePools(names ...string) []any {
	pools := make([]any, 0, len(names))
	for _, name := range names {
		pools = append(pools, nodePool(name))
	}
	return pools
}

const (
	// The words that the two errors of CLUSTER-001 are told apart by.
	clusterNameLengthMessage = "at most 53 characters"
	clusterNameFormMessage   = "lower-case letters, digits, and hyphens"
	// The words of the error of CLUSTER-009 about the length of the name of a NodePool object.
	clusterNodePoolNameLengthMessage = "longer than 40 characters"
)

var _ = Describe("A Cluster object, while the operator is not running", func() {
	It("[CLUSTER-001] [CLUSTER-002] [CLUSTER-003] [CLUSTER-004] [CLUSTER-005] [CLUSTER-006] [CLUSTER-007] "+
		"[CLUSTER-008] [CLUSTER-009] [CLUSTER-010] [CLUSTER-012] is accepted as in the example of the specification, "+
		"and keeps every value that it is created with", func() {
		object := newClusterObjectNamed("sample", validClusterSpec())
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		spec := getClusterSpec(object)
		Expect(spec).To(HaveKeyWithValue("version", "v1.37.0"))
		Expect(spec).To(HaveKeyWithValue("etcd", And(
			HaveKeyWithValue("version", "3.7.5"),
			HaveKeyWithValue("replicas", BeEquivalentTo(3)),
		)))
		Expect(spec).To(HaveKeyWithValue("controlPlane", HaveKeyWithValue("replicas", BeEquivalentTo(2))))
		Expect(spec).To(HaveKeyWithValue("nodePools", ConsistOf(HaveKeyWithValue("replicas", BeEquivalentTo(2)))))
	})

	Describe("[CLUSTER-001] [CLUSTER-012] with a name that is too long or not of the allowed form", func() {
		for _, length := range []int{54, 63, 100} {
			It(fmt.Sprintf("[CLUSTER-001] [CLUSTER-012] is rejected with a name of %d characters, which the error "+
				"says", length), func() {
				err := k8sClient.Create(ctx, newClusterObjectNamed(strings.Repeat("a", length),
					clusterSpecWith(nil, "nodePools")))
				expectInvalidWithMessage(err, clusterNameLengthMessage)
				Expect(err.Error()).NotTo(ContainSubstring(clusterNameFormMessage))
			})
		}

		for _, name := range []string{"1cluster", "-cluster", "cluster-", "my.cluster", "a.b"} {
			It(fmt.Sprintf("[CLUSTER-001] [CLUSTER-012] is rejected with the name %q, which the error says", name),
				func() {
					err := k8sClient.Create(ctx, newClusterObjectNamed(name, validClusterSpec()))
					expectInvalidWithMessage(err, clusterNameFormMessage)
					Expect(err.Error()).NotTo(ContainSubstring(clusterNameLengthMessage))
				})
		}

		for _, name := range []string{"a", "cluster", "my-cluster-1", strings.Repeat("a", 53)} {
			It(fmt.Sprintf("[CLUSTER-001] [CLUSTER-012] is accepted with the name %q", name), func() {
				spec := validClusterSpec()
				if len(name) > 38 {
					delete(spec, "nodePools")
				}
				Expect(k8sClient.Create(ctx, newClusterObjectInNewNamespace(name, spec))).To(Succeed())
			})
		}
	})

	Describe("[CLUSTER-002] [CLUSTER-012] with a version that is missing, not of the form vMAJOR.MINOR.PATCH, or "+
		"changed", func() {
		It("[CLUSTER-002] [CLUSTER-012] is rejected without a version", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "version"), "spec.version")
		})

		It("[CLUSTER-002] [CLUSTER-012] is rejected without a spec, with an error that names spec.version", func() {
			expectClusterRejectedOnCreateAndUpdate(nil, "spec.version")
		})

		for _, version := range []string{"", "1.37.0", "V1.37.0", "v1.37", "v1.37.0.1", "v1.37.0-rc.1", "v01.37.0"} {
			It(fmt.Sprintf("[CLUSTER-002] [CLUSTER-012] is rejected with the version %q", version), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(version, "version"), "spec.version")
			})
		}

		for _, version := range []string{"v1.37.0", "v1.0.0", "v0.0.0", "v10.200.3000"} {
			It(fmt.Sprintf("[CLUSTER-002] [CLUSTER-012] is accepted with the version %q", version), func() {
				Expect(k8sClient.Create(ctx, newClusterObject(clusterSpecWith(version, "version")))).To(Succeed())
			})
		}

		It("[CLUSTER-002] [CLUSTER-173] [CLUSTER-012] accepts an update that changes spec.version to another patch "+
			"version while status.version is not set, and keeps it", func() {
			object := newClusterObject(validClusterSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			setPath(object.Object["spec"], "v1.37.1", "version")
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getClusterSpec(object)).To(HaveKeyWithValue("version", "v1.37.1"))
		})

		It("[CLUSTER-002] [CLUSTER-172] [CLUSTER-012] rejects an update that changes the minor version of spec.version "+
			"while status.version is not set, with an error that names it", func() {
			expectRejected(clusterUpdate("v1.38.0", "version"), "spec.version")
		})
	})

	Describe("[CLUSTER-003] [CLUSTER-012] with ranges of addresses that are missing, not accepted, overlapping, or "+
		"changed", func() {
		for _, field := range []string{"serviceCIDR", "podCIDR"} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is rejected without spec.network.%s", field), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "network", field),
					"spec.network."+field)
			})
		}

		It("[CLUSTER-003] [CLUSTER-012] is rejected without spec.network, with an error that names it", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "network"), "spec.network")
		})

		for _, cidr := range []string{
			"", "10.96.0.0", "10.96.0.0/11", "10.96.0.0/29", "10.96.0.1/16", "fd00::/108", "10.96.0.0/16 ",
		} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is rejected with the Service range %q", cidr), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(cidr, "network", "serviceCIDR"),
					"spec.network.serviceCIDR")
			})
		}

		for _, cidr := range []string{"10.96.0.0/12", "10.128.0.0/16", "10.96.0.0/28"} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is accepted with the Service range %q", cidr), func() {
				Expect(k8sClient.Create(ctx, newClusterObject(clusterSpecWith(cidr, "network", "serviceCIDR")))).
					To(Succeed())
			})
		}

		for _, cidr := range []string{
			"", "10.244.0.0", "10.0.0.0/7", "10.244.0.0/23", "10.244.0.1/16", "fd00::/48", "10.244.0.0/16 ",
		} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is rejected with the Pod range %q", cidr), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(cidr, "network", "podCIDR"),
					"spec.network.podCIDR")
			})
		}

		for _, cidr := range []string{"10.0.0.0/8", "10.244.0.0/16", "192.168.0.0/22"} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is accepted with the Pod range %q", cidr), func() {
				spec := clusterSpecWith(cidr, "network", "podCIDR")
				setPath(spec, "172.16.0.0/16", "network", "serviceCIDR")
				Expect(k8sClient.Create(ctx, newClusterObject(spec))).To(Succeed())
			})
		}

		for _, ranges := range []struct{ serviceCIDR, podCIDR string }{
			{"10.96.0.0/16", "10.96.0.0/16"},
			{"10.96.0.0/16", "10.0.0.0/8"},
			{"10.0.0.0/12", "10.8.0.0/16"},
		} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] is rejected with the Service range %s and the Pod range %s, "+
				"which overlap", ranges.serviceCIDR, ranges.podCIDR), func() {
				spec := clusterSpecWith(ranges.serviceCIDR, "network", "serviceCIDR")
				setPath(spec, ranges.podCIDR, "network", "podCIDR")
				err := k8sClient.Create(ctx, newClusterObject(spec))
				expectRejected(err, "spec.network.podCIDR")
				Expect(err.Error()).To(ContainSubstring("overlaps"))
			})
		}

		for _, change := range []struct{ field, value string }{
			{"serviceCIDR", "10.129.0.0/16"},
			{"podCIDR", "10.245.0.0/16"},
		} {
			It(fmt.Sprintf("[CLUSTER-003] [CLUSTER-012] rejects an update that changes spec.network.%s, with an "+
				"error that names it", change.field), func() {
				expectRejected(clusterUpdate(change.value, "network", change.field), "spec.network."+change.field)
			})
		}
	})

	Describe("[CLUSTER-110] [CLUSTER-111] [CLUSTER-114] with a network plugin that is missing, not one of the "+
		"values, or changed", func() {
		It("[CLUSTER-110] [CLUSTER-114] is rejected without spec.network.plugin, which has no default", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "network", "plugin"), "spec.network.plugin")
		})

		for _, plugin := range []string{"", "cilium", "CILIUM", "none", "Calico", "Flannel", "Cilium "} {
			It(fmt.Sprintf("[CLUSTER-110] [CLUSTER-114] is rejected with the network plugin %q, with an error that "+
				"names spec.network.plugin", plugin), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(plugin, "network", "plugin"),
					"spec.network.plugin")
			})
		}

		for _, plugin := range []string{"Cilium", "None"} {
			It(fmt.Sprintf("[CLUSTER-110] [CLUSTER-114] is accepted with the network plugin %s, and keeps it", plugin),
				func() {
					object := newClusterObject(clusterSpecWith(plugin, "network", "plugin"))
					Expect(k8sClient.Create(ctx, object)).To(Succeed())
					Expect(getClusterSpec(object)).To(HaveKeyWithValue("network",
						HaveKeyWithValue("plugin", plugin)))
				})
		}

		for _, change := range []struct{ from, to string }{{"Cilium", "None"}, {"None", "Cilium"}} {
			It(fmt.Sprintf("[CLUSTER-111] [CLUSTER-114] rejects an update that changes spec.network.plugin from %s "+
				"to %s, with an error that names it", change.from, change.to), func() {
				object := newClusterObject(clusterSpecWith(change.from, "network", "plugin"))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				setPath(object.Object["spec"], change.to, "network", "plugin")
				expectRejected(k8sClient.Update(ctx, object), "spec.network.plugin")
				Expect(getClusterSpec(object)).To(HaveKeyWithValue("network",
					HaveKeyWithValue("plugin", change.from)))
			})
		}

		It("[CLUSTER-111] [CLUSTER-114] accepts an update that keeps spec.network.plugin and changes another field",
			func() {
				Expect(clusterUpdate(int64(5), "etcd", "replicas")).To(Succeed())
			})
	})

	Describe("[CLUSTER-004] [CLUSTER-012] with a version of etcd", func() {
		It("[CLUSTER-004] [CLUSTER-012] is rejected without spec.etcd.version, which has no default", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "etcd", "version"), "spec.etcd.version")
		})

		It("[CLUSTER-004] [CLUSTER-012] is rejected without spec.etcd, with an error that names it", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "etcd"), "spec.etcd")
		})

		for _, version := range []string{"", "v3.7.5", "3.7", "3.4.20", "3.5.38", "3.6.19", "3.7.6", "3.8.0"} {
			It(fmt.Sprintf("[CLUSTER-004] [CLUSTER-012] is rejected with the version %q, which is not supported",
				version), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(version, "etcd", "version"),
					"spec.etcd.version")
			})
		}

		for _, version := range []string{"3.5.0", "3.5.1", "3.5.37", "3.6.0", "3.6.18", "3.7.0", "3.7.5"} {
			It(fmt.Sprintf("[CLUSTER-004] [CLUSTER-012] is accepted with the supported version %s, on create and "+
				"update", version), func() {
				By("creating the object")
				Expect(k8sClient.Create(ctx, newClusterObject(clusterSpecWith(version, "etcd", "version")))).
					To(Succeed())

				// The update starts from another patch version of the same minor version, because CLUSTER-154
				// rejects a change of the minor version while the object has no status.etcdVersion, as here.
				By("updating an object to it")
				object := newClusterObject(clusterSpecWith(otherPatchVersion(version), "etcd", "version"))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				object.Object["spec"] = clusterSpecWith(version, "etcd", "version")
				Expect(k8sClient.Update(ctx, object)).To(Succeed())
			})
		}
	})

	Describe("[CLUSTER-005] [CLUSTER-012] with the numbers of replicas of etcd and of the control plane", func() {
		It("[CLUSTER-005] [CLUSTER-012] gets one member of etcd when it is created without spec.etcd.replicas",
			func() {
				object := newClusterObject(clusterSpecWith(nil, "etcd", "replicas"))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				Expect(getClusterSpec(object)).To(HaveKeyWithValue("etcd",
					HaveKeyWithValue("replicas", BeEquivalentTo(1))))
			})

		It("[CLUSTER-005] [CLUSTER-012] gets one replica of the control plane when it is created without "+
			"spec.controlPlane", func() {
			object := newClusterObject(clusterSpecWith(nil, "controlPlane"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			Expect(getClusterSpec(object)).To(HaveKeyWithValue("controlPlane",
				HaveKeyWithValue("replicas", BeEquivalentTo(1))))
		})

		It("[CLUSTER-005] [CLUSTER-012] gets one replica of the control plane when it is created without "+
			"spec.controlPlane.replicas", func() {
			object := newClusterObject(clusterSpecWith(map[string]any{}, "controlPlane"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			Expect(getClusterSpec(object)).To(HaveKeyWithValue("controlPlane",
				HaveKeyWithValue("replicas", BeEquivalentTo(1))))
		})

		for _, path := range [][]any{{"etcd", "replicas"}, {"controlPlane", "replicas"}} {
			field := fmt.Sprintf("spec.%s.%s", path[0], path[1])
			for _, replicas := range []int64{0, -1} {
				It(fmt.Sprintf("[CLUSTER-005] [CLUSTER-012] is rejected with %d in %s", replicas, field), func() {
					expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(replicas, path...), field)
				})
			}

			It(fmt.Sprintf("[CLUSTER-005] [CLUSTER-012] is accepted with 1 and with 5 in %s, on create and update",
				field), func() {
				expectClusterAcceptedOnCreateAndUpdate(clusterSpecWith(int64(1), path...))
				expectClusterAcceptedOnCreateAndUpdate(clusterSpecWith(int64(5), path...))
			})
		}
	})

	Describe("[CLUSTER-006] [CLUSTER-012] with the boot image of etcd", func() {
		It("[CLUSTER-006] [CLUSTER-012] is rejected without spec.etcd.bootImage", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "etcd", "bootImage"), "spec.etcd.bootImage")
		})

		for _, bootImage := range []struct {
			description string
			value       map[string]any
			field       string
		}{
			{"neither source", map[string]any{}, "spec.etcd.bootImage"},
			{"both sources", map[string]any{
				"containerDisk":         map[string]any{"image": validImage},
				"persistentVolumeClaim": map[string]any{"name": "boot-image"},
			}, "spec.etcd.bootImage"},
			{"a containerDisk by tag", map[string]any{
				"containerDisk": map[string]any{"image": "quay.io/containerdisks/ubuntu:26.04"},
			}, "spec.etcd.bootImage.containerDisk.image"},
			{"a containerDisk without an image", map[string]any{
				"containerDisk": map[string]any{},
			}, "spec.etcd.bootImage.containerDisk.image"},
			{"a containerDisk with an image of more than 512 characters", map[string]any{
				"containerDisk": map[string]any{
					"image": "quay.io/" + strings.Repeat("a", 512) + "@sha256:" + digest,
				},
			}, "spec.etcd.bootImage.containerDisk.image"},
			{"a PersistentVolumeClaim without a name", map[string]any{
				"persistentVolumeClaim": map[string]any{},
			}, "spec.etcd.bootImage.persistentVolumeClaim.name"},
			{"a PersistentVolumeClaim with an empty name", map[string]any{
				"persistentVolumeClaim": map[string]any{"name": ""},
			}, "spec.etcd.bootImage.persistentVolumeClaim.name"},
		} {
			It(fmt.Sprintf("[CLUSTER-006] [CLUSTER-012] is rejected with %s", bootImage.description), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(bootImage.value, "etcd", "bootImage"),
					bootImage.field)
			})
		}

		for _, bootImage := range []map[string]any{
			{"containerDisk": map[string]any{"image": "quay.io/containerdisks/fedora@sha256:" + digest}},
			{"persistentVolumeClaim": map[string]any{"name": "boot-image"}},
		} {
			It(fmt.Sprintf("[CLUSTER-006] [CLUSTER-012] is accepted with %v, on create and update", bootImage),
				func() {
					expectClusterAcceptedOnCreateAndUpdate(clusterSpecWith(bootImage, "etcd", "bootImage"))
				})
		}
	})

	Describe("[CLUSTER-007] [CLUSTER-012] with the data disk and the login password of etcd", func() {
		for _, dataDisk := range []struct {
			description string
			value       map[string]any
			field       string
		}{
			{"without a size", map[string]any{}, "spec.etcd.dataDisk.size"},
			{"with a size that is not a quantity", map[string]any{"size": "four"}, "spec.etcd.dataDisk.size"},
			{"with a size of less than 1Gi", map[string]any{"size": "1023Mi"}, "spec.etcd.dataDisk.size"},
			{"with an empty storage class", map[string]any{"size": "4Gi", "storageClassName": ""},
				"spec.etcd.dataDisk.storageClassName"},
			{"with a storage class of more than 253 characters",
				map[string]any{"size": "4Gi", "storageClassName": strings.Repeat("a", 254)},
				"spec.etcd.dataDisk.storageClassName"},
		} {
			It(fmt.Sprintf("[CLUSTER-007] [CLUSTER-012] is rejected with a data disk %s", dataDisk.description),
				func() {
					expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(dataDisk.value, "etcd", "dataDisk"),
						dataDisk.field)
				})
		}

		It("[CLUSTER-007] [CLUSTER-012] is accepted without spec.etcd.dataDisk and without "+
			"spec.etcd.loginPasswordSecretKeySelector", func() {
			spec := clusterSpecWith(nil, "etcd", "dataDisk")
			setPath(spec, nil, "etcd", "loginPasswordSecretKeySelector")
			Expect(k8sClient.Create(ctx, newClusterObject(spec))).To(Succeed())
		})

		for _, change := range []struct {
			description string
			field       string
			value       any
		}{
			{"removes the data disk", "dataDisk", nil},
			{"changes the data disk", "dataDisk", map[string]any{"size": "1Gi", "storageClassName": "fast"}},
			{"removes the login password", "loginPasswordSecretKeySelector", nil},
			{"changes the login password", "loginPasswordSecretKeySelector",
				map[string]any{"name": "other", "key": "secret"}},
		} {
			It(fmt.Sprintf("[CLUSTER-007] [CLUSTER-012] accepts an update that %s", change.description), func() {
				Expect(clusterUpdate(change.value, "etcd", change.field)).To(Succeed())
			})
		}

		for _, field := range []string{"dataDisk", "loginPasswordSecretKeySelector"} {
			It(fmt.Sprintf("[CLUSTER-007] [CLUSTER-012] accepts an update that sets spec.etcd.%s", field), func() {
				spec := validClusterSpec()
				value := spec["etcd"].(map[string]any)[field]
				object := newClusterObject(clusterSpecWith(nil, "etcd", field))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				setPath(object.Object["spec"], value, "etcd", field)
				Expect(k8sClient.Update(ctx, object)).To(Succeed())
			})
		}
	})

	Describe("[CLUSTER-008] [CLUSTER-012] with a list of node pools", func() {
		It("[CLUSTER-008] [CLUSTER-012] is accepted without spec.nodePools", func() {
			Expect(k8sClient.Create(ctx, newClusterObject(clusterSpecWith(nil, "nodePools")))).To(Succeed())
		})

		It("[CLUSTER-008] [CLUSTER-012] is accepted with an empty spec.nodePools", func() {
			Expect(k8sClient.Create(ctx, newClusterObject(clusterSpecWith([]any{}, "nodePools")))).To(Succeed())
		})

		It("[CLUSTER-008] [CLUSTER-012] is accepted with 32 node pools, on create and update", func() {
			names := make([]string, 32)
			for i := range names {
				names[i] = fmt.Sprintf("p%d", i)
			}
			expectClusterAcceptedOnCreateAndUpdate(clusterSpecWith(nodePools(names...), "nodePools"))
		})

		It("[CLUSTER-008] [CLUSTER-012] is rejected with 33 node pools", func() {
			names := make([]string, 33)
			for i := range names {
				names[i] = fmt.Sprintf("p%d", i)
			}
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nodePools(names...), "nodePools"),
				"spec.nodePools")
		})

		It("[CLUSTER-008] [CLUSTER-012] is rejected with two node pools of the same name", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nodePools("a", "b", "a"), "nodePools"),
				"spec.nodePools")
		})

		It("[CLUSTER-008] [CLUSTER-012] accepts an update that adds and removes node pools", func() {
			object := newClusterObject(clusterSpecWith(nodePools("a", "b"), "nodePools"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			object.Object["spec"].(map[string]any)["nodePools"] = nodePools("b", "c", "d")
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			delete(object.Object["spec"].(map[string]any), "nodePools")
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
		})
	})

	Describe("[CLUSTER-009] [CLUSTER-012] with the name of a node pool", func() {
		It("[CLUSTER-009] [CLUSTER-012] is rejected with an entry without a name, with an error that names the "+
			"entry", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "nodePools", 0, "name"),
				"spec.nodePools[0].name")
		})

		for _, name := range []string{"", "Workers", "-workers", "workers-", "work.ers", "work_ers", "wörkers"} {
			It(fmt.Sprintf("[CLUSTER-009] [CLUSTER-012] is rejected with the name %q, with an error that names the "+
				"entry", name), func() {
				spec := clusterSpecWith(nodePools("first", name), "nodePools")
				expectClusterRejectedOnCreateAndUpdate(spec, "spec.nodePools[1].name")
			})
		}

		It("[CLUSTER-009] [CLUSTER-012] is rejected when <cluster>-<name> is longer than 40 characters, with an "+
			"error that names the entry and says why", func() {
			cluster := strings.Repeat("c", 20)
			pool := strings.Repeat("p", 20)
			spec := clusterSpecWith(nodePools("first", pool), "nodePools")

			err := k8sClient.Create(ctx, newClusterObjectNamed(cluster, spec))
			expectRejected(err, "spec.nodePools")
			Expect(err.Error()).To(ContainSubstring(pool))
			Expect(err.Error()).To(ContainSubstring(clusterNodePoolNameLengthMessage))
			Expect(err.Error()).NotTo(ContainSubstring("first"))

			By("updating an object to it")
			object := newClusterObjectInNewNamespace(cluster, clusterSpecWith(nodePools("first"), "nodePools"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			object.Object["spec"] = spec
			err = k8sClient.Update(ctx, object)
			expectRejected(err, "spec.nodePools")
			Expect(err.Error()).To(ContainSubstring(pool))
			Expect(err.Error()).To(ContainSubstring(clusterNodePoolNameLengthMessage))
		})

		It("[CLUSTER-009] [CLUSTER-012] is rejected with a pool of any name when the name of the cluster has more "+
			"than 38 characters", func() {
			err := k8sClient.Create(ctx, newClusterObjectNamed(strings.Repeat("c", 39),
				clusterSpecWith(nodePools("a"), "nodePools")))
			expectRejected(err, "spec.nodePools")
			Expect(err.Error()).To(ContainSubstring(clusterNodePoolNameLengthMessage))
		})

		for _, names := range []struct{ cluster, pool string }{
			{strings.Repeat("c", 20), strings.Repeat("p", 19)},
			{strings.Repeat("c", 38), "p"},
			{"c", strings.Repeat("p", 38)},
			{"c", "0"},
			{"c", "1-workers"},
		} {
			It(fmt.Sprintf("[CLUSTER-009] [CLUSTER-012] is accepted with the pool %q of the cluster %q", names.pool,
				names.cluster), func() {
				Expect(k8sClient.Create(ctx, newClusterObjectInNewNamespace(names.cluster,
					clusterSpecWith(nodePools(names.pool), "nodePools")))).To(Succeed())
			})
		}
	})

	Describe("[CLUSTER-010] [CLUSTER-012] with the replicas and the boot image of a node pool", func() {
		It("[CLUSTER-010] [CLUSTER-012] gets one node in an entry that is created without replicas", func() {
			object := newClusterObject(clusterSpecWith(nodePools("workers"), "nodePools"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			Expect(getClusterSpec(object)).To(HaveKeyWithValue("nodePools",
				ConsistOf(HaveKeyWithValue("replicas", BeEquivalentTo(1)))))
		})

		for _, replicas := range []int64{-1, -5} {
			It(fmt.Sprintf("[CLUSTER-010] [CLUSTER-012] is rejected with %d replicas in an entry", replicas), func() {
				expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(replicas, "nodePools", 0, "replicas"),
					"spec.nodePools[0].replicas")
			})
		}

		It("[CLUSTER-010] [CLUSTER-012] is accepted with zero replicas in an entry, on create and update", func() {
			expectClusterAcceptedOnCreateAndUpdate(clusterSpecWith(int64(0), "nodePools", 0, "replicas"))
		})

		It("[CLUSTER-010] [CLUSTER-012] is rejected with an entry without a boot image", func() {
			expectClusterRejectedOnCreateAndUpdate(clusterSpecWith(nil, "nodePools", 0, "bootImage"),
				"spec.nodePools[0].bootImage")
		})

		for _, bootImage := range []struct {
			description string
			value       map[string]any
			field       string
		}{
			{"neither source", map[string]any{}, "spec.nodePools[0].bootImage"},
			{"both sources", map[string]any{
				"containerDisk":         map[string]any{"image": validImage},
				"persistentVolumeClaim": map[string]any{"name": "node-image"},
			}, "spec.nodePools[0].bootImage"},
			{"a containerDisk by tag", map[string]any{
				"containerDisk": map[string]any{"image": "ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0"},
			}, "spec.nodePools[0].bootImage.containerDisk.image"},
			{"a PersistentVolumeClaim with an empty name", map[string]any{
				"persistentVolumeClaim": map[string]any{"name": ""},
			}, "spec.nodePools[0].bootImage.persistentVolumeClaim.name"},
		} {
			It(fmt.Sprintf("[CLUSTER-010] [CLUSTER-012] is rejected with an entry with %s", bootImage.description),
				func() {
					expectClusterRejectedOnCreateAndUpdate(
						clusterSpecWith(bootImage.value, "nodePools", 0, "bootImage"), bootImage.field)
				})
		}

		It("[CLUSTER-010] [CLUSTER-012] accepts an update that changes the replicas and the boot image of an entry",
			func() {
				object := newClusterObject(validClusterSpec())
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				setPath(object.Object["spec"], int64(7), "nodePools", 0, "replicas")
				setPath(object.Object["spec"], map[string]any{
					"persistentVolumeClaim": map[string]any{"name": "node-image"},
				}, "nodePools", 0, "bootImage")
				Expect(k8sClient.Update(ctx, object)).To(Succeed())
			})
	})
})

// expectInvalidWithMessage expects that a request was refused as invalid, with an error that says the given words.
func expectInvalidWithMessage(err error, message string) {
	ExpectWithOffset(1, expectInvalid(err)).To(Succeed())
	ExpectWithOffset(1, err.Error()).To(ContainSubstring(message))
}
