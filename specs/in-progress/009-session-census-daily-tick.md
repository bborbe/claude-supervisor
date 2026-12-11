---
status: prompted
approved: "2026-12-10T18:26:35Z"
generating: "2026-12-10T19:38:42Z"
prompted: "2026-12-10T19:38:42Z"
branch: dark-factory/session-census-daily-tick
task: 3a618c72-f3af-4a99-878e-8c2ecef16b8f
---

## Summary

- The day-end idle census (`~/.claude/scripts/claude-session-census-daily.py`, launchd `de.bborbe.claude-session-census-daily`, `StartCalendarInterval` 23:55) becomes a wall-clock tick inside the long-lived daemon.
- It keeps the same three instruments and writes the same entry, so the goal page's `# Results` contract is unchanged: one dated entry per local day, newest first, idempotent per date.
- Two subprocess boundaries survive on purpose — `session-activity.py --json` (the idle buckets) and `reap-closer.py <sid>` (the parked classifier) — for the same reason spec 008 kept `scripts/flagged-rows.py`: a second derivation drifts from the one the fleet reaps on.
- The Python script and its launchd job are retired once the Go tick has written one real entry.
- Depends on spec 008, merged as `bborbe/claude-supervisor#1360` (merge `236112ef`, released `v0.439.0`): `pkg/sessioncensus` is on master and this branch already carries it.

## Problem

`claude-session-census-daily.py` is the only writer of the day-end entry under the goal [[No Session Sits Idle Unnoticed and a Lapsed Manager Is Detected]]'s `# Results`, and that entry is how the goal's own SC1/SC2/SC3 stay measurable rather than asserted. It is 695 lines of Python carrying four workarounds that exist only because of its carrier:

- every vault read goes through `rg` (`read_goal`, `file_heads`) because launchd denies `/usr/bin/python3` an `open()` below `~/Documents` — four Full Disk Access grants aimed at the interpreter changed nothing;
- the goal page is written by staging a temp file under `~/.claude/state/` and `/bin/mv`-ing it into place, for the same denial;
- `schedule_state()` reads the installed plist and `launchctl print` to state its own carrier, which stops being answerable the moment the job is retired;
- the census leg is retried with 25 s sleeps because `vault-cli config list` and an `rg` sweep over the vault roots time out under load.

The daemon has none of those constraints: it runs as the operator's uid, holds the registry and the vault list in-process, and is already the fleet's tick host for the 60 s census. Keeping a second carrier alive to write one page entry a day is the same defect the parent goal exists to remove, and it leaves a launchd job whose only failure signal is a missing heading on a page nobody reads until a criterion is due.

## Goal

The daemon writes the day-end entry. At the configured local wall-clock time it renders the same entry from in-process state plus two bounded subprocess calls, inserts it under `# Results` newest-first under an optimistic compare-and-swap, and is idempotent per local date so a restart, a re-bootstrap or a hand-run cannot duplicate it. The Python file and its launchd job are gone, and no reader of the goal page changes.

## Non-goals

- Porting `session-activity.py` or `reap-closer.py` to Go. Both stay subprocesses; porting the idle-bucket computation is its own change with its own state file and its own criteria.
- Any change to the idle / closable content of the entry, or to the goal page's layout. The two lines that name the carrier and the census's source are the only textual deltas, and AC1 enumerates them.
- New metrics, a dashboard panel, or a Pushgateway series for the daily run.
- The 60 s census (spec 008).

## Assumptions

- Spec 008 is merged (`bborbe/claude-supervisor#1360`, merge `236112ef`, tag `v0.439.0`): `pkg/sessioncensus` provides the in-process snapshot, the session registry and the anchor reader, and this branch already carries it.
- The daemon can both read and write the configured vault roots. Spec 008 assumed the read; this change exercises the write, and a write denied at runtime is a `FAIL` line, never a silent skip.
- `~/.local/bin/session-activity.py` and the supervisor plugin's `scripts/reap-closer.py` remain installed; they are the only two subprocess dependencies and neither is retired here.
- The goal page carries a `# Results` heading followed by at least one dated `## ` entry.

## Acceptance Criteria

