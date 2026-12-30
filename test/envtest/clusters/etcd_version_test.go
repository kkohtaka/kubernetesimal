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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about the version of etcd of a Cluster object,
// CLUSTER-150 and CLUSTER-157 to CLUSTER-159, end to end with the controllers of the layers and the fakes of the
// harness. The schema tests of api/v1alpha1 claim the rules, CLUSTER-151 to CLUSTER-155, and the unit tests of
// controllers/cluster each row of the table of CLUSTER-157. CLUSTER-156 is claimed in rejection_test.go.

// etcdVersionUpToDateType is the type of the condition of CLUSTER-157.
const etcdVersionUpToDateType = "EtcdVersionUpToDate"

// etcdVersionUpToDate matches a status whose condition EtcdVersionUpToDate has a status, a reason, and a message that
// matches.
func etcdVersionUpToDate(
	status metav1.ConditionStatus,
	reason string,
	message gomegatypes.GomegaMatcher,
) gomegatypes.GomegaMatcher {
	return clusterCondition(etcdVersionUpToDateType, status, reason, message)
}

// etcdVersionIs matches a status whose status.etcdVersion is version, or is absent when version is empty.
func etcdVersionIs(version string) gomegatypes.GomegaMatcher {
	if version == "" {
		return HaveField("EtcdVersion", BeNil())
	}
	return HaveField("EtcdVersion", HaveValue(Equal(version)))
}

// withEtcd sets the version and the number of members of etcd.
func withEtcd(version string, replicas int32) func(*kubernetesimalv1alpha1.Cluster) {
	return func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.Etcd.Version = version
		c.Spec.Etcd.Replicas = ptr.To(replicas)
	}
}

// replacingMembers makes the members of a model keep the rules of ETCD-061 and ETCD-052 while they are replaced, and
// has etcd report the cluster version clusterVersion.
func replacingMembers(replicas int, clusterVersion string) func(*harness.MemberModel) {
	return func(m *harness.MemberModel) {
		m.MinReady = replicas
		m.MaxMembers = replicas + 1
		m.LeaveBeforeMachineGoes = true
		m.ClusterVersion = clusterVersion
	}
}

// membersOfVersion lets the members of one etcd version become ready.
func membersOfVersion(ctx context.Context, namespace, version string) func(string) bool {
	return func(name string) bool {
		v, err := harness.MemberVersion(ctx, namespace, name)
		return err == nil && v == version
	}
}

// etcdSettledAt returns an error until the etcd cluster of a Cluster object has the given number of members, all of
// them ready and of the given etcd version, as many EtcdNode objects, and a status that says so. It is
// harness.SettledAt for a namespace that also has the virtual machines of the nodes of the cluster.
func etcdSettledAt(
	ctx context.Context,
	m *harness.MemberModel,
	cluster *kubernetesimalv1alpha1.Cluster,
	replicas int,
	version string,
) func() error {
	return func() error {
		members := m.Members()
		if len(members) != replicas {
			return fmt.Errorf("the member list is %v", members)
		}
		for _, name := range members {
			var ready bool
			m.Set(func(m *harness.MemberModel) { ready = m.Ready[name] })
			if !ready {
				return fmt.Errorf("%s is not ready", name)
			}
			v, err := harness.MemberVersion(ctx, m.Namespace, name)
			if err != nil {
				return err
			}
			if v != version {
				return fmt.Errorf("%s runs etcd %s", name, v)
			}
		}
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(cluster.Namespace)); err != nil {
			return err
		}
		if len(nodes.Items) != replicas {
			return fmt.Errorf("the cluster has %d EtcdNode objects", len(nodes.Items))
		}
		var etcd kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd); err != nil {
			return err
		}
		if etcd.Status.Phase != kubernetesimalv1alpha1.EtcdPhaseRunning || int(etcd.Status.ReadyReplicas) != replicas {
			return fmt.Errorf("the status has the phase %s and %d ready replicas", etcd.Status.Phase,
				etcd.Status.ReadyReplicas)
		}
		return nil
	}
}

// etcdOf reads the Etcd object of a cluster.
func etcdOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.Etcd {
	var etcd kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd)).To(Succeed())
	return &etcd
}

// readyCluster makes every part of a cluster with the pool "workers" of one node ready, as the fakes of the harness
// play them, and waits until the condition Ready of the Cluster object is True. The model has to be made, and the
// workload cluster served, before the Cluster object is created.
func readyCluster(ctx context.Context, m *harness.MemberModel, cluster *kubernetesimalv1alpha1.Cluster) {
	readyEtcdOf(ctx, m, cluster)
	answerAPIServer(ctx, cluster, apiServerVersion)
	nodes := machinesOf(ctx, cluster, "workers", 1)
	readyNode(ctx, nodes[0])
	runKubeProxy(ctx, nodes[0])
	runCoreDNS(ctx, nodes[0])
	runAgent(ctx, nodes[0])
	EventuallyWithOffset(1, clusterStatus(ctx, cluster), within, harness.Interval).
		Should(ready(metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())))
}

