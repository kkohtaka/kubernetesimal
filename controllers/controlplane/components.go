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

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// controllerManagerComponent is the value of componentLabel for the controller manager.
	controllerManagerComponent = "controller-manager"
	// controllerManagerContainer is the name of the container that runs kube-controller-manager.
	controllerManagerContainer = "kube-controller-manager"
	// controllerManagerHealthPort is the port of the health endpoint of the controller manager.
	controllerManagerHealthPort = 10257
	// nodeCIDRMaskSize is the prefix length of the range of Pod addresses that the controller manager gives each node.
	nodeCIDRMaskSize = 24

	// schedulerComponent is the value of componentLabel for the scheduler.
	schedulerComponent = "scheduler"
	// schedulerContainer is the name of the container that runs kube-scheduler.
	schedulerContainer = "kube-scheduler"
	// schedulerHealthPort is the port of the health endpoint of the scheduler.
	schedulerHealthPort = 10259

	// certDirVolume is the name of the volume in which the controller manager and the scheduler generate the
	// certificate of their health endpoint.
	certDirVolume = "cert-dir"
	// certDir is the directory at which certDirVolume is mounted.
	certDir = "/var/run/kubernetes"
)

// componentDeployment returns the Deployment that runs one component of a control plane in a container, with the
// Secrets of volumes mounted into the container. The replicas prefer nodes that run no other replica of the same
// component (CP-072).
func componentDeployment(
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	component string,
	container *corev1ac.ContainerApplyConfiguration,
	volumes ...secretVolume,
) *appsv1ac.DeploymentApplyConfiguration {
	labels := componentLabels(obj, component)
	podSpec := corev1ac.PodSpec().
		WithAutomountServiceAccountToken(false).
		WithEnableServiceLinks(false).
		WithSecurityContext(corev1ac.PodSecurityContext().
			WithRunAsNonRoot(true).
			WithRunAsUser(nonRootID).
			WithRunAsGroup(nonRootID).
			WithFSGroup(nonRootID).
			WithSeccompProfile(corev1ac.SeccompProfile().WithType(corev1.SeccompProfileTypeRuntimeDefault))).
		// A preference and not a rule, so that every replica still runs on a cluster with fewer nodes (CP-072).
		WithAffinity(corev1ac.Affinity().WithPodAntiAffinity(corev1ac.PodAntiAffinity().
			WithPreferredDuringSchedulingIgnoredDuringExecution(corev1ac.WeightedPodAffinityTerm().
				WithWeight(100).
				WithPodAffinityTerm(corev1ac.PodAffinityTerm().
					WithTopologyKey(corev1.LabelHostname).
					WithLabelSelector(metav1ac.LabelSelector().WithMatchLabels(labels))))))
	for _, v := range volumes {
		volume, mount := v.apply()
		podSpec.WithVolumes(volume)
		container.WithVolumeMounts(mount)
	}
	podSpec.WithContainers(container)

	return appsv1ac.Deployment(obj.GetName()+"-"+component, obj.GetNamespace()).
		WithOwnerReferences(ownerReference(obj)).
		WithLabels(labels).
		WithSpec(appsv1ac.DeploymentSpec().
			WithReplicas(ptr.Deref(spec.Replicas, 1)).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(labels)).
			WithStrategy(appsv1ac.DeploymentStrategy().
				WithType(appsv1.RollingUpdateDeploymentStrategyType).
				WithRollingUpdate(appsv1ac.RollingUpdateDeployment().
					WithMaxSurge(intstr.FromInt32(1)).
					WithMaxUnavailable(intstr.FromInt32(0)))).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(labels).
				WithSpec(podSpec)))
}

// leaderElectedContainer returns the container of the controller manager or of the scheduler: the image of the
// version in spec.version, the kubeconfig at kubeconfig for the API server and for the delegated authentication and
// authorization of its health endpoint, leader election in the namespace kube-system of the workload cluster
// (CP-042), and the certificate of its health endpoint generated in an emptyDir.
func leaderElectedContainer(
	name string,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	kubeconfig secretVolume,
	healthPort int32,
	cpu, memory string,
	flags ...string,
) *corev1ac.ContainerApplyConfiguration {
	command := append([]string{
		name,
		"--kubeconfig=" + kubeconfig.file(kubeconfigKey),
		"--authentication-kubeconfig=" + kubeconfig.file(kubeconfigKey),
		"--authorization-kubeconfig=" + kubeconfig.file(kubeconfigKey),
		"--leader-elect=true",
		"--cert-dir=" + certDir,
	}, flags...)
	return corev1ac.Container().
		WithName(name).
		WithImage(fmt.Sprintf("%s/%s:%s", imageRegistry, name, spec.Version)).
		WithCommand(command...).
		WithReadinessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().
				WithScheme(corev1.URISchemeHTTPS).
				WithPath("/healthz").
				WithPort(intstr.FromInt32(healthPort))).
			WithPeriodSeconds(5).
			WithTimeoutSeconds(5).
			WithFailureThreshold(3)).
		WithResources(corev1ac.ResourceRequirements().WithRequests(corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse(memory),
		})).
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithReadOnlyRootFilesystem(true).
			WithCapabilities(corev1ac.Capabilities().WithDrop("ALL"))).
		WithVolumeMounts(corev1ac.VolumeMount().WithName(certDirVolume).WithMountPath(certDir))
}

