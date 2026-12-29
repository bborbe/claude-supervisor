# The eligibility predicate

`claude-wrapper`'s flagged reopen tick does not decide which rows are eligible.
It asks **vault-api** for them — the eligible set is computed by vault-api's own
index and flag/due filters — and then resolves each row's branch and provenance in
Go (`pkg/flagged_rows_vaultapi.go`).

This page is the contract for the fields the tick consumes and the rules it
applies to them. It exists because a field renamed on the vault-api side would
decode to a Go zero value **silently**, opening or refusing the wrong rows with no
error.

## Where the predicate lives

| | |
|---|---|
| Eligible rows | vault-api's list projection, filtered by `flag=true&status=in_progress&due=now` |
| Per-row enrichment | vault-api's typed list projection (`role`, `mode`, `flag_set_by`, `cwd`, `defer_date`, `blocked_by`, `managed_by`, `goals`, `phase`, `running_set`); the record endpoint is read for the task body alone (ProgressHash, Met, progress tail) |
| Branch + provenance rules | `pkg/flagged_rows_vaultapi.go`, `pkg/flagged_branch.go`, `pkg/flagged_refused.go` |
| Read cost | one list request per kind + one record body read per eligible task |
| Ownership | vault-api owns the index; claude-wrapper owns the rules |

The tick bounds the read with a timeout (`predicateTimeout`, 25 minutes) and
abandons a hung read rather than stalling every later tick.

## The row cache and the served-set bound

The read is expensive (measured 18.8 minutes wall against 75 seconds of CPU on
2026-11-12), so it does not run on the tick's critical path. `refreshLoop`
(`pkg/flagged_tick.go`) keeps the row set warm and the tick serves the most
recent successful read. A failed read never discards the last good set; it costs
freshness, not the tick.

**The read is phase-locked to the tick.** The first read starts `serveGrace`
(30 seconds) before the second tick, and every later read starts exactly one
tick interval after the previous one — so start-to-start is the tick interval
whatever a read costs, and each read begins `serveGrace` before the tick it
feeds. The read's own cost is deliberately **not** part of the schedule:
deriving the cadence from it makes the read fire more often than the tick and
slide out of phase. A read slower than `serveGrace` lands after its tick, which
then serves the previous set and reports the age via `rows_age=`. Before 2026-11-24 the read and the tick shared one
period, and a row flagged just after a read waited for the next read *and* the
tick after it — up to two intervals. Measured: a row flagged at 13:19:41 was
absent from the 13:30:46 tick because the read behind it started at ~13:15:48.

**Maximum served-set age: one tick interval plus `serveGrace`**
(`servedSetMaxAge`). The bound is a **log threshold, not a refusal**: a read
slower than the grace still lands late, and the tick serves the previous set
rather than skipping. The tick line therefore carries `rows_age=`, and a set
older than the bound also logs:

```
flagged-tick stale rows: served set read <age> ago, over the <bound> bound
```

`rows_age=` is the served set's age; `read_duration=` is how long the read took.
They answer different questions — a fast read can still serve an old set.

A row set persisted by a previous process is separately bounded by
`cacheMaxAge` (`2 × ReadTimeout + interval`, 65 minutes today) when it is
restored at start; an older one is refused and logged as `cache refused`.

## Fields the tick consumes

The source returns one row per eligible page. These are the fields the tick
reads; everything else is ignored.

| Field | Meaning | How the tick uses it |
|---|---|---|
| `kind` | `task`, `goal` or `topic` | The row's identity in the log line, and the never-opened gate: only a `task` is opened fresh |
| `vault` | The Obsidian vault the row lives in | Passed to the spawner, which resolves the launcher from it |
| `name` | The row's title | Passed to the spawner as the tab label |
| `role` | `agent`, `manager` or `human` | `human` rows are ordered first; the role's window is named `Direct` |
| `mode` | `headless` or `interactive` | Passed verbatim to `CheckWorker` — **never defaulted**, because an empty mode takes no mode sub-cap at all |
| `session_id` | The row's recorded session, or null | Resume target, and the key for the ledger join and the log line |
| `liveness` | `LIVE`, `ABSENT`, `UNKNOWN` or `none` | `ABSENT` is resumed; `none` with an **empty** `session_id` on a `task` is opened fresh (never-opened, since 2026-11-15); every other value is skipped |
| `branch` | `jump`, `resume`, `create`, `direct`, `open-manager` or `skip` | `jump` rows are skipped (already reachable); a never-opened task must read `create` or `direct` |
| `blocked_by` | Unresolved blockers, as a list | A non-empty list skips the row |
| `refused` | The provenance verdicts this source computed | A non-empty list refuses the row |
| `provenance` | `operator`, `agent` or `unrecorded` | Counted into `provenance=` on the tick line, so one tick names all three states |
| `running` | "A session should be alive on this page", on the page frontmatter | The positive signal that replaced the stop mark. A row carrying it and no live session is reopened, **flagged or not**. vault-api **serves** the `running=true` list filter — measured 2026-12-14: `GET /api/v1/tasks?running=true` answers `200` in 10.9 ms with 150 items, all `running: true`, against 54.7 MB for the unfiltered list — so the source asks for it directly (`ListRunning`). The client falls back to filtering the unfiltered list (`runningFromFullList`) **only** when vault-api answers `400 unknown_filter`; a timeout, a 5xx or a transport error is a fault and is surfaced, never converted into a full download |

