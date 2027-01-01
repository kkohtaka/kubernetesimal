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

package layers

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

const (
	// from is the Kubernetes version of the clusters of these specs before an upgrade, and to the version of the next
	// minor version that an upgrade raises them to.
	from = harness.ControlPlaneVersion
	to   = "v1.38.0"
	// oldImage is a containerDisk of the node image of from, and newImage one of the node image of to.
	oldImage = nptest.NodeImage
	newImage = "registry.example:5000/kubernetesimal/node-image:v1.38.0@" +
		"sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	// etcdImage is the boot image of the members of etcd.
	etcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	// etcdVersion is the version of etcd of the clusters of these specs.
	etcdVersion = "3.7.5"
	// nodes is the number of nodes of the pool of these specs.
	nodes = 2
	// within is the bound of the requirements that say "within one minute".
	within = time.Minute
	// upgradeWithin is how long a spec waits for a whole upgrade of the control plane and of the nodes of a pool.
	upgradeWithin = 4 * time.Minute
	// noProgressFor is how long a spec watches that the operator does not do something. It is longer than the delay
	// after which the operator looks again at what it waits for.
	noProgressFor = 12 * time.Second
)

// components are the suffixes of the names of the Deployments of the components of a control plane, and the names of
// their containers.
var components = []struct{ suffix, container string }{
	{"-apiserver", "kube-apiserver"},
	{"-controller-manager", "kube-controller-manager"},
	{"-scheduler", "kube-scheduler"},
}

// setUp resets the fakes, removes every node and Pod of the workload cluster, and creates the namespace of a spec.
func setUp(ctx context.Context) string {
	harness.ResetFakes()
	resetAnswers()
	DeferCleanup(func() {
		harness.ResetFakes()
		resetAnswers()
	})
	deleteWorkloadNodesAndPods(ctx)
	return harness.NewNamespace(ctx)
}

// deleteWorkloadNodesAndPods deletes every node and every Pod of kube-system of the workload cluster, and waits until
// they are gone.
func deleteWorkloadNodesAndPods(ctx context.Context) {
	workload := harness.WorkloadClusters.Admin()
	EventuallyWithOffset(1, func() (int, error) {
		if err := workload.DeleteAllOf(ctx, &corev1.Node{}); err != nil {
			return 0, err
		}
		if err := workload.DeleteAllOf(ctx, &corev1.Pod{}, client.InNamespace("kube-system"),
			client.GracePeriodSeconds(0)); err != nil {
			return 0, err
		}
		var nodeList corev1.NodeList
		if err := workload.List(ctx, &nodeList); err != nil {
			return 0, err
		}
		var pods corev1.PodList
		if err := workload.List(ctx, &pods, client.InNamespace("kube-system")); err != nil {
			return 0, err
		}
		return len(nodeList.Items) + len(pods.Items), nil
	}, harness.Timeout, harness.Interval).Should(BeZero())
}

// answers holds what the fake API servers answer: the version of each URL that answers.
var answers = struct {
	sync.Mutex
	versions map[string]string
}{versions: map[string]string{}}

// resetAnswers makes no API server answer.
func resetAnswers() {
	answers.Lock()
	answers.versions = map[string]string{}
	answers.Unlock()
	harness.APIServers.AnswerReady(func(server string) bool {
		answers.Lock()
		defer answers.Unlock()
		_, ok := answers.versions[server]
		return ok
	})
	harness.APIServers.AnswerVersion(func(server string) (string, error) {
		answers.Lock()
		defer answers.Unlock()
		if version, ok := answers.versions[server]; ok {
			return version, nil
		}
		return harness.NoVersion(server)
	})
}

// rig is a cluster of the specs: an Etcd object of one member, a ControlPlane object of one replica, and a NodePool
// object of two nodes, either the children of a Cluster object or created directly, with the player that plays the
// management cluster and the kubelets for them.
type rig struct {
	namespace string
	// name is the name of the ControlPlane object, and of the Cluster object when there is one.
	name string
	// cluster is the Cluster object, or nil when the layers are used alone.
	cluster *kubernetesimalv1alpha1.Cluster
	// poolName is the name of the NodePool object.
	poolName string
	members  *harness.MemberModel
	player   *player
	// images tells the fake images of the nodes which version each boot image reports.
	images *imageVersions
}

