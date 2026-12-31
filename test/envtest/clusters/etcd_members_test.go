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

package clusters

import (
	"context"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about the members of the etcd cluster of a Cluster
// object, CLUSTER-163 to CLUSTER-165, end to end with the controllers of the layers and the fakes of the harness. The
// unit tests of controllers/cluster claim each row of the table of CLUSTER-163 and the messages of CLUSTER-164.

const (
	// etcdMembersHealthyType is the type of the condition of CLUSTER-163.
	etcdMembersHealthyType = "EtcdMembersHealthy"
	// etcdMembersHealthyMessage is the message of the condition when it is True.
	etcdMembersHealthyMessage = "The etcd cluster has the members that spec.etcd.replicas of the Cluster object " +
		"asks for, and each of them answers."
	// memberChangeAdvice is what the message of MemberMissing, MemberUnexpected, and MemberNotAnswering adds
	// (CLUSTER-164).
	memberChangeAdvice = " The condition is False in the same way for the minutes in which a member is added, " +
		"replaced, or removed. The condition Ready of the EtcdNode object of the member and the events of the Etcd " +
		"object say why a member does not come."
)

// etcdMembersHealthy matches a status whose condition EtcdMembersHealthy has a status, a reason, and a message that
// matches.
func etcdMembersHealthy(
	status metav1.ConditionStatus,
	reason string,
	message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return clusterCondition(etcdMembersHealthyType, status, reason, message)
}

// membersHealthy matches a status whose condition EtcdMembersHealthy is True.
func membersHealthy() gomegatypes.GomegaMatcher {
	return etcdMembersHealthy(metav1.ConditionTrue, "MembersHealthy", Equal(etcdMembersHealthyMessage))
}

// memberFaultMessage is the message of EtcdMembersHealthy with a reason of a member that the Etcd object of a name
// gives (CLUSTER-164).
func memberFaultMessage(etcd, reason string) string {
	return fmt.Sprintf("The condition MembersHealthy of the Etcd object %s is False with the reason %s, and its "+
		"message names the member.", etcd, reason) + memberChangeAdvice
}

// tooFewMembersMessage is the message of TooFewMembers for the Etcd object of a name (CLUSTER-164).
func tooFewMembersMessage(etcd string) string {
	return fmt.Sprintf("The status.readyReplicas of the Etcd object %s is less than spec.etcd.replicas of the "+
		"Cluster object.", etcd)
}

// membersMoment is what a test reads at once of a cluster: the status of the Cluster object, and then that of its
// Etcd object.
type membersMoment struct {
	Cluster kubernetesimalv1alpha1.ClusterStatus
	Etcd    kubernetesimalv1alpha1.EtcdStatus
}

// membersMomentOf reads a membersMoment of a cluster.
func membersMomentOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) (membersMoment, error) {
	var current kubernetesimalv1alpha1.Cluster
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
		return membersMoment{}, err
	}
	var etcd kubernetesimalv1alpha1.Etcd
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd); err != nil {
		return membersMoment{}, err
	}
	return membersMoment{Cluster: current.Status, Etcd: etcd.Status}, nil
}

// earlyTrue records every moment at which the condition EtcdMembersHealthy of a Cluster object is True while its etcd
// cluster has fewer ready members than replicas. The Cluster object is read first: the number of ready members only
// grows while the tests watch, so the Etcd object that is read after it has at least as many as the round that wrote
// the condition saw.
type earlyTrue struct {
	mu      sync.Mutex
	moments []string
}

// check reads a moment of a cluster that asks for replicas members and records it if the condition is True early.
func (e *earlyTrue) check(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, replicas int32) {
	moment, err := membersMomentOf(ctx, cluster)
	if err != nil {
		return
	}
	c := meta.FindStatusCondition(moment.Cluster.Conditions, etcdMembersHealthyType)
	if c != nil && c.Status == metav1.ConditionTrue && moment.Etcd.ReadyReplicas < replicas {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.moments = append(e.moments, fmt.Sprintf("True with %d ready members", moment.Etcd.ReadyReplicas))
	}
}

func (e *earlyTrue) recorded() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.moments...)
}

// withoutCondition removes a condition from the status of a Cluster object, through the status subresource under a
// field manager of the test, as an object that an operator without the condition wrote has its status.
func withoutCondition(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, conditionType string) {
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind("Cluster"))
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), current); err != nil {
			return err
		}
		conditions, _, err := unstructured.NestedSlice(current.Object, "status", "conditions")
		if err != nil {
			return err
		}
		var kept []any
		for _, c := range conditions {
			if c.(map[string]any)["type"] != conditionType {
				kept = append(kept, c)
			}
		}
		if err := unstructured.SetNestedSlice(current.Object, kept, "status", "conditions"); err != nil {
			return err
		}
		return harness.K8sClient.Status().Update(ctx, current, client.FieldOwner("previous-release"))
	})).To(Succeed())
	EventuallyWithOffset(1, clusterStatus(ctx, cluster), within, harness.Interval).
		Should(HaveField("Conditions", Not(ContainElement(HaveField("Type", conditionType)))))
}

