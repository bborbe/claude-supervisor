---
status: draft
---

# Stop holding every feed record twice

<summary>
- The sweep-gate event-log cache folds every `.events.jsonl` file into records, then copies all of them into one sorted slice so a tick can answer every subject from a single pass.
- The same ~160 000 records are therefore held twice: once per file, once in the merged answer.
- The merged slice is the answer; the per-file copy exists only so an unchanged file is not re-parsed on the next rebuild.
- Holding both costs 17.46 MB of the daemon's live heap.
- A per-file copy does not have to be a copy of the records — a file only needs to know which entries in the merged slice are its own.
- The answer a caller receives is identical before and after, so no consumer changes.
- A file that changes is re-folded as it is today; a file that disappears still drops its entries.
</summary>

<objective>
Cut the sweep-gate event-log cache's retained record storage by keeping one copy of each record instead of two, with the cache's answer unchanged, so the daemon's live heap falls by the measured per-file duplicate.
</objective>

<context>
Read CLAUDE.md for project conventions.

The cache is `pkg/sweepgate/event_log_cache.go` (267 lines at `v0.475.0`):

- `eventLogCache` (line 45) holds `files map[string]*eventLogFile` and `merged []FeedRecord` (line 55).
- `eventLogFile` (line 77) holds `size`, `modTime` and `records []FeedRecord` (line 81).
- `refresh` (line 174) re-folds one file when its size or mtime moved, and sets `dirty`.
- `rebuild` (line 143) appends every file's `records` into a fresh slice and **sorts it globally by `ItemID`** (line 165) before publishing it as `merged`.
- `foldRecords` (line 226) produces one file's records via `compactRecord`.
- `items` returns `merged`; `snapshot` returns the last published `merged` on a cancelled read.

**Two invariants this change depends on.** First, `ItemID` is unique across files — `card.go` already keys `events[rec.ItemID]` on that assumption, so a duplicate would collapse two records in the position map below. Second, **the constraint that shapes the change:** because `rebuild` sorts globally by `ItemID`, one file's records are **not contiguous** in `merged` — file A's `a`,`c` bracket file B's `b`. A file therefore cannot identify its entries by an offset and a count. It must hold the indices themselves.

Measured on the running daemon (2026-12-13, `inuse_space` heap profile on `v0.474.0`): `sweepgate.foldRecords` **17.46 MB** flat — the per-file copies — and `sweepgate.(*eventLogCache).rebuild` **17.39 MB** flat, the merged slice that stays. This change removes the first and keeps the second. (An earlier draft quoted 20.43 / 17.17 MB; those are the `v0.469.0` figures, not this build's.)
</context>

<requirements>
1. Replace `eventLogFile.records []FeedRecord` with `indices []int32`, the positions of that file's records inside the published `merged`. Add `fresh []FeedRecord` plus `folded bool`, holding a just-folded file's records until the next publish. **`fresh` being nil must NOT be read as "not folded"**: a file with no complete line folds to a non-nil empty slice, so `len(fresh) > 0` would treat a file that now has zero records as unchanged and resurrect its stale `indices`. The `folded` flag is the discriminator; clear both on publish.

2. `refresh` stores a changed file's records in `fresh` and leaves `indices` stale until the next rebuild. A file whose size and mtime are unchanged keeps its `indices` and is not opened.

3. `rebuild` assembles the new slice from two sources: a file with `fresh` set contributes those records; a file without contributes the records its `indices` name in the **current** `merged`. Sort the assembled slice by `ItemID`, then publish.

4. Recompute every file's `indices` against the new slice and clear `fresh`. **This recomputation happens on the local, not-yet-published slice** — nothing is assigned to the cache until requirement 5's single commit, so "after publishing" means "after the new slice is fully built", not "after it is visible". Do the recomputation by building one `ItemID`-to-position map from the new slice and mapping each file's entries through it — not by scanning the slice per file.

5. **Cancellation must be atomic.** Build the new slice, the new per-file `indices` and the map entirely in locals, and assign `c.merged`, every `eventLogFile.indices` and `dirty = false` only once the whole result is complete. A read cancelled at any point before that must leave the previously published `merged`, every file's previous `indices` and `dirty` exactly as they were, so the next call rebuilds from a consistent state. Writing offsets before the publish is the specific bug to avoid: `snapshot` would then hand out the old slice while the files point into an abandoned one.

6. `items`, `snapshot` and the returned slice's "a caller must not write to it" contract are unchanged. The answer must be identical — same records, same order, same `State`, same `Detail` compaction — for the same feed directory contents.

7. `refresh` must still re-fold a changed file from byte zero and still drop a file's entry when it disappears, with its entries gone from the next rebuild. **An unreadable file** — one `foldEventLog` returns nil for — is treated exactly as a disappeared file: its entry is dropped, `folded` is left false, and its records are gone from the next rebuild. Do not treat an unreadable file as one that folded to zero records; the two must not share a code path, because a transient read error would then silently publish an empty file.

8. Do not change `FeedRecord`, `compactRecord`, `foldLines`, or any consumer. This is a storage-layout change, not a schema change.
</requirements>

<constraints>
- Do not touch `pkg/sweepgate/liveness.go` (where `foldEventLog` lives), `card.go`, `runner.go`, or any consumer of `items`.
- Do not add a retention window, eviction policy, or timestamp to the fold — that was attempted and withdrawn (PR #1557). This change alters where records live, never which records exist.
- Do not change `Config.eventLogItems()` or the `logItems` fallback path.
- Do not make `merged` unsorted to obtain contiguity. Its order is part of the contract in requirement 6.
- **Do NOT commit.** dark-factory handles git; a commit from inside the run breaks its completion contract.
</constraints>

<verification>
- `cd pkg/sweepgate && go test -count=1 ./...` — the package's existing cache tests must pass unmodified; they are the parity check for requirement 6.
- Add a spec with **interleaved `ItemID`s across two files** (file A emits `a`,`c`; file B emits `b`) and assert the answer is identical across a rebuild where one file changed and the other did not. This is the case that a naive offset-based implementation gets wrong, so it must be present.
- Add a spec that cancels a read mid-rebuild and asserts the published slice, every file's indices and `dirty` are unchanged, then that the next call rebuilds correctly.
- Add a spec that removes a file and asserts its entries are gone.
- Run **`make precommit-go`** from the repo root — that is the target carrying `tidy format lint go-test`, so it is what actually gates the Go change. `make precommit` alone does NOT run the Go suite here: its `test` dependency is `check` + `check-server-deps` (node and python), which is why a Go change can pass `precommit` untouched. Run `make precommit` too if a `## Unreleased` bullet was added, since it carries `check-changelog`.
- Add a spec where one file folds to **zero** records while another stays unchanged, and assert the zero-record file's previous entries are gone.
</verification>

<boundaries>
The live-heap effect of this change is **not** verified by the container and is not claimed here: the before/after `inuse_space` comparison needs the running daemon and belongs to the consuming row's own measurement, not to this prompt's verification. What this prompt must prove is behavioural parity plus the removal of the per-file record copies.
</boundaries>
