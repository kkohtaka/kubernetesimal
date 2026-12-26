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

package members

import (
	"context"
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim the requirements of docs/specs/etcd/spec.md about objects with expected names that the operator
// does not own, ETCD-100 to ETCD-104. Each test creates an object under a name that the operator is going to use,
// before the operator does, and without the owner reference that the operator would set.

const (
	// conflictSettledWithin is how soon the operator continues, and the condition NameConflict becomes False, once the
	// object in the way is gone, as ETCD-102 and ETCD-103 require.
	conflictSettledWithin = time.Minute
	// noProgressFor is how long a test watches that the operator makes no progress past an object that it does not
	// own. It is longer than the delay after which the operator looks at the object again.
	noProgressFor = 12 * time.Second
)

// nameConflictCondition is the condition type of ETCD-103.
const nameConflictCondition = kubernetesimalv1alpha1.EtcdConditionTypeNameConflict

// foreignLabel marks the objects that the tests create in the way of the operator.
const foreignLabel = "test.kubernetesimal.kkohtaka.org/foreign"

// haveNameConflict matches a status whose condition NameConflict has the given value and a message that matches,
// with the reason of ETCD-113 and the lastTransitionTime and observedGeneration of ETCD-112.
func haveNameConflict(status metav1.ConditionStatus, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	reason := kubernetesimalv1alpha1.EtcdReasonNoConflict
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.EtcdReasonObjectNotOwned
	}
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", nameConflictCondition),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("Message", message),
		HaveField("LastTransitionTime.Time", Not(BeZero())),
		HaveField("ObservedGeneration", BeNumerically(">", 0)),
	)))
}

// naming matches a text that names the kind and the name of an object.
func naming(kind, name string) gomegatypes.GomegaMatcher {
	return SatisfyAll(ContainSubstring(kind), ContainSubstring(name))
}

// nameConflictEvents returns the notes of the events of the type Warning with the reason NameConflict that were
// recorded for an Etcd object.
func nameConflictEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(e.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "Etcd" || event.Regarding.Name != e.Name || event.Regarding.UID != e.UID {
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

// componentNodes returns the names of the EtcdNode objects of an Etcd object, which are its members.
func componentNodes(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return func() ([]string, error) {
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(
			ctx,
			&nodes,
			client.InNamespace(e.Namespace),
			client.MatchingLabels{"app.kubernetes.io/part-of": e.Name},
		); err != nil {
			return nil, err
		}
		var names []string
		for i := range nodes.Items {
			names = append(names, nodes.Items[i].Name)
		}
		return names, nil
	}
}

// foreignObject is an object that a test puts in the way of the operator, and what the operator must leave as it is.
type foreignObject struct {
	kind string
	obj  client.Object
	// unchanged returns what of the object the operator must not change. For most kinds that is the whole object,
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

// ownersAndSpec is what of an EtcdNodeDeployment the Etcd reconciler must not change. The controller of the kind
// adds its finalizer to every EtcdNodeDeployment, and writes its status.
func ownersAndSpec(o client.Object) any {
	return map[string]any{
		"labels":            o.GetLabels(),
		"ownerReferences":   o.GetOwnerReferences(),
		"deletionTimestamp": o.GetDeletionTimestamp(),
		"spec":              o.(*kubernetesimalv1alpha1.EtcdNodeDeployment).Spec,
	}
}

// create creates the object, and records what the operator must leave as it is.
func (f *foreignObject) create(ctx context.Context) any {
	labels := f.obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[foreignLabel] = "true"
	f.obj.SetLabels(labels)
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

// controller returns the UID that the controller reference of the object with the name of the foreign object names,
// or an empty UID when it has none.
func (f *foreignObject) controller(ctx context.Context) func() (types.UID, error) {
	return func() (types.UID, error) {
		current := f.obj.DeepCopyObject().(client.Object)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), current); err != nil {
			return "", err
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

func foreignSecret(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "Secret",
		obj: &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			StringData: map[string]string{"userdata": "#cloud-config\n", "tls.crt": "not mine", "tls.key": "not mine"},
		},
		unchanged: wholeObject,
	}
}

func foreignService(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "Service",
		obj: &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: corev1.ServiceSpec{
				Ports: []corev1.ServicePort{{Name: "other", Port: 8080}},
			},
		},
		unchanged: wholeObject,
	}
}

func foreignEndpointSlice(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "EndpointSlice",
		obj: &discoveryv1.EndpointSlice{
			ObjectMeta:  metav1.ObjectMeta{Namespace: namespace, Name: name},
			AddressType: discoveryv1.AddressTypeIPv4,
		},
		unchanged: wholeObject,
	}
}

