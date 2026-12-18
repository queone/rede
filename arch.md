# rede Architecture

## Purpose

`rede` reads the repositories under one folder, the root, and writes a note for each repository that a
release affects, with the reason it needs to know and the facts that show it. It is read-only: it never
edits a repository, approves an action, answers a prompt, or starts a session in a repository.

## System Summary

`rede event gavel TAG` gathers facts about the release and about each adopter, makes one read-only Claude
call with those facts, checks each note the model proposes, and writes the notes that pass into the state
folder. A session in a repository runs `rede notes` to read its notes and `rede close` to close one as
useful or wrong. Closed notes go back to the model as context in later events. `rede log` sums the calls,
notes, closes and spend.

## Current Platform

- Go, standard library only; macOS.
- Claude Code (`claude`) for the call, found on the caller's `PATH`; `git` for reading repositories.

## Major Components

- `cmd/rede`: the CLI, the event flow, the call's prompt, and the limits.
- `internal/gather`: the facts for one release, read-only, and their rendering within the input cap.
- `internal/agent`: the read-only Claude call, the session variables it drops, the agent homes, and each
  Codex home's setup, kept for a later Codex call.
- `internal/notes`: notes, the note check, seen sets, the event lock and the log, in the state folder.
- `internal/state`: the state folder.

## Data And Control Flow

`rede event` checks that REPO is `gavel` under the root and TAG one of its `vX.Y.Z` tags, takes the event
lock, and refuses an event that is done or past the daily cap. It gathers the facts, renders them within the
cap, logs the call's start, and runs `claude` with the facts on standard input. It logs the call's end and
cost, checks each proposed note, logs each drop, and publishes the event's folder in one rename. `rede notes`
reads the event folders of the root.

## Architecture Notes

- The model gets no tools and no file but the facts, so nothing else leaves the Mac and the model acts on
  nothing.
- A note is advice: rede checks that its evidence is real and belongs to the release and the target, not
  that the evidence supports the reason. The agent that reads it checks that.

## Product Direction

Next: a daemon that runs events when a release or another change appears, with a launchd service and a
warning in `rede notes` when it is down; Codex as the analysis agent; and agents that file notes.

## Conventions

- update this document when architecture or major workflow changes materially

## Behavior

### Facts

- Adopter: a folder directly under the root, not a link, that is the top folder of its own Git work tree,
  whose `AGENTS.md` has a line that starts `` `gavel` vX.Y.Z owns ``. A child repository, whose parent plans
  it, has no such line. `gavel` itself must also be such a folder.
- Release facts, read at the tag: the tag's `CHANGELOG.md` row; each bullet of its `history.md` section, with
  its label; the commit subjects and changed file names since the previous release. The previous release is
  the highest lower `vX.Y.Z` tag reachable from the tag; with none, commits and files are left out. The
  tag's root folder listing (`git show TAG:`) says whether each file is there: a file the tag lacks gives no
  fact. A release read that Git cannot make, such as a tree or blob a partial clone lacks, stops the event
  with no call, and the event stays undone.
- Adopter facts: its `gavel` version line, its `build.sh` pin line, its latest tag (the highest `vX.Y.Z`
  tag reachable from `HEAD`), its stack (`go.mod`, `Cargo.toml`, `Package.swift`, or none), its file names
  under `gavel/`, each `gavel/acN-*.md` title and Status line, each idea under `### Open` in `plan.md`, and
  its closed notes with kind and reason.
- Only a regular file whose real path stays inside its repository is read. A file fact names `HEAD` and its
  short commit when the file matches its `HEAD` version, else the working tree and a hash of its content.
- `git` runs only commands that write nothing: `show`, `log`, `tag`, `diff --name-only` and `rev-parse`.
  Each run, `rede notes`'s lookup of its repository too, is without the caller's `GIT_*` variables, so none
  points it at another repository, and with `GIT_OPTIONAL_LOCKS=0`, `GIT_TERMINAL_PROMPT=0` and
  `GIT_NO_LAZY_FETCH=1`, so a partial clone never fetches a missing object.

### Input cap

- The facts get at most 64 KiB. The release facts and each adopter's version, pin, tag, stack and file names
  come first; when they do not fit, the event is refused and logged, with no call.
- The room left is split into equal shares, one per adopter; an adopter that needs less leaves the rest to
  the others. Within a share, ACs come first, then plan ideas, then closed notes.
- A fact cut to fit keeps its ID and source and ends with `[cut: N bytes]`. A fact with no room for its ID
  and source is left out, and the log names it.

### The call

- `claude -p --output-format json --tools "" --safe-mode --permission-mode plan --setting-sources ""
  --strict-mcp-config --no-session-persistence --disable-slash-commands --model opus --max-budget-usd 2
  --json-schema S --system-prompt P`, with the facts on standard input.
