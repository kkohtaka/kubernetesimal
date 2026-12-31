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

package etcdnodedeployment

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	hashshape "github.com/kkohtaka/kubernetesimal/controllers/etcdnodedeployment/internal/hashshape/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/hash"
	"github.com/kkohtaka/kubernetesimal/intconv"
	k8s_etcdnodeset "github.com/kkohtaka/kubernetesimal/k8s/etcdnodeset"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

func reconcileEtcdNodeSets(
	ctx context.Context,
	c client.Client,
	deployment client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	status *kubernetesimalv1alpha1.EtcdNodeDeploymentStatus,
) (*kubernetesimalv1alpha1.EtcdNodeDeploymentStatus, error) {
	logger := log.FromContext(ctx)

	ctx, span := tracing.FromContext(ctx).Start(ctx, "reconcileEtcdNodeSets")
	defer span.End()

	sets, err := getEtcdNodeSetsForEtcdNodeDeployment(ctx, c, deployment)
	if err != nil {
		return nil, err
	}

	newSet, oldSets, newRevision, collision, err := getAllEtcdNodeSetsAndSyncRevision(
		ctx,
		c,
		deployment,
		spec,
		sets,
		status,
	)
	if err != nil {
		return nil, err
	}
	if collision {
		if status.CollisionCount == nil {
			status.CollisionCount = new(int32)
		}
		*status.CollisionCount++
		logger.V(2).Info("Found a hash collision", "collisionCount", *status.CollisionCount)
		// Nothing that the controller watches changes after a collision, so it tries again by itself, with the new
		// collision count in the status.
		return status, errors.NewRequeueError("found a hash collision").WithDelay(time.Second)
	}
	status.Revision = &newRevision

	// Clip oldSets so that appending newSet never writes into the backing array of oldSets.
	allSets := append(slices.Clip(oldSets), newSet)

	counts, err := countEtcdNodes(ctx, c, deployment.GetNamespace(), allSets)
	if err != nil {
		return nil, err
	}
	if err := stepRollout(ctx, c, spec, newSet, oldSets, counts); err != nil {
		return nil, err
	}

	// Whether the deployment is complete is decided on the status that this reconcile computes from the EtcdNodeSets,
	// not on the status that an earlier reconcile stored. A change of its own status does not reconcile the
	// deployment again, so the reconcile that first sees the old EtcdNodeSets at zero replicas may be the last one.
	newStatus := syncRolloutStatus(ctx, deployment, status, allSets, newSet)
	if deploymentComplete(deployment, spec, newStatus) {
		if err := cleanupDeployment(ctx, c, spec, oldSets); err != nil {
			return nil, err
		}
	}
	return newStatus, nil
}

// etcdNodeCounts counts the EtcdNodes of one EtcdNodeSet.
type etcdNodeCounts struct {
	// active is the number of EtcdNodes that are not being deleted.
	active int
	// ready is the number of active EtcdNodes that are ready.
	ready int
	// deleting is the number of EtcdNodes that are being deleted.
	deleting int
}

// countEtcdNodes counts the EtcdNodes of each of the given EtcdNodeSets, by the UID of the set.
func countEtcdNodes(
	ctx context.Context,
	c client.Client,
	namespace string,
	sets []*kubernetesimalv1alpha1.EtcdNodeSet,
) (map[types.UID]*etcdNodeCounts, error) {
	counts := make(map[types.UID]*etcdNodeCounts, len(sets))
	for _, set := range sets {
		counts[set.UID] = &etcdNodeCounts{}
	}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := c.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("unable to list EtcdNodes: %w", err)
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		ref := metav1.GetControllerOf(node)
		if ref == nil {
			continue
		}
		count, ok := counts[ref.UID]
		if !ok {
			continue
		}
		switch {
		case !node.DeletionTimestamp.IsZero():
			count.deleting++
		case node.Status.IsReady():
			count.active++
			count.ready++
		default:
			count.active++
		}
	}
	return counts, nil
}

