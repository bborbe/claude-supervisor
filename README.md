# claude-supervisor

[![CI](https://github.com/bborbe/claude-supervisor/actions/workflows/ci.yml/badge.svg)](https://github.com/bborbe/claude-supervisor/actions/workflows/ci.yml)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/bborbe/claude-supervisor)

Supervise many Claude Code worker sessions from **one** manager session — spawn them, watch them, and **answer their permission prompts**.

The problem it solves: every agent session normally owns a private channel to you (its terminal tab), so you become the multiplexer, and every permission prompt demands a tab switch. Here, workers are sessions the supervisor owns, and their prompts are answered programmatically by the manager — no tab, no code, no `--dangerously-skip-permissions`.

## Install

```
/plugin marketplace add bborbe/claude-supervisor
/plugin install supervisor@claude-supervisor
```

The server runs on **bun** (installs its own node dependencies on first start) and executes on **node**. Both must be on `PATH` in the session that loads the plugin.

## Usage

### Quick start

Spawn a worker, then answer its permission prompt without leaving your manager session:

```
> /supervisor:goal-spawn Run the test suite and fix any failures

Spawned agent_1 (interactive) — pane 1714
```

The worker runs in its own wezterm tab. When it needs approval, the prompt parks for **you** instead of the tab:

```
> /supervisor:goal-answer

1 pending — agent_1
  Bash: go test ./...
  allow / deny ?
```

Answer it and the worker carries on. That is the whole loop: `/supervisor:goal-spawn` reports the `agent_id`, the mode it chose, and — for a tab worker — the `pane_id`; `/supervisor:goal-answer` drains whatever is waiting.

For a worker whose prompts you intend to answer yourself rather than letting its tab handle them, spawn it headless with `interactive=false` — that is the only mode the approval loop serves.

### What you get

| Piece | Job |
|---|---|
| MCP server `supervisor` | spawns and owns the workers; parks their permission prompts. ⚠️ **The plugin no longer declares it** — sessions reach it through an `http` entry in their `--mcp-config` (`http://127.0.0.1:18090/supervisor/mcp`, served by the long-running daemon). The stdio launcher that used to sit beside it (`scripts/mcp-start.py`) is gone: the daemon is the only supervisor MCP surface, and no config on a migrated machine launches one from a checkout |
| skill `supervising-workers` | when to spawn a worker instead of doing the work yourself |
| `/supervisor:goal-spawn` `/supervisor:fleet-workers` `/supervisor:goal-answer` `/supervisor:goal-drain` | the operator surface |
| agent `goal-wrangler` | runs the routine approval loop on a cheap model, escalating only real forks |
| agent `gate-answerer` | answers a headless worker's permission card, a worker's closer `pick —` card with its one recommended option, or a headless worker's parked `AskUserQuestion` (the `question` kind) with its one recommended option, within seconds — dispatched in the background on every **admitted** `hst:` gate-feed line (`claude-wrapper gate-admit` drops a line whose token names nothing open before the dispatch), checked by `claude-wrapper gate-answer-check`, never an `operator`-tier gate or an operator-only pick |
| `/supervisor:jump` `/supervisor:who-needs-me` | find the sessions blocked on you, and jump to their pane |
| `/supervisor:who-needs-my-help` | the full sweep in one pass — what every live session is parked on and why, the operator-bound gates handed over with jump links and recommended answers, and the blockers that keep recurring root-caused. Report-only: it answers no gate and drives no modal |
| `/supervisor:attention-next` | what's next on the attention stack — answer an item in chat, delivered to the session that asked |
| `/supervisor:inbox` | the operator's approval queue — every live task at `phase: todo` across every vault, plus the three verbs that move one (approve / reject / later). The command never picks a row; each verb resolves its vault through `claude-wrapper inbox --resolve`, which refuses on ambiguity |
| `claude-wrapper jump-link` | render a pane's jump target as a clickable link (falls back to `/supervisor:jump <N>` when the local fleet-jump server is not configured) |
| `scripts/restart-worker.py` | restart ONE stale idle session — **worker or manager** — under a narrow allow rule: seven registry-guarded refusals, never a broad `kill` |
| `claude-wrapper manager-launcher` | print the launcher a **manager** session opens on and which rule chose it (`subject` / `claude-sibling` / `vault`) — rule in `docs/fleet-surface.md` § Which launcher a manager opens on |
| `claude-wrapper drive-ledger` | the fleet-drive ledger's **one writer** — `read` normalises the file's two shapes (flat `sid` rows and an `entries` list) to one canonical shape, and `merge` takes **only this round's entries**, so a round cannot shrink the ledger by omission. A corrupt ledger is refused rather than read as empty, and `.bak` is the pre-merge copy |
| `claude-wrapper manager-predispatch` | the **pre-dispatch gate** `/supervisor:goal-drive` and `/supervisor:goal-status` run first — when the tracked tree has not moved it replays the stored table and dispatches **no agent**; a worker dying counts as movement, because session liveness is in the digest. It is the Go subcommand `claude-wrapper manager-predispatch` (`pkg/managerpredispatch`): `--content-keys`, `--write-tracked`, `--write-buckets`, `--write-verdicts`, `--write-payload`, `--compare-tracked`, `--blocked-verdicts`, `--staged-divergence`, `--check`, `--print`, `--save` and `--predicate` |
| `claude-wrapper rebase-agent` | rebase every open PR whose branch is behind master onto `origin/master` in a **detached scratch worktree**, gate the result, and hand the operator one push line per PR. It never merges and never pushes — a failing gate produces a failure report instead of a line. Rule: `docs/rebase-agent.md` |
| `claude-wrapper resolve-folders` | resolve the three folders a subject command reads — `topics_dir`, `goals_dir`, `tasks_dir` — from `vault-cli config list`, matching the session's cwd **or its nearest ancestor**. Prints `TOPICS_DIR\|GOALS_DIR\|TASKS_DIR\|VAULT_NAME` — absolute paths plus the **registered** vault name, never the directory basename — or `UNKNOWN <reason>`; a missing key is reported, never defaulted |
| `/supervisor:fleet-loop` `/supervisor:fleet-status` | watch every session on the machine; one stateful loop (the **arm**, invoked once), one read-only snapshot |
| `/supervisor:fleet-drive` | the loop's **round** — one full fleet round, dispatched by `/supervisor:fleet-loop` on every wakeup and runnable by hand: nudge idle sessions with open work and no verified blocker; escalate the rest grouped by cause |
| `/supervisor:fleet-verify` | read-only: verify the fleet layer's own contract, ending in a numbered fix list |
| `/supervisor:fleet-triage` | one pass over **every live session and every flagged row**, runnable by hand: classify each into CLOSED / OPERATOR / EXTERNAL / LIVE-IDLE HEADLESS / STUCK / WORKING, close the finished, drive what is idle with work left, and post a card for every question that has none. Folds every manager into four lifecycle buckets from the wrapper's `manager_census` and drives a waiting one before it is ever parked (`commands/steps/fleet-triage-managers.md`). Ends by re-sweeping and asserting the green set — **zero stuck, zero uncarded, zero finished-but-open, zero no-loop, every live session accounted for, and a verified managers census with nothing unresolved, harmed or restore-failed**. The **two counters beyond `stuck`** — uncarded and finished-but-open — are the ones the command previously could not see (`stuck` was already its deliverable); the three-zero summary plus the `no-loop` counter and the census equality together with the managers-census conditions are the green gate, and none of its members is optional — a run that leaves a manager with a live non-terminal subject and no loop, or a session in no bucket at all, satisfies a three-zero summary and is still a failed run (`commands/steps/fleet-triage-verify.md` § The verdict block owns the rule). A run that leaves a session idle with work left is a failed run, not a quiet one |
| `/supervisor:goal-loop` `/supervisor:goal-status` | watch ONE goal or topic; its task set, its sessions, what is blocked on you |
| `/supervisor:task-status` | read-only: **ONE task** — the row `goal-status` lists and gives no way to open. Its page state (status, phase, SC / Tasks / DoD tallies), the session that **owns** it with its liveness / in-flight / gate verdicts, any declared `⏰ Ends:` wait, and the next open box. Writes no vault content — the look to `/supervisor:worker-drive`'s act, and not `/vault-cli:task-status` (which syncs before it prints) |
| `/supervisor:goal-verify` | read-only: verify ONE goal or topic and suggest fixes, ending in a numbered fix list |
| `/supervisor:topic-verify` | read-only: verify ONE topic against its own sixteen-row check — eleven disk-backed page-consistency checks, one coverage read and four advisory rows — ending in a numbered fix list. Self-sufficient: it carries the checks itself and resolves the vault's folders from `vault-cli config`, so it needs no vault-local command |
| `/supervisor:stop` | stand a manager loop down — disarm the model-waking cadence, keep the gate loop and the session |
| `/supervisor:defer` | defer a task, goal or topic **and every goal and task beneath it**, then record the subject's sleep and register the park watch. The fleet-side cascade — the vault-cli defer verbs park one page and never reach downward. Date-gated subjects sleep (`--sleep --until`, reads SLEEPING and returns on its own); `--stop` is never taken, because a stop needs a human to reopen |
| `/supervisor:reset` | re-discover a manager's state from disk — re-resolve the subject, force a full sweep, re-validate the asks ledger without discarding, re-read the tracked set |
| `/supervisor:fleet-reset` | **destructive, operator-run, confirm-gated** — stop every session and clear the fleet's five remembered-state stores (`sessions`, `worker-manager`, `open-items`, `session-holds`, `fleet-snapshot`), printing each `before → after` count; `--dry-run` prints the plan and changes nothing, and `--strip-task-links` is a separate opt-in that also removes `claude_session_id` / `metrics_sessions` from non-terminal task files — but only from those whose session reads `ABSENT`; a live, unreadable or unidentifiable session keeps its link. **Not** `/supervisor:reset`, which never deletes |
| `/supervisor:worker-drive` | a worker drives its own anchored task to done |
| agent `worker-drive-reader` | the read half of a worker-drive round — the session diagnosis and the drive table, computed in a sub-agent so the reading instructions never re-inject on every run |
| agent `round-readings-reader` | a manager round's readings — the four verdict families for every tracked row, computed by `scripts/round-readings.py` in a sub-agent that returns the counts plus the payload path, so the reading contract never re-injects on every tick |
| agent `goal-spawn-reader` | the goal round's spawn decision — the per-row gates (approval, hold, role, dependency, cap) and the call shape (`mode`/`target`/`shipping`/`cwd`), returned as a ≤ 1 KB hand-back; the caller makes every spawn call |
| `/supervisor:restart` | restart ONE named session — **worker or manager** — in one verb: kill, resume in its own role colour, and tell it what changed only when that is safe (a manager is told to re-arm its loop). `/supervisor:worker-restart` is a deprecated alias |
| `/supervisor:open` | resolve a task, goal or topic by name, then jump to its live session, resume its recorded one, or spawn a new one (manager-only; needs `vault-cli`) |
| `/supervisor:ready` | ready ONE named task to the spawn bar — audit → repair → re-audit inside a sub-agent — then open it or escalate naming the gap (cross-tier; needs `vault-cli`) |
| `/supervisor:slash` | run one allowlisted slash command in other sessions, headless and tab — `/reload-plugins`, `/compact`, `/mcp reconnect <server>`, `/effort <level>`, `/model <name>`, `/color <colour>`, `/rename <name>` — in named sessions or `--all`; `/effort`, `/model`, `/color` and `/rename` need named sessions |
| `/supervisor:read-guides` | load every guide in `docs/` — start here to learn which commands your session tier may run |

## Configuration

### Two spawn modes

`spawn_agent` opens a worker one of two ways. **They have the same tooling** — same plugin skills, same MCP servers, same launcher-resolved environment (measured: 12 MCP prefixes in both, verified 2026-09-14). The only difference is who answers the worker's permission prompts, and whether you can watch it.

| | `interactive: true` — **default** | `interactive: false` |
|---|---|---|
| What runs | a real `claude` session in a wezterm tab | a `query()` session inside this server |
| Launcher | the `cc-*` script, resolved from `vault-cli config` | same env, via `settingSources` + the launcher's `--mcp-config` |
| Its prompts go to | **its own tab** | **the manager**, via `await_permission` |
| Visible | yes — tab, scrollback, drivable by hand | no tab; tail its transcript instead |
| In `ListAgents` | yes, prefixed `⚙` (it is a real session) | **no** — it has no socket |
| Manager can steer it | yes — `send_agent_message`, or close the tab | **no** — no `interrupt`, and no channel into an SDK session |

**Choose interactive when you want to see or steer it. Choose headless when you want the manager answering its prompts.** Neither is more capable; the trade is visibility against supervision.

### Where a headless worker's process lives

A headless worker's child process is spawned by **`claude-wrapper`**, not by this server. That is not an implementation detail — it decides who can answer the worker's prompts.

A permission prompt parks with whoever holds the child's stdin. When this server held it, a park was answerable only by this server and died with it; a manager's `answer_permission` reached it only while that process lived. Now the wrapper holds stdin, so a park is released over its REST route — `POST /api/1.0/sessions/{id}/answer` — and the wrapper's session id is what names the target.

Two consequences worth knowing before you spawn:

- **`agent_status` and `list_agents` carry `pending_question`** — the wrapper's own live question record, including the `request_id` that `answer_permission` takes. `wrapper_session_id` sits beside it so a `null` for "not wrapper-backed" is distinguishable from a `null` for "nothing parked" and from an unreadable wrapper. The fleet gate is still `awaiting_input`; `pending_question` is a status field, never a gate.
- **The bundled policy runs, but only by polling.** The wrapper owns the child's single `--permission-prompt-tool`, so the `PermissionRequest` hook never fires. Instead this server reads the wrapper's parks every 2 s and runs `decide()` once per request: `allow` and `deny` are answered at once, `escalate` stays parked for `answer_permission`. Each decision is one `permissions.jsonl` row with `via: "wrapper"`. A per-spawn `policy` decides for workers this process spawned. A worker adopted after a reconnect whose spawn policy was not persisted is left to the manager. While the wrapper is unreachable nothing is decided, and with no 15-minute deny behind it the park waits. The manager allowlist, the carried decision and the 15-minute deny still do not run; a spawn reply's `policy_gap` names each one.

The wrapper is reached at `SUPERVISOR_WRAPPER_URL`, which must be loopback: its API is unauthenticated and a spawn sends it the inherited environment.

### Setting the fleet default

The mode a worker opens in is a **fleet-wide decision**, so it lives in a file you edit rather than in the instructions each manager reads:

```json
// ~/.config/claude-supervisor/config.json   (SUPERVISOR_CONFIG)
{ "spawn": { "mode": "interactive", "maxWorkerSoft": 30, "maxWorkerHard": 50 },
  "a2a": { "url": { "docker": "http://…", "nukedev": "https://…", "octopus-dev": "https://…" },
           "defaultCluster": "nukedev" } }
```

⚠️ **No token goes in this file.** The A2A tokens are resolved by the Go `claude-wrapper` daemon from `SUPERVISOR_A2A_TOKEN_<CLUSTER>` or through `teamvault-cli`; an `"a2a.token"` here is **refused** rather than read. The file still holds `a2a.url`, `cluster.url` and your `notify` endpoints, so `chmod 600 ~/.config/claude-supervisor/config.json` remains worth doing — but a secret in it is now an error rather than a choice.

`a2a.url` configures the **A2A worker-controller targets** (`docker`, and one entry per k8s cluster) — `docs/fleet-surface.md` § Spawn a worker item 7. A spawn names its target as `docker`, `k8s` (the default cluster) or `k8s:<cluster>`; an unknown or unconfigured cluster is refused, never defaulted. ⚠️ **It is per target rather than one address**, because the docker controller runs on this Mac and every k8s cluster has its own: one address is wrong for all but one, so the tokens are `SUPERVISOR_A2A_TOKEN_<CLUSTER>` (uppercased, `-` → `_`) and a bare-string `a2a.url` is refused rather than read as every target. `a2a.defaultCluster` names what a bare `k8s` resolves to (default `nukedev`); the legacy `a2a.url.k8s` / `SUPERVISOR_A2A_*_K8S` pair is still read for that default cluster only, so a setup predating cluster names keeps working. These live here rather than only in the server entry's `env` block for one reason worth knowing: an MCP `env` block is cached at **session start**, so a value added to it reaches no *running* session by any in-session route, while a file the **server** reads at its own start reaches it on a Reconnect. ⚠️ The per-target env vars (`SUPERVISOR_A2A_URL_<TARGET>`) still **win** when they are set, so remove them once you move to the file — otherwise the file looks inert and nothing refuses. ⚠️ **That caching covers the `command` too** — which is why the stdio launcher's removal is not a live-session concern: no config on a migrated machine names one. ⚠️ **`cluster.url` is the retired `cluster` spawn target's address** — retired 2026-10-15, so no spawn path reads it any more; it is kept only for the follow-up path that addresses an already-running `claude-interactive` session, and can be removed once none are left.

`mode` is `interactive` or `headless`. Four sources, highest first:

| Source | Use it for |
|---|---|
| `spawn_agent({ interactive: … })` | forcing **one** worker against the fleet default — the debug escape hatch, and it works in both directions |
| `SUPERVISOR_SPAWN_MODE` | one manager, one shell, no file edit |
| `spawn.mode` in `config.json` | **the fleet** — one edit, every manager |
| built-in | `interactive` |

The file is read **once at server start**, so a `/mcp` → `supervisor` → **Reconnect** picks up an edit — a Reconnect re-execs the server, and that is what re-reads the file. ⚠️ The server entry's `env` block is the one case a Reconnect does **not** cover: it is cached at session start, so changing it needs a new session. It is optional: no file means the built-in default, and that is silent. A file that exists but does not parse is reported, because that is a file you wrote and believe is in effect.

`agent_status`, `list_agents` and each ledger record carry `mode_source` (`argument` / `env` / `config` / `default`), so a worker that opened the wrong way tells you which of the four decided it instead of leaving you to guess.

### Setting the fleet-wide concurrent limit

`spawn.maxWorkerSoft` (soft) and `spawn.maxWorkerHard` (hard) bound how many workers the fleet may hold open **at once** — one pair, fleet-wide. They replace the per-manager spawn cap (2 per sweep, 4 per rolling 30 min) that `docs/fleet-surface.md` § Spawn a worker carried until 2026-09-27. Source order matches `mode`: `SUPERVISOR_MAX_CONCURRENT` / `SUPERVISOR_MAX_CONCURRENT_HARD`, then the config file.

**Two thresholds, because one number could not express the operator's ruling.** The **soft** cap (`maxWorkerSoft`) is where the manager loops stop proposing and an *ordinary* spawn is refused. The **hard** cap (`maxWorkerHard`) is where *every* spawn is refused — including one the operator has named by hand. Between them **an operator-named priority task may still open**: a task carrying the operator-set `flag: true` opens while the fleet sits in the band, so the fleet never refuses the operator's own named work for a reason the operator did not choose. `0` on the soft key means **unlimited**, and it switches **both** thresholds off. ⚠️ **`0` on the hard key is refused**, not read as unlimited: it would silently delete the ceiling while the soft cap stayed in force, leaving a fleet that looks capped and is not. The off switch is the soft key. ⚠️ **Their resolved defaults are deliberately NOT restated here** — the numbers have one home, `docs/fleet-surface.md` § Spawn a worker item 5, and a second copy is a counter nothing checks: the drift check that guards those constants reads `commands/` and `agents/`, so a number written here would go stale behind a green run.

Operator's ruling of 2026-10-04, verbatim: *"lets start with 30 = soft cap and 50 = hard cap."* It **reinstates** the fleet-wide limit the 2026-09-27 ruling removed — *"These limits are artificial and should be removed … For now there is no global limit"* — as a pair of thresholds rather than unbounded, so a reader who finds only the 2026-09-27 note concludes the fleet is unbounded, which is no longer true. ⚠️ **30/50 is the operator's CONFIGURED pair, not the shipped default** — the ruling quotes his config, and the code ships its own numbers, which the home states. Taking one for the other is how the first draft of this section went wrong.

**The count is live worker sessions — not live sessions, and not the heartbeat store.** The spawn ledger supplies the identity — which is what makes a session one the supervisor opened rather than the operator's own — and liveness comes from the **session-heartbeat endpoint**, which holds local and cluster sessions in one store. The operator's own sessions are excluded because they hold no ledger record; a manager is excluded by its record's `role`, and ⚠️ **only an explicit `role: "manager"` excludes** — a record written before that field existed still counts as a worker. ⚠️ **Not the heartbeat store alone:** it is stamped only for in-process (headless) workers, so it answered **0 while 11 interactive workers were live** (measured 2026-10-01), and a target that reads 0 on a busy fleet is inert.

An unusable value — a negative number, a fraction, a stray boolean — **refuses every spawn** and names the file, on the same reasoning as the mode refusals above: `Number(true)` is `1`, so a blind coercion would read a stray `true` as "one worker at a time" and never say so. A hard cap **below** the soft one also refuses, because a ceiling beneath its own floor would empty the operator-named band. An unreadable store also refuses, rather than opening past a limit it cannot count.

⚠️ **An unknown `mode` value refuses every spawn**, naming the file and the two valid values — same reasoning as the policy refusals below. A typo that silently fell back to a default would be discovered only by noticing a whole fleet running the wrong way, long after the edit. An unknown *key* only warns, so a config written for a newer version stays usable by this one.

### Notifying the operator when a gate is open

A manager that raises an ACTION gate can only speak to an operator in the room. To reach a phone, add a `notify` block to the same file:

```json
{
  "spawn": { "mode": "interactive" },
  "notify": {
    "env": "dev",
    "endpoints": {
      "dev": { "baseUrl": "https://…", "teamvaultKey": "…" },
      "prod": { "baseUrl": "https://…", "teamvaultKey": "…" }
    }
  }
}
```

`scripts/notify-gate.py --layer <name>` reads the sweep's gates on stdin, publishes each one that is due through the endpoint named by `env`, and keeps a cadence ledger at `~/.claude/state/gate-notifications-<layer>.json` (`SUPERVISOR_GATE_STATE` overrides the path). It also owns cross-layer de-dup, now carried on the attention store item's `escalated_by` rather than a local file: each gate names the BLOCKED session in a `session` field, the script resolves that session's item by `producer_id`, and a gate with no resolvable item is reported as `unresolved` instead of being silently skipped. The script owns the delivery bound — read its docstring rather than copying the numbers.

**`--layer` is required, and the ledger is per layer on purpose.** Each manager layer sees a different slice of the gates — the fleet manager drops every gate a live manager owns — so a shared ledger would let one layer's sweep prune the other's gates as "cleared", after which they would be seen as new and re-notified on every tick.

`teamvaultKey` is a **reference** into TeamVault, not the secret itself: the script fetches the credential with `teamvault-cli` and hands it to curl on stdin, so it never appears in the process table.

`type` is optional and defaults to `pending-approval` — the type the notification core routes to the phone.

⚠️ **An absent or incomplete `notify` block exits non-zero the moment a gate is due**, carrying the fix in its message. It deliberately does not fall back to silence: a gate that never reached the phone and a clean sweep look identical from the manager's side, and only one of them is fine.

### The A2A gate answer allowlist

`gateAnswerAllowlist` is a top-level `[]string` in the same `config.json`. It decides which tools the daemon answers **without the operator** when a k8s A2A worker parks a permission gate — the poll in `pkg/a2a_gate_poll.go` posts the verdict back to the worker.

**Empty is the default, and it denies everything.** An item whose tool is not on the list is answered `allow: false` with *not on the claude-wrapper gate allowlist*, so an unlisted tool's gate fails closed instead of waiting out its 900 s bound. That is the safe default, not an oversight.

**The list matches by tool NAME, and the tier guard runs first.** Before the list is consulted, `claude-wrapper permission-tier` classifies the call; anything it returns as `operator` is never answered by the poll. It is raised on the local attention board instead — a `permission`-class card whose payload names the tool and never its input — and the operator's board answer (`decision` allow/deny, an operator `answered_by`, empty `resolved_by` and a non-automated `answered_client`) is posted back to the worker's `POST /permission` on a later tick. So an entry admits a tool's *benign* forms and never its dangerous ones — listing a tool does not grant its secret, settings or prod forms.

The installed list is `["NotebookEdit", "MultiEdit"]`, chosen 2026-12-12:

| Tool | Benign form | Operator form | Why it is listed |
|---|---|---|---|
| `NotebookEdit` | `/tmp/probe.ipynb` → `manager` | `~/.ssh/id_rsa` → `operator` | The only tool observed to gate on a k8s worker — every `gate-answered` line in the daemon log names it. The guard refuses its secret, settings and prod paths, so the entry adds no unconditional allow. |
| `MultiEdit` | `/tmp/x.txt` → `manager` | `~/.ssh/id_rsa` → `operator` | The same operator form as `Edit`, which workers already hold through `ALLOWED_TOOLS`; listing it only makes the two equivalent and removes a stall class. |

Everything else a worker can reach is **excluded on purpose**:

| Tool | Why it is excluded |
|---|---|
| `Bash` | Already in the worker's `ALLOWED_TOOLS`, so it never reaches the gate — an entry would be inert. It would also be unsafe if that pre-approval ever narrowed: the guard returns `manager` for `git push`, `kubectl delete` and `ssh`, so a name-level entry would auto-approve them. A **per-command** filter is what would make a `Bash` entry safe, and that is out of scope for this list. |
| `Skill` | Only `nuke-deploy` / `make-buca` on `prod` and `github-release` carry an operator form; every other skill would become unconditionally allowed. A worker that needs a skill belongs in `ALLOWED_TOOLS`. |
| `AskUserQuestion` | Auto-allowing the *permission* lets a headless pod ask a question with nobody to answer it — that moves the stall rather than resolving it. |
| `Agent`, `Task` | No operator form at all, and an entry would escape the one-task-one-session contract. |
| `SlashCommand` | No operator form at all, so an entry is an unconditional allow of **every** slash command, lifecycle verbs included. |
| `TodoWrite`, `BashOutput`, `KillShell` | No operator form at all, and no value to the worker's job. |
| `mcp__*` (any MCP tool) | Not expressible as one entry — this list holds literal tool names — and the guard's operator form varies per MCP tool: live-trade verbs on `trading-prod`, any `send` / `post` / `publish` / `merge` / `delete` verb, or an input touching a settings or secret path. Admitting one would need its own named entry with its own tier evidence; none is on the list. |

**The operator owns this list.** Adding, removing or narrowing an entry is the operator's decision, taken on an attention card: a worker proposes with the tier-guard evidence for each entry and never writes it itself.

⚠️ **The file is read once, at daemon start.** There is no watcher and no SIGHUP handler, so an edit here does nothing until `com.github.bborbe.claude-wrapper` restarts. `launchctl print gui/$UID/com.github.bborbe.claude-wrapper` reports the pid; compare its start time against the file's mtime to know whether the running process holds the edit.

## The approval policy

Rules decide what a worker may do **without waking the manager**. Anything the rules do not cover defers to `canUseTool`, which parks it for the manager — that fall-through *is* the escalation path.

Rules come from two files, yours first: `~/.config/claude-supervisor/policy.json` (`SUPERVISOR_POLICY`) overlays the shipped `<plugin>/server/policy.json`. Overlay, not replace — growing the list means appending, never copying. The shipped defaults allow Read/Glob/Grep and Write/Edit inside the worker's cwd, deny `Bash rm -rf`, and escalate everything else. Every request is logged as JSONL (`SUPERVISOR_PERMISSION_LOG`), which is what to promote into rules.

### Allowing a Bash command

⚠️ **Never write a Bash `allow` without `"matchType": "command"`.** A plain `match` is a substring test, and your overlay is evaluated before the bundled rules — so `{"tool": "Bash", "match": "ls ", "action": "allow"}` also matches `rm -rf ~/Documents && ls `, and un-denies it. Any allowed substring can be appended to any command.

```json
{ "tool": "Bash", "match": "ls", "matchType": "command", "action": "allow" }
```

Under `"matchType": "command"`, `match` is a **whole-token prefix** of the command: `ls` matches `ls -la /tmp` but not `lsof`, and a two-token prefix such as `docker ps` matches `docker ps -a` but not `docker rm`. Four shapes never match at all, and so fall through to the bundled rules:

- anything with a shell metacharacter — `;` `&` `|` `` ` `` `<` `>` newline, parens, braces — so nothing can ride along;
- a leading `VAR=value`, because the environment picks the program: `PATH=/tmp/evil ls` and `LD_PRELOAD=… ls` both run attacker code under a genuine `ls`;
- whitespace the shell does not split on (U+00A0, other Unicode spaces, `\r`), so this matcher and bash always agree on which program runs;
- an empty prefix.

**Only the prefix is anchored.** Tokens after it are unconstrained, so allow a prefix only when *every* extension of it is read-only. `ls` qualifies. `sed -n` does not (`sed -n -i`), nor `find` (`-delete`), nor `sort` (`-o`, `--output`, `--compress-program`), `tree` (`-o`), `rg` (`--pre`), `file` (`-C`, `--compile`), `diff` (`-l`, `--paginate`) or `uniq` (its second positional is an output file) — each of those writes a file or runs a program, and a prefix rule cannot exclude a flag. `server/manager-allowlist.test.mjs` pins the same rule for the manager allowlist.

⚠️ **No `git` prefix qualifies — not even `git status`.** Git runs commands named in the repository's own config, and the shipped defaults let a worker edit any file in its cwd, `.git/config` included. So a worker can set `core.fsmonitor` to a command of its choosing and then run an allowed `git status`, which executes it with no prompt (verified: `git status` runs `core.fsmonitor`). `core.pager`, `diff.external` and hooks are further routes. The same holds for any tool that reads config or plugins from the working tree.

When in doubt, leave it escalating — a false refusal costs one prompt, a false allow costs the filesystem.

Under this mode `"match": "*"` means *any single uncompounded command*, not *anything*. A rule without `matchType` keeps the substring behaviour, so existing rules and the bundled `deny rm -rf` are unaffected.

This mode needs a server that ships it. An older server ignores `matchType` and reads the rule as a substring — the bypass above — so upgrade the plugin **before** adding such a rule, and confirm with `claude plugin list`.

### A policy for one worker

`spawn_agent({ policy: "<path>" })` gives **one** worker its own rules, evaluated ahead of both files above. An absolute path is used as-is; a relative one resolves against the worker's cwd.

It overlays rather than replaces, so a permissive override does not silently drop the `rm -rf` deny along with it. Full replacement stays reachable: end the file with a `{"tool":"*","match":"*","action":"escalate"}` catch-all, which then matches before the bundled rules get a turn.

Three refusals, each an argument that would otherwise be accepted and then ignored:

- **`interactive: true` + `policy`** — a tab worker answers its own prompts in its tab, so the server never sees them. Pass `interactive: false`.
- **a mode that bypasses the hook** (below) — no policy can take effect. Omit `policy` to spawn anyway under that mode's own rules.
- **a policy file that cannot be read** — a typo or a missing mount must not quietly become "no override".

### The policy only sees what reaches the hook

⚠️ **`auto` and `bypassPermissions` make the whole policy layer inert.** Both answer tool calls without consulting the `PermissionRequest` hook, so no rule — bundled, user, or per-spawn — can take effect. The server warns at startup and refuses a per-spawn policy under either mode.

Measured 2026-09-15 on a machine whose `permissions.defaultMode` resolved to `auto` from **`~/.claude/settings.json`** — the user tier: a headless worker ran a non-allowlisted command, reported `success`, and produced **no hook call, no `canUseTool` call, and no permission-log line at all**. The policy code was correct, unit-tested, and doing nothing. An escalating mode from a trusted settings tier wins over the `permissionMode` query option, so it cannot be fixed from the spawn — set `permissions.defaultMode` to `default` in the settings file that supplies it, which here is your own `~/.claude/settings.json` and not a machine policy you would have to ask someone else to change.

*Corrected 2026-09-15: this said "the managed settings tier", which sends a reader to a root-owned file they cannot edit. The tier was inferred from key-level provenance — `provenance.permissions` names the highest-precedence contributor for the whole `permissions` object, and the managed drop-in contributes an `allow` entry, so it reported `managed` while `defaultMode` itself came from `user`. A per-source dump settles it: `user -> auto ~/.claude/settings.json`, and the managed drop-in carries no `defaultMode` at all.*

How the server decides which mode that is, and why it errs toward over-reporting: it scans the settings tiers individually rather than trusting the merged value. `project` outranks `user`, so a project-tier `permissions.defaultMode: default` displaces a trusted tier's `auto` in the merge — and the SDK's trust filter, whose job is to drop escalating modes from repo-committed files, inspects only the merged value and its key-level provenance, so the displaced `default` passes through as though nothing had been overridden. Measured 2026-09-16: a live worker under exactly that configuration was auto-approved with no hook call, no `canUseTool` call, and no permission-log line, while the merged value read `default` and the guard called the policy reachable. So any tier the filter does not strip — `user`, `local`, `managed`, `flag` — holding `auto` or `bypassPermissions` is treated as decisive, unranked by precedence among themselves. That can warn about a worker that would have been fine; the alternative is a policy accepted and then silently ignored, which is the failure this section exists to describe.

The same boundary applies the other way: a tool the worker's own settings already allow never reaches the hook either, so a policy can narrow what escalates but cannot revoke an inherited allow.

## Tools

| Tool | Purpose |
|---|---|
| `spawn_agent(prompt, cwd?, label?, interactive?, resume?, policy?, env?, target?)` | start a worker — a real session in a tab by default, or headless with `interactive: false`. `policy` gives this one worker its own rules; headless only. `env` sets environment variables for **this worker only**, on both paths — how one session is pointed at a non-production backend without redirecting every session in a vault. `target` picks **where** the worker is created: omit for `local`, or `docker` / `k8s` / `k8s:<cluster>` for the A2A worker-controller backends — `k8s` is the default cluster and `k8s:<cluster>` (e.g. `k8s:nukedev`) names one explicitly, refused if unknown. It is **per-call only** — never from a config file — and an unknown value REFUSES rather than falling back. ⚠️ With `docker` / `k8s`, `interactive`, `resume`, `policy` and `env` are **refused**, because the controller creates the worker and there is no local process here to set one on. ⚠️ `target: "cluster"` was **retired 2026-10-15** |
| `send_agent_message(agent_id, message)` | send a follow-up to a running worker. A **tab** worker: typed into its pane and submitted, **without taking the operator's focus** — `send-text --pane-id` reaches a background tab. A **cluster** worker: one more turn on its **existing session id** over HTTP, blocking until the pod answers, with the bearer token resolved inside the server so the caller passes no credential. A **headless** worker: no pane and no cluster session, but it IS addressable — the call returns its session-registry `name` with `sent: false`, and the caller delivers with `SendMessage(to: <name>)`, since the server cannot call that tool. Refused only when no registry entry exists — answer its prompts with `answer_permission` |
| `run_slash_command(agent_id, command)` | run one allowlisted slash command in a local worker as a real command, not a message — `/compact`, `/reload-plugins`, `/mcp reconnect <server>`, `/effort <level>` (`low`, `medium`, `high`, `xhigh`, `max`, `auto`), `/model <name>` (one id or alias, no spaces), `/color <colour>` (`red`, `blue`, `green`, `yellow`, `purple`, `orange`, `pink`, `cyan`, `default`) or `/rename <name>` (one non-empty printable name, internal spaces allowed, no `@`). `/effort` and `/model` apply to a headless worker for that session only; a tab also saves them as the default for new sessions. This tool has no turn-level busy check — only the sequence lock below refuses — so it can write into a running turn; `fleet_slash_command` with one named session is the checked path. A **headless** worker gets it as a user turn on its stdin (where `send_agent_message` can only hand back a `SendMessage` name, and a peer message runs no command); a **tab** worker has it typed into its pane. Anything else is refused with `not allowlisted`; A2A / cluster workers are refused by name; a headless worker running a sequence is refused rather than interrupted. Served by claude-wrapper ≥ v0.32.0 |
| `fleet_slash_command(command, sessions?)` | run one command from the `run_slash_command` allowlist in every live local session, or in the named `sessions`, and report one outcome per session (`delivered` / `queued` / `busy` / `refused` / `no-pane` / `failed`). A busy headless worker gets it queued in its inbox and run at its next turn boundary; a busy tab is skipped, never typed into. `/effort`, `/model`, `/color` and `/rename` are refused unless `sessions` names at least one session, because a tab saves `/effort` and `/model` as the default for new sessions and `/color`/`/rename` change one session's own presentation |
| `stop_agent(agent_id)` | stop an A2A worker (`docker` / `k8s`) — the third of the controller's `create` / `list` / `stop` operations to be reachable from here, so a worker a manager started can also be removed. Calls the controller's `stop` on the **worker id** `create` recorded (never a task name — one task can be spawned again, and a task-keyed stop would remove the successor), so the container, or the pod and its `Config` CR, are removed. ⚠️ It is a **control-plane call to the controller**, authenticated with the controller token — **not** a turn to the worker — so it needs no worker endpoint and no worker token, and it works on a row this server never spawned, **including one re-adopted after a reconnect** (those can be seen but not messaged). Scoped to A2A workers: a tab worker is closed in its tab, a cluster worker is the shared long-lived pod. ⚠️ A `TASK_STATE_FAILED` reply is an **unknown outcome**, not "still running" — the controller's store-copy failure lands after the executor has run, so reconcile against `list_agents` rather than assuming the stop did not happen |
| `list_agents(compact?)` | every worker with status, pending-permission count, and `open_cards` — the worker's open attention-store cards (`{item_id, answer_mechanism, payload, created_at}`). This is where a **parked permission prompt** shows for a worker *this* server did not spawn: `pending_permissions` covers only the parks this process holds. The card's `payload` names the tool as its prefix (`Bash: …`); answer one with `claude-wrapper attention-answer answer <item_id> --decision allow|deny`, which the spawning server delivers — the command waits for the store's delivery report and prints `ANSWERED` (exit 0) only on an observed `delivered`; `NOT_DELIVERED` / `UNCONFIRMED` (exit 3) means the worker is still parked. `open_cards` is `null` (not `[]`) when the store is unreachable — a different fact from "nothing open". Each row also carries `last_status` — the newest **pushed** status from a `docker` / `k8s` worker (`{worker_id, state, text, ts, age_s}`), or `null` when none has arrived — so a sweep shows a remote worker's own mid-turn progress without opening its pane or waiting for its turn to end. Pass `compact: true` to omit each row's `last_message` — the ownership fields (`label`, `session_id`, `session_status`) are unchanged, and the default `false` returns the full rows |
| `agent_status(agent_id)` | one worker: status, last message, **the current tool call and how long it has been held**, result, plus `session_status` / `awaiting_input`. `result.total_cost_usd` appears **only when the worker reached Anthropic itself** — under a router the SDK still prices from Anthropic's list, so the figure would describe a billing model the traffic never touched and it is omitted rather than disclaimed. It also carries `status_messages` — the `docker` / `k8s` worker's **pushed** A2A status entries (`{worker_id, state, text, ts}`, oldest first) — and `last_status`, the newest of those plus `age_s`. Both are always present and empty for every worker that is not an A2A one, so an empty array means the channel is quiet rather than unwired |
| `pending_permissions()` | prompts awaiting an answer, across all workers |
| `await_permission(timeout_ms?)` | block until any worker asks — one call instead of polling |
| `answer_permission(agent_id, request_id, behavior, message?)` | `allow` / `deny` — this unblocks the worker. ⚠️ Only for a park **this** server holds: a request parked by another manager's server is refused, and the refusal names the worker, its spawning session, and the `claude-wrapper attention-answer` route that manager's server settles it by — a cross-session `answer_permission` cannot release another server's park. ⚠️ Gated by **your own session's** permission mode, not the worker's: under `auto` the classifier can refuse the outgoing call (measured 2026-09-19). Fix with Shift+Tab → `accept edits`, then retry — never by changing the worker's mode |

## Adopting an existing session

The supervisor can only supervise sessions **it created** — `canUseTool` is attached when a session starts and cannot be grafted onto a running process. That makes its control forward-looking by default: sessions started elsewhere are observable and messageable, but their prompts stay theirs.

`resume` inverts that. Pass a session id and the supervisor opens a **new** session continuing that conversation — and because *this* call creates it, the permission callback applies.

```
spawn_agent({ prompt, resume: "<session-id>", interactive: false })
  → continues the old conversation
  → its prompts park for the manager
```

**Verified 2026-09-14:** a session killed hours earlier was resumed, recalled its own prior task unprompted, parked a `Write` prompt for the manager, and completed on approval. Same session id — resume continues rather than forks.

**A resume keeps the configuration the session was spawned with.** Every resume — a `spawn_agent` resume, `restart_session`, an open, the flagged tick's reopen and the attention controller's board-answer resume (`POST /api/1.0/sessions` with only `resume` and `cwd`) — reads the session's spawn-ledger row and starts the child in its recorded `permission_mode` (patched on every `set_agent_permission_mode` switch, so the last value wins), `allowed_tools`, `launcher`, `model`, `policy` and `vault`. An explicit non-empty value on the resume request wins as the later decision; a value derived from an absent flag or a task page's `shipping` default does not override the row. A missing row or field falls back to the wrapper default with a visible log line, and an unknown or tampered value — including `bypassPermissions` — is defaulted, never widened. The row never records `env`, argv or any environment value.

**Why this matters:** it reaches what the permission *channel* exists for, with no worker-side plugin, no `--channels` flag and no marketplace dependency. The channel was ruled out as a Non-goal precisely to avoid those.

⚠️ **The session must be closed, and a live one is refused.** Two writers on one conversation corrupt it, so `spawn_agent` probes before resuming and returns an error rather than opening the session: a session found running is refused, and so is one whose liveness cannot be determined. Two channels, because neither is enough alone — the session registry at `~/.claude/sessions/<pid>.json`, which is the only one that finds a session started *fresh* and whose entry is **deleted when the session exits** (the property that makes its absence mean something), and the server's own in-process record of the workers it spawned, which is the only one that can see a **headless** worker: that worker is an in-process SDK `query()` with no pid and no argv, so no process listing can find it. `SUPERVISOR_SESSIONS_DIR` overrides the registry location.

⚠️ **A process listing is not a liveness source for this question, and an argv probe used to be here.** `pgrep -fl <id>` matched the full command line of any process, so a finished worker whose id was merely *mentioned* — by a shell, a watcher, a grep — read as live and became unresumable. It is gone. The reason is specific rather than "argv is unreliable": a resumed interactive session *does* carry its id in argv and `pgrep` would find it, but that is a true positive for a different question. This guard asks whether a headless worker is live, and argv cannot answer that. Do not reintroduce it.

**Which conversation am I in?** `agent_status` reports `resumed_from` and `continued` — the latter `true` when the session id came back the same (continued) and `false` when it did not (forked), so an adoption is never mistaken for a fresh start.

⚠️ **Unmeasured:** `forkSession` and `resumeSessionAt`. Supported by the SDK; their interaction with `resume` has not been tested, and no run has yet produced a `continued: false`.

## Documentation

- [How the supervisor system works](docs/design.md) — the one-page design: parts, numbered rules, flows, and what we want to change
* [State folder ownership](docs/state-folder-ownership.md) — which program writes each `~/.claude/state` folder, and which only read it
- [Fleet surface](docs/fleet-surface.md) — the spawn shape and the table render spec (canonical)
- [Fleet pusher](docs/fleet-pusher.md) — the cheap wake cadence: two in-process interval jobs in `bborbe/claude-wrapper`, and the things that look healthy and are not
- [Session tiers](docs/session-tiers.md) — which commands each session tier may run
- [Subject resolution](docs/subject-resolution.md) — the four-source subject chain the manager commands share
- [Pane reads](docs/pane-reads.md) — reading a worker's pane
- [Restart a worker](docs/restart-worker.md) — the kill-and-resume procedure
- [Orphan recovery](docs/orphan-recovery.md) — stop + recreate a remote worker whose container or pod is gone (canonical)
- [Answer pointer](docs/answer-pointer.md) — the Stop hook that points at a held board answer without carrying it

Architecture, the spawn ledger and the known gaps are documented in [CLAUDE.md](CLAUDE.md) — that file is for agents working in the tree, not for using the plugin.

## The Go daemon

The supervisor's daemon and its PreToolUse hook are Go, and live in this repo
(absorbed from `bborbe/claude-wrapper` on 2026-12-08, history preserved):

| Path | What |
|---|---|
| `main.go`, `main_*.go` | the daemon — the flagged tick, the reaper, the keepalive cursor |
| `cmd/hook` | the PreToolUse hook every session runs on every tool call |
| `pkg/` | the daemon's packages (`handler`, `a2a`, `hook`, `sweepgate`, `fleetsnapshot`, …) |

```bash
make build          # build the daemon
make install        # codesign + install to ~/.local/bin/claude-wrapper
make install-hook   # build cmd/hook, smoke-test it, swap into ~/.claude/hooks/hook
make go-test        # the Go suite
```

The installed names stay `claude-wrapper` on purpose: the launchd label
(`de.bborbe.claude-wrapper`), the `~/.local/bin/claude-wrapper.sh` shim and the
`bborbe/tap` cask all keep that name — only the module path
(`github.com/bborbe/claude-supervisor`) and the release source change.

## Development

```bash
make precommit      # plugin side: versions, changelog, spawn mode, content checks, server tests
make precommit-go   # Go side: tidy, format, lint, go test
```

`make test` is the server (JS) suite; `make go-test` is the Go suite — one name per suite, no shadowing.

## The daemon boundary

Every call between claude-supervisor and attention-controller is an HTTP route with a named direction. This table is the contract: a route added on either side must be listed here, and `interaction_table_test.go` fails when it is not.

<!-- interaction-table:start -->
| Method | Route | Direction | Purpose |
|--------|-------|-----------|---------|
| GET | /api/1.0/attention | claude-supervisor → attention-controller | List open cards |
| POST | /api/1.0/attention | claude-supervisor → attention-controller | Post a card |
| GET | /api/1.0/attention/{itemID} | claude-supervisor → attention-controller | Read one card |
| POST | /api/1.0/attention/{itemID}/answer | claude-supervisor → attention-controller | Answer a card |
| POST | /api/1.0/attention/{itemID}/attempt | claude-supervisor → attention-controller | Record a delivery attempt |
| POST | /api/1.0/attention/{itemID}/close | claude-supervisor → attention-controller | Close a card |
| POST | /api/1.0/attention/{itemID}/escalate | claude-supervisor → attention-controller | Escalate a card |
| GET | /api/1.0/attention/history | claude-supervisor → attention-controller | Read answered cards |
| POST | /api/1.0/attention-child-token | claude-supervisor → attention-controller | Mint a child token |
| GET | /api/1.0/session-ledger | claude-supervisor → attention-controller | Read spawn rows |
| POST | /api/1.0/session-ledger | claude-supervisor → attention-controller | Publish a spawn row |
| GET | /api/1.0/session-ledger/{sessionID} | claude-supervisor → attention-controller | Read one spawn row |
| PATCH | /api/1.0/session-ledger/{sessionID} | claude-supervisor → attention-controller | Amend a spawn row |
| GET | /api/1.0/session-heartbeat | claude-supervisor → attention-controller | Read live sessions |
| POST | /api/1.0/session-heartbeat | claude-supervisor → attention-controller | Publish a heartbeat |
| GET | /api/1.0/who-needs-me | claude-supervisor → attention-controller | Read the needs-you feed |
| POST | /api/1.0/pending-wakes/drain | claude-supervisor → attention-controller | Drain queued wakes |
| GET | /api/1.0/sessions | attention-controller → claude-supervisor | List sessions |
| POST | /api/1.0/sessions | attention-controller → claude-supervisor | Resume a session |
| GET | /api/1.0/sessions/{sessionID} | attention-controller → claude-supervisor | Probe one session |
| POST | /api/1.0/sessions/{sessionID}/answer | attention-controller → claude-supervisor | Deliver an answer |
| POST | /api/1.0/sessions/{sessionID}/message | attention-controller → claude-supervisor | Post a turn |
| GET | /api/1.0/sweep/subjects | attention-controller → claude-supervisor | List sweep subjects |
| GET | /api/1.0/sweep/verdict | attention-controller → claude-supervisor | Read a gate verdict |
| POST | /api/1.0/sweep/wake | attention-controller → claude-supervisor | Wake a subject's manager (the Go wake; replaces the deleted `manager-wake.py`) |
| GET | /api/1.0/panes | attention-controller → claude-supervisor | List panes |
| POST | /api/1.0/panes/{paneID}/activate | attention-controller → claude-supervisor | Activate a pane |
| POST | /api/1.0/panes/{paneID}/kill | attention-controller → claude-supervisor | Kill a pane |
| GET | /api/1.0/panes/{paneID}/text | attention-controller → claude-supervisor | Read a pane's text (optional `?scrollback=N`) |
| POST | /api/1.0/panes/{paneID}/text | attention-controller → claude-supervisor | Type into a pane |
| POST | /api/1.0/tabs/{tabID}/activate | attention-controller → claude-supervisor | Activate a tab |
<!-- interaction-table:end -->

Non-HTTP channels are listed below. They are not part of the route contract; they are read by the grep probes in the same test and by `One Writer Owns the attention and worker-manager State Folders`.

<!-- interaction-channels:start -->
| Channel | Owner | Status |
|---------|-------|--------|
| `~/.claude/state/attention` | attention-controller | Converging — three writers until the sibling task lands |
| `~/.claude/state/worker-manager` | claude-supervisor | Converging — two writers until the sibling task lands |
| `~/.claude/state/command-approval` | attention-controller | Single writer (`cmd/approve-run`); no reader in either repo |
| subprocess exec | none | No exec of one binary by the other, either direction |
<!-- interaction-channels:end -->

## The vault-api read surface

The sweep gate reads goal and topic pages through vault-api rather than opening
them from disk. Two routes carry what it needs:

| Route | Response |
|---|---|
| `GET /api/v1/goals/{id}/content` | `{frontmatter, body}` — the parsed frontmatter keys and the body after the closing `---` fence |
| `GET /api/v1/topics/{id}/content` | `{frontmatter, body, members}` — as above, plus the topic's declared `## Goals` members parsed server-side |

`members` is what makes the topic route worth its own shape: the list
projection's `goals` field is a different thing and is populated for a handful of
topics, while every topic declares its membership in the body. Parsing that body
here would be the client-side frontmatter parse the typed surface exists to
remove.

The routes are additive — the list projections are unchanged.

## License

BSD-2-Clause — see [LICENSE](LICENSE).
