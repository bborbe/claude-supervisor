---
status: completed
spec: [008-session-census-tick]
execution_id: claude-supervisor-census-exec-019-spec-008-sessioncensus-renderer
dark-factory-version: v0.201.3
created: "2026-12-09T18:45:10Z"
queued: "2026-12-09T22:17:27Z"
started: "2026-12-10T11:38:25Z"
completed: "2026-12-10T11:52:23Z"
---

# pkg/sessioncensus: classification rules, series specs, renderer, value-level parity

<summary>
- A new Go package can turn a list of live sessions into the exact Prometheus exposition the per-minute Python census pushes today
- Every session resolves a `kind`, a `mode`, a `role` and a `task_mode` from closed enums, and no label outside those enums can be rendered
- The two documented defaults (kind → `worker`, mode → `headless`) are visible as counters, so a silent default cannot hide a regression
- A session that cannot be classified is rendered `invalid` on the axis that failed, never as `unknown`
- A manager detected by its registry name is counted, and that detection is one function whose disablement makes the parity test fail
- The checked-in payload fixture is the oracle: a synthetic session set reproduces it value by value, and a second, different set produces a different payload
- The only series added to the frozen eleven is the partial-run marker, which reads 0 on a clean run
- Quantiles are nearest-rank, so a time-to-open value is always a value some row actually had
</summary>

<objective>
Create `pkg/sessioncensus` and give it everything that has no I/O: the closed label enums and their folds, the pure classification of one session from its registry name, entrypoint and anchor page, the census value type, the nearest-rank quantile, and the renderer that produces the frozen exposition text. This is the contract every later prompt builds on; nothing here reads a file, spawns a process or pushes anything.
</objective>

<context>
Read `CLAUDE.md` (the architecture map; note that it is gitignored and cannot enter a PR), `pkg/flagged_tick.go` for the struct-of-collaborators and package-level-constant style, and `pkg/managerfleet/bucket.go` for a pure classification function with a documented closed vocabulary.

The reference implementation is the Python census that this package replaces. It is NOT in this repo (the container mounts only this repo), so its behaviour is carried by the fixture:

- `pkg/sessioncensus/testdata/census-payload.prom` — the captured payload, 91 lines. It is the shape and value oracle. **Never regenerate it, never edit it, never add a live identifier to it.** Every `session_id` is already a deterministic placeholder.
- The Python's own semantics are restated in this prompt where they matter. Do not go looking for the script on the host.

Read before changing anything:
- `pkg/sessioncensus/testdata/census-payload.prom` — every family, every HELP/TYPE pair, every label order.
- `pkg/flagged_tick.go` — package-level constants with doc comments that name the measurement or ruling behind the value; that is the style the enum and mutation constants must follow.
- `pkg/managerfleet/bucket.go` — a pure `BucketFor` over a closed vocabulary, with a test that fails until a new vocabulary member is placed deliberately. `Classify` is the same shape.
- `pkg/sweepgate/prepare_test.go` — `fixedClock()`: `libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime { return libtime.DateTime(fixedNow) })`. Use exactly that to inject a clock in tests.
- `pkg/sweepgate/sweepgate_suite_test.go` — the suite shape to copy: in-package tests, qualified `ginkgo.` / `gomega.` imports (no dot imports), `ginkgo.RunSpecs(t, "… Suite")`.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-package-layout-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-enum-type-pattern.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-prometheus-metrics-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-time-injection.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **Create `pkg/sessioncensus`** (`package sessioncensus`, copyright header identical to `pkg/flagged_tick.go`). Add `pkg/sessioncensus/sessioncensus_suite_test.go` with `func TestSessioncensus(t *testing.T)` running `"Sessioncensus Suite"`, qualified `ginkgo.`/`gomega.` imports. Tests are in-package: the guards below are unexported.

