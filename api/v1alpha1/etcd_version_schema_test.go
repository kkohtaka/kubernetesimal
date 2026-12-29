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
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// These tests claim ETCD-130 of docs/specs/etcd/spec.md, and ETCD-006 with it: in this suite the operator never runs.
// The set of supported versions is the set of pinned checksums, which a test of the package etcdrelease compares with
// the enumeration of the generated CRD. These tests check what the API server does with it.

var _ = Describe("An Etcd object, while the operator is not running, with a version", func() {
	for _, version := range []string{"3.5.0", "3.5.1", "3.5.37", "3.6.0", "3.6.18", "3.7.0", "3.7.5"} {
		It(fmt.Sprintf("[ETCD-130] [ETCD-006] is accepted with the supported version %s, on create and update",
			version), func() {
			Expect(k8sClient.Create(ctx, newEtcdObject(with("version", version)))).To(Succeed())

			// The update starts from another patch version of the same minor version, because ETCD-212 rejects a
			// change of the minor version while the object has no status.version, as here.
			object := newEtcdObject(with("version", otherPatchVersion(version)))
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			object.Object["spec"] = with("version", version)
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
		})
	}

	for _, version := range []string{"3.4.20", "3.5.38", "3.6.19", "3.7.6", "3.8.0", "0.0.0", "10.20.30"} {
		It(fmt.Sprintf("[ETCD-130] [ETCD-006] is rejected with the version %s, which is not supported, with an error "+
			"that names spec.version", version), func() {
			expectRejectedOnCreateAndUpdate(with("version", version), "spec.version")
		})
	}
})

// otherPatchVersion returns a supported version of the minor version of a version of the form MAJOR.MINOR.PATCH,
// other than the version itself: patch 0, or patch 1 for patch 0.
func otherPatchVersion(version string) string {
	minor := version[:strings.LastIndex(version, ".")]
	if version == minor+".0" {
		return minor + ".1"
	}
	return minor + ".0"
}

// etcdCRDName is the name of the CustomResourceDefinition of the Etcd kind.
const etcdCRDName = "etcds.kubernetesimal.kkohtaka.org"

// readGeneratedEtcdCRD reads the CRD of the Etcd kind as make manifests generates it.
func readGeneratedEtcdCRD() *apiextensionsv1.CustomResourceDefinition {
	data, err := os.ReadFile(filepath.Join("testdata", "config", "crd", "bases", "kubernetesimal.kkohtaka.org_etcds.yaml"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var crd apiextensionsv1.CustomResourceDefinition
	ExpectWithOffset(1, yaml.Unmarshal(data, &crd)).To(Succeed())
	return &crd
}

// installEtcdCRD replaces the schema of the CRD of the Etcd kind in the API server with the one of crd, and waits until
// the API server applies it: until probe, a request that only the new schema answers as wanted, succeeds.
func installEtcdCRD(c client.Client, crd *apiextensionsv1.CustomResourceDefinition, probe func() error) {
	EventuallyWithOffset(1, func() error {
		var current apiextensionsv1.CustomResourceDefinition
		if err := c.Get(ctx, client.ObjectKey{Name: etcdCRDName}, &current); err != nil {
			return err
		}
		current.Spec.Versions = crd.Spec.Versions
		return c.Update(ctx, &current)
	}, time.Minute, 250*time.Millisecond).Should(Succeed())
	EventuallyWithOffset(1, probe, time.Minute, 250*time.Millisecond).Should(Succeed())
}

// Serial, because the test installs a CRD without the enumeration for a while, which other tests would see.
var _ = Describe("An Etcd object that an earlier version accepted with a version that is not supported", Serial, func() {
	It("[ETCD-130] [ETCD-006] can be updated when the update leaves spec.version as it is, and is rejected when it "+
		"changes spec.version to another version that is not supported", func() {
		scheme := runtime.NewScheme()
		Expect(apiextensionsv1.AddToScheme(scheme)).To(Succeed())
		crds, err := client.New(testEnv.Config, client.Options{Scheme: scheme})
		Expect(err).NotTo(HaveOccurred())

		generated := readGeneratedEtcdCRD()
		enum := generated.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"].Enum
		Expect(enum).NotTo(BeEmpty(), "the generated CRD has no enumeration of spec.version")
		DeferCleanup(func() {
			installEtcdCRD(crds, readGeneratedEtcdCRD(), func() error {
				return expectInvalid(k8sClient.Create(ctx, newEtcdObject(with("version", "3.4.22"))))
			})
		})

		By("installing the CRD of an earlier version, without the enumeration")
		earlier := generated.DeepCopy()
		version := earlier.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"]
		version.Enum = nil
		earlier.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"] = version
		installEtcdCRD(crds, earlier, func() error {
			return k8sClient.Create(ctx, newEtcdObject(with("version", "3.4.19")))
		})

		By("creating an object with 3.4.20, which the earlier version accepted")
		object := newEtcdObject(with("version", "3.4.20"))
		Expect(k8sClient.Create(ctx, object)).To(Succeed())

		By("installing the generated CRD over it")
		installEtcdCRD(crds, generated, func() error {
			return expectInvalid(k8sClient.Create(ctx, newEtcdObject(with("version", "3.4.21"))))
		})

		By("updating spec.replicas, and leaving spec.version as it is")
		stored := &unstructured.Unstructured{}
		stored.SetGroupVersionKind(object.GroupVersionKind())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
		Expect(unstructured.SetNestedField(stored.Object, int64(5), "spec", "replicas")).To(Succeed())
		Expect(k8sClient.Update(ctx, stored)).To(Succeed())

		By("changing spec.version to 3.4.21, which is not supported either")
		Expect(unstructured.SetNestedField(stored.Object, "3.4.21", "spec", "version")).To(Succeed())
		expectRejected(k8sClient.Update(ctx, stored), "spec.version")

		// A change of the minor version is judged by the version of the cluster, which the operator writes once etcd
		// reports it (ETCD-201 to ETCD-205, ETCD-212). The test writes it in its place.
		By("changing spec.version to a supported version, once status.version says that the cluster is at 3.4.20")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
		Expect(unstructured.SetNestedField(stored.Object, "3.4.20", "status", "version")).To(Succeed())
		Expect(k8sClient.Status().Update(ctx, stored)).To(Succeed())
		Expect(unstructured.SetNestedField(stored.Object, "3.5.37", "spec", "version")).To(Succeed())
		Expect(k8sClient.Update(ctx, stored)).To(Succeed())
	})
})

// expectInvalid returns nil when a request was refused as invalid, and an error otherwise.
func expectInvalid(err error) error {
	if err == nil {
		return fmt.Errorf("the request was accepted")
	}
	if !apierrors.IsInvalid(err) {
		return fmt.Errorf("the request failed for another reason: %w", err)
	}
	return nil
}
