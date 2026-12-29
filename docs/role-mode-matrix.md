# Role × mode decision matrix

The single home for how a task's `role:` and `mode:` frontmatter are decided — at **creation** (`vault-cli` `create-task` and its `task-creator` agent) and at **open** (`/supervisor:open` § P2, for a row that predates creation-time writes). Both sides cite this file by path; neither restates it.

Operator ruling, 2026-11-06: *"we should have somewhere a decision matrix ... for create task ... we can use this for open task that miss these too"* — and, on the batch: *"if i say 'open all flagged' we should open all ... better open wrong ... than dont open at all"*.

## Rule 1 — `role`

Ask of the task **body** (never the title or frontmatter): *does finishing this task need the operator's own hands, their presence, or a judgement only they can make?*

| Body carries | `role` |
|---|---|
| the physical world — a tank to drain, a machine to power off, a device to hold | `human` |
| a GUI-only surface with no agent interface | `human` |
| the operator's own approval IS the work — a live trade, a sign-off, a decision reserved to them | `human` |
| anything else, including `kubectl`, `ssh`, a deploy | `agent` |
| **no signal at all** — an empty or stub body | **`agent` (default)** |

`manager` is never derived. It is declared by whoever files the row, and only that.

**A missing or undecidable `role` is a default, never a refusal.** An operator flag is the approval; a wrong default is visible on disk and corrected with one `vault-cli task set` line, while a refusal costs the operator a manual open.

## Rule 2 — `mode`

| `role` | `mode` |
|---|---|
| `human` | `interactive` (forced) |
| `manager` | `interactive` (forced) |
| `agent` | **`headless` (forced)** |

**`role: agent` is `headless` always — a task body's signals no longer select `interactive`.** Operator ruling, 2026-11-12: *"all agents should be headless … only interactive and manager should be tabs"*. An agent row never opens a tab, whatever its body carries and whatever its `mode:` field says on disk; a stale `mode: interactive` is rewritten to `headless` and the correction printed, so the next run reads the corrected value rather than re-deriving it.

**One exception: the operator's own mode switch on a live session.** Clicking the mode pill on the board, or an explicit `restart_session` with `mode: interactive`, pulls a running agent session into a tab. The tab opens in the **Direct** window, the session keeps `role: agent`, and the ledger records `mode_source: override`. A spawn or an open never takes this path, so an agent row still never opens a tab on its own.

⚠️ **This supersedes the 2026-11-07 narrowing**, which read the other way: it kept an `agent` row `interactive` when its body carried one of the five watch-need signals, and forced `headless` only for a signal-free body. The five signals are still documented in [`docs/fleet-surface.md` § Spawn a worker](fleet-surface.md#spawn-a-worker) item 6 as *what a task body can carry* — they are no longer a mode input anywhere.

**Why the strict form, measured 2026-11-12:** over 24 h, **24 of the 90 `role: agent` new-worker spawns opened as tabs**, every one recording `mode_source=argument` — the spawn sites did decide, and decided `interactive`. The signals were doing the selecting, and nearly every infrastructure task carries one (an approval gate, an "ask if unsure" step, a judgement reserved to the operator), so the classifier could not separate a task that needs watching from one that merely mentions a gate. Two roles need a screen — the operator and a manager — and that is the whole set.

## Answer-path remedy

`/supervisor:open` probes a **headless** row's answer path before the spawn (`claude-wrapper answer-path-check`; a `REFUSED` verdict → refuse the row, print the probe's reason, open nothing). The probe carries the reason only — the remedy a spawn site adds is **role-aware**, because Rule 2 makes the two roles' permitted outcomes opposite:

| `role` | Remedy |
|---|---|
| `agent` | *Arm this session's manager loop and re-run the spawn* — `claude-wrapper manager-liveness --arm` writes the `wrapper` reach record from its own sentinel probe of the answer route; where no loop can be armed (no `worker-manager` registration), the row stays **refused** for the tick. **Never** *open interactive* — that is the tab Rule 2 forbids, and it is the cheaper remedy, so a refused spawner takes it (measured 2026-11-12, the same count Rule 2 records: **24 of the 90** `agent` new-worker spawns opened as tabs in 24 h, every one `mode_source=argument`). |
| `human` / `manager` | Open the row `interactive`, or arm this session's manager loop and re-run — a tab is what the role is for. |

