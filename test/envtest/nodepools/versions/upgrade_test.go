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
	"sort"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// This spec claims NP-145: an upgrade of the operator from the release before, v0.2.0, whose check of an image
// accepted only the exact version of the control plane, keeps the result of every node.
//
// The release before is played by what it left in the WorkerNode objects, with the operator stopped: the condition
// ImageChecked as v0.2.0 wrote it, True with the reason ImageCheckPassed, or False with the reason ImageCheckFailed and
// the message of its check, which named the expected version. The code of the WorkerNode, WorkerNodeSet, and
// WorkerNodeDeployment controllers and the schemas of their kinds are the same in v0.2.0 as before this change, so the
// nodes that the spec makes with the current operator before the upgrade are the nodes that v0.2.0 made.

// oldFailure returns the message of the condition ImageChecked of a node that failed the check of v0.2.0 for a control
// plane at v1.37.0, with a kubelet and a kubeadm of a version.
func oldFailure(version string) string {
	return "the image failed the check: kubelet: kubelet --version reports Kubernetes " + version +
		", not Kubernetes v1.37.0; kubeadm: kubeadm version reports " + version + ", not v1.37.0"
}

// setOldCheck writes the condition ImageChecked of a node as v0.2.0 wrote it for a node that failed the check.
func setOldCheck(ctx context.Context, namespace, name, message string) {
	EventuallyWithOffset(1, func() error {
		var node kubernetesimalv1alpha1.WorkerNode
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
			return err
		}
		meta.SetStatusCondition(&node.Status.Conditions, metav1.Condition{
			Type:               kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked,
			Status:             metav1.ConditionFalse,
			Reason:             kubernetesimalv1alpha1.WorkerNodeReasonImageCheckFailed,
			Message:            message,
			ObservedGeneration: node.Generation,
		})
		meta.SetStatusCondition(&node.Status.Conditions, metav1.Condition{
			Type:               kubernetesimalv1alpha1.WorkerNodeConditionTypeReady,
			Status:             metav1.ConditionFalse,
			Reason:             kubernetesimalv1alpha1.WorkerNodeReasonNodeNotReady,
			Message:            "the node failed the check of its image",
			ObservedGeneration: node.Generation,
		})
		return harness.K8sClient.Status().Update(ctx, &node)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// setNames returns the sorted names of the WorkerNodeSet objects of a namespace.
func setNames(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var sets kubernetesimalv1alpha1.WorkerNodeSetList
		if err := harness.K8sClient.List(ctx, &sets, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for _, set := range sets.Items {
			names = append(names, set.Name)
		}
		sort.Strings(names)
		return names, nil
	}
}

var _ = Describe("An upgrade of the operator from a release that checked for the exact version", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	It("[NP-145] keeps the result of every node: a node that passed is not checked again, a node that failed stays "+
		"failed also when the new check would let it pass or wait, and no node is removed, replaced, or created",
		func() {
			nptest.AvailableControlPlane(ctx, namespace)
			// The machine that runs a command first passes the check and joins. The machines of the other two
			// nodes do not prove that they hold their host keys, so that they have no result yet, until the release
			// before writes theirs.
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
				// Only the machines of the nodes count; the other commands succeed.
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
			var passed, behind, ahead string
			for _, name := range names {
				switch {
				case addresses[name] == first:
					passed = name
				case behind == "":
					behind = name
				default:
					ahead = name
				}
			}
			nptest.MarkReady(ctx, names...)
			Eventually(imageCheck(ctx, namespace, passed), nptest.Within, harness.Interval).Should(passedCheck())
			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(3, 1))

			// The release before stops, after it failed the two other nodes: one of the minor version before that
			// of the control plane, which the new check passes, and one of the next minor version, for which the new
			// check waits.
			harness.StopManager()
			setOldCheck(ctx, namespace, behind, oldFailure("v1.36.8"))
			setOldCheck(ctx, namespace, ahead, oldFailure(nextVersion))
			harness.Machines.AnswerOutput(func(call harness.CommandCall) (string, error) {
				addresses, err := nptest.NodeAddresses(ctx, pool)
				if err != nil {
					return "", err
				}
				switch addresses[call.Address] {
				case behind:
					return imageOf("v1.36.8").Output(ctx, call.Stdin)
				case ahead:
					return imageOf(nextVersion).Output(ctx, call.Stdin)
				default:
					return imageOf(currentVersion).Output(ctx, call.Stdin)
				}
			})
			uids, err := nptest.MachineUIDs(ctx, pool)()
			Expect(err).NotTo(HaveOccurred())
			nodes, err := nptest.WorkerNodes(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			sets, err := setNames(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			upgraded := time.Now()
			harness.StartManager()

			Consistently(func(g Gomega) {
				g.Expect(imageCheck(ctx, namespace, passed)()).To(passedCheck())
				g.Expect(imageCheck(ctx, namespace, behind)()).To(SatisfyAll(failedCheck(),
					HaveField("Message", oldFailure("v1.36.8"))))
				g.Expect(imageCheck(ctx, namespace, ahead)()).To(SatisfyAll(failedCheck(),
					HaveField("Message", oldFailure(nextVersion))))
				g.Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
				g.Expect(nptest.WorkerNodes(ctx, namespace)()).To(Equal(nodes))
				g.Expect(setNames(ctx, namespace)()).To(Equal(sets))
			}, 3*nptest.NoProgressFor, harness.Interval).Should(Succeed())
			for _, name := range names {
				for _, call := range nptest.CallsToNode(ctx, pool, name) {
					if call.At.After(upgraded) {
						Expect(nptest.IsImageCheck(call)).To(BeFalse(), "the node %s was checked after the upgrade", name)
					}
				}
			}
			for _, name := range []string{behind, ahead} {
				Expect(nptest.CountCalls(ctx, pool, name, nptest.IsJoin)()).To(BeZero(), "the failed node %s joined", name)
			}
			Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
				nptest.HaveCounts(3, 1),
				nptest.HaveBootImageUpToDate(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed, Not(BeNil())),
			))
		})
})
