# restart-worker parity fixture

Captured from `scripts/restart-worker.py` before the script was deleted.

- **Capture command:** `python3 pkg/restartworker/testdata/capture_restart_worker.py` (run from the repo root)
- **Python source:** `scripts/restart-worker.py` at `origin/master` `3cf41580cb37ab2f0a853f47927261931934e990` (blob `f9e74cb5caf58ac1160a9944301ede800dc734e6`, 1016 lines)
- **Golden:** `golden.json` — 9 captured invocations
- **Asserted by:** `pkg/restartworker/restartworker_test.go` (`replays every captured Python invocation verbatim`), comparing stdout and exit code verbatim; a second spec asserts every refusal token the entry point can print is covered by a captured case

Each row records the fabricated registry (`records` + `readable`), the hold store and the
argv, and the Python's own stdout and exit code. The replay drives `restartworker.Run`
against a temp registry and hold store through the `SUPERVISOR_SESSIONS_DIR` and
`SUPERVISOR_SESSION_HOLDS` env seams, so no live process or vault is needed.

The capture script's stub `claude-wrapper` answers only
`session-identity --json --entries --dir <d>` from the fabricated registry, because
`restart_worker.registry_entries()` reaches the registry through that call.
