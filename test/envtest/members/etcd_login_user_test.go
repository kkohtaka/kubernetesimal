/*
MIT License

# Copyright (c) 2022 Kazumasa Kohtaka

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
package members

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These tests claim ETCD-121 and ETCD-123 to ETCD-125 of docs/specs/etcd/spec.md, and the part of ETCD-023 that is
// about earlier members: the operator logs in to a member as the user that the cloud-config of the member set up, and
// an upgrade from a version that did not create the login user keeps the members that version created.
//
// envtest cannot run v0.1.0, so a test makes earlier members by stopping the operator, turning the user data of its
// members into the form that v0.1.0 gave it, without the annotation that records the login user, and starting the
// operator again, as an upgrade does. The cloud-config that the members get is checked by the tests of ETCD-120 and
// ETCD-122 in the cluster suite, and that cloud-init creates the user is shown by the end-to-end tests.

// identities returns the UIDs of the EtcdNode objects and of the virtual machines of a namespace, by name.
func identities(ctx context.Context, namespace string) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		uids := map[string]types.UID{}
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for i := range nodes.Items {
			uids["EtcdNode/"+nodes.Items[i].Name] = nodes.Items[i].UID
		}
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for i := range vmis.Items {
			uids["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
		}
		return uids, nil
	}
}

// upgrade stops the operator, makes every member of a namespace an earlier member, and starts the operator again. It
// returns the user data Secrets of the earlier members as it left them, and what callCounts returned while the
// operator was stopped: the members were set up by this version before they were made earlier members, and what the
// operator did before the upgrade is not what the tests check.
func upgrade(ctx context.Context, namespace string, m *harness.MemberModel) ([]corev1.Secret, map[string]int) {
	harness.StopManager()
	started := false
	DeferCleanup(func() {
		if !started {
			harness.StartManager()
		}
	})
	counts := callCounts(m)
	earlier := harness.MakeEarlierMembers(ctx, namespace)
	harness.StartManager()
	started = true
	return earlier, counts
}

// users returns the users that the operator logged in as to run some commands.
func users(calls []harness.CommandCall) []string {
	var names []string
	for _, call := range calls {
		names = append(names, call.User)
	}
	return names
}

// callCounts returns how many commands the operator has run on the machine of each member of a cluster so far.
func callCounts(m *harness.MemberModel) map[string]int {
	counts := map[string]int{}
	for _, name := range m.CalledMembers() {
		counts[name] = len(m.CallsOf(name))
	}
	return counts
}

// callsSince returns the commands that the operator ran on the machine of a member after callCounts returned since.
func callsSince(m *harness.MemberModel, name string, since map[string]int) []harness.CommandCall {
	return m.CallsOf(name)[since[name]:]
}

// leaveCallsSince returns the leave scripts that the operator ran on the machines of a cluster after callCounts
// returned since, by member.
func leaveCallsSince(m *harness.MemberModel, since map[string]int) map[string][]harness.CommandCall {
	calls := map[string][]harness.CommandCall{}
	for _, name := range m.CalledMembers() {
		for _, call := range callsSince(m, name, since) {
			if call.Command == harness.LeaveScript {
				calls[name] = append(calls[name], call)
			}
		}
	}
	return calls
}

// expectLoginUserMember checks that a member has a cloud-config as in ETCD-120 and ETCD-122, and that every command
// that the operator ran on its machine, of which there is at least one, ran as the login user.
func expectLoginUserMember(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, m *harness.MemberModel, name string) {
	node, err := harness.GetNodeOf(ctx, e.Namespace, name)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	keyPair := harness.GetSecret(ctx, e.Namespace, "ssh-keypair-"+e.Name)
	harness.ExpectOnlyTheLoginUser(harness.GetCloudConfig(ctx, harness.GetVirtualMachine(ctx, node)),
		keyPair.Data["ssh-publickey"])

	calls := m.CallsOf(name)
	ExpectWithOffset(1, calls).NotTo(BeEmpty(), "no command ran on the machine of %s", name)
	ExpectWithOffset(1, users(calls)).To(HaveEach(harness.LoginUser), "the users that %s was logged in to as", name)
}

var _ = Describe("The login user", func() {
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

	It("[ETCD-121] is the user that the operator logs in as, to set up a member and to run the leave script", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2))
		m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))

		harness.ChangeEtcd(ctx, e, harness.WithReplicas(1))
		Eventually(func() map[string][]harness.CommandCall { return leaveCallsSince(m, nil) },
			harness.BuildWithin, harness.Interval).ShouldNot(BeEmpty(), "no leave script ran")

		var all []harness.CommandCall
		for _, name := range m.CalledMembers() {
			all = append(all, m.CallsOf(name)...)
		}
		Expect(harness.Commands(all)).To(SatisfyAll(
			ContainElement(harness.SetupCommand),
			ContainElement(harness.LeaveScript),
		))
		Expect(users(all)).To(HaveEach(harness.LoginUser))
	})

	Describe("after an upgrade from a version that did not create it", func() {
		It("[ETCD-123] keeps the earlier members, without replacing, removing, or creating any of them again", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			members := m.Members()
			before, err := identities(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			Expect(before).To(HaveLen(6))
			left := len(m.LeftMembers())

			upgrade(ctx, namespace, m)
			for _, node := range harness.ListEtcdNodes(ctx, namespace) {
				harness.ReconcileNode(ctx, &node)
			}

			// A member that is not ready is probed every five seconds, and an EtcdNode is reconciled again within
			// that time. Three times that leaves the operator every chance to act.
			Consistently(identities(ctx, namespace), 15*time.Second, harness.Interval).Should(Equal(before))
			Expect(m.Members()).To(ConsistOf(members))
			Expect(m.LeftMembers()).To(HaveLen(left), "a member left the cluster after the upgrade")
			Expect(harness.EtcdStatus(ctx, e)()).To(SatisfyAll(
				HaveField("Phase", kubernetesimalv1alpha1.EtcdPhaseRunning),
				HaveField("ReadyReplicas", int32(3)),
			))
		})

		It("[ETCD-124] [ETCD-023] logs in to the earlier members as fedora, sets up one that was not set up yet, "+
			"and leaves their user data and console password alone", func() {
			password := corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "login"},
				StringData: map[string]string{"password": "correct horse: battery #staple"},
			}
			Expect(harness.K8sClient.Create(ctx, &password)).To(Succeed())
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(2),
				func(e *kubernetesimalv1alpha1.Etcd) {
					e.Spec.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
						Key:                  "password",
					}
				})
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 2, "3.5.1"))
			setUp := m.Members()

			By("adding a member whose virtual machine does not run yet")
			harness.KubeVirt.Hold(namespace)
			DeferCleanup(func() { _ = harness.KubeVirt.Release(ctx, namespace) })
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(3))
			var pending string
			Eventually(func() error {
				for _, node := range harness.ListEtcdNodes(ctx, namespace) {
					if node.Status.UserDataRef != nil && node.Status.VirtualMachineInstanceRef != nil &&
						!slices.Contains(setUp, node.Name) {
						pending = node.Name
						return nil
					}
				}
				return errors.New("the third member has no user data and virtual machine yet")
			}, harness.Timeout, harness.Interval).Should(Succeed())
			Expect(m.CallsOf(pending)).To(BeEmpty(), "the member %s was set up before the upgrade", pending)

			By("upgrading the operator")
			earlier, upgraded := upgrade(ctx, namespace, m)
			Expect(earlier).To(HaveLen(3))
			Expect(harness.KubeVirt.Release(ctx, namespace)).To(Succeed())

			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
			Expect(m.Members()).To(ContainElement(pending))
			Expect(m.CallsOf(pending)).NotTo(BeEmpty(), "the member %s was not set up", pending)
			Expect(users(m.CallsOf(pending))).To(HaveEach(harness.EarlierLoginUser))

			By("leaving the user data of the earlier members as it was")
			for _, secret := range earlier {
				var current corev1.Secret
				Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&secret), &current)).To(Succeed())
				Expect(current.UID).To(Equal(secret.UID))
				Expect(current.Data).To(Equal(secret.Data), "the user data %s changed", secret.Name)

				// So the console password still belongs to the default user of the image, fedora, and the
				// cloud-config creates no login user.
				var config map[string]any
				Expect(yaml.Unmarshal(current.Data["userdata"], &config)).To(Succeed())
				Expect(config).To(HaveKeyWithValue("password", "correct horse: battery #staple"))
				Expect(config).NotTo(HaveKey("users"))
			}

			By("removing an earlier member")
			harness.ChangeEtcd(ctx, e, harness.WithReplicas(2))
			Eventually(func() map[string][]harness.CommandCall { return leaveCallsSince(m, upgraded) },
				harness.BuildWithin, harness.Interval).ShouldNot(BeEmpty(), "no leave script ran")
			for name, calls := range leaveCallsSince(m, upgraded) {
				Expect(users(calls)).To(HaveEach(harness.EarlierLoginUser), "the leave script of %s", name)
			}
		})

		It("[ETCD-125] adds a member with the login user when spec.replicas is increased", func() {
			e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
			m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
			earlier := m.Members()
			_, upgraded := upgrade(ctx, namespace, m)

			harness.ChangeEtcd(ctx, e, harness.WithReplicas(4))
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 4, "3.5.1"))

			var added []string
			for _, name := range m.Members() {
				if !slices.Contains(earlier, name) {
					added = append(added, name)
				}
			}
			Expect(added).To(HaveLen(1))
			expectLoginUserMember(ctx, e, m, added[0])
			for _, name := range earlier {
				Expect(users(callsSince(m, name, upgraded))).NotTo(ContainElement(harness.LoginUser),
					"the earlier member %s was logged in to as the login user", name)
			}
		})

		It("[ETCD-125] replaces the earlier members with members with the login user when spec.version changes",
			func() {
				e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
				m.Drive(harness.AnyMember, harness.SettledWithoutFirstMember(ctx, m, e, 3, "3.5.1"))
				earlier := m.Members()
				upgrade(ctx, namespace, m)

				harness.ChangeEtcd(ctx, e, harness.WithVersion("3.5.6"))
				m.Drive(harness.AnyMember, func() error {
					if err := harness.SettledAt(ctx, m, e, 3, "3.5.6")(); err != nil {
						return err
					}
					for _, name := range m.Members() {
						if slices.Contains(earlier, name) {
							return fmt.Errorf("the earlier member %s is still a member", name)
						}
					}
					return nil
				})

				for _, name := range m.Members() {
					expectLoginUserMember(ctx, e, m, name)
				}
			})
	})
})
