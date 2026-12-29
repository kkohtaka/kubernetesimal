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

package clusters

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about objects with expected names that the operator
// does not own, CLUSTER-100 to CLUSTER-102. Each test creates an object under a name that the operator is going to
// use, before the Cluster object, and without an owner reference. The controller of the object's own kind runs as for
// any object of that kind, so the tests look at what the Cluster object must leave alone: the specification, the
// metadata, and whether the field manager of the Cluster controller wrote anything.

var _ = Describe("An object with an expected name that the Cluster object does not own", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	// Each entry names the object in the way, and the children that the operator does create meanwhile and does not
	// create meanwhile (CLUSTER-101).
	entries := []struct {
		in       string
		created  []string
		heldBack []string
	}{
		{in: "Etcd", created: nil, heldBack: []string{"ControlPlane", "NodePool a", "NodePool b"}},
		{in: "ControlPlane", created: []string{"Etcd"}, heldBack: []string{"NodePool a", "NodePool b"}},
		{in: "NodePool a", created: []string{"Etcd", "ControlPlane", "NodePool b"}, heldBack: []string{"NodePool a"}},
	}
	childOf := func(cluster string, which string) child {
		switch which {
		case "Etcd", "ControlPlane":
			return child{which, cluster}
		case "NodePool a":
			return child{"NodePool", cluster + "-a"}
		case "NodePool b":
			return child{"NodePool", cluster + "-b"}
		}
		Fail("unknown child " + which)
		return child{}
	}

	for _, entry := range entries {
		It(fmt.Sprintf("[CLUSTER-100] [CLUSTER-101] [CLUSTER-102] is left as it is when it is the %s, holds back what "+
			"needs it, and is reported until it is gone", entry.in), func() {
			const name = "held"
			in := childOf(name, entry.in)
			foreign := foreignChild(ctx, namespace, in)
			before, err := stateOf(ctx, foreign)()
			Expect(err).NotTo(HaveOccurred())

			cluster := newCluster(ctx, namespace, name, withPools(pool("a", 0), pool("b", 0)))

			By("reporting the object in the condition NameConflict and in an event")
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(in)))
			Eventually(nameConflictEvents(ctx, cluster), within, harness.Interval).
				Should(ConsistOf(naming(in)))

			By("creating the children that do not need the object")
			for _, which := range entry.created {
				Eventually(ownedChild(ctx, cluster, childOf(name, which)), within, harness.Interval).
					ShouldNot(BeNil(), "%s", which)
			}

			By("leaving the object as it is, and creating nothing that needs it")
			Consistently(stateOf(ctx, foreign), noProgressFor, harness.Interval).Should(SatisfyAll(
				HaveField("Generation", before.Generation),
				HaveField("Spec", before.Spec),
				HaveField("Labels", before.Labels),
				HaveField("Annotations", before.Annotations),
				HaveField("OwnerReferences", BeEmpty()),
				HaveField("ClusterWrites", BeEmpty()),
			))
			for _, which := range entry.heldBack {
				if which == entry.in {
					continue
				}
				Expect(exists(ctx, namespace, childOf(name, which))()).To(BeFalse(), "%s", which)
			}
			Expect(clusterStatus(ctx, cluster)()).To(haveNameConflict(metav1.ConditionTrue, naming(in)))

			By("going on within one minute after the object is gone")
			remove(ctx, foreign)
			waitForChildren(ctx, cluster)
			Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))
			Expect(nameConflictEvents(ctx, cluster)()).To(HaveLen(1))
		})
	}

	It("[CLUSTER-102] is named first in the order Etcd, ControlPlane, and the entries of spec.nodePools, with an "+
		"event each time the condition names another one", func() {
		const name = "order"
		cluster := clusterObject(namespace, name, withPools(pool("first", 0), pool("second", 0)))
		controlPlane := foreignChild(ctx, namespace, child{"ControlPlane", name})
		second := foreignChild(ctx, namespace, child{"NodePool", name + "-second"})
		first := foreignChild(ctx, namespace, child{"NodePool", name + "-first"})
		Expect(harness.K8sClient.Create(ctx, cluster)).To(Succeed())

		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"ControlPlane", name})))

		remove(ctx, controlPlane)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"NodePool", name + "-first"})))

		remove(ctx, first)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"NodePool", name + "-second"})))

		remove(ctx, second)
		Eventually(clusterStatus(ctx, cluster), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))
		waitForChildren(ctx, cluster)

		Expect(nameConflictEvents(ctx, cluster)()).To(ConsistOf(
			naming(child{"ControlPlane", name}),
			naming(child{"NodePool", name + "-first"}),
			naming(child{"NodePool", name + "-second"}),
		))
	})

	It("[CLUSTER-102] gives no condition NameConflict to a Cluster object that never had one", func() {
		cluster := newCluster(ctx, namespace, "clean")
		waitForChildren(ctx, cluster)
		Consistently(clusterStatus(ctx, cluster), noProgressFor, harness.Interval).Should(haveNoNameConflict())
		Expect(nameConflictEvents(ctx, cluster)()).To(BeEmpty())
	})

	It("[CLUSTER-101] does not hold up the pools of another Cluster object of the namespace", func() {
		foreign := foreignChild(ctx, namespace, child{"NodePool", "one-workers"})
		held := newCluster(ctx, namespace, "one")
		free := newCluster(ctx, namespace, "two")

		waitForChildren(ctx, free)
		Eventually(clusterStatus(ctx, held), within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(child{"NodePool", "one-workers"})))
		Expect(clusterStatus(ctx, free)()).To(haveNoNameConflict())

		remove(ctx, foreign)
		waitForChildren(ctx, held)
	})
})
