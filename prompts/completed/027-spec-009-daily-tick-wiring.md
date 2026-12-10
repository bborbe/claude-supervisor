---
status: completed
spec: [009-session-census-daily-tick]
summary: Added the wall-clock day-end DailyTick (catch-up, per-date idempotence, one-shot), wired it into the daemon, and covered it with schedule and wiring specs.
execution_id: claude-supervisor-census-daily-exec-027-spec-009-daily-tick-wiring
dark-factory-version: v0.201.3
created: "2026-12-10T20:40:00Z"
queued: "2026-12-10T19:38:38Z"
started: "2026-12-10T21:09:43Z"
completed: "2026-12-10T21:33:35Z"
---

# The daily tick: wall-clock schedule, start-time catch-up, one-shot flag and daemon wiring

<summary>
- The daemon writes the day-end entry at a configured local wall-clock time instead of an interval
- A daemon that starts after that time on a date with no entry runs once immediately, so a reboot does not cost the day
- A daemon that starts before the time does not fire early, and a date that already carries an entry is skipped
- A hand-run flag renders and writes one entry for the current date and exits, obeying the same per-date skip
- A failing instrument logs a failure line and leaves the page untouched; the next day's tick is unaffected
- One sequential goroutine, so an overrun delays the next run instead of stacking a second one
- The tick is wired into the daemon's startup beside the other periodic jobs, and nothing else changes
</summary>

<objective>
Turn the writer and the instruments into a scheduled job: compute the next local wall-clock fire, catch up once when the daemon starts past it with no entry for the date, keep exactly one entry per local date, and expose a one-shot flag for recovering a missed day by hand. Then wire it into the daemon so the launchd job has a successor before it is retired.
</objective>

<context>
Read:

- `pkg/sessioncensus/dailytick.go` does not exist yet. Model its loop on `pkg/sessioncensus/tick.go`'s `Run`: one sequential goroutine, an `Interval`-style field that disables nothing here, a `now()` helper reading the injected clock, and a `logf` helper falling back to `log.Printf`.
- `pkg/sessioncensus/dailywriter.go` (prompt 2) — `DailyWriter.HasEntry` / `Insert` / `DailyVerdict` / `DailyWritten` / `DailySkipped`. The tick never writes the page itself.
- `pkg/sessioncensus/dailyinstruments.go` (prompt 3) — `ActivityReader.Read`, `CloserReader.Verdict`, `ParkedReason`, `CloserOpen`.
- `pkg/sessioncensus/daily.go` (prompt 1) — `DailyInput`, `RenderDaily`, `DailyCarrier`, `IdleSession`, `Activity`, `ActivitySession`.
- `pkg/sessioncensus/source.go` (prompt 3) — `Snapshot` now carries `Statuses` and `Anchors`.
- `pkg/sessioncensus/logline.go` — `logStampLayout` (`2006-01-02T15:04:05-0700`), which the run's log line reuses.
- `main_jobs.go` — `startDaemonJobs`, `startSessionCensus`, `newSessionCensusTick`, `newSessionCensusTickWith`, `sessionCensusDeps`, `applySessionCensusDeps`. Copy that split exactly: a constructor, a `With` variant taking optional overrides, an `applySessionCensusDailyDeps` merge that assigns each override **only when non-nil** (so a zero-value override cannot blank a production collaborator and a test cannot leak the production subprocess runner), and a thin `start*` wrapper. "Every field defaults to the production value" means the merge assigns it in the constructor, never that a struct is built with unset fields.
- `main.go` — `sessionCensusFlags` / `registerSessionCensusFlags` (the flag-group pattern), the `mainFlags` field list in `main_flags.go`, the `maybeRunSweepBuckets(ctx)` one-shot call site before the supervisor is built, and the single `startDaemonJobs(...)` call.
- `main_crashed_managers.go` — the one-shot pattern: a package-level flag registered at init, a `maybeRun…` that returns when its flag is unset and `os.Exit`s when it is.
- `main_session_census_test.go` — the wiring-test shape: a fake source, a temp page, a goroutine, a bounded sleep, `cancel()`, assertions on bytes on disk.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-context-cancellation-in-loops.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-time-injection.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/sessioncensus/dailytick.go` — the value types.**
   ```go
   const (
       // DefaultDailyAt is the local wall-clock time the day-end entry is
       // written. It replaces the launchd job's StartCalendarInterval 23:55,
       // and it is a time of day, never an interval: one entry per day is the
       // contract, and an interval would make a missing entry indistinguishable
       // from a failing one.
       DefaultDailyAt = "23:55"
   )

   // The narrow halves the tick composes, so a spec can drive every path
   // without a registry, a vault, a subprocess or a page.
   type DailySnapshotSource interface { Snapshot(ctx context.Context) (Snapshot, error) }
   type DailyActivitySource interface { Read(ctx context.Context) (Activity, error) }
   type DailyCloserSource interface {
       Verdict(ctx context.Context, sessionID string) (int, string, error)
   }
   type DailyEntryWriter interface {
       HasEntry(ctx context.Context, day string) (bool, error)
       Insert(ctx context.Context, day string, entry string) (DailyVerdict, error)
   }

   // DailyTick writes one day-end entry per local date at a wall-clock time.
   type DailyTick struct {
       Source   DailySnapshotSource
       Activity DailyActivitySource
       Closer   DailyCloserSource
       Writer   DailyEntryWriter
       // At is the local wall-clock time, "HH:MM". Empty uses DefaultDailyAt.
       At      string
       // Carrier names the carrier in the entry; empty uses DailyCarrier.
       Carrier string
       // PID is recorded in the entry's schedule line.
       PID int
       Now  libtime.CurrentDateTimeGetter
       // ReadTimeout bounds one snapshot read; zero uses DefaultPageTimeout.
       ReadTimeout time.Duration
       // Sleep waits for d or the context's end; nil uses a timer. A spec
       // injects a fake that advances the clock and returns at once, and a fake
       // that returns an error to end Run deterministically.
       Sleep func(ctx context.Context, d time.Duration) error
       Logf  func(format string, args ...any)
   }

   // Run ticks until the context ends.
   func (t *DailyTick) Run(ctx context.Context) error
   // Once renders and writes one entry for the current local date. It is the
   // hand-run form: same instruments, same writer, same per-date skip.
   func (t *DailyTick) Once(ctx context.Context) (DailyVerdict, error)
   ```

2. **`Run` — the loop.**
   a. Parse `At` with `time.Parse("15:04", t.at())`; on failure return `errors.Errorf(ctx, "invalid --session-census-daily-at %q (want HH:MM)", at)` without running anything.
   b. Loop: `now := t.now()`; `fire, target := t.plan(ctx, now, at)`.
      - If `fire`: call `t.runOnce(ctx, now)`; a returned error is logged (`t.logf`) and never ends the loop — a failed day must not stop the job, and the next day retries. Then set `target = atOn(now.AddDate(0, 0, 1), at)`.
      - Then `if err := t.sleep(ctx, target.Sub(t.now())); err != nil { return err }`. The fake's error ends `Run`; `ctx` ending returns `ctx.Err()`.
   c. Doc-comment the two properties that make this safe beside the other jobs: one sequential goroutine, so an overrun delays the next run rather than stacking a second one; and every read inside a run is bounded, so the daily tick can never block the daemon's other jobs.
   d. `type hourMinute struct{ hour, minute int }` — declared in this file; no sibling prompt supplies it. The flag is parsed once in the `start*` wrapper with `time.Parse("15:04", *flags.at)`, whose result is converted to an `hourMinute` and passed to `plan`; a parse error fails startup with a named message rather than defaulting to 23:55.
   e. `atOn(day time.Time, at hourMinute) time.Time` builds `time.Date(day.Year(), day.Month(), day.Day(), at.hour, at.minute, 0, 0, day.Location())`. Doc-comment the DST note: 23:55 occurs exactly once in both directions at this latitude, so the gap to the next run is 23 h or 25 h and the date key still yields one entry per date.

3. **`plan` — what to do at `now`.**
   ```go
   // plan reports whether to run now and, when not, the instant to wait for.
   func (t *DailyTick) plan(ctx context.Context, now time.Time, at hourMinute) (bool, time.Time)
   ```
   - `todayAt := atOn(now, at)`. If `now.Before(todayAt)` → `(false, todayAt)`. A daemon that starts before the time never fires early.
   - Otherwise read `has, err := t.Writer.HasEntry(ctx, now.Format("2006-01-02"))`.
     - `err != nil` → log `FAIL <reason>` through `t.logf` and return `(false, atOn(now.AddDate(0, 0, 1), at))`. An unreadable page is reported once and retried the next day; a tight retry loop against a page that cannot be read is not a recovery.
     - `has` → `(false, atOn(now.AddDate(0, 0, 1), at))`. This is the start-time skip: a daemon that restarts at 23:57 after the tick already wrote does nothing.
     - else → `(true, now)`. This is the catch-up launchd gave for free by running a missed `StartCalendarInterval` job.

4. **`runOnce` — one entry.**
   a. `day := now.Format("2006-01-02")`; `readCtx` bounded by `t.readTimeout()` (default `DefaultPageTimeout`); `snap, err := t.Source.Snapshot(readCtx)`; cancel. An error → `FAIL <reason>`, no entry.
   b. `act, err := t.Activity.Read(ctx)` — the reader bounds itself at `DefaultActivityTimeout`. An error → `FAIL <reason>`, no entry.
   c. Build the rows: iterate `act.Sessions` **in the probe's order**, skip `TestSession`, skip `Bucket != "idle"`, and for each call `ParkedReason(ctx, snap.Anchors[sessionID], t.Closer, sessionID, day)`. An error (the closer could not be spawned or hit its bound) → `FAIL <reason>`, no entry. Append `IdleSession{SessionID, Name, Parked}`.
   d. `entry, err := RenderDaily(ctx, DailyInput{Stamp: now.Format("2006-01-02 15:04"), Carrier: t.carrier(), At: t.at(), PID: t.PID, Total: len(snap.Sessions), Statuses: snap.Statuses, Activity: act, Idle: rows})`.
   e. `verdict, err := t.Writer.Insert(ctx, day, entry)`. An error → `FAIL <reason>`; the page is untouched by contract.
   f. Log exactly one line per run through `t.logf`, stamped with `logStampLayout` and the prefix `claude-session-census-daily: `:
      - written: `ok total=<n> idle=<idle_total> idle_excluding_test=<n> closable=<closable> entry=<day> (inserted)`;
      - skipped: `skip entry for <day> already present`;
      - failed: `FAIL <reason>`.
      The failure line is the only signal a retired launchd job leaves behind, so it must name the reason verbatim (`FAIL read <path>`, `FAIL no # Results heading`, `FAIL session-activity`, `FAIL goal page kept changing`).
   g. `Once` is `t.runOnce(ctx, t.now())` with no schedule arithmetic and no retry.

