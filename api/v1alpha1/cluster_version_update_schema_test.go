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

// These tests claim CLUSTER-170 to CLUSTER-173 of docs/specs/cluster/spec.md, with CLUSTER-002 and CLUSTER-012 as the
// revision of issue #739 states them: in this suite the operator never runs, so the API server judges every change of
// spec.version by the status.version that the test writes in its place, or by its absence. Every case runs against a
// Cluster object and against a ControlPlane object with the same versions, and the two answers have to be the same,
// with the same field and the same text (CLUSTER-173): the table of the cases of
// controlplane_version_update_schema_test.go is the one table of both kinds.

// clusterVersionClaims turns the claims of a case of the ControlPlane kind into the requirements of the Cluster kind
// that state the same rule.
var clusterVersionClaims = strings.NewReplacer(
	"[CP-260]", "[CLUSTER-170]",
	"[CP-261]", "[CLUSTER-171]",
	"[CP-262]", "[CLUSTER-172]",
	"[CP-263]", "[CLUSTER-173]",
)

// kubernetesVersionKind is a kind whose Kubernetes version is judged by the rules of CP-260 to CP-263: the
// ControlPlane kind, and the Cluster kind with its own spec.version and status.version.
type kubernetesVersionKind struct {
	name string
	// newObject returns an object of the kind with the version, which the test creates.
	newObject func(version string) *unstructured.Unstructured
}

var (
	controlPlaneVersionKind = kubernetesVersionKind{
		name: "ControlPlane",
		newObject: func(version string) *unstructured.Unstructured {
			return newControlPlaneObject(controlPlaneSpecWith("version", version))
		},
	}
	clusterVersionKind = kubernetesVersionKind{
		name: "Cluster",
		newObject: func(version string) *unstructured.Unstructured {
			return newClusterObject(clusterSpecWith(version, "version"))
		},
	}
)

