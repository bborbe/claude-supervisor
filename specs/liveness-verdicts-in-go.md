---
status: draft
---

## Summary

- The daemon still shells out to three plugin Python scripts on its own ticks: `manager-liveness.py` (every 60 s), `fleet-keeper.py` (every 5 min) and `manager-wake.py` (on a changed verdict).
- Every one of those execs is a place where a change in another repository can silently make this daemon decide wrongly — on 2026-11-17 a Python liveness predicate change stopped every session resume for about two hours.
- The verdicts themselves are already stable and well-specified; only their implementation is in the wrong process.
- This change re-implements them in Go inside the daemon, proves parity against the Python on a committed fixture set, and then removes the execs.
- The scripts stay on disk: their model-facing verbs (`--arm`, `--sleep`, `--clear-standdown`, `--state`) are invoked by command and agent steps, and deleting them is a separate, blocked follow-up.

## Problem

The daemon runs three periodic jobs that do not decide anything themselves. `pkg/manager_liveness.go` and `pkg/fleet_keeper.go` each hold a check function whose whole body execs a Python script and returns its stdout and exit code; `pkg/lapse_exec.go` binds them, and `pkg/sweepgate/runner.go`'s `Wake` execs a command string that is normally `python3 …/manager-wake.py`.

Both files say why, in as many words: re-deriving a 1000-line liveness rule in Go would put two implementations of "is this loop dead" in the fleet, and they would disagree. That reasoning was correct while there was only one implementation. It stops being correct the moment the second one is proven identical on a committed fixture set — which is what this change builds.

The cost of leaving it as it is, measured:

- **A cross-repo coupling with no version handshake.** The daemon's tick keeps running while the predicate it calls changes underneath it. On 2026-11-17 plugin v0.336.0 changed `session-liveness.py` and every resume stopped until v0.336.1 — roughly two hours of a fleet that believed it was healthy, because the tick was fine and the answer was wrong.
- **A process per minute per tick.** One Python start per 60 s plus one per 5 min, on a laptop that is already the constraint.
- **A predicate the daemon cannot test.** `pkg/fleet_keeper_test.go` asserts what the daemon does with the *output*; nothing asserts what the output should be, because the code that produces it is in another repository.

**Every call site this change must retire** (all on `origin/master`; the list is exhaustive and is what AC4 is measured against):

| Call site | Invocation |
|---|---|
| `pkg/lapse_exec.go:31,33` | the two script-path constants (`ManagerLivenessCheckScript`, `FleetKeeperCheckScript`) |
| `pkg/lapse_exec.go:43,52,94` | the three bindings: `--check`, `--delivered <slug>`, and `fleet-keeper.py` with no arguments (`NewFleetCheck` → `runScript(ctx, PythonBin, expandedDir(script))`) |
| `main_keepalive.go:620`, `main_reaper.go:76` | `keepaliveScript("manager-liveness.py")("--stood-down-past", "60")` |
| `pkg/managerfleet/stop.go:84` | `stopMarkerScript = "manager-liveness.py"` |
| `pkg/managerfleet/stop.go:332-333` | `manager-liveness.py --stop --subject=<name> --branch=<kind>` |
| `main.go:797,799,803` | the wiring that passes those constants into `NewLapseCheck` / `NewLapseDelivered` / `NewFleetCheck` |
| `pkg/sweepgate/runner.go:202` | `Wake` execs `cfg.WakeCmd`, normally `python3 …/manager-wake.py` |
| `pkg/sweepgate/config.go:108`, `main.go:237` | the `WakeCmd` field and the `--sweep-gate-wake-cmd` flag that fills it |

The wake is the one site no filename grep can prove gone: its argv arrives as a runtime string, so it needs its own negative probe (Desired Behavior 7).

## Goal

The daemon decides all three verdicts in-process. For every verb the daemon itself invokes — `manager-liveness.py --check`, `--delivered <slug>`, `--stood-down-past <minutes>`, `--stop`; `fleet-keeper.py` with no arguments; and the manager wake — a Go function produces the same stdout, stderr and exit code the Python produced, proven by replaying a committed fixture set through both.

Once the parity test is green and the execs are gone, no Go file invokes those three scripts and the `--sweep-gate-wake-cmd` flag is gone. The scripts remain in `scripts/` for their model-facing verbs.

## Non-goals

