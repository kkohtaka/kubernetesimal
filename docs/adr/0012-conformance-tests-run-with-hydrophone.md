# 0012. The conformance tests run with hydrophone

- Status: accepted
- Date: 2026-12-23

## Context

M4 of the [roadmap](../roadmap.md) asks for Kubernetes conformance tests against a cluster that the operator created:
a short smoke subset on every pull request, in a job of its own on GitHub-hosted runners (D13 of
[#495](https://github.com/kkohtaka/kubernetesimal/issues/495)), and the full suite on a schedule on the local dev
machine ([ADR 0011](0011-scheduled-conformance-run-on-a-self-hosted-runner.md)). Two tools run the suite and are
accepted for a certification submission by `cncf/k8s-conformance`:
[hydrophone](https://github.com/kubernetes-sigs/hydrophone) and [Sonobuoy](https://sonobuoy.io). Both start the same
`e2e.test` from the image `registry.k8s.io/conformance`.
The breakdown of M4 adopted decision D11: hydrophone, if an experiment confirms it. That experiment is
[#509](https://github.com/kkohtaka/kubernetesimal/issues/509). This record writes down its result and the decision.

The control plane runs as Pods in the management cluster ([ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md)),
so the cluster under test has no control plane nodes, and its API server advertises a Pod address. ADR 0006 asked to
check what that means for the suite.

### The experiment

The [result on #509](https://github.com/kkohtaka/kubernetesimal/issues/509#issuecomment-7985088318) has the details.
In short:

- **Where.** Three virtual machines on the local dev machine, each of the size of a hosted runner: 4 vCPUs and
  16 GiB. Each held the kind cluster of the end-to-end tests and the operator. Two ran the full suite at the same
  time, one with each tool; the third ran the smoke subset on a cluster that had pulled no test image yet.
- **The cluster.** The one of [#508](https://github.com/kkohtaka/kubernetesimal/issues/508): an `Etcd` of one member,
  a `ControlPlane` of two replicas at v1.37.4, two workers of 2 vCPUs and 2 GiB that joined with kubeadm, kube-proxy
  and CoreDNS, flannel, and konnectivity.
- **The tools.** hydrophone v0.8.0 (`hydrophone --conformance`) and Sonobuoy v0.57.6
  (`sonobuoy run --mode certified-conformance`), both run from a Pod in the management cluster, because the endpoint
  of the API server is a Service name there. Both used `registry.k8s.io/conformance:v1.37.4` and ran the tests one at
  a time, as a certification run asks.

### The full runs

| | hydrophone v0.8.0 | Sonobuoy v0.57.6 |
|---|---|---|
| Tests run / passed / failed | 462 / 461 / 1 | 462 / 461 / 1 |
| `[Conformance]` tests skipped | 0 | 0 |
| Time of the tests | 2 h 05 min | 1 h 55 min |
| Time from the command to the results | 2 h 06 min, cleanup included | about 1 h 56 min, plus `sonobuoy retrieve` and `sonobuoy delete` |
| Lowest memory available on the virtual machine (of 15983 MiB) | 6496 MiB | 6565 MiB |
| Highest working set of a worker node (of about 1.9 GiB) | 946 MiB | 949 MiB |
| What the tool runs in the cluster under test | one Pod | an aggregator Pod, the test Pod, and a DaemonSet that collects the journal of each node |
| Progress while it runs | printed every 30 s | `sonobuoy status` counted nothing (`Passed: 0, Remaining: 462`) for the whole run |

The ten minutes between the tools are not a difference between them. They run the same binary with the same
arguments, the order of the tests is random, both virtual machines shared one physical machine, and one test alone
differed by 80 s between the runs.

Two workers of 2 GiB are enough for the full suite: no Pod was evicted, and no test failed for lack of resources.

### The one failure

`[sig-auth] ServiceAccounts ServiceAccountIssuerDiscovery should support OIDC discovery of service account issuer
[Conformance]` failed with both tools. The discovery document of the API server names
`https://<Pod address of the API server>:6443/openid/v1/jwks` as its `jwks_uri`: without `--service-account-jwks-uri`,
kube-apiserver builds that URL from its advertised address, and the operator advertises the Pod address. The serving
certificate does not name the Pod address, and cannot, because it changes with every Pod. The test Pod rejects the
certificate.

With `--service-account-jwks-uri=https://kubernetes.default.svc.cluster.local/openid/v1/jwks` set on kube-apiserver
by hand, the test passed, alone and inside the smoke subset on two clusters. The full suite was not run a second time
with the flag.

### What a cluster without control plane nodes means for the suite

Nothing fails and nothing is skipped because of it. The suite never looks for control plane nodes, static Pods, or
control plane Pods in `kube-system`. `should have at least two untainted nodes` passes with the two workers, so a
conformance run needs a node pool of at least two nodes. Everything the API server reaches inside the cluster
(webhooks, the aggregated API server, `exec`, `logs`, the proxy) goes through konnectivity and passes. No
`[Conformance]` test needs NetworkPolicy to be enforced, and none needs the service account key in the controller
manager.

## Options

1. **hydrophone.** One Pod and one command, which waits, streams the progress, exits with the result of the tests,
   writes `e2e.log` and `junit_01.xml`, and cleans up. Its progress worked with v1.37.4. `--parallel` runs the tests
   that allow it at the same time, which takes the smoke subset from about 5 minutes to under 3. It is a subproject of
   SIG Testing, the project whose tests it runs. A failed run leaves only the two files: the logs of Pods and nodes
   have to be collected by the tooling around it.
2. **Sonobuoy.** The same tests and the same files for a submission, plus a tarball with the objects of the cluster,
   the logs of every Pod, and the journal of every node, which helps to understand a failure. A run needs `run`,
   `status` or `--wait`, `retrieve`, unpacking the tarball, `results`, and `delete`, and adds an aggregator and a
   DaemonSet to the cluster under test. Its progress display did not work with v1.37.4. It has no option to run tests
   in parallel. It is maintained in `vmware-tanzu`, where all commits of the last six months came from three people.

Both tools are alive, both release rarely, and neither had to be patched or configured for v1.37.4.

## Decision

**hydrophone**, as D11 adopted and #509 confirms. Both tools give the same result, and for a CI job what counts is
how much it takes to run one and read its result. hydrophone needs one command and adds one Pod to the cluster under
test; its progress works; and `--parallel` keeps the smoke subset of pull requests short.

The diagnostic data of Sonobuoy is the one thing it has that hydrophone does not. The conformance tooling of
[#530](https://github.com/kkohtaka/kubernetesimal/issues/530) collects the logs of Pods and nodes on a failure
itself, as the end-to-end tests of this repository already do for their own failures.

### How the tool runs

- The version of hydrophone is pinned, and its download is checked against the checksum of its release.
- It runs where the endpoint of the API server resolves, which today means from a Pod in the management cluster.
- It runs the image `registry.k8s.io/conformance` of the version of the cluster under test.
- The full run, scheduled on the local dev machine, runs the tests one at a time, as a certification run asks.
  The smoke subset runs with `--parallel 4`, which is safe because the subset has no `[Serial]` test.
  Correction of 2026-12-29: the smoke subset now runs with `--parallel 2`. With four at a time, a node of one vCPU
  had no idle CPU time, and the readiness probe of the sample API server missed
  ([#803](https://github.com/kkohtaka/kubernetesimal/issues/803)). The table below is what was measured with
  `--parallel 4` at the time of this record.

### The smoke subset

The proposed smoke subset is 39 of the 462 tests of v1.37.4, chosen so that each thing that is special about a
cluster of kubernetesimal is exercised at least once, and so that none is `[Serial]` or `[Slow]`:

| Area | Tests | What it proves here |
|---|---|---|
| Pods (`[sig-node]`) | 6 | kubelet, the container runtime, and the path from the API server to kubelets through the tunnel |
| Services and the API server (`[sig-network]`) | 7 | kube-proxy, the `kubernetes` Service, and the tunnel to Pods and Services |
| DNS (`[sig-network]`) | 4 | CoreDNS and its upstream |
| Pod network (`[sig-network]`) | 4 | the network plugin across two nodes |
| Authentication and authorization (`[sig-auth]`) | 10 | tokens, `kube-root-ca.crt`, the JWKS URL, the signer of certificates |
| Webhooks and aggregation (`[sig-api-machinery]`) | 4 | the tunnel from the API server to a webhook and to an aggregated API |
| Others | 4 | the controller manager, and the shape of the cluster |

The `--focus` expression that selected them in #509:

```text
(\[sig-node\] Pods should (be submitted and removed|get a host IP|support remote command execution over websockets|support retrieving logs from the container over websockets|contain environment variables for services)|\[sig-node\] Kubelet when scheduling a busybox command in a pod should print the output to logs|\[sig-network\] Services should (serve a basic endpoint from pods|serve multiport endpoints from pods|be able to create a functioning NodePort service|have session affinity work for service with type clusterIP|provide secure master service)|\[sig-network\] API Server should (provide secure master service|have Endpoints and EndpointSlices)|\[sig-network\] DNS should provide DNS for (the cluster|services|pods for Hostname|ExternalName services)|\[sig-network\] Networking Granular Checks: Pods should function for (intra-pod|node-pod) communication: (http|udp)|\[sig-network\] Proxy version v1 should proxy through a service and a pod|\[sig-auth\] ServiceAccounts|\[sig-auth\] SubjectReview|\[sig-auth\] Certificates API|\[sig-api-machinery\] AdmissionWebhook .* should (be able to deny pod and configmap creation|mutate pod and apply defaults after mutation|be able to deny attaching pod)|\[sig-api-machinery\] Aggregator|\[sig-cli\] Kubectl logs|\[sig-apps\] Deployment deployment should support rollover|\[sig-apps\] Daemon set .* should run and stop simple daemon|\[sig-architecture\] Conformance Tests should have at least two untainted nodes|\[sig-storage\] (EmptyDir volumes should support \(root,0644,tmpfs\)|ConfigMap should be consumable from pods in volume \[NodeConformance\]|Secrets should be consumable from pods in volume \[NodeConformance\])).*\[Conformance\]
```

The roadmap names RBAC. No `[Conformance]` test has RBAC in its name; the `[sig-auth]` tests are the closest, and
RBAC is exercised by every test that creates a ServiceAccount with a role.

On a virtual machine of 4 vCPUs and 16 GiB, with the JWKS flag set, all 39 passed every time:

| Run | Time of the tests | From the command to the end |
|---|---|---|
| hydrophone, `--parallel 4`, new cluster, no test image pulled yet | 1 min 44 s | 2 min 41 s |
| hydrophone, `--parallel 4`, images already pulled | 1 min 43 s | 2 min 27 s |
| hydrophone, one at a time | 4 min 26 s to 4 min 52 s | 5 min 12 s to 5 min 37 s |
| Sonobuoy, one at a time | not separated | 5 min 00 s, plus 15 s for `sonobuoy delete` |

Building the cluster took 5 min 21 s, so the job of D13 spends about 8 minutes on the cluster and the subset, after
kind, KubeVirt, and the operator are there. If the job has to be shorter, the first to drop are the ExternalName
test and three of the four Pod network tests. If it may be longer, the next to add are the remaining 18 webhook
tests. #530 keeps the subset as a list in the repository; this record fixes its starting point, not every entry.

### What the JWKS finding asks of the control plane specification

A full run cannot pass while the JWKS URL of the discovery document names an address that the serving certificate
does not cover. The control plane specification has to require that the `jwks_uri` of the discovery document of the
API server names a URL that the serving certificate of CP-013 covers, for example
`https://kubernetes.default.svc.cluster.local/openid/v1/jwks`, next to the issuer of CP-033.

That belongs to the revision of [#512](https://github.com/kkohtaka/kubernetesimal/issues/512), which already
changes how kube-apiserver handles service accounts and is open as
[#536](https://github.com/kkohtaka/kubernetesimal/pull/536). If that revision is merged without it, the next
revision of the same specification, [#513](https://github.com/kkohtaka/kubernetesimal/issues/513), carries it. The
implementation is part of [#515](https://github.com/kkohtaka/kubernetesimal/issues/515). This record changes neither
the specification nor the code.

## Consequences

- The tooling of #530 downloads one pinned binary and runs one command. Its result is the exit code of the command
  and two files, which a workflow uploads.
- The cluster under test runs one Pod of the tool, on a worker, because there is no other node. It costs under
  100 MiB there.
- On a failure, the logs of Pods and nodes are not collected by the tool. #530 collects them.
- A conformance run needs a node pool of at least two nodes. The smoke job of D13 and the scheduled full run both
  create two.
- A full run is expected to pass 462 of 462 only after the JWKS URL is fixed in the control plane. Until then, the one
  failure above is known and has its cause written down here.
- The scheduled full run takes about 2 hours for the tests, plus about 5 to 6 minutes to build the cluster, on a
  virtual machine of 4 vCPUs and 16 GiB, with 6.5 GiB of memory to spare. That is input for ADR 0011.
- If hydrophone stops being maintained, Sonobuoy runs the same image and the same tests. Changing the tool changes
  the tooling of #530, not the cluster or the subset.
