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

package controllers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 8 of its plan is about: members are added
// and removed one at a time (ETCD-025, ETCD-050, ETCD-051), a replacement adds before it removes (ETCD-061), and the
// cluster ends up built from the latest specification (ETCD-063, ETCD-064). They also claim that the first member is
// replaced in that order (ETCD-065), and that no member is removed while no other member is ready (ETCD-066).

const (
	joinScript = "sudo /opt/bin/join-cluster.sh"

	// buildWithin is how long a test lets the operator build or change a cluster. Every member waits for the probe
	// of its machine, which comes every five seconds while the member is not ready.
	buildWithin = 5 * time.Minute

	// settle is how long a test waits before it makes a member ready. It gives the operator the chance to add or
	// remove another member in the meantime, which the model of the cluster would record.
	settle = 2 * time.Second
)

// etcdVersionPattern finds the etcd version in the scripts that set up etcd on a member.
var etcdVersionPattern = regexp.MustCompile(`--version=([0-9]+\.[0-9]+\.[0-9]+)`)

// memberModel plays the part of the etcd cluster of one Etcd object, as its members see it. A member joins the
// member list when the operator runs the start or the join script on its machine. It leaves the member list when the
// operator asks the cluster to remove it, or runs the leave script on its machine, which removes it as well. A member
// answers a health check once the test makes it ready. The cluster answers health checks and member lists through its
// Service while one of its members is ready, and removes a member through its Service while another member is ready,
// since the Service no longer reaches a member that is being removed.
//
// The model lets a member join a cluster that has no members, which etcd does not. That matters only for the first
// member of a new cluster, which the operator may remove before its replacement has joined: see
// https://github.com/kkohtaka/kubernetesimal/issues/350.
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
type memberModel struct {
	ctx            context.Context
	namespace      string
	clusterAddress string

	mu sync.Mutex
	// listed holds the names of the members in the member list.
	listed map[string]bool
	// ready holds the names of the members whose etcd answers.
	ready map[string]bool
	// leaving holds the names of the members whose leave script is running.
	leaving map[string]bool
	// left holds the names of the members that have left the member list, in order.
	left []string
	// ids holds the ID that the cluster gave each member that has joined, by name.
	ids map[string]uint64
	// lastID is the last ID that the cluster gave a member.
	lastID uint64
	// clusterDown makes the cluster not answer through its Service, whatever its members do.
	clusterDown bool
	// removals is the number of members that the operator removed through the cluster.
	removals int
	// machinesDeleted holds the names of the members whose virtual machines the operator deleted, in order.
	machinesDeleted []string
	// leader is the name of the member that was the leader when the cluster last looked. Use currentLeader.
	leader string
	// transfers holds the names of the members that handed the leadership to another member, in order.
	transfers []string
	// refuseLeaderMove makes the leader refuse to hand the leadership to another member.
	refuseLeaderMove bool

	// leaveTakes is how long the leave script runs.
	leaveTakes time.Duration
	// joinOnlyWhenReady turns on the rule of ETCD-025: a member joins only when every other member is ready.
	joinOnlyWhenReady bool
	// leaveOneAtATime turns on the rule of ETCD-051: a member starts leaving only when no other member is leaving.
	leaveOneAtATime bool
	// minReady turns on the first rule of ETCD-061, when it is not zero: the cluster keeps at least this many ready
	// members when one leaves.
	minReady int
	// maxMembers turns on the second rule of ETCD-061, when it is not zero: the cluster has at most this many
	// members when one joins.
	maxMembers int
	// leaveBeforeMachineGoes turns on the rule of ETCD-052: the virtual machine of a member is deleted only after the
	// member left the member list.
	leaveBeforeMachineGoes bool

	violations []string
}

