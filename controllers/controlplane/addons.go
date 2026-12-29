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
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"slices"

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// The versions of the table of the add-ons that the release of the operator fixes. kube-proxy has the version of
// spec.version.
const (
	kubeProxyImage = "registry.k8s.io/kube-proxy"
	coreDNSImage   = "registry.k8s.io/coredns/coredns:v1.14.6"
)

const (
	// addonNamespace is the namespace of the add-on objects that have one.
	addonNamespace = "kube-system"
	// kubeProxyName is the name of the DaemonSet, the ServiceAccount, and the ConfigMap of kube-proxy.
	kubeProxyName = "kube-proxy"
	// coreDNSName is the name of the Deployment, the ServiceAccount, and the ConfigMap of CoreDNS.
	coreDNSName = "coredns"
	// coreDNSClusterRole is the name of the ClusterRole of CoreDNS and of its ClusterRoleBinding.
	coreDNSClusterRole = "system:coredns"
	// clusterDNSService is the name of the Service of cluster DNS.
	clusterDNSService = "kube-dns"
	// kubeProxyConfigDir is the directory in which kube-proxy reads the ConfigMap kube-proxy.
	kubeProxyConfigDir = "/var/lib/kube-proxy"
	// coreDNSConfigDir is the directory in which CoreDNS reads the ConfigMap coredns.
	coreDNSConfigDir = "/etc/coredns"
	// serviceAccountDir is the directory in which the kubelet mounts the certificate of the cluster authority and the
	// token of the ServiceAccount of a Pod.
	serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"
)

// configChecksumAnnotation is the annotation of the Pod template of an add-on that the package builds, with the
// checksum of the data of the ConfigMap that its Pods read, so that other data give another Pod template (CP-193).
const configChecksumAnnotation = "kubernetesimal.kkohtaka.org/config-checksum"

