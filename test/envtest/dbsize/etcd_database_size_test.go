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

package dbsize

import (
	"context"
	"slices"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-233 to ETCD-238 of docs/specs/etcd/spec.md, the condition DatabaseSizeWithinLimit of an Etcd
// object, with its rows of ETCD-113 and ETCD-112 for it. The fake members answer a status request with the database
// size in use and the space alarms that a test sets (harness.MemberModel).
//
// The prober checks a healthy cluster every three minutes, so a test that waits for a change without a restart of the
// operator waits up to five minutes, as ETCD-234 allows. Those tests make etcd report its cluster version, so that
// the cluster is healthy in every condition and the prober is on that interval, not on the one of a few seconds of a
// cluster that is not. The tests of what happens after a restart restart the
// operator to have the next check at once, which ETCD-236 and ETCD-238 are about.

const (
	// reportWithin is the time within which ETCD-234 and ETCD-238 say that the condition follows the sizes and the
	// alarms.
	reportWithin = 5 * time.Minute
	// gi is a gibibyte.
	gi = int64(1) << 30
)

// reportingVersion makes the etcd of a model report the cluster version of the minor version of the members, so that
// the condition VersionUpToDate is True once the members are ready.
func reportingVersion(m *harness.MemberModel) {
	m.ClusterVersion = "3.5.0"
}

// expectHealthy checks that every condition that the prober writes, but DatabaseSizeWithinLimit, is True, so that the
// prober checks the cluster every three minutes.
func expectHealthy(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	EventuallyWithOffset(1, harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(SatisfyAll(
		WithTransform((*kubernetesimalv1alpha1.EtcdStatus).IsReady, BeTrue()),
		WithTransform((*kubernetesimalv1alpha1.EtcdStatus).AreMembersHealthy, BeTrue()),
		WithTransform((*kubernetesimalv1alpha1.EtcdStatus).IsVersionUpToDate, BeTrue()),
	))
}

var _ = Describe("The condition DatabaseSizeWithinLimit of an Etcd object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		DeferCleanup(harness.ResetFakes)
	})

	// sortedMembers returns the members of a model in the byte order of their names.
	sortedMembers := func(m *harness.MemberModel) []string {
		members := m.Members()
		slices.Sort(members)
		return members
	}

	It("[ETCD-233] [ETCD-113] [ETCD-112] is absent before a member is counted, keeps what it has while no member "+
		"answers, and follows the members once one answers again", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, func(m *harness.MemberModel) {
			m.SetupFails = true
			m.DatabaseSizeInUse = gi
		})

		By("checking that there is no condition while the member is not set up")
		harness.WaitForNode(ctx, namespace)
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).Should(
			HaveField("Conditions", ContainElement(HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeReady))))
		Consistently(harness.DatabaseCondition(ctx, e), 15*time.Second, harness.Interval).Should(BeNil())

		By("setting the member up, whose database is above its warning size")
		m.Set(func(m *harness.MemberModel) { m.SetupFails = false })
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		member := m.Members()[0]
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beNearLimit([]string{member}, nil, harness.DefaultWarningSize))
		stored, err := harness.DatabaseCondition(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		var current kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
		Expect(stored.ObservedGeneration).To(Equal(current.Generation))
		Expect(stored.LastTransitionTime.IsZero()).To(BeFalse())
		Expect(stored.Message).NotTo(ContainSubstring(strconv.FormatInt(gi, 10)), "the message holds the size in use")

		By("making the member not answer a status request, with a database that is small now")
		m.Set(func(m *harness.MemberModel) {
			m.Silent[member] = true
			m.DatabaseSizeInUse = 0
		})
		// MembersHealthy is False meanwhile, so the cluster is checked every five seconds.
		Eventually(harness.EtcdStatus(ctx, e), harness.Timeout, harness.Interval).
			Should(WithTransform((*kubernetesimalv1alpha1.EtcdStatus).AreMembersHealthy, BeFalse()))
		Consistently(harness.DatabaseCondition(ctx, e), 20*time.Second, harness.Interval).Should(SatisfyAll(
			HaveField("Status", stored.Status),
			HaveField("Reason", stored.Reason),
			HaveField("Message", stored.Message),
			HaveField("LastTransitionTime", stored.LastTransitionTime),
		))

		By("letting the member answer again")
		m.Set(func(m *harness.MemberModel) { delete(m.Silent, member) })
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).Should(beWithinLimit())
		Expect(nearLimitEvents(ctx, e)()).To(HaveLen(1))
	})

	It("[ETCD-234] [ETCD-235] [ETCD-236] [ETCD-237] [ETCD-113] is False with NearLimit within five minutes after "+
		"the database reaches the warning size, records one event, changes nothing else, and is True within five "+
		"minutes after it falls below nine tenths of it", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, reportingVersion, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).Should(beWithinLimit())
		expectHealthy(ctx, e)
		members := sortedMembers(m)
		before := lookUntouched(ctx, m, e)
		Expect(before.ready).To(BeTrue())
		Expect(before.membersHealthy).To(BeTrue())

		By("growing the database of every member beyond the warning size")
		inUse := harness.DefaultWarningSize + 12345
		grown := time.Now()
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = inUse })
		Eventually(harness.DatabaseCondition(ctx, e), reportWithin, harness.Interval).
			Should(beNearLimit(members, nil, harness.DefaultWarningSize))
		Expect(time.Since(grown)).To(BeNumerically("<", reportWithin))
		reported, err := harness.DatabaseCondition(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		for _, size := range []int64{inUse, 2 * inUse} {
			Expect(reported.Message).NotTo(ContainSubstring(strconv.FormatInt(size, 10)),
				"the message holds a current size")
		}

		By("checking that one event names the same members")
		Eventually(nearLimitEvents(ctx, e), harness.Timeout, harness.Interval).Should(ConsistOf(SatisfyAll(
			names(members, nil), ContainSubstring(strconv.FormatInt(harness.DefaultWarningSize, 10)))))
		Expect(quotaEvents(ctx, e)()).To(BeEmpty())

		By("checking that nothing else changed")
		Expect(lookUntouched(ctx, m, e)).To(Equal(before))
		Expect(m.RecordedViolations()).To(BeEmpty())

		By("shrinking the database of every member below nine tenths of the warning size")
		shrunk := time.Now()
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = harness.DefaultWarningSize*9/10 - 1 })
		Eventually(harness.DatabaseCondition(ctx, e), reportWithin, harness.Interval).Should(beWithinLimit())
		Expect(time.Since(shrunk)).To(BeNumerically("<", reportWithin))
		Expect(nearLimitEvents(ctx, e)()).To(HaveLen(1), "an event was recorded when the condition became True")
		Expect(lookUntouched(ctx, m, e)).To(Equal(before))
	})

	It("[ETCD-233] [ETCD-234] [ETCD-235] [ETCD-236] [ETCD-113] is False with QuotaExceeded within five minutes "+
		"after a member lists the space alarm, records an event when the reason changes and when a new member is "+
		"named, and none after a restart or for the same members", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, reportingVersion, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).Should(beWithinLimit())
		expectHealthy(ctx, e)
		members := sortedMembers(m)
		first, second, third := members[0], members[1], members[2]

		By("growing the database of every member to the warning size, and restarting the operator")
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = harness.DefaultWarningSize })
		harness.RestartManager()
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beNearLimit(members, nil, harness.DefaultWarningSize))
		Eventually(nearLimitEvents(ctx, e), harness.Timeout, harness.Interval).Should(HaveLen(1))

		By("raising the space alarm for " + second)
		raised := time.Now()
		m.Set(func(m *harness.MemberModel) { m.SpaceAlarms[second] = true })
		Eventually(harness.DatabaseCondition(ctx, e), reportWithin, harness.Interval).
			Should(beQuotaExceeded([]string{second}, []string{first, third}))
		Expect(time.Since(raised)).To(BeNumerically("<", reportWithin))
		Eventually(quotaEvents(ctx, e), harness.Timeout, harness.Interval).Should(ConsistOf(
			names([]string{second}, []string{first, third})))

		By("restarting the operator, which records no further event for the same member")
		harness.RestartManager()
		Consistently(quotaEvents(ctx, e), 20*time.Second, harness.Interval).Should(HaveLen(1))
		Expect(harness.DatabaseCondition(ctx, e)()).To(beQuotaExceeded([]string{second}, []string{first, third}))

		By("raising the space alarm for " + first + " as well, and restarting the operator")
		m.Set(func(m *harness.MemberModel) { m.SpaceAlarms[first] = true })
		harness.RestartManager()
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beQuotaExceeded([]string{first, second}, []string{third}))
		Eventually(quotaEvents(ctx, e), harness.Timeout, harness.Interval).Should(ContainElement(
			names([]string{first, second}, []string{third})))
		Consistently(quotaEvents(ctx, e), 10*time.Second, harness.Interval).Should(HaveLen(2))

		By("disarming the alarm of " + second + ", which names fewer members, and restarting the operator")
		m.Set(func(m *harness.MemberModel) { delete(m.SpaceAlarms, second) })
		harness.RestartManager()
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beQuotaExceeded([]string{first}, []string{second, third}))
		Consistently(quotaEvents(ctx, e), 10*time.Second, harness.Interval).Should(HaveLen(2))

		By("disarming every alarm with a small database, and restarting the operator")
		m.Set(func(m *harness.MemberModel) {
			m.SpaceAlarms = map[string]bool{}
			m.DatabaseSizeInUse = 0
		})
		harness.RestartManager()
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).Should(beWithinLimit())
		Consistently(func() (int, error) {
			near, err := nearLimitEvents(ctx, e)()
			if err != nil {
				return 0, err
			}
			quota, err := quotaEvents(ctx, e)()
			return len(near) + len(quota), err
		}, 10*time.Second, harness.Interval).Should(Equal(3), "an event was recorded when the condition became True")
	})

	It("[ETCD-233] [ETCD-234] judges each member by its own memory while members of two sizes exist, and is True "+
		"within five minutes after every member was replaced by one with enough memory", func() {
		inUse := int64(500_000_000)
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, func(m *harness.MemberModel) {
			reportingVersion(m)
			m.DatabaseSizeInUse = inUse
		})
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 1, "3.5.1"))
		old := m.Members()
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).
			Should(beNearLimit(old, nil, harness.DefaultWarningSize))
		Eventually(nearLimitEvents(ctx, e), harness.Timeout, harness.Interval).Should(HaveLen(1))

		By("giving the members 3Gi, whose warning size is above the size in use")
		harness.ChangeEtcd(ctx, e, harness.WithVirtualMachine(1, "3Gi"))
		m.Drive(harness.AnyMember, harness.HasLeft(m, old[0], harness.SettledAt(ctx, m, e, 1, "3.5.1")))
		replaced := time.Now()
		expectHealthy(ctx, e)
		Eventually(harness.DatabaseCondition(ctx, e), reportWithin, harness.Interval).Should(beWithinLimit())
		Expect(time.Since(replaced)).To(BeNumerically("<", reportWithin))
		// A new member that the condition had named while the old one was there would have recorded an event.
		Expect(nearLimitEvents(ctx, e)()).To(HaveLen(1))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})

