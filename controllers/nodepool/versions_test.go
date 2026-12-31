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

package nodepool

import (
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests check the reason WaitingForControlPlaneVersion of the conditions Ready (NP-121) and BootImageUpToDate
// (NP-050) of a node pool, and its place in the order of each table.

const (
	waitingImage = "registry.example/node-image:v1.38.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	oldImage     = "registry.example/node-image:v1.37.0@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// testNode returns a WorkerNode object of a node pool, from an image, and changes its status.
func testNode(name, image string, change func(*kubernetesimalv1alpha1.WorkerNodeStatus)) kubernetesimalv1alpha1.WorkerNode {
	node := kubernetesimalv1alpha1.WorkerNode{
		ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 1},
		Spec: kubernetesimalv1alpha1.WorkerNodeSpec{BootImage: kubernetesimalv1alpha1.BootImage{
			ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image},
		}},
	}
	if change != nil {
		change(&node.Status)
	}
	return node
}

func ready(s *kubernetesimalv1alpha1.WorkerNodeStatus) {
	s.WithImageChecked(1, true, "").WithJoined(1).WithReady(1, true, "").DeepCopyInto(s)
}

func waiting(versions string) func(*kubernetesimalv1alpha1.WorkerNodeStatus) {
	return func(s *kubernetesimalv1alpha1.WorkerNodeStatus) {
		s.WithImageCheckWaiting(1, versions).WithReady(1, false, "the node waits for the control plane").DeepCopyInto(s)
	}
}

func failed(s *kubernetesimalv1alpha1.WorkerNodeStatus) {
	s.WithImageChecked(1, false, "the image failed the check: kubelet: kubelet --version reports nothing").
		WithReady(1, false, "").DeepCopyInto(s)
}

func joinFailed(s *kubernetesimalv1alpha1.WorkerNodeStatus) {
	s.WithImageChecked(1, true, "").WithJoinFailed(1, "error execution phase preflight").DeepCopyInto(s)
}

func blocked(s *kubernetesimalv1alpha1.WorkerNodeStatus) {
	ready(s)
	s.WithDraining(1, "cannot evict the Pod app").DeepCopyInto(s)
}

// conditionsOf returns the conditions Ready and BootImageUpToDate of a node pool of a number of replicas from the
// image waitingImage, whose control plane is available at v1.37.0, with nodes.
func conditionsOf(t *testing.T, replicas int32, nodes ...kubernetesimalv1alpha1.WorkerNode) (*metav1.Condition, *metav1.Condition) {
	t.Helper()
	pool := &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool", Generation: 3},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			Replicas:        ptr.To(replicas),
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "cluster"},
			BootImage: kubernetesimalv1alpha1.BootImage{
				ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: waitingImage},
			},
		},
	}
	for i := range nodes {
		if nodes[i].Name == "removed" {
			nodes[i].DeletionTimestamp = ptr.To(metav1.Now())
		}
	}
	cp := &kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Status:     kubernetesimalv1alpha1.ControlPlaneStatus{Version: ptr.To("v1.37.0")},
	}
	counts := countOf(pool, nodes)
	status := &kubernetesimalv1alpha1.NodePoolStatus{}
	setReady(status, pool, cp, ControlPlaneAvailable, counts)
	setBootImageUpToDate(status, pool, true, counts)
	return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeReady),
		meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate)
}

const versionsOfA = "the kubelet reports v1.38.0 and kubeadm reports v1.38.1, and the control plane is at v1.37.0"