func foreignEtcdNodeDeployment(namespace, name string) *foreignObject {
	ref := corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "other"}, Key: "other"}
	labels := map[string]string{foreignLabel: "true"}
	return &foreignObject{
		kind: "EtcdNodeDeployment",
		obj: &kubernetesimalv1alpha1.EtcdNodeDeployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: kubernetesimalv1alpha1.EtcdNodeDeploymentSpec{
				Replicas: ptr.To(int32(0)),
				Template: kubernetesimalv1alpha1.EtcdNodeTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
					Spec: kubernetesimalv1alpha1.EtcdNodeSpec{
						Version:                       "3.5.1",
						ImagePersistentVolumeClaimRef: corev1.LocalObjectReference{Name: harness.BootImage},
						CACertificateRef:              ref,
						CAPrivateKeyRef:               ref,
						ClientCertificateRef:          ref,
						ClientPrivateKeyRef:           ref,
						SSHPrivateKeyRef:              ref,
						SSHPublicKeyRef:               ref,
						ServiceRef:                    corev1.LocalObjectReference{Name: "other"},
					},
				},
			},
		},
		unchanged: ownersAndSpec,
	}
}

func foreignClaim(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "PersistentVolumeClaim",
		obj: &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")},
				},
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
				Domain: kubevirtv1.DomainSpec{
					Resources: kubevirtv1.ResourceRequirements{},
				},
			},
		},
		unchanged: metadataAndSpec,
	}
}