// server returns the URL of the API server of the control plane of a rig.
func (r *rig) server() string {
	return fmt.Sprintf("https://%s-apiserver.%s.svc:6443", r.name, r.namespace)
}

// newClusterRig creates a Cluster object at from with a pool "workers" of two nodes of oldImage, and plays it until the
// upgrade can begin: the etcd cluster is ready, every replica of the control plane runs from, the nodes are ready,
// and every Pod of the add-ons runs.
func newClusterRig(ctx context.Context, namespace string) *rig {
	r := &rig{namespace: namespace, name: namespace, poolName: namespace + "-workers"}
	r.members = harness.NewMemberModel(ctx, namespace)
	harness.WorkloadClusters.Serve(namespace, r.name)
	r.cluster = &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: r.name},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Version: from,
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     harness.ControlPlanePodCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{
				Version:   etcdVersion,
				Replicas:  ptr.To[int32](1),
				BootImage: nptest.ContainerDisk(etcdImage),
			},
			ControlPlane: kubernetesimalv1alpha1.ClusterControlPlaneSpec{Replicas: ptr.To[int32](1)},
			NodePools: []kubernetesimalv1alpha1.ClusterNodePoolSpec{{
				Name: "workers", Replicas: ptr.To[int32](nodes), BootImage: nptest.ContainerDisk(oldImage),
			}},
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, r.cluster)).To(Succeed())
	var etcd kubernetesimalv1alpha1.Etcd
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: r.name}, &etcd)
	}, within, harness.Interval).Should(Succeed())
	r.members.ServeEtcd(ctx, &etcd)
	r.members.Drive(harness.AnyMember, harness.SettledAt(ctx, r.members, &etcd, 1, etcdVersion))
	r.start(ctx)
	return r
}

// newLayersRig creates an Etcd object, a ControlPlane object at from, and a NodePool object of two nodes of oldImage
// that names the control plane, with no Cluster object, and plays them until the upgrade can begin.
func newLayersRig(ctx context.Context, namespace string) *rig {
	r := &rig{namespace: namespace, name: namespace, poolName: namespace + "-workers"}
	etcd, members := harness.NewEtcdWithModel(ctx, namespace)
	r.members = members
	members.Drive(harness.AnyMember, harness.SettledAt(ctx, members, etcd, 1, "3.5.1"))
	harness.WorkloadClusters.Serve(namespace, r.name)
	harness.NewControlPlane(ctx, namespace, r.name, etcd.Name, harness.WorkloadServiceCIDR)
	pool := kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: r.poolName},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: r.name},
			Replicas:        ptr.To[int32](nodes),
			BootImage:       nptest.ContainerDisk(oldImage),
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, &pool)).To(Succeed())
	r.start(ctx)
	return r
}

// start makes the fake images of the nodes report the versions of their boot images, starts the player, and waits
// until the cluster is settled at from.
func (r *rig) start(ctx context.Context) {
	r.images = newImageVersions()
	nptest.RunImages(ctx, r.pool(ctx), r.images.imageOf)
	r.player = startPlayer(ctx, r)
	EventuallyWithOffset(2, r.settledAt(ctx, from, oldImage), upgradeWithin, harness.Interval).Should(Succeed())
}

// pool reads the NodePool object of a rig.
func (r *rig) pool(ctx context.Context) *kubernetesimalv1alpha1.NodePool {
	var pool kubernetesimalv1alpha1.NodePool
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: r.poolName}, &pool)
	}, within, harness.Interval).Should(Succeed())
	return &pool
}

// controlPlane reads the ControlPlane object of a rig.
func (r *rig) controlPlane(ctx context.Context) (*kubernetesimalv1alpha1.ControlPlane, error) {
	var cp kubernetesimalv1alpha1.ControlPlane
	err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: r.name}, &cp)
	return &cp, err
}

// at returns a function that reads status.version of the ControlPlane object of a rig, "" while it has none.
func (r *rig) at(ctx context.Context) func() (string, error) {
	return func() (string, error) {
		cp, err := r.controlPlane(ctx)
		if err != nil {
			return "", err
		}
		return ptr.Deref(cp.Status.Version, ""), nil
	}
}

