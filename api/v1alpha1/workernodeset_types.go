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

// WorkerNodeSetSpec is the number and the template of the WorkerNode objects of one WorkerNodeSet.
type WorkerNodeSetSpec struct {
	// Replicas is the number of desired WorkerNode objects.
	//+kubebuilder:validation:Minimum=0
	//+kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`

	// Template describes the WorkerNode objects that are created when there are fewer than Replicas.
	Template WorkerNodeTemplateSpec `json:"template,omitempty"`
}

// WorkerNodeSetStatus is the state of the WorkerNode objects of one WorkerNodeSet as the operator last saw it.
type WorkerNodeSetStatus struct {
	// Replicas is the number of WorkerNode objects of the set that are not being deleted.
	//+kubebuilder:validation:Minimum=0
	//+optional
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of those WorkerNode objects that are ready.
	//+kubebuilder:validation:Minimum=0
	//+optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// ObservedGeneration is the generation of the WorkerNodeSet that the status was computed for.
	//+optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:printcolumn:name="Desired Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Current Replicas",type=integer,JSONPath=`.status.replicas`
//+kubebuilder:printcolumn:name="Ready Replicas",type=integer,JSONPath=`.status.readyReplicas`

// WorkerNodeSet keeps a number of WorkerNode objects of one template. Only the operator creates its objects.
type WorkerNodeSet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkerNodeSetSpec   `json:"spec,omitempty"`
	Status WorkerNodeSetStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// WorkerNodeSetList contains a list of WorkerNodeSet
type WorkerNodeSetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkerNodeSet `json:"items"`
}

func init() {
	register(&WorkerNodeSet{}, &WorkerNodeSetList{})
}
