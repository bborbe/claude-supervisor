---
status: approved
approved: "2026-12-09T17:59:57Z"
branch: dark-factory/liveness-verdicts-in-go
---

## Summary

- The daemon still shells out to three plugin Python scripts on its own ticks: `manager-liveness.py` (every 60 s), `fleet-keeper.py` (every 5 min) and `manager-wake.py` (on a changed verdict).
- Every one of those execs is a place where a change in another repository can silently make this daemon decide wrongly — on 2026-11-17 a Python liveness predicate change stopped every session resume for about two hours.
- The verdicts themselves are already stable and well-specified; only their implementation is in the wrong process.
- This change re-implements them in Go inside the daemon, proves parity against the Python on a committed fixture set, and then removes the execs — including the `--sweep-gate-wake-cmd` flag and its line in the host launcher shim, which must come out together or the daemon exits 2 on its next start.
- The scripts stay on disk: their model-facing verbs (`--arm`, `--sleep`, `--clear-standdown`, `--state`) are invoked by command and agent steps, and deleting them is a separate, blocked follow-up.

## Problem

The daemon runs three periodic jobs that do not decide anything themselves. `pkg/manager_liveness.go` and `pkg/fleet_keeper.go` each hold a check function whose whole body execs a Python script and returns its stdout and exit code; `pkg/lapse_exec.go` binds them, and `pkg/sweepgate/runner.go`'s `Wake` execs a command string that is normally `python3 …/manager-wake.py`.

Both files say why, in as many words: re-deriving a 1000-line liveness rule in Go would put two implementations of "is this loop dead" in the fleet, and they would disagree. That reasoning was correct while there was only one implementation. It stops being correct the moment the second one is proven identical on a committed fixture set — which is what this change builds.

The cost of leaving it as it is, measured:

- **A cross-repo coupling with no version handshake.** The daemon's tick keeps running while the predicate it calls changes underneath it. On 2026-11-17 plugin v0.336.0 changed `session-liveness.py` and every resume stopped until v0.336.1 — roughly two hours of a fleet that believed it was healthy, because the tick was fine and the answer was wrong.
- **A process per minute per tick.** One Python start per 60 s plus one per 5 min, on a laptop that is already the constraint.
- **A predicate the daemon cannot test.** `pkg/fleet_keeper_test.go` asserts what the daemon does with the *output*; nothing asserts what the output should be, because the code that produces it is in another repository.

**Every call site this change must retire** (all on `origin/master`; this is the set AC4 is measured against):

| Call site | Invocation |
|---|---|
| `pkg/lapse_exec.go:31,33` | the two script-path constants (`ManagerLivenessCheckScript`, `FleetKeeperCheckScript`) |
| `pkg/lapse_exec.go:43,52,96` | the three exec bindings: `--check`, `--delivered <slug>`, and `fleet-keeper.py` with no arguments (`NewFleetCheck` → `runScript(ctx, PythonBin, expandedDir(script))`) |
| `main_keepalive.go:620`, `main_reaper.go:76` | `keepaliveScript("manager-liveness.py")("--stood-down-past", "60")` |
| `pkg/managerfleet/stop.go:84` | `stopMarkerScript = "manager-liveness.py"` |
| `pkg/managerfleet/stop.go:332-333` | `manager-liveness.py --stop --subject=<name> --branch=<kind>` |
| `main.go:797,799,803` | the wiring that passes those constants into `NewLapseCheck` / `NewLapseDelivered` / `NewFleetCheck` |
| `pkg/sweepgate/runner.go:202` | `Wake` execs `cfg.WakeCmd`, normally `python3 …/manager-wake.py` |
| `pkg/sweepgate/config.go:108`, `main.go:237`, `main_jobs.go:331` | the `WakeCmd` field, the `--sweep-gate-wake-cmd` flag that fills it, and its only consumer |
| `~/.local/bin/claude-wrapper.sh:123` | **outside the repo**: the host launcher hardcodes `-sweep-gate-wake-cmd="python3 …/manager-wake.py"` |
| test fixtures naming the scripts | `pkg/managerfleet/stop_test.go:149,185,198`, `pkg/fleet_keeper_test.go:25,72`, `pkg/subject_reader_test.go:110`, `pkg/sweepgate/runner_test.go:153,172,192`, `pkg/sweepgate/armed_test.go:617` |

