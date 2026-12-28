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

package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests pin the form of the conditions of an EtcdNode that decision 16 of the plan of the specification of etcd
// clusters gives them, as the running operator writes them. They claim no requirement, because the kind EtcdNode is
// internal, except ETCD-115 for its condition Ready, which the specification covers.

var _ = Describe("The conditions of an EtcdNode", func() {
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

	// haveCondition matches a status with a condition of a type, a status, and a reason, that observed the generation
	// of a node.
	haveCondition := func(
		node *kubernetesimalv1alpha1.EtcdNode,
		conditionType string,
		status metav1.ConditionStatus,
		reason string,
	) gomegatypes.GomegaMatcher {
		return HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", conditionType),
			HaveField("Status", status),
			HaveField("Reason", reason),
			HaveField("ObservedGeneration", node.Generation),
			HaveField("LastTransitionTime", Not(BeZero())),
		)))
	}

	It("report a member that is provisioned and answers as ready, and as one that has become ready", func() {
		harness.NewEtcd(ctx, namespace)
		node, address := harness.WaitForNode(ctx, namespace)
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), node)).To(Succeed())
		memberAddress := fmt.Sprintf("%s:2379", address)
		harness.EtcdCluster.AnswerHealth(func(address string) (bool, error) {
			return address == memberAddress, nil
		})

		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, metav1.ConditionTrue,
				kubernetesimalv1alpha1.EtcdNodeReasonProvisioned),
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue,
				kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).HasBecomeReady, BeTrue()),
			HaveField("Phase", kubernetesimalv1alpha1.EtcdNodePhaseRunning),
		))
	})

	It("report a member that does not answer as not ready, and not as one that has become ready", func() {
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), node)).To(Succeed())

		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, metav1.ConditionTrue,
				kubernetesimalv1alpha1.EtcdNodeReasonProvisioned),
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).HasBecomeReady, BeFalse()),
			HaveField("Phase", kubernetesimalv1alpha1.EtcdNodePhaseProvisioned),
		))
	})

	It("report a member whose machine cannot be reached as not provisioned", func() {
		harness.Machines.Answer(func(harness.CommandCall) error {
			return &ssh.ConnectError{Err: errors.New("could not dial: connection refused")}
		})
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), node)).To(Succeed())

		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(SatisfyAll(
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonProvisioningFailed),
			HaveField("Phase", kubernetesimalv1alpha1.EtcdNodePhaseCreating),
		))
	})

	It("[ETCD-115] report a member that was never set up as not ready, and say so, next to Provisioned", func() {
		harness.Machines.Answer(func(harness.CommandCall) error {
			return &ssh.ConnectError{Err: errors.New("could not dial: connection refused")}
		})
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(node), node)).To(Succeed())

		neverSetUp := SatisfyAll(
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdNodeConditionTypeReady),
				HaveField("Message", ContainSubstring("not been set up")),
			))),
			haveCondition(node, kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonProvisioningFailed),
			WithTransform((*kubernetesimalv1alpha1.EtcdNodeStatus).HasBecomeReady, BeFalse()),
			HaveField("Phase", kubernetesimalv1alpha1.EtcdNodePhaseCreating),
		)
		Eventually(harness.NodeStatus(ctx, node), harness.Timeout, harness.Interval).Should(neverSetUp)
		// Longer than the five seconds between two attempts of the set-up and between two probes, so that both writers
		// write again meanwhile, and neither takes away what the other wrote.
		Consistently(harness.NodeStatus(ctx, node), 6*time.Second, harness.Interval).
			Should(neverSetUp)
	})
})
