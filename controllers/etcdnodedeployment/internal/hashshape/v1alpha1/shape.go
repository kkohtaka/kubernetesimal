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

// Package v1alpha1 holds the shape that the template of an EtcdNodeDeployment had before EtcdNodeSpec got the field
// ContainerDiskImage. The name of an EtcdNodeSet is a hash of what go-spew prints of its template, which includes the
// name of the package and of every type, and every field, also an empty one. A template is hashed in this shape, so
// that the hash of a template without a containerDisk, and with it the name of its EtcdNodeSet, is what it was before
// the field was added (ETCD-068).
//
// The package and its types are named as those of the API, since go-spew prints their names. Every field of
// EtcdNodeSpec but ContainerDiskImage is here, in the same order and of the same type; a test checks that.
package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// EtcdNodeTemplateSpec is kubernetesimalv1alpha1.EtcdNodeTemplateSpec in the shape that it had before
// ContainerDiskImage.
type EtcdNodeTemplateSpec struct {
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec EtcdNodeSpec `json:"spec,omitempty"`
}

// EtcdNodeSpec is kubernetesimalv1alpha1.EtcdNodeSpec without ContainerDiskImage.
type EtcdNodeSpec struct {
	Version                        string                      `json:"version"`
	ImagePersistentVolumeClaimRef  corev1.LocalObjectReference `json:"imagePersistentVolumeClaimRef"`
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector   `json:"loginPasswordSecretKeySelector,omitempty"`
	CACertificateRef               corev1.SecretKeySelector    `json:"caCertificateRef"`
	CAPrivateKeyRef                corev1.SecretKeySelector    `json:"caPrivateKeyRef"`
	ClientCertificateRef           corev1.SecretKeySelector    `json:"clientCertificateRef,omitempty"`
	ClientPrivateKeyRef            corev1.SecretKeySelector    `json:"clientPrivateKeyRef,omitempty"`
	SSHPrivateKeyRef               corev1.SecretKeySelector    `json:"sshPrivateKeyRef"`
	SSHPublicKeyRef                corev1.SecretKeySelector    `json:"sshPublicKeyRef"`
	ServiceRef                     corev1.LocalObjectReference `json:"serviceRef"`
	AsFirstNode                    bool                        `json:"asFirstNode"`
}

// FromTemplate returns a template in the shape that it had before ContainerDiskImage, and the reference of its
// containerDisk, which that shape does not have.
func FromTemplate(template *kubernetesimalv1alpha1.EtcdNodeTemplateSpec) (EtcdNodeTemplateSpec, string) {
	spec := &template.Spec
	return EtcdNodeTemplateSpec{
		ObjectMeta: template.ObjectMeta,
		Spec: EtcdNodeSpec{
			Version:                        spec.Version,
			ImagePersistentVolumeClaimRef:  spec.ImagePersistentVolumeClaimRef,
			LoginPasswordSecretKeySelector: spec.LoginPasswordSecretKeySelector,
			CACertificateRef:               spec.CACertificateRef,
			CAPrivateKeyRef:                spec.CAPrivateKeyRef,
			ClientCertificateRef:           spec.ClientCertificateRef,
			ClientPrivateKeyRef:            spec.ClientPrivateKeyRef,
			SSHPrivateKeyRef:               spec.SSHPrivateKeyRef,
			SSHPublicKeyRef:                spec.SSHPublicKeyRef,
			ServiceRef:                     spec.ServiceRef,
			AsFirstNode:                    spec.AsFirstNode,
		},
	}, spec.ContainerDiskImage
}
