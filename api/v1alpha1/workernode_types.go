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

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WorkerNodeTemplateSpec describes the WorkerNode objects that a WorkerNodeSet creates.
type WorkerNodeTemplateSpec struct {
	// +kubebuilder:pruning:PreserveUnknownFields
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec is the specification of the WorkerNode objects.
	Spec WorkerNodeSpec `json:"spec,omitempty"`
}

// WorkerNodeSpec is the node that the operator wants. The kind is internal: only the operator creates its objects, one
// for each node of a NodePool.
type WorkerNodeSpec struct {
	// BootImage is the disk image that the virtual machine of the node boots from.
	BootImage BootImage `json:"bootImage"`

	// ControlPlaneRef names the ControlPlane object whose cluster the node joins.
	ControlPlaneRef LocalControlPlaneReference `json:"controlPlaneRef"`

	// SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.
	SSHPrivateKeyRef corev1.SecretKeySelector `json:"sshPrivateKeyRef"`
	// SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.
	SSHPublicKeyRef corev1.SecretKeySelector `json:"sshPublicKeyRef"`
}

// WorkerNodeStatus is the state of the node as the operator last saw it.
type WorkerNodeStatus struct {
	// UserDataRef is a reference to the Secret that holds the cloud-init data of the virtual machine.
	//+optional
	UserDataRef *corev1.LocalObjectReference `json:"userDataRef,omitempty"`
	// VirtualMachineInstanceRef is a reference to the VirtualMachineInstance of the node.
	//+optional
	VirtualMachineInstanceRef *corev1.LocalObjectReference `json:"virtualMachineInstanceRef,omitempty"`

	// BootstrapTokenID is the ID of the bootstrap token that the operator created in the workload cluster for the last
	// attempt to join the node, until the operator deletes the token. The secret of the token is not recorded.
	//+optional
	BootstrapTokenID string `json:"bootstrapTokenID,omitempty"`
	// JoinAttempts is how many times the operator has run kubeadm join in the virtual machine of the node.
	//+optional
	JoinAttempts int32 `json:"joinAttempts,omitempty"`
	// LastJoinAttemptTime is when the last attempt to run kubeadm join in the virtual machine of the node ended.
	//+optional
	LastJoinAttemptTime *metav1.Time `json:"lastJoinAttemptTime,omitempty"`

	// Conditions are the conditions of the node: Ready, ImageChecked, Joined, Draining, and NameConflict. Ready is True
	// while the node has passed the check of its image and its Node object in the workload cluster is ready; it is
	// False with the reason VMLost when its virtual machine is gone or has stopped, and the node is then removed.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// The types of the conditions of a WorkerNode.
const (
	// WorkerNodeConditionTypeReady is True while the node has passed the check of its image and the Node object of
	// the node in the workload cluster is ready.
	WorkerNodeConditionTypeReady = "Ready"
	// WorkerNodeConditionTypeImageChecked says whether the virtual machine of the node has passed the check of its
	// image (NP-020). It is absent until the check has had a result, True once the node has passed it, and False with
	// the reason ImageCheckFailed once the node has failed it, with the checks that failed in its message. It does not
	// change after either. It is False with the reason WaitingForControlPlaneVersion while the node waits for its
	// control plane (NP-140), with the versions of the node and of the control plane in its message, and the node is
	// then checked again.
	WorkerNodeConditionTypeImageChecked = "ImageChecked"
	// WorkerNodeConditionTypeJoined says whether the node has joined the workload cluster: True once its Node object
	// exists; False with the reason JoinFailed while the last attempt to join it failed, with the last line of what
	// kubeadm join printed on its standard error in its message; and False with the reason WaitingForNode after
	// kubeadm join succeeded and before the Node object exists. It is absent before the first attempt.
	WorkerNodeConditionTypeJoined = "Joined"
	// WorkerNodeConditionTypeNameConflict is True while an object that the operator would create for the node under
	// an expected name exists and is not owned by the operator. Its message names the object.
	WorkerNodeConditionTypeNameConflict = "NameConflict"
	// WorkerNodeConditionTypeDraining says how the drain of a node that is being removed goes (NP-040 to NP-042):
	// True with the reason Draining while the operator waits for the Pods of the node to be evicted, True with the
	// reason DrainBlocked while the last eviction of a Pod on the node was refused, with the node and the Pods in its
	// message, and False with the reason Drained once nothing is left to evict, or when the node needs no drain. It is
	// absent until the node is being removed.
	WorkerNodeConditionTypeDraining = "Draining"
)

// The reasons of the conditions of a WorkerNode.
const (
	// WorkerNodeReasonNodeReady is the reason of Ready when it is True.
	WorkerNodeReasonNodeReady = "NodeReady"
	// WorkerNodeReasonNodeNotReady is the reason of Ready when it is False.
	WorkerNodeReasonNodeNotReady = "NodeNotReady"
	// WorkerNodeReasonVMLost is the reason of Ready when it is False because the virtual machine of the node is lost:
	// its VirtualMachineInstance no longer exists, or has the phase Succeeded or Failed. A node whose virtual machine
	// is lost stays so, and is removed (NP-100).
	WorkerNodeReasonVMLost = "VMLost"
	// WorkerNodeReasonImageCheckPassed is the reason of ImageChecked when it is True.
	WorkerNodeReasonImageCheckPassed = "ImageCheckPassed"
	// WorkerNodeReasonImageCheckFailed is the reason of ImageChecked when the node has failed the check.
	WorkerNodeReasonImageCheckFailed = "ImageCheckFailed"
	// WorkerNodeReasonWaitingForControlPlaneVersion is the reason of ImageChecked while the node waits for its control
	// plane: its versions are ahead of the version that the control plane is at, or the control plane has reported no
	// version yet (NP-140).
	WorkerNodeReasonWaitingForControlPlaneVersion = "WaitingForControlPlaneVersion"
	// WorkerNodeReasonNodeJoined is the reason of Joined when it is True.
	WorkerNodeReasonNodeJoined = "NodeJoined"
	// WorkerNodeReasonJoinFailed is the reason of Joined when it is False.
	WorkerNodeReasonJoinFailed = "JoinFailed"
	// WorkerNodeReasonWaitingForNode is the reason of Joined when it is False after kubeadm join succeeded.
	WorkerNodeReasonWaitingForNode = "WaitingForNode"
	// WorkerNodeReasonObjectNotOwned is the reason of NameConflict when it is True.
	WorkerNodeReasonObjectNotOwned = "ObjectNotOwned"
	// WorkerNodeReasonNoConflict is the reason of NameConflict when it is False.
	WorkerNodeReasonNoConflict = "NoConflict"
	// WorkerNodeReasonDraining is the reason of Draining while the operator waits for the Pods of the node to be
	// evicted.
	WorkerNodeReasonDraining = "Draining"
	// WorkerNodeReasonDrainBlocked is the reason of Draining while the last eviction of a Pod on the node was refused.
	WorkerNodeReasonDrainBlocked = "DrainBlocked"
	// WorkerNodeReasonDrained is the reason of Draining when it is False.
	WorkerNodeReasonDrained = "Drained"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// WorkerNode is one node of a NodePool: a virtual machine that joins the workload cluster of a ControlPlane object.
// Only the operator creates its objects; read them to see how one node is doing.
type WorkerNode struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkerNodeSpec   `json:"spec,omitempty"`
	Status WorkerNodeStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// WorkerNodeList contains a list of WorkerNode
type WorkerNodeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkerNode `json:"items"`
}

func init() {
	register(&WorkerNode{}, &WorkerNodeList{})
}

// IsReady reports whether the condition Ready is True.
func (status *WorkerNodeStatus) IsReady() bool {
	return meta.IsStatusConditionTrue(status.Conditions, WorkerNodeConditionTypeReady)
}

// WithReady returns the status with the condition Ready set, by a writer that read the given generation of the
// object.
func (status *WorkerNodeStatus) WithReady(generation int64, ready bool, message string) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeReady, ready,
		WorkerNodeReasonNodeReady, WorkerNodeReasonNodeNotReady, message,
	)
}

