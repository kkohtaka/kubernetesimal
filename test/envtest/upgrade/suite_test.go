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

// Package upgrade holds the envtest specs of an upgrade of the operator, docs/specs/upgrade/spec.md, that start from
// the objects that the previous release stored: the release that test/previous-release names. Its install.yaml and
// the objects that its operator stored for each scenario of the package generate are test data under
// testdata/<version>. A spec loads them with the CustomResourceDefinitions of that release, as the operator of that
// release left them, replaces the definitions with those of this checkout, and starts the operator of this checkout.
// See README.md for how the test data move to the next release.
package upgrade

import (
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

func TestAPIs(t *testing.T) {
	harness.Run(t, "Upgrade Suite")
}
