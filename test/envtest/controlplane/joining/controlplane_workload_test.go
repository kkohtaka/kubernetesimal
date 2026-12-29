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

package joining

import (
	"context"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the objects of the workload cluster
// that kubeadm join reads: CP-150 to CP-156.
//
// The workload cluster is the second API server of harness.WorkloadClusters, which plays it for the control plane
// "first" of the namespace of a test once the test serves it. The controllers of a workload cluster do not run there,
// so the tests show the objects, not what the bootstrap signer or the approver of certificates do with them. That
// kubeadm join reads them is claimed by the end-to-end test.

const (
	// joiningGroup is the joining group of the specification.
	joiningGroup = "system:bootstrappers:kubeadm:default-node-token"
	// nodesGroup is the group of the client certificates of kubelets.
	nodesGroup = "system:nodes"
	// joiningFieldManager is the field manager under which the operator writes into a workload cluster.
	joiningFieldManager = "kubernetesimal-controlplane-reconciler"
	// joiningServiceCIDR is spec.network.serviceCIDR of the control planes of these tests. Its tenth address after the
	// network address is joiningClusterDNS.
	joiningServiceCIDR = harness.WorkloadServiceCIDR
	// joiningClusterDNS is the tenth address of joiningServiceCIDR after the network address.
	joiningClusterDNS = "10.112.16.10"
	// writtenWithin is the time within which CP-154 says that the objects for joining are written.
	writtenWithin = time.Minute
	// passInterval is longer than the time between two passes of the operator over a control plane that is
	// Available, so that waiting for it lets at least one pass run.
	passInterval = 12 * time.Second
)

// errWorkloadCluster is what a workload cluster that fails every call fails with.
var errWorkloadCluster = errors.New("the workload cluster of the test fails every call")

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

// nameOf returns how harness.WorkloadCall names an object of objectsForJoining.
func nameOf(obj client.Object) string {
	return harness.WorkloadObjectName(kindOf(obj), obj.GetNamespace(), obj.GetName())
}

// namesOfObjectsForJoining returns the names of all objects for joining, as harness.WorkloadCall names them.
func namesOfObjectsForJoining() []string {
	var names []string
	for _, obj := range objectsForJoining() {
		names = append(names, nameOf(obj))
	}
	return names
}

// namesOfAddonObjects returns the names of the add-on objects of kube-proxy and CoreDNS, as harness.WorkloadCall
// names them. The suite test/envtest/addons tests them.
func namesOfAddonObjects() []string {
	var names []string
	for _, obj := range harness.AddonObjects() {
		names = append(names, harness.WorkloadObjectNameOf(obj))
	}
	return names
}

// waitForAllAddonObjects waits until every add-on object exists, at the latest until deadline.
func waitForAllAddonObjects(ctx context.Context, deadline time.Time) {
	EventuallyWithOffset(1, func() ([]string, error) {
		var missing []string
		for _, obj := range harness.AddonObjects() {
			if err := getWorkload(ctx, obj); err != nil {
				if !apierrors.IsNotFound(err) {
					return nil, err
				}
				missing = append(missing, harness.WorkloadObjectNameOf(obj))
			}
		}
		return missing, nil
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing add-on objects")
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
	e := cptest.ReadyEtcd(ctx, namespace)
	harness.NewControlPlane(ctx, namespace, "first", e.Name, joiningServiceCIDR)
	harness.WorkloadClusters.Serve(namespace, "first")
}

// makeAvailable makes the API server of "first" answer, waits until the condition Available is True, and returns
// when it became True.
func makeAvailable(ctx context.Context, namespace string) time.Time {
	cptest.Answer(ctx, namespace)
	var since time.Time
	EventuallyWithOffset(1, func() (bool, error) {
		condition, err := cptest.AvailableOf(ctx, namespace, "first")()
		if err != nil || condition == nil || condition.Status != metav1.ConditionTrue {
			return false, err
		}
		since = condition.LastTransitionTime.Time
		return true, nil
	}, harness.Timeout, harness.Interval).Should(BeTrue())
	return since
}

// waitForAllObjectsForJoining waits until every object for joining exists, at the latest until deadline.
func waitForAllObjectsForJoining(ctx context.Context, deadline time.Time) map[string]types.UID {
	var existing map[string]types.UID
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		existing, err = existingObjectsForJoining(ctx)()
		var missing []string
		for _, name := range namesOfObjectsForJoining() {
			if _, ok := existing[name]; !ok {
				missing = append(missing, name)
			}
		}
		return missing, err
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing objects for joining")
	return existing
}

// availableControlPlane creates the served control plane "first", makes it Available, and waits until every object
// for joining exists.
func availableControlPlane(ctx context.Context, namespace string) {
	servedControlPlane(ctx, namespace)
	since := makeAvailable(ctx, namespace)
	waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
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

// clusterAuthorityPEM returns the certificate of the cluster authority of "first", as its Secret holds it.
func clusterAuthorityPEM(ctx context.Context, namespace string) []byte {
	return harness.WaitForSecret(ctx, namespace, "first-ca").Data[corev1.TLSCertKey]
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

// getConfigMapRule is the rule that allows get on one ConfigMap.
func getConfigMapRule(name string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{{
		Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"configmaps"},
		ResourceNames: []string{name},
	}}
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

// expectClusterInfo checks the ConfigMap cluster-info and its Role and RoleBinding as CP-150 describes them.
func expectClusterInfo(ctx context.Context, namespace string) {
	cm, err := configMap(ctx, "kube-public", "cluster-info")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	config, err := clientcmd.Load([]byte(cm.Data["kubeconfig"]))
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the key kubeconfig of cluster-info is a kubeconfig")
	ExpectWithOffset(1, config.Clusters).To(HaveLen(1), "the kubeconfig of cluster-info has one cluster")
	for _, cluster := range config.Clusters {
		ExpectWithOffset(1, cluster.Server).To(Equal("https://" + endpointHostPort(namespace)))
		ExpectWithOffset(1, cluster.CertificateAuthorityData).To(Equal(clusterAuthorityPEM(ctx, namespace)))
		ExpectWithOffset(1, cluster.CertificateAuthority).To(BeEmpty())
	}
	ExpectWithOffset(1, config.AuthInfos).To(BeEmpty(), "the kubeconfig of cluster-info holds no credentials")
	ExpectWithOffset(1, yamlDocument(cm.Data["kubeconfig"])["users"]).To(Or(BeNil(), BeEmpty()),
		"the kubeconfig of cluster-info has no users")
	expectRoleAndBinding(ctx, "kube-public", "kubeadm:bootstrap-signer-clusterinfo", getConfigMapRule("cluster-info"),
		userSubject("system:anonymous"))
}

// expectKubeadmConfig checks the ConfigMap kubeadm-config and its Role and RoleBinding as CP-151 describes them.
func expectKubeadmConfig(ctx context.Context, namespace string) {
	cm, err := configMap(ctx, "kube-system", "kubeadm-config")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, yamlDocument(cm.Data["ClusterConfiguration"])).To(Equal(map[string]any{
		"apiVersion":           "kubeadm.k8s.io/v1beta4",
		"kind":                 "ClusterConfiguration",
		"clusterName":          "first",
		"kubernetesVersion":    harness.ControlPlaneVersion,
		"controlPlaneEndpoint": endpointHostPort(namespace),
		"networking": map[string]any{
			"serviceSubnet": joiningServiceCIDR,
			"podSubnet":     harness.ControlPlanePodCIDR,
			"dnsDomain":     "cluster.local",
		},
	}))
	expectRoleAndBinding(ctx, "kube-system", "kubeadm:nodes-kubeadm-config", getConfigMapRule("kubeadm-config"),
		groupSubject(joiningGroup), groupSubject(nodesGroup))
}

// expectKubeletConfig checks the ConfigMap kubelet-config and its Role and RoleBinding as CP-152 describes them.
func expectKubeletConfig(ctx context.Context) {
	cm, err := configMap(ctx, "kube-system", "kubelet-config")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, yamlDocument(cm.Data["kubelet"])).To(Equal(map[string]any{
		"apiVersion": "kubelet.config.k8s.io/v1beta1",
		"kind":       "KubeletConfiguration",
		"authentication": map[string]any{
			"anonymous": map[string]any{"enabled": false},
			"webhook":   map[string]any{"enabled": true},
			"x509":      map[string]any{"clientCAFile": "/etc/kubernetes/pki/ca.crt"},
		},
		"authorization":      map[string]any{"mode": "Webhook"},
		"cgroupDriver":       "systemd",
		"clusterDNS":         []any{joiningClusterDNS},
		"clusterDomain":      "cluster.local",
		"rotateCertificates": true,
	}))
	expectRoleAndBinding(ctx, "kube-system", "kubeadm:kubelet-config", getConfigMapRule("kubelet-config"),
		groupSubject(joiningGroup), groupSubject(nodesGroup))
}

// expectClusterRoleBindings checks the ClusterRoleBindings and the ClusterRole of CP-153.
func expectClusterRoleBindings(ctx context.Context) {
	for _, want := range []struct {
		name, clusterRole string
		subject           rbacv1.Subject
	}{
		{"kubeadm:kubelet-bootstrap", "system:node-bootstrapper", groupSubject(joiningGroup)},
		{"kubeadm:node-autoapprove-bootstrap",
			"system:certificates.k8s.io:certificatesigningrequests:nodeclient", groupSubject(joiningGroup)},
		{"kubeadm:node-autoapprove-certificate-rotation",
			"system:certificates.k8s.io:certificatesigningrequests:selfnodeclient", groupSubject(nodesGroup)},
		{"kubeadm:get-nodes", "kubeadm:get-nodes", groupSubject(joiningGroup)},
		{"kubernetesimal:apiserver-kubelet-client", "system:kubelet-api-admin",
			userSubject("kube-apiserver-kubelet-client")},
	} {
		binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: want.name}}
		ExpectWithOffset(1, getWorkload(ctx, binding)).To(Succeed())
		ExpectWithOffset(1, binding.RoleRef).To(Equal(rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: want.clusterRole,
		}), "the role of the ClusterRoleBinding %s", want.name)
		ExpectWithOffset(1, binding.Subjects).To(ConsistOf(want.subject), "the subjects of the ClusterRoleBinding %s",
			want.name)
	}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "kubeadm:get-nodes"}}
	ExpectWithOffset(1, getWorkload(ctx, role)).To(Succeed())
	ExpectWithOffset(1, role.Rules).To(Equal([]rbacv1.PolicyRule{{
		Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"nodes"},
	}}))
	ExpectWithOffset(1, role.AggregationRule).To(BeNil())
}

