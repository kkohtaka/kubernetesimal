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

package harness

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

const (
	// BuildWithin is how long a test lets the operator build or change a cluster. Every member waits for the probe
	// of its machine, which comes every five seconds while the member is not ready.
	BuildWithin = 5 * time.Minute

	// Settle is how long a test waits before it makes a member ready. It gives the operator the chance to add or
	// remove another member in the meantime, which the model of the cluster would record.
	Settle = 2 * time.Second
)

// MemberModel plays the part of the etcd cluster of one Etcd object, as its members see it.
//
// The first member joins the member list when the operator runs the setup script on its machine with the initial
// cluster state "new". Every other member joins the member list as a learner when the operator asks the cluster to
// add one with the peer URL of its machine, and has no name there until the operator runs the setup script on its
// machine with the state "existing", which starts it. A started member answers a health check once the test makes it
// ready. The cluster promotes a learner to a voting member only once it has started: before that, it refuses for now,
// as etcd does with a learner that has not caught up. A learner with no data to catch up on, as in these tests, is in
// sync with the leader as soon as its etcd runs. A member leaves the member list when the operator asks the cluster
// to remove it. A command other than the setup script does nothing.
//
// The cluster answers health checks and member lists through its Service while one of its voting members is ready,
// and removes a member through its Service while another voting member is ready, since the Service no longer reaches
// a member that is being removed. It adds a learner while no voting member is ready as well, which etcd does not.
// That, and that it takes the first member out of the member list when the operator deletes the machine of a member
// that is the only one left, matter only for the first member of a new cluster, which the operator may remove before
// its replacement has joined: see https://github.com/kkohtaka/kubernetesimal/issues/350.
//
// One ready member is the leader. A member that is not ready does not stay the leader, and the cluster elects the ready
// member that joined first when it needs a leader. So the leader is an old member while a replacement goes on, until
// it hands the leadership to another member. A member answers which member it takes to be the leader while it is ready, and the
// leader hands the leadership to another ready member when the operator asks it to. When the leader leaves the member
// list, the cluster has no leader until it elects a new one, and in the meantime no member answers a health check
// as ready, which is what etcd does.
//
// The model records every moment at which the cluster breaks a rule that a test turns on. The rules are checked when
// a member joins or leaves, and when the operator deletes a virtual machine, which is when they can break.
type MemberModel struct {
	ctx            context.Context
	Namespace      string
	clusterAddress string

	mu sync.Mutex
	// listed holds the names of the members in the member list.
	listed map[string]bool
	// started holds the names of the members on whose machines the setup script started etcd.
	started map[string]bool
	// learners holds the names of the members that are learners.
	learners map[string]bool
	// peerURLs holds the peer URL of each member in the member list, by name.
	peerURLs map[string]string
	// Ready holds the names of the members whose etcd answers.
	Ready map[string]bool
	// leaving holds the names of the members that are leaving the member list.
	leaving map[string]bool
	// Left holds the names of the members that have left the member list, in order.
	Left []string
	// ids holds the ID that the cluster gave each member that has joined, by name.
	ids map[string]uint64
	// lastID is the last ID that the cluster gave a member.
	lastID uint64
	// ClusterDown makes the cluster not answer through its Service, whatever its members do.
	ClusterDown bool
	// Removals is the number of members that the operator removed through the cluster.
	Removals int
	// MachinesDeleted holds the names of the members whose virtual machines the operator deleted, in order.
	MachinesDeleted []string
	// leader is the name of the member that was the leader when the cluster last looked. Use currentLeader.
	leader string
	// transfers holds the names of the members that handed the leadership to another member, in order.
	transfers []string
	// RefuseLeaderMove makes the leader refuse to hand the leadership to another member.
	RefuseLeaderMove bool
	// promoted holds the names of the members that the cluster promoted from learners, in order.
	promoted []string
	// additions holds the names of the members that the cluster added as learners, in order.
	additions []string
	// SetupFails makes the setup script fail on every machine, without starting etcd.
	SetupFails bool
	// SetupFailsAfterStart makes the setup script fail on every machine after it has started etcd, as a script that
	// fails in a step after the start of etcd does (ETCD-145).
	SetupFailsAfterStart bool
	// FirstMemberStartsAgain lets a member whose virtual machine is gone after its etcd had started be set up in the
	// new virtual machine as a new cluster of one member, without expecting its data, while no other member has
	// started. That is the exception of ETCD-029 for the first member, whose set-up the operator could not record:
	// with a data disk etcd finds its data and ignores the configuration, and without one it starts a new cluster of
	// one member in place of the one that was gone with the earlier machine. Without it, such a set-up is a violation.
	FirstMemberStartsAgain bool
	// RefuseAdditions, RefusePromotions, and RefuseRemovals are how many requests to add a learner, to promote one,
	// and to remove a member the cluster refuses for now before it accepts one, as etcd does with
	// "etcdserver: unhealthy cluster" while a member has started too recently.
	RefuseAdditions  int
	RefusePromotions int
	RefuseRemovals   int
	// RefuseLaggingPromotions is how many requests to promote a started learner the cluster refuses for now, because
	// the learner has not caught up with the leader, before it accepts one.
	RefuseLaggingPromotions int
	// NoChangeWhileLearner turns on the rule of ETCD-151, with ETCD-025 and ETCD-061: while a member is a learner, no
	// other member is added and no member is removed.
	NoChangeWhileLearner bool
	// stopped holds the names of the members whose virtual machines are gone, so that their etcd does not run until
	// the operator sets them up again (ETCD-174).
	stopped map[string]bool
	// updates holds the changes of peer URLs that the cluster made, each as the name of the member and its new peer
	// URL, in order.
	updates []string
	// NoDataOnDisk makes the setup script of a member that expects data on its data disk find none, so that it
	// exits with the code 3 without starting etcd (ETCD-177).
	NoDataOnDisk bool
	// RefuseUpdates makes the cluster refuse to change the peer URLs of a member, as one that does not answer.
	RefuseUpdates bool
	// ClusterVersion is the cluster version that etcd reports through its Service, as etcdcluster in the answer to
	// /version, such as 3.6.0 or not_decided, while one of its voting members is ready. When it is empty, etcd does not
	// answer the request for it.
	ClusterVersion string
	// FailRotations holds, by the name of a member, how many of the scripts that replace its certificates fail
	// before one succeeds.
	FailRotations map[string]int
	// Unlisted holds the names of members that the member list leaves out, although they stay members and keep
	// running, so that the operator sees a member that it runs and that etcd does not list.
	Unlisted map[string]bool
	// Strangers holds the names of members that the member list has in addition, which the operator does not run.
	Strangers []string
	// Silent holds the names of members that do not answer a status request or a request for the leader, although
	// they are listed.
	Silent map[string]bool
	// DatabaseSizeInUse is the database size in use, in bytes, that every member answers to a status request, unless
	// SizeInUseOf holds another one for it. Its database file size is twice that.
	DatabaseSizeInUse int64
	// SizeInUseOf holds, by the name of a member, the database size in use that it answers instead of
	// DatabaseSizeInUse.
	SizeInUseOf map[string]int64
	// SpaceAlarms holds the names of the members for which the space alarm of etcd is raised. Every member that
	// answers a status request lists the alarm of each of them, by the ID that the cluster gave it, or by an ID that
	// no member has for a name that the cluster does not know.
	SpaceAlarms map[string]bool

	// calls holds the commands that the operator ran on the machines of the cluster, by the name of the member, in
	// order.
	calls map[string][]CommandCall

	// LeaveTakes is how long a member takes to leave the member list once the cluster is asked to remove it.
	LeaveTakes time.Duration
	// JoinOnlyWhenReady turns on the rule of ETCD-025: a member joins only when every other member is ready.
	JoinOnlyWhenReady bool
	// LeaveOneAtATime turns on the rule of ETCD-051: a member starts leaving only when no other member is leaving.
	LeaveOneAtATime bool
	// MinReady turns on the first rule of ETCD-061, when it is not zero: the cluster keeps at least this many ready
	// members when one leaves.
	MinReady int
	// MaxMembers turns on the second rule of ETCD-061, when it is not zero: the cluster has at most this many
	// members when one joins.
	MaxMembers int
	// LeaveBeforeMachineGoes turns on the rule of ETCD-052: the virtual machine of a member is deleted only after the
	// member left the member list.
	LeaveBeforeMachineGoes bool

	// etcdStopped holds the names of the members whose etcd the operator stopped with the script of ETCD-244. Such a
	// member does not answer and does not vote, and stays in the member list until the operator removes it.
	etcdStopped map[string]bool
	// StopFails makes the script that stops etcd fail on every machine, without stopping etcd.
	StopFails bool
	// events holds what happened to the cluster that the order of ETCD-241 to ETCD-248 is about, in order.
	events []Event

	violations []string
	// secondClusters holds every moment at which a member started a new cluster while another member was set up,
	// which ETCD-155 forbids. Unlike the other violations, it is checked at the end of every spec that has a model.
	secondClusters []string
}

