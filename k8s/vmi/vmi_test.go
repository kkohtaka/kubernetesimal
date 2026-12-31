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

package k8s

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	kubevirtv1 "kubevirt.io/api/core/v1"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

// TestSize checks the options that give a virtual machine its size, as ETCD-226 says for a member: the memory as the
// only request, no request for CPU, no limit, no memory of the guest of its own, and spec.domain.cpu.cores only for
// more than one virtual CPU.
func TestSize(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   []k8s_object.ObjectOption
		memory string
		cores  uint32
	}{
		{name: "the default", memory: "2Gi"},
		{name: "one virtual CPU and 2Gi set", opts: []k8s_object.ObjectOption{
			WithCPUs(1), WithMemory(resource.MustParse("2Gi"))}, memory: "2Gi"},
		{name: "3Gi", opts: []k8s_object.ObjectOption{WithMemory(resource.MustParse("3Gi"))}, memory: "3Gi"},
		{name: "two virtual CPUs", opts: []k8s_object.ObjectOption{WithCPUs(2)}, memory: "2Gi", cores: 2},
		{name: "four virtual CPUs and 8Gi", opts: []k8s_object.ObjectOption{
			WithCPUs(4), WithMemory(resource.MustParse("8Gi"))}, memory: "8Gi", cores: 4},
	} {
		t.Run("[ETCD-226] "+tc.name, func(t *testing.T) {
			vmi := newDefaultVirtualMachineInstance()
			for _, opt := range tc.opts {
				if err := opt(&vmi); err != nil {
					t.Fatal(err)
				}
			}
			resources := vmi.Spec.Domain.Resources
			if len(resources.Requests) != 1 {
				t.Errorf("the requests are %v, want only the memory", resources.Requests)
			}
			if got := resources.Requests[corev1.ResourceMemory]; got.Cmp(resource.MustParse(tc.memory)) != 0 {
				t.Errorf("the memory request is %s, want %s", got.String(), tc.memory)
			}
			if len(resources.Limits) != 0 {
				t.Errorf("the limits are %v, want none", resources.Limits)
			}
			if vmi.Spec.Domain.Memory != nil {
				t.Errorf("spec.domain.memory is %+v, want none", vmi.Spec.Domain.Memory)
			}
			cpu := vmi.Spec.Domain.CPU
			if tc.cores == 0 {
				if cpu != nil {
					t.Errorf("spec.domain.cpu is %+v, want none", cpu)
				}
				return
			}
			if cpu == nil {
				t.Fatalf("spec.domain.cpu is not set, want %d cores", tc.cores)
			}
			if cpu.Cores != tc.cores || cpu.Sockets != 0 || cpu.Threads != 0 {
				t.Errorf("spec.domain.cpu is %+v, want %d cores and neither sockets nor threads", cpu, tc.cores)
			}
		})
	}

	t.Run("[ETCD-226] the options refuse another object", func(t *testing.T) {
		if err := WithCPUs(2)(&kubevirtv1.VirtualMachine{}); err == nil {
			t.Error("WithCPUs accepted a VirtualMachine")
		}
		if err := WithMemory(resource.MustParse("3Gi"))(&kubevirtv1.VirtualMachine{}); err == nil {
			t.Error("WithMemory accepted a VirtualMachine")
		}
	})
}
