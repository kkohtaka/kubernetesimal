# Plan for the control plane specification

This plan belongs to the [specification of control planes](spec.md). It says how the requirements are going to be
met and tested. It is based on [ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md),
[ADR 0007](../../adr/0007-cluster-api-conformance.md), the breakdown of milestone M3 into the issues #437 to #452,
and a reading of the etcd layer. No control plane was run when it was written. Issue #438 ran the components by
hand afterwards, with the arguments of this plan, and its results are in
[What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner).

## Decisions

Each one is a choice between behaviors that a user can observe, so each one is the owner's to overrule before the
specification is approved.

### Decided by the owner

On 2026-12-18 the owner accepted the recommended option of each of the thirteen questions of issue #437. They are
repeated here with what follows from them in the specification.

1. **D1: M3 starts on the etcd layer as it is.** The unbuilt work of M2 (replacing etcdadm, the authority's key out of
   the guests, rotation, persistent disks) moves to before M4. The control plane depends on the contract of the
   `Etcd` kind only: its condition `Ready`, its cluster Service, and its authority. The roadmap has to say so. That
   edit is not part of the pull request of this specification, which holds only these two documents, see decision 37.
2. **D2: one kind, `ControlPlane`,** for all three components.
3. **D3: the fields** `spec.version`, `spec.replicas`, `spec.controlPlaneEndpoint`, `spec.etcdRef`,
   `spec.serviceCIDR`, `status.initialization.controlPlaneInitialized`, `status.version`, `status.readyReplicas`, and
   `status.conditions`, and no others. The version is written with a leading `v`, as the contract of Cluster API
   writes it, although the `Etcd` kind writes `3.5.1` without one.
4. **D4: the user creates the `Etcd` object,** and `spec.etcdRef` names it. The control plane does not own it.
5. **D5: the operator signs the API server's etcd client certificate itself,** with the authority that
   `status.caPrivateKeyRef` of the `Etcd` object names (CP-015). The etcd specification does not change. When the
   PKI is redesigned, the `Etcd` controller should become the only issuer of its authority.
6. **D6: any version of the form `vMAJOR.MINOR.PATCH` is accepted,** there is no default, the operator is tested with
   `v1.37.0`, and `spec.version` cannot be changed until M6 specifies upgrades (CP-002, CP-006).
7. **D7: the administrator's certificate is valid for one year and renewed in M3** (CP-052, CP-054). The authorities
   and the certificates of the components wait for M6.
8. **D8: the Secrets have the names of Cluster API,** `<name>-ca`, `<name>-proxy`, `<name>-sa`,
   `<name>-kubeconfig` with the key `value`, and `<name>-apiserver-etcd-client`, without its Secret type and label.
   The Service is `<name>-apiserver`, because the cluster Service of an `Etcd` object is `<name>`.
9. **D9: `spec.replicas` defaults to one, and any number from one is accepted** (CP-001, CP-003). The end-to-end test
   uses two.
10. **D10: the Service is of the type `ClusterIP` only** (CP-050).
11. **D11: the keys in the etcd cluster are left when a `ControlPlane` object is deleted** (CP-092), which is a known
    limitation, and CP-023 keeps two control planes off one `Etcd` object.
12. **D12: the end-to-end test uses an `Etcd` object of one member,** unless issue #438 shows room for three. It
    does, so the end-to-end test uses three members, see
    [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner).
13. **D13: the labels `specification` and `needs-owner` exist.** Nothing in the specification follows from it.

### Decided while drafting

**The API**

14. **The status names no Secrets.** The etcd layer names its Secrets in the status (ETCD-013). The `ControlPlane`
    kind does not: D3 lists the fields of the status and has no references, the names of the Secrets are fixed by the
    specification as Cluster API fixes them, and every reference would be a field to keep compatible and to keep true
    during a deletion (ETCD-072). Issue #441 says that the Secrets are named in the status. That sentence is not
    followed. If the owner prefers references, they are added as optional fields without breaking anything.
15. **`spec.serviceCIDR` is required and has no default (CP-005).** The usual default, `10.96.0.0/12`, is also the
    usual range of the management cluster, and the nodes of M4 are on the network of the management cluster and
    reach the API server through one of its Services. A default would make the overlap the normal case. A default
    can be added later without breaking anyone, and cannot be removed.
16. **The range is IPv4 only, with a prefix length from 12 to 28 (CP-005).** kube-apiserver accepts no IPv4 range
    larger than a /12. The upper bound leaves 14 addresses, enough for the Service `kubernetes`, cluster DNS, and a
    few more. IPv6 and dual-stack are left out.
17. **`spec.etcdRef` and `spec.serviceCIDR` cannot be changed (CP-006),** like `spec.version`. Another etcd cluster
    is another workload cluster, and another range invalidates the serving certificate of CP-013 and the addresses of
    every Service that exists.
