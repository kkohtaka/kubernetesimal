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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim requirements of docs/specs/upgrade/spec.md for the objects that the previous release stored
// (UPG-002, UPG-003, UPG-012, UPG-013, UPG-015). They are the "Stored objects" of the plan: the operator of this
// checkout starts over what the operator of the previous release left, and must keep the sets, the members, the nodes,
// and the virtual machines.

const (
	// keptFor is how long a test watches that the operator of this checkout keeps what the previous release left.
	// The operator reconciles every object as soon as it starts, and a set of another template is created within
	// seconds.
	keptFor = 20 * time.Second
	// settleWithin is how long the operator of this checkout has to report on every object.
	settleWithin = 2 * time.Minute
)

var _ = Describe("An upgrade from the objects that the previous release stored", Serial, func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	for _, scenario := range scenarios {
		It("[UPG-002] [UPG-003] [UPG-012] [UPG-015] keeps every set, member, node, and virtual machine, and every "+
			"spec, of the scenario "+scenario, func() {
			upgradeFrom(ctx, scenario)

			before, err := machinesOf(ctx, scenario)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.Sets).NotTo(BeEmpty())
			specs, err := specsOf(ctx, scenario)()
			Expect(err).NotTo(HaveOccurred())

			By("reading every stored object of the operator's kinds, and updating it without a change (UPG-002)")
			updateUnchanged(ctx, scenario)
			Expect(specsOf(ctx, scenario)()).To(Equal(specs), "an update without a change changed a generation")

			By("starting the operator of this checkout")
			commands := len(harness.Machines.Calls())
			harness.StartManager()

			Consistently(machinesOf(ctx, scenario), keptFor, harness.Interval).Should(Equal(before))
			Eventually(conditionsObserved(ctx, scenario), settleWithin, harness.Interval).Should(Succeed())
			Expect(machinesOf(ctx, scenario)()).To(Equal(before))
			Expect(specsOf(ctx, scenario)()).To(Equal(specs))
			Expect(commandsSince(commands)).To(BeEmpty(), "the operator ran commands in the machines")
		})
	}

	It("[UPG-013] [UPG-012] uses a stored set whose name and hash are not the ones that this checkout computes",
		func() {
			upgradeFrom(ctx, clusterAll, renameSets("upg013"))

			before, err := machinesOf(ctx, clusterAll)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before.Sets).To(HaveLen(3), "one set of members and one set for each of the two pools")
			for name := range before.Sets {
				Expect(name).To(HaveSuffix("-upg013"))
			}

			harness.StartManager()
			Consistently(machinesOf(ctx, clusterAll), keptFor, harness.Interval).Should(Equal(before))
			Eventually(conditionsObserved(ctx, clusterAll), settleWithin, harness.Interval).Should(Succeed())
			Expect(machinesOf(ctx, clusterAll)()).To(Equal(before))
		})
})

// updateUnchanged reads every object of the kinds of the operator in a namespace with the types of this checkout,
// and updates it without a change.
func updateUnchanged(ctx context.Context, namespace string) {
	for _, kind := range append(append([]string(nil), publicKinds...), internalKinds...) {
		items, err := listOf(ctx, namespace, kind)
		Expect(err).NotTo(HaveOccurred())
		for _, item := range items {
			obj, err := harness.K8sClient.Scheme().New(kubernetesimalv1alpha1.GroupVersion.WithKind(kind))
			Expect(err).NotTo(HaveOccurred())
			typed := obj.(client.Object)
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&item), typed)).To(Succeed(),
				"%s %s", kind, item.GetName())
			Expect(harness.K8sClient.Update(ctx, typed)).To(Succeed(), "%s %s", kind, item.GetName())
		}
	}
}

// renameSets returns a change of the stored objects that gives every EtcdNodeSet and WorkerNodeSet another name and
// another template hash, as an earlier release that computed another hash for the same template would have stored
// them: the suffix of the name and the value of the hash label of the set, of its selector and template, and of its
// members or nodes.
func renameSets(hash string) func(*storedObjects) {
	return func(stored *storedObjects) {
		labels := map[string]string{
			"EtcdNodeSet":   "etcd-node-template-hash",
			"WorkerNodeSet": "worker-node-template-hash",
		}
		renamed := map[string]string{}
		for i := range stored.management {
			obj := &stored.management[i]
			label, ok := labels[obj.GetKind()]
			if !ok {
				continue
			}
			old := obj.GetLabels()[label]
			Expect(old).NotTo(BeEmpty(), "%s %s has no label %s", obj.GetKind(), obj.GetName(), label)
			Expect(obj.GetName()).To(HaveSuffix("-"+old), "the name of %s %s", obj.GetKind(), obj.GetName())
			name := strings.TrimSuffix(obj.GetName(), old) + hash
			renamed[obj.GetKind()+"/"+obj.GetName()] = name
			obj.SetName(name)
			for _, path := range [][]string{
				{"metadata", "labels"},
				{"spec", "selector", "matchLabels"},
				{"spec", "template", "metadata", "labels"},
			} {
				if _, found, _ := unstructured.NestedString(obj.Object, append(path, label)...); found {
					Expect(unstructured.SetNestedField(obj.Object, hash, append(path, label)...)).To(Succeed())
				}
			}
		}
		for i := range stored.management {
			obj := &stored.management[i]
			owners := obj.GetOwnerReferences()
			for j := range owners {
				name, ok := renamed[owners[j].Kind+"/"+owners[j].Name]
				if !ok {
					continue
				}
				owners[j].Name = name
				l := obj.GetLabels()
				for _, label := range labels {
					if _, ok := l[label]; ok {
						l[label] = hash
					}
				}
				obj.SetLabels(l)
			}
			obj.SetOwnerReferences(owners)
		}
	}
}
