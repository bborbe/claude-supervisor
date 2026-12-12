---
status: draft
---

# Bound the sweep-gate event-log cache by age, without changing an answer

<summary>
- The sweep gate folds every `.events.jsonl` file in its feed directory into one in-memory slice, once per change.
- That slice is retained for the life of the process and is never evicted.
- It is one of the largest single retainers of the daemon's live heap: 31.17 MB of a 315 MB live set, measured.
- The fold already drops a log whose file has disappeared; what grows without a ceiling is the set of items whose logs still exist.
- The cache must keep answering exactly what a full fold would answer.
- A retention window drops items whose last event is older than the window.
- The window is derived from what the consumers actually ask about, not chosen for a round number.
- A parity test proves the bounded answer equals the full fold for every item a consumer queries.
- The daemon's GC target stops being dragged down to the live set.
</summary>

<objective>
Cut the daemon's retained live heap by bounding the sweep gate's event-log cache by age, while keeping the bounded answer identical to a full fold for every item its consumers query.
</objective>

<context>
Read CLAUDE.md for project conventions.

The cache is `pkg/sweepgate/event_log_cache.go`:

- `eventLogCache.merged` is every file's records concatenated in item-id order — the answer `items` returns.
- `items(ctx, feedDir)` refreshes each `.events.jsonl` whose `(size, mtime)` changed, deletes entries for files that disappeared, and calls `rebuild` when `dirty` or `merged == nil`.
- `rebuild` materialises `merged` from each file's `records`; on a 10,480-log feed it copies ~160 k records.
- `foldRecords(opened, closed)` produces one record per item id, with `State` `open` or `answered`.

The consumer chain: `Config.eventLogItems()` returns `events.records` when a snapshot is set, else `logItems(c.FeedDir)` — so **`items` must answer exactly what `logItems` answers**. `runner.go` builds `eventSnapshot{records: r.events.items(ctx, feedDir)}` once per tick and hands it to every consumer of that subject.

Measured on the live daemon 2026-12-12 (`inuse_space`): `sweepgate.foldRecords` 16.78 MB + `eventLogCache.rebuild` 14.39 MB = **31.17 MB**, against a 315 MB live heap and a `GOMEMLIMIT` of 384 MiB.
</context>

<requirements>
1. In `pkg/sweepgate/event_log_cache.go`, add a retention window that drops a `FeedRecord` whose last event is older than the window. Name it as a package-level constant with a documented default — not a literal buried in `rebuild`.

2. **Derive the window from the consumers, not from a guess.** Before choosing a value, enumerate what reads `eventSnapshot.records` / `eventLogItems()` and what time horizon each query needs. Write that enumeration as a comment above the constant, naming each consumer and its horizon. If a consumer needs full history, the window must not drop its items — say so and pick a different lever.

3. Keep the answer identical for every item a consumer queries. The bounded `items` must return the same `FeedRecord` (same `State`, same fields) as an unbounded fold for each such item. A record the window drops that a consumer asks about is a regression, not a saving.

4. Do not change `foldRecords`, `foldEventLog`, or the `(size, mtime)` refresh. Do not change the `dirty`/`rebuild` trigger. Do not change `snapshot()`.

5. Tests, in the existing `pkg/sweepgate` suite style:
   - A log whose only event is older than the window produces no record; the same log with a recent event produces one.
   - An item with events on both sides of the window keeps its RECENT state — the fold's last-event-wins rule must survive the drop.
   - A parity spec: for a fixture feed, the bounded `items` equals the unbounded fold for every item a consumer queries; the set difference is exactly the records the window was allowed to drop, asserted explicitly so a too-aggressive window fails loudly rather than silently emptying the cache.

6. Before finishing: re-run `<verification>` and confirm it passes, and walk requirements 1–5 against the change.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
- Do not touch `pkg/frontmatter_cache.go` or `pkg/flagged_rows_vaultapi.go` — other changes own those paths.
- Do not raise `GOMEMLIMIT`; it is a non-goal of the task this serves.
- The cache's answer is load-bearing: a bounded fold that drops a live item is worse than the memory it saves.
- Repo-relative paths only.
</constraints>

<verification>
make precommit-go
</verification>

Note for the reader: `make precommit` does NOT run the Go suite in this repo — `go-test` lives only under `precommit-go`, so a `precommit` here would pass whatever `pkg/` does.
