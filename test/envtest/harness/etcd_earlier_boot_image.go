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

// earlierImageClaimField is the field of an Etcd object that named the PersistentVolumeClaim of its boot image in v0.1.0
// and the releases after it, until issue #769 removed it in favour of spec.bootImage.
const earlierImageClaimField = "imagePersistentVolumeClaimRef"

// WithEarlierBootImageSchema makes the API server serve the schema of the Etcd kind with the field
// spec.imagePersistentVolumeClaimRef, as the releases before issue #769 had it, and spec.bootImage optional.
// Everything else is the schema of this tree. It returns once the API server keeps the field of an object that is
// created with it, and returns a function that puts the schema of this tree back and returns once the API server
// applies it again. Objects are created in namespace to find out what the API server applies, by a dry run, so that
// nothing is stored.
func WithEarlierBootImageSchema(ctx context.Context, namespace string) (restore func()) {
	crd := &unstructured.Unstructured{}
	crd.SetAPIVersion("apiextensions.k8s.io/v1")
	crd.SetKind("CustomResourceDefinition")
	gomega.ExpectWithOffset(1, K8sClient.Get(ctx, client.ObjectKey{Name: etcdCRDName}, crd)).To(gomega.Succeed())
	saved := runtime.DeepCopyJSONValue(crd.Object["spec"]).(map[string]any)

	replaceEtcdCRDSpec(ctx, func(spec map[string]any) {
		specSchema := etcdSpecSchema(spec)
		specSchema["properties"].(map[string]any)[earlierImageClaimField] = map[string]any{
			"type":     "object",
			"required": []any{"name"},
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "minLength": int64(1)},
			},
		}
		required, _, _ := unstructured.NestedStringSlice(specSchema, "required")
		var kept []any
		for _, field := range required {
			if field != "bootImage" {
				kept = append(kept, field)
			}
		}
		if len(kept) == 0 {
			delete(specSchema, "required")
		} else {
			specSchema["required"] = kept
		}
	})
	gomega.EventuallyWithOffset(1, earlierImageClaimKept(ctx, namespace), Timeout, Interval).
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
		gomega.EventuallyWithOffset(1, earlierImageClaimKept(ctx, namespace), Timeout, Interval).
			Should(gomega.BeFalse(), "the API server does not apply the schema of this tree again")
	}
}

// earlierImageClaimKept reports whether the API server accepts an Etcd object that names its boot image with
// spec.imagePersistentVolumeClaimRef alone and keeps the field, in a dry run. It reports false when the API server
// rejects the object because spec.bootImage is missing.
func earlierImageClaimKept(ctx context.Context, namespace string) func() (bool, error) {
	return func() (bool, error) {
		e := NewEarlierEtcdObject(namespace, "schema-probe", 1, BootImage)
		err := K8sClient.Create(ctx, e, client.DryRunAll)
		switch {
		case apierrors.IsInvalid(err):
			var status apierrors.APIStatus
			if errors.As(err, &status) && status.Status().Details != nil {
				for _, cause := range status.Status().Details.Causes {
					if cause.Field == "spec.bootImage" && cause.Type == metav1.CauseTypeFieldValueRequired {
						return false, nil
					}
				}
			}
			return false, fmt.Errorf("the object was rejected for another reason: %w", err)
		case err != nil:
			return false, err
		}
		_, found, err := unstructured.NestedMap(e.Object, "spec", earlierImageClaimField)
		return found, err
	}
}

// NewEarlierEtcdObject returns an Etcd object of version 3.5.1 as a release before issue #769 created it: with
// replicas members, whose boot image is the PersistentVolumeClaim claim named by spec.imagePersistentVolumeClaimRef,
// and without spec.bootImage. The Go type has no field for it, so the object is unstructured.
func NewEarlierEtcdObject(namespace, name string, replicas int64, claim string) *unstructured.Unstructured {
	e := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"version":              "3.5.1",
			"replicas":             replicas,
			earlierImageClaimField: map[string]any{"name": claim},
		},
	}}
	e.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind("Etcd"))
	e.SetNamespace(namespace)
	e.SetName(name)
	return e
}

// MoveToEarlierBootImage rewrites an Etcd object as a release before issue #769 stored it: the name of the claim of
// spec.bootImage.persistentVolumeClaim moves to spec.imagePersistentVolumeClaimRef, and spec.bootImage goes. The
// schema of WithEarlierBootImageSchema has to be served, and the operator should not run, since this tree reads such
// an object as one without a boot image.
//
// This stands in for a cluster that the earlier release built: the template of the members carries only the name of
// the claim, whichever field named it, and its hash is pinned (ETCD-068), so the members that this tree built from
// spec.bootImage are the ones that the earlier release built from the other field.
func MoveToEarlierBootImage(ctx context.Context, e client.Object) {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind("Etcd"))
	object.SetNamespace(e.GetNamespace())
	object.SetName(e.GetName())
	Change(ctx, K8sClient, object, func() {
		claim, found, err := unstructured.NestedString(object.Object, "spec", "bootImage", "persistentVolumeClaim", "name")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue(), "the object does not name a claim in spec.bootImage")
		unstructured.RemoveNestedField(object.Object, "spec", "bootImage")
		gomega.Expect(unstructured.SetNestedField(object.Object, claim, "spec", earlierImageClaimField, "name")).
			To(gomega.Succeed())
	})
	_, found, err := EarlierImageClaim(ctx, e)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	gomega.ExpectWithOffset(1, found).To(gomega.BeTrue(), "the API server dropped spec.imagePersistentVolumeClaimRef")
}

// EarlierImageClaim returns the name that spec.imagePersistentVolumeClaimRef of an Etcd object has as the API server
// serves it now, and whether the object has the field at all.
func EarlierImageClaim(ctx context.Context, e client.Object) (string, bool, error) {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind("Etcd"))
	if err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), object); err != nil {
		return "", false, err
	}
	return unstructured.NestedString(object.Object, "spec", earlierImageClaimField, "name")
}
