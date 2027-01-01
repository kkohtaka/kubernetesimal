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

package nptest

import (
	"context"
	"crypto/tls"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	appsv1 "k8s.io/api/apps/v1"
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

// What the specs of node pools share. The control plane of a node pool is the ControlPlane object "cluster" of the
// namespace of the test. When a spec needs it to be available, it creates a ready Etcd object for it, serves its
// workload cluster with the second API server of harness.WorkloadClusters, and makes the fake API server answer that
// it is ready.
//
// envtest runs no kubelet and no virtual machine. Unless a spec says otherwise, every command that the operator runs
// in a virtual machine succeeds, so a node passes the check of its image and kubeadm join succeeds, and a node is made
// ready the way a kubelet that has joined would make it: the test creates the Node object of the name of the node in
// the workload cluster, with the condition Ready set to True.

const (
	// ControlPlaneName is the name of the ControlPlane object of every node pool of these specs.
	ControlPlaneName = "cluster"
	// Within is the bound of NP-013, NP-070, NP-123, NP-132, and NP-133: one minute.
	Within = time.Minute
	// NoProgressFor is how long a spec watches that the operator does not do something. It is longer than the delay
	// after which the operator looks again at what it waits for.
	NoProgressFor = 12 * time.Second
	// ImageDigest is the digest of the containerDisk of the specs.
	ImageDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// NodeImage is the containerDisk that the node pools of these specs boot from, unless a spec says otherwise.
	NodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@" + ImageDigest
	// OtherImage is a containerDisk of another repository, referenced by its digest alone.
	OtherImage = "quay.io/containerdisks/ubuntu@" + ImageDigest
)

// ContainerDisk returns a boot image of a containerDisk.
func ContainerDisk(image string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image}}
}

// NewPool creates the NodePool object "pool-<namespace>", whose control plane is "cluster", with a number of replicas
// and a boot image. The name is unique in the suite, so that the names of the nodes, which are the names of their
// Node objects in the one workload cluster of the suite, are unique too.
func NewPool(
	ctx context.Context,
	namespace string,
	replicas int32,
	image kubernetesimalv1alpha1.BootImage,
) *kubernetesimalv1alpha1.NodePool {
	pool := kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "pool-" + namespace},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: ControlPlaneName},
			Replicas:        ptr.To(replicas),
			BootImage:       image,
		},
	}
	gomega.ExpectWithOffset(1, harness.K8sClient.Create(ctx, &pool)).To(gomega.Succeed())
	return &pool
}

// ChangePool changes a NodePool object.
func ChangePool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, change func(*kubernetesimalv1alpha1.NodePool)) {
	gomega.EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.NodePool
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(pool), &current); err != nil {
			return err
		}
		change(&current)
		return harness.K8sClient.Update(ctx, &current)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// Scale sets spec.replicas of a NodePool object.
func Scale(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, replicas int32) {
	ChangePool(ctx, pool, func(p *kubernetesimalv1alpha1.NodePool) { p.Spec.Replicas = ptr.To(replicas) })
}

// GetPool reads a NodePool object.
func GetPool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (*kubernetesimalv1alpha1.NodePool, error) {
	return func() (*kubernetesimalv1alpha1.NodePool, error) {
		var current kubernetesimalv1alpha1.NodePool
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(pool), &current)
		return &current, err
	}
}

