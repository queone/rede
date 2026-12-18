# rede History

One section per release that made a decision or accepted a risk, newest first, with the reason for each.
What a release changed is in `CHANGELOG.md` and git, and settled design is in `arch.md`. Search this file
before you ask to reopen a decision.

## v0.2.0

Decisions:

- `rede` is a read-only advisor, not a supervisor. The Director found that a small, dedicated program can
  reason about why a repository needs to know something. The supervisor commands, the host and the grant
  leave, so each v0.1.0 supervisor decision no longer applies.
- The first event is a `gavel` release: `rede event gavel TAG` reads facts about the release and about
  each repository under the root that adopts `gavel`, asks Claude, and writes a note only for an adopter
  that a release fact and an adopter fact together show an effect on.
- The Director set the limits: model `opus`, 20 calls each local day, 64 KiB of facts, and $2 and
  10 minutes each call. A log that cannot be read stops the call, so the cap cannot be passed.
- The model gets no tools, only the facts. Claude runs with `--tools ""`, `--safe-mode`, no setting
  sources, no MCP servers and no saved session, in an empty folder in the state folder.
- `rede` checks each note: the target is an adopter named once, the reason has text, and the cited facts
  were sent and belong to the release and to the target. It does not check that the facts support the
  reason; the agent that reads the note checks that.
- An answer that does not match the schema, or a release file that Git cannot read, fails the event. The
  event stays undone, so it can run again.
- `git` runs without the caller's `GIT_*` variables and with no lazy fetch, so a read never goes to another
  repository or to the network.
- The call starts in a waiting shell and runs only after `rede` records its process group in the event
  lock, so a killed `rede` cannot leave a call that the next run does not know about.
- `rede notes` shows only the notes of the repository that holds the working folder, and marks a note seen
  only when it wrote that note in full.
- A session that cannot write the state folder, such as a sandboxed Codex session, still reads its notes,
  with one line that the next run shows them again. It runs `rede close` with approval to leave its
  sandbox. Full Codex delivery waits for a `gavel` rule.
- The daemon, its launchd service and the `rede notes` warning when the daemon is down come in a later
  change.

Risks:

- The fixes for the last code review round had no reviewer pass, since a change gets three rounds. The
  build and new tests cover each fix.
- `rede` trusts links that the same user puts in its own state folder, which is mode 0700. It follows no
  link at or in `events/`, but it does not check `seen/`, `calls/` or `log.jsonl` for links.
- Four tests are weaker than the review asked: the input-cap test through `rede event`, the call limits,
  nonzero counts in `rede log`, and an exact content hash. They wait as a plan idea.
- A live call signs in through the user's own Claude home. `--no-session-persistence` keeps its
  transcript out, and the live test found none.

## v0.1.1

Decisions:

- The help test compares the `README.md` Usage block with `rede help` without the version line, and only
  checks that line's form. Each release changes the version, and the v0.1.0 release broke the exact match.

## v0.1.0

Decisions:

- The supervisor must be Claude in this release. A Codex supervisor's sandbox blocks the host's Unix
  socket; that pair waits for its own change with a narrow `rede.rules` check. (replaced in v0.2.0)
- The supervisor drives `rede` through CLI commands, not an MCP server. (replaced in v0.2.0)
- An implementer takes instructions from files and approvals only from `rede`. Claude runs with
  `--setting-sources ""`, so no user permission rule approves an action; `rede` supplies its instructions.
  (replaced in v0.2.0)
- Each Codex session gets its own home: a link to the user's `auth.json`, a copy of the global
  `AGENTS.md`, and no rules and no `config.toml`. Only the user's top-level `model` and
  `model_reasoning_effort` pass, as `-c` overrides, as one-line strings. (replaced in v0.2.0)
- Codex runs with the `read-only` sandbox, so a write reaches the supervisor as a prompt. A Codex
  permissions allow covers the rest of that turn. (replaced in v0.2.0)
- `rede` keeps the user's global instructions in each implementer, and the repository's root instruction
  file with its imports. A deliberate import of a file above the repository is allowed; discovery of
  parent files is not. (replaced in v0.2.0)
- The grant delegates the Director's authority and does not confine. `rel` counts only when the
  supervisor relays it as the Director's own word. (replaced in v0.2.0)
- `rede` forces no sign-in refresh. It checks the `auth.json` link after each Codex turn and before each
  Codex start, and fails with the command that restores it. (replaced in v0.2.0)
- The repository must be the root of a Git work tree. (replaced in v0.2.0)
- Each agent gets the environment and `PATH` of the `rede start` call that started it, without the
  supervisor's session variables, so supervisors with different homes can share one host.
  (replaced in v0.2.0)
- A write to an agent that fails or takes over 30 seconds stops that agent, since its input may hold part
  of a line. (replaced in v0.2.0)
- The host keeps each turn's result until it has written that result to a caller, and then for 16 more
  turns. `send` and `answer` wait for their own turn. (replaced in v0.2.0)

Risks:

- A caller killed after the host writes a result to its socket can lose that result. Only a result
  older than the last reply is at risk, since `rede wait` prints the last reply again.
- A Codex `model` value that spans lines gives no override. Such a value is not a model name in practice.
- `rede` does not detect an indented code block inside a list item or a block quote, so an `@path` there
  counts as an import. A Markdown parser would add a dependency.
- A live Claude implementer signs in through the user's own Claude home, so Claude writes its session
  transcripts there. Claude cannot sign in under a test-only home.
- Three live checks did not fully run: a Codex implementer declined to read a parent's sibling file;
  Claude's own-home rule check ran only as an automated test, since Claude cannot sign in under a
  test-only home; and no Codex sign-in refresh happened during the sign-in check.
