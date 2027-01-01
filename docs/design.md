# How the supervisor system works

The one-page design of the system: its parts, its rules and what we want to change. Details live in
the pages linked at the end. If a detail page disagrees with a rule marked **Yes** in section 4, one
of the two is a defect.

**Status:** agreed by the operator on 2026-12-28. This page changes no behavior. Each rule says whether it holds today.

## 1. Purpose

Bring every approved topic, goal and task to done as quickly as possible, with as little operator
attention as possible.

**Done** means that every closing box is met: Success Criteria and Definition of Done on a task or
goal, Success Criteria and Completion Gate on a topic. Child items only track the work.

Not the purpose: keeping sessions busy, or starting as much work as possible.

## 2. Big picture

```
                        operator
                          ▲ │
                questions │ │ answers, approvals
                          │ ▼
                   attention board
                          ▲ │
                          │ ▼
  fleet manager ── topic managers ── goal managers ── workers
        ▲                 ▲                ▲              ▲
        └─────────────────┴─── wakes, resumes, closes ────┘
                          │
                  background service ── reads ──► pages (topic, goal, task)
```

Managers and workers write their progress to the pages. Reviews, builds and releases happen outside
this picture; the system only waits for them.

## 3. Parts

| Part | Owns | Never does |
|---|---|---|
| **Pages** in the vault | Goal sentence, boxes, plan, evidence. The only truth about progress. | – |
| **Background service** (`claude-wrapper`) | Sessions: opening flagged work, waking, resuming, closing. Uses no model. | Judge whether a result is good |
| **Attention board** (`attention-controller`) | Every question to the operator, and its answer | Decide |
| **Worker** | One task, from plan to evidence | Open other sessions |
| **Goal manager** | One goal: every box has work that closes it | Do the task's work itself |
| **Topic manager** | One topic: every box has a goal or task that closes it | Do the task's work itself |
| **Fleet manager** | Everything without its own manager, conflicts, shared bottlenecks | Do the task's work itself |

Topic and goal managers are both fixed parts of the design. What they may open is rule R10.

## 4. Rules

Refer to a rule by its number instead of repeating it.

| # | Rule | Holds today |
|---|---|---|
| **R1** | Only the closing boxes decide whether an item is done; child items never do. One safeguard on goals: a recorded final measurement that says NOT MET, or cannot be read, keeps the goal open even when every box is ticked. | Yes: [goal-closure.md](../commands/steps/goal-closure.md) |
| **R2** | A box is either open or proven. Proven needs evidence that was read, not remembered. | Partly: managers tick a box only on evidence they read in the same round ([goal-closure.md](../commands/steps/goal-closure.md)); a box that someone ticked without evidence is reported, not reopened |
| **R3** | Every open box has someone responsible and a credible way to prove it. | Partly: goal rounds look for uncovered boxes, topic rounds do not create the missing work |
| **R4** | Every unfinished piece of work has a next trigger: it runs, it can start, or it waits for something named. | Partly: some waits give no reason |
| **R5** | Work that waits is not restarted before its trigger changes. | Partly: some waiting tasks are reopened again and again |
| **R6** | Approved work that is needed and can start does start, without another question. | Partly: only if a round notices it |
| **R7** | Production, irreversible and credential steps are asked one by one, just before they run. No plan approval covers them. | Partly: workers follow it as a written rule, and some commands are blocked by hooks; nothing stops a worker at every step marked `production-touching` |
| **R8** | Only the operator changes what a box says, a goal sentence or the limits of an approval. Ticking a proven box is not such a change: managers tick the boxes of their own topic or goal, workers those of their own task. | Partly: managers ask with one card ([goal-recheck.md](../commands/steps/goal-recheck.md)); a worker may still move or correct a criterion of its own task ([worker-drive.md](../commands/worker-drive.md) step 5) |
| **R9** | Healthy means that the last round finished recently. A sign of life is not enough. | No: a loop can stop while its check still reads OK |
| **R10** | A manager opens the approved work that its own open boxes need: a topic manager opens goals, a goal manager opens tasks and their workers. It opens nothing for another topic or goal. | Yes: goal managers open their workers; a topic manager starts the goal managers its own open boxes need (`claude-wrapper topic-start decide`, `commands/steps/topic-start-goals.md`), at most 3 per topic under the fleet's manager ceiling |

"Running", "ready" and "waiting" describe **work**, not boxes: part of a box can be running while
another part waits.

## 5. Flows

**A goal**

1. **Plan:** each box gets work that closes it, a proof and an earliest date.
2. **Approve:** the operator says yes.
3. **Run:** approved work starts when nothing blocks it.
4. **Prove:** the manager reads the evidence and ticks the box.
5. **Close:** when every box is proven and no final measurement says NOT MET, the goal closes.
   Leftover tasks do not hold it up.

A topic works the same way, with goals instead of tasks.

**A question:** a session asks. The responsible manager answers if it may. Otherwise the question
becomes one card on the board, and the answer goes back to the session that asked.

**A wait:** the session records what it waits for and until when, and may then end. The service
brings it back when that changes or the date is reached. A missed date means "look again", not
"restart".

## 6. When something fails

This is the intended behavior. It does not hold in every case today.

