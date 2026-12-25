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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about kube-proxy and cluster DNS in the
// workload cluster: CP-160, CP-161, CP-163, CP-190, and CP-192 for their objects. The workload cluster is the second
// API server of harness.WorkloadClusters, as in the tests of the objects for joining. No controller runs there, so the
// tests show the objects, not what kube-proxy and CoreDNS do with them, which is CP-162.

const (
	// kubeProxyImage is the image of kube-proxy without its tag, which is spec.version.
	kubeProxyImage = "registry.k8s.io/kube-proxy"
	// coreDNSImage is the image and the version of CoreDNS of the table of the add-ons.
	coreDNSImage = "registry.k8s.io/coredns/coredns:v1.14.6"
	// serviceAccountCA and serviceAccountToken are the files in which the kubelet mounts the certificate of the
	// cluster authority and the token of the ServiceAccount of a Pod.
	serviceAccountCA    = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	serviceAccountToken = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	// insideServiceCIDR and insidePodCIDR are addresses inside joiningServiceCIDR and harness.ControlPlanePodCIDR,
	// and outsideRanges is inside neither.
	insideServiceCIDR = "10.112.16.1"
	insidePodCIDR     = "10.244.3.4"
	outsideRanges     = "192.0.2.53"
)

// addonObjects returns an empty object of each add-on object of kube-proxy and CoreDNS, with its namespace and name.
func addonObjects() []client.Object {
	named := func(obj client.Object, namespace, name string) client.Object {
		obj.SetNamespace(namespace)
		obj.SetName(name)
		return obj
	}
	return []client.Object{
		named(&corev1.ServiceAccount{}, "kube-system", "kube-proxy"),
		named(&rbacv1.ClusterRoleBinding{}, "", "kubeadm:node-proxier"),
		named(&corev1.ConfigMap{}, "kube-system", "kube-proxy"),
		named(&appsv1.DaemonSet{}, "kube-system", "kube-proxy"),
		named(&corev1.ServiceAccount{}, "kube-system", "coredns"),
		named(&rbacv1.ClusterRole{}, "", "system:coredns"),
		named(&rbacv1.ClusterRoleBinding{}, "", "system:coredns"),
		named(&corev1.ConfigMap{}, "kube-system", "coredns"),
		named(&appsv1.Deployment{}, "kube-system", "coredns"),
		named(&corev1.Service{}, "kube-system", "kube-dns"),
	}
}

// workloadObjectName returns how harness.WorkloadCall names an object of the workload cluster.
func workloadObjectName(obj client.Object) string {
	gvk, err := apiutil.GVKForObject(obj, clientgoscheme.Scheme)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return harness.WorkloadObjectName(gvk.Kind, obj.GetNamespace(), obj.GetName())
}

// namesOfAddonObjects returns the names of the add-on objects, as harness.WorkloadCall names them.
func namesOfAddonObjects() []string {
	var names []string
	for _, obj := range addonObjects() {
		names = append(names, workloadObjectName(obj))
	}
	return names
}

// existingAddonObjects returns a function that returns the UID of each add-on object that exists, by its name.
func existingAddonObjects(ctx context.Context) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		existing := map[string]types.UID{}
		for _, obj := range addonObjects() {
			if err := getWorkload(ctx, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			existing[workloadObjectName(obj)] = obj.GetUID()
		}
		return existing, nil
	}
}

// deleteAddonObjects deletes every add-on object from the workload cluster, and waits until they are gone.
func deleteAddonObjects(ctx context.Context) {
	EventuallyWithOffset(1, func() (map[string]types.UID, error) {
		for _, obj := range addonObjects() {
			if err := client.IgnoreNotFound(workload().Delete(ctx, obj)); err != nil {
				return nil, err
			}
		}
		return existingAddonObjects(ctx)()
	}, harness.Timeout, harness.Interval).Should(BeEmpty())
}

// waitForAllAddonObjects waits until every add-on object exists, at the latest until deadline.
func waitForAllAddonObjects(ctx context.Context, deadline time.Time) map[string]types.UID {
	var existing map[string]types.UID
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		existing, err = existingAddonObjects(ctx)()
		var missing []string
		for _, name := range namesOfAddonObjects() {
			if _, ok := existing[name]; !ok {
				missing = append(missing, name)
			}
		}
		return missing, err
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing add-on objects")
	return existing
}

