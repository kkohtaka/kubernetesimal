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
	"net"
	"net/netip"
	"strconv"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// joiningGroup is the group that kubeadm gives the bootstrap tokens it creates.
	joiningGroup = "system:bootstrappers:kubeadm:default-node-token"
	// nodesGroup is the group of the client certificates of kubelets.
	nodesGroup = "system:nodes"
	// clusterDomain is the DNS domain of the Services of a workload cluster.
	clusterDomain = "cluster.local"
	// clusterDNSIndex is the position of the address of cluster DNS in the network of Services, after the network
	// address.
	clusterDNSIndex = 10
	// kubeletClientCAFile is the file of a node in which kubeadm writes the certificate of the cluster authority.
	kubeletClientCAFile = "/etc/kubernetes/pki/ca.crt"
)

// clusterConfiguration is the part of the ClusterConfiguration of kubeadm.k8s.io/v1beta4 that CP-151 gives. The
// module of kubeadm is not meant to be imported, so its fields are written here.
type clusterConfiguration struct {
	APIVersion           string     `json:"apiVersion"`
	Kind                 string     `json:"kind"`
	ClusterName          string     `json:"clusterName"`
	KubernetesVersion    string     `json:"kubernetesVersion"`
	ControlPlaneEndpoint string     `json:"controlPlaneEndpoint"`
	Networking           networking `json:"networking"`
}

// networking is the networking of a ClusterConfiguration. The schema requires spec.network.podCIDR, but a
// ControlPlane object that an earlier build created may have no spec.network, and then the document has no podSubnet
// rather than an empty one.
type networking struct {
	ServiceSubnet string `json:"serviceSubnet"`
	PodSubnet     string `json:"podSubnet,omitempty"`
	DNSDomain     string `json:"dnsDomain"`
}

// kubeletConfiguration is the part of the KubeletConfiguration of kubelet.config.k8s.io/v1beta1 that CP-152 gives.
// The types of k8s.io/kubelet write every field that is not a pointer, even with its zero value, so the fields are
// written here.
type kubeletConfiguration struct {
	APIVersion         string                `json:"apiVersion"`
	Kind               string                `json:"kind"`
	Authentication     kubeletAuthentication `json:"authentication"`
	Authorization      kubeletAuthorization  `json:"authorization"`
	CgroupDriver       string                `json:"cgroupDriver"`
	ClusterDNS         []string              `json:"clusterDNS"`
	ClusterDomain      string                `json:"clusterDomain"`
	RotateCertificates bool                  `json:"rotateCertificates"`
}

type kubeletAuthentication struct {
	Anonymous struct {
		Enabled bool `json:"enabled"`
	} `json:"anonymous"`
	Webhook struct {
		Enabled bool `json:"enabled"`
	} `json:"webhook"`
	X509 struct {
		ClientCAFile string `json:"clientCAFile"`
	} `json:"x509"`
}

type kubeletAuthorization struct {
	Mode string `json:"mode"`
}

// joiningParameters is what the objects for joining are made from.
type joiningParameters struct {
	name        string
	version     string
	endpoint    kubernetesimalv1alpha1.APIEndpoint
	serviceCIDR string
	podCIDR     string
	// clusterAuthority is the certificate of the cluster authority in PEM.
	clusterAuthority []byte
}

// clusterDNSAddress returns the tenth address of a network after its network address.
func clusterDNSAddress(serviceCIDR string) (string, error) {
	prefix, err := netip.ParsePrefix(serviceCIDR)
	if err != nil {
		return "", fmt.Errorf("unable to read spec.network.serviceCIDR %q: %w", serviceCIDR, err)
	}
	prefix = prefix.Masked()
	address := prefix.Addr()
	for range clusterDNSIndex {
		address = address.Next()
	}
	if !prefix.Contains(address) {
		return "", fmt.Errorf("spec.network.serviceCIDR %q has no address %d", serviceCIDR, clusterDNSIndex)
	}
	return address.String(), nil
}

