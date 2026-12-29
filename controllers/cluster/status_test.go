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
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim the rows of the tables of CLUSTER-071 and CLUSTER-072, and the messages of CLUSTER-073, on
// the pure functions of status.go. The rows of EtcdLost, ControlPlaneLost, and Deleting come with #653.

const statusTestGeneration = 4

// condition returns a condition of a child with a status, a reason, and the generation it observed.
func condition(conditionType string, status metav1.ConditionStatus, reason string, observed int64) metav1.Condition {
	return metav1.Condition{
		Type: conditionType, Status: status, Reason: reason, ObservedGeneration: observed,
		Message: "a message of the child that changes " + reason,
	}
}

func trueCondition(conditionType string) metav1.Condition {
	return condition(conditionType, metav1.ConditionTrue, "Ready", statusTestGeneration)
}

// owned returns a child that exists and is owned, of the generation of the tests, with conditions.
func owned(obj client.Object, conditions ...metav1.Condition) *expected {
	obj.SetGeneration(statusTestGeneration)
	switch o := obj.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		o.Status.Conditions = conditions
	case *kubernetesimalv1alpha1.ControlPlane:
		o.Status.Conditions = conditions
	case *kubernetesimalv1alpha1.NodePool:
		o.Status.Conditions = conditions
	}
	return &expected{kind: kindOf(obj), object: obj, state: childOwned, existing: obj}
}

func kindOf(obj client.Object) string {
	switch obj.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		return "Etcd"
	case *kubernetesimalv1alpha1.ControlPlane:
		return "ControlPlane"
	}
	return "NodePool"
}

func missing(obj client.Object) *expected {
	return &expected{kind: kindOf(obj), object: obj, state: childMissing}
}

func notOwned(obj client.Object) *expected {
	return &expected{kind: kindOf(obj), object: obj, state: childNotOwned, existing: obj}
}

func deleting(e *expected) *expected {
	now := metav1.Now()
	e.existing.SetDeletionTimestamp(&now)
	return e
}

func etcdObject() client.Object {
	return &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"}}
}

func controlPlaneObject() client.Object {
	return &kubernetesimalv1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"}}
}

func poolObject(name string) client.Object {
	return &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
}

// readyChildren returns the children of a cluster with the pools a and b, all of them ready and current.
func readyChildren() children {
	return children{
		etcd: owned(etcdObject(), trueCondition(kubernetesimalv1alpha1.EtcdConditionTypeReady)),
		controlPlane: owned(controlPlaneObject(),
			trueCondition(kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable),
			trueCondition(kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady),
			trueCondition(kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady)),
		pools: []*expected{
			owned(poolObject("web-a"), trueCondition(kubernetesimalv1alpha1.NodePoolConditionTypeReady)),
			owned(poolObject("web-b"), trueCondition(kubernetesimalv1alpha1.NodePoolConditionTypeReady)),
		},
	}
}

// withControlPlaneCondition replaces a condition of the ControlPlane object of children.
func withControlPlaneCondition(c children, cond metav1.Condition) children {
	cp := c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane)
	for i := range cp.Status.Conditions {
		if cp.Status.Conditions[i].Type == cond.Type {
			cp.Status.Conditions[i] = cond
			return c
		}
	}
	cp.Status.Conditions = append(cp.Status.Conditions, cond)
	return c
}

func withoutControlPlaneCondition(c children, conditionType string) children {
	cp := c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane)
	var kept []metav1.Condition
	for _, cond := range cp.Status.Conditions {
		if cond.Type != conditionType {
			kept = append(kept, cond)
		}
	}
	cp.Status.Conditions = kept
	return c
}

type conditionCase struct {
	name     string
	children func() children
	status   metav1.ConditionStatus
	reason   string
	message  string
}

func checkCondition(t *testing.T, got metav1.Condition, conditionType string, tc conditionCase) {
	t.Helper()
	if got.Type != conditionType || got.Status != tc.status || got.Reason != tc.reason || got.Message != tc.message {
		t.Errorf("got %s %s %s %q, want %s %s %s %q", got.Type, got.Status, got.Reason, got.Message,
			conditionType, tc.status, tc.reason, tc.message)
	}
}

