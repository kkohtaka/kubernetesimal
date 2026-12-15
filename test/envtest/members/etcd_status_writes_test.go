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

package members

import (
	"context"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim ETCD-110 of docs/specs/etcd/spec.md: a status that the operator cannot write is written again,
// without anything else changing the object, its members, or the objects that belong to it.
//
// Each test brings the operator to a point where nothing changes any more by itself, makes the writes of one status
// fail, makes one change that only the reconciler of that kind shows in the status, and waits until the operator has
// nothing left to react to. From then on only a retry of the failed write can bring the status up to date. The
// operator probes in the background, but it writes no status while what it probes stays the same.

// statusWritesSettle is how long a test waits for the operator to have nothing left to react to after the change.
const statusWritesSettle = 5 * time.Second

// readyMemberWithFailingStatus creates an Etcd object of one member whose cluster never answers as a whole, so that
// the cluster is never ready and the operator does not start to replace its first member. It then makes the writes
// of the status of one kind fail, and makes the member ready. It returns the Etcd object once the member's own status
// shows that it is ready.
func readyMemberWithFailingStatus(ctx context.Context, namespace, kind string) *kubernetesimalv1alpha1.Etcd {
	e := harness.NewEtcd(ctx, namespace)
	node, ip := harness.WaitForNode(ctx, namespace)
	EventuallyWithOffset(1, harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
		Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))
	members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e)}
	members.Answer()
	EventuallyWithOffset(1, harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
		Should(HaveField("ReadyReplicas", int32(0)))

	By(fmt.Sprintf("making the writes of the status of %s objects fail, and the member ready", kind))
	harness.Writes.FailStatus(namespace, kind)
	members.Set(func(m *harness.FakeMembers) { m.HealthyMember = fmt.Sprintf("%s:2379", ip) })
	EventuallyWithOffset(1, harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
		Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
	return e
}

// expectRetriedUntilWritten checks that the operator keeps trying to write the status of a kind while the writes
// fail, that the status does not change meanwhile, and that it catches up once the writes succeed again, while the
// test changes nothing else.
func expectRetriedUntilWritten(namespace, kind string, caughtUp func() (bool, error)) {
	EventuallyWithOffset(1, func() int { return harness.Writes.StatusAttempts(namespace, kind) },
		harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
	ConsistentlyWithOffset(1, caughtUp, statusWritesSettle, harness.Interval).Should(BeFalse())

	By("checking that the operator keeps trying, with nothing else changing")
	attempts := harness.Writes.StatusAttempts(namespace, kind)
	EventuallyWithOffset(1, func() int { return harness.Writes.StatusAttempts(namespace, kind) },
		harness.Timeout, harness.Interval).Should(BeNumerically(">", attempts))
	done, err := caughtUp()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, done).To(BeFalse())

	By("letting the writes of the status through again")
	harness.Writes.Reset()
	EventuallyWithOffset(1, caughtUp, harness.Timeout, harness.Interval).Should(BeTrue())
}

// onlyObject returns the only object of a list kind in a namespace.
func onlyObject[T any, L client.ObjectList](
	ctx context.Context,
	namespace string,
	list L,
	items func(L) []T,
) (*T, error) {
	if err := harness.K8sClient.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	all := items(list)
	if len(all) != 1 {
		return nil, fmt.Errorf("the namespace has %d objects", len(all))
	}
	return &all[0], nil
}

var _ = Describe("A status that the operator cannot write", func() {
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

	It("[ETCD-110] is written again until the write succeeds, without any other change, for an Etcd object", func() {
		e := readyMemberWithFailingStatus(ctx, namespace, "Etcd")

		expectRetriedUntilWritten(namespace, "Etcd", func() (bool, error) {
			status, err := harness.EtcdStatus(ctx, e)()
			if err != nil {
				return false, err
			}
			return status.ReadyReplicas == 1, nil
		})
	})

	// The specification speaks about the Etcd kind only. The internal kinds behave the same, which these tests show
	// without claiming a requirement.

	It("is written again until the write succeeds, without any other change, for an EtcdNode object", func() {
		// KubeVirt holds the machine, so that the member is provisioned only after the writes fail. Nothing probes
		// a member that is not provisioned, so only the reconciler writes its status.
		harness.KubeVirt.Hold(namespace)
		harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)

		By("making the writes of the status of EtcdNode objects fail, and the machine run")
		harness.Writes.FailStatus(namespace, "EtcdNode")
		Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())
		Eventually(func() []harness.CommandCall { return harness.Machines.CallsTo(address) },
			harness.Timeout, harness.Interval).ShouldNot(BeEmpty())

		expectRetriedUntilWritten(namespace, "EtcdNode", func() (bool, error) {
			status, err := harness.NodeStatus(ctx, node)()
			if err != nil {
				return false, err
			}
			return status.IsProvisioned(), nil
		})
	})

	It("is written again until the write succeeds, without any other change, for an EtcdNodeSet object", func() {
		readyMemberWithFailingStatus(ctx, namespace, "EtcdNodeSet")

		expectRetriedUntilWritten(namespace, "EtcdNodeSet", func() (bool, error) {
			set, err := onlyObject(ctx, namespace, &kubernetesimalv1alpha1.EtcdNodeSetList{},
				func(l *kubernetesimalv1alpha1.EtcdNodeSetList) []kubernetesimalv1alpha1.EtcdNodeSet { return l.Items })
			if err != nil {
				return false, err
			}
			return set.Status.ReadyReplicas == 1, nil
		})
	})

	It("is written again until the write succeeds, without any other change, for an EtcdNodeDeployment object",
		func() {
			readyMemberWithFailingStatus(ctx, namespace, "EtcdNodeDeployment")

			expectRetriedUntilWritten(namespace, "EtcdNodeDeployment", func() (bool, error) {
				deployment, err := onlyObject(ctx, namespace, &kubernetesimalv1alpha1.EtcdNodeDeploymentList{},
					func(l *kubernetesimalv1alpha1.EtcdNodeDeploymentList) []kubernetesimalv1alpha1.EtcdNodeDeployment {
						return l.Items
					})
				if err != nil {
					return false, err
				}
				return deployment.Status.ReadyReplicas == 1, nil
			})
		})
})