// stepRollout takes one step towards spec.replicas EtcdNodes of the new EtcdNodeSet and none of the old ones, by
// changing the replicas of at most one EtcdNodeSet by one. Members join and leave the cluster one at a time:
//
//   - Nothing changes while an EtcdNode is being deleted.
//   - Old EtcdNodeSets never grow.
//   - An EtcdNode is removed only when another EtcdNode that is ready remains, unless the cluster has not been ready
//     yet or is being deleted. See mayRemoveFrom.
//   - An old EtcdNode that is not ready is removed first. That does not make the cluster less available.
//   - An old EtcdNode that is ready is removed only while more than spec.replicas EtcdNodes are ready, so that a
//     replacement never leaves fewer than spec.replicas ready members.
//   - An EtcdNode is added only when every EtcdNode is ready, and only up to spec.replicas EtcdNodes, plus one while
//     old ones are left.
func stepRollout(
	ctx context.Context,
	c client.Client,
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	newSet *kubernetesimalv1alpha1.EtcdNodeSet,
	oldSets []*kubernetesimalv1alpha1.EtcdNodeSet,
	counts map[types.UID]*etcdNodeCounts,
) error {
	logger := log.FromContext(ctx)

	total, ready := 0, 0
	for _, count := range counts {
		if count.deleting > 0 {
			logger.V(4).Info("Waiting for an EtcdNode to be deleted.")
			return nil
		}
		total += count.active
		ready += count.ready
	}

	sort.Sort(etcdNodeSetsByCreationTimestamp(oldSets))
	for _, set := range oldSets {
		if count := counts[set.UID]; int(*set.Spec.Replicas) > count.active {
			if err := scaleEtcdNodeSet(ctx, c, set, intconv.ClampToInt32(count.active)); err != nil {
				return err
			}
		}
	}
	replicas := int(*spec.Replicas)
	for _, set := range oldSets {
		if count := counts[set.UID]; count.ready < count.active && mayRemoveFrom(spec, count, ready) {
			return scaleEtcdNodeSet(ctx, c, set, intconv.ClampToInt32(count.active-1))
		}
	}

	newCount := counts[newSet.UID]
	oldTotal := total - newCount.active

	if newCount.active > replicas && mayRemoveFrom(spec, newCount, ready) {
		return scaleNewEtcdNodeSet(ctx, c, spec, newSet, intconv.ClampToInt32(newCount.active-1))
	}
	if oldTotal > 0 && ready > replicas {
		for _, set := range oldSets {
			if count := counts[set.UID]; count.active > 0 {
				return scaleEtcdNodeSet(ctx, c, set, intconv.ClampToInt32(count.active-1))
			}
		}
	}
	limit := replicas
	if oldTotal > 0 {
		limit++
	}
	if newCount.active < replicas && ready == total && total < limit {
		return scaleNewEtcdNodeSet(ctx, c, spec, newSet, intconv.ClampToInt32(newCount.active+1))
	}
	return scaleNewEtcdNodeSet(ctx, c, spec, newSet, intconv.ClampToInt32(newCount.active))
}

// mayRemoveFrom reports whether an EtcdNode may be removed from an EtcdNodeSet with the given counts, while the
// cluster has the given number of ready EtcdNodes. An EtcdNode is removed only when another EtcdNode that is ready
// remains. An EtcdNodeSet removes an EtcdNode that is not ready before one that is, so a set with an EtcdNode that is
// not ready needs one ready EtcdNode in the cluster, and a set whose EtcdNodes are all ready needs two.
//
// Two cases are exempt. A deployment that builds the first member means that the cluster has not been ready yet, and
// its first member is replaced even when it never becomes ready (ETCD-064). Zero replicas mean that the cluster is
// being deleted, which does not depend on its members.
func mayRemoveFrom(
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	count *etcdNodeCounts,
	ready int,
) bool {
	if *spec.Replicas == 0 || spec.AsFirstNode {
		return true
	}
	if count.ready < count.active {
		return ready > 0
	}
	return ready > 1
}

func getEtcdNodeSetsForEtcdNodeDeployment(
	ctx context.Context,
	c client.Client,
	obj client.Object,
) ([]*kubernetesimalv1alpha1.EtcdNodeSet, error) {
	var setList kubernetesimalv1alpha1.EtcdNodeSetList
	if err := c.List(ctx, &setList, &client.ListOptions{LabelSelector: labels.Everything()}); err != nil {
		return nil, fmt.Errorf("unable to list EtcdNodeSets: %w", err)
	}

	var sets []*kubernetesimalv1alpha1.EtcdNodeSet
	for i := range setList.Items {
		set := &setList.Items[i]
		if ref := metav1.GetControllerOf(set); ref == nil {
			continue
		} else if ref.UID != obj.GetUID() {
			continue
		}
		sets = append(sets, set)
	}
	return sets, nil
}

