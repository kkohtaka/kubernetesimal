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

package comeback

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	kubevirtv1 "kubevirt.io/api/core/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/etcd/spec.md on members whose virtual machines are created again,
// which step 2 of #503 is about: a member with a data disk comes back with its data and keeps its place in the
// cluster (ETCD-174), with certificates and a peer URL for its new address (ETCD-175, ETCD-136); a member that was
// added but has not started keeps one entry in the member list (ETCD-176); etcd never starts without its data
// (ETCD-177); and a member without a data disk is not set up again (ETCD-178).

const (
	// version is the etcd version of the clusters of these tests.
	version = "3.5.1"
	// diskSize is the size of the data disks of these tests.
	diskSize = "4Gi"
	// quietFor is how long a test watches that the operator does not do something.
	quietFor = 10 * time.Second
	// clusterProbedWithin is how long the condition MembersHealthy of a cluster whose members were healthy may take
	// to change: the operator probes such a cluster every three minutes.
	clusterProbedWithin = 4 * time.Minute
)

// machineOf returns the VirtualMachineInstance of a member.
func machineOf(ctx context.Context, namespace, name string) (*kubevirtv1.VirtualMachineInstance, error) {
	var vmi kubevirtv1.VirtualMachineInstance
	if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &vmi); err != nil {
		return nil, err
	}
	return &vmi, nil
}

// deleteMachine deletes the VirtualMachineInstance of a member, as a user or a failure of a node does, tells the
// model that its etcd is gone, and returns the UID and the address of the instance.
func deleteMachine(ctx context.Context, m *harness.MemberModel, name string) (types.UID, string) {
	vmi, err := machineOf(ctx, m.Namespace, name)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	m.MachineGone(name)
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, vmi)).To(Succeed())
	return vmi.UID, harness.AddressOf(vmi)
}

// stopMachine makes the VirtualMachineInstance of a member report a phase in which it has stopped, as KubeVirt does
// when the guest shuts down or fails, tells the model that its etcd is gone, and returns the UID of the instance.
func stopMachine(
	ctx context.Context,
	m *harness.MemberModel,
	name string,
	phase kubevirtv1.VirtualMachineInstancePhase,
) types.UID {
	var uid types.UID
	m.MachineGone(name)
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		vmi, err := machineOf(ctx, m.Namespace, name)
		if err != nil {
			return err
		}
		uid = vmi.UID
		vmi.Status.Phase = phase
		return harness.K8sClient.Update(ctx, vmi)
	})).To(Succeed())
	return uid
}

// newMachine returns the VirtualMachineInstance of a member once it is another one than the instance of the UID old
// and has an address.
func newMachine(ctx context.Context, namespace, name string, old types.UID) func() (*kubevirtv1.VirtualMachineInstance, error) {
	return func() (*kubevirtv1.VirtualMachineInstance, error) {
		vmi, err := machineOf(ctx, namespace, name)
		if err != nil {
			return nil, err
		}
		if vmi.UID == old {
			return nil, fmt.Errorf("the virtual machine of %s is still the one of the UID %s", name, old)
		}
		if harness.AddressOf(vmi) == "" {
			return nil, fmt.Errorf("the new virtual machine of %s has no address yet", name)
		}
		return vmi, nil
	}
}

// setups returns the setup scripts that the operator ran on the machine of a member, in order, with when it ran them.
func setups(m *harness.MemberModel, name string) []harness.CommandCall {
	var calls []harness.CommandCall
	for _, call := range m.CallsOf(name) {
		if call.Command == harness.SetupCommand {
			calls = append(calls, call)
		}
	}
	return calls
}

// expectsData returns whether a setup script expects data on the data disk of the member.
func expectsData(call harness.CommandCall) bool {
	_, parsed, err := harness.ParseSetup(call.Stdin)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return parsed.ExpectData
}

