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

package harness

import (
	"context"
	"errors"
	"fmt"

	"github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// EarlierEtcdVersionDefault is the default of spec.version of an Etcd object in v0.1.0 and the releases after it,
// until issue #756 made the field required (ETCD-199).
const EarlierEtcdVersionDefault = "3.5.1"

// etcdCRDName is the name of the CustomResourceDefinition of the Etcd kind.
const etcdCRDName = "etcds.kubernetesimal.kkohtaka.org"

// WithEarlierEtcdSchema makes the API server serve the schema of the Etcd kind as the releases before issue #756 had
// it: spec.version is optional and defaults to EarlierEtcdVersionDefault. Everything else is the schema of this tree.
// It returns once the API server gives an object without spec.version that default, and returns a function that puts
// the schema of this tree back and returns once the API server applies it again. Objects are created in namespace to
// find out what the API server applies, by a dry run, so that nothing is stored.
func WithEarlierEtcdSchema(ctx context.Context, namespace string) (restore func()) {
	crd := &unstructured.Unstructured{}
	crd.SetAPIVersion("apiextensions.k8s.io/v1")
	crd.SetKind("CustomResourceDefinition")
	gomega.ExpectWithOffset(1, K8sClient.Get(ctx, client.ObjectKey{Name: etcdCRDName}, crd)).To(gomega.Succeed())
	saved := runtime.DeepCopyJSONValue(crd.Object["spec"]).(map[string]any)
	savedDefault, _, err := unstructured.NestedString(versionSchema(saved), "default")
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())

	replaceEtcdCRDSpec(ctx, func(spec map[string]any) {
		version := versionSchema(spec)
		version["default"] = EarlierEtcdVersionDefault
		specSchema := etcdSpecSchema(spec)
		required, _, _ := unstructured.NestedStringSlice(specSchema, "required")
		var kept []any
		for _, field := range required {
			if field != "version" {
				kept = append(kept, field)
			}
		}
		if len(kept) == 0 {
			delete(specSchema, "required")
		} else {
			specSchema["required"] = kept
		}
	})
	gomega.EventuallyWithOffset(1, versionWithout(ctx, namespace), Timeout, Interval).
		Should(gomega.Equal(EarlierEtcdVersionDefault), "the API server does not apply the earlier schema")

	return func() {
		replaceEtcdCRDSpec(ctx, func(spec map[string]any) {
			for field := range spec {
				delete(spec, field)
			}
			for field, value := range runtime.DeepCopyJSONValue(saved).(map[string]any) {
				spec[field] = value
			}
		})
		gomega.EventuallyWithOffset(1, versionWithout(ctx, namespace), Timeout, Interval).
			Should(gomega.Equal(savedDefault), "the API server does not apply the schema of this tree again")
	}
}

// replaceEtcdCRDSpec changes the spec of the CustomResourceDefinition of the Etcd kind.
func replaceEtcdCRDSpec(ctx context.Context, change func(spec map[string]any)) {
	crd := &unstructured.Unstructured{}
	crd.SetAPIVersion("apiextensions.k8s.io/v1")
	crd.SetKind("CustomResourceDefinition")
	crd.SetName(etcdCRDName)
	Change(ctx, K8sClient, crd, func() {
		spec, ok := crd.Object["spec"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "the CustomResourceDefinition has no spec")
		change(spec)
	})
}

// etcdSpecSchema returns the schema of spec of the only version of the Etcd kind, from the spec of its
// CustomResourceDefinition.
func etcdSpecSchema(crdSpec map[string]any) map[string]any {
	versions, ok := crdSpec["versions"].([]any)
	gomega.Expect(ok && len(versions) == 1).To(gomega.BeTrue(), "the Etcd kind does not have one version")
	properties, found, err := unstructured.NestedFieldNoCopy(versions[0].(map[string]any),
		"schema", "openAPIV3Schema", "properties", "spec")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(found).To(gomega.BeTrue(), "the Etcd kind has no schema of spec")
	schema, ok := properties.(map[string]any)
	gomega.Expect(ok).To(gomega.BeTrue(), "the schema of spec is not an object")
	return schema
}

// versionSchema returns the schema of spec.version of the Etcd kind, from the spec of its CustomResourceDefinition.
func versionSchema(crdSpec map[string]any) map[string]any {
	return etcdSpecSchema(crdSpec)["properties"].(map[string]any)["version"].(map[string]any)
}

