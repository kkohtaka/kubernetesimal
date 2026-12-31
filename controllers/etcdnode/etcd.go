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
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/net/failure"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// membershipRetryDelay is how long the operator waits before it tries again a change of the membership that etcd
// refused for now (ETCD-152).
const membershipRetryDelay = 5 * time.Second

// newRefusedForNowError turns a change of the membership that etcd refused for now into an error that is tried again
// within membershipRetryDelay, and that is not logged as an error (ETCD-152).
func newRefusedForNowError(err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for etcd to accept a change of the membership").
		Wrap(err).
		WithDelay(membershipRetryDelay)
}

// newUnreachableError turns a failure to connect to the machine of a member into an error that is tried again.
func newUnreachableError(err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for an SSH port of an etcd member prepared").
		Wrap(err).
		WithDelay(5 * time.Second)
}

func provisionEtcdMember(
	ctx context.Context,
	c client.Client,
	reader client.Reader,
	runner CommandRunner,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	tls *memberTLS,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "provisionEtcdMember")
	defer span.End()

	if err := waitForRunningMachine(ctx, c, obj, status); err != nil {
		return err
	}
	version, checksum, err := pinnedRelease(spec)
	if err != nil {
		return err
	}
	target, err := sshTargetOf(ctx, c, obj, spec, status)
	if err != nil {
		return err
	}
	token, err := initialClusterToken(ctx, c, obj, spec)
	if err != nil {
		return err
	}

	// The name of a member is the name of its Service.
	name := newPeerServiceName(obj)
	peerURL := peerURLOf(tls.address)
	setup := &memberSetup{
		Name:                name,
		Address:             tls.address,
		Version:             version,
		Checksum:            checksum,
		InitialClusterToken: token,
		TLS:                 tls,
		DataDisk:            spec.DataDisk != nil,
	}
	newCluster, err := startsNewCluster(ctx, reader, obj, spec)
	if err != nil {
		return err
	}
	if newCluster {
		// The first member starts a new cluster of its own, and nothing is asked of etcd (ETCD-150).
		setup.InitialClusterState = initialClusterStateNew
		setup.InitialCluster = name + "=" + peerURL
	} else {
		initialCluster, started, err := addLearner(ctx, c, etcd, obj, spec, status, name, peerURL)
		if err != nil {
			return err
		}
		setup.InitialClusterState = initialClusterStateExisting
		setup.InitialCluster = initialCluster
		// A member that the member list shows under its name has started, and its data is on its data disk
		// (decision 54).
		setup.ExpectData = started && setup.DataDisk
	}

	if err := runSetupScript(ctx, runner, target, setup); err != nil {
		return err
	}

	if newCluster {
		recordFirstMemberID(ctx, c, etcd, obj, spec, status, tls.address)
	} else {
		// The member is set up only once it is a voting member (ETCD-151).
		if err := promoteLearner(ctx, c, etcd, obj, spec, peerURL); err != nil {
			return err
		}
	}
	return nil
}

