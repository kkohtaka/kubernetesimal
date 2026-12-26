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
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 5 of its plan is about: where the cluster
// Service sends its clients. ETCD-031, that a client reaches a ready member through it, needs a real network and is
// claimed by the end-to-end tests of step 6. What envtest can show of it is that the Service is backed by addresses
// that Kubernetes routes, which the first test below checks.

// endpoint is one address that the cluster Service sends clients to, as its EndpointSlices list it.
type endpoint struct {
	Address string
	Port    int32
	Ready   bool
}

// clusterEndpoints returns the endpoints of the cluster Service of an Etcd object: every address of every
// EndpointSlice of the Service, combined with every port of that slice that is named etcd.
func clusterEndpoints(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]endpoint, error) {
	return func() ([]endpoint, error) {
		var slices discoveryv1.EndpointSliceList
		if err := harness.K8sClient.List(
			ctx,
			&slices,
			client.InNamespace(e.Namespace),
			client.MatchingLabels{discoveryv1.LabelServiceName: e.Name},
		); err != nil {
			return nil, err
		}
		var endpoints []endpoint
		for _, slice := range slices.Items {
			for _, port := range slice.Ports {
				if port.Name == nil || *port.Name != "etcd" || port.Port == nil {
					continue
				}
				for _, ep := range slice.Endpoints {
					ready := ep.Conditions.Ready != nil && *ep.Conditions.Ready
					for _, address := range ep.Addresses {
						endpoints = append(endpoints, endpoint{Address: address, Port: *port.Port, Ready: ready})
					}
				}
			}
		}
		return endpoints, nil
	}
}

// readyAddresses returns the addresses of the endpoints that are ready.
func readyAddresses(endpoints []endpoint) []string {
	var addresses []string
	for _, ep := range endpoints {
		if ep.Ready {
			addresses = append(addresses, ep.Address)
		}
	}
	return addresses
}

// reconciledEndpoints asks the operator to reconcile an Etcd object, and returns the endpoints of its cluster
// service. See ReconciledStatus for why the test has to ask.
func reconciledEndpoints(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]endpoint, error) {
	return func() ([]endpoint, error) {
		if _, err := harness.ReconciledStatus(ctx, e)(); err != nil {
			return nil, err
		}
		return clusterEndpoints(ctx, e)()
	}
}

// machineAddress waits until KubeVirt reports the address of the virtual machine of an EtcdNode, and returns it.
func machineAddress(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) string {
	var address string
	EventuallyWithOffset(1, func() string {
		address = harness.AddressOf(harness.GetVirtualMachine(ctx, node))
		return address
	}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty())
	return address
}

