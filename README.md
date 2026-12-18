# rede

`rede` reads the repositories under one folder and tells each one about a release that affects it. When
`gavel` makes a release, `rede event` gathers facts about the release and about each repository that adopts
`gavel`, asks Claude which of them need to know and why, and writes a note for each. A session in that
repository reads its notes with `rede notes`.

`rede` only reads the repositories. It writes nothing but its own notes and log, in its state folder.

## Why

A change in one repository can matter to another, but the agent working in a repository rarely looks outside
it. `rede` looks for it: a note says why this repository needs to know, and cites the facts that show it.
A note is advice. The agent that reads it checks its evidence, and asks the Director before it acts on a
suggested step.

## Start

Install it with Go:

```sh
go install github.com/queone/rede/cmd/rede@latest
```

Claude Code must be installed and signed in, with `claude` on `PATH`. The repositories sit directly under
`~/code`, or under the folder that `REDE_ROOT` names.

After a `gavel` release, run:

```sh
rede event gavel v0.67.0
```

Then, in a repository the release affects:

```sh
rede notes
rede close 3f2a9c1b0d4e useful "updated check.sh before the update"
```

`rede log` shows what the notes cost and how many proved useful.

### Upgrade from v0.1

Version 0.1 ran a background host. Before you install this version, read the process ID in `host.pid` in the
state folder, check with `ps -p PID -o command=` that it is a running `rede serve`, stop it with
`kill PID`, and check that it has exited. The old session records stay in the state folder, unused.

### Usage

```text
rede v0.1.1
Advise each repository under one folder on the releases that affect it, read-only
github.com/queone/rede

Usage
  rede COMMAND [OPTIONS] [ARGUMENTS]

Commands
  event REPO TAG
    Read the facts about REPO's release TAG and about each repository under the
    root that adopts it, make one read-only Claude call, and write a note for each
    repository that needs to know. REPO must be gavel. Change no repository; write
    the notes and the log in the state folder.

  notes [-a]
    Print the open notes for the repository that holds this folder, which must sit
    directly under the root, that this session has not seen. Record them as seen in
    the state folder. Print nothing when there is nothing new.

  close ID useful|wrong REASON
    Close note ID as useful or wrong, with REASON. Write the note and the log in
    the state folder.

  log
    Print the counts of events, calls, notes and closes, and the spend. Change no
    files.

  help
    Print this help. Change no files.

  version
    Print the version. Change no files.

Options
  -a, --all                  Print every open note, seen or not.
  -v, --version              Print the version. Change no files.
  -h, -?, --help             Print this help. Change no files.

Environment
  REDE_ROOT                  The folder that holds the repositories (default
                             ~/code).
  REDE_STATE                 The state folder (default $XDG_STATE_HOME/rede, else
                             ~/.local/state/rede).
  REDE_SESSION               The session that reads notes (default
                             $CLAUDE_CODE_SESSION_ID, else $CODEX_THREAD_ID).

Examples
  rede event gavel v0.67.0
  rede notes
  rede close 3f2a9c1b0d4e useful "updated check.sh before the update"
  rede log
```

A session in a sandbox that cannot write the state folder, such as Codex's, still reads its notes, but
`rede notes` shows them again next time, and `rede close` needs approval to run outside the sandbox.

## Governance

[`AGENTS.md`](AGENTS.md) states the working rules for the Director and agents.