// clusterInfoKubeconfig returns the kubeconfig of cluster-info: one cluster for the endpoint and the cluster
// authority, and no credentials (CP-150). The cluster has no name, which is how kubeadm writes it.
func clusterInfoKubeconfig(p *joiningParameters) ([]byte, error) {
	config := clientcmdapi.NewConfig()
	config.Clusters[""] = &clientcmdapi.Cluster{
		Server:                   endpointURL(&p.endpoint),
		CertificateAuthorityData: p.clusterAuthority,
	}
	return clientcmd.Write(*config)
}

// getConfigMapRule returns the rules that allow get on one ConfigMap and nothing else.
func getConfigMapRule(name string) *rbacv1ac.PolicyRuleApplyConfiguration {
	return rbacv1ac.PolicyRule().
		WithAPIGroups("").WithResources("configmaps").WithResourceNames(name).WithVerbs("get")
}

func groupSubject(name string) *rbacv1ac.SubjectApplyConfiguration {
	return rbacv1ac.Subject().WithKind(rbacv1.GroupKind).WithAPIGroup(rbacv1.GroupName).WithName(name)
}

func userSubject(name string) *rbacv1ac.SubjectApplyConfiguration {
	return rbacv1ac.Subject().WithKind(rbacv1.UserKind).WithAPIGroup(rbacv1.GroupName).WithName(name)
}

// readableConfigMap returns a ConfigMap with one key, a Role of a name that allows get on it, and a RoleBinding of
// the same name that gives the Role to subjects.
func readableConfigMap(
	namespace, name, key, value, roleName string, subjects ...*rbacv1ac.SubjectApplyConfiguration,
) []runtime.ApplyConfiguration {
	return []runtime.ApplyConfiguration{
		corev1ac.ConfigMap(name, namespace).WithData(map[string]string{key: value}),
		rbacv1ac.Role(roleName, namespace).WithRules(getConfigMapRule(name)),
		rbacv1ac.RoleBinding(roleName, namespace).
			WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("Role").WithName(roleName)).
			WithSubjects(subjects...),
	}
}

// clusterRoleBinding returns a ClusterRoleBinding of a name that gives a ClusterRole to one subject.
func clusterRoleBinding(
	name, clusterRole string, subject *rbacv1ac.SubjectApplyConfiguration,
) *rbacv1ac.ClusterRoleBindingApplyConfiguration {
	return rbacv1ac.ClusterRoleBinding(name).
		WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("ClusterRole").WithName(clusterRole)).
		WithSubjects(subject)
}

