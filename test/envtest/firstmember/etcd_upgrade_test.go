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

package firstmember

import (
	"context"
	"fmt"
	"maps"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnodedeployment"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-069 of docs/specs/etcd/spec.md: an upgrade from a version that replaced the first member of
// every cluster right after the cluster had become ready for the first time replaces no member of a cluster in which
// that replacement is over, and a cluster that is being created during the upgrade ends up with its members.
//
// The earlier version said in the template of the EtcdNodeDeployment whether a member is the first one: it wrote
// asFirstNode: true into the template until the cluster had become ready for the first time, and asFirstNode: false
// afterwards, and the internal kinds had no field for it outside the template. Each test builds a cluster with the
// operator, stops the operator as an upgrade does, rewrites the EtcdNodeDeployment, the EtcdNodeSets, and the owner
// of the first EtcdNode to what the earlier version left in one of the three states of the design in the plan, and
// starts the operator again.

const (
	// templateHashLabel is the label of an EtcdNodeSet and of its EtcdNodes whose value is the hash of the template.
	templateHashLabel = "etcd-node-template-hash"
	// earlierHash stands for the hash of the template with asFirstNode: true, under which the earlier version named
	// the EtcdNodeSet of the first member. The test cannot compute it, and its value does not matter: the operator
	// tells the sets apart by their templates, and computes a hash only for a set that it creates.
	earlierHash = "earlier"
	// upgradeObserved is how long a test watches a cluster after the upgrade to see that nothing is replaced. The
	// operator reconciles every object as soon as it starts.
	upgradeObserved = 45 * time.Second
)

// asEarlierVersionLeftIt removes the field asFirstNode outside the template from the specification of an
// EtcdNodeDeployment or an EtcdNodeSet, which the earlier version did not have.
func asEarlierVersionLeftIt(ctx context.Context, obj client.Object) {
	ExpectWithOffset(1, harness.K8sClient.Patch(ctx, obj,
		client.RawPatch(types.MergePatchType, []byte(`{"spec": {"asFirstNode": null}}`)))).To(Succeed())
}

// deploymentOf returns the EtcdNodeDeployment of an Etcd object.
func deploymentOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *kubernetesimalv1alpha1.EtcdNodeDeployment {
	var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &deployment)).To(Succeed())
	return &deployment
}

// onlySet returns the only EtcdNodeSet of a namespace.
func onlySet(ctx context.Context, namespace string) *kubernetesimalv1alpha1.EtcdNodeSet {
	sets, err := etcdNodeSets(ctx, namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, sets).To(HaveLen(1))
	return &sets[0]
}

// setRevision gives an EtcdNodeSet a revision and the replicas given, and removes asFirstNode outside its template.
func setRevision(ctx context.Context, set *kubernetesimalv1alpha1.EtcdNodeSet, revision string, replicas int32) {
	asEarlierVersionLeftIt(ctx, set)
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var current kubernetesimalv1alpha1.EtcdNodeSet
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(set), &current); err != nil {
			return err
		}
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations[etcdnodedeployment.RevisionAnnotation] = revision
		current.Spec.Replicas = ptr.To(replicas)
		return harness.K8sClient.Update(ctx, &current)
	})).To(Succeed())
}

// createEarlierFirstSet creates the EtcdNodeSet that the earlier version made for the first member of a cluster: the
// template of the deployment with asFirstNode: true, the replicas given, revision 1, owned by the deployment.
func createEarlierFirstSet(
	ctx context.Context,
	deployment *kubernetesimalv1alpha1.EtcdNodeDeployment,
	replicas int32,
) *kubernetesimalv1alpha1.EtcdNodeSet {
	template := deployment.Spec.Template.DeepCopy()
	template.Spec.AsFirstNode = true
	template.Labels = maps.Clone(template.Labels)
	template.Labels[templateHashLabel] = earlierHash
	set := &kubernetesimalv1alpha1.EtcdNodeSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   deployment.Namespace,
			Name:        deployment.Name + "-" + earlierHash,
			Labels:      template.Labels,
			Annotations: map[string]string{etcdnodedeployment.RevisionAnnotation: "1"},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(deployment,
				kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeDeployment"))},
		},
		Spec: kubernetesimalv1alpha1.EtcdNodeSetSpec{
			Replicas: ptr.To(replicas),
			Template: *template,
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, set)).To(Succeed())
	return set
}

