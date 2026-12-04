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

package etcdnodedeployment

import (
	"testing"

	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestComputeHashIsStable pins the hashes that name EtcdNodeSets. A change to them would make every
// EtcdNodeDeployment roll out new EtcdNodeSets after an upgrade of the operator.
func TestComputeHashIsStable(t *testing.T) {
	template := &kubernetesimalv1alpha1.EtcdNodeTemplateSpec{}
	template.Labels = map[string]string{"app": "etcd"}
	template.Spec.Version = "3.5.1"

	for _, tc := range []struct {
		name           string
		collisionCount *int32
		want           string
	}{
		{name: "no collision count", collisionCount: nil, want: "6d676565cb"},
		{name: "zero collisions", collisionCount: ptr.To[int32](0), want: "77d6744748"},
		{name: "three collisions", collisionCount: ptr.To[int32](3), want: "7cdc76474c"},
		{name: "negative collision count", collisionCount: ptr.To[int32](-1), want: "6f95448f4d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeHash(template, tc.collisionCount); got != tc.want {
				t.Errorf("computeHash() = %q, want %q", got, tc.want)
			}
		})
	}
}
