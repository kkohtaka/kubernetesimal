---
status: implemented
---

# Control planes

## Purpose

A user describes the control plane of a Kubernetes cluster with one `ControlPlane` object that names an `Etcd`
object, and the operator runs kube-apiserver, kube-controller-manager, and kube-scheduler for it, creates their
credentials, publishes a kubeconfig for administrators, keeps the control plane at the described size, and removes it
again. This specification says what the user can rely on.

It is the specification of milestone M3 of the [roadmap](../../roadmap.md), whose goal is that `kubectl` reaches an
API server that the operator created.

## Scope

The `ControlPlane` kind of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can
observe as a result of creating, changing, and deleting one: its specification and status, the Secrets and the Service
that belong to it, and the Kubernetes API that its API server serves.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster** is
the cluster whose control plane a `ControlPlane` object describes.

### Out of scope

- **Nodes.** A control plane of this specification has no nodes. Worker nodes, kubelets, the certificate that the API
  server presents to kubelets, bootstrap tokens, the signing of CertificateSigningRequests, a network plugin,
  kube-proxy, cluster DNS, and the tunnel from the API server into the workload cluster belong to M4. Until then a
  Pod that is created in the workload cluster is never run.
- **The objects that run the components.** The components run as Pods in the management cluster
  ([ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md)). The kinds, names, labels, and
  contents of the objects that run them are how the operator is built, not an interface. They may change, and a later
  form of the control plane may not have them at all.
- **Reaching the API server from outside the management cluster.** M7 specifies it.
- **Changing the Kubernetes version.** `spec.version` cannot be changed. M6 specifies upgrades.
- **Renewing anything but the administrator's certificate.** The authorities and the certificates of the components
  are not renewed. M6 specifies their rotation.
- **The `Etcd` object.** The user creates it, and it stays the user's. See the
  [specification of etcd clusters](../etcd/spec.md). A `Cluster` kind that owns both belongs to M5.
- **Cluster API.** Nothing of Cluster API is installed, imported, or required. The names of the fields and of the
  Secrets follow its control plane contract where they say the same thing
  ([ADR 0007](../../adr/0007-cluster-api-conformance.md)), and that is all.
- **Settings of the components.** Images, extra arguments, resources, feature gates, admission plugins, audit,
  encryption of Secrets at rest, authentication other than by client certificate and service account token, a Pod
  network range, and a cluster domain other than `cluster.local` cannot be set.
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
- `spec.serviceCIDR` does not overlap with the addresses of the Services, the Pods, and the nodes of the management
  cluster.

The operator is tested with one Kubernetes version, `v1.37.0`, the version of the management cluster in the
end-to-end tests. Any other version of the form that CP-002 accepts is taken as it is: nothing checks that it exists,
that it is supported, or that the components of that version accept the arguments the operator gives them.

### Terms

- A **control plane** is what one `ControlPlane` object describes. Its **components** are kube-apiserver (the **API
  server**), kube-controller-manager (the **controller manager**), and kube-scheduler (the **scheduler**).
- A **replica** of a component is one running instance of it. A replica is **ready** when the management cluster
  reports it as ready, which it does while the replica answers its own health check.
- The **etcd cluster** of a control plane is the one of the `Etcd` object that `spec.etcdRef` names, and the **etcd
  authority** is the certificate authority of that object (ETCD-010).
- The **cluster authority** is the certificate authority in the Secret `<name>-ca`, and the **front proxy authority**
  the one in the Secret `<name>-proxy`.
- The **endpoint** is `spec.controlPlaneEndpoint`, and the **endpoint name** is its host,
  `<name>-apiserver.<namespace>.svc`.
