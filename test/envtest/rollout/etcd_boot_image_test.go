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

package rollout

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on the boot image that issue #506 added: members boot
// from a claim that either field names (ETCD-022) or from a containerDisk (ETCD-027), a change of the boot image
// replaces every member (ETCD-060), and neither a move of a claim from one field to the other (ETCD-067) nor an
// upgrade of the operator (ETCD-068) replaces any.

const (
	// ubuntuDisk and fedoraDisk are references of containerDisks by digest, which ETCD-008 accepts. Nothing pulls
	// them in envtest.
	ubuntuDisk = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	fedoraDisk = "quay.io/containerdisks/fedora:45@sha256:" +
		"4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759"

	// otherImage is the name of a second claim of a boot image.
	otherImage = "other-image"

	// beyondReconciliation is how long a test watches that nothing changes after the operator has seen a change.
	beyondReconciliation = 15 * time.Second
)

// createImageClaim creates a PersistentVolumeClaim of a boot image. Nothing binds it in envtest, and the operator does
// not need it to be bound.
func createImageClaim(ctx context.Context, namespace, name string) *corev1.PersistentVolumeClaim {
	claim := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
			},
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, &claim)).To(Succeed())
	return &claim
}

// expectClaimUntouched expects that a claim is the one that was created, and has not been changed since.
func expectClaimUntouched(ctx context.Context, claim *corev1.PersistentVolumeClaim) {
	var current corev1.PersistentVolumeClaim
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &current)).To(Succeed())
	ExpectWithOffset(1, current.UID).To(Equal(claim.UID))
	ExpectWithOffset(1, current.ResourceVersion).To(Equal(claim.ResourceVersion))
	ExpectWithOffset(1, current.DeletionTimestamp).To(BeNil())
}

// bootingFrom returns an error until the cluster has settled at replicas members of etcd 3.5.1, and every virtual
// machine of it boots from source.
func bootingFrom(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	source harness.BootSource,
) func() error {
	settled := harness.SettledWithoutFirstMember(ctx, m, e, replicas, "3.5.1")
	return func() error {
		if err := settled(); err != nil {
			return err
		}
		sources, err := harness.BootSources(ctx, m.Namespace)
		if err != nil {
			return err
		}
		for name, s := range sources {
			if s != source {
				return fmt.Errorf("virtual machine %q boots from %s, not %s", name, s, source)
			}
		}
		return nil
	}
}

// replacedBy returns an error until the cluster has settled at replicas members that boot from source, none of
// which is one of old.
func replacedBy(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	source harness.BootSource,
	old []string,
) func() error {
	booting := bootingFrom(ctx, m, e, replicas, source)
	return func() error {
		for _, name := range m.Members() {
			for _, o := range old {
				if name == o {
					return fmt.Errorf("%s has not been replaced yet", name)
				}
			}
		}
		return booting()
	}
}

// clusterState is what a change that replaces no member leaves as it is: the UIDs of the EtcdNodes and of the
// virtual machines, the names of the EtcdNodeSets, and the template of the EtcdNodeDeployment.
type clusterState struct {
	UIDs     map[string]types.UID
	Sets     []string
	Template kubernetesimalv1alpha1.EtcdNodeTemplateSpec
}

// readClusterState reads the clusterState of the Etcd object e.
func readClusterState(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) (clusterState, error) {
	state := clusterState{UIDs: map[string]types.UID{}}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(e.Namespace)); err != nil {
		return state, err
	}
	for i := range nodes.Items {
		state.UIDs["EtcdNode/"+nodes.Items[i].Name] = nodes.Items[i].UID
	}
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(e.Namespace)); err != nil {
		return state, err
	}
	for i := range vmis.Items {
		state.UIDs["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
	}
	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	if err := harness.K8sClient.List(ctx, &sets, client.InNamespace(e.Namespace)); err != nil {
		return state, err
	}
	for i := range sets.Items {
		state.Sets = append(state.Sets, sets.Items[i].Name)
	}
	sort.Strings(state.Sets)
	var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment); err != nil {
		return state, err
	}
	state.Template = deployment.Spec.Template
	return state, nil
}

// unchanged returns an error once the cluster of e is not in the state before any more, or its member list is not
// members, or a member has left it since the member list was left.
func unchanged(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	before clusterState,
	members, left []string,
) func() error {
	return func() error {
		current, err := readClusterState(ctx, e)
		if err != nil {
			return err
		}
		if fmt.Sprint(current.UIDs) != fmt.Sprint(before.UIDs) {
			return fmt.Errorf("the EtcdNodes and virtual machines were %v and are %v", before.UIDs, current.UIDs)
		}
		if fmt.Sprint(current.Sets) != fmt.Sprint(before.Sets) {
			return fmt.Errorf("the EtcdNodeSets were %v and are %v", before.Sets, current.Sets)
		}
		// Compared by value: the template has fields that are pointers, whose addresses differ between two reads.
		if !equality.Semantic.DeepEqual(current.Template, before.Template) {
			return fmt.Errorf("the template of the EtcdNodeDeployment was %+v and is %+v", before.Template,
				current.Template)
		}
		if got := m.Members(); fmt.Sprint(got) != fmt.Sprint(members) {
			return fmt.Errorf("the member list was %v and is %v", members, got)
		}
		if got := m.LeftMembers(); fmt.Sprint(got) != fmt.Sprint(left) {
			return fmt.Errorf("the members that left were %v and are %v", left, got)
		}
		return nil
	}
}

