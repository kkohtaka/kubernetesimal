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

package nodepools

import (
	"context"
	"crypto/tls"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// What the specs of this suite share. The control plane of a node pool is the ControlPlane object "cluster" of the
// namespace of the test. When a spec needs it to be available, it creates a ready Etcd object for it, serves its
// workload cluster with the second API server of harness.WorkloadClusters, and makes the fake API server answer that
// it is ready.
//
// envtest runs no kubelet and no virtual machine. Unless a spec says otherwise, every command that the operator runs
// in a virtual machine succeeds, so a node passes the check of its image and kubeadm join succeeds, and a node is made
// ready the way a kubelet that has joined would make it: the test creates the Node object of the name of the node in
// the workload cluster, with the condition Ready set to True.

const (
	// controlPlaneName is the name of the ControlPlane object of every node pool of these specs.
	controlPlaneName = "cluster"
	// within is the bound of NP-013, NP-070, NP-123, NP-132, and NP-133: one minute.
	within = time.Minute
	// noProgressFor is how long a spec watches that the operator does not do something. It is longer than the delay
	// after which the operator looks again at what it waits for.
	noProgressFor = 12 * time.Second
	// imageDigest is the digest of the containerDisk of the specs.
	imageDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// nodeImage is the containerDisk that the node pools of these specs boot from, unless a spec says otherwise.
	nodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@" + imageDigest
	// otherImage is a containerDisk of another repository, referenced by its digest alone.
	otherImage = "quay.io/containerdisks/ubuntu@" + imageDigest
)

// containerDisk returns a boot image of a containerDisk.
func containerDisk(image string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image}}
}

// claimImage returns a boot image of a PersistentVolumeClaim.
func claimImage(name string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
	}
}

// newPool creates the NodePool object "pool-<namespace>", whose control plane is "cluster", with a number of replicas
// and a boot image. The name is unique in the suite, so that the names of the nodes, which are the names of their
// Node objects in the one workload cluster of the suite, are unique too.
func newPool(
	ctx context.Context,
	namespace string,
	replicas int32,
	image kubernetesimalv1alpha1.BootImage,
) *kubernetesimalv1alpha1.NodePool {
	pool := kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "pool-" + namespace},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: controlPlaneName},
			Replicas:        ptr.To(replicas),
			BootImage:       image,
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, &pool)).To(Succeed())
	return &pool
}

// changePool changes a NodePool object.
func changePool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, change func(*kubernetesimalv1alpha1.NodePool)) {
	EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.NodePool
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(pool), &current); err != nil {
			return err
		}
		change(&current)
		return harness.K8sClient.Update(ctx, &current)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// scale sets spec.replicas of a NodePool object.
func scale(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, replicas int32) {
	changePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) { p.Spec.Replicas = ptr.To(replicas) })
}

// deletePool deletes a NodePool object and waits until the deletion completes, that is, until the object is gone.
func deletePool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, pool)).To(Succeed())
	EventuallyWithOffset(1, func() bool {
		_, err := getPool(ctx, pool)()
		return apierrors.IsNotFound(err)
	}, within, harness.Interval).Should(BeTrue(), "the deletion of the NodePool object did not complete")
}

// getPool reads a NodePool object.
func getPool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (*kubernetesimalv1alpha1.NodePool, error) {
	return func() (*kubernetesimalv1alpha1.NodePool, error) {
		var current kubernetesimalv1alpha1.NodePool
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(pool), &current)
		return &current, err
	}
}

// poolStatus reads the status of a NodePool object.
func poolStatus(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
) func() (*kubernetesimalv1alpha1.NodePoolStatus, error) {
	return func() (*kubernetesimalv1alpha1.NodePoolStatus, error) {
		current, err := getPool(ctx, pool)()
		if err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

// haveCondition matches a status with a condition of a type, a status, a reason, and a message that matches, with
// the fields of NP-122: a lastTransitionTime and an observedGeneration.
func haveCondition(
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
		HaveField("LastTransitionTime.Time", Not(BeZero())),
		HaveField("ObservedGeneration", BeNumerically(">", 0)),
	)))
}

// haveReady matches a status whose condition Ready is False with a reason, or True with the reason NodesReady.
func haveReady(reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	status := metav1.ConditionFalse
	if reason == kubernetesimalv1alpha1.NodePoolReasonNodesReady {
		status = metav1.ConditionTrue
	}
	return haveCondition(kubernetesimalv1alpha1.NodePoolConditionTypeReady, status, reason, message)
}

// haveCounts matches a status with the counts of NP-120.
func haveCounts(replicas, readyReplicas int32) gomegatypes.GomegaMatcher {
	return SatisfyAll(HaveField("Replicas", replicas), HaveField("ReadyReplicas", readyReplicas))
}

// condition returns the condition of a type of a status, or nil.
func condition(status *kubernetesimalv1alpha1.NodePoolStatus, conditionType string) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, conditionType)
}