// newEtcdWithModel creates an Etcd object, as newEtcd does, together with the model of its cluster.
//
// The model answers for the machines and the cluster before the object exists, so that it records every script that
// the operator runs, the start script of the first member included. The cluster address is known only once the
// operator has created the cluster Service, so the model learns it then. Until it does, the cluster does not answer
// through its Service, which is what a cluster without a ready member does.
func newEtcdWithModel(
	ctx context.Context,
	namespace string,
	changes ...func(*kubernetesimalv1alpha1.Etcd),
) (*kubernetesimalv1alpha1.Etcd, *memberModel) {
	m := &memberModel{
		ctx:       ctx,
		namespace: namespace,
		listed:    map[string]bool{},
		ready:     map[string]bool{},
		leaving:   map[string]bool{},
		ids:       map[string]uint64{},
	}
	machines.Answer(m.run)
	etcdCluster.AnswerHealth(m.health)
	etcdCluster.AnswerMemberList(m.memberList)
	etcdCluster.AnswerMemberStatus(func(string) error { return nil })
	etcdCluster.AnswerMemberRemove(m.memberRemove)
	etcdCluster.AnswerLeader(m.leaderAt)
	etcdCluster.AnswerMoveLeader(m.moveLeader)
	writes.BeforeDelete(m.beforeDelete)

	e := newEtcd(ctx, namespace, changes...)
	address := getClusterAddress(ctx, e)
	m.set(func(m *memberModel) { m.clusterAddress = address })
	return e, m
}

func (m *memberModel) set(change func(*memberModel)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

// nameAt returns the name of the member of the cluster whose machine has an address, or nothing for a machine of
// another cluster. The operator reaches the machine of a member through the cluster address of its peer Service, which
// its EtcdNode owns.
//
// The peer Service is found by its address and its owner, and not through the status of the EtcdNode: the operator can
// run a script on a machine in the same pass in which it creates the peer Service, before the status names it.
func (m *memberModel) nameAt(address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	var services corev1.ServiceList
	if err := k8sClient.List(m.ctx, &services, client.InNamespace(m.namespace)); err != nil {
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

func (m *memberModel) violate(format string, args ...any) {
	m.violations = append(m.violations, fmt.Sprintf(format, args...))
}

// run is what the machines of the cluster do with a command.
func (m *memberModel) run(call commandCall) error {
	name := m.nameAt(call.Address)
	if name == "" {
		return nil
	}
	switch call.Command {
	case startScript, joinScript:
		m.join(name)
	case leaveScript:
		m.leave(name)
	}
	return nil
}

func (m *memberModel) join(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listed[name] {
		// The operator ran the script again on a machine whose member has joined already.
		return
	}
	if m.joinOnlyWhenReady {
		for other := range m.listed {
			if !m.ready[other] {
				m.violate("%s joined while %s was not ready", name, other)
			}
		}
	}
	m.listed[name] = true
	m.lastID++
	m.ids[name] = m.lastID
	if m.maxMembers > 0 && len(m.listed) > m.maxMembers {
		m.violate("%s joined and made %d members, more than %d", name, len(m.listed), m.maxMembers)
	}
}

// leave takes a member out of the member list, which takes leaveTakes. A member that is not in the member list, or
// that is leaving already, does not leave again.
func (m *memberModel) leave(name string) {
	m.mu.Lock()
	if !m.listed[name] || m.leaving[name] {
		m.mu.Unlock()
		return
	}
	if m.leaveOneAtATime {
		for other := range m.leaving {
			m.violate("%s started leaving while %s was still in the member list", name, other)
		}
	}
	m.leaving[name] = true
	takes := m.leaveTakes
	m.mu.Unlock()

	time.Sleep(takes)

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leaving, name)
	if !m.listed[name] {
		return
	}
	wasLeader := m.currentLeader() == name
	delete(m.listed, name)
	delete(m.ready, name)
	m.left = append(m.left, name)
	if wasLeader {
		m.leader = ""
	}
	if m.minReady > 0 {
		if wasLeader {
			m.violate("%s left while it was the leader, and no member was ready until the cluster elected another "+
				"leader", name)
		} else if ready := m.readyCount(); ready < m.minReady {
			m.violate("%s left and left %d ready members, fewer than %d", name, ready, m.minReady)
		}
	}
}

// currentLeader returns the name of the leader, or nothing while the cluster has no ready member. A leader that is not
// ready or not in the member list is replaced by the ready member that joined first. The caller holds the lock.
func (m *memberModel) currentLeader() string {
	if m.leader != "" && m.listed[m.leader] && m.ready[m.leader] {
		return m.leader
	}
	m.leader = ""
	for name := range m.listed {
		if m.ready[name] && (m.leader == "" || m.ids[name] < m.ids[m.leader]) {
			m.leader = name
		}
	}
	return m.leader
}

// nameOfURL returns the name of the member that advertises a client URL. See memberURL.
func nameOfURL(clientURL string) string {
	return strings.TrimSuffix(strings.TrimPrefix(clientURL, "https://"), ":2379")
}

// leaderAt is what the member at a client URL answers when it is asked which member is the leader.
func (m *memberModel) leaderAt(clientURL string) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := nameOfURL(clientURL)
	if !m.listed[name] || !m.ready[name] {
		return 0, fmt.Errorf("unable to get the status of the etcd member at %s: the fake member does not answer",
			clientURL)
	}
	return m.ids[m.currentLeader()], nil
}

// moveLeader is what the member at a client URL does when it is asked to hand the leadership to another member.
func (m *memberModel) moveLeader(clientURL string, transfereeID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := nameOfURL(clientURL)
	if !m.listed[name] || !m.ready[name] {
		return fmt.Errorf("unable to move the leadership: the fake member at %s does not answer", clientURL)
	}
	if m.refuseLeaderMove {
		return errors.New("unable to move the leadership: etcdserver: request timed out, leader transfer took too long")
	}
	if m.currentLeader() != name {
		return errors.New("unable to move the leadership: etcdserver: not leader")
	}
	for transferee, id := range m.ids {
		if id == transfereeID && transferee != name && m.listed[transferee] && m.ready[transferee] {
			m.leader = transferee
			m.transfers = append(m.transfers, name)
			return nil
		}
	}
	return errors.New("unable to move the leadership: etcdserver: bad leader transferee")
}

// leaderNow returns the name of the leader, or nothing while the cluster has none.
func (m *memberModel) leaderNow() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentLeader()
}

