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

package workernodedeployment

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strconv"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/hash"
	"github.com/kkohtaka/kubernetesimal/intconv"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_workernodeset "github.com/kkohtaka/kubernetesimal/k8s/workernodeset"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

const (
	// TemplateHashLabel is the key of the label that is added to each WorkerNodeSet and to the template of its
	// WorkerNode objects. Its value is the hash of the template, which also makes the name of the WorkerNodeSet unique.
	TemplateHashLabel = "worker-node-template-hash"

	// RevisionAnnotation is the revision of a WorkerNodeSet, which records the order in which the templates of a
	// WorkerNodeDeployment were rolled out.
	RevisionAnnotation = "workernodedeployment.kubernetesimal.kkohtaka.org/revision"
)

func reconcileWorkerNodeSets(
	ctx context.Context,
	c client.Client,
	deployment *kubernetesimalv1alpha1.WorkerNodeDeployment,
	status *kubernetesimalv1alpha1.WorkerNodeDeploymentStatus,
) (*kubernetesimalv1alpha1.WorkerNodeDeploymentStatus, error) {
	ctx, span := tracing.FromContext(ctx).Start(ctx, "reconcileWorkerNodeSets")
	defer span.End()

	sets, err := getWorkerNodeSets(ctx, c, deployment)
	if err != nil {
		return nil, err
	}
	newSet, oldSets, collision, err := getNewWorkerNodeSet(ctx, c, deployment, sets, status)
	if err != nil {
		return nil, err
	}
	if collision {
		if status.CollisionCount == nil {
			status.CollisionCount = new(int32)
		}
		*status.CollisionCount++
		// Nothing that the controller watches changes after a collision, so it tries again by itself, with the new
		// collision count in the status.
		return status, errors.NewRequeueError("found a hash collision").WithDelay(collisionDelay)
	}
	if newRevision, err := revision(newSet); err == nil {
		status.Revision = &newRevision
	}

	// Clip oldSets so that appending newSet never writes into the backing array of oldSets.
	allSets := append(slices.Clip(oldSets), newSet)
	counts, err := countWorkerNodes(ctx, c, deployment.Namespace, allSets)
	if err != nil {
		return nil, err
	}
	if deployment.Spec.Paused {
		// No WorkerNode object is created or removed. A WorkerNodeSet that would create one is lowered to the ones
		// that it has.
		for _, set := range allSets {
			if count := counts[set.UID]; int(*set.Spec.Replicas) > count.active {
				if err := scaleWorkerNodeSet(ctx, c, set, intconv.ClampToInt32(count.active)); err != nil {
					return nil, err
				}
			}
		}
	} else if err := stepRollout(ctx, c, *deployment.Spec.Replicas, newSet, oldSets, counts); err != nil {
		return nil, err
	}

	newStatus := &kubernetesimalv1alpha1.WorkerNodeDeploymentStatus{
		ObservedGeneration: deployment.Generation,
		CollisionCount:     status.CollisionCount,
		Revision:           status.Revision,
	}
	oldNodes := 0
	for _, set := range allSets {
		count := counts[set.UID]
		newStatus.Replicas += intconv.ClampToInt32(count.active)
		newStatus.ReadyReplicas += intconv.ClampToInt32(count.ready)
		if set.UID == newSet.UID {
			newStatus.UpdatedReplicas = intconv.ClampToInt32(count.active)
		} else {
			oldNodes += count.active + count.deleting
		}
	}
	// The old WorkerNodeSets are cleaned up once none of them has a node left.
	if oldNodes == 0 {
		if err := cleanupDeployment(ctx, c, deployment, oldSets); err != nil {
			return nil, err
		}
	}
	return newStatus, nil
}

// workerNodeCounts counts the WorkerNode objects of one WorkerNodeSet.
type workerNodeCounts struct {
	// active is the number of WorkerNode objects that are not being deleted.
	active int
	// ready is the number of active WorkerNode objects that are ready.
	ready int
	// deleting is the number of WorkerNode objects that are being deleted.
	deleting int
}

