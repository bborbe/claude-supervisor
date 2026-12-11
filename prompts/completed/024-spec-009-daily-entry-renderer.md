---
status: completed
spec: [009-session-census-daily-tick]
summary: Added pkg/sessioncensus daily-entry renderer (DailyInput/Activity/IdleSession types + RenderDaily) reproducing the committed fixture byte for byte, with parity, difference, empty-set, short-id and no-live-identifier specs
execution_id: claude-supervisor-census-daily-exec-024-spec-009-daily-entry-renderer
dark-factory-version: v0.201.3
created: "2026-12-10T20:40:00Z"
queued: "2026-12-10T19:38:38Z"
started: "2026-12-10T19:38:59Z"
completed: "2026-12-10T20:08:40Z"
---

# pkg/sessioncensus: the day-end entry renderer and its parity fixture

<summary>
- A pure renderer turns one day's census result into the dated markdown entry the goal page carries
- The committed fixture is the oracle: a synthetic result renders it byte for byte, and a different result renders different text
- The entry keeps the same four instrument lines, the same two lists and the same parked reasons the Python wrote
- Only two things change textually: the heading and the schedule line name the daemon tick, and the census line reads "in-process snapshot"
- A session with a parked reason appears under the not-closable list; every other idle session is closable
- Empty lists and empty buckets render as "none" / "no sessions" rather than an empty string
- The fixture carries no live session id or session name, so the public repo publishes only placeholders
- The renderer reads no file, spawns no process and writes no page; only its parity spec reads the fixture
</summary>

<objective>
Add the pure half of the day-end census to `pkg/sessioncensus`: the entry's input value types and `RenderDaily`, which produces the exact markdown the committed fixture captures. This fixes the rendering contract every later prompt composes, so the writer, the instrument readers and the scheduler are built against one frozen shape.
</objective>

<context>
Read `pkg/sessioncensus/` as spec 008 left it — in particular:

- `pkg/sessioncensus/testdata/daily-entry.md` — the capture of `claude-session-census-daily.py --dry-run` (2026-12-10 18:52, exit 0). **It is the oracle and it is already committed. Never regenerate it from `RenderDaily`, never edit it, never reformat it.** If your renderer disagrees with it, the renderer is wrong. Its sha256 is pinned by the spec's AC1 and checked in `<verification>`.
- `pkg/sessioncensus/render.go` — `Render`'s conventions: a pure text builder, `ctx` threaded only for the cancellation path, families/lines joined with `"\n"`, exactly one trailing newline, doc comments that name the measurement behind a constant.
- `pkg/sessioncensus/logline.go` — the house style for a frozen text format: the format is written into the function's doc comment and no caller may re-derive it.
- `pkg/sessioncensus/census.go` — the value-type style (`Census`, `Fleet`): plain structs with per-field doc comments saying what an absent value means.
- `pkg/sessioncensus/render_parity_test.go` — the parity-test shape: a helper builds the synthetic input from the fixture, one `It` compares, a second `It` proves the renderer reads its input.
- `pkg/sessioncensus/sessioncensus_suite_test.go` — in-package specs, qualified `ginkgo.` / `gomega.` imports, one suite.

