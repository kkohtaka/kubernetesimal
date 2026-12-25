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

package addons

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim CP-180 to CP-182 for the condition AddonsReady. The test plays the controllers and the kubelets
// of the workload cluster: it creates the Node objects and the Pods of kube-proxy and CoreDNS, with the labels that
// the DaemonSet and the Deployment select, and writes their status.

// addonsReadyOf returns a function that reads the condition AddonsReady of the ControlPlane object "first", or nil
// while it has none.
func addonsReadyOf(ctx context.Context, namespace string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first"}, &cp); err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(cp.Status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady), nil
	}
}

// haveAddonsReady matches a condition with a status, a reason, and a message.
func haveAddonsReady(status metav1.ConditionStatus, reason string, message OmegaMatcher) OmegaMatcher {
	return And(Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason), HaveField("Message", message))
}

// podState is the state of the container of a Pod, as the test writes it in place of a kubelet.
type podState struct {
	waiting, terminated string
	running, ready      bool
}

var (
	ready          = podState{running: true, ready: true}
	runsNotReady   = podState{running: true}
	waitingFor     = func(reason string) podState { return podState{waiting: reason} }
	terminatedWith = func(reason string) podState { return podState{terminated: reason} }
)

// deleteNodesAndPods deletes every node and every Pod of kube-system of the workload cluster, and waits until they
// are gone.
func deleteNodesAndPods(ctx context.Context) {
	EventuallyWithOffset(1, func() (int, error) {
		if err := workload().DeleteAllOf(ctx, &corev1.Node{}); err != nil {
			return 0, err
		}
		if err := workload().DeleteAllOf(ctx, &corev1.Pod{}, client.InNamespace("kube-system"),
			client.GracePeriodSeconds(0)); err != nil {
			return 0, err
		}
		var nodes corev1.NodeList
		if err := workload().List(ctx, &nodes); err != nil {
			return 0, err
		}
		var pods corev1.PodList
		if err := workload().List(ctx, &pods, client.InNamespace("kube-system")); err != nil {
			return 0, err
		}
		return len(nodes.Items) + len(pods.Items), nil
	}, harness.Timeout, harness.Interval).Should(BeZero())
}

// createNode creates a node of the workload cluster, ready or not.
func createNode(ctx context.Context, name string, isReady bool) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	ExpectWithOffset(1, workload().Create(ctx, node)).To(Succeed())
	setNodeReady(ctx, name, isReady)
}

// setNodeReady writes the condition Ready of a node, as its kubelet would.
func setNodeReady(ctx context.Context, name string, isReady bool) {
	status := corev1.ConditionFalse
	if isReady {
		status = corev1.ConditionTrue
	}
	EventuallyWithOffset(1, func() error {
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := getWorkload(ctx, node); err != nil {
			return err
		}
		node.Status.Conditions = []corev1.NodeCondition{{
			Type: corev1.NodeReady, Status: status, Reason: "Test", LastHeartbeatTime: metav1.Now(),
			LastTransitionTime: metav1.Now(),
		}}
		return workload().Status().Update(ctx, node)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// selectedLabels returns the labels that the selector of a DaemonSet or a Deployment of kube-system matches.
func selectedLabels(ctx context.Context, obj client.Object) map[string]string {
	obj.SetNamespace("kube-system")
	ExpectWithOffset(2, getWorkload(ctx, obj)).To(Succeed())
	var selector *metav1.LabelSelector
	switch o := obj.(type) {
	case *appsv1.DaemonSet:
		selector = o.Spec.Selector
	case *appsv1.Deployment:
		selector = o.Spec.Selector
	}
	ExpectWithOffset(2, selector).NotTo(BeNil())
	ExpectWithOffset(2, selector.MatchExpressions).To(BeEmpty())
	return selector.MatchLabels
}

// kubeProxyPod and coreDNSPod create a Pod of the DaemonSet kube-proxy on a node, and of the Deployment coredns, as
// their controllers and the scheduler would, with a state of its container.
func kubeProxyPod(ctx context.Context, node string, state podState) {
	name := "kube-proxy-" + node
	createPod(ctx, name, selectedLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy"}}),
		node, "kube-proxy")
	setPodState(ctx, name, state)
}

func coreDNSPod(ctx context.Context, name, node string, state podState) {
	createPod(ctx, name, selectedLabels(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "coredns"}}),
		node, "coredns")
	setPodState(ctx, name, state)
}

func createPod(ctx context.Context, name string, labels map[string]string, node, container string) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name, Labels: labels},
		Spec: corev1.PodSpec{
			NodeName:   node,
			Containers: []corev1.Container{{Name: container, Image: "registry.k8s.io/pause:3.10"}},
		},
	}
	ExpectWithOffset(2, workload().Create(ctx, pod)).To(Succeed())
}