// objectsForJoining returns the objects for joining of a control plane (CP-150 to CP-153), each with its fields for
// joining and no other field, in the order in which they are written.
func objectsForJoining(p *joiningParameters) ([]runtime.ApplyConfiguration, error) {
	kubeconfig, err := clusterInfoKubeconfig(p)
	if err != nil {
		return nil, fmt.Errorf("unable to write the kubeconfig of cluster-info: %w", err)
	}
	clusterConfig, err := yaml.Marshal(clusterConfiguration{
		APIVersion:           "kubeadm.k8s.io/v1beta4",
		Kind:                 "ClusterConfiguration",
		ClusterName:          p.name,
		KubernetesVersion:    p.version,
		ControlPlaneEndpoint: net.JoinHostPort(p.endpoint.Host, strconv.Itoa(int(p.endpoint.Port))),
		Networking: networking{
			ServiceSubnet: p.serviceCIDR,
			PodSubnet:     p.podCIDR,
			DNSDomain:     clusterDomain,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("unable to write the ClusterConfiguration: %w", err)
	}
	dns, err := clusterDNSAddress(p.serviceCIDR)
	if err != nil {
		return nil, err
	}
	kubelet := kubeletConfiguration{
		APIVersion:         "kubelet.config.k8s.io/v1beta1",
		Kind:               "KubeletConfiguration",
		Authorization:      kubeletAuthorization{Mode: "Webhook"},
		CgroupDriver:       "systemd",
		ClusterDNS:         []string{dns},
		ClusterDomain:      clusterDomain,
		RotateCertificates: true,
	}
	kubelet.Authentication.Anonymous.Enabled = false
	kubelet.Authentication.Webhook.Enabled = true
	kubelet.Authentication.X509.ClientCAFile = kubeletClientCAFile
	kubeletConfig, err := yaml.Marshal(kubelet)
	if err != nil {
		return nil, fmt.Errorf("unable to write the KubeletConfiguration: %w", err)
	}

	var objects []runtime.ApplyConfiguration
	objects = append(objects, readableConfigMap("kube-public", "cluster-info", "kubeconfig", string(kubeconfig),
		"kubeadm:bootstrap-signer-clusterinfo", userSubject("system:anonymous"))...)
	objects = append(objects, readableConfigMap("kube-system", kubeadmConfigName, clusterConfigurationKey,
		string(clusterConfig), "kubeadm:nodes-kubeadm-config", groupSubject(joiningGroup), groupSubject(nodesGroup))...)
	objects = append(objects, readableConfigMap("kube-system", "kubelet-config", "kubelet", string(kubeletConfig),
		"kubeadm:kubelet-config", groupSubject(joiningGroup), groupSubject(nodesGroup))...)
	objects = append(objects,
		clusterRoleBinding("kubeadm:kubelet-bootstrap", "system:node-bootstrapper", groupSubject(joiningGroup)),
		clusterRoleBinding("kubeadm:node-autoapprove-bootstrap",
			"system:certificates.k8s.io:certificatesigningrequests:nodeclient", groupSubject(joiningGroup)),
		clusterRoleBinding("kubeadm:node-autoapprove-certificate-rotation",
			"system:certificates.k8s.io:certificatesigningrequests:selfnodeclient", groupSubject(nodesGroup)),
		rbacv1ac.ClusterRole("kubeadm:get-nodes").WithRules(
			rbacv1ac.PolicyRule().WithAPIGroups("").WithResources("nodes").WithVerbs("get")),
		clusterRoleBinding("kubeadm:get-nodes", "kubeadm:get-nodes", groupSubject(joiningGroup)),
		clusterRoleBinding("kubernetesimal:apiserver-kubelet-client", "system:kubelet-api-admin",
			userSubject(kubeletClientName)),
	)
	return objects, nil
}

// writeObjectsForJoining applies the objects for joining to the workload cluster of a control plane with the
// administrator's kubeconfig (CP-154). Each object is applied with its fields for joining only, so that the fields
// that others own stay as they are.
func (r *Reconciler) writeObjectsForJoining(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "writeObjectsForJoining")
	defer span.End()

	if spec.ControlPlaneEndpoint == nil {
		return errors.New("spec.controlPlaneEndpoint has not been written")
	}
	kubeconfig, err := r.ownedSecret(ctx, obj, obj.GetName()+adminKubeconfigSuffix)
	if err != nil {
		return err
	}
	clusterAuthority, err := r.ownedSecret(ctx, obj, obj.GetName()+clusterAuthoritySuffix)
	if err != nil {
		return err
	}
	objects, err := objectsForJoining(&joiningParameters{
		name:             obj.GetName(),
		version:          spec.Version,
		endpoint:         *spec.ControlPlaneEndpoint,
		serviceCIDR:      spec.Network.ServiceCIDR,
		podCIDR:          spec.Network.PodCIDR,
		clusterAuthority: clusterAuthority.Data[corev1.TLSCertKey],
	})
	if err != nil {
		return err
	}
	workload, err := r.WorkloadClients.Client(kubeconfig)
	if err != nil {
		return fmt.Errorf("unable to make a client of the workload cluster: %w", err)
	}
	for _, object := range objects {
		if err := applyObjectForJoining(ctx, workload, object); err != nil {
			return err
		}
	}
	return nil
}

// ownedSecret reads a Secret of the namespace of a control plane that the control plane owns.
func (r *Reconciler) ownedSecret(ctx context.Context, obj client.Object, name string) (*corev1.Secret, error) {
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("the Secret %s does not exist", name)
		}
		return nil, fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}
	if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
		return nil, err
	}
	return &secret, nil
}