// IsVMLost reports whether the virtual machine of the node is lost: whether the condition Ready is False with the
// reason VMLost.
func (status *WorkerNodeStatus) IsVMLost() bool {
	condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeReady)
	return condition != nil && condition.Status == metav1.ConditionFalse && condition.Reason == WorkerNodeReasonVMLost
}

// WithVMLost returns the status with the condition Ready set to False with the reason VMLost and a message, by a
// writer that read the given generation of the object.
func (status *WorkerNodeStatus) WithVMLost(generation int64, message string) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeReady, false,
		WorkerNodeReasonNodeReady, WorkerNodeReasonVMLost, message,
	)
}

// IsDrained reports whether the condition Draining is False: whether the drain of the node has finished, or the node
// needs none.
func (status *WorkerNodeStatus) IsDrained() bool {
	condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeDraining)
	return condition != nil && condition.Status == metav1.ConditionFalse
}

// DrainBlocked returns the message of the condition Draining while the last eviction of a Pod on the node was refused,
// and an empty string otherwise.
func (status *WorkerNodeStatus) DrainBlocked() string {
	condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeDraining)
	if condition != nil && condition.Status == metav1.ConditionTrue && condition.Reason == WorkerNodeReasonDrainBlocked {
		return condition.Message
	}
	return ""
}