// configChecksum returns the SHA-256 checksum, in hexadecimal, of the data of a ConfigMap: its keys in byte order,
// each key and each value as its length and its bytes, so that two different maps never give the same input.
func configChecksum(data map[string]string) string {
	h := sha256.New()
	var length [8]byte
	for _, key := range slices.Sorted(maps.Keys(data)) {
		for _, s := range []string{key, data[key]} {
			binary.BigEndian.PutUint64(length[:], uint64(len(s)))
			h.Write(length[:])
			h.Write([]byte(s))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// addonConfigMap returns the ConfigMap of kube-system of an add-on with its data, to which the keys of extra for its
// name are added, and the annotations of the Pod template whose Pods read it, which carry the checksum of the same
// data (CP-193).
func addonConfigMap(
	name string,
	data map[string]string,
	extra map[string]map[string]string,
) (*corev1ac.ConfigMapApplyConfiguration, map[string]string) {
	written := maps.Clone(data)
	maps.Copy(written, extra[name])
	return corev1ac.ConfigMap(name, addonNamespace).WithData(written),
		map[string]string{configChecksumAnnotation: configChecksum(written)}
}

// oneNodeAtATime is the update strategy of the DaemonSets of the add-ons that the package builds: a ready Pod is
// stopped only while every other node has one, and its replacement is created only after it is gone (CP-195).
func oneNodeAtATime() *appsv1ac.DaemonSetUpdateStrategyApplyConfiguration {
	return appsv1ac.DaemonSetUpdateStrategy().
		WithType(appsv1.RollingUpdateDaemonSetStrategyType).
		WithRollingUpdate(appsv1ac.RollingUpdateDaemonSet().
			WithMaxUnavailable(intstr.FromInt32(1)).
			WithMaxSurge(intstr.FromInt32(0)))
}

// The labels of the Pods of kube-proxy and CoreDNS, which kubeadm gives them.
var (
	kubeProxyLabels = map[string]string{"k8s-app": "kube-proxy"}
	coreDNSLabels   = map[string]string{"k8s-app": "kube-dns"}
)

// corefile is the configuration of CoreDNS that kubeadm writes: it answers for cluster.local and the reverse zones
// from the objects of the workload cluster, and forwards every other name to the name servers of its node.
const corefile = `.:53 {
    errors
    health {
       lameduck 5s
    }
    ready
    kubernetes ` + clusterDomain + ` in-addr.arpa ip6.arpa {
       pods insecure
       fallthrough in-addr.arpa ip6.arpa
       ttl 30
    }
    prometheus :9153
    forward . /etc/resolv.conf {
       max_concurrent 1000
    }
    cache 30 {
       disable success ` + clusterDomain + `
       disable denial ` + clusterDomain + `
    }
    loop
    reload
    loadbalance
}
`

// kubeProxyConfiguration is the part of the KubeProxyConfiguration of kubeproxy.config.k8s.io/v1alpha1 that the
// operator gives. The types of k8s.io/kube-proxy write every field that is not a pointer, even with its zero value,
// so the fields are written here, as for the KubeletConfiguration.
type kubeProxyConfiguration struct {
	APIVersion       string `json:"apiVersion"`
	Kind             string `json:"kind"`
	ClientConnection struct {
		Kubeconfig string `json:"kubeconfig"`
	} `json:"clientConnection"`
	ClusterCIDR string `json:"clusterCIDR"`
	Mode        string `json:"mode"`
}

// addonParameters is what the add-on objects are made from.
type addonParameters struct {
	version     string
	endpoint    kubernetesimalv1alpha1.APIEndpoint
	serviceCIDR string
	podCIDR     string
	plugin      kubernetesimalv1alpha1.NetworkPlugin
	// ciliumManifests replaces the embedded rendering of Cilium when it is not nil.
	ciliumManifests []byte
	// configData adds keys to the data of the ConfigMaps of the add-ons that the package builds, by their name.
	configData map[string]map[string]string
}

// serviceAccountKubeconfig returns a kubeconfig that reaches the endpoint, accepts only a server whose certificate the
// cluster authority signed, which the kubelet mounts for every ServiceAccount, and presents the token of the
// ServiceAccount of the Pod.
func serviceAccountKubeconfig(endpoint *kubernetesimalv1alpha1.APIEndpoint) ([]byte, error) {
	const name = "default"
	config := clientcmdapi.NewConfig()
	config.Clusters[name] = &clientcmdapi.Cluster{
		Server:               endpointURL(endpoint),
		CertificateAuthority: path.Join(serviceAccountDir, corev1.ServiceAccountRootCAKey),
	}
	config.AuthInfos[name] = &clientcmdapi.AuthInfo{TokenFile: path.Join(serviceAccountDir, corev1.ServiceAccountTokenKey)}
	config.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	config.CurrentContext = name
	return clientcmd.Write(*config)
}

// serviceAccountSubject returns the subject of RBAC for a ServiceAccount of kube-system.
func serviceAccountSubject(name string) *rbacv1ac.SubjectApplyConfiguration {
	return rbacv1ac.Subject().WithKind(rbacv1.ServiceAccountKind).WithNamespace(addonNamespace).WithName(name)
}

// configMapVolume returns a volume of a ConfigMap of the same name.
func configMapVolume(name string) *corev1ac.VolumeApplyConfiguration {
	return corev1ac.Volume().WithName(name).
		WithConfigMap(corev1ac.ConfigMapVolumeSource().WithName(name))
}

// kubeProxyObjects returns the add-on objects of kube-proxy (CP-160).
func kubeProxyObjects(p *addonParameters) ([]runtime.ApplyConfiguration, error) {
	kubeconfig, err := serviceAccountKubeconfig(&p.endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to write the kubeconfig of kube-proxy: %w", err)
	}
	config := kubeProxyConfiguration{
		APIVersion:  "kubeproxy.config.k8s.io/v1alpha1",
		Kind:        "KubeProxyConfiguration",
		ClusterCIDR: p.podCIDR,
		Mode:        "iptables",
	}
	config.ClientConnection.Kubeconfig = path.Join(kubeProxyConfigDir, "kubeconfig.conf")
	configDocument, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("unable to write the KubeProxyConfiguration: %w", err)
	}
	configMap, templateAnnotations := addonConfigMap(kubeProxyName, map[string]string{
		"config.conf":     string(configDocument),
		"kubeconfig.conf": string(kubeconfig),
	}, p.configData)

	container := corev1ac.Container().
		WithName(kubeProxyName).
		WithImage(kubeProxyImage+":"+p.version).
		WithImagePullPolicy(corev1.PullIfNotPresent).
		WithCommand(
			"/usr/local/bin/kube-proxy",
			"--config="+path.Join(kubeProxyConfigDir, "config.conf"),
			"--hostname-override=$(NODE_NAME)",
		).
		WithEnv(corev1ac.EnvVar().WithName("NODE_NAME").WithValueFrom(
			corev1ac.EnvVarSource().WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("spec.nodeName")))).
		WithSecurityContext(corev1ac.SecurityContext().WithPrivileged(true)).
		WithVolumeMounts(
			corev1ac.VolumeMount().WithName(kubeProxyName).WithMountPath(kubeProxyConfigDir),
			corev1ac.VolumeMount().WithName("xtables-lock").WithMountPath("/run/xtables.lock"),
			corev1ac.VolumeMount().WithName("lib-modules").WithMountPath("/lib/modules").WithReadOnly(true),
		)
	daemonSet := appsv1ac.DaemonSet(kubeProxyName, addonNamespace).
		WithLabels(kubeProxyLabels).
		WithSpec(appsv1ac.DaemonSetSpec().
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(kubeProxyLabels)).
			WithUpdateStrategy(oneNodeAtATime()).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(kubeProxyLabels).
				WithAnnotations(templateAnnotations).
				WithSpec(corev1ac.PodSpec().
					WithPriorityClassName("system-node-critical").
					WithHostNetwork(true).
					WithServiceAccountName(kubeProxyName).
					// Every taint is tolerated, so that every node has a Pod (CP-160).
					WithTolerations(corev1ac.Toleration().WithOperator(corev1.TolerationOpExists)).
					WithContainers(container).
					WithVolumes(
						configMapVolume(kubeProxyName),
						corev1ac.Volume().WithName("xtables-lock").WithHostPath(corev1ac.HostPathVolumeSource().
							WithPath("/run/xtables.lock").WithType(corev1.HostPathFileOrCreate)),
						corev1ac.Volume().WithName("lib-modules").WithHostPath(corev1ac.HostPathVolumeSource().
							WithPath("/lib/modules")),
					))))

	return []runtime.ApplyConfiguration{
		corev1ac.ServiceAccount(kubeProxyName, addonNamespace),
		rbacv1ac.ClusterRoleBinding("kubeadm:node-proxier").
			WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("ClusterRole").
				WithName("system:node-proxier")).
			WithSubjects(serviceAccountSubject(kubeProxyName)),
		configMap.WithLabels(kubeProxyLabels),
		daemonSet,
	}, nil
}

