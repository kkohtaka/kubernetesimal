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

package deletion

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-110 to NP-113, the deletion of a node pool, and NP-089 for what that deletion writes into the
// workload cluster.

var _ = Describe("Deleting a node pool", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-110] [NP-112] [NP-089] drains its nodes at the same time, deletes their virtual machines, Node objects, "+
		"Secrets, and bootstrap tokens, and is gone only after the virtual machines", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 3, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 3)
		// Two nodes have joined and are ready. The third has run kubeadm join, and its Node object has not appeared
		// yet, so its bootstrap token is still there.
		joined, pending := names[:2], names[2]
		nptest.MarkReady(ctx, joined...)
		token := waitForToken(ctx, namespace, pending)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(3, 2))
		before, err := unchangedParts(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		nptest.WorkloadNamespace(ctx, namespace)
		var pods []types.NamespacedName
		for _, name := range joined {
			nptest.PodOn(ctx, namespace, "pod-"+name, name, nptest.ReplicaSetPod)
			pods = append(pods, types.NamespacedName{Namespace: namespace, Name: "pod-" + name})
		}
		nptest.PodOn(ctx, namespace, "elsewhere", "other-"+namespace, nptest.ReplicaSetPod)
		releases := map[string]func(){}
		for _, name := range names {
			releases[name] = nptest.HoldMachine(ctx, namespace, name)
		}
		skip := len(nptest.NodeWritesFor(namespace))

		deletePool(ctx, pool)

		// Both joined nodes are cordoned and their Pods evicted while neither Pod has terminated yet: the drains run
		// at the same time, not one after the other.
		for _, name := range joined {
			Eventually(nptest.NodeObject(ctx, name), nptest.Within, harness.Interval).Should(nptest.BeCordoned())
			Eventually(nptest.PodState(ctx, namespace, "pod-"+name), nptest.Within, harness.Interval).
				Should(nptest.BeEvicted())
		}
		cordoned, err := nptest.NodeObject(ctx, joined[0])()
		Expect(err).NotTo(HaveOccurred())
		Expect(cordoned.ManagedFields).To(ContainElement(SatisfyAll(
			HaveField("Manager", nodeFieldManager),
			HaveField("FieldsV1.Raw", WithTransform(func(raw []byte) string { return string(raw) },
				ContainSubstring(`"f:unschedulable"`))),
		)))
		// The virtual machines of the joined nodes are kept until their Pods are gone, and the node pool with them.
		Consistently(func(g Gomega) {
			for _, name := range joined {
				g.Expect(nptest.MachineState(ctx, namespace, name)()).To(Equal(nptest.MachineRunning))
			}
			g.Expect(poolExists(ctx, pool)()).To(BeTrue())
		}, nptest.NoProgressFor, harness.Interval).Should(Succeed())
		Expect(nptest.PodState(ctx, namespace, "elsewhere")()).To(nptest.BeUntouched())

		for _, pod := range pods {
			nptest.RemovePod(ctx, pod.Namespace, pod.Name)
		}
		for _, name := range names {
			Eventually(nptest.MachineState(ctx, namespace, name), nptest.Within, harness.Interval).
				Should(Equal(nptest.MachineDeleting))
		}
		// While the virtual machines are still stopping, the NodePool object stays.
		Consistently(poolExists(ctx, pool), 3*time.Second, harness.Interval).Should(BeTrue())
		for _, name := range joined {
			Expect(nptest.NodeObject(ctx, name)()).NotTo(BeNil(), "the Node %s was deleted before its virtual machine", name)
		}

		for _, name := range names {
			releases[name]()
		}
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
		for _, name := range joined {
			Expect(nptest.NodeObject(ctx, name)()).To(BeNil(), "the Node %s is still there", name)
		}
		Expect(tokenExists(ctx, token)()).To(BeFalse(), "the bootstrap token of the node %s is still there", pending)

		// NP-112: neither the ControlPlane object nor its Etcd object changed, and the workload cluster got nothing
		// but what NP-110 names.
		Expect(unchangedParts(ctx, namespace)()).To(Equal(before))
		writes := expectOnlyDeletionWrites(namespace, skip, joined, pods, []string{token})
		for _, name := range joined {
			Expect(writes[harness.WorkloadObjectName("Node", "", name)]).To(ContainElements("Patch", "Delete"))
		}
		Expect(writes).To(HaveKey(harness.WorkloadObjectName("Secret", "kube-system", tokenSecretName(token))))
		Expect(nptest.PodState(ctx, namespace, "elsewhere")()).To(nptest.BeUntouched())
		nptest.ExpectNoPodDeleted(namespace)
	})

	It("[NP-113] [NP-121] waits while the drain of a node is blocked, and completes once the user changes what "+
		"blocks it", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "guarded", node, nptest.ReplicaSetPod, nptest.Labeled("guarded"))
		nptest.BlockEvictions(ctx, namespace, "guard", "guarded")

		deletePool(ctx, pool)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonDrainBlocked,
			SatisfyAll(ContainSubstring(node), ContainSubstring(namespace+"/guarded")),
		))
		Eventually(nptest.Evictions(namespace, namespace, "guarded"), nptest.Within, harness.Interval).
			Should(BeNumerically(">=", 2), "the refused eviction was not tried again")
		Consistently(func(g Gomega) {
			g.Expect(nptest.MachineState(ctx, namespace, node)()).To(Equal(nptest.MachineRunning))
			g.Expect(poolExists(ctx, pool)()).To(BeTrue())
		}, nptest.NoProgressFor, harness.Interval).Should(Succeed())
		Expect(nptest.PodState(ctx, namespace, "guarded")()).To(nptest.BeUntouched())

		nptest.UnblockEvictions(ctx, namespace, "guard")
		Eventually(nptest.PodState(ctx, namespace, "guarded"), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "guarded")
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(nptest.MachineState(ctx, namespace, node)()).To(Equal(nptest.MachineGone))
		Expect(nptest.NodeObject(ctx, node)()).To(BeNil())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
	})

	It("[NP-111] deletes the virtual machines without a drain while the control plane is not available, its API "+
		"server and its virtual machines do not answer, and leaves the Node objects and the bootstrap tokens", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		names := nptest.WaitForMachines(ctx, pool, 2)
		joined, pending := names[0], names[1]
		nptest.MarkReady(ctx, joined)
		token := waitForToken(ctx, namespace, pending)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(2, 1))
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "web", joined, nptest.ReplicaSetPod)

		nptest.MakeUnavailable(ctx, namespace)
		writes := len(nptest.WritesFor(namespace))
		// Neither the API server of the workload cluster nor the virtual machines answer any longer.
		harness.WorkloadClusters.Fail(errors.New("the API server does not answer"))
		harness.Machines.Hang(func(harness.CommandCall) bool { return true })
		deletePool(ctx, pool)

		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
		Expect(nptest.NodeObject(ctx, joined)()).To(nptest.BeSchedulable())
		Expect(nptest.PodState(ctx, namespace, "web")()).To(nptest.BeUntouched())
		Expect(tokenExists(ctx, token)()).To(BeTrue(), "the bootstrap token was deleted")
		Expect(nptest.WritesFor(namespace)).To(HaveLen(writes), "the operator wrote into the workload cluster")
	})

	// holdControlPlane keeps the ControlPlane object of a namespace while it is being deleted, until the spec ends.
	holdControlPlane := func() {
		key := types.NamespacedName{Namespace: namespace, Name: nptest.ControlPlaneName}
		change := func(change func(client.Object) bool) {
			Eventually(func() error {
				var cp kubernetesimalv1alpha1.ControlPlane
				if err := harness.K8sClient.Get(ctx, key, &cp); err != nil {
					return client.IgnoreNotFound(err)
				}
				if !change(&cp) {
					return nil
				}
				return client.IgnoreNotFound(harness.K8sClient.Update(ctx, &cp))
			}, harness.Timeout, harness.Interval).Should(Succeed())
		}
		change(func(o client.Object) bool { return controllerutil.AddFinalizer(o, nptest.HoldFinalizer) })
		DeferCleanup(change, func(o client.Object) bool { return controllerutil.RemoveFinalizer(o, nptest.HoldFinalizer) })
	}

	// deleteControlPlane deletes the ControlPlane object of a namespace.
	deleteControlPlane := func() {
		Expect(harness.K8sClient.Delete(ctx, &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: nptest.ControlPlaneName,
		}})).To(Succeed())
	}

	It("[NP-111] completes while the ControlPlane object is being deleted", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		nptest.WorkloadNamespace(ctx, namespace)
		nptest.PodOn(ctx, namespace, "web", node, nptest.ReplicaSetPod)
		holdControlPlane()
		deleteControlPlane()
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound, ContainSubstring("being deleted")))
		writes := len(nptest.NodeWritesFor(namespace))

		deletePool(ctx, pool)
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
		Expect(nptest.NodeObject(ctx, node)()).To(nptest.BeSchedulable())
		Expect(nptest.PodState(ctx, namespace, "web")()).To(nptest.BeUntouched())
		Expect(nptest.NodeWritesFor(namespace)).To(HaveLen(writes), "the node controller wrote into the workload cluster")
	})

	It("[NP-111] completes once the ControlPlane object is gone", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		node := names[0]
		writes := len(nptest.NodeWritesFor(namespace))
		deleteControlPlane()
		Eventually(func() bool {
			return apierrors.IsNotFound(harness.K8sClient.Get(ctx,
				types.NamespacedName{Namespace: namespace, Name: nptest.ControlPlaneName},
				&kubernetesimalv1alpha1.ControlPlane{}))
		}, harness.Timeout, harness.Interval).Should(BeTrue())
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound, ContainSubstring("does not exist")))

		deletePool(ctx, pool)
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
		Expect(nptest.NodeObject(ctx, node)()).NotTo(BeNil())
		Expect(nptest.NodeWritesFor(namespace)).To(HaveLen(writes), "the node controller wrote into the workload cluster")
	})

	It("[NP-111] completes when the ControlPlane object never existed", func() {
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotFound, ContainSubstring(nptest.ControlPlaneName)))
		harness.WaitForSecret(ctx, namespace, pool.Name+"-ssh-keypair")

		deletePool(ctx, pool)
		Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse())
		Expect(leftovers(ctx, pool)()).To(BeEmpty())
	})
})
