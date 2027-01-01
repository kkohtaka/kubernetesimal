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

package harness

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// FakeKubeVirt plays the part of KubeVirt in envtest. It reports every VirtualMachineInstance as running, as soon as
// it sees it, unless the namespace of the object is held. Like KubeVirt with the bridge binding, it reports the
// address of the machine's Pod in the Pod network as the address of the machine's interface. Every machine gets an
// address of its own, which is never the cluster address of a Service, unless a test makes it reuse one.
type FakeKubeVirt struct {
	client client.Client

	mu        sync.Mutex
	held      map[string]bool
	addresses int
	// reused holds the addresses that the next machine of a name gets instead of a new one, by namespace and name.
	reused map[types.NamespacedName]string
	// avoided holds the addresses that no new machine gets, because machines that were loaded have them.
	avoided map[string]bool
}

// podNetwork is the range that the fake KubeVirt takes the addresses of the machines from. The API server of envtest
// gives Services cluster addresses from serviceNetwork, so the two never meet.
const podNetwork = "10.244"

// serviceNetwork is the range of the cluster addresses of Services in envtest.
const serviceNetwork = "10.0.0.0/16"

// nextAddress returns an address in the Pod network that no machine has had before.
func (k *FakeKubeVirt) nextAddress() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	for {
		k.addresses++
		address := fmt.Sprintf("%s.%d.%d", podNetwork, k.addresses/250, k.addresses%250+1)
		if !k.avoided[address] {
			return address
		}
	}
}

// AddressOf returns the address that the fake KubeVirt reported for a machine, or nothing before it did.
func AddressOf(vmi *kubevirtv1.VirtualMachineInstance) string {
	for _, iface := range vmi.Status.Interfaces {
		if iface.IP != "" {
			return iface.IP
		}
	}
	return ""
}

func newFakeKubeVirt() *FakeKubeVirt {
	return &FakeKubeVirt{held: map[string]bool{}, reused: map[types.NamespacedName]string{}}
}

// ReuseAddress makes the next machine of a name in a namespace that starts get an address that a machine had before,
// as a new virtual machine can happen to get the address of the one it replaces.
func (k *FakeKubeVirt) ReuseAddress(namespace, name, address string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reused[types.NamespacedName{Namespace: namespace, Name: name}] = address
}

// addressFor returns the address that the machine of a name gets when it starts.
func (k *FakeKubeVirt) addressFor(key types.NamespacedName) string {
	k.mu.Lock()
	address, ok := k.reused[key]
	delete(k.reused, key)
	k.mu.Unlock()
	if ok {
		return address
	}
	return k.nextAddress()
}

// SetClient makes the fake KubeVirt use a client of the manager that runs it, from now on.
func (k *FakeKubeVirt) SetClient(c client.Client) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.client = c
}

func (k *FakeKubeVirt) getClient() client.Client {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.client
}

// Hold keeps the virtual machines of a namespace from starting, until Release is called.
func (k *FakeKubeVirt) Hold(namespace string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held[namespace] = true
}

// Release starts the virtual machines of a namespace that Hold kept from starting.
func (k *FakeKubeVirt) Release(ctx context.Context, namespace string) error {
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

func (k *FakeKubeVirt) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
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
	// A machine starts once. One that runs, or that has stopped in the phase Failed or Succeeded, stays as it is, as
	// KubeVirt never starts a VirtualMachineInstance again.
	if !vmi.DeletionTimestamp.IsZero() || vmi.Status.Phase != "" {
		return ctrl.Result{}, nil
	}

	address := k.addressFor(req.NamespacedName)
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

func (k *FakeKubeVirt) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("fake-kubevirt").
		For(&kubevirtv1.VirtualMachineInstance{}).
		Complete(k)
}

// CommandCall is one command that the operator ran on a machine. User is the user that the operator logged in as.
// Stdin is what the operator gave the command on its standard input, which is nil when it gave nothing. At is when
// the operator ran it.
type CommandCall struct {
	User       string
	PrivateKey []byte
	HostKey    []byte
	Address    string
	Port       int
	Command    string
	Stdin      []byte
	At         time.Time
}

// FakeCommandRunner stands in for SSH. It records every command, and answers it with what the test decides. Until a
// test decides otherwise, every command succeeds, and a command whose standard output the operator reads, which is
// the check of the image of a worker node, prints what it prints on an image that meets the contract of a node image
// for ControlPlaneVersion.
type FakeCommandRunner struct {
	mu     sync.Mutex
	calls  []CommandCall
	answer func(CommandCall) error
	// output answers the commands instead of answer when it is set, with the standard output of each.
	output func(CommandCall) (string, error)
	hang   func(CommandCall) bool
}

var _ etcdnode.CommandRunner = (*FakeCommandRunner)(nil)

