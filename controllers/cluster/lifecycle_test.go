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
	"reflect"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim the rows Deleting, EtcdLost, and ControlPlaneLost of the tables of CLUSTER-071 and
// CLUSTER-072 and their order among the other rows, status.initialization (CLUSTER-062), the reading of a child that
// the cache does not show yet (CLUSTER-061), and the deletes of a round of a Cluster object that is being deleted
// (CLUSTER-090, CLUSTER-091, CLUSTER-095). The envtests of test/envtest/clusters show them end to end.

// lostChildren returns readyChildren with both the Etcd and the ControlPlane object recorded as created, and a change.
func lostChildren(change func(*children)) func() children {
	return func() children {
		c := readyChildren()
		c.etcdCreated, c.controlPlaneCreated = true, true
		change(&c)
		return c
	}
}

func TestLostAndDeletingRowsOfAvailable(t *testing.T) {
	for _, tc := range []conditionCase{
		{"[CLUSTER-071] Deleting while the Cluster object is being deleted, before every other row",
			lostChildren(func(c *children) {
				c.deleting = true
				c.etcd = missing(etcdObject())
				c.left = []string{"ControlPlane web"}
			}), metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-071] [CLUSTER-061] EtcdLost while the Etcd object that existed is gone",
			lostChildren(func(c *children) { c.etcd = missing(etcdObject()) }),
			metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-071] [CLUSTER-061] EtcdLost while the Etcd object that existed is not owned",
			lostChildren(func(c *children) { c.etcd = notOwned(etcdObject()) }),
			metav1.ConditionFalse, "EtcdLost",
			"The Etcd object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-071] [CLUSTER-061] EtcdLost while the Etcd object is being deleted and the Cluster object is not",
			lostChildren(func(c *children) { deleting(c.etcd) }),
			metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-071] EtcdLost comes before ControlPlaneLost",
			lostChildren(func(c *children) {
				c.etcd = missing(etcdObject())
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-071] [CLUSTER-061] ControlPlaneLost while the ControlPlane object that existed is gone",
			lostChildren(func(c *children) { c.controlPlane = missing(controlPlaneObject()) }),
			metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it does not exist anymore."},
		{"[CLUSTER-071] ControlPlaneLost comes before ControlPlaneAvailable while the lost object still says Available",
			lostChildren(func(c *children) { deleting(c.controlPlane) }),
			metav1.ConditionFalse, "ControlPlaneLost", "The ControlPlane object web is lost: it is being deleted."},
		{"[CLUSTER-061] an Etcd object that never existed is not lost", func() children {
			c := readyChildren()
			c.etcd = missing(etcdObject())
			return c
		}, metav1.ConditionTrue, "ControlPlaneAvailable", "The API server of the cluster answers."},
		{"[CLUSTER-061] a ControlPlane object that never existed is not lost", func() children {
			c := readyChildren()
			c.controlPlane = missing(controlPlaneObject())
			return c
		}, metav1.ConditionFalse, "ControlPlaneNotAvailable", "The ControlPlane object web does not exist yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, availableCondition(tc.children()), "Available", tc)
		})
	}
}

