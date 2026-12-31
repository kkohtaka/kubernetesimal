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

package etcdnode

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// The tests below claim ETCD-251 to ETCD-253 of docs/specs/etcd/spec.md: a ready member that fails one health check
// is asked a second time before it counts as not ready, and nothing else is.

// testSecondTryDelay is the wait before the second health check in these tests, in place of the second of main.go.
const testSecondTryDelay = 20 * time.Millisecond

// The two requests of a health check (the term "health check").
const (
	requestHealth = "health"
	requestStatus = "status"
)

// healthFailure is how one request of a health check fails: refused, not answered in time, or answered that the
// member has no leader.
type healthFailure struct {
	request string
	kind    string
}

const (
	failureRefused  = "refused"
	failureTimeout  = "timeout"
	failureNoLeader = "no leader"
)

func (f healthFailure) String() string { return f.kind + " " + f.request }

// healthAnswer returns what the etcd client returns for /health that fails in this way: the net/http prober reports
// a refusal and a timeout as a reason without an error, and an answer of etcd as the reason that etcdclient gives it.
func (f healthFailure) healthAnswer() string {
	switch f.kind {
	case failureRefused:
		return "the connection to the member was refused"
	case failureTimeout:
		return "the member did not answer in time"
	default:
		return "/health answered that the member has no leader"
	}
}

// statusError returns the error of a status request that fails in this way.
func (f healthFailure) statusError() error {
	switch f.kind {
	case failureRefused:
		return fmt.Errorf("unable to get the status of the etcd member at https://10.0.0.2:2379: rpc error: code = " +
			"Unavailable desc = connection error: desc = \"transport: Error while dialing: dial tcp " +
			"10.0.0.1:54321->10.0.0.2:2379: connect: connection refused\"")
	case failureTimeout:
		return fmt.Errorf("unable to get the status of the etcd member at https://10.0.0.2:2379: %w",
			context.DeadlineExceeded)
	default:
		return fmt.Errorf("unable to get the status of the etcd member at https://10.0.0.2:2379: %w",
			stderrors.New("etcdserver: no leader"))
	}
}

// probeRequest is one request that the prober made to the member.
type probeRequest struct {
	request string
	// check is the number of the health check that the request belongs to, from 0.
	check int
	at    time.Time
	// certificate is the client certificate that the request presents, in DER.
	certificate []byte
	// failedAt is when the request returned a failure, or zero.
	failedAt time.Time
}

// scriptedMember answers each health check of a member as the test says: the health check of the index i fails as
// failures[i] says, and every health check after the last entry is answered. A nil entry is answered as well.
type scriptedMember struct {
	etcdclient.Interface

	mu       sync.Mutex
	failures []*healthFailure
	// learner makes the member answer that it is a learner, whenever its status request is answered.
	learner bool
	// failAll makes every health check fail at /health, as a member that refuses connections.
	failAll bool
	// afterFailure is called when a request has failed, before the failure is returned.
	afterFailure func(check int)
	requests     []probeRequest
	checks       int
}

func presented(tlsConfig *tls.Config) []byte {
	if tlsConfig == nil || len(tlsConfig.Certificates) == 0 || len(tlsConfig.Certificates[0].Certificate) == 0 {
		return nil
	}
	return tlsConfig.Certificates[0].Certificate[0]
}

// failureOf returns how the health check of an index fails at a request, or nil.
func (m *scriptedMember) failureOf(check int, request string) *healthFailure {
	if m.failAll && request == requestHealth {
		return &healthFailure{request: requestHealth, kind: failureRefused}
	}
	if check < len(m.failures) && m.failures[check] != nil && m.failures[check].request == request {
		return m.failures[check]
	}
	return nil
}

