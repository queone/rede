Copy this file to `gavel/ac<N>-<slug>.md`.
Use a kebab-case slug and a `# AC<N> Title` heading that names the concrete outcome.

Set `N` to one above the highest AC number in `gavel/` or `git log --all --pretty=%B`.
Count every reference because release-prep deletions do not reset numbering.

Size each section to the change: a small fix needs a few lines, not every prompt below.
State each rule once, in the section that owns it. Do not list the cases it covers.
Add only its exceptions and the decisions the Director must make.
Replace each section's instruction lines with its content.

# AC<N> Title

## Summary

Lead with the concrete outcome in one short paragraph.

## Known Solutions

In one short paragraph, name each standard problem this change faces, its leading solutions, each with a library where one exists, and any approach known to fail.
Recommend one solution for each and say why it fits. If none fits, or you know no standard problem, say why.

## In Scope

List each path with what changes in it; leave how it is built to the code.
Name any change to stored data that outlives one run with its new version, its migration step, and a test that
old data still loads.

## Out Of Scope

List only adjacent work a reader could mistake for scope, or write `None.`
Name each setup and each attacker that the change does not defend against.

## Acceptance Tests

Write one test per pass/fail behavior, with an exact check that fails without any fix it proves.
Write each test in at most three lines: the behavior and its check.
Label each test `[Automated]` or `[Manual]` and `[Pre-release gate]` or `[Post-release verification]`.
Prefer automated pre-release tests; use post-release only when automated regression coverage already gates the behavior class.

**AT1** [Automated] [Pre-release gate] — The behavior verified, with its exact check.

**AT2** [Manual] [Pre-release gate] — The behavior verified, with the live action that confirms it.

## Status

`PENDING` — awaiting user authorization to begin implementation.

Use `IN PROGRESS`, or `DEFERRED` with a reason, and list the work left for partial completion. Never write `DONE`: release prep deletes the AC.