// startsNewCluster reports whether the etcd of a member starts as a new cluster: only for a first member, and only
// while no other EtcdNode of its cluster is recorded as set up, whether or not that one is being deleted (ETCD-155).
// Otherwise the member joins the cluster as every other member does (ETCD-151). The EtcdNodes are read with a reader
// of the API server, since a cache that is behind would allow what the check is there to forbid (decision 79).
func startsNewCluster(
	ctx context.Context,
	reader client.Reader,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (bool, error) {
	if !spec.AsFirstNode {
		return false, nil
	}
	others, err := otherMembersExist(ctx, reader, obj)
	if err != nil {
		return false, err
	}
	return !others, nil
}

// waitForRunningMachine returns a RequeueError until the virtual machine of a member runs.
func waitForRunningMachine(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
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
	return nil
}

// pinnedRelease returns the etcd version of a member and the checksum that the operator pins for its archive. A
// version without a pinned checksum is not installed, and the member is not set up (ETCD-142). The schema rejects such
// a version, but an earlier version of the operator accepted one.
func pinnedRelease(spec *kubernetesimalv1alpha1.EtcdNodeSpec) (string, string, error) {
	version := spec.Version
	if version == "" {
		version = defaultEtcdVersion
	}
	checksum, ok := etcdrelease.Checksum(version)
	if !ok {
		return "", "", fmt.Errorf("unable to set up an etcd member of the version %s, which has no pinned checksum",
			version)
	}
	return version, checksum, nil
}

// sshTarget is how the operator logs in to the machine of a member.
type sshTarget struct {
	user       string
	privateKey []byte
	hostKey    []byte
	address    string
	port       int
}

// sshTargetOf returns how the operator logs in to the machine of a member: through the cluster address of its peer
// Service, with the SSH private key of the cluster, as the login user, accepting only the host key of the member.
func sshTargetOf(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*sshTarget, error) {
	privateKey, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		&spec.SSHPrivateKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for an SSH private key prepared").Wrap(err)
		}
		return nil, err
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
			return nil, errors.NewRequeueError("waiting for the etcd Service prepared").Wrap(err)
		}
		return nil, err
	}
	if peerService.Spec.ClusterIP == "" {
		return nil, errors.NewRequeueError("waiting for a cluster IP of the etcd Service prepared").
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
		return nil, errors.NewRequeueError("waiting for an SSH port of the etcd peer Service prepared")
	}

	// The Secret is created before the virtual machine, and never again (ETCD-093). Without it, no server can be told
	// from the member's, so the operator does not log in.
	hostKey, err := getHostPublicKey(ctx, c, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf(
				"unable to log in to the etcd member, since the Secret %s of its SSH host key does not exist",
				newHostKeySecretName(obj))
		}
		return nil, fmt.Errorf("unable to get the SSH host key: %w", err)
	}

	// The user that the cloud-config of the member set up: the login user, or fedora for an earlier member (ETCD-121,
	// ETCD-124).
	user, err := getLoginUser(ctx, c, obj)
	if err != nil {
		return nil, fmt.Errorf("unable to tell which user to log in to the etcd member as: %w", err)
	}
	return &sshTarget{
		user:       user,
		privateKey: privateKey,
		hostKey:    hostKey,
		address:    peerService.Spec.ClusterIP,
		port:       int(port),
	}, nil
}

// initialClusterToken returns the initial-cluster-token of the cluster of a member: the UID of its Etcd object, which
// keeps two clusters apart that start from the same configuration. An EtcdNode whose labels name no Etcd object uses
// the name of the cluster Service.
func initialClusterToken(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (string, error) {
	name, ok := membership.EtcdName(obj)
	if !ok {
		return spec.ServiceRef.Name, nil
	}
	var e kubernetesimalv1alpha1.Etcd
	if err := c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &e); err != nil {
		if apierrors.IsNotFound(err) {
			return "", errors.NewRequeueError("waiting for the Etcd object of the member").Wrap(err)
		}
		return "", fmt.Errorf("unable to get the Etcd object %s/%s: %w", obj.GetNamespace(), name, err)
	}
	return string(e.UID), nil
}

// clusterClient returns the address of the cluster Service of a member and the TLS configuration with which the
// operator talks to the cluster through it.
func clusterClient(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (string, *tls.Config, error) {
	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), serviceNameEtcd, &spec.ServiceRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil, errors.NewRequeueError("waiting for the etcd cluster Service prepared").Wrap(err)
		}
		return "", nil, fmt.Errorf("unable to get an etcd address from the cluster Service: %w", err)
	}
	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, spec.ServiceRef.Name))
	if err != nil {
		return "", nil, err
	}
	return address, tlsConfig, nil
}

// findByPeerURL returns the entry of the member list that has a peer URL, or nil.
func findByPeerURL(members []etcdclient.Member, peerURL string) *etcdclient.Member {
	for i := range members {
		member := &members[i]
		if slices.Contains(member.PeerURLs, peerURL) {
			return member
		}
	}
	return nil
}