func newFakeCommandRunner() *FakeCommandRunner {
	return &FakeCommandRunner{}
}

func (r *FakeCommandRunner) Run(
	ctx context.Context,
	user string,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
	stdin io.Reader,
) error {
	_, err := r.run(ctx, false, user, privateKey, hostKey, address, port, command, stdin)
	return err
}

// Output runs a command as Run does, and returns what it printed on its standard output.
func (r *FakeCommandRunner) Output(
	ctx context.Context,
	user string,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
	stdin io.Reader,
) (string, error) {
	return r.run(ctx, true, user, privateKey, hostKey, address, port, command, stdin)
}

// run records a command and answers it. wantOutput says whether the operator reads its standard output.
func (r *FakeCommandRunner) run(
	ctx context.Context,
	wantOutput bool,
	user string,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
	stdin io.Reader,
) (string, error) {
	var input []byte
	if stdin != nil {
		var err error
		if input, err = io.ReadAll(stdin); err != nil {
			return "", fmt.Errorf("unable to read the standard input of a command: %w", err)
		}
	}
	call := CommandCall{
		User:       user,
		PrivateKey: append([]byte(nil), privateKey...),
		HostKey:    append([]byte(nil), hostKey...),
		Address:    address,
		Port:       port,
		Command:    command,
		Stdin:      input,
		At:         time.Now(),
	}

	r.mu.Lock()
	r.calls = append(r.calls, call)
	answer, output, hang := r.answer, r.output, r.hang
	r.mu.Unlock()

	if hang != nil && hang(call) {
		// Like a machine that accepted the connection and never finishes the command, it gives up only when the
		// operator does.
		<-ctx.Done()
		return "", fmt.Errorf("unable to complete a command: %w", ctx.Err())
	}
	if output != nil {
		return output(call)
	}
	if answer != nil {
		if err := answer(call); err != nil {
			return "", err
		}
	}
	if !wantOutput {
		return "", nil
	}
	// A command that succeeds prints what it prints on a good image.
	return fakeimage.Good(ControlPlaneVersion).Output(ctx, call.Stdin)
}

// Answer decides what the commands return from now on. A nil function makes every command succeed. A command that
// succeeds prints what it would print on an image that meets the contract of a node image for ControlPlaneVersion.
func (r *FakeCommandRunner) Answer(answer func(CommandCall) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer, r.output = answer, nil
}

// AnswerOutput decides what the commands return from now on, and what they print on their standard output.
func (r *FakeCommandRunner) AnswerOutput(output func(CommandCall) (string, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer, r.output = nil, output
}

// Hang makes the commands that hang accepts never finish, from now on. A nil function lets every command finish.
func (r *FakeCommandRunner) Hang(hang func(CommandCall) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hang = hang
}

// CallsTo returns the commands that were run on the machine at an address, in order.
func (r *FakeCommandRunner) CallsTo(address string) []CommandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var calls []CommandCall
	for _, call := range r.calls {
		if call.Address == address {
			calls = append(calls, call)
		}
	}
	return calls
}

// EtcdCall is one request that the operator made to etcd. Target is the address or the URL that it was made to.
// Refused is the error with which the operator refused the certificate that the server at the target presented, or
// nil when no certificate was presented or the operator accepted it. At is when the request was made, and Deadline is
// the deadline of its context, which is zero when the context has none.
type EtcdCall struct {
	Method    string
	Target    string
	TLSConfig *tls.Config
	Refused   error
	At        time.Time
	Deadline  time.Time
}

const (
	EtcdMethodHealth       = "Health"
	EtcdMethodMemberList   = "MemberList"
	EtcdMethodMemberStatus = "MemberStatus"
	EtcdMethodMemberRemove = "MemberRemove"
	EtcdMethodLeader       = "Leader"
	EtcdMethodMoveLeader   = "MoveLeader"
	EtcdMethodAddLearner   = "MemberAddAsLearner"
	EtcdMethodPromote      = "MemberPromote"
	EtcdMethodLearner      = "Learner"
	EtcdMethodMemberUpdate = "MemberUpdate"
	// EtcdMethodClusterVersion is the request for /version, from whose answer the operator reads the cluster version
	// of etcd.
	EtcdMethodClusterVersion = "ClusterVersion"
	// EtcdMethodServingCertificate is the TLS handshake in which the operator reads the certificate that a member
	// presents.
	EtcdMethodServingCertificate = "ServingCertificate"
	// EtcdMethodValues is the request for a page of the keys and the values of etcd.
	EtcdMethodValues = "Values"
)

