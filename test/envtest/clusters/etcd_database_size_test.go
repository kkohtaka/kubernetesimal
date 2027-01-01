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

package clusters

import (
	"context"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about the size of the database of the etcd cluster
// of a Cluster object, CLUSTER-161 and CLUSTER-162, end to end with the controllers of the layers and the fakes of the
// harness. The unit tests of controllers/cluster claim each row of the table of CLUSTER-161 and its message.

const (
	// databaseSizeType is the type of the condition of CLUSTER-161.
	databaseSizeType = "EtcdDatabaseSizeWithinLimit"
	// withinLimitMessage is the message of the condition when it is True.
	withinLimitMessage = "The database of the etcd cluster is below the size at which the operator warns."
	// etcdReportsWithin is the time within which the Etcd object follows the database of its members (ETCD-234). The
	// tests wait for the Etcd object first, and then give the Cluster object the minute of CLUSTER-161.
	etcdReportsWithin = 5 * time.Minute
)

// databaseSize matches a status whose condition EtcdDatabaseSizeWithinLimit has a status, a reason, and a message that
// matches.
func databaseSize(status metav1.ConditionStatus, reason string, message gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	return clusterCondition(databaseSizeType, status, reason, message)
}

// withinLimit matches a status whose condition EtcdDatabaseSizeWithinLimit is True.
func withinLimit() gomegatypes.GomegaMatcher {
	return databaseSize(metav1.ConditionTrue, "WithinLimit", Equal(withinLimitMessage))
}

// nearLimitMessage is the message of NearLimit for the Etcd object of a name.
func nearLimitMessage(etcd string) string {
	return fmt.Sprintf("The condition DatabaseSizeWithinLimit of the Etcd object %s is False with the reason "+
		"NearLimit, and its message names the members. spec.etcd.virtualMachine.memory of the Cluster object gives "+
		"the members more memory.", etcd)
}

// quotaExceededMessage is the message of QuotaExceeded for the Etcd object of a name.
func quotaExceededMessage(etcd string) string {
	return fmt.Sprintf("The condition DatabaseSizeWithinLimit of the Etcd object %s is False with the reason "+
		"QuotaExceeded, and its message says for which members the space alarm of etcd is raised.", etcd)
}

// etcdDatabaseReason returns a function that reads the reason of the condition DatabaseSizeWithinLimit of the Etcd
// object of a cluster, or an empty string while it does not have the condition.
func etcdDatabaseReason(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (string, error) {
	return func() (string, error) {
		var etcd kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd); err != nil {
			return "", err
		}
		c := meta.FindStatusCondition(etcd.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
		if c == nil {
			return "", nil
		}
		return c.Reason, nil
	}
}

// databaseChanges records every moment at which the condition EtcdDatabaseSizeWithinLimit of a Cluster object is not
// True with the reason WithinLimit, or has another lastTransitionTime than since.
type databaseChanges struct {
	mu      sync.Mutex
	since   metav1.Time
	moments []string
}

// check reads the condition of a cluster and records it if it changed.
func (d *databaseChanges) check(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	var current kubernetesimalv1alpha1.Cluster
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
		return
	}
	c := meta.FindStatusCondition(current.Status.Conditions, databaseSizeType)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != "WithinLimit" || !c.LastTransitionTime.Equal(&d.since) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.moments = append(d.moments, fmt.Sprint(c))
	}
}

func (d *databaseChanges) recorded() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.moments...)
}

var _ = Describe("The size of the database of the etcd cluster of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-161] is reported within one minute after the Cluster object is created, is NotReported until the "+
		"Etcd object has its condition, then WithinLimit, and keeps its lastTransitionTime through a change of "+
		"spec.etcd.replicas", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "dbsize", withEtcd("3.7.5", 1))
		status := clusterStatus(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(databaseSize(metav1.ConditionFalse, "NotReported",
			Not(BeEmpty())))
		expectWellFormedConditions(ctx, cluster)

		readyEtcdOf(ctx, m, cluster)
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).Should(Equal("WithinLimit"))
		Eventually(status, within, harness.Interval).Should(withinLimit())
		expectWellFormedConditions(ctx, cluster)
		changes := &databaseChanges{since: transitionOf(ctx, cluster, databaseSizeType)}

		By("raising spec.etcd.replicas from one to three")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { *c.Spec.Etcd.Replicas = 3 })
		var current kubernetesimalv1alpha1.Cluster
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)).To(Succeed())
		generation := current.Generation
		etcd := etcdOf(ctx, cluster)
		m.Drive(harness.AnyMember, func() error {
			changes.check(ctx, cluster)
			return harness.SettledAt(ctx, m, etcd, 3, "3.7.5")()
		})
		Eventually(status, within, harness.Interval).Should(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", databaseSizeType),
			HaveField("ObservedGeneration", generation),
		))))
		Consistently(func() []string {
			changes.check(ctx, cluster)
			return changes.recorded()
		}, noProgressFor, harness.Interval).Should(BeEmpty())
	})
})

