/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClusterSpec is the cluster that you want: the settings of its etcd cluster, of its control plane, and of its node
// pools, from which the operator creates an Etcd, a ControlPlane, and one NodePool object per pool.
type ClusterSpec struct {
	// Version is the Kubernetes version of the cluster, in the form vMAJOR.MINOR.PATCH, such as v1.37.0. It becomes
	// spec.version of the ControlPlane object. A change is judged against status.version, the version that the control
	// plane is at, as a change of spec.version of a ControlPlane object is: it may change the patch version, in either
	// direction, or go to any version of the next minor version, and it may not lower the minor version, change the
	// major version, or skip a minor version. While status.version is not set, only the patch version can change. To
	// upgrade the cluster, change this field and the bootImage of every node pool to a node image of the new version in
	// one update: the control plane is upgraded first, and the nodes of the new image join once it is at the new
	// version.
	//+kubebuilder:validation:Pattern=`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	Version string `json:"version"`

	// Network holds the ranges of addresses and the network plugin of the workload cluster. None of them can be
	// changed.
	Network ClusterNetworkSpec `json:"network"`

	// Etcd holds the settings of the etcd cluster, which become the spec of the Etcd object of the cluster.
	Etcd ClusterEtcdSpec `json:"etcd"`

	// ControlPlane holds the settings of the control plane, which become part of the spec of the ControlPlane object of
	// the cluster.
	//+kubebuilder:default={}
	//+optional
	ControlPlane ClusterControlPlaneSpec `json:"controlPlane,omitempty"`

	// NodePools holds the settings of the node pools, one entry per pool. The NodePool object of an entry is named
	// CLUSTER-POOL, where CLUSTER is the name of the Cluster object and POOL the name of the entry, and that name has
	// at most 40 characters. A new entry creates its pool. A removed entry deletes its pool, and its nodes are drained
	// and removed. A renamed entry is a removed entry and a new one.
	//+listType=map
	//+listMapKey=name
	//+kubebuilder:validation:MaxItems=32
	//+optional
	NodePools []ClusterNodePoolSpec `json:"nodePools,omitempty"`
}

// ClusterNetworkSpec holds the ranges of addresses and the network plugin of the workload cluster of a Cluster
// object.
//
// +kubebuilder:validation:XValidation:rule="!has(self.podCIDR) || !has(self.serviceCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip()))",message="spec.network.podCIDR overlaps spec.network.serviceCIDR",fieldPath=".podCIDR"
type ClusterNetworkSpec struct {
	// ServiceCIDR is the IPv4 network, with a prefix length from 12 to 28, from which the Services of the workload
	// cluster get their addresses. It cannot be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self)",message="spec.network.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.serviceCIDR cannot be changed"
	ServiceCIDR string `json:"serviceCIDR"`

	// PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
	// their ranges of Pod addresses, a /24 each. It must not overlap ServiceCIDR, and it cannot be changed.
	//+kubebuilder:validation:MaxLength=18
	//+kubebuilder:validation:XValidation:rule="isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 8 && cidr(self).prefixLength() <= 22 && cidr(self).masked() == cidr(self)",message="spec.network.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix"
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.podCIDR cannot be changed"
	PodCIDR string `json:"podCIDR"`

	// Plugin says which network plugin the workload cluster gets: Cilium, which the operator installs, or None, for a
	// plugin that you install yourself. It has no default, and it cannot be changed.
	//+kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.plugin cannot be changed"
	Plugin NetworkPlugin `json:"plugin"`
}