// WithDraining returns the status with the condition Draining set to True, by a writer that read the given generation
// of the object: with the reason DrainBlocked and the message when blocked is not empty, and with the reason Draining
// otherwise.
func (status *WorkerNodeStatus) WithDraining(generation int64, blocked string) *WorkerNodeStatus {
	reason, message := WorkerNodeReasonDraining, "waiting for the Pods of the node to be evicted"
	if blocked != "" {
		reason, message = WorkerNodeReasonDrainBlocked, blocked
	}
	return status.withCondition(generation, WorkerNodeConditionTypeDraining, true, reason, WorkerNodeReasonDrained,
		message)
}

// WithDrained returns the status with the condition Draining set to False with a message, by a writer that read the
// given generation of the object.
func (status *WorkerNodeStatus) WithDrained(generation int64, message string) *WorkerNodeStatus {
	return status.withCondition(generation, WorkerNodeConditionTypeDraining, false,
		WorkerNodeReasonDraining, WorkerNodeReasonDrained, message)
}

// ImageCheck returns the condition ImageChecked, or nil while the check of the image has had no result.
func (status *WorkerNodeStatus) ImageCheck() *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeImageChecked)
}

// HasFailedImageCheck reports whether the node has failed the check of its image. A node that waits for its control
// plane has not.
func (status *WorkerNodeStatus) HasFailedImageCheck() bool {
	condition := status.ImageCheck()
	return condition != nil && condition.Status == metav1.ConditionFalse &&
		condition.Reason == WorkerNodeReasonImageCheckFailed
}

// HasImageCheckResult reports whether the check of the image of the node has had a result that does not change: the
// node has passed it or failed it.
func (status *WorkerNodeStatus) HasImageCheckResult() bool {
	condition := status.ImageCheck()
	return condition != nil && condition.Reason != WorkerNodeReasonWaitingForControlPlaneVersion
}

// WaitingForControlPlane returns the message of the condition ImageChecked while the node waits for its control
// plane, and an empty string otherwise.
func (status *WorkerNodeStatus) WaitingForControlPlane() string {
	condition := status.ImageCheck()
	if condition != nil && condition.Status == metav1.ConditionFalse &&
		condition.Reason == WorkerNodeReasonWaitingForControlPlaneVersion {
		return condition.Message
	}
	return ""
}

// WithImageCheckWaiting returns the status with the condition ImageChecked set to False with the reason
// WaitingForControlPlaneVersion and a message, by a writer that read the given generation of the object.
func (status *WorkerNodeStatus) WithImageCheckWaiting(generation int64, message string) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeImageChecked, false,
		WorkerNodeReasonImageCheckPassed, WorkerNodeReasonWaitingForControlPlaneVersion, message,
	)
}

