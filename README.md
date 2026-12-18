# rede

`rede` lets a supervisor agent direct an implementer agent in one repository. The supervisor starts the
implementer, sends it a task, reads its reply, and answers each permission prompt it raises, all through
`rede` commands. A permission prompt is the agent's request to run a tool that needs consent, such as a file
write or a shell command.

## Why

One agent session can supervise work in several repositories, but only if it can start other sessions and
see every action they want to take. `rede` runs each implementer headless under a background host, gives it
a standing grant for its repository, and sends every permission prompt to the supervisor. The implementer
takes its instructions from its repository's files and the user's global instructions, and its approvals
only from `rede`: no user or repository setting approves an action for it.

In this release the supervisor must be Claude. The implementer can be Claude or Codex.

## Start

Install it with Go:

```sh
go install github.com/queone/rede/cmd/rede@latest
```

Then, from the supervisor's session:

```sh
rede start -a claude -n app1 ~/code/app
rede send app1 "Add a test for the parser"
```

`rede send` prints `reply` and the reply text, or `prompt ID TOOL TARGET` and the input for each waiting
prompt. Answer each prompt with `rede answer app1 ID allow` or `rede answer app1 ID deny -r REASON`.

Allowing a Codex `permissions` prompt grants those permissions for the rest of that turn.

### Usage

```text
rede v0.1.0
Start agent implementer sessions and pass their permission prompts to a supervisor
github.com/queone/rede

Usage
  rede COMMAND [OPTIONS] [ARGUMENTS]

Commands
  start -a AGENT -n NAME REPO
    Start the host if it is not running, then start a claude or codex implementer
    named NAME in REPO, the root of a Git work tree. Print the name and the agent's
    session ID. Write the session's files in the state folder.

  send [-t DURATION] NAME TEXT
  send [-t DURATION] -f FILE NAME
    Send TEXT, or the text of FILE, to NAME as one turn, then wait as rede wait does.
    Update NAME's record in the state folder.

  wait [-t DURATION] NAME
    Wait until NAME's turn ends or a permission prompt waits. Print reply and the
    reply text, or one prompt ID TOOL TARGET line and its input per waiting prompt.
    Change no files.

  answer NAME ID allow|deny [-r REASON] [-t DURATION]
    Answer NAME's waiting prompt ID, then wait as rede wait does. Record the answer
    and REASON in NAME's record.

  list
    Print each session's name, agent, state and repository. Change no files.

  stop NAME
    End NAME's agent process and keep its record. Update the record.

  serve
    Run the host in the foreground; rede start runs it in the background. Write the
    socket and the session records in the state folder.

  help
    Print this help. Change no files.

  version
    Print the version. Change no files.

Options
  -a, --agent AGENT          The agent to start: claude or codex.
  -n, --name NAME            The session's name.
  -f, --file FILE            Read the turn's text from FILE.
  -t, --timeout DURATION     How long to wait, such as 90s or 10m (default 10m).
  -r, --reason REASON        Why the prompt is allowed or denied.
  -v, --version              Print the version. Change no files.
  -h, -?, --help             Print this help. Change no files.

Environment
  REDE_STATE                 The state folder (default $XDG_STATE_HOME/rede, else
                             ~/.local/state/rede).
  CLAUDE_CONFIG_DIR          The Claude agent home (default ~/.claude).
  CODEX_HOME                 The Codex agent home (default ~/.codex).

Examples
  rede start -a claude -n app1 ~/code/app
  rede send app1 "Add a test for the parser"
  rede answer app1 1 allow
  rede answer app1 2 deny -r "Write only inside the repository"
  rede stop app1
```

## Governance

[`AGENTS.md`](AGENTS.md) states the working rules for the Director and agents.
