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
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim ETCD-201 to ETCD-204 and ETCD-212 of docs/specs/etcd/spec.md, and ETCD-006 with them: in this
// suite the operator never runs, so the API server judges every change by the status.version that the test writes in
// its place, or by its absence.

const (
	// lowersMessage, skipsMessage, minimumMessage, and unreportedMessage are what the errors of ETCD-201, ETCD-202,
	// ETCD-203, and ETCD-212 say, besides the versions that they name.
	lowersMessage     = "lowers the minor version"
	skipsMessage      = "skips a minor version"
	minimumMessage    = "needs a later patch version first"
	unreportedMessage = "before the operator has reported the version of the cluster in status.version"
)

// etcdAt creates an Etcd object with spec.version version, and writes status.version as the operator would, unless
// cluster is empty. It returns the object as the API server stores it.
func etcdAt(version, cluster string) *unstructured.Unstructured {
	object := newEtcdObject(with("version", version))
	ExpectWithOffset(1, k8sClient.Create(ctx, object)).To(Succeed())
	if cluster != "" {
		ExpectWithOffset(1, unstructured.SetNestedField(object.Object, cluster, "status", "version")).To(Succeed())
		ExpectWithOffset(1, k8sClient.Status().Update(ctx, object)).To(Succeed(), "the status was not written")
	}
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	got, _, err := unstructured.NestedString(stored.Object, "status", "version")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, got).To(Equal(cluster), "the API server does not keep status.version")
	return stored
}

// changeVersion updates spec.version of an object to version.
func changeVersion(object *unstructured.Unstructured, version string) error {
	ExpectWithOffset(1, unstructured.SetNestedField(object.Object, version, "spec", "version")).To(Succeed())
	return k8sClient.Update(ctx, object)
}