// versionWithout returns the version that the API server gives an Etcd object that is created without one, in a
// dry run, or "" when it gives none or rejects the object because the field is missing.
func versionWithout(ctx context.Context, namespace string) func() (string, error) {
	return func() (string, error) {
		e := kubernetesimalv1alpha1.Etcd{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "schema-probe"},
			Spec: kubernetesimalv1alpha1.EtcdSpec{
				BootImage: &kubernetesimalv1alpha1.BootImage{
					PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: BootImage},
				},
			},
		}
		err := K8sClient.Create(ctx, &e, client.DryRunAll)
		switch {
		case apierrors.IsInvalid(err):
			var status apierrors.APIStatus
			if errors.As(err, &status) && status.Status().Details != nil {
				for _, cause := range status.Status().Details.Causes {
					if cause.Field == "spec.version" && cause.Type == metav1.CauseTypeFieldValueRequired {
						return "", nil
					}
				}
			}
			return "", fmt.Errorf("the object was rejected for another reason: %w", err)
		case err != nil:
			return "", err
		case e.Spec.Version == nil:
			return "", nil
		}
		return *e.Spec.Version, nil
	}
}

// UnsupportedEtcdVersion is a version of etcd that the operator does not support (ETCD-130), and that the releases
// before the enumeration of spec.version accepted.
const UnsupportedEtcdVersion = "3.4.20"

// WithEtcdSchemaBeforeVersionRules makes the API server serve the schema of the Etcd kind as the releases before issue
// #735 had it: without the rules at the root of the schema that judge a change of spec.version (ETCD-201 to ETCD-203,
// ETCD-212), and without status.version. It also leaves out the enumeration of spec.version, as the releases before
// ETCD-130 did, so that an object can have a version that is not supported. Everything else is the schema of this
// tree. It returns once the API server applies the schema, and returns a function that puts the schema of this tree
// back and returns once the API server applies it again. Objects are created in namespace to find out what the API
// server applies, by a dry run, so that nothing is stored.
func WithEtcdSchemaBeforeVersionRules(ctx context.Context, namespace string) (restore func()) {
	crd := &unstructured.Unstructured{}
	crd.SetAPIVersion("apiextensions.k8s.io/v1")
	crd.SetKind("CustomResourceDefinition")
	gomega.ExpectWithOffset(1, K8sClient.Get(ctx, client.ObjectKey{Name: etcdCRDName}, crd)).To(gomega.Succeed())
	saved := runtime.DeepCopyJSONValue(crd.Object["spec"]).(map[string]any)

	replaceEtcdCRDSpec(ctx, func(spec map[string]any) {
		root := etcdRootSchema(spec)
		delete(root, "x-kubernetes-validations")
		if status, ok := root["properties"].(map[string]any)["status"].(map[string]any); ok {
			delete(status["properties"].(map[string]any), "version")
		}
		delete(versionSchema(spec), "enum")
	})
	gomega.EventuallyWithOffset(1, acceptsVersion(ctx, namespace, UnsupportedEtcdVersion), Timeout, Interval).
		Should(gomega.BeTrue(), "the API server does not apply the earlier schema")

	return func() {
		replaceEtcdCRDSpec(ctx, func(spec map[string]any) {
			for field := range spec {
				delete(spec, field)
			}
			for field, value := range runtime.DeepCopyJSONValue(saved).(map[string]any) {
				spec[field] = value
			}
		})
		gomega.EventuallyWithOffset(1, acceptsVersion(ctx, namespace, UnsupportedEtcdVersion), Timeout, Interval).
			Should(gomega.BeFalse(), "the API server does not apply the schema of this tree again")
	}
}

// etcdRootSchema returns the schema of the only version of the Etcd kind at its root, from the spec of its
// CustomResourceDefinition.
func etcdRootSchema(crdSpec map[string]any) map[string]any {
	versions, ok := crdSpec["versions"].([]any)
	gomega.Expect(ok && len(versions) == 1).To(gomega.BeTrue(), "the Etcd kind does not have one version")
	schema, found, err := unstructured.NestedFieldNoCopy(versions[0].(map[string]any), "schema", "openAPIV3Schema")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(found).To(gomega.BeTrue(), "the Etcd kind has no schema")
	root, ok := schema.(map[string]any)
	gomega.Expect(ok).To(gomega.BeTrue(), "the schema is not an object")
	return root
}

// acceptsVersion returns whether the API server accepts an Etcd object of a version, in a dry run.
func acceptsVersion(ctx context.Context, namespace, version string) func() (bool, error) {
	return func() (bool, error) {
		e := kubernetesimalv1alpha1.Etcd{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "schema-probe"},
			Spec: kubernetesimalv1alpha1.EtcdSpec{
				Version: &version,
				BootImage: &kubernetesimalv1alpha1.BootImage{
					PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: BootImage},
				},
			},
		}
		err := K8sClient.Create(ctx, &e, client.DryRunAll)
		switch {
		case apierrors.IsInvalid(err):
			return false, nil
		case err != nil:
			return false, err
		}
		return true, nil
	}
}
