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

package etcdnodedeployment

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestComputeHashIsStable pins the hashes that name EtcdNodeSets. A change to them would make every
// EtcdNodeDeployment roll out new EtcdNodeSets after an upgrade of the operator. It claims ETCD-068 and ETCD-181: the
// values were pinned before EtcdNodeSpec had the fields ContainerDiskImage and DataDisk, and stay as they were while
// those fields are empty. It claims ETCD-069 too: the template with asFirstNode: false, which an earlier version wrote
// once the first member of a cluster had been replaced, keeps its hash when the mark moves out of the template.
func TestComputeHashIsStable(t *testing.T) {
	template := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	template.Labels = map[string]string{"app": "etcd"}
	template.Spec.Version = "3.5.1"

	for _, tc := range []struct {
		name           string
		collisionCount *int32
		want           string
	}{
		{name: "no collision count", collisionCount: nil, want: "6d676565cb"},
		{name: "zero collisions", collisionCount: ptr.To[int32](0), want: "77d6744748"},
		{name: "three collisions", collisionCount: ptr.To[int32](3), want: "7cdc76474c"},
		{name: "negative collision count", collisionCount: ptr.To[int32](-1), want: "6f95448f4d"},
	} {
		t.Run("[ETCD-068] [ETCD-069] [ETCD-181] "+tc.name, func(t *testing.T) {
			if got := computeHash(template, tc.collisionCount); got != tc.want {
				t.Errorf("computeHash() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestComputeHashWithContainerDisk checks that the reference of a containerDisk is part of the hash, so that a change
// of the boot image to a containerDisk, or from one reference to another, makes a new EtcdNodeSet (ETCD-060), while a
// template without one keeps the hash that TestComputeHashIsStable pins (ETCD-068).
func TestComputeHashWithContainerDisk(t *testing.T) {
	withoutDisk := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	withoutDisk.Labels = map[string]string{"app": "etcd"}
	withoutDisk.Spec.Version = "3.5.1"

	withDisk := withoutDisk.DeepCopy()
	withDisk.Spec.ContainerDiskImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	withOtherDisk := withoutDisk.DeepCopy()
	withOtherDisk.Spec.ContainerDiskImage = "quay.io/containerdisks/fedora:45@sha256:" +
		"4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759"

	t.Run("[ETCD-068] [ETCD-060] a containerDisk changes the hash", func(t *testing.T) {
		without, with, other := computeHash(withoutDisk, nil), computeHash(withDisk, nil), computeHash(withOtherDisk, nil)
		if without != "6d676565cb" {
			t.Errorf("computeHash() without a containerDisk = %q, want %q", without, "6d676565cb")
		}
		if with == without {
			t.Errorf("computeHash() with a containerDisk = %q, the same as without one", with)
		}
		if other == with || other == without {
			t.Errorf("computeHash() with another containerDisk = %q, the same as %q or %q", other, with, without)
		}
	})

	t.Run("[ETCD-068] the hash does not change the template", func(t *testing.T) {
		before := withDisk.DeepCopy()
		_ = computeHash(withDisk, ptr.To[int32](1))
		if !equality.Semantic.DeepEqual(before, withDisk) {
			t.Errorf("computeHash() changed the template from %v to %v", before, withDisk)
		}
	})

	t.Run("[ETCD-068] a collision count still changes the hash with a containerDisk", func(t *testing.T) {
		if computeHash(withDisk, nil) == computeHash(withDisk, ptr.To[int32](0)) {
			t.Error("computeHash() with a containerDisk ignores the collision count")
		}
	})
}

// TestComputeHashWithDataDisk checks that a data disk is part of the hash, so that setting spec.dataDisk, changing its
// size or its storage class, and removing it each make a new EtcdNodeSet (ETCD-060), while a template without one keeps
// the hash that TestComputeHashIsStable pins (ETCD-181).
func TestComputeHashWithDataDisk(t *testing.T) {
	without := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	without.Labels = map[string]string{"app": "etcd"}
	without.Spec.Version = "3.5.1"

	withDisk := func(size string, storageClassName *string) *kubernetesimalv1alpha1.EtcdNodeTemplateSpec {
		template := without.DeepCopy()
		template.Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{
			Size:             resource.MustParse(size),
			StorageClassName: storageClassName,
		}
		return template
	}

	t.Run("[ETCD-181] a template without a data disk keeps the pinned hash", func(t *testing.T) {
		if got := computeHash(without, nil); got != "6d676565cb" {
			t.Errorf("computeHash() without a data disk = %q, want %q", got, "6d676565cb")
		}
	})

	t.Run("[ETCD-060] every data disk of another size or storage class has a hash of its own", func(t *testing.T) {
		hashes := map[string]string{"no data disk": computeHash(without, nil)}
		for name, template := range map[string]*kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
			"4Gi":                   withDisk("4Gi", nil),
			"8Gi":                   withDisk("8Gi", nil),
			"4Gi of the class fast": withDisk("4Gi", ptr.To("fast")),
			"4Gi of the class slow": withDisk("4Gi", ptr.To("slow")),
			"8Gi of the class fast": withDisk("8Gi", ptr.To("fast")),
			"4Gi with a containerDisk": func() *kubernetesimalv1alpha1.EtcdNodeTemplateSpec {
				template := withDisk("4Gi", nil)
				template.Spec.ContainerDiskImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
					"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
				return template
			}(),
		} {
			hash := computeHash(template, nil)
			for other, otherHash := range hashes {
				if hash == otherHash {
					t.Errorf("computeHash() of %s = %q, the same as of %s", name, hash, other)
				}
			}
			hashes[name] = hash
		}
	})

	t.Run("[ETCD-181] the same size written another way has the same hash", func(t *testing.T) {
		if a, b := computeHash(withDisk("4Gi", nil), nil), computeHash(withDisk("4096Mi", nil), nil); a != b {
			t.Errorf("computeHash() of 4Gi = %q and of 4096Mi = %q", a, b)
		}
	})

	t.Run("[ETCD-060] the hash does not change the template", func(t *testing.T) {
		template := withDisk("4Gi", ptr.To("fast"))
		before := template.DeepCopy()
		_ = computeHash(template, ptr.To[int32](1))
		if !equality.Semantic.DeepEqual(before, template) {
			t.Errorf("computeHash() changed the template from %v to %v", before, template)
		}
	})
}

// TestComputeHashWithVirtualMachine checks that the size of the members is part of the hash, so that a change of the
// size makes a new EtcdNodeSet (ETCD-060, ETCD-228), while a template without one keeps the hash that
// TestComputeHashIsStable pins, which is the hash of the templates that a version before spec.virtualMachine stored
// (ETCD-232). The Etcd controller leaves the default size out of the template (ETCD-227).
func TestComputeHashWithVirtualMachine(t *testing.T) {
	without := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	without.Labels = map[string]string{"app": "etcd"}
	without.Spec.Version = "3.5.1"

	withSize := func(cpus int32, memory string) *kubernetesimalv1alpha1.EtcdNodeTemplateSpec {
		template := without.DeepCopy()
		template.Spec.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
			CPUs:   ptr.To(cpus),
			Memory: ptr.To(resource.MustParse(memory)),
		}
		return template
	}

	t.Run("[ETCD-232] a template without a size keeps the pinned hash", func(t *testing.T) {
		if got := computeHash(without, nil); got != "6d676565cb" {
			t.Errorf("computeHash() without a size = %q, want %q", got, "6d676565cb")
		}
	})

	t.Run("[ETCD-060] [ETCD-228] every other size has a hash of its own", func(t *testing.T) {
		hashes := map[string]string{"no size": computeHash(without, nil)}
		for name, template := range map[string]*kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
			"1 CPU and 3Gi":  withSize(1, "3Gi"),
			"2 CPUs and 2Gi": withSize(2, "2Gi"),
			"2 CPUs and 3Gi": withSize(2, "3Gi"),
			"1 CPU and 4Gi":  withSize(1, "4Gi"),
			"1 CPU and 3Gi with a data disk": func() *kubernetesimalv1alpha1.EtcdNodeTemplateSpec {
				template := withSize(1, "3Gi")
				template.Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resource.MustParse("4Gi")}
				return template
			}(),
		} {
			hash := computeHash(template, nil)
			for other, otherHash := range hashes {
				if hash == otherHash {
					t.Errorf("computeHash() of %s = %q, the same as of %s", name, hash, other)
				}
			}
			hashes[name] = hash
		}
	})

	t.Run("[ETCD-227] the same size written another way has the same hash", func(t *testing.T) {
		if a, b := computeHash(withSize(2, "3Gi"), nil), computeHash(withSize(2, "3072Mi"), nil); a != b {
			t.Errorf("computeHash() of 3Gi = %q and of 3072Mi = %q", a, b)
		}
	})

	t.Run("[ETCD-228] the hash does not change the template", func(t *testing.T) {
		template := withSize(2, "3Gi")
		before := template.DeepCopy()
		_ = computeHash(template, ptr.To[int32](1))
		if !equality.Semantic.DeepEqual(before, template) {
			t.Errorf("computeHash() changed the template from %v to %v", before, template)
		}
	})
}
