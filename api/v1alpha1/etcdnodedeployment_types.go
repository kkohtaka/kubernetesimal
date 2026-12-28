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

// EtcdNodeDeploymentSpec is the number and the template of the EtcdNode objects of an Etcd object, as the operator
// sets them.
type EtcdNodeDeploymentSpec struct {
	// Replicas is the number of members.
	//+kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`

	// AsFirstNode is whether the EtcdNode that is created is the first member of a cluster, which starts the cluster.
	// It is outside the template, so that the template, and with it the EtcdNodeSet, stays the same when it changes.
	// Absent means false.
	//+optional
	AsFirstNode bool `json:"asFirstNode,omitempty"`

	// Template describes the EtcdNode objects. A change of it replaces the members, one at a time.
	Template EtcdNodeTemplateSpec `json:"template,omitempty"`

	// RevisionHistoryLimit is the number of old EtcdNodeSets without EtcdNode objects that are kept. Unset, or
	// 2147483647, keeps all of them.
	//+kubebuilder:validation:Minimum=0
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`
}

// EtcdNodeDeploymentStatus is the state of the EtcdNode objects of an Etcd object as the operator last saw it.
type EtcdNodeDeploymentStatus struct {
	// Replicas is the sum of status.replicas of all EtcdNodeSets.
	//+kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas,omitempty"`

	// UpdatedReplicas is status.replicas of the EtcdNodeSet of the template.
	//+kubebuilder:validation:Minimum=0
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`

	// ReadyReplicas is the number of members of all EtcdNodeSets that are ready.
	//+kubebuilder:validation:Minimum=0
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// AvailableReplicas is the number of members of all EtcdNodeSets that are available, which is the number that are
	// ready.
	//+kubebuilder:validation:Minimum=0
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`

	// UnavailableReplicas is the number of members that the EtcdNodeSets want and that are not available.
	//+kubebuilder:validation:Minimum=0
	UnavailableReplicas int32 `json:"unavailableReplicas,omitempty"`

	// ObservedGeneration is the generation of the EtcdNodeDeployment that the status was computed for.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// CollisionCount counts the collisions of the hash of the template, which the name of a new EtcdNodeSet is made
	// of. It is part of the hash, so that the next EtcdNodeSet gets another name.
	CollisionCount *int32 `json:"collisionCount,omitempty"`

	// Revision is the revision of the EtcdNodeSet of the template.
	//+kubebuilder:default=0
	Revision *int64 `json:"revision,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:subresource:scale:specpath=.spec.replicas,statuspath=.status.replicas
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,priority=1,JSONPath=`.status.replicas`
//+kubebuilder:printcolumn:name="Updated Replicas",type=integer,priority=1,JSONPath=`.status.updatedReplicas`
//+kubebuilder:printcolumn:name="Ready Replicas",type=integer,JSONPath=`.status.readyReplicas`
//+kubebuilder:printcolumn:name="Available Replicas",type=integer,priority=1,JSONPath=`.status.availableReplicas`
//+kubebuilder:printcolumn:name="Unavailable Replicas",type=integer,priority=1,JSONPath=`.status.unavailableReplicas`

// EtcdNodeDeployment keeps the EtcdNode objects of an Etcd object at their number and template, through
// EtcdNodeSets. Only the operator creates its objects.
type EtcdNodeDeployment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EtcdNodeDeploymentSpec   `json:"spec,omitempty"`
	Status EtcdNodeDeploymentStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// EtcdNodeDeploymentList contains a list of EtcdNodeDeployment
type EtcdNodeDeploymentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EtcdNodeDeployment `json:"items"`
}

func init() {
	register(&EtcdNodeDeployment{}, &EtcdNodeDeploymentList{})
}