// versionMoment is what a test reads at once of a cluster whose version of etcd is being updated: the status of the
// Cluster object, and whether the condition Ready of its Etcd object is true and current.
type versionMoment struct {
	Status        kubernetesimalv1alpha1.ClusterStatus
	EtcdReady     bool
	EtcdReadyText string
}

// momentOf returns a function that reads a versionMoment of a cluster.
func momentOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (versionMoment, error) {
	return func() (versionMoment, error) {
		var current kubernetesimalv1alpha1.Cluster
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return versionMoment{}, err
		}
		var etcd kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &etcd); err != nil {
			return versionMoment{}, err
		}
		condition := meta.FindStatusCondition(etcd.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeReady)
		readyNow := condition != nil && condition.Status == metav1.ConditionTrue &&
			condition.ObservedGeneration == etcd.Generation
		return versionMoment{Status: current.Status, EtcdReady: readyNow, EtcdReadyText: fmt.Sprint(condition)}, nil
	}
}

// readyFollowsEtcd matches a moment in which the condition Ready of the Cluster object is what CLUSTER-072 says of a
// cluster whose other parts are ready: True while the condition Ready of the Etcd object is true and current, and
// EtcdNotReady otherwise (CLUSTER-158).
func readyFollowsEtcd() gomegatypes.GomegaMatcher {
	return Satisfy(func(m versionMoment) bool {
		c := meta.FindStatusCondition(m.Status.Conditions, kubernetesimalv1alpha1.ClusterConditionTypeReady)
		if c == nil {
			return false
		}
		if m.EtcdReady {
			return c.Status == metav1.ConditionTrue && c.Reason == "ClusterReady"
		}
		return c.Status == metav1.ConditionFalse && c.Reason == "EtcdNotReady"
	})
}

// atMoment matches a moment whose status of the Cluster object matches status, and whose condition Ready follows that
// of the Etcd object.
func atMoment(status ...gomegatypes.GomegaMatcher) gomegatypes.GomegaMatcher {
	return SatisfyAll(HaveField("Status", SatisfyAll(status...)), readyFollowsEtcd())
}

// clusterEvents returns a function that reads the reasons of every event that was recorded for a Cluster object.
func clusterEvents(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		var reasons []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind == "Cluster" && event.Regarding.Name == cluster.Name {
				reasons = append(reasons, event.Reason)
			}
		}
		return reasons, nil
	}
}

// childGenerations returns a function that reads the metadata.generation of every child of a cluster.
func childGenerations(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	children ...child,
) func() (map[string]int64, error) {
	return func() (map[string]int64, error) {
		generations := map[string]int64{}
		for _, c := range children {
			obj, err := c.get(ctx, cluster.Namespace)
			if err != nil {
				return nil, err
			}
			generations[c.String()] = obj.GetGeneration()
		}
		return generations, nil
	}
}

// tryEtcdVersion changes spec.etcd.version of a Cluster object as a user would, and returns the answer of the API
// server.
func tryEtcdVersion(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, version string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var current kubernetesimalv1alpha1.Cluster
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return err
		}
		current.Spec.Etcd.Version = version
		return harness.K8sClient.Update(ctx, &current)
	})
}

// expectEtcdVersionRejected expects that a change of spec.etcd.version was rejected as invalid, with an error on the
// field spec.etcd.version that says text.
func expectEtcdVersionRejected(err error, text string) {
	ExpectWithOffset(1, err).To(HaveOccurred(), "the change was accepted")
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the change failed for another reason: %v", err)
	status, ok := err.(apierrors.APIStatus)
	ExpectWithOffset(1, ok).To(BeTrue())
	ExpectWithOffset(1, status.Status().Details).NotTo(BeNil())
	ExpectWithOffset(1, status.Status().Details.Causes).To(ContainElement(SatisfyAll(
		HaveField("Field", "spec.etcd.version"),
		HaveField("Message", ContainSubstring(text)),
	)), "%v", err)
}

