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
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/upgrade/generate"
)

// These tests claim UPG-016 of docs/specs/upgrade/spec.md: what a release changes in the way a machine is set up
// reaches a machine only when a change of the user replaces it. The stored cloud-init data of every member and node are
// changed first, as a release that set machines up in another way would have written them: the machines that the
// previous release set up keep them through scaling, the replacement of a lost machine, and deletion, and every machine
// that the operator of this checkout creates gets its own.

// earlierSetup is the line that withEarlierSetup adds to the stored cloud-init data.
const earlierSetup = "# set up by an earlier release"

// withEarlierSetup returns a change of the stored objects that adds earlierSetup to the cloud-init data of every
// member and node.
func withEarlierSetup(stored *storedObjects) {
	changed := 0
	for i := range stored.management {
		obj := &stored.management[i]
		if obj.GetKind() != "Secret" || !strings.Contains(obj.GetName(), "userdata") {
			continue
		}
		encoded, found, err := unstructured.NestedString(obj.Object, "data", "userdata")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue(), "the Secret %s has no userdata", obj.GetName())
		data, err := base64.StdEncoding.DecodeString(encoded)
		Expect(err).NotTo(HaveOccurred())
		data = append(data, []byte("\n"+earlierSetup+"\n")...)
		Expect(unstructured.SetNestedField(obj.Object, base64.StdEncoding.EncodeToString(data), "data", "userdata")).
			To(Succeed())
		changed++
	}
	Expect(changed).NotTo(BeZero())
}

// userDataSecretName returns the name of the Secret of the cloud-init data of a member or a node.
func userDataSecretName(kind, name string) string {
	if kind == "EtcdNode" {
		return "userdata-" + name
	}
	return name + "-userdata"
}

// userData returns the cloud-init data of a member or a node of a namespace, by "<kind>/<name>".
func userData(ctx context.Context, namespace string) (map[string]string, error) {
	data := map[string]string{}
	for _, kind := range []string{"EtcdNode", "WorkerNode"} {
		items, err := listOf(ctx, namespace, kind)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			var secret corev1.Secret
			key := types.NamespacedName{Namespace: namespace, Name: userDataSecretName(kind, item.GetName())}
			if err := harness.K8sClient.Get(ctx, key, &secret); err != nil {
				if apierrors.IsNotFound(err) {
					// A member or a node that is being created may not have its Secret yet.
					continue
				}
				return nil, err
			}
			data[kind+"/"+item.GetName()] = string(secret.Data["userdata"])
		}
	}
	return data, nil
}

// vmSpecs returns the specs of the virtual machines of a namespace, by name.
func vmSpecs(ctx context.Context, namespace string) map[string]kubevirtv1.VirtualMachineInstanceSpec {
	var vmis kubevirtv1.VirtualMachineInstanceList
	ExpectWithOffset(1, harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))).To(Succeed())
	specs := map[string]kubevirtv1.VirtualMachineInstanceSpec{}
	for _, vmi := range vmis.Items {
		specs[vmi.Name] = vmi.Spec
	}
	return specs
}