// setPodState writes the status of a Pod of kube-system, as its kubelet would.
func setPodState(ctx context.Context, name string, state podState) {
	EventuallyWithOffset(1, func() error {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name}}
		if err := getWorkload(ctx, pod); err != nil {
			return err
		}
		containerStatus := corev1.ContainerStatus{
			Name: pod.Spec.Containers[0].Name, Image: pod.Spec.Containers[0].Image, Ready: state.ready,
		}
		switch {
		case state.waiting != "":
			containerStatus.State.Waiting = &corev1.ContainerStateWaiting{Reason: state.waiting}
		case state.terminated != "":
			containerStatus.State.Terminated = &corev1.ContainerStateTerminated{Reason: state.terminated, ExitCode: 1}
		case state.running:
			containerStatus.State.Running = &corev1.ContainerStateRunning{StartedAt: metav1.Now()}
		}
		podReady := corev1.ConditionFalse
		if state.ready {
			podReady = corev1.ConditionTrue
		}
		pod.Status = corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: podReady}},
			ContainerStatuses: []corev1.ContainerStatus{containerStatus},
		}
		if state.waiting != "" {
			pod.Status.Phase = corev1.PodPending
		}
		return workload().Status().Update(ctx, pod)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// deletePod deletes a Pod of kube-system at once.
func deletePod(ctx context.Context, name string) {
	ExpectWithOffset(1, workload().Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "kube-system", Name: name,
	}}, client.GracePeriodSeconds(0))).To(Succeed())
}

// eventuallyAddonsReady waits, for at most one minute, until the condition AddonsReady matches and every condition
// has observed the generation of the object, and checks that the condition Available stays True and that the
// conditions are well formed.
//
// The operator writes spec.controlPlaneEndpoint in a pass whose status still names the generation that the pass acted
// on (CP-064), so the conditions name the new generation only from the next pass on.
func eventuallyAddonsReady(ctx context.Context, namespace string, matcher OmegaMatcher) *metav1.Condition {
	var (
		condition *metav1.Condition
		cp        *kubernetesimalv1alpha1.ControlPlane
	)
	EventuallyWithOffset(1, func(g Gomega) {
		var err error
		cp, err = controlPlaneOf(ctx, namespace, "first")()
		g.Expect(err).NotTo(HaveOccurred())
		condition = meta.FindStatusCondition(cp.Status.Conditions,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady)
		g.Expect(condition).To(matcher)
		for _, c := range cp.Status.Conditions {
			g.Expect(c.ObservedGeneration).To(Equal(cp.Generation), c.Type)
		}
	}, writtenWithin, harness.Interval).Should(Succeed())
	conditions := expectWellFormedConditions(cp)
	ExpectWithOffset(1, conditions[kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable].Status).
		To(Equal(metav1.ConditionTrue), "AddonsReady does not change the condition Available")
	return condition
}

