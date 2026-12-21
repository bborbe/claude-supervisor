# ownership-claim parity fixture

Captured from `scripts/ownership-claim.py` (blob `49dfa63fb`, at `origin/master`
`631260f34`) by `capture_ownership_claim.py` before any change to the Go port:

    python3 pkg/ownershipclaim/testdata/capture_ownership_claim.py

- `golden.jsonl` — 13 rows: claim (new, reclaim-own, held-live, held-registry-
  unreadable, takeover-dead-holder, no-manager-id, manager-from-env, malformed-
  entry), release (existing, absent), list (empty, mixed, registry-unreadable)
- `held_out.json` — 7 rows captured the same way, kept out of the golden table:
  reclaim with an empty note keeping the stored note, takeover of an entry with
  no `manager` key, list with null manager/note/claimed_at, release of a
  malformed entry, manager from `CLAUDE_SESSION_ID`, `--flag=value` argv syntax,
  numeric `claimed_at`/`note` values (int, float, zero-valued `0.0`/`0e0`)

`pkg/ownershipclaim/ownershipclaim_test.go` replays every row against
`ownershipclaim.Run` — exit code, stdout, stderr and the resulting claims store
(a `claimed_at` written by the case is normalised to `<now>`; the replay pins
its clock to 2026-12-21T12:00:00Z and normalises that value the same way).

## Known divergences

- **File modes.** The Go writer creates the store directory `0750` and the
  claims/lock/tmp files `0600` (matching `pkg.FileClaimStore`, and the repo's
  gosec rules); the Python script inherits the process umask (`0755`/`0644`).
  Content is byte-identical; only the modes are stricter.
- **Temp file name.** The Go writer uses `os.CreateTemp` (`<store>.tmp.<random>`)
  where the Python uses `<store>.tmp.<pid>`. The final store path and content
  are unchanged.
- **Usage-error text.** The reference's argparse usage error (exit 2) is not
  reproduced byte-for-byte: the Go command prints its own one-line usage and
  keeps the exit code 2. No fixture row covers a usage error.
