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

package controllers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

// haveMembersHealthy matches a status whose condition MembersHealthy has the given value and a message that the
// given matcher accepts.
func haveMembersHealthy(status corev1.ConditionStatus, message OmegaMatcher) OmegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
		HaveField("Status", status),
		HaveField("Message", message),
	)))
}

// listNodes returns the names of the EtcdNode objects of a namespace, which are the members that the operator runs.
func listNodes(ctx context.Context, namespace string) ([]string, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := k8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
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
		if err := k8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range vmis.Items {
			names = append(names, vmis.Items[i].Name)
		}
		return names, nil
	}
}

// memberURL is the client URL that the fake cluster lists for a member.
func memberURL(name string) string {
	return fmt.Sprintf("https://%s:2379", name)
}

// fakeMembers is what the fake etcd answers about one cluster. Tests change it while the operator probes.
type fakeMembers struct {
	mu sync.Mutex

	// clusterAddress is where the operator reaches the cluster, through the cluster Service.
	clusterAddress string
	// clusterHealthy says whether the health check through the cluster Service succeeds.
	clusterHealthy bool
	// healthyMember is the address of the one member whose own health check succeeds, where the operator probes it
	// through the member's Service. When it is empty, no member's health check succeeds.
	healthyMember string
	// list returns the member list of the cluster. Without it, the cluster does not list its members.
	list func() ([]etcdclient.Member, error)
	// silent holds the client URLs of members that do not answer a status request.
	silent map[string]bool
}

func (m *fakeMembers) set(change func(*fakeMembers)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

// answer makes the fake etcd client answer from m.
func (m *fakeMembers) answer() {
	etcdCluster.AnswerHealth(func(address string) (bool, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if address == m.clusterAddress {
			return m.clusterHealthy, nil
		}
		return m.healthyMember != "" && address == m.healthyMember, nil
	})
	etcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		m.mu.Lock()
		list := m.list
		m.mu.Unlock()
		if address != m.clusterAddress || list == nil {
			return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
		}
		return list()
	})
	etcdCluster.AnswerMemberStatus(func(clientURL string) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.silent[clientURL] {
			return errors.New("the fake member does not answer")
		}
		return nil
	})
}

// listing returns a member list of the given names.
func listing(names ...string) func() ([]etcdclient.Member, error) {
	return func() ([]etcdclient.Member, error) {
		var members []etcdclient.Member
		for _, name := range names {
			members = append(members, etcdclient.Member{Name: name, ClientURLs: []string{memberURL(name)}})
		}
		return members, nil
	}
}

// waitForReplacement waits for the operator to replace the first member of a cluster, which it builds as the first
// node, with one built from the normal template, as it does once the cluster has been ready. The first member is not
// ready, so the operator removes it before it adds the new one. waitForReplacement returns the new member, once it is
// the only one, with the address where the operator probes it.
func waitForReplacement(
	ctx context.Context,
	namespace string,
	first *kubernetesimalv1alpha1.EtcdNode,
) (*kubernetesimalv1alpha1.EtcdNode, string) {
	var node *kubernetesimalv1alpha1.EtcdNode
	EventuallyWithOffset(1, func() (string, error) {
		var err error
		node, err = getNode(ctx, namespace)
		if err != nil {
			return "", err
		}
		return node.Name, nil
	}, timeout, interval).ShouldNot(Equal(first.Name))
	ExpectWithOffset(1, node.Spec.AsFirstNode).To(BeFalse())

	var service corev1.Service
	ExpectWithOffset(1, k8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name},
		&service,
	)).To(Succeed())
	ExpectWithOffset(1, service.Spec.ClusterIP).NotTo(BeEmpty())
	return node, fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
}

// listingNodes returns a member list that has exactly the members that the operator runs in a namespace, whatever
// they are at the time of the request.
func listingNodes(ctx context.Context, namespace string) func() ([]etcdclient.Member, error) {
	return func() ([]etcdclient.Member, error) {
		names, err := listNodes(ctx, namespace)
		if err != nil {
			return nil, err
		}
		return listing(names...)()
	}
}