func getAllEtcdNodeSetsAndSyncRevision(
	ctx context.Context,
	c client.Client,
	deployment client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	sets []*kubernetesimalv1alpha1.EtcdNodeSet,
	status *kubernetesimalv1alpha1.EtcdNodeDeploymentStatus,
) (
	*kubernetesimalv1alpha1.EtcdNodeSet,
	[]*kubernetesimalv1alpha1.EtcdNodeSet,
	int64,
	bool,
	error,
) {
	_, allOldSets := findOldEtcdNodeSets(spec, sets)

	// Get new EtcdNodeSet with the updated revision number
	if newSet, newRevision, collision, err := getNewEtcdNodeSet(
		ctx,
		c,
		deployment,
		spec,
		sets,
		allOldSets,
		status,
	); err != nil {
		return nil, nil, 0, false, err
	} else {
		return newSet, allOldSets, newRevision, collision, nil
	}
}

func findOldEtcdNodeSets(
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	sets []*kubernetesimalv1alpha1.EtcdNodeSet,
) (requiredSets, allSets []*kubernetesimalv1alpha1.EtcdNodeSet) {
	newSet := findNewEtcdNodeSet(spec, sets)
	for _, set := range sets {
		if newSet != nil && set.GetUID() == newSet.UID {
			continue
		}
		allSets = append(allSets, set)
		if *(set.Spec.Replicas) == 0 {
			continue
		}
		requiredSets = append(requiredSets, set)
	}
	return requiredSets, allSets
}

type etcdNodeSetsByCreationTimestamp []*kubernetesimalv1alpha1.EtcdNodeSet

func (o etcdNodeSetsByCreationTimestamp) Len() int      { return len(o) }
func (o etcdNodeSetsByCreationTimestamp) Swap(i, j int) { o[i], o[j] = o[j], o[i] }
func (o etcdNodeSetsByCreationTimestamp) Less(i, j int) bool {
	if o[i].CreationTimestamp.Equal(&o[j].CreationTimestamp) {
		return o[i].Name < o[j].Name
	}
	return o[i].CreationTimestamp.Before(&o[j].CreationTimestamp)
}

func findNewEtcdNodeSet(
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	sets []*kubernetesimalv1alpha1.EtcdNodeSet,
) *kubernetesimalv1alpha1.EtcdNodeSet {
	sort.Sort(etcdNodeSetsByCreationTimestamp(sets))
	for i := range sets {
		if equalIgnoreHash(&sets[i].Spec.Template, &spec.Template) {
			return sets[i]
		}
	}
	return nil
}

const (
	// limit revision history length to 100 element (~2000 chars)
	maxRevHistoryLengthInChars = 2000

	// defaultDeploymentUniqueLabelKey is the key of the label that is added to each EtcdNodeSet and to the template of
	// its EtcdNodes. Its value is the hash of the template, which also makes the name of the EtcdNodeSet unique.
	defaultDeploymentUniqueLabelKey = membership.TemplateHashLabel
)