// withCertDir adds the emptyDir of leaderElectedContainer to a Deployment.
func withCertDir(deployment *appsv1ac.DeploymentApplyConfiguration) *appsv1ac.DeploymentApplyConfiguration {
	deployment.Spec.Template.Spec.WithVolumes(
		corev1ac.Volume().WithName(certDirVolume).WithEmptyDir(corev1ac.EmptyDirVolumeSource()))
	return deployment
}

// controllerManagerDeployment returns the Deployment that runs the controller manager of a control plane, with the
// kubeconfig of CP-016, the certificate of the cluster authority for the ConfigMaps kube-root-ca.crt (CP-040), and the
// ranges of nodes from spec.network.podCIDR (CP-114). It signs certificates with the cluster authority (CP-130), writes
// the tokens of Secrets of service accounts with their private key (CP-133), and runs the bootstrap signer and the
// token cleaner next to the controllers that run by default (CP-122, CP-123). These two keys are the only private keys
// of authorities that it gets (CP-132).
func controllerManagerDeployment(
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) *appsv1ac.DeploymentApplyConfiguration {
	name := obj.GetName()
	kubeconfig := secretVolume{name: "kubeconfig", secret: name + controllerManagerKubeconfigSuffix}
	clusterCA := secretVolume{name: "ca", secret: name + clusterAuthoritySuffix, key: corev1.TLSCertKey}
	signingCA := secretVolume{name: "cluster-signing", secret: name + clusterAuthoritySuffix}
	serviceAccount := secretVolume{name: "sa", secret: name + serviceAccountKeySuffix}
	container := leaderElectedContainer(controllerManagerContainer, spec, kubeconfig, controllerManagerHealthPort,
		"20m", "64Mi",
		"--root-ca-file="+clusterCA.file(corev1.TLSCertKey),
		"--use-service-account-credentials=true",
		"--controllers=*,bootstrapsigner,tokencleaner",
		"--cluster-signing-cert-file="+signingCA.file(corev1.TLSCertKey),
		"--cluster-signing-key-file="+signingCA.file(corev1.TLSPrivateKeyKey),
		"--service-account-private-key-file="+serviceAccount.file(corev1.TLSPrivateKeyKey),
		"--cluster-name="+name,
		// Every node gets a /24 of spec.network.podCIDR, outside the range of Services (CP-114).
		"--allocate-node-cidrs=true",
		"--cluster-cidr="+spec.Network.PodCIDR,
		fmt.Sprintf("--node-cidr-mask-size=%d", nodeCIDRMaskSize),
		"--service-cluster-ip-range="+spec.Network.ServiceCIDR,
	)
	return withCertDir(componentDeployment(obj, spec, controllerManagerComponent, container,
		kubeconfig, clusterCA, signingCA, serviceAccount))
}

// schedulerDeployment returns the Deployment that runs the scheduler of a control plane, with the kubeconfig of
// CP-017.
func schedulerDeployment(
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) *appsv1ac.DeploymentApplyConfiguration {
	kubeconfig := secretVolume{name: "kubeconfig", secret: obj.GetName() + schedulerKubeconfigSuffix}
	container := leaderElectedContainer(schedulerContainer, spec, kubeconfig, schedulerHealthPort, "10m", "32Mi")
	return withCertDir(componentDeployment(obj, spec, schedulerComponent, container, kubeconfig))
}

// reconcileControllerManagerAndScheduler creates or updates the Deployments of the controller manager and of the
// scheduler of a control plane, each with the version of its own specification, and each recording the versions
// that replicas of its earlier Pod templates may run.
func (r *Reconciler) reconcileControllerManagerAndScheduler(
	ctx context.Context,
	obj client.Object,
	controllerManagerSpec, schedulerSpec *kubernetesimalv1alpha1.ControlPlaneSpec,
	controllerManagerEarlier, schedulerEarlier []string,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileControllerManagerAndScheduler")
	defer span.End()

	for _, deployment := range []*appsv1ac.DeploymentApplyConfiguration{
		withEarlierVersions(controllerManagerDeployment(obj, controllerManagerSpec), controllerManagerEarlier),
		withEarlierVersions(schedulerDeployment(obj, schedulerSpec), schedulerEarlier),
	} {
		if err := k8s_deployment.Apply(ctx, r.Client, obj, deployment, ReconcilerFieldManager); err != nil {
			return err
		}
	}
	return nil
}
