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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// within is the bound of the requirements that say "within one minute".
	within = time.Minute
	// retryDelayCap is how long the operator can wait before it tries a failed round again: the delay doubles with
	// each failure in a row up to maxRetryDelay of controllers/cluster/reconciler.go, one minute, and a rejected write
	// is sent again at least once a minute (CLUSTER-134). A test that lets writes go through after they failed for a
	// while adds it to the wait for the first write that goes through: the next try can come up to a minute after
	// the last failure, and no requirement bounds that time from the moment the test lets the writes through.
	retryDelayCap = time.Minute
	// noProgressFor is how long a test watches that the operator does not do something. It is longer than the time
	// that the operator takes to create the children of a Cluster object when nothing is in the way.
	noProgressFor = 10 * time.Second

	// etcdImage and nodeImage are the boot images of the tests, pinned by digest as the schema requires.
	etcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	nodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@sha256:" +
		"d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69"

	// clusterServiceCIDR is spec.network.serviceCIDR of the Cluster objects of the tests: the network of Services of
	// the fake workload clusters.
	clusterServiceCIDR = harness.WorkloadServiceCIDR
	// clusterPodCIDR is spec.network.podCIDR of the Cluster objects of the tests.
	clusterPodCIDR = "10.244.0.0/16"
	// clusterNetworkPlugin is spec.network.plugin of the Cluster objects of the tests, unless a test sets another.
	// With None the operator installs no network plugin, and the fakes of the harness stand for a plugin of the
	// user's: a test makes the nodes and the add-ons ready itself.
	clusterNetworkPlugin = kubernetesimalv1alpha1.NetworkPluginNone

	// noPluginHint is what the message of the condition Ready of a Cluster object adds while spec.network.plugin is
	// None and the nodes or the add-ons are not ready (CLUSTER-113).
	noPluginHint = "The spec.network.plugin of the Cluster object is None, so the nodes become ready only once a " +
		"network plugin is installed in the workload cluster."

	// foreignLabel marks the objects that the tests create in the way of the operator.
	foreignLabel = "test.kubernetesimal.kkohtaka.org/foreign"
	// clusterFieldManager is the field manager under which the operator writes the children of a Cluster object.
	clusterFieldManager = "kubernetesimal-cluster-reconciler"
)

// setUp resets the fakes and creates the namespace of a spec.
func setUp(ctx context.Context) string {
	harness.ResetFakes()
	DeferCleanup(harness.ResetFakes)
	return harness.NewNamespace(ctx)
}

// containerDisk returns a boot image from a containerDisk.
func containerDisk(image string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image}}
}

// pool returns an entry of spec.nodePools with a number of nodes.
func pool(name string, replicas int32) kubernetesimalv1alpha1.ClusterNodePoolSpec {
	return kubernetesimalv1alpha1.ClusterNodePoolSpec{
		Name:      name,
		Replicas:  ptr.To(replicas),
		BootImage: containerDisk(nodeImage),
	}
}

// clusterObject returns a Cluster object with one member of etcd, one replica of the control plane, the network
// plugin None, and the pool "workers" of one node, after each change.
func clusterObject(namespace, name string, changes ...func(*kubernetesimalv1alpha1.Cluster)) *kubernetesimalv1alpha1.Cluster {
	cluster := &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Version: "v1.37.0",
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: clusterServiceCIDR,
				PodCIDR:     clusterPodCIDR,
				Plugin:      clusterNetworkPlugin,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{
				Version:   "3.7.5",
				Replicas:  ptr.To[int32](1),
				BootImage: containerDisk(etcdImage),
			},
			ControlPlane: kubernetesimalv1alpha1.ClusterControlPlaneSpec{Replicas: ptr.To[int32](1)},
			NodePools:    []kubernetesimalv1alpha1.ClusterNodePoolSpec{pool("workers", 1)},
		},
	}
	for _, change := range changes {
		change(cluster)
	}
	return cluster
}

// newCluster creates a Cluster object as clusterObject returns it.
func newCluster(
	ctx context.Context,
	namespace, name string,
	changes ...func(*kubernetesimalv1alpha1.Cluster),
) *kubernetesimalv1alpha1.Cluster {
	cluster := clusterObject(namespace, name, changes...)
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, cluster)).To(Succeed())
	return cluster
}

// withNetworkPlugin sets spec.network.plugin.
func withNetworkPlugin(plugin kubernetesimalv1alpha1.NetworkPlugin) func(*kubernetesimalv1alpha1.Cluster) {
	return func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Network.Plugin = plugin }
}

// withPools sets spec.nodePools.
func withPools(pools ...kubernetesimalv1alpha1.ClusterNodePoolSpec) func(*kubernetesimalv1alpha1.Cluster) {
	return func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.NodePools = pools }
}

