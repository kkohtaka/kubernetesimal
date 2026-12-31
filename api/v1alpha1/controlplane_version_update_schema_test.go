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

// These tests claim CP-260 to CP-263 of docs/specs/controlplane/spec.md, and CP-007 with them: in this suite the
// operator never runs, so the API server judges every change of spec.version by the status.version that the test
// writes in its place, or by its absence.

const (
	// cpLowersMessage, cpSkipsMessage, and cpUnreportedMessage are what the errors of CP-260, CP-261, and CP-262 say,
	// besides the version that they name.
	cpLowersMessage     = "lowers the minor version"
	cpSkipsMessage      = "skips a minor version"
	cpUnreportedMessage = "the operator has not reported the version of the control plane in status.version yet"
	// cpAtMessage is how the errors of CP-260 and CP-261 name the version that the control plane is at.
	cpAtMessage = "the control plane is at "
)

// controlPlaneAt creates a ControlPlane object with spec.version version, and writes status.version as the operator
// would, unless at is empty. It returns the object as the API server stores it.
func controlPlaneAt(version, at string) *unstructured.Unstructured {
	object := newControlPlaneObject(controlPlaneSpecWith("version", version))
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	if at != "" {
		ExpectWithOffset(1, unstructured.SetNestedField(object.Object, at, "status", "version")).To(Succeed())
		ExpectWithOffset(1, k8sClient.Status().Update(ctx, object)).To(Succeed(), "the status was not written")
	}
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	got, _, err := unstructured.NestedString(stored.Object, "status", "version")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, got).To(Equal(at), "the API server does not keep status.version")
	return stored
}

// changeControlPlaneVersion updates spec.version of an object to version.
func changeControlPlaneVersion(object *unstructured.Unstructured, version string) error {
	ExpectWithOffset(1, unstructured.SetNestedField(object.Object, version, "spec", "version")).To(Succeed())
	return k8sClient.Update(ctx, object)
}

// expectControlPlaneVersionRejected expects that a request was refused as invalid, with a cause on the field
// spec.version whose message holds every one of parts.
func expectControlPlaneVersionRejected(err error, parts ...string) {
	ExpectWithOffset(1, err).To(HaveOccurred(), "the request was accepted")
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
	var status apierrors.APIStatus
	ExpectWithOffset(1, errors.As(err, &status)).To(BeTrue(), "the error has no status: %v", err)
	details := status.Status().Details
	ExpectWithOffset(1, details).NotTo(BeNil(), "the error has no details: %v", err)
causes:
	for _, cause := range details.Causes {
		if cause.Field != "spec.version" {
			continue
		}
		for _, part := range parts {
			if !strings.Contains(cause.Message, part) {
				continue causes
			}
		}
		return
	}
	Fail(fmt.Sprintf("no cause on spec.version says %q: %v", parts, err))
}

// controlPlaneVersionChange is a change of spec.version from one version to another, while status.version is at, or
// absent when at is empty. A change that is rejected has the parts of the message that the error must hold.
type controlPlaneVersionChange struct {
	claims   string
	at       string
	from, to string
	rejected []string
}

func (c controlPlaneVersionChange) String() string {
	at := "without status.version"
	if c.at != "" {
		at = "while status.version is " + c.at
	}
	outcome := "is accepted"
	if c.rejected != nil {
		outcome = fmt.Sprintf("is rejected with an error on spec.version that says %q", c.rejected)
	}
	return fmt.Sprintf("%s [CP-007] a change of spec.version from %s to %s %s %s", c.claims, c.from, c.to, at, outcome)
}