func TestAvailableCondition(t *testing.T) {
	available := kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable
	for _, tc := range []conditionCase{
		{"[CLUSTER-071] ControlPlaneAvailable while the condition Available of the ControlPlane object is true",
			readyChildren, metav1.ConditionTrue, "ControlPlaneAvailable", "The API server of the cluster answers."},
		{"[CLUSTER-071] ControlPlaneAvailable also while the condition is not current", func() children {
			return withControlPlaneCondition(readyChildren(),
				condition(available, metav1.ConditionTrue, "APIServerReady", 1))
		}, metav1.ConditionTrue, "ControlPlaneAvailable", "The API server of the cluster answers."},
		{"[CLUSTER-071] [CLUSTER-073] ControlPlaneNotAvailable with the reason of the child", func() children {
			return withControlPlaneCondition(readyChildren(),
				condition(available, metav1.ConditionFalse, "APIServerNotReady", statusTestGeneration))
		}, metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The condition Available of the ControlPlane object web is False with the reason APIServerNotReady."},
		{"[CLUSTER-071] [CLUSTER-073] ControlPlaneNotAvailable while the ControlPlane object does not exist",
			func() children {
				c := readyChildren()
				c.controlPlane = missing(controlPlaneObject())
				return c
			}, metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The ControlPlane object web does not exist yet."},
		{"[CLUSTER-071] [CLUSTER-073] ControlPlaneNotAvailable while the ControlPlane object is not owned",
			func() children {
				c := readyChildren()
				c.controlPlane = notOwned(controlPlaneObject())
				return c
			}, metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The ControlPlane object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-071] [CLUSTER-073] ControlPlaneNotAvailable while the ControlPlane object is being deleted",
			func() children {
				c := readyChildren()
				deleting(c.controlPlane)
				return c
			}, metav1.ConditionFalse, "ControlPlaneNotAvailable", "The ControlPlane object web is being deleted."},
		{"[CLUSTER-071] [CLUSTER-073] ControlPlaneNotAvailable while the ControlPlane object has no condition " +
			"Available", func() children {
			return withoutControlPlaneCondition(readyChildren(), available)
		}, metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The ControlPlane object web has not reported on its latest spec yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, availableCondition(tc.children()), "Available", tc)
		})
	}
}

