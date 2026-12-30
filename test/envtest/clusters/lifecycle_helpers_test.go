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
	"sort"

	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// operatorFinalizer is the finalizer of the operator, which a Cluster object holds until its children are gone.
const operatorFinalizer = "kubernetesimal.kkohtaka.org/finalizer"

// warningEvents returns a function that reads the notes of the events of the type Warning with a reason that were
// recorded for a Cluster object.
func warningEvents(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	reason string,
) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind == "Cluster" && event.Regarding.Name == cluster.Name &&
				event.Type == corev1.EventTypeWarning && event.Reason == reason {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}

// deleteChild deletes a child directly, as a user would, with an ordinary delete.
func deleteChild(ctx context.Context, namespace string, c child) {
	obj, err := c.get(ctx, namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, obj)).To(Succeed())
}

// disown removes the owner references of a child, as a user would.
func disown(ctx context.Context, namespace string, c child) client.Object {
	return changeChild(ctx, namespace, c, func(obj client.Object) { obj.SetOwnerReferences(nil) })
}

// deleteCluster deletes a Cluster object with an ordinary delete, as kubectl delete does.
func deleteCluster(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, cluster)).To(Succeed())
}

// clusterGone returns a function that says whether a Cluster object is gone.
func clusterGone(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (bool, error) {
	return func() (bool, error) {
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &kubernetesimalv1alpha1.Cluster{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}
}

// emptyStatus empties the status of a Cluster object through the status subresource. The operator writes the status
// too, so the object is read again and emptied again after a conflict. It returns the object as the API server
// answered the update that emptied it: the operator may have written the status again before any read after it.
func emptyStatus(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.Cluster {
	var current kubernetesimalv1alpha1.Cluster
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return err
		}
		current.Status = kubernetesimalv1alpha1.ClusterStatus{}
		return harness.K8sClient.Status().Update(ctx, &current)
	})).To(Succeed())
	return &current
}

// created matches a status whose status.initialization says that the Etcd and the ControlPlane object have existed.
// A field that is not to be set is to be absent, and status.initialization is absent when neither is set.
func created(etcd, controlPlane bool) gomegatypes.GomegaMatcher {
	if !etcd && !controlPlane {
		return HaveField("Initialization", BeNil())
	}
	field := func(set bool) gomegatypes.GomegaMatcher {
		if set {
			return HaveValue(BeTrue())
		}
		return BeNil()
	}
	return HaveField("Initialization", HaveValue(SatisfyAll(
		HaveField("EtcdCreated", field(etcd)),
		HaveField("ControlPlaneCreated", field(controlPlane)),
	)))
}

// lost matches a status whose conditions Available and Ready say that a child is lost, with a message that names it
// and says how.
func lost(c child, how string) gomegatypes.GomegaMatcher {
	reason := kubernetesimalv1alpha1.ClusterReasonEtcdLost
	if c.kind == "ControlPlane" {
		reason = kubernetesimalv1alpha1.ClusterReasonControlPlaneLost
	}
	message := Equal("The " + c.kind + " object " + c.name + " is lost: " + how + ".")
	return SatisfyAll(available(metav1.ConditionFalse, reason, message), ready(metav1.ConditionFalse, reason, message))
}

// beingDeleted matches a status whose conditions say that the Cluster object is being deleted, and that names the
// children that are left.
func beingDeleted(left ...child) gomegatypes.GomegaMatcher {
	message := "The Cluster object is being deleted, and no child is left."
	if len(left) > 0 {
		message = "The Cluster object is being deleted, and these children are left: "
		for i, c := range left {
			if i > 0 {
				message += ", "
			}
			message += c.String()
		}
		message += "."
	}
	return SatisfyAll(
		available(metav1.ConditionFalse, kubernetesimalv1alpha1.ClusterReasonDeleting,
			Equal("The Cluster object is being deleted.")),
		ready(metav1.ConditionFalse, kubernetesimalv1alpha1.ClusterReasonDeleting, Equal(message)),
	)
}

// deletionState is what a test sees of a child of a Cluster object that is being deleted.
type deletionState struct {
	Exists bool
	// Deleting is whether deletion of the child was requested.
	Deleting bool
	// Finalizers are the finalizers of the child, which tell an ordinary delete from one in the foreground or one
	// that orphans the dependents.
	Finalizers []string
	Generation int64
}