- It runs in a new empty folder under the state folder's `calls/`, removed after, with the caller's
  variables less `REDE_SESSION` and the session variables: `CLAUDECODE`, `CLAUDE_PID`, `CLAUDE_EFFORT`,
  `CLAUDE_CODE_SESSION_ID`, `CLAUDE_CODE_CHILD_SESSION`, `CLAUDE_CODE_CHILD_NOTES_DIR`,
  `CLAUDE_CODE_MESSAGING_SOCKET`, `CLAUDE_CODE_MESSAGING_TOKEN`, `CLAUDE_CODE_BRIDGE_SESSION_ID`,
  `CLAUDE_CODE_SESSION_ATTENDED`, `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_EXECPATH`,
  `CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS`, `CODEX_CI`, `CODEX_PERMISSION_PROFILE`, `CODEX_SANDBOX`,
  `CODEX_SANDBOX_NETWORK_DISABLED`, `CODEX_SESSION_ID`, `CODEX_THREAD_ID`, `CODEX_TOOL_CALL_ID`,
  `CODEX_VERSION` and `CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS`.
- It runs in its own process group. A shell starts the group and waits until rede has recorded the group in
  `event.lock`, then runs `claude` in its place; if rede dies first, the shell exits and `claude` never runs.
  The 10-minute limit, a SIGINT or SIGTERM to rede, and the call's end each kill the group.
  `REDE_TEST_CALL_TIMEOUT` can only shorten the limit, for tests.
- Claude prints one JSON result: `subtype`, `is_error`, `session_id`, `total_cost_usd`, `modelUsage`, and
  the answer in `structured_output` (probe, Claude Code 2.1.352, 2026-12-18). A result with `is_error` or a
  subtype other than `success` fails the call, with its cost logged.
- Managed Claude settings and managed-plugin hooks still apply under `--safe-mode`; none were in force at
  the probe.

### Notes and the check

- A note is written only when its target is an adopter named once in the answer, its reason has text, every
  cited fact was sent and is the release's or the target's, and it cites at least one release fact and one
  target fact other than the version and pin lines. Each other proposal is dropped and logged with its cause.
  An answer that does not match the schema's exact property names and types fails the call: no `notes`
  array, or a note without a string `target`, a string `reason` and an `evidence` array of strings, or with
  a `step` that is not a string.
- A note keeps each cited fact as the model saw it, cut marker and all.
- The state folder is `$REDE_STATE`, else `$XDG_STATE_HOME/rede`, else `~/.local/state/rede`, mode 0700.
- `events/ROOTKEY/REPO@TAG/` holds an event's notes, one JSON file per note; ROOTKEY is a hash of the root's
  real path, so two roots keep separate events. The folder appears in one rename, also with no notes, and
  marks the event done; `rede` does not run a done event again.
- A note ID is 12 random hex digits, unique in the state folder.
- `rede close` closes an open note from any repository; the first close wins, under `close.lock`, and the
  note file is replaced in one rename, then its log line, dated at the close, is written under the same lock.
- `seen/HASH.json` holds the note IDs a session has seen, named by a hash of the session value. `rede notes`
  holds that session's `seen-HASH.lock` from reading the set to saving it, so other sessions do not wait,
  and adds only the IDs of notes it wrote in full. A
  session that cannot write the state folder still reads its notes, with one line on stderr that they will
  show again; `rede close` then fails and names the folder.
- A v0.1 state folder's `sessions/`, `host.lock` and `host.pid` stay and are ignored.

### Event lock and log

- `event.lock` keeps one event at a time. The call inherits it, so a call that outlives a killed `rede` keeps
  others out. The lock file records the call's process group, path and deadline; a later run that finds the
  lock held past the deadline kills the group, when its leader's command line still starts with that whole
  path, spaces and all.
- `log.jsonl` has one line per call start, call end (model, session, input bytes, seconds, cost, error),
  published event (its note IDs), drop, left-out facts, close and refusal. Every writer appends under
  `log.lock`, and each entry starts a line of its own, so a line a crash cut short joins nothing, and
  reading skips it; a cut call start hides no call, since the call starts only after that line is written.
  The daily cap counts call starts on the local day; a log that cannot be read stops the event with no call.
  A run under the lock removes the folders of runs and calls that stopped before they cleaned up, follows
  no link at or in `events/`, and logs each event folder and each closed note that has no log line.
- `rede log` counts events and notes from the event folders, and calls, refusals, drops and spend from the
  log. A call start with no end, or an end with no cost, counts as a call of unknown cost.

### Agent probe findings

A live probe on 2026-12-18 (`claude` 2.1.352, `codex-cli` 0.179.0, macOS). Agent homes are
`$CLAUDE_CONFIG_DIR` (default `~/.claude`) and `$CODEX_HOME` (default `~/.codex`).

- `--setting-sources ""` drops the user's permission rules and every instruction file: the repository's own,
  those above it, and the user's global rules.
- Claude cannot sign in under a test-only `CLAUDE_CONFIG_DIR`, so a live call uses the user's own home.
  `--no-session-persistence` keeps the call's transcript out of it.
- A Codex session in its normal `workspace-write` sandbox cannot create `~/.local/state/rede`.
- Each Codex home that `codexhome.go` makes holds a link to the user's `auth.json`, a copy of the global
  `AGENTS.md`, and no rules or `config.toml`; only the user's one-line `model` and `model_reasoning_effort`
  pass as `-c` overrides. The v0.1.1 app-server findings are in `git show v0.1.1:arch.md`.