- [ ] **AC1** — the committed fixture is both the parity oracle and placeholder-only, and the parity test can fail. `pkg/sessioncensus/testdata/daily-entry.md` is a real capture of `claude-session-census-daily.py --dry-run` (2026-12-10 18:52, exit 0, 19 lines) with **exactly three** deliberate deltas — the heading carrier and the `Schedule:` line name the daemon tick instead of the plist, and the census bullet becomes `- in-process snapshot → \`claude_sessions_total <n>\``, dropping both the `claude-session-census.py` source and the trailing `— (dry run — no census run performed)` / `— <census line>` segment — plus mechanical substitution of the identifiers and names: each 8-character session id becomes `0000000N`, each session name `Placeholder Task One` … `Placeholder Task Six`, the one anchor-page name `Placeholder Goal Five`, and the two option texts inside the parked closer line `Placeholder option one` / `Placeholder option two`. Every other line, including both lists and the parked reasons, is byte-identical to the capture. A synthetic snapshot, activity and closer set renders the fixture exactly; a second, different synthetic set renders a different text. No live identifier or session name survives in the file.
  - evidence: `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='daily-parity'` exits 0; with the second set the same command exits non-zero and prints `[FAILED]`; `shasum -a 256 pkg/sessioncensus/testdata/daily-entry.md` prints `d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77`; `grep -oE '\`[0-9a-f]{8}\`' pkg/sessioncensus/testdata/daily-entry.md | grep -vc '^`0000000[0-9]`$'` returns 0 and `grep -c 'Placeholder ' pkg/sessioncensus/testdata/daily-entry.md` is 6.
- [ ] **AC2** — one entry per local date, placed exactly. The entry lands directly below `# Results` and above the newest existing `## ` entry, so entries stay newest-first; a page with no `# Results` heading fails and writes nothing; a second run on the same date reports `skip` and leaves the page byte-identical.
  - evidence: a spec asserts the inserted block's line index equals the index of the first `## ` after `# Results`; a spec with no heading asserts an error and an unchanged file; a spec running twice asserts `skip` on the second run and an equal SHA-256 of the page before and after; `--session-census-daily-once` on a date that already carries an entry asserts `skip` too.
- [ ] **AC3** — a concurrent writer is never overwritten: the page's signature (mtime, size, inode) is taken before the read and re-taken immediately before the replace; a change abandons the attempt and re-reads, and after 3 attempts the run fails with the page untouched.
  - evidence: a spec flips the signature between read and replace and asserts a re-read on attempt 1 and a written entry that still contains the concurrent line; a second spec keeps the signature moving and asserts an error with the file byte-identical.
- [ ] **AC4** — the schedule is a local wall-clock time, not an interval, and a missed day is not silently skipped: with an injected clock the tick waits until the next local `--session-census-daily-at` (default `23:55`) and fires once; a daemon that starts **after** that time on a date with no entry runs once immediately (the catch-up launchd gave for free by running a missed `StartCalendarInterval` job); a daemon that starts before it does not fire early; no path writes a second entry for the same date.
  - evidence: a spec with an injected clock at 12:00, 23:54 and 23:56 asserts one fire at 23:55 and none at the other two; a spec starting at 23:56 with no entry asserts one immediate run; a spec starting at 12:00 with no entry asserts no immediate run; a spec starting at 23:56 with the entry already present asserts `skip`.
- [ ] **AC5** — every instrument is bounded and never a silent zero: `session-activity.py` 120 s, `reap-closer.py` 30 s per session, the goal-page read 45 s. A failing instrument produces a `FAIL <reason>` line and no entry, never an entry quoting zero; a classifier that exits non-zero lists that session as not-closable with the classifier's own reason rather than dropping it.
  - evidence: a spec with a stub that times out asserts `FAIL` and an unwritten page; a spec with a classifier that exits non-zero asserts the session appears under `Not closable` with that reason; a mutation spec covers **all three** parked arms separately — a future `defer_date`, a `status: hold` page, and a closer that returns PARKED — because the fixture exercises only the last two and a port that dropped the `hold` arm would still pass AC1.
- [ ] **AC6** — **Post-Deploy (Rung-2):** on the first 23:55 tick after the wrapper reload, exactly one `## <date> … — day-end idle census` heading exists under `# Results` for that date.
  - `deploy_check:` `brew list --cask --versions claude-wrapper | awk '{print $2}'`
  - `deploy_target:` the released version without its leading `v`
  - evidence: `grep -m1 -E '^## .* — day-end idle census' "<goal page>"` names the tick's own date (the newest entry is the one the tick just wrote; pinning to `$(date +%F)` false-fails when the check runs after midnight, which is exactly when a 23:55 tick is read).
- [ ] **AC7** — the daily job is retired: `launchctl print gui/$UID/de.bborbe.claude-session-census-daily` returns non-zero, and these four paths are absent: `~/Library/LaunchAgents/de.bborbe.claude-session-census-daily.plist`, `~/.claude/scripts/de.bborbe.claude-session-census-daily.plist`, `~/.local/bin/claude-session-census-daily.py`, `~/.claude/scripts/claude-session-census-daily.py`. The `install-session-census-daily` target and its plist install lines are removed from `~/.claude/Makefile`, and `~/.claude/scripts/test_claude_session_census_daily.py` is retired. No other script imports the module: the only importer is that test (`claude-token-share.py` loads `claude-session-census.py`, not this one).
  - evidence: exit code plus `ls` returning nothing for each path; `grep -c 'session-census-daily' ~/.claude/Makefile` returns 0; `grep -rln 'claude-session-census-daily' ~/.claude/scripts/*.py ~/Documents/Obsidian/private-personal/.claude/scripts/*.py` prints nothing.
