# Build and Release

## Build and Test Rules

- Keep one build command, `./build.sh`, and route formatting, checks, tests, and packaging through it.
- Keep release work out of routine implementation.
- Require formatting, static checks, automated tests, and behavior-aligned docs to pass.
- Run `./build.sh --markdown` (`-m`) when only Markdown files changed since the last commit. It runs only the
  Markdown checks, or the full build when another file changed, and never counts as release evidence.
- Put the project's own automated checks in an executable `gavel/check.sh`. A full build runs
  `gavel/check.sh before TIER` ahead of its first step and `gavel/check.sh after TIER` after its last;
  a Markdown-only `./build.sh --markdown` runs only the second. TIER is `markdown` in that run, the
  word after `-c` or `--check=`, or else `default`. The script chooses what each TIER runs.
- Only the `after` call of a full build that built a utility has `$GAVEL_CHECK_BIN`, a folder
  with this build's utilities, and in that call `PATH` starts with that folder. Run each check of a
  utility in that call only: in every other, `PATH` is the caller's. Exit nonzero for a TIER the
  script does not know, and when a check chosen for the call fails or cannot run.
- Keep the script a thin launcher. Put its logic in Go tests in a module under `gavel/check/`, run
  them from that folder, and call `t.Parallel()` in each test that shares no state with another.
  Keep each check in the stack's own tests when those tests can cover it.

## Pre-Release Checklist

1. **Run prep.**
   - Write a release message of at most 80 bytes, on one line, that names the user-visible result and each
     AC in the batch, and no other AC.
   - Name each direct change inside that result, without an AC reference.
   - Meet the version-target rule in `## Project Practices`, if any.
   - Run `./build.sh prep vX.Y.Z "message"`; add `--dry-run` (`-n`) to look without writes.
   - Expect prep and release to write Git objects for their snapshots; a declined release leaves objects
     for Git to prune.
2. **Run the printed release command.**
   - Without `--yes`, check the candidate files and steps it shows, then approve its prompt to commit,
     build, install, tag, and push.
   - Append `--yes` (`-y`) only under `AGENTS.md` `## Release`, after its changed-path list.

## CHANGELOG Conventions

- Prep writes each `CHANGELOG.md` row; leave old rows as they are and add no backfill.

## Release History Format

- Start a new `history.md` with the heading `# <repository name> History` and the paragraph below.
- Head each release section `## vMAJOR.MINOR.PATCH`, newest first, from the first release after adoption.
- Write no section for a release with no decision and no accepted risk.
- Use only the labels `Decisions:` and `Risks:`, in that order; skip an empty label.
- Write each label on its own line, then one decision or accepted risk per bullet, with its reason, in
  condensed Simplified Technical English.
- Use at most 30 words in a bullet and 150 in a section; prep refuses a section over either limit.
- Do not sign or date bullets.
- Indent each later line of a bullet by two spaces.
- When a release replaces an earlier decision, add `(replaced in vX.Y.Z)`, with the new release's version,
  to the end of the old bullet.

> One section per release that made a decision or accepted a risk, newest first, with the reason for each. What a release changed is in `CHANGELOG.md` and git, and settled design is in `arch.md`. Search this file before you ask to reopen a decision.

## Project Practices
