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
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// What the tests of an upgrade of the operator need of the harness: the objects of a cluster that an earlier release
// stored are loaded into the API server instead of being built, so the fakes have to learn what those objects say,
// and two operators run side by side with leader election, as during an upgrade.

// OperatorLeaderElectionID is the name of the Lease of the leader election of the operator, as main.go names it.
const OperatorLeaderElectionID = "b197ccb6.kkohtaka.org"

// CRDDirectory returns the directory of the CustomResourceDefinitions of this checkout, which the suites install.
func CRDDirectory() string {
	return testdata("config", "crd", "bases")
}

// AdoptMembers makes the fakes play the members of an Etcd object whose EtcdNode objects and virtual machines were
// loaded rather than built by the operator in this suite: every EtcdNode of the namespace of the object that names a
// virtual machine and a member identifier is a voting member that runs, is ready, and has that identifier, with the
// address of its virtual machine as its peer URL. From then on the model plays the cluster as for one that it built.
func AdoptMembers(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *MemberModel {
	nodes := ListEtcdNodes(ctx, e.Namespace)
	m := newMemberModel(ctx, e.Namespace, func(m *MemberModel) {
		for i := range nodes {
			node := &nodes[i]
			if node.Status.VirtualMachineInstanceRef == nil || node.Status.MemberID == "" {
				continue
			}
			id, err := strconv.ParseUint(node.Status.MemberID, 16, 64)
			gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred(), "the member identifier of %s", node.Name)
			vmi := GetVirtualMachine(ctx, node)
			m.listed[node.Name] = true
			m.started[node.Name] = true
			m.Ready[node.Name] = true
			m.ids[node.Name] = id
			m.peerURLs[node.Name] = fmt.Sprintf("https://%s:2380", AddressOf(vmi))
			m.lastID = max(m.lastID, id)
		}
	})
	m.ServeEtcd(ctx, e)
	return m
}

// AvoidAddresses keeps the fake KubeVirt from giving a machine that starts from now on one of some addresses, which
// machines that were loaded rather than started in this suite have.
func (k *FakeKubeVirt) AvoidAddresses(addresses ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.avoided == nil {
		k.avoided = map[string]bool{}
	}
	for _, address := range addresses {
		k.avoided[address] = true
	}
}

// OperatorWrite is one write of an operator to the API server of the management cluster: its kind, such as Create or
// Patch, and the kind, the namespace, and the name of the object. At is when the operator made it.
type OperatorWrite struct {
	What string
	At   time.Time
}

// ElectingOperator is an operator with every controller, wired as the operator of the suite is, that runs with the
// leader election of main.go, as the Pod of the operator of a release does. Two of them play the operators of two
// releases during an upgrade.
type ElectingOperator struct {
	mu        sync.Mutex
	writes    []OperatorWrite
	electedAt time.Time
	stop      func()
	stoppedAt time.Time
}

// StartElectingOperator starts an operator that waits for the Lease OperatorLeaderElectionID of a namespace before
// it runs its controllers, and does not give the Lease up when it stops, as main.go does. The operator of the suite
// is to be stopped first, since it runs without leader election.
func StartElectingOperator(namespace string) *ElectingOperator {
	o := &ElectingOperator{}
	mgr := newManager(managerOptions{
		leaderElectionNamespace: namespace,
		onWrite: func(what string) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.writes = append(o.writes, OperatorWrite{What: what, At: time.Now()})
		},
	})
	stop := runManager(mgr)
	elected := mgr.Elected()
	go func() {
		<-elected
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.stoppedAt.IsZero() {
			o.electedAt = time.Now()
		}
	}()
	o.stop = stop
	return o
}

// ElectedAt returns when the operator came to hold the Lease, or the zero time while it does not.
func (o *ElectingOperator) ElectedAt() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.electedAt
}

// Writes returns the writes of the operator so far.
func (o *ElectingOperator) Writes() []OperatorWrite {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]OperatorWrite(nil), o.writes...)
}

// Stop stops the operator, as the end of its process does, and returns when it has stopped.
func (o *ElectingOperator) Stop() {
	o.stop()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.stoppedAt = time.Now()
}

// StoppedAt returns when the operator stopped, or the zero time while it runs.
func (o *ElectingOperator) StoppedAt() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stoppedAt
}

// describeWrite names a write for OperatorWrite.
func describeWrite(verb string, obj client.Object) string {
	return fmt.Sprintf("%s %s %s/%s", verb, kindOf(obj), obj.GetNamespace(), obj.GetName())
}

// Calls returns every command that the operator ran on any machine so far, in order.
func (r *FakeCommandRunner) Calls() []CommandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]CommandCall(nil), r.calls...)
}

// Calls returns every call that the operator made for any workload cluster so far, in order.
func (f *FakeWorkloadClusters) Calls() []WorkloadCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkloadCall(nil), f.calls...)
}