// handedOver returns the names of the members that handed the leadership to another member, in order.
func (m *memberModel) handedOver() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.transfers...)
}

// readyCount is the number of ready members in the member list. The caller holds the lock.
func (m *memberModel) readyCount() int {
	count := 0
	for name := range m.listed {
		if m.ready[name] {
			count++
		}
	}
	return count
}

// isClusterAddress says whether the operator reaches the cluster through its Service at an address. No address is
// the cluster address before the model has learned it.
func (m *memberModel) isClusterAddress(address string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clusterAddress != "" && address == m.clusterAddress
}

func (m *memberModel) health(address string) (bool, error) {
	if m.isClusterAddress(address) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.clusterDown && m.readyCount() > 0, nil
	}
	name := m.nameAt(address)
	m.mu.Lock()
	defer m.mu.Unlock()
	return name != "" && m.listed[name] && m.ready[name], nil
}

func (m *memberModel) memberList(address string) ([]etcdclient.Member, error) {
	m.mu.Lock()
	down := m.clusterDown
	m.mu.Unlock()
	if !m.isClusterAddress(address) || down {
		return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
	}
	var members []etcdclient.Member
	for _, name := range m.members() {
		m.mu.Lock()
		id := m.ids[name]
		m.mu.Unlock()
		members = append(members, etcdclient.Member{ID: id, Name: name, ClientURLs: []string{memberURL(name)}})
	}
	return members, nil
}

// memberRemove is what the cluster does when the operator asks it through its Service to remove a member.
func (m *memberModel) memberRemove(address string, id uint64) error {
	m.mu.Lock()
	name := ""
	for n, i := range m.ids {
		if i == id && m.listed[n] {
			name = n
		}
	}
	answers := false
	for other := range m.listed {
		answers = answers || (other != name && m.ready[other])
	}
	if m.clusterAddress == "" || address != m.clusterAddress || m.clusterDown || !answers {
		m.mu.Unlock()
		return fmt.Errorf("unable to remove the etcd member %x: the fake cluster does not answer", id)
	}
	if name == "" {
		m.mu.Unlock()
		return fmt.Errorf("unable to remove the etcd member %x: etcdserver: member not found", id)
	}
	m.removals++
	m.mu.Unlock()

	m.leave(name)
	return nil
}

// beforeDelete is told about every object that the operator deletes. It checks the rule of ETCD-052 when the object
// is the virtual machine of a member of the cluster.
func (m *memberModel) beforeDelete(obj client.Object) {
	vmi, ok := obj.(*kubevirtv1.VirtualMachineInstance)
	if !ok || vmi.Namespace != m.namespace {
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
	m.machinesDeleted = append(m.machinesDeleted, name)
	if m.leaveBeforeMachineGoes && m.listed[name] {
		m.violate("the virtual machine of %s was deleted while %s was in the member list", name, name)
	}
}

// removedThroughTheCluster returns the number of members that the operator removed through the cluster.
func (m *memberModel) removedThroughTheCluster() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removals
}

