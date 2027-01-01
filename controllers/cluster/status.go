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
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// children is what a round read of the children of a Cluster object: the Etcd and the ControlPlane object, the
// NodePool objects of the entries of spec.nodePools in their order, and the NodePool objects that the Cluster object
// owns and that no entry declares, in the byte order of their names. etcdCreated and controlPlaneCreated are what
// status.initialization says after the round (CLUSTER-062). deleting says that the Cluster object is being deleted,
// and left names the children that still exist then, as "<kind> <name>". rejected is the message of a write of a
// child that is reported as rejected (CLUSTER-130, CLUSTER-131), or "". plugin is spec.network.plugin of the Cluster
// object (CLUSTER-113).
type children struct {
	etcd         *expected
	controlPlane *expected
	pools        []*expected
	removed      []*kubernetesimalv1alpha1.NodePool

	etcdCreated         bool
	controlPlaneCreated bool

	deleting bool
	left     []string

	rejected string

	plugin kubernetesimalv1alpha1.NetworkPlugin

	// etcdVersion is spec.etcd.version of the Cluster object (CLUSTER-157).
	etcdVersion string
	// version is spec.version of the Cluster object (CLUSTER-176).
	version string
	// etcdReplicas is spec.etcd.replicas of the Cluster object (CLUSTER-163).
	etcdReplicas int32
}

// Messages of the conditions of a Cluster object (CLUSTER-073). They are built from the kind, the name, the type, and
// the reason only, so that they stay the same while the case stays the same.
const (
	availableMessage = "The API server of the cluster answers."
	readyMessage     = "The cluster is as the Cluster object describes it."
	// noPluginMessage is added to the message of Ready while the nodes or the add-ons may wait for a network plugin
	// that the user installs (CLUSTER-113).
	noPluginMessage = "The spec.network.plugin of the Cluster object is None, so the nodes become ready only once " +
		"a network plugin is installed in the workload cluster."
)

// withNoPluginMessage returns the message of Ready with noPluginMessage added when the Cluster object has the network
// plugin None (CLUSTER-113).
func withNoPluginMessage(c children, message string) string {
	if c.plugin != kubernetesimalv1alpha1.NetworkPluginNone {
		return message
	}
	return message + " " + noPluginMessage
}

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

// lostMessage says how an Etcd or a ControlPlane object is lost (CLUSTER-061): it has existed, as created says, and
// now does not exist, is not owned, or is being deleted while the Cluster object is not. It returns "" for an object
// that is not lost.
func lostMessage(e *expected, created, deleting bool) string {
	if !created {
		return ""
	}
	name := e.object.GetName()
	switch {
	case e.state == childMissing:
		return fmt.Sprintf("The %s object %s is lost: it does not exist anymore.", e.kind, name)
	case e.state == childNotOwned:
		return fmt.Sprintf("The %s object %s is lost: it exists and is not owned by the Cluster object.", e.kind, name)
	case !deleting && !e.existing.GetDeletionTimestamp().IsZero():
		return fmt.Sprintf("The %s object %s is lost: it is being deleted.", e.kind, name)
	}
	return ""
}

// leadingRow returns the condition of a type of the first rows of the tables of CLUSTER-071 and CLUSTER-072, which
// the two share: Deleting, EtcdLost, and ControlPlaneLost. It returns false when none of them applies. deletingMessage
// is the message of the row Deleting; for Ready it names the children that are left (CLUSTER-092).
func leadingRow(c children, conditionType, deletingMessage string) (metav1.Condition, bool) {
	row := func(reason, message string) (metav1.Condition, bool) {
		return metav1.Condition{
			Type: conditionType, Status: metav1.ConditionFalse, Reason: reason, Message: message,
		}, true
	}
	if c.deleting {
		return row(kubernetesimalv1alpha1.ClusterReasonDeleting, deletingMessage)
	}
	if message := lostMessage(c.etcd, c.etcdCreated, c.deleting); message != "" {
		return row(kubernetesimalv1alpha1.ClusterReasonEtcdLost, message)
	}
	if message := lostMessage(c.controlPlane, c.controlPlaneCreated, c.deleting); message != "" {
		return row(kubernetesimalv1alpha1.ClusterReasonControlPlaneLost, message)
	}
	return metav1.Condition{}, false
}