// coreDNSObjects returns the add-on objects of CoreDNS (CP-161).
func coreDNSObjects(p *addonParameters) ([]runtime.ApplyConfiguration, error) {
	dns, err := clusterDNSAddress(p.serviceCIDR)
	if err != nil {
		return nil, err
	}
	configMap, templateAnnotations := addonConfigMap(coreDNSName, map[string]string{"Corefile": corefile}, p.configData)
	container := corev1ac.Container().
		WithName(coreDNSName).
		WithImage(coreDNSImage).
		WithImagePullPolicy(corev1.PullIfNotPresent).
		WithArgs("-conf", path.Join(coreDNSConfigDir, "Corefile")).
		WithResources(corev1ac.ResourceRequirements().
			WithLimits(corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("170Mi")}).
			WithRequests(corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("70Mi"),
			})).
		WithVolumeMounts(corev1ac.VolumeMount().WithName("config-volume").WithMountPath(coreDNSConfigDir).
			WithReadOnly(true)).
		WithPorts(
			corev1ac.ContainerPort().WithName("dns").WithContainerPort(53).WithProtocol(corev1.ProtocolUDP),
			corev1ac.ContainerPort().WithName("dns-tcp").WithContainerPort(53).WithProtocol(corev1.ProtocolTCP),
			corev1ac.ContainerPort().WithName("metrics").WithContainerPort(9153).WithProtocol(corev1.ProtocolTCP),
		).
		WithLivenessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/health").WithPort(intstr.FromInt32(8080)).
				WithScheme(corev1.URISchemeHTTP)).
			WithInitialDelaySeconds(60).WithTimeoutSeconds(5).WithSuccessThreshold(1).WithFailureThreshold(5)).
		WithReadinessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/ready").WithPort(intstr.FromInt32(8181)).
				WithScheme(corev1.URISchemeHTTP))).
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithReadOnlyRootFilesystem(true).
			WithCapabilities(corev1ac.Capabilities().WithAdd("NET_BIND_SERVICE").WithDrop("ALL")))
	deployment := appsv1ac.Deployment(coreDNSName, addonNamespace).
		WithLabels(coreDNSLabels).
		WithSpec(appsv1ac.DeploymentSpec().
			WithReplicas(2).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(coreDNSLabels)).
			WithStrategy(appsv1ac.DeploymentStrategy().
				WithType(appsv1.RollingUpdateDeploymentStrategyType).
				WithRollingUpdate(appsv1ac.RollingUpdateDeployment().WithMaxUnavailable(intstr.FromInt32(1)))).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(coreDNSLabels).
				WithAnnotations(templateAnnotations).
				WithSpec(corev1ac.PodSpec().
					WithPriorityClassName("system-cluster-critical").
					WithServiceAccountName(coreDNSName).
					// The name servers of the node, which the forward of the Corefile reads (CP-161).
					WithDNSPolicy(corev1.DNSDefault).
					WithAffinity(corev1ac.Affinity().WithPodAntiAffinity(corev1ac.PodAntiAffinity().
						WithPreferredDuringSchedulingIgnoredDuringExecution(corev1ac.WeightedPodAffinityTerm().
							WithWeight(100).
							WithPodAffinityTerm(corev1ac.PodAffinityTerm().
								WithLabelSelector(metav1ac.LabelSelector().WithMatchLabels(coreDNSLabels)).
								WithTopologyKey(corev1.LabelHostname))))).
					WithTolerations(
						corev1ac.Toleration().WithKey("CriticalAddonsOnly").WithOperator(corev1.TolerationOpExists),
						corev1ac.Toleration().WithKey("node-role.kubernetes.io/control-plane").
							WithEffect(corev1.TaintEffectNoSchedule),
					).
					WithContainers(container).
					WithVolumes(corev1ac.Volume().WithName("config-volume").WithConfigMap(
						corev1ac.ConfigMapVolumeSource().WithName(coreDNSName).
							WithItems(corev1ac.KeyToPath().WithKey("Corefile").WithPath("Corefile")))))))
	service := corev1ac.Service(clusterDNSService, addonNamespace).
		WithLabels(map[string]string{
			"k8s-app":                       "kube-dns",
			"kubernetes.io/cluster-service": "true",
			"kubernetes.io/name":            "CoreDNS",
		}).
		WithAnnotations(map[string]string{"prometheus.io/port": "9153", "prometheus.io/scrape": "true"}).
		WithSpec(corev1ac.ServiceSpec().
			WithType(corev1.ServiceTypeClusterIP).
			WithClusterIP(dns).
			WithSelector(coreDNSLabels).
			WithPorts(
				corev1ac.ServicePort().WithName("dns").WithPort(53).WithProtocol(corev1.ProtocolUDP).
					WithTargetPort(intstr.FromInt32(53)),
				corev1ac.ServicePort().WithName("dns-tcp").WithPort(53).WithProtocol(corev1.ProtocolTCP).
					WithTargetPort(intstr.FromInt32(53)),
				corev1ac.ServicePort().WithName("metrics").WithPort(9153).WithProtocol(corev1.ProtocolTCP).
					WithTargetPort(intstr.FromInt32(9153)),
			))

	return []runtime.ApplyConfiguration{
		corev1ac.ServiceAccount(coreDNSName, addonNamespace),
		rbacv1ac.ClusterRole(coreDNSClusterRole).WithRules(
			rbacv1ac.PolicyRule().WithAPIGroups("").WithResources("services", "pods", "namespaces").
				WithVerbs("list", "watch"),
			rbacv1ac.PolicyRule().WithAPIGroups("discovery.k8s.io").WithResources("endpointslices").
				WithVerbs("list", "watch"),
		),
		rbacv1ac.ClusterRoleBinding(coreDNSClusterRole).
			WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("ClusterRole").
				WithName(coreDNSClusterRole)).
			WithSubjects(serviceAccountSubject(coreDNSName)),
		configMap,
		deployment,
		service,
	}, nil
}

