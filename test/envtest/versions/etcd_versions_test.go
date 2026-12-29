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

package versions

import (
	"context"
	"fmt"
	"sort"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-205, ETCD-206, ETCD-209, and the rows of the condition VersionUpToDate of ETCD-113 of
// docs/specs/etcd/spec.md. The model of the cluster reports the cluster version of etcd that a test sets, through the
// cluster Service, and the test arranges the versions that the members run by changing spec.version and holding the
// new members back.

const (
	// withinAMinute is the bound of ETCD-205 and ETCD-206.
	withinAMinute = time.Minute

	// beyondProbes is how long a test watches that something stays as it is: longer than a few probes of the
	// cluster, which come every five seconds while VersionUpToDate is not True.
	beyondProbes = 20 * time.Second
)

// haveVersionUpToDate matches a status whose condition VersionUpToDate has a value, a reason, and a message that
// message accepts, with the fields of ETCD-112.
func haveVersionUpToDate(status metav1.ConditionStatus, reason string, message types.GomegaMatcher) types.GomegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
		HaveField("Status", status),
		HaveField("Reason", reason),
		HaveField("Message", message),
		HaveField("LastTransitionTime.Time", Not(BeZero())),
		HaveField("ObservedGeneration", BeNumerically(">", 0)),
	)))
}

// upToDate matches a status whose condition VersionUpToDate is True, and has observed the given generation.
func upToDate(generation int64) types.GomegaMatcher {
	return SatisfyAll(
		haveVersionUpToDate(metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdReasonUpToDate, Not(BeEmpty())),
		HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
			HaveField("ObservedGeneration", generation),
		))),
	)
}

// membersOfAnotherVersion matches a status whose condition VersionUpToDate has the reason MembersOfAnotherVersion
// and a message that names spec.version, the number of members that run it, and the number of the others.
func membersOfAnotherVersion(version string, running, others int) types.GomegaMatcher {
	return haveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion,
		SatisfyAll(
			ContainSubstring(version),
			MatchRegexp(fmt.Sprintf(`\b%d members? runs? %s\b`, running, version)),
			MatchRegexp(fmt.Sprintf(`\b%d members? runs? another version\b`, others)),
		))
}

// notReported matches a status whose condition VersionUpToDate has the reason ClusterVersionNotReported and a
// message that holds why.
func notReported(why string) types.GomegaMatcher {
	return haveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported,
		ContainSubstring(why))
}

// clusterVersionHigher matches a status whose condition VersionUpToDate has the reason ClusterVersionHigher and a
// message that names both versions, says that the operator does not take the cluster back to an earlier minor version,
// and names the minor version to change to. It does not say that etcd cannot go back, since etcd can (decision 115).
func clusterVersionHigher(clusterVersion, version, minor string) types.GomegaMatcher {
	return haveVersionUpToDate(metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher,
		SatisfyAll(
			ContainSubstring(clusterVersion),
			ContainSubstring(version),
			ContainSubstring("the operator does not take a cluster back to an earlier minor version"),
			Not(ContainSubstring("etcd cannot go back")),
			ContainSubstring("change spec.version to a version of "+minor),
		))
}

// generationOf returns the metadata.generation of the Etcd object e.
func generationOf(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) int64 {
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	return current.Generation
}

// nodesOfVersion returns the names of the EtcdNode objects of a namespace whose member runs a version, in order.
func nodesOfVersion(ctx context.Context, namespace, version string) func() ([]string, error) {
	return func() ([]string, error) {
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range nodes.Items {
			if nodes.Items[i].Spec.Version == version {
				names = append(names, nodes.Items[i].Name)
			}
		}
		sort.Strings(names)
		return names, nil
	}
}

// nodeUIDs returns the UIDs of the EtcdNode objects of the given names.
func nodeUIDs(ctx context.Context, namespace string, names []string) (map[string]k8stypes.UID, error) {
	uids := map[string]k8stypes.UID{}
	for _, name := range names {
		var node kubernetesimalv1alpha1.EtcdNode
		if err := harness.K8sClient.Get(ctx, k8stypes.NamespacedName{Namespace: namespace, Name: name}, &node); err != nil {
			return nil, err
		}
		if !node.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("%s is being deleted", name)
		}
		uids[name] = node.UID
	}
	return uids, nil
}

