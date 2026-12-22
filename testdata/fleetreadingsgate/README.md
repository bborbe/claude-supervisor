# fleet-readings-gate parity fixture

`fixtures.json` is 22 cases captured from `scripts/fleet-readings-gate.py` by
`capture.py` before the port and deletion, each recording the argv steps, the
fixture tree's files, the env the gate ran under, and each step's byte-exact
stdout, stderr, exit code and stored digest.

`pkg/fleetreadingsgate/parity_test.go` replays every case against
`claude-wrapper fleet-readings-gate` and asserts all four byte-identically. The
digest check pins that the Go digest is the same SHA-256 the Python produced, so
the first fleet round after the switch reads `NOCHANGE` instead of re-running its
readings once.

## Provenance

| | |
|---|---|
| Source repo | `bborbe/claude-supervisor` |
| Source revision | `bda4163ae` |
| Captured | 2026-12-22 |
| Timezone | `Europe/Berlin` — the `day-local` term reads the local date |
| Generator | `capture.py` |

## Regenerating

Against a checkout that still carries `scripts/fleet-readings-gate.py`:

```bash
python3 testdata/fleetreadingsgate/capture.py
```

`capture.py` copies the real script into a temp `scripts/` dir beside a fake
`liveness-oracle.py`, builds a `claude-wrapper` from the tree, and runs each case
under an isolated `HOME` with a shim on `CLAUDE_WRAPPER_BIN` that answers the
non-deterministic subcommands itself and delegates the deterministic ones to the
built binary. The oracle is the Python, captured before deletion; never regenerate
from the Go's own output.

## What the cases cover

- **Exit-code classes** — `0` (`NOCHANGE`, `saved`, stale pending), `10` (first-run
  `CHANGE`, `--frozen-crossing`), `2` (missing tasks dir, bad `--now`, `--save`
  with no pending, unwritable pending, a refused collect, a refused service
  config, argparse usage errors).
- **Verdicts** — first-run `CHANGE`, save → `NOCHANGE`, `--frozen-crossing`,
  `save: stale pending ignored`, `save: refused — no pending digest`.
- **Input classes** — `rich-inputs-then-nochange` covers tasks, pages, plans,
  manager records and derived states, dismissals, plugin state, live membership
  and entrypoints, the keeper episode day and the local-day boundary;
  `service-terms` and `alerts-script` cover the service and alert terms;
  `task-defer-change-nochange` pins task-defer stability.
- **State store resolution** — `session-keyed-state`, `session-from-env`,
  `legacy-digest-fallback`, `default-vault-from-tasks-dir`.
- **Argument surface** — `help` pins the argparse help text and the two argparse
  cases pin the usage block and error lines. The `fleet-readings-gate.py` prog
  name in those texts is pinned parity with the Python's argparse, not a stale
  script reference.