// clusterStatus returns a function that reads the status of the Cluster object of a rig.
func (r *rig) clusterStatus(ctx context.Context) func() (kubernetesimalv1alpha1.ClusterStatus, error) {
	return func() (kubernetesimalv1alpha1.ClusterStatus, error) {
		var current kubernetesimalv1alpha1.Cluster
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(r.cluster), &current)
		return current.Status, err
	}
}

// changeCluster changes the Cluster object of a rig as a user would.
func (r *rig) changeCluster(ctx context.Context, change func(*kubernetesimalv1alpha1.Cluster)) int64 {
	cluster := &kubernetesimalv1alpha1.Cluster{}
	cluster.SetNamespace(r.namespace)
	cluster.SetName(r.name)
	harness.Change(ctx, harness.K8sClient, cluster, func() { change(cluster) })
	return cluster.Generation
}

// upgradeCluster changes spec.version and the boot image of the pool of the Cluster object of a rig in one update,
// and returns the generation that the update gave the object.
func (r *rig) upgradeCluster(ctx context.Context, version, image string) int64 {
	return r.changeCluster(ctx, func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.Version = version
		c.Spec.NodePools[0].BootImage = nptest.ContainerDisk(image)
	})
}

// changeControlPlaneVersion changes spec.version of the ControlPlane object of a rig directly.
func (r *rig) changeControlPlaneVersion(ctx context.Context, version string) {
	cp := &kubernetesimalv1alpha1.ControlPlane{}
	cp.SetNamespace(r.namespace)
	cp.SetName(r.name)
	harness.Change(ctx, harness.K8sClient, cp, func() { cp.Spec.Version = version })
}

// changePoolImage changes spec.bootImage of the NodePool object of a rig directly.
func (r *rig) changePoolImage(ctx context.Context, image string) {
	pool := &kubernetesimalv1alpha1.NodePool{}
	pool.SetNamespace(r.namespace)
	pool.SetName(r.poolName)
	harness.Change(ctx, harness.K8sClient, pool, func() { pool.Spec.BootImage = nptest.ContainerDisk(image) })
}

// settledAt returns a function that returns an error until the cluster of a rig is at a version and its pool has its
// nodes, all of them of an image and ready: status.version of the control plane is the version, its condition
// VersionUpToDate is True and current, and every node of the pool is of the image and ready.
func (r *rig) settledAt(ctx context.Context, version, image string) func() error {
	return func() error {
		cp, err := r.controlPlane(ctx)
		if err != nil {
			return err
		}
		if v := ptr.Deref(cp.Status.Version, ""); v != version {
			return fmt.Errorf("the control plane is at %q", v)
		}
		c := meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
		if c == nil || c.Status != metav1.ConditionTrue || c.ObservedGeneration != cp.Generation {
			return fmt.Errorf("the condition VersionUpToDate is %v", c)
		}
		pool := r.pool(ctx)
		poolNodes, err := nptest.PoolNodes(ctx, pool)()
		if err != nil {
			return err
		}
		if len(poolNodes) != nodes {
			return fmt.Errorf("the pool has the nodes %v", poolNodes)
		}
		// Each node is checked on its own: the status of the pool can still count nodes that are gone or not ready,
		// until a controller writes it again.
		for name, node := range poolNodes {
			if node.Image != image {
				return fmt.Errorf("the node %s is of the image %s", name, node.Image)
			}
			if node.Removing || !node.Ready {
				return fmt.Errorf("the node %s is removing %t, ready %t", name, node.Removing, node.Ready)
			}
		}
		if pool.Status.ReadyReplicas != nodes || pool.Status.Replicas != nodes {
			return fmt.Errorf("the pool has %d nodes, %d of them ready", pool.Status.Replicas,
				pool.Status.ReadyReplicas)
		}
		return nil
	}
}

// imageVersions tells the fake images of the nodes which Kubernetes version each boot image reports: oldImage from,
// newImage to, unless a spec says otherwise.
type imageVersions struct {
	mu       sync.Mutex
	versions map[string]string
}

func newImageVersions() *imageVersions {
	return &imageVersions{versions: map[string]string{oldImage: from, newImage: to}}
}

// set makes the nodes of an image report a version from now on.
func (v *imageVersions) set(image, version string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.versions[image] = version
}