// availableWithAddons creates the served control plane "first", makes it Available, and waits until every object
// for joining and every add-on object exists.
func availableWithAddons(ctx context.Context, namespace string) {
	servedControlPlane(ctx, namespace)
	since := makeAvailable(ctx, namespace)
	waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
	waitForAllAddonObjects(ctx, since.Add(writtenWithin))
}

// commandOf returns the command and the arguments of a container.
func commandOf(container *corev1.Container) []string {
	return append(append([]string{}, container.Command...), container.Args...)
}

// flagValue returns the value of a flag --name=value of a command, and whether it is there.
func flagValue(command []string, name string) (string, bool) {
	for _, arg := range command {
		if value, ok := strings.CutPrefix(arg, "--"+name+"="); ok {
			return value, true
		}
	}
	return "", false
}

// configMapMount returns the path at which a container mounts a ConfigMap of the Pod template as a volume.
func configMapMount(template *corev1.PodTemplateSpec, container *corev1.Container, configMap string) string {
	for _, volume := range template.Spec.Volumes {
		if volume.ConfigMap == nil || volume.ConfigMap.Name != configMap {
			continue
		}
		for _, mount := range container.VolumeMounts {
			if mount.Name == volume.Name {
				return mount.MountPath
			}
		}
	}
	Fail(fmt.Sprintf("the container %s does not mount the ConfigMap %s", container.Name, configMap))
	return ""
}

// expectEveryTaintTolerated checks that a Pod template tolerates every taint and selects no node, so that its
// DaemonSet has a Pod on every node.
func expectEveryTaintTolerated(template *corev1.PodTemplateSpec) {
	ExpectWithOffset(1, template.Spec.Tolerations).To(ContainElement(corev1.Toleration{
		Operator: corev1.TolerationOpExists,
	}), "a toleration of every taint")
	ExpectWithOffset(1, template.Spec.NodeSelector).To(BeEmpty())
	ExpectWithOffset(1, template.Spec.Affinity).To(BeNil())
	ExpectWithOffset(1, template.Spec.NodeName).To(BeEmpty())
}

// expectServiceAccountKubeconfig checks a kubeconfig that reaches the endpoint, accepts the certificate of the
// cluster authority that the kubelet mounts for a ServiceAccount, and presents the token of that ServiceAccount.
func expectServiceAccountKubeconfig(document, namespace string) {
	config, err := clientcmd.Load([]byte(document))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	context, ok := config.Contexts[config.CurrentContext]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has its current context")
	cluster, ok := config.Clusters[context.Cluster]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has the cluster of its context")
	ExpectWithOffset(1, cluster.Server).To(Equal("https://" + endpointHostPort(namespace)))
	ExpectWithOffset(1, cluster.CertificateAuthority).To(Equal(serviceAccountCA))
	ExpectWithOffset(1, cluster.CertificateAuthorityData).To(BeEmpty())
	ExpectWithOffset(1, cluster.InsecureSkipTLSVerify).To(BeFalse())
	user, ok := config.AuthInfos[context.AuthInfo]
	ExpectWithOffset(1, ok).To(BeTrue(), "the kubeconfig has the user of its context")
	ExpectWithOffset(1, *user).To(MatchFields(IgnoreExtras, Fields{
		"TokenFile":             Equal(serviceAccountToken),
		"Token":                 BeEmpty(),
		"ClientCertificate":     BeEmpty(),
		"ClientCertificateData": BeEmpty(),
		"ClientKey":             BeEmpty(),
		"ClientKeyData":         BeEmpty(),
		"Username":              BeEmpty(),
		"Password":              BeEmpty(),
		"Exec":                  BeNil(),
	}))
}

// expectClusterRoleBinding checks that a ClusterRoleBinding gives a ClusterRole to exactly one subject.
func expectClusterRoleBinding(ctx context.Context, name, clusterRole string, subject rbacv1.Subject) {
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
	ExpectWithOffset(1, getWorkload(ctx, binding)).To(Succeed())
	ExpectWithOffset(1, binding.RoleRef).To(Equal(rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: clusterRole,
	}), "the role of the ClusterRoleBinding %s", name)
	ExpectWithOffset(1, binding.Subjects).To(ConsistOf(subject), "the subjects of the ClusterRoleBinding %s", name)
}

// serviceAccountSubject is the subject of RBAC for a ServiceAccount of kube-system.
func serviceAccountSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Namespace: "kube-system", Name: name}
}

