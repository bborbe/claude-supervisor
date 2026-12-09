# Fleet-sweep helper fixtures

Golden fixtures for the Go ports of claude-supervisor's fleet-sweep helper scripts:
`sweep-buckets.py`, `expired-defer.py`, `a2a-liveness.py`, `unclaimable-tasks.py`.

**The oracle is the Python, captured before its deletion.** The Go tests are asserted
against these files; they are never regenerated from the Go's own output, which would
make the comparison self-referential.

## Provenance

| | |
|---|---|
| Source repo | `bborbe/claude-supervisor` |
| Source revision | `befd6198` (`origin/master`, the branch the port was cut from) |
| Captured | 2026-12-08 |
| Timezone | `Europe/Berlin` |
| Fixed `today` | `2026-12-08` (local) for the expired-defer scan |
| Window `since` | `2026-11-01` for the unclaimable scan |

## Regenerating

Against a checkout of claude-supervisor at the revision above — **which still carries the
four scripts**; once they are deleted, capture from a tag that predates the port:

```bash
TZ=Europe/Berlin python3 -I testdata/fleet-sweep/capture.py <checkout>/scripts testdata/fleet-sweep
```

`capture.py` is the fixture generator, not a build or test dependency: `make go-test`
never runs it, and it is not shipped. Keep it so a later reader can see exactly which
inputs produced each expectation, and re-capture deliberately — never to make a failing
Go test pass.

## What each file pins

- `sweep_buckets.json` — `resolve_base_url` (origin, path-bearing, scheme-less, env
  default), `refuse_unsafe_subject` (empty, `..`, path separators, unicode), and
  `count_buckets` / `render_pages_line` including an unrecognised bucket name, which must
  survive verbatim.
- `expired_defer.json` — `expired` across the status, defer, exemption and malformed-date
  cases; `scan` over a two-root tree with one missing root; `frontmatter` including a file
  that does not open with `---`.
- `a2a_liveness.json` — `parse_ledger_rows` (array, non-array, mixed, garbage),
  `stopped_state` (absent, null, ISO shapes, bool, number, dict, trailing newline),
  `remote_rows`, and `verdict` across the LIVE-first / stop-before-orphan ordering.
- `unclaimable_tasks.json` — `frontmatter`, `window_date` (created_date before
  job_started_at, ten-character truncation), and `rows` over a fixture tree: the found
  order, the recent window and the undated set.
