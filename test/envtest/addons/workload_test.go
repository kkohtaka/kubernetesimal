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

package addons

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// What the specs of this suite share with the specs of the workload cluster in the suite of control planes: a ready
// Etcd object, the ControlPlane object "first" whose workload cluster the second API server of
// harness.WorkloadClusters plays, and the fake API server that makes it Available.

const (
	// joiningFieldManager is the field manager under which the operator writes into a workload cluster.
	joiningFieldManager = "kubernetesimal-controlplane-reconciler"
	// joiningServiceCIDR is spec.network.serviceCIDR of the control planes of these tests, the network of Services of
	// the second API server. Its tenth address after the network address is joiningClusterDNS.
	joiningServiceCIDR = harness.WorkloadServiceCIDR
	joiningClusterDNS  = "10.112.16.10"
	// writtenWithin is the bound of CP-154 and CP-190.
	writtenWithin = time.Minute
	// passInterval is longer than the time between two passes of the operator over a control plane that is
	// Available, so that waiting for it lets at least one pass run.
	passInterval = 12 * time.Second
	// holdFinalizer is a finalizer of the tests that keeps a ControlPlane object that is being deleted.
	holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"
	// absent is the state of an object that is gone.
	absent = "absent"
)

// errWorkloadCluster is what a workload cluster that fails every call fails with.
var errWorkloadCluster = errors.New("the workload cluster of the test fails every call")

// workload returns a client of the workload cluster with the credentials of its administrator.
func workload() client.Client {
	return harness.WorkloadClusters.Admin()
}

// getWorkload reads an object of the workload cluster into obj.
func getWorkload(ctx context.Context, obj client.Object) error {
	return workload().Get(ctx, client.ObjectKeyFromObject(obj), obj)
}

// kubeSystemConfigMap reads a ConfigMap of kube-system of the workload cluster.
func kubeSystemConfigMap(ctx context.Context, name string) (*corev1.ConfigMap, error) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name}}
	return cm, getWorkload(ctx, cm)
}

// yamlDocument parses a YAML document into generic values.
func yamlDocument(document string) map[string]any {
	var values map[string]any
	ExpectWithOffset(1, yaml.Unmarshal([]byte(document), &values)).To(Succeed())
	return values
}

// groupSubject returns a subject of RBAC for a group.
func groupSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: name}
}

// endpointHostPort returns the host and the port of the endpoint of "first", joined by a colon.
func endpointHostPort(namespace string) string {
	return fmt.Sprintf("first-apiserver.%s.svc:6443", namespace)
}

// serverOf returns the URL of the endpoint of the control plane "first".
func serverOf(namespace string) string {
	return "https://" + endpointHostPort(namespace)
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

// servedControlPlane creates a ready Etcd object and the ControlPlane object "first" with the service network
// joiningServiceCIDR, and serves its workload cluster.
func servedControlPlane(ctx context.Context, namespace string) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, "first", e.Name, joiningServiceCIDR)
	harness.WorkloadClusters.Serve(namespace, "first")
}

// answer makes the fake API server of the control plane "first" present its serving certificate, and answer that it
// is ready.
func answer(ctx context.Context, namespace string) {
	server := serverOf(namespace)
	secret := harness.WaitForSecret(ctx, namespace, "first-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	harness.APIServers.Present(server, certificate)
	harness.APIServers.AnswerReady(func(s string) bool { return s == server })
}

// waitForCalls waits until the operator has made more requests of a method to a server than it had made before.
func waitForCalls(method, server string, before int) {
	EventuallyWithOffset(1, func() int { return len(harness.APIServers.CallsTo(method, server)) },
		harness.Timeout, harness.Interval).Should(BeNumerically(">", before))
}

// controlPlaneOf returns a function that reads a ControlPlane object.
func controlPlaneOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlane, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlane, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp)
		return &cp, err
	}
}

// availableOf returns a function that reads the condition Available of a ControlPlane object, or nil while it has
// none.
func availableOf(ctx context.Context, namespace, name string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		cp, err := controlPlaneOf(ctx, namespace, name)()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable),
			nil
	}
}

// haveFalse matches a condition whose status is False, with a reason.
func haveFalse(reason string) OmegaMatcher {
	return And(Not(BeNil()), HaveField("Status", metav1.ConditionFalse), HaveField("Reason", reason))
}

