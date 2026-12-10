---
status: completed
spec: [009-session-census-daily-tick]
summary: 'Added pkg/sessioncensus DailyWriter that inserts day-end entries newest-first under the goal page''s # Results heading with per-date idempotence and an optimistic compare-and-swap, plus nine Ginkgo specs and a changelog bullet.'
execution_id: claude-supervisor-census-daily-exec-025-spec-009-goal-page-writer
dark-factory-version: v0.201.3
created: "2026-12-10T20:40:00Z"
queued: "2026-12-10T19:38:38Z"
started: "2026-12-10T20:08:42Z"
completed: "2026-12-10T20:14:15Z"
---

# pkg/sessioncensus: the goal-page writer (placement, compare-and-swap, per-date idempotence)

<summary>
- The day-end entry lands directly below the results heading and above the newest existing entry, so the page stays newest-first
- A page without that heading fails loudly and is left byte-identical
- A second run on a date that already carries an entry writes nothing and reports a skip
- A concurrent writer is never overwritten: the page's identity is taken before the read and re-checked before the replace, and a change restarts the attempt
- Three failed attempts fail the run and leave the page untouched
- The new page is staged outside the vault and renamed into place, so no temporary sibling ever appears for the vault's git sync to pick up
- Every read of the page is bounded
</summary>

<objective>
Write the only component that mutates the goal page: a writer that inserts one rendered entry under `# Results` newest-first, is idempotent per local date, and survives a concurrent append from the page's own manager session through an optimistic compare-and-swap. Without this, the daily tick has nothing to write into and a second writer's line is silently lost.
</objective>

<context>
Read:

- `pkg/sessioncensus/daily.go` as prompt 1 left it — `DailyCarrier`, `DailyEntryMarker`, `DailyInput`, `RenderDaily`. This prompt consumes a rendered entry string; it never renders one.
- `pkg/sessioncensus/tick.go` — the field-vs-constant pattern (`VaultReadTimeout` field defaulting to `DefaultVaultReadTimeout`) and the `writeLine` habit of treating a side-effect failure as logged-but-not-fatal. Here a failed page write IS fatal to the run, so the opposite choice is deliberate: the entry either lands or the run reports a failure.
- `pkg/sessioncensus/tick_test.go` — the fault-injection shape: a narrow interface, a fake, `ginkgo.GinkgoT().TempDir()`, a fixed clock, assertions on bytes on disk.
- `docs/session-census.md` — the house style for describing a contract in the package's own doc; this prompt writes no doc, but the vocabulary (bound names, one-home rules) is the same.

The reference implementation is the Python daily census's `write_entry` / `_signature` / `read_goal` / `write_goal_atomic`. It is NOT in this repo. Its four behaviours are restated below and are the contract:

