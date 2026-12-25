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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// konnectivityVersion is the version of the konnectivity server and of the agent, of the table of the add-ons of
	// the specification.
	konnectivityVersion = "v0.37.3"
	// konnectivityServerImage is the image of the konnectivity server.
	konnectivityServerImage = imageRegistry + "/kas-network-proxy/proxy-server:" + konnectivityVersion
	// konnectivityServerContainer is the name of the container of the konnectivity server.
	konnectivityServerContainer = "konnectivity-server"
	// konnectivityPort is the port at which the konnectivity servers accept agents, in their containers and in the
	// Service of the API server.
	konnectivityPort = 8132
	// konnectivityPortName is the name of konnectivityPort.
	konnectivityPortName = "konnectivity"
	// konnectivityAdminPort is the port of the administration of the konnectivity server, on the loopback address.
	konnectivityAdminPort = 8133
	// konnectivityHealthPort is the port at which the konnectivity server answers /healthz.
	konnectivityHealthPort = 8134
	// konnectivityAudience is the audience of the tokens with which agents authenticate.
	konnectivityAudience = "system:konnectivity-server"
	// konnectivityLeaseLabel is the label of the Leases of the konnectivity servers in kube-system of the workload
	// cluster, which the agents count the servers by.
	konnectivityLeaseLabel = "k8s-app=konnectivity-server"

	// konnectivitySocketVolume is the volume, an emptyDir, in which the konnectivity server listens for the API
	// server on a Unix socket.
	konnectivitySocketVolume = "konnectivity-uds"
	// konnectivitySocketDir is the directory at which konnectivitySocketVolume is mounted in both containers.
	konnectivitySocketDir = "/etc/kubernetes/" + konnectivitySocketVolume
	// konnectivitySocket is the Unix socket of the konnectivity server.
	konnectivitySocket = konnectivitySocketDir + "/konnectivity-server.socket"

	// egressSelectorKey is the key of the Secret <name>-egress-selector with the egress configuration of the API
	// server.
	egressSelectorKey = "egress-selector-configuration.yaml"
)

// egressSelectorConfiguration is the EgressSelectorConfiguration of apiserver.k8s.io/v1beta1. The module of
// k8s.io/apiserver is not otherwise needed, so its fields are written here.
type egressSelectorConfiguration struct {
	APIVersion       string            `json:"apiVersion"`
	Kind             string            `json:"kind"`
	EgressSelections []egressSelection `json:"egressSelections"`
}

type egressSelection struct {
	Name       string           `json:"name"`
	Connection egressConnection `json:"connection"`
}

type egressConnection struct {
	ProxyProtocol string           `json:"proxyProtocol"`
	Transport     *egressTransport `json:"transport,omitempty"`
}

type egressTransport struct {
	UDS *egressUDS `json:"uds,omitempty"`
}

type egressUDS struct {
	UDSName string `json:"udsName"`
}

// egressSelector returns the egress configuration of the API server: every connection into the workload cluster goes
// to the konnectivity server over its socket, and the connections to the control plane and to the etcd cluster go
// directly (CP-171).
func egressSelector() ([]byte, error) {
	return yaml.Marshal(egressSelectorConfiguration{
		APIVersion: "apiserver.k8s.io/v1beta1",
		Kind:       "EgressSelectorConfiguration",
		EgressSelections: []egressSelection{
			{
				Name: "cluster",
				Connection: egressConnection{
					ProxyProtocol: "GRPC",
					Transport:     &egressTransport{UDS: &egressUDS{UDSName: konnectivitySocket}},
				},
			},
			{Name: "controlplane", Connection: egressConnection{ProxyProtocol: "Direct"}},
			{Name: "etcd", Connection: egressConnection{ProxyProtocol: "Direct"}},
		},
	})
}

