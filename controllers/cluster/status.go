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
	"fmt"
	"sort"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// children is what a round read of the children of a Cluster object: the Etcd and the ControlPlane object, the
// NodePool objects of the entries of spec.nodePools in their order, and the NodePool objects that the Cluster object
// owns and that no entry declares, in the byte order of their names.
type children struct {
	etcd         *expected
	controlPlane *expected
	pools        []*expected
	removed      []*kubernetesimalv1alpha1.NodePool
}

// Messages of the conditions of a Cluster object (CLUSTER-073). They are built from the kind, the name, the type, and
// the reason only, so that they stay the same while the case stays the same.
const (
	availableMessage = "The API server of the cluster answers."
	readyMessage     = "The cluster is as the Cluster object describes it."
)

// conditionsOf returns the conditions and the generation of a child that exists.
func conditionsOf(e *expected) ([]metav1.Condition, int64) {
	switch o := e.existing.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		return o.Status.Conditions, o.Generation
	case *kubernetesimalv1alpha1.ControlPlane:
		return o.Status.Conditions, o.Generation
	case *kubernetesimalv1alpha1.NodePool:
		return o.Status.Conditions, o.Generation
	}
	return nil, 0
}

// check says whether a condition of a child is true, and current when current is set, and if it is not, why, in the
// words of CLUSTER-073. The reason of the condition is returned too, "" when the child has none.
func check(e *expected, conditionType string, current bool) (bool, string, string) {
	name := e.object.GetName()
	switch {
	case e.state == childMissing:
		return false, fmt.Sprintf("The %s object %s does not exist yet.", e.kind, name), ""
	case e.state == childNotOwned:
		return false, fmt.Sprintf("The %s object %s exists and is not owned by the Cluster object.", e.kind, name), ""
	case !e.existing.GetDeletionTimestamp().IsZero():
		return false, fmt.Sprintf("The %s object %s is being deleted.", e.kind, name), ""
	}
	conds, generation := conditionsOf(e)
	condition := meta.FindStatusCondition(conds, conditionType)
	switch {
	case condition == nil:
		return false, fmt.Sprintf("The %s object %s has not reported on its latest spec yet.", e.kind, name), ""
	case condition.Status != metav1.ConditionTrue:
		return false, fmt.Sprintf("The condition %s of the %s object %s is %s with the reason %s.",
			conditionType, e.kind, name, condition.Status, condition.Reason), condition.Reason
	case current && condition.ObservedGeneration != generation:
		return false, fmt.Sprintf("The %s object %s has not reported on its latest spec yet.", e.kind, name),
			condition.Reason
	}
	return true, "", condition.Reason
}

// availableCondition returns the condition Available of a Cluster object, as the table of CLUSTER-071 says, without
// the rows of a Cluster object that is being deleted and of a lost child, and without the observed generation.
func availableCondition(c children) metav1.Condition {
	if ok, message, _ := check(c.controlPlane, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
		false); !ok {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeAvailable,
			Status:  metav1.ConditionFalse,
			Reason:  kubernetesimalv1alpha1.ClusterReasonControlPlaneNotAvailable,
			Message: message,
		}
	}
	return metav1.Condition{
		Type:    kubernetesimalv1alpha1.ClusterConditionTypeAvailable,
		Status:  metav1.ConditionTrue,
		Reason:  kubernetesimalv1alpha1.ClusterReasonControlPlaneAvailable,
		Message: availableMessage,
	}
}