// expectKubeProxy checks the objects of kube-proxy as CP-160 describes them.
func expectKubeProxy(ctx context.Context, namespace string) {
	ExpectWithOffset(1, getWorkload(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: "kube-system", Name: "kube-proxy",
	}})).To(Succeed())
	expectClusterRoleBinding(ctx, "kubeadm:node-proxier", "system:node-proxier", serviceAccountSubject("kube-proxy"))

	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-proxy"}}
	ExpectWithOffset(1, getWorkload(ctx, ds)).To(Succeed())
	template := &ds.Spec.Template
	ExpectWithOffset(1, template.Spec.HostNetwork).To(BeTrue(), "kube-proxy runs on the network of the node")
	ExpectWithOffset(1, template.Spec.ServiceAccountName).To(Equal("kube-proxy"))
	ExpectWithOffset(1, template.Spec.AutomountServiceAccountToken).NotTo(Equal(ptr.To(false)))
	expectEveryTaintTolerated(template)
	ExpectWithOffset(1, template.Spec.Containers).To(HaveLen(1))
	container := &template.Spec.Containers[0]
	ExpectWithOffset(1, container.Image).To(Equal(kubeProxyImage + ":" + harness.ControlPlaneVersion))

	mount := configMapMount(template, container, "kube-proxy")
	configFile, ok := flagValue(commandOf(container), "config")
	ExpectWithOffset(1, ok).To(BeTrue(), "kube-proxy is given --config")
	ExpectWithOffset(1, configFile).To(HavePrefix(mount+"/"), "kube-proxy reads its configuration from the ConfigMap")

	cm, err := configMap(ctx, "kube-system", "kube-proxy")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	key := strings.TrimPrefix(configFile, mount+"/")
	ExpectWithOffset(1, cm.Data).To(HaveKey(key))
	config := yamlDocument(cm.Data[key])
	ExpectWithOffset(1, config).To(HaveKeyWithValue("apiVersion", "kubeproxy.config.k8s.io/v1alpha1"))
	ExpectWithOffset(1, config).To(HaveKeyWithValue("kind", "KubeProxyConfiguration"))
	ExpectWithOffset(1, config).To(HaveKeyWithValue("mode", "iptables"))
	ExpectWithOffset(1, config).To(HaveKeyWithValue("clusterCIDR", harness.ControlPlanePodCIDR))
	connection, ok := config["clientConnection"].(map[string]any)
	ExpectWithOffset(1, ok).To(BeTrue(), "the configuration has clientConnection")
	kubeconfigFile, ok := connection["kubeconfig"].(string)
	ExpectWithOffset(1, ok).To(BeTrue(), "the configuration names a kubeconfig")
	ExpectWithOffset(1, kubeconfigFile).To(HavePrefix(mount + "/"))
	kubeconfigKey := strings.TrimPrefix(kubeconfigFile, mount+"/")
	ExpectWithOffset(1, cm.Data).To(HaveKey(kubeconfigKey))
	expectServiceAccountKubeconfig(cm.Data[kubeconfigKey], namespace)
}

// corefileDirectives returns the directives of the server block for the root zone on port 53 of a Corefile, each as
// its words, without the blocks of the directives.
func corefileDirectives(corefile string) [][]string {
	var directives [][]string
	depth := 0
	inRoot := false
	for _, line := range strings.Split(corefile, "\n") {
		words := strings.Fields(line)
		if len(words) == 0 || strings.HasPrefix(words[0], "#") {
			continue
		}
		if depth == 0 {
			inRoot = words[0] == ".:53" || words[0] == "."
		} else if depth == 1 && inRoot && words[0] != "}" {
			directive := words
			if directive[len(directive)-1] == "{" {
				directive = directive[:len(directive)-1]
			}
			directives = append(directives, directive)
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	return directives
}

// directive returns the words after the name of the first directive of a name, and whether there is one.
func directive(directives [][]string, name string) ([]string, bool) {
	for _, d := range directives {
		if d[0] == name {
			return d[1:], true
		}
	}
	return nil, false
}

// ruleTuples flattens the rules of RBAC into "<group>/<resource>:<verb>", and fails on a rule that names resources
// or URLs.
func ruleTuples(rules []rbacv1.PolicyRule) []string {
	var tuples []string
	for _, rule := range rules {
		ExpectWithOffset(1, rule.ResourceNames).To(BeEmpty())
		ExpectWithOffset(1, rule.NonResourceURLs).To(BeEmpty())
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				for _, verb := range rule.Verbs {
					tuples = append(tuples, group+"/"+resource+":"+verb)
				}
			}
		}
	}
	return tuples
}

