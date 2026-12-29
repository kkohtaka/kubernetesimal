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
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the tunnel, as far as envtest can show
// them: the Secret of CP-170, what the API server and its konnectivity server get to run (CP-171, CP-172), the objects
// of the tunnel in the workload cluster (CP-172, CP-173, CP-190, CP-192), and the condition TunnelReady (CP-180 to
// CP-182). CP-170 is also claimed by the tests of CP-018, CP-019, CP-020, CP-090, CP-091, and CP-100 to CP-104, which
// cover its Secret as they cover the Secrets of CP-010 to CP-017.
//
// envtest runs no Pods, so the tests read what the operator gives the API server and the agents to run. The
// workload cluster is the second API server of harness.WorkloadClusters, as in the tests of the objects for joining.
// No controller runs there, so the tests play the nodes, the DaemonSet controller, and the kubelets: they create Node
// objects and Pods of the DaemonSet, and write their status. That a konnectivity server accepts an agent and that the
// API server reaches the workload cluster through it is claimed by the end-to-end test.

const (
	// konnectivityServerImage, konnectivityAgentImage are the images of the table of the add-ons of the
	// specification.
	konnectivityServerImage = "registry.k8s.io/kas-network-proxy/proxy-server:v0.37.3"
	konnectivityAgentImage  = "registry.k8s.io/kas-network-proxy/proxy-agent:v0.37.3"
	// konnectivityAudience is the audience of the tokens of the agents.
	konnectivityAudience = "system:konnectivity-server"
	// konnectivityServerUser is the user of the certificate of CP-170.
	konnectivityServerUser = "system:konnectivity-server"
	// konnectivityServerSuffix is the suffix of the name of the Secret of CP-170.
	konnectivityServerSuffix = "-konnectivity-server"
	// agentName is the name of the DaemonSet and of the ServiceAccount of the agents.
	agentName = "konnectivity-agent"
	// konnectivityPort is the port at which the konnectivity servers accept agents.
	konnectivityPort = 8132
	// tunnelReady is the type of the condition of CP-180 about the tunnel.
	tunnelReady = "TunnelReady"
	// serviceAccountDir is where the kubelet mounts the token and the ca.crt of the ServiceAccount of a Pod.
	serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"
	// conditionsWithin is the bound of CP-182.
	conditionsWithin = time.Minute
	// insideServiceCIDR and insidePodCIDR are addresses inside joiningServiceCIDR and harness.ControlPlanePodCIDR,
	// and outsideRanges is inside neither.
	insideServiceCIDR = "10.112.16.1"
	insidePodCIDR     = "10.244.3.4"
	outsideRanges     = "192.0.2.53"
	// observeWithin is the bound of CP-065, within which the status shows that the API server stops answering.
	observeWithin = 30 * time.Second
)

// namesOfTunnelObjects returns the names of all objects of the tunnel, as harness.WorkloadCall names them.
func namesOfTunnelObjects() []string {
	var names []string
	for _, obj := range harness.TunnelObjects() {
		names = append(names, harness.WorkloadObjectNameOf(obj))
	}
	return names
}

// existingTunnelObjects returns a function that returns the UID of each object of the tunnel that exists, by its name.
func existingTunnelObjects(ctx context.Context) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		existing := map[string]types.UID{}
		for _, obj := range harness.TunnelObjects() {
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

// deleteTunnelObjects deletes every object of the tunnel from the workload cluster, and waits until they are gone.
func deleteTunnelObjects(ctx context.Context) {
	EventuallyWithOffset(1, func() (map[string]types.UID, error) {
		for _, obj := range harness.TunnelObjects() {
			if err := client.IgnoreNotFound(workload().Delete(ctx, obj)); err != nil {
				return nil, err
			}
		}
		return existingTunnelObjects(ctx)()
	}, harness.Timeout, harness.Interval).Should(BeEmpty())
}

// waitForAllTunnelObjects waits until every object of the tunnel exists, at the latest until deadline.
func waitForAllTunnelObjects(ctx context.Context, deadline time.Time) map[string]types.UID {
	var existing map[string]types.UID
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		existing, err = existingTunnelObjects(ctx)()
		var missing []string
		for _, name := range namesOfTunnelObjects() {
			if _, ok := existing[name]; !ok {
				missing = append(missing, name)
			}
		}
		return missing, err
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing objects of the tunnel")
	return existing
}

// deleteNodesAndPods deletes every Node and every Pod of kube-system of the workload cluster, which the tests of the
// condition create, and waits until they are gone.
func deleteNodesAndPods(ctx context.Context) {
	EventuallyWithOffset(1, func() (int, error) {
		if err := workload().DeleteAllOf(ctx, &corev1.Node{}); err != nil {
			return 0, err
		}
		if err := workload().DeleteAllOf(ctx, &corev1.Pod{}, client.InNamespace("kube-system"),
			client.GracePeriodSeconds(0)); err != nil {
			return 0, err
		}
		var nodes corev1.NodeList
		if err := workload().List(ctx, &nodes); err != nil {
			return 0, err
		}
		var pods corev1.PodList
		if err := workload().List(ctx, &pods, client.InNamespace("kube-system")); err != nil {
			return 0, err
		}
		return len(nodes.Items) + len(pods.Items), nil
	}, harness.Timeout, harness.Interval).Should(BeZero())
}

// agentDaemonSet reads the DaemonSet of the agents.
func agentDaemonSet(ctx context.Context) *appsv1.DaemonSet {
	daemonSet := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName}}
	ExpectWithOffset(1, getWorkload(ctx, daemonSet)).To(Succeed())
	return daemonSet
}