// expectVersionRejected expects that a request was refused as invalid, with a cause on the field spec.version whose
// message holds every one of parts.
func expectVersionRejected(err error, parts ...string) {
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

// versionChange is a change of spec.version from one version to another, while status.version is cluster, or absent
// when cluster is empty. A change that is rejected has the parts of the message that the error must hold.
type versionChange struct {
	claims   string
	cluster  string
	from, to string
	rejected []string
}

func (c versionChange) String() string {
	cluster := "without status.version"
	if c.cluster != "" {
		cluster = "while status.version is " + c.cluster
	}
	outcome := "is accepted"
	if c.rejected != nil {
		outcome = fmt.Sprintf("is rejected with an error on spec.version that says %q", c.rejected)
	}
	return fmt.Sprintf("%s [ETCD-006] a change of spec.version from %s to %s %s %s", c.claims, c.from, c.to, cluster,
		outcome)
}

var versionChanges = []versionChange{
	// A lower minor version, and another major version (ETCD-201).
	{claims: "[ETCD-201]", cluster: "3.7.5", from: "3.7.5", to: "3.6.18", rejected: []string{lowersMessage, "3.7.5"}},
	{claims: "[ETCD-201]", cluster: "3.7.5", from: "3.7.5", to: "3.5.37", rejected: []string{lowersMessage, "3.7.5"}},
	{claims: "[ETCD-201]", cluster: "3.6.18", from: "3.6.18", to: "3.5.37",
		rejected: []string{lowersMessage, "3.6.18"}},
	{claims: "[ETCD-201]", cluster: "3.6.0", from: "3.7.5", to: "3.5.37", rejected: []string{lowersMessage, "3.6.0"}},
	{claims: "[ETCD-201] [ETCD-204]", cluster: "4.0.0", from: "3.5.6", to: "3.5.7",
		rejected: []string{lowersMessage, "4.0.0"}},

	// A skipped minor version (ETCD-202), also when spec.version is ahead of the cluster already.
	{claims: "[ETCD-202]", cluster: "3.5.37", from: "3.5.37", to: "3.7.5", rejected: []string{skipsMessage, "3.5.37"}},
	{claims: "[ETCD-202]", cluster: "3.5.37", from: "3.6.18", to: "3.7.5", rejected: []string{skipsMessage, "3.5.37"}},
	{claims: "[ETCD-202]", cluster: "3.5.32", from: "3.5.32", to: "3.7.0", rejected: []string{skipsMessage, "3.5.32"}},
	{claims: "[ETCD-202] [ETCD-204]", cluster: "3.4.20", from: "3.5.6", to: "3.6.0",
		rejected: []string{skipsMessage, "3.4.20"}},

	// The next minor version from below the minimum patch version (ETCD-203), judged by the lowest version that a
	// member runs, not by spec.version.
	{claims: "[ETCD-203]", cluster: "3.5.31", from: "3.5.31", to: "3.6.18",
		rejected: []string{minimumMessage, "3.5.31", "3.5.32", "3.6.11"}},
	{claims: "[ETCD-203]", cluster: "3.5.0", from: "3.5.0", to: "3.6.0",
		rejected: []string{minimumMessage, "3.5.0", "3.5.32", "3.6.11"}},
	{claims: "[ETCD-203]", cluster: "3.6.10", from: "3.6.10", to: "3.7.5",
		rejected: []string{minimumMessage, "3.6.10", "3.5.32", "3.6.11"}},
	{claims: "[ETCD-203]", cluster: "3.5.6", from: "3.5.32", to: "3.6.18",
		rejected: []string{minimumMessage, "3.5.6", "3.5.32", "3.6.11"}},

	// The changes that are accepted (ETCD-204): the next minor version from the minimum patch version or above, ...
	{claims: "[ETCD-204]", cluster: "3.5.32", from: "3.5.32", to: "3.6.0"},
	{claims: "[ETCD-204]", cluster: "3.5.37", from: "3.5.37", to: "3.6.18"},
	{claims: "[ETCD-204]", cluster: "3.6.11", from: "3.6.11", to: "3.7.0"},
	{claims: "[ETCD-204]", cluster: "3.6.18", from: "3.6.18", to: "3.7.5"},
	// ... a higher or a lower patch version of the minor version of the cluster, ...
	{claims: "[ETCD-204]", cluster: "3.6.12", from: "3.6.12", to: "3.6.18"},
	{claims: "[ETCD-204]", cluster: "3.6.12", from: "3.6.12", to: "3.6.0"},
	{claims: "[ETCD-204]", cluster: "3.5.1", from: "3.5.1", to: "3.5.6"},
	// ... back to the earlier minor version, and to another version of the target, while an update is in progress, ...
	{claims: "[ETCD-204]", cluster: "3.6.18", from: "3.7.5", to: "3.6.18"},
	{claims: "[ETCD-204]", cluster: "3.6.18", from: "3.7.5", to: "3.6.10"},
	{claims: "[ETCD-204]", cluster: "3.6.18", from: "3.7.5", to: "3.7.4"},
	// ... and the next minor version of a cluster at a version that is not supported, which has no minimum.
	{claims: "[ETCD-204]", cluster: "3.4.20", from: "3.5.6", to: "3.5.7"},

	// Before the operator has reported the version of the cluster, only the patch version can change (ETCD-212), and
	// the minimum patch version is not checked yet.
	{claims: "[ETCD-212]", from: "3.5.37", to: "3.6.18", rejected: []string{unreportedMessage}},
	{claims: "[ETCD-212]", from: "3.5.37", to: "3.7.5", rejected: []string{unreportedMessage}},
	{claims: "[ETCD-212]", from: "3.7.5", to: "3.6.18", rejected: []string{unreportedMessage}},
	{claims: "[ETCD-212]", from: "3.6.18", to: "3.5.37", rejected: []string{unreportedMessage}},
	{claims: "[ETCD-212] [ETCD-204]", from: "3.5.6", to: "3.5.37"},
	{claims: "[ETCD-212] [ETCD-204]", from: "3.5.37", to: "3.5.1"},
	{claims: "[ETCD-212] [ETCD-204]", from: "3.6.0", to: "3.6.18"},
}

var _ = Describe("An Etcd object, while the operator is not running", func() {
	for _, change := range versionChanges {
		It(change.String(), func() {
			object := etcdAt(change.from, change.cluster)
			err := changeVersion(object, change.to)
			if change.rejected == nil {
				Expect(err).NotTo(HaveOccurred())
				return
			}
			expectVersionRejected(err, change.rejected...)
		})
	}

	It("[ETCD-212] [ETCD-006] rejects the second of two changes of the minor version in a row without "+
		"status.version, after a change of the patch version", func() {
		object := etcdAt("3.5.31", "")
		Expect(changeVersion(object, "3.5.37")).To(Succeed())
		expectVersionRejected(changeVersion(object, "3.6.18"), unreportedMessage)
	})

	It("[ETCD-204] [ETCD-006] accepts every update that leaves spec.version as it is, and every write of the status, "+
		"whatever spec.version and status.version are", func() {
		for _, versions := range [][2]string{
			{"3.5.6", "3.7.5"}, {"3.7.5", "3.5.0"}, {"3.6.0", "3.6.18"}, {"3.5.0", "3.5.0"}, {"3.7.5", ""},
		} {
			By(fmt.Sprintf("an object at %s with status.version %q", versions[0], versions[1]))
			object := etcdAt(versions[0], versions[1])
			Expect(unstructured.SetNestedField(object.Object, int64(5), "spec", "replicas")).To(Succeed())
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			object.SetLabels(map[string]string{"example.com/changed": "true"})
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(unstructured.SetNestedField(object.Object, "3.6.18", "status", "version")).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
			unstructured.RemoveNestedField(object.Object, "status", "version")
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
		}
	})

	It("[ETCD-204] [ETCD-006] accepts the creation of an object of every minor version", func() {
		for _, version := range []string{"3.5.0", "3.5.31", "3.6.0", "3.6.10", "3.7.0", "3.7.5"} {
			Expect(k8sClient.Create(ctx, newEtcdObject(with("version", version)))).To(Succeed())
		}
	})
})

// Serial, because the test installs a CRD without the pattern and the enumeration for a while, which other tests
// would see.
var _ = Describe("An Etcd object that an earlier version accepted with a version that is not of the form "+
	"MAJOR.MINOR.PATCH", Serial, func() {
	It("[ETCD-212] [ETCD-006] accepts a change to another minor version without status.version", func() {
		scheme := runtime.NewScheme()
		Expect(apiextensionsv1.AddToScheme(scheme)).To(Succeed())
		crds, err := client.New(testEnv.Config, client.Options{Scheme: scheme})
		Expect(err).NotTo(HaveOccurred())

		generated := readGeneratedEtcdCRD()
		DeferCleanup(func() {
			installEtcdCRD(crds, readGeneratedEtcdCRD(), func() error {
				return expectInvalid(k8sClient.Create(ctx, newEtcdObject(with("version", "v3.5"))))
			})
		})

		By("installing the CRD of an earlier version, without the pattern and the enumeration")
		earlier := generated.DeepCopy()
		version := earlier.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"]
		version.Enum = nil
		version.Pattern = ""
		earlier.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"] = version
		installEtcdCRD(crds, earlier, func() error {
			return k8sClient.Create(ctx, newEtcdObject(with("version", "v3.4")))
		})

		By("creating an object with v3.5, which the earlier version accepted")
		object := newEtcdObject(with("version", "v3.5"))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		By("installing the generated CRD over it")
		installEtcdCRD(crds, generated, func() error {
			return expectInvalid(k8sClient.Create(ctx, newEtcdObject(with("version", "v3.6"))))
		})

		By("changing spec.version to 3.6.18")
		stored := &unstructured.Unstructured{}
		stored.SetGroupVersionKind(object.GroupVersionKind())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
		Expect(changeVersion(stored, "3.6.18")).To(Succeed())
	})
})