// reconcileEgressSelector writes the Secret <name>-egress-selector with the egress configuration of the API server,
// and keeps it as the operator writes it. The operator has no permission on the ConfigMaps of the management
// cluster, so the configuration is in a Secret, although it holds no secret.
func (r *Reconciler) reconcileEgressSelector(ctx context.Context, obj client.Object) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEgressSelector")
	defer span.End()

	name := obj.GetName() + egressSelectorSuffix
	var current corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &current)
	switch {
	case err == nil:
		if err := k8s_object.CheckOwned("Secret", &current, obj); err != nil {
			return err
		}
	case client.IgnoreNotFound(err) != nil:
		return fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}
	configuration, err := egressSelector()
	if err != nil {
		return fmt.Errorf("unable to write the egress configuration: %w", err)
	}
	if err := r.Apply(ctx,
		corev1ac.Secret(name, obj.GetNamespace()).
			WithOwnerReferences(ownerReference(obj)).
			WithType(corev1.SecretTypeOpaque).
			WithData(map[string][]byte{egressSelectorKey: configuration}),
		client.FieldOwner(ReconcilerFieldManager),
		client.ForceOwnership,
	); err != nil {
		return fmt.Errorf("unable to apply the Secret %s: %w", name, err)
	}
	return nil
}

// konnectivityServer returns the konnectivity server that runs next to each replica of the API server of a
// control plane (CP-171). It accepts agents on konnectivityPort with the serving certificate of the API server, checks
// their tokens with the kubeconfig of CP-170 (CP-172), keeps a Lease in kube-system of the workload cluster so that
// the agents count the servers (CP-174), and serves the API server on a Unix socket in an emptyDir that both
// containers mount. It has no readiness probe, so that whether a replica is ready stays the API server's (CP-171).
func konnectivityServer(
	serving, kubeconfig secretVolume,
	socket *corev1ac.VolumeMountApplyConfiguration,
) *corev1ac.ContainerApplyConfiguration {
	container := corev1ac.Container().
		WithName(konnectivityServerContainer).
		WithImage(konnectivityServerImage).
		WithCommand(
			"/proxy-server",
			"--logtostderr=true",
			"--mode=grpc",
			"--uds-name="+konnectivitySocket,
			"--delete-existing-uds-file=true",
			"--server-port=0",
			fmt.Sprintf("--agent-port=%d", konnectivityPort),
			"--cluster-cert="+serving.file(corev1.TLSCertKey),
			"--cluster-key="+serving.file(corev1.TLSPrivateKeyKey),
			"--admin-bind-address=127.0.0.1",
			fmt.Sprintf("--admin-port=%d", konnectivityAdminPort),
			fmt.Sprintf("--health-port=%d", konnectivityHealthPort),
			"--agent-namespace=kube-system",
			"--agent-service-account="+agentName,
			"--authentication-audience="+konnectivityAudience,
			"--kubeconfig="+kubeconfig.file(kubeconfigKey),
			// Each server keeps a Lease, and the agents count them, so that a change of spec.replicas changes
			// nothing of the Pods of the API server (CP-174). The agents ignore the static count of the servers.
			"--enable-lease-controller",
			"--lease-namespace=kube-system",
			"--lease-label="+konnectivityLeaseLabel,
			"--server-count=1",
			// A connection to the address of a node goes through the agent of that node, and any other through any
			// agent (CP-175).
			"--proxy-strategies=destHost,default",
		).
		WithPorts(corev1ac.ContainerPort().WithName(konnectivityPortName).WithContainerPort(konnectivityPort)).
		WithLivenessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().
				WithPath("/healthz").
				WithPort(intstr.FromInt32(konnectivityHealthPort))).
			WithPeriodSeconds(10).
			WithTimeoutSeconds(5).
			WithFailureThreshold(3)).
		WithResources(corev1ac.ResourceRequirements().WithRequests(corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("32Mi"),
		})).
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithReadOnlyRootFilesystem(true).
			WithCapabilities(corev1ac.Capabilities().WithDrop("ALL"))).
		WithVolumeMounts(socket)
	for _, v := range []secretVolume{serving, kubeconfig} {
		_, mount := v.apply()
		container.WithVolumeMounts(mount)
	}
	return container
}
