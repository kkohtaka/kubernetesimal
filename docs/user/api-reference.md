# API Reference

This page is generated from the CustomResourceDefinitions of the operator with `make api-reference`. Do not edit it
by hand.

It describes the kinds of the `main` branch. The latest release, v0.2.0, contains all the kinds that you create. The
first release, v0.1.0, contains the kind `Etcd` only, and its `Etcd` has no `spec.bootImage` and no `spec.dataDisk`,
and requires `spec.imagePersistentVolumeClaimRef`: see [v0.1.0 and boot images](installation.md#v010-and-boot-images).

You create `Cluster` objects, or their parts, `Etcd`, `ControlPlane`, and `NodePool` objects. The operator creates the other kinds itself; they are listed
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






Cluster is a whole Kubernetes cluster: its etcd cluster, its control plane, and its node pools. Where CLUSTER is
its name, the operator creates from it the Etcd object CLUSTER, the ControlPlane object CLUSTER, and the NodePool
object CLUSTER-POOL for each pool POOL, and puts back what it sets on them when they are changed directly. The
Secret CLUSTER-kubeconfig holds a kubeconfig of an administrator of the cluster.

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
          ClusterSpec is the cluster that you want: the settings of its etcd cluster, of its control plane, and of its node
pools, from which the operator creates an Etcd, a ControlPlane, and one NodePool object per pool.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatus">status</a></b></td>
        <td>object</td>
        <td>
          ClusterStatus is the state of the cluster as the operator last saw it. The operator writes it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec
<sup><sup>[↩ Parent](#cluster)</sup></sup>



ClusterSpec is the cluster that you want: the settings of its etcd cluster, of its control plane, and of its node
pools, from which the operator creates an Etcd, a ControlPlane, and one NodePool object per pool.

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
          Etcd holds the settings of the etcd cluster, which become the spec of the Etcd object of the cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspecnetwork">network</a></b></td>
        <td>object</td>
        <td>
          Network holds the ranges of addresses and the network plugin of the workload cluster. None of them can be
changed.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.podCIDR) || !has(self.serviceCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip())): spec.network.podCIDR overlaps spec.network.serviceCIDR</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the Kubernetes version of the cluster, in the form vMAJOR.MINOR.PATCH, such as v1.37.0. It becomes
spec.version of the ControlPlane object. A change is judged against status.version, the version that the control
plane is at, as a change of spec.version of a ControlPlane object is: it may change the patch version, in either
direction, or go to any version of the next minor version, and it may not lower the minor version, change the
major version, or skip a minor version. While status.version is not set, only the patch version can change. To
upgrade the cluster, change this field and the bootImage of every node pool to a node image of the new version in
one update: the control plane is upgraded first, and the nodes of the new image join once it is at the new
version.<br/>
          <br/>
            <i>Pattern</i>: <code>^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspeccontrolplane">controlPlane</a></b></td>
        <td>object</td>
        <td>
          ControlPlane holds the settings of the control plane, which become part of the spec of the ControlPlane object of
the cluster.<br/>
          <br/>
            <i>Default</i>: {}<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecnodepoolsindex">nodePools</a></b></td>
        <td>[]object</td>
        <td>
          NodePools holds the settings of the node pools, one entry per pool. The NodePool object of an entry is named
CLUSTER-POOL, where CLUSTER is the name of the Cluster object and POOL the name of the entry, and that name has
at most 40 characters. A new entry creates its pool. A removed entry deletes its pool, and its nodes are drained
and removed. A renamed entry is a removed entry and a new one.<br/>
          <br/>
            <i>MaxItems</i>: 32<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



Etcd holds the settings of the etcd cluster, which become the spec of the Etcd object of the cluster.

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
          BootImage is the disk image that the virtual machines of the members boot from. A change replaces every member,
one at a time.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>enum</td>
        <td>
          Version is the version of etcd, in the form MAJOR.MINOR.PATCH. It is one of the versions that an Etcd object
accepts, and has no default. A change replaces every member of the etcd cluster, one at a time, as for an Etcd
object, and is judged against status.etcdVersion as a change of spec.version of an Etcd object is judged against
its status.version: it may go to another patch version of the minor version that the etcd cluster is at, or to
the next minor version once the etcd cluster is at least at 3.5.32 before 3.6, or at 3.6.11 before 3.7. A change
to another minor version is rejected while status.etcdVersion is not set.<br/>
          <br/>
            <i>Enum</i>: 3.5.0, 3.5.1, 3.5.2, 3.5.3, 3.5.4, 3.5.5, 3.5.6, 3.5.7, 3.5.8, 3.5.9, 3.5.10, 3.5.11, 3.5.12, 3.5.13, 3.5.14, 3.5.15, 3.5.16, 3.5.17, 3.5.18, 3.5.19, 3.5.20, 3.5.21, 3.5.22, 3.5.23, 3.5.24, 3.5.25, 3.5.26, 3.5.27, 3.5.28, 3.5.29, 3.5.30, 3.5.31, 3.5.32, 3.5.33, 3.5.34, 3.5.35, 3.5.36, 3.5.37, 3.6.0, 3.6.1, 3.6.2, 3.6.3, 3.6.4, 3.6.5, 3.6.6, 3.6.7, 3.6.8, 3.6.9, 3.6.10, 3.6.11, 3.6.12, 3.6.13, 3.6.14, 3.6.15, 3.6.16, 3.6.17, 3.6.18, 3.7.0, 3.7.1, 3.7.2, 3.7.3, 3.7.4, 3.7.5<br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcddatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk gives each member a disk of its own for its data, which outlives its virtual machine. Without it, the
data of a member is lost with its virtual machine. Setting it, removing it, or changing it replaces every member,
one at a time.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcdloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
it, no user of a member has a password. A change of this field replaces every member, one at a time.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of members of the etcd cluster. A change adds or removes members one at a time.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterspecetcdvirtualmachine">virtualMachine</a></b></td>
        <td>object</td>
        <td>
          VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory. It
