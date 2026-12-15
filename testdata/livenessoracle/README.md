# liveness-oracle parity fixture

Captured from `scripts/liveness-oracle.py` before it is ported.

## ⚠️ Read this before estimating the port

**`liveness-oracle.py` is a 227-line shim, not a script.** It loads the 1,822-line
`session-liveness.py`, replaces that module's `check()` with one that asks the Go
oracle endpoint, and hands the rest of the CLI — `--list`, `--list --json`, the
`--endpoint` / `--dir` / `--heartbeat-dir` overrides — to the original `main()`.
Its own docstring says PR 4 deletes both files and the suites then stub the wrapper
endpoint directly.

**Scope settled in the owning task: re-point, do not port `session-liveness.py`.**
The Go subcommand serves the verdict path (`--check`) from the oracle. `--list` and
`--list --json` stay on `session-liveness.py` and belong to whichever task ports that
file. So this fixture pins the whole of what a re-point has to preserve, and nothing
about `--list`.

## Cases

| case | exit | stream | stdout / stderr |
|---|---|---|---|
| `live` | 0 | **stdout** | `LIVE — <id>` |
| `not-live` | 1 | **stderr** | `ABSENT — no heartbeat` |
| `malformed` | 4 | **stderr** | `UNKNOWN — not a session id` |
| `ambiguous` | 3 | **stderr** | `AMBIGUOUS — 2 session ids match dddddddd — pass a longer id: …` |
| `refusal-missing-check-value` | 2 | stderr | argparse usage |

## ⚠️ Two traps the fixture exists to catch

1. **The stream split.** Only `live` writes to **stdout**; every other verdict goes
   to **stderr**. A port that prints all verdicts to stdout passes a naive
   exit-code test and breaks every consumer that separates the streams.
2. **`malformed` prints the word `UNKNOWN` but exits 4.** The message text and the
   exit code disagree on purpose — `MALFORMED` is its own verdict (4) and its message
   reuses the `UNKNOWN` word. Mapping the message to an exit code instead of the
   state would produce 2 here.

## The fixture oracle

`capture.py` runs an in-process HTTP server that answers one row per known session and
honours the `?session=` filter. Five rows: one `live`, one `not-live`, one
`malformed`, and two sharing the `dddddddd` prefix so the 8-character `--check`
exercises the ambiguous branch.

The fallback path — an UNKNOWN oracle verdict delegating to `session-liveness.py`'s
own store read — is **not** captured here. It cannot be made deterministic without a
store fixture, and it is `session-liveness.py`'s behaviour rather than the shim's.
A re-point that drops the fallback is a behaviour change and must say so in the PR.

## Re-capture

```bash
python3 -I testdata/livenessoracle/capture.py
```

Expect exit 0 / 1 / 4 / 3 / 2 in that order.
