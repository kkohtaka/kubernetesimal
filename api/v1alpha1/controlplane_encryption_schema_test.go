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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim CP-230 of docs/specs/controlplane/spec.md, and with it CP-007: in this suite the operator never
// runs. The values are shared with the tests of CLUSTER-140 in cluster_encryption_schema_test.go, which rejects what
// CP-230 rejects.

// rejectedRotationIntervals are values of spec.encryption.rotationInterval that CP-230 rejects: not a duration in
// hours, minutes, and seconds, or shorter than 168 hours, or longer than 8,760 hours.
var rejectedRotationIntervals = []string{
	"",
	"2160",
	"90d",
	"12w",
	"h",
	"2160 h",
	" 2160h",
	"2160h ",
	"2160H",
	"-2160h",
	"604800000ms",
	"167h",
	"167h59m59s",
	"10079m",
	"604799s",
	"8760h1s",
	"8761h",
	"525601m",
	"0s",
	"ninety days",
}

// acceptedRotationIntervals are values of spec.encryption.rotationInterval that CP-230 accepts: durations in hours,
// minutes, and seconds from 168 to 8,760 hours, the bounds included.
var acceptedRotationIntervals = []string{
	"168h",
	"2160h",
	"8760h",
	"2160h0m0s",
	"168h0m0s",
	"10080m",
	"604800s",
	"525600m",
	"200h30m15s",
	"8759h59m59s",
}

// rejectedRotationTimes are values of spec.encryption.rotateKeysOlderThan that CP-230 rejects: not a time in the form
// of RFC 3339.
var rejectedRotationTimes = []string{
	"",
	"now",
	"2026-12-31",
	"2026-12-31T00:00:00",
	"2026-12-31 00:00:00Z",
	"2026-12-31T00:00Z",
	"2026-13-01T00:00:00Z",
	"2026-12-32T00:00:00Z",
	"2026-12-31T25:00:00Z",
	"31 Dec 2026 00:00:00 UTC",
	"1798675200",
}

// acceptedRotationTimes are values of spec.encryption.rotateKeysOlderThan in the form of RFC 3339.
var acceptedRotationTimes = []string{
	"2026-12-31T00:00:00Z",
	"2026-12-31T09:00:00+09:00",
	"2026-12-30T19:00:00-05:00",
	"2020-01-01T00:00:00Z",
	"2100-01-01T00:00:00Z",
}

// controlPlaneSpecWithEncryption returns a valid spec with the given spec.encryption, or without one when it is nil.
func controlPlaneSpecWithEncryption(encryption map[string]any) map[string]any {
	if encryption == nil {
		return controlPlaneSpecWith("encryption", nil)
	}
	return controlPlaneSpecWith("encryption", encryption)
}

// getStoredEncryption reads spec.encryption of the stored object at the path, and whether it has one.
func getStoredEncryption(object *unstructured.Unstructured, path ...string) (map[string]any, bool) {
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	encryption, found, err := unstructured.NestedMap(stored.Object, path...)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return encryption, found
}