// imageOf returns the fake image of a boot image, as nptest.RunImages asks for it.
func (v *imageVersions) imageOf(image string, _ int) *fakeimage.Image {
	v.mu.Lock()
	defer v.mu.Unlock()
	version, ok := v.versions[image]
	if !ok {
		return nil
	}
	fake := fakeimage.Good(version)
	return &fake
}

// player plays, until the spec ends, what envtest does not run for the cluster of a rig: the Deployment controller of
// the management cluster, which replaces the replicas of each component of the control plane whenever its Pod template
// changes and makes them ready; the API server, which presents its certificate and answers with the version of its
// replicas once they are all of the new Pod template; and the kubelets of the nodes, which make a node ready once
// kubeadm join ran on it and run the Pods of kube-proxy, the agent of the tunnel, and CoreDNS there. A spec holds a
// component to keep its replicas as they are, or makes the new replicas of the API server never ready.
type player struct {
	r *rig

	mu sync.Mutex
	// held are the components whose replicas are kept as they are, by the suffix of their Deployment.
	held map[string]bool
	// neverReady makes the new replicas of the API server never become ready.
	neverReady bool

	stop chan struct{}
	done chan struct{}
}

// startPlayer starts the player of a rig, until the spec ends.
func startPlayer(ctx context.Context, r *rig) *player {
	p := &player{r: r, held: map[string]bool{}, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer GinkgoRecover()
		defer close(p.done)
		ticker := time.NewTicker(harness.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				p.tick(ctx)
			}
		}
	}()
	DeferCleanup(p.Stop)
	return p
}

// Stop stops the player and returns when it has stopped.
func (p *player) Stop() {
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	<-p.done
}

// hold keeps the replicas of the components of some suffixes as they are, or lets them be replaced again.
func (p *player) hold(held bool, suffixes ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, suffix := range suffixes {
		p.held[suffix] = held
	}
}

// holdAll keeps the replicas of every component as they are, or lets them be replaced again.
func (p *player) holdAll(held bool) {
	p.hold(held, "-apiserver", "-controller-manager", "-scheduler")
}

// setNeverReady makes the new replicas of the API server never ready, or lets them become ready.
func (p *player) setNeverReady(neverReady bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.neverReady = neverReady
}

func (p *player) state() (held map[string]bool, neverReady bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	held = map[string]bool{}
	for k, v := range p.held {
		held[k] = v
	}
	return held, p.neverReady
}

// tick plays one round. Every error is left for the next round: the player runs outside of the spec, so it cannot
// fail it.
func (p *player) tick(ctx context.Context) {
	held, neverReady := p.state()
	r := p.r
	for _, c := range components {
		if held[c.suffix] {
			continue
		}
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: r.name + c.suffix},
			&deployment); err != nil {
			continue
		}
		replicas := ptr.Deref(deployment.Spec.Replicas, 1)
		ready := replicas
		if c.suffix == "-apiserver" && neverReady {
			ready = 0
		}
		want := appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           replicas,
			UpdatedReplicas:    replicas,
			ReadyReplicas:      ready,
			AvailableReplicas:  ready,
		}
		if deployment.Status.ObservedGeneration != want.ObservedGeneration ||
			deployment.Status.UpdatedReplicas != want.UpdatedReplicas ||
			deployment.Status.ReadyReplicas != want.ReadyReplicas || deployment.Status.Replicas != want.Replicas {
			deployment.Status = want
			if err := harness.K8sClient.Status().Update(ctx, &deployment); err != nil {
				continue
			}
		}
		if c.suffix == "-apiserver" && ready == replicas {
			p.answer(ctx, tagOf(&deployment, c.container))
		}
	}
	p.playNodes(ctx)
	removeTerminatingPods(ctx)
}

// removeTerminatingPods removes every Pod of kube-system of the workload cluster that is being deleted, such as after
// an eviction by a drain, as the kubelet of its node does once its containers have stopped.
func removeTerminatingPods(ctx context.Context) {
	workload := harness.WorkloadClusters.Admin()
	var pods corev1.PodList
	if err := workload.List(ctx, &pods, client.InNamespace("kube-system")); err != nil {
		return
	}
	for i := range pods.Items {
		if !pods.Items[i].DeletionTimestamp.IsZero() {
			_ = workload.Delete(ctx, &pods.Items[i], client.GracePeriodSeconds(0))
		}
	}
}

