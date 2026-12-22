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

package etcdnode

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	stderrors "errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

const (
	startClusterCommand = "sudo /opt/bin/start-cluster.sh"
	joinClusterCommand  = "sudo /opt/bin/join-cluster.sh"
	leaveClusterCommand = "sudo /opt/bin/leave-cluster.sh"
)

// newUnreachableError turns a failure to connect to the machine of a member into an error that is tried again.
func newUnreachableError(err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for an SSH port of an etcd member prepared").
		Wrap(err).
		WithDelay(5 * time.Second)
}

func provisionEtcdMember(
	ctx context.Context,
	c client.Client,
	runner CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "provisionEtcdMember")
	defer span.End()

	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(
		ctx,
		types.NamespacedName{
			Namespace: obj.GetNamespace(),
			Name:      status.VirtualMachineInstanceRef.Name,
		},
		&vmi,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return errors.NewRequeueError("waiting for a VirtualMachineInstance prepared").Wrap(err)
		}
		return fmt.Errorf(
			"unable to get a VirtualMachineInstance %s/%s: %w", obj.GetNamespace(), status.VirtualMachineInstanceRef.Name, err)
	}
	if vmi.Status.Phase != kubevirtv1.Running {
		return errors.NewRequeueError("waiting for a VirtualMachineInstance become running")
	}

	privateKey, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		&spec.SSHPrivateKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return errors.NewRequeueError("waiting for an SSH private key prepared").Wrap(err)
		}
		return err
	}

	var peerService corev1.Service
	if err := c.Get(
		ctx,
		types.NamespacedName{
			Namespace: obj.GetNamespace(),
			Name:      status.PeerServiceRef.Name,
		},
		&peerService,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return errors.NewRequeueError("waiting for the etcd Service prepared").Wrap(err)
		}
		return err
	}
	if peerService.Spec.ClusterIP == "" {
		return errors.NewRequeueError("waiting for a cluster IP of the etcd Service prepared").
			Wrap(err).
			WithDelay(5 * time.Second)
	}
	var port int32
	for i := range peerService.Spec.Ports {
		if peerService.Spec.Ports[i].Name == serviceNameSSH {
			port = peerService.Spec.Ports[i].Port
			break
		}
	}
	if port == 0 {
		return errors.NewRequeueError("waiting for an SSH port of the etcd peer Service prepared").Wrap(err)
	}

	// The Secret is created before the virtual machine, and never again (ETCD-093). Without it, no server can be told
	// from the member's, so the operator does not log in.
	hostKey, err := getHostPublicKey(ctx, c, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("unable to log in to the etcd member, since the Secret %s of its SSH host key does not exist",
				newHostKeySecretName(obj))
		}
		return fmt.Errorf("unable to get the SSH host key: %w", err)
	}

	// The user that the cloud-config of the member set up: the login user, or fedora for an earlier member (ETCD-121,
	// ETCD-124).
	user, err := getLoginUser(ctx, c, obj)
	if err != nil {
		return fmt.Errorf("unable to tell which user to log in to the etcd member as: %w", err)
	}

	command := joinClusterCommand
	if spec.AsFirstNode {
		command = startClusterCommand
	}
	if err := runner.Run(ctx, user, privateKey, hostKey, peerService.Spec.ClusterIP, int(port), command); err != nil {
		// A server that does not prove the host key of the member is not the member's (ETCD-092), and its
		// *ssh.HostKeyError is not a ConnectError: it is logged as an error and tried again, unlike a machine that
		// does not answer yet, which is waited for quietly.
		var connectErr *ssh.ConnectError
		if stderrors.As(err, &connectErr) {
			return newUnreachableError(err)
		}
		return err
	}

	return nil
}

func probeEtcdMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (bool, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "probeEtcdMember")
	defer span.End()

	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), "etcd", status.PeerServiceRef)
	if err != nil {
		return false, fmt.Errorf("unable to get an etcd address from a peer Service: %w", err)
	}

	// The member's Service has the name of the member.
	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, status.PeerServiceRef.Name))
	if err != nil {
		return false, err
	}

	return etcd.Health(ctx, address, tlsConfig)
}

// leaveTimeout is how long the operator lets the leave script run on the machine of a member that it removes. The
// member has left the cluster by then, so the script only stops etcd there, and a machine that does not finish it
// must not keep the member's virtual machine from being deleted.
const leaveTimeout = time.Minute

// newClusterUnreachableError turns a failure to remove a member through the cluster into an error that is tried
// again.
func newClusterUnreachableError(err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for the etcd cluster to remove the member").
		Wrap(err).
		WithDelay(5 * time.Second)
}

func finalizeEtcdMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	runner CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeEtcdMember")
	defer span.End()
	logger := log.FromContext(ctx)

	if status.IsMemberFinalized() {
		logger.V(4).Info("An etcd member is already finalized.")
		return status, nil
	}

	if !status.IsProvisioned() {
		logger.V(4).Info("Skip finalizing an etcd member since an etcd member was not provisioned")
		return status, nil
	}

	// The member is removed through the members that remain, so that a member whose machine does not answer, or is
	// gone, is removed as well. When no member remains, there is nothing to remove it through, and etcd does not
	// remove its last member anyway: that happens to the first member of a new cluster, which is replaced before
	// another member has joined.
	remain, err := otherMembersExist(ctx, c, obj)
	if err != nil {
		return status, err
	}
	if !remain {
		logger.Info("Skip removing an etcd member through its cluster since no other member remains.")
	} else if err := removeEtcdMember(ctx, c, etcd, obj, spec); err != nil {
		return status.WithMemberFinalized(obj.GetGeneration(), false, err.Error()), err
	}

	runLeaveScript(ctx, c, runner, obj, spec, status)

	logger.Info("An etcd member was finalized successfully.")
	return status.WithMemberFinalized(obj.GetGeneration(), true, ""), nil
}

// otherMembersExist reports whether another EtcdNode of the cluster of an EtcdNode has been provisioned, so that its
// member has joined the cluster. An EtcdNode whose labels name no Etcd object is taken to have other members.
func otherMembersExist(ctx context.Context, c client.Client, obj client.Object) (bool, error) {
	name, ok := membership.EtcdName(obj)
	if !ok {
		return true, nil
	}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := c.List(
		ctx,
		&nodes,
		client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels(membership.Labels(name)),
	); err != nil {
		return false, fmt.Errorf("unable to list the EtcdNodes of the Etcd object %s/%s: %w", obj.GetNamespace(), name, err)
	}
	for i := range nodes.Items {
		if nodes.Items[i].UID != obj.GetUID() && nodes.Items[i].Status.IsProvisioned() {
			return true, nil
		}
	}
	return false, nil
}

// removeEtcdMember removes the member of an EtcdNode from its cluster, through the cluster Service. A member that the
// cluster does not list counts as removed. It returns a RequeueError while the cluster cannot be reached or does not
// remove the member.
func removeEtcdMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "removeEtcdMember")
	defer span.End()
	logger := log.FromContext(ctx)

	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), serviceNameEtcd, &spec.ServiceRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return errors.NewRequeueError("waiting for the etcd cluster Service prepared").Wrap(err)
		}
		return fmt.Errorf("unable to get an etcd address from the cluster Service: %w", err)
	}

	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, spec.ServiceRef.Name))
	if err != nil {
		return err
	}

	members, err := etcd.MemberList(ctx, address, tlsConfig)
	if err != nil {
		return newClusterUnreachableError(err)
	}
	// etcdadm names a member after its peer Service.
	name := newPeerServiceName(obj)
	for _, member := range members {
		if member.Name != name {
			continue
		}
		// The member is asked about the leadership at its own client URL, so its certificate is verified under its
		// own name, which is the name of its Service.
		memberTLSConfig := tlsConfig.Clone()
		memberTLSConfig.ServerName = serviceServerName(obj, member.Name)
		if err := handOverLeadership(ctx, etcd, members, member, memberTLSConfig); err != nil {
			return err
		}
		if err := etcd.MemberRemove(ctx, address, tlsConfig, member.ID); err != nil {
			return newClusterUnreachableError(err)
		}
		logger.Info("An etcd member was removed from its cluster.", "member", name)
		return nil
	}
	logger.Info("Skip removing an etcd member since its cluster does not list it.", "member", name)
	return nil
}

