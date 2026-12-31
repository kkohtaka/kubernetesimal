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
	"context"
	"crypto/tls"
	stderrors "errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// The tests below pin the conditions of an EtcdNode in the standard form that decision 16 of the plan of the
// specification of etcd clusters gives them: each with a reason from the table of the plan and the generation that
// the writer had read, and status.initialization.becameReady in place of the time that Ready was last True. They claim
// no requirement, because the kind is internal.

// testGeneration is the metadata.generation of the EtcdNode in these tests.
const testGeneration = 3

// healthCluster answers the health check of a member with healthy, or fails it with err, and counts the checks.
type healthCluster struct {
	etcdclient.Interface
	healthy bool
	// why is why the member is not healthy, when it is not.
	why    string
	err    error
	checks int
	// learner is what the member answers when it is asked whether it is a learner, and learnerErr fails that.
	learner    bool
	learnerErr error
}

func (c *healthCluster) Health(context.Context, string, *tls.Config) (bool, string, error) {
	c.checks++
	if c.healthy {
		return true, "", c.err
	}
	return false, c.why, c.err
}

func (c *healthCluster) Learner(context.Context, string, *tls.Config) (bool, error) {
	return c.learner, c.learnerErr
}

// probedNode returns a provisioned EtcdNode, with its spec and status, and a client that serves what probing its
// member reads.
func probedNode(t *testing.T) (
	*kubernetesimalv1alpha1.EtcdNode, *kubernetesimalv1alpha1.EtcdNodeSpec, *kubernetesimalv1alpha1.EtcdNodeStatus,
	client.Client,
) {
	t.Helper()
	node, spec, status := removalNode()
	node.Generation = testGeneration
	certificate, key := testCertificate(t)
	peer := testService("peer", "10.0.0.2")
	peer.Spec.Ports = []corev1.ServicePort{{Name: "etcd", Port: 2379}}
	c := removalClient(t, []client.Object{
		testSecret("ca", "tls.crt", string(certificate)),
		testSecret("client-cert", "tls.crt", string(certificate)),
		testSecret("client-key", "tls.key", string(key)),
		peer,
	}, "", "", false)
	return node, spec, status, c
}

// expectCondition fails unless a status has a condition of a type with the given status and reason, and the
// generation of the test.
func expectCondition(
	t *testing.T,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	conditionType string,
	want metav1.ConditionStatus,
	reason string,
) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(status.Conditions, conditionType)
	if condition == nil {
		t.Fatalf("no condition %s in %+v", conditionType, status.Conditions)
	}
	if condition.Status != want || condition.Reason != reason {
		t.Errorf("condition %s is %s with the reason %q, want %s with %q",
			conditionType, condition.Status, condition.Reason, want, reason)
	}
	if condition.ObservedGeneration != testGeneration {
		t.Errorf("condition %s observed the generation %d, want %d",
			conditionType, condition.ObservedGeneration, testGeneration)
	}
	if condition.LastTransitionTime.IsZero() {
		t.Errorf("condition %s has no lastTransitionTime", conditionType)
	}
	return condition
}