- Deleting the three scripts, or moving their model-facing verbs (`--arm`, `--sleep`, `--clear-standdown`, `--state`) to Go. Those four have no Go caller. That work is [[Delete manager-liveness.py, fleet-keeper.py and manager-wake.py Once Every Caller Is Go]], blocked on the Python files that import or call them.
- Changing any verdict, threshold or message. This change is parity, not improvement; a behaviour difference is a defect in this change, not a finding about the Python.
- `flagged-rows.py`, `fleet-snapshot.py`, and the per-session liveness verdict endpoint — separate tasks.
- `task-standdown.py` and `goal-standdown.py`. `pkg/managerfleet/stop.go` invokes them alongside `--stop`, but they are different scripts with a different concern and stay in Python.
- Re-deriving `--state`; `pkg/subject_state.go` already implements the narrow slice the wake guard needs.

## Assumptions

- **The frozen Python copy is the reference at test time.** Parity is proven against `testdata/liveness/reference/`, not against whatever the installed plugin holds. A live-script change after this spec completes is out of scope; the deletion follow-up owns it.
- **The goldens are only as stable as the recipe.** A case whose output embeds wall-clock cannot be a golden (see Constraints); the fixture set is therefore built per case class, and the class decides whether a normalisation is needed.
- **The daemon is the only writer of the tick's own ledger** while the Python stays on disk for model-facing verbs. `lapse.json` is the exception and is addressed in Failure Modes.

## Acceptance Criteria

- [ ] Every fixture recipe under `testdata/liveness/cases/` replays through both implementations with identical stdout, stderr and exit code, under that case class's declared comparison rule (Constraints). At least one positive and one negative case exist per guard in Desired Behavior, and the count is quoted in the PR body. — evidence: `go test ./pkg/liveness/... -run Parity -v` passes and its output names each case; `ls testdata/liveness/cases/*.json | wc -l` matches the count quoted.
- [ ] At least one case's expected output is **computed at test time from the recipe**, not read from a golden, so an implementation that returns the checked-in golden bytes by case name still fails. — evidence: a Go test whose expected value is built from the recipe in the test body; changing the recipe's age changes the expectation and the test still passes only if the implementation really computes.
- [ ] Each guard named in Desired Behavior is a Go test that fails **behaviourally** when the guard is changed, not merely when its line is deleted. — evidence: flipping the guard's branch or threshold (not deleting it) makes `go test ./pkg/liveness/...` fail; the mutation and its failure are quoted per guard in the PR body.
- [ ] No Go file invokes the three scripts, and the wake's exec is gone. — evidence: (a) `git grep -nE 'manager-liveness\.py|fleet-keeper\.py|manager-wake\.py' -- '*.go' | grep -vE '^[^:]+:[0-9]+:[[:space:]]*//'` returns nothing, and the same pipeline on `pkg/lapse_exec.go` before the change returns non-comment hits, proving the filter fires rather than the pattern being blind; (b) `git grep -n 'sweep-gate-wake-cmd' -- '*.go'` returns nothing. Both quoted, before and after.
- [ ] The daemon's tick log lines are unchanged in shape. — evidence: a `job=manager-liveness-notify tick lapses=… notified=…` line quoted from the daemon log before the reload and one after it, the after line timestamped later than the restart.
- [ ] The verdict contract is documented in the repository, not only in the frozen reference copy. — evidence: `docs/liveness-verdicts.md` exists and `grep -n 'retry=1' docs/liveness-verdicts.md` returns ≥1 line.
- [ ] **The daemon really uses the Go implementation.** The greps above cannot prove this alone: a script-name literal can be rebuilt by concatenation, and a wake argv can be hardcoded outside the flag. — evidence: a Go test that drives the wired `ManagerLivenessJob`, `FleetKeeperJob` and `sweepgate.Wake` with a runner double asserts **zero subprocess invocations** — the injected exec counter stays 0 while each still returns a verdict — and `git grep -n 'NewLapseCheck\|NewFleetCheck\|WakeCmd' -- '*.go'` shows no remaining exec binding. Both quoted.
- [ ] `make precommit` exits 0. — evidence: exit code and the final line of its output.

## Verification

### Container-executable

- `make precommit` — exit 0
- `go test ./pkg/liveness/... -v` — every parity and guard case passes, and the output names each case
- `grep -n 'retry=1' docs/liveness-verdicts.md` — the contract doc landed

### Operator-executable

