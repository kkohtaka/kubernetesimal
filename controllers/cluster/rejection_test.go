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

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/tools/events"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
)

// These unit tests claim the report of a rejected write of a child, CLUSTER-130 to CLUSTER-136: which answers are
// rejections, the row ChildWriteRejected of the table of CLUSTER-072 and its message, the order of several
// rejections, the record that keeps a write from being sent more often than once in 10 seconds, and the report that
// lasts through a failure for a while. The envtests of test/envtest/clusters show them end to end.

// answer returns an error as the API server answers with an HTTP status and a message.
func answer(code int32, message string) error {
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status: metav1.StatusFailure, Code: code, Message: message, Reason: metav1.StatusReasonUnknown,
	}}
}

func TestRejection(t *testing.T) {
	gk := schema.GroupKind{Group: kubernetesimalv1alpha1.GroupVersion.Group, Kind: "Etcd"}
	invalid := apierrors.NewInvalid(gk, "web",
		field.ErrorList{field.Invalid(field.NewPath("spec", "version"), "3.6.18", "lowers the minor version")})
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"[CLUSTER-136] 400 is a rejection", apierrors.NewBadRequest("bad"), true},
		{"[CLUSTER-136] 403 is a rejection", apierrors.NewForbidden(groupResource, "web", errInjected), true},
		{"[CLUSTER-136] 405 is a rejection", apierrors.NewMethodNotSupported(groupResource, "patch"), true},
		{"[CLUSTER-136] 410 is a rejection", answer(http.StatusGone, "gone"), true},
		{"[CLUSTER-136] 413 is a rejection", apierrors.NewRequestEntityTooLargeError("too large"), true},
		{"[CLUSTER-136] 415 is a rejection", answer(http.StatusUnsupportedMediaType, "unsupported"), true},
		{"[CLUSTER-136] 422 is a rejection", invalid, true},
		{"[CLUSTER-136] 499 is a rejection", answer(499, "closed"), true},
		{"[CLUSTER-136] a wrapped 422 is a rejection", fmt.Errorf("unable to update the Etcd web: %w", invalid), true},
		{"[CLUSTER-136] 401 fails for a while", apierrors.NewUnauthorized("renewing"), false},
		{"[CLUSTER-136] 404 fails for a while", apierrors.NewNotFound(groupResource, "web"), false},
		{"[CLUSTER-136] 408 fails for a while", answer(http.StatusRequestTimeout, "timeout"), false},
		{"[CLUSTER-136] 409 fails for a while", apierrors.NewConflict(groupResource, "web", errInjected), false},
		{"[CLUSTER-136] 429 fails for a while", apierrors.NewTooManyRequests("slow down", 1), false},
		{"[CLUSTER-136] an apply whose UID does not match fails for a while", uidMismatch(), false},
		{"[CLUSTER-136] 500 fails for a while", apierrors.NewInternalError(errInjected), false},
		{"[CLUSTER-136] 503 fails for a while", apierrors.NewServiceUnavailable("unavailable"), false},
		{"[CLUSTER-136] 399 fails for a while", answer(399, "odd"), false},
		{"[CLUSTER-136] an error that is no answer fails for a while", errInjected, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRejected(tc.err); got != tc.want {
				t.Errorf("isRejected(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestRejectionMessage(t *testing.T) {
	text := `Etcd.kubernetesimal.kkohtaka.org "web" is invalid: spec.version: Invalid value: lowers the minor version`
	for _, tc := range []struct {
		name      string
		operation string
		kind      string
		object    string
	}{
		{"[CLUSTER-131] an update", "update", "Etcd", "web"},
		{"[CLUSTER-131] a create", "create", "ControlPlane", "web"},
		{"[CLUSTER-131] a delete", "delete", "NodePool", "web-old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := newRejection(tc.operation, tc.kind, tc.object, answer(422, text)).message()
			for _, want := range []string{tc.operation, tc.kind, tc.object, text} {
				if !strings.Contains(message, want) {
					t.Errorf("the message %q does not hold %q", message, want)
				}
			}
			held := strings.Contains(message, "No change of this object is applied until the update is accepted")
			if held != (tc.operation == "update") {
				t.Errorf("the message %q says that no change is applied: %v, want %v", message, held,
					tc.operation == "update")
			}
			again := newRejection(tc.operation, tc.kind, tc.object, answer(422, text)).message()
			if again != message {
				t.Errorf("two attempts with the same answer give %q and %q", message, again)
			}
		})
	}

	t.Run("[CLUSTER-131] the text of the API server is cut after 1,024 characters", func(t *testing.T) {
		long := strings.Repeat("é", 1024) + "TAIL"
		message := newRejection("update", "Etcd", "web", answer(422, long)).message()
		if !strings.Contains(message, strings.Repeat("é", 1024)) {
			t.Errorf("the message %q does not hold the first 1,024 characters", message)
		}
		if strings.Contains(message, "TAIL") || strings.Contains(message, strings.Repeat("é", 1025)) {
			t.Errorf("the message %q holds more than the first 1,024 characters", message)
		}
	})

	t.Run("[CLUSTER-131] an answer without a message gives the error", func(t *testing.T) {
		message := newRejection("update", "Etcd", "web", answer(403, "")).message()
		if !strings.Contains(message, "Etcd") || !strings.Contains(message, "web") {
			t.Errorf("the message %q does not name the child", message)
		}
	})
}

func TestRejectedRowOfReady(t *testing.T) {
	rejected := newRejection("update", "Etcd", "web", answer(422, "refused")).message()
	for _, tc := range []conditionCase{
		{"[CLUSTER-072] [CLUSTER-130] ChildWriteRejected with the message of CLUSTER-131", func() children {
			c := readyChildren()
			c.rejected = rejected
			return c
		}, metav1.ConditionFalse, "ChildWriteRejected", rejected},
		{"[CLUSTER-072] [CLUSTER-130] ChildWriteRejected comes before EtcdNotReady", func() children {
			c := readyChildren()
			c.etcd = missing(etcdObject())
			c.rejected = rejected
			return c
		}, metav1.ConditionFalse, "ChildWriteRejected", rejected},
		{"[CLUSTER-072] [CLUSTER-130] ControlPlaneLost comes before ChildWriteRejected", lostChildren(func(c *children) {
			c.controlPlane = missing(controlPlaneObject())
			c.rejected = rejected
		}), metav1.ConditionFalse, "ControlPlaneLost", "The ControlPlane object web is lost: it does not exist anymore."},
		{"[CLUSTER-072] [CLUSTER-130] EtcdLost comes before ChildWriteRejected", lostChildren(func(c *children) {
			c.etcd = missing(etcdObject())
			c.rejected = rejected
		}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-072] [CLUSTER-132] Deleting comes before ChildWriteRejected", func() children {
			c := readyChildren()
			c.deleting, c.left = true, []string{"NodePool web-a"}
			c.rejected = rejected
			return c
		}, metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted, and these children are left: " +
			"NodePool web-a."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, readyCondition(tc.children()), "Ready", tc)
		})
	}

	t.Run("[CLUSTER-130] Available is not changed by a rejected write", func(t *testing.T) {
		c := readyChildren()
		want := availableCondition(c)
		c.rejected = rejected
		if got := availableCondition(c); got != want {
			t.Errorf("Available = %+v, want %+v", got, want)
		}
	})
}