var controlPlaneVersionChanges = []controlPlaneVersionChange{
	// A lower minor version, and another major version (CP-260), judged by status.version.
	{claims: "[CP-260]", at: "v1.37.0", from: "v1.37.0", to: "v1.36.8",
		rejected: []string{cpLowersMessage, cpAtMessage + "v1.37.0"}},
	{claims: "[CP-260]", at: "v1.37.5", from: "v1.37.5", to: "v1.35.0",
		rejected: []string{cpLowersMessage, cpAtMessage + "v1.37.5"}},
	{claims: "[CP-260]", at: "v1.37.0", from: "v1.38.0", to: "v1.36.8",
		rejected: []string{cpLowersMessage, cpAtMessage + "v1.37.0"}},
	{claims: "[CP-260]", at: "v1.37.0", from: "v1.37.0", to: "v2.37.0",
		rejected: []string{cpLowersMessage, cpAtMessage + "v1.37.0"}},
	{claims: "[CP-260]", at: "v1.37.0", from: "v1.37.0", to: "v0.38.0",
		rejected: []string{cpLowersMessage, cpAtMessage + "v1.37.0"}},
	{claims: "[CP-263]", at: "v1.9.0", from: "v1.9.0", to: "v1.10.0"},

	// A skipped minor version (CP-261), also when spec.version is ahead of the control plane already.
	{claims: "[CP-261]", at: "v1.36.8", from: "v1.36.8", to: "v1.38.0",
		rejected: []string{cpSkipsMessage, cpAtMessage + "v1.36.8"}},
	{claims: "[CP-261]", at: "v1.36.8", from: "v1.37.0", to: "v1.38.0",
		rejected: []string{cpSkipsMessage, cpAtMessage + "v1.36.8"}},
	{claims: "[CP-261]", at: "v1.9.3", from: "v1.9.3", to: "v1.11.0",
		rejected: []string{cpSkipsMessage, cpAtMessage + "v1.9.3"}},

	// The changes that are accepted (CP-263): any version of the next minor version, ...
	{claims: "[CP-263]", at: "v1.36.8", from: "v1.36.8", to: "v1.37.0"},
	{claims: "[CP-263]", at: "v1.36.0", from: "v1.36.0", to: "v1.37.5"},
	// ... a higher or a lower patch version of the minor version of the control plane, ...
	{claims: "[CP-263]", at: "v1.37.0", from: "v1.37.0", to: "v1.37.4"},
	{claims: "[CP-263]", at: "v1.37.4", from: "v1.37.4", to: "v1.37.0"},
	// ... and, while a change is in progress, back to the version of the control plane, to another version of its
	// minor version, and to another version of the next one.
	{claims: "[CP-263]", at: "v1.36.8", from: "v1.37.0", to: "v1.36.8"},
	{claims: "[CP-263]", at: "v1.36.8", from: "v1.37.0", to: "v1.36.2"},
	{claims: "[CP-263]", at: "v1.36.8", from: "v1.37.0", to: "v1.37.1"},
	{claims: "[CP-263]", at: "v1.36.8", from: "v1.37.99", to: "v1.37.0"},

	// Before the operator has reported the version, only the patch version can change (CP-262).
	{claims: "[CP-262]", from: "v1.36.8", to: "v1.37.0", rejected: []string{cpUnreportedMessage}},
	{claims: "[CP-262]", from: "v1.37.0", to: "v1.36.8", rejected: []string{cpUnreportedMessage}},
	{claims: "[CP-262]", from: "v1.37.0", to: "v2.37.0", rejected: []string{cpUnreportedMessage}},
	{claims: "[CP-262]", from: "v1.36.8", to: "v1.38.0", rejected: []string{cpUnreportedMessage}},
	{claims: "[CP-262] [CP-263]", from: "v1.37.0", to: "v1.37.1"},
	{claims: "[CP-262] [CP-263]", from: "v1.37.5", to: "v1.37.0"},
}

var _ = Describe("A change of spec.version of a ControlPlane object, while the operator is not running", func() {
	for _, change := range controlPlaneVersionChanges {
		It(change.String(), func() {
			object := controlPlaneAt(change.from, change.at)
			err := changeControlPlaneVersion(object, change.to)
			if change.rejected == nil {
				Expect(err).NotTo(HaveOccurred())
				Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("version", change.to))
				return
			}
			expectControlPlaneVersionRejected(err, change.rejected...)
		})
	}

	It("[CP-262] [CP-007] rejects the second of two changes in a row without status.version, after a change of "+
		"the patch version", func() {
		object := controlPlaneAt("v1.36.2", "")
		Expect(changeControlPlaneVersion(object, "v1.36.8")).To(Succeed())
		expectControlPlaneVersionRejected(changeControlPlaneVersion(object, "v1.37.0"), cpUnreportedMessage)
	})

	It("[CP-263] [CP-007] judges a second change by status.version, not by the spec.version that the first one set",
		func() {
			object := controlPlaneAt("v1.36.8", "v1.36.8")
			Expect(changeControlPlaneVersion(object, "v1.37.0")).To(Succeed())
			expectControlPlaneVersionRejected(changeControlPlaneVersion(object, "v1.38.0"), cpSkipsMessage,
				cpAtMessage+"v1.36.8")
			Expect(changeControlPlaneVersion(object, "v1.36.8")).To(Succeed())
		})

	It("[CP-263] [CP-007] treats a status.version that is not of the form vMAJOR.MINOR.PATCH as not set", func() {
		object := controlPlaneAt("v1.37.0", "v1.37.0-rc.1")
		expectControlPlaneVersionRejected(changeControlPlaneVersion(object, "v1.38.0"), cpUnreportedMessage)
		Expect(changeControlPlaneVersion(object, "v1.37.3")).To(Succeed())
	})

	It("[CP-263] [CP-007] accepts every update that leaves spec.version as it is, every write of the status, and "+
		"the creation of an object, whatever spec.version and status.version are", func() {
		for _, versions := range [][2]string{
			{"v1.36.8", "v1.38.0"}, {"v1.38.0", "v1.36.0"}, {"v1.37.0", "v1.37.9"}, {"v1.37.0", "v1.37.0"},
			{"v2.0.0", "v1.37.0"}, {"v1.37.0", ""},
		} {
			By(fmt.Sprintf("an object at %s with status.version %q", versions[0], versions[1]))
			object := controlPlaneAt(versions[0], versions[1])
			Expect(unstructured.SetNestedField(object.Object, int64(5), "spec", "replicas")).To(Succeed())
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			object.SetLabels(map[string]string{"example.com/changed": "true"})
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(unstructured.SetNestedField(object.Object, "v1.30.0", "status", "version")).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
			unstructured.RemoveNestedField(object.Object, "status", "version")
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
		}
		for _, version := range []string{"v1.0.0", "v1.36.8", "v1.37.0", "v2.1.3"} {
			Expect(k8sClient.Create(ctx, newControlPlaneObject(controlPlaneSpecWith("version", version)))).
				To(Succeed())
		}
	})
})