// NewEtcdWithModel creates an Etcd object, as NewEtcd does, together with the model of its cluster.
//
// The model answers for the machines and the cluster before the object exists, so that it records every script that
// the operator runs, the setup script of the first member included. The cluster address is known only once the
// operator has created the cluster Service, so the model learns it then. Until it does, the cluster does not answer
// through its Service, which is what a cluster without a ready member does.
func NewEtcdWithModel(
	ctx context.Context,
	namespace string,
	changes ...func(*kubernetesimalv1alpha1.Etcd),
) (*kubernetesimalv1alpha1.Etcd, *MemberModel) {
	return NewEtcdWithPreparedModel(ctx, namespace, nil, changes...)
}

// NewEtcdWithPreparedModel is NewEtcdWithModel, and lets prepare change the model before the Etcd object is created,
// so that the change holds for the first script that the operator runs.
func NewEtcdWithPreparedModel(
	ctx context.Context,
	namespace string,
	prepare func(*MemberModel),
	changes ...func(*kubernetesimalv1alpha1.Etcd),
) (*kubernetesimalv1alpha1.Etcd, *MemberModel) {
	m := newMemberModel(ctx, namespace, prepare)
	e := NewEtcd(ctx, namespace, changes...)
	m.ServeEtcd(ctx, e)
	return e, m
}

// NewMemberModel makes the fakes play the members of an Etcd object of a namespace that the test does not create
// itself, such as the Etcd object of a Cluster object. The test calls it before the Etcd object is created, so that
// the model answers the first script that the operator runs, and calls ServeEtcd once the object exists.
func NewMemberModel(ctx context.Context, namespace string) *MemberModel {
	return newMemberModel(ctx, namespace, nil)
}

// ServeEtcd waits for the Service of the Etcd object e and makes the model serve etcd at its address.
func (m *MemberModel) ServeEtcd(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	address := GetClusterAddress(ctx, e)
	m.Set(func(m *MemberModel) { m.clusterAddress = address })
}

