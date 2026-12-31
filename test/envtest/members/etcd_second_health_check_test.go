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
	"net"
	"sort"
	"strconv"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim ETCD-251 and ETCD-252 of docs/specs/etcd/spec.md against the whole operator: a ready member that
// fails one health check is shown nowhere as not ready, and one that fails two in a row is.

const (
	// memberNotReadyWithin is how soon the status shows a member that stops being ready, as ETCD-048 requires.
	memberNotReadyWithin = 5 * time.Minute
	// minimalUnchangedFor is the least time for which the status of a cluster is checked not to change after a
	// member failed one health check.
	minimalUnchangedFor = 15 * time.Second
)

// clusterView is what a user sees of an etcd cluster and its members: what ETCD-251 says does not change when a ready
// member fails one health check.
type clusterView struct {
	ReadyReplicas int32
	Phase         kubernetesimalv1alpha1.EtcdPhase
	// ReadyEndpoints are the ready addresses of the EndpointSlice of the cluster Service, sorted.
	ReadyEndpoints []string
	// Nodes are the names and UIDs of the EtcdNode objects, sorted.
	Nodes []string
	// LastTransition is the lastTransitionTime of the condition Ready of the member that the test watches.
	LastTransition metav1.Time
}

// viewOf returns what a user sees of an etcd cluster, with the condition Ready of the member of a name.
func viewOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, member string) func() (clusterView, error) {
	return func() (clusterView, error) {
		var view clusterView
		status, err := harness.EtcdStatus(ctx, e)()
		if err != nil {
			return view, err
		}
		view.ReadyReplicas, view.Phase = status.ReadyReplicas, status.Phase
		endpoints, err := clusterEndpoints(ctx, e)()
		if err != nil {
			return view, err
		}
		view.ReadyEndpoints = readyAddresses(endpoints)
		sort.Strings(view.ReadyEndpoints)
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(e.Namespace)); err != nil {
			return view, err
		}
		for i := range nodes.Items {
			node := &nodes.Items[i]
			view.Nodes = append(view.Nodes, node.Name+"/"+string(node.UID))
			if node.Name != member {
				continue
			}
			ready := meta.FindStatusCondition(node.Status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
			if ready == nil {
				return view, fmt.Errorf("the EtcdNode %s has no condition Ready", member)
			}
			view.LastTransition = ready.LastTransitionTime
		}
		sort.Strings(view.Nodes)
		return view, nil
	}
}

// healthAddressOf returns the address at which the operator asks the member of an EtcdNode for its health: the
// cluster address of its peer Service, with the port named etcd.
func healthAddressOf(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) string {
	var address string
	EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.EtcdNode
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current); err != nil {
			return err
		}
		if current.Status.PeerServiceRef == nil {
			return fmt.Errorf("the EtcdNode %s names no peer Service", node.Name)
		}
		var service corev1.Service
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{
			Namespace: node.Namespace, Name: current.Status.PeerServiceRef.Name,
		}, &service); err != nil {
			return err
		}
		for _, port := range service.Spec.Ports {
			if port.Name == "etcd" {
				address = net.JoinHostPort(service.Spec.ClusterIP, strconv.Itoa(int(port.Port)))
				return nil
			}
		}
		return fmt.Errorf("the peer Service %s has no port named etcd", service.Name)
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return address
}

var _ = Describe("A ready etcd member that fails a health check", func() {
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

	It("[ETCD-251] [ETCD-252] is shown nowhere as not ready after one failure, and is not ready after two", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))

		var nodes kubernetesimalv1alpha1.EtcdNodeList
		Expect(harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(Succeed())
		Expect(nodes.Items).To(HaveLen(3))
		node := &nodes.Items[0]
		address := healthAddressOf(ctx, node)
		view := viewOf(ctx, e, node.Name)
		added, removed, deleted := len(m.Added()), m.RemovedThroughTheCluster(), len(m.DeletedMachines())

		settled, err := view()
		Expect(err).NotTo(HaveOccurred())
		Expect(settled.ReadyReplicas).To(Equal(int32(3)))
		Expect(settled.ReadyEndpoints).To(HaveLen(3))
		Expect(settled.Nodes).To(HaveLen(3))

		By("having the member fail two health checks in a row, and restarting the operator so that it asks every " +
			"member once")
		harness.EtcdCluster.FailHealth(address, 2)
		restarted := time.Now()
		harness.RestartManager()
		var notReady clusterView
		Eventually(func() (clusterView, error) {
			var err error
			notReady, err = view()
			return notReady, err
		}, memberNotReadyWithin, harness.Interval).Should(SatisfyAll(
			HaveField("ReadyReplicas", int32(2)),
			HaveField("ReadyEndpoints", HaveLen(2)),
		))
		shownAfter := time.Since(restarted)
		Expect(harness.EtcdCluster.HealthFailuresLeft(address)).To(BeZero(),
			"the member was found not ready before it had failed two health checks")
		Expect(notReady.ReadyEndpoints).To(HaveLen(2))
		for _, ready := range notReady.ReadyEndpoints {
			Expect(settled.ReadyEndpoints).To(ContainElement(ready))
		}

		By("having the member answer the next health check")
		Eventually(view, harness.Timeout, harness.Interval).Should(SatisfyAll(
			HaveField("ReadyReplicas", int32(3)),
			HaveField("ReadyEndpoints", Equal(settled.ReadyEndpoints)),
			HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
		))
		// The member became ready again, so its condition has a new lastTransitionTime.
		recovered, err := view()
		Expect(err).NotTo(HaveOccurred())
		Expect(recovered.Nodes).To(Equal(settled.Nodes))

		By("having the member fail one health check, and restarting the operator so that it asks every member once")
		unchangedFor := max(2*shownAfter, minimalUnchangedFor)
		checks := len(harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, address))
		harness.EtcdCluster.FailHealth(address, 1)
		harness.RestartManager()
		Consistently(view, unchangedFor, harness.Interval).Should(Equal(recovered),
			"the status changed within %v, which is twice the time in which it showed two failures", unchangedFor)
		Expect(harness.EtcdCluster.HealthFailuresLeft(address)).To(BeZero(), "the member did not fail a health check")
		Expect(len(harness.EtcdCluster.CallsTo(harness.EtcdMethodHealth, address))).To(
			BeNumerically(">=", checks+2), "the member was not asked a second time after it failed")

		Expect(m.Added()).To(HaveLen(added), "a member was added")
		Expect(m.RemovedThroughTheCluster()).To(Equal(removed), "a member was removed")
		Expect(m.DeletedMachines()).To(HaveLen(deleted), "a virtual machine was deleted")
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
