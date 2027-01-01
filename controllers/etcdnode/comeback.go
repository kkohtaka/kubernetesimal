/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// setupExitNoData is the exit code with which the setup script says that the data disk of a member holds no data that
// it can use: no file system where data is expected, a file system other than ext4, or no data of etcd where data is
// expected (ETCD-173, ETCD-177).
const setupExitNoData = 3

// noDataRetryDelay is how long the operator waits before it sets up again a member whose data disk held no data that
// the setup script could use (ETCD-177).
const noDataRetryDelay = time.Minute

// exitStatusOf returns the status with which a command that ran on a machine exited, when err says that it ran and
// exited with a status other than zero.
func exitStatusOf(err error) (int, bool) {
	var exited interface{ ExitStatus() int }
	if stderrors.As(err, &exited) {
		return exited.ExitStatus(), true
	}
	return 0, false
}

// formatMemberID returns the identifier of an entry of a member list as status.memberID records it: in hexadecimal,
// as etcdctl prints it.
func formatMemberID(id uint64) string {
	return strconv.FormatUint(id, 16)
}

// findMember returns the entry of a member in a member list: the entry of the identifier that its status records,
// then the entry under its name, then the entry with its peer URL, or nil (decision 53).
func findMember(members []etcdclient.Member, memberID, name, peerURL string) *etcdclient.Member {
	if memberID != "" {
		for i := range members {
			if formatMemberID(members[i].ID) == memberID {
				return &members[i]
			}
		}
	}
	for i := range members {
		if members[i].Name == name {
			return &members[i]
		}
	}
	if peerURL != "" {
		return findByPeerURL(members, peerURL)
	}
	return nil
}

// hasOnlyPeerURL reports whether an entry of a member list has exactly one peer URL, and that is peerURL.
func hasOnlyPeerURL(member *etcdclient.Member, peerURL string) bool {
	return slices.Equal(member.PeerURLs, []string{peerURL})
}

