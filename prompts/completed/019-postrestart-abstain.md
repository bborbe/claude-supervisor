---
status: completed
summary: Made the flagged tick withhold the read endpoint's classification when it serves a disk-read row set and named the abstention on both the tick line and the JSON, while a completed zero-row read still publishes a genuine zero.
execution_id: claude-supervisor-postrestart2-exec-019-postrestart-abstain
dark-factory-version: v0.201.3
created: "2026-12-09T23:40:00Z"
queued: "2026-12-09T22:45:05Z"
started: "2026-12-09T23:11:58Z"
completed: "2026-12-09T23:55:25Z"
---

# Abstain from publishing a flagged count no read in this process produced

<summary>
- After a daemon restart the flagged tick serves the row set the *previous* process persisted, and publishes its classification as the family's reading — a count no read in this process produced.
- The read endpoint publishes a second false zero on its own: a family whose tick has not stored a snapshot is serialised with `total: 0` and `counts: {0,0,0,0}`, which a consumer cannot tell from a genuinely clean fleet.
- This change makes both surfaces abstain: the tick skips the state publish when the served set came from disk, and the endpoint omits `counts`, `total` and `rows` entirely for a family with no measurement, keeping a real `ticked_at` and naming the reason in `abstained`.
- A genuine zero still publishes: a tick whose read completed in this process and found no eligible row serves `total: 0` with no abstention.
- The tick line keeps the failed-read reason and gains `rows_stale=no-read-since-start`; when a read also failed, the failure keeps `rows_stale=<reason>` and the abstention is named on its own `flagged-tick abstained:` line.
</summary>

<objective>
Make it impossible for `GET /api/1.0/flagged-states` or the tick line to report a zero that no read in the current process produced, while keeping a genuine zero — a completed read that found no eligible row — fully legible.
</objective>

<context>
Read `docs/pane-reads.md` § The rule first: a failed or unfinished read must never be representable as an empty result, and `None` (here: absent keys) is the only thing that distinguishes "no rows exist" from "I could not ask". Then read the two surfaces:

- `pkg/flagged_tick.go:988-1047` — `tickAndLog`. `cache.persistedAge()` returns `(at, true)` when the served set came from disk (`fromDisk`), and today that value is only logged (line 1002-1009). `t.tickFromRows(ctx, rows)` runs unconditionally at line 1019.
- `pkg/flagged_row_state.go:293-340` — `FlaggedStatesSnapshot`, `FlaggedStates()`, `storeStates()`. ⚠️ `FlaggedStatesSnapshot` has **no** `Ticked` field: `Ticked` is the handler's own key, derived from the bool `FlaggedStates()` returns. `storeStates` is reached from `attachRowStates` (`pkg/flagged_row_state.go:541-556`) and sets `lastStates` — the only thing that makes the handler's `ticked` true — so an abstained tick must not call it.
- `pkg/handler/flagged_states.go:40-79` — the handler. Lines 58-62 reset a non-ticked family to `pkg.FlaggedStatesSnapshot{Family: snapshot.Family}`, which serialises `counts` zeros, `total: 0`, `rows: null` and a zeroed `ticked_at`.
- `pkg/flagged_tick.go:1319-1451` — `tickFromRows`; line 1449 is the `attachRowStates` call.
- `pkg/flagged_row_state.go:643-657` — `rowStatesField()` omits `row_states=`/`total=` when `Total() == 0`; this is why a zero tick's line carries no `row_states=` field.
- `pkg/flagged_tick_stale.go` — `RowsStale` and `rowsStaleField()`.

Measured evidence for the shape this closes (`~/Library/Logs/claude-wrapper/stderr.log`, 2026-12-09): `21:15:57 claude-wrapper stopped`; `21:16:01 re-adopted 22 live session(s)`; `21:16:02 flagged-tick served persisted rows: 116 rows read 2m16s ago (no read since start)`; `21:16:23 flagged-tick opened=0 refused=12 skipped=104 considered=116 … rows_age=2m39s` — no `row_states=` field. The endpoint read at `21:16:18`, inside that tick and before it stored anything, reported `total=0, rows=[]` while the vault index held 2.
</context>