// Returns an EtcdNodeSet that matches the intent of the given deployment. Returns nil if the new EtcdNodeSet doesn't
// exist yet.
func getNewEtcdNodeSet(
	ctx context.Context,
	c client.Client,
	deployment client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	sets, oldSets []*kubernetesimalv1alpha1.EtcdNodeSet,
	status *kubernetesimalv1alpha1.EtcdNodeDeploymentStatus,
) (
	*kubernetesimalv1alpha1.EtcdNodeSet,
	int64,
	bool,
	error,
) {
	existingNewSet := findNewEtcdNodeSet(spec, sets)

	// Calculate the max revision number among all old Sets
	maxOldRevision := maxRevision(ctx, oldSets)
	newRevision := maxOldRevision + 1
	// Calculate revision number for this new EtcdNodeSet
	newRevisionString := strconv.FormatInt(newRevision, 10)
	var oldRevisionString string
	if status.Revision != nil {
		oldRevisionString = strconv.FormatInt(*status.Revision, 10)
	}

	if existingNewSet != nil {
		newAnnotations := newEtcdNodeSetAnnotations(
			ctx,
			deployment,
			existingNewSet.Annotations,
			newRevisionString,
			oldRevisionString,
			maxRevHistoryLengthInChars,
		)
		op, updatedSet, err := k8s_etcdnodeset.Reconcile(
			ctx,
			c,
			existingNewSet.Name,
			existingNewSet.Namespace,
			k8s_object.WithAnnotations(newAnnotations),
		)
		if err != nil {
			return nil, 0, false, fmt.Errorf("unable to update EtcdNodeSet's annotations: %w", err)
		}
		if op != controllerutil.OperationResultNone {
			return updatedSet, newRevision, false, nil
		}

		newRevision, err = revision(existingNewSet)
		if err != nil {
			return nil, 0, false, fmt.Errorf("unable to get revision from EtcdNodeSet: %w", err)
		}
		return existingNewSet, newRevision, false, nil
	}

	// new EtcdNodeSet does not exist, create one.
	newSetTemplate := *spec.Template.DeepCopy()
	nodeTemplateSpecHash := computeHash(&newSetTemplate, status.CollisionCount)
	newSetTemplate.Labels = cloneAndAddLabel(
		spec.Template.Labels,
		defaultDeploymentUniqueLabelKey,
		nodeTemplateSpecHash,
	)

	newSetAnnotations := make(map[string]string)
	newEtcdNodeSetAnnotations(
		ctx,
		deployment,
		newSetAnnotations,
		newRevisionString,
		oldRevisionString,
		maxRevHistoryLengthInChars,
	)

	// Create the new EtcdNodeSet.  If it already exists, then we need to check for possible hash collisions.  If there
	// is any other error, we need to report it in the status of the EtcdNodeDeployment.
	opRes, newSet, err := k8s_etcdnodeset.CreateOnlyIfNotExist(
		ctx,
		c,
		deployment.GetName()+"-"+nodeTemplateSpecHash,
		deployment.GetNamespace(),
		k8s_object.WithAnnotations(newSetAnnotations),
		k8s_object.WithLabels(newSetTemplate.GetLabels()),
		k8s_object.WithOwner(deployment, c.Scheme()),
		// The rollout adds its EtcdNodes one at a time.
		k8s_etcdnodeset.WithReplicas(0),
		k8s_etcdnodeset.WithAsFirstNode(spec.AsFirstNode),
		k8s_etcdnodeset.WithTemplate(newSetTemplate),
	)
	if err != nil {
		return nil, 0, false, fmt.Errorf("unable to create EtcdNodeSet: %w", err)
	}

	switch opRes {
	// We may end up hitting this due to a slow cache or a fast resync of the EtcdNodeDeployment.
	case controllerutil.OperationResultNone:
		// If the EtcdNodeDeployment owns the EtcdNodeSet and the EtcdNodeSet's EtcdNodeTemplateSpec is semantically
		// deep equal to the EtcdNodeTemplateSpec of the EtcdNodeDeployment, it's the EtcdNodeDeployment's new
		// EtcdNodeSet.
		// Otherwise, this is a hash collision and we need to increment the collisionCount field in the status of the
		// EtcdNodeDeployment and requeue to try the creation in the next sync.
		controllerRef := metav1.GetControllerOf(newSet)
		if controllerRef != nil && controllerRef.UID == deployment.GetUID() &&
			equalIgnoreHash(&spec.Template, &newSet.Spec.Template) {
			break
		}
		return newSet, newRevision, true, nil
	}

	newRevision, err = revision(newSet)
	if err != nil {
		return nil, 0, false, fmt.Errorf("unable to get revision from EtcdNodeSet: %w", err)
	}
	return newSet, newRevision, false, nil
}