// deletingMessage is the message of Ready while the Cluster object is being deleted (CLUSTER-092).
func deletingMessage(left []string) string {
	if len(left) == 0 {
		return "The Cluster object is being deleted, and no child is left."
	}
	return fmt.Sprintf("The Cluster object is being deleted, and these children are left: %s.",
		strings.Join(left, ", "))
}

// availableCondition returns the condition Available of a Cluster object, as the table of CLUSTER-071 says, without
// the observed generation.
func availableCondition(c children) metav1.Condition {
	if condition, ok := leadingRow(c, kubernetesimalv1alpha1.ClusterConditionTypeAvailable,
		"The Cluster object is being deleted."); ok {
		return condition
	}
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

// readyCondition returns the condition Ready of a Cluster object, as the table of CLUSTER-072 says, without the
// observed generation.
func readyCondition(c children) metav1.Condition {
	if condition, ok := leadingRow(c, kubernetesimalv1alpha1.ClusterConditionTypeReady,
		deletingMessage(c.left)); ok {
		return condition
	}
	notReady := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeReady,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if c.rejected != "" {
		return notReady(kubernetesimalv1alpha1.ClusterReasonChildWriteRejected, c.rejected)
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
			if row.reason == kubernetesimalv1alpha1.ClusterReasonAddonsNotReady {
				message = withNoPluginMessage(c, message)
			}
			return notReady(row.reason, message)
		case noNodes == "":
			noNodes = message
		}
	}
	for _, pool := range c.pools {
		if ok, message, reason := check(pool, kubernetesimalv1alpha1.NodePoolConditionTypeReady, true); !ok {
			if reason == kubernetesimalv1alpha1.NodePoolReasonNodeNotReady {
				message = withNoPluginMessage(c, message)
			}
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

// Messages of the condition EtcdVersionUpToDate (CLUSTER-157).
const (
	etcdUpToDateMessage = "The etcd cluster runs spec.etcd.version of the Cluster object."
	// clusterVersionHigherAdvice is added to the message of ClusterVersionHigher (CLUSTER-157, ETCD-209).
	clusterVersionHigherAdvice = "The operator does not take the etcd cluster back to an earlier minor version: " +
		"change spec.etcd.version of the Cluster object to a version of the minor version that etcd reports, which " +
		"the condition VersionUpToDate of the Etcd object names."
)

// etcdVersionCondition returns the condition EtcdVersionUpToDate of a Cluster object, as the table of CLUSTER-157
// says, without the observed generation. It depends on the Etcd object alone, and Available and Ready do not depend
// on it (CLUSTER-158).
func etcdVersionCondition(c children) metav1.Condition {
	row := func(status metav1.ConditionStatus, reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeEtcdVersionUpToDate,
			Status:  status,
			Reason:  reason,
			Message: message,
		}
	}
	notUpToDate := func(reason, message string) metav1.Condition {
		return row(metav1.ConditionFalse, reason, message)
	}
	if c.deleting {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	e := c.etcd
	if message := lostMessage(e, c.etcdCreated, c.deleting); message != "" {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonEtcdLost, message)
	}
	if e.state != childOwned || !e.existing.GetDeletionTimestamp().IsZero() {
		_, message, _ := check(e, kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate, true)
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported, message)
	}
	etcd := e.existing.(*kubernetesimalv1alpha1.Etcd)
	if version := ptr.Deref(etcd.Spec.Version, ""); version != c.etcdVersion {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonVersionNotApplied, fmt.Sprintf(
			"The Etcd object %s has spec.version %s, and spec.etcd.version of the Cluster object is %s. The condition "+
				"Ready reports it if the update of the Etcd object is rejected.", etcd.Name, version, c.etcdVersion))
	}
	// The condition of the Etcd object counts only once it is current: before that, it is about another spec.
	condition := meta.FindStatusCondition(etcd.Status.Conditions,
		kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate)
	if condition == nil || condition.ObservedGeneration != etcd.Generation {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The Etcd object %s has not reported on its latest spec yet.", etcd.Name))
	}
	if condition.Status == metav1.ConditionTrue {
		return row(metav1.ConditionTrue, kubernetesimalv1alpha1.ClusterReasonUpToDate, etcdUpToDateMessage)
	}
	message := fmt.Sprintf("The condition %s of the Etcd object %s is %s with the reason %s.", condition.Type,
		etcd.Name, condition.Status, condition.Reason)
	switch condition.Reason {
	case kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher:
		return notUpToDate(condition.Reason, message+" "+clusterVersionHigherAdvice)
	case kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion,
		kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported:
		return notUpToDate(condition.Reason, message)
	}
	// A reason that ETCD-113 does not give is not one of the rows; it is not taken for a report on the version.
	return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported, message)
}

