---
status: approved
---

# Control planes

## Purpose

A user describes the control plane of a Kubernetes cluster with one `ControlPlane` object that names an `Etcd`
object, and the operator runs kube-apiserver, kube-controller-manager, and kube-scheduler for it, creates their
credentials, publishes a kubeconfig for administrators, keeps the control plane at the described size, and removes it
again. This specification says what the user can rely on.

It is the specification of milestone M3 of the [roadmap](../../roadmap.md), whose goal is that `kubectl` reaches an
API server that the operator created. Milestone M4 revises it, so that a node can join the workload cluster: the
control plane accepts bootstrap tokens, signs the certificates of kubelets, gives nodes ranges of Pod addresses,
reaches kubelets, and publishes in the workload cluster what `kubeadm join` reads
([issue #512](https://github.com/kkohtaka/kubernetesimal/issues/512)). A second revision of M4 adds what a workload
cluster needs beyond nodes that join: the operator installs kube-proxy and cluster DNS in the workload cluster, and
runs a tunnel from the API server into it, so that the API server reaches Pods, Services, webhooks, and kubelets there
([issue #513](https://github.com/kkohtaka/kubernetesimal/issues/513)).

Milestone M5 revises it so that one object gives a cluster whose nodes become ready: a `ControlPlane` object says which
network plugin its workload cluster gets, and with `Cilium` the operator installs Cilium as an add-on, while with
`None` the user installs a plugin of their own, as before
([issue #675](https://github.com/kkohtaka/kubernetesimal/issues/675),
[ADR 0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)).

Milestone M6 revises it for upgrades of the operator: when the configuration that the operator writes for an add-on
changes, the Pods of that add-on are replaced, one node at a time, without anything done by the user
([issue #727](https://github.com/kkohtaka/kubernetesimal/issues/727),
[ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md)). What an upgrade of the operator as a whole does to
a cluster is in the [specification of upgrades](../upgrade/spec.md).

A second revision of M6 has the API server encrypt everything that it stores in the etcd cluster (encryption at
rest): the operator creates the keys, leads the replicas to them one step at a time, rewrites the data that is
there, checks that nothing plain is left, and rotates the key every 90 days by default, and at once when the user
asks for it. The keys are in a Secret of the management cluster, and every backup of the etcd cluster carries a
copy of them that only the holder of a recovery key of the user can read
([issue #794](https://github.com/kkohtaka/kubernetesimal/issues/794),
[ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md)). It comes before backups of etcd, which rely on it
([specification of backups](../backup/spec.md)).

A revision for the full conformance suite makes a `hostPort` of a Pod reachable in a workload cluster with `Cilium`:
the operator has Cilium chain the CNI plugin `portmap`, and kube-proxy stays as it is
([issue #850](https://github.com/kkohtaka/kubernetesimal/issues/850),
[ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md)).

A third revision of M6 lets the Kubernetes version of a control plane change: `spec.version` can be raised by one
minor version, the operator moves the API server first, then the controller manager and the scheduler, then what
carries the version in the workload cluster, and the status says how far a change is and when it does not go on
([issue #739](https://github.com/kkohtaka/kubernetesimal/issues/739)). What an upgrade of the Kubernetes version of
a whole cluster is, with its nodes, is in the [specification of upgrades](../upgrade/spec.md).

Milestone M7 revises it so that a control plane is reached from outside the management cluster: a user gives a
`ControlPlane` object an external endpoint when the object is created, a name or an address that the user owns, and
the operator exposes the API server and the tunnel with a Service of the type `LoadBalancer`, puts the endpoint into
the serving certificate, into the administrator's kubeconfig, and into everything that a node reads, and writes
where the Service `kubernetes` of the workload cluster points. Nothing that a node gets then names the management
cluster, so a machine outside of it can join, and the endpoint can stay the same when the cluster later comes to
host itself. A control plane without an external endpoint is as before
([issue #916](https://github.com/kkohtaka/kubernetesimal/issues/916),
[ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md)). How a machine joins is in
the [specification of machines](../machine/spec.md).

## Scope

The `ControlPlane` kind of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can
observe as a result of creating, changing, and deleting one: its specification and status, the Secrets and the Service
that belong to it, the Kubernetes API that its API server serves, and the objects that the operator writes into the
workload cluster.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster** is
the cluster whose control plane a `ControlPlane` object describes.

### Out of scope

- **Nodes themselves.** This specification says what a control plane offers a node that joins, not how a node comes
  to exist. Creating the virtual machines of nodes, creating the bootstrap token that a node joins with, and running
  `kubeadm join` belong to the [specification of node pools](../nodepool/spec.md).
- **A network plugin other than Cilium.** With `spec.network.plugin` set to `None`, the user installs a plugin in the
  workload cluster, and what it must do is a precondition under
  [What a workload cluster needs from its environment](#what-a-workload-cluster-needs-from-its-environment). Until one
  is installed, a node that joins does not become ready, and a Pod that is created in the workload cluster is never
  run. No test of this specification runs a cluster with a plugin of the user's (decision 87 of the
  [plan](plan.md#decisions)).
- **Cilium in place of kube-proxy, and the parts of Cilium that are switched off.** Cilium runs next to the kube-proxy
  of CP-160, without Envoy, Hubble, encryption, or BGP. [ADR
  0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md) says what a revision that replaces
  kube-proxy would have to change.
- **The objects that run the components.** The components run as Pods in the management cluster
  ([ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md)). The kinds, names, labels, and
  contents of the objects that run them are how the operator is built, not an interface. They may change, and a later
  form of the control plane may not have them at all.
- **Other ways of reaching the API server from outside the management cluster than CP-275 to CP-287.** A Service of
  the type `NodePort`, an external port other than 6443 for the API server or 8132 for the tunnel, an endpoint that
  is added to a control plane that was created without one, and an endpoint that is changed are not offered
  ([ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md) says what each would
  take). The operator installs no implementation of load balancers, reserves no address, and creates no DNS record:
  they are preconditions of the [Background](#what-a-control-plane-needs-from-its-environment).
- **Moving a control plane into the cluster that it serves, and back** (stage 2 of
  [#403](https://github.com/kkohtaka/kubernetesimal/issues/403), M8). This specification keeps what ADR 0025 says has
  to stay the same across such a move. How the control plane moves, and who moves the name or the address of the
  endpoint, is decided in a record before M8.
- **Lowering the Kubernetes version by a minor version, and raising it by more than one.** Both are rejected
  (CP-260, CP-261). Kubernetes documents neither a downgrade nor an upgrade that skips a minor version.
- **The nodes during a change of the version.** The [specification of node pools](../nodepool/spec.md) says which
  nodes join a control plane of which version, and the [specification of upgrades](../upgrade/spec.md) says what an
  upgrade of a whole cluster does.
- **Renewing anything but the administrator's certificate.** The authorities and the certificates of the components
  are not renewed. Their rotation is not part of M6: the owner moved it to a later milestone
  ([issue #724](https://github.com/kkohtaka/kubernetesimal/issues/724)).
- **The `Etcd` object.** The user creates it, or a `Cluster` object does, as the
  [specification of clusters](../cluster/spec.md) says. See the [specification of etcd clusters](../etcd/spec.md).
- **Cluster API.** Nothing of Cluster API is installed, imported, or required. The names of the fields and of the
  Secrets follow its control plane contract where they say the same thing
  ([ADR 0007](../../adr/0007-cluster-api-conformance.md)), and that is all.
- **Settings of the components.** Images, extra arguments, resources, feature gates, admission plugins, audit,
  authentication other than by client certificate, service account token, and
  bootstrap token, the size of the range of Pod addresses of a node, the signers and the validity of the certificates
  that the controller manager signs, the contents of the objects of CP-150 to CP-153, and a cluster domain other than
  `cluster.local` cannot be set. Nor can the add-ons be chosen or set, except whether Cilium is installed
  (`spec.network.plugin`): whether kube-proxy, CoreDNS, and the tunnel are installed, their versions, the mode of
  kube-proxy, the configuration of CoreDNS, the number of its replicas, the version and the configuration of Cilium,
  and the contents of the add-on objects are fixed.
- **Upgrading Cilium as an operation.** A release of the operator may bring another version of Cilium (CP-190), and
  the operator does not order such an upgrade with anything else. M6 specifies upgrades and their order.
- **Settings of the encryption of the data in etcd.** Every control plane is encrypted, for all resources, with
  `secretbox` and keys that the operator creates (CP-210 to CP-249). Whether it is encrypted, for which resources,
  with which provider, with a key service (`kms`), or with a key that the user supplies cannot be set, and the
  rotation of the key cannot be turned off. The operator does not defragment the members of etcd.
- **The data of an `Etcd` object without a control plane,** which nobody encrypts (CP-246), and the objects of an
  aggregated API server of the workload cluster, which stores them itself.
- **Installing the operator.** See the [installation specification](../install/spec.md).
- **Everything under [Known limitations](#known-limitations).**

## Background

### What a control plane needs from its environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified.

- `spec.etcdRef` names an `Etcd` object in the namespace of the `ControlPlane` object, and that etcd cluster runs a
  version of etcd that the Kubernetes version of `spec.version` supports.
- The images `kube-apiserver`, `kube-controller-manager`, and `kube-scheduler` of the registry `registry.k8s.io`
  exist with the tag of `spec.version`, and the nodes of the management cluster can pull them.
- Pods of the management cluster resolve the names of its Services and reach its Services and the cluster Service of
  the `Etcd` object.
- `spec.network.serviceCIDR` and `spec.network.podCIDR` do not overlap with the addresses of the Services, the Pods, and
  the nodes of the management cluster. CP-163 checks a part of this, the management addresses, and nothing more.
- **For a control plane with an external endpoint, a load balancer and an address that the user owns:**
  - The management cluster has an implementation of load balancers that gives a Service of the type `LoadBalancer`
    an IPv4 address and reports it in `status.loadBalancer.ingress[].ip` of the Service. The operator is tested with
    one, the one that the end-to-end tests install
    ([#925](https://github.com/kkohtaka/kubernetesimal/issues/925)); the experiment of
    [#909](https://github.com/kkohtaka/kubernetesimal/issues/909) used MetalLB `v0.15.2` in layer 2 mode.
  - When the host of the external endpoint is an address, the implementation gives the Service that address when
    `spec.loadBalancerIP` of the Service asks for it (CP-280), the address is one that the implementation may give,
    and nothing else has it: no other Service, and no other host of the network. The user reserves it before the
    `ControlPlane` object is created.
  - When the host is a DNS name, the user points the name at the address of the load balancer, which the Service
    `<name>-apiserver` shows and the condition of CP-286 names, and keeps it pointing there. The operator neither
    creates nor checks the record.
  - The address of the load balancer is reached on the ports 6443 and 8132 from every node of the workload cluster,
    the virtual machines of node pools among them, and from wherever the administrator's kubeconfig is used. It is
    outside `spec.network.serviceCIDR` and `spec.network.podCIDR`; CP-276 checks that for a host that is an address,
    and nothing checks it for the address behind a name.
- The images of the add-ons, as the table below lists them, exist, and the nodes of the management cluster can pull
  `proxy-server`.
- The Pod of the operator reaches the Pods of the API server at their own addresses on port 6443, and the cluster
  Service of the `Etcd` object (CP-214, CP-220). Until M6 it reached the API server through its Service only.
- The Pod of the operator resolves the internal name and reaches the Service `<name>-apiserver` at its cluster
  address, also when the Service is of the type `LoadBalancer` (CP-281). The operator does not need to resolve or to
  reach an external endpoint.
- The `kube-apiserver` of `spec.version` reloads a changed encryption configuration
  (`--encryption-provider-config-automatic-reload`) and reports the SHA-256 of the configuration that it has loaded
  in the metric `apiserver_encryption_config_controller_last_config_info`, as `v1.37.0` does. With a version that
  does not, no change of the encryption configuration is ever counted as loaded, and the condition `DataEncrypted`
  stays `False` with the reason `LoadingConfiguration`.
- The kubelets of the management cluster bring a changed Secret into the Pods that mount it, as they do by
  default.

### What a workload cluster needs from its environment

These are preconditions too. When one does not hold, the requirements of CP-162 and CP-174 do not apply, and the
behavior of the workload cluster is unspecified. The conditions of CP-180 still report what they see.

- **With `spec.network.plugin` set to `Cilium`, what Cilium needs of the nodes** (decision 85 of the
  [plan](plan.md#decisions)):
  - The nodes can pull the images of Cilium of the table below from `quay.io`.
  - Their kernel has what Cilium `1.20` asks for: Linux 5.10 or later, or an equivalent, with the options of eBPF,
    of VXLAN, and of the netfilter matches that the
    [system requirements of Cilium](https://docs.cilium.io/en/v1.20/operations/system_requirements/) list. The node
    image of the [node pools](../nodepool/spec.md) has them.
  - They have the memory and the disk for it. On nodes of 1 vCPU and 1.85 GiB of allocatable memory, Cilium left
    about 180 to 260 MiB less memory available than flannel, and its images took about 1.2 GB more of the disk
    ([ADR 0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)).
  - The network between the nodes carries the tunnel of Cilium, UDP port 8472, and its health checks, TCP port 4240
    and ICMP echo requests and replies.
  - No other network plugin runs on the nodes. Cilium removes the configuration of other plugins from
    `/etc/cni/net.d` of each node.
  - They have the CNI plugin `portmap` in `/opt/cni/bin`, in a version that supports version `1.0.0` of the CNI
    specification. The package `kubernetes-cni` of the Kubernetes project, which its package of the kubelet depends
    on, installs it, so the node image of the [node pools](../nodepool/spec.md) has it (`1.9.1`). On a node without
    it, no Pod starts except those on the network of the node, and nothing in the status of the `ControlPlane`
    object says so (see [Known limitations](#known-limitations)). A node of a node pool is checked for it before it
    joins, and does not join without it (NP-146).
- **With `spec.network.plugin` set to `None`, a network plugin that the user installs.** It gives each Pod an address
  from the range of its node (CP-114), lets Pods on different nodes reach each other by those addresses over a network
  that only routes the addresses of the nodes, and translates the source address of traffic from a Pod to an address
  outside `spec.network.podCIDR` into the address of the node. Before M5 the operator was tested with flannel `v0.29.0`
  with the backend `vxlan` and `Network` set to `spec.network.podCIDR` (decision 57 of the [plan](plan.md#decisions));
  no test of this revision installs a plugin of the user's (decision 87). flannel's backend `host-gw` does not work on
  the network of the virtual machines.
- **The nodes, for a control plane without an external endpoint.** Each node resolves the names of the Services of
  the management cluster with its own resolver, and reaches the Services and the Pods of the management cluster. The
  virtual machines of the [node pools](../nodepool/spec.md), on the Pod network of the management cluster, do. A
  machine outside the management cluster does not, and does not join such a control plane.
- **The nodes, for a control plane with an external endpoint.** Each node resolves the endpoint name with its own
  resolver, when it is a DNS name, and reaches the address of the endpoint on the ports 6443 and 8132. That is all
  that a node needs of the management cluster: it is not assumed to resolve the names of its Services, or to reach
  its Services or its Pods (CP-285). The virtual machines of node pools need the same as every other node: their
  resolver, which is the one of the management cluster, resolves the name, and the management cluster lets its Pods
  reach the address of the load balancer.
- **The nodes, for every control plane.** The nodes can pull the images of `kube-proxy`, `coredns`, and
  `proxy-agent` of the table below. Every node reaches every other node in both directions, at the address that its
  `Node` object reports. In a workload cluster whose nodes are both machines outside the management cluster and
  virtual machines of node pools this does not hold by itself, and nothing in the operator forbids such a cluster,
  checks it, or reports it (D7 of [#907](https://github.com/kkohtaka/kubernetesimal/issues/907), see
  [Known limitations](#known-limitations)).
- **The ranges.** `spec.network.serviceCIDR` and `spec.network.podCIDR` do not overlap each other (CP-111), nor the
  ranges of the management cluster, as the first list says. When they do, a workload cluster does not work at all: with
  an overlapping range of Services, cluster DNS takes the address of the management cluster's DNS, and the nodes stop
  resolving names.
- **What a user does not change in the workload cluster.** The add-on objects (CP-160, CP-161, CP-172, CP-173) are
  not changed or deleted for good: the operator writes them again (CP-190), and a change of a field that it writes
  lasts less than a minute. Restarting the Pods of an add-on, such as with `kubectl rollout restart`, is not such a
  change (CP-197). No second kube-proxy and no second cluster DNS runs, and with `Cilium` no second network
  plugin. No admission webhook with the
  `failurePolicy` `Fail` matches the Pods, DaemonSets, or ServiceAccounts of the namespace `kube-system`: the API
  server reaches every webhook of the workload cluster through the tunnel, so such a webhook keeps the agents of the
  tunnel from being created while no agent is connected.

The operator is tested with one Kubernetes version: the one in the tag of the node image that the end-to-end tests
boot, which is also the version of its kubelet and kubeadm (decision 43 of the [plan](plan.md#decisions)). Until the
end-to-end tests boot a node image, that version is `v1.37.0`, the version of the management cluster in the
end-to-end tests. Any other version of the form that CP-002 accepts is taken as it is: nothing checks that it exists,
that it is supported, or that the components of that version accept the arguments the operator gives them.

The operator is tested with one change of the minor version: from the latest patch version of the minor version
before the tested one for which this repository publishes a node image, to the tested version, which is `v1.36.8`
to `v1.37.0` today ([issue #722](https://github.com/kkohtaka/kubernetesimal/issues/722), D4 of
[#716](https://github.com/kkohtaka/kubernetesimal/issues/716)). The schema accepts more (CP-263), and every other
change is taken as it is, as every other version is. For a change of `spec.version`, the preconditions above hold
for the version that the control plane is at and for the new one: the images of both exist, and the etcd cluster
runs a version of etcd that both support.

The **versions of the add-ons** are these. Only kube-proxy follows `spec.version`, as CP-266 says. The others are
fixed by the release of the operator: they are the versions that go with the tested Kubernetes version, and a release
that changes one says so in its change file (decision 59 of the [plan](plan.md#decisions)). The images of Cilium are
pinned by digest.

| Add-on | Image | Version |
|---|---|---|
| kube-proxy | `registry.k8s.io/kube-proxy` | The version in the workload cluster (CP-266): `spec.version`, except while a change of it is in progress |
| CoreDNS | `registry.k8s.io/coredns/coredns` | `v1.14.6`, the one that kubeadm of the tested Kubernetes version installs |
| konnectivity server | `registry.k8s.io/kas-network-proxy/proxy-server` | `v0.37.3` |
| konnectivity agent | `registry.k8s.io/kas-network-proxy/proxy-agent` | `v0.37.3` |
| Cilium agent, only with `Cilium` | `quay.io/cilium/cilium` | `v1.20.6`, `sha256:1c74d06a0214bb81b427a4b1f975834664348aad8519b0a1b070b90a0db6fee7` |
| Cilium operator, only with `Cilium` | `quay.io/cilium/operator-generic` | `v1.20.6`, `sha256:f921e4fa5085f5b9f4d58778e41abe523c67ddc06903968c28554506fb37ad6c` |

**Cilium** comes from its chart of the same version, `cilium-1.20.6.tgz` with the SHA-256 checksum
`f7039072dc5b78e038aa6327deb37f6e74f9a0a659b9a2113e9616aab750d46a`, rendered with the values of
[the plan](plan.md#the-objects-of-cilium-cp-203-cp-207). Two rules hold for it that do not hold for the other add-ons:

- **A release of the operator moves Cilium by at most one minor version** from the previous release, because Cilium
  supports an upgrade and a rollback only between consecutive minor versions. Each release that moves it reads the
  upgrade notes of Cilium for that minor first, also for what they say about objects that users may have created,
  and the release before it pins the latest patch release of the minor version that it leaves (decisions 97 and 161
  of the [plan](plan.md#decisions)).
- **Its Kubernetes versions are checked by kubernetesimal, not by the range that Cilium tests.** Kubernetesimal moves
  to a new Kubernetes minor version when its own full conformance run
  ([ADR 0011](../../adr/0011-scheduled-conformance-run-on-a-self-hosted-runner.md)) passes with it and with this
  Cilium, also while that Kubernetes version is outside the versions that Cilium names as tested (decision 86 of the
  [plan](plan.md#decisions)). Cilium `1.20` names Kubernetes 1.33 to 1.36 as tested; the tested version of this
  specification, `v1.37.0`, is outside them.

### Terms

- A **control plane** is what one `ControlPlane` object describes. Its **components** are kube-apiserver (the **API
  server**), kube-controller-manager (the **controller manager**), and kube-scheduler (the **scheduler**).
- A **replica** of a component is one running instance of it. A replica is **ready** when the management cluster
  reports it as ready, which it does while the replica answers its own health check.
- A **version** is a Kubernetes version of the form of CP-002, `vMAJOR.MINOR.PATCH`. Its **minor version** is
  `MAJOR.MINOR`. A version is **higher** than another when its major version is higher, or, with the same major
  version, its minor version, or, with the same minor version, its patch version; **lower** is the reverse. The
  **next minor version** after `1.36` is `1.37`.
- A replica **runs** a version when its process is the component of that release of Kubernetes: a replica of the API
  server answers a request for `/version` at its own address with it as `gitVersion`, and a replica of any component
  runs the image of the component with the version as its tag.
- A replica **counts** for the order of CP-264 from the time it is created. A replica of the API server counts until
  it is gone, also while it is not ready and while it is stopping, as in CP-214. A replica of the controller manager
  or of the scheduler counts until it is asked to stop.
- The **version that the control plane is at** is `status.version` (CP-061): the last version that every replica of
  the three components ran together, with the workload cluster told so.
- The **version in the workload cluster** is the version that the operator writes into the workload cluster: the tag
  of the image of the DaemonSet `kube-proxy` (CP-160) and `kubernetesVersion` of the ConfigMap `kubeadm-config`
  (CP-151). CP-266 says when the operator changes it.
- A **change of the version** is an update of `spec.version` that CP-260 to CP-263 accept. It **is in progress**
  until it **is complete**: until the condition `VersionUpToDate` is `True` with an `observedGeneration` of the
  `metadata.generation` that the update gave the object (CP-267). The **parts** of a change are the API server, the
  controller manager and the scheduler together, and the version in the workload cluster.
- The **etcd cluster** of a control plane is the one of the `Etcd` object that `spec.etcdRef` names, and the **etcd
  authority** is the certificate authority of that object (ETCD-010).
- The **cluster authority** is the certificate authority in the Secret `<name>-ca`, and the **front proxy authority**
  the one in the Secret `<name>-proxy`.
- The **internal name** is `<name>-apiserver.<namespace>.svc`, the name of the Service of CP-050 in the management
  cluster, and the **internal endpoint** is that name on port 6443. Every control plane has both.
- The **external endpoint** is `spec.externalEndpoint`, and its **host** is `spec.externalEndpoint.host`: a DNS name
  or an IPv4 address that the user gives when the object is created (CP-275). A control plane **has an external
  endpoint** when the field is set, which never changes for an object (CP-277).
- The **endpoint** is `spec.controlPlaneEndpoint`, which the operator writes (CP-051), and the **endpoint name** is
  its host: the internal name for a control plane without an external endpoint, and the host of the external
  endpoint for one that has one. Its port is 6443 for both.
- The **address of the load balancer** is the first entry of `status.loadBalancer.ingress` of the Service
  `<name>-apiserver` whose `ip` is an IPv4 address. The **address of the endpoint** of a control plane with an
  external endpoint is the host, when the host is an address, whatever the Service reports, and the address of the
  load balancer, when the host is a DNS name.
- The **administrator's kubeconfig** is the kubeconfig in the Secret `<name>-kubeconfig`.
- The **objects with expected names** of a control plane are the objects that the operator creates under a name that
  is derived from the name of the `ControlPlane` object: the Secrets `<name>-ca`, `<name>-proxy`, `<name>-sa`,
  `<name>-apiserver-tls`, `<name>-front-proxy-client`, `<name>-apiserver-etcd-client`, `<name>-controller-manager`,
  `<name>-scheduler`, `<name>-apiserver-kubelet-client`, `<name>-konnectivity-server`, and `<name>-kubeconfig`, the
  Service `<name>-apiserver`, the Secret `encryption-config-<etcd>` of the etcd cluster (CP-210), and
  the objects that run the components, whatever their kinds and names are (see [Out of scope](#out-of-scope)).
- An object is **owned by the operator** when its `metadata.ownerReferences` has an entry with `controller: true` that
  names the `ControlPlane` object. That is the entry the operator sets when it creates the object. An object without
  such an entry, such as one that a user created, is not owned by the operator, whatever its labels or contents. The
  one exception is the Secret `encryption-config-<etcd>`: it is owned by the operator when the entry with
  `controller: true` names the `Etcd` object that `spec.etcdRef` names, by name and UID (CP-210).
- A **bootstrap token** is a Secret of the type `bootstrap.kubernetes.io/token` in the namespace `kube-system` of the
  workload cluster, named `bootstrap-token-<id>`, whose keys `token-id`, `token-secret`, `expiration`,
  `usage-bootstrap-authentication`, `usage-bootstrap-signing`, and `auth-extra-groups` mean what
  [Kubernetes defines](https://kubernetes.io/docs/reference/access-authn-authz/bootstrap-tokens/). `<id>` is six and
  the secret sixteen characters from `[a-z0-9]`, and the token is presented as `<id>.<secret>`. A bootstrap token is
  **expired** once its `expiration` has passed. One without `expiration` never expires. The operator creates no
  bootstrap token. Whoever creates one, such as the operator for a node pool, chooses its groups.
- The **joining group** is the group `system:bootstrappers:kubeadm:default-node-token`, the one that `kubeadm`
  gives the bootstrap tokens it creates. The objects of CP-150 to CP-153 give it what a node needs to join.
- A **node** is a `Node` object of the workload cluster. The **address of a node** is the first entry of
  `status.addresses` of the type `InternalIP`, or of the type `ExternalIP` when there is no `InternalIP`, or of the
  type `Hostname` when there is neither, and its **kubelet port** is `status.daemonEndpoints.kubeletEndpoint.Port`.
- The **tunnel** is konnectivity. A **konnectivity server** runs next to each replica of the API server, in the
  management cluster, and the API server sends to it every connection into the workload cluster. A **konnectivity
  agent**, or **agent**, runs on each node of the workload cluster, connects to the servers, and opens the connections
  that they ask for. An agent is **connected** to a server while it holds a connection that the server accepted.
- The **add-on objects** are the objects of the workload cluster that CP-160, CP-161, CP-172, and CP-173 describe,
  and, while `spec.network.plugin` is `Cilium`, the objects of Cilium (CP-203). A **retired add-on object** is an object
  that an earlier release of the operator wrote as an add-on object, or as an object for joining, and that the running
  release does not write, such as an object that a new version of Cilium no longer has (CP-208). The **objects of the
  control plane in the workload cluster** are the objects for joining (CP-150 to CP-153), the add-on objects, the
  retired add-on objects, and, for a control plane with an external endpoint, the EndpointSlice of CP-282.
- The **configuration** of an add-on is the data of the ConfigMap of the namespace `kube-system` of the workload
  cluster that its Pods read: `kube-proxy` for the DaemonSet `kube-proxy`, `coredns` for the Deployment `coredns`,
  `konnectivity-agent`, which holds the kubeconfig that an agent lists Leases with, for the DaemonSet
  `konnectivity-agent`, and, with `Cilium`, `cilium-config` for the DaemonSet `cilium` and the Deployment
  `cilium-operator`. A Pod **runs with** the configuration that the ConfigMap held when the containers of the Pod
  started.
- The **network plugin** of a control plane is the value of `spec.network.plugin`, `Cilium` or `None`. The **objects
  that Cilium creates** are the CustomResourceDefinitions of the API group `cilium.io` and the objects of their kinds,
  which the Cilium agents and the Cilium operator create while they run.
- The **encryption configuration** of a control plane is the value of the key `config.yaml` of the Secret
  `encryption-config-<etcd>`, where `<etcd>` is the name of the `Etcd` object (CP-210). It belongs to the etcd
  cluster, not to the `ControlPlane` object. It **serves plain data** while it has the provider `identity`. A replica of
  the API server **has loaded** a configuration when the hash that it reports in the metric
  `apiserver_encryption_config_controller_last_config_info` of its `/metrics`, read at the address of its Pod, is
  the SHA-256 of that `config.yaml`.
- An **encryption key** is a key of the `secretbox` provider that the operator created, and its **name** is the
  name that it has in the configuration (CP-211). The **write key** is the first key of the `secretbox` provider,
  once no provider stands before it, and the **read keys** are the other keys. The **creation time** of a key is
  the time in its name. A read key is **retired** once a check has shown that no value is written with it, and
  the **keys in use** are the keys of the configuration that are not retired (CP-233).
- A **value** of the workload cluster is the value of a key of the etcd cluster under `/registry/`, other than
  under `/registry/masterleases/`, `/registry/peerserverleases/`, and `/registry/ranges/`, where the API server
  keeps what is no object and does not encrypt it. A value is **written with** a key when it begins with
  `k8s:enc:secretbox:v1:<name of the key>:`, and **plain** when it does not begin with `k8s:enc:`.
- A **check** is a read of every value by the operator that sorts the values by what they were written with
  (CP-220). A **rewrite** is a pass over every object of the workload cluster that has the API server store again
  what was not written with the write key (CP-221).
- The **management addresses** are the address of the Pod of the operator, the address of the Service `kubernetes` of
  the namespace `default` of the management cluster, and the addresses of the name servers that the Pod of the
  operator uses.
- The **DNS address** is the tenth address of `spec.network.serviceCIDR` after the network address, such as `10.96.0.10`
  for `10.96.0.0/16`, the address that `clusterDNS` of CP-152 lists.

## Requirements

Unless a requirement says otherwise, "the control plane" is the one of a `ControlPlane` object named `<name>`, all
objects are in the namespace `<namespace>` of that object in the management cluster, and "the workload cluster" is
what the API server of that control plane serves.

### The API

- **CP-001**: A `ControlPlane` object that is created without `spec.replicas` gets one replica.
- **CP-002**: Creating or updating a `ControlPlane` object is rejected when `spec.version` is missing or is not of the
  form `vMAJOR.MINOR.PATCH`, such as `v1.37.0`. A version without the leading `v`, and one with a pre-release or build
  suffix, is rejected. The error names the field `spec.version`.
- **CP-003**: Creating or updating a `ControlPlane` object is rejected when `spec.replicas` is less than one. The
  error names the field `spec.replicas`.
- **CP-004**: Creating or updating a `ControlPlane` object is rejected when `spec.etcdRef.name` is missing or empty.
  The error names the field.
- **CP-005**: Creating or updating a `ControlPlane` object is rejected when `spec.network.serviceCIDR` is missing, or is
  not an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix, such as
  `10.96.0.0/16`. The error names the field `spec.network.serviceCIDR`.
- **CP-006**: Updating a `ControlPlane` object is rejected when it changes `spec.etcdRef` or
  `spec.network.serviceCIDR`. The error names the field that was changed. Until the revision of issue #739 it also
  rejected every change of `spec.version`; CP-260 to CP-263 now say which changes of it are rejected.
- **CP-007**: The default of CP-001 and the rejections of CP-002 to CP-006, of CP-008, and of CP-260 to CP-262 also
  apply while the operator is not running.
- **CP-008**: Creating a `ControlPlane` object is rejected when its name is longer than 53 characters, or is not made
  of lower-case letters, digits, and hyphens only, beginning with a letter and ending with a letter or a digit. The
  error says which of the two it is.

### Credentials

In CP-010 to CP-017, "valid for ten years" means that the certificate is valid from the time it was issued, or up to
five minutes before, until ten years later.

- **CP-010**: The operator creates the Secret `<name>-ca` of the type `kubernetes.io/tls`. Its `tls.crt` is a
  self-signed certificate authority that is valid for ten years, and its `tls.key` is the matching private key. No
  other `ControlPlane` object and no `Etcd` object has the same key.
- **CP-011**: The operator creates the Secret `<name>-proxy` of the type `kubernetes.io/tls`. Its `tls.crt` is a
  self-signed certificate authority that is valid for ten years, and its `tls.key` is the matching private key. The
  key is not the one of CP-010, and no other `ControlPlane` object and no `Etcd` object has it.
- **CP-012**: The operator creates the Secret `<name>-sa` of the type `Opaque`. Its `tls.key` is a private key in PEM
  format, and its `tls.crt` is the matching public key in PEM format. The Secret holds no certificate.
- **CP-013**: The operator creates the Secret `<name>-apiserver-tls` of the type `kubernetes.io/tls`. Its `tls.crt` is
  a certificate that is signed by the cluster authority, valid for ten years, and valid for server authentication
  under the names `<name>-apiserver`, `<name>-apiserver.<namespace>`, `<name>-apiserver.<namespace>.svc`,
  `kubernetes`, `kubernetes.default`, `kubernetes.default.svc`, and `kubernetes.default.svc.cluster.local`, and under
  the first address of `spec.network.serviceCIDR` after the network address, such as `10.96.0.1` for `10.96.0.0/16`. Its
  `tls.key` is the matching private key. For a control plane with an external endpoint, the certificate is also valid
  under the host of the external endpoint, exactly as the user gave it: as a DNS name when the host is a name, and as
  an address when it is an address. It is valid under nothing else, and not under the address of the load balancer
  behind a name.
- **CP-014**: The operator creates the Secret `<name>-front-proxy-client` of the type `kubernetes.io/tls`. Its
  `tls.crt` is a certificate with the common name `front-proxy-client` that is signed by the front proxy authority,
  valid for ten years, and valid for client authentication. Its `tls.key` is the matching private key.
- **CP-015**: Once the `Etcd` object is ready as CP-020 says, the operator creates the Secret
  `<name>-apiserver-etcd-client` of the type `kubernetes.io/tls`. Its `tls.crt` is a certificate with the common name
  `kube-apiserver-etcd-client` that is signed by the etcd authority, valid for the time that ETCD-190 of the
  [etcd specification](../etcd/spec.md) gives the client certificate of an `Etcd` object, and valid for client
  authentication. Its `tls.key` is the matching private key, which is not the key of the client certificate of the
  `Etcd` object (ETCD-011). The operator changes neither the `Etcd` object nor a Secret that belongs to it.
- **CP-016**: The operator creates the Secret `<name>-controller-manager` of the type `Opaque`. Its `value` is a
  kubeconfig whose server is `https://<name>-apiserver.<namespace>.svc:6443`, whose certificate authority is the
  certificate of the cluster authority, and whose client certificate has the common name
  `system:kube-controller-manager`, is signed by the cluster authority, valid for ten years, and valid for client
  authentication. The kubeconfig holds the certificates and the key themselves, and names no file.
- **CP-017**: The operator creates the Secret `<name>-scheduler` of the type `Opaque`. Its `value` is a kubeconfig as
  in CP-016, whose client certificate has the common name `system:kube-scheduler`.
- **CP-018**: No two certificates that the operator issues for control planes have the same serial number, whether
  they belong to the same control plane or to different ones, and whichever authority signed them.
- **CP-019**: Once the Secrets of CP-010 to CP-017 exist, the operator does not change their contents, however often
  the `ControlPlane` object is reconciled or changed, except that the operator replaces the certificate of CP-015 as
  CP-024 says.

### Waiting for etcd

- **CP-020**: While the `Etcd` object that `spec.etcdRef` names does not exist, or its condition `Ready` is not
  `True`, or its status does not name its cluster Service and the certificate and the private key of its authority,
  the operator starts no replica of a component of a control plane that has none yet, and creates no Secret of
  CP-015. Within one minute after the `Etcd` object meets all of that, the operator continues, without any change to
  the `ControlPlane` object. The Secrets of CP-010 to CP-014, CP-016, and CP-017 do not wait for the `Etcd` object.
  Once the operator has started replicas, it neither stops nor changes them because the `Etcd` object stops being
  ready or is deleted.
- **CP-021**: The API server keeps the objects of the workload cluster in the etcd cluster. Every replica reaches it
  at `https://<etcd>.<namespace>.svc:2379`, where `<etcd>` is the name of the `Etcd` object, accepts only a server
  whose certificate is signed by the etcd authority and valid for that name, and authenticates with the certificate
  of CP-015.
- **CP-022**: The control plane keeps no state of the workload cluster outside the etcd cluster. An object that is
  created through the API server is found in the etcd cluster under a key that begins with `/registry/`, and the API
  server still serves it after every replica of every component has been lost and replaced.
- **CP-023**: Of the `ControlPlane` objects in a namespace that name the same `Etcd` object, only one gets an API
  server: the one that was created first, and among objects with the same `metadata.creationTimestamp` the one whose
  name comes first in byte order. For each other one, the operator creates no Secret of CP-015 and starts no replica,
  and its condition `Available` is `False` with the reason `EtcdInUse` and a message that names the `ControlPlane`
  object that has the etcd cluster. The control plane that has the etcd cluster is not affected by the others. Within
  one minute after it is gone, the next one by the same order continues as CP-020 says.
- **CP-024**: Within one minute after the certificate in the Secret `<name>-apiserver-etcd-client` becomes due, as the
  etcd specification defines it, the operator replaces `tls.crt` and `tls.key` of that Secret with a new certificate,
  as CP-015 says, and a new private key. It does so while the `Etcd` object exists and its status names the
  certificate and the private key of its authority, also while its condition `Ready` is not `True`. No replica of the
  API server is restarted or replaced because of it, and the API server keeps answering reads and writes, except that
  a request may fail while a member of the etcd cluster cannot write to its disk or while the etcd cluster has no
  leader, and for no other reason, as ETCD-195 of the etcd specification has it. Once the replaced certificate has
  expired, the API server still reaches the etcd cluster, also after etcd has been restarted
  in the virtual machine of every member, which closes the connections that the API server opened before.
- **CP-250**: Within one minute after the Secret `<name>-apiserver-etcd-client` holds a certificate for the first
  time, the `ControlPlane` object has the condition `EtcdClientCertificateUpToDate`, for which the first sentences
  of CP-064 hold. Within one minute after that certificate becomes overdue, as the etcd specification defines it, the
  condition is `False` with the reason `CertificateOverdue`, whatever keeps the certificate from being replaced:
  also while the `Etcd` object does not exist or its status does not name its authority, while the API server of the
  management cluster rejects the update of the Secret, and when the certificate became overdue while the operator
  did not run, counted from when it runs again. Its message names the Secret, gives the end of the validity of the
  certificate as a time in UTC in the format of RFC 3339, and says that the operator keeps trying and that the cause
  is in its log; it holds nothing that differs between two checks of the same certificate. When the condition
  becomes `False`, the operator records an event of the type `Warning` with the reason `CertificateOverdue` for the
  `ControlPlane` object, whose note says the same, and no further event while it stays `False`. Within one minute
  after the Secret holds a certificate that is not overdue, the condition is `True` with the reason `UpToDate`. An
  overdue certificate changes neither the condition `Available` nor a replica, and the operator keeps trying to
  replace it as CP-024 says. The condition is not kept up to date while the `ControlPlane` object is being deleted.
- **CP-251**: `status.etcdClientCertificateExpirationTime` is the end of the validity of the certificate in the Secret
  `<name>-apiserver-etcd-client`, as a time in the format of RFC 3339. It is absent while the Secret holds no
  certificate that can be read, follows within one minute when the certificate is replaced, and does not change
  because time passes, also after the certificate has expired.

CP-250 and CP-251 are the report of ETCD-216 to ETCD-221 of the etcd specification for the one certificate of the
etcd layer that the `ControlPlane` object owns. The reasons for its shape are there. A `Cluster` object shows it in
its condition `CertificatesUpToDate` and in `status.certificatesExpirationTime`, together with the report of its
`Etcd` object (CLUSTER-142 to CLUSTER-145 of the [specification of the `Cluster` kind](../cluster/spec.md)).

### The API server

- **CP-030**: The API server serves the Kubernetes API of the version in `spec.version`: a request for `/version` is
  answered with that version as `gitVersion`. While a change of the version is in progress, each replica answers
  with the version that it runs, so a request at the endpoint is answered with the version that the control plane is
  at, with `spec.version`, or with a version that `spec.version` had in between (CP-271).
- **CP-031**: The certificate that the API server presents on the endpoint is the one of CP-013. A client that trusts
  only the cluster authority and connects under the endpoint name accepts it, and so does one that connects under
  the internal name, whatever the endpoint is.
- **CP-032**: The API server gives access only to clients that are authenticated and authorized. A request for the
  list of Namespaces without credentials is answered with the HTTP status 403. A request with a client certificate
  that the cluster authority did not sign is answered with 401. A request with the token of a ServiceAccount that no
  RoleBinding or ClusterRoleBinding names, for the list of Secrets of its own namespace, is answered with 403.
- **CP-033**: A token that the API server issues for a ServiceAccount of the workload cluster, through the
  TokenRequest API, has the issuer `https://kubernetes.default.svc.cluster.local`, verifies with the public key of
  CP-012, and is accepted by every replica of the API server as that ServiceAccount.
- **CP-034**: The API server authenticates the requests of a front proxy with the front proxy authority, and the
  requests of other clients with the cluster authority. In the workload cluster, the ConfigMap
  `extension-apiserver-authentication` of the namespace `kube-system` holds the certificate of the cluster authority
  under `client-ca-file`, the certificate of the front proxy authority under `requestheader-client-ca-file`, and
  `["front-proxy-client"]` under `requestheader-allowed-names`.
- **CP-035**: The API server gives Services of the workload cluster addresses from `spec.network.serviceCIDR`. The
  Service `kubernetes` of the namespace `default` has the first address after the network address, the one that the
  certificate of CP-013 names.
- **CP-036**: The discovery document of the service account issuer of CP-033, which the API server serves at
  `/.well-known/openid-configuration`, has the `issuer` `https://kubernetes.default.svc.cluster.local` and the
  `jwks_uri` `https://kubernetes.default.svc.cluster.local/openid/v1/jwks`, on every replica of the API server. A Pod
  of the workload cluster that trusts only the `ca.crt` of its ServiceAccount, and authenticates with the token of its
  ServiceAccount, reads the discovery document, and at that `jwks_uri` reads the keys, which are the public key of
  CP-012. The certificate that the API server presents there is the one of CP-013, which names
  `kubernetes.default.svc.cluster.local`.

Note: the `jwks_uri` of CP-036 names the Service `kubernetes` of the workload cluster, the same for every replica,
rather than the address of a replica, which the API server would name without it: that address is the one of a Pod
of the management cluster (ADR 0006), changes with every Pod, and is named by no certificate. The name has the
cluster domain `cluster.local`, which cannot be set (see Scope), as the issuer of CP-033 and the names of CP-013 do.
It means the workload cluster only inside the workload cluster, where CoreDNS answers for `cluster.local` (CP-161).
A client outside the workload cluster cannot use it: on the network of the management cluster the same name is the
Service `kubernetes` of the management cluster, which presents another certificate and serves other keys, and
elsewhere it does not resolve. Such a client reads the same keys from the API server at the endpoint of CP-051, as
`/openid/v1/jwks`. See Known limitations.

### The controller manager and the scheduler

- **CP-040**: The controller manager runs its controllers against the API server. Within one minute after a Namespace
  is created in the workload cluster, the Namespace has the ServiceAccount `default` and the ConfigMap
  `kube-root-ca.crt`, whose `ca.crt` is the certificate of the cluster authority. The namespaces `default` and
  `kube-system` have both within one minute after the control plane becomes available.
- **CP-041**: The scheduler works on the Pods of the workload cluster. Within one minute after a Pod is created there
  while the workload cluster has no nodes, the Pod has the condition `PodScheduled` with the status `False` and the
  reason `Unschedulable`.
- **CP-042**: Of the replicas of the controller manager, and of those of the scheduler, one is active at a time. In
  the workload cluster, the Leases `kube-controller-manager` and `kube-scheduler` of the namespace `kube-system` each
  name one running replica of that component as their holder, and are renewed while it runs.

### Reaching the control plane

- **CP-050**: The operator creates the Service `<name>-apiserver`, with a port named `https` on port 6443. For a
  control plane without an external endpoint it is of the type `ClusterIP`, and has no node port and no external
  address. For a control plane with an external endpoint it is of the type `LoadBalancer`, as CP-280 says.
- **CP-051**: The operator writes `spec.controlPlaneEndpoint` once it has created the Service: `host` is the internal
  name, `<name>-apiserver.<namespace>.svc`, for a control plane without an external endpoint, and the host of the
  external endpoint, exactly as the user gave it, for a control plane that has one, and `port` is 6443. It does so
  whether or not a replica of the API server is ready, and whether or not the Service has an address of the load
  balancer. For a control plane with an external endpoint, the field never holds the internal name (CP-285).
- **CP-052**: Once the endpoint is written, the operator creates the Secret `<name>-kubeconfig` of the type `Opaque`.
  Its `value` is a kubeconfig whose server is `https://` followed by the host and the port of the endpoint, whose
  certificate authority is the certificate of the cluster authority, and whose client certificate has the common name
  `kubernetes-admin` and the organization `system:masters`, is signed by the cluster authority, valid for client
  authentication, and valid for 365 days. The kubeconfig holds the certificates and the key themselves, names no
  file, and has a current context, so that a client needs nothing else. For a control plane with an external
  endpoint, the server is therefore the external endpoint, and the kubeconfig names nothing of the management
  cluster. The Secret holds this one kubeconfig, and the operator creates no second one for the internal endpoint.
- **CP-053**: A client that has nothing but the administrator's kubeconfig reaches the API server: `kubectl get
  namespaces` succeeds, and lists `default`, `kube-system`, `kube-public`, and `kube-node-lease`. The same client may
  create, change, and delete any object of the workload cluster. For a control plane without an external endpoint,
  this holds for a client in a Pod of the management cluster. For a control plane with an external endpoint, it holds
  for a client anywhere that resolves the endpoint name and reaches the address of the endpoint on port 6443, outside
  the management cluster too. For a client in a Pod of the management cluster it then holds only where the
  management cluster does both, which is not a precondition of this specification.
- **CP-054**: Within ten minutes after the client certificate of the administrator's kubeconfig has fewer than 180
  days left, or has expired, the operator replaces the client certificate and its key in the Secret
  `<name>-kubeconfig` with new ones as CP-052 describes. Nothing else of the control plane changes for it: no replica
  is restarted, and the other Secrets keep their contents. The certificate that was replaced is accepted by the API
  server until it expires.
- **CP-055**: The endpoint does not change for as long as the `ControlPlane` object exists. When something else
  changes or removes `spec.controlPlaneEndpoint`, the operator writes the value of CP-051 again within one minute.
  When the Service is deleted, the operator creates it again within one minute, of the type that CP-050 gives it, and
  the endpoint, the certificates, and the kubeconfigs stay as they are.

Note: `spec.controlPlaneEndpoint` follows the control plane contract of Cluster API, in which the field of that name
is the endpoint that clients use and is written by the provider, not by the user
([ADR 0007](../../adr/0007-cluster-api-conformance.md),
[ADR 0024](../../adr/0024-independent-of-cluster-api.md)). It keeps that meaning with an external endpoint, which is
why the user gives the external endpoint in a field of its own, `spec.externalEndpoint`: the operator goes on writing
`spec.controlPlaneEndpoint` with forced ownership, and a `Cluster` object never writes it (CLUSTER-041).

### The external endpoint

CP-275 to CP-287 are about the external endpoint of a control plane. CP-280 to CP-287 hold for a control plane that
has one, and CP-279 says what holds for one that has none. The terms **internal name**, **internal endpoint**,
**external endpoint**, **host**, **address of the load balancer**, and **address of the endpoint** are under
[Terms](#terms).

- **CP-275**: `spec.externalEndpoint` is optional and has no default. Creating a `ControlPlane` object that has it is
  rejected when `spec.externalEndpoint.host` is missing or empty, or is neither of these:
  - an IPv4 address in dotted decimal form, such as `192.0.2.10`, that is not the unspecified address, a loopback
    address, a link-local address, or a multicast address;
  - a DNS name of at most 253 characters, made of labels of lower-case letters, digits, and hyphens that each begin
    and end with a letter or a digit, joined by dots, whose last label is not made of digits only, such as
    `api.example.com`.

  So an IPv6 address, a host with a port or with a scheme, and a name with a trailing dot, with an upper-case letter,
  or with a wildcard are rejected. The error names the field `spec.externalEndpoint.host`. The external endpoint has
  no port: the API server is reached on port 6443 of the host and the tunnel on port 8132, as CP-280 says.
- **CP-276**: Creating a `ControlPlane` object is rejected when the host of its external endpoint is an address that
  lies inside `spec.network.serviceCIDR` or inside `spec.network.podCIDR`. The error names the field
  `spec.externalEndpoint.host` and the range that contains the address.
- **CP-277**: Updating a `ControlPlane` object is rejected when it adds `spec.externalEndpoint` to an object that has
  none, when it removes the field, and when it changes the host. The error names the field `spec.externalEndpoint`
  and says that the external endpoint is given when the object is created and cannot be changed. An update that
  leaves the field as it is, and a write of the status, are never rejected by it.
- **CP-278**: The rejections of CP-275 to CP-277 also apply while the operator is not running.
- **CP-279**: A `ControlPlane` object without `spec.externalEndpoint` is as this specification says without CP-280 to
  CP-287: its Service is of the type `ClusterIP`, its endpoint is the internal endpoint, its certificate of CP-013
  is valid under the names and the address that CP-013 lists for every control plane and under no other, it has no
  condition `ExternalEndpointReady`, the operator writes no EndpointSlice into its workload cluster, and its API
  server writes the destinations of the Service `kubernetes` itself. When the operator is upgraded from a release
  that did not have the field, every `ControlPlane` object that exists has no external endpoint and stays as it is:
  no replica of a component is replaced because of the revision, the Service keeps its type, its cluster address,
  and its ports, the Secrets and the endpoint keep their contents, the first write of the objects of the control
  plane in the workload cluster changes none of them, so that no Pod of an add-on is replaced (CP-197), and the
  object gets no new condition. Such an object can still be updated, and it cannot be given an external endpoint
  (CP-277).
- **CP-280**: The Service `<name>-apiserver` of a control plane with an external endpoint is of the type
  `LoadBalancer` from the moment it is created, and is never of another type. Its ports are `https` on port 6443 and
  `konnectivity` on port 8132 (CP-171), each with the same number as the port that the replicas listen on, so the API
  server and the tunnel have the same ports outside the management cluster as inside. When the host of the external
  endpoint is an address, `spec.loadBalancerIP` of the Service is that address, and when the host is a DNS name,
  `spec.loadBalancerIP` is not set. `spec.externalTrafficPolicy` is `Cluster`. The operator sets no
  `spec.loadBalancerClass`, no `spec.loadBalancerSourceRanges`, and no annotation, and it leaves the labels and the
  annotations that others set on the Service as they are, so that a user can give an implementation of load
  balancers there what it asks for. The Service keeps a cluster address, at which the internal name is answered as
  for every control plane. The node ports that the management cluster allocates for a Service of this type are not
  part of this specification: the operator asks for none, names none, and does not turn them off (see
  [Known limitations](#known-limitations)).
- **CP-281**: For everything that it does for a `ControlPlane` object, the operator reaches the API server at the
  internal endpoint, with the credentials of the administrator's kubeconfig, and accepts only a server whose
  certificate the cluster authority signed and that is valid under the internal name: for the requests of CP-061 and
  CP-062, and for everything that it reads and writes in the workload cluster (CP-154, CP-180, CP-190, CP-221,
  CP-283). Where CP-214 and CP-220 send it to the address of a Pod or to the etcd cluster, it goes there as before.
  It takes neither the host nor the port from the administrator's kubeconfig or from `spec.controlPlaneEndpoint`,
  resolves no external name, and opens no connection to the host of an external endpoint or to the address of a load
  balancer. So a control plane whose external name the management cluster does not resolve, or whose Service has no
  address of the load balancer, becomes available, and the operator writes into its workload cluster, as for any
  other control plane. What the operator does in the workload cluster for other kinds is for the specification of
  each such kind to say.
- **CP-282**: The Service `kubernetes` of the namespace `default` of the workload cluster of a control plane with an
  external endpoint has one destination: the address of the endpoint, on port 6443. The operator writes it as the
  EndpointSlice `kubernetes` of the namespace `default`, whose label `kubernetes.io/service-name` is `kubernetes`,
  whose `addressType` is `IPv4`, which has one endpoint, with the address of the endpoint as its one address and the
  condition `ready` set to `true`, and one port, named `https`, with the number 6443 and the protocol `TCP`. The
  replicas of the API server write no destination of that Service themselves: no EndpointSlice with that label other
  than the one of the operator exists, and none names the address of a Pod of the management cluster, with one
  replica and with more, also while the replicas are replaced. So a Pod of the workload cluster that connects to
  `https://kubernetes.default.svc` (CP-162) is answered through the endpoint, as a node is.
- **CP-283**: The operator writes the EndpointSlice of CP-282 as CP-154 says of the objects for joining: within one
  minute after the condition `Available` becomes `True` for the first time; again within one minute after it is
  deleted or a field that the operator writes is changed, while `Available` is `True`; and over an EndpointSlice of
  that name that exists before the operator writes it, such as one that a restore of the etcd cluster brought back
  or that an API server wrote, whose other fields it leaves. CP-163 does not hold it back. When the host is an
  address, the operator writes that address whatever the Service reports, and never another one. When the host is a
  DNS name, the operator writes the address of the load balancer: within one minute after that address appears or
  changes, the EndpointSlice names it, and while the Service has no address of the load balancer, the operator writes
  no EndpointSlice and leaves one that exists as it is. Deleting the `ControlPlane` object leaves the EndpointSlice
  in the etcd cluster, as CP-156 says of the objects for joining.
- **CP-284**: While the Pods of the API server of a control plane with an external endpoint are replaced one at a
  time (UPG-021), no request on a new connection fails for two clients that UPG-022 does not look at: a client in a
  Pod of the workload cluster that connects to `https://kubernetes.default.svc` with credentials that may list
  Namespaces, and a client outside the management cluster that connects to the endpoint with the administrator's
  kubeconfig. Each opens a new connection at least five times a second, asks for a list of Namespaces, waits at most
  five seconds for the answer, and succeeds every time, from before the replacement begins until it has settled.
  This holds for a control plane of one replica and for one of more, with the implementation of load balancers that
  the operator is tested with.
- **CP-285**: At every moment of a control plane with an external endpoint, from its creation on, also while the
  operator restarts and while it does not run, nothing that a node or a user is given names the management cluster.
  `spec.controlPlaneEndpoint` (CP-051), the server of the administrator's kubeconfig (CP-052), the server of
  `cluster-info` (CP-150), `controlPlaneEndpoint` of `kubeadm-config` (CP-151), the server that kube-proxy reaches
  (CP-160), and the host that the agents of the tunnel connect to (CP-173) are the endpoint, with the host of the
  external endpoint, and the agents connect to port 8132 of that host. No object that the operator writes into the
  workload cluster holds the internal name, the cluster address of the Service `<name>-apiserver`, or the address of
  a Pod of the management cluster. None of these is written first in the form of a control plane without an external
  endpoint and changed afterwards. The kubeconfigs of CP-016, CP-017, and CP-170, which are used in the management
  cluster only, keep the internal endpoint. So every node, a virtual machine of a node pool as much as a machine
  outside the management cluster, joins through the external endpoint.
- **CP-286**: Within one minute after a `ControlPlane` object with an external endpoint is created, it has the
  condition `ExternalEndpointReady`, and keeps it. An object without an external endpoint never has it. CP-064
  applies to it, except that its `status` and `reason` are those of the first case of this table, from the top, that
  applies. It shows a change of what it depends on within one minute.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `ControlPlane` object has been requested. |
  | `False` | `LoadBalancerPending` | The operator has created no Service `<name>-apiserver` yet, also because an object of that name is in its way (CP-102), or `status.loadBalancer.ingress` of the Service is empty: nothing has given the Service a load balancer. |
  | `False` | `NoIPv4Address` | `status.loadBalancer.ingress` of the Service has entries, and none has an IPv4 address as its `ip`, as when a load balancer reports only a host name. |
  | `False` | `AddressMismatch` | The host is an address, and no entry of `status.loadBalancer.ingress` has it as its `ip`: the load balancer has another address than the one that was given. |
  | `False` | `WorkloadUnreachable` | The condition `Available` is `False`, so the operator does not write the EndpointSlice of CP-282. |
  | `True` | `Ready` | None of the above: the load balancer has the address of the endpoint, and the operator writes the EndpointSlice of CP-282 with it. |

- **CP-287**: The message of the condition of CP-286 says what the user needs in order to act. With
  `LoadBalancerPending`, it names the Service, says that no implementation of load balancers has given it an
  address and that the events of the Service may say why, and, when the host is an address, names the address that
  the Service asks for. With `NoIPv4Address`, it names what the Service reports. With `AddressMismatch`, it names
  the address that was given and the addresses that the Service reports, and says that nodes and clients use the
  address that was given. With `Ready`, it names the address of the load balancer, and, when the host is a DNS name,
  says that the operator does not check that the name resolves to that address. When the reason becomes
  `NoIPv4Address` or `AddressMismatch`, the operator records an event of the type `Warning` with the reason
  `ExternalEndpointNotReady` for the `ControlPlane` object, whose note says what the message says, and no further
  event while the reason stays the same. Nothing else of a control plane waits for the condition or changes with
  it: the replicas are started, `status.readyReplicas` and the conditions `Available`, `AddonsReady`, and
  `TunnelReady` are as the other requirements say, and the objects for joining and the add-on objects are written,
  whatever the condition is. Only the EndpointSlice of a control plane whose host is a DNS name waits for the
  address of the load balancer (CP-283). The operator never changes the endpoint, the certificate, or a kubeconfig
  to follow what a load balancer reports.

What a user sees when the external endpoint does not work. This table is a summary of CP-280 to CP-287 and of the
preconditions, not a requirement.

| What is wrong | What the `ControlPlane` object shows | What happens in the cluster |
|---|---|---|
| The management cluster has no implementation of load balancers, or it has no address left to give | `ExternalEndpointReady` is `False` with `LoadBalancerPending`. `Available` becomes `True` all the same | Nothing outside reaches the endpoint, and a node does not join. With a DNS name as the host, the Service `kubernetes` has no destination either |
| The address that was given is in use by another Service, or is not one that the implementation may give | The same: the implementation gives the Service no address. Its events on the Service say why, where it records any | The same |
| The load balancer gets another address than the one that was given, as with an implementation that does not look at `spec.loadBalancerIP` | `False` with `AddressMismatch`, a message with both addresses, and an event | Nodes and clients use the address that was given, which the load balancer does not answer. The operator does not follow the other address. Once the implementation gives the Service the address that was given, the condition is `True` within one minute; otherwise the control plane is created again with an address that the implementation gives |
| The address that was given is in use by another host of the network, which the implementation does not know of | Nothing: the condition can be `True` | Connections reach the load balancer or the other host, as the network decides. The other host cannot present a certificate of the cluster authority, so a node or a client that reaches it fails, and is not served by it |
| The DNS name does not resolve where a node or a client is, or points at another address | Nothing: the operator does not resolve the name, and `Ready` says so in its message | A node fails to join with the message of `kubeadm`, and a client with the message of its resolver or of TLS |
| The load balancer reports only a host name | `False` with `NoIPv4Address`, and an event | With a DNS name as the host, the Service `kubernetes` has no destination. This form of load balancer is not supported |
| The management cluster does not resolve or reach the external endpoint | Nothing, and nothing is wrong for the operator (CP-281) | The administrator's kubeconfig does not work in a Pod of the management cluster (CP-053) |

### Status

- **CP-060**: `status.readyReplicas` is the smallest of three numbers: the ready replicas of the API server, of the
  controller manager, and of the scheduler.
- **CP-061**: `status.version` is the version that the control plane is at. The operator writes a version into it
  when all of these hold at the same time: the API server answers a request for `/version`, made as CP-062 says,
  with that version as `gitVersion`; every replica of the API server, of the controller manager, and of the
  scheduler that counts runs that version, and each component has `spec.replicas` replicas that count; and the
  version in the workload cluster is that version (CP-266). While they do not all hold, `status.version` keeps the
  value that it has. It is absent until it is written for the first time. Within one minute after they have come to
  hold for a version, `status.version` shows it. So `status.version` never shows a version that a replica that
  counts does not run, it does not change between two versions while replicas of two versions answer, and outside
  of a change of the version it is the `gitVersion` that the API server answers with, as it was before the revision
  of issue #739. When the API server answers with a `gitVersion` that is not of the form of CP-002, such as one with
  a suffix, `status.version` is not written.
- **CP-062**: The condition `Available` is `True` when a request for `/readyz` at the internal endpoint, which is
  the endpoint of a control plane without an external endpoint, made with the
  credentials of the administrator's kubeconfig and accepting only a server that CP-031 describes, is answered with
  the HTTP status 200. While the condition `Available` is `True`, a request that is answered with another status, or
  whose connection is refused or reset, is followed by another one on a new connection two seconds later, up to three
  requests in all, and `Available` stays `True` when one of them is answered with the HTTP status 200; a request that
  gets no answer within five seconds is not followed by another. While `Available` is `False` or absent, one request
  decides. Otherwise it is `False`. It is also `False`, whatever that request is answered with, in the
  cases for which the table of CP-064 gives the reasons `Deleting`, `EtcdInUse`, and `WaitingForEtcd`. It does not
  depend on the controller manager or the scheduler, and it does not depend on an external endpoint: on whether the
  Service has an address of the load balancer, or on whether the management cluster resolves or reaches the host
  (CP-281).
- **CP-063**: `status.initialization.controlPlaneInitialized` is set to `true` when the condition `Available` is
  `True` for the first time. Before that, it is absent. Once set, it is never cleared or set to `false`, also when
  `Available` becomes `False` again and while the `ControlPlane` object is being deleted.
- **CP-064**: Every condition in `status.conditions` has a `type`, a `status` of `True` or `False`, a `reason` that is
  not empty, a `message`, a `lastTransitionTime`, and an `observedGeneration`. `lastTransitionTime` changes only when
  the `status` of the condition changes. `observedGeneration` is the `metadata.generation` of the `ControlPlane`
  object that the operator had read when it last set the condition. No two conditions have the same `type`. The
  `reason` of a condition is the one that the table below gives for its `type`, its `status`, and the first case, from
  the top, that applies.

  | Condition | Status | Reason | Case |
  |---|---|---|---|
  | `Available` | `False` | `Deleting` | Deletion of the `ControlPlane` object has been requested. |
  | `Available` | `False` | `EtcdInUse` | Another `ControlPlane` object has the etcd cluster, as CP-023 says. |
  | `Available` | `False` | `WaitingForEtcd` | The operator has started no replica yet and waits for the `Etcd` object, as CP-020 says. |
  | `Available` | `True` | `APIServerReady` | A request of CP-062 is answered with the HTTP status 200. |
  | `Available` | `False` | `APIServerNotReady` | Any other outcome of that request, including no answer, no endpoint yet, and a certificate that CP-031 does not describe. |
  | `NameConflict` | `True` | `ObjectNotOwned` | An object with an expected name is not owned by the operator, as CP-103 says. |
  | `NameConflict` | `False` | `NoConflict` | No such object is left. |

  The condition `VersionUpToDate` has the table of CP-267.

- **CP-065**: When the API server begins to answer, when a replica becomes ready, and when a replica stops being
  ready, `status.readyReplicas`, `status.initialization`, and the conditions `Available` and `NameConflict` show it
  within 30 seconds. `status.version` and the condition `VersionUpToDate` have the bounds of CP-061 and CP-267. When
  the API server stops answering, the condition `Available` shows it within one minute. These bounds hold while the
  API server of the management cluster accepts writes of the status.
- **CP-066**: When the operator cannot write the status of a `ControlPlane` object, it tries again until the write
  succeeds, without waiting for any other change to the object or to the objects that belong to it. Once a write
  succeeds, the status shows the state of the control plane at the time of that write. The operator keeps running
  while it tries.

### Surviving the loss of a replica

A replica is **lost** when it stops without being asked to by the operator: it is deleted, it crashes, or its node
fails.

- **CP-070**: While a control plane has at least two ready replicas of the API server, the loss of one of them does
  not make it unavailable for more than 30 seconds: of a client that asks for the list of Namespaces at the endpoint
  once a second, with the administrator's kubeconfig, every request that is sent later than 30 seconds after the loss
  succeeds. The loss of a replica of the controller manager or of the scheduler makes no request of that client
  fail.
- **CP-071**: When the replica of the controller manager or of the scheduler that holds the Lease of CP-042 is lost,
  another replica holds the Lease within one minute. Every lost replica, of any component, is replaced without a
  change to the `ControlPlane` object: `status.readyReplicas` equals `spec.replicas` again within five minutes.
- **CP-072**: The replicas of one component are placed on different nodes of the management cluster where that is
  possible. Where it is not, as on a cluster with a single node, they still all run.
- **CP-073**: While a replica is lost and not yet replaced, `status.readyReplicas` is less than `spec.replicas`, and
  the condition `Available` stays `True` for as long as the request of CP-062 is answered with the HTTP status 200.
  The endpoint and the Secrets do not change.
- **CP-074**: When the operator restarts, and while it is not running, the control plane keeps running. No replica is
  stopped, restarted, or replaced because of it, and the Secrets and the endpoint do not change.

### Changing the size

- **CP-080**: When `spec.replicas` is changed, every component comes to have that many replicas. Replicas that are
  ready stay as they are when the number grows, and when it shrinks, only as many are stopped as are too many. The
  Secrets and the endpoint do not change. While the number changes between values of two and more, the condition
  `Available` stays `True`.

### Changing the Kubernetes version

A user changes the Kubernetes version of a control plane by changing `spec.version`. Kubernetes supports a change by
one minor version at a time and fixes an order: its
[version skew policy](https://kubernetes.io/releases/version-skew-policy/) says that the controller manager and the
scheduler "must not be newer than the `kube-apiserver` instances they communicate with", that where they can reach
any API server "all `kube-apiserver` instances must be upgraded before upgrading these components", and that
kube-proxy "must not be newer than `kube-apiserver`". The experiment of
[#738](https://github.com/kkohtaka/kubernetesimal/issues/738#issuecomment-8184019683) showed what happens without
an order: every component changed in the same second, the scheduler of the new version did not work against an API
server of the old one, and the workload cluster had no scheduler for 8 to 41 seconds, and for as long as a new API
server did not start.

The rules compare a new `spec.version` with the version that the control plane is at, not with the `spec.version`
before the update, as the rules of the `Etcd` kind do (ETCD-201). That is what lets a user correct a version that
does not start, in either direction, while the change is in progress, and what keeps two changes in a row from
skipping a minor version. The terms **version**, **higher**, **runs**, **counts**, **version that the control plane
is at**, **version in the workload cluster**, **change of the version**, and **parts** are defined under
[Terms](#terms).

- **CP-260**: Updating a `ControlPlane` object is rejected when it changes `spec.version` to a version whose minor
  version is lower than the minor version of the version that the control plane is at, or whose major version is
  another one. The error names the field `spec.version`, and its message says that the change lowers the minor
  version and names the version that the control plane is at.
- **CP-261**: Updating a `ControlPlane` object is rejected when it changes `spec.version` to a version whose minor
  version is more than one above the minor version of the version that the control plane is at, such as to `v1.38.0`
  while `status.version` is `v1.36.8`. The error names the field `spec.version`, and its message says that the change
  skips a minor version and names the version that the control plane is at.
- **CP-262**: While `status.version` is not set, updating a `ControlPlane` object is rejected when it changes
  `spec.version` to a version of another minor or major version than the `spec.version` that the object has. The
  error names the field `spec.version`, and its message says that the operator has not reported the version of the
  control plane in `status.version` yet. A change to another patch version of the same minor version is accepted
  then.
- **CP-263**: Every other change of `spec.version` to a version of the form of CP-002 is accepted: to a version of
  the minor version of the version that the control plane is at, with a higher or a lower patch version, and to any
  version of the next minor version. So while a change from `v1.36.8` to `v1.37.0` is in progress and
  `status.version` is still `v1.36.8`, a change back to `v1.36.8`, to another `v1.36` version, and to another
  `v1.37` version are all accepted. An update that leaves `spec.version` as it is, a write of the status, and the
  creation of an object are never rejected by CP-260 to CP-262, whatever `spec.version` and `status.version` are.
- **CP-264**: At every moment, also while a change of the version is in progress, while the operator restarts, and
  while it does not run:
  - no replica of the controller manager or of the scheduler that counts runs a higher version than a replica of the
    API server that counts, and
  - the version in the workload cluster is not higher than the version that a replica of any of the three components
    that counts runs.

  So a change that raises the version reaches the API server first, then the controller manager and the scheduler,
  then the workload cluster, and a change that lowers it goes the other way.
- **CP-265**: Within one minute after CP-264 allows a part to be changed to `spec.version`, the operator has begun
  to change it. The replicas of a component are replaced as UPG-021 says: one at a time, and an old replica is
  stopped only after the new replica that takes its place is ready. The controller manager and the scheduler are
  changed at the same time. A part is **done** when every replica of it that counts runs `spec.version`, and each of
  its components has `spec.replicas` ready replicas; the version in the workload cluster is done when the operator
  has written it (CP-266). The operator begins a part only after the part before it is done.
- **CP-266**: The operator changes the version in the workload cluster to `spec.version` in one write of the objects
  of the control plane in the workload cluster (CP-154, CP-190): the image of the DaemonSet `kube-proxy` and
  `kubernetesVersion` of the ConfigMap `kubeadm-config` name the same version after it. For a new control plane it
  is `spec.version` from the first write. Until CP-264 allows the change, both keep the version that they have, also
  when the operator writes the objects again for another reason, such as after one was deleted. The Pods of
  kube-proxy are then replaced as CP-194 to CP-196 say, one node at a time, and neither the change of the version nor
  `status.version` waits for them. A change of the version changes nothing else that the operator writes into the
  workload cluster: the other objects for joining, the ConfigMap `kube-proxy`, CoreDNS, the agents of the tunnel,
  and the objects of Cilium keep their contents, and no Pod of them is replaced because of it.
- **CP-267**: Once `status.version` has been written for the first time, the `ControlPlane` object has the condition
  `VersionUpToDate`, and keeps it. CP-064 applies to it, except that its `status` and `reason` are those of the
  first case of this table, from the top, that applies. It shows a change of what it depends on within one minute.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `ControlPlane` object has been requested. |
  | `True` | `UpToDate` | `status.version` is `spec.version`, every replica of the three components that counts runs `spec.version`, and the version in the workload cluster is `spec.version`. |
  | `False` | `NotProgressing` | The part that the change is at has made no progress for ten minutes (CP-268). |
  | `False` | `UpdatingAPIServer` | The part that the change is at is the API server. |
  | `False` | `UpdatingControllerManagerAndScheduler` | The part that the change is at is the controller manager and the scheduler. |
  | `False` | `UpdatingWorkloadCluster` | The part that the change is at is the version in the workload cluster, or every part is done and `status.version` is not `spec.version` yet. |

  The **part that the change is at** is the first part, in the order in which CP-264 lets the operator change them,
  that is not done. While the condition is `False`, its message names `spec.version` and the version that the control
  plane is at, and says of the part that the change is at how many replicas of each of its components run
  `spec.version`, of `spec.replicas`.
- **CP-268**: A part **makes progress** when a replica of it that runs `spec.version` becomes ready, when a replica
  of it that runs another version is gone, and, for the version in the workload cluster, when the operator has
  written it. The ten minutes of `NotProgressing` are counted from the later of the moment at which the part before
  it was done, or the change was made for the first part, and the last progress of the part, also across a restart
  of the operator. With the reason `NotProgressing`, the message also names the part, and says what the operator
  knows of the cause: for a component, how many of its replicas run `spec.version` and are ready, whether a replica
  of the API server of another version is still stopping, and that the replicas of that component in the namespace
  of the `ControlPlane` object show why they do not start, such as an image that cannot be pulled; and for the
  version in the workload cluster, the reason for which the operator does not write there, which is the reason of
  the condition `AddonsReady` (`WorkloadUnreachable` or `AddressRangeOverlap`, CP-163). Within one minute after the
  part makes progress again, the reason is that of the part again. The operator records an event of the type
  `Warning` with the reason `VersionChangeNotProgressing` for the `ControlPlane` object when the reason becomes
  `NotProgressing`, whose note names the part.
- **CP-269**: A part that is not done holds every later part back, without a time limit, and nothing that works is
  taken away for it. When a new replica of the API server does not become ready, such as when `spec.version` names
  a version whose image does not exist: the replicas of the API server that were ready stay and serve, every
  replica of the controller manager and of the scheduler keeps the version that it runs, the version in the workload
  cluster and `status.version` stay as they are, the condition `Available` stays `True`, and CP-040 to CP-042 hold.
  The operator does not go back by itself. The change goes on without anything done by the user once the cause is
  gone, and a user ends it by changing `spec.version` to another version that CP-263 accepts, such as the one that
  the control plane is at.
- **CP-270**: While a change of the version is in progress on a control plane that was available with
  `status.readyReplicas` equal to `spec.replicas` when the change was made, for one replica and for more:
  - the condition `Available` stays `True`, and UPG-021 to UPG-024 hold for each component whose replicas are
    replaced, as they do for every roll;
  - the controller manager and the scheduler go on working, as CP-040 and CP-041 say: a Namespace that is created
    in the workload cluster at any time during the change has its ServiceAccount `default` within one minute, and a
    Pod that is created at any time during the change is scheduled within one minute when a node has room for it,
    and has the condition `PodScheduled` with the reason `Unschedulable` within one minute when none has;
  - the endpoint and the Secrets of CP-010 to CP-017 and `<name>-kubeconfig` do not change, and neither do the
    arguments and the other settings of the components that do not depend on the version.
- **CP-271**: When `spec.version` is changed again while a change of the version is in progress, to a version that
  CP-263 accepts, the control plane ends up at the latest `spec.version`, and CP-264 holds throughout: replicas that
  already run a version that is higher than the new `spec.version` are replaced in the order of a change that lowers
  the version, and the others in the order of one that raises it. A change back to the version that the control plane
  is at, while no replica of the controller manager or of the scheduler has been replaced yet, replaces only the
  replicas of the API server that run the abandoned version.
- **CP-272**: A change of the version that is in progress goes on to its end when the operator restarts, when a
  replica is lost (CP-071), and when `spec.replicas` is changed (CP-080). A replica that is created during the change
  runs the version that its component is being changed to, or has. An update of the `ControlPlane` object that leaves
  `spec.version` as it is, such as applying the same manifest again, starts no change of the version and replaces no
  replica. When the `ControlPlane` object is deleted during a change, it is deleted as CP-090 to CP-092 say, and the
  change is not carried on.
- **CP-273**: A change of the version is complete within ten minutes after it is made, on a control plane of up to
  three replicas that was available with `status.readyReplicas` equal to `spec.replicas` when the change was made,
  where the nodes of the management cluster can pull the images and the replicas of the new version become ready,
  and while the condition `AddonsReady` does not have the reason `WorkloadUnreachable` or `AddressRangeOverlap`.
  `status.version` is then `spec.version`.
- **CP-274**: When the operator is upgraded from a version that did not have CP-260 to CP-273, every `ControlPlane`
  object that exists stays as it is and can still be updated: `status.version` keeps the value that it has, an
  update that leaves `spec.version` as it is is accepted, and a change of `spec.version` is judged by CP-260 to
  CP-263. No replica of a component is replaced because of the revision. Within one minute after the new operator
  has started, every `ControlPlane` object with `status.version` has the condition `VersionUpToDate`.

What a user sees of a change from `v1.36.8` to `v1.37.0`, by CP-061 and CP-267:

| Moment | `status.version` | `VersionUpToDate` | The workload cluster |
|---|---|---|---|
| Before the change | `v1.36.8` | `True`, `UpToDate` | kube-proxy and `kubeadm-config` name `v1.36.8` |
| The replicas of the API server are replaced | `v1.36.8` | `False`, `UpdatingAPIServer` | The same. The controller manager and the scheduler of `v1.36.8` work |
| The last replica of the API server of `v1.36.8` is gone | `v1.36.8` | `False`, `UpdatingControllerManagerAndScheduler` | The same |
| Every replica runs `v1.37.0` | `v1.36.8` | `False`, `UpdatingWorkloadCluster` | The same |
| The operator has written the workload cluster | `v1.37.0` | `True`, `UpToDate` | kube-proxy and `kubeadm-config` name `v1.37.0`, and the Pods of kube-proxy are replaced one node at a time |

Until the last row, a change back to `v1.36` is accepted (CP-263) and carried out (CP-271). From the last row on, it
is rejected (CP-260). `status.version` lags behind the control plane by up to a minute, and is not written while the
operator does not run, so in that time `spec.version` can still be changed back although every replica runs
`v1.37.0`; the operator then takes the control plane back in the order of CP-264, which is a downgrade that
Kubernetes does not document (see [Known limitations](#known-limitations)).

### Deleting

- **CP-090**: When a `ControlPlane` object is deleted, the operator stops all replicas of its components, and deletes
  the Service, the Secrets of CP-010 to CP-017, and the Secret `<name>-kubeconfig`. It does not delete the Secret
  `encryption-config-<etcd>`, which stays with the etcd cluster (CP-239). The `ControlPlane` object is gone
  only after all of them are gone. An object that the operator does not own is not deleted, as CP-104 says.
- **CP-091**: The operator deletes in this order: it stops the controller manager and the scheduler, then the API
  server, then it deletes the Service, and the Secrets last. It starts a step only after everything of the step
  before is gone, so no Secret is deleted while a replica exists.
- **CP-092**: Deleting a `ControlPlane` object neither needs nor changes its etcd cluster. It completes when the API
  server never answered, when the `Etcd` object is not ready, and when the `Etcd` object is gone. The `Etcd` object,
  the Secrets that belong to it, and the keys in the etcd cluster are left as they are.

### Objects with expected names that the operator does not own

- **CP-100**: When an object with an expected name exists and is not owned by the operator, the operator leaves it as
  it is: it does not update it, does not add an owner reference to it, and does not delete it. Its metadata, its
  specification, and its data stay as they are.
- **CP-101**: The operator does not use an object with an expected name that it does not own. It gives no replica the
  contents of such a Secret, issues no certificate with a key from it, and does not count the replicas of an object
  that it does not own.
- **CP-102**: While an object with an expected name is not owned by the operator, the operator makes no progress past
  it: it starts no replica of a component that has none, changes no replica that runs, and creates no further object
  that needs the one that is in the way. Within one minute after the object is gone, the operator continues and
  creates an object of its own in its place, without any change to the `ControlPlane` object.
- **CP-103**: While an object with an expected name is not owned by the operator, the condition `NameConflict` of the
  `ControlPlane` object is `True`, and its message names the kind and the name of that object. When the condition
  becomes `True`, and whenever it comes to name another object, the operator records an event of the type `Warning`
  with the reason `NameConflict` for the `ControlPlane` object, whose note names the kind and the name of the object.
  Within one minute after no such object is left, the condition is `False`. A `ControlPlane` object for which the
  operator never found such an object has no condition `NameConflict`.
- **CP-104**: When a `ControlPlane` object is deleted, the operator does not delete an object with an expected name
  that it does not own. The deletion completes while that object is still there, and the object stays as it is.

### The Pod network range

- **CP-110**: Creating or updating a `ControlPlane` object is rejected when `spec.network.podCIDR` is missing, or is not
  an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix, such as
  `10.244.0.0/16`. The error names the field `spec.network.podCIDR`.
- **CP-111**: Creating or updating a `ControlPlane` object is rejected when `spec.network.podCIDR` and
  `spec.network.serviceCIDR` overlap, that is, when one of the two networks contains the network address of the other.
  The error names the field `spec.network.podCIDR` and says that it overlaps `spec.network.serviceCIDR`.
- **CP-112**: Updating a `ControlPlane` object is rejected when it changes `spec.network.podCIDR`. The error names the
  field.
- **CP-113**: The rejections of CP-110 to CP-112 also apply while the operator is not running.
- **CP-114**: Within one minute after a node is created in the workload cluster without `spec.podCIDR`, its
  `spec.podCIDR` and `spec.podCIDRs` hold one network with the prefix length 24 that lies inside the
  `spec.network.podCIDR` of the `ControlPlane` object. No two nodes that exist at the same time hold overlapping
  networks. A network of a node that is deleted may be given to a node that is created later.

### Bootstrap tokens

- **CP-120**: The API server authenticates a request whose bearer token is `<id>.<secret>` of a bootstrap token that
  is not expired and has `usage-bootstrap-authentication` set to `true`. The user of the request is
  `system:bootstrap:<id>`, and its groups are `system:bootstrappers`, `system:authenticated`, and the groups that
  `auth-extra-groups` of the token lists. A self subject review made with the token answers exactly that.
- **CP-121**: A request whose bearer token has the form `<id>.<secret>` is answered with the HTTP status 401 when no
  bootstrap token with that `<id>` exists, when the secret differs from `token-secret`, when the bootstrap token is
  expired, or when its `usage-bootstrap-authentication` is not `true`.
- **CP-122**: While the ConfigMap `cluster-info` of the namespace `kube-public` exists in the workload cluster, it
  holds, for every bootstrap token that is not expired and has `usage-bootstrap-signing` set to `true`, the key
  `jws-kubeconfig-<id>`, whose value is a JSON Web Signature in compact form with a detached payload, made with the
  algorithm `HS256` and the key `<id>.<secret>` over the value of the key `kubeconfig` of the same ConfigMap. Such a
  key appears within one minute after the bootstrap token is created or the ConfigMap is created or its `kubeconfig`
  changes, and disappears within one minute after the bootstrap token is deleted or expires, or after its
  `usage-bootstrap-signing` stops being `true`. The ConfigMap holds no key `jws-kubeconfig-<id>` for any other `<id>`.
- **CP-123**: Within two minutes after a bootstrap token expires, its Secret is deleted from the workload cluster. A
  bootstrap token without `expiration`, and one whose `expiration` has not passed, is not deleted.

### Signing certificates

- **CP-130**: Within one minute after a CertificateSigningRequest of the workload cluster with the `signerName`
  `kubernetes.io/kube-apiserver-client-kubelet`, `kubernetes.io/kubelet-serving`, or
  `kubernetes.io/kube-apiserver-client` is approved, its `status.certificate` holds a certificate that is signed by
  the cluster authority, has the subject and the public key of the request, and is valid from the time it was issued,
  or up to five minutes before, for 365 days, or for `spec.expirationSeconds` of the request when that is shorter. A
  request that is not approved, or that is denied or failed, gets no certificate.
- **CP-131**: A CertificateSigningRequest is approved without anyone approving it, and then signed as CP-130 says,
  when its `signerName` is `kubernetes.io/kube-apiserver-client-kubelet`, its subject is `system:node:<node name>` in
  the organization `system:nodes`, its usages are `client auth`, alone or with `digital signature` and
  `key encipherment`, and it was created either by a bootstrap token in the joining group or by the user
  `system:node:<node name>` of the same node name. Any other request, including one for the signers
  `kubernetes.io/kubelet-serving` and `kubernetes.io/kube-apiserver-client`, stays without an approval until someone
  approves it.
- **CP-132**: Of the private keys of the authorities and the private key of the service accounts, the replicas of the
  controller manager get the key of the cluster authority and the key of the service accounts, the replicas of the API
  server get the key of the service accounts, and no replica of any component gets any other: the scheduler gets none
  of them, and no replica gets the key of the front proxy authority or of the etcd authority. None of these keys is
  written into the workload cluster or into a virtual machine.
- **CP-133**: Within one minute after a Secret of the type `kubernetes.io/service-account-token` whose annotation
  `kubernetes.io/service-account.name` names a ServiceAccount of its namespace is created in the workload cluster, the
  Secret holds `token`, `ca.crt`, and `namespace`. `token` is a JSON Web Token that verifies with the public key of
  CP-012, and every replica of the API server accepts it as that ServiceAccount. `ca.crt` is the certificate of the
  cluster authority, and `namespace` the namespace of the Secret.

### Reaching kubelets

- **CP-140**: The operator creates the Secret `<name>-apiserver-kubelet-client` of the type `kubernetes.io/tls`. Its
  `tls.crt` is a certificate with the common name `kube-apiserver-kubelet-client` and no organization, signed by the
  cluster authority, valid for ten years as CP-010 to CP-017 mean it, and valid for client authentication. Its
  `tls.key` is the matching private key.
- **CP-141**: The Secret of CP-140 is one of the Secrets that CP-018, CP-019, CP-090, CP-091, and CP-100 to CP-104
  name, as the Secrets of CP-010 to CP-017 are: its serial number is not the one of any other certificate, its
  contents do not change once it exists, it is deleted in the last step of a deletion, and a Secret of that name that
  the operator does not own is left as it is and stops the operator as those requirements say. It does not wait for
  the `Etcd` object.
- **CP-142**: When the API server connects to the kubelet of a node, such as for the logs of a Pod, `exec`,
  `port-forward`, or the proxy of a node, it connects to the address of the node on the kubelet port, and
  authenticates with the certificate of CP-140.

### Objects in the workload cluster

In CP-150 to CP-156, the **objects for joining** are the objects that CP-150 to CP-153 describe, and a field that
one of those requirements gives a value is a **field for joining**. A Role and its RoleBinding, and a ClusterRole and
its ClusterRoleBinding, have the same name unless the requirement says otherwise.

- **CP-150**: The workload cluster has the ConfigMap `cluster-info` of the namespace `kube-public`. Its key
  `kubeconfig` holds a kubeconfig with exactly one cluster, whose server is `https://` followed by the host and the
  port of the endpoint and whose certificate authority is the certificate of the cluster authority, given as data.
  The kubeconfig holds no credentials: no client certificate, no key, no token, and no password. The Role
  `kubeadm:bootstrap-signer-clusterinfo` of the namespace `kube-public` allows `get` on the ConfigMap `cluster-info`
  and nothing else, and its RoleBinding gives it to the user `system:anonymous`. A request without credentials for
  that ConfigMap is answered with it, and one for the list of ConfigMaps of `kube-public` with the HTTP status 403.
- **CP-151**: The workload cluster has the ConfigMap `kubeadm-config` of the namespace `kube-system`. Its key
  `ClusterConfiguration` holds a YAML document of the `apiVersion` `kubeadm.k8s.io/v1beta4` and the `kind`
  `ClusterConfiguration` with these fields and no others: `clusterName` is the name of the `ControlPlane` object,
  `kubernetesVersion` is the version in the workload cluster (CP-266), `controlPlaneEndpoint` is the host and the port
  of the endpoint joined by a colon, and `networking` has `serviceSubnet` set to `spec.network.serviceCIDR`,
  `podSubnet` set to `spec.network.podCIDR`, and `dnsDomain` set to `cluster.local`. The Role
  `kubeadm:nodes-kubeadm-config` of the namespace `kube-system` allows `get` on that ConfigMap and nothing else, and
  its RoleBinding gives it to the joining group and to the group `system:nodes`.
- **CP-152**: The workload cluster has the ConfigMap `kubelet-config` of the namespace `kube-system`. Its key
  `kubelet` holds a YAML document of the `apiVersion` `kubelet.config.k8s.io/v1beta1` and the `kind`
  `KubeletConfiguration` with these fields and no others: `authentication.anonymous.enabled` is `false`,
  `authentication.webhook.enabled` is `true`, `authentication.x509.clientCAFile` is `/etc/kubernetes/pki/ca.crt`,
  `authorization.mode` is `Webhook`, `cgroupDriver` is `systemd`, `clusterDNS` lists the tenth address of
  `spec.network.serviceCIDR` after the network address, such as `10.96.0.10` for `10.96.0.0/16`, `clusterDomain` is
  `cluster.local`, and `rotateCertificates` is `true`. The Role `kubeadm:kubelet-config` of the namespace
  `kube-system` allows `get` on that ConfigMap and nothing else, and its RoleBinding gives it to the joining group and
  to the group `system:nodes`.
- **CP-153**: The workload cluster has these ClusterRoleBindings:

  | ClusterRoleBinding | ClusterRole | Subject |
  |---|---|---|
  | `kubeadm:kubelet-bootstrap` | `system:node-bootstrapper` | The joining group |
  | `kubeadm:node-autoapprove-bootstrap` | `system:certificates.k8s.io:certificatesigningrequests:nodeclient` | The joining group |
  | `kubeadm:node-autoapprove-certificate-rotation` | `system:certificates.k8s.io:certificatesigningrequests:selfnodeclient` | The group `system:nodes` |
  | `kubeadm:get-nodes` | `kubeadm:get-nodes`, which allows `get` on nodes and nothing else | The joining group |
  | `kubernetesimal:apiserver-kubelet-client` | `system:kubelet-api-admin` | The user `kube-apiserver-kubelet-client` |

- **CP-154**: The operator writes the objects for joining within one minute after the condition `Available` becomes
  `True` for the first time. Afterwards, while `Available` is `True`, it writes an object for joining again within
  one minute after the object is deleted or a field for joining is changed. It leaves the other fields of these
  objects as they are, such as the keys `jws-kubeconfig-<id>` of CP-122 and labels and annotations that others add.
  An object for joining that exists before the operator writes it, such as one that a user created, is treated the
  same way: its fields for joining are overwritten, and its other fields are left. While `Available` is `False`,
  reconciling the `ControlPlane` object writes nothing into the workload cluster, and nothing of the control plane
  waits for these objects. What the operator does in the workload cluster for other kinds while `Available` is
  `False` is for the specification of each such kind to say, such as the
  [specification of node pools](../nodepool/spec.md).
- ~~**CP-155**~~: Removed, superseded by CP-191, which adds the add-on objects and leaves what other kinds write to
  their own specifications. No test claimed it.
- **CP-156**: Deleting a `ControlPlane` object makes no request to the API server of its workload cluster, and does
  not wait for it. The objects for joining stay in the etcd cluster, as CP-092 says of all objects of the workload
  cluster.

### kube-proxy and cluster DNS

In CP-160 and CP-161, an object of the namespace `kube-system` of the workload cluster is named without its
namespace, and a ClusterRole and its ClusterRoleBinding have the same name unless the requirement says otherwise. "On
every node" means that the DaemonSet tolerates every taint, so that it has a Pod on each node, whatever its taints.

- **CP-160**: The workload cluster has the DaemonSet `kube-proxy`, which runs kube-proxy of the image and the version of
  [the table of the add-ons](#what-a-control-plane-needs-from-its-environment) on every node, on the network of the
  node. kube-proxy runs in the mode `iptables`, with `clusterCIDR` set to `spec.network.podCIDR`, and reads its
  configuration from the ConfigMap `kube-proxy`. It reaches the API server at the endpoint, accepts only a server whose
  certificate the cluster authority signed, and authenticates with a token of the ServiceAccount `kube-proxy`. The
  ClusterRoleBinding `kubeadm:node-proxier` gives that ServiceAccount the ClusterRole `system:node-proxier`.
- **CP-161**: The workload cluster has the Deployment `coredns` with two replicas, which runs CoreDNS of the image and
  the version of the table of the add-ons with the ServiceAccount `coredns`, and the Service `kube-dns` of the type
  `ClusterIP` with the DNS address and the ports `dns` (53, UDP), `dns-tcp` (53, TCP), and `metrics` (9153, TCP), which
  selects the Pods of `coredns`. Its ConfigMap `coredns` has the key `Corefile`: CoreDNS answers for `cluster.local`,
  `in-addr.arpa`, and `ip6.arpa` from the objects of the workload cluster, and forwards every other name to the name
  servers of the node it runs on. The ClusterRole `system:coredns` allows `list` and `watch` on Services,
  EndpointSlices, Pods, and Namespaces, and nothing else, and its ClusterRoleBinding gives it to that ServiceAccount.
- **CP-162**: Once a network plugin is installed as the Background says, and both replicas of `coredns` are ready, a
  Pod of the workload cluster on any node, with the default DNS policy:
  - reaches a Service of the workload cluster at its address and port, with TCP and with UDP, and is answered by a Pod
    that the Service selects, on the same node or on another;
  - resolves `<service>.<namespace>.svc.cluster.local`, and `<service>` within its own namespace, to the address of a
    Service of the workload cluster, and the name of a Pod behind a headless Service to the address of that Pod;
  - resolves a name outside `cluster.local` that the name servers of its node resolve, to the same addresses;
  - reaches the API server at `https://kubernetes.default.svc`, accepts its certificate with the `ca.crt` of its
    ServiceAccount, and is authenticated with the token of its ServiceAccount.
- **CP-163**: While `spec.network.serviceCIDR` or `spec.network.podCIDR` contains one of the management addresses, the
  operator writes no add-on object into the workload cluster, and leaves the add-on objects that are already there as
  they are. The condition of CP-180 says which address it is. The objects for joining are written as CP-154 says. Within
  one minute after no management address is contained any more, such as after the operator moved to another Pod, the
  operator writes the add-on objects as CP-190 says.

### The tunnel

- **CP-170**: The operator creates the Secret `<name>-konnectivity-server` of the type `Opaque`. Its `value` is a
  kubeconfig as in CP-016, whose client certificate has the common name `system:konnectivity-server` and no
  organization. The Secret is one of the Secrets that CP-018, CP-019, CP-090, CP-091, and CP-100 to CP-104 name, as
  CP-141 says of the Secret of CP-140, and does not wait for the `Etcd` object.
- **CP-171**: Each replica of the API server has a konnectivity server of the image and the version of the table of the
  add-ons next to it, and sends to it every connection it makes to a kubelet, a Pod, a Service, a webhook, or an
  aggregated API server of the workload cluster. The connections of CP-021 to the etcd cluster do not go through it.
  The Service `<name>-apiserver` has, besides the port of CP-050, the port `konnectivity` on port 8132, on which the
  konnectivity servers accept agents and present the certificate of CP-013. A replica of the API server is ready, as
  CP-060 counts it, whether or not an agent is connected to its konnectivity server.
- **CP-172**: A konnectivity server accepts an agent only when the agent presents a token of the ServiceAccount
  `konnectivity-agent` of the namespace `kube-system` of the workload cluster with the audience
  `system:konnectivity-server`, which the API server accepts. It checks the token with the identity of CP-170, which
  the workload cluster gives what that needs: the ClusterRoleBinding `kubernetesimal:konnectivity-server` gives the
  user `system:konnectivity-server` the ClusterRole `system:auth-delegator`, and the Role
  `kubernetesimal:konnectivity-server` of `kube-system` allows that user `get`, `list`, `watch`, `create`, `update`,
  and `delete` on Leases there, and nothing else, through a RoleBinding of the same name. An agent with any other token,
  or with none, is not accepted.
- **CP-173**: The workload cluster has the DaemonSet `konnectivity-agent` of the namespace `kube-system`, which runs
  the agent of the image and the version of the table of the add-ons on every node, as CP-160 means it, on the network
  of the node and with the name servers of the node, with the ServiceAccount `konnectivity-agent` and a token of the
  audience `system:konnectivity-server`. The agent connects to the endpoint host on port 8132, accepts only a server
  whose certificate the cluster authority signed, and names the address of its node, as the `Node` object reports
  it, as the address it serves. Its Pod is ready while the agent is connected to at least one konnectivity server.
  The Role `kubernetesimal:konnectivity-agent` of `kube-system` allows that ServiceAccount `get`, `list`, and `watch`
  on Leases there, and nothing else, through a RoleBinding of the same name.
- **CP-174**: Within one minute after a replica of the API server becomes ready, and within one minute after the Pod
  of an agent becomes ready, that agent is connected to the konnectivity server of every ready replica of the API
  server. That also holds after `spec.replicas` changes, without a replica of the API server being restarted for it,
  so CP-080 still holds.
- **CP-175**: While the agent of a node is connected to every konnectivity server, the API server reaches, through
  the tunnel, whichever replica serves the request:
  - the kubelet of that node, as CP-142 says, through the agent of that node;
  - a Pod on any node, for `pods/proxy`;
  - a Service of the workload cluster, for `services/proxy`;
  - a validating or mutating admission webhook whose `clientConfig` names a Service of the workload cluster, at an
    endpoint of that Service as CP-176 says, which is called for the requests it matches;
  - an aggregated API server that an APIService names through a Service of the workload cluster, at an endpoint of
    that Service as CP-176 says, whose API the API server then serves.

  A connection to the address of a node goes through the agent of that node. Any other connection goes through any
  agent.
- **CP-176**: The API server connects to a webhook or an aggregated API server that a Service names (CP-175) at an
  endpoint of that Service, not at the address of the Service: the replica that makes the call takes the address and
  the port of one endpoint that the EndpointSlices of the Service mark as ready, as the replica has seen them, and
  connects to that address through the tunnel. kube-proxy of the nodes plays no part in such a call, so it works as
  soon as the replica has seen a ready endpoint. While the replica sees none, it opens no connection: a call to a
  webhook fails with an error that says `no endpoints available for service`, and an APIService whose Service has no
  ready endpoint has the condition `Available` `False`, and requests to its API are answered with the status 503. The
  Service has the type `ClusterIP`, `NodePort`, or `LoadBalancer`, with or without a selector.

### Status of the add-ons and the tunnel

- **CP-180**: Once the condition `Available` has been `True` for the first time, the `ControlPlane` object has the
  conditions `AddonsReady` and `TunnelReady`, and keeps them. Before that, it has neither. CP-064 applies to them,
  except that the `reason` of each is the one that the table below gives for its `type`, its `status`, and the first
  case, from the top, that applies. "Every node" is every `Node` object of the workload cluster, and a Pod is ready
  when its condition `Ready` is `True`.

  | Condition | Status | Reason | Case |
  |---|---|---|---|
  | `AddonsReady`, `TunnelReady` | `False` | `Deleting` | Deletion of the `ControlPlane` object has been requested. |
  | `AddonsReady`, `TunnelReady` | `False` | `WorkloadUnreachable` | The condition `Available` is `False`. |
  | `AddonsReady`, `TunnelReady` | `False` | `AddressRangeOverlap` | A management address is in a range, as CP-163 says. The message names the address and the field. |
  | `AddonsReady`, `TunnelReady` | `False` | `NoNodes` | The workload cluster has no node. |
  | `AddonsReady` | `False` | `KubeProxyNotReady` | A node has no ready Pod of the DaemonSet `kube-proxy`. |
  | `AddonsReady` | `False` | `NetworkPluginNotReady` | `spec.network.plugin` is `Cilium`, and a node has no ready Pod of the DaemonSet `cilium`, or no Pod of the Deployment `cilium-operator` is ready. |
  | `AddonsReady` | `False` | `ClusterDNSNotReady` | No Pod of the Deployment `coredns` is ready. One ready Pod is enough for `True`: cluster DNS then answers. |
  | `AddonsReady` | `True` | `AddonsReady` | None of the above. |
  | `TunnelReady` | `False` | `AgentsNotReady` | A node has no ready Pod of the DaemonSet `konnectivity-agent`. |
  | `TunnelReady` | `True` | `AgentsReady` | None of the above. |

- **CP-181**: When the reason is `KubeProxyNotReady`, `NetworkPluginNotReady`, or `AgentsNotReady`, the message names
  each node, up to ten, that has no ready Pod of the DaemonSet, and for each says why: that it has no Pod of the
  DaemonSet, the `reason` of the waiting or terminated state of a container of that Pod, such as `ErrImagePull` or
  `CrashLoopBackOff`, or that the containers run but the Pod is not ready. When the reason is `NetworkPluginNotReady`
  and no Pod of `cilium-operator` is ready, the message also says that, and why, in the same way. When the reason is
  `ClusterDNSNotReady`, the message says the same of the Pods of `coredns`, and, while `spec.network.plugin` is `None`,
  that a network plugin may be missing when no node is ready. The operator reads all of it from the API server,
  without the tunnel.
- **CP-182**: While the condition `Available` is `True`, the conditions of CP-180 show a change in the workload cluster
  that changes their status, reason, or message within one minute. When `Available` becomes `False`, they become
  `False` with the reason `WorkloadUnreachable` within the bound of CP-065. They do not change the condition
  `Available`, and nothing of the control plane waits for them.

### Writing the add-on objects

- **CP-190**: The operator writes the add-on objects as CP-154 says of the objects for joining, with the fields that
  the operator's entry in `metadata.managedFields` lists as its **fields of the add-ons**: within one minute after the
  condition `Available` becomes `True` for the first time, unless CP-163 applies; again within one minute after one is
  deleted or a field of the add-ons is changed, while `Available` is `True`; and over an object that exists before the
  operator writes it, whose other fields it leaves. When a release of the operator changes an add-on object, such as
  a version of the table of the add-ons, the operator writes the new form within one minute after it starts.
- **CP-191**: Reconciling a `ControlPlane` object creates, changes, and deletes no object of the workload cluster
  other than the objects of the control plane in the workload cluster. Every object of the workload cluster whose
  `metadata.managedFields` has an entry of the field manager `kubernetesimal-controlplane-reconciler`, under which the
  operator reconciles `ControlPlane` objects, is one of them. This requirement does not limit what the operator writes
  into the workload cluster for other kinds: the specification of each such kind, such as the
  [specification of node pools](../nodepool/spec.md), says what it writes there. The Leases that the konnectivity
  servers write are theirs, not the operator's. The objects that Cilium creates are Cilium's: the operator does not
  write, change, or delete them, whatever their names, and neither does it undo what the Cilium agents and the Cilium
  operator write into other objects of the workload cluster under their own names, such as the taints and the
  conditions of nodes or an annotation of the ConfigMap `cilium-config`.
- **CP-192**: Deleting a `ControlPlane` object leaves the add-on objects in the etcd cluster, as CP-156 says of the
  objects for joining, and stops the konnectivity servers with the replicas of the API server.

### Replacing the Pods of an add-on

CP-193 to CP-197 say when the Pods of an add-on are replaced because of what the operator writes, and when they are
not. They hold for kube-proxy, CoreDNS, and the agents of the tunnel, and, with `Cilium`, for the Cilium agents and the
Cilium operator. In them, a Pod is **of the Pod template** of its DaemonSet or Deployment when the workload cluster
created it from that Pod template as it is now, and not from an earlier one.

- **CP-193**: When the data that the operator writes into the ConfigMap `kube-proxy`, `coredns`, or
  `konnectivity-agent` differs from the data it wrote there before, the operator changes the Pod template of the
  DaemonSet or the Deployment whose Pods read that ConfigMap (the DaemonSet `kube-proxy`, the Deployment `coredns`, or
  the DaemonSet `konnectivity-agent`) in the same write of the add-on objects, within the bounds of CP-190, so that
  its Pods are replaced with Pods that run with the new data. This holds whatever makes the data differ: a release of
  the operator that writes another configuration, or a change of the `ControlPlane` object that changes what the
  operator writes. When the operator writes the same data as before, also when it puts back a field of the ConfigMap
  that someone else changed, the Pod template does not change, and no Pod is replaced for it. CP-207 says the same of
  Cilium.
- **CP-194**: After the operator has changed the Pod template of a DaemonSet or a Deployment of an add-on, by CP-193,
  by CP-207, or because a release of the operator or a change of the `ControlPlane` object changes something else of
  the Pod template, such as the image, the Pods are replaced without anything done by the user, such as a restart. In
  a workload cluster of up to ten nodes in which, when the operator makes the write, every node is `Ready` and every
  Pod of the DaemonSet or the Deployment is ready, this holds within 15 minutes after the write: every node has a
  Pod of the DaemonSet, or the Deployment has the number of its replicas, every such Pod is of the Pod template, is
  ready, and runs with the configuration that the operator wrote, and no other Pod of the DaemonSet or the Deployment
  is left. The replacement does not need the operator once the write is made: it goes on while the operator restarts
  and while it is not running.
- **CP-195**: While the Pods of the DaemonSet `kube-proxy`, `konnectivity-agent`, or `cilium` are replaced because the
  operator changed its Pod template, they are replaced one node at a time: a ready Pod of the DaemonSet is stopped only
  while every other node has a ready Pod of the same DaemonSet, the Pod that replaces it is created on its node only
  after it is gone, and at most one node at a time has no ready Pod of the DaemonSet because of the replacement. While
  the Pods of the Deployment `coredns` are replaced, at least one of its Pods is ready at every moment. Each DaemonSet
  and Deployment is counted by itself: the Pods of two add-ons may be replaced on two nodes at the same time. The
  operator writes what this takes as fields of the add-ons, so that a change of them by someone else is put back as
  CP-190 says.
- **CP-196**: When a Pod that replaces another as CP-195 says does not become ready, the replacement stops at that
  node: no ready Pod of the DaemonSet on another node is stopped, and the Pods of the other nodes keep running with the
  configuration they have, for as long as that Pod is not ready. The same holds while a node has no ready Pod of the
  DaemonSet for another reason, such as a node that is not `Ready`. The conditions of CP-180 then name that node as
  CP-181 says. Once every node that was replaced has a ready Pod, the replacement goes on without a new write of the
  operator. When a new Pod of the Deployment `coredns` does not become ready, one Pod of `coredns` that was ready
  before stays.
- **CP-197**: The operator replaces the Pods of an add-on only by changing its Pod template as CP-193, CP-194, and
  CP-207 say. Reconciling a `ControlPlane` object deletes no Pod of the workload cluster, and:
  - A write of the add-on objects that changes nothing, which is every write of a running operator whose add-on
    objects are as it wrote them, the first write after the operator restarts, and the first write of a release that
    writes an add-on as the release before did, changes no Pod template: `metadata.generation` of the DaemonSet or the
    Deployment stays as it is, and no Pod is replaced.
  - The operator leaves the annotations of a Pod template that it does not write itself. When a user restarts an
    add-on with `kubectl rollout restart`, which sets the annotation `kubectl.kubernetes.io/restartedAt` of the Pod
    template, the Pods are replaced once, as CP-195 says, and the operator neither removes nor changes that
    annotation, in that minute or with any later write, also not with a write of CP-193 or CP-207. No Pod is replaced
    a second time because of it.

Note: the first release of the operator that meets CP-193 writes another Pod template for kube-proxy, CoreDNS, and the
agents of the tunnel than the release before it, also for a cluster whose configuration it does not change, because the
Pod template now says which configuration it belongs to. With that release the Pods of these three add-ons are
replaced once in every workload cluster that exists, as CP-194 and CP-195 say. That is a change of an add-on object by
a release (CP-190), not a write that changes nothing (CP-197).

### The network plugin

In CP-200 to CP-209, an object of the namespace `kube-system` of the workload cluster is named without its namespace,
as in CP-160. "With `Cilium`" means while `spec.network.plugin` is `Cilium`, and "with `None`" while it is `None`.

- **CP-200**: Creating or updating a `ControlPlane` object is rejected when `spec.network.plugin` is missing, or is not
  one of `Cilium` and `None`. The field has no default. The error names the field `spec.network.plugin`. A
  `ControlPlane` object without `spec.network` is rejected with an error that names `spec.network`.
- **CP-201**: Updating a `ControlPlane` object is rejected when it changes `spec.network.plugin`. The error names the
  field.
- **CP-202**: The rejections of CP-200 and CP-201 also apply while the operator is not running.
- **CP-203**: With `Cilium`, the add-on objects include the **objects of Cilium**, and the operator writes them as
  CP-190 says of all add-on objects: the Namespace `cilium-secrets`; the ServiceAccounts `cilium` and
  `cilium-operator`, the ConfigMap `cilium-config`, the DaemonSet `cilium`, and the Deployment `cilium-operator`; the
  ClusterRoles `cilium` and `cilium-operator` and the ClusterRoleBindings of the same names; the Roles
  `cilium-config-agent` and `cilium-operator-ztunnel` and the RoleBindings of the same names; and the Role and the
  RoleBinding `cilium-tlsinterception-secrets` of the namespace `cilium-secrets`. They are these objects and no
  others:
  - The DaemonSet `cilium` runs the Cilium agent of the image and the version of the table of the add-ons on every
    node, as CP-160 means it, on the network of the node, with the ServiceAccount `cilium`.
  - The Deployment `cilium-operator` has one replica, and runs the Cilium operator of the image and the version of the
    table of the add-ons, on the network of its node, with the ServiceAccount `cilium-operator`.
  - The ConfigMap `cilium-config` has the keys `routing-mode` set to `tunnel`, `tunnel-protocol` to `vxlan`, `ipam`
    to `kubernetes`, `kube-proxy-replacement` to `false`, `cni-chaining-mode` to `portmap`, `enable-l7-proxy` to
    `false`, and `enable-hubble` to `false`.
  - The RoleBindings and the ClusterRoleBindings give the ServiceAccounts `cilium` and `cilium-operator` what the
    table of the permissions of Cilium under [Permission changes](#permission-changes) lists, and nothing else.

  The add-on objects of CP-160, CP-161, CP-172, and CP-173 are the same with `Cilium` as with `None`.
- **CP-204**: With `None`, the operator writes no object of a network plugin: the add-on objects are those of CP-160,
  CP-161, CP-172, and CP-173, and no object that CP-203 names has an entry of the field manager
  `kubernetesimal-controlplane-reconciler`. An object of such a name that someone else created is left as it is.
- **CP-205**: With `Cilium`, once the Pods of the DaemonSet `cilium` and of the Deployment `cilium-operator` are
  ready, a node that joins becomes ready without anything installed by the user, and a Pod of the workload cluster
  that does not run on the network of its node:
  - has an address from the `spec.podCIDR` of its node (CP-114);
  - reaches a Pod on another node at that Pod's address, over the network of the nodes, which routes only the
    addresses of the nodes;
  - reaches an address outside `spec.network.podCIDR` and `spec.network.serviceCIDR` that its node reaches, such as a
    Pod of the management cluster, which sees the address of the node as the source.

  CP-162 then holds, without the precondition of a network plugin that the user installs.
- **CP-206**: With `Cilium`, a NetworkPolicy of the workload cluster is enforced: once a NetworkPolicy that selects a
  Pod and allows ingress only from Pods with a given label exists, a Pod without that label, on the same node or on
  another, cannot connect to the selected Pod, and a Pod with that label can. A new or changed NetworkPolicy is
  enforced within one minute, with one exception. On a node whose Pod of the DaemonSet `cilium` is being replaced as
  CP-195 says, a NetworkPolicy that is created or changed after that Pod was stopped and before the Pod that replaces
  it is ready is enforced on that node only some time after the new Pod is ready, and within one minute after it is
  ready. Until then, a connection to or from a Pod of that node that the new or changed NetworkPolicy forbids may
  still be made. On every other node the one minute holds. A NetworkPolicy that existed when the Pod was stopped, and
  is not changed meanwhile, stays enforced on that node while the Pod is replaced: at no moment does a Pod that it
  keeps out connect.
- **CP-207**: With `Cilium`, when the data that the operator writes into the ConfigMap `cilium-config` differs from the
  data it wrote there before, such as after a release of the operator changed the configuration, the operator changes
  the Pod templates of the DaemonSet `cilium` and of the Deployment `cilium-operator` in the same write of the add-on
  objects, so that their Pods are replaced with Pods that run with the new data. When the operator writes the same
  data as before, also when it puts back a field of `cilium-config` that someone else changed, neither Pod template
  changes, and no Pod is replaced for it.
- **CP-208**: Whenever the operator writes the add-on objects as CP-190 says, which includes within one minute after a
  release of the operator starts, it also deletes from the workload cluster each retired add-on object whose
  `metadata.managedFields` has an entry of the field manager `kubernetesimal-controlplane-reconciler`. It leaves a
  retired add-on object without such an entry as it is, and deletes nothing else for it. While CP-163 applies, or the
  condition `Available` is `False`, it deletes nothing. With `None`, it deletes no object that an earlier release
  wrote as an object of Cilium. It never deletes a Secret or a PersistentVolumeClaim this way: a retired add-on object
  of one of these two kinds is left as it is, also with such an entry, as UPG-034 of the
  [specification of upgrades](../upgrade/spec.md) says.
- **CP-209**: With `Cilium`, the operator writes no CustomResourceDefinition. The CustomResourceDefinitions of the API
  group `cilium.io` that the Cilium agents wait for are created by the Cilium operator, and once the Pods of the
  DaemonSet `cilium` are ready, neither they nor any object of their kinds has an entry of the field manager
  `kubernetesimal-controlplane-reconciler`. The operator does not delete them or the objects of their kinds, also not
  when a release of the operator changes the version of Cilium (CP-208), and not when the `ControlPlane` object is
  deleted (CP-192).

CP-252 and CP-253 are about a **host port**: the `hostPort` of a container port of a Pod of the workload cluster that
does not run on the network of its node. They hold for the protocols TCP and UDP, and for a Pod that was created
after the Pod of the DaemonSet `cilium` on its node became ready with `cni-chaining-mode` set to `portmap` (CP-203).

- **CP-252**: With `Cilium`, once a Pod with a host port is ready, a connection to the host port reaches the
  container port of that Pod:
  - when the port names no `hostIP`, at the address that the node of the Pod reports in its `Node` object, from
    another node, from a Pod on another node, and from the node itself, and at `127.0.0.1` from the node itself;
  - when the port names a `hostIP`, at that address, and not at another address of the node.

  Pods on the same node whose ports have the same `hostPort` and differ in the `hostIP` or in the protocol are each
  reached at their own, as the conformance test of host ports of the tested Kubernetes version checks it.
- **CP-253**: With `Cilium`, once a Pod with a host port is deleted, a connection to the host port no longer reaches
  it. A Pod that is created on the same node afterwards with the same host port is reached as CP-252 says, and no
  connection to the host port reaches the address of the Pod that is gone.

### Encrypting the data in etcd

In CP-210 to CP-249, "a replica" is a replica of the API server, and the terms are those of
[Terms](#terms): the encryption configuration, an encryption key and its name, the write key and the read keys, a
value and what it was written with, a check, and a rewrite.

#### The keys and the configuration

- **CP-210**: The encryption keys of a control plane are in the Secret `encryption-config-<etcd>` of the type
  `Opaque`, where `<etcd>` is the name of the `Etcd` object that `spec.etcdRef` names. The Secret belongs to the
  etcd cluster: its one owner reference names the `Etcd` object, with `controller: true`, and none names the
  `ControlPlane` object. Its `config.yaml` is an `EncryptionConfiguration` of `apiserver.config.k8s.io/v1` with
  exactly one entry of `resources`, for the resources `*.*`, whose providers are one `secretbox` provider with one
  or more encryption keys and, in the configurations of CP-213 that have it, `identity`. The Secret has no other
  key, and it is an object with an expected name. Its annotation
  `kubernetesimal.kkohtaka.org/retired-encryption-keys` names the retired keys (CP-233), separated by commas, and
  is absent while there is none. Only the control plane that has the etcd cluster (CP-023) creates
  it, changes it, and gives it to replicas; the operator does nothing with it for another `ControlPlane` object or
  for the `Etcd` object. It is created once the `Etcd` object is ready as CP-020 says and CP-235 allows it: before
  the first replica of a control plane that has none is started, and for a control plane whose replicas run without
  an encryption configuration before they are changed (CP-215).
- **CP-211**: An encryption key is 32 bytes that the operator reads from the random number generator of the
  operating system. Its name is `<time>-<fingerprint>`, where `<time>` is the time at which the operator created
  it, in UTC in the form `YYYYMMDDhhmmss`, and `<fingerprint>` is the first 16 hexadecimal digits, in lower case, of
  the SHA-256 of the 32 bytes, such as `20261230101500-3f9a1c0b7d2e4a55`. No two `Etcd` objects have the same key,
  the operator never writes a key under another name than its own, and it never creates a key whose time is not
  later than that of every key of the configuration.
- **CP-212**: Every replica reads the encryption configuration from the Secret and loads a changed configuration by
  itself, without being restarted or replaced. Once a control plane has a write key, an object that is created or
  changed through the API server is stored in the etcd cluster as a value that was written with the write key and
  that does not hold the data of the object in plain form. This holds for every resource that the API server
  stores: for a Secret, a ConfigMap, an Event, a Lease, and an object of a custom resource, also of one whose
  CustomResourceDefinition was created after the replicas had started.
- **CP-213**: The encryption configuration of a control plane is always one of the forms of this table, and the
  operator changes it only from one form to the next one that the table names, one change at a time.

  | Form | Providers for `*.*`, in their order | Replicas write | Replicas read | Next |
  |---|---|---|---|---|
  | `ReadKey` | `identity`, then `secretbox` with one key | plain | plain, and the key | `WriteKey` |
  | `WriteKey` | `secretbox` with one key, then `identity` | with the key | the key, and plain | `Encrypted` |
  | `Encrypted` | `secretbox` with the write key and the read keys | with the write key | every key | `Encrypted` with a new key added as the last read key; `Encrypted` with the last read key moved to the front as the write key, where that key was created later than the write key; `Encrypted` without one or more read keys |

  A Secret that the operator creates for a control plane that has no replica yet has the form `WriteKey`, and one
  that it creates for a control plane whose replicas run without an encryption configuration the form `ReadKey`. A
  Secret that exists is used in the form that it holds (CP-239).
- **CP-214**: After the operator has changed the encryption configuration, it does not change it again until every
  replica has loaded the configuration that it wrote. "Every replica" is every Pod of the API server that exists,
  also one that is not ready and one that is stopping. A replica that does not answer, or that reports another
  configuration, holds the next change back for as long as it exists. So at no time does a replica write with a key
  that another replica has not loaded, and at no time does a replica lack a way of reading (a key, or `identity`)
  that a value of the etcd cluster needs.
- **CP-215**: For a control plane whose replicas run without an encryption configuration, as a control plane that
  an earlier release of the operator created does, the operator turns the encryption on by itself, in this order,
  each step only after the one before: it creates the Secret in the form `ReadKey`; it changes the objects that run
  the API server once, so that the replicas read the configuration, which replaces them as UPG-021 says; once every
  replica has loaded the configuration, it changes it to the form `WriteKey`; once every replica has loaded that, it
  checks and rewrites the data (CP-220 to CP-226); it changes the configuration to the form `Encrypted`. The
  replicas are replaced once for all of this, and no later change of the encryption configuration, a rotation
  included, replaces or restarts a replica. The operator writes no field of the `spec` of the `ControlPlane` object
  for it.
- **CP-216**: For a control plane that has no replica yet, the operator checks before it starts the first replica
  (CP-235), the replicas start with the configuration that the Secret holds, in the form `WriteKey` when the
  operator created the Secret for them, the data is checked and rewritten as for every other control plane, and the
  configuration comes to the form `Encrypted`. For a control plane whose etcd cluster held no value before its
  first replica started, the condition `DataEncrypted` is `True` within five minutes after the condition
  `Available` is `True` for the first time.
- **CP-217**: The steps of CP-215, CP-216, and CP-232 go on through everything else that happens to a control
  plane, without a step being skipped or taken twice. When the operator restarts in the middle of a step, the new
  process goes on from the configuration that the Secret holds. When a replica is lost and replaced, when
  `spec.replicas` changes, and when the replicas are replaced because their Pod template changed, the step waits
  for the replicas that exist then (CP-214), and the change of the replicas is carried out as CP-071, CP-080, and
  UPG-021 say, without waiting for the step.

#### The check and the rewrite

- **CP-220**: In a check the operator reads every value of the workload cluster from the etcd cluster and sorts it
  by how it begins: plain, or written with a key of a name. It makes one request to the etcd cluster at a time for a
  control plane, reads at most 4 MiB of values in a second, and needs no more memory for a database of 2 GiB than
  for one of 20 MiB. It authenticates with a certificate of the etcd authority, writes nothing to the etcd cluster,
  and changes neither the `Etcd` object nor a Secret that belongs to it. A check **passes** when every value was
  written with the write key.
- **CP-221**: In a rewrite the operator sends every object of every resource that the API server stores and lets a
  client list and patch, the objects of custom resources and Events among them, an update that changes nothing.
  After it, a value that was plain or written with another key is stored as a value that was written with the write
  key, and the object is the same but for its `metadata.resourceVersion`: its `metadata.generation`, its labels,
  its annotations, its `metadata.managedFields`, its `spec`, and its `status` are as before. An object whose value
  was already written with the write key is not stored again and keeps its `metadata.resourceVersion`, so a rewrite
  that was interrupted and starts again writes only what is still left. Events, the one resource that the API
  server of `v1.37.0` serves in two API groups, `v1` and `events.k8s.io/v1`, are rewritten through one of them:
  every Event gets the update through `v1` and none through `events.k8s.io/v1`, so no Event gets two updates in
  one rewrite. **One kind of object is an exception to "the same":** an Event whose `metadata.managedFields` has an entry of the API
  version `events.k8s.io/v1`, as an Event has that a client wrote through that group. The update takes those
  entries out of its `metadata.managedFields`, and the Event is stored once and gets a new
  `metadata.resourceVersion`, also when its value was already written with the write key. Nothing else of it
  changes, and the update of a later rewrite does not store it again.
- **CP-222**: The rewrite is paced. For one control plane the operator sends one update at a time. After an update
  that stored an object again, it sends the next one no earlier than 50 milliseconds later, and no earlier than one
  second later for every 128 KiB that the object has in the answer of the API server. It sends no update while the
  condition `Available` is not `True`, and none for ten seconds after an update that was answered with the HTTP
  status 429 or a status from 500 to 599, or not at all.
- **CP-223**: The operator checks before it rewrites, and again after every rewrite. When the first check passes, it
  rewrites nothing. When the check after a rewrite does not pass, the operator rewrites and checks again every ten
  minutes, for as long as it takes, and meanwhile the configuration keeps every way of reading that a value needs.
- **CP-224**: The operator takes `identity` out of the configuration (the form `Encrypted`) only after a check
  that began after every replica had loaded the form `WriteKey` found no plain value. After every replica has
  loaded the form `Encrypted`, a plain value is not served: when something writes a plain value into the etcd
  cluster under the key of an object, a request for that object through the API server is not answered with that
  value.
- **CP-225**: While the encryption is turned on for a control plane (CP-215), and during a rotation (CP-232), no
  request on a new connection fails: the client of UPG-022 succeeds every time, from before the Secret is created,
  or before a rotation begins, until the condition `DataEncrypted` is `True` with the reason
  `Encrypted`. This holds for a control plane of one replica and for one of more, and for an etcd cluster with up to
  32 MiB of values. For more, see [Known limitations](#known-limitations).
- **CP-226**: An object that cannot be rewritten does not stop the others. When the API server rejects the update
  of an object, as an admission webhook of the workload cluster can, the operator goes on with the next object, and
  the check after the rewrite finds what is left (CP-223). Nothing of the workload cluster is deleted or changed to
  get an object rewritten.

#### Rotating the key

- **CP-230**: Creating or updating a `ControlPlane` object is rejected when `spec.encryption.rotationInterval` is
  not a duration in hours, minutes, and seconds, such as `2160h`, or is shorter than 168 hours (7 days) or longer
  than 8,760 hours (365 days), and when `spec.encryption.rotateKeysOlderThan` is not a time in the form of RFC 3339.
  Both fields are optional and can be changed and removed. The error names the field. This also applies while the
  operator is not running (CP-007). A `ControlPlane` object without `spec.encryption.rotationInterval` has the
  interval of 2,160 hours (90 days). No field turns the rotation off.
- **CP-231**: A rotation is **due** when the write key is older than the interval: at a time that the operator
  sets for each write key between the interval and eleven tenths of the interval after the creation time of the
  key, so that control planes whose keys were created together do not all rotate together. A rotation is also due,
  at once, when `spec.encryption.rotateKeysOlderThan` is not in the future and the write key was created before it:
  a user asks for a rotation by setting the field to the present time, and a time in the future asks for one at
  that time. Applying the same value again asks for nothing, because the key of the rotation is created after it.
  `status.encryption.nextRotationTime` is the earlier of the two times, and it changes within one minute after the
  interval or the field changes. The operator never changes the two fields.
- **CP-232**: Within one minute after a rotation is due and nothing of CP-247 holds it back, the operator begins
  it, and carries it out in this order, each step only after every replica has loaded the one before: it creates a
  key and adds it as the last read key; it waits for a backup that holds the key, where CP-248 asks for one; it
  makes that key the write key, and the earlier write key the first read key; it checks and rewrites the data
  (CP-220 to CP-226). One rotation is carried out at a time, and a rotation that becomes due during another one
  begins after it.
- **CP-233**: A read key is **retired** when it was created earlier than the write key, and a check that began
  after every replica had loaded the current write key, and after the last restore of the etcd cluster
  (`status.lastRestore` of the `Etcd` object, BKP-072), found no value that was written with it. The operator
  records the retired keys in the annotation of CP-210, in the same Secret as the keys, so that whoever reads the
  Secret reads both as they were at one moment. `status.encryption.keysInUse` names the keys of the configuration
  that are not retired: every key that a value of the etcd cluster may have been written with, and the key of a
  rotation that is not the write key yet. A retired key stays in the configuration, as a read key, while a backup
  needs it. The operator removes a read key from the configuration only when it is retired, and no `EtcdBackup`
  object whose `spec.etcdRef` names the `Etcd` object needs it. A backup **needs** the keys that its
  `status.requiredEncryptionKeys` names (BKP-096), from the moment the list is recorded, while it has not ended and
  once it is complete. A backup that is failed, and one that is being deleted, needs none. What a backup shows in
  `status.snapshot.encryptionKeys` (BKP-033) keeps no key. Within five minutes after a key is retired and no backup
  needs it, the key is gone from the configuration. The write key is never removed, and no key is removed while a
  value of the etcd cluster, or the snapshot of a backup that is kept, was written with it.
- **CP-234**: Within one minute after the `Etcd` object reports another restore in `status.lastRestore` than the
  one that the last check knew, no key of the configuration is retired any more (CP-233), and the operator checks
  again, and rewrites when the check does not pass, as CP-223 says. Until that check has ended, it removes no key
  and begins no rotation.
- **CP-247**: The operator begins no rotation, and changes the configuration for none, while one of these holds: the condition
  `DataEncrypted` is not `True` with the reason `Encrypted`, or, during a rotation, with a reason of that rotation,
  so a rewrite that has not ended or is stalled holds the next rotation back; a replica has not loaded the
  configuration that the Secret holds; the condition `Available` is not `True`, or `status.readyReplicas` is not
  `spec.replicas`, as while the replicas are replaced; the condition `Ready` of the `Etcd` object is not `True`; the
  etcd cluster is under restore, or the check after a restore has not ended (CP-234); or a backup of the `Etcd`
  object has a Job and has not ended. Within one minute after none of them holds, the rotation goes on. A rotation
  that is held back changes nothing of the configuration, and the replicas keep writing with the write key that
  they have.
- **CP-248**: While the `Etcd` object has backup settings with an `interval`, the key of a rotation becomes the
  write key only after a complete backup of the `Etcd` object exists whose bundle holds it (BKP-097), so that the
  keys of every value in the etcd cluster are in the storage, wrapped, before a value is written with them. The
  operator does not wait for the next scheduled backup: BKP-098 creates one at once. While no such backup becomes
  complete, as while backups fail, the rotation waits for as long as it takes, the replicas keep writing with the
  earlier write key, and the condition `DataEncrypted` is `True` with the reason `WaitingForBackup`. For an `Etcd`
  object without backup settings, or with backup settings without an `interval`, the rotation does not wait.
- **CP-249**: When a rotation is due and has not begun, or has begun and not made its key the write key, for 24
  hours, the operator records an event of the type `Warning` with the reason `RotationOverdue` for the
  `ControlPlane` object, whose note says what holds the rotation back, and again every 24 hours while it lasts.

#### When the keys are lost

- **CP-235**: Before the operator starts the first replica of a control plane that has none, and before it creates
  the Secret, a check has ended, so that it knows which keys the values of the etcd cluster need. The operator
  creates an encryption key, other than for a rotation, only when no Secret `encryption-config-<etcd>` exists,
  `status.encryption` names no key, and that check found no value that begins with `k8s:enc:`. A control plane
  **needs** a key while `status.encryption` names it as the write key or a read key, or the last check found a
  value that was written with it.
- **CP-236**: While the control plane needs a key and the Secret does not exist, or the Secret is owned by the
  operator and its configuration lacks a key that the control plane needs, the operator creates no key and no
  Secret, changes no configuration, starts no replica of a control plane that has none, and changes no replica
  that runs. The condition `DataEncrypted` is `False` with the reason `KeysMissing`, and its message names the keys
  that are missing. The condition `Available` says what CP-062 says.
- **CP-237**: While the Secret is owned by the operator and its `config.yaml` is not an encryption configuration of
  CP-210 in a form of CP-213, or holds a key whose name is not the one that CP-211 gives its bytes, the operator
  changes nothing of it, as in CP-236, and the condition `DataEncrypted` is `False` with the reason
  `ConfigurationInvalid` and a message that says what is wrong without a byte of a key.
- **CP-238**: A user brings lost keys back by creating the Secret again from a copy. While the control plane needs
  a key and no Secret `encryption-config-<etcd>` exists that the operator owns, a Secret of that name that has no
  entry in `metadata.ownerReferences`, whose `config.yaml` is a configuration of CP-210 in a form of CP-213 in
  which every key has the name that CP-211 gives its bytes, and which holds every key that the control plane
  needs, is taken over by the operator within one minute: the operator adds the owner reference of CP-210, removes the
  annotation of the retired keys, so that every key is in use until a check has ended, changes nothing else of the
  Secret, and goes on from the form that it holds. The copy can be the one of the recovery bundle of a backup
  (BKP-097). This is the one exception to CP-100 and
  CP-101. A Secret of that name that the operator does not own and that does not meet all of this is left as
  CP-100 to CP-103 say: nothing is started or changed past it, and the condition `NameConflict` names it. While
  the control plane needs no key, as for an etcd cluster without an encrypted value, no Secret is taken over,
  whenever it was created.
- **CP-239**: The keys live as long as the data. When a `ControlPlane` object is deleted, the Secret
  `encryption-config-<etcd>` stays as it is, with its keys and in the form that it holds, as the values of the
  workload cluster stay in the etcd cluster (CP-092). Its owner reference lets the management cluster delete it
  when the `Etcd` object is deleted, and the operator does not delete it otherwise. A `ControlPlane` object that
  comes to have the etcd cluster afterwards (CP-023), under the same name or another one, creates no key: it uses
  the Secret under the rules of CP-235 to CP-238, starts its replicas with the configuration that the Secret
  holds, goes on from its form as CP-217 says, and its API server serves the objects that are in the etcd cluster.
  A rotation is due for it as CP-231 says, by the creation time of the write key that the Secret holds.

  Note: the keys are all that such a control plane takes over. It gets new authorities, a new service account key,
  and new kubeconfigs (CP-010 to CP-017, CP-052), which nothing in the objects that it serves matches: see
  [Known limitations](#known-limitations).

#### What is reported

- **CP-240**: A `ControlPlane` object has the condition `DataEncrypted` within one minute after it is created, and
  keeps it. CP-064 applies to it, except that its `status` and `reason` are those of the first case of this table,
  from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `ControlPlane` object has been requested. |
  | `False` | `KeysMissing` | CP-236. |
  | `False` | `ConfigurationInvalid` | CP-237. |
  | `False` | `WaitingForAPIServer` | The control plane has no replica yet, as while it waits for the `Etcd` object or another `ControlPlane` object has the etcd cluster (CP-023). |
  | `False` | `LoadingConfiguration` | A replica has not loaded the configuration that the Secret holds, and that configuration serves plain data, or such a replica has loaded one that does, or has loaded none. |
  | `False` | `PlainDataLeft` | The configuration serves plain data, and the check after the last rewrite found a plain value. |
  | `False` | `RewritingPlainData` | The configuration serves plain data. |
  | `True` | `RotatingKey` | A replica has not loaded the configuration that the Secret holds. |
  | `True` | `WaitingForBackup` | The key of a rotation waits for a backup, as CP-248 says. The message names the key, and the backup that ended last with its reason when it is failed. |
  | `True` | `OldKeysLeft` | The check after the last rewrite found a value that was not written with the write key. |
  | `True` | `RewritingOldKeys` | The last check did not pass, or no check has ended since every replica loaded the write key, or since the last restore of the etcd cluster. |
  | `True` | `Encrypted` | None of the above: no replica serves plain data, every replica writes with the write key, and the last check passed. |

  `PlainDataLeft` and `OldKeysLeft` stay while the operator tries again (CP-223), until a check passes.
- **CP-241**: The message of the condition says what the user cannot see elsewhere. With `LoadingConfiguration` and
  `RotatingKey`, it names the form or the change that is being loaded, and each replica, up to ten, that has not
  loaded it, by the name of its Pod. With `RewritingPlainData` and `RewritingOldKeys`, it says whether the operator
  checks or rewrites. With `PlainDataLeft` and `OldKeysLeft`, it has the number of values that the check found, the
  keys of etcd of up to ten of them, and, where the API server rejected the update of an object, the message of
  the API server for the first such object, cut to 1,024 characters. No message holds a byte of a key or of a
  value.
- **CP-242**: `status.encryption.writeKey` is the name of the key that every replica writes with, and is absent
  while a replica writes plain. `status.encryption.readKeys` are the names of the other keys that every replica has
  loaded, in the order of the configuration. `status.encryption.keysInUse` is as CP-233 says, and
  `status.encryption.nextRotationTime` as CP-231 says. `status.encryption.plainDataServed` is `true` while a replica
  serves plain data, and `false` otherwise. `status.encryption.lastCheckTime` is the time at which the last check
  ended, and `status.encryption.staleValues` the number of values that it found that were not written with the
  write key. The status holds no key.
- **CP-243**: The operator records an event of the type `Normal` with the reason `DataEncrypted` for the
  `ControlPlane` object when the condition comes to have the reason `Encrypted` for the first time, and one with
  the reason `KeyRotated`, whose note names the new write key, when a check passes for the first time after a
  rotation made a key the write key. It records an
  event of the type `Warning` with the reason `EncryptionStalled` when the reason of the condition becomes
  `KeysMissing`, `ConfigurationInvalid`, `PlainDataLeft`, or `OldKeysLeft`, and when a change of the configuration
  has waited for the same replica for five minutes, whose note says what the message of the condition says. It
  records none again while the reason and the replica stay the same. CP-249 has the event of a rotation that is
  overdue.
- **CP-244**: The condition and `status.encryption` show a change of what they report within one minute. A replica
  that has loaded a configuration is counted as such within one minute after it reports it.
- **CP-245**: Nothing else of a control plane waits for the condition `DataEncrypted` or changes with it:
  `status.readyReplicas`, the conditions `Available`, `AddonsReady`, and `TunnelReady`, the endpoint, the
  kubeconfigs, the objects that the operator writes into the workload cluster, and a change of `spec.replicas` are
  as the other requirements say, whatever the condition is.
- **CP-246**: The operator does for encryption nothing in the etcd cluster of an `Etcd` object that no
  `ControlPlane` object names: it reads no value of it, and such an `Etcd` object and its members are as the
  [etcd specification](../etcd/spec.md) says, with their data as the clients of that etcd cluster wrote it.

Note: the names of the reasons say what is in etcd as far as the operator has read it. `Encrypted` does not say
that no plain copy is left in the files of the members: see [Known limitations](#known-limitations).

## API changes

A new kind, `ControlPlane`, in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, namespaced, with the
plural `controlplanes` and a status subresource. No existing kind changes.

### The revision of M4: `spec.podCIDR`

The revision of M4 adds one field, `spec.podCIDR`, to the `ControlPlane` kind (decision 42 of the
[plan](plan.md#decisions)):

- It is **required**, has **no default**, **cannot be changed**, and **must not overlap `spec.serviceCIDR`**
  (CP-110 to CP-113). All four rules are in the schema, as markers and CEL rules.
- **It breaks existing `ControlPlane` objects.** An object that was created before the field existed has no
  `spec.podCIDR`, so the API server rejects every update of its specification and metadata from then on. No release
  contains the `ControlPlane` kind yet, and none is made before the field is merged, so only clusters that run an
  unreleased build of `main` can have such objects. `make api-check` reports the new required field, and the pull
  request that adds it records it in [`docs/api-breaking-changes.md`](../../api-breaking-changes.md).
- No other kind and no other field changes.

### The revision of issue #513: conditions and a port

The revision of issue #513 adds no field and changes no field of the `ControlPlane` kind. It adds to what the API
promises:

- The condition types `AddonsReady` and `TunnelReady`, with the reasons of CP-180. They are part of the API, as the
  types and reasons of CP-064 are. No printer column is added.
- The port `konnectivity` (8132) of the Service `<name>-apiserver` (CP-171), next to `https` (6443).
- The Secret `<name>-konnectivity-server` (CP-170), which joins the objects with expected names.

`make api-check` has nothing to report for it: the CRD does not change.

### The revision of M5: `spec.network`

The revision of issue #675 groups the network settings of the `ControlPlane` kind under `spec.network`, as the
`Cluster` kind has them, and adds the network plugin there (decisions 84, 88, and 89 of the
[plan](plan.md#decisions)):

- **`spec.serviceCIDR` moves to `spec.network.serviceCIDR`, and `spec.podCIDR` to `spec.network.podCIDR`,** with
  their rules unchanged (CP-005, CP-006, CP-110 to CP-113). The fields at the top level of `spec` are removed. The
  owner decided this on 2026-12-29 (issue #717).
- **`spec.network.plugin` is new:** a string, **required**, with **no default**, the values **`Cilium`** and
  **`None`**, and it **cannot be changed** (CP-200 to CP-202). `spec.network` is required as a whole. All the rules
  are in the schema, as markers and CEL rules.
- **It breaks existing `ControlPlane` objects and manifests,** more than `spec.podCIDR` did in M4: a manifest with
  `spec.serviceCIDR` or `spec.podCIDR` is rejected, and an object that was created before the move has no
  `spec.network`, so the API server rejects every update of its specification, and it has to be deleted and created
  again. No release contains
  the `ControlPlane` kind yet, and none is made before the move, the field, and the installation of Cilium are merged
  (ADR 0017), so only clusters that run an unreleased build of `main` can have such objects. `make api-check` reports
  the removed fields and the new required field, and the pull requests that make them record them in
  [`docs/api-breaking-changes.md`](../../api-breaking-changes.md).
- It adds the reason `NetworkPluginNotReady` to the condition `AddonsReady` (CP-180), which is part of the API as the
  other reasons are.
- No printer column is added, and no other field changes.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.version` | string | The user | Required. `vMAJOR.MINOR.PATCH` (CP-002). Until the revision of issue #739 it could not be changed; since then within a minor version and to the next one (CP-260 to CP-263). |
| `spec.replicas` | integer | The user | Default 1, minimum 1 (CP-001, CP-003). One number for all three components. |
| `spec.etcdRef.name` | string | The user | Required, not empty (CP-004). Names an `Etcd` object in the same namespace. Cannot be changed (CP-006). |
| `spec.network.serviceCIDR` | string | The user | Required. An IPv4 network with a prefix length from 12 to 28 (CP-005). Cannot be changed (CP-006). `spec.serviceCIDR` until M5. |
| `spec.network.podCIDR` | string | The user | Added in M4 as `spec.podCIDR`, moved in M5. Required, no default. An IPv4 network with a prefix length from 8 to 22 (CP-110) that does not overlap `spec.network.serviceCIDR` (CP-111). Cannot be changed (CP-112). |
| `spec.network.plugin` | string | The user | Added in M5. Required, no default. `Cilium` or `None` (CP-200). Cannot be changed (CP-201). |
| `spec.controlPlaneEndpoint.host` | string | The operator | Optional as a whole. `host` is not empty when the field is present (CP-051, CP-055). |
| `spec.controlPlaneEndpoint.port` | integer | The operator | 1 to 65535 when the field is present. |
| `status.initialization.controlPlaneInitialized` | boolean | The operator | Absent until `true` (CP-063). |
| `status.version` | string | The operator | The version that the control plane is at. Absent until it is written for the first time (CP-061). |
| `status.readyReplicas` | integer | The operator | CP-060. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Available` and `NameConflict` (CP-064), `AddonsReady` and `TunnelReady` (CP-180). |

- The name of a `ControlPlane` object is limited as CP-008 says, by a rule in the schema.
- All validation and the default are in the schema, as markers and CEL rules. There is no admission webhook.
- The kind has no scale subresource and no `status.phase`.
- `kubectl get controlplanes` prints the columns `Version` (`spec.version`), `Replicas` (`spec.replicas`), `Ready`
  (`status.readyReplicas`), `Available` (the status of the condition), and `Initialized`
  (`status.initialization.controlPlaneInitialized`).
- The condition types `Available` and `NameConflict` and the reasons of CP-064, and the condition types `AddonsReady`
  and `TunnelReady` and the reasons of CP-180, are part of the API.

The etcd specification does not change. The operator reads the status of an `Etcd` object as that specification
defines it (ETCD-013, ETCD-033, ETCD-041) and issues one more certificate from its authority (CP-015).

### The revision of issue #723: a condition and a field for the etcd client certificate

| Field | Type | Written by | Notes |
|---|---|---|---|
| `status.etcdClientCertificateExpirationTime` | time, optional | The operator | The end of the validity of the etcd client certificate of the API server (CP-251). |

The condition type `EtcdClientCertificateUpToDate` is added to `status.conditions`, with the reasons `UpToDate` and
`CertificateOverdue` (CP-250). The schema of the conditions does not change. Neither addition is incompatible in the
sense of `make api-check`, and no permission changes: the operator already reads the Secret, patches the status of
`ControlPlane` objects, and records events (CP-103). The owner approved the names on 2026-12-30, as the
[etcd specification](../etcd/spec.md#open-questions) records it.

### The revision of issue #727: none

The revision of issue #727 changes no kind, field, default, validation, condition, or reason. What CP-193 adds to the
Pod templates of the add-ons, and the fields of CP-195, are contents of the add-on objects, which are not part of the
API of the operator (see [Out of scope](#out-of-scope)). `make api-check` has nothing to report for it.

### The revision of issue #850: none

The revision of issue #850 changes no kind, field, default, validation, condition, or reason. The key
`cni-chaining-mode` of CP-203 is content of an add-on object. The objects of Cilium stay the 16 of CP-203, and the
permissions that they grant in the workload cluster stay those of the table under
[Permission changes](#permission-changes): the rendering with the new value differs from the one before in the
ConfigMap `cilium-config` and in the checksum of it in the two Pod templates, and in nothing else.

### The revision of issue #739: `spec.version` can change, and a condition

The revision of issue #739 changes the `ControlPlane` kind in these ways (decisions 175 to 190 of the
[plan](plan.md#decisions)):

- **`spec.version` can be changed.** The rule `self == oldSelf` of the field goes, and three rules of the object
  take its place, which compare the new `spec.version` with `status.version` (CP-260 to CP-262). This loosens a
  validation: every update that was accepted before is still accepted, so `make api-check` has nothing that needs an
  entry in `docs/api-breaking-changes.md`. The rules stand on the object because they read the `spec` and the
  status.
- **`status.version` keeps its type and changes what it says** (CP-061): the version that every replica runs, and
  no longer the last answer of one replica. Outside of a change of the version the value is the same as before. A
  reader that took the field for "what the API server answered a moment ago" sees it stay at the earlier version
  until a change is complete, and sees it appear up to a minute later on a new control plane, after the operator has
  written the workload cluster.
- **A new condition type, `VersionUpToDate`,** with the reasons `UpToDate`, `NotProgressing`, `UpdatingAPIServer`,
  `UpdatingControllerManagerAndScheduler`, `UpdatingWorkloadCluster`, and `Deleting` (CP-267). The type and the
  reasons are part of the API. The conditions `Available`, `AddonsReady`, and `TunnelReady` do not change.
- **A new event reason, `VersionChangeNotProgressing`** (CP-268).
- No field is added or removed, no default changes, and no printer column changes: `Version` stays
  `spec.version`.

```console
$ kubectl patch controlplane cluster --type merge -p '{"spec":{"version":"v1.38.0"}}'
The ControlPlane "cluster" is invalid: spec.version: Invalid value: skips a minor version: the control plane is at
v1.36.8. Change the version by one minor version at a time.
```

### The revision of issue #794: `spec.encryption`, `status.encryption`, and a condition

The revision of issue #794 adds to the `ControlPlane` kind (decisions 141 to 156 of the [plan](plan.md#decisions)):

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.encryption.rotationInterval` | duration | The user | Optional. Default `2160h` (90 days), from `168h` to `8760h` (CP-230). The default is written into the object when `spec.encryption` is set. |
| `spec.encryption.rotateKeysOlderThan` | time | The user | Optional, no default (CP-230). A write key that was created before it is rotated at once (CP-231). |
| `status.encryption.writeKey` | string | The operator | CP-242. Absent while a replica writes plain. |
| `status.encryption.readKeys` | list of strings | The operator | CP-242. |
| `status.encryption.keysInUse` | list of strings, a set | The operator | CP-233. |
| `status.encryption.nextRotationTime` | time | The operator | CP-231. Absent while there is no write key. |
| `status.encryption.plainDataServed` | boolean | The operator | CP-242. |
| `status.encryption.lastCheckTime` | time | The operator | CP-242. Absent until the first check has ended. |
| `status.encryption.staleValues` | integer (64 bits) | The operator | CP-242. Absent until the first check has ended. |

- **No field turns the encryption on or off,** none chooses a provider or the resources, and none turns the
  rotation off.
- `spec.encryption` is optional as a whole, so every `ControlPlane` object and manifest of an earlier release stays
  valid, and the operator writes nothing into the `spec` of an object that exists. The rules are in the schema, as
  markers and CEL rules.
- **The condition type `DataEncrypted`** with the reasons of CP-240 is part of the API, as the types and reasons of
  CP-064 and CP-180 are. Every `ControlPlane` object gets it, also one that exists.
- **The Secret `encryption-config-<etcd>`** (CP-210) joins the objects with expected names. It is named after the
  `Etcd` object and owned by it, although the controller of the `ControlPlane` writes it. Its name, its key
  `config.yaml`, the annotation `kubernetesimal.kkohtaka.org/retired-encryption-keys`, and the form of the names of the keys
  (CP-211) are part of what a user relies on to bring a copy back (CP-238), and of what a recovery bundle holds
  (BKP-097).
- **The events** `DataEncrypted`, `KeyRotated`, `EncryptionStalled`, and `RotationOverdue` of a `ControlPlane`
  object (CP-243, CP-249).
- `kubectl get controlplanes` gets the column `Encrypted` (the status of the condition `DataEncrypted`).
- `make api-check` is expected to report nothing: the fields are new and optional.

The Pod template of the objects that run the API server changes once, with the release that brings this revision,
for a volume from the Secret and two arguments (CP-215). It is not part of the API of the operator.

The `Cluster` kind passes the new fields on and copies the condition
([specification of clusters](../cluster/spec.md), CLUSTER-140 and CLUSTER-141). In the
[specification of backups](../backup/spec.md), the backup settings get the recovery keys (BKP-095), the
`EtcdBackup` kind gets the keys that a backup needs and its recovery bundle (BKP-096, BKP-097), and the
`EtcdRestore` and `EtcdBackup` kinds get reasons (BKP-027, BKP-051, BKP-094).

### The revision of issue #916: `spec.externalEndpoint` and a condition

The revision of issue #916 adds one field to the `ControlPlane` kind and one condition (decisions 191 to 214 of the
[plan](plan.md#decisions)):

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.externalEndpoint` | object | The user | Optional, no default. Set only when the object is created; it cannot be added, removed, or changed afterwards (CP-277). |
| `spec.externalEndpoint.host` | string | The user | Required when the object is present. An IPv4 address or a DNS name (CP-275), outside `spec.network.serviceCIDR` and `spec.network.podCIDR` when it is an address (CP-276). |

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: ControlPlane
metadata:
  name: cluster
spec:
  version: v1.37.0
  replicas: 2
  etcdRef:
    name: cluster
  network:
    serviceCIDR: 10.96.0.0/16
    podCIDR: 10.244.0.0/16
    plugin: Cilium
  externalEndpoint:
    host: api.example.com
```

```console
$ kubectl patch controlplane cluster --type merge -p '{"spec":{"externalEndpoint":{"host":"192.0.2.10"}}}'
The ControlPlane "cluster" is invalid: spec.externalEndpoint: Invalid value: the external endpoint is given when
the object is created and cannot be changed
```

- **The field is an addition, and every object and manifest of an earlier release stays valid.** An object without it
  is as before (CP-279). `make api-check` is expected to report nothing: the field is new and optional. It is added
  to every version of the kind that exists when it is implemented, `v1alpha1` and `v1beta1`, at once (D4 of
  [#907](https://github.com/kkohtaka/kubernetesimal/issues/907)).
- **`spec.controlPlaneEndpoint` keeps its type, its writer, and its rules,** and changes what it can hold: the host
  is the host of the external endpoint for an object that has one (CP-051). A reader that took the host for a name
  of a Service of the management cluster finds a name or an address of the user's there.
- **The object has a field and no port,** so that a port, or another setting of the endpoint, can be added later
  without changing what exists (decision 201 of the plan).
- **A new condition type, `ExternalEndpointReady`,** with the reasons `Ready`, `LoadBalancerPending`,
  `NoIPv4Address`, `AddressMismatch`, `WorkloadUnreachable`, and `Deleting` (CP-286). The type and the reasons are
  part of the API. Only an object with an external endpoint has the condition. The other conditions do not change.
- **A new event reason, `ExternalEndpointNotReady`** (CP-287).
- **The Service `<name>-apiserver`** of an object with an external endpoint is of the type `LoadBalancer` and may
  have `spec.loadBalancerIP` (CP-280). Its name, its two ports, and its labels and annotations that others set are
  as before.
- **The Secret `<name>-apiserver-tls`** of such an object has one more name or address in its certificate (CP-013),
  and **the Secret `<name>-kubeconfig`** names the external endpoint as its server (CP-052). Their names, types, and
  keys are as before, and the Secrets of an object without an external endpoint do not change.
- **In the workload cluster** of such an object, the operator writes the EndpointSlice `kubernetes` of the namespace
  `default` (CP-282), which the API server writes itself for every other control plane.
- No printer column is added, no default changes, and all validation is in the schema, as markers and CEL rules.

The `Cluster` kind gets the same field and passes it on to its `ControlPlane` object; the revision of the
[specification of clusters](../cluster/spec.md) for
[issue #917](https://github.com/kkohtaka/kubernetesimal/issues/917) says so. The objects that run the API server of
a control plane with an external endpoint get one more argument, which is not part of the API of the operator.

## Permission changes

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `controlplanes` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects, the finalizer, and writing the endpoint (CP-051). The operator does not create or delete `ControlPlane` objects. |
| `kubernetesimal.kkohtaka.org` | `controlplanes/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `controlplanes/finalizers` | `update` | Owner references that block deletion. |
| `apps` | `deployments` | `create`, `delete`, `get`, `list`, `patch`, `update`, `watch` | Running the components ([ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md)). |

It uses permissions that it already has for Secrets, Services, `Etcd` objects, and events. It gets no permission on
Pods, ConfigMaps, or nodes of the management cluster.

The revision of M4 changes no permission of the operator in the management cluster: the new Secret of CP-140 is
covered by the permissions on Secrets, and the keys of CP-132 are mounted from Secrets that the operator already
creates.

In the workload cluster, the operator has no credentials other than the administrator's kubeconfig. Before M4 it used
it for the requests of CP-061 and CP-062 only. From M4 on it also uses it to write the objects for joining
(CP-150 to CP-154, and CP-191), which is the first time the operator writes into a workload cluster. The
administrator's certificate is in the group `system:masters`, so no RBAC rule of the workload cluster is needed for it,
and none limits it. The objects of CP-150 to CP-153 are permissions in the workload cluster that the operator grants to
others, and are listed here for that reason:

| Granted to | What | Requirement |
|---|---|---|
| `system:anonymous` | `get` on the ConfigMap `kube-public/cluster-info` | CP-150 |
| The joining group and `system:nodes` | `get` on the ConfigMaps `kube-system/kubeadm-config` and `kube-system/kubelet-config` | CP-151, CP-152 |
| The joining group | Creating CertificateSigningRequests (`system:node-bootstrapper`), having those for a kubelet's client certificate approved automatically, and `get` on nodes | CP-131, CP-153 |
| `system:nodes` | Having the renewal of a node's own client certificate approved automatically | CP-131, CP-153 |
| The user `kube-apiserver-kubelet-client` | Everything on the API of kubelets (`system:kubelet-api-admin`) | CP-142, CP-153 |

The revision of issue #513 changes no permission of the operator in the management cluster: the Secret of CP-170 is
covered by the permissions on Secrets, the port of CP-171 by those on Services, and the konnectivity servers run in
the Pods of the API server. The operator reads the Pods, the DaemonSets, the Deployments, and the nodes of the workload
cluster for CP-180, and writes the add-on objects (CP-160, CP-161, CP-172, CP-173), with the administrator's
kubeconfig as before. The add-on objects grant these permissions in the workload cluster:

| Granted to | What | Requirement |
|---|---|---|
| The ServiceAccount `kube-system/kube-proxy` | What kube-proxy needs (`system:node-proxier`): reading Services, EndpointSlices, and nodes, and writing events | CP-160 |
| The ServiceAccount `kube-system/coredns` | `list` and `watch` on Services, EndpointSlices, Pods, and Namespaces (`system:coredns`) | CP-161 |
| The user `system:konnectivity-server` | Creating TokenReviews and SubjectAccessReviews (`system:auth-delegator`), and managing Leases of `kube-system` | CP-172 |
| The ServiceAccount `kube-system/konnectivity-agent` | Reading Leases of `kube-system` | CP-173 |

Beyond RBAC, the DaemonSets `kube-proxy` and `konnectivity-agent` run on the network of every node, and kube-proxy
runs privileged, as in a kubeadm cluster.

The revision of M5 changes no permission of the operator in the management cluster. In the workload cluster it uses
the administrator's kubeconfig, as before, to write the objects of Cilium (CP-203), to delete retired add-on objects
(CP-208), and to read the Pods, the DaemonSet `cilium`, and the Deployment `cilium-operator` for CP-180. With
`Cilium`, the objects of Cilium grant the permissions below in the workload cluster (CP-203). They are listed from the
manifests rendered from the pinned chart with the values of [the plan](plan.md#the-objects-of-cilium-cp-203-cp-207),
not from the documentation of Cilium. With `None`, none of them is granted by the operator.

| Granted to | What | Through |
|---|---|---|
| The ServiceAccount `kube-system/cilium` (the agents) | `get`, `list`, and `watch` on NetworkPolicies, EndpointSlices, Namespaces, Services, Pods, and nodes, in every namespace | ClusterRole `cilium` |
| | `get`, `list`, and `watch` on every CustomResourceDefinition | ClusterRole `cilium` |
| | `list` and `watch` on the kinds of `cilium.io` that it uses; `create` on CiliumIdentities, CiliumEndpoints, and CiliumNodes; `update` on CiliumIdentities; `get` and `delete` on CiliumEndpoints; `get` and `update` on CiliumNodes and their status; `patch` on CiliumEndpoints and their status, and on the status of CiliumL2AnnouncementPolicies and CiliumBGPNodeConfigs | ClusterRole `cilium` |
| | `get`, `list`, and `watch` on every ConfigMap of `kube-system` | Role `kube-system/cilium-config-agent` |
| | `get`, `list`, and `watch` on the Secrets of `cilium-secrets`, which the operator leaves empty | Role `cilium-secrets/cilium-tlsinterception-secrets` |
| The ServiceAccount `kube-system/cilium-operator` (the Cilium operator) | `get`, `list`, `watch`, and **`delete` on Pods, in every namespace** | ClusterRole `cilium-operator` |
| | `list` and `watch` on nodes, and **`patch` on every node and its status** | ClusterRole `cilium-operator` |
| | `get`, `list`, and `watch` on EndpointSlices, Services, Namespaces, and ServiceAccounts, in every namespace, and **`update` and `patch` on the status of every Service** | ClusterRole `cilium-operator` |
| | `patch` on ConfigMaps named `cilium-config`, in every namespace | ClusterRole `cilium-operator` |
| | **`create`**, `get`, `list`, and `watch` **on CustomResourceDefinitions**, of any name; `update` on the 22 CustomResourceDefinitions of `cilium.io` that it names, and on the status of 5 of them | ClusterRole `cilium-operator` |
| | `create`, `get`, and **`update` on Leases, in every namespace** | ClusterRole `cilium-operator` |
| | On the kinds of `cilium.io`: `create`, `update`, `patch`, `deletecollection`, `get`, `list`, and `watch` on CiliumNetworkPolicies and CiliumClusterwideNetworkPolicies, and `patch` and `update` on their status; `delete`, `list`, and `watch` on CiliumEndpoints and CiliumIdentities, and `update` on CiliumIdentities; `create`, `update`, `get`, `list`, `watch`, and `delete` on CiliumNodes, and `update` on their status; the same and `patch` on CiliumEndpointSlices, CiliumEnvoyConfigs, CiliumCIDRGroups, and the five kinds of BGP, with `deletecollection` on CiliumEndpointSlices, and `update` on the status of two kinds of BGP; `get`, `list`, and `watch` on CiliumLoadBalancerIPPools, CiliumPodIPPools, and CiliumDatapathPlugins, `create` on CiliumPodIPPools, and `patch` on the status of CiliumLoadBalancerIPPools | ClusterRole `cilium-operator` |
| | **`create`, `delete`**, `get`, `list`, and `watch` **on the DaemonSets of `kube-system`**, and `get`, `list`, and `watch` on its ServiceAccounts | Role `kube-system/cilium-operator-ztunnel` |

The permissions in bold are the wide ones, which a reviewer should know of:

- **Deleting any Pod.** The Cilium operator deletes Pods that run without Cilium's networking, such as the Pods of
  `coredns` that started before Cilium, so that they start again with it.
- **Creating and deleting the DaemonSets of `kube-system`,** which include `kube-proxy`, `konnectivity-agent`, and
  `cilium`. The chart grants it always, for a component of Cilium (ztunnel) that this form does not run, so that the
  Cilium operator can remove its DaemonSet.
- **Patching every node and its status.** The Cilium operator sets and removes the taint
  `node.cilium.io/agent-not-ready` and the condition `NetworkUnavailable` of the nodes.
- **Creating CustomResourceDefinitions of any name.** Kubernetes cannot limit `create` to names. The Cilium operator
  creates those of CP-209.
- **Writing the status of every Service.** Cilium's assignment of addresses to Services of the type `LoadBalancer`
  uses it. It assigns none while no CiliumLoadBalancerIPPool exists, and the operator creates none.
- **Leases in every namespace,** which include the Leases of CP-042 and CP-172. The Cilium operator uses one for its
  own leader election.
- The agents read every Pod, node, Service, and ConfigMap of `kube-system`, which holds no secret of this
  specification.

Beyond RBAC, the agents run on the network of every node with the capabilities `NET_ADMIN`, `SYS_ADMIN`, `SYS_MODULE`,
`SYS_RESOURCE`, `NET_RAW`, `IPC_LOCK`, `CHOWN`, `KILL`, `DAC_OVERRIDE`, `FOWNER`, `SETGID`, `SETUID`, and `SYSLOG`;
one of their init containers runs privileged, and others add `SYS_CHROOT` and `SYS_PTRACE`; and they mount from the
node `/proc`, `/proc/sys/net`, `/proc/sys/kernel`, `/sys/fs/bpf`, `/run/cilium/cgroupv2`, `/var/run/cilium`,
`/var/run/netns`, `/opt/cni/bin`, `/etc/cni/net.d`, `/lib/modules`, and `/run/xtables.lock`. The Cilium operator runs
on the network of its node. Without the value `tls.secretSync.enabled: false` of decision 92 of the plan, the chart
would also let the Cilium operator read every Secret of the workload cluster.

The revision of issue #727 changes no permission, in the management cluster or in the workload cluster. The operator
writes the same add-on objects with the administrator's kubeconfig as before, and the Pods of the add-ons are replaced
by the workload cluster itself, so the operator still deletes no Pod there (CP-197). The add-on objects grant what
they granted before.

The revision of issue #794 gives the operator one new permission in the management cluster, and uses others that
it has in a new way:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `etcdbackups` | `get`, `list`, `watch` | Reading which keys the backups of the etcd cluster need (CP-233). The specification of backups gives the operator more on this kind; this row is what the control plane needs of it, and it comes with the kind. |

- **Secrets:** the Secret `encryption-config-<etcd>` is covered by the permissions on Secrets that the operator
  has. It is the first Secret that the controller of one kind writes with an owner reference to an object of
  another kind, the `Etcd` object, which the permission on `etcds/finalizers` that the operator has allows. It is
  also the first Secret that the operator can take over from a user (CP-238).
- **EndpointSlices:** the operator reads the EndpointSlices of the Service `<name>-apiserver`, with the permission
  that it has for the EndpointSlices of etcd clusters, to find the Pods of the API server and their addresses
  (CP-214). It still gets no permission on Pods.
- **The Pods of the API server:** the operator asks each for `/metrics` at its own address, with the
  administrator's certificate. Before, it asked only for `/readyz` and `/version`, through the Service.
- **The etcd cluster:** the operator reads every value of the etcd cluster of a control plane, with the
  certificate of CP-015, which until now only the API server used (CP-220). It writes nothing there.
- **The workload cluster:** with the administrator's kubeconfig, as before, the operator now discovers every
  resource, lists the names of every object, and sends every object an update that changes nothing (CP-221). It
  reads no object for it beyond what the API server answers to such an update. No RBAC rule of the workload
  cluster is added, and no object is created there.

The revision of issue #739 gives the operator no new permission. It finds the replicas of the API server, also
those that are stopping, through the EndpointSlices of the Service `<name>-apiserver`, as it does for CP-214, and
reads the versions of the controller manager and of the scheduler from the objects that run them, which it writes
itself. It still gets no permission on Pods of the management cluster. In the workload cluster it writes the two
objects that it wrote before, the DaemonSet `kube-proxy` and the ConfigMap `kubeadm-config`.

The revision of issue #916 gives the operator **no new permission in its ClusterRole**: it creates, updates, and
reads Services, and reads their status, with the permissions on Services that it has, and it records events as
before. It uses what it has in new ways, and changes who can reach a control plane, only for a `ControlPlane`
object with an external endpoint:

- **The Service.** The operator creates a Service of the type `LoadBalancer` (CP-280). So whoever may create a
  `ControlPlane` object, or a `Cluster` object, in a namespace can have the implementation of load balancers of
  the management cluster give out an address, can ask for a given one with `spec.loadBalancerIP`, and makes an API
  server reachable from wherever that address is reached. Nothing in the operator limits which addresses or how
  many. The management cluster allocates node ports for the Service, as it does for every Service of this type, so
  the API server and the tunnel also answer on a port of every node of the management cluster.
- **Who reaches the API server and the tunnel.** Before, only what reaches the Services of the management cluster
  did. Now everything that reaches the address of the load balancer does, on the ports 6443 and 8132. What the API
  server answers without credentials is what it answered before: `/version`, `/healthz`, `/livez`, `/readyz`, and
  the ConfigMap `cluster-info` with the certificate of the cluster authority (CP-150). The konnectivity servers
  accept an agent only with a token (CP-172). The operator sets no `spec.loadBalancerSourceRanges`.
- **The serving certificate** `<name>-apiserver-tls` is valid under one more name or address, the host of the
  external endpoint (CP-013). It is issued once, as before (CP-019), and the konnectivity servers present the same
  certificate on port 8132 (CP-171).
- **The administrator's kubeconfig** `<name>-kubeconfig` names the external endpoint as its server (CP-052). Its
  certificate is in the group `system:masters`, as before, and a copy of it now works from wherever the endpoint is
  reached, not only inside the management cluster. The kubeconfigs of the controller manager, the scheduler, and
  the konnectivity server keep the internal endpoint (CP-016, CP-017, CP-170).
- **The operator's own connections** go to the internal endpoint for every control plane (CP-281), with the
  certificate and the key of the administrator's kubeconfig, as before. They never go to a name or an address that
  the user gave.
- **The workload cluster.** With the administrator's kubeconfig, as before, the operator writes one more object, the
  EndpointSlice `kubernetes` of the namespace `default` (CP-282). It grants nobody a permission there. The API
  server of such a control plane is started so that it does not write that object itself.
- **The objects for joining and the add-on objects** are the same objects with the same permissions. Where they
  name the endpoint (CP-150, CP-151, CP-160, CP-173), they name the external endpoint.

## Known limitations

These are true of a control plane of this specification, are not requirements, and are not changed by it. Nobody
should rely on them staying this way.

**Changing the Kubernetes version**

- Nothing checks that the new version exists, that the etcd cluster supports it, or that its components accept the
  arguments that the operator gives them. A change to a version that does not start is held at the API server
  (CP-269), and is reported after ten minutes (CP-267). The operator is tested with one change, named in the
  Background.
- The operator does not go back by itself when a change does not go on. The user changes `spec.version`.
- The condition `VersionUpToDate` does not say why a replica of the new version does not start (CP-268): the
  operator has no permission to read the Pods of the management cluster. The Pods of the component show it, such
  as with `ErrImagePull`.
- Going back while a change to the next minor version is in progress (CP-271) replaces API servers of the new minor
  version by API servers of the old one. Kubernetes documents no downgrade. Its version skew policy supports API
  servers of two consecutive minor versions serving together, which is the state that such a change back starts
  from, but what an API server of the new version has written in the meantime stays in the etcd cluster. The
  experiment of #738 did not try it.
- Lowering the patch version within a minor version is accepted (CP-263) and is carried out in the reverse order.
  Kubernetes documents nothing about it either.
- In the minute in which `status.version` is behind, and while the operator does not run, a change back to the
  earlier minor version can be accepted although every replica runs the new one. The operator carries it out.
- A change of the version does not wait for the nodes. Kubernetes allows a kubelet to be up to three minor versions
  older than the API server, and nothing stops a second change of the version while nodes are two minor versions
  behind; the [specification of node pools](../nodepool/spec.md) says which nodes a pool can still add then.
- CoreDNS, the tunnel, and Cilium do not follow `spec.version`: they change with the release of the operator. A
  user who wants a Kubernetes version that a later release of the operator is tested with upgrades the operator
  first ([specification of upgrades](../upgrade/spec.md)).
- The condition `VersionUpToDate` says nothing about the Pods of kube-proxy, which are replaced after the change is
  complete. The condition `AddonsReady` names a node whose kube-proxy does not become ready (CP-181).
- While a change is in progress, a request to the endpoint is answered by a replica of either version (CP-030), so
  a client can see a resource in one answer and not in the next.
- A replica of the controller manager or of the scheduler that is stopping is not counted (CP-264), so for the
  seconds in which it stops after a change that lowers the version, it can be of a higher version than a new
  replica of the API server.
- The ten minutes of CP-273 were not measured for three replicas: the experiment of #738 had two, and took 59 to
  81 seconds for the API server and less than 20 for the other two components, before the delay of UPG-022 was
  added to the stopping of an API server.

**The external endpoint**

- **An external endpoint is given when the object is created, or never** (CP-277). A control plane that was created
  without one cannot get machines from outside the management cluster and cannot come to host itself (M8); it is
  created again, as a new cluster. An endpoint cannot be changed either: every node that joined through it would
  have to be changed or to join again, as the experiment of #909 saw.
- **Only a Service of the type `LoadBalancer`.** A management cluster without an implementation of load balancers
  cannot give a control plane an external endpoint. The operator is tested with one implementation. One that
  reports only a host name is not supported (CP-286), and neither is IPv6.
- **The ports are 6443 and 8132 on the host, and cannot be set** (CP-275, CP-280).
- **The condition `Available` says nothing about the path from outside.** The operator uses the internal endpoint
  (CP-281), so a load balancer that does not answer, a name that does not resolve, and a firewall in between do not
  show in `Available`. `ExternalEndpointReady` shows what the Service reports and nothing of the network behind it:
  the operator never connects to the external endpoint.
- **Nothing checks the DNS name.** With a name as the host, the user points the name at the address of the load
  balancer and keeps it there. When the load balancer gets another address, as it may when the Service is deleted
  and created again (CP-055), the operator writes the new address for the Service `kubernetes` (CP-283), and the
  nodes and the clients, which use the name, fail until the name points at it. With an address as the host, the
  Service asks for the same address again.
- **An address that another host of the network uses is not noticed,** unless the implementation of load balancers
  refuses it.
- **The certificate is valid under the host as it was given and not under what lies behind it** (CP-013). A client
  that connects to the address behind a DNS name does not accept it. A user who wants to use the address gives the
  address as the host.
- **The administrator's kubeconfig names the external endpoint** (CP-052), so it works in a Pod of the management
  cluster only where the management cluster resolves and reaches the endpoint. A client there that has no such
  path sets the server to the internal endpoint, which the certificate is valid under too (CP-031).
- **Node ports.** The management cluster allocates a node port for each of the two ports of the Service, so the API
  server and the tunnel also answer on every node of the management cluster. Nothing in this specification names
  these ports or keeps them, and nobody should rely on them.
- **A workload cluster whose nodes are both machines outside the management cluster and virtual machines of node
  pools** works only where every node reaches every other node in both directions, which the operator neither
  forbids, checks, nor reports. In the experiment of #909 such a cluster broke the precondition by default, and
  looked healthy: every node was `Ready` and every Pod of an add-on ran, while Pods on the two kinds of nodes did not
  reach each other, cluster DNS did not answer Pods on the machine, and one of eight first calls of a webhook
  failed, because the tunnel sends a call to a Pod through any agent (CP-175). One route on each machine to the
  addresses of the virtual machines fixed it there. The largest packet between Pods was 1450 bytes between two
  machines and 1430 bytes between a machine and a virtual machine, with a silent loss between the two sizes. The
  user documentation ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929)) names the symptoms.
- **The virtual machines of node pools use the external endpoint too** (CP-285). So a node pool of a control plane
  with an external endpoint depends on the load balancer and, with a name as the host, on the DNS that the user
  runs, although its virtual machines are inside the management cluster.
- **A control plane that comes to have the etcd cluster of an earlier one** (CP-023, CP-239) finds the objects of
  the earlier one in the etcd cluster. With an external endpoint it writes the EndpointSlice `kubernetes` over the
  one that is there (CP-283). An Endpoints object `kubernetes` that an API server without an external endpoint
  wrote stays as it is; kube-proxy and Cilium read EndpointSlices, not Endpoints.
- **What a move into the cluster itself needs is not specified** (M8). The endpoint, the certificate, the
  kubeconfigs, and what the nodes hold do not name a management cluster, and the destination of the Service
  `kubernetes` is written by the operator, so they do not stand in the way. Who moves the address or the name, and
  how the implementation of load balancers of a cluster that hosts itself starts before what depends on the
  endpoint, is for the record before M8.

**Security**

- **With an external endpoint, the API server and the tunnel are reachable from wherever the address of the load
  balancer is reached,** and on a node port of every node of the management cluster (see
  [Permission changes](#permission-changes)). The API server answers requests without credentials as Kubernetes
  does by default, such as for `/version`, `/healthz`, and the ConfigMap `cluster-info` (CP-150). A copy of the
  administrator's kubeconfig works from there too. The operator sets no source ranges on the Service; a user who
  wants them limits the address in the network or in the implementation of load balancers.
- Whoever may create `ControlPlane` objects can take addresses from the implementation of load balancers of the
  management cluster, one for each object with an external endpoint, and ask for a given one.
- The private keys of the authorities and of the service accounts are Secrets of the namespace, readable by everyone
  who may read Secrets there. The same holds for the administrator's kubeconfig.
- The administrator's certificate is in the group `system:masters`, which the API server lets do everything whatever
  the RBAC rules of the workload cluster say. A certificate that was replaced (CP-054), or copied out of the Secret,
  cannot be revoked and is accepted until it expires.
- The authorities and the certificates of the components are valid for ten years and are never renewed, except the
  etcd client certificate of CP-015, which CP-024 replaces. Certificates are replaced only while the operator runs.
- Everything in the management cluster that reaches the Service reaches the API server, and the API server answers
  requests without credentials as Kubernetes does by default, such as for `/version` and `/healthz`.
- The encryption of the data in etcd hides the contents of objects and nothing else. The keys of etcd stay
  readable, and with them the kind, the namespace, and the name of every object, how many there are, how large
  each is, and when it changed. What the API server keeps under `/registry/masterleases/`,
  `/registry/peerserverleases/`, and `/registry/ranges/`, and the key `compact_rev_key`, is plain. The objects of an
  aggregated API server and the data of an `Etcd` object without a control plane are not encrypted by anyone.
- The encryption keys are in a Secret of the namespace, readable by everyone who may read Secrets there, as the
  private keys of the authorities are. Whoever may write that Secret can make every replica load another
  configuration within about a minute, without a replica being replaced, and the operator does not put a changed
  configuration back: it reports one that is not valid or lacks a key (CP-236, CP-237), and by then a replica may
  have loaded it.
- **Plain copies of the data from before the rewrite stay in the database files of the members,** in pages that
  etcd has freed and not used again, also after the condition `DataEncrypted` is `True`: on the data disks, in
  what a member that joins receives, and in every snapshot and backup that is taken from such a member. The
  experiment found 12,817 such copies in one snapshot after the rewrite. They go only when etcd uses the pages
  again, for which there is no time limit, or when the member is defragmented. The operator does not defragment. A
  user who wants them gone defragments each member, one at a time, once `DataEncrypted` is `True`, and deletes the
  backups from before. The same holds for values that were written with an old key, after a rotation.
- Between the creation of a control plane, or the upgrade of the operator, and the moment at which `DataEncrypted`
  is `True`, values are plain in etcd, and a plain value is served.
- **The rotation cannot be turned off,** and its interval is at most 365 days (CP-230). A rotation rewrites every
  object of the workload cluster, at the pace of CP-222. It is held back while the control plane, the etcd
  cluster, or a backup is busy (CP-247), and, with scheduled backups, until a backup holds the new key (CP-248):
  while backups fail, the key is not rotated, and an event says so after a day (CP-249).
- A rotation replaces the key that new values are written with. It does not make the values that were written
  with the earlier key unreadable for whoever has that key and an old copy of the data: a backup that is kept, or
  a page of a database file that etcd has not used again.
- **Without the Secret `encryption-config-<etcd>`, the data of the workload cluster cannot be read,** in the etcd
  cluster and in every backup, and the operator does not bring it back by itself (CP-236). The copy of it is the
  recovery bundle of each backup, which only a private recovery key of the user opens (BKP-097): the user decrypts
  the bundle of a backup that holds the keys in use, creates the Secret from it, and the control plane takes it
  over (CP-238). An `Etcd` object without backup settings has no such copy, and its user keeps one by hand or goes
  without. While replicas still run after a loss, they go on serving with the configuration that they loaded, and
  no replica can be started.
- **Whoever loses every private recovery key, and then the management cluster or the Secret, has lost the data.**
  The operator never has a private recovery key.
- The recovery bundle holds the keys of the encryption and nothing else of a control plane: not its authorities,
  not the service account key, not the kubeconfigs. Restoring a management cluster that runs on itself as a whole,
  and starting it again after all its machines have stopped, when its API server cannot read its configuration
  from an API that is not running, need M8 ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).
- A retired key stays in the configuration for as long as a backup that is kept needs it (CP-233). With scheduled
  backups that is until the last backup from before the end of the rewrite is deleted (BKP-043). A manual backup
  that is never deleted keeps its keys for good, so the configuration of a cluster with such backups grows by one
  key with each rotation.
- When one of the Secrets of CP-010 to CP-017 and CP-140 is deleted, the operator creates it again with new keys,
  which the running replicas, the other certificates, the nodes, and the clients of the workload cluster do not have.
- The private key of the cluster authority is mounted into the Pods of the controller manager (CP-132). Everyone who
  may read Secrets, or exec into Pods, in the namespace of the `ControlPlane` object can issue any certificate of the
  workload cluster, including one in `system:masters`. No virtual machine holds the key.
- Whoever may approve CertificateSigningRequests in the workload cluster can have the cluster authority sign client
  certificates for any user and group, including `system:masters`, through the signer
  `kubernetes.io/kube-apiserver-client` (CP-130). This is what Kubernetes does with a signing key.
- A bootstrap token is accepted until it expires or is deleted (CP-120, CP-123). Whoever holds one that is in the
  joining group can register a node under any name that is not taken yet.
- The API server does not verify the certificate that a kubelet presents (CP-142). A kubelet serves a certificate that
  it signs itself, and requests for the signer `kubernetes.io/kubelet-serving` are not approved automatically
  (CP-131). Whoever can take over the address of a node can receive the requests of the API server for that node.
- The client certificate of CP-140 may do everything on the API of every kubelet of the workload cluster.
- Whoever can exec into the Pods of the API server, or read the Secret `<name>-apiserver-tls`, can act as a
  konnectivity server toward the agents, and through an agent open connections to any address the node reaches. An
  agent opens any connection that a konnectivity server asks for.
- The client certificate of CP-170 may review the tokens and the permissions of every user of the workload cluster.
- kube-proxy runs privileged on every node, and the agents run on the network of every node.
- With `Cilium`, the Cilium operator may delete any Pod, create and delete the DaemonSets of `kube-system`, patch
  every node, and write Leases in every namespace, and the Cilium agents run with broad capabilities on the network
  of every node (see [Permission changes](#permission-changes)). Whoever can exec into a Pod of Cilium controls the
  network of its node.

**Resilience**

- A control plane with one replica is unavailable from the loss of its API server until the replica is replaced.
- The control plane is only as available as its etcd cluster and as the management cluster that runs it.
- Nothing keeps a user from deleting or shrinking the `Etcd` object that a control plane uses.
- When a `ControlPlane` object is deleted, the objects of its workload cluster stay in the etcd cluster, and the
  encryption keys stay with them (CP-239). A new `ControlPlane` object that names the same `Etcd` object serves
  them again, and the backups of the etcd cluster stay usable. **It brings back nothing else of the earlier control
  plane:** the cluster authority, the front proxy authority, the service account key, the certificates, and the
  kubeconfigs are new (CP-010 to CP-017, CP-052, CP-140, CP-170). So the tokens of service accounts that the
  earlier control plane issued are not accepted, the kubelets of the nodes, whose certificates the earlier
  authority signed, are rejected and do not join again by themselves, and the administrator's kubeconfig is
  another. With another name of the `ControlPlane` object, the endpoint is another too. To start empty, create a
  new `Etcd` object.
- The encryption keys go with the `Etcd` object. The snapshots of its backups stay in the storage (BKP-045) with
  their recovery bundles, and can be read afterwards only with a private recovery key, by hand.
- When the `Etcd` object is deleted while a `ControlPlane` object names it, the Secret goes with it, and the
  replicas keep the configuration that they loaded. An `Etcd` object of the same name that is created afterwards is
  another etcd cluster: the control plane reports `KeysMissing` and is to be deleted and created again.
- **The rewrite of a large database is slow on purpose, and nothing is promised for one above 32 MiB of values**
  (CP-225). The pace of CP-222 stores at most 20 objects and 128 KiB a second, so 20,000 objects of 1 KiB take
  about 17 minutes and 456 MB about an hour, and the check reads 456 MB in about two minutes (CP-220). In the
  experiment, an unpaced rewrite of 27 MB failed no request, and an unpaced rewrite of 456 MB in objects of 100 kB,
  on one member with one CPU, was followed by a compaction during which requests failed for about two minutes. At
  that size the API server also failed requests when its Pods were replaced with no encryption at all. The
  experiment of [issue #795](https://github.com/kkohtaka/kubernetesimal/issues/795) found that the rewrite is not
  what makes a large database unsafe: with three members of the size that the operator creates, a rewrite at the
  pace of CP-222 for 11 minutes failed no request up to about 500 MB of small objects, and a database of about 1 GB
  failed requests at every compaction, with or without a rewrite. What limits the size is the memory of an etcd
  member, which the known limitations of the [specification of etcd clusters](../etcd/spec.md#known-limitations)
  describe. A whole rewrite of a large database takes hours at this pace, and none was run to its end.
- While the data is rewritten, every object of the workload cluster changes its `metadata.resourceVersion` once, so
  every client that watches sees each object as modified once, and the database of etcd grows by what is written
  until etcd has compacted and reused it. The operator does not look at the quota of the database.
- **A rewrite changes two things of an Event.** An Event that a client wrote through `events.k8s.io/v1` loses the
  entries of that API version in `metadata.managedFields`, which say who set which field of it, and is written once
  more although its value is current (CP-221): the operator rewrites Events through `v1`, and the API server drops
  the entries of the other group of an Event that is updated through one. Whoever applies such Events again with
  server-side apply finds the fields without an owner. And every Event that is stored again lives for the time of
  `--event-ttl`, an hour by default, from the rewrite on, instead of from its last change. In the experiment of
  [issue #820](https://github.com/kkohtaka/kubernetesimal/issues/820) every Event that the control plane had
  written itself, 36 of the controller manager and 19 of the scheduler, named `v1` and stayed as it was. **That
  experiment had no node:** through which group kubelets, kube-proxy, and Cilium write their Events was not seen,
  and neither was a rewrite of the objects that they write all the time.
- Events are the one resource that the operator knows to be served in two API groups, and in `v1.37.0` discovery
  lists no other one twice (CP-221). Discovery does not say that two resources are the same objects, so a resource
  that another Kubernetes version, or an aggregated API server, serves a second time is rewritten through each
  group: every object of it gets two updates, of which the second stores nothing unless it is like the Events
  above.
- An object that the API server refuses to update, such as one that an admission webhook of the workload cluster
  rejects while it cannot be reached, keeps `DataEncrypted` at `PlainDataLeft` or `OldKeysLeft` until the user
  removes the cause or the object (CP-226).
- A replica of the API server that does not report the configuration that it has loaded, such as one that does not
  start, holds every change of the encryption configuration back (CP-214), a rotation included.
- An upgrade of the operator to the release with the encryption replaces the Pods of the API server of every
  control plane once, and then rewrites its data. With one replica the first is an interruption.
- When an update of the operator changes how the components are run, their replicas are replaced one at a time. With
  one replica that is an interruption.
- Every connection of the API server into the workload cluster goes through the tunnel, the ones to kubelets too
  (CP-171). While no agent is connected, `kubectl logs`, `exec`, `port-forward`, and every webhook and aggregated API
  server of the workload cluster fail, and a webhook with the `failurePolicy` `Fail` rejects what it matches. While the
  agent of a node is not connected, its kubelet cannot be reached. The condition `TunnelReady` says so (CP-180).
- The agents depend on the name servers of the nodes, on the network of the management cluster, and on the API server.
  They do not depend on kube-proxy, cluster DNS, or a network plugin of the workload cluster. With an external
  endpoint, they depend on the load balancer in the place of the network of the management cluster.
- A new Service works on a node only once kube-proxy of that node has written its rules, and each node does that at
  its own time, so a Pod of the workload cluster can fail to reach a new Service for a moment. With the default of
  kube-proxy, which waits a second between two updates, the rules were usually there after about 1 second, and after
  about 1.4 seconds at worst (issue #666). The calls of the API server to webhooks and aggregated API servers do not wait for them (CP-176).

- With `Cilium`, the Cilium operator has one replica. While it is not running, such as while its node is drained or
  replaced, `AddonsReady` is `False` with the reason `NetworkPluginNotReady`, and no CustomResourceDefinition of
  CP-209 is created again. Pods that run keep their network.
- With `Cilium`, a release that changes the version or the configuration of Cilium replaces the Pods of the agents
  (CP-194, CP-207), one node at a time (CP-195). Meanwhile new Pods on that node wait for their network, and a new or
  changed NetworkPolicy is enforced there only some time after the new agent is ready (CP-206). The experiment of
  issue #728 moved Cilium between 1.19.12 and 1.20.6 seven times on two nodes of 1 vCPU. A node was without a ready
  agent for 15 to 28 seconds when the new image was on the node, and for 50 to 65 seconds when the node pulled it. A
  NetworkPolicy that was created a few seconds after the agent of a node was stopped, with the image on the node, was
  enforced on that node 29 to 45 seconds after it was created, which was 17 to 28 seconds after the new agent was
  ready, and on the other node after 2 seconds; the same was seen when an agent was deleted by hand without a change
  of version. With a pull of the image it was not measured, and is then expected to take longer than a minute after
  the NetworkPolicy is created. A NetworkPolicy that existed was enforced the whole time, no open connection between
  Pods broke, and 24 of 9,522 new connections were not answered within their timeout of one to three seconds, which
  is not clearly more than on the same nodes without a rollout. This is what the
  [upgrade guide of Cilium](https://docs.cilium.io/en/v1.20/operations/upgrade/#upgrade-impact) says to expect. How long a new Pod waits
  for its network was not measured, and neither was a NetworkPolicy that is changed, not created, meanwhile.
- With `Cilium`, the operator does not run the pre-flight check that the upgrade guide of Cilium asks for
  [before an upgrade](https://docs.cilium.io/en/v1.20/operations/upgrade/#running-pre-flight-check-required). The owner decided so for
  issue #728 (decision 157 of the [plan](plan.md#decisions)). Two things follow for a release of the operator that
  changes the version of Cilium. The new image of the agent is pulled on each node during the rollout, after the old
  agent of that node was stopped, so the node is without an agent for longer, by the 37 to 40 seconds that the pull
  took in the experiment of issue #728, and an image that cannot be pulled is found only then, on the first node,
  where the rollout stops (CP-196); the experiment did not try that. And the CiliumNetworkPolicies and CiliumClusterwideNetworkPolicies that a user created
  are not validated against the new version first. The operator creates none, so this concerns only a user who
  created some: before installing a release of the operator that moves the minor version of Cilium, such a user
  runs the validation of Cilium themselves, as the guide describes it under
  [CNP Validation](https://docs.cilium.io/en/v1.20/operations/upgrade/#cnp-validation), and the notes of that release say so.
- While the Pod of an add-on is replaced on a node (CP-195), that node is without it for a moment. Without
  kube-proxy, the rules of the node stay as they are, and a new or changed Service works there only once kube-proxy
  runs again. Without the agent of the tunnel, the API server does not reach the kubelet of that node, so
  `kubectl logs` and `exec` fail for its Pods, and in a workload cluster of one node nothing goes through the tunnel,
  webhooks included. Meanwhile `AddonsReady` or `TunnelReady` is `False` and names the node (CP-180), and becomes
  `True` again by itself. No condition and no event says that a replacement is in progress or that it has finished.
- A release of the operator that changes several add-ons replaces each of them one node at a time, and not one add-on
  after the other: two nodes can each be without one add-on at the same time (CP-195).
- One node that is not `Ready`, or one Pod of an add-on that does not become ready, stops the replacement of that
  add-on on every other node (CP-196). Those nodes keep the old configuration until the node is ready again or is
  removed, and only the conditions of CP-180 show it, by naming the node.
- The 15 minutes of CP-194 are for up to ten nodes. A workload cluster with more nodes takes longer in proportion.
  The time was measured for the Cilium agents on two nodes only (issue #728): from the write of the operator until
  both agents were ready, 105 and 117 seconds when the nodes pulled the new image, and 35 to 57 seconds when they had
  it. For ten nodes that is 9 to 11 minutes with a pull and 3 to 5 minutes without, by reasoning from the time of one
  node, not by a measurement. Nodes that pull the image more slowly than the 37 to 40 seconds of that experiment
  take longer, and nothing in the operator makes up for it. For kube-proxy, CoreDNS, and the agents of the tunnel the
  time was not measured.
- The first release of the operator that meets CP-193 replaces the Pods of kube-proxy, CoreDNS, and the agents of the
  tunnel once in every workload cluster, also where it changes no configuration.
- When someone changes the configuration of an add-on in the workload cluster, the operator puts the data back within
  a minute and replaces no Pod (CP-193, CP-207). A Pod that started in between, such as on a node that joined in that
  minute, keeps running with the changed data until it is replaced.

**Function**

- With `None`, nodes join, but become ready only once the user installs a network plugin. Until then, Pods other than
  those on the network of the node are not run, and `coredns` is not ready (CP-180). No test of this specification
  runs a plugin of the user's.
- `spec.network.plugin` cannot be changed (CP-201). Another plugin needs a new control plane and a new etcd cluster,
  that is, a new cluster.
- With `Cilium`, a node needs more than with flannel: on nodes of 1 vCPU and 1.85 GiB of allocatable memory, about
  180 to 260 MiB more memory and 1.2 GB more disk, and it became ready about 70 seconds later after it registered
  (90 s instead of 20 s), most of it pulling the image of the agent, 256 MB, from `quay.io`. Measured once or twice
  ([ADR 0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)).
- With `Cilium`, the parts of Cilium that this form switches off are not available: Hubble, the proxy of Cilium for
  rules of layer 7 and for names of DNS in policies, the replacement of kube-proxy, encryption, and BGP. What Cilium
  does with a CiliumNetworkPolicy that needs them was not verified. The configuration in the ConfigMap
  `cilium-config` cannot be changed: the operator writes it again (CP-190).
- With `Cilium`, a host port is a set of rules of iptables that the CNI plugin `portmap` writes on the node when the
  Pod is created, next to the rules of kube-proxy. Cilium only calls the plugin. A node without the plugin (see the
  Background) starts no Pod except those on the network of the node: each stays in `ContainerCreating` with an event
  that names `portmap`, also a Pod without any host port, while the node stays `Ready` and `AddonsReady` stays
  `True` ([ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md) measured this). The check
  of a node of a node pool before it joins looks for the plugin, and a node without it fails the check and does not
  join (NP-146, [issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852)). Nothing looks for it after a
  node has joined, nor on a node that joined before the operator looked for it (NP-148).
- With `Cilium`, a Pod with a host port that was created before its node got the configuration of CP-203 with
  `cni-chaining-mode`, such as in a cluster that a release before this revision built, is not reached at its host
  port until it is created again: the operator restarts no Pod of the user's (CP-197). No release contains
  `ControlPlane` yet, so this concerns only clusters built from `main`. Everything else of such a Pod
  goes on as before. When the agents were replaced for this change in the experiment of ADR 0022, no request to a
  Service failed and no open connection was cut.
- With `None`, whether a host port works is a matter of the plugin that the user installs.
- The tested Kubernetes version may be outside the versions that Cilium names as tested, as `v1.37.0` is for Cilium
  `1.20`. A fix by Cilium for such a version may come late.
- A release of the operator moves Cilium by at most one minor version. Updating the operator over two releases that
  each move it, without the release in between, skips a minor version of Cilium, which Cilium does not support. M6
  specifies upgrades.
- Deleting a `ControlPlane` object leaves Cilium in the etcd cluster, as all add-on objects (CP-192), and on the nodes.
- A retired add-on object that the operator wrote with only its name and namespace has no entry of the field manager
  `kubernetesimal-controlplane-reconciler`, because server-side apply keeps no entry for a manager that owns no
  field, so CP-208 leaves it behind when a release retires it. Today these are the ServiceAccounts `cilium`,
  `cilium-operator`, `kube-proxy`, `coredns`, and `konnectivity-agent` of the namespace `kube-system`.
- CP-163 sees only the management addresses. A range that overlaps the Pod or the Service range of the management
  cluster elsewhere is not found, and the workload cluster then does not work, as the Background says.
- Pods of the workload cluster cannot resolve the names of the management cluster, because CoreDNS answers for
  `cluster.local` itself. They reach the management cluster by address. kubelet adds the search domains of the node to
  each Pod, after those of the workload cluster, which costs lookups and shows the namespace of the virtual machine.
- The configuration of CoreDNS and kube-proxy cannot be changed: the operator writes it again (CP-190).
- CoreDNS and the konnectivity components keep their versions of the table of the add-ons whatever `spec.version` is.
  For another Kubernetes version than the tested one, they may not fit.
- The ranges of CP-114 have the prefix length 24, so `spec.network.podCIDR` with the prefix length `n` has room for
  2^(24−n) nodes at a time, from 4 for a /22 to 65536 for a /8. A node that is created when no range is left gets
  none, and the controller manager records an event of the reason `CIDRNotAvailable` for it.
- The objects for joining are written once the API server answers, and a node that starts to join earlier fails its
  discovery until they are there (CP-154). Nothing in the status says that they are written.
- When something changes an object for joining, nodes that join in the minute before the operator writes it again
  read what was changed (CP-154).
- `spec.version` is not checked against the versions that exist or that the etcd cluster supports. A control plane
  with a version that cannot run never becomes available, and says so only with the reason `APIServerNotReady`.
- IPv6 and dual-stack networks of Services and of Pods are not supported.
- The API server reaches no webhook and no aggregated API server through a Service of the type `ExternalName`
  (CP-176). Each call to such a webhook fails with `unsupported service type "ExternalName"`, so a webhook with the
  `failurePolicy` `Fail` rejects what it matches, and such an APIService stays `Available` `False`, so its API is not
  served. A Service of the type `ClusterIP` without a selector, with an EndpointSlice that names the address, can be
  used instead.
- What kube-proxy does for a Service does not apply to the calls of the API server to webhooks and aggregated API
  servers (CP-176): session affinity, `internalTrafficPolicy`, `trafficDistribution`, and routing by topology are not
  taken into account, and the endpoint is any ready endpoint of the Service.
- The issuer of service account tokens (CP-033) and the `jwks_uri` of its discovery document (CP-036) are names
  inside the workload cluster. A relying party outside it, such as an identity provider of a cloud that trusts the
  tokens of the workload cluster, can neither resolve them nor fetch the keys there, so it cannot verify the tokens by
  OpenID Connect discovery. It can be given the keys from `/openid/v1/jwks` at the endpoint by hand.

**Deleting**

- **A deletion in the foreground is not supported.** When a `ControlPlane` object, or an object that owns it, is
  deleted with `kubectl delete --cascade=foreground`, or with the propagation policy `Foreground` through the API, the
  garbage collector of Kubernetes deletes the objects that the `ControlPlane` object owns without waiting for the
  operator, against CP-091: all Secrets of the control plane go at once, and the Service while the replicas of the
  API server still run. In a test with two replicas on 2026-12-29, the replicas of the API server kept running for
  32 seconds without their Secrets, nothing was left behind, and the operator logged no error. A plain
  `kubectl delete` is in the background and keeps the order.

## Differences from the current behavior

The code meets every requirement above except the ones in this table, and each requirement that the code meets is
claimed by a test that passes.

| Requirement | Current behavior |
|---|---|
| CP-210 to CP-249 | In part. For a control plane that it starts, the operator creates the Secret `encryption-config-<etcd>` with one key in the form `WriteKey` (CP-210, CP-211), and every replica loads a changed configuration by itself (CP-212). Once every replica has loaded it, the operator checks the data in etcd and changes the configuration to the form `Encrypted` (CP-213, CP-214, CP-216, CP-217, CP-220, CP-224). Before it creates a key or starts the first replica, it checks the values in etcd, and it holds a control plane whose keys are lost or whose configuration cannot be used with the reasons `KeysMissing` and `ConfigurationInvalid` (the first clause of CP-216, CP-235 to CP-237). It reports this in the condition `DataEncrypted`, `status.encryption`, and the events of CP-240 to CP-246, and tests claim each of them for what the code does. Not in the code yet: taking over a Secret without owner references, and keeping the keys across a ControlPlane object that is deleted and created again (CP-238, CP-239, issue #824); the rewrite of values that are not written with the write key (CP-221 to CP-223, CP-226, and the reason `PlainDataLeft`, issue #825); the encryption of a control plane whose API server an earlier release started, which still stores plain values (CP-215, the form `ReadKey`, issue #826); the rotation and the retired keys (CP-225, CP-232 to CP-234, CP-247, CP-249, `nextRotationTime`, the reasons `RotatingKey` and `OldKeysLeft`, and the event `KeyRotated`, issue #827; the due time of CP-231 is in the code); and what waits for a backup (CP-248 and the reason `WaitingForBackup`, issue #748). |
| CP-233, the backups | No `EtcdBackup` kind exists. A read key is to be removed as CP-233 says of a cluster without backups until the kind comes (issue #748). |
| CP-275 to CP-287, and CP-013, CP-031, CP-050 to CP-053, CP-055, and CP-062 where they speak of an external endpoint | Not in the code. The `ControlPlane` kind has no `spec.externalEndpoint`, so every control plane is one without an external endpoint, and for those the code meets the revised requirements as it met them before. No test claims CP-275 to CP-287. Issue #920 implements them, after the types of `v1beta1`. |
| CP-206, while the agent of a node is replaced | Holds as far as the experiment of issue #728 saw it: a NetworkPolicy that existed stayed enforced, and one that was created meanwhile was enforced 17 to 28 seconds after the new agent was ready. The test that claims CP-206 replaces no agent, so no test shows this part. |

The rows of CP-110 to CP-156 were added on 2026-12-22 for issue #512, when the owner decided for issue #495 how nodes
join (D2, D3, D9, and D16 there), and the rows of CP-160 to CP-192 on 2026-12-23 for issue #513, from the decisions
D8 and D10 there and the measurements of issue #508. The row of CP-110 to CP-114 was removed on 2026-12-24, when
`spec.podCIDR` came (issue #516). The rows of CP-120 to CP-123, CP-130 to CP-133, and CP-140 to CP-142 were removed on
2026-12-25, when the components came to serve joining nodes (issue #515) and the operator came to write the objects
for joining (issue #517), which CP-131 also needs. The rows of CP-150 to CP-154, CP-156, and CP-191 were removed on
the same day, for issue #517, and the rows of CP-160 to CP-163, CP-180 to CP-182, CP-190, and CP-192 were narrowed to
what the tunnel and the nodes still need, when the operator came to install kube-proxy and cluster DNS (issue #518).
The rows of CP-170 to CP-175, CP-180 to CP-182, CP-190, and CP-192 were removed on the same day, when the operator
came to run the tunnel (issue #519).
CP-024 was added, and CP-015 and CP-019 revised, on 2026-12-25 for issue #504, when the etcd specification came to
replace the leaf certificates of the etcd layer before they expire, together with the row of CP-015, CP-019, and
CP-024. That row was removed on 2026-12-26, when the operator came to replace the certificate of CP-015
(issue #505).
CP-024 was revised on 2026-12-28 for issue #637, together with ETCD-195 of the etcd specification, when the owner
decided that the election of a new leader of the etcd cluster that the replacement of certificates did not cause may
fail requests to the API server, within the limits that the requirement states.
CP-024 was revised again on 2026-12-29 for issue #627, together with ETCD-195 of the etcd specification, when the
owner decided that a request to the API server may fail while a member of the etcd cluster cannot write to its disk
or while the etcd cluster has no leader, and for no other reason. That replaces the limits of the revision for issue
#637, a period of the client's wait plus two seconds and a changed raft term.
CP-250 and CP-251 were added on 2026-12-29 for issue #723, together with ETCD-216 to ETCD-223 of the etcd
specification, so that a replacement of the etcd client certificate of the API server that keeps failing is seen on
the `ControlPlane` object before the certificate expires. They were implemented on 2026-12-30 (issue #723).
The row of CP-162 was removed, and the specification became `implemented`, on 2026-12-28, when the end-to-end test of
node pools came to claim it with real nodes (issue #529).
CP-036 was added on 2026-12-28 for issue #640, after the first full conformance run (ADR 0012) found that the
discovery document of the service account issuer named the address of a replica of the API server, which the
certificate of CP-013 does not cover. The same pull request implemented it.
CP-160 was revised, and a known limitation added, on 2026-12-28 for issue #666, when the owner decided that kube-proxy
syncs the rules of its node at most every 100 milliseconds instead of every second, so that a new Service works
through every node sooner (decision 77 of the [plan](plan.md#decisions)). The same pull request implemented it.
CP-175 was revised, CP-176 added, and the known limitations about Services revised, on 2026-12-28 for issue #666,
when the owner decided that the API server connects to a ready endpoint of the Service of a webhook or an aggregated
API server instead of the address of the Service, so that these calls no longer depend on kube-proxy of a node, and
that Services of the type `ExternalName` no longer work for them (decision 80 of the [plan](plan.md#decisions)). On
the same day CP-160 was revised again, when the owner decided that kube-proxy goes back to its default of one second
between two syncs, since the calls of the API server no longer wait for it (decision 83 of the plan). The same pull
request implemented both.
The rows of CP-180, CP-181, CP-191, and CP-200 to CP-209 were added on 2026-12-29 for issue #675, when the owner had
decided that a `ControlPlane` says which network plugin its workload cluster gets and that the operator installs
Cilium (D2 of issue #656, ADR 0017). Issue #676 implements them. The row of the fields under `spec.network` was added
on the same day, when the owner decided for issue #717 that the network settings of a `ControlPlane` are grouped as
those of a `Cluster`; the pull request that moves them implements it, before #676. That row was removed on the same
day, when the fields moved under `spec.network`.
CP-193 to CP-197 were added, CP-208 and the term of a retired add-on object revised, and the known limitation about
the Cilium agents changed from two nodes at a time to one, on 2026-12-29 for issue #727, when the owner had decided
that an upgrade of the operator may replace the add-ons one node at a time, also when only their configuration changed
(D3 of issue #716, ADR 0019), and the specification of upgrades had come to require it of an upgrade (UPG-031 to
UPG-034). Issue #690 implements them. With `Cilium`, CP-195 needs another value of the rendering than issue #675
planned (decision 108 of the [plan](plan.md#decisions)). On the same day the line of the scope that said that M6
specifies the rotation of the authorities was corrected: the owner moved it out of M6 (D7 of issue #716, issue #724).

The rows of CP-180, CP-181, CP-200 to CP-204, CP-207, and CP-208, and the row of CP-208 for a Secret or a
PersistentVolumeClaim, were removed, and the rows of CP-191 and of CP-203, CP-205 to CP-207, and CP-209 narrowed to
what the end-to-end tests still have to show, on 2026-12-29, when the operator came to install Cilium and to delete
retired add-on objects (step 3 of issue #676).

The rows of CP-205 and CP-206, and of CP-180, CP-191, and CP-209, were removed on 2026-12-29, when the end-to-end
tests of node pools and conformance came to set `Cilium` and to install no plugin, and the end-to-end test of node
pools came to claim them with real nodes and a running Cilium (step 4 of issue #676). On the same day the known
limitation about retired add-on objects without an entry of the field manager was added, as the owner had decided in
the review of the pull request of step 3 (#801) that CP-208 stays as it is.

The rows of CP-193 to CP-197 were removed on 2026-12-29, when the operator came to put the checksum of the data of
the ConfigMap of kube-proxy, CoreDNS, and the agents of the tunnel into their Pod templates, and to write the fields of
one node at a time into their DaemonSets and into the DaemonSet `cilium` (issue #690).

The known limitation about a deletion in the foreground was added on 2026-12-29 for issue #664, from a deletion of
each of the three layers alone in the foreground in the environment of the end-to-end tests.

CP-210 to CP-249 were added, CP-090, the terms, the scope, and the known limitations on the encryption, on a deleted
`ControlPlane` object, and on upgrades revised, on 2026-12-29 for issue #794, when the owner had decided that the
API server encrypts all resources in etcd, in M6 and before backups (decision 4 of ADR 0020), after the experiment
of issue #778 ([ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md)). The issues that implement them
follow from the [plan](plan.md#order-of-work-for-the-revision-of-issue-794).

CP-221 was revised, and the two known limitations about Events and about a resource in two API groups added, on
2026-12-30 for issue #820. Its experiment had tried what the plan of the encryption had not seen, on a control plane
of the operator with three members of etcd and two replicas, and found that an update that changes nothing stores
a stale value again for every resource, and that Events, which discovery lists in two API groups, lose entries of
`metadata.managedFields` when they are updated through the other group. The owner decided on its result that
Events are rewritten through `v1` only, and that the specification names the exception (decision 164 of the
[plan](plan.md#decisions)).

CP-194 and CP-206 were revised, the row of CP-206 added, the known limitations about the Cilium agents and about the
time of CP-194 given the numbers that were measured, and the known limitation about the pre-flight check of Cilium
added, on 2026-12-30 for issue #728. Its experiment had moved the Cilium of the operator by one minor version and
back, and the owner had decided three things on its result: the bound of CP-194 is 15 minutes instead of ten, CP-206
gets an exception for a node whose agent is being replaced, and the operator does not run the pre-flight check of
Cilium (decisions 157 to 159 of the [plan](plan.md#decisions)). The rule of the Background for a release that moves
the minor version of Cilium got its two additions on the same day (decision 161).

CP-203 was revised, CP-252 and CP-253 and their rows added, the precondition of the `portmap` plugin added to the
Background, and three known limitations about host ports added, on 2026-12-30 for issue #850. The first full
conformance run with the Cilium of the operator had failed in the test of host ports, the experiment of
[ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md) had confirmed the cause and tried two
ways on a cluster of the operator, and the owner had decided on its result that Cilium chains the `portmap` plugin
(decisions 169 to 174 of the [plan](plan.md#decisions)). Their rows were removed on the same day, when Cilium came
to chain the plugin and the end-to-end test of node pools came to claim CP-252 and CP-253 (issue #850).

CP-260 to CP-274 and the section on changing the Kubernetes version were added, and CP-006, CP-007, CP-030, CP-061,
CP-065, CP-151, and the row of kube-proxy in the table of the add-ons revised, on 2026-12-31 for issue #739, from
the experiment of issue #738 (decisions 175 to 190 of the [plan](plan.md#decisions)). Nothing of it is in the code:
issue #740 implements it, and until then the tests that claim CP-006 and CP-061 verify them as they were.

The row of CP-260 to CP-274 and of the revised CP-006, CP-030, CP-061, CP-065, CP-151, and CP-160 was removed on
2027-01-01 for issue #746, which closes M6c. Issue #740 implemented them, and tests claim each of them: the rules of the
schema on `spec.version`, the order of the parts, `status.version`, the condition `VersionUpToDate`, and, end to end,
`TestControlPlaneVersionChange`, which changes a control plane from `v1.36.8` to `v1.37.0` on every pull request. The
row of CP-210 to CP-249 was narrowed on the same day to what the encryption of the data in etcd still lacks, since the
operator has come to encrypt the data of a control plane that it starts (issue #823). It was narrowed again later that
day for issue #823, when the operator came to check the data of such a control plane, take `identity` out of its
configuration, and report the condition `DataEncrypted` and `status.encryption`. The specification stays `approved` for
the rows that are left: the encryption of the data in etcd (issues #824 to #827, and #748 for what waits for a backup),
the backups of CP-233 (issue #748), and the part of CP-206 that no test shows.

CP-275 to CP-287 and the section on the external endpoint were added, and CP-013, CP-031, CP-050 to CP-053, CP-055,
CP-062, the terms of the endpoint, the preconditions, the scope, and the known limitations revised, on 2027-01-02
for issue #916, from the decisions D1, D2, and D7 of the breakdown of M7 (#907), from
[ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md), and from the experiment
of #909 (decisions 191 to 214 of the [plan](plan.md#decisions)). The precondition that Pods of the management
cluster reach the kubelet port of the nodes was removed for every control plane: every connection of the API server
to a kubelet goes through the tunnel (CP-171), and #909 found it unneeded with those connections dropped on the
machine. The line of the scope that left reaching the API server from outside the management cluster to M7 was
replaced by what this revision does not offer. Nothing of it is in the code: issue #920 implements it, and the row
of CP-275 to CP-287 stays until then.

## Open questions

The revision of issue #916 has eight points that the owner has not decided. Everything else of it is decided, in
[ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md) and in the comments of
[#907](https://github.com/kkohtaka/kubernetesimal/issues/907), and the
[plan](plan.md#decided-by-the-owner-for-the-revision-of-issue-916) repeats it. The text above is written as each
recommendation has it, and the [plan](plan.md#proposed-for-the-revision-of-issue-916) has the options that were not
recommended and what each costs. Merging the revision accepts the recommendations.

1. **The name and the form of the field:** `spec.externalEndpoint.host`, a DNS name or an IPv4 address, in an
   object that has no port (CP-275). The API server is on port 6443 and the tunnel on port 8132 of that host.
2. **How the operator asks for the address:** when the host is an address, it sets `spec.loadBalancerIP` of the
   Service to it, and the API gets no field for annotations or for a class of load balancers (CP-280). A user who
   needs one annotates the Service, which the operator leaves.
3. **What the administrator's kubeconfig names:** the external endpoint, in the one Secret `<name>-kubeconfig`
   (CP-052, CP-053). It then works outside the management cluster, and inside only where the management cluster
   reaches the endpoint.
4. **How a fault of the load balancer is shown:** a condition of its own, `ExternalEndpointReady`, on objects with
   an external endpoint only, which nothing waits for (CP-286, CP-287). `Available` does not depend on it.
5. **What the operator does while the load balancer has no address, or another one than was given:** it never
   follows the load balancer. With an address as the host it writes that address everywhere at once and reports a
   mismatch; with a name as the host only the destination of the Service `kubernetes` waits for the address
   (CP-283).
6. **The node ports of the Service:** left as the management cluster allocates them, and promised to nobody
   (CP-280).
7. **A new promise for clients inside the workload cluster:** no request through the Service `kubernetes` fails
   while the API server is rolled (CP-284), which no requirement looked at before.
8. **The precondition that Pods of the management cluster reach the kubelet port of the nodes is removed,** for
   every control plane, also one without an external endpoint.

Before this revision no question was open. The owner answered the one question of the revision of issue #739 on
2026-12-31, as the draft recommended, and the
[plan](plan.md#decided-by-the-owner-for-the-revision-of-issue-739) records it:

1. **`spec.version` may be changed back while a change to the next minor version is in progress, and a patch
   version may be lowered** (CP-263, CP-271), as the `Etcd` kind has it for its version: the rules compare with the
   version that the control plane is at. Once the change is complete, a lower minor version is rejected (CP-260).
   Not taken: forward only, with which a version that does not start can be left only towards a higher one; and
   back only while no API server of the new version has become ready. The owner decided it knowing that going back
   after an API server of the new version has served is not covered by the documentation of Kubernetes and was not
   tried, which is a [known limitation](#known-limitations).

Before that, the owner answered the three questions of the draft of the revision of issue #850 on
2026-12-30, on the measurements of [ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md),
and the [plan](plan.md#decided-by-the-owner-for-the-revision-of-issue-850) records the answers with the options that
were not taken:

1. **The way to host ports:** Cilium chains the `portmap` plugin, and the kube-proxy of the operator stays as it is
   (CP-203, CP-252, CP-253). The replacement of kube-proxy by Cilium next to the kube-proxy of the operator was not
   taken.
2. **The `portmap` plugin on a node:** a precondition of the Background, which nothing checks in M5. A check is
   [issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852), for M7.
3. **The smoke subset of the conformance tests:** it gets the test of host ports, with the implementation.

The owner answered the four questions of the first drafts of the revision of
issue #794 on 2026-12-30, and the [plan](plan.md#decided-by-the-owner-for-the-revision-of-issue-794) records the
answers with the options that were not taken:

1. **The provider and the place of the keys:** `secretbox`, with keys that the operator creates and keeps in a
   Secret of the management cluster, and a copy in every backup that is encrypted to the recovery keys of the user
   (CP-210, BKP-095 to BKP-097).
2. **Clusters that exist:** every cluster is encrypted, also one that exists, with no field that turns it off
   (CP-215).
3. **The rotation:** every 90 days by default, from 7 to 365 days, with no setting that turns it off, and at once
   when the user asks (CP-230 to CP-232).
4. **A backup while a value cannot be encrypted:** none is taken (BKP-094).

The owner answered the one later question of the revision on 2026-12-30 too: only post-quantum recipients of age
(`age1pq1...`) are accepted as recovery keys (BKP-095), as the
[specification of backups](../backup/spec.md#open-questions) records.

**No setting turns the rotation off.** Every rotation rewrites the whole database. The experiment of
[#795](https://github.com/kkohtaka/kubernetesimal/issues/795) found that a database that is too large for its etcd
members fails at every compaction without any rewrite, and that the rewrite at the pace of CP-222 ran cleanly on one
that fits, so the rotation needs no switch. The owner decided on 2026-12-30 on that result that neither a switch nor
a slower rewrite is added, and that CP-225 keeps its 32 MiB.

The decisions of the coordinator of the work and those that were taken while drafting are in the
[plan](plan.md#decisions), so that they can be overruled. These are worth a look because a user sees them:

- **The keys live as long as the data** (CP-210, CP-239, decision 140): the Secret belongs to the `Etcd` object,
  stays when the `ControlPlane` object is deleted, and goes with the `Etcd` object.
- **A lost Secret is never replaced by a new key, and a copy of the user's is taken over** (CP-236, CP-238,
  decision 128).
- **No backup is taken before the data is encrypted** (BKP-094, decision 131).
- **A new key is written with only after a backup holds it,** where backups are scheduled, and a backup is taken
  for that at once (CP-248, BKP-098, decision 145).
- **Which keys are kept is decided by what each backup recorded when it started,** not by what its file shows
  (CP-233, BKP-096, decision 146).
- **A rotation is asked for with a time,** `spec.encryption.rotateKeysOlderThan` (CP-231, decision 148), and the
  time of the automatic rotation is spread over a tenth of the interval (decision 153).
