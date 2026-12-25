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

package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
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

// The helpers below are copies of the helpers of the same names in the package controlplane, whose specs read the
// same control plane and workload cluster. They are copied, not shared, so that the specs of the tunnel run as a
// package of their own, in parallel with the package controlplane, within the time that the test target allows.

// apiServerDeployment waits until the Deployment of the API server of the control plane first exists, and returns it.
func apiServerDeployment(ctx context.Context, namespace string) *appsv1.Deployment {
	var deployment appsv1.Deployment
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: "first" + apiServerSuffix}, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return &deployment
}

// apiServerContainer returns the container of a Pod template that runs kube-apiserver.
func apiServerContainer(template *corev1.PodTemplateSpec) *corev1.Container {
	for i := range template.Spec.Containers {
		if template.Spec.Containers[i].Name == "kube-apiserver" {
			return &template.Spec.Containers[i]
		}
	}
	Fail("the Pod template has no container kube-apiserver")
	return nil
}

// flagsOf returns the flags of the command line of a container, by name without the dashes. A flag that is given
// more than once fails the test.
func flagsOf(container *corev1.Container) map[string]string {
	flags := map[string]string{}
	for _, arg := range append(append([]string{}, container.Command...), container.Args...) {
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name, value, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		ExpectWithOffset(1, flags).NotTo(HaveKey(name), "the flag --%s is given more than once", name)
		flags[name] = value
	}
	return flags
}

// projectedKey is a key of a Secret that a volume makes a file of.
type projectedKey struct {
	Secret, Key string
}

// secretFile returns the key of the Secret that a file of a container comes from, by the mounts of the container and
// the volumes of the Pod template. It also returns every key of that Secret that the volume makes a file of.
func secretFile(template *corev1.PodTemplateSpec, container *corev1.Container, file string) (projectedKey, []string) {
	for _, mount := range container.VolumeMounts {
		if mount.SubPath != "" || path.Dir(file) != path.Clean(mount.MountPath) {
			continue
		}
		for _, volume := range template.Spec.Volumes {
			if volume.Name != mount.Name {
				continue
			}
			ExpectWithOffset(1, volume.Secret).NotTo(BeNil(), "the file %s is not from a Secret", file)
			name := path.Base(file)
			if len(volume.Secret.Items) == 0 {
				// Every key of the Secret is a file of the same name.
				return projectedKey{Secret: volume.Secret.SecretName, Key: name}, nil
			}
			var projected []string
			found := projectedKey{}
			for _, item := range volume.Secret.Items {
				projected = append(projected, item.Key)
				if path.Clean(item.Path) == name {
					found = projectedKey{Secret: volume.Secret.SecretName, Key: item.Key}
				}
			}
			ExpectWithOffset(1, found.Secret).NotTo(BeEmpty(), "the volume %s has no file %s", volume.Name, name)
			return found, projected
		}
		Fail(fmt.Sprintf("the Pod template has no volume %s", mount.Name))
	}
	Fail(fmt.Sprintf("no volume is mounted where the file %s is", file))
	return projectedKey{}, nil
}

// fileSource returns the key of the Secret that a file of a container comes from, as secretFile does.
func fileSource(template *corev1.PodTemplateSpec, container *corev1.Container, file string) projectedKey {
	key, _ := secretFile(template, container, file)
	return key
}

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

// deploymentNamed returns a Deployment that names one of a namespace.
func deploymentNamed(namespace, name string) client.Object {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// firstControlPlane returns a ControlPlane object that names the ControlPlane object "first" of a namespace.
func firstControlPlane(namespace string) client.Object {
	return &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "first"}}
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

// deleteControlPlane deletes the ControlPlane object "first".
func deleteControlPlane(ctx context.Context, namespace string) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, firstControlPlane(namespace))).To(Succeed())
}

// readyEtcd creates an Etcd object of one member, and waits until it is ready and its status names its cluster
// Service and its authority.
func readyEtcd(ctx context.Context, namespace string) *kubernetesimalv1alpha1.Etcd {
	e, m := harness.NewEtcdWithModel(ctx, namespace)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
	waitForEtcdReady(ctx, e)
	return e
}

// availableOf returns a function that reads the condition Available of the ControlPlane object first, or nil while it has
// none.
func availableOf(ctx context.Context, namespace string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "first"}, &cp); err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(cp.Status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable),
			nil
	}
}

// haveFalse matches a condition whose status is False, with a reason.
func haveFalse(reason string) OmegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionFalse),
		HaveField("Reason", reason),
	)
}

// serverOf returns the URL of the endpoint of the control plane "first", as CP-051 writes it.
func serverOf(namespace string) string {
	return fmt.Sprintf("https://first-apiserver.%s.svc:6443", namespace)
}

// controlPlaneOf returns a function that reads a ControlPlane object.
func controlPlaneOf(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.ControlPlane, error) {
	return func() (*kubernetesimalv1alpha1.ControlPlane, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp)
		return &cp, err
	}
}