// applyObjectForJoining applies an object for joining to a workload cluster under the field manager of the
// reconciler, taking the fields for joining over from whoever owns them.
//
// The role of a binding cannot be changed. A RoleBinding or a ClusterRoleBinding of the name that has another role,
// such as one that a user created, is therefore deleted and created again with the role, its subjects, and the labels
// and annotations of the one that was deleted.
func applyObjectForJoining(ctx context.Context, workload client.Client, object runtime.ApplyConfiguration) error {
	apply := func() error {
		return workload.Apply(ctx, object, client.FieldOwner(ReconcilerFieldManager), client.ForceOwnership)
	}
	err := apply()
	if err == nil {
		return nil
	}
	if !apierrors.IsInvalid(err) {
		return fmt.Errorf("unable to apply an object for joining: %w", err)
	}
	existing := bindingOf(object)
	if existing == nil {
		return fmt.Errorf("unable to apply an object for joining: %w", err)
	}
	if err := recreateBinding(ctx, workload, existing); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return fmt.Errorf("unable to apply an object for joining: %w", err)
	}
	return nil
}

// bindingOf returns the binding of an apply configuration of a RoleBinding or a ClusterRoleBinding, and nil for
// anything else.
func bindingOf(object runtime.ApplyConfiguration) *bindingObject {
	switch o := object.(type) {
	case *rbacv1ac.RoleBindingApplyConfiguration:
		return &bindingObject{
			obj:     &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: *o.Namespace, Name: *o.Name}},
			roleRef: o.RoleRef, subjects: o.Subjects,
		}
	case *rbacv1ac.ClusterRoleBindingApplyConfiguration:
		return &bindingObject{
			obj:     &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: *o.Name}},
			roleRef: o.RoleRef, subjects: o.Subjects,
		}
	}
	return nil
}

// bindingObject is a binding for joining: the object of its kind and name, and the role and the subjects that it
// gets.
type bindingObject struct {
	obj      client.Object
	roleRef  *rbacv1ac.RoleRefApplyConfiguration
	subjects []rbacv1ac.SubjectApplyConfiguration
}

// recreateBinding deletes a binding whose role is not its role for joining, and creates it again with that role, its
// subjects for joining, and the labels and annotations that it had.
func recreateBinding(ctx context.Context, workload client.Client, binding *bindingObject) error {
	if err := workload.Get(ctx, client.ObjectKeyFromObject(binding.obj), binding.obj); err != nil {
		return fmt.Errorf("unable to get the binding %s: %w", binding.obj.GetName(), err)
	}
	roleRef := rbacv1.RoleRef{
		APIGroup: *binding.roleRef.APIGroup, Kind: *binding.roleRef.Kind, Name: *binding.roleRef.Name,
	}
	var current rbacv1.RoleRef
	switch o := binding.obj.(type) {
	case *rbacv1.RoleBinding:
		current = o.RoleRef
	case *rbacv1.ClusterRoleBinding:
		current = o.RoleRef
	}
	if current == roleRef {
		return fmt.Errorf("the binding %s has its role for joining, and still cannot be applied", binding.obj.GetName())
	}
	uid := binding.obj.GetUID()
	if err := workload.Delete(ctx, binding.obj, client.Preconditions{UID: &uid}); err != nil &&
		!apierrors.IsNotFound(err) {
		return fmt.Errorf("unable to delete the binding %s with another role: %w", binding.obj.GetName(), err)
	}
	var subjects []rbacv1.Subject
	for _, s := range binding.subjects {
		subjects = append(subjects, rbacv1.Subject{Kind: *s.Kind, APIGroup: *s.APIGroup, Name: *s.Name})
	}
	meta := metav1.ObjectMeta{
		Namespace:   binding.obj.GetNamespace(),
		Name:        binding.obj.GetName(),
		Labels:      binding.obj.GetLabels(),
		Annotations: binding.obj.GetAnnotations(),
	}
	var created client.Object
	switch binding.obj.(type) {
	case *rbacv1.RoleBinding:
		created = &rbacv1.RoleBinding{ObjectMeta: meta, RoleRef: roleRef, Subjects: subjects}
	default:
		created = &rbacv1.ClusterRoleBinding{ObjectMeta: meta, RoleRef: roleRef, Subjects: subjects}
	}
	if err := workload.Create(ctx, created, client.FieldOwner(ReconcilerFieldManager)); err != nil &&
		!apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("unable to create the binding %s again: %w", binding.obj.GetName(), err)
	}
	log.FromContext(ctx).Info("A binding for joining with another role was created again.",
		"binding", binding.obj.GetName(), "role", current.Name)
	return nil
}
