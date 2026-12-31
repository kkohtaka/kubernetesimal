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

package nodepool

import (
	"fmt"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// bootImageCounts is what the controller counts of the WorkerNode objects of a node pool for the condition
// BootImageUpToDate (NP-050). Every WorkerNode object counts, also one that is being deleted, since a node exists
// until it is removed.
type bootImageCounts struct {
	// upToDate is the number of WorkerNode objects that boot from spec.bootImage and are ready, and all the number
	// of WorkerNode objects.
	upToDate, all int
	// checkFailed names the first WorkerNode object, in the order of their names, that boots from spec.bootImage and
	// has failed the check of its image, and checkFailure is the message of that check.
	checkFailed, checkFailure string
	// waiting names the first WorkerNode object, in the order of their names, that boots from spec.bootImage and
	// waits for the control plane, and waitingVersions is the message of its condition ImageChecked.
	waiting, waitingVersions string
	// newNotReady names the first WorkerNode object, in the order of their names, that boots from spec.bootImage and is
	// not ready.
	newNotReady string
}

// add adds a WorkerNode object of a node pool to the counts of the condition BootImageUpToDate. The nodes
// are added in the order of their names.
func (counts *bootImageCounts) add(pool *kubernetesimalv1alpha1.NodePool, node *kubernetesimalv1alpha1.WorkerNode) {
	counts.all++
	// A node boots from spec.bootImage when its image is the same kind of source with the same reference.
	if !apiequality.Semantic.DeepEqual(node.Spec.BootImage, pool.Spec.BootImage) {
		return
	}
	ready := node.Status.IsReady()
	switch {
	case ready:
		counts.upToDate++
	case node.Status.HasFailedImageCheck() && counts.checkFailed == "":
		counts.checkFailed, counts.checkFailure = node.Name, node.Status.ImageCheck().Message
	case node.Status.WaitingForControlPlane() != "" && counts.waiting == "":
		counts.waiting, counts.waitingVersions = node.Name, node.Status.WaitingForControlPlane()
	}
	if !ready && counts.newNotReady == "" {
		counts.newNotReady = node.Name
	}
}

// setBootImageUpToDate sets the condition BootImageUpToDate of the status of a node pool (NP-050): True when the pool
// has the desired number of nodes, and every node boots from spec.bootImage and is ready, and otherwise False with the
// first reason of the table of NP-050 that applies. A node pool that is being deleted wants no node, as for Ready.
func setBootImageUpToDate(
	status *kubernetesimalv1alpha1.NodePoolStatus,
	pool *kubernetesimalv1alpha1.NodePool,
	claimFound bool,
	counts *nodeCounts,
) {
	desired := desiredNodes(pool)
	images := &counts.bootImage
	condition := metav1.Condition{
		Type:               kubernetesimalv1alpha1.NodePoolConditionTypeBootImageUpToDate,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: pool.Generation,
	}
	switch {
	case counts.active == desired && images.upToDate == images.all:
		condition.Status = metav1.ConditionTrue
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonNodesUpToDate
		condition.Message = upToDateMessage(desired, images.all)
	case !claimFound:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonPersistentVolumeClaimNotFound
		condition.Message = fmt.Sprintf("the PersistentVolumeClaim %s does not exist",
			pool.Spec.BootImage.PersistentVolumeClaim.Name)
	case images.checkFailed != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonImageCheckFailed
		condition.Message = fmt.Sprintf("the node %s failed the check of its image: %s",
			images.checkFailed, images.checkFailure)
	case images.waiting != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonWaitingForControlPlaneVersion
		condition.Message = fmt.Sprintf("the node %s waits for the control plane: %s",
			images.waiting, images.waitingVersions)
	case counts.drainBlocked != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonDrainBlocked
		condition.Message = fmt.Sprintf("the drain of the node %s is blocked: %s",
			counts.drainBlocked, counts.drainBlockage)
	case images.newNotReady != "":
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonNewNodeNotReady
		condition.Message = fmt.Sprintf("the node %s boots from spec.bootImage and is not ready", images.newNotReady)
	default:
		condition.Reason = kubernetesimalv1alpha1.NodePoolReasonReplacing
		condition.Message = replacingMessage(desired, images.all, images.upToDate)
	}
	meta.SetStatusCondition(&status.Conditions, condition)
}

// upToDateMessage is the message of BootImageUpToDate when it is True: the pool has the desired number of nodes, and
// all of the nodes that exist, which are more than the desired number when some are being removed, boot from
// spec.bootImage and are ready.
func upToDateMessage(desired, all int) string {
	switch {
	case desired == 0 && all == 0:
		return "no node is desired, and none exists"
	case desired == 0 && all == 1:
		return "no node is desired, and the 1 node that is being removed boots from spec.bootImage and is ready"
	case desired == 0:
		return fmt.Sprintf(
			"no node is desired, and the %d nodes that are being removed boot from spec.bootImage and are ready", all)
	case desired == 1:
		return "the 1 node boots from spec.bootImage and is ready"
	default:
		return fmt.Sprintf("all %d nodes boot from spec.bootImage and are ready", desired)
	}
}

// replacingMessage is the message of BootImageUpToDate with the reason Replacing: how many nodes exist for how many
// desired, and how many of them boot from spec.bootImage and are ready. With this reason every node from
// spec.bootImage is ready, so that the others boot from an old image. The message reads as well for a scale-up or a
// scale-down, where every node may be from spec.bootImage, as for a replacement.
func replacingMessage(desired, all, upToDate int) string {
	switch {
	case all == 0:
		return fmt.Sprintf("no node exists for %d desired", desired)
	case all == 1 && upToDate == 1:
		return fmt.Sprintf("1 node exists for %d desired, and it boots from spec.bootImage and is ready", desired)
	case all == 1:
		return fmt.Sprintf("1 node exists for %d desired, and it does not boot from spec.bootImage", desired)
	}
	var images string
	switch upToDate {
	case all:
		images = "all of them boot from spec.bootImage and are ready"
	case 0:
		images = "none of them boots from spec.bootImage"
	case 1:
		images = "1 of them boots from spec.bootImage and is ready"
	default:
		images = fmt.Sprintf("%d of them boot from spec.bootImage and are ready", upToDate)
	}
	return fmt.Sprintf("%d nodes exist for %d desired, and %s", all, desired, images)
}
