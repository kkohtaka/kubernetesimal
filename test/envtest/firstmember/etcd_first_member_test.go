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

package firstmember

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-028 and ETCD-029 of docs/specs/etcd/spec.md, which step 3 of the order of work for issue
// #671 in its plan is about: creating a cluster replaces no member, and the first member is set up again as a new
// cluster when its virtual machine is created again before its set-up was recorded.

const (
	// version is the etcd version of the clusters of these tests.
	version = "3.5.1"
	// keptFor is how long a test watches a cluster that has settled, to see that the operator does not replace a
	// member. The operator used to start the replacement of the first member right after the cluster had become ready
	// for the first time.
	keptFor = 20 * time.Second
)

// creations records the names of the VirtualMachineInstances and the EtcdNodes that the operator creates in a
// namespace, in order.
type creations struct {
	mu       sync.Mutex
	machines []string
	nodes    []string
}

func (c *creations) record(namespace string) func(client.Object) {
	return func(obj client.Object) {
		if obj.GetNamespace() != namespace {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		switch obj.(type) {
		case *kubevirtv1.VirtualMachineInstance:
			c.machines = append(c.machines, obj.GetName())
		case *kubernetesimalv1alpha1.EtcdNode:
			c.nodes = append(c.nodes, obj.GetName())
		}
	}
}

func (c *creations) createdMachines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.machines)
}

func (c *creations) createdNodes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.nodes)
}

// etcdNodeSets returns the EtcdNodeSets of a namespace.
func etcdNodeSets(ctx context.Context, namespace string) ([]kubernetesimalv1alpha1.EtcdNodeSet, error) {
	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	if err := harness.K8sClient.List(ctx, &sets, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return sets.Items, nil
}

// firstMember waits until the member list has one member, and returns its name.
func firstMember(m *harness.MemberModel) string {
	EventuallyWithOffset(1, m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
	return m.Members()[0]
}

// noMemberReplaced returns an error unless the cluster of a model has settled with replicas members, and the operator
// has created exactly replicas virtual machines and EtcdNodes and deleted no virtual machine, the first member is one
// of the members, and the cluster has one EtcdNodeSet.
func noMemberReplaced(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	created *creations,
	first string,
	replicas int,
) func() error {
	settled := harness.SettledAt(ctx, m, e, replicas, version)
	return func() error {
		if err := settled(); err != nil {
			return err
		}
		if machines := created.createdMachines(); len(machines) != replicas {
			return fmt.Errorf("the operator created the virtual machines %v", machines)
		}
		if nodes := created.createdNodes(); len(nodes) != replicas {
			return fmt.Errorf("the operator created the EtcdNodes %v", nodes)
		}
		if deleted := m.DeletedMachines(); len(deleted) != 0 {
			return fmt.Errorf("the operator deleted the virtual machines of %v", deleted)
		}
		if left := m.LeftMembers(); len(left) != 0 {
			return fmt.Errorf("the members %v left the member list", left)
		}
		if err := m.MemberOf(first); err != nil {
			return err
		}
		sets, err := etcdNodeSets(ctx, m.Namespace)
		if err != nil {
			return err
		}
		if len(sets) != 1 {
			var names []string
			for _, set := range sets {
				names = append(names, set.Name)
			}
			return fmt.Errorf("the cluster has the EtcdNodeSets %v", names)
		}
		return nil
	}
}

// deleteMachine deletes the VirtualMachineInstance of a member, as a user or a failure of a node does, tells the
// model that its etcd is gone, and returns the UID of the instance.
func deleteMachine(ctx context.Context, m *harness.MemberModel, name string) types.UID {
	var vmi kubevirtv1.VirtualMachineInstance
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &vmi)).
		To(Succeed())
	m.MachineGone(name)
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())
	return vmi.UID
}

// newMachine returns the UID of the VirtualMachineInstance of a member once it is another one than the instance of
// the UID old and has an address.
func newMachine(ctx context.Context, namespace, name string, old types.UID) func() (types.UID, error) {
	return func() (types.UID, error) {
		var vmi kubevirtv1.VirtualMachineInstance
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi); err != nil {
			return "", err
		}
		if vmi.UID == old {
			return "", fmt.Errorf("the virtual machine of %s is still the one of the UID %s", name, old)
		}
		if harness.AddressOf(&vmi) == "" {
			return "", fmt.Errorf("the new virtual machine of %s has no address yet", name)
		}
		return vmi.UID, nil
	}
}

// provisioned returns the status of the condition Provisioned of the EtcdNode of a member, or nothing while it has
// none.
func provisioned(ctx context.Context, namespace, name string) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return "", err
		}
		for _, condition := range node.Status.Conditions {
			if condition.Type == kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned {
				return condition.Status, nil
			}
		}
		return "", nil
	}
}

// initialClusterState returns the initial cluster state of the configuration that a setup script writes.
func initialClusterState(call harness.CommandCall) string {
	config, _, err := harness.ParseSetup(call.Stdin)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return config.InitialClusterState
}

// expectSetUpAsNewCluster expects that the member of a name was set up in the virtual machine of the UID machine,
// and that every setup script that the operator ran on its machine after the first before ones starts etcd as a new
// cluster.
func expectSetUpAsNewCluster(
	ctx context.Context,
	m *harness.MemberModel,
	name string,
	before int,
	machine types.UID,
) {
	node, err := harness.GetNodeOf(ctx, m.Namespace, name)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, node.Status.ProvisionedVirtualMachineInstanceUID).To(Equal(machine),
		"%s was not set up in its new virtual machine", name)
	setups := m.SetupsOf(name)[before:]
	ExpectWithOffset(1, setups).NotTo(BeEmpty(), "no setup script ran on the machine of %s after it was deleted", name)
	for _, call := range setups {
		ExpectWithOffset(1, initialClusterState(call)).To(Equal("new"))
	}
}