// deletedMachines returns the names of the members whose virtual machines the operator deleted, in order.
func (m *memberModel) deletedMachines() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.machinesDeleted...)
}

// members returns the names of the members in the member list, sorted.
func (m *memberModel) members() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for name := range m.listed {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// leftMembers returns the names of the members that have left the member list, in order.
func (m *memberModel) leftMembers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.left...)
}

func (m *memberModel) recordedViolations() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.violations...)
}

// notReady returns a member in the member list that is not ready and that mayBeReady accepts, or nothing.
func (m *memberModel) notReady(mayBeReady func(string) bool) string {
	for _, name := range m.members() {
		m.mu.Lock()
		ready := m.ready[name]
		m.mu.Unlock()
		if !ready && mayBeReady(name) {
			return name
		}
	}
	return ""
}

// drive makes members ready one at a time, as they join, until done returns no error. It makes only members ready
// that mayBeReady accepts. Before it makes a member ready, it waits a moment, in which the operator could add or
// remove another member.
func (m *memberModel) drive(mayBeReady func(string) bool, done func() error) {
	deadline := time.Now().Add(buildWithin)
	for {
		err := done()
		if err == nil {
			return
		}
		ExpectWithOffset(1, time.Now().Before(deadline)).To(BeTrue(), "not done after %s: %v", buildWithin, err)
		if name := m.notReady(mayBeReady); name != "" {
			time.Sleep(settle)
			m.set(func(m *memberModel) { m.ready[name] = true })
		}
		time.Sleep(interval)
	}
}

// anyMember lets every member become ready.
func anyMember(string) bool { return true }

// memberVersion returns the etcd version that the operator gave the member of a name, which the scripts in the
// cloud-init data of its machine install.
func memberVersion(ctx context.Context, namespace, name string) (string, error) {
	var node kubernetesimalv1alpha1.EtcdNode
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
		return "", err
	}
	if node.Status.UserDataRef == nil {
		return "", fmt.Errorf("the machine of %s has no cloud-init data yet", name)
	}
	var userData corev1.Secret
	if err := k8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: namespace, Name: node.Status.UserDataRef.Name},
		&userData,
	); err != nil {
		return "", err
	}
	// The scripts are files that the cloud-config writes, encoded in base64.
	var config struct {
		WriteFiles []struct {
			Encoding string `json:"encoding"`
			Content  string `json:"content"`
			Path     string `json:"path"`
		} `json:"write_files"`
	}
	if err := yaml.Unmarshal(userData.Data["userdata"], &config); err != nil {
		return "", err
	}
	for _, file := range config.WriteFiles {
		if file.Path != "/opt/bin/start-cluster.sh" && file.Path != "/opt/bin/join-cluster.sh" {
			continue
		}
		content := []byte(file.Content)
		if file.Encoding == "b64" {
			decoded, err := base64.StdEncoding.DecodeString(file.Content)
			if err != nil {
				return "", err
			}
			content = decoded
		}
		if found := etcdVersionPattern.FindSubmatch(content); found != nil {
			return string(found[1]), nil
		}
	}
	return "", fmt.Errorf("the cloud-init data of %s names no etcd version", name)
}

// ofVersion lets the members of one etcd version become ready.
func ofVersion(ctx context.Context, namespace, version string) func(string) bool {
	return func(name string) bool {
		v, err := memberVersion(ctx, namespace, name)
		return err == nil && v == version
	}
}

// countVirtualMachines returns the number of VirtualMachineInstance objects of a namespace.
func countVirtualMachines(ctx context.Context, namespace string) (int, error) {
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := k8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return 0, err
	}
	return len(vmis.Items), nil
}

// settledWithoutFirstMember is settledAt, and also returns an error while a member is the first member of the cluster.
//
// The operator replaces the first member of a new cluster once, which is a known limitation. It can do that after the
// cluster has reached its size, so a cluster that settledAt accepts can still be about to add a member and remove the
// first one. A test that records what the operator does from then on waits with this instead.
func settledWithoutFirstMember(
	ctx context.Context,
	m *memberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	version string,
) func() error {
	settled := settledAt(ctx, m, e, replicas, version)
	return func() error {
		if err := settled(); err != nil {
			return err
		}
		for _, name := range m.members() {
			var node kubernetesimalv1alpha1.EtcdNode
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: m.namespace, Name: name}, &node); err != nil {
				return err
			}
			if node.Spec.AsFirstNode {
				return fmt.Errorf("%s is the first member, which the operator has not replaced yet", name)
			}
		}
		return nil
	}
}

