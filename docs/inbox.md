# The session inbox

The inbox is a per-child queue inside the daemon. A message or an allowlisted
slash command sent to a **headless** child the supervisor holds is recorded, and
written to the child's stdin only when the child is at a turn boundary with
nothing blocking — never into a running turn.

## Routes

### POST /api/1.0/sessions/{id}/inbox

Body: `{"text": "...", "expires_in_seconds": 3600, "answer_id": "..."}`. `expires_in_seconds` is
optional (default 60 minutes). Text beginning with `/` is a slash command and
must be on the `run_slash_command` allowlist (`/compact`, `/reload-plugins`,
`/mcp reconnect <server>`, `/effort <level>`, `/model <name>`,
`/color <colour>`, `/rename <name>`); anything else is a message.

`answer_id` is optional: the attention answer generation the message carries.
It is the inbox's idempotency key — a repeated message carrying the same answer
id returns the existing item (`deduplicated: true`) and is delivered once,
across the accepted, delivered and ran states. An item that expired undelivered
(or whose session ended before it settled) does not hold the answer id: the
answer never reached the session, so a redelivery may land.

`202`:

```json
{"item": {"id": "…", "kind": "slash-command", "text": "/reload-plugins",
          "state": "accepted", "accepted_at": "2026-12-08T10:00:00Z",
          "expires_at": "2026-12-08T11:00:00Z"},
 "deduplicated": false}
```

`state` is `accepted` when the child is busy and `delivered` when it was already
idle and the turn was written at once. `400` for empty text, a negative expiry
or a slash command off the allowlist; `404` for a session the daemon does not
hold; `429` when the session already holds 100 unsettled items (see Expiry,
retention and the pending bound).

### GET /api/1.0/sessions/{id}/inbox

`200` with `{"items": [...]}`, oldest first, an empty array when there are none.

## Why it exists

A headless child reads its stdin while a turn runs, and what it does with a line
it reads then depends on what the line is. Measured on Claude Code 2.1.337:

- A **plain prompt** written while a tool-using turn runs is pulled into that
  running turn at the next tool round. The turn ends with the second prompt's
  answer, and the stream carries **one** `result` for **two** written turns.
- A **slash command** written at the same moment waits and runs after the turn's
  `result`, as its own `result` (`num_turns: 0`, a synthetic assistant message).

Everything in the daemon that counts turns — a running sequence, the ledger's
per-turn verdict, the turn-end stop of a headless worker — reads one `result` as
one closed turn, so the first case leaves all of them one short. The inbox keeps
the item on the daemon's side until the turn has closed, so each written turn
has its own `result`.

## Items

| Field | Meaning |
|---|---|
| `id` | random id, the handle for reading the item back |
| `kind` | `message`, or `slash-command` when the text begins with `/` |
| `text` | what is written to the child |
| `state` | one of the five states below |
| `accepted_at` | when the item was recorded |
| `delivered_at` | when it was written to the child's stdin |
| `closed_at` | when it reached a terminal state |
| `expires_at` | the deadline for staying `accepted` |
| `reason` | free text, present when the state alone does not explain the item |

A slash command must be on the same allowlist `run_slash_command` uses
(`/compact`, `/reload-plugins`, `/mcp reconnect <server>`, `/effort <level>`
with a level of `low`, `medium`, `high`, `xhigh`, `max` or `auto`,
`/model <name>` with one model id or alias, `/color <colour>` with one of
`red`, `blue`, `green`, `yellow`, `purple`, `orange`, `pink`, `cyan`, `default`,
and `/rename <name>` with one non-empty printable name); anything else is
refused with `400` and nothing is recorded. An empty text is refused the same
way.

## The five states

| State | Meaning | Terminal |
|---|---|---|
| `accepted` | recorded, not yet written to the child | no |
| `delivered` | written to the child's stdin; its turn has not closed | no |
| `ran` | the `result` that closed the item's own turn was observed | yes |
| `expired` | `expires_at` passed while the item was still `accepted`; it was never written | yes |
| `session-ended` | the child left before the item settled | yes |

`accepted → delivered → ran` is the normal path. `ran` means the turn closed,
not that the command succeeded: read the turn's own `result` event for that.

A `session-ended` item that had already been delivered carries the reason
`delivered, but the session ended before its turn closed`. An item that was
`delivered` when the daemon restarted stays `delivered` with the reason `daemon
restarted before the turn closed`: its turn may have closed while no daemon was
reading, and the daemon does not report a close it did not observe.

## When an item is delivered

Exactly one item is written per turn boundary, the oldest `accepted` one first.
A delivery is attempted from three places:

1. **On enqueue**, when the child is already at a turn boundary. The returned
   item then reads `delivered`.
