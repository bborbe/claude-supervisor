---
status: failed
spec: [008-session-census-tick]
execution_id: claude-supervisor-census-exec-021-spec-008-fleet-tokens-logline
dark-factory-version: v0.201.3
created: "2026-12-09T18:45:10Z"
queued: "2026-12-09T22:17:27Z"
started: "2026-12-10T12:01:52Z"
completed: "2026-12-10T12:10:38Z"
lastFailReason: 'execute prompt: docker run failed: wait command: exit status 137'
---

# Fleet family, token window, startup kills and the frozen log line

<summary>
- The coverage family still comes from the fleet's own classifier, invoked as a bounded subprocess, never re-derived in Go
- A classifier that is missing, stale, slow or failing yields `claude_fleet_rows_census_ok 0` and no row series — never a fabricated zero
- A classifier whose output names a branch the census does not know is a named error, not a quiet zero
- Per-session output tokens are summed over a 15-minute window from the session transcripts, with the same field and the same arithmetic the sibling activity script uses
- Startup kills are counted from the wrapper's own log since local midnight, and the series is omitted rather than zeroed when that log is unreadable
- Every run appends exactly one line in the format the manager round greps, and a degraded run still writes it with the reason in the fleet slot
</summary>

<objective>
Add the three remaining data sources and the log line to `pkg/sessioncensus`: the fleet classifier subprocess, the 15-minute token window, the startup-kill counter, and the one-line log renderer. Nothing here pushes or schedules; the tick that composes these arrives in the next prompt.
</objective>

<context>
Read `pkg/sessioncensus/` as prompt 1 and prompt 2 left it — `Census`, `Fleet`, `Session`, `Stats`, `Render` — and:

- `pkg/flagged_rows_source.go` — `CommandRunner` (`Run(ctx, name string, args ...string) ([]byte, error)`), `ExecCommandRunner`, and the doc comment that explains why the argv is fixed and has no shell. This prompt's runner is the same idea with an environment and a timeout, because the classifier needs a `PATH` that finds `vault-cli` and a `HOME` that finds the vault config.
- `pkg/session_registry.go` — `transcriptReader.transcriptPath`: the projects slug is the cwd with `/` and `.` replaced by `-`, and the file is `<slug>/<session-id>.jsonl`.
- `commands/steps/round-readings.md` — the manager round's reading: it greps `tok 15m manager=` out of `~/Library/Logs/claude-session-census.log` and fails the round when the line is missing. That is the only consumer; the format is frozen.
- `pkg/sweepgate/runner.go` — how a bounded subprocess failure is reported in this repo.

