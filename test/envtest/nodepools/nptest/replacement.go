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

package nptest

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// What the specs of replacing the nodes of a node pool when its boot image changes share (NP-030 to NP-036, NP-050,
// NP-051). A spec tells old nodes from new ones by the boot image of their WorkerNode objects.

// LatestImage is a third containerDisk, of the repository of NodeImage with another tag and digest.
const LatestImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0-latest@" +
	"sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// ImageName returns how the specs name a boot image: the reference of a containerDisk, or "claim <name>".
func ImageName(image kubernetesimalv1alpha1.BootImage) string {
	switch {
	case image.ContainerDisk != nil:
		return image.ContainerDisk.Image
	case image.PersistentVolumeClaim != nil:
		return "claim " + image.PersistentVolumeClaim.Name
	default:
		return ""
	}
}

// ClaimImage returns a boot image of a PersistentVolumeClaim.
func ClaimImage(name string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
	}
}

// NewClaim creates a PersistentVolumeClaim, as a user who imported a node image into it would.
func NewClaim(ctx context.Context, namespace, name string) {
	claim := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
	}
	gomega.ExpectWithOffset(1, harness.K8sClient.Create(ctx, &claim)).To(gomega.Succeed())
}

// RemoveClaim deletes a PersistentVolumeClaim and waits until it is gone. envtest runs no controller that removes the
// finalizer that protects a claim in use, so the test removes it, as that controller would once no Pod uses the claim.
func RemoveClaim(ctx context.Context, namespace, name string) {
	key := types.NamespacedName{Namespace: namespace, Name: name}
	gomega.EventuallyWithOffset(1, func() error {
		var claim corev1.PersistentVolumeClaim
		if err := harness.K8sClient.Get(ctx, key, &claim); err != nil {
			return client.IgnoreNotFound(err)
		}
		if len(claim.Finalizers) > 0 {
			claim.Finalizers = nil
			if err := harness.K8sClient.Update(ctx, &claim); err != nil {
				return err
			}
		}
		if err := client.IgnoreNotFound(harness.K8sClient.Delete(ctx, &claim)); err != nil {
			return err
		}
		return fmt.Errorf("the PersistentVolumeClaim %s is still there", name)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// PoolNode is what a spec of a replacement sees of a node of a pool: its WorkerNode object.
type PoolNode struct {
	Name string
	UID  types.UID
	// Image names the image of the node, as ImageName does.
	Image string
	// Removing is set while the node is being removed: its WorkerNode object is being deleted.
	Removing bool
	// Ready is set while the WorkerNode object says that the node is ready.
	Ready bool
}

// PoolNodes returns a function that reads the nodes of a NodePool object, by name. Nodes that are being removed are
// among them.
func PoolNodes(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (map[string]PoolNode, error) {
	return func() (map[string]PoolNode, error) {
		var list kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &list, client.InNamespace(pool.Namespace),
			client.MatchingLabels{nodepool.PoolLabel: pool.Name}); err != nil {
			return nil, err
		}
		nodes := map[string]PoolNode{}
		for i := range list.Items {
			node := &list.Items[i]
			nodes[node.Name] = PoolNode{
				Name:     node.Name,
				UID:      node.UID,
				Image:    ImageName(node.Spec.BootImage),
				Removing: !node.DeletionTimestamp.IsZero(),
				Ready:    node.Status.IsReady(),
			}
		}
		return nodes, nil
	}
}

// NodesFrom returns a function that returns the sorted names of the nodes of a NodePool object from an image, which
// are not being removed.
func NodesFrom(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, image string) func() ([]string, error) {
	return func() ([]string, error) {
		nodes, err := PoolNodes(ctx, pool)()
		if err != nil {
			return nil, err
		}
		var names []string
		for _, node := range nodes {
			if node.Image == image && !node.Removing {
				names = append(names, node.Name)
			}
		}
		sort.Strings(names)
		return names, nil
	}
}

// WaitForNodesFrom waits until a NodePool object has exactly a number of nodes from an image that are not being
// removed, and returns their sorted names.
func WaitForNodesFrom(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, image string, count int) []string {
	var names []string
	gomega.EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		names, err = NodesFrom(ctx, pool, image)()
		return names, err
	}, Within, harness.Interval).Should(gomega.HaveLen(count))
	return names
}

// HaveBootImageUpToDate matches a status whose condition BootImageUpToDate is False with a reason, or True with the
// reason NodesUpToDate, with the fields of NP-122.
func HaveBootImageUpToDate(reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	status := metav1.ConditionFalse
	if reason == kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate {
		status = metav1.ConditionTrue
	}
	return HaveCondition(kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate, status, reason, message)
}

// BootImageUpToDate matches a status whose condition BootImageUpToDate is True.
func BootImageUpToDate() gomegatypes.GomegaMatcher {
	return HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate, gomega.Not(gomega.BeNil()))
}

