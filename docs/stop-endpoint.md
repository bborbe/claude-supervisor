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
name or vault, a vault beginning with `-`, or a value with a line break is `400`
(`{"error": {"code", "message"}}`) and nothing runs. A method other than `POST`
is `405`.

## Steps, in order

1. **Stand-down markers** — what `/supervisor:stop <name>` does by name:
   - every kind: `<python> <scripts>/manager-liveness.py --stop --subject=<name> --branch=<kind>`
   - task: also `<python> <scripts>/task-standdown.py --subject=<name> --vault=<vault>`
   - goal: also `<python> <scripts>/goal-standdown.py --subject=<name> --vault=<vault>`
   - topic: the marker only; no page script exists.

   `<scripts>` is the directory of `--close-worker-script`, so the marker scripts
   come from the same claude-supervisor install as the close. A stand-down
   step is OK only on exit 0 with the verdict `stopped`; `no-task`, `no-goal`,
   `ambiguous` and `cannot-tell` are failed steps, and the stop goes on.
2. **Clear the flag** — `vault-cli --vault <vault> <kind> set --by operator -- <name> flag false`
   (`--by` is omitted for a topic, whose `set` does not take it). A failure is a
   failed step; the stop goes on.
3. **Read the session** — `vault-cli --vault <vault> <kind> get -- <name> claude_session_id`.
   Empty → `stopped`. A failed read → `refused:session-unreadable`, no close.
4. **Close** — close-worker.py through the park's closer. Exit 0 → `closed`. A
   refusal → `refused:<token>` with the script's sentence as `detail`; a closer
   that could not run → `refused:close-worker-unrunnable`.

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

Step names: `stop-marker`, `task-standdown`, `goal-standdown`, `clear-flag`,
`read-session`, `close`.

## Idempotent

Every step can run twice: a second call re-writes the markers, re-clears the
flag and retries the close. That is how vault-ui's Close button retries a
refused close.
