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

package status

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-130 to NP-134, objects with expected names that the operator does not own. Each spec creates
// an object under a name that the operator is going to use, before the operator does, and without the owner
// reference that the operator would set. The removal of a node in NP-134 is a change of spec.replicas. The specs of
// the package deletion check in addition that the deletion of a node pool removes the objects that the operator owns.

// foreignLabel marks the objects that the specs create in the way of the operator.
const foreignLabel = "test.kubernetesimal.kkohtaka.org/foreign"

// haveNameConflict matches a status whose condition NameConflict has a value and a message that matches, with the
// reason of NP-133.
func haveNameConflict(status metav1.ConditionStatus, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	reason := kubernetesimalv1alpha1.NodePoolReasonNoConflict
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.NodePoolReasonObjectNotOwned
	}
	return nptest.HaveCondition(kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict, status, reason, message)
}

// naming matches a text that names the kind and the name of an object.
func naming(kind, name string) gomegatypes.GomegaMatcher {
	return SatisfyAll(ContainSubstring(kind), ContainSubstring(name))
}

// nameConflictEvents returns the notes of the events of the type Warning with the reason NameConflict that were
// recorded for a NodePool object.
func nameConflictEvents(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(pool.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "NodePool" || event.Regarding.Name != pool.Name ||
				event.Regarding.UID != pool.UID {
				continue
			}
			if event.Type == corev1.EventTypeWarning && event.Reason == "NameConflict" {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}

// foreignObject is an object that a spec puts in the way of the operator, and what the operator must leave as it is.
type foreignObject struct {
	kind string
	obj  client.Object
	// unchanged returns what of the object the operator must not change. For a Secret that is the whole object,
	// which its resource version stands for. The fake KubeVirt writes the status of every virtual machine, so for a
	// virtual machine it is its metadata and its specification.
	unchanged func(client.Object) any
}

func wholeObject(o client.Object) any {
	return o.GetResourceVersion()
}

func metadataAndSpec(o client.Object) any {
	return map[string]any{
		"labels":            o.GetLabels(),
		"annotations":       o.GetAnnotations(),
		"ownerReferences":   o.GetOwnerReferences(),
		"finalizers":        o.GetFinalizers(),
		"deletionTimestamp": o.GetDeletionTimestamp(),
		"spec":              o.(*kubevirtv1.VirtualMachineInstance).Spec,
	}
}

func foreignSecret(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "Secret",
		obj: &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			StringData: map[string]string{
				"userdata":       "#cloud-config\n",
				"ssh-privatekey": "not mine",
				"ssh-publickey":  "not mine",
			},
		},
		unchanged: wholeObject,
	}
}

func foreignVirtualMachine(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "VirtualMachineInstance",
		obj: &kubevirtv1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: kubevirtv1.VirtualMachineInstanceSpec{
				Domain: kubevirtv1.DomainSpec{Resources: kubevirtv1.ResourceRequirements{}},
			},
		},
		unchanged: metadataAndSpec,
	}
}

// create creates the object, and returns what the operator must leave as it is.
func (f *foreignObject) create(ctx context.Context) any {
	f.obj.SetLabels(map[string]string{foreignLabel: "true"})
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, f.obj)).To(Succeed())
	state, err := f.state(ctx)()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return state
}

// state returns what of the object the operator must leave as it is, or an error when the object is gone.
func (f *foreignObject) state(ctx context.Context) func() (any, error) {
	return func() (any, error) {
		current := f.obj.DeepCopyObject().(client.Object)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), current); err != nil {
			return nil, err
		}
		return f.unchanged(current), nil
	}
}

// controller returns the UID that the controller reference of the object of the name of the foreign object names,
// or an empty UID when it has none or does not exist.
func (f *foreignObject) controller(ctx context.Context) func() (types.UID, error) {
	return func() (types.UID, error) {
		current := f.obj.DeepCopyObject().(client.Object)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), current); err != nil {
			return "", client.IgnoreNotFound(err)
		}
		if owner := metav1.GetControllerOf(current); owner != nil {
			return owner.UID, nil
		}
		return "", nil
	}
}