2. **`pkg/sessioncensus/enums.go` — the closed vocabulary, as constants plus ordered slices.**
   ```go
   const (
       KindManager = "manager"
       KindWorker  = "worker"
       KindInvalid = "invalid"

       ModeInteractive = "interactive"
       ModeHeadless    = "headless"
       ModeInvalid     = "invalid"

       RoleManager = "manager"
       RoleAgent   = "agent"
       RoleHuman   = "human"
       RoleUnknown = "unknown"

       TaskModeInteractive = "interactive"
       TaskModeHeadless    = "headless"
       TaskModeUnknown     = "unknown"

       // AxisKind and AxisMode are the two `axis` label values on
       // claude_session_census_defaulted_sessions. There is no `role` or
       // `task_mode` axis: those two fold to `unknown` instead of defaulting.
       AxisKind = "kind"
       AxisMode = "mode"

       // ReasonEntrypoint and ReasonManagerHeadless are the ONLY two values of
       // the `reason` label. An unrecognised role or task_mode never produces a
       // third: it folds to `unknown`.
       ReasonEntrypoint      = "entrypoint"
       ReasonManagerHeadless = "manager_headless"
   )
   ```
   Plus ordered `var` slices (a slice cannot be a `const`): `Kinds`, `Modes`, `Roles`, `TaskModes` in the order the Python's tuples declare them (`kind`: manager, worker, invalid; `mode`: interactive, headless, invalid; `role`: manager, agent, human, unknown; `task_mode`: interactive, headless, unknown). Add `func InEnum(value string, allowed []string) bool`. These slices are the renderer's validation set and no later prompt may add a member without a test change.

3. **`pkg/sessioncensus/session.go` — the pure classifier.**
   ```go
   // Anchor is the page whose frontmatter names a session, as a reader resolved
   // it. PageType is `task`, `goal` or `topic`.
   type Anchor struct {
       PageType string
       Role     string
       Mode     string
   }

   // Input is one live session as the readers found it.
   type Input struct {
       SessionID string
       Name      string
       Entrypoint string
       Anchor     *Anchor
       OutputTokens int
   }

   // Session is one session's classification plus the facts the counters and the
   // token family need.
   type Session struct {
       SessionID    string
       Kind         string
       Mode         string
       Role         string
       TaskMode     string
       OutputTokens int
       // DefaultedKind is true when no anchor page and no manager name
       // classified this session, so Kind came from the documented default.
       DefaultedKind bool
       // DefaultedMode is true when the registry entry carried no entrypoint.
       DefaultedMode bool
       // InvalidEntrypoint is true when the entrypoint was present but outside
       // {cli, sdk-cli}.
       InvalidEntrypoint bool
       // InvalidManagerHeadless is true when a manager (by name or by a
       // goal/topic anchor) resolved onto a headless session.
       InvalidManagerHeadless bool
       // ManagerNamed is true when the registry NAME resolved to a manager.
       ManagerNamed bool
   }

   // Classify resolves one session. It is pure: no clock, no I/O, no error.
   func Classify(in Input, subjects map[string]bool) Session
   ```
   The resolution order, reproduced exactly:
   a. `mode`: entrypoint absent or `""` → `ModeHeadless` and `DefaultedMode = true`; `"cli"` → `ModeInteractive`; `"sdk-cli"` → `ModeHeadless`; anything else → `ModeInvalid` and `InvalidEntrypoint = true`.
   b. `named := ManagerNameResolves(in.Name, subjects)`; when true set `ManagerNamed = true`.
   c. A manager is `named || (in.Anchor != nil && (in.Anchor.PageType == "goal" || in.Anchor.PageType == "topic"))`. A manager is `Kind = KindManager`, `Role = RoleManager`, `TaskMode = TaskModeUnknown`.
   d. `in.Anchor == nil` and not a manager → `Kind = KindWorker`, `Role = RoleUnknown`, `TaskMode = TaskModeUnknown`, `DefaultedKind = true`.
   e. Otherwise the anchor is a task anchor: `Kind = KindWorker`; `Role` is `in.Anchor.Role` when it is one of `manager`, `agent`, `human`, else `RoleUnknown`; `TaskMode` is `"interactive"` → `TaskModeInteractive`, `"headless"` → `TaskModeHeadless`, `"non_interactive"` → `TaskModeHeadless`, anything else (including `""`) → `TaskModeUnknown`.
   f. **After** a–e, if `Kind == KindManager && Mode == ModeHeadless` then set `Kind = KindInvalid` and `InvalidManagerHeadless = true`. `Role` stays `RoleManager` and `TaskMode` stays `TaskModeUnknown` — the rendered series is `kind="invalid",mode="headless",role="manager",task_mode="unknown"`, and a test asserts that full label set.