var _ = Describe("A database of the etcd cluster of a Cluster object that comes near its limit", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-161] [CLUSTER-162] shows NearLimit and QuotaExceeded of the Etcd object while Available and Ready "+
		"stay True, becomes True again, records no event, changes no child, and is there after an upgrade of the "+
		"operator", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "grown", withEtcd("3.7.5", 1))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		readyCluster(ctx, m, cluster)
		status := clusterStatus(ctx, cluster)
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).Should(Equal("WithinLimit"))
		Eventually(status, within, harness.Interval).Should(withinLimit())
		Expect(etcdOf(ctx, cluster).Spec.VirtualMachine).To(BeNil())
		generations := childGenerations(ctx, cluster, expectedChildren(cluster)...)
		before, err := generations()
		Expect(err).NotTo(HaveOccurred())
		eventsBefore, err := clusterEvents(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		members := m.Members()
		Expect(members).To(HaveLen(1))
		stillReady := SatisfyAll(
			available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
			ready(metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())),
		)

		By("growing the database beyond the warning size")
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = harness.DefaultWarningSize + 12345 })
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).Should(Equal("NearLimit"))
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			databaseSize(metav1.ConditionFalse, "NearLimit", Equal(nearLimitMessage("grown"))),
			stillReady,
		))
		Consistently(status, noProgressFor, harness.Interval).Should(stillReady)
		Expect(generations()).To(Equal(before), "a child changed because of NearLimit")

		By("raising the space alarm")
		m.Set(func(m *harness.MemberModel) { m.SpaceAlarms[members[0]] = true })
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).
			Should(Equal("QuotaExceeded"))
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			databaseSize(metav1.ConditionFalse, "QuotaExceeded", Equal(quotaExceededMessage("grown"))),
			stillReady,
		))
		Consistently(status, noProgressFor, harness.Interval).Should(stillReady)
		Expect(generations()).To(Equal(before), "a child changed because of QuotaExceeded")

		By("disarming the alarm with a small database")
		m.Set(func(m *harness.MemberModel) {
			m.SpaceAlarms = map[string]bool{}
			m.DatabaseSizeInUse = 0
		})
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).Should(Equal("WithinLimit"))
		Eventually(status, within, harness.Interval).Should(SatisfyAll(withinLimit(), stillReady))

		By("a database near its limit while the operator is upgraded from a release without the condition")
		m.Set(func(m *harness.MemberModel) { m.DatabaseSizeInUse = harness.DefaultWarningSize + 12345 })
		Eventually(etcdDatabaseReason(ctx, cluster), etcdReportsWithin, harness.Interval).Should(Equal("NearLimit"))
		Eventually(status, within, harness.Interval).Should(databaseSize(metav1.ConditionFalse, "NearLimit",
			Equal(nearLimitMessage("grown"))))
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		withoutCondition(ctx, cluster, databaseSizeType)
		harness.StartManager()
		started = true
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			databaseSize(metav1.ConditionFalse, "NearLimit", Equal(nearLimitMessage("grown"))),
			stillReady,
		))
		Consistently(generations, noProgressFor, harness.Interval).Should(Equal(before))
		expectWellFormedConditions(ctx, cluster)

		// CLUSTER-162: no event for the Cluster object, no member replaced, no child changed, and the Etcd object of
		// a Cluster object without spec.etcd.virtualMachine stays without spec.virtualMachine.
		Expect(clusterEvents(ctx, cluster)()).To(Equal(eventsBefore))
		Expect(m.Members()).To(Equal(members))
		Expect(m.DeletedMachines()).To(BeEmpty())
		Expect(etcdOf(ctx, cluster).Spec.VirtualMachine).To(BeNil())
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
