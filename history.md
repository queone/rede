# rede History

One section per release that made a decision or accepted a risk, newest first, with the reason for each.
What a release changed is in `CHANGELOG.md` and git, and settled design is in `arch.md`. Search this file
before you ask to reopen a decision.

## v0.1.1

Decisions:

- The help test compares the `README.md` Usage block with `rede help` without the version line, and only
  checks that line's form. Each release changes the version, and the v0.1.0 release broke the exact match.

## v0.1.0

Decisions:

- The supervisor must be Claude in this release. A Codex supervisor's sandbox blocks the host's Unix
  socket; that pair waits for its own change with a narrow `rede.rules` check.
- The supervisor drives `rede` through CLI commands, not an MCP server.
- An implementer takes instructions from files and approvals only from `rede`. Claude runs with
  `--setting-sources ""`, so no user permission rule approves an action; `rede` supplies its instructions.
- Each Codex session gets its own home: a link to the user's `auth.json`, a copy of the global
  `AGENTS.md`, and no rules and no `config.toml`. Only the user's top-level `model` and
  `model_reasoning_effort` pass, as `-c` overrides, as one-line strings.
- Codex runs with the `read-only` sandbox, so a write reaches the supervisor as a prompt. A Codex
  permissions allow covers the rest of that turn.
- `rede` keeps the user's global instructions in each implementer, and the repository's root instruction
  file with its imports. A deliberate import of a file above the repository is allowed; discovery of
  parent files is not.
- The grant delegates the Director's authority and does not confine. `rel` counts only when the
  supervisor relays it as the Director's own word.
- `rede` forces no sign-in refresh. It checks the `auth.json` link after each Codex turn and before each
  Codex start, and fails with the command that restores it.
- The repository must be the root of a Git work tree.
- Each agent gets the environment and `PATH` of the `rede start` call that started it, without the
  supervisor's session variables, so supervisors with different homes can share one host.
- A write to an agent that fails or takes over 30 seconds stops that agent, since its input may hold part
  of a line.
- The host keeps each turn's result until it has written that result to a caller, and then for 16 more
  turns. `send` and `answer` wait for their own turn.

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
