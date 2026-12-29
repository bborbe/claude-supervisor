# Attention and delegation — how a manager hands operator work to the operator

The single home for what a manager does when it finds work **only the operator can do** inside a task it drives. [`role-mode-matrix.md`](role-mode-matrix.md) decides a task's `role` from its body (Rule 1) and how a `role: human` row opens (Rule 4); its **Rule 5** carries the size test and points here. This file explains the shapes the test routes to, the channels each uses, and who closes each. It cites the matrix and [`fleet-surface.md`](fleet-surface.md) by section and restates neither.

Operator ruling, 2026-11-20: *"if it's very small, maybe the attention board card is fine, but for everything bigger that the manager wants to delegate to the human, we create dedicated tasks."*

## 1. What attention is

**Attention** is one answer the operator gives, once, to a question a session cannot settle itself. It costs the operator a read and a click, and it leaves nothing behind but the answer.

Example: a worker asks *"merge PR #41 now that CI is green, or wait for the Friday batch?"* — the operator picks an option on the board and is done.

## 2. What a human task is

A **human task** is a vault row with `role: human` (matrix Rule 1): work that needs the operator's hands, presence, or a judgement reserved to them, and that **takes more than one answer or leaves an artifact** — a registration, a created account, a stored credential, a signed document. It is tracked, it carries its own Success Criteria, and it opens as the operator's own session (matrix Rule 4).

Example: re-registering a Billomat account — a web login, a form, a mail confirmation, and a new account id to record.

## 3. What an agent task is