// deletionStateOf returns a function that reads the deletion state of a child.
func deletionStateOf(ctx context.Context, namespace string, c child) func() (deletionState, error) {
	return func() (deletionState, error) {
		obj, err := c.get(ctx, namespace)
		if apierrors.IsNotFound(err) {
			return deletionState{}, nil
		}
		if err != nil {
			return deletionState{}, err
		}
		return deletionState{
			Exists:     true,
			Deleting:   !obj.GetDeletionTimestamp().IsZero(),
			Finalizers: obj.GetFinalizers(),
			Generation: obj.GetGeneration(),
		}, nil
	}
}

// beingDeletedOrGone matches the deletion state of a child whose deletion was requested with an ordinary delete, or
// that is gone.
func beingDeletedOrGone() gomegatypes.GomegaMatcher {
	return SatisfyAny(
		HaveField("Exists", BeFalse()),
		SatisfyAll(
			HaveField("Deleting", BeTrue()),
			HaveField("Finalizers", Not(ContainElement(metav1.FinalizerDeleteDependents))),
			HaveField("Finalizers", Not(ContainElement(metav1.FinalizerOrphanDependents))),
		),
	)
}

// leftOf returns a function that reads the names of the objects of a namespace that remain of a cluster: the
// children, the Secrets, the Services, the virtual machines, and the PersistentVolumeClaims.
func leftOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return remainingOf(ctx, cluster, false)
}

// leftOfButGarbage is leftOf without the objects that wait for the garbage collector: those with owner references
// whose owners are all gone. envtest runs no garbage collector, so these remain in the tests, while a cluster of
// Kubernetes removes them.
func leftOfButGarbage(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return remainingOf(ctx, cluster, true)
}

func remainingOf(
	ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, skipGarbage bool,
) func() ([]string, error) {
	return func() ([]string, error) {
		var left []string
		lists := []struct {
			kind string
			list client.ObjectList
		}{
			{"Etcd", &kubernetesimalv1alpha1.EtcdList{}},
			{"ControlPlane", &kubernetesimalv1alpha1.ControlPlaneList{}},
			{"NodePool", &kubernetesimalv1alpha1.NodePoolList{}},
			{"Secret", &corev1.SecretList{}},
			{"Service", &corev1.ServiceList{}},
			{"PersistentVolumeClaim", &corev1.PersistentVolumeClaimList{}},
			{"VirtualMachineInstance", &kubevirtv1.VirtualMachineInstanceList{}},
		}
		for _, l := range lists {
			if err := harness.K8sClient.List(ctx, l.list, client.InNamespace(cluster.Namespace)); err != nil {
				return nil, err
			}
			items, err := meta.ExtractList(l.list)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				obj := item.(client.Object)
				if skipGarbage {
					garbage, err := awaitsGarbageCollection(ctx, obj)
					if err != nil {
						return nil, err
					}
					if garbage {
						continue
					}
				}
				left = append(left, l.kind+" "+obj.GetName())
			}
		}
		sort.Strings(left)
		return left, nil
	}
}

// awaitsGarbageCollection says whether an object has owner references and none of its owners exists anymore.
func awaitsGarbageCollection(ctx context.Context, obj client.Object) (bool, error) {
	owners := obj.GetOwnerReferences()
	if len(owners) == 0 {
		return false, nil
	}
	for _, ref := range owners {
		owner := &unstructured.Unstructured{}
		owner.SetAPIVersion(ref.APIVersion)
		owner.SetKind(ref.Kind)
		err := harness.K8sClient.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: ref.Name}, owner)
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			return false, err
		case owner.GetUID() == ref.UID:
			return false, nil
		}
	}
	return true, nil
}

// userNodePool creates a NodePool object of a user that names the ControlPlane object of a cluster, with no node.
func userNodePool(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, name string) client.Object {
	obj := &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: name},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: cluster.Name},
			Replicas:        ptr.To[int32](0),
			BootImage:       containerDisk(nodeImage),
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, obj)).To(Succeed())
	return obj
}

// holdChildren holds every child of a Cluster object with the finalizer of the tests, and returns them by child.
func holdChildren(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) map[child]client.Object {
	held := map[child]client.Object{}
	for _, c := range expectedChildren(cluster) {
		held[c] = holdObject(ctx, cluster.Namespace, c)
	}
	return held
}