func TestLostAndDeletingRowsOfReady(t *testing.T) {
	for _, tc := range []conditionCase{
		{"[CLUSTER-072] [CLUSTER-092] Deleting names every child that is left, before every other row",
			lostChildren(func(c *children) {
				c.deleting = true
				c.etcd = missing(etcdObject())
				c.left = []string{"ControlPlane web", "NodePool web-a", "NodePool web-old"}
			}), metav1.ConditionFalse, "Deleting",
			"The Cluster object is being deleted, and these children are left: ControlPlane web, NodePool web-a, " +
				"NodePool web-old."},
		{"[CLUSTER-072] [CLUSTER-092] Deleting once no child is left",
			lostChildren(func(c *children) { c.deleting = true }), metav1.ConditionFalse, "Deleting",
			"The Cluster object is being deleted, and no child is left."},
		{"[CLUSTER-072] [CLUSTER-061] EtcdLost while the Etcd object that existed is gone",
			lostChildren(func(c *children) { c.etcd = missing(etcdObject()) }),
			metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-072] [CLUSTER-061] EtcdLost while the Etcd object that existed is not owned",
			lostChildren(func(c *children) { c.etcd = notOwned(etcdObject()) }),
			metav1.ConditionFalse, "EtcdLost",
			"The Etcd object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-072] EtcdLost comes before ControlPlaneLost",
			lostChildren(func(c *children) {
				deleting(c.etcd)
				c.controlPlane = notOwned(controlPlaneObject())
			}), metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-072] [CLUSTER-061] ControlPlaneLost while the ControlPlane object that existed is not owned",
			lostChildren(func(c *children) { c.controlPlane = notOwned(controlPlaneObject()) }),
			metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-072] ControlPlaneLost comes before EtcdNotReady",
			lostChildren(func(c *children) {
				c.etcd = owned(etcdObject(), condition(kubernetesimalv1alpha1.EtcdConditionTypeReady,
					metav1.ConditionFalse, "NoQuorum", statusTestGeneration))
				c.controlPlane = missing(controlPlaneObject())
			}), metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it does not exist anymore."},
		{"[CLUSTER-072] [CLUSTER-061] an Etcd object that never existed is not lost", func() children {
			c := readyChildren()
			c.etcd = missing(etcdObject())
			return c
		}, metav1.ConditionFalse, "EtcdNotReady", "The Etcd object web does not exist yet."},
		{"[CLUSTER-072] ClusterReady with both objects recorded as created and present",
			lostChildren(func(*children) {}), metav1.ConditionTrue, "ClusterReady",
			"The cluster is as the Cluster object describes it."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, readyCondition(tc.children()), "Ready", tc)
		})
	}
}

func TestInitialization(t *testing.T) {
	created := &kubernetesimalv1alpha1.ClusterInitializationStatus{EtcdCreated: ptr.To(true), ControlPlaneCreated: ptr.To(true)}
	for _, tc := range []struct {
		name         string
		read         *kubernetesimalv1alpha1.ClusterInitializationStatus
		etcd         *expected
		controlPlane *expected
		want         *kubernetesimalv1alpha1.ClusterInitializationStatus
	}{
		{"[CLUSTER-062] absent while neither object has existed", nil, missing(etcdObject()),
			missing(controlPlaneObject()), nil},
		{"[CLUSTER-062] true for an owned object, also one that is being deleted", nil, owned(etcdObject()),
			deleting(owned(controlPlaneObject())), created},
		{"[CLUSTER-062] not set for an object that is not owned", nil, notOwned(etcdObject()),
			owned(controlPlaneObject()),
			&kubernetesimalv1alpha1.ClusterInitializationStatus{ControlPlaneCreated: ptr.To(true)}},
		{"[CLUSTER-062] never cleared once read as true", created, missing(etcdObject()),
			notOwned(controlPlaneObject()), created},
		{"[CLUSTER-062] a field read as false is taken for absent", &kubernetesimalv1alpha1.ClusterInitializationStatus{
			EtcdCreated: ptr.To(false)}, missing(etcdObject()), missing(controlPlaneObject()), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := initializationOf(tc.read, tc.etcd, tc.controlPlane)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("initializationOf = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// controlledBy sets a controller reference to the Cluster object of the tests on obj.
func controlledBy(obj client.Object, cluster *kubernetesimalv1alpha1.Cluster) client.Object {
	obj.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name,
		UID: cluster.UID, Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
	}})
	return obj
}

func withUID(obj client.Object, uid string) client.Object {
	obj.SetUID(k8stypes.UID(uid))
	return obj
}

func TestFindReadsTheAPIServerWhenTheCacheDoesNotShowAChild(t *testing.T) {
	cluster := testCluster()
	for _, tc := range []struct {
		name    string
		inAPI   []client.Object
		wantArg childState
	}{
		{"[CLUSTER-061] a child that the cache does not show yet and the API server has is owned, not lost",
			[]client.Object{controlledBy(Etcd(cluster), cluster)}, childOwned},
		{"[CLUSTER-061] a child that neither shows is missing", nil, childMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
			api := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(tc.inAPI...).Build()
			r := &Reconciler{Client: cache, APIReader: api, Scheme: cache.Scheme()}
			e := &expected{kind: "Etcd", object: Etcd(cluster)}
			if err := r.find(context.Background(), cluster, e); err != nil {
				t.Fatal(err)
			}
			if e.state != tc.wantArg {
				t.Errorf("state = %v, want %v", e.state, tc.wantArg)
			}
		})
	}
}

