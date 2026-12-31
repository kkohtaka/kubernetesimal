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
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim CLUSTER-140 of docs/specs/cluster/spec.md, and with it CLUSTER-012: in this suite the operator
// never runs. They take the values of the tests of CP-230 in controlplane_encryption_schema_test.go, because
// CLUSTER-140 rejects what CP-230 rejects.

// clusterSpecWithEncryption returns a valid spec with the given spec.controlPlane.encryption, or without one when it
// is nil.
func clusterSpecWithEncryption(encryption map[string]any) map[string]any {
	if encryption == nil {
		return clusterSpecWith(nil, "controlPlane", "encryption")
	}
	return clusterSpecWith(encryption, "controlPlane", "encryption")
}

// expectClusterEncryptionRejected expects that a Cluster object with the given spec.controlPlane.encryption can
// neither be created, nor be the result of updating a valid object, with a cause on the given field.
func expectClusterEncryptionRejected(encryption map[string]any, field string) {
	By("creating the object")
	expectRejectedByValueRule(k8sClient.Create(ctx, newClusterObject(clusterSpecWithEncryption(encryption))), field)

	By("updating an object to it")
	object := newClusterObject(validClusterSpec())
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	object.Object["spec"] = clusterSpecWithEncryption(encryption)
	expectRejectedByValueRule(k8sClient.Update(ctx, object), field)
}

var _ = Describe("The encryption settings of a Cluster object, while the operator is not running", func() {
	encryptionPath := []string{"spec", "controlPlane", "encryption"}

	Describe("[CLUSTER-140] [CLUSTER-012] with a rotation interval", func() {
		for _, interval := range rejectedRotationIntervals {
			It(fmt.Sprintf("[CLUSTER-140] [CLUSTER-012] is rejected with the rotation interval %q, with an error "+
				"that names the field", interval), func() {
				expectClusterEncryptionRejected(map[string]any{"rotationInterval": interval},
					"spec.controlPlane.encryption.rotationInterval")
			})
		}

		for _, interval := range acceptedRotationIntervals {
			It(fmt.Sprintf("[CLUSTER-140] [CLUSTER-012] is accepted with the rotation interval %q, which it keeps",
				interval), func() {
				object := newClusterObject(clusterSpecWithEncryption(map[string]any{"rotationInterval": interval}))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				encryption, found := getStoredEncryption(object, encryptionPath...)
				Expect(found).To(BeTrue())
				Expect(encryption).To(Equal(map[string]any{"rotationInterval": interval}))
			})
		}
	})

	Describe("[CLUSTER-140] [CLUSTER-012] with a time before which keys are rotated", func() {
		for _, rotationTime := range rejectedRotationTimes {
			It(fmt.Sprintf("[CLUSTER-140] [CLUSTER-012] is rejected with the time %q, with an error that names the "+
				"field", rotationTime), func() {
				expectClusterEncryptionRejected(map[string]any{"rotateKeysOlderThan": rotationTime},
					"spec.controlPlane.encryption.rotateKeysOlderThan")
			})
		}

		for _, rotationTime := range acceptedRotationTimes {
			It(fmt.Sprintf("[CLUSTER-140] [CLUSTER-012] is accepted with the time %q", rotationTime), func() {
				object := newClusterObject(clusterSpecWithEncryption(map[string]any{"rotateKeysOlderThan": rotationTime}))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				encryption, found := getStoredEncryption(object, encryptionPath...)
				Expect(found).To(BeTrue())
				Expect(encryption).To(HaveKeyWithValue("rotateKeysOlderThan", rotationTime))
			})
		}
	})

	It("[CLUSTER-140] [CLUSTER-012] has the default interval of CP-230, 2160h, when spec.controlPlane.encryption is "+
		"set without one", func() {
		for _, encryption := range []map[string]any{
			{},
			{"rotateKeysOlderThan": "2026-12-31T00:00:00Z"},
		} {
			object := newClusterObject(clusterSpecWithEncryption(encryption))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			stored, found := getStoredEncryption(object, encryptionPath...)
			Expect(found).To(BeTrue())
			Expect(stored).To(HaveKeyWithValue("rotationInterval", "2160h"))
		}
	})

	It("[CLUSTER-140] [CLUSTER-012] is optional as a whole: an object without spec.controlPlane.encryption is "+
		"accepted and gets none", func() {
		object := newClusterObject(clusterSpecWithEncryption(nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())
		_, found := getStoredEncryption(object, encryptionPath...)
		Expect(found).To(BeFalse(), "the API server wrote spec.controlPlane.encryption into an object that had none")
	})

	It("[CLUSTER-140] [CLUSTER-012] accepts an update that changes both fields, then removes each, then "+
		"spec.controlPlane.encryption", func() {
		object := newClusterObject(clusterSpecWithEncryption(map[string]any{
			"rotationInterval":    "2160h",
			"rotateKeysOlderThan": "2026-12-31T00:00:00Z",
		}))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		update := func(encryption map[string]any) {
			GinkgoHelper()
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
			object.Object["spec"] = clusterSpecWithEncryption(encryption)
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
		}

		By("changing both fields")
		update(map[string]any{"rotationInterval": "8760h", "rotateKeysOlderThan": "2027-01-01T12:00:00Z"})
		stored, _ := getStoredEncryption(object, encryptionPath...)
		Expect(stored).To(Equal(map[string]any{
			"rotationInterval":    "8760h",
			"rotateKeysOlderThan": "2027-01-01T12:00:00Z",
		}))

		By("removing the time")
		update(map[string]any{"rotationInterval": "8760h"})
		stored, _ = getStoredEncryption(object, encryptionPath...)
		Expect(stored).To(Equal(map[string]any{"rotationInterval": "8760h"}))

		By("removing the interval, which gets the default again")
		update(map[string]any{})
		stored, _ = getStoredEncryption(object, encryptionPath...)
		Expect(stored).To(Equal(map[string]any{"rotationInterval": "2160h"}))

		By("removing spec.controlPlane.encryption")
		update(nil)
		_, found := getStoredEncryption(object, encryptionPath...)
		Expect(found).To(BeFalse())
	})
})
