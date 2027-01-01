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
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"io"
	"math/big"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// The tests below pin what removing a member does when something it needs is missing or fails: which missing object
// requeues, and which failure is an error.

// testCertificate returns a self-signed certificate and its private key in PEM, which serves as both the certificate
// authority and the client certificate.
func testCertificate(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// removalNode returns an EtcdNode of the Etcd object "etcd" whose member has joined, with its spec and status.
func removalNode() (*kubernetesimalv1alpha1.EtcdNode, *kubernetesimalv1alpha1.EtcdNodeSpec, *kubernetesimalv1alpha1.EtcdNodeStatus) {
	node := &kubernetesimalv1alpha1.EtcdNode{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNamespace,
		Name:      "node",
		UID:       "node-uid",
		Labels:    membership.Labels("etcd"),
	}}
	spec := &kubernetesimalv1alpha1.EtcdNodeSpec{
		CACertificateRef:     secretKeySelector("ca", "tls.crt"),
		ClientCertificateRef: secretKeySelector("client-cert", "tls.crt"),
		ClientPrivateKeyRef:  secretKeySelector("client-key", "tls.key"),
		SSHPrivateKeyRef:     secretKeySelector("ssh", "ssh"),
		ServiceRef:           corev1.LocalObjectReference{Name: "etcd"},
	}
	status := (&kubernetesimalv1alpha1.EtcdNodeStatus{
		PeerServiceRef:            &corev1.LocalObjectReference{Name: "peer"},
		VirtualMachineInstanceRef: &corev1.LocalObjectReference{Name: "node"},
	}).WithProvisioned(0, true, "")
	return node, spec, status
}

// removalObjects returns everything that removing the member of removalNode reads, with a second member that has
// joined the same cluster.
func removalObjects(t *testing.T) []client.Object {
	t.Helper()
	certificate, key := testCertificate(t)
	cluster := testService("etcd", "10.0.0.1")
	cluster.Spec.Ports = []corev1.ServicePort{{Name: serviceNameEtcd, Port: 2379}}
	peer := testService("peer", "10.0.0.2")
	peer.Spec.Ports = []corev1.ServicePort{{Name: serviceNameSSH, Port: 22, TargetPort: intstr.FromInt(22)}}
	other := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "other", Labels: membership.Labels("etcd")},
		Status:     *(&kubernetesimalv1alpha1.EtcdNodeStatus{}).WithProvisioned(0, true, ""),
	}
	return []client.Object{
		testSecret("ca", "tls.crt", string(certificate)),
		testSecret("client-cert", "tls.crt", string(certificate)),
		testSecret("client-key", "tls.key", string(key)),
		testSecret("ssh", "ssh", "private key"),
		cluster,
		peer,
		&kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "node"}},
		other,
		ownedByTestNode(testSecret("ssh-host-keypair-node", "ssh-publickey", "host key")),
		ownedByTestNode(testSecret("userdata-node", "userdata", "#cloud-config")),
	}
}

