---
status: completed
approved: "2026-12-09T18:36:47Z"
generating: "2026-12-09T20:15:46Z"
prompted: "2026-12-09T20:15:46Z"
verifying: "2026-12-10T14:47:45Z"
completed: "2026-12-10T14:47:53Z"
branch: dark-factory/session-census-tick
task: b729c488-6999-5a57-bd6d-88760ba6b89e
---

## Summary

- The per-minute session census (`~/.claude/scripts/claude-session-census.py`, launchd `de.bborbe.claude-session-census`, `StartInterval 60`) becomes a tick inside the long-lived daemon.
- It reads session state in-process — the session registry's `entrypoint` for `mode`, anchor-task frontmatter for `role`/`task_mode`, a derived `kind` — instead of a per-minute `rg` walk and `vault-cli` spawn.
- It pushes the same eleven Prometheus series to the nuke-prod Pushgateway and appends the same `tok 15m` line to the same log file the manager round reads.
- The Python script and its launchd job are retired once the Go tick is proven live.
- Precedent: `specs/in-progress/003-sweep-gate-port.md` — the sweep-gate port, a vault-side Python job ported behind the same observable contract.

## Problem

The 60 s census is the dashboard's only source of live-session truth, and it fails exactly when the fleet is busiest. Reproducible from `~/Library/Logs/claude-session-census.log`: 31 `FAIL` lines between 18:00 and 20:00 on 2026-11-17, every one `rg … timed out after 60 seconds` against 15 vault roots, plus `vault-cli config list` timing out at 30 s under load 318 on 18 cores. The dashboard read "Last census push 22.3 min" while showing 35 headless workers against 48 live. A per-minute Python spawn plus a full vault walk is also the wrong shape for a hot path.

## Goal

The daemon owns the census. Every 60 s it emits the same eleven series and appends the same log line the Python emits today, from in-process reads, bounded so a slow read degrades to a marked partial push rather than a missed one. The Python file and its launchd job are gone, and no consumer of either output changes.

## Non-goals

- New series. Coverage metrics are a separate change and must land on the Go implementation, not the Python one.
- Dashboard layout.
- The daily 23:55 census (`claude-session-census-daily.py`, `de.bborbe.claude-session-census-daily`) — its own spec; it writes a vault page, not a metric. It is untouched here.
- Replacing the Pushgateway, the TeamVault credential, or `scripts/flagged-rows.py`.

## Assumptions

- The daemon runs as the operator's uid and can read `~/.claude/sessions/*.json`, `~/.claude/projects/*/*.jsonl` and every configured vault root.
- The daemon already resolves the vault list in-process (`vault-cli config list` is only what the Python shells out to).
- TeamVault key `zL8nyw` resolves from the daemon's environment exactly as it does from launchd.
- `scripts/flagged-rows.py` stays the single definition of a row's branch; this change calls it, never re-derives it.
- The captured fixture remains a valid shape oracle after its ids are replaced with deterministic placeholders.

## Acceptance Criteria

- [ ] **AC1** — the renderer reproduces the captured payload value by value, and the test can fail. A synthetic registry plus anchor set produces the exact expected exposition text; a **second, different** synthetic registry produces a different payload; disabling manager-name resolution makes the parity test fail.
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='parity'` exits 0 and names the parity specs; with the mutation applied the same command exits non-zero and prints `[FAILED]`.
- [ ] **AC2** — each axis resolves to its documented closed enum: `kind ∈ {manager, worker, invalid}` (absent → `worker`, counted `axis="kind"`); `mode ∈ {interactive, headless, invalid}` (absent → `headless`, counted `axis="mode"`; an unrecognised entrypoint → `invalid`, `reason="entrypoint"`); `role ∈ {manager, agent, human, unknown}` (any other value, e.g. `operator`, folds to `unknown`); `task_mode ∈ {interactive, headless, unknown}` (`non_interactive` folds to `headless`; no anchor task → `unknown`).
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='enum'` exits 0; table-driven specs per axis assert the emitted label, including `operator → unknown` and `non_interactive → headless`, read from the renderer's output rather than a detached helper.
- [ ] **AC3** — a manager name, or a goal/topic anchor, on an `sdk-cli` session emits `kind="invalid"` and increments `claude_session_census_invalid_sessions{reason="manager_headless"}`.
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='manager-headless'` exits 0; the spec asserts the label and the counter delta on the rendered payload.
- [ ] **AC4** — a reader that exceeds its bound still produces a push, marked partial, with every series it could compute present; a fast read produces the same push with the marker at 0.
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='partial'` exits 0; the fault-injection spec blocks the reader past `VAULT_READ_TIMEOUT` (45 s, injected clock so the test does not wait 45 s) and asserts `claude_session_census_partial 1`; the converse spec asserts `claude_session_census_partial 0` on a fast read.
- [ ] **AC5** — every run appends exactly one line to `~/Library/Logs/claude-session-census.log` in the frozen format `ok total=<n> series=<n> … | tok 15m manager=<sum> worker=<sum> | fleet <note>`; a degraded run still writes that line, with the reason in the `fleet` note; only a hard failure writes `FAIL <reason>` and no `tok` line.
  - evidence: a test asserting the rendered line against the fixture; after a live run `grep -c 'tok 15m manager=' ~/Library/Logs/claude-session-census.log` returns ≥ 1.