**An operator-flagged row counts as running, whatever its `running` key says.** The flag
must be the operator's (`flag_set_by` `operator` or `legacy`) and the page unfinished: a
`completed` or `aborted` page never counts as running. One rule, `FlagKeepsRunning`
(`pkg/reconcile.go`), serves the reconcile nudge, the auto-close pass, the by-name open's
park, the adopt tick's stand-down read, the wake guard, the sweep gate's stand-down, the
close path's anchor and the row-state endpoint; `manager-liveness` applies the same rule
to the page file. `status: hold`, a future `defer_date` and a `.sleeping` marker still
hold a flagged row. `task-standdown` and `goal-standdown` still write `running: false`,
never touch the flag, and say on stderr that it keeps the row running.

**Every other row — task, goal and topic — is held by `running: false` alone.** The
`.stopped` marker read is gone from the tick and from the by-name open:

- `pkg/flagged_tick.go` runs no `standDownHolds` / `stopOutranksFlag` /
  `latestStop` over `stopped`/`stop_date`/`flag_set_at`, and wires only
  `SleepMarkers` (the `.sleeping` read) in `main_jobs.go`. The goal/topic
  `StopMarkers` field and its read are deleted.
- `pkg/open_park.go`'s `Park` reads the page's `running: false`, then the
  `.sleeping` marker, then `defer_date`. It reads no marker file.

Presence comes from vault-api's typed list projection on every kind: `running_set`
is served on `GoalItem` / `TopicItem` and, since vault-api v0.84.0, on `TaskItem`
too, so a task's presence is read from its list row like a goal's or topic's (a
vault-api older than v0.84.0 omits `running_set` on task rows, so a task reads
`RunningSet == false` there). `RunningSet` is what makes the hold safe — an absent
`running` key is not a stand-down, so a newly flagged row still opens.

So a leftover `stopped: true` / `stop_date`, or a leftover `.stopped` file, **holds
nothing for the tick on any kind** — the mark is inert *here*. It is NOT inert
everywhere: the task tier's Python readers still honour the page pair (see
`docs/fleet-surface.md` § *`stop` is not a close*), and the subject guard in
`open-queue.py` still reads the `.stopped` marker through the marker-only view
(`claude-wrapper manager-liveness --json`); the Go adopt tick (`pkg/adopt_tick.go` → `pkg/subject_reader.go` `FileSubjectReader.Stopped`) reads the page's `running: false` through vault-api. Deleting the marker files and page fields is [[Cutover Sets running on
Every Open Session and Deletes the .stopped Files]]'s job. (The keep-alive's own
wake guard in `pkg/subject_state.go` reads the page's `running` first and falls
back to a `.stopped` marker; removing that fallback is the Cutover row's, not
this one's.)