// removalClient serves objects, except those named in missing, and fails to get the one named failing and to list
// EtcdNodes when failList is set.
func removalClient(t *testing.T, objects []client.Object, missing, failing string, failList bool) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, kubernetesimalv1alpha1.AddToScheme, kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	var served []client.Object
	for _, object := range objects {
		if object.GetName() != missing {
			served = append(served, object)
		}
	}
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(served...).
		WithStatusSubresource(&kubernetesimalv1alpha1.EtcdNode{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(
				ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
			) error {
				if key.Name == failing {
					return apierrors.NewInternalError(errFailing)
				}
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if failList {
					return apierrors.NewInternalError(errFailing)
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()
}

// fakeCluster answers the member list with members, and records the IDs that it is asked to remove. Every member
// takes the member of the ID leader to be the leader, and the leader hands the leadership to the members whose IDs
// it is asked to, which it records, unless moveErr is set.
type fakeCluster struct {
	etcdclient.Interface
	members   []etcdclient.Member
	listErr   error
	removeErr error
	removed   []uint64
	leader    uint64
	leaderErr error
	moveErr   error
	moved     []uint64

	addErr     error
	updateErr  error
	promoteErr error
}

func (c *fakeCluster) MemberAddAsLearner(
	_ context.Context, _ string, _ *tls.Config, peerURLs []string,
) ([]etcdclient.Member, error) {
	if c.addErr != nil {
		return nil, c.addErr
	}
	c.members = append(c.members, etcdclient.Member{ID: 9, PeerURLs: peerURLs, IsLearner: true})
	return c.members, nil
}

func (c *fakeCluster) MemberUpdate(_ context.Context, _ string, _ *tls.Config, _ uint64, _ []string) error {
	return c.updateErr
}

func (c *fakeCluster) MemberPromote(_ context.Context, _ string, _ *tls.Config, _ uint64) error {
	return c.promoteErr
}

func (c *fakeCluster) MemberList(context.Context, string, *tls.Config) ([]etcdclient.Member, error) {
	return c.members, c.listErr
}

func (c *fakeCluster) MemberRemove(_ context.Context, _ string, _ *tls.Config, id uint64) error {
	c.removed = append(c.removed, id)
	return c.removeErr
}

func (c *fakeCluster) Leader(context.Context, string, *tls.Config) (uint64, error) {
	return c.leader, c.leaderErr
}

// MemberStatus answers for every member: the clusters of these tests have fewer than three voting members, so the
// operator stops none of them before their removal (ETCD-245).
func (c *fakeCluster) MemberStatus(context.Context, string, *tls.Config) (etcdclient.Status, error) {
	return etcdclient.Status{}, nil
}

func (c *fakeCluster) MoveLeader(_ context.Context, _ string, _ *tls.Config, transfereeID uint64) error {
	if c.moveErr != nil {
		return c.moveErr
	}
	c.moved = append(c.moved, transfereeID)
	c.leader = transfereeID
	return nil
}

func TestClientTLSConfig(t *testing.T) {
	for _, tc := range []struct {
		name             string
		missing, failing string
		change           func([]client.Object)
		want             string
		wantRequeue      bool
	}{
		{name: "all Secrets are there"},
		{name: "no CA certificate", missing: "ca", want: "waiting for a CA certificate prepared", wantRequeue: true},
		{name: "the CA certificate cannot be read", failing: "ca", want: "unable to get a CA certificate"},
		{
			name: "the CA certificate is not PEM",
			change: func(objects []client.Object) {
				objects[0].(*corev1.Secret).Data["tls.crt"] = []byte("not PEM")
			},
			want: "unable to load a client CA certificate from Secret",
		},
		{
			name:        "no client certificate",
			missing:     "client-cert",
			want:        "waiting for a client certificate prepared",
			wantRequeue: true,
		},
		{name: "the client certificate cannot be read", failing: "client-cert", want: "unable to get a client certificate"},
		{
			name:        "no client private key",
			missing:     "client-key",
			want:        "waiting for a client private key prepared",
			wantRequeue: true,
		},
		{name: "the client private key cannot be read", failing: "client-key", want: "unable to get a client private key"},
		{
			name: "the client private key does not match",
			change: func(objects []client.Object) {
				objects[2].(*corev1.Secret).Data["tls.key"] = []byte("not a key")
			},
			want: "unable to load a client certificate",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, spec, _ := removalNode()
			objects := removalObjects(t)
			if tc.change != nil {
				tc.change(objects)
			}
			c := removalClient(t, objects, tc.missing, tc.failing, false)

			config, err := clientTLSConfig(context.Background(), c, node, spec, "member.namespace.svc")
			checkError(t, err, tc.want, tc.wantRequeue)
			if tc.want == "" && (config == nil || len(config.Certificates) != 1 ||
				config.ServerName != "member.namespace.svc") {
				t.Errorf("got the TLS configuration %v, want one with the client certificate and the server name", config)
			}
		})
	}
}

func TestProbeEtcdMemberReportsMissingSecrets(t *testing.T) {
	node, spec, status := removalNode()
	objects := removalObjects(t)
	peer := objects[5].(*corev1.Service)
	peer.Spec.Ports = append(peer.Spec.Ports, corev1.ServicePort{Name: serviceNameEtcd, Port: 2379})
	c := removalClient(t, objects, "ca", "", false)

	_, _, err := probeEtcdMember(context.Background(), c, &fakeCluster{}, node, spec, status)
	checkError(t, err, "waiting for a CA certificate prepared", true)
}

func TestRemoveEtcdMember(t *testing.T) {
	for _, tc := range []struct {
		name             string
		missing, failing string
		cluster          *fakeCluster
		want             string
		wantRequeue      bool
		wantRemoved      []uint64
		wantMoved        []uint64
	}{
		{
			name:        "the member is listed",
			cluster:     &fakeCluster{members: []etcdclient.Member{{ID: 7, Name: "other"}, {ID: 9, Name: "node"}}},
			wantRemoved: []uint64{9},
		},
		{
			name: "the member is the leader",
			cluster: &fakeCluster{
				members: []etcdclient.Member{
					{ID: 7, Name: "other", ClientURLs: []string{"https://other:2379"}},
					{ID: 9, Name: "node", ClientURLs: []string{"https://node:2379"}},
				},
				leader: 9,
			},
			wantMoved:   []uint64{7},
			wantRemoved: []uint64{9},
		},
		{
			name: "the member is the leader and does not hand over the leadership",
			cluster: &fakeCluster{
				members: []etcdclient.Member{
					{ID: 7, Name: "other", ClientURLs: []string{"https://other:2379"}},
					{ID: 9, Name: "node", ClientURLs: []string{"https://node:2379"}},
				},
				leader:  9,
				moveErr: stderrors.New("unable to move the leadership to the etcd member 7: timeout"),
			},
			want: "waiting for the etcd member to hand over the leadership: " +
				"unable to move the leadership to the etcd member 7: timeout",
			wantRequeue: true,
		},
		{
			name: "the member is the leader and no other member has started",
			cluster: &fakeCluster{
				members: []etcdclient.Member{
					{ID: 7},
					{ID: 9, Name: "node", ClientURLs: []string{"https://node:2379"}},
				},
				leader: 9,
			},
			wantRemoved: []uint64{9},
		},
		{
			name: "the member does not answer which member is the leader",
			cluster: &fakeCluster{
				members: []etcdclient.Member{
					{ID: 7, Name: "other", ClientURLs: []string{"https://other:2379"}},
					{ID: 9, Name: "node", ClientURLs: []string{"https://node:2379"}},
				},
				leaderErr: stderrors.New("unable to get the status of the etcd member: timeout"),
			},
			wantRemoved: []uint64{9},
		},
		{
			name: "the member advertises no client URL",
			cluster: &fakeCluster{
				members: []etcdclient.Member{{ID: 7, Name: "other"}, {ID: 9, Name: "node"}},
				leader:  9,
			},
			wantRemoved: []uint64{9},
		},
		{
			name:    "the member is not listed",
			cluster: &fakeCluster{members: []etcdclient.Member{{ID: 7, Name: "other"}}},
		},
		{
			name:        "no cluster Service",
			missing:     "etcd",
			cluster:     &fakeCluster{},
			want:        "waiting for the etcd cluster Service prepared",
			wantRequeue: true,
		},
		{
			name:    "the cluster Service cannot be read",
			failing: "etcd",
			cluster: &fakeCluster{},
			want:    "unable to get an etcd address from the cluster Service",
		},
		{
			name:        "no client certificate",
			missing:     "client-cert",
			cluster:     &fakeCluster{},
			want:        "waiting for a client certificate prepared",
			wantRequeue: true,
		},
		{
			name:        "the cluster does not list its members",
			cluster:     &fakeCluster{listErr: stderrors.New("unable to list etcd members: timeout")},
			want:        "waiting for the etcd cluster to remove the member: unable to list etcd members: timeout",
			wantRequeue: true,
		},
		{
			name: "the cluster does not remove the member",
			cluster: &fakeCluster{
				members:   []etcdclient.Member{{ID: 9, Name: "node"}},
				removeErr: stderrors.New("unable to remove the etcd member 9: timeout"),
			},
			want:        "waiting for the etcd cluster to remove the member: unable to remove the etcd member 9: timeout",
			wantRequeue: true,
			wantRemoved: []uint64{9},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, spec, status := removalNode()
			c := removalClient(t, removalObjects(t), tc.missing, tc.failing, false)

			err := removeEtcdMember(context.Background(), c, tc.cluster, nil, node, spec, status)
			checkError(t, err, tc.want, tc.wantRequeue)
			if len(tc.cluster.removed) != len(tc.wantRemoved) {
				t.Fatalf("removed %v, want %v", tc.cluster.removed, tc.wantRemoved)
			}
			for i := range tc.wantRemoved {
				if tc.cluster.removed[i] != tc.wantRemoved[i] {
					t.Errorf("removed %v, want %v", tc.cluster.removed, tc.wantRemoved)
				}
			}
			if fmt.Sprint(tc.cluster.moved) != fmt.Sprint(tc.wantMoved) {
				t.Errorf("moved the leadership to %v, want %v", tc.cluster.moved, tc.wantMoved)
			}
		})
	}
}

func TestFinalizeEtcdMember(t *testing.T) {
	t.Run("a failed removal is reported in the status and requeues", func(t *testing.T) {
		node, spec, status := removalNode()
		c := removalClient(t, removalObjects(t), "", "", false)
		cluster := &fakeCluster{listErr: stderrors.New("unable to list etcd members: timeout")}

		newStatus, err := finalizeEtcdMember(context.Background(), c, cluster, nil, node, spec, status)
		checkError(t, err, "unable to list etcd members: timeout", true)
		if newStatus.IsMemberFinalized() {
			t.Error("the member is finalized, want it not to be")
		}
	})

	t.Run("the EtcdNodes cannot be listed", func(t *testing.T) {
		node, spec, status := removalNode()
		c := removalClient(t, removalObjects(t), "", "", true)

		_, err := finalizeEtcdMember(context.Background(), c, &fakeCluster{}, nil, node, spec, status)
		checkError(t, err, "unable to list the EtcdNodes of the Etcd object test/etcd", false)
	})

	t.Run("an EtcdNode without the labels of an Etcd object is removed through the cluster", func(t *testing.T) {
		node, spec, status := removalNode()
		node.Labels = nil
		objects := removalObjects(t)
		c := removalClient(t, objects[:len(objects)-1], "", "", false)
		cluster := &fakeCluster{members: []etcdclient.Member{{ID: 9, Name: "node"}}}

		newStatus, err := finalizeEtcdMember(context.Background(), c, cluster, nil, node, spec, status)
		checkError(t, err, "", false)
		if !newStatus.IsMemberFinalized() || len(cluster.removed) != 1 {
			t.Errorf("finalized %t and removed %v, want the member removed", newStatus.IsMemberFinalized(), cluster.removed)
		}
	})
}

// addressRunner records the address and the port at which it is asked to run each command.
type addressRunner struct {
	addresses []string
}

func (r *addressRunner) Run(
	_ context.Context, _ string, _, _ []byte, address string, port int, _ string, _ io.Reader,
) error {
	r.addresses = append(r.addresses, fmt.Sprintf("%s:%d", address, port))
	return nil
}

// TestSSHUsesThePortOfTheService pins that the operator logs in to a member at the cluster IP of the member's Service
// on the port of that Service, which is where a cluster IP is reached, and not on the port of the virtual machine
// that the Service forwards to (issue #389). The operator gives both the same number, so the test gives them two.
func TestSSHUsesThePortOfTheService(t *testing.T) {
	objectsWithPorts := func(t *testing.T) []client.Object {
		objects := removalObjects(t)
		peer := objects[5].(*corev1.Service)
		peer.Spec.Ports = []corev1.ServicePort{{Name: serviceNameSSH, Port: 2222, TargetPort: intstr.FromInt(22)}}
		vmi := objects[6].(*kubevirtv1.VirtualMachineInstance)
		vmi.Status.Phase = kubevirtv1.Running
		return objects
	}

	t.Run("setting a member up", func(t *testing.T) {
		node, spec, status := removalNode()
		// The first member, which asks nothing of etcd while no other member is set up (ETCD-155).
		spec.AsFirstNode = true
		var objects []client.Object
		for _, object := range objectsWithPorts(t) {
			if object.GetName() != "other" {
				objects = append(objects, object)
			}
		}
		objects = append(objects, &kubernetesimalv1alpha1.Etcd{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "etcd", UID: "etcd-uid"},
		})
		c := removalClient(t, objects, "", "", false)
		runner := &addressRunner{}

		err := provisionEtcdMember(context.Background(), c, c, runner, nil, node, spec, status,
			&memberTLS{address: "10.244.0.10"})
		checkError(t, err, "", false)
		if want := []string{"10.0.0.2:2222"}; fmt.Sprint(runner.addresses) != fmt.Sprint(want) {
			t.Errorf("ran commands at %v, want %v", runner.addresses, want)
		}
	})
}