// asOfThePreviousRelease removes status.etcdVersion and the condition EtcdVersionUpToDate from the status of a
// Cluster object, through the status subresource under a field manager of the test, as an object that an operator
// without CLUSTER-150 to CLUSTER-158 wrote has its status.
func asOfThePreviousRelease(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind("Cluster"))
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), current); err != nil {
			return err
		}
		unstructured.RemoveNestedField(current.Object, "status", "etcdVersion")
		conditions, _, err := unstructured.NestedSlice(current.Object, "status", "conditions")
		if err != nil {
			return err
		}
		var kept []any
		for _, c := range conditions {
			if c.(map[string]any)["type"] != etcdVersionUpToDateType {
				kept = append(kept, c)
			}
		}
		if err := unstructured.SetNestedSlice(current.Object, kept, "status", "conditions"); err != nil {
			return err
		}
		return harness.K8sClient.Status().Update(ctx, current, client.FieldOwner("previous-release"))
	})).To(Succeed())
	EventuallyWithOffset(1, clusterStatus(ctx, cluster), within, harness.Interval).Should(SatisfyAll(
		etcdVersionIs(""),
		HaveField("Conditions", Not(ContainElement(HaveField("Type", etcdVersionUpToDateType)))),
	))
}

var _ = Describe("The version of etcd of a Cluster object", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-150] [CLUSTER-157] [CLUSTER-158] shows each moment of an update from 3.6.18 to 3.7.5 and a cluster "+
		"version that is higher, while Ready follows the Etcd object and no child changes because of it", func() {
		m := harness.NewMemberModel(ctx, namespace)
		m.Set(replacingMembers(3, "3.6.0"))
		cluster := newCluster(ctx, namespace, "update", withEtcd("3.6.18", 3))
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		readyCluster(ctx, m, cluster)
		moment := momentOf(ctx, cluster)
		others := childGenerations(ctx, cluster, child{"ControlPlane", "update"}, child{"NodePool", "update-workers"})
		othersBefore, err := others()
		Expect(err).NotTo(HaveOccurred())
		eventsBefore, err := clusterEvents(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		By("before the change: status.etcdVersion is 3.6.18, and the condition is True")
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
		))
		expectWellFormedConditions(ctx, cluster)
		etcdGeneration := etcdOf(ctx, cluster).Generation

		By("the change is accepted, and the update of the Etcd object fails for a while")
		harness.Writes.Fail(namespace, "Etcd")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Version = "3.7.5" })
		var generation int64
		Eventually(func() (int64, error) {
			var current kubernetesimalv1alpha1.Cluster
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current)
			generation = current.Generation
			return generation, err
		}).Should(BeNumerically(">", 1))
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionFalse, "VersionNotApplied",
				SatisfyAll(ContainSubstring("Etcd object update"), ContainSubstring("3.6.18"),
					ContainSubstring("3.7.5"), ContainSubstring("Ready"))),
		))

		By("the Etcd object has the change and has not reported on it yet")
		hold := harness.Writes.HoldStatus(namespace, "Etcd", func(conditions []metav1.Condition) bool {
			c := meta.FindStatusCondition(conditions, kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)
			return c != nil && c.ObservedGeneration > etcdGeneration
		})
		DeferCleanup(hold.Release)
		harness.Writes.StopFailing(namespace, "Etcd")
		Eventually(hold.Held, within).Should(BeClosed())
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionFalse, "NotReported",
				Equal("The Etcd object update has not reported on its latest spec yet.")),
		))

		By("members are being replaced, and the first new member is held back")
		hold.Release()
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionFalse, "MembersOfAnotherVersion",
				Equal("The condition VersionUpToDate of the Etcd object update is False with the reason "+
					"MembersOfAnotherVersion.")),
		))

		By("the last old member is gone, and etcd has not raised its cluster version yet")
		m.Drive(membersOfVersion(ctx, namespace, "3.7.5"), etcdSettledAt(ctx, m, cluster, 3, "3.7.5"))
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionFalse, "ClusterVersionNotReported", Not(BeEmpty())),
		))

		// The Etcd object reports a cluster version that is higher only while its own condition is not True: once it
		// is, its prober looks every three minutes.
		By("etcd reporting a cluster version of a higher minor version than spec.etcd.version")
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.8.0" })
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.6.18"),
			etcdVersionUpToDate(metav1.ConditionFalse, "ClusterVersionHigher", SatisfyAll(
				HavePrefix("The condition VersionUpToDate of the Etcd object update is False with the reason "+
					"ClusterVersionHigher."),
				ContainSubstring("does not take the etcd cluster back to an earlier minor version"),
				ContainSubstring("spec.etcd.version of the Cluster object"),
			)),
			ready(metav1.ConditionTrue, "ClusterReady", Not(BeEmpty())),
		))

		By("etcd reports the cluster version 3.7.0: the update is complete")
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		Eventually(moment, within, harness.Interval).Should(atMoment(
			etcdVersionIs("3.7.5"),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", etcdVersionUpToDateType),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", "UpToDate"),
				HaveField("ObservedGeneration", generation),
			))),
		))
		expectWellFormedConditions(ctx, cluster)

		// CLUSTER-158: no event for the Cluster object, and no change of another child because of it.
		Expect(clusterEvents(ctx, cluster)()).To(Equal(eventsBefore))
		Expect(others()).To(Equal(othersBefore))
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})

