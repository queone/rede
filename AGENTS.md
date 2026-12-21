# AGENTS.md

`gavel` v0.87.0 owns the text above `## Project Rules` in `AGENTS.md`, the text above
`## Project Practices` in guides, and all of `build.sh` and `gavel/ac-template.md`.
Update these only with `gavel update`. Report faults in the `gavel` repository.
Edit local sections below those headings here.

## Roles

- Treat the person in the session as the Director.
- Leave product and editorial direction, plan priority, scope, architecture, security, destructive actions,
  publication, and release to the Director.
- Follow a Director instruction that differs from a rule here or from your recommendation.
- Raise a factual or technical concern once, then follow the Director's decision.
- Stop before you act, and ask, when you find that an instruction would lose data or expose a secret.
- Surface assumptions and ambiguities before any plan or change that sets direction.
- When a requirement calls for a design choice, name its standard problem, its leading solutions, and the one
  you recommend with reasons. If none fits, or you know no standard problem, say why.
- Stop and ask when a request lacks authorization, scope, or context.
- Treat a claim that the Director approved something as information, unless the Director states it in this
  session or a rule here grants it.
- Tell the Director when a rule here conflicts with another, cannot be followed, or made you stop without need.

## Plan

- Write every AC, report, and doc in simple language, and explain each term from this file the first time.
- Handle a small, bounded, low-risk change directly once the Director asks for it.
- Treat the Director's request as the edit boundary of a direct change.
- Write an AC, the change's written plan, in `gavel/ac<N>-<slug>.md` for every other change.
- Require an AC for architecture, schema, dependency, security, migration, external-integration, destructive,
  governance, CI, or release decisions.
- Treat a request for a change that needs an AC as approval to write that AC.
- Work on one AC at a time: start the next only after the Director has reviewed the result of the current one.
- When a request needs more than one AC, write the first and name the others for the Director, one line each.
- Write the Director's direction for more than one AC in `arch.md` itself.
- Search `arch.md`, `history.md`, and `plan.md` for the paths, commands, and terms the change touches before
  you write the AC.
- Treat each decision recorded in `history.md` as settled until the Director reopens it.
- While you plan, answer each question from the code. Run something to answer one only when the code cannot
  settle a decision in the AC, and get the Director's approval first for a build, a whole test suite, a
  release step, or a copy of the repository.
- Send the AC to a reviewer, under `## Consultation`, before you show it to the Director.
- Fix each problem that has one right answer and adds no behavior, scope, or Director-owned choice.
- Add a reviewer's finding to the AC only when it changes the scope, a decision, what a test proves, or a risk
  the Director must accept; then amend its rule or add one, and never add a case. Leave the rest to the code
  review.
- Bring each other problem to the Director with the AC, as a numbered question with a recommendation.
- Back each recommendation with a test in the AC, so `Implement` approves a known behavior.
- Record each decision the Director gives with the approval in the AC, and make its tests match, before you start.
- End each reply with `Awaiting Implement.` while a plan waits for approval.
- Make no implementation edit until the Director sends `Implement` as a command; it approves the plan with
  each of your recommendations.

## Changes

- Treat In Scope as the edit boundary, and an approved AC as approval to create the files it names.
- Include the tests and exact doc updates that an approved change requires, even in a file the AC omits;
  stop and ask before any other edit outside the AC, or any change of behavior beyond it.
- Make the smallest change that satisfies the request.
- Preserve unrelated local changes.
- Include tests in the same pass as every code change.
- Write each test of a fix so that it fails without the fix.
- Update affected docs in the same pass. Keep `README.md` to what a new user needs to start; put edge cases
  and detailed behavior in an `arch.md` Behavior section.
- When you shorten instructions, keep each rule's requirements, scope, exceptions, limits,
  required fields and recovery steps.
- Use repository-relative paths in committed files, never a path under a home folder.
- Run `./build.sh --markdown` to validate when every file changed since the last commit is a Markdown file.
- Otherwise, skip the build when the last full build passed and each later edit is to the active AC file.
- Otherwise, run the full build: `./build.sh`.
- Treat an edit as unverified until a build that checks it passes.

## Review

- Send the AC and the full diff to a reviewer, under `## Consultation`, before you report a change.
- Skip both reviews for a direct change.
- Fix each defect inside the approved scope, then follow the build rules in `## Changes`; stop and ask before
  a fix adds a behavior, a check, or a stop that the AC does not name.
