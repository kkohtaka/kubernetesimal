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

// EtcdNodeSetSpec is the number and the template of the EtcdNode objects of one EtcdNodeSet.
type EtcdNodeSetSpec struct {
	// Replicas is the number of EtcdNode objects that the set wants.
	//+kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`

	// AsFirstNode is whether the EtcdNode that is created is the first member of a cluster, which starts the cluster.
	// It is outside the template, so that the template, and with it the EtcdNodeSet, stays the same when it changes.
	// Absent means false.
	//+optional
	AsFirstNode bool `json:"asFirstNode,omitempty"`

	// Template describes the EtcdNode objects that are created when there are fewer than replicas.
	Template EtcdNodeTemplateSpec `json:"template,omitempty"`
}

// EtcdNodeSetStatus is the state of the EtcdNode objects of one EtcdNodeSet as the operator last saw it.
type EtcdNodeSetStatus struct {
	// Replicas repeats spec.replicas.
	//+kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas,omitempty"`

	// ActiveReplicas is the number of EtcdNode objects of the set that are not being deleted.
	//+kubebuilder:validation:Minimum=0
	ActiveReplicas int32 `json:"activeReplicas,omitempty"`

	// ReadyReplicas is the number of those EtcdNode objects that are ready, with the phase Running.
	//+kubebuilder:validation:Minimum=0
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// AvailableReplicas is the same as readyReplicas.
	//+kubebuilder:validation:Minimum=0
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`

	// ObservedGeneration is the generation of the EtcdNodeSet that the status was computed for.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:subresource:scale:specpath=.spec.replicas,statuspath=.status.replicas
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,priority=1,JSONPath=`.status.replicas`
//+kubebuilder:printcolumn:name="Active Replicas",type=integer,priority=1,JSONPath=`.status.activeReplicas`
//+kubebuilder:printcolumn:name="Ready Replicas",type=integer,JSONPath=`.status.readyReplicas`
//+kubebuilder:printcolumn:name="Available Replicas",type=integer,priority=1,JSONPath=`.status.availableReplicas`

// EtcdNodeSet keeps a number of EtcdNode objects of one template. Only the operator creates its objects.
type EtcdNodeSet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EtcdNodeSetSpec   `json:"spec,omitempty"`
	Status EtcdNodeSetStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// EtcdNodeSetList contains a list of EtcdNodeSet
type EtcdNodeSetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EtcdNodeSet `json:"items"`
}

func init() {
	register(&EtcdNodeSet{}, &EtcdNodeSetList{})
}
