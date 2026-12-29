# Test data of `test/e2e/election`

What the failures of `TestControlPlaneCertificateRotation` of issue #627 logged, for the tests of `Excused`.

- `2026-12-29/`: job 162484387972 of run 52519305751. The `*.journal` files are the lines of the journal of
  `etcd.service` of each member that the test logged then: the lines about the leader, the disk, and TLS (for
  `cp-etcd-67f55b88f7-wmdjh` only the last 40 of 74), and the first lines about slow requests, each cut to 400
  characters, in the order of time. The addresses of the virtual machines are replaced by addresses for
  documentation. `operator.log` is what the operator logged about the certificates of the members.
- `2026-12-28/`: job 161392070061 of run 52191501605. That run did not read the journal of etcd, so the `*.journal`
  files are written from the timeline of the investigation in issue #627: the leader `6n9nc` was lost and `f7ld8`
  elected in raft term 4 at about 00:14:42.3, and the cluster answered no write from 00:14:36.6 at the latest. The
  times at which the other members lost the leader are not known; they are put two seconds after the last answer.
  `operator.log` is what the operator logged about the certificates of the members then.

The `*.failed` files are the failed requests that the test listed: `etcdctl.failed` those of the client of ETCD-195
(the addresses of the Service and of the Pod replaced by names), `creation.failed` the one of the client of CP-024.
The requests that succeeded were not listed; the tests take every other second to have succeeded.

`2026-12-29-quiet/journals.txt` is what the SSH client printed when a local run of `TestControlPlaneCertificateRotation`
in which no request failed read the whole journal of `etcd.service` of the three members, as `readJournals` of
`test/e2e` does, with the addresses of the virtual machines replaced by addresses for documentation. Its slow
requests name the key `/registry/clusterrolebindings/kubeadm:node-autoapprove-certificate-rotation`.
