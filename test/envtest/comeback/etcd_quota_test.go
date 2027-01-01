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

package comeback

import (
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// quotaLineOf returns the line of the quota in the configuration of etcd that a setup script writes, or "" when it has
// none.
func quotaLineOf(call harness.CommandCall) string {
	_, parsed, err := harness.ParseSetup(call.Stdin)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	for _, line := range strings.Split(string(parsed.Files[harness.EtcdConfigPath].Content), "\n") {
		if strings.HasPrefix(line, "quota-backend-bytes:") {
			return line
		}
	}
	return ""
}

var _ = Describe("The quota of etcd of a member whose virtual machine is created again", func() {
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

	for _, tc := range []struct {
		memory string
		quota  string
	}{
		{memory: "5Gi", quota: "quota-backend-bytes: 2684354560"},
		{memory: "4Gi", quota: ""},
	} {
		It("[ETCD-231] sets up a member of "+tc.memory+" that comes back with the quota that it was created with",
			func() {
				e, m := harness.NewEtcdWithModel(ctx, namespace, harness.WithReplicas(3),
					harness.WithDataDisk(diskSize, ""), harness.WithVirtualMachine(1, tc.memory))
				m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, e, 3, version))
				name := m.Members()[1]
				first := setups(m, name)
				Expect(first).To(HaveLen(1))
				Expect(quotaLineOf(first[0])).To(Equal(tc.quota))

				By("deleting the virtual machine of " + name)
				old, _ := deleteMachine(ctx, m, name)
				m.Drive(harness.AnyMember, cameBack(ctx, m, e, name, old, 3))

				calls := setups(m, name)
				Expect(calls).To(HaveLen(2), "the member was not set up exactly once again")
				Expect(expectsData(calls[1])).To(BeTrue())
				Expect(quotaLineOf(calls[1])).To(Equal(tc.quota))
				Expect(m.RecordedViolations()).To(BeEmpty())
			})
	}
})