func TestRoundReadsTheRecordFromTheAPIServerBeforeItCreatesAChild(t *testing.T) {
	// The cache holds the Cluster object from before the write of the status that recorded both children as
	// created, and neither child exists anymore. Only the API server has the record.
	cached := testCluster()
	cached.Finalizers = []string{"kubernetesimal.kkohtaka.org/finalizer"}
	stored := cached.DeepCopy()
	stored.Status.Initialization = &kubernetesimalv1alpha1.ClusterInitializationStatus{
		EtcdCreated: ptr.To(true), ControlPlaneCreated: ptr.To(true),
	}
	var created []string
	cache := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(cached).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				created = append(created, reflect.TypeOf(obj).Elem().Name()+" "+obj.GetName())
				return c.Create(ctx, obj, opts...)
			},
		}).Build()
	api := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(stored).Build()
	r := &Reconciler{Client: cache, APIReader: api, Scheme: cache.Scheme()}

	status, err := r.doReconcile(context.Background(), cached)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 0 {
		t.Errorf("[CLUSTER-061] created %v, want no child: both are lost", created)
	}
	if got := status.Initialization; got == nil || !ptr.Deref(got.EtcdCreated, false) ||
		!ptr.Deref(got.ControlPlaneCreated, false) {
		t.Errorf("[CLUSTER-062] status.initialization = %+v, want both created", got)
	}
	available := conditionOf(status, kubernetesimalv1alpha1.ClusterConditionTypeAvailable)
	if available == nil || available.Reason != kubernetesimalv1alpha1.ClusterReasonEtcdLost {
		t.Errorf("[CLUSTER-071] Available = %+v, want the reason EtcdLost", available)
	}
}

// deletedCluster returns the Cluster object of the tests as being deleted, with the finalizer of the operator.
func deletedCluster() *kubernetesimalv1alpha1.Cluster {
	cluster := testCluster()
	now := metav1.Now()
	cluster.DeletionTimestamp = &now
	cluster.Finalizers = []string{"kubernetesimal.kkohtaka.org/finalizer"}
	return cluster
}

// deleteCall is a delete that the controller sent: the kind and the name of the object, and the UID of the
// precondition, "" when it had none.
type deleteCall struct {
	kind, name, uid string
}

// recordingDeletes returns interceptor functions that record each delete, and lets it through.
func recordingDeletes(calls *[]deleteCall) interceptor.Funcs {
	return interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := &client.DeleteOptions{}
			options.ApplyOptions(opts)
			uid := ""
			if options.Preconditions != nil && options.Preconditions.UID != nil {
				uid = string(*options.Preconditions.UID)
			}
			kind := reflect.TypeOf(obj).Elem().Name()
			*calls = append(*calls, deleteCall{kind, obj.GetName(), uid})
			return c.Delete(ctx, obj, opts...)
		},
	}
}