// record records a request and returns how it fails, after calling afterFailure for a failure.
func (m *scriptedMember) record(request string, tlsConfig *tls.Config) *healthFailure {
	m.mu.Lock()
	if request == requestHealth {
		m.checks++
	}
	check := m.checks - 1
	failure := m.failureOf(check, request)
	m.requests = append(m.requests, probeRequest{
		request: request, check: check, at: time.Now(), certificate: presented(tlsConfig),
	})
	index := len(m.requests) - 1
	afterFailure := m.afterFailure
	m.mu.Unlock()

	if failure != nil {
		if afterFailure != nil {
			afterFailure(check)
		}
		m.mu.Lock()
		m.requests[index].failedAt = time.Now()
		m.mu.Unlock()
	}
	return failure
}

func (m *scriptedMember) Health(_ context.Context, _ string, tlsConfig *tls.Config) (bool, string, error) {
	if failure := m.record(requestHealth, tlsConfig); failure != nil {
		return false, failure.healthAnswer(), nil
	}
	return true, "", nil
}

func (m *scriptedMember) Learner(_ context.Context, _ string, tlsConfig *tls.Config) (bool, error) {
	if failure := m.record(requestStatus, tlsConfig); failure != nil {
		return false, failure.statusError()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.learner, nil
}

// healthChecks returns the requests of each health check, in order.
func (m *scriptedMember) healthChecks() [][]probeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	checks := make([][]probeRequest, m.checks)
	for _, r := range m.requests {
		checks[r.check] = append(checks[r.check], r)
	}
	return checks
}

// requestsOf returns the names of the requests of a health check, in order.
func requestsOf(check []probeRequest) []string {
	var names []string
	for _, r := range check {
		names = append(names, r.request)
	}
	return names
}

// lastFailure returns when the last request of a health check that failed returned.
func lastFailure(t *testing.T, check []probeRequest) time.Time {
	t.Helper()
	for i := len(check) - 1; i >= 0; i-- {
		if !check[i].failedAt.IsZero() {
			return check[i].failedAt
		}
	}
	t.Fatalf("the health check %v did not fail", requestsOf(check))
	return time.Time{}
}

// earlier is the lastTransitionTime that these tests give the condition Ready of a member before it is probed.
var earlier = metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))

// readyStatus returns a status of a member that is ready, whose condition Ready became True at earlier.
func readyStatus(status *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
	ready := status.WithReady(testGeneration, true, "")
	meta.FindStatusCondition(ready.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady).LastTransitionTime =
		earlier
	return ready
}

// replaceClientCertificate puts a new client certificate and its private key into the Secrets of probedNode, and
// returns the certificate in DER.
func replaceClientCertificate(t *testing.T, c client.Client) []byte {
	t.Helper()
	certificate, key := testCertificate(t)
	ctx := context.Background()
	for name, data := range map[string]map[string][]byte{
		"client-cert": {"tls.crt": certificate},
		"client-key":  {"tls.key": key},
	} {
		var secret corev1.Secret
		if err := c.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: name}, &secret); err != nil {
			t.Error(err)
			return nil
		}
		secret.Data = data
		if err := c.Update(ctx, &secret); err != nil {
			t.Error(err)
			return nil
		}
	}
	block, _ := pem.Decode(certificate)
	return block.Bytes
}

// allFailures are the ways in which one request of a health check can fail that ETCD-251 names.
func allFailures() []healthFailure {
	var failures []healthFailure
	for _, request := range []string{requestHealth, requestStatus} {
		for _, kind := range []string{failureRefused, failureTimeout, failureNoLeader} {
			failures = append(failures, healthFailure{request: request, kind: kind})
		}
	}
	return failures
}

