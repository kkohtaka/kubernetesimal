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

package removal

import (
	"context"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 9 of its plan is about: a member that is
// removed leaves the member list before its virtual machine is deleted (ETCD-052), and a member whose virtual machine
// does not answer, or no longer exists, is still removed, through the members that remain (ETCD-053).

var _ = Describe("Removing a member of an etcd cluster", func() {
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

	// buildModel creates an Etcd object of three members, waits until they are all ready, and turns on the rule of
	// ETCD-052.
	buildModel := func() (*kubernetesimalv1alpha1.Etcd, *harness.MemberModel) {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that, so that it holds only what the test makes the operator do.
		m.Set(func(m *harness.MemberModel) {
			m.LeaveBeforeMachineGoes = true
			m.Left = nil
			m.Removals = 0
			m.MachinesDeleted = nil
		})
		return e, m
	}

	It("[ETCD-052] takes each member that is removed out of the member list before it deletes its virtual machine",
		func() {
			e, m := buildModel()
			// Leaving takes a while, so that a virtual machine that is deleted too early is deleted while its member
			// is still in the member list.
			m.Set(func(m *harness.MemberModel) { m.LeaveTakes = 3 * time.Second })

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(m.LeftMembers()).To(HaveLen(2))
			Expect(m.DeletedMachines()).To(ConsistOf(m.LeftMembers()))
		})

	It("[ETCD-053] removes a member whose virtual machine does not answer, through the members that remain", func() {
		e, m := buildModel()
		// Whichever member the operator removes, its machine does not answer.
		harness.Machines.Answer(harness.Unreachable)

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))

		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.RecordedViolations()).To(BeEmpty())
		Expect(m.LeftMembers()).To(HaveLen(1))
		Expect(m.RemovedThroughTheCluster()).To(Equal(1))
		Expect(m.DeletedMachines()).To(Equal(m.LeftMembers()))
	})

	It("[ETCD-094] removes a member whose SSH server presents another host key, through the members that remain",
		func() {
			e, m := buildModel()
			// Whichever member the operator removes, its SSH server does not prove the host key of the member.
			harness.Machines.Answer(harness.HostKeyMismatch)

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(m.LeftMembers()).To(HaveLen(1))
			Expect(m.RemovedThroughTheCluster()).To(Equal(1))
			Expect(m.DeletedMachines()).To(Equal(m.LeftMembers()))
		})

	It("[ETCD-053] removes a member whose virtual machine never finishes a command, through the members that remain",
		func() {
			e, m := buildModel()
			harness.Machines.Hang(func(call harness.CommandCall) bool { return call.Command == harness.LeaveScript })

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(m.LeftMembers()).To(HaveLen(1))
			Expect(m.RemovedThroughTheCluster()).To(Equal(1))
		})

	It("[ETCD-053] removes a member whose virtual machine no longer exists, through the members that remain", func() {
		e, m := buildModel()
		node, err := harness.GetNodeOf(ctx, namespace, m.Members()[0])
		Expect(err).NotTo(HaveOccurred())

		// The machine is gone, and the operator cannot create it again.
		harness.Writes.Fail(namespace, "VirtualMachineInstance")
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(
			ctx,
			types.NamespacedName{Namespace: namespace, Name: node.Status.VirtualMachineInstanceRef.Name},
			&vmi,
		)).To(Succeed())
		Expect(harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())
		Eventually(func() bool {
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&vmi), &vmi)
			return apierrors.IsNotFound(err)
		}, harness.Timeout, harness.Interval).Should(BeTrue())
		harness.Machines.Answer(func(call harness.CommandCall) error {
			if m.NameAt(call.Address) == node.Name {
				return harness.Unreachable(call)
			}
			return m.Run(call)
		})

		// The operator removes the member when its EtcdNode is deleted. Which member a decrease of the replicas
		// removes is the operator's choice, so the test chooses by deleting the EtcdNode itself.
		Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(m.Members, harness.Timeout, harness.Interval).ShouldNot(ContainElement(node.Name))
		Expect(m.LeftMembers()).To(Equal([]string{node.Name}))
		Expect(m.RemovedThroughTheCluster()).To(Equal(1))
		Eventually(func() bool {
			var current kubernetesimalv1alpha1.EtcdNode
			return apierrors.IsNotFound(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current))
		}, harness.Timeout, harness.Interval).Should(BeTrue())

		// The operator adds a member in its place once it can create machines again.
		harness.Writes.Reset()
		harness.Writes.BeforeDelete(m.BeforeDelete)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-053] tries again to remove a member while the cluster cannot be reached, and removes it once it can",
		func() {
			e, m := buildModel()
			harness.Machines.Answer(harness.Unreachable)
			m.Set(func(m *harness.MemberModel) { m.ClusterDown = true })

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))

			// The operator starts removing a member, and keeps it and its virtual machine while it cannot.
			Eventually(func() (int, error) {
				var nodes kubernetesimalv1alpha1.EtcdNodeList
				if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
					return 0, err
				}
				deleting := 0
				for i := range nodes.Items {
					if !nodes.Items[i].DeletionTimestamp.IsZero() {
						deleting++
					}
				}
				return deleting, nil
			}, harness.Timeout, harness.Interval).Should(Equal(1))
			Consistently(m.Members, 10*time.Second, harness.Interval).Should(HaveLen(3))
			Expect(harness.CountVirtualMachines(ctx, namespace)).To(Equal(3))

			m.Set(func(m *harness.MemberModel) { m.ClusterDown = false })

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(m.LeftMembers()).To(HaveLen(1))
			Expect(m.RemovedThroughTheCluster()).To(Equal(1))
		})
})
