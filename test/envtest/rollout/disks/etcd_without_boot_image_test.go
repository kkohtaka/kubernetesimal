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

package disks

import (
	"context"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-068 and ETCD-213 to ETCD-215 of docs/specs/etcd/spec.md, and the parts of ETCD-007 and
// ETCD-009 about an object without a boot image: an Etcd object that a release before issue #769 created with
// spec.imagePersistentVolumeClaimRef loses the field with the upgrade, keeps its members until spec.bootImage is
// set, and replaces none when spec.bootImage names the claim that it had.

// bootImageMissingEvents returns the notes of the events of the type Warning with the reason BootImageMissing that were
// recorded for an Etcd object.
func bootImageMissingEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(e.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "Etcd" || event.Regarding.Name != e.Name || event.Regarding.UID != e.UID {
				continue
			}
			if event.Type == corev1.EventTypeWarning && event.Reason == "BootImageMissing" {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}

// upgradeFromEarlierBootImage builds an etcd cluster of replicas members that boot from the claim harness.BootImage,
// makes its Etcd object one that a release before issue #769 stored, with spec.imagePersistentVolumeClaimRef, and then
// upgrades the operator and the schema. It returns the object, its model, and the state of its cluster before the
// upgrade.
func upgradeFromEarlierBootImage(
	ctx context.Context,
	namespace string,
	replicas int32,
) (*kubernetesimalv1alpha1.Etcd, *harness.MemberModel, clusterState) {
	By("building the cluster")
	e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(replicas))
	m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, int(replicas), harness.BootSource{Claim: harness.BootImage}))
	before, err := readClusterState(ctx, e)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, before.UIDs).To(HaveLen(2 * int(replicas)))

	By("storing the Etcd object with spec.imagePersistentVolumeClaimRef under the schema of an earlier release")
	harness.StopManager()
	restore := harness.WithEarlierBootImageSchema(ctx, namespace)
	restored := false
	DeferCleanup(func() {
		if !restored {
			restore()
		}
	})
	harness.MoveToEarlierBootImage(ctx, e)

	By("upgrading the operator and the schema")
	restore()
	restored = true
	harness.StartManager()

	claim, found, err := harness.EarlierImageClaim(ctx, e)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, found).To(BeFalse(), "the object still has spec.imagePersistentVolumeClaimRef %q", claim)
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	ExpectWithOffset(1, current.Spec.BootImage).To(BeNil())
	return &current, m, before
}

var _ = Describe("An etcd cluster whose Etcd object lost spec.imagePersistentVolumeClaimRef with an upgrade", func() {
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

	It("[ETCD-068] [ETCD-213] [ETCD-214] [ETCD-215] [ETCD-007] [ETCD-009] keeps its members, also one that stops "+
		"being ready, says so in an event, and replaces none when spec.bootImage names the claim that it had", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, m, before := upgradeFromEarlierBootImage(ctx, namespace, 3)
		members, left := m.Members(), m.LeftMembers()

		By("keeping the members while the object has no boot image")
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())

		By("recording the event BootImageMissing")
		Eventually(bootImageMissingEvents(ctx, e), harness.Timeout, harness.Interval).
			Should(ContainElement(ContainSubstring("spec.bootImage.persistentVolumeClaim")))

		By("keeping a member that stops being ready")
		failing := members[0]
		harness.MakeNotReady(ctx, m, failing)
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		m.Set(func(m *harness.MemberModel) { m.Ready[failing] = true })
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage}))
		Expect(unchanged(ctx, m, e, before, members, left)()).To(Succeed())

		By("accepting a change of the metadata, and rejecting one of spec.replicas alone")
		harness.Change(ctx, harness.K8sClient, e, func() {
			e.SetLabels(map[string]string{"example.com/upgraded": "true"})
		})
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), e)).To(Succeed())
		e.Spec.Replicas = ptr.To[int32](4)
		err := harness.K8sClient.Update(ctx, e)
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "the update was not rejected as invalid: %v", err)
		Expect(err.Error()).To(ContainSubstring("spec.bootImage: Required value"))

		By("setting spec.bootImage to the claim that the object had")
		harness.ChangeEtcd(ctx, e, harness.WithBootImageClaim(harness.BootImage))
		Eventually(observed(ctx, e), harness.Timeout, harness.Interval).Should(Succeed())
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		eventsBefore, err := bootImageMissingEvents(ctx, e)()
		Expect(err).NotTo(HaveOccurred())

		By("applying a change of spec.replicas again")
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(4))
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 4, harness.BootSource{Claim: harness.BootImage}))
		Expect(m.Members()).To(ContainElements(members))
		Expect(m.LeftMembers()).To(Equal(left))
		Expect(bootImageMissingEvents(ctx, e)()).To(HaveLen(len(eventsBefore)),
			"an event BootImageMissing was recorded after spec.bootImage was set")
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-215] replaces every member when spec.bootImage names another boot image", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, m, _ := upgradeFromEarlierBootImage(ctx, namespace, 1)
		old := m.Members()
		Expect(old).To(HaveLen(1))

		harness.ChangeEtcd(ctx, e, harness.WithContainerDisk(ubuntuDisk))
		m.Drive(harness.AnyMember, replacedBy(ctx, m, e, 1, harness.BootSource{ContainerDisk: ubuntuDisk}, old))
		Expect(m.LeftMembers()).To(ContainElements(old))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-213] is deleted while it has no boot image", func() {
		createImageClaim(ctx, namespace, harness.BootImage)
		e, _, _ := upgradeFromEarlierBootImage(ctx, namespace, 1)

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Eventually(func() error {
			var current kubernetesimalv1alpha1.Etcd
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)
			if apierrors.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			return fmt.Errorf("the object still exists, with the finalizers %s",
				strings.Join(current.Finalizers, ", "))
		}, 2*harness.Timeout, harness.Interval).Should(Succeed())
		Expect(harness.BootSources(ctx, namespace)).To(BeEmpty(), "a virtual machine is left after the deletion")
	})
})