func TestProberAsksAReadyMemberASecondTime(t *testing.T) {
	for _, failure := range allFailures() {
		t.Run("[ETCD-251] a ready member whose "+failure.request+" request is "+failure.kind+" once stays ready",
			func(t *testing.T) {
				node, spec, status, c := probedNode(t)
				var replaced []byte
				member := &scriptedMember{failures: []*healthFailure{&failure}}
				member.afterFailure = func(check int) {
					if check == 0 {
						replaced = replaceClientCertificate(t, c)
					}
				}
				prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
				before := readyStatus(status)

				after, err := prober.doReconcile(context.Background(), node, spec, before.DeepCopy())
				checkError(t, err, "", false)

				checks := member.healthChecks()
				if len(checks) != 2 {
					t.Fatalf("the member was asked %d health checks, want 2", len(checks))
				}
				wantFirst := []string{requestHealth}
				if failure.request == requestStatus {
					wantFirst = []string{requestHealth, requestStatus}
				}
				if got := requestsOf(checks[0]); strings.Join(got, ",") != strings.Join(wantFirst, ",") {
					t.Errorf("the first health check made the requests %v, want %v", got, wantFirst)
				}
				if got := requestsOf(checks[1]); strings.Join(got, ",") != requestHealth+","+requestStatus {
					t.Errorf("the second health check made the requests %v, want both, /health first", got)
				}
				if waited := checks[1][0].at.Sub(lastFailure(t, checks[0])); waited < testSecondTryDelay {
					t.Errorf("the second health check began %v after the first failed, want at least %v", waited,
						testSecondTryDelay)
				}
				for _, r := range checks[1] {
					if !bytes.Equal(r.certificate, replaced) {
						t.Errorf("the %s request of the second health check presented another client certificate "+
							"than the one that the Secret holds since the first one failed", r.request)
					}
				}

				condition := expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
					metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded)
				if !condition.LastTransitionTime.Equal(&earlier) {
					t.Errorf("lastTransitionTime changed from %v to %v", earlier, condition.LastTransitionTime)
				}
				if condition.Message != "" {
					t.Errorf("the message of a ready member is %q, want none", condition.Message)
				}
			})
	}

	t.Run("[ETCD-251] [ETCD-252] the second health check starts one second after the first one failed, by default",
		func(t *testing.T) {
			node, spec, status, c := probedNode(t)
			member := &scriptedMember{failAll: true}
			prober := &Prober{Client: c, EtcdClient: member}
			began := time.Now()
			after, err := prober.doReconcile(context.Background(), node, spec, readyStatus(status))
			ended := time.Now()
			checkError(t, err, "", false)
			checks := member.healthChecks()
			if len(checks) != 2 {
				t.Fatalf("the member was asked %d health checks, want 2", len(checks))
			}
			if waited := checks[1][0].at.Sub(lastFailure(t, checks[0])); waited < time.Second || waited > 2*time.Second {
				t.Errorf("the second health check began %v after the first failed, want one second", waited)
			}
			expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
			if took := ended.Sub(began); took >= 10*time.Second {
				t.Errorf("the member was found not ready %v after the first health check began, want less than ten "+
					"seconds", took)
			}
		})
}

// matchingProbeObjects returns what probing the member of probedNode reads, with a client certificate and the private
// key that belongs to it.
func matchingProbeObjects(t *testing.T) []client.Object {
	t.Helper()
	certificate, key := testCertificate(t)
	peer := testService("peer", "10.0.0.2")
	peer.Spec.Ports = []corev1.ServicePort{{Name: "etcd", Port: 2379}}
	return []client.Object{
		testSecret("ca", "tls.crt", string(certificate)),
		testSecret("client-cert", "tls.crt", string(certificate)),
		testSecret("client-key", "tls.key", string(key)),
		peer,
	}
}

// storedReadyNode returns a client that serves what probing the member of probedNode reads, and its EtcdNode with a
// ready status, and the node.
func storedReadyNode(t *testing.T) (client.Client, *kubernetesimalv1alpha1.EtcdNode) {
	t.Helper()
	node, spec, status := removalNode()
	node.Generation = testGeneration
	node.Spec = *spec
	node.Status = *readyStatus(status)
	c := removalClient(t, append(matchingProbeObjects(t), node.DeepCopy()), "", "", false)
	return c, node
}