func TestProberWritesReadyInTheStandardForm(t *testing.T) {
	node, spec, status, c := probedNode(t)
	cluster := &healthCluster{}
	prober := &Prober{Client: c, EtcdClient: cluster}
	ctx := context.Background()

	t.Run("a member that has never answered has not become ready", func(t *testing.T) {
		newStatus, err := prober.doReconcile(ctx, node, spec, status.DeepCopy())
		checkError(t, err, "", false)
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		if newStatus.HasBecomeReady() || newStatus.Initialization != nil {
			t.Errorf("initialization is %+v, want none", newStatus.Initialization)
		}
	})

	cluster.healthy = true
	ready, err := prober.doReconcile(ctx, node, spec, status.DeepCopy())
	checkError(t, err, "", false)

	t.Run("a member that answers is ready and has become ready", func(t *testing.T) {
		expectCondition(t, ready, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded)
		if !ready.HasBecomeReady() {
			t.Error("the member has not become ready, want it to have")
		}
	})

	t.Run("probing a ready member again changes nothing in its status, however soon it comes", func(t *testing.T) {
		checks := cluster.checks
		again, err := prober.doReconcile(ctx, node, spec, ready.DeepCopy())
		checkError(t, err, "", false)
		if cluster.checks != checks+1 {
			t.Errorf("checked the health %d times, want once more than %d", cluster.checks, checks)
		}
		if !apiequality.Semantic.DeepEqual(again, ready) {
			t.Errorf("the status changed from %+v to %+v", ready, again)
		}
	})

	t.Run("a member that stops answering is not ready and stays one that has become ready", func(t *testing.T) {
		cluster.healthy = false
		notReady, err := prober.doReconcile(ctx, node, spec, ready.DeepCopy())
		checkError(t, err, "", false)
		expectCondition(t, notReady, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		if !notReady.HasBecomeReady() {
			t.Error("the member is no longer one that has become ready, want it to stay one")
		}
	})

	t.Run("a health check that fails is reported with its error", func(t *testing.T) {
		cluster.err = stderrors.New("the fake member does not answer")
		failed, err := prober.doReconcile(ctx, node, spec, ready.DeepCopy())
		checkError(t, err, "the fake member does not answer", false)
		condition := expectCondition(t, failed, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		if condition.Message != "the fake member does not answer" {
			t.Errorf("the message is %q, want the error", condition.Message)
		}
		if !failed.HasBecomeReady() {
			t.Error("the member is no longer one that has become ready, want it to stay one")
		}
	})
}

func TestProberDoesNotCountALearnerAsReady(t *testing.T) {
	node, spec, status, c := probedNode(t)
	ctx := context.Background()

	t.Run("a learner that answers a health check is not ready, and the message says why", func(t *testing.T) {
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true, learner: true}}
		newStatus, err := prober.doReconcile(ctx, node, spec, status.DeepCopy())
		checkError(t, err, "", false)
		condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
		if !strings.Contains(condition.Message, "learner") {
			t.Errorf("the message is %q, want one that says that the member is a learner", condition.Message)
		}
		if newStatus.HasBecomeReady() {
			t.Error("a learner has become ready, want it not to")
		}
	})

	t.Run("a member that does not say whether it is a learner is not ready", func(t *testing.T) {
		prober := &Prober{Client: c, EtcdClient: &healthCluster{
			healthy: true, learnerErr: stderrors.New("the fake member does not answer"),
		}}
		newStatus, err := prober.doReconcile(ctx, node, spec, status.DeepCopy())
		checkError(t, err, "the fake member does not answer", false)
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionFalse,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	})
}

func TestProberIgnoresChangesOfTheStatus(t *testing.T) {
	triggers := probeTriggers()
	old := &kubernetesimalv1alpha1.EtcdNode{ObjectMeta: metav1.ObjectMeta{Name: "node", Generation: 1}}

	statusChanged := old.DeepCopy()
	statusChanged.Status.Phase = kubernetesimalv1alpha1.EtcdNodePhaseRunning
	if triggers.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: statusChanged}) {
		t.Error("a change of the status starts a probe, want it not to")
	}

	specChanged := old.DeepCopy()
	specChanged.Generation = 2
	if !triggers.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: specChanged}) {
		t.Error("a change of the spec does not start a probe, want it to")
	}

	if !triggers.Create(event.CreateEvent{Object: old}) {
		t.Error("a new object does not start a probe, want it to")
	}
}

func TestPhaseOfAMember(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status *kubernetesimalv1alpha1.EtcdNodeStatus
		want   kubernetesimalv1alpha1.EtcdNodePhase
	}{
		{
			name:   "not provisioned",
			status: &kubernetesimalv1alpha1.EtcdNodeStatus{},
			want:   kubernetesimalv1alpha1.EtcdNodePhaseCreating,
		},
		{
			name: "provisioned and never ready",
			status: (&kubernetesimalv1alpha1.EtcdNodeStatus{}).
				WithProvisioned(testGeneration, true, "").
				WithReady(testGeneration, false, ""),
			want: kubernetesimalv1alpha1.EtcdNodePhaseProvisioned,
		},
		{
			name: "ready",
			status: (&kubernetesimalv1alpha1.EtcdNodeStatus{}).
				WithProvisioned(testGeneration, true, "").
				WithReady(testGeneration, true, ""),
			want: kubernetesimalv1alpha1.EtcdNodePhaseRunning,
		},
		{
			name: "no longer ready after it has become ready",
			status: (&kubernetesimalv1alpha1.EtcdNodeStatus{}).
				WithProvisioned(testGeneration, true, "").
				WithReady(testGeneration, true, "").
				WithReady(testGeneration, false, ""),
			want: kubernetesimalv1alpha1.EtcdNodePhaseError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, _, _ := removalNode()
			c := removalClient(t, []client.Object{node.DeepCopy()}, "", "", false)
			r := &Reconciler{Client: c}
			if err := r.updateStatus(context.Background(), node, tc.status); err != nil {
				t.Fatal(err)
			}
			var stored kubernetesimalv1alpha1.EtcdNode
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(node), &stored); err != nil {
				t.Fatal(err)
			}
			if stored.Status.Phase != tc.want {
				t.Errorf("the phase is %s, want %s", stored.Status.Phase, tc.want)
			}
		})
	}
}