// child names an object that a Cluster object is expected to have: its kind, the Go type of the kind, and its name.
type child struct {
	kind string
	name string
}

func (c child) String() string {
	return c.kind + " " + c.name
}

// newObject returns an empty object of the kind of the child.
func (c child) newObject() client.Object {
	switch c.kind {
	case "Etcd":
		return &kubernetesimalv1alpha1.Etcd{}
	case "ControlPlane":
		return &kubernetesimalv1alpha1.ControlPlane{}
	case "NodePool":
		return &kubernetesimalv1alpha1.NodePool{}
	}
	Fail("unknown kind " + c.kind)
	return nil
}

// get reads the child of a namespace.
func (c child) get(ctx context.Context, namespace string) (client.Object, error) {
	obj := c.newObject()
	err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: c.name}, obj)
	return obj, err
}

// expectedChildren returns the children that CLUSTER-020 names for a Cluster object, in the order Etcd,
// ControlPlane, and the entries of spec.nodePools.
func expectedChildren(cluster *kubernetesimalv1alpha1.Cluster) []child {
	children := []child{{"Etcd", cluster.Name}, {"ControlPlane", cluster.Name}}
	for _, p := range cluster.Spec.NodePools {
		children = append(children, child{"NodePool", cluster.Name + "-" + p.Name})
	}
	return children
}

// ownedBy returns an error unless the object has a controller reference to the Cluster object.
func ownedBy(obj client.Object, cluster *kubernetesimalv1alpha1.Cluster) error {
	owner := metav1.GetControllerOf(obj)
	switch {
	case owner == nil:
		return fmt.Errorf("the object has no controller reference")
	case owner.APIVersion != kubernetesimalv1alpha1.GroupVersion.String() || owner.Kind != "Cluster" ||
		owner.Name != cluster.Name || owner.UID != cluster.UID:
		return fmt.Errorf("the controller reference names %s %s %s (%s)", owner.APIVersion, owner.Kind, owner.Name,
			owner.UID)
	}
	return nil
}

// ownedChild returns a function that reads the child and returns an error unless it exists and the Cluster object
// owns it.
func ownedChild(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	c child,
) func() (client.Object, error) {
	return func() (client.Object, error) {
		obj, err := c.get(ctx, cluster.Namespace)
		if err != nil {
			return nil, err
		}
		if err := ownedBy(obj, cluster); err != nil {
			return nil, fmt.Errorf("%s: %w", c, err)
		}
		return obj, nil
	}
}

// waitForChildren waits until every child that CLUSTER-020 names for the Cluster object exists and is owned by it.
func waitForChildren(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	for _, c := range expectedChildren(cluster) {
		EventuallyWithOffset(1, ownedChild(ctx, cluster, c), within, harness.Interval).ShouldNot(BeNil(), "%s", c)
	}
}

// exists returns a function that says whether the child exists.
func exists(ctx context.Context, namespace string, c child) func() (bool, error) {
	return func() (bool, error) {
		_, err := c.get(ctx, namespace)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
}

// identity is what a test compares of a child to see whether it was created again or changed: its UID and its
// generation.
type identity struct {
	UID        types.UID
	Generation int64
}

// identities returns a function that reads the identity of each child of a Cluster object, by child.
func identities(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (map[string]identity, error) {
	return func() (map[string]identity, error) {
		found := map[string]identity{}
		for _, c := range expectedChildren(cluster) {
			obj, err := c.get(ctx, cluster.Namespace)
			if err != nil {
				return nil, err
			}
			found[c.String()] = identity{UID: obj.GetUID(), Generation: obj.GetGeneration()}
		}
		return found, nil
	}
}

// clusterStatus returns a function that reads the status of a Cluster object.
func clusterStatus(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
) func() (*kubernetesimalv1alpha1.ClusterStatus, error) {
	return func() (*kubernetesimalv1alpha1.ClusterStatus, error) {
		var current kubernetesimalv1alpha1.Cluster
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

// haveNameConflict matches a status of a Cluster object whose condition NameConflict has a status, the reason that
// CLUSTER-102 gives for it, and a message that matches.
func haveNameConflict(status metav1.ConditionStatus, message OmegaMatcher) OmegaMatcher {
	reason := kubernetesimalv1alpha1.ClusterReasonNoConflict
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.ClusterReasonObjectNotOwned
	}
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.ClusterConditionTypeNameConflict),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("Message", message),
	)))
}

// haveNoNameConflict matches a status of a Cluster object without the condition NameConflict.
func haveNoNameConflict() OmegaMatcher {
	return HaveField("Conditions", Not(ContainElement(
		HaveField("Type", kubernetesimalv1alpha1.ClusterConditionTypeNameConflict))))
}

