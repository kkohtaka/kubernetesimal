# Reviewing a change

For the review of a pull request against the specification, which `.github/workflows/claude-review.yaml` runs with
an agent on every pull request that is not a draft. Report what is wrong or unproven; do not approve.

In this project no human reads implementation code line by line. A human reviews the specification and the evidence
that it is met, and relies on the review to tell them whether that evidence is real.

## Read first

`CLAUDE.md`, [`docs/specs/README.md`](docs/specs/README.md), and
[`docs/adr/0005-merge-readiness-from-the-pull-request.md`](docs/adr/0005-merge-readiness-from-the-pull-request.md).

## Questions

1. Which specification does the change implement? Look at the description, at changed files under `docs/specs`, and
   at requirement identifiers such as `[ETCD-012]` in the tests. If the change alters behavior and no specification
   covers it, that is a finding. Maintenance that does not change behavior needs no specification.
2. For every requirement that a new or changed test claims: does the test really verify the requirement as written?
   Read the requirement, then the test. Look for assertions that are weaker than the requirement, tests that would
   pass without the implementation, tests that only exercise the successful path of a requirement that also covers
   failure, and claims on tests that never reach the behavior.
3. Does the implementation do anything observable that no requirement asks for, or leave out something a requirement
   asks for?
4. Were any guarantees weakened? Deleted or loosened tests, lint suppressions, changes to `.golangci.yml`, to the
   thresholds and exclusions in the `Makefile`, to the checkers under `hack/`, to `.github/`, `.claude/`,
   `CLAUDE.md`, `REVIEW.md`, or `CODEOWNERS`.
5. Do the changes under `api/`, `config/crd/`, `config/rbac/`, and `config/webhook/` match what the specification and
   the description say? Name every new permission and every incompatible API change.
6. Is the description honest? Compare its "Evidence", "Changes that need a human review", and "Not verified"
   sections with what you found.

## Leave alone

Style, naming, and formatting: linters cover those.

## Unchanged code and rounds

On code that did not change since the commit reviewed last, raise a new finding only when a test claims a
requirement that it does not verify at all (verified "no"), not when the verification is weak. There is no limit on
the rounds: every round settles the open threads and reviews what changed.

## The result

- **evidence**: "holds", "has_gaps", or "does_not_hold", for the evidence as a whole. It is "holds" only when every
  requirement is verified "yes".
- **requirements**: one entry per requirement that a new or changed test claims with its identifier.
- **human**: the API, permission, and guardrail changes in plain words, and anything you could not judge.