4. **`pkg/sessioncensus/names.go` — the manager-name rule, and the mutation anchor.**
   ```go
   const (
       // RootManagerName is the one manager with no subject page. It is matched
       // exactly (case-insensitive), never by suffix.
       RootManagerName = "Fleet Manager"
       managerSuffix = "manager"
       goalSuffix    = "goal"
       topicSuffix   = "topic"
   )

   // ManagerNameResolves reports whether a registry name names a manager: the
   // root by exact name, or a name that resolves to a subject page once a
   // trailing ` Manager` — and then a trailing ` Goal` / ` Topic` on that
   // stripped form — is removed.
   //
   // ⚠️ AC1's mutation edits THIS function to `return false` and expects the
   // `parity` spec to fail: with name resolution disabled the fixture's sixteen
   // manager rows render as worker/unknown and the payload differs. Keep the rule
   // here and nowhere else, or the mutation stops being a one-line code change.
   func ManagerNameResolves(name string, subjects map[string]bool) bool
   ```
   Rules, in order, all comparisons case-insensitive and whitespace-trimmed: empty name → false; equal to `Fleet Manager` → true; equal to a member of `subjects` → true; strip one trailing ` manager` → if unchanged, false; if the stripped form is in `subjects` → true; strip one trailing ` goal` or ` topic` from the stripped form → true when that is in `subjects`. `subjects` holds lower-cased page titles. A worker label that merely ends in ` Manager` but resolves to no page is NOT a manager — that is the rule, not an oversight.

5. **`pkg/sessioncensus/census.go` — the value type the renderer and the log line read.**
   ```go
   // Fleet is the coverage family, as `flagged-rows.py` classified it.
   type Fleet struct {
       // Counts is kind -> role -> state -> n. Every kind/role pair present is
       // rendered with ALL five states, a missing state as 0: a zero-absent tick
       // must still emit absent=0 or the coverage denominator breaks on the days
       // coverage is best.
       Counts map[string]map[string]map[string]int
       // Ages is role -> the observed time-to-open of its absent rows, in
       // seconds. A role with no absent row has no entry and emits no age.
       Ages map[string][]float64
   }

   // Census is one run's whole result.
   type Census struct {
       // Sessions is one entry per live registry session, in no required order.
       Sessions []Session
       // Now is the injected clock's instant; it becomes last_success.
       Now time.Time
       // Fleet is nil when the classifier was unavailable.
       Fleet *Fleet
       // FleetUntimed counts absent rows with no transcript, so a quantile's
       // population is visibly smaller than the absent count.
       FleetUntimed int
       // FleetErr is the classifier's failure; non-empty exactly when Fleet is nil.
       FleetErr string
       // Kills is the startup-kill count since local midnight, or nil when the
       // wrapper log could not be read. nil omits the series; it is never 0.
       Kills *int
       // Partial marks a run in which a bounded reader did not finish.
       Partial bool
       // PartialReason names the reader that did not finish; empty on a clean run.
       PartialReason string
   }
   ```
   No accessor methods that re-derive counters: `Render` counts from `Sessions`, so the counters cannot disagree with the series.