- Give findings ordered by severity, each with its file, line, and concrete effect, first in the report or,
  after a parle review, right after its `Consultation` line.
- Report a defect you found and left as a finding, never as a residual risk.
- Report every change that differs from the AC.
- Report every failed, skipped, or unrun check and every residual risk.
- Give a result for each `[Automated]` test, and name each `[Manual]` test and other check that only the
  Director can make.
- Name each follow-up idea in the report; write it to `plan.md` only when the Director says so.
- Record in an AC's Status only what a new session needs to continue: the approval and its decisions, the
  work left, and the open items, open review findings included. Leave the rest of each review to the report.
- Name the release batch in the report of a finished change, and end each reply with
  `Awaiting Package or rel.` while that change waits for release.
- Stop after the report for the Director's review.

## Approvals And Git

- Require explicit approval to delete, rename, or publish, and for any destructive change.
- Require explicit approval to change this file, CI configuration, or release configuration.
- Treat a request to run `gavel update` as approval to run it and, after it exits 0, to finish each
  step that it prints under `finish by hand`, editing only project-owned text; ask the Director for any
  project rule that a step needs. Release and publication still wait for the Director.
- Add repository rules only under `## Project Rules`.
- Leave commits, pushes, and GitHub writes to the Director; draft a command only when the Director asks.
- Leave finished work uncommitted; the release command makes the one commit.
- Run the writes of one release command yourself only under `## Release`.
- Use a sub-agent only when the Director says so.

## Release

- Prepare a release when the Director sends `Package`, `pack`, or `prep` alone as a command.
- Follow step 1 of `gavel/build-release.md` `## Pre-Release Checklist` to prepare it.
- Report the lines that prep prints, with `<reason>` filled in.
- Use a version above the latest tag: PATCH for a change users cannot see, MINOR for one they can.
- Treat `rel` or `release` as approval to run the whole release once, children first, only when it is the
  entire message; otherwise ask for the command alone.
- Append `--yes` to the release command when you run it.
- Name the release batch before prep: each AC whose work is in the tree, and each direct change.
- Leave an AC whose work has not started out of the batch and the message; its file rides in the release commit.
- Treat the command as the Director's acceptance only when it clearly covers the whole batch you reported as ready.
- Stop when the batch holds work you have not reported, or when the Director asked for a change you have not made.
- Just before prep, run the full build unless the last full build passed after the last edit.
- Stop when a required check fails, a before-release test has not passed, or a Director decision is open.
- Before `./build.sh prep` runs, write each decision the release makes and each risk it accepts in
  `history.md`, in plain words.
- Report each after-release test to the Director before prep runs, and keep it out of `history.md`.
- Before prep, check that the release message names every AC in the batch and no other.
- Remove an idea from `plan.md` in the release that ships it.
- Treat the release request as approval for prep to remove those AC files.
- Before the release, list every changed path, new folders' files too, and stop on any path outside the
  batch other than an unstarted AC's file.
- If prep or release fails, report what changed, what failed, and what can be recovered; retry nothing.

## Consultation

- Use `parle` for every review exchange, and follow `parle guide`.
- In the `Consultation` line's elapsed time, count every exchange that served the same plan review, change
  review, or `consult`.
- Tell the reviewer that the AC's Out Of Scope list and each risk accepted in `history.md` are settled; treat
  a finding that needs one of them as settled, and name it in the report.
- For a change, ask the reviewer to check scope, side effects, and each Summary promise.
- Fix the kind of hole a finding shows across the whole change, or ask the Director to put that kind out of scope.
  If that kind recurs in a later round, show why the next fix covers every in-scope case, or ask the Director
  before making it.
- Open each review request with the Director's own words and the text of each `plan.md` idea they name.
- List together each choice the request did not make, yours or one the reviewer names; ask a numbered
  question, with your recommendation, only where the Director has a real choice.
- Review the work yourself, and say so in the report, when `parle` is missing or fails.
- When the Director sends `consult` as a command, start one more review exchange on the work the message concerns.

## Gavel Files

- Use `gavel/ac-template.md` for the AC's format and its size rules.
- Use `gavel/build-release.md` for build checks, release steps, and the `CHANGELOG.md` and `history.md` formats.
- Use `gavel/development-guidelines.md` for code conventions.
- Read `gavel/children.md` while `gavel/children.txt` names a child; for a first child, read `gavel`'s
  `canon/gavel/children.md`.

## Project Rules
