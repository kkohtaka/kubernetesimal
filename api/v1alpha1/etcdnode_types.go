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

// EtcdNodeTemplateSpec describes the EtcdNode objects that an EtcdNodeSet creates.
type EtcdNodeTemplateSpec struct {
	// +kubebuilder:pruning:PreserveUnknownFields
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec is the specification of the EtcdNode objects.
	Spec EtcdNodeSpec `json:"spec,omitempty"`
}

// EtcdNodeSpec is the member that the operator wants. The kind is internal: only the operator creates its objects,
// one for each member of an etcd cluster, from the spec of the Etcd object.
type EtcdNodeSpec struct {
	// Version is the version of etcd that the member runs.
	Version string `json:"version"`

	// ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
	// of the member boots from a copy of. It is empty when containerDiskImage is set.
	// +optional
	ImagePersistentVolumeClaimRef corev1.LocalObjectReference `json:"imagePersistentVolumeClaimRef,omitempty"`

	// ContainerDiskImage is the reference of the containerDisk that the virtual machine of the member boots from. It is
	// empty when imagePersistentVolumeClaimRef names a claim.
	// +optional
	ContainerDiskImage string `json:"containerDiskImage,omitempty"`

	// LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
	// kubernetesimal can log in on the console of the virtual machine.
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`

	// CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.
	CACertificateRef corev1.SecretKeySelector `json:"caCertificateRef"`
	// CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
	// signs the certificates of the member.
	CAPrivateKeyRef corev1.SecretKeySelector `json:"caPrivateKeyRef"`

	// ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.
	ClientCertificateRef corev1.SecretKeySelector `json:"clientCertificateRef,omitempty"`
	// ClientPrivateKeyRef names the key that holds the private key of the client certificate.
	ClientPrivateKeyRef corev1.SecretKeySelector `json:"clientPrivateKeyRef,omitempty"`

	// SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
	// machine.
	SSHPrivateKeyRef corev1.SecretKeySelector `json:"sshPrivateKeyRef"`
	// SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.
	SSHPublicKeyRef corev1.SecretKeySelector `json:"sshPublicKeyRef"`

	// ServiceRef names the Service of the etcd cluster through which clients reach its members.
	ServiceRef corev1.LocalObjectReference `json:"serviceRef"`

	// AsFirstNode is whether the node is the first node of a cluster.
	AsFirstNode bool `json:"asFirstNode"`

	// DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
	// boot disk of its virtual machine.
	// +optional
	DataDisk *DataDisk `json:"dataDisk,omitempty"`

	// VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
	// CPU and 2Gi of memory.
	// +optional
	VirtualMachine *VirtualMachine `json:"virtualMachine,omitempty"`
}

// EtcdNodeStatus is the state of the member as the operator last saw it.
type EtcdNodeStatus struct {
	// Phase sums up the state of the member. Creating: the member is not set up yet. Provisioned: it is set up and not
	// ready yet. Running: it is ready. Error: it is not ready after it had been ready. Deleting: it is being removed.
	//+kubebuilder:default=Creating
	//+optional
	Phase EtcdNodePhase `json:"phase,omitempty"`

	// UserDataRef names the Secret that holds the cloud-init data of the virtual machine of the member.
	UserDataRef *corev1.LocalObjectReference `json:"userDataRef,omitempty"`
	// VirtualMachineInstanceRef names the VirtualMachineInstance of the member.
	VirtualMachineInstanceRef *corev1.LocalObjectReference `json:"virtualMachineInstanceRef,omitempty"`
	// PeerServiceRef names the Service of the member, which has the name of the member.
	PeerServiceRef *corev1.LocalObjectReference `json:"peerServiceRef,omitempty"`
	// DataDiskRef names the PersistentVolumeClaim of the data disk of the member, data-MEMBER, where MEMBER is the
	// name of the member. It is absent when the member has no data disk.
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
	// member-tls-MEMBER, where MEMBER is the name of the member, whenever its serving certificate has another serial
	// number.
	// +optional
	InstalledCertificateSerial string `json:"installedCertificateSerial,omitempty"`
	// InstalledCertificateNotAfter is the earlier end of the validity of the serving and the peer certificate that
	// were last installed in the virtual machine of the etcd node, recorded with installedCertificateSerial. For an
	// etcd node that etcdadm set up and whose certificates the operator has not replaced yet, it is the end of the
	// certificate that the etcd node presents.
	// +optional
	InstalledCertificateNotAfter *metav1.Time `json:"installedCertificateNotAfter,omitempty"`

	// Initialization records what has happened to the member at least once. Its fields are never cleared.
	//+optional
	Initialization *EtcdNodeInitializationStatus `json:"initialization,omitempty"`

	// Conditions are the conditions of the member. Ready is True, with the reason HealthCheckSucceeded, while the etcd
	// of the member answers a health check and votes in the cluster, and False otherwise, with the reason
	// HealthCheckFailed and the cause in its message. Provisioned is True once the member is set up, and False with
	// the reason ProvisioningFailed and the last error in its message while setting it up fails. MemberFinalized is
	// True once the member has left the member list as it is removed. NameConflict is True while an object that the
	// operator would create for the member under its name exists and is not owned by the operator.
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

// EtcdNode is one member of the etcd cluster of an Etcd object: a virtual machine that runs etcd. Only the operator
// creates its objects; read them to see how one member is doing.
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