- it refuses to write when the heading is missing or when nothing dated follows the heading;
- it is idempotent per `(date, marker)`, checked both as a fast path before the instruments run and again under the swap;
- it stages the new page under `~/.claude/state/` and renames it into place, because a truncating write would destroy a page carrying hundreds of dated entries;
- it takes the page's `(mtime_ns, size, inode)` before the read and again immediately before the replace, and abandons the attempt when they differ — advisory locking was rejected because the other writer takes no lock, so a lock would only exclude ourselves.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-file-io-guide.md` (if present; otherwise follow `pkg/sessioncensus/tick.go`'s `os.OpenFile` / `os.MkdirAll` handling)
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/sessioncensus/dailywriter.go` — the value types.**
   ```go
   const (
       // DefaultDailyAttempts is how many times the compare-and-swap retries a
       // page that moved under it. Three is the Python's own bound: a page whose
       // signature changes three times in a row is not converging, and a fourth
       // attempt only lengthens a run that is already wrong.
       DefaultDailyAttempts = 3
       // DefaultPageTimeout bounds one read of the goal page. It is the same
       // 45 s the 60 s census allows a vault read: the page is ~450 KB and the
       // daemon reads it on a machine that is by definition busy at 23:55.
       DefaultPageTimeout = 45 * time.Second
   )

   // PageSignature is the cheap identity of the page's contents, used only to
   // detect that someone else changed it. It is deliberately not a hash: the
   // check must be cheaper than the read it guards.
   type PageSignature struct {
       ModTimeNanos int64
       Size         int64
       Inode        uint64
   }

   // DailyVerdict is what one insert did.
   type DailyVerdict string

   const (
       // DailyWritten means the entry was inserted.
       DailyWritten DailyVerdict = "ok"
       // DailySkipped means the date already carried an entry; the page was not
       // touched.
       DailySkipped DailyVerdict = "skip"
   )

   // DailyWriter inserts day-end entries into the goal page.
   type DailyWriter struct {
       // Path is the goal page.
       Path string
       // TempDir is where the new page is staged, outside the vault so no
       // `.tmp` sibling ever appears for obsidian-git. Default
       // ~/.claude/state/idle-census.
       TempDir string
       // Attempts bounds the compare-and-swap; zero uses DefaultDailyAttempts.
       Attempts int
       // ReadTimeout bounds one read; zero uses DefaultPageTimeout.
       ReadTimeout time.Duration
       // Stat reads the page's signature. nil uses the package function
       // signature(path). It is a field, not a bare call, because the
       // concurrent-writer spec must move the signature between the read and
       // the replace.
       Stat func(path string) (PageSignature, error)
       Now  libtime.CurrentDateTimeGetter
   }

   // signature returns the page's (ModTimeNanos, Size, Inode). It must not be
   // left to a helper that returns a zero value: Inode comes from a checked
   // syscall.Stat_t assertion (`st, ok := info.Sys().(*syscall.Stat_t)`), so a
   // non-darwin or unexpected Sys() yields an error rather than a silent 0.
   // forcetypeassert is enabled in this repo, so the two-value form is required.
   func signature(path string) (PageSignature, error)

   // HasEntry reports whether the page already carries a day-end entry for the
   // local date `day` ("YYYY-MM-DD"). It is the scheduler's fast path and the
   // one-shot's guard; Insert re-checks under the swap.
   func (w DailyWriter) HasEntry(ctx context.Context, day string) (bool, error)

   // Insert inserts one rendered entry for `day`, newest-first under
   // "# Results", under an optimistic compare-and-swap.
   func (w DailyWriter) Insert(ctx context.Context, day string, entry string) (DailyVerdict, error)
   ```

2. **`HasEntry`.** Read the page under the read bound (a `context.WithTimeout` of the writer's `ReadTimeout`, defaulting to `DefaultPageTimeout`), then return true when any line satisfies `strings.HasPrefix(line, "## "+day) && strings.Contains(line, DailyEntryMarker)`. A read failure is returned as an error — never `false`. The scheduler treats an unreadable page as a reported failure, so a swallowed error would turn "cannot read" into "no entry yet" and run the whole census against an unreadable page.

3. **`Insert` — the algorithm, in this order.** Attempt at most `attempts` times (default `DefaultDailyAttempts`):
   a. `before, err := signature(w.Path)`.
   b. Read the page text under the read bound: check `ctx.Err()` before the read and again after it, returning `errors.Wrapf(ctx, ctx.Err(), "read %s exceeded %s", w.Path, w.ReadTimeout)` — `os.ReadFile` ignores a context, so the bound is enforced by these two checks, the same mechanism `pkg/sessioncensus/source.go` uses. A `ReadTimeout` of zero means `DefaultPageTimeout` (45 s).
   c. Split with `strings.SplitAfter(text, "\n")` so every element keeps its own newline and the reassembled page is byte-identical where it was not edited.
   d. **Heading first**: find the index of the line whose content equals `# Results` after stripping only the trailing `"\n"` (`strings.TrimSuffix(line, "\n") == "# Results"`). Absent → `errors.Errorf(ctx, "no # Results heading in %s", w.Path)` — a page with no heading fails even when a same-date entry line is present, because the contract is the heading, not the line.
   e. **Skip check**: if any line matches the `HasEntry` predicate for `day`, return `DailySkipped` with no write.
   f. **Insert point**: the index of the first line AFTER the heading whose content starts with `"## "`. Absent → `errors.Errorf(ctx, "%s carries no dated entry to insert before", w.Path)` — the entry is never appended at the end of the page, because the page's contract is newest-first.
   g. **Stage**: build `next := strings.Join(lines[:at], "") + blockOf(entry) + strings.Join(lines[at:], "")` and write it to a temp file in the stage directory (requirement 4). Nothing is written into the vault directory.
   h. **Re-stat immediately before the rename**: `after, err := signature(w.Path)`; if `after != before`, remove the staged file and `continue` to the next attempt. The re-stat must come **after** staging, not before it: staging a ~450 KB page takes long enough for a concurrent append to land, and a re-stat taken before the stage would not see it — that is exactly the lost-update AC3 forbids.
   i. **Rename**: `os.Rename(staged, w.Path)`. Return `DailyWritten`.
   After the loop, return `errors.Errorf(ctx, "goal page kept changing under the write (%d attempts); nothing written", attempts)`.