**The Stop path clears `running` now.** `managerfleet/stop.go` clears the page's
`running` field and closes its session (the flag is untouched), so a row the tick
opened is re-marked running and reopened on the next tick while its flag still
stands. The stop-marker, stand-down and clear-flag steps are gone from the Go
path, and so are its legacy `stopped`/`stop_date`/`.stopped` readers (this
branch). ⚠️ That
is the **Go** stop path only: the Python readers named above — the task tier's
`standdown-order.py` readers and `open-queue.py`'s `claude-wrapper
manager-liveness --json` subject guard — still read the mark. Only the files and
page fields remain for [[Cutover Sets running on Every Open Session and Deletes
the .stopped Files]] to delete.
The two mechanisms to keep a row down are a future `defer_date` and
`status: hold`.

A row that is **not flagged** is eligible only through `running`. The provenance
refusal is therefore skipped for an unflagged running row: there is no flag to
attribute, and the row's eligibility comes from the field, not from the flag. A
flagged row is still refused on an agent-set or unrecorded flag — `running` does
not launder provenance.

A **flagged row without `running`** has it set by the tick before the row opens
(`RunningSetter` in `pkg/running_writer.go`, one `vault-cli … set <name> running
true` argv). The write is best-effort: a failure is logged and the open proceeds,
because the row is already admitted.

## The decision order

`decision` (`pkg/flagged_tick.go`) applies its rungs in this order, first match
wins:

```
refused → blocked → sleeping → held → liveness
```

- **refused** — a non-empty `refused` list (provenance, or `manager-row`).
- **blocked** — a non-empty `blocked_by` list.
- **sleeping** — a future `.sleeping` instant.
- **held** — `heldStateReason`: `awaiting-approval` for an unflagged `todo` row,
  then `deferred` for a future `defer_date`.
- **liveness** — `ABSENT` is resumed; `none` with an empty `session_id` on a
  `task` is opened fresh; anything the predicate could not prove absent is left
  alone.

⚠️ **There is no `running: false` rung.** A Stop writes `running: false` and leaves
the flag alone, so the flag still says the row should be alive: the tick re-marks
`running: true` before the open and the row reopens on the next tick. The rung
that used to sit here could only ever have caught an operator-flagged row — an
unflagged or agent-set-flagged row carrying `running: false` is refused at the
first rung, because the source applies `refusalsFor` whenever the row is not
running — so it held exactly the rows it was meant to reopen. A row whose stop
must stick carries no operator flag (it is refused), or a `status: hold`, or a
future `defer_date`.

**The reopen condition:** a row is opened when it survives every rung above and
either carries `running: true` with no live session, or is an operator-flagged
row the tick has just marked running. `status: hold` never reaches this function
— the row filter (`reportable`) admits `in_progress` only.

The **`.sleeping` marker** is the next rung, in the same order the by-name open
applies it: `sleeping` → `defer`. A `<branch>--<slug>.sleeping`
instant still in the future holds the row with reason `sleeping`, which classifies
`waiting` — a date that passes on its own. A past instant falls through and the
row is opened. An unreadable `.sleeping` file holds the row but reports
`sleeping-unreadable`, which classifies **`broken`**: the row is held, yet nothing
clears an unreadable marker, so it is not a wait.

## The provenance rule — three states, not two

`flag_set_by` folds into exactly three states (`ProvenanceClass` in
`pkg/flagged_refused.go`):

```
OPENING_ACTORS   = ("operator", "legacy")     → operator-set  (admitted)
UNRECORDED       = ("", "unknown", "none")    → unrecorded    (refused, with remedy)
anything else                                 → agent-set     (refused)
```

- **operator-set** admits the row. `legacy` is the marker the 270 pre-field rows
  were converted to on 2026-09-30, so an absent field can refuse without silently
  dropping the operator's own historic sets.
- **agent-set** refuses the row with `agent-set-flag`. The 2026-09-28 ruling
  stands: an agent-set flag is not approval, at every tier (task, goal, topic).
- **unrecorded** refuses the row with `flag-provenance-unrecorded` **and names the
  one command that clears it**: `vault-cli task set '<name>' flag true --by
  operator`. `unknown` is what `vault-cli` stamps when a flag write declares no
  actor (`--by` defaults to `unknown`), so admitting it would let any agent
  self-approve by omission. It is not agent-set either — nobody recorded an actor —
  and folding it into `agent-set-flag` was the defect: a legitimate operator row
  read exactly like an agent-set one and was refused forever with no remedy.

  The title is **single-quoted for the shell** (`shellQuote`), not
  double-quoted. A vault task title is attacker-influenced — any session may file a
  task — and a title carrying `"`, `$(…)` or a backtick would otherwise close a
  double-quoted interpolation and run as shell the moment the operator pasted the
  remedy. Inside single quotes `$`, backtick and backslash are literal, so the only
  escape needed is the quote itself: `'` renders as `'\''`.

## The approval hold — `awaiting-approval`

A `phase: todo` row is the operator's approval inbox. `heldStateReason`
(`pkg/flagged_states.go`) holds such a row before any liveness check and reports
`awaiting-approval` — **unless its provenance is operator-set**, because an
operator-set flag IS the approval (operator ruling 2026-11-15). A flagged `todo`
row therefore falls through to the ordinary decision and opens; its worker's entry
path (`vault-cli task work-on`) performs the `todo → planning` flip with no
`approved_by` / `approved_at` write. An agent-set or unrecorded flag is refused by
the provenance rule above before this hold is consulted, so what remains in the
hold's population is a row the operator has not flagged.