The reference implementation is the Python daily census. It is NOT in this repo (the container mounts only this repo), so its behaviour is carried by the fixture and restated below where it matters. Do not go looking for the script on the host.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-package-layout-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/sessioncensus/daily.go` — the constants and the input types.**
   ```go
   const (
       // DailyCarrier names the carrier in the entry's heading and its schedule
       // line. It replaces the launchd label the Python quoted, because the
       // plist it named no longer exists.
       DailyCarrier = "`claude-wrapper` session-census-daily tick"
       // DailyEntryMarker is the substring every day-end entry's heading carries.
       // The per-date idempotence check matches a line that starts with
       // "## <date>" AND contains this marker, so no other dated entry is
       // mistaken for the census.
       DailyEntryMarker = "day-end idle census"
   )

   // dailyBucketOrder is the emission order of the activity buckets. A bucket
   // with a zero count is omitted, so a quiet day prints a shorter line rather
   // than a row of zeros.
   var dailyBucketOrder = []string{
       "working", "light", "gated", "watching", "unclassified", "idle", "unknown",
   }

   // ActivitySession is one session as `session-activity.py --json` reported it.
   // RenderDaily does not read these; the daily tick filters the slice to the
   // idle, non-test-harness population.
   type ActivitySession struct {
       SessionID   string
       Name        string
       Bucket      string
       TestSession bool
   }

   // Activity is the third instrument: the idle buckets and the two idle
   // populations. IdleExcludingTestSessions is the population SC1 is measured
   // over; IdleTotal is the raw bucket, quoted only beside it.
   type Activity struct {
       WindowMin                 int
       Counts                    map[string]int
       IdleTotal                 int
       IdleExcludingTestSessions int
       RulePrefixes              []string
       RulePattern               string
       // Sessions is deliberately NOT here: RenderDaily never reads it. The
       // probe's per-session rows belong to prompt 3's Activity type.
   }

   // IdleSession is one row of the entry's two lists. Parked is the reason the
   // session is NOT closable — "parked: `status: hold` on <page>",
   // "parked — <closer line>", "already closed — <closer line>" or
   // "unreadable — <closer line>". Empty means a manager could have closed it.
   type IdleSession struct {
       SessionID string
       Name      string
       Parked    string
   }

   // DailyInput is everything one entry renders from.
   type DailyInput struct {
       // Stamp is "YYYY-MM-DD HH:MM", the minute the run happened.
       Stamp    string
       Carrier  string
       // At is the configured wall-clock time, "23:55".
       At       string
       PID      int
       // Total is the in-process live session count.
       Total    int
       // Statuses is the registry status split (busy/idle/shell/waiting).
       Statuses map[string]int
       Activity Activity
       Idle     []IdleSession
   }

   // RenderDaily renders the day-end entry.
   func RenderDaily(ctx context.Context, in DailyInput) (string, error)
   ```
   Build it from per-section helpers, one per row group, in `render.go`'s style — `renderDailyStatus`, `renderDailyBuckets`, `renderDailyPopulation`, `renderDailyLists`, `renderDailySchedule` — returning the lines each section contributes. `.golangci.yml` runs `funlen` 80 / `gocognit` 20 / `nestif` 4, and `<verification>` runs that linter, so a single function holding all of requirement 2 will fail the gate the prompt itself sets.
   `RenderDaily` is pure: it reads no file, spawns nothing and reaches for no clock. Its only error is a cancelled context (`errors.Wrap(ctx, ctx.Err(), "render daily entry")` when `ctx.Err() != nil`).

2. **The exact text.** `RenderDaily` returns these lines, joined with `"\n"`, ending with exactly one `"\n"` after the last content line. Placeholders are described underneath; the committed fixture is the authority for every literal character, including the em dashes, the `·` separators and the blank lines.
   ```
   ## <Stamp> — day-end idle census (<Carrier>)

   Schedule: <Carrier> · `--session-census-daily-at <At>` · daemon pid <PID>.

   - in-process snapshot → `claude_sessions_total <Total>`
   - registry `~/.claude/sessions/*.json`, pid-alive → `<status split>` of <status sum>
   - `session-activity.py --json` (<WindowMin> m window) → <buckets>
   - **idle: <IdleTotal> total · <IdleExcludingTestSessions> excluding test-harness sessions** — the SC1 population (rule: prefixes <prefixes> + `<pattern>`)

   **Closable idle — <closable count>** (live, idle, not parked):
   <closable rows, or `- none`>

   **Not closable — <blocked count>**:
   <blocked rows, or `- none`>
   ```
   a. **Heading**: `"## " + in.Stamp + " — " + DailyEntryMarker + " (" + in.Carrier + ")"`, with `DailyEntryMarker = "day-end idle census"`. Build it from the constant, never from a second copy of the literal: prompt 2's `HasEntry` greps the constant, so a heading hardcoded separately would let the two drift and the skip path would stop matching. The carrier already carries its own backticks; do not add another pair.
   b. **Schedule**: `"Schedule: " + in.Carrier + " · `--session-census-daily-at " + in.At + "` · daemon pid " + strconv.Itoa(in.PID) + "."`.
   c. **Census line**: exactly `"- in-process snapshot → `claude_sessions_total <Total>`"`. There is no trailing `— (dry run …)` and no `— <census line>` segment: the number comes from the in-process snapshot, so there is no second run to quote.
   d. **Status split**: keys of `in.Statuses` sorted ascending, each rendered `"<status> <n>"`, joined with `" · "`, the whole wrapped in one backtick pair. Then `" of " + strconv.Itoa(sum)` where sum is the total of the counts. An empty map renders `none` in place of the split (still inside the backticks).
   e. **Buckets**: iterate `dailyBucketOrder`; for each bucket with a non-zero count render `"<bucket> <n>"`, joined with `" · "`. A bucket absent from `in.Activity.Counts` is zero and is omitted. When no bucket is non-zero render `no sessions`. Counts for keys outside `dailyBucketOrder` are never rendered (an unknown bucket is not a number the entry can explain).
   f. **Population line**: `"- **idle: <IdleTotal> total · <IdleExcludingTestSessions> excluding test-harness sessions** — the SC1 population (rule: prefixes <prefixes> + `<pattern>`)"`, where `<prefixes>` is every entry of `RulePrefixes` wrapped in backticks and joined with `", "` (empty slice → `none`) and `<pattern>` is `RulePattern` inside backticks (empty → `?`).
   g. **Lists**: split `in.Idle` into closable (`Parked == ""`) and blocked (`Parked != ""`), preserving the input order — the probe's order is the entry's order and must not be sorted. The headers are `"**Closable idle — <n>** (live, idle, not parked):"` and `"**Not closable — <n>**:"`.
   h. **Rows**: closable → ``"- `<short id>` \"<name>\""``; blocked → ``"- `<short id>` \"<name>\" — <Parked>"``. `short id` is the first 8 characters of `SessionID`; when the id is shorter than 8, use the whole id rather than slicing (a slice would panic), and `?` when it is empty. `name` is `Name`, or `-` when it is empty.
   i. An empty list renders the single line `- none` under its header.

3. **Do not touch the fixture.** `pkg/sessioncensus/testdata/daily-entry.md` is committed and correct. Do not rewrite it, do not "fix" a trailing newline in it, do not generate it from `RenderDaily`. If your first render differs, read the fixture line by line and fix the renderer.

4. **`pkg/sessioncensus/daily_test.go` — the parity specs. The `Describe` text below is grepped by `<verification>`; use it verbatim.**
   - `Describe("daily-parity: the entry renderer reproduces the captured fixture", …)` with:
     - `It("renders the captured fixture byte for byte", …)` — build the synthetic input (requirement 5), call `RenderDaily`, and assert `rendered + "\n"` equals `os.ReadFile("testdata/daily-entry.md")` byte for byte. The extra `"\n"` is deliberate: the capture is the `--dry-run` stdout, which appends one newline to the entry, and the writer (a later prompt) adds the same blank separator line to the page. Print one `lines=<n> equal=<bool>` line via `ginkgo.GinkgoWriter.Printf`.
     - `It("renders a different text for a different set", …)` — take the synthetic input, move one idle session from closable to blocked (give it a `Parked` reason), and assert the rendered text differs from the first render. A renderer that ignores its input passes the fixture case and fails this one.
     - `It("renders the empty lists and an empty activity set as none", …)` — an input with no idle sessions and no non-zero buckets renders `- none` twice and `no sessions` once, **and an input with an empty `Statuses` map renders `→ none of 0`**, and still ends with exactly one `"\n"`.
     - `It("renders a short session id without panicking", …)` — a `SessionID` of `"abc"` renders `` `abc` ``, not a slice panic.
     - `It("carries no live identifier in the fixture", …)` — read the fixture and assert (a) every backticked 8-character hex run matches `^0000000[0-9]$`, (b) every double-quoted name begins with `Placeholder `, and (c) exactly 6 lines contain `Placeholder `. This is AC1's "no live identifier or session name survives", enforced in Go so a future edit that pastes a real capture fails here.
5. **The synthetic input that reproduces the fixture.** Put it in one helper (`parityDailyInput()`) in `daily_test.go`, built from these values:
   - `Stamp: "2026-12-10 18:52"`, `Carrier: DailyCarrier`, `At: "23:55"`, `PID: 12345`, `Total: 46`.
   - `Statuses: map[string]int{"busy": 22, "idle": 15, "shell": 7, "waiting": 1}`.
   - `Activity: Activity{WindowMin: 15, Counts: map[string]int{"working": 36, "light": 3, "watching": 1, "idle": 6}, IdleTotal: 6, IdleExcludingTestSessions: 6, RulePrefixes: []string{"drill-work", "claude-wrapper", "claude-supervisor-"}, RulePattern: "^claude-[0-9a-f]{2}$"}`.
   - `Idle`: four closable rows `00000001`…`00000004` named `Placeholder Task One`…`Placeholder Task Four` with empty `Parked`; then two blocked rows:
     - `00000005`, `Placeholder Task Five`, `Parked: "parked: `defer_date 2026-12-17` on Placeholder Goal Five"`;
     - `00000006`, `Placeholder Task Six`, `Parked: "parked — closer: PARKED 2026-12-10T17:31:56.712Z 👤 You: pick — 1. Placeholder option one · 2. Placeholder option two · 3. Leave it as is"`.
   These two parked strings are the exact shapes the instrument prompt's `ParkedReason` produces; do not invent a different wording here.

6. **`CHANGELOG.md`.** Add one bullet under the existing `## Unreleased` heading:
   `- feat: pkg/sessioncensus renders the day-end idle-census entry from an in-process snapshot, the activity buckets and the parked reasons, with a byte-for-byte parity test against the captured entry`
   Never edit a released section.

7. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–6. Confirm `RenderDaily` reads no file and spawns nothing, that `testdata/daily-entry.md` is byte-identical to its committed state, and that no `time.Now()` appears in `daily.go`.
</requirements>

<constraints>
- The entry's shape is frozen to the committed fixture. Its heading is `## <YYYY-MM-DD HH:MM> — day-end idle census (<carrier>)`, so a date-scoped grep still finds exactly one entry per day.
- The fixture is the oracle and is already committed: never regenerate it from the renderer, never edit it, never reformat it. Its sha256 is `d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77`.
- The only three textual deltas from the Python capture are: the heading carrier, the `Schedule:` line naming the daemon tick, and the census bullet reading `- in-process snapshot → claude_sessions_total <n>` with no trailing segment. Every other line, including both lists and the parked reasons, is byte-identical.
- The repo is **public**: the fixture carries no live session id and no live session name. Never add one.
- No new metrics, no dashboard panel, no Pushgateway series, no config knob. The renderer takes its values as arguments.
- `github.com/bborbe/errors` only (`errors.Wrap`, `errors.Errorf`, `errors.Wrapf`); no `fmt.Errorf`. Thread `ctx` through `RenderDaily`.
- Ginkgo v2 + Gomega, in-package, qualified (non-dot) imports, one suite. No mocks: real values and `ginkgo.GinkgoT().TempDir()` where a file is needed.
- The clock is injected everywhere else in this package; `RenderDaily` takes none and a bare `time.Now()` is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero). Run these instead, and each must exit 0:
  - `go build ./...`
  - `go test ./pkg/sessioncensus/... -count=1`
  - `golangci-lint run ./pkg/sessioncensus/`
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-parity'` — exits 0 and names the four parity specs (AC1).
- `shasum -a 256 pkg/sessioncensus/testdata/daily-entry.md` — prints `d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77` (AC1: the fixture was not regenerated).
- Every backticked 8-character hex id in the fixture is a placeholder (AC1: no live id survives). Run:
  ```
  grep -oE '`[0-9a-f]{8}`' pkg/sessioncensus/testdata/daily-entry.md | grep -vc '^`0000000[0-9]`$'
  ```
  and read the printed number: it must be `0`. `grep -vc` prints a count and exits 1 when that count is 0, so the printed number is the assertion, not the exit code.
- `grep -c 'Placeholder ' pkg/sessioncensus/testdata/daily-entry.md` — prints `6` (AC1).
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
