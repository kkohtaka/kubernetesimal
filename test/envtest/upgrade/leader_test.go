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

package upgrade

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	coordinationv1 "k8s.io/api/coordination/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This test claims UPG-004 of docs/specs/upgrade/spec.md with two operators that run with the leader election of
// main.go, as the Pod of the operator of the previous release and the Pod of the new release do during an upgrade:
// the new one starts while the old one holds the Lease, and the old one stops without giving the Lease up. Both run
// the controllers of this checkout. The test end to end (TestOperatorUpgrade) watches the Lease between two real
// releases, and sees the writes of the new Pod only in its log.

// leaseExpiresWithin is how long the second operator may wait for the Lease once the first has stopped: the lease
// duration of controller-runtime, 15 seconds, and its retry period, with room for a slow API server.
const leaseExpiresWithin = time.Minute

// standbyFor is how long the test watches the second operator while the first holds the Lease.
const standbyFor = 10 * time.Second

var _ = Describe("Two operators during an upgrade", Serial, func() {
	It("[UPG-004] never change objects both: the Lease names one holder at a time, and an operator changes "+
		"nothing before it holds the Lease", func() {
		ctx := context.Background()
		upgradeFrom(ctx, layersNone)
		leaseNamespace := harness.NewNamespace(ctx)

		var previous, next *harness.ElectingOperator
		DeferCleanup(func() {
			for _, o := range []*harness.ElectingOperator{previous, next} {
				if o != nil && o.StoppedAt().IsZero() {
					o.Stop()
				}
			}
			harness.StartManager()
		})

		before, err := machinesOf(ctx, layersNone)()
		Expect(err).NotTo(HaveOccurred())

		By("starting the operator that plays the previous release")
		previous = harness.StartElectingOperator(leaseNamespace)
		Eventually(previous.ElectedAt, leaseExpiresWithin, harness.Interval).ShouldNot(BeZero())
		Eventually(conditionsObserved(ctx, layersNone), settleWithin, harness.Interval).Should(Succeed())

		By("starting the operator that plays the new release, and changing an object while the first holds the Lease")
		next = harness.StartElectingOperator(leaseNamespace)
		var pool kubernetesimalv1alpha1.NodePool
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersNone, Name: "workers"}, &pool)).
			To(Succeed())
		harness.Change(ctx, harness.K8sClient, &pool, func() { pool.Spec.Replicas = ptr.To[int32](2) })
		Consistently(func(g Gomega) {
			g.Expect(next.ElectedAt()).To(BeZero(), "both operators hold the Lease")
			g.Expect(next.Writes()).To(BeEmpty(), "the second operator changed objects without the Lease")
		}, standbyFor, harness.Interval).Should(Succeed())
		Expect(previous.Writes()).NotTo(BeEmpty(), "the operator that holds the Lease did not act on the change")

		By("stopping the first operator without giving the Lease up, as the Pod of the previous release stops")
		previous.Stop()
		commands := len(harness.Machines.Calls())
		workloadCalls := len(harness.WorkloadClusters.Calls())
		Eventually(next.ElectedAt, leaseExpiresWithin, harness.Interval).ShouldNot(BeZero())
		elected := next.ElectedAt()
		GinkgoWriter.Printf("the second operator held the Lease %s after the first stopped\n",
			elected.Sub(previous.StoppedAt()))

		By("checking that each operator changed objects only while it held the Lease")
		for _, w := range previous.Writes() {
			Expect(w.At).To(BeTemporally(">=", previous.ElectedAt()), "%s before the first held the Lease", w.What)
		}
		Eventually(next.Writes, settleWithin, harness.Interval).ShouldNot(BeEmpty(),
			"the operator that holds the Lease does not act")
		for _, w := range next.Writes() {
			Expect(w.At).To(BeTemporally(">=", elected), "%s before the second held the Lease", w.What)
		}
		// The fakes of the machines and the workload clusters are shared by both operators. Between the stop of the
		// first and the election of the second, no operator held the Lease, and none was to change anything.
		for _, call := range harness.Machines.Calls()[commands:] {
			Expect(call.At).To(BeTemporally(">=", elected), "the command %s on %s without the Lease", call.Command,
				call.Address)
		}
		for _, call := range harness.WorkloadClusters.Calls()[workloadCalls:] {
			if call.Object != "" {
				Expect(call.At).To(BeTemporally(">=", elected), "the write of %s to a workload cluster without the "+
					"Lease", call.Object)
			}
		}

		// Neither operator replaced a set of the previous release.
		after, err := machinesOf(ctx, layersNone)()
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Sets).To(HaveLen(len(before.Sets)), "a set was created")
		for key, s := range before.Sets {
			Expect(after.Sets).To(HaveKeyWithValue(key, HaveField("UID", s.UID)))
		}

		var lease coordinationv1.Lease
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{
			Namespace: leaseNamespace, Name: harness.OperatorLeaderElectionID,
		}, &lease)).To(Succeed())
		Expect(lease.Spec.HolderIdentity).NotTo(BeNil())
		Expect(lease.Spec.LeaseTransitions).To(HaveValue(BeEquivalentTo(1)),
			"the Lease changed its holder once, from the first operator to the second")
	})
})
