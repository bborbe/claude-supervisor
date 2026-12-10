# The stop endpoint

`POST /api/1.0/stop` is the operator's Stop click from vault-ui. It stands one
task, goal or topic page down, clears its flag and closes its recorded session.
There is no owner check: the click is the operator's own act. Loopback-only,
JSON, a bounded body and no write deadline — the fleet routes' gate, shared with
`POST /api/1.0/managers/park`, because the close can outlast the server's 60 s
WriteTimeout.

## Request

```json
{"vault": "<vault name>", "kind": "task|goal|topic", "name": "<page title>"}
```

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
detached from the request: a client that disconnects does not stop close-worker.py
halfway. Every vault-cli and script call runs under that bound (each script also
under its own runner timeout; close-worker.py under `CloseWorkerTimeout`, 3 min).

## Steps, in order

1. **Read the session** — `vault-cli --vault <vault> <kind> get -- <name> claude_session_id`.
   It runs first and is the page-existence check. A failed read →
   `refused:page-unreadable` with that step's output (vault-cli's stderr
   included) as `detail`, and **nothing is written**: no marker, no flag change,
   no close.
2. **Stand-down markers** — what `/supervisor:stop <name>` does by name:
   - every kind: `<python> <scripts>/manager-liveness.py --stop --subject=<name> --branch=<kind>`
   - task: also `<python> <scripts>/task-standdown.py --subject=<name> --vault=<vault>`
   - goal: also `<python> <scripts>/goal-standdown.py --subject=<name> --vault=<vault>`
   - topic: the marker only; no page script exists.

   `<scripts>` is the directory of `--close-worker-script`, so the marker scripts
   come from the same claude-supervisor install as the close. A stand-down
   step is OK only on exit 0 with the verdict `stopped`; `no-task`, `no-goal`,
   `ambiguous` and `cannot-tell` are failed steps, and the stop goes on.
3. **Clear the flag** — `vault-cli --vault <vault> <kind> set --by operator -- <name> flag false`
   (`--by` is omitted for a topic, whose `set` does not take it). A failure is a
   failed step; the stop goes on.

   An empty session from step 1 → `stopped`, no close.
4. **Close** — first the daemon's own child table (`Supervisor.Get`), because
   close-worker.py reads only the supervisor registry and refuses a
   wrapper-spawned headless child `unknown-session-id`, even one that has
   already exited. A session the table holds is closed here, with
   close-worker.py's guard semantics and tokens:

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
   join close-worker.py's `live-workers` guard makes. An unreadable ledger or
   liveness read refuses rather than closing on no evidence.

   Not mirrored on this path: close-worker.py's `held-session` (an operator
   `/supervisor:hold`) and `dirty-worktree` guards.

   The question is checked before the turn, so a child parked on a permission
   (which is also mid-turn) answers `gate-held`. A pending turn with no question
   that has been silent past `DefaultPendingTurnStaleAfter` is a lost turn, not
   one on its way — the idle reaper's own rule — and does not refuse. A
   `Supervisor.Stop` that finds the child already gone is `closed`; any other
   stop failure is `refused:close-worker-unrunnable`.

   A session the table does not hold (a tab session, another daemon's child)
   goes to close-worker.py through the park's closer, unchanged. Exit 0 →
   `closed`. A refusal → `refused:<token>` with the script's sentence as
   `detail`; a closer that could not run → `refused:close-worker-unrunnable`.

## Response

Every well-formed request is `200`:

```json
{
  "vault": "v", "kind": "task", "name": "T",
  "session_id": "<sid or empty>",
  "result": "stopped | closed | refused:<token>",
  "detail": "…",
  "steps": [{"step": "stop-marker", "ok": true, "output": "…"}]
}
```

Step names, in run order: `read-session`, `stop-marker`, `task-standdown`,
`goal-standdown`, `clear-flag`, `close`. A failed step's `output` carries the
command's stderr, so the real reason is visible.

**`result` does not summarise the steps.** A failed marker, stand-down or flag
step does not stop the run: the stop still closes the session and answers `200`
with `result: closed` (or `stopped`). A caller that needs every write to have
landed reads `steps[].ok`, not `result` alone.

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

The marker, stand-down and close-worker.py scripts run with the daemon's own
environment; `pkg.ScriptRunner` takes no per-call environment, so
`CLAUDE_CODE_SESSION_ID` is not stripped from it. That is safe on the assumption
that the daemon itself runs outside any Claude Code session (launchd), so the
variable is unset in its environment; a daemon started from inside a session
would hand that session's id to the scripts.

## Idempotent

Every step can run twice: a second call re-writes the markers, re-clears the
flag and retries the close. That is how vault-ui's Close button retries a
refused close.

## Auto-close on a held or deferred row

The close step alone is shared with the flagged tick. A task, goal or topic page
that is at `status: hold`, or deferred more than 15 minutes out
(`pkg.DeferredAutoCloseFloor`), is a page whose session should not be running.
The tick runs `Stopper.CloseGuarded` on each such page's recorded session once
per tick, so a live session that outlived the stop stops holding a fleet slot.

`CloseGuarded` is `Stop` without steps 2 and 3: no stand-down markers, no flag
clear. It takes the same one-at-a-time slot as `Stop` (so it never closes a
session a drive is typing into or a park is closing), then runs the same close
path — the daemon's own child table first, then `close-worker.py` — so the same
guards and the same refusal tokens apply:

- `refused:gate-held` — parked on an unanswered permission or question;
- `refused:busy-target` — mid-turn, or idle with a pending turn;
- `refused:live-workers` / `refused:liveness-unknown` — a manager whose workers
  are live or cannot be counted.

The page is left otherwise untouched, so `running` stays set and the row reopens
when the defer passes or the hold is lifted. A refused close is retried on the
next tick: the pass re-reads the candidate set and calls the same guards again.
One log line is written per attempt:

```
flagged-tick auto-close vault=<v> kind=<k> name="<page>" session=<sid> reason=<hold|deferred> result=<closed|refused:<token>> detail="…"
```

A session that sets its own defer during its current turn needs no extra grace:
the busy guard refuses a mid-turn session, and the next tick retries.