// expectSetUpByThisCheckout expects every member and node of a namespace that is not one of the stored ones to have
// cloud-init data of this checkout, and returns how many there are.
func expectSetUpByThisCheckout(ctx context.Context, namespace string, stored map[string]string) int {
	current, err := userData(ctx, namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	created := 0
	for key, data := range current {
		if _, ok := stored[key]; ok {
			continue
		}
		ExpectWithOffset(1, data).NotTo(ContainSubstring(earlierSetup), "%s got the cloud-init data of the stored "+
			"machines", key)
		ExpectWithOffset(1, data).To(HavePrefix("#cloud-config"), "%s has no cloud-init data", key)
		created++
	}
	return created
}

// expectStoredKept expects the cloud-init data and the virtual machines of the stored members and nodes that still
// exist to be as they were stored, and no setup script to have run on a stored member.
func expectStoredKept(ctx context.Context, namespace string, m *harness.MemberModel, stored map[string]string,
	storedSpecs map[string]kubevirtv1.VirtualMachineInstanceSpec) {
	current, err := userData(ctx, namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	specs := vmSpecs(ctx, namespace)
	for key, data := range stored {
		if now, ok := current[key]; ok {
			ExpectWithOffset(1, now).To(Equal(data), "the cloud-init data of %s changed", key)
		}
		_, name, _ := strings.Cut(key, "/")
		if spec, ok := specs[name]; ok {
			ExpectWithOffset(1, spec).To(Equal(storedSpecs[name]), "the virtual machine of %s changed", key)
		}
		if strings.HasPrefix(key, "EtcdNode/") {
			ExpectWithOffset(1, m.SetupsOf(name)).To(BeEmpty(), "%s was set up again", key)
		}
	}
}

// storedSetup reads the cloud-init data and the virtual machines of the stored members and nodes of a namespace, and
// checks that they carry earlierSetup.
func storedSetup(ctx context.Context, namespace string) (map[string]string, map[string]kubevirtv1.VirtualMachineInstanceSpec) {
	stored, err := userData(ctx, namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, stored).To(HaveLen(2), "one member and one node")
	for key, data := range stored {
		ExpectWithOffset(1, data).To(ContainSubstring(earlierSetup), key)
	}
	return stored, vmSpecs(ctx, namespace)
}

var _ = Describe("Machines that the previous release set up", Serial, func() {
	const namespace = layersNone
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("[UPG-016] are scaled and replaced when lost as they were set up, and the machines that this checkout adds "+
		"meanwhile are set up as it sets machines up", func() {
		m := upgradeFrom(ctx, namespace, withEarlierSetup)
		stored, storedSpecs := storedSetup(ctx, namespace)
		harness.StartManager()
		Eventually(conditionsObserved(ctx, namespace), settleWithin, harness.Interval).Should(Succeed())

		By("scaling etcd from one member to two, and the node pool from one node to two")
		var e kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "etcd"}, &e)).To(Succeed())
		harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = ptr.To[int32](2) })
		pool := &kubernetesimalv1alpha1.NodePool{}
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "workers"}, pool)).
			To(Succeed())
		harness.Change(ctx, harness.K8sClient, pool, func() { pool.Spec.Replicas = ptr.To[int32](2) })
		m.Drive(harness.AnyMember, func() error {
			if members, learners := m.Members(), m.Learners(); len(members) != 2 || len(learners) > 0 {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nil
		})
		twoNodes := func() error {
			nodes, err := nptest.MachineNames(ctx, pool)()
			if err != nil {
				return err
			}
			if len(nodes) != 2 {
				return fmt.Errorf("the nodes are %v", nodes)
			}
			return conditionsObserved(ctx, namespace)()
		}
		driveNodes(ctx, namespace, twoNodes)
		expectStoredKept(ctx, namespace, m, stored, storedSpecs)
		Expect(expectSetUpByThisCheckout(ctx, namespace, stored)).To(Equal(2), "a member and a node were added")

		By("losing the virtual machine of the stored node")
		var lost string
		for key := range stored {
			if name, ok := strings.CutPrefix(key, "WorkerNode/"); ok {
				lost = name
			}
		}
		Expect(harness.K8sClient.Delete(ctx, &kubevirtv1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: lost},
		})).To(Succeed())
		driveNodes(ctx, namespace, func() error {
			if exists, err := nptest.WorkerNodeExists(ctx, namespace, lost)(); err != nil {
				return err
			} else if exists {
				return fmt.Errorf("the node %s whose virtual machine is lost is still there", lost)
			}
			return twoNodes()
		})
		expectStoredKept(ctx, namespace, m, stored, storedSpecs)
		Expect(expectSetUpByThisCheckout(ctx, namespace, stored)).To(Equal(3),
			"the node that replaced the lost one is not set up as this checkout sets nodes up")
	})

	It("[UPG-016] are deleted as they were set up", func() {
		m := upgradeFrom(ctx, namespace, withEarlierSetup)
		stored, storedSpecs := storedSetup(ctx, namespace)
		harness.StartManager()
		Eventually(conditionsObserved(ctx, namespace), settleWithin, harness.Interval).Should(Succeed())

		By("deleting the node pool, the control plane, and etcd")
		commands := len(harness.Machines.Calls())
		for _, obj := range []client.Object{
			&kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"}},
			&kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cp"}},
			&kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"}},
		} {
			Expect(harness.K8sClient.Delete(ctx, obj)).To(Succeed())
		}
		Eventually(func(g Gomega) {
			expectStoredKept(ctx, namespace, m, stored, storedSpecs)
			// envtest runs no garbage collector, so the sets that the deleted Deployment objects own stay.
			for _, kind := range append(append([]string(nil), publicKinds...), "EtcdNode", "WorkerNode") {
				items, err := listOf(ctx, namespace, kind)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(items).To(BeEmpty(), "%s objects are left", kind)
			}
			g.Expect(vmSpecs(ctx, namespace)).To(BeEmpty(), "virtual machines are left")
		}, settleWithin, harness.Interval).Should(Succeed())
		Expect(commandsSince(commands)).To(BeEmpty(), "the operator ran commands in the machines that it deleted")
	})

	It("[UPG-016] are all replaced by machines that this checkout sets up once a change of the boot images of etcd "+
		"and of the node pool has completed", func() {
		m := upgradeFrom(ctx, namespace, withEarlierSetup)
		stored, _ := storedSetup(ctx, namespace)
		before, err := machinesOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		harness.StartManager()
		Eventually(conditionsObserved(ctx, namespace), settleWithin, harness.Interval).Should(Succeed())

		By("changing the boot image of etcd (ETCD-060) and of the node pool")
		var e kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "etcd"}, &e)).To(Succeed())
		harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) {
			e.Spec.BootImage = ptr.To(kubernetesimalv1alpha1.BootImage{
				ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: generate.NewEtcdImage},
			})
		})
		pool := &kubernetesimalv1alpha1.NodePool{}
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "workers"}, pool)).
			To(Succeed())
		harness.Change(ctx, harness.K8sClient, pool, func() {
			pool.Spec.BootImage = kubernetesimalv1alpha1.BootImage{
				ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: generate.NewNodeImage},
			}
		})
		replaced := func() error {
			current, err := userData(ctx, namespace)
			if err != nil {
				return err
			}
			for key := range stored {
				if _, ok := current[key]; ok {
					return fmt.Errorf("%s is still there", key)
				}
			}
			if len(current) != 2 {
				return fmt.Errorf("the members and nodes are %v", slices.Sorted(maps.Keys(current)))
			}
			return conditionsObserved(ctx, namespace)()
		}
		m.Drive(harness.AnyMember, func() error {
			members, learners := m.Members(), m.Learners()
			if len(members) != 1 || len(learners) > 0 || stored["EtcdNode/"+members[0]] != "" {
				return fmt.Errorf("the members are %v, and the learners %v", members, learners)
			}
			return nil
		})
		driveNodes(ctx, namespace, replaced)

		Expect(expectSetUpByThisCheckout(ctx, namespace, stored)).To(Equal(2))
		for _, member := range m.Members() {
			Expect(m.SetupsOf(member)).NotTo(BeEmpty(), "%s was not set up", member)
		}
		after, err := machinesOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Sets).To(HaveLen(len(before.Sets)+2), "one new set of members and one of nodes")
		sources, err := harness.BootSources(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		for name, source := range sources {
			Expect(source.String()).To(Or(ContainSubstring(generate.NewEtcdImage), ContainSubstring(generate.NewNodeImage)),
				"the virtual machine %s does not boot from the new image", name)
		}
	})
})
