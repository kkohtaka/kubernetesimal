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

package etcdnode

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// clusterNode returns an EtcdNode of the cluster of the Etcd object etcdName, recorded as set up or not.
func clusterNode(name, etcdName string, provisioned bool) *kubernetesimalv1alpha1.EtcdNode {
	return &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testNamespace,
			Name:      name,
			UID:       types.UID("uid-" + name),
			Labels:    membership.Labels(etcdName),
		},
		Status: *(&kubernetesimalv1alpha1.EtcdNodeStatus{}).WithProvisioned(0, provisioned, ""),
	}
}

// TestWhetherAMemberStartsANewCluster covers the decision of ETCD-155 for every case of the design in
// docs/specs/etcd/plan.md ("Never a second cluster"): a member starts a new cluster only when it is a first member and
// no other EtcdNode of its cluster is recorded as set up, whether or not that one is being deleted.
func TestWhetherAMemberStartsANewCluster(t *testing.T) {
	deleting := clusterNode("deleting", "etcd", true)
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	deleting.Finalizers = []string{"kubernetesimal.kkohtaka.org/finalizer"}
	self := clusterNode("node", "etcd", true)
	self.UID = "node-uid"

	for _, tc := range []struct {
		description string
		first       bool
		others      []client.Object
		want        bool
	}{
		{
			description: "[ETCD-155] a member without the mark never starts a new cluster, even alone",
			first:       false,
			want:        false,
		},
		{
			description: "[ETCD-150] [ETCD-155] the first member of a cluster without another EtcdNode starts one",
			first:       true,
			want:        true,
		},
		{
			description: "[ETCD-155] the first member starts one while no other member is recorded as set up",
			first:       true,
			others:      []client.Object{clusterNode("other", "etcd", false)},
			want:        true,
		},
		{
			description: "[ETCD-155] the record of the member itself is not another member that is set up",
			first:       true,
			others:      []client.Object{self},
			want:        true,
		},
		{
			description: "[ETCD-155] a member of another cluster that is set up does not count",
			first:       true,
			others:      []client.Object{clusterNode("stranger", "another", true)},
			want:        true,
		},
		{
			description: "[ETCD-155] a first member joins while another member of its cluster is set up: one that " +
				"replaces a first member, one of a template that changed at the first readiness, or one of an upgrade",
			first:  true,
			others: []client.Object{clusterNode("other", "etcd", true)},
			want:   false,
		},
		{
			description: "[ETCD-155] a member that is set up counts while it is being deleted",
			first:       true,
			others:      []client.Object{deleting},
			want:        false,
		},
	} {
		t.Run(tc.description, func(t *testing.T) {
			node, spec, _ := removalNode()
			spec.AsFirstNode = tc.first
			reader := removalClient(t, tc.others, "", "", false)

			got, err := startsNewCluster(context.Background(), reader, node, spec)
			checkError(t, err, "", false)
			if got != tc.want {
				t.Errorf("starts a new cluster: %t, want %t", got, tc.want)
			}
		})
	}

	t.Run("[ETCD-155] a first member does not start a new cluster when it cannot tell", func(t *testing.T) {
		node, spec, _ := removalNode()
		spec.AsFirstNode = true
		reader := removalClient(t, nil, "", "", true)

		got, err := startsNewCluster(context.Background(), reader, node, spec)
		if err == nil || got {
			t.Errorf("starts a new cluster: %t with the error %v, want an error and no new cluster", got, err)
		}
	})
}

// TestTheFirstMemberReadsOtherMembersFromTheAPIServer pins decision 79: the setup of a first member reads whether
// another member is set up with the reader of the API server, and not with the client of the cache, which can be
// behind.
func TestTheFirstMemberReadsOtherMembersFromTheAPIServer(t *testing.T) {
	objects := func(t *testing.T) []client.Object {
		objects := removalObjects(t)
		objects[6].(*kubevirtv1.VirtualMachineInstance).Status.Phase = kubevirtv1.Running
		return append(objects, &kubernetesimalv1alpha1.Etcd{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "etcd", UID: "etcd-uid"},
		})
	}
	// withoutOther drops the EtcdNode "other" of removalObjects, which is recorded as set up.
	withoutOther := func(objects []client.Object) []client.Object {
		var kept []client.Object
		for _, object := range objects {
			if object.GetName() != "other" {
				kept = append(kept, object)
			}
		}
		return kept
	}
	firstMember := func() (*kubernetesimalv1alpha1.EtcdNode, *kubernetesimalv1alpha1.EtcdNodeSpec,
		*kubernetesimalv1alpha1.EtcdNodeStatus) {
		node, spec, _ := removalNode()
		spec.AsFirstNode = true
		// The member is not set up yet.
		status := &kubernetesimalv1alpha1.EtcdNodeStatus{
			PeerServiceRef:            &corev1.LocalObjectReference{Name: "peer"},
			VirtualMachineInstanceRef: &corev1.LocalObjectReference{Name: "node"},
		}
		return node, spec, status
	}

	t.Run("[ETCD-155] [ETCD-151] a first member joins when the API server has another member set up that the "+
		"cache does not have yet", func(t *testing.T) {
		node, spec, status := firstMember()
		cache := removalClient(t, withoutOther(objects(t)), "", "", false)
		reader := removalClient(t, objects(t), "", "", false)
		runner := &stdinRunner{}
		cluster := &fakeCluster{listErr: stderrors.New("the cluster does not answer")}

		err := provisionEtcdMember(context.Background(), cache, reader, runner, cluster, node, spec, status,
			testMemberTLS())
		checkError(t, err, "the cluster does not answer", true)
		if len(runner.stdins) != 0 {
			t.Errorf("ran %d commands before the member was added to the cluster, want none", len(runner.stdins))
		}
	})

	t.Run("[ETCD-150] [ETCD-155] a first member starts a new cluster when the API server has no other member set "+
		"up", func(t *testing.T) {
		node, spec, status := firstMember()
		cache := removalClient(t, objects(t), "", "", false)
		reader := removalClient(t, withoutOther(objects(t)), "", "", false)
		runner := &stdinRunner{}

		err := provisionEtcdMember(context.Background(), cache, reader, runner, nil, node, spec, status,
			testMemberTLS())
		checkError(t, err, "", false)
		if len(runner.stdins) != 1 {
			t.Fatalf("ran %d commands, want the setup script", len(runner.stdins))
		}
		parsed, err := setupscript.Parse(runner.stdins[0])
		if err != nil {
			t.Fatal(err)
		}
		config, ok := parsed.Files["/etc/etcd/etcd.yaml"]
		if !ok {
			t.Fatal("the setup script writes no configuration of etcd")
		}
		if !containsLine(config.Content, "initial-cluster-state: new") {
			t.Errorf("the configuration is\n%s\nwant one of a new cluster", config.Content)
		}
	})
}