var _ = Describe("An upgrade from a version without the condition DatabaseSizeWithinLimit", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		DeferCleanup(harness.ResetFakes)
	})

	It("[ETCD-238] [ETCD-234] [ETCD-236] gives a cluster that is already above the warning size the condition "+
		"within five minutes after the operator starts, with one event, and replaces nothing", func() {
		e, m := harness.NewEtcdWithPreparedModel(ctx, namespace, reportingVersion, harness.WithReplicas(3))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.5.1"))
		Eventually(harness.DatabaseCondition(ctx, e), harness.Timeout, harness.Interval).Should(beWithinLimit())
		expectHealthy(ctx, e)
		members := m.Members()

		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})

		By("removing the condition, which the earlier version did not write, and growing the database meanwhile")
		Eventually(func() error {
			var current kubernetesimalv1alpha1.Etcd
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
				return err
			}
			meta.RemoveStatusCondition(&current.Status.Conditions,
				kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
			return harness.K8sClient.Status().Update(ctx, &current)
		}, harness.Timeout, harness.Interval).Should(Succeed())
		Expect(harness.DatabaseCondition(ctx, e)()).To(BeNil())
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = harness.DefaultWarningSize })
		before := lookUntouched(ctx, m, e)

		By("starting the operator of this version")
		harness.StartManager()
		started = true
		start := time.Now()
		Eventually(harness.DatabaseCondition(ctx, e), reportWithin, harness.Interval).
			Should(beNearLimit(members, nil, harness.DefaultWarningSize))
		Expect(time.Since(start)).To(BeNumerically("<", reportWithin))
		Eventually(nearLimitEvents(ctx, e), harness.Timeout, harness.Interval).Should(HaveLen(1))
		Consistently(nearLimitEvents(ctx, e), 10*time.Second, harness.Interval).Should(HaveLen(1))

		By("checking that nothing was replaced and that no command ran")
		Expect(lookUntouched(ctx, m, e)).To(Equal(before))
		Expect(m.RecordedViolations()).To(BeEmpty())
		condition, err := harness.DatabaseCondition(ctx, e)()
		Expect(err).NotTo(HaveOccurred())
		Expect(condition.LastTransitionTime.Time).To(BeTemporally(">=", start.Add(-time.Second)))
		Expect(metav1.Now().Time).To(BeTemporally(">=", condition.LastTransitionTime.Time))
	})
})
