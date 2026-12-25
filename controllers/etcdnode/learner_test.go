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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// peerCertificateFor returns a certificate in PEM for an IP address, as the peer certificate of a member names it.
func peerCertificateFor(t *testing.T, address string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "node"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP(address)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// unprovisionedNode is removalNode before its member was set up, with the Secret member-tls-node whose peer
// certificate names the address 10.244.0.9.
func unprovisionedNode(t *testing.T) (
	*kubernetesimalv1alpha1.EtcdNode,
	*kubernetesimalv1alpha1.EtcdNodeSpec,
	*kubernetesimalv1alpha1.EtcdNodeStatus,
	[]client.Object,
) {
	t.Helper()
	node, spec, _ := removalNode()
	status := &kubernetesimalv1alpha1.EtcdNodeStatus{
		PeerServiceRef:            &corev1.LocalObjectReference{Name: "peer"},
		VirtualMachineInstanceRef: &corev1.LocalObjectReference{Name: "node"},
	}
	objects := append(removalObjects(t),
		ownedByTestNode(testSecret("member-tls-node", memberTLSPeerCertificateKey,
			string(peerCertificateFor(t, "10.244.0.9")))))
	return node, spec, status, objects
}

func TestFinalizingAMemberThatIsNotSetUpRemovesItsLearner(t *testing.T) {
	learner := etcdclient.Member{ID: 7, PeerURLs: []string{"https://10.244.0.9:2380"}, IsLearner: true}
	started := etcdclient.Member{
		ID: 3, Name: "other", PeerURLs: []string{"https://10.244.0.3:2380"},
		ClientURLs: []string{"https://10.244.0.3:2379"},
	}

	t.Run("a learner without a name with the peer URL of the member is removed", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "", false)
		cluster := &fakeCluster{members: []etcdclient.Member{started, learner}}

		newStatus, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
		checkError(t, err, "", false)
		if len(cluster.removed) != 1 || cluster.removed[0] != learner.ID {
			t.Errorf("removed %v, want the learner %d", cluster.removed, learner.ID)
		}
		if newStatus.IsMemberFinalized() {
			t.Error("a member that was not set up is finalized as one that was")
		}
	})

	t.Run("a learner that started under the name of the member is removed by its name", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "", false)
		startedLearner := etcdclient.Member{
			ID: 7, Name: "node", PeerURLs: learner.PeerURLs, ClientURLs: []string{"https://10.244.0.9:2379"},
			IsLearner: true,
		}
		cluster := &fakeCluster{members: []etcdclient.Member{started, startedLearner}, leader: started.ID}

		_, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
		checkError(t, err, "", false)
		if len(cluster.removed) != 1 || cluster.removed[0] != startedLearner.ID {
			t.Errorf("removed %v, want the learner %d", cluster.removed, startedLearner.ID)
		}
	})

	for _, tc := range []struct {
		description string
		members     []etcdclient.Member
		change      func(objects []client.Object) []client.Object
	}{
		{
			description: "a member with another name and the peer URL is not removed",
			members: []etcdclient.Member{started, {
				ID: 7, Name: "later", PeerURLs: learner.PeerURLs, ClientURLs: []string{"https://10.244.0.9:2379"},
			}},
		},
		{
			description: "no entry has the peer URL",
			members: []etcdclient.Member{started, {
				ID: 8, PeerURLs: []string{"https://10.244.0.99:2380"}, IsLearner: true,
			}},
		},
		{
			description: "the member has no Secret member-tls",
			members:     []etcdclient.Member{started, learner},
			change: func(objects []client.Object) []client.Object {
				return objects[:len(objects)-1]
			},
		},
		{
			description: "the Secret member-tls is not owned",
			members:     []etcdclient.Member{started, learner},
			change: func(objects []client.Object) []client.Object {
				objects[len(objects)-1].SetOwnerReferences(nil)
				return objects
			},
		},
		{
			description: "the Secret member-tls names no address",
			members:     []etcdclient.Member{started, learner},
			change: func(objects []client.Object) []client.Object {
				objects[len(objects)-1] = ownedByTestNode(testSecret("member-tls-node", "peer.crt", "not PEM"))
				return objects
			},
		},
		{
			description: "the peer certificate of another member names the address",
			members:     []etcdclient.Member{started, learner},
			change: func(objects []client.Object) []client.Object {
				other := testSecret("member-tls-other", memberTLSPeerCertificateKey,
					string(peerCertificateFor(t, "10.244.0.9")))
				return append(objects, other)
			},
		},
		{
			description: "no other member was set up",
			members:     []etcdclient.Member{started, learner},
			change: func(objects []client.Object) []client.Object {
				for i, object := range objects {
					if other, ok := object.(*kubernetesimalv1alpha1.EtcdNode); ok {
						other = other.DeepCopy()
						other.Status = kubernetesimalv1alpha1.EtcdNodeStatus{}
						objects[i] = other
					}
				}
				return objects
			},
		},
	} {
		t.Run(tc.description+", and nothing is removed", func(t *testing.T) {
			node, spec, status, objects := unprovisionedNode(t)
			if tc.change != nil {
				objects = tc.change(objects)
			}
			c := removalClient(t, objects, "", "", false)
			cluster := &fakeCluster{members: tc.members}

			_, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
			checkError(t, err, "", false)
			if len(cluster.removed) != 0 {
				t.Errorf("removed %v, want nothing", cluster.removed)
			}
		})
	}

	t.Run("a cluster that does not answer is tried again", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "", false)
		cluster := &fakeCluster{listErr: fmt.Errorf("unable to list etcd members: timeout")}

		newStatus, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
		checkError(t, err, "unable to list etcd members: timeout", true)
		if newStatus.IsMemberFinalized() {
			t.Error("the member is finalized")
		}
	})

	t.Run("a removal that etcd refuses for now is tried again", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "", false)
		cluster := &fakeCluster{
			members:   []etcdclient.Member{started, learner},
			removeErr: fmt.Errorf("%w: etcdserver: unhealthy cluster", etcdclient.ErrRefusedForNow),
		}

		_, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
		checkError(t, err, "unhealthy cluster", true)
	})

	t.Run("a removal that fails is tried again", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "", false)
		cluster := &fakeCluster{members: []etcdclient.Member{started, learner}, removeErr: fmt.Errorf("timeout")}

		_, err := finalizeEtcdMember(context.Background(), c, cluster, &recordingRunner{}, node, spec, status)
		checkError(t, err, "timeout", true)
	})

	t.Run("the Secret member-tls cannot be read", func(t *testing.T) {
		node, spec, status, objects := unprovisionedNode(t)
		c := removalClient(t, objects, "", "member-tls-node", false)

		_, err := finalizeEtcdMember(context.Background(), c, &fakeCluster{}, &recordingRunner{}, node, spec, status)
		checkError(t, err, "unable to get the Secret of the certificates of the etcd member", false)
	})
}