// isNodeOf reports whether a name is the name of a node of a NodePool object, which starts with the name of the
// object and a hyphen (NP-080).
func isNodeOf(pool *kubernetesimalv1alpha1.NodePool, name string) bool {
	return strings.HasPrefix(name, pool.Name+"-")
}

// machines returns the VirtualMachineInstances of the nodes of a NodePool object, by name.
func machines(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
) func() (map[string]*kubevirtv1.VirtualMachineInstance, error) {
	return func() (map[string]*kubevirtv1.VirtualMachineInstance, error) {
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(pool.Namespace)); err != nil {
			return nil, err
		}
		found := map[string]*kubevirtv1.VirtualMachineInstance{}
		for i := range vmis.Items {
			if isNodeOf(pool, vmis.Items[i].Name) {
				found[vmis.Items[i].Name] = &vmis.Items[i]
			}
		}
		return found, nil
	}
}

// bootSources returns the boot images of the VirtualMachineInstances of the nodes of a NodePool object, by name, and
// an error unless each of them boots from exactly one image, as harness.BootSourceOf says. The virtual machines of the
// etcd members of the namespace are left out.
func bootSources(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (map[string]harness.BootSource, error) {
	found, err := machines(ctx, pool)()
	if err != nil {
		return nil, err
	}
	sources := map[string]harness.BootSource{}
	for name, vmi := range found {
		source, err := harness.BootSourceOf(vmi)
		if err != nil {
			return nil, fmt.Errorf("virtual machine %q: %w", name, err)
		}
		sources[name] = source
	}
	return sources, nil
}

// machineNames returns the sorted names of the VirtualMachineInstances of the nodes of a NodePool object.
func machineNames(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() ([]string, error) {
	return func() ([]string, error) {
		found, err := machines(ctx, pool)()
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(found))
		for name := range found {
			names = append(names, name)
		}
		sort.Strings(names)
		return names, nil
	}
}

// machineUIDs returns the UIDs of the VirtualMachineInstances of the nodes of a NodePool object, by name.
func machineUIDs(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		found, err := machines(ctx, pool)()
		if err != nil {
			return nil, err
		}
		uids := map[string]types.UID{}
		for name, vmi := range found {
			uids[name] = vmi.UID
		}
		return uids, nil
	}
}

// workerNodes returns the WorkerNode objects of a namespace that are not being deleted, by name. Only node pools
// create them.
func workerNodes(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		var nodes kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		found := map[string]types.UID{}
		for i := range nodes.Items {
			if nodes.Items[i].DeletionTimestamp.IsZero() {
				found[nodes.Items[i].Name] = nodes.Items[i].UID
			}
		}
		return found, nil
	}
}

// waitForWorkerNode waits until a namespace has exactly one WorkerNode object, and returns its name.
func waitForWorkerNode(ctx context.Context, namespace string) string {
	var name string
	EventuallyWithOffset(1, func() error {
		nodes, err := workerNodes(ctx, namespace)()
		if err != nil {
			return err
		}
		if len(nodes) != 1 {
			return fmt.Errorf("the namespace has %d WorkerNode objects", len(nodes))
		}
		for name = range nodes {
		}
		return nil
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return name
}

// waitForMachines waits until the nodes of a NodePool object have exactly a number of VirtualMachineInstances, and
// returns their names.
func waitForMachines(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, count int) []string {
	var names []string
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		names, err = machineNames(ctx, pool)()
		return names, err
	}, within, harness.Interval).Should(HaveLen(count))
	return names
}

// workload returns a client of the workload cluster with the credentials of its administrator.
func workload() client.Client {
	return harness.WorkloadClusters.Admin()
}