// etcdNodeNames returns a function that reads the names of the EtcdNode objects of a namespace.
func etcdNodeNames(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for _, node := range nodes.Items {
			names = append(names, node.Name)
		}
		return names, nil
	}
}

var _ = Describe("The members of the etcd cluster of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-163] [CLUSTER-164] is reported within one minute after the Cluster object is created, is "+
		"TooFewMembers while members are still to come, and is True only once the etcd cluster has "+
		"spec.etcd.replicas ready members", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "members", withEtcd("3.7.5", 3))
		status := clusterStatus(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", etcdMembersHealthyType),
			HaveField("Status", metav1.ConditionFalse),
		))))
		expectWellFormedConditions(ctx, cluster)

		var obj client.Object
		Eventually(func() (err error) {
			obj, err = child{"Etcd", cluster.Name}.get(ctx, cluster.Namespace)
			return err
		}, within, harness.Interval).Should(Succeed())
		etcd := obj.(*kubernetesimalv1alpha1.Etcd)
		m.ServeEtcd(ctx, etcd)
		early := &earlyTrue{}

		By("letting only the first member become ready, while the member list is what the operator runs")
		first := ""
		onlyFirst := func(name string) bool {
			if first == "" {
				first = name
			}
			return name == first
		}
		m.Drive(onlyFirst, func() error {
			early.check(ctx, cluster, 3)
			moment, err := membersMomentOf(ctx, cluster)
			if err != nil {
				return err
			}
			c := meta.FindStatusCondition(moment.Cluster.Conditions, etcdMembersHealthyType)
			if c == nil || c.Reason != "TooFewMembers" || !moment.Etcd.AreMembersHealthy() {
				return fmt.Errorf("EtcdMembersHealthy is %v, with MembersHealthy of the Etcd object %v",
					c, moment.Etcd.AreMembersHealthy())
			}
			return nil
		})
		Expect(status()).To(etcdMembersHealthy(metav1.ConditionFalse, "TooFewMembers",
			Equal(tooFewMembersMessage("members"))))

		By("letting every member become ready")
		m.Drive(harness.AnyMember, func() error {
			early.check(ctx, cluster, 3)
			return harness.SettledAt(ctx, m, etcd, 3, "3.7.5")()
		})
		Eventually(status, within, harness.Interval).Should(membersHealthy())
		expectWellFormedConditions(ctx, cluster)
		Expect(early.recorded()).To(BeEmpty())
	})

	It("[CLUSTER-163] keeps its lastTransitionTime through a change of spec.nodePools, and is False after "+
		"spec.etcd.replicas is raised until the etcd cluster has that many ready members, then True with the "+
		"generation of the change", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "scaled", withPools(pool("a", 0)))
		readyEtcdOf(ctx, m, cluster)
		status := clusterStatus(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(membersHealthy())
		since := transitionOf(ctx, cluster, etcdMembersHealthyType)

		By("adding a node pool")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools = append(c.Spec.NodePools, pool("b", 0))
		})
		Eventually(func() (int64, error) {
			var current kubernetesimalv1alpha1.Cluster
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
				return 0, err
			}
			c := meta.FindStatusCondition(current.Status.Conditions, etcdMembersHealthyType)
			if c == nil {
				return 0, nil
			}
			return current.Generation - c.ObservedGeneration, nil
		}, within, harness.Interval).Should(BeZero())
		Consistently(func(g Gomega) {
			g.Expect(status()).To(membersHealthy())
			g.Expect(transitionOf(ctx, cluster, etcdMembersHealthyType)).To(Equal(since))
		}, noProgressFor, harness.Interval).Should(Succeed())

		By("raising spec.etcd.replicas from one to three")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { *c.Spec.Etcd.Replicas = 3 })
		var current kubernetesimalv1alpha1.Cluster
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)).To(Succeed())
		generation := current.Generation
		Eventually(status, within, harness.Interval).Should(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", etcdMembersHealthyType),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", BeElementOf("TooFewMembers", "MemberMissing", "MemberUnexpected",
				"MemberNotAnswering")),
		))))

		By("letting the new members become ready")
		early := &earlyTrue{}
		etcd := etcdOf(ctx, cluster)
		m.Drive(harness.AnyMember, func() error {
			early.check(ctx, cluster, 3)
			return harness.SettledAt(ctx, m, etcd, 3, "3.7.5")()
		})
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			membersHealthy(),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", etcdMembersHealthyType),
				HaveField("ObservedGeneration", generation),
			))),
		))
		Expect(early.recorded()).To(BeEmpty())
	})

	It("[CLUSTER-163] is EtcdLost while the Etcd object is being deleted, and Deleting while the Cluster object is",
		func() {
			cluster := newCluster(ctx, namespace, "gone", withPools(pool("a", 0)))
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(created(true, true))
			c := child{"Etcd", "gone"}
			held := holdObject(ctx, namespace, c)

			deleteChild(ctx, namespace, c)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(etcdMembersHealthy(
				metav1.ConditionFalse, "EtcdLost", Equal("The Etcd object gone is lost: it is being deleted.")))

			deleteCluster(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).Should(etcdMembersHealthy(
				metav1.ConditionFalse, "Deleting", Equal("The Cluster object is being deleted.")))
			releaseObject(ctx, held)
			Eventually(clusterGone(ctx, cluster), deletionBound, harness.Interval).Should(BeTrue())
		})
})