18. **The name of a `ControlPlane` object is a DNS label of at most 53 characters that begins with a letter
    (CP-008).** The Service `<name>-apiserver` has to be a valid Service name of at most 63 characters, and without
    the rule a longer name would be accepted and then never get a Service. This is a requirement more than the range
    CP-001 to CP-007 that issue #439 cites, see decision 36.
19. **The kind has no scale subresource, no `status.replicas`, and no `status.phase`.** D3 does not list them. The
    contract of Cluster API asks a control plane that has `spec.replicas` for more replica counts and for the scale
    subresource. The experiment of issue #451 shows what an adapter needs, and they can be added then.

**Credentials**

20. **The Secrets of the components have fixed names (CP-013, CP-014, CP-016, CP-017):** `<name>-apiserver-tls`,
    `<name>-front-proxy-client`, `<name>-controller-manager`, and `<name>-scheduler`. Cluster API has no names for
    them, because its control planes keep them on the disks of machines. They are named in the specification so that
    the rules for objects with expected names (CP-100 to CP-104) cover them, and so that the tests of the Secrets
    compare against a specified object. The names are chosen so that none of the nine suffixes is the end of
    another: `<name>-controller-manager-kubeconfig` would be both the kubeconfig of the controller manager of `a`
    and the administrator's kubeconfig of a control plane called `a-controller-manager`.
21. **Types and keys.** Certificates are Secrets of the type `kubernetes.io/tls` with `tls.crt` and `tls.key`, as in
    the etcd layer and as Cluster API reads them. Kubeconfigs are `Opaque` with the key `value`. The service account
    key pair is `Opaque` with the public key under `tls.crt` and the private key under `tls.key`, the keys Cluster
    API uses, and not `kubernetes.io/tls`, because it holds no certificate.
22. **Validity (CP-010 to CP-017, CP-052, CP-054).** The authorities and the certificates of the components are valid
    for ten years, as in the etcd layer, because nothing renews them before M6 and a shorter time would be a date on
    which every control plane stops. The administrator's certificate is valid for 365 days and is replaced when
    fewer than 180 days are left, so that a kubeconfig read from the Secret at any time is good for at least 180
    days. The bound of ten minutes in CP-054 is the time the operator may take to notice.
23. **The administrator is `kubernetes-admin` in the group `system:masters` (CP-052),** as in the kubeconfig that
    Cluster API's own control plane provider publishes. The alternative that kubeadm moved to, a group that a
    ClusterRoleBinding gives the role `cluster-admin`, needs the operator to write into the workload cluster, which
    it does not do in M3. The cost is a known limitation: RBAC cannot restrict this certificate.
24. **Each certificate has a random serial number (CP-018).** The etcd layer gives all certificates the same one,
    which is one of its known limitations.
25. **The cluster domain is `cluster.local`, and the issuer of service account tokens is
    `https://kubernetes.default.svc.cluster.local` (CP-013, CP-033),** what kubeadm uses by default. The issuer cannot
    be changed later without invalidating tokens, so it is the common one.
26. **Authentication and authorization are those of a default kubeadm cluster (CP-032):** client certificates of the
    cluster authority, service account tokens, requests without credentials treated as `system:anonymous`, and the
    authorization modes `Node` and `RBAC`. Requests without credentials are not turned off, because a node of M4
    reads public information that way when it joins.
27. **The controller manager signs nothing in M3, and the API server has no certificate for kubelets.** The
    controller manager gets neither the private key of the cluster authority nor the one of the service accounts,
    although ADR 0006 foresees both, because nothing in M3 could test what it does with them: there are no nodes that
    ask for certificates. M4 adds the keys together with requirements. The front proxy authority and its client
    certificate are created now, as the roadmap asks, and CP-034 is how they can be observed without an aggregated
    API server.
28. **A user cannot bring an authority.** Cluster API lets a user create `<name>-ca` before the cluster. Here such a
    Secret is an object with an expected name that the operator does not own, and it stops the control plane with the
    condition `NameConflict` (CP-102, CP-103), as the owner decided for the etcd layer in issue #385.
29. **A Secret that is deleted is created again with new keys,** as in the etcd layer. It is listed as a known
    limitation. Refusing to create an authority again once the control plane has been initialized would be safer,
    and belongs with the rotation of M6.

**Waiting for etcd**

30. **The operator waits for the condition `Ready` of the `Etcd` object once, before it starts the first replica,
    and never stops a control plane because of its etcd cluster afterwards (CP-020).** An API server whose etcd
    cluster is down fails its own health check, and the condition `Available` reports that. The authorities do not
    wait, so that their Secrets exist as early as possible.
31. **The oldest `ControlPlane` object has the etcd cluster (CP-023).** Who has it is computed from the objects on
    every pass. Nothing is written to the `Etcd` object, so D4 and D5 hold, and nothing has to be released when a
    control plane goes away. A control plane that runs is never displaced, because every other one is younger.
