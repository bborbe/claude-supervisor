# Fleet surface — spawn shape and table render spec

The canonical, self-contained home for the two operational specs the fleet commands
(`/supervisor:goal-loop`, `/supervisor:fleet-loop`, `/supervisor:fleet-status`,
`/supervisor:goal-status`) depend on.

These specs previously lived in an Obsidian vault runbook and were referenced by absolute
path, because Obsidian wikilinks do not resolve across vaults. A plugin cannot depend on a
particular person's vault to describe its own mechanics, so the operational content lives
here and the vault runbooks keep only the per-vault operating procedure.

Change the shape here, then update every call site, then re-run the grep that proves no
copy diverged.

## How commands are addressed

A plugin's commands are namespaced by its install id. This one installs as
`supervisor@claude-supervisor` — `.claude-plugin/plugin.json` names the plugin `supervisor`,
`.claude-plugin/marketplace.json` names the marketplace `claude-supervisor` — so every command
it ships is addressed `/supervisor:<name>`: `/supervisor:jump`, never `/jump`.

**This section is the single statement of the rule.** The bare form resolves to nothing —
Claude Code answers `Unknown command` — and the managers hand `/supervisor:jump` to a blocked
worker as their last resort, so a bare form fails exactly when it is needed (measured
2026-09-19: the operator followed a printed handover, typed the bare form with a pane id, and
got `Unknown command`). The namespace follows the install id, so renaming the plugin or the
marketplace changes the prefix with it — a one-place edit here, not a sweep of the commands.

## Session roles — who may start what

**A manager is never started in a worker session.** A worker session carries a *task*; a manager session carries a *topic or goal* and a loop. Arming one inside the other collapses the two roles, and the collapse is silent: the session keeps its task name and its task anchor while its turns now sweep a topic's whole tracked set, and the operator sees a worker whose tab is quietly doing someone else's job. (Operator rule, 2026-09-21 — stated when a worker session proposed to exercise a one-sweep `/supervisor:goal-loop` run as its own end-to-end check.)

The direction that **is** allowed runs the other way, and the operator's hierarchy (2026-10-23, amended 2026-10-30; a goal manager owns its goal's rows again 2026-11-28; a topic manager opens the goal managers its own open boxes need 2026-12-28, R10) names what each level may open: **the fleet manager is top of everything** — it opens topic managers, and a **worker** only when no lower-tier manager owns that subject; **a topic manager opens workers, and the goal manager of an approved goal that closes a named open item of the topic** (at most 3 per topic and never past the fleet's manager ceiling); **a goal manager opens the workers its own goal needs** and is itself opened by its topic manager under R10 or by the wrapper's flagged tick; **a worker opens nothing**. A manager is never opened fresh on the operator's behalf — only restarted, opened because it was flagged, or, for a goal manager, opened by its topic manager under R10 (`docs/session-tiers.md` § The three tiers). A worker reaches its manager over `SendMessage`. **Starting a *topic* manager is the operator's decision** — no manager invents a topic — but the open is the fleet manager's, through `/supervisor:open --topic`; every rung below it belongs to a manager tier (`commands/topic-spawn.md`, `commands/open.md` § Step 2B).

⚠️ **The tree is a tree, not a ladder** — fleet → topic → worker, and a level may open any level below it, not only the next one down. A worker opens nothing. `docs/session-tiers.md` § The three tiers is the canonical table.

⚠️ **The tree starts at whatever level exists.** A task with no goal is managed by its nearest ancestor — its topic's manager if the task sits directly under a topic, otherwise the fleet manager. A goal with no topic is managed by the fleet manager. § Which manager owns a subject carries the resolution.

**Dispatch authority is the manager's.** Only a manager opens sessions — the topic-loop for its topic, the fleet-loop fleet-wide — under **one fleet-wide concurrent limit** (§ Spawn a worker item 5). The worker-side rule lives once, in the global rule `worker-does-not-open-sessions` at `~/.claude/claude-md-rules/worker-does-not-open-sessions.md`; that file carries the prohibition, and it is **not restated here**. A worker that finds work outside its anchored task routes it to its manager, per the rule above.

⚠️ **There is no one-sweep mode — use `/supervisor:topic-status` to look and `/supervisor:topic-drive` to act once** (goal scope: `/supervisor:goal-status` / `/supervisor:goal-drive`). `goal-loop` once carried a flag that suppressed the arming and nothing else: the Guardrails still ran, so a single sweep could spawn up to 2 sessions, auto-resume a dead worker, auto-compact one over 70% and reconcile the subject page. **"One sweep" is a cadence limit, not a blast-radius limit.** The flag was removed because its name promised a read-only look it never gave (read that way, and caught, on 2026-09-21); `goal-status` + `goal-drive` split the look from the act honestly.

⚠️ **The fleet side has the same split — use `/fleet-status` to look and `/fleet-drive` to act once.** `fleet-loop` once required a `loop` argument to repeat; a bare invocation ran one round and stopped, and a round dispatched nothing at all — no drive leg, so parked-but-unblocked sessions sat until someone ran `/fleet-drive` by hand. That is the manager-layer shape missing one leg, not a smaller blast radius: the round still swept, classified and wrote the snapshot, so "one round" was a cadence limit there too. The argument was removed on the same reading as the manager flag — a bare `/supervisor:fleet-loop` repeats by default and dispatches the drive leg every round, and `/fleet-drive` is the round, runnable by hand. ⚠️ **The two layers are exact mirrors — the same two-way split.** On the fleet side `fleet-loop` (arm) : `fleet-drive` (round); on each manager tier `topic-loop`/`goal-loop` (arm) : `topic-drive`/`goal-drive` (round). In all three, the **round** is what a wakeup names and what running by hand runs, so there is no separate by-hand act leg to name. Until 2026-10-12 the fleet side carried a third verb — a round with no manager-side twin, distinct from `fleet-drive` — and it was folded into `fleet-drive` so each layer has one `drive` verb, not two spellings of the round.

⚠️ **A worker session therefore has no end-to-end check of a manager command.** Exercising one belongs to a manager session's own runtime. A change whose verification is "run the manager and watch it behave" is verified by deployment (the installed copy carries the change) plus a lockstep grep across the copies — never by arming a loop from wherever the change was authored. **Handing that run to the manager is not a wait:** an idle manager drains `SendMessage` only on its next turn, and nothing gives it one. Send with `notify_when_idle: true` and close the worker's turn 🔵 READY with `you run: <command>` for the operator to type in the manager's tab — never 🟡 WAITING on the reply. (Measured 2026-09-23: a `/supervisor:reset` handoff sat unread ~4.5 h.)

⚠️ **And some acceptance checks no role may run — the three-way exclusion.** The paragraph above hands the check to the manager. Some checks admit no such hand-off: they need one session that **both** spawns a tab worker **and** then reads it back, because `agent_status` resolves only the workers its own server spawned (`agents.set()` fires inside `spawn_agent`, `server/supervisor.mjs`). No role holds both halves.

- **A worker may not spawn** — `worker-does-not-open-sessions` (§ Dispatch authority above).
- **A manager may not verify** — the manager delegates; a verification is work whatever its size (`65 Runbooks/Manager Session.md` § Guardrails item 2, and the line there is work vs management, not read vs write).
- **Only the operator's own session remains** — and only once they lift the first prohibition.

The peer's framing, verbatim: *"a worker may not spawn; a manager may not verify; so only a session the operator starts can close it."* **Each leg is a deliberate contract and none is individually wrong; their intersection is empty**, which is why no source named it until 2026-09-27. ⚠️ **State it as policy, not mechanism:** nothing in the harness blocks `spawn_agent` from a worker, so a reader told a worker *cannot* spawn goes hunting for an enforcement that does not exist. The operator's authorization is the bridge, and the check becomes takeable the moment they give it. A session that meets this shape must **stop and say so**, rather than attempting the check and discovering the prohibition afterwards. (2026-09-27, session `cd816ba7`.)

⚠️ **A probe that temporarily weakens a live control announces itself first.** Permitting a forbidden pairing or widening an allowlist to prove the guard still refuses is a legitimate probe, but the diff is indistinguishable from a mistake to anyone reading it, and an operator who stops it has already paid the interruption. Name the weakening, the reason the probe needs it, and the revert **in the same message as the edit** — not after. Measured 2026-10-20: `private-personal`'s allowlist in `~/.config/claude-supervisor/vaults.json` was widened to `["nukedev", "nukeprod", "octopus-dev"]` for SC1's mutation probe with no announcement, and the operator stopped it on sight of the diff ("looks wrong … octopus != private"); the probe was correct, the announcement was missing.

## Session end — the disarm contract

`/supervisor:goal-loop` arms a loop. **`/supervisor:stop` stands it down**, and this section is the contract that command points at: what it must disarm, which harness surface reaches each driver and which it cannot, and what must survive.

**The three drivers, and what reaches each.** Two of them can be read and one cannot, and the reachable set is smaller than the list.

| Driver | Wakes the model? | Reached by | Reachable from inside the session? |
|---|---|---|---|
| a `CronCreate` job — **which is what every `ScheduleWakeup` loop is** | yes | `CronDelete <id>` | **yes** — `CronList` enumerates this session's own jobs |
| a `Monitor` / background task | yes — each emitted line is a turn | `TaskStop <task_id>` | **only while the id is still in the conversation.** The harness exposes no enumeration of in-session background tasks, so the command cannot discover one it cannot name. A `Monitor` is also **bounded** (≤30 min), so it is not a durable cadence driver whatever the tick uses it for |
| the detached gate loop | **no** — 0 model tokens, ~330 ms a tick | `kill <pid>` | reachable, and **deliberately not touched** |

**`ScheduleWakeup` is not a second driver — it is a `CronCreate` job, so it shares that row's read surface and its kill path, and there is no other one.** Measured 2026-10-03: a `ScheduleWakeup` call produced a `CronList` entry carrying the probe's own prompt (`c0b46632 — Every day at 9:59 PM (one-shot) [session-only]: GAP3-DRIVER-PROBE …`), and `CronDelete c0b46632` removed it — `CronList` then read `No scheduled jobs.` ⚠️ **`ScheduleWakeup {stop:true}` is NOT that kill path, and an earlier version of this section said it was.** Measured 2026-09-30 on a live loop: `CronList` showed the armed job twice (`1778c367`, `9e4cc484`), each carrying the loop's own prompt, while `ScheduleWakeup {stop:true}` returned *"there was no pending wakeup to cancel."* A `stop` that followed only the `ScheduleWakeup` row therefore left the loop armed and re-firing, and that stand-down completed only because `CronList` was read first. The kill path is `CronList` → `CronDelete`, the same one the row above gives.

**That leaves exactly one driver without a read surface, and it is what decides what `stop` may claim.** A `CronCreate` job — including every `ScheduleWakeup` loop — can be **read**: `CronList` enumerates this session's own jobs, so the command knows both before and after whether one existed, and may report `disarmed` or `not armed`. A `Monitor` can be **stopped but not enumerated**, so it can never be reported as disarmed, and the command's report carries its third form for that one driver alone. ⚠️ **And it may be neither stopped nor read:** with no task id left in the conversation there is nothing to name, so no stop is sent at all and the honest line is *no id to stop* — reporting that as *stop sent* claims an act that never happened, the same over-claim as a `✓` the harness could not support, one form down. Measured 2026-09-22, on the first live run of the command: the model reached for `~` for the `Monitor` line, found "stop sent" false, and printed a form the template did not yet carry rather than assert it.

**Interrupting a turn disarms nothing.** Every driver above survives it, so the next firing arrives on schedule. That is why the verb exists rather than an interrupt.

**What must survive `stop`:**

- **The model-free gate loop.** Hosted by launchd (`com.bborbe.sweep-gate-notify`, a 900s `StartInterval` job) since 2026-09-22, when the detached `sweep-gate-ledger-loop.sh` host was retired. It writes **per-vault** state under `~/Library/Application Support/attention-controller/sweep-gate-loop/<vault>/` — the launchd host exports `SWEEP_GATE_STATE_DIR` to place it there — and it is what keeps `<vault>/<subject>.tick.txt` truthful. ⚠️ **It is not the store `/goal-status` replays from.** That command's no-change path reads its own plugin-owned **store** at `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.json`, written by `claude-wrapper manager-predispatch` when the command itself runs. The two carry the **same digest inputs** — the loop's per-subject snapshot was compared field-for-field against the gate's on 2026-09-26 and they agree — ⚠️ **with one deliberate divergence since 2026-10-05:** the gate's digest now hashes a **death-only** liveness term (`liveness_change_term` in `claude-wrapper manager-predispatch`) so session churn cannot authorise a dispatch, while this snapshot keeps the raw `liveness` word for the render and its writer keeps its own deliberate `liveness -> parked` trigger (a different gate with a different job). The field SET is unchanged; the divergence is by design, not drift — but they are different files serving different surfaces, and the loop's is loop-only: it exists for subjects with an armed loop, so it cannot back a command that runs against arbitrary subjects. Killing this job freezes the tick file; it does not touch the gate's snapshot. **The per-subject snapshot is `<vault>/<subject>.snapshot.json`, its writer is `~/.claude/scripts/sweep-gate-classify.py` (`save_snapshot()`, which writes the snapshot and appends the history record), and its schema has its single home here:** `recorded_at` (the sweep's timestamp — the value that identifies *which* sweep a row set came from; ⚠️ **it advances only when the gate's digest CHANGES, never on every tick** — `sweep-gate-notify-tick.sh:137–141` invokes the writer only on the CHANGE-WAKE branch (gate exit 10), and the EMPTY branch writes *"heartbeat + ledger only"*, so a quiet subject's `recorded_at` freezes for hours while its loop is perfectly healthy. **It is an identity, never a liveness signal** — read as one it reports a stopped loop on a healthy subject, which is how the row [[The Sweep-Gate Snapshot's recorded_at Reads as Freshness but Records the Last Digest Change]] was filed). ⚠️ **This value is the snapshot's own identity, never the drive leg's provenance.** The leg's `recorded_at` half comes from the **store** (`${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.json`), written into the same record as `bucket_sets` by one `--save` — one producer for both halves. The two files advance on different cadences, so the snapshot's value is routinely not the one the leg must be handed; naming the snapshot as the leg's provenance is the defect the row [[The Sweep Snapshot and the Predispatch Store Advance on Different Cadences, and the Drive Leg Reads Only the Snapshot]] was filed for. `tasks` keyed by task name with `{status, phase, met, stuck, liveness, progress_hash, session}`, plus `events` and `fail_open`. Beside it sits an append-only `<subject>.snapshot.history.jsonl` — one record per sweep, never overwritten, which is what makes the prior sweep's state readable at all. ⚠️ **The schema carries no bucket concept** — buckets are the *caller's* classification (`agents/goal-sweep-reader.md`), computed from the vault runbook, so a per-bucket name set is never obtainable from this file. ⚠️ **This block is the schema's one home; cite it, never restate it** — the same rule § Spawn a worker item 5 carries for the cap. Note what the schema does **not** carry: there is no task-file mtime, so a freshness reading cannot be taken from it (`agents/goal-drive.md` step 2 Check 1 takes it from the caller's report instead) — **and `recorded_at` is not a substitute for one**, per the parenthetical above. **The liveness signal is the gate loop's heartbeat file**, `<vault>/<subject>.heartbeat`, written on **every** tick whatever the digest does (`sweep-gate-notify-tick.sh:161`); read *that*, never `recorded_at`, to answer *"is this subject's loop alive?"* ⚠️ **Distinct from the supervisor's *heartbeat store*** (`server/heartbeat.mjs`), which is a different population — headless and cluster *workers*, not subject loops. `stop` prints the heartbeat's age and the tick file's mtime as evidence it survived, and never signals it. Killing it leaves the operator a frozen table and a `/goal-status` reporting a tree nobody is watching. ⚠️ **The flat `~/.claude/state/sweep-gate/<topic>.*` tree is NOT retired — the earlier claim here was wrong, and the error mattered.** This line previously read *"nothing writes it any more … (verified 2026-09-23: no detached loop running, every topic's state there stale)"*. Re-measured **2026-09-26**: the tree is **live** — `attention-routing.tick.txt` written 17:43, `attention-routing.{arms,cadence,json}` at 17:43–17:44. What the original line got right is the *kind* of state: the flat tree carries **loop-cadence records** (`.cadence`, `.arms`, `.stopped` — see `docs/restart-worker.md:83`), not gate state, and the gate loop does not write it. All three gate scripts resolve the per-vault tree instead (`sweep-gate-notify-tick.sh:52` and `sweep-gate-notify-stale.sh:13` both `BASE="$HOME/.claude/state/sweep-gate-loop"`; `sweep-gate-adhoc.py:49` likewise), which is why a reader resolving **gate** state in the flat tree finds nothing. ⚠️ **The writer of the flat tree's cadence records is not yet identified in this repo** — treat "who writes `~/.claude/state/sweep-gate/<topic>.cadence`" as open rather than assuming the 900s job, and do not let a tick-file *absence* test in the flat tree stand in for a gate-state check. A `*.tick.txt` **does** exist there for live topics, so the file is real, not a fossil.
- **The session.** The cadence is session-scoped, but the asks ledger is keyed by session id — `~/.local/state/claude-supervisor/open-items/<session-id>.json` — so closing the session and re-opening the topic mints a new id and an empty ledger, and every open entry vanishes silently, including the `asked-of-you` entries only the operator can resolve. Measured 2026-09-22: session `433c856d` held **10 open entries, 2 of them `asked-of-you`**, and the session that replaced it carries the same 10 re-added **by hand** — the workaround, not a mechanism.

**`stop` is not a close.** Both tiers now clear the page's `running` field, but **who reads it is not uniform** — check the path before relying on it:

- **The reader that consults the page is the Go wake guard in `pkg/subject_state.go`** (and `claude-wrapper manager-liveness --state`, whose `classify()` is the Go port of the former Python): both read the page's `running` first. The tick's goal/topic `.stopped` fallback was deleted in v0.448.0 (`dae6e32c7`).
- ⚠️ **Every Python subject-stand-down reader goes through the marker-only Go view.** `open-queue.py` shells `claude-wrapper manager-liveness --json`, whose `stopped` field is computed from the marker file alone (`pkg/managerliveness/json.go`). On that path the `.stopped` marker is the **sole** source, not a fallback. The Go adopt tick (`pkg/adopt_tick.go` → `pkg/subject_reader.go` `FileSubjectReader.Stopped`) reads the page's `running: false` through vault-api instead — it no longer reads `.stopped` markers.
- ⚠️ **The task tier is NOT converted.** `open-queue.py`'s `is_stopped()` and the worker keep-alive's `is_stopped()` (`pkg/worker_keepalive_decider.go`) read the legacy `stopped`/`stop_date` pair through `scripts/standdown-order.py` (ordering included: an operator re-flag newer than the stop reopens the row), so that pair is **load-bearing on the task tier**.
- **The stop path writes no `.stopped` marker.** `manager-liveness --stop` records only the `<slug>.reset` epoch the next arm consumes to start a fresh cadence sample; `claude-wrapper task-standdown` and `claude-wrapper goal-standdown` clear `running: false` only — no `stopped`/`stop_date` page field. Existing `.stopped` files are deleted by [[Cutover Sets running on Every Open Session and Deletes the .stopped Files]].
- ⚠️ **Consequence until the reader switch lands:** because a stop writes no `.stopped` marker and no `stopped`/`stop_date` field, the marker-only and legacy-pair readers above read a stopped subject as active (it can be reopened or adopted). The page-preferring readers (the wake guard, `manager-liveness --state`, `pkg/open_park.go`, vault-cli) honour `running: false`. The reader switch is tracked under [[A Running Field on the Page Decides Which Sessions Stay Alive]].

A **manager** records the `<slug>.reset` epoch (no `.stopped` marker); a **worker** clears `running: false` on the task page, and no state file. The Go Stop endpoint (`managerfleet/stop.go`) clears `running` and the stop goes on — a failed write is a failed step, not an abort. Either way the topic's `status` is byte-identical before and after, and it never offers `/vault-cli:session-close`. ⚠️ **A manager's stop suppresses the SUBJECT's work, not only the manager's own loop.** Measured 2026-11-12: `/supervisor:stop` on a goal wrote `goal--<slug>.stopped` and `claude-wrapper manager-liveness --state` reported `STOPPED`, while the fleet round kept selecting and opening that goal's flagged tasks — the open leg, removed 2026-11-20, read only the task tier. `scripts/open-queue.py` reads the subject's stand-down for the row's goal and for the topic that lists that goal or the row (the body `## Goals` population, never the `topics:` task frontmatter) through the marker-only `claude-wrapper manager-liveness --json` view, and the Go adopt tick (`pkg/adopt_tick.go` → `pkg/subject_reader.go` `FileSubjectReader.Stopped`) reads the page's `running: false` through vault-api before adopting a stranded worker, reporting `skipped: manager <sid8> — subject "<subject>" stood down (<marker>)`. One reader, not two: a second copy of the path would drift from `stop()`'s writer and the drift would be silent. ⚠️ The Python helper `manager-liveness.is_subject_stopped()` was deleted with `scripts/manager-liveness.py`; the predicate that runs on these paths is the Go one, whose `stopped` comes from the marker alone. **Restart is the same command that started the loop** — `/supervisor:goal-loop "<subject>"`, whose step 3 arms with `--resume` — so there is no `start` verb and none is needed. ⚠️ **Only `--arm --resume` or `--clear-standdown` clears the marker** — the first arms as it clears, the second arms nothing. A plain `--arm` is the round's *reading* and leaves a stand-down standing; an arm that cleared it made taking a measurement the act that erased the evidence (measured 2026-11-07 — stood down 12:13, read 12:51, marker gone, restarted at 13:14).

**A crash is resumed automatically; a stop is a deliberate stand-down that no automatic path may clear.** The two look identical from outside — a session with no live process and no fresh tick — and they must not be treated alike: a crash is a failure to be repaired, a stop is an instruction to be obeyed. That is why the marker exists at all, why `--arm --resume` and `--clear-standdown` are the only things that clear it, and why a keep-alive that reads `STOPPED` must leave the subject alone rather than restart it (`the wrapper's keep-alive tick:184`). `/supervisor:stop` now takes a name as well as running bare, so a subject can be stood down **by name** rather than inferred from the session's registration; the by-name form refuses a subject the calling session does not own, so it names the subject without widening who may stop it.