// readyCondition returns the condition Ready of a Cluster object, as the table of CLUSTER-072 says, without the rows
// of a Cluster object that is being deleted and of a lost child, and without the observed generation.
func readyCondition(c children) metav1.Condition {
	notReady := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeReady,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if ok, message, _ := check(c.etcd, kubernetesimalv1alpha1.EtcdConditionTypeReady, true); !ok {
		return notReady(kubernetesimalv1alpha1.ClusterReasonEtcdNotReady, message)
	}
	if ok, message, _ := check(c.controlPlane, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable,
		true); !ok {
		return notReady(kubernetesimalv1alpha1.ClusterReasonControlPlaneNotAvailable, message)
	}
	// The add-ons and the tunnel: a reason NoNodes waits for the rows of the pools, and the first condition that
	// says it is the one that the row NoNodes names.
	noNodes := ""
	for _, row := range []struct{ conditionType, reason string }{
		{kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady, kubernetesimalv1alpha1.ClusterReasonAddonsNotReady},
		{kubernetesimalv1alpha1.ControlPlaneConditionTypeTunnelReady, kubernetesimalv1alpha1.ClusterReasonTunnelNotReady},
	} {
		ok, message, reason := check(c.controlPlane, row.conditionType, true)
		switch {
		case ok:
		case reason != kubernetesimalv1alpha1.ControlPlaneReasonNoNodes:
			return notReady(row.reason, message)
		case noNodes == "":
			noNodes = message
		}
	}
	for _, pool := range c.pools {
		if ok, message, _ := check(pool, kubernetesimalv1alpha1.NodePoolConditionTypeReady, true); !ok {
			return notReady(kubernetesimalv1alpha1.ClusterReasonNodePoolNotReady, message)
		}
	}
	if len(c.removed) > 0 {
		pool := c.removed[0]
		message := fmt.Sprintf("The NodePool object %s is being removed.", pool.Name)
		if condition := meta.FindStatusCondition(pool.Status.Conditions,
			kubernetesimalv1alpha1.NodePoolConditionTypeReady); condition != nil {
			message = fmt.Sprintf("The NodePool object %s is being removed, and its condition %s is %s with the "+
				"reason %s.", pool.Name, condition.Type, condition.Status, condition.Reason)
		}
		return notReady(kubernetesimalv1alpha1.ClusterReasonNodePoolBeingRemoved, message)
	}
	if noNodes != "" {
		return notReady(kubernetesimalv1alpha1.ClusterReasonNoNodes, noNodes)
	}
	return metav1.Condition{
		Type:    kubernetesimalv1alpha1.ClusterConditionTypeReady,
		Status:  metav1.ConditionTrue,
		Reason:  kubernetesimalv1alpha1.ClusterReasonClusterReady,
		Message: readyMessage,
	}
}

// statusFields returns status.controlPlaneEndpoint and status.version of a Cluster object from its ControlPlane
// object, each nil while the ControlPlane object does not exist, is not owned, or does not have the field
// (CLUSTER-070).
func statusFields(cp *expected) (*kubernetesimalv1alpha1.APIEndpoint, *string) {
	if cp.state != childOwned {
		return nil, nil
	}
	existing := cp.existing.(*kubernetesimalv1alpha1.ControlPlane)
	var endpoint *kubernetesimalv1alpha1.APIEndpoint
	if existing.Spec.ControlPlaneEndpoint != nil {
		endpoint = existing.Spec.ControlPlaneEndpoint.DeepCopy()
	}
	var version *string
	if existing.Status.Version != nil {
		v := *existing.Status.Version
		version = &v
	}
	return endpoint, version
}

// removedPools returns the NodePool objects of a list that the Cluster object owns and that no entry of
// spec.nodePools declares, in the byte order of their names. A NodePool object that the Cluster object does not own
// is not among them, whatever its name (CLUSTER-077).
func removedPools(
	cluster *kubernetesimalv1alpha1.Cluster,
	pools []kubernetesimalv1alpha1.NodePool,
) []*kubernetesimalv1alpha1.NodePool {
	declared := map[string]bool{}
	for _, pool := range cluster.Spec.NodePools {
		declared[NodePoolName(cluster.Name, pool.Name)] = true
	}
	var removed []*kubernetesimalv1alpha1.NodePool
	for i := range pools {
		if !declared[pools[i].Name] && metav1.IsControlledBy(&pools[i], cluster) {
			removed = append(removed, &pools[i])
		}
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].Name < removed[j].Name })
	return removed
}

// setStatus sets the conditions Available and Ready, status.controlPlaneEndpoint, and status.version of the status of
// a Cluster object from its children. meta.SetStatusCondition keeps lastTransitionTime while the status of a
// condition stays the same (CLUSTER-074).
func setStatus(status *kubernetesimalv1alpha1.ClusterStatus, generation int64, c children) {
	for _, condition := range []metav1.Condition{availableCondition(c), readyCondition(c)} {
		condition.ObservedGeneration = generation
		meta.SetStatusCondition(&status.Conditions, condition)
	}
	status.ControlPlaneEndpoint, status.Version = statusFields(c.controlPlane)
}
