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

## Registry and transcript fixture

Captured the same way by `capture_reapheadless_registry.py` (script blob
`f27f03dd8` at `origin/master` `494fb814c`):

    python3 pkg/reapheadless/testdata/capture_reapheadless_registry.py

- `registry_golden.jsonl` — 20 rows: `candidate_session_ids` (10),
  `registry_entries` (4), `resolve_transcript` (6, incl. glob-metacharacter ids)
- `registry_held_out.json` — 5 rows captured the same way

`pkg/reapheadless/registry_test.go` replays every row against
`CandidateSessionIDs`, `RegistryEntries` and `ResolveTranscript`. Timestamps in
the cases are far past or far future so the Python's `time.time()` clock cannot
make a row flaky.

The capture freezes `time.time()` for `candidate_session_ids`, and each case
carries its `now` so the Go replay pins the same clock.

Known divergence: a registry file holding a non-dict JSON value makes the Python
`registry_entries` raise `AttributeError` (the run aborts); the Go reader skips
the file and continues — covered by a Go-only spec, not a fixture row.