**`/supervisor:close <session-id|pid>` is the close, and it closes a session, never a loop.** It tears down one *finished* session and resumes nothing — the third arm beside `/supervisor:open` (open/resume) and `/supervisor:restart` (kill + resume). **A pane is where the close is delivered, never what authorises it:** a tab session is closed by killing its pane, a pane-less one (`entrypoint: sdk-cli`) by SIGTERM on its registry pid, and both run the same guards. **Eight refusals, and every one of them is a reason not to close rather than a reason to retry:** `busy-target` (mid-turn — a close has no resume to fall back on), `gate-held` (an unanswered operator gate would be discarded), `dirty-worktree` (the target is the only live session in a worktree carrying tracked changes), `held-session` (`/supervisor:hold` outranks everything), `task-not-terminal` (any task the session holds as `claude_session_id` is neither `completed`/`aborted`/`hold` nor deferred to a future `defer_date` — one live task refuses the close even when another task bound to the same session has finished; or, for a goal/topic manager with no held task, it still holds a goal or topic page that is neither `completed`/`aborted`/`hold` nor parked on a future `defer_date`; a handed-over page does not refuse), `task-unresolved` (no task, goal or topic file claims the session id, or the goal/topic lookup failed — absent evidence is not evidence of a finished task), `unknown-session-id` and `ambiguous-pid` (the id does not resolve, or two pids claim it). ⚠️ **`headless-target` is retired** — "no pane" was a delivery detail, not a reason to refuse, and refusing it left the operator as the only actor who could close a finished pane-less session. ⚠️ **It reuses the guards rather than adding a second kill mechanism:** the registry read, the hold store and the refusal contract come from `scripts/restart-worker.py`, the worktree probe and cause-of-death classifier from `scripts/restart-precheck.py`, and the pane→session join from `scripts/jump.py`. ⚠️ **A close is not a `session-close`** — `/vault-cli:sync-progress` and `/vault-cli:session-close` read the worker's own conversation and remain the worker's act; this verb only removes a pane whose task is already finished. Tier: fleet manager and manager, never a worker (`docs/session-tiers.md`).

⚠️ **Probe the gate loop by the script argument's basename, never by a substring of the command line.** `pgrep -f sweep-gate` matches any process whose argv merely *mentions* the path, and a manager's spawn prompt quotes it — measured 2026-09-22, the substring probe returned **three** pids for one loop, two of them the worker sessions spawned from a prompt naming the script. **The count is transient; the mechanism is not** — re-run hours later those two workers had exited and it returned one, while a bystander process whose argv merely carried the string reproduced the spurious pid on demand. `claude-wrapper stop-probe` matches the second argv token's basename against the two known script names, which also fails in the safe direction: a path containing a space mis-splits and the probe under-reports rather than inventing a loop.

## A plugin install does not reach a running session — the probe and the lever

**A plugin command body is read from disk when the session starts, not at each invocation**, so
installing an updated plugin does not change what a running session executes. It keeps serving
the body it loaded, indefinitely, with nothing announcing the change. The failure is silent in
both directions: a session can hand the operator a stale procedure for hours while reporting
success, and the lever everyone reaches for by default — a full restart — is heavier than the
job needs.

**The probe: a running session can read which version it loaded.** The harness writes
`~/.claude/plugins/cache/<marketplace>/<plugin>/<version>/.in_use/<pid>` at session start — a
JSON file `{"pid":<n>,"procStart":"<date>"}` naming the version directory that session holds.
`CLAUDE_PID` is exported into the session's own Bash, so the version you are serving is the
**newest** entry carrying your own pid:

```bash
ls -dt ~/.claude/plugins/cache/claude-supervisor/supervisor/*/.in_use/"$CLAUDE_PID" | head -1
```

⚠️ **Newest, not "whichever matches" — a reload writes a new entry and never removes the old
one, so a reloaded session's pid sits in several version directories at once.** Measured
2026-09-27 on one session: before `/reload-plugins` its pid `83726` was in `0.61.1/` alone
(mtime 18:13); after, it was in **both** `0.61.1/` (18:13) and `0.62.4/` (20:15), with `0.62.4`
installed. Multi-membership is the normal case, not an edge — the same inventory shows pid
`56704` in nine version directories. A bare `ls -d …/.in_use/"$CLAUDE_PID"` therefore prints
two or more paths after any reload and cannot be read unambiguously; `-t` (newest first) is
what makes it a probe rather than a list.

Compare the result against `installPath` in `~/.claude/plugins/installed_plugins.json`. A
version directory that is not the installed one means this session predates the install.
Measured 2026-09-27: session pid `83726`, `procStart` `16:13:06Z`, was recorded in
`0.61.1/.in_use/83726` while the install read `0.62.1` — the plugin moved four versions inside
that one session, and nothing in the session said so. **The same session's `/reload-plugins`
then moved that entry to `0.62.4`, so the probe reports recovery as well as staleness** — which
is the property that lets this section's clause promise a lever at all.

**The lever is `/reload-plugins`.** It reloads plugins, skills
(including every `commands/` entry), agents, hooks, plugin MCP servers and plugin LSP servers,
and it re-reads plugins from disk, so it also switches to a new version's cache path. The vault's
*a Claude Code guide* owns the per-artifact-class lever table; this section
names the lever and points at that table rather than copying it.

⚠️ **That is how a session picks a new version up — not what a manager hands the operator.**
When a manager needs *another* session to load a new plugin version, the default route is
**`/supervisor:restart <sid>`**: a script the manager runs itself, and the restarted session
loads the installed version. A restart is also the remedy when a reloaded body still cites the
old version path. `/reload-plugins` is a harness slash command a manager may not pull by policy —
`commands/steps/readings.md` reserves the `--reload` lever to the operator because it is
production-touching on live sessions — so a manager offers it **only** when the target has no
addressable session: no live record in `claude-wrapper liveness-oracle --list --json` for the id
`/supervisor:restart <sid>` would take. Such a card says so. A card offering `/reload-plugins`
for an addressable session spends the operator's attention on a route the manager could have
taken itself.

**The fleet reading is `claude-wrapper plugin-version-census` — the probe above answers "am I
stale", this answers "who is".** It takes the live sessions from `claude-wrapper liveness-oracle --list
--json` (never from the cache — see the trap below), resolves each pid's **newest** `.in_use`
marker, and prints one header plus one line per stale session, each carrying the jump target
resolved through the tty join:

```
installed: 0.114.1 · live: 44 · stale: 21 · unknown: 0
  65d26b6c  loaded 0.114.0  Attention Manager  /supervisor:jump 3
