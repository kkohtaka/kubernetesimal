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

package controllers

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"reflect"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// fakeKubeVirt plays the part of KubeVirt in envtest. It reports every VirtualMachineInstance as running, as soon as
// it sees it, unless the namespace of the object is held. Like KubeVirt with the bridge binding, it reports the
// address of the machine's Pod in the Pod network as the address of the machine's interface. Every machine gets an
// address of its own, which is never the cluster address of a Service.
type fakeKubeVirt struct {
	client client.Client

	mu        sync.Mutex
	held      map[string]bool
	addresses int
}

// podNetwork is the range that the fake KubeVirt takes the addresses of the machines from. The API server of envtest
// gives Services cluster addresses from serviceNetwork, so the two never meet.
const podNetwork = "10.244"

// serviceNetwork is the range of the cluster addresses of Services in envtest.
const serviceNetwork = "10.0.0.0/16"

// nextAddress returns an address in the Pod network that no machine has had before.
func (k *fakeKubeVirt) nextAddress() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.addresses++
	return fmt.Sprintf("%s.%d.%d", podNetwork, k.addresses/250, k.addresses%250+1)
}

// addressOf returns the address that the fake KubeVirt reported for a machine, or nothing before it did.
func addressOf(vmi *kubevirtv1.VirtualMachineInstance) string {
	for _, iface := range vmi.Status.Interfaces {
		if iface.IP != "" {
			return iface.IP
		}
	}
	return ""
}

func newFakeKubeVirt() *fakeKubeVirt {
	return &fakeKubeVirt{held: map[string]bool{}}
}

// SetClient makes the fake KubeVirt use a client of the manager that runs it, from now on.
func (k *fakeKubeVirt) SetClient(c client.Client) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.client = c
}

func (k *fakeKubeVirt) getClient() client.Client {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.client
}

// Hold keeps the virtual machines of a namespace from starting, until Release is called.
func (k *fakeKubeVirt) Hold(namespace string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held[namespace] = true
}

// Release starts the virtual machines of a namespace that Hold kept from starting.
func (k *fakeKubeVirt) Release(ctx context.Context, namespace string) error {
	k.mu.Lock()
	delete(k.held, namespace)
	k.mu.Unlock()

	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := k.getClient().List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return err
	}
	for i := range vmis.Items {
		if _, err := k.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&vmis.Items[i])}); err != nil {
			return err
		}
	}
	return nil
}

func (k *fakeKubeVirt) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	k.mu.Lock()
	held := k.held[req.Namespace]
	k.mu.Unlock()
	if held {
		return ctrl.Result{}, nil
	}

	var vmi kubevirtv1.VirtualMachineInstance
	if err := k.getClient().Get(ctx, req.NamespacedName, &vmi); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !vmi.DeletionTimestamp.IsZero() || vmi.Status.Phase == kubevirtv1.Running {
		return ctrl.Result{}, nil
	}

	address := k.nextAddress()
	vmi.Status.Phase = kubevirtv1.Running
	vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{
		{Name: "default", IP: address, IPs: []string{address}},
	}
	if err := k.getClient().Update(ctx, &vmi); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (k *fakeKubeVirt) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("fake-kubevirt").
		For(&kubevirtv1.VirtualMachineInstance{}).
		Complete(k)
}

// commandCall is one command that the operator ran on a machine.
type commandCall struct {
	PrivateKey []byte
	HostKey    []byte
	Address    string
	Port       int
	Command    string
}

// fakeCommandRunner stands in for SSH. It records every command, and answers it with what the test decides. Until a
// test decides otherwise, every command succeeds.
type fakeCommandRunner struct {
	mu     sync.Mutex
	calls  []commandCall
	answer func(commandCall) error
	hang   func(commandCall) bool
}

var _ etcdnode.CommandRunner = (*fakeCommandRunner)(nil)

func newFakeCommandRunner() *fakeCommandRunner {
	return &fakeCommandRunner{}
}