- `testdata/liveness/generate.sh` — regenerates the goldens byte-identically from the frozen reference. This is host tooling (needs `python3`, `jq`, `sha256sum`, and it rewrites tracked files), not a container check; a golden that changes on regeneration means a case depends on the wall clock.
- `launchctl kickstart -k gui/$UID/de.bborbe.claude-wrapper`, then `curl -fsS http://localhost:18090/healthz` — the daemon reloads and answers, per [[Claude Wrapper - Restart]]
- `grep 'job=manager-liveness-notify' <daemon log> | tail -2` — the tick still writes its line after the reload

## Desired Behavior

1. **`--stood-down-past <minutes>`** prints `{age-seconds}\t{slug}` for every `.stopped` marker older than the bound, oldest first, and nothing else. A `.sleeping` marker is never a candidate — the exclusion is structural, not a filter. An unreadable marker is reported on stderr and skipped; the scan still exits 0. An unreadable state directory exits 2.
2. **`--check`** classifies every armed subject and prints one line per owed lapse in the form `{STATE} {subject} {detail} crossing={ISO8601}[ retry=1]`, exiting 10 when at least one is owed and 0 otherwise. `retry=1` is a trailing token, never a prefix: the daemon matches the state in field 1 and the subject in field 2. A pending entry older than the subject's last re-arm — read from the `.arms` record, never re-derived from mtimes — is superseded and dropped. A failed delivery is never consumed: the lapse is re-emitted every poll until `--delivered` acks it.
3. **`--delivered <slug>`** is the only thing that stops a re-emit, and it acks one slug without touching any other.
4. **`--stop`** writes the subject's `.stopped` marker with the timestamp format `--stood-down-past` parses, writes the `.reset` epoch beside it, and runs the legacy-record migration — the same three writes the reference's single `write_standdown_marker` performs, reused rather than re-derived. Its three outcomes are all parity-relevant: the happy path exits 0; a subject that still has live spawned workers is **refused** on stderr (`refused: live-workers …`) with exit 1; and an unreadable liveness join prints `warning: liveness-unknown …` on stderr, **still writes the marker**, and exits 0.
5. **`fleet-keeper.py`** prints a two-line verdict pair — the verdict word, then the sentence — and takes no action on its own judgement: no kill, no re-arm and no spawn until the operator answers that condition's card. **It holds exactly two card-gated spawn routes and a port must carry both.** `resume_absent_session` runs `claude-wrapper --restart-session <sid> --restart-absent --restart-prompt <prompt>` — it resumes a dead session and kills nothing. `restart_fresh_session` runs `claude-wrapper --restart-session <sid> --restart-prompt <prompt> --restart-reason lapse --restart-allow-busy` — **the only kill path the keeper holds**, reached from exactly one place (the operator's `restart fresh` answer to that lapse's card), and the only place `--restart-allow-busy` is legal. **The lapse threshold is `REPORT_AFTER` = 40 minutes of continuous `stale`, which is about 58 minutes of digest age** (the keepalive turns `stale` at 18 min; 18/38/51 min is the arm→digest measurement the ruling was made against, not the threshold). The exit code is not the contract: exit 1 covers `reported`, `cannot-tell` and `dead`.
6. **The manager wake** types nothing on an unchanged verdict. It resolves the manager from the union of `worker-manager/<sid>.json` and `sweep-gate/<branch>--<slug>.session`, treats a candidate as live only when its pid is running, runs the hold check first, and reports the same resolution words the reference prints (`NO-PANE reason=…`, `HEADLESS`, `session=<sid8> live=…`).
7. **The wake exec is gone, and that is provable.** The `--sweep-gate-wake-cmd` flag is removed; the sweep gate calls the Go wake directly. A filename grep cannot prove this (the argv arrived as a runtime string), so the check is the flag's absence plus a test that `Wake` performs the pane write in-process.

## Constraints