**What the reach record is, and who writes it.** Only the `wrapper` leg gates; the `mcp` leg is reported and never gated (golden case `chk-working-fresh` passes with `mcp=absent`). `pkg/answerreach.RecordWrapper` writes the `wrapper` leg, and **only** when the answer route returned HTTP **404 or 409** (`AcceptedStatuses`) — every other status writes nothing rather than recording a delivery. Its sole production writer is the arm path: `pkg/managerliveness`'s `startReach` runs the sentinel probe beside an arm. So a registered session that has never been armed carries no reach, and arming it writes one within seconds — which is why the remedy is *arm*, not *answer a parked prompt*.

⚠️ **The daemon enforces this probe.** It is not a command-side step: `pkg/open_headless.go` runs `answerPathProbe` before a headless open, and `spawn_agent` passes the same guard, so a spawner whose probe reads non-OK cannot open a worker whose first permission gate would park with nobody able to answer it.

## Rule 3 — `phase`

A missing or empty `phase` is not decided here: it takes the existing entry path (`vault-cli task work-on` advances it; on the `--flagged` batch the operator's flag is the approval).

## Rule 4 — how a `role: human` row opens

- Always opened, into the **Direct** window, as the operator's own session — never skipped, never as a worker.
- **On the same launcher chain as a worker**: the task's own `launcher:`, else the vault's `worker_launcher`, else `claude_script` (typically `cc-*-deepseek`). A human row is NOT special-cased (operator ruling 2026-11-20, reversing 2026-11-06): only an explicit `launcher:` moves it off the worker default, and the `-claude` sibling and `manager_launcher` are never consulted. Live code: `pkg/open_tab.go` `humanLauncher` in `bborbe/claude-wrapper` (create/open-tab path) and `restart-worker.py` `resolve_launcher` in this repo, also exposed as `claude-wrapper resolve-launcher` (Go port; the open endpoint applies the rule in code).
- A previous run's "leave them closed" answer never carries to the next run.

## Rule 5 — operator work found inside an agent row

When a manager finds work only the operator can do inside a `role: agent` row it drives, it applies one test: **does the operator finish it with one answer (about 2 minutes), and does it leave no artifact a row would later have to cite?**

- **Yes → an attention card** (`attention-ask post`). The agent row cites the answered card.
- **No → its own `role: human` row**, split out of the agent row. Bookkeeping: the new row's Success Criteria name its artifact; it goes into the agent row's `blocked_by`; the inline step becomes a pointer line; the split is one entry in the agent row's log file written with `vault-cli log append "<agent row>" --vault "<vault>" --text "split: <review row> — <why>"` — never into the page's `# Progress` section.

The line is the size of the operator's effort, not the topic. Operator examples, 2026-12-08 — **card:** a yes/no, a pick between named options. **Its own row:** exporting files from an external tool (the bank's CSV export), reviewing a batch of generated images, play-testing a game level and giving a verdict — *"real work … more than a few seconds"*.

The test is applied wherever operator work is found, not only by a manager mid-drive: when a goal's tasks are planned and when a task is created (vault-cli `docs/task-writing.md` § Human review task gives the row's shape), and by a worker inside its own row (`commands/worker-drive.md` § Operator work found in the task).

Never keep operator work inside the agent row as a `(BLOCKING)` box — nobody can tick it. Operator ruling, 2026-11-20: *"if it's very small, maybe the attention board card is fine, but for everything bigger that the manager wants to delegate to the human, we create dedicated tasks."* Shapes, channels, evidence ownership and both worked examples (Billomat re-registration; the discord-verify Discord app): [`attention-and-delegation.md`](attention-and-delegation.md).

## Labelling

Every value filled from a default is printed as `🏷️ defaulted <field>=<value>` in the open report, and named with its rule (`role-mode-matrix Rule 1/2`) at creation, so the operator can object while it is still cheap.
