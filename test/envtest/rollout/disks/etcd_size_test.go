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
	"regexp"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on the size of the members, spec.virtualMachine: the
// virtual machine of a member (ETCD-226), the two ways of writing the default size (ETCD-227), the replacement of the
// members when the size changes (ETCD-228, ETCD-060), and a new member whose virtual machine cannot be scheduled
// (ETCD-229).

// defaultSize is the size of the members of an Etcd object without spec.virtualMachine.
var defaultSize = harness.Size(1, "2Gi")

// machineSizes watches the virtual machines of a namespace, and records an error when one of them changes its size
// or its spec after it was first seen (ETCD-228: a member is never changed in place).
type machineSizes struct {
	mu        sync.Mutex
	namespace string
	seen      map[types.UID]kubevirtv1.VirtualMachineInstanceSpec
	changed   []string
}

func newMachineSizes(namespace string) *machineSizes {
	return &machineSizes{namespace: namespace, seen: map[types.UID]kubevirtv1.VirtualMachineInstanceSpec{}}
}

// look reads the virtual machines of the namespace once.
func (s *machineSizes) look(ctx context.Context) error {
	vmis, err := harness.VirtualMachines(ctx, s.namespace)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range vmis {
		vmi := &vmis[i]
		spec, ok := s.seen[vmi.UID]
		if !ok {
			s.seen[vmi.UID] = *vmi.Spec.DeepCopy()
			continue
		}
		if !equality.Semantic.DeepEqual(spec, vmi.Spec) {
			s.changed = append(s.changed, fmt.Sprintf("the spec of %s changed from %+v to %+v", vmi.Name, spec,
				vmi.Spec))
			s.seen[vmi.UID] = *vmi.Spec.DeepCopy()
		}
	}
	return nil
}

// Changed returns what changed in a virtual machine that existed.
func (s *machineSizes) Changed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.changed...)
}

// sizedAt returns an error until the cluster has settled at replicas members of the version, none of which is one of
// old, and the virtual machine of every member has the size, in the form of ETCD-226. It looks at the virtual machines
// with sizes, when it is given, on every call.
func sizedAt(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	version string,
	size kubernetesimalv1alpha1.VirtualMachineSize,
	old []string,
	sizes *machineSizes,
) func() error {
	settled := harness.SettledAt(ctx, m, e, replicas, version)
	return func() error {
		if sizes != nil {
			if err := sizes.look(ctx); err != nil {
				return err
			}
		}
		for _, name := range m.Members() {
			for _, o := range old {
				if name == o {
					return fmt.Errorf("%s has not been replaced yet", name)
				}
			}
		}
		if err := settled(); err != nil {
			return err
		}
		vmis, err := harness.VirtualMachines(ctx, m.Namespace)
		if err != nil {
			return err
		}
		for i := range vmis {
			got, err := harness.SizeOf(&vmis[i])
			if err != nil {
				return err
			}
			if got != size {
				return fmt.Errorf("the virtual machine %s has the size %+v, not %+v", vmis[i].Name, got, size)
			}
		}
		return nil
	}
}

// addressPattern matches an IPv4 address.
var addressPattern = regexp.MustCompile(`\b\d+\.\d+\.\d+\.\d+\b`)

// tokenPattern matches the line of the initial cluster token, which is different for every cluster.
var tokenPattern = regexp.MustCompile(`(?m)^initial-cluster-token: .*$`)

