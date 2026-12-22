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

package members

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim the requirements of docs/specs/etcd/spec.md about the probes of a cluster, ETCD-041 and ETCD-042,
// and the ones that step 7 of its plan is about: the status follows the members without anything else touching the
// Etcd object (ETCD-047, ETCD-048), and a missing Secret is waited for with retries (ETCD-026).
//
// Unlike the tests of the status in etcd_requirements_test.go, these tests never ask the operator to reconcile an
// Etcd object. What they check has to happen by itself.

const (
	// memberReadyWithin is how soon the status shows a member that becomes ready, as ETCD-047 requires.
	memberReadyWithin = 30 * time.Second
	// memberNotReadyWithin is how soon the status shows a member that stops being ready, as ETCD-048 requires.
	memberNotReadyWithin = 5 * time.Minute
	// secretFoundWithin is how soon the operator continues once a missing Secret exists, as ETCD-026 requires.
	secretFoundWithin = time.Minute
)

// listNodes returns the names of the EtcdNode objects of a namespace, which are the members that the operator runs.
func listNodes(ctx context.Context, namespace string) ([]string, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var names []string
	for i := range nodes.Items {
		names = append(names, nodes.Items[i].Name)
	}
	return names, nil
}

// listVirtualMachines returns the names of the VirtualMachineInstance objects of a namespace.
func listVirtualMachines(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range vmis.Items {
			names = append(names, vmis.Items[i].Name)
		}
		return names, nil
	}
}

// listingNodes returns a member list that has exactly the members that the operator runs in a namespace, whatever
// they are at the time of the request.
func listingNodes(ctx context.Context, namespace string) func() ([]etcdclient.Member, error) {
	return func() ([]etcdclient.Member, error) {
		names, err := listNodes(ctx, namespace)
		if err != nil {
			return nil, err
		}
		return harness.Listing(names...)()
	}
}

