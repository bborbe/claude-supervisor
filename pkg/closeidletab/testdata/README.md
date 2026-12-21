# close-idle-tab parity fixture

Captured from `scripts/close-idle-tab.py` before the Go port replaced it.

- **Capture command:** `python3 pkg/closeidletab/testdata/capture_close_idle_tab.py` (run from the repo root)
- **Python source commit:** `63faf81503662ba07ba2ce1814d54e1765629669` (`scripts/close-idle-tab.py`; blob unchanged at `origin/master` `9b8103a20`)
- **Sibling sources read at capture:** `scripts/reap-idle-headless.py`, `scripts/close-worker.py`, `scripts/restart-worker.py` (blobs at `origin/master` `9b8103a20`)
- **Golden:** `golden.jsonl` — 13 captured invocations
- **Held-out:** `held_out.json` — 4 captured invocations, not in the golden table, captured by the same script (`arg-sessions-dir-equals` was added after review to pin argparse's `--opt=value` form, the Go parser having ignored it)
- **Asserted by:** `pkg/closeidletab/closeidletab_test.go` (`replays the captured Python output` / `replays the held-out Python output`), comparing stdout, stderr and exit code verbatim

Each row records the fabricated inputs (registry records, hold store, attention store payload, live pids, watcher children, worktree verdict, task-gate answers, clock) and the Python's own stdout, stderr and exit code. The replay drives `closeidletab.Run` with those readings pinned through its seams, so no live process, WezTerm or vault is needed.

The capture script's stub `claude-wrapper` answers only `session-identity --json --entries --dir <d>` from the fabricated registry, because `restart_worker.registry_entries()` reaches the registry through that call.