// newMemberModel makes the fakes play the members of the Etcd object of a namespace, after prepare has changed the
// model.
func newMemberModel(ctx context.Context, namespace string, prepare func(*MemberModel)) *MemberModel {
	m := &MemberModel{
		ctx:       ctx,
		Namespace: namespace,
		listed:    map[string]bool{},
		Ready:     map[string]bool{},
		leaving:   map[string]bool{},
		ids:       map[string]uint64{},
		calls:     map[string][]CommandCall{},
		started:   map[string]bool{},
		learners:  map[string]bool{},
		peerURLs:  map[string]string{},
		stopped:   map[string]bool{},

		etcdStopped: map[string]bool{},

		FailRotations: map[string]int{},
		Unlisted:      map[string]bool{},
		Silent:        map[string]bool{},
		SizeInUseOf:   map[string]int64{},
		SpaceAlarms:   map[string]bool{},
	}
	if prepare != nil {
		prepare(m)
	}
	Machines.Answer(m.Run)
	EtcdCluster.AnswerHealth(m.health)
	EtcdCluster.AnswerMemberList(m.memberList)
	EtcdCluster.AnswerMemberStatus(m.memberStatus)
	EtcdCluster.AnswerDatabase(m.database)
	EtcdCluster.AnswerMemberRemove(m.memberRemove)
	EtcdCluster.AnswerLeader(m.leaderAt)
	EtcdCluster.AnswerMoveLeader(m.moveLeader)
	EtcdCluster.AnswerMemberAddAsLearner(m.addLearner)
	EtcdCluster.AnswerMemberPromote(m.promote)
	EtcdCluster.AnswerLearner(m.learnerAt)
	EtcdCluster.AnswerMemberUpdate(m.memberUpdate)
	EtcdCluster.AnswerClusterVersion(m.clusterVersion)
	Writes.BeforeDelete(m.BeforeDelete)

	// Every spec of the etcd layer checks ETCD-155 in passing: no member starts a second cluster.
	ginkgo.DeferCleanup(func() {
		gomega.Expect(m.SecondClusters()).To(gomega.BeEmpty(),
			"a member started a new cluster while another member was set up (ETCD-155)")
	})

	return m
}

func (m *MemberModel) Set(change func(*MemberModel)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

// NameOfMachine returns the name of the member of a namespace whose machine the operator reaches at an address, the
// cluster address of the member's peer Service, or nothing.
func NameOfMachine(ctx context.Context, namespace, address string) string {
	return (&MemberModel{ctx: ctx, Namespace: namespace}).NameAt(address)
}

// NameAt returns the name of the member of the cluster whose machine has an address, or nothing for a machine of
// another cluster. The operator reaches the machine of a member through the cluster address of its peer Service, which
// its EtcdNode owns.
//
// The peer Service is found by its address and its owner, and not through the status of the EtcdNode: the operator can
// run a script on a machine in the same pass in which it creates the peer Service, before the status names it.
func (m *MemberModel) NameAt(address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	var services corev1.ServiceList
	if err := K8sClient.List(m.ctx, &services, client.InNamespace(m.Namespace)); err != nil {
		return ""
	}
	for i := range services.Items {
		service := &services.Items[i]
		if service.Spec.ClusterIP != address {
			continue
		}
		for _, owner := range service.OwnerReferences {
			if owner.Kind == "EtcdNode" {
				return owner.Name
			}
		}
	}
	return ""
}

func (m *MemberModel) violate(format string, args ...any) {
	m.violations = append(m.violations, fmt.Sprintf(format, args...))
}

// Run is what the machines of the cluster do with a command.
func (m *MemberModel) Run(call CommandCall) error {
	name := m.NameAt(call.Address)
	if name == "" {
		return nil
	}
	m.mu.Lock()
	m.calls[name] = append(m.calls[name], call)
	m.mu.Unlock()
	if call.Command != SetupCommand {
		return nil
	}
	if IsStopScript(call.Stdin) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.StopFails {
			return &ExitError{Status: 1}
		}
		m.stopEtcdLocked(name, call.At)
		return nil
	}
	if setupscript.IsRotation(call.Stdin) {
		// A script that replaces the certificates of a member writes four files, and changes nothing that the model
		// knows of: etcd reads the files again for every new connection, without a restart (ETCD-194).
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.FailRotations[name] > 0 {
			m.FailRotations[name]--
			return &ExitError{Status: 1}
		}
		return nil
	}
	m.mu.Lock()
	fails, failsAfterStart := m.SetupFails, m.SetupFailsAfterStart
	m.mu.Unlock()
	if fails {
		return errors.New("the setup script failed: the test makes it fail")
	}
	if err := m.setUp(name, call.Stdin); err != nil {
		return err
	}
	if failsAfterStart {
		return errors.New("the setup script failed after it started etcd: the test makes it fail")
	}
	return nil
}

// ExitError is the error of a command that ran and exited with a status other than zero, as the command runner of the
// operator reports it.
type ExitError struct {
	Status int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("unable to complete a command: Process exited with status %d", e.Status)
}

// ExitStatus returns the status with which the command exited.
func (e *ExitError) ExitStatus() int {
	return e.Status
}

// MachineGone tells the model that the virtual machine of a member is gone, or has stopped: its etcd does not run, and
// it does not answer, until the operator sets the member up again in a new one. Its entry in the member list and the
// data on its data disk stay.
func (m *MemberModel) MachineGone(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped[name] = true
	m.Ready[name] = false
}