// kubernetesVersionUpToDateMessage is the message of the condition KubernetesVersionUpToDate when it is True (CLUSTER-176).
const kubernetesVersionUpToDateMessage = "The control plane runs spec.version of the Cluster object."

// kubernetesVersionCondition returns the condition KubernetesVersionUpToDate of a Cluster object, as the table of
// CLUSTER-176 says, without the observed generation. It depends on the ControlPlane object alone, and Available and
// Ready do not depend on it (CLUSTER-177).
func kubernetesVersionCondition(c children) metav1.Condition {
	row := func(status metav1.ConditionStatus, reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeKubernetesVersionUpToDate,
			Status:  status,
			Reason:  reason,
			Message: message,
		}
	}
	notUpToDate := func(reason, message string) metav1.Condition {
		return row(metav1.ConditionFalse, reason, message)
	}
	if c.deleting {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	e := c.controlPlane
	if message := lostMessage(e, c.controlPlaneCreated, c.deleting); message != "" {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonControlPlaneLost, message)
	}
	if e.state != childOwned || !e.existing.GetDeletionTimestamp().IsZero() {
		_, message, _ := check(e, kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate, true)
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported, message)
	}
	cp := e.existing.(*kubernetesimalv1alpha1.ControlPlane)
	if cp.Spec.Version != c.version {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonVersionNotApplied, fmt.Sprintf(
			"The ControlPlane object %s has spec.version %s, and spec.version of the Cluster object is %s. The "+
				"condition Ready reports it if the update of the ControlPlane object is rejected.", cp.Name,
			cp.Spec.Version, c.version))
	}
	// The condition of the ControlPlane object counts only once it is current: before that, it is about another spec.
	condition := meta.FindStatusCondition(cp.Status.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
	if condition == nil || condition.ObservedGeneration != cp.Generation {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The ControlPlane object %s has not reported on its latest spec yet.", cp.Name))
	}
	if condition.Status == metav1.ConditionTrue {
		return row(metav1.ConditionTrue, kubernetesimalv1alpha1.ClusterReasonUpToDate, kubernetesVersionUpToDateMessage)
	}
	message := fmt.Sprintf("The condition %s of the ControlPlane object %s is %s with the reason %s.", condition.Type,
		cp.Name, condition.Status, condition.Reason)
	switch condition.Reason {
	case kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
		kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster:
		return notUpToDate(condition.Reason, message)
	}
	// A reason that CP-267 does not give is not one of the rows; it is not taken for a report on the version.
	return notUpToDate(kubernetesimalv1alpha1.ClusterReasonNotReported, message)
}

