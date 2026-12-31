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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim requirements of docs/specs/upgrade/spec.md about changes of the stored objects: after the upgrade
// (UPG-014), and while no operator acted (UPG-042).

// within is the bound of the requirements of the node pools that say "within one minute" (NP-100), and the time that
// the tests give the operator to create a node or a member that the specifications of the layers create without a
// bound of their own.
const within = time.Minute

// children are the members or nodes of a set, by name, with their UIDs, and whether each is being deleted.
type children map[string]child

type child struct {
	UID      types.UID
	Deleting bool
}

// etcdNodesOf returns a function that reads the EtcdNode objects that a set owns, by the UID of the set.
func etcdNodesOf(ctx context.Context, namespace string, owner types.UID) func() (children, error) {
	return func() (children, error) {
		var list kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &list, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		owned := children{}
		for _, n := range list.Items {
			if ref := metav1.GetControllerOf(&n); ref != nil && ref.UID == owner {
				owned[n.Name] = child{UID: n.UID, Deleting: !n.DeletionTimestamp.IsZero()}
			}
		}
		return owned, nil
	}
}

// workerNodesOf returns a function that reads the WorkerNode objects of a namespace, by name, with an error when one
// of them is not owned by the set of a UID.
func workerNodesOf(ctx context.Context, namespace string, owner types.UID) func() (children, error) {
	return func() (children, error) {
		var list kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &list, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		nodes := children{}
		for _, n := range list.Items {
			if ref := metav1.GetControllerOf(&n); ref == nil || ref.UID != owner {
				return nil, fmt.Errorf("the WorkerNode %s is not owned by the set that the previous release created",
					n.Name)
			}
			nodes[n.Name] = child{UID: n.UID, Deleting: !n.DeletionTimestamp.IsZero()}
		}
		return nodes, nil
	}
}

// notDeleting returns the names of the children that are not being deleted.
func (c children) notDeleting() []string {
	var names []string
	for name, child := range c {
		if !child.Deleting {
			names = append(names, name)
		}
	}
	return names
}

// onlySet returns the UID of the only set of a kind in a namespace.
func onlySet(m machines, kind string) types.UID {
	var name string
	var uid types.UID
	for key, s := range m.Sets {
		if len(key) > len(kind) && key[:len(kind)+1] == kind+"/" {
			ExpectWithOffset(1, name).To(BeEmpty(), "more than one %s", kind)
			name, uid = key[len(kind)+1:], s.UID
		}
	}
	ExpectWithOffset(1, name).NotTo(BeEmpty(), "no %s", kind)
	return uid
}

var _ = Describe("Changes of the objects that the previous release stored", Serial, func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("[UPG-014] adds the members and the nodes of a scale-up after the upgrade to the sets that exist, and keeps "+
		"the machines that exist", func() {
		m := upgradeFrom(ctx, layersNone)
		harness.StartManager()
		Eventually(conditionsObserved(ctx, layersNone), settleWithin, harness.Interval).Should(Succeed())
		before, err := machinesOf(ctx, layersNone)()
		Expect(err).NotTo(HaveOccurred())
		etcdSet := onlySet(before, "EtcdNodeSet")
		workerSet := onlySet(before, "WorkerNodeSet")

		By("scaling etcd from one member to three, and the node pool from one node to two")
		var e kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersNone, Name: "etcd"}, &e)).
			To(Succeed())
		harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = ptr.To[int32](3) })
		var pool kubernetesimalv1alpha1.NodePool
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersNone, Name: "workers"}, &pool)).
			To(Succeed())
		harness.Change(ctx, harness.K8sClient, &pool, func() { pool.Spec.Replicas = ptr.To[int32](2) })

		m.Drive(harness.AnyMember, func() error {
			if members, learners := m.Members(), m.Learners(); len(members) != 3 || len(learners) > 0 {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nil
		})
		Eventually(func(g Gomega) {
			members, err := etcdNodesOf(ctx, layersNone, etcdSet)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(members.notDeleting()).To(HaveLen(3))
			nodes, err := workerNodesOf(ctx, layersNone, workerSet)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(nodes.notDeleting()).To(HaveLen(2))
		}, within, harness.Interval).Should(Succeed())

		after, err := machinesOf(ctx, layersNone)()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Sets).To(HaveLen(len(before.Sets)), "a set was created")
		for key, s := range before.Sets {
			Expect(after.Sets).To(HaveKeyWithValue(key, HaveField("UID", s.UID)))
		}
		for key, uid := range before.Nodes {
			Expect(after.Nodes).To(HaveKeyWithValue(key, uid), "a member or a node that existed was replaced")
		}
		for name, uid := range before.VMs {
			Expect(after.VMs).To(HaveKeyWithValue(name, uid), "a virtual machine that existed was replaced")
		}
	})

	It("[UPG-042] handles a scale-up and a lost machine of the time without an operator within the times of the "+
		"node pools, counted from the start of the operator", func() {
		upgradeFrom(ctx, layersAll)
		before, err := machinesOf(ctx, layersAll)()
		Expect(err).NotTo(HaveOccurred())
		workerSet := onlySet(before, "WorkerNodeSet")
		nodes, err := workerNodesOf(ctx, layersAll, workerSet)()
		Expect(err).NotTo(HaveOccurred())
		Expect(nodes.notDeleting()).To(HaveLen(2))
		lost := nodes.notDeleting()[0]

		By("scaling the node pool from two nodes to three, and deleting the virtual machine of " + lost +
			", while no operator acts")
		var pool kubernetesimalv1alpha1.NodePool
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersAll, Name: "workers"}, &pool)).
			To(Succeed())
		harness.Change(ctx, harness.K8sClient, &pool, func() { pool.Spec.Replicas = ptr.To[int32](3) })
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersAll, Name: lost}, &vmi)).
			To(Succeed())
		Expect(harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())

		By("starting the operator of this checkout")
		harness.StartManager()
		started := time.Now()

		// NP-090 creates the missing nodes without waiting, and NP-100 starts to remove the node whose virtual machine
		// is lost within one minute, after which the set creates a node in its place.
		Eventually(func(g Gomega) {
			current, err := workerNodesOf(ctx, layersAll, workerSet)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current).To(Or(Not(HaveKey(lost)), HaveKeyWithValue(lost, HaveField("Deleting", true))),
				"the removal of %s has not started", lost)
			g.Expect(len(current.notDeleting())).To(BeNumerically(">=", 2),
				"the node of the scale-up has not been created")
		}, within, harness.Interval).Should(Succeed())
		GinkgoWriter.Printf("the operator acted on both changes %s after it started\n", time.Since(started))

		Eventually(func(g Gomega) {
			current, err := workerNodesOf(ctx, layersAll, workerSet)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current).NotTo(HaveKey(lost))
			g.Expect(current.notDeleting()).To(HaveLen(3))
		}, within, harness.Interval).Should(Succeed())
		after, err := machinesOf(ctx, layersAll)()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Sets).To(HaveLen(len(before.Sets)), "a set was created")
		for key, uid := range before.Nodes {
			if key != "WorkerNode/"+lost {
				Expect(after.Nodes).To(HaveKeyWithValue(key, uid), "a member or a node that was kept was replaced")
			}
		}
	})
})