| Failure | What should happen |
|---|---|
| A worker or manager session dies | The same session is resumed |
| The fleet manager dies | The operator gets a card; it is not restarted automatically |
| An answer does not reach its session | It is reported as not delivered |
| An outside service is down | The work waits with a named reason (R4) |
| A box cannot be met as written | One card with a proposed new wording (R8) |

## 7. How we know that it works

| Question | Measure |
|---|---|
| Do goals finish quickly? | Median time from start to finish |
| Do goals stand still? | Share of goal time with no task running, split into not approved, not written and not started |
| Does it cost too much attention? | Prompts to the operator per delivered result |
| Is work restarted for nothing? | Restarts without a changed trigger |

**First trial, 2026-12-28 23:40 to 2027-01-01 20:08 (92.5 hours)**, on one goal (*Every Agent Stage
Pool Reports Its Queue Depth, Age and Time to Drain*):

| Measure | Before | Trial |
|---|---|---|
| Avoidable standstill | 100% of 68.2 days (trial goal); at most 59% (all goals, 30 days) | about 10%: 9 h of 92.5 h; about 70% if the postponed question counts |
| Results delivered | 0 | 2 of 3 tasks, 3 of 4 criteria |
| Operator prompts per result | 1.9 (all work, 2026-W52) | 9 (18 prompts, 2 results) |
| Time from approval to all tasks running | never started in 68.2 days | 61 minutes |

Whether the postponed question counts in the standstill is not decided. The postponed question is
about the runaway alert test that could have run during the wait for the monthly drain (about 55 h
from 2026-12-29 18:04); it was asked on 2027-01-01 instead of 2026-12-29 and did not delay the
trial, because the drain was needed anyway.

## 8. What changes

**First trial (2026-12-28 23:40 to 2027-01-01 20:08):** the proposed first step — *approve the
goal once, with its plan* (flow step 2) on **one** goal, with the commands that exist today; the
approval names what is allowed, what is excluded and a budget; no code changes for it — ran on
*Every Agent Stage Pool Reports Its Queue Depth, Age and Time to Drain*. Approving the plan once
worked, but it did not start the work by itself. The readings are in section 7. On 2027-01-01 the
operator decided: **adjust — fix the causes, then one more trial** (card
`09b751f5864108460fa22b83b6d3a0d6`). The approach is not in use for all goals, and the second
trial's goal is not chosen yet.

**Decided by the operator on 2027-01-01, for the second trial, not built yet:** the four causes the
first trial showed, each with its fix:

| Cause in the first trial | Fix | Code |
|---|---|---|
| A worker was reopened while its operator card was open, although its date had not changed | An open operator card holds the worker even when its date is reached; its own task, before the second trial starts | yes |
| The trial goal slept and its manager never came back | The trial goal gets the operator's flag together with the plan approval; only flagged goals reopen by themselves (operator, 2026-11-15) | no |
| The manager did not see the trial: it watched only its own tasks | It reads the log of the trial goal at least once a day and logs each event, without waiting for a wake-up | no |
| Questions came late or twice | The plan card lists every risky step and every question known in advance; each task passes its readiness audit first | no |

**Built during the first trial:**

- a safety hook that hangs refuses quickly instead of blocking for ten minutes
- a reopened task already in execution skips the readiness audit (operator, 2026-12-29)

**Decided by the operator on 2026-12-28, not built yet:** inside an approved plan, one worker per
*part* of a box instead of one per box, and all missing tasks created at once instead of one per
round. Outside an approved plan, today's stricter limits stay.

**Built (2026-12-29):** topic managers start the goal managers that the topic's open boxes need
(R10) — `claude-wrapper topic-start decide`, the topic round's row 6
(`commands/steps/topic-start-goals.md`). The limit on managers running at the same time stays: at
most 3 goal managers per topic, never past the fleet's manager ceiling.

**Not decided yet, each one separately:**

- the service checks open boxes itself and starts approved work (R3, R6)
- one common guard against restarts without a reason (R5)
- health measured by finished rounds (R9)
- no fixed fleet round, only events and a slow catch-up pass
- a wait's trigger must be one that something really watches, not only one that is named (R4):
  parked workers were reopened late several times (7, 7 and 13 minutes, then 3 h 14 min), and one
  wait on automated tests would never have ended
- before the approval card goes out, each task needs a row that names its box (R3)
- a reopened worker should not audit its plan again in the planning step; the readiness audit
  already skips it
- a card states everything its command does, and related steps are asked together (R7 asks
  production steps one by one); production steps made up most of the prompts
- a deploy service with an outdated checkout reports success and deploys the old version, which
  cost one extra restart card each time
- a criterion that needs a rare real event (a monthly drain) decides the end date of the whole
  goal; the plan should say so before the approval

## 9. Details

- Who may run what: [session-tiers.md](session-tiers.md)
- How progress is measured: [session-progress.md](session-progress.md)
- How waits work: [parked-waits.md](parked-waits.md)
- How sessions are opened: [open-endpoint.md](open-endpoint.md)
- How managers are woken: [sweep-gate.md](sweep-gate.md)
- How questions reach someone: [worker-question-routing.md](worker-question-routing.md), [permission-allowlist.md](permission-allowlist.md)