var _ = Describe("The encryption settings of a ControlPlane object, while the operator is not running", func() {
	encryptionPath := []string{"spec", "encryption"}

	Describe("[CP-230] [CP-007] with a rotation interval", func() {
		for _, interval := range rejectedRotationIntervals {
			It(fmt.Sprintf("[CP-230] [CP-007] is rejected with the rotation interval %q, with an error that names "+
				"the field", interval), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(
					controlPlaneSpecWithEncryption(map[string]any{"rotationInterval": interval}),
					"spec.encryption.rotationInterval",
				)
			})
		}

		for _, interval := range acceptedRotationIntervals {
			It(fmt.Sprintf("[CP-230] [CP-007] is accepted with the rotation interval %q, which it keeps", interval),
				func() {
					object := newControlPlaneObject(
						controlPlaneSpecWithEncryption(map[string]any{"rotationInterval": interval}))
					Expect(k8sClient.Create(ctx, object)).To(Succeed())
					encryption, found := getStoredEncryption(object, encryptionPath...)
					Expect(found).To(BeTrue())
					Expect(encryption).To(Equal(map[string]any{"rotationInterval": interval}))
				})
		}
	})

	Describe("[CP-230] [CP-007] with a time before which keys are rotated", func() {
		for _, rotationTime := range rejectedRotationTimes {
			It(fmt.Sprintf("[CP-230] [CP-007] is rejected with the time %q, with an error that names the field",
				rotationTime), func() {
				expectControlPlaneRejectedOnCreateAndUpdate(
					controlPlaneSpecWithEncryption(map[string]any{"rotateKeysOlderThan": rotationTime}),
					"spec.encryption.rotateKeysOlderThan",
				)
			})
		}

		for _, rotationTime := range acceptedRotationTimes {
			It(fmt.Sprintf("[CP-230] [CP-007] is accepted with the time %q", rotationTime), func() {
				object := newControlPlaneObject(
					controlPlaneSpecWithEncryption(map[string]any{"rotateKeysOlderThan": rotationTime}))
				Expect(k8sClient.Create(ctx, object)).To(Succeed())
				encryption, found := getStoredEncryption(object, encryptionPath...)
				Expect(found).To(BeTrue())
				Expect(encryption).To(HaveKeyWithValue("rotateKeysOlderThan", rotationTime))
			})
		}
	})

	It("[CP-230] [CP-007] has the interval of 2160h when spec.encryption has no rotation interval", func() {
		for _, encryption := range []map[string]any{
			{},
			{"rotateKeysOlderThan": "2026-12-31T00:00:00Z"},
		} {
			object := newControlPlaneObject(controlPlaneSpecWithEncryption(encryption))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			stored, found := getStoredEncryption(object, encryptionPath...)
			Expect(found).To(BeTrue())
			Expect(stored).To(HaveKeyWithValue("rotationInterval", "2160h"))
		}
	})

	It("[CP-230] [CP-007] is optional as a whole: an object without spec.encryption is accepted and gets none", func() {
		object := newControlPlaneObject(controlPlaneSpecWithEncryption(nil))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())
		_, found := getStoredEncryption(object, encryptionPath...)
		Expect(found).To(BeFalse(), "the API server wrote spec.encryption into an object that had none")
	})

	It("[CP-230] [CP-007] accepts an update that changes both fields, then removes each, then spec.encryption",
		func() {
			object := newControlPlaneObject(controlPlaneSpecWithEncryption(map[string]any{
				"rotationInterval":    "2160h",
				"rotateKeysOlderThan": "2026-12-31T00:00:00Z",
			}))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())

			update := func(encryption map[string]any) {
				GinkgoHelper()
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				object.Object["spec"] = controlPlaneSpecWithEncryption(encryption)
				Expect(k8sClient.Update(ctx, object)).To(Succeed())
			}

			By("changing both fields")
			update(map[string]any{"rotationInterval": "168h", "rotateKeysOlderThan": "2027-01-01T12:00:00Z"})
			stored, _ := getStoredEncryption(object, encryptionPath...)
			Expect(stored).To(Equal(map[string]any{
				"rotationInterval":    "168h",
				"rotateKeysOlderThan": "2027-01-01T12:00:00Z",
			}))

			By("removing the time")
			update(map[string]any{"rotationInterval": "168h"})
			stored, _ = getStoredEncryption(object, encryptionPath...)
			Expect(stored).To(Equal(map[string]any{"rotationInterval": "168h"}))

			By("removing the interval, which gets the default again")
			update(map[string]any{})
			stored, _ = getStoredEncryption(object, encryptionPath...)
			Expect(stored).To(Equal(map[string]any{"rotationInterval": "2160h"}))

			By("removing spec.encryption")
			update(nil)
			_, found := getStoredEncryption(object, encryptionPath...)
			Expect(found).To(BeFalse())
		})

	It("[CP-230] [CP-007] has no field that turns the rotation off", func() {
		for _, field := range []string{"enabled", "disabled", "rotation", "rotate", "provider", "resources"} {
			object := newControlPlaneObject(controlPlaneSpecWithEncryption(map[string]any{field: false}))
			// The API server drops a field that the schema does not have, and the client does not ask it to fail.
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			stored, _ := getStoredEncryption(object, encryptionPath...)
			Expect(stored).To(Equal(map[string]any{"rotationInterval": "2160h"}), "the schema has the field %s", field)
		}
	})
})

// These tests claim nothing: the status and the column are what CP-240 and CP-242 report, which later steps implement.
// They check that the API has them, as the revision of issue #794 of the specification lists under "API changes".
var _ = Describe("The encryption status of a ControlPlane object", func() {
	It("keeps every field of status.encryption that the operator writes", func() {
		object := newControlPlaneObject(validControlPlaneSpec())
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		encryption := map[string]any{
			"writeKey":         "key-20261231t000000z",
			"readKeys":         []any{"key-20261001t000000z", "key-20260701t000000z"},
			"keysInUse":        []any{"key-20261231t000000z", "key-20261001t000000z"},
			"nextRotationTime": "2027-03-31T00:00:00Z",
			"plainDataServed":  false,
			"lastCheckTime":    "2026-12-31T01:00:00Z",
			"staleValues":      int64(3),
		}
		Expect(unstructured.SetNestedMap(object.Object, encryption, "status", "encryption")).To(Succeed())
		Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())

		stored, found := getStoredEncryption(object, "status", "encryption")
		Expect(found).To(BeTrue())
		Expect(stored).To(Equal(encryption))
	})

	It("rejects a key that is twice in status.encryption.keysInUse, which is a set", func() {
		object := newControlPlaneObject(validControlPlaneSpec())
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		Expect(unstructured.SetNestedField(object.Object, []any{"key-a", "key-a"},
			"status", "encryption", "keysInUse")).To(Succeed())
		expectRejected(k8sClient.Status().Update(ctx, object), "status.encryption.keysInUse")
	})

	It("is shown by kubectl get in the column Encrypted, the status of the condition DataEncrypted", func() {
		var crd *apiextensionsv1.CustomResourceDefinition
		for _, installed := range testEnv.CRDs {
			if installed.Spec.Names.Kind == "ControlPlane" {
				crd = installed
			}
		}
		Expect(crd).NotTo(BeNil(), "the CRD of the ControlPlane kind is not installed")
		Expect(crd.Spec.Versions).To(HaveLen(1))
		columns := crd.Spec.Versions[0].AdditionalPrinterColumns
		i := slices.IndexFunc(columns, func(c apiextensionsv1.CustomResourceColumnDefinition) bool {
			return c.Name == "Encrypted"
		})
		Expect(i).NotTo(Equal(-1), "no column Encrypted")
		Expect(columns[i].Type).To(Equal("string"))
		Expect(columns[i].JSONPath).To(Equal(`.status.conditions[?(@.type=="DataEncrypted")].status`))
	})
})
