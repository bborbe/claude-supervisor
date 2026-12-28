# The reconcile endpoint

`POST /api/1.0/reconcile` is the vault-ui card's session-control nudge. The card
writes only the page's wanted state (`running`, `mode`) through vault-api and
then calls this route; the route reads the page's wanted state, compares it with
the row's actual session state and closes, opens, switches or leaves the row
alone.

The decision is one shared function — `DecideReconcile` in `pkg/reconcile.go` —
that the flagged tick also runs: its reopen decision (`decision` in
`pkg/flagged_tick.go`) and its auto-close pass (`closableRow` in
`pkg/flagged_rows_vaultapi.go`) call the same function, so the nudge and the
2-minute tick cannot disagree about what a page's `running` field asks for. The
nudge is only latency.

## Request

```json
{"vault": "<vault name>", "kind": "task|goal|topic", "name": "<page title>", "now": false}
```

`now` is the optional one-shot force flag the card's Force stop sends. When
`now: true` and the decision is `close`, the row's session is force-closed
mid-turn with no guards (see **close** below). It lives only on the request and
is never stored on the page; a request without it (or `now: false`) runs the
guarded close. A page that still says `running: true` is never closed by it. On an
operator-flagged row `now` drops the flag's override, so the page's own `running`
decides: the card writes `running: false`, nudges with `now: true`, and the session is
force-closed; an absent session is not opened. The flag stays set, so the next tick
reopens the row. Removing the flag in the same write ("Unflag and stop") keeps it down.

A body that is not JSON, a `kind` other than `task`, `goal` or `topic`, an empty
name or vault, a vault beginning with `-`, a value with a line break, or a vault
or name longer than 512 bytes is `400` (`{"error": {"code", "message"}}`) and
nothing is read or written. A method other than `POST` is `405`, a non-loopback
caller `403`, a non-JSON content type `415`. The route shares the fleet routes'
gate (`prepareFleetRequest`) and clears the write deadline, because an open or a
close can outlast the server's 60 s WriteTimeout.

## The decision

The page is read through `vault-cli <kind> get -- <name> <key>` (the file
itself), never through vault-api's cached row list: the card writes `running`
through vault-api's queued write and nudges this route immediately, so a cached
row would show the pre-write value for up to the read-cache TTL. `status` runs
first and is the page-existence check; a failed read is
`refused:page-unreadable`.

`DecideReconcile` takes these facts and returns `open`, `close`, `switch` or
`none`, first match wins:

| Fact | Value |
|---|---|
| `Running` / `RunningSet` | the page's `running:` frontmatter value, and whether the page carries the key |
| `OperatorFlagged` | the operator's flag keeps the row running: `flag: true` with `flag_set_by` `operator` or `legacy`, on a page that is not finished (`FlagKeepsRunning`, `pkg/reconcile.go`). An agent-set or unrecorded flag does not count |
| `Terminal` | `status: completed` or `aborted` |
| `Force` | the request's `now` |
| `Actual` | `live`, `absent` or `unknown` — the liveness verdicts for the row's recorded session (or, for a goal or topic with no recorded session, a live manager by name) |
| `HoldOrDeferred` | `status: hold`, or a `defer_date` beyond `DeferredAutoCloseFloor` |
| `Mode` | the page's `mode:` frontmatter value — the wanted mode, `headless` or `interactive` |
| `ActualMode` | the live session's actual mode — the registry entry's entrypoint (`cli` = interactive, `sdk-cli` = headless), else the child table's `mode`; `unknown` when neither names it |

1. `HoldOrDeferred` → `close` when a session is live, otherwise `none`. Hold and
   a future defer keep a row down whatever `running` says.
2. No `running` key and no operator flag → `none`. An absent key is not a stand-down.
   A finished page (`completed`, `aborted`) never counts as running, flagged or not: a
   leftover `running: true` on it is also `none`, and `running: false` closes as in 4.
3. `running: true`, or `OperatorFlagged` without `Force` whatever `running` says → `open` when `Actual` is `absent`; `switch` when `Actual` is
   `live` and both `Mode` and `ActualMode` are known modes and differ; `none`
   when live and they agree, or either is unknown.
4. `running: false`, not kept running by the flag → `close` when `Actual` is `live`; `none` otherwise.

## What each action runs

- **close** — `Stopper.CloseStopGuarded` (`pkg/managerfleet/stop.go`): the Stop
  click's own closer and one-at-a-time slot, with the task gate dropped because
  the page stays in progress and every other guard kept — a busy target is
  refused `refused:busy-target`, not killed, and the next tick retries. It
  writes nothing: the card already wrote `running: false`. A refused close is
  retried by the tick's auto-close pass on the next tick.
  When the request carries `now: true`, the close runs `Stopper.CloseStopForced`
  instead: the same one-at-a-time slot with every guard skipped — a
  wrapper-spawned child is SIGKILLed through the child table regardless of busy
  or gate state, and any other session is SIGTERMed on the harness-registry pid
  (identity-checked), the same close `StopForce` runs without its `running`
  write. It writes nothing to the page.
