# Subject resolution

The rule **eight commands** share: the four goal-tier verbs — `/supervisor:goal-loop`,
`/supervisor:goal-status`, `/supervisor:goal-drive`, `/supervisor:goal-verify` — and the four
topic-tier verbs — `/supervisor:topic-loop`, `/supervisor:topic-status`,
`/supervisor:topic-drive`, `/supervisor:topic-verify`. Each carries **a pointer to this
file**, its own STOP line, and — where it can — its own recording form and its own
subject-status reconcile. Nothing else of the rule is restated there. ⚠️ **"Where it can" is
doing real work in that sentence, and § *Reconcile the subject's status* is where both
carve-outs are named:** the `*-status` pair is withheld by its own **no-vault-write
contract** rather than by a missing capability, and the `*-verify` pair by a **missing
permission grant**.

⚠️ **The tier is part of the subject, and the two are not interchangeable.** A goal name
resolves to a page under `24 Goals/` and a topic name to a page in the vault's topics folder;
a name that resolves to the *other* tier is a wrong-tier invocation, and every one of the
eight commands says so and stops rather than taking the other branch. That is the whole point
of the split: the two tiers have different row sources, different done conditions and
different spawn authority, and a command that silently accepted either would collapse them
back into one.

**Why this is one file now.** The block was copied into all four, with a keep-in-sync sentence in each naming the others. Three commands that resolve a subject differently will disagree about which tree is being reported, and the disagreement is silent — so the copy was the liability, not the guarantee. Written out 2026-09-25, when `goal-verify` was extracted into a command+agent pair and the fourth copy would otherwise have been rewritten for the third time.

⚠️ **A fifth reader, and it is not a command.** `claude-wrapper who-needs-my-help` (`pkg/whoneedsmyhelp`) reads **source 1 and only source 1** to answer a manager's "what is your next SC/DoD item": a manager session is anchored to a goal or topic page rather than to a task file, so the sweep resolves the subject and reads that page. It stops at source 1 deliberately — sources 2–4 exist to resolve *the caller's own* subject, and the sweep is resolving *another session's*, which it can only do from that session's own state file. So this file's `{"subject","vault","branch"}` shape has a second consumer, and changing it changes the sweep's `Managers to query` block. Added 2026-10-15, after all four live managers rendered an empty `next:` line for exactly this reason.

## Resolve the vault first

**From the session's cwd, never a default.** A session in `~/vaults/other-vault` named *Sample Task* must resolve `other-vault/23 Topics/Sample Task.md`, not the primary vault's.

```bash
VAULT=$(vault-cli config list --output json | python3 -c "import json,sys,os;cwd=os.path.realpath(os.getcwd());print(next((v['name'] for v in json.load(sys.stdin) if os.path.realpath(os.path.expanduser(v['path']))==cwd),''))")
```

