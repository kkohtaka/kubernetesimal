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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim no requirement: the kind EtcdNode is internal to the operator, and the specification of etcd
// clusters does not promise how it behaves. They pin the form of its status that decision 16 of the plan of that
// specification gives it: conditions of the standard type, in a list that is a map keyed by type, and the field
// status.initialization.becameReady.
//
// The status is written as unstructured data, so that a test decides which fields the request contains.

var _ = Describe("The status of an EtcdNode, while the operator is not running", func() {
	// newEtcdNode creates an EtcdNode with a name of its own and returns it as unstructured data.
	newEtcdNode := func() *unstructured.Unstructured {
		etcdSequence++
		node := &EtcdNode{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default",
			Name:      fmt.Sprintf("node-%d", etcdSequence),
		}}
		ExpectWithOffset(1, k8sClient.Create(ctx, node)).To(Succeed())
		object := &unstructured.Unstructured{}
		object.SetGroupVersionKind(GroupVersion.WithKind("EtcdNode"))
		ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(node), object)).To(Succeed())
		return object
	}

	condition := func(conditionType, status, reason string) map[string]any {
		return map[string]any{
			"type":               conditionType,
			"status":             status,
			"reason":             reason,
			"message":            "",
			"lastTransitionTime": "2026-12-15T00:00:00Z",
		}
	}

	writeStatus := func(object *unstructured.Unstructured, status map[string]any) error {
		object.Object["status"] = status
		return k8sClient.Status().Update(ctx, object)
	}

	It("accepts conditions of the standard type and the field becameReady, and keeps them", func() {
		object := newEtcdNode()
		Expect(writeStatus(object, map[string]any{
			"phase": "Running",
			"conditions": []any{
				condition("Provisioned", "True", "Provisioned"),
				condition("Ready", "True", "HealthCheckSucceeded"),
			},
			"initialization": map[string]any{"becameReady": true},
		})).To(Succeed())

		var stored EtcdNode
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), &stored)).To(Succeed())
		Expect(stored.Status.HasBecomeReady()).To(BeTrue())
		Expect(stored.Status.Conditions).To(ConsistOf(
			SatisfyAll(
				HaveField("Type", EtcdNodeConditionTypeProvisioned),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", EtcdNodeReasonProvisioned),
			),
			SatisfyAll(
				HaveField("Type", EtcdNodeConditionTypeReady),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", EtcdNodeReasonHealthCheckSucceeded),
			),
		))
	})

	// The default of the phase fills it in when a request leaves it out, so a request without it is accepted either way.
	// The schema itself is read instead.
	It("does not require a phase", func() {
		crd := &unstructured.Unstructured{}
		crd.SetAPIVersion("apiextensions.k8s.io/v1")
		crd.SetKind("CustomResourceDefinition")
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: "etcdnodes." + GroupVersion.Group}, crd)).To(Succeed())
		versions, _, err := unstructured.NestedSlice(crd.Object, "spec", "versions")
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(HaveLen(1))
		required, _, err := unstructured.NestedStringSlice(
			versions[0].(map[string]any), "schema", "openAPIV3Schema", "properties", "status", "required",
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(required).NotTo(ContainElement("phase"))
	})

	It("rejects a condition without a reason", func() {
		object := newEtcdNode()
		withoutReason := condition("Ready", "False", "")
		delete(withoutReason, "reason")
		expectRejected(writeStatus(object, map[string]any{
			"phase":      "Creating",
			"conditions": []any{withoutReason},
		}), "reason")
	})

	It("rejects two conditions of the same type", func() {
		object := newEtcdNode()
		expectRejected(writeStatus(object, map[string]any{
			"phase": "Creating",
			"conditions": []any{
				condition("Ready", "False", "HealthCheckFailed"),
				condition("Ready", "True", "HealthCheckSucceeded"),
			},
		}), "status.conditions")
	})
})