// sidecar returns the container of the konnectivity server of the Pod template of the API server.
func sidecar(template *corev1.PodTemplateSpec) *corev1.Container {
	for i := range template.Spec.Containers {
		if template.Spec.Containers[i].Image == konnectivityServerImage {
			return &template.Spec.Containers[i]
		}
	}
	Fail("the Pod template of the API server has no container of the image " + konnectivityServerImage)
	return nil
}

// volumeOf returns the volume of a Pod template that is mounted where a file of a container is, and the mount.
func volumeOf(template *corev1.PodTemplateSpec, container *corev1.Container, file string) (*corev1.Volume,
	*corev1.VolumeMount) {
	for i := range container.VolumeMounts {
		mount := &container.VolumeMounts[i]
		if mount.SubPath != "" || path.Dir(file) != path.Clean(mount.MountPath) {
			continue
		}
		for j := range template.Spec.Volumes {
			if template.Spec.Volumes[j].Name == mount.Name {
				return &template.Spec.Volumes[j], mount
			}
		}
	}
	Fail(fmt.Sprintf("no volume of the container %s is mounted where the file %s is", container.Name, file))
	return nil, nil
}

// expectLeaseRole checks that the Role of a name in kube-system allows verbs on Leases and nothing else, and that its
// RoleBinding of the same name gives it to exactly one subject.
func expectLeaseRole(ctx context.Context, name string, verbs []string, subject rbacv1.Subject) {
	expectRoleAndBinding(ctx, "kube-system", name, []rbacv1.PolicyRule{{
		Verbs: verbs, APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"},
	}}, subject)
}

// tunnelReadyOf returns a function that reads the condition TunnelReady of the control plane "first", or nil while
// it has none.
func tunnelReadyOf(ctx context.Context, namespace string) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		cp, err := controlPlaneOf(ctx, namespace, "first")()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(cp.Status.Conditions, tunnelReady), nil
	}
}

// haveCondition matches a condition with a status, a reason, and a message.
func haveCondition(status metav1.ConditionStatus, reason string, message OmegaMatcher) OmegaMatcher {
	return And(Not(BeNil()), HaveField("Status", status), HaveField("Reason", reason), HaveField("Message", message))
}

// createNode creates a Node of the workload cluster.
func createNode(ctx context.Context, name string) {
	ExpectWithOffset(1, workload().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}})).To(Succeed())
}

// createAgentPod creates a Pod of the DaemonSet of the agents on a node, as the DaemonSet controller does, and writes
// its status as the kubelet does. A nil state leaves the Pod without the status of its container.
func createAgentPod(ctx context.Context, node string, ready bool, state *corev1.ContainerState) {
	daemonSet := agentDaemonSet(ctx)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "kube-system",
			Name:      agentName + "-" + node,
			Labels:    daemonSet.Spec.Template.Labels,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "DaemonSet", Name: daemonSet.Name, UID: daemonSet.UID,
				Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
			}},
		},
		Spec: corev1.PodSpec{
			NodeName:                     node,
			AutomountServiceAccountToken: ptr.To(false),
			Containers:                   []corev1.Container{{Name: "konnectivity-agent", Image: konnectivityAgentImage}},
		},
	}
	ExpectWithOffset(1, workload().Create(ctx, pod)).To(Succeed())
	setAgentPodStatus(ctx, node, ready, state)
}

// setAgentPodStatus writes the status of the Pod of the agents on a node.
func setAgentPodStatus(ctx context.Context, node string, ready bool, state *corev1.ContainerState) {
	EventuallyWithOffset(1, func() error {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName + "-" + node}}
		if err := getWorkload(ctx, pod); err != nil {
			return err
		}
		readiness := corev1.ConditionFalse
		if ready {
			readiness = corev1.ConditionTrue
		}
		pod.Status = corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: readiness}},
		}
		if state != nil {
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name: "konnectivity-agent", Image: konnectivityAgentImage, Ready: ready, State: *state,
			}}
		}
		return workload().Status().Update(ctx, pod)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

