# 0022. Stopping etcd before its member is removed

- Status: accepted
- Date: 2026-12-30

## Context

[ADR 0010](0010-what-replaces-etcdadm.md) decided how members are added and removed without etcdadm. For the removal
it says: "the operator hands over leadership and removes the member through the API, and then deletes the virtual
machine. Nothing is run in the guest to leave the cluster." What it took away was `etcdadm reset`, a best effort
that ran right before the virtual machine was deleted and achieved nothing that the deletion does not.

The investigation of issue #838 found that this order fails requests of the API server that uses the cluster. The
API server has one connection to etcd for each resource, through the cluster Service, and each connection ends at
one member. A member that is taken out of the member list while it holds such connections answers the writes on
them with an error for about a second (`raft: stopped`), and then ends with requests in flight. The etcd client of
the API server does not send a write again, and the API server passes the error on. Patches failed at 9 of 20
removals. The specification of etcd clusters promises that none fails (ETCD-210).

When etcd is stopped in the member before it is removed, etcd closes the connections of its clients in order, and
the clients connect to another member through the Service, which no longer lists the member. In nine removals with
an experiment that did so, no request failed at the five that removed a follower. The four that removed the leader
failed requests only while the leadership moved, which is a matter of its own (ETCD-239, ETCD-241).

The owner decided on 2026-12-30 that the fix ends the connections of a member before it is removed. Two ways to do
that are known, and they contradict different earlier decisions.

## Options

1. **A command in the guest (A).** The operator stops the unit `etcd.service` over SSH, removes the member through
   the API, and then deletes the virtual machine. The order of the removal and the deletion stays (ETCD-052). It
   contradicts the last sentence that is quoted above, and ETCD-154. The removal comes to depend on the SSH access
   to the member, which needs a time limit and a path without it (ETCD-053). It was tried. It can be taken back:
   the etcd of a member that was stopped can start again, and does so by itself after two minutes (ETCD-247), with
   no help from the operator, KubeVirt, or the Kubernetes cluster.
2. **Shutting the virtual machine down (A2).** The operator deletes the VirtualMachineInstance, which makes KubeVirt
   ask the guest to shut down and stop it after the grace period, which the operator does not set today, and
   removes the member through the API once the machine is gone. Nothing is run in the guest, so ADR 0010 and
   ETCD-154 stay. It turns ETCD-052 around: the virtual machine is deleted while the member is in the member
   list. It was not tried: whether the guest stops etcd in order before its network goes, in both reference
   images, is not known, and when
   it does not within the grace period, the member is killed with requests in flight, which is the failure that is
   to be avoided. It cannot be taken back: when the cluster loses its quorum between the deletion and the removal,
   the member comes back only when the operator and KubeVirt create its virtual machine again from its data disk,
   and in a management cluster that runs on itself (#403) both need the cluster that has just lost its quorum. It
   also takes longer, by the shutdown of the guest and the end of its Pod.
3. **Neither**, and the addresses of all members for the API server, or a known limitation. The owner decided
   on 2026-12-30 against the first, and for the second only for the release that closes M5.

## Decision

A command in the guest, as the owner decided on 2026-12-30. ADR 0010 stands except for one sentence: something is run
in the guest before a member leaves the cluster, namely the command that stops its etcd. The member still leaves the
cluster only through the API, the operator still runs nothing in the guest when the whole cluster is deleted, and
nothing of etcdadm comes back.

The command is not needed for the cluster to stay correct. When it cannot be run, the member is removed as before
(ETCD-245, ETCD-246), and what is lost is what ETCD-210 promises to the clients of the API server.

## Consequences

- ETCD-154 and ETCD-163 are revised, and ETCD-244 to ETCD-247 say when the command is run and what happens when it
  cannot be.
- A removal takes some seconds longer, and for that time the cluster has a member that does not vote. A cluster of
  three members tolerates no other failure then. ETCD-247 bounds the time.
- With one or two voting members nothing is stopped, because the members that are left would be no quorum, and
  nothing is promised to the clients.
- The script that stops etcd is one more thing that the operator sends to a guest, and has to work in every image
  that the requirements on an image allow: it needs `systemctl` and `systemd-run`.
- ADR 0010 keeps its status. The rules of the records know only a record that is superseded as a whole; this record
  names the one sentence instead.
