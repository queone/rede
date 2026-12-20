# AC3 A launchd daemon runs each new gavel release, and rede notes warns when it is down

## Summary

`rede daemon` runs under launchd and watches `gavel`'s tags under the root. When a new
release tag appears, it runs the same event as `rede event gavel TAG`, within the AC2
limits, so the notes appear with no one at the keyboard. `rede daemon plist` prints the
launchd service file. `rede notes` prints one warning line when the daemon is down, such
as "rede daemon not running since 14:10; notes may be stale".

## In Scope

- `cmd/rede/main.go`, `cmd/rede/help.go`, new `cmd/rede/daemon.go`, `internal/notes`: two
  new commands.
  - `rede daemon`: runs until stopped, and holds `daemon.lock` in the state folder while
    it runs; a second daemon on the same state folder exits 1 and names the first's
    process ID.
  - Every 60 seconds it lists `gavel`'s `vX.Y.Z` tags with `git tag` and writes
    `daemon.json`: its process ID, start time, check time and interval. The check is a
    local read; it never calls the model.
  - Its first scan that succeeds under a root saves those tags as the root's baseline in
    `daemon/ROOTKEY.json`, in one rename, and runs no event for them. A scan that fails
    changes nothing and is logged once until a scan succeeds.
  - A tag is waiting when it is not in the baseline, its event is not done, and the log
    has no call start for it. Each check runs the waiting tags, lowest version first,
    through the AC2 event; whatever the tag names at that moment is the release, and a tag
    deleted before its turn is dropped. Under the event lock, the daemon checks again that
    the log has no call start for the tag, so each tag gets at most one paid call from the
    daemon.
  - A tag whose event stops before its call starts, such as for the daily cap, the input
    cap, the event lock or an unreadable release, stays waiting and is tried at each
    check; each such stop is logged once for the tag a local day, and it holds up no other
    tag. A tag whose call starts and whose event is not done is not tried again.
  - `rede log` adds one line for each event with a call start and no done event, with the
    command that runs it: "not done: gavel v1.6.0; run rede event gavel v1.6.0". Its
    counts are unchanged.
  - SIGTERM or SIGINT ends a running call's process group, as in AC2, then the daemon,
    which logs its stop.
  - `rede daemon plist`: prints a launchd user agent that runs this `rede`'s absolute path
    with `daemon`, at load and kept alive. It passes the caller's `PATH`, the root and
    state folder as resolved absolute paths, and `CLAUDE_CONFIG_DIR` when set; its output
    goes to `daemon.out` in the state folder. It writes nothing.
- `rede notes`: before its notes, one line on stderr, with exit 0, even when it prints no
  note. A held `daemon.lock` means the daemon runs, and gives no line. Otherwise:
  - no `daemon.json`: "rede daemon has not run; notes may be stale";
  - else: "rede daemon not running since HH:MM; notes may be stale", the last check time,
    with its date when it is not today.
  - An error that `rede notes` already reports still exits 1.
- The log gets daemon start, daemon stop, scan failure, baseline and stop-before-call
  lines.
- `README.md`: create the state folder with mode 0700, then install, check and remove the
  service with `rede daemon plist`, `launchctl bootstrap`, `launchctl print` and
  `launchctl bootout`. `arch.md` Behavior: the daemon, its state and the warning.

## Out Of Scope

- Events from commits or other files, and releases of repositories other than `gavel`.
- `rede` writing `~/Library/LaunchAgents` or running `launchctl`; the Director installs
  the printed file.
- One daemon for more than one root; run one per state folder.
- An attacker with write access to the state folder or the user's LaunchAgents folder.

## Acceptance Tests

Automated tests use the fake claude from AC2, shorten the interval with
`REDE_TEST_DAEMON_INTERVAL`, and set the daemon's clock with `REDE_TEST_NOW_FILE`.

**AT1** [Automated] [Pre-release gate] — A first start with gavel tags v1.3.0 to v1.5.0
makes no call, saves the three as the baseline, writes `daemon.json` with its process ID,
logs its start and baseline, and leaves `rede log`'s counts as they were.

**AT2** [Automated] [Pre-release gate] — v1.10.0 then v1.9.0, made between two checks,
give one call each, v1.9.0 first, each published as `rede event` would; a non-version tag
gives none.

**AT3** [Automated] [Pre-release gate] — With 20 calls logged today, a new tag makes no
call over 3 checks and logs one refusal; after the daemon's clock passes local midnight,
it makes exactly one call.

**AT4** [Automated] [Pre-release gate] — A failed call is not tried again over 3 checks,
and `rede log` prints its "not done" line; a tag whose call start a killed daemon logged
gets no call after a restart.

**AT5** [Automated] [Pre-release gate] — A second daemon exits 1 naming the first's
process ID. With the event lock held by hand, a new tag makes no call; one deleted then is
dropped; after the lock is freed, one runs. A call start logged for the tag while the lock
is held stops the daemon's call.

**AT6** [Automated] [Pre-release gate] — SIGTERM, and SIGINT, during a stalled call each
kill the call's group, end the daemon and log its stop.

**AT7** [Automated] [Pre-release gate] — A gavel folder missing at first start saves no
baseline and logs one failure over 3 checks; once it is back, the first good scan sets the
baseline and runs nothing. A failed scan after the baseline keeps it.

**AT8** [Automated] [Pre-release gate] — With an unreadable v1.6.0 release and a good
v1.7.0, v1.7.0 gets its call and v1.6.0 logs one stop over 3 checks.

**AT9** [Automated] [Pre-release gate] — `rede notes` prints on stderr exactly one "has
not run" line with no `daemon.json`; one "since" line with the date for a stopped daemon
checked yesterday; and none while the lock is held, with no `daemon.json` or an old check
time. Stdout is empty with no note; the exit is 0, and 1 outside a repository.

**AT10** [Automated] [Pre-release gate] — `rede daemon plist`, run with only
`XDG_STATE_HOME` set, passes `plutil -lint`, holds the absolute `rede` path, `daemon`,
`RunAtLoad`, `KeepAlive`, `PATH`, the resolved root and state paths and the output path,
and leaves the state folder as it was.

**AT11** [Manual] [Pre-release gate] — With the real `claude` and the user's
`CLAUDE_CONFIG_DIR`, a new state folder and a scratch root of clones of `gavel`, `mud`,
`bits` and `nod`, without `gavel`'s v0.67.0 tag and with mud's planted AC from AC2, the
service loads with `launchctl bootstrap`. After the baseline line, making the tag again
gives a call start within 2 minutes, then a published event.

**AT12** [Manual] [Pre-release gate] — After `launchctl bootout`, `rede notes` in the
scratch `mud` clone prints the "not running since" line.

## Status

`PENDING` — awaiting user authorization to begin implementation.

Open for the Director: the 60-second tag check, instead of the design's "never on a
timer"; and `gavel` release tags only, with commits and other repositories' releases left
for a later AC.
