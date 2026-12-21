# reap-idle-headless pure-layer parity fixture

Captured from `scripts/reap-idle-headless.py` (blob `f27f03dd8`, at `origin/master`
`fcfe8abc2`) by `capture_reapheadless.py`:

    python3 pkg/reapheadless/testdata/capture_reapheadless.py

- `golden.jsonl` — 65 rows: `is_helper` (13), `idle_seconds` (6),
  `question_age_seconds` (8), `transcript_path` (3), `stale_busy` (6),
  `leaked_pending_turn` (9), `guard` (20 branches)
- `held_out.json` — 6 rows captured the same way, kept out of the golden table

`pkg/reapheadless/reapheadless_test.go` replays every row against the Go port
(`IsHelper`, `IdleSeconds`, `QuestionAgeSeconds`, `TranscriptPath`, `StaleBusy`,
`LeakedPendingTurn`, `Guard`). `guard` runs in the capture with its system reads
injected (`precheck.pid_is_alive` and `watchers` monkeypatched), so every guard
branch is captured without a live worker.