// answer makes the API server of the rig present its certificate, answer that it is ready, and answer with a version.
func (p *player) answer(ctx context.Context, version string) {
	var secret corev1.Secret
	if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: p.r.namespace,
		Name: p.r.name + "-apiserver-tls"}, &secret); err != nil {
		return
	}
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	if err != nil {
		return
	}
	harness.APIServers.Present(p.r.server(), certificate)
	answers.Lock()
	answers.versions[p.r.server()] = version
	answers.Unlock()
}

// tagOf returns the tag of the image of a container of a Deployment.
func tagOf(deployment *appsv1.Deployment, container string) string {
	for _, c := range deployment.Spec.Template.Spec.Containers {
		if c.Name == container {
			return c.Image[strings.LastIndex(c.Image, ":")+1:]
		}
	}
	return ""
}

// playNodes makes every node of the pool on whose machine kubeadm join ran ready, and runs the Pods of the add-ons on
// it, as its kubelet would.
func (p *player) playNodes(ctx context.Context) {
	var pool kubernetesimalv1alpha1.NodePool
	if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: p.r.namespace, Name: p.r.poolName},
		&pool); err != nil {
		return
	}
	addresses, err := nptest.NodeAddresses(ctx, &pool)
	if err != nil {
		return
	}
	first := true
	for address, name := range addresses {
		joined := false
		for _, call := range harness.Machines.CallsTo(address) {
			if nptest.IsJoin(call) {
				joined = true
				break
			}
		}
		if !joined {
			continue
		}
		// A node that is drained keeps no Pod that the drain evicted: the kubelet of a cordoned node starts none.
		if cordoned, err := markReady(ctx, name); err != nil || cordoned {
			continue
		}
		runPod(ctx, "kube-proxy-"+name, name, "kube-proxy", &appsv1.DaemonSet{}, "kube-proxy")
		runPod(ctx, "konnectivity-agent-"+name, name, "konnectivity-agent", &appsv1.DaemonSet{},
			"konnectivity-agent")
		if first {
			runPod(ctx, "coredns-"+name, name, "coredns", &appsv1.Deployment{}, "coredns")
			first = false
		}
	}
}

// markReady makes the Node object of a node ready, and creates it first unless it exists, as nptest.MarkNode does. It
// says whether the node is unschedulable.
func markReady(ctx context.Context, name string) (bool, error) {
	workload := harness.WorkloadClusters.Admin()
	node := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{corev1.LabelHostname: name}}}
	if err := workload.Get(ctx, client.ObjectKeyFromObject(&node), &node); apierrors.IsNotFound(err) {
		if err := workload.Create(ctx, &node); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	for _, c := range node.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			return node.Spec.Unschedulable, nil
		}
	}
	node.Status.Conditions = []corev1.NodeCondition{{
		Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady",
		LastHeartbeatTime: metav1.Now(), LastTransitionTime: metav1.Now(),
	}}
	return node.Spec.Unschedulable, workload.Status().Update(ctx, &node)
}

// runPod runs a ready Pod of kube-system on a node with the labels of the Pods of a DaemonSet or a Deployment of the
// workload cluster, unless it runs already or the owner is not written yet.
func runPod(ctx context.Context, name, node, container string, owner client.Object, ownerName string) {
	workload := harness.WorkloadClusters.Admin()
	if err := workload.Get(ctx, types.NamespacedName{Namespace: "kube-system", Name: ownerName}, owner); err != nil {
		return
	}
	var labels map[string]string
	switch o := owner.(type) {
	case *appsv1.DaemonSet:
		labels = o.Spec.Template.Labels
	case *appsv1.Deployment:
		labels = o.Spec.Template.Labels
	}
	pod := &corev1.Pod{}
	if err := workload.Get(ctx, types.NamespacedName{Namespace: "kube-system", Name: name}, pod); err == nil {
		if len(pod.Status.Conditions) > 0 {
			return
		}
	} else {
		pod = &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name, Labels: labels},
			Spec: corev1.PodSpec{
				NodeName:   node,
				Containers: []corev1.Container{{Name: container, Image: "registry.k8s.io/pause:3.10"}},
			},
		}
		if err := workload.Create(ctx, pod); err != nil {
			return
		}
	}
	pod.Status = corev1.PodStatus{
		Phase:      corev1.PodRunning,
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: container, Image: pod.Spec.Containers[0].Image, Ready: true,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}},
		}},
	}
	_ = workload.Status().Update(ctx, pod)
}