var _ = Describe("The version of etcd of a new Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-150] [CLUSTER-157] is absent until etcd answers, then is the version of the Etcd object, and the "+
		"condition is there within one minute after the Cluster object is created", func() {
		m := harness.NewMemberModel(ctx, namespace)
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		cluster := newCluster(ctx, namespace, "answering")
		status := clusterStatus(ctx, cluster)

		Eventually(status, within, harness.Interval).Should(HaveField("Conditions", ContainElement(SatisfyAll(
			HaveField("Type", etcdVersionUpToDateType),
			HaveField("Status", metav1.ConditionFalse),
		))))
		Consistently(status, noProgressFor, harness.Interval).Should(etcdVersionIs(""))
		Expect(etcdOf(ctx, cluster).Status.Version).To(BeEmpty())

		readyEtcdOf(ctx, m, cluster)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			etcdVersionIs("3.7.5"),
			etcdVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
		))
	})

	It("[CLUSTER-150] [CLUSTER-157] is absent while an Etcd object of the name is not owned, whatever version it "+
		"has", func() {
		// The controller of etcd clusters writes the object too, so the status is written again after a conflict.
		foreign := foreignChild(ctx, namespace, child{"Etcd", "foreign"})
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var current kubernetesimalv1alpha1.Etcd
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(foreign), &current); err != nil {
				return err
			}
			current.Status.Version = "3.7.4"
			return harness.K8sClient.Status().Update(ctx, &current)
		})).To(Succeed())
		cluster := newCluster(ctx, namespace, "foreign")
		status := clusterStatus(ctx, cluster)

		Eventually(status, within, harness.Interval).Should(etcdVersionUpToDate(metav1.ConditionFalse, "NotReported",
			Equal("The Etcd object foreign exists and is not owned by the Cluster object.")))
		Consistently(status, noProgressFor, harness.Interval).Should(etcdVersionIs(""))
		Expect(etcdOf(ctx, cluster).Status.Version).To(Equal("3.7.4"))
	})

	It("[CLUSTER-159] [CLUSTER-154] gives a Cluster object of the previous release the condition and "+
		"status.etcdVersion after an upgrade of the operator, keeps it updatable, and changes no child", func() {
		m := harness.NewMemberModel(ctx, namespace)
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.7.0" })
		cluster := newCluster(ctx, namespace, "upgraded", withPools(pool("a", 0)))
		readyEtcdOf(ctx, m, cluster)
		status := clusterStatus(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			etcdVersionIs("3.7.5"),
			etcdVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
		))
		generations := childGenerations(ctx, cluster, expectedChildren(cluster)...)
		before, err := generations()
		Expect(err).NotTo(HaveOccurred())

		By("stopping the operator, and giving the Cluster object the status of the previous release")
		harness.StopManager()
		started := false
		DeferCleanup(func() {
			if !started {
				harness.StartManager()
			}
		})
		asOfThePreviousRelease(ctx, cluster)

		By("updating the object without a change of spec.etcd.version, and with a change of the patch version")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.SetLabels(map[string]string{"example.com/upgraded": "true"})
		})
		Expect(tryEtcdVersion(ctx, cluster, "3.7.4")).To(Succeed())
		Expect(tryEtcdVersion(ctx, cluster, "3.7.5")).To(Succeed())

		By("changing the minor version before status.etcdVersion is there (CLUSTER-154)")
		expectEtcdVersionRejected(tryEtcdVersion(ctx, cluster, "3.6.18"),
			"before the operator has reported the version of the etcd cluster in status.etcdVersion")

		By("starting the new operator")
		harness.StartManager()
		started = true
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			etcdVersionIs("3.7.5"),
			etcdVersionUpToDate(metav1.ConditionTrue, "UpToDate", Not(BeEmpty())),
		))
		Consistently(generations, noProgressFor, harness.Interval).Should(Equal(before))

		By("changing the minor version once status.etcdVersion is there (CLUSTER-151)")
		expectEtcdVersionRejected(tryEtcdVersion(ctx, cluster, "3.6.18"),
			"lowers the minor version: the etcd cluster is at 3.7.5")
	})
})