// The message of an etcd cluster that does not answer says what the operator was asking of it, so that a member that
// cannot join is not said to be removed (issue #705).
func TestAClusterThatDoesNotAnswerIsWaitedForWithWhatTheOperatorWasDoing(t *testing.T) {
	const peerURL = "https://10.244.0.9:2380"
	timeout := stderrors.New("timeout")
	for _, tc := range []struct {
		name    string
		cluster *fakeCluster
		run     func(context.Context, client.Client, *fakeCluster) error
		want    string
	}{
		{
			name:    "adding a member, when the cluster does not list its members",
			cluster: &fakeCluster{members: []etcdclient.Member{{ID: 7, Name: "other"}}, listErr: timeout},
			want:    "waiting for the etcd cluster to add the member: timeout",
		},
		{
			name:    "adding a member, when the cluster does not add it",
			cluster: &fakeCluster{members: []etcdclient.Member{{ID: 7, Name: "other"}}, addErr: timeout},
			want:    "waiting for the etcd cluster to add the member: timeout",
		},
		{
			name: "changing the peer URL of a member",
			cluster: &fakeCluster{
				members: []etcdclient.Member{
					{ID: 7, Name: "other"},
					{ID: 9, Name: "node", PeerURLs: []string{"https://10.244.0.8:2380"}},
				},
				updateErr: timeout,
			},
			want: "waiting for the etcd cluster to change the peer URL of the member: timeout",
		},
		{
			name:    "promoting a learner, when the cluster does not list its members",
			cluster: &fakeCluster{listErr: timeout},
			run:     promote(peerURL),
			want:    "waiting for the etcd cluster to promote the member: timeout",
		},
		{
			name: "promoting a learner, when the cluster does not promote it",
			cluster: &fakeCluster{
				members:    []etcdclient.Member{{ID: 9, PeerURLs: []string{peerURL}, IsLearner: true}},
				promoteErr: timeout,
			},
			run:  promote(peerURL),
			want: "waiting for the etcd cluster to promote the member: timeout",
		},
		{
			name:    "asking whether a member that comes back has started",
			cluster: &fakeCluster{listErr: timeout},
			run: func(ctx context.Context, c client.Client, cluster *fakeCluster) error {
				node, spec, _ := removalNode()
				status := &kubernetesimalv1alpha1.EtcdNodeStatus{
					DataDiskRef: &corev1.LocalObjectReference{Name: "data-node"},
				}
				_, err := memberStarted(ctx, c, cluster, node, spec, status)
				return err
			},
			want: "waiting for the etcd cluster to answer: timeout",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := removalClient(t, removalObjects(t), "", "", false)
			run := tc.run
			if run == nil {
				run = func(ctx context.Context, c client.Client, cluster *fakeCluster) error {
					node, spec, _ := removalNode()
					_, _, err := addLearner(ctx, c, cluster, node, spec, &kubernetesimalv1alpha1.EtcdNodeStatus{},
						"node", peerURL)
					return err
				}
			}
			err := run(context.Background(), c, tc.cluster)
			checkError(t, err, tc.want, true)
			if err != nil && err.Error() != tc.want {
				t.Errorf("got the error %q, want %q", err, tc.want)
			}
		})
	}
}

// promote returns a run of promoteLearner for the member of removalNode with a peer URL.
func promote(peerURL string) func(context.Context, client.Client, *fakeCluster) error {
	return func(ctx context.Context, c client.Client, cluster *fakeCluster) error {
		node, spec, _ := removalNode()
		return promoteLearner(ctx, c, cluster, node, spec, peerURL)
	}
}
