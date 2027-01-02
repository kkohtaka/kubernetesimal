# 0025. What stays the same when a cluster moves, and the external endpoint of the API server

- Status: accepted
- Date: 2027-01-02

## Context

In this record, the **management cluster** is the cluster the operator runs in, and the **workload cluster** is the
cluster it creates, as in [ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md). A **machine** is a
node that the operator did not create, such as a physical machine, which joins from outside the management cluster.
A **move** is the step of M8 that takes a cluster from a management cluster into itself, and the way back.

### The two stages

The final goal ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)) has two stages. In stage 1 (M7) a
management cluster runs etcd and the control plane, and machines join as workers and run KubeVirt. In stage 2 (M8) the
operator and its resources move into the workload cluster, which then runs its own etcd and control plane, and the
management cluster is removed. The way back, from stage 2 to stage 1, stays supported.

### What was planned, and how the owner split it

ADR 0006 left the second form of the control plane and the move "to the record that the roadmap plans for the start of
M7, with a working stage 1 to learn from". [ADR 0007](0007-cluster-api-conformance.md) said the same of moving a
running control plane into the cluster it serves, and back. The roadmap lists it as an open decision needed by the
start of M7.

**The owner split that decision on 2027-01-02, as D1 of the breakdown of M7
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)).** Only what has to stay the same across a move is
decided now, in this record. How the control plane moves is decided in a record before M8. The reason is in the cost
of the two other ways: deciding everything now would decide it without a working stage 1, and start M7 later;
deciding everything before M8 would risk an endpoint that has to change then, and every machine would have to join
again, because every kubelet remembers the endpoint it joined through.

That is why the endpoint is the first work of M7 and the part of M8 that M7 has to fix at its start.

### What exists today

Read from the specifications and the code of `main` on 2027-01-02:

- The endpoint of a control plane is `<name>-apiserver.<namespace>.svc` on port 6443, the name of a Service of the type
  `ClusterIP` in the management cluster (CP-050, CP-051), and it does not change while the object exists (CP-055). The
  operator writes it into `spec.controlPlaneEndpoint`, into the administrator's kubeconfig (CP-052), into the objects
  that a node needs to join, and into the agents of the tunnel, which connect to the endpoint host on port 8132
  (CP-171, CP-173).
- The serving certificate of the API server names a fixed list: the names of that Service, the names of the Service
  `kubernetes`, and its cluster address (CP-013). Its contents never change (CP-019).
- The API server starts with `--advertise-address=$(POD_IP)`, so the Service `kubernetes` of the workload cluster
  points at Pods of the management cluster.
- The operator reaches a control plane through `spec.controlPlaneEndpoint` and the administrator's kubeconfig: the
  check of `/readyz` that sets `Available` (`controllers/controlplane/status.go`), and the writes of the control plane,
  the `Cluster`, and the worker node controllers into the workload cluster.
- The specification of control planes assumes that every node resolves the names of Services of the management
  cluster and reaches its Pods, and that Pods of the management cluster reach the kubelet port of every node. The
  virtual machines of node pools meet both, because they are on the Pod network of the management cluster. A machine
  does not.
- Every key that signs is in a Secret of the management cluster, and none is written into the workload cluster or a
  virtual machine (CP-132). Ownership is an owner reference with `controller: true`, and the status of a resource holds
  only what a controller can rebuild (ADR 0007, [ADR 0016](0016-the-cluster-kind-and-what-it-owns.md),
  [ADR 0024](0024-independent-of-cluster-api.md)).

### What the experiment measured