// storedNode returns the EtcdNode of a client.
func storedNode(t *testing.T, c client.Client, node *kubernetesimalv1alpha1.EtcdNode) *kubernetesimalv1alpha1.EtcdNode {
	t.Helper()
	var stored kubernetesimalv1alpha1.EtcdNode
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(node), &stored); err != nil {
		t.Fatal(err)
	}
	return &stored
}

func TestProberFindsAReadyMemberNotReadyAfterTwoFailures(t *testing.T) {
	for _, tc := range []struct {
		name          string
		second        healthFailure
		wantInMessage string
	}{
		{
			name:          "at /health",
			second:        healthFailure{request: requestHealth, kind: failureTimeout},
			wantInMessage: "the member did not answer in time",
		},
		{
			name:          "at the status request",
			second:        healthFailure{request: requestStatus, kind: failureNoLeader},
			wantInMessage: "unable to tell whether the etcd member is a learner",
		},
	} {
		t.Run("[ETCD-252] a ready member whose second health check fails "+tc.name+" is not ready, with the message "+
			"of the second failure", func(t *testing.T) {
			node, spec, status, c := probedNode(t)
			member := &scriptedMember{failures: []*healthFailure{
				{request: requestHealth, kind: failureRefused}, &tc.second,
			}}
			prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
			after, _ := prober.doReconcile(context.Background(), node, spec, readyStatus(status))
			if checks := len(member.healthChecks()); checks != 2 {
				t.Errorf("the member was asked %d health checks, want exactly 2", checks)
			}
			condition := expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
				metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
			if !strings.Contains(condition.Message, tc.wantInMessage) {
				t.Errorf("the message is %q, want the one of the second failure, %q", condition.Message, tc.wantInMessage)
			}
			if strings.Contains(condition.Message, "refused") {
				t.Errorf("the message is %q, which is the one of the first failure", condition.Message)
			}
		})
	}

	t.Run("[ETCD-252] [ETCD-253] after two failures the next probe is due after five seconds, and is one health "+
		"check", func(t *testing.T) {
		c, node := storedReadyNode(t)
		member := &scriptedMember{failAll: true}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(node)}
		result, err := prober.Reconcile(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if checks := len(member.healthChecks()); checks != 2 {
			t.Errorf("the member was asked %d health checks, want exactly 2", checks)
		}
		if result.RequeueAfter != 5*time.Second {
			t.Errorf("the next probe is due after %v, want five seconds", result.RequeueAfter)
		}
		ready := meta.FindStatusCondition(storedNode(t, c, node).Status.Conditions,
			kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
		if ready == nil || ready.Status != metav1.ConditionFalse {
			t.Fatalf("the condition Ready is %+v, want False", ready)
		}

		// The fake client does not merge the conditions by their type, so the stored status has lost the conditions
		// of the reconciler. The next probe starts from the status before, with the condition Ready that was stored.
		next := node.Status.DeepCopy()
		meta.SetStatusCondition(&next.Conditions, *ready)
		again, _ := prober.doReconcile(context.Background(), node, &node.Spec, next)
		expectCondition(t, again, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		if checks := len(member.healthChecks()); checks != 3 {
			t.Errorf("the member was asked %d health checks in all, want 3: the member that is not ready gets "+
				"no second one", checks)
		}
	})
}

func TestProberAsksNothingElseASecondTime(t *testing.T) {
	notReady := func(status *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
		return status.WithReady(testGeneration, false, "the connection to the member was refused")
	}

	t.Run("[ETCD-253] a member that is not ready and fails is asked once and stays not ready", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		member := &scriptedMember{failAll: true}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
		after, _ := prober.doReconcile(context.Background(), node, spec, notReady(status))
		if checks := len(member.healthChecks()); checks != 1 {
			t.Errorf("the member was asked %d health checks, want 1", checks)
		}
		expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	})

	t.Run("[ETCD-253] a member that has never been ready and fails is asked once", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		member := &scriptedMember{failures: []*healthFailure{{request: requestStatus, kind: failureRefused}}}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
		after, _ := prober.doReconcile(context.Background(), node, spec, status.DeepCopy())
		if checks := len(member.healthChecks()); checks != 1 {
			t.Errorf("the member was asked %d health checks, want 1", checks)
		}
		expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	})

	t.Run("[ETCD-253] a learner is asked once and is not ready", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		member := &scriptedMember{learner: true}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
		after, _ := prober.doReconcile(context.Background(), node, spec, status.DeepCopy())
		if checks := len(member.healthChecks()); checks != 1 {
			t.Errorf("the member was asked %d health checks, want 1", checks)
		}
		expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	})

	t.Run("[ETCD-253] a member that is not ready and answers is ready after one health check", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		member := &scriptedMember{}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
		after, err := prober.doReconcile(context.Background(), node, spec, notReady(status))
		checkError(t, err, "", false)
		if checks := len(member.healthChecks()); checks != 1 {
			t.Errorf("the member was asked %d health checks, want 1", checks)
		}
		expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded)
	})

	newMachine := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNamespace, Name: "node", UID: "a-new-virtual-machine",
	}}
	for _, tc := range []struct {
		name    string
		status  func(*kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus
		objects func(t *testing.T) []client.Object
		missing string
	}{
		{
			name: "that was never set up",
			status: func(s *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
				return neverSetUp(s, false)
			},
		},
		{
			name: "whose virtual machine is gone",
			status: func(s *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
				s.ProvisionedVirtualMachineInstanceUID = "the-virtual-machine-it-was-set-up-in"
				return s
			},
		},
		{
			name: "whose virtual machine is a new one",
			status: func(s *kubernetesimalv1alpha1.EtcdNodeStatus) *kubernetesimalv1alpha1.EtcdNodeStatus {
				s.ProvisionedVirtualMachineInstanceUID = "the-virtual-machine-it-was-set-up-in"
				return s
			},
			objects: func(t *testing.T) []client.Object {
				return append(matchingProbeObjects(t), newMachine.DeepCopy())
			},
		},
		{name: "whose Secret is missing", missing: "client-key"},
		{name: "whose Service is missing", missing: "peer"},
	} {
		t.Run("[ETCD-253] a ready member "+tc.name+" is not ready at once, without a health check", func(t *testing.T) {
			node, spec, status, _ := probedNode(t)
			objects := matchingProbeObjects(t)
			if tc.objects != nil {
				objects = tc.objects(t)
			}
			c := removalClient(t, objects, tc.missing, "", false)
			member := &scriptedMember{}
			prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: testSecondTryDelay}
			before := readyStatus(status)
			if tc.status != nil {
				before = tc.status(before)
			}
			after, _ := prober.doReconcile(context.Background(), node, spec, before)
			if checks := len(member.healthChecks()); checks != 0 {
				t.Errorf("the member was asked %d health checks, want none", checks)
			}
			expectCondition(t, after, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
				kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		})
	}
}

func TestProberWritesNoStatusWhenCancelledBeforeTheSecondHealthCheck(t *testing.T) {
	t.Run("[ETCD-251] a probe whose context is cancelled during the wait writes no status", func(t *testing.T) {
		c, node := storedReadyNode(t)
		before := storedNode(t, c, node)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		member := &scriptedMember{failAll: true, afterFailure: func(int) { cancel() }}
		prober := &Prober{Client: c, EtcdClient: member, SecondTryDelay: time.Hour}

		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = prober.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(node)})
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the probe did not return when its context was cancelled during the wait")
		}

		if checks := len(member.healthChecks()); checks != 1 {
			t.Errorf("the member was asked %d health checks, want 1", checks)
		}
		after := storedNode(t, c, node)
		if after.ResourceVersion != before.ResourceVersion {
			t.Errorf("the status was written, from the resource version %s to %s", before.ResourceVersion,
				after.ResourceVersion)
		}
		ready := meta.FindStatusCondition(after.Status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
		if ready == nil || ready.Status != metav1.ConditionTrue {
			t.Errorf("the condition Ready is %+v, want it to stay True", ready)
		}
	})
}
