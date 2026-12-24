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

// LocalEtcdReference names an Etcd object in the namespace of the object that refers to it.
// +structType=atomic
type LocalEtcdReference struct {
	// Name is the name of the Etcd object.
	//+kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// APIEndpoint is the host and the port at which an API server is reached.
type APIEndpoint struct {
	// Host is the name or the address of the API server.
	//+kubebuilder:validation:MinLength=1
	Host string `json:"host"`

	// Port is the port of the API server.
	//+kubebuilder:validation:Minimum=1
	//+kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
}

// ControlPlaneSpec defines the desired state of ControlPlane
//
// +kubebuilder:validation:XValidation:rule="!has(self.podCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip()))",message="spec.podCIDR overlaps spec.serviceCIDR",fieldPath=".podCIDR"
type ControlPlaneSpec struct {
	// Version is the Kubernetes version of the control plane, in the form vMAJOR.MINOR.PATCH. It cannot be changed.
	//+kubebuilder:validation:Pattern=`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.version cannot be changed"
	Version string `json:"version"`

	// Replicas is the desired number of replicas of each component of the control plane.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// EtcdRef names the Etcd object in the same namespace whose etcd cluster the control plane uses. It cannot be
	// changed.
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.etcdRef cannot be changed"
	EtcdRef LocalEtcdReference `json:"etcdRef"`

	// ServiceCIDR is the IPv4 network, with a prefix length from 12 to 28, from which the Services of the workload
	// cluster get their addresses. It cannot be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self)",message="spec.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.serviceCIDR cannot be changed"
	ServiceCIDR string `json:"serviceCIDR"`

	// PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
	// their ranges of Pod addresses, a /24 each. It must not overlap ServiceCIDR, and it cannot be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 8 && cidr(self).prefixLength() <= 22 && cidr(self).masked() == cidr(self)",message="spec.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.podCIDR cannot be changed"
	PodCIDR string `json:"podCIDR"`

	// ControlPlaneEndpoint is the endpoint at which the API server of the control plane is reached. The operator
	// writes it.
	//+optional
	ControlPlaneEndpoint *APIEndpoint `json:"controlPlaneEndpoint,omitempty"`
}

// ControlPlaneStatus defines the observed state of ControlPlane
type ControlPlaneStatus struct {
	// Initialization records what has happened to the control plane at least once.
	//+optional
	Initialization *ControlPlaneInitializationStatus `json:"initialization,omitempty"`

	// Version is the version that the API server last reported. It is absent until the API server has answered.
	//+optional
	Version *string `json:"version,omitempty"`

	// ReadyReplicas is the smallest of the numbers of ready replicas of the API server, of the controller manager,
	// and of the scheduler.
	//+optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Conditions is a list of statuses respected to certain conditions.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ControlPlaneInitializationStatus records what has happened to a control plane at least once. A field of it, once
// set, is never cleared.
type ControlPlaneInitializationStatus struct {
	// ControlPlaneInitialized is true once the condition Available has been True. It is absent before then.
	//+optional
	ControlPlaneInitialized *bool `json:"controlPlaneInitialized,omitempty"`
}

// The types of the conditions of a control plane (CP-064).
const (
	// ControlPlaneConditionTypeAvailable is True while the API server of the control plane answers that it is ready.
	ControlPlaneConditionTypeAvailable = "Available"
	// ControlPlaneConditionTypeNameConflict is True while an object that the operator would create under a fixed
	// name exists and is not owned by the operator.
	ControlPlaneConditionTypeNameConflict = "NameConflict"
)

// The reasons of the conditions of a control plane (CP-064).
const (
	// ControlPlaneReasonDeleting is the reason of Available while the object is being deleted.
	ControlPlaneReasonDeleting = "Deleting"
	// ControlPlaneReasonEtcdInUse is the reason of Available while another control plane has the etcd cluster.
	ControlPlaneReasonEtcdInUse = "EtcdInUse"
	// ControlPlaneReasonWaitingForEtcd is the reason of Available while the operator waits for the Etcd object.
	ControlPlaneReasonWaitingForEtcd = "WaitingForEtcd"
	// ControlPlaneReasonAPIServerReady is the reason of Available when it is True.
	ControlPlaneReasonAPIServerReady = "APIServerReady"
	// ControlPlaneReasonAPIServerNotReady is the reason of Available when the API server does not answer that it is
	// ready.
	ControlPlaneReasonAPIServerNotReady = "APIServerNotReady"
	// ControlPlaneReasonObjectNotOwned is the reason of NameConflict when it is True.
	ControlPlaneReasonObjectNotOwned = "ObjectNotOwned"
	// ControlPlaneReasonNoConflict is the reason of NameConflict when it is False.
	ControlPlaneReasonNoConflict = "NoConflict"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 53",message="the name of a ControlPlane must be at most 53 characters long"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="the name of a ControlPlane must consist of lower-case letters, digits, and hyphens only, begin with a letter, and end with a letter or a digit"
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
//+kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
//+kubebuilder:printcolumn:name="Available",type=string,JSONPath=`.status.conditions[?(@.type=="Available")].status`
//+kubebuilder:printcolumn:name="Initialized",type=boolean,JSONPath=`.status.initialization.controlPlaneInitialized`

// ControlPlane is the Schema for the controlplanes API. It describes the control plane of a Kubernetes cluster that
// uses the etcd cluster of an Etcd object.
type ControlPlane struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ControlPlaneSpec   `json:"spec,omitempty"`
	Status ControlPlaneStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// ControlPlaneList contains a list of ControlPlane
type ControlPlaneList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ControlPlane `json:"items"`
}

func init() {
	register(&ControlPlane{}, &ControlPlaneList{})
}