- **Comparison rule per case class, declared in the case.** A case whose output is age-only (`--stood-down-past`, `--delivered`, `--stop`) is compared byte-for-byte with no normalisation. A case whose output embeds the clock — `--check` prints `crossing={ISO8601}` from `detected_at = now` — seeds a fixed `detected_at` in the recipe's `lapse.json`/ledger state, or declares `crossing=<ISO>` the one permitted normalisation. Nothing else is normalised. A case that needs a wider tolerance is a defect in the case, not a rule to relax.
- **The goldens come from the Python, never from Go.** Each carries `# generated by <script>@<sha8>` as its **first line**, where `<sha8>` is the reference copy's sha256, so a Go-produced file cannot pass as a reference capture. That first line is provenance and is excluded from the comparison; everything after it is compared exactly.
- **The reference closure is frozen, not referenced, and holds source only.** `testdata/liveness/reference/` holds the 44 `.py` files the three scripts load by path, plus a `.gitignore` that keeps bytecode out. Copying only the three fails immediately (`FileNotFoundError: defer-date.py`), and a stale `.pyc` embeds absolute paths and can shadow the frozen source, so `generate.sh` exports `PYTHONDONTWRITEBYTECODE=1`.
- **No second writer of the shared state.** `.stopped`, `.reset`, `.sleeping` and `.arms` are read through the existing Go readers (`pkg/keepalive_stood_down_join.go`, `pkg/subject_state.go`) and written through the ported functions only. The reference's own docstring records that a second writer re-deriving a marker path is silent drift.
- **`PythonBin` stays.** It is also used by `pkg/a2a_liveness.go` and `pkg/keepalive_script.go`; only the three script-path constants go with the execs.
- **`FleetKeeperJob` gains a `Now` field.** `ManagerLivenessJob` already has one; `FleetKeeperJob` does not, and the port needs it. That constructor change is expected, not a regression.
- **Time comes from `libtime.CurrentDateTimeGetter`.** No `time.Now()` in the ported logic.
- **Errors are wrapped with `github.com/bborbe/errors`.** No `fmt.Errorf`, no bare `return err`.
- **The daemon's log lines keep their current shape.** `JobLine(<job>, "tick", …)` is what the operator greps.

## Failure Modes

| Trigger | Expected behavior | Recovery |
|---|---|---|
| The Go predicate disagrees with the Python on a case | The parity test fails and names the case | Fix the Go side; the Python is the reference and is never adjusted to match |
| A golden changes on regeneration | Treated as a defect: the case depends on the wall clock | Rewrite the case to use an age or a seeded `detected_at`, not a live timestamp |
| The daemon reload lands with a wrong verdict | `--check` over- or under-reports lapses; the tick line still appears, so the log looks healthy | Roll back to the previous release, then re-run the parity set |
| `lapse.json` is written by both the Go keeper and the Python keeper while both exist | Two writers race on `fresh_consumed` and the dedup key; a card can be re-posted or dropped | The Go keeper owns `lapse.json` from the moment its tick is enabled; the Python keeper's tick is disabled in the same release, so there is never a window with both live |
| A subject's marker is unreadable | Reported on stderr, skipped, scan exits 0 | Read the stderr line; the marker is repaired by the next `--stop` |
| The frozen reference drifts from the live script | Parity is proven against a stale copy | `generate.sh` stamps the reference sha; any later drift belongs to the deletion follow-up |

## Security / Abuse Cases

The port reads and writes only files under `~/.claude/state/sweep-gate` and the vault pages the liveness classifier already reads. No new input surface, no network call added, no credential touched. The wake's pane write reuses the existing `pkg/tab.go` path and its guard, so the composer-glyph and queued-prompt checks are not re-derived.

## Suggested Decomposition

| # | Prompt focus | Covers DBs | Covers ACs | Depends on |
|---|---|---|---|---|
| 1 | Parity harness in Go over the existing recipes, the computed-expectation case, and `docs/liveness-verdicts.md` | 1, 2 | 1, 2, 6 | — |
| 2 | `--stood-down-past`, `--delivered`, `--stop` in Go; retire the three call sites | 1, 3, 4 | 1, 3, 4 | prompt 1 |
| 3 | `--check` in Go: the classifier, the lapse ledger and the retry semantics | 2 | 1, 3 | prompt 2 |
| 4 | `fleet-keeper` in Go: verdict pair, report-only guards, the answer-gated resume, `lapse.json` ownership | 5 | 1, 3 | prompt 2 |
| 5 | The manager wake in Go over `pkg/tab.go` | 6 | 1, 3 | prompt 2 |
| 6 | Remove the script-path constants and the `--sweep-gate-wake-cmd` flag; add the zero-subprocess wiring test and run the final greps | 7 | 4, 5, 7 | prompts 2–5 |

Rationale: prompt 1 establishes the comparison before anything moves, so every later prompt is judged by a test that already exists. Prompts 3, 4 and 5 are independent of each other once 2 lands. Prompt 6 is the only one that can turn AC4 green, and it must run last.

## Do-Nothing Option

The daemon keeps exec-ing three scripts it cannot test, on a 60-second and a 5-minute timer, and keeps inheriting every change another repository makes to them. The 2026-11-17 outage cost about two hours of a fleet that could not resume; that class of failure stays available on every plugin release, and the cost of it is paid by whoever is watching the fleet at the time.
