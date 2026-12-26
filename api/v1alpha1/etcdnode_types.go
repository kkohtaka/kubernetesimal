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
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type EtcdNodeTemplateSpec struct {
	// +kubebuilder:pruning:PreserveUnknownFields
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Specification of the desired behavior of the EtcdNode.
	Spec EtcdNodeSpec `json:"spec,omitempty"`
}

// EtcdNodeSpec defines the desired state of EtcdNode
type EtcdNodeSpec struct {
	// Version is the desired version of the etcd cluster.
	Version string `json:"version"`

	// ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
	// to boot VirtualMachines. It is empty when ContainerDiskImage is set.
	// +optional
	ImagePersistentVolumeClaimRef corev1.LocalObjectReference `json:"imagePersistentVolumeClaimRef,omitempty"`

	// ContainerDiskImage is the reference of a containerDisk that VirtualMachines boot from. It is empty when
	// ImagePersistentVolumeClaimRef names a claim.
	// +optional
	ContainerDiskImage string `json:"containerDiskImage,omitempty"`

	// LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
	// virtual machines.
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`

	// CACertificateRef is a reference to a Secret key that composes a CA certificate.
	CACertificateRef corev1.SecretKeySelector `json:"caCertificateRef"`
	// CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.
	CAPrivateKeyRef corev1.SecretKeySelector `json:"caPrivateKeyRef"`

	// ClientCertificateRef is a reference to a Secret key that composes a Client certificate.
	ClientCertificateRef corev1.SecretKeySelector `json:"clientCertificateRef,omitempty"`
	// ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.
	ClientPrivateKeyRef corev1.SecretKeySelector `json:"clientPrivateKeyRef,omitempty"`

	// SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.
	SSHPrivateKeyRef corev1.SecretKeySelector `json:"sshPrivateKeyRef"`
	// SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.
	SSHPublicKeyRef corev1.SecretKeySelector `json:"sshPublicKeyRef"`

	// ServiceRef is a reference to a Service of an etcd cluster.
	ServiceRef corev1.LocalObjectReference `json:"serviceRef"`

	// AsFirstNode is whether the node is the first node of a cluster.
	AsFirstNode bool `json:"asFirstNode"`

	// DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
	// boot disk of its virtual machine.
	// +optional
	DataDisk *DataDisk `json:"dataDisk,omitempty"`
}

// EtcdNodeStatus defines the observed state of EtcdNode
type EtcdNodeStatus struct {
	// Phase indicates phase of the etcd node.
	//+kubebuilder:default=Creating
	//+optional
	Phase EtcdNodePhase `json:"phase,omitempty"`

	// UserDataRef is a reference to a Secret that contains a userdata used to start a virtual machine instance.
	UserDataRef *corev1.LocalObjectReference `json:"userDataRef,omitempty"`
	// VirtualMachineInstanceRef is a reference to a VirtualMachineInstance that composes an etcd node.
	VirtualMachineInstanceRef *corev1.LocalObjectReference `json:"virtualMachineInstanceRef,omitempty"`
	// PeerServiceRef is a reference to a Service of an etcd node.
	PeerServiceRef *corev1.LocalObjectReference `json:"peerServiceRef,omitempty"`
	// DataDiskRef is a reference to the PersistentVolumeClaim of the data disk of the etcd node.
	// +optional
	DataDiskRef *corev1.LocalObjectReference `json:"dataDiskRef,omitempty"`
	// MemberID is the identifier of the entry of the etcd node in the member list of its cluster, in hexadecimal, as
	// etcdctl prints it. It is recorded once the entry exists.
	// +optional
	MemberID string `json:"memberID,omitempty"`
	// ProvisionedVirtualMachineInstanceUID is the UID of the VirtualMachineInstance that the etcd node was last set up
	// in. A VirtualMachineInstance of another UID is one that was created again after the etcd node was set up.
	// +optional
	ProvisionedVirtualMachineInstanceUID types.UID `json:"provisionedVirtualMachineInstanceUID,omitempty"`
	// InstalledCertificateSerial is the serial number, in hexadecimal, of the serving certificate that was last
	// installed in the virtual machine of the etcd node. The operator installs the certificates of the Secret
	// member-tls-<name> whenever its serving certificate has another serial number.
	// +optional
	InstalledCertificateSerial string `json:"installedCertificateSerial,omitempty"`

	// Initialization records what has happened to the etcd node at least once.
	//+optional
	Initialization *EtcdNodeInitializationStatus `json:"initialization,omitempty"`

	// Conditions is a list of statuses respected to certain conditions.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// EtcdNodeInitializationStatus records what has happened to an etcd node at least once. A field of it, once set, is
// never cleared.
type EtcdNodeInitializationStatus struct {
	// BecameReady is true once the condition Ready has been True. It is absent before then.
	//+optional
	BecameReady *bool `json:"becameReady,omitempty"`
}

// EtcdNodePhase is a label for the phase of the etcd cluster at the current time.
// +kubebuilder:validation:Enum=Creating;Provisioned;Running;Deleting;Error
type EtcdNodePhase string

const (
	// EtcdNodePhaseCreating means the etcd node is being created.
	EtcdNodePhaseCreating EtcdNodePhase = "Creating"
	// EtcdNodePhaseProvisioned means the etcd node was provisioned and waiting to become running.
	EtcdNodePhaseProvisioned EtcdNodePhase = "Provisioned"
	// EtcdNodePhaseRunning means the etcd node is running.
	EtcdNodePhaseRunning EtcdNodePhase = "Running"
	// EtcdNodePhaseDeleting means the etcd node is being deleted.
	EtcdNodePhaseDeleting EtcdNodePhase = "Deleting"
	// EtcdNodePhaseError means the etcd node is in error state.
	EtcdNodePhaseError EtcdNodePhase = "Error"
)

// The types of the conditions of an etcd node.
const (
	// EtcdNodeConditionTypeReady is a status respective to a node readiness.
	EtcdNodeConditionTypeReady = "Ready"
	// EtcdNodeConditionTypeProvisioned is a status respective to a node provisioning.
	EtcdNodeConditionTypeProvisioned = "Provisioned"
	// EtcdNodeConditionTypeMemberFinalized is a status representing a node as an etcd member was left from a cluster.
	EtcdNodeConditionTypeMemberFinalized = "MemberFinalized"
	// EtcdNodeConditionTypeNameConflict is True while an object that the operator would create for the node under a
	// fixed name exists and is not owned by the operator. Its message names the object.
	EtcdNodeConditionTypeNameConflict = "NameConflict"
)

// The reasons of the conditions of an etcd node.
const (
	// EtcdNodeReasonHealthCheckSucceeded is the reason of Ready when it is True.
	EtcdNodeReasonHealthCheckSucceeded = "HealthCheckSucceeded"
	// EtcdNodeReasonHealthCheckFailed is the reason of Ready when it is False.
	EtcdNodeReasonHealthCheckFailed = "HealthCheckFailed"
	// EtcdNodeReasonProvisioned is the reason of Provisioned when it is True.
	EtcdNodeReasonProvisioned = "Provisioned"
	// EtcdNodeReasonProvisioningFailed is the reason of Provisioned when it is False.
	EtcdNodeReasonProvisioningFailed = "ProvisioningFailed"
	// EtcdNodeReasonMemberRemoved is the reason of MemberFinalized when it is True.
	EtcdNodeReasonMemberRemoved = "MemberRemoved"
	// EtcdNodeReasonMemberRemovalFailed is the reason of MemberFinalized when it is False.
	EtcdNodeReasonMemberRemovalFailed = "MemberRemovalFailed"
	// EtcdNodeReasonObjectNotOwned is the reason of NameConflict when it is True.
	EtcdNodeReasonObjectNotOwned = "ObjectNotOwned"
	// EtcdNodeReasonNoConflict is the reason of NameConflict when it is False.
	EtcdNodeReasonNoConflict = "NoConflict"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`

// EtcdNode is the Schema for the etcd nodes API
type EtcdNode struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EtcdNodeSpec   `json:"spec,omitempty"`
	Status EtcdNodeStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// EtcdNodeList contains a list of EtcdNode
type EtcdNodeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EtcdNode `json:"items"`
}

