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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This test claims CLUSTER-178 of docs/specs/cluster/spec.md for the Cluster objects that the previous release stored:
// the release before had no CLUSTER-170 to CLUSTER-177, refused every change of spec.version of a Cluster object, and
// gave it no condition KubernetesVersionUpToDate.

// clusterVersion is what CLUSTER-178 keeps of a Cluster object: spec.version, status.version, and whether it has the
// condition KubernetesVersionUpToDate.
type clusterVersion struct {
	SpecVersion               string
	Version                   string
	KubernetesVersionUpToDate bool
}

// clusterVersions returns a function that reads what CLUSTER-178 keeps of every Cluster object of a namespace, by
// name.
func clusterVersions(ctx context.Context, namespace string) func() (map[string]clusterVersion, error) {
	return func() (map[string]clusterVersion, error) {
		var clusters kubernetesimalv1alpha1.ClusterList
		if err := harness.K8sClient.List(ctx, &clusters, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		versions := map[string]clusterVersion{}
		for _, c := range clusters.Items {
			v := clusterVersion{SpecVersion: c.Spec.Version}
			if c.Status.Version != nil {
				v.Version = *c.Status.Version
			}
			v.KubernetesVersionUpToDate = meta.FindStatusCondition(c.Status.Conditions,
				"KubernetesVersionUpToDate") != nil
			versions[c.Name] = v
		}
		return versions, nil
	}
}

// childrenState returns a function that reads what shows that a child of a cluster was changed: the generation of
// every Etcd, ControlPlane, and NodePool object of a namespace, and the UID of every virtual machine.
func childrenState(ctx context.Context, namespace string) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		state := map[string]string{}
		var etcds kubernetesimalv1alpha1.EtcdList
		if err := harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for _, o := range etcds.Items {
			state["Etcd "+o.Name] = fmt.Sprint(o.Generation)
		}
		var cps kubernetesimalv1alpha1.ControlPlaneList
		if err := harness.K8sClient.List(ctx, &cps, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for _, o := range cps.Items {
			state["ControlPlane "+o.Name] = fmt.Sprint(o.Generation)
		}
		var pools kubernetesimalv1alpha1.NodePoolList
		if err := harness.K8sClient.List(ctx, &pools, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for _, o := range pools.Items {
			state["NodePool "+o.Name] = fmt.Sprint(o.Generation)
		}
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for _, o := range vmis.Items {
			state["VirtualMachineInstance "+o.Name] = string(o.UID)
		}
		return state, nil
	}
}

var _ = Describe("The Kubernetes version of a Cluster object after an upgrade from the objects that the previous "+
	"release stored", Serial, func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	for _, scenario := range []string{clusterNone, clusterAll} {
		It("[CLUSTER-178] keeps the Cluster objects and their children, has the condition KubernetesVersionUpToDate "+
			"within one minute, accepts an update that leaves spec.version, and judges a change of spec.version by "+
			"CLUSTER-170 to CLUSTER-173, of the scenario "+scenario, func() {
			upgradeFrom(ctx, scenario)

			before, err := clusterVersions(ctx, scenario)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before).To(HaveLen(1))
			for name, v := range before {
				Expect(v.Version).NotTo(BeEmpty(), "the release before stored no status.version for %s", name)
				Expect(v.KubernetesVersionUpToDate).To(BeFalse(),
					"the release before stored KubernetesVersionUpToDate for %s", name)
			}
			kept := childrenState(ctx, scenario)
			childrenBefore, err := kept()
			Expect(err).NotTo(HaveOccurred())

			By("starting the operator of this checkout")
			harness.StartManager()
			want := map[string]clusterVersion{}
			for name, v := range before {
				v.KubernetesVersionUpToDate = true
				want[name] = v
			}
			Eventually(clusterVersions(ctx, scenario), versionReportedWithin, harness.Interval).Should(Equal(want))
			Consistently(kept, keptFor, harness.Interval).Should(Equal(childrenBefore))
			Expect(clusterVersions(ctx, scenario)()).To(Equal(want))

			By("updating each Cluster object without a change of spec.version")
			var clusters kubernetesimalv1alpha1.ClusterList
			Expect(harness.K8sClient.List(ctx, &clusters, client.InNamespace(scenario))).To(Succeed())
			for i := range clusters.Items {
				c := &clusters.Items[i]
				harness.Change(ctx, harness.K8sClient, c, func() {
					labels := c.GetLabels()
					if labels == nil {
						labels = map[string]string{}
					}
					labels["example.com/updated"] = "true"
					c.SetLabels(labels)
				})
			}
			Consistently(kept, keptFor, harness.Interval).Should(Equal(childrenBefore))
			Expect(clusterVersions(ctx, scenario)()).To(Equal(want))

			By("changing spec.version of each Cluster object in a dry run, against its status.version")
			Expect(harness.K8sClient.List(ctx, &clusters, client.InNamespace(scenario))).To(Succeed())
			for i := range clusters.Items {
				c := &clusters.Items[i]
				major, minor := majorMinor(*c.Status.Version)
				for _, change := range []struct {
					version string
					refused string
				}{
					{version: fmt.Sprintf("v%d.%d.0", major, minor-1), refused: "lowers the minor version"},
					{version: fmt.Sprintf("v%d.%d.0", major, minor+2), refused: "skips a minor version"},
					{version: fmt.Sprintf("v%d.%d.0", major+1, minor), refused: "lowers the minor version"},
					{version: fmt.Sprintf("v%d.%d.0", major, minor+1)},
					{version: fmt.Sprintf("v%d.%d.99", major, minor)},
				} {
					changed := c.DeepCopy()
					changed.Spec.Version = change.version
					err := harness.K8sClient.Update(ctx, changed, client.DryRunAll)
					if change.refused == "" {
						Expect(err).NotTo(HaveOccurred(), "changing %s from %s to %s, at %s", c.Name,
							c.Spec.Version, change.version, *c.Status.Version)
						continue
					}
					Expect(apierrors.IsInvalid(err)).To(BeTrue(), "changing %s from %s to %s, at %s: %v",
						c.Name, c.Spec.Version, change.version, *c.Status.Version, err)
					Expect(err.Error()).To(ContainSubstring("spec.version"))
					Expect(err.Error()).To(ContainSubstring(change.refused))
					Expect(err.Error()).To(ContainSubstring("the control plane is at " + *c.Status.Version))
				}
				var stored kubernetesimalv1alpha1.Cluster
				Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: scenario, Name: c.Name},
					&stored)).To(Succeed())
				Expect(stored.Spec.Version).To(Equal(before[c.Name].SpecVersion))
			}
			Expect(kept()).To(Equal(childrenBefore))
		})
	}
})