func TestFinalizeDeletesTheOwnedChildrenWithTheirUIDs(t *testing.T) {
	cluster := deletedCluster()
	beingDeleted := withUID(controlledBy(poolObject("web-going"), cluster), "uid-going")
	beingDeleted.SetFinalizers([]string{"test/hold"})
	now := metav1.Now()
	beingDeleted.SetDeletionTimestamp(&now)
	objects := []client.Object{
		cluster,
		withUID(controlledBy(Etcd(cluster), cluster), "uid-etcd"),
		withUID(controlledBy(ControlPlane(cluster), cluster), "uid-cp"),
		withUID(controlledBy(NodePool(cluster, &cluster.Spec.NodePools[0]), cluster), "uid-workers"),
		withUID(controlledBy(poolObject("web-old"), cluster), "uid-old"),
		beingDeleted,
		withUID(poolObject("web-mine"), "uid-mine"), // a NodePool object of a user (CLUSTER-077)
	}
	var calls []deleteCall
	api := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objects...).
		WithInterceptorFuncs(recordingDeletes(&calls)).Build()
	r := &Reconciler{Client: api, APIReader: api, Scheme: api.Scheme()}

	status, err := r.finalize(context.Background(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	want := []deleteCall{
		{"ControlPlane", "web", "uid-cp"},
		{"Etcd", "web", "uid-etcd"},
		{"NodePool", "web-old", "uid-old"},
		{"NodePool", "web-workers", "uid-workers"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("[CLUSTER-090] [CLUSTER-091] [CLUSTER-095] deletes = %v, want %v", calls, want)
	}
	ready := conditionOf(status, kubernetesimalv1alpha1.ClusterConditionTypeReady)
	if ready == nil || ready.Reason != "Deleting" || ready.Message != "The Cluster object is being deleted, and "+
		"these children are left: NodePool web-going." {
		t.Errorf("[CLUSTER-092] Ready = %+v", ready)
	}
}

func TestFinalizeDeletesAChildThatOnlyTheAPIServerShows(t *testing.T) {
	cluster := deletedCluster()
	var calls []deleteCall
	// The ControlPlane object has a finalizer of its layer, so that it is still there after the delete.
	controlPlane := withUID(controlledBy(ControlPlane(cluster), cluster), "uid-cp")
	controlPlane.SetFinalizers([]string{"kubernetesimal.kkohtaka.org/finalizer"})
	api := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(cluster, controlPlane).
		WithInterceptorFuncs(recordingDeletes(&calls)).Build()
	// The client of the controller reads from a cache that does not show the child, and sends its writes, such as
	// the delete, to the API server.
	cache := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(cluster).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, _ client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				return api.Delete(ctx, obj, opts...)
			},
		}).Build()
	r := &Reconciler{Client: cache, APIReader: api, Scheme: api.Scheme()}

	if _, err := r.finalize(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}
	if want := []deleteCall{{"ControlPlane", "web", "uid-cp"}}; !reflect.DeepEqual(calls, want) {
		t.Errorf("[CLUSTER-090] deletes = %v, want %v", calls, want)
	}
	var current kubernetesimalv1alpha1.Cluster
	if err := cache.Get(context.Background(), client.ObjectKeyFromObject(cluster), &current); err != nil {
		t.Fatal(err)
	}
	if len(current.Finalizers) == 0 {
		t.Error("[CLUSTER-090] the finalizer was removed while a child exists")
	}
}

func TestFinalizeRemovesTheFinalizerOnceNoChildIsLeft(t *testing.T) {
	cluster := deletedCluster()
	stranger := withUID(Etcd(cluster), "uid-stranger") // an object with an expected name that is not owned
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(cluster, stranger).Build()
	r := &Reconciler{Client: c, APIReader: c, Scheme: c.Scheme()}

	if _, err := r.finalize(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}
	var current kubernetesimalv1alpha1.Cluster
	err := c.Get(context.Background(), client.ObjectKeyFromObject(cluster), &current)
	if err == nil && len(current.Finalizers) > 0 {
		t.Error("[CLUSTER-090] [CLUSTER-095] the finalizer stays while only a stranger is left")
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stranger), &kubernetesimalv1alpha1.Etcd{}); err != nil {
		t.Errorf("[CLUSTER-095] the stranger is gone: %v", err)
	}
}

func conditionOf(status *kubernetesimalv1alpha1.ClusterStatus, conditionType string) *metav1.Condition {
	for i := range status.Conditions {
		if status.Conditions[i].Type == conditionType {
			return &status.Conditions[i]
		}
	}
	return nil
}
