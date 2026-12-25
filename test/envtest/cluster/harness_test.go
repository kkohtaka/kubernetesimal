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
	"errors"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

var _ = Describe("The operator in envtest", func() {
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

	Describe("reaching a virtual machine", func() {
		It("runs the start script on the machine of the first member, with the SSH key of the cluster", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)

			Eventually(
				func() []harness.CommandCall { return harness.Machines.CallsTo(address) },
				harness.Timeout,
				harness.Interval,
			).
				ShouldNot(BeEmpty())
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			var keyPair corev1.Secret
			Expect(harness.K8sClient.Get(
				ctx,
				types.NamespacedName{Namespace: namespace, Name: "ssh-keypair-" + e.Name},
				&keyPair,
			)).To(Succeed())

			// The operator may run the script more than once: see the note on commands.
			calls := harness.Machines.CallsTo(address)
			Expect(harness.Commands(calls)).To(HaveEach(harness.SetupCommand))
			for _, call := range calls {
				Expect(call.Port).To(Equal(22))
				Expect(call.PrivateKey).To(Equal(keyPair.Data[corev1.SSHAuthPrivateKey]))
			}
		})

		It("runs nothing on a machine before KubeVirt reports it as running", func() {
			harness.KubeVirt.Hold(namespace)
			harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)

			Consistently(
				func() []harness.CommandCall { return harness.Machines.CallsTo(address) },
				3*time.Second,
				harness.Interval,
			).
				Should(BeEmpty())
			Expect(harness.NodeStatus(ctx, node)()).
				To(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeFalse()))

			Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())

			Eventually(
				func() []string { return harness.Commands(harness.Machines.CallsTo(address)) },
				harness.Timeout,
				harness.Interval,
			).
				Should(SatisfyAll(Not(BeEmpty()), HaveEach(harness.SetupCommand)))
		})

		It("tries again when the machine cannot be reached, and says so in the status", func() {
			harness.Machines.Answer(func(harness.CommandCall) error {
				return &ssh.ConnectError{Err: errors.New("could not dial: connection refused")}
			})
			harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)

			Eventually(func() int { return len(harness.Machines.CallsTo(address)) }, harness.Timeout, harness.Interval).
				Should(BeNumerically(">=", 2))

			status, err := harness.NodeStatus(ctx, node)()
			Expect(err).NotTo(HaveOccurred())
			Expect(status.IsProvisioned()).To(BeFalse())
			Expect(status.Conditions).To(ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned),
				HaveField("Status", metav1.ConditionFalse),
				HaveField("Message", "waiting for an SSH port of an etcd member prepared: "+
					"could not dial: connection refused"),
			)))

			harness.Machines.Answer(nil)

			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))
		})

		It("reports a command that ran and failed in the status", func() {
			harness.Machines.Answer(func(harness.CommandCall) error {
				return errors.New("unable to complete a command: Process exited with status 1")
			})
			harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)

			Eventually(
				func() []harness.CommandCall { return harness.Machines.CallsTo(address) },
				harness.Timeout,
				harness.Interval,
			).
				ShouldNot(BeEmpty())
			Eventually(
				harness.NodeStatus(ctx, node),
				harness.Timeout,
				harness.Interval,
			).Should(HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned),
				HaveField("Status", metav1.ConditionFalse),
				HaveField("Message", "unable to complete a command: Process exited with status 1"),
			))))
		})

		// Deleting the Etcd object does not ask the members to leave, as ETCD-071 requires, so the member is
		// removed on its own here.
		It("runs the leave script on the machine of a member when its EtcdNode is deleted", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

			// The cluster lets the member leave, so that nothing but the machine decides what happens.
			cluster := harness.GetClusterAddress(ctx, e)
			harness.EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
				if address != cluster {
					return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
				}
				return []etcdclient.Member{{ID: 1, Name: node.Name}}, nil
			})
			harness.EtcdCluster.AnswerMemberRemove(func(string, uint64) error { return nil })

			Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())

			Eventually(
				func() []string { return harness.Commands(harness.Machines.CallsTo(address)) },
				harness.Timeout,
				harness.Interval,
			).
				Should(ContainElement(harness.LeaveScript))
			ran := harness.Commands(harness.Machines.CallsTo(address))
			Expect(ran[len(ran)-1]).To(Equal(harness.LeaveScript))
			Expect(ran[:len(ran)-1]).To(SatisfyAll(Not(BeEmpty()), HaveEach(harness.SetupCommand)))
			Eventually(func() bool {
				var vmi kubevirtv1.VirtualMachineInstance
				err := harness.K8sClient.Get(
					ctx,
					types.NamespacedName{Namespace: namespace, Name: node.Status.VirtualMachineInstanceRef.Name},
					&vmi,
				)
				return apierrors.IsNotFound(err)
			}, harness.Timeout, harness.Interval).Should(BeTrue())
		})
	})

	Describe("reaching etcd", func() {
		// clusterAddress returns the address of the cluster Service, which is where the operator reaches the cluster.
		clusterAddress := func(e *kubernetesimalv1alpha1.Etcd) string {
			var service corev1.Service
			Eventually(func() (string, error) {
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
				return service.Spec.ClusterIP, err
			}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
			return fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
		}

		It("reports a member and its cluster as not ready when etcd does not answer", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)

			Eventually(func() []harness.EtcdCall {
				return harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, memberAddress)
			}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
			Eventually(
				harness.NodeStatus(ctx, node),
				harness.Timeout,
				harness.Interval,
			).Should(HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
				HaveField("Status", metav1.ConditionFalse),
			))))

			Eventually(func() []harness.EtcdCall {
				return harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, clusterAddress(e))
			}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(HaveField("Conditions", ContainElements(
				SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
					HaveField("Status", metav1.ConditionFalse),
				),
				SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Message", "unable to list etcd members: the fake cluster does not answer"),
				),
			)))
		})

		It("reports a member and its cluster as ready when etcd answers, and asks with the client certificate", func() {
			e := harness.NewEtcd(ctx, namespace)
			node, address := harness.WaitForNode(ctx, namespace)
			memberAddress := fmt.Sprintf("%s:2379", address)
			memberURL := fmt.Sprintf("https://%s", memberAddress)
			cluster := clusterAddress(e)

			// The member answers first, and the cluster only when the member is ready. Once the cluster has been
			// ready, the operator adds a second EtcdNode, and the member list below would no longer match.
			harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
				return address == memberAddress, nil
			})
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))

			harness.EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
				if address != cluster {
					return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
				}
				return []etcdclient.Member{{Name: node.Name, ClientURLs: []string{memberURL}}}, nil
			})
			harness.EtcdCluster.AnswerMemberStatus(func(clientURL string) error {
				if clientURL != memberURL {
					return errors.New("the fake member does not answer")
				}
				return nil
			})
			harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
				return address == memberAddress || address == cluster, nil
			})

			Eventually(
				harness.EtcdStatus(ctx, e),
				harness.Timeout,
				harness.Interval,
			).Should(HaveField("Conditions", ContainElements(
				SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady),
					HaveField("Status", metav1.ConditionTrue),
				),
				SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
					HaveField("Status", metav1.ConditionTrue),
				),
			)))

			var clientCertificate corev1.Secret
			Expect(harness.K8sClient.Get(
				ctx,
				types.NamespacedName{Namespace: namespace, Name: "api-client-" + e.Name},
				&clientCertificate,
			)).To(Succeed())

			for _, calls := range [][]harness.EtcdCall{
				harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, memberAddress),
				harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, cluster),
				harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberList, cluster),
				harness.EtcdCluster.CallsTo(harness.EtcdMethodMemberStatus, memberURL),
			} {
				Expect(calls).NotTo(BeEmpty())
				last := calls[len(calls)-1]
				Expect(last.TLSConfig).NotTo(BeNil())
				Expect(last.TLSConfig.Certificates).To(HaveLen(1))
				Expect(last.TLSConfig.Certificates[0].Certificate[0]).
					To(Equal(harness.DerOf(clientCertificate.Data[corev1.TLSCertKey])))
			}
		})
	})
})
