# The session inbox

The inbox is a per-session queue inside the daemon. A caller says "send this
message to this session" and does not need to know what kind of session it is:
the route, the item fields and the item states are the same for a headless child
the supervisor holds and for an interactive tab session.

What differs is only how the daemon writes the message:

| Session | Written by | Written when |
|---|---|---|
| headless child | its stdin | at a turn boundary with nothing blocking, never into a running turn |
| tab session | typing into its input box, then Enter | when the input box is empty and no menu is open, also during a turn |

The sections up to § Tab sessions describe the headless write. § Tab sessions
names every point where a tab differs.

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
answer never reached the session, so a redelivery may land. The id is looked up on
both sides, so a session that is resumed as the other kind does not get the answer
again.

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
hold and that is no live tab session either; `429` when the session already holds
100 unsettled items (see Expiry, retention and the pending bound). A tab session
refuses a few more texts, see § What a tab refuses.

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
| `state` | one of the five states below, or `unproven` for a tab |
| `accepted_at` | when the item was recorded |
| `delivered_at` | when it was written to the child's stdin |
| `closed_at` | when it reached a terminal state |
| `expires_at` | the deadline for staying `accepted` |
| `write_started_at`, `submitted_at`, `transcript_offset` | tab sessions only: how far the delivery got, see § The delivery |
| `clear_started_at`, `cleared_at` | tab sessions only: when the daemon began taking the item's typed text out of the input box again after the item ended without a submit, and when the box was free of it |
| `reason` | free text, present when the state alone does not explain the item |

A slash command must be on the same allowlist `run_slash_command` uses
(`/compact`, `/reload-plugins`, `/mcp reconnect <server>`, `/effort <level>`
with a level of `low`, `medium`, `high`, `xhigh`, `max` or `auto`,
`/model <name>` with one model id or alias, `/color <colour>` with one of
`red`, `blue`, `green`, `yellow`, `purple`, `orange`, `pink`, `cyan`, `default`,
and `/rename <name>` with one non-empty printable name). The inbox also takes
`/vault-cli:prepare-compact` and `/vault-cli:post-compact`, the other two steps of
the `compact` macro, and `/goal <condition>`. Anything else is refused with `400`
and nothing is recorded. An empty text is refused the same way.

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
| busy, a tab session | `busy`, as before — the fleet verbs do not use a tab's inbox |
| busy, and the inbox refused the item | `busy`, with the error in the detail |
| idle | unchanged: written at once, never queued |

`queued` is not `reloaded`: the reload runs at that session's next turn boundary.
Read `GET /api/1.0/sessions/{id}/inbox` for the item's state.

The one-shot CLIs print the count in their summary line
(`reloaded=… refused=… busy=… queued=… no-pane=… unverified=…`). A `queued`
session does not make the exit code non-zero; a `busy` one still does.

## Tab sessions

### Which session is a tab session

An id the supervisor does not hold is looked up in Claude Code's session registry
(`~/.claude/sessions/<pid>.json`). A live entry with entrypoint `cli` is a tab
session. Anything else stays `404`: an id nobody knows, a dead pid, or a headless
session of another daemon, whose stdin this daemon does not own.

A session that Claude Code moved to the background (registry field `jobId`) has a
terminal nobody sees. It is written to through the interactive session that shows it:
the one live session whose `parkedJobId` names the job, and whose transcript ends with
its continuation in exactly this session. Without such a session its items wait. The
interactive session itself gets nothing meanwhile, because its terminal does not show
it: its items wait until it is back.

A child that exited and was resumed in a tab is a tab session. `GET` lists the
items of both, and still answers for a tab that is gone while its items are kept.

### What a tab refuses

These texts, which a headless child accepts, answer `400` for a tab, and nothing
is recorded:

| Text | Why |
|---|---|
| more than 2000 characters or 15 lines | it scrolls inside the input box, so it cannot be compared before Enter and might hide what a person typed. A window too small to show a permitted message has the same effect: the item waits and ends `unproven` |
| with a control character other than a line break | every character is a key press, and these are commands to the terminal |
| starting with `!` | the input box runs the rest as a shell command |
| ending in a backslash | Enter would then add a line instead of submitting |
| a slash command behind a space | the input box ignores the space, so the command would run without having been checked against the allowlist |