Every page test in § The page test (`24 Goals/`, the vault's `topics_dir`) runs inside that vault. No match → STOP with `❌ cwd is not a configured vault — pass a goal or topic name and run from the vault root`; **never fall back to a default vault**.

⚠️ **Who runs this paragraph, and who cannot.** `/goal-loop` and `/goal-status` derive the vault from their own `## Resolution` section and skip it. `/goal-drive` has no such section — and since 2026-10-11 it is the loop's **round**, reaching resolution through `commands/steps/goal-resolve.md` (topic: `commands/steps/topic-resolve.md`) — so the paragraph lives in that step file and the round runs it; the round holds `Bash(python3:*)` and `Bash(vault-cli:*)`. ⚠️ **`/goal-verify` is the third case: it has no `## Resolution` section either, and its 2026-09-20 read-only re-scope trimmed `Bash(python3:*)`, `Bash(mkdir:*)` and `Bash(vault-cli:*)`** — so it can run neither this lookup nor the recording block below. It resolves the vault from cwd through its own literal `24 Goals/` / `23 Topics/` probes, which already assume the vault root, and records nothing. **That is not a regression** — it could never run either block; the extraction only made the gap visible. Its body states all three divergences.

## The page test

**Exact basename inside the folder. The folder is the discriminator, not `page_type`.**

```bash
find "24 Goals" -maxdepth 1 -iname "$SUBJECT.md"       # goal
find "$TOPICS_DIR" -maxdepth 1 -iname "$SUBJECT.md"    # topic
```

**`-iname`, never a case-sensitive shell glob.** A plain `ls "23 Topics/"*"$SUBJECT"*.md` is case-sensitive under zsh, so a lowercase argument silently resolves nothing against Title Case filenames (verified 2026-09-12: `*"discord"*.md` → `no matches found`, `*"Discord"*.md` → 5 files). The no-fallback rule then reports an existing page as missing.

**Never a substring glob** (`*$SUBJECT*.md`). A topic's member goals are usually named after it, so a wildcard makes one argument match in both folders — `/goal-loop Sentry` collided with `24 Goals/Sentry Bug Batch 1.md` and `24 Goals/Autonomous Sentry Triage Agent for Octopus.md` (observed 2026-09-17). Under exact matching, two matches inside one folder are impossible by construction. ⚠️ **Scoped to the exact tier — it is NOT true of the truncation tier.** `resolve-task-file.py` reaches a second, prefix-based tier when both exact tiers find nothing (a session registry name is a *truncated* task title), and two `.md` files under one truncated prefix in one vault is exactly the case `test_an_ambiguous_truncation_resolves_nothing_and_names_both` constructs. That tier announces **both** candidates as `AMBIGUOUS` rather than picking one, which is the same never-guess discipline this paragraph states — but the impossibility claim above describes the exact tier alone.

**`page_type` is required on the topic side only — the asymmetry is measured, not stylistic.** The field was required on both sides to reject the convention guides that describe these page kinds: `Topic Writing Guide.md` carries no `page_type` and shows one inside its YAML template block, so an unscoped grep resolves the guide that *describes* topics as if it were one. Those guides live in the vault's knowledge folder, **outside** both folders, so the scoped `find` above already excludes them. Measured 2026-09-27 in the primary vault: **88 of 258** goal pages carried no `page_type: goal` and were therefore unresolvable to the pre-dispatch gate *and* to the commands that defer to it — a third of the goal branch unreachable, for a field that bought no discrimination — while **11 of 11** topic pages carried `page_type: topic`. So the goal branch keys on `24 Goals/<name>.md` existing, and only the topic branch additionally requires

```bash
awk '/^---$/{n++; next} n==1' "<page>" | grep -q '^page_type: topic'
```

**Both folders match, or neither → STOP.** Print every candidate path (or `no match`) and stop. Never guess between a goal and a topic, and never silently prefer one. A name that matches neither is not tracked — that is the intended pressure.

## The four sources

A bare invocation takes the **first source that yields a real page**:

1. **Session state** — `~/.claude/state/worker-manager/<CLAUDE_CODE_SESSION_ID>.json`, shape `{"subject","vault","branch","resolved_at"}`. Accepted only when `vault` matches the resolved vault **and** `subject` still resolves to a page. Compare **case-insensitively** — the vault is the lowercase vault-cli config `name` (`private-personal`), but state files written before 2026-09-23 may carry display case (`MyVault`); a strict match silently drops to source 2. This is what makes a subject named once stick across the ticks of one session.

2. **Session name** — the name this session carries, read from `~/.claude/sessions/$CLAUDE_PID.json` → `.name`. **`CLAUDE_PID`, not `CLAUDE_CODE_SESSION_ID`** — that directory is pid-keyed, so the session-id key source 1 uses does not address it; both variables are exported, and this is the one lookup that needs the pid. Strip leading decoration before matching (`⚙ ` prefixes 11 of 47 live names), then accept only when the stripped name resolves to a goal or topic page — the same test every other source uses. A name that resolves to nothing, a name that resolves only to a **task** page, and a missing pid file are all **silent misses**: fall through to the next source, never error. Pid files are transient (the record this rule was filed from was gone hours later), and most session names are task names — measured over the 24 named primary-vault sessions on disk, 1 resolved to a topic, 0 to a goal, 20 to a task. **The source is narrow by construction.** It does not exist to resolve most sessions; it exists so that a session named after its own subject can never be overruled by another session's leftovers.

3. **Conversation** — the priority order `/vault-cli:task-status` uses in its Phase 2: the most recent `/supervisor:goal-loop`, `/supervisor:goal-status`, `/supervisor:goal-drive` or `/supervisor:goal-verify` argument in this conversation, then the most recent goal/topic page referenced **as a subject** (a wikilink or a read/edited path — not a prose mention). ⚠️ **This source cannot move into an agent.** A subagent runs in a fresh context and cannot see the session transcript, so every command keeps this one source inline; it is the reason the rule is a doc with four inline pointers rather than a single shared call.

4. **Vault's last subject** — `~/.claude/state/worker-manager/last-<vault>.json`, same shape and same test. **The fallback of last resort** — below this session's own state, below its own name, below the conversation. It still earns its place: it carries a subject named in one session into another, and the vault in the filename is why two vaults never clobber each other. It ranks last because it is the only source that is not about *this* session. On 2026-09-18 a session named *a dark-factory guide* rendered a full, correct-looking snapshot of **Notification System** — this file had been written that morning by a different session, and at position 2 it outranked both the session's own name and the conversation.

5. **Nothing resolves → STOP.** Print `❌ No subject detected. Pass a goal or topic name: /<the command> "<name>"` and do nothing else.

## No fallback, ever

Never a filename glob, a `goals:` scan, a theme match, or a content grep. A silent guess at the subject is the failure this whole chain exists to prevent.

## Print the source

The first output line is `Subject: <name> (from <explicit|session|name|conversation|last>)`, so a wrong pick is interruptable before the report runs — the same reason `/vault-cli:task-status` prints `Detected task:` before its report.

⚠️ **Why the source and the branch are printed — and what this guard no longer claims.** The guard used to read *"**This command mutates**: steps 2, 4, 6 and 7 prune, author, plan and spawn … A wrong subject here does not misreport, it **acts on the wrong tree**"*. **That is no longer true.** The 2026-09-20 re-scope made `goal-verify` read-only and turned those steps into **suggestions**. A wrong subject now **misreports**, exactly as in the read-only siblings — so the guard is the same one they carry, and it is **`print the source`**. Kept as a correction rather than deleted: the retracted claim is the one a reader would otherwise re-derive from the block's absence.

The branch line follows it, exactly as in the siblings: `Branch: <goal|topic> (<the page it came from>)`.

## The phase precondition

**A loop arms only a subject at `phase: execution`.** Having resolved a subject — **§ The page test has run, so both the page path and the branch are known** — read its verdict with `claude-wrapper phase-precondition --page "<page>" --branch goal|topic` (one line: `verdict=<arm|run-gate|refuse> phase=<value|none> gate=<command>`). `arm` arms; `run-gate` is the operator-flag exception below; **`refuse` — and anything the script does not print — means refuse and STOP**: arm nothing, sweep nothing, spawn nothing. ⚠️ **`planning`, `todo`, and an absent `phase:` are all refusals** — the field's absence is not a permission. ⚠️ **Read the page § The page test found**, and normalise exactly as § *Reconcile the subject's status* prescribes: the CR comes off every line before the frontmatter delimiter is matched, then the value is stripped and case-folded. A page that yields no `phase:` line is a refusal, never an absent field read as permission.

**The refusal names the level's gate command and nothing else** — `/vault-cli:execute-goal <subject>` on the goal branch, `/vault-cli:execute-topic <subject>` on the topic:

```text
❌ <subject> is at phase: <value|none> — a loop arms only at phase: execution.
   Run /vault-cli:execute-goal "<subject>", then re-run the loop.
```

⚠️ **Never print the gate's prerequisite.** `execute-goal` and `execute-topic` already refuse a `todo`/empty-phase subject with the correct next step, and **that text changes between vault-cli releases** — between v0.169 and v0.183 `execute-topic`'s phase-less path moved from *"set it with `vault-cli topic set … phase planning`"* to *"approve it with `vault-cli topic approve …`"*. A loop that duplicates the chain prints a stale instruction the moment vault-cli ships; a loop that names the gate prints a pointer that is always current, and the gate states its own next step when the operator runs it. **One hop more, and correct forever.**

⚠️ **The loop never writes `phase:`, and runs the gate only under the two exceptions below.** `execute-goal` re-runs the goal's planning hard checks, which can refuse; a loop that flipped the field itself would skip the checks — and a bare `phase` write recreates exactly the decoration this precondition exists to remove. Absent an exception, **the loop refuses and stops; the operator runs the gate.** Under an exception the *gate* writes `phase:`, after its checks pass — never the loop.

⚠️ **One exception, and it is read from the store, never inferred: a standing grant.** When `claude-wrapper standing-permission check --key execute-goal --tool Skill --input '{"skill":"vault-cli:execute-goal"}'` exits 0, the operator has granted that action standing, and the loop runs the gate itself. With no grant — or one the lookup refuses — the rule above stands unchanged: refuse and stop. The grant is written only by `request` after the operator answers `yes, standing` on the attention card; `check` re-runs `claude-wrapper permission-tier` on the live call, so a store file cannot release an operator-only action; the provenance binding is card-id → answer, so a file citing another real answered standing card still passes (the gap is recorded in `docs/permission-allowlist.md` § Standing grants), and the operator-only class is never grantable.

⚠️ **Second exception — an operator-flagged subject (`verdict=run-gate`).** An operator-set flag IS the approval (operator ruling 2026-11-15), and the wrapper's flagged tick opens this manager *because of* that flag; refusing here left the flag inert while every surface read healthy. The script prints `run-gate` only for a page whose flag `flag_provenance.flag_admits()` accepts (`flag_set_by` `operator`/`legacy`) **and** whose phase is `todo` or `planning`. Then, in order:

0. **Ownership first.** Only the subject's owning manager runs this leg. In the arm, run its "no manager already owns this subject" check now — `goal-loop` step 6, `topic-loop` step 5 — and stop exactly as that step says on a hit, before anything below writes; the round (`goal-drive` / `topic-drive`) already runs in the owner. A second manager that ran step 1 would overwrite the owner's `claude_session_id` and run the gate under it.
1. **Record this session on the page** — `vault-cli goal|topic set "<subject>" claude_session_id "$CLAUDE_CODE_SESSION_ID" --vault "<vault>"`. ⚠️ **`--vault` is not optional**, for the reason `commands/steps/goal-resolve.md`'s record step gives: without it the write lands in the default vault, the subject's own page keeps an empty field, and the gate refuses. The gate's flagged-`todo` path runs `vault-cli goal|topic work-on --mode headless`, which **starts a new Claude session** when that field is empty, so the gate refuses on an empty field and never writes it itself (vault-cli `commands/execute-goal.md` / `execute-topic.md` § 3, bborbe/vault-cli#422).
2. **Run the gate named in `gate=`, with the exact subject** — `/vault-cli:execute-goal "<subject>"` or `/vault-cli:execute-topic "<subject>"`. Never without an argument: the gate calls `AskUserQuestion` only when it has to detect its subject from the conversation (its § 1), so a named call cannot block the round on a prompt.
3. **Re-run the script.** `arm` → continue to arm. Anything else → the gate refused on its own hard checks: print the gate's refusal verbatim, then refuse and stand down exactly as below. A flagged subject whose plan is not ready stays a refusal; the flag approves the work, never an unready plan.

⚠️ **The exception is narrow by construction, and each edge is pinned by its own test case** (`scripts/tests/test_phase_precondition.py`): an unflagged, agent-flagged or unattributed subject keeps the refusal; so does a flagged subject with **no** `phase:` (the gate refuses an unentered page, so running it would only print that one hop later) or a terminal phase. ⚠️ **A run-gate that ends in a refusal is the one refusal that has written.** Step 1 records this manager's own session id — the write § *Recording* makes anyway — and a gate that passed its flagged-`todo` entry may already have moved the page to `planning` / `in_progress` before its hard checks refused. Both are accepted: the first is the owner's own stamp, the second is the gate's own checked write, and neither reports the work as executing. Nothing else may be written on this path; § *It runs before § Reconcile* still holds for every other refusal.

⚠️ **It runs before § *Reconcile the subject's status*, not after.** A refused arm must leave the page untouched — flipping a `todo` subject to `status: in_progress` on the way to refusing it would report work as started that the same command declined to start.

⚠️ **The refusal ENDS the loop, in both tiers — it never re-arms.** Print the gate command, re-arm nothing, **record a deliberate stand-down**, end the turn, and say plainly that **the operator re-runs the command once the gate passes.**

⚠️ **The stand-down is not optional, and it is a different act from "not arming".** Ending the turn without a `ScheduleWakeup` stops the loop, but the manager's *session* stays LIVE — and the topic tier's keep-alive **restarts a LIVE session whose cadence reads `STALE` or `INVALID`** (the wrapper's keep-alive tick, the `LIVE` branch), **uncapped**: that branch is not covered by the 3-per-30-min resume cap, which applies only to the `ABSENT` path. A refusal that merely stops is therefore restarted on the next topic tick, re-resolves, refuses again and stops again — an uncapped restart loop that still runs a round on a non-execution subject every tick, defeating the invariant this section exists to create. **Call `claude-wrapper manager-liveness --stop --subject "<subject>" --branch goal|topic` before ending the turn** — the branch must be the one the round arms. It writes `<slug>.stopped`, which the keep-alive maps to `leave` — *"a deliberate stand-down is not a lapse"* — and **only `--arm --resume` or `--clear-standdown` clears it** (the first also arms; the second arms nothing), so the operator's re-run (`/supervisor:goal-loop`, whose step 3 clears the stand-down through `--clear-standdown`) resumes the loop with no manual cleanup. ⚠️ **A plain `--arm` must never clear it.** An arm runs at every round — it is the liveness *reading*, not a decision about the subject — so an arm that cleared the marker made taking a measurement the act that erased the stand-down. Measured 2026-11-07: a manager stood down at 12:13 took its 12:51 round's reading, the marker vanished, the Fleet Manager read `STALE` and restarted the session at 13:14. ⚠️ **The goal branch is live for a goal manager's own stand-down.** A goal manager that has finished its goal writes `claude-wrapper manager-liveness --stop --branch goal` as its last act before closing (the stand-down `claude-wrapper goal-finish-report --apply` writes), and the marker records its deliberate stand-down, which is what separates it from a lapse.

⚠️ **Do not "improve" this into a re-arm, and the reason is the acceptance criterion rather than taste.** The liveness arm sits at the tick's head — `commands/topic-loop.md` step 2 on the **topic** tier and `commands/goal-loop.md` step 3 on the **goal** tier; **neither** tier arms a **model cadence** (no `ScheduleWakeup`, no `CronCreate` — the detached sweep gate is the sole wake source), though both still record the liveness arm and clear the stand-down — and it runs **after** the resolve step — so a refusal at the resolve step precedes it and the loop ends. The obvious repair, re-arming before the STOP as the ABSORBED early exit does (`commands/steps/round-readings.md`), is **wrong here**: a re-arming round also records a liveness beat, so `claude-wrapper manager-liveness --state` keeps reporting the subject `OK` while it sits outside `execution`, and *"no loop runs on a non-execution subject"* could never be measured true. **A stood-down loop reads `STOPPED` and drops out of the armed set, which is what makes the invariant checkable.** The re-check is the operator's re-run, not an automatic tick.

⚠️ **A stand-down is time-boxed by the date gate it was set alongside.** The other documented stand-down is a *deferral* — `vault-cli goal set … defer_date <date>` followed by `/supervisor:stop`, the "defer to the 19th and close this session" pair (`65 Runbooks/Manager - Defer a Goal and Stand Down Its Loop.md`). That writes `<slug>.stopped` and **no** `.sleeping` marker, so the only record of when the subject is due is the page's `defer_date`. `classify()` now takes that instant (`state()` reads it through `scripts/defer-date.py`; the marker-only callers pass `None`) and treats the two as one decision with an expiry: a **pending** gate — a future `.sleeping` marker or a future `defer_date` — outranks the stand-down and reads `SLEEPING`, and once the gate has **passed** the stand-down stops masking, so the normal age arithmetic decides (`STALE` / `OK` / `WORKING` / `UNARMED`). Without that, a deferred subject read `STOPPED` for ever and the topic keep-alive's `STOPPED → leave` rule held it down past its own due date. Measured 2026-11-16: `goal--review-and-merge-stop-binding` carried `.stopped` + a future `defer_date` and no `.sleeping`.

⚠️ **This does NOT weaken the rule above — the marker is never deleted by a reading.** An expired gate only stops the marker *masking* the reading; `--arm --resume` and `--clear-standdown` (which `claude-wrapper goal-standdown --clear` / `claude-wrapper task-standdown --clear` run) are the verbs that clear it, and the marker stays observable through `stopped_marker()` and `--stood-down-past`. The distinction the 2026-11-07 defect turns on is preserved: a reading still cannot erase a stand-down. An **unparseable** `.sleeping` or `defer_date` is not evidence that a gate passed, so it leaves the stand-down standing — fail closed.

⚠️ **This is why the refusal text says "then re-run the loop" and not "then wait for the next tick".** There is no next tick — the loop has ended by design.

⚠️ **Who refuses — and it is not all eight resolvers.** The gate belongs to the verbs that *start or drive* work. The look-and-verify tier keeps resolving a `planning` subject, because refusing it would leave the operator unable to inspect the very page the refusal points at:

| Command | Resolves a subject | Requires `phase: execution` |
|---|---|---|
| `/supervisor:goal-loop` | yes | **required** — refuses to arm |
| `/supervisor:goal-drive` | yes | **required** — refuses to drive |
| `/supervisor:goal-status` | yes | **not required** — read-only inspection must reach a `planning` subject |
| `/supervisor:goal-verify` | yes | **not required** — it *is* the pre-execution check |
| `/supervisor:topic-loop` | yes | **required** — refuses to arm |
| `/supervisor:topic-drive` | yes | **required** — refuses to drive |
| `/supervisor:topic-status` | yes | **not required** — read-only inspection must reach a `planning` subject |
| `/supervisor:topic-verify` | yes | **not required** — it *is* the pre-execution check |

⚠️ **This is not § *Reconcile the subject's status*'s write-scope table** — that one governs writes and is parsed by `claude-wrapper check subject-write-scope`; this one governs arming. Keep the verdict cells as `**required**` / `**not required**`, never `**yes**` / `**no**`, so the write-scope parser cannot read these rows as a second copy of its own table.

⚠️ **The `*-verify` pair is excluded by definition, not by oversight** — they are the commands that *produce* the readiness a `planning → execution` flip needs, so gating them on `execution` would make the gate unreachable. ⚠️ **The `*-status` pair is excluded by its own read-only contract**, the same carve-out § *Reconcile the subject's status* records: the operator's first move on a refusal is to look at the page.

⚠️ **Why, measured 2026-10-27 over `private-personal`.** 33 goals were `in_progress` and only **1** read `phase: execution` — 12 `planning`, **20 with no `phase:` at all** — while their loops ran anyway; of 6 `in_progress` topics, 1 read `execution` and **5 carried no `phase:`**. `Agent Egress Is Default-Deny` was the worked example: 7 of its 12 success criteria met in place, its manager loop armed and reading `OK`, and its page still at `phase: planning`. The field had stopped carrying information because nothing ever required it.

## Reconcile the subject's status

**Resolution is once per session, so this is a resolution step — never a per-sweep one.** Having resolved a subject — **§ The page test has run, so both the page path and the branch are known** — read its page's frontmatter `status` and, **only when** it reads `todo`/`next` **or is absent**, set it to `in_progress`. ⚠️ **It runs once the page test has run, not merely "before the sweep"** — both inputs it needs are produced there, so a literal reading that runs it earlier leaves it guessing the branch, which is the case that silently takes the goal write. ⚠️ **Place the step wherever § The page test runs in the command, which is not necessarily the same section as the recording step** — the two are adjacent in some commands and not in others, and the precondition is the page test, not the adjacency. ⚠️ **The condition is the guard, not decoration** — a write that skips it lands `in_progress` over a `hold`.

⚠️ **This section carries no runnable snippet, deliberately.** It carried one through six review rounds and it was wrong a different way each time: inputs never assigned anywhere in the tree, an `awk` that never matched a CRLF delimiter, an external `tr`/`sed` that neither writer's `allowed-tools` grants, a branch test whose `else` silently made the goal write the default, and a read keyed on the resolved page while the write was keyed on the raw name. **A markdown block is not executed by `make test`**, so every one of those was a claim nothing could check — and it read as authoritative the whole time, which is the failure mode, not a footnote to it. The guarantees are stated instead, and each is a thing to satisfy rather than a line to copy:

- **Read the page § The page test found** — the path it returned, never a re-derivation from the subject name. That test matches with `-iname`, so a plain `"$TOPICS_DIR/$SUBJECT.md"` join misses a subject typed in a different case than its filename.
- **Refuse on an unreadable page, before the read.** ⚠️ **This one is load-bearing.** Every path that leaves the status empty for a reason *other* than a genuinely absent field takes the same write arm as an absent field, so a wrong page must fail closed rather than be read as *no status*.
- **Normalise before you parse, then normalise the value — they are two steps, and the first is the one that matters.** ⚠️ **The CR has to come off *every line* before the frontmatter delimiter is matched**: `/^---$/` never matches `---\r`, so on a CRLF page the counter never advances, no `status:` line is read at all, and the empty result is indistinguishable from a genuinely absent field. Stripping a trailing CR from the *value* does not fix that — the value is never reached. Then strip trailing whitespace and fold case on what the read returned. This doc mandates case-insensitive comparison three times; the guard is no exception.
- **Branch on the branch § The page test detected**, and **write through that branch's own command** — `vault-cli goal set "<subject>" status in_progress --vault "$VAULT"` on the goal branch, `vault-cli topic set "<subject>" status in_progress --vault "$VAULT"` on the topic. ⚠️ **The shape is `set <name> <key> <value>` with `--vault` passed explicitly** — verified against `vault-cli goal set --help`, and matching what the tree's other `vault-cli` writes do. ⚠️ **No other verb writes a goal's status:** every closure-shaped status change goes through the tier's own verb — `vault-cli goal complete "<goal>" --vault "<vault>"` on the goal branch, `vault-cli topic complete "<topic>" --vault "<vault>"` on the topic, and `vault-cli task complete "<task>" --vault "<vault>"` for a task under either — and a bare `vault-cli task set` addresses tasks, not the subject page. ⚠️ **Never let one branch be the fallback** — a branch that is unset or mistyped and silently takes the goal write puts a topic's name into a goal command.
- **Write the name derived from the page you read**, not the raw subject argument, or the read and the write can address different pages.
- **Use only binaries both writers are granted.** `awk` and `vault-cli` are; `tr` and `sed` are not, and a pipeline that reaches for them parks on an approval the command was never scoped for.

⚠️ **There are three reads, and their order is part of the contract: guard → pre-write re-read → post-write read-back.**

⚠️ **The read and the write are two acts, so an operator flip landing between them is lost.** The window is narrow — this fires once, at resolution — but the status at risk is `hold`, which this section calls irreplaceable, and because the reconcile is **once per session** the loss is not self-correcting for the life of the session. ⚠️ **So the pre-write re-read is mandatory, not advisory:** read the status again immediately before the write, and say which read the write was based on. **A value that moved between the two reads is a refusal, not a write** — that is the one path by which this section's own load-bearing guard can be defeated, and it costs one command to close.

⚠️ **Then read the page back and say what it now reads** — the third and last read, taken *after* the write. This is the one write in the file that had no read-back contract, and a silent failure leaves the defect above standing for the whole life of the session. Present → `✅ Reconciled: <subject> <old> → in_progress`. Absent, or unchanged → `⚠️ Not reconciled — <subject> still reads <value>`, and continue; **never proceed as though the write landed.**

⚠️ **Why, measured 2026-10-06.** A manager tick resolved the goal `Attention Controller Ultra-Fast Reads`, swept its declared set and printed a table every tick — while the goal page itself read `status: todo` (the legacy alias for `next`) and a task under it sat at `phase: execution` with a live worker. Every reader — the operator, the sweep table, the model-free gate — saw queued work where there was running work, and the operator flipped the page by hand. **The manager is the one party that already knows the difference**, because it is the party that resolved the subject; leaving the page at `todo` makes its own report read as a tree it has not started.

⚠️ **Once at resolution, never per wakeup.** This rides the rule the subject-and-branch *detection* already carries: resolution happens once at manager start, so the reconcile fires once. A per-tick reconcile would fight the operator — a page deliberately set back to `next` would be re-flipped on the next firing, with nothing saying so. ⚠️ **The scope is the resolve step's own firing, and since 2026-10-11 `/goal-drive` is the loop's round rather than a separate one-shot command.** A by-hand `/goal-drive` is still a deliberate act on one subject, so it re-resolves — and therefore re-reconciles — on **every invocation**: an operator who sets a subject back to `next` and then drives it has it flipped again, and that is the intended semantics rather than a leak. A wakeup reaches the same step through the round, but the step's own `When` keeps the reconcile at manager start, so a wakeup does not re-reconcile. Stated here because this section is the single home both command copies defer to, and the loop-only phrasing above would otherwise read as a promise `/goal-drive` does not make.

⚠️ **It writes `in_progress` over `todo`/`next`/absent, and nothing else.** An already-`in_progress` subject is left alone (the ordinary case), and so are `hold`, `backlog` and the terminal `completed`/`aborted` — a status someone chose deliberately is not this clause's to overrule. ⚠️ **`hold` especially:** it marks a block with no scheduled resume date, so overwriting it would erase the only record that the subject is parked.

⚠️ **`# Success Criteria` are untouched, and this is not the closure path.** The clause flips `status` only. The subject's own closure sections stay its closure contract and still close **mechanically** — `vault-cli goal complete "<goal>" --vault "<vault>"` on a goal's `# Success Criteria` + `# Definition of Done`, `vault-cli topic complete "<topic>" --vault "<vault>"` on a topic's `# Success Criteria` + `# Completion Gate`. ⚠️ **This is the sentence the closure rule (`commands/steps/goal-closure.md` § Step 0 — tick only on a resolved citation, never flip status to close) must be read against** — that rule governs **closure**, and a resolution-time `status` write is not closure. Where the two are read as one rule, the closure half is what is lost: a manager that cannot set `in_progress` leaves the defect above standing.

⚠️ **Who runs this — and it is not all four resolvers.** The write needs `Bash(vault-cli:*)`; **`goal-verify` does not hold that grant, and `goal-status` holds it but is barred by its own read-only contract** — two different reasons, and only one of them a missing capability:

| Command | Resolves a subject | Reconciles `status` |
|---|---|---|
| `/supervisor:goal-loop` | yes | **yes** |
| `/supervisor:goal-drive` | yes | **yes** |
| `/supervisor:goal-status` | yes | **no** — read-only by its own contract (*"No vault writes"*) |
| `/supervisor:goal-verify` | yes | **no** — holds no `Bash(vault-cli:*)` |
| `/supervisor:topic-loop` | yes | **yes** |
| `/supervisor:topic-drive` | yes | **yes** |
| `/supervisor:topic-status` | yes | **no** — read-only by its own contract (*"No vault writes"*) |
| `/supervisor:topic-verify` | yes | **no** — holds no `Bash(vault-cli:*)`; a `Bash(python3 …/scripts/*)` grant runs `scripts/resolve-folders.py`, which reads the three folder names and the registered vault name and nothing else, and the command records nothing and writes nothing |

⚠️ **This is a write-scope carve-out, never a resolution one** — all four non-writers still resolve, and none is a *"does not resolve a subject"* case to fall back on. They report the page's status as they find it, exactly as before. The `*-status` pair states the read-only contract in its own frontmatter, and `docs/fleet-surface.md` § *Session roles* calls the status/drive split *"the look from the act"*; the `*-verify` pair's write trim is the same one § Resolve the vault first and § Recording already record. Each non-writer's body states its own divergence.

⚠️ **The branch picks the command, and the write goes through that branch's own verb** — `vault-cli goal set "<subject>" status in_progress --vault "$VAULT"` on the goal branch, `vault-cli topic set "<subject>" status in_progress --vault "$VAULT"` on the topic. ⚠️ **Never let one branch be the fallback** — a branch that is unset or mistyped and silently takes the goal write puts a topic's name into a goal command.

## Recording

**Record on explicit use.** With an argument supplied and resolving, write **both** `~/.claude/state/worker-manager/<session-id>.json` and `last-<vault>.json`:

```bash
mkdir -p ~/.claude/state/worker-manager && python3 -c "
import json,os,sys,datetime
subject,vault,branch=sys.argv[1:4]; vault=vault.lower()
d=os.path.expanduser('~/.claude/state/worker-manager'); os.makedirs(d,exist_ok=True)
rec={'subject':subject,'vault':vault,'branch':branch,'resolved_at':datetime.datetime.now().astimezone().isoformat(timespec='seconds')}
for n in (os.environ['CLAUDE_CODE_SESSION_ID']+'.json','last-'+vault+'.json'):
    json.dump(rec,open(os.path.join(d,n),'w'),indent=2)
" "$SUBJECT" "$VAULT" "$BRANCH"
```

**On a session-name or conversation resolution, write the session file only** — never `last-<vault>`. Promoting an inferred subject into cross-session state pins it above this session's own name for every later tick.

**On a `last-<vault>` resolution, write neither.** A subject taken from that file was itself only inferred, and promoting it would widen the same way. The asymmetry is deliberate: session-local sources may be recorded, the cross-session one may not.

⚠️ **`/goal-verify` cannot run the block above — nor either of this file's other two executable blocks — and the divergence covers three, not two.** Its `allowed-tools` omits `Bash(python3:*)`, `Bash(mkdir:*)` **and `Bash(vault-cli:*)`**, so it can run none of: the vault lookup in § *Resolve the vault first*, the recording write above, and the reconcile in § *Reconcile the subject's status*. It follows the **contract** (which files, which cases) rather than the snippets, and states all three divergences in its own body. Intentional, and the only region where its copy legitimately diverges.