// FakeEtcdClient stands in for etcd. It records every request, and answers it with what the test decides. Until a
// test decides otherwise, nothing answers: no address is healthy, and no cluster lists its members.
//
// A test can make the server at a target present a certificate. Every request to that target then starts with a real
// TLS handshake, made with the TLS configuration that the operator passed and a server that presents the certificate.
// When the handshake fails, the request fails with its error, as it would with a real etcd, and the test's answer is
// not asked.
type FakeEtcdClient struct {
	Mu             sync.Mutex
	Calls          []EtcdCall
	presented      map[string]tls.Certificate
	health         func(address string) (bool, error)
	memberList     func(address string) ([]etcdclient.Member, error)
	memberStatus   func(clientURL string) error
	database       func(clientURL string) etcdclient.Status
	memberRemove   func(address string, id uint64) error
	leader         func(clientURL string) (uint64, error)
	moveLeader     func(clientURL string, transfereeID uint64) error
	addLearner     func(address string, peerURLs []string) ([]etcdclient.Member, error)
	promote        func(address string, id uint64) error
	learner        func(clientURL string) (bool, error)
	memberUpdate   func(address string, id uint64, peerURLs []string) error
	clusterVersion func(address string) (string, error)
	// failHealth holds, by address, how many of the next health checks of that address fail.
	failHealth map[string]int
	// values holds, by address, the keys and the values that Values serves.
	values map[string]map[string][]byte
	// failValues decides whether a request for a page fails, and with which error.
	failValues func(address, from string, tlsConfig *tls.Config) error
}

var _ etcdclient.Interface = (*FakeEtcdClient)(nil)

func newFakeEtcdClient() *FakeEtcdClient {
	return &FakeEtcdClient{
		presented:  map[string]tls.Certificate{},
		failHealth: map[string]int{},
		values:     map[string]map[string][]byte{},
	}
}

// record records a request, after making the TLS handshake with the server at its target when the server presents a
// certificate. It returns the error of a handshake that failed.
func (c *FakeEtcdClient) record(ctx context.Context, method, target string, tlsConfig *tls.Config) error {
	at := time.Now()
	deadline, _ := ctx.Deadline()
	c.Mu.Lock()
	certificate, presents := c.presented[target]
	c.Mu.Unlock()

	var refused error
	if presents {
		refused = Handshake(tlsConfig, certificate)
	}

	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.Calls = append(c.Calls, EtcdCall{
		Method:    method,
		Target:    target,
		TLSConfig: tlsConfig,
		Refused:   refused,
		At:        at,
		Deadline:  deadline,
	})
	return refused
}

// Handshake makes a TLS handshake between a client with a configuration and a server that presents a certificate,
// over a connection on the loopback interface. It returns the error of the client.
func Handshake(clientConfig *tls.Config, certificate tls.Certificate) error {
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
func (c *FakeEtcdClient) Present(target string, certificate tls.Certificate) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.presented[target] = certificate
}

func (c *FakeEtcdClient) Health(ctx context.Context, address string, tlsConfig *tls.Config) (bool, string, error) {
	if err := c.record(ctx, EtcdMethodHealth, address, tlsConfig); err != nil {
		return false, "", err
	}

	c.Mu.Lock()
	health := c.health
	failing := c.failHealth[address] > 0
	if failing {
		c.failHealth[address]--
	}
	c.Mu.Unlock()
	if failing {
		return false, fakeRefused, nil
	}
	if health == nil {
		return false, fakeNotHealthy, nil
	}
	healthy, err := health(address)
	if err != nil || healthy {
		return healthy, "", err
	}
	return false, fakeNotHealthy, nil
}

// fakeNotHealthy is why the fake says that a member or a cluster is not healthy.
const fakeNotHealthy = "the fake etcd answers that it is not healthy"

// fakeRefused is why the fake says that a health check failed that FailHealth makes fail.
const fakeRefused = "the connection to the member was refused"

// FailHealth makes the next health checks of an address fail a number of times, as a refused connection does,
// whatever AnswerHealth decides, and the ones after them be answered as AnswerHealth decides.
func (c *FakeEtcdClient) FailHealth(address string, times int) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.failHealth[address] = times
}

// HealthFailuresLeft returns how many of the next health checks of an address FailHealth still makes fail.
func (c *FakeEtcdClient) HealthFailuresLeft(address string) int {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return c.failHealth[address]
}

func (c *FakeEtcdClient) MemberList(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
) ([]etcdclient.Member, error) {
	if err := c.record(ctx, EtcdMethodMemberList, address, tlsConfig); err != nil {
		return nil, err
	}

	c.Mu.Lock()
	memberList := c.memberList
	c.Mu.Unlock()
	if memberList == nil {
		return nil, errors.New("unable to list etcd members: the fake cluster does not answer")
	}
	return memberList(address)
}