- [ ] **AC6** — the fleet family keeps its current source: `scripts/flagged-rows.py`, invoked as a subprocess with `FLEET_ROWS_TIMEOUT` (45 s). A stale or failing classifier yields `claude_fleet_rows_census_ok 0` and omits `claude_fleet_rows`, never a fabricated zero.
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='fleet'` exits 0; the spec runs a failing classifier and asserts `census_ok 0` with no `claude_fleet_rows` lines.
- [ ] **AC7** — `docs/session-census.md` states the classification contract (per-axis enums, defaults, folds, manager-name resolution, the `census_ok` rule) and names its difference from `docs/manager-census.md`, which describes a different, read-only census.
  - evidence: `test -f docs/session-census.md` and `grep -c 'manager-census' docs/session-census.md` ≥ 1.
- [ ] **AC8** — **Post-Deploy (Rung-2):** over the 24 h after the reload, no gap between `claude_session_census_last_success_timestamp_seconds` samples exceeds 3 min, excluding a single daemon-restart window (a restart legitimately breaks the interval once).
  - `deploy_check:` `brew list --cask --versions claude-wrapper | awk '{print $2}'`
  - `deploy_target:` the released version without its leading `v` (e.g. `0.423.0`)
- [ ] **AC9** — the 60 s job is retired: `launchctl print gui/$UID/de.bborbe.claude-session-census` returns non-zero, and these four paths are absent: `~/Library/LaunchAgents/de.bborbe.claude-session-census.plist`, `~/.claude/scripts/de.bborbe.claude-session-census.plist`, `~/.local/bin/claude-session-census.py`, `~/.claude/scripts/claude-session-census.py`. The daily job, its plist and its script are untouched.
  - evidence: exit code plus `ls` returning nothing for each path.
- [ ] **AC10** — no live session identifier survives in the branch history: every `session_id="…"` occurrence across all commits is a deterministic placeholder.
  - evidence: `git log --all -p -- pkg/sessioncensus/testdata/census-payload.prom | grep -o 'session_id="[0-9a-f-]*"' | grep -vc '00000000-0000-4000-8000-'` returns 0.

AC8, AC9 and AC10 are verification/operator-only; their absence from the decomposition table below is deliberate.

## Verification

**Container-executable (runs inside the YOLO container at prompt time)**

- `make precommit` — lint, vet and the suite are clean
- `go test ./pkg/sessioncensus/... -count=1 -v` — parity, enum, invalid, fault-injection and log-line specs pass
- `test -f docs/session-census.md` — the contract doc exists

**Operator-executable (runs on the host after PR merge)**

- `launchctl kickstart -k gui/$UID/de.bborbe.claude-wrapper` — the reload, per [[Claude Wrapper - Restart]], with the rollback stated first
- `grep -c 'tok 15m manager=' ~/Library/Logs/claude-session-census.log` — the log line still lands
- `launchctl bootout gui/$UID/de.bborbe.claude-session-census`, then remove the two plists and the two script copies — the retirement
- the AC8 Prometheus query, read 24 h after the reload; verification cannot complete inside a single run

## Desired Behavior

1. Every 60 s the daemon renders the eleven series from in-process state and PUTs them to `pushgateway.prod.nuke.benjamin-borbe.de` under `job/claude-session-census/instance/burn`, authenticated with the existing TeamVault key and a 25 s push timeout.
2. `mode` comes from the session registry's `entrypoint`; `role` and `task_mode` come from the anchor task's frontmatter; `kind` is derived from the registry name and the anchor page type — the matrix in AC2.
3. A reader that exceeds its bound yields a partial push: the computable series are still pushed, and `claude_session_census_partial` reads `1` (`0` on a clean run).
4. The tick appends one line per run to `~/Library/Logs/claude-session-census.log`, the path `commands/steps/round-readings.md:33` reads.
5. The fleet family is produced by invoking `scripts/flagged-rows.py` with a 45 s timeout; a failed or stale classifier yields `census_ok 0`, never a zero row set.
6. A failed liveness read is never reported as an empty fleet: the log line carries the reason in its `fleet` slot.
7. The launchd job and both script copies are removed only after the Go tick has been observed pushing successfully in parallel.

## Constraints

- The eleven series and their label keys are frozen: `claude_sessions{kind,mode,role,task_mode}`, `claude_sessions_total`, `claude_session_census_last_success_timestamp_seconds`, `claude_session_census_defaulted_sessions{axis}`, `claude_session_census_invalid_sessions{reason}`, `claude_session_census_manager_named_sessions`, `claude_session_output_tokens{session_id,role,census_role,kind}`, `claude_fleet_rows{kind,role,state}`, `claude_fleet_absent_age_seconds{role,quantile}`, `claude_fleet_rows_census_ok`, `claude_fleet_startup_kills`. The one addition is `claude_session_census_partial` (0/1), the marker SC2 requires.
- `reason` has exactly two values: `entrypoint`, `manager_headless`. No per-axis `invalid` exists for `role` or `task_mode` — they fold to `unknown`.
- The log path and format are frozen; `commands/steps/round-readings.md:33` reads `tok 15m manager=` and a missing line fails that round.
- Bounds are named, not "reasonable": `VAULT_READ_TIMEOUT = 45`, `FLEET_ROWS_TIMEOUT = 45`, push `timeout = 25`, `TOKEN_WINDOW_MIN = 15`.
- Go conventions: `github.com/bborbe/errors` wrapping, no `fmt.Errorf`, injected clock (no bare `time.Now()`), Ginkgo/Gomega.
- The tick must not block the daemon's other jobs.

## Alternatives

- **Standalone Go binary keeping launchd** — answers the interpreter-spawn cost but not the load problem: a separate process still competes for CPU and still has to shell out to `vault-cli`. Rejected: the daemon already holds the vault list and an injected clock, and a second supervisor is a second thing to keep alive.
- **Re-deriving the fleet family in Go** — forbidden by `flagged-rows.py`'s own docstring ("never a second derivation here: a second classifier drifts"). Rejected in favour of the subprocess call.

## Failure Modes

| Trigger | Expected behavior | Recovery |
|---|---|---|
| Pushgateway unreachable | the tick logs the failure and continues; the next tick retries | read `push_time_seconds` and the daemon log |
| Host under load (318 on 18 cores) | readers hit their bound; a partial push lands within the interval | the partial marker is visible; the next tick is a full read |
| Vault root unreadable | that root is skipped and the push is marked partial | the reason appears in the `fleet` note |
| `flagged-rows.py` stale or failing | `census_ok 0`, no `claude_fleet_rows` lines | read `claude_fleet_rows_census_ok`; the script's own version check names the cause |
| Session registry unreadable | the log line carries the error in `fleet`; never `sessions=0` | grep the log for the reason |
| Clock skew | `last_success` and the token window are computed from the injected clock, so a skew is visible as a gap | compare the metric against the host clock |
| Daemon restart mid-window | the 15-min token window restarts; the gap detector sees one gap | AC8's window accounts for the restart |
| Two ticks overlap | one push per interval; pushgroup `PUT` replaces the group so a stale series disappears | none needed |

## Security / Abuse Cases

- The Pushgateway credential is read from TeamVault at runtime, never a literal, never logged.
- The repo is **public**. The parity fixture carries no live identifiers: every `session_id` was replaced with a deterministic placeholder (`00000000-0000-4000-8000-<counter>`), which preserves uniqueness and the value-level assertions. The first commit on the unpushed branch still carries the original ids; AC10 gates that history before the branch is pushed.
- `session_id` is an ephemeral identifier, not a credential; impact of disclosure is low, and it is still not published by preference.

## Suggested Decomposition

| # | Prompt focus | Covers DBs | Covers ACs | Depends on |
|---|---|---|---|---|
| 1 | `pkg/sessioncensus`: enums, series specs, renderer, value-level parity test + mutation case | 1, 2 | AC1, AC2 | — |
| 2 | Session classification: registry `entrypoint`, anchor frontmatter, derived `kind` | 2 | AC2, AC3 | prompt 1 |
| 3 | Fleet family via `flagged-rows.py` subprocess; token window; startup kills; log line | 4, 5, 6 | AC5, AC6 | prompts 1-2 |
| 4 | Tick wiring: 60 s interval, bounds, partial marking, fault-injection test | 3, 6 | AC4 | prompts 1-3 |
| 5 | `docs/session-census.md` classification contract | — | AC7 | prompt 2 |

Rationale: prompt 1 fixes the rendering contract; 2 and 3 can run after it; 4 needs all three; 5 documents what 2 established.

## Do-Nothing Option

The Python job stays, and the dashboard keeps going stale under exactly the load it exists to measure. Each failing minute is a missing data point at the moment the fleet is busiest — the failure mode the 2026-11-17 incident recorded. The cost is not the Python's CPU; it is that the census is least trustworthy when it is most needed.