The Python behaviours this prompt reproduces are stated in the requirements; the script itself is not in this repo and must not be looked for.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-context-cancellation-in-loops.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-time-injection.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/sessioncensus/command.go` — one bounded subprocess.**
   ```go
   // Command is one subprocess, with its own environment and bound.
   type Command struct {
       Name string
       Args []string
       // Env is the child's whole environment. Empty inherits the parent's.
       Env []string
       // Timeout bounds the run; zero leaves it to the caller's context.
       Timeout time.Duration
   }

   // CommandRunner runs one command and returns its stdout.
   type CommandRunner interface {
       Run(ctx context.Context, cmd Command) ([]byte, error)
   }

   // ExecCommandRunner is the production runner.
   type ExecCommandRunner struct{}
   ```
   `ExecCommandRunner.Run` uses `exec.CommandContext`, sets `cmd.Env` when non-empty, captures stdout and stderr separately, and on a non-zero exit returns `errors.Errorf(ctx, "run %s failed: exit %d: %s", cmd.Name, code, lastNonEmptyLine(stderr))` — the LAST stderr line, because a traceback's first line is `Traceback (most recent call last):` and the cause is the last. A start failure (`exec.ErrNotFound`) is wrapped with the command name. Never include the environment in an error.

2. **`pkg/sessioncensus/fleet.go` — the coverage family.**
   ```go
   // DefaultFleetRowsTimeout bounds the classifier. It is a whole-fleet probe
   // (a vault scan plus a liveness probe per row) and the census runs every 60 s,
   // so a slow run degrades to census_ok 0 instead of starving the session mix.
   // Named, not "reasonable".
   const DefaultFleetRowsTimeout = 45 * time.Second

   // The fleet family's closed vocabularies. FleetStates' order IS the emission
   // order of claude_fleet_rows, and FleetQuantiles' order is the emission order
   // of the two absent-age lines — one home each, so a later prompt cannot
   // reorder them by accident.
   var (
       FleetKinds     = []string{"task", "goal", "topic"}
       FleetStates    = []string{"live", "absent", "unknown", "parked", "held"}
       FleetQuantiles = []float64{0.5, 0.9}
   )

   // FleetReader produces the coverage family from the fleet's own classifier.
   type FleetReader struct {
       // Script is the classifier path; empty resolves it (requirement 3).
       Script string
       // CacheDir is the plugin cache root, default ~/.claude/plugins/cache/claude-supervisor/supervisor.
       CacheDir string
       // MarketplaceDir is the fallback clone, default ~/.claude/plugins/marketplaces/claude-supervisor.
       MarketplaceDir string
       // Python is the interpreter, default "python3".
       Python string
       // ProjectsDir is the transcript root the absent-row ages are read from,
       // default ~/.claude/projects.
       ProjectsDir string
       Runner CommandRunner
       Timeout time.Duration
       Now     libtime.CurrentDateTimeGetter
   }

   // Read runs the classifier once and returns the family, the count of absent
   // rows with no transcript, and an error when the family cannot be published.
   func (r FleetReader) Read(ctx context.Context) (*Fleet, int, error)
   ```
   `Read` must do, in this order:
   a. Resolve the script when `r.Script` is empty: list `CacheDir`, keep the subdirectory names that parse as dotted integers (`versionKey`), sort them numerically, and take the newest one whose `scripts/flagged-rows.py` exists — **version sort, never mtime**, which is install order. Fall back to `<MarketplaceDir>/scripts/flagged-rows.py`. Neither present → error naming both roots.
   b. Read the resolved script and require it to declare the `parked` branch (`strings.Contains(text, "\"parked\"")`). A script without it maps a parked row to `absent`, which puts a row that must not be resumed into the coverage denominator. Error text must name the path and say the claude-supervisor plugin must be updated.
   c. Run `<Python> <script> --json --no-pane` through `Runner` with `Timeout` (defaulting to `DefaultFleetRowsTimeout`) and an environment built by `classifierEnv()`. Both flags are load-bearing — `pkg.ExecFlaggedRowsSource` passes the same pair, and without `--no-pane` the classifier's pane probe blocks until the 45 s bound fires, so every healthy fleet would degrade to `census_ok 0`. The environment starts from `os.Environ()`; when `exec.LookPath("vault-cli")` succeeds, prepend its directory to `PATH` if absent; set `HOME` from `os.UserHomeDir()` when the environment carries none. Doc-comment why: under launchd the daemon's `PATH` is `/usr/bin:/bin:/usr/sbin:/sbin` and the classifier resolves `vault-cli` from `PATH`.
   d. Decode `{"rows": [...]}` where a row carries `kind`, `role`, `session_id`, `branch`, `refused []string`. Decode failure → error naming the first 200 bytes of stdout.
   e. Per row: `kind` outside `task`/`goal`/`topic` → error naming it. `role` is `manager` when the kind is goal or topic or the row's `role` is `manager`, else `worker`. `state` from `rowState(ctx, row)` (requirement 3). `counts[kind][role][state]++`.
   f. For a row whose state is `absent`: resolve the newest `ProjectsDir/*/<session_id>.jsonl`; when none exists `untimed++`, else append `max(0, now - mtime)` seconds to `ages[role]`.
   g. Return `&Fleet{Counts: counts, Ages: ages}, untimed, nil`.

3. **`pkg/sessioncensus/fleet_state.go` — the branch map, total over the classifier's vocabulary.**
   ```go
   // branchState maps the classifier's branch to a coverage state. It is total
   // over `resolve_branch`'s vocabulary; `skip` is absent here on purpose because
   // it carries two meanings, split by the row's own `refused` reasons.
   var branchState = map[string]string{
       "jump": "live", "direct": "live",
       "resume": "absent", "create": "absent", "open-manager": "absent",
       "degraded": "unknown", "unknown": "unknown",
       "parked": "parked",
       "held-owner-live": "held",
   }

   // rowState answers one row's coverage state, or a named failure.
   func rowState(ctx context.Context, row fleetRow) (string, error)
   ```
   `branch == "skip"` → `"held"` when `refused` contains `manager-row`, else `"live"` (a live session with no pane IS live). A branch not in `branchState` → `errors.Errorf(ctx, "branch outside the state map: %q", branch)` — never a quiet zero.

4. **Point `Render` at the shared vocabularies.** In `pkg/sessioncensus/render.go`, replace the literal fleet state list and the literal quantile pair with `FleetStates` and `FleetQuantiles`. The state order and the quantile order must have exactly one home; a second literal list is the drift this refactor removes. Do not change the rendered bytes — the parity spec from prompt 1 must still pass unchanged.

5. **`pkg/sessioncensus/tokens.go` — the 15-minute window.**
   ```go
   const (
       // TokenWindowMin is the gauge's fixed span: two reads of it must be
       // comparable and the dashboard query needs no matching parameter.
       TokenWindowMin = 15
       // tokenTailBytes bounds one transcript read. A window is minutes long and a
       // transcript is append-only, so the newest tail always covers it.
       tokenTailBytes = 4_000_000
   )

   // TokenCounter sums per-session output tokens over the window.
   type TokenCounter struct {
       ProjectsDir string
       Now         libtime.CurrentDateTimeGetter
       Window      time.Duration // defaults to TokenWindowMin minutes
   }

   // Counts returns one entry per session id that has a readable transcript.
   // A session with no transcript, or with one untouched since the window
   // opened, is simply absent from the map.
   func (t TokenCounter) Counts(ctx context.Context, sessionIDs []string) map[string]int
   ```
   **A cancelled read is a partial count, not a failure:** check `ctx.Err()` between sessions and return the map built so far, so a bound on the token phase costs freshness rather than the whole push.
   Rules, reproduced exactly: `cutoff := now - window`; `cutoffISO := cutoff.UTC().Format("2006-01-02T15:04:05")`. For each id, take the newest `<ProjectsDir>/*/<id>.jsonl`. Skip the read entirely when its mtime is before the cutoff — a transcript untouched since the window opened cannot hold a message inside it, and without this every run re-parses every transcript to learn that almost all contributed nothing. Otherwise seek `max(0, size-tokenTailBytes)`, drop the partial first line only when the seek landed mid-file, and for each line: skip unless it contains `"assistant"` (a cheap prefilter before decoding), decode, require `type == "assistant"`, require the first 19 characters of `timestamp` to be `>= cutoffISO` (both are UTC `YYYY-MM-DDTHH:MM:SS` prefixes), and add `message.usage.output_tokens`. An unreadable transcript contributes 0 and no error: a token count is a family, not the census, and a failed token read must never cost the session mix. No `time.Now()`.

6. **`pkg/sessioncensus/startup_kills.go`.**
   ```go
   const (
       // startupKillMarker is the wrapper's own wording for a spawn terminated at
       // the startup deadline.
       startupKillMarker = `rested in "starting"`
       // wrapperStampLayout is the wrapper's log stamp; only the first 19 chars
       // are read.
       wrapperStampLayout = "2006/01/02 15:04:05"
   )

   // StartupKills counts spawns killed at the startup deadline since local
   // midnight. nil means the log could not be read, which is NOT zero: publishing
   // 0 for a missing log would claim a clean day the census cannot see.
   func StartupKills(path string, now time.Time) *int
   ```
   Local midnight is `time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())`. A line whose first 19 characters do not parse is not counted.

7. **`pkg/sessioncensus/logline.go` — the frozen line.**
   ```go
   // LogLine renders the one line a run appends to the census log.
   //
   // Format, frozen: the manager round reads `tok 15m manager=` out of it and a
   // missing line fails that round.
   //   <stamp> claude-session-census: ok total=<n> series=<n> <stats> | <mix> | tok 15m manager=<sum> worker=<sum> | fleet <note>
   func LogLine(c Census, stats Stats, fleetNote string) string

   // FleetNote renders the `fleet` slot: the published counts, the classifier's
   // failure, and — prefixed — the reason a bounded read did not finish.
   func FleetNote(c Census) string

   // FailLine renders the only other line a run may write: a hard failure, with
   // no `tok` slot, because a run that pushed nothing has no token sum to report.
   func FailLine(now time.Time, reason string) string
   ```
   - `<stamp>` = `c.Now.Format("2006-01-02T15:04:05-0700")` — the Python's `%Y-%m-%dT%H:%M:%S%z`, which has no colon in the offset.
   - `series` = the number of distinct `claude_sessions` tuples.
   - `<stats>` = space-joined `k=v` sorted by key over: `anchored` and `subjects` from `stats`; `ids` and `tok_sessions` both = the count of distinct non-empty session ids; `defaulted_kind`, `defaulted_mode`, `invalid_entrypoint`, `invalid_manager_headless`, `manager_named` counted from `c.Sessions`.
   - `<mix>` = space-joined `kind/mode/role/task_mode=<n>`, sorted by the tuple.
   - `manager` = the sum of output tokens over sessions whose `Role` is `manager`; `worker` = the sum over every other session.
   - `FleetNote`: `c.Fleet != nil` → `"<rows> rows, <c.FleetUntimed> absent untimed"` where rows is the sum of every count; `c.Fleet == nil` → `"unavailable: " + c.FleetErr`; when `c.Partial` prefix `"partial: " + c.PartialReason + "; "`. A degraded run therefore still writes the line, with the reason in the fleet slot.
   - `FailLine` = `<stamp> claude-session-census: FAIL <reason>`.

8. **Tests.** The `Describe` texts are grepped by the spec's verification; use them verbatim.
   - `Describe("fleet: the fleet family comes from flagged-rows.py", …)`:
     - `It("publishes every state including zero", …)` — a fake runner returning rows across all three kinds and several branches; assert the rendered `claude_fleet_rows` lines cover every state of every present kind/role pair, `census_ok 1`, and the absent ages are nearest-rank of the observed values.
     - `It("degrades to census_ok 0 when the classifier fails", …)` — a fake runner returning an exit error whose stderr is a two-line traceback ending `FileNotFoundError: 'vault-cli'`; assert the error names the LAST line, and a census with `Fleet == nil` renders `claude_fleet_rows_census_ok 0` and contains no `claude_fleet_rows{` line.
     - `It("refuses a classifier that does not declare parked", …)` — a temp script file without the word `parked`; assert the error names the path and the rendered census carries `census_ok 0`.
     - `It("refuses a branch outside the state map", …)` — a row with `branch: "frobnicate"`; assert the error names the branch.
     - `It("invokes the script with a fixed argv and a bound", …)` — the fake runner records the `Command`; assert `Name` is the interpreter, `Args` ends `--json --no-pane`, `Timeout` is 45 s, and `Env` carries a `PATH` that contains the resolved `vault-cli` directory when one exists.
   - `Describe("log line: one line per run in the frozen format", …)`:
     - a census shaped like the parity fixture produces a line matching `^.+ claude-session-census: ok total=36 series=5 .* \| tok 15m manager=[0-9]+ worker=[0-9]+ \| fleet .+$`, and `strings.Contains(line, "tok 15m manager=")`.
     - a partial census with `Fleet == nil`, `FleetErr: "classifier exit 1"` and `PartialReason: "task index unavailable"` produces a line whose fleet slot is `partial: task index unavailable; unavailable: classifier exit 1`.
     - `FailLine` contains `FAIL ` and does not contain `tok`.
   - `Describe("tokens: the window and the arithmetic", …)` — a temp projects dir with one transcript carrying three assistant records (two inside the window, one before it) and one `user` record with a usage block; assert only the two inside are summed. A transcript whose mtime is older than the window yields no entry in the map.
   - `It("startup kills reset at local midnight", …)` — a temp log with one kill line before local midnight, one after, and one kill line with an unparseable stamp; count is 1. A missing path returns nil.

9. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- feat: pkg/sessioncensus reads the fleet coverage family from flagged-rows.py, sums per-session output tokens over 15 minutes, and writes the census log line`
   Never edit a released section.

10. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–10; confirm no `time.Now()` outside a doc comment and that no subprocess is started from a test (every test uses a fake `CommandRunner` or a temp file).
</requirements>

<constraints>
- The fleet family keeps its current source: `flagged-rows.py`, invoked as a subprocess. Never re-derive a row's branch in Go — a second classifier drifts, and the tick and the census would then disagree about the same row.
- A failed or stale classifier yields `claude_fleet_rows_census_ok 0` and OMITS `claude_fleet_rows`, never a fabricated zero.
- `FLEET_ROWS_TIMEOUT = 45` and `TOKEN_WINDOW_MIN = 15` are named constants, not "reasonable" values.
- The log path and format are frozen; `commands/steps/round-readings.md` reads `tok 15m manager=` and a missing line fails that round.
- `claude_fleet_startup_kills` is omitted when the wrapper log is unreadable; `claude_fleet_absent_age_seconds` is omitted when a role has no absent rows. Neither is ever zeroed to stand in for a missing reading.
- The eleven series and their label keys are frozen; this prompt adds no series.
- The Pushgateway credential is never read here and never appears in a log line or an error.
- `github.com/bborbe/errors` only; no `fmt.Errorf`. `ctx` threaded through every call that can fail.
- Ginkgo v2 + Gomega, in-package, qualified imports, one suite. No real subprocess in a test.
- The clock is injected (`libtime.CurrentDateTimeGetter`); `time.Now()` is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite is host-dependent and exceeds the timeout). Run `go build ./... && go test ./pkg/sessioncensus/... -count=1` and `golangci-lint run ./pkg/sessioncensus/` instead — both must exit 0. The authoritative `make precommit` runs on the host after all five prompts.
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='fleet'` — exits 0 (AC6).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='log line'` — exits 0 (AC5).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='tokens'` — exits 0.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