// expectWellFormedConditions checks every condition of a ControlPlane object as CP-064 says, apart from the reasons,
// and returns them by type.
func expectWellFormedConditions(cp *kubernetesimalv1alpha1.ControlPlane) map[string]metav1.Condition {
	conditions := map[string]metav1.Condition{}
	for _, condition := range cp.Status.Conditions {
		ExpectWithOffset(1, conditions).NotTo(HaveKey(condition.Type), "two conditions have the type %s", condition.Type)
		conditions[condition.Type] = condition
		ExpectWithOffset(1, condition.Status).To(BeElementOf(metav1.ConditionTrue, metav1.ConditionFalse), condition.Type)
		ExpectWithOffset(1, condition.Reason).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.Message).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.LastTransitionTime.IsZero()).To(BeFalse(), condition.Type)
		ExpectWithOffset(1, condition.ObservedGeneration).To(Equal(cp.Generation), condition.Type)
	}
	return conditions
}

// makeAvailable makes the API server of "first" answer, waits until the condition Available is True, and returns
// when it became True.
func makeAvailable(ctx context.Context, namespace string) time.Time {
	answer(ctx, namespace)
	var since time.Time
	EventuallyWithOffset(1, func() (bool, error) {
		condition, err := availableOf(ctx, namespace, "first")()
		if err != nil || condition == nil || condition.Status != metav1.ConditionTrue {
			return false, err
		}
		since = condition.LastTransitionTime.Time
		return true, nil
	}, harness.Timeout, harness.Interval).Should(BeTrue())
	return since
}

// existingObjects returns a function that returns the UID of each of objs that exists in the workload cluster, by
// its name.
func existingObjects(ctx context.Context, objs func() []client.Object) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		existing := map[string]types.UID{}
		for _, obj := range objs() {
			if err := getWorkload(ctx, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			existing[harness.WorkloadObjectNameOf(obj)] = obj.GetUID()
		}
		return existing, nil
	}
}

// deleteObjects deletes each of objs from the workload cluster, and waits until they are gone.
func deleteObjects(ctx context.Context, objs func() []client.Object) {
	EventuallyWithOffset(1, func() (map[string]types.UID, error) {
		for _, obj := range objs() {
			if err := client.IgnoreNotFound(workload().Delete(ctx, obj)); err != nil {
				return nil, err
			}
		}
		return existingObjects(ctx, objs)()
	}, harness.Timeout, harness.Interval).Should(BeEmpty())
}

// waitForAllObjects waits until each of objs exists, at the latest until deadline, and returns their UIDs by name.
func waitForAllObjects(ctx context.Context, objs func() []client.Object, deadline time.Time) map[string]types.UID {
	var existing map[string]types.UID
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		existing, err = existingObjects(ctx, objs)()
		var missing []string
		for _, obj := range objs() {
			if name := harness.WorkloadObjectNameOf(obj); existing[name] == "" {
				missing = append(missing, name)
			}
		}
		return missing, err
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing objects")
	return existing
}

// deleteObjectsForJoining deletes every object for joining from the workload cluster.
func deleteObjectsForJoining(ctx context.Context) {
	deleteObjects(ctx, harness.ObjectsForJoining)
}

// waitForAllObjectsForJoining waits until every object for joining exists, at the latest until deadline.
func waitForAllObjectsForJoining(ctx context.Context, deadline time.Time) {
	waitForAllObjects(ctx, harness.ObjectsForJoining, deadline)
}

// writesFor returns the requests for the workload cluster of "first" that write.
func writesFor(namespace string) []harness.WorkloadCall {
	var writes []harness.WorkloadCall
	for _, call := range harness.WorkloadClusters.CallsFor(namespace, "first") {
		switch call.Request {
		case "", "Get", "List", "Watch":
		default:
			writes = append(writes, call)
		}
	}
	return writes
}

// waitForPass waits until the operator has written to the workload cluster of "first" again, as it does in every
// pass while the control plane is Available.
func waitForPass(namespace string) {
	before := len(writesFor(namespace))
	EventuallyWithOffset(1, func() int { return len(writesFor(namespace)) }, passInterval+harness.Timeout,
		harness.Interval).Should(BeNumerically(">", before))
}

// firstControlPlane returns a ControlPlane object that names the ControlPlane object "first" of a namespace.
func firstControlPlane(namespace string) client.Object {
	return &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"}}
}

// deleteControlPlane deletes the ControlPlane object "first".
func deleteControlPlane(ctx context.Context, namespace string) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, firstControlPlane(namespace))).To(Succeed())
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

// releaseOnCleanup removes holdFinalizer from the ControlPlane object "first" when the spec ends, if it is still
// there.
func releaseOnCleanup(ctx context.Context, namespace string) {
	DeferCleanup(func() {
		cp := firstControlPlane(namespace)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), cp); err == nil {
			setFinalizer(ctx, cp, false)
		}
	})
}

// stateOf returns a function that tells whether an object of the management cluster exists or is gone.
func stateOf(ctx context.Context, obj client.Object) func() (string, error) {
	return func() (string, error) {
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			if apierrors.IsNotFound(err) {
				return absent, nil
			}
			return "", err
		}
		return "present", nil
	}
}
