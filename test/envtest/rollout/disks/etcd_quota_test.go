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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim ETCD-231: the quota of etcd in the configuration that the operator sends to a member follows the
// memory of the member, upwards only.

// quotaLinePrefix begins the line of the configuration of etcd that sets the quota.
const quotaLinePrefix = "quota-backend-bytes:"

// withoutQuotaLine returns a configuration without its line of the quota, and that line, or "" when it has none.
func withoutQuotaLine(config string) (string, string) {
	var kept []string
	var quota string
	for _, line := range strings.SplitAfter(config, "\n") {
		if strings.HasPrefix(line, quotaLinePrefix) {
			quota = strings.TrimSuffix(line, "\n")
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, ""), quota
}

// setupCount returns the number of times that the setup script was sent to each member of a model. The script that
// stops etcd before a member is removed (ETCD-244) runs with the same command, and is not counted.
func setupCount(m *harness.MemberModel, members []string) map[string]int {
	counts := map[string]int{}
	for _, name := range members {
		for _, call := range m.CallsOf(name) {
			if call.Command == harness.SetupCommand && !harness.IsStopScript(call.Stdin) {
				counts[name]++
			}
		}
	}
	return counts
}

var _ = Describe("The quota of etcd of the members of an etcd cluster", func() {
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

	// reference returns the configuration of etcd of the member of a cluster of one member without
	// spec.virtualMachine, in a namespace of its own, as memberConfig gives it.
	reference := func() string {
		otherNamespace := harness.NewNamespace(ctx)
		e, m := harness.NewEtcdWithModel(ctx, otherNamespace)
		m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 1, "3.5.1", defaultSize, nil, nil))
		return memberConfig(ctx, e, onlyMember(m))
	}

	It("[ETCD-231] [ETCD-232] sends a member of up to 4Gi the configuration of a member without "+
		"spec.virtualMachine, without quota-backend-bytes", func() {
		want := reference()
		Expect(want).NotTo(ContainSubstring(quotaLinePrefix))
		for _, tc := range []struct {
			memory string
			size   kubernetesimalv1alpha1.VirtualMachineSize
		}{
			{memory: "3Gi", size: harness.Size(1, "3Gi")},
			{memory: "4Gi", size: harness.Size(1, "4Gi")},
			{memory: "4096Mi", size: harness.Size(1, "4Gi")},
		} {
			By("creating a cluster whose members have " + tc.memory)
			ns := harness.NewNamespace(ctx)
			e, m := harness.NewEtcdWithModel(ctx, ns, harness.WithVirtualMachine(1, tc.memory))
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 1, "3.5.1", tc.size, nil, nil))
			Expect(memberConfig(ctx, e, onlyMember(m))).To(Equal(want), "for %s", tc.memory)
		}
	})

	It("[ETCD-231] sends a member of more than 4Gi quota-backend-bytes of half of its memory, at most 8 GiB, in "+
		"the configuration of a member without spec.virtualMachine", func() {
		want := reference()
		for _, tc := range []struct {
			memory string
			size   kubernetesimalv1alpha1.VirtualMachineSize
			quota  string
		}{
			{memory: "5Gi", size: harness.Size(1, "5Gi"), quota: "2684354560"},
			{memory: "12Gi", size: harness.Size(1, "12Gi"), quota: "6442450944"},
			{memory: "16Gi", size: harness.Size(1, "16Gi"), quota: "8589934592"},
			{memory: "20Gi", size: harness.Size(1, "20Gi"), quota: "8589934592"},
		} {
			By("creating a cluster whose members have " + tc.memory)
			ns := harness.NewNamespace(ctx)
			e, m := harness.NewEtcdWithModel(ctx, ns, harness.WithVirtualMachine(1, tc.memory))
			m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 1, "3.5.1", tc.size, nil, nil))
			rest, quota := withoutQuotaLine(memberConfig(ctx, e, onlyMember(m)))
			Expect(quota).To(Equal(quotaLinePrefix+" "+tc.quota), "for %s", tc.memory)
			Expect(rest).To(Equal(want), "for %s", tc.memory)
		}
	})

	It("[ETCD-231] gives the quota to the new members of a change of the memory, and sends no configuration to a "+
		"member that exists", func() {
		e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3))
		m.Set(func(m *harness.MemberModel) {
			m.MinReady = 3
			m.MaxMembers = 4
		})
		m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", defaultSize, nil, nil))
		old := m.Members()
		before := setupCount(m, old)
		for _, name := range old {
			Expect(memberConfig(ctx, e, name)).NotTo(ContainSubstring(quotaLinePrefix))
		}

		By("changing the memory of the members to 5Gi")
		harness.ChangeEtcd(ctx, e, harness.WithVirtualMachine(1, "5Gi"))
		m.Drive(harness.AnyMember, sizedAt(ctx, m, e, 3, "3.5.1", harness.Size(1, "5Gi"), old, nil))

		Expect(setupCount(m, old)).To(Equal(before), "a member that existed was set up again")
		for _, name := range m.Members() {
			_, quota := withoutQuotaLine(memberConfig(ctx, e, name))
			Expect(quota).To(Equal(quotaLinePrefix+" 2684354560"), fmt.Sprintf("for the new member %s", name))
		}
		Expect(m.RecordedViolations()).To(BeEmpty())
	})
})
