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
	// DefaultEtcdVersion is the version that the operator uses for an Etcd object that names none. The API server
	// accepts no such object, because EtcdSpec.Version is required (ETCD-199), and objects that it accepted while the
	// field defaulted to this version have it stored (ETCD-200). Only an object that is built in another way, as in a
	// test, lacks it.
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

// EtcdSpec is the etcd cluster that you want: its version, its number of members, and the virtual machines that run
// them.
type EtcdSpec struct {
	// Version is the version of etcd that the members run, in the form MAJOR.MINOR.PATCH. It must be one of the
	// versions listed here: the operator knows the checksum of their release archives and installs no other. An object
	// that an earlier version of the operator accepted may keep a version that is not listed, but the operator then
	// sets up no new member for it. A change replaces every member with a new one of the new version, one at a time.
	// A change is judged against status.version, the version that the cluster is at: it may change the patch version,
	// or go to the next minor version once every member runs at least 3.5.32 before 3.6, or 3.6.11 before 3.7. A change
	// that lowers the minor version, skips one, or comes from below those patch versions is rejected, and so is a
	// change of the minor version while status.version is not set yet. While an update to the next minor version is in
	// progress, a change back to the minor version of status.version is accepted. It is required and has no default.
	// Earlier releases gave an object without it the version 3.5.1, which that object keeps.
	//+kubebuilder:validation:Required
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+kubebuilder:validation:Enum="3.5.0";"3.5.1";"3.5.2";"3.5.3";"3.5.4";"3.5.5";"3.5.6";"3.5.7";"3.5.8";"3.5.9";"3.5.10";"3.5.11";"3.5.12";"3.5.13";"3.5.14";"3.5.15";"3.5.16";"3.5.17";"3.5.18";"3.5.19";"3.5.20";"3.5.21";"3.5.22";"3.5.23";"3.5.24";"3.5.25";"3.5.26";"3.5.27";"3.5.28";"3.5.29";"3.5.30";"3.5.31";"3.5.32";"3.5.33";"3.5.34";"3.5.35";"3.5.36";"3.5.37";"3.6.0";"3.6.1";"3.6.2";"3.6.3";"3.6.4";"3.6.5";"3.6.6";"3.6.7";"3.6.8";"3.6.9";"3.6.10";"3.6.11";"3.6.12";"3.6.13";"3.6.14";"3.6.15";"3.6.16";"3.6.17";"3.6.18";"3.7.0";"3.7.1";"3.7.2";"3.7.3";"3.7.4";"3.7.5"
	Version *string `json:"version,omitempty"`

	// Replicas is the number of members of the etcd cluster. When it grows, the operator adds members one at a time,
	// each after the one before is ready. When it shrinks, the operator removes members one at a time.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	Replicas *int32 `json:"replicas,omitempty"`

	// BootImage is the disk image that the virtual machines of the members boot from: a containerDisk or a
	// PersistentVolumeClaim. It is required. A change of the image replaces every member with a new one, one at a time.
	// An object that an earlier release created with imagePersistentVolumeClaimRef, the field that came before it and
	// is gone, has no boot image after the upgrade: the operator keeps its members as they are until this field is
	// set. Setting persistentVolumeClaim to the name of the claim that imagePersistentVolumeClaimRef named replaces no
	// member.
	//+kubebuilder:validation:Required
	BootImage *BootImage `json:"bootImage,omitempty"`

	// LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
	// kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
	// it, no user of a member has a password. While the Secret or the key does not exist, no member is created. A
	// change of this field replaces every member, one at a time.
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`

	// DataDisk gives each member a disk of its own for its data: the PersistentVolumeClaim data-MEMBER, where MEMBER is
	// the name of the member. It outlives the virtual machine, so that a member whose virtual machine is deleted or
	// fails comes back with its data. Without it, the data of a member is on the boot disk of its virtual machine and
	// is lost with it. Setting it, removing it, or changing it replaces every member, one at a time.
	// +optional
	DataDisk *DataDisk `json:"dataDisk,omitempty"`

	// VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory.
	// Without it, a member has one virtual CPU and 2Gi of memory, which is also the smallest size. A change of the
	// size replaces every member, one at a time, and needs room in the management cluster for one more virtual machine
	// of the new size. Writing the default size out, or removing it when it is the default size, replaces no member.
	// +optional
	VirtualMachine *VirtualMachine `json:"virtualMachine,omitempty"`
}

// EtcdStatus is the state of the etcd cluster as the operator last saw it. The operator writes it.
type EtcdStatus struct {
	// Phase sums up the state of the etcd cluster. Creating: the cluster has not reached spec.replicas ready members,
	// and has not failed after it was ready; this is also the phase while a ready cluster is resized or its members are
	// replaced. Running: the condition Ready is True and spec.replicas members are ready. Error: the condition Ready is
	// False, and the cluster was ready before or has spec.replicas ready members. Deleting: the object is being
	// deleted.
	//+kubebuilder:default=Creating
	//+optional
	Phase EtcdPhase `json:"phase,omitempty"`

	// CACertificateRef names the key that holds the certificate of the certificate authority of the cluster, in the
	// Secret ca-NAME, where NAME is the name of the Etcd object. Clients verify the members with it.
	CACertificateRef *corev1.SecretKeySelector `json:"caCertificateRef,omitempty"`
	// CAPrivateKeyRef names the key that holds the private key of the certificate authority, in the Secret ca-NAME.
	CAPrivateKeyRef *corev1.SecretKeySelector `json:"caPrivateKeyRef,omitempty"`
	// ClientCertificateRef names the key that holds the client certificate, in the Secret api-client-NAME. The
	// members accept only clients with a certificate of the authority, such as this one. The operator replaces it
	// before it expires, under the same name.
	ClientCertificateRef *corev1.SecretKeySelector `json:"clientCertificateRef,omitempty"`
	// ClientPrivateKeyRef names the key that holds the private key of the client certificate, in the Secret
	// api-client-NAME.
	ClientPrivateKeyRef *corev1.SecretKeySelector `json:"clientPrivateKeyRef,omitempty"`
	// PeerCertificateRef names the key of a certificate in the Secret peer-NAME. Nothing uses it: each member has
	// certificates of its own.
	PeerCertificateRef *corev1.SecretKeySelector `json:"peerCertificateRef,omitempty"`
	// PeerPrivateKeyRef names the key of the private key in the Secret peer-NAME. Nothing uses it.
	PeerPrivateKeyRef *corev1.SecretKeySelector `json:"peerPrivateKeyRef,omitempty"`
	// SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
	// machines of the members, in the Secret ssh-keypair-NAME.
	SSHPrivateKeyRef *corev1.SecretKeySelector `json:"sshPrivateKeyRef,omitempty"`
	// SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef, in the Secret
	// ssh-keypair-NAME.
	SSHPublicKeyRef *corev1.SecretKeySelector `json:"sshPublicKeyRef,omitempty"`
	// ServiceRef names the Service through which clients reach the ready members on port 2379. It has the name of the
	// Etcd object.
	ServiceRef *corev1.LocalObjectReference `json:"serviceRef,omitempty"`
	// EndpointSliceRef names the EndpointSlice of the Service of serviceRef, which lists the addresses of the ready
	// members.
	EndpointSliceRef *corev1.LocalObjectReference `json:"endpointSliceRef,omitempty"`

	// ObservedGeneration is not set.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Replicas repeats spec.replicas. It does not count the members that exist; readyReplicas counts those that are
	// ready.
	//+kubebuilder:default=0
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of members that are ready: their etcd answers a health check, and they vote in the
	// cluster.
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Initialization records what has happened to the etcd cluster at least once. Its fields are never cleared.
	//+optional
	Initialization *EtcdInitializationStatus `json:"initialization,omitempty"`

	// Version is the version that the cluster is at: the lowest version that a member runs, counting every member
	// from its creation until its virtual machine is deleted. The operator writes it only while etcd reports the
	// cluster version of the minor version of that lowest version, and keeps it as it is otherwise. It is absent until
	// it is written for the first time. A change of spec.version is judged against it.
	//+kubebuilder:validation:MaxLength=32
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+optional
	Version string `json:"version,omitempty"`

	// CertificatesExpirationTime is the earliest end of the validity among the certificates that the operator replaces
	// and reports: the client certificate, and the serving and the peer certificate that each member that is set up
	// uses. The operator replaces each of them before then. It is absent while there is none, and stays, in the
	// past, after a certificate has expired. It does not count the authority, which is not replaced.
	//+optional
	CertificatesExpirationTime *metav1.Time `json:"certificatesExpirationTime,omitempty"`

	// Conditions are the conditions of the etcd cluster. Ready is True while etcd answers a health check through the
	// Service, with the reason HealthCheckSucceeded, and False otherwise, with the reason HealthCheckFailed and the
	// cause in its message. MembersHealthy is True while the member list of etcd and the members that the operator runs
	// are the same and each member answers; otherwise it is False with the reason MemberListUnavailable,
	// MemberUnexpected, MemberNotAnswering, or MemberMissing, and its message names the member. NameConflict exists
	// once an object that the operator would create under its name was found and not owned by the operator: True with
	// the reason ObjectNotOwned and the object in its message while it is there, then False with the reason NoConflict.
	// VersionUpToDate is True with the reason UpToDate when every member runs spec.version and etcd reports the cluster
	// version of its minor version. Otherwise it is False with the reason ClusterVersionHigher when etcd reports a
	// higher minor version than spec.version, MembersOfAnotherVersion while a member runs another version, or
	// ClusterVersionNotReported while etcd does not report the cluster version of the minor version of spec.version.
	// CertificatesUpToDate exists once the client certificate does: True with the reason UpToDate, and False with
	// the reason ClientCertificateOverdue or MemberCertificatesOverdue while a certificate that the operator replaces
	// is still in use an hour after it became due, or a twelfth of the validity when that is less. Its message names
	// the certificates and the earliest end of their validity; the cause is in the log of the operator.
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

	// EtcdConditionTypeVersionUpToDate is True when every member runs spec.version and etcd reports the cluster
	// version of its minor version (ETCD-206).
	EtcdConditionTypeVersionUpToDate = "VersionUpToDate"

	// EtcdConditionTypeCertificatesUpToDate is False while a certificate that the operator replaces is overdue: still
	// in use after it should have been replaced (ETCD-216).
	EtcdConditionTypeCertificatesUpToDate = "CertificatesUpToDate"

	// EtcdConditionTypeDatabaseSizeWithinLimit is False while the database of a member comes near what the member
	// can serve, or while the space alarm of etcd is raised (ETCD-233).
	EtcdConditionTypeDatabaseSizeWithinLimit = "DatabaseSizeWithinLimit"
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
	// EtcdReasonUpToDate is the reason of VersionUpToDate and of CertificatesUpToDate when it is True.
	EtcdReasonUpToDate = "UpToDate"
	// EtcdReasonClusterVersionHigher is the reason of VersionUpToDate when etcd reports a cluster version of a higher
	// minor version than spec.version.
	EtcdReasonClusterVersionHigher = "ClusterVersionHigher"
	// EtcdReasonMembersOfAnotherVersion is the reason of VersionUpToDate when a member runs another version than
	// spec.version.
	EtcdReasonMembersOfAnotherVersion = "MembersOfAnotherVersion"
	// EtcdReasonClusterVersionNotReported is the reason of VersionUpToDate when etcd does not report the cluster
	// version of the minor version of spec.version.
	EtcdReasonClusterVersionNotReported = "ClusterVersionNotReported"
	// EtcdReasonClientCertificateOverdue is the reason of CertificatesUpToDate when the client certificate is overdue.
	EtcdReasonClientCertificateOverdue = "ClientCertificateOverdue"
	// EtcdReasonMemberCertificatesOverdue is the reason of CertificatesUpToDate when the client certificate is not
	// overdue and the certificates that a member uses are.
	EtcdReasonMemberCertificatesOverdue = "MemberCertificatesOverdue"
	// EtcdReasonQuotaExceeded is the reason of DatabaseSizeWithinLimit when a counted member lists the space alarm.
	EtcdReasonQuotaExceeded = "QuotaExceeded"
	// EtcdReasonNearLimit is the reason of DatabaseSizeWithinLimit when no counted member lists the space alarm and
	// the database size in use of a counted member is at or above its warning size, or has not fallen below nine
	// tenths of it since.
	EtcdReasonNearLimit = "NearLimit"
	// EtcdReasonWithinLimit is the reason of DatabaseSizeWithinLimit when it is True.
	EtcdReasonWithinLimit = "WithinLimit"
)

// The reasons of the events that the operator records for an etcd cluster (ETCD-236).
const (
	// EtcdEventReasonDatabaseNearLimit is the reason of the event that is recorded when the condition
	// DatabaseSizeWithinLimit becomes False with the reason NearLimit, or names another member with it.
	EtcdEventReasonDatabaseNearLimit = "DatabaseNearLimit"
	// EtcdEventReasonDatabaseQuotaExceeded is the reason of the event that is recorded when the condition
	// DatabaseSizeWithinLimit becomes False with the reason QuotaExceeded, or names another member with it.
	EtcdEventReasonDatabaseQuotaExceeded = "DatabaseQuotaExceeded"
)

// The rules below judge a change of spec.version against status.version, so they are at the root of the schema
// (ETCD-201 to ETCD-203, ETCD-212). Each one passes an update that leaves spec.version as it is, such as every write of
// the status. While status.version is not set, only the first applies; once it is set, only the other three do.
// +kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || !has(self.spec.version) || !has(oldSelf.spec.version) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^[0-9]+[.][0-9]+[.][0-9]+$') || (has(self.status) && has(self.status.version)) || !oldSelf.spec.version.matches('^[0-9]+[.][0-9]+[.][0-9]+$') || (int(self.spec.version.split('.')[0]) == int(oldSelf.spec.version.split('.')[0]) && int(self.spec.version.split('.')[1]) == int(oldSelf.spec.version.split('.')[1]))",message="changes the minor version before the operator has reported the version of the cluster in status.version",fieldPath=".spec.version"
// +kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || !has(self.spec.version) || !has(oldSelf.spec.version) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^[0-9]+[.][0-9]+[.][0-9]+$') || !has(self.status) || !has(self.status.version) || (int(self.spec.version.split('.')[0]) == int(self.status.version.split('.')[0]) && int(self.spec.version.split('.')[1]) >= int(self.status.version.split('.')[1]))",messageExpression="'lowers the minor version: the cluster is at ' + self.status.version",fieldPath=".spec.version"
// +kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || !has(self.spec.version) || !has(oldSelf.spec.version) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^[0-9]+[.][0-9]+[.][0-9]+$') || !has(self.status) || !has(self.status.version) || int(self.spec.version.split('.')[0]) != int(self.status.version.split('.')[0]) || int(self.spec.version.split('.')[1]) <= int(self.status.version.split('.')[1]) + 1",messageExpression="'skips a minor version: the cluster is at ' + self.status.version",fieldPath=".spec.version"
// +kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || !has(self.spec.version) || !has(oldSelf.spec.version) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^[0-9]+[.][0-9]+[.][0-9]+$') || !has(self.status) || !has(self.status.version) || int(self.spec.version.split('.')[0]) != int(self.status.version.split('.')[0]) || int(self.spec.version.split('.')[1]) != int(self.status.version.split('.')[1]) + 1 || !(int(self.status.version.split('.')[1]) in {5: 32, 6: 11}) || int(self.status.version.split('.')[2]) >= {5: 32, 6: 11}[int(self.status.version.split('.')[1])]",messageExpression="'needs a later patch version first: the cluster is at ' + self.status.version + '; an update to 3.6 needs 3.5.32 or later, and an update to 3.7 needs 3.6.11 or later'",fieldPath=".spec.version"
//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:subresource:scale:specpath=.spec.replicas,statuspath=.status.replicas
//+kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,JSONPath=`.status.replicas`

// Etcd is an etcd cluster whose members run in virtual machines. The operator creates the members, the certificates
// of the cluster, and a Service through which clients reach it. A ControlPlane object names one as the store of its
// API server.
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

// VersionOrDefault returns the version, or DefaultEtcdVersion when the object names none.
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

// ImageClaimName returns the name of the PersistentVolumeClaim of the boot image, or an empty string when the boot
// image is a containerDisk or not set.
func (spec *EtcdSpec) ImageClaimName() string {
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

// IsVersionUpToDate reports whether the condition VersionUpToDate is True.
func (status *EtcdStatus) IsVersionUpToDate() bool {
	return meta.IsStatusConditionTrue(status.Conditions, EtcdConditionTypeVersionUpToDate)
}

// WithVersionUpToDate returns the status with the condition VersionUpToDate set, by a writer that read the given
// generation of the object: True when the reason is UpToDate, and False with any other reason (ETCD-206, ETCD-113).
func (status *EtcdStatus) WithVersionUpToDate(generation int64, reason, message string) *EtcdStatus {
	return status.withCondition(generation, EtcdConditionTypeVersionUpToDate, reason == EtcdReasonUpToDate, reason,
		message)
}

// WithCertificatesUpToDate returns the status with the condition CertificatesUpToDate set, by a writer that read the
// given generation of the object: True when the reason is UpToDate, and False with any other reason (ETCD-216,
// ETCD-113).
func (status *EtcdStatus) WithCertificatesUpToDate(generation int64, reason, message string) *EtcdStatus {
	return status.withCondition(generation, EtcdConditionTypeCertificatesUpToDate, reason == EtcdReasonUpToDate,
		reason, message)
}

// WithDatabaseSizeWithinLimit returns the status with the condition DatabaseSizeWithinLimit set, by a writer that read
// the given generation of the object: True with the reason WithinLimit, and False with the other reasons.
func (status *EtcdStatus) WithDatabaseSizeWithinLimit(generation int64, reason, message string) *EtcdStatus {
	return status.withCondition(generation, EtcdConditionTypeDatabaseSizeWithinLimit, reason == EtcdReasonWithinLimit,
		reason, message)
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
