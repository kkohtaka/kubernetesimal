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
	"errors"
	"fmt"
	"path"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// agentName is the name of the DaemonSet, the ServiceAccount, the ConfigMap, and the container of the agents in
	// kube-system of the workload cluster.
	agentName = "konnectivity-agent"
	// konnectivityAgentImage is the image of the agent.
	konnectivityAgentImage = imageRegistry + "/kas-network-proxy/proxy-agent:" + konnectivityVersion
	// agentHealthPort is the port at which an agent answers /healthz and /readyz, on the network of its node.
	agentHealthPort = 8093
	// agentAdminPort is the port of the administration of an agent, on the loopback address of its node.
	agentAdminPort = 8094
	// agentProjectedVolume is the volume with the token that an agent presents to the konnectivity servers.
	agentProjectedVolume = "konnectivity-agent-token"
	// agentProjectedDir is the directory at which agentProjectedVolume is mounted.
	agentProjectedDir = "/var/run/secrets/tokens"
	// agentKubeconfigVolume is the volume of the ConfigMap with the kubeconfig with which an agent counts the Leases
	// of the servers.
	agentKubeconfigVolume = "konnectivity-agent-kubeconfig"
	// agentKubeconfigDir is the directory at which agentKubeconfigVolume is mounted.
	agentKubeconfigDir = "/etc/konnectivity-agent"
	// agentKubeconfigKey is the key of the kubeconfig in the ConfigMap of the agents.
	agentKubeconfigKey = "kubeconfig"
	// konnectivityServerRole is the name of the ClusterRoleBinding, the Role, and the RoleBinding of the identity of
	// the konnectivity servers.
	konnectivityServerRole = "kubernetesimal:konnectivity-server"
	// konnectivityAgentRole is the name of the Role and the RoleBinding of the agents.
	konnectivityAgentRole = "kubernetesimal:konnectivity-agent"
	// tokenExpirationSeconds is how long the token of an agent is valid. The kubelet renews it before it expires.
	tokenExpirationSeconds = 3600
)

// agentLabels are the labels of the DaemonSet of the agents and of its Pods.
var agentLabels = map[string]string{"k8s-app": agentName}

// leaseRole returns a Role of kube-system that allows verbs on Leases and nothing else, and a RoleBinding of the same
// name that gives it to a subject.
func leaseRole(name string, subject *rbacv1ac.SubjectApplyConfiguration, verbs ...string) []runtime.ApplyConfiguration {
	return []runtime.ApplyConfiguration{
		rbacv1ac.Role(name, addonNamespace).WithRules(rbacv1ac.PolicyRule().
			WithAPIGroups("coordination.k8s.io").WithResources("leases").WithVerbs(verbs...)),
		rbacv1ac.RoleBinding(name, addonNamespace).
			WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("Role").WithName(name)).
			WithSubjects(subject),
	}
}