// observed returns an error until the condition Ready of the Etcd object e has observed its current generation, which
// shows that the operator has reconciled the latest change.
func observed(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() error {
	return func() error {
		var current kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return err
		}
		condition := meta.FindStatusCondition(current.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeReady)
		if condition == nil || condition.ObservedGeneration != current.Generation {
			return fmt.Errorf("the condition Ready %v has not observed the generation %d", condition,
				current.Generation)
		}
		return nil
	}
}

var _ = Describe("The boot image of an etcd cluster", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[ETCD-022] boots three members from a copy of the claim of spec.bootImage.persistentVolumeClaim, which they "+
		"share and do not write to", func() {
		claim := createImageClaim(ctx, namespace, otherImage)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithBootImageClaim(otherImage))

		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: otherImage}))

		Expect(m.RecordedViolations()).To(BeEmpty())
		expectClaimUntouched(ctx, claim)
	})

	It("[ETCD-022] boots three members from a copy of the claim of spec.imagePersistentVolumeClaimRef, which they "+
		"share and do not write to", func() {
		claim := createImageClaim(ctx, namespace, otherImage)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithImageClaimRef(otherImage))

		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: otherImage}))

		Expect(m.RecordedViolations()).To(BeEmpty())
		expectClaimUntouched(ctx, claim)
	})

	It("[ETCD-027] boots three members at once from the containerDisk of spec.bootImage, by exactly its reference",
		func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithContainerDisk(ubuntuDisk))

			m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{ContainerDisk: ubuntuDisk}))

			Expect(m.RecordedViolations()).To(BeEmpty())
			// A containerDisk volume is ephemeral: KubeVirt writes what the machine writes to a local copy, not to the
			// image. bootingFrom has checked that each machine has exactly this one image volume, and no volume that
			// attaches a claim or a data volume directly.
			sources, err := harness.BootSources(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			Expect(sources).To(HaveLen(3))
		})

	It("[ETCD-060] replaces every member when the boot image changes from a claim to a containerDisk, from one "+
		"reference to another, and back to a claim", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage}))

		for _, step := range []struct {
			change func(*kubernetesimalv1alpha1.Etcd)
			source harness.BootSource
		}{
			{change: harness.WithContainerDisk(ubuntuDisk), source: harness.BootSource{ContainerDisk: ubuntuDisk}},
			{change: harness.WithContainerDisk(fedoraDisk), source: harness.BootSource{ContainerDisk: fedoraDisk}},
			{change: harness.WithBootImageClaim(harness.BootImage), source: harness.BootSource{Claim: harness.BootImage}},
		} {
			By("changing the boot image to the " + step.source.String())
			old := m.Members()
			Expect(old).To(HaveLen(3))
			harness.ChangeEtcd(ctx, e, step.change)
			m.Drive(harness.AnyMember, replacedBy(ctx, m, e, 3, step.source, old))
			Expect(m.LeftMembers()).To(ContainElements(old))
		}

		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-067] replaces no member when the claim moves from spec.imagePersistentVolumeClaimRef to "+
		"spec.bootImage.persistentVolumeClaim, or back", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage}))
		Eventually(observed(ctx, e), harness.Timeout, harness.Interval).Should(Succeed())

		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		members, left := m.Members(), m.LeftMembers()

		for _, step := range []struct {
			name   string
			change func(*kubernetesimalv1alpha1.Etcd)
		}{
			{name: "spec.bootImage.persistentVolumeClaim", change: harness.WithBootImageClaim(harness.BootImage)},
			{name: "spec.imagePersistentVolumeClaimRef", change: harness.WithImageClaimRef(harness.BootImage)},
		} {
			By("moving the claim to " + step.name)
			harness.ChangeEtcd(ctx, e, step.change)
			Eventually(observed(ctx, e), harness.Timeout, harness.Interval).Should(Succeed())
			Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
				Should(Succeed())
		}
		Expect(bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage})()).To(Succeed())
	})

	It("[ETCD-068] keeps the EtcdNodeSets and the virtual machines of a cluster when the operator starts again", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage}))
		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		Expect(before.Sets).NotTo(BeEmpty())
		members, left := m.Members(), m.LeftMembers()

		By("restarting the operator")
		harness.RestartManager()

		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