```

⚠️ **The header carries a fourth segment, `· unknown: N`, whenever any live session has no
marker** — the normal headless-worker / cluster-worker case, and the bucket a caller must not
fold into `stale`. It is omitted only when it is zero. `installed: unknown` is a second kind of
`unknown`: with no baseline to compare against, every row reads `unknown` rather than `current`,
so an unreadable `installed_plugins.json` never prints as a clean `stale: 0` fleet.

`--json` emits the same rows for a caller that renders its own table. **`--reload` is the
lever**: it types `/reload-plugins` into each stale session's pane without activating it, gated on
a composer that is **empty**, and confirms the reload by **the newest marker for that pid moving**.
⚠️ Never by the pre-reload version directory's mtime: a reload writes the new entry into the
*installed* version's directory and leaves the old one alone, so watching the old path can
never fire and would report every successful reload as unconfirmed. Never by the pane's echo
either, which is identical whether the session was idle at its prompt or mid-turn.

⚠️ **"Empty" includes the TUI's placeholder hint, and that is not the same test
`server/tab.mjs:isReady()` makes.** An idle Claude Code composer reads
`❯\xa0\x1b[0;2mTry "…"` — the hint is drawn **dim** (SGR attribute 2) and nobody typed it.
`isReady()` refuses it, correctly for its own job: it gates a **spawn**, where the TUI may
still be painting and a submit sent into that phase is swallowed (measured 2026-09-20).
Applied to this lever, whose whole purpose is a **long-idle** session, that rule refuses
every session it exists to reach — measured 2026-10-07, all 38 stale sessions returned
`composer not empty`. The census accepts a composer whose remainder is empty **or** dim, so
text somebody typed is still refused (2026-10-05: `❯ draft ok` parked 3h22m) while the
placeholder is not. The readiness read is `get-text --escapes` for exactly this reason.

⚠️ **The marker count is not the session count.** A reload writes a new `.in_use/<pid>` entry
and never removes the old one, so counting markers over the cache reads **17 versions / 81
markers** against a fleet of **44 sessions / 8 versions** (measured 2026-10-07) — a five-fold
overstatement, in the direction that looks like more evidence. The reading is the newest
marker per live pid, which is the same `-t` rule the per-session probe uses.

⚠️ **The lever reaches TAB sessions only.** A headless worker is an in-process `query()` and a
cluster worker runs in a pod, so neither necessarily holds a local marker or a pane; a session
with no resolvable pane is reported as such per row rather than skipped. Measured 2026-10-07:
`boss` runs on a tty no wezterm pane owns and is the standing example.

⚠️ **A peer message is not a lever — measured 2026-10-07.** A cross-session `SendMessage`
asking a session to reload is delivered and **cannot be acted on**: `/reload-plugins` is a
built-in CLI command, not a Skill, so the recipient has no tool for it and says so; the marker
did not move. `wezterm cli send-text` into the pane is the mechanism that works, and it is what
`--reload` uses.

⚠️ **Two probes that do not discriminate — both measured 2026-09-27.** The **skill listing**
cannot tell a stale session from a current one: command frontmatter descriptions are routinely
unchanged between releases, and all 21 of this plugin's commands were byte-identical across
three consecutive versions (`diff -rq` over `commands/` and `docs/` → no differences). And the
**MCP server** is a different artifact class from `commands/*.md`, so probing it says nothing
about the command body. ⚠️ **It is also no longer this plugin's `server/` checkout** — the live
MCP tool is the Go `claude-wrapper` binary on `127.0.0.1:18090`, so a probe of the JS server
answers about a program no session binds (see § The MCP server binary).

**This section is the single statement of the rule.** `docs/session-tiers.md` and the vault's
*a Claude Code plugin guide* point here; neither restates it.

## The MCP server binary

The plugin-version question above is about `commands/*.md`. This is a second, independent one:
**does the binary serving the MCP port match a released tag of its own repo?**

The server is `/opt/homebrew/bin/claude-wrapper` (the Homebrew cask's symlink — never a
hand-built copy in `~/.local/bin`, which sits ahead of Homebrew on PATH and silently shadows
it), listening on `127.0.0.1:18090`. Every
policy decision a session makes comes from it, and nothing checked whether it matched a
release: measured 2026-11-20 it ran `v0.45.2-0.20261120032107-c84c80e5ee16` — a Go
**pseudo-version**, i.e. built from a commit carrying no release tag — while
`bborbe/claude-wrapper` had released **`v0.48.0`** that morning. Three releases behind, and a
pseudo-version is by definition not any release at all.

**The binary is resolved from the port it listens on, never from a config path.** The MCP entry
in `~/.claude/mcp-*.json` is `{"type": "http", "url": "http://127.0.0.1:18090/supervisor/mcp"}`
— a URL, not a command, so the config names no program. The chain is `lsof -nP
-iTCP:18090 -sTCP:LISTEN` → pid → `ps -o comm= -p <pid>` → `go version -m <path>`, and the
reading compares that build's module version against `gh -R bborbe/claude-wrapper release list`.
A probe reading `git describe` in a checkout answers what the *tree* says and never touches what
the *process* loaded.

**`claude-wrapper mcp-version-gap` is the probe.** Three states, never two — `agreement` (gap `0`,
the tag named), `divergent` (both versions quoted, the gap counted from the release list), and
`unread` (a failed `lsof` / `go` / `gh`, with its reason). Exit `0` / `1` / `2` follow the state.

```
MCP SERVER VERSION: divergent
  binary:   /opt/homebrew/bin/claude-wrapper (pid 13094, port 18090)
  running:  v0.45.2-0.20261120032107-c84c80e5ee16 (pseudo-version, commit c84c80e5ee16)
  released: v0.48.0
  gap:      3 release(s) behind
```

⚠️ **A probe that always reports divergence fails exactly as one that always reports
agreement.** `--running-version` and `--released-tag` feed either side, so the agreement branch
is provable without pinning a tag in the tree live sessions execute; every override is recorded
under `overrides` so a fed value is never read as a measured one.

⚠️ **`unread` is never folded into either verdict.** Agreement from a probe that could not read
its own reference, and divergence claimed from a read that did not happen, are the two silent
directions this instrument exists to close.

**Wiring:** `claude-wrapper round-readings` carries the reading into the round's readings document
under `mcp_server` (so the receipt names it), and `commands/steps/round-readings.md` step 3
prints the `--line` form on every tick and posts one `ack` card on a divergence. The card is
deduped **fleet-wide** on the version pair — the probe passes a fixed `--producer-id`, so every
manager tier that takes the round (goal-drive, topic-drive, fleet-drive) resolves to the same
store key and one divergence is one card rather than one per ticker.

## Spawn a worker

**This section documents `/supervisor:open`'s internals — the spawn shape it produces, and the mechanics every spawn site shares — not a parallel path to use instead of it.** The rule for when a manager dispatches through `/supervisor:open` rather than a bare spawn is stated once, in `docs/session-tiers.md` § The manager boundary; what follows is what that command does under the hood, so read it to understand or debug a spawn.

**Subject precondition — a loop arms only a subject at `phase: execution`.** This is the **subject-level** counterpart to the task-level readiness below: the task is ready, but the goal or topic it belongs to has not passed its own gate. The rule, its refusal shape and its stand-down requirement have a single home in `docs/subject-resolution.md` § The phase precondition — read it there; it is not restated here.

**Readiness precondition — author and score the task before any spawn, or the worker's own gate parks.** A task the manager hand-writes usually ships without `# Tasks` and `# Definition of Done`, so the worker's own `plan-task` gate stops and asks the operator to supply the decomposition — inside the worker's pane, as a multi-question wizard that cannot safely be relayed. Measured 2026-09-19: three hand-written task files produced **three 3-question wizards**, nine operator decisions, none of which needed the repo open. So, before spawning:

1. **Author the task through `/vault-cli:create-task`, passing `--docs-only` or `--code`** — the route you already know, and passing it is what stops `create-task` asking. The wrapper dispatches the `task-creator` agent, which emits exactly the sections `plan-task` needs: `# Success Criteria`, `# Definition of Done`, `# Tasks`.
2. **Score it with the `task-auditor` agent** (`vault-cli:task-auditor`) — **and let the readiness ladder decide the row.** A manager gate looser than the worker's gate is decorative: an 8/10 task clears the manager and still parks the worker's `plan-task`.

   **The readiness ladder — these four branches are the rule, and this block is their single home.** Operator ruling 2026-10-01, verbatim: *"is not about 8/10 9/10 or 10/10 ... if approve is not perfect we should try to improve it ... and after we improved it we should start it even at 7/10. >= 9/10 => approve and open directly; < 9/10 => try to improve; >= 7/10 => allow to approve and open after improvement"*

   ⚠️ **Every branch below is conditional on ZERO hard-gate failures — the score decides *which* branch, the hard gates decide *whether the ladder runs at all*.** An audit returning any hard-gate failure is **carded and held regardless of score**: a 9/10 carrying a failing hard gate does **not** open. ⚠️ **The two conditions are joint, never alternatives** — a row is measured on both, and satisfying one does not excuse the other. Zero hard-gate failures is also the repair loop's own acceptance (`agents/goal-drive.md` clause (1) step 2), so a row that keeps failing one takes the card branch however high its score climbs.

   | Post-audit score | Act |
   |---|---|
   | **any score, with ≥ 1 hard-gate failure** | post one card and hold — the ladder does not run |
   | **≥ 9**, zero hard-gate failures | open directly — no improvement pass |
   | **< 9**, zero hard-gate failures | run **one improvement pass** — the audit's named gaps fixed in the task file — then re-audit |
   | **≥ 7 after** the improvement pass | open |
   | **< 7 after** the improvement pass | post **one** board card naming the gaps, then hold |

   ⚠️ **"One improvement pass" IS the existing bounded repair loop — not a second loop, and not a new round cap.** Its rounds, its stop condition (zero hard-gate failures) and its early-stop-on-repetition rule are `agents/goal-drive.md` clause (1)'s, and the ladder changes **none** of them. What the ladder changes is only *which score opens a row*. ⚠️ **The two questions are different and must not be merged:** the loop asks *"is there more structural repair to do?"* — no, once the hard gates are clean — while the ladder asks *"may this row open?"* — not below 7 after the pass. So a row that reaches zero hard-gate failures and still scores below 7 takes the card branch, and the loop does **not** spend a round chasing the score: the measured evidence is that those rounds patch prose and converge on nothing (four audits of one unchanged row returned 6 → 7 → 8 → 8, with zero hard-gate failures at every round).

   ⚠️ **`UNFIXABLE:` is handled BY the improvement pass, not handed straight to the operator.** Operator decision 2026-10-01: when an audit reports a Success Criterion as unmeetable — it names an artifact nobody built, or a verdict no probe can evidence — the pass **rewrites that criterion into a falsifiable form, or splits it into its own follow-up task**, then re-audits; the row then opens at 7 or better like any other. The card is the **fallback**, and fires only when neither rewriting nor splitting works, or when the criterion is an operator-only decision. ⚠️ **This narrows the token's old meaning deliberately.** Before this ruling an `UNFIXABLE:` row spent no round and went to the operator verbatim; that is now the last branch rather than the first, and `agents/goal-drive.md` clause (1) step 0 is where the branch is read.

   ⚠️ **A `phase: todo` row that is not operator-flagged is untouched by the ladder.** It is refused at Gate 1 before any audit runs; the ladder never opens one and never flips one `todo → planning`. An operator-flagged `todo` row is approved (ruling 2026-11-15) and is audited like any approved row. The rule's single home is `bborbe/claude-wrapper` `docs/open-endpoint.md`.

   **A row still below 7 after its improvement pass is not held in silence — it asks the operator.** This is an **application of a ruling already in force**, not a new exception: a decision the operator must make goes on the attention board **as a card** carrying the question, why it matters, the options with a recommendation, and the jump link — the manager page's § `## What a manager does` (primary vault, `50 Knowledge Base/a knowledge-base page.md:30`, verified on disk 2026-09-27). A below-7 row is exactly such a decision: the operator can raise the task, the manager cannot. Operator ruling 2026-09-27: *"If the quality of the task is too low, it should ask the user, human, me, to help to raise this."*

   Four points, so the interaction with the ladder is stated rather than implied:

   - **What the card says when the audit returns a score** — the score *against the threshold*, in the payload: `Raise "<task>"? It scores <score>/10 after its improvement pass, against a 7/10 open threshold.` The score is always named; a card that asks for help without saying how far short the row falls makes the operator re-run the audit to find out.
   - **Which gaps it carries** — the audit's **named gaps, verbatim**, in the context field — never a paraphrase, and never a bare count. The manager does not re-summarise them: the auditor named them, and a manager's summary is a second reading of a document the operator is about to read anyway.
   - **Who re-runs the audit** — **the manager**, on a later sweep, after the operator's edit lands. Never the operator (they were asked to raise the task, not to score it) and never the worker (its `plan-task` would park on a task the manager can still repair).
   - **What the manager does if it passes only after the operator edits it** — it opens the row on the next sweep through the normal path, and closes the card as answered; the row then proceeds through steps (3)–(6) like any other. ⚠️ **The pass is re-scored, never assumed.** An operator edit is not itself a passing score: a manager that opens on the edit alone has quietly replaced the ladder with its own judgement of the edit.

   ⚠️ **One scope exception, and its home is `commands/open.md` § P3 — reference it, do not restate it here.** In `/supervisor:open --flagged`, a row the operator flagged the ladder would otherwise card is **opened** instead, with its gap bullets carried into the worker's prompt as its first step. The flag is the operator's own answer to the question the card would ask, so carding a flagged row would ask it twice — and the improvement pass still runs first, so the flagged row opens *improved* rather than raw. The ladder itself is untouched; only who it holds back in the batch changes.

   ⚠️ **The one-verb path is `/supervisor:ready <task>`.** It runs this item's audit → repair → re-audit loop against **one named task**, then acts on the verdict: it opens via `/supervisor:open`, or escalates naming the gap. It **re-surfaces** the loop in `agents/goal-drive.md` clause (1) rather than adding a second one, and it **references** this section for the bar rather than restating the number — the same single-home rule the authoritative-home block below states for all four constants. ⚠️ **It readies a task; it never approves one.** A `phase: todo` row is refused with `bborbe/claude-wrapper` `docs/open-endpoint.md`'s block *before* any audit runs, so a readying verb cannot quietly become an approval path. Cross-tier — runnable by the fleet manager and by a goal/topic manager. Its whole output is one line, and nothing else reaches the caller's context:
   ```
   READY: <task> — <before>/10 → <after>/10 — opened | escalated: <gap> | refused: not approved
   ```
3. **Check the three sections exist** before the spawn — `grep -cE '^# (Success Criteria|Definition of Done|Tasks)' <task-file>` returns **3**. A task authored through this path does, by construction; a hand-written one usually does not.
4. **Keep the split — the gate is readiness, never planning.** *Authoring* — sections, subtask decomposition, DoD, naming and SC evidence shapes — needs no repo access and belongs to the manager. *Execution planning* — which file, which mechanism, what the system actually permits — needs ground truth a manager does not have and stays with the worker. Measured counter-example 2026-09-19: a manager told a worker to "narrow the rule" on *a separate task*, and the worker found the ask-list does literal-prefix matching only and **cannot express that distinction at all**. A manager-side planning pass would have produced the same wrong plan with no wizard left to catch it.
5. **Respect the fleet-wide worker target.** New-session spawns answer to **two fleet-wide thresholds**, read from **`spawn.maxWorkerSoft`** (the SOFT cap) and **`spawn.maxWorkerHard`** (the HARD cap) in `~/.config/claude-supervisor/config.json` — **not** a per-manager budget, and **not** a per-sweep or rolling-window count. **The default is 20.** An absent soft key resolves to `DEFAULT_MAX_CONCURRENT` (20). **The hard default is 50** — an absent hard key resolves to `DEFAULT_MAX_CONCURRENT_HARD` (50). `0` on the soft key means **unlimited** and is the off switch, and it switches **both** thresholds off; `0` on the **hard** key is **refused** rather than read as unlimited, because it would remove the ceiling while the soft cap stayed in force; an explicit integer is that integer. ⚠️ **This reverses the 2026-09-27 ruling** (*"These limits are artificial and should be removed … For now there is no global limit"*), under which the key shipped unset and unset meant unlimited. The operator's design of 2026-10-01 reinstated one — *"keep a total worker limit so the laptop isn't overwhelmed. Target e.g. 20"* — so the reversal is recorded here rather than left with both statements standing: a reader who finds only the 2026-09-27 note concludes the fleet is unbounded, which is no longer true.
   ⚠️ **TWO THRESHOLDS SINCE 2026-10-04, ON THE OPERATOR'S RULING** — *"lets start with 30 = soft cap and 50 = hard cap"*. The **soft** cap is where the manager loops stop proposing and an **ordinary** spawn is refused; the **hard** cap is where **every** spawn is refused, including one the operator named by hand. **The band between them — `soft <= live <= hard - 1` — is where an operator-named priority task may still open**, so the fleet never refuses the operator's own named work for a reason the operator did not choose. This **reinstates** the fleet-wide limit the 2026-09-27 ruling removed — as a pair of thresholds rather than unbounded. ⚠️ **30/50 is the operator's CONFIGURED pair, not the shipped default** — the defaults are 20/50 above, and the two differ. This sentence deliberately names no number for that reason: the operator's ruling quotes his config, and a reader who takes it for the default has read one for the other.
   ⚠️ **THE OPERATOR-NAMED MARKER now lives in the wrapper's open endpoint — `bborbe/claude-wrapper` `docs/open-endpoint.md`.** The cap exemption is applied where the caps are, and `commands/open.md` is a thin caller that no longer checks it. For orientation only: a task carrying the operator-set `flag: true` (`flag_set_by: operator`) is operator-named, and the spawner passes `operator_named: true` for it. Never infer it — an agent-set flag is already refused at the `--flagged` selector (`commands/open.md` § Step B, which keeps that gate because it writes `approved_by: operator`), and a default of true would make the soft cap unenforceable.
   ⚠️ **MANAGERS HAVE THEIR OWN PAIR — `spawn.maxManagersSoft` (soft, default 3) / `spawn.maxManagersHard` (hard, default 5)**, operator design 2026-10-10. A `role: manager` spawn answers to it **in addition to** the worker pair; same rules (`resolveMaxManagers` / `managerLimitRefusal` in `server/spawn-mode.mjs`): soft `0` disables both, hard `0` refused, hard below soft refused, operator-named opens between soft and hard, an uncountable fleet refuses. **The count is not the spawn ledger** — managers are normally started by hand and write no ledger record — it is `fleet-board --json`'s own manager classification (the Go binary `cmd/fleet-board`, installed by `make install-fleet-board`; name resolves to a Topics/Goals page, or a manager colour — orange (goal/fleet) or pink (topic)), **Fleet Manager excluded**, read per spawn (`server/manager-sessions.mjs`). This is **not** the per-manager *spawn* cap the 2026-09-27 ruling removed; that bounded workers per manager, this bounds managers. Local spawn path only — the cluster path opens task workers, not managers. A hard-cap refusal opens with `the manager fleet is FULL` and is carded exactly like the worker one below.
   ⚠️ **AT THE HARD CAP THE REFUSAL IS CARDED, NEVER SILENT** — the open path posts an attention-board card naming the fleet-full condition, because a refusal the operator cannot see is indistinguishable from the fleet ignoring them.
   ⚠️ **ONE PAIR, ONE RESOLVER.** Both numbers come from a single `resolveMaxConcurrent` call, so the pair cannot be held apart and a soft cap above its own ceiling **refuses** rather than running. Two keys that can disagree is the defect this repo already refused once, in the paragraph below.
   ⚠️ **THE SOFT CAP IS ALSO THE TARGET the manager loops read, and that is deliberate.** The manager loops read it to decide whether to propose work (`commands/goal-loop.md` step 4): **below** it, a tick with no ready row posts ONE card naming the next most important rows to approve; **at or above** it, no manager posts a card and no manager opens a task. Two keys — a cap and a target — were considered and rejected, because they can disagree, and a fleet capped at 20 while its managers propose against 30 is a defect with no error on it. ⚠️ **That rejected pair is `cap` + `target` — two ROLES over one population — and it is NOT the soft + hard pair above, which is two THRESHOLDS.** The distinction is the point: the soft cap **is** the target, so those two roles still ride one number and cannot disagree; the hard cap adds a second number in a role nothing proposes against, so there is no second counter to drift.
   ⚠️ **The count is live WORKER SESSIONS — the spawn ledger joined to the liveness channels — and the unit is the thing to get right.** `claude-wrapper worker-sessions --count` (shell) and `server/worker-sessions.mjs` (server) count the sessions **recorded in the spawn ledger** — which is what makes a session one the supervisor opened rather than a manager or one of the operator's own — **and live**, which **two channels answer, unioned**: the **session-heartbeat endpoint** (a row with `live: true` **and** a non-empty `state`) and the **identity registry** (`~/.claude/sessions/*.json`, pid-keyed, local-only) for a local session that holds no heartbeat. ⚠️ **Both channels are needed, and the union is a correction made 2026-11-07** — the endpoint alone was the state from 2026-10-09 to then, and it is wrong in both directions. **It drops every headless local worker:** a `claude --print --input-format stream-json …` process writes a ledger record and holds a live pid but never stamps a heartbeat, so its row reads `live: false` — measured 2026-11-07, **44 live sessions counted as 10**, all 22 of the difference in this shape. **And it adds ghosts:** a `live: true` row with no `state` is a placeholder the store keeps serving after its session exited (`b3d743ea`, `source: a2a`, still stamping at age 1–3 s after the close), which made the cap read **51 against 49 real processes**. Every real stamp reports a `state`; that is the discriminator, and it is deliberately the only one — keying on `task`/`vault` too would drop a cluster worker during the seconds before it reports one. A counter that fixes one direction only trades an under-count for an over-count. The registry is pid-keyed and local-only: it sees every session holding a socket and structurally cannot see a worker with no pid of its own (a headless worker is an in-process SDK `query()`) or a cluster worker on another machine — the endpoint covers exactly those. ⚠️ **THE COUNT CAN ONLY GO UP, SO RE-READ `spawn.maxWorkerSoft` BEFORE THE FIRST SWEEP AFTER UPGRADING.** A fleet that was silently under-counting now counts the headless workers it was rendering dead, so the first tick can read **at or over** the target and print `⏸️ CONCURRENCY LIMIT` — with no error on either side, which is the same silence the under-count produced in the other direction. The number did not change; what changed is that it is now true.
   ⚠️ **`claude-wrapper live-workers` is NOT this instrument, and reading it here was the defect.** It reads the headless heartbeat store, which is stamped only for in-process workers (`mode: 'headless'`, written from the agent loop) — so it answered **0 while 11 interactive workers were live**. A target that reads 0 on a busy fleet is inert: managers always see "below target" and always propose, and the cap never binds. ⚠️ **`--count`, never `--list | wc -l`** on either script — the empty-store message goes to stdout, so line-counting answers **1** for an idle fleet, which reads as "one worker live" on a machine with none. A non-zero exit means a store could not be read: `UNKNOWN`, never `0`.
   ⚠️ **A FAILED READ FALLS BACK TO THE LAST SUCCESSFUL COUNT FOR 60 s — AND A SPAWN DELETES THAT FALLBACK.** `last-worker-count.json` (under the supervisor state dir, `$XDG_STATE_HOME/claude-supervisor`) is written by every successful count and read **only** when the live read fails; `concurrentLimitRefusal` then decides on it and labels it stale (`This decision uses the last successful count, 5 s old — the live read failed: …`). The fallback exists because refusing on a transient store failure lost spawns on 2026-10-19, so it stays — but a count written before a spawn does not include that spawn, and releasing the next spawn on it is how a burst during a store outage ran past the hard ceiling that exists to bound it. Every non-error `spawn_agent` therefore calls `invalidateCountCache` (`server/worker-sessions.mjs`), which deletes the file: a failed read after a spawn has **no** fallback and refuses, until a successful count re-establishes one that already includes the spawn. Deleting rather than bumping is deliberate — a bump races two concurrent spawns into an under-count, and an under-count is the unsafe direction. ⚠️ **The success path never reads the cache.** Both counters recount on every call, so `--count` is live even inside a burst; the cache is a failure-path fallback only, and reading it as a read-through cache is the misreading this paragraph exists to prevent.
   **The TARGET has its own instrument, and reading it is a separate act from counting.** `claude-wrapper worker-target` prints the resolved **soft** target and nothing else; `--hard` prints the **hard** cap instead; `--source` adds `default|config|env`, which is how a bare number is told from a configured one. It calls `resolveMaxConcurrent` in `server/spawn-mode.mjs` rather than restating the rule, so the numbers a manager reads and the caps the server enforces cannot drift. ⚠️ **The count has had a read command since it shipped and the target had only this section as a pointer, and that asymmetry was measured as a live failure on 2026-10-02:** a manager read `spawn.maxWorkerSoft` by hand **once**, on its pre-spawn cap check, and carried the value for two hours — so a target changed to **12** left it posting under-target cards against a remembered **18**, while its own drive leg *derived* the config from that memory rather than reading the file. A tick that skips this read is not comparing against the configured target at all. The script's own docstring is the incident's single home — read it there, never restate it here.
   **Two limits of this instrument, stated rather than hidden.** The ledger's own `status` is **not** a liveness source — measured 2026-10-01, 824 of its 1075 entries read `running` against 26 live registry sessions — so liveness must come from the two channels above and never from it. A manager is excluded by its record's `role` — `spawn_agent(role="manager")` writes a record exactly like a worker's, so presence in the ledger is not by itself proof of "worker". ⚠️ **Only an explicit `role: "manager"` excludes**: a record with no `role` (every record written before `v0.110.3`) reads as a worker, because defaulting the other way would drop every pre-field worker out of the population this cap exists to bound. Managers started by hand write no record at all.
   **Every live worker session counts — resumed or not.** ⚠️ **Until 2026-11-10 this paragraph said the opposite, and the exclusion it documented was the defect.** Both counters skipped any ledger record carrying `resumed_from`, on the reasoning that auto-resumes answer to the auto-resume gate's own 30-min crash-loop cap and that counting them would leave a sweep that revived two dead workers unable to open a new one. That reasoning inverts the cap: a resumed worker is a live process consuming exactly the load this number exists to bound, so a sweep that revives two dead workers has **added two to the fleet** and must be refused at the ceiling like any other addition. Measured 2026-11-10: the keep-alive leg resumed 34 dead workers in one round, none of them counted, and the instrument read **22 against 78 live worker sessions** — and **31 against 99** earlier the same day; every session it missed was a resume. **The crash-loop cap on the resume path is a separate control** on how many resumes a round may perform, and this rule does not touch it — it is not a reason to remove a live session from this census. ⚠️ **`role: manager` is the ONLY exclusion.** ⚠️ **The remaining asymmetry, stated in the direction that is actually true:** a resume taken through **path B** (`/supervisor:open`, the wezterm `--resume` branch) goes through no server and writes no ledger record, so it is **not** in `ledger ∩ live` and is **not** counted — this paragraph previously claimed the opposite, which is false by construction, because the count iterates ledger records. Capping the ledger-less paths (path B, `restart-worker.py --absent`, the operator's own `wezterm cli spawn`) is a **separate change** — it needs a cap check at the shell call sites, not a counter fix. `commands/goal-loop.md` § Procedure states the same cost at the site that takes the decision, and does not restate this rule. At the **soft** cap, open nothing further and print `⏸️ CONCURRENCY LIMIT: <n> running, <limit> allowed`; the remainder is picked up next sweep. At the **hard** cap nothing opens at all, and the refusal is carded rather than silent.
   ⚠️ **A CAP BOUNDS THE POPULATION; IT CANNOT BOUND THE ARRIVAL RATE, AND THAT DISTINCTION IS THE WHOLE OF `spawn.maxStartsPerMinute`.** Measured 2026-10-10: 22 sessions started in 2.8 minutes and the shared model backend went down, **with both caps in force and the fleet never full** — a population bound is structurally blind to an arrival burst, so the caps were never going to catch this. The rate is therefore a **separate key on the same config surface**, resolved through the same source order and the same refusal discipline as the caps above (`SUPERVISOR_MAX_STARTS_PER_MINUTE` → `spawn.maxStartsPerMinute` → default **4**; `0` is the off switch, as on `spawn.maxWorkerSoft`). ⚠️ **Delay is the normal path and refuse is the ceiling.** The callers are automated bulk paths — this section's own `--flagged` batch, a post-stop recovery, a manager's To-open set — so refusing a 22-row batch outright fails half of it; pacing the same starts spreads the first-turn context loads that took the backend down. Past a fixed 5-minute ceiling a start is refused rather than parked, because delay without a ceiling sheds no load. ⚠️ **It is enforced on BOTH spawn paths, and the second one is the trap.** The server enforces it in `spawnAgent` and `spawnClusterWorker`; the wezterm `--resume` branch of `commands/open.md` § 3.1 **bypasses the server entirely and writes no ledger record**, so it reaches the same pacing through the wrapper's own start-rate reservation (`pkg/spawn_limits.go` `ReserveStart`, the same `start-rate.json` state file) — never a restatement. ⚠️ The `scripts/start-rate.mjs` this paragraph used to name was deleted on 2026-11-26 with the rest of the node entry points; the pacing it described is the Go daemon's. ⚠️ **This paragraph is the rule's single home.** A call site (the § 3.1 loop, a batch loop) references it; a restated copy is a second counter a reader cannot tell from the real one.
6. **Decide the mode before you spawn — `role` decides it, and `role: agent` is `headless` always.** **The `role` → `mode` mapping and every default (missing `role`, missing `mode`, how a `role: human` row opens) has its single home in [`docs/role-mode-matrix.md`](role-mode-matrix.md)** — cite it, never restate it; this item owns the five watch-need signals, documented below as *what a task body can carry* and **no longer a mode input anywhere**. The task's own `mode:` frontmatter is the storage: a spawn site reads it and passes the argument **whenever the field carries a non-blank value** — `interactive=false` for `headless`, `interactive=true` for `interactive` — and omits it when the field is absent **or blank**. ⚠️ **A blank value is not a decision.** `vault-cli task set "<task>" mode ""` writes one, and a reader testing only for key presence would treat `""` as a declared mode it cannot pass; Step 0.6 resolves it per matrix Rule 2 before the spawn, so a blank reaching a spawn site means the upstream write was skipped — resolve it the same way as absent. ⚠️ **A non-task-anchored spawn — a bare brief with no task file — has no field to read, so it resolves its mode from `role` (matrix Rule 2) and passes the argument explicitly; it never omits.** Omission is reserved for a *task* whose `mode:` is absent or blank, and that case is resolved upstream by Step 0.6 writing the field before the spawn. A bare brief has no such step, so omitting would mean the spawn carried **no decision at all** and reported `mode_source=config` — indistinguishable in the ledger from a site that never decided. Absent, resolve `mode` from matrix Rule 2, write the field back with `vault-cli task set "<task>" mode <interactive|headless>`, and spawn accordingly — never re-derive over a value already on disk. **The question is `role`, and matrix Rule 1 answers it.** `role: human` and `role: manager` are forced `interactive` — a person needs a screen, a manager is a tab you jump to; `role: agent` is forced `headless`, whatever its body carries and whatever its `mode:` field says on disk. ⚠️ **A stale `mode: interactive` on a `role: agent` row is rewritten to `headless` and the correction printed** (`normalised mode interactive -> headless`), so the next run reads the corrected value rather than re-deriving it. ⚠️ **The five signals below are not a mode input, and that is the change** — operator ruling 2026-11-12: *"all agents should be headless … only interactive and manager should be tabs"*. A body that genuinely needs a screen — a GUI-only surface, a judgement reserved to the operator — is what matrix Rule 1 already files as `role: human`, which is now the only route to a tab for a task body.

**The five watch-need signals, and the list is exhaustive — no sixth, no `etc.`** ⚠️ **They are no longer a mode input, and the word "signal" is now historical.** Until 2026-11-12 a `role: agent` task stayed `interactive` when its body carried one of them; measured over 24 h, **24 of the 90 `role: agent` new-worker spawns opened as tabs** under that rule, every one recording `mode_source=argument` — the sites did decide, and the classifier could not separate a task that needs watching from one that merely mentions a gate. They are kept here as the vocabulary for **what a task body can carry**, which is what a reader consults before writing a body and what a spawn site reads when it reports a row:

1. **an approval step** — a step whose completion is somebody's yes: a sign-off, a go/no-go, a gate the body says to wait on;
2. **an "ask if unsure" instruction** — any wording that sends the worker to a human when it is uncertain;
3. **a live-output dependency** — the work needs someone reading what it prints while it prints it;
4. **a GUI-only surface** — a thing this session cannot drive at all;
5. **a judgement reserved to the operator** — a decision the body names as the operator's rather than the worker's.

⚠️ **Two fields are deliberately NOT signals.** `shipping: true` decides the worker's PERMISSION MODE and never its spawn mode (item 9) — a shipping row that merges on green is a fixed procedure end to end, so it carries no watch need. `flag: true` is the operator's own naming; it opens a `todo` row and says nothing about whether the work needs watching mid-flight.

**What a headless row looks like** — the task runs a fixed procedure end to end, and **every `role: agent` row is one, whatever its body carries.** ⚠️ **For `role: agent` this is now the only case, and that is the change.** ⚠️ **Recurring work that triages is not thereby `interactive`.** An inbox sweep whose body says *"flag anything ambiguous for me to decide"* is a body carrying signal (5) — and the answer is not a tab, it is a `role: human` row if the judgement really is the operator's, or a headless worker that reports and continues if it is not. ⚠️ **This paragraph previously used "an inbox sweep judging what is actionable" as an example of a row that stays `interactive`**, which no longer holds for any body. The distinction is *reserved to whom*, never *does the work involve judgement* — a worker judging its own work is what every task does. ⚠️ **A classifier that finds many headless rows is no longer evidence of mis-reading the bodies**; the text here used to say exactly that, and that inference is what this flip removed.

**The asymmetry is real and measured — and it buys two forced roles, not a floor for every agent task.** A wrongly-interactive task costs one idle tab the operator closes; a wrongly-headless one burns a whole session on gates nobody can answer (measured 2026-09-20: two workers stranded and four gates expired across three workers in ~90 minutes). The operator's own framing, 2026-09-21: *a session that needs interaction and is headless is hard to manage.* That cost is why `role: human` and `role: manager` stay forced `interactive`, and why a headless worker's spawner must serve its gates (below) — it is no longer a reason to open any `role: agent` task as a tab. ⚠️ **This paragraph previously concluded the opposite** (*"`interactive` is a **floor, not a tie-break** — *unclear* is not a category that resolves to headless"*), and that wording is recorded rather than quietly overwritten, because it is what every spawn site carried until 2026-10-22. What moved twice: 2026-10-22 made the five signals the floor; 2026-11-12 removed the floor from `role: agent` entirely, so a `role: agent` body is `headless` **including a vague one** — the protection is the forced role, not a read of the body.

⚠️ **A headless worker's two standing constraints, and both are the spawner's to carry, not the worker's.** (a) **Its gates park with the session that spawned it** — no other session can answer them, so the spawner must serve them via `await_permission` / `answer_permission`. A spawner that cannot answer a parked prompt must not open a headless worker, because the prompt will outlive it. (b) **Its turn ends at READY, and a turn end is not completion** — continue it with `spawn_agent(resume="<session-id>", interactive=false, cwd="<explicit>")`; a headless worker that has exited is neither finished nor restarted. Both constraints are why a headless worker's spawner carries obligations the tab path does not.

⚠️ **`mode: interactive` is a resumability decision as well, and this is its only home.** ⚠️ **What follows is the pre-change rationale — the defect this rule was changed to fix — so it reads in the past tense; the landed rule is the three consequences below.** The resume the auto-resume gate handed over *was* **path A** alone — `mcp__supervisor__spawn_agent(resume=…, cwd=…)` — and path A is **headless-only by construction**: its tab path launches the `cc-*` launcher without `--resume`, which is exactly what `resumeSupportError` refuses. So a task carrying `mode: interactive` was, the moment its worker was orphaned, **un-resumable by the mechanism the gate named** — every clause was satisfiable on such a task, which made it a gate that reported READY on an action it could not execute. ⚠️ **The refusal itself is unchanged and still fires:** it triggers whenever the **resolved** mode is interactive — always, once item 6 is honoured in both directions (the argument is passed as `interactive=true`), and equally under a `spawn.mode: interactive` config when the argument is omitted. Only a `spawn.mode: headless` config with the argument omitted escapes it, and that path violates the task's own declared mode — so it is not an escape. **What changed is the gate's response:** it selects **path B** for such a row instead of refusing it.

Three consequences, all binding:

- **A `mode: interactive` row is handed over like any other — on path B.** The drive leg reads `mode:` back off disk and stamps the row; the mode **selects the path**, it does not disqualify the row. Hand it over as an ordinary `To resume` row naming `mode=interactive`, and the caller runs `/supervisor:open "<task>"` itself. ⚠️ **This bullet previously read the opposite** (*"Never hand over a `To resume` row for a task whose `mode:` is `interactive`"*, reported `Not resumed` with path B as the operator's manual route) — recorded rather than quietly overwritten, because the earlier wording is what the drive leg and the runbook carried until both were changed with it.
- **Path B is chosen by the mode, and a *refused* path is still terminal.** Selecting path B because the row's `mode:` is `interactive` is the decision itself, not a fallback. What stays banned is switching paths *after* a refusal (see *A refused path is terminal*, below) — a refused path is a **second resume the gate never authorised**, never an automatic retry for a mode choice.
- **The mode decision in item 6 is unchanged by this.** `mode:` is chosen for how the worker must *run*, never for whether it can be *revived*; a task that will need resuming is not thereby `headless`. What changes is the manager's obligation: an `interactive` task's orphan is recovered on **path B**, and the manager takes that path **itself** — `/supervisor:open "<task>"`, whose resume branch *is* the wezterm `--resume` path (see the resume-path table below). It is neither path A nor the operator's to run: the escalation names the manager's own route, rather than implying an automatic headless resume exists or handing the operator a `you run:` line for a mechanical resume.

⚠️ **The clause selects the path; it does not refuse the row — and that is the landed rule, not a deferred one.** Teaching **path A** itself to carry a resume stays out of scope: it is the deferred work of its own task, and path A remains headless-only by construction. What changed is the clause's response to a mode path A cannot serve — it routes the row to **path B**, which the caller runs, instead of recognising the case and escalating it to the operator. ⚠️ **This paragraph previously presented the escalate-never-hand-over behaviour as the honest current rule** (*"the honest behaviour is for the gate to **recognise** the case and escalate, never to hand over a row that cannot run"*), and grounded itself in the ban this change rescoped — recorded rather than quietly rewritten, because a reader who finds only the earlier text concludes the opposite of what the gate now does.

⚠️ **A manager row never resumes headless, and `role:` is read before `mode:`.** Item 6 resolves the mode from `role` at Step 0.6 of the **open** path; a **resume** site that has no such step reads only `mode:`, so a topic or goal page carrying none takes the headless resume and the manager comes back with no tab, no pane and no jump link — invisible to the operator while the Vault UI still renders its card as Live. Measured 2026-11-14 on `23 Topics/Development Pipeline Throughput.md`, session `6f14c290`: four `kind=spawn` records through 2026-11-13, then a headless process with none. Every resume site therefore resolves the subject's `role:` first:

- **`role: manager`** — or the subject is a topic or goal, which is manager by construction — **path B only** (`/supervisor:open`, whose resume arm is the wezterm `--resume` route). A manager restart never takes path A (`spawn_agent(interactive=false, resume=…)`), whatever the page's `mode:` says and whether or not it carries one.
- **`role: manager` carrying an explicit `mode: headless`** — **refuse**: print `role=manager, mode=headless — refused` and take neither path. A manager page carrying `headless` is a misconfiguration, and failing loudly is what stops the invisible manager being created at all; it stays down **visibly** until the page is fixed (operator ruling 2026-11-15). Never override it to interactive, and never fall through to path A.
- **`role: agent`** — path A, as before.

7. **Decide the TARGET before you spawn — per-call, never from a config file.** The target is **where** a worker is created; it is a different question from item 6's **which way it opens**, and it is answered by a different function. Omit the `target` argument for `local` — every worker this server opened before the argument existed: a WezTerm tab, or with `interactive=false` an in-process SDK query. ⚠️ **The per-task source is the task's `target:` frontmatter, read by the CALL SITE — never by this server.** A manager spawn site reads the field and passes the value per call; an absent field means the argument is omitted, which resolves to `local`. ⚠️ **This does not weaken the per-call-only rule below — it is what keeps it true.** The field is read by the *caller* and arrives as an ordinary per-call argument, so `resolveSpawnTarget` still has **no env source and no config source**; a server-side source remains exactly what the design forbids, because one config edit would then default the whole fleet. A value the call site cannot read is passed **verbatim** and refused, never defaulted or case-normalised. ⚠️ **A vault's own default is the second call-site source, and it is not a server-side one.** `vault-cli`'s per-vault config carries `a2a_default_cluster`, holding a cluster NAME rather than a target string. A spawn site that finds no `target:` on the row reads that value and passes `target: k8s:<name>` as an ordinary per-call argument — the same shape as the per-task field, resolved one step earlier in the caller and still invisible to this server. ⚠️ **The per-vault scope is what keeps the rule true, rather than weakening it.** The forbidden source is a *fleet-wide* default, where one edit defaults every vault; a value read from the vault the row itself belongs to cannot default another vault's spawn, and `resolveSpawnTarget` still has no env source and no config source. ⚠️ **The value is a NAME, never a target** — the vault-cli writer refuses a value containing `:`, so the call site forms `k8s:<name>` itself; an unknown cluster name then refuses at the server exactly as an explicit `k8s:<unknown>` does, and never falls back to the supervisor-level `a2a.defaultCluster` or to `local`. ⚠️ **A vault that names no default is unchanged**: the call site omits the argument and the spawn resolves exactly as it did before this source existed. ⚠️ **On a `docker` / `k8s` row the argument contract changes:** `a2aSpawnArgumentRefusal` (`server/a2a-spawn.mjs`) refuses **seven** — `env`, `resume`, `policy`, `interactive`, `window_id`, `role`, `shipping` — and requires `task`. ⚠️ **`mounts` and `secrets` are NOT among the refusals — they are the sanctioned route to what `env` cannot provide.** `env` stays refused because a raw map is an ungoverned surface: nothing on this path can tell a harmless variable from a credential, and the value would travel from this server to the controller in plaintext. A declared **mount** is a host path the CONTROLLER checks against its own allowlist, and a declared **secret** is a TeamVault KEY the controller resolves itself — so the caller never holds, transmits or receives the value, and a secret's value is not expressible in the argument at all. Both are passed through unchanged to the controller's `create`; the shape is validated in `declaredCreateArguments` (`server/a2a-client.mjs`), which is what puts bytes on the wire. ⚠️ **The refusal names them** (`env is not supported with target "…"`), because a caller told only "no" reaches for a local spawn to get what a declared secret already gives. ⚠️ **`interactive` is refused whenever it is *present*, so item 6's mode carve-out does not reach this branch: a `docker` / `k8s` row never passes `interactive`, whatever its `mode:` says.** ⚠️ **A `docker` / `k8s` row is NOT resumable — on any path.** `a2aSpawnArgumentRefusal` refuses `resume` for both A2A targets, so neither path A (the headless spawn) nor path B (a local wezterm `--resume`) can reach one; the refusal is server-side, so an attempt fails loudly rather than being silently downgraded. Recovery is `send_agent_message` on the worker that already exists, or `stop_agent` + a fresh spawn. ⚠️ **This rule is stated here rather than in `commands/fleet-drive.md` because that file cannot carry it:** `fleet-drive.md` is a wakeup target under a strict 10 240-byte cap (`claude-wrapper check budget` `WAKEUP_TARGETS`) with no headroom, so the rule has its home where it can be stated in full rather than nowhere. ⚠️ **`cluster` was RETIRED 2026-10-15.** The shared long-lived `claude-interactive` pod in nuke dev was held behind the goal's own `# Non-goals` deferral (*"retirement is a follow-up once SC3 is proven"*), and SC3 was met 2026-10-14 — a per-task k3s pod carried a real vault task to done over two A2A turns on one `contextId`. `k8s` is the route to a worker in that cluster now, and `target: "cluster"` is refused like any other unknown target. ⚠️ **The target is retired, not the backend**: `server/cluster-spawn.mjs`, the `status: 'cluster'` roster value, the cluster arm of `message-channel.mjs` and `cluster-heartbeat.mjs` all remain, because workers spawned BEFORE the retirement are still running and still need their follow-up channel and their liveness stamp. ⚠️ **`docker` and `k8s` are the A2A worker-controller targets.** `docker` asks the controller for one container per task on this Mac; `k8s` for one pod per task on the **default cluster** (nuke dev unless `a2a.defaultCluster` says otherwise); and `k8s:<cluster>` (e.g. `k8s:nukedev`, `k8s:octopus-dev`) names the cluster explicitly — one controller per cluster, each with its own URL and token, and an unknown or unconfigured cluster name **REFUSES rather than defaulting**. A bare `k8s` is recorded on the row as `k8s:<the cluster it resolved to>`, so a roster read always names a cluster. Both then talk to the worker **directly over A2A**, which is a different plane from the tab and headless paths — and ⚠️ **both are PER-CALL ONLY for the reason the target always was**: `resolveSpawnTarget` has no env source and no config source, and that absence is deliberate, because a target selectable from a config file would let one edit default the whole fleet somewhere. ⚠️ **Their credentials ARE per target, and that is not tidiness.** `SUPERVISOR_A2A_URL_<TARGET>` / `SUPERVISOR_A2A_TOKEN_<TARGET>`, where `<TARGET>` is `DOCKER` or a CLUSTER name uppercased with every non-alphanumeric replaced by `_` (`octopus-dev` → `OCTOPUS_DEV`), with `"a2a.token"` refused and `a2a.url` a target-keyed map (`{"docker": …, "nukedev": …, "octopus-dev": …}`) — one address cannot serve more than one target, since the docker controller runs on the host it runs on and each k8s cluster has its own, and a bare-string `a2a.url` was REFUSED rather than read as every target because it was the shape that let a `target: "docker"` spawn create a k8s pod (measured 2026-10-14). Only the lookup KEY NAME is ever logged; the value reaches no stream. ⚠️ **Prefer the file, and not for tidiness — it is the only source that reaches a server that is already running.** An MCP server's `env` block is read by Claude Code and **cached at session start**, so a value added to it reaches no running session by any in-session route: `/mcp` Reconnect re-spawns the child from that cached definition rather than re-reading the file. Measured 2026-10-04 — a server restarted three minutes *after* an env-block write still refused with *"no service URL is set"*. A file read by the **server** at its own start has no such problem, because a Reconnect re-execs the server and the file is read again. So the env route needs a **new session**; the file route needs only a Reconnect. ⚠️ **And that caching covers `command` itself, which is the trap that costs the most time.** Repointing a server entry at a checkout and then reconnecting does **nothing** — the Reconnect re-spawns from the definition cached at session start, so the server keeps running whatever `command` it was launched with and resolves no token at all. Measured 2026-10-14: `ps` showed every supervisor still running `bun run --cwd … start` after its entry had been repointed, and the next spawn refused with *"INTERACTIVE_AUTH_TOKEN is not set"*. **A changed `command` needs a NEW session.** ⚠️ **And a leftover env value SHADOWS the file** — precedence is env-first, so a half-migrated setup with `SUPERVISOR_A2A_URL_DOCKER` still on the server entry and the same target in `a2a.url` takes the *env* value, and the file looks like it does nothing. Nothing refuses in that state, which is what makes it quiet: **remove the env entry when you move to the file.** ⚠️ **A target with no token REFUSES rather than sending an unauthenticated request** — an unconfigured supervisor and a wrong token are otherwise one indistinguishable observable. ⚠️ The A2A headers are only confidential over TLS, and a NodePort shape is plaintext on the node network.

   ⚠️ **WHICH ROWS MAY GO REMOTE — the eligibility rule, and its single home.** This is the question that comes *before* the target choice: a row is eligible for `docker` / `k8s` only if its work can run with **no vault mount, only the worker image's tools, and no local process**. A row that needs any of the following is **not** eligible:

   - **vault edits beyond frontmatter or a result, or any work needing a checkout** — ⚠️ **THIS BULLET WAS TRUE UNTIL THE `mounts` ARGUMENT LANDED, AND ITS ANSWER NOW DEPENDS ON THE TARGET.** A remote worker still has **no vault mount by default** (its write-back is Kafka-only), and `vault` / `cwd` are still **never sent** (`a2aCreateCallFor`, `server/a2a-spawn.mjs`), so the worker's working directory remains the controller's — not a vault, and not a repo checkout. What changed is that the create call now carries whatever the caller **declares**: a `mounts` entry asks the controller for a host path inside the worker, so a vault *can* be reached — but ⚠️ **on `docker` only, and only if the controller's own allowlist (`MOUNT_ALLOW`) permits the path**, and ⚠️ **on `k8s` a declared mount is REFUSED outright by the backend**, so this bullet stands unchanged there and only `secrets` is available. The caller therefore cannot answer eligibility from the target alone any more: it must know whether the controller's allowlist covers the path. ⚠️ A row that declares nothing is in exactly the position this bullet originally described.
   - **a Mac-only service, on a `k8s` row** — `host.docker.internal` does not resolve from a pod (measured in nuke dev: `host.docker.internal:8788` → `Could not resolve host`, `nslookup` → `NXDOMAIN`; cluster-name DNS fails there too). ⚠️ This does **not** disqualify `docker` — a docker worker runs on the Mac. ⚠️ Whether `host.docker.internal` resolves from **inside** a docker worker is **not yet measured**; do not claim it either way until it is.
   - **an operator-interactive tab** — `interactive` is refused whenever it is *present*, whatever the row's `mode:` says (`server/a2a-spawn.mjs:96`).
   - **a launcher-specific env or model** — `env` is refused (`server/a2a-spawn.mjs:74`), and the model route is compiled into the worker per backend.
   - **a tool the image does not carry** — measured from the image itself, never from a worker's reply (a reply can report a tool list it never ran): `bborbe/agent-claude:v0.20.1` has `git`, `python3`, `claude`, `curl`, `jq`, `node`, `bash`, `sh`, and **lacks `kubectl`, `gh`, `vault-cli`, `npm`, `kcat`**. ⚠️ **Not a `docker`-vs-`k8s` discriminator** — both targets run the one shared image, so a missing `kubectl` rules out neither and both.
   - **a per-worker permission policy** — `policy` is refused (`server/a2a-spawn.mjs:89`); a worker the controller created raises its gates against its own attention route.
   - **resuming an existing conversation** — `resume` is refused on any path (`server/a2a-spawn.mjs:81`); recovery is `send_agent_message` on the worker that exists, or `stop_agent` + a fresh spawn. ⚠️ **The procedure itself has its own home** — [`docs/orphan-recovery.md`](orphan-recovery.md) — because a bullet stating *why a row is ineligible* cannot also carry the stop/recreate steps, the repeat-create refusal, the card-ready window and the finished-vs-orphan split without becoming a second copy of a procedure this list does not own.
   - **`shipping`'s pre-allowed `git add` / `commit` / `push`** — refused (`server/a2a-spawn.mjs:114`).
   - **a local WezTerm window, or a role colour resolved from the local role map** — `window_id` (`server/a2a-spawn.mjs:102`) and `role` (`:108`) are both refused.

   ⚠️ **The rule is ADVISORY at the call site, and never a refusal by this server.** A call site that reads a disqualified `target:` on a row **prints a warning naming the disqualifier** and leaves the decision with the caller; it does not refuse, and this server neither reads the row nor refuses on this ground, because it never sees the row. That split is deliberate: eligibility is a judgement about the *work*, which the server cannot make, and a server-side refusal would leave a misclassified row with no route to a local spawn. ⚠️ **The enforcement lines live in the four call sites that carry the binding — `agents/goal-spawn-reader.md`, `commands/steps/goal-spawn.md`, `commands/open.md` and `commands/open-a2a.md` — and each cites this item rather than restating it.** ⚠️ **Four, not three: `agents/goal-spawn-reader.md` joined on 2026-11-06**, when the goal round's per-row spawn decision moved into that agent — it reads the field and returns the warning for the caller to print. ⚠️ **Three, not two: `commands/open-a2a.md` joined on 2026-10-17** and reads the field itself in its § 2.1, so this sentence's count was stale the day the file landed. `claude-wrapper check spawn-target` asserts the registered set against what the tree actually cites, so the two cannot drift apart again. A second copy of this list is the defect the single-home rule forbids.

   ⚠️ **ONE CARVE-OUT, AND IT IS A DIFFERENT KIND OF RULE: the VAULT↔CLUSTER BOUNDARY IS A SERVER REFUSAL.** `clusterAllowlistRefusal` (`server/a2a-spawn.mjs`, called from `spawnA2AWorker` once the controller has resolved) refuses an A2A spawn whose cluster is outside the spawning vault's declared allowlist, read from `~/.config/claude-supervisor/vaults.json` as `{"vaults": {"<vault>": ["<cluster>", …]}}`. The distinction is what each rule is a judgement **about**: eligibility above is a judgement about the *work* — whether this row's task can run with no vault mount, only the image's tools, and no local process — which this server cannot make, because it never sees the row, and which a server-side refusal would strand with no route to a local spawn. The cluster boundary is a statement about **who may touch what**, which this server *can* decide from the `vault` and the resolved `target` it already holds — and must, because a worker placed on the wrong side of it is a data boundary breach, not a mistake that can be retried. ⚠️ **It is checked at TWO points, because a cluster is decidable at two moments.** For an explicit `k8s:<cluster>` the cluster is already in the caller's string, so it is judged **before** the controller resolves — a forbidden pairing is refused whether or not that cluster is configured, because the resolver's own "unconfigured cluster" error would otherwise mask the boundary on exactly the pairings the rule exists to forbid. For a bare `k8s` it is judged **after** resolution, on `controller.target`: that target names no cluster until `resolveA2AControllerTarget` turns it into `k8s:<the default cluster>`, so judging the caller's string would refuse a legitimate default spawn while the cluster it will actually run on went unchecked. Either way no path reaches the controller without passing the check, and a default-sourced pairing is refused exactly like an explicit one. ⚠️ **It fails closed on every ambiguous state**: an unreadable or malformed allowlist, a vault that declares no clusters, and a spawn that names no vault all REFUSE. A guard that treats any of those as "no restriction" has a hole exactly where the boundary lives. ⚠️ **This does not create a second eligibility list** — nothing in the bullets above is enforced server-side by it; only the vault→cluster pairing is.

   ⚠️ **NO target is a `SPAWN_MODES` value, and that is the whole design rather than an omission.** `SPAWN_MODES` IS selectable from `SUPERVISOR_SPAWN_MODE` and `spawn.mode` in `~/.config/claude-supervisor/config.json`, so a value there would let one config edit default the entire fleet to it — and a non-`local` target is *"a second option, not the default"*. The target is **per-call only**: `resolveSpawnTarget` has no env source and no config source, and that absence is deliberate.

   ⚠️ **An unknown target REFUSES the spawn rather than falling back to `local`.** Falling back is the failure, not the safe answer: a worker created on this Mac when the caller asked for a container or a pod looks exactly like a working call, and where a worker was created is otherwise discovered only by noticing it. Same rule and same reason as item 6's unknown-mode refusal.

   ⚠️ **The returned session id is MINTED by the caller and is not proof the session exists.** The service's `POST /prompt` returns the session's *answer* as `text/plain` and echoes no id, because the caller supplies one (`X-Session-Id`). So a successful call shows the request was well-formed and a turn ran; it does not show which conversation ran it. The proof is the **serving pod's own log** — the `turn start id=<id>` / `turn end id=<id>` pair — and a caller that treats the response as the evidence has an unfalsifiable check.

8. **Decide the `cwd` and the vault before you spawn — neither is defaulted any more.** (A `role: human` row's launcher is the **worker chain** — [matrix Rule 4](role-mode-matrix.md), operator ruling 2026-11-20.) `spawn_agent` requires one of **`vault`** (the vault name — it resolves the worker's directory **and** that vault's `claude_script` from one value, so the two cannot disagree; this is the form to prefer) or **`cwd`** (which must resolve to a configured vault by containment, longest matching path first, so a nested vault is not shadowed by the one containing it). Passing both is allowed only when they agree.

   ⚠️ **Omitting both used to default to this server's own working directory, and that is precisely what the 2026-10-03 incident was.** A manager session called `spawn_agent` **27 times** with no `cwd`: every worker started in `~/code/claude-supervisor/server` and every one ran **Opus** instead of the vault's `cc-private-deepseek`. The launcher lookup fell back to a vault named `personal` — renamed `private-personal`, so the entry matched nothing — and then to the bare `claude` binary; and the response named neither the launcher, nor the vault, nor the model, so the caller had no way to see any of it. A wrong-cwd, wrong-model worker returned exactly what a correct one returned.

   ⚠️ **All four failures are refusals now, not fallbacks** — the same rule and the same reason as items 6 and 7: no `cwd` and no `vault`; an unknown vault; a vault with no `claude_script` (or a `cwd` whose vault has none); and a `cwd` outside every configured vault. A `cwd` and a `vault` that disagree are refused rather than one silently winning. `SUPERVISOR_CLAUDE_CMD` stays the top launcher override, because it is an explicit operator setting rather than a fallback.

   **A task may choose its own launcher; a GOAL may not.** (Managers follow a different rule — § *Which launcher a manager opens on*.) When `task` is passed, the launcher is the task's `launcher:` frontmatter, else the vault's configured **worker default** (`worker_launcher`, itself the `-deepseek` sibling of `claude_script` when unset), else the vault's `claude_script`. A bare name resolves beside the vault's own launcher; a value with `/` is used as given; neither the frontmatter value nor the configured default is validated against a launcher list, but anything other than a plain path (shell metacharacters, whitespace, a `..` segment) is **refused** — the tab path execs the value in `bash -lc`. A task whose frontmatter cannot be read — including vault-cli's exit-0 `not found` answer — is refused rather than opened on the vault default. `SUPERVISOR_CLAUDE_CMD` still overrides all of it. The response's `launcher_source` says which rule won: `task`, `worker-default`, `vault` or `override`.

   ⚠️ **A goal's `launcher:` is inert for workers, and that is the point of this rule.** A goal states how its MANAGER runs; inheriting that value here handed every task under such a goal its manager's expensive launcher — measured 2026-10-22, 12 goals in private-personal carried `launcher: cc-private-claude` and every worker beneath them ran Opus. Goal frontmatter is now read by neither the spawn path nor the resume path (`scripts/restart-worker.py` `resolve_launcher` carries the same rule), so a goal's `launcher:` value is dead weight left in place rather than rewritten. A worker that must open on a specific launcher sets it on the TASK; a vault that wants a different default sets `worker_launcher` in its vault-cli config. `vault-cli`'s `ops.ResolveTaskLauncher` still applies the older goal-inheriting rule — that path is a separate consumer and is not covered by this rule until it is changed.

   ⚠️ **The resume path answers this question in CODE, never from `commands/open.md`'s prose.** The rule is exposed as `claude-wrapper resolve-launcher`, which prints `<launcher>\t<source>\t<role>\t<chip>` from `resolve_launcher` (the open endpoint applies the same rule in code; `commands/open.md` is a thin caller of the endpoint) — the launcher AND the chip, so a `role: agent` row can no longer be resumed on whatever launcher the resuming session happened to run (measured 2026-11-07: two such rows came back as `cc-private-claude --resume … /color cyan`). The `role: human` arm is [matrix Rule 4](role-mode-matrix.md).

   ⚠️ **The spawn response reports `vault`, `launcher` and `model`**, so all three are verifiable from the reply rather than by opening a pane and reading a status line. The model comes from the launcher script's own `--model` argument, with a `${VAR}` resolved against that script's `export`; it is `null` when the script cannot be read, never a guess — a plausible wrong model would defeat the field's whole purpose.

9. **`shipping: true` is opt-in and decides the worker's PERMISSION MODE — never the target.** The field says the row's work ends in a commit, a push or a merge, so the worker must not stop on an operator-only mode switch. It is **the operator's marker, set on the row**; no call site infers it, and a row without it opens exactly as it did before. ⚠️ **It narrows the Permission Mode Precheck rule from an up-front switch to an opt-in field** — a shipping worker runs in `acceptEdits` from its first turn instead of parking mid-task on `you run: Shift+Tab to accept-edits mode`. ⚠️ **The mode travels by a different carrier on each path, and that difference is load-bearing.** A **headless** worker (the Go `claude-wrapper` daemon, `pkg/`) is **exec'd through its resolved launcher** — the task's `launcher:`, else the vault's `worker_launcher`, else its `claude_script` (`headlessLauncher` → `ExecLauncherPath`) — so it starts exactly as a tab does, with the script's `ANTHROPIC_DEFAULT_*_MODEL` exports, effort and settings. The wrapper then passes **no** `--permission-mode` and **no** `--model`: it sets `CC_PERMISSION_MODE` to the resolved mode **always** (overriding any caller value, so the launcher's own `auto` default can never replace it) and `CC_MODEL` **only** when the caller passed an explicit `model`; the generated `--mcp-config`, `--permission-prompt-tool` and the stream-json/session flags are kept, and the launcher's own `--mcp-config` is not passed again (the script brings it). The `spawn_agent` reply then carries `launcher` (the exec'd script) and `model` (the explicit model, else the launcher's own `--model`). The caller's `env` reaches the child on this path too, validated by `ValidateHeadlessEnv` (`pkg/tab.go`) in `headlessPreflightGuards`: the same shell-name and reserved-name rules as `ValidateTabEnv`, except `CC_EFFORT` is allowed — spawn_agent has no `effort` argument and the wrapper sets no `CC_EFFORT` of its own — while `CC_MODEL` and `CC_PERMISSION_MODE` stay refused so a caller cannot override the model or mode the reply reports. ⚠️ **It falls back to the bare `claude` binary** — `--permission-mode <mode>`, `--model` from the launcher's parsed `--model` (else `cc-private-deepseek`'s), the launcher's parsed `--mcp-config` — when the launcher **cannot be resolved**, is **not executable** (or not on the daemon's `PATH`), or its script **does not mention `CC_PERMISSION_MODE`**; the last two are logged as a `glog` warning naming the launcher. The `CC_PERMISSION_MODE` check exists because a launcher that ignores the variable would start the worker in its own default while every reply reports the wrapper's mode — the accepted-and-quietly-ignored class this repo refuses. A **tab** worker gets its mode from the launcher's own `--permission-mode "${CC_PERMISSION_MODE:-auto}"`: since `bborbe/scripts` v0.23.0 every `cc-*` launcher reads `CC_PERMISSION_MODE` (with `CC_MODEL` / `CC_EFFORT` beside it) and only scrubs the older `PERMISSION_MODE`, which it no longer reads. All four names are reserved (`reservedEnvNames`, `pkg/tab.go`), so a caller's `env` cannot set them. The Go daemon's tab path **refuses** `shipping: true` (it does not yet set a tab worker's mode); the paragraph below describes the deprecated JS server's tab carrier (`shippingTabEnv`), kept for its blast-radius analysis. ⚠️ **`acceptEdits` is chosen precisely because it is NOT in `POLICY_UNREACHABLE_MODES`**: it auto-accepts edits and still consults `permissions.allow` and every `PreToolUse` hook, so the operator's own `~/.claude/hooks/deny-prod-deploy.sh` still denies a prod deploy in that tab. ⚠️ **The tab path carries the MODE only — not `SHIPPING_ALLOW`, and that is its real blast radius.** On the headless path `shippingSettings` grants `git add` / `commit` / `push` explicitly; `shippingTabEnv` exports nothing but the mode. So a shipping **tab** worker's unattended command set is the **ambient `permissions.allow`**: on this operator's machine that list already carries `Bash(git add:*)`, `Bash(git commit:*)`, `Bash(git push:*)` and `Bash(gh pr merge:*)`, which is why the tab reaches its merge; on a machine whose list lacks them the worker parks on a Bash approval instead of the mode switch — the gate moves rather than disappears. Wherever the ambient list is wider than the three verbs, so is the tab worker, and `Bash(git push:*)` is effectively shell access because `git push` takes a remote helper. ⚠️ **Not available on `docker` / `k8s`** — `a2aSpawnArgumentRefusal` refuses it there, since the controller creates that worker and there is no local environment to set.

10. **`goal_loop: true` is opt-in and decides whether the worker runs under a `/goal` condition — never the target, never the mode.** The field says the row's work should continue turn after turn until a disk-verified done or an operator gate, so the worker stops needing to be nudged. It is **the operator's marker, set on the row**; no call site infers it, and a row without it opens exactly as it did before. ⚠️ **The condition is the spawn PROMPT and the work command is the second message, and that split is measured, not stylistic.** One submitted message is one command: a `/goal` with the work command behind it parses as a single goal and the command never runs — measured 2026-10-22, where the pane showed `Goal set: …` with the command folded into the condition text, then `Goal achieved`, and no work done. So a `goal_loop` row spawns with the condition alone and sends the work command afterwards — `send_agent_message` on the `spawn_agent` path, `send-text` on the wezterm one. ⚠️ **Emit the condition with `claude-wrapper goal-condition --task "<task>" --vault "<vault>"`** — it reads the task file, inlines the Success Criteria so the tool-less evaluator never needs a file read, and picks `full` / `compact` / `probe` to stay under the command's 4,000-character cap. Its stdout carries the `/goal ` prefix, so it is the spawn prompt verbatim. ⚠️ **An inlined criterion is never proof**: every form says a criterion counts only when its evidence is printed in a recent turn, and the disk probe (`Status: completed`, open-box count 0) stays in all three forms — so a criterion's text drifting out from under the goal cannot manufacture a false "met". ⚠️ **`mode: headless` and a `docker` / `k8s` target are refused by the emitter (exit 4), not merely discouraged** — for a headless worker `send_agent_message` now RESOLVES the worker's registry name and hands it back rather than delivering (the caller would have to `SendMessage` it), and the spawn path performs no such second call, so the work command would have no sender; a cluster worker has no pane to show the `⎿ Goal set:` readiness the spawn path waits on; either way the row would idle under an armed goal. The check sits in the emitter because every spawn path that carries a `goal_loop` row either runs it or refuses the row — `/supervisor:open-a2a` takes the second branch, below — and a row without the field never reaches the emitter at all. ⚠️ **On the wezterm fallback the prompt is the colour, so the goal is a second message and the work command a third** — each submitted on its own, the next only after the pane shows the previous landed (`Session color set to: <name>`, then `⎿ Goal set:`), because the measured fold happens exactly when two submissions arrive as one. ⚠️ **The `⎿ Goal set:` wait is bounded, never indefinite** — if the marker does not appear (the command is unavailable in that session, or the condition is rejected), report `⛔ goal not set — work command not sent` and stop: sending the work command anyway re-creates the fold, and waiting forever idles the row under an armed goal, which is the failure this whole item exists to remove. ⚠️ **`--first-step` text is moved onto the work command, never discarded** — the condition carries the criteria, and the first-step text rides with the work command as `<text>`, a blank line, then the work command, so a below-threshold row's gap bullets are not lost. ⚠️ **`/supervisor:open-a2a` refuses a `goal_loop` row rather than spawning it un-goaled** — that path never runs the emitter, so `commands/open-a2a.md` § Step 2 stops with `⛔ goal_loop not supported on open-a2a — use /supervisor:open` before any backend branch; a `goal_loop` row must be opened through `/supervisor:open`.

11. **Claim the task before you spawn it, and record the worker after — the claim ledger is what makes "a manager started this" a fact rather than a session's word.** When a worker slot frees, the manager claims the highest-priority **eligible** task for a goal it owns, then opens it. Eligible means `approved_at` set, `status: in_progress`, `phase: planning`, no `claude_session_id`, and no open `blocked_by`; the drive leg has already ranked the rows it hands over, so claim them in the order it reports. **The manager makes the claim, never the drive-leg sub-agent** — the record carries the manager's own session id and the payload's round id, and a sub-agent's `CLAUDE_CODE_SESSION_ID` is the sub-agent's, so a claim written from inside the leg names a session that did not claim the task. **Order: claim → spawn → start.**
    - `claude-wrapper task-claim claim --vault "<vault>" --task "<task>" --manager "<owner>" --manager-session-id "$CLAUDE_CODE_SESSION_ID" --goal "<goal>" --round "<round>"` — `claim` proves the manager is the goal's **live owner** through `claude-wrapper manager-for` (the one ownership rule) and writes the ledger entry. **It never writes the task page:** `assignee` names the operator, another person or a Kubernetes agent, so a manager's name does not belong there; which manager holds a task is read from the ledger. `<owner>` is the name `claude-wrapper manager-for --goal "<goal>" --vault "<vault>" --json` returns — the same string `claim` compares, never a hand-built `<subject> Manager`. `--round` is the `round=` token `manager-receipt --start` printed — the same id the round names its artifacts by (`commands/steps/round-dispatch.md`), never a timestamp and never a re-read of `round_started_at` — so the claim and the payload the round recorded carry one id.
    - `... task-claim start --vault "<vault>" --task "<task>" --worker-session-id "<session id>"` — after the spawn returns, so the record names the session that runs the task. A claim with no `worker_session_id` is a claimed-but-never-started row, and it fails the cohort read rather than counting as started.
    ⚠️ **A refused claim (exit 2) writes nothing — a dead manager, an unreadable fleet, or a goal owned by a different live manager.** Report the row `Held` with the refusal quoted and spawn nothing: the claim exists to record a proven owner, and an owner that cannot be proven is not one. The ledger's storage, key shape and refusal semantics have one home — `pkg/taskclaim`'s package doc; this item owns only the *when* (on the free slot, before the spawn) and *who* (the manager).

⚠️ **This block is the one authoritative home for the rule.** Every spawn site references it rather than restating it — the fleet command, the fleet runbook, and the goal-loop command all point here. It owns **nine constants**: the **readiness ladder** (item 2 above — all four of its branches, its thresholds, and the `UNFIXABLE:` handling), the **fleet-wide concurrent limit** (item 5 above), the **mode decision** (item 6 above — the `role`-forced mapping, the `mode:` field, and both headless constraints), the **target decision** (item 7 above — `local` vs `cluster`, why `cluster` is per-call only, and why the returned id is not evidence), the **cwd/vault/launcher decision** (item 8 above — why neither is defaulted, and what the response reports), the **shipping decision** (item 9 above — the opt-in marker, its two carriers, and the launcher precondition it rests on), the **goal-loop decision** (item 10 above — the opt-in marker, the prompt/second-message split, and the condition emitter), the **claim decision** (item 11 above — who claims, the claim → spawn → start order, and the refusal semantics), and the **repair dispatch** (§ *The repair dispatch* below — who repairs a `🔧 Repairable` row, and the per-round cap). Each appears once, there, and is referenced everywhere else. ⚠️ **A restated copy of any of them is not a harmless comment — it is a second counter.** The cap was restated in `commands/goal-loop.md`, `commands/goal-verify.md` and the manager runbook's Guardrail 2 until 2026-09-24: four homes for one number, which is how a single cap becomes two caps the day one home is edited and the others are not, with no error and no diff to catch it. The mode rule carried the mirror-image defect until the same day: it lived in `bborbe/claude-wrapper` `docs/open-endpoint.md` and was consumed only there, so every other spawn site silently fell through to the fleet config — measured 2026-09-23, **63 new-worker spawns in one day and 0 of them headless**, 57 sourced from `config` rather than from any decision.

**The client negotiates the A2A protocol version from the worker's Agent Card — never a constant.** Every turn, push registration and push read-back is a fresh request to the worker's own JSONRPC handler, and that handler gates on the `A2A-Version` header: a request carrying none has its client version defaulted to `"0.3"` and is refused with `-32009 … requested "0.3", served "1.0"` by any service serving 1.0 — inside a well-formed HTTP 200 envelope, so every transport-level check passes while nothing ran. `resolveA2AEndpoint` therefore returns the card's `supportedInterfaces[0].protocolVersion` beside its `url`, the worker record carries it so a follow-up turn and both push-config calls speak it without re-reading the card, and a card naming no version sends no header at all. ⚠️ **Neither a hardcoded `"1.0"` nor a hardcoded `"0.3"` is acceptable:** `a2a.Version` is a constant on the SERVER side, so a client that pins one breaks against the first peer serving another — measured 2026-10-22, when a client sending no header could not drive a worker on agent-claude v0.23.0 (a2a-go v2.7.0) at all.

**World precondition — a worker spawns only into the vault that owns its task, and a task filed in another world is refused rather than spawned.** The world is the vault. `~/vaults/private-personal` and `~/vaults/seibert-brogrammers` carry the same folder structure — `25 Tasks` / `23 Topics` / `24 Goals` — and **disjoint** access rules in their `CLAUDE.md` (measured 2026-10-08: **271** and **115** lines), so a worker running under the wrong one is not merely misconfigured — it cannot reach the resources its task needs. The reported incident was a task created and started in the wrong world, which therefore had no access to `kubectl staging`.

⚠️ **Rule 1 is a comparison, and the manager already holds both sides of it.** The task file's own path names its vault, and `spawn_agent` requires `vault` or `cwd` (item 8 above), so the spawn's vault is known before the call is made. ⚠️ **Rule 2 is not that comparison, and no artifact enumerates which resources each world gates** — deciding whether a task's work needs another world's resources is a judgement made from the task body read against the two `CLAUDE.md` access rules, so it is named here as a judgement rather than dressed as a test. Two refusals follow, both before the spawn:

1. **The spawn's vault and the task's vault must be the same.** A manager whose resolved vault differs from the vault the task file lives in **refuses the spawn and names both vaults it found in conflict** — the vault it resolved from its subject, and the vault the task file was found in. It does not spawn into its own vault, and it does not spawn into the task's vault while running under its own rules: either would put the worker under access rules that do not match its task. ⚠️ **The refusal is reported, never silent** — the row is handed back to the operator, or to a manager of the task's own vault, naming both vaults it found in conflict. A refusal with no destination leaves the task unstarted with nothing scheduled to pick it up, which is the same outcome as having no rule at all.
2. **A task whose work needs another world's resources is flagged, not spawned.** The reported case is a task filed in one vault whose work required `kubectl staging`, reachable only under the other world's `CLAUDE.md`. That task is **mis-filed**, and a mis-filed task is handed back to the operator with the resource it cannot reach named — never spawned, and never routed around. ⚠️ **There is no branch in this rule that spawns it anyway.** A rule that only says *"spawn into the owning vault"* performs exactly the spawn this case exists to prevent: it would run the worker in the owning vault and still leave it unable to reach the resource the task needs. ⚠️ **Both refusals are manager-side obligations with no mechanical gate, and that is stated rather than left implied because every neighbouring refusal in this section *is* code.** `spawn_agent`'s own refusals — an unknown vault, a vault with no `claude_script`, a `cwd` and a `vault` that disagree — are enforced in `server/spawn-cwd.mjs`, and **that resolver** never receives the task file's path, so it cannot make the comparison. ⚠️ **That is a placement fact, not an architectural impossibility, and the distinction matters to anyone who later wants to gate this mechanically.** The spawn call itself *does* hold both sides — `spawnAgent` takes the `task` and resolves the worker's `vault` in the same frame, which is why the task-binding path can stamp `claude_session_id` at all. A refusal worth having would have to move ahead of the spawn, into the function that holds both values, which is a different change to a different function. Until someone makes that change, the obligation is the manager's, exactly as the readiness ladder's is.

⚠️ **What this is not.** It is not a `world:` frontmatter field — the file's own path already answers which world a task is in, and a second source of truth would drift the moment a task moved. It is not a widening of `task_type:`, which names the *job*, nor of `target_vault:`, which records where a task's *notes* go rather than where its *worker* runs.

⚠️ **This block is this rule's one authoritative home**, by the same single-home rule the paragraph above states for the readiness block's own constants. Spawn sites reference it; none restates it.

**A — `spawn_agent` (the preferred mechanism, within `/open`).** The prompt is a spawn *argument*, so the task never goes
over keystrokes:

```
mcp__supervisor__spawn_agent(prompt="...", vault="private-personal", label="alpha", role="agent")
```

⚠️ **`interactive` is resolved from the fleet's config — omit it.** With no argument the
server resolves, highest first: `SUPERVISOR_SPAWN_MODE` → `spawn.mode` in
`~/.config/claude-supervisor/config.json` → its built-in `interactive`. **Do not pass it on
a fresh spawn.** Passing it is what made the config unreachable before 2026-09-18, when each
manager command file hardcoded `interactive=false`, so changing the fleet's mode meant
editing N instruction files and course-correcting every manager already running (measured
that morning: 3 workers killed, 7 more found under two other managers). The file is read
once at server start — restart the MCP server after editing it. The spawn response reports
`mode_source` (`argument`/`env`/`config`/`default`) when you need to know which source
decided. Pass `interactive` as a per-call override in one case only: `true` to watch one
worker's screen live — ⚠️ **and never for a `role: agent` row**, which is `headless` always
(matrix Rule 2): a worker is `role: agent` by definition, so the override reaches only a
`human` / `manager` row. `claude-wrapper check-spawn-ledger` fails on a `role: agent` +
`mode=interactive` record, so the pair is caught after the fact rather than refused at the
call boundary. ⚠️ **Local rows only** — a `docker` / `k8s` row refuses the argument
entirely (item 7 above).

⚠️ **The `mode:` case is a carve-out, not an override, and it runs in both directions — for a `human` / `manager` row.** Pass the argument whenever the task's `mode:` field is present — `interactive=false` for `headless`, `interactive=true` for `interactive` (item 6 above). ⚠️ **A `role: agent` row is not carried by this paragraph:** matrix Rule 2 forces it `headless`, so its stored value is rewritten and `interactive=false` passed whatever the field says. ⚠️ **Local rows only** — a `docker` / `k8s` row refuses `interactive` whenever it is present, so this carve-out does not reach it (item 7 above). An absent `mode:` still means *omit the argument entirely* — never *pass `interactive`* — so the config keeps deciding for every task that has not opted out, and the one-place-to-change property survives. **If this file writes the field, this file must honour it in both directions** — again for `human` / `manager` only. Passing it only for `headless` — which is what this file did until 2026-09-24 — leaves `mode: interactive` inert: a task that explicitly declared itself interactive flips to headless the moment `spawn.mode` moves, and the omitted argument reports `mode_source=config`, so a **wired spawn becomes indistinguishable from an unwired one in the ledger**. **A `mode:` honoured in one direction is the deleted mode column wearing a different hat.**

⚠️ **A headless worker is told its own mode — it never has to infer it.** The resolved mode
and its source are passed into the worker's environment as `SUPERVISOR_WORKER_MODE` and
`SUPERVISOR_WORKER_MODE_SOURCE`, so the worker reads them instead of reading the fleet
config. That matters because the config describes the **fleet, not this worker**: a per-call
`interactive: false` opens a worker headless while the file still reads `interactive`, and
before 2026-09-20 that file was the only signal a worker could reach — so every
headless-by-override worker mis-modelled itself, reported it was in an **interactive tab**,
and waited for a keystroke that could never be typed (measured 2026-09-20: two in one hour,
one ending `done`/`success` with its task file unedited). A headless worker is an in-process
SDK `query()` with no pid and no argv, so it cannot probe this for itself: the value is
handed over, never re-derived. ⚠️ The SDK's `env` option **replaces** the subprocess
environment rather than merging, so `process.env` is spread explicitly — without it the
worker loses `PATH`, `HOME` and `ANTHROPIC_BASE_URL`, the last of which stops it routing
through the router while looking like nothing at all.

⚠️ **`role` resolves BOTH the colour and the window — pass it, and prefer it over
`window_id`.** The server reads the map the WezTerm config publishes on its reconcile tick
(`~/.cache/wezterm-role-map.json`) and resolves `manager` → Managers with its chip following the
manager's kind — pink for a topic manager, orange for a goal or fleet manager (`pkg.ManagerChip`,
resolved from the label against the vault's topic/goal pages) — `agent` →
pink/Agents, `human` → Direct with its **chip taken from the vault family** — green for a
`seibert-*` vault, cyan for a `private-*` one, and the map's own chip for any other family.
The family split lives in `FAMILY_CHIPS` in `server/role-map.mjs`. **Omit it for an agent**,
which is the correct default for every task that has not declared a role.

```
mcp__supervisor__spawn_agent(prompt="...", cwd="/path", label="alpha", role="manager")
```

**A role is a WORD, and that is the whole point.** A `window_id` has to cross the MCP tool
boundary, and `window_id: 0` did not survive that crossing reliably: measured 2026-09-20 it
reached the server 4 times in 6 and silently inherited the caller's window the other times —
both failures were a run's first spawn, and no reproducible trigger was found. A role cannot
be dropped that way, and the id is looked up in-process at the moment of spawn. The CLI
itself is not implicated: `wezterm cli spawn --window-id 0` from a shell landed in window 0
six times out of six.

The spawn response reports the resolved `role` and `window_id`, so routing is **observed**
rather than inferred from wherever the tab happened to land. An explicit `window_id` still
wins when passed — reach for it only for a window the role map does not describe.

The two failure modes are deliberately different. An **unusable map degrades**: absence is
normal, since the map publishes on a reconcile tick and a headless worker has no window at
all, so the spawn proceeds on the caller's explicit window and `SUPERVISOR_WORKER_COLOR`,
with a warning logged. An **unknown role is refused**, because it is a caller mistake and a
worker opened with the wrong colour is discovered only by noticing it.

`SUPERVISOR_WORKER_COLOR` remains an explicit operator override and wins over the resolved
chip; `off` means send no colour. There is deliberately **no built-in colour default** — the
colour is a role signal, so a hardcoded one is the defect it replaced.

**Fresh start — the worker creates its own session.** Spawn with the work command as the
`prompt` argument and **no pre-minted `session_id`**:

```
mcp__supervisor__spawn_agent(prompt='/vault-cli:work-on-task "<task>"', vault="<vault>", task="<task>", label="<task>")
```

The worker runs its own planning turn, in its own pane. **Never mint the session first:**
`vault-cli task work-on "<task>" --mode headless` runs that turn inside the *caller's*
session — blocking it for minutes — and the `session_id` it returns is the value the very
next documented step consumes. Measured 2026-09-19: exit 124, an empty output file, and pids
still running after the caller had given up. With `interactive` omitted the config decides,
and on the fleet's current setting the worker lands in a real tab, so its progress is
visible.

**A fresh start needs no `session_id`; a resume cannot work without one.** A resume continues
an existing conversation, so it must name which one; a fresh start has no prior conversation
to name, and the worker mints its own. That asymmetry is why the two paths diverge below.

`policy` is headless-only, which is why a tab-producing call site never carries it.

The launcher is resolved from `vault-cli config` for the vault the worker belongs to — named by
`vault`, or found by containment from `cwd` (item 8 above): the vault's `worker_launcher`, which
itself defaults to the `-deepseek` sibling of `claude_script`, unless the `task` names its own
via `launcher:` frontmatter (also item 8). A GOAL's `launcher:` is not read — it describes the
goal's manager, and inheriting it here is the defect item 8 documents. There is
**no fallback**: an unknown vault, a vault with no `claude_script`, and a `cwd` outside every
vault are each refused. The fallback this sentence used to describe — the `personal` entry —
was a vault that no longer exists (renamed `private-personal`), so it matched nothing and the
launcher silently became the bare `claude` binary, which routes around the router, the MCP
config and the model selection. Never invoke that binary. Override with
`SUPERVISOR_CLAUDE_CMD`.

**Precondition, and it fails silently:** `supervisor` must be in the launcher's MCP config
allowlist. Launchers that pass `--strict-mcp-config` exclude plugin-provided MCP servers —
the plugin reads enabled and `claude mcp list` reports healthy while the tools are absent
from every session. If `mcp__supervisor__*` is unavailable, use path B.

**B — raw `wezterm cli spawn` (fallback, and the path for resuming a live session).**

```bash
wezterm cli spawn ${WINDOW_ID:+--window-id "$WINDOW_ID"} --cwd "<cwd>" -- env CLAUDE_CODE_ENTRYPOINT=cli bash -lc 'unset CLAUDE_CODE_MESSAGING_SOCKET CLAUDE_CODE_MESSAGING_TOKEN CLAUDE_CODE_SESSION_ID CLAUDE_CODE_CHILD_SESSION; "<claude_script>" --resume <session_id> -n "<title>" "/color '"$CHIP"'"'
```

⚠️ **The launcher runs as a CHILD, never behind `exec`.** `exec` replaces the pane's shell, so
nothing is left to `waitpid` and the session's exit status becomes unobservable by
construction: `137` is a value only the *parent* can read. Measured 2026-10-27 on this shape —
with the launcher as a child and `trap _sx EXIT` installed, `kill -9` of the child records
`rc=137`; with `exec`, the same kill leaves the trap unable to fire and the outer status is all
that survives. **A call site that re-adds `exec` silently re-opens the gap this shape exists to
close**, and nothing in the fleet would report it — the session simply leaves no record.

⚠️ **`env` carries the writer path, and that is load-bearing.** Inlining the path inside the
single-quoted `bash -lc` string cannot expand at all; pass it as an `env` assignment before
`bash`.

⚠️ **A spawned pane inherits the CALLING session's environment — that is what the `unset`
prefix is for, and it is also why `CLAUDE_CODE_ENTRYPOINT=cli` rides in the same `env` prefix.**
`wezterm cli spawn` forwards the caller's environment (measured 2026-11-12: a spawn from a `cli`
session reads `cli` back inside the pane, and the mux server carries no such variable). A
manager opened or resumed by a headless leg therefore registers its tab as `sdk-cli`: the
census charts it `invalid / headless`, since a manager cannot be headless, and
`claude-wrapper closer-gate-lint` treats it as paneless and refuses its `Shift+Tab` / `/reload-plugins`
closers. Measured 2026-11-12 on five live goal managers. This paragraph previously stated the
opposite mechanism — the mux server's environment — which is how the gap survived.

⚠️ **`--kind spawn` is a start marker, and an empty record is ambiguous without it.** The line
is written before the launcher runs. A record holding `kind=spawn` and no end line is a session
still running (or one whose writer died with it); **no record at all** is a spawn that never
installed the trap. Record path: `~/.local/state/claude-supervisor/session-exit/pane-<pane>.log`, keyed on the
pane because a resumed session is a new process in a new pane — two panes, two ends, never one
overwriting the other.

⚠️ **The `observe` call is part of the shape, and its order is load-bearing.** Start it
**before** the trap and **before** the launcher, and let it watch `$$` — the pane shell, which
outlives the launcher and dies exactly when the process group is killed. It detaches into its
own session and blocks the shell on a pipe handshake until it is there, so a group kill landing
immediately after the spawn cannot take it along.

What each writer can and cannot name — the end-kind vocabulary, the `unknown-end` inference
boundary, each writer's survival properties — is owned by `pkg/session_exit.go` and is
deliberately not restated here.

**`--cwd` is required, and a resume does not inherit it.** The session id names a
conversation, not a working directory, so `wezterm cli spawn` falls back to *wezterm's own*
working directory — `$HOME` for a server started from a home directory. Claude Code then stops
on *"Accessing workspace /Users/&lt;user&gt; — do you trust this folder?"* and registers **no pid
at all**, so a resume that worked perfectly reads as a no-op: a caller checking the registry
finds nothing and reads "did not take", a caller checking the exit code reads "took", and
neither reading names the trust dialog. The value is resolved **before** the spawn, never
guessed or defaulted — and ⚠️ **this recipe is also the path for resuming a session that is
genuinely orphaned, so the resolution rule carries an orphan branch that the registry alone
cannot serve.** The rule, its two sources and its refusal have their **single home at resume
decisions item 3 below** — ⚠️ **not "item 3" unqualified**, which in this document means the
readiness ladder above and resolves to an unrelated check; read it there rather than resolving
from the registry alone. Path A states the
same requirement for `spawn_agent`; this is its path-B twin, and the two must
not drift into two different resolution rules.

**`$WINDOW_ID` and `$CHIP` are a role-resolved PAIR**, read from the published map before
spawning (`~/.cache/wezterm-role-map.json`): `manager` → Managers with its chip following the
manager's kind — topic manager pink, goal or fleet manager orange — `agent` →
Agents / pink, `human` → Direct / cyan, with `role:` absent resolving to `agent`. ⚠️ **This
shell path does not yet apply the vault-family split** that `spawn_agent` above does — a
resumed `role: human` session in a `seibert-*` vault still comes up cyan here. Both are
role signals, so a hardcoded colour or a missing `--window-id` **is** the defect this shape
was corrected for on 2026-09-20 — the old `"/color pink"` painted a manager as a worker, and
the missing flag dropped the tab into whatever window the caller happened to occupy.
`${WINDOW_ID:+…}` keeps the flag off entirely when the map is unavailable, so the fallback
degrades to the old behaviour instead of passing an empty `--window-id`.

Two load-bearing details:

- **Keep the `unset`; its reason is NOT established.** The peer-registration explanation was
  refuted by experiment. It is harmless and cheap, so it stays — do not restate the socket
  story as its justification.
- **The colour goes in the spawn; the work command is typed afterwards.** Claude Code parses
  one submitted message as one command, and `/color` takes the *entire* trimmed argument, so
  seeding it inside a larger prompt yields `Invalid color`. Type the work command after:
  `wezterm cli send-text --pane-id <N> --no-paste $'<work command>\r'`. The trailing `\r` is
  load-bearing; a bare `\n` leaves the text unsubmitted.

⚠️ **Typing is legitimate only into a pane this recipe just spawned, while it is still idle.**
Answering another session's operator gate by `send-text` is forbidden. Typing into a pane
showing `Enter to select` turns any keystroke into a menu selection.

**Why A is preferred over B:** A removes the typed *task*; B only hardens the typist. **B is a
fallback, never the default** — it types into a pane, and it has **no target at
all for a headless worker**. Reach for it only where A cannot do the job: a resume of a session
whose liveness cannot be determined, or a resume where headless is not permitted for the phase.
`send_agent_message` is not an alternative channel **for a tab worker** — it types one message into
the pane without taking focus, which delivers to a session that is already running and resumes
nothing. ⚠️ **It IS the channel for a cluster worker**, and that case is different in kind:
a cluster worker has no pane, so the tool posts one more turn on that worker's **existing session
id** and blocks until the pod answers — no focus is taken and no keystroke is involved. Two limits on
A: it can only supervise sessions **it created**, and `spawn_agent({resume})` refuses a
session that is still live. Measured 2026-09-18: a call site that omitted the follow-up
`send-text` left a worker (BRO-21462, spawned 09:03) idle for 16 min while its task file
stayed untouched.

⚠️ **The `resume` refusal is a property of `mcp__supervisor__spawn_agent`, not of the
platform.** `resumeSupportError` (`server/tab.mjs`) rejects `resume` alongside
`interactive:true` because the *tool's* tab path launches the `cc-*` launcher without handing
it `--resume` — the flag would be dropped and you would get a fresh conversation while
believing you were continuing one. Path B hands `--resume` to the launcher directly, so it is
**interactive and resuming at once**. Read the refusal as *"this tool's tab path cannot carry
a resume"*, never as *"a resume cannot be interactive"*.

**Resume takes two independent decisions — first the path, then the drive.** The row's declared
`mode:` picks the path first, and liveness then decides only among the rows path A can serve;
*why the session died* picks whether anything drives the resumed pane. They do not
substitute for one another.

**1 — Path, by the row's declared `mode:` first, then by liveness.** ⚠️ **The mode is read first because it can force the path on its own** — a task carrying `mode: interactive` takes **B** whatever its liveness reads, since path A refuses `resume` alongside an interactive resolution by construction. Liveness then decides only among the rows A can actually serve.

| Resuming… | Path | Why |
|---|---|---|
| a task declared **`mode: interactive`** | **B** — `/supervisor:open "<task>"`, the wezterm `--resume` branch | Path A is headless-only and **refuses** `resume` + `interactive:true` rather than silently downgrading it, so on such a row A is not a path at all. `mode:` is chosen for how the worker must *run*, and a tab is what it asks for |
| a session **proven dead** whose mode is `headless` or absent | **A**, `interactive=false, resume="<id>"` — or **B** where headless is not permitted (below) | A is headless, so prompts park for the manager. On A, `resume` **requires** `interactive:false` — the pair is refused there, not silently downgraded |
| a session whose liveness **cannot be determined** | **B** — the raw `wezterm cli spawn` recipe above, which hands `--resume` to the launcher directly | A refuses an unverifiable resume by design |

⚠️ **B is the manager's own path, not the operator's.** The manager runs `/supervisor:open "<task>"` itself; handing the operator a `you run:` line for a mechanical resume is the defect the `mode:` row above closes (`commands/goal-loop.md` § Procedure, the `To resume` bullet, is the call site). ⚠️ **And a path-B resume writes no ledger row, so that worker is NOT counted against the fleet cap** — item 5 above owns that rule and is not restated here.

⚠️ **Where headless is not permitted, the proven-dead row moves to B.** Some phases forbid
headless fleet-wide — the operator's standing constraint during manager-system development:
*"we are currently not running headless ever because we are in the development of the manager
system."* That constraint is **phase-scoped, not permanent**; do not delete path A on account
of it. Under it a proven-dead session resumes via **B**, exactly as an indeterminate one does.
The row's preference for A is a preference, not a requirement, and it is the only row affected.

⚠️ **A refused path is terminal — never fall back to the other one.** If the chosen path's spawn
is refused, the resume did not happen: report the refusal and stop. Falling back from B to A (or
A to B) is not a retry — it is a **second resume the gate never authorised**, and it opens a
worker on a path the gate rejected, under a stamp that now records a resume that never took.
The refusal is the safe direction and it is the design: path A already refuses `resume` +
`interactive:true` rather than silently downgrading it, and a refused resume costs one sweep
where a wrong-path spawn corrupts a conversation.

**2 — Drive, by cause of death:**

| The session died… | Then |
|---|---|
| **mid-work** | the resumed pane lands at an empty composer with nothing driving it — **deliver the work**: as the `prompt` argument on A, or typed after the colour on B |
| **holding a human gate** | **drive nothing.** The pane comes up holding its own unanswered gate; idling there is the *correct* state |

⚠️ **A resume onto an unanswered operator gate must never be driven.** The two cases are
indistinguishable from the session id alone — read the transcript tail before choosing. The
error is not symmetric: an undriven mid-work resume wastes a session, a driven gate-death
resume **answers a question on the operator's behalf**.

**The discriminator is the transcript tail, and the pane then vetoes.** The tail decides the
branch: its last `👤 You:` line classifies, and a closer that is absent, `nothing`, or a parked
`later (on …)` means **mid-work** — nothing is waiting on a human. Only a real `pick` /
`approve:` / `you run:` / `review:` line is **gate-held**.

⚠️ **There is no third branch for the restart-request death, and none is needed.** The
2026-09-20 case — a session that died holding a gate that was its own restart request,
satisfied by the restart itself — lands in **mid-work** by construction: a harness
`restart Claude Code` gate is not a `👤 You:` line, so the tail reads as "nothing waiting". Do
not add a restart-detection heuristic to catch it; the classifier already agrees.

⚠️ **The pane text vetoes the tail, and the veto wins.** Read the resumed pane before typing
anything. A selection modal (`Enter to select`) or a non-empty composer means **type
nothing** — a keystroke into a modal selects a menu option, and a resume landing on one is
exactly the state the 2026-09-20 run misread as a live gate. The signals can disagree: the
tail is what the session *wrote*, the pane is what it is *holding*. Report the veto and hand
over the pane instead of answering for it.

Both halves are implemented in `scripts/restart-precheck.py` (its `classification:` line),
with the orchestration in `/supervisor:restart` (`commands/restart.md`) — the one verb that
restarts a worker **or a manager**, resuming it in its own role colour, and this classifier
decides only whether anything is typed afterwards. Do not restate the classifier
elsewhere — two copies of a transcript-tail read drift silently, because both keep returning a
string.

**3 — `cwd` (or `vault`) is not inherited on a resume — pass it explicitly.**

`spawn_agent(resume="<id>", interactive=false, vault="<vault>")`. The resumed session starts in
the directory you name, **not** the directory the original session ran in: the session id names
a conversation, not a working directory, and nothing carries the old one across. A resume that
names **neither** `cwd` nor `vault` is **refused** (item 8), not defaulted — so a worker
resumed to finish repo work can no longer silently start somewhere else and send its first file
operation to the wrong tree, but a caller who never had the directory still has to go and find
it.

**Where that directory comes from — and the orphan branch without which the rule can never
fire for its own case.** ⚠️ **This is the rule's single home, and its citable name is "resume decisions item 3"** — the resume list below, never the readiness ladder above, whose own item 3 is an unrelated check. The path-B recipe above,
`commands/open.md` § 3.1 and `agents/goal-drive.md` step 3's `To resume` hand-over all
point here rather than naming a source of their own.

Resolve the value **before** the spawn, from whichever of the two sources applies to the
session. ⚠️ **They are a partition, not a search — never try source 2 because source 1 came back
empty.** Which one applies is decided by whether the session still has a registry record — the
registry is pid-keyed while a resume knows only the session id, so the join is a scan of
`~/.claude/sessions/*.json` for the record whose `sessionId` matches, which is the read
`scripts/session-identity.py` provides — and that is settled before either is read; a record
that exists without a `cwd` is a refusal (below), never a cue to fall through:

1. **The session registry** — `~/.claude/sessions/<pid>.json`, its `cwd` field. The source for a
   session that still has a record.
2. **The session's transcript** — `find ~/.claude/projects -name "<session-id>.jsonl"`, then the
   **first** entry carrying a `cwd`. The source for a session with **no registry record at
   all**.

⚠️ **Source 2 is not a convenience — without it the rule can never be used for the case it
exists for.** A registry entry is **deleted when its session exits** — this repo's `CLAUDE.md`
registry table states it for the `~/.claude/sessions/<pid>.json` row, and `scripts/who-needs-me.py`
restate it — so a **genuinely orphaned** session has no
record *by construction*. The auto-resume gate's own liveness clause reads *no live id on any id*
(`agents/goal-drive.md`, step 3). A rule naming only the registry therefore demands, from
an orphan, the one field the orphan cannot have.

⚠️ **The transcript's first `cwd`, never its last, and never the project-directory name.**
Measured 2026-10-10 on this host: the first cwd-carrying entry equals the registry's `cwd` for
**38 of 40** live sessions — of the two exceptions, one is a symlink alias of the same directory
(`Personal` → `private-personal`) and the other is a genuine difference (registry
`private-starcitizen` against a transcript `Gaming`, the transcript recording the **launch**
directory where the registry had since moved). The **last** entry differs from the registry for
**21 of 39**, because it records where the session had `cd`'d to — several of those landing
outside every configured vault (`/private/tmp`, a `workspaces/` worktree) that item 8 refuses.
The **project-directory name** is a lossy re-encoding of a value the transcript stores verbatim
one level down: `-` is both its separator and a legal path character, and it can carry a
symlink alias — `-Users-…-Personal` for a session whose registry `cwd` is `private-personal`.

⚠️ **The refusal rule, corrected — it guards a cwd-less record, not a missing one.** A session
whose registry record **exists but carries no `cwd`** is refused rather than resumed into the
wrong tree. A session with **no record** is **not** a refusal: it selects source 2. If neither
source yields a `cwd`, refuse. Item 8's containment check still applies to whatever value you
resolve, so a path outside every configured vault is refused however it was found.

⚠️ **A `kill -9` fits neither source cleanly, and it is not a third one.** A record left behind
by a `kill -9` reads **LIVE**, because its pid is recycled, so the auto-resume gate withholds the
row rather than resuming it. That residue is
[[A Substring-Matched Liveness Probe Reports a Dead Session as Live]]'s defect, not this rule's,
and it must not be read as a source.

⚠️ **A cluster worker is out of this rule's reach, and that is stated rather than implied.** Its
transcript is not on this host, and the registry cannot hold a cluster worker either — so
neither source covers it. Say so rather than guessing a cwd for one.

**Confirming a headless spawn took — and what to read instead of `.status` — is owned by
§ A headless worker exits at turn end.** Do not restate it here: a restated copy is what let
four surfaces prescribe the same wrong field.

### The repair dispatch — who acts on a `🔧 Repairable` row

`agents/goal-drive.md` clause (1) classifies every non-terminal row in the caller's tracked set and returns exactly one verdict per row. `🔧 Repairable` is one of them: it names a row below the readiness ladder whose task file needs a **structural repair** before it can clear. ⚠️ **The leg cannot perform that repair, and this is deliberate rather than a gap** — it holds no `Edit` and no `Write`, and its `Task` tool is restricted by its own `<constraints>` to the read-only `task-auditor`. Clause (1) states the split outright (*"The write is the caller's"*), and `bborbe/claude-wrapper` `docs/open-endpoint.md`–P3 says the same of the improvement pass.

**The repair actor is the caller — the session that dispatched the leg.** Two sites carry it, and no others:

| Site | Path | When |
|---|---|---|
| `commands/goal-loop.md` step 4's `Act:` block | the loop | once per tick |
| `commands/goal-drive.md` step 7 | by hand | in the same step that already executes the leg's `To open` rows |

Each runs `/supervisor:ready "<task>"` **once per *selected* `repairable` row**, bounded to the round's `repairable` set and **capped at `REPAIR_MAX_PER_ROUND` = 3 rows per round**.

⚠️ **A cap over an unordered set starves its tail, so the selection order is part of the rule: score ascending.** On this change's own measured basis — **12 `repairable` rows, five of them at score 6, against a cap of 3** — an unranked set would dispatch the same three 6s on every round and never reach the 7s or the 8s, reproducing for the tail the exact *"a verdict set that no one acts on"* defect this section exists to close. **Order the round's `repairable` rows by score ascending — worst structural gap first — and take the first `N`.** This is clause (7)'s third rank (*"the rest, by score"*) applied to an act rather than a card, and the ordering is what makes the tail advance: a row repaired past the ladder **leaves the set**, so the next round's window moves down the ranking. Rows beyond the window are printed `left for the next round (cap <n>)` — never silently dropped, because a silent cap is indistinguishable from a set that was fully processed.

⚠️ **The residual, named rather than hidden: a row that cannot be repaired keeps its low score and therefore keeps its slot.** The bound on it is clause (1)'s own escalation — a row that survives the loop without clearing is carded and held — but nothing today stops the caller re-dispatching that row on the next round, because the verdicts cache records a row's `content_key` and its verdict, not *when it was last dispatched*. Closing that properly needs a per-row dispatch cursor (or a rotation offset) in the manager-predispatch store; until it exists, a permanently-`repairable` row can hold one of the cap's slots. ⚠️ **That is a known, filed gap — not a claim that the cap is starvation-proof.**

⚠️ **The cap is bounded by the fleet's remaining capacity too, not by 3 alone.** `/supervisor:ready` can **open, and therefore spawn** — `commands/ready.md` step 4 hands to `/supervisor:open`. So a tick dispatches **`min(REPAIR_MAX_PER_ROUND, target − live)`** repairs, reading `live` with **`claude-wrapper worker-sessions --count`** and `target` with **`claude-wrapper worker-target`** — the instruments item 5 names — never from memory and never every live session. **At or above the target it dispatches zero** and prints `repairs held: at target (<live>/<target>)` — the same discipline the under-target branch carries, so a suppressed tick never renders like one that found nothing.

⚠️ **The dispatch has two consequences, and only one of them is bounded above — name the other.** `/supervisor:ready` **opens** (→ spawn, bounded by the capacity line just given) **and it cards**: `commands/ready.md` step 4's second branch, and `agents/goal-drive.md` clause (1) step 2's below-bar terminal branch, both post an **attention-board card** for a row still below the ladder after the pass. So one round can emit up to the cap in cards as well as in spawns, and nothing in the loop counts the cards. ⚠️ **It is bounded per row by `task_identifier` dedup** — the below-bar card's key is the task's identifier, so a row carded on one round is not carded again on the next — which is why this is **named rather than capped**. Named, though, and not left implicit: a section that bounds the spawn side while staying silent on the card side reads as though the spawn were the only consequence, which is exactly the kind of unstated half this file's "both consequences binding" standard exists to catch.

⚠️ **Re-read `live` immediately before the repair dispatch — never once per step.** Both sites run the leg's `To open` rows first, and **each of those can spawn**, so a `live` read taken at the step's cap check is stale by exactly the `To open` count and the bound over-admits by that many rows.

⚠️ **And this caller-side bound is a courtesy, not the enforcement — say so plainly, because the misreading runs in the unsafe direction.** `spawn_agent` enforces the limit itself: `concurrentLimitError()` (`server/supervisor.mjs:741`, called on the spawn path at `:962` and the cluster path at `:828`) re-resolves `maxWorkerSoft`, re-reads the live count, and refuses **both** when `live >= limit` **and** when the count cannot be read at all. A stale or optimistic `live` here therefore degrades to a **refused open that the next sweep picks up** — never to an overrun. ⚠️ **Never describe this bound as what keeps the fleet inside its limit, and never drop the server check on the strength of it:** a reader who believes the caller bound is load-bearing may drop the re-read rather than notice the refusal already covers it.

⚠️ **The repair half itself is not restated here.** `/supervisor:ready` already runs the audit → repair → re-audit loop for one named row (`commands/ready.md`), and `agents/goal-drive.md` clause (1) owns that loop's round cap, its stop condition and its early-stop-on-repetition rule. This section owns only **who dispatches it** and **how many per round** — a second copy of the loop is the second counter the block above forbids.

⚠️ **The cap is a bound, not a budget.** Rows beyond it are reported as `left for the next round (cap <n>)` — never silently dropped, because a silent cap is indistinguishable from a set that was fully processed, and the whole defect this closes is a verdict set that no one acts on. ⚠️ **Never dispatch a `phase: todo` row:** `/supervisor:ready` refuses one at its Gate 1, and that refusal is the operator's approval boundary rather than a defect to route around.

⚠️ **Do not close this gap by giving the leg a write tool.** The split is load-bearing: the leg decides, the caller acts. A leg that could write would be a second writer on task files its own caller is editing in the same tick.

⚠️ **Measured basis — 2026-10-03, tick 60 of the `Manager Layer` topic manager.** The leg returned **12** `repairable` rows, scored and cached, and repaired none; the same 12 had been scored the tick before and the tick before that. Because the verdict is cached by `content_key`, a re-scored `repairable` row costs no further audit — so nothing in the loop ever noticed that its verdict had been acted on zero times.

### The tab name is the join — and it is made unique before the process starts

A tab worker is a separate process the supervisor does not create, so it never learns that
worker's session id the way it does for a headless one. The registry carries `name`, and the
spawn sets the tab title, so **the name is the only join back from a tab to its session id**:
`findRegisteredByName("⚙ " + label)`, polled for up to 8s after the pane opens.

A name is not unique, and `find` returns the FIRST entry matching it. A label reused while an
earlier worker still answered to it therefore resolved the new spawn to **that** worker — and
the old session's id is what went into the new worker's ledger record. So the name is derived
*before* the process starts: `uniqueTabName` suffixes `(2)`, `(3)`, … until nothing holds it,
and the poll carries the holders snapshotted before the spawn as an `exclude` set, so a name
taken in the race between that snapshot and the poll cannot be matched either.

⚠️ **A manager's tab title carries its tier.** A manager opened through `/supervisor:open` is
titled `<Subject> Goal Manager` or `<Subject> Topic Manager` (a worker's title stays the bare
subject), and the legacy `<Subject> Manager` is still accepted when matching a live entry — a
lookup that knew only the new form would open a second manager for the same subject. See
`docs/session-tiers.md` § Manager session names carry their tier.

Two consequences worth knowing when reading a roster:

- **A suffixed tab title means the base name was taken.** A worker spawned under a label
  already in use comes up as `⚙ <label> (2)`, not `⚙ <label>` — the suffix is the guard
  working, not a naming mistake.
- **`sessionId: null` on a spawn response is the honest "never registered".** The poll could
  not resolve the name to a session that did not already exist, so no ledger record is
  written for it — `writeLedger` skips a falsy id and logs `WARNING: no ledger record for
  <id>`. A spawn **can** return `sessionId: null` while still opening a working tab.

⚠️ The guard is on the **name**, not on one cause of a collision: it makes the join
unambiguous whatever produced the earlier holder, including a cause not yet identified.

## A headless worker exits at turn end — that is not "finished"

Two exits look like completion and are not. A headless worker **ends its turn on a READY
panel**, and a parked question **times out (~11 min)**, after which it exits with the question
unanswered. Neither is an error, and neither leaves a trace beyond the roster row disappearing.
**A headless worker that has exited is a parked process, not a finished one** — read it as
"waiting for a continuation", never as "done".

The continuation is a new turn, not a restart:

```
mcp__supervisor__spawn_agent(
  prompt="<the answer, or the next instruction>",
  resume="<session-id>",
  interactive=false,
  cwd="<explicit — see above>",
)
```

The prompt is a **plain user turn** — no relay prefix, no provenance wrapper. That is what
separates continuing a worker from answering one:

| The worker is… | Whose answer | Channel | Call |
|---|---|---|---|
| **still parked** on a question | the **operator's** | the permission channel | `answer_permission(agent_id, request_id, deny, message="Operator answer, via supervisor: <option>")` |
| **still parked** on a question | the **manager's own** | the permission channel | `answer_permission(agent_id, request_id, deny, message="Manager answer, via supervisor: <option>")` |
| **already exited** (timeout, or turn end) | either | a fresh turn | `spawn_agent(resume=<id>, interactive=false, cwd=<explicit>)` |

They do not substitute for one another: `answer_permission` cannot reach a process that has
exited, and `spawn_agent(resume=…)` cannot answer a question that is still parked. Decide which of the two applies from `agent_status` **plus the transcript's mtime** — never
from `agent_status` alone, because `.status` is terminal only once the turn has ended
(`num_turns: 0` beside `subtype: "success"` is the tell that it has not).

### The two prefixes are not interchangeable

A parked gate can be answered in one of two voices, and the prefix is what declares which. Both
are honoured **on an `AskUserQuestion` only** — a denial on `Bash`, `Edit` or `Write` stays a
denial whatever prefix it carries.

- **`Operator answer, via supervisor:`** makes a **provenance claim**: the operator answered this
  question, in the manager session, in the current exchange. Use it only when that is literally
  true. A manager deciding on its own under this prefix is **forging an operator answer**, which
  is why the worker-side rule is written to reject it — measured 2026-09-20, a worker that
  received a manager's own inference under the operator form returned `ANSWER=NONE` and did not
  act, correctly.
- **`Manager answer, via supervisor:`** makes **no provenance claim**. It is the manager's own
  decision, on a question the manager owns — a choice between alternatives, not a question that
  was ever the operator's to answer.

⚠️ **Neither prefix releases an irreversible or production-touching action.** Those still need
the operator's own confirmation, obtained directly. A relay launders precisely the thing that
makes such a confirmation worth having — the operator's own wording naming the target and the
command — so a manager-prefixed denial that names one must leave the gate unanswered. This is
stated as a rule rather than a preference because it is the one branch where getting it wrong is
unrecoverable.

⚠️ **Why a parked gate needs the prefix channel at all.** `resume` refuses a session that is
still running, so the fresh-turn channel reaches only an **exited** worker. A parked gate is a
live one, and before 2026-09-21 a manager had no honest way to answer it in its own voice: the
only documented prefix asserted operator provenance. See
the recorded diagnosis of that gap.

⚠️ **A worker that exited on a question timeout still holds an unanswered question.** Its exit
does not answer it. Resuming with an empty prompt, or with "continue", leaves the question
unanswered and the worker parked again at the same gate; the continuation prompt must carry the
operator's actual answer, exactly as `answer_permission` would have.

## A decision-parked worker is resumed when its wait clears — not on a clock

The keep-alive leg (`the wrapper's keep-alive tick` § 2b) resumes a **closed** headless worker
whose recorded wait has cleared. It reads two wait kinds, both from the task file:

| Kind | The read | Why it fires |
|---|---|---|
| (a) approval | `approved_at` is **later than the session's last transcript message** | the approval landed while the worker was already closed |
| (d) `blocked_by` | non-empty, every member `completed`, and the latest `completed_date` is **later than that last message** | the dependency finished after the worker last spoke |

⚠️ **Ordering, never mere presence.** Every candidate in the population carries `approved_at`,
and a completed dependency stays completed forever — so a read of the field alone resumes the
same row on every round, for as long as it stays closed. The comparison against the transcript's
last message is what makes the wait a **consumable event**: the resumed worker's first turn moves
that timestamp past the approval or the completion, and the row stops being a candidate. Measured
2026-11-12: a row resumed at 23:39:17Z took a turn at 23:50:26Z and disappeared from the next
round's candidates.

⚠️ **Kind (c) — a `defer_date` coming due — is not this leg.** `the wrapper's keep-alive tick`
§ 2 *Resume the park watches whose re-check has passed* reads it from `park-event.py due`. Kind (b),
an answered attention card, ships as its own task. Neither is re-implemented here.

⚠️ **A wake that resolves no session says which of the three facts holds.** `due` carries
`store=readable` on a real negative, `store=absent` when the store directory does not exist
(ordinary on a fresh install, worth checking the path when it persists), exits **4** with
`UNREADABLE … reason=…` when the store is present but unlistable, and tags every member
`live=yes|no|unknown` (plus `live=none` for a watch carrying no member). `live=no` is licensed
only by a probe that positively reports the id absent — an unreadable probe is `unknown`, never
`no`. A round that folds any of these into "the session died" records a live worker as abandoned;
measured 2026-11-15 on `ebd76359`, recorded dead while `claude-wrapper liveness-oracle --check` read LIVE.
`--json` carries the same verdicts as `{store, reason, due}` — never a bare list, which cannot say
whether the store was read.

⚠️ **An empty `blocked_by` is not a cleared wait**, and `hold` is not a finished dependency:
"every name is terminal" is vacuously true of an empty set, and `hold` marks a block of unknown
length. Both read as "no wait of this kind", never as "cleared".

⚠️ **Unread is a third answer.** An unreadable transcript, an unparseable `approved_at`, a
dependency with no `completed_date`, or an unresolvable `blocked_by` name is `unread` — reported,
never resumed, and never folded into "not cleared".

The counts are `decision-candidates` / `decision-resumed-a` / `decision-resumed-d` /
`decision-unread`, emitted on the leg's hand-back. ⚠️ **They are not digest keys and they are not
written to any payload file** — measured 2026-11-12, `grep -rl decision-candidates
${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/` returns nothing — so a round's decision readings are recoverable
only from the manager's hand-back message.

⚠️ **The close is not this leg's.** `scripts/reap-idle-headless.py`, on its own
`com.bborbe.idle-reaper` launchd tick, closes the process; this leg only resumes. The resume bound
is the script's own `--record` counter (three per 30 minutes), because the worker
keep-alive's verdict returns `jump` for exactly these rows and never reaches its `crash-loop` branch.


## The session roster — `claude-wrapper fleet-sessions`

`claude-wrapper fleet-sessions` prints one row per session transcript on the machine, newest
first. It is an **input** to the sweep table above, not the sweep table itself: the manager
commands join it to `ListAgents` on the session id and re-render. The roster is always every
project, with no scope to pass.

⚠️ **The Go subcommand is the caller's entry point; `scripts/fleet-sessions.py` stays in the
tree until its last library loader moves.** One Python script imports it as a module
(`who-needs-me.py`), so the file cannot be deleted while it remains —
but no caller should invoke it. The port is parity-asserted against
`testdata/cmdhelpers/fleet_sessions.json`, captured from the Python before any deletion.

```
LAST-ACTIVE  PROJECT      LIVE SESSION    WORKING ON                              SPAWN MODE  ATTRIBUTION
7h ago       another vault  ●    dfa12e37   a sample task…    headless    a sample task…
1s ago       my-vault          46647e0e   Show Spawn Mode and Fleet Attribution…  interactive Show Spawn Mode and Fleet …
```

- **Columns, in this order:** `LAST-ACTIVE · PROJECT · LIVE · SESSION · WORKING ON ·
  SPAWN MODE · ATTRIBUTION`. The first five keep their positions and widths — the manager
  commands parse `SESSION` (the join key) and `WORKING ON` by name against them, so the two
  new columns are **appended**, never interleaved.
- **`SPAWN MODE` and `ATTRIBUTION` come from the spawn ledger**, joined on the session id.
  The ledger is the only store recording the spawn edge, so without it a headless worker and
  a human tab render identically.
- **Ledger location:** the attention-controller session-ledger endpoint —
  `ATTENTION_STORE_URL`, else `http://localhost:18080` — resolved once in `server/config.mjs`
  and read through `server/session-ledger.mjs`. ⚠️ There is no longer a file store:
  `SUPERVISOR_LEDGER_DIR` and `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/sessions` were retired
  2026-10-14, when the last reader moved and the write followed it. ⚠️ Still deliberately
  **not** `SUPERVISOR_SESSIONS_DIR`, which names the live registry (`~/.claude/sessions`) — a
  different store with a different lifetime.
- **`unknown` is a value, not a blank.** A session with no ledger record was never
  *recorded*, which is a different claim from *not spawned*. Both new cells render the
  literal `unknown`; a blank would collapse the two and read as a value the ledger supplied.
- **`ATTRIBUTION` is `parent_session` + `label` when both are present**, falling back to
  whichever exists. ✅ Fixed 2026-09-22: `parent_session` now resolves to the nearest
  registered ancestor, so the column names the manager for records written since. ⚠️ The
  store's **existing** records keep `null` — measured that day at 398 of 398, and they are
  deliberately not backfilled, because a repaired edge would assert an attribution nobody
  observed at spawn time. So a label-only cell means *the manager was not recorded*, not
  *there was no manager* — and since the two vintages are indistinguishable by field alone,
  compare `spawned_at` against the release that added the ancestor walk before reading a
  `null` as a defect in the current build.
- **Two spawn counts, both labelled:** `spawned today (UTC): N` and `spawned today (local): M`.
  `spawned_at` is UTC-only, so the day boundary has two defensible readings and the view
  states which is which rather than silently picking one. They legitimately differ by the
  records straddling the boundary.
- ⚠️ **No count and no column rests on `status` / `ended_at`.** Those never close reliably
  for any mode (see the runbook's Step 7), so they are not a liveness source and are not
  read here. Every count is over `spawned_at`.
- **Retired flags stay no-ops.** `--all`, `--minutes N` and `--vault NAME` are accepted and
  ignored — the roster is always every project.

## Sweep output — the fleet table

**The frame is owned by the Fleet Manager Session runbook (per-vault) § Sweep output — the
fleet table, and this file deliberately does not restate it.** The columns, the widths, the
icons, the tree layout in the Session column, the marker line and the action lines are all
specified there; `/supervisor:fleet-loop`, `/supervisor:fleet-status` and this file point at
that one section rather than carrying a second copy. Two files each claiming to be the single
source is exactly the drift this pointer removes — measured 2026-09-24, both claimed it.

What this file still owns is the part that is about the plugin rather than the frame:

- **Build the rows with `fleet-board --json` (the Go binary, `make install-fleet-board` → `~/.local/bin/fleet-board`), render them with `claude-wrapper box-table`** —
  stdin `{"header": [...], "rows": [[...]], "widths": [...]}`, with the board's extra keys
  (`counts`, `sessions`, `residual`, `coverage_ok`) ignored by the renderer. **Never hand-draw the box.**
  ⚠️ The board **asserts its own coverage** and exits non-zero rather than printing a table
  that omits a session — one row per registry entry, plus every transcript-fresh session the
  registry carries present among the rows, plus every session row present **exactly once** in
  the drawn tree. A **residual** line reports transcript-fresh sessions the registry does
  *not* carry (a headless worker holds no registry entry at all). Never read a short table as
  a clean fleet, and never read an empty one as an empty fleet.
- **`--json` carries one entry per session under `sessions`** — `session_id`, `label`, `role`
  (`manager` / `worker` / `unmanaged`), `parent` (a session id, or `unmanaged`), `bucket`,
  `task_title` and `task_title_reason`. The tree is drawn from `parent`, so a consumer that
  needs the structure reads the document rather than parsing the glyphs.
  ⚠️ **`task_title` is how a row is matched to its task — read it before `label`.** `label`
  is the registry name; `task_title` is the title of the task the row resolved to. They
  diverge whenever a session outlives a retitle, and `--mismatches` reports exactly that set.
  A consumer that looks up a row's task by `label` finds nothing in the diverging case and
  reads the row as an unresolvable session, which is the defect that made this field exist
  (measured 2026-10-20 on `77f7ff67`).
  `task_title_reason` names why `task_title` is `null`, with **one wording per distinct
  absence** — a manager manages a subject page rather than a task, an unmanaged session has
  no task file, a worker is bound by neither a stamped title nor a task file. Never one
  shared sentence: three states read as one the moment they share a reason.
  ⚠️ **`subject` is manager-scoped** — it names the page a manager manages and is `null` on
  every worker row by design. It is emitted but is not a signal of resolution.
- **The bucket rule's single source is `scripts/fleet-board.py` itself** — its module
  docstring defines the four buckets and the precedence that makes the classification total.
  Neither this file nor the runbook restates it.
- ⚠️ **Do not type a leading glyph.** The harness already bullets assistant output with `⏺`;
  a literal copy renders doubled.
- Below the box, only the non-empty action lines: the **blocked-by-you jump list**,
  `⚠️ ORPHANED: <task> — <why>`, and `⚠️ ACTION NEEDED: <the human decision>`. **Names lead**;
  the `[ref]` and pane id are secondary. Each `jump:` target is the one-line output of
  `claude-wrapper jump-link <PANEID>` — a clickable `http://127.0.0.1:1337/jump?pane=<N>&t=…`
  link when the local fleet-jump server is configured, and the `/supervisor:jump <N>` command
  when it is not. **Never hand-write the URL**: the token lives in a 0600 file outside every
  repo, so a hand-built link is either broken or leaks it. ⚠️ **Hand over a pane id, never a
  tab id** — a tab that moves windows is renumbered, so a handed-over `--tab-id` goes dead
  (measured 2026-09-18: tabs 158/159/160 in window 0 became 163/164/165 in window 2, and
  `activate-tab --tab-id 159` failed outright while `activate-pane --pane-id 239` worked
  immediately). `/supervisor:jump` stays the executor behind the link; a raw
  `wezterm cli activate-tab` line is not a handover.

The table is the dashboard; TTS stays problem-only and voice-mode gated; the action lines
appear only when non-empty.

**The round's chat print is the one-screen `<round>.screen`, not the render.** The full
`<round>.render` (the table above plus every output-shape item) stays on disk as the archive;
the delegate writes the short form with `claude-wrapper fleet-screen --round <round>
--session <manager session id>`, and the manager prints `<round>.screen` verbatim after its
row 19 tail and never reads `<round>.render` into context. In `fleet-handback` the manager reads
only `<round>.screen` and `<round>.digest` — no other file there, no listing of the folder;
whether a round is finished or still in flight is the exit code of the `manager-receipt
--start` / `--finish` calls the round makes anyway (13 = in flight) — never call them only to
ask, neither is read-only.

## Session stamps

A task's `claude_session_id` names the session working it, and a session answers "what am I
working on" by resolving that stamp. Reading a stamp as ownership — whose task it is, and when a
foreign one blocks you — is a rule recorded separately. This section is the
multiplicity rule: how many stamps one session may carry.

- **A session may carry many stamps, but at most one on an open task.** A session that finished
  task A and moved on to task B legitimately stamps both, and the stamp on A records who did the
  work, so it is **never rewritten to clear a count**. Two *open* tasks behind one stamp are an
  ambiguous answer to the resolution question, and that is the defect.
- **Task creation never stamps.** The session that works a task stamps it, not the session that
  wrote the file. Session-connect writes a stamp only when the field is empty, so a creator's
  stamp is never replaced by the real worker's — the worker never takes ownership.
- **A manager never stamps a worker's task.** Managers route work; they do not claim it.

Measured 2026-09-25 over `25 Tasks/`: 33 stamps spanned 2+ files. Zero were manager stamps; 30
were one ended session's finished tasks in turn (permitted history); 3 were a creating session's
stamp on an open task, one of them later worked by a different session whose id the task never
took. Counting "2+ files" called all 33 defects. The rule calls none of the 30 a defect.

`claude-wrapper stamp-check <tasks_dir>` applies the rule. It exits 1 on a **violation** (one stamp on 2+
open tasks) and lists a **suspect** without failing: a stamp on one open task whose
`metrics_sessions` names other workers but not the stamp. `/supervisor:fleet-verify` check 3 reads
it. The field is read from the frontmatter block only, and an empty `claude_session_id:` is no
stamp.

## Liveness and reachability — which instrument answers which question

Four stores can each hold a different answer about one session id, and the answers are not
contradictions once each instrument's own question is fixed. Read the question before the
answer.

| Instrument | Its question | May be concluded | Must not be concluded |
|---|---|---|---|
| `claude-wrapper liveness-oracle --check <id>` | Is this session running **now**? | The liveness verdict. `LIVE` comes from the session-heartbeat endpoint — with the registry row moved aside it still answered `LIVE` (measured 2026-11-17) — the session-record store (a fresh record whose activity is not `exited`; the only live channel an interactive `cli` tab has, since the heartbeat poster skips the tab the tab record writer owns and a fresh-started tab carries no session id on its command line), and, **when that endpoint is unreadable, from the identity registry and the headless heartbeat store instead** (a union, 2026-11-18: one local process restarting used to blank the fleet for ~70 minutes). `ABSENT` is licensed by the registry and the endpoint together, which is why an expired heartbeat row or a registry entry that reads dead is required before it will say so; with the endpoint down it is licensed ONLY by a registry entry that computes death, never by a missing one. | That the session is reachable, or which task it holds. `UNKNOWN` is never `ABSENT`. |
| The identity registry, `~/.claude/sessions/<pid>.json` | Will `SendMessage` resolve this id? | That a `SendMessage` attempt will find the session. | Liveness, either way. Claude Code deletes the row on exit, and a live session's row can be removed: a *settled* worker answered `LIVE` with its row moved aside. |
| The wrapper roster, `GET 127.0.0.1:18090/api/1.0/sessions` (and `ListAgents`, joined on the id) | Which channel can carry a turn? | The deliverable channel — `controls: ["message"]` — plus `state`, `cwd` and `pending_turns`. | Liveness. It can read `starting` for a session already beating, and `starting` is not a dead session. |
| The spawn ledger, the store's `/api/1.0/session-ledger` | Who spawned this, in what mode, from where, and with what configuration? | `label`, `spawner_session_id`, `spawned_at`, `mode`, `role`, `permission_mode` (patched on every mode switch, last value wins), `allowed_tools`, `launcher`, `model`, `policy`, `vault` — a resume reads the row to start the child in its recorded configuration, and it still resolves an id whose registry row is gone. | Liveness. Its own `status` is not a liveness source. |

**Precedence.** Liveness → `--check`. Deliverable channel → the roster. `SendMessage`
addressability → the registry. Provenance → the ledger. A manager asking "is it alive" reads
`--check`; "can I reach it" reads the roster; "will `SendMessage` work" reads the registry.
No instrument is read for another's question, and a disagreement between two of them is
usually a question asked of the wrong one.

⚠️ **`UNKNOWN` is not `ABSENT`, and only `ABSENT` licenses a resume** (see the verdict table
below). `--check` answers `UNKNOWN`
while the registry holds no entry for an id (a fresh spawn) and while the endpoint holds no
heartbeat row for an id the registry does carry (the `starting` window). Both windows are
real and both were measured on 2026-11-17: a spawned worker took **90 s** to gain a registry
row and a further ~25 s to answer `LIVE`, and it was running throughout. Treating either
window as death is what makes a reaper act on a live session.

⚠️ **A 202 is a statement about the HTTP call, not about delivery.** The REST
`…/sessions/<id>/message` route answers `202 {"status":"sent"}` and is fire-and-forget by
design; `send_agent_message` writes a turn but returns no result for a headless worker.
Neither is evidence that the text reached the session — when that is the claim being made,
grep the transcript.

## Which launcher a manager opens on

A **manager** session — a topic or goal manager opened by `/supervisor:open` Step 2C, a `spawn_agent` call with `role: manager`, or a manager resumed by `/supervisor:restart` — does **not** take the worker launcher rule in § Spawn a worker item 8. Operator decision 2026-10-19: managers run on the vault's Claude launcher, so their model and effort are deliberate (`cc-private-claude` / `cc-seibert-claude` start `--model claude-opus-5-5[1m] --effort low`) rather than inheriting the vault's cheaper `-deepseek` default. Precedence:

1. the subject's own **`manager_launcher:`** frontmatter — the topic page for a topic manager;
2. the vault's configured **`manager_launcher`** from vault-cli config — reported as `manager-default`. It is itself the `-claude` sibling of `claude_script` (`cc-private-deepseek` → `cc-private-claude`, `cc-private` → `cc-private-claude`) when the key is unset, derived by vault-cli and only when that script exists;
3. the **`-claude` sibling** of the vault's `claude_script`, **when that script exists** beside it — the compatibility rung, reported as `claude-sibling`, for a vault-cli too old to emit the key;
4. the vault's `claude_script` unchanged.

`manager_launcher:` takes the same shape check as `launcher:` (plain script name or path; a bare name resolves beside the vault launcher; anything else is refused), and so does the configured default. `SUPERVISOR_CLAUDE_CMD` still overrides everything on the `spawn_agent` path, and `SUPERVISOR_LAUNCHER` on the restart path. `spawn_agent` reads no subject page, so it applies rules 2–4 only; `launcher_source` reports `manager-default`, `claude-sibling` or `vault`. ⚠️ **Rungs 2 and 3 report different sources on purpose** — "the config decided this" and "a naming convention decided this" must not look alike in a spawn response, and dropping rung 3 would silently move every manager in a vault whose installed vault-cli predates the key onto the cheaper worker launcher. Implementations: `resolveManagerLauncher` in `server/spawn-cwd.mjs`, `resolve_launcher(…, subject)` in `scripts/restart-worker.py`, and `commands/open.md` Step 2C.

## Which manager owns a subject

A task's manager is resolved in one order, and **this section is the single statement of the
rule**:

1. the task's own `managed_by` field, when it carries one — a wikilink to the goal or topic
   that owns it;
2. otherwise the task's `goals:`, **in order** — ⚠️ **every goal is tried, not only the first.**
   `scripts/fleet-board.py`'s `manager_on_chain` walks `goals` in order and returns the first
   that resolves, so a task whose *second* goal has a live manager is owned by that manager
   rather than falling through to tier 4. A rule naming only the first goal would contradict
   the resolver this section cites, and it would bite exactly where the `managed_by` caveat
   below matters;
3. and for each goal, **the goal's own manager before the topic** whose `## Goals` section
   lists it — a goal page's `claude_session_id` names the goal manager that serves it, and
   since 2026-11-28 that session IS an ownership source (it owns the goal's rows directly).
   ⚠️ **The goal→topic relation is declared on the TOPIC page, never on the goal page.** A
   goal page carries no `## Goals` list of its own; `scripts/fleet-board.py` builds its
   `goal_topics` index by scanning topic pages for the goals they list (`topics_of(goal)` →
   *"the topics whose `## Goals` lists this goal"*), and `commands/goal-loop.md` says the
   same of the goal branch. A reader looking for a topic declaration *on the goal page* finds
   none and falls through to tier 4, skipping the real owner;
4. otherwise **the nearest live manager above it** — the chain `docs/session-tiers.md`
   § The nearest-live-manager chain states, walked by `claude-wrapper owner`'s `keeper_for()`: a
   goal's own manager, else the topic that declares it, else the task's own topic, else the
   **Fleet Manager**. A missing tier is skipped, so a goal manager running with no topic
   manager at all keeps its own rows (the partial tree), and a goal with no topic and no live
   manager falls to the fleet.

⚠️ **"The nearest live manager" is the rule, and `keeper_for()` is its one implementation.** A
goal's manager owns its rows while it reads `owner`; when it reads `not-owner` the topic that
declares the goal takes over its open workers, and only when that tier is gone too does the
fleet manager take them. **The takeover is open workers only** — the upper tier keeps, nudges,
answers and reaps, and opens no new worker for that goal.

A **live** manager here is an *owner* as `docs/session-tiers.md` § Keep-alive defines it —
this section owns the resolution order, that one owns the definition, and
**`claude-wrapper owner` is its one implementation.** ⚠️ **Tier 4 asks the resolver; it does not
compute liveness itself.** A `claude_session_id` on a goal or topic page is a *lead*, not a
verdict — a manager that ran `/supervisor:stop` keeps its session and its stamp, so reading
either as ownership routes a subject to a manager whose round has stopped. The resolver's three
answers decide the fallback: `owner` keeps the subject where it is, `not-owner` walks up to the
next live ancestor, and `cannot-tell` **stops** the walk — an undecidable read is not a licence
to hand the subject to another tier, because two managers on one subject are a double writer.

⚠️ **The tier is what makes the fallback answerable, and getting it wrong is silent.** Naming
the fleet manager as the owner of a goal inside a live topic routes the drive to the wrong
tier: the fleet manager would drive a goal the topic manager already drives, and the
`manager-cap` accounting would be split across two counters that never see each other.

⚠️ **A worker whose task declares a goal parents to that goal's own manager first.** A live
goal manager owns the worker; when it reads `not-owner` the topic that declares the goal takes
over its open workers, and only when no live manager remains above it does the row reach the
Fleet Manager — the nearest live manager, never a fixed hop. `scripts/fleet-board.py`'s
`manager_on_chain` resolves the same way (`managed_by` first, then `goals:` → the goal → its
declaring topic → the fleet). A goal-less task listed directly under a topic parents to that
topic, and a task whose `managed_by` names a topic parents there too.

⚠️ **`managed_by` has no writer yet, and saying so is part of the rule.** It is authored by
hand — by the operator, or by a manager settling a task whose `goals:` genuinely names more
than one owner — and nothing in this repo writes it automatically. **Both resolvers read it**,
so tier 1 is reachable by code rather than honoured only by a reader that knows this section:
`scripts/fleet-board.py`'s `manager_on_chain` takes the task's `managed_by` and
`claude-wrapper approved-not-started`'s manager column does the same, each trying that subject
before the task's `goals:`. What remains missing is the field's **writer**, not its
**reader** — an absent or unresolvable `managed_by` falls through to tier 2 rather than
erroring.

Then read the owner's `claude_session_id` off its page — a goal or topic page carries the
session id of the manager that armed it — and treat it as a **lead only**, never as a verdict.
⚠️ **`claude-wrapper owner` turns the lead into the verdict, and this table is the ACTION a caller
takes once it has one.** The resolver reads the session with `claude-wrapper liveness-oracle --check` and
the loop with `claude-wrapper manager-liveness --state` and answers `owner` / `not-owner` / `cannot-tell`;
only `owner` (session `LIVE` **and** loop `OK`/`STALE`) is a manager that will keep the subject
alive. The session verdicts below remain the caller's action guide — they say what to do about a
session, not whether it owns anything:

| `claude-wrapper liveness-oracle --check` | exit | action |
|---|---|---|
| `LIVE` | 0 | jump to it |
| `ABSENT` | 1 | resume it by id — the conversation is what is durable, not the process. Licensed by a readable endpoint that reports the id not live **and** the identity registry not holding it non-dead: either the registry holds it dead, or it holds **no entry** (Claude Code deletes the entry when a session exits) while the endpoint serves a `live: false` record with a measured `age_seconds` — the one thing a session spawned moments ago cannot have — **or** it holds no entry **and** the endpoint holds no usable row (404, or a row with `live` and `age_seconds` null: heartbeat rows expire) **and** the session's transcript (`<config dir>/projects/*/<id>.jsonl`, newest match) has been idle for over 15 minutes. No transcript, a fresh one, or an unreadable endpoint keeps UNKNOWN |
| `UNKNOWN` | 2 | start a fresh manager; `--check` reads the session-heartbeat endpoint and never the registry, so this is an unreachable or non-200 endpoint, a malformed row, a non-boolean `live`, a stale cluster-reachability marker, or a session in the **startup shape** — no registry entry yet **and** no heartbeat record (the per-id 404) or a not-live record with no measurable age — *cannot tell*, never *dead* |
| `AMBIGUOUS` | 3 | start a fresh manager; the prefix matches two rows the store holds, which need not both be **live** (the matcher spans stale rows too), and a longer id resolves it |
| `MALFORMED` — malformed argument | 4 | **no verdict was reached**: the argument is not a single session id — a newline-separated id blob, a value carrying whitespace, or a string with no session-id shape. Never *dead*, and never a resume authorisation. ⚠️ **A caller that arrives here with a multi-id set has a shell bug, not a dead session**: under zsh an unquoted expansion is **not** word-split, so `for id in $ids` hands the whole blob over as ONE argument — probe **one id per invocation** |

`claude_session_id` is written when a manager arms the subject — by the *Record the manager's
session on the subject's page* step in `commands/goal-loop.md`, which is a named paragraph
rather than a `## ` heading — and overwritten whenever a new manager arms it, so a value is
evidence of **who**, never of **alive**.

⚠️ **Three things this is not.** It is **not** the same claim as the `claude_session_id`
stamp of § Session stamps, even though it is the same field: on a *task* page it names the
session working that task, and the multiplicity rule above governs it there; on a *goal or
topic* page it names the manager serving that subject, it is overwritten whenever a new
manager arms it, and no multiplicity rule applies — one page, one manager. A retired
field used to carry the same manager id; it was read as a fallback
while pages were being migrated, and it is gone now — both vaults are migrated, nothing
writes it, and no reader resolves it. The `claude_session_id` on a goal or topic page is
**not** the chain in `docs/subject-resolution.md`, which resolves a different question — which
*subject* a session is serving — and is unchanged by this section; the two compose, and neither
is a fallback for the other. And a missing `managed_by` is **not** an error: the task's own
`goals:` are the documented default, tried in order, which is why a single-goal task never
needs the field.

⚠️ **A degraded liveness list is "cannot tell" — but only in the endpoint-down FALLBACK, and the signal is the WARNING, not a degraded row.** `claude-wrapper liveness-oracle --list --json` exits 0 and prints `WARNING — the session-heartbeat endpoint at … is unreadable` when the endpoint is down; that list is built from the registry alone and omits cluster/a2a sessions, so a no-match in it does **not** mean "none is running now" and `commands/open.md` Steps 2B/2C stop on it. ⚠️ **The per-row `degraded: true` flag is NOT this signal and must never be used as one.** `_list_payload` sets it for every registry-live session the endpoint holds no `live: true` row for — the ordinary stale-plugin population that recurs at every plugin release — so a consumer stopping on any degraded row refuses to open managers in normal operation, which is the regression the 2026-10-18 per-row degrade was introduced to avoid.

## Approval provenance

**Which surface reads `flag_set_by`, and which does not.** What `flag` *means* has its single
home in `bborbe/vault-cli` `docs/task-writing.md` § The approval flag; this section owns only
the split below. A surface that needs either half points here instead of restating it.

| Surface | File | Reads `flag`? | Reads `flag_set_by`? |
|---|---|---|---|
| **Open** — `/supervisor:open --flagged` | `commands/open.md` § Step B, `claude-wrapper flagged-rows` | yes — selects | **yes, at every tier** — only `OPENING_ACTORS` (`operator`, `legacy`) open; an agent-set or absent setter is `REFUSED` with `agent-set-flag`. The decision is `claude-wrapper flag-provenance` `flag_admits()`, and every open path routes through it |
| **Operator-named marker** — the cap exemption | `bborbe/claude-wrapper` `docs/open-endpoint.md` | yes | **yes** — `operator_named` needs the pair, `flag` true **and** an opening actor |
| **Spawn** — a manager's `To open` rows | `commands/steps/goal-spawn.md` | yes — not a parked marker | **yes** — the selection routes through the shared predicate |
| **Topic opens** | `pkg/open_tab.go` `runTopicCeiling` (in-process since 2026-12-10); the wrapper's keep-alive tick (topic branch) | yes | **yes** — the ceiling checks `page_type: topic`, the keeper's `flagged()` delegates to the shared predicate. The goal branch is retired (a goal manager is kept alive by its own round), so there is no `--goal` keep-alive path — and no keeper opens a goal manager |
| **Focus rank** — read-only ranking | `claude-wrapper next-focus` (`pkg/nextfocus`) | yes | **yes** — an operator-set flag ranks; it opens nothing |
| **Resume** — the drive leg's auto-resume gate | `agents/goal-drive.md` step 3 | **no** — the `not parked` clause is phase and status only | **no** |

**Why every open path reads it, and resume does not.** Opening a subject — a task, a goal or a
topic — spends a slot and a supervision decision the operator owns, so a flag only opens when
the operator (or a `legacy` row from the 2026-09-30 disposition) set it. Ruled 2026-09-28
(*"an agent-set `flag: true` is never an approval and opens nothing"*) and generalised to every
tier on 2026-11-10, attention card `f8cd8b41`. The 2026-10-30 ruling governs *which* flagged
row may be opened; it never made provenance irrelevant, and that literal reading is superseded.
`claude-wrapper flag-provenance` owns the decision and every open path routes through it.

⚠️ **Resume is the one gate that reads no provenance, deliberately.** Spawn and resume write
no approval record, and a resumed row was already approved and already running; excluding it on
`flag: true` stranded operator-approved rows with dead sessions. The operator ruled on
2026-11-03 that *"flag means approved"*, and on 2026-11-04 that the resume gate gains no
`flag_set_by` check in its place. Measured 2026-10-30 in the primary vault: of **684** flagged
tasks, **0** were `human_review` or `hold` and **632** were `completed` — the flag never
expressed the parked class; the two fields beside it do.

**`approved_by: manager` — what a manager may approve, and its boundary.** A `phase: todo`
row is the operator's inbox. A manager flips one only when `claude-wrapper manager-approval
decide` returns it (operator, 2026-12-24; replaces the 2026-11-13 exception for rows the goal
round filed itself): a **goal manager** a task of its own goal, a **topic manager** a goal of
its own topic, a topic-direct task, or a task of a goal of its own topic that it keeps (the
round offers those goals only when `claude-wrapper takeover-leg` answers `act`; a goal with
its own live manager approves its own tasks), each closing a named, still-open closing item of
that subject. A task with a one-way step (a reviewed pull request to the operator's own repo and
its automatic release is not one) is approved when the page marks every such step
`production-touching`; each step still waits for its own answer
([`attention-and-delegation.md`](attention-and-delegation.md) § 8). Refused, and left on the
operator's approve card: a one-way step that is not marked, a goal with a one-way step, a wide
or unsure door, no named open item, another subject, a subject not in execution, an item an open approved or running row
covers, a row named on an approval card the operator already answered (every step that
posts one logs it for `pkg/askedrows`, by page title; a question asked in free text is not
one), no free capacity, and an item whose text changed since the operator approved the
subject. The approved row carries `approved_for` and `approved_for_item`, so the operator can
review and reverse it. It then opens through the ordinary `To open` path — this table's rows
are unchanged, because that path reads `phase`, never `approved_by`. The round step is
`commands/steps/manager-approve.md`; the decision and its refusal tests are
`pkg/managerapproval`.

**The operator confirms changed criteria once.** When a subject's closing item was reworded
after the operator approved it, or the subject has no approval on record, `manager-approval
decide` adds a `confirm[]` entry beside the refusal: the subject, its kind, the changed
item texts verbatim, one 12-character hash per item, a `key` (hash of kind, subject and the
hashed item list, so two subjects never share a card), a `dedup_key`, and a `state`. One
card per subject lists every changed item. The decision reads the stored card itself —
`attention-ask poll` is never used for it, because it prints `ANSWERED` for a manager's
answer too. **Only an operator answer counts**: the self-asserted `answerer` field is never read; the
answer must be the board's own — `answered_by` `operator` or `attention-board`, `resolved_by`
empty, and a store-recorded browser client (its User-Agent) with no automation flag. A command-line
answer, a manager or gate-answerer arm, the operator relay arm, a set `resolved_by`, a
missing client record or an `automation: true` client is not a confirmation and the card is
asked again. A card whose `expires_at` has passed, or that the store no longer
holds, is asked again too; a dismissal or hidden card is a decline. `state` is `post` (post
one card with `attention-ask post --dedup-key`, then write the entry's `append` plus the
printed item id to `criteria_confirm_card` on the subject — entries `<key>:<hashes>:<item id>`
separated by `;`, with an entry for the same key replaced on a re-post), `waiting` (the stored card is still open),
`confirmed` (the operator chose `confirm`: write `record` to `criteria_confirmed_items`) or
`declined` (write `key` to `criteria_declined_key`, so the same list is not asked again). A
confirmation is by the item text's hash, never a timestamp, and `record` keeps the earlier
confirmations that still match an item, so confirming one change never revokes another; any
rewording changes the hash and the item is refused again until confirmed. `criteria_confirmed_items`
is manager-writable, so the decision never trusts it on its own: each hash is re-checked
against a stored entry whose hashes (sorted) hash to its key and whose card the store
says the operator answered `confirm` with that same dedup key; anything else confirms
nothing. The
confirmed item then approves in the manager's own round. The fields live on the subject page, and the tests are
`pkg/managerapproval`.

⚠️ **The `check-resume-flag-clause.py` linter that pinned this was retired on 2026-11-20 with the thin-caller rewrite; the predicate it parsed now has **no linter successor**, so this bullet is prose-only until one is written.**, which parses the gate's `not parked`
bullet into a predicate and evaluates fixture rows through it and through Step 0.5's own
selector lines. A token grep would not hold this: deleting the token and adding a new
flag-excluding bullet passes any text check.

## Referencing vault notes

Several fleet commands cite the operator's Obsidian runbooks. The rule is a **wikilink by
title** (`the Manager Session runbook`) — never a filesystem path, never an `obsidian://` URL.

Vaults number their folders differently — one vault's `65 Runbooks/` is another's
`70 Runbooks/`, one's `50 Knowledge Base/` is another's `50 Knowledge/` — so any path form is
wrong in some vault by construction, while the note's *filename* is stable. A title therefore
resolves wherever the note exists.

Where a note exists in only one vault, a wikilink would dangle everywhere else, so it is
written as plain prose marked *(operator's vault; not shipped with this plugin)*. Operational
content the commands genuinely need in order to run was moved into this file instead, rather
than left behind in a single vault's runbook — a plugin should not need a particular person's
vault to describe its own mechanics.
