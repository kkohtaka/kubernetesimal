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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests cover two findings of https://github.com/kkohtaka/kubernetesimal/issues/301 about the rollout
// controllers, which work on the internal kinds EtcdNodeDeployment and EtcdNodeSet. The specification says nothing
// about either, so the tests claim no requirement.

// templateHashLabel is the label by which the rollout tells the EtcdNodeSets of one EtcdNodeDeployment apart. Its value
// is the hash of the template of the set, and the name of the set is the name of the deployment, a dash, and the hash.
const templateHashLabel = "etcd-node-template-hash"

// listEtcdNodeSets returns the names of the EtcdNodeSet objects of a namespace.
func listEtcdNodeSets(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var sets kubernetesimalv1alpha1.EtcdNodeSetList
		if err := harness.K8sClient.List(ctx, &sets, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range sets.Items {
			names = append(names, sets.Items[i].Name)
		}
		return names, nil
	}
}

// etcdNodeSetOf returns the EtcdNodeSet that an EtcdNodeDeployment controls, once there is exactly one.
func etcdNodeSetOf(
	ctx context.Context,
	deployment *kubernetesimalv1alpha1.EtcdNodeDeployment,
) func() (*kubernetesimalv1alpha1.EtcdNodeSet, error) {
	return func() (*kubernetesimalv1alpha1.EtcdNodeSet, error) {
		var current kubernetesimalv1alpha1.EtcdNodeDeployment
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(deployment), &current); err != nil {
			return nil, err
		}
		var sets kubernetesimalv1alpha1.EtcdNodeSetList
		if err := harness.K8sClient.List(ctx, &sets, client.InNamespace(deployment.Namespace)); err != nil {
			return nil, err
		}
		var owned []*kubernetesimalv1alpha1.EtcdNodeSet
		for i := range sets.Items {
			if ref := metav1.GetControllerOf(&sets.Items[i]); ref != nil && ref.UID == current.UID {
				owned = append(owned, &sets.Items[i])
			}
		}
		if len(owned) != 1 {
			return nil, fmt.Errorf("the EtcdNodeDeployment controls %d EtcdNodeSets", len(owned))
		}
		return owned[0], nil
	}
}

// nodeTemplate returns a template of EtcdNodes of an etcd version. Its references name nothing that exists, which
// does not matter while no EtcdNode is created from it.
func nodeTemplate(version string) kubernetesimalv1alpha1.EtcdNodeTemplateSpec {
	ref := corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "missing"}, Key: "missing"}
	return kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "rollout-test"}},
		Spec: kubernetesimalv1alpha1.EtcdNodeSpec{
			Version:                       version,
			ImagePersistentVolumeClaimRef: corev1.LocalObjectReference{Name: harness.BootImage},
			CACertificateRef:              ref,
			CAPrivateKeyRef:               ref,
			ClientCertificateRef:          ref,
			ClientPrivateKeyRef:           ref,
			SSHPrivateKeyRef:              ref,
			SSHPublicKeyRef:               ref,
			ServiceRef:                    corev1.LocalObjectReference{Name: "missing"},
		},
	}
}

// newEtcdNodeDeployment creates an EtcdNodeDeployment without replicas, so that no EtcdNode is created from it.
func newEtcdNodeDeployment(
	ctx context.Context,
	namespace, name string,
	template kubernetesimalv1alpha1.EtcdNodeTemplateSpec,
) *kubernetesimalv1alpha1.EtcdNodeDeployment {
	deployment := kubernetesimalv1alpha1.EtcdNodeDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: kubernetesimalv1alpha1.EtcdNodeDeploymentSpec{
			Replicas: ptr.To[int32](0),
			Selector: metav1.SetAsLabelSelector(template.Labels),
			Template: template,
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, &deployment)).To(Succeed())
	return &deployment
}

var _ = Describe("The rollout of the members of an etcd cluster", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("removes the EtcdNodeSets of replaced members, and keeps only the latest of them", func() {
		namespace := harness.NewNamespace(ctx)
		e, m := harness.NewEtcdWithModel(ctx, namespace)

		// The first member is replaced right after the cluster becomes ready for the first time, which leaves the
		// EtcdNodeSet of the first member behind. Two changes of the version leave two more.
		Eventually(m.Members, harness.Timeout, harness.Interval).Should(HaveLen(1))
		first := m.Members()[0]
		m.Drive(harness.AnyMember, harness.HasLeft(m, first, harness.SettledAt(ctx, m, e, 1, "3.5.1")))
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.6"))
		Eventually(listEtcdNodeSets(ctx, namespace), harness.Timeout, harness.Interval).Should(HaveLen(2))
		previous, err := listEtcdNodeSets(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.7"))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.7"))

		// The set of the current members stays, and so does the set of the members before them. Older ones go.
		Eventually(listEtcdNodeSets(ctx, namespace), harness.Timeout, harness.Interval).Should(HaveLen(2))
		Consistently(listEtcdNodeSets(ctx, namespace), harness.Settle, harness.Interval).Should(HaveLen(2))
		sets, err := listEtcdNodeSets(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		Expect(sets).To(ContainElement(BeElementOf(previous)))
		Expect(sets).NotTo(ConsistOf(previous))
	})

	It("creates the EtcdNodeSet of a deployment after the name that it would take collides with another set", func() {
		template := nodeTemplate("3.5.1")

		// The hash of a template does not depend on the deployment, so a deployment in another namespace shows the
		// name that the set of the template takes.
		probe := newEtcdNodeDeployment(ctx, harness.NewNamespace(ctx), "collide", template)
		Eventually(etcdNodeSetOf(ctx, probe), harness.Timeout, harness.Interval).Should(Not(BeNil()))
		probeSet, err := etcdNodeSetOf(ctx, probe)()
		Expect(err).NotTo(HaveOccurred())
		hash := probeSet.Labels[templateHashLabel]
		Expect(hash).NotTo(BeEmpty())
		Expect(probeSet.Name).To(Equal("collide-" + hash))

		// An EtcdNodeSet of another template already has that name. The rollout counts a collision, and has to try
		// again with another name without anything else changing.
		namespace := harness.NewNamespace(ctx)
		other := nodeTemplate("3.5.6")
		collider := kubernetesimalv1alpha1.EtcdNodeSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "collide-" + hash},
			Spec: kubernetesimalv1alpha1.EtcdNodeSetSpec{
				Replicas: ptr.To[int32](0),
				Selector: metav1.SetAsLabelSelector(other.Labels),
				Template: other,
			},
		}
		Expect(harness.K8sClient.Create(ctx, &collider)).To(Succeed())

		deployment := newEtcdNodeDeployment(ctx, namespace, "collide", template)

		Eventually(etcdNodeSetOf(ctx, deployment), harness.Timeout, harness.Interval).Should(SatisfyAll(
			HaveField("Name", Not(Equal(collider.Name))),
			HaveField("Spec.Template.Spec", Equal(template.Spec)),
		))
		var current kubernetesimalv1alpha1.EtcdNodeDeployment
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(deployment), &current)).To(Succeed())
		Expect(current.Status.CollisionCount).To(HaveValue(BeNumerically(">=", 1)))
	})
})
