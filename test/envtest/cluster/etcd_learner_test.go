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

package cluster

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on how a member joins its cluster (ETCD-150 to
// ETCD-152): the first member starts a new cluster, and every later member is added as a learner before its etcd
// starts, and promoted afterwards. A learner whose etcd never started is taken out of the member list when its
// member is removed (ETCD-153). A first member that is set up while another member is set up joins its cluster as
// well (ETCD-155).

// setupOf returns the configuration of the last setup script that the operator ran for a member.
func setupOf(ctx context.Context, namespace, member string) *harness.MemberConfig {
	node, err := harness.GetNodeOf(ctx, namespace, member)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	address := serviceAddressOf(ctx, node)
	var config *harness.MemberConfig
	for _, call := range harness.Machines.CallsTo(address) {
		if call.Command != harness.SetupCommand {
			continue
		}
		config, _, err = harness.ParseSetup(call.Stdin)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
	}
	ExpectWithOffset(1, config).NotTo(BeNil(), "%s was not set up", member)
	return config
}

func serviceAddressOf(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) string {
	var service corev1.Service
	ExpectWithOffset(1, harness.K8sClient.Get(
		ctx, types.NamespacedName{Namespace: node.Namespace, Name: node.Status.PeerServiceRef.Name}, &service,
	)).To(Succeed())
	return service.Spec.ClusterIP
}

// expectRetriedWithin checks that no two attempts of a kind of request to a target that came after a moment are more
// than a duration apart.
func expectRetriedWithin(method, target string, after time.Time, within time.Duration) int {
	var last time.Time
	attempts := 0
	for _, call := range harness.EtcdCluster.CallsTo(method, target) {
		if call.At.Before(after) {
			continue
		}
		if !last.IsZero() {
			ExpectWithOffset(1, call.At.Sub(last)).To(BeNumerically("<=", within),
				"two attempts of %s were %s apart", method, call.At.Sub(last))
		}
		last = call.At
		attempts++
	}
	return attempts
}

var _ = Describe("Joining an etcd cluster", func() {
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

	It("[ETCD-150] [ETCD-151] starts the first member as a new cluster, and adds every later member as a learner "+
		"before its etcd starts, then promotes it", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) { m.NoChangeWhileLearner = true })
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
		Expect(m.RecordedViolations()).To(BeEmpty())

		var first []string
		added := m.Added()
		for _, member := range m.CalledMembers() {
			if _, err := harness.GetNodeOf(ctx, namespace, member); apierrors.IsNotFound(err) {
				// A member that has been replaced since. The model checked it when it joined.
				continue
			}
			config := setupOf(ctx, namespace, member)
			Expect(config.Name).To(Equal(member))
			switch config.InitialClusterState {
			case "new":
				first = append(first, member)
				Expect(config.InitialCluster).To(Equal(member+"="+config.InitialAdvertisePeerURLs),
					"the configuration of the first member names only that member")
				Expect(added).NotTo(ContainElement(member), "the first member was added to a cluster")
			case "existing":
				Expect(added).To(ContainElement(member), "%s started without being added", member)
				Expect(m.Promoted()).To(ContainElement(member))
				entries := strings.Split(config.InitialCluster, ",")
				Expect(entries).To(ContainElement(member + "=" + config.InitialAdvertisePeerURLs))
				Expect(len(entries)).To(BeNumerically(">=", 2), "%s joins no other member", member)
				for _, entry := range entries {
					Expect(entry).To(MatchRegexp(`^[a-z0-9-]+=https://[0-9.]+:2380$`))
				}
			default:
				Fail(fmt.Sprintf("%s started with the initial cluster state %q", member, config.InitialClusterState))
			}
		}
		Expect(len(first)).To(BeNumerically("<=", 1))
		Expect(m.Learners()).To(BeEmpty(), "a member is still a learner")
	})

	It("[ETCD-151] does not count a learner as ready until it is promoted", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		m.Set(func(m *harness.MemberModel) { m.RefuseLaggingPromotions = 1 << 20 })

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		var learner string
		m.Drive(harness.AnyMember, func() error {
			learners := m.Learners()
			if len(learners) != 1 || !m.Started(learners[0]) {
				return fmt.Errorf("no learner has started: %v", learners)
			}
			learner = learners[0]
			ready := false
			m.Set(func(m *harness.MemberModel) { ready = m.Ready[learner] })
			if !ready {
				return fmt.Errorf("%s is not ready yet", learner)
			}
			return nil
		})

		notReady := func() error {
			node, err := harness.GetNodeOf(ctx, namespace, learner)
			if err != nil {
				return err
			}
			if node.Status.IsReady() {
				return fmt.Errorf("the learner %s is ready", learner)
			}
			status, err := harness.EtcdStatus(ctx, e)()
			if err != nil {
				return err
			}
			if status.ReadyReplicas != 1 {
				return fmt.Errorf("the cluster has %d ready replicas", status.ReadyReplicas)
			}
			return nil
		}
		Consistently(notReady, 12*time.Second, harness.Interval).Should(Succeed())

		m.Set(func(m *harness.MemberModel) { m.RefuseLaggingPromotions = 0 })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.Promoted()).To(ContainElement(learner))
	})

	It("[ETCD-152] tries again within ten seconds when etcd refuses to add, promote, or remove a member for now, "+
		"and logs no error", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		start := time.Now()
		cluster := harness.GetClusterAddress(ctx, e)

		By("refusing the addition and the promotion")
		m.Set(func(m *harness.MemberModel) {
			m.RefuseAdditions = 3
			m.RefusePromotions = 2
			m.RefuseLaggingPromotions = 2
		})
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(expectRetriedWithin(harness.EtcdMethodAddLearner, cluster, start, 10*time.Second)).To(BeNumerically(">=", 4))
		Expect(expectRetriedWithin(harness.EtcdMethodPromote, cluster, start, 10*time.Second)).To(BeNumerically(">=", 5))

		By("refusing the removal")
		removing := time.Now()
		m.Set(func(m *harness.MemberModel) { m.RefuseRemovals = 3 })
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		Expect(expectRetriedWithin(harness.EtcdMethodMemberRemove, cluster, removing, 10*time.Second)).
			To(BeNumerically(">=", 4))

		Expect(m.RecordedViolations()).To(BeEmpty())
		for _, controller := range []string{"etcdnode-reconciler", "etcd-reconciler"} {
			Expect(harness.OperatorErrors.Of(controller, namespace)).To(BeEmpty(), controller)
		}
	})

	It("[ETCD-153] takes a learner whose etcd has not started out of the member list before its virtual machine is "+
		"deleted, so that the next member can join", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		m.Set(func(m *harness.MemberModel) {
			m.SetupFails = true
			m.LeaveBeforeMachineGoes = true
		})

		By("adding a member whose etcd does not start")
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		var learner string
		Eventually(func() []string {
			learners := m.Learners()
			if len(learners) == 1 {
				learner = learners[0]
			}
			return learners
		}, harness.Timeout, harness.Interval).Should(HaveLen(1))
		Expect(m.Started(learner)).To(BeFalse())

		By("removing that member")
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		Eventually(func() error {
			if _, err := harness.GetNodeOf(ctx, namespace, learner); !apierrors.IsNotFound(err) {
				return fmt.Errorf("%s is not removed yet: %w", learner, err)
			}
			return nil
		}, harness.Timeout, harness.Interval).Should(Succeed())
		Expect(m.Members()).To(HaveLen(1))
		Expect(m.Learners()).To(BeEmpty())
		Expect(m.LeftMembers()).To(ContainElement(learner))
		Expect(m.RecordedViolations()).To(BeEmpty())

		By("adding the next member")
		m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, "3.5.1"))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-155] [ETCD-151] adds a first member that is created while another member is set up as a learner, "+
		"which joins the cluster of that member", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace)
		m.Set(func(m *harness.MemberModel) { m.NoChangeWhileLearner = true })
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 1, "3.5.1"))
		members := m.Members()
		Expect(members).To(HaveLen(1))
		setUp := members[0]
		existing, err := harness.GetNodeOf(ctx, namespace, setUp)
		Expect(err).NotTo(HaveOccurred())
		Expect(existing.Status.IsProvisioned()).To(BeTrue())

		By("creating the EtcdNode of a first member next to the member that is set up")
		// The operator creates such an EtcdNode when the specification changes at the moment in which the cluster
		// becomes ready for the first time, or after an upgrade. The test creates it itself, with the specification
		// and the labels of the member that is set up, and without an owner, so that no EtcdNodeSet counts it.
		marked := &kubernetesimalv1alpha1.EtcdNode{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      e.Name + "-marked",
				Labels:    existing.Labels,
			},
			Spec: *existing.Spec.DeepCopy(),
		}
		marked.Spec.AsFirstNode = true
		Expect(harness.K8sClient.Create(ctx, marked)).To(Succeed())

		m.Drive(harness.AnyMember, func() error {
			if len(m.SetupsOf(marked.Name)) == 0 || !m.Started(marked.Name) {
				return fmt.Errorf("%s has not been set up", marked.Name)
			}
			return nil
		})
		config := setupOf(ctx, namespace, marked.Name)
		Expect(config.InitialClusterState).To(Equal("existing"),
			"the first member started a new cluster while %s was set up", setUp)
		Expect(m.Added()).To(ContainElement(marked.Name), "the first member was not added as a learner")
		Expect(strings.Split(config.InitialCluster, ",")).To(ConsistOf(
			marked.Name+"="+config.InitialAdvertisePeerURLs,
			setUp+"="+m.PeerURLOf(setUp),
		))

		By("promoting it, as every member that joins")
		m.Drive(harness.AnyMember, func() error {
			if !slices.Contains(m.Promoted(), marked.Name) {
				return fmt.Errorf("%s has not been promoted", marked.Name)
			}
			return nil
		})
		Expect(m.Members()).To(ConsistOf(setUp, marked.Name))
		Expect(m.Learners()).To(BeEmpty())
		Expect(m.SecondClusters()).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