// addLearner adds a member to the member list of its cluster as a learner with its peer URL, through the cluster
// Service, unless the member list has an entry for it already, which an earlier pass added (ETCD-145, ETCD-151). The
// entry is found by the identifier that the status of the member records, then by its name, then by its peer URL
// (decision 53), and when the virtual machine of the member was created again with another address, its peer URL is
// changed to the one of the new address (ETCD-176). The identifier of the entry is recorded in the status. It returns
// the value of initial-cluster for the member: every entry that etcd returned under its name and peer URLs, and the
// member under its own name; and whether the member list shows the member under its name, as a member that has
// started (decision 54).
func addLearner(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	name, peerURL string,
) (string, bool, error) {
	logger := log.FromContext(ctx)

	address, tlsConfig, err := clusterClient(ctx, c, obj, spec)
	if err != nil {
		return "", false, err
	}
	members, err := etcd.MemberList(ctx, address, tlsConfig)
	if err != nil {
		return "", false, newClusterUnreachableError(actionAdd, err)
	}
	entry := findMember(members, status.MemberID, name, peerURL)
	if entry == nil {
		members, err = etcd.MemberAddAsLearner(ctx, address, tlsConfig, []string{peerURL})
		if err != nil {
			if etcdclient.IsRefusedForNow(err) {
				return "", false, newRefusedForNowError(err)
			}
			return "", false, newClusterUnreachableError(actionAdd, err)
		}
		logger.Info("An etcd member was added to its cluster as a learner.", "member", name, "peerURL", peerURL)
		entry = findByPeerURL(members, peerURL)
		if entry == nil {
			return "", false, fmt.Errorf("the etcd cluster does not list the learner with the peer URL %s that it "+
				"added", peerURL)
		}
	} else if !hasOnlyPeerURL(entry, peerURL) {
		if err := etcd.MemberUpdate(ctx, address, tlsConfig, entry.ID, []string{peerURL}); err != nil {
			if etcdclient.IsRefusedForNow(err) {
				return "", false, newRefusedForNowError(err)
			}
			return "", false, newClusterUnreachableError(actionChangePeerURL, err)
		}
		logger.Info("The peer URL of an etcd member that has not started was changed to its new address.",
			"member", name, "peerURL", peerURL)
		entry.PeerURLs = []string{peerURL}
	}
	status.MemberID = formatMemberID(entry.ID)
	started := entry.Name != ""
	entryID := entry.ID

	var entries []string
	for _, member := range members {
		memberName := member.Name
		if member.ID == entryID {
			memberName = name
		} else if memberName == "" {
			// Members are added one at a time, so only the member itself can be an entry without a name.
			return "", false, fmt.Errorf("the etcd cluster lists a member %x that has not started, with the peer "+
				"URLs %v", member.ID, member.PeerURLs)
		}
		for _, url := range member.PeerURLs {
			entries = append(entries, memberName+"="+url)
		}
	}
	return strings.Join(entries, ","), started, nil
}

// promoteLearner promotes a member that is a learner to a voting member, through the cluster Service (ETCD-151). It
// returns a RequeueError while etcd refuses the promotion for now (ETCD-152), and nil once the member list shows a
// voting member.
func promoteLearner(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	peerURL string,
) error {
	address, tlsConfig, err := clusterClient(ctx, c, obj, spec)
	if err != nil {
		return err
	}
	members, err := etcd.MemberList(ctx, address, tlsConfig)
	if err != nil {
		return newClusterUnreachableError(actionPromote, err)
	}
	member := findByPeerURL(members, peerURL)
	if member == nil {
		return fmt.Errorf("the etcd cluster does not list a member with the peer URL %s", peerURL)
	}
	if !member.IsLearner {
		return nil
	}
	if err := etcd.MemberPromote(ctx, address, tlsConfig, member.ID); err != nil {
		if etcdclient.IsRefusedForNow(err) {
			return newRefusedForNowError(err)
		}
		return newClusterUnreachableError(actionPromote, err)
	}
	log.FromContext(ctx).Info("An etcd learner was promoted to a voting member.", "member", member.Name)
	return nil
}

// probeEtcdMember reports whether a member is ready, and, when it is not, why, in words that stay the same while the
// cause stays the same (ETCD-115). With an error, the reason is the message for the condition Ready, or nothing when
// the error itself is. It makes one health check, after reading what it needs for it (memberHealthTarget).
func probeEtcdMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (bool, string, error) {
	target, why, err := memberHealthTarget(ctx, c, obj, spec, status)
	if err != nil {
		return false, why, err
	}
	return checkMemberHealth(ctx, etcd, target)
}

// healthTarget is where and how the operator asks a member for its health: the address of its Service, and the TLS
// configuration built from the Secrets.
type healthTarget struct {
	address   string
	tlsConfig *tls.Config
}

// memberHealthTarget reads what a health check of a member needs from the management cluster: the address from the
// Service of the member and the TLS configuration from the Secrets. When it cannot, the member is not ready without a
// health check (ETCD-253), and it returns the message for the condition Ready, or nothing when the error itself is.
func memberHealthTarget(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (healthTarget, string, error) {
	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), "etcd", status.PeerServiceRef)
	if err != nil {
		return healthTarget{}, whyNoAddress(err, status.PeerServiceRef.Name),
			fmt.Errorf("unable to get an etcd address from a peer Service: %w", err)
	}

	// The member's Service has the name of the member.
	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, status.PeerServiceRef.Name))
	if err != nil {
		return healthTarget{}, whyNoTLSConfig(err, spec), err
	}
	return healthTarget{address: address, tlsConfig: tlsConfig}, "", nil
}