// memberConfig returns the configuration of etcd that the last setup script of a member wrote, with the name of the
// member, the name of its Etcd object, the initial cluster token, and the addresses replaced by placeholders.
func memberConfig(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, member string) string {
	script, err := harness.LastSetupScript(ctx, e.Namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	_, parsed, err := harness.ParseSetup(script)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	config := string(parsed.Files[harness.EtcdConfigPath].Content)
	config = strings.ReplaceAll(config, member, "MEMBER")
	config = strings.ReplaceAll(config, e.Name, "ETCD")
	config = tokenPattern.ReplaceAllString(config, "initial-cluster-token: TOKEN")
	return addressPattern.ReplaceAllString(config, "ADDRESS")
}

// onlyMember returns the only member of a model.
func onlyMember(m *harness.MemberModel) string {
	members := m.Members()
	ExpectWithOffset(1, members).To(HaveLen(1))
	return members[0]
}

// newMachines returns the names of the virtual machines of a namespace that are not among the members old.
func newMachines(ctx context.Context, namespace string, old []string) ([]string, error) {
	vmis, err := harness.VirtualMachines(ctx, namespace)
	if err != nil {
		return nil, err
	}
	var names []string
	for i := range vmis {
		isOld := false
		for _, o := range old {
			isOld = isOld || vmis[i].Name == o
		}
		if !isOld {
			names = append(names, vmis[i].Name)
		}
	}
	return names, nil
}

// nodeUIDs returns the UIDs of the EtcdNode objects of a namespace that are not being deleted, by name.
func nodeUIDs(ctx context.Context, namespace string) (map[string]types.UID, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	uids := map[string]types.UID{}
	for i := range nodes.Items {
		if nodes.Items[i].DeletionTimestamp.IsZero() {
			uids[nodes.Items[i].Name] = nodes.Items[i].UID
		}
	}
	return uids, nil
}

var _ = Describe("The size of the members of an etcd cluster", func() {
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

	for _, tc := range []struct {
		name   string
		change func(*kubernetesimalv1alpha1.Etcd)
		size   kubernetesimalv1alpha1.VirtualMachineSize
	}{
		{name: "without spec.virtualMachine", change: harness.WithoutVirtualMachine, size: defaultSize},
		{name: "with more memory", change: harness.WithVirtualMachine(1, "3Gi"), size: harness.Size(1, "3Gi")},
		{name: "with more virtual CPUs", change: harness.WithVirtualMachine(2, "2Gi"), size: harness.Size(2, "2Gi")},
		{name: "with both", change: harness.WithVirtualMachine(4, "8Gi"), size: harness.Size(4, "8Gi")},
	} {
		It("[ETCD-226] gives the virtual machine of every member the size of the members, "+tc.name, func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), tc.change)
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", tc.size, nil, nil))

			// Field by field, beyond what SizeOf checks.
			vmis, err := harness.VirtualMachines(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			Expect(vmis).To(HaveLen(3))
			for i := range vmis {
				domain := vmis[i].Spec.Domain
				Expect(domain.Resources.Requests).To(HaveLen(1))
				Expect(domain.Resources.Requests.Memory().Value()).To(Equal(tc.size.Memory))
				Expect(domain.Resources.Requests.Cpu().IsZero()).To(BeTrue())
				Expect(domain.Resources.Limits).To(BeEmpty())
				Expect(domain.Memory).To(BeNil())
				if tc.size.CPUs == 1 {
					Expect(domain.CPU).To(BeNil())
				} else {
					Expect(domain.CPU).NotTo(BeNil())
					Expect(domain.CPU.Cores).To(Equal(uint32(tc.size.CPUs)))
					Expect(domain.CPU.Sockets).To(BeZero())
					Expect(domain.CPU.Threads).To(BeZero())
				}
			}
			Expect(m.RecordedViolations()).To(BeEmpty())
		})
	}

	It("[ETCD-227] replaces no member when the default size is written out, written another way, left empty, or "+
		"removed", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil))
		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		members, left := m.Members(), m.LeftMembers()
		commands := commandCount(m)

		for _, step := range []struct {
			name   string
			change func(*kubernetesimalv1alpha1.Etcd)
		}{
			{name: "writing out the default size", change: harness.WithVirtualMachine(1, "2Gi")},
			{name: "writing 2Gi as 2048Mi", change: harness.WithVirtualMachine(1, "2048Mi")},
			{name: "writing 2Gi in bytes, without the virtual CPUs", change: harness.WithVirtualMachine(0, "2147483648")},
			{name: "leaving spec.virtualMachine empty", change: harness.WithVirtualMachine(0, "")},
			{name: "removing spec.virtualMachine", change: harness.WithoutVirtualMachine},
		} {
			By(step.name)
			harness.ChangeEtcd(ctx, e, step.change)
			Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
				Should(Succeed())
		}
		Expect(commandCount(m)).To(Equal(commands))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-227] builds the same virtual machine and the same configuration of etcd for a member without "+
		"spec.virtualMachine and for one with the default size written out", func() {
		without, withoutModel := harness.NewEtcdWithModel(ctx, namespace)
		withoutModel.Drive(harness.AnyMember, sizedAt(ctx, withoutModel, without, 1, "3.5.1", defaultSize, nil, nil))
		otherNamespace := harness.NewNamespace(ctx)
		written, writtenModel := harness.NewEtcdWithModel(ctx, otherNamespace, harness.WithVirtualMachine(1, "2Gi"))
		writtenModel.Drive(harness.AnyMember, sizedAt(ctx, writtenModel, written, 1, "3.5.1", defaultSize, nil, nil))

		withoutMember, writtenMember := onlyMember(withoutModel), onlyMember(writtenModel)
		var withoutVMI, writtenVMI kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: withoutMember},
			&withoutVMI)).To(Succeed())
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: otherNamespace, Name: writtenMember},
			&writtenVMI)).To(Succeed())
		Expect(writtenVMI.Spec.Domain).To(Equal(withoutVMI.Spec.Domain))
		Expect(writtenVMI.Spec.Networks).To(Equal(withoutVMI.Spec.Networks))
		Expect(writtenVMI.Spec.ReadinessProbe).To(Equal(withoutVMI.Spec.ReadinessProbe))
		Expect(writtenVMI.Spec.Volumes).To(HaveLen(len(withoutVMI.Spec.Volumes)))

		Expect(memberConfig(ctx, written, writtenMember)).To(Equal(memberConfig(ctx, without, withoutMember)))

		var withoutNode, writtenNode kubernetesimalv1alpha1.EtcdNode
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: withoutMember},
			&withoutNode)).To(Succeed())
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: otherNamespace, Name: writtenMember},
			&writtenNode)).To(Succeed())
		Expect(withoutNode.Spec.VirtualMachine).To(BeNil())
		Expect(writtenNode.Spec.VirtualMachine).To(BeNil())
	})

	It("[ETCD-228] [ETCD-060] replaces every member, one at a time, when the memory, the virtual CPUs, or both "+
		"change, and changes no virtual machine in place", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})
		sizes := newMachineSizes(namespace)
		m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, sizes))

		for _, step := range []struct {
			name   string
			change func(*kubernetesimalv1alpha1.Etcd)
			size   kubernetesimalv1alpha1.VirtualMachineSize
		}{
			{name: "more memory", change: harness.WithVirtualMachine(1, "3Gi"), size: harness.Size(1, "3Gi")},
			{name: "more virtual CPUs", change: harness.WithVirtualMachine(2, "3Gi"), size: harness.Size(2, "3Gi")},
			{name: "both", change: harness.WithVirtualMachine(4, "4Gi"), size: harness.Size(4, "4Gi")},
			{name: "a smaller size", change: harness.WithVirtualMachine(2, "2560Mi"), size: harness.Size(2, "2560Mi")},
			{name: "back to the default size", change: harness.WithoutVirtualMachine, size: defaultSize},
		} {
			By(step.name)
			old := m.Members()
			Expect(old).To(HaveLen(3))
			harness.ChangeEtcd(ctx, e, step.change)
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", step.size, old, sizes))
			Expect(m.LeftMembers()).To(ContainElements(old))
		}

		Expect(sizes.Changed()).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	Describe("[ETCD-229] when the virtual machine of a new member cannot be scheduled", func() {
		// waitUnschedulable waits for the virtual machine of a new member, which the fake KubeVirt holds back, gives
		// it the condition of a Pod that cannot be scheduled, and returns its name and UID.
		waitUnschedulable := func(old []string) (string, types.UID) {
			var name string
			EventuallyWithOffset(1, func() ([]string, error) {
				names, err := newMachines(ctx, namespace, old)
				if len(names) == 1 {
					name = names[0]
				}
				return names, err
			}, harness.Timeout, harness.Interval).Should(HaveLen(1))
			ExpectWithOffset(1, harness.MakeUnschedulable(ctx, namespace, name)).To(Succeed())
			var vmi kubevirtv1.VirtualMachineInstance
			ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name},
				&vmi)).To(Succeed())
			return name, vmi.UID
		}

		// keeps returns an error unless the cluster is as ETCD-229 says while the virtual machine of the new member
		// cannot be scheduled: the EtcdNode objects of the members are all there, no member was added or removed, the
		// cluster is ready with its members, the virtual machine that waits is the one of the UID, and there is no
		// further one.
		keeps := func(
			m *harness.MemberModel,
			e *kubernetesimalv1alpha1.Etcd,
			nodes map[string]types.UID,
			members, added []string,
			waiting string,
			uid types.UID,
		) func() error {
			return func() error {
				current, err := nodeUIDs(ctx, namespace)
				if err != nil {
					return err
				}
				for name, u := range nodes {
					if current[name] != u {
						return fmt.Errorf("the EtcdNode %s is gone or being deleted", name)
					}
				}
				if got := m.Members(); fmt.Sprint(got) != fmt.Sprint(members) {
					return fmt.Errorf("the member list was %v and is %v", members, got)
				}
				if got := m.Added(); fmt.Sprint(got) != fmt.Sprint(added) {
					return fmt.Errorf("the members that were added were %v and are %v", added, got)
				}
				status, err := harness.EtcdStatus(ctx, e)()
				if err != nil {
					return err
				}
				if !status.IsReady() || int(status.ReadyReplicas) != len(members) {
					return fmt.Errorf("the cluster is not ready with %d members: %+v", len(members), status)
				}
				var vmi kubevirtv1.VirtualMachineInstance
				if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: waiting},
					&vmi); err != nil {
					return err
				}
				if vmi.UID != uid || !vmi.DeletionTimestamp.IsZero() {
					return fmt.Errorf("the virtual machine %s was replaced or is being deleted", waiting)
				}
				count, err := harness.CountVirtualMachines(ctx, namespace)
				if err != nil {
					return err
				}
				if count != len(members)+1 {
					return fmt.Errorf("the cluster has %d virtual machines", count)
				}
				return nil
			}
		}

		for _, tc := range []struct {
			name     string
			change   func(*kubernetesimalv1alpha1.Etcd)
			replicas int
			version  string
			size     kubernetesimalv1alpha1.VirtualMachineSize
			replaces bool
		}{
			{name: "for a change of the size", change: harness.WithVirtualMachine(2, "4Gi"), replicas: 3,
				version: "3.5.1", size: harness.Size(2, "4Gi"), replaces: true},
			{name: "for a change of the version", change: harness.WithVersion("3.5.6"), replicas: 3,
				version: "3.5.6", size: defaultSize, replaces: true},
			{name: "for an increase of spec.replicas", change: harness.WithReplicas(4), replicas: 4,
				version: "3.5.1", size: defaultSize},
		} {
			It("[ETCD-229] removes no member and adds no further one, keeps DatabaseSizeWithinLimit as it is, and "+
				"goes on once it can be scheduled, "+tc.name, func() {
				e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
				m.Set(func(m *harness.MemberModel) {
					m.MinReady = 3
					m.MaxMembers = 4
					// The database of the members is at their warning size, so that the condition is False, and
					// a new member that counted would change what it names.
					m.DatabaseSizeInUse = harness.DefaultWarningSize
				})
				m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil))
				old := m.Members()
				nodes, err := nodeUIDs(ctx, namespace)
				Expect(err).NotTo(HaveOccurred())
				Expect(nodes).To(HaveLen(3))
				added := m.Added()
				var database *metav1.Condition
				Eventually(func(g Gomega) {
					database, err = harness.DatabaseCondition(ctx, e)()
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(database).NotTo(BeNil())
					g.Expect(database.Status).To(Equal(metav1.ConditionFalse))
					g.Expect(database.Reason).To(Equal(kubernetesimalv1alpha1.EtcdReasonNearLimit))
					for _, member := range old {
						g.Expect(database.Message).To(ContainSubstring(member))
					}
				}, harness.Timeout, harness.Interval).Should(Succeed())

				By("changing the Etcd object while no new virtual machine can start")
				harness.KubeVirt.Hold(namespace)
				DeferCleanup(func() { _ = harness.KubeVirt.Release(context.Background(), namespace) })
				harness.ChangeEtcd(ctx, e, tc.change)
				waiting, uid := waitUnschedulable(old)
				Consistently(func() error {
					if err := keeps(m, e, nodes, old, added, waiting, uid)(); err != nil {
						return err
					}
					current, err := harness.DatabaseCondition(ctx, e)()
					if err != nil {
						return err
					}
					if current == nil || current.Status != database.Status || current.Reason != database.Reason ||
						current.Message != database.Message || current.LastTransitionTime != database.LastTransitionTime {
						return fmt.Errorf("the condition DatabaseSizeWithinLimit was %+v and is %+v", database, current)
					}
					return nil
				}, beyondReconciliation, harness.Interval).Should(Succeed())

				By("letting the virtual machine start")
				Expect(harness.MakeSchedulable(ctx, namespace, waiting)).To(Succeed())
				// The fake KubeVirt sees the change of the condition as well, and may start the virtual machine at
				// the same time, which fails one of the two writes. Starting it again does nothing.
				Eventually(func() error { return harness.KubeVirt.Release(ctx, namespace) }, harness.Timeout,
					harness.Interval).Should(Succeed())
				var replaced []string
				if tc.replaces {
					replaced = old
				}
				m.Drive(harness.AnyMember, sizedAt(ctx, m, e, tc.replicas, tc.version, tc.size, replaced, nil))
				Expect(m.RecordedViolations()).To(BeEmpty())
			})
		}

		It("[ETCD-229] deletes the virtual machine that cannot be scheduled and keeps every member when the size "+
			"is changed back", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Set(func(m *harness.MemberModel) {
				m.MinReady = 3
				m.MaxMembers = 4
			})
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil))
			old := m.Members()
			nodes, err := nodeUIDs(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			added, left := m.Added(), m.LeftMembers()

			By("changing the size while no new virtual machine can start")
			harness.KubeVirt.Hold(namespace)
			DeferCleanup(func() { _ = harness.KubeVirt.Release(context.Background(), namespace) })
			harness.ChangeEtcd(ctx, e, harness.WithVirtualMachine(2, "4Gi"))
			waiting, uid := waitUnschedulable(old)
			Consistently(keeps(m, e, nodes, old, added, waiting, uid), beyondReconciliation, harness.Interval).
				Should(Succeed())

			By("changing the size back")
			harness.ChangeEtcd(ctx, e, harness.WithoutVirtualMachine)
			Eventually(func() bool {
				var vmi kubevirtv1.VirtualMachineInstance
				err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: waiting}, &vmi)
				return apierrors.IsNotFound(err)
			}, harness.Timeout, harness.Interval).Should(BeTrue(), "the virtual machine %s is still there", waiting)
			Expect(nodeUIDs(ctx, namespace)).To(Equal(nodes))
			Expect(m.Members()).To(Equal(old))
			Expect(m.LeftMembers()).To(Equal(left))
			Expect(m.Added()).To(Equal(added))

			By("letting new virtual machines start again")
			Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
			Consistently(func() error {
				if got := m.Members(); fmt.Sprint(got) != fmt.Sprint(old) {
					return fmt.Errorf("the member list was %v and is %v", old, got)
				}
				return sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil)()
			}, beyondReconciliation, harness.Interval).Should(Succeed())
			Expect(m.RecordedViolations()).To(BeEmpty())
		})

		It("[ETCD-229] deletes the virtual machine that cannot be scheduled and removes no ready member before a "+
			"new member of the latest size is ready when the size is changed to another one", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Set(func(m *harness.MemberModel) {
				m.MinReady = 3
				m.MaxMembers = 4
			})
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil))
			old := m.Members()
			nodes, err := nodeUIDs(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			added, left := m.Added(), m.LeftMembers()

			By("changing the size while no new virtual machine can start")
			harness.KubeVirt.Hold(namespace)
			DeferCleanup(func() { _ = harness.KubeVirt.Release(context.Background(), namespace) })
			harness.ChangeEtcd(ctx, e, harness.WithVirtualMachine(2, "4Gi"))
			waiting, uid := waitUnschedulable(old)
			Consistently(keeps(m, e, nodes, old, added, waiting, uid), beyondReconciliation, harness.Interval).
				Should(Succeed())

			By("changing the size to a third one")
			harness.ChangeEtcd(ctx, e, harness.WithVirtualMachine(2, "3Gi"))
			Eventually(func() bool {
				var vmi kubevirtv1.VirtualMachineInstance
				err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: waiting}, &vmi)
				return apierrors.IsNotFound(err)
			}, harness.Timeout, harness.Interval).Should(BeTrue(), "the virtual machine %s is still there", waiting)
			Consistently(func() error {
				current, err := nodeUIDs(ctx, namespace)
				if err != nil {
					return err
				}
				for name, u := range nodes {
					if current[name] != u {
						return fmt.Errorf("the EtcdNode %s is gone or being deleted", name)
					}
				}
				if got := m.Members(); fmt.Sprint(got) != fmt.Sprint(old) {
					return fmt.Errorf("the member list was %v and is %v", old, got)
				}
				if got := m.LeftMembers(); fmt.Sprint(got) != fmt.Sprint(left) {
					return fmt.Errorf("the members that left were %v and are %v", left, got)
				}
				return nil
			}, beyondReconciliation, harness.Interval).Should(Succeed())

			By("letting new virtual machines start again")
			Eventually(func() error { return harness.KubeVirt.Release(ctx, namespace) }, harness.Timeout,
				harness.Interval).Should(Succeed())
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", harness.Size(2, "3Gi"), old, nil))
			Expect(m.RecordedViolations()).To(BeEmpty())
		})
	})
})