var _ = Describe("Objects with expected names that the operator does not own", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	// The objects whose names are derived from the name of the Etcd object. The tests know the name before the Etcd
	// object exists, so they create the object first.
	clusterObjects := []struct {
		description string
		object      func(namespace, name string) *foreignObject
		// named returns whether the status names the object.
		named func(status *kubernetesimalv1alpha1.EtcdStatus) bool
	}{
		{
			description: "the Secret of the certificate authority",
			object: func(namespace, name string) *foreignObject {
				return foreignSecret(namespace, "ca-"+name)
			},
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.CACertificateRef != nil || s.CAPrivateKeyRef != nil
			},
		},
		{
			description: "the Secret of the client certificate",
			object: func(namespace, name string) *foreignObject {
				return foreignSecret(namespace, "api-client-"+name)
			},
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.ClientCertificateRef != nil || s.ClientPrivateKeyRef != nil
			},
		},
		{
			description: "the Secret of the peer certificate",
			object: func(namespace, name string) *foreignObject {
				return foreignSecret(namespace, "peer-"+name)
			},
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.PeerCertificateRef != nil || s.PeerPrivateKeyRef != nil
			},
		},
		{
			description: "the Secret of the SSH key pair",
			object: func(namespace, name string) *foreignObject {
				return foreignSecret(namespace, "ssh-keypair-"+name)
			},
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.SSHPrivateKeyRef != nil || s.SSHPublicKeyRef != nil
			},
		},
		{
			description: "the cluster Service",
			object:      foreignService,
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.ServiceRef != nil
			},
		},
		{
			description: "the EndpointSlice",
			object:      foreignEndpointSlice,
			named: func(s *kubernetesimalv1alpha1.EtcdStatus) bool {
				return s.EndpointSliceRef != nil
			},
		},
	}

	for _, c := range clusterObjects {
		It(fmt.Sprintf("[ETCD-100] [ETCD-101] [ETCD-102] [ETCD-103] leaves %s alone while it is not owned, reports it, "+
			"and continues once it is gone", c.description), func() {
			name := "etcd-" + namespace
			foreign := c.object(namespace, name)
			before := foreign.create(ctx)

			e := harness.NewEtcd(ctx, namespace)

			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))
			Eventually(nameConflictEvents(ctx, e), harness.Timeout, harness.Interval).
				Should(ContainElement(naming(foreign.kind, foreign.obj.GetName())))

			// The operator neither changes nor adopts the object, does not name it in the status, and adds no
			// member while it is there.
			Consistently(foreign.state(ctx), noProgressFor, harness.Interval).Should(Equal(before))
			Consistently(componentNodes(ctx, e), noProgressFor, harness.Interval).Should(BeEmpty())
			status, err := harness.EtcdStatus(ctx, e)()
			Expect(err).NotTo(HaveOccurred())
			Expect(c.named(status)).To(BeFalse(), "the status names the object: %+v", status)
			Expect(status).To(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			// Once the object is gone, the operator creates its own in its place and goes on to the members,
			// without any change to the Etcd object.
			foreign.remove(ctx)
			Eventually(foreign.controller(ctx), conflictSettledWithin, harness.Interval).Should(Equal(e.UID))
			Eventually(componentNodes(ctx, e), conflictSettledWithin, harness.Interval).ShouldNot(BeEmpty())
			Eventually(harness.EtcdStatus(ctx, e), conflictSettledWithin, harness.Interval).
				Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))
		})

		It(fmt.Sprintf("[ETCD-100] [ETCD-104] does not delete %s that it does not own when the Etcd object is deleted",
			c.description), func() {
			name := "etcd-" + namespace
			foreign := c.object(namespace, name)
			before := foreign.create(ctx)

			e := harness.NewEtcd(ctx, namespace)
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Eventually(func() (bool, error) { return harness.EtcdExists(ctx, e) }, harness.Timeout, harness.Interval).
				Should(BeFalse())
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})
	}

	// The EtcdNodeDeployment of an Etcd object is of an internal kind, and no requirement names it: its own
	// controller reconciles it whoever created it, and adds its finalizer. The Etcd reconciler still neither adopts
	// nor deletes one that it does not own.
	It("does not adopt or delete an EtcdNodeDeployment that it does not own", func() {
		name := "etcd-" + namespace
		foreign := foreignEtcdNodeDeployment(namespace, name)
		before := foreign.create(ctx)

		e := harness.NewEtcd(ctx, namespace)
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))
		Consistently(foreign.state(ctx), noProgressFor, harness.Interval).Should(Equal(before))
		Consistently(componentNodes(ctx, e), noProgressFor, harness.Interval).Should(BeEmpty())

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Eventually(func() (bool, error) { return harness.EtcdExists(ctx, e) }, harness.Timeout, harness.Interval).
			Should(BeFalse())
		Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
	})

	It("[ETCD-103] has no condition NameConflict when no object is in the way", func() {
		e := harness.NewEtcd(ctx, namespace)
		harness.WaitForNode(ctx, namespace)
		Consistently(harness.EtcdStatus(ctx, e), 5*time.Second, harness.Interval).
			ShouldNot(HaveField("Conditions", ContainElement(HaveField("Type", nameConflictCondition))))
		Expect(nameConflictEvents(ctx, e)()).To(BeEmpty())
	})

	// newHeldMember creates an Etcd object whose member waits for a login password Secret that does not exist yet
	// (ETCD-026), and returns it with its only EtcdNode. A member's objects are named after the EtcdNode, whose name
	// is generated, so a test can only create an object in the way of the operator while the member waits.
	newHeldMember := func(
		changes ...func(*kubernetesimalv1alpha1.Etcd),
	) (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode) {
		e := harness.NewEtcd(ctx, namespace, append([]func(*kubernetesimalv1alpha1.Etcd){
			func(e *kubernetesimalv1alpha1.Etcd) {
				e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
					Key:                  "password",
				}
			},
		}, changes...)...)
		var node kubernetesimalv1alpha1.EtcdNode
		EventuallyWithOffset(1, func() error {
			var nodes kubernetesimalv1alpha1.EtcdNodeList
			if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
				return err
			}
			if len(nodes.Items) != 1 {
				return fmt.Errorf("the namespace has %d EtcdNode objects", len(nodes.Items))
			}
			node = nodes.Items[0]
			return nil
		}, harness.Timeout, harness.Interval).Should(Succeed())
		return e, &node
	}

	release := func() {
		password := corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
			StringData: map[string]string{"password": "secret"},
		}
		ExpectWithOffset(1, harness.K8sClient.Create(ctx, &password)).To(Succeed())
	}

	// newHeldMemberBeforeItsService is newHeldMember for the Service of a member, which the operator creates before
	// it waits for the password. The test makes the operator's writes of Services fail from the moment the cluster
	// Service exists until the object is in the way.
	newHeldMemberBeforeItsService := func(
		object func(namespace, name string) *foreignObject,
	) (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
		e := harness.NewEtcd(ctx, namespace, func(e *kubernetesimalv1alpha1.Etcd) {
			e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
				Key:                  "password",
			}
		})
		EventuallyWithOffset(1, func() error {
			var service corev1.Service
			return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: e.Name}, &service)
		}, harness.Timeout, harness.Interval).Should(Succeed())
		harness.Writes.Fail(namespace, "Service")

		var node kubernetesimalv1alpha1.EtcdNode
		EventuallyWithOffset(1, func() error {
			var nodes kubernetesimalv1alpha1.EtcdNodeList
			if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
				return err
			}
			if len(nodes.Items) != 1 {
				return fmt.Errorf("the namespace has %d EtcdNode objects", len(nodes.Items))
			}
			node = nodes.Items[0]
			return nil
		}, harness.Timeout, harness.Interval).Should(Succeed())
		ExpectWithOffset(1, harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: node.Name}, &corev1.Service{},
		)).NotTo(Succeed(), "the operator created the Service of the member before the test could")
		foreign := object(namespace, node.Name)
		before := foreign.create(ctx)
		harness.Writes.Reset()
		return e, &node, foreign, before
	}

	// The objects of a member.
	memberObjects := []struct {
		description string
		// conflict creates the Etcd object and the object in the way of its member, and lets the member go on.
		conflict func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any)
		// afterMachine says that the operator creates the object after the virtual machine, so that the virtual
		// machine is created while the object is in the way.
		afterMachine bool
		// removal and deletion name the requirements, besides ETCD-104, that the tests of the removal of the member
		// and of the deletion of the Etcd object also verify for this object, each as "[ETCD-NNN] ".
		removal, deletion string
	}{
		{
			description: "the virtual machine of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node := newHeldMember()
				foreign := foreignVirtualMachine(namespace, node.Name)
				before := foreign.create(ctx)
				release()
				return e, node, foreign, before
			},
		},
		{
			description: "the cloud-init Secret of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node := newHeldMember()
				foreign := foreignSecret(namespace, "userdata-"+node.Name)
				before := foreign.create(ctx)
				release()
				return e, node, foreign, before
			},
		},
		{
			description: "the Secret of the host key of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node := newHeldMember()
				foreign := foreignSecret(namespace, "ssh-host-keypair-"+node.Name)
				before := foreign.create(ctx)
				release()
				return e, node, foreign, before
			},
		},
		{
			description: "the Service of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node, foreign, before := newHeldMemberBeforeItsService(foreignService)
				release()
				return e, node, foreign, before
			},
		},
		{
			// The claim of the data disk of a member exists only when spec.dataDisk is set (ETCD-172).
			description: "the PersistentVolumeClaim of the data disk of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node := newHeldMember(harness.WithDataDisk("4Gi", ""))
				foreign := foreignClaim(namespace, harness.DataDiskClaimName(node.Name))
				before := foreign.create(ctx)
				release()
				return e, node, foreign, before
			},
			removal:  "[ETCD-179] ",
			deletion: "[ETCD-180] ",
		},
		{
			// The operator creates the Secret only once the virtual machine has an address (ETCD-131), so the
			// Secret is in the way before the member has a virtual machine.
			description: "the Secret member-tls of a member",
			conflict: func() (*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdNode, *foreignObject, any) {
				e, node := newHeldMember()
				foreign := foreignSecret(namespace, "member-tls-"+node.Name)
				before := foreign.create(ctx)
				release()
				return e, node, foreign, before
			},
			afterMachine: true,
		},
	}

	for _, m := range memberObjects {
		It(fmt.Sprintf("[ETCD-100] [ETCD-101] [ETCD-102] [ETCD-103] leaves %s alone while it is not owned, reports it, "+
			"and continues once it is gone", m.description), func() {
			e, node, foreign, before := m.conflict()

			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))
			Eventually(nameConflictEvents(ctx, e), harness.Timeout, harness.Interval).
				Should(ContainElement(naming(foreign.kind, foreign.obj.GetName())))

			// The operator neither changes nor adopts the object, and makes no progress past it: it creates no
			// virtual machine of its own, runs no command on any machine, and the member does not become ready.
			ownMachine := func() (types.UID, error) {
				var vmi kubevirtv1.VirtualMachineInstance
				err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: node.Name}, &vmi)
				if apierrors.IsNotFound(err) {
					return "", nil
				}
				if err != nil {
					return "", err
				}
				if owner := metav1.GetControllerOf(&vmi); owner != nil {
					return owner.UID, nil
				}
				return "", nil
			}
			commands := func() []harness.CommandCall {
				var calls []harness.CommandCall
				var services corev1.ServiceList
				Expect(harness.K8sClient.List(ctx, &services, client.InNamespace(namespace))).To(Succeed())
				for i := range services.Items {
					calls = append(calls, harness.Machines.CallsTo(services.Items[i].Spec.ClusterIP)...)
				}
				var vmis kubevirtv1.VirtualMachineInstanceList
				Expect(harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))).To(Succeed())
				for i := range vmis.Items {
					if address := harness.AddressOf(&vmis.Items[i]); address != "" {
						calls = append(calls, harness.Machines.CallsTo(address)...)
					}
				}
				return calls
			}
			Consistently(foreign.state(ctx), noProgressFor, harness.Interval).Should(Equal(before))
			if m.afterMachine {
				Expect(ownMachine()).To(Equal(node.UID))
			} else {
				Consistently(ownMachine, noProgressFor, harness.Interval).Should(BeEmpty())
			}
			Expect(commands()).To(BeEmpty())
			Expect(harness.EtcdStatus(ctx, e)()).To(SatisfyAll(
				HaveField("ReadyReplicas", int32(0)),
				haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())),
			))

			// Once the object is gone, the operator creates its own in its place and builds the member, without any
			// change to the Etcd object.
			foreign.remove(ctx)
			Eventually(foreign.controller(ctx), conflictSettledWithin, harness.Interval).Should(Equal(node.UID))
			Eventually(ownMachine, conflictSettledWithin, harness.Interval).Should(Equal(node.UID))
			Eventually(harness.EtcdStatus(ctx, e), conflictSettledWithin, harness.Interval).
				Should(haveNameConflict(metav1.ConditionFalse, BeEmpty()))
		})

		It(fmt.Sprintf("[ETCD-100] [ETCD-104] %sdoes not delete %s that it does not own when the Etcd object is deleted",
			m.deletion, m.description), func() {
			e, _, foreign, before := m.conflict()
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
			Eventually(func() (bool, error) { return harness.EtcdExists(ctx, e) }, harness.Timeout, harness.Interval).
				Should(BeFalse())
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})

		It(fmt.Sprintf("[ETCD-104] %sdoes not delete %s that it does not own when the member is removed",
			m.removal, m.description), func() {
			e, node, foreign, before := m.conflict()
			Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			// A change of the version replaces the member, which has not become ready (ETCD-064).
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), e)).To(Succeed())
			e.Spec.Version = ptr.To("3.5.6")
			Expect(harness.K8sClient.Update(ctx, e)).To(Succeed())

			Eventually(func() (bool, error) {
				_, err := harness.GetNodeOf(ctx, namespace, node.Name)
				if apierrors.IsNotFound(err) {
					return true, nil
				}
				return false, err
			}, harness.Timeout, harness.Interval).Should(BeTrue(), "the member was not removed")
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})
	}

	It("[ETCD-102] adds, removes, and replaces no members of a cluster that runs while an object of the Etcd object "+
		"is not owned", func() {
		e, model := harness.NewEtcdWithModel(ctx, namespace)
		// The operator replaces the first member of a new cluster once (ETCD-065), and it can do that after the cluster
		// has become ready, so the test waits until that is over. The EtcdNode of the first member goes last, after
		// its virtual machine.
		model.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, model, e, 1, "3.5.1"))
		Expect(model.Members()).To(HaveLen(1))
		var members []string
		Eventually(func() ([]string, error) {
			var err error
			members, err = componentNodes(ctx, e)()
			return members, err
		}, harness.Timeout, harness.Interval).Should(ConsistOf(model.Members()),
			"the EtcdNodes are not the members of the cluster")

		// The operator's Secret of the peer certificate is replaced by one that it does not own. The operator's
		// writes of Secrets fail meanwhile, so that it cannot create its own again before the test's is there.
		harness.Writes.Fail(namespace, "Secret")
		own := corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "peer-" + e.Name}}
		Expect(harness.K8sClient.Delete(ctx, &own)).To(Succeed())
		foreign := foreignSecret(namespace, own.Name)
		Eventually(func() error {
			foreign.obj.SetResourceVersion("")
			return harness.K8sClient.Create(ctx, foreign.obj)
		}, harness.Timeout, harness.Interval).Should(Succeed())
		before, err := foreign.state(ctx)()
		Expect(err).NotTo(HaveOccurred())
		harness.Writes.Reset()

		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

		// A new version and more replicas would replace the member and add two more.
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), e)).To(Succeed())
		e.Spec.Version = ptr.To("3.5.6")
		e.Spec.Replicas = ptr.To(int32(3))
		Expect(harness.K8sClient.Update(ctx, e)).To(Succeed())

		Consistently(componentNodes(ctx, e), noProgressFor, harness.Interval).Should(Equal(members))
		Consistently(foreign.state(ctx), time.Second, harness.Interval).Should(Equal(before))
	})

	It("[ETCD-103] records an event each time the condition comes to name another object, and no more", func() {
		name := "etcd-" + namespace
		first := foreignSecret(namespace, "ca-"+name)
		first.create(ctx)
		second := foreignSecret(namespace, "api-client-"+name)
		second.create(ctx)

		e := harness.NewEtcd(ctx, namespace)
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(first.kind, first.obj.GetName())))
		Eventually(nameConflictEvents(ctx, e), harness.Timeout, harness.Interval).
			Should(ConsistOf(naming(first.kind, first.obj.GetName())))
		// The conflict lasts over several attempts, and is reported once.
		Consistently(nameConflictEvents(ctx, e), noProgressFor, harness.Interval).
			Should(ConsistOf(naming(first.kind, first.obj.GetName())))

		// Once the first object is gone, the operator gets as far as the second one.
		first.remove(ctx)
		Eventually(harness.EtcdStatus(ctx, e), conflictSettledWithin, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming(second.kind, second.obj.GetName())))
		Eventually(nameConflictEvents(ctx, e), harness.Timeout, harness.Interval).Should(ConsistOf(
			naming(first.kind, first.obj.GetName()),
			naming(second.kind, second.obj.GetName()),
		))
		Consistently(nameConflictEvents(ctx, e), noProgressFor, harness.Interval).Should(HaveLen(2))
	})
})
