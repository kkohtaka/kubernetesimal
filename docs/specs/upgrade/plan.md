# Plan for the specification of upgrades of the operator

This plan belongs to the [specification of upgrades](spec.md). It is step A2 of the breakdown of M6
([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)), part of M6a, and its issue is
[#726](https://github.com/kkohtaka/kubernetesimal/issues/726).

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
UPG-002, UPG-003, UPG-012 to UPG-016, UPG-020, UPG-031, UPG-034, UPG-043, UPG-045, and UPG-050.

The test data cannot exist before the release that closes M5. Until then #729 can be developed against data of the
head of `main`, which shows the mechanism and nothing about a release.

### The record of what an upgrade does (UPG-050)

`docs/upgrade-effects.md`, created by #729, with one section for the build under development: the Deployments of the
control plane whose Pod template changes, the add-ons that are replaced, the objects that are deleted and those left
behind, and the certificates that become due. The test of #729 computes the same four lists from the stored objects
and what the current controllers write over them, and compares. When a release is made, its section gets the version,
and a new empty section starts; `docs/releasing.md` gets the step with #732.

### The end-to-end test (#731)

`TestOperatorUpgrade`, as the roadmap describes it: the `install.yaml` and the image of the previous release, pinned
by version and checksum (S5 of #716); a `Cluster` from the sample of that release; a Deployment in the workload
cluster; the manifests of the build under test. It watches the VirtualMachineInstances, the internal objects, the
`Node` objects, and the Pods of the workload for the whole time, and runs the probe of UPG-022. Where it runs is D5
of #716, which is open.

A cluster of three members and two nodes does not fit a virtual machine of the end-to-end tests next to KubeVirt
(#718). The test uses one member, two replicas, and two nodes, as `TestConformance` does.

## How each requirement is tested

"Stored objects" is the test of #729 in envtest. "Roll" is a subtest of `TestControlPlane`, added by #730, that
changes the Deployments of the API server, the controller manager, and the scheduler without an upgrade, once with
two replicas and once with one.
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
