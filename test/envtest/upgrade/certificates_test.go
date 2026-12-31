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

package upgrade

import (
	"bytes"
	"context"
	"maps"
	"os"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/upgrade/generate"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// These tests claim UPG-043 of docs/specs/upgrade/spec.md for both kinds of certificates that are due for the operator
// of this checkout: those of the scenario long-certificates, whose leaf certificates of the etcd layer the previous
// release issued for two years, while this checkout issues them for 365 days and calls a certificate due whose end is
// further away than that (ETCD-190); and those of short-certificates, which the previous release issued for minutes,
// so that they expired while no operator acted. They claim UPG-016 for the replacement of certificates on members as
// the previous release set them up.

// rotationWithin is the time within which the operator replaces a certificate that is due (ETCD-192, ETCD-193,
// CP-024), with a margin for the polls of the test.
const rotationWithin = time.Minute + 10*time.Second

// secretData returns the data of a Secret of the management cluster.
func secretData(ctx context.Context, namespace, name string) map[string][]byte {
	var secret corev1.Secret
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)).
		To(Succeed(), "the Secret %s", name)
	return secret.Data
}

// certificateScenarios are the scenarios of the certificates that are due for the operator of this checkout, with what
// makes them due.
var certificateScenarios = []struct{ namespace, due string }{
	{generate.LongCertificates, "that the previous release issued for longer than this checkout"},
	{generate.ShortCertificates, "that expired while no operator acted"},
}

var _ = Describe("An upgrade over certificates that are due", Serial, func() {
	for _, scenario := range certificateScenarios {
		namespace := scenario.namespace
		It("[UPG-043] [UPG-016] replaces the client certificates and the certificates of all members "+scenario.due+
			", within their times, on the members as the previous release set them up, and restarts no etcd and no "+
			"replica of the API server", func() {
			ctx := context.Background()
			m := upgradeFrom(ctx, namespace)
			before, err := machinesOf(ctx, namespace)()
			Expect(err).NotTo(HaveOccurred())
			members := m.Members()
			Expect(members).To(HaveLen(3))
			ids := m.IDs()
			stored := map[string]map[string][]byte{}
			for _, name := range append([]string{"api-client-etcd", "cp-apiserver-etcd-client"}, members...) {
				secret := name
				if slices.Contains(members, name) {
					secret = "member-tls-" + name
				}
				stored[secret] = secretData(ctx, namespace, secret)
			}
			setups := map[string]int{}
			for _, member := range members {
				setups[member] = len(m.SetupsOf(member))
			}
			var apiServer appsv1.Deployment
			Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "cp-apiserver"},
				&apiServer)).To(Succeed())
			commands := len(harness.Machines.Calls())

			By("starting the operator of this checkout, with the validity of 365 days")
			harness.StartManager()
			started := time.Now()

			for secret, data := range stored {
				By("waiting for a new certificate in " + secret)
				Eventually(func() bool {
					return maps.EqualFunc(secretData(ctx, namespace, secret), data, bytes.Equal)
				}, rotationWithin, harness.Interval).Should(BeFalse(), "the certificate of %s was not replaced", secret)
			}
			for _, member := range members {
				Eventually(func() []harness.CommandCall {
					return m.RotationsOf(member)
				}, rotationWithin, harness.Interval).ShouldNot(BeEmpty(),
					"the new certificates of %s were not installed", member)
			}
			GinkgoWriter.Printf("the certificates were replaced within %s after the operator started\n",
				time.Since(started))
			Eventually(conditionsObserved(ctx, namespace), settleWithin, harness.Interval).Should(Succeed())

			By("checking that nothing restarted etcd, and that no member, machine, or replica changed")
			for _, call := range harness.Machines.Calls()[commands:] {
				Expect(call.Command).To(Equal(harness.SetupCommand), "the operator ran another command than "+
					"the replacement of certificates")
				Expect(setupscript.IsRotation(call.Stdin)).To(BeTrue(), "the operator ran a setup script")
				guest, err := setupscript.NewGuest(GinkgoT().TempDir())
				Expect(err).NotTo(HaveOccurred())
				Expect(os.MkdirAll(guest.Path("/etc/etcd/pki"), 0o750)).To(Succeed())
				for _, file := range []string{"ca.crt", "server.crt", "server.key", "peer.crt", "peer.key"} {
					Expect(os.WriteFile(guest.Path("/etc/etcd/pki/"+file), []byte("stored\n"), 0o600)).To(Succeed())
				}
				out, err := guest.Run(call.Stdin)
				Expect(err).NotTo(HaveOccurred(), "the replacement failed:\n%s", out)
				Expect(guest.Calls("systemctl")).To(BeEmpty(), "the replacement called systemctl")
			}
			for _, member := range members {
				Expect(m.SetupsOf(member)).To(HaveLen(setups[member]), "%s was set up again", member)
			}
			Expect(m.Members()).To(Equal(members))
			Expect(m.IDs()).To(Equal(ids))
			Expect(m.RecordedViolations()).To(BeEmpty())
			Expect(machinesOf(ctx, namespace)()).To(Equal(before))
			var current appsv1.Deployment
			Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(&apiServer), &current)).To(Succeed())
			Expect(current.Generation).To(Equal(apiServer.Generation), "the Deployment of the API server changed")
			Expect(current.Spec.Template).To(Equal(apiServer.Spec.Template))
		})
	}
})
