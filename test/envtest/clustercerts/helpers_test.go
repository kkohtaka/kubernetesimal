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

package clustercerts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These helpers are a trimmed copy of those of the package clusters: they create a Cluster object and play the
// parts of a cluster that envtest does not run, so that its children report their conditions as in a real cluster.

const (
	// within is the bound of the requirements that say "within one minute".
	within = time.Minute
	// validity is the validity of the certificates of the etcd layer in these specs. A certificate is due one
	// minute after it was issued, and overdue a grace period of a twelfth of the validity after that.
	validity    = 3 * time.Minute
	gracePeriod = validity / 12
	// passes is how long a spec watches that something does not happen: several rounds of the controllers.
	passes = 30 * time.Second

	etcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	nodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@sha256:" +
		"d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69"
	apiServerVersion = "v1.37.0"

	certificatesUpToDate = kubernetesimalv1alpha1.ClusterConditionTypeCertificatesUpToDate
)

// setUp resets the fakes, restarts the operator with the short validity, and creates the namespace of a spec.
func setUp(ctx context.Context) string {
	harness.ResetFakes()
	harness.RestartManagerWithValidity(validity)
	DeferCleanup(func() {
		harness.ResetFakes()
		harness.RestartManagerWithValidity(0)
	})
	return harness.NewNamespace(ctx)
}

func containerDisk(image string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image}}
}

// newCluster creates a Cluster object with one member of etcd, one replica of the control plane, the network plugin
// None, and the pool "workers" of one node.
func newCluster(ctx context.Context, namespace, name string) *kubernetesimalv1alpha1.Cluster {
	cluster := &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Version: apiServerVersion,
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     "10.244.0.0/16",
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{
				Version:   "3.7.5",
				Replicas:  ptr.To[int32](1),
				BootImage: containerDisk(etcdImage),
			},
			ControlPlane: kubernetesimalv1alpha1.ClusterControlPlaneSpec{Replicas: ptr.To[int32](1)},
			NodePools: []kubernetesimalv1alpha1.ClusterNodePoolSpec{{
				Name: "workers", Replicas: ptr.To[int32](1), BootImage: containerDisk(nodeImage),
			}},
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, cluster)).To(Succeed())
	return cluster
}

// clusterOf reads a Cluster object.
func clusterOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (*kubernetesimalv1alpha1.Cluster, error) {
	return func() (*kubernetesimalv1alpha1.Cluster, error) {
		var current kubernetesimalv1alpha1.Cluster
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)
		return &current, err
	}
}

// clusterStatus reads the status of a Cluster object.
func clusterStatus(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (*kubernetesimalv1alpha1.ClusterStatus, error) {
	return func() (*kubernetesimalv1alpha1.ClusterStatus, error) {
		current, err := clusterOf(ctx, cluster)()
		return &current.Status, err
	}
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

// certificates matches a status whose condition CertificatesUpToDate has a status, a reason, and a message.
func certificates(status metav1.ConditionStatus, reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	return clusterCondition(certificatesUpToDate, status, reason, message)
}

// upToDate matches a status whose condition CertificatesUpToDate is True.
func upToDate() gomegatypes.GomegaMatcher {
	return certificates(metav1.ConditionTrue, "UpToDate", Equal("No certificate that the operator replaces is overdue."))
}

// certificatesConditionOf returns the condition CertificatesUpToDate of a Cluster object.
func certificatesConditionOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) metav1.Condition {
	current, err := clusterOf(ctx, cluster)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	c := meta.FindStatusCondition(current.Status.Conditions, certificatesUpToDate)
	ExpectWithOffset(1, c).NotTo(BeNil(), "the Cluster object has no condition %s", certificatesUpToDate)
	return *c
}

// etcdOf and controlPlaneOf read the Etcd and the ControlPlane object of a cluster.
func etcdOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) (*kubernetesimalv1alpha1.Etcd, error) {
	var e kubernetesimalv1alpha1.Etcd
	err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.Name}, &e)
	return &e, err
}