- The **administrator's kubeconfig** is the kubeconfig in the Secret `<name>-kubeconfig`.
- The **objects with expected names** of a control plane are the objects that the operator creates under a name that
  is derived from the name of the `ControlPlane` object: the Secrets `<name>-ca`, `<name>-proxy`, `<name>-sa`,
  `<name>-apiserver-tls`, `<name>-front-proxy-client`, `<name>-apiserver-etcd-client`, `<name>-controller-manager`,
  `<name>-scheduler`, and `<name>-kubeconfig`, the Service `<name>-apiserver`, and the objects that run the
  components, whatever their kinds and names are (see [Out of scope](#out-of-scope)).
- An object is **owned by the operator** when its `metadata.ownerReferences` has an entry with `controller: true` that
  names the `ControlPlane` object. That is the entry the operator sets when it creates the object. An object without
  such an entry, such as one that a user created, is not owned by the operator, whatever its labels or contents.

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
- **CP-005**: Creating or updating a `ControlPlane` object is rejected when `spec.serviceCIDR` is missing, or is not
  an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix, such as
  `10.96.0.0/16`. The error names the field `spec.serviceCIDR`.
- **CP-006**: Updating a `ControlPlane` object is rejected when it changes `spec.version`, `spec.etcdRef`, or
  `spec.serviceCIDR`. The error names the field that was changed.
- **CP-007**: The default of CP-001 and the rejections of CP-002 to CP-006 and of CP-008 also apply while the operator
  is not running.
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
  the first address of `spec.serviceCIDR` after the network address, such as `10.96.0.1` for `10.96.0.0/16`. Its
  `tls.key` is the matching private key.
- **CP-014**: The operator creates the Secret `<name>-front-proxy-client` of the type `kubernetes.io/tls`. Its
  `tls.crt` is a certificate with the common name `front-proxy-client` that is signed by the front proxy authority,
  valid for ten years, and valid for client authentication. Its `tls.key` is the matching private key.
- **CP-015**: Once the `Etcd` object is ready as CP-020 says, the operator creates the Secret
  `<name>-apiserver-etcd-client` of the type `kubernetes.io/tls`. Its `tls.crt` is a certificate with the common name
  `kube-apiserver-etcd-client` that is signed by the etcd authority, valid for ten years, and valid for client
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
  the `ControlPlane` object is reconciled or changed.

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

### The API server

- **CP-030**: The API server serves the Kubernetes API of the version in `spec.version`: a request for `/version` is
  answered with that version as `gitVersion`.
- **CP-031**: The certificate that the API server presents on the endpoint is the one of CP-013. A client that trusts
  only the cluster authority and connects under the endpoint name accepts it.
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
- **CP-035**: The API server gives Services of the workload cluster addresses from `spec.serviceCIDR`. The Service
  `kubernetes` of the namespace `default` has the first address after the network address, the one that the
  certificate of CP-013 names.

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

- **CP-050**: The operator creates the Service `<name>-apiserver` of the type `ClusterIP`, with a port named `https`
  on port 6443. It has no node port and no external address.
- **CP-051**: The operator writes `spec.controlPlaneEndpoint` once it has created the Service: `host` is
  `<name>-apiserver.<namespace>.svc`, and `port` is 6443. It does so whether or not a replica of the API server is
  ready.
- **CP-052**: Once the endpoint is written, the operator creates the Secret `<name>-kubeconfig` of the type `Opaque`.
  Its `value` is a kubeconfig whose server is `https://` followed by the host and the port of the endpoint, whose
  certificate authority is the certificate of the cluster authority, and whose client certificate has the common name
  `kubernetes-admin` and the organization `system:masters`, is signed by the cluster authority, valid for client
  authentication, and valid for 365 days. The kubeconfig holds the certificates and the key themselves, names no
  file, and has a current context, so that a client needs nothing else.
- **CP-053**: A client in a Pod of the management cluster that has nothing but the administrator's kubeconfig reaches
  the API server: `kubectl get namespaces` succeeds, and lists `default`, `kube-system`, `kube-public`, and
  `kube-node-lease`. The same client may create, change, and delete any object of the workload cluster.
- **CP-054**: Within ten minutes after the client certificate of the administrator's kubeconfig has fewer than 180
  days left, or has expired, the operator replaces the client certificate and its key in the Secret
  `<name>-kubeconfig` with new ones as CP-052 describes. Nothing else of the control plane changes for it: no replica
  is restarted, and the other Secrets keep their contents. The certificate that was replaced is accepted by the API
  server until it expires.
- **CP-055**: The endpoint does not change for as long as the `ControlPlane` object exists. When something else
  changes or removes `spec.controlPlaneEndpoint`, the operator writes the value of CP-051 again within one minute.
  When the Service is deleted, the operator creates it again within one minute, and the endpoint, the certificates,
  and the kubeconfigs stay as they are.

### Status

- **CP-060**: `status.readyReplicas` is the smallest of three numbers: the ready replicas of the API server, of the
  controller manager, and of the scheduler.
- **CP-061**: `status.version` is the `gitVersion` that the API server last answered a request for `/version` with,
  made as CP-062 says. It is absent until the first answer.
- **CP-062**: The condition `Available` is `True` when a request for `/readyz` at the endpoint, made with the
  credentials of the administrator's kubeconfig and accepting only a server that CP-031 describes, is answered with
  the HTTP status 200. Otherwise it is `False`. It is also `False`, whatever that request is answered with, in the
  cases for which the table of CP-064 gives the reasons `Deleting`, `EtcdInUse`, and `WaitingForEtcd`. It does not
  depend on the controller manager or the scheduler.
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
  | `Available` | `True` | `APIServerReady` | The request of CP-062 is answered with the HTTP status 200. |
  | `Available` | `False` | `APIServerNotReady` | Any other outcome of that request, including no answer, no endpoint yet, and a certificate that CP-031 does not describe. |
  | `NameConflict` | `True` | `ObjectNotOwned` | An object with an expected name is not owned by the operator, as CP-103 says. |
  | `NameConflict` | `False` | `NoConflict` | No such object is left. |

- **CP-065**: When the API server begins to answer, when a replica becomes ready, and when a replica stops being
  ready, `status.readyReplicas`, `status.version`, `status.initialization`, and the conditions show it within 30
  seconds. When the API server stops answering, the condition `Available` shows it within one minute. These bounds
  hold while the API server of the management cluster accepts writes of the status.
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

### Deleting

- **CP-090**: When a `ControlPlane` object is deleted, the operator stops all replicas of its components, and deletes
  the Service, the Secrets of CP-010 to CP-017, and the Secret `<name>-kubeconfig`. The `ControlPlane` object is gone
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

## API changes

A new kind, `ControlPlane`, in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, namespaced, with the
plural `controlplanes` and a status subresource. No existing kind changes.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.version` | string | The user | Required. `vMAJOR.MINOR.PATCH` (CP-002). Cannot be changed (CP-006). |
| `spec.replicas` | integer | The user | Default 1, minimum 1 (CP-001, CP-003). One number for all three components. |
| `spec.etcdRef.name` | string | The user | Required, not empty (CP-004). Names an `Etcd` object in the same namespace. Cannot be changed (CP-006). |
| `spec.serviceCIDR` | string | The user | Required. An IPv4 network with a prefix length from 12 to 28 (CP-005). Cannot be changed (CP-006). |
| `spec.controlPlaneEndpoint.host` | string | The operator | Optional as a whole. `host` is not empty when the field is present (CP-051, CP-055). |
| `spec.controlPlaneEndpoint.port` | integer | The operator | 1 to 65535 when the field is present. |
| `status.initialization.controlPlaneInitialized` | boolean | The operator | Absent until `true` (CP-063). |
| `status.version` | string | The operator | Absent until the API server answered (CP-061). |
| `status.readyReplicas` | integer | The operator | CP-060. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Available` and `NameConflict` (CP-064). |

- The name of a `ControlPlane` object is limited as CP-008 says, by a rule in the schema.
- All validation and the default are in the schema, as markers and CEL rules. There is no admission webhook.
- The kind has no scale subresource and no `status.phase`.
- `kubectl get controlplanes` prints the columns `Version` (`spec.version`), `Replicas` (`spec.replicas`), `Ready`
  (`status.readyReplicas`), `Available` (the status of the condition), and `Initialized`
  (`status.initialization.controlPlaneInitialized`).
- The condition types `Available` and `NameConflict` and the reasons of CP-064 are part of the API.

The etcd specification does not change. The operator reads the status of an `Etcd` object as that specification
defines it (ETCD-013, ETCD-033, ETCD-041) and issues one more certificate from its authority (CP-015).

## Permission changes

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `controlplanes` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects, the finalizer, and writing the endpoint (CP-051). The operator does not create or delete `ControlPlane` objects. |
| `kubernetesimal.kkohtaka.org` | `controlplanes/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `controlplanes/finalizers` | `update` | Owner references that block deletion. |
| `apps` | `deployments` | `create`, `delete`, `get`, `list`, `patch`, `update`, `watch` | Running the components ([ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md)). |

It uses permissions that it already has for Secrets, Services, `Etcd` objects, and events. It gets no permission on
Pods, ConfigMaps, or nodes, and it has no credentials in the workload cluster other than the administrator's
kubeconfig, which it uses for the requests of CP-061 and CP-062 only.

## Known limitations

These are true of a control plane of this specification, are not requirements, and are not changed by it. Nobody
should rely on them staying this way.

**Security**

- The private keys of the authorities and of the service accounts are Secrets of the namespace, readable by everyone
  who may read Secrets there. The same holds for the administrator's kubeconfig.
- The administrator's certificate is in the group `system:masters`, which the API server lets do everything whatever
  the RBAC rules of the workload cluster say. A certificate that was replaced (CP-054), or copied out of the Secret,
  cannot be revoked and is accepted until it expires.
- The authorities and the certificates of the components are valid for ten years and are never renewed.
- Everything in the management cluster that reaches the Service reaches the API server, and the API server answers
  requests without credentials as Kubernetes does by default, such as for `/version` and `/healthz`.
- Secrets of the workload cluster are not encrypted in the etcd cluster.
- When one of the Secrets of CP-010 to CP-017 is deleted, the operator creates it again with new keys, which the
  running replicas, the other certificates, and the clients of the workload cluster do not have.

**Resilience**

- A control plane with one replica is unavailable from the loss of its API server until the replica is replaced.
- The control plane is only as available as its etcd cluster and as the management cluster that runs it.
- Nothing keeps a user from deleting or shrinking the `Etcd` object that a control plane uses.
- When a `ControlPlane` object is deleted, the objects of its workload cluster stay in the etcd cluster. A new
  `ControlPlane` object that names the same `Etcd` object serves them again, with new authorities and keys that
  nothing in those objects matches. To start empty, create a new `Etcd` object.
- When an update of the operator changes how the components are run, their replicas are replaced one at a time. With
  one replica that is an interruption.

**Function**

- The workload cluster has no nodes. Pods are not run, and the API server cannot reach webhooks or aggregated API
  servers that would run in it.
- The controller manager signs nothing: CertificateSigningRequests are not signed, and a Secret of the type
  `kubernetes.io/service-account-token` gets no token.
- `spec.version` is not checked against the versions that exist or that the etcd cluster supports. A control plane
  with a version that cannot run never becomes available, and says so only with the reason `APIServerNotReady`.
- IPv6 and dual-stack Service networks are not supported.

## Open questions

None. The decisions of the owner and the decisions that were taken while drafting are listed in the
[plan](plan.md#decisions), so that they can be overruled.
