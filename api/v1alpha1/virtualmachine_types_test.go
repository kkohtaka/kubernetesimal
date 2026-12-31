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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
)

// TestVirtualMachineSize checks the helper that every part of the operator reads the size of the members through: the
// defaults of ETCD-224 for an absent field and for an absent part of it, and the term "size of the members" that
// ETCD-227 relies on, by which the same number of bytes written another way is the same size.
func TestVirtualMachineSize(t *testing.T) {
	memory := func(s string) *resource.Quantity { return ptr.To(resource.MustParse(s)) }
	defaultSize := VirtualMachineSize{CPUs: 1, Memory: 2147483648}

	for _, tc := range []struct {
		name      string
		vm        *VirtualMachine
		want      VirtualMachineSize
		isDefault bool
	}{
		{name: "no field", vm: nil, want: defaultSize, isDefault: true},
		{name: "an empty field", vm: &VirtualMachine{}, want: defaultSize, isDefault: true},
		{name: "the default size written out", vm: &VirtualMachine{CPUs: ptr.To[int32](1), Memory: memory("2Gi")},
			want: defaultSize, isDefault: true},
		{name: "2Gi written as 2048Mi", vm: &VirtualMachine{Memory: memory("2048Mi")}, want: defaultSize,
			isDefault: true},
		{name: "2Gi written in bytes", vm: &VirtualMachine{Memory: memory("2147483648")}, want: defaultSize,
			isDefault: true},
		{name: "two virtual CPUs", vm: &VirtualMachine{CPUs: ptr.To[int32](2)},
			want: VirtualMachineSize{CPUs: 2, Memory: 2147483648}},
		{name: "3Gi", vm: &VirtualMachine{Memory: memory("3Gi")},
			want: VirtualMachineSize{CPUs: 1, Memory: 3221225472}},
		{name: "3G", vm: &VirtualMachine{CPUs: ptr.To[int32](4), Memory: memory("3G")},
			want: VirtualMachineSize{CPUs: 4, Memory: 3000000000}},
	} {
		t.Run("[ETCD-224] [ETCD-227] "+tc.name, func(t *testing.T) {
			got := tc.vm.Size()
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.isDefault, got.IsDefault())
		})
	}
}

// TestVirtualMachineSizeVirtualMachine checks the form of the size that goes into the template of the members: none
// for the default size, so that an object without the field and one with the default size written out have the same
// template (ETCD-227, ETCD-232), and otherwise both fields with the memory in one form, so that the same size written
// another way has the same template.
func TestVirtualMachineSizeVirtualMachine(t *testing.T) {
	t.Run("[ETCD-227] [ETCD-232] the default size has no field", func(t *testing.T) {
		assert.Nil(t, (*VirtualMachine)(nil).Size().VirtualMachine())
		assert.Nil(t, (&VirtualMachine{Memory: ptr.To(resource.MustParse("2048Mi"))}).Size().VirtualMachine())
	})

	t.Run("[ETCD-227] another size has both fields in one form", func(t *testing.T) {
		a := (&VirtualMachine{Memory: ptr.To(resource.MustParse("3Gi"))}).Size().VirtualMachine()
		b := (&VirtualMachine{CPUs: ptr.To[int32](1), Memory: ptr.To(resource.MustParse("3072Mi"))}).Size().
			VirtualMachine()
		require.NotNil(t, a)
		require.NotNil(t, b)
		assert.Equal(t, a, b)
		require.NotNil(t, a.CPUs)
		assert.Equal(t, int32(1), *a.CPUs)
		require.NotNil(t, a.Memory)
		assert.Equal(t, "3Gi", a.Memory.String())

		c := (&VirtualMachine{CPUs: ptr.To[int32](2)}).Size().VirtualMachine()
		require.NotNil(t, c)
		assert.Equal(t, int32(2), *c.CPUs)
		assert.Equal(t, "2Gi", c.Memory.String())
	})
}
