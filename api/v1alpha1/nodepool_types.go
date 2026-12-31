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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LocalControlPlaneReference names a ControlPlane object in the namespace of the object that refers to it.
// +structType=atomic
type LocalControlPlaneReference struct {
	// Name is the name of the ControlPlane object.
	//+kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// NodePoolSpec is the node pool that you want: the cluster that its nodes join, their number, and the image that they
// boot from.
type NodePoolSpec struct {
	// ControlPlaneRef names the ControlPlane object in the same namespace whose workload cluster the nodes join. While
	// that control plane is not available, the operator creates no node and removes no node that has joined. It cannot
	// be changed.
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.controlPlaneRef cannot be changed"
	ControlPlaneRef LocalControlPlaneReference `json:"controlPlaneRef"`

	// Replicas is the number of nodes. When it grows, the operator creates the missing nodes at once. When it shrinks,
	// the operator drains and removes nodes one at a time: first nodes that are not ready, then nodes from an older
	// boot image, then the newest. Zero removes every node and keeps the NodePool object.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=0
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// BootImage is the disk image that the virtual machines of the nodes boot from. The image must use cgroup v2 and
	// run containerd, and have kubelet and kubeadm of the version of the control plane. A node that fails this check
	// does not join, and is kept so that you can inspect it. A change replaces every node: the operator creates a new
	// node, waits until it is ready, and then drains and removes an old one.
	BootImage BootImage `json:"bootImage"`
}

// NodePoolStatus is the state of the node pool as the operator last saw it. The operator writes it.
type NodePoolStatus struct {
	// Replicas is the number of nodes, without the nodes that are being removed.
	//+optional
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of those nodes that are ready: the node passed the check of its image, and its Node
	// object in the workload cluster is ready.
	//+optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Conditions are the conditions of the node pool. Ready is True, with the reason NodesReady, when the control plane
	// is available, no node is being removed, and the pool has spec.replicas nodes, all ready. Otherwise it is False
	// with the reason ControlPlaneNotFound, ControlPlaneNotAvailable, WaitingForControlPlaneVersion, JoinFailed,
	// DrainBlocked, NodeNotReady, ScalingUp, or ScalingDown. BootImageUpToDate is True, with the reason NodesUpToDate,
	// when the pool has spec.replicas nodes and all of them boot from spec.bootImage and are ready. Otherwise it is
	// False with the reason PersistentVolumeClaimNotFound, ImageCheckFailed, WaitingForControlPlaneVersion,
	// DrainBlocked, NewNodeNotReady, or Replacing. WaitingForControlPlaneVersion says that a node waits until the
	// control plane is at a version that accepts the kubelet and kubeadm of its image. The message of a
	// condition that is False names the node or the object. NameConflict exists once an object that the operator would
	// create under its name was found and not owned by the operator: True with the reason ObjectNotOwned and the object
	// in its message while it is there, then False with the reason NoConflict.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// The types of the conditions of a node pool (NP-050, NP-121, NP-133).
const (
	// NodePoolConditionTypeReady is True when the node pool has the desired number of nodes, all of them ready.
	NodePoolConditionTypeReady = "Ready"
	// NodePoolConditionTypeBootImageUpToDate is True when every node boots from spec.bootImage and is ready.
	NodePoolConditionTypeBootImageUpToDate = "BootImageUpToDate"
	// NodePoolConditionTypeNameConflict is True while an object with an expected name exists and is not owned by the
	// operator.
	NodePoolConditionTypeNameConflict = "NameConflict"
)

// The reasons of the conditions of a node pool (NP-050, NP-121, NP-133).
const (
	// NodePoolReasonNodesReady is the reason of Ready when it is True.
	NodePoolReasonNodesReady = "NodesReady"
	// NodePoolReasonControlPlaneNotFound is the reason of Ready while the ControlPlane object does not exist, or is
	// being deleted.
	NodePoolReasonControlPlaneNotFound = "ControlPlaneNotFound"
	// NodePoolReasonControlPlaneNotAvailable is the reason of Ready while the condition Available of the ControlPlane
	// object is not True.
	NodePoolReasonControlPlaneNotAvailable = "ControlPlaneNotAvailable"
	// NodePoolReasonWaitingForControlPlaneVersion is the reason of Ready and of BootImageUpToDate while a node waits
	// for the control plane: the kubelet or kubeadm of its image is of a later minor version than the version that the
	// control plane is at, or the control plane has reported no version yet. Its message names the node, its versions,
	// and the version of the control plane.
	NodePoolReasonWaitingForControlPlaneVersion = "WaitingForControlPlaneVersion"
	// NodePoolReasonJoinFailed is the reason of Ready while the last attempt to join a node that has not joined yet
	// failed.
	NodePoolReasonJoinFailed = "JoinFailed"
	// NodePoolReasonDrainBlocked is the reason of Ready and of BootImageUpToDate while the last eviction of a Pod on a
	// node that is being drained was refused. Its message names the node and the Pods.
	NodePoolReasonDrainBlocked = "DrainBlocked"
	// NodePoolReasonNodeNotReady is the reason of Ready while a node exists that is not ready.
	NodePoolReasonNodeNotReady = "NodeNotReady"
	// NodePoolReasonScalingUp is the reason of Ready while the number of nodes is less than the desired number.
	NodePoolReasonScalingUp = "ScalingUp"
	// NodePoolReasonScalingDown is the reason of Ready while the number of nodes is greater than the desired number,
	// or a node is being removed.
	NodePoolReasonScalingDown = "ScalingDown"
	// NodePoolReasonNodesUpToDate is the reason of BootImageUpToDate when it is True.
	NodePoolReasonNodesUpToDate = "NodesUpToDate"
	// NodePoolReasonPersistentVolumeClaimNotFound is the reason of BootImageUpToDate while the PersistentVolumeClaim
	// that spec.bootImage names does not exist. Its message names the claim.
	NodePoolReasonPersistentVolumeClaimNotFound = "PersistentVolumeClaimNotFound"
	// NodePoolReasonImageCheckFailed is the reason of BootImageUpToDate while a node from spec.bootImage has failed the
	// check of its image. Its message names the node and each check that failed.
	NodePoolReasonImageCheckFailed = "ImageCheckFailed"
	// NodePoolReasonNewNodeNotReady is the reason of BootImageUpToDate while a node from spec.bootImage is not ready,
	// and no reason above applies. Its message names the node.
	NodePoolReasonNewNodeNotReady = "NewNodeNotReady"
	// NodePoolReasonReplacing is the reason of BootImageUpToDate when it is False and no other reason applies.
	NodePoolReasonReplacing = "Replacing"
	// NodePoolReasonObjectNotOwned is the reason of NameConflict when it is True.
	NodePoolReasonObjectNotOwned = "ObjectNotOwned"
	// NodePoolReasonNoConflict is the reason of NameConflict when it is False.
	NodePoolReasonNoConflict = "NoConflict"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:validation:XValidation:rule="has(self.spec)",message="spec.bootImage and spec.controlPlaneRef.name must be set"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 40",message="the name of a NodePool must be at most 40 characters long"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="the name of a NodePool must consist of lower-case letters, digits, and hyphens only, and begin and end with a letter or a digit"
//+kubebuilder:printcolumn:name="ControlPlane",type=string,JSONPath=`.spec.controlPlaneRef.name`
//+kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
//+kubebuilder:printcolumn:name="BootImageUpToDate",type=string,JSONPath=`.status.conditions[?(@.type=="BootImageUpToDate")].status`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// NodePool is a group of worker nodes that run in virtual machines, boot from one image, and join the workload cluster
// of a ControlPlane object with kubeadm. The operator drains a node before it removes it.
type NodePool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NodePoolSpec   `json:"spec,omitempty"`
	Status NodePoolStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// NodePoolList contains a list of NodePool
type NodePoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NodePool `json:"items"`
}

func init() {
	register(&NodePool{}, &NodePoolList{})
}