### One writer

Every write takes the session's lock in `SessionLocks`, keyed by session id, from
the first look at the input box until the message is proven or given up on. The
key is the id and not the pane, because one session can be reached both through a
WezTerm pane and through its dtach socket. A held lock is not an error: the item
stays `accepted` and the sweep tries again. Locks of other sessions are not
affected.

A program that presses keys itself, to answer an open menu, takes the same lock first:

- `POST /api/1.0/sessions/{id}/typing-turn` with an optional `{"seconds": n}`, 15 by
  default and at most 60, answers `200` with a `turn_id`, `409` while another writer
  has the lock, and `404` for an id that is no live tab session.
- `DELETE /api/1.0/sessions/{id}/typing-turn/{turn_id}` gives it back. The answer is
  `{"returned": false}` when the time was over before: another writer may have typed
  since.

A message waits while an earlier one with the same text is still in the session's
queue: the transcript entry of the first would be taken for the second's.

Items are written in the order they were accepted. An item that cannot be written
yet holds back the later ones of the same session, never those of another.

### The delivery

1. Resolve the session's process again and find its dtach socket or pane. A pane
   id is never stored: WezTerm reuses them.
2. A slash command waits here until the session is not in a turn: Claude Code
   records a queued command only once it runs. Read the screen. Continue only when the input box is empty (a dim suggestion
   counts as empty) and no menu or dialog is open.
3. Save the item with `write_started_at` and the transcript's current size.
4. Type the text in pieces of at most 150 characters, a line break as its own key.
   Claude Code takes a longer burst for a paste and shows `[Pasted text #1]`; a
   real paste would reach the session marked as text from somewhere else, and an
   answer would not count as one. Typing stops when a prompt opens between two
   pieces.
5. Read the screen until the input box holds exactly the text. If it holds
   anything else, stop: no Enter, nothing deleted. The slash-command list Claude
   Code draws under the box while a command is typed is part of the composer, not
   output below it: the box still counts as live and the command is submitted with
   the list open.
6. Save the item with `submitted_at`, then press Enter. Enter is sometimes
   swallowed: when the box still holds exactly the text 3 seconds later, and the
   transcript does not show it, press it again, three times at most.
7. Read the transcript from the saved size until it holds the message.

A save that fails stops the delivery before the key press it was meant to record.

An item that ends without a submit after it typed its text — `unproven`, or
expired — takes that text out of the input box again, one backspace per
character, and records `cleared_at`. Text left in the box reads as a person's
draft: the box is not empty, so no later message is typed into the session. This
runs before the next queued item is delivered, not only on an empty queue: a
queued answer behind the leftover text would wait and expire.

Only the text the item typed is removed: the whole text when the box holds
exactly that, or the prefix left by a removal that stopped halfway — that prefix
is only continued when `clear_started_at` shows a removal of this item's own
started. The comparison follows the same wrapping rules as `holds`: a long text
wraps over several rows and the one space a terminal drops where it wraps is
allowed for. A person's draft, a dialog or another message's text is left alone;
text that cannot be proven to be the item's own is not deleted, the item stays
uncleared and a warning is logged. `cleared_at` is recorded only once the box
really is free of the text: a removal that failed or did not finish is tried
again on the next sweep.

| Wait | Length | When it is over |
|---|---|---|
| step 5, for the text to show | 3 seconds | the box holds something else: `unproven`. A menu or an unreadable screen: the next sweep continues with § After a restart |
| step 7, for the transcript | 3 minutes | `unproven`, or, while the session is in a turn, wait on: Claude Code sometimes queues a message without recording its text, and shows it when the turn is over |
| for a session missing from the registry | 5 minutes | its items read `session-ended`. A session that is closed and resumed keeps them |

### What proves a delivery

Only Claude Code's own transcript, read from the size saved in step 3. The daemon
never writes a transcript.

| Entry | Meaning |
|---|---|
| `user` with exactly the text | the session took the message as a turn |
| `queue-operation` / `enqueue` with exactly the text | the session was busy and queued it |
| `queue-operation` / `remove`, or an attached `queued_command`, with exactly the text | a queued message was taken into the running turn |
| `user`, or `system` / `local_command`, with `<command-name>` naming the command | a slash command ran |