// countWorkerNodes counts the WorkerNode objects of each of the given WorkerNodeSets, by the UID of the set.
func countWorkerNodes(
	ctx context.Context,
	c client.Client,
	namespace string,
	sets []*kubernetesimalv1alpha1.WorkerNodeSet,
) (map[types.UID]*workerNodeCounts, error) {
	counts := make(map[types.UID]*workerNodeCounts, len(sets))
	for _, set := range sets {
		counts[set.UID] = &workerNodeCounts{}
	}
	var nodes kubernetesimalv1alpha1.WorkerNodeList
	if err := c.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("unable to list WorkerNodes: %w", err)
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

// stepRollout takes a step towards replicas WorkerNode objects of the new WorkerNodeSet and none of the old ones.
// Unlike etcd members, nodes join and become ready independently (decision 30 of docs/specs/nodepool/plan.md):
//
//   - The new WorkerNodeSet grows to replicas at once, without waiting for its nodes to become ready, as long as
//     the nodes of all WorkerNodeSets stay within replicas, plus one while old nodes are left.
//   - Old WorkerNodeSets never grow.
//   - Nodes are removed one at a time: nothing is removed while a node is being deleted.
//   - An old node that is not ready is removed first. That does not make the pool less available.
//   - While the pool has more nodes than replicas, plus one while old nodes are left, a node is removed in the order
//     of NP-092: a new node that is not ready, then an old node, then the new node that was created last. Old nodes
//     that are not ready are gone by then, so the old node that is removed is ready, and so are all others.
//   - Otherwise, an old node that is ready is removed only while more than replicas nodes are ready, so that a
//     replacement never leaves fewer than replicas ready nodes.
func stepRollout(
	ctx context.Context,
	c client.Client,
	replicas int32,
	newSet *kubernetesimalv1alpha1.WorkerNodeSet,
	oldSets []*kubernetesimalv1alpha1.WorkerNodeSet,
	counts map[types.UID]*workerNodeCounts,
) error {
	desired := int(replicas)
	total, ready, deleting := 0, 0, 0
	for _, count := range counts {
		total += count.active
		ready += count.ready
		deleting += count.deleting
	}

	sort.Sort(workerNodeSetsByCreationTimestamp(oldSets))
	for _, set := range oldSets {
		if count := counts[set.UID]; int(*set.Spec.Replicas) > count.active {
			if err := scaleWorkerNodeSet(ctx, c, set, intconv.ClampToInt32(count.active)); err != nil {
				return err
			}
		}
	}

	newCount := counts[newSet.UID]
	oldTotal := total - newCount.active
	limit := desired
	if oldTotal > 0 {
		limit++
	}
	if deleting == 0 {
		for _, set := range oldSets {
			if count := counts[set.UID]; count.ready < count.active {
				return scaleWorkerNodeSet(ctx, c, set, intconv.ClampToInt32(count.active-1))
			}
		}
		if total > limit && newCount.ready < newCount.active {
			// The new set removes a node that is not ready first.
			return scaleWorkerNodeSet(ctx, c, newSet, intconv.ClampToInt32(newCount.active-1))
		}
		if total > limit || (oldTotal > 0 && ready > desired) {
			for _, set := range oldSets {
				if count := counts[set.UID]; count.active > 0 {
					return scaleWorkerNodeSet(ctx, c, set, intconv.ClampToInt32(count.active-1))
				}
			}
		}
		if total > limit {
			// The new set removes the node that was created last.
			return scaleWorkerNodeSet(ctx, c, newSet, intconv.ClampToInt32(newCount.active-1))
		}
	}

	target := newCount.active
	if room := limit - total; target < desired && room > 0 {
		target = min(desired, target+room)
	}
	return scaleWorkerNodeSet(ctx, c, newSet, intconv.ClampToInt32(target))
}

// getWorkerNodeSets returns the WorkerNodeSets that a WorkerNodeDeployment controls.
func getWorkerNodeSets(
	ctx context.Context,
	c client.Client,
	deployment *kubernetesimalv1alpha1.WorkerNodeDeployment,
) ([]*kubernetesimalv1alpha1.WorkerNodeSet, error) {
	var list kubernetesimalv1alpha1.WorkerNodeSetList
	if err := c.List(ctx, &list, client.InNamespace(deployment.Namespace)); err != nil {
		return nil, fmt.Errorf("unable to list WorkerNodeSets: %w", err)
	}
	var sets []*kubernetesimalv1alpha1.WorkerNodeSet
	for i := range list.Items {
		if metav1.IsControlledBy(&list.Items[i], deployment) {
			sets = append(sets, &list.Items[i])
		}
	}
	return sets, nil
}

type workerNodeSetsByCreationTimestamp []*kubernetesimalv1alpha1.WorkerNodeSet

func (o workerNodeSetsByCreationTimestamp) Len() int      { return len(o) }
func (o workerNodeSetsByCreationTimestamp) Swap(i, j int) { o[i], o[j] = o[j], o[i] }
func (o workerNodeSetsByCreationTimestamp) Less(i, j int) bool {
	if o[i].CreationTimestamp.Equal(&o[j].CreationTimestamp) {
		return o[i].Name < o[j].Name
	}
	return o[i].CreationTimestamp.Before(&o[j].CreationTimestamp)
}

// getNewWorkerNodeSet returns the WorkerNodeSet of the template of a WorkerNodeDeployment, which it creates unless it
// exists, with a revision after the revisions of the old ones, and the other WorkerNodeSets. It reports a collision
// when a WorkerNodeSet of the name exists that is not the one of the template.
func getNewWorkerNodeSet(
	ctx context.Context,
	c client.Client,
	deployment *kubernetesimalv1alpha1.WorkerNodeDeployment,
	sets []*kubernetesimalv1alpha1.WorkerNodeSet,
	status *kubernetesimalv1alpha1.WorkerNodeDeploymentStatus,
) (*kubernetesimalv1alpha1.WorkerNodeSet, []*kubernetesimalv1alpha1.WorkerNodeSet, bool, error) {
	sort.Sort(workerNodeSetsByCreationTimestamp(sets))
	var existing *kubernetesimalv1alpha1.WorkerNodeSet
	var oldSets []*kubernetesimalv1alpha1.WorkerNodeSet
	for _, set := range sets {
		if existing == nil && equalIgnoreHash(&set.Spec.Template, &deployment.Spec.Template) {
			existing = set
			continue
		}
		oldSets = append(oldSets, set)
	}
	newRevision := strconv.FormatInt(maxRevision(oldSets)+1, 10)

	if existing != nil {
		// A WorkerNodeSet that becomes the new one again gets a new revision.
		current, err := revision(existing)
		if err != nil || current < maxRevision(oldSets) {
			_, updated, err := k8s_workernodeset.Reconcile(ctx, c, existing.Name, existing.Namespace,
				k8s_object.WithAnnotation(RevisionAnnotation, newRevision))
			if err != nil {
				return nil, nil, false, fmt.Errorf("unable to update the revision of a WorkerNodeSet: %w", err)
			}
			return updated, oldSets, false, nil
		}
		return existing, oldSets, false, nil
	}

	template := *deployment.Spec.Template.DeepCopy()
	templateHash := computeHash(&template, status.CollisionCount)
	template.Labels = cloneAndAddLabel(template.Labels, TemplateHashLabel, templateHash)
	opRes, newSet, err := k8s_workernodeset.CreateOnlyIfNotExist(
		ctx,
		c,
		deployment.Name+"-"+templateHash,
		deployment.Namespace,
		k8s_object.WithAnnotation(RevisionAnnotation, newRevision),
		k8s_object.WithLabels(template.Labels),
		k8s_object.WithOwner(deployment, c.Scheme()),
		k8s_workernodeset.WithReplicas(0),
		k8s_workernodeset.WithTemplate(template),
	)
	if err != nil {
		return nil, nil, false, fmt.Errorf("unable to create WorkerNodeSet: %w", err)
	}
	if opRes == controllerutil.OperationResultNone {
		// A WorkerNodeSet of the name exists. It is the new one when the WorkerNodeDeployment controls it and its
		// template is the one of the WorkerNodeDeployment, which a slow cache may not have shown. Otherwise the hash
		// collided.
		if !metav1.IsControlledBy(newSet, deployment) ||
			!equalIgnoreHash(&deployment.Spec.Template, &newSet.Spec.Template) {
			return nil, nil, true, nil
		}
	}
	log.FromContext(ctx).V(2).Info("The new WorkerNodeSet is ready.", "set", newSet.Name)
	return newSet, oldSets, false, nil
}

// computeHash returns a hash of a template and a collision count, encoded so that it reads as no word.
func computeHash(template *kubernetesimalv1alpha1.WorkerNodeTemplateSpec, collisionCount *int32) string {
	hasher := fnv.New32a()
	hash.DeepHashObject(hasher, template)
	if collisionCount != nil {
		// binary.Write and the Write of a hash.Hash never return an error for a fixed-size value.
		_ = binary.Write(hasher, binary.LittleEndian, *collisionCount)
	}
	return rand.SafeEncodeString(fmt.Sprint(hasher.Sum32()))
}

// equalIgnoreHash reports whether two templates are equal, apart from the label of the hash.
func equalIgnoreHash(template1, template2 *kubernetesimalv1alpha1.WorkerNodeTemplateSpec) bool {
	t1, t2 := template1.DeepCopy(), template2.DeepCopy()
	delete(t1.Labels, TemplateHashLabel)
	delete(t2.Labels, TemplateHashLabel)
	return apiequality.Semantic.DeepEqual(t1, t2)
}

func cloneAndAddLabel(labels map[string]string, key, value string) map[string]string {
	cloned := make(map[string]string, len(labels)+1)
	for k, v := range labels {
		cloned[k] = v
	}
	cloned[key] = value
	return cloned
}

// maxRevision returns the highest revision of the WorkerNodeSets, skipping the ones whose revision cannot be read.
func maxRevision(sets []*kubernetesimalv1alpha1.WorkerNodeSet) int64 {
	var highest int64
	for _, set := range sets {
		if v, err := revision(set); err == nil && v > highest {
			highest = v
		}
	}
	return highest
}

// revision returns the revision of a WorkerNodeSet, or zero when it has none.
func revision(set *kubernetesimalv1alpha1.WorkerNodeSet) (int64, error) {
	v, ok := set.Annotations[RevisionAnnotation]
	if !ok {
		return 0, nil
	}
	return strconv.ParseInt(v, 10, 64)
}

// scaleWorkerNodeSet sets the replicas of a WorkerNodeSet.
func scaleWorkerNodeSet(
	ctx context.Context,
	c client.Client,
	set *kubernetesimalv1alpha1.WorkerNodeSet,
	replicas int32,
) error {
	if *set.Spec.Replicas == replicas {
		return nil
	}
	if _, _, err := k8s_workernodeset.Reconcile(ctx, c, set.Name, set.Namespace,
		k8s_workernodeset.WithReplicas(replicas)); err != nil {
		return fmt.Errorf("unable to scale WorkerNodeSet: %w", err)
	}
	log.FromContext(ctx).Info("WorkerNodeSet was scaled.", "set", set.Name, "from", *set.Spec.Replicas, "to", replicas)
	return nil
}

// cleanupDeployment deletes the old WorkerNodeSets without nodes beyond the revision history limit, oldest first.
func cleanupDeployment(
	ctx context.Context,
	c client.Client,
	deployment *kubernetesimalv1alpha1.WorkerNodeDeployment,
	oldSets []*kubernetesimalv1alpha1.WorkerNodeSet,
) error {
	if deployment.Spec.RevisionHistoryLimit == nil {
		return nil
	}
	var cleanable []*kubernetesimalv1alpha1.WorkerNodeSet
	for _, set := range oldSets {
		if set.DeletionTimestamp.IsZero() && *set.Spec.Replicas == 0 {
			cleanable = append(cleanable, set)
		}
	}
	sort.SliceStable(cleanable, func(i, j int) bool {
		ri, _ := revision(cleanable[i])
		rj, _ := revision(cleanable[j])
		return ri < rj
	})
	for i := 0; i < len(cleanable)-int(*deployment.Spec.RevisionHistoryLimit); i++ {
		if err := c.Delete(ctx, cleanable[i]); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("unable to delete an old WorkerNodeSet: %w", err)
		}
	}
	return nil
}
