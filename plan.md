# rede Plan

## Ideas To Explore

Highest IE number used: 5

### Deferred

### Open

- IE1: Let a Codex session supervise. A Codex supervisor's sandbox cannot reach the host's Unix socket, so
  add a narrow `rede.rules` that allows every `rede` command except `rede serve`, then cover the
  Codex-supervisor pairs with Claude and Codex implementers (the Director, 2026-12-18).

- IE2: Let the grant refuse prompts itself: `rede` denies an action the grant rules out, such as a release
  without the Director's relayed word, before the supervisor sees the prompt (the Director, 2026-12-18).

- IE3: Resume sessions after a host restart. Today a host that starts marks every saved session stopped;
  resume each agent's session from its saved ID instead (the Director, 2026-12-18).

- IE4: Let an implementer reach its supervisor first, such as to ask a question or report a finding, not
  only answer the supervisor's turns (the Director, 2026-12-18).

- IE5: Add a host test that holds a live `send` or `answer` before it reads its result, lets another turn
  end, then releases it and checks that it gets its own turn's result. Today the tests resume the late
  caller through `wait` (the Director, 2026-12-18).