An operator-flagged `todo` row carrying a future `defer_date` holds as `deferred`
rather than as the inbox — the row is already decided, so the date outranks it.

**Goals and topics carry their phase too.** It is read off the typed list
projection on every kind (vault-api serves `phase` on `TaskItem`, `GoalItem` and
`TopicItem`; it is decoded into `VaultAPIRow.Phase`). An
operator-flagged goal or topic below `execution` is **opened**, never held for
its phase — its manager runs the `planning → execution` gate itself
(claude-supervisor `docs/subject-resolution.md` § The phase precondition). A goal
or topic flagged by anyone else never reaches this hold: `decision()` reads the
provenance refusal first. The one row the hold changes is a goal the
absent-manager admission path (`admitAbsentGoalManagers`) cleared of its
refusal — an unflagged, topic-declared goal whose recorded manager is ABSENT. At
`phase: todo` it now holds as `awaiting-approval` instead of being resumed into a
manager whose loop would refuse below `execution` and stand straight back down.

Changed 2026-12-05: a goal's and topic's `Phase` used to be populated only for
`kind == "task"`, so the hold never saw an admitted `todo` goal and `/openable`
reported no phase for goals and topics.

Changed 2026-12-01 (`bborbe/claude-wrapper#265`): the hold used to apply to every
`todo` row, which made the deterministic tick hold a row that
`/supervisor:open --flagged` would open, and left a flag set on a `todo` task
inert.

## The three refusal tokens — `REFUSAL_REASONS`

```
REFUSAL_REASONS = ("agent-set-flag", "flag-provenance-unrecorded", "manager-row")
```

- `agent-set-flag` — an agent set the flag; the row is not approval.
- `flag-provenance-unrecorded` — the flag is set but no actor was recorded; the
  reason carries the one-command remedy, and only the operator runs it.
- `manager-row` — from the branch partition, for a row that belongs to a
  manager's own branch.

All arrive in the row's `refused` list. The tick does not distinguish them: any
non-empty `refused` list means the row is not opened, and the first entry is what
the log line reports. The unrecorded entry carries `: <remedy>` after the token,
which `reasonClass` cuts off so `refused_by_reason=` still counts it under the
bare token.

## Transient open failures are retried

A refusal that comes from the *open* — not from the predicate — is classified by
its message (`pkg/flagged_open_retry.go`). A failure that clears on its own —
`could not open a tab` (the terminal is not up yet), `connection refused` and
`attention store` (the attention store is unreachable), `vault-api-unavailable` —
is **retried** on each later tick, up to `transientOpenRetryLimit` (3) attempts,
which is 45 minutes at the 15-minute interval. The row is reported as a skip with
reason `transient-retry` until the count is spent, then lands in the broken count
with its original reason and `(after N attempts)`.

Everything else is permanent and goes to the broken count on its first
occurrence. An **unknown** message is treated as permanent on purpose: a row
retried forever is the silent drop this tick exists to remove, so the retry
admits only reasons someone named.

`CLAUDE_WRAPPER_OPEN_RETRY_DISABLED_ROWS` takes a comma-separated list of row
keys (`<vault>/<kind>/<name>`) whose retry is switched off. It exists for the
probe: with the retry working, no row reaches the broken count, so a criterion
worded on "the row appears in the broken count" would pass on absence. The
counter is per process and cleared on a successful open, so a row that recovers
starts a fresh episode rather than inheriting an old count.

## What breaks if this drifts

A renamed field decodes to its Go zero value and **no error is raised**. The
consequences are asymmetric and both bad:

- `liveness` renamed → every row reads as not-`LIVE` → the tick reopens rows
  that are already running, creating duplicate tabs.
- `refused` renamed → provenance checks vanish → an agent-set flag is opened as
  if the operator had set it.
- `mode` renamed → every row passes `""` to `CheckWorker` → no mode sub-cap
  binds at all.

The tick's `recently-spawned` guard limits the first case to a 90-minute window;
the other two have no backstop. When the predicate changes, change this page and
the Go struct in the same pass, and check that the tick's fixture still decodes
non-zero for every field above.

## Never-opened rows

A flagged **task** that has never had a session reads `liveness: none`, an empty `session_id` and `branch: create` (or `direct` for `role: human`). It is opened fresh. Until 2026-11-15 only `ABSENT` was admitted, so such a row was skipped on every tick. Two limits keep this safe:

- **An empty `session_id` is required.** Under `--no-liveness` the predicate reports `none` for every row, including rows that do have a session; opening those fresh would start a second conversation beside a live one.
- **Tasks only.** For a goal or topic the predicate returns `create` whenever the manager chain is live *or unreadable*, so a goal `none`+`create` row is not proof that no manager exists.

The recently-spawned guard covers a fresh open by **label** (the task name the ledger records), plus an in-process record of this daemon's own opens. Without the in-process record, a tab spawn that registers after its 8-second deadline, or a ledger outage, would leave nothing to find, and the next tick would open the row again. The in-process record does not survive a daemon restart, so a restart that coincides with a missing ledger row can still open a row twice.

## Foreign-vault rows

The predicate answers "which rows are eligible" across **every** configured vault, so its row set includes rows only another daemon can serve. The tick drops those before any of the guards above: a row whose vault family differs from the daemon's own is `skipped` with reason `foreign-vault` and never reaches the open batch. That reason is a selection-level skip, never one of the predicate's `refused` tokens — `refused` is a provenance verdict on the row, while a foreign row is perfectly eligible and merely belongs to a different daemon. See [`open-endpoint.md`](open-endpoint.md) § Vault-family guard for why the check cannot live only at open time.

## Auto-close of a held, deferred or stopped row

The reopen decision above holds a held or deferred row **down**. It does not
close a session that is already **up** on that row: a held row is not
`in_progress`, so it never enters the eligible set at all, a deferred row is
held rather than opened, and a `running: false` row with a live session is not
in the reopen set either. The tick therefore runs a second, separate pass,
`closeHeldAndDeferred`, before the open decision.

Its candidate set is `ClosableRowSource.ClosableRows` — every task, goal or
topic whose recorded session is LIVE and whose page the shared reconcile
decision (`DecideReconcile`, `pkg/reconcile.go`) says should close: at
`status: hold`, `in_progress` with a `defer_date` more than
`DeferredAutoCloseFloor` (15 minutes) out, or `in_progress` carrying
`running: false` without the operator's flag. A row with no recorded session, or one whose session already
ended, is not offered a close. A task's own `defer_date` is read from the typed
list projection, like every other kind's, and inherits its parent goal's date
when it has none, exactly as the reopen decision reads it. The `running` and
`running_set` fields, and `flag` and `flag_set_by`, are part of the unfiltered index
read (`indexFieldsByKind`) for the same reason.

The candidate set also carries **finished** rows: a `completed` or `aborted`
task whose recorded session is still live, offered with reason `finished`
(`closableFinished`, `pkg/auto_close.go`) when every page that session owns is
terminal. A finished row is offered only while **no terminal shows the
session**: `withoutAttachedFinished` drops every `finished` candidate whose
session is not in `DetachedSessionReader.Detached` (`DtachDetachedSessions` —
the session registry plus the process table), so a finished session with an
attached tab stays alive, as do an `in_progress` and an operator-held
(`refused:held-session`) session in the same tick. The tick's one log line per
attempt names `reason=finished`. A finished session in an open tab, and every
headless one, is closed by the separate `finished-close` job:
[`finished-close.md`](finished-close.md).

That read is cached, so a `running: false` candidate is confirmed first: the tick
re-reads the page file through `vault-cli` (`VaultCLIStoppedRowConfirmer`) and runs the
same decision on it. A page that no longer asks for the close, because the operator
flagged or started the row or another session owns it, is `refused:page-changed`; one
that cannot be read is `refused:page-unreadable`. Neither closes anything.

Each candidate is closed through the Stop endpoint's close step with the same
guards and refusal tokens, and **without** the stand-down markers or the flag
clear: a held or deferred row goes through `Stopper.CloseGuarded` (the plain
closer), a `running: false` row through `Stopper.CloseStopGuarded` (the Stop
click's closer — the task gate dropped, because the page stays in progress).
The page is left otherwise untouched: a held or deferred row keeps `running` set
and reopens when the defer passes or the hold is lifted, because the reopen
decision then finds `running` and no live session; a `running: false` row stays
stopped. A refused close is retried on the next tick. One line per attempt:

```
flagged-tick auto-close vault=<v> kind=<k> name="<page>" session=<sid> reason=<hold|deferred|stopped> result=<closed|refused:<token>> detail="…"
```

See [`stop-endpoint.md`](stop-endpoint.md) § Auto-close on a held or deferred
row for the guard table and the refusal tokens, and
[`reconcile-endpoint.md`](reconcile-endpoint.md) for the shared decision the
card's toggle nudge also runs.

## See also

[`parked-waits.md`](parked-waits.md) is the page for the tick's other decision: whether an eligible row is held because its last session parked on something outside its control.