// watch samples a rig while a spec runs and records every moment that breaks UPG-062 or UPG-063 before the control
// plane is at to: a node of the pool that is unschedulable, a node of oldImage that is removed or being removed, and
// the starts of the samples in which the control plane was not at to, which bound the joins of the nodes of newImage.
// It also records every moment in which the condition Available of the Cluster object is not True (CLUSTER-177).
type watch struct {
	r *rig

	mu         sync.Mutex
	violations []string
	// lastBefore is the start of the last sample in which the control plane was not at to.
	lastBefore time.Time
	// oldNodes are the nodes of oldImage when the watch started.
	oldNodes []string

	stop chan struct{}
	done chan struct{}
}

// startWatch starts a watch of a rig, until the spec ends or Stop is called.
func startWatch(ctx context.Context, r *rig) *watch {
	old, err := nptest.NodesFrom(ctx, r.pool(ctx), oldImage)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	w := &watch{r: r, oldNodes: old, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer GinkgoRecover()
		defer close(w.done)
		ticker := time.NewTicker(harness.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
				w.sample(ctx)
			}
		}
	}()
	DeferCleanup(w.Stop)
	return w
}

// Stop stops the watch and returns when it has stopped.
func (w *watch) Stop() {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	<-w.done
}

func (w *watch) record(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.violations = append(w.violations, fmt.Sprintf(time.Now().Format(time.StampMilli)+" "+format, args...))
}

func (w *watch) sample(ctx context.Context) {
	start := time.Now()
	if w.r.cluster != nil {
		if status, err := w.r.clusterStatus(ctx)(); err == nil {
			c := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeAvailable)
			if c == nil || c.Status != metav1.ConditionTrue {
				w.record("the condition Available of the Cluster object is %v", c)
			}
		}
	}
	at, err := w.r.at(ctx)()
	if err != nil || at == to {
		return
	}
	w.mu.Lock()
	w.lastBefore = start
	w.mu.Unlock()
	workload := harness.WorkloadClusters.Admin()
	var pool kubernetesimalv1alpha1.NodePool
	if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: w.r.namespace, Name: w.r.poolName},
		&pool); err != nil {
		return
	}
	poolNodes, err := nptest.PoolNodes(ctx, &pool)()
	if err != nil {
		return
	}
	for name := range poolNodes {
		var node corev1.Node
		if err := workload.Get(ctx, types.NamespacedName{Name: name}, &node); err == nil && node.Spec.Unschedulable {
			w.record("the node %s is unschedulable while the control plane is at %s", name, at)
		}
	}
	for _, name := range w.oldNodes {
		var node kubernetesimalv1alpha1.WorkerNode
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: w.r.namespace, Name: name}, &node)
		if err != nil || !node.DeletionTimestamp.IsZero() {
			w.record("the node %s of the old image is removed while the control plane is at %s", name, at)
		}
	}
}

// expectNoViolation stops the watch and expects that it recorded nothing.
func (w *watch) expectNoViolation() {
	w.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	ExpectWithOffset(1, w.violations).To(BeEmpty())
}

// expectNoEarlyJoin expects that kubeadm join ran on no node of newImage before the last sample in which the control
// plane was not at to (UPG-062), and that the nodes of newImage joined.
func (w *watch) expectNoEarlyJoin(ctx context.Context) {
	w.mu.Lock()
	lastBefore := w.lastBefore
	w.mu.Unlock()
	ExpectWithOffset(1, lastBefore).NotTo(BeZero(), "the watch never saw the control plane before the upgrade")
	pool := w.r.pool(ctx)
	added, err := nptest.NodesFrom(ctx, pool, newImage)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, added).NotTo(BeEmpty())
	for _, name := range added {
		joined := false
		for _, call := range nptest.CallsToNode(ctx, pool, name) {
			if nptest.IsJoin(call) {
				joined = true
				ExpectWithOffset(1, call.At).To(BeTemporally(">=", lastBefore),
					"the node %s of %s joined while the control plane was not at %s yet", name, to, to)
			}
		}
		ExpectWithOffset(1, joined).To(BeTrue(), "the node %s did not join", name)
	}
}