6. **`pkg/sessioncensus/quantile.go` — `func Quantile(values []float64, q float64) (float64, bool)`.**
   Nearest-rank, exactly `sorted[min(len-1, max(0, ceil(q*len)-1))]`. `ok` is false for an empty slice. Doc-comment the reason it is nearest-rank and not interpolated: a quantile over a dozen rows is a position, and an interpolated value would report a time-to-open no row had.

7. **`pkg/sessioncensus/render.go` — `func Render(ctx context.Context, c Census) (string, error)`.**
   The output is the exposition text, families in this exact order, each preceded by its HELP and TYPE lines:
   `claude_sessions`, `claude_sessions_total`, `claude_session_census_last_success_timestamp_seconds`, `claude_session_census_defaulted_sessions`, `claude_session_census_invalid_sessions`, `claude_session_census_manager_named_sessions`, `claude_session_output_tokens`, `claude_fleet_rows`, `claude_fleet_absent_age_seconds` (only when `c.Fleet != nil && len(c.Fleet.Ages) > 0`), `claude_fleet_startup_kills` (only when `c.Kills != nil`), `claude_fleet_rows_census_ok`, then `claude_session_census_partial`.
   - **Take every HELP and TYPE string from `testdata/census-payload.prom` verbatim.** Do not retype them from this prompt. The one exception is the partial family, whose HELP is exactly:
     `# HELP claude_session_census_partial 1 when a bounded reader did not finish, so this push carries only the series it could compute; 0 on a clean run.`
     with `# TYPE claude_session_census_partial gauge` and the single sample `claude_session_census_partial 0` or `1`.
   - `claude_sessions`: count `Sessions` by the `(Kind, Mode, Role, TaskMode)` tuple, emit one line per present tuple, sorted by that tuple's four strings in order. Label order on the line is `kind`, `mode`, `role`, `task_mode`. A tuple with count 0 is not emitted.
   - `claude_sessions_total`: `len(c.Sessions)`.
   - `last_success`: `c.Now.Unix()`.
   - `defaulted_sessions`: two lines, `axis="kind"` then `axis="mode"`, counted from `DefaultedKind` / `DefaultedMode`.
   - `invalid_sessions`: two lines, `reason="entrypoint"` then `reason="manager_headless"`, counted from the two flags.
   - `manager_named_sessions`: count of `ManagerNamed`.
   - `output_tokens`: one line per DISTINCT non-empty `SessionID`, sorted by id, labels in order `session_id`, `role`, `census_role`, `kind`. `role` is the binary fold: `"manager"` when `Session.Role == RoleManager`, else `"worker"` — a manager is manager and everything else (agent, human, unknown) is worker, so the two shares always sum to 100%. `census_role` is the raw `Session.Role`. A later session with an id already emitted REPLACES the earlier one (the Python assigned into a dict), so the last wins and no duplicate series can be produced. A session with an empty id contributes no line.
   - `fleet_rows`: for each kind sorted, each role sorted, then the five states in the order `live`, `absent`, `unknown`, `parked`, `held`, value from the map or 0.
   - `absent_age`: for each role sorted, `quantile="0.5"` then `quantile="0.9"`, value rendered as an integer (`%d` of the truncated float).
   - `startup_kills`: `%d` of `*c.Kills`.
   - `rows_census_ok`: `1` when `c.Fleet != nil`, else `0`.
   - **Reject an out-of-enum label**: before writing any `claude_sessions` or `output_tokens` line, assert the tuple is inside `Kinds`/`Modes`/`Roles`/`TaskModes`; otherwise return `errors.Errorf(ctx, "label outside enum: %s/%s/%s/%s (session %s)", …)`. A renderer that emits a label the dashboard does not know is the failure this check exists to stop. Same for `role` and `census_role` on the token line.
   - The text ends with exactly one `\n` after the last sample, and contains no blank lines.