func TestFinalizeEtcdMemberWritesMemberFinalizedInTheStandardForm(t *testing.T) {
	t.Run("a failed removal", func(t *testing.T) {
		node, spec, status := removalNode()
		node.Generation = testGeneration
		c := removalClient(t, removalObjects(t), "", "", false)
		cluster := &fakeCluster{listErr: stderrors.New("unable to list etcd members: timeout")}

		newStatus, _ := finalizeEtcdMember(context.Background(), c, cluster, nil, node, spec, status)
		condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdNodeReasonMemberRemovalFailed)
		if condition.Message == "" {
			t.Error("the message is empty, want the error")
		}
	})

	t.Run("a removal that succeeds", func(t *testing.T) {
		node, spec, status := removalNode()
		node.Generation = testGeneration
		c := removalClient(t, removalObjects(t), "", "", false)
		cluster := &fakeCluster{members: []etcdclient.Member{{ID: 9, Name: "node"}}}

		newStatus, err := finalizeEtcdMember(context.Background(), c, cluster, nil, node, spec, status)
		checkError(t, err, "", false)
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeMemberFinalized,
			metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdNodeReasonMemberRemoved)
	})
}

// readyMessage probes a member and returns the message of its condition Ready, which it checks to be False with the
// reason HealthCheckFailed and a message that is not empty.
func readyMessage(
	t *testing.T,
	prober *Prober,
	node *kubernetesimalv1alpha1.EtcdNode,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (string, *kubernetesimalv1alpha1.EtcdNodeStatus) {
	t.Helper()
	newStatus, _ := prober.doReconcile(context.Background(), node, spec, status.DeepCopy())
	condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
		metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	if condition.Message == "" {
		t.Error("the message is empty, want one that says why the member is not ready")
	}
	return condition.Message, newStatus
}

func TestProberSaysWhyAMemberIsNotReady(t *testing.T) {
	t.Run("[ETCD-115] a failed health check gives its reason", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		why := "the connection to the member was refused"
		prober := &Prober{Client: c, EtcdClient: &healthCluster{why: why}}
		if message, _ := readyMessage(t, prober, node, spec, status); message != why {
			t.Errorf("the message is %q, want %q", message, why)
		}
	})

	t.Run("[ETCD-115] a second failure for the same cause changes nothing in the status", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{why: "the member did not answer in time"}}
		_, first := readyMessage(t, prober, node, spec, status)
		_, second := readyMessage(t, prober, node, spec, first)
		if !apiequality.Semantic.DeepEqual(first, second) {
			t.Errorf("the status changed from %+v to %+v", first, second)
		}
	})

	t.Run("[ETCD-115] a learner says that it is a learner", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true, learner: true}}
		if message, _ := readyMessage(t, prober, node, spec, status); !strings.Contains(message, "learner") {
			t.Errorf("the message is %q, want one that says that the member is a learner", message)
		}
	})

	t.Run("[ETCD-115] a member that does not say whether it is a learner gives the cause, without the ports of its "+
		"error", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		var messages []string
		for _, port := range []int{54321, 54322} {
			prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true, learnerErr: fmt.Errorf(
				"unable to get the status of the etcd member at https://10.0.0.2:2379: rpc error: code = "+
					"Unavailable desc = connection error: desc = \"transport: Error while dialing: dial tcp "+
					"10.0.0.1:%d->10.0.0.2:2379: connect: connection refused\"", port)}}
			message, _ := readyMessage(t, prober, node, spec, status)
			messages = append(messages, message)
			if strings.Contains(message, strconv.Itoa(port)) {
				t.Errorf("the message %q has the port %d of the operator's end", message, port)
			}
		}
		if messages[0] != messages[1] {
			t.Errorf("the messages %q and %q differ for the same cause", messages[0], messages[1])
		}
		if !strings.Contains(messages[0], "learner") || !strings.Contains(messages[0], "refused") {
			t.Errorf("the message is %q, want one that says that the question whether the member is a learner was "+
				"refused", messages[0])
		}
	})

	t.Run("[ETCD-115] a member that has not been set up in its current virtual machine says so", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		status.ProvisionedVirtualMachineInstanceUID = "an-earlier-virtual-machine"
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		if message, _ := readyMessage(t, prober, node, spec, status); !strings.Contains(message, "virtual machine") {
			t.Errorf("the message is %q, want one that names the virtual machine", message)
		}
	})

	t.Run("[ETCD-115] a member without its Service says so", func(t *testing.T) {
		node, spec, status, _ := probedNode(t)
		c := removalClient(t, nil, "", "", false)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		if message, _ := readyMessage(t, prober, node, spec, status); !strings.Contains(message, "Service") {
			t.Errorf("the message is %q, want one that names the Service", message)
		}
	})

	t.Run("[ETCD-115] a member whose client certificate cannot be read says so", func(t *testing.T) {
		node, spec, status, _ := probedNode(t)
		certificate, _ := testCertificate(t)
		peer := testService("peer", "10.0.0.2")
		peer.Spec.Ports = []corev1.ServicePort{{Name: "etcd", Port: 2379}}
		c := removalClient(t, []client.Object{
			testSecret("ca", "tls.crt", string(certificate)),
			testSecret("client-cert", "tls.crt", string(certificate)),
			peer,
		}, "", "", false)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		if message, _ := readyMessage(t, prober, node, spec, status); !strings.Contains(message, "private key") {
			t.Errorf("the message is %q, want one that says that the private key is missing", message)
		}
	})
}

