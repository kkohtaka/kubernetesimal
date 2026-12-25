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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about deleting a control plane: CP-090 to
// CP-092.
//
// envtest runs no garbage collector. A Deployment that is deleted in the foreground is gone once the fake
// harness.GarbageCollector finishes its deletion, which stands for its last Pod being gone. A test holds the
// deletion at a known step with harness.GarbageCollector.Hold, or with holdFinalizer on the Service or a Secret.

// The states of an object during a deletion.
const (
	absent   = "absent"
	deleting = "deleting"
	present  = "present"
)

// stateOf returns a function that tells whether an object exists, is being deleted, or is gone. obj names the object,
// and is overwritten with what is read.
func stateOf(ctx context.Context, obj client.Object) func() (string, error) {
	return func() (string, error) {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			if apierrors.IsNotFound(err) {
				return absent, nil
			}
			return "", err
		}
		if !obj.GetDeletionTimestamp().IsZero() {
			return deleting, nil
		}
		return present, nil
	}
}

// statesOf returns a function that reads the states of objects, by kind and name.
func statesOf(ctx context.Context, objs ...client.Object) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		states := map[string]string{}
		for _, obj := range objs {
			state, err := stateOf(ctx, obj)()
			if err != nil {
				return nil, err
			}
			states[fmt.Sprintf("%T %s", obj, obj.GetName())] = state
		}
		return states, nil
	}
}

// allIn returns a matcher of the states of statesOf that are all the same.
func allIn(state string) OmegaMatcher {
	return HaveEach(state)
}