// cameBack returns an error until the member of a name is set up in a virtual machine other than the one of the UID
// old, as its EtcdNode records it, and the cluster has settled at replicas members.
func cameBack(
	ctx context.Context,
	m *harness.MemberModel,
	e *kubernetesimalv1alpha1.Etcd,
	name string,
	old types.UID,
	replicas int,
) func() error {
	settled := harness.SettledAt(ctx, m, e, replicas, version)
	return func() error {
		vmi, err := newMachine(ctx, m.Namespace, name, old)()
		if err != nil {
			return err
		}
		node, err := harness.GetNodeOf(ctx, m.Namespace, name)
		if err != nil {
			return err
		}
		if node.Status.ProvisionedVirtualMachineInstanceUID != vmi.UID {
			return fmt.Errorf("%s is set up in the virtual machine of the UID %q, not in the new one %s", name,
				node.Status.ProvisionedVirtualMachineInstanceUID, vmi.UID)
		}
		return settled()
	}
}

// buildCluster builds a cluster of replicas members, with a data disk each when withDisk is true, and returns it with
// its model once every member is ready.
func buildCluster(
	ctx context.Context,
	namespace string,
	replicas int32,
	withDisk bool,
) (*kubernetesimalv1alpha1.Etcd, *harness.MemberModel) {
	changes := []func(*kubernetesimalv1alpha1.Etcd){harness.WithReplicas(replicas)}
	if withDisk {
		changes = append(changes, harness.WithDataDisk(diskSize, ""))
	}
	e, m := harness.NewEtcdWithModel(ctx, namespace, changes...)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, int(replicas), version))
	return e, m
}

// firstMemberOf returns the name of the first member of the cluster of a model: the member whose EtcdNode is marked as
// the first one, which started the cluster.
func firstMemberOf(ctx context.Context, m *harness.MemberModel) string {
	var first []string
	for _, node := range harness.ListEtcdNodes(ctx, m.Namespace) {
		if node.Spec.AsFirstNode {
			first = append(first, node.Name)
		}
	}
	ExpectWithOffset(1, first).To(HaveLen(1), "the cluster has not exactly one first member")
	ExpectWithOffset(1, m.MemberOf(first[0])).To(Succeed())
	return first[0]
}

// noNewCluster expects that no setup script of a list starts etcd as a new cluster.
func noNewCluster(calls []harness.CommandCall) {
	for _, call := range calls {
		config, _, err := harness.ParseSetup(call.Stdin)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, config.InitialClusterState).NotTo(Equal("new"),
			"a setup script at %s starts etcd as a new cluster", call.At)
	}
}

// notAnswering makes the member of a name not answer a status request at its client URL, as a member whose etcd does
// not run, while every other member answers.
func notAnswering(name string) {
	harness.EtcdCluster.AnswerMemberStatus(func(clientURL string) error {
		if clientURL == harness.MemberURL(name) {
			return fmt.Errorf("unable to get the status of the etcd member at %s: the fake member does not answer",
				clientURL)
		}
		return nil
	})
}

// nodeReady returns the status of the condition Ready of the EtcdNode of a member, or nothing while it has none.
func nodeReady(ctx context.Context, namespace, name string) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return "", err
		}
		for _, condition := range node.Status.Conditions {
			if condition.Type == kubernetesimalv1alpha1.EtcdNodeConditionTypeReady {
				return condition.Status, nil
			}
		}
		return "", nil
	}
}

// provisioned returns whether the EtcdNode of a member has the condition Provisioned True.
func provisioned(ctx context.Context, namespace, name string) func() (bool, error) {
	return func() (bool, error) {
		node, err := harness.GetNodeOf(ctx, namespace, name)
		if err != nil {
			return false, err
		}
		return node.Status.IsProvisioned(), nil
	}
}

// peerAddressOf returns the IP address that the peer certificate in the Secret member-tls-<member> of a member names.
func peerAddressOf(secret *corev1.Secret) string {
	block, _ := pem.Decode(secret.Data["peer.crt"])
	ExpectWithOffset(1, block).NotTo(BeNil(), "the Secret %s has no peer certificate", secret.Name)
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, certificate.IPAddresses).To(HaveLen(1))
	return certificate.IPAddresses[0].String()
}