// MemberStatus answers with what AnswerDatabase decides when the member at the client URL answers, as
// AnswerMemberStatus decides, and with the zero value of etcdclient.Status while AnswerDatabase decides nothing.
func (c *FakeEtcdClient) MemberStatus(
	ctx context.Context,
	clientURL string,
	tlsConfig *tls.Config,
) (etcdclient.Status, error) {
	if err := c.record(ctx, EtcdMethodMemberStatus, clientURL, tlsConfig); err != nil {
		return etcdclient.Status{}, err
	}

	c.Mu.Lock()
	memberStatus, database := c.memberStatus, c.database
	c.Mu.Unlock()
	if memberStatus == nil {
		return etcdclient.Status{}, errors.New("the fake member does not answer")
	}
	if err := memberStatus(clientURL); err != nil {
		return etcdclient.Status{}, err
	}
	if database == nil {
		return etcdclient.Status{}, nil
	}
	return database(clientURL), nil
}

func (c *FakeEtcdClient) MemberRemove(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error {
	if err := c.record(ctx, EtcdMethodMemberRemove, address, tlsConfig); err != nil {
		return err
	}

	c.Mu.Lock()
	memberRemove := c.memberRemove
	c.Mu.Unlock()
	if memberRemove == nil {
		return fmt.Errorf("unable to remove the etcd member %x: the fake cluster does not answer", id)
	}
	return memberRemove(address, id)
}

func (c *FakeEtcdClient) Leader(ctx context.Context, clientURL string, tlsConfig *tls.Config) (uint64, error) {
	if err := c.record(ctx, EtcdMethodLeader, clientURL, tlsConfig); err != nil {
		return 0, err
	}

	c.Mu.Lock()
	leader := c.leader
	c.Mu.Unlock()
	if leader == nil {
		return 0, errors.New("unable to get the status of the etcd member: the fake member does not answer")
	}
	return leader(clientURL)
}

func (c *FakeEtcdClient) MoveLeader(
	ctx context.Context,
	clientURL string,
	tlsConfig *tls.Config,
	transfereeID uint64,
) error {
	if err := c.record(ctx, EtcdMethodMoveLeader, clientURL, tlsConfig); err != nil {
		return err
	}

	c.Mu.Lock()
	moveLeader := c.moveLeader
	c.Mu.Unlock()
	if moveLeader == nil {
		return fmt.Errorf("unable to move the leadership to the etcd member %x: the fake member does not answer",
			transfereeID)
	}
	return moveLeader(clientURL, transfereeID)
}

func (c *FakeEtcdClient) MemberAddAsLearner(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	peerURLs []string,
) ([]etcdclient.Member, error) {
	if err := c.record(ctx, EtcdMethodAddLearner, address, tlsConfig); err != nil {
		return nil, err
	}

	c.Mu.Lock()
	addLearner := c.addLearner
	c.Mu.Unlock()
	if addLearner == nil {
		return nil, errors.New("unable to add an etcd learner: the fake cluster does not answer")
	}
	return addLearner(address, append([]string(nil), peerURLs...))
}

func (c *FakeEtcdClient) MemberPromote(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error {
	if err := c.record(ctx, EtcdMethodPromote, address, tlsConfig); err != nil {
		return err
	}

	c.Mu.Lock()
	promote := c.promote
	c.Mu.Unlock()
	if promote == nil {
		return fmt.Errorf("unable to promote the etcd member %x: the fake cluster does not answer", id)
	}
	return promote(address, id)
}

// Learner answers that the member is a voting member until a test decides otherwise, so that a member whose health
// check succeeds is ready, as it was before members joined as learners.
func (c *FakeEtcdClient) Learner(ctx context.Context, clientURL string, tlsConfig *tls.Config) (bool, error) {
	if err := c.record(ctx, EtcdMethodLearner, clientURL, tlsConfig); err != nil {
		return false, err
	}

	c.Mu.Lock()
	learner := c.learner
	c.Mu.Unlock()
	if learner == nil {
		return false, nil
	}
	return learner(clientURL)
}

// MemberUpdate changes the peer URLs of a member, through the cluster behind an address or through the member at a
// client address. Nothing answers until a test decides otherwise.
func (c *FakeEtcdClient) MemberUpdate(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	id uint64,
	peerURLs []string,
) error {
	if err := c.record(ctx, EtcdMethodMemberUpdate, address, tlsConfig); err != nil {
		return err
	}

	c.Mu.Lock()
	memberUpdate := c.memberUpdate
	c.Mu.Unlock()
	if memberUpdate == nil {
		return fmt.Errorf("unable to update the etcd member %x: the fake cluster does not answer", id)
	}
	return memberUpdate(address, id, append([]string(nil), peerURLs...))
}

// ClusterVersion returns the cluster version that etcd behind an address reports, as etcdcluster in the answer to
// /version. Nothing answers until a test decides otherwise.
func (c *FakeEtcdClient) ClusterVersion(ctx context.Context, address string, tlsConfig *tls.Config) (string, error) {
	if err := c.record(ctx, EtcdMethodClusterVersion, address, tlsConfig); err != nil {
		return "", err
	}

	c.Mu.Lock()
	clusterVersion := c.clusterVersion
	c.Mu.Unlock()
	if clusterVersion == nil {
		return "", errors.New("unable to get the version of etcd: the fake cluster does not answer")
	}
	return clusterVersion(address)
}

// AnswerClusterVersion decides which cluster version etcd behind an address reports, from now on.
func (c *FakeEtcdClient) AnswerClusterVersion(clusterVersion func(address string) (string, error)) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.clusterVersion = clusterVersion
}

// ServingCertificate returns the certificate that the server at an address presents, once the operator has accepted
// it in a TLS handshake. A server that presents none does not answer.
func (c *FakeEtcdClient) ServingCertificate(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
) (*x509.Certificate, error) {
	if err := c.record(ctx, EtcdMethodServingCertificate, address, tlsConfig); err != nil {
		return nil, err
	}
	c.Mu.Lock()
	certificate, presents := c.presented[address]
	c.Mu.Unlock()
	if !presents {
		return nil, fmt.Errorf("unable to connect to %s: the fake server presents no certificate", address)
	}
	return x509.ParseCertificate(certificate.Certificate[0])
}

// AnswerMemberUpdate decides what the cluster or the member behind an address does when it is asked to change the
// peer URLs of a member, from now on.
func (c *FakeEtcdClient) AnswerMemberUpdate(memberUpdate func(address string, id uint64, peerURLs []string) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.memberUpdate = memberUpdate
}

// AnswerMemberAddAsLearner decides what the cluster behind an address does when it is asked to add a learner, from
// now on.
func (c *FakeEtcdClient) AnswerMemberAddAsLearner(
	addLearner func(address string, peerURLs []string) ([]etcdclient.Member, error),
) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.addLearner = addLearner
}

