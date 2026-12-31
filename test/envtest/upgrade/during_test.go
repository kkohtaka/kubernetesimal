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

package upgrade

import (
	"context"
	"fmt"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/upgrade/generate"
)

// These tests claim UPG-045 of docs/specs/upgrade/spec.md: the operator of this checkout starts over the objects that
// the previous release stored for a cluster in the middle of a change, and carries the change on to its end, with no
// machine deleted or created beyond those of the change, and no set created but those of the change.

// driveNodes makes every WorkerNode of a namespace whose virtual machine runs a ready node of the workload cluster,
// as the kubelet of a node that joined would report it, until done returns no error.
func driveNodes(ctx context.Context, namespace string, done func() error) {
	EventuallyWithOffset(1, func() error {
		var nodes kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return err
		}
		if err := removeEvictedPods(ctx); err != nil {
			return err
		}
		for _, node := range nodes.Items {
			var vmi kubevirtv1.VirtualMachineInstance
			err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: node.Name}, &vmi)
			if err == nil && vmi.Status.Phase == kubevirtv1.Running && node.DeletionTimestamp.IsZero() {
				nptest.MarkNode(ctx, node.Name, true)
			}
		}
		return done()
	}, settleWithin, harness.Interval).Should(Succeed())
}

// removeEvictedPods removes every Pod of the workload cluster that is being deleted, as the kubelet does once the
// containers of an evicted Pod have stopped.
func removeEvictedPods(ctx context.Context) error {
	var pods corev1.PodList
	if err := harness.WorkloadClusters.Admin().List(ctx, &pods); err != nil {
		return err
	}
	for _, pod := range pods.Items {
		if !pod.DeletionTimestamp.IsZero() {
			nptest.RemovePod(ctx, pod.Namespace, pod.Name)
		}
	}
	return nil
}

// setsOf returns the names of the sets of a kind among the machines.
func setsOf(m machines, kind string) []string {
	var names []string
	for key := range m.Sets {
		if name, ok := strings.CutPrefix(key, kind+"/"); ok {
			names = append(names, name)
		}
	}
	return names
}

// nodesIn returns a function that returns an error unless the members or nodes of a kind of a namespace are, by name,
// those that the sets of some UIDs own and that are not being deleted, and number count.
func nodesIn(ctx context.Context, namespace, kind string, count int, owners ...types.UID) func() error {
	return func() error {
		items, err := listOf(ctx, namespace, kind)
		if err != nil {
			return err
		}
		var names []string
		for _, item := range items {
			if item.GetDeletionTimestamp() != nil {
				return fmt.Errorf("%s %s is being deleted", kind, item.GetName())
			}
			owned := false
			for _, ref := range item.GetOwnerReferences() {
				for _, owner := range owners {
					owned = owned || ref.UID == owner
				}
			}
			if !owned {
				return fmt.Errorf("%s %s is not owned by the expected set", kind, item.GetName())
			}
			names = append(names, item.GetName())
		}
		if len(names) != count {
			return fmt.Errorf("the %s objects are %v, not %d", kind, names, count)
		}
		return nil
	}
}

// expectKept expects every virtual machine of before that is not one of the deleted ones to be in after, with the same
// UID, and after to have no virtual machine that before does not have but created ones.
func expectKept(before, after machines, deleted []string, created int) {
	kept := 0
	for name, uid := range before.VMs {
		if slices.Contains(deleted, name) {
			ExpectWithOffset(1, after.VMs).NotTo(HaveKey(name), "the virtual machine %s was not deleted", name)
			continue
		}
		ExpectWithOffset(1, after.VMs).To(HaveKeyWithValue(name, uid), "the virtual machine %s was not kept", name)
		kept++
	}
	ExpectWithOffset(1, after.VMs).To(HaveLen(kept+created), "virtual machines were created beyond the change: %v",
		after.VMs)
}

// machinesOfSet returns the names of the members or nodes of a kind that a set of a UID owns, from the stored state.
func machinesOfSet(ctx context.Context, namespace, kind string, owner types.UID) []string {
	items, err := listOf(ctx, namespace, kind)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var names []string
	for _, item := range items {
		for _, ref := range item.GetOwnerReferences() {
			if ref.UID == owner {
				names = append(names, item.GetName())
			}
		}
	}
	return names
}