// moveToSet makes an EtcdNodeSet the owner of the EtcdNode of a member, with its hash label.
func moveToSet(ctx context.Context, namespace, name string, set *kubernetesimalv1alpha1.EtcdNodeSet) {
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return err
		}
		node.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(set,
			kubernetesimalv1alpha1.GroupVersion.WithKind("EtcdNodeSet"))}
		node.Labels = maps.Clone(node.Labels)
		node.Labels[templateHashLabel] = set.Spec.Template.Labels[templateHashLabel]
		return harness.K8sClient.Update(ctx, node)
	})).To(Succeed())
}

// unmark sets asFirstNode of the EtcdNode of a member to false, as the earlier version had it for every member that
// replaced the first one.
func unmark(ctx context.Context, namespace, name string) {
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return err
		}
		node.Spec.AsFirstNode = false
		return harness.K8sClient.Update(ctx, node)
	})).To(Succeed())
}

// setsAndMachines returns the UIDs of the EtcdNodeSets and the VirtualMachineInstances of a namespace, by kind and
// name, and an error when one of them is being deleted.
func setsAndMachines(ctx context.Context, namespace string) (map[string]types.UID, error) {
	objects := map[string]types.UID{}
	sets, err := etcdNodeSets(ctx, namespace)
	if err != nil {
		return nil, err
	}
	for i := range sets {
		if !sets[i].DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("the EtcdNodeSet %s is being deleted", sets[i].Name)
		}
		objects["EtcdNodeSet/"+sets[i].Name] = sets[i].UID
	}
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range vmis.Items {
		if !vmis.Items[i].DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("the virtual machine %s is being deleted", vmis.Items[i].Name)
		}
		objects["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
	}
	return objects, nil
}

// removed returns the number of members that left the member list or whose virtual machines the operator deleted,
// whichever is larger.
func removed(m *harness.MemberModel) int {
	return max(len(m.LeftMembers()), len(m.DeletedMachines()))
}