// settledAt returns an error until the cluster has the given number of members, all of them ready and of the given
// etcd version, as many virtual machines, and a status that says so.
func settledAt(
	ctx context.Context,
	m *memberModel,
	e *kubernetesimalv1alpha1.Etcd,
	replicas int,
	version string,
) func() error {
	return func() error {
		members := m.members()
		if len(members) != replicas {
			return fmt.Errorf("the member list is %v", members)
		}
		for _, name := range members {
			m.mu.Lock()
			ready := m.ready[name]
			m.mu.Unlock()
			if !ready {
				return fmt.Errorf("%s is not ready", name)
			}
			v, err := memberVersion(ctx, m.namespace, name)
			if err != nil {
				return err
			}
			if v != version {
				return fmt.Errorf("%s runs etcd %s", name, v)
			}
		}
		machineCount, err := countVirtualMachines(ctx, m.namespace)
		if err != nil {
			return err
		}
		if machineCount != replicas {
			return fmt.Errorf("the cluster has %d virtual machines", machineCount)
		}
		status, err := etcdStatus(ctx, e)()
		if err != nil {
			return err
		}
		if status.Phase != kubernetesimalv1alpha1.EtcdPhaseRunning || int(status.ReadyReplicas) != replicas {
			return fmt.Errorf("the status has the phase %s and %d ready replicas", status.Phase, status.ReadyReplicas)
		}
		return nil
	}
}

// changeEtcd changes the spec of an Etcd object.
func changeEtcd(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, change func(*kubernetesimalv1alpha1.Etcd)) {
	EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.Etcd
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return err
		}
		change(&current)
		return k8sClient.Update(ctx, &current)
	}, timeout, interval).Should(Succeed())
}

func withReplicas(replicas int32) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = &replicas }
}

func withVersion(version string) func(*kubernetesimalv1alpha1.Etcd) {
	return func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Version = &version }
}

// makeNotReady makes a member stop answering a health check, and has the operator see that at once, by writing the
// condition Ready of its EtcdNode as False. The operator would otherwise see it only at the next probe of the member,
// which comes three minutes after the last one for a member that is ready.
func makeNotReady(ctx context.Context, m *memberModel, name string) {
	m.set(func(m *memberModel) { m.ready[name] = false })
	EventuallyWithOffset(1, func() error {
		var node kubernetesimalv1alpha1.EtcdNode
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: m.namespace, Name: name}, &node); err != nil {
			return err
		}
		node.Status.WithReady(false, "the test made the member stop answering").DeepCopyInto(&node.Status)
		return k8sClient.Status().Update(ctx, &node)
	}, timeout, interval).Should(Succeed())
}

// nodesKept returns an error once one of the EtcdNodes of the given names is gone or being deleted, or the member of
// one of them has left the member list.
func nodesKept(ctx context.Context, m *memberModel, names ...string) func() error {
	return func() error {
		for _, name := range names {
			var node kubernetesimalv1alpha1.EtcdNode
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: m.namespace, Name: name}, &node); err != nil {
				return err
			}
			if !node.DeletionTimestamp.IsZero() {
				return fmt.Errorf("%s is being deleted", name)
			}
		}
		listed := m.members()
		for _, name := range names {
			found := false
			for _, member := range listed {
				found = found || member == name
			}
			if !found {
				return fmt.Errorf("%s has left the member list %v", name, listed)
			}
		}
		return nil
	}
}

// hasLeft returns an error until the member of a name has left the member list, and then what done returns.
func hasLeft(m *memberModel, name string, done func() error) func() error {
	return func() error {
		for _, left := range m.leftMembers() {
			if left == name {
				return done()
			}
		}
		return fmt.Errorf("%s has not left the member list yet", name)
	}
}

