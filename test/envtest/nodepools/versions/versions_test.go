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

package versions

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim NP-020 and NP-140 to NP-145, and the reason WaitingForControlPlaneVersion of NP-050 and NP-121.
// The machines run the scripts of the operator on fake images (package fakeimage) whose kubelet and kubeadm report the
// versions that a spec chooses. The version that the control plane is at is status.version of the ControlPlane
// object, which a spec changes with nptest.ControlPlaneAt: the fake API server answers the version, and the spec
// writes status.version, which the operator keeps while the replicas do not run the version that the API server
// answers (CP-061).

const (
	// currentVersion is the version that the control plane of a spec is at first.
	currentVersion = harness.ControlPlaneVersion
	// nextVersion is the minor version after currentVersion.
	nextVersion = "v1.38.0"
	// NextImage is a containerDisk of the node image of nextVersion.
	NextImage = "registry.example:5000/kubernetesimal/node-image:v1.38.0@" +
		"sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	// joinWithin is the bound of NP-140: two minutes from the control plane to the join.
	joinWithin = 2 * time.Minute
)

// imageOf returns a fake image whose kubelet and kubeadm report a version.
func imageOf(version string) *fakeimage.Image {
	image := fakeimage.Good(version)
	return &image
}

// imageCheck returns a function that reads the condition ImageChecked of a node, or nil while it has none.
func imageCheck(ctx context.Context, namespace, name string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		node, err := nptest.WorkerNode(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return node.Status.ImageCheck(), nil
	}
}

// haveCheck matches a condition ImageChecked of a status and a reason.
func haveCheck(status metav1.ConditionStatus, reason string) gomegatypes.GomegaMatcher {
	return And(Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason))
}

// waitingCheck matches the condition ImageChecked of a node that waits for the control plane.
func waitingCheck() gomegatypes.GomegaMatcher {
	return haveCheck(metav1.ConditionFalse, kubernetesimalv1alpha1.WorkerNodeReasonWaitingForControlPlaneVersion)
}

// failedCheck matches the condition ImageChecked of a node that failed the check.
func failedCheck() gomegatypes.GomegaMatcher {
	return haveCheck(metav1.ConditionFalse, kubernetesimalv1alpha1.WorkerNodeReasonImageCheckFailed)
}

// passedCheck matches the condition ImageChecked of a node that passed the check.
func passedCheck() gomegatypes.GomegaMatcher {
	return haveCheck(metav1.ConditionTrue, kubernetesimalv1alpha1.WorkerNodeReasonImageCheckPassed)
}

// joinTimes returns the moments at which kubeadm join was run on the machine of a node.
func joinTimes(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, name string) []time.Time {
	var times []time.Time
	for _, call := range nptest.CallsToNode(ctx, pool, name) {
		if nptest.IsJoin(call) {
			times = append(times, call.At)
		}
	}
	return times
}

// expectJoinedBetween waits until kubeadm join has run on the machine of each node, and expects that it never ran
// before a moment, and first ran at most joinWithin after another.
func expectJoinedBetween(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	notBefore, arrived time.Time,
	names ...string,
) {
	for _, name := range names {
		EventuallyWithOffset(1, nptest.CountCalls(ctx, pool, name, nptest.IsJoin), joinWithin+harness.Interval,
			harness.Interval).Should(BeNumerically(">=", 1), "the node %s was not joined", name)
		times := joinTimes(ctx, pool, name)
		ExpectWithOffset(1, times[0]).To(BeTemporally(">=", notBefore),
			"the node %s was joined before the control plane was at a version that accepts it", name)
		ExpectWithOffset(1, times[0]).To(BeTemporally("<=", arrived.Add(joinWithin)),
			"the node %s was joined later than two minutes after the control plane had arrived", name)
	}
}