func (r *fakeCommandRunner) Run(
	ctx context.Context,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
) error {
	call := commandCall{
		PrivateKey: append([]byte(nil), privateKey...),
		HostKey:    append([]byte(nil), hostKey...),
		Address:    address,
		Port:       port,
		Command:    command,
	}

	r.mu.Lock()
	r.calls = append(r.calls, call)
	answer, hang := r.answer, r.hang
	r.mu.Unlock()

	if hang != nil && hang(call) {
		// Like a machine that accepted the connection and never finishes the command, it gives up only when the
		// operator does.
		<-ctx.Done()
		return fmt.Errorf("unable to complete a command: %w", ctx.Err())
	}
	if answer != nil {
		return answer(call)
	}
	return nil
}

// Answer decides what the commands return from now on. A nil function makes every command succeed.
func (r *fakeCommandRunner) Answer(answer func(commandCall) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer = answer
}

// Hang makes the commands that hang accepts never finish, from now on. A nil function lets every command finish.
func (r *fakeCommandRunner) Hang(hang func(commandCall) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hang = hang
}

// CallsTo returns the commands that were run on the machine at an address, in order.
func (r *fakeCommandRunner) CallsTo(address string) []commandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var calls []commandCall
	for _, call := range r.calls {
		if call.Address == address {
			calls = append(calls, call)
		}
	}
	return calls
}

// etcdCall is one request that the operator made to etcd. Target is the address or the URL that it was made to.
// Refused is the error with which the operator refused the certificate that the server at the target presented, or
// nil when no certificate was presented or the operator accepted it.
type etcdCall struct {
	Method    string
	Target    string
	TLSConfig *tls.Config
	Refused   error
}

const (
	etcdMethodHealth       = "Health"
	etcdMethodMemberList   = "MemberList"
	etcdMethodMemberStatus = "MemberStatus"
	etcdMethodMemberRemove = "MemberRemove"
	etcdMethodLeader       = "Leader"
	etcdMethodMoveLeader   = "MoveLeader"
)

// fakeEtcdClient stands in for etcd. It records every request, and answers it with what the test decides. Until a
// test decides otherwise, nothing answers: no address is healthy, and no cluster lists its members.
//
// A test can make the server at a target present a certificate. Every request to that target then starts with a real
// TLS handshake, made with the TLS configuration that the operator passed and a server that presents the certificate.
// When the handshake fails, the request fails with its error, as it would with a real etcd, and the test's answer is
// not asked.
type fakeEtcdClient struct {
	mu           sync.Mutex
	calls        []etcdCall
	presented    map[string]tls.Certificate
	health       func(address string) (bool, error)
	memberList   func(address string) ([]etcdclient.Member, error)
	memberStatus func(clientURL string) error
	memberRemove func(address string, id uint64) error
	leader       func(clientURL string) (uint64, error)
	moveLeader   func(clientURL string, transfereeID uint64) error
}

var _ etcdclient.Interface = (*fakeEtcdClient)(nil)

func newFakeEtcdClient() *fakeEtcdClient {
	return &fakeEtcdClient{presented: map[string]tls.Certificate{}}
}

// record records a request, after making the TLS handshake with the server at its target when the server presents a
// certificate. It returns the error of a handshake that failed.
func (c *fakeEtcdClient) record(method, target string, tlsConfig *tls.Config) error {
	c.mu.Lock()
	certificate, presents := c.presented[target]
	c.mu.Unlock()

	var refused error
	if presents {
		refused = handshake(tlsConfig, certificate)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, etcdCall{Method: method, Target: target, TLSConfig: tlsConfig, Refused: refused})
	return refused
}

// handshake makes a TLS handshake between a client with a configuration and a server that presents a certificate,
// over a connection on the loopback interface. It returns the error of the client.
func handshake(clientConfig *tls.Config, certificate tls.Certificate) error {
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		return fmt.Errorf("the fake server cannot listen: %w", err)
	}
	defer func() { _ = listener.Close() }()

	served := make(chan struct{})
	go func() {
		defer close(served)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		_ = conn.(*tls.Conn).Handshake()
	}()
	defer func() { <-served }()

	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if clientConfig != nil {
		config = clientConfig.Clone()
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", listener.Addr().String(), config)
	if err != nil {
		return err
	}
	return conn.Close()
}

// Present makes the server at a target present a certificate from now on.
func (c *fakeEtcdClient) Present(target string, certificate tls.Certificate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.presented[target] = certificate
}

