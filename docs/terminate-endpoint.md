# The terminate endpoint

`POST /api/1.0/terminate` is the board's targeted session termination. A
take-over in vault-ui stops the session it is replacing through this route
instead of scanning `ps` for the pid and signalling it itself — that scan was the
last `exec.Command` in vault-ui's non-test code, and the goal it serves requires
the board to reach session state only through this daemon.

Loopback-only, JSON, a bounded body and no write deadline — the fleet routes'
gate, shared with `POST /api/1.0/stop` and `POST /api/1.0/managers/park`, because
the harness-registry read inside can outlast the server's 60 s WriteTimeout.

## Request

```json
{"session_id": "<uuid>", "name": "<tab title>"}
```

`session_id` is the target; `name` is the fallback. At least one must be set. A
body that is not JSON, a body naming neither, a value with a control character,
or a value longer than 1 MiB is `400` (`{"error": {"code", "message"}}`) and
nothing is signalled. A method other than `POST` is `405`, a non-loopback caller
`403`, a non-JSON content type `415`.

## Resolution

Two-step, matching the board's own take-over:

1. **The session id**, when the harness session registry (`~/.claude/sessions`)
   lists it.
2. **Else the name**, when exactly one registry entry carries it. A name two
   entries carry is `refused:ambiguous-name` — refused rather than guessed,
   exactly as the board's own name resolution refuses it.

The fallback exists because a card whose launch is still in flight has no
recorded session id yet, but does have the tab title its launch registered.

## The identity check

The pid is signalled **only** when the registry record's `procStart` still
matches the live holder's start time (`sessionidentity.Entry.Alive`). A pid the
OS recycled belongs to another process, and signalling it would kill an unrelated
session. Three states, and only one of them signals:

| `Alive` | meaning | answer |
|---|---|---|
| `true` | the pid is this session's | `SIGTERM` it |
| `false` | the pid is gone, or held by another process | `already-gone`, nothing signalled |
| `nil` | the pid is occupied but no start time can be compared | `refused:identity-unproven` |

## Results

Every outcome of a well-formed request that gets its turn is a `200` with a
`result` token:

| token | means |
|---|---|
| `terminated` | `SIGTERM` delivered to the session's pid |
| `already-gone` | no live process holds the session; nothing signalled |
| `refused:registry-unreadable` | the harness registry could not be read — "cannot tell", never reported as "nothing is live" |
| `refused:unknown-session` | neither the id nor the name resolves to an entry |
| `refused:ambiguous-name` | more than one entry carries that name |
| `refused:identity-unproven` | the pid cannot be proven to be this session's |
| `refused:signal-failed` | the OS refused the signal (typically `EPERM`) |

The body also carries `session_id`, `pid` and `terminated`.

## Why this is not `POST /api/1.0/stop`

The stop route stops a **page**: it clears `running`, and its close applies
close-worker.py's guards — refusing a child that is mid-turn
(`refused:busy-target`) or parked on an unanswered gate (`refused:gate-held`),
because an ordinary close must not discard in-flight work.

A take-over is the opposite request: the operator wants this session dead so it
can be relaunched, and those are exactly the sessions it must reach. So this
route carries no such guard. What it adds over a bare kill is the identity check
above, which the board's `ps` scan did not have.
