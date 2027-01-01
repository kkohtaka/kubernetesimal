/*
MIT License

Copyright (c) 2027 Kazumasa Kohtaka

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

package versions

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// This spec claims NP-148: an upgrade of the operator from a version whose check of an image did not look for the CNI
// plugin portmap keeps the result of every node that has one, and checks a node that waits with the new check.
//
// The version before is played as in the spec of NP-145: by what it left in the WorkerNode objects, with the operator
// stopped. It wrote the condition ImageChecked as the current operator does, except that no failure named portmap.

// portmapFailure is what the message of a node whose portmap binary is not present says about it.
const portmapFailure = "portmap: /opt/cni/bin/portmap is not an executable file, and the network plugin Cilium needs it"

// setWaitingCheck writes the condition ImageChecked of a node that waits for the control plane, as the version before
// wrote it.
func setWaitingCheck(ctx context.Context, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		var node kubernetesimalv1alpha1.WorkerNode
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
			return err
		}
		meta.SetStatusCondition(&node.Status.Conditions, metav1.Condition{
			Type:   kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked,
			Status: metav1.ConditionFalse,
			Reason: kubernetesimalv1alpha1.WorkerNodeReasonWaitingForControlPlaneVersion,
			Message: "the kubelet reports " + nextVersion + " and kubeadm reports " + nextVersion +
				", and the control plane is at " + currentVersion,
			ObservedGeneration: node.Generation,
		})
		return harness.K8sClient.Status().Update(ctx, &node)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// noPortmap returns an image that meets the contract of a node image for a version, except that it has no
// /opt/cni/bin/portmap.
func noPortmap(version string) *fakeimage.Image {
	image := fakeimage.Good(version)
	image.Portmap = fakeimage.PortmapAbsent
	return &image
}

var _ = Describe("An upgrade of the operator from a version that did not look for portmap", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-148] keeps the result of every node that has one, also without portmap, and checks a node that waits "+
		"with the new check", func() {
		nptest.AvailableControlPlaneWithPlugin(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		// The machine that runs a command first passes the check and joins. The machines of the other two nodes do
		// not prove that they hold their host keys, so that they have no result yet, until the version before writes
		// theirs.
		var mu sync.Mutex
		first := ""
		var pool *kubernetesimalv1alpha1.NodePool
		harness.Machines.AnswerOutput(func(call harness.CommandCall) (string, error) {
			mu.Lock()
			defined := pool
			mu.Unlock()
			if defined == nil {
				return "", nil
			}
			addresses, err := nptest.NodeAddresses(ctx, defined)
			if err != nil {
				return "", err
			}
			if _, ok := addresses[call.Address]; !ok {
				return "", nil
			}
			mu.Lock()
			if first == "" {
				first = call.Address
			}
			passing := first == call.Address
			mu.Unlock()
			if !passing {
				return "", harness.HostKeyMismatch(call)
			}
			return fakeimage.Good(currentVersion).Output(ctx, call.Stdin)
		})
		created := nptest.NewPool(ctx, namespace, 3, nptest.ContainerDisk(nptest.NodeImage))
		mu.Lock()
		pool = created
		mu.Unlock()
		names := nptest.WaitForMachines(ctx, pool, 3)
		addresses := map[string]string{}
		Eventually(func(g Gomega) {
			found, err := nptest.NodeAddresses(ctx, pool)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(found).To(HaveLen(3))
			for address, name := range found {
				addresses[name] = address
			}
		}, nptest.Within, harness.Interval).Should(Succeed())
		Eventually(func() string {
			mu.Lock()
			defer mu.Unlock()
			return first
		}, nptest.Within, harness.Interval).ShouldNot(BeEmpty())
		var passed, failed, waiting string
		for _, name := range names {
			switch {
			case addresses[name] == first:
				passed = name
			case failed == "":
				failed = name
			default:
				waiting = name
			}
		}
		nptest.MarkReady(ctx, names...)
		Eventually(imageCheck(ctx, namespace, passed), nptest.Within, harness.Interval).Should(passedCheck())
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(3, 1))

		// The version before stops, after it failed one node and let another wait. From now on no machine has
		// portmap, and the one that waited is of the version of the control plane.
		harness.StopManager()
		setOldCheck(ctx, namespace, failed, oldFailure("v1.35.0"))
		setWaitingCheck(ctx, namespace, waiting)
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return noPortmap(currentVersion) })
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		sets, err := setNames(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		upgraded := time.Now()
		harness.StartManager()

		// The node that waited is checked again, and fails for portmap.
		Eventually(imageCheck(ctx, namespace, waiting), nptest.Within, harness.Interval).Should(SatisfyAll(
			failedCheck(), HaveField("Message", "the image failed the check: "+portmapFailure)))
		Consistently(func(g Gomega) {
			g.Expect(imageCheck(ctx, namespace, passed)()).To(passedCheck())
			g.Expect(imageCheck(ctx, namespace, failed)()).To(SatisfyAll(failedCheck(),
				HaveField("Message", oldFailure("v1.35.0"))))
			g.Expect(nptest.NodeObject(ctx, passed)()).To(nptest.BeSchedulable())
			g.Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
			g.Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
			g.Expect(setNames(ctx, namespace)()).To(Equal(sets))
		}, 3*nptest.NoProgressFor, harness.Interval).Should(Succeed())
		for _, name := range []string{passed, failed} {
			for _, call := range nptest.CallsToNode(ctx, pool, name) {
				if call.At.After(upgraded) {
					Expect(nptest.IsImageCheck(call)).To(BeFalse(), "the node %s was checked after the upgrade", name)
				}
			}
		}
		Expect(nptest.PoolStatus(ctx, pool)()).To(nptest.HaveCounts(3, 1))
	})
})