// checkMemberHealth makes the health check of a member (the term "health check"): /health, and then the status
// request that tells whether the member is a learner. It reports whether the member is ready, and, when it is not,
// why, as probeEtcdMember does.
func checkMemberHealth(ctx context.Context, etcd etcdclient.Interface, target healthTarget) (bool, string, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "checkMemberHealth")
	defer span.End()

	healthy, why, err := etcd.Health(ctx, target.address, target.tlsConfig)
	if err != nil || !healthy {
		return healthy, why, err
	}
	// A learner answers a health check, but it does not count for the quorum, so it is not ready (the term "ready").
	learner, err := etcd.Learner(ctx, "https://"+target.address, target.tlsConfig)
	if err != nil {
		// The error of gRPC holds the port of the operator's end of the connection, so the message has only its
		// cause, and the error goes to the log.
		return false, "unable to tell whether the etcd member is a learner: " + failure.Describe(err),
			fmt.Errorf("unable to tell whether the etcd member is a learner: %w", err)
	}
	if learner {
		return false, errMemberIsLearner.Error(), errMemberIsLearner
	}
	return true, "", nil
}

// whyNoAddress says why the address of a member cannot be read from its Service, without the error of the API server,
// whose text may change from one probe to the next (ETCD-115).
func whyNoAddress(err error, service string) string {
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Sprintf("the Service %s of the member does not exist", service)
	case isAPIError(err):
		return fmt.Sprintf("the Service %s of the member cannot be read", service)
	default:
		return fmt.Sprintf("the Service %s of the member has no port named etcd", service)
	}
}

// whyNoTLSConfig says why the TLS configuration for probing a member cannot be made, from the fixed words with which
// clientTLSConfig says which step failed, without the error of the API server, and without anything that the Secrets
// hold (ETCD-115).
func whyNoTLSConfig(err error, spec *kubernetesimalv1alpha1.EtcdNodeSpec) string {
	text := err.Error()
	var what, holder string
	switch {
	case strings.Contains(text, "unable to load a client"):
		return "the CA certificate, the client certificate, or its private key cannot be loaded for probing the member"
	case strings.Contains(text, "client private key"):
		what, holder = "the client private key", spec.ClientPrivateKeyRef.Name
	case strings.Contains(text, "client certificate"):
		what, holder = "the client certificate", spec.ClientCertificateRef.Name
	case strings.Contains(text, "CA certificate"):
		what, holder = "the CA certificate", spec.CACertificateRef.Name
	default:
		return "the Secrets for probing the member cannot be read"
	}
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("%s for probing the member cannot be read: the Secret %s does not exist", what, holder)
	}
	return fmt.Sprintf("%s for probing the member cannot be read from the Secret %s", what, holder)
}

// isAPIError reports whether an error is one of the API server.
func isAPIError(err error) bool {
	var apiStatus apierrors.APIStatus
	return stderrors.As(err, &apiStatus)
}

// errMemberIsLearner says that a member that answers a health check is a learner, which is not ready.
var errMemberIsLearner = stderrors.New("the etcd member is a learner, not a voting member")

// What the operator asks of the etcd cluster through the cluster Service, in the words of the message of an error
// that newClusterUnreachableError returns.
const (
	actionAdd           = "add the member"
	actionPromote       = "promote the member"
	actionChangePeerURL = "change the peer URL of the member"
	actionRemove        = "remove the member"
	actionAnswer        = "answer"
)

// newClusterUnreachableError turns a failure of the etcd cluster to answer, while the operator asks it for an action,
// into an error that is tried again and whose message says what the operator was doing.
func newClusterUnreachableError(action string, err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for the etcd cluster to " + action).
		Wrap(err).
		WithDelay(5 * time.Second)
}

func finalizeEtcdMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	_ CommandRunner,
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
		// The member may have been added as a learner, whose etcd may or may not have started.
		if err := removeMemberNotSetUp(ctx, c, etcd, obj, spec); err != nil {
			return status.WithMemberFinalized(obj.GetGeneration(), false, err.Error()), err
		}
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
	} else if err := removeEtcdMember(ctx, c, etcd, nil, obj, spec, status); err != nil {
		return status.WithMemberFinalized(obj.GetGeneration(), false, err.Error()), err
	}

	logger.Info("An etcd member was finalized successfully.")
	return status.WithMemberFinalized(obj.GetGeneration(), true, ""), nil
}