// rejectingWorld is a Cluster object web with the pools a and b, its children, and a fake API server that answers
// the writes of the children that a test names with a rejection. Every child differs from the Cluster object, so
// that every one of them is written.
type rejectingWorld struct {
	t       *testing.T
	cluster *kubernetesimalv1alpha1.Cluster
	objects []client.Object
	// refuse holds, by "<Kind> <name>", the answer to the writes of a child, nil for a write that goes through.
	refuse map[string]func() error
	// sent counts the writes of each child that the fake received, by "<Kind> <name>".
	sent  map[string]int
	clock *clocktesting.FakePassiveClock
}

func newRejectingWorld(t *testing.T) *rejectingWorld {
	cluster := testCluster()
	cluster.Finalizers = []string{"kubernetesimal.kkohtaka.org/finalizer"}
	cluster.Generation = 3
	cluster.Spec.NodePools = []kubernetesimalv1alpha1.ClusterNodePoolSpec{
		{Name: "a", Replicas: ptr.To[int32](1)},
		{Name: "b", Replicas: ptr.To[int32](1)},
	}
	w := &rejectingWorld{
		t:       t,
		cluster: cluster,
		refuse:  map[string]func() error{},
		sent:    map[string]int{},
		clock:   clocktesting.NewFakePassiveClock(time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)),
	}
	etcd := Etcd(cluster)
	etcd.Spec.Replicas = ptr.To[int32](5)
	controlPlane := ControlPlane(cluster)
	controlPlane.Spec.Replicas = ptr.To[int32](5)
	w.objects = []client.Object{
		cluster,
		withUID(controlledBy(etcd, cluster), "uid-etcd"),
		withUID(controlledBy(controlPlane, cluster), "uid-cp"),
	}
	for i := range cluster.Spec.NodePools {
		pool := NodePool(cluster, &cluster.Spec.NodePools[i])
		pool.Spec.Replicas = ptr.To[int32](5)
		w.objects = append(w.objects, withUID(controlledBy(pool, cluster), "uid-pool-"+cluster.Spec.NodePools[i].Name))
	}
	return w
}