// componentVersions returns a function that reads the tag of the image of the Pod template of each component of the
// control plane of a rig, by the suffix of its Deployment.
func (r *rig) componentVersions(ctx context.Context) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		versions := map[string]string{}
		for _, c := range components {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: r.namespace,
				Name: r.name + c.suffix}, &deployment); err != nil {
				return nil, err
			}
			versions[c.suffix] = tagOf(&deployment, c.container)
		}
		return versions, nil
	}
}

// allAt returns the versions of componentVersions of a control plane whose components all run a version.
func allAt(version string) map[string]string {
	return map[string]string{"-apiserver": version, "-controller-manager": version, "-scheduler": version}
}

// unchangedByTheUpgrade returns a function that reads what a Kubernetes upgrade does not change (UPG-068): the
// generation of the Etcd object, and of each object that the operator writes into the workload cluster other than the
// DaemonSet kube-proxy and the ConfigMap kubeadm-config, or its resourceVersion for a kind that has no generation.
func (r *rig) unchangedByTheUpgrade(ctx context.Context) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		generations := map[string]string{}
		var etcd kubernetesimalv1alpha1.EtcdList
		if err := harness.K8sClient.List(ctx, &etcd, client.InNamespace(r.namespace)); err != nil {
			return nil, err
		}
		for _, e := range etcd.Items {
			generations["Etcd "+e.Name] = fmt.Sprintf("generation %d", e.Generation)
		}
		for _, obj := range append(append(harness.ObjectsForJoining(), harness.AddonObjects()...),
			harness.TunnelObjects()...) {
			key := client.ObjectKeyFromObject(obj)
			if key.Name == "kubeadm-config" {
				continue
			}
			if _, ok := obj.(*appsv1.DaemonSet); ok && key.Name == "kube-proxy" {
				continue
			}
			if err := harness.WorkloadClusters.Admin().Get(ctx, key, obj); err != nil {
				return nil, err
			}
			if obj.GetGeneration() != 0 {
				generations[harness.WorkloadObjectNameOf(obj)] = fmt.Sprintf("generation %d", obj.GetGeneration())
			} else {
				generations[harness.WorkloadObjectNameOf(obj)] = "resourceVersion " + obj.GetResourceVersion()
			}
		}
		return generations, nil
	}
}

// clusterCondition matches a status of a Cluster object whose condition of a type has a status and a reason, and a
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

// kubernetesVersionUpToDateType is the type of the condition of CLUSTER-176.
const kubernetesVersionUpToDateType = "KubernetesVersionUpToDate"

// kubernetesVersionUpToDate matches a status whose condition KubernetesVersionUpToDate has a status, a reason, and a
// message that matches.
func kubernetesVersionUpToDate(
	status metav1.ConditionStatus,
	reason string,
	message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return clusterCondition(kubernetesVersionUpToDateType, status, reason, message)
}

// currentCondition matches a status whose condition of a type has a status and a reason and observed a generation.
func currentCondition(conditionType string, status metav1.ConditionStatus, reason string,
	generation int64) gomegatypes.GomegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", conditionType),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("ObservedGeneration", generation),
	)))
}

// statusVersion matches a status of a Cluster object whose status.version is a version.
func statusVersion(version string) gomegatypes.GomegaMatcher {
	return HaveField("Version", HaveValue(Equal(version)))
}

// clusterEvents returns a function that reads the reasons of every event that was recorded for the Cluster object
// of a rig.
func (r *rig) clusterEvents(ctx context.Context) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(r.namespace)); err != nil {
			return nil, err
		}
		var reasons []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind == "Cluster" && event.Regarding.Name == r.name {
				reasons = append(reasons, event.Reason)
			}
		}
		return reasons, nil
	}
}

// componentGenerations returns a function that reads the generation of the Deployment of each component of the
// control plane of a rig, which changes with every change of its Pod template.
func (r *rig) componentGenerations(ctx context.Context) func() (map[string]int64, error) {
	return func() (map[string]int64, error) {
		generations := map[string]int64{}
		for _, c := range components {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: r.namespace,
				Name: r.name + c.suffix}, &deployment); err != nil {
				return nil, err
			}
			generations[c.suffix] = deployment.Generation
		}
		return generations, nil
	}
}