var _ = Describe("An etcd cluster that changes one member at a time", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		resetFakes()
		namespace = newNamespace(ctx)
	})

	AfterEach(func() {
		resetFakes()
	})

	It("[ETCD-025] adds the members of a new cluster one at a time, each after the previous one is ready", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
		m.set(func(m *memberModel) { m.joinOnlyWhenReady = true })

		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))

		Expect(m.recordedViolations()).To(BeEmpty())
	})

	It("[ETCD-050] adds members one at a time when the replicas are increased, and keeps the members that exist",
		func() {
			e, m := newEtcdWithModel(ctx, namespace)
			// The first member is replaced right after the cluster becomes ready for the first time (ETCD-065). The
			// cluster has settled at one member only once that replacement is over, so the replicas are increased
			// after it, and the members added from then on are the ones of the increase.
			Eventually(m.members, timeout, interval).Should(HaveLen(1))
			first := m.members()[0]
			m.drive(anyMember, hasLeft(m, first, settledAt(ctx, m, e, 1, "3.5.1")))
			existing := m.members()
			leftBefore := m.leftMembers()

			m.set(func(m *memberModel) { m.joinOnlyWhenReady = true })
			changeEtcd(ctx, e, withReplicas(3))

			m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))

			Expect(m.recordedViolations()).To(BeEmpty())
			Expect(m.members()).To(ContainElements(existing))
			Expect(m.leftMembers()).To(Equal(leftBefore))
		})

	It("[ETCD-051] removes members one at a time when the replicas are decreased, each after the previous one left",
		func() {
			e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
			m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))

			// Leaving takes a while, so that the operator has the chance to remove a second member while the first
			// one is still in the member list.
			m.set(func(m *memberModel) {
				m.leaveTakes = 3 * time.Second
				m.leaveOneAtATime = true
			})
			changeEtcd(ctx, e, withReplicas(1))

			m.drive(anyMember, settledAt(ctx, m, e, 1, "3.5.1"))

			Expect(m.recordedViolations()).To(BeEmpty())
		})

	It("[ETCD-061] adds a member and waits until it is ready before it removes an old one, while it replaces them",
		func() {
			// With four members, the operator used to let one member be unavailable during a replacement.
			e, m := newEtcdWithModel(ctx, namespace, withReplicas(4))
			m.drive(anyMember, settledAt(ctx, m, e, 4, "3.5.1"))
			old := m.members()
			leader := m.leaderNow()
			Expect(old).To(ContainElement(leader))

			m.set(func(m *memberModel) {
				m.minReady = 4
				m.maxMembers = 5
			})
			changeEtcd(ctx, e, withVersion("3.5.6"))

			m.drive(anyMember, settledAt(ctx, m, e, 4, "3.5.6"))

			Expect(m.recordedViolations()).To(BeEmpty())
			for _, name := range old {
				Expect(m.members()).NotTo(ContainElement(name))
			}
			// The leader was an old member, and handed the leadership to another member before it was removed.
			Expect(m.handedOver()).To(ContainElement(leader))
		})

	It("[ETCD-063] ends up with members of the latest specification when it changes during a replacement", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))
		m.drive(anyMember, settledAt(ctx, m, e, 3, "3.5.1"))
		old := m.members()

		m.set(func(m *memberModel) {
			m.minReady = 3
			m.maxMembers = 4
		})
		changeEtcd(ctx, e, withVersion("3.5.6"))

		// The replacement is in progress once a member of the new version is ready and an old one has left.
		m.drive(ofVersion(ctx, namespace, "3.5.6"), func() error {
			for _, name := range m.leftMembers() {
				for _, o := range old {
					if name == o {
						return nil
					}
				}
			}
			return errors.New("no old member has left yet")
		})
		Expect(m.members()).To(ContainElement(BeElementOf(old)))

		changeEtcd(ctx, e, withVersion("3.5.7"))

		m.drive(ofVersion(ctx, namespace, "3.5.7"), settledAt(ctx, m, e, 3, "3.5.7"))

		Expect(m.recordedViolations()).To(BeEmpty())
	})

	It("[ETCD-065] replaces the first member by adding the new member and waiting until it is ready before it "+
		"removes the first one", func() {
		e, m := newEtcdWithModel(ctx, namespace)
		// When the first member leaves, the replacement is in the member list and ready, and it is the only other
		// member. Health checks through the cluster Service are not checked.
		m.set(func(m *memberModel) {
			m.minReady = 1
			m.maxMembers = 2
		})
		Eventually(m.members, timeout, interval).Should(HaveLen(1))
		first := m.members()[0]

		m.drive(anyMember, hasLeft(m, first, settledAt(ctx, m, e, 1, "3.5.1")))

		Expect(m.recordedViolations()).To(BeEmpty())
		Expect(m.leftMembers()).To(Equal([]string{first}))
	})

	It("[ETCD-066] keeps the first member while it is not ready and its replacement is not ready yet", func() {
		e, m := newEtcdWithModel(ctx, namespace)
		// No member leaves without leaving a ready member behind.
		m.set(func(m *memberModel) { m.minReady = 1 })
		Eventually(m.members, timeout, interval).Should(HaveLen(1))
		first := m.members()[0]

		// The first member becomes ready, the cluster with it, and the operator adds the replacement of the first
		// member, which does not become ready yet.
		m.drive(func(name string) bool { return name == first }, func() error {
			if members := m.members(); len(members) != 2 {
				return fmt.Errorf("the member list is %v", members)
			}
			return nil
		})

		// The first member stops being ready for a while. The replacement is not ready either, so removing the first
		// member would leave the cluster without a ready member.
		makeNotReady(ctx, m, first)
		Consistently(nodesKept(ctx, m, first), 15*time.Second, interval).Should(Succeed())

		// The first member becomes ready again, and the replacement goes on.
		m.set(func(m *memberModel) { m.ready[first] = true })
		m.drive(anyMember, hasLeft(m, first, settledAt(ctx, m, e, 1, "3.5.1")))

		Expect(m.recordedViolations()).To(BeEmpty())
	})

	It("[ETCD-066] keeps the members while none of them is ready when the replicas are decreased", func() {
		e, m := newEtcdWithModel(ctx, namespace, withReplicas(2))
		m.drive(anyMember, settledAt(ctx, m, e, 2, "3.5.1"))
		members := m.members()

		m.set(func(m *memberModel) { m.minReady = 1 })
		for _, name := range members {
			makeNotReady(ctx, m, name)
		}
		// The operator decides from its cache, which may not hold the new status of both EtcdNodes yet. While it
		// sees one member as ready, it may remove the other one, as ETCD-066 allows. The ready replicas of the Etcd
		// object come from that cache, so they drop to zero only once the operator sees both members as not ready.
		Eventually(etcdStatus(ctx, e), timeout, interval).Should(HaveField("ReadyReplicas", BeZero()))
		changeEtcd(ctx, e, withReplicas(1))
		Consistently(nodesKept(ctx, m, members...), 15*time.Second, interval).Should(Succeed())

		// One member becomes ready again. The other one is not ready, and is removed now that a ready member
		// remains.
		kept := members[0]
		m.set(func(m *memberModel) { m.ready[kept] = true })
		m.drive(func(name string) bool { return name == kept }, settledAt(ctx, m, e, 1, "3.5.1"))

		Expect(m.recordedViolations()).To(BeEmpty())
		Expect(m.members()).To(Equal([]string{kept}))
	})

	It("[ETCD-064] builds the cluster from the latest specification when it changes before the first readiness",
		func() {
			e, m := newEtcdWithModel(ctx, namespace, withReplicas(3))

			// The first member joins and never becomes ready.
			Eventually(m.members, timeout, interval).Should(HaveLen(1))
			first := m.members()[0]
			Expect(memberVersion(ctx, namespace, first)).To(Equal("3.5.1"))
			Consistently(etcdStatus(ctx, e), 3*time.Second, interval).
				Should(HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseCreating))

			changeEtcd(ctx, e, withVersion("3.5.6"))

			m.drive(ofVersion(ctx, namespace, "3.5.6"), settledAt(ctx, m, e, 3, "3.5.6"))

			Expect(m.members()).NotTo(ContainElement(first))
			Expect(m.recordedViolations()).To(BeEmpty())
			// No other member had joined, so the first member was not asked about the leadership.
			Expect(etcdCluster.CallsTo(etcdMethodLeader, memberURL(first))).To(BeEmpty())
			Expect(etcdCluster.CallsTo(etcdMethodMoveLeader, memberURL(first))).To(BeEmpty())
		})
})

// memberOf returns an error unless the member of a name is in the member list.
func (m *memberModel) memberOf(name string) error {
	for _, member := range m.members() {
		if member == name {
			return nil
		}
	}
	return fmt.Errorf("%s has left the member list %v", name, m.members())
}
