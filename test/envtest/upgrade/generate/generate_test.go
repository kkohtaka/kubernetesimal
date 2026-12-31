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

// Package generate writes the stored objects of a release, which the tests of the package upgrade load: it builds
// clusters with the controllers of the checkout that it runs in and the fakes of the harness, and writes what the
// API servers then store.
//
// It is meant to run in a checkout of the previous release, not in this one: test/envtest/upgrade/generate.sh copies
// it there and runs it once for each scenario. See test/envtest/upgrade/README.md. Without the environment variable
// that the script sets, the test does nothing, so that go test ./... passes over it.
//
// It uses only what the harness of the previous release has as well, so that it compiles there.
package generate

import (
	"os"
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// scenarioEnv names the scenario to build.
	scenarioEnv = "UPGRADE_TESTDATA_SCENARIO"
	// outDirectory is the directory next to this file that the stored objects of a scenario are written to, in a
	// directory of the name of the scenario.
	outDirectory = "out"
)

func TestGenerate(t *testing.T) {
	if os.Getenv(scenarioEnv) == "" {
		// Not asked to write anything: this package is test data tooling, not a test of this checkout.
		return
	}
	harness.Run(t, "Generate the stored objects of a release")
}
