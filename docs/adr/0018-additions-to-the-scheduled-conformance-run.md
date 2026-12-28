# 0018. Additions to the scheduled full conformance run of ADR 0011

- Status: accepted
- Date: 2026-12-28

## Context

[ADR 0011](0011-scheduled-conformance-run-on-a-self-hosted-runner.md) decides how the full conformance suite runs on
a schedule: a timer on the local dev machine registers a just-in-time runner in a throwaway virtual machine, with a
label made up for one run, and dispatches the conformance workflow with that label. Its decision stands.

An accepted record is not edited. On 2026-12-28 the owner decided additions to it on
[#532](https://github.com/kkohtaka/kubernetesimal/issues/532), and the design of the runner and of the workflow
settled points that ADR 0011 left open or put differently. This record writes them down. What it does not mention is
as ADR 0011 says.

## Options

Each point below names what ADR 0011 allowed or said, and what was chosen instead. The alternatives were weighed on
#532 and in the design of the workflow; no option outside them was considered.

## Decision

### Decided by the owner on #532

1. **The timer and the scripts that start the runner live in a private repository of the owner, not under `hack/`.**
   They run with a credential that can administer this repository, and `main` takes changes that no person has read.
   A change to them here would reach the credential with nobody having read it. This replaces "which the
   implementation adds under `hack/`" in what the owner sets up.
2. **The credential is a GitHub App of its own, installed only on this repository.** ADR 0011 allowed a fine-grained
   personal access token or a GitHub App; the permissions are those of ADR 0011.
3. **The run starts once a week, in the night to Wednesday (JST).** When it cannot start, for example because no
   virtual machine is free, the timer tries again in the next night.
4. **The run shares the slots for virtual machines of the local dev machine with other work**, and waits for a free
   one.

### Settled by the design since then

5. **The runner has one label, the random one, and not `self-hosted`.** ADR 0011 gave it the random label besides
   `self-hosted`. Without `self-hosted`, a job of any workflow that waits for any self-hosted runner never matches
   it, and the conformance job names the label alone. The Go tests of `hack/conformance`, which `make test` runs,
   check the workflows of the repository: no workflow names a `self-hosted` runner; only `conformance.yaml` has a
   `runs-on` that comes from an input; and `conformance.yaml` has `workflow_dispatch` as its only trigger, the one
   input `runner-label`, a required string, and a job with the ID `conformance`.
6. **The virtual machine has 4 vCPUs and 16 GiB.** This fills in the size that ADR 0011 left to
   [#509](https://github.com/kkohtaka/kubernetesimal/issues/509): on that size, the full suite ran with 6.5 GiB of
   memory to spare ([ADR 0012](0012-conformance-tests-run-with-hydrophone.md)).
7. **The job-started hook of the runner also compares the ID of the run.** The timer knows the ID of the run that it
   dispatched, and the hook fails a job of any other run, besides the checks of ADR 0011 on the workflow, the branch,
   and the event. A run that someone else dispatches, even of this workflow on `main` with a label that was guessed,
   is refused.
8. **A run is never rerun.** The just-in-time runner is gone after its one job, so a rerun would find no runner. The
   next run of the timer takes its place.
9. **The time limits.** The conformance job has a timeout of 270 minutes, and the timer cancels a run that is not over
   five hours after it dispatched it, so that a run never blocks the next one.
10. **The denylist of the results comes from the runner.** The runner sets `E2E_CONFORMANCE_DENYLIST`, the path of a
    file with one string a line that the published results must not contain (`hack/conformance/run.sh`), in the
    environment of the job. The workflow neither sets nor prints it, so the strings never appear in this repository
    or in a log.
11. **The job runs as a user with Docker and `/dev/kvm`, without `sudo`.** No step of the conformance job may need
    `sudo`, which the hosted runners of the end-to-end tests have.

## Consequences

- Nothing in this repository can change what the timer runs or what the credential does: changing them needs the
  owner, in the private repository.
- The workflow `conformance.yaml` has a fixed contract with the timer: its file name, its only trigger, its one input,
  the ID of its job, and its timeout. The tests of `hack/conformance` hold the parts of it that keep the runner safe.
- The run starts on a fixed night of the week, and a night without a free virtual machine moves it by one day, which
  the eight days of the checking workflow of ADR 0011 allow for.
- The workflow that reports when no run has succeeded for eight days comes after the first green run.
