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

Against a checkout of claude-supervisor at a revision that still carries
`scripts/fleet-readings-gate.py`:

```bash
python3 testdata/fleetreadingsgate/capture.py
```

`capture.py` copies the real script into a temp `scripts/` dir beside a fake
`liveness-oracle.py`, builds a `claude-wrapper` from the tree, and runs each case
under an isolated `HOME` with a shim on `CLAUDE_WRAPPER_BIN` that answers the
non-deterministic subcommands (`liveness-oracle`, `worker-sessions`,
`worker-target`, `service-guard`, a failing `plugin-version-census`) itself and
delegates the deterministic ones (`manager-predispatch --api`, `next-focus`,
`flag-provenance --batch`, `manager-liveness --state`, `plugin-version-census`)
to the built binary.

The oracle is the Python, captured before any deletion. The fixture is never
regenerated from the Go's own output — that would make the comparison
self-referential. Re-capture deliberately, never to make a failing Go test pass.

## What the cases cover

- **Exit-code classes** — `0` (`NOCHANGE`, `saved`, stale pending), `10` (first-run
  `CHANGE`, `--frozen-crossing`, `readings inputs moved`), `2` (missing tasks dir,
  bad `--now`, `--save` with no pending, unwritable pending, a refused collect, a
  refused service config, argparse usage errors).
- **Verdicts** — first-run `CHANGE`, save → `NOCHANGE`, `--frozen-crossing`,
  `save: stale pending ignored`, `save: refused — no pending digest`.
- **The digest over every input class** — `rich-inputs-then-nochange` covers task
  pages, goal/topic/objective pages, plans, manager records and derived states,
  dismissals, installed plugin and loaded marker, live membership and entrypoints,
  the keeper episode day, and the local-day boundary; `service-terms` and
  `alerts-script` cover the service and alert terms.
- **Stability** — `task-defer-change-nochange` pins that a task `defer_date` move
  does not fire the gate.
- **State store resolution** — `session-keyed-state`, `session-from-env`,
  `legacy-digest-fallback`, `default-vault-from-tasks-dir`.
- **Argument surface** — `help` pins the argparse help text; the two argparse
  cases pin the usage block and error lines.
