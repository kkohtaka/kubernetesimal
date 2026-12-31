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
	"errors"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim CP-001 to CP-008 and CP-110 to CP-113 of docs/specs/controlplane/spec.md. Every one of them also
// claims CP-007 or CP-113, which say that the others hold while the operator is not running: in this suite it never
// runs.
//
// The objects are built as unstructured data, so that a test decides which fields the request contains.

var controlPlaneSequence int

// newControlPlaneObjectNamed returns a ControlPlane object with the given name and spec.
func newControlPlaneObjectNamed(name string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GroupVersion.String(),
		"kind":       "ControlPlane",
		"metadata": map[string]any{
			"namespace": "default",
			"name":      name,
		},
		"spec": spec,
	}}
}

// newControlPlaneObject returns a ControlPlane object with a name of its own and the given spec.
func newControlPlaneObject(spec map[string]any) *unstructured.Unstructured {
	controlPlaneSequence++
	return newControlPlaneObjectNamed(fmt.Sprintf("control-plane-%d", controlPlaneSequence), spec)
}

// validControlPlaneSpec returns a spec that sets every field that has a default or a rule.
func validControlPlaneSpec() map[string]any {
	return map[string]any{
		"version":  "v1.37.0",
		"replicas": int64(3),
		"etcdRef":  map[string]any{"name": "example"},
		"network": map[string]any{
			"serviceCIDR": "10.96.0.0/16",
			"podCIDR":     "10.244.0.0/16",
			"plugin":      "Cilium",
		},
	}
}

// controlPlaneSpecWith returns a valid spec with one field replaced, or removed when the value is nil.
func controlPlaneSpecWith(field string, value any) map[string]any {
	spec := validControlPlaneSpec()
	if value == nil {
		delete(spec, field)
	} else {
		spec[field] = value
	}
	return spec
}

// controlPlaneSpecWithNetwork returns a valid spec with one field of spec.network replaced, or removed when the value
// is nil.
func controlPlaneSpecWithNetwork(field string, value any) map[string]any {
	spec := validControlPlaneSpec()
	network := spec["network"].(map[string]any)
	if value == nil {
		delete(network, field)
	} else {
		network[field] = value
	}
	return spec
}

// immutableFieldMessage is the end of the message of the rules of CP-006.
const immutableFieldMessage = "cannot be changed"

// expectRejectedByValueRule expects that a request was refused as invalid, with a cause on the given field that is not
// the rule of CP-006 or CP-112. An update that changes spec.version, spec.etcdRef, spec.network.serviceCIDR, or
// spec.network.podCIDR is rejected by that rule whatever the new value is, so only such a cause shows that the value
// itself was rejected.
func expectRejectedByValueRule(err error, field string) {
	ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
	var status apierrors.APIStatus
	ExpectWithOffset(1, errors.As(err, &status)).To(BeTrue(), "the error has no status: %v", err)
	details := status.Status().Details
	ExpectWithOffset(1, details).NotTo(BeNil(), "the error has no details: %v", err)
	var causes []string
	for _, cause := range details.Causes {
		if cause.Field == field && !strings.Contains(cause.Message, immutableFieldMessage) {
			causes = append(causes, cause.Message)
		}
	}
	ExpectWithOffset(1, causes).NotTo(BeEmpty(), "no cause on %s other than the rule of CP-006: %v", field, err)
}

// overlapMessage is what the error of CP-111 says.
const overlapMessage = "spec.network.podCIDR overlaps spec.network.serviceCIDR"

// expectOverlapRejected expects that a request was refused as invalid with the error of CP-111: a cause on
// spec.network.podCIDR that says that it overlaps spec.network.serviceCIDR.
func expectOverlapRejected(err error) {
	ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
	var status apierrors.APIStatus
	ExpectWithOffset(1, errors.As(err, &status)).To(BeTrue(), "the error has no status: %v", err)
	details := status.Status().Details
	ExpectWithOffset(1, details).NotTo(BeNil(), "the error has no details: %v", err)
	var causes []string
	for _, cause := range details.Causes {
		if cause.Field == "spec.network.podCIDR" && strings.Contains(cause.Message, overlapMessage) {
			causes = append(causes, cause.Message)
		}
	}
	ExpectWithOffset(1, causes).NotTo(BeEmpty(), "no cause on spec.network.podCIDR that says %q: %v", overlapMessage,
		err)
}

