# Session tiers — who runs which command

Every `/supervisor:*` command belongs to the tier of the session that invokes it, and its
prefix names that tier: `fleet-*` for the fleet manager, `topic-*` for a topic manager,
`goal-*` for the goal scope, `worker-*` for a worker. A few bare verbs are cross-tier —
**the table below is the list**, so it is never restated here. Ask one question — *which
session am I in?* — and the table answers what you may run.

⚠️ **One command breaks the prefix rule, and it is named in the table so it cannot be
mistaken for an oversight: `/supervisor:worker-restart`.** Its prefix names its **target**,
not its invoker — it is run by a manager, and the `worker-*` tier is the one tier whose own
rule forbids resuming or spawning a session. It cannot move tiers: a worker cannot restart
itself, because `restart-worker.py` refuses a `busy-target` and a session running the command
is by definition mid-turn.

**Since 2026-10-18 that command is a DEPRECATED ALIAS, and `/supervisor:restart` is the verb.**
The rename is what the exception was waiting for: the target set had already widened past
workers — `restart-worker.py` restarts a manager too — so a `worker-` name on the command
described a set the verb no longer had. The exception survives **only** because the alias
does: it is the alias's name that breaks the prefix rule, and removing the alias retires this
paragraph and its table row in the same change. `/supervisor:restart` carries no exception —
a bare verb names no tier, so its row states the tier directly.

Load this page, with the rest of `docs/`, via `/supervisor:read-guides`.

## The three tiers

