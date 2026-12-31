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
	"k8s.io/apimachinery/pkg/api/resource"
)

// DefaultVirtualMachineCPUs and DefaultVirtualMachineMemory are the default size of the virtual machine of an etcd
// member: the size of an object without spec.virtualMachine, and the smallest size that is accepted.
var (
	DefaultVirtualMachineCPUs   int32 = 1
	DefaultVirtualMachineMemory       = resource.MustParse("2Gi")
)

// VirtualMachine is the size of the virtual machine of each etcd member.
// +kubebuilder:validation:XValidation:rule="!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0",message="memory must be a whole number of bytes",fieldPath=".memory"
// +kubebuilder:validation:XValidation:rule="!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0",message="memory must be at least 2Gi",fieldPath=".memory"
type VirtualMachine struct {
	// CPUs is the number of virtual CPUs that the guest has. At least 1.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +optional
	CPUs *int32 `json:"cpus,omitempty"`

	// Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
	// of bytes, at least 2Gi.
	// +kubebuilder:default="2Gi"
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
}

// VirtualMachineSize is the size of the virtual machine of a member with the defaults applied.
type VirtualMachineSize struct {
	// CPUs is the number of virtual CPUs.
	CPUs int32
	// Memory is the memory in bytes.
	Memory int64
}

// Size returns the size that v gives, with the default size for a nil v and the default of each field that v does not
// set.
func (v *VirtualMachine) Size() VirtualMachineSize {
	size := VirtualMachineSize{CPUs: DefaultVirtualMachineCPUs, Memory: DefaultVirtualMachineMemory.Value()}
	if v == nil {
		return size
	}
	if v.CPUs != nil {
		size.CPUs = *v.CPUs
	}
	if v.Memory != nil {
		size.Memory = v.Memory.Value()
	}
	return size
}

// IsDefault says whether the size is the default size, one virtual CPU and 2Gi.
func (s VirtualMachineSize) IsDefault() bool {
	return s == (&VirtualMachine{}).Size()
}

// VirtualMachine returns the size as a VirtualMachine with both fields set and the memory in its canonical form, or
// nil for the default size, so that the default size written out and an absent field give the same value.
func (s VirtualMachineSize) VirtualMachine() *VirtualMachine {
	if s.IsDefault() {
		return nil
	}
	cpus := s.CPUs
	return &VirtualMachine{CPUs: &cpus, Memory: resource.NewQuantity(s.Memory, resource.BinarySI)}
}
