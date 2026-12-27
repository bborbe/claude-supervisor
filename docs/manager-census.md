# The manager census

`GET /api/1.0/managers` and the MCP tool `manager_census` answer one question about every live
manager session: which lifecycle bucket is it in. Each manager gets exactly one bucket, the
sentence that explains it, and the task counts it was decided from.

The census reads. It writes no state, wakes no session, types into no pane and closes nothing.
The code is `pkg/managerfleet`; both faces serve the same value, so they return the same JSON.

Two actions are built on it, each a separate route with its own section; the census itself
stays read-only:

- `POST /api/1.0/managers/drive` types one line into a waiting manager's pane, once per state
  — [The unblock drive](#the-unblock-drive);
- `POST /api/1.0/managers/park` defers a driven, still-waiting manager's subject and closes its
  session — [The park](#the-park).

## Which sessions are rows

A row is a **live manager with a subject page**:

- the session is in Claude Code's session registry (`~/.claude/sessions`) and its pid is running;
- the session wrote a manager registration, `<worker-manager dir>/<session>.json`, with the
  fields `subject`, `branch` and `vault`;
- `branch` is `goal` or `topic`.

The fleet manager (`branch: fleet`) has no subject page and a `task` registration belongs to a
worker, so neither is a row. A session with no registration is a worker or a hand-opened tab and
is skipped. A session listed under two registry entries is one row.

A registration that exists and cannot be parsed is still a row — `UNRESOLVED`, with an empty
`kind`. Its tier is unknown, so it cannot be filtered out, and an invisible manager is the worse
error.

## Response

```json
{
  "generated_at": "2026-11-29T12:00:00+01:00",
  "managers": [
    {
      "session_id": "11111111-1111-4111-8111-111111111111",
      "name": "Ship It Goal Manager",
      "kind": "goal",
      "subject": "Ship It",
      "vault": "private-personal",
      "bucket": "WORKING",
      "reason": "1 live worker, 2 runnable tasks",
      "counts": {"runnable": 2, "operator": 0, "external": 1, "terminal": 4, "live_workers": 1, "parked_workers": 0},
      "state_key": "9f2c…64 hex characters",
      "driven": false,
      "wake": "",
      "park_count": 0,
      "subject_defer_date": ""
    }
  ],
  "counts": {"working": 1, "wait_operator": 0, "wait_external": 0, "ready_close": 0, "unresolved": 0}
}
```

| Field | Meaning |
|---|---|
| `generated_at` | the instant the census read the clock, RFC3339; every row is classified at this one instant |
| `managers` | one row per live manager, sorted by `subject`, then `session_id`; `[]` when there are none |
| `session_id` | the manager's session id |
| `name` | the name the session registered under — its tab title |
| `kind` | `goal` or `topic`; empty only when the registration is unreadable |
| `subject` | the page name the registration names |
| `vault` | the registration's vault, folded to the live vault's name (a path, another case or a retired name all fold) |
| `bucket` | `WORKING` · `WAIT-OPERATOR` · `WAIT-EXTERNAL` · `READY-CLOSE` · `UNRESOLVED` |
| `reason` | one short sentence saying why the row is in its bucket |
| `counts` (row) | the manager's tracked tasks per class — `runnable`, `operator`, `external`, `terminal` — plus `live_workers` and `parked_workers` |
| `state_key` | the name of the state the manager is in — see [State key](#state-key); empty for an `UNRESOLVED` row |
| `driven` | `true` when the drive ledger holds this `state_key`: the manager was already driven in exactly this state. `false` for an `UNRESOLVED` row and when the ledger cannot be read |
| `wake` | the instant a park would park the subject until when the request names none — the subject's own future `defer_date` when it has one, else the capped default — see [The wake](#the-wake), RFC3339; empty unless the row is in a wait bucket |
| `subject_defer_date` | the subject page's own `defer_date` as it stands now — RFC3339 when the value parses (a bare date is local midnight), the value as written when it does not, empty when the page carries none and for an `UNRESOLVED` row. `wake` is what a park *would* write; this is what the page *does* say, so a subject that gained no defer date reads empty here whatever `wake` shows |
| `park_count` | how many times in a row the manager was parked in its **current** state; `0` when it never was, when its state has moved since, and when the park ledger cannot be read |
| `counts` (top) | how many managers each bucket holds |

Errors use the `{"error": {"code", "message"}}` shape. A method other than `GET` is `405`. A
failure of a source the whole census stands on — the session registry, the state directories —
is `500`, never an empty list: an empty list would read as "no managers".

## Bucket rules

`BucketFor` is a pure function of facts already read. The first rule that matches wins.

| # | Bucket | When |
|---|---|---|
| 1 | `UNRESOLVED` | an input could not be read |
| 2 | `READY-CLOSE` | the subject page's own `status` is `completed` or `aborted` |
| 3 | `WAIT-OPERATOR` | a stand-down marker exists **and** at least one task is runnable |
| 4 | `WORKING` | at least one live worker under the subject, **or** at least one runnable task |
| 5 | `WAIT-OPERATOR` | nothing runnable, and at least one task waits on the operator |
| 6 | `WAIT-EXTERNAL` | nothing runnable, and nothing waits on the operator |

Notes on the rules:

- **`UNRESOLVED` is checked first.** With an unread input every other rule would be answering
  from a guess. That includes rule 2: a page that says `completed` over a tasks directory that
  cannot be listed is `UNRESOLVED`, not `READY-CLOSE`.
- **Rule 3 needs both halves.** A stand-down marker over runnable work is a deliberate stop that
  only the operator releases. A marker with nothing runnable falls through to rules 4–6 and is
  bucketed by what its tasks say.
- **A live worker counts whatever its row's class is.** A worker still live on a finished or
  held task is a session the manager has to deal with, so the manager is `WORKING`.
- **Rule 6 is the remainder.** It covers a subject whose open tasks are all deferred, blocked,
  held or in the backlog, and also a subject with no open task at all. The `reason` tells the
  two apart (`all 3 open tasks are deferred, blocked or held` · `no open task: all 5 are done and
  the goal page is not` · `no tracked tasks`).
- **A drained subject is a wait row on purpose.** A subject with no open task whose page is not
  `completed` or `aborted` is `WAIT-EXTERNAL`, not `WORKING`. Reading it as `WORKING` would hide
  an idle manager for good; as a wait row it is driven, and the drive is where the goal gets
  completed or its next tasks get filed.
- **A parked worker decides no bucket.** Rule 4 reads `live_workers` only. `parked_workers` is
  reported beside it and changes no verdict.

`UNRESOLVED` reasons name the read that failed: an unreadable registration, a registration with
no subject, a vault that is not configured or has no readable directory, a vault whose
`25 Tasks/` cannot be listed, a subject that does not resolve to a page, a subject registered
under one tier whose page is the other, an unreadable subject page or stand-down marker, and a
tracked set that could not be prepared.

## Task classes

A manager's tracked tasks are the sweep gate's tracked set for its subject, resolved and
enriched by the gate's own pipeline (`sweepgate.PrepareShared`). The census re-derives no task
rule: it takes the bucket key `sweepgate.Bucket` returns for each task and folds it into one of
four classes.

| Sweep-gate key | Class | Why |
|---|---|---|
| `progressing` | runnable | an agent is on it, or it is in progress with nobody on it |
| `ready` | runnable | approved and not started |
| `problem` | runnable | a stalled worker is the manager's to nudge, respawn or escalate |
| `orphaned` | runnable | an ownerless in_progress row with a dead owner — the manager's to resume or hold |
| `unregistered` | runnable | a live worker parked on a gate nobody registered — the manager has to go and look |
| `other` | runnable | a status or phase the sweep gate itself could not place |
| `waiting` | operator | a raised review gate (`phase: human_review`) |
| `approval` | operator | `phase: todo` without the operator's flag — the approval boundary |
| `yours` | operator | a `role: human` task: the operator's own work |
| `external` | external | a stopped worker with a machine-watched wait |
| `declared` | external | a wait the task page declares (`declared_wait`) |
| `hold` | external | `status: hold` — parked, with no ask outstanding |
| `backlog` | external | `status: backlog` |
| `upstream` | external | an unmet `blocked_by` |
| `done` | terminal | `status: completed` or `aborted` |

Overlays and narrowed keys, applied in this order after the key is read:

1. A **terminal** row stays terminal.
2. A row whose session is in the **hold store** is external, whatever its key — the sweep gate
   renders it `HELD` the same way.
3. A row the sweep gate renders **deferred** (a future `defer_date`) is external. The gate does
   not defer a `done`, `hold`, `backlog` or `waiting` row, and neither does the census: a raised
   review is never hidden by a defer date.
4. **`waiting` carries two facts.** A raised review is the operator's. A *parked worker* — a
   live session sitting on an open gate — also reads `waiting`, and its gate may be its
   manager's to answer, so it is **runnable**.
5. **`yours` carries two facts.** `role: human` is the operator's. `role: manager` is a
   manager's own work, so it is **runnable**.

Two consequences worth knowing:

- **A completed blocker no longer blocks.** `upstream` comes from the gate's
  `ApplyBlockedUpstream`, which counts a blocker as unmet until it is `completed`. A task whose
  blockers are all completed reads `ready` and is runnable.
- **Only a not-yet-started task reads `upstream`.** The sweep gate applies the blocker to the
  offer arm (`status: next`, `in_progress` with `phase: planning`, or `in_progress` with
  `phase: execution` and no recorded session id). A task already in `phase: execution` that
  records a session id and has an unmet `blocked_by` keeps the key `progressing` and is runnable here.

`live_workers` counts the tracked tasks whose liveness reads `live`, of any class.
`parked_workers` counts the tracked tasks whose liveness reads `parked` — a session that is
alive and sitting on an open gate — also of any class. The two never overlap: a task's liveness
is one of `live`, `parked` or `none`.

Only `live_workers` enters a bucket rule. A parked worker reaches the bucket through its task's
class instead: runnable when its gate may be the manager's (point 4), the operator's when the
task is in `phase: human_review`. `parked_workers` is a fact for a consumer: a parked worker is
still a session, so a manager's workers are all closed only when
`live_workers + parked_workers == 0`.

## The census fails toward WORKING

A consumer that parks or closes managers acts on the buckets that are **not** `WORKING`. So the
safe misreading of anything uncertain is "there is still work":

- a bucket key this page does not list is **runnable**;
- a task class the reduction does not know is counted as **runnable**;
- both narrowed keys narrow toward **runnable**.

A key added to the sweep gate therefore cannot move a manager out of `WORKING` by accident. The
spec that restates the table above (`pkg/managerfleet/bucket_test.go`) fails until the new key is
placed deliberately, and a second spec checks this page's table against the code.

Failing toward `WORKING` is about uncertainty in a *classification*. An input that could not be
*read* is not classified at all: it is `UNRESOLVED`.

## Cost

One census lists and reads each vault's `25 Tasks/` **once**, however many managers that vault
holds. The sweep gate's per-subject pipeline reads it twice per subject (the tracked set and the
vault-wide blocker statuses), so the census prepares its subjects over one shared snapshot
(`sweepgate.SharedReads`): the task pages, the session registry, the attention feed, the hold
store and one listing of the transcript folders are each read once per census. Each manager adds
only small reads: its registration, its subject page, its stand-down marker, its cadence record
and its stored sweep state — and, for each tracked task that names a session, that session's
tool marker and a stat of its transcripts.

Measured 2026-11-29 on a vault of 14,034 task pages with 16 live managers tracking about 2,400
tasks: 3.5 s per census, 2.4 s of it the one task scan. The census is computed per request and
not cached.

## State key

`state_key` is a sha256, in hex, over the manager's `bucket` and — for every **non-terminal**
tracked task, sorted by name — the task's `name`, `status`, `phase` and `defer_date` as the page
writes them. `StateKey` is a pure function; the order the tasks arrive in does not matter, and
the fields are JSON-encoded before hashing so one value cannot run into the next.

Two censuses give the same key exactly when the manager is in the same bucket over the same
open tasks in the same states. Any of these moves it: the bucket changing, an open task's
status, phase or defer date changing, an open task being filed, renamed, removed or finished.

Left out on purpose:

- **Terminal tasks.** A subject's finished tasks only grow, and a key that moved with them
  would re-drive a waiting manager for nothing. A task *becoming* terminal still moves the key,
  because it leaves the hashed set.
- **Liveness and the task's class.** A worker coming or going, or a task moving between
  runnable, operator and external, matters when it changes the bucket — and the bucket is
  hashed.

## The unblock drive

`POST /api/1.0/managers/drive` and the MCP tool `manager_drive` type one line into **one**
waiting manager's pane, **once per state**. A manager in a wait bucket has nothing an agent can
run; whether that is still true is the manager's to find out, and the drive is the prompt that
asks it. The code is `managerfleet.Driver`.

Request: `{"session_id": "<the manager's session id>"}`. One manager per call. The request
carries nothing else: **the line typed is daemon configuration** (`--manager-drive-line`,
default `/unblock`) and a `line` in the body is ignored.

Response, `200` for every well-formed request:

```json
{
  "session_id": "11111111-1111-4111-8111-111111111111",
  "subject": "Ship It",
  "kind": "goal",
  "bucket": "WAIT-EXTERNAL",
  "state_key": "9f2c…64 hex characters",
  "result": "delivered",
  "detail": "the only open task is deferred, blocked or held"
}
```

The checks run in this order. The first that answers ends the call with nothing typed.

| # | Check | `result` when it ends the call |
|---|---|---|
| 1 | the session has a census row | `refused:unknown-session` |
| 2 | the row's vault is in this daemon's vault family | `refused:other-family` |
| 3 | the row is resolved | `refused:unresolved` |
| 4 | the bucket is `WAIT-OPERATOR` or `WAIT-EXTERNAL` | `skip:not-wait-bucket` (`WORKING`, `READY-CLOSE`) |
| 5 | the drive ledger can be read | `refused:drive-ledger-unreadable` |
| 6 | the ledger does not hold the current `state_key` | `skip:already-driven` |
| 7 | the session's pid joins to a pane | `refused:pane-join-failed` (the join failed) · `skip:no-pane` (headless, or the pane is gone) |
| 8 | the subject's sleep marker can be read | `refused:subject-state-unreadable` |
| 9 | the pane guard reads the pane as idle | the guard's verdict, verbatim: `skip:spinner`, `skip:operator-ask`, `skip:modal-select`, `skip:modal-cancel`, `skip:option-list`, `skip:composer-not-empty`, `skip:no-composer`, `skip:unclassified`, `skip:sleeping`, `error:unreadable` |
| 10 | the send is verified on the screen | `refused:unverified-send` |
| — | all passed | `delivered` |

`detail` is the row's `reason`, or the error behind a refusal. A skip or a refusal is an answer,
not a failure: only a body that is not the request is `400`, a method other than `POST` is
`405`, and only a census that could not run is `500`. The route is loopback-only and takes JSON,
like the other fleet routes.

Notes on the checks:

- **The family rule is the daemon's one rule.** The census lists the managers of every vault
  family, because the stores it reads are global to the machine. The drive applies
  `pkg.RefuseForeignVault` against the daemon's own vault — the rule every open and spawn is
  refused on, and the one the flagged tick selects rows by. A daemon that named no vault runs it
  disabled, as every other caller of that rule does.
- **A stood-down subject is admitted, here only.** Every other wake refuses a subject with a
  stand-down marker (`skip:stopped`). A stand-down over runnable work is a `WAIT-OPERATOR` row,
  and the drive is how its manager says what the operator has to release, so the drive does not
  hand the stopped state to the pane guard. Only the stand-down is set aside: the `.sleeping`
  marker is read for every row, a stood-down one included, so a subject that is stopped *and*
  date-gated asleep answers `skip:sleeping`, and a sleep marker that exists and cannot be read
  answers `refused:subject-state-unreadable` with the cause in `detail` — nothing is typed into
  a subject the drive could not classify. A row that is not stood down fails closed one check
  earlier: the census reads the same marker, cannot, and the row is `UNRESOLVED`
  (`refused:unresolved`). The fleet wake is unchanged.
- **One drive at a time.** The driver holds one slot from the census read to the ledger write,
  so two concurrent requests for one manager type the line once: the second reads the row and
  the ledger as they are when its turn comes, and answers `skip:already-driven`. A request
  whose context ends while it is queued stops waiting and is an error (`500`), with nothing
  typed.
- **A disconnect after the line is typed changes nothing.** The send and the ledger write run
  detached from the request's cancellation, so a client that goes away mid-send cannot leave a
  typed line unrecorded. They are bounded by their own deadline instead (45 s): a send that
  does not finish in it is an unverified send — `refused:unverified-send`, no ledger record —
  so one hung terminal command cannot hold the slot for good.
- **The steps before the send are bounded too.** The census, the pid lookup, the pane join and
  the screen read run with the slot held, under one bound of their own (90 s,
  `DefaultDriveTimeout`) that starts when the slot is taken — it limits the work, not the wait
  for a turn. A census cut by it is an error (`500`); a screen read cut by it is an unread
  screen, `error:unreadable`. Either way nothing is typed and the slot is freed. The send
  detaches from this bound and runs under its own.
- **The slot is shared with the park.** One drive or one park runs at a time per daemon.
- **A machine wait does not refuse.** A waiting manager's resting screen *is* a machine wait, so
  the guard is asked with that allowed. An operator ask, a modal, a spinner and typed text in
  the composer still refuse — a `WAIT-OPERATOR` manager whose last closer asks the operator
  answers `skip:operator-ask`, and is left for the operator.
- **The send is the daemon's existing one.** `SendWhenReadyWith`, with the slash-command path's
  rules: a long-idle composer is ready with its dim suggestion in it, and the submit is
  confirmed by the echoed line.

### The drive ledger

`<state dir>/<kind>--<slug>.drive.json`, one record per subject, beside the sweep gate's own
per-subject files:

```json
{"state_key": "9f2c…", "driven_at": "2026-11-29T12:00:00+01:00", "session_id": "1111…", "line": "/unblock"}
```

- It is written **only after the send was verified**. An unverified send may not have landed;
  recording it would leave the manager undriven in a state the ledger calls driven. The next
  call tries again.
- It is replaced through a temp file, synced, and a rename, so a crash cannot leave half a
  record.
- It holds the last driven state only. A manager that moves to a new state and back to an old
  one is driven again: it is in a state the ledger no longer holds.
- A record that exists and cannot be parsed refuses the drive. The census, which only reports,
  reads the same record as `driven: false`.
- If the line was typed and the record could not be written, the result is still `delivered`,
  and `detail` says the record is missing — the next call would type the line again.

## The park

`POST /api/1.0/managers/park` and the MCP tool `manager_park` close **one** waiting manager
until its wait can have ended: the subject page is deferred to a wake instant, and the manager's
session is closed. A manager that was driven, still waits, and has every worker closed holds a
session open to do nothing. The code is `managerfleet.Parker`.

Request: `{"session_id": "<the manager's session id>", "wake": "<RFC3339, optional>"}`.

Response, `200` for every well-formed request:

```json
{
  "session_id": "11111111-1111-4111-8111-111111111111",
  "subject": "Ship It",
  "kind": "goal",
  "bucket": "WAIT-EXTERNAL",
  "state_key": "9f2c…64 hex characters",
  "result": "parked",
  "detail": "deferred to the earliest date its waits name",
  "wake": "2026-12-05T00:00:00+01:00",
  "park_count": 1,
  "card_requested": false,
  "reopen_path": "flagged tick, once the defer date passes"
}
```

The checks run in this order. The first that answers ends the call with nothing written.

| # | Check | `result` when it ends the call |
|---|---|---|
| 1 | the session has a census row | `refused:unknown-session` |
| 2 | the row's vault is in this daemon's vault family | `refused:other-family` |
| 3 | the row is resolved | `refused:unresolved` |
| 4 | the bucket is `WAIT-OPERATOR` or `WAIT-EXTERNAL` | `skip:not-wait-bucket` |
| 5 | it is not the stood-down row (a stand-down marker over runnable work) | `skip:deliberate-stop` |
| 6 | the drive ledger holds the current `state_key` | `skip:not-driven` · `refused:ledger-unreadable` |
| 7 | `live_workers + parked_workers == 0` | `skip:live-workers` |
| 8 | the wake is at least 60 minutes away (a requested wake more than 7 days ahead was already a `400`) | `skip:short-wait` |
| 9 | the session's pid joins to a pane, its sleep marker can be read, and the pane guard reads the pane as idle | `skip:no-pane` · `refused:pane-join-failed` · `refused:subject-state-unreadable` · the guard's verdict, verbatim (`skip:operator-ask`, `skip:spinner`, `skip:sleeping`, …) |
| 10 | the park ledger can be read | `refused:ledger-unreadable` |
| 11 | the pending record and the subject's `defer_date` are written (skipped when the subject keeps its own future date) | `refused:pending-record-failed` · `refused:defer-failed` |
| 12 | `close-worker` closes the session | `refused:<its reason token>` · `refused:close-worker-error` · `refused:close-worker-unrunnable`, each with `; restore-failed` appended when the restore failed too |
| — | all passed | `parked` |

Notes on the checks:

- **Driven first.** A manager is parked only in a state it was already driven in: it was asked
  whether the wait still holds, and it is still waiting. A manager the drive left alone —
  because its screen asks the operator, say — is `skip:not-driven` and stays open. That is
  intended.
- **An open question is not idle.** The pane guard is the drive's, asked the same way. A manager
  whose last closer asks the operator answers `skip:operator-ask`: it is waiting on the operator
  with a question on screen, and closing it would take the question away.
- **A sleeping subject is already date-gated.** `skip:sleeping`, and nothing changes.
- **A live worker never reaches check 7.** A live worker makes the manager `WORKING`, which
  check 4 ends. Check 7 is what a *parked* worker reaches: it changes no bucket and is still a
  session, and a manager is closed only when all its workers are.
- **The family rule** is the drive's: `pkg.RefuseForeignVault` against the daemon's own vault. It is
  **inactive when the daemon names no vault of its own** (neither `--vault` nor
  `--sweep-gate-vault`): such a daemon parks a manager of any family.
- **One drive or one park at a time.** The park takes the drive's slot before it reads the
  census, so it acts on the row as it is when its turn comes, a park never closes a manager a
  drive is typing into, and a drive never types into one a park is closing. A request whose
  context ends while it is queued is an error (`500`), with nothing written.
- **The whole park is bounded** (5 min, `DefaultParkTimeout`), from the moment the slot is
  taken. It is larger than the drive's bound because it contains the close: `close-worker`
  alone is allowed three minutes. A close cut by the bound is
  `refused:close-worker-unrunnable`, and the restore then runs under a bound of its own (30 s)
  rather than the one that just passed.
- **A disconnect after the checks changes nothing.** From the defer on, the park runs detached
  from the request's cancellation: a client that goes away cannot leave the subject deferred
  with its manager open.

### The wake

In this order:

1. **A date the subject already carries.** A subject page whose own `defer_date` is still in
   the future keeps it. The park never overwrites or shortens a date somebody set: that date is
   the wake, whatever the request or the waits say, no defer is written, and a refused close has
   nothing to restore. `detail` says the date was kept. The 60-minute floor applies to it too
   (`skip:short-wait`); the 7-day cap does not, because capping would shorten it.
2. **The request's `wake`**, when it names one. A wake more than **7 days** ahead
   (`MaxParkWait`) is a malformed request: `400`.
3. Otherwise, when **every** open task is dated — carries a `defer_date` still in the future —
   the **earliest** of those instants, used exactly as written: no margin is added and none
   taken. A bare date is local midnight, the start of the day the task comes back on. A date
   further out than 7 days parks until **now + 7 d** instead.
4. Otherwise — one open task undated, a date already past or unreadable, or no open task at all
   — nothing says when the wait ends, and the wake is **now + 4 h**.

`DefaultWake` is the pure function behind 3 and 4, and `parkWake` the one behind all four; the
census reports `parkWake`'s answer for a request that names no wake as `wake` on every wait row.

### Defer, close, restore

1. The subject's own `defer_date` is read (by the census, in the same call).
2. A **pending record** is written — see [The pending record](#the-pending-record).
3. The subject is deferred to the wake through `vault-cli --vault <vault> <kind> defer --
   <subject> <RFC3339>`, the argv `pkg.VaultCLIDeferWriter` uses for the parked-row gate plus a
   `--`, so a title beginning with a dash is read as a name. The defer comes **before the
   close** because `close-worker` refuses a goal or topic manager whose page is neither
   terminal nor deferred to a future date: the date is what makes the close legal.
   - A defer that **reports failure** is not proof that nothing was written — a vault-cli killed
     by the deadline may have written first. The date is read back
     (`<kind> get -- <subject> defer_date`). Unchanged: `refused:defer-failed`, nothing to undo.
     Changed, or unreadable: the restore below runs, and the result is `refused:defer-failed`,
     with `; restore-failed` when that fails.
   - Steps 2 and 3 are skipped for a subject that keeps its own date (wake rule 1).
4. The session is closed in-process by claude-supervisor's Go closer
   (`pkg/managerfleet.NewInProcessCloser`), bounded at three minutes. **The verdict is the
   authority.** A zero exit code is a close, whatever was printed. Any other outcome is a
   refusal, and its **token** (`task-not-terminal`, `busy-target`, `gate-held`,
   `held-session`, `dirty-worktree`, …) is returned verbatim as `refused:<token>`, with the
   sentence after it as `detail`. A refusal that printed the close outcome
   `unanchored-closed` is still a refusal under that token, and `detail` says the
   verdict contradicted it. A failure that printed no bare token is
   `refused:close-worker-error`; a script that could not run or did not finish is
   `refused:close-worker-unrunnable`.
5. On any refusal the subject's `defer_date` is restored. A previous date **still in the
   future** is written back exactly as the page wrote it (`<kind> defer -- <subject>
   <previous>`). A previous date that has **passed**, or none, is restored by **clearing** the
   field (`<kind> clear -- <subject> defer_date`): vault-cli refuses to defer to a past date,
   and an expired date is what a previously parked subject carries.
6. **If the restore fails too**, the result is `refused:<token>; restore-failed` and `detail`
   begins `RESTORE FAILED`: the subject is deferred with its manager still open, which hides the
   row from every tick until the date passes. It names the subject, the date and both errors,
   and the pending record is kept so the restore is tried again.

**A successful close also stands the subject down.** `close-worker` writes the subject's
`.stopped` stand-down marker when it closes a manager, so a parked subject carries one. Whether
the manager the flagged tick reopens after the wake re-arms over that marker is verified live;
nothing in this code checks or guarantees it.

### The pending record

`<state dir>/<kind>--<slug>.park-pending.json` —
`{session_id, previous_defer_date, wake, started_at, kind, subject, vault}` — is written
**before** the defer and removed once the park is **settled**: the session closed, or the
previous date put back. It covers the window between the park's two writes: a daemon that dies
after the defer and before the close leaves a subject deferred with its manager open, and
nothing else records that it happened.

It is reconciled in two places — at the start of every park call for that subject (after the
family check, so a refused request touches nothing), and once at daemon start (bounded at 60 s,
on the daemon's slot, logging only).

The state directory is global to the machine while the slot is one daemon's, and a record says
little by itself. So a record is **acted on only when all of these hold**; anything less leaves
the page alone:

| The record… | Otherwise |
|---|---|
| is of this daemon's vault family (`RefuseForeignVault` on its `vault`) | **left untouched** — it is another daemon's, which may be between its defer and its close |
| is older than one park can run (`started_at` + the park's bound, 5 min) | **left untouched** — a park may be in flight |
| names a manager session that is still live | **dropped** — the close succeeded and only the record was left |
| names a `wake` still in the future | **dropped**, page untouched — nothing is left to undo |
| matches the page: the page's `defer_date`, read now, is exactly that `wake` | **dropped**, page untouched — the date is one somebody set since, not this park's |

When all hold, the park deferred the subject and never closed its manager: the previous date is
restored by rule 5, the record is removed, and it is reported — in `detail` on the park call,
which then goes on to answer as any other, and as a log line at start.

The last two rows are what keep the reconcile from undoing a park that worked. The flagged tick
resumes a parked manager under the **same session id**, so a correctly parked-and-resumed
subject whose record was not removed looks live too; its wake has passed, so the record is
dropped and the page is not written.

A record whose restore fails, or whose page cannot be read, is kept and tried again at the next
of those two moments. A park that cannot write the record does nothing else:
`refused:pending-record-failed`. A park that completed and cannot remove its record tries the
removal once more and then says so in `detail`; the park stands.

`reopen_path` says what brings a parked manager back: `flagged tick, once the defer date passes`
for a subject carrying the operator's flag, and `none (unflagged)` for one that does not. An
unflagged subject is parked all the same — no tick selects it, so nothing reopens it by itself.

### The park ledger and the card

`<state dir>/<kind>--<slug>.park.json`, one record per subject, beside the drive ledger:

```json
{"state_key": "9f2c…", "count": 2, "parked_at": "2026-11-29T12:00:00+01:00", "wake": "2026-11-29T16:00:00+01:00", "session_id": "1111…"}
```

`count` is the number of **consecutive** parks on an unchanged `state_key`; a park in another
state restarts it at one. The record is written after a successful close, atomically.

The **third** consecutive park posts one card to the operator's attention board
(`card_requested: true`): the manager was reopened twice and found the same wait, so the wait
is the operator's to look at. It is posted with claude-supervisor's `attention-ask`
(`--attention-ask-script`) as an `ack` — it reports and asks nothing, so it needs no session
alive to answer to — and names the subject, the count, the wake and each open task's wait. The
card is posted on the third park only; the fourth and later post none. A ledger or card that
could not be written does not undo the park — the session is closed — and `detail` says so.

## What the census does not do

- It does not wake, drive, park or close a manager, and it does not open or resume a session.
  The drive and the park are separate routes; `GET /api/1.0/managers` types and closes nothing.
- It does not write a state file, a card or a ledger row. It reads the drive ledger to report
  `driven` and the park ledger to report `park_count`.
- It does not report managers that are not live. A subject whose manager has exited has no row.
- It does not report a date-gated sleep. A `.sleeping` marker is not read; a sleeping manager is
  bucketed by its tasks.
- It does not classify tasks itself. A disagreement with the sweep gate's table about a task is
  a disagreement to settle in `pkg/sweepgate/bucket.go`.
- It does not see a task page it cannot open or that has no frontmatter — the same blind spot
  the sweep gate has. A vault whose `25 Tasks/` cannot be listed at all is `UNRESOLVED`.
- It does not exclude the manager's own session from `live_workers`. A task page that records
  the manager's session id reads as a live worker for as long as the manager runs.
- It does not filter by vault. Both stores it enumerates are global to the machine, so a daemon
  serving one vault family also lists the managers of the others; `vault` says which is which.