- [ ] **AC8** — `docs/session-census-daily.md` states the entry contract (the fixture's shape and its three deltas), the two subprocess dependencies and their bounds, the schedule semantics including the start-time catch-up, and the retirement.
  - evidence: `test -f docs/session-census-daily.md`; `grep -c 'session-activity.py' docs/session-census-daily.md` ≥ 1 and `grep -c 'reap-closer.py' docs/session-census-daily.md` ≥ 1.

AC6 and AC7 are verification/operator-only; their absence from the decomposition table below is deliberate.

## Verification

**Container-executable (runs inside the YOLO container at prompt time)**

- `go build ./...` — the daemon still compiles
- `go test ./pkg/sessioncensus/... -count=1 -v` — parity, placement, idempotence, concurrency, schedule, catch-up and bound specs pass
- `golangci-lint run ./pkg/sessioncensus/`
- `test -f docs/session-census-daily.md`

`make precommit` is **not** runnable in this container: the Python suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero (measured 2026-12-10 on spec 008). The authoritative `make precommit` runs on the host after the prompts, before the PR.

**Operator-executable (runs on the host after PR merge)**

- `launchctl kickstart -k gui/$UID/de.bborbe.claude-wrapper` — the reload, per [[Claude Wrapper - Restart]], with the rollback stated first
- the AC6 `grep` on the goal page, read after the first 23:55 tick
- `launchctl bootout gui/$UID/de.bborbe.claude-session-census-daily`, then remove the two plists and the two script copies — the retirement

## Desired Behavior

1. At the configured local wall-clock time the daemon renders one entry: the census total, the registry status split, the activity buckets and both idle populations, and the closable / not-closable lists. A daemon that starts after that time on a date with no entry runs once at start, so a reboot does not cost the day.
2. The census total is `len(Census.Sessions)` from the in-process snapshot; the status split comes from `pkg.SessionRegistry`'s entries, whose `RegistryEntry` carries `Status` — not from `sessioncensus.Session`, which does not; `session-activity.py --json` supplies the buckets and the two idle populations; `reap-closer.py <sid>` supplies the parked verdict for each idle session. The two page facts the parked test also reads — `status: hold` and a future `defer_date` — come from the anchor reader, which gains those two keys on `Anchor` (it carries `PageType`/`Role`/`Mode` today); the daily tick does not open the page a second time.
3. The entry is inserted directly below `# Results`, above the newest existing `## ` entry, through a temp file staged outside the vault and renamed into place; a run whose local date already carries an entry writes nothing and reports `skip`.
4. The insert is an optimistic compare-and-swap on the page's signature; a change under the write re-reads rather than overwriting.
5. A failing instrument writes `FAIL <reason>` and no entry; the next day's tick is unaffected.
6. The launchd job and both script copies are removed only after the Go tick has written one real entry.

## Constraints

- The entry's shape is frozen to the committed fixture. Its heading is `## <YYYY-MM-DD HH:MM> — day-end idle census (<carrier>)`, so a date-scoped grep still finds exactly one entry per day.
- `--session-census-daily-once` is the hand-run form: it renders and writes the entry for the current local date and exits, obeying the same date-keyed idempotence. It exists so a missed day can be recovered by hand and so a spec can drive one run without waiting for 23:55; it is the only caller of the writer besides the scheduled tick, and it shares the same skip path.
- The two subprocesses and their bounds are named, not "reasonable": `session-activity.py` 120 s, `reap-closer.py` 30 s, goal-page read 45 s, write attempts 3.
- The parked definition is `reap-closer.py`'s, plus the page facts the script already reads (`status: hold`, a future `defer_date`). No second `PARKED_RE` in Go.
- Go conventions: `github.com/bborbe/errors` wrapping, no `fmt.Errorf`, injected clock (no bare `time.Now()`), Ginkgo/Gomega.
- The tick must not block the daemon's other jobs, and an overrunning run must not stack a second one.
- The goal page has a second live writer (its own manager session appends `# Results` entries), so the write must survive a concurrent append rather than assume it is alone.
- Merge order: satisfied — `bborbe/claude-supervisor#1360` merged 2026-12-10 (`236112ef`, `v0.439.0`) and this branch carries `pkg/sessioncensus`; `go build ./...` exits 0 on it.

## Alternatives

- **Fold the daily entry into the 60 s tick** — rejected for the three reasons the script's own docstring records (2026-11-09): a vault append on a 1 440×/day loop makes a transient write failure repeat all day and stops the log being a truthful record; on that loop a missing entry is indistinguishable between one bug and 1 440 failed attempts, where a daily tick means "the job did not run"; and loading a new label would restart the fleet's only session counter.
- **Keep launchd and ship a Go binary** — answers nothing: a separate process still needs the vault read and the registry, and the daemon already holds both.
- **Port `session-activity.py` and `reap-closer.py` to Go now** — two more changes with their own contracts, and `reap-closer.py`'s docstring forbids a second classifier ("a second copy would drift from the one the fleet actually reaps on"). Deferred deliberately; the subprocess call is the faithful port.

## Failure Modes

| Trigger | Expected behavior | Recovery |
|---|---|---|
| Goal page unreadable | `FAIL read <path>`, no entry written | read the daemon log; the next day's tick is unaffected |
| `# Results` heading absent | `FAIL no # Results heading`, no write | repair the page; the tick never appends elsewhere |
| Concurrent append during the write | the attempt is abandoned and re-read; the other writer's line survives | none needed |
| Signature keeps moving (3 attempts) | `FAIL goal page kept changing`, nothing written | re-run by hand; the page is untouched |
| `session-activity.py` times out (120 s) | `FAIL session-activity`, no entry | the next day's tick retries; a persistent failure is a broken install |
| `reap-closer.py` non-zero for one session | that session is listed as not-closable with the classifier's reason | none needed; it is the classifier's own verdict |
| Entry already present for the date | `skip`, page unchanged | none needed |
| Daemon starts after 23:55 with no entry | one catch-up run at start | none needed |
| Daemon starts after 23:55 with the entry present | `skip`; no second entry | none needed |
| Daemon down across midnight | that date has no entry; the next start does not backfill a past date | re-run by hand with the one-shot flag if the day matters |
| DST change day | 23:55 occurs exactly once in both directions at this latitude; the gap to the next run is 23 h or 25 h | the date key still yields one entry per date |
| Host clock jumped backwards past 23:55 | the tick may fire again, and the date key makes it a `skip` | none needed |
| Vault write denied at runtime | `FAIL`, never a silent skip | the daemon's TCC grant is the fix, not a code change |
| Two ticks overlap | one sequential goroutine; the second waits | none needed |

## Security / Abuse Cases

- The entry lists session ids truncated to 8 characters and session names. Those are ephemeral identifiers, not credentials; they are still replaced with deterministic placeholders in the committed fixture, because this repository is **public** (AC1).
- The staged temp file lives outside the vault (`~/.claude/state/`), so no `.tmp` sibling ever appears for obsidian-git to pick up, and the rename is atomic so a truncating write cannot destroy a 443 KB page of dated entries.
- The tick reads no credential. The daily census performs no push; it never touches the Pushgateway or TeamVault.

## Suggested Decomposition

| # | Prompt focus | Covers DBs | Covers ACs | Depends on |
|---|---|---|---|---|
| 1 | `pkg/sessioncensus`: entry renderer, captured fixture, placeholder-only parity test + mutation case | 1 | AC1 | — |
| 2 | Goal-page writer: `# Results` placement, signature CAS, atomic replace, per-date idempotence | 3, 4 | AC2, AC3 | prompt 1 |
| 3 | Instrument readers: activity subprocess, closer subprocess, registry split, in-process total, bounds | 2, 5 | AC5 | prompt 1 |
| 4 | Schedule + wiring: wall-clock next-run, start-time catch-up, one-shot flag, carrier line, daemon job registration | 1, 6 | AC4 | prompts 1-3 |
| 5 | `docs/session-census-daily.md`: entry contract, subprocess dependencies, schedule semantics, retirement | — | AC8 | prompts 2-4 |

Rationale: prompt 1 fixes the rendering contract; 2 and 3 can run after it in either order; 4 needs all three; 5 documents what 1–4 established.

**Size budget.** The spec carries 6 Desired Behaviors and 8 Acceptance Criteria — 48 against the rule's 50 ceiling, and deliberately not split. The seams are not independent features: a scheduler without the writer ships a tick that cannot write, and a writer without the renderer ships a writer with nothing to write. The one genuine split candidate, the two subprocess instruments, is already named a non-goal because porting them is its own change.

## Do-Nothing Option

The launchd job keeps writing the entry, and every workaround it carries keeps its reason to exist: an `rg` read proxy for a TCC denial, an `mv`-based write, a schedule line that reads a plist which is supposed to be deleted, and 25 s retries around a `vault-cli` call the daemon no longer needs. The cost is not the daily run; it is that the fleet keeps a second carrier whose only failure signal is a missing heading on a page, and whose retirement is blocked on a port that never happens.