The last two rows are why the removal is not a pure code edit: the shim is outside the repository and a dark-factory container cannot reach it, and the test fixtures are non-comment literals that a filename grep will keep matching until they are rewritten.

## Goal

The daemon decides all three verdicts in-process. For every verb the daemon itself invokes — `manager-liveness.py --check`, `--delivered <slug>`, `--stood-down-past <minutes>`, `--stop`; `fleet-keeper.py` with no arguments; and the manager wake — a Go function produces the same stdout, stderr and exit code the Python produced, proven by replaying a committed fixture set through both.

Once the parity test is green and the execs are gone, no non-test Go file invokes those three scripts, the `--sweep-gate-wake-cmd` flag is gone, and the host shim no longer passes it. The scripts remain in `scripts/` for their model-facing verbs.

## Non-goals

- Deleting the three scripts, or moving their model-facing verbs (`--arm`, `--sleep`, `--clear-standdown`, `--state`) to Go. Those four have no Go caller. That work is [[Delete manager-liveness.py, fleet-keeper.py and manager-wake.py Once Every Caller Is Go]], blocked on the Python files that import or call them.
- Changing any verdict, threshold or message. This change is parity, not improvement; a behaviour difference is a defect in this change, not a finding about the Python.
- `flagged-rows.py`, `fleet-snapshot.py`, and the per-session liveness verdict endpoint — separate tasks.
- `task-standdown.py` and `goal-standdown.py`. `pkg/managerfleet/stop.go` invokes them alongside `--stop`, but they are different scripts with a different concern and stay in Python.
- Re-deriving `--state`; `pkg/subject_state.go` already implements the narrow slice the wake guard needs.
- **The Go implementation never executes the frozen reference.** `testdata/liveness/reference/` is test-only input; a production path that shells out to it is the exact defect this change removes.

## Assumptions

- **The frozen Python copy is the reference at test time.** Parity is proven against `testdata/liveness/reference/`, not against whatever the installed plugin holds. A live-script change after this spec completes is out of scope; the deletion follow-up owns it.
- **The goldens are only as stable as the recipe.** A case whose output embeds wall-clock cannot be a golden; the fixture set is built per case class, and the class declares its comparison rule.
- **The daemon is the only writer of the tick's own ledger** while the Python stays on disk for model-facing verbs. `lapse.json` is the exception and is addressed in Failure Modes.

## Acceptance Criteria

- [ ] Every fixture recipe under `testdata/liveness/cases/` replays through both implementations with identical stdout, stderr and exit code, under that case's declared comparison rule. Cases are named `<db><n>-<name>.json` (`db1-`…`db7-`), and a Go test enumerates them, failing when any Desired Behavior has fewer than one positive and one negative case. — evidence: `go test ./pkg/liveness/... -run Parity -v` passes and names each case; the coverage test fails when a `db<N>-` group is emptied.
- [ ] At least one case's expected output is **computed at test time from the recipe**, not read from a golden, so an implementation that returns the checked-in golden bytes by case name still fails. — evidence: a Go test whose expected value is built from the recipe in the test body; changing the recipe's age changes the expectation and the test still passes only if the implementation really computes.
- [ ] Each guard named in Desired Behavior is a Go test that fails **behaviourally** when the guard is changed, not merely when its line is deleted. — evidence: flipping the guard's branch or threshold (not deleting it) makes `go test ./pkg/liveness/...` fail; the mutation and its failure are quoted per guard in the PR body.
- [ ] No non-test Go file invokes the three scripts, and the wake's exec is gone. — evidence: (a) `git grep -nE 'manager-liveness\.py|fleet-keeper\.py|manager-wake\.py' -- '*.go' ':!*_test.go' | grep -vE '^[^:]+:[0-9]+:[[:space:]]*//'` returns nothing, and the same pipeline on `pkg/lapse_exec.go` before the change returns non-comment hits, proving the filter fires rather than the pattern being blind; (b) `git grep -n 'sweep-gate-wake-cmd' -- '*.go'` returns nothing. Both quoted, before and after.
- [ ] **The daemon really uses the Go implementation.** The greps above cannot prove this alone: a script-name literal can be rebuilt by concatenation, and a subprocess can bypass the injected runner. — evidence: (a) a test that points `PythonBin` at a nonexistent path and still gets a verdict from the wired `ManagerLivenessJob`, `FleetKeeperJob` and `sweepgate.Wake`, proving nothing was spawned; (b) `git grep -n 'NewLapseCheck\|NewFleetCheck\|WakeCmd' -- '*.go' ':!*_test.go'` shows no remaining exec binding; (c) `git grep -n '"os/exec"' -- 'pkg/liveness/*.go'` returns nothing. All three quoted.
- [ ] The tick log line format is unchanged. — evidence: a unit test asserting `JobLine(ManagerLivenessJobName, "tick", "lapses", N, "notified", v)` renders exactly the string the pre-change daemon wrote; plus one live `job=manager-liveness-notify tick lapses=… notified=…` line quoted from the daemon log after the reload, timestamped later than the restart.
- [ ] The verdict contract is documented in the repository, not only in the frozen reference copy. — evidence: `docs/liveness-verdicts.md` states the four `--check` state words and the `retry=1` trailing-token rule, the `--delivered` ack discipline, the `--stop` exit table (0 / 1 refused / 0 with a warning), and the wake's resolution words; `grep -c 'retry=1\|NO-MANAGER\|refused: live-workers' docs/liveness-verdicts.md` returns ≥3.
- [ ] `make precommit-go` and `make precommit` both exit 0. `make precommit` alone does not run the Go suite. — evidence: exit codes and the final line of each output.