func TestReadyCondition(t *testing.T) {
	etcdReady := kubernetesimalv1alpha1.EtcdConditionTypeReady
	available := kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable
	addons := kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady
	tunnel := kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady
	poolReady := kubernetesimalv1alpha1.NodePoolConditionTypeReady
	noNodes := kubernetesimalv1alpha1.ControlPlaneReasonNoNodes
	withEtcd := func(e *expected) func() children {
		return func() children {
			c := readyChildren()
			c.etcd = e
			return c
		}
	}
	withPool := func(i int, e *expected) func() children {
		return func() children {
			c := readyChildren()
			c.pools[i] = e
			return c
		}
	}
	withCP := func(conds ...metav1.Condition) func() children {
		return func() children {
			c := readyChildren()
			for _, cond := range conds {
				c = withControlPlaneCondition(c, cond)
			}
			return c
		}
	}
	removed := func(name string, conds ...metav1.Condition) *kubernetesimalv1alpha1.NodePool {
		pool := poolObject(name).(*kubernetesimalv1alpha1.NodePool)
		now := metav1.Now()
		pool.DeletionTimestamp = &now
		pool.Status.Conditions = conds
		return pool
	}
	for _, tc := range []conditionCase{
		{"[CLUSTER-072] ClusterReady when no row above applies", readyChildren, metav1.ConditionTrue, "ClusterReady",
			"The cluster is as the Cluster object describes it."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the Etcd object does not exist",
			withEtcd(missing(etcdObject())), metav1.ConditionFalse, "EtcdNotReady",
			"The Etcd object web does not exist yet."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the Etcd object is not owned",
			withEtcd(notOwned(etcdObject())), metav1.ConditionFalse, "EtcdNotReady",
			"The Etcd object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the Etcd object is being deleted",
			withEtcd(deleting(owned(etcdObject(), trueCondition(etcdReady)))), metav1.ConditionFalse, "EtcdNotReady",
			"The Etcd object web is being deleted."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the condition Ready of the Etcd object is false",
			withEtcd(owned(etcdObject(),
				condition(etcdReady, metav1.ConditionFalse, "NoQuorum", statusTestGeneration))),
			metav1.ConditionFalse, "EtcdNotReady",
			"The condition Ready of the Etcd object web is False with the reason NoQuorum."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the condition Ready of the Etcd object is true and not " +
			"current", withEtcd(owned(etcdObject(), condition(etcdReady, metav1.ConditionTrue, "Ready", 3))),
			metav1.ConditionFalse, "EtcdNotReady", "The Etcd object web has not reported on its latest spec yet."},
		{"[CLUSTER-072] [CLUSTER-073] EtcdNotReady while the Etcd object has no condition Ready",
			withEtcd(owned(etcdObject())), metav1.ConditionFalse, "EtcdNotReady",
			"The Etcd object web has not reported on its latest spec yet."},
		{"[CLUSTER-072] [CLUSTER-073] ControlPlaneNotAvailable while the condition Available is false",
			withCP(condition(available, metav1.ConditionFalse, "APIServerNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The condition Available of the ControlPlane object web is False with the reason APIServerNotReady."},
		{"[CLUSTER-072] [CLUSTER-073] ControlPlaneNotAvailable while the condition Available is true and not " +
			"current", withCP(condition(available, metav1.ConditionTrue, "APIServerReady", 3)),
			metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-072] [CLUSTER-073] ControlPlaneNotAvailable while the ControlPlane object does not exist",
			func() children {
				c := readyChildren()
				c.controlPlane = missing(controlPlaneObject())
				return c
			}, metav1.ConditionFalse, "ControlPlaneNotAvailable", "The ControlPlane object web does not exist yet."},
		{"[CLUSTER-072] [CLUSTER-073] AddonsNotReady while the condition AddonsReady is false with another reason " +
			"than NoNodes", withCP(condition(addons, metav1.ConditionFalse, "ClusterDNSNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "AddonsNotReady",
			"The condition AddonsReady of the ControlPlane object web is False with the reason ClusterDNSNotReady."},
		{"[CLUSTER-072] [CLUSTER-073] AddonsNotReady while the condition AddonsReady is true and not current",
			withCP(condition(addons, metav1.ConditionTrue, "AddonsReady", 3)), metav1.ConditionFalse,
			"AddonsNotReady", "The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-072] [CLUSTER-073] AddonsNotReady while the ControlPlane object has no condition AddonsReady",
			func() children { return withoutControlPlaneCondition(readyChildren(), addons) },
			metav1.ConditionFalse, "AddonsNotReady",
			"The ControlPlane object web has not reported on its latest spec yet."},
		{"[CLUSTER-072] [CLUSTER-073] TunnelNotReady while the condition TunnelReady is false with another reason " +
			"than NoNodes", withCP(condition(tunnel, metav1.ConditionFalse, "AgentsNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "TunnelNotReady",
			"The condition TunnelReady of the ControlPlane object web is False with the reason AgentsNotReady."},
		{"[CLUSTER-072] AddonsNotReady comes before TunnelNotReady", withCP(
			condition(addons, metav1.ConditionFalse, "KubeProxyNotReady", statusTestGeneration),
			condition(tunnel, metav1.ConditionFalse, "AgentsNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "AddonsNotReady",
			"The condition AddonsReady of the ControlPlane object web is False with the reason KubeProxyNotReady."},
		{"[CLUSTER-072] TunnelNotReady comes before NoNodes of AddonsReady", withCP(
			condition(addons, metav1.ConditionFalse, noNodes, statusTestGeneration),
			condition(tunnel, metav1.ConditionFalse, "AgentsNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "TunnelNotReady",
			"The condition TunnelReady of the ControlPlane object web is False with the reason AgentsNotReady."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolNotReady while the NodePool object of an entry does not exist",
			withPool(1, missing(poolObject("web-b"))), metav1.ConditionFalse, "NodePoolNotReady",
			"The NodePool object web-b does not exist yet."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolNotReady while the NodePool object of an entry is not owned",
			withPool(1, notOwned(poolObject("web-b"))), metav1.ConditionFalse, "NodePoolNotReady",
			"The NodePool object web-b exists and is not owned by the Cluster object."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolNotReady while the NodePool object of an entry is being deleted",
			withPool(0, deleting(owned(poolObject("web-a"), trueCondition(poolReady)))), metav1.ConditionFalse,
			"NodePoolNotReady", "The NodePool object web-a is being deleted."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolNotReady while the condition Ready of a pool is false",
			withPool(1, owned(poolObject("web-b"),
				condition(poolReady, metav1.ConditionFalse, "ScalingUp", statusTestGeneration))),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-b is False with the reason ScalingUp."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolNotReady while the condition Ready of a pool is true and not current",
			withPool(1, owned(poolObject("web-b"), condition(poolReady, metav1.ConditionTrue, "NodesReady", 3))),
			metav1.ConditionFalse, "NodePoolNotReady",
			"The NodePool object web-b has not reported on its latest spec yet."},
		{"[CLUSTER-072] NodePoolNotReady is about the first such entry in the order of spec.nodePools",
			func() children {
				c := readyChildren()
				c.pools[0] = owned(poolObject("web-a"),
					condition(poolReady, metav1.ConditionFalse, "JoinFailed", statusTestGeneration))
				c.pools[1] = missing(poolObject("web-b"))
				return c
			}, metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-a is False with the reason JoinFailed."},
		{"[CLUSTER-072] NodePoolNotReady comes before NoNodes", func() children {
			c := withCP(condition(addons, metav1.ConditionFalse, noNodes, statusTestGeneration),
				condition(tunnel, metav1.ConditionFalse, noNodes, statusTestGeneration))()
			c.pools[0] = owned(poolObject("web-a"),
				condition(poolReady, metav1.ConditionFalse, "ScalingUp", statusTestGeneration))
			return c
		}, metav1.ConditionFalse, "NodePoolNotReady",
			"The condition Ready of the NodePool object web-a is False with the reason ScalingUp."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolBeingRemoved while a pool that is not declared still exists, about " +
			"the first in byte order, with the reason of its condition Ready", func() children {
			c := readyChildren()
			c.removed = []*kubernetesimalv1alpha1.NodePool{
				removed("web-old", condition(poolReady, metav1.ConditionFalse, "DrainBlocked", 2)),
				removed("web-older"),
			}
			return c
		}, metav1.ConditionFalse, "NodePoolBeingRemoved",
			"The NodePool object web-old is being removed, and its condition Ready is False with the reason " +
				"DrainBlocked."},
		{"[CLUSTER-072] [CLUSTER-073] NodePoolBeingRemoved names a pool without a condition Ready", func() children {
			c := readyChildren()
			c.removed = []*kubernetesimalv1alpha1.NodePool{removed("web-old")}
			return c
		}, metav1.ConditionFalse, "NodePoolBeingRemoved", "The NodePool object web-old is being removed."},
		{"[CLUSTER-072] NodePoolNotReady comes before NodePoolBeingRemoved", func() children {
			c := readyChildren()
			c.pools[1] = missing(poolObject("web-b"))
			c.removed = []*kubernetesimalv1alpha1.NodePool{removed("web-old")}
			return c
		}, metav1.ConditionFalse, "NodePoolNotReady", "The NodePool object web-b does not exist yet."},
		{"[CLUSTER-072] [CLUSTER-073] NoNodes while AddonsReady says NoNodes", withCP(
			condition(addons, metav1.ConditionFalse, noNodes, statusTestGeneration)),
			metav1.ConditionFalse, "NoNodes",
			"The condition AddonsReady of the ControlPlane object web is False with the reason NoNodes."},
		{"[CLUSTER-072] [CLUSTER-073] NoNodes while TunnelReady says NoNodes", withCP(
			condition(tunnel, metav1.ConditionFalse, noNodes, statusTestGeneration)),
			metav1.ConditionFalse, "NoNodes",
			"The condition TunnelReady of the ControlPlane object web is False with the reason NoNodes."},
		{"[CLUSTER-072] NoNodes comes after NodePoolBeingRemoved", func() children {
			c := withCP(condition(addons, metav1.ConditionFalse, noNodes, statusTestGeneration),
				condition(tunnel, metav1.ConditionFalse, noNodes, statusTestGeneration))()
			c.removed = []*kubernetesimalv1alpha1.NodePool{removed("web-old")}
			return c
		}, metav1.ConditionFalse, "NodePoolBeingRemoved", "The NodePool object web-old is being removed."},
		{"[CLUSTER-072] NoNodes for a cluster that declares no pool", func() children {
			c := withCP(condition(addons, metav1.ConditionFalse, noNodes, statusTestGeneration),
				condition(tunnel, metav1.ConditionFalse, noNodes, statusTestGeneration))()
			c.pools = nil
			return c
		}, metav1.ConditionFalse, "NoNodes",
			"The condition AddonsReady of the ControlPlane object web is False with the reason NoNodes."},
		{"[CLUSTER-072] EtcdNotReady comes before ControlPlaneNotAvailable", func() children {
			c := withCP(condition(available, metav1.ConditionFalse, "APIServerNotReady", statusTestGeneration))()
			c.etcd = missing(etcdObject())
			return c
		}, metav1.ConditionFalse, "EtcdNotReady", "The Etcd object web does not exist yet."},
		{"[CLUSTER-072] ControlPlaneNotAvailable comes before AddonsNotReady", withCP(
			condition(available, metav1.ConditionFalse, "APIServerNotReady", statusTestGeneration),
			condition(addons, metav1.ConditionFalse, "ClusterDNSNotReady", statusTestGeneration)),
			metav1.ConditionFalse, "ControlPlaneNotAvailable",
			"The condition Available of the ControlPlane object web is False with the reason APIServerNotReady."},
		{"[CLUSTER-072] TunnelNotReady comes before NodePoolNotReady", func() children {
			c := withCP(condition(tunnel, metav1.ConditionFalse, "AgentsNotReady", statusTestGeneration))()
			c.pools[0] = missing(poolObject("web-a"))
			return c
		}, metav1.ConditionFalse, "TunnelNotReady",
			"The condition TunnelReady of the ControlPlane object web is False with the reason AgentsNotReady."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, readyCondition(tc.children()), "Ready", tc)
		})
	}
}

// TestMessagesDoNotRepeatTheChild shows that the message of a condition of a Cluster object stays the same while the
// message of the condition of the child changes and its reason stays (CLUSTER-073).
func TestMessagesDoNotRepeatTheChild(t *testing.T) {
	build := func(message string) children {
		c := readyChildren()
		cond := condition(kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable, metav1.ConditionFalse,
			"APIServerNotReady", statusTestGeneration)
		cond.Message = message
		return withControlPlaneCondition(c, cond)
	}
	first, second := build("dial tcp 10.0.0.1:6443: i/o timeout"), build("dial tcp 10.0.0.1:6443: refused")
	if a, b := availableCondition(first), availableCondition(second); a.Message != b.Message {
		t.Errorf("[CLUSTER-073] the message of Available follows the child: %q, %q", a.Message, b.Message)
	}
	if a, b := readyCondition(first), readyCondition(second); a.Message != b.Message {
		t.Errorf("[CLUSTER-073] the message of Ready follows the child: %q, %q", a.Message, b.Message)
	}
}

func TestStatusFields(t *testing.T) {
	endpoint := &kubernetesimalv1alpha1.APIEndpoint{Host: "web-apiserver.default.svc", Port: 6443}
	withFields := func() *expected {
		e := owned(controlPlaneObject())
		cp := e.existing.(*kubernetesimalv1alpha1.ControlPlane)
		cp.Spec.ControlPlaneEndpoint = endpoint.DeepCopy()
		cp.Status.Version = ptr.To("v1.37.0")
		return e
	}
	for _, tc := range []struct {
		name         string
		controlPlane *expected
		endpoint     *kubernetesimalv1alpha1.APIEndpoint
		version      *string
	}{
		{"[CLUSTER-070] the endpoint and the version of an owned ControlPlane object", withFields(), endpoint,
			ptr.To("v1.37.0")},
		{"[CLUSTER-070] none of a ControlPlane object that does not have them", owned(controlPlaneObject()), nil, nil},
		{"[CLUSTER-070] none while the ControlPlane object does not exist", missing(controlPlaneObject()), nil, nil},
		{"[CLUSTER-070] none while the ControlPlane object is not owned", func() *expected {
			e := withFields()
			e.state = childNotOwned
			return e
		}(), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotEndpoint, gotVersion := statusFields(tc.controlPlane)
			if (gotEndpoint == nil) != (tc.endpoint == nil) || gotEndpoint != nil && *gotEndpoint != *tc.endpoint {
				t.Errorf("endpoint %v, want %v", gotEndpoint, tc.endpoint)
			}
			if (gotVersion == nil) != (tc.version == nil) || gotVersion != nil && *gotVersion != *tc.version {
				t.Errorf("version %v, want %v", gotVersion, tc.version)
			}
		})
	}
}

func TestRemovedPools(t *testing.T) {
	cluster := testCluster()
	controller := func(name string, uid string, isController bool) kubernetesimalv1alpha1.NodePool {
		return kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: name,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: kubernetesimalv1alpha1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name,
				UID: k8stypes.UID(uid), Controller: ptr.To(isController),
			}},
		}}
	}
	pools := []kubernetesimalv1alpha1.NodePool{
		controller("web-workers", string(cluster.UID), true),                    // declared
		controller("web-z", string(cluster.UID), true),                          // removed
		controller("web-b", string(cluster.UID), true),                          // removed
		controller("web-loose", string(cluster.UID), false),                     // not owned: no controller reference
		controller("web-x-q", "uid-other", true),                                // another Cluster object
		{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web-mine"}}, // a user's
	}
	var names []string
	for _, pool := range removedPools(cluster, pools) {
		names = append(names, pool.Name)
	}
	if len(names) != 2 || names[0] != "web-b" || names[1] != "web-z" {
		t.Errorf("[CLUSTER-077] [CLUSTER-072] removedPools = %v, want [web-b web-z]", names)
	}
}