`delivered_at` is the timestamp of that entry. An input box that became empty
proves nothing: a swallowed message looks the same.

A queued message can be pulled back into the input box by the person at the
keyboard (`queue-operation` / `popAll`). It is then their text. The item stays
`delivered`, its `reason` says it was taken back, and it is not sent again.

### Item states for a tab

The states are the ones in § The five states, plus one more terminal state, which
a headless item never reaches today:

| State | Meaning for a tab |
|---|---|
| `accepted` | recorded, not yet proven |
| `delivered` | the transcript holds the message |
| `ran` | a turn that contains the message ended (`system` / `turn_duration` after it), or a command without a turn ran |
| `expired` | the deadline passed and nothing was ever typed |
| `session-ended` | the session left before the item settled |
| `unproven` | keys were sent and the transcript never showed the message; `reason` says how far it got. Never sent again by the daemon |

An `unproven` item keeps its `answer_id`: the answer may have arrived, so a
repeated message returns the item instead of sending it again. The same holds for a
`session-ended` item that was delivered before: the tab may be resumed.

`ran` for a tab does not promise a turn of its own: Claude Code may take a queued
message into the running turn.

### After a restart

The saved item says how far the delivery got. The transcript is searched first in
every case; a match settles the item as `delivered`.

| Saved | Input box | Action |
|---|---|---|
| nothing written yet | any | normal delivery |
| `write_started_at` | empty, message not in the transcript | a person may have pressed Enter, and the transcript is written late: wait 3 minutes from `write_started_at`, and on while the session is in a turn or its status cannot be read, then deliver again |
| `write_started_at` | exactly the text | press Enter, continue at step 7 |
| `write_started_at` | anything else | `unproven` |
| `submitted_at` less than 3 minutes ago | exactly the text | Enter did not land: press Enter once more, continue at step 7 |
| `submitted_at` longer ago | exactly the text | the person may have taken it back from the queue: `unproven`, Enter is not pressed |
| `submitted_at` | anything else, message not in the transcript after the wait | `unproven` |

### A person at the keyboard

Text the daemon did not type is never submitted, changed or deleted. The item
waits until the box is empty. The same holds for an open menu: a message never
answers one.

One gap remains. A key pressed between the last read in step 5 and the Enter in
step 6 goes in with the message. The keyboard is shared, so no check can close
it; the steps keep the time between the two as short as possible.

### Reading a detached screen

A session in a WezTerm pane is read from the pane. A detached one is read through
a second dtach client. Claude Code 2.1.358 draws nothing for a new client while
the terminal keeps its size, so when no input box was drawn the reading makes the
terminal one row shorter for a moment, restores it, and waits up to 2 seconds until
the session has its size back. A daemon that is killed in that moment (not stopped:
a stop waits for it) leaves the session one row shorter until a client attaches or
its window is resized. While panes cannot be listed, a
session that somebody has open is not read this way, and its items wait.

### Storage

Items of a tab session are stored in `tab-inbox/<session-id>.json` beside the
sessions directory (by default `~/.claude/state/claude-wrapper/tab-inbox/`),
written to a temporary file and renamed. The key is the session id, so the queue
survives a restart of the daemon and a resume of the session under a new process.
A `202` is sent only after the item is on disk. A file whose items are all
terminal is removed after seven days.

### Differences a caller can see

- A `POST` for a tab session answers `202` with `accepted`; the write follows at
  once, but not inside the request.
- `ran` may share a turn with other messages, see above.
- `unproven` can occur. Treat it as "a person should look", not as a failure to
  retry.

## Scope

Headless children the daemon holds and live tab sessions on the same machine.
Answers to an open menu are key presses, not messages, and do not go through the
inbox. Programs that type through `/api/1.0/panes/{id}/text` or `/api/1.0/dtach`
do not take the session lock on their own. To be kept apart from the inbox, they send
messages through it, and take a typing turn (§ One writer) for menu keys. `POST …/message` is unchanged: headless
only, and written immediately.
