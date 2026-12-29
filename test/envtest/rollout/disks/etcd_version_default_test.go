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

package disks

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This test claims ETCD-200 of docs/specs/etcd/spec.md: an upgrade from a release in which spec.version had a default
// keeps the version of an Etcd object that got it from that default, and replaces no member.

var _ = Describe("An etcd cluster whose version came from the default of an earlier release", func() {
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

	It("[ETCD-200] keeps its version, can still be updated, and keeps its members when the operator is upgraded to "+
		"the release in which spec.version is required", func() {
		createImageClaim(ctx, namespace, harness.BootImage)

		By("creating the Etcd object without spec.version under the schema of an earlier release")
		restore := harness.WithEarlierEtcdSchema(ctx, namespace)
		restored := false
		DeferCleanup(func() {
			if !restored {
				restore()
			}
		})
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3),
			func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Version = nil })
		m.Drive(harness.AnyMember, bootingFrom(ctx, m, e, 3, harness.BootSource{Claim: harness.BootImage}))
		before, err := readClusterState(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		Expect(before.UIDs).To(HaveLen(6))
		members, left := m.Members(), m.LeftMembers()

		By("upgrading the operator and the schema")
		harness.StopManager()
		restore()
		restored = true
		harness.StartManager()

		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
		Expect(m.RecordedViolations()).To(BeEmpty())

		By("reading and updating the object")
		var current kubernetesimalv1alpha1.Etcd
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
		Expect(current.Spec.Version).To(HaveValue(Equal(harness.EarlierEtcdVersionDefault)))
		harness.Change(ctx, harness.K8sClient, &current, func() {
			current.SetLabels(map[string]string{"example.com/upgraded": "true"})
		})
		Expect(current.Spec.Version).To(HaveValue(Equal(harness.EarlierEtcdVersionDefault)))
		Consistently(unchanged(ctx, m, e, before, members, left), beyondReconciliation, harness.Interval).
			Should(Succeed())
	})
})