## Verification

### Container-executable

- `make precommit-go` — `tidy format lint go-test`, exit 0
- `make precommit` — exit 0 (node + python checks; it does **not** run `go test`)
- `go test ./pkg/liveness/... -v` — every parity and guard case passes, and the output names each case
- `grep -c 'retry=1\|NO-MANAGER\|refused: live-workers' docs/liveness-verdicts.md` — ≥3

### Operator-executable

- **Edit `~/.local/bin/claude-wrapper.sh` and remove `-sweep-gate-wake-cmd="…"` from its `exec` line — before reloading.** The daemon calls `flag.Parse()` with `ExitOnError`, so removing the flag from `main.go` while the shim still passes it makes the next start print `flag provided but not defined: -sweep-gate-wake-cmd` and exit 2. This file is outside the repository and cannot be edited from a dark-factory container.
- `launchctl kickstart -k gui/$UID/de.bborbe.claude-wrapper`, then `curl -fsS http://localhost:18090/healthz` — the daemon reloads and answers, per [[Claude Wrapper - Restart]]
- `grep 'job=manager-liveness-notify' <daemon log> | tail -2` — the tick still writes its line after the reload
- `testdata/liveness/generate.sh` — regenerates the goldens byte-identically from the frozen reference. Host tooling only (needs `python3`, `jq`, `sha256sum`, and it rewrites tracked files); confirm `git diff --stat testdata/liveness` is empty afterwards, because a changed golden means a case depends on the wall clock.

## Desired Behavior

1. **`--stood-down-past <minutes>`** prints `{age-seconds}\t{slug}` for every `.stopped` marker older than the bound, oldest first, and nothing else. A `.sleeping` marker is never a candidate — the exclusion is structural, not a filter. An unreadable marker is reported on stderr and skipped; the scan still exits 0. An unreadable state directory exits 2.
2. **`--check`** classifies every armed subject and prints one line per owed lapse in the form `{STATE} {subject} {detail} crossing={ISO8601}[ retry=1]`, exiting 10 when at least one is owed and 0 otherwise. `retry=1` is a trailing token, never a prefix: the daemon matches the state in field 1 and the subject in field 2. A pending entry older than the subject's last re-arm — read from the `.arms` record, never re-derived from mtimes — is superseded and dropped. A failed delivery is never consumed: the lapse is re-emitted every poll until `--delivered` acks it.
3. **`--delivered <slug>`** is the only thing that stops a re-emit, and it acks one slug without touching any other.
4. **`--stop`** writes the subject's `.stopped` marker with the timestamp format `--stood-down-past` parses, writes the `.reset` epoch beside it, and runs the legacy-record migration — the same three writes the reference's single `write_standdown_marker` performs, reused rather than re-derived. Its three outcomes are all parity-relevant: the happy path exits 0; a subject that still has live spawned workers is **refused** on stderr (`refused: live-workers …`) with exit 1; and an unreadable liveness join prints `warning: liveness-unknown …` on stderr, **still writes the marker**, and exits 0.
5. **`fleet-keeper.py`** prints a two-line verdict pair — the verdict word, then the sentence — and takes no action on its own judgement: no kill, no re-arm and no spawn until the operator answers that condition's card. **It holds exactly two card-gated spawn routes and a port must carry both.** `resume_absent_session` runs `claude-wrapper --restart-session <sid> --restart-absent --restart-prompt <prompt>` — it resumes a dead session and kills nothing. `restart_fresh_session` runs `claude-wrapper --restart-session <sid> --restart-prompt <prompt> --restart-reason lapse --restart-allow-busy` — **the only kill path the keeper holds**, reached from exactly one place (the operator's `restart fresh` answer to that lapse's card), and the only place `--restart-allow-busy` is legal. **The lapse threshold is `REPORT_AFTER` = 40 minutes of continuous `stale`, which is about 58 minutes of digest age** (the keepalive turns `stale` at 18 min; 18/38/51 min is the arm→digest measurement the ruling was made against, not the threshold). The exit code is not the contract: exit 1 covers `reported`, `cannot-tell` and `dead`.
6. **The manager wake** types nothing on an unchanged verdict. It resolves the manager from the union of `worker-manager/<sid>.json` and `sweep-gate/<branch>--<slug>.session`, treats a candidate as live only when its pid is running, runs the hold check first, and prints the same resolution vocabulary the reference prints: `session=<sid8> live=…` (including `live=unknown`), `NO-MANAGER subject=… session=- live=no`, `NO-PANE reason=…`, and `HEADLESS`.
7. **The wake exec is gone, and that is provable.** The `--sweep-gate-wake-cmd` flag and its `WakeCmd` field are removed, the sweep gate calls the Go wake directly, and `~/.local/bin/claude-wrapper.sh` no longer passes the flag. A filename grep cannot prove this (the argv arrived as a runtime string), so the check is the flag's absence, the shim edit, and the nonexistent-`PythonBin` test.

