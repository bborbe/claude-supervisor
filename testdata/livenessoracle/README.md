# liveness-oracle parity fixture

Captured from `scripts/liveness-oracle.py` before it is ported.

## Scope — the merged script, both paths

At `origin/master` `08a235679` (2026-12-16) `scripts/session-liveness.py` is **deleted**
and `scripts/liveness-oracle.py` is the 1,948-line script carrying **both** paths:

* `--check <id>` — the verdict path, which asks the wrapper's oracle endpoint
  (`WRAPPER_LIVENESS_ORACLE_URL`) first and falls back to the store read only for an
  `unknown` verdict.
* `--list` / `--list --json` — the roster path, which reads the attention store's
  `/api/1.0/session-heartbeat` and `/api/1.0/session-ledger` endpoints and the identity
  registry (`--dir`).

Both paths are in the owning task's scope, so the directory holds two fixture files:

| file | path | cases |
|---|---|---|
| `fixtures.json` | `--check` | 5 |
| `list-fixtures.json` | `--list`, `--list --json` | 5 |

## `fixtures.json` — `--check` cases

| case | exit | stream | stdout / stderr |
|---|---|---|---|
| `live` | 0 | **stdout** | `LIVE — <id>` |
| `not-live` | 1 | **stderr** | `ABSENT — no heartbeat` |
| `malformed` | 4 | **stderr** | `UNKNOWN — not a session id` |
| `ambiguous` | 3 | **stderr** | `AMBIGUOUS — 2 session ids match dddddddd — pass a longer id: …` |
| `refusal-missing-check-value` | 2 | stderr | argparse usage |

### ⚠️ Two traps the fixture exists to catch

1. **The stream split.** Only `live` writes to **stdout**; every other verdict goes
   to **stderr**. A port that prints all verdicts to stdout passes a naive
   exit-code test and breaks every consumer that separates the streams.
2. **`malformed` prints the word `UNKNOWN` but exits 4.** The message text and the
   exit code disagree on purpose — `MALFORMED` is its own verdict (4) and its message
   reuses the `UNKNOWN` word. Mapping the message to an exit code instead of the
   state would produce 2 here.

### The fixture oracle

`capture.py` runs an in-process HTTP server that answers one row per known session and
honours the `?session=` filter. Five rows: one `live`, one `not-live`, one
`malformed`, and two sharing the `dddddddd` prefix so the 8-character `--check`
exercises the ambiguous branch.

## `list-fixtures.json` — `--list` / `--list --json` cases

Each case records its inputs beside its output: `heartbeat` (the
`/api/1.0/session-heartbeat` rows), `ledger` (the `/api/1.0/session-ledger` rows) and
`registry` (the identity-registry records written into `--dir`; `null` means the
directory does not exist, so the missing default registry path is used).

| case | exit | what it pins |
|---|---|---|
| `list` | 0 | human roster: `sessionId  where  name  [source]`, sorted by session id, with a `DEGRADED` mark on a registry-live row with no live heartbeat row; stderr `rows=3 registry_live=2 degraded=1` |
| `list-json` | 0 | the same three rows as JSON — the shape `/supervisor:open` and `plugin-version-census` read |
| `list-empty` | 0 | empty endpoint + empty registry: `no live sessions on the session-heartbeat endpoint` (a positive claim, still paying the coverage precondition) |
| `list-json-empty` | 0 | the same as `[]` |
| `list-refusal-missing-registry` | 2 | unreadable identity registry refuses the whole list with `UNKNOWN — …` on stderr |

### ⚠️ What the `list` inputs pin

* **The `alive` tri-state.** The live and stale registry records carry `pid: 1` and no
  `procStart`, so `session-identity.py` reads `alive: None` — occupied but identity
  cannot be proved — and `_list_payload` **includes** them (`alive is not False`). The
  dead record's pid is held by no process, so it reads `alive: False` and is excluded.
  A port that treats a missing `procStart` as death drops two rows.
* **A registry-live session with no live heartbeat row is `degraded: true`, not
  omitted** — `22222222-…` appears with `[none]  DEGRADED (no live heartbeat row)` and
  `"state": "unstamped"`.
* **An endpoint-only live row is listed too** — `44444444-…` (a cluster row, no
  registry entry) renders with `age 12s` and `(no name)`.
* **The counts line goes to stderr**, never stdout.

## Re-capture

```bash
python3 -I testdata/livenessoracle/capture.py
```

Expect the five `--check` exits 0 / 1 / 4 / 3 / 2, then the five `--list` exits
0 / 0 / 0 / 0 / 2.
