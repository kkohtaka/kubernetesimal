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

// BootImage names the disk image that a virtual machine boots from. Exactly one source is set.
// +kubebuilder:validation:XValidation:rule="[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1",message="exactly one of containerDisk and persistentVolumeClaim must be set"
type BootImage struct {
	// ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.
	// +optional
	ContainerDisk *ContainerDiskSource `json:"containerDisk,omitempty"`
	// PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
	// from a copy of. Several virtual machines use it at the same time, and none writes to it.
	// +optional
	PersistentVolumeClaim *LocalPersistentVolumeClaimReference `json:"persistentVolumeClaim,omitempty"`
}

// ContainerDiskSource names a containerDisk: a container image that holds one disk image, in qcow2 or raw format,
// under /disk/.
type ContainerDiskSource struct {
	// Image is the reference of the container image by digest, optionally with a tag before the digest, such as
	// quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
	// they have.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$`
	Image string `json:"image"`
}