5. **Wiring — `main_flags.go`, `main.go`, `main_jobs.go`, `main_session_census_daily.go`.**
   - `main.go`: add
     ```go
     // sessionCensusDailyFlags are the day-end census' flags, registered
     // together so main stays inside its length budget.
     type sessionCensusDailyFlags struct {
         at   *string
         once *bool
         goal *string
     }

     func registerSessionCensusDailyFlags() sessionCensusDailyFlags {
         return sessionCensusDailyFlags{
             at:   flag.String("session-census-daily-at", sessioncensus.DefaultDailyAt, "local wall-clock time the day-end entry is written, HH:MM"),
             once: flag.Bool("session-census-daily-once", false, "render and write one day-end entry for the current local date and exit"),
             goal: flag.String("session-census-daily-goal", expandHome("~/Documents/Obsidian/private-personal/24 Goals/No Session Sits Idle Unnoticed and a Lapsed Manager Is Detected.md"), "the goal page the day-end entry is inserted into"),
         }
     }
     ```
     No other flag: the carrier is `sessioncensus.DailyCarrier`, the bounds are package defaults, and the stage directory is a constructor default.
   - `main_flags.go`: add `sessionCensusDaily sessionCensusDailyFlags` to `mainFlags` and register it in `registerMainFlags`.
   - `main_jobs.go`:
     ```go
     // startSessionCensusDaily runs the day-end census at its wall-clock time.
     func startSessionCensusDaily(
         ctx context.Context, flags sessionCensusDailyFlags, now libtime.CurrentDateTimeGetter,
     ) {
         tick := newSessionCensusDailyTick(flags, now)
         if err := tick.Run(ctx); err != nil && ctx.Err() == nil {
             log.Printf("session census daily stopped: %v", err)
         }
     }

     // sessionCensusDailyDeps carries the optional overrides the wiring test
     // injects. Every field defaults to the production value.
     type sessionCensusDailyDeps struct {
         Source   sessioncensus.DailySnapshotSource
         Activity sessioncensus.DailyActivitySource
         Closer   sessioncensus.DailyCloserSource
         Writer   sessioncensus.DailyEntryWriter
     }

     // newSessionCensusDailyTick builds the production tick.
     func newSessionCensusDailyTick(
         flags sessionCensusDailyFlags, now libtime.CurrentDateTimeGetter,
     ) *sessioncensus.DailyTick

     // newSessionCensusDailyTickWith builds it with optional overrides.
     func newSessionCensusDailyTickWith(
         flags sessionCensusDailyFlags, now libtime.CurrentDateTimeGetter, deps sessionCensusDailyDeps,
     ) *sessioncensus.DailyTick
     ```
     Production values, each set explicitly (a zero-value interface field is a defect, not a default):
     - `Source: sessioncensus.Source{Registry: pkg.NewSessionRegistry(""), Index: pkg.HTTPVaultAPIClient{BaseURL: *flaggedTickVaultAPIURL}, Now: now}`
     - `Activity: sessioncensus.ActivityReader{Script: expandHome("~/.local/bin/session-activity.py"), Runner: sessioncensus.ExecCommandRunner{}}`
     - `Closer: sessioncensus.CloserReader{Runner: sessioncensus.DailyExecRunner{}}`
     - `Writer: sessioncensus.DailyWriter{Path: expandHome(*flags.goal), TempDir: expandHome("~/.claude/state/idle-census"), Now: now}`
     - `At: *flags.at`, `Carrier: sessioncensus.DailyCarrier`, `PID: os.Getpid()`, `Now: now`
     - `startDaemonJobs` gains a `censusDaily sessionCensusDailyFlags` parameter and calls `go startSessionCensusDaily(ctx, censusDaily, libtime.NewCurrentDateTime())`. Update the ONE call site in `main.go` to pass `f.sessionCensusDaily`. There is no second entry point: `cmd/check` and `cmd/hook` are unrelated binaries and must not be touched.
   - `main_session_census_daily.go` (new): the one-shot, following `main_crashed_managers.go`'s shape.
     ```go
     // maybeRunSessionCensusDailyOnce renders and writes one entry and exits when
     // the one-shot flag is set. It runs before the supervisor is built, so it
     // never binds the listener and can be invoked beside the live daemon.
     func maybeRunSessionCensusDailyOnce(ctx context.Context, flags sessionCensusDailyFlags) {
         if !*flags.once {
             return
         }
         os.Exit(runSessionCensusDailyOnce(ctx, newSessionCensusDailyTick(flags, libtime.NewCurrentDateTime()), os.Stdout))
     }

     // runSessionCensusDailyOnce is the testable half: it prints the verdict and
     // returns the process exit code.
     func runSessionCensusDailyOnce(
         ctx context.Context, tick *sessioncensus.DailyTick, out io.Writer,
     ) int
     ```
     `runSessionCensusDailyOnce`: `verdict, err := tick.Once(ctx)`; on error print `session-census-daily: FAIL <err>` to `out` and return 1; otherwise print `session-census-daily: <verdict>` and return 0. A skip is exit 0 — a hand run on a date that already carries an entry is not a failure.
   - `main.go`: call `maybeRunSessionCensusDailyOnce(ctx, f.sessionCensusDaily)` beside the other one-shots, after `maybeRunSweepBuckets(ctx)` and before the supervisor is built.

