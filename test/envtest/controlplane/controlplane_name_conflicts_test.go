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

package controlplane

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about objects with expected names that the
// operator does not own, CP-100 to CP-104. Each test creates an object under a name that the operator is going to
// use, before the operator does, and without the owner reference that the operator would set.

const (
	// conflictSettledWithin is how soon the operator continues, and the condition NameConflict becomes False, once the
	// object in the way is gone, as CP-102 and CP-103 require.
	conflictSettledWithin = time.Minute
	// noProgressFor is how long a test watches that the operator makes no progress past an object that it does not
	// own. It is longer than the delay after which the operator looks at the object again.
	noProgressFor = 12 * time.Second
	// foreignLabel marks the objects that the tests create in the way of the operator.
	foreignLabel = "test.kubernetesimal.kkohtaka.org/foreign"
)

// haveNameConflict matches a status whose condition NameConflict has a status and a message that matches, with the
// reason of CP-064.
func haveNameConflict(status metav1.ConditionStatus, message OmegaMatcher) OmegaMatcher {
	reason := kubernetesimalv1alpha1.ControlPlaneReasonNoConflict
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.ControlPlaneReasonObjectNotOwned
	}
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("Message", message),
	)))
}

// haveNoNameConflict matches a status without the condition NameConflict.
func haveNoNameConflict() OmegaMatcher {
	return HaveField("Conditions", Not(ContainElement(
		HaveField("Type", kubernetesimalv1alpha1.ControlPlaneConditionTypeNameConflict))))
}

// naming matches a text that names the kind and the name of an object.
func naming(kind, name string) OmegaMatcher {
	return SatisfyAll(ContainSubstring(kind), ContainSubstring(name))
}

// nameConflictEvents returns the notes of the events of the type Warning with the reason NameConflict that were
// recorded for the ControlPlane object "first".
func nameConflictEvents(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "ControlPlane" || event.Regarding.Name != "first" {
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

// ownedDeployments returns the names of the Deployments of a namespace that the ControlPlane object "first" owns.
func ownedDeployments(ctx context.Context, namespace string) func() ([]string, error) {
	return func() ([]string, error) {
		var deployments appsv1.DeploymentList
		if err := harness.K8sClient.List(ctx, &deployments, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range deployments.Items {
			owner := metav1.GetControllerOf(&deployments.Items[i])
			if owner != nil && owner.Kind == "ControlPlane" && owner.Name == "first" {
				names = append(names, deployments.Items[i].Name)
			}
		}
		return names, nil
	}
}

// existing returns a function that returns the names of the Secrets of a namespace, out of names, that exist.
func existing(ctx context.Context, namespace string, names []string) func() ([]string, error) {
	return func() ([]string, error) {
		var found []string
		for _, name := range names {
			ok, err := secretExists(ctx, namespace, name)
			if err != nil {
				return nil, err
			}
			if ok {
				found = append(found, name)
			}
		}
		return found, nil
	}
}

// foreignObject is an object that a test puts in the way of the operator.
type foreignObject struct {
	kind string
	obj  client.Object
}

// create creates the object, and returns its resource version, which stands for everything of it that the operator
// must leave as it is.
func (f *foreignObject) create(ctx context.Context) string {
	labels := f.obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[foreignLabel] = "true"
	f.obj.SetLabels(labels)
	f.obj.SetResourceVersion("")
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, f.obj)).To(Succeed())
	return f.obj.GetResourceVersion()
}

// state returns a function that reads the resource version of the object.
func (f *foreignObject) state(ctx context.Context) func() (string, error) {
	return func() (string, error) {
		current := f.obj.DeepCopyObject().(client.Object)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), current); err != nil {
			return "", err
		}
		return current.GetResourceVersion(), nil
	}
}

// controller returns a function that reads the UID that the controller reference of the object with the name of the
// foreign object names, or an empty UID when it has none.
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
			StringData: map[string]string{"tls.crt": "not mine", "tls.key": "not mine", "value": "not mine"},
		},
	}
}

func foreignService(namespace, name string) *foreignObject {
	return &foreignObject{
		kind: "Service",
		obj: &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "other", Port: 8080}}},
		},
	}
}

func foreignDeployment(namespace, name string) *foreignObject {
	labels := map[string]string{"app": name}
	return &foreignObject{
		kind: "Deployment",
		obj: &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: appsv1.DeploymentSpec{
				Replicas: new(int32(1)),
				Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "other", Image: "registry.example/other:v1"}},
					},
				},
			},
		},
	}
}

