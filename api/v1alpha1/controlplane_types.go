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

// ControlPlaneNetworkSpec is the network of the workload cluster: the address ranges of its Services and its Pods.
//
// +kubebuilder:validation:XValidation:rule="!has(self.podCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip()))",message="spec.network.podCIDR overlaps spec.network.serviceCIDR",fieldPath=".podCIDR"
type ControlPlaneNetworkSpec struct {
	// ServiceCIDR is the IPv4 network, with a prefix length from 12 to 28, from which the Services of the workload
	// cluster get their addresses, such as 10.96.0.0/16. Cluster DNS gets its tenth address. It cannot be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self)",message="spec.network.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.serviceCIDR cannot be changed"
	ServiceCIDR string `json:"serviceCIDR"`

	// PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
	// their ranges of Pod addresses, a /24 each, such as 10.244.0.0/16. It must not overlap serviceCIDR, and it cannot
	// be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 8 && cidr(self).prefixLength() <= 22 && cidr(self).masked() == cidr(self)",message="spec.network.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.podCIDR cannot be changed"
	PodCIDR string `json:"podCIDR"`

	// Plugin says which network plugin the operator installs in the workload cluster: Cilium, or None, for a plugin
	// that the user installs. It cannot be changed.
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.plugin cannot be changed"
	Plugin NetworkPlugin `json:"plugin"`
}

// NetworkPlugin is the network plugin that the operator installs in a workload cluster.
// +kubebuilder:validation:Enum=Cilium;None
type NetworkPlugin string

const (
	// NetworkPluginCilium makes the operator install Cilium in the workload cluster.
	NetworkPluginCilium NetworkPlugin = "Cilium"
	// NetworkPluginNone makes the operator install no network plugin: the user installs one.
	NetworkPluginNone NetworkPlugin = "None"
)

// ControlPlaneSpec is the control plane that you want: its Kubernetes version, its number of replicas, its etcd
// cluster, and the address ranges of its workload cluster.
type ControlPlaneSpec struct {
	// Version is the Kubernetes version of the control plane, in the form vMAJOR.MINOR.PATCH. A change is judged
	// against status.version, the version that the control plane is at: it may change the patch version, in either
	// direction, or go to any version of the next minor version, and it may not lower the minor version, change the
	// major version, or skip a minor version. While status.version is not set, only the patch version can change.
	// While a change is in progress, a change back to the version of status.version is accepted. The operator changes
	// the API server first, then the controller manager and the scheduler, then the workload cluster, and the condition
	// VersionUpToDate shows the progress.
	//+kubebuilder:validation:Pattern=`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	Version string `json:"version"`

	// Replicas is the number of replicas of each component of the control plane: the API server, the controller
	// manager, and the scheduler. A change adds or stops only as many replicas as needed. While it changes between two
	// and more, the control plane stays available.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// EtcdRef names the Etcd object in the same namespace whose etcd cluster stores the data of the workload cluster.
	// The operator starts the API server once that etcd cluster is ready, and only one control plane uses an etcd
	// cluster at a time. It cannot be changed.
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.etcdRef cannot be changed"
	EtcdRef LocalEtcdReference `json:"etcdRef"`

	// Network is the network of the workload cluster: the address ranges of its Services and its Pods, and its network
	// plugin.
	Network ControlPlaneNetworkSpec `json:"network"`

	// ControlPlaneEndpoint is where the API server of the control plane is reached: the Service NAME-apiserver, where
	// NAME is the name of the ControlPlane object, as NAME-apiserver.NAMESPACE.svc on port 6443. The operator writes
	// it once it has created the Service. Do not set it: the operator writes its own value back within one minute.
	//+optional
	ControlPlaneEndpoint *APIEndpoint `json:"controlPlaneEndpoint,omitempty"`

	// Encryption holds the settings of the encryption of the data that the API server stores in etcd: how often the
	// encryption key is rotated, and a time before which every key is rotated at once. The API server encrypts the
	// data of every control plane, with or without this field, and no field turns the encryption or the rotation off.
	// The operator encrypts the data of a control plane that it creates, with one key that it does not rotate yet, so
	// this field has no effect until it does. The data of a control plane that an earlier release of the operator
	// created is not encrypted yet.
	//+optional
	Encryption *ControlPlaneEncryption `json:"encryption,omitempty"`
}

