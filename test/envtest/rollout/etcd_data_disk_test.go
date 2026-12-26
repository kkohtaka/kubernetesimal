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

package rollout

import (
	"context"
	"fmt"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on spec.dataDisk that a change replaces every member
// (ETCD-060), and that an upgrade of the operator from a version without the field replaces none (ETCD-181).

// withDataDisks returns an error until the cluster has settled at replicas members of etcd 3.5.1, none of which is
// one of old, and the virtual machine of every member attaches its claim data-<member> of the given size, or no claim
// when the size is empty.
func withDataDisks(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	size string,
	old []string,
) func() error {
	settled := harness.SettledWithoutFirstMember(ctx, m, e, replicas, "3.5.1")
	return func() error {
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
		claims, err := harness.Claims(ctx, m.Namespace)
		if err != nil {
			return err
		}
		for i := range vmis {
			attached, err := harness.DataDiskOf(&vmis[i])
			if err != nil {
				return fmt.Errorf("virtual machine %q: %w", vmis[i].Name, err)
			}
			if size == "" {
				if attached != "" {
					return fmt.Errorf("virtual machine %q attaches the claim %s", vmis[i].Name, attached)
				}
				continue
			}
			if attached != harness.DataDiskClaimName(vmis[i].Name) {
				return fmt.Errorf("virtual machine %q attaches %q as its data disk", vmis[i].Name, attached)
			}
			claim, ok := claims[attached]
			if !ok {
				return fmt.Errorf("the claim %s does not exist", attached)
			}
			request := claim.Spec.Resources.Requests[corev1.ResourceStorage]
			if request.Cmp(resource.MustParse(size)) != 0 {
				return fmt.Errorf("the claim %s requests %s, not %s", attached, request.String(), size)
			}
		}
		return nil
	}
}

// claimUIDs returns the UIDs of the claims of a namespace by their names.
func claimUIDs(ctx context.Context, namespace string) (map[string]types.UID, error) {
	claims, err := harness.Claims(ctx, namespace)
	if err != nil {
		return nil, err
	}
	uids := map[string]types.UID{}
	for name, claim := range claims {
		uids[name] = claim.UID
	}
	return uids, nil
}

// commandCount returns how many commands the operator ran on the machines of the members of the model.
// forgetProvisionedMachines removes provisionedVirtualMachineInstanceUID from the status of every EtcdNode of a
// namespace, as a version of the operator before it was added leaves the status, and returns the UID of the
// VirtualMachineInstance of each EtcdNode, by its name. The operator is stopped while it runs.
func forgetProvisionedMachines(ctx context.Context, namespace string) map[string]types.UID {
	machines := map[string]types.UID{}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(Succeed())
	for i := range nodes.Items {
		node := &nodes.Items[i]
		ExpectWithOffset(1, node.Status.ProvisionedVirtualMachineInstanceUID).NotTo(BeEmpty(),
			"%s has no provisionedVirtualMachineInstanceUID to remove", node.Name)
		machines[node.Name] = harness.GetVirtualMachine(ctx, node).UID
		ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var current kubernetesimalv1alpha1.EtcdNode
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current); err != nil {
				return err
			}
			current.Status.ProvisionedVirtualMachineInstanceUID = ""
			return harness.K8sClient.Status().Update(ctx, &current)
		})).To(Succeed())
	}
	return machines
}

// provisionedMachines returns provisionedVirtualMachineInstanceUID of every EtcdNode of a namespace, by its name.
func provisionedMachines(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		machines := map[string]types.UID{}
		for i := range nodes.Items {
			machines[nodes.Items[i].Name] = nodes.Items[i].Status.ProvisionedVirtualMachineInstanceUID
		}
		return machines, nil
	}
}

func commandCount(m *harness.MemberModel) int {
	count := 0
	for _, name := range m.CalledMembers() {
		count += len(m.CallsOf(name))
	}
	return count
}

var _ = Describe("The data disks of an etcd cluster", func() {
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

	It("[ETCD-060] replaces every member when spec.dataDisk is set, when its size or its storage class changes, and "+
		"when it is removed", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})
		m.Drive(harness.AnyMember, withDataDisks(ctx, m, e, 3, "", nil))

		for _, step := range []struct {
			name             string
			size             string
			storageClassName string
		}{
			{name: "setting spec.dataDisk", size: "4Gi"},
			{name: "changing its size", size: "8Gi"},
			{name: "setting its storage class", size: "8Gi", storageClassName: "fast"},
			{name: "removing it"},
		} {
			By(step.name)
			old := m.Members()
			Expect(old).To(HaveLen(3))
			harness.ChangeEtcd(ctx, e, harness.WithDataDisk(step.size, step.storageClassName))
			m.Drive(harness.AnyMember, withDataDisks(ctx, m, e, 3, step.size, old))
			Expect(m.LeftMembers()).To(ContainElements(old))
			if step.storageClassName != "" {
				claims, err := harness.Claims(ctx, namespace)
				Expect(err).NotTo(HaveOccurred())
				for _, member := range m.Members() {
					Expect(claims[harness.DataDiskClaimName(member)].Spec.StorageClassName).
						To(HaveValue(Equal(step.storageClassName)))
				}
			}
		}

		// The claims of the members that were replaced went with them (ETCD-179).
		Eventually(func() (map[string]types.UID, error) { return claimUIDs(ctx, namespace) },
			harness.Timeout, harness.Interval).Should(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-181] keeps the EtcdNodeSets and the virtual machines of a cluster without spec.dataDisk when the "+
		"operator starts again, and runs no command", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		Expect(before.Sets).NotTo(BeEmpty())
		members, left := m.Members(), m.LeftMembers()
		commands := commandCount(m)

		By("stopping the operator and leaving the status of each EtcdNode as a version before this one leaves it")
		harness.StopManager()
		machines := forgetProvisionedMachines(ctx, namespace)
		Expect(machines).To(HaveLen(3))
		By("starting the operator again")
		harness.StartManager()

		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		Expect(commandCount(m)).To(Equal(commands))
		Expect(harness.Claims(ctx, namespace)).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
		// The operator records the virtual machine that each member runs in, without setting it up (decision 56).
		Eventually(provisionedMachines(ctx, namespace), harness.Timeout, harness.Interval).Should(Equal(machines))
	})

	// A cluster with spec.dataDisk did not exist before the field, so this is no upgrade of ETCD-181, and claims no
	// requirement: a restart of the operator keeps the claims too.
	It("keeps the EtcdNodeSets, the virtual machines, and the claims of a cluster with spec.dataDisk when the "+
		"operator starts again, and runs no command", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithDataDisk("4Gi", ""))
		m.Drive(harness.AnyMember, withDataDisks(ctx, m, e, 3, "4Gi", nil))
		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		claims, err := claimUIDs(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(claims).To(HaveLen(3))
		members, left := m.Members(), m.LeftMembers()
		commands := commandCount(m)

		By("restarting the operator")
		harness.RestartManager()

		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		Expect(claimUIDs(ctx, namespace)).To(Equal(claims))
		Expect(commandCount(m)).To(Equal(commands))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
