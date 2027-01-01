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

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	ac "github.com/kkohtaka/kubernetesimal/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// instanceLabel is the label of the Pods of a control plane that holds the name of the ControlPlane object.
	instanceLabel = "app.kubernetes.io/instance"
	// componentLabel is the label of the Pods of a control plane that holds the name of their component.
	componentLabel = "app.kubernetes.io/component"
	// managedByLabel is the label of the Pods of a control plane that names the operator.
	managedByLabel = "app.kubernetes.io/managed-by"
	// managedBy is the value of managedByLabel.
	managedBy = "kubernetesimal"

	// apiServerComponent is the value of componentLabel for the API server.
	apiServerComponent = "apiserver"
	// apiServerContainer is the name of the container that runs kube-apiserver.
	apiServerContainer = "kube-apiserver"
	// apiServerPortName is the name of the port of the API server, in its Service and in its container.
	apiServerPortName = "https"

	// etcdAuthorityVolume is the name of the volume of the API server with the certificate of the etcd authority.
	etcdAuthorityVolume = "etcd-ca"

	// imageRegistry is the registry of the images of the components.
	imageRegistry = "registry.k8s.io"
	// etcdClientPort is the port at which the members of an etcd cluster serve clients.
	etcdClientPort = 2379
	// serviceAccountIssuer is the issuer of the tokens of the service accounts of the workload cluster.
	serviceAccountIssuer = "https://kubernetes.default.svc.cluster.local"
	// serviceAccountJWKSURI is where the discovery document of the issuer says that the keys are: under the name of
	// the Service kubernetes, which every Pod of the workload cluster reaches and the serving certificate names,
	// rather than the address of the Pod that the API server advertises, which no certificate names (CP-036).
	serviceAccountJWKSURI = serviceAccountIssuer + "/openid/v1/jwks"
	// nonRootID is the user and the group that the components run as.
	nonRootID = 65534

	// apiServerShutdownDelay is the time for which a Pod of the API server goes on accepting requests after it is
	// asked to stop, while its endpoint leaves the Service (UPG-023). kube-proxy took about a second in the kind
	// cluster of the end-to-end tests; the rest is a margin for a slower management cluster. See "Stopping a Pod of
	// the API server" in docs/specs/upgrade/plan.md.
	apiServerShutdownDelay = 10 * time.Second
	// apiServerRequestTimeout is the time that kube-apiserver gives a request, as its flag --request-timeout has it by
	// default, and also the time that it waits for the requests that it accepted once the delay is over.
	apiServerRequestTimeout = 60 * time.Second
	// apiServerGracePeriod is the time after which a Pod of the API server that was asked to stop is killed: the
	// delay, the time to complete the requests, and a few seconds to exit.
	apiServerGracePeriod = apiServerShutdownDelay + apiServerRequestTimeout + 5*time.Second
)

// componentLabels returns the labels of the Pods of a component of a control plane.
func componentLabels(obj client.Object, component string) map[string]string {
	return map[string]string{
		instanceLabel:  obj.GetName(),
		componentLabel: component,
		managedByLabel: managedBy,
	}
}

