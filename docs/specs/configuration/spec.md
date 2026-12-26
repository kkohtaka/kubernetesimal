---
status: approved
---

# Configuring the operator

## Purpose

Someone who installs or runs the operator needs to know how to change its settings: where its metrics and health
endpoints listen, whether it elects a leader, where it sends traces, and how it logs. Today there are two ways, the
command line and a configuration file of the kind `KubernetesimalConfig`, and the file depends on a package of
controller-runtime that is deprecated and removed in v0.18.0. This specification makes the command line the only
way, so that the dependency can be updated (issue #287) without a configuration format of our own to maintain.

## Scope

- The settings that the operator's binary accepts, and their defaults.
- Leader election, with and without the flag that turns it on.
- What the installation manifests contain for the configuration of the operator. "The manifests" means the same as
  in the [installation specification](../install/spec.md): what `kubectl apply -k config/default` applies, and the
  `install.yaml` of a release.

### Out of scope

- What the settings do beyond what is stated here: tracing is covered by INST-005 and INST-006, and the metrics
  endpoint by INST-007, in the [installation specification](../install/spec.md).
- New settings, except those that another specification adds to CONF-003, as the
  [etcd specification](../etcd/spec.md) adds `--etcd-certificate-validity` (ETCD-190, ETCD-191). The name of the Lease
  stays fixed in the code.
- Running more than one replica of the operator. Leader election is specified so that the one replica takes the
  Lease, not to support several replicas.
- Removing what an earlier installation left behind. The manifests no longer contain the `KubernetesimalConfig`
  CustomResourceDefinition and the operator's ConfigMap, and `kubectl apply` does not delete them from a cluster
  where they exist. They are harmless and can be deleted by hand, see the [plan](plan.md#decisions).

## Background

The operator reads its settings from command-line flags. With `--config`, it also reads a file of the kind
`KubernetesimalConfig`, which embeds the component config of controller-runtime
(`sigs.k8s.io/controller-runtime/pkg/config/v1alpha1`) and adds the addresses of an OpenTelemetry collector. The
manifests mount such a file from a ConfigMap and pass `--config`. Flags that are given win over the file, and a flag's
default also wins over the file for the metrics address, which is why the manifests repeat that setting as a flag.

controller-runtime deprecated the component config and removes it in v0.18.0. Issue #329 weighed keeping a file in
a format of our own against flags only. The owner decided on flags only on 2026-12-10: everything the file can say
today is either already a flag or not used by the manifests. Nothing has been released yet, so the flag and the kind
are removed without a period of deprecation.

## Requirements

### Settings

- **CONF-001**: The operator takes its settings from its command line only. No flag names a file of settings, and
  the operator reads no configuration file, ConfigMap, or custom resource for them. `--kubeconfig` names
  credentials for reaching the API server, not settings, and stays.
- **CONF-002**: When the operator is started with a flag that it does not define, `--config` among them, it exits
  with a non-zero status before it contacts the API server, and its error output names that flag.
- **CONF-003**: The operator accepts exactly the following flags, with these defaults, and no others:

  | Flag | Default |
  |---|---|
  | `--metrics-bind-address` | `:8080` |
  | `--health-probe-bind-address` | `:8081` |
  | `--leader-elect` | `false` |
  | `--otel-collector-address` | empty: no traces over HTTP |
  | `--otel-collector-grpc-address` | empty: no traces over gRPC |
  | `--kubeconfig` | empty: the in-cluster configuration, or the usual kubeconfig out of a cluster |
  | `--zap-devel` | `true` |
  | `--zap-encoder` | unset: the encoder of the mode that `--zap-devel` selects |
  | `--zap-log-level` | unset: the level of the mode that `--zap-devel` selects |
  | `--zap-stacktrace-level` | unset: the level of the mode that `--zap-devel` selects |
  | `--zap-time-encoding` | unset: `epoch` |
  | `--etcd-certificate-validity` | `8760h0m0s`: 365 days, see ETCD-190 and ETCD-191 of the [etcd specification](../etcd/spec.md) |

  `--help` lists them and exits with status zero.

### Leader election

- **CONF-004**: Started with `--leader-elect`, the operator takes the Lease named `b197ccb6.kkohtaka.org` in the
  namespace it runs in, with a holder identity that begins with the name of its Pod. Started without the flag, it
  creates no Lease.
- **CONF-005**: As installed by the manifests, the operator runs with leader election on: once its Deployment is
  available, it holds the Lease of CONF-004 in the namespace `kubernetesimal`.

### Manifests

- **CONF-006**: The manifests contain no CustomResourceDefinition for the kind `KubernetesimalConfig` and no
  ConfigMap. The operator's Deployment mounts no ConfigMap and passes no `--config`.

## API changes

The kind `KubernetesimalConfig` of the group `kubernetesimal.kkohtaka.org/v1alpha1` and its
CustomResourceDefinition `kubernetesimalconfigs.kubernetesimal.kkohtaka.org` are removed. The operator never read
objects of the kind from the API server: the kind only described the format of the file. The removal is recorded in
`docs/api-breaking-changes.md` in the implementation pull request, with what users have to do: nothing, except to
delete the leftover CustomResourceDefinition by hand if they want to.

The command line loses `--config` (CONF-002). No other flag changes.

## Permission changes

None to the operator's permissions. The two ClusterRoles `kubernetesimalconfig_editor_role.yaml` and
`kubernetesimalconfig_viewer_role.yaml` under `config/rbac` are deleted from the repository. They are not part of the
manifests, so nothing that is installed changes.

## Differences from the current behavior

| Requirement | Today |
|---|---|
| CONF-003 | The operator has no flag `--etcd-certificate-validity`. |

The flag `--etcd-certificate-validity` was added to CONF-003 on 2026-12-25 for issue #504, which specified the rotation
of the certificates of the etcd layer, together with the row of the table above. The specification goes back to
`implemented` when issue #505 adds the flag.

## Open questions

None. The owner's decisions are listed in the [plan](plan.md#decisions).
