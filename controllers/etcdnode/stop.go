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
	"crypto/tls"
	_ "embed"
	stderrors "errors"
	"fmt"
	"sort"
	"strings"
	"time"

	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// stopEtcdScript stops etcd in the virtual machine of a member before the member is taken out of the member list, and
// arms a timer that starts it again two minutes later. It is the same for every member.
//
//go:embed templates/stop-etcd.sh
var stopEtcdScript []byte

// StopEtcdScript returns the script that stops the etcd of a member before the member is taken out of the member list
// (ETCD-244), and arms the timer that starts it again (ETCD-247). The operator runs it with setupCommand.
func StopEtcdScript() []byte {
	return append([]byte(nil), stopEtcdScript...)
}

const (
	// leaderRetryDelay is how long the operator waits before it asks etcd again to move the leadership, or looks
	// again for a member of the present specification to move it to (ETCD-241, ETCD-250).
	leaderRetryDelay = 5 * time.Second

	// answerTimeout is how long the operator waits for a member to answer a request before a removal
	// (ETCD-244, ETCD-245).
	answerTimeout = 2 * time.Second

	// endpointWait is how long after the beginning of a removal the operator waits for the EndpointSlice of the cluster
	// Service to stop listing the member as ready (ETCD-244).
	endpointWait = 30 * time.Second
	// endpointRetryDelay is how often the operator looks at the EndpointSlice while it waits.
	endpointRetryDelay = time.Second

	// stopTimeout is how long the operator waits for the script that stops etcd to return (ETCD-246).
	stopTimeout = 30 * time.Second
	// stopDeadline is how long after the beginning of a removal the operator may begin an attempt to stop etcd, once it
	// has made one (ETCD-246).
	stopDeadline = 90 * time.Second
	// stopRetryDelay is how long the operator waits before it tries a failed stop again.
	stopRetryDelay = 5 * time.Second

	// stopFailedMessage begins the message of the error of a failed stop, which the condition MemberFinalized of the
	// EtcdNode keeps. The operator reads it from there to know that it has tried once, since the steps of a removal
	// keep nothing else (decision 139 of docs/specs/etcd/plan.md).
	stopFailedMessage = "unable to stop etcd in the virtual machine of the member"
)

// handOverLeadership moves the leadership away from a member that is about to be stopped or removed, when it leads
// (ETCD-241). It asks for the oldest ready voting member that is built from the present specification of the Etcd
// object and is not being removed, and waits while such members exist and none of them is ready (ETCD-250). When no
// such member exists, it asks for another voting member that has started. It goes on only once another member leads,
// and returns a RequeueError until then.
//
// It returns whether the member answers. A member that has not started, or that does not answer, is not asked: its
// cluster elects another leader without it, and it can still be removed (ETCD-053).
func handOverLeadership(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	members []etcdclient.Member,
	leaving etcdclient.Member,
	tlsConfig *tls.Config,
) (bool, error) {
	logger := log.FromContext(ctx)

	if len(leaving.ClientURLs) == 0 {
		logger.Info("Skip handing over the leadership since the etcd member has not started.", "member", leaving.Name)
		return false, nil
	}
	clientURL := leaving.ClientURLs[0]
	// The first question tells also whether the member answers at all: one that does not is neither asked to move
	// the leadership nor stopped (ETCD-245).
	leader, err := leaderAt(ctx, etcd, clientURL, tlsConfig)
	if err != nil {
		logger.Info("Skip handing over the leadership since the etcd member does not answer.",
			"member", leaving.Name, "reason", err.Error())
		return false, nil
	}
	if leader != leaving.ID {
		return true, nil
	}

	transferees, wait, err := transfereesOf(ctx, c, obj, members, leaving)
	if err != nil {
		return true, err
	}
	if wait {
		logger.Info("Waiting for a member of the present specification to become ready before handing over the "+
			"leadership.", "member", leaving.Name)
		return true, errors.NewRequeueError("waiting for an etcd member of the present specification to become ready").
			WithDelay(leaderRetryDelay)
	}
	if len(transferees) == 0 {
		logger.Info("Skip handing over the leadership since no other etcd member has started.", "member", leaving.Name)
		return true, nil
	}

	var errs []error
	for _, transferee := range transferees {
		if err := etcd.MoveLeader(ctx, clientURL, tlsConfig, transferee.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		// etcd answers once it has carried the move out; the operator goes on only when the member says so.
		if leader, err := etcd.Leader(ctx, clientURL, tlsConfig); err != nil {
			errs = append(errs, err)
		} else if leader == leaving.ID {
			errs = append(errs, stderrors.New("the etcd member still leads its cluster"))
		} else {
			logger.Info("An etcd member handed the leadership to another member.",
				"member", leaving.Name, "leader", transferee.Name)
			return true, nil
		}
		break
	}
	return true, errors.NewRequeueError("waiting for the etcd member to hand over the leadership").
		Wrap(stderrors.Join(errs...)).
		WithDelay(leaderRetryDelay)
}

// leaderAt asks the member at a client URL which member leads, and returns an error when it does not answer in time.
func leaderAt(ctx context.Context, etcd etcdclient.Interface, clientURL string, tlsConfig *tls.Config) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	return etcd.Leader(ctx, clientURL, tlsConfig)
}