var _ = Describe("An upgrade during a change of a cluster", Serial, func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("[UPG-045] [UPG-012] carries a scale-up of etcd and of a node pool on to its end, in the sets that exist, "+
		"with the machines that were being added", func() {
		m := upgradeFrom(ctx, generate.ScaleUp)
		before, err := machinesOf(ctx, generate.ScaleUp)()
		Expect(err).NotTo(HaveOccurred())
		etcdSet, workerSet := onlySet(before, "EtcdNodeSet"), onlySet(before, "WorkerNodeSet")
		Expect(before.Nodes).To(HaveLen(4), "two members and two nodes, one of each being added")
		Expect(before.VMs).To(HaveLen(4))

		By("starting the operator of this checkout")
		harness.StartManager()
		m.Drive(harness.AnyMember, func() error {
			if members, learners := m.Members(), m.Learners(); len(members) != 3 || len(learners) > 0 {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nodesIn(ctx, generate.ScaleUp, "EtcdNode", 3, etcdSet)()
		})
		driveNodes(ctx, generate.ScaleUp, nodesIn(ctx, generate.ScaleUp, "WorkerNode", 2, workerSet))
		Eventually(conditionsObserved(ctx, generate.ScaleUp), settleWithin, harness.Interval).Should(Succeed())

		after, err := machinesOf(ctx, generate.ScaleUp)()
		Expect(err).NotTo(HaveOccurred())
		Expect(setsOf(after, "EtcdNodeSet")).To(ConsistOf(setsOf(before, "EtcdNodeSet")), "a set was created")
		Expect(setsOf(after, "WorkerNodeSet")).To(ConsistOf(setsOf(before, "WorkerNodeSet")), "a set was created")
		for key, uid := range before.Nodes {
			Expect(after.Nodes).To(HaveKeyWithValue(key, uid), "a member or a node was replaced")
		}
		// The scale-up needs one more member, and no more node.
		expectKept(before, after, nil, 1)
	})

	It("[UPG-045] [UPG-012] carries a rolling update of the members and the nodes on to its end, with the machines "+
		"that were being added, in the sets that the update created", func() {
		m := upgradeFrom(ctx, generate.RollingUpdate)
		before, err := machinesOf(ctx, generate.RollingUpdate)()
		Expect(err).NotTo(HaveOccurred())
		Expect(setsOf(before, "EtcdNodeSet")).To(HaveLen(2), "the set of the old members, and the set of the new ones")
		Expect(setsOf(before, "WorkerNodeSet")).To(HaveLen(2), "the set of the old nodes, and the set of the new ones")
		Expect(before.VMs).To(HaveLen(4))
		var oldMachines, newEtcdSets, newWorkerSets []types.UID
		var deleted []string
		for _, kind := range []string{"EtcdNodeSet", "WorkerNodeSet"} {
			for _, name := range setsOf(before, kind) {
				uid := before.Sets[kind+"/"+name].UID
				nodeKind := strings.TrimSuffix(kind, "Set")
				owned := machinesOfSet(ctx, generate.RollingUpdate, nodeKind, uid)
				Expect(owned).To(HaveLen(1))
				var vmi kubevirtv1.VirtualMachineInstance
				Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: generate.RollingUpdate,
					Name: owned[0]}, &vmi)).To(Succeed())
				switch {
				case vmi.Status.Phase == "" && kind == "EtcdNodeSet":
					newEtcdSets = append(newEtcdSets, uid)
				case vmi.Status.Phase == "":
					newWorkerSets = append(newWorkerSets, uid)
				default:
					oldMachines = append(oldMachines, uid)
					deleted = append(deleted, owned[0])
				}
			}
		}
		Expect(newEtcdSets).To(HaveLen(1), "one set of members whose machine has not started")
		Expect(newWorkerSets).To(HaveLen(1), "one set of nodes whose machine has not started")
		Expect(oldMachines).To(HaveLen(2))

		By("starting the operator of this checkout")
		harness.StartManager()
		m.Drive(harness.AnyMember, func() error {
			if members, learners := m.Members(), m.Learners(); len(members) != 1 || len(learners) > 0 {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nodesIn(ctx, generate.RollingUpdate, "EtcdNode", 1, newEtcdSets...)()
		})
		driveNodes(ctx, generate.RollingUpdate, nodesIn(ctx, generate.RollingUpdate, "WorkerNode", 1, newWorkerSets...))
		Eventually(conditionsObserved(ctx, generate.RollingUpdate), settleWithin, harness.Interval).Should(Succeed())

		after, err := machinesOf(ctx, generate.RollingUpdate)()
		Expect(err).NotTo(HaveOccurred())
		for key, s := range before.Sets {
			Expect(after.Sets).To(HaveKeyWithValue(key, HaveField("UID", s.UID)), "a set that existed is gone")
		}
		Expect(after.Sets).To(HaveLen(len(before.Sets)), "a set was created")
		// The update needs one new member and one new node, which were being added.
		expectKept(before, after, deleted, 0)
	})

	It("[UPG-045] [UPG-016] carries the deletion of a node pool on to its end, draining the node that the previous "+
		"release set up, and deletes or creates no other machine", func() {
		upgradeFrom(ctx, generate.Deletion)
		before, err := machinesOf(ctx, generate.Deletion)()
		Expect(err).NotTo(HaveOccurred())
		var pool kubernetesimalv1alpha1.NodePool
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: generate.Deletion, Name: "workers"},
			&pool)).To(Succeed())
		Expect(pool.DeletionTimestamp).NotTo(BeNil(), "the node pool is being deleted")
		// The previous release had deleted the WorkerNodeDeployment and the WorkerNodeSet of the node pool already.
		var nodes []string
		for key := range before.Nodes {
			if name, ok := strings.CutPrefix(key, "WorkerNode/"); ok {
				nodes = append(nodes, name)
			}
		}
		Expect(nodes).To(HaveLen(1))

		By("starting the operator of this checkout, with no PodDisruptionBudget that blocks the drain")
		harness.StartManager()
		Eventually(nptest.PodState(ctx, "kube-system", generate.BlockedPod), settleWithin, harness.Interval).
			Should(nptest.BeEvicted(), "the Pod on the node is not evicted")
		Eventually(func() error {
			if err := removeEvictedPods(ctx); err != nil {
				return err
			}
			return harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&pool), &pool)
		}, settleWithin, harness.Interval).Should(Satisfy(apierrors.IsNotFound), "the node pool is not gone")
		Eventually(nptest.NodeObject(ctx, nodes[0]), settleWithin, harness.Interval).Should(BeNil(),
			"the Node object of the node is not deleted")

		after, err := machinesOf(ctx, generate.Deletion)()
		Expect(err).NotTo(HaveOccurred())
		expectKept(before, after, nodes, 0)
	})

	It("[UPG-045] [UPG-012] carries a scale-down of etcd on to its end, from the member that was being removed, in the "+
		"set that exists, and creates no machine", func() {
		m := upgradeFrom(ctx, generate.ScaleDown)
		before, err := machinesOf(ctx, generate.ScaleDown)()
		Expect(err).NotTo(HaveOccurred())
		etcdSet := onlySet(before, "EtcdNodeSet")
		members, err := listOf(ctx, generate.ScaleDown, "EtcdNode")
		Expect(err).NotTo(HaveOccurred())
		Expect(members).To(HaveLen(3))
		var removing []string
		for _, member := range members {
			if member.GetDeletionTimestamp() != nil {
				removing = append(removing, member.GetName())
			}
		}
		Expect(removing).To(HaveLen(1), "one member is being removed")
		Expect(m.Members()).To(HaveLen(3))

		By("starting the operator of this checkout, whose removals of members succeed")
		harness.StartManager()
		m.Drive(harness.AnyMember, func() error {
			if members, learners := m.Members(), m.Learners(); len(members) != 1 || len(learners) > 0 {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nodesIn(ctx, generate.ScaleDown, "EtcdNode", 1, etcdSet)()
		})
		Eventually(conditionsObserved(ctx, generate.ScaleDown), settleWithin, harness.Interval).Should(Succeed())

		after, err := machinesOf(ctx, generate.ScaleDown)()
		Expect(err).NotTo(HaveOccurred())
		Expect(setsOf(after, "EtcdNodeSet")).To(ConsistOf(setsOf(before, "EtcdNodeSet")), "a set was created")
		Expect(setsOf(after, "WorkerNodeSet")).To(ConsistOf(setsOf(before, "WorkerNodeSet")), "a set was created")
		var deleted []string
		for name := range before.VMs {
			if _, ok := after.VMs[name]; !ok {
				deleted = append(deleted, name)
			}
		}
		Expect(deleted).To(ContainElements(removing), "the member that was being removed is not")
		Expect(deleted).To(HaveLen(2), "the scale-down removes two members, and nothing else")
		for _, name := range deleted {
			Expect(before.Nodes).To(HaveKey("EtcdNode/"+name), "the virtual machine %s is not a member", name)
		}
		expectKept(before, after, deleted, 0)
	})
})