// computeHash returns a hash value calculated from EtcdNodeTemplateSpec and a collisionCount to avoid hash collision.
// The hash will be safe encoded to avoid bad words.
//
// The template is hashed in the shape that it had before EtcdNodeSpec got ContainerDiskImage, DataDisk, and
// VirtualMachine, and the reference of a containerDisk, the data disk, and the size are written into the hash after it,
// each only when it is set. A template without them thus keeps the hash, and its EtcdNodeSet the name, that it had
// before the fields were added (ETCD-068, ETCD-181, ETCD-232).
func computeHash(template *kubernetesimalv1alpha1.EtcdNodeTemplateSpec, collisionCount *int32) string {
	templateSpecHasher := fnv.New32a()
	shape, containerDiskImage := hashshape.FromTemplate(template)
	hash.DeepHashObject(templateSpecHasher, shape)
	if containerDiskImage != "" {
		// The Write of a hash.Hash never returns an error.
		_, _ = templateSpecHasher.Write([]byte("containerDiskImage=" + containerDiskImage))
	}
	if dataDisk := template.Spec.DataDisk; dataDisk != nil {
		// The size in its canonical form, so that the same size written another way has the same hash.
		storageClassName := "<unset>"
		if dataDisk.StorageClassName != nil {
			storageClassName = *dataDisk.StorageClassName
		}
		_, _ = fmt.Fprintf(templateSpecHasher, "dataDisk=size=%s;storageClassName=%s",
			dataDisk.Size.String(), storageClassName)
	}
	if template.Spec.VirtualMachine != nil {
		// The size with its defaults and the memory in bytes, so that the same size written another way has the same
		// hash. The Etcd controller leaves the default size out of the template (ETCD-227).
		size := template.Spec.VirtualMachine.Size()
		_, _ = fmt.Fprintf(templateSpecHasher, "virtualMachine=cpus=%d;memory=%d", size.CPUs, size.Memory)
	}

	// Add collisionCount in the hash if it exists.
	if collisionCount != nil {
		// Eight bytes: the collision count in little-endian two's complement, then four zero bytes.
		// binary.Write and the Write of a hash.Hash never return an error for a fixed-size value.
		_ = binary.Write(templateSpecHasher, binary.LittleEndian, *collisionCount)
		_, _ = templateSpecHasher.Write(make([]byte, 4))
	}
	return rand.SafeEncodeString(fmt.Sprint(templateSpecHasher.Sum32()))
}

// equalIgnoreHash returns true if two given EtcdNodeTemplateSpec are equal, ignoring the diff in value of
// Labels[etcd-node-template-hash]
func equalIgnoreHash(template1, template2 *kubernetesimalv1alpha1.EtcdNodeTemplateSpec) bool {
	return membership.EqualIgnoreHash(template1, template2)
}

func cloneAndAddLabel(
	labels map[string]string,
	labelKey, labelValue string,
) map[string]string {
	if labelKey == "" {
		// Don't need to add a label.
		return labels
	}
	// Clone.
	newLabels := map[string]string{}
	for key, value := range labels {
		newLabels[key] = value
	}
	newLabels[labelKey] = labelValue
	return newLabels
}

func maxRevision(ctx context.Context, allSets []*kubernetesimalv1alpha1.EtcdNodeSet) int64 {
	logger := log.FromContext(ctx)

	max := int64(0)
	for _, set := range allSets {
		if v, err := revision(set); err != nil {
			// Skip the EtcdNodeSets when it failed to parse their revision information
			logger.V(4).Error(err,
				"Couldn't parse a revision for an EtcdNodeSet. An EtcdNodeDeployment controller will skip it when reconciling revisions.",
				"etcd-node-set", set,
			)
		} else if v > max {
			max = v
		}
	}
	return max
}

const (
	// RevisionAnnotation is the revision annotation of a deployment's EtcdNodeSets which records its rollout sequence
	RevisionAnnotation = "etcdnodedeployment.kubernetesimal.kkohtaka.org/revision"
	// RevisionHistoryAnnotation maintains the history of all old revisions that an EtcdNodeSet has served for a deployment.
	RevisionHistoryAnnotation = "etcdnodedeployment.kubernetesimal.kkohtaka.org/revision-history"
)

// revision returns the revision number of the input object.
func revision(set *kubernetesimalv1alpha1.EtcdNodeSet) (int64, error) {
	acc, err := meta.Accessor(set)
	if err != nil {
		return 0, err
	}
	v, ok := acc.GetAnnotations()[RevisionAnnotation]
	if !ok {
		return 0, nil
	}
	return strconv.ParseInt(v, 10, 64)
}

