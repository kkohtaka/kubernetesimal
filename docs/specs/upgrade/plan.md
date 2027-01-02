# Plan for the specification of upgrades

This plan belongs to the [specification of upgrades](spec.md). It is step A2 of the breakdown of M6
([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)), part of M6a, and its issue is
[#726](https://github.com/kkohtaka/kubernetesimal/issues/726).

It has three parts. The first, up to "Risks", is about upgrades of the operator. The second,
[Upgrades of the Kubernetes version](#upgrades-of-the-kubernetes-version-739), was added for
[#739](https://github.com/kkohtaka/kubernetesimal/issues/739) and is about UPG-060 to UPG-069. The third,
[A cluster with machines that the operator does not create](#a-cluster-with-machines-that-the-operator-does-not-create-919),
was added for [#919](https://github.com/kkohtaka/kubernetesimal/issues/919) and is about UPG-070 to UPG-074 and the
revised UPG-060 and UPG-062.

The specification changes no code by itself. Its requirements are met by four later steps: the fixes of
[#730](https://github.com/kkohtaka/kubernetesimal/issues/730), the test with the stored objects of the previous
release ([#729](https://github.com/kkohtaka/kubernetesimal/issues/729)), the replacement of the add-ons
([#727](https://github.com/kkohtaka/kubernetesimal/issues/727),
[#690](https://github.com/kkohtaka/kubernetesimal/issues/690)), and the end-to-end test
([#731](https://github.com/kkohtaka/kubernetesimal/issues/731)).

## Decisions

### Decided by the owner

Recorded in [ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md), from the breakdown of M6.

1. **D2.** Upgrades of the operator are guaranteed from the release that closes M5
   ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)) to the next minor release only, one at a time. No
   release is skipped, and no end-to-end test starts from `v0.1.0`. The Terms of the specification turn this into
   "supported upgrade".
2. **D3.** An upgrade never creates a virtual machine again (UPG-010 to UPG-016). The Pods of the control plane may
   roll (UPG-020 to UPG-026). The add-ons may be replaced one node at a time, also when only their configuration
   changed (UPG-031 to UPG-033).

The owner answered four questions of the draft on 2026-12-29. Each answer is the option that the draft recommended.

3. **UPG-022 is promised for one replica and for more.** `spec.replicas` of a control plane is one by default, and a
   Deployment adds a Pod before it removes one, so the same mechanism serves both. Connections that are open are cut
   and the clients connect again. Not taken: a promise for two replicas and more only, with up to 30 seconds of failed
   requests for one replica. One replica was not measured by #718: the test of #730 has to show it.
4. **Nothing detects a skipped release or a move back to an older release.** The documentation and the release notes
   say that upgrades go one minor release at a time. Not taken: an operator that records the release that last acted
   and refuses to act after a skipped or an older release, which would need requirements, a permission, and a rule for
   builds that are not releases.
5. **A supported upgrade starts from the latest patch release of a minor release** and goes to any release of the
   next minor release, or to a later patch release of the same minor release. A user on an older patch release moves
   to the latest one first. Not taken: from any patch release, which promises pairs that no test runs.
6. **During a change of a cluster, "no machine is created again" is promised, and nothing more** (UPG-010, UPG-045).
   That the API server keeps answering and that the cluster has settled within ten minutes (UPG-022, UPG-026) is
   promised for a cluster that was settled when the upgrade began, and the user documentation says to wait for that.
   Not taken: everything in every state, which needs an end-to-end test for each kind of change in progress.

### Decided by the coordinator of the work on 2026-12-29

7. **Certificates that an upgrade makes due are replaced on all members at once, as today (finding 6 of #730).** The
   etcd specification already requires that a replacement restarts no etcd (ETCD-194) and fails no request
   (ETCD-195), and it replaces the certificates of a member within one minute after they are due (ETCD-193), which
   has no order between members. In run 2 of #718 the three members got new certificates within two seconds, and no
   request failed. Replacing them one member at a time would limit the damage of a faulty replacement to one member,
   and would cost a revision of ETCD-193 and an implementation. UPG-043 states what holds, and the record of UPG-050
   and the release notes name a release that changes a validity. This is not the owner's decision; the owner can
   overrule it.

### Decided while drafting, for the owner to look at

8. **No operator acts for up to a minute, and the Lease is not released (finding 5 of #730, UPG-041).** The old Pod
   does not release the Lease of the leader election when it stops, so the new Pod waits until it expires: 16 to 21
   seconds in #718, with the lease time of 15 seconds that controller-runtime has by default. Nothing was measured to
   break in that time, and a cluster keeps working without an operator (UPG-040). Releasing the Lease on shutdown
   (`LeaderElectionReleaseOnCancel`) would shorten the gap to a few seconds, and needs the operator to exit right
   after its manager stops, or two operators could act. The gain is not worth that risk. UPG-041 allows 60 seconds, so
   that a slow renewal does not fail the test.
9. **The general rule for templates: a new build finds the set that exists (finding 2 of #730, UPG-012).** Both
   Deployment controllers find the set of a template by comparing templates. The rule is on the result, not on the
   comparison: for the objects that the previous release stored, no new set. How a release may change a template is
   in the Design below.
10. **What a release changes in a template reaches machines with the next replacement that the user starts
    (UPG-016).** This follows from D3, and ADR 0019 names it as a consequence. The operator therefore has to work
    with machines of the shape of the previous release until they are replaced.
11. **The hash of the worker side is not pinned (finding 3 of #730, UPG-013).** The name of a set and the hash in
    its labels are not stable across releases, and nothing may depend on them: the set of a template is found by
    comparing templates. A changed hash alone replaces nothing, as #718 showed in a scratch copy. Pinning it as the
    etcd side does (`hashshape`) would add a copy of the template types that has to be kept for every new field, for
    a name that no requirement needs. The etcd side keeps `hashshape` for now: removing it is safe by the same
    argument, and is left to a later cleanup, because it is not needed for M6a.
12. **The times: ten minutes to settle (UPG-026, UPG-033, UPG-034).** In #718 the last old Pod of the API server
    stopped 64 to 109 seconds after the manifests were applied. Ten minutes leaves room for three Deployments and for
    the add-ons of a few nodes, and is short enough for a test. Since the revision of #728 the time of UPG-033 is 15
    minutes, and UPG-026 follows it where add-ons are replaced (decisions 21 and 23).
13. **The probe of UPG-022 asks five times a second on new connections.** In #718 one request a second missed the
    window of about a second in which requests failed, and 2.3 requests a second caught it twice. A requirement that a
    test at one request a second can pass by luck is not evidence.
14. **UPG-022 and UPG-023 are in this specification, not in that of control planes.** #730 leaves the place open
    ("#726 or #727"). The specification of control planes has an open revision
    ([#675](https://github.com/kkohtaka/kubernetesimal/issues/675)), and the behavior matters most for upgrades. The
    requirements hold for every roll of the Deployment, and the tests for them run without an upgrade.
15. **The specification covers the layers without a `Cluster` too.** S4 of #716 gives the four public kinds the
    promise of compatibility, and #718 upgraded `Etcd`, `ControlPlane`, and `NodePool` objects without a `Cluster` in
    runs 1 to 3. The end-to-end test uses a `Cluster`; the test with stored objects covers the layers alone.
16. **The record of UPG-050 is a file that a test checks.** What a release does to an existing cluster is otherwise
    found by reading code. The file is read as a diff by the owner, as `docs/api-breaking-changes.md` is for the API,
    and the test keeps it true in both directions. That the release notes repeat it for users cannot be tested, and
    the specification says so instead of numbering it as a requirement.
17. **Objects that are left behind (UPG-034).** A Secret and a PersistentVolumeClaim are never deleted because a
    release no longer writes them: a key or data that is deleted cannot be brought back. The record names them, and
    the release notes say that they can be deleted by hand.
18. **The requirements on the add-ons here are about the upgrade as a whole.** How the operator makes the Pods of an
    add-on pick up a new configuration is a requirement of the specification of control planes, which #727 adds next
    to CP-190. UPG-031 to UPG-033 say what an upgrade may do and what the cluster looks like afterwards, and the
    end-to-end test claims them.
19. **One line of the installation specification changes.** Its "Out of scope" said that upgrading is not covered; it
    now points here, as #726 asks. No requirement of it changes.
20. **A new watch may be refused with `410 Expired` by a Pod whose cache begins later (#811, UPG-023).** UPG-023 said
    that a new watch from the version that the old one last saw succeeds, and a run of the end-to-end test showed that
    it does not always: "too old resource version: 1835 (1836)". `kube-apiserver` refuses a watch from a version older
    than the one at which it filled its watch cache, and does not pass it on to etcd. The version in the bookmarks of
    a Pod that is stopping stays where it was when the Pod left the Service, because `kube-apiserver` asks etcd for
    progress only while a list waits for its cache, and etcd sends progress by itself every ten minutes. A Pod that
    starts after that refuses the version. The requirement now allows exactly this refusal, which every client has to
    tolerate and which client-go answers by listing again, and still fails any other refusal or a watch that starts
    somewhere else. Not taken: `--watch-cache=false` on `kube-apiserver`, which would meet the old wording but sends
    every list and watch of every cluster to etcd; and `watch-progress-notify-interval` on etcd, which makes the
    refusal rarer but cannot rule it out, since the last bookmark of the old Pod can come before the new Pod starts.
    The owner chose this option on 2026-12-30, on #811.

### Decided by the owner for the revision of #728

The experiment of [#728](https://github.com/kkohtaka/kubernetesimal/issues/728) upgraded the Cilium that the operator
installed by one minor version and back, by replacing the operator. The owner decided three things on its result on
2026-12-30. The [plan of control planes](../controlplane/plan.md#decisions) records them with the numbers and the
options that were not taken (decisions 157 to 159 there); what they change here is:

21. **The time of UPG-033 is 15 minutes for up to ten nodes, instead of ten.** The operator does not pull the image
    of an add-on before the rollout. Seen for two nodes: both Cilium agents were ready 105 and 117 seconds after the
    write of the operator when the nodes pulled the image, and 35 to 57 seconds after it when they had it; the
    operator wrote 30 to 32 seconds after the manifests were applied. Inferred for ten nodes, not measured: 9 to 11
    minutes with a pull, 3 to 5 without.
22. **The notes of a release carry two things that the operator does not do.** The operator does not run the
    pre-flight check of Cilium, so the notes of a release that moves the minor version of Cilium tell users who
    created CiliumNetworkPolicies to validate them before they upgrade the operator. And the notes of a release that
    replaces the agents say that a NetworkPolicy which is created or changed during the upgrade is enforced late on
    the node whose agent is being replaced, while the NetworkPolicies that exist stay enforced (CP-206).

### Decided while drafting the revision of #728

Each of these is a choice that the owner may overrule. None of them is part of the decisions above.

23. **UPG-026 follows UPG-033 where add-ons are replaced.** An upgrade has settled only when every object has the
    conditions that it had before, and `AddonsReady` of a `ControlPlane` object, and with it `Ready` of its
    `Cluster` object, is `False` while a node has no ready Pod of an add-on. In the experiment `AddonsReady` left
    `True` during every rollout. An upgrade that replaces an add-on on ten nodes can therefore not have settled
    before the add-on is replaced, and ten minutes in UPG-026 would contradict the 15 of UPG-033. UPG-026 keeps its
    ten minutes for an upgrade that replaces no add-on, and takes the time of UPG-033 otherwise. Decision 6 says
    "within ten minutes" of UPG-026 and is read with this. UPG-034 keeps its ten minutes: the operator deletes
    retired objects with its first write, and waits for no rollout. Not taken: 15 minutes for every upgrade, which
    loosens what the owner did not decide; and taking `AddonsReady` out of "settled", which changes a term that
    other requirements use.
24. **What the record of UPG-050 and the notes name for a release that replaces the Cilium agents** is a paragraph
    under UPG-050 and not a requirement, by decision 16: no test can show that the notes say it, and the test of
    UPG-050 computes four lists, none of which holds these. From the result of the experiment (its point 4): the
    agents and the Cilium operator are replaced; Cilium changes the CustomResourceDefinitions of `cilium.io` in
    place, and they stay at the newer schema when the older build is installed again (seen: the agents of 1.19.12
    ran with them); the permissions of the ServiceAccounts of Cilium change with a minor version (seen for 1.19 to
    1.20); and a NetworkPolicy that is created during the upgrade is enforced late. Which add-on is replaced is
    already one of the four lists. The paragraph sorts these by what the release changes, because the late
    enforcement comes with every replacement of the agents, the first three with a change of version, and the
    validation of decision 22 with a move of the minor version.

## What the experiment found

The findings of #718, as #730 lists them, and what this specification does with each.

| # | Finding | Requirement | Carried out by |
|---|---|---|---|
| 1 | A request fails when a Pod of the API server stops: 2 of 601 on new connections | UPG-022, UPG-023 | #730 |
| 2 | Nothing guards that a new build writes the same template | UPG-012, UPG-014, UPG-016 | #729, and the rule of the Design below |
| 3 | The hash of the worker side is not pinned | UPG-013; decision 11 | #729 has the test; no change of the code |
| 4 | The configuration of an add-on changes without a restart | UPG-031 to UPG-033 | #727, #690 |
| 5 | No operator holds the Lease for 16 to 21 s | UPG-004, UPG-040, UPG-041; decision 8 | #731 measures it; no change of the code |
| 6 | Certificates that an upgrade makes due are replaced on all members at once | UPG-043; decision 7 | #729 and #731; no change of the code |

## Design

### Stopping a Pod of the API server (UPG-022, UPG-023)

`controllers/controlplane/apiserver.go` writes the Deployment `<name>-apiserver`. Before #730 the container had no
`preStop` hook, and `kube-apiserver` got no `--shutdown-delay-duration`, so it closed its port at once when it was
asked to stop, while the Service of the management cluster still sent connections to it.

#730 changed the Pod template, chosen by measuring (below):

- `kube-apiserver` gets `--shutdown-delay-duration=10s`. It keeps accepting requests for that time after it is asked
  to stop, while the endpoint of the Pod leaves the Service. In the kind cluster of the end-to-end tests kube-proxy
  removed the endpoint 1.0 to 1.1 seconds after the Pod was deleted, because it writes its rules at most once a
  second; the rest of the 10 seconds is a margin for a management cluster whose kube-proxy is slower. A longer delay
  does not make a roll slower: the Deployment starts the next Pod as soon as the old one is being deleted.
- `terminationGracePeriodSeconds` of the Pod is 75: the delay, the 60 seconds in which `kube-apiserver` completes the
  requests that it accepted (its `--request-timeout`, which it also uses as the time to shut down), and five seconds
  to exit. `kube-apiserver` uses those 60 seconds every time, because the connections of the controllers and of the
  watches stay open until then, so a Pod that is asked to stop goes away after about 71 seconds. Before, it was
  killed after the 30 seconds of the default grace period, with requests possibly still open.
- The konnectivity server exits at once when it is asked to stop, while the API server goes on accepting requests,
  which would fail the calls of those seconds into the workload cluster. It gets a `preStop` hook that sleeps for the
  delay (the sleep action of the kubelet: the image has no shell). It ends with the delay, before the API server stops
  accepting requests that are in flight; calls that are in flight through the tunnel then can fail, as a Known
  limitation of the specification says.
- An open watch stays on the Pod until `kube-apiserver` has shut down, about 70 seconds after the Pod is deleted, and
  then ends with the end of the stream (curl exits with 0 over HTTP/2). Before, it was cut when the Pod was killed
  (curl exited with 56). A new watch from the resource version that the watch last saw is accepted when the watch
  asked for bookmarks, as the watches of client-go do, and its last bookmark carries a version at least that of the
  list with which the Pod that answers filled its cache. Bookmarks come about once a minute, but they carry the
  version of the cache of the old Pod, which stops moving once no list reaches the Pod (decision 20). A Pod of the API
  server whose cache starts later answers with `410 Expired`, as it does a watch without bookmarks that saw no event;
  such a client lists again, as it does after a compaction of etcd. Two `kube-apiserver` 1.37.0 on one etcd 3.7.0
  showed this for #811: a watch on the first, whose lists stopped before the second started, was refused by the
  second with "too old resource version: 364 (367)"; with lists going on, or with progress from etcd every five
  seconds, it was accepted.

**Why the flag and not a `preStop` sleep.** Both close the window, as the measurements show. The flag is the way that
`kube-apiserver` documents, needs no feature of the kubelet, and lets `kube-apiserver` report the shutdown on
`/readyz` at once. A `preStop` sleep on its container would do the same with the process unaware of it.

**Measurements** (2026-12-29), in a throwaway virtual machine with the kind cluster of the end-to-end tests: an `Etcd`
object of one member and a `ControlPlane` object; a client in a Pod of the management cluster that opens a new
connection to the endpoint every 0.1 seconds and asks for the list of Namespaces with the administrator's
credentials, waiting at most five seconds; the Deployment rolled with `kubectl rollout restart` again and again, each
time until no old Pod was left. A request counts as failed unless it got the HTTP status 200.

| Build | Replicas | Rolls | Requests during the rolls | Rate | Failed |
|---|---|---|---|---|---|
| Before #730 | 1 | 10 | 4388 | 9.9/s | 56 (connection refused, and 2 answers 503) |
| Before #730 | 2 | 10 | 5323 | 9.9/s | 65 (connection refused, and 1 answer 503) |
| `preStop` sleep of 10 s, grace period 75 s | 2 | 5 | 4624 | 9.8/s | 0 |
| `preStop` sleep of 10 s, grace period 75 s | 1 | 5 | 4343 | 9.4/s | 0 |
| `--shutdown-delay-duration=10s`, grace period 75 s (#730) | 1 | 10 | 8330 | 9.6/s | 0 |
| `--shutdown-delay-duration=10s`, grace period 75 s (#730) | 2 | 10 | 9669 | 9.1/s | 0 |

Before #730 every roll failed requests, in the second after a Pod was deleted. The `preStop` variant was applied by
hand with the operator stopped; both variants had the `preStop` sleep of the konnectivity server.

This changes the Pod template, so the release that brings it rolls the API server of every control plane once, by
UPG-020, and the record of UPG-050 says so.

### The rule for templates (UPG-012 to UPG-016)

`controllers/etcd` writes the template of an `EtcdNodeDeployment`, and `controllers/nodepool` that of a
`WorkerNodeDeployment`. A template that the new build writes differently for the same public object creates a new
set and replaces every machine. The rule for a change, checked by #729:

- **A new field of a template is optional and stays absent** for an object that does not ask for it. An absent field
  compares equal to what the previous release stored. `spec.bootImage` and `spec.dataDisk` of the etcd layer were
  added this way.
- **A value that the new build would write differently is taken from the template that exists.** When a release
  changes a label, the name of a Secret, or a value that it derives, the controller keeps what the stored template of
  the Deployment object has for as long as the user does not change the public object in a way that replaces the
  machines. The new value is written together with the next such change, so the machines get it with a replacement
  that the user started (UPG-016).
- **A field that is added to the internal kinds for the bookkeeping of the operator goes into the status, or into the
  object outside the template,** as `status.provisionedVirtualMachineInstanceUID` of an `EtcdNode` did in run 1 of
  #718.
- A change that fits none of these needs a revision of this specification before it is made.

The comparison of templates itself (`equalIgnoreHash` on both sides) and `computeHash` do not change. The EtcdNode
side and the WorkerNode side are ported from the same controllers, and the rule is the same for both.

### The stored objects of the previous release (#729)

Test data under `test/envtest/upgrade/testdata/<version>/`: the CustomResourceDefinitions of the previous release,
and the objects as that release stored them for a `Cluster` with its children down to `EtcdNode` and `WorkerNode`,
for the layers without a `Cluster`, with every optional field set and with none, and the Deployments, Secrets, and
add-on objects that it wrote. The data are produced by running the previous release against envtest with a script
that #729 adds, so that they move to the next release by running it again; #729 writes down how, for
[#732](https://github.com/kkohtaka/kubernetesimal/issues/732). The script lives with the tests, not under `hack/`.

The tests load the data into envtest with the current definitions, start the current controllers, and check
UPG-002, UPG-003, UPG-012 to UPG-016, UPG-020, UPG-031, UPG-034, UPG-043, UPG-045, and UPG-050. #729 has the tests
of UPG-002, UPG-003, UPG-004, UPG-012 to UPG-015, and UPG-042; the tests of UPG-016, UPG-020, UPG-025, UPG-031,
UPG-034, UPG-043, UPG-045, and UPG-050 on the same data are
[#873](https://github.com/kkohtaka/kubernetesimal/issues/873).

The test data cannot exist before the release that closes M5. Until then #729 can be developed against data of the
head of `main`, which shows the mechanism and nothing about a release.

### The record of what an upgrade does (UPG-050)

`docs/upgrade-effects.md`, created by #873 (the plan gave it to #729 first), with one section for the build under
development: the Deployments of the control plane whose Pod template changes, the add-ons that are replaced, the
objects that are deleted and those left behind, and the certificates that become due. The test of #873 computes the
same four lists from the stored objects and what the current controllers write over them, and compares. When a
release is made, its section gets the version, and a new empty section starts; `docs/releasing.md` gets the step with
#732.

### The end-to-end test (#731)

`TestOperatorUpgrade`, as the roadmap describes it: the `install.yaml` and the image of the previous release, pinned
by version and checksum (S5 of #716); a `Cluster` from the sample of that release; a Deployment in the workload
cluster; the manifests of the build under test. It watches the VirtualMachineInstances, the internal objects, the
`Node` objects, and the Pods of the workload for the whole time, and runs the probe of UPG-022. It runs on every
pull request, in a shard of its own, as the owner decided for D5 of #716 on 2026-12-31.

A cluster of three members and two nodes does not fit a virtual machine of the end-to-end tests next to KubeVirt
(#718). The test uses one member, two replicas, and two nodes, as `TestConformance` does.

## How each requirement is tested

"Stored objects" is the test of #729 in envtest, and of #873 for the requirements that #729 left out. "Roll" is a
subtest of `TestControlPlane`, added by #730, that changes the Deployments of the API server, the controller manager,
and the scheduler without an upgrade, once with two replicas and once with one.
"Upgrade" is `TestOperatorUpgrade` of #731.

| Requirement | Test | Notes |
|---|---|---|
| UPG-001 | Upgrade | |
| UPG-002 | Stored objects | Reads and updates every stored object with the current definitions. |
| UPG-003 | Stored objects, Upgrade | Compares `spec` and `metadata.generation`. |
| UPG-004 | Upgrade | Watches the Lease: one holder at a time, and no write of the new Pod before it holds it. The second half is hard to see from outside in a cluster; a test of #729 in envtest with two managers shows it. |
| UPG-010 | Upgrade | Watches the VirtualMachineInstances for the whole time. |
| UPG-011 | Upgrade | Names, UIDs, member identifiers, boot IDs. |
| UPG-012 | Stored objects, Upgrade | The general guard: no new set, for objects with every optional field set and with none. |
| UPG-013 | Stored objects | A stored set whose name carries another hash than the current build computes. |
| UPG-014 | Stored objects, Upgrade | Scales after the upgrade; the new machine is in the old set. |
| UPG-015 | Stored objects | The fake `CommandRunner` records no command for a member that is set up or a node that has joined. |
| UPG-016 | Stored objects | A change of ETCD-060 and of the node image after the upgrade creates machines of the new shape; before it, scaling, replacement of a lost machine, and deletion work on the stored shape. |
| UPG-020 | Stored objects, Upgrade | Generations of the three Deployments against the record of UPG-050. |
| UPG-021 | Roll, Upgrade | Ready Pods of each component, watched. |
| UPG-022 | Roll, Upgrade | The probe on new connections, ten times a second, which UPG-022 asks five times. "Roll" has one replica and two. |
| UPG-023 | Roll, envtest of #730 | A watch that is open across the roll ends without an error. A Namespace is created after it ends, and a new watch from its last resource version has to deliver it, or be refused with `410 Expired` and a version of the cache later than its own, after which a list has the Namespace and a watch from the version of the list is accepted. A slow request sent to a Pod that is being deleted completes after the Pod has stopped accepting new ones. envtest reads the Pod template: the time a stopping Pod goes on accepting requests, its grace period, and the `preStop` hook of the konnectivity server. |
| UPG-024 | Roll | As the test of CP-071, with a roll instead of a loss. |
| UPG-025 | Stored objects, Upgrade | Secrets compared byte by byte; a kubeconfig and a token from before the upgrade used after it. |
| UPG-026 | Upgrade | Conditions watched; settled within ten minutes, or within 15 when the build under test replaces an add-on. |
| UPG-030 | Upgrade | UIDs and restart counts of the Pods of the Deployment of the test. |
| UPG-031 | Stored objects, Upgrade | Against the record of UPG-050. |
| UPG-032 | Upgrade | Only when the build under test replaces an add-on. An end-to-end test of #690 changes a configuration without an upgrade, so that the requirement is shown in every run. |
| UPG-033 | Upgrade, and the test of #690 | Within 15 minutes; both have two nodes. Ten nodes are not run. |
| UPG-034 | Stored objects | An object of the stored data that the current build does not write is gone, or is named as left behind. |
| UPG-040 | Upgrade | The probe and the Pods of the workload during the time without a holder of the Lease. A test that stops the operator for longer belongs to #731 if the time of the shard allows it. |
| UPG-041 | Upgrade | The time from the readiness of the new Pod to its first renewal of the Lease. |
| UPG-042 | Upgrade | `spec.replicas` of a node pool is changed while the operator is scaled to zero before the new manifests are applied. If D5 leaves no time for it, envtest of #729 covers it with stored objects that differ from their children. |
| UPG-043 | Stored objects | Stored certificates that are valid for longer than the validity of the build, as in run 2 of #718, are replaced on all members, and the fake `CommandRunner` restarts no etcd. The end-to-end test of the rotation (`TestControlPlaneCertificateRotation`) already shows ETCD-194 and ETCD-195 for all members at once. |
| UPG-045 | Stored objects | Stored objects of a cluster during a scale-up, during a rolling update, and during a deletion. |
| UPG-050 | Stored objects | The test is the check. |

Not verified automatically: that the release notes say what the record of UPG-050 says. The review of the pull
request and the owner check it, and #732 puts it into `docs/releasing.md`.

## Order of work

Each step is a pull request of its own and leaves the tests passing.

1. ADR 0019 is merged ([#725](https://github.com/kkohtaka/kubernetesimal/issues/725)). Done.
2. This specification is merged as `approved`.
3. #727 revises the specification of control planes for the add-ons, after #675.
4. #730: the Pod template of the API server, with the tests "Roll" first (UPG-021 to UPG-024). It needs no release.
5. #729, after the release that closes M5: the stored objects, the record, and the tests of the table above. If a
   test fails for the build of that day, the fix is part of #730.
6. #690, after #727 and [#676](https://github.com/kkohtaka/kubernetesimal/issues/676).
7. #731: `TestOperatorUpgrade`, after steps 4 to 6 and D5.
8. #732: the user documentation and `docs/releasing.md`. The specification is set to `implemented` with the last of
   these steps that claims a requirement.

   Changed by #733: the requirements of the Kubernetes upgrade (UPG-060 to UPG-069) were added to this specification
   before M6a ended, so it stays `approved` until M6c, as the specifications of M5 did. Its section "Differences from
   the current behavior" says that none is left for UPG-001 to UPG-050, and lists the requirements of M6c. UPG-024 and
   UPG-032 were claimed last, by #887.

## Not verified

- **Calls through the tunnel while the API server rolls,** and how the agents behave when the Pod stops with a delay.
  The measurements of #730 had no node. A Known limitation says that such calls can fail.
- **The delay on a management cluster other than kind,** whose kube-proxy may take longer than a second to remove an
  endpoint. 10 seconds leaves a margin of about nine.
- **A roll of all three Deployments at once,** and a long-lived connection across a roll.
- **Whether etcd restarted when the certificates of run 2 were replaced.** ETCD-194 requires that it does not, and
  its end-to-end test shows it for a replacement that the validity alone causes.
- **Removing an add-on object that a release no longer writes** (UPG-034). ADR 0017 asks #676 for it; #676 is not
  merged, and this plan was not checked against its code.
- **That envtest can run the previous release to produce the stored objects.** The alternative is to export them from
  a cluster of the end-to-end tests once per release.
- **An image and an `install.yaml` as a release publishes them.** #718 built its images from commits.
- **The 15 minutes of UPG-033 for ten nodes.** They are inferred from two nodes (decision 21).
- **The time of `TestOperatorUpgrade`.** #718 took 13 minutes to create the cluster and 109 seconds to settle, with
  the images cached.

## Risks

| Risk | What is done about it |
|---|---|
| The first release that has to change a template | The rule of the Design; #729 fails the pull request that breaks it, before a virtual machine is started |
| The shutdown delay makes every roll of the API server slower, also a scale-down | The value is as small as the test of UPG-022 allows |
| The test of UPG-022 is flaky on a hosted runner | The probe waits five seconds for an answer, so only a refused or reset connection fails it; #730 reports the failure rate over repeated runs before the test gates pull requests |
| The stored objects go stale | They are produced by a script from the release, and the release process moves them (#732) |

## Upgrades of the Kubernetes version (#739)

This part of the plan belongs to the requirements UPG-060 to UPG-069, and to the revisions of the specifications of
[control planes](../controlplane/spec.md), [node pools](../nodepool/spec.md), and [clusters](../cluster/spec.md)
that were written with them. It is step C2 of the breakdown of M6
([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)), part of M6c, and its issue is
[#739](https://github.com/kkohtaka/kubernetesimal/issues/739). Each of the three plans has the design and the tests
of its layer; this one has what crosses the layers: the facts, the decisions, the order, the check against a
management cluster that runs on itself, and the steps of the implementation.

Nothing was run for this revision. It was written from the experiment of
[#738](https://github.com/kkohtaka/kubernetesimal/issues/738#issuecomment-8184019683), the documentation of
Kubernetes as read on 2026-12-31, the specifications, and the code of `main` at `6f136fcb`.

### Documented, seen, and inferred

**Documented by Kubernetes.** Read on 2026-12-31. The pages document v1.38 then; the rules are the same for every
pair of consecutive minor versions.

| Fact | Page |
|---|---|
| In a cluster with several API servers, "the newest and oldest `kube-apiserver` instances must be within one minor version" | [Version Skew Policy](https://kubernetes.io/releases/version-skew-policy/), "Supported version skew" |
| The controller manager and the scheduler "must not be newer than the `kube-apiserver` instances they communicate with. They are expected to match the `kube-apiserver` minor version, but may be up to one minor version older (to allow live upgrades)" | the same |
| Where they "can communicate with any `kube-apiserver` instance in the cluster (for example, via a load balancer)", "all `kube-apiserver` instances must be upgraded before upgrading these components" | the same, "Supported component upgrade order" |
| "There is no required upgrade order between `kube-controller-manager`, `kube-scheduler`, and `cloud-controller-manager`" | the same |
| "`kubelet` must not be newer than `kube-apiserver`", and "may be up to three minor versions older" | the same, "Supported version skew" |
| "`kube-proxy` must not be newer than `kube-apiserver`", may be up to three minor versions older than it, and "up to three minor versions older or newer than the `kubelet` instance it runs alongside" | the same |
| "If version skew exists between `kube-apiserver` instances in an HA cluster, this narrows the allowed `kubelet` versions", and the same for kube-proxy | the same |
| The order: `kube-apiserver`; then `kube-controller-manager` and `kube-scheduler`; then, "optionally", the kubelets; then kube-proxy, once "the `kube-apiserver` instances `kube-proxy` communicates with" are upgraded | the same, "Supported component upgrade order" |
| "Before performing a minor version `kubelet` upgrade, drain pods from that node. In-place minor version `kubelet` upgrades are not supported." | the same |
| Project policies "require `kube-apiserver` to not skip minor versions when upgrading, even in single-instance clusters" | the same |
| Before the API server is upgraded, admission webhooks have to "handle any new versions of REST resources that will be sent to them" | the same |
| Every rule is stated in minor versions. The page has no rule about patch versions, apart from the advice to be "on the most recent patch version" before and after an upgrade, and says nothing about a downgrade | the same, the whole page |
| "kubeadm can be used with Kubernetes components that are the same version as kubeadm or one version older", and with a kubelet "that is the same version as kubeadm or three versions older" | [Creating a cluster with kubeadm](https://kubernetes.io/docs/setup/production-environment/tools/kubeadm/create-cluster-kubeadm/#version-skew-policy), "Version skew policy" |
| "If new nodes are joined to the cluster, the kubeadm binary used for `kubeadm join` must match the last version of kubeadm used to either create the cluster with `kubeadm init` or to upgrade the same node with `kubeadm upgrade`." | the same |
| kubeadm upgrades the add-ons, CoreDNS and kube-proxy among them, only after "all the control plane instances have been upgraded"; "Skipping MINOR versions when upgrading is unsupported" | [Upgrading kubeadm clusters](https://kubernetes.io/docs/tasks/administer-cluster/kubeadm/kubeadm-upgrade/) |

**Seen in the experiment of #738,** with the number of runs next to each in its comment: the components of v1.36.8
start with the arguments of today (5 of 5 runs); without an order, a change of `spec.version` changes the three
components, kube-proxy, and `kubeadm-config` in the same second, and the workload cluster has no scheduler for 8
to 41 seconds, and for as long as the API server does not roll (4 runs, and 1 with the roll held); the scheduler of
v1.37.0 does not take its Lease against an API server of v1.36.8; `status.version` changes back and forth while
replicas of both versions answer; a node of v1.36.8 joined a control plane of v1.37.0 and became ready (once, with a
relaxed check); a pool whose image was changed before the version stays stuck (once); a Deployment of four Pods
with a PodDisruptionBudget of three never had fewer than three available Pods while two nodes were replaced (5 of 5
replacements); the control plane took 59 to 81 seconds, and the control plane with two nodes 380 and 604 seconds.

**Inferred,** and marked so where the specifications use it:

- kubernetesimal never runs `kubeadm init`: the operator writes the ConfigMaps that `kubeadm join` reads (CP-150
  to CP-153). So the sentence of kubeadm about `kubeadm join` does not map onto it directly. What can be said is
  that a kubeadm of version N-1 joining a control plane of version N is not among the combinations that the page
  names, and that it worked once.
- Because the policy supports API servers of two consecutive minor versions serving together, the state from which
  a change back starts is a supported one. That the cluster is sound after the newer API servers are removed again
  is not documented and was not tried.
- A replica of the API server that is stopping gets no new connection (UPG-023), so a new replica of the controller
  manager cannot reach it. CP-264 counts it all the same, which costs about 70 seconds and needs no argument.
- The ten minutes of CP-273 and of `NotProgressing`: from 59 to 81 seconds for two replicas, plus the about 71
  seconds that a replica of the API server now takes to stop (UPG-022), for up to three replicas.

### Decisions

Numbered after those of the upgrade of the operator above.

#### Decided by the owner

25. **D4 of #716 (2026-12-29): the end-to-end test of the Kubernetes upgrade goes from v1.36 to v1.37.** The node
    image of v1.36.8 is published ([#722](https://github.com/kkohtaka/kubernetesimal/issues/722)). When the project
    moves to Kubernetes 1.38, the test becomes v1.37 to v1.38.
26. **ADR 0009: a Kubernetes upgrade is "the control plane, then the node image of the new version",** and nodes are
    replaced, not upgraded in place. ADR 0017: an upgrade of Kubernetes and one of Cilium are two steps.
27. **S1 to S3 of #716,** smaller choices of the breakdown that the owner can overrule here: an upgrade of a
    `Cluster` is one change of the object and the operator keeps the order (S1); Kubernetes moves one minor version
    at a time, and a change that lowers the version or skips a minor version is rejected (S2); upgrades are
    specified in this specification, and the specifications of the layers are revised only for the requirements that
    change (S3).

#### Decided by the owner on 2026-12-31

Three questions were the owner's: the first two were known before the draft, from the experiment of #738, and the
third came up while drafting. The owner answered them on 2026-12-31, each with the option that the draft
recommended, which is marked in its table. The other options are kept, as what was not taken.

28. **Does the patch version of a node have to be that of the control plane?** (NP-020, replacing D16 of #495.)

    | Option | What it means for a user |
    |---|---|
    | **(a) No: only the minor version is compared. Decided.** | The control plane goes from `v1.37.0` to `v1.37.4` without a change of the pools, and a pool takes a newer node image of the same minor version at any time. The two never have to be changed together. |
    | (b) Yes, within the minor version of the control plane; any patch for a node of the minor version before | Every change of the patch version of the control plane leaves each pool unable to add or to replace a node until its image has the same patch, and the two changes get an order. The control plane can only move to patch versions for which a node image exists. |
    | (c) The patch version of a node is not higher than that of the control plane | A newer node image cannot be rolled out before the control plane is moved, although Kubernetes has no such rule. |

    Why (a): Kubernetes has no rule about patch versions, and (b) brings back, for every patch release, the stuck
    pool that the experiment found for minor versions.
29. **May a pool add nodes of the minor version before that of the control plane?** (NP-143, UPG-066.)

    | Option | What it means for a user |
    |---|---|
    | **(a) Yes, for as long as the control plane is exactly one minor version ahead. Decided.** | A pool keeps replacing lost virtual machines and can grow between the two steps of an upgrade, however far apart they are. |
    | (b) No: the nodes that exist keep running, and the pool creates none from an image of the minor version before | For a user of a `Cluster` who changes the version and the images in one update nothing is lost: new nodes come from the new image anyway. A user who upgrades the control plane first and the pools later runs without repair and cannot grow in between, and a condition says so. |

    Why (a): the kubelet side is inside the documented policy, and the loss of repair in (b) comes exactly while a
    cluster is in the middle of an upgrade. What (a) costs: it relies on a kubeadm of version N-1 joining a control
    plane of version N, which the page of kubeadm does not name and which was seen once. A test joins such a node
    for every pair of versions that the project moves to (the table of tests below), and a known limitation of the
    specification of node pools says it.
30. **May `spec.version` be changed back while an upgrade is in progress, and may a patch version be lowered?**
    (CP-263, CP-271, CLUSTER-173.) S2 says "a change that lowers the version ... is rejected"; for etcd, the
    revision of #734 read that as the minor version, compared with the version that the cluster is at.

    | Option | What it means for a user |
    |---|---|
    | **(a) As for etcd: the rules compare with the version that the control plane is at. Decided.** | Until the upgrade is complete, a change back to the old minor version, or to another patch version of the new one, is accepted and carried out. Once it is complete, a lower minor version is rejected. A lower patch version of the same minor version is always accepted. A mistyped version such as `v1.37.99` is corrected in either direction, and a patch release that turns out bad can be left again. |
    | (b) Forward only: every lower version is rejected, compared with the `spec.version` before | A control plane whose new API server never starts is repaired only by a higher version that works. Nobody returns to `v1.36` after asking for `v1.37`. |
    | (c) Back only while no API server of the new version has become ready | The safest for the data. It needs one more field of the status that the rule can read, and a user whose new API server served for a minute before the scheduler failed cannot go back. |

    Why (a): the case that matters is a version that does not start, and (a) lets the user leave it both ways. What
    it costs: going back after an API server of the new version has served is a downgrade, about which Kubernetes
    documents nothing (inferred above). It is a known limitation of the specification of control planes, and it was
    not tried. The owner decided (a) knowing this, and asked for two things: the known limitation, and a test
    that goes back before the first new API server is ready, which is in `TestControlPlaneVersionChange` of the
    [plan of control planes](../controlplane/plan.md#how-each-requirement-of-the-revision-of-issue-739-is-tested).

#### Decided while drafting, for the owner to look at

Each of these is a choice that the owner may overrule.

31. **The layers keep the order, and a `Cluster` object passes both changes on at once (UPG-062, CLUSTER-175).** The
    experiment proposed it (its answer 5), and #742 leaves it to this specification. A user of the layers alone gets
    the same order whichever object is changed first, the `Cluster` controller needs no state and no new rule, and
    the order also holds after a direct change of a child. Not taken: a `Cluster` controller that holds the images
    back until the control plane is done, which would be a second mechanism next to the one that the pools need
    anyway, and an exception to CLUSTER-030.
32. **A node pool compares with the version that its control plane is at, `status.version`, and that field changes
    its meaning (CP-061, NP-144).** `spec.version` is ahead during the roll, and the old `status.version` changed
    five times in ten seconds in the experiment. The field now says what every replica runs, and is raised only
    after the workload cluster names the new version, so that a node of the new version never reads a
    `kubeadm-config` of the old one. Not taken: a second field next to it, which would leave two fields that mean
    nearly the same outside of an upgrade.
33. **A node whose version is ahead waits, and the pool boots it while the control plane rolls (NP-140).** A pool
    cannot know the version of an image before a node has booted from it. Booting the first new node at once costs a
    virtual machine that idles if the control plane never arrives, and saves the two to five minutes that a node
    takes to boot. Not taken: failing such a node, which is what leaves a pool stuck today; and reading the version
    from the tag of a containerDisk, which a PersistentVolumeClaim does not have and nothing verifies.
34. **The order inside the control plane is a rule about versions, not a list of steps (CP-264).** "No controller
    manager or scheduler newer than an API server, and nothing in the workload cluster newer than a component"
    gives the documented order for a change that raises the version, the reverse for one that lowers it, and an
    answer for a change in the middle of a change. kube-proxy follows the controller manager and the scheduler, as
    kubeadm upgrades the add-ons last, although the policy would let it follow the API server alone.
35. **A Kubernetes upgrade is complete for the control plane first, and the `Cluster` object says so apart from
    `Ready` (CLUSTER-176, CLUSTER-177).** As for the version of etcd (CLUSTER-157). `Ready` stays what it is and is
    `False` while nodes are replaced. Nothing in a `Cluster` object says which version its nodes run, because the
    operator does not know the version of an image; the `Node` objects say it.
36. **The operator is upgraded first, then Kubernetes.** A release is tested with one Kubernetes version, and CoreDNS,
    the tunnel, and Cilium follow the release (CP-266, UPG-068). So the release that brings a new tested version has
    to run the control planes and the nodes of the version before it, until their users upgrade them. The experiment
    saw that for v1.36.8 with the arguments of v1.37.0. It becomes a step of `docs/upgrading-kubernetes.md` with
    [#745](https://github.com/kkohtaka/kubernetesimal/issues/745): the move of the project to a new minor version
    ([#553](https://github.com/kkohtaka/kubernetesimal/issues/553)) keeps the arguments that the version before
    accepts, and the end-to-end test of the upgrade is what fails otherwise.
37. **Nothing orders a Kubernetes upgrade against an update of etcd or an upgrade of the operator.** "Supported" asks
    for one at a time (the Terms), the user documentation says so, and no requirement holds one change back for
    another. Not taken: holding back, which needs each layer to read the others.
38. **Nothing stops a second upgrade of the control plane while nodes are two minor versions behind.** Kubernetes
    allows three. Such a pool keeps its nodes and can add none until its image is changed, which is a known
    limitation of the specification of node pools. Not taken: a control plane that reads the `Node` objects and
    refuses, which would also refuse for the nodes of M7 that the operator does not create.
39. **No bound on the time of the whole upgrade.** The control plane has ten minutes (CP-273). The nodes have none,
    because a drain has none (NP-042).
40. **The message of a part that does not go on names no cause inside a Pod (CP-268).** The operator has no
    permission on the Pods of the management cluster, and the specification of control planes has kept it so. Not
    taken: `get`, `list`, and `watch` on Pods, with which the condition could say `ErrImagePull`. The owner can ask
    for it; it is a permission change and nothing else.
41. **No new decision record.** ADR 0009 decided the mechanism, ADR 0017 that Cilium is a step of its own, and
    ADR 0019 what an upgrade of the operator does. What this revision adds can be changed by a revision: the rules
    can be loosened, and the three questions of the owner were about rules.

### Who keeps the order

| Rule | Kept by | Requirement |
|---|---|---|
| The API server before the controller manager and the scheduler | `controllers/controlplane` | CP-264, CP-265 |
| kube-proxy and `kubeadm-config` after all three | `controllers/controlplane` | CP-264, CP-266 |
| `status.version` only after all of that | `controllers/controlplane` | CP-061 |
| No node of the new minor version before `status.version` | `controllers/workernode`, in the check of the image | NP-020, NP-140 |
| No old node away before a new one is ready | `controllers/workernodedeployment`, as today | NP-031, NP-141 |
| Nothing | `controllers/cluster` | CLUSTER-175 |

The one thing that connects the layers is `status.version` of the `ControlPlane` object. A `NodePool` object reads
it as it reads the condition `Available` today (NP-070), and nothing else of the control plane.

### A management cluster that runs on itself (#403)

The roadmap ends with a cluster that hosts the operator and its own control plane (M8). The order has to hold
there too. What follows is reasoned from the requirements; nothing was tried on such a cluster.

| What happens in an upgrade | What it needs on a cluster that runs on itself | Does the order give it? |
|---|---|---|
| A new replica of the API server is created | The scheduler of the same cluster places its Pod, and its controller manager creates it. Both have to work while the API servers are of two versions | Yes, and only because of the order: the controller manager and the scheduler stay at the old version until the last API server is new (CP-264), which is the combination that the policy supports. Without the order the experiment saw no scheduler until the API server had rolled; here the API server could then never roll, because nothing would place its new Pod. That is a deadlock, not a delay. |
| A new API server does not start | The cluster stays whole at the old version, so that the user can still change `spec.version` | Yes: CP-269, and the change back or forward is written through the old API servers. |
| The controller manager is replaced | The Deployment controller that replaces it is the controller manager itself | Yes: a new replica is ready before an old one stops (UPG-021), and another replica takes the Lease within a minute (UPG-024). With one replica, the new one is created by the old one and takes over when it stops. |
| The scheduler is replaced | The new scheduler Pod is placed by the old scheduler | Yes, for the same reason. |
| The operator writes the status and the workload cluster | Its API server is the one being replaced | Yes: no request on a new connection fails (UPG-022), and a write that fails is tried again (CP-066). |
| The operator is evicted when a node is drained | It is placed again, and carries the upgrade on | Yes: the scheduler works throughout (CP-270), and NP-036 and CP-272 continue after a restart. |
| kube-proxy is replaced on the nodes that carry the control plane | The Service of the API server keeps working | One node at a time (CP-195). |
| The nodes are replaced | The Pods of the control plane, of the operator, and of KubeVirt are on nodes | **Not settled here.** The virtual machines of a pool cannot be the nodes that run KubeVirt (#403), so those are the physical machines of M7, which the operator does not replace. Since the revision of #919 this specification says what an upgrade is for them (UPG-070 to UPG-074), and the [third part](#a-cluster-that-hosts-itself-and-the-way-back) of this plan checks it against such a cluster. If Pods of the control plane run on the nodes of a pool, the drain evicts them, and they have no PodDisruptionBudget today. M8 has to say where they run. |

So the order inside the control plane is not only what Kubernetes supports: on a cluster that runs on itself it is
what keeps the upgrade from locking itself. What M7 and M8 have to add is outside this revision: the upgrade of
nodes that the operator does not create, within the three minor versions that Kubernetes allows them, and the
placement of the control plane during a replacement of nodes. The first of the two came with the revision of #919,
in the third part of this plan.

### How each requirement is tested

"Layers" is an envtest in `test/envtest/clusters`, on the harness that runs every controller with fakes: the test
plays the controllers of the management cluster for the objects that run the components (it makes replicas ready
and takes them away), the fake `CommandRunner` reports the versions of a node, and the fake workload cluster holds
the `Node` objects. "Upgrade" is `TestClusterUpgrade` of
[#743](https://github.com/kkohtaka/kubernetesimal/issues/743): a `Cluster` at `v1.36.8` with two nodes and a
Deployment of four Pods with a PodDisruptionBudget of three, one update to `v1.37.0` and the node image of
`v1.37.0`, then the smoke subset.

| Requirement | Test | Notes |
|---|---|---|
| UPG-060 | Upgrade | Waits for the conditions with the generation of the update, and reads `kubeletVersion` of every `Node` and the image of every Pod of kube-proxy. |
| UPG-061 | Layers | Three cases: the version first, the image first, and both in one moment. Not run end to end: `TestClusterUpgrade` uses a `Cluster`. |
| UPG-062 | Layers, Upgrade | Layers: the fake `CommandRunner` records no `kubeadm join` of a node of the new version before `status.version` is the new version, in each of the three cases and with a `Cluster`. Upgrade: watches the `Node` objects and the replicas of the API server for the whole time. |
| UPG-063 | Layers, Upgrade | The `Node` objects: none is unschedulable before the control plane is at the new version, and the ready nodes of the pool never fall below two. |
| UPG-064 | Upgrade | The available Pods of the Deployment, sampled once a second: never fewer than three. The UIDs and restart counts of its Pods from the update until the control plane is at the new version. It became every few seconds, as fast as one round of reads goes, and the Pods of every namespace other than those of kube-proxy for the whole upgrade: each keeps its UID and restart count, and leaves a node only while the drain of that node has made it unschedulable. |
| UPG-065 | Upgrade | The probe of UPG-022, and the conditions watched. |
| UPG-066 | Layers, and an end-to-end test of a node of the minor version before | Layers: with the control plane at the new version and the image unchanged, the pool is scaled up and a virtual machine is lost. End to end, a node of the `v1.36.8` image joins a control plane at `v1.37.0` and becomes `Ready`, in the test of node pools or in `TestClusterUpgrade` with an update of the version alone before the images; which of the two is decided with D5, by the memory and the time of the shard. It became a third way: once the upgrade of `TestClusterUpgrade` is complete, the test adds a node pool of one node of the `v1.36.8` image to the `Cluster` object, whose node joins and becomes `Ready`, and deletes its virtual machine, which the pool replaces with another node of that image (NP-143); the nodes, the Deployment, and the `Cluster` object then stay ready for three minutes. The owner asked for this test with decision 29: a node of the minor version before is joined for every pair of versions. |
| UPG-067 | Layers | A replica of the new API server that never becomes ready; a new node that fails its check. In both, the nodes and the fake workload are as before. Not run end to end. |
| UPG-068 | Layers, Upgrade | Layers: `metadata.generation` of the `Etcd` object and of the add-on objects other than kube-proxy. Upgrade: the UIDs of the `EtcdNode` objects, and of the Pods of CoreDNS, the agents, and Cilium. The second half is UPG-003 and `TestOperatorUpgrade`. |
| UPG-069 | Layers | The manager is restarted at each part of an upgrade. An upgrade of the operator during a Kubernetes upgrade is not run: the test with the stored objects of a release (#729) gets a cluster in the middle of a Kubernetes upgrade once a release has the revision. |

Not verified automatically: UPG-061 and UPG-067 end to end, and UPG-069 across two releases. The full conformance
suite on an upgraded cluster is run once by hand ([#744](https://github.com/kkohtaka/kubernetesimal/issues/744)):
on 2027-01-01 it passed, 462 tests passed and none failed.

### Order of work for the Kubernetes upgrade

Each step is one pull request, writes its tests first, and leaves the tests passing. #740 and #741 do not depend on
each other: until #740 is merged `spec.version` cannot change, and `status.version` is the version of the control
plane as before.

1. **This revision** is merged as `approved`. The specification of node pools goes from `implemented` back to
   `approved`.
2. **[#740](https://github.com/kkohtaka/kubernetesimal/issues/740), the control plane,** in the order of the
   [plan of control planes](../controlplane/plan.md#order-of-work-for-issue-740): the rules of the schema
   (CP-260 to CP-263), the order and `status.version` (CP-061, CP-264 to CP-266, CP-269 to CP-272), the condition
   (CP-267, CP-268, CP-274), and the end-to-end subtest of a change from `v1.36.8` to `v1.37.0` (CP-270, CP-273).
   Changes under `api/` and `config/crd/`.
3. **[#741](https://github.com/kkohtaka/kubernetesimal/issues/741), the node pools,** in the order of the
   [plan of node pools](../nodepool/plan.md#order-of-work-for-issue-741): the check that reports versions (NP-020,
   NP-144), the node that waits (NP-140, NP-141), the reasons (NP-050, NP-121), and NP-142, NP-143, and NP-145. No
   change of the public API beyond two reasons. The specification of node pools is `implemented` again with it.
4. **[#742](https://github.com/kkohtaka/kubernetesimal/issues/742), the `Cluster`,** after steps 2 and 3: the rules
   (CLUSTER-170 to CLUSTER-174), the condition (CLUSTER-176 to CLUSTER-178), and the tests "Layers" of the table
   above, which need all three controllers (UPG-061 to UPG-063, UPG-066 to UPG-069, CLUSTER-175).
5. **[#743](https://github.com/kkohtaka/kubernetesimal/issues/743), `TestClusterUpgrade`,** which claims UPG-060,
   UPG-062 to UPG-065, and UPG-068. It runs every week in the scheduled workflow `e2e-cluster-upgrade`, and on a
   branch by hand, not on pull requests, as the owner decided for D5 of #716 on 2027-01-01.
6. **[#744](https://github.com/kkohtaka/kubernetesimal/issues/744)** runs the full suite once,
   **[#745](https://github.com/kkohtaka/kubernetesimal/issues/745)** writes the user documentation with the step of
   decision 36, and **[#746](https://github.com/kkohtaka/kubernetesimal/issues/746)** closes M6c.

   Changed by #746: every step before it is done, and every requirement from UPG-060 to UPG-069 is claimed by a test
   that passes. The full suite passed on an upgraded cluster with #744: 462 tests passed, none failed. The
   specification stays `approved`, because the owner asked on #746 for a scenario of the stored objects in the middle
   of a change of the Kubernetes version, with a test of UPG-045 over it, once `test/previous-release` names the
   first release that allows the change. The specifications of control planes and of clusters stay `approved` for
   requirements outside M6c: the encryption of the data in etcd (#823 to #827), the backups of CP-233 (#748), the
   part of CP-206 that no test shows, and the size of the etcd database (#856, #857).

### Not verified for the Kubernetes upgrade

- **Everything that the experiment of #738 lists as not verified:** Cilium, three members of etcd, one and three
  replicas, more than two nodes, a hosted runner, long-lived connections, traffic inside the workload cluster
  during the upgrade, and patch versions other than `v1.36.8` and `v1.37.0`.
- **A change back in the middle,** a change of the patch version alone, and a lowered patch version (decision 30).
- **The order itself.** The experiment ran without one. That the scheduler of `v1.36.8` works against API servers
  of `v1.37.0` is what the policy says, and was not seen.
- **A kubeadm of the new version with a `kubeadm-config` of the old one.** CP-061 and NP-140 keep it from
  happening.
- **A new replica of the API server that really fails to start.** The experiment paused the roll instead.
- **Whether a rule of the schema can read `status.version` of a `ControlPlane` and of a `Cluster` object as the
  rules of the `Etcd` kind read theirs.** The rules of #735 do the same on two kinds, with versions without the
  leading `v`.
- **The time of `TestClusterUpgrade` on a hosted runner,** and whether four virtual machines and two node images
  fit there.
- **Anything about a management cluster that runs on itself.**

### Risks of the Kubernetes upgrade

| Risk | What is done about it |
|---|---|
| A kubeadm of version N-1 stops joining a control plane of version N with some later version | The end-to-end test of UPG-066 fails when the project moves to that version, before a release has it; the answer is then option (b) of decision 29 |
| The release that moves to a new Kubernetes version gives the components an argument that the version before does not accept | Decision 36, and `TestClusterUpgrade`, which starts at the version before |
| `status.version` appears later on a new control plane than before, and something waits for it | CP-061 bounds it with one minute; node pools wait for it and say so (NP-140) |
| A virtual machine waits for a control plane that never arrives | It is one per pool in a replacement; the conditions of the pool and of the `Cluster` name it |
| The requests through the tunnel that fail while a node is removed make `TestClusterUpgrade` flaky | UPG-065 is about requests to the API server only, as UPG-022 is; the limitation is written down |

## A cluster with machines that the operator does not create (#919)

This part of the plan belongs to the requirements UPG-070 to UPG-074 and to the revision of UPG-060 and UPG-062. It
is step S-E of the breakdown of M7 ([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)), and its issue
is [#919](https://github.com/kkohtaka/kubernetesimal/issues/919). It changes this specification and no other.

Nothing was run for this revision, and no page of Kubernetes was read again. It was written on 2027-01-02 from the
decisions of #907, [ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md), the
[specification of machines](../machine/spec.md) and its plan as merged with #946, the experiment of
[#912](https://github.com/kkohtaka/kubernetesimal/issues/912#issuecomment-8295723293), the specifications of
control planes, node pools, and clusters, and the table of the
[version skew policy](#documented-seen-and-inferred) above, which was read on 2026-12-31.

An **external machine** is what the specification of machines calls a machine. This specification has used
"machines" for the virtual machines of the members of etcd and of the nodes of node pools since M6a (UPG-010 to
UPG-016), so it needs another word (decision 53).

### What the two specifications share

The specification of machines says what the operator does with one machine. This one says what follows for the
upgrade of a cluster. Each area that #919 names, with what was already required and what this revision adds:

| Area of #919 | Already required elsewhere | Here |
|---|---|---|
| UPG-060 and UPG-062 speak of every node | | Both revised: they speak of the nodes of node pools, and of what the operator joins. |
| "Upgrading nodes in place" and "Nodes that the operator does not create" in Out of scope | MACH-022: the operator installs and updates nothing | The first line is now about the operator only. The second is gone: such machines are in scope, and what stays out is named (the steps of the user, nodes without any object, #931, and the two new kinds in an upgrade of the operator). |
| The control plane does not wait for machines | MACH-063, last sentence. CP-264 to CP-273 read no `Node` object | UPG-070: machines are not part of the upgrade, and what "complete" means with them. UPG-071: no change is rejected or held, and which conditions do not look at a machine. |
| What the operator reports about a machine that falls behind | MACH-061: the version. MACH-062: the condition, by the three minor versions of Kubernetes | UPG-072: when the condition changes during an upgrade. The table of the specification says where a user looks. No new field, condition, or reason (decision 48). |
| A machine that is to join during an upgrade | MACH-030, MACH-035, MACH-037: it waits when it is ahead, and fails when it is more than one minor version behind | UPG-062 points there. |
| The steps that #912 tried | | Out of scope, with a pointer to the user documentation (#929). UPG-074 says what the operator does meanwhile. |
| A machine that is not ready during an upgrade | CP-196: the replacement of kube-proxy stops at a node that is not `Ready`. MACH-065: no remediation | UPG-073: what that means for the upgrade, and how it ends. |

### Where the two specifications do not fit at first sight

None of these needs a change of the specification of machines.

1. **The word "machine".** Two senses in two specifications. Settled here by a term of its own (decision 53).
2. **One minor version at the join, three afterwards.** MACH-030 accepts a machine of the minor version of the
   control plane or the one before, as NP-020 does, because a join needs kubeadm too (decision 20 of the
   [plan of machines](../machine/plan.md#decisions)). MACH-062 allows three after the join. Both hold, and the
   consequence is a known limitation here: a machine that is two or three behind runs, and cannot join again
   before it is updated.
3. **`Supported` is the word of Kubernetes, not a promise of this project.** The reason of MACH-062 says what the
   version skew policy allows. The project tests a node that is one minor version behind, and nothing older
   (decision 50). A known limitation says so.
4. **MACH-062 compares with `status.version`, which is behind while the control plane rolls.** During the roll of
   an upgrade from N to N+1 there are API servers of both versions, and the policy then narrows the kubelets to
   those that both allow: N-2 to N. A machine at N-3 is outside that for the minutes of the roll, and reports
   `Supported` until `status.version` changes, when it reports `TooOld`. A machine at N-2 or newer is inside
   before, during, and after. So the report is late by the time of the roll for one case, and that case ends in
   `TooOld`. Inferred from the policy, not tried.
5. **"The control plane does not wait" and "the upgrade is not complete".** MACH-063 and UPG-071 say that nothing
   waits for the version of a machine. UPG-073 says that a machine that is not ready keeps the upgrade from
   becoming complete. Both hold: the first is about versions, the second about a node without a ready Pod of
   kube-proxy, whatever kind of node it is.
6. **The plan of machines leaves one sentence to this revision:** "In stage 2 a version that is too new is the
   version of a machine that runs the control plane; what follows is for #919 and M8."
   [Below](#a-cluster-that-hosts-itself-and-the-way-back): it is reported, and nothing else follows from it here.

If the owner takes option (b) of decision 48, MACH-062 gets one more reason, and that is a revision of the
specification of machines.

### Decisions for external machines

Numbered after those above.

#### Decided by the owner, and not reopened

With D6 of #907 and its table of differences, on 2027-01-02, and by merging ADR 0026 and the specification of
machines.

42. **The user installs and updates an external machine, also for a change of the Kubernetes version** (D6). The
    operator does not (MACH-022). Out of scope says so, and UPG-074 says what the operator does meanwhile: nothing
    but report.
43. **The operator checks a machine before it joins, reports its version after the join, and names a version
    outside what Kubernetes supports without acting on it** (D6; ADR 0026, decision 10; MACH-030, MACH-061 to
    MACH-063). So the operator keeps "no kubelet newer than the API server" only for what it joins, and a user who
    installs a newer kubelet on a joined machine is told and not stopped. UPG-062 is revised to say exactly that.
44. **The control plane does not wait for external machines, and they are not part of the upgrade of a `Cluster`**
    (D6, and the table of #907: "machines are not part of the upgrade of a `Cluster`"). UPG-070 and UPG-071. What
    follows, in plain words: the upgrade of a cluster whose nodes are all external machines is complete when the
    control plane is at the new version, with every kubelet still at the old one, and `KubernetesVersionUpToDate`
    is `True` then.
45. **An operator that upgrades machines itself is a later option** (#931). Nothing here needs it, and nothing here
    is in its way: it would do the steps that the user does, and UPG-070 to UPG-073 would hold unchanged.
46. **`hack/nodeimage/install.sh` is changed so that a second run with another version works** (#938). Until then
    the user documentation carries one more step. A known limitation names it.

#### For the owner to accept by merging this revision

Six points are new. Each has a recommendation, which the specification follows, and the options that were not
taken. The sixth, decision 59, is not about machines: it came up with the external endpoint of
[#916](https://github.com/kkohtaka/kubernetesimal/issues/916) while this revision was open.

47. **An upgrade of the control plane is never refused or held because of an external machine, also when it leaves
    a machine more than three minor versions behind** (UPG-071). ADR 0026 left this to #919 (its decision 10).

    | Option | What it means for a user |
    |---|---|
    | **(a) Never refused. Recommended.** | One change of `spec.version` can put a machine outside what Kubernetes supports. The machine reports `TooOld` afterwards and keeps running for as long as its kubelet does. The user documentation says to look at the machines first. |
    | (b) Refused while a machine is three behind | A machine that is switched off, or forgotten, stops every upgrade of its cluster. The schema cannot read other objects, so this needs either an admission webhook, which the project avoids, or a field in the status of the `ControlPlane` object that a rule can read, which is an API change and is late by a minute. |
    | (c) Accepted, and the control plane waits until the machine is updated | The same stop, later and less visible. Against D6. |

    Why (a): D6 says that the control plane does not wait, decision 38 did not take (b) for node pools for the
    same reason, and the user who owns the machine is the one who changes the version.
48. **Nothing is added to what the operator reports about a machine that is behind** (UPG-072). The report is that
    of the specification of machines: the version, and a condition that is `True` with `Supported` up to three
    minor versions behind and `False` with `TooOld` beyond. So nothing warns before an upgrade that a machine is at
    the last minor version that the next control plane allows, and nothing in the `Cluster` or the `ControlPlane`
    object says that a machine is behind.

    | Option | What it means for a user |
    |---|---|
    | **(a) Nothing added. Recommended.** | `kubectl get externalnodes` prints the version of every machine next to the others, and the message of the condition names both versions. The user compares them before an upgrade, and the user documentation says so. |
    | (b) A second reason for `True`, for a machine that is exactly three behind | The list shows which machines the next upgrade would leave outside. A reason is part of the API, and MACH-062 is revised for it. |
    | (c) A condition of the `Cluster` or the `ControlPlane` object that counts the machines that are behind | One place to look for the whole cluster. It makes the control plane read the `ExternalNode` objects, and whether a `Cluster` reports its machines at all is for #917. |
    | (d) An event for the `ControlPlane` object when its version changes while a machine would be outside | It is gone after an hour, and tells a user who was not looking nothing. |

    Why (a): a machine that is three minor versions behind has been left alone for three upgrades of its cluster,
    and each of them showed its version. (b) is cheap and can be added later without breaking anything.
49. **One external machine that is not ready keeps a Kubernetes upgrade from becoming complete, without a time
    limit, and the operator does nothing about it** (UPG-073). The control plane is at the new version all the
    same. What stops is the replacement of the Pods of kube-proxy, one node at a time (CP-195, CP-196), so the other
    nodes keep the kube-proxy of the version before. A node pool replaces a virtual machine that is lost; nobody
    replaces an external machine (MACH-065).

    | Option | What it means for a user |
    |---|---|
    | **(a) As every node that is not `Ready`. Recommended.** | The conditions name the machine. The user brings it back or deletes its object, which removes its `Node` within minutes also when the machine does not answer (MACH-074, MACH-080). |
    | (b) The replacement of kube-proxy goes on past a node that is not `Ready` | A revision of CP-195 and CP-196 for every add-on and every kind of node: two nodes can then be without a ready Pod at once. |
    | (c) The operator removes a machine that has not been ready for some time | Remediation, which the specification of machines rules out (MACH-065), for a machine that may only be switched off for the night. |

    Why (a): it is what holds for every node today, a kube-proxy of the version before is inside the policy, and
    the way out is one the user already has.
50. **The three minor versions are what Kubernetes allows, the project tests one, and no automated test updates a
    machine in place.** A node one minor version behind is tested end to end, as a node of a node pool (UPG-066).
    A kubelet two or three behind is never run. The steps of the user are shown by the experiment of #912, once,
    and by the run by hand of the user documentation (#929).

    | Option | What it costs |
    |---|---|
    | **(a) As above. Recommended for M7.** | A release can break the steps, such as by changing what `kubeadm upgrade node` reads (the ConfigMaps of CP-151 and CP-152), and nothing fails. The run by hand of #929 is repeated when the project moves to a new minor version. |
    | (b) `TestExternalNode` (#926) updates its stand-in from the minor version before | The stand-in boots from the node image of the older version, the packages of the newer one are downloaded in the run, and the test gets longer on every pull request (D9 and the 30 minutes of #907). |
    | (c) A weekly test with a machine two and three minor versions behind | Node images of two more minor versions, which the project does not build. |

    Why (a): the operator does nothing in these steps, so a test of them tests Kubernetes and the installation
    script more than the operator. An operator that upgrades machines (#931) would bring its own test.
51. **`ExternalNode` and `NodeDenial` objects are not yet part of the supported upgrade of the operator**
    (UPG-001 to UPG-050). No release has stored one, so the tests with the stored objects of the previous release
    have nothing to load. Not taken: adding the two kinds to UPG-002 and UPG-011 to UPG-016 now, which would promise
    what no test can show before the first release with the kinds is a previous release. What a newer operator does
    to a machine is already required one by one (MACH-036, MACH-041, MACH-100). A revision adds them then; the
    close of M7 (#930) is the place to open its issue.

59. **With an external endpoint, UPG-022 is promised for a client in the management cluster at the internal
    endpoint** (UPG-022, and UPG-065 through it). UPG-022 has a client in a Pod of the management cluster that
    connects to the endpoint with the administrator's kubeconfig. The revision of the specification of control
    planes for #916 (pull request [#954](https://github.com/kkohtaka/kubernetesimal/pull/954), not merged when this
    was written) makes the endpoint of such a control plane a host outside the management cluster, which a Pod of
    the management cluster may not resolve or reach, and adds CP-284 for a client in the workload cluster and one
    outside the management cluster.

    | Option | What it means |
    |---|---|
    | **(a) The same client, at the internal endpoint. Recommended.** | UPG-022 keeps a client that every management cluster can run, on the path that the operator itself uses (CP-281). A control plane without an external endpoint is as before: its endpoint is the internal one. The path from outside is CP-284's, which rests on an implementation of load balancers. |
    | (b) UPG-022 does not hold for a control plane with an external endpoint | Nothing then promises that the operator's own path stays open during a roll of such a control plane. |
    | (c) The client connects to the external endpoint from inside the management cluster | It works only where the management cluster reaches that endpoint, and repeats CP-284. |

    **This sentence depends on #954:** it uses "external endpoint", "internal endpoint", CP-281, and CP-284 as that
    pull request has them. If #954 is merged with other words or numbers, or not at all, the sentence is revised
    with it. In a cluster that hosts itself the internal endpoint is a Service of the cluster itself; what takes its
    place there is decided before M8 (D1 of #907). The tests that claim UPG-022 run control planes without an
    external endpoint, where the requirement says what it said; a roll with the client at the internal endpoint of a
    control plane that has one comes with the implementation of #916 (#920).

#### Decided while drafting, for the owner to look at

Each of these is a choice that the owner may overrule.

52. **UPG-060 and UPG-062 are revised in place, and not retired.** What they say of a cluster without external
    machines is what they said before, and the tests that claim them run such clusters, so every claim stays true.
    UPG-062 now states what the operator guarantees (it joins nothing that is ahead) and what it does not (what a
    user installs on a joined machine).
53. **"External machine" is the word of this specification** for a machine of the specification of machines. The
    word is not in the API, which has `ExternalNode`. Not taken: renaming "machines" in UPG-010 to UPG-016, which
    changes the text of requirements that are implemented and claimed.
54. **The new requirements are about the cluster, and point to the specification of machines for one machine.**
    UPG-072 and UPG-074 state an order of events across the two layers, as UPG-062 does for NP-140. Where a
    sentence would only repeat a requirement of machines, it names it instead.
55. **A supported Kubernetes upgrade begins while no external machine is being joined, removed, or updated by its
    user.** As for members and nodes. The requirements say what holds from the beginning of an upgrade to its
    completion, and the update of the machines comes after it.
56. **UPG-064 and UPG-066 are not changed.** UPG-064 speaks of the Pods of the workload cluster while the control
    plane is upgraded, which covers the Pods on external machines, and of the drain of a node pool. UPG-070 says
    that the first half holds for an external machine for the whole upgrade. UPG-066 is about a node pool one minor
    version behind, which the project tests; the three minor versions of an external machine are not promised in
    its words (decision 50).
57. **A node that neither a node pool nor an `ExternalNode` object describes stays out of scope.** Someone can still
    run `kubeadm join` by hand. Such a node takes part as an external machine does, in the Pods of the add-ons and
    in CP-196, and nothing reports it.
58. **No new decision record.** ADR 0026 decided who updates a machine and what the operator reports. What this
    revision adds are rules that a later revision can change without breaking an object.

### What a user sees when it fails, a restart in the middle, and a cluster that hosts itself

Asked of every requirement of this revision. "Stage 2" is a cluster that hosts itself
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403), M8), and "the way back" the move to a management
cluster again.

| Requirement | What the user sees when it fails | When the operator restarts in the middle | Stage 2 and the way back |
|---|---|---|---|
| UPG-060, revised | The rows of the table of the specification: the conditions of the control plane, of the pools, and of the `Cluster` object. For a machine, `AddonsReady` names a node without a ready Pod of kube-proxy. | As before (UPG-069). | In stage 2 there is no node pool on the cluster (#907), so the upgrade is the control plane alone. |
| UPG-062, revised | A machine that is ahead and is to join: `Checked` is `False` with `WaitingForControlPlaneVersion` and both versions. A joined machine that its user put ahead: `KubeletVersionSupported` is `False` with `NewerThanControlPlane`. | The check reads `status.version` again and changes nothing on the machine. A machine that waits is not joined because of the restart. | The same rule wherever the operator runs. In stage 2 a machine that is ahead runs the API server that it is ahead of; it is reported, and the user is the one who put it there. |
| UPG-070 | Nothing fails for a machine that is left alone. A Pod of kube-proxy that does not become ready on it is named by `AddonsReady` (CP-181). | The replacement of kube-proxy does not need the operator once the write is made (CP-194). | The kube-proxy of the machines that carry the control plane is replaced one node at a time (CP-195), as the second part of this plan says. After a move the status of an `ExternalNode` object is rebuilt from the `Node` (MACH-058), so nothing of an upgrade is lost with it. |
| UPG-071 | Nothing: the change is accepted. Afterwards the `ExternalNode` object of a machine that is outside says so. | The change of the control plane goes on (CP-272). | The rules are in the schema and read the `ControlPlane` object alone, so they are the same before and after a move, in both directions. |
| UPG-072 | This is the report. When the operator cannot read the `Node`, the condition keeps its value (MACH-062), and `Ready` of the object says why. | Both versions are read again: the condition is right within a minute after the operator runs. | In stage 2 the operator runs on one of the machines that it reports. While the control plane is down, so is the operator, and the report continues when both are back. |
| UPG-073 | `Ready` of the `ExternalNode` object with `NodeNotReady`, `AddonsReady` with `KubeProxyNotReady` and the node, and `Ready` of the `Cluster` object with `AddonsNotReady`. | Nothing is waiting in the operator: the DaemonSet goes on by itself when the node is ready. | In stage 2 a machine that is not ready may be one that carries a replica of the control plane or the operator. The upgrade of the control plane needs the other machines to have room for its new Pods; M8 has to say how many machines that takes. |
| UPG-074 | While the machine is updated: `Ready` with `NodeNotReady`, and the version once the kubelet reports it. A mistake of the user on the machine shows as a `Node` that does not come back, or as a version that the condition names. | The operator did nothing before the restart and does nothing after it. | **In stage 2 the drain of the user evicts the Pods of the control plane and the operator from the machine.** The operator is not needed for the update, so its eviction does not stop it. The Pods of the control plane have no PodDisruptionBudget today. See below. |

### A cluster that hosts itself, and the way back

Reasoned from the requirements, as the [second part](#a-management-cluster-that-runs-on-itself-403) was. Nothing was
tried on such a cluster, and the form of the control plane in stage 2 is decided before M8 (D1 of #907).

In stage 2 every node is an external machine, and there is no node pool (#907). A Kubernetes upgrade is then two
things that never overlap in one object: the control plane, which the operator changes in the order of CP-264, and
the machines, which the user updates afterwards, one at a time.

- **The order of the control plane still gives what the second part needs.** Its new Pods are placed and created by
  the scheduler and the controller manager of the version before, on kubelets of the version before. A kubelet does
  not need to be as new as the Pods that it runs.
- **Nothing of UPG-070 to UPG-074 names a management cluster.** The operator reads the `ControlPlane` object and
  the `Node` objects, from wherever it runs. After a move in either direction the status of every `ExternalNode`
  object is rebuilt from the `Node` (MACH-058): the version and the condition are there within a minute, and no
  machine is checked or joined for it.
- **An update of a machine drains the control plane off it.** With the Pods of the control plane on the machines,
  the drain of the user evicts a replica of the API server, of the controller manager, of the scheduler, or the
  operator. UPG-021 to UPG-024 say what a roll does, and an eviction is not a roll: the Pod is deleted first and
  created again afterwards. So a control plane of one replica is down for the time of an eviction, and one of more
  replicas needs a PodDisruptionBudget to keep a user from draining two machines at once. The Pods have none today.
  **M8 has to add them, or say that the user updates one machine at a time and waits.** ADR 0026 names the same for
  the removal of a machine.
- **The three minor versions are the room that stage 2 has.** The machines that carry the control plane can stay up
  to three minor versions behind it. A machine that is outside is reported and still carries the control plane;
  nothing moves the Pods away from it.
- **A machine that is ahead of the control plane runs the API server that it is ahead of.** It is the user's doing
  (UPG-062), it is reported (UPG-072), and the operator does not act (MACH-063). This answers the sentence that the
  plan of machines left here.
- **Whether M8 needs an operator that upgrades machines (#931)** is asked in the breakdown of M8 (#907). This
  revision shows what it would have to add: the drain, with the PodDisruptionBudgets above, and the steps on the
  machine. Everything else is here already.
- **A move during a Kubernetes upgrade** is not a supported upgrade (the Terms: nothing else is being changed), and
  the record before M8 says what a move needs to be settled.

### How each requirement for external machines is tested

"Layers with a machine" is the envtest "Layers" of the second part, in `test/envtest/clusters`, with the controller
of `ExternalNode` objects running next to the others: the fake workload cluster holds the `Node` of the machine,
the test writes its `kubeletVersion`, its condition `Ready`, and its `spec.unschedulable` as a kubelet and a user
would, and the fake `CommandRunner` records every command that the operator sends to the machine. It needs the
controllers of #922 and #923.

| Requirement | Test | Notes |
|---|---|---|
| UPG-060, revised | Upgrade, as before; Layers with a machine | The end-to-end test runs a cluster without external machines, where the requirement says what it said. Layers with a machine: the upgrade is complete with the `Node` of the machine at the old version. |
| UPG-062, revised | Layers and Upgrade, as before; Layers with a machine | A machine of the new minor version that is to join gets no `kubeadm join` before `status.version` is the new version, with the version changed first, with a machine created first, and across a restart. |
| UPG-070 | Layers with a machine | From the update to completion the runner records no command for the machine, `spec.unschedulable` of its `Node` is not written, and no eviction is created on it. Once with node pools, once with no pool. That the Pod of kube-proxy on a real machine is replaced is not run: envtest has no DaemonSet controller. The test reads that the DaemonSet names `spec.version` and selects every node. |
| UPG-071 | Layers with a machine | One case per version of the `Node`: three minor versions behind before the change, so `TooOld` after it; one behind; and one ahead. In each, the update is accepted, and `status.version` and the conditions of the `ControlPlane`, `Cluster`, and `NodePool` objects go through the same values as in the run without the `ExternalNode` object. |
| UPG-072 | Layers with a machine | The condition of the three machines of the example, read while the control plane rolls and after `status.version` changes; then the test writes a new `kubeletVersion`. |
| UPG-073 | Layers with a machine | The test makes the `Node` of the machine not `Ready`: `status.version` arrives, the three conditions say what the requirement says, and the runner records nothing. Then the `ExternalNode` object is deleted, and the conditions become `True`. That the replacement of kube-proxy stops at such a node is the test of CP-196. |
| UPG-074 | Layers with a machine | The test plays the user: unschedulable, not `Ready`, a new version, `Ready`, schedulable, with a restart of the manager in the middle, and once with a version that is ahead. The runner records nothing, the operator writes nothing to the `Node` but the mark, and the conditions follow. |
| UPG-069, for UPG-070 to UPG-074 | Layers with a machine | The restarts of the rows above. |

Not verified automatically: an upgrade of a cluster with a real external machine, and the update of a machine in
place (decision 50). The evidence for the second is the experiment of #912 and the run by hand of #929.

### Order of work for external machines

1. **This revision** is merged as `approved`. It changes no code, and the specification was `approved` before.
2. **#938** changes the installation script so that a second run works. It does not depend on this revision.
3. **#922 and #923** implement the specification of machines. They meet UPG-070 to UPG-074 without a change of the
   controllers of the upgrade: nothing in `controllers/controlplane`, `controllers/cluster`, or the controllers of
   node pools reads an `ExternalNode` object or the version of a `Node`, and that stays so.
4. **The tests "Layers with a machine"** of the table above, after step 3, in a pull request of their own. They
   claim UPG-070 to UPG-074. The breakdown of #907 has no issue for them yet. If one of them fails, the fix is part
   of that pull request.
5. **#929** writes the steps of an update into the user documentation, with what this specification says around
   them: after the control plane, one machine at a time, within three minor versions, and where to look.

The specification stays `approved` until step 4, and for UPG-045 as before.

### Not verified for external machines

- **Nothing was run, and nothing was read again.** The facts about Kubernetes are those of the table of the second
  part and of #907.
- **A real kubelet that is two or three minor versions behind,** with the control plane, with the kube-proxy of the
  control plane's version, and with the Cilium and the agents of a release.
- **A kubelet that is newer than the control plane,** and one that is more than three behind (#912 did not try
  either).
- **That the node pools go on replacing their nodes while the replacement of kube-proxy is stopped** at a machine
  that is not ready (UPG-073). A new node gets its Pod of kube-proxy from the DaemonSet when it registers; whether
  a stopped replacement keeps that Pod from being created was not tried.
- **What the policy means for a kubelet while API servers of two versions serve** (point 4 of the fit above).
- **`kubeadm upgrade node` against what the operator writes, for any pair of versions other than those of #912,**
  and on a machine outside the Pod network of the management cluster.
- **A change of the version of the control plane while a machine is being updated** (#912 did not try it). A
  supported upgrade excludes it.
- **Everything about a cluster that hosts itself.**

### Risks for external machines

| Risk | What is done about it |
|---|---|
| A user upgrades the control plane past a machine that nobody looks at | The machine reports `TooOld`, and the user documentation says to look first. Option (b) of decision 48 if that turns out too little. |
| A release breaks the steps of an update, and no test fails | Decision 50: the run by hand is repeated for every new minor version. |
| One machine that is switched off keeps every upgrade of its cluster from becoming complete | UPG-073 and the table of the specification name the machine and the two ways out. |
| The revision of the specification of clusters (#917) makes a condition of a `Cluster` object depend on its machines | UPG-071 names the conditions that do not depend on them. A revision that wants otherwise revises UPG-071 too. |
| In stage 2 a user drains two machines that carry the control plane | Named for M8 above. Nothing in M7 runs the control plane on a machine. |
