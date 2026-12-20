# adopt-orphans parity fixture

Captured from `scripts/adopt-orphans.py` (blob `05444b31a`, at `origin/master`
`ef34e63b4`) by `capture_adopt_orphans.py` before any change to the Go port:

    python3 pkg/testdata/adopt-orphans/capture_adopt_orphans.py

- `golden.jsonl` — 21 rows: `stranded_workers` (10), `already_owned` (5),
  `resolve_adopter` (6)
- `held_out.json` — 4 rows captured the same way, kept out of the golden table

`pkg/adopt_orphans_parity_test.go` replays every row against `pkg/adopt_tick.go`'s
`strandedWorkers`, `alreadyOwned` and `resolveAdopter` (with `normaliseSubject`
supplying the folded subjects `resolve_adopter` reads from `subjects_dir`).