The tiers form a **tree**, and the operator's hierarchy (2026-10-23, amended 2026-10-30, and
2026-11-28 when the goal tier became an ownership source again) names what each level may open:
**the fleet manager is top of everything** — it opens topic managers, and a **worker** only when
no lower-tier manager owns that subject; **a topic manager opens workers, and the goal managers
its own open boxes need** (R10, operator ruling 2026-12-28 — an approved goal that closes a
named open item of the topic, at most 3 per topic and never past the fleet's manager ceiling);
**a goal manager owns the workers of its own goal and opens the ones its open Success Criteria
and Definition of Done need** (operator, 2026-12-28); **a worker opens nothing**. A tier
opens a lower one through `/supervisor:open`, never by a bare spawn.

⚠️ **Ownership and opening are different questions, and only ownership changed on 2026-11-28.**
A goal manager IS the owner of its goal's rows — `claude-wrapper owner`'s `of_subject(branch="goal")`
reads the goal page's own session first, then the declaring topic, then the fleet — so a goal
manager running with no topic manager above it keeps its workers (the partial tree). **How a goal
manager gets opened:** by its topic manager when the goal is approved and closes a named open
item of the topic (`commands/steps/topic-start-goals.md`, `claude-wrapper topic-start decide`),
or by the wrapper's flagged tick on an operator flag. A round opens no goal manager outside that
rule.

⚠️ **The worker half of the ownership condition still binds.** A worker is opened directly by
the fleet manager only when no lower-tier manager owns its subject — a goal's own manager
first, then its declaring topic, which is the chain `docs/fleet-surface.md` § Which manager owns
a subject states. Do not read this as licensing the fleet tier to open a worker under a live
topic or goal manager.

⚠️ **Restart is not open, and that distinction is what makes the tree coherent** (operator
ruling 2026-10-30). A restart resumes a session that already has a subject and a recorded id;
an open creates supervision where none existed. Restarting a broken manager therefore decides
nothing new, while opening one decides who supervises. Four rules follow:

1. **A crashed or lapsed manager or worker is restarted automatically** — it already owns its
   subject, so the restart decides nothing new. ⚠️ **The fleet tier is the one exception: its
   lapse is REPORTED, never restarted** (operator decision 2026-11-01). `claude-wrapper fleet-keepalive`
   detects a lapsed fleet round, and `claude-wrapper fleet-keeper` posts one attention card once it
   has read `stale` continuously for 40 minutes. The keeper holds no kill path and starts nothing
   on its own judgement. **The one exception is answer-gated** (operator decision 2026-11-06): the
   card for a *dead* fleet manager offers `resume it`, and only that answer — after the death is
   corroborated — runs `restart-worker.py --absent` once; a lapsed (live) manager is never offered
   it. See `pkg/fleetkeeper`'s own docstring. **Why the exception:** a restart-on-stale keeper killed a healthy Fleet Manager,
   because the trigger cannot tell a dead loop from a slow round. Measured healthy arm→digest
   ran median 18 min, p90 38 min and max 51 min, against an 18-minute `stale` threshold, so about
   half of healthy rounds cross it. No settle window fixes that: one under ~40 min kills healthy
   managers, and one above it leaves any restart cap unreachable. Restarting the Fleet Manager
   stays a human decision, prompted by the card.
2. **A page the operator flagged is opened automatically by the tier above it** — `flag: true` means
   *"open me"*, and **provenance is read at every tier**. Ruled 2026-09-28 (*"an agent-set
   `flag: true` is never an approval and opens nothing"*) and generalised to every tier on
   2026-11-10, attention card `f8cd8b41`: the 2026-10-30 ruling governs *which* flagged row may
   be opened, not *who* may set the flag. ⚠️ **The consequence is deliberate:** an agent that
   flags its own page gets nothing opened, at any tier, and the round prints a refusal rather
   than a silent `OPEN`. **The surfaces, the rulings and the measured basis have one home —
   `docs/fleet-surface.md` § Approval provenance; read it there.** A flag on
   a page no leg reads is inert, which is the defect `--topic-open` was added to remove.
3. **An approved worker is opened automatically**, up to `spawn.maxWorkerSoft`.
4. **A manager is never opened fresh on the operator's behalf** — not by a loop, not by a
   round, not to fill a gap. Only restarted, or opened because it was flagged — or opened by
   the operator's own `/supervisor:open`, which checks no flag (ruling 2026-11-15: unflagged
   never opens *automatically*: the rounds check the flag before they call it, and the
   command keeps the check on its undecidable-resume arm) — **or, for a goal manager, opened by
   the topic manager that needs it (R10, operator ruling 2026-12-28: a topic manager opens the
   approved goals its own open boxes need, at most 3 per topic and never past the fleet's
   manager ceiling).**

⚠️ **Rule 4 binds every tier.** The fleet tier removed its manager-proposal row on 2026-10-29
(`commands/fleet-drive.md`: *"No manager-proposal row — the round does not propose managers for
unmanaged goals"*). No other tier restores that behaviour under another name.

⚠️ **The fleet tier opens no flagged goal or topic, and that is rule 4, not a retreat from
rule 2.** The round once opened every flagged goal and topic with no live manager; that leg was
retired, so a flagged goal or topic is now opened only by the tier that owns it — the topic
manager drives a flagged goal's rows unless a live goal manager owns it (the topic round starts
one only for an approved goal its own open boxes need, R10), declining `phase:
todo` (the operator's approval inbox, reported `WAITING`). The fleet tier opens nothing itself: the wrapper's
flagged tick opens flagged rows, so a flagged goal or topic reaches the fleet round as a row to
report, never as an open.
Proposing is what rule 4 forbids — asking the operator *which* unmanaged goal deserves a
manager — and a goal with no topic is the operator's own `/supervisor:open --goal`, not
the round's.

⚠️ **The fleet keeper obeys rule 4 trivially: it opens nothing and resumes nothing.** There is
exactly one fleet manager, and a second would be a double writer over every subject. The
report-only keeper cannot create one: its source holds no `restart-worker.py` call, no
`wezterm` spawn and no `os.kill`. `scripts/tests/test_fleet_keeper.py` pins that absence with
a grep, plus a positive control that fires on `restart-worker.py` itself. It reads the
`Fleet Manager` registration only to name the session a card is about.

⚠️ **`flag` carries one meaning tree-wide.** It marks a page the operator wants opened. A leg
that reads it as *"parked / waiting-on-human"* and excludes it inverts the operator's mark; the
parked class needs its own marker, never this field.

⚠️ **The `-spawn` verbs are narrower than their tier, and that is not a contradiction.** `goal-spawn` starts a **worker**; `topic-spawn` no longer starts a goal manager or a worker (there is none) — it is the topic manager ceiling check (`--topic-open`) only. There is no `fleet-spawn` — a topic manager is opened on the **operator's initiative** and the fleet manager performs the open — and no `worker-spawn` at all.

| Tier | Manages | May start | Done condition |
|---|---|---|---|
| **Fleet manager** | every topic manager, and every goal with no topic | a topic manager (on the operator's initiative), a **worker** directly when no lower-tier manager owns it — the round opens no goal or topic | the fleet has no unmanaged subject and no gate it owns is outstanding |
| **Topic manager** | ONE topic's declared goal set and the workers it opens | a **worker**, and the **goal manager** of an approved goal its own open boxes need (R10; at most 3 per topic, never past the fleet ceiling) | every goal in its declared set is terminal, or its workers are all driven |
| **Goal manager** | the workers of ONE goal | a **worker** for an approved task its own open Success Criteria or Definition of Done need (`commands/steps/goal-spawn.md`) — never one for another goal; opened by its topic manager under R10 or by the wrapper's flagged tick | every task of its goal is terminal, or its workers are all driven |
| **Worker** | ONE anchored task | nothing — a worker never opens a session | its anchored task is terminal, or it reports the gate that stops it |

### Manager session names carry their tier

A manager's session name is `<Subject> Goal Manager` for a goal and `<Subject> Topic Manager`
for a topic, minted by the wrapper's open endpoint (`ManagerName` in `bborbe/claude-wrapper`
`pkg/manager_name.go`), so the tier is readable from the tab bar, the session registry, a fleet
table and a gate card without opening the page. `Fleet Manager` is the one fixed name.

**Transition rule — a live manager keeps its name.** Every lookup accepts the legacy bare
`<Subject> Manager` as well as both tier-qualified forms, so a manager opened before the rename
is still found, resumed and jumped to rather than duplicated. A resumed or restarted manager is
re-minted under the new name; nothing is renamed in place while running. The consumers that
strip the suffix (`fleet-board.py`'s `manager_name_candidates`, `park-nudge.py`) try all three
forms.

### Capability matrix

**Who manages whom, as one table.** The operator sits above every row (see the paragraph
below the chain).

| Tier | Can manage |
|---|---|
| Fleet manager | topics, goals, tasks |
| Topic manager | goals, tasks |
| Goal manager | tasks |
| Worker (task) | nothing |

### The nearest-live-manager chain

**Every row is managed by its nearest live manager above it**, and a tier that is missing is
skipped — the chain is walked, not assumed:

- a **task with a goal** → the goal's manager; else the goal's declaring topic manager; else
  the fleet manager;
- a **task with no goal, listed under a topic** → that topic's manager; else the fleet manager;
- a **goal** → its topic's manager; else the fleet manager;
- a **topic** → the fleet manager.

"Live" is `claude-wrapper owner`'s verdict, never a page's `claude_session_id` alone: **live** means
`owner` (§ Owner below), **gone** means `not-owner`, and **`cannot-tell` hands nothing over** —
the walk stops at that rung. `claude-wrapper owner`'s `keeper_for()` is the one implementation; a
keeper, a filter and a round ask it rather than re-deriving the chain.

**Takeover is open workers only.** When a manager goes `not-owner` the next live tier keeps its
still-open rows alive, nudges them, answers their gates and reaps the finished ones — and opens
**no new worker** for that subject. New work on a goal whose manager is gone is reported
`WAITING`; only a goal manager opens its goal's workers. When the lower manager reads `owner`
again the rows go back to it, and a tier never acts on a row whose nearest lower manager reads
`owner`, so no row is driven twice.

**A shared resource is arbitrated by a topic-page lock, not by the tree.** A topic page may
declare a resource in a `# Resource Locks` section (`docs/resource-locks.md`); a goal manager
checks that lock before it starts or nudges a worker that uses the resource, and a goal that is
not next renders `WAITING` naming the holder. The lock is `claude-wrapper resource-lock` (`pkg/resourcelock`) — it is what
lets each goal manager stay within its own authority and still not collide on one GPU.

**A crashed manager is restarted; a deliberately closed one is not.** A loop reading `STOPPED`
(`claude-wrapper manager-liveness --stop` wrote `<slug>.stopped`) is a decision: the tier above takes over
its open workers and never resumes it. An `ABSENT` session is restarted, as it always was.

⚠️ **The operator is above the fleet manager.** The chain does not stop at the fleet: the
operator is its top, and **the attention board is the operator's inbox**. A question goes first
to the nearest live manager, who answers it when policy allows; only operator-only decisions
(approvals, irreversible or production-touching actions, scope calls) become cards. The session
that needs the operator posts its own card directly to the board and tells its manager it is
waiting — no hop-by-hop relay, and no manager posts on another session's behalf.

⚠️ **The tree starts at whatever level exists.** Not every piece of work needs a goal or a
topic: a worker whose task has no goal is managed by the nearest existing ancestor — its
topic's manager if the task sits directly under a topic, otherwise the fleet manager. A goal
with no topic is managed by its own manager when one is live, and by the fleet manager when
none is. `docs/fleet-surface.md` § Which manager owns a subject is the canonical statement of
that fallback.

⚠️ **A worker whose task declares a goal is parented to that goal's manager first.** A live
goal manager owns the worker; when it is `not-owner` the declaring topic manager takes over
(§ The nearest-live-manager chain), and only a goal with no live manager and no live declaring
topic reaches the fleet manager. A goal-less task listed directly under a topic parents to that
topic, and a task whose `managed_by` names a topic parents there too.

⚠️ **`topic-*` commands hold no `spawn_agent` tool.** The topic manager drives each declared
goal's rows through the goal-drive act leg and starts only **workers**, through
`/supervisor:open --task`, whose resume and spawn branches already carry the hold check, the
liveness guard and the spawn-recipe rules. Handing the topic tier its own spawn tool would
create a second, unaudited route to a session — the exact failure `commands/open.md` § Step 2C
exists to prevent.

## Keep-alive

**This section is the single home of the keep-alive contract:** which tier keeps which session
alive, what counts as an owner, and what happens to a session nobody keeps. Every other file
that touches it points here and carries only its own commands, flags and thresholds —
`agents/topic-drive-act.md`, `agents/goal-drive.md`,
`commands/topic-drive.md`, `commands/topic-loop.md`, `commands/open.md`,
`docs/fleet-surface.md` § Which manager owns a subject, `pkg/open_tab.go`'s topic ceiling,
the worker decider (`pkg/worker_keepalive_decider.go`), the topic keep-alive
(`pkg/topic_keepalive.go`) and `claude-wrapper owner`.

**Keeping a session alive is one act at every level: when the session dies or its loop lapses,
its keeper resumes the same `claude_session_id`.** It never opens a second session on that
subject — two sessions on one subject are a double writer.

### The chain

| Level | Opened by | Kept alive by | Mechanism | Guard |
|---|---|---|---|---|
| **Fleet manager** | the operator | **the operator** | `claude-wrapper fleet-keepalive` reads the digest, never the heartbeat; `claude-wrapper fleet-keeper` (`pkg/fleetkeeper`) posts one card after 40 min `stale`, and resumes only on the operator's `resume it` answer | report-only — rule 1's one exception (§ The three tiers) |
| **Topic manager** | the fleet manager, on the operator's initiative | the **wrapper's keep-alive tick** (the round's leg retired in v0.367.0, `0bfff171`) | the wrapper's keep-alive tick (`main_keepalive.go` → `pkg/topic_keepalive.go`), whose two probes are `claude-wrapper owner`'s ownership verdict (still Python) and the loop state, read through `claude-wrapper manager-liveness --state` — the Go subcommand, so no Python sits on that half; page selection is `pkg/keepalive_page_filter.go`, for every topic page it selects — every verdict but `loop-stopped`, never filtered on `claude_session_id` | 3 resumes in 30 min → `crash-loop`, escalate once |
| **Goal** | its declaring topic's manager, or the operator through the flagged tick | its **own round**, while it reads `owner`; otherwise the **wrapper's flagged tick** (an `ABSENT` session is resumed) | `pkg/flagged_rows_vaultapi.go` (`claude-wrapper flagged-rows`) emits an `open-manager` row for an eligible operator-flagged page and the wrapper opens or resumes the goal's manager; `claude-wrapper keeper-census` reports that keeper. The topicless-goal keeper (`topicless-goal-keepalive.py`) was retired with the goal-manager tier (2026-11-24) — it had become a refusing stub | ⚠️ **`STOPPED` is a decision, never a lapse** — a stood-down goal manager is not resumed and the tier above takes its open workers; a keeper never opens a goal manager (`claude-wrapper flag-provenance`: an agent-set flag opens nothing) |
| **Worker** — task with a goal | its **goal's own manager**; without one, its declaring topic's manager | its **goal manager's round** while that manager reads `owner`; else its **declaring topic manager's round**; else the **fleet round** | `claude-wrapper owner` `keeper_for()` picks the tier; `agents/goal-drive.md` auto-resume gate runs inside the keeper's round, and the last resort is the native worker decider (`pkg/worker_keepalive_decider.go`, the wrapper's keep-alive tick) | `last_auto_resume` cap on the manager tier, `worker--<slug>` cap on the fleet tier; the worker decider returns `jump` for a row any live lower tier owns, so two tiers never resume one row |
| **Worker** — task with no goal | the fleet manager, or the topic manager listing the task | the **wrapper's keep-alive tick** | `pkg/worker_keepalive_decider.go` | `worker--<slug>` cap; a task with no recorded id is reported, never opened |
| **Background sub-agent** | its worker | **no keeper, by decision 2026-11-08** | — | it dies with its parent session, so a worker never parks a wait on one |

⚠️ **A worker crash loop is a manager decision, and no card reaches the operator.** A crash
loop is by definition already stopped, so the worker decider's card recommended
`keep stopped` — the state the row is in — and asked the operator to ratify the no-op the
system performs on its own: 189 cards in 24 h, not one answered. `post_card()` therefore
refuses a card whose recommendation equals the row's current state, which suppresses the mint
for **every** row whatever its parentage. The `crash-loop:` row in the keep-alive hand-back is
the channel, and the fleet round carries the action — restart or resume the goal's manager
through the same `lapsed-managers` mechanism, or reap/stand down the worker. A row whose goal
manager is dead is manager-owned all the same; a goal-less row is the fleet leg's own. Asking
the operator to decide a resume the manager tier is already obliged to make is the defect this
boundary removes.

Infrastructure outside the session tree is owned by **launchd** (the `claude-wrapper` daemon,
the attention watcher, the model-free gate loop) and cluster work by its **controller**. Those
are kept alive; they are just not kept by a session.

### Owner

**Owner:** a manager owns a subject only when its session reads `LIVE` and its loop reads `OK`, `WORKING`, `LAPSED`, `IDLE` or `STALE`.
`WORKING` (no round, but the transcript moved), `IDLE` (armed, no round and no work) and `LAPSED` (the arm file past the hard cap while the transcript still moves) still hold the subject, so no second writer is opened for them — a lapsed manager is demonstrably alive, so a second writer onto it is the hazard, not the fix.
A loop reading `STOPPED` is **not** an owner: the session may still run, but the round that would keep its workers alive is exactly what stopped.
A loop reading `SLEEPING`, `UNARMED`, `INVALID` or `WRONG-BRANCH`, or a probe that cannot answer, is **cannot-tell** — never `not-owner`: the session may still run, and handing the subject on during a deliberately-idle or unreadable read is how a second writer lands on a live one.
`EXITED` carries no verdict of its own: an `ABSENT` session is already `not-owner` before the loop is consulted, and a `LIVE` session beside it falls through to `cannot-tell`.
The session is read with `claude-wrapper liveness-oracle --check`, the loop with
`claude-wrapper manager-liveness --state`.

⚠️ **`claude-wrapper owner` is this definition's one implementation, and every keeper and filter
resolves ownership through it.** The worker keep-alive, `topic-keepalive.py`,
`gate-owner-filter.py` and the former Python session-scope (now `claude-wrapper session-scope`) each used to combine the two signals themselves,
and they disagreed: the worker keep-alive read the session alone, so a manager stood down with
`/supervisor:stop` (session `LIVE`, loop `STOPPED`) still counted as an owner there, its worker
was deferred to a goal round that had stopped, and nothing kept it. The resolver returns one of
three words — `owner`, `not-owner`, `cannot-tell` — and a caller chooses its ACTION from those,
never a second ownership verdict from the raw facts:

- **`owner`** — session `LIVE` **and** loop `OK`, `WORKING`, `LAPSED`, `IDLE` or `STALE`.
- **`not-owner`** — loop `STOPPED` (a deliberate stand-down, whatever the session reads),
  session `ABSENT`, or no session recorded on the page. This is the only answer that licenses a
  caller to hand the subject to another keeper.
- **`cannot-tell`** — an unreadable probe, a loop record on another tier (`WRONG-BRANCH`), **and**
  the loop states that mean "deliberately not running": `SLEEPING` (date-gated), `UNARMED`
  (nothing ever armed it) and `INVALID` (a record that cannot be read). Never read as
  `not-owner`: handing a subject on during a failed read is how a second writer lands on a live
  one.

`EXITED` adds no verdict of its own: an `ABSENT` session is already `not-owner` before the loop is
consulted, and a `LIVE` session beside it falls through to `cannot-tell`.

**A `cannot-tell` hands nothing over on a failed read — but two of its causes prove no keeper is
running, and those continue the walk.** The keeper chain (goal manager → declaring topic →
fleet) stops at a `cannot-tell` rung for every failed read and for `SLEEPING`. It continues for
`UNARMED` (nothing has ever armed it) and `WRONG-BRANCH` (the record lives on another tier):
both are definite facts, not failed probes, so handing the row up cannot land a second writer on
a live manager. `SLEEPING` is deliberately not running and re-arms at its instant, so its
workers are **reported as deliberately not running and are not handed up** — a row waiting on
its own clock is not an orphan, and handing it up would risk a second writer when the goal
wakes. The bucket list lives in `pkg/ownership_resolve.go` as `handsUpReasons`; the census's
`goal-rung-cannot` count is the number of `in_progress` goal pages this affects.

### Adopt or close

**A session no tier keeps is adopted or closed.** The tier above takes it on as a keeper, or
it is closed; it never stays live and unkept. A worker whose task is terminal or deferred is
reaped by its goal round or by the Go close path (`close-worker`); a manager whose subject is terminal,
or that was stood down while its session lives, is closed so its workers fall to the fleet.

**The stood-down half is implemented, in the fleet keep-alive leg.** `claude-wrapper manager-liveness
--stood-down-past <MINUTES>` selects a manager whose loop has read `STOPPED` past the bound
(60 min — a fixed bound, no longer "4× the round's cadence": the goal tier arms no cadence now), and the wrapper's keep-alive tick joins each row to
session liveness, hands the page over, proves the handover through the close path's own
`page_verdict`, and closes. ⚠️ **The marker outlives the session it describes** — measured
2026-11-09, 83 `.stopped` markers against 2 whose session was still `LIVE` — so the liveness
join, not the marker, is what makes a row a close candidate. ⚠️ **Closing a stood-down topic
manager is the first step of a chain, not a single-step fix**: the topic page becomes
`fleet round` but its goals stay unkept, because a goal whose declaring topic has no live
armed manager reads `"declaring topic(s) have no live armed manager"`
(`claude-wrapper keeper-census` `KeepersOf()`). **One keeper does reach such a goal: the
wrapper's flagged tick.** When the goal page is operator-flagged and eligible
(`claude-wrapper flag-provenance` `flag_admits()` **and** `claude-wrapper flagged-eligible` `eligible()`),
the tick emits `open-manager` for it and opens or resumes the goal's manager, so the census
reports `wrapper flagged tick` and the row is kept. An unflagged or agent-flagged goal has no
such resumer here; the other opener is the topic round's R10 start step
(`commands/steps/topic-start-goals.md` — an approved goal that closes a named open item of its
declaring topic); a `cannot-tell` declaring topic, and a declaring topic whose
session is live, are never handed on — the first is the second-writer guard, the second is the
tick's own `open-manager` condition.

⚠️ **The handover no longer strands the page — the `STOPPED` rule is what keeps the chain
open.** § 1 selects on `claude-wrapper owner`'s verdict through the keep-alive tick's page filter
(`pkg/keepalive_page_filter.go`) and
refuses only `loop-stopped`, so a page this leg has handed over **stays in the population**
unless it still carries its `.stopped` marker, and a re-manageable topic gets a replacement
manager. A `STOPPED` topic is still never re-opened,
so for one of those the goals stay unkept — a round must not report them kept after a close on
the assumption that it follows. The one exception is the flagged tick above: a goal the operator
flagged is kept when its declaring topics are a definite `not-owner` **and** none of them records
a live session — the tick's own `open-manager` branch fires only when the subject has no live
manager, so a live topic that merely stopped its round is not a resumer.

### Three invariants

- **Restart is not open.** A restart resumes a session that already has a subject and a
  recorded id, so it decides nothing new and runs automatically; an open creates supervision
  and is the operator's act. The rulings are § The three tiers, rules 1 and 4.
- **The flag gates an open, never a restart.** The design is that a crashed manager is resumed
  without a flag; today a goal's crashed manager is **not** resumed — nothing covers it (the
  `--branch goal` keep-alive is retired, `docs/fleet-surface.md:1238`, and the topicless-goal
  keeper was retired with the goal-manager tier on 2026-11-24), so it comes back only when the
  operator flags the goal for the wrapper's flagged tick. This states what ships today; the
  automatic path is a follow-up.
- **The per-topic N start cap holds again (2026-12-28).** The topic manager starts the goal managers its own open boxes need, at most 3 per topic (`topicstart.DefaultPerTopic`) and never past the fleet's manager ceiling; `claude-wrapper topic-start decide` is the decision and `commands/steps/topic-start-goals.md` the round's step. `scripts/topic-spawn.py` stays deleted.

## Command → tier

Each command maps to exactly one tier. "Never run from" states the same boundary from the
other side.

| Command | Tier | Never run from |
|---|---|---|
| `/supervisor:fleet-loop` | fleet manager | worker; topic manager (use `topic-loop`) |
| `/supervisor:fleet-status` | fleet manager | worker |
| `/supervisor:fleet-drive` | fleet manager | worker; topic manager (use `topic-drive`) |
| `/supervisor:fleet-workers` | fleet manager | worker |
| `/supervisor:fleet-verify` | fleet manager | worker; topic manager (use `topic-verify`) |
| `/supervisor:fleet-triage` | **Fleet Pusher** or **Fleet Triage** — a dedicated session the operator opens and names `Fleet Pusher` or `Fleet Triage`, doing nothing but this. One pass over every live session: classify, close, drive (including the guarded pane wake), card. Folds every manager into four lifecycle buckets (Step 4m). Checks why each flagged row is not running and restarts the ones whose wait is over (Step 4f). Ends green only on the set `commands/steps/fleet-triage-verify.md` § *Green requires* states — zero stuck, uncarded, finished-but-open and no-loop, every live session accounted for, a verified managers census with nothing unresolved, harmed or restore-failed, and every flagged row settled | **Fleet Manager** (it must stay shallow, and a fleet-wide pass with its pane reads fills the manager's context until it can no longer do its own job); worker; topic manager (use `topic-drive` — it serves one subject) |
| `/supervisor:topic-loop` | topic manager | worker — arming it collapses the two roles silently |
| `/supervisor:topic-status` | topic manager | worker |
| `/supervisor:topic-drive` | topic manager | worker |
| `/supervisor:topic-verify` | topic manager | worker |
| `/supervisor:topic-spawn` | topic manager — keeps a topic's declared goals driven | worker — this verb belongs to the topic tier |
| `/supervisor:goal-loop` | topic manager — goal scope | worker — arming it collapses the two roles silently |
| `/supervisor:goal-status` | topic manager — goal scope | worker |
| `/supervisor:task-status` | **any** — a read-only drill-down into ONE task, the row `goal-status` lists | — (read-only, and it reports the task's **owning** session, never the caller) |
| `/supervisor:goal-drive` | topic manager — goal scope | worker |
| `/supervisor:goal-verify` | topic manager — goal scope | worker |
| `/supervisor:goal-spawn` | topic manager — goal scope, spawns a worker | worker — workers never start sessions |
| `/supervisor:goal-answer` | topic manager — goal scope | worker — the topic manager is a tab session and answers its own prompts |
| `/supervisor:goal-drain` | topic manager — goal scope | worker — it serves headless workers only |
| `/supervisor:stop` | topic manager — bare, stands down *this* session's loop; by name, stands down a subject this session owns | worker — bare only; the by-name form stands down the worker's **own** task and refuses any subject it does not own |
| `/supervisor:defer` | topic manager, goal manager — cascades a defer over a subject and every goal and task beneath it, then sleeps the subject's loop and registers the park watch | worker — except on its **own** task; a worker never defers another subject |
| `/supervisor:reset` | topic manager — re-discovers *this* manager's state | worker |
| `/supervisor:fleet-reset` | **the operator** — destructive, confirm-gated; stops every session and clears the fleet's five remembered-state stores, with the task-link strip behind a separate opt-in, and gated on the session reading `ABSENT` | every manager and worker — a fleet-wide stop is the operator's act, never a session's; it also must not be auto-invoked |
| `/supervisor:open` | fleet manager, topic manager — resolves a name, then jumps, resumes or spawns | worker — workers never open sessions |
| `/supervisor:open-a2a` | fleet manager, topic manager — resolves a name, then creates the worker on the a2a-worker-controller (the backend chosen by the row's `target:`) | worker — workers never open sessions |
| `/supervisor:worker-drive` | worker — drives its own anchored task | any manager — a manager moves workers with `goal-drive`, never by driving a task itself |
| `/supervisor:restart` | fleet manager, topic manager — restarts ONE worker or ONE manager, in its own role colour, and tells a manager to re-arm its loop | worker — resuming a session is dispatch, and the script refuses `busy-target` for a session restarting itself |
| `/supervisor:worker-restart` | fleet manager, topic manager — **DEPRECATED alias for `/supervisor:restart`, and the one exception to the prefix rule: `worker-` names the TARGET, not the invoker** | worker — same as `/supervisor:restart` |
| `/supervisor:slash` | fleet manager, topic manager, and any tab session the operator types it in — delivers one allowlisted slash command (`/reload-plugins`, `/compact`, `/mcp reconnect`, `/effort`, `/model`, `/color`, `/rename`) to named sessions or `--all` | worker — changing a peer session's model, effort, colour, name or context is dispatch |
| `/supervisor:read-guides` | any | — |
| `/supervisor:jump` | any | — |
| `/supervisor:close` | any | — |
| `/supervisor:who-needs-me` | any | — |
| `/supervisor:who-needs-my-help` | any — sweeps every live session and reports; its one outward action is a `SendMessage` per live manager | — |
| `/supervisor:attention-next` | any — relays the operator's own answer | — |
| `/supervisor:inbox` | any — the operator's own approval queue; relays their approve / reject / later, and never picks a row itself | — |
| `/supervisor:ready` | any — readies ONE named task to the spawn bar (audit → repair → re-audit in a sub-agent), then opens it or escalates | — |

Keep this table in lockstep with `commands/`: a command file with no row here, or a row with
no command file, is a defect. Check it with:

```bash
diff <(ls commands/*.md | sed 's|commands/||;s|\.md$||' | sort) \
     <(grep -oE '^\| `/supervisor:[a-z0-9-]+`' docs/session-tiers.md | sed 's|.*:||;s|`||' | sort)
```

⚠️ **The character class carries digits, and that is load-bearing rather than tidy.** It read `[a-z-]+` until 2026-10-17, which matched every command name then in the table — until `/supervisor:open-a2a`, whose `2` the class cannot match. The row was added, the pattern returned nothing for it, and the diff above reported a command file with no row *because of the checker's own regex* — a false failure whose remedy a reader would look for in the wrong file. Any future name with a digit needs this class, not a new special case.

Empty output is a pass.

## The worker boundary

- **`/supervisor:open` is manager-only.** Opening, resuming or spawning a session is dispatch, and
  dispatch authority is the manager's (`docs/fleet-surface.md` § Session roles). A worker
  never runs `/supervisor:open` — nor `/supervisor:goal-spawn` — and never hands the operator a
  session-opening command.
- **A worker talks to its manager for anything out of scope.** Work outside its anchored task,
  a blocker another session must clear, a content question: the worker sends it to its
  manager over `SendMessage` and stays on its own task. Permission prompts are the exception —
  a peer message cannot release a harness gate, so a worker answers those in its own tab.

The full worker-side rule is the global rule `worker-does-not-open-sessions`
(`~/.claude/claude-md-rules/worker-does-not-open-sessions.md`); the two bullets above are the
summary a session needs to pick its commands, not a second copy of the rule.

## Handing the operator a pane — jump links

When a manager or fleet session needs the operator in another session's pane, it hands over
a link, never a tab id.

- **Generate it, one line per pane:** `claude-wrapper jump-link <pane-id>`
  (`--label` prefixes the pane title). The subcommand is the Go port of the retired
  `scripts/jump-link.py`; `claude-wrapper` is on PATH in a command's Bash, so no
  `CLAUDE_PLUGIN_ROOT` prefix is needed. With the local
  fleet-jump server configured it prints
  `http://127.0.0.1:1337/jump?pane=<N>&t=<token>`, followed with SHIFT+CMD+click; without it,
  the `/supervisor:jump <N>` command. Either way the line is usable as printed.
- **Never hand-build the URL.** The token lives in `~/.claude/secrets/jump-token` (0600) and
  the server refuses a request without it — a hand-typed link with no `t=` returned
  `Forbidden — Missing or invalid token` (2026-09-23). A hand-built link is either broken or
  copies the token somewhere it should not be.
- **`/supervisor:jump` is the executor, not an emitter.** It *follows* a pane id; the
  managers' status commands emit links and never run it themselves.
- **A session started before a plugin update keeps the command text it already loaded** — so
  it can still hand over the old form after the plugin changed. ⚠️ **A manager needs *another*
  session to pick up the version, and the route it offers is `/supervisor:restart <sid>` —
  `/reload-plugins` only where no addressable session exists.** The probe, the route rule and
  the two checks that do *not* discriminate have one home: `docs/fleet-surface.md` § A plugin
  install does not reach a running session. Read it there; it is not restated here.

The row format each status table uses for these links is `docs/fleet-surface.md` § Sweep
output — the fleet table.

## The manager boundary

- **A manager is never started in a worker session.** ⚠️ **Starting a *topic* manager is the
  operator's decision — the fleet manager performs the open. A goal manager is opened by its
  topic manager for an approved goal the topic's own open boxes need (R10, 2026-12-28), or by
  the wrapper's flagged tick on an operator flag** —
  `docs/fleet-surface.md` § Session roles is the canonical statement.
- **A manager does not execute a worker's task.** It spawns, drives, answers and reaps
  workers; the task's work happens in the worker's own session.
- **The goal scope (the topic manager's goal round) starts or resumes a worker on a vault task with `/supervisor:open --task`** —
  the path that reads the task's recorded session and writes it back. Reach for a bare
  goal-spawn (a direct `spawn_agent` call) **only** when the brief has no task file;
  `commands/goal-spawn.md` is the canonical statement of that split. ⚠️ **This is a rule
  about dispatching a worker onto a task — it is not a general ban on `spawn_agent`.** Two
  documented direct-call paths sit outside it: the loops execute the rows their sweep already
  decided directly (`commands/goal-loop.md` § Procedure, the `To open` and `To resume`
  bullets; the act leg it runs is the `supervisor:goal-drive` agent, `agents/goal-drive.md`),
  and continuing an exited headless worker is a direct call by design
  (`docs/fleet-surface.md` § A headless worker exits at turn end). Neither is a hand-rolled
  dispatch. ⚠️ And it is a **policy, not a gate** — the same caveat `docs/fleet-surface.md`
  § Session roles attaches to the worker-side prohibition, so do not go hunting for an
  enforcement that does not exist.
- **The goal round files the task an undriven SC/DoD box needs, and routes it by its door** —
  goal-round row 4d (`commands/steps/goal-plan-undriven.md`, decision in
  `claude-wrapper undriven-plan`). At most one file per goal per tick. A two-way row it filed
  is decided by round step 4f (`commands/steps/manager-approve.md`) like any other; a one-way row
  waits on the round's approve card; a wide-reach row gets a `### Decision:` block and a
  talk-through. What a manager may approve, and what stays the
  operator's, is `docs/fleet-surface.md` § Approval provenance. A **manager-measurable**
  box — one whose proof is a single read-only command or vault read the manager runs itself
  (a count, a measurement, "All Success Criteria checked", "Goal page synced") — is never
  filed: the decision returns `manager-ticks` and the manager measures and ticks it with the
  command and quoted result on the box line, and a row whose whole box text restates closing
  (`UndrivenClosingRestatements` in `pkg/undrivenplan.go`) is refused even when the payload
  asks for `proposal: create`.
- **A topic manager starts the goal managers its own open boxes need (R10, operator ruling 2026-12-28).** The decision is `claude-wrapper topic-start decide`, the round's step is `commands/steps/topic-start-goals.md`: an approved goal that closes a named open item of the topic and has no live manager gets its goal manager started, at most 3 per topic and never past the fleet's manager ceiling; everything else is refused with a named reason. The wrapper's flagged tick still opens a flagged goal manager. The topic manager still drives each declared goal's rows through the goal-drive act leg — skipping any goal whose manager reads `owner` (§ The nearest-live-manager chain), and taking over only the OPEN workers of a goal whose manager is gone. The old `topic-spawn` goal-start path (`/supervisor:open --goal`, the five refusals `goal-not-in-scope` / `goal-not-startable` / `goal-terminal` / `goal-unflagged` / `manager-cap`, and the per-topic N ranking) stays retired — the start lives in the round's own step, not in `topic-spawn`.