// memberStarted reports whether a member has started, so that its data disk holds its data: once it is set up, or
// once the member list of its cluster shows it under its name (decision 54). The member list is asked only for a
// member that is not set up and that had a claim before, since a member that never had a claim never started with a
// data disk. A cluster that does not answer is waited for.
func memberStarted(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (bool, error) {
	if status.IsProvisioned() {
		return true, nil
	}
	if status.DataDiskRef == nil {
		return false, nil
	}
	address, tlsConfig, err := clusterClient(ctx, c, obj, spec)
	if err != nil {
		return false, err
	}
	members, err := etcd.MemberList(ctx, address, tlsConfig)
	if err != nil {
		return false, newClusterUnreachableError(actionAnswer, err)
	}
	name := newPeerServiceName(obj)
	for _, member := range members {
		if member.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// runSetupScript runs the setup script of a member on its virtual machine. A machine that does not answer is waited
// for quietly, and a data disk without data that the script can use is tried again after noDataRetryDelay, logged at
// the info level (ETCD-177). Any other failure is returned as it is.
func runSetupScript(ctx context.Context, runner CommandRunner, target *sshTarget, setup *memberSetup) error {
	script, err := renderSetupScript(setup)
	if err != nil {
		return err
	}
	err = runner.Run(
		ctx, target.user, target.privateKey, target.hostKey, target.address, target.port, setupCommand,
		bytes.NewReader(script),
	)
	if err == nil {
		return nil
	}
	// A server that does not prove the host key of the member is not the member's (ETCD-092), and its
	// *ssh.HostKeyError is not a ConnectError: it is logged as an error and tried again, unlike a machine that does
	// not answer yet, which is waited for quietly.
	var connectErr *ssh.ConnectError
	if stderrors.As(err, &connectErr) {
		return newUnreachableError(err)
	}
	if code, ok := exitStatusOf(err); ok && code == setupExitNoData {
		log.FromContext(ctx).Info("An etcd member is not set up, since its data disk holds no data that it can use.",
			"member", setup.Name, "expectData", setup.ExpectData, "reason", err.Error())
		return errors.NewRequeueError("waiting for the data disk of an etcd member to hold data that it can use").
			Wrap(err).
			WithDelay(noDataRetryDelay)
	}
	return err
}

// comeBackEtcdMember sets up again a member with a data disk whose virtual machine was created again after it had
// been set up (ETCD-174). Its entry in the member list is kept: it is found by the identifier that the status records,
// or by its name, and its peer URL is changed to the one of its new address (ETCD-175). The change goes through the
// cluster Service before the setup when the cluster answers, and otherwise to the member itself at its new address
// right after the setup, as for the only member of a cluster (decision 52). The setup script expects data on the data
// disk (ETCD-177), and is given the configuration of a member that joins, which etcd ignores, since its data
// directory holds data.
func comeBackEtcdMember(
	ctx context.Context,
	c client.Client,
	runner CommandRunner,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	tls *memberTLS,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "comeBackEtcdMember")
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

	name := newPeerServiceName(obj)
	peerURL := peerURLOf(tls.address)
	initialCluster, updated, err := updatePeerURLThroughCluster(ctx, c, etcd, obj, spec, status, name, peerURL)
	if err != nil {
		return err
	}
	if err := runSetupScript(ctx, runner, target, &memberSetup{
		Name:                name,
		Address:             tls.address,
		Version:             version,
		Checksum:            checksum,
		InitialCluster:      initialCluster,
		InitialClusterState: initialClusterStateExisting,
		InitialClusterToken: token,
		TLS:                 tls,
		DataDisk:            true,
		ExpectData:          true,
		Memory:              spec.VirtualMachine.Size().Memory,
	}); err != nil {
		return err
	}
	if !updated {
		return updatePeerURLAtMember(ctx, c, etcd, obj, spec, status, name, tls.address)
	}
	return nil
}

// updatePeerURLThroughCluster changes the peer URL of the entry of a member that comes back through the cluster
// Service, when the cluster answers, and records the identifier of the entry. It returns the value of initial-cluster
// for the member, and whether the entry has the peer URL now. A cluster that does not answer or refuses the change
// is no error: the change is then made at the member after its setup.
func updatePeerURLThroughCluster(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	name, peerURL string,
) (string, bool, error) {
	logger := log.FromContext(ctx)
	alone := name + "=" + peerURL

	address, tlsConfig, err := clusterClient(ctx, c, obj, spec)
	if err != nil {
		return "", false, err
	}
	members, err := etcd.MemberList(ctx, address, tlsConfig)
	if err != nil {
		logger.Info("The etcd cluster does not answer through its Service, so the peer URL of the member that "+
			"comes back is changed after its setup.", "member", name, "reason", err.Error())
		return alone, false, nil
	}
	member := findMember(members, status.MemberID, name, "")
	if member == nil {
		return "", false, fmt.Errorf("the etcd cluster does not list the member %s that comes back", name)
	}
	status.MemberID = formatMemberID(member.ID)
	updated := hasOnlyPeerURL(member, peerURL)
	if !updated {
		if err := etcd.MemberUpdate(ctx, address, tlsConfig, member.ID, []string{peerURL}); err != nil {
			logger.Info("The etcd cluster did not change the peer URL of the member that comes back, so it is "+
				"changed after its setup.", "member", name, "reason", err.Error())
		} else {
			logger.Info("The peer URL of an etcd member that comes back was changed through its cluster.",
				"member", name, "peerURL", peerURL)
			updated = true
		}
	}

	var entries []string
	for _, m := range members {
		switch {
		case m.ID == member.ID:
			entries = append(entries, alone)
		case m.Name == "":
			// A member that has not started yet; etcd ignores initial-cluster for a member with data anyway.
			continue
		default:
			for _, url := range m.PeerURLs {
				entries = append(entries, m.Name+"="+url)
			}
		}
	}
	return strings.Join(entries, ","), updated, nil
}

// updatePeerURLAtMember changes the peer URL of the entry of a member that came back to the one of its new address,
// at the member itself, at the client URL of its new address, with the server name of ETCD-018. It records the
// identifier of the entry, and returns a RequeueError while the member does not answer or refuses the change for now.
func updatePeerURLAtMember(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	name, address string,
) error {
	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, name))
	if err != nil {
		return err
	}
	at := net.JoinHostPort(address, "2379")
	peerURL := peerURLOf(address)
	members, err := etcd.MemberList(ctx, at, tlsConfig)
	if err != nil {
		return newMemberUnreachableError(err)
	}
	member := findMember(members, status.MemberID, name, "")
	if member == nil {
		return fmt.Errorf("the etcd member %s that came back does not list itself", name)
	}
	status.MemberID = formatMemberID(member.ID)
	if hasOnlyPeerURL(member, peerURL) {
		return nil
	}
	if err := etcd.MemberUpdate(ctx, at, tlsConfig, member.ID, []string{peerURL}); err != nil {
		if etcdclient.IsRefusedForNow(err) {
			return newRefusedForNowError(err)
		}
		return newMemberUnreachableError(err)
	}
	log.FromContext(ctx).Info("The peer URL of an etcd member that came back was changed at the member.",
		"member", name, "peerURL", peerURL)
	return nil
}

// newMemberUnreachableError turns a failure to reach the etcd of a member that came back into an error that is tried
// again.
func newMemberUnreachableError(err error) *errors.RequeueError {
	return errors.NewRequeueError("waiting for the etcd member that came back to answer").
		Wrap(err).
		WithDelay(5 * time.Second)
}

// recordFirstMemberID records the identifier of the entry of the first member of a cluster right after it is set up,
// from the member list that the member itself answers at its address (decision 53). It is recorded on a best-effort
// basis: a member that does not answer yet is found by its name later.
func recordFirstMemberID(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	address string,
) {
	logger := log.FromContext(ctx)
	if etcd == nil {
		// Nothing to ask the member with: the setup of a first member needs no etcd client otherwise.
		return
	}
	name := newPeerServiceName(obj)
	tlsConfig, err := clientTLSConfig(ctx, c, obj, spec, serviceServerName(obj, name))
	if err != nil {
		logger.V(1).Info("Skip recording the identifier of the first etcd member.", "reason", err.Error())
		return
	}
	members, err := etcd.MemberList(ctx, net.JoinHostPort(address, "2379"), tlsConfig)
	if err != nil {
		logger.V(1).Info("Skip recording the identifier of the first etcd member.", "reason", err.Error())
		return
	}
	if member := findMember(members, "", name, peerURLOf(address)); member != nil {
		status.MemberID = formatMemberID(member.ID)
	}
}
