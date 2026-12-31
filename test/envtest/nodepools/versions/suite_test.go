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

// Package versions holds the envtest specs of the versions of the nodes of a node pool and of its control plane,
// docs/specs/nodepool/spec.md: which versions pass the check of an image, a node that waits for its control plane, and
// what a change of the version of the control plane does to the nodes that exist. It is a package of its own so that go
// test runs it in parallel with the other packages of node pools. See the package harness for the operator and the
// fakes that the specs run against.
package versions

import (
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

func TestAPIs(t *testing.T) {
	harness.Run(t, "Node Pool Versions Suite")
}