// setForeignReady plays the management cluster for a Deployment that a test created: one of its replicas is ready.
func setForeignReady(ctx context.Context, f *foreignObject) {
	EventuallyWithOffset(1, func() error {
		var deployment appsv1.Deployment
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(f.obj), &deployment); err != nil {
			return err
		}
		deployment.Status = appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation,
			Replicas:           1,
			UpdatedReplicas:    1,
			ReadyReplicas:      1,
			AvailableReplicas:  1,
		}
		return harness.K8sClient.Status().Update(ctx, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

var _ = Describe("Objects with expected names of a control plane that the operator does not own", func() {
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

	type conflictCase struct {
		object func(namespace string) *foreignObject
		// needing are the Secrets that need the object in the way, which the operator must not create while it is
		// there.
		needing []string
	}
	secretCase := func(suffix string, needing ...string) conflictCase {
		return conflictCase{
			object:  func(namespace string) *foreignObject { return foreignSecret(namespace, "first"+suffix) },
			needing: needing,
		}
	}
	cases := []conflictCase{
		secretCase("-ca", "first-apiserver-tls", "first-controller-manager", "first-scheduler", "first-kubeconfig",
			"first-apiserver-kubelet-client", "first-konnectivity-server"),
		secretCase("-proxy", "first-front-proxy-client"),
		secretCase("-sa"),
		secretCase("-apiserver-tls"),
		secretCase("-front-proxy-client"),
		secretCase(etcdClientSuffix),
		secretCase("-controller-manager"),
		secretCase("-scheduler"),
		secretCase("-apiserver-kubelet-client"),
		secretCase("-konnectivity-server"),
		secretCase(kubeconfigSuffix),
		// The egress configuration of the API server is one of the objects that run the components (CP-171), which
		// the specification counts among the objects with expected names without naming them.
		secretCase("-egress-selector"),
		{
			object:  func(namespace string) *foreignObject { return foreignService(namespace, "first-apiserver") },
			needing: []string{"first-kubeconfig"},
		},
	}
	for _, c := range components {
		cases = append(cases, conflictCase{
			object: func(namespace string) *foreignObject { return foreignDeployment(namespace, "first"+c.suffix) },
		})
	}

	for _, c := range cases {
		described := c.object("")
		description := fmt.Sprintf("the %s %s", described.kind, described.obj.GetName())
		// CP-141 and CP-170 make the Secrets of CP-140 and CP-170 objects with expected names of CP-100 to CP-104.
		claims := ""
		switch described.obj.GetName() {
		case "first-apiserver-kubelet-client":
			claims = " [CP-141]"
		case "first-konnectivity-server":
			claims = " [CP-170]"
		}

		It(fmt.Sprintf("[CP-100] [CP-101] [CP-102] [CP-103]%s leaves %s alone while it is not owned, reports it, and "+
			"continues once it is gone", claims, description), func() {
			e := readyEtcd(ctx, namespace)
			foreign := c.object(namespace)
			before := foreign.create(ctx)
			if foreign.kind == "Deployment" {
				setForeignReady(ctx, foreign)
				var err error
				before, err = foreign.state(ctx)()
				Expect(err).NotTo(HaveOccurred())
			}
			name := foreign.obj.GetName()
			harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)

			By("reporting the object in the condition NameConflict and in an event")
			Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, name)))
			Eventually(nameConflictEvents(ctx, namespace), harness.Timeout, harness.Interval).
				Should(ContainElement(naming(foreign.kind, name)))

			By("leaving the object as it is, and starting no replica")
			Consistently(foreign.state(ctx), noProgressFor, harness.Interval).Should(Equal(before))
			Expect(ownedDeployments(ctx, namespace)()).To(BeEmpty())
			Expect(existing(ctx, namespace, c.needing)()).To(BeEmpty())
			status, err := statusOf(ctx, namespace, "first")()
			Expect(err).NotTo(HaveOccurred())
			Expect(status.ReadyReplicas).To(BeZero())
			Expect(status).To(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, name)))
			if foreign.kind == "Service" {
				Expect(endpointOf(ctx, namespace)()).To(BeNil())
			}
			if name == "first"+kubeconfigSuffix {
				// The operator does not ask the API server with credentials from the object.
				Expect(harness.APIServers.CallsTo(harness.APIServerMethodReady, serverOf(namespace))).
					To(BeEmpty())
			}

			By("creating an object of its own in its place once it is gone, and going on")
			foreign.remove(ctx)
			cp, err := controlPlaneOf(ctx, namespace, "first")()
			Expect(err).NotTo(HaveOccurred())
			Eventually(foreign.controller(ctx), conflictSettledWithin, harness.Interval).Should(Equal(cp.UID))
			Eventually(ownedDeployments(ctx, namespace), conflictSettledWithin, harness.Interval).Should(HaveLen(3))
			Eventually(statusOf(ctx, namespace, "first"), conflictSettledWithin, harness.Interval).
				Should(haveNameConflict(metav1.ConditionFalse, Not(BeEmpty())))
		})

		It(fmt.Sprintf("[CP-100] [CP-104]%s does not delete %s that it does not own when the ControlPlane object is "+
			"deleted", claims, description), func() {
			foreign := c.object(namespace)
			before := foreign.create(ctx)
			harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)
			Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, naming(foreign.kind, foreign.obj.GetName())))

			deleteControlPlane(ctx, namespace)
			Eventually(stateOf(ctx, firstControlPlane(namespace)), harness.Timeout, harness.Interval).
				Should(Equal(absent))
			Consistently(foreign.state(ctx), 2*time.Second, harness.Interval).Should(Equal(before))
		})
	}

	It("[CP-101] [CP-102] changes no replica that runs, and does not count the replicas of a Deployment that it "+
		"does not own", func() {
		readyControlPlane(ctx, namespace, 1)
		before, err := deploymentsOf(ctx, namespace)()
		Expect(err).NotTo(HaveOccurred())

		By("replacing the Deployment of the scheduler by one that the operator does not own")
		// The operator's writes of Deployments fail meanwhile, so that it cannot create its own again before the
		// test's is there.
		harness.Writes.Fail(namespace, "Deployment")
		Expect(harness.K8sClient.Delete(ctx, deploymentNamed(namespace, "first-scheduler"),
			client.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		Eventually(stateOf(ctx, deploymentNamed(namespace, "first-scheduler")), harness.Timeout, harness.Interval).
			Should(Equal(absent))
		foreign := foreignDeployment(namespace, "first-scheduler")
		foreign.create(ctx)
		harness.Writes.Reset()
		setForeignReady(ctx, foreign)

		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming("Deployment", "first-scheduler")))

		By("not counting its ready replica")
		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(HaveField("ReadyReplicas", BeZero()))

		By("changing no replica of the other components when spec.replicas changes")
		setReplicas(ctx, namespace, 2)
		Consistently(func() (map[string]deploymentSnapshot, error) {
			snapshots := map[string]deploymentSnapshot{}
			for _, c := range components[:2] {
				var deployment appsv1.Deployment
				if err := harness.K8sClient.Get(ctx, types.NamespacedName{
					Namespace: namespace, Name: "first" + c.suffix,
				}, &deployment); err != nil {
					return nil, err
				}
				snapshots[c.suffix] = deploymentSnapshot{
					UID: deployment.UID, Generation: deployment.Generation, Spec: deployment.Spec,
				}
			}
			return snapshots, nil
		}, noProgressFor, harness.Interval).Should(Equal(map[string]deploymentSnapshot{
			"-apiserver":          before["-apiserver"],
			"-controller-manager": before["-controller-manager"],
		}))
		Expect(statusOf(ctx, namespace, "first")()).To(HaveField("ReadyReplicas", BeZero()))

		By("going on once it is gone")
		foreign.remove(ctx)
		Eventually(replicasOf(ctx, namespace, "first-apiserver"), conflictSettledWithin, harness.Interval).
			Should(HaveValue(Equal(int32(2))))
		Eventually(ownedDeployments(ctx, namespace), conflictSettledWithin, harness.Interval).Should(HaveLen(3))
	})

	It("[CP-103] records an event each time the condition comes to name another object, and no more", func() {
		first := foreignSecret(namespace, "first-ca")
		first.create(ctx)
		second := foreignSecret(namespace, "first-sa")
		second.create(ctx)
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, statusServiceCIDR)

		Eventually(statusOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming("Secret", "first-ca")))
		Eventually(nameConflictEvents(ctx, namespace), harness.Timeout, harness.Interval).
			Should(ConsistOf(naming("Secret", "first-ca")))
		// The conflict lasts over several attempts, and is reported once.
		Consistently(nameConflictEvents(ctx, namespace), noProgressFor, harness.Interval).
			Should(ConsistOf(naming("Secret", "first-ca")))

		By("naming the second object once the first is gone")
		first.remove(ctx)
		Eventually(statusOf(ctx, namespace, "first"), conflictSettledWithin, harness.Interval).
			Should(haveNameConflict(metav1.ConditionTrue, naming("Secret", "first-sa")))
		Eventually(nameConflictEvents(ctx, namespace), harness.Timeout, harness.Interval).Should(ConsistOf(
			naming("Secret", "first-ca"),
			naming("Secret", "first-sa"),
		))
		Consistently(nameConflictEvents(ctx, namespace), noProgressFor, harness.Interval).Should(HaveLen(2))
	})

	It("[CP-103] has no condition NameConflict when no object is in the way", func() {
		readyControlPlane(ctx, namespace, 1)
		Consistently(statusOf(ctx, namespace, "first"), 5*time.Second, harness.Interval).Should(haveNoNameConflict())
		Expect(nameConflictEvents(ctx, namespace)()).To(BeEmpty())
	})
})