8. **Tests — `pkg/sessioncensus/render_parity_test.go` and `pkg/sessioncensus/enums_test.go`.** The `Describe` texts below are grepped by the spec's verification, so use them verbatim.
   - `Describe("parity: renders the captured payload value by value", …)` with:
     - `It("reproduces every family of the fixture", …)` — build the synthetic `Census` (requirement 9), `Render` it, and compare against `testdata/census-payload.prom` **value by value**: parse both texts into family name → sorted `(labels, value)` samples and assert every fixture family is present and equal, and that the set of family names differs from the fixture's by exactly `claude_session_census_partial` (whose value must be 0). Write a small unexported exposition parser in the test file; do not add a dependency. Print one `family=<name> samples=<n> equal=<bool>` line per family via `ginkgo.GinkgoWriter.Printf`.
     - `It("produces a different payload for a different registry", …)` — change three sessions' kinds/roles (for example drop the manager name on two and give one a task anchor), render, and assert at least one `claude_sessions` sample differs from the first payload. A renderer that ignores its input passes the fixture case and fails this one.
     - A comment above `ManagerNameResolves` (requirement 4) is the mutation's contract; add `It("routes manager detection through ManagerNameResolves", …)` asserting that with `subjects` naming a page, `Classify` of an `sdk-cli`-free (`cli`) session named `<subject> Goal Manager` yields `Kind == KindManager` and `ManagerNamed == true`, and that the same name with an empty `subjects` map yields `KindWorker`/`RoleUnknown`.
   - `Describe("enum: each axis resolves to its closed enum", …)` — table-driven, one row per case, and **every assertion reads the rendered `claude_sessions` line, never a detached helper**:
     | input | expected label |
     |---|---|
     | entrypoint `cli`, manager name | `kind="manager",mode="interactive",role="manager",task_mode="unknown"` |
     | entrypoint `sdk-cli`, no anchor | `kind="worker",mode="headless",role="unknown",task_mode="unknown"` |
     | no entrypoint, no anchor | same as above, plus `defaulted_sessions{axis="mode"} 1` and `{axis="kind"} 1` |
     | entrypoint `tmux`, no anchor | `mode="invalid"` and `invalid_sessions{reason="entrypoint"} 1` |
     | entrypoint `sdk-cli`, task anchor `role: agent`, `mode: headless` | `role="agent",task_mode="headless"` |
     | entrypoint `cli`, task anchor `role: agent`, `mode: headless` | `mode="interactive",task_mode="headless"` |
     | entrypoint `sdk-cli`, task anchor `role: operator` | `role="unknown"` |
     | entrypoint `sdk-cli`, task anchor `mode: non_interactive` | `task_mode="headless"` |
     | entrypoint `sdk-cli`, goal anchor | `kind="invalid",mode="headless",role="manager",task_mode="unknown"` and `claude_session_census_invalid_sessions{reason="manager_headless"} 1` |
     Render a one-session census per row and assert the expected label substring appears exactly once.
   - `It("refuses to render a label outside the enum", …)` — a `Session` with `Kind: "robot"` makes `Render` return an error naming the label; no text is returned.
   - `It("quantiles are nearest-rank", …)` — `Quantile` over `[1,2,3,4,5]` returns 3 at 0.5 and 5 at 0.9; `[7]` returns 7 at both; `[]` returns `ok == false`.