var _ = Describe("The condition AddonsReady of a control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		deleteNodesAndPods(ctx)
		deleteObjectsForJoining(ctx)
		deleteAddonObjects(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[CP-180] [CP-182] does not exist before the condition Available has been True, says NoNodes once it has, "+
		"and WorkloadUnreachable within one minute after Available becomes False", func() {
		servedControlPlane(ctx, namespace)
		server := serverOf(namespace)

		By("not answering as the API server")
		waitForCalls(harness.APIServerMethodReady, server, 1)
		Consistently(addonsReadyOf(ctx, namespace), passInterval, harness.Interval).Should(BeNil())

		By("answering")
		makeAvailable(ctx, namespace)
		eventuallyAddonsReady(ctx, namespace,
			haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes, Not(BeEmpty())))

		By("not answering any more")
		harness.APIServers.AnswerReady(nil)
		stopped := time.Now()
		Eventually(addonsReadyOf(ctx, namespace), time.Minute, harness.Interval).Should(haveAddonsReady(
			metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable, Not(BeEmpty())))
		Expect(time.Since(stopped)).To(BeNumerically("<", time.Minute))
		Expect(availableOf(ctx, namespace, "first")()).To(
			haveFalse(kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
	})

	Context("once the control plane is Available", func() {
		BeforeEach(func() {
			availableWithAddons(ctx, namespace)
		})

		AfterEach(func() {
			deleteNodesAndPods(ctx)
		})

		It("[CP-180] [CP-181] gives the reason of the first case from the top that applies, and a message that "+
			"says why for each node and Pod", func() {
			By("having no node")
			eventuallyAddonsReady(ctx, namespace,
				haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes, Not(BeEmpty())))

			By("having nodes without a Pod of kube-proxy, and no Pod of coredns")
			createNode(ctx, "node-1", false)
			createNode(ctx, "node-2", false)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
				And(MatchRegexp(`node-1\b[^;]*no Pod`), MatchRegexp(`node-2\b[^;]*no Pod`))))

			By("having Pods of kube-proxy whose containers wait and have terminated")
			kubeProxyPod(ctx, "node-1", waitingFor("ErrImagePull"))
			kubeProxyPod(ctx, "node-2", terminatedWith("OOMKilled"))
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
				And(MatchRegexp(`node-1\b[^;]*ErrImagePull`), MatchRegexp(`node-2\b[^;]*OOMKilled`))))

			By("having a Pod of kube-proxy whose container runs and that is not ready")
			setPodState(ctx, "kube-proxy-node-1", runsNotReady)
			setPodState(ctx, "kube-proxy-node-2", ready)
			condition := eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
				And(MatchRegexp(`node-1\b[^;]*runs`), Not(ContainSubstring("node-2")))))

			By("having a ready Pod of kube-proxy on every node, and no Pod of coredns on nodes that are not ready")
			setPodState(ctx, "kube-proxy-node-1", ready)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
				And(ContainSubstring("no Pod"), ContainSubstring("network plugin"))))

			By("having Pods of coredns that are not ready, on nodes that are ready")
			setNodeReady(ctx, "node-1", true)
			setNodeReady(ctx, "node-2", true)
			coreDNSPod(ctx, "coredns-a", "node-1", waitingFor("CrashLoopBackOff"))
			coreDNSPod(ctx, "coredns-b", "node-2", runsNotReady)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
				And(MatchRegexp(`coredns-a\b[^;]*CrashLoopBackOff`), MatchRegexp(`coredns-b\b[^;]*runs`),
					Not(ContainSubstring("network plugin")))))

			By("having one ready Pod of coredns")
			setPodState(ctx, "coredns-b", ready)
			readyCondition := eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionTrue,
				kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady, Not(BeEmpty())))
			Expect(readyCondition.LastTransitionTime.After(condition.LastTransitionTime.Time) ||
				readyCondition.LastTransitionTime.Equal(&condition.LastTransitionTime)).To(BeTrue())

			By("losing the Pod of kube-proxy of a node while no Pod of coredns is ready")
			deletePod(ctx, "kube-proxy-node-2")
			setPodState(ctx, "coredns-b", waitingFor("ImagePullBackOff"))
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
				And(MatchRegexp(`node-2\b[^;]*no Pod`), Not(ContainSubstring("coredns")))))
		})

		It("[CP-181] names at most ten nodes that have no ready Pod of kube-proxy", func() {
			var nodes []string
			for i := 1; i <= 12; i++ {
				name := fmt.Sprintf("node-%02d", i)
				nodes = append(nodes, name)
				createNode(ctx, name, true)
			}
			// A pass may have seen only some of the nodes, so the test waits for the message to name ten of them.
			namedNodes := func(message string) int {
				named := 0
				for _, node := range nodes {
					if strings.Contains(message, node) {
						named++
					}
				}
				return named
			}
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
				And(ContainSubstring("no Pod"), WithTransform(namedNodes, Equal(10)))))
			By("not naming more than ten in a later pass")
			waitForPass(namespace)
			condition, err := addonsReadyOf(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			Expect(namedNodes(condition.Message)).To(Equal(10), "the message %q names ten nodes", condition.Message)
		})

		It("[CP-182] shows a change of the workload cluster within one minute, without changing the condition "+
			"Available", func() {
			createNode(ctx, "node-1", true)
			kubeProxyPod(ctx, "node-1", ready)
			coreDNSPod(ctx, "coredns-a", "node-1", ready)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionTrue,
				kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady, Not(BeEmpty())))

			By("making the Pod of kube-proxy wait")
			changed := time.Now()
			setPodState(ctx, "kube-proxy-node-1", waitingFor("ErrImagePull"))
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady, ContainSubstring("ErrImagePull")))
			Expect(time.Since(changed)).To(BeNumerically("<", time.Minute))

			By("changing why it waits")
			changed = time.Now()
			setPodState(ctx, "kube-proxy-node-1", waitingFor("ImagePullBackOff"))
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady, ContainSubstring("ImagePullBackOff")))
			Expect(time.Since(changed)).To(BeNumerically("<", time.Minute))
		})

		It("[CP-180] says Deleting while deletion of the ControlPlane object has been requested", func() {
			eventuallyAddonsReady(ctx, namespace,
				haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes, Not(BeEmpty())))
			setFinalizer(ctx, firstControlPlane(namespace), true)
			releaseOnCleanup(ctx, namespace)
			deleteControlPlane(ctx, namespace)
			Eventually(addonsReadyOf(ctx, namespace), harness.Timeout, harness.Interval).Should(haveAddonsReady(
				metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting, Not(BeEmpty())))
		})
	})
})