## Constraints

- **Comparison rule per case class, declared in the case's `comparison` field.** `exact` (the default) compares byte-for-byte with no normalisation, and covers every age-only verb. `clock` applies only to cases whose output embeds `crossing={ISO8601}`, and either seeds a fixed `detected_at` in the case's ledger state or declares `crossing=<ISO>` the one permitted normalisation. Nothing else is normalised; a case that needs a wider tolerance is a defect in the case.
- **The stdout golden's first line is provenance.** `generate.sh` writes `# generated by <script>@<sha8>` as the **first line of the stdout golden only** — `<sha8>` is the reference copy's sha256, so a Go-produced file cannot pass as a reference capture. That line is excluded from the comparison. The stderr and exit goldens carry no provenance line and are compared in full; stripping their first line would drop exactly the `refused: live-workers …` assertion DB4 exists to make.
- **The reference closure is frozen, not referenced, and holds source only.** `testdata/liveness/reference/` holds the 44 `.py` files the three scripts load by path, plus a `.gitignore` that keeps bytecode out. Copying only the three fails immediately (`FileNotFoundError: defer-date.py`), and a stale `.pyc` embeds absolute paths and can shadow the frozen source, so `generate.sh` exports `PYTHONDONTWRITEBYTECODE=1`.
- **The case schema carries `comparison` and `env`.** `env` is needed because the `--stop` happy path must clear `CLAUDE_CODE_SESSION_ID`: the reference runs its caller-liveness guard whenever that variable is set, and `generate.sh` otherwise inherits the operator's session and silently takes the refused branch. Both `materialize.py` and the Go materialiser implement `comparison` and `env`, and a test asserts they materialise a recipe identically.
- **No second writer of the shared state.** `.stopped`, `.reset`, `.sleeping` and `.arms` are read through the existing Go readers (`pkg/keepalive_stood_down_join.go`, `pkg/subject_state.go`) and written through the ported functions only. The reference's own docstring records that a second writer re-deriving a marker path is silent drift. The ledger and writer invariants are already documented in `docs/sweep-gate.md`; the wake's resolution in `docs/subject-resolution.md`; the lapse-card contract in `docs/crashed-managers.md`.
- **The flag and the shim move together.** `--sweep-gate-wake-cmd` may only be removed in the same change that removes it from `~/.local/bin/claude-wrapper.sh`. `flag.Parse()` is `ExitOnError`, so the reverse order takes the daemon down with exit 2.
- **`PythonBin` stays.** It is also used by `pkg/a2a_liveness.go` and `pkg/keepalive_script.go`; only the three script-path constants go with the execs.
- **`FleetKeeperJob` gains a `Now` field.** `ManagerLivenessJob` already has one; `FleetKeeperJob` does not, and the port needs it. That constructor change is expected, not a regression.
- **Time comes from `libtime.CurrentDateTimeGetter`.** No `time.Now()` in the ported logic.
- **Errors are wrapped with `github.com/bborbe/errors`.** No `fmt.Errorf`, no bare `return err`.
- **The daemon's log lines keep their current shape.** `JobLine(<job>, "tick", "lapses", …, "notified", …)` is what the operator greps.