// ControlPlaneEncryption holds the settings of the encryption of the data of a control plane in etcd (CP-230). Both
// fields can be changed and removed.
type ControlPlaneEncryption struct {
	// RotationInterval is how long the operator writes with an encryption key before it rotates it: a duration in
	// hours, minutes, and seconds, such as 2160h, from 168h (7 days) to 8760h (365 days). The operator rotates a key
	// at a time between the interval and eleven tenths of the interval after the key was created. Default 2160h (90
	// days).
	//+kubebuilder:default="2160h"
	//+kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+h)?([0-9]+m)?([0-9]+s)?$') && self != '' && duration(self) >= duration('168h') && duration(self) <= duration('8760h')",message="must be a duration in hours, minutes, and seconds, such as 2160h, from 168h to 8760h"
	//+optional
	RotationInterval *metav1.Duration `json:"rotationInterval,omitempty"`

	// RotateKeysOlderThan asks for a rotation of the encryption key: a key that was created before this time, in the
	// form of RFC 3339, is rotated once the time has come. Set it to the present time to rotate the key at once.
	// Applying the same value again asks for nothing, because the new key is created after it.
	//+optional
	RotateKeysOlderThan *metav1.Time `json:"rotateKeysOlderThan,omitempty"`
}

// ControlPlaneStatus is the state of the control plane as the operator last saw it. The operator writes it.
type ControlPlaneStatus struct {
	// Initialization records what has happened to the control plane at least once. Its fields are never cleared.
	//+optional
	Initialization *ControlPlaneInitializationStatus `json:"initialization,omitempty"`

	// Version is the version that the control plane is at, such as v1.37.0: the last version that the API server
	// answered with at /version while every replica of the three components ran it and the workload cluster was told
	// it. It is absent until that has happened for the first time.
	//+optional
	Version *string `json:"version,omitempty"`

	// ReadyReplicas is the smallest of the numbers of ready replicas of the API server, of the controller manager,
	// and of the scheduler.
	//+optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// EtcdClientCertificateExpirationTime is the end of the validity of the etcd client certificate of the API server,
	// in the Secret NAME-apiserver-etcd-client. The operator replaces the certificate before then. It is absent while
	// the Secret holds no certificate that can be read, and stays, in the past, after the certificate has expired.
	//+optional
	EtcdClientCertificateExpirationTime *metav1.Time `json:"etcdClientCertificateExpirationTime,omitempty"`

	// Conditions are the conditions of the control plane. Available is True, with the reason APIServerReady, while the
	// API server answers /readyz. Otherwise it is False with the reason Deleting, EtcdInUse (another control plane uses
	// the etcd cluster), WaitingForEtcd, or APIServerNotReady. Once Available has been True, the control plane also has
	// AddonsReady, True while kube-proxy runs on every node and CoreDNS runs, and TunnelReady, True while the agent of
	// the tunnel (konnectivity-agent) runs on every node. When either is False, its reason and message say what is
	// missing. NameConflict exists once an object that the operator would create under its name was found and not
	// owned by the operator: True with the reason ObjectNotOwned and the object in its message while it is there, then
	// False with the reason NoConflict. EtcdClientCertificateUpToDate exists once the etcd client certificate of the
	// API server does: True with the reason UpToDate, and False with the reason CertificateOverdue while the
	// certificate is still in use an hour after it became due, or a twelfth of its validity when that is less.
	// DataEncrypted says whether the data in etcd is encrypted: True with the reason Encrypted once no replica serves
	// plain data, every replica writes with the write key, and the last check passed, and with RotatingKey,
	// WaitingForBackup, OldKeysLeft, or RewritingOldKeys during a rotation; otherwise False with the reason Deleting,
	// KeysMissing, ConfigurationInvalid, WaitingForAPIServer, LoadingConfiguration, PlainDataLeft, or
	// RewritingPlainData. The operator does not rotate keys, rewrite values, or take back lost keys yet, so the
	// reasons KeysMissing, ConfigurationInvalid, PlainDataLeft, RotatingKey, WaitingForBackup, and OldKeysLeft do not
	// occur yet, and a control plane that an earlier release of the operator created stays False with the reason
	// LoadingConfiguration.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Encryption is the state of the encryption of the data in etcd: the names of the keys, when the next rotation is
	// due, and what the last check of the values found. The operator does not rotate keys yet and does not write
	// nextRotationTime.
	//+optional
	Encryption *ControlPlaneEncryptionStatus `json:"encryption,omitempty"`
}

