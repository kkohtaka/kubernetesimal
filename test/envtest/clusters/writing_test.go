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

package clusters

import (
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim no requirement. They show what the API server does with the writes that the Cluster controller
// relies on, which "Not verified" and "Writing a child" of docs/specs/cluster/plan.md list for this step: a child that
// the operator created with a Create under the field manager of the Cluster controller, and then applies under the
// same field manager, as the controller of later steps does to carry a change or to put back a direct change; and an
// apply that carries the UID of another object.

// controlPlaneOfTheTable returns the apply configuration of the fields of the table of CLUSTER-021 of the ControlPlane
// object of a Cluster object, which never contains spec.controlPlaneEndpoint.
func controlPlaneOfTheTable(cluster *kubernetesimalv1alpha1.Cluster, replicas int32) *ac.ControlPlaneApplyConfiguration {
	return ac.ControlPlane(cluster.Name, cluster.Namespace).WithSpec(ac.ControlPlaneSpec().
		WithVersion(cluster.Spec.Version).
		WithReplicas(replicas).
		WithEtcdRef(ac.LocalEtcdReference().WithName(cluster.Name)).
		WithNetwork(ac.ControlPlaneNetworkSpec().
			WithServiceCIDR(cluster.Spec.Network.ServiceCIDR).
			WithPodCIDR(cluster.Spec.Network.PodCIDR).
			// Until #677 gives a Cluster its network plugin, the operator writes None (see children.go).
			WithPlugin(kubernetesimalv1alpha1.NetworkPluginNone)))
}

// controlPlaneWithoutReplicas returns the apply configuration of the fields of the table of CLUSTER-021 of the
// ControlPlane object of a Cluster object, without spec.replicas.
func controlPlaneWithoutReplicas(cluster *kubernetesimalv1alpha1.Cluster) *ac.ControlPlaneApplyConfiguration {
	return ac.ControlPlane(cluster.Name, cluster.Namespace).WithSpec(ac.ControlPlaneSpec().
		WithVersion(cluster.Spec.Version).
		WithEtcdRef(ac.LocalEtcdReference().WithName(cluster.Name)).
		WithNetwork(ac.ControlPlaneNetworkSpec().
			WithServiceCIDR(cluster.Spec.Network.ServiceCIDR).
			WithPodCIDR(cluster.Spec.Network.PodCIDR).
			// Until #677 gives a Cluster its network plugin, the operator writes None (see children.go).
			WithPlugin(kubernetesimalv1alpha1.NetworkPluginNone)))
}

// managedReplicas returns the field managers, as "manager/operation", whose entry owns spec.replicas of an object.
func managedReplicas(obj client.Object) []string {
	var managers []string
	for _, entry := range obj.GetManagedFields() {
		if entry.FieldsV1 != nil && strings.Contains(entry.FieldsV1.GetRawString(), `"f:replicas"`) {
			managers = append(managers, entry.Manager+"/"+string(entry.Operation))
		}
	}
	return managers
}

// managersOf returns the field managers of an object with the operation of each, as "manager/operation".
func managersOf(obj client.Object) []string {
	var managers []string
	for _, entry := range obj.GetManagedFields() {
		managers = append(managers, entry.Manager+"/"+string(entry.Operation))
	}
	return managers
}

var _ = Describe("A child that the operator created", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("is applied again under the field manager that created it without a conflict, and keeps "+
		"spec.controlPlaneEndpoint", func() {
		cluster := newCluster(ctx, namespace, "applied", withPools())
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		// The Cluster controller puts back a ControlPlane object that differs from its Cluster object, with applies
		// under the same field manager as the applies of this test. Its writes of the ControlPlane objects of the
		// namespace fail during the test, so that only the test applies.
		harness.Writes.Fail(namespace, "ControlPlane")
		DeferCleanup(harness.Writes.Reset)

		var created kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &created)).To(Succeed())
		endpoint := *created.Spec.ControlPlaneEndpoint
		Expect(managersOf(&created)).To(ContainElement(clusterFieldManager+"/Update"),
			"the Create is recorded under the field manager of the Cluster controller")

		By("applying the same values, forcing ownership: no conflict, and no change")
		Expect(harness.K8sClient.Apply(ctx, controlPlaneOfTheTable(cluster, 1).WithUID(created.UID),
			client.FieldOwner(clusterFieldManager), client.ForceOwnership)).To(Succeed())
		var applied kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &applied)).To(Succeed())
		Expect(applied.Generation).To(Equal(created.Generation))
		Expect(applied.Spec.ControlPlaneEndpoint).To(HaveValue(Equal(endpoint)))
		Expect(managersOf(&applied)).To(ContainElements(clusterFieldManager+"/Update", clusterFieldManager+"/Apply"))

		By("applying the same values without forcing ownership: no conflict either")
		Expect(harness.K8sClient.Apply(ctx, controlPlaneOfTheTable(cluster, 1),
			client.FieldOwner(clusterFieldManager))).To(Succeed())

		By("applying without a field that the Create set and no apply has changed: the field stays, because the " +
			"entry of the Create still owns it")
		Expect(harness.K8sClient.Apply(ctx, controlPlaneWithoutReplicas(cluster),
			client.FieldOwner(clusterFieldManager), client.ForceOwnership)).To(Succeed())
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &applied)).To(Succeed())
		Expect(applied.Spec.Replicas).To(HaveValue(BeEquivalentTo(1)))
		Expect(managedReplicas(&applied)).To(ConsistOf(clusterFieldManager + "/Update"))

		By("applying a changed value: the field changes, the apply takes it from the entry of the Create, and " +
			"spec.controlPlaneEndpoint stays")
		Expect(harness.K8sClient.Apply(ctx, controlPlaneOfTheTable(cluster, 2).WithUID(created.UID),
			client.FieldOwner(clusterFieldManager), client.ForceOwnership)).To(Succeed())
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &applied)).To(Succeed())
		Expect(applied.Spec.Replicas).To(HaveValue(BeEquivalentTo(2)))
		Expect(applied.Spec.ControlPlaneEndpoint).To(HaveValue(Equal(endpoint)))
		Expect(managedReplicas(&applied)).To(ConsistOf(clusterFieldManager + "/Apply"))

		By("applying without the field after an apply has changed it: the field is removed, and the schema " +
			"gives it its default again")
		Expect(harness.K8sClient.Apply(ctx, controlPlaneWithoutReplicas(cluster),
			client.FieldOwner(clusterFieldManager), client.ForceOwnership)).To(Succeed())
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &applied)).To(Succeed())
		Expect(applied.Spec.Replicas).To(HaveValue(BeEquivalentTo(1)))
		Expect(managedReplicas(&applied)).To(BeEmpty())
		Expect(applied.Spec.ControlPlaneEndpoint).To(HaveValue(Equal(endpoint)))
	})

	It("is not written by an apply that carries the UID of another object", func() {
		cluster := newCluster(ctx, namespace, "uid", withPools())
		waitForChildren(ctx, cluster)

		var before kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &before)).To(Succeed())

		err := harness.K8sClient.Apply(ctx,
			controlPlaneOfTheTable(cluster, 3).WithUID(types.UID("00000000-0000-0000-0000-000000000000")),
			client.FieldOwner(clusterFieldManager), client.ForceOwnership)
		// The API server refuses it as invalid, because metadata.uid cannot be changed, and not as a conflict.
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "the apply was not refused as invalid: %v", err)
		Expect(err).To(MatchError(ContainSubstring("metadata.uid")))

		var after kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &after)).To(Succeed())
		Expect(after.Spec.Replicas).To(Equal(before.Spec.Replicas))
		Expect(after.Generation).To(Equal(before.Generation))
	})
})