// markJoinedReady makes the Node objects of the nodes of a pool on whose machines kubeadm join ran ready, as their
// kubelets would. A Node object of a node that has not run kubeadm join would count as a node that has joined.
func markJoinedReady(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) error {
	// The machines are read once: a node that is being removed may lose its machine meanwhile.
	addresses, err := nptest.NodeAddresses(ctx, pool)
	if err != nil {
		return err
	}
	for address, name := range addresses {
		for _, call := range harness.Machines.CallsTo(address) {
			if nptest.IsJoin(call) {
				nptest.MarkReady(ctx, name)
				break
			}
		}
	}
	return nil
}

var _ = Describe("The versions that a node pool accepts", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-020] [NP-144] passes and joins nodes of the minor version of the control plane with another patch "+
		"version, and of the minor version before", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(nptest.NodeImage))
		nptest.RunImages(ctx, pool, func(_ string, order int) *fakeimage.Image {
			if order == 0 {
				return imageOf("v1.37.4")
			}
			return imageOf("v1.36.8")
		})
		names := nptest.WaitForMachines(ctx, pool, 2)
		for _, name := range names {
			Eventually(nptest.CountCalls(ctx, pool, name, nptest.IsJoin), nptest.Within, harness.Interval).
				Should(BeNumerically(">=", 1), "the node %s was not joined", name)
		}
		nptest.MarkReady(ctx, names...)

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		for _, name := range names {
			Expect(imageCheck(ctx, namespace, name)()).To(passedCheck())
			Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeNumerically(">=", 1))
		}
	})

	It("[NP-020] [NP-144] fails a node two minor versions behind the control plane, says which versions the control "+
		"plane accepted, and keeps it failed after the version of the control plane changes", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return imageOf("v1.35.9") })
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MarkReady(ctx, name)

		Eventually(imageCheck(ctx, namespace, name), nptest.Within, harness.Interval).Should(failedCheck())
		failed, err := imageCheck(ctx, namespace, name)()
		Expect(err).NotTo(HaveOccurred())
		Expect(failed.Message).To(SatisfyAll(
			ContainSubstring("kubelet --version reports Kubernetes v1.35.9"),
			ContainSubstring("kubeadm version reports v1.35.9"),
			ContainSubstring("v1.37 and v1.36"),
		))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed,
				SatisfyAll(ContainSubstring(name), ContainSubstring("v1.35.9"), ContainSubstring("v1.37 and v1.36"))))
		checks := nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()

		// A control plane at v1.36 would accept the node, which has failed already.
		nptest.ControlPlaneAt(ctx, namespace, "v1.36.0")
		Consistently(imageCheck(ctx, namespace, name), 2*nptest.NoProgressFor, harness.Interval).Should(
			SatisfyAll(failedCheck(), HaveField("Message", failed.Message)))
		Expect(nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()).To(Equal(checks),
			"a node that failed was checked again")
		Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeZero(), "a node that failed was joined")
		Expect(nptest.PoolStatus(ctx, pool)()).To(nptest.HaveCounts(1, 0))
	})
})

