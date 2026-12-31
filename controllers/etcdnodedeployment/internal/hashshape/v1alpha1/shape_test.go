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
	"reflect"
	"slices"
	"testing"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestShapeHasEveryOtherField checks that the shape has every field of the API types but ContainerDiskImage,
// DataDisk, and VirtualMachine, in the same order and of the same type, so that a field that is added to EtcdNodeSpec
// later is not left out of the hash without notice. Such a field has to be added after the shape, as
// ContainerDiskImage, DataDisk, and VirtualMachine are, to keep ETCD-068, ETCD-181, and ETCD-232.
func TestShapeHasEveryOtherField(t *testing.T) {
	for _, tc := range []struct {
		api, shape reflect.Type
		skip       []string
	}{
		{
			api:   reflect.TypeFor[kubernetesimalv1alpha1.EtcdNodeTemplateSpec](),
			shape: reflect.TypeFor[EtcdNodeTemplateSpec](),
		},
		{
			api:   reflect.TypeFor[kubernetesimalv1alpha1.EtcdNodeSpec](),
			shape: reflect.TypeFor[EtcdNodeSpec](),
			skip:  []string{"ContainerDiskImage", "DataDisk", "VirtualMachine"},
		},
	} {
		t.Run(tc.api.Name(), func(t *testing.T) {
			if tc.api.Name() != tc.shape.Name() {
				t.Errorf("the shape is named %s, not %s", tc.shape.Name(), tc.api.Name())
			}
			var want []reflect.StructField
			for i := range tc.api.NumField() {
				if f := tc.api.Field(i); !slices.Contains(tc.skip, f.Name) {
					want = append(want, f)
				}
			}
			if tc.shape.NumField() != len(want) {
				t.Fatalf("the shape has %d fields, want %d", tc.shape.NumField(), len(want))
			}
			for i, w := range want {
				got := tc.shape.Field(i)
				if got.Name != w.Name || got.Anonymous != w.Anonymous {
					t.Errorf("field %d of the shape is %s, want %s", i, got.Name, w.Name)
					continue
				}
				// The spec of the template is the shape's own type, which the other case checks.
				if w.Name != "Spec" && got.Type != w.Type {
					t.Errorf("the field %s of the shape is a %s, want a %s", got.Name, got.Type, w.Type)
				}
			}
		})
	}
}

// TestFromTemplate checks that FromTemplate copies every field, and returns the reference of the containerDisk.
func TestFromTemplate(t *testing.T) {
	template := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	template.Labels = map[string]string{"app": "etcd"}
	spec := &template.Spec
	spec.Version = "3.5.1"
	spec.ImagePersistentVolumeClaimRef.Name = "claim"
	spec.ContainerDiskImage = "image"
	spec.LoginPasswordSecretKeySelector = &spec.CACertificateRef
	for i, ref := range []*string{
		&spec.CACertificateRef.Name, &spec.CAPrivateKeyRef.Name, &spec.ClientCertificateRef.Name,
		&spec.ClientPrivateKeyRef.Name, &spec.SSHPrivateKeyRef.Name, &spec.SSHPublicKeyRef.Name, &spec.ServiceRef.Name,
	} {
		*ref = string(rune('a' + i))
	}
	spec.AsFirstNode = true

	shape, image := FromTemplate(template)
	if image != "image" {
		t.Errorf("FromTemplate() returned the image %q, want %q", image, "image")
	}
	if !reflect.DeepEqual(shape.ObjectMeta, template.ObjectMeta) {
		t.Errorf("FromTemplate() returned the metadata %v, want %v", shape.ObjectMeta, template.ObjectMeta)
	}
	got, want := reflect.ValueOf(shape.Spec), reflect.ValueOf(*spec)
	for i := range got.NumField() {
		name := got.Type().Field(i).Name
		if !reflect.DeepEqual(got.Field(i).Interface(), want.FieldByName(name).Interface()) {
			t.Errorf("FromTemplate() returned %s = %v, want %v", name, got.Field(i), want.FieldByName(name))
		}
	}
}
