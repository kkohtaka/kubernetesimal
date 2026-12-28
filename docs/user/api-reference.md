# API Reference

This page is generated from the CustomResourceDefinitions of the operator with `make api-reference`. Do not edit it
by hand.

It describes the kinds of the `main` branch. **The latest release, v0.1.0, contains the kind `Etcd` only,** and its
`Etcd` has no `spec.bootImage` and no `spec.dataDisk`, and requires `spec.imagePersistentVolumeClaimRef`: see
[v0.1.0 and boot images](installation.md#v010-and-boot-images).

You create `Etcd`, `ControlPlane`, and `NodePool` objects. The operator creates the other kinds itself; they are listed
so that you can read what it writes. [Concepts](concepts.md) says how the kinds fit together.

The tables show the rules that the API server checks on each field. Rules on an object as a whole, such as the length
of the name of a `ControlPlane` or a `NodePool`, are not shown: the specifications of
[control planes](../specs/controlplane/spec.md) and [node pools](../specs/nodepool/spec.md) list them.

Packages:

- [kubernetesimal.kkohtaka.org/v1alpha1](#kubernetesimalkkohtakaorgv1alpha1)

# kubernetesimal.kkohtaka.org/v1alpha1

Resource Types:

- [Cluster](#cluster)

- [ControlPlane](#controlplane)

- [EtcdNodeDeployment](#etcdnodedeployment)

- [EtcdNode](#etcdnode)

- [EtcdNodeSet](#etcdnodeset)

- [Etcd](#etcd)

- [NodePool](#nodepool)

- [WorkerNodeDeployment](#workernodedeployment)

- [WorkerNode](#workernode)

- [WorkerNodeSet](#workernodeset)




## Cluster
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






Cluster is the Schema for the clusters API. It describes a whole Kubernetes cluster: its etcd cluster, its control
plane, and its node pools.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>Cluster</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspec">spec</a></b></td>
        <td>object</td>
        <td>
          ClusterSpec defines the desired state of Cluster: the settings of its etcd cluster, of its control plane, and of
its node pools, from which the operator creates an Etcd, a ControlPlane, and one NodePool object per pool.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatus">status</a></b></td>
        <td>object</td>
        <td>
          ClusterStatus defines the observed state of Cluster<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec
<sup><sup>[↩ Parent](#cluster)</sup></sup>



ClusterSpec defines the desired state of Cluster: the settings of its etcd cluster, of its control plane, and of
its node pools, from which the operator creates an Etcd, a ControlPlane, and one NodePool object per pool.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterspecetcd">etcd</a></b></td>
        <td>object</td>
        <td>
          Etcd holds the settings of the etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspecnetwork">network</a></b></td>
        <td>object</td>
        <td>
          Network holds the ranges of addresses of the workload cluster.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.podCIDR) || !has(self.serviceCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip())): spec.network.podCIDR overlaps spec.network.serviceCIDR</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the Kubernetes version of the cluster, in the form vMAJOR.MINOR.PATCH. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.version cannot be changed</li>
            <i>Pattern</i>: <code>^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspeccontrolplane">controlPlane</a></b></td>
        <td>object</td>
        <td>
          ControlPlane holds the settings of the control plane.<br/>
          <br/>
            <i>Default</i>: {}<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecnodepoolsindex">nodePools</a></b></td>
        <td>[]object</td>
        <td>
          NodePools holds the settings of the node pools, one entry per pool. The NodePool object of an entry is named
<cluster>-<name>, which has at most 40 characters.<br/>
          <br/>
            <i>MaxItems</i>: 32<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



Etcd holds the settings of the etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterspecetcdbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machines of the members boot from.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>enum</td>
        <td>
          Version is the version of etcd, in the form MAJOR.MINOR.PATCH. It is one of the versions that an Etcd object
accepts, and has no default. It can be changed.<br/>
          <br/>
            <i>Enum</i>: 3.5.0, 3.5.1, 3.5.2, 3.5.3, 3.5.4, 3.5.5, 3.5.6, 3.5.7, 3.5.8, 3.5.9, 3.5.10, 3.5.11, 3.5.12, 3.5.13, 3.5.14, 3.5.15, 3.5.16, 3.5.17, 3.5.18, 3.5.19, 3.5.20, 3.5.21, 3.5.22, 3.5.23, 3.5.24, 3.5.25, 3.5.26, 3.5.27, 3.5.28, 3.5.29, 3.5.30, 3.5.31, 3.5.32, 3.5.33, 3.5.34, 3.5.35, 3.5.36, 3.5.37, 3.6.0, 3.6.1, 3.6.2, 3.6.3, 3.6.4, 3.6.5, 3.6.6, 3.6.7, 3.6.8, 3.6.9, 3.6.10, 3.6.11, 3.6.12, 3.6.13, 3.6.14, 3.6.15, 3.6.16, 3.6.17, 3.6.18, 3.7.0, 3.7.1, 3.7.2, 3.7.3, 3.7.4, 3.7.5<br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcddatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk asks for a disk of its own for the data of each member. Every change of it replaces the members.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcdloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects a key of a Secret in the namespace that holds a login password of the
virtual machines of the members.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of members of the etcd cluster.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.bootImage
<sup><sup>[↩ Parent](#clusterspecetcd)</sup></sup>



BootImage is the disk image that the virtual machines of the members boot from.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterspecetcdbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcdbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.bootImage.containerDisk
<sup><sup>[↩ Parent](#clusterspecetcdbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#clusterspecetcdbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.dataDisk
<sup><sup>[↩ Parent](#clusterspecetcd)</sup></sup>



DataDisk asks for a disk of its own for the data of each member. Every change of it replaces the members.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>size</b></td>
        <td>int or string</td>
        <td>
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.<br/>
          <br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>storageClassName</b></td>
        <td>string</td>
        <td>
          StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class of the cluster
when unset.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 253<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#clusterspecetcd)</sup></sup>



LoginPasswordSecretKeySelector selects a key of a Secret in the namespace that holds a login password of the
virtual machines of the members.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.network
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



Network holds the ranges of addresses of the workload cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>podCIDR</b></td>
        <td>string</td>
        <td>
          PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
their ranges of Pod addresses, a /24 each. It must not overlap ServiceCIDR, and it cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 8 && cidr(self).prefixLength() <= 22 && cidr(self).masked() == cidr(self): spec.network.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix</li><li>self == oldSelf: spec.network.podCIDR cannot be changed</li>
            <i>MaxLength</i>: 18<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>serviceCIDR</b></td>
        <td>string</td>
        <td>
          ServiceCIDR is the IPv4 network, with a prefix length from 12 to 28, from which the Services of the workload
cluster get their addresses. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self): spec.network.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix</li><li>self == oldSelf: spec.network.serviceCIDR cannot be changed</li>
            <i>MaxLength</i>: 18<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.spec.controlPlane
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



ControlPlane holds the settings of the control plane.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of replicas of each component of the control plane.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.nodePools[index]
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



ClusterNodePoolSpec holds the settings of one node pool of a Cluster object, which become the spec of its NodePool
object.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterspecnodepoolsindexbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machines of the nodes boot from. A change replaces the nodes.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the pool. The NodePool object of the pool is named <cluster>-<name>.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]([-a-z0-9]*[a-z0-9])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 38<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of nodes of the pool.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.nodePools[index].bootImage
<sup><sup>[↩ Parent](#clusterspecnodepoolsindex)</sup></sup>



BootImage is the disk image that the virtual machines of the nodes boot from. A change replaces the nodes.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterspecnodepoolsindexbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecnodepoolsindexbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.nodePools[index].bootImage.containerDisk
<sup><sup>[↩ Parent](#clusterspecnodepoolsindexbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.spec.nodePools[index].bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#clusterspecnodepoolsindexbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.status
<sup><sup>[↩ Parent](#cluster)</sup></sup>



ClusterStatus defines the observed state of Cluster

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#clusterstatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatuscontrolplaneendpoint">controlPlaneEndpoint</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneEndpoint is the endpoint of the API server, as the ControlPlane object of the cluster has it. It is
absent until the ControlPlane object has its endpoint.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the cluster at least once.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version that the API server of the cluster last reported. It is absent until the API server has
answered.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.status.conditions[index]
<sup><sup>[↩ Parent](#clusterstatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.status.controlPlaneEndpoint
<sup><sup>[↩ Parent](#clusterstatus)</sup></sup>



ControlPlaneEndpoint is the endpoint of the API server, as the ControlPlane object of the cluster has it. It is
absent until the ControlPlane object has its endpoint.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>host</b></td>
        <td>string</td>
        <td>
          Host is the name or the address of the API server.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>port</b></td>
        <td>integer</td>
        <td>
          Port is the port of the API server.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 1<br/>
            <i>Maximum</i>: 65535<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Cluster.status.initialization
<sup><sup>[↩ Parent](#clusterstatus)</sup></sup>



Initialization records what has happened to the cluster at least once.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>controlPlaneCreated</b></td>
        <td>boolean</td>
        <td>
          ControlPlaneCreated is true once the ControlPlane object of the cluster has existed. It is absent before then.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>etcdCreated</b></td>
        <td>boolean</td>
        <td>
          EtcdCreated is true once the Etcd object of the cluster has existed. It is absent before then.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## ControlPlane
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






ControlPlane is the Schema for the controlplanes API. It describes the control plane of a Kubernetes cluster that
uses the etcd cluster of an Etcd object.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>ControlPlane</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#controlplanespec">spec</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneSpec defines the desired state of ControlPlane<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.podCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip())): spec.podCIDR overlaps spec.serviceCIDR</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanestatus">status</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneStatus defines the observed state of ControlPlane<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.spec
<sup><sup>[↩ Parent](#controlplane)</sup></sup>



ControlPlaneSpec defines the desired state of ControlPlane

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#controlplanespecetcdref">etcdRef</a></b></td>
        <td>object</td>
        <td>
          EtcdRef names the Etcd object in the same namespace whose etcd cluster the control plane uses. It cannot be
changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.etcdRef cannot be changed</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>podCIDR</b></td>
        <td>string</td>
        <td>
          PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
their ranges of Pod addresses, a /24 each. It must not overlap ServiceCIDR, and it cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 8 && cidr(self).prefixLength() <= 22 && cidr(self).masked() == cidr(self): spec.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix</li><li>self == oldSelf: spec.podCIDR cannot be changed</li>
            <i>MaxLength</i>: 18<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>serviceCIDR</b></td>
        <td>string</td>
        <td>
          ServiceCIDR is the IPv4 network, with a prefix length from 12 to 28, from which the Services of the workload
cluster get their addresses. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self): spec.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix</li><li>self == oldSelf: spec.serviceCIDR cannot be changed</li>
            <i>MaxLength</i>: 18<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the Kubernetes version of the control plane, in the form vMAJOR.MINOR.PATCH. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.version cannot be changed</li>
            <i>Pattern</i>: <code>^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#controlplanespeccontrolplaneendpoint">controlPlaneEndpoint</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneEndpoint is the endpoint at which the API server of the control plane is reached. The operator
writes it.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the desired number of replicas of each component of the control plane.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.spec.etcdRef
<sup><sup>[↩ Parent](#controlplanespec)</sup></sup>



EtcdRef names the Etcd object in the same namespace whose etcd cluster the control plane uses. It cannot be
changed.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the Etcd object.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### ControlPlane.spec.controlPlaneEndpoint
<sup><sup>[↩ Parent](#controlplanespec)</sup></sup>



ControlPlaneEndpoint is the endpoint at which the API server of the control plane is reached. The operator
writes it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>host</b></td>
        <td>string</td>
        <td>
          Host is the name or the address of the API server.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>port</b></td>
        <td>integer</td>
        <td>
          Port is the port of the API server.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 1<br/>
            <i>Maximum</i>: 65535<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### ControlPlane.status
<sup><sup>[↩ Parent](#controlplane)</sup></sup>



ControlPlaneStatus defines the observed state of ControlPlane

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#controlplanestatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanestatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the control plane at least once.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the smallest of the numbers of ready replicas of the API server, of the controller manager,
and of the scheduler.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version that the API server last reported. It is absent until the API server has answered.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.status.conditions[index]
<sup><sup>[↩ Parent](#controlplanestatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.status.initialization
<sup><sup>[↩ Parent](#controlplanestatus)</sup></sup>



Initialization records what has happened to the control plane at least once.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>controlPlaneInitialized</b></td>
        <td>boolean</td>
        <td>
          ControlPlaneInitialized is true once the condition Available has been True. It is absent before then.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## EtcdNodeDeployment
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






EtcdNodeDeployment is the Schema for the etcdnodedeployments API

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>EtcdNodeDeployment</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspec">spec</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeDeploymentSpec defines the desired state of EtcdNodeDeployment<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeDeploymentStatus defines the observed state of EtcdNodeDeployment<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec
<sup><sup>[↩ Parent](#etcdnodedeployment)</sup></sup>



EtcdNodeDeploymentSpec defines the desired state of EtcdNodeDeployment

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of desired replicas.
This is a pointer to distinguish between explicit zero and unspecified.
Defaults to 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revisionHistoryLimit</b></td>
        <td>integer</td>
        <td>
          The number of old EtcdNodeSets to retain to allow rollback.
This is a pointer to distinguish between explicit zero and not specified.
This is set to the max value of int32 (i.e. 2147483647) by default, which means
"retaining all old EtcdNodeSets".<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template is the object that describes the EtcdNode that will be created if insufficient replicas are detected.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template
<sup><sup>[↩ Parent](#etcdnodedeploymentspec)</sup></sup>



Template is the object that describes the EtcdNode that will be created if insufficient replicas are detected.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>metadata</b></td>
        <td>object</td>
        <td>
          <br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespec">spec</a></b></td>
        <td>object</td>
        <td>
          Specification of the desired behavior of the EtcdNode.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplate)</sup></sup>



Specification of the desired behavior of the EtcdNode.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>asFirstNode</b></td>
        <td>boolean</td>
        <td>
          AsFirstNode is whether the node is the first node of a cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespeccacertificateref">caCertificateRef</a></b></td>
        <td>object</td>
        <td>
          CACertificateRef is a reference to a Secret key that composes a CA certificate.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef is a reference to a Service of an etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the desired version of the etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef is a reference to a Secret key that composes a Client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of a containerDisk that VirtualMachines boot from. It is empty when
ImagePersistentVolumeClaimRef names a claim.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecdatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecimagepersistentvolumeclaimref">imagePersistentVolumeClaimRef</a></b></td>
        <td>object</td>
        <td>
          ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



CACertificateRef is a reference to a Secret key that composes a CA certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.caPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.serviceRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



ServiceRef is a reference to a Service of an etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.clientCertificateRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



ClientCertificateRef is a reference to a Secret key that composes a Client certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.clientPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.dataDisk
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>size</b></td>
        <td>int or string</td>
        <td>
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.<br/>
          <br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>storageClassName</b></td>
        <td>string</td>
        <td>
          StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class of the cluster
when unset.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 253<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.imagePersistentVolumeClaimRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.status
<sup><sup>[↩ Parent](#etcdnodedeployment)</sup></sup>



EtcdNodeDeploymentStatus defines the observed state of EtcdNodeDeployment

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>availableReplicas</b></td>
        <td>integer</td>
        <td>
          AvailableReplicas<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>collisionCount</b></td>
        <td>integer</td>
        <td>
          Count of hash collisions for the EtcdNodeDeployment.
The EtcdNodeDeployment controller uses this field as a collision avoidance mechanism when it needs to create the
name for the newest EtcdNodeSet.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration reflects the generation of the most recently observed EtcdNodeSet.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of EtcdNodes targeted by this EtcdNodeSet with a Ready Condition.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the most recently observed number of replicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revision</b></td>
        <td>integer</td>
        <td>
          Revision<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Default</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>unavailableReplicas</b></td>
        <td>integer</td>
        <td>
          UnavailableReplicas<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>updatedReplicas</b></td>
        <td>integer</td>
        <td>
          UpdatedReplicas<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## EtcdNode
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






EtcdNode is the Schema for the etcd nodes API

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>EtcdNode</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespec">spec</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeSpec defines the desired state of EtcdNode<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeStatus defines the observed state of EtcdNode<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec
<sup><sup>[↩ Parent](#etcdnode)</sup></sup>



EtcdNodeSpec defines the desired state of EtcdNode

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>asFirstNode</b></td>
        <td>boolean</td>
        <td>
          AsFirstNode is whether the node is the first node of a cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespeccacertificateref">caCertificateRef</a></b></td>
        <td>object</td>
        <td>
          CACertificateRef is a reference to a Secret key that composes a CA certificate.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef is a reference to a Service of an etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the desired version of the etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef is a reference to a Secret key that composes a Client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of a containerDisk that VirtualMachines boot from. It is empty when
ImagePersistentVolumeClaimRef names a claim.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecdatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecimagepersistentvolumeclaimref">imagePersistentVolumeClaimRef</a></b></td>
        <td>object</td>
        <td>
          ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



CACertificateRef is a reference to a Secret key that composes a CA certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.caPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.serviceRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



ServiceRef is a reference to a Service of an etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.clientCertificateRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



ClientCertificateRef is a reference to a Secret key that composes a Client certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.clientPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.dataDisk
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>size</b></td>
        <td>int or string</td>
        <td>
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.<br/>
          <br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>storageClassName</b></td>
        <td>string</td>
        <td>
          StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class of the cluster
when unset.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 253<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.imagePersistentVolumeClaimRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status
<sup><sup>[↩ Parent](#etcdnode)</sup></sup>



EtcdNodeStatus defines the observed state of EtcdNode

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#etcdnodestatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusdatadiskref">dataDiskRef</a></b></td>
        <td>object</td>
        <td>
          DataDiskRef is a reference to the PersistentVolumeClaim of the data disk of the etcd node.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the etcd node at least once.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>installedCertificateSerial</b></td>
        <td>string</td>
        <td>
          InstalledCertificateSerial is the serial number, in hexadecimal, of the serving certificate that was last
installed in the virtual machine of the etcd node. The operator installs the certificates of the Secret
member-tls-<name> whenever its serving certificate has another serial number.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memberID</b></td>
        <td>string</td>
        <td>
          MemberID is the identifier of the entry of the etcd node in the member list of its cluster, in hexadecimal, as
etcdctl prints it. It is recorded once the entry exists.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatuspeerserviceref">peerServiceRef</a></b></td>
        <td>object</td>
        <td>
          PeerServiceRef is a reference to a Service of an etcd node.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>phase</b></td>
        <td>enum</td>
        <td>
          Phase indicates phase of the etcd node.<br/>
          <br/>
            <i>Enum</i>: Creating, Provisioned, Running, Deleting, Error<br/>
            <i>Default</i>: "Creating"<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>provisionedVirtualMachineInstanceUID</b></td>
        <td>string</td>
        <td>
          ProvisionedVirtualMachineInstanceUID is the UID of the VirtualMachineInstance that the etcd node was last set up
in. A VirtualMachineInstance of another UID is one that was created again after the etcd node was set up.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatususerdataref">userDataRef</a></b></td>
        <td>object</td>
        <td>
          UserDataRef is a reference to a Secret that contains a userdata used to start a virtual machine instance.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusvirtualmachineinstanceref">virtualMachineInstanceRef</a></b></td>
        <td>object</td>
        <td>
          VirtualMachineInstanceRef is a reference to a VirtualMachineInstance that composes an etcd node.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.conditions[index]
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.dataDiskRef
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



DataDiskRef is a reference to the PersistentVolumeClaim of the data disk of the etcd node.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.initialization
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



Initialization records what has happened to the etcd node at least once.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>becameReady</b></td>
        <td>boolean</td>
        <td>
          BecameReady is true once the condition Ready has been True. It is absent before then.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.peerServiceRef
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



PeerServiceRef is a reference to a Service of an etcd node.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.userDataRef
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



UserDataRef is a reference to a Secret that contains a userdata used to start a virtual machine instance.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status.virtualMachineInstanceRef
<sup><sup>[↩ Parent](#etcdnodestatus)</sup></sup>



VirtualMachineInstanceRef is a reference to a VirtualMachineInstance that composes an etcd node.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## EtcdNodeSet
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






EtcdNodeSet is the Schema for the etcdnodesets API

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>EtcdNodeSet</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspec">spec</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeSetSpec defines the desired state of EtcdNodeSet<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeSetStatus defines the observed state of EtcdNodeSet<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec
<sup><sup>[↩ Parent](#etcdnodeset)</sup></sup>



EtcdNodeSetSpec defines the desired state of EtcdNodeSet

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of desired replicas.
This is a pointer to distinguish between explicit zero and unspecified.
Defaults to 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template is the object that describes the EtcdNode that will be created if insufficient replicas are detected.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template
<sup><sup>[↩ Parent](#etcdnodesetspec)</sup></sup>



Template is the object that describes the EtcdNode that will be created if insufficient replicas are detected.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>metadata</b></td>
        <td>object</td>
        <td>
          <br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespec">spec</a></b></td>
        <td>object</td>
        <td>
          Specification of the desired behavior of the EtcdNode.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec
<sup><sup>[↩ Parent](#etcdnodesetspectemplate)</sup></sup>



Specification of the desired behavior of the EtcdNode.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>asFirstNode</b></td>
        <td>boolean</td>
        <td>
          AsFirstNode is whether the node is the first node of a cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespeccacertificateref">caCertificateRef</a></b></td>
        <td>object</td>
        <td>
          CACertificateRef is a reference to a Secret key that composes a CA certificate.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef is a reference to a Service of an etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the desired version of the etcd cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef is a reference to a Secret key that composes a Client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of a containerDisk that VirtualMachines boot from. It is empty when
ImagePersistentVolumeClaimRef names a claim.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecdatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecimagepersistentvolumeclaimref">imagePersistentVolumeClaimRef</a></b></td>
        <td>object</td>
        <td>
          ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



CACertificateRef is a reference to a Secret key that composes a CA certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.caPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.serviceRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



ServiceRef is a reference to a Service of an etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.clientCertificateRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



ClientCertificateRef is a reference to a Secret key that composes a Client certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.clientPrivateKeyRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.dataDisk
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



DataDisk asks for a PersistentVolumeClaim of its own for the data of the member. Without it, the data is on the
boot disk of its virtual machine.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>size</b></td>
        <td>int or string</td>
        <td>
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.<br/>
          <br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>storageClassName</b></td>
        <td>string</td>
        <td>
          StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class of the cluster
when unset.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 253<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.imagePersistentVolumeClaimRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. It is empty when ContainerDiskImage is set.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.status
<sup><sup>[↩ Parent](#etcdnodeset)</sup></sup>



EtcdNodeSetStatus defines the observed state of EtcdNodeSet

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>activeReplicas</b></td>
        <td>integer</td>
        <td>
          ActiveReplicas is the number of EtcdNodes targeted by this EtcdNodeSet.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>availableReplicas</b></td>
        <td>integer</td>
        <td>
          AvailableReplicas is the number of EtcdNodes targeted by this EtcdNodeSet<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration reflects the generation of the most recently observed EtcdNodeSet.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of EtcdNodes targeted by this EtcdNodeSet with a Ready Condition.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the most recently observed number of replicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## Etcd
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






Etcd is the Schema for the etcds API

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>Etcd</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdspec">spec</a></b></td>
        <td>object</td>
        <td>
          EtcdSpec defines the desired state of Etcd<br/>
          <br/>
            <i>Validations</i>:<li>has(self.imagePersistentVolumeClaimRef) != has(self.bootImage): exactly one of spec.imagePersistentVolumeClaimRef and spec.bootImage must be set</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdStatus defines the observed state of Etcd<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec
<sup><sup>[↩ Parent](#etcd)</sup></sup>



EtcdSpec defines the desired state of Etcd

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#etcdspecbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machines boot from: a containerDisk or a PersistentVolumeClaim.
Exactly one of it and ImagePersistentVolumeClaimRef is set.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecdatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk asks for a disk of its own for the data of each member, a PersistentVolumeClaim that outlives its
virtual machine. Without it, the data of a member is on the boot disk of its virtual machine. Every change of it
replaces the members.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecimagepersistentvolumeclaimref">imagePersistentVolumeClaimRef</a></b></td>
        <td>object</td>
        <td>
          ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. Exactly one of it and BootImage is set. BootImage can name the same claim; this field
stays until the API is promoted to v1beta1.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the desired number of etcd replicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>enum</td>
        <td>
          Version is the desired version of the etcd cluster, in the form MAJOR.MINOR.PATCH. It is one of the versions of
etcd whose release archive the operator pins a checksum of, which etcdrelease.Checksums holds. An update is
accepted when it leaves an earlier version that is not one of them unchanged.<br/>
          <br/>
            <i>Enum</i>: 3.5.0, 3.5.1, 3.5.2, 3.5.3, 3.5.4, 3.5.5, 3.5.6, 3.5.7, 3.5.8, 3.5.9, 3.5.10, 3.5.11, 3.5.12, 3.5.13, 3.5.14, 3.5.15, 3.5.16, 3.5.17, 3.5.18, 3.5.19, 3.5.20, 3.5.21, 3.5.22, 3.5.23, 3.5.24, 3.5.25, 3.5.26, 3.5.27, 3.5.28, 3.5.29, 3.5.30, 3.5.31, 3.5.32, 3.5.33, 3.5.34, 3.5.35, 3.5.36, 3.5.37, 3.6.0, 3.6.1, 3.6.2, 3.6.3, 3.6.4, 3.6.5, 3.6.6, 3.6.7, 3.6.8, 3.6.9, 3.6.10, 3.6.11, 3.6.12, 3.6.13, 3.6.14, 3.6.15, 3.6.16, 3.6.17, 3.6.18, 3.7.0, 3.7.1, 3.7.2, 3.7.3, 3.7.4, 3.7.5<br/>
            <i>Default</i>: "3.5.1"<br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec.bootImage
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



BootImage is the disk image that the virtual machines boot from: a containerDisk or a PersistentVolumeClaim.
Exactly one of it and ImagePersistentVolumeClaimRef is set.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#etcdspecbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec.bootImage.containerDisk
<sup><sup>[↩ Parent](#etcdspecbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Etcd.spec.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#etcdspecbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Etcd.spec.dataDisk
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



DataDisk asks for a disk of its own for the data of each member, a PersistentVolumeClaim that outlives its
virtual machine. Without it, the data of a member is on the boot disk of its virtual machine. Every change of it
replaces the members.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>size</b></td>
        <td>int or string</td>
        <td>
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.<br/>
          <br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>storageClassName</b></td>
        <td>string</td>
        <td>
          StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class of the cluster
when unset.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 253<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec.imagePersistentVolumeClaimRef
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



ImagePersistentVolumeClaimRef is a local reference to a PersistentVolumeClaim that is used as an ephemeral volume
to boot VirtualMachines. Exactly one of it and BootImage is set. BootImage can name the same claim; this field
stays until the API is promoted to v1beta1.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### Etcd.spec.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



LoginPasswordSecretKeySelector is a selector for a Secret key that holds a password used as a login password of
virtual machines.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status
<sup><sup>[↩ Parent](#etcd)</sup></sup>



EtcdStatus defines the observed state of Etcd

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#etcdstatuscacertificateref">caCertificateRef</a></b></td>
        <td>object</td>
        <td>
          CACertificateRef is a reference to a Secret key that composes a CA certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuscaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef is a reference to a Secret key that composes a Client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusendpointsliceref">endpointSliceRef</a></b></td>
        <td>object</td>
        <td>
          EndpointSliceRef is a reference to an EndpointSlice of an etcd cluster.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the etcd cluster at least once.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          The generation observed by the EtcdNodeDeployment controller.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuspeercertificateref">peerCertificateRef</a></b></td>
        <td>object</td>
        <td>
          PeerCertificateRef is a reference to a Secret key that composes a certificate for peer communication.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuspeerprivatekeyref">peerPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          PeerPrivateKeyRef is a reference to a Secret key that composes a peer private key for peer communication.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>phase</b></td>
        <td>enum</td>
        <td>
          Phase indicates phase of the etcd cluster.<br/>
          <br/>
            <i>Enum</i>: Creating, Running, Deleting, Error<br/>
            <i>Default</i>: "Creating"<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          Total number of ready EtcdNode targeted by this EtcdNodeDeployment.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the current number of EtcdNode replicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef is a reference to a Service of an etcd cluster.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatussshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatussshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.caCertificateRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



CACertificateRef is a reference to a Secret key that composes a CA certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.caPrivateKeyRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



CAPrivateKeyRef is a reference to a Secret key that composes a CA private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.clientCertificateRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



ClientCertificateRef is a reference to a Secret key that composes a Client certificate.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.clientPrivateKeyRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



ClientPrivateKeyRef is a reference to a Secret key that composes a Client private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.conditions[index]
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.endpointSliceRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



EndpointSliceRef is a reference to an EndpointSlice of an etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.initialization
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



Initialization records what has happened to the etcd cluster at least once.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>becameReady</b></td>
        <td>boolean</td>
        <td>
          BecameReady is true once the condition Ready has been True. It is absent before then.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.peerCertificateRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



PeerCertificateRef is a reference to a Secret key that composes a certificate for peer communication.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.peerPrivateKeyRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



PeerPrivateKeyRef is a reference to a Secret key that composes a peer private key for peer communication.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.serviceRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



ServiceRef is a reference to a Service of an etcd cluster.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.sshPrivateKeyRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that composes an SSH private key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.sshPublicKeyRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that composes an SSH public key.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## NodePool
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






NodePool is the Schema for the nodepools API. It describes a group of worker nodes that run as virtual machines and
join the cluster of a ControlPlane object.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>NodePool</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#nodepoolspec">spec</a></b></td>
        <td>object</td>
        <td>
          NodePoolSpec defines the desired state of NodePool<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#nodepoolstatus">status</a></b></td>
        <td>object</td>
        <td>
          NodePoolStatus defines the observed state of NodePool<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### NodePool.spec
<sup><sup>[↩ Parent](#nodepool)</sup></sup>



NodePoolSpec defines the desired state of NodePool

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#nodepoolspecbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage names the disk image that the virtual machines of the nodes boot from. A change replaces the nodes.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#nodepoolspeccontrolplaneref">controlPlaneRef</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneRef names the ControlPlane object in the same namespace whose cluster the nodes join. It cannot be
changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.controlPlaneRef cannot be changed</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the desired number of nodes.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### NodePool.spec.bootImage
<sup><sup>[↩ Parent](#nodepoolspec)</sup></sup>



BootImage names the disk image that the virtual machines of the nodes boot from. A change replaces the nodes.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#nodepoolspecbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#nodepoolspecbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### NodePool.spec.bootImage.containerDisk
<sup><sup>[↩ Parent](#nodepoolspecbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### NodePool.spec.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#nodepoolspecbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### NodePool.spec.controlPlaneRef
<sup><sup>[↩ Parent](#nodepoolspec)</sup></sup>



ControlPlaneRef names the ControlPlane object in the same namespace whose cluster the nodes join. It cannot be
changed.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the ControlPlane object.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### NodePool.status
<sup><sup>[↩ Parent](#nodepool)</sup></sup>



NodePoolStatus defines the observed state of NodePool

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#nodepoolstatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of nodes that are ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of nodes.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### NodePool.status.conditions[index]
<sup><sup>[↩ Parent](#nodepoolstatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## WorkerNodeDeployment
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






WorkerNodeDeployment is the Schema for the workernodedeployments API. It keeps the WorkerNode objects of a NodePool
at their number and template, through WorkerNodeSets. Only the operator creates its objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>WorkerNodeDeployment</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspec">spec</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeDeploymentSpec defines the desired state of WorkerNodeDeployment. A change of the template replaces the
WorkerNode objects with a surge of one, which is not configurable.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentstatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeDeploymentStatus defines the observed state of WorkerNodeDeployment<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec
<sup><sup>[↩ Parent](#workernodedeployment)</sup></sup>



WorkerNodeDeploymentSpec defines the desired state of WorkerNodeDeployment. A change of the template replaces the
WorkerNode objects with a surge of one, which is not configurable.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>paused</b></td>
        <td>boolean</td>
        <td>
          Paused stops the rollout: while it is set, no WorkerNode object is created or removed, and the replicas of each
WorkerNodeSet are lowered to the WorkerNode objects that it has. The NodePool controller sets it while the
control plane is not available (NP-070).<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of desired WorkerNode objects.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revisionHistoryLimit</b></td>
        <td>integer</td>
        <td>
          RevisionHistoryLimit is the number of old WorkerNodeSets without WorkerNode objects that are kept. Unset keeps
all of them.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template describes the WorkerNode objects.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template
<sup><sup>[↩ Parent](#workernodedeploymentspec)</sup></sup>



Template describes the WorkerNode objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>metadata</b></td>
        <td>object</td>
        <td>
          <br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplatespec">spec</a></b></td>
        <td>object</td>
        <td>
          Spec is the specification of the WorkerNode objects.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec
<sup><sup>[↩ Parent](#workernodedeploymentspectemplate)</sup></sup>



Spec is the specification of the WorkerNode objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodedeploymentspectemplatespecbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machine of the node boots from.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplatespeccontrolplaneref">controlPlaneRef</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneRef names the ControlPlane object whose cluster the node joins.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.bootImage
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespec)</sup></sup>



BootImage is the disk image that the virtual machine of the node boots from.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodedeploymentspectemplatespecbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentspectemplatespecbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.bootImage.containerDisk
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespecbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespecbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.controlPlaneRef
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespec)</sup></sup>



ControlPlaneRef names the ControlPlane object whose cluster the node joins.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the ControlPlane object.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec.template.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#workernodedeploymentspectemplatespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.status
<sup><sup>[↩ Parent](#workernodedeployment)</sup></sup>



WorkerNodeDeploymentStatus defines the observed state of WorkerNodeDeployment

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>collisionCount</b></td>
        <td>integer</td>
        <td>
          CollisionCount counts the collisions of the hash of the template, which the name of a new WorkerNodeSet is made
of. It is part of the hash, so that the next WorkerNodeSet gets another name.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration is the generation of the WorkerNodeDeployment that the status was computed for.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of those WorkerNode objects that are ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of WorkerNode objects of all WorkerNodeSets that are not being deleted.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revision</b></td>
        <td>integer</td>
        <td>
          Revision is the revision of the WorkerNodeSet of the template.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>updatedReplicas</b></td>
        <td>integer</td>
        <td>
          UpdatedReplicas is the number of those WorkerNode objects that belong to the WorkerNodeSet of the template.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## WorkerNode
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






WorkerNode is the Schema for the workernodes API. It is one node of a NodePool: a virtual machine that joins the
cluster of a ControlPlane object. Only the operator creates its objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>WorkerNode</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodespec">spec</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeSpec defines the desired state of WorkerNode. The kind is internal: only the operator creates its objects,
one for each node of a NodePool.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodestatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeStatus defines the observed state of WorkerNode<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.spec
<sup><sup>[↩ Parent](#workernode)</sup></sup>



WorkerNodeSpec defines the desired state of WorkerNode. The kind is internal: only the operator creates its objects,
one for each node of a NodePool.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodespecbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machine of the node boots from.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodespeccontrolplaneref">controlPlaneRef</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneRef names the ControlPlane object whose cluster the node joins.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNode.spec.bootImage
<sup><sup>[↩ Parent](#workernodespec)</sup></sup>



BootImage is the disk image that the virtual machine of the node boots from.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodespecbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodespecbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.spec.bootImage.containerDisk
<sup><sup>[↩ Parent](#workernodespecbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNode.spec.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#workernodespecbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNode.spec.controlPlaneRef
<sup><sup>[↩ Parent](#workernodespec)</sup></sup>



ControlPlaneRef names the ControlPlane object whose cluster the node joins.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the ControlPlane object.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNode.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#workernodespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#workernodespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.status
<sup><sup>[↩ Parent](#workernode)</sup></sup>



WorkerNodeStatus defines the observed state of WorkerNode

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>bootstrapTokenID</b></td>
        <td>string</td>
        <td>
          BootstrapTokenID is the ID of the bootstrap token that the operator created in the workload cluster for the last
attempt to join the node, until the operator deletes the token. The secret of the token is not recorded.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodestatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions is a list of statuses respected to certain conditions.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>joinAttempts</b></td>
        <td>integer</td>
        <td>
          JoinAttempts is how many times the operator has run kubeadm join in the virtual machine of the node.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>lastJoinAttemptTime</b></td>
        <td>string</td>
        <td>
          LastJoinAttemptTime is when the last attempt to run kubeadm join in the virtual machine of the node ended.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodestatususerdataref">userDataRef</a></b></td>
        <td>object</td>
        <td>
          UserDataRef is a reference to the Secret that holds the cloud-init data of the virtual machine.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodestatusvirtualmachineinstanceref">virtualMachineInstanceRef</a></b></td>
        <td>object</td>
        <td>
          VirtualMachineInstanceRef is a reference to the VirtualMachineInstance of the node.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.status.conditions[index]
<sup><sup>[↩ Parent](#workernodestatus)</sup></sup>



Condition contains details for one aspect of the current state of this API Resource.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>lastTransitionTime</b></td>
        <td>string</td>
        <td>
          lastTransitionTime is the last time the condition transitioned from one status to another.
This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>message</b></td>
        <td>string</td>
        <td>
          message is a human readable message indicating details about the transition.
This may be an empty string.<br/>
          <br/>
            <i>MaxLength</i>: 32768<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>reason</b></td>
        <td>string</td>
        <td>
          reason contains a programmatic identifier indicating the reason for the condition's last transition.
Producers of specific condition types may define expected values and meanings for this field,
and whether the values are considered a guaranteed API.
The value should be a CamelCase string.
This field may not be empty.<br/>
          <br/>
            <i>Pattern</i>: <code>^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$</code><br/>
            <i>MinLength</i>: 1<br/>
            <i>MaxLength</i>: 1024<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>status</b></td>
        <td>enum</td>
        <td>
          status of the condition, one of True, False, Unknown.<br/>
          <br/>
            <i>Enum</i>: True, False, Unknown<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>type</b></td>
        <td>string</td>
        <td>
          type of condition in CamelCase or in foo.example.com/CamelCase.<br/>
          <br/>
            <i>Pattern</i>: <code>^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$</code><br/>
            <i>MaxLength</i>: 316<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          observedGeneration represents the .metadata.generation that the condition was set based upon.
For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
with respect to the current state of the instance.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.status.userDataRef
<sup><sup>[↩ Parent](#workernodestatus)</sup></sup>



UserDataRef is a reference to the Secret that holds the cloud-init data of the virtual machine.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.status.virtualMachineInstanceRef
<sup><sup>[↩ Parent](#workernodestatus)</sup></sup>



VirtualMachineInstanceRef is a reference to the VirtualMachineInstance of the node.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## WorkerNodeSet
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






WorkerNodeSet is the Schema for the workernodesets API. It keeps a number of WorkerNode objects of one template.
Only the operator creates its objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
      <td><b>apiVersion</b></td>
      <td>string</td>
      <td>kubernetesimal.kkohtaka.org/v1alpha1</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b>kind</b></td>
      <td>string</td>
      <td>WorkerNodeSet</td>
      <td>true</td>
      </tr>
      <tr>
      <td><b><a href="https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.37/#objectmeta-v1-meta">metadata</a></b></td>
      <td>object</td>
      <td>Refer to the Kubernetes API documentation for the fields of the `metadata` field.</td>
      <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodesetspec">spec</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeSetSpec defines the desired state of WorkerNodeSet<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodesetstatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeSetStatus defines the observed state of WorkerNodeSet<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec
<sup><sup>[↩ Parent](#workernodeset)</sup></sup>



WorkerNodeSetSpec defines the desired state of WorkerNodeSet

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of desired WorkerNode objects.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template describes the WorkerNode objects that are created when there are fewer than Replicas.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template
<sup><sup>[↩ Parent](#workernodesetspec)</sup></sup>



Template describes the WorkerNode objects that are created when there are fewer than Replicas.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>metadata</b></td>
        <td>object</td>
        <td>
          <br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplatespec">spec</a></b></td>
        <td>object</td>
        <td>
          Spec is the specification of the WorkerNode objects.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec
<sup><sup>[↩ Parent](#workernodesetspectemplate)</sup></sup>



Spec is the specification of the WorkerNode objects.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodesetspectemplatespecbootimage">bootImage</a></b></td>
        <td>object</td>
        <td>
          BootImage is the disk image that the virtual machine of the node boots from.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplatespeccontrolplaneref">controlPlaneRef</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneRef names the ControlPlane object whose cluster the node joins.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.bootImage
<sup><sup>[↩ Parent](#workernodesetspectemplatespec)</sup></sup>



BootImage is the disk image that the virtual machine of the node boots from.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b><a href="#workernodesetspectemplatespecbootimagecontainerdisk">containerDisk</a></b></td>
        <td>object</td>
        <td>
          ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodesetspectemplatespecbootimagepersistentvolumeclaim">persistentVolumeClaim</a></b></td>
        <td>object</td>
        <td>
          PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.bootImage.containerDisk
<sup><sup>[↩ Parent](#workernodesetspectemplatespecbootimage)</sup></sup>



ContainerDisk is a container image that holds the disk image, which every virtual machine boots from a copy of.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>image</b></td>
        <td>string</td>
        <td>
          Image is the reference of the container image by digest, optionally with a tag before the digest, such as
quay.io/containerdisks/ubuntu:26.04@sha256:<64 hexadecimal digits>. The nodes pull it with the credentials that
they have.<br/>
          <br/>
            <i>Pattern</i>: <code>^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$</code><br/>
            <i>MaxLength</i>: 512<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.bootImage.persistentVolumeClaim
<sup><sup>[↩ Parent](#workernodesetspectemplatespecbootimage)</sup></sup>



PersistentVolumeClaim names a PersistentVolumeClaim that holds the disk image, which every virtual machine boots
from a copy of. Several virtual machines use it at the same time, and none writes to it.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the PersistentVolumeClaim.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.controlPlaneRef
<sup><sup>[↩ Parent](#workernodesetspectemplatespec)</sup></sup>



ControlPlaneRef names the ControlPlane object whose cluster the node joins.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the ControlPlane object.<br/>
          <br/>
            <i>MinLength</i>: 1<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.sshPrivateKeyRef
<sup><sup>[↩ Parent](#workernodesetspectemplatespec)</sup></sup>



SSHPrivateKeyRef is a reference to a Secret key that holds the SSH private key that the operator logs in with.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec.template.spec.sshPublicKeyRef
<sup><sup>[↩ Parent](#workernodesetspectemplatespec)</sup></sup>



SSHPublicKeyRef is a reference to a Secret key that holds the SSH public key of SSHPrivateKeyRef.

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>key</b></td>
        <td>string</td>
        <td>
          The key of the secret to select from.  Must be a valid secret key.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name of the referent.
This field is effectively required, but due to backwards compatibility is
allowed to be empty. Instances of this type with an empty value here are
almost certainly wrong.
More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names<br/>
          <br/>
            <i>Default</i>: ""<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>optional</b></td>
        <td>boolean</td>
        <td>
          Specify whether the Secret or its key must be defined<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.status
<sup><sup>[↩ Parent](#workernodeset)</sup></sup>



WorkerNodeSetStatus defines the observed state of WorkerNodeSet

<table>
    <thead>
        <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Description</th>
            <th>Required</th>
        </tr>
    </thead>
    <tbody><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration is the generation of the WorkerNodeSet that the status was computed for.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of those WorkerNode objects that are ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of WorkerNode objects of the set that are not being deleted.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>