// setUp is what the setup script does on the machine of a member: it starts etcd there with its configuration.
func (m *MemberModel) setUp(name string, script []byte) error {
	config, parsed, err := ParseSetup(script)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if config.Name != name {
		m.violate("the machine of %s started etcd under the name %s", name, config.Name)
	}
	if m.started[name] && m.stopped[name] {
		// The member comes back in a new virtual machine. Its etcd starts on the data that it had, and ignores the
		// initial cluster of its configuration, as etcd does with a data directory that holds data.
		if !parsed.ExpectData {
			if m.FirstMemberStartsAgain && config.InitialClusterState == "new" && m.onlyStartedLocked(name) {
				delete(m.stopped, name)
				return nil
			}
			m.violate("%s, which had started, was set up again without expecting its data", name)
		}
		if m.NoDataOnDisk {
			return &ExitError{Status: 3}
		}
		delete(m.stopped, name)
		return nil
	}
	switch config.InitialClusterState {
	case "new":
		if m.listed[name] {
			// The operator ran the script again on a machine whose member has started already.
			return nil
		}
		for other := range m.listed {
			m.violate("%s started a new cluster while %s was in the member list", name, other)
		}
		for other := range m.started {
			if other != name {
				m.secondClusters = append(m.secondClusters,
					fmt.Sprintf("%s started a new cluster while %s was set up", name, other))
			}
		}
		m.joinLocked(name, config.InitialAdvertisePeerURLs)
		m.started[name] = true
		delete(m.stopped, name)
	case "existing":
		if m.started[name] && m.listed[name] {
			// The operator ran the script again on a machine whose etcd runs: starting a running unit does not
			// restart it, so etcd keeps the configuration it started with (ETCD-145).
			return nil
		}
		if !m.listed[name] {
			m.violate("%s started without being added to the member list", name)
			return errors.New("etcd: member has not been added to the cluster")
		}
		if config.InitialAdvertisePeerURLs != m.peerURLs[name] {
			m.violate("%s started with the peer URL %s, but was added with %s", name,
				config.InitialAdvertisePeerURLs, m.peerURLs[name])
		}
		m.started[name] = true
		delete(m.stopped, name)
	default:
		m.violate("%s started with the initial cluster state %q", name, config.InitialClusterState)
	}
	return nil
}

// onlyStartedLocked returns whether no member but the one of a name has started.
func (m *MemberModel) onlyStartedLocked(name string) bool {
	for other := range m.started {
		if other != name {
			return false
		}
	}
	return true
}

// unhealthy returns the error with which etcd refuses a change of the membership while a member has started too
// recently, as the etcd client of the operator returns it.
func unhealthy(what string) error {
	return fmt.Errorf("%s: %w: etcdserver: unhealthy cluster", what, etcdclient.ErrRefusedForNow)
}

// nameOfPeerURL returns the name of the member whose machine has the address of a peer URL, or nothing.
func (m *MemberModel) nameOfPeerURL(peerURL string) string {
	address := strings.TrimSuffix(strings.TrimPrefix(peerURL, "https://"), ":2380")
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := K8sClient.List(m.ctx, &vmis, client.InNamespace(m.Namespace)); err != nil {
		return ""
	}
	for i := range vmis.Items {
		if AddressOf(&vmis.Items[i]) != address {
			continue
		}
		for _, owner := range vmis.Items[i].OwnerReferences {
			if owner.Kind == "EtcdNode" {
				return owner.Name
			}
		}
	}
	return ""
}

// addLearner is what the cluster does when the operator asks it through its Service to add a learner.
func (m *MemberModel) addLearner(address string, peerURLs []string) ([]etcdclient.Member, error) {
	if len(peerURLs) != 1 {
		return nil, fmt.Errorf("unable to add an etcd learner: the fake cluster takes one peer URL, not %v", peerURLs)
	}
	name := m.nameOfPeerURL(peerURLs[0])
	m.mu.Lock()
	down := m.clusterAddress == "" || address != m.clusterAddress || m.ClusterDown
	if down {
		m.mu.Unlock()
		return nil, errors.New("unable to add an etcd learner: the fake cluster does not answer")
	}
	if m.RefuseAdditions > 0 {
		m.RefuseAdditions--
		m.mu.Unlock()
		return nil, unhealthy("unable to add an etcd learner")
	}
	if name == "" {
		m.violate("the operator added a learner with the peer URL %s, which no machine of the cluster has",
			peerURLs[0])
		m.mu.Unlock()
		return nil, errors.New("unable to add an etcd learner: the fake cluster knows no machine of the peer URL")
	}
	for other, url := range m.peerURLs {
		if url == peerURLs[0] {
			m.mu.Unlock()
			return nil, fmt.Errorf("unable to add an etcd learner: etcdserver: Peer URLs already exists (%s)", other)
		}
	}
	if m.NoChangeWhileLearner {
		for learner := range m.learners {
			m.violate("%s was added while %s was a learner", name, learner)
		}
	}
	m.joinLocked(name, peerURLs[0])
	m.learners[name] = true
	m.additions = append(m.additions, name)
	m.mu.Unlock()
	return m.memberList(address)
}

// promote is what the cluster does when the operator asks it through its Service to promote a learner.
func (m *MemberModel) promote(address string, id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.clusterAddress == "" || address != m.clusterAddress || m.ClusterDown {
		return fmt.Errorf("unable to promote the etcd member %x: the fake cluster does not answer", id)
	}
	for name, i := range m.ids {
		if i != id || !m.listed[name] {
			continue
		}
		if !m.learners[name] {
			return fmt.Errorf("unable to promote the etcd member %x: etcdserver: can only promote a learner member", id)
		}
		if m.RefusePromotions > 0 {
			m.RefusePromotions--
			return unhealthy(fmt.Sprintf("unable to promote the etcd member %x", id))
		}
		if !m.started[name] || m.RefuseLaggingPromotions > 0 {
			if m.started[name] {
				m.RefuseLaggingPromotions--
			}
			return fmt.Errorf("unable to promote the etcd member %x: %w: etcdserver: can only promote a learner "+
				"member which is in sync with leader", id, etcdclient.ErrRefusedForNow)
		}
		delete(m.learners, name)
		m.promoted = append(m.promoted, name)
		return nil
	}
	return fmt.Errorf("unable to promote the etcd member %x: etcdserver: member not found", id)
}

// learnerAt is what the member at a client URL answers when it is asked whether it is a learner.
func (m *MemberModel) learnerAt(clientURL string) (bool, error) {
	name := m.NameAt(strings.TrimPrefix(clientURL, "https://"))
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == "" || !m.listed[name] || !m.started[name] || m.stopped[name] || !m.Ready[name] {
		return false, fmt.Errorf("unable to get the status of the etcd member at %s: the fake member does not answer",
			clientURL)
	}
	return m.learners[name], nil
}