// RunImages makes the machines of the nodes of a NodePool object run every command on the fake image that imageOf
// returns for the image of the node and the order in which machines of that image first ran a command, counted from
// zero, from now on. A nil image runs every command on an image that meets the contract of a node image for
// harness.ControlPlaneVersion. Every machine of another pool succeeds at every command, and its check of the image
// prints what it prints on that image.
func RunImages(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	imageOf func(image string, order int) *fakeimage.Image,
) {
	var mu sync.Mutex
	seen := map[string][]string{}
	good := fakeimage.Good(harness.ControlPlaneVersion)
	harness.Machines.AnswerOutput(func(call harness.CommandCall) (string, error) {
		addresses, err := NodeAddresses(ctx, pool)
		if err != nil {
			return "", err
		}
		name, ok := addresses[call.Address]
		if !ok {
			if IsImageCheck(call) {
				return good.Output(ctx, call.Stdin)
			}
			return "", nil
		}
		nodes, err := PoolNodes(ctx, pool)()
		if err != nil {
			return "", err
		}
		image := nodes[name].Image
		mu.Lock()
		order := -1
		for i, seenName := range seen[image] {
			if seenName == name {
				order = i
			}
		}
		if order < 0 {
			order = len(seen[image])
			seen[image] = append(seen[image], name)
		}
		mu.Unlock()
		fake := imageOf(image, order)
		if fake == nil {
			fake = &good
		}
		return fake.Output(ctx, call.Stdin)
	})
}

// RolloutWatch watches the nodes of a NodePool object while a spec runs, and records each time it saw more nodes
// than the desired number plus one, or fewer ready nodes than a minimum. The nodes that are counted are the ones that
// exist and are not being removed, as the number of nodes of the specification counts them. Each sample compares the
// nodes with the desired number of the same moment: a sample during which the specification changed is dropped,
// because its nodes may already follow a desired number that it did not read.
type RolloutWatch struct {
	mu         sync.Mutex
	violations []string
	samples    int
	// known holds the nodes seen so far, when only the creation of nodes is checked, and is nil otherwise.
	known map[string]bool
	stop  chan struct{}
	done  chan struct{}
}

// WatchRollout starts a RolloutWatch of a NodePool object, until the spec ends or Stop is called. minReady is the
// fewest ready nodes that the pool may have meanwhile.
func WatchRollout(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, minReady int) *RolloutWatch {
	return startWatch(ctx, pool, minReady, nil)
}

// WatchCreations starts a RolloutWatch of a NodePool object that records only each node that appears while the pool
// has more than the desired number plus one nodes with it, as NP-094 forbids for a node that the operator creates.
// The nodes that exist when it starts are not checked. It suits a spec that lowers spec.replicas, after which the pool
// has more nodes than that until the operator removes them.
func WatchCreations(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) *RolloutWatch {
	return startWatch(ctx, pool, 0, map[string]bool{})
}

func startWatch(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	minReady int,
	known map[string]bool,
) *RolloutWatch {
	w := &RolloutWatch{known: known, stop: make(chan struct{}), done: make(chan struct{})}
	if known != nil {
		nodes, err := PoolNodes(ctx, pool)()
		gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
		for name := range nodes {
			known[name] = true
		}
	}
	go func() {
		defer ginkgo.GinkgoRecover()
		defer close(w.done)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
			}
			w.sample(ctx, pool, minReady)
		}
	}()
	ginkgo.DeferCleanup(w.Stop)
	return w
}

func (w *RolloutWatch) sample(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, minReady int) {
	current, err := GetPool(ctx, pool)()
	if err != nil {
		return
	}
	nodes, err := PoolNodes(ctx, pool)()
	if err != nil {
		return
	}
	// The pool is read again after its nodes: if spec.replicas changed in between, the operator may have created nodes
	// for the new number before they were listed, and they cannot be compared with the number read first. The next
	// sample reads both again.
	again, err := GetPool(ctx, pool)()
	if err != nil || again.Generation != current.Generation {
		return
	}
	counted, ready := 0, 0
	var names []string
	for _, node := range nodes {
		if node.Removing {
			continue
		}
		counted++
		names = append(names, node.Name)
		if node.Ready {
			ready++
		}
	}
	sort.Strings(names)
	desired := int(*current.Spec.Replicas)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples++
	if w.known != nil {
		for _, name := range names {
			if !w.known[name] {
				w.known[name] = true
				if counted > desired+1 {
					w.violations = append(w.violations,
						fmt.Sprintf("%s appeared with %d nodes for %d desired: %v", name, counted, desired, names))
				}
			}
		}
		return
	}
	if counted > desired+1 {
		w.violations = append(w.violations,
			fmt.Sprintf("%d nodes for %d desired: %v", counted, desired, names))
	}
	if ready < minReady {
		w.violations = append(w.violations,
			fmt.Sprintf("%d ready nodes, fewer than %d: %v", ready, minReady, names))
	}
}

// Stop stops the watch, and returns once it has stopped. It may be called more than once.
func (w *RolloutWatch) Stop() {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	<-w.done
}

// ExpectNoViolation stops the watch, and checks that it sampled the pool and saw nothing that it records.
func (w *RolloutWatch) ExpectNoViolation() {
	w.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	gomega.ExpectWithOffset(1, w.samples).To(gomega.BeNumerically(">", 0), "the watch never sampled the pool")
	gomega.ExpectWithOffset(1, w.violations).To(gomega.BeEmpty())
}