// ControlPlaneEncryptionStatus is the state of the encryption of the data of a control plane in etcd, as the operator
// last saw it (CP-242). It holds the names of keys, never a key.
type ControlPlaneEncryptionStatus struct {
	// WriteKey is the name of the key that every replica of the API server writes with. It is absent while a replica
	// writes plain data.
	//+optional
	WriteKey *string `json:"writeKey,omitempty"`

	// ReadKeys are the names of the other keys that every replica has loaded, in the order of the configuration.
	//+listType=atomic
	//+optional
	ReadKeys []string `json:"readKeys,omitempty"`

	// KeysInUse are the names of the keys that values in etcd or backups may still need: the write key, and every
	// read key that is not retired.
	//+listType=set
	//+optional
	KeysInUse []string `json:"keysInUse,omitempty"`

	// NextRotationTime is when the next rotation of the write key is due. It is absent while there is no write key.
	//+optional
	NextRotationTime *metav1.Time `json:"nextRotationTime,omitempty"`

	// PlainDataServed is true while a replica of the API server serves plain data, and false otherwise.
	//+optional
	PlainDataServed *bool `json:"plainDataServed,omitempty"`

	// LastCheckTime is when the last check of the values in etcd ended. It is absent until the first check has ended.
	//+optional
	LastCheckTime *metav1.Time `json:"lastCheckTime,omitempty"`

	// StaleValues is the number of values that the last check found that were not written with the write key. It is
	// absent until the first check has ended.
	//+optional
	StaleValues *int64 `json:"staleValues,omitempty"`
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
	// ControlPlaneConditionTypeEtcdClientCertificateUpToDate is False while the etcd client certificate of the API
	// server is overdue: still in use after it should have been replaced (CP-250).
	ControlPlaneConditionTypeEtcdClientCertificateUpToDate = "EtcdClientCertificateUpToDate"
	// ControlPlaneConditionTypeVersionUpToDate is True while every replica of the control plane runs spec.version,
	// the workload cluster names it, and status.version shows it (CP-267). It is there once status.version has been
	// written for the first time.
	ControlPlaneConditionTypeVersionUpToDate = "VersionUpToDate"
	// ControlPlaneConditionTypeDataEncrypted says whether the data of the control plane in etcd is encrypted (CP-240).
	ControlPlaneConditionTypeDataEncrypted = "DataEncrypted"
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
	// ControlPlaneReasonUpToDate is the reason of EtcdClientCertificateUpToDate and of VersionUpToDate when they are
	// True.
	ControlPlaneReasonUpToDate = "UpToDate"
	// ControlPlaneReasonCertificateOverdue is the reason of EtcdClientCertificateUpToDate when it is False.
	ControlPlaneReasonCertificateOverdue = "CertificateOverdue"
	// ControlPlaneReasonUpdatingAPIServer is the reason of VersionUpToDate while a change of the version is at the
	// API server.
	ControlPlaneReasonUpdatingAPIServer = "UpdatingAPIServer"
	// ControlPlaneReasonUpdatingControllerManagerAndScheduler is the reason of VersionUpToDate while a change of the
	// version is at the controller manager and the scheduler.
	ControlPlaneReasonUpdatingControllerManagerAndScheduler = "UpdatingControllerManagerAndScheduler"
	// ControlPlaneReasonUpdatingWorkloadCluster is the reason of VersionUpToDate while a change of the version is at
	// the version in the workload cluster, or every part is done and status.version does not show spec.version yet.
	ControlPlaneReasonUpdatingWorkloadCluster = "UpdatingWorkloadCluster"
	// ControlPlaneReasonNotProgressing is the reason of VersionUpToDate while the part that a change of the version is
	// at has made no progress for ten minutes.
	ControlPlaneReasonNotProgressing = "NotProgressing"
)