## Failure Modes

| Trigger | Expected behavior | Recovery |
|---|---|---|
| The Go predicate disagrees with the Python on a case | The parity test fails and names the case | Fix the Go side; the Python is the reference and is never adjusted to match |
| A golden changes on regeneration | Treated as a defect: the case depends on the wall clock | Rewrite the case to use an age or a seeded `detected_at`, not a live timestamp |
| The flag is removed from `main.go` before the shim is edited | The daemon exits 2 at startup with `flag provided but not defined: -sweep-gate-wake-cmd`, and the whole fleet loses its daemon | Edit the shim first, or restore the flag; then `launchctl kickstart` and `curl /healthz` to confirm |
| The daemon reload lands with a wrong verdict | `--check` over- or under-reports lapses; the tick line still appears, so the log looks healthy | Reinstall the previous cask version, `launchctl kickstart`, `curl /healthz`, then re-run the parity set against the reference |
| `lapse.json` is written by both the Go keeper and the Python keeper while both exist | Two writers race on `fresh_consumed` and the dedup key; a card can be re-posted or dropped | The Go keeper owns `lapse.json` from the moment its tick is enabled; the Python keeper's tick is disabled in the same release, so there is never a window with both live |
| The process dies mid-`--stop` | `.stopped` and `.reset` are each written atomically but not as a pair, so a crash can leave a stand-down with no reset epoch | Re-run `--stop` for that subject; both writes are idempotent |
| A subject's marker is unreadable | Reported on stderr, skipped, scan exits 0 | Read the stderr line; the marker is repaired by the next `--stop` |
| `python3` is absent at test time | `generate.sh` cannot produce goldens; the committed goldens still replay | Regenerate on a host with the interpreter; the Go test needs no interpreter, which is the point of the change |
| The frozen reference drifts from the live script | Parity is proven against a stale copy | `generate.sh` stamps the reference sha; any later drift belongs to the deletion follow-up |

## Security / Abuse Cases

The port reads and writes only files under `~/.claude/state/sweep-gate` and the vault pages the liveness classifier already reads. No new input surface, no network call added, no credential touched. The wake's pane write reuses the existing `pkg/tab.go` path and its guard, so the composer-glyph and queued-prompt checks are not re-derived.

## Suggested Decomposition

| # | Prompt focus | Covers DBs | Covers ACs | Depends on |
|---|---|---|---|---|
| 1 | Parity harness in Go over the existing recipes, the computed-expectation case, the coverage test, and `docs/liveness-verdicts.md` | 1, 2 | 1, 2, 7 | — |
| 2 | `--stood-down-past`, `--delivered`, `--stop` in Go; retire their call sites and the three test fixtures | 1, 3, 4 | 1, 3, 4 | prompt 1 |
| 3 | `--check` in Go: the classifier, the lapse ledger and the retry semantics | 2 | 1, 3 | prompt 2 |
| 4 | `fleet-keeper` in Go: verdict pair, both card-gated spawn routes, `lapse.json` ownership | 5 | 1, 3 | prompt 2 |
| 5 | The manager wake in Go over `pkg/tab.go` | 6 | 1, 3 | prompt 2 |
| 6 | Remove the script-path constants, the `WakeCmd` field and the flag; the nonexistent-`PythonBin` wiring test and the final greps | 7 | 4, 5, 8 | prompts 2–5 |

Rationale: prompt 1 establishes the comparison before anything moves, so every later prompt is judged by a test that already exists. Prompts 3, 4 and 5 are independent of each other once 2 lands. Prompt 6 is the only one that can turn AC4 green, and it must run last — its shim edit is the operator step in Verification.

## Do-Nothing Option

The daemon keeps exec-ing three scripts it cannot test, on a 60-second and a 5-minute timer, and keeps inheriting every change another repository makes to them. The 2026-11-17 outage cost about two hours of a fleet that could not resume; that class of failure stays available on every plugin release, and the cost of it is paid by whoever is watching the fleet at the time.