// addonObjects returns the add-on objects of kube-proxy and CoreDNS, and those of Cilium when it is the network plugin,
// each with the fields that the operator sets and no other field, in the order in which they are written (CP-203,
// CP-204).
func addonObjects(p *addonParameters) ([]runtime.ApplyConfiguration, error) {
	kubeProxy, err := kubeProxyObjects(p)
	if err != nil {
		return nil, err
	}
	coreDNS, err := coreDNSObjects(p)
	if err != nil {
		return nil, err
	}
	if p.plugin != kubernetesimalv1alpha1.NetworkPluginCilium {
		return append(kubeProxy, coreDNS...), nil
	}
	cilium, err := ciliumObjects(p.ciliumManifests)
	if err != nil {
		return nil, err
	}
	return slices.Concat(kubeProxy, coreDNS, cilium), nil
}

// managementAddressInRanges returns a message that names the first management address that spec.network.serviceCIDR or
// spec.network.podCIDR contains, and the field, or "" when they contain none (CP-163).
func managementAddressInRanges(addresses []netip.Addr, spec *kubernetesimalv1alpha1.ControlPlaneSpec) string {
	for _, field := range []struct{ name, value string }{
		{"spec.network.serviceCIDR", spec.Network.ServiceCIDR},
		{"spec.network.podCIDR", spec.Network.PodCIDR},
	} {
		prefix, err := netip.ParsePrefix(field.value)
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if prefix.Contains(address.Unmap()) {
				return fmt.Sprintf("the management address %s is in %s %s, so no add-on is installed", address,
					field.name, field.value)
			}
		}
	}
	return ""
}