<requirements>
1. **Thread the publish decision explicitly — do not use a shared mutable flag.** Split `tickFromRows` into `tickFromRows(ctx, rows)` (unchanged signature, delegates with `publishStates=true`) and a new `tickFromRowsWith(ctx, rows []FlaggedRow, publishStates bool)`. `tickAndLog` calls `tickFromRowsWith(ctx, rows, !fromDisk)`. Split `attachRowStates` the same way: `attachRowStates(ctx, rows, result, now)` delegates to `attachRowStatesWith(ctx, rows, result, now, publishStates bool)`. When `publishStates` is false, `attachRowStatesWith` must NOT call `storeStates`; it still calls `publishBrokenCard` and still sets `result.RowStates` and `result.RowStateCounts`, so the line, the card and the decision pass are unchanged. **Only the read endpoint's measurement is withheld** — that is the whole scope of the abstention. `Tick(ctx)` (`pkg/flagged_tick.go:1061-1068`) reads fresh rows in this process, so it keeps `publishStates=true`.

2. **Record the abstention on the tick, with its own time.** Add `abstained string` and `abstainedAt time.Time` to `FlaggedTick`, both guarded by the existing `statesMu`, plus `func (t *FlaggedTick) FlaggedAbstention() string` returning the reason under that mutex. In `tickAndLog`, set them when `fromDisk` is true (`abstentionNoReadSinceStart`, and the tick's own `t.now()`) and clear both on every other path — set them on every call, so a later healthy tick clears them.
   The `lastStates == nil` branch of `FlaggedStates()` (`pkg/flagged_row_state.go:316-323`) must then return `FlaggedStatesSnapshot{Family: t.OwnVault.Name, TickedAt: t.abstainedAt}` rather than a zero `TickedAt`, so the endpoint can say **when** the abstention was taken. Without this the abstained family serialises `0001-01-01T00:00:00Z`, which is not a reading. Declare `const abstentionNoReadSinceStart = "no-read-since-start"` in `pkg/flagged_row_state.go`.

3. **Put the reason on the tick line, without colliding with the failed-read field.** In `tickAndLog`, after `tickFromRowsWith`:
   - `stale == nil` and `fromDisk` → `result.RowsStale = abstentionNoReadSinceStart`.
   - `stale != nil` → `result.RowsStale = staleReason(stale)` (unchanged — the read failure is the more actionable reason), and additionally log `flagged-tick abstained: no-read-since-start — the served %d rows were read %s ago, so no count is published`.
   - neither → leave `result.RowsStale` empty.
   The `RowsStale` field is one string; do not overwrite a read-failure reason with the abstention.

4. **Extend the handler's source interface.** Add `FlaggedAbstention() string` to `FlaggedStatesSource`. Build each family entry as a `map[string]any` rather than the current embedded struct, so the aggregate keys are genuinely absent when not measured:
   - always: `"family"`, `"ticked"`, `"ticked_at"` — the snapshot's own time, which for an abstained family is the abstention's tick time (requirement 2), not the zero time.
   - `ticked == true`: add `"counts"` (the `RowStateCounts`), `"total"` (the int), `"rows"` (the slice; use `[]RowStateEntry{}` when nil, so a genuine empty tick serialises `[]` and not `null`).
   - `ticked == false`: add `"abstained"` only — `source.FlaggedAbstention()`, or `abstentionNoTickYet` (`const abstentionNoTickYet = "no-tick-yet"`, declared in the handler package) when it returns `""`. Add none of `counts`, `total`, `rows`.
   Keep the existing 503 `no-tick-yet` whole-response branch exactly as it is, and keep the loopback and method guards unchanged.

5. **Tests (Ginkgo/Gomega, internal `package pkg` / `package handler`, matching the existing files).**
   - `pkg/flagged_row_state_test.go`, inside the existing `Describe("the snapshot")` block: (a) a tick whose cache was seeded from disk with no read landed publishes no classification — `FlaggedStates()` returns `false`, `FlaggedAbstention()` returns `"no-read-since-start"`, and the returned snapshot's `TickedAt` is the tick's time, not the zero time; (b) a tick whose read completed and returned zero rows publishes a genuine zero — `FlaggedStates()` returns `true`, `FlaggedAbstention()` returns `""`, `Total` is `0`. Drive (a) with `cache.seedFromDisk(rows, readAt)` and `tick.tickAndLog(ctx, cache)`, as `pkg/flagged_cache_test.go:283-309` does; drive (b) with `cache.store(rows, nil, duration, readAt)` so `fromDisk` is false.
   - **(a2) the tick line, same test or beside it** — capture `Logf` lines as `pkg/flagged_cache_test.go:283-309` does and assert the run contains `rows_stale=no-read-since-start` and does **not** contain `flagged-tick abstained:`. Then a second case that seeds from disk and *also* fails the read (`cache.store(nil, someErr, duration, readAt)` after `seedFromDisk`) must log `rows_stale=read-error` (or the mapped reason) **and** the `flagged-tick abstained: no-read-since-start` line — the two states must not overwrite each other.
   - `pkg/handler/flagged_states_test.go`: (c) an abstained family's **marshalled** body carries none of the keys `counts`, `total`, `rows`, carries `ticked:false`, `abstained:"no-read-since-start"`, and its `ticked_at` is the supplied real time. Assert on the decoded JSON map, never on the struct — a zero-valued struct field with `omitempty` still serialises, and that is the trap this spec exists to catch. (d) Update the existing spec `names a family that has not ticked yet, without counts, beside one that has` — it currently asserts `pending["total"] == 0`; it must now assert the key is absent and `abstained` is `"no-tick-yet"`. (e) A **wiring** spec that drives the real `*pkg.FlaggedTick` (not the fake) through `NewFlaggedStatesHandler`: `seedFromDisk` → `tickAndLog` → serve, and assert `ticked:false` / `abstained:"no-read-since-start"` with no `counts`/`total`/`rows`. This is the one spec that proves the tick→handler seam, which a fake can bypass.
   - Extend `fakeFlaggedStatesSource` with `abstained string` and `tickedAt time.Time` fields and the new method.

6. **The `## Unreleased` bullet is already written** — a `fix:`-prefixed entry describing this change sits under `## Unreleased` in `CHANGELOG.md` (added to make the preflight baseline green). Do **not** add a second bullet for the same change. If you change the file set that bullet names, update it in place rather than appending.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass; `make precommit-go` **and** `make precommit` must be green at the repo root.
- Do NOT change the tick's decision pass: opens, nudges, refusals, skips and the broken-rows card behaviour for a *published* tick are unchanged. The abstention removes only the state publish.
- Do NOT change `rowStatesField()`'s existing `Total()==0` omission.
- Do NOT add a new dependency, config key, or credential.
- Match the file's error style and comment style: comments explain WHY, never restate the code.
- Keep `Tick(ctx)` and every other caller of `tickFromRows` / `attachRowStates` on the publishing path.
</constraints>

<verification>
Run `make precommit-go` at the repo root — it must pass (`tidy`, `format`, `lint`, `go-test`). ⚠️ `make precommit` alone does **not** compile or test Go in this repo: its `test` target runs only the Node and Python suites, so a green `precommit` proves nothing about this change. Then run `make precommit` for the repo checks (`check-versions`, `check-changelog`, `check-wrote-nothing`). Both must pass.

Then confirm the change landed:

```
grep -rn 'abstentionNoReadSinceStart' pkg/ | head        # the constant exists and is used
grep -rn 'FlaggedAbstention' pkg/ | head                 # both the tick and the handler interface
grep -rn 'tickFromRowsWith' pkg/ | head                  # the publish decision is threaded
grep -rn 'abstained' pkg/handler/flagged_states.go | head
```

Each grep must return at least one line, and the `make go-test` run must include the served-from-disk-abstains, completed-read-zero-publishes, abstained-JSON-omits-aggregates, tick-line-abstention and real-tick-wiring specs.

Finally, walk each `<summary>` bullet and each numbered requirement above against the change and state in your final message which check covers each one.
</verification>
