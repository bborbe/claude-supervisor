---
status: completed
spec: [009-session-census-daily-tick]
summary: Added the day-end census' three instruments (in-process status split and anchors, bounded session-activity.py and reap-closer.py readers) plus the three-arm parked classifier, with specs and a CHANGELOG bullet.
execution_id: claude-supervisor-census-daily-exec-026-spec-009-instrument-readers
dark-factory-version: v0.201.3
created: "2026-12-10T20:40:00Z"
queued: "2026-12-10T19:38:38Z"
started: "2026-12-10T20:14:17Z"
completed: "2026-12-10T20:19:40Z"
---

# pkg/sessioncensus: the three instruments and the parked classifier

<summary>
- The idle buckets and the two idle populations come from the activity probe, run as a subprocess with a named 120 s bound
- Whether an idle session is closable comes from the fleet's own closer classifier, run per session with a named 30 s bound, never re-derived
- A classifier that exits non-zero lists that session as not closable with the classifier's own reason instead of dropping it
- A session whose page carries a hold status or a future defer date is not closable, and the entry names the page and the date
- The live session count and the registry status split come from one in-process snapshot, not a second subprocess
- Every failing instrument produces a failure line and no entry — never an entry quoting zero
- The three parked arms are tested separately, because the fixture exercises only two of them
</summary>

<objective>
Add the three instruments the day-end entry quotes — the in-process session snapshot, the activity subprocess and the closer subprocess — plus the parked classifier that turns them into the two lists. Each read has a named bound, each failure is classified as fatal-to-the-run rather than folded into a zero, and the parked definition stays `reap-closer.py`'s plus the two page facts the script already read.
</objective>

<context>
Read:

- `pkg/sessioncensus/source.go` — `Snapshot`, `Source.Snapshot`, `anchorMap`, `anchorOf`, `inputsOf`. This prompt extends `Snapshot` with the status split and the anchor map, and extends `Anchor` with the three page facts the parked test needs.
- `pkg/sessioncensus/fleet.go` — the subprocess pattern this prompt copies: `resolveScript` / `defaultPluginDir`, `Python` defaulting to `python3`, `Runner` defaulting to `ExecCommandRunner`, `Timeout` defaulting to a named constant, and an argv whose flags are load-bearing.
- `pkg/sessioncensus/command.go` — `Command`, `CommandRunner`, `ExecCommandRunner`. `ExecCommandRunner` treats a non-zero exit as an error, which is right for the activity probe and wrong for the closer: the closer's exit code IS its verdict.
- `pkg/sweepgate/actions.go` — `ExitRunner` / `ExecRunner` (a non-zero exit is a verdict, not an error) and `CloserOf`, which maps `reap-closer.py`'s exits to closed / open / unreadable. Mirror the runner shape locally; do not import `pkg/sweepgate` from here.
- `pkg/vaultapi_client.go` — `VaultAPIRow`: it already carries `Title`, `Status` and `DeferDate`, so the two page facts need no new read.
- `pkg/session_registry.go` — `RegistryEntry` carries `Status` (busy / idle / shell / waiting).
- `pkg/sessioncensus/source_test.go` — `fakeRegistry`, `fakeIndex`, `newSource`: reuse them, do not write new fakes for the same seams.
- `pkg/sessioncensus/daily.go` as prompt 1 left it — `Activity`, `ActivitySession`.

The reference implementation is the Python daily census's `activity()`, `closer()`, `classify()`, `future_defer()` and `status_split()`. It is NOT in this repo; its behaviour is restated below and is the contract.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-context-cancellation-in-loops.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **Extend `Anchor` in `pkg/sessioncensus/session.go`.**
   ```go
   // Anchor is the page whose frontmatter names a session, as a reader resolved
   // it. PageType is `task`, `goal` or `topic`.
   type Anchor struct {
       PageType string
       Role     string
       Mode     string
       // Title is the page's title, which the parked reason names so a reader
       // can open the page the entry points at.
       Title string
       // Status is the page's `status`. A `hold` page parks its session.
       Status string
       // DeferDate is the page's `defer_date` as served (a bare ISO date or the
       // RFC3339 form vault-cli normalises to). Only its date part is compared.
       DeferDate string
   }
   ```
   Adding fields to a struct built with named fields is source-compatible; the existing literals in `render_parity_test.go`, `enums_test.go` and `source_test.go` keep compiling.