// memberAnswers returns an error when the member at a client URL does not answer a request for its status in time.
func memberAnswers(ctx context.Context, etcd etcdclient.Interface, clientURL string, tlsConfig *tls.Config) error {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	_, err := etcd.MemberStatus(ctx, clientURL, tlsConfig)
	return err
}

// transfereesOf returns the members that the leadership may be moved to from a member that is leaving, in the order
// in which they are asked, or that the operator has to wait (ETCD-241, ETCD-250).
func transfereesOf(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	members []etcdclient.Member,
	leaving etcdclient.Member,
) ([]etcdclient.Member, bool, error) {
	present, err := presentMembers(ctx, c, obj)
	if err != nil {
		return nil, false, err
	}
	if len(present) > 0 {
		byName := map[string]etcdclient.Member{}
		for _, member := range members {
			byName[member.Name] = member
		}
		for _, node := range present {
			if !node.Status.IsReady() {
				continue
			}
			member, ok := byName[newPeerServiceName(node)]
			if !ok || member.ID == leaving.ID || member.IsLearner || len(member.ClientURLs) == 0 {
				continue
			}
			return []etcdclient.Member{member}, false, nil
		}
		return nil, true, nil
	}

	var transferees []etcdclient.Member
	for _, member := range members {
		if member.ID == leaving.ID || member.Name == "" || member.IsLearner {
			continue
		}
		transferees = append(transferees, member)
	}
	return transferees, false, nil
}

// presentMembers returns the EtcdNodes of the cluster of an EtcdNode, other than that one, that are built from the
// present specification of the Etcd object and are not being deleted, oldest first. The present specification is
// the template of the EtcdNodeDeployment of the Etcd object, and an EtcdNode is built from it when it has the template
// hash of the EtcdNodeSet whose template is that one. It returns none when no EtcdNodeSet has that template yet.
func presentMembers(
	ctx context.Context,
	c client.Client,
	obj client.Object,
) ([]*kubernetesimalv1alpha1.EtcdNode, error) {
	name, ok := membership.EtcdName(obj)
	if !ok {
		return nil, nil
	}
	namespace := obj.GetNamespace()

	// The EtcdNodeDeployment of an Etcd object has its name.
	var deployment kubernetesimalv1alpha1.EtcdNodeDeployment
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	var sets kubernetesimalv1alpha1.EtcdNodeSetList
	if err := c.List(ctx, &sets, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("unable to list the EtcdNodeSets of the namespace %s: %w", namespace, err)
	}
	hash := ""
	for i := range sets.Items {
		set := &sets.Items[i]
		if ref := metav1.GetControllerOf(set); ref == nil || ref.UID != deployment.UID {
			continue
		}
		if membership.EqualIgnoreHash(&set.Spec.Template, &deployment.Spec.Template) {
			hash = set.Labels[membership.TemplateHashLabel]
			break
		}
	}
	if hash == "" {
		return nil, nil
	}

	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := c.List(
		ctx,
		&nodes,
		client.InNamespace(namespace),
		client.MatchingLabels(membership.Labels(name)),
	); err != nil {
		return nil, fmt.Errorf("unable to list the EtcdNodes of the Etcd object %s/%s: %w", namespace, name, err)
	}
	var present []*kubernetesimalv1alpha1.EtcdNode
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if node.UID == obj.GetUID() || !node.DeletionTimestamp.IsZero() ||
			node.Labels[membership.TemplateHashLabel] != hash {
			continue
		}
		present = append(present, node)
	}
	sort.SliceStable(present, func(i, j int) bool {
		if !present[i].CreationTimestamp.Equal(&present[j].CreationTimestamp) {
			return present[i].CreationTimestamp.Before(&present[j].CreationTimestamp)
		}
		return present[i].Name < present[j].Name
	})
	return present, nil
}