// AnswerMemberPromote decides what the cluster behind an address does when it is asked to promote a learner, from now
// on.
func (c *FakeEtcdClient) AnswerMemberPromote(promote func(address string, id uint64) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.promote = promote
}

// AnswerLearner decides which members say that they are learners, by their client URLs, from now on. A nil function
// makes every member say that it is a voting member.
func (c *FakeEtcdClient) AnswerLearner(learner func(clientURL string) (bool, error)) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.learner = learner
}

// Methods returns the kinds of the requests that were made, in order, with the target of each, as "method target".
func (c *FakeEtcdClient) Methods() []string {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	var methods []string
	for _, call := range c.Calls {
		methods = append(methods, call.Method+" "+call.Target)
	}
	return methods
}

// AnswerHealth decides which addresses are healthy from now on.
func (c *FakeEtcdClient) AnswerHealth(health func(address string) (bool, error)) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.health = health
}

// AnswerMemberList decides what the cluster behind an address lists as its members from now on.
func (c *FakeEtcdClient) AnswerMemberList(memberList func(address string) ([]etcdclient.Member, error)) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.memberList = memberList
}

// AnswerMemberStatus decides which client URLs of members answer from now on.
func (c *FakeEtcdClient) AnswerMemberStatus(memberStatus func(clientURL string) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.memberStatus = memberStatus
}

// AnswerDatabase decides what the member at a client URL answers about its database and the space alarms from now on,
// when it answers a status request at all.
func (c *FakeEtcdClient) AnswerDatabase(database func(clientURL string) etcdclient.Status) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.database = database
}

// AnswerMemberRemove decides what the cluster behind an address does when it is asked to remove a member, from now
// on.
func (c *FakeEtcdClient) AnswerMemberRemove(memberRemove func(address string, id uint64) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.memberRemove = memberRemove
}

// AnswerLeader decides which member the member at a client URL takes to be the leader, from now on.
func (c *FakeEtcdClient) AnswerLeader(leader func(clientURL string) (uint64, error)) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.leader = leader
}

// AnswerMoveLeader decides what the member at a client URL does when it is asked to hand the leadership to another
// member, from now on.
func (c *FakeEtcdClient) AnswerMoveLeader(moveLeader func(clientURL string, transfereeID uint64) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.moveLeader = moveLeader
}

// CallsTo returns the requests of one kind that were made to an address or a URL, in order.
func (c *FakeEtcdClient) CallsTo(method, target string) []EtcdCall {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	var calls []EtcdCall
	for _, call := range c.Calls {
		if call.Method == method && call.Target == target {
			calls = append(calls, call)
		}
	}
	return calls
}

// RefusedCalls returns how many requests of a kind to a target failed because the operator refused the certificate
// that the server presented.
func (c *FakeEtcdClient) RefusedCalls(method, target string) int {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	refused := 0
	for _, call := range c.Calls {
		if call.Method == method && call.Target == target && call.Refused != nil {
			refused++
		}
	}
	return refused
}