// objectsForJoiningAsSpecified returns a function that checks every object for joining, and returns the first
// difference from the specification, for Eventually to retry.
func objectsForJoiningAsSpecified(ctx context.Context, namespace string) func() error {
	return func() error {
		return InterceptGomegaFailure(func() {
			expectClusterInfo(ctx, namespace)
			expectKubeadmConfig(ctx, namespace)
			expectKubeletConfig(ctx)
			expectClusterRoleBindings(ctx)
		})
	}
}

// managedByOperator lists every object of every kind of the workload cluster, and returns the names of those whose
// metadata.managedFields has an entry of the field manager of the operator, as harness.WorkloadCall names them.
func managedByOperator(ctx context.Context) []string {
	config := harness.WorkloadClusters.Config()
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	lists, err := discoveryClient.ServerPreferredResources()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	metadataClient, err := metadata.NewForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	var managed []string
	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		for _, resource := range list.APIResources {
			if !containsVerb(resource.Verbs, "list") {
				continue
			}
			objects, err := metadataClient.Resource(gv.WithResource(resource.Name)).List(ctx, metav1.ListOptions{})
			ExpectWithOffset(1, err).NotTo(HaveOccurred(), "listing %s", resource.Name)
			for _, obj := range objects.Items {
				for _, entry := range obj.ManagedFields {
					if entry.Manager == joiningFieldManager {
						managed = append(managed, harness.WorkloadObjectName(resource.Kind, obj.Namespace, obj.Name))
						break
					}
				}
			}
		}
	}
	return managed
}