// deploymentNamed returns a Deployment that names one of a namespace.
func deploymentNamed(namespace, name string) client.Object {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// secretNamed returns a Secret that names one of a namespace.
func secretNamed(namespace, name string) client.Object {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// firstService returns a Service that names the Service of CP-050 of the ControlPlane object "first".
func firstService(namespace string) client.Object {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first" + apiServerSuffix}}
}

// firstControlPlane returns a ControlPlane object that names the ControlPlane object "first" of a namespace.
func firstControlPlane(namespace string) client.Object {
	return &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"}}
}

// deletedSecrets returns the Secrets of the ControlPlane object "first" that CP-090 says are deleted: the Secrets of
// CP-010 to CP-017, the administrator's kubeconfig, and the Secrets of CP-140 (CP-141) and CP-170.
func deletedSecrets(namespace string) []client.Object {
	var secrets []client.Object
	for _, suffix := range append(append([]string{}, suffixes...), etcdClientSuffix, kubeconfigSuffix) {
		secrets = append(secrets, secretNamed(namespace, "first"+suffix))
	}
	return secrets
}

// componentDeployments returns the Deployments of the components of the ControlPlane object "first".
func componentDeployments(namespace string) []client.Object {
	var deployments []client.Object
	for _, c := range components {
		deployments = append(deployments, deploymentNamed(namespace, "first"+c.suffix))
	}
	return deployments
}

// setFinalizer adds holdFinalizer to an object, or removes it.
func setFinalizer(ctx context.Context, obj client.Object, held bool) {
	EventuallyWithOffset(1, func() error {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return err
		}
		if held {
			controllerutil.AddFinalizer(obj, holdFinalizer)
		} else {
			controllerutil.RemoveFinalizer(obj, holdFinalizer)
		}
		return harness.K8sClient.Update(ctx, obj)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// finishDeletion finishes the deletion of a Deployment in the foreground, as when its last Pod is gone.
func finishDeletion(ctx context.Context, namespace, name string) {
	ExpectWithOffset(1, harness.GarbageCollector.Finish(ctx, namespace, name)).To(Succeed())
}

// deleteControlPlane deletes the ControlPlane object "first".
func deleteControlPlane(ctx context.Context, namespace string) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, firstControlPlane(namespace))).To(Succeed())
}

// goneAfter waits until the ControlPlane object "first" is gone, and checks that each of objs was gone already by then:
// the ControlPlane object is looked at first, so that an object that is still there after it was gone shows that it
// went first.
func goneAfter(ctx context.Context, namespace string, objs ...client.Object) {
	EventuallyWithOffset(1, func() (bool, error) {
		state, err := stateOf(ctx, firstControlPlane(namespace))()
		if err != nil {
			return false, err
		}
		states, err := statesOf(ctx, objs...)()
		if err != nil {
			return false, err
		}
		if state != absent {
			return false, nil
		}
		ExpectWithOffset(2, states).To(allIn(absent), "the ControlPlane object was gone before these objects")
		return true, nil
	}, harness.Timeout, harness.Interval).Should(BeTrue())
}

var _ = Describe("Deleting a control plane", func() {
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

	It("[CP-090] [CP-091] [CP-141] [CP-170] stops the controller manager and the scheduler, then the API server, then deletes the "+
		"Service, and the Secrets last, and the ControlPlane object goes after all of them", func() {
		readyControlPlane(ctx, namespace, 2)
		apiServer := deploymentNamed(namespace, "first-apiserver")
		controllerManager := deploymentNamed(namespace, "first-controller-manager")
		scheduler := deploymentNamed(namespace, "first-scheduler")
		service := firstService(namespace)
		secrets := deletedSecrets(namespace)
		heldSecret := secrets[0]

		By("holding the replicas, the Service, and one Secret, and deleting the ControlPlane object")
		harness.GarbageCollector.Hold(namespace)
		setFinalizer(ctx, service, true)
		setFinalizer(ctx, heldSecret, true)
		deleteControlPlane(ctx, namespace)

		By("stopping the controller manager and the scheduler first")
		Eventually(statesOf(ctx, controllerManager, scheduler), harness.Timeout, harness.Interval).
			Should(allIn(deleting))
		Consistently(statesOf(ctx, append([]client.Object{apiServer, service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(present))

		By("not stopping the API server while a replica of the scheduler is left")
		finishDeletion(ctx, namespace, "first-controller-manager")
		Eventually(stateOf(ctx, controllerManager), harness.Timeout, harness.Interval).Should(Equal(absent))
		Consistently(statesOf(ctx, append([]client.Object{apiServer, service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(present))

		By("stopping the API server once the scheduler is gone")
		finishDeletion(ctx, namespace, "first-scheduler")
		Eventually(stateOf(ctx, apiServer), harness.Timeout, harness.Interval).Should(Equal(deleting))
		Consistently(statesOf(ctx, append([]client.Object{service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(present))

		By("deleting the Service once the API server is gone")
		finishDeletion(ctx, namespace, "first-apiserver")
		Eventually(stateOf(ctx, service), harness.Timeout, harness.Interval).Should(Equal(deleting))
		Consistently(statesOf(ctx, secrets...), 3*time.Second, harness.Interval).Should(allIn(present))

		By("deleting the Secrets once the Service is gone")
		setFinalizer(ctx, service, false)
		Eventually(stateOf(ctx, service), harness.Timeout, harness.Interval).Should(Equal(absent))
		Eventually(statesOf(ctx, secrets[1:]...), harness.Timeout, harness.Interval).Should(allIn(absent))
		Eventually(stateOf(ctx, heldSecret), harness.Timeout, harness.Interval).Should(Equal(deleting))
		Consistently(stateOf(ctx, firstControlPlane(namespace)), 3*time.Second, harness.Interval).
			Should(Equal(deleting))

		By("letting the ControlPlane object go once the last Secret is gone")
		setFinalizer(ctx, heldSecret, false)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append([]client.Object{service},
			secrets...)...)...)
	})

	It("[CP-092] completes when the API server never answered, and leaves the Etcd object and its Secrets as they "+
		"are", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		Eventually(statesOf(ctx, componentDeployments(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(present))
		Eventually(statesOf(ctx, deletedSecrets(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(present))
		// The API server is asked, and never answers.
		waitForCalls(harness.APIServerMethodReady, serverOf(namespace), 0)
		before, err := snapshotEtcd(ctx, e)
		Expect(err).NotTo(HaveOccurred())

		deleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append(
			[]client.Object{firstService(namespace)}, deletedSecrets(namespace)...)...)...)
		Expect(snapshotEtcd(ctx, e)).To(Equal(before))
		Consistently(func() (*etcdSnapshot, error) { return snapshotEtcd(ctx, e) }, 3*time.Second, harness.Interval).
			Should(Equal(before))
	})

	It("[CP-092] completes when the Etcd object is not ready", func() {
		e, _ := harness.NewEtcdWithModel(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		Eventually(availableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		harness.WaitForSecret(ctx, namespace, "first"+kubeconfigSuffix)

		deleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append([]client.Object{firstService(namespace)},
			deletedSecrets(namespace)...)...)
		Expect(harness.EtcdExists(ctx, e)).To(BeTrue())
	})

	It("[CP-092] completes when the Etcd object is gone", func() {
		e := readyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, statusServiceCIDR)
		Eventually(statesOf(ctx, componentDeployments(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(present))

		By("deleting the Etcd object first")
		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())

		deleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append(
			[]client.Object{firstService(namespace)}, deletedSecrets(namespace)...)...)...)
	})
})
