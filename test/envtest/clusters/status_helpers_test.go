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
	"crypto/tls"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These helpers play the parts of a cluster that envtest does not run, so that the children of a Cluster object
// report their conditions as they do in a real cluster: the members of etcd, the API server, and the nodes of the
// workload cluster with the Pods of kube-proxy, CoreDNS, and the agents of the tunnel. The workload cluster is one
// API server that every served control plane shares, so the specs that use it run alone.

// apiServerVersion is the version that the fake API servers of these specs answer with.
const apiServerVersion = "v1.37.0"

// answering holds the URLs of the API servers that answer, and the version that each answers with.
var answering = struct {
	sync.Mutex
	versions map[string]string
}{versions: map[string]string{}}

func serverOf(cluster *kubernetesimalv1alpha1.Cluster) string {
	return fmt.Sprintf("https://%s-apiserver.%s.svc:6443", cluster.Name, cluster.Namespace)
}

// answerAPIServer makes the API server of a cluster present its serving certificate, answer that it is ready, and
// answer with a version, and makes the replicas of the control plane ready (rollOutControlPlane).
func answerAPIServer(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, version string) {
	secret := harness.WaitForSecret(ctx, cluster.Namespace, cluster.Name+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	harness.APIServers.Present(serverOf(cluster), certificate)
	answering.Lock()
	answering.versions[serverOf(cluster)] = version
	answering.Unlock()
	harness.APIServers.AnswerReady(func(server string) bool {
		answering.Lock()
		defer answering.Unlock()
		_, ok := answering.versions[server]
		return ok
	})
	harness.APIServers.AnswerVersion(func(server string) (string, error) {
		answering.Lock()
		defer answering.Unlock()
		if version, ok := answering.versions[server]; ok {
			return version, nil
		}
		return harness.NoVersion(server)
	})
	DeferCleanup(func() {
		answering.Lock()
		defer answering.Unlock()
		answering.versions = map[string]string{}
	})
	rollOutControlPlane(ctx, cluster)
}

// rollOutControlPlane plays the management cluster for the Deployments of the three components of the control plane
// of a cluster: every replica of each is of its Pod template, which runs spec.version, and ready. The control plane
// shows a version in status.version only then (CP-061).
func rollOutControlPlane(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	for _, component := range []string{"apiserver", "controller-manager", "scheduler"} {
		EventuallyWithOffset(2, func() error {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{
				Namespace: cluster.Namespace, Name: cluster.Name + "-" + component,
			}, &deployment); err != nil {
				return err
			}
			replicas := *deployment.Spec.Replicas
			deployment.Status = appsv1.DeploymentStatus{
				ObservedGeneration: deployment.Generation,
				Replicas:           replicas,
				UpdatedReplicas:    replicas,
				ReadyReplicas:      replicas,
				AvailableReplicas:  replicas,
			}
			return harness.K8sClient.Status().Update(ctx, &deployment)
		}, within, harness.Interval).Should(Succeed())
	}
}

// reportControlPlaneVersion makes the ControlPlane object of a cluster report another version in status.version, as
// it does once its replicas run that version: the API server answers with it, and the test writes the field, which
// the operator keeps while its replicas do not run the version that the API server answers with (CP-061).
func reportControlPlaneVersion(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, version string) {
	answerAPIServer(ctx, cluster, version)
	EventuallyWithOffset(1, func() error {
		cp := controlPlaneOf(ctx, cluster)
		cp.Status.Version = &version
		return harness.K8sClient.Status().Update(ctx, cp)
	}, within, harness.Interval).Should(Succeed())
}

// readyEtcdOf waits for the Etcd object of a cluster, makes the fakes play its members, and waits until it is
// ready. The model has to be made before the Cluster object is created.
func readyEtcdOf(ctx context.Context, m *harness.MemberModel, cluster *kubernetesimalv1alpha1.Cluster) {
	var obj client.Object
	EventuallyWithOffset(1, func() (err error) {
		obj, err = child{"Etcd", cluster.Name}.get(ctx, cluster.Namespace)
		return err
	}, within, harness.Interval).Should(Succeed())
	etcd := obj.(*kubernetesimalv1alpha1.Etcd)
	m.ServeEtcd(ctx, etcd)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, etcd, int(*etcd.Spec.Replicas), *etcd.Spec.Version))
	EventuallyWithOffset(1, harness.ReconciledStatus(ctx, etcd), within, harness.Interval).
		Should(harness.HaveReady(metav1.ConditionTrue))
}

// workload returns a client of the workload cluster with the credentials of its administrator.
func workload() client.Client {
	return harness.WorkloadClusters.Admin()
}

// deleteWorkloadNodesAndPods deletes every node and every Pod of kube-system of the workload cluster, and waits until
// they are gone.
func deleteWorkloadNodesAndPods(ctx context.Context) {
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

// podLabels returns the labels of the Pods of a DaemonSet or a Deployment of kube-system of the workload cluster,
// once the control plane has written it.
func podLabels(ctx context.Context, obj client.Object) map[string]string {
	obj.SetNamespace("kube-system")
	var labels map[string]string
	EventuallyWithOffset(2, func() (map[string]string, error) {
		if err := workload().Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return nil, err
		}
		switch o := obj.(type) {
		case *appsv1.DaemonSet:
			labels = o.Spec.Template.Labels
		case *appsv1.Deployment:
			labels = o.Spec.Template.Labels
		}
		return labels, nil
	}, within, harness.Interval).ShouldNot(BeEmpty())
	return labels
}