// containsVerb reports whether verbs holds verb.
func containsVerb(verbs metav1.Verbs, verb string) bool {
	for _, v := range verbs {
		if v == verb {
			return true
		}
	}
	return false
}

var _ = Describe("The objects of the workload cluster of a control plane that kubeadm join reads", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		deleteObjectsForJoining(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	Context("once the control plane is Available", func() {
		BeforeEach(func() {
			availableControlPlane(ctx, namespace)
		})

		It("[CP-150] has the ConfigMap cluster-info in kube-public with a kubeconfig for the endpoint and the "+
			"cluster authority, without credentials, which only system:anonymous may get", func() {
			expectClusterInfo(ctx, namespace)

			By("asking for it without credentials")
			anonymous, err := kubernetes.NewForConfig(rest.AnonymousClientConfig(harness.WorkloadClusters.Config()))
			Expect(err).NotTo(HaveOccurred())
			cm, err := anonymous.CoreV1().ConfigMaps("kube-public").Get(ctx, "cluster-info", metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(cm.Data).To(HaveKey("kubeconfig"))
			_, err = anonymous.CoreV1().ConfigMaps("kube-public").List(ctx, metav1.ListOptions{})
			Expect(apierrors.IsForbidden(err)).To(BeTrue(), "listing the ConfigMaps of kube-public is answered "+
				"with %v, want 403", err)
		})

		It("[CP-151] has the ConfigMap kubeadm-config in kube-system with the ClusterConfiguration of the control "+
			"plane, which the joining group and system:nodes may get", func() {
			expectKubeadmConfig(ctx, namespace)
		})

		It("[CP-152] has the ConfigMap kubelet-config in kube-system with the KubeletConfiguration of the nodes, "+
			"which the joining group and system:nodes may get", func() {
			expectKubeletConfig(ctx)
		})

		It("[CP-153] has the ClusterRoleBindings for the TLS bootstrap of kubelets and for the API server's client "+
			"certificate for kubelets", func() {
			expectClusterRoleBindings(ctx)
		})

		It("[CP-154] writes an object for joining again within one minute after it is deleted or a field for "+
			"joining is changed, and leaves the other fields of the objects as they are", func() {
			before, err := existingObjectsForJoining(ctx)()
			Expect(err).NotTo(HaveOccurred())

			By("deleting objects for joining")
			deleted := []client.Object{
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kubelet-config"}},
				&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{
					Namespace: "kube-system", Name: "kubeadm:nodes-kubeadm-config",
				}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "kubeadm:get-nodes"}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kubeadm:kubelet-bootstrap"}},
			}
			for _, obj := range deleted {
				Expect(workload().Delete(ctx, obj)).To(Succeed())
			}
			deadline := time.Now().Add(writtenWithin)
			after := waitForAllObjectsForJoining(ctx, deadline)
			for _, obj := range deleted {
				Expect(after[nameOf(obj)]).NotTo(Equal(before[nameOf(obj)]), "%s was written again", nameOf(obj))
			}
			Eventually(objectsForJoiningAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())

			By("changing fields for joining, and adding keys, labels, and annotations")
			clusterInfo := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-public", Name: "cluster-info"}}
			harness.Change(ctx, workload(), clusterInfo, func() {
				clusterInfo.Data["kubeconfig"] = "changed"
				clusterInfo.Data["jws-kubeconfig-abcdef"] = "a signature"
				clusterInfo.Labels = map[string]string{"example.com/added": "label"}
			})

			kubeadmConfig := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kubeadm-config"}}
			harness.Change(ctx, workload(), kubeadmConfig, func() {
				kubeadmConfig.Data["ClusterConfiguration"] = "kind: ClusterConfiguration\nclusterName: changed\n"
				kubeadmConfig.Annotations = map[string]string{"example.com/added": "annotation"}
			})

			role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kubeadm:kubelet-config"}}
			harness.Change(ctx, workload(), role, func() {
				role.Rules = append(role.Rules, rbacv1.PolicyRule{
					Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"secrets"},
				})
				role.Labels = map[string]string{"example.com/added": "label"}
			})

			binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
				Name: "kubernetesimal:apiserver-kubelet-client",
			}}
			harness.Change(ctx, workload(), binding, func() {
				binding.Subjects = append(binding.Subjects, groupSubject("system:authenticated"))
			})

			deadline = time.Now().Add(writtenWithin)
			Eventually(objectsForJoiningAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())

			By("keeping what others added")
			waitForPass(namespace)
			Expect(objectsForJoiningAsSpecified(ctx, namespace)()).To(Succeed())
			clusterInfo, err = configMap(ctx, "kube-public", "cluster-info")
			Expect(err).NotTo(HaveOccurred())
			Expect(clusterInfo.Data).To(HaveKeyWithValue("jws-kubeconfig-abcdef", "a signature"))
			Expect(clusterInfo.Labels).To(HaveKeyWithValue("example.com/added", "label"))
			kubeadmConfig, err = configMap(ctx, "kube-system", "kubeadm-config")
			Expect(err).NotTo(HaveOccurred())
			Expect(kubeadmConfig.Annotations).To(HaveKeyWithValue("example.com/added", "annotation"))
			Expect(getWorkload(ctx, role)).To(Succeed())
			Expect(role.Labels).To(HaveKeyWithValue("example.com/added", "label"))
		})

		It("[CP-154] writes an object for joining again within one minute after it is deleted, also when writing "+
			"it failed before", func() {
			// failedAfter waits until the reconciler of ControlPlane objects has made a call for "first" after a time,
			// which fails while every call fails.
			failedAfter := func(since time.Time) {
				GinkgoHelper()
				Eventually(func() []harness.WorkloadCall {
					var failed []harness.WorkloadCall
					for _, call := range harness.WorkloadClusters.CallsFor(namespace, "first") {
						if call.Caller == "" && call.At.After(since) {
							failed = append(failed, call)
						}
					}
					return failed
				}, writtenWithin, harness.Interval).ShouldNot(BeEmpty())
			}

			By("making every request to the workload cluster fail, and waiting for a call that fails")
			harness.WorkloadClusters.Fail(errWorkloadCluster)
			// A call that a pass made before can still be in flight, and write the object after it is deleted. The
			// passes over a control plane run one at a time, and each makes one call at a time, so once a call has
			// failed, no call made before it is in flight any more.
			failedAfter(time.Now())

			By("deleting an object for joining")
			deletedAt := time.Now()
			Expect(workload().Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kubelet-config",
			}})).To(Succeed())

			By("waiting until a pass of the operator has tried to write, and failed")
			failedAfter(deletedAt)
			existing, err := existingObjectsForJoining(ctx)()
			Expect(err).NotTo(HaveOccurred())
			Expect(existing).NotTo(HaveKey("ConfigMap kube-system/kubelet-config"))

			By("answering requests again")
			harness.WorkloadClusters.Fail(nil)
			deadline := time.Now().Add(writtenWithin)
			waitForAllObjectsForJoining(ctx, deadline)
			Eventually(objectsForJoiningAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())
		})

		It("[CP-191] has an entry of the operator in metadata.managedFields of the objects of the control plane in "+
			"the workload cluster and of no other object of it, and writes no other object", func() {
			// The objects of the control plane in the workload cluster are the objects for joining and the add-on
			// objects, of kube-proxy and CoreDNS and of the tunnel.
			objectsOfTheControlPlane := append(namesOfObjectsForJoining(), namesOfAddonObjects()...)
			objectsOfTheControlPlane = append(objectsOfTheControlPlane, namesOfTunnelObjects()...)

			By("letting the operator write objects again")
			Expect(workload().Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kubeadm-config",
			}})).To(Succeed())
			Expect(workload().Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "coredns",
			}})).To(Succeed())
			waitForAllObjectsForJoining(ctx, time.Now().Add(writtenWithin))
			waitForAllAddonObjects(ctx, time.Now().Add(writtenWithin))
			waitForAllTunnelObjects(ctx, time.Now().Add(writtenWithin))
			waitForPass(namespace)

			// An object that the operator writes with no field of its own, such as a ServiceAccount of the add-ons,
			// has no entry of it. Every object for joining has fields for joining, and so an entry.
			managed := managedByOperator(ctx)
			Expect(managed).To(HaveEach(BeElementOf(objectsOfTheControlPlane)))
			Expect(managed).To(ContainElements(namesOfObjectsForJoining()))
			writes := writesFor(namespace)
			Expect(writes).NotTo(BeEmpty())
			for _, call := range writes {
				Expect(objectsOfTheControlPlane).To(ContainElement(call.Object),
					"the operator made the request %s for %q", call.Request, call.Object)
			}
		})

		It("[CP-156] does not ask the workload cluster while the ControlPlane object is deleted, does not wait for "+
			"it, and leaves the objects for joining in it", func() {
			before, err := existingObjectsForJoining(ctx)()
			Expect(err).NotTo(HaveOccurred())

			By("holding the ControlPlane object, so that it stays while it is deleted")
			cptest.SetFinalizer(ctx, cptest.FirstControlPlane(namespace), true)
			DeferCleanup(func() {
				cp := cptest.FirstControlPlane(namespace)
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), cp); err == nil {
					cptest.SetFinalizer(ctx, cp, false)
				}
			})

			By("waiting until a pass has written to the workload cluster, and failing every call from then on")
			waitForPass(namespace)
			last := -1
			Eventually(func() bool {
				calls := len(harness.WorkloadClusters.CallsFor(namespace, "first"))
				ended := calls == last
				last = calls
				return ended
			}).WithTimeout(harness.Timeout).WithPolling(time.Second).Should(BeTrue(), "the pass to end")
			harness.WorkloadClusters.Fail(errWorkloadCluster)

			By("deleting the ControlPlane object")
			deletedAt := time.Now()
			cptest.DeleteControlPlane(ctx, namespace)
			Eventually(cptest.AvailableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
			Consistently(func() []harness.WorkloadCall {
				var calls []harness.WorkloadCall
				for _, call := range harness.WorkloadClusters.CallsFor(namespace, "first") {
					if call.At.After(deletedAt) {
						calls = append(calls, call)
					}
				}
				return calls
			}, passInterval, harness.Interval).Should(BeEmpty())

			By("letting the deletion complete while every call to the workload cluster fails")
			cptest.SetFinalizer(ctx, cptest.FirstControlPlane(namespace), false)
			Eventually(cptest.StateOf(ctx, cptest.FirstControlPlane(namespace)), harness.Timeout, harness.Interval).
				Should(Equal(cptest.Absent))
			for _, call := range harness.WorkloadClusters.CallsFor(namespace, "first") {
				Expect(call.At.After(deletedAt)).To(BeFalse(), "the operator made the call %+v while the "+
					"ControlPlane object was deleted", call)
			}
			Expect(existingObjectsForJoining(ctx)()).To(Equal(before))
		})
	})

	It("[CP-154] writes nothing into the workload cluster while the control plane is not Available, and writes the "+
		"objects for joining within one minute after it becomes Available for the first time", func() {
		servedControlPlane(ctx, namespace)
		server := cptest.ServerOf(namespace)

		By("not answering as the API server")
		cptest.WaitForCalls(harness.APIServerMethodReady, server, 1)
		Consistently(func() []harness.WorkloadCall { return harness.WorkloadClusters.CallsFor(namespace, "first") },
			passInterval, harness.Interval).Should(BeEmpty())
		Expect(existingObjectsForJoining(ctx)()).To(BeEmpty())

		By("answering")
		since := makeAvailable(ctx, namespace)
		waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
		Eventually(objectsForJoiningAsSpecified(ctx, namespace), time.Until(since.Add(writtenWithin)), harness.Interval).
			Should(Succeed())

		By("not answering any more")
		harness.APIServers.AnswerReady(nil)
		Eventually(cptest.AvailableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(cptest.HaveFalse(kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))
		calls := len(harness.WorkloadClusters.CallsFor(namespace, "first"))
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kubelet-config"}}
		Expect(workload().Delete(ctx, cm)).To(Succeed())
		cptest.WaitForCalls(harness.APIServerMethodReady, server, len(harness.APIServers.CallsTo(
			harness.APIServerMethodReady, server)))
		Consistently(func() int { return len(harness.WorkloadClusters.CallsFor(namespace, "first")) },
			passInterval, harness.Interval).Should(Equal(calls))
		Expect(apierrors.IsNotFound(getWorkload(ctx, cm))).To(BeTrue(), "the deleted ConfigMap was written again")
	})

	It("[CP-154] takes over an object for joining that exists before it writes it: overwrites its fields for "+
		"joining, and leaves its other fields", func() {
		By("creating objects for joining before the control plane is Available")
		kubeadmConfig := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kubeadm-config",
				Labels: map[string]string{"example.com/created": "first"},
			},
			Data: map[string]string{
				"ClusterConfiguration": "kind: ClusterConfiguration\nclusterName: someone-else\n",
				"other":                "kept",
			},
		}
		Expect(workload().Create(ctx, kubeadmConfig)).To(Succeed())
		getNodes := &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{
				Name: "kubeadm:get-nodes", Annotations: map[string]string{"example.com/created": "first"},
			},
			Rules: []rbacv1.PolicyRule{
				{Verbs: []string{"get", "list"}, APIGroups: []string{""}, Resources: []string{"nodes"}},
				{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods"}},
			},
		}
		Expect(workload().Create(ctx, getNodes)).To(Succeed())
		// The role of a binding cannot be changed, so the operator has to write this one again as a new object.
		kubeletConfigBinding := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kubeadm:kubelet-config",
				Labels: map[string]string{"example.com/created": "first"},
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{groupSubject("system:authenticated")},
		}
		Expect(workload().Create(ctx, kubeletConfigBinding)).To(Succeed())
		bootstrapBinding := &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "kubeadm:kubelet-bootstrap",
				Annotations: map[string]string{"example.com/created": "first"},
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{groupSubject("system:authenticated")},
		}
		Expect(workload().Create(ctx, bootstrapBinding)).To(Succeed())

		By("making the control plane Available")
		servedControlPlane(ctx, namespace)
		since := makeAvailable(ctx, namespace)
		Eventually(objectsForJoiningAsSpecified(ctx, namespace), time.Until(since.Add(writtenWithin)), harness.Interval).
			Should(Succeed())

		By("keeping the other fields")
		waitForPass(namespace)
		Expect(objectsForJoiningAsSpecified(ctx, namespace)()).To(Succeed())
		Expect(getWorkload(ctx, kubeadmConfig)).To(Succeed())
		Expect(kubeadmConfig.Data).To(HaveKeyWithValue("other", "kept"))
		Expect(kubeadmConfig.Labels).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, getNodes)).To(Succeed())
		Expect(getNodes.Annotations).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, kubeletConfigBinding)).To(Succeed())
		Expect(kubeletConfigBinding.Labels).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, bootstrapBinding)).To(Succeed())
		Expect(bootstrapBinding.Annotations).To(HaveKeyWithValue("example.com/created", "first"))
	})
})