// WithImageChecked returns the status with the condition ImageChecked set, by a writer that read the given generation
// of the object: True when the node passed the check, and False with the message otherwise.
func (status *WorkerNodeStatus) WithImageChecked(generation int64, passed bool, message string) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeImageChecked, passed,
		WorkerNodeReasonImageCheckPassed, WorkerNodeReasonImageCheckFailed, message,
	)
}

// HasJoined reports whether the condition Joined is True.
func (status *WorkerNodeStatus) HasJoined() bool {
	return meta.IsStatusConditionTrue(status.Conditions, WorkerNodeConditionTypeJoined)
}

// JoinFailure returns the message of the condition Joined while the last attempt to join the node failed, and an
// empty string otherwise.
func (status *WorkerNodeStatus) JoinFailure() string {
	condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeJoined)
	if condition != nil && condition.Status == metav1.ConditionFalse && condition.Reason == WorkerNodeReasonJoinFailed {
		return condition.Message
	}
	return ""
}

// IsWaitingForNode reports whether kubeadm join succeeded and the Node object of the node does not exist yet.
func (status *WorkerNodeStatus) IsWaitingForNode() bool {
	condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeJoined)
	return condition != nil && condition.Status == metav1.ConditionFalse &&
		condition.Reason == WorkerNodeReasonWaitingForNode
}

// WithJoined returns the status with the condition Joined set to True, by a writer that read the given generation of
// the object.
func (status *WorkerNodeStatus) WithJoined(generation int64) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeJoined, true,
		WorkerNodeReasonNodeJoined, WorkerNodeReasonJoinFailed, "",
	)
}

// WithJoinFailed returns the status with the condition Joined set to False with the reason JoinFailed and a message,
// by a writer that read the given generation of the object.
func (status *WorkerNodeStatus) WithJoinFailed(generation int64, message string) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeJoined, false,
		WorkerNodeReasonNodeJoined, WorkerNodeReasonJoinFailed, message,
	)
}

// WithWaitingForNode returns the status with the condition Joined set to False with the reason WaitingForNode, by a
// writer that read the given generation of the object.
func (status *WorkerNodeStatus) WithWaitingForNode(generation int64) *WorkerNodeStatus {
	return status.withCondition(
		generation, WorkerNodeConditionTypeJoined, false,
		WorkerNodeReasonNodeJoined, WorkerNodeReasonWaitingForNode,
		"kubeadm join succeeded, and the Node object does not exist yet",
	)
}

// NameConflict returns the message of the condition NameConflict while it is True, and an empty string otherwise.
func (status *WorkerNodeStatus) NameConflict() string {
	if condition := meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeNameConflict); condition != nil &&
		condition.Status == metav1.ConditionTrue {
		return condition.Message
	}
	return ""
}

// WithNameConflict returns the status with the condition NameConflict set, by a writer that read the given generation
// of the object: True with the message when the message is not empty, and False otherwise. The condition is only
// added when there is a conflict, so that a node that never had one does not have it.
func (status *WorkerNodeStatus) WithNameConflict(generation int64, message string) *WorkerNodeStatus {
	if message == "" && meta.FindStatusCondition(status.Conditions, WorkerNodeConditionTypeNameConflict) == nil {
		return status.DeepCopy()
	}
	return status.withCondition(
		generation, WorkerNodeConditionTypeNameConflict, message != "",
		WorkerNodeReasonObjectNotOwned, WorkerNodeReasonNoConflict, message,
	)
}

// withCondition returns the status with a condition set to True with the reason ifTrue, or to False with the reason
// ifFalse. Its lastTransitionTime changes only when its status changes.
func (status *WorkerNodeStatus) withCondition(
	generation int64,
	conditionType string,
	value bool,
	ifTrue, ifFalse string,
	message string,
) *WorkerNodeStatus {
	newStatus := status.DeepCopy()
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             ifFalse,
		Message:            conditionMessage(message),
	}
	if value {
		condition.Status = metav1.ConditionTrue
		condition.Reason = ifTrue
	}
	meta.SetStatusCondition(&newStatus.Conditions, condition)
	return newStatus
}