// writeAddonObjects applies the add-on objects to the workload cluster of a control plane with the administrator's
// kubeconfig (CP-190).
func (r *Reconciler) writeAddonObjects(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "writeAddonObjects")
	defer span.End()

	if spec.ControlPlaneEndpoint == nil {
		return errors.New("spec.controlPlaneEndpoint has not been written")
	}
	objects, err := addonObjects(&addonParameters{
		version:         spec.Version,
		endpoint:        *spec.ControlPlaneEndpoint,
		serviceCIDR:     spec.Network.ServiceCIDR,
		podCIDR:         spec.Network.PodCIDR,
		plugin:          spec.Network.Plugin,
		ciliumManifests: r.AddonSources.ciliumManifests(),
		configData:      r.AddonSources.configData(),
	})
	if err != nil {
		return err
	}
	retired, err := parseRetiredAddons(r.AddonSources.retiredAddons())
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
	// The retired add-on objects go only once every add-on object of this release is written (CP-208).
	return deleteRetiredAddonObjects(ctx, workload, retired, spec.Network.Plugin)
}

// workloadClient returns a client of the workload cluster of a control plane with the administrator's kubeconfig.
func (r *Reconciler) workloadClient(ctx context.Context, obj client.Object) (client.Client, error) {
	kubeconfig, err := r.ownedSecret(ctx, obj, obj.GetName()+adminKubeconfigSuffix)
	if err != nil {
		return nil, err
	}
	workload, err := r.WorkloadClients.Client(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("unable to make a client of the workload cluster: %w", err)
	}
	return workload, nil
}

