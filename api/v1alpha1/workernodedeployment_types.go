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

// WorkerNodeDeploymentSpec is the number and the template of the WorkerNode objects of a NodePool, as the operator
// sets them. A change of the template replaces the WorkerNode objects with a surge of one, which is not configurable.
type WorkerNodeDeploymentSpec struct {
	// Replicas is the number of desired WorkerNode objects.
	//+kubebuilder:validation:Minimum=0
	//+kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`

	// Template describes the WorkerNode objects.
	Template WorkerNodeTemplateSpec `json:"template,omitempty"`

	// RevisionHistoryLimit is the number of old WorkerNodeSets without WorkerNode objects that are kept. Unset keeps
	// all of them.
	//+kubebuilder:validation:Minimum=0
	//+optional
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`

	// Paused stops the rollout: while it is set, no WorkerNode object is created or removed, and the replicas of each
	// WorkerNodeSet are lowered to the WorkerNode objects that it has. The NodePool controller sets it while the
	// control plane is not available (NP-070).
	//+optional
	Paused bool `json:"paused,omitempty"`
}

// WorkerNodeDeploymentStatus is the state of the WorkerNode objects of a NodePool as the operator last saw it.
type WorkerNodeDeploymentStatus struct {
	// Replicas is the number of WorkerNode objects of all WorkerNodeSets that are not being deleted.
	//+kubebuilder:validation:Minimum=0
	//+optional
	Replicas int32 `json:"replicas,omitempty"`

	// UpdatedReplicas is the number of those WorkerNode objects that belong to the WorkerNodeSet of the template.
	//+kubebuilder:validation:Minimum=0
	//+optional
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`

	// ReadyReplicas is the number of those WorkerNode objects that are ready.
	//+kubebuilder:validation:Minimum=0
	//+optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// ObservedGeneration is the generation of the WorkerNodeDeployment that the status was computed for.
	//+optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// CollisionCount counts the collisions of the hash of the template, which the name of a new WorkerNodeSet is made
	// of. It is part of the hash, so that the next WorkerNodeSet gets another name.
	//+optional
	CollisionCount *int32 `json:"collisionCount,omitempty"`

	// Revision is the revision of the WorkerNodeSet of the template.
	//+optional
	Revision *int64 `json:"revision,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,JSONPath=`.status.replicas`
//+kubebuilder:printcolumn:name="Updated Replicas",type=integer,priority=1,JSONPath=`.status.updatedReplicas`
//+kubebuilder:printcolumn:name="Ready Replicas",type=integer,JSONPath=`.status.readyReplicas`

// WorkerNodeDeployment keeps the WorkerNode objects of a NodePool at their number and template, through
// WorkerNodeSets. Only the operator creates its objects.
type WorkerNodeDeployment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkerNodeDeploymentSpec   `json:"spec,omitempty"`
	Status WorkerNodeDeploymentStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// WorkerNodeDeploymentList contains a list of WorkerNodeDeployment
type WorkerNodeDeploymentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkerNodeDeployment `json:"items"`
}

func init() {
	register(&WorkerNodeDeployment{}, &WorkerNodeDeploymentList{})
}
