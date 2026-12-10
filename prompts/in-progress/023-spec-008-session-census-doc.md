---
status: failed
spec: [008-session-census-tick]
execution_id: claude-supervisor-census-exec-023-spec-008-session-census-doc
dark-factory-version: v0.201.3
created: "2026-12-09T18:45:10Z"
queued: "2026-12-09T22:17:27Z"
started: "2026-12-10T12:17:26Z"
completed: "2026-12-10T12:26:35Z"
lastFailReason: 'execute prompt: docker run failed: wait command: exit status 137'
---

# docs/session-census.md: the classification contract

<summary>
- A tracked page states the census' classification contract: what each of the four axes means, where its value comes from, its default and its folds
- The page states the two invalid reasons and the one contradiction they mark, so a dashboard reader can tell a defect from a label
- The page lists every series with its label keys and says which series disappear when a reading is missing
- The page states the named bounds and what a partial run means, and the frozen log line with the round that reads it
- The page names its difference from the manager census, which is a different, read-only census over managers
- A test keeps the page's enum table honest against the code, so a new label value cannot ship undocumented
</summary>

<objective>
Write `docs/session-census.md`, the tracked contract for the per-minute session census: the classification matrix, the series, the bounds, the log line, and how it differs from `docs/manager-census.md`. Then add one spec that fails when a label value exists in code but not on the page.
</objective>

<context>
Read `docs/manager-census.md` — the page this one must be distinguished from. It describes a read-only, per-manager lifecycle census served over `GET /api/1.0/managers` and the `manager_census` MCP tool; it buckets managers and writes nothing. The session census is the opposite shape: a per-minute label census pushed to a pushgateway. **Do not edit `docs/manager-census.md`** — link to it.

Read `docs/sweep-gate.md` for the house style of a ported-tick contract page: a header table (reference, ported date, package, owner), a "Why it lives here" section that cites the repo's own boundary, then the contracts as tables.

Read `pkg/sessioncensus/` as prompts 1–4 left it — the enums, `Classify`, `ManagerNameResolves`, `Render`, `FleetReader`, `TokenCounter`, `StartupKills`, `LogLine`, `Tick`. The page states what the code does; where the two disagree, the code is right and the page is the bug.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-doc-best-practices.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **Create `docs/session-census.md`.** No `# H1`-only stub: start with the header table, then `##` sections. It must contain, in this order:
   a. **Header table**: the source it replaces (the vault-side `claude-session-census.py` and its launchd job, both retired once the Go tick is proven live), the package (`pkg/sessioncensus`), the owner (`claude-wrapper`), and the cadence (60 s).
   b. **Why it lives here**: the repo owns "spawn/control **and periodic fleet ticks**"; the census is a fleet tick. One sentence, no more.
   c. **The classification matrix** — one table row per axis:
      | axis | source | values | default | folds |
      |---|---|---|---|---|
      | `kind` | the registry name (a manager name) or the anchor page type | `manager`, `worker`, `invalid` | `worker` when neither resolves, counted on `axis="kind"` | a manager on a headless session → `invalid` |
      | `mode` | the registry entry's `entrypoint` | `interactive`, `headless`, `invalid` | `headless` when absent, counted on `axis="mode"` | `cli` → `interactive`; `sdk-cli` → `headless`; anything else → `invalid` with `reason="entrypoint"` |
      | `role` | a manager name or a goal/topic anchor → `manager`; else the anchor task's `role` | `manager`, `agent`, `human`, `unknown` | `unknown` | any other task value (e.g. `operator`) → `unknown` |
      | `task_mode` | the anchor task's `mode` | `interactive`, `headless`, `unknown` | `unknown` (no task anchor) | `non_interactive` → `headless` |
      State that every session resolves a `kind` and a `mode` and neither is ever `unknown`, and that `claude_sessions_total` always equals the number of live registry entries, so the mix panel's stack height stays equal to the total.
   d. **The manager-name rule**: the root (`Fleet Manager`) by exact name; every other manager by the goal or topic page its name resolves to, as given or with one trailing ` Manager` removed, and then one trailing ` Goal` / ` Topic` from that stripped form. A name that merely ends in ` Manager` but resolves to no page is a worker. State why the rule is not anchor presence: the fleet manager has no subject page, and keying `kind` on the anchor exported it as a worker.
   e. **The two invalid reasons**: `entrypoint` (an entrypoint outside `{cli, sdk-cli}`) and `manager_headless` (a manager, by name or by a goal/topic anchor, on an `sdk-cli` session — a combination that cannot exist). State that an `invalid` session still contributes exactly one `claude_sessions` series, and that `role`/`task_mode` have no invalid state: they fold to `unknown`.
   f. **The series table**: all twelve families, each with its label keys and the condition under which it is omitted. Include `claude_session_census_partial` as the run marker (1 = a bounded reader did not finish). State the two omissions explicitly: `claude_fleet_absent_age_seconds` is present only while a role has absent rows (a zero time-to-open is not a reading), and `claude_fleet_startup_kills` is omitted when the wrapper log is unreadable (never zeroed).
   g. **Bounds**: a table of `VAULT_READ_TIMEOUT` 45 s, `FLEET_ROWS_TIMEOUT` 45 s, push timeout 25 s, `TOKEN_WINDOW_MIN` 15 min, with one sentence per bound saying what a reader that exceeds it does.
   h. **The log line**: the frozen format, the path `~/Library/Logs/claude-session-census.log`, the consumer (`commands/steps/round-readings.md`, which reads `tok 15m manager=` and fails the round when the line is missing), and the rule that only a hard failure writes `FAIL <reason>` with no `tok` slot.
   i. **The fleet family's source**: `scripts/flagged-rows.py` invoked as a subprocess, never re-derived; a classifier that does not declare the `parked` branch, or that fails, yields `claude_fleet_rows_census_ok 0` and no row series.
   j. **The difference from the manager census** — a section that names `docs/manager-census.md` and states: that page classifies *managers* into lifecycle buckets and answers over HTTP and MCP with no push; this page classifies *sessions* into four label axes and pushes to a pushgateway every minute. Neither replaces the other.
   k. **Known limits**: anchors come from the local vault-api index, which serves a page's `claude_session_id` only — a session named only in a task's `metrics_sessions` list reads as unanchored; an unparseable registry entry is not counted as a session; a cancelled read produces a partial push rather than a complete one.