// ResetFakes makes the fakes answer as they do when the suite starts. It keeps what they recorded, because objects of
// earlier tests stay in the API server and their addresses do not repeat.
func ResetFakes() {
	Writes.Reset()
	Machines.Answer(nil)
	Machines.Hang(nil)
	EtcdCluster.AnswerHealth(nil)
	EtcdCluster.AnswerMemberList(nil)
	EtcdCluster.AnswerMemberStatus(nil)
	EtcdCluster.AnswerDatabase(nil)
	EtcdCluster.AnswerMemberRemove(nil)
	EtcdCluster.AnswerLeader(nil)
	EtcdCluster.AnswerMoveLeader(nil)
	EtcdCluster.AnswerMemberAddAsLearner(nil)
	EtcdCluster.AnswerMemberPromote(nil)
	EtcdCluster.AnswerLearner(nil)
	EtcdCluster.AnswerMemberUpdate(nil)
	EtcdCluster.AnswerClusterVersion(nil)
	EtcdCluster.ClearValues()
	EtcdCluster.FailValues(nil)
	EtcdCluster.StopPresenting()
	EtcdCluster.stopFailingHealth()
	APIServers.reset()
	GarbageCollector.reset()
	Clock.reset()
	WorkloadClusters.reset()
	ManagementAddresses.Set()
}

// stopFailingHealth makes no health check fail that FailHealth made fail.
func (c *FakeEtcdClient) stopFailingHealth() {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.failHealth = map[string]int{}
}

// StopPresenting makes no server present a certificate from now on.
func (c *FakeEtcdClient) StopPresenting() {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.presented = map[string]tls.Certificate{}
}

// FakeWriteFailures makes the operator's writes to the API server fail, for the kinds and namespaces that a test
// names. It stands for everything that can keep the operator from creating or updating an object: an API server
// that is overloaded, a quota, an admission webhook that refuses. Writes of the status fail only when a test asks for
// that with FailStatus, apart from writes of the objects themselves.
type FakeWriteFailures struct {
	mu       sync.Mutex
	failing  map[string]bool
	attempts map[string]int
	// failingNames holds, for a kind in a namespace, which names of objects fail to be written.
	failingNames map[string]func(name string) bool
	// failingStatus and statusAttempts are as failing and attempts, for writes of the status.
	failingStatus  map[string]bool
	statusAttempts map[string]int
	// failingDeletes and deleteAttempts are as failing and attempts, for deletes.
	failingDeletes map[string]bool
	deleteAttempts map[string]int
	// beforeDelete is told about every object that the operator deletes, before the object is deleted.
	beforeDelete func(client.Object)
	// afterCreate is told about every object that the operator creates, once it is created.
	afterCreate func(client.Object)
	// holds are the writes of the status that tests hold back, until they are released.
	holds []*StatusWriteHold
	// failures are the writes of the status that tests make fail once.
	failures []*statusFailure
	// answers holds, for a kind in a namespace, what answers the writes of its objects (Answer).
	answers map[string]func(Write) error
}

// statusFailure is one write of the status that fails.
type statusFailure struct {
	namespace string
	kind      string
	name      func(string) bool
	match     func([]metav1.Condition) bool
	failed    chan struct{}
}

// FailStatusOnce makes the next write of the status of an object of a kind in a namespace fail, once, when name accepts
// the name of the object and match accepts the conditions that the write sets. The channel that it returns is closed
// when the write has failed.
func (w *FakeWriteFailures) FailStatusOnce(
	namespace, kind string,
	name func(string) bool,
	match func([]metav1.Condition) bool,
) <-chan struct{} {
	failure := &statusFailure{namespace: namespace, kind: kind, name: name, match: match, failed: make(chan struct{})}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures = append(w.failures, failure)
	return failure.failed
}

// takeFailure says whether a write of the given conditions to the named object fails, and takes the failure that makes
// it fail off the list.
func (w *FakeWriteFailures) takeFailure(namespace, kind, name string, conditions []metav1.Condition) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, failure := range w.failures {
		if failure.namespace == namespace && failure.kind == kind && failure.name(name) && failure.match(conditions) {
			w.failures = append(w.failures[:i:i], w.failures[i+1:]...)
			close(failure.failed)
			return true
		}
	}
	return false
}

func newFakeWriteFailures() *FakeWriteFailures {
	return &FakeWriteFailures{
		failing:        map[string]bool{},
		attempts:       map[string]int{},
		failingNames:   map[string]func(string) bool{},
		failingStatus:  map[string]bool{},
		failingDeletes: map[string]bool{},
		deleteAttempts: map[string]int{},
		statusAttempts: map[string]int{},
		answers:        map[string]func(Write) error{},
	}
}

func writeKey(namespace, kind string) string {
	return namespace + "/" + kind
}