var _ = Describe("A member of the etcd cluster of a Cluster object that is missing or does not answer", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-163] [CLUSTER-164] [CLUSTER-165] shows the reason of the Etcd object while Available and Ready "+
		"stay True, records no event, changes no child, and is there with that reason after an upgrade of the "+
		"operator", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "faulty", withEtcd("3.7.5", 3))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		readyCluster(ctx, m, cluster)
		status := clusterStatus(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(membersHealthy())
		generations := childGenerations(ctx, cluster, expectedChildren(cluster)...)
		before, err := generations()
		Expect(err).NotTo(HaveOccurred())
		eventsBefore, err := clusterEvents(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		members := m.Members()
		Expect(members).To(HaveLen(3))
		nodesBefore, err := etcdNodeNames(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		victim := members[0]
		stillReady := SatisfyAll(
			available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
			ready(metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())),
		)

		for _, fault := range []struct {
			what   string
			reason string
			set    func(*harness.MemberModel)
		}{
			{"a member that does not answer", "MemberNotAnswering", func(m *harness.MemberModel) {
				m.Silent[victim] = !m.Silent[victim]
			}},
			{"a member that etcd lists and the operator does not run", "MemberUnexpected",
				func(m *harness.MemberModel) {
					if m.Strangers == nil {
						m.Strangers = []string{"stranger"}
					} else {
						m.Strangers = nil
					}
				}},
			{"a member that the operator runs and etcd does not list", "MemberMissing", func(m *harness.MemberModel) {
				m.Unlisted[victim] = !m.Unlisted[victim]
			}},
		} {
			By(fault.what)
			m.Set(fault.set)
			Eventually(status, within, harness.Interval).Should(SatisfyAll(
				etcdMembersHealthy(metav1.ConditionFalse, fault.reason,
					Equal(memberFaultMessage("faulty", fault.reason))),
				stillReady,
			))
			Consistently(status, noProgressFor, harness.Interval).Should(stillReady)
			Expect(generations()).To(Equal(before), "a child changed because of %s", fault.what)

			By("the member again as it was")
			m.Set(fault.set)
			Eventually(status, within, harness.Interval).Should(SatisfyAll(membersHealthy(), stillReady))
		}

		By("a member that is missing while the operator is upgraded from a release without the condition")
		m.Set(func(m *harness.MemberModel) { m.Unlisted[victim] = true })
		Eventually(status, within, harness.Interval).Should(etcdMembersHealthy(metav1.ConditionFalse,
			"MemberMissing", Equal(memberFaultMessage("faulty", "MemberMissing"))))
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		withoutCondition(ctx, cluster, etcdMembersHealthyType)
		harness.StartManager()
		started = true
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			etcdMembersHealthy(metav1.ConditionFalse, "MemberMissing",
				Equal(memberFaultMessage("faulty", "MemberMissing"))),
			stillReady,
		))
		Consistently(generations, noProgressFor, harness.Interval).Should(Equal(before))
		expectWellFormedConditions(ctx, cluster)

		// CLUSTER-165: no event for the Cluster object, no member added, replaced, or removed, and no child changed.
		Expect(clusterEvents(ctx, cluster)()).To(Equal(eventsBefore))
		Expect(m.Members()).To(Equal(members))
		Expect(etcdNodeNames(ctx, namespace)()).To(ConsistOf(nodesBefore))
		Expect(m.DeletedMachines()).To(BeEmpty())
		Expect(m.RemovedThroughTheCluster()).To(BeZero())
		Expect(m.RecordedViolations()).To(BeEmpty())

		By("the member listed again")
		m.Set(func(m *harness.MemberModel) { m.Unlisted[victim] = false })
		Eventually(status, within, harness.Interval).Should(membersHealthy())
	})
})
