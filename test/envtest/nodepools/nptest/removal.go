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

package nptest

import (
	"context"
	"fmt"
	"slices"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// What the specs of removing nodes share. envtest runs no kubelet, so a Pod that is bound to a Node and is evicted
// stays terminating until the test removes it, as the kubelet of a ready Node would once its containers have stopped.
// Each spec puts its Pods into a namespace of the workload cluster that has the name of the namespace of the spec.

// WorkloadNamespace creates the namespace of the workload cluster that has the name of the namespace of a spec.
func WorkloadNamespace(ctx context.Context, namespace string) {
	ns := corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
	gomega.ExpectWithOffset(1, Workload().Create(ctx, &ns)).To(gomega.Succeed())
}

// ReplicaSetPod makes a Pod one that a ReplicaSet controls.
func ReplicaSetPod(pod *corev1.Pod) {
	pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{
		APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web", UID: "uid-web", Controller: ptr.To(true),
	})
}

// DaemonSetPod makes a Pod one that a DaemonSet controls.
func DaemonSetPod(pod *corev1.Pod) {
	pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{
		APIVersion: "apps/v1", Kind: "DaemonSet", Name: "agent", UID: "uid-agent", Controller: ptr.To(true),
	})
}

// StaticPod makes a Pod the mirror Pod of a static Pod.
func StaticPod(pod *corev1.Pod) {
	pod.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "hash"}
}

// Labeled gives a Pod the label app with a value.
func Labeled(app string) func(*corev1.Pod) {
	return func(pod *corev1.Pod) { pod.Labels = map[string]string{"app": app} }
}

// PodOn creates a Pod in the workload cluster that is bound to the Node of a name, and runs on it.
func PodOn(ctx context.Context, namespace, name, node string, mutate ...func(*corev1.Pod)) {
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.PodSpec{
			NodeName:   node,
			Containers: []corev1.Container{{Name: "main", Image: "registry.k8s.io/pause:3.10"}},
		},
	}
	for _, m := range mutate {
		m(&pod)
	}
	gomega.ExpectWithOffset(1, Workload().Create(ctx, &pod)).To(gomega.Succeed())
	// The Pod runs and is ready, as the kubelet would report. The Eviction API ignores the PodDisruptionBudgets of a
	// Pod that is pending, and evicts it.
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	gomega.ExpectWithOffset(1, Workload().Status().Update(ctx, &pod)).To(gomega.Succeed())
}

// PodState returns a function that reads a Pod of the workload cluster, or nil once it is gone.
func PodState(ctx context.Context, namespace, name string) func() (*corev1.Pod, error) {
	return func() (*corev1.Pod, error) {
		var pod corev1.Pod
		if err := Workload().Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pod); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		return &pod, nil
	}
}

// BeEvicted matches a Pod that is being deleted, as an eviction that the API server accepted leaves it.
func BeEvicted() gomega.OmegaMatcher {
	return gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("DeletionTimestamp", gomega.Not(gomega.BeNil())))
}

// BeUntouched matches a Pod that exists and is not being deleted.
func BeUntouched() gomega.OmegaMatcher {
	return gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("DeletionTimestamp", gomega.BeNil()))
}

// RemovePod removes a Pod at once, as the kubelet does once the containers of an evicted Pod have stopped.
func RemovePod(ctx context.Context, namespace, name string) {
	pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	gomega.ExpectWithOffset(1, client.IgnoreNotFound(Workload().Delete(ctx, &pod, client.GracePeriodSeconds(0)))).To(gomega.Succeed())
}

// BlockEvictions creates a PodDisruptionBudget in the workload cluster that allows no eviction of the Pods with the
// label app of a value. envtest runs no controller that computes its status, so the test writes the status that the
// disruption controller would write for one healthy Pod.
func BlockEvictions(ctx context.Context, namespace, name, app string) {
	pdb := policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MinAvailable: ptr.To(intstr.FromInt32(1)),
			Selector:     &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}},
		},
	}
	gomega.ExpectWithOffset(1, Workload().Create(ctx, &pdb)).To(gomega.Succeed())
	pdb.Status = policyv1.PodDisruptionBudgetStatus{
		ObservedGeneration: pdb.Generation,
		DisruptionsAllowed: 0,
		CurrentHealthy:     1,
		DesiredHealthy:     1,
		ExpectedPods:       1,
	}
	gomega.ExpectWithOffset(1, Workload().Status().Update(ctx, &pdb)).To(gomega.Succeed())
}

// UnblockEvictions deletes a PodDisruptionBudget of blockEvictions, as a user who changes what blocks a drain.
func UnblockEvictions(ctx context.Context, namespace, name string) {
	pdb := policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	gomega.ExpectWithOffset(1, Workload().Delete(ctx, &pdb)).To(gomega.Succeed())
}

// NodeObject returns a function that reads the Node object of a name in the workload cluster, or nil once it is gone.
func NodeObject(ctx context.Context, name string) func() (*corev1.Node, error) {
	return func() (*corev1.Node, error) {
		var node corev1.Node
		if err := Workload().Get(ctx, client.ObjectKey{Name: name}, &node); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		return &node, nil
	}
}

