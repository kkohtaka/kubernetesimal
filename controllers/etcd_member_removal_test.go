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

package controllers

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 9 of its plan is about: a member that is
// removed leaves the member list before its virtual machine is deleted (ETCD-052), and a member whose virtual machine
// does not answer, or no longer exists, is still removed, through the members that remain (ETCD-053).

// unreachable is what the command runner returns for a machine that does not accept a connection.
func unreachable(commandCall) error {
	return &ssh.ConnectError{Err: errors.New("could not dial: i/o timeout")}
}

var _ = Describe("Removing a member of an etcd cluster", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	// buildModel creates an Etcd object of three members, waits until they are all ready, and turns on the rule of
	// ETCD-052.
	buildModel := func() (*kubernetesimalv1alpha1.Etcd, *memberModel) {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
		m.drive(anyMember, settledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		// The operator replaces the first member of a new cluster once, which is a known limitation. The record
		// starts after that, so that it holds only what the test makes the operator do.
		m.set(func(m *memberModel) {
			m.leaveBeforeMachineGoes = true
			m.left = nil
			m.removals = 0
			m.machinesDeleted = nil
		})
		return e, m
	}

	It("[ETCD-052] takes each member that is removed out of the member list before it deletes its virtual machine",
		func() {
			e, m := buildModel()
			// Leaving takes a while, so that a virtual machine that is deleted too early is deleted while its member
			// is still in the member list.
			m.set(func(m *memberModel) { m.leaveTakes = 3 * time.Second })

			changeEtcd(ctx, e, withReplicas(1))

			m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.1"))
			Expect(m.recordedViolations()).To(BeEmpty())
			Expect(m.leftMembers()).To(HaveLen(2))
			Expect(m.deletedMachines()).To(ConsistOf(m.leftMembers()))
		})

	It("[ETCD-053] removes a member whose virtual machine does not answer, through the members that remain", func() {
		e, m := buildModel()
		// Whichever member the operator removes, its machine does not answer.
		machines.Answer(unreachable)

		changeEtcd(ctx, e, withReplicas(2))

		m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.recordedViolations()).To(BeEmpty())
		Expect(m.leftMembers()).To(HaveLen(1))
		Expect(m.removedThroughTheCluster()).To(Equal(1))
		Expect(m.deletedMachines()).To(Equal(m.leftMembers()))
	})

	It("[ETCD-094] removes a member whose SSH server presents another host key, through the members that remain",
		func() {
			e, m := buildModel()
			// Whichever member the operator removes, its SSH server does not prove the host key of the member.
			machines.Answer(hostKeyMismatch)

			changeEtcd(ctx, e, withReplicas(2))

			m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.recordedViolations()).To(BeEmpty())
			Expect(m.leftMembers()).To(HaveLen(1))
			Expect(m.removedThroughTheCluster()).To(Equal(1))
			Expect(m.deletedMachines()).To(Equal(m.leftMembers()))
		})

	It("[ETCD-053] removes a member whose virtual machine never finishes a command, through the members that remain",
		func() {
			e, m := buildModel()
			machines.Hang(func(call commandCall) bool { return call.Command == leaveScript })

			changeEtcd(ctx, e, withReplicas(2))

			m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.recordedViolations()).To(BeEmpty())
			Expect(m.leftMembers()).To(HaveLen(1))
			Expect(m.removedThroughTheCluster()).To(Equal(1))
		})

	It("[ETCD-053] removes a member whose virtual machine no longer exists, through the members that remain", func() {
		e, m := buildModel()
		node, err := getNodeOf(ctx, namespace, m.members()[0])
		Expect(err).NotTo(HaveOccurred())

		// The machine is gone, and the operator cannot create it again.
		writes.Fail(namespace, "VirtualMachineInstance")
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(k8sClient.Get(
			ctx,
			types.NamespacedName{Namespace: namespace, Name: node.Status.VirtualMachineInstanceRef.Name},
			&vmi,
		)).To(Succeed())
		Expect(k8sClient.Delete(ctx, &vmi)).To(Succeed())
		Eventually(func() bool {
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&vmi), &vmi)
			return apierrors.IsNotFound(err)
		}, timeout, interval).Should(BeTrue())
		machines.Answer(func(call commandCall) error {
			if m.nameAt(call.Address) == node.Name {
				return unreachable(call)
			}
			return m.run(call)
		})

		// The operator removes the member when its EtcdNode is deleted. Which member a decrease of the replicas
		// removes is the operator's choice, so the test chooses by deleting the EtcdNode itself.
		Expect(k8sClient.Delete(ctx, node)).To(Succeed())

		Eventually(m.members, timeout, interval).ShouldNot(ContainElement(node.Name))
		Expect(m.leftMembers()).To(Equal([]string{node.Name}))
		Expect(m.removedThroughTheCluster()).To(Equal(1))
		Eventually(func() bool {
			var current kubernetesimalv1alpha1.EtcdNode
			return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current))
		}, timeout, interval).Should(BeTrue())

		// The operator adds a member in its place once it can create machines again.
		writes.Reset()
		writes.BeforeDelete(m.beforeDelete)
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))
		Expect(m.recordedViolations()).To(BeEmpty())
	})

	It("[ETCD-053] tries again to remove a member while the cluster cannot be reached, and removes it once it can",
		func() {
			e, m := buildModel()
			machines.Answer(unreachable)
			m.set(func(m *memberModel) { m.clusterDown = true })

			changeEtcd(ctx, e, withReplicas(2))

			// The operator starts removing a member, and keeps it and its virtual machine while it cannot.
			Eventually(func() (int, error) {
				var nodes kubernetesimalv1alpha1.EtcdNodeList
				if err := k8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
					return 0, err
				}
				deleting := 0
				for i := range nodes.Items {
					if !nodes.Items[i].DeletionTimestamp.IsZero() {
						deleting++
					}
				}
				return deleting, nil
			}, timeout, interval).Should(Equal(1))
			Consistently(m.members, 10*time.Second, interval).Should(HaveLen(3))
			Expect(countVirtualMachines(ctx, namespace)).To(Equal(3))

			m.set(func(m *memberModel) { m.clusterDown = false })

			m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
			Expect(m.recordedViolations()).To(BeEmpty())
			Expect(m.leftMembers()).To(HaveLen(1))
			Expect(m.removedThroughTheCluster()).To(Equal(1))
		})
})

// getNodeOf returns the EtcdNode of a name.
func getNodeOf(ctx context.Context, namespace, name string) (*kubernetesimalv1alpha1.EtcdNode, error) {
	var node kubernetesimalv1alpha1.EtcdNode
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
		return nil, err
	}
	return &node, nil
}