// ClusterEtcdSpec holds the settings of the etcd cluster of a Cluster object, which become the spec of its Etcd
// object.
type ClusterEtcdSpec struct {
	// Version is the version of etcd, in the form MAJOR.MINOR.PATCH. It is one of the versions that an Etcd object
	// accepts, and has no default. A change replaces every member of the etcd cluster, one at a time, as for an Etcd
	// object, and is judged against status.etcdVersion as a change of spec.version of an Etcd object is judged against
	// its status.version: it may go to another patch version of the minor version that the etcd cluster is at, or to
	// the next minor version once the etcd cluster is at least at 3.5.32 before 3.6, or at 3.6.11 before 3.7. A change
	// to another minor version is rejected while status.etcdVersion is not set.
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+kubebuilder:validation:Enum="3.5.0";"3.5.1";"3.5.2";"3.5.3";"3.5.4";"3.5.5";"3.5.6";"3.5.7";"3.5.8";"3.5.9";"3.5.10";"3.5.11";"3.5.12";"3.5.13";"3.5.14";"3.5.15";"3.5.16";"3.5.17";"3.5.18";"3.5.19";"3.5.20";"3.5.21";"3.5.22";"3.5.23";"3.5.24";"3.5.25";"3.5.26";"3.5.27";"3.5.28";"3.5.29";"3.5.30";"3.5.31";"3.5.32";"3.5.33";"3.5.34";"3.5.35";"3.5.36";"3.5.37";"3.6.0";"3.6.1";"3.6.2";"3.6.3";"3.6.4";"3.6.5";"3.6.6";"3.6.7";"3.6.8";"3.6.9";"3.6.10";"3.6.11";"3.6.12";"3.6.13";"3.6.14";"3.6.15";"3.6.16";"3.6.17";"3.6.18";"3.7.0";"3.7.1";"3.7.2";"3.7.3";"3.7.4";"3.7.5"
	Version string `json:"version"`

	// Replicas is the number of members of the etcd cluster. A change adds or removes members one at a time.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// BootImage is the disk image that the virtual machines of the members boot from. A change replaces every member,
	// one at a time.
	BootImage BootImage `json:"bootImage"`

	// DataDisk gives each member a disk of its own for its data, which outlives its virtual machine. Without it, the
	// data of a member is lost with its virtual machine. Setting it, removing it, or changing it replaces every member,
	// one at a time.
	//+optional
	DataDisk *DataDisk `json:"dataDisk,omitempty"`

	// VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory. It
	// is spec.virtualMachine of the Etcd object. Without it, a member has one virtual CPU and 2Gi of memory, which is
	// also the smallest size. A change of the size replaces every member, one at a time.
	//+optional
	VirtualMachine *VirtualMachine `json:"virtualMachine,omitempty"`

	// LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
	// kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
	// it, no user of a member has a password. A change of this field replaces every member, one at a time.
	//+optional
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`
}

// ClusterControlPlaneSpec holds the settings of the control plane of a Cluster object, which become part of the spec
// of its ControlPlane object.
type ClusterControlPlaneSpec struct {
	// Replicas is the number of replicas of each component of the control plane: the API server, the controller
	// manager, and the scheduler.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=1
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// Encryption holds the settings of the encryption of the data of the cluster in etcd, which become
	// spec.encryption of the ControlPlane object: how often the encryption key is rotated, and a time before which
	// every key is rotated at once. The data is encrypted with or without this field. The operator encrypts the data
	// of a cluster that it creates, with one key that it does not rotate yet, so this field has no effect until it
	// does. The data of a cluster that an earlier release of the operator created is not encrypted yet.
	//+optional
	Encryption *ControlPlaneEncryption `json:"encryption,omitempty"`
}

// ClusterNodePoolSpec holds the settings of one node pool of a Cluster object, which become the spec of its NodePool
// object.
type ClusterNodePoolSpec struct {
	// Name is the name of the pool. The NodePool object of the pool is named CLUSTER-NAME, where CLUSTER is the name
	// of the Cluster object, and the names of its nodes begin with it.
	//+kubebuilder:validation:MinLength=1
	//+kubebuilder:validation:MaxLength=38
	//+kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// Replicas is the number of nodes of the pool. Zero removes every node and keeps the pool.
	//+kubebuilder:default=1
	//+kubebuilder:validation:Minimum=0
	//+optional
	Replicas *int32 `json:"replicas,omitempty"`

	// BootImage is the disk image that the virtual machines of the nodes boot from. A change replaces the nodes of the
	// pool one at a time: a new node is ready before an old one is drained and removed.
	BootImage BootImage `json:"bootImage"`
}

// ClusterStatus is the state of the cluster as the operator last saw it. The operator writes it.
type ClusterStatus struct {
	// ControlPlaneEndpoint is the endpoint of the API server, as the ControlPlane object of the cluster has it. It is
	// absent until the ControlPlane object has its endpoint.
	//+optional
	ControlPlaneEndpoint *APIEndpoint `json:"controlPlaneEndpoint,omitempty"`

	// Version is the version that the control plane is at, as status.version of the ControlPlane object of the
	// cluster has it: the last version that every replica of the control plane ran. It is absent until the control
	// plane has reported one. A change of spec.version is judged against it.
	//+optional
	Version *string `json:"version,omitempty"`

	// EtcdVersion is the version that the etcd cluster is at, as status.version of the Etcd object of the cluster has
	// it: the lowest version that a member runs. It is absent while the Etcd object does not exist, is not owned by
	// the Cluster object, or does not have the field. A change of spec.etcd.version is judged against it.
	//+kubebuilder:validation:MaxLength=32
	//+kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	//+optional
	EtcdVersion *string `json:"etcdVersion,omitempty"`

	// Initialization records what has happened to the cluster at least once. Its fields are never cleared.
	//+optional
	Initialization *ClusterInitializationStatus `json:"initialization,omitempty"`

	// CertificatesExpirationTime is the end of the validity of the certificate of the etcd layer that expires first,
	// unless the operator replaces it: the earlier of status.certificatesExpirationTime of the Etcd object and
	// status.etcdClientCertificateExpirationTime of the ControlPlane object. It is absent while neither child has its
	// field. It does not change because time passes, and stays, in the past, after the certificate has expired.
	//+optional
	CertificatesExpirationTime *metav1.Time `json:"certificatesExpirationTime,omitempty"`

	// Conditions are the conditions of the cluster. Look at Ready first: its reason names the part that is not ready.
	// Available is True, with the reason ControlPlaneAvailable, while the API server of the cluster answers. Otherwise
	// it is False with the reason Deleting, EtcdLost, ControlPlaneLost, or ControlPlaneNotAvailable. Ready is True,
	// with the reason ClusterReady, while the cluster is as the Cluster object describes it and can run workloads.
	// Otherwise it is False with the reason Deleting, EtcdLost, ControlPlaneLost, EtcdNotReady,
	// ControlPlaneNotAvailable, AddonsNotReady, TunnelNotReady, NodePoolNotReady, NodePoolBeingRemoved, or NoNodes, and
	// its message names the object whose conditions say more. Ready is also False with the reason ChildWriteRejected
	// while the API server rejects a write of a child, and its message holds the answer of the API server. EtcdLost and
	// ControlPlaneLost mean that the Etcd or the ControlPlane object was deleted directly; the operator does not create
	// it again. NameConflict exists once an object with the name of a child was found and not owned by the Cluster
	// object: True with the reason ObjectNotOwned and the object in its message while it is there, then False with the
	// reason NoConflict. EtcdVersionUpToDate is True, with the reason UpToDate, when the etcd cluster runs
	// spec.etcd.version; an update of the version of etcd is complete when it is True for the generation of the
	// change. Otherwise it is False with the reason Deleting, EtcdLost, VersionNotApplied, NotReported,
	// ClusterVersionHigher, MembersOfAnotherVersion, or ClusterVersionNotReported; the last three are the reason of
	// the condition VersionUpToDate of the Etcd object. Available and Ready do not depend on it.
	// CertificatesUpToDate is True, with the reason UpToDate, while no certificate that the operator replaces is
	// overdue, as the conditions of the Etcd and the ControlPlane object say. It is False with the reason
	// EtcdCertificatesOverdue or ControlPlaneCertificateOverdue, whose message names the child to read, while a
	// replacement keeps failing, some four months before the certificate expires; Ready does not change because of it.
	// It is also False with the reason Deleting, EtcdLost, ControlPlaneLost, or NotReported while it cannot say.
	// EtcdMembersHealthy is True, with the reason MembersHealthy, while the etcd cluster has the members that
	// spec.etcd.replicas asks for, all of them ready, listed, and answering. It is False with the reason of the
	// condition MembersHealthy of the Etcd object, such as MemberMissing or MemberNotAnswering, while that condition is
	// False, which is also so for some minutes while a member is added, replaced, or removed; with TooFewMembers while
	// fewer members are ready than spec.etcd.replicas; and with Deleting, EtcdLost, or NotReported while it cannot say.
	// Available and Ready do not depend on it. EtcdDatabaseSizeWithinLimit is True, with the reason WithinLimit, while
	// the condition DatabaseSizeWithinLimit of the Etcd object is True. It is False with the reason NearLimit or
	// QuotaExceeded of that condition while the database of a member comes near what the member can serve, or the
	// space alarm of etcd is raised; spec.etcd.virtualMachine.memory gives the members more memory. It is also False
	// with Deleting, EtcdLost, or NotReported while it cannot say. Available and Ready do not depend on it.
	// KubernetesVersionUpToDate is True, with the reason UpToDate, when the
	// control plane runs spec.version; the control plane of the cluster has been upgraded when it is True for the
	// generation of the change, and the upgrade of the cluster is complete when Ready is True for it too. Otherwise it
	// is False with the reason Deleting, ControlPlaneLost, VersionNotApplied, NotReported, NotProgressing,
	// UpdatingAPIServer, UpdatingControllerManagerAndScheduler, or UpdatingWorkloadCluster; the last four are the
	// reason of the condition VersionUpToDate of the ControlPlane object. It says nothing about the nodes, and
	// Available and Ready do not depend on it.
	// DataEncrypted says what the condition DataEncrypted of the ControlPlane object says, with its status and its
	// reason, while that condition is current; otherwise it is False with the reason Deleting, ControlPlaneLost, or
	// NotReported. Available and Ready do not depend on it.
	//+listType=map
	//+listMapKey=type
	//+optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ClusterInitializationStatus records what has happened to a cluster at least once. A field of it, once set, is
// never cleared.
type ClusterInitializationStatus struct {
	// EtcdCreated is true once the Etcd object of the cluster has existed. It is absent before then.
	//+optional
	EtcdCreated *bool `json:"etcdCreated,omitempty"`

	// ControlPlaneCreated is true once the ControlPlane object of the cluster has existed. It is absent before then.
	//+optional
	ControlPlaneCreated *bool `json:"controlPlaneCreated,omitempty"`
}

// The types of the conditions of a cluster (CLUSTER-071, CLUSTER-072, CLUSTER-102).
const (
	// ClusterConditionTypeAvailable is True while the API server of the cluster answers.
	ClusterConditionTypeAvailable = "Available"
	// ClusterConditionTypeReady is True while the cluster is as the Cluster object describes it and can run
	// workloads.
	ClusterConditionTypeReady = "Ready"
	// ClusterConditionTypeNameConflict is True while an object with an expected name exists and is not owned by the
	// Cluster object.
	ClusterConditionTypeNameConflict = "NameConflict"
	// ClusterConditionTypeEtcdVersionUpToDate is True when the etcd cluster runs spec.etcd.version (CLUSTER-157).
	ClusterConditionTypeEtcdVersionUpToDate = "EtcdVersionUpToDate"
	// ClusterConditionTypeKubernetesVersionUpToDate is True when the control plane runs spec.version (CLUSTER-176).
	ClusterConditionTypeKubernetesVersionUpToDate = "KubernetesVersionUpToDate"
)

// The reasons of the conditions of a cluster (CLUSTER-071, CLUSTER-072, CLUSTER-102).
const (
	// ClusterReasonDeleting is the reason of Available and Ready while the Cluster object is being deleted.
	ClusterReasonDeleting = "Deleting"
	// ClusterReasonEtcdLost is the reason of Available and Ready while the Etcd object is lost.
	ClusterReasonEtcdLost = "EtcdLost"
	// ClusterReasonControlPlaneLost is the reason of Available and Ready while the ControlPlane object is lost.
	ClusterReasonControlPlaneLost = "ControlPlaneLost"
	// ClusterReasonChildWriteRejected is the reason of Ready while the API server rejects a write of a child.
	ClusterReasonChildWriteRejected = "ChildWriteRejected"
	// ClusterReasonControlPlaneAvailable is the reason of Available when it is True.
	ClusterReasonControlPlaneAvailable = "ControlPlaneAvailable"
	// ClusterReasonControlPlaneNotAvailable is the reason of Available and Ready while the condition Available of the
	// ControlPlane object is not true.
	ClusterReasonControlPlaneNotAvailable = "ControlPlaneNotAvailable"
	// ClusterReasonEtcdNotReady is the reason of Ready while the condition Ready of the Etcd object is not true and
	// current.
	ClusterReasonEtcdNotReady = "EtcdNotReady"
	// ClusterReasonAddonsNotReady is the reason of Ready while the condition AddonsReady of the ControlPlane object is
	// not true and current.
	ClusterReasonAddonsNotReady = "AddonsNotReady"
	// ClusterReasonTunnelNotReady is the reason of Ready while the condition TunnelReady of the ControlPlane object is
	// not true and current.
	ClusterReasonTunnelNotReady = "TunnelNotReady"
	// ClusterReasonNodePoolNotReady is the reason of Ready while a declared node pool is missing or not ready.
	ClusterReasonNodePoolNotReady = "NodePoolNotReady"
	// ClusterReasonNodePoolBeingRemoved is the reason of Ready while a node pool that is no longer declared exists.
	ClusterReasonNodePoolBeingRemoved = "NodePoolBeingRemoved"
	// ClusterReasonNoNodes is the reason of Ready while the workload cluster has no node.
	ClusterReasonNoNodes = "NoNodes"
	// ClusterReasonClusterReady is the reason of Ready when it is True.
	ClusterReasonClusterReady = "ClusterReady"
	// ClusterReasonObjectNotOwned is the reason of NameConflict when it is True.
	ClusterReasonObjectNotOwned = "ObjectNotOwned"
	// ClusterReasonNoConflict is the reason of NameConflict when it is False.
	ClusterReasonNoConflict = "NoConflict"
	// ClusterReasonVersionNotApplied is the reason of EtcdVersionUpToDate while the spec.version of the Etcd object is
	// not spec.etcd.version (CLUSTER-157), and of KubernetesVersionUpToDate while the spec.version of the ControlPlane
	// object is not spec.version (CLUSTER-176).
	ClusterReasonVersionNotApplied = "VersionNotApplied"
	// ClusterReasonNotReported is the reason of EtcdVersionUpToDate while the Etcd object does not exist yet, is not
	// owned, or has not reported on its latest spec (CLUSTER-157), and of KubernetesVersionUpToDate while the same is
	// so of the ControlPlane object (CLUSTER-176).
	ClusterReasonNotReported = "NotReported"
	// ClusterReasonUpToDate is the reason of EtcdVersionUpToDate and of KubernetesVersionUpToDate when they are True
	// (CLUSTER-157, CLUSTER-176).
	ClusterReasonUpToDate = "UpToDate"
)

// The condition CertificatesUpToDate of a cluster and its reasons (CLUSTER-142). It shares the reasons Deleting,
// EtcdLost, and ControlPlaneLost with Available and Ready.
const (
	// ClusterConditionTypeCertificatesUpToDate is True while no certificate that the operator replaces is overdue.
	ClusterConditionTypeCertificatesUpToDate = "CertificatesUpToDate"
	// ClusterReasonEtcdCertificatesOverdue is the reason of CertificatesUpToDate while the condition
	// CertificatesUpToDate of the Etcd object is False.
	ClusterReasonEtcdCertificatesOverdue = "EtcdCertificatesOverdue"
	// ClusterReasonControlPlaneCertificateOverdue is the reason of CertificatesUpToDate while the condition
	// EtcdClientCertificateUpToDate of the ControlPlane object is False.
	ClusterReasonControlPlaneCertificateOverdue = "ControlPlaneCertificateOverdue"
	// ClusterReasonCertificatesNotReported is the reason of CertificatesUpToDate while the Etcd or the ControlPlane
	// object does not exist yet, is not owned, or does not have its condition.
	ClusterReasonCertificatesNotReported = "NotReported"
	// ClusterReasonCertificatesUpToDate is the reason of CertificatesUpToDate when it is True.
	ClusterReasonCertificatesUpToDate = "UpToDate"
)

// The condition DataEncrypted of a cluster (CLUSTER-141). While the condition DataEncrypted of the ControlPlane object
// is current, it has its status and its reason; otherwise it is False with the reason Deleting, ControlPlaneLost, or
// NotReported, which it shares with the other conditions.
const (
	// ClusterConditionTypeDataEncrypted says what the condition DataEncrypted of the ControlPlane object says.
	ClusterConditionTypeDataEncrypted = "DataEncrypted"
)

// The condition EtcdMembersHealthy of a cluster and the reason of its own (CLUSTER-163). It shares the reasons
// Deleting, EtcdLost, and NotReported with the other conditions, and copies the other reasons from the condition
// MembersHealthy of the Etcd object.
const (
	// ClusterConditionTypeEtcdMembersHealthy is True while the etcd cluster has the members that spec.etcd.replicas
	// asks for, and each of them answers.
	ClusterConditionTypeEtcdMembersHealthy = "EtcdMembersHealthy"
	// ClusterReasonTooFewMembers is the reason of EtcdMembersHealthy while status.readyReplicas of the Etcd object is
	// less than spec.etcd.replicas.
	ClusterReasonTooFewMembers = "TooFewMembers"
)

// The condition EtcdDatabaseSizeWithinLimit of a cluster (CLUSTER-161). It shares the reasons Deleting, EtcdLost, and
// NotReported with the other conditions, and copies the reasons NearLimit, QuotaExceeded, and WithinLimit from the
// condition DatabaseSizeWithinLimit of the Etcd object.
const (
	// ClusterConditionTypeEtcdDatabaseSizeWithinLimit is True while the database of the etcd cluster is below the
	// size at which the operator warns.
	ClusterConditionTypeEtcdDatabaseSizeWithinLimit = "EtcdDatabaseSizeWithinLimit"
)

// The reasons of the events of a cluster (CLUSTER-063, CLUSTER-102, CLUSTER-132).
const (
	// ClusterEventReasonEtcdLost is the reason of the event that is recorded when the Etcd object becomes lost.
	ClusterEventReasonEtcdLost = "EtcdLost"
	// ClusterEventReasonControlPlaneLost is the reason of the event that is recorded when the ControlPlane object
	// becomes lost.
	ClusterEventReasonControlPlaneLost = "ControlPlaneLost"
	// ClusterEventReasonNameConflict is the reason of the event that is recorded when an object with an expected name
	// is found that the Cluster object does not own.
	ClusterEventReasonNameConflict = "NameConflict"
	// ClusterEventReasonChildWriteRejected is the reason of the event that is recorded when a write of a child comes
	// to be rejected by the API server.
	ClusterEventReasonChildWriteRejected = "ChildWriteRejected"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:ac:generate=true
//+kubebuilder:validation:XValidation:rule="has(self.spec)",message="spec.version, spec.network, and spec.etcd must be set"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !oldSelf.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || (has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || (self.spec.version.split('.')[0] == oldSelf.spec.version.split('.')[0] && int(self.spec.version.split('.')[1]) == int(oldSelf.spec.version.split('.')[1]))",message="changes the major or the minor version, but the operator has not reported the version of the control plane in status.version yet",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !(has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || (self.spec.version.split('.')[0] == self.status.version.split('.')[0] && int(self.spec.version.split('.')[1]) >= int(self.status.version.split('.')[1]))",messageExpression="'lowers the minor version: the control plane is at ' + self.status.version",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.version == oldSelf.spec.version || !self.spec.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$') || !(has(self.status) && has(self.status.version) && self.status.version.matches('^v[0-9]+[.][0-9]+[.][0-9]+$')) || self.spec.version.split('.')[0] != self.status.version.split('.')[0] || int(self.spec.version.split('.')[1]) <= int(self.status.version.split('.')[1]) + 1",messageExpression="'skips a minor version: the control plane is at ' + self.status.version",fieldPath=".spec.version"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 53",message="the name of a Cluster must be at most 53 characters long"
//+kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="the name of a Cluster must consist of lower-case letters, digits, and hyphens only, begin with a letter, and end with a letter or a digit"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(self.spec.nodePools) || self.spec.nodePools.all(p, self.metadata.name.size() + p.name.size() < 40)",messageExpression="'the name of the NodePool object of the node pool %s, <cluster>-<pool>, would be longer than 40 characters'.format([self.spec.nodePools.filter(p, self.metadata.name.size() + p.name.size() >= 40)[0].name])",fieldPath=".spec.nodePools"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.etcd.version == oldSelf.spec.etcd.version || (has(self.status) && has(self.status.etcdVersion)) || (int(self.spec.etcd.version.split('.')[0]) == int(oldSelf.spec.etcd.version.split('.')[0]) && int(self.spec.etcd.version.split('.')[1]) == int(oldSelf.spec.etcd.version.split('.')[1]))",message="changes the minor version before the operator has reported the version of the etcd cluster in status.etcdVersion",fieldPath=".spec.etcd.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.etcd.version == oldSelf.spec.etcd.version || !has(self.status) || !has(self.status.etcdVersion) || (int(self.spec.etcd.version.split('.')[0]) == int(self.status.etcdVersion.split('.')[0]) && int(self.spec.etcd.version.split('.')[1]) >= int(self.status.etcdVersion.split('.')[1]))",messageExpression="'lowers the minor version: the etcd cluster is at ' + self.status.etcdVersion",fieldPath=".spec.etcd.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.etcd.version == oldSelf.spec.etcd.version || !has(self.status) || !has(self.status.etcdVersion) || int(self.spec.etcd.version.split('.')[0]) != int(self.status.etcdVersion.split('.')[0]) || int(self.spec.etcd.version.split('.')[1]) <= int(self.status.etcdVersion.split('.')[1]) + 1",messageExpression="'skips a minor version: the etcd cluster is at ' + self.status.etcdVersion",fieldPath=".spec.etcd.version"
//+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(oldSelf.spec) || self.spec.etcd.version == oldSelf.spec.etcd.version || !has(self.status) || !has(self.status.etcdVersion) || int(self.spec.etcd.version.split('.')[0]) != int(self.status.etcdVersion.split('.')[0]) || int(self.spec.etcd.version.split('.')[1]) != int(self.status.etcdVersion.split('.')[1]) + 1 || !(int(self.status.etcdVersion.split('.')[1]) in {5: 32, 6: 11}) || int(self.status.etcdVersion.split('.')[2]) >= {5: 32, 6: 11}[int(self.status.etcdVersion.split('.')[1])]",messageExpression="'needs a later patch version first: the etcd cluster is at ' + self.status.etcdVersion + '; an update to 3.6 needs 3.5.32 or later, and an update to 3.7 needs 3.6.11 or later'",fieldPath=".spec.etcd.version"
//+kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
//+kubebuilder:printcolumn:name="Available",type=string,JSONPath=`.status.conditions[?(@.type=="Available")].status`
//+kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Cluster is a whole Kubernetes cluster: its etcd cluster, its control plane, and its node pools. Where CLUSTER is
// its name, the operator creates from it the Etcd object CLUSTER, the ControlPlane object CLUSTER, and the NodePool
// object CLUSTER-POOL for each pool POOL, and puts back what it sets on them when they are changed directly. The
// Secret CLUSTER-kubeconfig holds a kubeconfig of an administrator of the cluster.
type Cluster struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ClusterSpec   `json:"spec,omitempty"`
	Status ClusterStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// ClusterList contains a list of Cluster
type ClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Cluster `json:"items"`
}

func init() {
	register(&Cluster{}, &ClusterList{})
}
