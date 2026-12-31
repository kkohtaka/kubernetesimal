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

package generate

import (
	"context"
	"os"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// scenarioEnv names the scenario to build.
	scenarioEnv = "UPGRADE_TESTDATA_SCENARIO"
	// outDirectory is the directory next to this file that the stored objects of a scenario are written to, in a
	// directory of the name of the scenario.
	outDirectory = "out"

	// quiet is how long a scenario waits after its cluster is ready, so that the operator writes what it writes
	// once everything is ready before the objects are read.
	quiet = 15 * time.Second
)

func TestGenerate(t *testing.T) {
	if os.Getenv(scenarioEnv) == "" {
		// Not asked to write anything: this package is test data tooling, not a test of this checkout.
		return
	}
	harness.Run(t, "Generate the stored objects of a release")
}

var _ = Describe("The stored objects of a release", Ordered, func() {
	It("are built and written", func() {
		ctx := context.Background()
		var scenario string
		for _, name := range Scenarios() {
			if name == os.Getenv(scenarioEnv) {
				scenario = name
			}
		}
		Expect(scenario).NotTo(BeEmpty(), "unknown scenario %q", os.Getenv(scenarioEnv))

		harness.ResetFakes()
		Expect(harness.K8sClient.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: scenario},
		})).To(Succeed())
		Build(ctx, scenario)

		By("waiting until the operator has written what it writes for a ready cluster")
		time.Sleep(quiet)
		write(ctx, scenario)
	})
})
