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

package upgrade

import (
	"context"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-232 of docs/specs/etcd/spec.md with the objects that the previous release stored, which did
// not have spec.virtualMachine: the operator of this checkout keeps the members of the clusters that exist, and a
// member that it adds to a cluster without the field has the default size and no quota in its configuration.

// expectNoSize expects that no object of the etcd layers of a namespace has a size: neither the Cluster and the Etcd
// objects, nor the templates of the internal kinds, nor the EtcdNode objects.
func expectNoSize(ctx context.Context, namespace string) {
	var clusters kubernetesimalv1alpha1.ClusterList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &clusters, client.InNamespace(namespace))).To(Succeed())
	for _, c := range clusters.Items {
		ExpectWithOffset(1, c.Spec.Etcd.VirtualMachine).To(BeNil(), "the Cluster %s", c.Name)
	}
	var etcds kubernetesimalv1alpha1.EtcdList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
	ExpectWithOffset(1, etcds.Items).NotTo(BeEmpty())
	for _, e := range etcds.Items {
		ExpectWithOffset(1, e.Spec.VirtualMachine).To(BeNil(), "the Etcd %s", e.Name)
	}
	var deployments kubernetesimalv1alpha1.EtcdNodeDeploymentList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &deployments, client.InNamespace(namespace))).To(Succeed())
	for _, d := range deployments.Items {
		ExpectWithOffset(1, d.Spec.Template.Spec.VirtualMachine).To(BeNil(), "the EtcdNodeDeployment %s", d.Name)
	}
	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &sets, client.InNamespace(namespace))).To(Succeed())
	for _, s := range sets.Items {
		ExpectWithOffset(1, s.Spec.Template.Spec.VirtualMachine).To(BeNil(), "the EtcdNodeSet %s", s.Name)
	}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(Succeed())
	for _, n := range nodes.Items {
		ExpectWithOffset(1, n.Spec.VirtualMachine).To(BeNil(), "the EtcdNode %s", n.Name)
	}
}

var _ = Describe("The size of the etcd members after an upgrade from the objects that the previous release stored",
	Serial, func() {
		var ctx context.Context

		BeforeEach(func() {
			ctx = context.Background()
		})

		for _, scenario := range []string{clusterAll, layersAll} {
			It("[ETCD-232] keeps every member and runs no command in a virtual machine, in the scenario "+scenario,
				func() {
					upgradeFrom(ctx, scenario)
					before, err := machinesOf(ctx, scenario)()
					Expect(err).NotTo(HaveOccurred())
					Expect(before.VMs).NotTo(BeEmpty())

					commands := len(harness.Machines.Calls())
					harness.StartManager()
					Consistently(machinesOf(ctx, scenario), keptFor, harness.Interval).Should(Equal(before))
					Eventually(conditionsObserved(ctx, scenario), settleWithin, harness.Interval).Should(Succeed())
					Expect(machinesOf(ctx, scenario)()).To(Equal(before))
					Expect(commandsSince(commands)).To(BeEmpty(), "the operator ran commands in the machines")
					expectNoSize(ctx, scenario)
				})
		}

		It("[ETCD-232] gives a member that is added after the upgrade the default size and no quota", func() {
			m := upgradeFrom(ctx, layersNone)
			harness.StartManager()
			Eventually(conditionsObserved(ctx, layersNone), settleWithin, harness.Interval).Should(Succeed())
			before, err := machinesOf(ctx, layersNone)()
			Expect(err).NotTo(HaveOccurred())
			expectNoSize(ctx, layersNone)

			By("scaling etcd from one member to two")
			var e kubernetesimalv1alpha1.Etcd
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersNone, Name: "etcd"}, &e)).
				To(Succeed())
			harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = ptr.To[int32](2) })
			m.Drive(harness.AnyMember, func() error {
				if members, learners := m.Members(), m.Learners(); len(members) != 2 || len(learners) > 0 {
					return fmt.Errorf("the members are %v, and the learners %v", members, learners)
				}
				return nil
			})

			var added string
			for _, name := range m.Members() {
				if _, existed := before.VMs[name]; !existed {
					added = name
				}
			}
			Expect(added).NotTo(BeEmpty(), "no member was added")
			var vmi kubevirtv1.VirtualMachineInstance
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersNone, Name: added}, &vmi)).
				To(Succeed())
			Expect(harness.SizeOf(&vmi)).To(Equal(harness.Size(1, "2Gi")))

			script, err := harness.LastSetupScript(ctx, layersNone, added)
			Expect(err).NotTo(HaveOccurred())
			_, parsed, err := harness.ParseSetup(script)
			Expect(err).NotTo(HaveOccurred())
			config := string(parsed.Files[harness.EtcdConfigPath].Content)
			Expect(config).NotTo(BeEmpty())
			Expect(strings.Contains(config, "quota-backend-bytes")).To(BeFalse(), "the configuration is\n%s", config)
			expectNoSize(ctx, layersNone)
		})
	})