// dataEncryptedCondition returns the condition DataEncrypted of a Cluster object, as CLUSTER-141 says, without the
// observed generation: the status and the reason of the condition DataEncrypted of the ControlPlane object while
// that condition is current, and otherwise False with the reason Deleting, ControlPlaneLost, or NotReported.
func dataEncryptedCondition(c children) metav1.Condition {
	notEncrypted := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if c.deleting {
		return notEncrypted(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	cp := c.controlPlane
	if message := lostMessage(cp, c.controlPlaneCreated, false); message != "" {
		return notEncrypted(kubernetesimalv1alpha1.ClusterReasonControlPlaneLost, message)
	}
	conditionType := kubernetesimalv1alpha1.ControlPlaneConditionTypeDataEncrypted
	if cp.state != childOwned || !cp.existing.GetDeletionTimestamp().IsZero() {
		_, message, _ := check(cp, conditionType, true)
		return notEncrypted(kubernetesimalv1alpha1.ClusterReasonNotReported, message)
	}
	controlPlane := cp.existing.(*kubernetesimalv1alpha1.ControlPlane)
	condition := meta.FindStatusCondition(controlPlane.Status.Conditions, conditionType)
	if condition == nil || condition.ObservedGeneration != controlPlane.Generation {
		return notEncrypted(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The ControlPlane object %s has not reported on its latest spec yet.", controlPlane.Name))
	}
	return metav1.Condition{
		Type:   kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted,
		Status: condition.Status,
		Reason: condition.Reason,
		Message: fmt.Sprintf("The condition %s of the ControlPlane object %s is %s with the reason %s.",
			conditionType, controlPlane.Name, condition.Status, condition.Reason),
	}
}

// etcdVersionOf returns status.etcdVersion of a Cluster object, the status.version of its Etcd object, or nil while the
// Etcd object does not exist, is not owned, or does not have the field (CLUSTER-150).
func etcdVersionOf(etcd *expected) *string {
	if etcd.state != childOwned {
		return nil
	}
	if version := etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.Version; version != "" {
		return &version
	}
	return nil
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

// certificatesUpToDateMessage is the message of CertificatesUpToDate when it is True (CLUSTER-142).
const certificatesUpToDateMessage = "No certificate that the operator replaces is overdue."

// certificateConditionOf returns the type of the condition with which a child reports its certificates: the
// condition CertificatesUpToDate of the Etcd object (ETCD-216), and EtcdClientCertificateUpToDate of the
// ControlPlane object (CP-250).
func certificateConditionOf(e *expected) string {
	if e.kind == "Etcd" {
		return kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate
	}
	return kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate
}

// certificateReport is what a child says of its certificates: whether its condition is false, its reason then, and
// otherwise, while the condition is not true, why it has not reported, in the words of CLUSTER-142.
type certificateReport struct {
	overdue     bool
	reason      string
	notReported string
}

// certificateReportOf reads the condition with which a child reports its certificates. It need not be current (CLUSTER-142).
func certificateReportOf(e *expected) certificateReport {
	conditionType := certificateConditionOf(e)
	name := e.object.GetName()
	switch {
	case e.state == childMissing:
		return certificateReport{notReported: fmt.Sprintf("The %s object %s does not exist yet.", e.kind, name)}
	case e.state == childNotOwned:
		return certificateReport{notReported: fmt.Sprintf(
			"The %s object %s exists and is not owned by the Cluster object.", e.kind, name)}
	case !e.existing.GetDeletionTimestamp().IsZero():
		return certificateReport{notReported: fmt.Sprintf("The %s object %s is being deleted.", e.kind, name)}
	}
	conds, _ := conditionsOf(e)
	condition := meta.FindStatusCondition(conds, conditionType)
	switch {
	case condition == nil || (condition.Status != metav1.ConditionTrue && condition.Status != metav1.ConditionFalse):
		return certificateReport{notReported: fmt.Sprintf("The %s object %s does not have the condition %s yet.",
			e.kind, name, conditionType)}
	case condition.Status == metav1.ConditionFalse:
		return certificateReport{overdue: true, reason: condition.Reason}
	}
	return certificateReport{}
}

// overdueClause names a child, after "the", and the type and the reason of its condition that is false (CLUSTER-143).
func overdueClause(e *expected, reason string) string {
	return fmt.Sprintf("condition %s of the %s object %s is False with the reason %s",
		certificateConditionOf(e), e.kind, e.object.GetName(), reason)
}

// certificatesCondition returns the condition CertificatesUpToDate of a Cluster object, as the table of CLUSTER-142
// says, without the observed generation. Its message holds only the kinds, the names, the types, and the reasons, so
// that it stays the same while they do (CLUSTER-143).
func certificatesCondition(c children) metav1.Condition {
	notUpToDate := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeCertificatesUpToDate,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if c.deleting {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	etcd, controlPlane := certificateReportOf(c.etcd), certificateReportOf(c.controlPlane)
	switch {
	case etcd.overdue && controlPlane.overdue:
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonEtcdCertificatesOverdue, "The "+
			overdueClause(c.etcd, etcd.reason)+", and the "+overdueClause(c.controlPlane, controlPlane.reason)+
			". Their messages name the certificates and the end of their validity.")
	case etcd.overdue:
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonEtcdCertificatesOverdue, "The "+
			overdueClause(c.etcd, etcd.reason)+
			", and its message names the certificates and the end of their validity.")
	case controlPlane.overdue:
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonControlPlaneCertificateOverdue, "The "+
			overdueClause(c.controlPlane, controlPlane.reason)+
			", and its message names the certificate and the end of its validity.")
	}
	if message := lostMessage(c.etcd, c.etcdCreated, false); message != "" {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonEtcdLost, message)
	}
	if message := lostMessage(c.controlPlane, c.controlPlaneCreated, false); message != "" {
		return notUpToDate(kubernetesimalv1alpha1.ClusterReasonControlPlaneLost, message)
	}
	for _, report := range []certificateReport{etcd, controlPlane} {
		if report.notReported != "" {
			return notUpToDate(kubernetesimalv1alpha1.ClusterReasonCertificatesNotReported, report.notReported)
		}
	}
	return metav1.Condition{
		Type:    kubernetesimalv1alpha1.ClusterConditionTypeCertificatesUpToDate,
		Status:  metav1.ConditionTrue,
		Reason:  kubernetesimalv1alpha1.ClusterReasonCertificatesUpToDate,
		Message: certificatesUpToDateMessage,
	}
}

// certificatesExpirationTime returns status.certificatesExpirationTime of a Cluster object: the earlier of
// status.certificatesExpirationTime of the Etcd object and status.etcdClientCertificateExpirationTime of the
// ControlPlane object. A child that does not exist, is not owned, or does not have its field does not count, and it
// is nil while neither counts (CLUSTER-144).
func certificatesExpirationTime(etcd, controlPlane *expected) *metav1.Time {
	var times []*metav1.Time
	if etcd.state == childOwned {
		times = append(times, etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.CertificatesExpirationTime)
	}
	if controlPlane.state == childOwned {
		times = append(times, controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane).Status.
			EtcdClientCertificateExpirationTime)
	}
	var earliest *metav1.Time
	for _, t := range times {
		if t != nil && (earliest == nil || t.Before(earliest)) {
			earliest = t.DeepCopy()
		}
	}
	return earliest
}

