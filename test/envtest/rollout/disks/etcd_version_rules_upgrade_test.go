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

package disks

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This test claims ETCD-211 of docs/specs/etcd/spec.md: an upgrade of the operator from a release without the rules of
// the version and without status.version keeps every Etcd object as it is, lets each be updated, replaces no member,
// and reports the version of every cluster that answers within one minute.

// withoutVersionCondition removes the condition VersionUpToDate from the status of an Etcd object, as a release before
// it left the status.
func withoutVersionCondition(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	EventuallyWithOffset(1, func() error {
		var current kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return err
		}
		meta.RemoveStatusCondition(&current.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)
		return harness.K8sClient.Status().Update(ctx, &current)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// expectVersionChangeRejected expects that a change of spec.version of an Etcd object to version is rejected with an
// error that names spec.version and holds message.
func expectVersionChangeRejected(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, version, message string) {
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	current.Spec.Version = &version
	err := harness.K8sClient.Update(ctx, &current)
	ExpectWithOffset(1, apierrors.IsInvalid(err)).To(BeTrue(), "the change to %s was not rejected: %v", version, err)
	ExpectWithOffset(1, err.Error()).To(SatisfyAll(ContainSubstring("spec.version"), ContainSubstring(message)))
}

var _ = Describe("Etcd objects of a release before the rules of the version", func() {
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

	It("[ETCD-211] stay as they are, can still be updated, keep their members, and report the version within one "+
		"minute when the operator is upgraded to the release with the rules", func() {
		createImageClaim(ctx, namespace, harness.BootImage)

		By("serving the schema of a release before the rules and status.version")
		restore := harness.WithEtcdSchemaBeforeVersionRules(ctx, namespace)
		restored := false
		DeferCleanup(func() {
			if !restored {
				restore()
			}
		})

		// The operator of this tree runs during the earlier schema, which has no status.version to apply. The model
		// of etcd reports no cluster version until the upgrade, so that the operator computes no status.version
		// before, as a release that did not read the cluster version did not.
		By("creating a cluster of three members of 3.6.18")
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3), harness.WithVersion("3.6.18"))
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, "3.6.18"))

		By("creating an object whose spec.version was lowered to 3.5.37, and one of a version that is not supported")
		lowered := harness.NewEtcd(ctx, harness.NewNamespace(ctx), harness.WithVersion("3.6.18"))
		harness.ChangeEtcd(ctx, lowered, harness.WithVersion("3.5.37"))
		unsupported := harness.NewEtcd(ctx, harness.NewNamespace(ctx), harness.WithVersion(harness.UnsupportedEtcdVersion))
		objects := []*kubernetesimalv1alpha1.Etcd{e, lowered, unsupported}

		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		members, left := m.Members(), m.LeftMembers()

		By("upgrading the operator and the schema")
		harness.StopManager()
		for _, object := range objects {
			withoutVersionCondition(ctx, object)
		}
		restore()
		restored = true
		for _, object := range objects {
			status, err := harness.EtcdStatus(ctx, object)()
			Expect(err).NotTo(HaveOccurred())
			Expect(status.Version).To(BeEmpty())
			Expect(meta.FindStatusCondition(status.Conditions,
				kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)).To(BeNil())
		}
		m.Set(func(m *harness.MemberModel) { m.ClusterVersion = "3.6.0" })
		harness.StartManager()

		By("reporting the version of the cluster that answers within one minute")
		Eventually(harness.EtcdStatus(ctx, e), time.Minute, harness.Interval).Should(SatisfyAll(
			HaveField("Version", "3.6.18"),
			HaveField("Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonUpToDate),
			))),
		))
		// The model of etcd serves only the cluster of e: the clusters of the other two objects do not answer, so
		// ETCD-211 asks nothing of them. They still get the condition within the minute, False, and keep the
		// status.version they had, none, as ETCD-205 says for a cluster that cannot be reached.
		for _, object := range []*kubernetesimalv1alpha1.Etcd{lowered, unsupported} {
			Eventually(harness.EtcdStatus(ctx, object), time.Minute, harness.Interval).Should(SatisfyAll(
				HaveField("Version", BeEmpty()),
				HaveField("Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate),
					HaveField("Status", metav1.ConditionFalse),
				))),
			), "the Etcd object %s", object.Name)
		}
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())

		By("updating every object without changing spec.version")
		for _, object := range objects {
			var current kubernetesimalv1alpha1.Etcd
			current.SetNamespace(object.Namespace)
			current.SetName(object.Name)
			harness.Change(ctx, harness.K8sClient, &current, func() {
				current.SetLabels(map[string]string{"example.com/upgraded": "true"})
			})
		}
		for _, object := range []*kubernetesimalv1alpha1.Etcd{lowered, unsupported} {
			harness.ChangeEtcd(ctx, object, harness.WithReplicas(2))
		}
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())

		By("judging a change of spec.version by the rules")
		expectVersionChangeRejected(ctx, e, "3.5.37", "lowers the minor version")
		expectVersionChangeRejected(ctx, lowered, "3.6.18", "before the operator has reported the version")
		expectVersionChangeRejected(ctx, unsupported, "3.5.37", "before the operator has reported the version")
		harness.ChangeEtcd(ctx, lowered, harness.WithVersion("3.5.36"))
		harness.ChangeEtcd(ctx, e, harness.WithReplicas(4))
	})
})