func controlPlaneOf(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
) (*kubernetesimalv1alpha1.ControlPlane, error) {
	var cp kubernetesimalv1alpha1.ControlPlane
	err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.Name}, &cp)
	return &cp, err
}

// childTimes returns status.certificatesExpirationTime of the Etcd object and
// status.etcdClientCertificateExpirationTime of the ControlPlane object of a cluster.
func childTimes(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) (*metav1.Time, *metav1.Time, error) {
	e, err := etcdOf(ctx, cluster)
	if err != nil {
		return nil, nil, err
	}
	cp, err := controlPlaneOf(ctx, cluster)
	if err != nil {
		return nil, nil, err
	}
	return e.Status.CertificatesExpirationTime, cp.Status.EtcdClientCertificateExpirationTime, nil
}

// earlierOfChildren checks that status.certificatesExpirationTime of a Cluster object is the earlier of the fields of
// its two children, both of which are set, and returns it.
func earlierOfChildren(g Gomega, ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) time.Time {
	etcdTime, cpTime, err := childTimes(ctx, cluster)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(etcdTime).NotTo(BeNil())
	g.Expect(cpTime).NotTo(BeNil())
	want := etcdTime.Time
	if cpTime.Before(etcdTime) {
		want = cpTime.Time
	}
	status, err := clusterStatus(ctx, cluster)()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(status.CertificatesExpirationTime).NotTo(BeNil())
	g.Expect(status.CertificatesExpirationTime.Time).To(BeTemporally("==", want))
	return want
}

// generations returns metadata.generation of a Cluster object and of its children.
func generations(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (map[string]int64, error) {
	return func() (map[string]int64, error) {
		result := map[string]int64{}
		current, err := clusterOf(ctx, cluster)()
		if err != nil {
			return nil, err
		}
		result["Cluster"] = current.Generation
		e, err := etcdOf(ctx, cluster)
		if err != nil {
			return nil, err
		}
		result["Etcd"] = e.Generation
		cp, err := controlPlaneOf(ctx, cluster)
		if err != nil {
			return nil, err
		}
		result["ControlPlane"] = cp.Generation
		var pools kubernetesimalv1alpha1.NodePoolList
		if err := harness.K8sClient.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		for _, pool := range pools.Items {
			result["NodePool "+pool.Name] = pool.Generation
		}
		return result, nil
	}
}

// clusterEvents returns the reasons of the events that were recorded for a Cluster object.
func clusterEvents(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		var reasons []string
		for _, event := range events.Items {
			if event.Regarding.Kind == "Cluster" && event.Regarding.Name == cluster.Name {
				reasons = append(reasons, event.Type+" "+event.Reason)
			}
		}
		return reasons, nil
	}
}

// failSecrets makes every update of the named Secrets of a namespace fail, so that the certificates in them are not
// replaced, until the fakes are reset.
func failSecrets(namespace string, names ...string) {
	harness.Writes.FailNamed(namespace, "Secret", func(name string) bool {
		for _, n := range names {
			if n == name {
				return true
			}
		}
		return false
	})
}

// etcdClientSecret and controlPlaneClientSecret are the Secrets of the certificates that the two children report:
// the client certificate of the operator for the Etcd object, and the etcd client certificate of the API server for
// the ControlPlane object.
func etcdClientSecret(cluster *kubernetesimalv1alpha1.Cluster) string {
	return "api-client-" + cluster.Name
}

func controlPlaneClientSecret(cluster *kubernetesimalv1alpha1.Cluster) string {
	return cluster.Name + "-apiserver-etcd-client"
}

// readyEtcdOf waits for the Etcd object of a cluster, makes the fakes play its members, and waits until it is
// ready. The model has to be made before the Cluster object is created.
func readyEtcdOf(ctx context.Context, m *harness.MemberModel, cluster *kubernetesimalv1alpha1.Cluster) {
	var e *kubernetesimalv1alpha1.Etcd
	EventuallyWithOffset(1, func() (err error) {
		e, err = etcdOf(ctx, cluster)
		return err
	}, within, harness.Interval).Should(Succeed())
	m.ServeEtcd(ctx, e)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, int(*e.Spec.Replicas), *e.Spec.Version))
	EventuallyWithOffset(1, harness.ReconciledStatus(ctx, e), within, harness.Interval).
		Should(harness.HaveReady(metav1.ConditionTrue))
}