6. **Specs. The two `Describe` texts are grepped by `<verification>`; use them verbatim.**
   - `pkg/sessioncensus/dailytick_test.go`, `Describe("daily-schedule: the wall clock, the catch-up and the one-shot", …)`. Use a fake clock built exactly as the package's other specs do — `libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime { return libtime.DateTime(clock.now) })` — plus a `Sleep` fake that records the duration, advances `clock.now` by it, and returns a sentinel error once the spec has seen the sleeps it wants. A recording `DailyEntryWriter` fake counts `Insert` calls and returns `DailyWritten`, or `DailySkipped` / a fixed error when the spec needs it.
     - `It("waits until the configured time and fires once", …)` — clock 12:00, no entry. Assert the first sleep is 11h55m, that `Insert` is called exactly once, and that the next sleep is 24h.
     - `It("does not fire early when the daemon starts before the time", …)` — clock 23:54; assert no `Insert` before the first sleep and that the sleep is 1m.
     - `It("catches up when the daemon starts after the time with no entry", …)` — clock 23:56, no entry; assert one `Insert` before any sleep.
     - `It("does not catch up when the entry is already present", …)` — clock 23:56, `HasEntry` true; assert no `Insert` and that the first sleep is 23h59m.
     - `It("does not write twice for one date", …)` — clock 23:55 fires; the clock then steps back to 23:56 the same date and `HasEntry` now reports true; assert exactly one `Insert` total.
     - `It("reports a page read failure and waits for the next day", …)` — `HasEntry` returns an error; assert one logged `FAIL` line, no `Insert`, and a sleep to the next day.
     - `It("rejects an unparseable time", …)` — `At: "25:99"`; `Run` returns an error naming the flag and never calls `Insert`.
     - `It("writes one entry through Once without waiting", …)` — clock 12:00; `Once` inserts once and returns `DailyWritten`, with no sleep.
     - `It("returns the writer's skip from Once", …)` — the writer returns `DailySkipped`; assert `Once` returns it and no error.
     - `It("fails the run when an instrument fails", …)` — an activity source returning an error; assert `Once` returns an error, the page was never inserted into, and the logged line starts with `FAIL `.
   - `main_session_census_daily_test.go`, `Describe("daily-wiring: the day-end tick is started and writes once", …)`:
     - `It("writes one entry when started after the configured time", …)` — a fixed clock at 23:56 on 2026-12-10; a fake snapshot source (one session, a `Statuses` map, an empty `Anchors`), a fake activity source (one idle, non-test session), an open closer, and a real `sessioncensus.DailyWriter` pointing at a page in `ginkgo.GinkgoT().TempDir()`. Build it through `newSessionCensusDailyTickWith`, run `tick.Run(ctx)` in a goroutine, sleep 150 ms, `cancel()`, and assert exactly one `## 2026-12-10 ` day-end heading is on the page and that `Run` returned `context.Canceled`.
     - `It("writes nothing when the entry is already present", …)` — the same page pre-seeded with a `## 2026-12-10 23:55 — day-end idle census` line; assert the page's bytes are unchanged after the run.
   - `main_session_census_daily_test.go` also asserts the one-shot's three paths, each built through `newSessionCensusDailyTickWith` with **all four** fakes (snapshot, activity, closer, writer) so no production collaborator is reachable:
     - `It("exits zero and reports skip for a date that already carries an entry", …)` — a pre-seeded page; assert the code is 0 and the buffer contains `skip`.
     - `It("exits zero and reports the verdict when it writes", …)` — an empty page; assert the code is 0, the buffer names `written`, and the page carries the entry.
     - `It("exits one and names the reason when the run fails", …)` — a closer returning an error; assert the code is 1 and the buffer contains `FAIL`.
   - `main_session_census_daily_test.go` also asserts the constructor leaves no nil collaborator: `It("builds a tick with every collaborator non-nil", …)` — call `newSessionCensusDailyTick(flags, now)` and assert the four fields are non-nil. A nil here panics on the first tick, which no other spec would catch.

7. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- feat: the claude-wrapper daemon writes the day-end idle-census entry at a local wall-clock time, catches up once when it starts past that time, keeps one entry per date, and exposes --session-census-daily-once for a hand run`
   Never edit a released section.

8. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–7. Confirm `go startSessionCensusDaily` appears exactly once, that `startDaemonJobs` has one call site and it passes `f.sessionCensusDaily`, that no bare `time.Now()` appears in `dailytick.go`, and that a skip is exit 0 in the one-shot.
</requirements>

<constraints>
- The schedule is a local wall-clock time, not an interval, and a missed day is not silently skipped: the tick waits until the next local `--session-census-daily-at` (default `23:55`) and fires once; a daemon that starts after that time on a date with no entry runs once immediately; a daemon that starts before it does not fire early; no path writes a second entry for the same date.
- `--session-census-daily-once` is the hand-run form: it renders and writes the entry for the current local date and exits, obeying the same date-keyed idempotence. It is the only caller of the writer besides the scheduled tick, and it shares the same skip path.
- A failing instrument writes `FAIL <reason>` and no entry; the next day's tick is unaffected.
- The tick must not block the daemon's other jobs, and an overrunning run must not stack a second one: one goroutine, sequential, every read bounded.
- A daemon down across midnight does not backfill a past date; a date with no entry is recovered by hand with the one-shot flag.
- Bounds are named, not "reasonable": `session-activity.py` 120 s, `reap-closer.py` 30 s per session, goal-page read 45 s, write attempts 3.
- No new metrics, no dashboard panel, no Pushgateway series, and no extra knob: the only flags this change adds are the three above.
- Go conventions: `github.com/bborbe/errors` wrapping, no `fmt.Errorf`, injected clock (no bare `time.Now()`), Ginkgo/Gomega.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero). Run these instead, and each must exit 0:
  - `go build ./...`
  - `go test ./pkg/sessioncensus/... -count=1`
  - `golangci-lint run ./pkg/sessioncensus/`
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-schedule'` — exits 0 and names the schedule, catch-up and one-shot specs (AC4).
- `go test . -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-wiring'` — exits 0 (the tick is started and writes once).
- `grep -n 'go startSessionCensusDaily' main_jobs.go` — prints exactly one match.
- `! grep -q 'time.Now()' pkg/sessioncensus/dailytick.go` — the clock is injected.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