// PoolStatus reads the status of a NodePool object.
func PoolStatus(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
) func() (*kubernetesimalv1alpha1.NodePoolStatus, error) {
	return func() (*kubernetesimalv1alpha1.NodePoolStatus, error) {
		current, err := GetPool(ctx, pool)()
		if err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

// HaveCondition matches a status with a condition of a type, a status, a reason, and a message that matches, with
// the fields of NP-122: a lastTransitionTime and an observedGeneration.
func HaveCondition(
	conditionType string,
	status metav1.ConditionStatus,
	reason string,
	message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return gomega.HaveField("Conditions", gomega.ContainElement(gomega.SatisfyAll(
		gomega.HaveField("Type", conditionType),
		gomega.HaveField("Status", status),
		gomega.HaveField("Reason", reason),
		gomega.HaveField("Message", message),
		gomega.HaveField("LastTransitionTime.Time", gomega.Not(gomega.BeZero())),
		gomega.HaveField("ObservedGeneration", gomega.BeNumerically(">", 0)),
	)))
}

// HaveReady matches a status whose condition Ready is False with a reason, or True with the reason NodesReady.
func HaveReady(reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	status := metav1.ConditionFalse
	if reason == kubernetesimalv1alpha1.NodePoolReasonNodesReady {
		status = metav1.ConditionTrue
	}
	return HaveCondition(kubernetesimalv1alpha1.NodePoolConditionTypeReady, status, reason, message)
}

// HaveCounts matches a status with the counts of NP-120.
func HaveCounts(replicas, readyReplicas int32) gomegatypes.GomegaMatcher {
	return gomega.SatisfyAll(gomega.HaveField("Replicas", replicas), gomega.HaveField("ReadyReplicas", readyReplicas))
}

// IsNodeOf reports whether a name is the name of a node of a NodePool object, which starts with the name of the
// object and a hyphen (NP-080).
func IsNodeOf(pool *kubernetesimalv1alpha1.NodePool, name string) bool {
	return strings.HasPrefix(name, pool.Name+"-")
}

// Machines returns the VirtualMachineInstances of the nodes of a NodePool object, by name.
func Machines(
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
			if IsNodeOf(pool, vmis.Items[i].Name) {
				found[vmis.Items[i].Name] = &vmis.Items[i]
			}
		}
		return found, nil
	}
}