// handOverLeadership asks a member that is about to be removed, when it is the leader of its cluster, to hand the
// leadership to another member that has started. Removing the leader would leave the cluster without a leader until
// it elects another one, and no member answers a health check as ready in the meantime (ETCD-061).
//
// A member that does not answer is not asked, so that it can still be removed (ETCD-053): its cluster elects another
// leader without it. Nor is a member asked that has no other started member to hand the leadership to. It returns a
// RequeueError while the leader does not hand over the leadership, so that the member is kept and the removal is
// tried again.
func handOverLeadership(
	ctx context.Context,
	etcd etcdclient.Interface,
	members []etcdclient.Member,
	leaving etcdclient.Member,
	tlsConfig *tls.Config,
) error {
	logger := log.FromContext(ctx)

	if len(leaving.ClientURLs) == 0 {
		logger.Info("Skip handing over the leadership since the etcd member has not started.", "member", leaving.Name)
		return nil
	}
	clientURL := leaving.ClientURLs[0]
	leader, err := etcd.Leader(ctx, clientURL, tlsConfig)
	if err != nil {
		logger.Info("Skip handing over the leadership since the etcd member does not answer.",
			"member", leaving.Name, "reason", err.Error())
		return nil
	}
	if leader != leaving.ID {
		return nil
	}

	var errs []error
	for _, transferee := range members {
		if transferee.ID == leaving.ID || transferee.Name == "" {
			continue
		}
		if err := etcd.MoveLeader(ctx, clientURL, tlsConfig, transferee.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		logger.Info("An etcd member handed the leadership to another member.",
			"member", leaving.Name, "leader", transferee.Name)
		return nil
	}
	if len(errs) == 0 {
		logger.Info("Skip handing over the leadership since no other etcd member has started.", "member", leaving.Name)
		return nil
	}
	return errors.NewRequeueError("waiting for the etcd member to hand over the leadership").
		Wrap(stderrors.Join(errs...)).
		WithDelay(5 * time.Second)
}

// runLeaveScript runs the leave script on the machine of a member, which stops etcd there, when the machine is still
// there. The member has already left the cluster, so the script is a best effort: a failure is logged and ignored.
func runLeaveScript(
	ctx context.Context,
	c client.Client,
	runner CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) {
	logger := log.FromContext(ctx)

	if status.VirtualMachineInstanceRef == nil || status.PeerServiceRef == nil {
		logger.V(4).Info("Skip running the leave script since an etcd member has no VirtualMachineInstance")
		return
	}
	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.VirtualMachineInstanceRef.Name},
		&vmi,
	); err != nil {
		logger.Info("Skip running the leave script since the VirtualMachineInstance cannot be read.", "reason", err)
		return
	}

	privateKey, err := k8s_secret.GetValueFromSecretKeySelector(ctx, c, obj.GetNamespace(), &spec.SSHPrivateKeyRef)
	if err != nil {
		logger.Info("Skip running the leave script since the SSH private key cannot be read.", "reason", err)
		return
	}

	var peerService corev1.Service
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.PeerServiceRef.Name},
		&peerService,
	); err != nil {
		logger.Info("Skip running the leave script since the peer Service cannot be read.", "reason", err)
		return
	}
	var port int32
	for i := range peerService.Spec.Ports {
		if peerService.Spec.Ports[i].Name == serviceNameSSH {
			port = peerService.Spec.Ports[i].Port
			break
		}
	}

	hostKey, err := getHostPublicKey(ctx, c, obj)
	if err != nil {
		logger.Info("Skip running the leave script since the SSH host key cannot be read.", "reason", err)
		return
	}

	user, err := getLoginUser(ctx, c, obj)
	if err != nil {
		logger.Info("Skip running the leave script since the user data cannot be read.", "reason", err)
		return
	}

	leaveCtx, cancel := context.WithTimeout(ctx, leaveTimeout)
	defer cancel()
	if err := runner.Run(
		leaveCtx, user, privateKey, hostKey, peerService.Spec.ClusterIP, int(port), leaveClusterCommand,
	); err != nil {
		logger.Info("Ignore a failure of the leave script, since the etcd member has left its cluster.", "reason", err)
	}
}

// serviceServerName returns the name under which the certificate of a server behind a Service of the namespace of an
// object is verified.
func serviceServerName(obj client.Object, service string) string {
	return fmt.Sprintf("%s.%s.svc", service, obj.GetNamespace())
}

// clientTLSConfig returns the TLS configuration with which the operator talks to the etcd of a member or to its
// cluster: the client certificate, and the verification of the server's certificate against the certificate
// authority of the cluster alone, under a server name. It returns a RequeueError while one of the Secrets is not there
// yet.
func clientTLSConfig(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	serverName string,
) (*tls.Config, error) {
	caCertificate, err := k8s_secret.GetValueFromSecretKeySelector(ctx, c, obj.GetNamespace(), &spec.CACertificateRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for a CA certificate prepared").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get a CA certificate: %w", err)
	}

	// The authorities that the operating system trusts do not sign the certificates of members.
	rootCAs := x509.NewCertPool()
	if ok := rootCAs.AppendCertsFromPEM(caCertificate); !ok {
		return nil, fmt.Errorf("unable to load a client CA certificate from Secret")
	}

	clientCertificate, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx, c, obj.GetNamespace(), &spec.ClientCertificateRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for a client certificate prepared").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get a client certificate: %w", err)
	}

	clientPrivateKey, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx, c, obj.GetNamespace(), &spec.ClientPrivateKeyRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for a client private key prepared").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get a client private key: %w", err)
	}

	certificate, err := tls.X509KeyPair(clientCertificate, clientPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("unable to load a client certificate: %w", err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{
			certificate,
		},
		RootCAs:    rootCAs,
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}, nil
}