// withRemovedPools adds NodePool objects that the Cluster object owns and does not declare.
func (w *rejectingWorld) withRemovedPools(names ...string) *rejectingWorld {
	for _, name := range names {
		pool := NodePool(w.cluster, &kubernetesimalv1alpha1.ClusterNodePoolSpec{Name: name})
		w.objects = append(w.objects, withUID(controlledBy(pool, w.cluster), "uid-removed-"+name))
	}
	return w
}

// target returns "<Kind> <name>" of the object of a write. An apply configuration is looked at first, because the
// one of an unstructured object is a client.Object too.
func target(obj any) string {
	switch obj := obj.(type) {
	case runtime.ApplyConfiguration:
		body, _ := json.Marshal(obj)
		var meta struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal(body, &meta)
		return meta.Kind + " " + meta.Metadata.Name
	case client.Object:
		return fmt.Sprintf("%s %s", kindOf(obj), obj.GetName())
	}
	return ""
}

// reconciler returns a reconciler whose client is the fake API server of the world.
func (w *rejectingWorld) reconciler() (*Reconciler, client.Client) {
	answer := func(obj any) error {
		key := target(obj)
		w.sent[key]++
		if refuse := w.refuse[key]; refuse != nil {
			return refuse()
		}
		return nil
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(w.t)).WithObjects(w.objects...).
		WithStatusSubresource(&kubernetesimalv1alpha1.Cluster{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if err := answer(obj); err != nil {
					return err
				}
				return c.Create(ctx, obj, opts...)
			},
			Patch: func(
				ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption,
			) error {
				if err := answer(obj); err != nil {
					return err
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
			Apply: func(
				ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption,
			) error {
				// The fake does not serve an apply with a UID, and none of these tests needs its result.
				return answer(obj)
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if err := answer(obj); err != nil {
					return err
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).Build()
	return &Reconciler{Client: c, APIReader: c, Scheme: c.Scheme(), clock: w.clock}, c
}

// round runs one round of the Cluster object as it is stored, and returns its condition Ready and its error.
func (w *rejectingWorld) round(r *Reconciler, c client.Client) (*metav1.Condition, error) {
	w.t.Helper()
	var cluster kubernetesimalv1alpha1.Cluster
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(w.cluster), &cluster); err != nil {
		w.t.Fatal(err)
	}
	status, err := r.doReconcile(context.Background(), &cluster)
	cluster.Status = *status
	if err := c.Status().Update(context.Background(), &cluster); err != nil {
		w.t.Fatal(err)
	}
	return conditionOf(status, kubernetesimalv1alpha1.ClusterConditionTypeReady), err
}

func invalidAnswer(text string) func() error {
	return func() error { return answer(422, text) }
}

func TestOrderOfRejections(t *testing.T) {
	for _, tc := range []struct {
		name     string
		removed  []string
		refused  []string
		wantName string
	}{
		{"[CLUSTER-130] the Etcd object comes first", nil,
			[]string{"NodePool web-a", "ControlPlane web", "Etcd web"}, "update of the Etcd object web"},
		{"[CLUSTER-130] the ControlPlane object comes before the node pools", nil,
			[]string{"NodePool web-a", "ControlPlane web"}, "update of the ControlPlane object web"},
		{"[CLUSTER-130] the node pools come in the order of spec.nodePools", nil,
			[]string{"NodePool web-b", "NodePool web-a"}, "update of the NodePool object web-a"},
		{"[CLUSTER-130] a declared node pool comes before one that is not declared", []string{"0"},
			[]string{"NodePool web-0", "NodePool web-b"}, "update of the NodePool object web-b"},
		{"[CLUSTER-130] the node pools that are not declared come in the byte order of their names",
			[]string{"z", "c"}, []string{"NodePool web-z", "NodePool web-c"}, "delete of the NodePool object web-c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRejectingWorld(t).withRemovedPools(tc.removed...)
			for _, key := range tc.refused {
				w.refuse[key] = invalidAnswer("refused " + key)
			}
			r, c := w.reconciler()
			ready, err := w.round(r, c)
			if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "ChildWriteRejected" ||
				!strings.Contains(ready.Message, tc.wantName) {
				t.Fatalf("Ready = %+v, want ChildWriteRejected about the %s", ready, tc.wantName)
			}
			if !controllererrors.ShouldRequeue(err) || controllererrors.GetDelay(err) > 30*time.Second {
				t.Errorf("[CLUSTER-134] the round returned %v, want a requeue within 30 seconds", err)
			}
		})
	}
}

func TestRejectedCreationHoldsTheChildrenThatNeedIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refused string
		created []string
	}{
		{"[CLUSTER-133] no ControlPlane and no NodePool object while the creation of the Etcd object is rejected",
			"Etcd web", nil},
		{"[CLUSTER-133] no NodePool object while the creation of the ControlPlane object is rejected",
			"ControlPlane web", []string{"Etcd web"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRejectingWorld(t)
			w.objects = w.objects[:1]
			w.refuse[tc.refused] = invalidAnswer("refused")
			r, c := w.reconciler()
			ready, _ := w.round(r, c)
			if ready == nil || ready.Reason != "ChildWriteRejected" ||
				!strings.Contains(ready.Message, "create of the "+strings.Replace(tc.refused, " ", " object ", 1)) {
				t.Fatalf("[CLUSTER-130] Ready = %+v, want ChildWriteRejected about the create of the %s", ready,
					tc.refused)
			}
			for _, key := range []string{"ControlPlane web", "NodePool web-a", "NodePool web-b"} {
				if key == tc.refused || contains(tc.created, key) {
					continue
				}
				if w.sent[key] != 0 {
					t.Errorf("the %s was created", key)
				}
			}
		})
	}
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

func TestRejectedUpdateLeavesTheOtherChildren(t *testing.T) {
	w := newRejectingWorld(t)
	w.refuse["Etcd web"] = invalidAnswer("refused")
	r, c := w.reconciler()
	_, _ = w.round(r, c)
	for _, key := range []string{"ControlPlane web", "NodePool web-a", "NodePool web-b"} {
		if w.sent[key] != 1 {
			t.Errorf("[CLUSTER-133] the %s was written %d times, want once", key, w.sent[key])
		}
	}
}

func TestRejectedWriteIsSentNoMoreOftenThanOnceInTenSeconds(t *testing.T) {
	attempt := 0
	w := newRejectingWorld(t)
	w.refuse["Etcd web"] = func() error {
		attempt++
		return answer(422, fmt.Sprintf("refused at attempt %d", attempt))
	}
	r, c := w.reconciler()

	ready, _ := w.round(r, c)
	if ready.Reason != "ChildWriteRejected" || w.sent["Etcd web"] != 1 {
		t.Fatalf("Ready = %+v after %d writes", ready, w.sent["Etcd web"])
	}
	first := ready.Message

	w.clock.SetTime(w.clock.Now().Add(9 * time.Second))
	ready, err := w.round(r, c)
	if w.sent["Etcd web"] != 1 {
		t.Errorf("[CLUSTER-134] the write was sent again after 9 seconds without a change")
	}
	if ready.Reason != "ChildWriteRejected" || ready.Message != first {
		t.Errorf("[CLUSTER-134] Ready = %+v, want the remembered rejection %q", ready, first)
	}
	if !controllererrors.ShouldRequeue(err) || controllererrors.GetDelay(err) > 30*time.Second {
		t.Errorf("[CLUSTER-134] a round that does not send returned %v, want a requeue within 30 seconds", err)
	}

	w.clock.SetTime(w.clock.Now().Add(2 * time.Second))
	ready, _ = w.round(r, c)
	if w.sent["Etcd web"] != 2 {
		t.Errorf("[CLUSTER-134] the write was not sent again after 11 seconds")
	}
	if !strings.Contains(ready.Message, "refused at attempt 2") {
		t.Errorf("[CLUSTER-131] Ready = %+v, want the text of the latest attempt", ready)
	}

	// A change of the spec of the Cluster object that changes the child is sent at once.
	w.clock.SetTime(w.clock.Now().Add(time.Second))
	var cluster kubernetesimalv1alpha1.Cluster
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(w.cluster), &cluster); err != nil {
		t.Fatal(err)
	}
	cluster.Spec.Etcd.Replicas = ptr.To[int32](3)
	cluster.Generation++
	if err := c.Update(context.Background(), &cluster); err != nil {
		t.Fatal(err)
	}
	_, _ = w.round(r, c)
	if w.sent["Etcd web"] != 3 {
		t.Errorf("[CLUSTER-134] the write was not sent at once after a change of the Cluster object")
	}

	// A change of the spec of the child is sent at once.
	w.clock.SetTime(w.clock.Now().Add(time.Second))
	var etcd kubernetesimalv1alpha1.Etcd
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(w.cluster), &etcd); err != nil {
		t.Fatal(err)
	}
	etcd.Spec.Replicas = ptr.To[int32](7)
	etcd.Generation++
	if err := c.Update(context.Background(), &etcd); err != nil {
		t.Fatal(err)
	}
	_, _ = w.round(r, c)
	if w.sent["Etcd web"] != 4 {
		t.Errorf("[CLUSTER-134] the write was not sent at once after a change of the child")
	}

	// A change of the status of the child is no change of its spec.
	w.clock.SetTime(w.clock.Now().Add(time.Second))
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(w.cluster), &etcd); err != nil {
		t.Fatal(err)
	}
	etcd.Status.Conditions = []metav1.Condition{trueCondition(kubernetesimalv1alpha1.EtcdConditionTypeReady)}
	if err := c.Update(context.Background(), &etcd); err != nil {
		t.Fatal(err)
	}
	_, _ = w.round(r, c)
	if w.sent["Etcd web"] != 4 {
		t.Errorf("[CLUSTER-134] the write was sent again after a change of the status of the child")
	}
}