var _ = Describe("An etcd cluster whose members change", func() {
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

	Describe("the condition Ready", func() {
		It("[ETCD-041] [ETCD-112] [ETCD-113] is True when /health through the cluster Service answers, asked with the "+
			"client certificate",
			func() {
				e := harness.NewEtcd(ctx, namespace)
				harness.WaitForNode(ctx, namespace)
				members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e)}
				members.Answer()

				By("not answering through the cluster Service")
				Consistently(
					harness.EtcdStatus(ctx, e),
					3*time.Second,
					harness.Interval,
				).Should(Not(harness.HaveReady(metav1.ConditionTrue)))

				By("answering through the cluster Service, and nowhere else")
				members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = true })
				Eventually(
					harness.EtcdStatus(ctx, e),
					harness.Timeout,
					harness.Interval,
				).Should(harness.HaveReady(metav1.ConditionTrue))

				// The condition observed the generation of the object that the operator read (ETCD-112).
				var current kubernetesimalv1alpha1.Etcd
				Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
				Expect(meta.FindStatusCondition(current.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeReady)).
					To(HaveField("ObservedGeneration", current.Generation))

				// The health check that made the condition True was made through the cluster Service, with the
				// client certificate.
				calls := harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, members.ClusterAddress)
				Expect(calls).NotTo(BeEmpty())
				last := calls[len(calls)-1]
				Expect(last.TLSConfig).NotTo(BeNil())
				Expect(last.TLSConfig.Certificates).To(HaveLen(1))
				clientCertificate := harness.GetSecret(ctx, namespace, "api-client-"+e.Name)
				Expect(last.TLSConfig.Certificates[0].Certificate[0]).
					To(Equal(harness.DerOf(clientCertificate.Data[corev1.TLSCertKey])))
			})

		It("[ETCD-041] [ETCD-113] is False when /health through the cluster Service does not answer with success", func() {
			e := harness.NewEtcd(ctx, namespace)
			harness.WaitForNode(ctx, namespace)
			members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e), ClusterHealthy: true}
			members.Answer()
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(harness.HaveReady(metav1.ConditionTrue))

			By("answering that the cluster is not healthy")
			members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = false })
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(harness.HaveReady(metav1.ConditionFalse))

			By("answering again, and then failing to answer at all")
			members.Set(func(m *harness.FakeMembers) { m.ClusterHealthy = true })
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(harness.HaveReady(metav1.ConditionTrue))
			harness.EtcdCluster.AnswerHealth(func(string) (bool, error) {
				return false, errors.New("the fake cluster does not answer")
			})
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(harness.HaveReady(metav1.ConditionFalse))
		})
	})

	Describe("the condition MembersHealthy", func() {
		It("[ETCD-042] [ETCD-113] is True only when the member list is the members that the operator runs, and all of "+
			"them answer",
			func() {
				e := harness.NewEtcd(ctx, namespace)
				node, _ := harness.WaitForNode(ctx, namespace)
				// The cluster is never healthy as a whole in this test, so that it is never ready and the operator
				// runs this one member throughout.
				members := &harness.FakeMembers{
					ClusterAddress: harness.GetClusterAddress(ctx, e),
					List:           harness.Listing(node.Name),
				}
				members.Answer()

				By("listing the one member, which answers")
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
					Should(harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()))

				By("listing a member that the operator does not run")
				members.Set(func(m *harness.FakeMembers) { m.List = harness.Listing(node.Name, "stranger") })
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
					Should(harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberUnexpected, ContainSubstring(`"stranger"`)))

				By("listing the member again")
				members.Set(func(m *harness.FakeMembers) { m.List = harness.Listing(node.Name) })
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
					Should(harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()))

				By("missing the member that the operator runs")
				members.Set(func(m *harness.FakeMembers) { m.List = harness.Listing() })
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
					Should(harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberMissing,
						ContainSubstring(fmt.Sprintf("%q", node.Name))))

				By("listing the member, which does not answer")
				members.Set(func(m *harness.FakeMembers) {
					m.List = harness.Listing(node.Name)
					m.Silent = map[string]bool{harness.MemberURL(node.Name): true}
				})
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
					Should(harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
						ContainSubstring(fmt.Sprintf("%q", node.Name))))
				Expect(
					harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberStatus, harness.MemberURL(node.Name)),
				).NotTo(BeEmpty())
			})

		It("[ETCD-049] [ETCD-113] is checked while the cluster is not ready, waiting at most one second for the member list, "+
			"and a member list that does not come is not logged as an error", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, _ := harness.WaitForNode(ctx, namespace)
			// The cluster is never healthy as a whole in this test, so the condition Ready stays False.
			members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e)}
			members.Answer()

			By("not listing the members, as a cluster that is down does not")
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
				harness.HaveReady(metav1.ConditionFalse),
				harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
					ContainSubstring("unable to list etcd members")),
			))
			// Several probe cycles, so that what holds for one holds for each.
			Eventually(func() int {
				return len(harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberList, members.ClusterAddress))
			}, harness.Timeout, harness.Interval).Should(BeNumerically(">=", 3))
			Expect(harness.EtcdStatus(ctx, e)()).To(harness.HaveReady(metav1.ConditionFalse))
			for _, call := range harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberList, members.ClusterAddress) {
				Expect(call.Deadline).NotTo(BeZero(), "the member list was asked for without a deadline")
				Expect(call.Deadline.Sub(call.At)).To(BeNumerically("<=", time.Second))
			}
			Expect(harness.OperatorErrors.Of("etcd-prober", namespace)).To(BeEmpty())

			By("listing the member, which answers, while the cluster is still not ready")
			members.Set(func(m *harness.FakeMembers) { m.List = harness.Listing(node.Name) })
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
				harness.HaveReady(metav1.ConditionFalse),
				harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()),
			))
		})
	})

	Describe("the status", func() {
		It("[ETCD-047] [ETCD-048] follows a member that becomes ready and one that stops being ready, by itself",
			func() {
				e := harness.NewEtcd(ctx, namespace)
				node, ip := harness.WaitForNode(ctx, namespace)
				Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
					Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

				// The cluster answers through its Service and lists every member that the operator runs, but no
				// member is ready yet. Both conditions become True, and the operator then probes the cluster only
				// every three minutes, so that nothing but the member can change the status in the next step.
				//
				// The cluster has been ready, so the operator starts to replace the first member with one built from
				// the normal template. It does not remove the first member while no other member is ready, and adds
				// the new one only once the first one is ready, so nothing changes until the first member becomes
				// ready. The new member never answers as healthy, so the first member stays, and the status shows
				// exactly one ready member, however far the replacement gets.
				members := &harness.FakeMembers{
					ClusterAddress: harness.GetClusterAddress(ctx, e),
					ClusterHealthy: true,
					List:           listingNodes(ctx, namespace),
				}
				members.Answer()
				noMemberReady := SatisfyAll(
					harness.HaveReady(metav1.ConditionTrue),
					harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()),
					HaveField("ReadyReplicas", int32(0)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
				)
				Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(noMemberReady)
				Consistently(harness.EtcdStatus(ctx, e), 5*time.Second, harness.Interval).Should(noMemberReady)

				By("having the member become ready")
				members.Set(func(m *harness.FakeMembers) { m.HealthyMember = fmt.Sprintf("%s:2379", ip) })
				Eventually(harness.EtcdStatus(ctx, e), memberReadyWithin, harness.Interval).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionTrue),
					harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()),
					HaveField("ReadyReplicas", int32(1)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
				))

				By("having the member stop being ready, and the cluster with it")
				members.Set(func(m *harness.FakeMembers) {
					m.ClusterHealthy = false
					m.HealthyMember = ""
					m.List = nil
				})
				Eventually(harness.EtcdStatus(ctx, e), memberNotReadyWithin, time.Second).Should(SatisfyAll(
					harness.HaveReady(metav1.ConditionFalse),
					harness.HaveMembersHealthy(metav1.ConditionFalse, Not(BeEmpty())),
					HaveField("ReadyReplicas", int32(0)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
				))
			})
		It("[ETCD-047] shows a member that becomes ready in the conditions within 30 seconds", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, ip := harness.WaitForNode(ctx, namespace)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// The cluster answers through its Service once, with no member ready, so that it has been ready. The
			// operator then starts to replace the first member with one built from the normal template. It does not
			// remove the first member while no other member is ready, and adds the new one only once the first one
			// is ready. The new member never answers as healthy, so the first member stays, and the status shows
			// exactly one ready member once the first one is ready, however far the replacement gets.
			members := &harness.FakeMembers{ClusterAddress: harness.GetClusterAddress(ctx, e), ClusterHealthy: true}
			members.Answer()
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(harness.HaveReady(metav1.ConditionTrue))

			// The only member is not ready, so nothing answers through the cluster Service either, and the member
			// that the cluster lists does not answer a status request. The cluster has been ready, so its phase is
			// Error.
			members.Set(func(m *harness.FakeMembers) {
				m.ClusterHealthy = false
				m.List = listingNodes(ctx, namespace)
				m.Silent = map[string]bool{harness.MemberURL(node.Name): true}
			})
			noMemberReady := SatisfyAll(
				harness.HaveReady(metav1.ConditionFalse),
				harness.HaveMembersHealthy(metav1.ConditionFalse, ContainSubstring(fmt.Sprintf("%q", node.Name))),
				HaveField("ReadyReplicas", int32(0)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
			)
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(noMemberReady)
			Consistently(harness.EtcdStatus(ctx, e), 3*time.Second, harness.Interval).Should(noMemberReady)

			By("having the member become ready, and the cluster with it")
			members.Set(func(m *harness.FakeMembers) {
				m.HealthyMember = fmt.Sprintf("%s:2379", ip)
				m.ClusterHealthy = true
				m.Silent = nil
			})
			Eventually(harness.EtcdStatus(ctx, e), memberReadyWithin, harness.Interval).Should(SatisfyAll(
				harness.HaveReady(metav1.ConditionTrue),
				harness.HaveMembersHealthy(metav1.ConditionTrue, BeEmpty()),
				HaveField("ReadyReplicas", int32(1)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
			))
		})
	})

	Describe("a missing Secret", func() {
		It("[ETCD-026] keeps members from being created until the password Secret exists, and is found within a minute",
			func() {
				harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
					e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
						Key:                  "password",
					}
				})

				// The operator has got as far as the member, which it cannot build without the password.
				Eventually(
					func() ([]string, error) { return listNodes(ctx, namespace) },
					harness.Timeout,
					harness.Interval,
				).
					ShouldNot(BeEmpty())

				// The operator tries a failed reconciliation again after a delay that doubles with every failure. After
				// this long the next of those attempts is more than a minute away, so the test shows that the
				// operator looks for the Secret again by itself rather than by chance. Nothing in this test changes
				// the Etcd object.
				Consistently(listVirtualMachines(ctx, namespace), 90*time.Second, time.Second).Should(BeEmpty())

				password := corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
					StringData: map[string]string{"password": "secret"},
				}
				Expect(harness.K8sClient.Create(ctx, &password)).To(Succeed())

				Eventually(
					listVirtualMachines(ctx, namespace),
					secretFoundWithin,
					harness.Interval,
				).ShouldNot(BeEmpty())
			})

		It("[ETCD-026] keeps members from being created until the password Secret has the key, and is found within a "+
			"minute", func() {
			password := corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
				StringData: map[string]string{"other": "secret"},
			}
			Expect(harness.K8sClient.Create(ctx, &password)).To(Succeed())
			harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
				e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
					Key:                  "password",
				}
			})

			// The operator has got as far as the member, which it cannot build without the password.
			Eventually(
				func() ([]string, error) { return listNodes(ctx, namespace) },
				harness.Timeout,
				harness.Interval,
			).
				ShouldNot(BeEmpty())

			// As above, long enough that the operator looks for the key again by itself rather than by chance.
			Consistently(listVirtualMachines(ctx, namespace), 90*time.Second, time.Second).Should(BeEmpty())

			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&password), &password)).To(Succeed())
			password.Data["password"] = []byte("correct horse")
			Expect(harness.K8sClient.Update(ctx, &password)).To(Succeed())

			Eventually(listVirtualMachines(ctx, namespace), secretFoundWithin, harness.Interval).ShouldNot(BeEmpty())
			// The member is built with the password of the key, not with an empty one that was read before. It is the
			// password of the login user (ETCD-023).
			node, _ := harness.WaitForNode(ctx, namespace)
			Expect(harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node))).
				To(HaveKeyWithValue("chpasswd", HaveKeyWithValue("users", ConsistOf(SatisfyAll(
					HaveKeyWithValue("name", harness.LoginUser),
					HaveKeyWithValue("password", "correct horse"),
				)))))
		})
	})
})