// otherMembersExist reports whether another EtcdNode of the cluster of an EtcdNode has been provisioned, so that its
// member has joined the cluster, whether or not that one is being deleted. An EtcdNode whose labels name no Etcd
// object is taken to have other members. It reads with the reader that it is given: the setup of a first member gives
// it one of the API server (ETCD-155).
func otherMembersExist(ctx context.Context, c client.Reader, obj client.Object) (bool, error) {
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
	_ CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	_ *kubernetesimalv1alpha1.EtcdNodeStatus,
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
		return newClusterUnreachableError(actionRemove, err)
	}
	// A member is named after its peer Service in the member list (ETCD-140), as the members that an earlier version
	// set up were named, so both are found by that name (ETCD-163).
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
			if etcdclient.IsRefusedForNow(err) {
				return newRefusedForNowError(err)
			}
			return newClusterUnreachableError(actionRemove, err)
		}
		logger.Info("An etcd member was removed from its cluster.", "member", name)
		return nil
	}
	logger.Info("Skip removing an etcd member since its cluster does not list it.", "member", name)
	return nil
}

// removeMemberNotSetUp removes the entry of a member that the operator did not record as set up from the member list
// of its cluster, as it was added as a learner before its setup. An entry under the name of the member, whose etcd
// started, is removed as removeEtcdMember removes it. An entry without a name, whose etcd has not started, is removed
// when its peer URL is exactly the one of the address in the peer certificate of the member, and the peer certificate
// of no other member names that address. A member whose Secret member-tls-<member> does not exist, is not owned, or
// names no address was never added, and nothing is removed for it. Nor is anything removed while no other member of
// the cluster has been set up, since there is no cluster to remove it from.
//
// This is how an entry without a name is taken out (ETCD-153). A member that the operator recorded as set up has
// started, so removeEtcdMember finds it by its name.
func removeMemberNotSetUp(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) error {
	logger := log.FromContext(ctx)

	var secret corev1.Secret
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: newMemberTLSSecretName(obj)},
		&secret,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to get the Secret of the certificates of the etcd member: %w", err)
	}
	if !metav1.IsControlledBy(&secret, obj) {
		return nil
	}
	address := peerAddressOf(secret.Data[memberTLSPeerCertificateKey])
	if address == "" {
		return nil
	}
	remain, err := otherMembersExist(ctx, c, obj)
	if err != nil || !remain {
		return err
	}

	cluster, tlsConfig, err := clusterClient(ctx, c, obj, spec)
	if err != nil {
		return err
	}
	members, err := etcd.MemberList(ctx, cluster, tlsConfig)
	if err != nil {
		return newClusterUnreachableError(actionRemove, err)
	}
	name := newPeerServiceName(obj)
	for _, member := range members {
		if member.Name == name {
			return removeEtcdMember(ctx, c, etcd, nil, obj, spec, nil)
		}
	}

	if shared, err := addressOfAnotherMember(ctx, c, obj, address); err != nil || shared {
		// The entry with the peer URL may be that other member's.
		return err
	}
	peerURL := peerURLOf(address)
	learner := findByPeerURL(members, peerURL)
	if learner == nil || learner.Name != "" || len(learner.PeerURLs) != 1 {
		return nil
	}
	if err := etcd.MemberRemove(ctx, cluster, tlsConfig, learner.ID); err != nil {
		if etcdclient.IsRefusedForNow(err) {
			return newRefusedForNowError(err)
		}
		return newClusterUnreachableError(actionRemove, err)
	}
	logger.Info("A learner whose etcd had not started was removed from its cluster.", "peerURL", peerURL)
	return nil
}

// addressOfAnotherMember reports whether the peer certificate of another member of the namespace of an EtcdNode names
// an address, as it does when that member got the address after this one had it.
func addressOfAnotherMember(ctx context.Context, c client.Client, obj client.Object, address string) (bool, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := c.List(ctx, &nodes, client.InNamespace(obj.GetNamespace())); err != nil {
		return false, fmt.Errorf("unable to list the EtcdNodes of the namespace %s: %w", obj.GetNamespace(), err)
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if node.UID == obj.GetUID() {
			continue
		}
		var secret corev1.Secret
		if err := c.Get(
			ctx,
			types.NamespacedName{Namespace: node.Namespace, Name: newMemberTLSSecretName(node)},
			&secret,
		); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return false, fmt.Errorf("unable to get the Secret of the certificates of the etcd member %s: %w",
				node.Name, err)
		}
		if peerAddressOf(secret.Data[memberTLSPeerCertificateKey]) == address {
			return true, nil
		}
	}
	return false, nil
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
