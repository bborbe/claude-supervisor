# The stop endpoint

`POST /api/1.0/stop` is the operator's Stop click from vault-ui. It clears one
task, goal or topic page's `running` field and closes its recorded session. The
flag is never touched: a stopped flagged row has `running` set again by the next
tick and is reopened, an unflagged one stays closed. There is no owner check: the
click is the operator's own act. Loopback-only, JSON, a bounded body and no write
deadline — the fleet routes' gate, shared with `POST /api/1.0/managers/park`,
because the close can outlast the server's 60 s WriteTimeout.

## Request

```json
{"vault": "<vault name>", "kind": "task|goal|topic", "name": "<page title>", "force": false}
```

`force` is optional and defaults to `false` — the operator's first press on Stop.
`true` is the second press on Force Close: the close runs with NO guards (see
§ Force close).

A body that is not JSON, a `kind` other than `task`, `goal` or `topic`, an empty
name or vault, a vault beginning with `-`, a value with a line break, or a vault
or name longer than 512 bytes is `400` (`{"error": {"code", "message"}}`) and
nothing runs. A method other than `POST` is `405`, a non-loopback caller `403`,
a non-JSON content type `415`.

## Serialised and bounded

The stop takes the same one-at-a-time slot as `POST /api/1.0/managers/drive` and
`POST /api/1.0/managers/park`: one drive, park or stop runs per daemon, so a stop
never closes a session a drive is typing into or a park is closing. A busy slot
queues the request, as the park does; a request whose connection ends while it
is queued is a `500` and nothing was written.

Once the slot is held the whole stop runs under a 4-minute bound (`StopTimeout`)
detached from the request: a client that disconnects does not stop the close
halfway. Every vault-cli call runs under that bound.

## Steps, in order

1. **Read the session** — `vault-cli --vault <vault> <kind> get -- <name> claude_session_id`.
   It runs first and is the page-existence check. A failed read →
   `refused:page-unreadable` with that step's output (vault-cli's stderr
   included) as `detail`, and **nothing is written**: no `running` write, no
   close.
2. **Clear `running`** — `vault-cli --vault <vault> <kind> set -- <name> running false`.
   No flag change, no stand-down marker, no `stopped`/`stop_date` page field, no
   `.stopped` state file. A failure is a failed step; the stop goes on.

   An empty session from step 1 → `stopped`, no close.