// probeObjects returns what probing the member of probedNode reads, with the client private key of key.
func probeObjects(t *testing.T, key []byte) []client.Object {
	t.Helper()
	certificate, _ := testCertificate(t)
	peer := testService("peer", "10.0.0.2")
	peer.Spec.Ports = []corev1.ServicePort{{Name: "etcd", Port: 2379}}
	return []client.Object{
		testSecret("ca", "tls.crt", string(certificate)),
		testSecret("client-cert", "tls.crt", string(certificate)),
		testSecret("client-key", "tls.key", string(key)),
		peer,
	}
}

func TestProberSaysWhyAMemberIsNotReadyWithoutWhatChanges(t *testing.T) {
	t.Run("[ETCD-115] an error of the API server while the Service is read is not copied", func(t *testing.T) {
		node, spec, status, _ := probedNode(t)
		_, key := testCertificate(t)
		c := removalClient(t, probeObjects(t, key), "", "peer", false)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		message, _ := readyMessage(t, prober, node, spec, status)
		if !strings.Contains(message, "Service peer") || strings.Contains(message, errFailing.Error()) {
			t.Errorf("the message is %q, want one that names the Service peer without the error of the API server",
				message)
		}
	})

	t.Run("[ETCD-115] an error of the API server while a Secret is read is not copied", func(t *testing.T) {
		node, spec, status, _ := probedNode(t)
		_, key := testCertificate(t)
		c := removalClient(t, probeObjects(t, key), "", "client-key", false)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		message, _ := readyMessage(t, prober, node, spec, status)
		if !strings.Contains(message, "private key") || strings.Contains(message, errFailing.Error()) {
			t.Errorf("the message is %q, want one that names the private key without the error of the API server",
				message)
		}
	})

	t.Run("[ETCD-115] a private key that does not fit the client certificate is not in the message", func(t *testing.T) {
		node, spec, status, _ := probedNode(t)
		_, otherKey := testCertificate(t)
		c := removalClient(t, probeObjects(t, otherKey), "", "", false)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		message, _ := readyMessage(t, prober, node, spec, status)
		if strings.Contains(message, "PRIVATE KEY") || strings.Contains(message, "BEGIN") ||
			strings.Contains(message, string(otherKey)) {
			t.Errorf("the message %q holds a private key", message)
		}
	})

	t.Run("[ETCD-115] lastTransitionTime changes only when the status of the condition changes", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		cluster := &healthCluster{why: "the connection to the member was refused"}
		prober := &Prober{Client: c, EtcdClient: cluster}
		_, refused := readyMessage(t, prober, node, spec, status)
		earlier := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
		meta.FindStatusCondition(refused.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady).
			LastTransitionTime = earlier

		cluster.why = "the member did not answer in time"
		message, silent := readyMessage(t, prober, node, spec, refused)
		condition := meta.FindStatusCondition(silent.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
		if message != cluster.why {
			t.Errorf("the message is %q, want %q", message, cluster.why)
		}
		if !condition.LastTransitionTime.Equal(&earlier) {
			t.Errorf("lastTransitionTime changed from %v to %v with the cause alone", earlier, condition.LastTransitionTime)
		}

		cluster.healthy = true
		ready, err := prober.doReconcile(context.Background(), node, spec, silent.DeepCopy())
		checkError(t, err, "", false)
		condition = expectCondition(t, ready, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, metav1.ConditionTrue,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded)
		if condition.LastTransitionTime.Equal(&earlier) {
			t.Error("lastTransitionTime did not change when the condition became True")
		}
		if condition.Message != "" {
			t.Errorf("the message of a ready member is %q, want none", condition.Message)
		}
	})
}