// reconcileEndpoint creates the Service of the API server of a control plane (CP-050), and writes
// spec.controlPlaneEndpoint once the Service exists, whatever it holds (CP-051, CP-055).
func (r *Reconciler) reconcileEndpoint(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEndpoint")
	defer span.End()

	opts := []k8s_object.ObjectOption{
		k8s_object.WithOwner(obj, r.Scheme),
		k8s_service.WithType(corev1.ServiceTypeClusterIP),
		k8s_service.WithPort(apiServerPortName, apiServerPort, apiServerPort),
		// The konnectivity servers accept agents behind the same Service (CP-171).
		k8s_service.WithPort(konnectivityPortName, konnectivityPort, konnectivityPort),
	}
	for key, value := range componentLabels(obj, apiServerComponent) {
		opts = append(opts, k8s_service.WithSelector(key, value))
	}
	if _, err := k8s_service.Reconcile(ctx, obj, r.Client, obj.GetName()+apiServerServiceSuffix,
		obj.GetNamespace(), opts...); err != nil {
		return err
	}

	want := kubernetesimalv1alpha1.APIEndpoint{Host: endpointHost(obj), Port: apiServerPort}
	if spec.ControlPlaneEndpoint != nil && *spec.ControlPlaneEndpoint == want {
		return nil
	}
	// Only the endpoint is applied, and ownership is forced, so that whoever changed it last loses it to the operator.
	if err := r.Apply(ctx,
		ac.ControlPlane(obj.GetName(), obj.GetNamespace()).WithSpec(ac.ControlPlaneSpec().
			WithControlPlaneEndpoint(ac.APIEndpoint().WithHost(want.Host).WithPort(want.Port))),
		client.FieldOwner(ReconcilerFieldManager),
		client.ForceOwnership,
	); err != nil {
		return fmt.Errorf("unable to write spec.controlPlaneEndpoint: %w", err)
	}
	spec.ControlPlaneEndpoint = &want
	return nil
}

// etcdAuthorityOfDeployment returns the key of the Secret with the certificate of the etcd authority that a Deployment
// of the API server mounts, or nil when it mounts none.
func etcdAuthorityOfDeployment(deployment *appsv1.Deployment) *corev1.SecretKeySelector {
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Name != etcdAuthorityVolume || volume.Secret == nil || len(volume.Secret.Items) != 1 {
			continue
		}
		return &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: volume.Secret.SecretName},
			Key:                  volume.Secret.Items[0].Key,
		}
	}
	return nil
}

// secretVolume is a Secret that is mounted into the container of a component as a directory.
type secretVolume struct {
	// name is the name of the volume, and of the directory under /etc/kubernetes.
	name string
	// secret is the name of the Secret.
	secret string
	// key is the only key of the Secret that is mounted, as tls.crt, or empty to mount every key.
	key string
}

// dir returns the directory that a volume is mounted at.
func (v secretVolume) dir() string {
	return "/etc/kubernetes/" + v.name
}

// file returns the path of a file of a volume.
func (v secretVolume) file(name string) string {
	return v.dir() + "/" + name
}

// apply returns the volume and the mount of a Secret.
func (v secretVolume) apply() (*corev1ac.VolumeApplyConfiguration, *corev1ac.VolumeMountApplyConfiguration) {
	source := corev1ac.SecretVolumeSource().WithSecretName(v.secret).WithDefaultMode(0o440)
	if v.key != "" {
		source.WithItems(corev1ac.KeyToPath().WithKey(v.key).WithPath(corev1.TLSCertKey))
	}
	return corev1ac.Volume().WithName(v.name).WithSecret(source),
		corev1ac.VolumeMount().WithName(v.name).WithMountPath(v.dir()).WithReadOnly(true)
}

// ownerReference returns the controller reference of an object that a ControlPlane object owns.
func ownerReference(obj client.Object) *metav1ac.OwnerReferenceApplyConfiguration {
	return metav1ac.OwnerReference().
		WithAPIVersion(kubernetesimalv1alpha1.GroupVersion.String()).
		WithKind("ControlPlane").
		WithName(obj.GetName()).
		WithUID(obj.GetUID()).
		WithController(true).
		WithBlockOwnerDeletion(true)
}