// memberTLS returns the Secret member-tls-<member> of a member.
func memberTLS(ctx context.Context, namespace, name string) *corev1.Secret {
	return harness.GetSecret(ctx, namespace, "member-tls-"+name)
}

// callsSince returns the requests of a method that the operator made to etcd at a target since a moment.
func callsSince(method, target string, since time.Time) []harness.EtcdCall {
	var calls []harness.EtcdCall
	for _, call := range harness.EtcdCluster.CallsTo(method, target) {
		if !call.At.Before(since) {
			calls = append(calls, call)
		}
	}
	return calls
}

var _ = Describe("Members whose virtual machines are created again", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[ETCD-174] [ETCD-175] [ETCD-136] sets up a member with a data disk again in a new virtual machine with the "+
		"same claim, with new certificates and peer URL, and keeps its place in the cluster", func() {
		e, m := buildCluster(ctx, namespace, 3, true)
		name := m.Members()[1]
		ids, added, left := m.IDs(), m.Added(), m.LeftMembers()
		removals := m.RemovedThroughTheCluster()
		setUpBefore := len(setups(m, name))
		cluster := harness.GetClusterAddress(ctx, e)

		By("deleting the virtual machine of " + name)
		start := time.Now()
		old, oldAddress := deleteMachine(ctx, m, name)
		m.Drive(harness.AnyMember, cameBack(ctx, m, e, name, old, 3))

		vmi, err := newMachine(ctx, namespace, name, old)()
		Expect(err).NotTo(HaveOccurred())
		address := harness.AddressOf(vmi)
		Expect(address).NotTo(Equal(oldAddress), "the fake KubeVirt gives every new machine a new address")
		Expect(harness.DataDiskOf(vmi)).To(Equal(harness.DataDiskClaimName(name)),
			"the new virtual machine does not attach the claim of the member")

		// The member is set up again, expecting its data, and keeps its name and its identifier; no member is
		// added or removed (ETCD-174).
		calls := setups(m, name)
		Expect(calls).To(HaveLen(setUpBefore+1), "the member was not set up exactly once again")
		comeback := calls[len(calls)-1]
		Expect(expectsData(comeback)).To(BeTrue(), "the setup of the member that comes back does not expect data")
		Expect(m.IDs()).To(Equal(ids))
		Expect(m.Added()).To(Equal(added))
		Expect(m.LeftMembers()).To(Equal(left))
		Expect(m.RemovedThroughTheCluster()).To(Equal(removals))
		Expect(callsSince(harness.EtcdMethodAddLearner, cluster, start)).To(BeEmpty())
		Expect(callsSince(harness.EtcdMethodMemberRemove, cluster, start)).To(BeEmpty())

		// The certificates are issued again for the new address, and the setup gets exactly those (ETCD-175,
		// ETCD-136).
		secret := memberTLS(ctx, namespace, name)
		Expect(peerAddressOf(secret)).To(Equal(address))
		config, parsed, err := harness.ParseSetup(comeback.Stdin)
		Expect(err).NotTo(HaveOccurred())
		for path, key := range map[string]string{
			"/etc/etcd/pki/server.crt": "server.crt",
			"/etc/etcd/pki/server.key": "server.key",
			"/etc/etcd/pki/peer.crt":   "peer.crt",
			"/etc/etcd/pki/peer.key":   "peer.key",
		} {
			Expect(parsed.Files).To(HaveKey(path))
			Expect(parsed.Files[path].Content).To(Equal(secret.Data[key]), path)
		}
		Expect(config.InitialAdvertisePeerURLs).To(Equal("https://" + address + ":2380"))

		// The peer URL is changed through the cluster Service before the member is set up, since the other
		// members answer (ETCD-175).
		Expect(m.PeerURLOf(name)).To(Equal("https://" + address + ":2380"))
		Expect(m.Updates()).To(Equal([]string{name + "=https://" + address + ":2380"}))
		updates := callsSince(harness.EtcdMethodMemberUpdate, cluster, start)
		Expect(updates).NotTo(BeEmpty(), "the peer URL was not changed through the cluster Service")
		Expect(updates[0].At).To(BeTemporally("<", comeback.At), "the peer URL was changed after the setup")
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	DescribeTable("[ETCD-174] deletes a virtual machine of a member with a data disk that has stopped within one "+
		"minute, and sets the member up again in a new one",
		func(phase kubevirtv1.VirtualMachineInstancePhase) {
			e, m := buildCluster(ctx, namespace, 3, true)
			name := m.Members()[0]
			ids, added := m.IDs(), m.Added()

			By("making the virtual machine of " + name + " report the phase " + string(phase))
			old := stopMachine(ctx, m, name, phase)
			Eventually(func() (types.UID, error) {
				vmi, err := machineOf(ctx, namespace, name)
				if apierrors.IsNotFound(err) {
					return "", nil
				}
				if err != nil {
					return "", err
				}
				return vmi.UID, nil
			}, time.Minute, harness.Interval).ShouldNot(Equal(old), "the stopped virtual machine was not deleted")
			m.Drive(harness.AnyMember, cameBack(ctx, m, e, name, old, 3))

			vmi, err := newMachine(ctx, namespace, name, old)()
			Expect(err).NotTo(HaveOccurred())
			Expect(harness.DataDiskOf(vmi)).To(Equal(harness.DataDiskClaimName(name)))
			calls := setups(m, name)
			Expect(expectsData(calls[len(calls)-1])).To(BeTrue())
			Expect(m.IDs()).To(Equal(ids))
			Expect(m.Added()).To(Equal(added))
			Expect(m.RecordedViolations()).To(BeEmpty())
		},
		Entry("Failed", kubevirtv1.Failed),
		Entry("Succeeded", kubevirtv1.Succeeded),
	)

	It("[ETCD-175] changes the peer URL of the only member of a cluster that comes back right after its setup, at "+
		"its own address, and the member is not ready until then", func() {
		e, m := buildCluster(ctx, namespace, 1, true)
		name := m.Members()[0]
		ids := m.IDs()

		By("deleting the virtual machine of " + name + " while the member does not take a new peer URL")
		m.Set(func(m *harness.MemberModel) { m.RefuseUpdates = true })
		start := time.Now()
		old, _ := deleteMachine(ctx, m, name)
		var vmi *kubevirtv1.VirtualMachineInstance
		Eventually(func() (err error) {
			vmi, err = newMachine(ctx, namespace, name, old)()
			return err
		}, harness.Timeout, harness.Interval).Should(Succeed())
		address := harness.AddressOf(vmi)
		Eventually(func() int { return len(setups(m, name)) }, harness.Timeout, harness.Interval).
			Should(BeNumerically(">", 0))
		Eventually(func() []harness.EtcdCall {
			return callsSince(harness.EtcdMethodMemberUpdate, address+":2379", start)
		}, harness.Timeout, harness.Interval).ShouldNot(BeEmpty(), "the peer URL was not changed at the member")

		// The model answers a health check of the member once it runs, but its entry has the old peer URL.
		m.Set(func(m *harness.MemberModel) { m.Ready[name] = true })
		Consistently(nodeReady(ctx, namespace, name), quietFor, harness.Interval).
			ShouldNot(Equal(metav1.ConditionTrue), "the member was ready with the old peer URL")

		By("letting the member take its new peer URL")
		m.Set(func(m *harness.MemberModel) { m.RefuseUpdates = false })
		m.Drive(harness.AnyMember, cameBack(ctx, m, e, name, old, 1))

		Expect(m.PeerURLOf(name)).To(Equal("https://" + address + ":2380"))
		Expect(m.IDs()).To(Equal(ids))
		// The setup runs again in every pass until the peer URL is changed, so the first change at the member is
		// compared with the first setup of the comeback.
		var comeback *harness.CommandCall
		for _, call := range setups(m, name) {
			if call.At.After(start) {
				comeback = &call
				break
			}
		}
		Expect(comeback).NotTo(BeNil())
		updates := callsSince(harness.EtcdMethodMemberUpdate, address+":2379", start)
		Expect(updates[0].At).To(BeTemporally(">", comeback.At), "the peer URL was changed before the setup")
		Expect(updates[0].TLSConfig).NotTo(BeNil())
		Expect(updates[0].TLSConfig.ServerName).To(Equal(fmt.Sprintf("%s.%s.svc", name, namespace)))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-175] [ETCD-136] keeps the certificates of a member that comes back at the address it had, and does "+
		"not change its peer URL", func() {
		e, m := buildCluster(ctx, namespace, 3, true)
		name := m.Members()[2]
		before := memberTLS(ctx, namespace, name)
		vmi, err := machineOf(ctx, namespace, name)
		Expect(err).NotTo(HaveOccurred())
		harness.KubeVirt.ReuseAddress(namespace, name, harness.AddressOf(vmi))
		start := time.Now()

		old, oldAddress := deleteMachine(ctx, m, name)
		m.Drive(harness.AnyMember, cameBack(ctx, m, e, name, old, 3))

		vmi, err = newMachine(ctx, namespace, name, old)()
		Expect(err).NotTo(HaveOccurred())
		Expect(harness.AddressOf(vmi)).To(Equal(oldAddress))
		after := memberTLS(ctx, namespace, name)
		Expect(after.UID).To(Equal(before.UID))
		Expect(after.ResourceVersion).To(Equal(before.ResourceVersion))
		calls := setups(m, name)
		_, parsed, err := harness.ParseSetup(calls[len(calls)-1].Stdin)
		Expect(err).NotTo(HaveOccurred())
		Expect(parsed.Files["/etc/etcd/pki/peer.crt"].Content).To(Equal(before.Data["peer.crt"]))
		Expect(m.Updates()).To(BeEmpty())
		for _, call := range harness.EtcdCluster.Calls {
			Expect(call.Method == harness.EtcdMethodMemberUpdate && call.At.After(start)).To(BeFalse(),
				"the peer URL was changed at %s", call.Target)
		}
	})

	DescribeTable("[ETCD-176] keeps one entry for a member that was added but has not started, when its virtual "+
		"machine is created again",
		func(withDisk, sameAddress bool) {
			e, m := buildCluster(ctx, namespace, 1, withDisk)
			added := len(m.Added())

			By("adding a member whose setup fails")
			m.Set(func(m *harness.MemberModel) { m.SetupFails = true })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			var name string
			Eventually(func() int {
				all := m.Added()
				if len(all) > added {
					name = all[added]
				}
				return len(all)
			}, harness.Timeout, harness.Interval).Should(Equal(added + 1))
			Eventually(func() int { return len(setups(m, name)) }, harness.Timeout, harness.Interval).
				Should(BeNumerically(">", 0))
			Expect(m.Started(name)).To(BeFalse())

			By("deleting its virtual machine, and letting the setup through once the new one runs")
			if sameAddress {
				vmi, err := machineOf(ctx, namespace, name)
				Expect(err).NotTo(HaveOccurred())
				harness.KubeVirt.ReuseAddress(namespace, name, harness.AddressOf(vmi))
			}
			old, oldAddress := deleteMachine(ctx, m, name)
			Eventually(newMachine(ctx, namespace, name, old), harness.Timeout, harness.Interval).ShouldNot(BeNil())
			m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 2, version))

			vmi, err := newMachine(ctx, namespace, name, old)()
			Expect(err).NotTo(HaveOccurred())
			if sameAddress {
				Expect(harness.AddressOf(vmi)).To(Equal(oldAddress))
			} else {
				Expect(harness.AddressOf(vmi)).NotTo(Equal(oldAddress))
			}
			Expect(m.Added()).To(HaveLen(added+1), "a second entry was added for the member")
			Expect(m.Members()).To(HaveLen(2))
			Expect(m.Members()).To(ContainElement(name))
			Expect(m.PeerURLOf(name)).To(Equal("https://" + harness.AddressOf(vmi) + ":2380"))
			Expect(m.RecordedViolations()).To(BeEmpty())
		},
		Entry("with a data disk and another address", true, false),
		Entry("without a data disk and with another address", false, false),
		Entry("with a data disk and the same address", true, true),
		Entry("without a data disk and with the same address", false, true),
	)

	It("[ETCD-177] does not start etcd, and the member is not ready, when the data disk of a member that comes "+
		"back holds no data of etcd", func() {
		e, m := buildCluster(ctx, namespace, 3, true)
		name := m.Members()[1]
		added, left := m.Added(), m.LeftMembers()
		removals := m.RemovedThroughTheCluster()
		setUpBefore := len(setups(m, name))

		By("deleting the virtual machine of " + name + ", whose disk comes back without data")
		m.Set(func(m *harness.MemberModel) { m.NoDataOnDisk = true })
		notAnswering(name)
		old, _ := deleteMachine(ctx, m, name)
		Eventually(func() int { return len(setups(m, name)) }, harness.Timeout, harness.Interval).
			Should(BeNumerically(">", setUpBefore), "the member was not set up again")
		calls := setups(m, name)
		Expect(expectsData(calls[len(calls)-1])).To(BeTrue())
		_, err := newMachine(ctx, namespace, name, old)()
		Expect(err).NotTo(HaveOccurred())

		// The cluster is probed every three minutes while its members are healthy.
		Eventually(harness.EtcdStatus(ctx, e), clusterProbedWithin, harness.Interval).Should(
			harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering, ContainSubstring(name)))
		Consistently(nodeReady(ctx, namespace, name), quietFor, harness.Interval).
			ShouldNot(Equal(metav1.ConditionTrue))
		Expect(m.Started(name)).To(BeTrue())
		Expect(provisioned(ctx, namespace, name)()).To(BeTrue(), "the member that had started lost Provisioned")
		Expect(m.Added()).To(Equal(added))
		Expect(m.LeftMembers()).To(Equal(left))
		Expect(m.RemovedThroughTheCluster()).To(Equal(removals))
		for _, controller := range []string{"etcdnode-reconciler", "etcd-reconciler"} {
			Expect(harness.OperatorErrors.Of(controller, namespace)).To(BeEmpty(), controller)
		}
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-177] creates neither a claim nor a virtual machine for a member that has started and whose claim is "+
		"gone", func() {
		_, m := buildCluster(ctx, namespace, 3, true)
		name := m.Members()[0]
		claims, err := harness.Claims(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		claim, ok := claims[harness.DataDiskClaimName(name)]
		Expect(ok).To(BeTrue())

		By("deleting the claim and then the virtual machine of " + name)
		Expect(harness.K8sClient.Delete(ctx, &claim)).To(Succeed())
		Eventually(func() bool {
			claims, err := harness.Claims(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			_, ok := claims[claim.Name]
			return ok
		}, harness.Timeout, harness.Interval).Should(BeFalse())
		deleteMachine(ctx, m, name)
		Eventually(func() bool {
			_, err := machineOf(ctx, namespace, name)
			return apierrors.IsNotFound(err)
		}, harness.Timeout, harness.Interval).Should(BeTrue())

		Consistently(func() error {
			claims, err := harness.Claims(ctx, namespace)
			if err != nil {
				return err
			}
			if _, ok := claims[claim.Name]; ok {
				return errors.New("the claim was created again")
			}
			if _, err := machineOf(ctx, namespace, name); err == nil {
				return errors.New("a virtual machine was created for the member")
			} else if !apierrors.IsNotFound(err) {
				return err
			}
			return nil
		}, time.Minute, harness.Interval).Should(Succeed())
	})

	It("[ETCD-178] does not set up a member without a data disk whose virtual machine is created again, and the "+
		"member is not ready", func() {
		e, m := buildCluster(ctx, namespace, 3, false)
		name := m.Members()[1]
		before := len(m.CallsOf(name))

		By("deleting the virtual machine of " + name)
		notAnswering(name)
		old, _ := deleteMachine(ctx, m, name)
		Eventually(newMachine(ctx, namespace, name, old), harness.Timeout, harness.Interval).ShouldNot(BeNil())

		// The cluster is probed every three minutes while its members are healthy.
		Eventually(harness.EtcdStatus(ctx, e), clusterProbedWithin, harness.Interval).Should(
			harness.HaveMembersUnhealthy(kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering, ContainSubstring(name)))
		// The model would answer a health check of the member, as a machine that runs an etcd that it was not set
		// up for would, so that only the operator keeps the member from being ready.
		m.Set(func(m *harness.MemberModel) { m.Ready[name] = true })
		Consistently(func() (int, error) {
			status, err := nodeReady(ctx, namespace, name)()
			if err != nil {
				return 0, err
			}
			if status == metav1.ConditionTrue {
				return 0, errors.New("the member is ready")
			}
			return len(m.CallsOf(name)), nil
		}, quietFor, harness.Interval).Should(Equal(before), "the operator ran a command on the new machine")
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-178] does not delete a virtual machine of a member without a data disk that has failed", func() {
		_, m := buildCluster(ctx, namespace, 3, false)
		name := m.Members()[2]

		old := stopMachine(ctx, m, name, kubevirtv1.Failed)
		Consistently(func() (kubevirtv1.VirtualMachineInstancePhase, error) {
			vmi, err := machineOf(ctx, namespace, name)
			if err != nil {
				return "", err
			}
			if vmi.UID != old {
				return "", fmt.Errorf("the virtual machine was created again")
			}
			return vmi.Status.Phase, nil
		}, quietFor, harness.Interval).Should(Equal(kubevirtv1.Failed))
	})
	It("[ETCD-155] sets the first member of a settled cluster with a data disk up again with its data, and starts no "+
		"new cluster, when its virtual machine is created again", func() {
		e, m := buildCluster(ctx, namespace, 3, true)
		first := firstMemberOf(ctx, m)
		ids, added, left := m.IDs(), m.Added(), m.LeftMembers()
		before := len(setups(m, first))

		By("deleting the virtual machine of the first member " + first)
		old, _ := deleteMachine(ctx, m, first)
		m.Drive(harness.AnyMember, cameBack(ctx, m, e, first, old, 3))

		calls := setups(m, first)[before:]
		Expect(calls).NotTo(BeEmpty(), "the first member was not set up again")
		for _, call := range calls {
			Expect(expectsData(call)).To(BeTrue(), "the setup of the first member that comes back does not expect data")
		}
		noNewCluster(calls)
		Expect(m.IDs()).To(Equal(ids))
		Expect(m.Added()).To(Equal(added))
		Expect(m.LeftMembers()).To(Equal(left))
		Expect(m.SecondClusters()).To(BeEmpty())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-155] runs no setup script for the first member of a settled cluster without a data disk, and starts no "+
		"new cluster, when its virtual machine is created again", func() {
		_, m := buildCluster(ctx, namespace, 3, false)
		first := firstMemberOf(ctx, m)
		before := len(setups(m, first))

		By("deleting the virtual machine of the first member " + first)
		notAnswering(first)
		old, _ := deleteMachine(ctx, m, first)
		Eventually(newMachine(ctx, namespace, first, old), harness.Timeout, harness.Interval).ShouldNot(BeNil())

		Consistently(func() []harness.CommandCall { return setups(m, first)[before:] }, quietFor, harness.Interval).
			Should(BeEmpty(), "the operator ran a setup script on the new machine of the first member")
		Expect(m.SecondClusters()).To(BeEmpty())
		Expect(m.MemberOf(first)).To(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