var _ = Describe("Upgrading the operator from a version that replaced the first member", func() {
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

	It("[ETCD-069] replaces and removes no member, and creates no virtual machine again, in a cluster in which the "+
		"replacement of the first member is over", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		first := firstMember(m)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, version))
		members := m.Members()

		By("stopping the operator, and leaving the objects as the earlier version left them")
		harness.StopManager()
		upgraded := false
		DeferCleanup(func() {
			if !upgraded {
				harness.StartManager()
			}
		})
		deployment := deploymentOf(ctx, e)
		Expect(deployment.Spec.Template.Spec.AsFirstNode).To(BeFalse())
		asEarlierVersionLeftIt(ctx, deployment)
		setRevision(ctx, onlySet(ctx, namespace), "2", 3)
		// The EtcdNodeSet of the first member that was replaced, at zero replicas, which the revision history keeps.
		createEarlierFirstSet(ctx, deployment, 0)
		// Every member that is left replaced the first member, or was added after it.
		unmark(ctx, namespace, first)
		objects, err := setsAndMachines(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(objects).To(HaveLen(5))
		deletedBefore := m.DeletedMachines()
		created := &creations{}
		harness.Writes.AfterCreate(created.record(namespace))

		By("starting the new version")
		harness.StartManager()
		upgraded = true

		unchanged := func() error {
			if err := harness.SettledAt(ctx, m, e, 3, version)(); err != nil {
				return err
			}
			if current := m.Members(); fmt.Sprint(current) != fmt.Sprint(members) {
				return fmt.Errorf("the member list was %v and is %v", members, current)
			}
			current, err := setsAndMachines(ctx, namespace)
			if err != nil {
				return err
			}
			if fmt.Sprint(current) != fmt.Sprint(objects) {
				return fmt.Errorf("the EtcdNodeSets and virtual machines were %v and are %v", objects, current)
			}
			if machines, nodes := created.createdMachines(), created.createdNodes(); len(machines)+len(nodes) > 0 {
				return fmt.Errorf("the operator created the virtual machines %v and the EtcdNodes %v", machines, nodes)
			}
			if deleted := m.DeletedMachines(); len(deleted) != len(deletedBefore) {
				return fmt.Errorf("the operator deleted the virtual machines of %v", deleted)
			}
			return nil
		}
		Consistently(unchanged, upgradeObserved, harness.Interval).Should(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-069] ends up with the members of the specification, and starts no second cluster, when the cluster has "+
		"not become ready for the first time during the upgrade", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		// The first member is set up and does not become ready, so the cluster has not been ready.
		node, _ := harness.WaitForNode(ctx, namespace)
		first := node.Name
		Eventually(provisioned(ctx, namespace, first), harness.Timeout, harness.Interval).
			Should(Equal(metav1.ConditionTrue))
		status, err := harness.EtcdStatus(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(status.HasBecomeReady()).To(BeFalse())

		By("stopping the operator, and leaving the objects as the earlier version left them")
		harness.StopManager()
		upgraded := false
		DeferCleanup(func() {
			if !upgraded {
				harness.StartManager()
			}
		})
		deployment := deploymentOf(ctx, e)
		asEarlierVersionLeftIt(ctx, deployment)
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current := deploymentOf(ctx, e)
			current.Spec.Template.Spec.AsFirstNode = true
			current.Spec.Replicas = ptr.To[int32](1)
			return harness.K8sClient.Update(ctx, current)
		})).To(Succeed())
		deployment = deploymentOf(ctx, e)
		set := onlySet(ctx, namespace)
		earlier := createEarlierFirstSet(ctx, deployment, 1)
		moveToSet(ctx, namespace, first, earlier)
		Expect(harness.K8sClient.Delete(ctx, set)).To(Succeed())
		Eventually(func() ([]kubernetesimalv1alpha1.EtcdNodeSet, error) { return etcdNodeSets(ctx, namespace) },
			harness.Timeout, harness.Interval).Should(HaveLen(1))

		By("starting the new version")
		harness.StartManager()
		upgraded = true

		m.Drive(harness.AnyMember, func() error {
			if err := harness.SettledAt(ctx, m, e, 3, version)(); err != nil {
				return err
			}
			if _, err := harness.GetNodeOf(ctx, namespace, first); err == nil {
				return fmt.Errorf("the EtcdNode of the first member %s of the earlier version is still there", first)
			}
			return nil
		})
		Expect(removed(m)).To(BeNumerically("<=", 1))
		Expect(m.SecondClusters()).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-069] ends up with the members of the specification, removes the first member last and only once, and "+
		"starts no second cluster, when the replacement of the first member is under way during the upgrade", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		first := firstMember(m)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, version))

		By("stopping the operator, and leaving the objects as the earlier version left them")
		harness.StopManager()
		upgraded := false
		DeferCleanup(func() {
			if !upgraded {
				harness.StartManager()
			}
		})
		deployment := deploymentOf(ctx, e)
		asEarlierVersionLeftIt(ctx, deployment)
		// The new EtcdNodeSet has two members that replace the first one, which is still in the old set.
		setRevision(ctx, onlySet(ctx, namespace), "2", 2)
		earlier := createEarlierFirstSet(ctx, deployment, 1)
		moveToSet(ctx, namespace, first, earlier)
		// The first member leaves only when a new member is ready, and the cluster never has more than one member
		// more than spec.replicas (ETCD-065, ETCD-061).
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})

		By("starting the new version")
		harness.StartManager()
		upgraded = true

		m.Drive(harness.AnyMember, harness.HasLeft(m, first, harness.SettledAt(ctx, m, e, 3, version)))
		Expect(m.LeftMembers()).To(Equal([]string{first}))
		Expect(removed(m)).To(Equal(1))
		Expect(m.SecondClusters()).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