func (c *fakeEtcdClient) Health(_ context.Context, address string, tlsConfig *tls.Config) (bool, error) {
	if err := c.record(etcdMethodHealth, address, tlsConfig); err != nil {
		return false, err
	}

	c.mu.Lock()
	health := c.health
	c.mu.Unlock()
	if health == nil {
		return false, nil
	}
	return health(address)
}

func (c *fakeEtcdClient) MemberList(
	_ context.Context,
	address string,
	tlsConfig *tls.Config,
) ([]etcdclient.Member, error) {
	if err := c.record(etcdMethodMemberList, address, tlsConfig); err != nil {
		return nil, err
	}

	c.mu.Lock()
	memberList := c.memberList
	c.mu.Unlock()
	if memberList == nil {
		return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
	}
	return memberList(address)
}

func (c *fakeEtcdClient) MemberStatus(_ context.Context, clientURL string, tlsConfig *tls.Config) error {
	if err := c.record(etcdMethodMemberStatus, clientURL, tlsConfig); err != nil {
		return err
	}

	c.mu.Lock()
	memberStatus := c.memberStatus
	c.mu.Unlock()
	if memberStatus == nil {
		return errors.New("the fake member does not answer")
	}
	return memberStatus(clientURL)
}

func (c *fakeEtcdClient) MemberRemove(_ context.Context, address string, tlsConfig *tls.Config, id uint64) error {
	if err := c.record(etcdMethodMemberRemove, address, tlsConfig); err != nil {
		return err
	}

	c.mu.Lock()
	memberRemove := c.memberRemove
	c.mu.Unlock()
	if memberRemove == nil {
		return fmt.Errorf("unable to remove the etcd member %x: the fake cluster does not answer", id)
	}
	return memberRemove(address, id)
}

func (c *fakeEtcdClient) Leader(_ context.Context, clientURL string, tlsConfig *tls.Config) (uint64, error) {
	if err := c.record(etcdMethodLeader, clientURL, tlsConfig); err != nil {
		return 0, err
	}

	c.mu.Lock()
	leader := c.leader
	c.mu.Unlock()
	if leader == nil {
		return 0, errors.New("unable to get the status of the etcd member: the fake member does not answer")
	}
	return leader(clientURL)
}

func (c *fakeEtcdClient) MoveLeader(
	_ context.Context,
	clientURL string,
	tlsConfig *tls.Config,
	transfereeID uint64,
) error {
	if err := c.record(etcdMethodMoveLeader, clientURL, tlsConfig); err != nil {
		return err
	}

	c.mu.Lock()
	moveLeader := c.moveLeader
	c.mu.Unlock()
	if moveLeader == nil {
		return fmt.Errorf("unable to move the leadership to the etcd member %x: the fake member does not answer",
			transfereeID)
	}
	return moveLeader(clientURL, transfereeID)
}

