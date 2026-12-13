---
status: draft
---

# Stop retaining every feed record twice

<summary>
- The sweep-gate event-log cache folds every `.events.jsonl` file into records, then copies all of them into one sorted slice so a tick can answer every subject from a single pass.
- That means the same ~160 000 `FeedRecord` structs are held twice: once in the per-file folds and once in the merged answer.
- The merged copy is the answer; the per-file copies exist only so an unchanged file is not re-parsed on the next rebuild.
- Holding both costs **37.6 MB** of the daemon's live set — `foldRecords` 20.43 MB plus `eventLogCache.rebuild` 17.17 MB in an `inuse_space` profile.
- The per-file folds can keep their incrementality without owning their own slices: after a rebuild publishes a new merged slice, each file's records sit at a known offset inside it.
- The answer `items` returns is identical before and after, so no consumer changes and no gate decision moves.
- A file that changes is re-folded as it is today; a file that disappears still drops its items.
</summary>

<objective>
Halve the sweep-gate event-log cache's retained record storage by keeping one copy of each `FeedRecord` instead of two, with the fold's answer unchanged, so the daemon's live heap falls by the measured duplicate.
</objective>

<context>
Read CLAUDE.md for project conventions.

The cache is `pkg/sweepgate/event_log_cache.go` (267 lines at `v0.475.0`). Its shape today:

- `eventLogCache` (line 45) holds `files map[string]*eventLogFile` and `merged []FeedRecord` (line 55).
- `eventLogFile` (line 77) holds `size`, `modTime` and `records []FeedRecord` (line 81) — that file's compact fold.
- `refresh` (line 174) re-folds one file when its size or mtime moved, and sets `dirty`.
- `rebuild` (line 143) walks every file, appends every `records` entry into a fresh `out`, sorts by `ItemID`, and publishes it as `merged`.
- `foldRecords` (line 226) produces one file's `records` via `compactRecord`.
- `items` returns `merged`; `snapshot` returns the last published `merged` on a cancelled read.

The duplication is structural: `merged` holds a copy of every struct that `files[*].records` also holds, and both slices are live for the life of the process.

Measured on the running daemon (2026-12-13, `inuse_space` heap profile on `v0.474.0`): `sweepgate.foldRecords` **20.43 MB** flat and `sweepgate.(*eventLogCache).rebuild` **17.17 MB** flat, against a post-GC `HeapAlloc` of 228.75 MB. The row this prompt serves needs a 24.50 MB reduction to reach its 204.25 MB bar.
</context>

<requirements>
1. Give `eventLogFile` the offset and length of its records inside the published `merged` slice, so a file whose records are already published keeps only `(start, n)` rather than owning a slice.

2. Change `rebuild` to build the new `merged` from two sources: files whose fold changed since the last publish contribute their freshly folded records; files whose fold did not change contribute the range `merged[start:start+n]` from the *previous* merged slice. After publishing, record every file's `(start, n)` into the new slice and drop the per-file slices.

3. Preserve the cancellation behaviour exactly: a read cancelled mid-rebuild leaves the previously published `merged` intact and leaves the cache `dirty`, so the next call rebuilds. Never publish a half-built slice.

4. Keep `items`, `snapshot` and the returned slice's "a caller must not write to it" contract unchanged. The answer must be identical — same records, same order, same `State`, same `Detail` compaction — for the same feed directory contents.

5. `refresh` must still re-fold a changed file from byte zero and still drop a file's entry when it disappears, with its items gone from the next rebuild.

6. Do not change `FeedRecord`, `compactRecord`, `foldLines`, or any consumer. This is a storage-layout change, not a schema change.
</requirements>

<verification>
- `cd pkg/sweepgate && go test -count=1 ./...` — the package's existing cache tests must pass unmodified; they are the parity check for requirement 4. A test that asserts on the internal `records` field may be adapted to the new fields, but no test's asserted behaviour may change.
- Add one spec proving the answer is identical across a rebuild where one file changed and one did not, and one where a file was removed.
- Record an `inuse_space` profile before and after on the running daemon (`curl -s 'http://localhost:18090/debug/pprof/heap?gc=1' -o /tmp/before.pb.gz`, then `go tool pprof -sample_index=inuse_space -top`), and quote the two `foldRecords` / `rebuild` figures side by side. The change is not done until the drop is measured, not merely expected.
</verification>

<boundaries>
- Do not touch `pkg/sweepgate/liveness.go`, `card.go`, `runner.go` or any consumer of `items`.
- Do not add a retention window, eviction policy, or timestamp to the fold — that was attempted and withdrawn (PR #1557); this change alters where records live, never which records exist.
- Do not change `Config.eventLogItems()` or the `logItems` fallback path.
</boundaries>