// Fail makes every creation, update, and server-side apply of objects of a kind in a namespace fail, until Reset is called. The kind is
// the name of the Go type, such as "Service".
func (w *FakeWriteFailures) Fail(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failing[writeKey(namespace, kind)] = true
}

// StopFailing lets the creations, updates, and server-side applies of objects of a kind in a namespace through again,
// which Fail made fail, and leaves every other failure, hold, and answer as it is. A test uses it where Reset would
// also stop the fakes that play the members of etcd from being told about deletions.
func (w *FakeWriteFailures) StopFailing(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.failing, writeKey(namespace, kind))
}

// FailNamed makes every creation, update, and patch of objects of a kind in a namespace whose names match fail, until
// Reset is called. The kind is the name of the Go type, such as "Secret". A test uses it to hold the operator back
// before an object whose name it does not know in advance.
func (w *FakeWriteFailures) FailNamed(namespace, kind string, match func(name string) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failingNames[writeKey(namespace, kind)] = match
}

// Attempts returns how many writes of a kind in a namespace have failed.
func (w *FakeWriteFailures) Attempts(namespace, kind string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.attempts[writeKey(namespace, kind)]
}

// FailStatus makes every write of the status of objects of a kind in a namespace fail, until Reset is called. The kind
// is the name of the Go type, such as "Etcd". Writes of the objects themselves are not affected.
func (w *FakeWriteFailures) FailStatus(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failingStatus[writeKey(namespace, kind)] = true
}

// StopFailingStatus lets the writes of the status of objects of a kind in a namespace through again, which FailStatus
// made fail, and leaves every other failure, hold, and answer as it is.
func (w *FakeWriteFailures) StopFailingStatus(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.failingStatus, writeKey(namespace, kind))
}

// StatusAttempts returns how many writes of the status of a kind in a namespace have failed.
func (w *FakeWriteFailures) StatusAttempts(namespace, kind string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.statusAttempts[writeKey(namespace, kind)]
}

// FailDelete makes every delete of objects of a kind in a namespace fail, until Reset is called. The kind is the
// name of the Go type, such as "NodePool". Other writes are not affected.
func (w *FakeWriteFailures) FailDelete(namespace, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failingDeletes[writeKey(namespace, kind)] = true
}

// DeleteAttempts returns how many deletes of a kind in a namespace have failed.
func (w *FakeWriteFailures) DeleteAttempts(namespace, kind string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.deleteAttempts[writeKey(namespace, kind)]
}

// checkDelete fails a delete as FailDelete says.
func (w *FakeWriteFailures) checkDelete(obj client.Object) error {
	key := writeKey(obj.GetNamespace(), kindOf(obj))
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failingDeletes[key] {
		return nil
	}
	w.deleteAttempts[key]++
	return apierrors.NewInternalError(fmt.Errorf("the test makes deletes of the %s %s fail", kindOf(obj), obj.GetName()))
}

// Reset lets every write through again, and stops telling anyone about deletions.
func (w *FakeWriteFailures) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failing = map[string]bool{}
	w.failingNames = map[string]func(string) bool{}
	w.failingStatus = map[string]bool{}
	w.failingDeletes = map[string]bool{}
	w.answers = map[string]func(Write) error{}
	w.beforeDelete = nil
	w.afterCreate = nil
	for _, hold := range w.holds {
		hold.Release()
	}
	w.holds = nil
	w.failures = nil
}

// BeforeDelete tells a function about every object that the operator deletes from now on, before the object is
// deleted. The function sees the object as the operator passes it, which names the object but may hold no more.
func (w *FakeWriteFailures) BeforeDelete(beforeDelete func(client.Object)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.beforeDelete = beforeDelete
}

// AfterCreate tells a function about every object that the operator creates from now on, once the API server has
// created it.
func (w *FakeWriteFailures) AfterCreate(afterCreate func(client.Object)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.afterCreate = afterCreate
}

// kindOf returns the kind of an object, the name of its Go type.
func kindOf(obj client.Object) string {
	return reflect.TypeOf(obj).Elem().Name()
}

func (w *FakeWriteFailures) check(obj client.Object) error {
	key := writeKey(obj.GetNamespace(), kindOf(obj))
	w.mu.Lock()
	match := w.failingNames[key]
	if match != nil && match(obj.GetName()) {
		w.attempts[key]++
		w.mu.Unlock()
		return apierrors.NewInternalError(fmt.Errorf("the test makes writes of the %s %s fail", kindOf(obj), obj.GetName()))
	}
	w.mu.Unlock()
	return w.checkKind(obj.GetNamespace(), kindOf(obj))
}

func (w *FakeWriteFailures) checkKind(namespace, kind string) error {
	key := writeKey(namespace, kind)

	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failing[key] {
		return nil
	}
	w.attempts[key]++
	return apierrors.NewInternalError(fmt.Errorf("the test makes writes of %s objects fail", kind))
}

