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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim no requirement. They check what the change file of issue #516 tells users of builds of main:
// what happens to a ControlPlane object that was created before spec.podCIDR existed, once the definition that
// requires the field is installed (the risk "Objects that lack spec.podCIDR" of docs/specs/controlplane/plan.md). Its
// spec cannot be updated without the field, it can be given the field, and it can be deleted.
//
// The object is created while the definition is installed without the field, and the definition of this commit is
// installed again before the object is changed. The definition is shared by the whole suite, so the tests are
// serial and restore it in any case.

// testFinalizer stands for the finalizer that the operator puts on a ControlPlane object.
const testFinalizer = "kubernetesimal.kkohtaka.org/test"

var _ = Describe("A ControlPlane object created before spec.podCIDR existed", Serial, func() {
	var (
		crdClient client.Client
		current   *apiextensionsv1.CustomResourceDefinition
		object    *unstructured.Unstructured
	)

	// installDefinition replaces the definition of the kind and waits until the API server applies it to new objects,
	// which it shows by accepting or rejecting a probe without spec.podCIDR.
	installDefinition := func(crd *apiextensionsv1.CustomResourceDefinition, acceptsWithoutPodCIDR bool) {
		stored := &apiextensionsv1.CustomResourceDefinition{}
		ExpectWithOffset(1, crdClient.Get(ctx, client.ObjectKeyFromObject(crd), stored)).To(Succeed())
		stored.Spec = *crd.Spec.DeepCopy()
		ExpectWithOffset(1, crdClient.Update(ctx, stored)).To(Succeed())
		EventuallyWithOffset(1, func() bool {
			probe := newControlPlaneObject(controlPlaneSpecWith("podCIDR", nil))
			err := k8sClient.Create(ctx, probe, client.DryRunAll)
			return err == nil
		}, "10s", "100ms").Should(Equal(acceptsWithoutPodCIDR))
	}

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(apiextensionsv1.AddToScheme(scheme)).To(Succeed())
		var err error
		crdClient, err = client.New(testEnv.Config, client.Options{Scheme: scheme})
		Expect(err).NotTo(HaveOccurred())

		current = &apiextensionsv1.CustomResourceDefinition{}
		Expect(crdClient.Get(ctx, client.ObjectKey{Name: "controlplanes." + GroupVersion.Group}, current)).
			To(Succeed())
		DeferCleanup(func() { installDefinition(current, false) })

		By("installing the definition without spec.podCIDR")
		previous := current.DeepCopy()
		version := &previous.Spec.Versions[0]
		spec := version.Schema.OpenAPIV3Schema.Properties["spec"]
		delete(spec.Properties, "podCIDR")
		var required []string
		for _, field := range spec.Required {
			if field != "podCIDR" {
				required = append(required, field)
			}
		}
		spec.Required = required
		spec.XValidations = nil
		version.Schema.OpenAPIV3Schema.Properties["spec"] = spec
		installDefinition(previous, true)

		By("creating the object without spec.podCIDR, with a finalizer")
		object = newControlPlaneObject(controlPlaneSpecWith("podCIDR", nil))
		object.SetFinalizers([]string{testFinalizer})
		Expect(k8sClient.Create(ctx, object)).To(Succeed())
		DeferCleanup(func() {
			stored := &unstructured.Unstructured{}
			stored.SetGroupVersionKind(object.GroupVersionKind())
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored); err != nil {
				return
			}
			stored.SetFinalizers(nil)
			_ = k8sClient.Update(ctx, stored)
		})

		By("installing the definition of this commit")
		installDefinition(current, false)
	})

	getObject := func() *unstructured.Unstructured {
		stored := &unstructured.Unstructured{}
		stored.SetGroupVersionKind(object.GroupVersionKind())
		ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
		return stored
	}

	It("cannot have its spec updated without spec.podCIDR", func() {
		stored := getObject()
		Expect(unstructured.SetNestedField(stored.Object, int64(2), "spec", "replicas")).To(Succeed())
		err := k8sClient.Update(ctx, stored)
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
		Expect(err.Error()).To(ContainSubstring("spec.podCIDR"))
	})

	It("can be given spec.podCIDR, which cannot be changed afterwards", func() {
		// The rule of CP-112 compares the new value with the old one, and the API server evaluates it only when both
		// exist. So an object without the field can be given one, once.
		stored := getObject()
		Expect(unstructured.SetNestedField(stored.Object, "10.244.0.0/16", "spec", "podCIDR")).To(Succeed())
		Expect(k8sClient.Update(ctx, stored)).To(Succeed())
		Expect(getControlPlaneSpec(object)).To(HaveKeyWithValue("podCIDR", "10.244.0.0/16"))

		stored = getObject()
		Expect(unstructured.SetNestedField(stored.Object, "10.245.0.0/16", "spec", "podCIDR")).To(Succeed())
		err := k8sClient.Update(ctx, stored)
		expectRejected(err, "spec.podCIDR")
		Expect(err.Error()).To(ContainSubstring("spec.podCIDR " + immutableFieldMessage))
	})

	It("cannot be given a spec.podCIDR that overlaps spec.serviceCIDR", func() {
		stored := getObject()
		Expect(unstructured.SetNestedField(stored.Object, "10.96.0.0/16", "spec", "podCIDR")).To(Succeed())
		expectOverlapRejected(k8sClient.Update(ctx, stored))
	})

	It("is deleted once its finalizer is removed", func() {
		Expect(k8sClient.Delete(ctx, getObject())).To(Succeed())

		stored := getObject()
		Expect(stored.GetDeletionTimestamp()).NotTo(BeNil())
		stored.SetFinalizers(nil)
		Expect(k8sClient.Update(ctx, stored)).To(Succeed())

		Eventually(func() bool {
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(object), &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": GroupVersion.String(), "kind": "ControlPlane",
			}})
			return apierrors.IsNotFound(err)
		}, "10s", "100ms").Should(BeTrue())
	})
})