var _ = Describe("A node that waits for its control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-140] [NP-050] [NP-121] [NP-022] does not join a node of the next minor version and does not fail it, "+
		"creates further nodes from its image, and joins them once the control plane is at that version", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(NextImage))
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return imageOf(nextVersion) })
		first := nptest.WaitForMachines(ctx, pool, 1)[0]

		Eventually(imageCheck(ctx, namespace, first), nptest.Within, harness.Interval).Should(waitingCheck())
		names := SatisfyAll(ContainSubstring(first), ContainSubstring(nextVersion), ContainSubstring(currentVersion))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 0),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion, names),
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion, names),
		))
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		Consistently(imageCheck(ctx, namespace, first), nptest.NoProgressFor, harness.Interval).Should(waitingCheck())
		Expect(nptest.CountCalls(ctx, pool, first, nptest.IsJoin)()).To(BeZero(), "a node that waits was joined")
		Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids), "the virtual machine of a node that waits was replaced")

		// Unlike after a failed check, the pool creates another node from the image.
		nptest.Scale(ctx, pool, 2)
		second := nptest.WaitForNewMachine(ctx, pool, 2, first)
		Eventually(imageCheck(ctx, namespace, second), nptest.Within, harness.Interval).Should(waitingCheck())

		answered := time.Now()
		arrived := nptest.ControlPlaneAt(ctx, namespace, nextVersion)
		expectJoinedBetween(ctx, pool, answered, arrived, first, second)
		nptest.MarkReady(ctx, first, second)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
			nptest.BootImageUpToDate(),
		))
		Expect(nptest.MachineUIDs(ctx, pool)()).To(HaveKeyWithValue(first, uids[first]))
	})

	It("[NP-140] [NP-050] [NP-121] makes a node wait that is checked before the control plane has reported a "+
		"version, and joins it once the control plane has one", func() {
		// The fake API server answers /version before the control plane is available, so it answers none from the
		// start.
		nptest.AnswerVersion(namespace, "")
		nptest.ServedControlPlane(ctx, namespace)
		nptest.MakeAvailable(ctx, namespace)
		Expect(nptest.ControlPlaneVersion(ctx, namespace)()).To(BeEmpty())
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		name := nptest.WaitForMachines(ctx, pool, 1)[0]

		Eventually(imageCheck(ctx, namespace, name), nptest.Within, harness.Interval).Should(waitingCheck())
		noVersion := SatisfyAll(ContainSubstring(name), ContainSubstring("no version"))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion, noVersion),
			nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion, noVersion),
		))
		Consistently(nptest.CountCalls(ctx, pool, name, nptest.IsJoin), nptest.NoProgressFor, harness.Interval).
			Should(BeZero())

		answered := time.Now()
		arrived := nptest.ControlPlaneAt(ctx, namespace, currentVersion)
		expectJoinedBetween(ctx, pool, answered, arrived, name)
		nptest.MarkReady(ctx, name)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(1, 1))
	})

	// Each order changes the image of a ready pool of two nodes to one of the next minor version, and the version of
	// the control plane to that minor version.
	for _, order := range []string{"before", "at the same time as", "after"} {
		It(fmt.Sprintf("[NP-141] [NP-031] [NP-142] replaces the nodes, without removing an old node while a new one "+
			"waits, when the image is changed %s the version of the control plane", order), func() {
			pool, old := nptest.ReadyPool(ctx, namespace, 2)
			nptest.RunImages(ctx, pool, func(image string, _ int) *fakeimage.Image {
				if image == NextImage {
					return imageOf(nextVersion)
				}
				return imageOf(currentVersion)
			})
			watch := nptest.WatchRollout(ctx, pool, 2)
			changeImage := func() {
				nptest.ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) {
					p.Spec.BootImage = nptest.ContainerDisk(NextImage)
				})
			}

			var answered time.Time
			switch order {
			case "before":
				changeImage()
				added := nptest.WaitForNodesFrom(ctx, pool, NextImage, 1)[0]
				Eventually(imageCheck(ctx, namespace, added), nptest.Within, harness.Interval).Should(waitingCheck())
				// The old nodes keep running and stay ready while the new node waits.
				Consistently(nptest.NodesFrom(ctx, pool, nptest.NodeImage), 2*nptest.NoProgressFor, harness.Interval).
					Should(Equal(old))
				Expect(nptest.PoolStatus(ctx, pool)()).To(HaveField("ReadyReplicas", BeNumerically(">=", 2)))
				answered = time.Now()
				arrived := nptest.ControlPlaneAt(ctx, namespace, nextVersion)
				expectJoinedBetween(ctx, pool, answered, arrived, added)
			case "at the same time as":
				answered = time.Now()
				nptest.AnswerVersion(namespace, nextVersion)
				changeImage()
				nptest.ControlPlaneAt(ctx, namespace, nextVersion)
			case "after":
				answered = time.Now()
				nptest.ControlPlaneAt(ctx, namespace, nextVersion)
				// The old nodes stay ready under a control plane of the next minor version.
				Consistently(nptest.PoolStatus(ctx, pool), nptest.NoProgressFor, harness.Interval).
					Should(nptest.HaveCounts(2, 2))
				changeImage()
			}

			Eventually(func(g Gomega) {
				g.Expect(markJoinedReady(ctx, pool)).To(Succeed())
				g.Expect(nptest.NodesFrom(ctx, pool, nptest.NodeImage)()).To(BeEmpty())
				g.Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
					nptest.HaveCounts(2, 2),
					nptest.BootImageUpToDate(),
				))
			}, 3*nptest.Within, harness.Interval).Should(Succeed())
			watch.Stop()
			watch.ExpectNoViolation()

			added, err := nptest.NodesFrom(ctx, pool, NextImage)()
			Expect(err).NotTo(HaveOccurred())
			Expect(added).To(HaveLen(2))
			for _, name := range added {
				for _, at := range joinTimes(ctx, pool, name) {
					Expect(at).To(BeTemporally(">=", answered),
						"the node %s of %s joined before the control plane was at %s", name, nextVersion, nextVersion)
				}
			}
		})
	}
})