An **agent task** is a `role: agent` row (matrix Rule 1's default), run headless (matrix Rule 2). Its body describes work an agent finishes with commands. It may *need* operator input — that input is either attention (§ 1) or a separate human task (§ 2), never an unowned box inside the agent row (§ 6).

Example: routing Billomat invoices to the accounting mailbox — config, deploy, verify — once the account exists.

## 4. The decision table

The test the **manager** applies when it finds operator work inside a row it drives:

> **Does the operator finish it with one answer (about 2 minutes), and does it leave no artifact a row would later have to cite?** Yes → attention card. No → its own `role: human` row.

| Shape | When | Created by | Example |
|---|---|---|---|
| **Attention card** | one answer, ~2 min, no artifact to cite later | `attention-ask post` | approve a merge window; pick between two named options |
| **`role: human` row** | more than one answer, longer than ~2 min, **or** leaves an artifact (account, credential, registration, document) | a new task with `role: human`, listed in the agent row's `blocked_by` | Billomat re-registration; creating the Discord app |
| **`role: agent` row** | the remainder an agent finishes with commands | already exists — the row the manager drives | the invoice routing; the TeamVault wiring |
| **`phase: human_review`** on the row itself | the row's own work is finished and only the operator's verdict on the result is left | the worker's `/vault-cli:complete-task` (see below) — never a card, never a new row | a finished PR the operator decides to merge or send back |

A fragment that fails the test is **split out** of the agent row — never kept inside it as a `(BLOCKING)` checkbox nobody owns.

### Three ways to ask — which one

Operator work reaches the operator in exactly one of three ways. Ask in this order:

1. **Is the row's own work finished, with only the operator's verdict left?** → the row goes to `phase: human_review`.
2. **Otherwise, does it pass the test above?** → an attention card.
3. **Otherwise** → its own `role: human` row.

Operator ruling, 2026-12-12: *"If it's only review, then the human review. If there is work, then the human task."* A review that is itself work — play-testing levels, reading a batch of generated images — is a `role: human` row, not the phase: the phase is a verdict on output that already exists, the row is work still to do.

**Who raises the phase.** The worker does, by running `/vault-cli:complete-task`: its non-interactive path sets `phase: human_review` when boxes stay open (vault-cli `commands/complete-task.md`), so a row left with only the operator's verdict open lands there. A manager never writes the phase. It reads it — [`manager-census.md`](manager-census.md) counts a raised review gate as waiting on the operator — and puts nothing on top: no card and no `role: human` row for the same verdict.

**Read the boxes before trusting the phase.** That path fires on *any* open box, so the phase means "verdict only" when the worker's own boxes are all ticked. A row at `human_review` with work boxes still open is unfinished work under a review label; the manager drives it as unfinished and does not present it to the operator as a verdict.

The manager mid-drive is one of three places the test runs. It also runs **before** the work starts — when a goal's tasks are planned and when a task is created, so the `role: human` row exists up front (vault-cli `plan-goal`, `task-creator`; row shape in vault-cli `docs/task-writing.md` § Human review task) — and **inside a worker's own row**, where the worker does the split bookkeeping below for itself (`commands/worker-drive.md` § Operator work found in the task).

### Worked examples (both 2026-11-20)

- **Billomat re-registration, split out of its routing row.** The routing task carried "re-register the Billomat account" as an operator step. It fails the test — a web login and a mail confirmation, plus a new account id the routing row must cite — so it became its own `role: human` row, and the routing row waits on it through `blocked_by`.
- **Discord-app creation, split out of the discord-verify TeamVault row.** The TeamVault row needed a Discord application created in the Discord developer portal (GUI-only — matrix Rule 1) and its token stored. It fails the test — a GUI session plus a credential artifact — so it became its own `role: human` row; the TeamVault row cites that row's completion and the TeamVault entry's name, never the token.

### Split bookkeeping

When a fragment is split out, the manager:

1. Files the `role: human` row with Success Criteria naming the artifact it produces (e.g. *"TeamVault entry `discord-verify-bot` exists"*).
2. Adds the new row to the agent row's `blocked_by`, and replaces the inline step in the agent row's `# Tasks` with a one-line pointer to it.
3. Records the split as one entry in the agent row's log file with `vault-cli log append "<agent row>" --vault "<vault>" --text "split: <review row> — <why>"`, naming both rows — never into the page's `# Progress` section.
4. Resumes the agent row when the human row reads `completed` — its round reads that status; nobody re-asks.

### A worker's own row

A worker that finds task-sized operator work in the task it is anchored on does the split for itself — it does not wait for a manager round, and it does not post a card on top (the task is the ask; a card as well is one question on two channels):

1. Files the review task: `/vault-cli:create-task "<what the operator does>"`, body shaped per vault-cli `docs/task-writing.md` § Human review task — the link, the numbered questions, the `Artifact:` line. The operator finds it on the board under the Human filter, so it must be finishable from its own page.
2. Runs `vault-cli task add "<its task>" blocked_by "[[<review task>]]"`, replaces the inline step in `# Tasks` with a one-line pointer, and writes one entry in the agent task's log file with `vault-cli log append "<task>" --vault "<vault>" --text "split: <review task> — <why>"`, naming both tasks — never into the page's `# Progress` section.
3. Tells its manager by `SendMessage` — one line naming the review task.
4. Drives every row that does not depend on the review. When none is left, the wait is event-bound on the review task reading `completed`, and the worker parks per `commands/worker-drive.md` § Park a clock-bound session, with `--event "review task <name> completed"`.

The review task lands at `phase: todo` like any new task. That is correct: the operator approves and works it in their own session (matrix Rule 4). The worker never approves, starts, or ticks it.

## 5. The channels and what each is for

| Channel | Use when | Never use for |
|---|---|---|
| **Board card** (`attention-ask post`) | an attention-sized question (§ 4) the operator must answer; a permission or plan gate | work longer than one answer, or that leaves an artifact — that is a row |
| **Human task row** (`role: human`) | operator work that fails the size test | a yes/no the operator could click in seconds — it would sit in the task list for a week |
| **Jump link** (`/supervisor:jump <pane>`) | taking the operator to a live pane holding a modal or wizard only they can drive | deciding anything — it only moves focus |
| **Voice** (`mcp__tts__say`) | announcing a card the operator must act on now | asking anything by itself — every voiced ask is also a card ([`voice-asks.md`](voice-asks.md)) |
| **Pane modal** (`AskUserQuestion`) | a manager answering a prompt the operator typed into its own pane (`/ask`, a typed question), or a round whose attention store is unreachable | a question raised inside an unattended round — `claude-wrapper manager-menu-guard` denies it (reason `round-ask`) and points at the board card |
| **`SendMessage`** | session to session: a worker's scope question to its manager, a manager's nudge to a worker | reaching the operator, or releasing a permission gate — a peer message can do neither |

## 6. Evidence ownership per shape

Each shape closes on evidence a **named** producer creates; no shape closes on a box nobody can tick.

| Shape | Who produces the closing evidence | What it cites |
|---|---|---|
| Attention card | the operator's answer | the card's item id and answered option (`attention-ask poll` → `ANSWERED`) |
| `role: human` row | the operator, in their own session | the artifact its Success Criteria name (account id, TeamVault entry name, document path) |
| `role: agent` row | the agent | its own probes, plus the `completed` status of any human row split out of it |

**Why not a `(BLOCKING)` box.** A `(BLOCKING)` checkbox stays legitimate for a *conditional dependency the row's own executor resolves* — vault-cli's task-writing guidance on `blocked_by` endorses it there. It is wrong for **operator work**: the agent cannot tick it, the operator never sees it as work, and the row stalls. Operator work leaves the agent row as a card (§ 1) or a row (§ 2), and the agent row cites the result.

**A bare `y` is not consent for a question it does not name.** A one-word affirmative answers only the prompt it was typed against. If the operator's `y` lands on a re-registration or any other prompt, it is not an answer to the open question, and no consumer — a manager, a gate, or any other reader of the answer — may read it as one. Treat a bare `y` as consent only when it names, or is unambiguously the answer to, the question it closes.

## 7. What a manager may decide alone

- Apply the size test (§ 4) and pick the shape, without asking.
- File the `role: human` row and do the split bookkeeping (§ 4).
- Post an attention card and poll it.
- Answer a gate on the manager-tier rubric (`agents/gate-answerer.md`) — never an `operator`-tier one.
- Reword or withdraw a card it posted itself.

A manager may **not** answer a card it posted on the operator's behalf, tick a `role: human` row's criteria, or open a session outside its tier ([`fleet-surface.md` § Session roles](fleet-surface.md#session-roles--who-may-start-what)).

## 8. A marked risky step — the worker asks its manager first

A **marked step** is an open `# Tasks` line that starts with `production-touching`: a production, irreversible or credential step. Approving the task, by the operator or by a manager, never releases it (operator, 2026-12-29). The step runs only after an answer on its own card.

**The worker**, when it reaches the step:

1. Drives everything that does not depend on the step first, and collects the other marked steps that will be needed soon, so that one question can cover them.
2. Sends its manager one `SendMessage`: the exact command or action, what it changes, how to undo it, the criterion that needs it, and any safer way it sees. The message ends with `Answer per docs/attention-and-delegation.md § 8`, so that the manager finds its part. Then it goes on with other work.
3. Posts the card once the manager has answered. A command goes through `attention-controller-approve-run`, one card per command, with the manager's recommendation in `--reason`; an action without a command goes through `attention-ask post`. With no live manager, or no answer within one manager round, it posts the card without a recommendation and says so.
4. Runs the step only on `ANSWERED:` with the releasing option. The manager's message is advice and releases nothing.
5. Ticks the line with the evidence at its end, with the full 32-character id: `— card <item id>, answered <time>, ran <time>`.

No question and no card for a step that a standing rule or a standing grant of the operator already releases, such as merging a reviewed, green pull request where the operator allows it: do it and cite the rule on the line. What a grant can never release is in [`standing-grants.md`](standing-grants.md).

**The manager**, when the question arrives, answers in the same turn:

- **Is it needed?** Does an open criterion of the goal need this step now? If not, say so; the worker leaves the step open and does not run it.
- **Is there a safer way?** A dev run first, a dry run, a smaller scope, a backup. If so, name it.
- **Can steps be bundled?** Name the steps that belong into one window, so that the operator is interrupted once.
- **What do you recommend?** One sentence: run it or not, and why. The worker puts it on the card.

Who answers the card follows from its tier (`claude-wrapper permission-tier`), never from this exchange: a `manager`-tier command is the manager's to answer on the card, an `operator`-tier one stays the operator's.

**Counting the misses.** The stop is a written rule; no hook enforces it. Count the marked lines that were ticked without a card:

```bash
base=$(git -C "<vault root>" rev-list -1 --before="<release time>" HEAD)
git -C "<vault root>" diff --no-color -U0 "$base" HEAD -- "<tasks dir>" \
  | grep -iE '^\+[[:space:]]*[-*] \[x\][[:space:]]+(\*\*)?(⚠️ *)?(\*\*)?production-touching' \
  | grep -vE 'card `?[0-9a-f]{32}'
```

Read every line it prints: a step that was dropped, a line that cites the standing rule or grant that released it, or a line that was ticked before and only edited since, is not a miss. For the lines that name a card, `attention-ask poll <item id>` must read `ANSWERED:`, with an answer time before the run. The count sees only marked and ticked lines, so a step nobody marked stays invisible to it. A real miss is the reason to add a technical stop; until then there is none.
