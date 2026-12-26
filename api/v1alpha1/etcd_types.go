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

const (
	// DefaultEtcdVersion is the version of an Etcd object that names none. The default of EtcdSpec.Version repeats
	// it.
	DefaultEtcdVersion = "3.5.1"
	// DefaultEtcdReplicas is the number of replicas of an Etcd object that names none. The default of
	// EtcdSpec.Replicas repeats it.
	DefaultEtcdReplicas int32 = 1
)

// LocalPersistentVolumeClaimReference names a PersistentVolumeClaim in the namespace of the object that refers to it.
// +structType=atomic
type LocalPersistentVolumeClaimReference struct {
	// Name is the name of the PersistentVolumeClaim.
	//+kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// EtcdSpec defines the desired state of Etcd
// +kubebuilder:validation:XValidation:rule="has(self.imagePersistentVolumeClaimRef) != has(self.bootImage)",message="exactly one of spec.imagePersistentVolumeClaimRef and spec.bootImage must be set"
type EtcdSpec struct {
	// Version is the desired version of the etcd cluster, in the form MAJOR.MINOR.PATCH. It is one of the versions of
	// etcd whose release archive the operator pins a checksum of, which etcdrelease.Checksums holds. An update is
	// accepted when it leaves an earlier version that is not one of them unchanged.
	//+kubebuilder:default="3.5.1"
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+kubebuilder:validation:Enum="3.5.0";"3.5.1";"3.5.2";"3.5.3";"3.5.4";"3.5.5";"3.5.6";"3.5.7";"3.5.8";"3.5.9";"3.5.10";"3.5.11";"3.5.12";"3.5.13";"3.5.14";"3.5.15";"3.5.16";"3.5.17";"3.5.18";"3.5.19";"3.5.20";"3.5.21";"3.5.22";"3.5.23";"3.5.24";"3.5.25";"3.5.26";"3.5.27";"3.5.28";"3.5.29";"3.5.30";"3.5.31";"3.5.32";"3.5.33";"3.5.34";"3.5.35";"3.5.36";"3.5.37";"3.6.0";"3.6.1";"3.6.2";"3.6.3";"3.6.4";"3.6.5";"3.6.6";"3.6.7";"3.6.8";"3.6.9";"3.6.10";"3.6.11";"3.6.12";"3.6.13";"3.6.14";"3.6.15";"3.6.16";"3.6.17";"3.6.18";"3.7.0";"3.7.1";"3.7.2";"3.7.3";"3.7.4";"3.7.5"
	Version *string `json:"version,omitempty"`

	// Replicas is the desired number of etcd replicas.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	Replicas *int32 `json:"replicas,omitempty"`

	// ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
	// to boot VirtualMachines. Exactly one of it and BootImage is set. BootImage can name the same claim; this field
	// stays until the API is promoted to v1beta1.
	// +optional
	ImagePersistentVolumeClaimRef *LocalPersistentVolumeClaimReference `json:"imagePersistentVolumeClaimRef,omitempty"`

	// BootImage is the disk image that the virtual machines boot from: a containerDisk or a PersistentVolumeClaim.
	// Exactly one of it and ImagePersistentVolumeClaimRef is set.
	// +optional
	BootImage *BootImage `json:"bootImage,omitempty"`

	// LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
	// virtual machines.
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`

	// DataDisk asks for a disk of its own for the data of each member, a PersistentVolumeClaim that outlives its
	// virtual machine. Without it, the data of a member is on the boot disk of its virtual machine. Every change of it
	// replaces the members.
	// +optional
	DataDisk *DataDisk `json:"dataDisk,omitempty"`
}

// EtcdStatus defines the observed state of Etcd
type EtcdStatus struct {
	// Phase indicates phase of the etcd cluster.
	//+kubebuilder:default=Creating
	//+optional
	Phase EtcdPhase `json:"phase,omitempty"`

	// CACertificateRef is a reference to a Secret key that composes a CA certificate.
	CACertificateRef *corev1.SecretKeySelector `json:"caCertificateRef,omitempty"`
	// CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.
	CAPrivateKeyRef *corev1.SecretKeySelector `json:"caPrivateKeyRef,omitempty"`
	// ClientCertificateRef is a reference to a Secret key that composes a Client certificate.
	ClientCertificateRef *corev1.SecretKeySelector `json:"clientCertificateRef,omitempty"`
	// ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.
	ClientPrivateKeyRef *corev1.SecretKeySelector `json:"clientPrivateKeyRef,omitempty"`
	// PeerCertificateRef is a reference to a Secret key that composes a certificate for peer communication.
	PeerCertificateRef *corev1.SecretKeySelector `json:"peerCertificateRef,omitempty"`
	// PeerPrivateKeyRef is a reference to a Secret key that composes a peer private key for peer communication.
	PeerPrivateKeyRef *corev1.SecretKeySelector `json:"peerPrivateKeyRef,omitempty"`
	// SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.
	SSHPrivateKeyRef *corev1.SecretKeySelector `json:"sshPrivateKeyRef,omitempty"`
	// SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.
	SSHPublicKeyRef *corev1.SecretKeySelector `json:"sshPublicKeyRef,omitempty"`
	// ServiceRef is a reference to a Service of an etcd cluster.
	ServiceRef *corev1.LocalObjectReference `json:"serviceRef,omitempty"`
	// EndpointSliceRef is a reference to an EndpointSlice of an etcd cluster.
	EndpointSliceRef *corev1.LocalObjectReference `json:"endpointSliceRef,omitempty"`

	// The generation observed by the EtcdNodeDeployment controller.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Replicas is the current number of EtcdNode replicas.
	//+kubebuilder:default=0
	Replicas int32 `json:"replicas,omitempty"`

	// Total number of ready EtcdNode targeted by this EtcdNodeDeployment.
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Initialization records what has happened to the etcd cluster at least once.
	//+optional
	Initialization *EtcdInitializationStatus `json:"initialization,omitempty"`

	// Conditions is a list of statuses respected to certain conditions.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// EtcdInitializationStatus records what has happened to an etcd cluster at least once. A field of it, once set, is
// never cleared.
type EtcdInitializationStatus struct {
	// BecameReady is true once the condition Ready has been True. It is absent before then.
	//+optional
	BecameReady *bool `json:"becameReady,omitempty"`
}

// EtcdPhase is a label for the phase of the etcd cluster at the current time.
// +kubebuilder:validation:Enum=Creating;Running;Deleting;Error
type EtcdPhase string

const (
	// EtcdPhaseCreating means the etcd cluster is being created.
	EtcdPhaseCreating EtcdPhase = "Creating"
	// EtcdPhaseRunning means the etcd cluster is running.
	EtcdPhaseRunning EtcdPhase = "Running"
	// EtcdPhaseDeleting means the etcd cluster is being deleted.
	EtcdPhaseDeleting EtcdPhase = "Deleting"
	// EtcdPhaseError means the etcd cluster is in error state.
	EtcdPhaseError EtcdPhase = "Error"
)

// The types of the conditions of an etcd cluster.
const (
	// EtcdConditionTypeReady is a status respective to a cluster readiness.
	EtcdConditionTypeReady = "Ready"

	// EtcdConditionTypeMembersHealthy indicates whether all EtcdNodes are registered successfully and healthy.
	EtcdConditionTypeMembersHealthy = "MembersHealthy"

	// EtcdConditionTypeNameConflict is True while an object that the operator would create under a fixed name exists
	// and is not owned by the operator. Its message names the object.
	EtcdConditionTypeNameConflict = "NameConflict"
)

// The reasons of the conditions of an etcd cluster (ETCD-113).
const (
	// EtcdReasonHealthCheckSucceeded is the reason of Ready when it is True.
	EtcdReasonHealthCheckSucceeded = "HealthCheckSucceeded"
	// EtcdReasonHealthCheckFailed is the reason of Ready when it is False.
	EtcdReasonHealthCheckFailed = "HealthCheckFailed"
	// EtcdReasonMembersHealthy is the reason of MembersHealthy when it is True.
	EtcdReasonMembersHealthy = "MembersHealthy"
	// EtcdReasonMemberListUnavailable is the reason of MembersHealthy when the member list was not obtained.
	EtcdReasonMemberListUnavailable = "MemberListUnavailable"
	// EtcdReasonMemberUnexpected is the reason of MembersHealthy when a listed member is not run by the operator.
	EtcdReasonMemberUnexpected = "MemberUnexpected"
	// EtcdReasonMemberNotAnswering is the reason of MembersHealthy when a listed member does not answer.
	EtcdReasonMemberNotAnswering = "MemberNotAnswering"
	// EtcdReasonMemberMissing is the reason of MembersHealthy when a member that the operator runs is not listed.
	EtcdReasonMemberMissing = "MemberMissing"
	// EtcdReasonObjectNotOwned is the reason of NameConflict when it is True.
	EtcdReasonObjectNotOwned = "ObjectNotOwned"
	// EtcdReasonNoConflict is the reason of NameConflict when it is False.
	EtcdReasonNoConflict = "NoConflict"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:subresource:scale:specpath=.spec.replicas,statuspath=.status.replicas
//+kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,JSONPath=`.status.replicas`

// Etcd is the Schema for the etcds API
type Etcd struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EtcdSpec   `json:"spec,omitempty"`
	Status EtcdStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// EtcdList contains a list of Etcd
type EtcdList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Etcd `json:"items"`
}

func init() {
	register(&Etcd{}, &EtcdList{})
}

// VersionOrDefault returns the version, or the default when the object names none.
func (spec *EtcdSpec) VersionOrDefault() string {
	if spec.Version == nil {
		return DefaultEtcdVersion
	}
	return *spec.Version
}

// ReplicasOrDefault returns the number of replicas, or the default when the object names none.
func (spec *EtcdSpec) ReplicasOrDefault() int32 {
	if spec.Replicas == nil {
		return DefaultEtcdReplicas
	}
	return *spec.Replicas
}

// ImageClaimName returns the name of the PersistentVolumeClaim of the boot image, from whichever of
// ImagePersistentVolumeClaimRef and BootImage names it, or an empty string when the boot image is a containerDisk. The
// two fields name the same image, so the members built from either are the same (ETCD-067).
func (spec *EtcdSpec) ImageClaimName() string {
	if spec.ImagePersistentVolumeClaimRef != nil {
		return spec.ImagePersistentVolumeClaimRef.Name
	}
	if spec.BootImage != nil && spec.BootImage.PersistentVolumeClaim != nil {
		return spec.BootImage.PersistentVolumeClaim.Name
	}
	return ""
}

// ContainerDiskImage returns the reference of the containerDisk of the boot image, or an empty string when the boot
// image is a PersistentVolumeClaim.
func (spec *EtcdSpec) ContainerDiskImage() string {
	if spec.BootImage != nil && spec.BootImage.ContainerDisk != nil {
		return spec.BootImage.ContainerDisk.Image
	}
	return ""
}

// IsReady reports whether the condition Ready is True.
func (status *EtcdStatus) IsReady() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdConditionTypeReady)
}

// HasBecomeReady reports whether the condition Ready has been True, now or before (ETCD-114).
func (status *EtcdStatus) HasBecomeReady() bool {
	return status.Initialization != nil && status.Initialization.BecameReady != nil && *status.Initialization.BecameReady
}

// AreMembersHealthy reports whether the condition MembersHealthy is True.
func (status *EtcdStatus) AreMembersHealthy() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdConditionTypeMembersHealthy)
}

// WithReady returns the status with the condition Ready set, by a writer that read the given generation of the
// object. Once Ready is True, initialization.becameReady is true as well, and stays so (ETCD-114).
func (status *EtcdStatus) WithReady(generation int64, ready bool, message string) *EtcdStatus {
	reason := EtcdReasonHealthCheckFailed
	if ready {
		reason = EtcdReasonHealthCheckSucceeded
	}
	newStatus := status.withCondition(generation, EtcdConditionTypeReady, ready, reason, message)
	if ready && !newStatus.HasBecomeReady() {
		becameReady := true
		if newStatus.Initialization == nil {
			newStatus.Initialization = &EtcdInitializationStatus{}
		}
		newStatus.Initialization.BecameReady = &becameReady
	}
	return newStatus
}

// WithMembersHealthy returns the status with the condition MembersHealthy set to True, by a writer that read the
// given generation of the object.
func (status *EtcdStatus) WithMembersHealthy(generation int64, message string) *EtcdStatus {
	return status.withCondition(generation, EtcdConditionTypeMembersHealthy, true, EtcdReasonMembersHealthy, message)
}

// WithMembersUnhealthy returns the status with the condition MembersHealthy set to False with a reason, by a writer
// that read the given generation of the object.
func (status *EtcdStatus) WithMembersUnhealthy(generation int64, reason, message string) *EtcdStatus {
	return status.withCondition(generation, EtcdConditionTypeMembersHealthy, false, reason, message)
}

// NameConflict returns the message of the condition NameConflict while it is True, and an empty string otherwise.
func (status *EtcdStatus) NameConflict() string {
	if condition := meta.FindStatusCondition(status.Conditions, EtcdConditionTypeNameConflict); condition != nil &&
		condition.Status == metav1.ConditionTrue {
		return condition.Message
	}
	return ""
}

// WithNameConflict returns the status with the condition NameConflict set, by a writer that read the given generation
// of the object: True with the message when the message is not empty, and False when it is. A status without the
// condition is returned as it is when the message is empty, so that the condition appears only once there has been a
// conflict.
func (status *EtcdStatus) WithNameConflict(generation int64, message string) *EtcdStatus {
	if message == "" && meta.FindStatusCondition(status.Conditions, EtcdConditionTypeNameConflict) == nil {
		return status.DeepCopy()
	}
	reason := EtcdReasonNoConflict
	if message != "" {
		reason = EtcdReasonObjectNotOwned
	}
	return status.withCondition(generation, EtcdConditionTypeNameConflict, message != "", reason, message)
}

// withCondition returns the status with a condition set to a value with a reason. Its lastTransitionTime changes
// only when its status changes (ETCD-112).
func (status *EtcdStatus) withCondition(
	generation int64,
	conditionType string,
	value bool,
	reason string,
	message string,
) *EtcdStatus {
	newStatus := status.DeepCopy()
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            conditionMessage(message),
	}
	if value {
		condition.Status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&newStatus.Conditions, condition)
	return newStatus
}