is spec.virtualMachine of the Etcd object. Without it, a member has one virtual CPU and 2Gi of memory, which is
also the smallest size. A change of the size replaces every member, one at a time.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0: memory must be a whole number of bytes</li><li>!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0: memory must be at least 2Gi</li>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.etcd.bootImage
<sup><sup>[↩ Parent](#clusterspecetcd)</sup></sup>



BootImage is the disk image that the virtual machines of the members boot from. A change replaces every member,
one at a time.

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



DataDisk gives each member a disk of its own for its data, which outlives its virtual machine. Without it, the
data of a member is lost with its virtual machine. Setting it, removing it, or changing it replaces every member,
one at a time.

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
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi. The disk is never
expanded: a change replaces the members with new ones that have disks of the new size.<br/>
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



LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
it, no user of a member has a password. A change of this field replaces every member, one at a time.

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


### Cluster.spec.etcd.virtualMachine
<sup><sup>[↩ Parent](#clusterspecetcd)</sup></sup>



VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory. It
is spec.virtualMachine of the Etcd object. Without it, a member has one virtual CPU and 2Gi of memory, which is
also the smallest size. A change of the size replaces every member, one at a time.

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
        <td><b>cpus</b></td>
        <td>integer</td>
        <td>
          CPUs is the number of virtual CPUs that the guest has. At least 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memory</b></td>
        <td>int or string</td>
        <td>
          Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
of bytes, at least 2Gi.<br/>
          <br/>
            <i>Default</i>: "2Gi"<br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.network
<sup><sup>[↩ Parent](#clusterspec)</sup></sup>



Network holds the ranges of addresses and the network plugin of the workload cluster. None of them can be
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
        <td><b>plugin</b></td>
        <td>enum</td>
        <td>
          Plugin says which network plugin the workload cluster gets: Cilium, which the operator installs, or None, for a
plugin that you install yourself. It has no default, and it cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.network.plugin cannot be changed</li>
            <i>Enum</i>: Cilium, None<br/>
        </td>
        <td>true</td>
      </tr><tr>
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



ControlPlane holds the settings of the control plane, which become part of the spec of the ControlPlane object of
the cluster.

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
        <td><b><a href="#clusterspeccontrolplaneencryption">encryption</a></b></td>
        <td>object</td>
        <td>
          Encryption holds the settings of the encryption of the data of the cluster in etcd, which become
spec.encryption of the ControlPlane object: how often the encryption key is rotated, and a time before which
every key is rotated at once. The data is encrypted with or without this field. The operator encrypts the data
of a cluster that it creates, with one key that it does not rotate yet, so this field has no effect until it
does. The data of a cluster that an earlier release of the operator created is not encrypted yet.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of replicas of each component of the control plane: the API server, the controller
manager, and the scheduler.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Cluster.spec.controlPlane.encryption
<sup><sup>[↩ Parent](#clusterspeccontrolplane)</sup></sup>



Encryption holds the settings of the encryption of the data of the cluster in etcd, which become
spec.encryption of the ControlPlane object: how often the encryption key is rotated, and a time before which
every key is rotated at once. The data is encrypted with or without this field. The operator encrypts the data
of a cluster that it creates, with one key that it does not rotate yet, so this field has no effect until it
does. The data of a cluster that an earlier release of the operator created is not encrypted yet.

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
        <td><b>rotateKeysOlderThan</b></td>
        <td>string</td>
        <td>
          RotateKeysOlderThan asks for a rotation of the encryption key: a key that was created before this time, in the
form of RFC 3339, is rotated once the time has come. Set it to the present time to rotate the key at once.
Applying the same value again asks for nothing, because the new key is created after it.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>rotationInterval</b></td>
        <td>string</td>
        <td>
          RotationInterval is how long the operator writes with an encryption key before it rotates it: a duration in
hours, minutes, and seconds, such as 2160h, from 168h (7 days) to 8760h (365 days). The operator rotates a key
at a time between the interval and eleven tenths of the interval after the key was created. Default 2160h (90
days).<br/>
          <br/>
            <i>Validations</i>:<li>self.matches('^([0-9]+h)?([0-9]+m)?([0-9]+s)?$') && self != '' && duration(self) >= duration('168h') && duration(self) <= duration('8760h'): must be a duration in hours, minutes, and seconds, such as 2160h, from 168h to 8760h</li>
            <i>Default</i>: "2160h"<br/>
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
          BootImage is the disk image that the virtual machines of the nodes boot from. A change replaces the nodes of the
pool one at a time: a new node is ready before an old one is drained and removed.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>name</b></td>
        <td>string</td>
        <td>
          Name is the name of the pool. The NodePool object of the pool is named CLUSTER-NAME, where CLUSTER is the name
of the Cluster object, and the names of its nodes begin with it.<br/>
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
          Replicas is the number of nodes of the pool. Zero removes every node and keeps the pool.<br/>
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



BootImage is the disk image that the virtual machines of the nodes boot from. A change replaces the nodes of the
pool one at a time: a new node is ready before an old one is drained and removed.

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



ClusterStatus is the state of the cluster as the operator last saw it. The operator writes it.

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
        <td><b>certificatesExpirationTime</b></td>
        <td>string</td>
        <td>
          CertificatesExpirationTime is the end of the validity of the certificate of the etcd layer that expires first,
unless the operator replaces it: the earlier of status.certificatesExpirationTime of the Etcd object and
status.etcdClientCertificateExpirationTime of the ControlPlane object. It is absent while neither child has its
field. It does not change because time passes, and stays, in the past, after the certificate has expired.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions are the conditions of the cluster. Look at Ready first: its reason names the part that is not ready.
Available is True, with the reason ControlPlaneAvailable, while the API server of the cluster answers. Otherwise
it is False with the reason Deleting, EtcdLost, ControlPlaneLost, or ControlPlaneNotAvailable. Ready is True,
with the reason ClusterReady, while the cluster is as the Cluster object describes it and can run workloads.
Otherwise it is False with the reason Deleting, EtcdLost, ControlPlaneLost, EtcdNotReady,
ControlPlaneNotAvailable, AddonsNotReady, TunnelNotReady, NodePoolNotReady, NodePoolBeingRemoved, or NoNodes, and
its message names the object whose conditions say more. Ready is also False with the reason ChildWriteRejected
while the API server rejects a write of a child, and its message holds the answer of the API server. EtcdLost and
ControlPlaneLost mean that the Etcd or the ControlPlane object was deleted directly; the operator does not create
it again. NameConflict exists once an object with the name of a child was found and not owned by the Cluster
object: True with the reason ObjectNotOwned and the object in its message while it is there, then False with the
reason NoConflict. EtcdVersionUpToDate is True, with the reason UpToDate, when the etcd cluster runs
spec.etcd.version; an update of the version of etcd is complete when it is True for the generation of the
change. Otherwise it is False with the reason Deleting, EtcdLost, VersionNotApplied, NotReported,
ClusterVersionHigher, MembersOfAnotherVersion, or ClusterVersionNotReported; the last three are the reason of
the condition VersionUpToDate of the Etcd object. Available and Ready do not depend on it.
CertificatesUpToDate is True, with the reason UpToDate, while no certificate that the operator replaces is
overdue, as the conditions of the Etcd and the ControlPlane object say. It is False with the reason
EtcdCertificatesOverdue or ControlPlaneCertificateOverdue, whose message names the child to read, while a
replacement keeps failing, some four months before the certificate expires; Ready does not change because of it.
It is also False with the reason Deleting, EtcdLost, ControlPlaneLost, or NotReported while it cannot say.
EtcdMembersHealthy is True, with the reason MembersHealthy, while the etcd cluster has the members that
spec.etcd.replicas asks for, all of them ready, listed, and answering. It is False with the reason of the
condition MembersHealthy of the Etcd object, such as MemberMissing or MemberNotAnswering, while that condition is
False, which is also so for some minutes while a member is added, replaced, or removed; with TooFewMembers while
fewer members are ready than spec.etcd.replicas; and with Deleting, EtcdLost, or NotReported while it cannot say.
Available and Ready do not depend on it. EtcdDatabaseSizeWithinLimit is True, with the reason WithinLimit, while
the condition DatabaseSizeWithinLimit of the Etcd object is True. It is False with the reason NearLimit or
QuotaExceeded of that condition while the database of a member comes near what the member can serve, or the
space alarm of etcd is raised; spec.etcd.virtualMachine.memory gives the members more memory. It is also False
with Deleting, EtcdLost, or NotReported while it cannot say. Available and Ready do not depend on it.
KubernetesVersionUpToDate is True, with the reason UpToDate, when the
control plane runs spec.version; the control plane of the cluster has been upgraded when it is True for the
generation of the change, and the upgrade of the cluster is complete when Ready is True for it too. Otherwise it
is False with the reason Deleting, ControlPlaneLost, VersionNotApplied, NotReported, NotProgressing,
UpdatingAPIServer, UpdatingControllerManagerAndScheduler, or UpdatingWorkloadCluster; the last four are the
reason of the condition VersionUpToDate of the ControlPlane object. It says nothing about the nodes, and
Available and Ready do not depend on it.
DataEncrypted says what the condition DataEncrypted of the ControlPlane object says, with its status and its
reason, while that condition is current; otherwise it is False with the reason Deleting, ControlPlaneLost, or
NotReported. Available and Ready do not depend on it.<br/>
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
        <td><b>etcdVersion</b></td>
        <td>string</td>
        <td>
          EtcdVersion is the version that the etcd cluster is at, as status.version of the Etcd object of the cluster has
it: the lowest version that a member runs. It is absent while the Etcd object does not exist, is not owned by
the Cluster object, or does not have the field. A change of spec.etcd.version is judged against it.<br/>
          <br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
            <i>MaxLength</i>: 32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#clusterstatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the cluster at least once. Its fields are never cleared.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version that the control plane is at, as status.version of the ControlPlane object of the
cluster has it: the last version that every replica of the control plane ran. It is absent until the control
plane has reported one. A change of spec.version is judged against it.<br/>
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



Initialization records what has happened to the cluster at least once. Its fields are never cleared.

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






ControlPlane is the control plane of a Kubernetes cluster, the workload cluster. Its API server, controller manager,
and scheduler run as Pods in this cluster, and store their data in the etcd cluster of an Etcd object. Where NAME
is its name, the Secret NAME-kubeconfig holds a kubeconfig of an administrator of the workload cluster. NodePool
objects add nodes to it.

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
          ControlPlaneSpec is the control plane that you want: its Kubernetes version, its number of replicas, its etcd
cluster, and the address ranges of its workload cluster.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanestatus">status</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneStatus is the state of the control plane as the operator last saw it. The operator writes it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.spec
<sup><sup>[↩ Parent](#controlplane)</sup></sup>



ControlPlaneSpec is the control plane that you want: its Kubernetes version, its number of replicas, its etcd
cluster, and the address ranges of its workload cluster.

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
          EtcdRef names the Etcd object in the same namespace whose etcd cluster stores the data of the workload cluster.
The operator starts the API server once that etcd cluster is ready, and only one control plane uses an etcd
cluster at a time. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.etcdRef cannot be changed</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#controlplanespecnetwork">network</a></b></td>
        <td>object</td>
        <td>
          Network is the network of the workload cluster: the address ranges of its Services and its Pods, and its network
plugin.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.podCIDR) || !isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip()) || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip())): spec.network.podCIDR overlaps spec.network.serviceCIDR</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the Kubernetes version of the control plane, in the form vMAJOR.MINOR.PATCH. A change is judged
against status.version, the version that the control plane is at: it may change the patch version, in either
direction, or go to any version of the next minor version, and it may not lower the minor version, change the
major version, or skip a minor version. While status.version is not set, only the patch version can change.
While a change is in progress, a change back to the version of status.version is accepted. The operator changes
the API server first, then the controller manager and the scheduler, then the workload cluster, and the condition
VersionUpToDate shows the progress.<br/>
          <br/>
            <i>Pattern</i>: <code>^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#controlplanespeccontrolplaneendpoint">controlPlaneEndpoint</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneEndpoint is where the API server of the control plane is reached: the Service NAME-apiserver, where
NAME is the name of the ControlPlane object, as NAME-apiserver.NAMESPACE.svc on port 6443. The operator writes
it once it has created the Service. Do not set it: the operator writes its own value back within one minute.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanespecencryption">encryption</a></b></td>
        <td>object</td>
        <td>
          Encryption holds the settings of the encryption of the data that the API server stores in etcd: how often the
encryption key is rotated, and a time before which every key is rotated at once. The API server encrypts the
data of every control plane, with or without this field, and no field turns the encryption or the rotation off.
The operator encrypts the data of a control plane that it creates, with one key that it does not rotate yet, so
this field has no effect until it does. The data of a control plane that an earlier release of the operator
created is not encrypted yet.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of replicas of each component of the control plane: the API server, the controller
manager, and the scheduler. A change adds or stops only as many replicas as needed. While it changes between two
and more, the control plane stays available.<br/>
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



EtcdRef names the Etcd object in the same namespace whose etcd cluster stores the data of the workload cluster.
The operator starts the API server once that etcd cluster is ready, and only one control plane uses an etcd
cluster at a time. It cannot be changed.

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


### ControlPlane.spec.network
<sup><sup>[↩ Parent](#controlplanespec)</sup></sup>



Network is the network of the workload cluster: the address ranges of its Services and its Pods, and its network
plugin.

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
        <td><b>plugin</b></td>
        <td>enum</td>
        <td>
          Plugin says which network plugin the operator installs in the workload cluster: Cilium, or None, for a plugin
that the user installs. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.network.plugin cannot be changed</li>
            <i>Enum</i>: Cilium, None<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>podCIDR</b></td>
        <td>string</td>
        <td>
          PodCIDR is the IPv4 network, with a prefix length from 8 to 22, from which the nodes of the workload cluster get
their ranges of Pod addresses, a /24 each, such as 10.244.0.0/16. It must not overlap serviceCIDR, and it cannot
be changed.<br/>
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
cluster get their addresses, such as 10.96.0.0/16. Cluster DNS gets its tenth address. It cannot be changed.<br/>
          <br/>
            <i>Validations</i>:<li>isCIDR(self) && cidr(self).ip().family() == 4 && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self): spec.network.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix</li><li>self == oldSelf: spec.network.serviceCIDR cannot be changed</li>
            <i>MaxLength</i>: 18<br/>
        </td>
        <td>true</td>
      </tr></tbody>
</table>


### ControlPlane.spec.controlPlaneEndpoint
<sup><sup>[↩ Parent](#controlplanespec)</sup></sup>



ControlPlaneEndpoint is where the API server of the control plane is reached: the Service NAME-apiserver, where
NAME is the name of the ControlPlane object, as NAME-apiserver.NAMESPACE.svc on port 6443. The operator writes
it once it has created the Service. Do not set it: the operator writes its own value back within one minute.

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


### ControlPlane.spec.encryption
<sup><sup>[↩ Parent](#controlplanespec)</sup></sup>



Encryption holds the settings of the encryption of the data that the API server stores in etcd: how often the
encryption key is rotated, and a time before which every key is rotated at once. The API server encrypts the
data of every control plane, with or without this field, and no field turns the encryption or the rotation off.
The operator encrypts the data of a control plane that it creates, with one key that it does not rotate yet, so
this field has no effect until it does. The data of a control plane that an earlier release of the operator
created is not encrypted yet.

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
        <td><b>rotateKeysOlderThan</b></td>
        <td>string</td>
        <td>
          RotateKeysOlderThan asks for a rotation of the encryption key: a key that was created before this time, in the
form of RFC 3339, is rotated once the time has come. Set it to the present time to rotate the key at once.
Applying the same value again asks for nothing, because the new key is created after it.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>rotationInterval</b></td>
        <td>string</td>
        <td>
          RotationInterval is how long the operator writes with an encryption key before it rotates it: a duration in
hours, minutes, and seconds, such as 2160h, from 168h (7 days) to 8760h (365 days). The operator rotates a key
at a time between the interval and eleven tenths of the interval after the key was created. Default 2160h (90
days).<br/>
          <br/>
            <i>Validations</i>:<li>self.matches('^([0-9]+h)?([0-9]+m)?([0-9]+s)?$') && self != '' && duration(self) >= duration('168h') && duration(self) <= duration('8760h'): must be a duration in hours, minutes, and seconds, such as 2160h, from 168h to 8760h</li>
            <i>Default</i>: "2160h"<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.status
<sup><sup>[↩ Parent](#controlplane)</sup></sup>



ControlPlaneStatus is the state of the control plane as the operator last saw it. The operator writes it.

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
          Conditions are the conditions of the control plane. Available is True, with the reason APIServerReady, while the
API server answers /readyz. Otherwise it is False with the reason Deleting, EtcdInUse (another control plane uses
the etcd cluster), WaitingForEtcd, or APIServerNotReady. Once Available has been True, the control plane also has
AddonsReady, True while kube-proxy runs on every node and CoreDNS runs, and TunnelReady, True while the agent of
the tunnel (konnectivity-agent) runs on every node. When either is False, its reason and message say what is
missing. NameConflict exists once an object that the operator would create under its name was found and not
owned by the operator: True with the reason ObjectNotOwned and the object in its message while it is there, then
False with the reason NoConflict. EtcdClientCertificateUpToDate exists once the etcd client certificate of the
API server does: True with the reason UpToDate, and False with the reason CertificateOverdue while the
certificate is still in use an hour after it became due, or a twelfth of its validity when that is less.
DataEncrypted says whether the data in etcd is encrypted: True with the reason Encrypted once no replica serves
plain data, every replica writes with the write key, and the last check passed, and with RotatingKey,
WaitingForBackup, OldKeysLeft, or RewritingOldKeys during a rotation; otherwise False with the reason Deleting,
KeysMissing, ConfigurationInvalid, WaitingForAPIServer, LoadingConfiguration, PlainDataLeft, or
RewritingPlainData. The operator does not rotate keys, rewrite values, or take back lost keys yet, so the
reasons KeysMissing, ConfigurationInvalid, PlainDataLeft, RotatingKey, WaitingForBackup, and OldKeysLeft do not
occur yet, and a control plane that an earlier release of the operator created stays False with the reason
LoadingConfiguration.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanestatusencryption">encryption</a></b></td>
        <td>object</td>
        <td>
          Encryption is the state of the encryption of the data in etcd: the names of the keys, when the next rotation is
due, and what the last check of the values found. The operator does not rotate keys yet and does not write
nextRotationTime.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>etcdClientCertificateExpirationTime</b></td>
        <td>string</td>
        <td>
          EtcdClientCertificateExpirationTime is the end of the validity of the etcd client certificate of the API server,
in the Secret NAME-apiserver-etcd-client. The operator replaces the certificate before then. It is absent while
the Secret holds no certificate that can be read, and stays, in the past, after the certificate has expired.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#controlplanestatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the control plane at least once. Its fields are never cleared.<br/>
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
          Version is the version that the control plane is at, such as v1.37.0: the last version that the API server
answered with at /version while every replica of the three components ran it and the workload cluster was told
it. It is absent until that has happened for the first time.<br/>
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


### ControlPlane.status.encryption
<sup><sup>[↩ Parent](#controlplanestatus)</sup></sup>



Encryption is the state of the encryption of the data in etcd: the names of the keys, when the next rotation is
due, and what the last check of the values found. The operator does not rotate keys yet and does not write
nextRotationTime.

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
        <td><b>keysInUse</b></td>
        <td>[]string</td>
        <td>
          KeysInUse are the names of the keys that values in etcd or backups may still need: the write key, and every
read key that is not retired.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>lastCheckTime</b></td>
        <td>string</td>
        <td>
          LastCheckTime is when the last check of the values in etcd ended. It is absent until the first check has ended.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>nextRotationTime</b></td>
        <td>string</td>
        <td>
          NextRotationTime is when the next rotation of the write key is due. It is absent while there is no write key.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>plainDataServed</b></td>
        <td>boolean</td>
        <td>
          PlainDataServed is true while a replica of the API server serves plain data, and false otherwise.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readKeys</b></td>
        <td>[]string</td>
        <td>
          ReadKeys are the names of the other keys that every replica has loaded, in the order of the configuration.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>staleValues</b></td>
        <td>integer</td>
        <td>
          StaleValues is the number of values that the last check found that were not written with the write key. It is
absent until the first check has ended.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>writeKey</b></td>
        <td>string</td>
        <td>
          WriteKey is the name of the key that every replica of the API server writes with. It is absent while a replica
writes plain data.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### ControlPlane.status.initialization
<sup><sup>[↩ Parent](#controlplanestatus)</sup></sup>



Initialization records what has happened to the control plane at least once. Its fields are never cleared.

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






EtcdNodeDeployment keeps the EtcdNode objects of an Etcd object at their number and template, through
EtcdNodeSets. Only the operator creates its objects.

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
          EtcdNodeDeploymentSpec is the number and the template of the EtcdNode objects of an Etcd object, as the operator
sets them.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeDeploymentStatus is the state of the EtcdNode objects of an Etcd object as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec
<sup><sup>[↩ Parent](#etcdnodedeployment)</sup></sup>



EtcdNodeDeploymentSpec is the number and the template of the EtcdNode objects of an Etcd object, as the operator
sets them.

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
          AsFirstNode is whether the EtcdNode that is created is the first member of a cluster, which starts the cluster.
It is outside the template, so that the template, and with it the EtcdNodeSet, stays the same when it changes.
Absent means false.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of members.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revisionHistoryLimit</b></td>
        <td>integer</td>
        <td>
          RevisionHistoryLimit is the number of old EtcdNodeSets without EtcdNode objects that are kept. Unset, or
2147483647, keeps all of them.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template describes the EtcdNode objects. A change of it replaces the members, one at a time.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template
<sup><sup>[↩ Parent](#etcdnodedeploymentspec)</sup></sup>



Template describes the EtcdNode objects. A change of it replaces the members, one at a time.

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
          Spec is the specification of the EtcdNode objects.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplate)</sup></sup>



Spec is the specification of the EtcdNode objects.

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
          CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef names the Service of the etcd cluster through which clients reach its members.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version of etcd that the member runs.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef names the key that holds the private key of the client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of the containerDisk that the virtual machine of the member boots from. It is
empty when imagePersistentVolumeClaimRef names a claim.<br/>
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
          ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodedeploymentspectemplatespecvirtualmachine">virtualMachine</a></b></td>
        <td>object</td>
        <td>
          VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0: memory must be a whole number of bytes</li><li>!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0: memory must be at least 2Gi</li>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.spec.template.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.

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



CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.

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



ServiceRef names the Service of the etcd cluster through which clients reach its members.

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



SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.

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



SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.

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



ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.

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



ClientPrivateKeyRef names the key that holds the private key of the client certificate.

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
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi. The disk is never
expanded: a change replaces the members with new ones that have disks of the new size.<br/>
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



ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.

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



LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.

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


### EtcdNodeDeployment.spec.template.spec.virtualMachine
<sup><sup>[↩ Parent](#etcdnodedeploymentspectemplatespec)</sup></sup>



VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.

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
        <td><b>cpus</b></td>
        <td>integer</td>
        <td>
          CPUs is the number of virtual CPUs that the guest has. At least 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memory</b></td>
        <td>int or string</td>
        <td>
          Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
of bytes, at least 2Gi.<br/>
          <br/>
            <i>Default</i>: "2Gi"<br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeDeployment.status
<sup><sup>[↩ Parent](#etcdnodedeployment)</sup></sup>



EtcdNodeDeploymentStatus is the state of the EtcdNode objects of an Etcd object as the operator last saw it.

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
          AvailableReplicas is the number of members of all EtcdNodeSets that are available, which is the number that are
ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>collisionCount</b></td>
        <td>integer</td>
        <td>
          CollisionCount counts the collisions of the hash of the template, which the name of a new EtcdNodeSet is made
of. It is part of the hash, so that the next EtcdNodeSet gets another name.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration is the generation of the EtcdNodeDeployment that the status was computed for.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of members of all EtcdNodeSets that are ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the sum of status.replicas of all EtcdNodeSets.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>revision</b></td>
        <td>integer</td>
        <td>
          Revision is the revision of the EtcdNodeSet of the template.<br/>
          <br/>
            <i>Format</i>: int64<br/>
            <i>Default</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>unavailableReplicas</b></td>
        <td>integer</td>
        <td>
          UnavailableReplicas is the number of members that the EtcdNodeSets want and that are not available.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>updatedReplicas</b></td>
        <td>integer</td>
        <td>
          UpdatedReplicas is status.replicas of the EtcdNodeSet of the template.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## EtcdNode
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






EtcdNode is one member of the etcd cluster of an Etcd object: a virtual machine that runs etcd. Only the operator
creates its objects; read them to see how one member is doing.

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
          EtcdNodeSpec is the member that the operator wants. The kind is internal: only the operator creates its objects,
one for each member of an etcd cluster, from the spec of the Etcd object.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeStatus is the state of the member as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec
<sup><sup>[↩ Parent](#etcdnode)</sup></sup>



EtcdNodeSpec is the member that the operator wants. The kind is internal: only the operator creates its objects,
one for each member of an etcd cluster, from the spec of the Etcd object.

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
          CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef names the Service of the etcd cluster through which clients reach its members.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version of etcd that the member runs.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef names the key that holds the private key of the client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of the containerDisk that the virtual machine of the member boots from. It is
empty when imagePersistentVolumeClaimRef names a claim.<br/>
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
          ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodespecvirtualmachine">virtualMachine</a></b></td>
        <td>object</td>
        <td>
          VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0: memory must be a whole number of bytes</li><li>!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0: memory must be at least 2Gi</li>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.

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



CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.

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



ServiceRef names the Service of the etcd cluster through which clients reach its members.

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



SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.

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



SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.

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



ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.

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



ClientPrivateKeyRef names the key that holds the private key of the client certificate.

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
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi. The disk is never
expanded: a change replaces the members with new ones that have disks of the new size.<br/>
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



ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.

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



LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.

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


### EtcdNode.spec.virtualMachine
<sup><sup>[↩ Parent](#etcdnodespec)</sup></sup>



VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.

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
        <td><b>cpus</b></td>
        <td>integer</td>
        <td>
          CPUs is the number of virtual CPUs that the guest has. At least 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memory</b></td>
        <td>int or string</td>
        <td>
          Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
of bytes, at least 2Gi.<br/>
          <br/>
            <i>Default</i>: "2Gi"<br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNode.status
<sup><sup>[↩ Parent](#etcdnode)</sup></sup>



EtcdNodeStatus is the state of the member as the operator last saw it.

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
          Conditions are the conditions of the member. Ready is True, with the reason HealthCheckSucceeded, while the etcd
of the member answers a health check and votes in the cluster, and False otherwise, with the reason
HealthCheckFailed and the cause in its message. Provisioned is True once the member is set up, and False with
the reason ProvisioningFailed and the last error in its message while setting it up fails. MemberFinalized is
True once the member has left the member list as it is removed. NameConflict is True while an object that the
operator would create for the member under its name exists and is not owned by the operator.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusdatadiskref">dataDiskRef</a></b></td>
        <td>object</td>
        <td>
          DataDiskRef names the PersistentVolumeClaim of the data disk of the member, data-MEMBER, where MEMBER is the
name of the member. It is absent when the member has no data disk.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the member at least once. Its fields are never cleared.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>installedCertificateNotAfter</b></td>
        <td>string</td>
        <td>
          InstalledCertificateNotAfter is the earlier end of the validity of the serving and the peer certificate that
were last installed in the virtual machine of the etcd node, recorded with installedCertificateSerial. For an
etcd node that etcdadm set up and whose certificates the operator has not replaced yet, it is the end of the
certificate that the etcd node presents.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>installedCertificateSerial</b></td>
        <td>string</td>
        <td>
          InstalledCertificateSerial is the serial number, in hexadecimal, of the serving certificate that was last
installed in the virtual machine of the etcd node. The operator installs the certificates of the Secret
member-tls-MEMBER, where MEMBER is the name of the member, whenever its serving certificate has another serial
number.<br/>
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
          PeerServiceRef names the Service of the member, which has the name of the member.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>phase</b></td>
        <td>enum</td>
        <td>
          Phase sums up the state of the member. Creating: the member is not set up yet. Provisioned: it is set up and not
ready yet. Running: it is ready. Error: it is not ready after it had been ready. Deleting: it is being removed.<br/>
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
          UserDataRef names the Secret that holds the cloud-init data of the virtual machine of the member.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodestatusvirtualmachineinstanceref">virtualMachineInstanceRef</a></b></td>
        <td>object</td>
        <td>
          VirtualMachineInstanceRef names the VirtualMachineInstance of the member.<br/>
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



DataDiskRef names the PersistentVolumeClaim of the data disk of the member, data-MEMBER, where MEMBER is the
name of the member. It is absent when the member has no data disk.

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



Initialization records what has happened to the member at least once. Its fields are never cleared.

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



PeerServiceRef names the Service of the member, which has the name of the member.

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



UserDataRef names the Secret that holds the cloud-init data of the virtual machine of the member.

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



VirtualMachineInstanceRef names the VirtualMachineInstance of the member.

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






EtcdNodeSet keeps a number of EtcdNode objects of one template. Only the operator creates its objects.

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
          EtcdNodeSetSpec is the number and the template of the EtcdNode objects of one EtcdNodeSet.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdNodeSetStatus is the state of the EtcdNode objects of one EtcdNodeSet as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec
<sup><sup>[↩ Parent](#etcdnodeset)</sup></sup>



EtcdNodeSetSpec is the number and the template of the EtcdNode objects of one EtcdNodeSet.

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
          AsFirstNode is whether the EtcdNode that is created is the first member of a cluster, which starts the cluster.
It is outside the template, so that the template, and with it the EtcdNodeSet, stays the same when it changes.
Absent means false.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of EtcdNode objects that the set wants.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplate">template</a></b></td>
        <td>object</td>
        <td>
          Template describes the EtcdNode objects that are created when there are fewer than replicas.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template
<sup><sup>[↩ Parent](#etcdnodesetspec)</sup></sup>



Template describes the EtcdNode objects that are created when there are fewer than replicas.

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
          Spec is the specification of the EtcdNode objects.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec
<sup><sup>[↩ Parent](#etcdnodesetspectemplate)</sup></sup>



Spec is the specification of the EtcdNode objects.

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
          CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespeccaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef names the Service of the etcd cluster through which clients reach its members.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecsshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecsshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version of etcd that the member runs.<br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef names the key that holds the private key of the client certificate.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>containerDiskImage</b></td>
        <td>string</td>
        <td>
          ContainerDiskImage is the reference of the containerDisk that the virtual machine of the member boots from. It is
empty when imagePersistentVolumeClaimRef names a claim.<br/>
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
          ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdnodesetspectemplatespecvirtualmachine">virtualMachine</a></b></td>
        <td>object</td>
        <td>
          VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0: memory must be a whole number of bytes</li><li>!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0: memory must be at least 2Gi</li>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.spec.template.spec.caCertificateRef
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



CACertificateRef names the key that holds the certificate of the certificate authority of the cluster.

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



CAPrivateKeyRef names the key that holds the private key of the certificate authority, with which the operator
signs the certificates of the member.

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



ServiceRef names the Service of the etcd cluster through which clients reach its members.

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



SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machine.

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



SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef.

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



ClientCertificateRef names the key that holds the client certificate with which the operator connects to etcd.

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



ClientPrivateKeyRef names the key that holds the private key of the client certificate.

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
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi. The disk is never
expanded: a change replaces the members with new ones that have disks of the new size.<br/>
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



ImagePersistentVolumeClaimRef names the PersistentVolumeClaim that holds the disk image that the virtual machine
of the member boots from a copy of. It is empty when containerDiskImage is set.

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



LoginPasswordSecretKeySelector selects the key of a Secret that holds the password with which the user
kubernetesimal can log in on the console of the virtual machine.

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


### EtcdNodeSet.spec.template.spec.virtualMachine
<sup><sup>[↩ Parent](#etcdnodesetspectemplatespec)</sup></sup>



VirtualMachine is the size of the virtual machine of the member. Without it, the virtual machine has one virtual
CPU and 2Gi of memory.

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
        <td><b>cpus</b></td>
        <td>integer</td>
        <td>
          CPUs is the number of virtual CPUs that the guest has. At least 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memory</b></td>
        <td>int or string</td>
        <td>
          Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
of bytes, at least 2Gi.<br/>
          <br/>
            <i>Default</i>: "2Gi"<br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### EtcdNodeSet.status
<sup><sup>[↩ Parent](#etcdnodeset)</sup></sup>



EtcdNodeSetStatus is the state of the EtcdNode objects of one EtcdNodeSet as the operator last saw it.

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
          ActiveReplicas is the number of EtcdNode objects of the set that are not being deleted.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>availableReplicas</b></td>
        <td>integer</td>
        <td>
          AvailableReplicas is the same as readyReplicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration is the generation of the EtcdNodeSet that the status was computed for.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of those EtcdNode objects that are ready, with the phase Running.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas repeats spec.replicas.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Minimum</i>: 0<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>

## Etcd
<sup><sup>[↩ Parent](#kubernetesimalkkohtakaorgv1alpha1 )</sup></sup>






Etcd is an etcd cluster whose members run in virtual machines. The operator creates the members, the certificates
of the cluster, and a Service through which clients reach it. A ControlPlane object names one as the store of its
API server.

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
          EtcdSpec is the etcd cluster that you want: its version, its number of members, and the virtual machines that run
them.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatus">status</a></b></td>
        <td>object</td>
        <td>
          EtcdStatus is the state of the etcd cluster as the operator last saw it. The operator writes it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec
<sup><sup>[↩ Parent](#etcd)</sup></sup>



EtcdSpec is the etcd cluster that you want: its version, its number of members, and the virtual machines that run
them.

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
          BootImage is the disk image that the virtual machines of the members boot from: a containerDisk or a
PersistentVolumeClaim. It is required. A change of the image replaces every member with a new one, one at a time.
An object that an earlier release created with imagePersistentVolumeClaimRef, the field that came before it and
is gone, has no boot image after the upgrade: the operator keeps its members as they are until this field is
set. Setting persistentVolumeClaim to the name of the claim that imagePersistentVolumeClaimRef named replaces no
member.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>enum</td>
        <td>
          Version is the version of etcd that the members run, in the form MAJOR.MINOR.PATCH. It must be one of the
versions listed here: the operator knows the checksum of their release archives and installs no other. An object
that an earlier version of the operator accepted may keep a version that is not listed, but the operator then
sets up no new member for it. A change replaces every member with a new one of the new version, one at a time.
A change is judged against status.version, the version that the cluster is at: it may change the patch version,
or go to the next minor version once every member runs at least 3.5.32 before 3.6, or 3.6.11 before 3.7. A change
that lowers the minor version, skips one, or comes from below those patch versions is rejected, and so is a
change of the minor version while status.version is not set yet. While an update to the next minor version is in
progress, a change back to the minor version of status.version is accepted. It is required and has no default.
Earlier releases gave an object without it the version 3.5.1, which that object keeps.<br/>
          <br/>
            <i>Enum</i>: 3.5.0, 3.5.1, 3.5.2, 3.5.3, 3.5.4, 3.5.5, 3.5.6, 3.5.7, 3.5.8, 3.5.9, 3.5.10, 3.5.11, 3.5.12, 3.5.13, 3.5.14, 3.5.15, 3.5.16, 3.5.17, 3.5.18, 3.5.19, 3.5.20, 3.5.21, 3.5.22, 3.5.23, 3.5.24, 3.5.25, 3.5.26, 3.5.27, 3.5.28, 3.5.29, 3.5.30, 3.5.31, 3.5.32, 3.5.33, 3.5.34, 3.5.35, 3.5.36, 3.5.37, 3.6.0, 3.6.1, 3.6.2, 3.6.3, 3.6.4, 3.6.5, 3.6.6, 3.6.7, 3.6.8, 3.6.9, 3.6.10, 3.6.11, 3.6.12, 3.6.13, 3.6.14, 3.6.15, 3.6.16, 3.6.17, 3.6.18, 3.7.0, 3.7.1, 3.7.2, 3.7.3, 3.7.4, 3.7.5<br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#etcdspecdatadisk">dataDisk</a></b></td>
        <td>object</td>
        <td>
          DataDisk gives each member a disk of its own for its data: the PersistentVolumeClaim data-MEMBER, where MEMBER is
the name of the member. It outlives the virtual machine, so that a member whose virtual machine is deleted or
fails comes back with its data. Without it, the data of a member is on the boot disk of its virtual machine and
is lost with it. Setting it, removing it, or changing it replaces every member, one at a time.<br/>
          <br/>
            <i>Validations</i>:<li>quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0: spec.dataDisk.size must be at least 1Gi</li>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecloginpasswordsecretkeyselector">loginPasswordSecretKeySelector</a></b></td>
        <td>object</td>
        <td>
          LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
it, no user of a member has a password. While the Secret or the key does not exist, no member is created. A
change of this field replaces every member, one at a time.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of members of the etcd cluster. When it grows, the operator adds members one at a time,
each after the one before is ready. When it shrinks, the operator removes members one at a time.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdspecvirtualmachine">virtualMachine</a></b></td>
        <td>object</td>
        <td>
          VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory.
Without it, a member has one virtual CPU and 2Gi of memory, which is also the smallest size. A change of the
size replaces every member, one at a time, and needs room in the management cluster for one more virtual machine
of the new size. Writing the default size out, or removing it when it is the default size, replaces no member.<br/>
          <br/>
            <i>Validations</i>:<li>!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0: memory must be a whole number of bytes</li><li>!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0: memory must be at least 2Gi</li>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.spec.bootImage
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



BootImage is the disk image that the virtual machines of the members boot from: a containerDisk or a
PersistentVolumeClaim. It is required. A change of the image replaces every member with a new one, one at a time.
An object that an earlier release created with imagePersistentVolumeClaimRef, the field that came before it and
is gone, has no boot image after the upgrade: the operator keeps its members as they are until this field is
set. Setting persistentVolumeClaim to the name of the claim that imagePersistentVolumeClaimRef named replaces no
member.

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



DataDisk gives each member a disk of its own for its data: the PersistentVolumeClaim data-MEMBER, where MEMBER is
the name of the member. It outlives the virtual machine, so that a member whose virtual machine is deleted or
fails comes back with its data. Without it, the data of a member is on the boot disk of its virtual machine and
is lost with it. Setting it, removing it, or changing it replaces every member, one at a time.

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
          Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi. The disk is never
expanded: a change replaces the members with new ones that have disks of the new size.<br/>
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


### Etcd.spec.loginPasswordSecretKeySelector
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



LoginPasswordSecretKeySelector selects a key of a Secret in the same namespace that holds a password. The user
kubernetesimal can log in with it on the console of the virtual machine of a member, but not over SSH. Without
it, no user of a member has a password. While the Secret or the key does not exist, no member is created. A
change of this field replaces every member, one at a time.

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


### Etcd.spec.virtualMachine
<sup><sup>[↩ Parent](#etcdspec)</sup></sup>



VirtualMachine is the size of the virtual machine of each member: the number of virtual CPUs and the memory.
Without it, a member has one virtual CPU and 2Gi of memory, which is also the smallest size. A change of the
size replaces every member, one at a time, and needs room in the management cluster for one more virtual machine
of the new size. Writing the default size out, or removing it when it is the default size, replaces no member.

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
        <td><b>cpus</b></td>
        <td>integer</td>
        <td>
          CPUs is the number of virtual CPUs that the guest has. At least 1.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 1<br/>
            <i>Minimum</i>: 1<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>memory</b></td>
        <td>int or string</td>
        <td>
          Memory is the memory of the guest, which the management cluster reserves for the virtual machine. A whole number
of bytes, at least 2Gi.<br/>
          <br/>
            <i>Default</i>: "2Gi"<br/>
            <i>Pattern</i>: <code>^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$</code><br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status
<sup><sup>[↩ Parent](#etcd)</sup></sup>



EtcdStatus is the state of the etcd cluster as the operator last saw it. The operator writes it.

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
          CACertificateRef names the key that holds the certificate of the certificate authority of the cluster, in the
Secret ca-NAME, where NAME is the name of the Etcd object. Clients verify the members with it.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuscaprivatekeyref">caPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          CAPrivateKeyRef names the key that holds the private key of the certificate authority, in the Secret ca-NAME.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>certificatesExpirationTime</b></td>
        <td>string</td>
        <td>
          CertificatesExpirationTime is the earliest end of the validity among the certificates that the operator replaces
and reports: the client certificate, and the serving and the peer certificate that each member that is set up
uses. The operator replaces each of them before then. It is absent while there is none, and stays, in the
past, after a certificate has expired. It does not count the authority, which is not replaced.<br/>
          <br/>
            <i>Format</i>: date-time<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusclientcertificateref">clientCertificateRef</a></b></td>
        <td>object</td>
        <td>
          ClientCertificateRef names the key that holds the client certificate, in the Secret api-client-NAME. The
members accept only clients with a certificate of the authority, such as this one. The operator replaces it
before it expires, under the same name.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusclientprivatekeyref">clientPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          ClientPrivateKeyRef names the key that holds the private key of the client certificate, in the Secret
api-client-NAME.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusconditionsindex">conditions</a></b></td>
        <td>[]object</td>
        <td>
          Conditions are the conditions of the etcd cluster. Ready is True while etcd answers a health check through the
Service, with the reason HealthCheckSucceeded, and False otherwise, with the reason HealthCheckFailed and the
cause in its message. MembersHealthy is True while the member list of etcd and the members that the operator runs
are the same and each member answers; otherwise it is False with the reason MemberListUnavailable,
MemberUnexpected, MemberNotAnswering, or MemberMissing, and its message names the member. NameConflict exists
once an object that the operator would create under its name was found and not owned by the operator: True with
the reason ObjectNotOwned and the object in its message while it is there, then False with the reason NoConflict.
VersionUpToDate is True with the reason UpToDate when every member runs spec.version and etcd reports the cluster
version of its minor version. Otherwise it is False with the reason ClusterVersionHigher when etcd reports a
higher minor version than spec.version, MembersOfAnotherVersion while a member runs another version, or
ClusterVersionNotReported while etcd does not report the cluster version of the minor version of spec.version.
CertificatesUpToDate exists once the client certificate does: True with the reason UpToDate, and False with
the reason ClientCertificateOverdue or MemberCertificatesOverdue while a certificate that the operator replaces
is still in use an hour after it became due, or a twelfth of the validity when that is less. Its message names
the certificates and the earliest end of their validity; the cause is in the log of the operator.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusendpointsliceref">endpointSliceRef</a></b></td>
        <td>object</td>
        <td>
          EndpointSliceRef names the EndpointSlice of the Service of serviceRef, which lists the addresses of the ready
members.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusinitialization">initialization</a></b></td>
        <td>object</td>
        <td>
          Initialization records what has happened to the etcd cluster at least once. Its fields are never cleared.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>observedGeneration</b></td>
        <td>integer</td>
        <td>
          ObservedGeneration is not set.<br/>
          <br/>
            <i>Format</i>: int64<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuspeercertificateref">peerCertificateRef</a></b></td>
        <td>object</td>
        <td>
          PeerCertificateRef names the key of a certificate in the Secret peer-NAME. Nothing uses it: each member has
certificates of its own.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatuspeerprivatekeyref">peerPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          PeerPrivateKeyRef names the key of the private key in the Secret peer-NAME. Nothing uses it.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>phase</b></td>
        <td>enum</td>
        <td>
          Phase sums up the state of the etcd cluster. Creating: the cluster has not reached spec.replicas ready members,
and has not failed after it was ready; this is also the phase while a ready cluster is resized or its members are
replaced. Running: the condition Ready is True and spec.replicas members are ready. Error: the condition Ready is
False, and the cluster was ready before or has spec.replicas ready members. Deleting: the object is being
deleted.<br/>
          <br/>
            <i>Enum</i>: Creating, Running, Deleting, Error<br/>
            <i>Default</i>: "Creating"<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of members that are ready: their etcd answers a health check, and they vote in the
cluster.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas repeats spec.replicas. It does not count the members that exist; readyReplicas counts those that are
ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
            <i>Default</i>: 0<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatusserviceref">serviceRef</a></b></td>
        <td>object</td>
        <td>
          ServiceRef names the Service through which clients reach the ready members on port 2379. It has the name of the
Etcd object.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatussshprivatekeyref">sshPrivateKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machines of the members, in the Secret ssh-keypair-NAME.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#etcdstatussshpublickeyref">sshPublicKeyRef</a></b></td>
        <td>object</td>
        <td>
          SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef, in the Secret
ssh-keypair-NAME.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>version</b></td>
        <td>string</td>
        <td>
          Version is the version that the cluster is at: the lowest version that a member runs, counting every member
from its creation until its virtual machine is deleted. The operator writes it only while etcd reports the
cluster version of the minor version of that lowest version, and keeps it as it is otherwise. It is absent until
it is written for the first time. A change of spec.version is judged against it.<br/>
          <br/>
            <i>Pattern</i>: <code>^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$</code><br/>
            <i>MaxLength</i>: 32<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### Etcd.status.caCertificateRef
<sup><sup>[↩ Parent](#etcdstatus)</sup></sup>



CACertificateRef names the key that holds the certificate of the certificate authority of the cluster, in the
Secret ca-NAME, where NAME is the name of the Etcd object. Clients verify the members with it.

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



CAPrivateKeyRef names the key that holds the private key of the certificate authority, in the Secret ca-NAME.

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



ClientCertificateRef names the key that holds the client certificate, in the Secret api-client-NAME. The
members accept only clients with a certificate of the authority, such as this one. The operator replaces it
before it expires, under the same name.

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



ClientPrivateKeyRef names the key that holds the private key of the client certificate, in the Secret
api-client-NAME.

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



EndpointSliceRef names the EndpointSlice of the Service of serviceRef, which lists the addresses of the ready
members.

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



Initialization records what has happened to the etcd cluster at least once. Its fields are never cleared.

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



PeerCertificateRef names the key of a certificate in the Secret peer-NAME. Nothing uses it: each member has
certificates of its own.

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



PeerPrivateKeyRef names the key of the private key in the Secret peer-NAME. Nothing uses it.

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



ServiceRef names the Service through which clients reach the ready members on port 2379. It has the name of the
Etcd object.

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



SSHPrivateKeyRef names the key that holds the SSH private key with which the operator logs in to the virtual
machines of the members, in the Secret ssh-keypair-NAME.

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



SSHPublicKeyRef names the key that holds the SSH public key of sshPrivateKeyRef, in the Secret
ssh-keypair-NAME.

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






NodePool is a group of worker nodes that run in virtual machines, boot from one image, and join the workload cluster
of a ControlPlane object with kubeadm. The operator drains a node before it removes it.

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
          NodePoolSpec is the node pool that you want: the cluster that its nodes join, their number, and the image that they
boot from.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#nodepoolstatus">status</a></b></td>
        <td>object</td>
        <td>
          NodePoolStatus is the state of the node pool as the operator last saw it. The operator writes it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### NodePool.spec
<sup><sup>[↩ Parent](#nodepool)</sup></sup>



NodePoolSpec is the node pool that you want: the cluster that its nodes join, their number, and the image that they
boot from.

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
          BootImage is the disk image that the virtual machines of the nodes boot from. The image must use cgroup v2 and
run containerd, and have kubelet and kubeadm of the version of the control plane. A node that fails this check
does not join, and is kept so that you can inspect it. A change replaces every node: the operator creates a new
node, waits until it is ready, and then drains and removes an old one.<br/>
          <br/>
            <i>Validations</i>:<li>[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1: exactly one of containerDisk and persistentVolumeClaim must be set</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b><a href="#nodepoolspeccontrolplaneref">controlPlaneRef</a></b></td>
        <td>object</td>
        <td>
          ControlPlaneRef names the ControlPlane object in the same namespace whose workload cluster the nodes join. While
that control plane is not available, the operator creates no node and removes no node that has joined. It cannot
be changed.<br/>
          <br/>
            <i>Validations</i>:<li>self == oldSelf: spec.controlPlaneRef cannot be changed</li>
        </td>
        <td>true</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of nodes. When it grows, the operator creates the missing nodes at once. When it shrinks,
the operator drains and removes nodes one at a time: first nodes that are not ready, then nodes from an older
boot image, then the newest. Zero removes every node and keeps the NodePool object.<br/>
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



BootImage is the disk image that the virtual machines of the nodes boot from. The image must use cgroup v2 and
run containerd, and have kubelet and kubeadm of the version of the control plane. A node that fails this check
does not join, and is kept so that you can inspect it. A change replaces every node: the operator creates a new
node, waits until it is ready, and then drains and removes an old one.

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



ControlPlaneRef names the ControlPlane object in the same namespace whose workload cluster the nodes join. While
that control plane is not available, the operator creates no node and removes no node that has joined. It cannot
be changed.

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



NodePoolStatus is the state of the node pool as the operator last saw it. The operator writes it.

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
          Conditions are the conditions of the node pool. Ready is True, with the reason NodesReady, when the control plane
is available, no node is being removed, and the pool has spec.replicas nodes, all ready. Otherwise it is False
with the reason ControlPlaneNotFound, ControlPlaneNotAvailable, WaitingForControlPlaneVersion, JoinFailed,
DrainBlocked, NodeNotReady, ScalingUp, or ScalingDown. BootImageUpToDate is True, with the reason NodesUpToDate,
when the pool has spec.replicas nodes and all of them boot from spec.bootImage and are ready. Otherwise it is
False with the reason PersistentVolumeClaimNotFound, ImageCheckFailed, WaitingForControlPlaneVersion,
DrainBlocked, NewNodeNotReady, or Replacing. WaitingForControlPlaneVersion says that a node waits until the
control plane is at a version that accepts the kubelet and kubeadm of its image. The message of a
condition that is False names the node or the object. NameConflict exists once an object that the operator would
create under its name was found and not owned by the operator: True with the reason ObjectNotOwned and the object
in its message while it is there, then False with the reason NoConflict.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>readyReplicas</b></td>
        <td>integer</td>
        <td>
          ReadyReplicas is the number of those nodes that are ready: the node passed the check of its image, and its Node
object in the workload cluster is ready.<br/>
          <br/>
            <i>Format</i>: int32<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b>replicas</b></td>
        <td>integer</td>
        <td>
          Replicas is the number of nodes, without the nodes that are being removed.<br/>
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






WorkerNodeDeployment keeps the WorkerNode objects of a NodePool at their number and template, through
WorkerNodeSets. Only the operator creates its objects.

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
          WorkerNodeDeploymentSpec is the number and the template of the WorkerNode objects of a NodePool, as the operator
sets them. A change of the template replaces the WorkerNode objects with a surge of one, which is not configurable.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodedeploymentstatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeDeploymentStatus is the state of the WorkerNode objects of a NodePool as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeDeployment.spec
<sup><sup>[↩ Parent](#workernodedeployment)</sup></sup>



WorkerNodeDeploymentSpec is the number and the template of the WorkerNode objects of a NodePool, as the operator
sets them. A change of the template replaces the WorkerNode objects with a surge of one, which is not configurable.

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



WorkerNodeDeploymentStatus is the state of the WorkerNode objects of a NodePool as the operator last saw it.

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






WorkerNode is one node of a NodePool: a virtual machine that joins the workload cluster of a ControlPlane object.
Only the operator creates its objects; read them to see how one node is doing.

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
          WorkerNodeSpec is the node that the operator wants. The kind is internal: only the operator creates its objects, one
for each node of a NodePool.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodestatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeStatus is the state of the node as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNode.spec
<sup><sup>[↩ Parent](#workernode)</sup></sup>



WorkerNodeSpec is the node that the operator wants. The kind is internal: only the operator creates its objects, one
for each node of a NodePool.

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



WorkerNodeStatus is the state of the node as the operator last saw it.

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
          Conditions are the conditions of the node: Ready, ImageChecked, Joined, Draining, and NameConflict. Ready is True
while the node has passed the check of its image and its Node object in the workload cluster is ready; it is
False with the reason VMLost when its virtual machine is gone or has stopped, and the node is then removed.<br/>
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






WorkerNodeSet keeps a number of WorkerNode objects of one template. Only the operator creates its objects.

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
          WorkerNodeSetSpec is the number and the template of the WorkerNode objects of one WorkerNodeSet.<br/>
        </td>
        <td>false</td>
      </tr><tr>
        <td><b><a href="#workernodesetstatus">status</a></b></td>
        <td>object</td>
        <td>
          WorkerNodeSetStatus is the state of the WorkerNode objects of one WorkerNodeSet as the operator last saw it.<br/>
        </td>
        <td>false</td>
      </tr></tbody>
</table>


### WorkerNodeSet.spec
<sup><sup>[↩ Parent](#workernodeset)</sup></sup>



WorkerNodeSetSpec is the number and the template of the WorkerNode objects of one WorkerNodeSet.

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



WorkerNodeSetStatus is the state of the WorkerNode objects of one WorkerNodeSet as the operator last saw it.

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