2. **`pkg/sessioncensus/source.go` — the snapshot carries the split and the anchors.**
   ```go
   // Snapshot is one read of every source.
   type Snapshot struct {
       Sessions []Input
       Subjects map[string]bool
       Stats    Stats
       // Statuses is the registry status split over the live entries, so the
       // entry's registry line needs no second registry read. An entry with no
       // status counts as "unknown".
       Statuses map[string]int
       // Anchors maps a session id to the page the index resolved for it. It is
       // nil on a cancelled index read, exactly like the inputs' nil anchors.
       Anchors map[string]*Anchor
       Now     time.Time
       Notes   []string
   }
   ```
   - `Snapshot` sets `Statuses: statusSplit(entries)` in both the cancelled and the complete path, and `Anchors: anchors` on the complete path (leave it nil on the cancelled path).
   - `statusSplit(entries []pkg.RegistryEntry) map[string]int` counts `entry.Status`, folding an empty status to `"unknown"`.
   - `anchorOf` fills the three new fields from `row.Title`, `row.Status`, `row.DeferDate`.

3. **`pkg/sessioncensus/dailyinstruments.go` — the activity probe.**
   ```go
   const (
       // DefaultActivityTimeout bounds the activity probe. It reads every
       // transcript under ~/.claude/projects, which is the slowest read in the
       // run; the Python allowed 120 s and the daemon must not exceed it.
       DefaultActivityTimeout = 120 * time.Second
       // DefaultCloserTimeout bounds one closer invocation. It is per session,
       // not for the whole run.
       DefaultCloserTimeout = 30 * time.Second
   )

   // ActivityReader runs `session-activity.py --json` and decodes its payload.
   type ActivityReader struct {
       // Script is the installed probe; empty resolves
       // ~/.local/bin/session-activity.py. The installed copy is the one the
       // fleet's own install step keeps in sync.
       Script  string
       // Python is the interpreter, default "python3".
       Python  string
       Runner  CommandRunner
       Timeout time.Duration
   }

   // Read runs the probe once.
   func (r ActivityReader) Read(ctx context.Context) (Activity, error)
   ```
   - argv is exactly `[]string{script, "--json"}`; the bound is `DefaultActivityTimeout`.
   - Decode into a private payload struct mirroring the probe's JSON keys verbatim: `window_min`, `counts`, `idle_total`, `idle_excluding_test_sessions`, `test_session_rule` (`prefixes`, `pattern`), and `sessions` (each with `sid`, `name`, `bucket`, `test_session`). Map `sid` → `ActivitySession.SessionID`.
   - A non-zero exit, a spawn failure or a timeout is an error wrapping `run session-activity` — never a zero-valued `Activity`. A non-JSON payload is an error naming the first 200 bytes of stdout.

4. **The closer probe, with the exit code as its verdict.**
   ```go
   // Closer exit codes, reap-closer.py's own vocabulary. They are the verdict,
   // not an error: a PARKED exit is a successful classification.
   const (
       CloserClosed     = 0
       CloserOpen       = 1
       CloserUnreadable = 2
       CloserParked     = 3
   )

   // DailyExitRunner runs one command and reports its exit code. A non-zero exit
   // is a verdict; only a spawn failure or an exhausted bound is an error.
   // Same shape as pkg/sweepgate.ExitRunner.
   type DailyExitRunner interface {
       Run(ctx context.Context, name string, args ...string) ([]byte, int, error)
   }

   // DailyExecRunner is the production runner.
   type DailyExecRunner struct{}

   // CloserReader asks the fleet's own closer classifier about one session.
   // Re-deriving its rule here is forbidden: a second classifier drifts from the
   // one the fleet reaps on.
   type CloserReader struct {
       // Script is reap-closer.py; empty resolves
       // <marketplace>/claude-supervisor/scripts/reap-closer.py via
       // defaultPluginDir, which this package already has.
       Script  string
       Python  string
       Runner  DailyExitRunner
       Timeout time.Duration
   }

   // Verdict returns the classifier's exit code and its own text for one
   // session. An exit outside 0..3 folds to CloserUnreadable and its text falls
   // back to "reap-closer exit <n>" when the classifier printed nothing.
   func (r CloserReader) Verdict(ctx context.Context, sessionID string) (int, string, error)
   ```
   - argv is exactly `[]string{script, sessionID}`; the bound is `DefaultCloserTimeout`.
   - `DailyExecRunner.Run` captures stdout only, returns `0` on success, the exit code on `*exec.ExitError`, and `-1` plus the error on a spawn failure — the same shape as `pkg/sweepgate/actions.go`'s `ExecRunner.Run`. ⚠️ That shape maps a **context-kill** to `(-1, nil)` as well, because a killed child is an `*exec.ExitError` with `ExitCode() == -1`. `Verdict` must therefore own the bound rather than inherit the runner's error: wrap `ctx` with `context.WithTimeout(ctx, DefaultCloserTimeout)` before calling `Run`, and after `Run` returns, if `ctx.Err() != nil` return `errors.Wrapf(ctx, ctx.Err(), "reap-closer %s exceeded %s", sessionID, DefaultCloserTimeout)`. An exhausted bound is then an error that makes the run `FAIL`; it is never folded into "not closable", and never reported as exit -1.