// controlPlaneSpecWithRanges returns a valid spec with the given Service range and Pod range.
func controlPlaneSpecWithRanges(serviceCIDR, podCIDR string) map[string]any {
	spec := validControlPlaneSpec()
	spec["network"] = map[string]any{"serviceCIDR": serviceCIDR, "podCIDR": podCIDR, "plugin": "Cilium"}
	return spec
}

// expectControlPlaneRejectedOnCreateAndUpdate expects that a ControlPlane object with the given spec can neither be
// created, nor be the result of updating a valid object, because of a rule on the value of the given field.
func expectControlPlaneRejectedOnCreateAndUpdate(spec map[string]any, field string) {
	By("creating the object")
	expectRejectedByValueRule(k8sClient.Create(ctx, newControlPlaneObject(spec)), field)

	By("updating an object to it")
	object := newControlPlaneObject(validControlPlaneSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = spec
	expectRejectedByValueRule(k8sClient.Update(ctx, object), field)
}

// getControlPlaneNetwork reads the stored spec.network of an object.
func getControlPlaneNetwork(object *unstructured.Unstructured) map[string]any {
	network, ok := getControlPlaneSpec(object)["network"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "the stored object has no spec.network")
	return network
}

// getControlPlaneSpec reads the stored spec of an object.
func getControlPlaneSpec(object *unstructured.Unstructured) map[string]any {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	spec, ok := stored.Object["spec"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "the stored object has no spec")
	return spec
}

const (
	// The words that the two errors of CP-008 are told apart by.
	nameLengthMessage = "at most 53 characters"
	nameFormMessage   = "lower-case letters, digits, and hyphens"
)

var _ = Describe("A ControlPlane object, while the operator is not running", func() {
	It("[CP-001] [CP-007] gets one replica when it is created without a number of replicas", func() {
		object := newControlPlaneObject(controlPlaneSpecWith("replicas", nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(1)))
	})

	It("[CP-001] [CP-007] keeps a number of replicas that it is created with", func() {
		object := newControlPlaneObject(validControlPlaneSpec())
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(3)))
	})

	Describe("[CP-002] [CP-007] with a version that is missing or not of the form vMAJOR.MINOR.PATCH", func() {
		It("[CP-002] [CP-007] is rejected without a version", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWith("version", nil), "spec.version")
		})

		for _, version := range []string{
			"",
			"1.37.0",
			"V1.37.0",
			"v1",
			"v1.37",
			"v1.37.0.1",
			"v1.37.x",
			"v1.37.0-rc.1",
			"v1.37.0-alpha",
			"v1.37.0+build.1",
			"v01.37.0",
			"v1.037.0",
			" v1.37.0",
			"v1.37.0 ",
			"latest",
		} {
			It(fmt.Sprintf("[CP-002] [CP-007] is rejected with the version %q", version), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWith("version", version), "spec.version")
			})
		}

		for _, version := range []string{"v1.37.0", "v0.0.0", "v10.20.30"} {
			It(fmt.Sprintf("[CP-002] [CP-007] is accepted with the version %q", version), func() {
				Expect(k8sClient.Create(ctx, newControlPlaneObject(controlPlaneSpecWith("version", version)))).
					To(Succeed())
			})
		}
	})

	Describe("[CP-003] [CP-007] with less than one replica", func() {
		for _, replicas := range []int64{0, -1} {
			It(fmt.Sprintf("[CP-003] [CP-007] is rejected with %d replicas", replicas), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWith("replicas", replicas), "spec.replicas")
			})
		}

		It("[CP-003] [CP-007] is accepted with one replica", func() {
			Expect(k8sClient.Create(ctx, newControlPlaneObject(controlPlaneSpecWith("replicas", int64(1))))).
				To(Succeed())
		})
	})

	Describe("[CP-004] [CP-007] without the name of the Etcd object", func() {
		// Without the reference there is no name that the error could name. It names the reference.
		It("[CP-004] [CP-007] is rejected without a reference", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWith("etcdRef", nil), "spec.etcdRef")
		})

		It("[CP-004] [CP-007] is rejected with a reference that has no name", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(
				controlPlaneSpecWith("etcdRef", map[string]any{}),
				"spec.etcdRef.name",
			)
		})

		It("[CP-004] [CP-007] is rejected with a reference that has an empty name", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(
				controlPlaneSpecWith("etcdRef", map[string]any{"name": ""}),
				"spec.etcdRef.name",
			)
		})
	})

	Describe("[CP-005] [CP-007] with a Service range that is missing or not an IPv4 network from /12 to /28", func() {
		It("[CP-005] [CP-007] is rejected without a Service range", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("serviceCIDR", nil),
				"spec.network.serviceCIDR")
		})

		for _, cidr := range []string{
			"",
			"10.96.0.0",
			"10.96.0.0/",
			"10.96.0.0/11",
			"10.0.0.0/8",
			"10.96.0.0/29",
			"10.96.0.0/32",
			"10.96.0.1/16",
			"10.96.128.0/16",
			"10.96.0.0/16/1",
			"10.96.0.256/24",
			"fd00::/108",
			"fd00:10:96::/112",
			" 10.96.0.0/16",
			"not-a-network",
		} {
			It(fmt.Sprintf("[CP-005] [CP-007] is rejected with the Service range %q", cidr), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("serviceCIDR", cidr),
					"spec.network.serviceCIDR")
			})
		}

		for _, cidr := range []string{"10.96.0.0/16", "10.96.0.0/12", "10.96.0.0/28", "192.168.10.0/24", "172.16.0.0/12"} {
			It(fmt.Sprintf("[CP-005] [CP-007] is accepted with the Service range %q", cidr), func() {
				Expect(k8sClient.Create(ctx, newControlPlaneObject(controlPlaneSpecWithNetwork("serviceCIDR", cidr)))).
					To(Succeed())
			})
		}
	})

	Describe("[CP-006] [CP-007] when an update changes a field that cannot be changed", func() {
		for _, change := range []struct {
			field string
			spec  map[string]any
		}{
			{field: "spec.etcdRef", spec: controlPlaneSpecWith("etcdRef", map[string]any{"name": "another"})},
			{field: "spec.network.serviceCIDR", spec: controlPlaneSpecWithNetwork("serviceCIDR", "10.97.0.0/16")},
		} {
			It(fmt.Sprintf("[CP-006] [CP-007] rejects a change of %s", change.field), func() {
				object := newControlPlaneObject(validControlPlaneSpec())
				Expect(k8sClient.Create(ctx, object)).To(Succeed())

				object.Object["spec"] = change.spec
				err := k8sClient.Update(ctx, object)
				expectRejected(err, change.field)
				Expect(err.Error()).To(ContainSubstring(change.field + " " + immutableFieldMessage))
			})
		}

		It("[CP-006] [CP-007] accepts a change of spec.version that CP-260 to CP-263 accept", func() {
			object := newControlPlaneObject(validControlPlaneSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			object.Object["spec"] = controlPlaneSpecWith("version", "v1.37.1")
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("version", "v1.37.1"))
		})

		It("[CP-006] [CP-007] accepts an update that changes only the number of replicas", func() {
			object := newControlPlaneObject(validControlPlaneSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			object.Object["spec"] = controlPlaneSpecWith("replicas", int64(5))
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("replicas", BeEquivalentTo(5)))
		})
	})

	Describe("[CP-008] [CP-007] with a name that is too long or not of the allowed form", func() {
		expectNameRejected := func(name, message, otherMessage string) {
			err := k8sClient.Create(ctx, newControlPlaneObjectNamed(name, validControlPlaneSpec()))
			ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
			ExpectWithOffset(1, err.Error()).To(ContainSubstring(message))
			ExpectWithOffset(1, err.Error()).NotTo(ContainSubstring(otherMessage))
		}

		for _, length := range []int{54, 63} {
			It(fmt.Sprintf("[CP-008] [CP-007] is rejected with a name of %d characters, which the error says", length),
				func() {
					expectNameRejected("a"+strings.Repeat("b", length-1), nameLengthMessage, nameFormMessage)
				})
		}

		for _, name := range []string{
			"1control-plane",
			"-control-plane",
			"control-plane-",
			"control.plane",
			"Control-plane",
			"control_plane",
		} {
			It(fmt.Sprintf("[CP-008] [CP-007] is rejected with the name %q, which the error says", name), func() {
				expectNameRejected(name, nameFormMessage, nameLengthMessage)
			})
		}

		It("[CP-008] [CP-007] says both when a name is too long and not of the allowed form", func() {
			err := k8sClient.Create(ctx, newControlPlaneObjectNamed("1"+strings.Repeat("a", 60), validControlPlaneSpec()))
			Expect(err).To(HaveOccurred(), "the request was accepted")
			Expect(err.Error()).To(ContainSubstring(nameLengthMessage))
			Expect(err.Error()).To(ContainSubstring(nameFormMessage))
		})

		for _, name := range []string{
			"a",
			"a1",
			"my-control-plane-1",
			"a" + strings.Repeat("b", 52),
		} {
			It(fmt.Sprintf("[CP-008] [CP-007] is accepted with the name %q", name), func() {
				Expect(k8sClient.Create(ctx, newControlPlaneObjectNamed(name, validControlPlaneSpec()))).To(Succeed())
			})
		}
	})

	Describe("[CP-110] [CP-113] with a Pod range that is missing or not an IPv4 network from /8 to /22", func() {
		It("[CP-110] [CP-113] is rejected without a Pod range", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("podCIDR", nil),
				"spec.network.podCIDR")
		})

		for _, cidr := range []string{
			"",
			"10.244.0.0",
			"10.244.0.0/",
			"10.0.0.0/7",
			"0.0.0.0/0",
			"10.244.0.0/23",
			"10.244.0.0/24",
			"10.244.0.0/32",
			"10.244.0.1/16",
			"10.244.128.0/16",
			"10.244.0.0/16/1",
			"10.244.0.256/16",
			"fd00::/48",
			"fd00:10:244::/56",
			" 10.244.0.0/16",
			"10.244.0.0/16 ",
			"not-a-network",
		} {
			It(fmt.Sprintf("[CP-110] [CP-113] is rejected with the Pod range %q", cidr), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("podCIDR", cidr),
					"spec.network.podCIDR")
			})
		}

		for _, cidr := range []string{"10.244.0.0/16", "11.0.0.0/8", "10.244.0.0/22", "192.168.0.0/16", "172.16.0.0/12"} {
			It(fmt.Sprintf("[CP-110] [CP-113] is accepted with the Pod range %q", cidr), func() {
				Expect(k8sClient.Create(ctx, newControlPlaneObject(controlPlaneSpecWithNetwork("podCIDR", cidr)))).
					To(Succeed())
			})
		}
	})

	Describe("[CP-111] [CP-113] with a Pod range that overlaps the Service range", func() {
		for _, ranges := range []struct {
			description          string
			serviceCIDR, podCIDR string
		}{
			{description: "the Service range inside the Pod range", serviceCIDR: "10.96.0.0/16", podCIDR: "10.0.0.0/8"},
			{description: "the Service range at the end of the Pod range", serviceCIDR: "10.255.255.240/28",
				podCIDR: "10.0.0.0/8"},
			{description: "the Pod range inside the Service range", serviceCIDR: "10.96.0.0/12", podCIDR: "10.100.0.0/16"},
			{description: "the Pod range at the end of the Service range", serviceCIDR: "10.96.0.0/12",
				podCIDR: "10.111.252.0/22"},
			{description: "equal ranges", serviceCIDR: "10.96.0.0/16", podCIDR: "10.96.0.0/16"},
		} {
			It(fmt.Sprintf("[CP-111] [CP-113] is rejected with %s, which the error says", ranges.description), func() {
				spec := controlPlaneSpecWithRanges(ranges.serviceCIDR, ranges.podCIDR)

				By("creating the object")
				expectOverlapRejected(k8sClient.Create(ctx, newControlPlaneObject(spec)))

				By("updating an object to it")
				// An update that changes the ranges is also rejected by the rules of CP-006 and CP-112. The error of
				// CP-111 has to be among the causes all the same.
				object := newControlPlaneObject(validControlPlaneSpec())
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				object.Object["spec"] = spec
				expectOverlapRejected(k8sClient.Update(ctx, object))
			})
		}

		for _, ranges := range []struct {
			description          string
			serviceCIDR, podCIDR string
		}{
			{description: "the Pod range just before the Service range", serviceCIDR: "10.96.0.0/16",
				podCIDR: "10.95.0.0/16"},
			{description: "the Pod range just after the Service range", serviceCIDR: "10.96.0.0/16",
				podCIDR: "10.97.0.0/16"},
			{description: "the Service range just after a large Pod range", serviceCIDR: "11.0.0.0/28",
				podCIDR: "10.0.0.0/8"},
			{description: "the Service range just before a large Pod range", serviceCIDR: "9.255.255.240/28",
				podCIDR: "10.0.0.0/8"},
		} {
			It(fmt.Sprintf("[CP-111] [CP-113] is accepted with %s", ranges.description), func() {
				Expect(k8sClient.Create(ctx, newControlPlaneObject(
					controlPlaneSpecWithRanges(ranges.serviceCIDR, ranges.podCIDR)))).To(Succeed())
			})
		}
	})

	Describe("[CP-112] [CP-113] when an update changes the Pod range", func() {
		for _, podCIDR := range []string{"10.245.0.0/16", "10.244.0.0/15", "10.244.0.0/17"} {
			It(fmt.Sprintf("[CP-112] [CP-113] rejects a change of spec.network.podCIDR to %q, which the error names",
				podCIDR),
				func() {
					object := newControlPlaneObject(validControlPlaneSpec())
					Expect(k8sClient.Create(ctx, object)).To(Succeed())

					object.Object["spec"] = controlPlaneSpecWithNetwork("podCIDR", podCIDR)
					err := k8sClient.Update(ctx, object)
					expectRejected(err, "spec.network.podCIDR")
					Expect(err.Error()).To(ContainSubstring("spec.network.podCIDR " + immutableFieldMessage))
					Expect(getControlPlaneNetwork(object)).To(HaveKeyWithValue("podCIDR", "10.244.0.0/16"))
				})
		}

		It("[CP-112] [CP-113] accepts an update that keeps the Pod range", func() {
			object := newControlPlaneObject(validControlPlaneSpec())
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			object.Object["spec"] = controlPlaneSpecWith("replicas", int64(5))
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getControlPlaneNetwork(object)).To(HaveKeyWithValue("podCIDR", "10.244.0.0/16"))
		})
	})

	Describe("[CP-200] [CP-202] with a network plugin that is missing or not one of Cilium and None", func() {
		It("[CP-200] [CP-202] is rejected without a network plugin", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("plugin", nil),
				"spec.network.plugin")
		})

		for _, plugin := range []string{"", "cilium", "CILIUM", "none", "Flannel", "Calico", " Cilium", "Cilium "} {
			It(fmt.Sprintf("[CP-200] [CP-202] is rejected with the network plugin %q", plugin), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWithNetwork("plugin", plugin),
					"spec.network.plugin")
			})
		}

		for _, plugin := range []string{"Cilium", "None"} {
			It(fmt.Sprintf("[CP-200] [CP-202] is accepted with the network plugin %q, which it keeps", plugin),
				func() {
					object := newControlPlaneObject(controlPlaneSpecWithNetwork("plugin", plugin))
					Expect(k8sClient.Create(ctx, object)).To(Succeed())
					Expect(getControlPlaneNetwork(object)).To(HaveKeyWithValue("plugin", plugin))
				})
		}

		It("[CP-200] [CP-202] is rejected without spec.network, with an error that names spec.network", func() {
			expectControlPlaneRejectedOnCreateAndUpdate(controlPlaneSpecWith("network", nil), "spec.network")
		})
	})

	Describe("[CP-201] [CP-202] when an update changes the network plugin", func() {
		for _, change := range []struct{ from, to string }{{"Cilium", "None"}, {"None", "Cilium"}} {
			It(fmt.Sprintf("[CP-201] [CP-202] rejects a change of spec.network.plugin from %s to %s, which the "+
				"error names", change.from, change.to), func() {
				object := newControlPlaneObject(controlPlaneSpecWithNetwork("plugin", change.from))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())

				object.Object["spec"] = controlPlaneSpecWithNetwork("plugin", change.to)
				err := k8sClient.Update(ctx, object)
				expectRejected(err, "spec.network.plugin")
				Expect(err.Error()).To(ContainSubstring("spec.network.plugin " + immutableFieldMessage))
				Expect(getControlPlaneNetwork(object)).To(HaveKeyWithValue("plugin", change.from))
			})
		}

		It("[CP-201] [CP-202] accepts an update that keeps the network plugin", func() {
			object := newControlPlaneObject(controlPlaneSpecWithNetwork("plugin", "None"))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			spec := controlPlaneSpecWithNetwork("plugin", "None")
			spec["replicas"] = int64(5)
			object.Object["spec"] = spec
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(getControlPlaneNetwork(object)).To(HaveKeyWithValue("plugin", "None"))
		})
	})
})