// runningPod creates a Pod of kube-system on a node, ready and running, as the controllers, the scheduler, and the
// kubelet would.
func runningPod(ctx context.Context, name, node, container string, labels map[string]string) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name, Labels: labels},
		Spec: corev1.PodSpec{
			NodeName:   node,
			Containers: []corev1.Container{{Name: container, Image: "registry.k8s.io/pause:3.10"}},
		},
	}
	ExpectWithOffset(1, workload().Create(ctx, pod)).To(Succeed())
	EventuallyWithOffset(1, func() error {
		if err := workload().Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
			return err
		}
		pod.Status = corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: container, Image: pod.Spec.Containers[0].Image, Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}},
			}},
		}
		return workload().Status().Update(ctx, pod)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// readyNode makes a node of the workload cluster ready, as its kubelet would once it has joined.
func readyNode(ctx context.Context, name string) {
	nptest.MarkNode(ctx, name, true)
}

// runKubeProxy runs a ready Pod of kube-proxy on a node.
func runKubeProxy(ctx context.Context, node string) {
	runningPod(ctx, "kube-proxy-"+node, node, "kube-proxy",
		podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy"}}))
}

// runCoreDNS runs a ready Pod of CoreDNS on a node.
func runCoreDNS(ctx context.Context, node string) {
	runningPod(ctx, "coredns-"+node, node, "coredns",
		podLabels(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "coredns"}}))
}

// runAgent runs a ready Pod of the agent of the tunnel on a node.
func runAgent(ctx context.Context, node string) {
	runningPod(ctx, "konnectivity-agent-"+node, node, "konnectivity-agent",
		podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "konnectivity-agent"}}))
}

// machinesOf waits until the NodePool object of an entry of a cluster has a number of machines, and returns their
// names, which are the names of their nodes.
func machinesOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, entry string, count int) []string {
	obj, err := child{"NodePool", cluster.Name + "-" + entry}.get(ctx, cluster.Namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var names []string
	EventuallyWithOffset(1, func() ([]string, error) {
		names, err = nptest.MachineNames(ctx, obj.(*kubernetesimalv1alpha1.NodePool))()
		return names, err
	}, within, harness.Interval).Should(HaveLen(count))
	return names
}

// clusterCondition matches a status of a Cluster object whose condition of a type has a status, a reason, and a
// message that matches.
func clusterCondition(
	conditionType string,
	status metav1.ConditionStatus,
	reason string,
	message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", conditionType),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("Message", message),
	)))
}

func available(
	status metav1.ConditionStatus, reason string, message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeAvailable, status, reason, message)
}

func ready(status metav1.ConditionStatus, reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	return clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeReady, status, reason, message)
}

// expectWellFormedConditions expects that every condition of a Cluster object is as CLUSTER-074 says: a type, a status
// of True or False, a reason, a message, a lastTransitionTime, the generation of the object, and no type twice.
func expectWellFormedConditions(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	var current kubernetesimalv1alpha1.Cluster
	EventuallyWithOffset(1, func(g Gomega) {
		g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)).To(Succeed())
		seen := map[string]bool{}
		for _, c := range current.Status.Conditions {
			g.Expect(seen[c.Type]).To(BeFalse(), "the condition %s is there twice", c.Type)
			seen[c.Type] = true
			g.Expect(c.Status).To(BeElementOf(metav1.ConditionTrue, metav1.ConditionFalse), "%s", c.Type)
			g.Expect(c.Reason).NotTo(BeEmpty(), "%s", c.Type)
			g.Expect(c.Message).NotTo(BeEmpty(), "%s", c.Type)
			g.Expect(c.LastTransitionTime.IsZero()).To(BeFalse(), "%s", c.Type)
			g.Expect(c.ObservedGeneration).To(Equal(current.Generation), "%s", c.Type)
		}
		g.Expect(seen).To(HaveKey(kubernetesimalv1alpha1.ClusterConditionTypeAvailable))
		g.Expect(seen).To(HaveKey(kubernetesimalv1alpha1.ClusterConditionTypeReady))
	}, within, harness.Interval).Should(Succeed())
}

// transitionOf returns the lastTransitionTime of a condition of a Cluster object.
func transitionOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, conditionType string) metav1.Time {
	var current kubernetesimalv1alpha1.Cluster
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)).To(Succeed())
	c := meta.FindStatusCondition(current.Status.Conditions, conditionType)
	ExpectWithOffset(1, c).NotTo(BeNil())
	return c.LastTransitionTime
}

// resourceVersionOf returns a function that reads the resourceVersion of a Cluster object, which changes with every
// write of the object or of its status.
func resourceVersionOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (string, error) {
	return func() (string, error) {
		var current kubernetesimalv1alpha1.Cluster
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)
		return current.ResourceVersion, err
	}
}

// controlPlaneOf reads the ControlPlane object of a cluster.
func controlPlaneOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.ControlPlane {
	var cp kubernetesimalv1alpha1.ControlPlane
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{
		Namespace: cluster.Namespace, Name: cluster.Name,
	}, &cp)).To(Succeed())
	return &cp
}