3. **Close** — first the daemon's own child table (`Supervisor.Get`), because
   close-worker reads only the supervisor registry and refuses a
   wrapper-spawned headless child `unknown-session-id`, even one that has
   already exited. A session the table holds is closed here, with
   close-worker's guard semantics and tokens:

   | Child reads | Result | Action |
   |---|---|---|
   | `exited` (or carries an exit code) | `closed`, detail "had already ended" | none |
   | a pending permission or question (`question` set) | `refused:gate-held` | none |
   | not `idle`, or `idle` with a pending turn | `refused:busy-target` | none |
   | a manager with live workers | `refused:live-workers` | none |
   | a manager whose workers cannot be counted | `refused:liveness-unknown` | none |
   | `idle`, nothing pending | `closed` | `Supervisor.Stop` (SIGKILL) |

   A child is a manager when it ran under the `manager` role or is the recorded
   session of a goal or topic page. Its live workers are the spawn ledger's rows
   whose `spawner_session_id` is the manager, joined with the same liveness
   verdicts the manager reapers read (registry, child table, heartbeats) — the
   join close-worker's `live-workers` guard makes. An unreadable ledger or
   liveness read refuses rather than closing on no evidence.

   Not mirrored on this path: close-worker's `held-session` (an operator
   `/supervisor:hold`) and `dirty-worktree` guards.

   The question is checked before the turn, so a child parked on a permission
   (which is also mid-turn) answers `gate-held`. A pending turn with no question
   that has been silent past `DefaultPendingTurnStaleAfter` is a lost turn, not
   one on its way — the idle reaper's own rule — and does not refuse. A
   `Supervisor.Stop` that finds the child already gone is `closed`; any other
   stop failure is `refused:close-worker-unrunnable`.

   A session the table does not hold (a tab session, another daemon's child)
   goes to the closer — the in-process port of `close-worker` — through the
   park's closer, with **one** of its guards dropped: the task gate. Exit 0 →
   `closed`. A refusal → `refused:<token>` with the closer's sentence as
   `detail`; a closer that could not run → `refused:close-worker-unrunnable`.

## The task gate does not apply to a Stop

Every other close refuses `task-not-terminal` while the session still holds a
non-terminal page: an exited headless worker is parked awaiting a continuation,
so closing it would discard work. **A Stop is the opposite act.** It exists to
end a live session on a page that stays live — a flagged row has `running` set
again by the next tick and is reopened, an unflagged one stays closed — and
every row a user would Stop is `in_progress`. Applying the gate here refused
`closed` for exactly the rows Stop exists for, while the daemon's own-child
branch below never applied it at all: the same row closed or refused depending
only on whether the child table happened to hold the session.

So the Stop path runs `managerfleet.NewInProcessStopCloser`, which is the plain
closer minus the three task-gate answers (`task-not-terminal`, `gate-uncarded`,
`task-unresolved`). The gate stays on every other close — the park,
`/supervisor:close`, and the flagged tick's `CloseGuarded` — where a close is a
claim that the work is finished. Nothing else relaxes: `held-session`,
`busy-target`, `gate-held`, `dirty-worktree` and the live-workers guards all
still refuse a Stop.

## Force close (`"force": true`)

The operator's second press on Force Close. Steps 1 and 2 are identical to a
guarded stop — the page's recorded session is read and `running` is cleared — but
step 3 runs with no guards, for headless and interactive sessions alike:

- **A wrapper-spawned child** (the daemon's child table) is SIGKILLed through
  `Supervisor.Stop` regardless of state — mid-turn, parked on a question, or a
  manager with live workers. An exited child record answers `closed` unless a
  live harness-registry pid still carries the session (a session resumed as an
  interactive tab), in which case it falls through to the registry terminator.
- **Any other session** is SIGTERMed on the pid the harness registry names for
  its session id (`pkg/sessionterminate`, the same identity-checked signal the
  `/api/1.0/terminate` route delivers). `terminated` and `already-gone` both
  answer `closed`; a registry refusal (`refused:registry-unreadable`,
  `refused:unknown-session`, `refused:identity-unproven`, `refused:signal-failed`)
  passes through as the result token. The pane is not killed — the session
  process is.

No guard refuses a force close: `busy-target`, `gate-held`, `live-workers`,
`liveness-unknown`, `dirty-worktree` and `held-session` apply to the guarded
close only. A force close with no terminator configured (and a session the child
table does not hold) answers `refused:close-worker-unrunnable`.

## Response

Every well-formed request is `200`:

```json
{
  "vault": "v", "kind": "task", "name": "T",
  "session_id": "<sid or empty>",
  "result": "stopped | closed | refused:<token>",
  "detail": "…",
  "steps": [{"step": "clear-running", "ok": true, "output": "…"}]
}
```

Step names, in run order: `read-session`, `clear-running`, `close`. A failed
step's `output` carries the command's stderr, so the real reason is visible.

**`result` does not summarise the steps.** A failed `running` step does not stop
the run: the stop still closes the session and answers `200` with `result:
closed` (or `stopped`). A caller that needs every write to have landed reads
`steps[].ok`, not `result` alone.

## Log line

Every stop writes one line to the daemon log, including one whose request ended
while queued:

```
job=stop action=stop vault=<v> kind=<k> name="<page>" session=<sid or -> result=<result> failed_step=<step or -> detail="<first 200 chars>"
```

`failed_step` is the first step whose `ok` is false (`queue` for a request that
ended while queued, `result=error`); `detail` is that step's output, or the
result's detail when no step failed. Name and detail are Go-quoted, so the line
stays one line.

## Environment

`close-worker` reads `CLAUDE_CODE_SESSION_ID` from the daemon's own environment
(`managerfleet.NewEnvCloseDeps`); that is safe on the assumption that the daemon
itself runs outside any Claude Code session (launchd), so the variable is unset
in its environment; a daemon started from inside a session would hand that
session's id to the close path.

## Idempotent

Every step can run twice: a second call re-clears `running` and retries the
close. That is how vault-ui's Close button retries a refused close.

## Auto-close on a held, deferred, stopped or finished row

The close step alone is shared with the flagged tick. A task, goal or topic page
that is at `status: hold`, deferred more than 15 minutes out
(`pkg.DeferredAutoCloseFloor`), or at `in_progress` with `running: false` and no
operator flag, is a
page whose session should not be running. So is a `completed` or `aborted` page,
under two extra conditions: no terminal shows the session (it is held by a dtach
server with no client), and no other page records it as unfinished. A finished
session in an open tab is asked and then closed by the `finished-close` job
([`finished-close.md`](finished-close.md)). The tick runs the guarded close on
each such page's recorded session once per tick, so a live session that outlived
the stop stops holding a fleet slot.

`CloseGuarded` is `Stop` without the `running` clear. It takes the same
one-at-a-time slot as `Stop` (so it never closes a session a drive is typing
into or a park is closing), then runs the same close path — the daemon's own
child table first, then `close-worker` — so the same guards and the same
refusal tokens apply:

- `refused:gate-held` — parked on an unanswered permission or question. A closer
  that only asks for `/exit` does not count when the session has no pane;
- `refused:busy-target` — mid-turn, or idle with a pending turn;
- `refused:live-workers` / `refused:liveness-unknown` — a manager whose workers
  are live or cannot be counted.

A `running: false` row closes through `Stopper.CloseStopGuarded` instead — the
Stop click's closer, the task gate dropped because the page stays in progress,
every other guard kept. It is the same closer `POST /api/1.0/reconcile` calls;
see [`reconcile-endpoint.md`](reconcile-endpoint.md).

The page is left otherwise untouched, so a held or deferred row keeps `running`
set and reopens when the defer passes or the hold is lifted, and a
`running: false` row stays stopped. A refused close is retried on the next tick:
the pass re-reads the candidate set and calls the same guards again. One log
line is written per attempt:

```
flagged-tick auto-close vault=<v> kind=<k> name="<page>" session=<sid> reason=<hold|deferred|stopped> result=<closed|refused:<token>> detail="…"
```

A session that sets its own defer during its current turn needs no extra grace:
the busy guard refuses a mid-turn session, and the next tick retries.