var _ = Describe("The first member of an etcd cluster", func() {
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

	for _, replicas := range []int{1, 3} {
		It(fmt.Sprintf("[ETCD-028] creates a cluster of %d members with as many virtual machines, deletes none, and "+
			"keeps the first member", replicas), func() {
			created := &creations{}
			harness.Writes.AfterCreate(created.record(namespace))
			e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, func(m *harness.MemberModel) {
				// The member list never has more than spec.replicas entries.
				m.MaxMembers = replicas
			}, harness.WithReplicas(int32(replicas)))
			first := firstMember(m)

			done := noMemberReplaced(ctx, m, e, created, first, replicas)
			m.Drive(harness.AnyMember, done)
			Consistently(done, keptFor, harness.Interval).Should(Succeed())

			node, err := harness.GetNodeOf(ctx, namespace, first)
			Expect(err).NotTo(HaveOccurred())
			Expect(node.Spec.AsFirstNode).To(BeTrue(), "the member %s that started the cluster is not marked as the "+
				"first member", first)
			Expect(m.RecordedViolations()).To(BeEmpty())
		})
	}

	for _, withDisk := range []bool{false, true} {
		disk := "without a data disk"
		if withDisk {
			disk = "with a data disk"
		}

		It("[ETCD-029] sets the first member up as a new cluster in a new virtual machine that replaces the one in "+
			"which its set-up failed, and adds no member in its place, "+disk, func() {
			changes := []func(*kubernetesimalv1alpha1.Etcd){harness.WithReplicas(3)}
			if withDisk {
				changes = append(changes, harness.WithDataDisk("4Gi", ""))
			}
			created := &creations{}
			harness.Writes.AfterCreate(created.record(namespace))
			e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, func(m *harness.MemberModel) {
				// The set-up fails before it starts etcd.
				m.SetupFails = true
			}, changes...)
			node, _ := harness.WaitForNode(ctx, namespace)
			first := node.Name
			Eventually(func() []harness.CommandCall { return m.SetupsOf(first) }, harness.Timeout, harness.Interval).
				ShouldNot(BeEmpty())
			Expect(provisioned(ctx, namespace, first)()).NotTo(Equal(metav1.ConditionTrue))
			Expect(m.Started(first)).To(BeFalse())

			By("deleting the virtual machine of the first member " + first)
			before := len(m.SetupsOf(first))
			old := deleteMachine(ctx, m, first)
			// The set-up keeps failing until the new virtual machine is there, so that no set-up that the operator
			// tries in the earlier one before it sees that machine go succeeds.
			var uid types.UID
			Eventually(func() (err error) {
				uid, err = newMachine(ctx, namespace, first, old)()
				return err
			}, harness.Timeout, harness.Interval).Should(Succeed())
			m.Set(func(m *harness.MemberModel) { m.SetupFails = false })

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, version))

			expectSetUpAsNewCluster(ctx, m, first, before, uid)
			Expect(m.MemberOf(first)).To(Succeed())
			Expect(created.createdNodes()).To(HaveLen(3), "the operator created a member in place of the first one")
			Consistently(created.createdNodes, keptFor, harness.Interval).Should(HaveLen(3))
			Expect(m.LeftMembers()).To(BeEmpty())
			Expect(m.RecordedViolations()).To(BeEmpty())
		})

		It("[ETCD-029] sets a first member whose etcd started but whose set-up was not recorded up as a new cluster "+
			"again in a new virtual machine, before the cluster is ready, and the cluster stays one cluster, "+disk,
			func() {
				changes := []func(*kubernetesimalv1alpha1.Etcd){harness.WithReplicas(3)}
				if withDisk {
					changes = append(changes, harness.WithDataDisk("4Gi", ""))
				}
				created := &creations{}
				harness.Writes.AfterCreate(created.record(namespace))
				e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, func(m *harness.MemberModel) {
					// The set-up starts etcd and then fails, so that the operator does not record it.
					m.SetupFailsAfterStart = true
					m.FirstMemberStartsAgain = true
				}, changes...)
				node, _ := harness.WaitForNode(ctx, namespace)
				first := node.Name
				Eventually(func() bool { return m.Started(first) }, harness.Timeout, harness.Interval).Should(BeTrue())
				Expect(provisioned(ctx, namespace, first)()).NotTo(Equal(metav1.ConditionTrue))
				status, err := harness.EtcdStatus(ctx, e)()
				Expect(err).NotTo(HaveOccurred())
				Expect(status.HasBecomeReady()).To(BeFalse())

				By("deleting the virtual machine of the first member " + first + " before the cluster is ready")
				before := len(m.SetupsOf(first))
				old := deleteMachine(ctx, m, first)
				// The set-up keeps failing until the new virtual machine is there, so that no set-up that the
				// operator tries in the earlier one before it sees that machine go is recorded.
				var uid types.UID
				Eventually(func() (err error) {
					uid, err = newMachine(ctx, namespace, first, old)()
					return err
				}, harness.Timeout, harness.Interval).Should(Succeed())
				m.Set(func(m *harness.MemberModel) { m.SetupFailsAfterStart = false })

				m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, version))

				expectSetUpAsNewCluster(ctx, m, first, before, uid)
				Expect(m.SecondClusters()).To(BeEmpty())
				Expect(m.MemberOf(first)).To(Succeed())
				Expect(created.createdNodes()).To(HaveLen(3), "the operator created a member in place of the first one")
				Consistently(created.createdNodes, keptFor, harness.Interval).Should(HaveLen(3))
				Expect(m.RecordedViolations()).To(BeEmpty())
			})
	}
})