5. **`ParkedReason` — the three arms, in the Python's order.**
   ```go
   // ParkedReason returns the reason a live idle session is NOT closable, or ""
   // when a manager could have closed it. The order is the Python's and is
   // load-bearing for the reason text only: a page fact is cheaper to read than
   // a transcript scan, so it is reported first.
   func ParkedReason(
       ctx context.Context, anchor *Anchor, closer CloserReader, sessionID, today string,
   ) (string, error)
   ```
   a. `anchor != nil && anchor.Status == "hold"` → ``"parked: `status: hold` on " + pageName(anchor)``.
   b. `anchor != nil && futureDefer(anchor.DeferDate, today)` → ``"parked: `defer_date " + anchor.DeferDate[:10] + "` on " + pageName(anchor)``.
   c. Otherwise call `closer.Verdict`; then, with `text := strings.TrimSpace(closerText)` — the classifier's stdout ends in a newline, and that newline must not reach the byte-fixed reason:
      - `CloserParked` → `"parked — " + text`;
      - `CloserClosed` → `"already closed — " + text`;
      - `CloserUnreadable` → `"unreadable — " + text`;
      - `CloserOpen` → `""` (closable).
   - `pageName(anchor)` is `anchor.Title`, or `-` when the title is empty (the same convention the entry uses for a session name).
   - `futureDefer(value, today string) bool`: take `value[:10]` when the value is at least 10 bytes and that prefix parses as `2006-01-02`; return `prefix > today`. `today` is the run's local date as `2006-01-02`. A bare date and the RFC3339 form therefore compare identically.
   - The two reason strings are byte-fixed by the fixture: `parked: `status: hold` on <page>`, `parked: `defer_date <date>` on <page>`, `parked — <closer line>`. Do not reword them.

