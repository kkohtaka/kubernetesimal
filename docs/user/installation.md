# Installing the operator

This page says what the operator needs from the Kubernetes cluster it runs in, and how to install it, configure it,
upgrade it to a newer release, and uninstall it. The cluster the operator runs in is called the **management cluster**
here. The clusters that the operator builds run in virtual machines and Pods of that cluster. When something does not
work, see [Troubleshooting](troubleshooting.md).

> [!NOTE]
> The latest release, [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0), has etcd clusters (`Etcd`), control planes (`ControlPlane`), node pools
> (`NodePool`), and whole clusters (`Cluster`). The first release,
> [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0), had etcd clusters only. The steps on this
> page are the same for both. Where v0.1.0 is different, the page says so.

## What the operator needs

The operator itself needs only Kubernetes and [KubeVirt](https://kubevirt.io). It does not need cert-manager, and
all of its images can be pulled without credentials. The clusters that it builds need more from the management
cluster.

### Kubernetes and KubeVirt

- **Kubernetes.** The operator is tested on Kubernetes `v1.37.0`.
- **KubeVirt.** The operator is tested with KubeVirt `v1.10.0`. Install it before the operator, and check that it
  is available:

  ```sh
  kubectl -n kubevirt wait kubevirt kubevirt --for=condition=Available --timeout=15m
  ```

- **Hardware virtualization.** The nodes of the management cluster run the virtual machines with KVM, so they need
  `/dev/kvm`. When the nodes are virtual machines themselves, as in most clouds, they need nested virtualization.
  KubeVirt can emulate a CPU instead, but that is too slow for the operator, and it is not tested.

### The network plugin

The operator attaches its virtual machines to the Pod network with the bridge binding of KubeVirt. The network
plugin of the management cluster has to deliver traffic between Pods and such virtual machines. Not every plugin
does:

- **Calico** does. The operator is tested with Calico `v3.33.1`.
- **kindnet**, the default plugin of kind, does not. The operator cannot reach its virtual machines on it.

[ADR 0003](../adr/0003-end-to-end-tests-on-hosted-runners.md) explains why. Other plugins are not tested.

### Resources

- Every virtual machine requests 2 GiB of memory, and has the one virtual CPU that KubeVirt gives by default, unless
  `spec.virtualMachine` of an `Etcd` object gives its members another size. An etcd cluster of three members needs
  6 GiB, and every node of a node pool needs 2 GiB more. A change of the size of the etcd members needs room for one
  more member of the new size while the members are replaced.
- Each replica of the API server of a workload cluster needs about four times the size of its etcd database in
  memory, and a member of 2 GiB serves a database of about 500 MB at most. See
  [How much data an etcd cluster holds](concepts.md#how-much-data-an-etcd-cluster-holds).
- The operator requests 64 MiB of memory and is limited to 256 MiB. See
  [Resources of the operator](#resources-of-the-operator) to change that.

### Storage

- The virtual machines boot from a disk image that you choose. You give it either as a containerDisk, a container
  image that the nodes pull, or as a PersistentVolumeClaim that holds the image. v0.1.0 takes only a
  PersistentVolumeClaim, see [v0.1.0 and boot images](#v010-and-boot-images). The operator does not import images
  into PersistentVolumeClaims: use a tool such as the
  [Containerized Data Importer](https://github.com/kubevirt/containerized-data-importer) of KubeVirt for that.
- Optionally, etcd members keep their data on a volume of their own instead of the boot disk (`spec.dataDisk` of an
  `Etcd` object). That needs a storage class that provisions `ReadWriteOnce` volumes, or a default storage class.
  Not in v0.1.0.

The boot image of etcd members has to meet the
[requirements on an image](../specs/etcd/spec.md#requirements-on-an-image), and the node image of a node pool
[the contract of a node image](../specs/nodepool/spec.md#the-contract-of-a-node-image).

### Access to the internet

- The nodes of the management cluster pull the operator image from `ghcr.io`, and the images of control planes from
  `registry.k8s.io`.
- The virtual machines of etcd members download etcd from `github.com`, unless their image already contains it.

### Address ranges

The Service range and the Pod range of a control plane must overlap neither each other nor the Services, the Pods,
and the nodes of the management cluster. A workload cluster whose ranges overlap does not work.

The specifications list every precondition in full:
[etcd clusters](../specs/etcd/spec.md#what-an-etcd-cluster-needs-from-its-environment),
[control planes](../specs/controlplane/spec.md#what-a-control-plane-needs-from-its-environment), and
[node pools](../specs/nodepool/spec.md#what-a-node-pool-needs-from-its-environment).

### On your machine

`kubectl`, with a kubeconfig that may create cluster-wide objects in the management cluster:
CustomResourceDefinitions, ClusterRoles, and ClusterRoleBindings. The commands on this page work on Linux and macOS.

## Install the operator

Every release publishes the manifests that install it as the file `install.yaml` of the release. Choose the release,
apply its manifests, and wait until the operator is available. This usually takes less than a minute.

```sh
VERSION=v0.2.0
kubectl apply -f "https://github.com/kkohtaka/kubernetesimal/releases/download/${VERSION}/install.yaml"
kubectl -n kubernetesimal wait deployment kubernetesimal-controller-manager --for=condition=Available --timeout=5m
```

The manifests create:

- the namespace `kubernetesimal`,
- the CustomResourceDefinitions of the group `kubernetesimal.kkohtaka.org`,
- the ServiceAccount, the Role, the ClusterRole, and their bindings that the operator runs with,
- the Deployment `kubernetesimal-controller-manager`, with one replica of the image
  `ghcr.io/kkohtaka/kubernetesimal/kubernetesimal` with the tag of the release.

Applying the manifests again changes nothing.

Check which kinds the cluster now has:

```sh
kubectl api-resources --api-group kubernetesimal.kkohtaka.org
```

The kinds that you create are `Cluster`, or its parts `Etcd`, `ControlPlane`, and `NodePool`; v0.1.0 has `Etcd`
only. The operator creates
the others itself. The [API reference](api-reference.md) lists their fields as the `main` branch has them.

### v0.1.0 and boot images

An `Etcd` object of v0.1.0 names its boot image only as a PersistentVolumeClaim, in
`spec.imagePersistentVolumeClaimRef`. v0.2.0 replaces that field with `spec.bootImage`, which takes a
PersistentVolumeClaim or a containerDisk, and requires it. It no longer has `spec.imagePersistentVolumeClaimRef` at all.

Upgrades are guaranteed only from v0.2.0 on. If you upgrade from v0.1.0 all the same, do this for
every `Etcd` object that you keep:

1. **Before the upgrade**, write down the name of its claim. After the upgrade the API server no longer shows the
   field, and nothing else in the `Etcd` object names the claim:

   ```sh
   kubectl get etcd --all-namespaces \
     -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,CLAIM:.spec.imagePersistentVolumeClaimRef.name
   ```

2. **After the upgrade**, the object has no boot image. The operator keeps its members and their virtual machines as
   they are, and records an event `BootImageMissing` on the object every 30 minutes, but applies no change of its
   specification: the API server rejects a change of `spec` until `spec.bootImage` is set. Set it to the claim that
   you wrote down:

   ```sh
   kubectl -n <namespace> patch etcd <name> --type merge \
     -p '{"spec":{"bootImage":{"persistentVolumeClaim":{"name":"<claim>"}}}}'
   ```

   This replaces no member and creates no virtual machine again. A claim with another name, or a containerDisk,
   replaces every member one at a time, as any change of the boot image does.

Change your manifests of `Etcd` objects in the same way: a manifest with `spec.imagePersistentVolumeClaimRef` and
without `spec.bootImage` is rejected.

v0.1.0 also logs in to the virtual machines as the user `fedora`, so it needs an image that has that user, such as a
Fedora cloud image. With an image that does not have it, such as the Ubuntu image that later versions are tested
with, the members of the etcd cluster are never set up: the `EtcdNode` objects stay in the phase `Creating`, and
their condition `Provisioned` says that SSH could not authenticate. From v0.2.0 on, the operator creates a
user of its own in every virtual machine and works with images of other distributions.

## Configure the operator

The operator takes its settings from its command line only. The manifests start it with these flags:

```text
--leader-elect
--metrics-bind-address=127.0.0.1:8080
```

These are all the flags, with the values that apply when a flag is not given:

| Flag | Default | What it does |
|---|---|---|
| `--leader-elect` | `false`, `true` in the manifests | Takes the Lease `b197ccb6.kkohtaka.org` in the namespace `kubernetesimal` before working. |
| `--metrics-bind-address` | `:8080`, `127.0.0.1:8080` in the manifests | Where the metrics endpoint listens. The manifests keep it inside the Pod. |
| `--health-probe-bind-address` | `:8081` | Where the endpoints `/healthz` and `/readyz` listen. The probes of the Deployment use port 8081. |
| `--otel-collector-address` | empty | Sends traces over HTTP, without TLS, to the OpenTelemetry collector at this `host:port`. |
| `--otel-collector-grpc-address` | empty | Sends traces over gRPC, without TLS, to the OpenTelemetry collector at this `host:port`. |
| `--etcd-certificate-validity` | `8760h0m0s` (365 days) | How long the certificates of etcd clusters are valid. They are replaced once less than a third is left. At least `10m`. Not in v0.1.0. |
| `--zap-devel` | `true` | Logs as text at the level `debug`. With `false`, logs as JSON at the level `info`. |
| `--zap-encoder` | the one of `--zap-devel` | `json` or `console`. |
| `--zap-log-level` | the one of `--zap-devel` | `debug`, `info`, `error`, `panic`, or a number greater than 0: higher numbers log more. |
| `--zap-stacktrace-level` | the one of `--zap-devel` | From which level a log entry has a stack trace: `info`, `error`, or `panic`. |
| `--zap-time-encoding` | `epoch` | `epoch`, `millis`, `nano`, `iso8601`, `rfc3339`, or `rfc3339nano`. |
| `--kubeconfig` | empty | The credentials for the API server. In a Pod, the operator uses those of its ServiceAccount. |

The operator stops at once when it is given a flag that it does not know.

As installed, the operator sends no traces. Its metrics are not exposed: another Pod cannot read them.

### Change a flag

Make the change in a [kustomization](https://kubectl.docs.kubernetes.io/references/kustomize/) on top of the
manifests of the release, so that it is kept when you apply them again. A change made with `kubectl edit` or
`kubectl patch` is undone the next time you apply the manifests of a release.

For example, to log as JSON and to send traces to a collector:

```sh
mkdir kubernetesimal
cat > kubernetesimal/kustomization.yaml <<'EOF'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- https://github.com/kkohtaka/kubernetesimal/releases/download/v0.2.0/install.yaml
patches:
- target:
    kind: Deployment
    name: kubernetesimal-controller-manager
  patch: |-
    - op: add
      path: /spec/template/spec/containers/0/args/-
      value: --zap-devel=false
    - op: add
      path: /spec/template/spec/containers/0/args/-
      value: --otel-collector-grpc-address=otel-collector.monitoring.svc:4317
EOF
kubectl apply -k kubernetesimal
kubectl -n kubernetesimal rollout status deployment kubernetesimal-controller-manager --timeout=5m
```

Replace `otel-collector.monitoring.svc:4317` with the address of your collector. From then on, use
`kubectl apply -k kubernetesimal` instead of applying `install.yaml` directly, and change the version in
`kustomization.yaml` to [upgrade](#upgrade-the-operator) to a newer release.

### Resources of the operator

The limits of the operator come from a measurement with etcd clusters of up to three members. The operator keeps
every Secret and Service of the management cluster in memory, so raise the memory limit when the cluster holds many
of them. Add a patch like this one to the list `patches` of the kustomization above:

```yaml
- target:
    kind: Deployment
    name: kubernetesimal-controller-manager
  patch: |-
    - op: replace
      path: /spec/template/spec/containers/0/resources/limits/memory
      value: 512Mi
```

Run one replica of the operator only. More than one is not supported.

## Upgrade the operator

An upgrade replaces the operator by a newer release and keeps the clusters that it built running: no virtual machine
is created again, your workloads keep running, and the API servers keep answering. This section says which upgrades
are guaranteed, what an upgrade restarts, how to upgrade, and how to see that the upgrade is over. The
[specification of upgrades](../specs/upgrade/spec.md) states all of it as requirements. Every change of the project
is tested with an upgrade: the test installs the previous release, creates a `Cluster` from its sample, applies the
manifests of the change, and checks that the cluster is kept as this section says.

### Which upgrades are guaranteed

Upgrades are guaranteed from [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0) on, one minor
release at a time:

- from the latest patch release of a minor release to any release of the next minor release, such as from the latest
  `v0.2.x` to `v0.3.0`, or
- from a patch release to a later patch release of the same minor release, such as from `v0.2.0` to `v0.2.1`.

On an older patch release, upgrade to the latest patch release of its minor release first. To go further than the
next minor release, upgrade one minor release at a time, and wait until each upgrade
[is over](#see-that-the-upgrade-is-over) before you start the next.

Do not skip a minor release, and do not go back to an older release. Neither is supported, and the operator does not
detect either: what then happens is not specified, and it can replace machines. After going back, the API server of a
control plane that a release with the encryption of the data in etcd created cannot read what it encrypted, and
upgrading again does not repair that yet.

The guarantee holds for `Cluster` objects, and for `Etcd`, `ControlPlane`, and `NodePool` objects that you created
without a `Cluster`, in a management cluster that works. It does not cover:

- **An upgrade from v0.1.0.** The [specification of etcd clusters](../specs/etcd/spec.md#the-login-user) still
  requires that the members that v0.1.0 created are kept: none is replaced, removed, or created again because of the
  upgrade (ETCD-123 and ETCD-160). They keep relying on the user `fedora` of their image until they are replaced, for
  example by a change of `spec.version`. [v0.1.0 and boot images](#v010-and-boot-images) says what you have to do.
- **Upgrading the management cluster or KubeVirt** at the same time as the operator.
- **More than one replica of the operator.**

### What an upgrade restarts

For a cluster that was [settled](#before-you-upgrade) when the upgrade began:

- **Kept:** every virtual machine (none is deleted, created, restarted, or migrated), every member of etcd, every node
  and its `Node` object, and every Pod of your workloads, which keeps its UID and counts no restart. No node is
  cordoned or drained. The `spec` of your objects and the Kubernetes version of your clusters stay as they are. The
  endpoint of a control plane and its Secrets stay too, apart from certificates that become due: a kubeconfig that
  you read before the upgrade works after it, and a service account token that was issued before is still accepted.
- **Replaced only when the new release changes them:**
  - The Pods of the control plane: the API server, the controller manager, and the scheduler. They are replaced once,
    one at a time, and an old Pod stops only after the new Pod that takes its place is ready. The API server answers
    every request on a new connection while this happens, and `Available` of the `ControlPlane` and the `Cluster`
    objects stays `True`.
  - The add-ons in the workload cluster: kube-proxy, CoreDNS, the agents of the tunnel, and Cilium where the operator
    installs it. They are replaced one node at a time, also when only their configuration changed. An add-on with
    more than one replica keeps a ready Pod throughout.
  - Certificates whose validity the new release changes. They are replaced at once, on all members of an etcd cluster
    together, without a restart of etcd or of the API server.
  - Objects that the new release no longer writes. The operator deletes them, except Secrets and
    PersistentVolumeClaims, which it leaves behind for you to delete by hand.

  The release notes of the new release say which of these it does. A release that replaces the Cilium agents also
  says there what that means for NetworkPolicies, and what you have to do before the upgrade. The notes are written
  from [What an upgrade of the operator does to a cluster](../upgrade-effects.md), a record that a test keeps true
  for every change; its section "Unreleased" says what the upgrade to the next release does so far.
- **Reached only by a later change of yours:** what a release changes in the way a virtual machine is set up reaches
  a machine only when a change of yours replaces it: the members of etcd by a change that replaces every member, such
  as one of `spec.version` or `spec.bootImage` of the `Etcd` object or of `spec.etcd` of the `Cluster` object, and
  the nodes by a change of the image of their pool. Until then the operator scales, repairs, and deletes the
  machines as the previous release set them up.

What you can notice all the same:

- **Open connections to an API server are closed** when its Pods are replaced. A watch, `kubectl exec`,
  `kubectl logs -f`, and `kubectl port-forward` end, and you start them again. kubelets, controllers, and `kubectl`
  connect again by themselves where they can.
- **Calls through the tunnel can fail for a short time** while the Pods of the API server are replaced: logs, `exec`,
  webhooks, and aggregated APIs of the workload cluster, because the agents of the tunnel connect to the new Pods
  first.
- **For up to a minute no operator acts**, between the stop of the old Pod and the time at which the new Pod takes over
  (16 to 21 seconds in the experiments of the project). The clusters keep working in that time, and nothing of them
  is changed or repaired. A change that you make in that time is carried out by the new operator.

### Before you upgrade

1. Read the release notes of the new release, on the
   [releases page](https://github.com/kkohtaka/kubernetesimal/releases), and the
   [backward-incompatible API changes](../api-breaking-changes.md). Do what they ask you to do before the upgrade.
2. Check that every cluster is settled: `Ready` of its `Cluster` object is `True`, or, without a `Cluster` object,
   `Ready` of its `Etcd` and `NodePool` objects and `Available` of its `ControlPlane` object are `True`, and the column
   `READY` of the `ControlPlane` object equals `REPLICAS`:

   ```sh
   kubectl get clusters,etcds,controlplanes,nodepools --all-namespaces
   ```

   That the API servers keep answering, and the times below, are guaranteed for a settled cluster. A cluster that is
   being changed when the upgrade begins, for example while it scales or replaces members or nodes, is carried on to
   the end of its change by the new operator, without a virtual machine that the change does not create or delete,
   and nothing more is guaranteed for it.
3. Write down the conditions of your objects, one line for each, to compare them after the upgrade:

   ```sh
   kubectl get clusters,etcds,controlplanes,nodepools --all-namespaces -o go-template='{{range .items}}{{$o := .}}{{range .status.conditions}}{{$o.kind}} {{$o.metadata.namespace}}/{{$o.metadata.name}} {{.type}}={{.status}}{{"\n"}}{{end}}{{end}}' | sort > conditions-before.txt
   ```

Do not change the Kubernetes version of a cluster until the upgrade is over. Changing the Kubernetes version is a step
of its own: see [Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md). Do not change the version of
etcd either: see [Updating the version of etcd](updating-etcd.md), which also says why the operator is upgraded first.

### Upgrade

Apply the manifests of the new release, and wait until the operator is available. This takes at most five minutes.

```sh
VERSION=v0.3.0   # the new release
kubectl apply -f "https://github.com/kkohtaka/kubernetesimal/releases/download/${VERSION}/install.yaml"
kubectl -n kubernetesimal rollout status deployment kubernetesimal-controller-manager --timeout=5m
```

With a kustomization, change the version in its `resources` and run `kubectl apply -k kubernetesimal` instead.

`kubectl apply` does not delete what a newer release no longer contains in its manifests. The release notes say when
something is left behind and can be deleted by hand.

### See that the upgrade is over

The upgrade is over when both of these hold:

1. The only Pod of the operator is ready and runs the image of the new release, and no Pod of the previous release is
   left, not even one that is being deleted:

   ```sh
   kubectl -n kubernetesimal get pods -o 'custom-columns=NAME:.metadata.name,IMAGE:.spec.containers[0].image,READY:.status.conditions[?(@.type=="Ready")].status,DELETING:.metadata.deletionTimestamp'
   ```

2. Every object has the conditions again that it had before the upgrade, with the same statuses. Write them down
   again as in step 3 [before you upgrade](#before-you-upgrade), and list the lines of before that are not there
   now. The upgrade is over when the list is empty:

   ```sh
   kubectl get clusters,etcds,controlplanes,nodepools --all-namespaces -o go-template='{{range .items}}{{$o := .}}{{range .status.conditions}}{{$o.kind}} {{$o.metadata.namespace}}/{{$o.metadata.name}} {{.type}}={{.status}}{{"\n"}}{{end}}{{end}}' | sort > conditions-after.txt
   comm -23 conditions-before.txt conditions-after.txt
   ```

   A condition that the new release adds to an object does not count, whatever its status. With `Cluster` objects
   you can also wait for them:

   ```sh
   kubectl wait clusters --all --all-namespaces --for=condition=Ready --timeout=15m
   ```

This takes at most ten minutes after you applied the manifests, or 15 minutes for a cluster of up to ten nodes when the
release replaces add-ons. A cluster of more nodes takes longer in proportion, because the add-ons are replaced one
node at a time. If the upgrade is not over by then, see [Troubleshooting](troubleshooting.md), and do not go back to
the previous release: going back is not supported.

### What is not guaranteed

The project is before version 1.0, and the API is `v1alpha1`:

- **A release can change the API.** The objects that exist are read and kept by the new release, but while the
  version is below 1.0.0, a new minor release may require that you change your manifests. Its release notes and the
  [backward-incompatible API changes](../api-breaking-changes.md) say so.
- **Going back to an older release is not supported.** An older operator does not know the fields and the objects that
  a newer one wrote.

## Uninstall the operator

Uninstall in this order: first the objects, while the operator still runs, then the operator. The operator has to
run to delete the virtual machines, Secrets, and volumes of an object.

> [!WARNING]
> Deleting an `Etcd` object deletes its etcd cluster and its data, and deleting a `ControlPlane` object stops the
> workload cluster of that control plane. Nothing of them can be brought back.

1. If you created `Cluster` objects, delete them first, and wait
   until they are gone. A `Cluster` object is gone only after its parts:

   ```sh
   kubectl delete clusters --all --all-namespaces --wait --timeout=30m
   ```

   Then delete every object of the kinds that you created, in all namespaces, and wait until they are gone:

   ```sh
   kubectl delete nodepools,controlplanes,etcds --all --all-namespaces --wait --timeout=30m
   ```

   The command also works with v0.1.0, which has no node pools and no control planes. If your kubectl stops because
   the server does not have the resource type `nodepools`, delete the etcd clusters alone:

   ```sh
   kubectl delete etcds --all --all-namespaces --wait --timeout=30m
   ```

2. Delete the manifests of the release that you installed:

   ```sh
   VERSION=v0.2.0   # the installed release
   kubectl delete -f "https://github.com/kkohtaka/kubernetesimal/releases/download/${VERSION}/install.yaml"
   ```

   With a kustomization, run `kubectl delete -k kubernetesimal` instead.

This deletes the namespace `kubernetesimal`, the CustomResourceDefinitions, and the cluster-wide roles. What you
created yourself stays: the namespaces of your objects, the Secrets with login passwords, and the
PersistentVolumeClaims of boot images.

### If you deleted the manifests first

When the manifests are deleted while objects still exist, the operator is gone before it has deleted them. The
command of step 2 does not finish, and the objects stay in the phase `Deleting`, with their virtual machines still
running. To finish:

1. Stop the command, and apply the manifests of the same release again. The operator starts, and deletes the objects
   that are being deleted.
2. Wait until no such object is left. The command below then reports `No resources found`, or that the server does
   not have the resource type. From v0.2.0 on, check `clusters`, `nodepools`, and `controlplanes` in the same way.

   ```sh
   kubectl get etcds --all-namespaces
   ```

3. Delete the manifests again, as in step 2 above.