- **open** — `OpenExecutor.OpenTick` (`pkg/open_executor.go`): the same open
  decision `POST /api/1.0/open` and the flagged tick run — resume the recorded
  session, or create one — in the wanted mode. The row carries the page the
  surface read fresh through `vault-cli` (`OpenRow.Page`), so the open decision
  never reads the cached vault-api row — which can still show `running: false`
  for up to the read-cache TTL and would park the row `refused:parked` on a
  stale value. It does not consult the tick's `recently-spawned` ledger guard,
  so an operator toggle is never held for 90 minutes; the open decision's own
  park guard still refuses a sleeping row `refused:parked`.
- **switch** — `Restarter.RestartSession` (`pkg/restart_http.go`, the same verb
  `POST /api/1.0/restart` and the `restart_session` MCP tool run): kill the
  session's process and resume the same session id in the page's wanted mode.
  The restart's own guards apply — a busy session is refused
  `refused:busy-target`, not killed, and the next nudge or tick retries, which
  is how a headless-to-interactive switch waits for the current turn to end.
  The tab spawner's own refusals (vault, launcher, role, window) are asked
  before the kill, so a switch refused by one of them leaves the session running. A
  switch whose nudge was dropped or refused is retried by the flagged tick's
  mode-switch pass on a later tick through the same `switchSessionMode` helper.
  A switch to `headless` on a task row
  carries the opening turn `/vault-cli:work-on-task "<name>"` (the same command
  the restart composes from the session's own task for an agent row, so a row
  whose role is not agent switches too; goal and topic rows carry none). The
  restart reply is the result's detail. The page is not written: the card
  already wrote `mode`.
- **none** — nothing runs.

The tick's side is the same function: the reopen decision admits a row when
`DecideReconcile` says `open` (the tick's eligible set is the wanted state — a
flagged row wants running, and the `running` union says `running: true`), and
the auto-close pass closes a row when it says `close` — a held row, a deferred
row, or a `running: false` row without the operator's flag and with a live session. A
`running: false` row uses `CloseStopGuarded`; a held or deferred row keeps
`CloseGuarded`. The tick's candidate set comes from a cached list, so it re-reads a
`running: false` row's page before closing it: see
[`eligibility-predicate.md`](eligibility-predicate.md) § Auto-close.

The tick's reconcile facts also carry the wanted and actual mode: `FlaggedRow.Mode`
is the page's `mode:`, and `FlaggedTick.ModeLiveness` measures a live session's
actual mode through the same `LiveVerdictLiveness` the endpoint reads. When
`DecideReconcile` says `switch`, the tick re-reads the page first through the
optional `WantedModeConfirmer` half of `WantedRows` (`ConfirmWantedMode`, which
reads ConfirmWanted's fields plus `mode`) and runs `DecideReconcile` again on
the fresh page and the measured actual mode. The cached list row can still carry
the old `mode` after a board click, and switching on it would undo the
operator's switch. Only when the fresh page still asks for a switch does the
tick run the same `switchSessionMode` helper the endpoint runs (same restart
primitive and guards) with the page's wanted mode; a page that no longer wants
the switch is skipped as `page-changed` (`result=skipped:page-changed`), and an
unreadable page refuses the switch (`result=refused:page-unreadable`). Every
attempt logs one `flagged-tick mode-switch vault=… kind=… name=… session=…
mode=… actual_mode=… result=… detail=…` line carrying the wanted mode, the
session's measured actual mode and the result, and skips the row — so a dropped
nudge, or a nudge refused `busy-target` while the session was mid-turn, lands on
a later tick. A refusal is not retried inside one tick; the next tick's same
decision is the retry. The read-only `/api/1.0/openable` path reports
`mode-switch` without calling the restarter.

## Response

Every well-formed request that gets its turn is `200`:

```json
{
  "vault": "v", "kind": "task", "name": "T",
  "running": true, "running_set": true, "session_id": "<sid or empty>",
  "mode": "<page mode or omitted>", "actual_mode": "<measured mode or omitted>",
  "action": "open | close | switch | none",
  "result": "opened | closed | switched | noop | refused:<token>",
  "detail": "…",
  "forced": true
}
```

`running` and `running_set` are the page's own values, never the flag's override.

`forced` is present (`true`) only when the request carried `now: true`; the
close leg then ran unguarded.

A refusal token passes through verbatim from the leg that refused: the close
guards' tokens (`refused:busy-target`, `refused:gate-held`, …), the open
decision's tokens (`refused:parked`, `refused:spawn-refused`, …), or one of this
route's own:

- `refused:page-unreadable` — the page or vault could not be read.
- `refused:vault-mismatch` — the row belongs to another vault family.
- `refused:liveness-unreadable` — the actual state could not be measured;
  nothing is opened or closed on no evidence.

## Log line

Every reconcile writes one line to the daemon log:

```
job=reconcile action=reconcile vault=<v> kind=<k> name="<page>" session=<sid or -> running=<true|false|unset> mode=<page mode or -> actual_mode=<measured mode or -> force=<true|false> decision=<open|close|switch|none> result=<result> detail="<first 200 chars>"
```

`force=true` marks a request that carried the one-shot `now` flag; its detail
says what the unguarded close did (for a wrapper-spawned child: `… killed
(forced, it was generating)`).

Name and detail are Go-quoted, so the line stays one line. The open leg also
writes its own `open: row=…` line; the close leg does not log a second line.

## Idempotent

A second call re-reads the page and the actual state and reaches the same
decision: a row already opened reads `already live` and does nothing, a row
already closed reads `no live session to close` and does nothing.