// Messages of the condition EtcdMembersHealthy (CLUSTER-164).
const (
	etcdMembersHealthyMessage = "The etcd cluster has the members that spec.etcd.replicas of the Cluster object " +
		"asks for, and each of them answers."
	// memberChangeSentences is added to the message of MemberMissing, MemberUnexpected, and MemberNotAnswering.
	memberChangeSentences = "The condition is False in the same way for the minutes in which a member is added, " +
		"replaced, or removed. The condition Ready of the EtcdNode object of the member and the events of the Etcd " +
		"object say why a member does not come."
)

// etcdReplicasOf returns spec.etcd.replicas of a Cluster object, or the default of the field when it is absent, as in
// an object that the API server has not defaulted.
func etcdReplicasOf(cluster *kubernetesimalv1alpha1.Cluster) int32 {
	return ptr.Deref(cluster.Spec.Etcd.Replicas, kubernetesimalv1alpha1.DefaultEtcdReplicas)
}

// etcdMembersCondition returns the condition EtcdMembersHealthy of a Cluster object, as the table of CLUSTER-163
// says, without the observed generation. It reads the condition MembersHealthy and status.readyReplicas of the Etcd
// object, which need not be current, and Available and Ready do not depend on it (CLUSTER-165). Its message holds no
// name of a member and no number, so that it stays the same while the case and the reason do (CLUSTER-164).
func etcdMembersCondition(c children) metav1.Condition {
	notHealthy := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeEtcdMembersHealthy,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if c.deleting {
		return notHealthy(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	e := c.etcd
	if message := lostMessage(e, c.etcdCreated, c.deleting); message != "" {
		return notHealthy(kubernetesimalv1alpha1.ClusterReasonEtcdLost, message)
	}
	name := e.object.GetName()
	var notReported string
	switch {
	case e.state == childMissing:
		notReported = fmt.Sprintf("The Etcd object %s does not exist yet.", name)
	case e.state == childNotOwned:
		notReported = fmt.Sprintf("The Etcd object %s exists and is not owned by the Cluster object.", name)
	case !e.existing.GetDeletionTimestamp().IsZero():
		notReported = fmt.Sprintf("The Etcd object %s is being deleted.", name)
	}
	if notReported != "" {
		return notHealthy(kubernetesimalv1alpha1.ClusterReasonNotReported, notReported)
	}
	etcd := e.existing.(*kubernetesimalv1alpha1.Etcd)
	condition := meta.FindStatusCondition(etcd.Status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy)
	if condition == nil || (condition.Status != metav1.ConditionTrue && condition.Status != metav1.ConditionFalse) {
		return notHealthy(kubernetesimalv1alpha1.ClusterReasonNotReported, fmt.Sprintf(
			"The Etcd object %s does not have the condition %s yet.", name, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy))
	}
	if condition.Status == metav1.ConditionFalse {
		message := fmt.Sprintf("The condition %s of the Etcd object %s is False with the reason %s, and its message ",
			condition.Type, name, condition.Reason)
		switch condition.Reason {
		case kubernetesimalv1alpha1.EtcdReasonMemberMissing,
			kubernetesimalv1alpha1.EtcdReasonMemberUnexpected,
			kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering:
			message += "names the member. " + memberChangeSentences
		default:
			message += "names the member."
		}
		return notHealthy(condition.Reason, message)
	}
	if etcd.Status.ReadyReplicas < c.etcdReplicas {
		return notHealthy(kubernetesimalv1alpha1.ClusterReasonTooFewMembers, fmt.Sprintf(
			"The status.readyReplicas of the Etcd object %s is less than spec.etcd.replicas of the Cluster object.",
			name))
	}
	return metav1.Condition{
		Type:    kubernetesimalv1alpha1.ClusterConditionTypeEtcdMembersHealthy,
		Status:  metav1.ConditionTrue,
		Reason:  kubernetesimalv1alpha1.EtcdReasonMembersHealthy,
		Message: etcdMembersHealthyMessage,
	}
}

// Messages of the condition EtcdDatabaseSizeWithinLimit (CLUSTER-161).
const (
	etcdDatabaseWithinLimitMessage = "The database of the etcd cluster is below the size at which the operator warns."
	// moreMemorySentence is added to the message of NearLimit.
	moreMemorySentence = " spec.etcd.virtualMachine.memory of the Cluster object gives the members more memory."
)

// etcdDatabaseSizeCondition returns the condition EtcdDatabaseSizeWithinLimit of a Cluster object, as the table of
// CLUSTER-161 says, without the observed generation. It reads the condition DatabaseSizeWithinLimit of the Etcd object,
// which need not be current, and Available and Ready do not depend on it (CLUSTER-162). Its message holds only the
// kind, the name, the type, and the reason, so that it stays the same while they do (CLUSTER-073).
func etcdDatabaseSizeCondition(c children) metav1.Condition {
	notWithin := func(reason, message string) metav1.Condition {
		return metav1.Condition{
			Type:    kubernetesimalv1alpha1.ClusterConditionTypeEtcdDatabaseSizeWithinLimit,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}
	}
	if c.deleting {
		return notWithin(kubernetesimalv1alpha1.ClusterReasonDeleting, "The Cluster object is being deleted.")
	}
	e := c.etcd
	if message := lostMessage(e, c.etcdCreated, c.deleting); message != "" {
		return notWithin(kubernetesimalv1alpha1.ClusterReasonEtcdLost, message)
	}
	name := e.object.GetName()
	switch {
	case e.state == childMissing:
		return notWithin(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The Etcd object %s does not exist yet.", name))
	case e.state == childNotOwned:
		return notWithin(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The Etcd object %s exists and is not owned by the Cluster object.", name))
	case !e.existing.GetDeletionTimestamp().IsZero():
		return notWithin(kubernetesimalv1alpha1.ClusterReasonNotReported,
			fmt.Sprintf("The Etcd object %s is being deleted.", name))
	}
	etcd := e.existing.(*kubernetesimalv1alpha1.Etcd)
	condition := meta.FindStatusCondition(etcd.Status.Conditions,
		kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
	switch {
	case condition == nil || (condition.Status != metav1.ConditionTrue && condition.Status != metav1.ConditionFalse):
		return notWithin(kubernetesimalv1alpha1.ClusterReasonNotReported, fmt.Sprintf(
			"The Etcd object %s does not have the condition %s yet.", name,
			kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit))
	case condition.Status == metav1.ConditionFalse:
		message := fmt.Sprintf("The condition %s of the Etcd object %s is False with the reason %s", condition.Type,
			name, condition.Reason)
		switch condition.Reason {
		case kubernetesimalv1alpha1.EtcdReasonNearLimit:
			message += ", and its message names the members." + moreMemorySentence
		case kubernetesimalv1alpha1.EtcdReasonQuotaExceeded:
			message += ", and its message says for which members the space alarm of etcd is raised."
		default:
			// A reason that a later version of the Etcd kind adds is copied as it is: there is one source.
			message += "."
		}
		return notWithin(condition.Reason, message)
	}
	return metav1.Condition{
		Type:    kubernetesimalv1alpha1.ClusterConditionTypeEtcdDatabaseSizeWithinLimit,
		Status:  metav1.ConditionTrue,
		Reason:  kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		Message: etcdDatabaseWithinLimitMessage,
	}
}

// setStatus sets the conditions Available, Ready, EtcdVersionUpToDate, CertificatesUpToDate, EtcdMembersHealthy,
// EtcdDatabaseSizeWithinLimit, KubernetesVersionUpToDate, and DataEncrypted, status.controlPlaneEndpoint,
// status.version, status.etcdVersion, and status.certificatesExpirationTime of the status of a Cluster object from its
// children.
// meta.SetStatusCondition keeps lastTransitionTime while the status of a condition stays the same (CLUSTER-074).
func setStatus(status *kubernetesimalv1alpha1.ClusterStatus, generation int64, c children) {
	for _, condition := range []metav1.Condition{
		availableCondition(c), readyCondition(c), etcdVersionCondition(c), certificatesCondition(c),
		etcdMembersCondition(c), etcdDatabaseSizeCondition(c), kubernetesVersionCondition(c), dataEncryptedCondition(c),
	} {
		condition.ObservedGeneration = generation
		meta.SetStatusCondition(&status.Conditions, condition)
	}
	status.ControlPlaneEndpoint, status.Version = statusFields(c.controlPlane)
	status.EtcdVersion = etcdVersionOf(c.etcd)
	// The field is not kept up to date while the Cluster object is being deleted (CLUSTER-144): it keeps its value
	// while the children go.
	if !c.deleting {
		status.CertificatesExpirationTime = certificatesExpirationTime(c.etcd, c.controlPlane)
	}
}

// initializationOf returns status.initialization of a Cluster object after a round (CLUSTER-062): a field is true
// once it was read as true, or once the round found the object owned by the Cluster object, whether it is being
// deleted or not. A field is never false: it is absent until it is true.
func initializationOf(
	read *kubernetesimalv1alpha1.ClusterInitializationStatus,
	etcd, controlPlane *expected,
) *kubernetesimalv1alpha1.ClusterInitializationStatus {
	wasSet := func(field func(*kubernetesimalv1alpha1.ClusterInitializationStatus) *bool) bool {
		return read != nil && field(read) != nil && *field(read)
	}
	etcdCreated := wasSet(func(i *kubernetesimalv1alpha1.ClusterInitializationStatus) *bool { return i.EtcdCreated }) ||
		etcd.state == childOwned
	controlPlaneCreated := wasSet(func(i *kubernetesimalv1alpha1.ClusterInitializationStatus) *bool {
		return i.ControlPlaneCreated
	}) || controlPlane.state == childOwned
	if !etcdCreated && !controlPlaneCreated {
		return nil
	}
	initialization := &kubernetesimalv1alpha1.ClusterInitializationStatus{}
	if etcdCreated {
		initialization.EtcdCreated = ptr.To(true)
	}
	if controlPlaneCreated {
		initialization.ControlPlaneCreated = ptr.To(true)
	}
	return initialization
}

// created says what status.initialization says of the Etcd and the ControlPlane object.
func created(initialization *kubernetesimalv1alpha1.ClusterInitializationStatus) (etcd, controlPlane bool) {
	if initialization == nil {
		return false, false
	}
	return ptr.Deref(initialization.EtcdCreated, false), ptr.Deref(initialization.ControlPlaneCreated, false)
}
