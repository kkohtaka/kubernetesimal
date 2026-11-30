---
name: pr-followup
description: Pick up an open pull request of this repository from what the pull request shows, and do what waits for its author - answer the threads of the review, act on the owner's answers, fix failing checks - then report and stop. Use when asked to follow up, continue, or pick up a pull request, or to act on comments on it, usually given its number.
---

# Follow up a pull request

The author of a pull request reports once and stops, as
[ADR 0005](../../../docs/adr/0005-merge-readiness-from-the-pull-request.md) decides. When something waits for the
author again, usually because the owner asked for a change in a thread, the owner starts this skill in a new session.
Everything that decides what to do is on the pull request. Do not ask for the history of earlier sessions, and do not
rely on it.

## Preconditions

- You are given the number of a pull request that is open, and whose head branch is in this repository. If not, stop
  and say so.
- Read `CLAUDE.md` and ADR 0005. The rules of `CLAUDE.md` apply as in any other work: tests are the evidence, no
  weakened tests, generated files are not edited by hand, guardrails change only on request.

## Steps

1. **Read the state of the pull request**, and only that:
   - `gh pr view <number> --json headRefName,headRefOid,baseRefName,body,statusCheckRollup` for the branch, the
     description, and the checks.
   - The summary of the review: the issue comment that contains `<!-- review:summary -->`. It names the commit it
     judged and lists the open threads, by who they wait for.
   - The threads: `gh api graphql` with `reviewThreads` of the pull request, with `isResolved`, `resolvedBy`, `path`,
     `line`, and the comments of each.
2. **Decide what waits for the author**:
   - threads of the review that wait for the author,
   - threads in which the owner answered with a request for a change,
   - required checks that fail, including "Review result", and a summary that judged an older commit than the head.

   If nothing waits for the author, report what waits for the owner, if anything, and stop.
3. **Check out the head branch** at the head commit. Rebase it on the base branch only when it conflicts with it.
4. **Do the work.** The owner's answer in a thread is the decision: carry it out, and do not argue it again. A change
   of behavior gets a test that fails without it, committed before the change, as the `spec-implement` skill says. A
   change that a requirement does not allow is not made: say so in the thread with "For the owner:".
5. **Verify** with the checks that `CLAUDE.md` lists under "Before finishing".
6. **Push, and answer every thread you acted on**, in the thread, with "Fixed in `<commit>`.", "Not changed." and why,
   or "For the owner:" and the question. Answer as the author of the pull request, never as the owner. Do not
   resolve threads. Keep the description accurate, and do not add a log of the review to it.
7. **Wait for this push**: the checks and "Review result" of the new head commit. Answer what the review raises, as
   in steps 4 to 6, until nothing waits for the author.
8. **Report once and stop**: what waits for the owner, and nothing that the pull request already shows. Do not wait
   for the owner's answers. When they need more work, the owner starts this skill again.
