---
status: completed
spec: [008-session-census-tick]
summary: Added the 60 s session census tick (bounded reads, partial marker, TeamVault-authenticated pushgateway push, frozen log line) and wired it into the daemon with fault-injection and wiring tests.
execution_id: claude-supervisor-census-exec-022-spec-008-census-tick
dark-factory-version: v0.201.3
created: "2026-12-09T18:45:10Z"
queued: "2026-12-09T22:17:27Z"
started: "2026-12-10T12:11:10Z"
completed: "2026-12-10T12:17:24Z"
---

# The census tick: 60 s cadence, named bounds, partial marking, push and log

<summary>
- The daemon runs the census every 60 seconds as its own goroutine, so a slow census delays only the next census
- Every read has a named bound, and a read that exceeds it still produces a push marked partial instead of a missing minute
- A clean run pushes the same series with the partial marker at 0
- The push goes to the same pushgateway group the Python used, authenticated with the TeamVault credential read at runtime and never logged
- A push that fails writes a failure line and no success line, so the log never claims a landing that did not happen
- A registry that cannot be read is a hard failure with no push — never a census reporting zero sessions
- The job is wired into the daemon's startup and can be disabled by setting its interval to zero
</summary>

<objective>
Compose the readers from the previous prompts into a single 60-second tick: read, classify, render, push, log — each stage bounded, each failure classified as either a marked partial (the series it could compute still land) or a hard failure (a `FAIL` line and no push). Then wire it into the daemon and prove the degradation path with fault injection.
</objective>

<context>
Read `pkg/sessioncensus/` as prompts 1–3 left it — `Source.Snapshot`, `CensusOf`, `TokenCounter.Counts`, `FleetReader.Read`, `StartupKills`, `Render`, `LogLine`, `FleetNote`, `FailLine`, `CommandRunner` — and:

- `pkg/flagged_tick.go` `Run` and `tickAndLog` — the loop shape this tick copies: an immediate first tick (a restart must not cost a minute of data), a single sequential goroutine so an overrun delays the next tick instead of stacking, and `Interval <= 0` meaning "disabled".
- `pkg/flagged_tick.go` `ReadTimeout` — the field-vs-constant pattern: the constant carries the production bound, the field is the test's injection point. Every bound below is a field for the same reason.
- `main_jobs.go` `startDaemonJobs`, `startSweepGate`, `startFlaggedTick` — where a periodic job is started and how it reports a stop.
- `main_flags.go` `mainFlags` / `registerMainFlags`, and `main.go`'s `sweepGateFlags` block — the flag-group pattern.
- `main.go` line ~474 — the single `startDaemonJobs(ctx, supervisor, f.sweepGate, families)` call site.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-context-cancellation-in-loops.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-time-injection.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-http-service-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/sessioncensus/tick.go` — the job.**
   ```go
   const (
       // DefaultInterval is the census cadence. It replaces a launchd job whose
       // StartInterval was 60, and the dashboard's staleness alert is written in
       // this unit.
       DefaultInterval = 60 * time.Second
       // DefaultVaultReadTimeout bounds one read of the sources. A reader that
       // exceeds it degrades to a marked partial push rather than a missed one.
       DefaultVaultReadTimeout = 45 * time.Second
       // DefaultPushTimeout bounds one push.
       DefaultPushTimeout = 25 * time.Second
   )

   // The narrow halves the tick composes, so a test can drive every degradation
   // path without a registry, a vault, a transcript or a pushgateway.
   type SnapshotSource interface { Snapshot(ctx context.Context) (Snapshot, error) }
   type TokenReader interface {
       Counts(ctx context.Context, sessionIDs []string) map[string]int
   }
   type FleetSource interface { Read(ctx context.Context) (*Fleet, int, error) }
   type Pusher interface { Push(ctx context.Context, body string) error }

   // Tick is the per-minute session census.
   type Tick struct {
       Source           SnapshotSource
       Tokens           TokenReader
       Fleet            FleetSource
       // Kills reads the startup-kill count; nil, or a nil result, omits the
       // series rather than publishing a zero.
       Kills            func() *int
       Pusher           Pusher
       // LogPath is the frozen log the manager round reads.
       LogPath          string
       Now              libtime.CurrentDateTimeGetter
       Interval         time.Duration
       VaultReadTimeout time.Duration
       PushTimeout      time.Duration
       Logf             func(format string, args ...any)
   }

   // Run ticks until the context ends.
   func (t *Tick) Run(ctx context.Context) error
   // Tick runs one census. It is exported so a test drives one pass.
   func (t *Tick) Tick(ctx context.Context) error
   ```
   `Run`: `Interval <= 0` logs `session census disabled (--session-census-interval=%s)` and returns nil. Otherwise run one tick immediately, then `time.NewTicker(interval)`; return `ctx.Err()` when the context ends. One goroutine, sequential: doc-comment that an overrun delays the next tick rather than overlapping it, and that this is what keeps the tick from blocking the daemon's other jobs.

2. **`Tick.Tick` — the stage order, and which failure is which.**
   a. `snapCtx, cancel := context.WithTimeout(ctx, vaultReadTimeout)`; `snap, snapErr := t.Source.Snapshot(snapCtx)`; cancel.
      - `snapErr != nil && len(snap.Sessions) == 0` → **hard failure**: `t.writeLine(FailLine(now, snapErr.Error()))`, return the error. Never push `claude_sessions_total 0`: an unreadable registry is not an empty fleet.
      - `snapErr != nil` with sessions → continue; the reason becomes a partial note.
   b. Token phase, bounded by its own `context.WithTimeout(ctx, vaultReadTimeout)`: `tokens := t.Tokens.Counts(tokenCtx, ids)` over the non-empty session ids. A deadline here is a partial note, not an error.
   c. Fleet: `fleet, untimed, fleetErr := t.Fleet.Read(ctx)` — `FleetReader` bounds itself with `DefaultFleetRowsTimeout`. A nil `Fleet` source is allowed and means `fleetErr = "no fleet reader wired"`.
   d. `census := CensusOf(snap, tokens)`; set `census.Fleet = fleet`, `census.FleetUntimed = untimed`, `census.FleetErr = fleetErr.Error()` when non-nil, `census.Kills = t.kills()` (a small unexported helper: nil when `Kills` is nil, else its result).
   e. Partial composition: `reasons` is `snap.Notes` plus one entry per bound that fired (`"index read did not finish"` from the snapshot's own note, `"token read did not finish"`). `census.Partial = len(reasons) > 0`; `census.PartialReason = strings.Join(reasons, "; ")`.
   f. `body, err := Render(ctx, census)`; an out-of-enum label is a bug, not a partial: write a `FAIL` line and return the error, pushing nothing.
   g. `err = t.Pusher.Push(pushCtx, body)` with `context.WithTimeout(ctx, pushTimeout)`. On error: write `FailLine(now, err.Error())` and return the error. **Do not write the ok line** — a push that did not land must not read as a landing, and the manager round's `tok` figure must not appear for a minute whose series never reached Prometheus.
   h. On success: write `LogLine(census, snap.Stats, FleetNote(census))`.
   `writeLine(line)` appends `line + "\n"` to `LogPath` with `os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)`, creating the parent directory with `os.MkdirAll` first. A write error is logged via `Logf` and never fails the tick: the census landed even if the log did not.

3. **`pkg/sessioncensus/push.go` — the push.**
   ```go
   const (
       // DefaultPushgatewayURL is the nuke-prod pushgateway the Python pushed to.
       DefaultPushgatewayURL = "https://pushgateway.prod.nuke.benjamin-borbe.de"
       // PushGroup is ONE fixed group. No per-process uuid: prometheus-cm.yaml
       // labeldrops uuid at remote_write, and a frozen dead group then merges with
       // the live one into a duplicate-sample sawtooth.
       PushGroup = "/metrics/job/claude-session-census/instance/burn"
   )

   // Credentials is the pushgateway's Basic-auth pair.
   type Credentials struct { Username, Password string }

   // CredentialSource reads it at runtime.
   type CredentialSource interface {
       Credentials(ctx context.Context) (Credentials, error)
   }

   // PushgatewayPusher PUTs one exposition body.
   type PushgatewayPusher struct {
       URL         string
       Credentials CredentialSource
       Client      *http.Client
       Timeout     time.Duration
   }

   func (p PushgatewayPusher) Push(ctx context.Context, body string) error
   ```
   `Push`: read the credential first (a credential failure aborts before any request); build `http.NewRequestWithContext(PUT, URL+PushGroup, strings.NewReader(body))`; headers `Content-Type: text/plain; version=0.0.4` and `Authorization: Basic base64(user:pass)`; a client whose `Timeout` is the push bound (default `DefaultPushTimeout`). Accept `200` and `202`; any other status is `errors.Errorf(ctx, "pushgateway HTTP %d", code)`; a transport error is `errors.Errorf(ctx, "pushgateway unreachable (%s): %v", p.URL, err)`. Neither the URL's credential nor the Basic value may appear in an error or a log line.

4. **`pkg/sessioncensus/credentials.go` — the TeamVault read.**
   ```go
   const (
       // TeamVaultKey is the TeamVault entry the pushgateway credential lives in.
       TeamVaultKey = "zL8nyw"
   )

   // TeamVaultCredentials reads the pushgateway credential from TeamVault at
   // runtime. It is never a literal, never in a config file and never logged.
   type TeamVaultCredentials struct {
       Runner  CommandRunner
       // Binary is the CLI, default "teamvault-cli".
       Binary  string
       Timeout time.Duration
   }

   func (c TeamVaultCredentials) Credentials(ctx context.Context) (Credentials, error)
   ```
   Runs `<binary> username --teamvault-key zL8nyw` and `<binary> password --teamvault-key zL8nyw` (two runs, each with the 30 s bound), trims the output, and fails with an error naming the FIELD (`teamvault-cli username`) and the exit reason — never the value. An empty field is an error: a push with an empty password would fail at the gateway and read as a network problem.

5. **Wiring — `main_flags.go`, `main.go`, `main_jobs.go`.**
   - `main_flags.go`: add a `sessionCensus sessionCensusFlags` field to `mainFlags` and register it in `registerMainFlags`.
   - `main.go`: add
     ```go
     // sessionCensusFlags are the session census' flags, registered together so
     // main stays inside its length budget.
     type sessionCensusFlags struct {
         interval    *time.Duration
         pushgateway *string
     }

     func registerSessionCensusFlags() sessionCensusFlags {
         return sessionCensusFlags{
             interval:    flag.Duration("session-census-interval", sessioncensus.DefaultInterval, "how often the session census runs; 0 disables it"),
             pushgateway: flag.String("session-census-pushgateway", sessioncensus.DefaultPushgatewayURL, "pushgateway base URL, for a probe against another group"),
         }
     }
     ```
     No other flag. The log path is the frozen `~/Library/Logs/claude-session-census.log` and is a constructor default, not a flag; the vault index URL is the existing `--vault-api-url`.
   - `main_jobs.go`: add
     ```go
     // startSessionCensus runs the per-minute session census.
     //
     // It is one goroutine whose every read is bounded, so a slow vault or a slow
     // classifier delays the next census and nothing else. An interval of 0
     // disables it.
     func startSessionCensus(ctx context.Context, flags sessionCensusFlags, now libtime.CurrentDateTimeGetter) {
         tick := newSessionCensusTick(flags, now)
         if tick == nil {
             log.Printf("session census disabled (--session-census-interval=%s)", *flags.interval)
             return
         }
         if err := tick.Run(ctx); err != nil && ctx.Err() == nil {
             log.Printf("session census stopped: %v", err)
         }
     }

     // newSessionCensusTick builds the production tick from the flags, or nil when
     // the interval disables it. Split out so the wiring is testable.
     func newSessionCensusTick(flags sessionCensusFlags, now libtime.CurrentDateTimeGetter) *sessioncensus.Tick
     ```
     `newSessionCensusTick` builds `sessioncensus.Source{Registry: pkg.NewSessionRegistry(""), Index: pkg.HTTPVaultAPIClient{BaseURL: *flaggedTickVaultAPIURL}, Now: now}`, `sessioncensus.TokenCounter{Now: now}`, `sessioncensus.FleetReader{Now: now, Runner: sessioncensus.ExecCommandRunner{}}`, `Kills: func() *int { return sessioncensus.StartupKills(expandHome("~/Library/Logs/claude-wrapper/stderr.log"), now.Now().Time()) }`, `Pusher: sessioncensus.PushgatewayPusher{URL: *flags.pushgateway, Credentials: sessioncensus.TeamVaultCredentials{Runner: sessioncensus.ExecCommandRunner{}}, Client: &http.Client{}}`, `LogPath: expandHome("~/Library/Logs/claude-session-census.log")`, `Now: now`, and the three bounds from their defaults.

     **Every interface field is set to its production implementation**: `TeamVaultCredentials.Runner` to `sessioncensus.ExecCommandRunner{}` and `PushgatewayPusher.Client` to a real `&http.Client{}`. A zero-value interface field is a defect, not a default — `TeamVaultCredentials{}.Credentials` would call a nil `Runner` and panic on the first tick, and a nil `*http.Client` only surfaces when the first push happens, which is exactly the minute the census must not lose.
   - `startDaemonJobs` gains a `census sessionCensusFlags` parameter and calls `go startSessionCensus(ctx, census, libtime.NewCurrentDateTime())`. Update the ONE call site in `main.go` (~line 474) to pass `f.sessionCensus`. There is no second entry point: `cmd/check` and `cmd/hook` are unrelated binaries and must not be touched.

6. **`pkg/sessioncensus/tick_test.go` and `pkg/sessioncensus/push_test.go` — fault injection and the push boundaries. The `Describe` text is grepped by the spec's verification; use it verbatim.**
   `Describe("partial: a bounded read degrades to a marked partial push", …)`:
   - `It("pushes the computable series with the marker set", …)` — a `SnapshotSource` whose `Snapshot` blocks on `<-ctx.Done()` and then returns a two-session `Snapshot` with a note and `ctx.Err()`; `VaultReadTimeout: 20 * time.Millisecond`; a recording `Pusher`. Assert: exactly one push; the body contains `claude_sessions_total 2`; contains `claude_session_census_partial 1`; and the log file's single line contains `fleet partial: `. This is AC4's forward direction.
   - `It("marks a fast read clean", …)` — the same fakes with a snapshot that returns immediately; assert the body contains `claude_session_census_partial 0` and the log line contains `tok 15m manager=`. This is AC4's converse.
   - `It("writes a FAIL line and pushes nothing when the registry cannot be read", …)` — `Snapshot` returns `(Snapshot{}, err)`; assert zero pushes, the log file has exactly one line, and it matches `^.+ claude-session-census: FAIL ` with no `tok` substring.
   - `It("writes no ok line when the push fails", …)` — a pusher returning an error; assert the log file's single line starts with `FAIL `, has no `tok`, and the body was attempted once.
   - `It("publishes the fleet family when the classifier answers", …)` — a fleet source returning a family; assert the body contains `claude_fleet_rows_census_ok 1` and at least one `claude_fleet_rows{` line.
   - `It("omits the fleet rows when the classifier fails", …)` — a fleet source returning an error; assert `claude_fleet_rows_census_ok 0` and no `claude_fleet_rows{` line (AC6's observable).
   - `It("does not start when the interval is zero", …)` — `Run` with `Interval: 0` returns nil immediately and never calls the source.
   Use `ginkgo.GinkgoT().TempDir()` for `LogPath` and a fixed clock.

   In `pkg/sessioncensus/push_test.go`, `Describe("push: the request shape and the credential argv", …)` — the two boundaries the wiring's production values sit on, which no fault-injection test above reaches:
   - `It("PUTs the body to the frozen group with Basic auth", …)` — an `httptest.NewServer` recording the method, path, headers and body; a `PushgatewayPusher{URL: srv.URL, Credentials: <fixed CredentialSource>, Client: srv.Client()}`; assert the method is `PUT`, the path is `/metrics/job/claude-session-census/instance/burn`, `Content-Type` is exactly `text/plain; version=0.0.4`, `Authorization` is the Basic encoding of the credential, and the body is the string passed in. A `200` response and a `202` response each return nil; any other status returns an error naming the code.
   - `It("reads the credential with the frozen argv", …)` — a fake `CommandRunner` recording every `Command`; assert exactly two runs, whose `Args` are `["username", "--teamvault-key", "zL8nyw"]` then `["password", "--teamvault-key", "zL8nyw"]`, and that the returned `Credentials` carry the trimmed stdout. This pins `TeamVaultKey` and the field names the CLI is called with: a rename here fails at the gateway, not in a test.

7. **`main_session_census_test.go` — the wiring is not a no-op.**
   `Describe("wiring: the census tick is started and does work", …)`: build a `sessioncensus.Tick` through `newSessionCensusTick` with an interval of 25 ms and `LogPath` in a temp dir, replacing the pusher and source through a small seam — add an unexported `newSessionCensusTickWith(flags sessionCensusFlags, now libtime.CurrentDateTimeGetter, deps sessionCensusDeps) *sessioncensus.Tick` where `sessionCensusDeps` carries optional overrides (`Source`, `Tokens`, `Fleet`, `Kills`, `Pusher`), defaulting to the production values. Run it for 150 ms against fakes and assert at least one push and at least one log line. `newSessionCensusTick` is then a thin wrapper over `newSessionCensusTickWith` with zero deps. A wired no-op fails this test; a grep for `go startSessionCensus` does not, which is why the test exists.

8. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- feat: the claude-wrapper daemon runs the session census every 60 s with named read bounds, a partial-run marker, a TeamVault-authenticated pushgateway push and the frozen census log line`
   Never edit a released section.

9. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–8; confirm no `time.Now()` in `pkg/sessioncensus` outside a doc comment, that `newSessionCensusTick` is the only constructor used by `startDaemonJobs`, and that no credential value can reach a log line or an error string.
</requirements>

<constraints>
- Bounds are named, not "reasonable": `VAULT_READ_TIMEOUT = 45`, `FLEET_ROWS_TIMEOUT = 45`, push `timeout = 25`, `TOKEN_WINDOW_MIN = 15`.
- The tick must not block the daemon's other jobs: one goroutine, every read bounded, and an overrun delays the next tick rather than stacking.
- A reader that exceeds its bound still produces a push, marked partial, with every series it could compute present. A fast read produces the same push with the marker at 0.
- A failed liveness read is never reported as an empty fleet: the registry failure is a hard failure with no push, and the log line carries the reason in its `fleet` slot.
- The Pushgateway credential is read from TeamVault at runtime, never a literal, never logged, never in an error string.
- The eleven series and their label keys are frozen. The only addition is `claude_session_census_partial` (0/1).
- The log path and format are frozen; `commands/steps/round-readings.md` reads `tok 15m manager=` and a missing line fails that round.
- The job runs as the operator's uid and reads `~/.claude/sessions`, `~/.claude/projects`, the local vault-api and the wrapper's log. It writes exactly two things: the log line and the push.
- `github.com/bborbe/errors` only; no `fmt.Errorf`. `ctx` threaded through every call that can fail.
- Ginkgo v2 + Gomega, in-package, qualified imports, one suite. `httptest` and a fake `CommandRunner` stand in for the network and the subprocess — no real pushgateway, no real `teamvault-cli`, no real clock. Every fake `Snapshot` sets `Now` from the fixed clock, so the log stamp is a real instant rather than year 1.
- The clock is injected (`libtime.CurrentDateTimeGetter`); `time.Now()` is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite is host-dependent and exceeds the timeout). Run `go build ./... && go test ./pkg/sessioncensus/... -count=1` and `golangci-lint run ./pkg/sessioncensus/` instead — both must exit 0. The authoritative `make precommit` runs on the host after all five prompts.
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='partial'` — exits 0 (AC4).
- `go test . -count=1 -v -args -ginkgo.focus='wiring'` — exits 0 and prints at least one `push=` and one `line=` evidence line.
- `go build ./...` — exits 0 (the `startDaemonJobs` signature change has exactly one call site, updated).
- `grep -n 'go startSessionCensus' main_jobs.go` — prints one match.
- `! grep -q 'TeamVaultCredentials{}' main_jobs.go` — the credential reader is constructed WITH its runner; the bare zero value (a nil `Runner`, which panics on the first tick) must not appear in the wiring.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
