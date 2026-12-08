# Command-helper parity fixtures

Golden fixtures for the Go ports of claude-supervisor's command-invoked helpers.
This batch covers `closure-name-safe.py` and `pane-less-report.py` — now
`claude-wrapper <name>` subcommands.

**The oracle is the Python, captured before any deletion.** The Go tests are
asserted against these files; they are never regenerated from the Go's own output,
which would make the comparison self-referential.

## Provenance

| | |
|---|---|
| Source repo | `bborbe/claude-supervisor` |
| Source revision | `origin/master` at the branch cut, 2026-12-08 |
| Captured | 2026-12-08 |
| Generator | `capture.py` in this directory |

## Regenerating

Against a checkout of claude-supervisor at a revision that still carries the Python:

```bash
python3 -I testdata/cmdhelpers/capture.py <checkout>/scripts testdata/cmdhelpers
```

`capture.py` generates fixtures for the whole group; a later batch commits only the
files it ports and re-runs the generator. It is the fixture generator, not a build
or test dependency: `make test` never runs it, and it is not shipped. Keep it so a
later reader can see exactly which inputs produced each expectation, and re-capture
deliberately — never to make a failing Go test pass.

## What each file pins

- `wake_misses.json` — the ledger tree, the fixed `--now` epoch, and the one run:
  `MISS`, `STALE`, and the `measured` / `unmeasured` counts.
- `undriven_plan.json` — one payload per branch (no change, open below cap, held at
  cap, talk-through, re-scope, dedup, card, card already open, one file per round,
  pending approval, and malformed payloads).
- `stamp_check.json` — the task tree plus four runs: the text report (violation,
  suspect, permitted), the `--json` document, a missing directory, and an empty
  directory. Both error cases exit 2.
- `closure_name_safe.json` — one `recordedRun` per name: `SAFE:` / `UNSAFE:` on
  stdout, the exit code (0 safe, 1 unsafe), and Python's `repr` of the name.
- `pane_less_report.json` — the round plan, each round's stdout and exit, and the
  final on-disk counter. Rounds 1–4 are pane-less (the line fires at round 3), round
  5 carries a pane (resets), round 6 counts again, round 7 is the empty-session usage
  error.

## Known, intentional deviations

- **The usage line names the subcommand, not the script.** The Python printed
  `usage: closure-name-safe.py <name>` (its own `argv[0]` basename); the Go prints
  `usage: closure-name-safe <name>`. Only the exit code (2) is asserted for that case.
