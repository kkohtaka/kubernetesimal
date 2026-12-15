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
	"time"

	corev1 "k8s.io/api/core/v1"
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
type EtcdSpec struct {
	// Version is the desired version of the etcd cluster, in the form MAJOR.MINOR.PATCH.
	//+kubebuilder:default="3.5.1"
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	Version *string `json:"version,omitempty"`

	// Replicas is the desired number of etcd replicas.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	Replicas *int32 `json:"replicas,omitempty"`

	// ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
	// to boot VirtualMachines.
	ImagePersistentVolumeClaimRef LocalPersistentVolumeClaimReference `json:"imagePersistentVolumeClaimRef"`

	// LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
	// virtual machines.
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`
}

// EtcdStatus defines the observed state of Etcd
type EtcdStatus struct {
	// Phase indicates phase of the etcd cluster.
	//+kubebuilder:default=Creating
	Phase EtcdPhase `json:"phase"`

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

	// Conditions is a list of statuses respected to certain conditions.
	Conditions []EtcdCondition `json:"conditions,omitempty"`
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

// EtcdCondition defines a status respected to a certain condition.
type EtcdCondition struct {
	// Type is the type of the condition.
	Type EtcdConditionType `json:"type"`
	// Status is the status of the condition.
	Status corev1.ConditionStatus `json:"status"`
	// Last time we probed the condition.
	LastProbeTime *metav1.Time `json:"lastProbeTime,omitempty"`
	// Last time the condition transitioned from one status to another.
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`
	// Unique, one-word, CamelCase reason for the condition's last transition.
	Reason string `json:"reason,omitempty"`
	// Human-readable message indicating details about last transition.
	Message string `json:"message,omitempty"`
}

// EtcdConditionType represents a type of condition.
// +kubebuilder:validation:Enum=Ready;MembersHealthy;NameConflict
type EtcdConditionType string

const (
	// EtcdConditionTypeReady is a status respective to a cluster readiness.
	EtcdConditionTypeReady EtcdConditionType = "Ready"

	// EtcdConditionTypeMembersHealthy indicates whether all EtcdNodes are registered successfully and healthy.
	EtcdConditionTypeMembersHealthy EtcdConditionType = "MembersHealthy"

	// EtcdConditionTypeNameConflict is True while an object that the operator would create under a fixed name exists
	// and is not owned by the operator. Its message names the object.
	EtcdConditionTypeNameConflict EtcdConditionType = "NameConflict"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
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

func (status *EtcdStatus) LastReadyProbeTime() *metav1.Time {
	for i := range status.Conditions {
		if status.Conditions[i].Type == EtcdConditionTypeReady {
			return status.Conditions[i].LastProbeTime
		}
	}
	return nil
}

func (status *EtcdStatus) IsReady() bool {
	for i := range status.Conditions {
		if status.Conditions[i].Type == EtcdConditionTypeReady {
			return status.Conditions[i].Status == corev1.ConditionTrue
		}
	}
	return false
}

func (status *EtcdStatus) IsReadyOnce() bool {
	for i := range status.Conditions {
		if status.Conditions[i].Type == EtcdConditionTypeReady {
			return !status.Conditions[i].LastProbeTime.IsZero()
		}
	}
	return false
}

func (status *EtcdStatus) AreMembersHealthy() bool {
	for i := range status.Conditions {
		if status.Conditions[i].Type == EtcdConditionTypeMembersHealthy {
			return status.Conditions[i].Status == corev1.ConditionTrue
		}
	}
	return false
}

func (status *EtcdStatus) WithReady(
	ready bool,
	message string,
) *EtcdStatus {
	return status.WithStatusCondition(
		EtcdConditionTypeReady,
		ready,
		message,
	)
}

func (status *EtcdStatus) WithMembersHealthy(
	ready bool,
	message string,
) *EtcdStatus {
	return status.WithStatusCondition(
		EtcdConditionTypeMembersHealthy,
		ready,
		message,
	)
}

func (status *EtcdStatus) WithStatusCondition(
	conditionType EtcdConditionType,
	ready bool,
	message string,
) *EtcdStatus {
	newStatus := status.DeepCopy()
	now := metav1.NewTime(time.Now())
	condStatus := corev1.ConditionFalse
	if ready {
		condStatus = corev1.ConditionTrue
	}
	for i := range newStatus.Conditions {
		if newStatus.Conditions[i].Type == conditionType {
			if newStatus.Conditions[i].Status != condStatus {
				newStatus.Conditions[i].LastTransitionTime = &now
			}
			if ready {
				newStatus.Conditions[i].LastProbeTime = &now
			}
			newStatus.Conditions[i].Status = condStatus
			newStatus.Conditions[i].Message = message
			return newStatus
		}
	}
	var lastProbeTime *metav1.Time
	if ready {
		lastProbeTime = &now
	}
	newStatus.Conditions = append(
		newStatus.Conditions,
		EtcdCondition{
			Type:               conditionType,
			Status:             condStatus,
			LastProbeTime:      lastProbeTime,
			LastTransitionTime: &now,
			Message:            message,
		},
	)
	return newStatus
}

// NameConflict returns the message of the condition NameConflict while it is True, and an empty string otherwise.
func (status *EtcdStatus) NameConflict() string {
	for i := range status.Conditions {
		if status.Conditions[i].Type == EtcdConditionTypeNameConflict &&
			status.Conditions[i].Status == corev1.ConditionTrue {
			return status.Conditions[i].Message
		}
	}
	return ""
}

// WithNameConflict returns the status with the condition NameConflict set: True with the message when the message is
// not empty, and False when it is. A status without the condition is returned as it is when the message is empty, so
// that the condition appears only once there has been a conflict. The times of the condition change only when its
// status does, so that a conflict that lasts does not change the status on every pass.
func (status *EtcdStatus) WithNameConflict(message string) *EtcdStatus {
	newStatus := status.DeepCopy()
	condStatus := corev1.ConditionFalse
	if message != "" {
		condStatus = corev1.ConditionTrue
	}
	now := metav1.NewTime(time.Now())
	for i := range newStatus.Conditions {
		if newStatus.Conditions[i].Type == EtcdConditionTypeNameConflict {
			if newStatus.Conditions[i].Status != condStatus {
				newStatus.Conditions[i].Status = condStatus
				newStatus.Conditions[i].LastTransitionTime = &now
			}
			newStatus.Conditions[i].Message = message
			return newStatus
		}
	}
	if message == "" {
		return newStatus
	}
	newStatus.Conditions = append(newStatus.Conditions, EtcdCondition{
		Type:               EtcdConditionTypeNameConflict,
		Status:             condStatus,
		LastTransitionTime: &now,
		Message:            message,
	})
	return newStatus
}
