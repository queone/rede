# rede Architecture

## Purpose

`rede` lets a supervisor agent direct an implementer agent in one repository: start it, send it a task, read
its reply, and answer each permission prompt it raises. The supervisor sees every action the implementer
wants to take that needs consent, and nothing else approves one.

## System Summary

The supervisor runs `rede` commands. The first `rede start` starts a background host, which starts the
implementer's agent process headless in the repository. Each `rede` command after that is one request to
the host over a Unix socket. The host turns the agent's protocol into three things the supervisor sees: a
reply, a permission prompt, or an error. The supervisor answers each prompt with `rede answer`. The host
keeps one record per session in the state folder, with each answer and its reason.

## Current Platform

- Go, standard library only; macOS.
- Agents: Claude Code (`claude`) and Codex (`codex`), found on `PATH`.

## Major Components

- `cmd/rede`: the CLI. It starts the host when needed and prints each reply or prompt.
- `internal/host`: the host. It holds the session table and the agent processes, and serves the socket.
- `internal/agent`: one adapter per agent behind the `Agent` and `Session` interfaces, the supervisor
  variables it strips, and each Codex session's own Codex home.
- `internal/instructions`: the instruction text each Claude implementer gets.
- `internal/grant`: the standing grant each implementer gets.
- `internal/state`: the state folder and the socket path.
- `internal/fakeagent`: a fake `claude` and a fake `codex` for tests only.

## Data And Control Flow

`rede start -a AGENT -n NAME REPO` starts the host if none answers on the socket. The host checks that REPO
is the root of a Git work tree, writes the grant, and starts the agent with no setting that could approve an
action. `rede send NAME TEXT` starts one turn, then waits. The adapter reports a permission prompt or the
turn's reply as an event; the host keeps it until a `rede wait` reads it. `rede answer NAME ID allow|deny`
passes the answer to the agent, records it, and waits again.

## Architecture Notes

- A session takes instructions from files, and approvals only from `rede`. Claude runs with
  `--setting-sources ""`, so no user or project setting, rule or hook applies; `rede` supplies its
  instruction files. Each Codex session runs with its own `CODEX_HOME`, which has no `rules` folder and
  no `config.toml`.
- The grant delegates the Director's authority for one repository to the supervisor. It does not confine
  the implementer; the supervisor's answers decide what runs.
- The host answers no prompt by itself.

## Product Direction

Next: a Codex supervisor, automatic refusal by the grant, resume after a host restart, and an
implementer that reaches its supervisor first.

## Conventions

- update this document when architecture or major workflow changes materially

## Behavior

### Agent probe findings

A live probe on 2026-12-18 (`claude` 2.1.352, `codex-cli` 0.179.0, macOS) fixed how `rede` launches each
agent. Agent homes are `$CLAUDE_CONFIG_DIR` (default `~/.claude`) and `$CODEX_HOME` (default `~/.codex`).
No managed policy for either agent was in force.

Claude, headless:

- Prompts reach the host only with `--permission-prompt-tool stdio` beside `--permission-prompts host`.
  Without it, each prompt is denied with no message to the host.
- A prompt arrives as `{"type":"control_request","request_id":ID,"request":{"subtype":"can_use_tool",
  "tool_name":T,"input":{...},"tool_use_id":U,...}}`. The host answers with
  `{"type":"control_response","response":{"subtype":"success","request_id":ID,"response":R}}`, where R is
  `{"behavior":"allow","updatedInput":INPUT}` or `{"behavior":"deny","message":REASON}`. The agent sees
  REASON.
- A turn ends with one `{"type":"result",...}` line.
- `--setting-sources ""` drops the user's permission rules: a command that the user's settings allow
  (`parle version`) reaches the host as a prompt. It also drops every instruction file: the repository's
  own, those above it, and the user's global rules.
- `--setting-sources project` with `--settings` whose `claudeMdExcludes` lists each instruction file above
  the repository keeps those files out, also after the implementer reads a file in a sibling folder. The
  repository's own files still load. The user's global rules do not.
- `claudeMdExcludes` also blocks a repository's own import of an excluded file, such as `@../AGENTS.md`.
- `--setting-sources project` also loads the repository's `.claude/settings.json`: its permission rules
  and hooks apply.
- Claude loads a folder's `AGENTS.md` only when the project has no `CLAUDE.md`. A repository with both
  gives the implementer only its `CLAUDE.md`, as in a plain run.
- Claude loads no instruction file under its own temp folder (`/private/tmp/claude-*`); test fixtures
  must live elsewhere, such as under `$TMPDIR`.
- A host started from a Claude session passes that session's variables, such as
  `CLAUDE_CODE_SESSION_ID` and `CLAUDE_CODE_MESSAGING_SOCKET`, to every implementer it starts.

Codex, `codex app-server` over stdio (one JSON-RPC message per line):

- `initialize`, then the `initialized` notification, `thread/start` with `cwd`, `developerInstructions`,
  `approvalPolicy` and `sandbox`, then `turn/start` with `threadId` and `input`. A turn ends with
  `turn/completed`; the reply is the `agentMessage` item in `item/completed`.
- `-c project_root_markers=[".git"]` keeps instruction files above the repository out. The repository's
  `AGENTS.md` and `$CODEX_HOME/AGENTS.md` load. A marker that reaches the parent loads the parent's.
- `item/fileChange/requestApproval` carries no path or diff; they arrive earlier in the `fileChange` item
  with the same `itemId`. The answer is `{"decision":"accept"}` or `{"decision":"decline"}`.
- `item/commandExecution/requestApproval` carries `command` and `cwd`. The same two answers work, though
  its `availableDecisions` omits `decline`.