var _ = Describe("The tunnel of a control plane", func() {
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

	Context("in the management cluster", func() {
		var (
			apiServer *corev1.PodTemplateSpec
			server    *corev1.Container
		)

		BeforeEach(func() {
			e := readyEtcd(ctx, namespace)
			harness.NewControlPlane(ctx, namespace, "first", e.Name, "10.96.0.0/16")
			apiServer = &apiServerDeployment(ctx, namespace).Spec.Template
			server = sidecar(apiServer)
		})

		It("[CP-171] runs a konnectivity server of the version of the table next to each replica of the API server, "+
			"sends every connection into the workload cluster to it and none to the etcd cluster, accepts agents on "+
			"port 8132 with the certificate of CP-013, and does not make the readiness of the replica depend on it",
			func() {
				By("reading the konnectivity server")
				Expect(server.Name).NotTo(Equal("kube-apiserver"))
				flags := flagsOf(server)
				Expect(flags).To(HaveKeyWithValue("mode", "grpc"))
				Expect(flags).To(HaveKeyWithValue("agent-port", fmt.Sprint(konnectivityPort)))
				Expect(flags).To(HaveKeyWithValue("server-port", "0"))
				Expect(server.Ports).To(ContainElement(And(
					HaveField("ContainerPort", int32(konnectivityPort)),
					HaveField("Protocol", Or(BeEmpty(), Equal(corev1.ProtocolTCP))),
				)))
				Expect(fileSource(apiServer, server, flags["cluster-cert"])).
					To(Equal(projectedKey{Secret: "first-apiserver-tls", Key: corev1.TLSCertKey}))
				Expect(fileSource(apiServer, server, flags["cluster-key"])).
					To(Equal(projectedKey{Secret: "first-apiserver-tls", Key: corev1.TLSPrivateKeyKey}))
				Expect(flags).NotTo(HaveKey("cluster-ca-cert"), "agents are authenticated by their tokens")
				Expect(server.ReadinessProbe).To(BeNil(), "the readiness of a replica is the API server's")
				Expect(apiServer.Spec.InitContainers).To(BeEmpty())

				By("reading the socket that the API server and the konnectivity server share")
				socket := flags["uds-name"]
				Expect(socket).To(HavePrefix("/"))
				serverVolume, _ := volumeOf(apiServer, server, socket)
				Expect(serverVolume.EmptyDir).NotTo(BeNil(), "the socket is not in an emptyDir")
				kubeAPIServer := apiServerContainer(apiServer)
				apiServerVolume, _ := volumeOf(apiServer, kubeAPIServer, socket)
				Expect(apiServerVolume.Name).To(Equal(serverVolume.Name))

				By("reading the egress configuration of the API server")
				apiServerFlags := flagsOf(kubeAPIServer)
				Expect(apiServerFlags).To(HaveKey("egress-selector-config-file"))
				source := fileSource(apiServer, kubeAPIServer, apiServerFlags["egress-selector-config-file"])
				configuration := yamlDocument(string(harness.WaitForSecret(ctx, namespace, source.Secret).
					Data[source.Key]))
				Expect(configuration).To(HaveKeyWithValue("apiVersion", "apiserver.k8s.io/v1beta1"))
				Expect(configuration).To(HaveKeyWithValue("kind", "EgressSelectorConfiguration"))
				selections := map[string]any{}
				Expect(configuration["egressSelections"]).To(BeAssignableToTypeOf([]any{}))
				for _, s := range configuration["egressSelections"].([]any) {
					selection := s.(map[string]any)
					selections[selection["name"].(string)] = selection["connection"]
				}
				Expect(selections).To(HaveKeyWithValue("cluster", map[string]any{
					"proxyProtocol": "GRPC",
					"transport":     map[string]any{"uds": map[string]any{"udsName": socket}},
				}), "the connections into the workload cluster go to the konnectivity server")
				for name, connection := range selections {
					if name != "cluster" {
						Expect(connection).To(HaveKeyWithValue("proxyProtocol", "Direct"),
							"the egress selection %s does not go through the tunnel", name)
					}
				}
			})

		It("[CP-176] runs the API server so that it connects to an endpoint of the Service of a webhook or an "+
			"aggregated API server, not to the address of the Service", func() {
			Expect(flagsOf(apiServerContainer(apiServer))).To(HaveKeyWithValue("enable-aggregator-routing", "true"))
		})

		It("[CP-172] lets the konnectivity server accept only tokens of the ServiceAccount konnectivity-agent of "+
			"kube-system with the audience system:konnectivity-server, which it checks with the identity of CP-170",
			func() {
				flags := flagsOf(server)
				Expect(flags).To(HaveKeyWithValue("agent-namespace", "kube-system"))
				Expect(flags).To(HaveKeyWithValue("agent-service-account", agentName))
				Expect(flags).To(HaveKeyWithValue("authentication-audience", konnectivityAudience))
				Expect(fileSource(apiServer, server, flags["kubeconfig"])).
					To(Equal(projectedKey{Secret: "first" + konnectivityServerSuffix, Key: "value"}))
			})
	})

	Context("in the workload cluster", func() {
		BeforeEach(func() {
			deleteObjectsForJoining(ctx)
			deleteTunnelObjects(ctx)
			deleteNodesAndPods(ctx)
			DeferCleanup(deleteNodesAndPods, ctx)
		})

		Context("once the control plane is Available", func() {
			BeforeEach(func() {
				servedControlPlane(ctx, namespace)
				since := makeAvailable(ctx, namespace)
				waitForAllTunnelObjects(ctx, since.Add(writtenWithin))
			})

			It("[CP-172] gives the user system:konnectivity-server the reviews of system:auth-delegator and the "+
				"Leases of kube-system, and nothing else", func() {
				binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
					Name: "kubernetesimal:konnectivity-server",
				}}
				Expect(getWorkload(ctx, binding)).To(Succeed())
				Expect(binding.RoleRef).To(Equal(rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "system:auth-delegator",
				}))
				Expect(binding.Subjects).To(ConsistOf(userSubject(konnectivityServerUser)))
				expectLeaseRole(ctx, "kubernetesimal:konnectivity-server",
					[]string{"get", "list", "watch", "create", "update", "delete"}, userSubject(konnectivityServerUser))
			})

			// That the Pod of an agent is ready while the agent is connected, and not while the servers are gone, is
			// shown with nodes, by the end-to-end test of node pools (#529), as the plan says of CP-173.
			It("[CP-173] has the DaemonSet konnectivity-agent, which runs the agent of the version of the table on "+
				"every node, on the network and with the name servers of the node, with a token of its "+
				"ServiceAccount for the konnectivity servers, connected to the endpoint host on port 8132 with the "+
				"cluster authority, serving the address of its node that the kubelet reports in status.hostIP, with "+
				"a readiness probe on /readyz of the agent, and the Role on Leases", func() {
				daemonSet := agentDaemonSet(ctx)
				template := &daemonSet.Spec.Template
				spec := &template.Spec

				By("reading where the Pods run")
				Expect(spec.Tolerations).To(ContainElement(corev1.Toleration{Operator: corev1.TolerationOpExists}),
					"the DaemonSet tolerates every taint")
				Expect(spec.NodeSelector).To(BeEmpty())
				Expect(spec.Affinity).To(BeNil())
				Expect(spec.HostNetwork).To(BeTrue())
				Expect(spec.DNSPolicy).To(Equal(corev1.DNSDefault), "the agent uses the name servers of the node")
				Expect(spec.ServiceAccountName).To(Equal(agentName))
				Expect(ptr.Deref(spec.AutomountServiceAccountToken, true)).To(BeTrue(),
					"the kubelet mounts the token and the ca.crt of the ServiceAccount")
				Expect(spec.Containers).To(HaveLen(1))
				agent := &spec.Containers[0]
				Expect(agent.Image).To(Equal(konnectivityAgentImage))

				By("reading how the agent reaches the konnectivity servers")
				flags := flagsOf(agent)
				Expect(flags).To(HaveKeyWithValue("proxy-server-host", "first-apiserver."+namespace+".svc"))
				Expect(flags).To(HaveKeyWithValue("proxy-server-port", fmt.Sprint(konnectivityPort)))
				// The ca.crt of the ServiceAccount is the certificate of the cluster authority (CP-040).
				Expect(flags).To(HaveKeyWithValue("ca-cert", serviceAccountDir+"/ca.crt"))

				By("reading the token that the agent presents")
				tokenVolume, _ := volumeOf(template, agent, flags["service-account-token-path"])
				Expect(tokenVolume.Projected).NotTo(BeNil())
				Expect(tokenVolume.Projected.Sources).To(ConsistOf(HaveField("ServiceAccountToken", And(
					Not(BeNil()),
					HaveField("Audience", konnectivityAudience),
					HaveField("Path", path.Base(flags["service-account-token-path"])),
				))))

				By("reading the address that the agent serves")
				Expect(flags).To(HaveKeyWithValue("agent-identifiers", "ipv4=$(HOST_IP)"))
				Expect(agent.Env).To(ContainElement(corev1.EnvVar{
					Name: "HOST_IP",
					ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{
						APIVersion: "v1", FieldPath: "status.hostIP",
					}},
				}))

				By("reading the readiness of the Pod")
				Expect(agent.ReadinessProbe).NotTo(BeNil())
				Expect(agent.ReadinessProbe.HTTPGet).NotTo(BeNil())
				Expect(agent.ReadinessProbe.HTTPGet.Path).To(Equal("/readyz"))
				Expect(flags).To(HaveKeyWithValue("health-server-port",
					agent.ReadinessProbe.HTTPGet.Port.String()))

				By("reading the Leases that the agent counts the servers by, through the endpoint")
				Expect(flags).To(HaveKey("count-server-leases"))
				Expect(flags).To(HaveKeyWithValue("lease-namespace", "kube-system"))
				kubeconfigVolume, mount := volumeOf(template, agent, flags["kubeconfig"])
				Expect(kubeconfigVolume.ConfigMap).NotTo(BeNil())
				Expect(mount.ReadOnly).To(BeTrue())
				cm, err := configMap(ctx, "kube-system", kubeconfigVolume.ConfigMap.Name)
				Expect(err).NotTo(HaveOccurred())
				config, err := clientcmd.Load([]byte(cm.Data[path.Base(flags["kubeconfig"])]))
				Expect(err).NotTo(HaveOccurred())
				current := config.Contexts[config.CurrentContext]
				Expect(current).NotTo(BeNil())
				Expect(config.Clusters[current.Cluster]).To(And(Not(BeNil()),
					HaveField("Server", "https://"+endpointHostPort(namespace)),
					HaveField("CertificateAuthority", serviceAccountDir+"/ca.crt")))
				Expect(config.AuthInfos[current.AuthInfo]).To(And(Not(BeNil()),
					HaveField("TokenFile", serviceAccountDir+"/token")))
				expectLeaseRole(ctx, "kubernetesimal:konnectivity-agent", []string{"get", "list", "watch"},
					rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: agentName, Namespace: "kube-system"})
				sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName}}
				Expect(getWorkload(ctx, sa)).To(Succeed())
			})

			It("[CP-180] [CP-181] has the condition TunnelReady with the reason of the first case of the table "+
				"that applies, and a message that names the nodes without a ready Pod of the agents and why",
				func() {
					By("having no node")
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionFalse, "NoNodes", Not(BeEmpty())))

					By("having nodes without a Pod of the DaemonSet")
					createNode(ctx, "node-a")
					createNode(ctx, "node-b")
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", And(
							ContainSubstring("node-a"), ContainSubstring("node-b"),
							ContainSubstring("no Pod of the DaemonSet"))))

					By("having a Pod that waits and a Pod that ended")
					createAgentPod(ctx, "node-a", false, &corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"},
					})
					createAgentPod(ctx, "node-b", false, &corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1},
					})
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", And(
							MatchRegexp(`node-a[^;]*ErrImagePull`), MatchRegexp(`node-b[^;]*Error`),
							Not(ContainSubstring("no Pod of the DaemonSet")))))

					By("having a Pod whose container runs, but which is not ready")
					setAgentPodStatus(ctx, "node-a", true, &corev1.ContainerState{
						Running: &corev1.ContainerStateRunning{},
					})
					setAgentPodStatus(ctx, "node-b", false, &corev1.ContainerState{
						Running: &corev1.ContainerStateRunning{},
					})
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", And(
							MatchRegexp(`node-b[^;]*runs[^;]*not ready`), Not(ContainSubstring("node-a")))))

					By("having a ready Pod on every node")
					setAgentPodStatus(ctx, "node-b", true, &corev1.ContainerState{
						Running: &corev1.ContainerStateRunning{},
					})
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionTrue, "AgentsReady", Not(BeEmpty())))

					By("having more than ten nodes without a ready Pod")
					var created []string
					for i := range 12 {
						name := fmt.Sprintf("node-%02d", i)
						createNode(ctx, name)
						created = append(created, name)
					}
					// A pass may have seen only some of the nodes, so the test waits for the message to name ten of
					// them.
					namedNodes := func(message string) int {
						named := 0
						for _, name := range created {
							if strings.Contains(message, name) {
								named++
							}
						}
						return named
					}
					Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
						Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady",
							WithTransform(namedNodes, Equal(10))))
					By("not naming more than ten in a later pass, which saw every node")
					// A pass reads the nodes after it writes to the workload cluster, and writes the status last. The
					// pass that the first waitForPass sees reads the nodes after all of them exist, and once the next
					// pass has written too, the first one has written its status.
					waitForPass(namespace)
					waitForPass(namespace)
					condition, err := tunnelReadyOf(ctx, namespace)()
					Expect(err).NotTo(HaveOccurred())
					Expect(condition).To(haveCondition(metav1.ConditionFalse, "AgentsNotReady",
						WithTransform(namedNodes, Equal(10))), "the message names ten nodes")

					By("checking the condition as CP-064 says, once every condition has observed the generation")
					var cp *kubernetesimalv1alpha1.ControlPlane
					Eventually(func(g Gomega) {
						var err error
						cp, err = controlPlaneOf(ctx, namespace, "first")()
						g.Expect(err).NotTo(HaveOccurred())
						g.Expect(harness.GenerationObserved(cp.Generation, cp.Status.Conditions)).To(Succeed())
					}, conditionsWithin, harness.Interval).Should(Succeed())
					Expect(expectWellFormedConditions(cp)).To(HaveKey(tunnelReady))
				})

			It("[CP-180] [CP-182] follows a change of a Pod within one minute, becomes False with the reason "+
				"WorkloadUnreachable within the bound of CP-065 when Available becomes False, and changes nothing "+
				"of Available", func() {
				createNode(ctx, "node-a")
				Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", Not(BeEmpty())))

				By("making the Pod of the node ready")
				createAgentPod(ctx, "node-a", true, &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})
				changed := time.Now()
				Eventually(tunnelReadyOf(ctx, namespace), time.Until(changed.Add(conditionsWithin)), harness.Interval).
					Should(haveCondition(metav1.ConditionTrue, "AgentsReady", Not(BeEmpty())))
				Expect(availableOf(ctx, namespace)()).
					To(HaveField("Status", metav1.ConditionTrue))

				By("making the Pod not ready")
				setAgentPodStatus(ctx, "node-a", false, &corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
				})
				changed = time.Now()
				Eventually(tunnelReadyOf(ctx, namespace), time.Until(changed.Add(conditionsWithin)), harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", ContainSubstring("CrashLoopBackOff")))
				Expect(availableOf(ctx, namespace)()).
					To(HaveField("Status", metav1.ConditionTrue))

				By("not answering as the API server")
				harness.APIServers.AnswerReady(nil)
				unreachable := time.Now()
				// The bound of CP-065 is the one that the tests of the status measure for Available.
				Eventually(tunnelReadyOf(ctx, namespace), time.Until(unreachable.Add(observeWithin)), harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "WorkloadUnreachable", Not(BeEmpty())))
				Expect(availableOf(ctx, namespace)()).
					To(haveFalse(kubernetesimalv1alpha1.ControlPlaneReasonAPIServerNotReady))

				By("answering again")
				answer(ctx, namespace)
				Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "AgentsNotReady", ContainSubstring("CrashLoopBackOff")))
			})

			It("[CP-180] has the condition TunnelReady False with the reason Deleting while the ControlPlane object "+
				"is deleted", func() {
				Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "NoNodes", Not(BeEmpty())))
				setFinalizer(ctx, firstControlPlane(namespace), true)
				DeferCleanup(func() {
					cp := firstControlPlane(namespace)
					if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), cp); err == nil {
						setFinalizer(ctx, cp, false)
					}
				})
				deleteControlPlane(ctx, namespace)
				Eventually(tunnelReadyOf(ctx, namespace), harness.Timeout, harness.Interval).
					Should(haveCondition(metav1.ConditionFalse, "Deleting", Not(BeEmpty())))
			})

			It("[CP-190] writes an object of the tunnel again within one minute after it is deleted or a field of the "+
				"add-ons is changed, and leaves the fields of others as they are", func() {
				before, err := existingTunnelObjects(ctx)()
				Expect(err).NotTo(HaveOccurred())

				By("deleting objects of the tunnel")
				deleted := []client.Object{
					&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName}},
					&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName}},
					&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kubernetesimal:konnectivity-server"}},
				}
				for _, obj := range deleted {
					Expect(workload().Delete(ctx, obj)).To(Succeed())
				}
				after := waitForAllTunnelObjects(ctx, time.Now().Add(writtenWithin))
				for _, obj := range deleted {
					Expect(after[harness.WorkloadObjectNameOf(obj)]).NotTo(Equal(before[harness.WorkloadObjectNameOf(obj)]),
						"%s was written again", harness.WorkloadObjectNameOf(obj))
				}

				By("changing fields of the add-ons, and adding a label")
				daemonSet := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName}}
				harness.Change(ctx, workload(), daemonSet, func() {
					daemonSet.Spec.Template.Spec.Containers[0].Image = "registry.example/other:v1"
					daemonSet.Spec.Template.Spec.HostNetwork = false
					daemonSet.Labels = map[string]string{"example.com/added": "label"}
				})
				role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{
					Namespace: "kube-system", Name: "kubernetesimal:konnectivity-agent",
				}}
				harness.Change(ctx, workload(), role, func() {
					role.Rules = append(role.Rules, rbacv1.PolicyRule{
						Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"secrets"},
					})
				})

				deadline := time.Now().Add(writtenWithin)
				Eventually(func(g Gomega) {
					current := agentDaemonSet(ctx)
					g.Expect(current.Spec.Template.Spec.Containers[0].Image).To(Equal(konnectivityAgentImage))
					g.Expect(current.Spec.Template.Spec.HostNetwork).To(BeTrue())
					g.Expect(getWorkload(ctx, role)).To(Succeed())
					g.Expect(role.Rules).To(HaveLen(1))
				}, time.Until(deadline), harness.Interval).Should(Succeed())

				By("keeping what others added")
				waitForPass(namespace)
				Expect(agentDaemonSet(ctx).Labels).To(HaveKeyWithValue("example.com/added", "label"))
			})

			It("[CP-190] writes the form of the running release of an object of the tunnel within one minute after "+
				"it starts", func() {
				By("writing the DaemonSet as an earlier release of the operator would have, with another version")
				harness.StopManager()
				old, err := appsv1ac.ExtractDaemonSet(agentDaemonSet(ctx), joiningFieldManager)
				Expect(err).NotTo(HaveOccurred())
				Expect(old.Spec.Template.Spec.Containers).To(HaveLen(1))
				old.Spec.Template.Spec.Containers[0].Image = ptr.To(
					"registry.k8s.io/kas-network-proxy/proxy-agent:v0.36.0")
				Expect(workload().Apply(ctx, old, client.FieldOwner(joiningFieldManager), client.ForceOwnership)).
					To(Succeed())
				Expect(agentDaemonSet(ctx).Spec.Template.Spec.Containers[0].Image).
					To(HaveSuffix(":v0.36.0"))

				By("starting the operator")
				harness.StartManager()
				started := time.Now()
				Eventually(func() string { return agentDaemonSet(ctx).Spec.Template.Spec.Containers[0].Image },
					time.Until(started.Add(writtenWithin)), harness.Interval).Should(Equal(konnectivityAgentImage))
			})

			It("[CP-192] does not ask the workload cluster while the ControlPlane object is deleted, leaves the "+
				"objects of the tunnel in it, and stops the konnectivity servers with the API server", func() {
				before, err := existingTunnelObjects(ctx)()
				Expect(err).NotTo(HaveOccurred())
				Expect(before).To(HaveLen(len(harness.TunnelObjects())))
				sidecar(&apiServerDeployment(ctx, namespace).Spec.Template)

				By("waiting until a pass has ended, and failing every call to the workload cluster from then on")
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
				deleteControlPlane(ctx, namespace)
				Eventually(stateOf(ctx, firstControlPlane(namespace)), harness.Timeout, harness.Interval).
					Should(Equal(absent))
				for _, call := range harness.WorkloadClusters.CallsFor(namespace, "first") {
					Expect(call.At.After(deletedAt)).To(BeFalse(), "the operator made the call %+v while the "+
						"ControlPlane object was deleted", call)
				}

				By("finding the objects of the tunnel as they were, and no Deployment of the API server")
				harness.WorkloadClusters.Fail(nil)
				Expect(existingTunnelObjects(ctx)()).To(Equal(before))
				Expect(stateOf(ctx, deploymentNamed(namespace, "first-apiserver"))()).To(Equal(absent))
			})
		})

		It("[CP-180] [CP-190] has no condition TunnelReady and writes no object of the tunnel before the control "+
			"plane is Available for the first time, and both within one minute after it is", func() {
			servedControlPlane(ctx, namespace)
			waitForCalls(harness.APIServerMethodReady, serverOf(namespace), 1)
			Consistently(func() (map[string]types.UID, error) { return existingTunnelObjects(ctx)() },
				passInterval, harness.Interval).Should(BeEmpty())
			Expect(tunnelReadyOf(ctx, namespace)()).To(BeNil())

			since := makeAvailable(ctx, namespace)
			waitForAllTunnelObjects(ctx, since.Add(writtenWithin))
			Eventually(tunnelReadyOf(ctx, namespace), time.Until(since.Add(conditionsWithin)), harness.Interval).
				Should(haveCondition(metav1.ConditionFalse, "NoNodes", Not(BeEmpty())))
		})

		It("[CP-190] takes over an object of the tunnel that exists before it writes it: overwrites its fields of "+
			"the add-ons, and leaves its other fields", func() {
			By("creating objects of the tunnel before the control plane is Available")
			sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: agentName, Labels: map[string]string{"example.com/created": "first"},
			}}
			Expect(workload().Create(ctx, sa)).To(Succeed())
			// The role of a binding cannot be changed, so the operator has to write this one again as a new object.
			binding := &rbacv1.ClusterRoleBinding{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "kubernetesimal:konnectivity-server",
					Annotations: map[string]string{"example.com/created": "first"},
				},
				RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
				Subjects: []rbacv1.Subject{groupSubject("system:authenticated")},
			}
			Expect(workload().Create(ctx, binding)).To(Succeed())

			By("making the control plane Available")
			servedControlPlane(ctx, namespace)
			since := makeAvailable(ctx, namespace)
			Eventually(func(g Gomega) {
				g.Expect(getWorkload(ctx, binding)).To(Succeed())
				g.Expect(binding.RoleRef.Name).To(Equal("system:auth-delegator"))
				g.Expect(binding.Subjects).To(ConsistOf(userSubject(konnectivityServerUser)))
			}, time.Until(since.Add(writtenWithin)), harness.Interval).Should(Succeed())
			waitForAllTunnelObjects(ctx, since.Add(writtenWithin))

			By("keeping the other fields")
			waitForPass(namespace)
			Expect(getWorkload(ctx, sa)).To(Succeed())
			Expect(sa.Labels).To(HaveKeyWithValue("example.com/created", "first"))
			Expect(getWorkload(ctx, binding)).To(Succeed())
			Expect(binding.Annotations).To(HaveKeyWithValue("example.com/created", "first"))
		})

		It("[CP-163] [CP-180] writes no object of the tunnel while spec.network.serviceCIDR or spec.network.podCIDR "+
			"contains a management address, has TunnelReady False with the reason AddressRangeOverlap that says "+
			"which, and writes the objects within one minute after no management address is contained "+
			"any more", func() {
			By("creating an object of the tunnel before the control plane is Available")
			kubeconfig := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: agentName},
				Data:       map[string]string{"kubeconfig": "not the operator's"},
			}
			Expect(workload().Create(ctx, kubeconfig)).To(Succeed())
			resourceVersion := kubeconfig.ResourceVersion

			By("seeing a management address inside spec.network.serviceCIDR")
			harness.ManagementAddresses.Set(outsideRanges, insideServiceCIDR)
			servedControlPlane(ctx, namespace)
			since := makeAvailable(ctx, namespace)
			Eventually(tunnelReadyOf(ctx, namespace), time.Until(since.Add(conditionsWithin)), harness.Interval).
				Should(haveCondition(metav1.ConditionFalse, "AddressRangeOverlap",
					And(ContainSubstring(insideServiceCIDR), ContainSubstring("spec.network.serviceCIDR"))))
			waitForPass(namespace)
			Consistently(existingTunnelObjects(ctx), passInterval, harness.Interval).Should(
				Equal(map[string]types.UID{"ConfigMap kube-system/" + agentName: kubeconfig.UID}))
			Expect(getWorkload(ctx, kubeconfig)).To(Succeed())
			Expect(kubeconfig.ResourceVersion).To(Equal(resourceVersion), "the object of the tunnel was left as it was")

			By("seeing a management address inside spec.network.podCIDR")
			harness.ManagementAddresses.Set(insidePodCIDR)
			Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
				Should(haveCondition(metav1.ConditionFalse, "AddressRangeOverlap",
					And(ContainSubstring(insidePodCIDR), ContainSubstring("spec.network.podCIDR"))))
			waitForPass(namespace)
			Expect(existingTunnelObjects(ctx)()).To(HaveLen(1))
			Expect(getWorkload(ctx, kubeconfig)).To(Succeed())
			Expect(kubeconfig.ResourceVersion).To(Equal(resourceVersion), "the object of the tunnel was left as it was")

			By("seeing no management address inside the ranges any more")
			harness.ManagementAddresses.Set(outsideRanges)
			deadline := time.Now().Add(writtenWithin)
			waitForAllTunnelObjects(ctx, deadline)
			Eventually(func() (string, error) {
				cm, err := configMap(ctx, "kube-system", agentName)
				if err != nil {
					return "", err
				}
				return cm.Data["kubeconfig"], nil
			}, time.Until(deadline), harness.Interval).Should(ContainSubstring("https://" + endpointHostPort(namespace)))
			Eventually(tunnelReadyOf(ctx, namespace), conditionsWithin, harness.Interval).
				Should(haveCondition(metav1.ConditionFalse, "NoNodes", Not(BeEmpty())))
		})
	})
})