// kept returns an error once one of the members of the given names is gone, is being deleted, has another UID, or
// has left the member list.
func kept(ctx context.Context, m *harness.MemberModel, want map[string]k8stypes.UID) func() error {
	return func() error {
		names := make([]string, 0, len(want))
		for name := range want {
			names = append(names, name)
		}
		got, err := nodeUIDs(ctx, m.Namespace, names)
		if err != nil {
			return err
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("the members were %v and are %v", want, got)
		}
		for _, name := range names {
			if err := m.MemberOf(name); err != nil {
				return err
			}
		}
		return nil
	}
}

// ofVersion lets the members of one etcd version become ready.
func ofVersion(ctx context.Context, namespace, version string) func(string) bool {
	return func(name string) bool {
		v, err := harness.MemberVersion(ctx, namespace, name)
		return err == nil && v == version
	}
}

// replacing makes the members of a model keep the rules of ETCD-061 and ETCD-052 while they are replaced.
func replacing(replicas int) func(*harness.MemberModel) {
	return func(m *harness.MemberModel) {
		m.MinReady = replicas
		m.MaxMembers = replicas + 1
		m.LeaveBeforeMachineGoes = true
	}
}

var _ = Describe("The version of an etcd cluster", func() {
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

	It("[ETCD-205] [ETCD-206] [ETCD-113] shows each moment of an update from 3.6.18 to 3.7.5, each within one minute",
		func() {
			e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, replacing(3),
				harness.WithReplicas(3), harness.WithVersion("3.6.18"))
			m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.6.0" })
			m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.6.18"))
			status := harness.EtcdStatus(ctx, e)

			By("before the change: status.version is 3.6.18, and the condition is True")
			Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
				HaveField("Version", "3.6.18"),
				upToDate(generationOf(ctx, e)),
			))

			By("changing spec.version to 3.7.5, and holding the first new member back")
			harness.ChangeEtcd(ctx, e, harness.WithVersion("3.7.5"))
			generation := generationOf(ctx, e)
			Eventually(nodesOfVersion(ctx, namespace, "3.7.5"), harness.Timeout, harness.Interval).Should(HaveLen(1))
			Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
				HaveField("Version", "3.6.18"),
				membersOfAnotherVersion("3.7.5", 1, 3),
			))

			By("letting the members be replaced, while etcd keeps the cluster version 3.6.0")
			m.Drive(ofVersion(ctx, namespace, "3.7.5"), harness.SettledAt(ctx, m, e, 3, "3.7.5"))
			Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
				HaveField("Version", "3.6.18"),
				notReported("has not raised"),
			))
			Consistently(status, beyondProbes, harness.Interval).Should(HaveField("Version", "3.6.18"))

			By("etcd not answering the request for its cluster version")
			m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "" })
			Eventually(status, withinAMinute, harness.Interval).Should(notReported("cannot be reached"))
			Consistently(status, beyondProbes, harness.Interval).Should(HaveField("Version", "3.6.18"))

			By("etcd not having decided its cluster version")
			m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "not_decided" })
			Eventually(status, withinAMinute, harness.Interval).Should(notReported("has not decided"))
			Consistently(status, beyondProbes, harness.Interval).Should(HaveField("Version", "3.6.18"))

			By("etcd reporting a cluster version of a higher minor version than spec.version")
			m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.8.0" })
			Eventually(status, withinAMinute, harness.Interval).Should(clusterVersionHigher("3.8.0", "3.7.5", "3.8"))
			Consistently(status, beyondProbes, harness.Interval).Should(HaveField("Version", "3.6.18"))

			By("etcd raising its cluster version to 3.7.0: the update is complete")
			m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
			Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
				HaveField("Version", "3.7.5"),
				upToDate(generation),
			))
			Expect(m.RecordedViolations()).To(BeEmpty())
		})

	It("[ETCD-205] [ETCD-206] [ETCD-113] lowers status.version within one minute after the first member of a lower "+
		"patch version is created", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, replacing(3),
			harness.WithReplicas(3), harness.WithVersion("3.7.5"))
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.7.5"))
		status := harness.EtcdStatus(ctx, e)
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.7.5"),
			upToDate(generationOf(ctx, e)),
		))
		old, err := nodesOfVersion(ctx, namespace, "3.7.5")()
		Expect(err).NotTo(HaveOccurred())
		uids, err := nodeUIDs(ctx, namespace, old)
		Expect(err).NotTo(HaveOccurred())

		By("changing spec.version to 3.7.4, and holding the first new member back")
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.7.4"))
		generation := generationOf(ctx, e)
		Eventually(nodesOfVersion(ctx, namespace, "3.7.4"), harness.Timeout, harness.Interval).Should(HaveLen(1))
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.7.4"),
			membersOfAnotherVersion("3.7.4", 1, 3),
		))
		Expect(kept(ctx, m, uids)()).To(Succeed(), "an old member was removed before the new one was ready")

		By("letting the members be replaced")
		m.Drive(ofVersion(ctx, namespace, "3.7.4"), harness.SettledAt(ctx, m, e, 3, "3.7.4"))
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.7.4"),
			upToDate(generation),
		))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})

	It("[ETCD-205] [ETCD-206] [ETCD-113] has no status.version and reports ClusterVersionNotReported until the first "+
		"member answers, and then shows the version within one minute", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithVersion("3.6.18"))
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.6.0" })
		status := harness.EtcdStatus(ctx, e)

		Eventually(status, withinAMinute, harness.Interval).Should(notReported("cannot be reached"))
		Consistently(status, beyondProbes, harness.Interval).Should(SatisfyAll(
			HaveField("Version", BeEmpty()),
			notReported("cannot be reached"),
		))

		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.6.18"))
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.6.18"),
			upToDate(generationOf(ctx, e)),
		))
	})

	It("[ETCD-209] [ETCD-113] keeps the members of the minor version that etcd reports while spec.version is lower, "+
		"and removes the member of the lower version once spec.version is changed forward again", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, replacing(3),
			harness.WithReplicas(3), harness.WithVersion("3.6.18"))
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.6.0" })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.6.18"))
		status := harness.EtcdStatus(ctx, e)
		Eventually(status, withinAMinute, harness.Interval).Should(HaveField("Version", "3.6.18"))

		By("updating to 3.7.5, while etcd has not raised its cluster version yet")
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.7.5"))
		m.Drive(ofVersion(ctx, namespace, "3.7.5"), harness.SettledAt(ctx, m, e, 3, "3.7.5"))
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.6.18"),
			notReported("has not raised"),
		))
		updated, err := nodesOfVersion(ctx, namespace, "3.7.5")()
		Expect(err).NotTo(HaveOccurred())
		Expect(updated).To(HaveLen(3))
		uids, err := nodeUIDs(ctx, namespace, updated)
		Expect(err).NotTo(HaveOccurred())

		By("changing spec.version back to 3.6.18, which status.version lets through, while etcd raises its " +
			"cluster version to 3.7.0")
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.6.18"))
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		Eventually(nodesOfVersion(ctx, namespace, "3.6.18"), harness.Timeout, harness.Interval).Should(HaveLen(1))
		lower, err := nodesOfVersion(ctx, namespace, "3.6.18")()
		Expect(err).NotTo(HaveOccurred())
		Eventually(status, withinAMinute, harness.Interval).Should(clusterVersionHigher("3.7.0", "3.6.18", "3.7"))
		Consistently(kept(ctx, m, uids), beyondProbes, harness.Interval).Should(Succeed())
		Expect(status()).To(clusterVersionHigher("3.7.0", "3.6.18", "3.7"))

		By("changing spec.version forward to 3.7.5, the version that those members run")
		harness.ChangeEtcd(ctx, e, harness.WithVersion("3.7.5"))
		generation := generationOf(ctx, e)
		Eventually(func() error {
			names, err := nodesOfVersion(ctx, namespace, "3.6.18")()
			if err != nil {
				return err
			}
			if len(names) > 0 {
				return fmt.Errorf("the members of 3.6.18 are %v", names)
			}
			return harness.HasLeft(m, lower[0], func() error { return nil })()
		}, harness.BuildWithin, harness.Interval).Should(Succeed())
		Expect(m.DeletedMachines()).To(ContainElement(lower[0]))
		Expect(kept(ctx, m, uids)()).To(Succeed())
		Eventually(status, withinAMinute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.7.5"),
			upToDate(generation),
		))
		Consistently(kept(ctx, m, uids), beyondProbes, harness.Interval).Should(Succeed())
		Expect(m.Members()).To(ConsistOf(updated))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