- `item/permissions/requestApproval` comes only with the `experimentalApi` capability, a `granular`
  `approvalPolicy` with `request_permissions: true`, and `--enable request_permissions_tool`, a feature
  Codex marks under development. Allow echoes the requested `permissions` with `scope: "turn"`; deny
  answers `{"permissions":{}}`.
- An allow rule in `$CODEX_HOME/rules` runs its command with no prompt under every approval policy tried,
  `granular` included.

Supervisor sandbox:

- A Claude supervisor here runs without a sandbox. A host it starts binds its socket, outlives the call, is
  reached by a later call, and can write outside the supervisor's folder, as can its children.
- A Codex supervisor in its normal `workspace-write` sandbox cannot create `~/.local/state/rede`, bind a
  Unix socket under `$TMPDIR`, or connect to a host's socket started elsewhere.
- A Unix socket is created with mode 0755; the state folder's 0700 mode is what keeps other users out.

### Host and sessions

- The host runs until it gets SIGINT or SIGTERM; it writes its process ID to `host.pid` in the state folder.
  On exit it stops every agent process. A host that starts marks every saved session `stopped`.
- With no host running, `rede list` reads the saved records, and every other command reports the session
  as stopped or unknown. Only `rede start` starts a host.
- A lock file, `host.lock`, keeps a second host off the same state folder.
- The socket path must fit macOS's 103-byte limit; a longer state folder path is refused with a hint to
  set `REDE_STATE`.
- Prompt IDs count up from 1 in each session. `rede wait` prints every waiting prompt, so two outstanding
  prompts show together, and answering one leaves the other waiting.
- The host keeps each turn's result, the reply or the error, until a call prints it, and then for 16 more
  turns. A result counts as printed once the host has written it to the caller's socket; a caller that is
  killed after that write can still lose it. `rede send` and `rede answer` wait for their own turn's result, so a call that timed out and a
  later turn cannot swap replies. `rede wait` prints the oldest result no call has printed yet.
- A write to an agent's input that fails or takes over 30 seconds stops that agent, since its input may
  hold part of a line. The `send` or `answer` reports the failure, and the session shows as stopped.
- `rede wait` on an idle session with no such result prints the last reply again.
- Each session folder, `sessions/NAME/`, holds `record.json`, `grant.md`, `agent.log` (the agent's
  stderr), and for Claude `instructions.md`, for Codex `codex-home/`.

### Agent launch

- The host starts each agent without the supervisor's session variables: `CLAUDECODE`, `CLAUDE_PID`,
  `CLAUDE_EFFORT`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_CODE_CHILD_SESSION`, `CLAUDE_CODE_CHILD_NOTES_DIR`,
  `CLAUDE_CODE_MESSAGING_SOCKET`, `CLAUDE_CODE_MESSAGING_TOKEN`, `CLAUDE_CODE_BRIDGE_SESSION_ID`,
  `CLAUDE_CODE_SESSION_ATTENDED`, `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_EXECPATH`,
  `CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS`, `CODEX_CI`, `CODEX_PERMISSION_PROFILE`, `CODEX_SANDBOX`,
  `CODEX_SANDBOX_NETWORK_DISABLED`, `CODEX_SESSION_ID`, `CODEX_THREAD_ID`, `CODEX_TOOL_CALL_ID`,
  `CODEX_VERSION` and `CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS`. Other variables, such as
  `CLAUDE_CONFIG_DIR` and `ANTHROPIC_API_KEY`, stay. Each agent gets the variables of the `rede start`
  that started it, not the host's, so two supervisors with different homes share one host. The `claude` or
  `codex` program comes from that call's `PATH` too; relative `PATH` entries are skipped.
- Claude gets the grant through `--append-system-prompt-file` and the instructions through
  `--append-system-prompt`: two separate parts of its system prompt.
- Claude's instructions are the user's global files (`$CLAUDE_CONFIG_DIR/CLAUDE.md`, then
  `$CLAUDE_CONFIG_DIR/rules/**/*.md` in name order), then the repository's root `CLAUDE.md`, else its
  `AGENTS.md`. Each file's `@path` imports follow it, outside code, resolved from that file's folder. Code is
  inline code, a fenced block, or a top-level indented block after a blank line; an indented block inside a
  list item or a block quote is not detected, so an import there counts; a
  token that names no file is not an import. Each file comes once, so a cycle ends. The text is rebuilt at
  each launch.
- Claude cannot sign in under a test-only `CLAUDE_CONFIG_DIR`: the turn fails with "Not logged in".
- Codex runs with `sandbox: "read-only"`, so a write needs an answer. For a write, Codex often asks
  for a `permissions` grant instead of a file change; allowing it covers the rest of that turn, so later
  writes in the same turn bring no prompt.
- A Codex session home gets the user's top-level `model` and `model_reasoning_effort` as `-c` overrides,
  and nothing else from the user's `config.toml`. The value must be a string on one line, in single or
  triple quotes. A line inside a multiline string, array or inline table is part of a value, so it gives
  no override.
- After each Codex turn, that session's `auth.json` must still be a link to the user's file, or the turn
  fails. Before each `rede start -a codex`, the host checks every Codex session that is not still starting.
  A replaced link, a missing session home, or a record that does not name the user's file fails the start,
  with the command that recovers.
- A command that needs no write, such as `parle version`, runs in Codex's read-only sandbox with no prompt.
  A user rule shows its effect only on a command that needs more, such as `./build.sh` writing a file.
- A Codex deny carries no reason to the agent; the reason stays in the session record.