func (w *FakeWriteFailures) checkStatus(subResource, namespace, kind string) error {
	if subResource != "status" {
		return nil
	}
	key := writeKey(namespace, kind)

	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failingStatus[key] {
		return nil
	}
	w.statusAttempts[key]++
	return apierrors.NewInternalError(fmt.Errorf("the test makes writes of the status of %s objects fail", kind))
}

// writeStatus writes a status through write, unless it fails as checkStatus says, or a test holds it back.
func (w *FakeWriteFailures) writeStatus(
	ctx context.Context,
	subResource, namespace, kind, name string,
	body func() ([]byte, error),
	written func() any,
	write func() error,
) error {
	if err := w.checkStatus(subResource, namespace, kind); err != nil {
		return err
	}
	if subResource != "status" {
		return write()
	}
	data, err := body()
	if err != nil {
		return err
	}
	conditions := writtenConditions(data)
	if w.takeFailure(namespace, kind, name, conditions) {
		return apierrors.NewInternalError(fmt.Errorf("the test makes this write of the status of a %s fail", kind))
	}
	hold := w.takeHold(namespace, kind, conditions)
	if hold == nil {
		return write()
	}
	return hold.hold(ctx, written, write)
}

// Funcs returns what the client of the operator calls instead of writing.
func (w *FakeWriteFailures) Funcs() interceptor.Funcs {
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := w.answer(WriteCreate, obj.GetNamespace(), kindOf(obj), obj.GetName(), createManager(opts),
				obj); err != nil {
				return err
			}
			if err := w.check(obj); err != nil {
				return err
			}
			if err := c.Create(ctx, obj, opts...); err != nil {
				return err
			}
			w.mu.Lock()
			afterCreate := w.afterCreate
			w.mu.Unlock()
			if afterCreate != nil {
				afterCreate(obj)
			}
			return nil
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := w.answer(WriteUpdate, obj.GetNamespace(), kindOf(obj), obj.GetName(), updateManager(opts),
				obj); err != nil {
				return err
			}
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
			if err := w.answer(WritePatch, obj.GetNamespace(), kindOf(obj), obj.GetName(), patchManager(opts),
				obj); err != nil {
				return err
			}
			if err := w.check(obj); err != nil {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
		Apply: func(
			ctx context.Context,
			c client.WithWatch,
			obj runtime.ApplyConfiguration,
			opts ...client.ApplyOption,
		) error {
			namespace, name, kind, err := applyTarget(obj)
			if err != nil {
				return err
			}
			if err := w.answer(WriteApply, namespace, kind, name, applyManager(opts), obj); err != nil {
				return err
			}
			if err := w.checkKind(namespace, kind); err != nil {
				return err
			}
			return c.Apply(ctx, obj, opts...)
		},
		SubResourceUpdate: func(
			ctx context.Context,
			c client.Client,
			subResource string,
			obj client.Object,
			opts ...client.SubResourceUpdateOption,
		) error {
			return w.writeStatus(ctx, subResource, obj.GetNamespace(), kindOf(obj), obj.GetName(),
				func() ([]byte, error) { return json.Marshal(obj) },
				func() any { return obj },
				func() error { return c.SubResource(subResource).Update(ctx, obj, opts...) })
		},
		SubResourcePatch: func(
			ctx context.Context,
			c client.Client,
			subResource string,
			obj client.Object,
			patch client.Patch,
			opts ...client.SubResourcePatchOption,
		) error {
			return w.writeStatus(ctx, subResource, obj.GetNamespace(), kindOf(obj), obj.GetName(),
				func() ([]byte, error) { return patch.Data(obj) },
				func() any { return obj },
				func() error { return c.SubResource(subResource).Patch(ctx, obj, patch, opts...) })
		},
		SubResourceApply: func(
			ctx context.Context,
			c client.Client,
			subResource string,
			obj runtime.ApplyConfiguration,
			opts ...client.SubResourceApplyOption,
		) error {
			namespace, name, kind, err := applyTarget(obj)
			if err != nil {
				return err
			}
			return w.writeStatus(ctx, subResource, namespace, kind, name,
				func() ([]byte, error) { return json.Marshal(obj) },
				func() any { return obj },
				func() error { return c.SubResource(subResource).Apply(ctx, obj, opts...) })
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			w.mu.Lock()
			beforeDelete := w.beforeDelete
			w.mu.Unlock()
			if beforeDelete != nil {
				beforeDelete(obj)
			}
			if err := w.answer(WriteDelete, obj.GetNamespace(), kindOf(obj), obj.GetName(), "", nil); err != nil {
				return err
			}
			if err := w.checkDelete(obj); err != nil {
				return err
			}
			return c.Delete(ctx, obj, opts...)
		},
	}
}