// BeCordoned matches a Node object that is marked unschedulable.
func BeCordoned() gomega.OmegaMatcher {
	return gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("Spec.Unschedulable", gomega.BeTrue()))
}

// BeSchedulable matches a Node object that exists and is not marked unschedulable.
func BeSchedulable() gomega.OmegaMatcher {
	return gomega.And(gomega.Not(gomega.BeNil()), gomega.HaveField("Spec.Unschedulable", gomega.BeFalse()))
}

// The states of a VirtualMachineInstance that MachineState returns.
const (
	MachineRunning  = "running"
	MachineDeleting = "deleting"
	MachineGone     = "gone"
)

// MachineState returns a function that says whether the VirtualMachineInstance of a name exists, is being deleted,
// or is gone.
func MachineState(ctx context.Context, namespace, name string) func() (string, error) {
	return func() (string, error) {
		var vmi kubevirtv1.VirtualMachineInstance
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi); err != nil {
			if apierrors.IsNotFound(err) {
				return MachineGone, nil
			}
			return "", err
		}
		if !vmi.DeletionTimestamp.IsZero() {
			return MachineDeleting, nil
		}
		return MachineRunning, nil
	}
}

// HoldMachine keeps the VirtualMachineInstance of a name while it is being deleted, as KubeVirt keeps one until its
// virtual machine has stopped, until release is called. release is also called when the spec ends. The operator
// creates the VirtualMachineInstance of a WorkerNode after the WorkerNode, so HoldMachine waits for it to exist: a
// machine that is not there yet would otherwise not be held at all.
func HoldMachine(ctx context.Context, namespace, name string) (release func()) {
	change := func(change func(client.Object) bool, mustExist bool) {
		gomega.EventuallyWithOffset(2, func() error {
			var vmi kubevirtv1.VirtualMachineInstance
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi); err != nil {
				if mustExist {
					return err
				}
				return client.IgnoreNotFound(err)
			}
			if !change(&vmi) {
				return nil
			}
			err := harness.K8sClient.Update(ctx, &vmi)
			if mustExist {
				return err
			}
			return client.IgnoreNotFound(err)
		}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
	}
	change(func(o client.Object) bool { return controllerutil.AddFinalizer(o, HoldFinalizer) }, true)
	release = func() {
		change(func(o client.Object) bool { return controllerutil.RemoveFinalizer(o, HoldFinalizer) }, false)
	}
	ginkgo.DeferCleanup(release)
	return release
}

// WorkerNodeExists returns a function that says whether the WorkerNode object of a name exists, being deleted or not.
func WorkerNodeExists(ctx context.Context, namespace, name string) func() (bool, error) {
	return func() (bool, error) {
		_, err := WorkerNode(ctx, namespace, name)()
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
}

// NodeWritesFor returns the writes that the controller of the nodes made for the workload cluster of the control
// plane of a namespace.
func NodeWritesFor(namespace string) []harness.WorkloadCall {
	var writes []harness.WorkloadCall
	for _, write := range WritesFor(namespace) {
		if write.Caller == harness.WorkerNodeCaller {
			writes = append(writes, write)
		}
	}
	return writes
}

// EvictionOf returns how a WorkloadCall names the eviction of a Pod.
func EvictionOf(namespace, name string) string {
	return harness.WorkloadObjectName("Pod", namespace, name) + " eviction"
}

// Evictions returns a function that counts the evictions of a Pod that the controller of the nodes created for the
// workload cluster of the control plane of a namespace.
func Evictions(namespace, podNamespace, podName string) func() int {
	return func() int {
		count := 0
		for _, write := range NodeWritesFor(namespace) {
			if write.Request == "SubResourceCreate" && write.Object == EvictionOf(podNamespace, podName) {
				count++
			}
		}
		return count
	}
}

// ExpectNoPodDeleted checks that the controller of the nodes deleted no Pod of the workload cluster of the control
// plane of a namespace other than through an eviction.
func ExpectNoPodDeleted(namespace string) {
	for _, write := range NodeWritesFor(namespace) {
		if write.Request == "Delete" || write.Request == "DeleteAllOf" {
			gomega.ExpectWithOffset(1, write.Object).NotTo(gomega.HavePrefix("Pod "), "the node controller deleted %s", write.Object)
		}
	}
}

// WaitForNewMachine waits until the nodes of a NodePool object have exactly a number of VirtualMachineInstances, one
// of which is not one of the known ones, and returns the name of that one.
func WaitForNewMachine(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, count int, known ...string) string {
	var added string
	gomega.EventuallyWithOffset(1, func() error {
		names, err := MachineNames(ctx, pool)()
		if err != nil {
			return err
		}
		if len(names) != count {
			return fmt.Errorf("the node pool has %d virtual machines: %v", len(names), names)
		}
		added = ""
		for _, name := range names {
			if !slices.Contains(known, name) {
				if added != "" {
					return fmt.Errorf("the node pool has more than one new virtual machine: %v", names)
				}
				added = name
			}
		}
		if added == "" {
			return fmt.Errorf("the node pool has no new virtual machine: %v", names)
		}
		return nil
	}, Within, harness.Interval).Should(gomega.Succeed())
	return added
}
