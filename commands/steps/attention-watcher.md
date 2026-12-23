---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Attention watchers

When: every tick — no `Monitor` to arm: the wake arrives as an `attention gate: <item-id>` line typed into this pane by `attention-controller`'s wake job; admit via `claude-wrapper gate-admit`, then dispatch

  - **The push arrives; there is no arm to place.** `attention-controller`'s wake job watches the store and types `attention gate: <item-id> (<session>): <label>` straight into this pane — one line per newly-gated session, and `attention cleared: <sid8>` when a gate leaves the set. ⚠️ **That line IS the wake: no `Monitor`, no poller, no ownership-filter process.** The ownership filtering it replaced — peer drop, dead-manager keep, the `foreign-goal` and `role-human` exclusions, and the fleet routing of unowned rows — now runs in-process in that job, which is why a manager is woken for its own workers and not for another goal's. ⚠️ **A manager that arms nothing is not deaf:** the line is typed into the pane, so it wakes the model directly; a `Monitor` on top would be a second reader of the same signal.

  - **On every feed line carrying an `hst:<item-id>` token — or a pane-typed `attention gate: <item-id>` line — ADMIT each token first (`claude-wrapper gate-admit`), then dispatch the gate answerer IMMEDIATELY for every token that admits — in the turn that line woke, never at the next round:**

    ⚠️ **Admission is a program, not a judgement, and it runs before the dispatch — that is the whole point of it.** Run `claude-wrapper gate-admit <token>` once per token on the line. It prints exactly one verdict and exits 0 only on `admit`:

    | verdict | what to do |
    |---|---|
    | `admit` | hand that token to the gate answerer below |
    | `skip \| not a store item` | drop the token — the store never held it |
    | `skip \| session has no open items` | drop the token — the session is real but holds nothing open |
    | `skip \| acknowledgement card` | skip the gate-answerer dispatch — no answerer kind accepts an ack card (`answer_mechanism: ack`, or `message` + `interrupt_class: ack`); read the card yourself (restart a lapsed manager, run a compaction) |
    | `skip \| registry unreadable`, `skip \| store unreadable` | drop the token this turn and say so in the turn's report — the check could not read its input |

    ⚠️ **A session token that resolves to open items is `admit`, and must be dispatched.** `attention gate: <sid8>` lines name a session prefix, not an item id (`ManagerGateRecord` carries no ItemID), and the admission expands it to that session's open items. Dropping a session-shaped token as "not a store item" is the regression that left 231 of 239 woken manager-tier gates unevaluated (measured 2026-11-29) — the program exists so that call is made against the store, never from the token's shape. A line whose every token skips costs nothing: no agent, no turn.

    ⚠️ **The wake line and the dispatch must name the same shape, and this file is the only place that contract is written down.** The job types `attention gate: <item-id>` (`managerWakeLinePrefix`, `pkg/manager-wake-job.go`), and `agents/gate-answerer.md` accepts that token as well as `hst:`. A dispatch rule keyed on `hst:` alone — or an answerer that skips anything without that prefix — goes **silently inert**: the wake still arrives and nothing answers it. `hst:` is kept in the rule because a manager may still have an older feed line in flight; it is no longer produced by this plugin.

    ```
    Task tool with:
      subagent_type: 'supervisor:gate-answerer'
      run_in_background: true
      prompt: 'Manager session: <this-session-id>
               Gates: <every hst:<item-id> token on the line, and every item id in an `attention gate: <item-id>` line>'
    ```

    ⚠️ **ONE background dispatch per line, and nothing else for that line in this turn** — a `--digest` line carrying several `hst:` tokens hands them all to the one agent. A re-arm re-emits every still-open gate; dispatch anyway, once admitted — the check's per-manager ledger (`${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/gate-answer/<this-session-id>.json`) makes an item this manager already judged or left a `skip` for its lifetime, so a re-emission costs one cheap agent turn and never a second answer. The agent takes four card kinds — **permission**, a worker's closer **`pick —`**, a headless worker's routine **`command-approval:`**, and a headless worker's parked **`AskUserQuestion`** (the `question` kind). A **permission** card it checks mechanically (`claude-wrapper gate-answer-check`: open, no operator hold, not `operator`-tier, a worker this manager spawned or adopted, a parked wrapper question, exactly one readable brief), judges on `docs/permission-allowlist.md` § *How a manager applies it*, and answers `allow` — the claude-wrapper daemon delivers it to the headless child (carrier `claude-wrapper:board`). A worker's closer **`pick —`** card, a headless worker's routine **`command-approval:`** card and a parked **question** card are answered with their one recommended option while `PICK_ANSWERING_ENABLED` is true (`pkg/gateanswercheck`) — it is, now that the carriers render a manager's answer in the manager's voice (`docs/permission-allowlist.md` § *A worker's closer pick*). Answers go through `claude-wrapper gate-answer-check --answer --expect <hash>`, which refuses unless the re-check still reads the call that was judged (the daemon then settles the worker's current park; the answer-vs-deadline race the retired hold carried no longer exists — nothing is withheld, so nothing can be posted after an answer); anything else is left for the operator. It never answers an `operator`-tier gate, an `mcp__*` / `WebFetch` / `Agent` call, a write outside the worker's cwd and `/tmp`, or unseen code (a script file, an inline program, a launcher), and never denies a permission (a question's answer is `deny` + its label — the answer, not a denial). Its report arrives as a background notification; act on it only when it names a `recorded, not delivered` answer. A bare pane id (a tab worker's gate) is not dispatched — it keeps the relay path below.

    ⚠️ **The answerer's own contract is in `agents/gate-answerer.md`, not restated here.** It checks each item mechanically (`claude-wrapper gate-answer-check`: open, no operator hold, a worker this manager spawned or adopted, not `operator` tier, exactly one readable brief), judges on `docs/permission-allowlist.md` § *How a manager applies it*, answers `allow` through `claude-wrapper gate-answer-check --answer --expect <hash>`, and never denies a permission. A worker's closer `pick —` card, a headless worker's routine `command-approval:` card and a parked `AskUserQuestion` are all answered under that rubric. Anything it will not answer is left for the operator.

    ⚠️ **`attention cleared: <sid8>` is the other line the job types**, and it means a gate LEFT the set — it is not progress until confirmed. The ownership rules that decide which manager a line reaches (peer drop, dead-manager keep, `foreign-goal`, `role-human`, fleet routing) have one home: `pkg/manager-wake-job.go`'s `keeps()`, with `pkg/session-goal-scope.go` supplying the vault's answer. The reconciled rule and the exact line shapes are also in `the Manager Session runbook` § Cadence mechanics.