// The reasons of the condition DataEncrypted of a control plane (CP-240). It is also False with the reason
// ControlPlaneReasonDeleting while the object is being deleted.
const (
	// ControlPlaneReasonKeysMissing is the reason of DataEncrypted while keys that values in etcd need are missing
	// (CP-236).
	ControlPlaneReasonKeysMissing = "KeysMissing"
	// ControlPlaneReasonConfigurationInvalid is the reason of DataEncrypted while the Secret of the keys holds a
	// configuration that cannot be used (CP-237).
	ControlPlaneReasonConfigurationInvalid = "ConfigurationInvalid"
	// ControlPlaneReasonWaitingForAPIServer is the reason of DataEncrypted while the control plane has no replica yet.
	ControlPlaneReasonWaitingForAPIServer = "WaitingForAPIServer"
	// ControlPlaneReasonLoadingConfiguration is the reason of DataEncrypted while a replica has not loaded a
	// configuration that serves plain data, or has loaded one that does, or none.
	ControlPlaneReasonLoadingConfiguration = "LoadingConfiguration"
	// ControlPlaneReasonPlainDataLeft is the reason of DataEncrypted while the check after the last rewrite found a
	// plain value.
	ControlPlaneReasonPlainDataLeft = "PlainDataLeft"
	// ControlPlaneReasonRewritingPlainData is the reason of DataEncrypted while the operator checks or rewrites plain
	// values.
	ControlPlaneReasonRewritingPlainData = "RewritingPlainData"
	// ControlPlaneReasonRotatingKey is the reason of DataEncrypted, True, while a replica has not loaded the
	// configuration of a rotation.
	ControlPlaneReasonRotatingKey = "RotatingKey"
	// ControlPlaneReasonWaitingForBackup is the reason of DataEncrypted, True, while the key of a rotation waits for a
	// backup (CP-248).
	ControlPlaneReasonWaitingForBackup = "WaitingForBackup"
	// ControlPlaneReasonOldKeysLeft is the reason of DataEncrypted, True, while the check after the last rewrite found
	// a value that was not written with the write key.
	ControlPlaneReasonOldKeysLeft = "OldKeysLeft"
	// ControlPlaneReasonRewritingOldKeys is the reason of DataEncrypted, True, while the operator checks or rewrites
	// values that were written with an earlier key.
	ControlPlaneReasonRewritingOldKeys = "RewritingOldKeys"
	// ControlPlaneReasonEncrypted is the reason of DataEncrypted, True, once every value is written with the write key.
	ControlPlaneReasonEncrypted = "Encrypted"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !oldSelf.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || (has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || (self.spec.version.split('.')[0] == oldSelf.spec.version.split('.')[0] && int(self.spec.version.split('.')[1]) == int(oldSelf.spec.version.split('.')[1]))",message="changes the major or the minor version, but the operator has not reported the version of the control plane in status.version yet",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !(has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || (self.spec.version.split('.')[0] == self.status.version.split('.')[0] && int(self.spec.version.split('.')[1]) >= int(self.status.version.split('.')[1]))",messageExpression="'lowers the minor version: the control plane is at ' + self.status.version",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !(has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || self.spec.version.split('.')[0] != self.status.version.split('.')[0] || int(self.spec.version.split('.')[1]) <= int(self.status.version.split('.')[1]) + 1",messageExpression="'skips a minor version: the control plane is at ' + self.status.version",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 53",message="the name of a ControlPlane must be at most 53 characters long"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="the name of a ControlPlane must consist of lower-case letters, digits, and hyphens only, begin with a letter, and end with a letter or a digit"
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
//+kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.spec.replicas`
//+kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
//+kubebuilder:printcolumn:name="Available",type=string,JSONPath=`.status.conditions[?(@.type=="Available")].status`
//+kubebuilder:printcolumn:name="Initialized",type=boolean,JSONPath=`.status.initialization.controlPlaneInitialized`
//+kubebuilder:printcolumn:name="Encrypted",type=string,JSONPath=`.status.conditions[?(@.type=="DataEncrypted")].status`

// ControlPlane is the control plane of a Kubernetes cluster, the workload cluster. Its API server, controller manager,
// and scheduler run as Pods in this cluster, and store their data in the etcd cluster of an Etcd object. Where NAME
// is its name, the Secret NAME-kubeconfig holds a kubeconfig of an administrator of the workload cluster. NodePool
// objects add nodes to it.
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