// newEtcdNodeSetAnnotations returns new EtcdNodeSet's annotations appropriately by updating its revision and copying
// required EtcdNodeSetDeployment annotations to it.
func newEtcdNodeSetAnnotations(
	ctx context.Context,
	deployment client.Object,
	annotations map[string]string,
	newRevision string,
	oldRevision string,
	revHistoryLimitInChars int,
) map[string]string {
	logger := log.FromContext(ctx)

	annotations = copyAnnotationsToEtcdNodeSet(deployment, annotations)
	if annotations == nil {
		annotations = make(map[string]string)
	}

	oldRevisionInt, err := strconv.ParseInt(oldRevision, 10, 64)
	if err != nil {
		if oldRevision != "" {
			logger.Error(
				err,
				"Unable to update a revision of an EtcdNodeSet, since the old revision is not an integer",
				"old-revision", oldRevision,
			)
			return annotations
		}
		oldRevisionInt = 0
	}
	newRevisionInt, err := strconv.ParseInt(newRevision, 10, 64)
	if err != nil {
		logger.Error(
			err,
			"Unable to update a revision of an EtcdNodeSet, since the new revision is not an integer",
			"new-revision", newRevision,
		)
		return annotations
	}
	if oldRevisionInt < newRevisionInt {
		annotations[RevisionAnnotation] = newRevision
		logger.V(4).Info(
			"Updating a revision of an EtcdNodeSet",
			"revision", newRevision,
		)
	}

	// If a revision annotation already existed and this EtcdNodeSet was updated with a new revision then that means we
	// are rolling back to this EtcdNodeSet.  We need to preserve the old revisions for historical information.
	if oldRevisionInt < newRevisionInt {
		revisionHistoryAnnotation := annotations[RevisionHistoryAnnotation]
		oldRevisions := strings.Split(revisionHistoryAnnotation, ",")
		if len(oldRevisions[0]) == 0 {
			annotations[RevisionHistoryAnnotation] = oldRevision
		} else {
			totalLen := len(revisionHistoryAnnotation) + len(oldRevision) + 1
			// index for the starting position in oldRevisions
			start := 0
			for totalLen > revHistoryLimitInChars && start < len(oldRevisions) {
				totalLen = totalLen - len(oldRevisions[start]) - 1
				start++
			}
			if totalLen <= revHistoryLimitInChars {
				oldRevisions = append(oldRevisions[start:], oldRevision)
				annotations[RevisionHistoryAnnotation] = strings.Join(oldRevisions, ",")
			} else {
				logger.Info("Not appending revision due to length limit of %v reached", revHistoryLimitInChars)
			}
		}
	}
	return annotations
}

// copyAnnotationsToEtcdNodeSet copies EtcdNodeDeployment's annotations to EtcdNodeSet's, and returns them.  Note that
// apply and revision annotations are not copied.
func copyAnnotationsToEtcdNodeSet(
	obj client.Object,
	annotations map[string]string,
) map[string]string {
	if annotations == nil {
		annotations = make(map[string]string)
	}
	for k, v := range obj.GetAnnotations() {
		if _, exist := annotations[k]; skipCopyAnnotation(k) || (exist && annotations[k] == v) {
			continue
		}
		annotations[k] = v
	}
	return annotations
}

var annotationsToSkip = map[string]bool{
	RevisionAnnotation:        true,
	RevisionHistoryAnnotation: true,
}

func skipCopyAnnotation(key string) bool {
	return annotationsToSkip[key]
}

// getReplicaCountForEtcdNodeSets returns the sum of Replicas of the given EtcdNodeSets.
func getReplicaCountForEtcdNodeSets(replicaSets []*kubernetesimalv1alpha1.EtcdNodeSet) int32 {
	totalReplicas := int32(0)
	for _, set := range replicaSets {
		if set != nil {
			totalReplicas += *(set.Spec.Replicas)
		}
	}
	return totalReplicas
}

// getAvailableReplicaCountForEtcdNodeSets returns the number of available EtcdNodes corresponding to the given
// EtcdNodeSets.
func getAvailableReplicaCountForEtcdNodeSets(
	ctx context.Context,
	sets []*kubernetesimalv1alpha1.EtcdNodeSet,
) int32 {
	logger := log.FromContext(ctx)
	totalAvailableReplicas := int32(0)
	for _, set := range sets {
		if set != nil && set.Status.AvailableReplicas > 0 {
			logger.Info(
				"Available EtcdNodes are found in EtcdNodeSet",
				"count", set.Status.AvailableReplicas,
				"set", client.ObjectKeyFromObject(set),
			)
			totalAvailableReplicas += set.Status.AvailableReplicas
		}
	}
	return totalAvailableReplicas
}

// getActualReplicaCountForEtcdNodeSets returns the sum of actual replicas of the given replica sets.
func getActualReplicaCountForEtcdNodeSets(replicaSets []*kubernetesimalv1alpha1.EtcdNodeSet) int32 {
	totalActualReplicas := int32(0)
	for _, rs := range replicaSets {
		if rs != nil {
			totalActualReplicas += rs.Status.Replicas
		}
	}
	return totalActualReplicas
}