// joinLocked puts a member with a peer URL in the member list. The caller holds the lock.
func (m *MemberModel) joinLocked(name, peerURL string) {
	if m.JoinOnlyWhenReady {
		for other := range m.listed {
			if !m.Ready[other] {
				m.violate("%s joined while %s was not ready", name, other)
			}
		}
	}
	m.listed[name] = true
	m.peerURLs[name] = peerURL
	m.lastID++
	m.ids[name] = m.lastID
	if m.MaxMembers > 0 && len(m.listed) > m.MaxMembers {
		m.violate("%s joined and made %d members, more than %d", name, len(m.listed), m.MaxMembers)
	}
}

// leave takes a member out of the member list, which takes LeaveTakes. A member that is not in the member list, or
// that is leaving already, does not leave again.
func (m *MemberModel) leave(name string) {
	m.mu.Lock()
	if !m.listed[name] || m.leaving[name] {
		m.mu.Unlock()
		return
	}
	if m.LeaveOneAtATime {
		for other := range m.leaving {
			m.violate("%s started leaving while %s was still in the member list", name, other)
		}
	}
	m.leaving[name] = true
	takes := m.LeaveTakes
	m.mu.Unlock()

	time.Sleep(takes)

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leaving, name)
	if !m.listed[name] {
		return
	}
	wasLeader := m.currentLeader() == name
	m.dropLocked(name)
	m.Left = append(m.Left, name)
	if wasLeader {
		m.leader = ""
	}
	if m.MinReady > 0 {
		if wasLeader {
			m.violate("%s left while it was the leader, and no member was ready until the cluster elected another "+
				"leader", name)
		} else if ready := m.readyCount(); ready < m.MinReady {
			m.violate("%s left and left %d ready members, fewer than %d", name, ready, m.MinReady)
		}
	}
}

// dropLocked takes a member out of the member list. The caller holds the lock.
func (m *MemberModel) dropLocked(name string) {
	delete(m.listed, name)
	delete(m.Ready, name)
	delete(m.started, name)
	delete(m.learners, name)
	delete(m.peerURLs, name)
}

// votes says whether a member is a voting member that answers. The caller holds the lock.
func (m *MemberModel) votes(name string) bool {
	return m.listed[name] && m.started[name] && !m.learners[name] && m.Ready[name]
}

// currentLeader returns the name of the leader, or nothing while the cluster has no ready member. A leader that is not
// ready or not in the member list is replaced by the ready member that joined first. The caller holds the lock.
func (m *MemberModel) currentLeader() string {
	if m.leader != "" && m.votes(m.leader) {
		return m.leader
	}
	m.leader = ""
	for name := range m.listed {
		if m.votes(name) && (m.leader == "" || m.ids[name] < m.ids[m.leader]) {
			m.leader = name
		}
	}
	return m.leader
}

// nameOfURL returns the name of the member that advertises a client URL. See MemberURL.
func nameOfURL(clientURL string) string {
	return strings.TrimSuffix(strings.TrimPrefix(clientURL, "https://"), ":2379")
}

// leaderAt is what the member at a client URL answers when it is asked which member is the leader.
func (m *MemberModel) leaderAt(clientURL string) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := nameOfURL(clientURL)
	if !m.listed[name] || !m.started[name] || !m.Ready[name] || m.Silent[name] || m.etcdStopped[name] {
		return 0, fmt.Errorf("unable to get the status of the etcd member at %s: the fake member does not answer",
			clientURL)
	}
	return m.ids[m.currentLeader()], nil
}

// moveLeader is what the member at a client URL does when it is asked to hand the leadership to another member.
func (m *MemberModel) moveLeader(clientURL string, transfereeID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := nameOfURL(clientURL)
	if !m.listed[name] || !m.started[name] || !m.Ready[name] {
		return fmt.Errorf("unable to move the leadership: the fake member at %s does not answer", clientURL)
	}
	if m.RefuseLeaderMove {
		return errors.New("unable to move the leadership: etcdserver: request timed out, leader transfer took too long")
	}
	if m.currentLeader() != name {
		return errors.New("unable to move the leadership: etcdserver: not leader")
	}
	for transferee, id := range m.ids {
		if id == transfereeID && transferee != name && m.votes(transferee) {
			m.leader = transferee
			m.transfers = append(m.transfers, name)
			m.events = append(m.events, Event{Kind: EventMove, Name: name, To: transferee, At: time.Now()})
			return nil
		}
	}
	return errors.New("unable to move the leadership: etcdserver: bad leader transferee")
}

// LeaderNow returns the name of the leader, or nothing while the cluster has none.
func (m *MemberModel) LeaderNow() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentLeader()
}

// HandedOver returns the names of the members that handed the leadership to another member, in order.
func (m *MemberModel) HandedOver() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.transfers...)
}

// readyCount is the number of ready voting members in the member list. The caller holds the lock.
func (m *MemberModel) readyCount() int {
	count := 0
	for name := range m.listed {
		if m.votes(name) {
			count++
		}
	}
	return count
}

// isClusterAddress says whether the operator reaches the cluster through its Service at an address. No address is
// the cluster address before the model has learned it.
func (m *MemberModel) isClusterAddress(address string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clusterAddress != "" && address == m.clusterAddress
}

func (m *MemberModel) health(address string) (bool, error) {
	if m.isClusterAddress(address) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.ClusterDown && m.readyCount() > 0, nil
	}
	name := m.NameAt(address)
	m.mu.Lock()
	defer m.mu.Unlock()
	return name != "" && m.listed[name] && m.started[name] && !m.stopped[name] && m.Ready[name], nil
}