// MachineNames returns the sorted names of the VirtualMachineInstances of the nodes of a NodePool object.
func MachineNames(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() ([]string, error) {
	return func() ([]string, error) {
		found, err := Machines(ctx, pool)()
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

// MachineUIDs returns the UIDs of the VirtualMachineInstances of the nodes of a NodePool object, by name.
func MachineUIDs(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		found, err := Machines(ctx, pool)()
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

// WorkerNodes returns the WorkerNode objects of a namespace that are not being deleted, by name. Only node pools
// create them.
func WorkerNodes(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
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

// WaitForMachines waits until the nodes of a NodePool object have exactly a number of VirtualMachineInstances, and
// returns their names.
func WaitForMachines(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, count int) []string {
	var names []string
	gomega.EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		names, err = MachineNames(ctx, pool)()
		return names, err
	}, Within, harness.Interval).Should(gomega.HaveLen(count))
	return names
}

// Workload returns a client of the workload cluster with the credentials of its administrator.
func Workload() client.Client {
	return harness.WorkloadClusters.Admin()
}

// MarkNode makes the Node object of a node in the workload cluster ready or not ready, and creates it first unless it
// exists, with the label of its host name, as the kubelet of a node that has joined does. The API server of envtest
// records no metadata.managedFields, even of later writes, for a Node object that was created with nothing but a name.
func MarkNode(ctx context.Context, name string, ready bool) {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	gomega.EventuallyWithOffset(1, func() error {
		node := corev1.Node{ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{corev1.LabelHostname: name},
		}}
		if err := Workload().Get(ctx, client.ObjectKeyFromObject(&node), &node); apierrors.IsNotFound(err) {
			if err := Workload().Create(ctx, &node); err != nil {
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
		return Workload().Status().Update(ctx, &node)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}

// MarkReady makes the nodes of some names ready.
func MarkReady(ctx context.Context, names ...string) {
	for _, name := range names {
		MarkNode(ctx, name, true)
	}
}

// answering holds the URLs of the API servers of the control planes that answer that they are ready.
var answering = struct {
	sync.Mutex
	servers map[string]bool
}{servers: map[string]bool{}}

// serverOf returns the URL of the API server of the control plane of a namespace.
func serverOf(namespace string) string {
	return fmt.Sprintf("https://%s-apiserver.%s.svc:6443", ControlPlaneName, namespace)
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
	secret := harness.WaitForSecret(ctx, namespace, ControlPlaneName+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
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

// versions holds what the API servers of the control planes answer /version with, by URL, where it is not
// harness.ControlPlaneVersion. An empty version means that the server does not answer.
var versions = struct {
	sync.Mutex
	servers map[string]string
}{servers: map[string]string{}}

// answerVersions makes the fake API server answer /version as versions says.
func answerVersions() {
	harness.APIServers.AnswerVersion(func(server string) (string, error) {
		versions.Lock()
		defer versions.Unlock()
		version, ok := versions.servers[server]
		switch {
		case !ok:
			return harness.ControlPlaneVersion, nil
		case version == "":
			return harness.NoVersion(server)
		default:
			return version, nil
		}
	})
}

// resetVersions makes every API server answer /version with harness.ControlPlaneVersion.
func resetVersions() {
	versions.Lock()
	versions.servers = map[string]string{}
	versions.Unlock()
}

// AnswerVersion makes the API server of the control plane of a namespace answer /version with a version from now on,
// or not answer when the version is empty. Until a spec calls it, the server answers with harness.ControlPlaneVersion.
// The operator writes what the server answers into status.version of the ControlPlane object, which is the version
// that the control plane is at.
func AnswerVersion(namespace, version string) {
	versions.Lock()
	versions.servers[serverOf(namespace)] = version
	versions.Unlock()
}

// ControlPlaneVersion returns a function that reads status.version of the control plane of a namespace, or "" while it
// has none.
func ControlPlaneVersion(ctx context.Context, namespace string) func() (string, error) {
	return func() (string, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: ControlPlaneName}, &cp,
		); err != nil {
			return "", err
		}
		return ptr.Deref(cp.Status.Version, ""), nil
	}
}

// ControlPlaneAt makes the control plane of a namespace come to be at a version, which node pools read from
// status.version of the ControlPlane object: its API server answers the version, and the spec writes status.version.
// The operator writes status.version only when every replica of the control plane runs the version that the API server
// answers and the workload cluster names it (CP-061), which a spec of node pools cannot play for another version than
// spec.version, and it keeps the value that status.version has otherwise. The spec writes it again until it has held
// for a while, in case a pass of the operator that read it before wrote it back. It returns the moment at which the
// spec saw it hold.
func ControlPlaneAt(ctx context.Context, namespace, version string) time.Time {
	AnswerVersion(namespace, version)
	gomega.EventuallyWithOffset(1, func() error {
		current, err := ControlPlaneVersion(ctx, namespace)()
		if err != nil {
			return err
		}
		if current != version {
			cp := &kubernetesimalv1alpha1.ControlPlane{}
			if err := harness.K8sClient.Get(
				ctx, types.NamespacedName{Namespace: namespace, Name: ControlPlaneName}, cp,
			); err != nil {
				return err
			}
			cp.Status.Version = ptr.To(version)
			if err := harness.K8sClient.Status().Update(ctx, cp); err != nil {
				return err
			}
		}
		time.Sleep(versionHeldFor)
		if current, err = ControlPlaneVersion(ctx, namespace)(); err != nil {
			return err
		}
		if current != version {
			return fmt.Errorf("status.version is %q, not %q", current, version)
		}
		return nil
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
	return time.Now()
}

// versionHeldFor is how long status.version that ControlPlaneAt writes has to hold.
const versionHeldFor = 2 * time.Second

// rollOutControlPlane plays the management cluster for the control plane of a namespace: the Deployment of each
// component reports that its replicas are of its Pod template and ready, as CP-061 needs before the operator writes
// status.version.
func rollOutControlPlane(ctx context.Context, namespace string) {
	for _, component := range []string{"apiserver", "controller-manager", "scheduler"} {
		gomega.EventuallyWithOffset(2, func() error {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{
				Namespace: namespace, Name: ControlPlaneName + "-" + component,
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
		}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
	}
}

// Available returns a function that reads the status of the condition Available of the control plane of a
// namespace, or "" while it has none.
func Available(ctx context.Context, namespace string) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: ControlPlaneName}, &cp,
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
	gomega.EventuallyWithOffset(1, harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).
		Should(gomega.SatisfyAll(
			harness.HaveReady(metav1.ConditionTrue),
			gomega.HaveField("ServiceRef", gomega.Not(gomega.BeNil())),
			gomega.HaveField("CACertificateRef", gomega.Not(gomega.BeNil())),
			gomega.HaveField("CAPrivateKeyRef", gomega.Not(gomega.BeNil())),
		))
	return e
}

// ServedControlPlane creates a ready Etcd object and the ControlPlane object "cluster" of a namespace, and serves its
// workload cluster. The control plane is not available until its API server answers.
func ServedControlPlane(ctx context.Context, namespace string) {
	servedControlPlane(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginNone)
}

// servedControlPlane creates a ready Etcd object and the ControlPlane object "cluster" of a namespace with a network
// plugin, and serves its workload cluster.
func servedControlPlane(ctx context.Context, namespace string, plugin kubernetesimalv1alpha1.NetworkPlugin) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlaneWithPlugin(ctx, namespace, ControlPlaneName, e.Name, harness.WorkloadServiceCIDR, plugin)
	harness.WorkloadClusters.Serve(namespace, ControlPlaneName)
}

// MakeAvailable makes the API server of the control plane of a namespace answer and its replicas ready, and waits until
// the control plane is available and, unless its API server answers no version, until status.version shows the version
// that it answers.
func MakeAvailable(ctx context.Context, namespace string) {
	answer(ctx, namespace)
	rollOutControlPlane(ctx, namespace)
	gomega.EventuallyWithOffset(1, Available(ctx, namespace), harness.Timeout, harness.Interval).
		Should(gomega.Equal(metav1.ConditionTrue))
	// The control plane is at the version that its API server answers, unless it answers none.
	versions.Lock()
	version, ok := versions.servers[serverOf(namespace)]
	versions.Unlock()
	if !ok {
		version = harness.ControlPlaneVersion
	}
	if version != "" {
		gomega.EventuallyWithOffset(1, ControlPlaneVersion(ctx, namespace), harness.Timeout, harness.Interval).
			Should(gomega.Equal(version))
	}
}

// MakeUnavailable makes the API server of the control plane of a namespace answer that it is not ready, and waits
// until the control plane is not available.
func MakeUnavailable(ctx context.Context, namespace string) {
	stopAnswering(namespace)
	gomega.EventuallyWithOffset(1, Available(ctx, namespace), harness.Timeout, harness.Interval).
		Should(gomega.Equal(metav1.ConditionFalse))
}

// AvailableControlPlane creates the control plane of a namespace and waits until it is available.
func AvailableControlPlane(ctx context.Context, namespace string) {
	ServedControlPlane(ctx, namespace)
	MakeAvailable(ctx, namespace)
}

// AvailableControlPlaneWithPlugin makes an available control plane as AvailableControlPlane does, with a network
// plugin. The control plane of AvailableControlPlane has the network plugin None.
func AvailableControlPlaneWithPlugin(ctx context.Context, namespace string, plugin kubernetesimalv1alpha1.NetworkPlugin) {
	servedControlPlane(ctx, namespace, plugin)
	MakeAvailable(ctx, namespace)
}

// ReadyPool creates an available control plane and a NodePool object of a number of replicas in a namespace, makes
// its nodes ready, and waits until the pool is ready. It returns the pool and the names of its nodes.
func ReadyPool(
	ctx context.Context,
	namespace string,
	replicas int32,
) (*kubernetesimalv1alpha1.NodePool, []string) {
	AvailableControlPlane(ctx, namespace)
	pool := NewPool(ctx, namespace, replicas, ContainerDisk(NodeImage))
	names := WaitForMachines(ctx, pool, int(replicas))
	MarkReady(ctx, names...)
	gomega.EventuallyWithOffset(1, PoolStatus(ctx, pool), Within, harness.Interval).Should(gomega.SatisfyAll(
		HaveCounts(replicas, replicas),
		HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, gomega.Not(gomega.BeNil())),
	))
	return pool, names
}

// SetUp resets the fakes and creates the namespace of a spec. Each spec of the suite calls it from BeforeEach.
func SetUp(ctx context.Context) string {
	harness.ResetFakes()
	resetAnswers()
	resetVersions()
	answerVersions()
	ginkgo.DeferCleanup(func() {
		harness.ResetFakes()
		resetAnswers()
		resetVersions()
	})
	return harness.NewNamespace(ctx)
}

// HoldFinalizer is a finalizer of the tests that keeps an object that is being deleted, as KubeVirt keeps a
// VirtualMachineInstance until its virtual machine has stopped.
const HoldFinalizer = "test.kubernetesimal.kkohtaka.org/hold"

// BootSources returns the boot images of the VirtualMachineInstances of the nodes of a NodePool object, by name, and
// an error unless each of them boots from exactly one image, as harness.BootSourceOf says. The virtual machines of the
// etcd members of the namespace are left out.
func BootSources(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (map[string]harness.BootSource, error) {
	found, err := Machines(ctx, pool)()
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

// WritesFor returns the requests that write which the operator made for the workload cluster of the control plane of
// a namespace.
func WritesFor(namespace string) []harness.WorkloadCall {
	var writes []harness.WorkloadCall
	for _, call := range harness.WorkloadClusters.CallsFor(namespace, ControlPlaneName) {
		switch call.Request {
		case "Create", "Update", "Patch", "Apply", "Delete", "DeleteAllOf",
			"SubResourceCreate", "SubResourceUpdate", "SubResourcePatch", "SubResourceApply":
			writes = append(writes, call)
		}
	}
	return writes
}
