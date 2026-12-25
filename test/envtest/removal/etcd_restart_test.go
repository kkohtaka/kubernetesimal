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
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim ETCD-082 of docs/specs/etcd/spec.md, which step 11 of its plan is about: when the operator
// restarts, the clusters keep running, and no member is replaced or removed because of the restart.

// restartObserved is how long a test watches a cluster at least after it restarted the operator. The restarted
// operator reconciles every object as soon as it starts. A replacement would start within that time: a member that
// the operator takes as not ready is replaced after the next probe, which comes five seconds later.
const restartObserved = 45 * time.Second

// probedWithin is how long a test waits for the restarted operator to probe a cluster and its members. The operator
// keeps the time of the last probe in the status, and probes a ready cluster and a ready member three minutes after
// that, also when it restarted in the meantime.
const probedWithin = 4 * time.Minute

// machineAddresses returns the addresses of the virtual machines of a namespace.
func machineAddresses(ctx context.Context, namespace string) []string {
	var vmis kubevirtv1.VirtualMachineInstanceList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))).To(Succeed())
	var addresses []string
	for i := range vmis.Items {
		address := harness.AddressOf(&vmis.Items[i])
		ExpectWithOffset(1, address).NotTo(BeEmpty())
		addresses = append(addresses, address)
	}
	return addresses
}

// commandCount returns the number of commands that the operator has run on the machines at some addresses. The
// fake KubeVirt never gives two machines one address, so the count leaves out the commands that the operator runs on
// the machines of other clusters, such as the clusters that earlier tests left behind.
func commandCount(addresses []string) int {
	count := 0
	for _, address := range addresses {
		count += len(harness.Machines.CallsTo(address))
	}
	return count
}

// probeTargets returns the addresses at which the operator checks the health of a cluster and of each of its members.
func probeTargets(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) []string {
	targets := []string{harness.GetClusterAddress(ctx, e)}
	for _, node := range harness.ListEtcdNodes(ctx, e.Namespace) {
		var service corev1.Service
		ExpectWithOffset(1, node.Status.PeerServiceRef).NotTo(BeNil())
		ExpectWithOffset(1, harness.K8sClient.Get(
			ctx,
			types.NamespacedName{Namespace: e.Namespace, Name: node.Status.PeerServiceRef.Name},
			&service,
		)).To(Succeed())
		targets = append(targets, fmt.Sprintf("%s:2379", service.Spec.ClusterIP))
	}
	return targets
}

// clusterObjects returns the UIDs of the EtcdNodes and the virtual machines of a namespace, by name, and an error
// when one of them is being deleted.
func clusterObjects(ctx context.Context, namespace string) (map[string]types.UID, error) {
	objects := map[string]types.UID{}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if !node.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("the EtcdNode %s is being deleted", node.Name)
		}
		objects["EtcdNode/"+node.Name] = node.UID
	}
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range vmis.Items {
		vmi := &vmis.Items[i]
		if !vmi.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("the virtual machine %s is being deleted", vmi.Name)
		}
		objects["VirtualMachineInstance/"+vmi.Name] = vmi.UID
	}
	return objects, nil
}

var _ = Describe("Restarting the operator", func() {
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

	It("[ETCD-082] keeps a cluster running, and replaces and removes none of its members", func() {
		// The cluster runs a version that is not the default, so that a restart that fell back to the default would
		// show as members of another version.
		const version = "3.5.4"
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithVersion(version))
		// The first member is replaced once after the cluster becomes ready for the first time, which is a known
		// limitation and not caused by a restart. The test restarts the operator after that replacement, once it is
		// complete: the EtcdNode of the first member goes away only after its virtual machine has, and the status can
		// show three ready members before that, since it may take a moment to show the fourth (ETCD-047).
		settled := harness.SettledWithoutFirstMember(ctx, m, e, 3, version)
		var objects map[string]types.UID
		m.Drive(harness.AnyMember, func() error {
			if err := settled(); err != nil {
				return err
			}
			current, err := clusterObjects(ctx, namespace)
			if err != nil {
				return err
			}
			if len(current) != 6 {
				return fmt.Errorf("the EtcdNodes and virtual machines are %v", current)
			}
			objects = current
			return nil
		})

		members := m.Members()
		Expect(members).To(HaveLen(3))
		left := m.LeftMembers()
		deleted := m.DeletedMachines()
		removed := m.RemovedThroughTheCluster()
		addresses := machineAddresses(ctx, namespace)
		Expect(addresses).To(HaveLen(3))
		targets := probeTargets(ctx, e)
		Expect(targets).To(HaveLen(4))
		probes := map[string]int{}
		for _, target := range targets {
			probes[target] = len(harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, target))
		}

		By("restarting the operator")
		restarted := time.Now()
		harness.RestartManager()
		commands := commandCount(addresses)

		// probed says whether the restarted operator has checked the health of the cluster and of every member.
		probed := func() bool {
			for _, target := range targets {
				if len(harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, target)) <= probes[target] {
					return false
				}
			}
			return true
		}

		running := func() error {
			if current := m.Members(); fmt.Sprint(current) != fmt.Sprint(members) {
				return fmt.Errorf("the member list was %v and is %v", members, current)
			}
			if err := harness.SettledAt(ctx, m, e, 3, version)(); err != nil {
				return err
			}
			current, err := clusterObjects(ctx, namespace)
			if err != nil {
				return err
			}
			if fmt.Sprint(current) != fmt.Sprint(objects) {
				return fmt.Errorf("the EtcdNodes and virtual machines were %v and are %v", objects, current)
			}
			status, err := harness.EtcdStatus(ctx, e)()
			if err != nil {
				return err
			}
			for _, condition := range status.Conditions {
				if condition.Type == kubernetesimalv1alpha1.EtcdConditionTypeReady &&
					condition.Status != metav1.ConditionTrue {
					return fmt.Errorf("the condition Ready is %s: %s", condition.Status, condition.Message)
				}
			}
			if n := commandCount(addresses); n != commands {
				return fmt.Errorf("the operator ran %d commands on the machines after it restarted", n-commands)
			}
			return nil
		}
		// The cluster is watched until the restarted operator has probed it and its members, and for restartObserved
		// at least.
		for time.Since(restarted) < restartObserved || !probed() {
			Expect(running()).To(Succeed())
			Expect(time.Since(restarted)).To(BeNumerically("<", probedWithin),
				"the restarted operator did not probe the cluster and every member")
			time.Sleep(harness.Interval)
		}
		// The probes may have been answered just now, and the operator acts on them within a moment.
		Consistently(running, harness.Settle, harness.Interval).Should(Succeed())

		Expect(m.LeftMembers()).To(Equal(left), "a member left the member list")
		Expect(m.DeletedMachines()).To(Equal(deleted), "the operator deleted a virtual machine")
		Expect(m.RemovedThroughTheCluster()).To(Equal(removed), "the operator removed a member through the cluster")
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