var _ = Describe("An etcd cluster whose members change", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	Describe("the condition Ready", func() {
		It("[ETCD-041] is True when /health through the cluster Service answers, asked with the client certificate",
			func() {
				e := newEtcd(ctx, namespace)
				waitForNode(ctx, namespace)
				members := &fakeMembers{clusterAddress: getClusterAddress(ctx, e)}
				members.answer()

				By("not answering through the cluster Service")
				Consistently(etcdStatus(ctx, e), 3*time.Second, interval).Should(Not(haveReady(corev1.ConditionTrue)))

				By("answering through the cluster Service, and nowhere else")
				members.set(func(m *fakeMembers) { m.clusterHealthy = true })
				Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionTrue))

				// The health check that made the condition True was made through the cluster Service, with the
				// client certificate.
				calls := etcdCluster.CallsTo(etcdMethodHealth, members.clusterAddress)
				Expect(calls).NotTo(BeEmpty())
				last := calls[len(calls)-1]
				Expect(last.TLSConfig).NotTo(BeNil())
				Expect(last.TLSConfig.Certificates).To(HaveLen(1))
				clientCertificate := getSecret(ctx, namespace, "api-client-"+e.Name)
				Expect(last.TLSConfig.Certificates[0].Certificate[0]).
					To(Equal(derOf(clientCertificate.Data[corev1.TLSCertKey])))
			})

		It("[ETCD-041] is False when /health through the cluster Service does not answer with success", func() {
			e := newEtcd(ctx, namespace)
			waitForNode(ctx, namespace)
			members := &fakeMembers{clusterAddress: getClusterAddress(ctx, e), clusterHealthy: true}
			members.answer()
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionTrue))

			By("answering that the cluster is not healthy")
			members.set(func(m *fakeMembers) { m.clusterHealthy = false })
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionFalse))

			By("answering again, and then failing to answer at all")
			members.set(func(m *fakeMembers) { m.clusterHealthy = true })
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionTrue))
			etcdCluster.AnswerHealth(func(string) (bool, error) {
				return false, errors.New("the fake cluster does not answer")
			})
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionFalse))
		})
	})

	Describe("the condition MembersHealthy", func() {
		It("[ETCD-042] is True only when the member list is the members that the operator runs, and all of them answer",
			func() {
				e := newEtcd(ctx, namespace)
				node, _ := waitForNode(ctx, namespace)
				// The cluster is never healthy as a whole in this test, so that it is never ready and the operator
				// runs this one member throughout.
				members := &fakeMembers{clusterAddress: getClusterAddress(ctx, e), list: listing(node.Name)}
				members.answer()

				By("listing the one member, which answers")
				Eventually(etcdStatus(ctx, e), timeout, interval).
					Should(haveMembersHealthy(corev1.ConditionTrue, BeEmpty()))

				By("listing a member that the operator does not run")
				members.set(func(m *fakeMembers) { m.list = listing(node.Name, "stranger") })
				Eventually(etcdStatus(ctx, e), timeout, interval).
					Should(haveMembersHealthy(corev1.ConditionFalse, ContainSubstring(`"stranger"`)))

				By("listing the member again")
				members.set(func(m *fakeMembers) { m.list = listing(node.Name) })
				Eventually(etcdStatus(ctx, e), timeout, interval).
					Should(haveMembersHealthy(corev1.ConditionTrue, BeEmpty()))

				By("missing the member that the operator runs")
				members.set(func(m *fakeMembers) { m.list = listing() })
				Eventually(etcdStatus(ctx, e), timeout, interval).
					Should(haveMembersHealthy(corev1.ConditionFalse, ContainSubstring(fmt.Sprintf("%q", node.Name))))

				By("listing the member, which does not answer")
				members.set(func(m *fakeMembers) {
					m.list = listing(node.Name)
					m.silent = map[string]bool{memberURL(node.Name): true}
				})
				Eventually(etcdStatus(ctx, e), timeout, interval).
					Should(haveMembersHealthy(corev1.ConditionFalse, ContainSubstring(fmt.Sprintf("%q", node.Name))))
				Expect(etcdCluster.CallsTo(etcdMethodMemberStatus, memberURL(node.Name))).NotTo(BeEmpty())
			})
	})

	Describe("the status", func() {
		It("[ETCD-047] [ETCD-048] follows a member that becomes ready and one that stops being ready, by itself",
			func() {
				e := newEtcd(ctx, namespace)
				node, _ := waitForNode(ctx, namespace)
				Eventually(nodeStatus(ctx, node), timeout, interval).
					Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

				// The cluster answers through its Service and lists every member that the operator runs, but no
				// member is ready yet. Both conditions become True, and the operator then probes the cluster only
				// every three minutes, so that nothing but the member can change the status in the next step.
				members := &fakeMembers{
					clusterAddress: getClusterAddress(ctx, e),
					clusterHealthy: true,
					list:           listingNodes(ctx, namespace),
				}
				members.answer()
				noMemberReady := SatisfyAll(
					haveReady(corev1.ConditionTrue),
					haveMembersHealthy(corev1.ConditionTrue, BeEmpty()),
					HaveField("ReadyReplicas", int32(0)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating),
				)
				Eventually(etcdStatus(ctx, e), timeout, interval).Should(noMemberReady)

				// The cluster has been ready, so the operator replaces the first member with one built from the
				// normal template. The member that becomes ready in the next step is the new one, and only once the
				// replacement is over, so that how long the replacement takes does not count against ETCD-047.
				replacement, address := waitForReplacement(ctx, namespace, node)
				Eventually(nodeStatus(ctx, replacement), timeout, interval).
					Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))
				Consistently(etcdStatus(ctx, e), 5*time.Second, interval).Should(noMemberReady)

				By("having the member become ready")
				members.set(func(m *fakeMembers) { m.healthyMember = address })
				Eventually(etcdStatus(ctx, e), memberReadyWithin, interval).Should(SatisfyAll(
					haveReady(corev1.ConditionTrue),
					haveMembersHealthy(corev1.ConditionTrue, BeEmpty()),
					HaveField("ReadyReplicas", int32(1)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
				))

				By("having the member stop being ready, and the cluster with it")
				members.set(func(m *fakeMembers) {
					m.clusterHealthy = false
					m.healthyMember = ""
					m.list = nil
				})
				Eventually(etcdStatus(ctx, e), memberNotReadyWithin, time.Second).Should(SatisfyAll(
					haveReady(corev1.ConditionFalse),
					haveMembersHealthy(corev1.ConditionFalse, Not(BeEmpty())),
					HaveField("ReadyReplicas", int32(0)),
					HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
				))
			})
		It("[ETCD-047] shows a member that becomes ready in the conditions within 30 seconds", func() {
			e := newEtcd(ctx, namespace)
			node, _ := waitForNode(ctx, namespace)
			Eventually(nodeStatus(ctx, node), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// Once the cluster has been ready, the operator replaces the first member with one built from the normal
			// template. That replacement is over before the member becomes ready in this test, so that how long it
			// takes does not count against ETCD-047. To get it over with, the cluster answers through its Service,
			// with no member ready and without listing its members, so that the operator keeps probing it often.
			members := &fakeMembers{clusterAddress: getClusterAddress(ctx, e), clusterHealthy: true}
			members.answer()
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(haveReady(corev1.ConditionTrue))
			replacement, address := waitForReplacement(ctx, namespace, node)
			Eventually(nodeStatus(ctx, replacement), timeout, interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// The only member is not ready, so nothing answers through the cluster Service either, and the member
			// that the cluster lists does not answer a status request. The cluster has been ready, so its phase is
			// Error.
			members.set(func(m *fakeMembers) {
				m.clusterHealthy = false
				m.list = listingNodes(ctx, namespace)
				m.silent = map[string]bool{memberURL(replacement.Name): true}
			})
			noMemberReady := SatisfyAll(
				haveReady(corev1.ConditionFalse),
				haveMembersHealthy(corev1.ConditionFalse, ContainSubstring(fmt.Sprintf("%q", replacement.Name))),
				HaveField("ReadyReplicas", int32(0)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseError),
			)
			Eventually(etcdStatus(ctx, e), timeout, interval).Should(noMemberReady)
			Consistently(etcdStatus(ctx, e), 3*time.Second, interval).Should(noMemberReady)

			By("having the member become ready, and the cluster with it")
			members.set(func(m *fakeMembers) {
				m.healthyMember = address
				m.clusterHealthy = true
				m.silent = nil
			})
			Eventually(etcdStatus(ctx, e), memberReadyWithin, interval).Should(SatisfyAll(
				haveReady(corev1.ConditionTrue),
				haveMembersHealthy(corev1.ConditionTrue, BeEmpty()),
				HaveField("ReadyReplicas", int32(1)),
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
			))
		})
	})

	Describe("a missing Secret", func() {
		It("[ETCD-026] keeps members from being created until the password Secret exists, and is found within a minute",
			func() {
				newEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
					e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
						Key:                  "password",
					}
				})

				// The operator has got as far as the member, which it cannot build without the password.
				Eventually(func() ([]string, error) { return listNodes(ctx, namespace) }, timeout, interval).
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
				Expect(k8sClient.Create(ctx, &password)).To(Succeed())

				Eventually(listVirtualMachines(ctx, namespace), secretFoundWithin, interval).ShouldNot(BeEmpty())
			})
	})
})
