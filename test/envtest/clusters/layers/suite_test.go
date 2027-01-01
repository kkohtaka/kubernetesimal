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

// Package layers holds the envtest specs of a Kubernetes upgrade across the layers, "Layers" of the plan of upgrades
// (docs/specs/upgrade/plan.md): UPG-061 to UPG-063 and UPG-066 to UPG-069 of docs/specs/upgrade/spec.md, and the
// requirements of docs/specs/cluster/spec.md about the Kubernetes version of a Cluster object, CLUSTER-174 to
// CLUSTER-177. Every controller of the operator runs, with the fakes of the package harness; the specs play the
// management cluster for the replicas of the control plane and the kubelets of the nodes. The workload cluster is one
// API server that every served control plane shares, so the specs run one at a time.
package layers

import (
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

func TestAPIs(t *testing.T) {
	harness.Run(t, "Layers Suite")
}