func init() {
	register(&EtcdNode{}, &EtcdNodeList{})
}

// IsReady reports whether the condition Ready is True.
func (status *EtcdNodeStatus) IsReady() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdNodeConditionTypeReady)
}

// HasBecomeReady reports whether the condition Ready has been True, now or before.
func (status *EtcdNodeStatus) HasBecomeReady() bool {
	return status.Initialization != nil && status.Initialization.BecameReady != nil && *status.Initialization.BecameReady
}

// IsProvisioned reports whether the condition Provisioned is True. The operator stops provisioning a member once it
// is, so it stays True.
func (status *EtcdNodeStatus) IsProvisioned() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdNodeConditionTypeProvisioned)
}

// IsMemberFinalized reports whether the condition MemberFinalized is True. The operator stops removing a member once
// it is, so it stays True.
func (status *EtcdNodeStatus) IsMemberFinalized() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdNodeConditionTypeMemberFinalized)
}

// WithReady returns the status with the condition Ready set, by a writer that read the given generation of the
// object. Once Ready is True, initialization.becameReady is true as well, and stays so.
func (status *EtcdNodeStatus) WithReady(generation int64, ready bool, message string) *EtcdNodeStatus {
	newStatus := status.withCondition(
		generation, EtcdNodeConditionTypeReady, ready,
		EtcdNodeReasonHealthCheckSucceeded, EtcdNodeReasonHealthCheckFailed, message,
	)
	if ready && !newStatus.HasBecomeReady() {
		becameReady := true
		if newStatus.Initialization == nil {
			newStatus.Initialization = &EtcdNodeInitializationStatus{}
		}
		newStatus.Initialization.BecameReady = &becameReady
	}
	return newStatus
}