// expectCoreDNS checks the objects of CoreDNS as CP-161 describes them.
func expectCoreDNS(ctx context.Context) {
	ExpectWithOffset(1, getWorkload(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: "kube-system", Name: "coredns",
	}})).To(Succeed())
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "system:coredns"}}
	ExpectWithOffset(1, getWorkload(ctx, role)).To(Succeed())
	ExpectWithOffset(1, role.AggregationRule).To(BeNil())
	var want []string
	for _, resource := range []string{"/services", "/pods", "/namespaces", "discovery.k8s.io/endpointslices"} {
		want = append(want, resource+":list", resource+":watch")
	}
	ExpectWithOffset(1, ruleTuples(role.Rules)).To(ConsistOf(want), "the rules of the ClusterRole system:coredns")
	expectClusterRoleBinding(ctx, "system:coredns", "system:coredns", serviceAccountSubject("coredns"))

	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}}
	ExpectWithOffset(1, getWorkload(ctx, deployment)).To(Succeed())
	ExpectWithOffset(1, deployment.Spec.Replicas).To(Equal(ptr.To(int32(2))))
	template := &deployment.Spec.Template
	ExpectWithOffset(1, template.Spec.ServiceAccountName).To(Equal("coredns"))
	ExpectWithOffset(1, template.Spec.DNSPolicy).To(Equal(corev1.DNSDefault),
		"CoreDNS reads the name servers of its node")
	ExpectWithOffset(1, template.Spec.Containers).To(HaveLen(1))
	container := &template.Spec.Containers[0]
	ExpectWithOffset(1, container.Image).To(Equal(coreDNSImage))
	mount := configMapMount(template, container, "coredns")
	command := commandOf(container)
	conf := ""
	for i, arg := range command {
		if arg == "-conf" && i+1 < len(command) {
			conf = command[i+1]
		}
	}
	ExpectWithOffset(1, conf).To(Equal(mount+"/Corefile"), "CoreDNS reads the Corefile of the ConfigMap coredns")

	cm, err := configMap(ctx, "kube-system", "coredns")
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, cm.Data).To(HaveKey("Corefile"))
	directives := corefileDirectives(cm.Data["Corefile"])
	zones, ok := directive(directives, "kubernetes")
	ExpectWithOffset(1, ok).To(BeTrue(), "the Corefile has the plugin kubernetes")
	ExpectWithOffset(1, zones).To(ConsistOf("cluster.local", "in-addr.arpa", "ip6.arpa"))
	forward, ok := directive(directives, "forward")
	ExpectWithOffset(1, ok).To(BeTrue(), "the Corefile has the plugin forward")
	ExpectWithOffset(1, forward).To(Equal([]string{".", "/etc/resolv.conf"}))

	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns"}}
	ExpectWithOffset(1, getWorkload(ctx, service)).To(Succeed())
	ExpectWithOffset(1, service.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
	ExpectWithOffset(1, service.Spec.ClusterIP).To(Equal(joiningClusterDNS))
	var ports []string
	for _, port := range service.Spec.Ports {
		ports = append(ports, fmt.Sprintf("%s %d/%s", port.Name, port.Port, port.Protocol))
	}
	ExpectWithOffset(1, ports).To(ConsistOf("dns 53/UDP", "dns-tcp 53/TCP", "metrics 9153/TCP"))
	ExpectWithOffset(1, service.Spec.Selector).NotTo(BeEmpty())
	for key, value := range service.Spec.Selector {
		ExpectWithOffset(1, template.Labels).To(HaveKeyWithValue(key, value),
			"the Service kube-dns selects the Pods of coredns")
	}
	selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, selector.Matches(labels.Set(template.Labels))).To(BeTrue())
}

// addonObjectsAsSpecified returns a function that checks every add-on object, and returns the first difference from
// the specification, for Eventually to retry.
func addonObjectsAsSpecified(ctx context.Context, namespace string) func() error {
	return func() error {
		return InterceptGomegaFailure(func() {
			expectKubeProxy(ctx, namespace)
			expectCoreDNS(ctx)
		})
	}
}

