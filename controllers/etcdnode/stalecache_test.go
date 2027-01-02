/*
MIT License

Copyright (c) 2027 Kazumasa Kohtaka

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
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace/noop"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/pki"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// The tests below hold the cache of the reconciler back (issue #945). Each sets a member up with the reconciler, takes
// a copy of its EtcdNode before the status write of one reconciliation, and then reconciles once more with a cache
// that still holds that copy, as when the event of the write has not reached the cache yet. They claim no
// requirement: the reconciler must act on what the API server holds, whatever the cache shows.

// staleCluster is an etcd cluster whose members change as the reconciler asks, and that stops answering when down.
type staleCluster struct {
	etcdclient.Interface
	members []etcdclient.Member
	nextID  uint64
	down    bool
}

var errClusterDown = stderrors.New("the etcd cluster does not answer")

func (c *staleCluster) MemberList(context.Context, string, *tls.Config) ([]etcdclient.Member, error) {
	if c.down {
		return nil, errClusterDown
	}
	return append([]etcdclient.Member(nil), c.members...), nil
}

func (c *staleCluster) MemberAddAsLearner(
	_ context.Context, _ string, _ *tls.Config, peerURLs []string,
) ([]etcdclient.Member, error) {
	if c.down {
		return nil, errClusterDown
	}
	c.nextID++
	c.members = append(c.members, etcdclient.Member{ID: c.nextID, PeerURLs: peerURLs, IsLearner: true})
	return append([]etcdclient.Member(nil), c.members...), nil
}

func (c *staleCluster) MemberPromote(_ context.Context, _ string, _ *tls.Config, id uint64) error {
	if c.down {
		return errClusterDown
	}
	for i := range c.members {
		if c.members[i].ID == id {
			c.members[i].IsLearner = false
		}
	}
	return nil
}

func (c *staleCluster) MemberUpdate(_ context.Context, _ string, _ *tls.Config, id uint64, peerURLs []string) error {
	if c.down {
		return errClusterDown
	}
	for i := range c.members {
		if c.members[i].ID == id {
			c.members[i].PeerURLs = peerURLs
		}
	}
	return nil
}

// Health answers that every member is healthy.
func (c *staleCluster) Health(context.Context, string, *tls.Config) (bool, string, error) {
	return true, "", nil
}

// Learner answers that no member is a learner.
func (c *staleCluster) Learner(context.Context, string, *tls.Config) (bool, error) { return false, nil }

// staleRunner records the scripts that it runs. A setup script starts the member in the cluster: the entry of a learner
// that has not started gets its name, or a first member gets an entry. With unreachable set, the machine does not answer.
type staleRunner struct {
	cluster     *staleCluster
	name        string
	scripts     []string
	unreachable bool
}

func (r *staleRunner) Run(
	_ context.Context, _ string, _, _ []byte, _ string, _ int, _ string, stdin io.Reader,
) error {
	if r.unreachable {
		return &ssh.ConnectError{Err: stderrors.New("connection refused")}
	}
	body, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	script := string(body)
	r.scripts = append(r.scripts, script)
	if !strings.Contains(script, "Sets up the etcd member") {
		return nil
	}
	for i := range r.cluster.members {
		if r.cluster.members[i].Name == "" {
			r.cluster.members[i].Name = r.name
		}
	}
	if !r.hasMember() {
		r.cluster.nextID++
		r.cluster.members = append(r.cluster.members, etcdclient.Member{ID: r.cluster.nextID, Name: r.name})
	}
	return nil
}

func (r *staleRunner) hasMember() bool {
	for _, member := range r.cluster.members {
		if member.Name == r.name {
			return true
		}
	}
	return false
}

// staleEnv is a member and the API server that holds its objects.
type staleEnv struct {
	api     client.Client
	key     types.NamespacedName
	cluster *staleCluster
	runner  *staleRunner
	r       *Reconciler
	// vmis holds the VirtualMachineInstances, which the fake client cannot apply to, since their type has fields
	// that its type converter does not support. machines counts those created, which gives each its UID and address.
	vmis     map[string]*kubevirtv1.VirtualMachineInstance
	machines int
}

// vmiFuncs serves the VirtualMachineInstances from vmis.
func (e *staleEnv) vmiFuncs() interceptor.Funcs {
	notFound := func(name string) error {
		return apierrors.NewNotFound(schema.GroupResource{Group: "kubevirt.io", Resource: "virtualmachineinstances"},
			name)
	}
	return interceptor.Funcs{
		Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			vmi, ok := obj.(*kubevirtv1.VirtualMachineInstance)
			if !ok {
				return c.Get(ctx, key, obj, opts...)
			}
			stored, ok := e.vmis[key.Name]
			if !ok {
				return notFound(key.Name)
			}
			stored.DeepCopyInto(vmi)
			return nil
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			vmi, ok := obj.(*kubevirtv1.VirtualMachineInstance)
			if !ok {
				return c.Create(ctx, obj, opts...)
			}
			e.machines++
			vmi.UID = types.UID(fmt.Sprintf("vmi-uid-%d", e.machines))
			vmi.ResourceVersion = "1"
			e.vmis[vmi.Name] = vmi.DeepCopy()
			return nil
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*kubevirtv1.VirtualMachineInstance); !ok {
				return c.Delete(ctx, obj, opts...)
			}
			if _, ok := e.vmis[obj.GetName()]; !ok {
				return notFound(obj.GetName())
			}
			delete(e.vmis, obj.GetName())
			return nil
		},
	}
}

func staleScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, kubernetesimalv1alpha1.AddToScheme, kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}

// newStaleEnv returns a member of the Etcd object "etcd" with a data disk, not set up yet. A first member starts the
// cluster; another joins a cluster whose member "other" runs.
func newStaleEnv(t *testing.T, first bool) *staleEnv {
	t.Helper()
	scheme := staleScheme(t)
	caCert, caKey, err := pki.CreateCertificateAuthority("etcd-ca", pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(caCert)
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	keyBlock, _ := pem.Decode(caKey)
	key, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	clientCert, clientKey, err := pki.IssueClientCertificate("client", nil, ca, key, pki.WithKeySize(1024))
	if err != nil {
		t.Fatal(err)
	}
	node := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  testNamespace,
			Name:       "node",
			UID:        testNodeUID,
			Generation: 1,
			Labels:     membership.Labels("etcd"),
			Finalizers: []string{"kubernetesimal.kkohtaka.org/finalizer"},
		},
		Spec: kubernetesimalv1alpha1.EtcdNodeSpec{
			ContainerDiskImage:   "registry.example/etcd:v1",
			CACertificateRef:     secretKeySelector("ca", "tls.crt"),
			CAPrivateKeyRef:      secretKeySelector("ca", "tls.key"),
			ClientCertificateRef: secretKeySelector("client", "tls.crt"),
			ClientPrivateKeyRef:  secretKeySelector("client", "tls.key"),
			SSHPrivateKeyRef:     secretKeySelector("ssh", "ssh-privatekey"),
			SSHPublicKeyRef:      secretKeySelector("ssh", "ssh-publickey"),
			ServiceRef:           corev1.LocalObjectReference{Name: "etcd"},
			AsFirstNode:          first,
			DataDisk:             &kubernetesimalv1alpha1.DataDisk{Size: resource.MustParse("1Gi")},
		},
	}
	cluster := testService("etcd", "10.0.0.1")
	cluster.Spec.Ports = []corev1.ServicePort{{Name: serviceNameEtcd, Port: 2379}}
	objects := []client.Object{
		node,
		&kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "etcd", UID: "etcd-uid"}},
		cluster,
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "ca"},
			Data:       map[string][]byte{"tls.crt": caCert, "tls.key": caKey},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "client"},
			Data:       map[string][]byte{"tls.crt": clientCert, "tls.key": clientKey},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "ssh"},
			Data: map[string][]byte{
				"ssh-privatekey": []byte("private key"),
				"ssh-publickey":  []byte("ssh-ed25519 AAAA test"),
			},
		},
	}
	staleCluster := &staleCluster{nextID: 100}
	if !first {
		staleCluster.members = []etcdclient.Member{{
			ID: 7, Name: "other", PeerURLs: []string{"https://10.244.0.7:2380"},
		}}
		objects = append(objects, &kubernetesimalv1alpha1.EtcdNode{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "other", Labels: membership.Labels("etcd")},
			Status:     *(&kubernetesimalv1alpha1.EtcdNodeStatus{}).WithProvisioned(1, true, ""),
		})
	}
	runner := &staleRunner{cluster: staleCluster, name: newPeerServiceName(node)}
	e := &staleEnv{
		key:     client.ObjectKeyFromObject(node),
		cluster: staleCluster,
		runner:  runner,
		vmis:    map[string]*kubevirtv1.VirtualMachineInstance{},
	}
	e.api = fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(&kubernetesimalv1alpha1.EtcdNode{}).
		WithInterceptorFuncs(e.vmiFuncs()).
		Build()
	e.r = &Reconciler{
		Client:        e.api,
		APIReader:     e.api,
		Scheme:        scheme,
		Tracer:        noop.NewTracerProvider().Tracer("test"),
		CommandRunner: runner,
		EtcdClient:    staleCluster,
		KeySize:       1024,
	}
	return e
}

// node returns the EtcdNode as the API server holds it.
func (e *staleEnv) node(t *testing.T) *kubernetesimalv1alpha1.EtcdNode {
	t.Helper()
	var node kubernetesimalv1alpha1.EtcdNode
	if err := e.api.Get(context.Background(), e.key, &node); err != nil {
		t.Fatal(err)
	}
	return &node
}

// boot gives the peer Service its cluster IP, and the virtual machine of the member, once it exists, a UID, an
// address, and the phase Running, as Kubernetes and KubeVirt would.
func (e *staleEnv) boot(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	var service corev1.Service
	if err := e.api.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: newPeerServiceName(e.node(t))},
		&service); err == nil && service.Spec.ClusterIP == "" {
		service.Spec.ClusterIP = "10.0.0.2"
		if err := e.api.Update(ctx, &service); err != nil {
			t.Fatal(err)
		}
	}
	vmi, ok := e.vmis[newVirtualMachineInstanceName(e.node(t))]
	if !ok || vmi.Status.Phase == kubevirtv1.Running {
		return
	}
	vmi.Status.Phase = kubevirtv1.Running
	vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{{
		IPs: []string{fmt.Sprintf("10.244.0.%d", 10+e.machines)},
	}}
}

// vmiUID returns the UID of the virtual machine of the member.
func (e *staleEnv) vmiUID(t *testing.T) types.UID {
	t.Helper()
	vmi, ok := e.vmis[newVirtualMachineInstanceName(e.node(t))]
	if !ok {
		t.Fatal("the member has no virtual machine")
	}
	return vmi.UID
}

// reconcileUntil reconciles the member, reading it from the API server, until done accepts it. It returns the
// EtcdNode as the API server held it before the reconciliation after which done accepted it.
func (e *staleEnv) reconcileUntil(
	t *testing.T, done func(*kubernetesimalv1alpha1.EtcdNode) bool,
) *kubernetesimalv1alpha1.EtcdNode {
	t.Helper()
	for range 20 {
		e.boot(t)
		before := e.node(t)
		if _, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key}); err != nil {
			t.Fatalf("Reconcile failed: %v", err)
		}
		if done(e.node(t)) {
			return before
		}
	}
	t.Fatalf("the member did not get there; its status is %+v", e.node(t).Status)
	return nil
}

// reconcileFromCache reconciles the member once more with a cache that holds cached for the EtcdNode, and everything
// else as the API server holds it.
func (e *staleEnv) reconcileFromCache(t *testing.T, cached *kubernetesimalv1alpha1.EtcdNode) {
	t.Helper()
	e.r.Client = interceptor.NewClient(e.api.(client.WithWatch), interceptor.Funcs{
		Get: func(
			ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
		) error {
			if node, ok := obj.(*kubernetesimalv1alpha1.EtcdNode); ok && key == e.key {
				cached.DeepCopyInto(node)
				return nil
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	defer func() { e.r.Client = e.api }()
	e.runner.scripts = nil
	if _, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key}); err != nil {
		t.Logf("Reconcile from the cache: %v", err)
	}
}

// reconcilerFields returns what the reconciler owns of a status, but its phase and the times of its conditions.
func reconcilerFields(status *kubernetesimalv1alpha1.EtcdNodeStatus) string {
	fields := fmt.Sprintf("memberID=%q provisionedVirtualMachineInstanceUID=%q installedCertificateSerial=%q",
		status.MemberID, status.ProvisionedVirtualMachineInstanceUID, status.InstalledCertificateSerial)
	for _, condition := range status.Conditions {
		switch condition.Type {
		case kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeNameConflict:
			fields += fmt.Sprintf(" %s=%s(%s: %q)", condition.Type, condition.Status, condition.Reason,
				condition.Message)
		}
	}
	return fields
}

// readiness returns the condition Ready that the prober gives the member as the API server holds it. The prober does
// not write it: the fake client applies a list of conditions as a whole, where the API server merges them by type.
func (e *staleEnv) readiness(t *testing.T) string {
	t.Helper()
	node := e.node(t)
	prober := &Prober{Client: e.api, EtcdClient: e.cluster}
	status, err := prober.doReconcile(context.Background(), node, &node.Spec, node.Status.DeepCopy())
	if err != nil {
		t.Fatalf("probing failed: %v", err)
	}
	ready := meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
	return fmt.Sprintf("%s(%q)", ready.Status, ready.Message)
}

// expectKept fails when the reconciliation from the cache ran a script on the machine of the member, or changed what
// the reconciler owns of its status, or when the member is not ready at the next probe.
func (e *staleEnv) expectKept(t *testing.T, stored *kubernetesimalv1alpha1.EtcdNode) {
	t.Helper()
	defer func() {
		if ready := e.readiness(t); ready != `True("")` {
			t.Errorf("the prober finds the member not ready: %s", ready)
		}
	}()
	if n := len(e.runner.scripts); n != 0 {
		t.Errorf("the reconciliation from the cache ran scripts on the machine of the member again: %d", n)
	}
	after := e.node(t)
	if got, want := reconcilerFields(&after.Status), reconcilerFields(&stored.Status); got != want {
		t.Errorf("the reconciliation from the cache changed the status\n got: %s\nwant: %s", got, want)
	}
}

func TestReconcileWithStaleCache(t *testing.T) {
	provisioned := func(node *kubernetesimalv1alpha1.EtcdNode) bool { return node.Status.IsProvisioned() }

	for _, tc := range []struct {
		name  string
		first bool
		// fail makes the steps that the reconciliation from the cache takes again fail.
		fail func(*staleEnv)
	}{
		{name: "a first member that was just set up", first: true},
		{name: "a first member that was just set up, when its machine does not answer", first: true,
			fail: func(e *staleEnv) { e.runner.unreachable = true }},
		{name: "a member that was just set up and joined, with data"},
		{name: "a member that was just set up and joined, with data, when the cluster does not answer",
			fail: func(e *staleEnv) { e.cluster.down = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newStaleEnv(t, tc.first)
			cached := e.reconcileUntil(t, provisioned)
			stored := e.node(t)
			if stored.Status.MemberID == "" || stored.Status.ProvisionedVirtualMachineInstanceUID == "" {
				t.Fatalf("the member was set up without its identifier or its machine: %+v", stored.Status)
			}
			if ready := e.readiness(t); ready != `True("")` {
				t.Fatalf("the member is not ready: %s", ready)
			}
			if tc.fail != nil {
				tc.fail(e)
			}
			e.reconcileFromCache(t, cached)
			e.expectKept(t, stored)
		})
	}

	for _, tc := range []struct {
		name string
		fail func(*staleEnv)
	}{
		{name: "a member that came back in a new virtual machine"},
		{name: "a member that came back in a new virtual machine, when its machine does not answer",
			fail: func(e *staleEnv) { e.runner.unreachable = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newStaleEnv(t, false)
			e.reconcileUntil(t, provisioned)
			setUpIn := e.node(t).Status.ProvisionedVirtualMachineInstanceUID
			// The virtual machine is lost, and the member comes back in a new one (ETCD-174).
			var vmi kubevirtv1.VirtualMachineInstance
			vmi.Namespace, vmi.Name = testNamespace, newVirtualMachineInstanceName(e.node(t))
			if err := e.api.Delete(context.Background(), &vmi); err != nil {
				t.Fatal(err)
			}
			cached := e.reconcileUntil(t, func(node *kubernetesimalv1alpha1.EtcdNode) bool {
				uid := node.Status.ProvisionedVirtualMachineInstanceUID
				return uid != "" && uid != setUpIn
			})
			stored := e.node(t)
			if stored.Status.ProvisionedVirtualMachineInstanceUID != e.vmiUID(t) {
				t.Fatalf("the member came back in %q, and its machine is %q",
					stored.Status.ProvisionedVirtualMachineInstanceUID, e.vmiUID(t))
			}
			if ready := e.readiness(t); ready != `True("")` {
				t.Fatalf("the member is not ready: %s", ready)
			}
			if tc.fail != nil {
				tc.fail(e)
			}
			e.reconcileFromCache(t, cached)
			e.expectKept(t, stored)
		})
	}
}