// at creates an object of the kind with spec.version from, and writes status.version as the operator would, unless
// at is empty. It returns the object as the API server stores it.
func (k kubernetesVersionKind) at(from, at string) *unstructured.Unstructured {
	object := k.newObject(from)
	ExpectWithOffset(2, k8sClient.Create(ctx, object)).To(Succeed(), "creating the %s object", k.name)
	if at != "" {
		ExpectWithOffset(2, unstructured.SetNestedField(object.Object, at, "status", "version")).To(Succeed())
		ExpectWithOffset(2, k8sClient.Status().Update(ctx, object)).To(Succeed(), "the status was not written")
	}
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(2, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	got, _, err := unstructured.NestedString(stored.Object, "status", "version")
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	ExpectWithOffset(2, got).To(Equal(at), "the API server does not keep status.version of the %s object", k.name)
	return stored
}

// change updates spec.version of an object to version, as a dry run when dryRun is set, and returns the answer.
func (k kubernetesVersionKind) change(object *unstructured.Unstructured, version string, dryRun bool) versionAnswer {
	changed := object.DeepCopy()
	ExpectWithOffset(2, unstructured.SetNestedField(changed.Object, version, "spec", "version")).To(Succeed())
	var opts []client.UpdateOption
	if dryRun {
		opts = append(opts, client.DryRunAll)
	}
	return answerOf(k8sClient.Update(ctx, changed, opts...), "spec.version")
}

// expectSameKubernetesVersionAnswer expects that a Cluster object and a ControlPlane object answer a change of
// spec.version, from the version from to the version to while status.version is at, the same, with the same text,
// and returns the answer of the Cluster object.
func expectSameKubernetesVersionAnswer(from, to, at string) versionAnswer {
	want := controlPlaneVersionKind.change(controlPlaneVersionKind.at(from, at), to, false)
	got := clusterVersionKind.change(clusterVersionKind.at(from, at), to, false)
	ExpectWithOffset(1, got).To(Equal(want),
		"a change from %s to %s with status.version %q: the ControlPlane kind's answer is %s", from, to, at, want)
	return got
}

// clusterVersionCase returns the name of a case of the ControlPlane kind as a case of the Cluster kind.
func clusterVersionCase(c controlPlaneVersionChange) string {
	at := "without status.version"
	if c.at != "" {
		at = "while status.version is " + c.at
	}
	outcome := "is accepted"
	if c.rejected != nil {
		outcome = fmt.Sprintf("is rejected with an error on spec.version that says %q", c.rejected)
	}
	claims := clusterVersionClaims.Replace(c.claims)
	if !strings.Contains(claims, "[CLUSTER-173]") {
		claims += " [CLUSTER-173]"
	}
	return fmt.Sprintf("%s [CLUSTER-002] [CLUSTER-012] a change of spec.version from %s to %s %s %s, as for a "+
		"ControlPlane object", claims, c.from, c.to, at, outcome)
}

// sweptKubernetesVersions are versions of three minor versions and of another major version, and
// sweptKubernetesStatuses the values of status.version that the sweep judges them by: none, the same versions, and a
// value that is not of the form vMAJOR.MINOR.PATCH.
var (
	sweptKubernetesVersions = []string{
		"v1.36.0", "v1.36.8", "v1.37.0", "v1.37.4", "v1.38.0", "v1.39.2", "v2.37.0", "v0.38.0",
	}
	sweptKubernetesStatuses = append([]string{"", "v1.37.0-rc.1"}, sweptKubernetesVersions...)
)

var _ = Describe("A Cluster object, while the operator is not running, with a change of spec.version", func() {
	for _, change := range controlPlaneVersionChanges {
		It(clusterVersionCase(change), func() {
			got := expectSameKubernetesVersionAnswer(change.from, change.to, change.at)
			if change.rejected == nil {
				Expect(got.accepted).To(BeTrue(), "the change was %s", got)
				return
			}
			Expect(got.accepted).To(BeFalse(), "the change was accepted")
			for _, part := range change.rejected {
				Expect(got.messages).To(ContainElement(ContainSubstring(part)))
			}
		})
	}

	It("[CLUSTER-173] [CLUSTER-170] [CLUSTER-171] [CLUSTER-172] [CLUSTER-002] [CLUSTER-012] gives the answer of the "+
		"ControlPlane kind to every change between versions of three minor versions and of other major versions, "+
		"with status.version set, not set, and not of the form vMAJOR.MINOR.PATCH", func() {
		for _, at := range sweptKubernetesStatuses {
			for _, from := range sweptKubernetesVersions {
				controlPlane := controlPlaneVersionKind.at(from, at)
				cluster := clusterVersionKind.at(from, at)
				for _, to := range sweptKubernetesVersions {
					want := controlPlaneVersionKind.change(controlPlane, to, true)
					Expect(clusterVersionKind.change(cluster, to, true)).To(Equal(want),
						"a change from %s to %s with status.version %q", from, to, at)
				}
			}
		}
	})

	It("[CLUSTER-170] [CLUSTER-171] [CLUSTER-172] [CLUSTER-002] [CLUSTER-012] names the version that the control "+
		"plane is at, or that status.version is not set yet, in the message of each rule", func() {
		for _, c := range []struct {
			from, to, at string
			message      string
		}{
			{"v1.37.0", "v1.36.8", "v1.37.0", "lowers the minor version: the control plane is at v1.37.0"},
			{"v1.37.0", "v2.37.0", "v1.37.0", "lowers the minor version: the control plane is at v1.37.0"},
			{"v1.36.8", "v1.38.0", "v1.36.8", "skips a minor version: the control plane is at v1.36.8"},
			{"v1.36.8", "v1.37.0", "", "changes the major or the minor version, but the operator has not reported " +
				"the version of the control plane in status.version yet"},
		} {
			// The API server puts "Invalid value: " before the message of a rule in the cause.
			got := clusterVersionKind.change(clusterVersionKind.at(c.from, c.at), c.to, false)
			Expect(got).To(Equal(versionAnswer{messages: []string{"Invalid value: " + c.message}}),
				"a change from %s to %s with status.version %q", c.from, c.to, c.at)
		}
	})

	It("[CLUSTER-172] [CLUSTER-012] rejects the second of two changes in a row without status.version, after a "+
		"change of the patch version", func() {
		object := clusterVersionKind.at("v1.36.2", "")
		Expect(clusterVersionKind.change(object, "v1.36.8", false).accepted).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
		got := clusterVersionKind.change(object, "v1.37.0", false)
		Expect(got.accepted).To(BeFalse())
		Expect(got.messages).To(ContainElement(ContainSubstring(cpUnreportedMessage)))
	})

	It("[CLUSTER-173] [CLUSTER-012] judges a second change by status.version, not by the spec.version that the "+
		"first one set, and accepts a change back", func() {
		object := clusterVersionKind.at("v1.36.8", "v1.36.8")
		Expect(clusterVersionKind.change(object, "v1.37.0", false).accepted).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
		got := clusterVersionKind.change(object, "v1.38.0", false)
		Expect(got.accepted).To(BeFalse())
		Expect(got.messages).To(ContainElement(ContainSubstring(cpSkipsMessage + ": " + cpAtMessage + "v1.36.8")))
		Expect(clusterVersionKind.change(object, "v1.36.8", false).accepted).To(BeTrue())
	})

	It("[CLUSTER-173] [CLUSTER-012] accepts every update that leaves spec.version as it is, every write of the "+
		"status, and the creation of an object, whatever spec.version and status.version are", func() {
		for _, versions := range [][2]string{
			{"v1.36.8", "v1.38.0"}, {"v1.38.0", "v1.36.0"}, {"v1.37.0", "v1.37.9"}, {"v1.37.0", "v1.37.0"},
			{"v2.0.0", "v1.37.0"}, {"v1.37.0", ""},
		} {
			By(fmt.Sprintf("an object at %s with status.version %q", versions[0], versions[1]))
			object := clusterVersionKind.at(versions[0], versions[1])
			Expect(unstructured.SetNestedField(object.Object, int64(5), "spec", "controlPlane", "replicas")).
				To(Succeed())
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			object.SetLabels(map[string]string{"example.com/changed": "true"})
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(unstructured.SetNestedField(object.Object, "v1.30.0", "status", "version")).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
			unstructured.RemoveNestedField(object.Object, "status", "version")
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
		}
		for _, version := range []string{"v1.0.0", "v1.36.8", "v1.37.0", "v2.1.3"} {
			Expect(k8sClient.Create(ctx, clusterVersionKind.newObject(version))).To(Succeed())
		}
	})

	It("[CLUSTER-173] [CLUSTER-012] accepts an update that changes spec.version and the boot image of every pool "+
		"at the same time, and keeps both", func() {
		object := clusterVersionKind.at("v1.36.8", "v1.36.8")
		pvc := map[string]any{"persistentVolumeClaim": map[string]any{"name": "node-image-v1.37.0"}}
		Expect(unstructured.SetNestedField(object.Object, "v1.37.0", "spec", "version")).To(Succeed())
		spec := object.Object["spec"].(map[string]any)
		setPath(spec, pvc, "nodePools", 0, "bootImage")
		Expect(k8sClient.Update(ctx, object)).To(Succeed())
		stored := getClusterSpec(object)
		Expect(stored).To(HaveKeyWithValue("version", "v1.37.0"))
		Expect(stored).To(HaveKeyWithValue("nodePools", ConsistOf(HaveKeyWithValue("bootImage", pvc))))
	})
})