// apiServerDeployment returns the Deployment that runs the API server of a control plane, whose etcd cluster has the
// authority whose certificate etcdAuthority names (CP-021, CP-030, CP-031, CP-035, CP-036, CP-050, CP-120,
// CP-142), with a konnectivity server next to it, which it sends every connection into the workload cluster to
// (CP-171). A Pod that is asked to stop goes on accepting requests until its endpoint has left the Service (UPG-023).
// When encryptionConfig is not empty, every replica reads the encryption configuration of the Secret of that name
// (CP-212).
func apiServerDeployment(
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	encryptionConfig string,
) *appsv1ac.DeploymentApplyConfiguration {
	name := obj.GetName()
	etcdCA := secretVolume{name: etcdAuthorityVolume, secret: etcdAuthority.Name, key: etcdAuthority.Key}
	etcdClient := secretVolume{name: "etcd-client", secret: name + etcdClientSuffix}
	serving := secretVolume{name: "tls", secret: name + apiServerCertificateSuffix}
	clusterCA := secretVolume{name: "ca", secret: name + clusterAuthoritySuffix, key: corev1.TLSCertKey}
	serviceAccount := secretVolume{name: "sa", secret: name + serviceAccountKeySuffix}
	proxyCA := secretVolume{name: "proxy-ca", secret: name + frontProxyAuthoritySuffix, key: corev1.TLSCertKey}
	proxyClient := secretVolume{name: "front-proxy-client", secret: name + frontProxyClientSuffix}
	kubeletClient := secretVolume{name: "kubelet-client", secret: name + kubeletClientSuffix}
	egress := secretVolume{name: "egress-selector", secret: name + egressSelectorSuffix}
	konnectivityKubeconfig := secretVolume{name: "konnectivity-kubeconfig", secret: name + konnectivityServerSuffix}
	socket := corev1ac.VolumeMount().WithName(konnectivitySocketVolume).WithMountPath(konnectivitySocketDir)

	command := []string{
		"kube-apiserver",
		"--advertise-address=$(POD_IP)",
		fmt.Sprintf("--secure-port=%d", apiServerPort),
		fmt.Sprintf("--etcd-servers=https://%s.%s.svc:%d", spec.EtcdRef.Name, obj.GetNamespace(), etcdClientPort),
		"--etcd-cafile=" + etcdCA.file(corev1.TLSCertKey),
		"--etcd-certfile=" + etcdClient.file(corev1.TLSCertKey),
		"--etcd-keyfile=" + etcdClient.file(corev1.TLSPrivateKeyKey),
		"--tls-cert-file=" + serving.file(corev1.TLSCertKey),
		"--tls-private-key-file=" + serving.file(corev1.TLSPrivateKeyKey),
		"--client-ca-file=" + clusterCA.file(corev1.TLSCertKey),
		"--service-account-key-file=" + serviceAccount.file(corev1.TLSCertKey),
		"--service-account-signing-key-file=" + serviceAccount.file(corev1.TLSPrivateKeyKey),
		"--service-account-issuer=" + serviceAccountIssuer,
		"--service-account-jwks-uri=" + serviceAccountJWKSURI,
		"--requestheader-client-ca-file=" + proxyCA.file(corev1.TLSCertKey),
		"--requestheader-allowed-names=" + frontProxyClientName,
		"--requestheader-username-headers=X-Remote-User",
		"--requestheader-group-headers=X-Remote-Group",
		"--requestheader-extra-headers-prefix=X-Remote-Extra-",
		"--proxy-client-cert-file=" + proxyClient.file(corev1.TLSCertKey),
		"--proxy-client-key-file=" + proxyClient.file(corev1.TLSPrivateKeyKey),
		"--service-cluster-ip-range=" + spec.Network.ServiceCIDR,
		"--authorization-mode=Node,RBAC",
		"--enable-admission-plugins=NodeRestriction",
		"--allow-privileged=true",
		// Bootstrap tokens authenticate the nodes that join (CP-120, CP-121).
		"--enable-bootstrap-token-auth=true",
		// The API server reaches kubelets with a certificate of its own, at the internal address of a node, which
		// the management cluster can reach, rather than at its host name, which it cannot resolve (CP-142).
		"--kubelet-client-certificate=" + kubeletClient.file(corev1.TLSCertKey),
		"--kubelet-client-key=" + kubeletClient.file(corev1.TLSPrivateKeyKey),
		"--kubelet-preferred-address-types=InternalIP,ExternalIP,Hostname",
		// Every connection into the workload cluster goes through the konnectivity server (CP-171).
		"--egress-selector-config-file=" + egress.file(egressSelectorKey),
		// Webhooks and aggregated API servers are called at a ready endpoint of their Service, not at the address of
		// the Service, so that the call does not depend on kube-proxy of the node of the agent (CP-176).
		"--enable-aggregator-routing=true",
		// The Pod goes on accepting requests while its endpoint leaves the Service, so that no new connection
		// reaches a closed port (UPG-022, UPG-023).
		"--shutdown-delay-duration=" + apiServerShutdownDelay.String(),
	}
	volumes := []secretVolume{
		etcdCA, etcdClient, serving, clusterCA, serviceAccount, proxyCA, proxyClient, kubeletClient, egress,
	}
	if encryptionConfig != "" {
		// The Pod template names the Secret and never its contents, and every replica loads a changed configuration
		// by itself, so that no change of the configuration replaces a replica (CP-212).
		encryption := secretVolume{name: encryptionConfigVolume, secret: encryptionConfig}
		command = append(command,
			"--encryption-provider-config="+encryption.file(encryptionconfig.ConfigKey),
			"--encryption-provider-config-automatic-reload=true")
		volumes = append(volumes, encryption)
	}

	container := corev1ac.Container().
		WithName(apiServerContainer).
		WithImage(fmt.Sprintf("%s/kube-apiserver:%s", imageRegistry, spec.Version)).
		WithCommand(command...).
		WithEnv(corev1ac.EnvVar().WithName("POD_IP").WithValueFrom(
			corev1ac.EnvVarSource().WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("status.podIP")))).
		WithPorts(corev1ac.ContainerPort().WithName(apiServerPortName).WithContainerPort(apiServerPort)).
		WithReadinessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().
				WithScheme(corev1.URISchemeHTTPS).
				WithPath("/readyz").
				WithPort(intstr.FromInt32(apiServerPort))).
			WithPeriodSeconds(5).
			WithTimeoutSeconds(5).
			WithFailureThreshold(3)).
		WithResources(corev1ac.ResourceRequirements().WithRequests(corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("100m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		})).
		// The binary of kube-apiserver in its image carries the file capability NET_BIND_SERVICE, and cannot be
		// executed without it in the bounding set, although port 6443 does not need it.
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithReadOnlyRootFilesystem(true).
			WithCapabilities(corev1ac.Capabilities().
				WithDrop("ALL").
				WithAdd("NET_BIND_SERVICE"))).
		WithVolumeMounts(socket)

	deployment := componentDeployment(obj, spec, apiServerComponent, container, volumes...)
	kubeconfigVolume, _ := konnectivityKubeconfig.apply()
	deployment.Spec.Template.Spec.
		WithVolumes(
			corev1ac.Volume().WithName(konnectivitySocketVolume).WithEmptyDir(corev1ac.EmptyDirVolumeSource()),
			kubeconfigVolume,
		).
		// The konnectivity server stops at once when it is asked to, so it is asked only once the API server, which
		// sends every call into the workload cluster through it, accepts no new requests (UPG-023).
		WithContainers(konnectivityServer(serving, konnectivityKubeconfig, socket).
			WithLifecycle(corev1ac.Lifecycle().WithPreStop(corev1ac.LifecycleHandler().
				WithSleep(corev1ac.SleepAction().WithSeconds(int64(apiServerShutdownDelay / time.Second)))))).
		WithTerminationGracePeriodSeconds(int64(apiServerGracePeriod / time.Second))
	return deployment
}

// reconcileAPIServer creates or updates the Deployment of the API server of a control plane, which records the
// versions that replicas of its earlier Pod templates may run.
func (r *Reconciler) reconcileAPIServer(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	encryptionConfig string,
	earlier []string,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileAPIServer")
	defer span.End()

	if err := r.reconcileEgressSelector(ctx, obj); err != nil {
		return err
	}
	return k8s_deployment.Apply(ctx, r.Client, obj,
		withEarlierVersions(apiServerDeployment(obj, spec, etcdAuthority, encryptionConfig), earlier), ReconcilerFieldManager)
}