// AnswerHealth decides which addresses are healthy from now on.
func (c *fakeEtcdClient) AnswerHealth(health func(address string) (bool, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.health = health
}

// AnswerMemberList decides what the cluster behind an address lists as its members from now on.
func (c *fakeEtcdClient) AnswerMemberList(memberList func(address string) ([]etcdclient.Member, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.memberList = memberList
}

// AnswerMemberStatus decides which client URLs of members answer from now on.
func (c *fakeEtcdClient) AnswerMemberStatus(memberStatus func(clientURL string) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.memberStatus = memberStatus
}

// AnswerMemberRemove decides what the cluster behind an address does when it is asked to remove a member, from now
// on.
func (c *fakeEtcdClient) AnswerMemberRemove(memberRemove func(address string, id uint64) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.memberRemove = memberRemove
}

// AnswerLeader decides which member the member at a client URL takes to be the leader, from now on.
func (c *fakeEtcdClient) AnswerLeader(leader func(clientURL string) (uint64, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.leader = leader
}

// AnswerMoveLeader decides what the member at a client URL does when it is asked to hand the leadership to another
// member, from now on.
func (c *fakeEtcdClient) AnswerMoveLeader(moveLeader func(clientURL string, transfereeID uint64) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moveLeader = moveLeader
}

// CallsTo returns the requests of one kind that were made to an address or a URL, in order.
func (c *fakeEtcdClient) CallsTo(method, target string) []etcdCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	var calls []etcdCall
	for _, call := range c.calls {
		if call.Method == method && call.Target == target {
			calls = append(calls, call)
		}
	}
	return calls
}

// RefusedCalls returns how many requests of a kind to a target failed because the operator refused the certificate
// that the server presented.
func (c *fakeEtcdClient) RefusedCalls(method, target string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	refused := 0
	for _, call := range c.calls {
		if call.Method == method && call.Target == target && call.Refused != nil {
			refused++
		}
	}
	return refused
}

// resetFakes makes the fakes answer as they do when the suite starts. It keeps what they recorded, because objects of
// earlier tests stay in the API server and their addresses do not repeat.
func resetFakes() {
	writes.Reset()
	machines.Answer(nil)
	machines.Hang(nil)
	etcdCluster.AnswerHealth(nil)
	etcdCluster.AnswerMemberList(nil)
	etcdCluster.AnswerMemberStatus(nil)
	etcdCluster.AnswerMemberRemove(nil)
	etcdCluster.AnswerLeader(nil)
	etcdCluster.AnswerMoveLeader(nil)
	etcdCluster.StopPresenting()
}

// StopPresenting makes no server present a certificate from now on.
func (c *fakeEtcdClient) StopPresenting() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.presented = map[string]tls.Certificate{}
}

// fakeWriteFailures makes the operator's writes to the API server fail, for the kinds and namespaces that a test
// names. It stands for everything that can keep the operator from creating or updating an object: an API server
// that is overloaded, a quota, an admission webhook that refuses. Writes of the status are not affected.
type fakeWriteFailures struct {
	mu       sync.Mutex
	failing  map[string]bool
	attempts map[string]int
	// beforeDelete is told about every object that the operator deletes, before the object is deleted.
	beforeDelete func(client.Object)
}

func newFakeWriteFailures() *fakeWriteFailures {
	return &fakeWriteFailures{failing: map[string]bool{}, attempts: map[string]int{}}
}

func writeKey(namespace, kind string) string {
	return namespace + "/" + kind
}

// Fail makes every creation and update of objects of a kind in a namespace fail, until Reset is called. The kind is
// the name of the Go type, such as "Service".
func (w *fakeWriteFailures) Fail(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failing[writeKey(namespace, kind)] = true
}

// Attempts returns how many writes of a kind in a namespace have failed.
func (w *fakeWriteFailures) Attempts(namespace, kind string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.attempts[writeKey(namespace, kind)]
}

// Reset lets every write through again, and stops telling anyone about deletions.
func (w *fakeWriteFailures) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failing = map[string]bool{}
	w.beforeDelete = nil
}

// BeforeDelete tells a function about every object that the operator deletes from now on, before the object is
// deleted. The function sees the object as the operator passes it, which names the object but may hold no more.
func (w *fakeWriteFailures) BeforeDelete(beforeDelete func(client.Object)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.beforeDelete = beforeDelete
}

func (w *fakeWriteFailures) check(obj client.Object) error {
	kind := reflect.TypeOf(obj).Elem().Name()
	key := writeKey(obj.GetNamespace(), kind)

	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failing[key] {
		return nil
	}
	w.attempts[key]++
	return apierrors.NewInternalError(fmt.Errorf("the test makes writes of %s objects fail", kind))
}

// Funcs returns what the client of the operator calls instead of writing.
func (w *fakeWriteFailures) Funcs() interceptor.Funcs {
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := w.check(obj); err != nil {
				return err
			}
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := w.check(obj); err != nil {
				return err
			}
			return c.Update(ctx, obj, opts...)
		},
		Patch: func(
			ctx context.Context,
			c client.WithWatch,
			obj client.Object,
			patch client.Patch,
			opts ...client.PatchOption,
		) error {
			if err := w.check(obj); err != nil {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			w.mu.Lock()
			beforeDelete := w.beforeDelete
			w.mu.Unlock()
			if beforeDelete != nil {
				beforeDelete(obj)
			}
			return c.Delete(ctx, obj, opts...)
		},
	}
}