var _ = Describe("The cluster Service of an etcd cluster", func() {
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

	It("sends clients to the address of a ready member's virtual machine, on port 2379, and not to a Service", func() {
		e := harness.NewEtcd(ctx, namespace)
		node, peerAddress := harness.WaitForNode(ctx, namespace)
		vmAddress := machineAddress(ctx, node)

		harness.AnswerForMember(fmt.Sprintf("%s:2379", peerAddress))
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))

		Eventually(reconciledEndpoints(ctx, e), harness.Timeout, time.Second).
			Should(ConsistOf(endpoint{Address: vmAddress, Port: 2379, Ready: true}))

		// Kubernetes does not route to the cluster address of another Service through an endpoint.
		var services corev1.ServiceList
		Expect(harness.K8sClient.List(ctx, &services, client.InNamespace(namespace))).To(Succeed())
		Expect(services.Items).NotTo(BeEmpty())
		for _, service := range services.Items {
			Expect(service.Spec.ClusterIPs).NotTo(ContainElement(vmAddress))
		}
	})

	It("[ETCD-032] sends no new clients to a member that is not ready, or that is being removed", func() {
		e := harness.NewEtcd(ctx, namespace)
		node, peerAddress := harness.WaitForNode(ctx, namespace)
		vmAddress := machineAddress(ctx, node)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsProvisioned, BeTrue()))

		By("having a member that is not ready")
		Eventually(reconciledEndpoints(ctx, e), harness.Timeout, time.Second).
			Should(ContainElement(endpoint{Address: vmAddress, Port: 2379, Ready: false}))
		Consistently(reconciledEndpoints(ctx, e), 3*time.Second, time.Second).
			Should(WithTransform(readyAddresses, BeEmpty()))

		By("having the member ready")
		harness.AnswerForMember(fmt.Sprintf("%s:2379", peerAddress))
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
		Eventually(reconciledEndpoints(ctx, e), harness.Timeout, time.Second).
			Should(WithTransform(readyAddresses, ConsistOf(vmAddress)))

		By("removing the member, which stays while its virtual machine is not gone")
		// A finalizer keeps the virtual machine, and so the member, from going.
		var vmi kubevirtv1.VirtualMachineInstance
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{
			Namespace: namespace, Name: node.Status.VirtualMachineInstanceRef.Name,
		}, &vmi)).To(Succeed())
		controllerutil.AddFinalizer(&vmi, "test.kubernetesimal.kkohtaka.org/keep")
		Expect(harness.K8sClient.Update(ctx, &vmi)).To(Succeed())
		DeferCleanup(func() {
			var current kubevirtv1.VirtualMachineInstance
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&vmi), &current); err == nil {
				controllerutil.RemoveFinalizer(&current, "test.kubernetesimal.kkohtaka.org/keep")
				_ = harness.K8sClient.Update(ctx, &current)
			}
		})
		Expect(harness.K8sClient.Delete(ctx, node)).To(Succeed())
		Eventually(func() (bool, error) {
			var current kubevirtv1.VirtualMachineInstance
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&vmi), &current); err != nil {
				return false, err
			}
			return current.DeletionTimestamp != nil, nil
		}, harness.Timeout, harness.Interval).Should(BeTrue(), "the virtual machine is not being deleted")
		var removed kubernetesimalv1alpha1.EtcdNode
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &removed)).To(Succeed())
		Expect(removed.DeletionTimestamp).NotTo(BeNil())

		Eventually(reconciledEndpoints(ctx, e), harness.Timeout, time.Second).
			Should(WithTransform(readyAddresses, Not(ContainElement(vmAddress))))
		Consistently(reconciledEndpoints(ctx, e), 3*time.Second, time.Second).
			Should(WithTransform(readyAddresses, Not(ContainElement(vmAddress))))
	})

	It("[ETCD-035] lists a ready member again, by itself, once its virtual machine reports an address again", func() {
		e := harness.NewEtcd(ctx, namespace)
		node, peerAddress := harness.WaitForNode(ctx, namespace)
		vmAddress := machineAddress(ctx, node)

		By("listing the member as a ready endpoint within 30 seconds after it becomes ready")
		harness.AnswerForMember(fmt.Sprintf("%s:2379", peerAddress))
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
		Eventually(clusterEndpoints(ctx, e), endpointListedWithin, time.Second).
			Should(ConsistOf(endpoint{Address: vmAddress, Port: 2379, Ready: true}))

		// From here on, only the status of the VirtualMachineInstance changes. The test checks that neither the Etcd
		// object nor the EtcdNode changes meanwhile, so that no event of theirs can explain the updates. The readiness
		// of the member is still being written to them after the endpoint is listed: the EtcdNode gets the phase
		// Running, and the Etcd object the ready replica, each in a pass of its own that can come seconds later.
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
			Should(HaveField("Phase", kubernetesimalv1alpha1.EtcdNodePhaseRunning))
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(HaveField("ReadyReplicas", int32(1)))
		versions, err := resourceVersions(ctx, e, node)()
		Expect(err).NotTo(HaveOccurred())
		Consistently(resourceVersions(ctx, e, node), 3*time.Second, time.Second).Should(Equal(versions))

		By("removing the member while its virtual machine reports no address")
		setMachineAddress(ctx, node, "")
		Eventually(clusterEndpoints(ctx, e), endpointListedWithin, time.Second).Should(BeEmpty())

		By("listing the member again within 30 seconds once the address is back")
		setMachineAddress(ctx, node, vmAddress)
		Eventually(clusterEndpoints(ctx, e), endpointListedWithin, time.Second).
			Should(ConsistOf(endpoint{Address: vmAddress, Port: 2379, Ready: true}))

		By("listing the member with a different address within 30 seconds")
		const otherAddress = "10.245.0.1"
		setMachineAddress(ctx, node, otherAddress)
		Eventually(clusterEndpoints(ctx, e), endpointListedWithin, time.Second).
			Should(ConsistOf(endpoint{Address: otherAddress, Port: 2379, Ready: true}))

		Expect(resourceVersions(ctx, e, node)()).To(Equal(versions))
	})

	It("[ETCD-034] reaches only its own members, and describes only them, when another namespace has its name", func() {
		const name = "etcd"
		other := harness.NewNamespace(ctx)
		named := func(e *kubernetesimalv1alpha1.Etcd) { e.Name = name }

		type cluster struct {
			etcd      *kubernetesimalv1alpha1.Etcd
			node      *kubernetesimalv1alpha1.EtcdNode
			vmAddress string
		}
		var clusters []cluster
		for _, ns := range []string{namespace, other} {
			e := harness.NewEtcd(ctx, ns, named)
			node, peerAddress := harness.WaitForNode(ctx, ns)
			vmAddress := machineAddress(ctx, node)
			memberAddress := fmt.Sprintf("%s:2379", peerAddress)

			harness.AnswerForMember(memberAddress)
			Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).
				Should(WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).IsReady, BeTrue()))
			clusters = append(clusters, cluster{etcd: e, node: node, vmAddress: vmAddress})
		}
		Expect(clusters[0].vmAddress).NotTo(Equal(clusters[1].vmAddress))

		By("sending the clients of each cluster Service to its own member only")
		for _, c := range clusters {
			Eventually(reconciledEndpoints(ctx, c.etcd), harness.Timeout, time.Second).
				Should(ConsistOf(endpoint{Address: c.vmAddress, Port: 2379, Ready: true}))
		}

		By("describing only its own members in the status of each object")
		// Both clusters answer: each member list holds the one member of its own cluster.
		memberAddresses, clusterAddresses := map[string]string{}, map[string]string{}
		for _, c := range clusters {
			var service corev1.Service
			Expect(harness.K8sClient.Get(
				ctx,
				types.NamespacedName{Namespace: c.node.Namespace, Name: c.node.Status.PeerServiceRef.Name},
				&service,
			)).To(Succeed())
			memberAddresses[c.node.Namespace] = fmt.Sprintf("%s:2379", service.Spec.ClusterIP)
			clusterAddresses[c.node.Namespace] = harness.GetClusterAddress(ctx, c.etcd)
		}
		answerForClusters(map[string]clusterAnswer{
			namespace: {node: clusters[0].node, member: memberAddresses[namespace], cluster: clusterAddresses[namespace]},
			other:     {node: clusters[1].node, member: memberAddresses[other], cluster: clusterAddresses[other]},
		})

		for _, c := range clusters {
			Eventually(harness.ReconciledStatus(ctx, c.etcd), harness.Timeout, time.Second).Should(SatisfyAll(
				HaveField("ReadyReplicas", int32(1)),
				HaveField("Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
					HaveField("Status", metav1.ConditionTrue),
				))),
			))
		}
	})
})