// The rest plays the API server and the nodes of the workload cluster, so that a Cluster object becomes Ready. The
// workload cluster is one API server that every served control plane shares, so the specs run one at a time.

var answering = struct {
	sync.Mutex
	versions map[string]string
}{versions: map[string]string{}}

func serverOf(cluster *kubernetesimalv1alpha1.Cluster) string {
	return "https://" + cluster.Name + "-apiserver." + cluster.Namespace + ".svc:6443"
}

// answerAPIServer makes the API server of a cluster present its serving certificate, answer that it is ready, and
// answer with a version, and makes the replicas of the control plane ready, so that the control plane reports the
// version in status.version (CP-061), which its nodes wait for (NP-140).
func answerAPIServer(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	secret := harness.WaitForSecret(ctx, cluster.Namespace, cluster.Name+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	harness.APIServers.Present(serverOf(cluster), certificate)
	answering.Lock()
	answering.versions[serverOf(cluster)] = apiServerVersion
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
	for _, component := range []string{"apiserver", "controller-manager", "scheduler"} {
		EventuallyWithOffset(1, func() error {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{
				Namespace: cluster.Namespace, Name: cluster.Name + "-" + component,
			}, &deployment); err != nil {
				return err
			}
			replicas := ptr.Deref(deployment.Spec.Replicas, 1)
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

// readyCluster plays the members of etcd, the API server, and the one node of the pool "workers" with kube-proxy,
// CoreDNS, and the agent of the tunnel, and waits until the Cluster object is Available and Ready. The model has to
// be made before the Cluster object is created.
func readyCluster(ctx context.Context, m *harness.MemberModel, cluster *kubernetesimalv1alpha1.Cluster) {
	harness.WorkloadClusters.Serve(cluster.Namespace, cluster.Name)
	readyEtcdOf(ctx, m, cluster)
	answerAPIServer(ctx, cluster)
	var pool kubernetesimalv1alpha1.NodePool
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{
			Namespace: cluster.Namespace, Name: cluster.Name + "-workers",
		}, &pool)
	}, within, harness.Interval).Should(Succeed())
	var nodes []string
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		nodes, err = nptest.MachineNames(ctx, &pool)()
		return nodes, err
	}, within, harness.Interval).Should(HaveLen(1))
	node := nodes[0]
	nptest.MarkNode(ctx, node, true)
	runningPod(ctx, "kube-proxy-"+node, node, "kube-proxy",
		podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy"}}))
	runningPod(ctx, "coredns-"+node, node, "coredns",
		podLabels(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "coredns"}}))
	runningPod(ctx, "konnectivity-agent-"+node, node, "konnectivity-agent",
		podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "konnectivity-agent"}}))
	EventuallyWithOffset(1, clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
		clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeAvailable, metav1.ConditionTrue,
			"ControlPlaneAvailable", Not(BeEmpty())),
		clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeReady, metav1.ConditionTrue, "ClusterReady",
			Not(BeEmpty())),
	))
}

// secretEnd returns the end of the validity of the certificate in a Secret of a cluster.
func secretEnd(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, name string) time.Time {
	secret := harness.WaitForSecret(ctx, cluster.Namespace, name)
	block, _ := pem.Decode(secret.Data[corev1.TLSCertKey])
	ExpectWithOffset(1, block).NotTo(BeNil(), "the Secret %s holds no certificate", name)
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate.NotAfter
}

// overdueAt returns when a certificate that ends at end becomes overdue (ETCD-217).
func overdueAt(end time.Time) time.Time {
	return end.Add(-validity/3 + gracePeriod)
}