9. **The synthetic census for the parity case — build it to reproduce the fixture exactly.** Read `testdata/census-payload.prom` and derive the inputs from it; the fixture's 36 `claude_session_output_tokens` lines are the 36 sessions (the fixture's `claude_sessions_total` is 36, so every session has an id and a token value). Assign them in five buckets:
   - **16 managers**: `Entrypoint: "cli"`, a `Name` that `ManagerNameResolves` accepts against the test's subject set, `Anchor: nil`, token value from the 16 lines whose `census_role="manager"`.
   - **15 headless agent workers**: `Entrypoint: "sdk-cli"`, `Anchor: &Anchor{PageType: "task", Role: "agent", Mode: "headless"}`, from 15 of the 16 `census_role="agent"` lines.
   - **1 interactive agent worker**: `Entrypoint: "cli"`, same anchor, from the remaining `census_role="agent"` line.
   - **3 unanchored workers**: `Entrypoint: "sdk-cli"`, `Anchor: nil`, from 3 of the 4 `census_role="unknown"` lines.
   - **1 unrecognised-role worker**: `Entrypoint: "cli"` (the fixture counts this one under `mode="interactive"`, and it is the only unknown-role session with an anchor, so it must NOT be one of the three defaulted ones), `Anchor: &Anchor{PageType: "task", Role: "operator", Mode: ""}`, from the last `census_role="unknown"` line.
   Any assignment of token values within a bucket reproduces the payload, because the token series depends only on `(session_id, census_role, kind)`. Set `Now: time.Unix(1796838630, 0)` (the fixture's `last_success`). Set `Fleet.Counts` to the fixture's three kind/role pairs — `goal/manager`, `task/worker`, `topic/manager` — each with all five states, so `claude_fleet_rows` carries 15 lines; set `Fleet.Ages` to slices whose nearest-rank p50/p90 equal the fixture's four values (`manager` 109624 / 415055, `worker` 59606 / 242819) — for example a 5-value manager slice `[109624, 109624, 109624, 415055, 415055]` and a 10-value worker slice whose 5th and 9th sorted members are the two values; `FleetUntimed: 6`, because the fixture's `claude_fleet_rows{kind="task",role="worker",state="absent"}` is 16 while ten rows carry an age. Set `Kills` to a pointer to `0`. Set `Partial: false`. Put this constructor in one helper (`parityCensus(t)`) so both parity `It`s share it.

10. **`CHANGELOG.md`.** The file currently has no `## Unreleased` heading. Create exactly one, directly above the first `## v` heading, blank line either side, and add one bullet:
    `- feat: pkg/sessioncensus renders the session census' eleven frozen series from in-process classification, with a value-level parity test against the captured payload`
    Never edit a released section.

11. **Self-check before finishing.** Re-run `<verification>`. Walk requirements 1–10. Confirm no `time.Now()` appears outside a doc comment in the package, and that `testdata/census-payload.prom` is byte-identical to its committed state (`git diff --stat pkg/sessioncensus/testdata/` prints nothing).
</requirements>

<constraints>
- The eleven series and their label keys are frozen: `claude_sessions{kind,mode,role,task_mode}`, `claude_sessions_total`, `claude_session_census_last_success_timestamp_seconds`, `claude_session_census_defaulted_sessions{axis}`, `claude_session_census_invalid_sessions{reason}`, `claude_session_census_manager_named_sessions`, `claude_session_output_tokens{session_id,role,census_role,kind}`, `claude_fleet_rows{kind,role,state}`, `claude_fleet_absent_age_seconds{role,quantile}`, `claude_fleet_rows_census_ok`, `claude_fleet_startup_kills`. The one addition is `claude_session_census_partial` (0/1).
- `reason` has exactly two values: `entrypoint`, `manager_headless`. No per-axis `invalid` exists for `role` or `task_mode` — they fold to `unknown`.
- The repo is **public**. The parity fixture carries no live identifiers; never add one, never regenerate the fixture, never generate a new golden from Go output.
- `github.com/bborbe/errors` only (`errors.Errorf`, `errors.Wrap`, `errors.Wrapf`, `errors.Is`); no `fmt.Errorf`. Thread `ctx` through `Render`; `Classify` is deliberately pure and takes none.
- Ginkgo v2 + Gomega, in-package, qualified (non-dot) imports, one suite. No mocks: real values and `ginkgo.GinkgoT().TempDir()`.
- The clock is injected (`libtime.CurrentDateTimeGetter`); a bare `time.Now()` anywhere in the package is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` — must exit 0.
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='parity'` — exits 0 and names the parity specs (AC1).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='enum'` — exits 0 (AC2).
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
- `! grep -q 'time.Now()' pkg/sessioncensus/*.go` — exits 0 (the clock is injected; the package reads `c.Now`).
</verification>
