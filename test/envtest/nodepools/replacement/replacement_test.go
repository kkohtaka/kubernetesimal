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

package replacement

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim NP-030 to NP-036, replacing the nodes of a node pool when spec.bootImage changes, NP-094 for
// changing spec.replicas during a replacement, NP-089 for what a replacement writes into the workload cluster, and the
// part of NP-021 about a node that failed the check of its image being removed because spec.bootImage changes. Every
// pool starts with nodes of nptest.NodeImage that are ready.

// nodeFieldManager is the field manager of the writes of the controller of the nodes into the workload cluster.
const nodeFieldManager = "kubernetesimal-workernode-reconciler"

// controlPlaneFieldManager is the field manager of reconciling a ControlPlane object, which CP-191 limits.
const controlPlaneFieldManager = "kubernetesimal-controlplane-reconciler"

var _ = Describe("Replacing the nodes of a node pool when its boot image changes", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	changeImage := func(pool *kubernetesimalv1alpha1.NodePool, image kubernetesimalv1alpha1.BootImage) {
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) { p.Spec.BootImage = image })
	}

	// removedOf returns the names of the nodes of some names that are being removed or are gone.
	removedOf := func(pool *kubernetesimalv1alpha1.NodePool, names []string) func() ([]string, error) {
		return func() ([]string, error) {
			nodes, err := nptest.PoolNodes(ctx, pool)()
			if err != nil {
				return nil, err
			}
			var removed []string
			for _, name := range names {
				if node, ok := nodes[name]; !ok || node.Removing {
					removed = append(removed, name)
				}
			}
			return removed, nil
		}
	}

	// expectKept checks for a while that the nodes of some names are neither drained nor removed: their virtual
	// machines run, and their Nodes are schedulable.
	expectKept := func(names []string, during time.Duration, also func(Gomega)) {
		ConsistentlyWithOffset(1, func(g Gomega) {
			for _, name := range names {
				g.Expect(nptest.MachineState(ctx, namespace, name)()).To(Equal(nptest.MachineRunning), "%s is being removed", name)
				g.Expect(nptest.NodeObject(ctx, name)()).To(nptest.BeSchedulable(), "%s is being drained", name)
			}
			if also != nil {
				also(g)
			}
		}, during, harness.Interval).Should(Succeed())
	}

	// completeRollout makes every node from an image ready as it appears, and waits until the pool has a number of
	// nodes, all of them from that image and ready, and no other node, and reports that its boot image is up to date.
	completeRollout := func(pool *kubernetesimalv1alpha1.NodePool, image string, desired int) []string {
		var names []string
		EventuallyWithOffset(1, func(g Gomega) {
			nodes, err := nptest.PoolNodes(ctx, pool)()
			g.Expect(err).NotTo(HaveOccurred())
			names = nil
			for _, node := range nodes {
				if node.Image == image && !node.Removing {
					names = append(names, node.Name)
					if !node.Ready {
						nptest.MarkReady(ctx, node.Name)
					}
				}
			}
			g.Expect(nodes).To(HaveLen(desired), "the pool has other nodes than the new ones")
			g.Expect(names).To(HaveLen(desired))
			g.Expect(nptest.MachineNames(ctx, pool)()).To(ConsistOf(names))
			g.Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
				nptest.HaveCounts(int32(desired), int32(desired)),
				nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
				nptest.BootImageUpToDate(),
			))
		}, 3*nptest.Within, harness.Interval).Should(Succeed())
		slices.Sort(names)
		return names
	}

	It("[NP-030] [NP-031] replaces every old node, creating a new node and waiting until it is ready before it "+
		"drains an old one, with never more than the desired number plus one nodes and never fewer ready nodes "+
		"than the desired number", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		watch := nptest.WatchRollout(ctx, pool, 2)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		var news []string
		for i := 1; i <= len(olds); i++ {
			current := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, i)
			var added string
			for _, name := range current {
				if !slices.Contains(news, name) {
					added = name
				}
			}
			Expect(added).NotTo(BeEmpty())
			news = current
			// Until the new node is ready, no further old node is drained or removed, and no further node is created.
			removed, err := removedOf(pool, olds)()
			Expect(err).NotTo(HaveOccurred())
			Expect(removed).To(HaveLen(i-1), "an old node was removed before a new node was ready")
			var kept []string
			for _, old := range olds {
				if !slices.Contains(removed, old) {
					kept = append(kept, old)
				}
			}
			expectKept(kept, nptest.NoProgressFor, func(g Gomega) {
				g.Expect(nptest.NodesFrom(ctx, pool, nptest.OtherImage)()).To(HaveLen(i))
			})

			nptest.MarkReady(ctx, added)
			Eventually(removedOf(pool, olds), nptest.Within, harness.Interval).Should(HaveLen(i))
		}

		completeRollout(pool, nptest.OtherImage, 2)
		for _, old := range olds {
			Eventually(nptest.NodeObject(ctx, old), nptest.Within, harness.Interval).Should(BeNil())
			Expect(nptest.MachineState(ctx, namespace, old)()).To(Equal(nptest.MachineGone))
		}
		Expect(nptest.BootSources(ctx, pool)).To(HaveEach(HaveField("ContainerDisk", nptest.OtherImage)))
		watch.ExpectNoViolation()
	})

	// stuckPool creates a ready pool of two nodes and changes its image to one whose new node does not become ready.
	// The new node, if one is created, is returned, and the old nodes are checked to stay. The image is changed again,
	// and the pool is checked to end up with new nodes of the latest image alone.
	stuckRollout := func(
		image kubernetesimalv1alpha1.BootImage,
		created bool,
		before func(pool *kubernetesimalv1alpha1.NodePool),
		after func(),
	) {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		watch := nptest.WatchRollout(ctx, pool, 2)
		before(pool)

		changeImage(pool, image)
		var stuck string
		machines := 2
		if created {
			stuck = nptest.WaitForNewMachine(ctx, pool, 3, olds...)
			machines = 3
		}
		expectKept(olds, 2*nptest.NoProgressFor, func(g Gomega) {
			g.Expect(nptest.MachineNames(ctx, pool)()).To(HaveLen(machines), "the number of virtual machines changed")
		})

		// The old nodes keep running until spec.bootImage changes again. Then the node that is stuck is removed
		// without becoming ready.
		changeImage(pool, nptest.ContainerDisk(nptest.LatestImage))
		after()
		if stuck != "" {
			Eventually(nptest.MachineState(ctx, namespace, stuck), nptest.Within, harness.Interval).
				Should(Equal(nptest.MachineGone))
			Eventually(nptest.WorkerNodeExists(ctx, namespace, stuck), nptest.Within, harness.Interval).Should(BeFalse())
		}
		completeRollout(pool, nptest.LatestImage, 2)
		watch.ExpectNoViolation()
	}

	It("[NP-021] [NP-032] removes no old node while a new node has failed the check of its image, and removes that "+
		"node when spec.bootImage changes again", func() {
		stuckRollout(nptest.ContainerDisk(nptest.OtherImage), true, func(pool *kubernetesimalv1alpha1.NodePool) {
			stock := fakeimage.Stock()
			nptest.RunImages(ctx, pool, func(image string, _ int) *fakeimage.Image {
				if image == nptest.OtherImage {
					return &stock
				}
				return nil
			})
		}, func() {})
	})

	for _, tc := range []struct {
		what    string
		image   kubernetesimalv1alpha1.BootImage
		created bool
		hold    bool
	}{
		{"its Node never becomes ready", nptest.ContainerDisk(nptest.OtherImage), true, false},
		{"its image cannot be pulled", nptest.ContainerDisk(nptest.OtherImage), true, true},
		{"its PersistentVolumeClaim does not exist", nptest.ClaimImage("missing"), false, false},
	} {
		It(fmt.Sprintf("[NP-032] removes no old node while a new node does not become ready because %s, until "+
			"spec.bootImage changes again", tc.what), func() {
			stuckRollout(tc.image, tc.created, func(*kubernetesimalv1alpha1.NodePool) {
				if tc.hold {
					// The virtual machines of the namespace do not start, as when KubeVirt cannot pull their image.
					harness.KubeVirt.Hold(namespace)
					DeferCleanup(func() { _ = harness.KubeVirt.Release(ctx, namespace) })
				}
			}, func() {
				if tc.hold {
					Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
				}
			})
		})
	}

	It("[NP-033] ends up with new nodes of the latest image when spec.bootImage changes again during a "+
		"replacement, and removes a node of the intermediate image that is not ready without waiting for it", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		watch := nptest.WatchRollout(ctx, pool, 2)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		first := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		nptest.MarkReady(ctx, first)
		Eventually(removedOf(pool, olds), nptest.Within, harness.Interval).Should(HaveLen(1))
		intermediates := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 2)
		second := intermediates[0]
		if second == first {
			second = intermediates[1]
		}

		changeImage(pool, nptest.ContainerDisk(nptest.LatestImage))
		// The intermediate node that is not ready is removed, although it never became ready.
		Eventually(nptest.MachineState(ctx, namespace, second), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineGone))
		latest := completeRollout(pool, nptest.LatestImage, 2)
		Expect(latest).NotTo(ContainElement(first))
		Expect(nptest.BootSources(ctx, pool)).To(HaveEach(HaveField("ContainerDisk", nptest.LatestImage)))
		watch.ExpectNoViolation()
	})

	It("[NP-034] keeps the old nodes when spec.bootImage is changed back to their image before any of them is "+
		"removed, and removes the new node", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		added := nptest.WaitForNewMachine(ctx, pool, 3, olds...)
		changeImage(pool, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.MachineState(ctx, namespace, added), nptest.Within, harness.Interval).
			Should(Equal(nptest.MachineGone))
		Consistently(nptest.MachineUIDs(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(Equal(uids))
		Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(nptest.HaveCounts(2, 2), nptest.BootImageUpToDate()))
		for _, old := range olds {
			Expect(nptest.NodeObject(ctx, old)()).To(nptest.BeSchedulable())
		}
	})

	It("[NP-034] keeps an old node that is left when spec.bootImage is changed back to its image during a "+
		"replacement, and replaces the new nodes", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		watch := nptest.WatchRollout(ctx, pool, 2)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		first := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		nptest.MarkReady(ctx, first)
		Eventually(removedOf(pool, olds), nptest.Within, harness.Interval).Should(HaveLen(1))
		removed, err := removedOf(pool, olds)()
		Expect(err).NotTo(HaveOccurred())
		left := olds[0]
		if left == removed[0] {
			left = olds[1]
		}
		nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 2)

		changeImage(pool, nptest.ContainerDisk(nptest.NodeImage))
		names := completeRollout(pool, nptest.NodeImage, 2)
		Expect(names).To(ContainElement(left))
		Expect(nptest.MachineUIDs(ctx, pool)()).To(HaveKeyWithValue(left, uids[left]), "the old node was replaced")
		Expect(nptest.NodeObject(ctx, left)()).To(nptest.BeSchedulable())
		Expect(nptest.BootSources(ctx, pool)).To(HaveEach(HaveField("ContainerDisk", nptest.NodeImage)))
		watch.ExpectNoViolation()
	})

	It("[NP-035] replaces no node when the NodePool object is updated or applied again with the same "+
		"spec.bootImage", func() {
		pool, _ := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		// An update that leaves the specification as it is, as kubectl replace of the same manifest.
		nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
			if p.Annotations == nil {
				p.Annotations = map[string]string{}
			}
			p.Annotations["example.com/applied"] = "again"
		})
		// The same manifest applied again, as kubectl apply --server-side does.
		manifest := ac.NodePool(pool.Name, pool.Namespace).WithSpec(ac.NodePoolSpec().
			WithControlPlaneRef(ac.LocalControlPlaneReference().WithName(nptest.ControlPlaneName)).
			WithReplicas(2).
			WithBootImage(ac.BootImage().WithContainerDisk(ac.ContainerDiskSource().WithImage(nptest.NodeImage))))
		Expect(harness.K8sClient.Apply(ctx, manifest, client.FieldOwner("kubectl"), client.ForceOwnership)).To(Succeed())

		Consistently(func(g Gomega) {
			g.Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
			g.Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
		}, 2*nptest.NoProgressFor, harness.Interval).Should(Succeed())
		Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(nptest.HaveCounts(2, 2), nptest.BootImageUpToDate()))
	})

	It("[NP-036] continues a replacement after a restart of the operator, and keeps the nodes that boot from "+
		"spec.bootImage", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		releases := map[string]func(){}
		for _, old := range olds {
			releases[old] = nptest.HoldMachine(ctx, namespace, old)
		}

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		first := nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, 1)[0]
		firstUID := func() (types.UID, error) {
			uids, err := nptest.MachineUIDs(ctx, pool)()
			return uids[first], err
		}
		// The operator creates the virtual machine of a WorkerNode after the WorkerNode, so the test waits for it
		// rather than reading it once.
		var uid types.UID
		Eventually(func() (types.UID, error) {
			var err error
			uid, err = firstUID()
			return uid, err
		}, nptest.Within, harness.Interval).ShouldNot(BeEmpty(), "the new node %s has no virtual machine", first)

		// A restart while the new node is not ready yet keeps it, and creates no other node.
		harness.RestartManager()
		expectKept(olds, nptest.NoProgressFor, func(g Gomega) {
			g.Expect(firstUID()).To(Equal(uid))
			g.Expect(nptest.MachineNames(ctx, pool)()).To(HaveLen(3))
		})

		// A restart while an old node is being removed keeps the new node, and the replacement goes on.
		nptest.MarkReady(ctx, first)
		Eventually(removedOf(pool, olds), nptest.Within, harness.Interval).Should(HaveLen(1))
		removed, err := removedOf(pool, olds)()
		Expect(err).NotTo(HaveOccurred())
		harness.RestartManager()
		Expect(removedOf(pool, olds)()).To(Equal(removed), "the restart changed which old node is removed")
		// The old nodes are no longer held, so that the one being removed goes and the other one can go after it.
		for _, release := range releases {
			release()
		}

		names := completeRollout(pool, nptest.OtherImage, 2)
		Expect(names).To(ContainElement(first))
		Expect(firstUID()).To(Equal(uid), "the new node was created again")
	})

	It("[NP-070] creates and removes no node while the control plane is not available during a replacement, and "+
		"goes on once it is available", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		added := nptest.WaitForNewMachine(ctx, pool, 3, olds...)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		nptest.MakeUnavailable(ctx, namespace)
		// The new node becomes ready meanwhile, and still no old node is removed.
		nptest.MarkReady(ctx, added)
		Consistently(func(g Gomega) {
			g.Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
			g.Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
		}, 2*nptest.NoProgressFor, harness.Interval).Should(Succeed())

		nptest.MakeAvailable(ctx, namespace)
		completeRollout(pool, nptest.OtherImage, 2)
	})

	It("[NP-094] ends up with the new desired number of nodes, all of them new, when spec.replicas is raised "+
		"during a replacement, with never more than the desired number plus one nodes", func() {
		pool, olds := nptest.ReadyPool(ctx, namespace, 2)
		watch := nptest.WatchRollout(ctx, pool, 2)

		changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
		nptest.WaitForNewMachine(ctx, pool, 3, olds...)
		nptest.Scale(ctx, pool, 3)
		completeRollout(pool, nptest.OtherImage, 3)
		Expect(nptest.BootSources(ctx, pool)).To(HaveEach(HaveField("ContainerDisk", nptest.OtherImage)))
		watch.ExpectNoViolation()
	})

	It("[NP-094] ends up with the new desired number of nodes, all of them new, when spec.replicas is lowered "+
		"during a replacement, and creates no node that would make more than the desired number plus one nodes",
		func() {
			pool, olds := nptest.ReadyPool(ctx, namespace, 3)

			changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
			nptest.WaitForNewMachine(ctx, pool, 4, olds...)
			watch := nptest.WatchCreations(ctx, pool)
			nptest.Scale(ctx, pool, 2)
			completeRollout(pool, nptest.OtherImage, 2)
			Expect(nptest.BootSources(ctx, pool)).To(HaveEach(HaveField("ContainerDisk", nptest.OtherImage)))
			watch.ExpectNoViolation()
		})

	It("[NP-089] writes into the workload cluster, for a replacement, only the bootstrap tokens of its new nodes and "+
		"the cordon, the evictions, and the deletion of the Nodes of its old nodes, under a field manager of its own",
		func() {
			pool, olds := nptest.ReadyPool(ctx, namespace, 2)
			nptest.WorkloadNamespace(ctx, namespace)
			releases := map[string]func(){}
			for _, old := range olds {
				nptest.PodOn(ctx, namespace, "pod-"+old, old, nptest.ReplicaSetPod)
				releases[old] = nptest.HoldMachine(ctx, namespace, old)
			}
			before := len(nptest.NodeWritesFor(namespace))

			changeImage(pool, nptest.ContainerDisk(nptest.OtherImage))
			for i := 1; i <= len(olds); i++ {
				for _, name := range nptest.WaitForNodesFrom(ctx, pool, nptest.OtherImage, i) {
					nptest.MarkReady(ctx, name)
				}
				Eventually(removedOf(pool, olds), nptest.Within, harness.Interval).Should(HaveLen(i))
				removed, err := removedOf(pool, olds)()
				Expect(err).NotTo(HaveOccurred())
				var old string
				for _, name := range removed {
					if exists, err := nptest.WorkerNodeExists(ctx, namespace, name)(); err == nil && exists {
						old = name
					}
				}
				Expect(old).NotTo(BeEmpty())
				Eventually(nptest.PodState(ctx, namespace, "pod-"+old), nptest.Within, harness.Interval).
					Should(nptest.BeEvicted())
				nptest.RemovePod(ctx, namespace, "pod-"+old)
				Eventually(nptest.MachineState(ctx, namespace, old), nptest.Within, harness.Interval).
					Should(Equal(nptest.MachineDeleting))
				cordoned, err := nptest.NodeObject(ctx, old)()
				Expect(err).NotTo(HaveOccurred())
				Expect(cordoned).To(nptest.BeCordoned())
				var managers []string
				for _, entry := range cordoned.ManagedFields {
					if strings.Contains(entry.FieldsV1.GetRawString(), `"f:unschedulable"`) {
						managers = append(managers, entry.Manager)
					}
				}
				Expect(managers).To(ConsistOf(nodeFieldManager))
				Expect(managers).NotTo(ContainElement(controlPlaneFieldManager))
				releases[old]()
				Eventually(nptest.NodeObject(ctx, old), nptest.Within, harness.Interval).Should(BeNil())
				Eventually(nptest.WorkerNodeExists(ctx, namespace, old), nptest.Within, harness.Interval).
					Should(BeFalse())
			}
			news := completeRollout(pool, nptest.OtherImage, 2)

			// Every write of the controller of the nodes since the image changed, of any kind and under any field
			// manager, is the creation or the deletion of a bootstrap token Secret, the cordon or the deletion of the
			// Node of an old node, or the eviction of the Pod on it.
			writes := nptest.NodeWritesFor(namespace)[before:]
			Expect(writes).NotTo(BeEmpty())
			var tokens, drains []string
			for _, write := range writes {
				token := strings.HasPrefix(write.Object, harness.WorkloadObjectName("Secret", "kube-system", "bootstrap-token-"))
				oldNode := slices.ContainsFunc(olds, func(old string) bool {
					return write.Object == harness.WorkloadObjectName("Node", "", old)
				})
				eviction := slices.ContainsFunc(olds, func(old string) bool {
					return write.Object == nptest.EvictionOf(namespace, "pod-"+old)
				})
				switch {
				case token && (write.Request == "Create" || write.Request == "Delete"):
					tokens = append(tokens, write.Request)
				case oldNode && (write.Request == "Patch" || write.Request == "Delete"),
					eviction && write.Request == "SubResourceCreate":
					drains = append(drains, write.Request)
				default:
					Fail(fmt.Sprintf("the node controller wrote %s with %s", write.Object, write.Request))
				}
			}
			Expect(tokens).To(ContainElements("Create", "Delete"))
			Expect(drains).To(ContainElements("Patch", "SubResourceCreate", "Delete"))
			for _, name := range news {
				Expect(nptest.NodeObject(ctx, name)()).To(nptest.BeSchedulable())
			}
		})
})