The experiment [#909](https://github.com/kkohtaka/kubernetesimal/issues/909) ran on 2027-01-02 on the local dev
machine, on `main` at `f2a0a796`. The management cluster was the kind cluster of the end-to-end tests, with MetalLB in
layer 2 mode, and the machine was a QEMU guest of the published node image on the container network of kind, with no
route to the Pod network of the management cluster and a name server of its own. The operator was changed by
environment variables on a throwaway branch, and what it did not do was done by hand. Every number is one sample
unless a count is given. The [result](https://github.com/kkohtaka/kubernetesimal/issues/909#issuecomment-8295046324)
has every step.

| What | Result |
|---|---|
| `main` as it is | `kubeadm join` stops at once: the name of the endpoint does not resolve on the machine, and its cluster address is not reached. After that, Cilium does not reach the Service `kubernetes`, whose destinations are Pod addresses of the management cluster |
| `LoadBalancer`, the endpoint an IP address, the certificate names it, `--advertise-address` set to it | The node is `Ready` 20 s after `kubeadm join` |
| The same, with `--endpoint-reconciler-type=none` and an EndpointSlice of the Service `kubernetes` written by hand | The node stays `Ready` |
| `NodePort`, `--advertise-address` set to the address of the node | Cilium and CoreDNS fail: the Service `kubernetes` points at port 6443 of the node, which in kind is the API server of the management cluster |
| `NodePort`, with the EndpointSlice | The node is `Ready` 21 s after the EndpointSlice is written. The agents of the tunnel need the node port of 8132 as a second value |
| `LoadBalancer` from creation, the endpoint a DNS name, the certificate names only that name, the EndpointSlice with the address of the load balancer | The node is `Ready` 35 s after `kubeadm join`, and the `Cluster` `Ready` with the machine as its only node. A virtual machine of a node pool added afterwards joins through the same name |
| The operator's own connections with a DNS name that the management cluster does not resolve | `Available` never becomes `True`: `no such host` |
| Requests through the Service `kubernetes` during a roll of the API server, with the advertised address | **36 of 401 and 58 of 405 failed** (connection refused), because both replicas advertise the same address and a replica that stops removes it |
| The same, with the EndpointSlice | 0 of 331 and 0 of 330 failed (`LoadBalancer`), 0 of 319 (`NodePort`). Requests at the endpoint itself: none failed in any variant |
| `logs`, `exec`, `port-forward`, a webhook, and an aggregated API server on a machine that accepts no connection from the management cluster | All work through the tunnel. The precondition that Pods of the management cluster reach the kubelet port was not needed |
| An endpoint added to a running cluster | Worked only after two steps by hand: a new serving certificate, because the old one stays, and a restart of the konnectivity servers, which read their certificate once. The virtual machines of the pool kept the internal name and stayed `Ready` |
| One external endpoint changed to another | Every machine that had joined through the first became `NotReady`, and followed only after a change on the machine or a new join |
| A machine and a virtual machine of a pool in one cluster | Pods on the two did not reach each other in either direction, the cluster DNS did not answer Pods on the machine, and 1 of 8 first calls of a webhook failed. One route on the machine to the Pod network of the management cluster fixed it |
| The largest packet between Pods | 1450 bytes between two machines, 1430 bytes between a machine and a virtual machine of a pool, with a silent loss between the two |

Not tried: another implementation of load balancers, one that reports only a host name, an external port other than
6443 on a load balancer, a management cluster of more than one node, the operator doing any of the steps that were done
by hand, IPv6, a restore, and a change of the Kubernetes version with an external endpoint.

### What the owner decided on 2027-01-02

In [#907](https://github.com/kkohtaka/kubernetesimal/issues/907) and its
[comment](https://github.com/kkohtaka/kubernetesimal/issues/907#issuecomment-8295519406), after the result of #909:

- **D1:** only what has to stay the same across a move is decided now; how the control plane moves is decided before
  M8.
- **D2:** the user gives the external endpoint when the object is created, and it cannot be changed later. Without the
  field nothing changes. The operator exposes the Service, adds the name to the serving certificate, and writes the
  endpoint into the objects for joining and the add-ons; the virtual machines of node pools use the same endpoint.
- **The API server is exposed with a Service of the type `LoadBalancer` only, to begin with.** `NodePort` is an option
  that was not taken for now.
- **D7:** when machines and the virtual machines of node pools join one control plane, it stays a precondition that
  every node reaches every other node in both directions. The operator neither forbids such a cluster nor reports one
  that breaks the precondition. The user documentation names the symptoms
  ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929)).

This record writes these down with the options that were not taken, and proposes the details that #909 left open.

## Options

### 1. How much is decided now

- **(a) Everything now:** the form of the control plane in stage 2, the move, and the endpoint. Decided without a
  working stage 1 to learn from, and M7 starts later.
- **(b) Only what has to stay the same across a move.** The rest waits for a record before M8.
- **(c) Everything before M8.** If the endpoint then has to change, every machine joins again.

### 2. How a machine reaches the API server

- **(a) An external endpoint that the user gives when the object is created, and that cannot change.** The user owns
  the name or the address, so it names no management cluster.
- **(b) The endpoint of today, with names and routes into the Pod network on each machine.** No change of the API. It
  works only where the Pod network of the management cluster is routable from the machines, it puts the name of a
  Service of the management cluster into every kubelet, so the endpoint changes with a move, and it breaks the fourth
  point of option 1 (b).
- **(c) Two endpoints, one inside and one outside.** `cluster-info`, the kubeconfig of kube-proxy, and the agents of
  the tunnel each hold one value, so every one of them would exist twice, with two sets of configuration and tests.
- **(d) An endpoint that can be added or changed later.** See option 7.

### 3. How the Service is exposed

- **(a) `LoadBalancer`.** The ports stay 6443 and 8132 on one address, so the endpoint stays one value and the port of
  the tunnel is not configured anywhere. It needs an implementation of load balancers on the management cluster, and
  the user has to know the address when the object is created.
- **(b) `NodePort`.** No implementation of load balancers is needed. But the endpoint names one node of the management
  cluster, and what happens when that node goes away was not tried. The tunnel needs a second external port, which the
  API has to carry and the agents have to be told. With the advertised address, the Service `kubernetes` pointed at
  the API server of the management cluster.
- **(c) Both.** Two paths to specify and test, for an owner who has not asked for the second.

### 4. Where the Service `kubernetes` of the workload cluster points

Every Pod with a client of the API, Cilium and CoreDNS among them, reaches the API server through this Service.

- **(a) `--advertise-address` set to the address of the external endpoint,** with the reconciler of the API server as
  it is. 36 of 401 and 58 of 405 requests through the Service failed during a roll, because every replica advertises
  the same address and the one that stops removes it. It always publishes the port that the API server listens on. It
  needs an IP address, also when the endpoint is a DNS name.
- **(b) `--endpoint-reconciler-type=none`, and the operator writes one EndpointSlice** with the address and the port of
  the external endpoint. None of 980 requests failed in three rolls. The operator has to find the address: it is the
  endpoint when the endpoint is an IP address, and the address in the status of the Service of the type
  `LoadBalancer` when it is a DNS name.
- **(c) Cilium is told the endpoint directly.** Not tried. It fixes Cilium only: every other client in a Pod still uses
  the Service.

### 5. Which names the serving certificate gets

- **(a) The host of the endpoint, exactly as the user gave it,** added to the names of CP-013. With a DNS name, the
  address behind it was not needed (the last variant of #909).
- **(b) Also the address of the load balancer behind a DNS name.** A client that dials the address works, but the
  certificate, which is valid for ten years and never changes (CP-019), then names an address that a move may change.

### 6. How the operator itself reaches the control plane

- **(a) By the internal name, the Service `<name>-apiserver` of the management cluster,** whatever the external
  endpoint is. The certificate names it already (CP-013).
- **(b) By the external endpoint,** as it does today by `spec.controlPlaneEndpoint`. Then "the management cluster
  resolves and reaches the external endpoint" becomes a precondition, and `Available` depends on the DNS of the
  management cluster: with a name it did not resolve, the control plane never became `Available` in #909.

### 7. An endpoint for a cluster that was created without one

- **(a) Offered.** #909 shows that it is possible, and what it takes. The operator changes the type of the Service,
  writes the new endpoint, and rolls the API server for its new arguments. It issues a new serving certificate, which
  CP-019 forbids today, and restarts the konnectivity servers, which read their certificate once and otherwise keep
  serving the old one to agents that now verify the new name. It writes `cluster-info`, the kubeconfigs of kube-proxy
  and of the agents, and the administrator's kubeconfig again, and replaces the Pods that use them. The nodes that
  exist keep the internal name, and keep working. Each of these is a requirement, a test, and a path of the operator
  that a user takes once per cluster.
- **(b) Not offered.** A cluster that should be reached from outside is created with the endpoint.
- Changing one external endpoint to another is not an option either way: every machine that joined through the first
  stops until it is changed or joins again.

### 8. Machines and node pools in one cluster

- **(a) Allowed, and that every node reaches every other node is a precondition that the operator does not check.**
- **(b) Forbidden.** Nodes join a control plane independently, so no schema can forbid it.
- **(c) Reported.** The operator would have to probe the network between nodes, which nothing in it does today.
- **(d) Made to work everywhere:** a second network for the virtual machines of a pool, and a new API.

## Decision

### Decided by the owner

1. **Option 1 (b). Four things stay the same across a move, in both directions,** and every decision of M7 keeps them:
   1. **The endpoint of a cluster is the same before and after a move, and depends on neither the DNS nor the Pod
      addresses of a management cluster.** The user owns the name or the address; a management cluster only announces
      it.
   2. **The status of a new kind holds only what can be rebuilt, ownership is the owner reference alone, and keys are
      Secrets next to the objects that use them.** These are the conventions of ADR 0007 and ADR 0016, now a rule for
      the kinds of M7 too.
   3. **No key that signs is on a machine.** CP-132 says so of the workload cluster and of virtual machines; a machine
      is no different. A machine gets what a node of a node pool gets: a bootstrap token and the certificates of its
      kubelet.
   4. **A machine is not assumed to reach the Pod network, the Services, or the DNS of the management cluster.** From
      the API server everything reaches it through the tunnel.

   **Left to the record before M8:** the form of the control plane in stage 2, the pause during a move, where the keys
   live ([#724](https://github.com/kkohtaka/kubernetesimal/issues/724)), the start after a power loss, and who moves
   the name or the address.
2. **Option 2 (a).** The user gives the external endpoint of a control plane when the object is created, and it cannot
   be changed later. Without the field nothing changes. The operator exposes the Service, adds the endpoint to the
   serving certificate, and writes the endpoint into the objects for joining and the add-ons. The virtual machines of
   node pools use the same endpoint.
3. **Option 3 (a): `LoadBalancer` only, to begin with.** `NodePort` is not built in M7. It stays possible later, at the
   cost of option 3 (b): a second external port in the API for the tunnel, and an endpoint that names one node.
4. **Option 8 (a).** A mixed cluster keeps the precondition that every node reaches every other node in both
   directions. The operator neither forbids nor reports a cluster that breaks it. The user documentation (#929) names
   what #909 saw when it is broken: nodes and add-ons that look healthy, Pods on the two kinds that do not reach each
   other, a cluster DNS that does not answer on one kind, and webhooks that fail now and then, because the tunnel may
   send a call through any agent (CP-175). It also names the fix that #909 found (a route on each machine to the
   addresses of the virtual machines) and the two packet sizes.

### Proposed, for the owner to accept by merging this record

5. **Option 4 (b): the operator writes where the Service `kubernetes` points.** When a control plane has an external
   endpoint, the API server runs with `--endpoint-reconciler-type=none`, and the operator writes one EndpointSlice of
   the Service `kubernetes` with the address and the port of the endpoint.
   - **Reason:** the advertised address is not sound with more than one replica behind one address, and the Service
     `kubernetes` is what every client in a Pod uses.
   - **Measured:** 36 of 401 and 58 of 405 requests failed with the advertised address during a roll, none of 980 with
     the EndpointSlice. One EndpointSlice with the label `kubernetes.io/service-name: kubernetes` was enough, and
     nothing removed or changed it in three rolls.
   - **Cost:** the operator owns one more object in the workload cluster and has to find an IP address behind a DNS
     name, which it reads from the status of its Service. An implementation of load balancers that reports only a
     host name is then not supported; that was not tried.
   - **Stage 2 and the way back:** the cluster address of the Service `kubernetes` does not change; only its
     destination does, and the operator writes that from wherever it runs, without touching a node. This is what lets
     a move point the Service somewhere else if the form of stage 2 needs it. The start after a power loss has to
     make sure that the destination is reachable before the Pods that depend on it, such as an implementation of
     load balancers that runs in the cluster itself; that is left to the record before M8.
6. **Option 5 (a): the serving certificate gets only the endpoint as the user gave it,** as one more name next to those
   of CP-013.
   - **Reason:** the certificate then never has to change for an address that moves behind a name.
   - **Measured:** with a DNS name and nothing else added, a machine and a virtual machine of a pool joined, and the
     `Cluster` became `Ready`.
   - **Cost:** a client that dials the address behind a DNS name fails to verify the certificate. A user who wants the
     address gives the address as the endpoint.
   - **Stage 2 and the way back:** the endpoint is the same after a move, so the certificate is too.
7. **Option 6 (a): the operator keeps reaching a control plane by the internal name,** for the check that sets
   `Available` and for every write into the workload cluster, whatever the external endpoint is.
   - **Reason:** `Available` must not depend on whether the management cluster resolves and reaches the external
     name, which is the user's network and not the operator's.
   - **Measured:** with a DNS name that the management cluster did not resolve, the control plane never became
     `Available`, although the machine was `Ready`.
   - **Cost:** the operator's path and a user's path differ, so a fault on the path from outside, such as a load
     balancer that does not answer, does not show in `Available`. The operator has to build its clients from the
     internal name instead of `spec.controlPlaneEndpoint` and the administrator's kubeconfig, which it uses today.
   - **Stage 2 and the way back:** nothing on a node depends on it. Where the operator runs, it reaches the control
     plane by what that cluster offers; which name that is in stage 2 follows from the form of the control plane
     there, which the record before M8 decides, and the certificate already names both the Service `<name>-apiserver`
     and the Service `kubernetes`.
8. **Option 7 (b): an endpoint is not added to a cluster that was created without one.**
   - **Reason:** what it takes (option 7 (a)) is a path of its own through the serving certificate, the tunnel, and
     every object for joining, which a user takes once per cluster, and the owner decided D2 as immutable.
   - **Measured:** "no endpoint, then one" worked in #909 only with two steps by hand; "one endpoint, then another"
     stopped every machine.
   - **Cost:** a cluster created without the endpoint cannot get machines, and cannot go to stage 2, without being
     created again.
   - **Stage 2 and the way back:** a cluster that is to host itself is created with the endpoint, as it is created
     without node pools on the management cluster. Offering the addition later is a compatible change: it loosens a
     rule from "never changes" to "can be set once when empty".
9. **The field the user writes is a new optional field, and `spec.controlPlaneEndpoint` stays the operator's.** When
   the new field is set, the operator writes its value into `spec.controlPlaneEndpoint`, which then holds the external
   endpoint and keeps the meaning of Cluster API: the endpoint that clients use, written by the provider. Its name is
   for the specification (#916).
   - **Reason:** CP-055 has the operator write `spec.controlPlaneEndpoint` again with forced ownership, and the
     `Cluster` controller never writes that field of its child (ADR 0016, CLUSTER-041). A user who wrote it directly
     would conflict with the operator, and the convention that ADR 0024 keeps would break.
   - **Cost:** one more field, on `ControlPlane` and on `Cluster`, which holds the same value as
     `spec.controlPlaneEndpoint` once the operator has written it.
   - **Stage 2 and the way back:** the field is part of the spec, so a move carries it over.

This item is not in the list that the owner was asked about; it answers the question of #907 of which field the user
writes, and the owner can overrule it in this record or in #916.

The reasons for the whole, in the order of their weight:

1. **The endpoint is the one thing that every kubelet remembers.** Everything else of a move can be decided later,
   because it changes only what the operator writes from wherever it runs.
2. **Every proposal keeps the nodes out of the move.** The endpoint, the certificate, and the cluster address of the
   Service `kubernetes` stay; what may change with a move (the destination of the Service `kubernetes`, the operator's
   own path to the control plane) is written by the operator and read by no node.
3. **They follow the measurements.** Each choice is the variant of #909 that worked without a step by hand other than
   what the operator will do, and each option not taken is one that failed or needed such a step.

## Consequences

### For the specification of control planes (#916)

- CP-050, CP-051, CP-055, and CP-013 get the external endpoint: the type `LoadBalancer`, the endpoint in
  `spec.controlPlaneEndpoint`, and its host in the certificate. CP-019 stays as it is, because the endpoint never
  changes. Without the field every requirement stays as it is.
- It says how a user gets the address of the load balancer when the endpoint is an IP address: a reserved address, and
  a way to ask the implementation of load balancers for it. It says what the operator does when the status of the
  Service has no IP address.
- It decides what the administrator's kubeconfig names. With the external endpoint it is usable from outside, and
  CP-053, a client in a Pod of the management cluster, then holds only where the management cluster reaches the
  endpoint.
- The preconditions are revised: a machine does not resolve or reach anything of the management cluster, the
  precondition that Pods of the management cluster reach the kubelet port is not needed (#909, step 3), the
  implementation of load balancers becomes one, and with a DNS name the virtual machines of node pools have to
  resolve it with their own resolver.
- UPG-022 looks at a client at the endpoint. #909 found the failures in the clients of the Service `kubernetes`, which
  no requirement looks at today.
- A restore keeps the endpoint of a cluster; #909 did not try it.

### For the implementation (#920) and the tests

- The operator builds its own clients of a control plane from the internal name, the API server gets
  `--endpoint-reconciler-type=none` when there is an endpoint, and the operator writes the EndpointSlice of the Service
  `kubernetes`. None of this was done by the operator in #909; it was done by hand.
- The field is an addition to `ControlPlane` and `Cluster`, in both versions, after the types of `v1beta1` (D4 of #907).
- The end-to-end test of M7 needs an implementation of load balancers in kind (#925).

### For the way back and for M8

- The endpoint belongs to the user and names no management cluster, so it can point at the control plane wherever it
  runs, in both directions. Who moves the name or the address, and when, is left to the record before M8. An endpoint
  that is an IP address ties a move to moving that address; a DNS name ties it to changing the name.
- In stage 2 the Service of the type `LoadBalancer` is a Service of the cluster itself, so that cluster needs an
  implementation of load balancers, which has to start after a power loss before what depends on the endpoint.
- ADR 0006 and ADR 0007 are not edited and not superseded. They planned the whole decision for the start of M7; this
  record makes the part that M7 needs. The open decision of the roadmap changes with
  [#908](https://github.com/kkohtaka/kubernetesimal/issues/908).

### What becomes harder

- A cluster that is reached from outside needs an implementation of load balancers on the management cluster, and the
  user has to know the name or reserve the address before creating it.
- A cluster created without the endpoint stays without one.
- Two paths lead to the API server, the operator's and the nodes', and `Available` says nothing about the second.
- A mixed cluster that breaks the precondition fails now and then everywhere, and nothing in the operator shows it.