4. **Staging and replace.**
   - `blockOf(entry string) string` (unexported): strip one trailing `"\n"` from the entry, split on `"\n"`, emit every line newline-terminated, then emit one further `"\n"`. The result is the entry plus exactly one blank separator line, which is what the committed fixture's trailing blank line represents.
   - Stage: `os.MkdirAll(w.TempDir, 0o750)`; write `filepath.Join(w.TempDir, fmt.Sprintf("goal-%d-%d.tmp", os.Getpid(), w.now().Time().UnixNano()))` with `os.WriteFile(tmp, []byte(next), 0o644)`. The name comes from the **injected** clock through a `now()` helper that falls back to a real clock only when `w.Now` is nil — a bare `time.Now()` is a defect (see `<constraints>`), and a spec needs a deterministic name.
   - Replace: `os.Rename(tmp, w.Path)`. On failure remove the temp file and return `errors.Wrapf(ctx, err, "rename %s into %s", tmp, w.Path)`. Both paths live under the operator's home on one volume, so the rename is atomic; say so in a doc comment and do not add a copy fallback.
   - Never write a temporary file beside the target. A `.tmp` inside the vault is picked up by the vault's git sync.

5. **`pkg/sessioncensus/dailywriter_test.go` — the specs. The `Describe` text is grepped by `<verification>`; use it verbatim.** Use `ginkgo.GinkgoT().TempDir()` for both the page's directory and the stage directory.
   - `Describe("daily-writer: placement, idempotence and compare-and-swap", …)`:
     - `It("reports an entry for a date that already carries one", …)` — `HasEntry` on a page holding `## 2026-12-10 23:55 — day-end idle census (…)` with `day: "2026-12-10"` returns `true`; the same page with `day: "2026-12-11"` returns `false`. `HasEntry` is the scheduler's and the one-shot's fast path, so it needs its own assertions rather than being covered through `Insert`.
     - `It("returns an error, never false, when the page cannot be read", …)` — a missing path returns an error; a `false` here would turn "cannot read" into "no entry yet" and run the whole census against an unreadable page.
     - `It("reads a real page's signature", …)` — call the package `signature` on a real temp file, append a byte, call it again; assert `Size` grew, `ModTimeNanos` changed, and `Inode` is non-zero. This is the only spec that exercises the production stat path; every other CAS spec injects a fake, so without it a helper returning a zero `PageSignature` would pass the whole suite.
     - `It("inserts directly below the results heading", …)` — a page whose body is `# Results`, a blank line, then two existing dated entries. Insert. Assert the inserted block's first line is at the index the previous first `## ` line occupied (compute it from the file before and after), that the two pre-existing entries still follow in their original order, and that the entry text is present verbatim. AC2's placement assertion.
     - `It("fails and writes nothing when the heading is absent", …)` — a page with no `# Results`. Assert an error, and that the file's bytes are unchanged.
     - `It("fails and writes nothing when nothing dated follows the heading", …)` — `# Results` as the last line. Assert an error and unchanged bytes.
     - `It("skips a second run on the same date", …)` — insert twice with the same `day`. Assert the first verdict is `DailyWritten`, the second `DailySkipped`, and the page's bytes are identical before the second call and after it. AC2's idempotence assertion.
     - `It("re-reads when the page moves under the write and keeps the other writer's line", …)` — a fake `Stat` whose second call appends `"\n## 2026-12-10 19:00 — manager note\n"` to the page and returns a changed signature; every other call returns the true signature. Assert the final page contains BOTH the census entry and `manager note`, and that `Stat` was called more than twice (a re-read happened). AC3's forward direction.
     - `It("fails after three attempts when the signature keeps moving", …)` — a fake `Stat` returning a fresh, never-equal signature on every call. Assert an error naming the attempt count and that the page's bytes are unchanged. AC3's converse.
     - `It("leaves no temporary file beside the page", …)` — after a successful insert, `os.ReadDir` of the page's directory lists exactly one entry (the page itself), and the stage directory holds no leftover `.tmp`.
   - A helper `writePage(t, dir, body string) string` writes a page and returns its path, so each spec reads as one assertion.

6. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- feat: pkg/sessioncensus writes the day-end entry under the goal page's results heading newest-first, with per-date idempotence and an optimistic compare-and-swap against the page's second live writer`
   Never edit a released section.

7. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–6. Confirm no write path exists outside `Insert`, that no temporary file is ever created in the vault directory, and that `HasEntry` returns an error rather than `false` when the page cannot be read.
</requirements>

<constraints>
- One entry per local date. **Placement is the index rule, not "directly below"**: the entry goes at the index of the first line after the `# Results` heading whose content starts with `"## "`, so it sits above the newest existing entry and the page stays newest-first. A page with no `# Results` heading fails and writes nothing.
- A second run on the same date reports `skip` and leaves the page byte-identical. The one-shot form (`--session-census-daily-once`, a later prompt) shares this same skip path.
- A concurrent writer is never overwritten: the signature is taken before the read and re-taken immediately before the replace; a change abandons the attempt and re-reads; after 3 attempts the run fails with the page untouched.
- The staged temp file lives outside the vault (`~/.claude/state/idle-census`), so no `.tmp` sibling ever appears for obsidian-git to pick up, and the rename is atomic so a truncating write cannot destroy a page of dated entries.
- Bounds are named, not "reasonable": goal-page read 45 s, write attempts 3.
- The goal page has a second live writer (its own manager session appends `# Results` entries), so the write must survive a concurrent append rather than assume it is alone.
- `github.com/bborbe/errors` only (`errors.Errorf`, `errors.Wrap`, `errors.Wrapf`); no `fmt.Errorf`. Thread `ctx` through every call that can fail.
- Ginkgo v2 + Gomega, in-package, qualified imports, one suite. No mocks: real files in `ginkgo.GinkgoT().TempDir()`.
- The clock is injected (`libtime.CurrentDateTimeGetter`); a bare `time.Now()` anywhere in the package is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero). Run these instead, and each must exit 0:
  - `go build ./...`
  - `go test ./pkg/sessioncensus/... -count=1`
  - `golangci-lint run ./pkg/sessioncensus/`
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-writer'` — exits 0 and names the seven writer specs (AC2, AC3).
- `! grep -q 'os.CreateTemp' pkg/sessioncensus/dailywriter.go` — the stage path is explicit, so no `CreateTemp` can be pointed at the page's own directory by a later edit.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