6. **`pkg/sessioncensus/dailyinstruments_test.go` and additions to `source_test.go` — the specs. The two `Describe` texts are grepped by `<verification>`; use them verbatim.**
   - `Describe("daily-instruments: bounded subprocesses and the parked arms", …)`:
     - `It("decodes the activity payload", …)` — a fake `CommandRunner` returning a JSON document with every key above; assert each `Activity` field, and that `Sessions` is mapped in the probe's order.
     - `It("runs the activity probe with the frozen argv and bound", …)` — assert exactly one run whose `Command.Args` is `[script, "--json"]` and whose `Timeout` is `120 * time.Second`. A wrong flag here fails at runtime, not in a shape test.
     - `It("fails the run when the activity probe fails", …)` — a runner returning an error; assert an error and that no `Activity` is returned. Same for a non-JSON payload, whose error names the payload prefix.
     - `It("maps the closer exits to verdicts", …)` — a fake `DailyExitRunner` returning exits 0, 1, 2, 3 with texts; assert `CloserClosed`/`CloserOpen`/`CloserUnreadable`/`CloserParked` and the text. Then exit 7 with empty stdout → `CloserUnreadable` and text `reap-closer exit 7`.
     - `It("runs the closer with the frozen argv and bound", …)` — assert `[script, sessionID]` **and that the runner saw a context whose `Deadline()` is ~30 s out** (`DefaultCloserTimeout`), not merely that the constant equals 30 s: the bound has to be applied to the call, not just declared.
     - `It("fails the run when the closer exceeds its bound", …)` — a fake runner that blocks until `<-ctx.Done()` and then returns `(nil, -1, nil)`; assert `Verdict` returns an error naming the bound. This is the path the runner's own `(-1, nil)` would otherwise swallow.
     - `It("fails the run when the closer cannot be spawned", …)` — a runner returning an error; assert `Verdict` returns it.
     - `It("parks a session whose page carries a future defer date", …)` — an anchor with `DeferDate: "2026-12-17T00:00:00Z"`, `Title: "Placeholder Goal Five"`, `today: "2026-12-10"`; assert exactly ``parked: `defer_date 2026-12-17` on Placeholder Goal Five`` and that the closer was never called.
     - `It("parks a session whose page carries status hold", …)` — an anchor with `Status: "hold"`; assert exactly ``parked: `status: hold` on <title>``. **This arm is separate from the defer arm on purpose: the fixture exercises only the closer and the defer arms, so a port that dropped the hold arm would still pass the parity test.**
     - `It("parks a session whose closer returns PARKED", …)` — a closer returning exit 3 with the line `closer: PARKED 2026-12-10T17:31:56.712Z 👤 You: pick — 1. Placeholder option one · 2. Placeholder option two · 3. Leave it as is`; assert `parked — closer: PARKED …` prefixed exactly.
     - `It("treats an open closer as closable and a closed one as not", …)` — exit 1 → `""`; exit 0 → `already closed — <text>`; exit 2 → `unreadable — <text>`.
     - `It("does not park a past defer date", …)` — `DeferDate: "2026-12-09"`, `today: "2026-12-10"`, an open closer → `""`.
   - Add to `source_test.go` (reusing `fakeRegistry`, `fakeIndex`, `newSource`) under a **new** container `Describe("snapshot-facts: the status split and the anchor's page facts", …)` — a new container, not the existing `Describe("snapshot: one kind failing degrades, never empties")`, so the focus filter below selects only these two specs:
     - `It("carries the registry status split on the snapshot", …)` — entries with `busy`, `idle`, and one empty status; assert `snap.Statuses` is `{"busy":1,"idle":1,"unknown":1}`.
     - `It("carries the anchor's title, status and defer date on the snapshot", …)` — an index row with `Title`, `Status: "hold"`, `DeferDate: "2026-12-17"`; assert `snap.Anchors[id]` carries all three beside `PageType`/`Role`/`Mode`.

7. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- feat: pkg/sessioncensus reads the day-end census' three instruments — the in-process snapshot, session-activity.py and reap-closer.py — under named bounds, and classifies a parked session from the page's hold status, a future defer date or the closer's own verdict`
   Never edit a released section.

8. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–7. Confirm no `PARKED_RE`-style pattern exists anywhere in Go, that the closer's exit code is never collapsed into an error, and that no read returns a zero-valued result on failure.
</requirements>

<constraints>
- Every instrument is bounded and never a silent zero: `session-activity.py` 120 s, `reap-closer.py` 30 s per session. A failing instrument produces a `FAIL <reason>` line and no entry, never an entry quoting zero; a classifier that exits non-zero lists that session as not-closable with the classifier's own reason rather than dropping it.
- The parked definition is `reap-closer.py`'s, plus the page facts the script already reads (`status: hold`, a future `defer_date`). No second `PARKED_RE` in Go, and no re-implementation of the closer's rule.
- `session-activity.py` and `reap-closer.py` stay subprocesses. Porting either is a non-goal of this spec: the idle-bucket computation is its own change with its own state file and criteria, and the closer's docstring forbids a second classifier.
- No new metrics, no dashboard panel, no Pushgateway series, no config knob.
- `github.com/bborbe/errors` only (`errors.Errorf`, `errors.Wrap`, `errors.Wrapf`); no `fmt.Errorf`. Thread `ctx` through every call that can fail.
- Ginkgo v2 + Gomega, in-package, qualified imports, one suite. No real subprocess in a spec: fake the runner.
- The clock is injected (`libtime.CurrentDateTimeGetter`); a bare `time.Now()` anywhere in the package is a defect.
- The repo is **public**: a spec may quote the fixture's placeholder ids and names, never a live one.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero). Run these instead, and each must exit 0:
  - `go build ./...`
  - `go test ./pkg/sessioncensus/... -count=1`
  - `golangci-lint run ./pkg/sessioncensus/`
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-instruments'` — exits 0 and names the parked-arm specs (AC5).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='snapshot-facts'` — exits 0 (the status split and the anchor facts). The filter must select the **new** container only: `focus='snapshot'` would also match the pre-existing `snapshot: one kind failing degrades, never empties` and would exit 0 before your change, proving nothing.
- `! grep -rq 'PARKED_RE' pkg/sessioncensus/` — the parked rule is not re-derived in Go.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
