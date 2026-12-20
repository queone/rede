# rede Plan

## Ideas To Explore

Highest IE number used: 7

### Deferred

### Open

- IE6: Run `rede` as a daemon that wakes on new tags and commits in the repositories under
  the root, with a launchd service, and make `rede notes` print one warning line when the
  daemon is down, such as "rede daemon not running since 14:10; notes may be stale" (the
  Director, 2026-12-18). Its plan is parked as written in
  `gavel/ac3-daemon-runs-gavel-releases.md`, with two questions open: a 60-second tag
  check instead of "never on a timer", and `gavel` release tags only (the Director,
  2026-12-18).

- IE7: Tighten four tests of the gavel release notes: check a fact left out for the input
  cap through `rede event`, not only in the render unit test; write the call limits out in
  the test, not the production constants; give `rede log`'s test nonzero refused and
  closed-as-useful counts; check the exact content hash of a working-tree file fact (the
  Director, 2026-12-18).