// clusterAnswer is what the fake etcd answers for one cluster of one member: the member's own health check, the
// health check through the cluster Service, and a member list through the cluster Service that holds the member.
type clusterAnswer struct {
	node    *kubernetesimalv1alpha1.EtcdNode
	member  string
	cluster string
}

// answerForClusters makes the fake etcd answer for several clusters of one member each, as answerForCluster does for
// one. Every cluster only answers at its own addresses.
func answerForClusters(answers map[string]clusterAnswer) {
	harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
		for _, a := range answers {
			if address == a.member || address == a.cluster {
				return true, nil
			}
		}
		return false, nil
	})
	harness.EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		for _, a := range answers {
			if address == a.cluster {
				return []etcdclient.Member{{Name: a.node.Name, ClientURLs: []string{"https://" + a.member}}}, nil
			}
		}
		return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
	})
	harness.EtcdCluster.AnswerMemberStatus(func(clientURL string) error {
		for _, a := range answers {
			if clientURL == "https://"+a.member {
				return nil
			}
		}
		return errors.New("the fake member does not answer")
	})
}

// endpointListedWithin is how soon the EndpointSlice of the cluster Service lists a ready member, as ETCD-035
// requires.
const endpointListedWithin = 30 * time.Second

// resourceVersions returns the resource versions of an Etcd object and of an EtcdNode, in this order.
func resourceVersions(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
	node *kubernetesimalv1alpha1.EtcdNode,
) func() ([]string, error) {
	return func() ([]string, error) {
		var (
			currentEtcd kubernetesimalv1alpha1.Etcd
			currentNode kubernetesimalv1alpha1.EtcdNode
		)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &currentEtcd); err != nil {
			return nil, err
		}
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &currentNode); err != nil {
			return nil, err
		}
		return []string{currentEtcd.ResourceVersion, currentNode.ResourceVersion}, nil
	}
}

// setMachineAddress makes the VirtualMachineInstance of an EtcdNode report one IPv4 address, as KubeVirt does, or
// none when the address is empty.
func setMachineAddress(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode, address string) {
	EventuallyWithOffset(1, func() error {
		vmi := harness.GetVirtualMachine(ctx, node)
		iface := kubevirtv1.VirtualMachineInstanceNetworkInterface{Name: "default"}
		if address != "" {
			iface.IP, iface.IPs = address, []string{address}
		}
		vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{iface}
		return harness.K8sClient.Update(ctx, vmi)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}