func TestRejectionLastsThroughAFailureForAWhile(t *testing.T) {
	failing := false
	w := newRejectingWorld(t)
	w.refuse["Etcd web"] = func() error {
		if failing {
			return apierrors.NewInternalError(errInjected)
		}
		return answer(422, "refused")
	}
	r, c := w.reconciler()
	rejected, _ := w.round(r, c)
	if rejected.Reason != "ChildWriteRejected" {
		t.Fatalf("Ready = %+v", rejected)
	}

	failing = true
	w.clock.SetTime(w.clock.Now().Add(11 * time.Second))
	ready, err := w.round(r, c)
	if w.sent["Etcd web"] != 2 {
		t.Fatalf("the write was not sent again")
	}
	if ready.Reason != "ChildWriteRejected" || ready.Message != rejected.Message {
		t.Errorf("[CLUSTER-135] Ready = %+v after a failure for a while, want it as it was: %+v", ready, rejected)
	}
	if err == nil || controllererrors.ShouldRequeue(err) {
		t.Errorf("[CLUSTER-120] the round returned %v, want the failure", err)
	}

	// The operator restarts: the status is the memory.
	r, c = w.reconcilerOn(c)
	w.clock.SetTime(w.clock.Now().Add(time.Second))
	ready, _ = w.round(r, c)
	if ready.Reason != "ChildWriteRejected" || ready.Message != rejected.Message {
		t.Errorf("[CLUSTER-135] Ready = %+v after a restart and a failure for a while, want it as it was", ready)
	}

	w.refuse["Etcd web"] = nil
	w.clock.SetTime(w.clock.Now().Add(11 * time.Second))
	ready, err = w.round(r, c)
	if ready.Reason == "ChildWriteRejected" {
		t.Errorf("[CLUSTER-135] Ready = %+v after the write succeeded", ready)
	}
	if err != nil {
		t.Errorf("the round returned %v", err)
	}
}