// neverSetUp returns the status of the member of probedNode before its first set-up, with the condition Provisioned
// as the reconciler leaves it after a set-up that failed, when failed is true, and without it otherwise.
func neverSetUp(status *kubernetesimalv1alpha1.EtcdNodeStatus, failed bool) *kubernetesimalv1alpha1.EtcdNodeStatus {
	notSetUp := status.DeepCopy()
	meta.RemoveStatusCondition(&notSetUp.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned)
	if failed {
		notSetUp = notSetUp.WithProvisioned(testGeneration, false, "unable to set up the etcd member")
	}
	return notSetUp
}

func TestProberSaysWhyAMemberThatWasNeverSetUpIsNotReady(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "whose set-up has not ended"
		if failed {
			name = "whose set-up failed"
		}

		t.Run("[ETCD-115] a member "+name+" is not ready, and the message says that it has not been set up",
			func(t *testing.T) {
				node, spec, status, c := probedNode(t)
				cluster := &healthCluster{healthy: true}
				prober := &Prober{Client: c, EtcdClient: cluster}
				message, _ := readyMessage(t, prober, node, spec, neverSetUp(status, failed))
				if !strings.Contains(message, "not been set up") {
					t.Errorf("the message is %q, want one that says that the member has not been set up", message)
				}
				if cluster.checks != 0 {
					t.Errorf("checked the health of a member that was never set up %d times, want none", cluster.checks)
				}
			})
	}

	t.Run("[ETCD-115] a second probe before the set-up changes nothing in the status", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		_, first := readyMessage(t, prober, node, spec, neverSetUp(status, true))
		_, second := readyMessage(t, prober, node, spec, first)
		if !apiequality.Semantic.DeepEqual(first, second) {
			t.Errorf("the status changed from %+v to %+v", first, second)
		}
	})

	t.Run("[ETCD-115] the condition becomes True once the member has been set up and is ready", func(t *testing.T) {
		node, spec, status, c := probedNode(t)
		prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
		_, notSetUp := readyMessage(t, prober, node, spec, neverSetUp(status, true))
		setUp := notSetUp.WithProvisioned(testGeneration, true, "")
		ready, err := prober.doReconcile(context.Background(), node, spec, setUp)
		checkError(t, err, "", false)
		condition := expectCondition(t, ready, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady,
			metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckSucceeded)
		if condition.Message != "" {
			t.Errorf("the message of a ready member is %q, want none", condition.Message)
		}
	})
}

// TestProberWritesReadyOfAMemberThatWasNeverSetUpOnce shows that the prober does not write the status again while a
// member that was never set up stays so. That the write keeps the fields of the reconciler is shown against an API
// server in test/envtest, because the fake client does not merge the conditions by their type.
func TestProberWritesReadyOfAMemberThatWasNeverSetUpOnce(t *testing.T) {
	node, _, status, _ := probedNode(t)
	c := removalClient(t, []client.Object{node.DeepCopy()}, "", "", false)
	ctx := context.Background()
	failed := neverSetUp(status, true)
	if err := (&Reconciler{Client: c}).updateStatus(ctx, node, failed); err != nil {
		t.Fatal(err)
	}
	prober := &Prober{Client: c, EtcdClient: &healthCluster{healthy: true}}
	stored := func() *kubernetesimalv1alpha1.EtcdNode {
		t.Helper()
		var en kubernetesimalv1alpha1.EtcdNode
		if err := c.Get(ctx, client.ObjectKeyFromObject(node), &en); err != nil {
			t.Fatal(err)
		}
		return &en
	}
	probe := func() {
		t.Helper()
		if _, err := prober.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(node)}); err != nil {
			t.Fatal(err)
		}
	}

	probe()
	first := stored()
	ready := meta.FindStatusCondition(first.Status.Conditions, kubernetesimalv1alpha1.EtcdNodeConditionTypeReady)
	if ready == nil || ready.Status != metav1.ConditionFalse ||
		ready.Reason != kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed {
		t.Fatalf("the condition Ready is %+v, want False with the reason %s", ready,
			kubernetesimalv1alpha1.EtcdNodeReasonHealthCheckFailed)
	}

	probe()
	if second := stored(); second.ResourceVersion != first.ResourceVersion {
		t.Errorf("a second probe wrote the status again, from the resource version %s to %s",
			first.ResourceVersion, second.ResourceVersion)
	}
}