// answer makes the fake API server of the control plane "first" present the certificate of CP-031, answer that it is
// ready, and answer answeredVersion.
func answer(ctx context.Context, namespace string) {
	server := serverOf(namespace)
	harness.APIServers.Present(server, servingCertificateOf(ctx, namespace))
	harness.APIServers.AnswerReady(func(s string) bool { return s == server })
	harness.APIServers.AnswerVersion(func(s string) (string, error) {
		if s != server {
			return harness.NoVersion(s)
		}
		return answeredVersion, nil
	})
}

// waitForCalls waits until the operator has made more requests of a method to a server than it had made before.
func waitForCalls(method, server string, before int) {
	EventuallyWithOffset(1, func() int { return len(harness.APIServers.CallsTo(method, server)) },
		harness.Timeout, harness.Interval).Should(BeNumerically(">", before))
}

// expectWellFormedConditions checks every condition of a ControlPlane object as CP-064 says, apart from the reasons,
// and returns them by type.
func expectWellFormedConditions(cp *kubernetesimalv1alpha1.ControlPlane) map[string]metav1.Condition {
	conditions := map[string]metav1.Condition{}
	for _, condition := range cp.Status.Conditions {
		ExpectWithOffset(1, conditions).NotTo(HaveKey(condition.Type), "two conditions have the type %s", condition.Type)
		conditions[condition.Type] = condition
		ExpectWithOffset(1, condition.Type).NotTo(BeEmpty())
		ExpectWithOffset(1, condition.Status).To(BeElementOf(metav1.ConditionTrue, metav1.ConditionFalse), condition.Type)
		ExpectWithOffset(1, condition.Reason).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.Message).NotTo(BeEmpty(), condition.Type)
		ExpectWithOffset(1, condition.LastTransitionTime.IsZero()).To(BeFalse(), condition.Type)
		ExpectWithOffset(1, condition.ObservedGeneration).To(Equal(cp.Generation), condition.Type)
	}
	return conditions
}

// workload returns a client of the workload cluster with the credentials of its administrator.
func workload() client.Client {
	return harness.WorkloadClusters.Admin()
}

// getWorkload reads an object of the workload cluster into obj.
func getWorkload(ctx context.Context, obj client.Object) error {
	return workload().Get(ctx, client.ObjectKeyFromObject(obj), obj)
}

// configMap reads a ConfigMap of the workload cluster.
func configMap(ctx context.Context, namespace, name string) (*corev1.ConfigMap, error) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	return cm, getWorkload(ctx, cm)
}

// deleteObjectsForJoining deletes every object for joining from the workload cluster, and waits until they are gone.
func deleteObjectsForJoining(ctx context.Context) {
	EventuallyWithOffset(1, func() (map[string]types.UID, error) {
		for _, obj := range objectsForJoining() {
			if err := client.IgnoreNotFound(workload().Delete(ctx, obj)); err != nil {
				return nil, err
			}
		}
		return existingObjectsForJoining(ctx)()
	}, harness.Timeout, harness.Interval).Should(BeEmpty())
}

// servedControlPlane creates a ready Etcd object and the ControlPlane object "first" with the service network
// joiningServiceCIDR, and serves its workload cluster.
func servedControlPlane(ctx context.Context, namespace string) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, "first", e.Name, joiningServiceCIDR)
	harness.WorkloadClusters.Serve(namespace, "first")
}

// makeAvailable makes the API server of "first" answer, waits until the condition Available is True, and returns
// when it became True.
func makeAvailable(ctx context.Context, namespace string) time.Time {
	answer(ctx, namespace)
	var since time.Time
	EventuallyWithOffset(1, func() (bool, error) {
		condition, err := availableOf(ctx, namespace)()
		if err != nil || condition == nil || condition.Status != metav1.ConditionTrue {
			return false, err
		}
		since = condition.LastTransitionTime.Time
		return true, nil
	}, harness.Timeout, harness.Interval).Should(BeTrue())
	return since
}

// waitForPass waits until the operator has written to the workload cluster of "first" again, as it does in every
// pass while the control plane is Available.
func waitForPass(namespace string) {
	before := len(writesFor(namespace))
	EventuallyWithOffset(1, func() int { return len(writesFor(namespace)) }, passInterval+harness.Timeout,
		harness.Interval).Should(BeNumerically(">", before))
}

// endpointHostPort returns the host and the port of the endpoint of "first", joined by a colon.
func endpointHostPort(namespace string) string {
	return fmt.Sprintf("first-apiserver.%s.svc:6443", namespace)
}

// userSubject, groupSubject return a subject of RBAC for a user and a group.
func userSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: name}
}

func groupSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: name}
}

// expectRoleAndBinding checks that the Role of a name in a namespace has exactly the rules, and that its RoleBinding
// of the same name gives it to exactly the subjects.
func expectRoleAndBinding(
	ctx context.Context, namespace, name string, rules []rbacv1.PolicyRule, subjects ...rbacv1.Subject,
) {
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	ExpectWithOffset(1, getWorkload(ctx, role)).To(Succeed())
	ExpectWithOffset(1, role.Rules).To(Equal(rules), "the rules of the Role %s/%s", namespace, name)
	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	ExpectWithOffset(1, getWorkload(ctx, binding)).To(Succeed())
	ExpectWithOffset(1, binding.RoleRef).To(Equal(rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name}))
	ExpectWithOffset(1, binding.Subjects).To(ConsistOf(subjects), "the subjects of the RoleBinding %s/%s",
		namespace, name)
}