// reconcilerOn returns a new reconciler on the client of an earlier one, as after a restart of the operator.
func (w *rejectingWorld) reconcilerOn(c client.Client) (*Reconciler, client.Client) {
	return &Reconciler{Client: c, APIReader: c, Scheme: c.Scheme(), clock: w.clock}, c
}

func TestRejectionEndsWhenTheWriteIsNoLongerNeeded(t *testing.T) {
	w := newRejectingWorld(t)
	w.refuse["Etcd web"] = invalidAnswer("refused")
	r, c := w.reconciler()
	if ready, _ := w.round(r, c); ready.Reason != "ChildWriteRejected" {
		t.Fatalf("Ready = %+v", ready)
	}
	// The child comes to match the Cluster object, such as when the Cluster object is changed back.
	var etcd kubernetesimalv1alpha1.Etcd
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(w.cluster), &etcd); err != nil {
		t.Fatal(err)
	}
	etcd.Spec = Etcd(w.cluster).Spec
	if err := c.Update(context.Background(), &etcd); err != nil {
		t.Fatal(err)
	}
	ready, _ := w.round(r, c)
	if ready.Reason == "ChildWriteRejected" {
		t.Errorf("[CLUSTER-135] Ready = %+v after the write is no longer needed", ready)
	}
}

func TestFailureForAWhileIsNotARejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"[CLUSTER-136] 500", apierrors.NewInternalError(errInjected)},
		{"[CLUSTER-136] 409", apierrors.NewConflict(groupResource, "web", errInjected)},
		{"[CLUSTER-136] no answer", errInjected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRejectingWorld(t)
			w.refuse["Etcd web"] = func() error { return tc.err }
			r, c := w.reconciler()
			ready, err := w.round(r, c)
			if ready.Reason == "ChildWriteRejected" {
				t.Errorf("Ready = %+v", ready)
			}
			if err == nil {
				t.Errorf("[CLUSTER-120] the round returned no error")
			}
		})
	}
}

func TestRejectionEvent(t *testing.T) {
	w := newRejectingWorld(t)
	recorder := events.NewFakeRecorder(10)
	r := &Reconciler{Recorder: recorder}
	etcd := newRejection("update", "Etcd", "web", answer(422, "refused one"))
	recorded := func() []string {
		var got []string
		for {
			select {
			case e := <-recorder.Events:
				got = append(got, e)
			default:
				return got
			}
		}
	}

	r.recordRejection(w.cluster, etcd)
	got := recorded()
	if len(got) != 1 || !strings.Contains(got[0], "Warning ChildWriteRejected") ||
		!strings.Contains(got[0], "update") || !strings.Contains(got[0], "Etcd") ||
		!strings.Contains(got[0], "web") || !strings.Contains(got[0], "refused one") {
		t.Fatalf("[CLUSTER-132] events %v, want one about the update of the Etcd object web", got)
	}

	r.recordRejection(w.cluster, newRejection("update", "Etcd", "web", answer(422, "refused two")))
	if got := recorded(); len(got) != 0 {
		t.Errorf("[CLUSTER-132] events %v while the same write stays rejected with another text", got)
	}

	r.recordRejection(w.cluster, newRejection("create", "NodePool", "web-a", answer(403, "quota")))
	if got := recorded(); len(got) != 1 || !strings.Contains(got[0], "NodePool") {
		t.Errorf("[CLUSTER-132] events %v, want one when another write comes first", got)
	}

	r.recordRejection(w.cluster, nil)
	if got := recorded(); len(got) != 0 {
		t.Errorf("[CLUSTER-135] events %v at the end of the rejection", got)
	}
	r.recordRejection(w.cluster, newRejection("create", "NodePool", "web-a", answer(403, "quota")))
	if got := recorded(); len(got) != 1 {
		t.Errorf("[CLUSTER-132] events %v, want one when the write comes to be rejected again", got)
	}
}

func TestResultRequeuesEveryRequeueError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want time.Duration
	}{
		{"[CLUSTER-136] a conflict without a delay is tried again", controllererrors.NewRequeueError("conflict"),
			requeueDelay},
		{"[CLUSTER-136] a conflict joined with a failure for a while is tried again",
			errors.Join(controllererrors.NewRequeueError("conflict"), errInjected), requeueDelay},
		{"[CLUSTER-134] a rejection is tried again after its delay",
			controllererrors.NewRequeueError("rejected").WithDelay(rejectionDelay), rejectionDelay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := result(context.Background(), tc.err)
			if err != nil || got.RequeueAfter != tc.want {
				t.Errorf("result(%v) = %+v, %v, want a requeue after %s", tc.err, got, err, tc.want)
			}
		})
	}
}