// applyAddonObject applies an add-on object to a workload cluster under the field manager of the reconciler, taking
// the fields of the add-ons over from whoever owns them.
//
// A field that the operator sets may be one that cannot be changed, such as the selector of a DaemonSet, the role of a
// binding, or the address of a Service. An object of the name that has another value there, such as one that a user
// created, is therefore deleted and written again, and gets back the labels and the annotations of the one that was
// deleted.
func applyAddonObject(ctx context.Context, workload client.Client, object runtime.ApplyConfiguration) error {
	apply := func() error {
		return workload.Apply(ctx, object, client.FieldOwner(ReconcilerFieldManager), client.ForceOwnership)
	}
	err := apply()
	if err == nil {
		return nil
	}
	if !apierrors.IsInvalid(err) {
		return fmt.Errorf("unable to apply an add-on object: %w", err)
	}
	return recreateAddonObject(ctx, workload, object, apply)
}

// addonObjectMeta is what the operator reads of the apply configuration of an add-on object.
type addonObjectMeta struct {
	metav1.TypeMeta `json:",inline"`
	Metadata        struct {
		Namespace   string            `json:"namespace"`
		Name        string            `json:"name"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
}

// recreateAddonObject deletes the object of an apply configuration, applies the configuration, and gives the new
// object the labels and the annotations that the deleted one had and that the configuration does not set, under an
// entry of the field manager that the next applies leave alone.
func recreateAddonObject(
	ctx context.Context, workload client.Client, object runtime.ApplyConfiguration, apply func() error,
) error {
	raw, err := json.Marshal(object)
	if err != nil {
		return fmt.Errorf("unable to read an add-on object: %w", err)
	}
	var meta addonObjectMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fmt.Errorf("unable to read an add-on object: %w", err)
	}
	created, err := workload.Scheme().New(meta.GroupVersionKind())
	if err != nil {
		return fmt.Errorf("unable to make an object of the kind %s: %w", meta.Kind, err)
	}
	existing, ok := created.(client.Object)
	if !ok {
		return fmt.Errorf("the kind %s has no metadata", meta.Kind)
	}
	key := types.NamespacedName{Namespace: meta.Metadata.Namespace, Name: meta.Metadata.Name}
	if err := workload.Get(ctx, key, existing); err != nil {
		return fmt.Errorf("unable to get the %s %s: %w", meta.Kind, key, err)
	}
	uid := existing.GetUID()
	if err := workload.Delete(ctx, existing, client.Preconditions{UID: &uid}); err != nil &&
		!apierrors.IsNotFound(err) {
		return fmt.Errorf("unable to delete the %s %s that cannot be applied: %w", meta.Kind, key, err)
	}
	if err := apply(); err != nil {
		return fmt.Errorf("unable to apply the %s %s again: %w", meta.Kind, key, err)
	}
	log.FromContext(ctx).Info("An add-on object that could not be changed was written again.",
		"kind", meta.Kind, "object", key)

	kept := map[string]map[string]string{
		"labels":      othersOf(existing.GetLabels(), meta.Metadata.Labels),
		"annotations": othersOf(existing.GetAnnotations(), meta.Metadata.Annotations),
	}
	if len(kept["labels"]) == 0 && len(kept["annotations"]) == 0 {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": kept})
	if err != nil {
		return fmt.Errorf("unable to write the labels and annotations of the %s %s: %w", meta.Kind, key, err)
	}
	if err := workload.Patch(ctx, existing, client.RawPatch(types.MergePatchType, patch),
		client.FieldOwner(ReconcilerFieldManager)); err != nil {
		return fmt.Errorf("unable to give the %s %s its labels and annotations back: %w", meta.Kind, key, err)
	}
	return nil
}

// othersOf returns the entries of had whose keys set does not have.
func othersOf(had, set map[string]string) map[string]string {
	others := map[string]string{}
	for key, value := range had {
		if _, ok := set[key]; !ok {
			others[key] = value
		}
	}
	return others
}
