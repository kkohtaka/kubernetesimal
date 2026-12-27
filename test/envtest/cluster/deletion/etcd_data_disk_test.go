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

package deletion

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on the data disks of members that step 1 of #503 is
// about: the claim of each member and the disk of its virtual machine (ETCD-172), that the setup of a member is told
// about its data disk (ETCD-173), and that the claims are deleted with the members (ETCD-179) and with the Etcd object
// (ETCD-180).

// mountUnitPath is the systemd mount unit that the setup script of a member with a data disk writes.
const mountUnitPath = "/etc/systemd/system/var-lib-etcd.mount"

// createdObject is an object that the operator created, as a test records it.
type createdObject struct {
	kind string
	name string
}

// creations records the objects that the operator creates in a namespace, in order.
type creations struct {
	mu      sync.Mutex
	objects []createdObject
}

func (c *creations) record(namespace string) func(client.Object) {
	return func(obj client.Object) {
		if obj.GetNamespace() != namespace {
			return
		}
		kind := ""
		switch obj.(type) {
		case *corev1.PersistentVolumeClaim:
			kind = "PersistentVolumeClaim"
		case *kubevirtv1.VirtualMachineInstance:
			kind = "VirtualMachineInstance"
		default:
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.objects = append(c.objects, createdObject{kind: kind, name: obj.GetName()})
	}
}

// index returns the position of the first creation of an object, or -1.
func (c *creations) index(kind, name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Index(c.objects, createdObject{kind: kind, name: name})
}

// expectDataDisks expects that every member of the model has the claim data-<member> as ETCD-172 describes it, owned
// by its EtcdNode, with the size and the storage class given, or without storageClassName when it is empty, and that
// its virtual machine attaches exactly that claim as its data disk.
func expectDataDisks(ctx context.Context, m *harness.MemberModel, size, storageClassName string) {
	claims, err := harness.Claims(ctx, m.Namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	members := m.Members()
	ExpectWithOffset(1, claims).To(HaveLen(len(members)), "the claims are %v", claims)
	for _, member := range members {
		claim, ok := claims[harness.DataDiskClaimName(member)]
		ExpectWithOffset(1, ok).To(BeTrue(), "the member %s has no claim %s", member,
			harness.DataDiskClaimName(member))

		node, err := harness.GetNodeOf(ctx, m.Namespace, member)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		owner := metav1.GetControllerOf(&claim)
		ExpectWithOffset(1, owner).NotTo(BeNil(), "the claim %s has no controller", claim.Name)
		ExpectWithOffset(1, owner.UID).To(Equal(node.UID), "the claim %s is not controlled by its EtcdNode", claim.Name)

		ExpectWithOffset(1, claim.Spec.AccessModes).To(Equal(
			[]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}))
		ExpectWithOffset(1, claim.Spec.VolumeMode).To(HaveValue(Equal(corev1.PersistentVolumeFilesystem)))
		request := claim.Spec.Resources.Requests[corev1.ResourceStorage]
		ExpectWithOffset(1, request.Cmp(resource.MustParse(size))).To(BeZero(),
			"the claim %s requests %s, not %s", claim.Name, request.String(), size)
		if storageClassName == "" {
			ExpectWithOffset(1, claim.Spec.StorageClassName).To(BeNil())
		} else {
			ExpectWithOffset(1, claim.Spec.StorageClassName).To(HaveValue(Equal(storageClassName)))
		}

		vmi := harness.GetVirtualMachine(ctx, node)
		attached, err := harness.DataDiskOf(vmi)
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the virtual machine %s", member)
		ExpectWithOffset(1, attached).To(Equal(claim.Name), "the virtual machine %s", member)
	}
}

// setUpWithDataDisk returns whether the last setup script of a member prepares a data disk: whether it writes the
// mount unit of the data disk.
func setUpWithDataDisk(ctx context.Context, namespace, member string) bool {
	script, err := harness.LastSetupScript(ctx, namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	_, parsed, err := harness.ParseSetup(script)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	_, ok := parsed.Files[mountUnitPath]
	return ok
}

// goneAfterTheClaims waits until an Etcd object is gone, and returns an error when it is not gone in time, or when it
// was gone while a claim of its namespace was still there.
func goneAfterTheClaims(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		// The object is looked at first, so that a claim that is still there afterwards shows that the object went
		// first.
		exists, err := harness.EtcdExists(ctx, e)
		if err != nil {
			return err
		}
		claims, err := harness.Claims(ctx, e.Namespace)
		if err != nil {
			return err
		}
		if !exists {
			if len(claims) > 0 {
				return fmt.Errorf("the Etcd object was gone while the claims %v were still there", claimNames(claims))
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Etcd object is still there %s after it was deleted, with the claims %v", within,
				claimNames(claims))
		}
		time.Sleep(harness.Interval)
	}
}

func claimNames(claims map[string]corev1.PersistentVolumeClaim) []string {
	var names []string
	for name := range claims {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

var _ = Describe("The data disks of etcd members", func() {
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

	It("[ETCD-172] [ETCD-173] creates the claim of each member of the storage class of spec.dataDisk before its "+
		"virtual machine, which attaches it as the disk with the serial etcd-data", func() {
		created := &creations{}
		harness.Writes.AfterCreate(created.record(namespace))
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", "fast"))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))

		expectDataDisks(ctx, m, "4Gi", "fast")
		for _, member := range m.Members() {
			claim := created.index("PersistentVolumeClaim", harness.DataDiskClaimName(member))
			machine := created.index("VirtualMachineInstance", member)
			Expect(claim).To(BeNumerically(">=", 0), "the operator did not create the claim of %s", member)
			Expect(machine).To(BeNumerically(">", claim),
				"the virtual machine of %s was not created after its claim", member)
			Expect(setUpWithDataDisk(ctx, namespace, member)).To(BeTrue(),
				"the setup of %s does not prepare its data disk", member)
		}
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-172] creates the claims without a storage class when spec.dataDisk names none, so that the default "+
		"storage class applies", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("1Gi", ""))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))

		expectDataDisks(ctx, m, "1Gi", "")
	})

	It("[ETCD-172] creates no claim without spec.dataDisk, and the virtual machines have the boot disk and the "+
		"cloud-init data only", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))

		Expect(harness.Claims(ctx, namespace)).To(BeEmpty())
		vmis, err := harness.VirtualMachines(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(vmis).To(HaveLen(3))
		for i := range vmis {
			var disks []string
			for _, disk := range vmis[i].Spec.Domain.Devices.Disks {
				disks = append(disks, disk.Name)
			}
			Expect(disks).To(HaveLen(2), "the virtual machine %s has the disks %v", vmis[i].Name, disks)
			Expect(harness.BootSourceOf(&vmis[i])).NotTo(BeZero())
			Expect(slices.ContainsFunc(vmis[i].Spec.Volumes, func(v kubevirtv1.Volume) bool {
				return v.CloudInitNoCloud != nil
			})).To(BeTrue(), "the virtual machine %s has no cloud-init data", vmis[i].Name)
			Expect(harness.DataDiskOf(&vmis[i])).To(BeEmpty())
		}
		for _, member := range m.Members() {
			Expect(setUpWithDataDisk(ctx, namespace, member)).To(BeFalse(),
				"the setup of %s prepares a data disk", member)
		}
	})

	It("[ETCD-179] deletes the claim of each member that is removed, after its virtual machine is gone", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", ""))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		before := m.Members()
		Expect(before).To(HaveLen(3))

		var (
			mu         sync.Mutex
			deleted    []string
			violations []string
		)
		harness.Writes.BeforeDelete(func(obj client.Object) {
			m.BeforeDelete(obj)
			claim, ok := obj.(*corev1.PersistentVolumeClaim)
			if !ok || claim.Namespace != namespace {
				return
			}
			member := strings.TrimPrefix(claim.Name, "data-")
			var vmi kubevirtv1.VirtualMachineInstance
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: member}, &vmi)
			mu.Lock()
			defer mu.Unlock()
			deleted = append(deleted, claim.Name)
			if !apierrors.IsNotFound(err) {
				violations = append(violations, fmt.Sprintf(
					"the claim %s was deleted while the virtual machine of %s was there (%v)", claim.Name, member, err))
			}
		})

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))

		remaining := m.Members()
		Expect(remaining).To(HaveLen(1))
		var removed []string
		for _, member := range before {
			if member != remaining[0] {
				removed = append(removed, harness.DataDiskClaimName(member))
			}
		}
		Eventually(func() ([]string, error) {
			claims, err := harness.Claims(ctx, namespace)
			return claimNames(claims), err
		}, harness.Timeout, harness.Interval).Should(Equal([]string{harness.DataDiskClaimName(remaining[0])}))
		mu.Lock()
		defer mu.Unlock()
		Expect(deleted).To(ConsistOf(removed))
		Expect(violations).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-180] deletes the claims of all members when the Etcd object is deleted, and the Etcd object goes only "+
		"after them", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", ""))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		claims, err := harness.Claims(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(claims).To(HaveLen(3))

		// One claim stays until the test lets it go, as a claim stays while the Pod of a virtual machine that is
		// being deleted still uses it.
		held := harness.DataDiskClaimName(m.Members()[0])
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var claim corev1.PersistentVolumeClaim
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: held}, &claim); err != nil {
				return err
			}
			controllerutil.AddFinalizer(&claim, holdFinalizer)
			return harness.K8sClient.Update(ctx, &claim)
		})).To(Succeed())

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		// The operator asks for the held claim to be deleted, and the Etcd object stays while the claim does.
		Eventually(func() (bool, error) {
			var claim corev1.PersistentVolumeClaim
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: held}, &claim); err != nil {
				return false, err
			}
			return !claim.DeletionTimestamp.IsZero(), nil
		}, harness.BuildWithin, harness.Interval).Should(BeTrue(), "the operator did not delete the claim %s", held)
		Consistently(func() (bool, error) { return harness.EtcdExists(ctx, e) }, operatorHadFinished/3, harness.Interval).
			Should(BeTrue(), "the Etcd object was gone while the claim %s was there", held)
		Expect(harness.Claims(ctx, namespace)).To(HaveKey(held))

		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var claim corev1.PersistentVolumeClaim
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: held}, &claim); err != nil {
				return err
			}
			controllerutil.RemoveFinalizer(&claim, holdFinalizer)
			return harness.K8sClient.Update(ctx, &claim)
		})).To(Succeed())

		Expect(goneAfterTheClaims(ctx, e, harness.BuildWithin)).To(Succeed())
		Expect(harness.Claims(ctx, namespace)).To(BeEmpty())
	})

	It("[ETCD-180] deletes the claims of all members when the Etcd object is deleted while the virtual machines do "+
		"not answer", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", ""))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		Expect(harness.Claims(ctx, namespace)).To(HaveLen(3))

		harness.Machines.Answer(func(harness.CommandCall) error {
			return &ssh.ConnectError{Err: errors.New("could not dial: i/o timeout")}
		})
		harness.EtcdCluster.AnswerHealth(func(string) (bool, error) { return false, nil })
		harness.EtcdCluster.AnswerMemberList(nil)
		harness.EtcdCluster.AnswerMemberStatus(nil)

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		Expect(goneAfterTheClaims(ctx, e, harness.BuildWithin)).To(Succeed())
		Expect(harness.Claims(ctx, namespace)).To(BeEmpty())
		Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())
	})
})