// getReadyReplicaCountForEtcdNodeSets returns the number of ready pods corresponding to the given replica sets.
func getReadyReplicaCountForEtcdNodeSets(replicaSets []*kubernetesimalv1alpha1.EtcdNodeSet) int32 {
	totalReadyReplicas := int32(0)
	for _, rs := range replicaSets {
		if rs != nil {
			totalReadyReplicas += rs.Status.ReadyReplicas
		}
	}
	return totalReadyReplicas
}

// scaleEtcdNodeSet sets the replicas of an old EtcdNodeSet. Nothing else of an old set is written.
func scaleEtcdNodeSet(
	ctx context.Context,
	c client.Client,
	set *kubernetesimalv1alpha1.EtcdNodeSet,
	newReplicas int32,
) error {
	return updateEtcdNodeSet(ctx, c, set, newReplicas, set.Spec.AsFirstNode)
}

// scaleNewEtcdNodeSet sets the replicas of the new EtcdNodeSet of a deployment, and gives it the mark of the first
// member of the deployment in the same update, or alone when only the mark differs. The EtcdNodeSet controller thus
// sees one replica with the mark or the replicas of the deployment without it, never a mix (ETCD-028).
func scaleNewEtcdNodeSet(
	ctx context.Context,
	c client.Client,
	spec *kubernetesimalv1alpha1.EtcdNodeDeploymentSpec,
	set *kubernetesimalv1alpha1.EtcdNodeSet,
	newReplicas int32,
) error {
	return updateEtcdNodeSet(ctx, c, set, newReplicas, spec.AsFirstNode)
}

// updateEtcdNodeSet sets the replicas of an EtcdNodeSet and whether the EtcdNode that it creates is the first member,
// in one update, when either differs.
func updateEtcdNodeSet(
	ctx context.Context,
	c client.Client,
	set *kubernetesimalv1alpha1.EtcdNodeSet,
	newReplicas int32,
	asFirstNode bool,
) error {
	if *(set.Spec.Replicas) == newReplicas && set.Spec.AsFirstNode == asFirstNode {
		return nil
	}
	if _, _, err := k8s_etcdnodeset.Reconcile(
		ctx,
		c,
		set.Name,
		set.Namespace,
		k8s_etcdnodeset.WithReplicas(newReplicas),
		k8s_etcdnodeset.WithAsFirstNode(asFirstNode),
		k8s_etcdnodeset.WithTemplate(set.Spec.Template),
	); err != nil {
		return fmt.Errorf("unable to scale EtcdNodeSet: %w", err)
	}
	log.FromContext(ctx).Info(
		"EtcdNodeSet was scaled.",
		"etcdNodeSet", client.ObjectKeyFromObject(set).String(),
		"from", *(set.Spec.Replicas),
		"to", newReplicas,
	)
	return nil
}

func filterAliveEtcdNodeSets(sets []*kubernetesimalv1alpha1.EtcdNodeSet) []*kubernetesimalv1alpha1.EtcdNodeSet {
	aliveFilter := func(set *kubernetesimalv1alpha1.EtcdNodeSet) bool {
		return set != nil && set.DeletionTimestamp == nil
	}
	var filtered []*kubernetesimalv1alpha1.EtcdNodeSet
	for i := range sets {
		if aliveFilter(sets[i]) {
			filtered = append(filtered, sets[i])
		}
	}
	return filtered
}

// ReplicaSetsByRevision sorts a list of EtcdNodeSet by revision, using their creation timestamp or name as a tie breaker.
// By using the creation timestamp, this sorts from old to new EtcdNodeSets.
type etcdNodeSetsByRevision []*kubernetesimalv1alpha1.EtcdNodeSet

func (o etcdNodeSetsByRevision) Len() int      { return len(o) }
func (o etcdNodeSetsByRevision) Swap(i, j int) { o[i], o[j] = o[j], o[i] }
func (o etcdNodeSetsByRevision) Less(i, j int) bool {
	revision1, err1 := revision(o[i])
	revision2, err2 := revision(o[j])
	if err1 != nil || err2 != nil || revision1 == revision2 {
		return etcdNodeSetsByCreationTimestamp(o).Less(i, j)
	}
	return revision1 < revision2
}

func finalizeEtcdNodeSets(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdNodeDeploymentStatus,
) (*kubernetesimalv1alpha1.EtcdNodeDeploymentStatus, error) {
	return status, nil
}
