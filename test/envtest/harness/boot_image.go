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

package harness

import (
	"context"
	"fmt"

	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// BootSource is the boot image of a virtual machine as the test sees it: either the name of the claim of an ephemeral
// volume, or the reference of a containerDisk.
type BootSource struct {
	Claim         string
	ContainerDisk string
}

func (s BootSource) String() string {
	if s.ContainerDisk != "" {
		return "containerDisk " + s.ContainerDisk
	}
	return "claim " + s.Claim
}

// WithImageClaimRef names the boot image with spec.imagePersistentVolumeClaimRef, and clears spec.bootImage.
func WithImageClaimRef(name string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) {
		e.Spec.ImagePersistentVolumeClaimRef = &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name}
		e.Spec.BootImage = nil
	}
}

// WithBootImageClaim names the boot image with spec.bootImage.persistentVolumeClaim, and clears
// spec.imagePersistentVolumeClaimRef.
func WithBootImageClaim(name string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) {
		e.Spec.ImagePersistentVolumeClaimRef = nil
		e.Spec.BootImage = &kubernetesimalv1alpha1.BootImage{
			PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
		}
	}
}

// WithContainerDisk names the boot image with spec.bootImage.containerDisk.image, and clears
// spec.imagePersistentVolumeClaimRef.
func WithContainerDisk(image string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) {
		e.Spec.ImagePersistentVolumeClaimRef = nil
		e.Spec.BootImage = &kubernetesimalv1alpha1.BootImage{
			ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image},
		}
	}
}

// BootSourceOf returns the boot image of a virtual machine, and an error unless the machine boots from exactly one
// image: a volume that is either an ephemeral volume on a claim, mounted read-only, or a containerDisk, which is
// attached as the first disk on the virtio bus, without a boot order. No volume attaches a claim or a data volume
// directly, since a machine would then write to it, but the data disk of the member, the claim data-<member> of
// ETCD-172, which is not an image.
func BootSourceOf(vmi *kubevirtv1.VirtualMachineInstance) (BootSource, error) {
	var sources []BootSource
	var names []string
	for _, volume := range vmi.Spec.Volumes {
		switch {
		case volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == DataDiskClaimName(vmi.Name):
			continue
		case volume.PersistentVolumeClaim != nil:
			return BootSource{}, fmt.Errorf("volume %q attaches a claim directly", volume.Name)
		case volume.DataVolume != nil:
			return BootSource{}, fmt.Errorf("volume %q attaches a data volume directly", volume.Name)
		case volume.Ephemeral != nil:
			claim := volume.Ephemeral.PersistentVolumeClaim
			if claim == nil {
				return BootSource{}, fmt.Errorf("the ephemeral volume %q names no claim", volume.Name)
			}
			if !claim.ReadOnly {
				return BootSource{}, fmt.Errorf("the ephemeral volume %q mounts its claim writable", volume.Name)
			}
			sources = append(sources, BootSource{Claim: claim.ClaimName})
			names = append(names, volume.Name)
		case volume.ContainerDisk != nil:
			sources = append(sources, BootSource{ContainerDisk: volume.ContainerDisk.Image})
			names = append(names, volume.Name)
		}
	}
	if len(sources) != 1 {
		return BootSource{}, fmt.Errorf("the virtual machine has %d image volumes %v", len(sources), sources)
	}
	// KubeVirt boots from the first disk, unless a disk is given a boot order.
	disks := vmi.Spec.Domain.Devices.Disks
	if len(disks) == 0 || disks[0].Name != names[0] {
		return BootSource{}, fmt.Errorf("the first disk is not the image volume %q", names[0])
	}
	if disks[0].Disk == nil || disks[0].Disk.Bus != kubevirtv1.DiskBusVirtio {
		return BootSource{}, fmt.Errorf("the disk %q is not a virtio disk", names[0])
	}
	for _, disk := range disks {
		if disk.BootOrder != nil {
			return BootSource{}, fmt.Errorf("the disk %q has a boot order", disk.Name)
		}
	}
	return sources[0], nil
}

// BootSources returns the boot image of every virtual machine of a namespace, by the name of the machine.
func BootSources(ctx context.Context, namespace string) (map[string]BootSource, error) {
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	sources := map[string]BootSource{}
	for i := range vmis.Items {
		source, err := BootSourceOf(&vmis.Items[i])
		if err != nil {
			return nil, fmt.Errorf("virtual machine %q: %w", vmis.Items[i].Name, err)
		}
		sources[vmis.Items[i].Name] = source
	}
	return sources, nil
}