// stopBeforeRemoval stops etcd in the virtual machine of a member that answers and does not lead, before the member
// is taken out of the member list, so that its clients connect to another member first (ETCD-244). It stops nothing
// when the cluster has fewer than three voting members, or when the other voting members that answer are no more
// than half of all of them (ETCD-245). It waits up to 30 seconds after the removal began for the EndpointSlice of the
// cluster Service to stop listing the member as ready. A stop that fails is tried again until 90 seconds after the
// removal began, and the member is removed without it after that (ETCD-246).
func stopBeforeRemoval(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	runner CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	members []etcdclient.Member,
	leaving etcdclient.Member,
	tlsConfig *tls.Config,
) error {
	logger := log.FromContext(ctx).WithValues("member", leaving.Name)

	if !quorumWithout(ctx, etcd, obj, members, leaving, tlsConfig) {
		logger.Info("Skip stopping etcd before the removal of a member, since the members that are left would not " +
			"be a quorum of three or more voting members that answer.")
		return nil
	}

	began := time.Now()
	if deletion := obj.GetDeletionTimestamp(); deletion != nil {
		began = deletion.Time
	}
	ready, err := listedAsReady(ctx, c, obj, spec)
	if err != nil {
		return err
	}
	if ready && time.Since(began) < endpointWait {
		return errors.NewRequeueError("waiting for the cluster Service to stop sending clients to the etcd member").
			WithDelay(endpointRetryDelay)
	}

	if time.Since(began) >= stopDeadline && stopAttempted(status) {
		logger.Info("Skip stopping etcd before the removal of a member, since it could not be stopped within 90 " +
			"seconds after the removal began.")
		return nil
	}
	if err := runStopScript(ctx, c, runner, obj, spec, status); err != nil {
		if time.Since(began) < stopDeadline {
			return errors.NewRequeueError(stopFailedMessage).Wrap(err).WithDelay(stopRetryDelay)
		}
		logger.Info("Remove an etcd member without stopping its etcd, since it could not be stopped within 90 "+
			"seconds after the removal began.", "reason", err.Error())
		return nil
	}
	logger.Info("The etcd of a member was stopped before its removal.")
	return nil
}

// quorumWithout reports whether the cluster has three or more voting members and the voting members other than one
// that answer are more than half of all its voting members.
func quorumWithout(
	ctx context.Context,
	etcd etcdclient.Interface,
	obj client.Object,
	members []etcdclient.Member,
	leaving etcdclient.Member,
	tlsConfig *tls.Config,
) bool {
	voting, answering := 0, 0
	for _, member := range members {
		if member.IsLearner {
			continue
		}
		voting++
		if member.ID == leaving.ID || len(member.ClientURLs) == 0 {
			continue
		}
		memberTLSConfig := tlsConfig.Clone()
		memberTLSConfig.ServerName = serviceServerName(obj, member.Name)
		if memberAnswers(ctx, etcd, member.ClientURLs[0], memberTLSConfig) == nil {
			answering++
		}
	}
	return voting >= 3 && 2*answering > voting
}

// listedAsReady reports whether an EndpointSlice of the cluster Service lists the address of the virtual machine of
// a member as ready (ETCD-032).
func listedAsReady(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
) (bool, error) {
	var slices discoveryv1.EndpointSliceList
	if err := c.List(
		ctx,
		&slices,
		client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{discoveryv1.LabelServiceName: spec.ServiceRef.Name},
	); err != nil {
		return false, fmt.Errorf("unable to list the EndpointSlices of the etcd cluster Service: %w", err)
	}
	for i := range slices.Items {
		for _, endpoint := range slices.Items[i].Endpoints {
			if endpoint.Hostname != nil && *endpoint.Hostname == obj.GetName() &&
				endpoint.Conditions.Ready != nil && *endpoint.Conditions.Ready {
				return true, nil
			}
		}
	}
	return false, nil
}

// stopAttempted reports whether the operator has tried to stop etcd in the virtual machine of a member, from the
// condition MemberFinalized that the failed attempt left.
func stopAttempted(status *kubernetesimalv1alpha1.EtcdNodeStatus) bool {
	for _, condition := range status.Conditions {
		if condition.Type == kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized &&
			strings.HasPrefix(condition.Message, stopFailedMessage) {
			return true
		}
	}
	return false
}

// runStopScript runs the script that stops etcd in the virtual machine of a member, and waits at most stopTimeout for
// it.
func runStopScript(
	ctx context.Context,
	c client.Client,
	runner CommandRunner,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) error {
	if status.PeerServiceRef == nil {
		return stderrors.New("the etcd member has no peer Service to reach its virtual machine through")
	}
	target, err := sshTargetOf(ctx, c, obj, spec, status)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	return runner.Run(
		ctx, target.user, target.privateKey, target.hostKey, target.address, target.port, setupCommand,
		bytes.NewReader(stopEtcdScript),
	)
}