// naming matches a text that names the kind and the name of an object.
func naming(c child) OmegaMatcher {
	return SatisfyAll(ContainSubstring(c.kind), ContainSubstring(c.name))
}

// nameConflictEvents returns the notes of the events of the type Warning with the reason NameConflict that were
// recorded for a Cluster object, in the order in which they were first seen.
func nameConflictEvents(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "Cluster" || event.Regarding.Name != cluster.Name {
				continue
			}
			if event.Type != corev1.EventTypeWarning || event.Reason != "NameConflict" {
				continue
			}
			notes = append(notes, event.Note)
		}
		return notes, nil
	}
}

// foreignChild creates an object under the name of a child, without an owner reference, as a user would, and returns
// it. The object is valid for its kind.
func foreignChild(ctx context.Context, namespace string, c child) client.Object {
	var obj client.Object
	switch c.kind {
	case "Etcd":
		obj = &kubernetesimalv1alpha1.Etcd{Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:   ptr.To("3.7.4"),
			Replicas:  ptr.To[int32](1),
			BootImage: ptr.To(containerDisk(etcdImage)),
		}}
	case "ControlPlane":
		obj = &kubernetesimalv1alpha1.ControlPlane{Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version: "v1.37.0",
			EtcdRef: kubernetesimalv1alpha1.LocalEtcdReference{Name: "someone-elses"},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: "10.112.32.0/20",
				PodCIDR:     "10.245.0.0/16",
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
		}}
	case "NodePool":
		obj = &kubernetesimalv1alpha1.NodePool{Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "someone-elses"},
			Replicas:        ptr.To[int32](0),
			BootImage:       containerDisk(nodeImage),
		}}
	}
	obj.SetNamespace(namespace)
	obj.SetName(c.name)
	obj.SetLabels(map[string]string{foreignLabel: "true"})
	obj.SetAnnotations(map[string]string{foreignLabel: "an annotation of the user"})
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, obj)).To(Succeed())
	return obj
}

// foreignState is what the operator must leave as it is of an object that it does not own, apart from what the
// controller of the object's own kind writes: the specification, the labels, the annotations, and the owner
// references, and whether the field manager of the Cluster controller has written any field of it. The controller of
// control planes writes spec.controlPlaneEndpoint of every ControlPlane object (CP-051), so that field is left out of
// the specification.
type foreignState struct {
	Spec            map[string]any
	Labels          map[string]string
	Annotations     map[string]string
	OwnerReferences []metav1.OwnerReference
	ClusterWrites   []string
}

// stateOf returns a function that reads the state of an object that the operator does not own.
func stateOf(ctx context.Context, obj client.Object) func() (*foreignState, error) {
	return func() (*foreignState, error) {
		current := &unstructured.Unstructured{}
		gvk, err := apiutilGVK(obj)
		if err != nil {
			return nil, err
		}
		current.SetGroupVersionKind(gvk)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
			return nil, err
		}
		spec, _ := current.Object["spec"].(map[string]any)
		delete(spec, "controlPlaneEndpoint")
		state := &foreignState{
			Spec:            spec,
			Labels:          current.GetLabels(),
			Annotations:     current.GetAnnotations(),
			OwnerReferences: current.GetOwnerReferences(),
		}
		for _, entry := range current.GetManagedFields() {
			if entry.Manager == clusterFieldManager {
				state.ClusterWrites = append(state.ClusterWrites, string(entry.Operation))
			}
		}
		return state, nil
	}
}

// apiutilGVK returns the group, version, and kind of a typed object of this API.
func apiutilGVK(obj client.Object) (schema.GroupVersionKind, error) {
	gvks, _, err := harness.K8sClient.Scheme().ObjectKinds(obj)
	if err != nil {
		return schema.GroupVersionKind{}, err
	}
	return gvks[0], nil
}

// remove deletes an object and waits until it is gone. An object of the same name that the operator creates in its
// place, with another UID, does not count as the object.
func remove(ctx context.Context, obj client.Object) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, obj)).To(Succeed())
	EventuallyWithOffset(1, func() (bool, error) {
		current := obj.DeepCopyObject().(client.Object)
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), current)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return err == nil && current.GetUID() != obj.GetUID(), err
	}, harness.Timeout, harness.Interval).Should(BeTrue())
}

// conditionTrue says whether a condition of a list is True.
func conditionTrue(conditions []metav1.Condition, conditionType string) bool {
	return meta.IsStatusConditionTrue(conditions, conditionType)
}

// resourceQuantity parses a quantity.
func resourceQuantity(value string) resource.Quantity {
	return resource.MustParse(value)
}