// clusterVersion is what the cluster answers through its Service when it is asked for its cluster version: the
// version of ClusterVersion while one of its voting members is ready.
func (m *MemberModel) clusterVersion(address string) (string, error) {
	if !m.isClusterAddress(address) {
		return "", errors.New("unable to get the version of etcd: the fake cluster does not answer")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ClusterDown || m.readyCount() == 0 || m.ClusterVersion == "" {
		return "", errors.New("unable to get the version of etcd: the fake cluster does not answer")
	}
	return m.ClusterVersion, nil
}

// memberUpdate is what the cluster does when the operator asks it to change the peer URLs of a member: through its
// Service while one of its voting members is ready, or through the member itself at the client URL of its virtual
// machine while its etcd runs, as the only member of a cluster that comes back is reached.
func (m *MemberModel) memberUpdate(address string, id uint64, peerURLs []string) error {
	machine := m.nameOfPeerURL("https://" + strings.TrimSuffix(address, ":2379") + ":2380")
	m.mu.Lock()
	defer m.mu.Unlock()
	var answers bool
	switch {
	case m.RefuseUpdates || m.ClusterDown && address == m.clusterAddress:
	case m.clusterAddress != "" && address == m.clusterAddress:
		answers = m.readyCount() > 0
	case machine != "":
		answers = m.listed[machine] && m.started[machine] && !m.stopped[machine]
	}
	if !answers {
		return fmt.Errorf("unable to update the etcd member %x: the fake cluster does not answer at %s", id, address)
	}
	if len(peerURLs) != 1 {
		return fmt.Errorf("unable to update the etcd member %x: the fake cluster takes one peer URL, not %v", id,
			peerURLs)
	}
	for name, i := range m.ids {
		if i != id || !m.listed[name] {
			continue
		}
		m.peerURLs[name] = peerURLs[0]
		m.updates = append(m.updates, name+"="+peerURLs[0])
		return nil
	}
	return fmt.Errorf("unable to update the etcd member %x: etcdserver: member not found", id)
}

// Updates returns the changes of peer URLs that the cluster made, each as the name of the member and its new peer URL,
// in order.
func (m *MemberModel) Updates() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.updates...)
}

// IDs returns the identifier of each member in the member list, by name.
func (m *MemberModel) IDs() map[string]uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := map[string]uint64{}
	for name := range m.listed {
		ids[name] = m.ids[name]
	}
	return ids
}

// PeerURLOf returns the peer URL of a member in the member list.
func (m *MemberModel) PeerURLOf(name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peerURLs[name]
}

// memberList is what the cluster answers when the operator asks it for its member list: through its Service, or at the
// client URL of the virtual machine of a member whose etcd runs.
func (m *MemberModel) memberList(address string) ([]etcdclient.Member, error) {
	m.mu.Lock()
	down := m.ClusterDown
	m.mu.Unlock()
	answers := m.isClusterAddress(address) && !down
	if !answers && !m.isClusterAddress(address) {
		if machine := m.nameOfPeerURL("https://" + strings.TrimSuffix(address, ":2379") + ":2380"); machine != "" {
			m.mu.Lock()
			answers = m.listed[machine] && m.started[machine] && !m.stopped[machine]
			m.mu.Unlock()
		}
	}
	if !answers {
		return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
	}
	var members []etcdclient.Member
	for _, name := range m.Members() {
		m.mu.Lock()
		member := etcdclient.Member{ID: m.ids[name], PeerURLs: []string{m.peerURLs[name]}, IsLearner: m.learners[name]}
		if m.started[name] {
			// A member that has not started has no name and no client URLs in the member list.
			member.Name = name
			member.ClientURLs = []string{MemberURL(name)}
		}
		unlisted := m.Unlisted[name]
		m.mu.Unlock()
		if !unlisted {
			members = append(members, member)
		}
	}
	m.mu.Lock()
	for i, name := range m.Strangers {
		members = append(members, etcdclient.Member{
			ID: uint64(1<<32 + i), Name: name, ClientURLs: []string{MemberURL(name)},
			PeerURLs: []string{fmt.Sprintf("https://%s:2380", name)},
		})
	}
	m.mu.Unlock()
	return members, nil
}

// memberStatus is what the member at a client URL answers to a status request: it fails for a member that Silent
// holds, and for one whose etcd the script of ETCD-244 stopped.
func (m *MemberModel) memberStatus(clientURL string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name := nameOfURL(clientURL); m.Silent[name] || m.etcdStopped[name] {
		return errors.New("the fake member does not answer")
	}
	return nil
}