func TestWaitingForControlPlaneVersion(t *testing.T) {
	const reason = kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion

	t.Run("[NP-050] [NP-121] a node that waits makes both conditions False with the reason, its name, and its "+
		"versions", func(t *testing.T) {
		readyCondition, upToDate := conditionsOf(t, 1, testNode("a", waitingImage, waiting(versionsOfA)))
		for _, c := range []*metav1.Condition{readyCondition, upToDate} {
			if c == nil || c.Status != metav1.ConditionFalse || c.Reason != reason {
				t.Fatalf("got the condition %+v, want False with the reason %s", c, reason)
			}
			for _, want := range []string{"a", "v1.38.0", "v1.38.1", "v1.37.0"} {
				if !strings.Contains(c.Message, want) {
					t.Errorf("the message %q of %s does not name %s", c.Message, c.Type, want)
				}
			}
		}
	})

	t.Run("[NP-121] the message of Ready names up to ten nodes that wait", func(t *testing.T) {
		var nodes []kubernetesimalv1alpha1.WorkerNode
		for i := range 12 {
			nodes = append(nodes, testNode(fmt.Sprintf("node-%02d", i), waitingImage, waiting(versionsOfA)))
		}
		readyCondition, _ := conditionsOf(t, 12, nodes...)
		if readyCondition.Reason != reason {
			t.Fatalf("got the reason %s, want %s", readyCondition.Reason, reason)
		}
		for i := range 12 {
			named := strings.Contains(readyCondition.Message, fmt.Sprintf("node-%02d", i))
			if named != (i < 10) {
				t.Errorf("the message %q names node-%02d: %v", readyCondition.Message, i, named)
			}
		}
	})

	t.Run("[NP-121] a node that waits comes before a failed join, a blocked drain, and a node that is not ready",
		func(t *testing.T) {
			readyCondition, _ := conditionsOf(t, 3,
				testNode("a", waitingImage, joinFailed),
				testNode("b", waitingImage, nil),
				testNode("removed", waitingImage, blocked),
				testNode("z", waitingImage, waiting(versionsOfA)))
			if readyCondition.Reason != reason || !strings.Contains(readyCondition.Message, "z") {
				t.Errorf("got %s %q, want %s for the node z", readyCondition.Reason, readyCondition.Message, reason)
			}
		})

	t.Run("[NP-121] the control plane that is not available comes before a node that waits", func(t *testing.T) {
		pool := &kubernetesimalv1alpha1.NodePool{
			ObjectMeta: metav1.ObjectMeta{Name: "pool"},
			Spec:       kubernetesimalv1alpha1.NodePoolSpec{Replicas: ptr.To(int32(1))},
		}
		counts := countOf(pool, []kubernetesimalv1alpha1.WorkerNode{testNode("a", waitingImage, waiting(versionsOfA))})
		status := &kubernetesimalv1alpha1.NodePoolStatus{}
		setReady(status, pool, &kubernetesimalv1alpha1.ControlPlane{}, ControlPlaneNotAvailable, counts)
		got := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.NodePoolConditionTypeReady)
		if got.Reason != kubernetesimalv1alpha1.NodePoolReasonControlPlaneNotAvailable {
			t.Errorf("got the reason %s", got.Reason)
		}
	})

	t.Run("[NP-050] a failed check comes before a node that waits, and a node that waits before a blocked drain "+
		"and a new node that is not ready", func(t *testing.T) {
		_, upToDate := conditionsOf(t, 2,
			testNode("a", waitingImage, waiting(versionsOfA)),
			testNode("b", waitingImage, failed))
		if upToDate.Reason != kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed {
			t.Errorf("got the reason %s, want ImageCheckFailed", upToDate.Reason)
		}
		_, upToDate = conditionsOf(t, 2,
			testNode("a", waitingImage, nil),
			testNode("removed", oldImage, blocked),
			testNode("z", waitingImage, waiting(versionsOfA)))
		if upToDate.Reason != reason || !strings.Contains(upToDate.Message, "z") {
			t.Errorf("got %s %q, want %s for the node z", upToDate.Reason, upToDate.Message, reason)
		}
	})

	t.Run("[NP-050] a node from an old image that waits is not reported by BootImageUpToDate", func(t *testing.T) {
		_, upToDate := conditionsOf(t, 1,
			testNode("a", oldImage, waiting(versionsOfA)),
			testNode("b", waitingImage, ready))
		if upToDate.Reason == reason {
			t.Errorf("got the reason %s for a node of an old image", upToDate.Reason)
		}
	})

	t.Run("[NP-022] [NP-140] a node that waits has not failed its check", func(t *testing.T) {
		node := testNode("a", waitingImage, waiting(versionsOfA))
		if node.Status.HasFailedImageCheck() {
			t.Error("a node that waits counts as one that failed its check")
		}
		if node.Status.IsReady() {
			t.Error("a node that waits is ready")
		}
		if got := node.Status.WaitingForControlPlane(); got != versionsOfA {
			t.Errorf("WaitingForControlPlane() = %q, want %q", got, versionsOfA)
		}
		failedNode := testNode("b", waitingImage, failed)
		if !failedNode.Status.HasFailedImageCheck() || failedNode.Status.WaitingForControlPlane() != "" {
			t.Error("a node that failed its check is not reported as failed")
		}
	})
}
