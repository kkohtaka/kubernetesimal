# 0011. The scheduled full conformance run: a just-in-time runner in a throwaway virtual machine on the local dev machine

- Status: accepted
- Date: 2026-12-23

## Context

M4 of the [roadmap](../roadmap.md) asks for two kinds of Kubernetes conformance runs against a cluster that the
operator created. Every pull request runs a short smoke subset on GitHub-hosted runners, as
[ADR 0003](0003-end-to-end-tests-on-hosted-runners.md) decides for all end-to-end tests. The full suite takes one to
two hours and needs at least two schedulable nodes, which does not fit a hosted runner. It runs on a schedule on the
local dev machine instead, and one exit criterion of M4 is that this scheduled run is green.

The breakdown of M4 ([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)) adopted decision D12: an
ephemeral runner inside a throwaway virtual machine on the local dev machine, registered for one run, used only by a
workflow with the triggers `schedule` and `workflow_dispatch`, and never running the code of a pull request. The
fallback is a timer that runs the suite and reports the result to GitHub. This record checks D12 against what GitHub
offers and says how the run works.

The repository is public and belongs to a personal account, not to an organization.

### What GitHub offers

GitHub's documentation, read on 2026-12-23, says:

- **No runner can be limited to one workflow.** Runner groups restrict which repositories and which workflows may use
  a runner, but they exist only for organizations and enterprises
  ([Runner groups](https://docs.github.com/en/actions/concepts/runners/runner-groups),
  [Managing access to self-hosted runners using groups](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/manage-access)).
  A repository of a personal account can only register runners at the repository level, in the default group. Any
  job of any workflow of the repository whose `runs-on` labels match the runner can take it, including a job of a
  pull request that adds or changes a workflow.
- **Approval of workflows from forks is not a boundary for a self-hosted runner.** A public repository can require
  approval before workflows run on pull requests from forks, for first-time contributors who are new to GitHub, for
  first-time contributors, or for all external contributors
  ([Managing GitHub Actions settings for a repository](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/enabling-features-for-your-repository/managing-github-actions-settings-for-a-repository#controlling-changes-from-forks-to-workflows-in-public-repositories)).
  The first two settings stop requiring approval once a user has had any change merged. The setting does not apply to
  pull requests from branches of the repository itself, or to collaborators. GitHub warns that once a run is approved,
  or its author needs no approval, its code runs automatically on a self-hosted runner.
- **GitHub recommends self-hosted runners only for private repositories**, because a pull request can run code on
  them ([Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners)).
  It also says that destroying a runner after each job does not guarantee that it ran only one job.
- **Just-in-time runners take at most one job.** The REST API creates a configuration for a runner that runs one job
  and is then removed from the repository. The configuration carries the runner's labels and needs a token with
  administration access to the repository; for a fine-grained token that is the "Administration" permission with
  write access
  ([REST API endpoints for self-hosted runners](https://docs.github.com/en/rest/actions/self-hosted-runners#create-configuration-for-a-just-in-time-runner-for-a-repository)).
- **Limits.** A job waits in the queue for a self-hosted runner for at most 24 hours, and runs for at most five days
  ([Actions limits](https://docs.github.com/en/actions/reference/limits)). In a public repository, scheduled workflows
  are disabled after 60 days without activity in the repository
  ([Events that trigger workflows](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule)).
- **Notifications.** A user who turns on notifications for GitHub Actions is notified when a run they triggered
  completes, or only when it fails. For a scheduled workflow that is the user who last changed its cron line
  ([Notifications for workflow runs](https://docs.github.com/en/actions/concepts/workflows-and-actions/notifications-for-workflow-runs)).

### What that means for D12

D12 as written is not safe on its own. Its safety rests on "used only by one workflow", and GitHub cannot enforce
that for this repository. A workflow with a `schedule` trigger needs a runner with fixed labels, and a fixed label
can be named by anyone who can get a workflow run: the owner, a collaborator such as the bot account that opens pull
requests, a pull request from a branch of the repository, or an approved pull request from a fork. Such a job would
wait in the queue for up to 24 hours and could take the runner when it registers, before the scheduled job does.

The parts of D12 that GitHub does support are the throwaway virtual machine and the runner that takes one job. What
is missing is a way to make sure that the one job is the conformance job.

## Options

1. **D12 as written: a fixed label and the triggers `schedule` and `workflow_dispatch`.** The schedule lives in the
   workflow file. Any workflow run that names the label can take the runner, as described above.
2. **D12 with a label that exists for one run, dispatched by a timer on the local dev machine.** The timer starts the
   throwaway virtual machine, registers a just-in-time runner with a random label that it makes for this run, and
   then starts the workflow with `workflow_dispatch`, passing the label as an input. A job-started hook in the virtual
   machine fails any job that is not this workflow, from the default branch, started by `workflow_dispatch`. No
   queued job can name a label that did not exist before, and the hook catches a job that guesses it. The workflow
   has only the trigger `workflow_dispatch`; the schedule moves to the timer.
3. **The fallback of D12: a timer that runs the suite and reports to GitHub, with no runner.** Nothing on GitHub can
   start code on the local dev machine. The timer runs the suite in a throwaway virtual machine and reports the result
   with the API, as a commit status or a check run, and an issue on failure. Logs and the JUnit file have to be
   uploaded by the timer, and the run does not appear as a workflow run.
4. **A third-party hosted runner large enough for the full suite.** No machine of the owner's runs anything, at a
   cost and with another vendor in the build. ADR 0003 keeps it as the fallback for the end-to-end tests.

## Decision

Option 2, chosen by the owner in the pull request of this record. It changes the triggers of D12: the schedule
moves from the workflow file to the timer, and only the checking workflow on hosted runners uses `schedule`. It keeps
what D12 wanted, a run on GitHub with its logs and status there, and replaces the guarantee that GitHub cannot give
with one that does not depend on GitHub's settings.

The other options are rejected:

- Option 1 lets any workflow run that names the fixed label take the runner.
- Option 3, the fallback of D12, is no longer needed as one. It keeps the logs and the result outside of GitHub
  Actions, and the timer would have to upload them and report a status itself.
- Option 4 adds a cost and another vendor for a run that the local dev machine can do.

### Isolation

- Each run gets a new virtual machine on the local dev machine, started from a clean base image and destroyed after
  the run, whatever its result. The cluster under test, kind with KubeVirt as in the end-to-end tests, runs inside it.
  The size of the virtual machine is decided by the measurements of
  [#509](https://github.com/kkohtaka/kubernetesimal/issues/509): _to be filled in after #509_.
- The virtual machine mounts nothing from the local dev machine and holds none of its credentials or keys.
- Its network reaches the internet only. It cannot reach the local network or the services of the local dev machine.
- The runner in it is a just-in-time runner: it is registered for this run, takes one job, and is removed by GitHub.
- Its only label besides `self-hosted` is a random one, made by the timer for this run and never reused.
- A job-started hook of the runner fails the job unless the workflow is the conformance workflow of this repository,
  on the default branch, started by `workflow_dispatch`. A dispatch can name another branch, so the hook checks the
  branch; on the default branch, only a merged change can change what runs.
- One run at a time. The timer does not start a run while another is going.

### Triggers

- The timer on the local dev machine starts a run once a week. Running it now and then by hand is done through the
  timer's command, not from the Actions tab, because the dispatch needs the label of a runner that exists.
- The conformance workflow has the trigger `workflow_dispatch` only, with the label as its input.
- No `pull_request`, `pull_request_target`, `push`, or `schedule` trigger runs a job on the self-hosted runner. The
  smoke subset of pull requests stays on hosted runners.

### What it may read

- **Inside the virtual machine:** the just-in-time configuration, which registers one runner for one job, and the
  `GITHUB_TOKEN` of the job, limited to `contents: read`. The job uses no repository or environment secrets.
- **The registry:** the job pulls public images, among them the node image that this repository publishes to
  `ghcr.io`, without logging in. It pushes nothing.
- **On the local dev machine, outside the virtual machine:** a fine-grained personal access token, or a GitHub App,
  limited to this repository, with "Administration: write" to create the just-in-time configuration and
  "Actions: write" to dispatch the workflow. "Administration" can also change the repository's settings, so the token
  never enters the virtual machine, is readable only by the timer, and expires.

### How a failure reaches someone

- **The run fails:** a second job of the workflow, on a hosted runner and with `issues: write`, opens an issue for the
  failure, or comments on the one already open, with a link to the run. The job on the self-hosted runner never gets
  write access. The owner, who owns the token that dispatches the run, is also notified by GitHub if they turn on
  notifications for failed workflow runs.
- **The run never starts or never finishes:** the local dev machine is off, the virtual machine does not boot, or the
  timer is broken. A small workflow on a hosted runner, with a `schedule` trigger, checks the date of the last
  successful conformance run and opens an issue when it is more than eight days old. A job that waits for a runner is
  cancelled by GitHub after 24 hours, and the conformance job has a timeout of its own, so a stuck run ends as a
  failure.
- The checking workflow is a scheduled workflow, which GitHub disables after 60 days without activity in the
  repository, and then it cannot report anything. While the repository is active that does not happen; after a quiet
  period, the owner re-enables it.

### What the owner sets up

1. In the repository's settings for Actions, approval for running workflows from forks set to "Require approval for
   all external contributors".
2. The token described above, for this repository only, with an expiry, stored on the local dev machine where only
   the timer can read it.
3. On the local dev machine: the timer and its script, which the implementation adds under `hack/`; the clean base
   image of the virtual machine; and the network rule that keeps the virtual machine off the local network.
4. Notifications for failed workflow runs, and watching the issues that the failures open.

The workflow, the script of the timer, the job-started hook, and the checking workflow are tooling for the
conformance tests, built with or after [#530](https://github.com/kkohtaka/kubernetesimal/issues/530).

## Consequences

- No job that a pull request can start runs on the local dev machine. The guarantee comes from a label that exists
  for one run and a check in the virtual machine, not from settings that a personal account does not have.
- The schedule lives on the local dev machine, not in the workflow file. If the machine is off, nothing runs, and the
  checking workflow says so within eight days.
- The token on the local dev machine is powerful. Its loss lets someone change the repository's settings, so it is
  scoped to this repository, expires, and is renewed by the owner.
- Runs cannot be started from the Actions tab. That is a deliberate cost of not having a fixed label.
- The end-to-end tests of pull requests stay on hosted runners, as ADR 0003 decides.
- If the repository moves to an organization, a runner group limited to the conformance workflow becomes possible,
  and this record can be revisited.