var _ = Describe("A change of the version of the control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-142] neither checks again nor removes, replaces, or drains the nodes that exist when the control plane "+
		"comes to be at the next minor version", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 2)
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		checks := map[string]int{}
		for _, name := range names {
			checks[name] = nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()
		}
		writes := len(nptest.NodeWritesFor(namespace))

		nptest.ControlPlaneAt(ctx, namespace, nextVersion)
		Consistently(nptest.PoolStatus(ctx, pool), 2*nptest.NoProgressFor, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
		for _, name := range names {
			Expect(nptest.CountCalls(ctx, pool, name, nptest.IsImageCheck)()).To(Equal(checks[name]),
				"the node %s was checked again", name)
			Expect(nptest.NodeObject(ctx, name)()).To(nptest.BeSchedulable())
		}
		Expect(nptest.NodeWritesFor(namespace)).To(HaveLen(writes), "the operator wrote to the nodes")
	})

	It("[NP-143] adds nodes of the minor version before that of the control plane when the pool is made larger and "+
		"when a virtual machine is lost, and they pass the check and join", func() {
		pool, names := nptest.ReadyPool(ctx, namespace, 1)
		nptest.ControlPlaneAt(ctx, namespace, nextVersion)
		// The image is of currentVersion, the minor version before nextVersion.
		nptest.RunImages(ctx, pool, func(string, int) *fakeimage.Image { return imageOf("v1.37.2") })

		nptest.Scale(ctx, pool, 2)
		added := nptest.WaitForNewMachine(ctx, pool, 2, names[0])
		Eventually(nptest.CountCalls(ctx, pool, added, nptest.IsJoin), nptest.Within, harness.Interval).
			Should(BeNumerically(">=", 1), "the node %s was not joined", added)
		nptest.MarkReady(ctx, added)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(imageCheck(ctx, namespace, added)()).To(passedCheck())
		Expect(nptest.CountCalls(ctx, pool, added, nptest.IsJoin)()).To(BeNumerically(">=", 1))

		// The virtual machine of the first node is lost, and the node in its place is of the same image.
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: names[0]}, &vmi)).
			To(Succeed())
		Expect(harness.K8sClient.Delete(ctx, &vmi)).To(Succeed())
		replacement := nptest.WaitForNewMachine(ctx, pool, 2, names[0], added)
		Eventually(nptest.CountCalls(ctx, pool, replacement, nptest.IsJoin), nptest.Within, harness.Interval).
			Should(BeNumerically(">=", 1), "the node %s was not joined", replacement)
		nptest.MarkReady(ctx, replacement)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		Expect(imageCheck(ctx, namespace, replacement)()).To(passedCheck())
		Expect(nptest.CountCalls(ctx, pool, replacement, nptest.IsJoin)()).To(BeNumerically(">=", 1))
	})
})