// database is what the member at a client URL answers about its database and the space alarms, when it answers a
// status request.
func (m *MemberModel) database(clientURL string) etcdclient.Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	inUse := m.DatabaseSizeInUse
	if size, ok := m.SizeInUseOf[nameOfURL(clientURL)]; ok {
		inUse = size
	}
	status := etcdclient.Status{DBSize: 2 * inUse, DBSizeInUse: inUse}
	names := make([]string, 0, len(m.SpaceAlarms))
	for name, raised := range m.SpaceAlarms {
		if raised {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for i, name := range names {
		id, ok := m.ids[name]
		if !ok {
			id = uint64(1<<40 + i)
		}
		status.SpaceAlarms = append(status.SpaceAlarms, id)
	}
	return status
}

// memberRemove is what the cluster does when the operator asks it through its Service to remove a member.
func (m *MemberModel) memberRemove(address string, id uint64) error {
	m.mu.Lock()
	name := ""
	for n, i := range m.ids {
		if i == id && m.listed[n] {
			name = n
		}
	}
	answers := false
	for other := range m.listed {
		answers = answers || (other != name && m.votes(other))
	}
	if m.clusterAddress == "" || address != m.clusterAddress || m.ClusterDown || !answers {
		m.mu.Unlock()
		return fmt.Errorf("unable to remove the etcd member %x: the fake cluster does not answer", id)
	}
	if name == "" {
		m.mu.Unlock()
		return fmt.Errorf("unable to remove the etcd member %x: etcdserver: member not found", id)
	}
	if m.RefuseRemovals > 0 {
		m.RefuseRemovals--
		m.mu.Unlock()
		return unhealthy(fmt.Sprintf("unable to remove the etcd member %x", id))
	}
	if m.NoChangeWhileLearner {
		for learner := range m.learners {
			if learner != name {
				m.violate("%s was removed while %s was a learner", name, learner)
			}
		}
	}
	m.Removals++
	m.events = append(m.events, Event{Kind: EventRemove, Name: name, At: time.Now()})
	m.mu.Unlock()

	m.leave(name)
	return nil
}

// BeforeDelete is told about every object that the operator deletes. It checks the rule of ETCD-052 when the object
// is the virtual machine of a member of the cluster.
func (m *MemberModel) BeforeDelete(obj client.Object) {
	vmi, ok := obj.(*kubevirtv1.VirtualMachineInstance)
	if !ok || vmi.Namespace != m.Namespace {
		return
	}
	name := ""
	for _, owner := range vmi.OwnerReferences {
		if owner.Kind == "EtcdNode" {
			name = owner.Name
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.MachinesDeleted = append(m.MachinesDeleted, name)
	m.events = append(m.events, Event{Kind: EventMachineDeleted, Name: name, At: time.Now()})
	if m.LeaveBeforeMachineGoes && m.listed[name] {
		m.violate("the virtual machine of %s was deleted while %s was in the member list", name, name)
	}
	if m.listed[name] && len(m.listed) == 1 {
		// The first member of a new cluster, which no other member can remove: see the comment of MemberModel.
		m.dropLocked(name)
		m.Left = append(m.Left, name)
		if m.leader == name {
			m.leader = ""
		}
	}
}

// Promoted returns the names of the members that the cluster promoted from learners to voting members, in order.
func (m *MemberModel) Promoted() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.promoted...)
}

// Added returns the names of the members that the cluster added as learners, in order.
func (m *MemberModel) Added() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.additions...)
}

// Learners returns the names of the members that are learners, sorted.
func (m *MemberModel) Learners() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for name := range m.learners {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Started says whether the setup script started etcd on the machine of the member of a name.
func (m *MemberModel) Started(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started[name]
}

// RemovedThroughTheCluster returns the number of members that the operator removed through the cluster.
func (m *MemberModel) RemovedThroughTheCluster() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Removals
}

// DeletedMachines returns the names of the members whose virtual machines the operator deleted, in order.
func (m *MemberModel) DeletedMachines() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.MachinesDeleted...)
}

// Members returns the names of the members in the member list, sorted.
func (m *MemberModel) Members() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for name := range m.listed {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// LeftMembers returns the names of the members that have left the member list, in order.
func (m *MemberModel) LeftMembers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.Left...)
}

// CallsOf returns the commands that the operator ran on the machine of the member of a name, in order.
func (m *MemberModel) CallsOf(name string) []CommandCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]CommandCall(nil), m.calls[name]...)
}

// RotationsOf returns the scripts that replace the certificates of a member that the operator ran on its machine, in
// order.
func (m *MemberModel) RotationsOf(name string) []CommandCall {
	var rotations []CommandCall
	for _, call := range m.CallsOf(name) {
		if call.Command == SetupCommand && setupscript.IsRotation(call.Stdin) {
			rotations = append(rotations, call)
		}
	}
	return rotations
}

// SetupsOf returns the setup scripts that the operator ran on the machine of a member, in order.
func (m *MemberModel) SetupsOf(name string) []CommandCall {
	var setups []CommandCall
	for _, call := range m.CallsOf(name) {
		if call.Command == SetupCommand && !setupscript.IsRotation(call.Stdin) && !IsStopScript(call.Stdin) {
			setups = append(setups, call)
		}
	}
	return setups
}

// CalledMembers returns the names of the members on whose machines the operator ran a command.
func (m *MemberModel) CalledMembers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for name := range m.calls {
		names = append(names, name)
	}
	return names
}

// SecondClusters returns every moment at which a member started a new cluster, with a setup script of the initial
// cluster state "new", while another member was set up: its etcd had been started, and it had not left the member
// list since (ETCD-155).
func (m *MemberModel) SecondClusters() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.secondClusters...)
}

func (m *MemberModel) RecordedViolations() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.violations...)
}

// notReady returns a member in the member list that has started, is not ready, and that mayBeReady accepts, or
// nothing.
func (m *MemberModel) notReady(mayBeReady func(string) bool) string {
	for _, name := range m.Members() {
		m.mu.Lock()
		ready, started, stopped := m.Ready[name], m.started[name], m.stopped[name] || m.etcdStopped[name]
		m.mu.Unlock()
		if started && !stopped && !ready && mayBeReady(name) {
			return name
		}
	}
	return ""
}

// Drive makes members ready one at a time, as they start, until done returns no error. It makes only members ready
// that mayBeReady accepts. Before it makes a member ready, it waits a moment, in which the operator could add or
// remove another member.
func (m *MemberModel) Drive(mayBeReady func(string) bool, done func() error) {
	deadline := time.Now().Add(BuildWithin)
	for {
		err := done()
		if err == nil {
			return
		}
		gomega.ExpectWithOffset(1, time.Now().Before(deadline)).
			To(gomega.BeTrue(), "not done after %s: %v", BuildWithin, err)
		if name := m.notReady(mayBeReady); name != "" {
			time.Sleep(Settle)
			m.Set(func(m *MemberModel) { m.Ready[name] = true })
		}
		time.Sleep(Interval)
	}
}

// AnyMember lets every member become ready.
func AnyMember(string) bool { return true }