var _ = Describe("kube-proxy and cluster DNS in the workload cluster of a control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		deleteObjectsForJoining(ctx)
		deleteAddonObjects(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	Context("once the control plane is Available", func() {
		BeforeEach(func() {
			availableWithAddons(ctx, namespace)
		})

		It("[CP-160] has the DaemonSet kube-proxy, which runs kube-proxy of spec.version on every node, on the "+
			"network of the node, in the mode iptables, with the endpoint and the token of its ServiceAccount", func() {
			Eventually(addonObjectsAsSpecified(ctx, namespace), harness.Timeout, harness.Interval).Should(Succeed())
			expectKubeProxy(ctx, namespace)
		})

		It("[CP-161] has the Deployment coredns with two replicas, the Service kube-dns at the DNS address, the "+
			"Corefile, and the ClusterRole system:coredns", func() {
			Eventually(addonObjectsAsSpecified(ctx, namespace), harness.Timeout, harness.Interval).Should(Succeed())
			expectCoreDNS(ctx)
		})

		It("[CP-190] writes an add-on object again within one minute after it is deleted or a field of the add-ons "+
			"is changed, and leaves the other fields of the objects as they are", func() {
			before, err := existingAddonObjects(ctx)()
			Expect(err).NotTo(HaveOccurred())

			By("deleting add-on objects")
			deleted := []client.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kubeadm:node-proxier"}},
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-proxy"}},
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}},
				&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns"}},
			}
			for _, obj := range deleted {
				Expect(workload().Delete(ctx, obj)).To(Succeed())
			}
			deadline := time.Now().Add(writtenWithin)
			after := waitForAllAddonObjects(ctx, deadline)
			for _, obj := range deleted {
				name := workloadObjectName(obj)
				Expect(after[name]).NotTo(Equal(before[name]), "%s was written again", name)
			}
			Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())

			By("changing fields of the add-ons, and adding keys, labels, and annotations")
			ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-proxy"}}
			Expect(getWorkload(ctx, ds)).To(Succeed())
			ds.Spec.Template.Spec.Containers[0].Image = kubeProxyImage + ":v1.0.0"
			ds.Labels = map[string]string{"example.com/added": "label"}
			Expect(workload().Update(ctx, ds)).To(Succeed())

			corefile, err := configMap(ctx, "kube-system", "coredns")
			Expect(err).NotTo(HaveOccurred())
			corefile.Data["Corefile"] = ".:53 {\n    forward . 192.0.2.1\n}\n"
			corefile.Data["other"] = "kept"
			Expect(workload().Update(ctx, corefile)).To(Succeed())

			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}}
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			deployment.Spec.Replicas = ptr.To(int32(3))
			deployment.Annotations = map[string]string{"example.com/added": "annotation"}
			Expect(workload().Update(ctx, deployment)).To(Succeed())

			service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns"}}
			Expect(getWorkload(ctx, service)).To(Succeed())
			service.Spec.Ports = service.Spec.Ports[:1]
			Expect(workload().Update(ctx, service)).To(Succeed())

			role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "system:coredns"}}
			Expect(getWorkload(ctx, role)).To(Succeed())
			role.Rules = append(role.Rules, rbacv1.PolicyRule{
				Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"secrets"},
			})
			Expect(workload().Update(ctx, role)).To(Succeed())

			deadline = time.Now().Add(writtenWithin)
			Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())

			By("keeping what others added")
			waitForPass(namespace)
			Expect(addonObjectsAsSpecified(ctx, namespace)()).To(Succeed())
			Expect(getWorkload(ctx, ds)).To(Succeed())
			Expect(ds.Labels).To(HaveKeyWithValue("example.com/added", "label"))
			corefile, err = configMap(ctx, "kube-system", "coredns")
			Expect(err).NotTo(HaveOccurred())
			Expect(corefile.Data).To(HaveKeyWithValue("other", "kept"))
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			Expect(deployment.Annotations).To(HaveKeyWithValue("example.com/added", "annotation"))
		})

		It("[CP-190] writes the new form of an add-on object that an earlier release wrote, within one minute "+
			"after it starts", func() {
			By("stopping the operator, and writing an add-on object as an earlier release would have")
			harness.StopManager()
			stopped := true
			DeferCleanup(func() {
				if stopped {
					harness.StartManager()
				}
			})
			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}}
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			earlier, err := appsv1ac.ExtractDeployment(deployment, joiningFieldManager)
			Expect(err).NotTo(HaveOccurred())
			earlier.Spec.Template.Spec.Containers[0].WithImage("registry.k8s.io/coredns/coredns:v1.0.0")
			earlier.WithAnnotations(map[string]string{"example.com/earlier-release": "removed"})
			Expect(workload().Apply(ctx, earlier, client.FieldOwner(joiningFieldManager),
				client.ForceOwnership)).To(Succeed())
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			Expect(deployment.Spec.Template.Spec.Containers[0].Image).To(Equal("registry.k8s.io/coredns/coredns:v1.0.0"))

			By("starting the operator")
			harness.StartManager()
			stopped = false
			deadline := time.Now().Add(writtenWithin)
			Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())
			Eventually(func() (map[string]string, error) {
				err := getWorkload(ctx, deployment)
				return deployment.Annotations, err
			}, time.Until(deadline), harness.Interval).ShouldNot(HaveKey("example.com/earlier-release"))
		})

		It("[CP-192] does not ask the workload cluster while the ControlPlane object is deleted, and leaves the "+
			"add-on objects in it", func() {
			before, err := existingAddonObjects(ctx)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before).To(HaveLen(len(addonObjects())))

			By("holding the ControlPlane object, and failing every call to the workload cluster")
			setFinalizer(ctx, firstControlPlane(namespace), true)
			DeferCleanup(func() {
				cp := firstControlPlane(namespace)
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), cp); err == nil {
					setFinalizer(ctx, cp, false)
				}
			})
			harness.WorkloadClusters.Fail(errWorkloadCluster)

			By("deleting the ControlPlane object")
			deleteControlPlane(ctx, namespace)
			Eventually(availableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
				Should(haveFalse(kubernetesimalv1alpha1.ControlPlaneReasonDeleting))
			setFinalizer(ctx, firstControlPlane(namespace), false)
			Eventually(stateOf(ctx, firstControlPlane(namespace)), harness.Timeout, harness.Interval).
				Should(Equal(absent))

			By("finding the add-on objects as they were")
			harness.WorkloadClusters.Fail(nil)
			Expect(existingAddonObjects(ctx)()).To(Equal(before))
		})
	})

	It("[CP-190] writes no add-on object while the control plane is not Available, and writes them within one "+
		"minute after it becomes Available for the first time", func() {
		servedControlPlane(ctx, namespace)
		server := serverOf(namespace)

		By("not answering as the API server")
		waitForCalls(harness.APIServerMethodReady, server, 1)
		Consistently(existingAddonObjects(ctx), passInterval, harness.Interval).Should(BeEmpty())

		By("answering")
		since := makeAvailable(ctx, namespace)
		waitForAllAddonObjects(ctx, since.Add(writtenWithin))
		Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(since.Add(writtenWithin)), harness.Interval).
			Should(Succeed())
	})

	It("[CP-190] takes over an add-on object that exists before it writes it: overwrites its fields of the add-ons, "+
		"and leaves its other fields", func() {
		By("creating add-on objects before the control plane is Available")
		corefile := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "coredns",
				Labels: map[string]string{"example.com/created": "first"},
			},
			Data: map[string]string{"Corefile": ".:53 {\n    whoami\n}\n", "other": "kept"},
		}
		Expect(workload().Create(ctx, corefile)).To(Succeed())
		dnsLabels := map[string]string{"k8s-app": "kube-dns"}
		deployment := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "coredns",
				Annotations: map[string]string{"example.com/created": "first"},
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: ptr.To(int32(1)),
				Selector: &metav1.LabelSelector{MatchLabels: dnsLabels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: dnsLabels},
					Spec: corev1.PodSpec{Containers: []corev1.Container{{
						Name: "coredns", Image: "registry.k8s.io/coredns/coredns:v1.0.0",
					}}},
				},
			},
		}
		Expect(workload().Create(ctx, deployment)).To(Succeed())
		// The selector of a DaemonSet cannot be changed, so the operator has to write this one again as a new object.
		otherLabels := map[string]string{"app": "someone-else"}
		ds := &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kube-proxy",
				Labels: map[string]string{"example.com/created": "first"},
			},
			Spec: appsv1.DaemonSetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: otherLabels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: otherLabels},
					Spec: corev1.PodSpec{Containers: []corev1.Container{{
						Name: "kube-proxy", Image: kubeProxyImage + ":v1.0.0",
					}}},
				},
			},
		}
		Expect(workload().Create(ctx, ds)).To(Succeed())
		// The role of a binding cannot be changed either.
		binding := &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Name: "kubeadm:node-proxier", Annotations: map[string]string{"example.com/created": "first"},
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{groupSubject("system:authenticated")},
		}
		Expect(workload().Create(ctx, binding)).To(Succeed())
		service := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "kube-dns",
				Labels: map[string]string{"example.com/created": "first"},
			},
			Spec: corev1.ServiceSpec{
				ClusterIP: joiningClusterDNS,
				Ports: []corev1.ServicePort{{
					Name: "domain", Port: 53, Protocol: corev1.ProtocolUDP, TargetPort: intstr.FromInt32(5353),
				}},
				Selector:  map[string]string{"app": "someone-else"},
			},
		}
		Expect(workload().Create(ctx, service)).To(Succeed())

		By("making the control plane Available")
		servedControlPlane(ctx, namespace)
		since := makeAvailable(ctx, namespace)
		Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(since.Add(writtenWithin)), harness.Interval).
			Should(Succeed())

		By("keeping the other fields")
		waitForPass(namespace)
		Expect(addonObjectsAsSpecified(ctx, namespace)()).To(Succeed())
		Expect(getWorkload(ctx, corefile)).To(Succeed())
		Expect(corefile.Data).To(HaveKeyWithValue("other", "kept"))
		Expect(corefile.Labels).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, deployment)).To(Succeed())
		Expect(deployment.Annotations).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, ds)).To(Succeed())
		Expect(ds.Labels).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, binding)).To(Succeed())
		Expect(binding.Annotations).To(HaveKeyWithValue("example.com/created", "first"))
		Expect(getWorkload(ctx, service)).To(Succeed())
		Expect(service.Labels).To(HaveKeyWithValue("example.com/created", "first"))
	})

	It("[CP-163] [CP-180] writes no add-on object while spec.serviceCIDR or spec.podCIDR contains a management "+
		"address, says which, writes the objects for joining, and writes the add-on objects within one minute "+
		"after no management address is contained any more", func() {
		By("creating an add-on object before the control plane is Available")
		corefile := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"},
			Data:       map[string]string{"Corefile": ".:53 {\n    whoami\n}\n"},
		}
		Expect(workload().Create(ctx, corefile)).To(Succeed())
		resourceVersion := corefile.ResourceVersion

		By("seeing a management address inside spec.serviceCIDR")
		harness.ManagementAddresses.Set(outsideRanges, insideServiceCIDR)
		servedControlPlane(ctx, namespace)
		since := makeAvailable(ctx, namespace)
		waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
		Eventually(addonsReadyOf(ctx, namespace), writtenWithin, harness.Interval).Should(
			haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap,
				And(ContainSubstring(insideServiceCIDR), ContainSubstring("spec.serviceCIDR"))))
		waitForPass(namespace)
		Consistently(existingAddonObjects(ctx), passInterval, harness.Interval).Should(
			Equal(map[string]types.UID{"ConfigMap kube-system/coredns": corefile.UID}))
		Expect(getWorkload(ctx, corefile)).To(Succeed())
		Expect(corefile.ResourceVersion).To(Equal(resourceVersion), "the add-on object was left as it was")

		By("seeing a management address inside spec.podCIDR")
		harness.ManagementAddresses.Set(insidePodCIDR, outsideRanges)
		Eventually(addonsReadyOf(ctx, namespace), writtenWithin, harness.Interval).Should(
			haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap,
				And(ContainSubstring(insidePodCIDR), ContainSubstring("spec.podCIDR"))))
		waitForPass(namespace)
		Expect(existingAddonObjects(ctx)()).To(HaveLen(1))
		Expect(getWorkload(ctx, corefile)).To(Succeed())
		Expect(corefile.ResourceVersion).To(Equal(resourceVersion), "the add-on object was left as it was")

		By("seeing no management address inside the ranges any more")
		harness.ManagementAddresses.Set(outsideRanges)
		deadline := time.Now().Add(writtenWithin)
		waitForAllAddonObjects(ctx, deadline)
		Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(deadline), harness.Interval).Should(Succeed())
		Eventually(addonsReadyOf(ctx, namespace), writtenWithin, harness.Interval).Should(
			haveAddonsReady(metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNoNodes, Not(BeEmpty())))
	})
})