// remove deletes the object and waits until it is gone.
func (f *foreignObject) remove(ctx context.Context) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, f.obj)).To(Succeed())
	EventuallyWithOffset(1, func() bool {
		current := f.obj.DeepCopyObject().(client.Object)
		return apierrors.IsNotFound(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), current))
	}, harness.Timeout, harness.Interval).Should(BeTrue())
}

var _ = Describe("Objects with expected names that the operator does not own", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// newHeldNode creates an available control plane and a node pool of one node, and holds the node back before the
	// operator creates its first object, the Secret of its host key, so that the spec can put an object in the way.
	// It returns the pool, the name of the node, and the UID of its WorkerNode object, which owns the objects of the
	// node. release lets the node go on.
	newHeldNode := func() (pool *kubernetesimalv1alpha1.NodePool, node string, owner types.UID, release func()) {
		nptest.AvailableControlPlane(ctx, namespace)
		harness.Writes.FailNamed(namespace, "Secret", func(name string) bool {
			return strings.HasSuffix(name, "-ssh-host-keypair")
		})
		pool = nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		node = waitForWorkerNode(ctx, namespace)
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())
		return pool, node, nodes[node], harness.Writes.Reset
	}

	ownMachine := func(name string) func() (types.UID, error) {
		return (&foreignObject{obj: &kubevirtv1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		}}).controller(ctx)
	}

	nodeObjects := []struct {
		description string
		object      func(namespace, node string) *foreignObject
	}{
		{"the virtual machine of a node", foreignVirtualMachine},
		{"the cloud-init Secret of a node", func(namespace, node string) *foreignObject {
			return foreignSecret(namespace, node+"-userdata")
		}},
		{"the Secret of the host key of a node", func(namespace, node string) *foreignObject {
			return foreignSecret(namespace, node+"-ssh-host-keypair")
		}},
	}

	for _, o := range nodeObjects {
		It(fmt.Sprintf("[NP-130] [NP-131] [NP-132] [NP-133] leaves %s alone while it is not owned, reports it, and "+
			"continues within a minute after it is gone", o.description), func() {
			pool, node, owner, release := newHeldNode()
			foreign := o.object(namespace, node)
			before := foreign.create(ctx)
			release()

			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))
			Eventually(nameConflictEvents(ctx, pool), nptest.Within, harness.Interval).
				Should(ContainElement(naming(foreign.kind, foreign.obj.GetName())))

			// A kubelet in the virtual machine of that name would make the node ready, if the operator used it.
			nptest.MarkReady(ctx, node)
			Consistently(foreign.state(ctx), nptest.NoProgressFor, harness.Interval).Should(Equal(before))
			if foreign.kind == "Secret" {
				Expect(ownMachine(node)()).To(BeEmpty(), "the operator created the virtual machine of the node")
			}
			Expect(nptest.PoolStatus(ctx, pool)()).To(SatisfyAll(
				HaveField("ReadyReplicas", int32(0)),
				haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())),
			))

			foreign.remove(ctx)
			Eventually(foreign.controller(ctx), nptest.Within, harness.Interval).Should(Equal(owner))
			Eventually(ownMachine(node), nptest.Within, harness.Interval).Should(Equal(owner))
			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
				haveNameConflict(metav1.ConditionFalse, BeEmpty()),
				HaveField("ReadyReplicas", int32(1)),
			))
		})

		It(fmt.Sprintf("[NP-130] [NP-134] does not delete %s that it does not own when the node is removed",
			o.description), func() {
			pool, node, _, release := newHeldNode()
			foreign := o.object(namespace, node)
			before := foreign.create(ctx)
			release()
			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			nptest.Scale(ctx, pool, 0)
			Eventually(nptest.WorkerNodes(ctx, namespace), nptest.Within, harness.Interval).Should(BeEmpty())
			Eventually(func() (int, error) {
				var nodes kubernetesimalv1alpha1.WorkerNodeList
				err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace))
				return len(nodes.Items), err
			}, nptest.Within, harness.Interval).Should(BeZero(), "the removal of the node did not complete")
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})

		It(fmt.Sprintf("[NP-130] [NP-134] does not delete %s that it does not own when the NodePool object is deleted",
			o.description), func() {
			pool, node, _, release := newHeldNode()
			foreign := o.object(namespace, node)
			before := foreign.create(ctx)
			release()
			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			deletePool(ctx, pool)
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})
	}

	It("[NP-130] [NP-134] does not delete the SSH key pair of the node pool that it does not own when the NodePool "+
		"object is deleted", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		foreign := foreignSecret(namespace, "pool-"+namespace+"-ssh-keypair")
		before := foreign.create(ctx)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

		deletePool(ctx, pool)
		Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
	})

	It("[NP-130] [NP-131] [NP-132] [NP-133] creates no node while the SSH key pair of the node pool is not owned, and "+
		"continues within a minute after it is gone", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		foreign := foreignSecret(namespace, "pool-"+namespace+"-ssh-keypair")
		before := foreign.create(ctx)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))

		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))
		Eventually(nameConflictEvents(ctx, pool), nptest.Within, harness.Interval).
			Should(ContainElement(naming(foreign.kind, foreign.obj.GetName())))
		Consistently(foreign.state(ctx), nptest.NoProgressFor, harness.Interval).Should(Equal(before))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(BeEmpty())
		Expect(nptest.MachineNames(ctx, pool)()).To(BeEmpty())

		foreign.remove(ctx)
		Eventually(foreign.controller(ctx), nptest.Within, harness.Interval).Should(Equal(pool.UID))
		names := nptest.WaitForMachines(ctx, pool, 1)
		// The virtual machine is given the public key of the operator's key pair, not the one of the object that was
		// in the way.
		own := harness.GetSecret(ctx, namespace, foreign.obj.GetName())
		vmis, err := nptest.Machines(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		Expect(fmt.Sprint(harness.GetCloudConfig(ctx, vmis[names[0]]))).To(SatisfyAll(
			ContainSubstring(string(own.Data["ssh-publickey"][:40])),
			Not(ContainSubstring("not mine")),
		))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))
	})

	It("[NP-133] records another event when the condition comes to name another object", func() {
		pool, node, _, release := newHeldNode()
		hostKey := foreignSecret(namespace, node+"-ssh-host-keypair")
		hostKey.create(ctx)
		machine := foreignVirtualMachine(namespace, node)
		machine.create(ctx)
		release()

		// The operator creates the objects of a node in turn, the Secret of the host key first, so the condition
		// names that Secret first.
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(hostKey.kind, hostKey.obj.GetName())))
		Eventually(nameConflictEvents(ctx, pool), nptest.Within, harness.Interval).
			Should(ConsistOf(naming(hostKey.kind, hostKey.obj.GetName())))
		status, err := nptest.PoolStatus(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		first := condition(status, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict)

		// Once the Secret is gone, the virtual machine of the node is in the way. The condition stays True, as its
		// lastTransitionTime shows, and comes to name the virtual machine.
		hostKey.remove(ctx)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			haveNameConflict(metav1.ConditionTrue, naming(machine.kind, machine.obj.GetName())),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict),
				HaveField("LastTransitionTime", Equal(first.LastTransitionTime)),
			))),
		))
		Eventually(nameConflictEvents(ctx, pool), nptest.Within, harness.Interval).Should(ConsistOf(
			naming(hostKey.kind, hostKey.obj.GetName()),
			naming(machine.kind, machine.obj.GetName()),
		))
	})

	It("[NP-133] has no condition NameConflict when no object is in the way", func() {
		pool, _ := nptest.ReadyPool(ctx, namespace, 1)
		Consistently(func() (*metav1.Condition, error) {
			status, err := nptest.PoolStatus(ctx, pool)()
			if err != nil {
				return nil, err
			}
			return condition(status, kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict), nil
		}, 2*time.Second, harness.Interval).Should(BeNil())
		Expect(nameConflictEvents(ctx, pool)()).To(BeEmpty())
	})
})