// agentDaemonSet returns the DaemonSet of the agents (CP-173): on every node, on the network and with the name
// servers of the node, connected to the endpoint host on konnectivityPort, which it verifies with the cluster
// authority, with a token of its ServiceAccount for the konnectivity servers, and ready while it is connected.
func agentDaemonSet(
	endpoint *kubernetesimalv1alpha1.APIEndpoint,
	templateAnnotations map[string]string,
) *appsv1ac.DaemonSetApplyConfiguration {
	labels := agentLabels
	container := corev1ac.Container().
		WithName(agentName).
		WithImage(konnectivityAgentImage).
		WithCommand(
			"/proxy-agent",
			"--logtostderr=true",
			"--proxy-server-host="+endpoint.Host,
			fmt.Sprintf("--proxy-server-port=%d", konnectivityPort),
			"--ca-cert="+path.Join(serviceAccountDir, corev1.ServiceAccountRootCAKey),
			"--service-account-token-path="+agentProjectedDir+"/"+agentProjectedVolume,
			// The address of the node, so that the servers send a connection to it through this agent (CP-175).
			"--agent-identifiers=ipv4=$(HOST_IP)",
			"--count-server-leases",
			"--lease-namespace=kube-system",
			"--lease-label-selector="+konnectivityLeaseLabel,
			"--kubeconfig="+agentKubeconfigDir+"/"+agentKubeconfigKey,
			fmt.Sprintf("--health-server-port=%d", agentHealthPort),
			"--admin-bind-address=127.0.0.1",
			fmt.Sprintf("--admin-server-port=%d", agentAdminPort),
		).
		WithEnv(corev1ac.EnvVar().WithName("HOST_IP").WithValueFrom(corev1ac.EnvVarSource().
			WithFieldRef(corev1ac.ObjectFieldSelector().WithAPIVersion("v1").WithFieldPath("status.hostIP")))).
		WithReadinessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/readyz").WithPort(intstr.FromInt32(agentHealthPort))).
			WithPeriodSeconds(5).
			WithTimeoutSeconds(5).
			WithFailureThreshold(3)).
		WithLivenessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/healthz").WithPort(intstr.FromInt32(agentHealthPort))).
			WithInitialDelaySeconds(15).
			WithPeriodSeconds(10).
			WithTimeoutSeconds(5).
			WithFailureThreshold(3)).
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithReadOnlyRootFilesystem(true).
			WithCapabilities(corev1ac.Capabilities().WithDrop("ALL"))).
		WithVolumeMounts(
			corev1ac.VolumeMount().WithName(agentProjectedVolume).WithMountPath(agentProjectedDir).WithReadOnly(true),
			corev1ac.VolumeMount().WithName(agentKubeconfigVolume).WithMountPath(agentKubeconfigDir).
				WithReadOnly(true),
		)
	return appsv1ac.DaemonSet(agentName, addonNamespace).
		WithLabels(labels).
		WithSpec(appsv1ac.DaemonSetSpec().
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(labels)).
			WithUpdateStrategy(oneNodeAtATime()).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(labels).
				WithAnnotations(templateAnnotations).
				WithSpec(corev1ac.PodSpec().
					WithServiceAccountName(agentName).
					WithPriorityClassName("system-node-critical").
					WithHostNetwork(true).
					WithDNSPolicy(corev1.DNSDefault).
					WithTolerations(corev1ac.Toleration().WithOperator(corev1.TolerationOpExists)).
					WithContainers(container).
					WithVolumes(
						corev1ac.Volume().WithName(agentProjectedVolume).WithProjected(corev1ac.ProjectedVolumeSource().
							WithSources(corev1ac.VolumeProjection().WithServiceAccountToken(
								corev1ac.ServiceAccountTokenProjection().
									WithAudience(konnectivityAudience).
									WithExpirationSeconds(tokenExpirationSeconds).
									WithPath(agentProjectedVolume)))),
						corev1ac.Volume().WithName(agentKubeconfigVolume).WithConfigMap(
							corev1ac.ConfigMapVolumeSource().WithName(agentName)),
					))))
}

// tunnelObjects returns the objects of the tunnel in the workload cluster, each with the fields of the add-ons and no
// other field, in the order in which they are written: the identity of the konnectivity servers (CP-172), and the
// agents with what they need (CP-173).
func tunnelObjects(
	endpoint *kubernetesimalv1alpha1.APIEndpoint,
	configData map[string]map[string]string,
) ([]runtime.ApplyConfiguration, error) {
	// The agents count the Leases of the servers with the endpoint, which they reach without kube-proxy on
	// their node, and the ca.crt and the token of their ServiceAccount.
	kubeconfig, err := serviceAccountKubeconfig(endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to write the kubeconfig of the agents: %w", err)
	}
	server := userSubject(konnectivityServerName)
	agent := serviceAccountSubject(agentName)

	objects := []runtime.ApplyConfiguration{
		clusterRoleBinding(konnectivityServerRole, "system:auth-delegator", server),
	}
	objects = append(objects,
		leaseRole(konnectivityServerRole, server, "get", "list", "watch", "create", "update", "delete")...)
	objects = append(objects, corev1ac.ServiceAccount(agentName, addonNamespace))
	objects = append(objects, leaseRole(konnectivityAgentRole, agent, "get", "list", "watch")...)
	configMap, templateAnnotations := addonConfigMap(agentName,
		map[string]string{agentKubeconfigKey: string(kubeconfig)}, configData)
	objects = append(objects, configMap, agentDaemonSet(endpoint, templateAnnotations))
	return objects, nil
}

// writeTunnelObjects applies the objects of the tunnel to the workload cluster of a control plane with the
// administrator's kubeconfig, as the other add-on objects are applied (CP-190).
func (r *Reconciler) writeTunnelObjects(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "writeTunnelObjects")
	defer span.End()

	if spec.ControlPlaneEndpoint == nil {
		return errors.New("spec.controlPlaneEndpoint has not been written")
	}
	objects, err := tunnelObjects(spec.ControlPlaneEndpoint, r.AddonSources.configData())
	if err != nil {
		return err
	}
	workload, err := r.workloadClient(ctx, obj)
	if err != nil {
		return err
	}
	for _, object := range objects {
		if err := applyAddonObject(ctx, workload, object); err != nil {
			return err
		}
	}
	return nil
}
