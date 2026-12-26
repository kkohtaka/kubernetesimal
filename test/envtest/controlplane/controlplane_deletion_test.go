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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about deleting a control plane: CP-090 to
// CP-092.
//
// envtest runs no garbage collector. A Deployment that is deleted in the foreground is gone once the fake
// harness.GarbageCollector finishes its deletion, which stands for its last Pod being gone. A test holds the
// deletion at a known step with harness.GarbageCollector.Hold, or with cptest.HoldFinalizer on the Service or a Secret.

// statesOf returns a function that reads the states of objects, by kind and name.
func statesOf(ctx context.Context, objs ...client.Object) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		states := map[string]string{}
		for _, obj := range objs {
			state, err := cptest.StateOf(ctx, obj)()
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

// secretNamed returns a Secret that names one of a namespace.
func secretNamed(namespace, name string) client.Object {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// firstService returns a Service that names the Service of CP-050 of the ControlPlane object "first".
func firstService(namespace string) client.Object {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first" + cptest.APIServerSuffix}}
}

// deletedSecrets returns the Secrets of the ControlPlane object "first" that CP-090 says are deleted: the Secrets of
// CP-010 to CP-017, the administrator's kubeconfig, and the Secrets of CP-140 (CP-141) and CP-170.
func deletedSecrets(namespace string) []client.Object {
	var secrets []client.Object
	for _, suffix := range append(append([]string{}, suffixes...), cptest.EtcdClientSuffix, cptest.KubeconfigSuffix) {
		secrets = append(secrets, secretNamed(namespace, "first"+suffix))
	}
	return secrets
}

// componentDeployments returns the Deployments of the components of the ControlPlane object "first".
func componentDeployments(namespace string) []client.Object {
	var deployments []client.Object
	for _, c := range cptest.Components {
		deployments = append(deployments, cptest.DeploymentNamed(namespace, "first"+c.Suffix))
	}
	return deployments
}

// finishDeletion finishes the deletion of a Deployment in the foreground, as when its last Pod is gone.
func finishDeletion(ctx context.Context, namespace, name string) {
	ExpectWithOffset(1, harness.GarbageCollector.Finish(ctx, namespace, name)).To(Succeed())
}

// goneAfter waits until the ControlPlane object "first" is gone, and checks that each of objs was gone already by then:
// the ControlPlane object is looked at first, so that an object that is still there after it was gone shows that it
// went first.
func goneAfter(ctx context.Context, namespace string, objs ...client.Object) {
	EventuallyWithOffset(1, func() (bool, error) {
		state, err := cptest.StateOf(ctx, cptest.FirstControlPlane(namespace))()
		if err != nil {
			return false, err
		}
		states, err := statesOf(ctx, objs...)()
		if err != nil {
			return false, err
		}
		if state != cptest.Absent {
			return false, nil
		}
		ExpectWithOffset(2, states).To(allIn(cptest.Absent), "the ControlPlane object was gone before these objects")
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
		cptest.ReadyControlPlane(ctx, namespace, 2)
		apiServer := cptest.DeploymentNamed(namespace, "first-apiserver")
		controllerManager := cptest.DeploymentNamed(namespace, "first-controller-manager")
		scheduler := cptest.DeploymentNamed(namespace, "first-scheduler")
		service := firstService(namespace)
		secrets := deletedSecrets(namespace)
		heldSecret := secrets[0]

		By("holding the replicas, the Service, and one Secret, and deleting the ControlPlane object")
		harness.GarbageCollector.Hold(namespace)
		cptest.SetFinalizer(ctx, service, true)
		cptest.SetFinalizer(ctx, heldSecret, true)
		cptest.DeleteControlPlane(ctx, namespace)

		By("stopping the controller manager and the scheduler first")
		Eventually(statesOf(ctx, controllerManager, scheduler), harness.Timeout, harness.Interval).
			Should(allIn(cptest.Deleting))
		Consistently(statesOf(ctx, append([]client.Object{apiServer, service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(cptest.Present))

		By("not stopping the API server while a replica of the scheduler is left")
		finishDeletion(ctx, namespace, "first-controller-manager")
		Eventually(cptest.StateOf(ctx, controllerManager), harness.Timeout, harness.Interval).Should(Equal(cptest.Absent))
		Consistently(statesOf(ctx, append([]client.Object{apiServer, service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(cptest.Present))

		By("stopping the API server once the scheduler is gone")
		finishDeletion(ctx, namespace, "first-scheduler")
		Eventually(cptest.StateOf(ctx, apiServer), harness.Timeout, harness.Interval).Should(Equal(cptest.Deleting))
		Consistently(statesOf(ctx, append([]client.Object{service}, secrets...)...), 3*time.Second,
			harness.Interval).Should(allIn(cptest.Present))

		By("deleting the Service once the API server is gone")
		finishDeletion(ctx, namespace, "first-apiserver")
		Eventually(cptest.StateOf(ctx, service), harness.Timeout, harness.Interval).Should(Equal(cptest.Deleting))
		Consistently(statesOf(ctx, secrets...), 3*time.Second, harness.Interval).Should(allIn(cptest.Present))

		By("deleting the Secrets once the Service is gone")
		cptest.SetFinalizer(ctx, service, false)
		Eventually(cptest.StateOf(ctx, service), harness.Timeout, harness.Interval).Should(Equal(cptest.Absent))
		Eventually(statesOf(ctx, secrets[1:]...), harness.Timeout, harness.Interval).Should(allIn(cptest.Absent))
		Eventually(cptest.StateOf(ctx, heldSecret), harness.Timeout, harness.Interval).Should(Equal(cptest.Deleting))
		Consistently(cptest.StateOf(ctx, cptest.FirstControlPlane(namespace)), 3*time.Second, harness.Interval).
			Should(Equal(cptest.Deleting))

		By("letting the ControlPlane object go once the last Secret is gone")
		cptest.SetFinalizer(ctx, heldSecret, false)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append([]client.Object{service},
			secrets...)...)...)
	})

	It("[CP-092] completes when the API server never answered, and leaves the Etcd object and its Secrets as they "+
		"are", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		Eventually(statesOf(ctx, componentDeployments(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(cptest.Present))
		Eventually(statesOf(ctx, deletedSecrets(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(cptest.Present))
		// The API server is asked, and never answers.
		cptest.WaitForCalls(harness.APIServerMethodReady, cptest.ServerOf(namespace), 0)
		before, err := snapshotEtcd(ctx, e)
		Expect(err).NotTo(HaveOccurred())

		cptest.DeleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append(
			[]client.Object{firstService(namespace)}, deletedSecrets(namespace)...)...)...)
		Expect(snapshotEtcd(ctx, e)).To(Equal(before))
		Consistently(func() (*etcdSnapshot, error) { return snapshotEtcd(ctx, e) }, 3*time.Second, harness.Interval).
			Should(Equal(before))
	})

	It("[CP-092] completes when the Etcd object is not ready", func() {
		e, _ := harness.NewEtcdWithModel(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		Eventually(cptest.AvailableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		harness.WaitForSecret(ctx, namespace, "first"+cptest.KubeconfigSuffix)

		cptest.DeleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append([]client.Object{firstService(namespace)},
			deletedSecrets(namespace)...)...)
		Expect(harness.EtcdExists(ctx, e)).To(BeTrue())
	})

	It("[CP-092] completes when the Etcd object is gone", func() {
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, cptest.StatusServiceCIDR)
		Eventually(statesOf(ctx, componentDeployments(namespace)...), harness.Timeout, harness.Interval).
			Should(allIn(cptest.Present))

		By("deleting the Etcd object first")
		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())
		Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())

		cptest.DeleteControlPlane(ctx, namespace)
		goneAfter(ctx, namespace, append(componentDeployments(namespace), append(
			[]client.Object{firstService(namespace)}, deletedSecrets(namespace)...)...)...)
	})
})