// WithProvisioned returns the status with the condition Provisioned set, by a writer that read the given generation
// of the object.
func (status *EtcdNodeStatus) WithProvisioned(generation int64, provisioned bool, message string) *EtcdNodeStatus {
	return status.withCondition(
		generation, EtcdNodeConditionTypeProvisioned, provisioned,
		EtcdNodeReasonProvisioned, EtcdNodeReasonProvisioningFailed, message,
	)
}

// WithMemberFinalized returns the status with the condition MemberFinalized set, by a writer that read the given
// generation of the object.
func (status *EtcdNodeStatus) WithMemberFinalized(generation int64, finalized bool, message string) *EtcdNodeStatus {
	return status.withCondition(
		generation, EtcdNodeConditionTypeMemberFinalized, finalized,
		EtcdNodeReasonMemberRemoved, EtcdNodeReasonMemberRemovalFailed, message,
	)
}

// NameConflict returns the message of the condition NameConflict while it is True, and an empty string otherwise.
func (status *EtcdNodeStatus) NameConflict() string {
	if condition := meta.FindStatusCondition(status.Conditions, EtcdNodeConditionTypeNameConflict); condition != nil &&
		condition.Status == metav1.ConditionTrue {
		return condition.Message
	}
	return ""
}

// WithNameConflict returns the status with the condition NameConflict set, by a writer that read the given generation
// of the object: True with the message when the message is not empty, and False otherwise. The condition is only
// added when there is a conflict, so that a node that never had one does not have it.
func (status *EtcdNodeStatus) WithNameConflict(generation int64, message string) *EtcdNodeStatus {
	if message == "" && meta.FindStatusCondition(status.Conditions, EtcdNodeConditionTypeNameConflict) == nil {
		return status.DeepCopy()
	}
	return status.withCondition(
		generation, EtcdNodeConditionTypeNameConflict, message != "",
		EtcdNodeReasonObjectNotOwned, EtcdNodeReasonNoConflict, message,
	)
}

// withCondition returns the status with a condition set to True with the reason ifTrue, or to False with the reason
// ifFalse. Its lastTransitionTime changes only when its status changes.
func (status *EtcdNodeStatus) withCondition(
	generation int64,
	conditionType string,
	value bool,
	ifTrue, ifFalse string,
	message string,
) *EtcdNodeStatus {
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

// maxConditionMessageLength is the longest message that the schema of a condition accepts.
const maxConditionMessageLength = 32768

// conditionMessage returns a message that the schema of a condition accepts, cut short when it is too long.
func conditionMessage(message string) string {
	if len(message) <= maxConditionMessageLength {
		return message
	}
	const ellipsis = "..."
	cut := maxConditionMessageLength - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut] + ellipsis
}