// markNode makes the Node object of a node in the workload cluster ready or not ready, and creates it first unless it
// exists, as the kubelet of a node that has joined does.
func markNode(ctx context.Context, name string, ready bool) {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	EventuallyWithOffset(1, func() error {
		node := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := workload().Get(ctx, client.ObjectKeyFromObject(&node), &node); apierrors.IsNotFound(err) {
			if err := workload().Create(ctx, &node); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		node.Status.Conditions = []corev1.NodeCondition{{
			Type:               corev1.NodeReady,
			Status:             status,
			Reason:             "KubeletReady",
			LastHeartbeatTime:  metav1.Now(),
			LastTransitionTime: metav1.Now(),
		}}
		return workload().Status().Update(ctx, &node)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// markReady makes the nodes of some names ready.
func markReady(ctx context.Context, names ...string) {
	for _, name := range names {
		markNode(ctx, name, true)
	}
}

// answering holds the URLs of the API servers of the control planes that answer that they are ready.
var answering = struct {
	sync.Mutex
	servers map[string]bool
}{servers: map[string]bool{}}

// serverOf returns the URL of the API server of the control plane of a namespace.
func serverOf(namespace string) string {
	return fmt.Sprintf("https://%s-apiserver.%s.svc:6443", controlPlaneName, namespace)
}

// answerReady makes the fake API server answer for the servers in answering.
func answerReady() {
	harness.APIServers.AnswerReady(func(server string) bool {
		answering.Lock()
		defer answering.Unlock()
		return answering.servers[server]
	})
}

// answer makes the API server of the control plane of a namespace present its serving certificate, and answer that
// it is ready.
func answer(ctx context.Context, namespace string) {
	secret := harness.WaitForSecret(ctx, namespace, controlPlaneName+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	harness.APIServers.Present(serverOf(namespace), certificate)
	answering.Lock()
	answering.servers[serverOf(namespace)] = true
	answering.Unlock()
	answerReady()
}

// stopAnswering makes the API server of the control plane of a namespace answer that it is not ready.
func stopAnswering(namespace string) {
	answering.Lock()
	delete(answering.servers, serverOf(namespace))
	answering.Unlock()
	answerReady()
}

// resetAnswers makes no API server answer.
func resetAnswers() {
	answering.Lock()
	answering.servers = map[string]bool{}
	answering.Unlock()
}

// available returns a function that reads the status of the condition Available of the control plane of a
// namespace, or "" while it has none.
func available(ctx context.Context, namespace string) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: controlPlaneName}, &cp,
		); err != nil {
			return "", err
		}
		c := meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable)
		if c == nil {
			return "", nil
		}
		return c.Status, nil
	}
}

// readyEtcd creates an Etcd object of one member, and waits until it is ready.
func readyEtcd(ctx context.Context, namespace string) *kubernetesimalv1alpha1.Etcd {
	e, m := harness.NewEtcdWithModel(ctx, namespace)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
	EventuallyWithOffset(1, harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
		harness.HaveReady(metav1.ConditionTrue),
		HaveField("ServiceRef", Not(BeNil())),
		HaveField("CACertificateRef", Not(BeNil())),
		HaveField("CAPrivateKeyRef", Not(BeNil())),
	))
	return e
}

// servedControlPlane creates a ready Etcd object and the ControlPlane object "cluster" of a namespace, and serves its
// workload cluster. The control plane is not available until its API server answers.
func servedControlPlane(ctx context.Context, namespace string) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, controlPlaneName, e.Name, harness.WorkloadServiceCIDR)
	harness.WorkloadClusters.Serve(namespace, controlPlaneName)
}

// makeAvailable makes the API server of the control plane of a namespace answer, and waits until the control plane
// is available.
func makeAvailable(ctx context.Context, namespace string) {
	answer(ctx, namespace)
	EventuallyWithOffset(1, available(ctx, namespace), harness.Timeout, harness.Interval).
		Should(Equal(metav1.ConditionTrue))
}

// makeUnavailable makes the API server of the control plane of a namespace answer that it is not ready, and waits
// until the control plane is not available.
func makeUnavailable(ctx context.Context, namespace string) {
	stopAnswering(namespace)
	EventuallyWithOffset(1, available(ctx, namespace), harness.Timeout, harness.Interval).
		Should(Equal(metav1.ConditionFalse))
}

// availableControlPlane creates the control plane of a namespace and waits until it is available.
func availableControlPlane(ctx context.Context, namespace string) {
	servedControlPlane(ctx, namespace)
	makeAvailable(ctx, namespace)
}

// writesFor returns the requests that write which the operator made for the workload cluster of the control plane of
// a namespace.
func writesFor(namespace string) []harness.WorkloadCall {
	var writes []harness.WorkloadCall
	for _, call := range harness.WorkloadClusters.CallsFor(namespace, controlPlaneName) {
		switch call.Request {
		case "Create", "Update", "Patch", "Apply", "Delete", "DeleteAllOf",
			"SubResourceCreate", "SubResourceUpdate", "SubResourcePatch", "SubResourceApply":
			writes = append(writes, call)
		}
	}
	return writes
}

// readyPool creates an available control plane and a NodePool object of a number of replicas in a namespace, makes
// its nodes ready, and waits until the pool is ready. It returns the pool and the names of its nodes.
func readyPool(
	ctx context.Context,
	namespace string,
	replicas int32,
) (*kubernetesimalv1alpha1.NodePool, []string) {
	availableControlPlane(ctx, namespace)
	pool := newPool(ctx, namespace, replicas, containerDisk(nodeImage))
	names := waitForMachines(ctx, pool, int(replicas))
	markReady(ctx, names...)
	EventuallyWithOffset(1, poolStatus(ctx, pool), within, harness.Interval).Should(SatisfyAll(
		haveCounts(replicas, replicas),
		haveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
	))
	return pool, names
}

// setUp resets the fakes and creates the namespace of a spec. Each spec of the suite calls it from BeforeEach.
func setUp(ctx context.Context) string {
	harness.ResetFakes()
	resetAnswers()
	DeferCleanup(func() {
		harness.ResetFakes()
		resetAnswers()
	})
	return harness.NewNamespace(ctx)
}
