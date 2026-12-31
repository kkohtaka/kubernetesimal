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

package etcdnodeset

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// TestPickEtcdNodeToDelete checks which member a decrease of spec.replicas removes first: one that is not ready
// before one that is, and among those that are ready the one that was created last (ETCD-242).
func TestPickEtcdNodeToDelete(t *testing.T) {
	base := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	node := func(name string, created int, ready bool) *kubernetesimalv1alpha1.EtcdNode {
		n := &kubernetesimalv1alpha1.EtcdNode{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				CreationTimestamp: metav1.NewTime(base.Add(time.Duration(created) * time.Minute)),
			},
		}
		n.Status.WithReady(1, ready, "").DeepCopyInto(&n.Status)
		return n
	}
	for _, tc := range []struct {
		name  string
		nodes []*kubernetesimalv1alpha1.EtcdNode
		want  string
	}{
		{
			name:  "[ETCD-242] the newest of members that are all ready",
			nodes: []*kubernetesimalv1alpha1.EtcdNode{node("a", 0, true), node("c", 2, true), node("b", 1, true)},
			want:  "c",
		},
		{
			name:  "[ETCD-242] a member that is not ready before the newest member that is",
			nodes: []*kubernetesimalv1alpha1.EtcdNode{node("a", 0, false), node("b", 1, true), node("c", 2, true)},
			want:  "a",
		},
		{
			name:  "[ETCD-242] the newest of the members that are not ready",
			nodes: []*kubernetesimalv1alpha1.EtcdNode{node("a", 0, false), node("b", 1, false), node("c", 2, true)},
			want:  "b",
		},
		{
			name:  "[ETCD-242] of two members created at the same time, the one whose name sorts last",
			nodes: []*kubernetesimalv1alpha1.EtcdNode{node("a", 0, true), node("b", 1, true), node("c", 1, true)},
			want:  "c",
		},
		{
			name:  "[ETCD-242] the only member",
			nodes: []*kubernetesimalv1alpha1.EtcdNode{node("a", 0, true)},
			want:  "a",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickEtcdNodeToDelete(tc.nodes); got.Name != tc.want {
				t.Errorf("pickEtcdNodeToDelete picked %s, want %s", got.Name, tc.want)
			}
		})
	}
}