2. **On the `result` event** that closes the running turn.
3. **On the sweep**, every 5 seconds, for everything that unblocks a child
   without a `result`: an answered question, a sequence that released the
   session lock, a failed write worth another attempt.

## What blocks a delivery

A child is at a turn boundary only when **all** of these hold:

- its state is `idle`;
- no turn written by the daemon is still open;
- it is not parked on a permission prompt or a question;
- no zero-turn re-send and no turn-end continuation has been decided but not yet
  written;
- it is not being stopped, and has not exited;
- no other delivery for it is in flight;
- the per-session lock is free.

The lock is the one `POST …/message`, the macro sequencer and
`…/permission-mode` take. A delivery takes it for its own write only; while a
sequence holds it the item stays `accepted` and the sweep tries again.

A write that fails puts the item back to `accepted` with the error in `reason`,
and the sweep retries it until it expires.

Two cases where an item waits longer than the next turn, both consequences of
the rules above rather than separate ones:

- **A child that has never had a turn.** A freshly spawned stream-json child
  rests in `starting` until its first turn is written, and `starting` is not a
  turn boundary. Its item waits for the first turn to close — or ends
  `session-ended` if the startup deadline stops the child first. Write a new
  child's first turn with `POST …/message`, not the inbox.
- **A child whose turn count is one too high.** `POST …/message` writes whatever
  the child is doing; written into a tool-using turn, it merges into it and the
  stream closes two written turns with one `result`. The daemon then counts a
  turn that never closes, the child never reads as at a boundary, and its items
  wait until they expire.

## Collapse

A slash command whose text equals one already `accepted` for the same session is
not recorded a second time: the existing item is returned with
`deduplicated: true`. Different commands (`/mcp reconnect a` and `/mcp reconnect
b`) never collapse, and messages never collapse.

## Expiry, retention and the pending bound

An item may stay `accepted` for `expires_in_seconds`, 60 minutes when the request
names none. The sweep turns an overdue one into `expired`; it is never written
afterwards.

Each session keeps its 50 most recent terminal items. A non-terminal item is
never dropped.

A session holds at most 100 unsettled (`accepted` or `delivered`) items. The
101st is refused with `429` and nothing is recorded; once an earlier item
settles there is room again. Without the bound one caller could grow the list,
the session record it is rewritten into on every transition, and the life of
the worker it keeps alive, for as long as it kept posting.

## Keep-alive

A headless worker is stopped when its turn ends with nothing pending. An
`accepted` item, or a delivery in flight, counts as pending: neither the
turn-end stop nor the idle reaper stops a child that still owes a delivery. The
log line reads `keeping worker — an inbox item is pending`.

Two consequences follow. A worker that had finished is kept alive for one more
turn to run the item, and stopped after it. And an item that can never be
delivered keeps its child until the item expires — so a long `expires_in_seconds`
is also a long lease on the process.

A slash-command item is exempt from the zero-turn retry. That retry re-sends a
turn that closed with no model output, which is what a stream that died looks
like — and also what every slash command looks like. The item's turn is recorded
with nothing to re-send, so the command runs once.

The exemption also covers the stop line: a slash-command turn closes with zero
assistant turns by design, so the session stops with
`turn closed with nothing pending — stopping the session`, never with
`ZERO assistant turns — it produced no output`. The ZERO line is reserved for a
turn that was expected to produce a message and did not.

## Persistence

The inbox is stored on the session's `record.json` after every change and
restored when a successor daemon adopts the child. Restored `accepted` items are
delivered by the normal triggers.

## The fleet `queued` outcome

`reload_fleet` and `fleet_slash_command` used to skip every session whose
registry status was `busy` or `waiting`. They now try the inbox first:

| Session | Outcome |
|---|---|
| busy, a headless child this daemon holds | `queued` — the command is in the session's inbox; the result carries `item_id` and the detail `inbox item <id> (status busy)` |
| busy, a tab session | `busy`, as before — nothing is typed into any pane |
| busy, and the inbox refused the item | `busy`, with the error in the detail |
| idle | unchanged: written at once, never queued |

`queued` is not `reloaded`: the reload runs at that session's next turn boundary.
Read `GET /api/1.0/sessions/{id}/inbox` for the item's state.

The one-shot CLIs print the count in their summary line
(`reloaded=… refused=… busy=… queued=… no-pane=… unverified=…`). A `queued`
session does not make the exit code non-zero; a `busy` one still does.

## Scope

Headless children only. A tab session is not held by the supervisor, so it has
no inbox: `POST …/inbox` for one is `404`, and the fleet verbs keep reporting a
busy tab as `busy`. `POST …/message` is unchanged and still writes immediately.
