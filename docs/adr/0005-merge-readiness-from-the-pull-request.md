# 0005. Merge readiness from the state of the pull request

- Status: proposed
- Date: 2026-11-29

## Context

[ADR 0001](0001-specification-driven-development.md) moved human review from implementation code to specifications
and evidence. An agent reviews every pull request against the specification
(`.github/workflows/claude-review.yaml`), and, in the words of [`docs/specs`](../specs/README.md), "the owner reads
that review and the traceability table". The workflow calls the review "advice for the human who merges. It does
not approve or block."

That is all that is written down. Nothing says who answers a finding of the review, where the answer goes, when the
change is reviewed again, which outcome of the review allows a merge, or who decides about a claim that the review
calls weak.

In the pull requests of M1, #313 to #320, a loop took shape that is written nowhere:

1. The agent that wrote the change pushes it.
2. The owner approves the run of the review. [#319](https://github.com/kkohtaka/kubernetesimal/pull/319) has
   removed this step.
3. The review comments on the pull request.
4. The owner asks the agent, in its session, to read the review.
5. The agent fixes what it agrees with, explains the rest in the session, and pushes again.

The owner could not tell from the pull request whether it was ready to merge, and asked the session every time.
What the pull requests show:

| Pull request | Runs of the review | Findings posted inline | Last verdict |
|---|---|---|---|
| #315 | 4 | 10 | Evidence has gaps |
| #317 | 2 | 1 | Evidence has gaps |
| #318 | 1 | 4 | Evidence has gaps |
| #320 | 3 | 3 | Evidence has gaps |

All of them were merged, and all of them were right to be. The pull requests do not show that:

- **The check of the review passes whatever the verdict is.** Every run above concluded with success. The verdict
  is only in the text of a comment.
- **The summary of the review says nothing about which commit it judged, and is sometimes stale.** After the fourth
  run on #315 and the second on #317, the summary still described the commit before. Why the runs did not update it
  is not known.
- **The answers to the findings are not on the pull request.** No thread was answered or resolved. The answers were
  in the session, and in a section "After the review" that the agent added to the description.
- **One verdict mixes two kinds of finding.** "Evidence has gaps" covered gaps that the agent closed in the next
  push, and questions that only the owner could settle: whether ETCD-023 may be verified through the cloud-init
  data, and whether the tests of `ssh.Runner` may claim ETCD-081. The pull request does not say which kind is left.
- **The review finds something new on every run.** The third run on #315 raised a finding about ETCD-043 on code
  that the earlier runs had already judged. A review that is required to pass, and that may raise anything at any
  time, would never let a pull request through.
- **Only three checks are required**: "Run tests", "Run linters", and "Build a Docker image". The end-to-end tests
  and the review can fail, and GitHub still offers the merge.
- **Nothing kept a pull request from being merged while findings were open.** #318 was merged before its findings
  were answered, and the answers became #320.

## Options

1. **Leave it as it is.** The owner keeps asking the session. Every pull request costs a conversation, and the state
   of the pull request means nothing on its own.
2. **Make the verdict of the review a required check, and nothing else.** The pull request would show whether the
   review is satisfied, but there is no way to answer a finding other than to change the code, no way for the owner
   to overrule the review, and, because the review finds something new on every run, no end.
3. **Settle every finding on the pull request, one review thread each, and let the state of the threads and the
   checks decide.** Every finding is a thread. The author answers it in the thread. The review settles the threads
   it can on its next run, and the owner settles the rest. GitHub refuses the merge while a thread is open. The
   check of the review fails while a thread waits for the author. Needs changes to the workflow of the review, to
   the rules of the repository, and to the instructions of the author.
4. **Option 3, with an agent in CI as the author.** A workflow answers the findings and pushes fixes without a
   session. Removes the session from the loop entirely, but puts an agent that writes code into a job that holds a
   token, and lets the review and the fixes loop with nobody watching.

## Decision

Option 3. A pull request is ready to merge when **every required check passes and no conversation is open**. The
owner can see both on the pull request, and still reviews the specification, the API, the permissions, and the
guardrails, as ADR 0001 says. The summary of the review keeps pointing at those.

### Findings are threads

- The review posts every finding as an inline comment, which starts a thread. A finding that concerns no particular
  line goes on the line closest to it, such as the requirement in the specification or the claim in the test.
- The summary lists the findings, but a finding that is only in the summary does not count.

### The author answers every thread

The author is whoever opened the pull request: the agent of a session, or a person. Its answer starts with one of:

- **"Fixed in `<commit>`."** and what changed.
- **"Not changed."** and why the finding is wrong.
- **"For the owner:"** and the question that the owner has to decide, with the options.

The author does not resolve threads. The description of the pull request is kept accurate, and is not a log of the
rounds of review.

The review runs on every push. An answer that comes without a push, "Not changed." above all, needs a run of its
own, or its thread stays open. Whether a reply in a thread starts the review, or the author starts it again, is
left to the implementation.

### The review settles threads, and is bounded on later runs

On every run, before anything else, the review reads the open threads it started and, for each one:

- resolves it, when the commit under review fixes the finding, or when the answer "Not changed." convinces it,
- replies and leaves it open for the author, when it does not,
- leaves it open for the owner, when the answer is "For the owner:" or when it cannot decide itself.

Then it reviews what changed since the commit it reviewed last. On code that did not change, it raises a new
finding only when a test claims a requirement that it does not verify at all ("No" in the table), not when the
verification is weak. The first run on a pull request reviews everything.

### The summary names its commit, and a stale summary fails

- The summary starts with the commit it judges, and lists the open threads in two groups: waiting for the author,
  and waiting for the owner.
- A step after the review checks that the summary names the head commit of the pull request. If it does not, the
  job fails, so that a stale summary cannot stand.
- The verdict becomes one of **"Nothing left for the author"**, **"Waiting for the author"**, and **"Evidence does
  not hold"**. The job of the review succeeds only with the first. The state of the threads decides it, not the
  wording of the summary.

### The owner settles what is left

The owner answers a thread that waits for them, and resolves it. Resolving a thread is also how the owner overrules
the review. A thread that the owner resolves is not reopened by the next run of the review, which only judges what
changed after it.

### Required checks

The rules of the branch `main` require, in addition to "Run tests", "Run linters", and "Build a Docker image":

- "Run end-to-end tests",
- "Review against the specification",
- that all conversations are resolved.

A job that is skipped counts as passed. This covers the review of pull requests from Dependabot, which do not get
the token, and pull requests that change the workflow of the review, which the action refuses to review. Those are
changes to the guardrails, and the owner reviews them in any case.

### The author stays a session

The agent that wrote the change answers the threads in its session, as before, but without being asked: after a
push it waits for the checks and the review, answers every thread, pushes again if it changed something, and
reports to the owner once, when no thread waits for it any more. An agent in CI as the author (option 4) is left for
later, once this has worked for a while.

## Consequences

- The owner can decide from the pull request. A pull request that GitHub offers to merge has passed every check,
  and every finding of the review was fixed, refuted to the review's satisfaction, or decided by the owner.
- A pull request cannot be merged with open findings, as #318 was.
- The review can block a merge. A wrong or stubborn finding costs the owner a reply and a click. The rule that later
  runs only judge what changed bounds how often that happens, at the price of findings in unchanged code that a
  later run would have caught: those wait for the next change to that code, or for the review of a later pull
  request.
- The review needs to reply to and resolve threads, which `gh pr comment` cannot do. Its allowed tools grow by a
  narrow use of `gh api`, still limited by the permissions of the job, which can write to pull requests and issues
  and only read the repository.
- What has to change, each a change to the guardrails:
  - `.github/workflows/claude-review.yaml`: the instructions of the review, its allowed tools, and a step that fails
    the job unless the summary names the head commit and no thread waits for the author.
  - The rules of the branch `main`: the two checks and the resolution of conversations. These are settings of the
    repository that only the owner can change.
  - `.claude/skills/spec-implement/SKILL.md`, and the skill for changes without a specification if one is written:
    what the author does after pushing.
  - `docs/specs/README.md`, step 4: what the review does, and when a pull request is ready.
  - `.github/pull_request_template.md`: no section for the rounds of review.
- Not known yet: how a run of the review is best started by an answer without a push. A trigger on replies has to
  keep the token as far from the pull request as the trigger on pushes does, and the GitHub App of the author may
  not have the permission to re-run a workflow.
- Not known yet: why the summary was not updated on two runs. The new step makes such a run fail instead of
  standing. The reason has to be found, or the step fails pull requests for no fault of theirs.
