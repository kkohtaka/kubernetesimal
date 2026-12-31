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
	"fmt"
	"math"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/util/retry"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// WithVirtualMachine sets spec.virtualMachine to the given number of virtual CPUs and memory, leaving out the CPUs for
// zero and the memory for an empty string. It sets an empty object when both are left out.
func WithVirtualMachine(cpus int32, memory string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) {
		e.Spec.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{}
		if cpus != 0 {
			e.Spec.VirtualMachine.CPUs = &cpus
		}
		if memory != "" {
			q := resource.MustParse(memory)
			e.Spec.VirtualMachine.Memory = &q
		}
	}
}

// WithoutVirtualMachine removes spec.virtualMachine.
func WithoutVirtualMachine(e *kubernetesimalv1alpha1.Etcd) {
	e.Spec.VirtualMachine = nil
}

// SizeOf returns the number of virtual CPUs and the memory of a virtual machine, and an error unless the
// VirtualMachineInstance has them in the form of ETCD-226: the memory as the only request, no limit, no
// spec.domain.memory, and spec.domain.cpu with only cores, of more than one, or no spec.domain.cpu for one.
func SizeOf(vmi *kubevirtv1.VirtualMachineInstance) (kubernetesimalv1alpha1.VirtualMachineSize, error) {
	var size kubernetesimalv1alpha1.VirtualMachineSize
	domain := vmi.Spec.Domain
	memory, ok := domain.Resources.Requests[corev1.ResourceMemory]
	if !ok {
		return size, fmt.Errorf("the virtual machine %s requests no memory", vmi.Name)
	}
	if len(domain.Resources.Requests) != 1 {
		return size, fmt.Errorf("the virtual machine %s requests %v, not only memory", vmi.Name,
			domain.Resources.Requests)
	}
	if len(domain.Resources.Limits) != 0 {
		return size, fmt.Errorf("the virtual machine %s has the limits %v", vmi.Name, domain.Resources.Limits)
	}
	if domain.Memory != nil {
		return size, fmt.Errorf("the virtual machine %s has spec.domain.memory %+v", vmi.Name, domain.Memory)
	}
	size.Memory = memory.Value()
	size.CPUs = 1
	if cpu := domain.CPU; cpu != nil {
		if cpu.Cores < 2 || cpu.Cores > math.MaxInt32 || cpu.Sockets != 0 || cpu.Threads != 0 {
			return size, fmt.Errorf("the virtual machine %s has spec.domain.cpu %+v, not cores of more than one",
				vmi.Name, cpu)
		}
		size.CPUs = int32(cpu.Cores)
	}
	return size, nil
}

// Size returns the size of a number of virtual CPUs and a memory.
func Size(cpus int32, memory string) kubernetesimalv1alpha1.VirtualMachineSize {
	q := resource.MustParse(memory)
	return kubernetesimalv1alpha1.VirtualMachineSize{CPUs: cpus, Memory: q.Value()}
}

// MakeUnschedulable gives a VirtualMachineInstance the condition PodScheduled with the status False and the reason
// Unschedulable, as KubeVirt copies it from the Pod of a virtual machine that the scheduler finds no room for.
func MakeUnschedulable(ctx context.Context, namespace, name string) error {
	return changeVirtualMachine(ctx, namespace, name, func(vmi *kubevirtv1.VirtualMachineInstance) {
		vmi.Status.Conditions = append(vmi.Status.Conditions, kubevirtv1.VirtualMachineInstanceCondition{
			Type:    kubevirtv1.VirtualMachineInstanceConditionType(corev1.PodScheduled),
			Status:  corev1.ConditionFalse,
			Reason:  corev1.PodReasonUnschedulable,
			Message: "0/1 nodes are available: 1 Insufficient memory.",
		})
	})
}

// changeVirtualMachine reads a VirtualMachineInstance, changes it, and writes it, again when another writer changed it
// in between.
func changeVirtualMachine(
	ctx context.Context, namespace, name string, change func(*kubevirtv1.VirtualMachineInstance),
) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var vmi kubevirtv1.VirtualMachineInstance
		if err := K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &vmi); err != nil {
			return err
		}
		change(&vmi)
		return K8sClient.Update(ctx, &vmi)
	})
}

// MakeSchedulable removes the condition PodScheduled from a VirtualMachineInstance, as once its Pod is scheduled.
func MakeSchedulable(ctx context.Context, namespace, name string) error {
	return changeVirtualMachine(ctx, namespace, name, func(vmi *kubevirtv1.VirtualMachineInstance) {
		var kept []kubevirtv1.VirtualMachineInstanceCondition
		for _, c := range vmi.Status.Conditions {
			if string(c.Type) != string(corev1.PodScheduled) {
				kept = append(kept, c)
			}
		}
		vmi.Status.Conditions = kept
	})
}
