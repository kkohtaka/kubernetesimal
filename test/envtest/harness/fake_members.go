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
	"errors"
	"fmt"
	"sync"

	"github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// HaveMembersHealthy matches a status whose condition MembersHealthy has the given value and a message that the
// given matcher accepts, with the lastTransitionTime and observedGeneration of ETCD-112. When the value is True, the
// reason is MembersHealthy, as ETCD-113 says. HaveMembersUnhealthy checks the reason of a value of False.
func HaveMembersHealthy(status metav1.ConditionStatus, message gomega.OmegaMatcher) gomega.OmegaMatcher {
	reason := gomega.Not(gomega.BeEmpty())
	if status == metav1.ConditionTrue {
		reason = gomega.Equal(kubernetesimalv1alpha1.EtcdReasonMembersHealthy)
	}
	return gomega.HaveField("Conditions", gomega.ContainElement(gomega.SatisfyAll(
		gomega.HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
		gomega.HaveField("Status", status),
		gomega.HaveField("Reason", reason),
		gomega.HaveField("Message", message),
		gomega.HaveField("LastTransitionTime.Time", gomega.Not(gomega.BeZero())),
		gomega.HaveField("ObservedGeneration", gomega.BeNumerically(">", 0)),
	)))
}

// HaveMembersUnhealthy matches a status whose condition MembersHealthy is False with the given reason of ETCD-113 and
// a message that the given matcher accepts.
func HaveMembersUnhealthy(reason string, message gomega.OmegaMatcher) gomega.OmegaMatcher {
	return gomega.SatisfyAll(
		HaveMembersHealthy(metav1.ConditionFalse, message),
		gomega.HaveField("Conditions", gomega.ContainElement(gomega.SatisfyAll(
			gomega.HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy),
			gomega.HaveField("Reason", reason),
		))),
	)
}

// MemberURL is the client URL that the fake cluster lists for a member.
func MemberURL(name string) string {
	return fmt.Sprintf("https://%s:2379", name)
}

// FakeMembers is what the fake etcd answers about one cluster. Tests change it while the operator probes.
type FakeMembers struct {
	mu sync.Mutex

	// ClusterAddress is where the operator reaches the cluster, through the cluster Service.
	ClusterAddress string
	// ClusterHealthy says whether the health check through the cluster Service succeeds.
	ClusterHealthy bool
	// HealthyMember is the address of the one member whose own health check succeeds, where the operator probes it
	// through the member's Service. When it is empty, no member's health check succeeds.
	HealthyMember string
	// List returns the member list of the cluster. Without it, the cluster does not list its members.
	List func() ([]etcdclient.Member, error)
	// Silent holds the client URLs of members that do not answer a status request.
	Silent map[string]bool
	// ClusterVersion is the cluster version that etcd reports through the cluster Service. When it is empty, etcd
	// does not answer the request for it.
	ClusterVersion string
}

func (m *FakeMembers) Set(change func(*FakeMembers)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

// Answer makes the fake etcd client answer from m.
func (m *FakeMembers) Answer() {
	EtcdCluster.AnswerHealth(func(address string) (bool, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if address == m.ClusterAddress {
			return m.ClusterHealthy, nil
		}
		return m.HealthyMember != "" && address == m.HealthyMember, nil
	})
	EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		m.mu.Lock()
		list := m.List
		m.mu.Unlock()
		if address != m.ClusterAddress || list == nil {
			return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
		}
		return list()
	})
	EtcdCluster.AnswerMemberStatus(func(clientURL string) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.Silent[clientURL] {
			return errors.New("the fake member does not answer")
		}
		return nil
	})
	EtcdCluster.AnswerClusterVersion(func(address string) (string, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if address != m.ClusterAddress || m.ClusterVersion == "" {
			return "", errors.New("unable to get the version of etcd: the fake cluster does not answer")
		}
		return m.ClusterVersion, nil
	})
}

// Listing returns a member list of the given names.
func Listing(names ...string) func() ([]etcdclient.Member, error) {
	return func() ([]etcdclient.Member, error) {
		var members []etcdclient.Member
		for _, name := range names {
			members = append(members, etcdclient.Member{Name: name, ClientURLs: []string{MemberURL(name)}})
		}
		return members, nil
	}
}

// AcceptMembershipChanges makes the fake etcd add every learner that the operator asks for and promote it at once,
// and list the members that it added, named once they are promoted, for each cluster address on its own, since the clusters of earlier tests keep
// running. A test that does not look at how members join, and that answers health checks itself, uses it so that
// every member after the first can join.
func AcceptMembershipChanges() {
	var (
		mu       sync.Mutex
		clusters = map[string][]etcdclient.Member{}
		lastID   uint64
	)
	EtcdCluster.AnswerMemberList(func(address string) ([]etcdclient.Member, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]etcdclient.Member(nil), clusters[address]...), nil
	})
	EtcdCluster.AnswerMemberAddAsLearner(func(address string, peerURLs []string) ([]etcdclient.Member, error) {
		mu.Lock()
		defer mu.Unlock()
		lastID++
		clusters[address] = append(clusters[address], etcdclient.Member{ID: lastID, PeerURLs: peerURLs, IsLearner: true})
		return append([]etcdclient.Member(nil), clusters[address]...), nil
	})
	EtcdCluster.AnswerMemberPromote(func(address string, id uint64) error {
		mu.Lock()
		defer mu.Unlock()
		members := clusters[address]
		for i := range members {
			if members[i].ID == id {
				// A learner is promoted once its etcd has started, which gives it a name in the member list.
				members[i].IsLearner = false
				members[i].Name = fmt.Sprintf("member-%d", id)
				return nil
			}
		}
		return fmt.Errorf("unable to promote the etcd member %x: etcdserver: member not found", id)
	})
}
