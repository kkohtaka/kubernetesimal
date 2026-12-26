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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// DataDiskSerial is the serial number of the disk of the data disk of a member in its virtual machine, by which the
// guest finds it (decision 46 of the plan).
const DataDiskSerial = "etcd-data"

// DataDiskClaimName returns the name of the PersistentVolumeClaim of the data disk of a member (ETCD-172).
func DataDiskClaimName(member string) string {
	return "data-" + member
}

// WithDataDisk sets spec.dataDisk to the given size and storage class, or clears it when the size is empty. An empty
// storage class leaves storageClassName unset.
func WithDataDisk(size, storageClassName string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) {
		if size == "" {
			e.Spec.DataDisk = nil
			return
		}
		e.Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resource.MustParse(size)}
		if storageClassName != "" {
			e.Spec.DataDisk.StorageClassName = &storageClassName
		}
	}
}

// Claims returns the PersistentVolumeClaims of a namespace by their names.
func Claims(ctx context.Context, namespace string) (map[string]corev1.PersistentVolumeClaim, error) {
	var claims corev1.PersistentVolumeClaimList
	if err := K8sClient.List(ctx, &claims, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	byName := map[string]corev1.PersistentVolumeClaim{}
	for _, claim := range claims.Items {
		byName[claim.Name] = claim
	}
	return byName, nil
}

// DataDiskOf returns the name of the claim that a virtual machine attaches as its data disk, and an error unless it
// attaches it as ETCD-172 and the plan say: one volume of the claim, attached directly, and a disk of that volume on
// the virtio bus with the serial number DataDiskSerial. It returns nothing when the virtual machine has no volume of a
// claim attached directly and no disk with that serial number.
func DataDiskOf(vmi *kubevirtv1.VirtualMachineInstance) (string, error) {
	var claims, volumes []string
	for _, volume := range vmi.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil {
			claims = append(claims, volume.PersistentVolumeClaim.ClaimName)
			volumes = append(volumes, volume.Name)
		}
	}
	var serials []string
	for _, disk := range vmi.Spec.Domain.Devices.Disks {
		if disk.Serial == DataDiskSerial {
			serials = append(serials, disk.Name)
		}
	}
	switch {
	case len(claims) == 0 && len(serials) == 0:
		return "", nil
	case len(claims) != 1:
		return "", fmt.Errorf("the virtual machine attaches the claims %v directly", claims)
	case len(serials) != 1 || serials[0] != volumes[0]:
		return "", fmt.Errorf("the disks with the serial %s are %v, not the one of the volume %s", DataDiskSerial,
			serials, volumes[0])
	}
	for _, disk := range vmi.Spec.Domain.Devices.Disks {
		if disk.Name == volumes[0] && (disk.Disk == nil || disk.Disk.Bus != kubevirtv1.DiskBusVirtio) {
			return "", fmt.Errorf("the disk %s is not a virtio disk", disk.Name)
		}
	}
	return claims[0], nil
}