32. **The API server reaches etcd by the name of the cluster Service (CP-021),** `<etcd>.<namespace>.svc`, the name
    that members carry in their certificates (ETCD-016) and under which the operator itself verifies them (ETCD-017).

**Reaching the control plane**

33. **The endpoint is a name, `<name>-apiserver.<namespace>.svc`, and the port is 6443 (CP-051).** The cluster
    address of the Service changes when the Service is created again, and the name does not, so the certificates and
    the kubeconfigs survive that (CP-055). It is the same reasoning as decision 11 of the etcd plan. The name does
    not contain the cluster domain of the management cluster, which the operator does not know.
34. **The operator writes `spec.controlPlaneEndpoint` back when someone changes it (CP-055).** The schema cannot tell
    the operator from a user, and cannot compute the name, because a rule of the schema does not see the namespace.

**Status**

35. **Two conditions, `Available` and `NameConflict`, with the reasons of CP-064.** `Available` is about the API
    server alone (CP-062): the controller manager and the scheduler show in `status.readyReplicas`.
    `status.readyReplicas` is the smallest count of the three components (CP-060), because D3 has one number and a
    control plane is only as complete as its weakest component. `status.version` is what the API server reports
    (CP-061), not a copy of `spec.version`. The request of CP-062 is made with the administrator's kubeconfig, so the
    operator needs no credential of its own in the workload cluster. The bounds of CP-065, CP-070, and CP-071 are
    chosen from the intervals in the design below and from the defaults of Kubernetes' leader election, and are meant
    to be loose.

**Requirements beyond those the issues cite**