2. **`pkg/sessioncensus/docs_test.go` — keep the page honest.** `Describe("docs: the classification contract names every enum value", …)`: read `../../docs/session-census.md`, and for each value of `Kinds`, `Modes`, `Roles`, `TaskModes` and each of `ReasonEntrypoint`/`ReasonManagerHeadless`, assert the page contains that value as a backticked literal (`` `value` ``). Also assert the page names `manager-census` and the log path. A new label value that ships without a page change fails this spec. Follow `pkg/sweepgate/docs_test.go`'s shape (a package-relative path constant, `os.ReadFile`, `gomega.Expect`).

3. **`CHANGELOG.md`.** `CHANGELOG.md` has no `## Unreleased` heading today — its top heading is the released `## v0.422.1`. When `## Unreleased` is absent, create it directly above the top released `## v` section, a blank line either side, then add one bullet under it:
   `- docs: docs/session-census.md states the session census' classification matrix, series, bounds and log line, and distinguishes it from the manager census`
   Never edit a released section.

4. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–3; confirm every value in the page's tables appears in the code, and that no claim on the page contradicts `pkg/sessioncensus`.
</requirements>

<constraints>
- The page states the contract; it does not restate the sweep gate's, the fleet pusher's or the manager census' rules. Link to `docs/manager-census.md`; never edit it.
- The eleven series and their label keys are frozen; the page lists the twelve including `claude_session_census_partial`. A series the page omits is a contract gap, and a series the page invents is a defect.
- `reason` has exactly two values: `entrypoint`, `manager_headless`. Do not document a third.
- The log path and format are frozen; the page states them as frozen and names the consumer.
- Do not document a knob, flag or env override that the code does not have.
- `github.com/bborbe/errors` only in code; no `fmt.Errorf`. Ginkgo v2 + Gomega, in-package, qualified imports, one suite.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite is host-dependent and exceeds the timeout). Run `go build ./... && go test ./pkg/sessioncensus/... -count=1` and `golangci-lint run ./pkg/sessioncensus/` instead — both must exit 0. The authoritative `make precommit` runs on the host after all five prompts.
- `test -f docs/session-census.md` — the contract page exists (AC7).
- `grep -c 'manager-census' docs/session-census.md` — prints a number greater than or equal to `1` (AC7).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='docs'` — exits 0.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