// yamlDocument parses a YAML document into generic values.
func yamlDocument(document string) map[string]any {
	var values map[string]any
	ExpectWithOffset(1, yaml.Unmarshal([]byte(document), &values)).To(Succeed())
	return values
}

// apiServerSuffix is the suffix of the names of the Service of CP-050 and of the Deployment of the API server.
const apiServerSuffix = "-apiserver"

// The states of an object during a deletion.
const (
	absent   = "absent"
	deleting = "deleting"
	present  = "present"
)
const (
	// answeredVersion is what the fake API server answers a request for /version with. It is not spec.version, so
	// that a test can tell the answer from a copy of the specification.
	answeredVersion = "v1.37.0-answered.1"
	// holdFinalizer is a finalizer of the tests that keeps a ControlPlane object that is being deleted.
	holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"
)

// waitForEtcdReady waits until an Etcd object is ready and its status names its cluster Service and its authority.
func waitForEtcdReady(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	EventuallyWithOffset(1, harness.ReconciledStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
		harness.HaveReady(metav1.ConditionTrue),
		HaveField("ServiceRef", Not(BeNil())),
		HaveField("CACertificateRef", Not(BeNil())),
		HaveField("CAPrivateKeyRef", Not(BeNil())),
	))
}

// servingCertificateOf returns the certificate of CP-013 of the control plane "first" with its key, which the API
// server presents on the endpoint (CP-031).
func servingCertificateOf(ctx context.Context, namespace string) tls.Certificate {
	secret := harness.WaitForSecret(ctx, namespace, "first-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// objectsForJoining returns an empty object of each of the objects for joining, with its namespace and name.
func objectsForJoining() []client.Object {
	named := func(obj client.Object, namespace, name string) client.Object {
		obj.SetNamespace(namespace)
		obj.SetName(name)
		return obj
	}
	return []client.Object{
		named(&corev1.ConfigMap{}, "kube-public", "cluster-info"),
		named(&rbacv1.Role{}, "kube-public", "kubeadm:bootstrap-signer-clusterinfo"),
		named(&rbacv1.RoleBinding{}, "kube-public", "kubeadm:bootstrap-signer-clusterinfo"),
		named(&corev1.ConfigMap{}, "kube-system", "kubeadm-config"),
		named(&rbacv1.Role{}, "kube-system", "kubeadm:nodes-kubeadm-config"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubeadm:nodes-kubeadm-config"),
		named(&corev1.ConfigMap{}, "kube-system", "kubelet-config"),
		named(&rbacv1.Role{}, "kube-system", "kubeadm:kubelet-config"),
		named(&rbacv1.RoleBinding{}, "kube-system", "kubeadm:kubelet-config"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:kubelet-bootstrap"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-autoapprove-bootstrap"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-autoapprove-certificate-rotation"),
		named(&rbacv1.ClusterRole{}, "", "kubeadm:get-nodes"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:get-nodes"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubernetesimal:apiserver-kubelet-client"),
	}
}

// existingObjectsForJoining returns a function that returns the UID of each object for joining that exists, by its
// name.
func existingObjectsForJoining(ctx context.Context) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		existing := map[string]types.UID{}
		for _, obj := range objectsForJoining() {
			if err := getWorkload(ctx, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			existing[nameOf(obj)] = obj.GetUID()
		}
		return existing, nil
	}
}

const (
	// joiningFieldManager is the field manager under which the operator writes into a workload cluster.
	joiningFieldManager = "kubernetesimal-controlplane-reconciler"
	// joiningServiceCIDR is spec.serviceCIDR of the control planes of these tests.
	joiningServiceCIDR = "10.112.16.0/20"
	// writtenWithin is the time within which CP-154 says that the objects for joining are written.
	writtenWithin = time.Minute
	// passInterval is longer than the time between two passes of the operator over a control plane that is
	// Available, so that waiting for it lets at least one pass run.
	passInterval = 12 * time.Second
)

// errWorkloadCluster is what a workload cluster that fails every call fails with.
var errWorkloadCluster = errors.New("the workload cluster of the test fails every call")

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

// nameOf returns how harness.WorkloadCall names an object of objectsForJoining.
func nameOf(obj client.Object) string {
	return harness.WorkloadObjectName(kindOf(obj), obj.GetNamespace(), obj.GetName())
}

// kindOf returns the kind of an object of objectsForJoining.
func kindOf(obj client.Object) string {
	switch obj.(type) {
	case *corev1.ConfigMap:
		return "ConfigMap"
	case *rbacv1.Role:
		return "Role"
	case *rbacv1.RoleBinding:
		return "RoleBinding"
	case *rbacv1.ClusterRole:
		return "ClusterRole"
	case *rbacv1.ClusterRoleBinding:
		return "ClusterRoleBinding"
	}
	Fail(fmt.Sprintf("an object of the type %T is not an object for joining", obj))
	return ""
}