// MemberVersion returns the etcd version that the operator installed on the machine of the member of a name, which is
// the version of the last setup script that it ran there.
func MemberVersion(ctx context.Context, namespace, name string) (string, error) {
	script, err := LastSetupScript(ctx, namespace, name)
	if err != nil {
		return "", err
	}
	_, parsed, err := ParseSetup(script)
	if err != nil {
		return "", err
	}
	return parsed.Version, nil
}

// LastSetupScript returns the last setup script that the operator ran on the machine of the member of a name.
func LastSetupScript(ctx context.Context, namespace, name string) ([]byte, error) {
	var node kubernetesimalv1alpha1.EtcdNode
	if err := K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
		return nil, err
	}
	if node.Status.PeerServiceRef == nil {
		return nil, fmt.Errorf("%s has no peer Service yet", name)
	}
	var service corev1.Service
	if err := K8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name},
		&service,
	); err != nil {
		return nil, err
	}
	var script []byte
	for _, call := range Machines.CallsTo(service.Spec.ClusterIP) {
		// A script that replaces the certificates of the member is not a setup script (ETCD-193).
		if call.Command == SetupCommand && !setupscript.IsRotation(call.Stdin) && !IsStopScript(call.Stdin) {
			script = call.Stdin
		}
	}
	if script == nil {
		return nil, fmt.Errorf("the operator has not set up the machine of %s yet", name)
	}
	return script, nil
}

// MemberConfig is the part of the configuration of etcd that the tests look at.
type MemberConfig struct {
	Name                     string `json:"name"`
	InitialCluster           string `json:"initial-cluster"`
	InitialClusterState      string `json:"initial-cluster-state"`
	InitialClusterToken      string `json:"initial-cluster-token"`
	InitialAdvertisePeerURLs string `json:"initial-advertise-peer-urls"`
	AdvertiseClientURLs      string `json:"advertise-client-urls"`
}

// ParseSetup reads a setup script, and the configuration of etcd that it writes.
func ParseSetup(script []byte) (*MemberConfig, *setupscript.Script, error) {
	parsed, err := setupscript.Parse(script)
	if err != nil {
		return nil, nil, err
	}
	file, ok := parsed.Files[EtcdConfigPath]
	if !ok {
		return nil, nil, fmt.Errorf("the setup script writes no %s", EtcdConfigPath)
	}
	var config MemberConfig
	if err := yaml.Unmarshal(file.Content, &config); err != nil {
		return nil, nil, err
	}
	return &config, parsed, nil
}

// CountVirtualMachines returns the number of VirtualMachineInstance objects of a namespace.
func CountVirtualMachines(ctx context.Context, namespace string) (int, error) {
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return 0, err
	}
	return len(vmis.Items), nil
}

// SettledAt returns an error until the cluster has the given number of members, all of them ready and of the given
// etcd version, as many virtual machines, and a status that says so.
func SettledAt(
	ctx context.Context,
	m *MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	version string,
) func() error {
	return func() error {
		members := m.Members()
		if len(members) != replicas {
			return fmt.Errorf("the member list is %v", members)
		}
		for _, name := range members {
			m.mu.Lock()
			ready := m.Ready[name]
			m.mu.Unlock()
			if !ready {
				return fmt.Errorf("%s is not ready", name)
			}
			v, err := MemberVersion(ctx, m.Namespace, name)
			if err != nil {
				return err
			}
			if v != version {
				return fmt.Errorf("%s runs etcd %s", name, v)
			}
		}
		machineCount, err := CountVirtualMachines(ctx, m.Namespace)
		if err != nil {
			return err
		}
		if machineCount != replicas {
			return fmt.Errorf("the cluster has %d virtual machines", machineCount)
		}
		status, err := EtcdStatus(ctx, e)()
		if err != nil {
			return err
		}
		if status.Phase != kubernetesimalv1alpha1.EtcdPhaseRunning || int(status.ReadyReplicas) != replicas {
			return fmt.Errorf("the status has the phase %s and %d ready replicas", status.Phase, status.ReadyReplicas)
		}
		return nil
	}
}

// ChangeEtcd changes the spec of an Etcd object.
func ChangeEtcd(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, change func(*kubernetesimalv1alpha1.Etcd)) {
	gomega.EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.Etcd
		if err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return err
		}
		change(&current)
		return K8sClient.Update(ctx, &current)
	}, Timeout, Interval).Should(gomega.Succeed())
}

func WithReplicas(replicas int32) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = &replicas }
}

func WithVersion(version string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Version = &version }
}

// MakeNotReady makes a member stop answering a health check, and has the operator see that at once, by writing the
// condition Ready of its EtcdNode as False. The operator would otherwise see it only at the next probe of the member,
// which comes three minutes after the last one for a member that is ready.
func MakeNotReady(ctx context.Context, m *MemberModel, name string) {
	m.Set(func(m *MemberModel) { m.Ready[name] = false })
	gomega.EventuallyWithOffset(1, func() error {
		var node kubernetesimalv1alpha1.EtcdNode
		if err := K8sClient.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &node); err != nil {
			return err
		}
		node.Status.WithReady(node.Generation, false, "the test made the member stop answering").DeepCopyInto(&node.Status)
		return K8sClient.Status().Update(ctx, &node)
	}, Timeout, Interval).Should(gomega.Succeed())
}

// HasLeft returns an error until the member of a name has left the member list, and then what done returns.
func HasLeft(m *MemberModel, name string, done func() error) func() error {
	return func() error {
		for _, left := range m.LeftMembers() {
			if left == name {
				return done()
			}
		}
		return fmt.Errorf("%s has not left the member list yet", name)
	}
}

// MemberOf returns an error unless the member of a name is in the member list.
func (m *MemberModel) MemberOf(name string) error {
	for _, member := range m.Members() {
		if member == name {
			return nil
		}
	}
	return fmt.Errorf("%s has left the member list %v", name, m.Members())
}
