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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This spec claims NP-145 of docs/specs/nodepool/spec.md for the objects that the previous release stored. The
// previous release checked an image for the exact version of the control plane. Its stored nodes all passed the check,
// so the spec changes one of them into a node that failed it, as the previous release wrote such a node: ImageChecked
// False with the reason ImageCheckFailed and the message of its check, Ready False, no Joined condition, and no Node
// object in the workload cluster. The kubelet and kubeadm that the message names are of the previous minor version,
// which the check of this checkout accepts.

// failedBefore is the message of the condition ImageChecked of a node that failed the check of the previous release
// for a control plane at apiServerVersion, with a kubelet and a kubeadm of the previous minor version.
const failedBefore = "the image failed the check: kubelet: kubelet --version reports Kubernetes v1.36.4, not " +
	"Kubernetes v1.37.0; kubeadm: kubeadm version reports v1.36.4, not v1.37.0"

// failNode returns a change of the stored objects that makes the first stored WorkerNode a node that failed the check
// of the previous release, and returns its name in the string it is given.
func failNode(name *string) func(*storedObjects) {
	return func(stored *storedObjects) {
		for i := range stored.management {
			obj := &stored.management[i]
			if obj.GetKind() != "WorkerNode" {
				continue
			}
			*name = obj.GetName()
			var node kubernetesimalv1alpha1.WorkerNode
			Expect(runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &node)).To(Succeed())
			meta.RemoveStatusCondition(&node.Status.Conditions, kubernetesimalv1alpha1.WorkerNodeConditionTypeJoined)
			meta.SetStatusCondition(&node.Status.Conditions, metav1.Condition{
				Type:               kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked,
				Status:             metav1.ConditionFalse,
				Reason:             kubernetesimalv1alpha1.WorkerNodeReasonImageCheckFailed,
				Message:            failedBefore,
				ObservedGeneration: node.Generation,
			})
			meta.SetStatusCondition(&node.Status.Conditions, metav1.Condition{
				Type:               kubernetesimalv1alpha1.WorkerNodeConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             kubernetesimalv1alpha1.WorkerNodeReasonNodeNotReady,
				Message:            "the node failed the check of its image",
				ObservedGeneration: node.Generation,
			})
			node.Status.JoinAttempts = 0
			node.Status.LastJoinAttemptTime = nil
			status, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&node.Status)
			Expect(err).NotTo(HaveOccurred())
			Expect(unstructured.SetNestedField(obj.Object, status, "status")).To(Succeed())
			break
		}
		Expect(*name).NotTo(BeEmpty(), "the scenario has no WorkerNode")

		var workload []unstructured.Unstructured
		for _, obj := range stored.workload {
			if obj.GetKind() == "Node" && obj.GetName() == *name {
				continue
			}
			workload = append(workload, obj)
		}
		stored.workload = workload
	}
}

// imageChecks returns the results of the check of the WorkerNode objects of a namespace, by name: the status, the
// reason, and the message of the condition ImageChecked.
func imageChecks(ctx context.Context, namespace string) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		var nodes kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		checks := map[string]string{}
		for _, node := range nodes.Items {
			c := meta.FindStatusCondition(node.Status.Conditions, kubernetesimalv1alpha1.WorkerNodeConditionTypeImageChecked)
			if c == nil {
				checks[node.Name] = "none"
				continue
			}
			checks[node.Name] = string(c.Status) + " " + c.Reason + ": " + c.Message
		}
		return checks, nil
	}
}

var _ = Describe("An upgrade from nodes that the previous release checked for the exact version", Serial, func() {
	It("[NP-145] keeps the result of every stored node: no node is checked again, and a node that failed stays "+
		"failed although the check of this checkout would pass it", func() {
		ctx := context.Background()
		failed := ""
		upgradeFrom(ctx, layersAll, failNode(&failed))

		before, err := machinesOf(ctx, layersAll)()
		Expect(err).NotTo(HaveOccurred())
		checks, err := imageChecks(ctx, layersAll)()
		Expect(err).NotTo(HaveOccurred())
		Expect(checks).To(HaveLen(2), "the scenario has two nodes")
		for name, check := range checks {
			if name == failed {
				Expect(check).To(Equal("False ImageCheckFailed: " + failedBefore))
				continue
			}
			Expect(check).To(Equal("True ImageCheckPassed: "))
		}

		By("starting the operator of this checkout")
		commands := len(harness.Machines.Calls())
		harness.StartManager()

		Eventually(func(g Gomega) {
			var pool kubernetesimalv1alpha1.NodePool
			g.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: layersAll, Name: "workers"},
				&pool)).To(Succeed())
			condition := meta.FindStatusCondition(pool.Status.Conditions,
				kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate)
			g.Expect(condition).NotTo(BeNil())
			g.Expect(condition.ObservedGeneration).To(Equal(pool.Generation))
			g.Expect(condition.Reason).To(Equal(kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed))
			g.Expect(condition.Message).To(ContainSubstring(failed))
		}, settleWithin, harness.Interval).Should(Succeed())
		Consistently(imageChecks(ctx, layersAll), keptFor, harness.Interval).Should(Equal(checks))
		Expect(machinesOf(ctx, layersAll)()).To(Equal(before))
		Expect(commandsSince(commands)).To(BeEmpty(), "the operator ran commands in the machines")
	})
})