36. **Three requirements have numbers that no issue of M3 cites yet.** The numbers that the issues #439 to #450 cite
    mean what those issues take them to mean. Added are CP-008 (the name, decision 18), CP-035 (the address range
    of Services, which `spec.serviceCIDR` would otherwise have no requirement for), and CP-074 (the control plane
    keeps running when the operator restarts, as ETCD-082). The [order of work](#order-of-work) gives each to an
    issue: CP-008 to #439, CP-035 to #443 and #447, and CP-074 to #445.
37. **The roadmap is not changed here.** D1 asks that the roadmap says that M3 starts before the work of M2 is done.
    Issue #437 limits this pull request to the two documents, so that edit needs a pull request of its own, or goes
    into the one of issue #450, which updates the roadmap anyway.

**Other**

38. **Deleting stops the components before it deletes what they use (CP-091),** and waits for the replicas to be
    gone, as ETCD-070 waits for the virtual machines.
39. **Replicas are spread over nodes as a preference, not a rule (CP-072).** A rule would leave the second replica
    unscheduled on the single node of the end-to-end tests.

## Design

### The API (CP-001 to CP-008)

`api/v1alpha1/controlplane_types.go`:

```go
type ControlPlaneSpec struct {
	Version              string             `json:"version"`
	Replicas             *int32             `json:"replicas,omitempty"`
	EtcdRef              LocalEtcdReference `json:"etcdRef"`
	ServiceCIDR          string             `json:"serviceCIDR"`
	ControlPlaneEndpoint *APIEndpoint       `json:"controlPlaneEndpoint,omitempty"`
}

type LocalEtcdReference struct {
	Name string `json:"name"`
}

type APIEndpoint struct {
	Host string `json:"host"`
	Port int32  `json:"port"`
}

type ControlPlaneStatus struct {
	Initialization *ControlPlaneInitializationStatus `json:"initialization,omitempty"`
	Version        *string                           `json:"version,omitempty"`
	ReadyReplicas  int32                             `json:"readyReplicas,omitempty"`
	Conditions     []metav1.Condition                `json:"conditions,omitempty"`
}

type ControlPlaneInitializationStatus struct {
	ControlPlaneInitialized *bool `json:"controlPlaneInitialized,omitempty"`
}
```

- `spec.version`: a pattern like the one of `Etcd`, with a leading `v`.
- `spec.replicas`: `+kubebuilder:default=1` and `+kubebuilder:validation:Minimum=1`.
- `spec.etcdRef.name`: `MinLength=1`, and `LocalEtcdReference` is `+structType=atomic` like
  `LocalPersistentVolumeClaimReference`.
- `spec.serviceCIDR`: a CEL rule with the CIDR library of Kubernetes, `isCIDR(self) && cidr(self).ip().family() == 4
  && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self)`.
- `spec.version`, `spec.etcdRef`, and `spec.serviceCIDR`: a transition rule `self == oldSelf` on each field, so that
  the error names the field.
- The name: two CEL rules on the root of the schema, which may read `self.metadata.name`, one for the length and
  one for the form, each with its own message.
- `status.conditions`: `+listType=map` and `+listMapKey=type`.
- `+kubebuilder:ac:generate=true`, so that `make generate` generates the apply configuration, as for `Etcd`.
- Print columns as the specification lists them.

The schema tests are like `etcd_schema_test.go`: they run against the API server of envtest without a controller,
which is what shows CP-007. `make api-check` has nothing to compare a new kind with.

### The `pki` package

Issue #440 adds what the control plane needs, without changing what the functions of the etcd layer do:

- a server certificate from an authority, with a common name, DNS names, and IP addresses,
- a client certificate from an authority, with a common name and organizations,
- options for the validity and for the clock, and a random serial number of 128 bits for the new functions,
- a key pair without a certificate, as a private key and a public key in PEM,
- a kubeconfig from a server URL, the certificate of an authority, and a client certificate and key.

Keys are RSA with 4096 bits, the default of the package (`DefaultKeySize`), as the package issues them today.

### The reconciler (`controllers/controlplane`)

One controller with one reconciler. It takes a copy of the specification and the status, returns the new status, and
the caller writes it, as the other reconcilers do. It watches `ControlPlane` objects, the Deployments, Services, and
Secrets that they own, and `Etcd` objects, which a field index on `spec.etcdRef.name` maps to the `ControlPlane`
objects that name them. A change or the deletion of a `ControlPlane` object also enqueues the others with the same
`spec.etcdRef`, for CP-023.

A pass does these steps in order. A step that cannot go on returns a `RequeueError`, and the steps after it do not
run. The status is computed and written after every pass.

1. Add the finalizer. When the object is being deleted, run the [deletion](#deleting-cp-090-to-cp-092) and stop.
2. Create the Secrets that need nothing but the object: `<name>-ca`, `<name>-proxy`, `<name>-sa`,
   `<name>-apiserver-tls`, `<name>-front-proxy-client`, `<name>-controller-manager`, `<name>-scheduler`. Each is
   created only when it does not exist, with `k8s/secret.CreateOnlyIfNotExist` and the `ControlPlane` object as its
   controller owner (CP-019, CP-100). The names in the certificate of CP-013 and the server in the kubeconfigs follow
   from the name, the namespace, and `spec.serviceCIDR`, so they do not wait for the Service.
3. Create the Service `<name>-apiserver`, and write `spec.controlPlaneEndpoint` with a server-side apply of that one
   field under the field manager `kubernetesimal-controlplane-reconciler`, forcing ownership. A user who changes the
   field takes it over, and the next apply takes it back (CP-055).
4. Create the Secret `<name>-kubeconfig`, and replace its client certificate when it is due
   ([renewal](#the-administrators-kubeconfig-cp-052-cp-054)).
5. Decide whether this object has the etcd cluster (CP-023): list the `ControlPlane` objects of the namespace with
   the same `spec.etcdRef.name`, and compare creation time and name. If another one has it, stop.
6. Unless the Deployment of the API server already exists: read the `Etcd` object, and stop while it is missing,
   not `Ready`, or without `serviceRef`, `caCertificateRef`, or `caPrivateKeyRef` in its status (CP-020).
7. Create the Secret `<name>-apiserver-etcd-client`, signed with the key that `caPrivateKeyRef` names (CP-015). The
   operator reads that Secret and writes nothing to it.
8. Create or update the three Deployments.
9. Ask the API server for `/readyz` and `/version` ([status](#status-cp-060-to-cp-066)).

While the object exists, every pass ends with a requeue after ten seconds, which is what repeats the request of
step 9 and notices that a certificate is due. The controller has more than one worker, and the request has a timeout
of five seconds, so a control plane that does not answer does not hold up the others.

### The components

Three Deployments, `<name>-apiserver`, `<name>-controller-manager`, and `<name>-scheduler`, each with `spec.replicas`
replicas, owned by the `ControlPlane` object. Their names are not part of the specification. Each one:

- runs the image `registry.k8s.io/<component>:<spec.version>`,
- mounts its Secrets as files, and gets no key in an argument or an environment variable,
- has a rolling update with a surge of one and nothing unavailable, so a change of the template never takes a ready
  replica away before its replacement is ready,
- prefers nodes that run no other replica of the same component, with a preferred Pod anti-affinity on the host name
  (CP-072),
- has a readiness probe on the component's own health endpoint (`/readyz` on port 6443 for the API server, `/healthz`
  on 10257 for the controller manager and on 10259 for the scheduler),
- does not mount a service account token of the management cluster, runs as a user that is not root with a read-only
  root file system, drops all capabilities, and gets the requests for CPU and memory of
  [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner). The API server adds back
  `NET_BIND_SERVICE`: its binary in the image carries that file capability, and without it in the bounding set the
  binary cannot be executed at all (`exec /usr/local/bin/kube-apiserver: operation not permitted`), although port
  6443 does not need it. The Secrets are mounted with mode `0440` and an `fsGroup`, so that the user can read them.

**kube-apiserver** gets, among the arguments that every API server needs:

| Argument | Value | Requirement |
|---|---|---|
| `--etcd-servers` | `https://<etcd>.<namespace>.svc:2379` | CP-021 |
| `--etcd-cafile` | `tls.crt` of the Secret that `caCertificateRef` of the `Etcd` object names, mounted without its `tls.key` | CP-021 |
| `--etcd-certfile`, `--etcd-keyfile` | `<name>-apiserver-etcd-client` | CP-015, CP-021 |
| `--tls-cert-file`, `--tls-private-key-file` | `<name>-apiserver-tls` | CP-031 |
| `--client-ca-file` | `tls.crt` of `<name>-ca` | CP-032, CP-034 |
| `--service-account-key-file`, `--service-account-signing-key-file`, `--service-account-issuer` | `<name>-sa`, and the issuer of decision 25 | CP-033 |
| `--requestheader-client-ca-file`, `--requestheader-allowed-names`, `--proxy-client-cert-file`, `--proxy-client-key-file` | `tls.crt` of `<name>-proxy`, `front-proxy-client`, `<name>-front-proxy-client` | CP-034 |
| `--service-cluster-ip-range` | `spec.serviceCIDR` | CP-035 |
| `--authorization-mode` | `Node,RBAC` | CP-032 |
| `--secure-port`, `--advertise-address` | 6443, and the address of the Pod | CP-050 |

The Secret of the etcd authority is mounted with only its `tls.crt`, so the private key of that authority does not
enter a Pod. The same holds for `<name>-ca` and `<name>-proxy` in every Pod: in M3 no component gets the private key
of an authority (decision 27).

**kube-controller-manager** gets `--kubeconfig`, `--authentication-kubeconfig`, and `--authorization-kubeconfig`
from `<name>-controller-manager`, `--root-ca-file` from `tls.crt` of `<name>-ca` (CP-040), `--leader-elect`
(CP-042), and `--use-service-account-credentials`. **kube-scheduler** gets the same three kubeconfig arguments from
`<name>-scheduler` and `--leader-elect`. Both generate the certificate of their own health endpoint in an `emptyDir`.

The Secrets never change once they exist (CP-019), and the administrator's kubeconfig is not mounted anywhere, so no
change of a Secret has to restart a Pod.

### The Service and the endpoint (CP-050, CP-051, CP-055)

`k8s/service` reconciles the Service `<name>-apiserver`: `ClusterIP`, port `https` 6443, selecting the Pods of the
API server by labels that carry the name of the `ControlPlane` object. A replica that is not ready gets no
connections, by the readiness probe.

### The administrator's kubeconfig (CP-052, CP-054)

The Secret is created like the others. On every pass the reconciler parses the client certificate in it, and when
fewer than 180 days are left on the reconciler's clock, it issues a new certificate and key and updates the Secret.
The clock is an interface that `main.go` fills with the real one. This is the only Secret the operator ever updates.
The cluster, the user, and the context of the kubeconfig are named after the `ControlPlane` object.

### Status (CP-060 to CP-066)

The reconciler is the only writer of the status. It writes with server-side apply under the field manager
`kubernetesimal-controlplane-reconciler`, sends every field it owns on each apply, and returns a failed write from
`Reconcile` so that it is retried with backoff (CP-066), with `WithStatusError` as the etcd reconcilers do. A second
writer, like the prober of the etcd layer, is not needed: nothing in a pass blocks for long.

- `readyReplicas`: the smallest `status.readyReplicas` of the three Deployments, and zero while one is missing or
  not owned (CP-060, CP-101).
- `Available`, `version`, and `initialization.controlPlaneInitialized`: from a client behind a small interface, with
  two calls, ready and version. The real one makes HTTPS requests to the endpoint with a `tls.Config` whose pool
  holds only the cluster authority, whose `ServerName` is the endpoint name, and whose client certificate is the one
  of `<name>-kubeconfig`. `controlPlaneInitialized` is sent as `true` on every apply once it has been set, so that it
  is never removed (CP-063).
- The reasons of CP-064 are constants in `api/v1alpha1`. `NameConflict` is written with the helper pattern of the
  `Etcd` kind, and appears only once a conflict was found (CP-103).

### Deleting (CP-090 to CP-092)

The finalizer runs the steps of CP-091. Each step deletes its objects, waits until they are gone, and only then lets
the next step start. The Deployments are deleted in the foreground, so a Deployment is gone only when its Pods are,
and the operator needs no permission on Pods to wait for them. No step reads the `Etcd` object or talks to the API
server of the workload cluster. An object that the `ControlPlane` object does not control counts as gone and is not
deleted (CP-104), with `finalizer.FinalizeObject` as in the etcd layer.

### Objects with expected names that the operator does not own (CP-100 to CP-104)

The helpers of `k8s/secret` and `k8s/service` already return `k8s/object.NotOwnedError`. `k8s/deployment` is new and
does the same. The reconciler turns the error into a `RequeueError` with a delay of five seconds, sets the condition
`NameConflict`, and records the event as the `Etcd` reconciler does, including its memory of the conflict that the
last event was recorded for. Because the steps run in order and stop at the first error, an object that is in the way
stops everything after it: a conflict on a Secret of step 2 means no Deployment is created or updated.

### Seams for tests

- **The API server client** of the status, replaced by a fake that decides what the reconciler sees and records the
  `tls.Config` of each call.
- **The clock** of the renewal.
- **The management cluster.** envtest runs no controllers of its own, so a Deployment gets no Pods and no status,
  and nothing finishes a deletion in the foreground. The tests play that part, as they play KubeVirt for the etcd
  layer: they write `status.readyReplicas` of a Deployment, and remove the finalizer `foregroundDeletion` when a test
  lets a deletion go on.
- **The `Etcd` object.** The tests of the control plane do not run the etcd controllers. They create an `Etcd`
  object, the Secret of its authority, and write its status themselves, so that the control plane is tested against
  the contract of the `Etcd` kind and nothing behind it.

## How each requirement is tested

"envtest" is a test that runs the reconciler against the API server of envtest with the seams above. "end-to-end" is
`TestControlPlane` in `test/e2e`, on the kind cluster with KubeVirt of
[ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md), with an `Etcd` object of three members and the
etcd version `3.7.5` (D12, [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner)) and
a `ControlPlane` object with two replicas and the version `v1.37.0`. Where both are named, each has a claiming test.

| Requirements | Test | Notes |
|---|---|---|
| CP-001 to CP-008 | envtest | Schema tests without a controller, which is CP-007. |
| CP-010 to CP-012 | envtest | The certificates and keys are parsed, and compared between two control planes and with the `Etcd` object. |
| CP-013, CP-014 | envtest | The certificate is verified against its authority, for each name and the address. |
| CP-015 | envtest | Verified against the authority of the test's `Etcd` object. The `Etcd` object and its Secrets are compared before and after. A real TLS handshake with client authentication accepts the certificate. |
| CP-016, CP-017 | envtest | The kubeconfig is loaded with client-go and its parts are verified. |
| CP-018 | envtest | The serial numbers of all certificates of two control planes are collected and compared. |
| CP-019 | envtest | Reads the Secrets, changes `spec.replicas`, restarts the manager, and reads them again. |
| CP-020 | envtest | Creates the `ControlPlane` object first, then the `Etcd` object without status, then makes it ready, and checks at each step which Secrets and Deployments exist. Then makes the `Etcd` object not ready and deletes it, and checks that the Deployments stay. |
| CP-021 | envtest and end-to-end | envtest checks the arguments and the mounted Secrets of the API server, and that the mounted authority has no private key. End to end, the control plane works at all only through that etcd cluster. |
| CP-022 | end-to-end | Creates a Namespace, reads its key from etcd with the client certificate of the `Etcd` object, deletes every Pod of the control plane, and reads the Namespace through the API server again. |
| CP-023 | envtest | Two `ControlPlane` objects on one `Etcd` object: the condition and its message, no Secret of CP-015 and no Deployment for the second, then deletes the first. A case with equal creation times uses the names. |
| CP-030 | envtest and end-to-end | envtest checks the image. End to end reads `/version`. |
| CP-031 | envtest and end-to-end | envtest checks that the API server is given the Secret of CP-013. End to end connects from a Pod with only the cluster authority. |
| CP-032 to CP-034 | end-to-end | Requests with `curl` and `kubectl` from a Pod of the management cluster. The certificate of another authority is made in the test. |
| CP-035 | envtest and end-to-end | envtest checks the argument. End to end reads the Service `kubernetes`. |
| CP-040 to CP-042 | end-to-end | Reads the ConfigMap, the ServiceAccount, a Pod that the test creates, and the Leases. envtest tests of the Deployments exist without a claim. |
| CP-050, CP-051, CP-055 | envtest | Reads the Service and the endpoint, then changes and removes the endpoint, and deletes the Service. |
| CP-052 | envtest | The kubeconfig is loaded with client-go, and its certificate is verified and its validity read. |
| CP-053 | end-to-end | A Pod with `kubectl` that mounts only the Secret `<name>-kubeconfig`. |
| CP-054 | envtest | Moves the clock to 186 days after the certificate was issued and waits for a new one, checks that the Deployments and the other Secrets did not change, and that the old certificate still verifies. A second case moves the clock past the expiry. That the API server accepts the old certificate follows from its validity, and is not tested against a running API server. |
| CP-060 to CP-065 | envtest | The fake client decides what the API server answers, and the test writes the status of the Deployments. The bounds are checked with the real intervals. |
| CP-066 | envtest | As ETCD-110: writes to `controlplanes/status` are denied for a while, and the status catches up afterwards. |
| CP-070, CP-071 | end-to-end | With two replicas, deletes one Pod of each component in turn while a client lists Namespaces once a second, and reads the Leases and the status. |
| CP-072 | envtest | Reads the Pod template of each Deployment. That a scheduler places the Pods on different nodes is not tested: the end-to-end cluster has one node, which shows the second half of the requirement. |
| CP-073, CP-074 | envtest | Lowers the ready replicas of a Deployment. Stops and starts the manager within the test and compares the Deployments, the Secrets, and the endpoint. |
| CP-080 | envtest | Changes `spec.replicas` up and down and reads the Deployments. That ready replicas are kept is the rolling update of the management cluster, and is seen end to end only through CP-070. |
| CP-090 to CP-092 | envtest | Holds a Deployment, the Service, and a Secret with a finalizer of the test, so that the deletion stops at known steps, and checks at each stop what is left. One case has no `Etcd` object, and one has a fake client that never answers. |
| CP-100 to CP-104 | envtest | Creates an object with an expected name before the operator does, for each Secret, the Service, and a Deployment, as the tests of ETCD-100 to ETCD-104 do. |

The preconditions under "Background" of the specification are not verified automatically. The end-to-end test
collects the logs of the Pods of the components when it fails.

## Order of work

Each step is one pull request and one issue of M3, leaves all tests passing, writes its tests first, and comes with
a change file where users can notice it. The specification stays `approved` until the last step.

1. **The kind (#439).** The types, the CRD, and the schema tests of CP-001 to CP-008. No controller. API change.
2. **The `pki` package (#440).** The functions listed above, with unit tests. No requirement. `skip-changelog`.
3. **Authorities and keys (#441).** The reconciler with steps 1 and 2 of the pass. CP-010 to CP-014 and CP-016 to
   CP-019. Permission change: `controlplanes`, their status and finalizers.
4. **Waiting for etcd (#442).** Steps 5 to 7. CP-015, CP-020, CP-023. The condition `Available` exists from here on
   with the reasons `EtcdInUse` and `WaitingForEtcd`, and is completed in step 7 below.
5. **The API server (#443).** Its Deployment, the Service, and the endpoint. CP-021, CP-030, CP-031, CP-035, CP-050,
   CP-051, CP-055 in envtest. Permission change: `deployments` of `apps`.
6. **The controller manager and the scheduler (#444).** CP-072, and the Deployments that CP-040 to CP-042 need.
7. **The kubeconfig and the status (#445).** CP-052, CP-060 to CP-066, CP-073, CP-074, CP-080.
8. **Deleting, and objects that are not owned (#446).** CP-090 to CP-092, CP-100 to CP-104.
9. **End to end (#447).** CP-053, and the end-to-end claims of CP-021, CP-022, CP-030 to CP-035, and CP-040 to
   CP-042. First exit criterion of M3.
10. **Losing a replica, end to end (#448).** CP-070, CP-071. Second exit criterion of M3.
11. **Renewal (#449).** CP-054.
12. **Done (#450).** `status: implemented`, the README, a sample, and the roadmap.

Steps 1 and 2 do not depend on each other. Step 11 depends on step 7 only. Until step 8, a `ControlPlane` object
that is deleted leaves its objects to the garbage collector, which is why the change files before it say that the
kind is not ready for use.

## What a control plane costs on the runner

Issue #438 started the three components by hand, with two replicas each, as Deployments with the names, the
Secrets, the arguments, the probes, and the security settings of this plan, on the cluster of the end-to-end job:
`hack/e2e/controlplane-probe.sh` and `hack/e2e/controlplane-probe.yaml`, run by the workflow `control-plane-probe`.
The numbers are from its run of 2026-12-19 on `ubuntu-24.04` hosted runners (4 CPUs, 16 GB), one job per row.
Memory is the working set and CPU the usage in cores, as the kubelet reports them, sampled every five seconds.

| etcd | Members | `Etcd` ready | `kubectl get namespaces` succeeds | All six replicas ready | Whole job |
|---|---|---|---|---|---|
| `3.7.5` | 1 | 47 s | 8 s | 15 s | 14 min |
| `3.7.5` | 3 | 42 s | 7 s | 15 s | 13 min |
| `3.5.1` | 1 | 41 s | 11 s | 19 s | 15 min |

The times of the control plane count from the apply of the Deployments, with the images not yet pulled. The client
is a Pod with only the administrator's kubeconfig. The whole job includes two minutes of waiting and four minutes of
sampling.

A running control plane, for three minutes from 30 seconds after all replicas were ready (etcd `3.7.5`, one member;
the other two jobs differ by less than 7 MiB per component):

| Pods | Memory, sum of the replicas | Memory, largest replica | CPU, sum of the replicas | CPU, largest replica |
|---|---|---|---|---|
| kube-apiserver (2) | 382 MiB | 195 MiB | 0.03 | 0.02 |
| kube-controller-manager (2) | 60 MiB | 45 MiB | 0.01 | 0.01 |
| kube-scheduler (2) | 38 MiB | 20 MiB | 0.00 | 0.00 |
| etcd virtual machines, one member | 646 MiB | | 0.05 | |
| etcd virtual machines, three members | 1936 MiB | 675 MiB | 0.20 | 0.09 |
| Whole node, one member | 3.7 GiB, 11.8 GiB available | | 0.37 | |
| Whole node, three members | 5.2 GiB, 10.1 GiB available | | 0.51 | |

While the replicas start, the node uses up to 2.2 cores, for less than 20 seconds. The samples are too far apart to
show the peak of a single component.

What follows from the numbers:

- **The requests of the Deployments** are, per replica, `100m` of CPU and `256Mi` of memory for the API server, `20m`
  and `64Mi` for the controller manager, and `10m` and `32Mi` for the scheduler: the largest replica of a running
  control plane, rounded up with room. The start uses more CPU for a few seconds, which the node has. There are no limits: a limit on memory would end an API server that holds a
  larger watch cache, and the plan has no requirement that needs one.
- **The etcd version.** Kubernetes `v1.37.0` is released with etcd `3.7.0` (`build/dependencies.yaml`, and
  `DefaultEtcdVersion` of kubeadm), and the oldest etcd that its kubeadm accepts is `3.5.24`
  (`MinExternalEtcdVersion`). The etcd layer, with etcdadm `0.1.5`, installs `3.7.5`: the member answers `/version`
  with `"etcdserver":"3.7.5"`, with one member and with three. The default of `spec.version`, `3.5.1`, is older than
  what Kubernetes supports. The API server still starts on it and passes the checks above, but it logs about 300
  times in three minutes that it cannot serve a read that must be consistent (`Too large resource version`), which it
  does not on `3.7.5`. The end-to-end test sets `3.7.5`, and the default of `spec.version` stays as it is: changing
  it is a change of the etcd layer, which D1 leaves alone.
- **The end-to-end job stays under its 60 minutes.** It takes 23 to 25 minutes today, and the cluster, the operator,
  and the boot image are already there for the new test. Its `Etcd` object is ready in less than a minute, and
  settled after the 90 seconds that the tests of etcd wait. Its control plane is ready in less than half a minute.
  With the replacement of all Pods for CP-022, the losses of CP-070 and CP-071, and the deletion, the test is
  estimated at 10 minutes, so the job takes about 35 minutes.
- **The test uses three etcd members (D12).** Three members cost 1.3 GiB more memory than one and no time, and leave
  more than 10 GiB of the runner free. The tests of etcd clusters have finished and deleted their clusters before the
  test of the control plane starts, so the two do not add up.
- **The controller manager restarts twice when the Deployments start together.** It exits while the API server does
  not answer yet (`unable to load configmap based request-header-client-ca-file`), and the restarts of its Pods are
  what it takes until all replicas are ready. The scheduler waits without exiting. Nothing in the specification
  depends on it, and the operator creates the three Deployments in the same pass, as planned.

## Risks

- **Only a part was run.** Issue #438 ran the components with the arguments of this plan, and without the keys
  that decision 27 withholds, and checked what `kubectl get namespaces`, the ServiceAccount `default`, the ConfigMap
  `kube-root-ca.crt`, the Service `kubernetes`, and the Leases show. The other requirements are known from the
  documentation of Kubernetes until their tests run.
- **The etcd version.** `Etcd` objects default to `3.5.1`, which Kubernetes `v1.37.0` does not support. A user who
  keeps the default gets a control plane that starts, with the degraded reads that issue #438 saw. The specification
  has no requirement on the etcd version, so this is a known limitation until the etcd layer changes its default.
- **The losses of CP-070.** The bound of 30 seconds assumes that the management cluster takes a deleted Pod out of
  the Service quickly and that clients reconnect. If the end-to-end test of #448 shows longer gaps, the requirement
  is reported, not loosened in passing.
- **The status 403 of CP-032.** It relies on requests without credentials being treated as `system:anonymous`, which
  is the default of the tested version. A version that changes the default answers 401.
- **Components that do not run as root.** Issue #438 ran all three as the user 65534, with mounted Secrets and a
  read-only root file system. The API server needs the one capability of [the components](#the-components).
- **CEL on the name and the CIDR.** The rules use `self.metadata.name` at the root and the CIDR library. Both exist
  in the Kubernetes version of envtest. The schema tests of step 1 show it first.
