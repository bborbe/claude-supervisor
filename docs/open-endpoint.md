# The open endpoint

`POST /api/1.0/open` and the MCP tool `open_rows` open a task, goal or topic the way its role
requires, and return one verdict per row. The flagged reopen tick routes its rows through the
same decision (spec `open-tick-reroute`). This page is the contract with the caller
(`claude-supervisor`'s `/supervisor:open`) and holds the recipes the decision executes. The specs
are `specs/open-endpoint.md`, `specs/agents-key-removal.md` and `specs/open-tick-reroute.md`.

The rules are not owned here. Role × mode comes from `claude-supervisor/docs/role-mode-matrix.md`
(Rules 1, 2, 4 and § Answer-path remedy). The open branches come from `claude-supervisor`
`commands/open.md` (plugin 0.341.2), Steps 0.6, 2A, 2B, 2C and 3. This page records how the
wrapper executes those rules. It does not re-decide them.

## Request

```json
{"rows": [{"kind": "task", "vault": "private-personal", "name": "<title>", "first_step": "<optional text>", "interactive": true}]}
```

- `kind` is `task`, `goal` or `topic`.
- `vault` is a configured vault name.
- `name` is the page title. It must contain no path separator and no control character.
- `first_step` is typed in front of the work command, separated by a blank line. It mirrors
  `/supervisor:open --first-step`.
- `interactive` / `headless` are the caller's explicit mode override. Exactly one may be true;
  both is `override-conflict`, neither means no override. The override sets an **effective
  role** for routing and both role guards (`interactive` → `human`, `headless` → `agent`) and
  writes nothing to the page. **Task rows only** — a goal or topic row is refused
  `override-unsupported-kind`. It mirrors `/supervisor:open --interactive` / `--headless`.
- One row is a single open. Many rows are a flagged batch, processed in request order.
- The caller's own session id travels in `X-Claude-Code-Session-Id`. It is what the answer-path
  probe checks.

## Verdict

| Field | Values |
|---|---|
| `kind`, `vault`, `name` | echoed from the request |
| `role` | `agent` · `human` · `manager` |
| `role_source` | `on-disk` · `defaulted` · `kind` (goal/topic) |
| `mode` | `headless` · `interactive` — the mode actually used |
| `mode_note` | empty, `normalised interactive->headless`, or `override -> <mode>` |
| `mode_source` | `row` · `override` — what decided `mode`. This is the **open verdict's own field**; it is not the spawn ledger's `mode_source` (`argument`/`env`/`config`/`default`) and not the restart verdict's (`carried`/`override`). |
| `branch` | `jump` · `live` · `resume` · `create` · `yours` · `refused` · `in-progress` |
| `path` | `headless` · `tab` · `none` |
| `window_key`, `window_id` | role-map key and id; set only when `path` is `tab` |
| `session_id`, `pane_id` | set when known |
| `start_failed` | `true` when a tab (resume or create) opened but its start command never reached the pane; the row is not "opened" — it failed to start |
| `bind` | the endpoint's own page bind — a task row, or a goal or topic tab row — or `null`; see below |
| `reason`, `remedy` | set only when `branch` is `refused`, or with `start_failed` (reason `start-failed`) |
| `message` | free text: the refusal's detail, or a best-effort start-command note on an opened tab |

A field that is not decided for a row (a row refused at the page read has no role yet) is the empty string; `window_id` is null unless the row opened a tab.

`bind` is an object `{task, session_id, action}` — plus `error` when `action` is `failed` — or
`null` when the row bound nothing (a refused row, an open that named no page, or
an empty session id). The `task` field carries the row's subject, so on a goal or topic tab row it
is the page's title.
`action` is `stamped` (the page had no `claude_session_id`, or one with no transcript here that
the open abandoned, so the endpoint wrote the new id), `appended`
(the page already carried a `claude_session_id` — this session's own child, or another session's —
so the endpoint wrote nothing) or `failed` (with `error` set; the child is already live, so a bind
failure never fails the open). **Task, goal and topic tab rows all bind.** No
`metrics_sessions` entry is written on either arm — on a task that entry stays with
`/vault-cli:work-on-task`, one writer per field, and a goal or topic page has no metrics subcommand at all.

**Goal tab rows bind.** A goal manager's page stamp used to depend entirely on its
`/vault-cli:work-on-goal` start turn, and that turn may never run — measured 2026-11-23 20:51:49,
the start command was not sent (`the keystrokes reached the pty but the Enter did not take effect`)
and the goal page kept no `claude_session_id` while its manager ran. The tab opener now writes the
bind itself, **before** its start commands run, so a start command that never lands cannot change
it. That ordering is why a fresh goal page reads `stamped` rather than `appended`: the endpoint's
write lands first.

⚠️ **`appended` does not mean "someone else owned it".** The opening turn is sent inside the spawn,
before the bind reads the owner, and that turn is `/vault-cli:work-on-task "<task>"` — which stamps
the task itself when its transcript title matches. So on a fresh task the endpoint's read can
already see this session's own id and report `appended` rather than `stamped`. The action records
what the endpoint did, truthfully, but it is not a statement about who owned the task beforehand.

It exists because a task file cannot answer the question. That same child stamp is why a file-level
read cannot distinguish the endpoint's write from the child's: measured 2026-11-22, a fixture read
empty at open time and carried a stamp minutes later with the endpoint never binding. `bind` is the
endpoint's own record, so a caller can tell the endpoint's write from the child's.

A resume-open therefore appends a second `metrics_sessions` row for a session id the child's own
`work-on-task` also appends. That duplicate-id append is accepted by `bindSpawnedTask`'s contract
and is not new — `spawn_agent`'s resume path already produced it.

`reason` tokens: `daemon-unreadable`, `missing-row`, `row-unreadable`, `undecidable-role`,
`manager-mode-headless`, `bg-session`, `override-conflict`, `override-unsupported-kind`, `truncated-id`,
`liveness-unreadable`, `answer-path`,
`role-map-key-missing`, `hold-window`, `goal-loop-unsupported`, `target-unsupported`, `in-flight`,
`spawn-refused`, `vault-mismatch`, `start-failed`, `page-finished`, `parked`, `no-caller-session`,
`foreign-assignee`, `job-running`, `owner-unreadable`.

`daemon-unreadable` is the one token that is **not** a property of the row it answers: the daemon
could not read its own vault (typically macOS Full-Disk-Access was revoked by a binary upgrade), so
every row would fail identically. It is returned **once for the whole batch** — see § Response.

Each verdict also writes one log line:

```
open: row=<vault>/<kind>/<name> role=<r> mode=<m> branch=<b> path=<p> window=<id|none> reason=<reason|-> caller=<sid|tick|-> force=<true|false> park=<marker|-> bind=<action>:<sid>
```

`caller=` is the calling session id (`tick` for the daemon's own open, `-` when a request carried none), `force=` the row's force flag and `park=` the park marker the row carried (`-` when not parked). They let an audit tell an operator's open from an agent's and see the park a forced open went over. `bind=<action>:<sid>` carries the endpoint's own page write and names the session it bound, so a tick-driven open leaves an artifact a reader can check without the verdict JSON. It is omitted entirely when the verdict's `bind` is null — a row that bound nothing must never read as a failed write.

## Response

```json
{"verdicts": [<verdict>, ...]}
```

One verdict per request row, in request order. A malformed request is `400` on REST and `isError`
on `open_rows`, with nothing opened.

**One exception:** when the daemon cannot read its own vault, the response carries exactly **one**
verdict with `reason: daemon-unreadable`, whatever the row count. Reporting it per row is what made
a single broken daemon read as N broken pages; the message names the vault and the OS error, and the
log gets one line rather than one per row.

## Request budget

The open path blocks synchronously on work that can outlast the caller's MCP tool-call timeout
(60 s): `spawnCaps.ReserveStart` sleeps the start-rate delay inline (up to `MaxStartDelay`, 5 m), a
tab open waits up to `openStartWait` (60 s) for its composer, a headless resume waits up to
`resumeOpeningTurnBound` (60 s) for the child's first turn, and a batch opens its rows one at a
time. Observed 2026-12-18: a goal manager's `open_rows` call returned `The operation timed out.`
after 60.4 s with no verdict and no record.

`OpenSurface.Serve` therefore waits at most `OpenRequestBudget` (45 s) for `OpenExecutor.OpenRequest`.
A request that outlives the budget returns **one `in-progress` verdict per row** (`branch:
in-progress`, `path: none`, the row echoed, `message` naming the budget) and writes a failure
record for each row to `~/.claude/state/claude-wrapper/open-timeouts.jsonl` (override:
`OpenSurface.TimeoutRecordPath`) — one JSON line carrying `at`, `budget_ms`, `task`,
`task_identifier` (the vault-api row id, resolved once per kind/vault under a bounded 2 s `OpenTimeoutLookupBudget` lookup — empty when that lookup fails or expires), `vault`, `kind`, `key`
(`<vault>/<kind>/<name>`) and `caller_session_id`. The daemon logs one `open timeout: row=<key> ...`
line per row. The executor keeps opening the rows on a detached context after the early answer, so
the row is neither dropped nor left unowned; a caller that re-runs `open_rows` reads its live state.

## Decision order

The first match wins. Every refusal is decided before the first side effect.

0. Probe every configured vault root once, before any per-row read. A root that cannot be opened
   and read → the whole batch is `daemon-unreadable` (one verdict). This is what separates a broken
   daemon from a broken page.
1. Read the page. No page → `missing-row`. Read error → `row-unreadable`.
2. Role:
   - task, absent or blank `role` → `agent`, `defaulted`;
   - task, unrecognised value → `undecidable-role`;
   - task, `role: manager` → `yours`;
   - goal or topic → `manager`, `kind`.
3. Mode by Rule 2:
   - agent → `headless`, and a stored `interactive` is normalised;
   - human → `interactive`;
   - manager → `interactive`, and a goal or topic page declaring `mode: headless` → `manager-mode-headless`.
4. Unported fields: task `goal_loop: true` → `goal-loop-unsupported`. Task `target:` other than
   absent or `local` → `target-unsupported`.
5. Recorded `claude_session_id` that is not a full 36-character UUID → `truncated-id`. Registry
   unreadable → `liveness-unreadable`.
6. Branch:
   - live with a pane, on a human or manager row → `jump`;
   - live otherwise, including any live agent row → `live`;
   - recorded, not live, with a transcript on this machine → `resume`;
   - recorded, not live, without one → `create`, after the foreign-work guard below;
   - nothing recorded → `create`.

   A goal or topic whose recorded id is absent or has no transcript, but with a live registry entry
   under its manager name → `jump`. The tick path never jumps; it records `jump` and `live` as skipped.
7. Headless rows (agent `resume` or `create`) run the answer-path probe first, except on the tick
   path. Tab rows resolve their window:
   - `Direct` for human, `Managers` for manager;
   - file, key or `window_id` absent → `role-map-key-missing`, naming the key;
   - window id equal to `Hold.window_id` → `hold-window`.
8. Write back a defaulted `role` or an absent/normalised `mode` on task rows, then spawn. Spawn
   caps, start-rate, the terminal-task guard and any launcher/ceiling script refusal →
   `spawn-refused`, with the refusing component's own message.

**A recorded id with no transcript ran on another machine.** `claude --resume` cannot continue it, so
the open creates a fresh session and the page bind replaces the old id, for a task, a goal and a topic
alike. Because the work may still be someone else's, three cases are refused first, and a refused open
leaves the page's id unchanged:

- `job-running` — the page's `current_job` is set, so a cluster job is still on it. No override.
- `foreign-assignee` — `assignee` is set and differs from `vault-cli config current-user`. Only
  `force: true` with an attention card the operator answered for this row takes it over
  (the card rules are listed under the park gate below); the operator's flag alone does not. The
  verdict message and one log line name the previous assignee.
- `owner-unreadable` — one of those values could not be read. The guard fails closed.

The `job-running` and `foreign-assignee` messages, and the message of the fresh session, name where
the recorded session was created: the page's `claude_session_host` (`burn`, `k8s/nukedev`), or `an unknown host` when the
page names none or it cannot be read. The host only explains; the local transcript decides.

The values are read fresh through `vault-cli`, never from the row's page projection, which does not
carry them. A transcript lookup that fails counts as "present", so the open resumes.

**The daemon never starts a session for a finished page.** In tick mode a `resume` or `create`
decision on a page whose `status` is `completed` or `aborted` is `refused` with reason
`page-finished`, for a task, a goal and a topic alike. Every automatic open takes this path: the
keep-alive procedures, the event wake, the flagged tick and the reconcile nudge. A request-mode
open (`/supervisor:open`) is not refused by it, so a finished goal or topic can still be opened by
name; a finished task keeps its own terminal-task guard in both modes.

**The park gate reads `running`, then sleep, then defer.** `Park` evaluates in this order, first
match wins:

1. **the stand-down** — an explicit `running: false`, on every kind, unless the operator's flag
   keeps the unfinished page running (`FlagKeepsRunning`). A planted `.stopped` marker
   and a legacy `stopped`/`stop_date` page field are read by no path here; they are inert, and
   [[Cutover Sets running on Every Open Session and Deletes the .stopped Files]] deletes them.
   Presence is what tells a stand-down from an absent field: a task's comes from its record
   frontmatter, a goal's or topic's from the list projection's `running_set`.
2. **the sleep** — a `.sleeping` marker naming a future instant.
3. **the defer** — a `defer_date` that has not passed.

`force: true` overrides a park ONLY with the operator's authority. The daemon accepts a forced
open when any one holds:

- the row carries the operator flag that keeps it running (`FlagKeepsRunning`: `flag: true` set by
  `operator` or `legacy`, on a non-terminal page);
- the row names `operator_card: <item-id>` and the attention store reports that card was answered
  by the operator for this exact row: the answer is a delivered one (`answer_delivery: delivered`
  — a card reopened after a failed delivery still carries its old answer fields) and a positive
  consent option (a recognised yes label — the check fails closed, so an unknown or negative
  wording is never consent); its `answerer` is not `manager`; `answered_by` is an operator arm
  (`operator` or `attention-board`) and `resolved_by` is empty (a session id is never operator
  consent); the store-written `answered_client` is present, not automation, loopback, and a
  browser user agent; and the card names this exact row — its `subject` matches kind/vault/name
  exactly (an absent vault or kind is not a wildcard), or its payload/context carries an exact
  reference: a quoted `vault/kind/name` key, or an obsidian link whose vault matches and whose
  file is the row's kind folder plus its exact name — never a bare name or a substring of a
  longer name.

No caller-supplied identity is trusted: the session id arrives in an unauthenticated header, so
no session-role bypass exists. The operator's own Start works because it writes `running: true`,
which lifts the stand-down before the open.

An agent's or a manager's bare `force: true` is refused with reason `parked`; the refusal names
the card route (`attention-ask post`) and never advises force. An unreadable marker or an
unreadable attention card fails closed. A refused forced open writes nothing to the page.

## Vault-family guard

A daemon serves exactly one vault **family** — the vault it was launched for and every vault
sharing that family's prefix (`private`, `seibert`, `assistant`). It must never open a row from
another family: that row's worker would be held by a daemon whose manager never queries its
parks, so its prompt has no answer path and it exits having done nothing. (Measured 2026-11-23:
the brogrammers daemon resumed a `private-personal` task headless through its flagged reopen
tick; 18090 returned `404 unknown session` for it, so its park could not be answered.)

The guard is decided **after the vault resolves and before the page is read**, so it fires before
any side effect on every branch — request, tick, jump, live, resume and create alike. A row whose
vault is outside the daemon's family is `refused` with reason `vault-mismatch`; the message names
both vaults it found in conflict (the daemon's own vault and the row's), matching
`claude-supervisor` `fleet-surface.md` § Spawn a worker's world precondition. Nothing is opened,
written back or spawned.

**The flagged tick drops a foreign row at SELECTION, one gate earlier.** Its open-time refusal is
correct but too late to be the only gate: a row it can never serve still costs an attempt, and
because the private-family daemon ticks every 2 minutes while the brogrammers daemon ticks every
15, the foreign daemon re-attempts a satellite row on nearly every one of the owning daemon's
intervals. Measured 2026-11-24: `seibert-brogrammers/task/BRO-22895 …` was refused
`vault-mismatch` six times between 13:23:26 and 13:33:10 while the owning daemon never logged an
`open: row=` line for it at all. `FlaggedTick` therefore carries the same `DaemonVault` and checks
it first in `classify` — before provenance, freshness, the park gate and any registry probe — so a
foreign row is `skipped` with reason **`foreign-vault`** and never enters the open batch. The
skip reason is deliberately NOT `vault-mismatch`: the two count in different fields
(`skipped_by_reason=` vs `refused_by_reason=`) and mean different things — "not mine" versus
"you asked me for something that is not mine". The open-time refusal stays as the backstop for
`POST /api/1.0/open` and `open_rows`, which name a row explicitly.

The selection-time compare is **name-only**, a deliberate narrowing: a flagged row carries the
vault's name and never its path, so the tick's call passes an empty target path and
`RefuseForeignVault` falls back to the family compare rather than its same-path allowance. A
daemon whose own vault name resolves to a different family than the names its rows carry
therefore opens nothing (every row skips `foreign-vault`) — the honest outcome for a
misconfiguration, and a visible one. Both production daemons resolve a real configured name, so
the two comparisons agree.

The same guard sits on the headless spawn path (`spawn_agent` and `SpawnOpenHeadless`), which
resolves the target vault from `vault` or `cwd` and refuses a family mismatch identically.

The daemon's own vault comes from `-vault` when given, else the vault of `-sweep-gate-vault`.
A daemon started with neither runs the guard **disabled** and logs a WARNING naming that, so a
guard that is off is visible rather than assumed on. Both production daemons name their vault in
`-sweep-gate-vault`.

## Answer-path probe

```
claude-wrapper answer-path-check --session-id <X-Claude-Code-Session-Id>
```

- An `OK` verdict passes; `REFUSED` refuses, with the reason on stdout.
- An unreadable registration, an unreadable liveness read, or an absent header also refuses.
- The remedy is always: *arm this session's manager loop and re-run* — `claude-wrapper
  manager-liveness --arm` writes the reach record from its own sentinel probe of the answer
  route. It is never "open interactive", because that is the tab Rule 2 forbids for an agent.
- The probe is in-process (`pkg/answerpath`), not a script path or a daemon flag.

The reach record it reads, and the single writer that produces it, are documented in
[role-mode-matrix.md § Answer-path remedy](role-mode-matrix.md#answer-path-remedy).

The flagged reopen tick runs no probe. It is the daemon itself, not a session with a manager
registration, so the probe has no session to check. This matches the tick's behaviour before
this endpoint.

## Write-back

```
vault-cli --vault <vault> task set "<task>" role <agent|human|manager>
vault-cli --vault <vault> task set "<task>" mode <headless|interactive>
```

- Run as an argv with no shell, only for task rows, only when the value was defaulted, absent or
  normalised. This mirrors `/supervisor:open` Step 0.6.
- A failure is logged as `WARNING` and never blocks the verdict. The next call derives the same
  value again.

## Agent rows: headless resume and create

Agent rows use the same path the flagged reopen uses:

- the in-process supervisor spawn with the vault worker launcher's model and MCP configs;
- `Resume` set to the recorded session id, or empty on `create`;
- the shipping permission mode when the task's `shipping:` reads `true`;
- one opening turn, `<first_step>\n\n/vault-cli:work-on-task "<task>"`;
- a spawn-ledger row;
- a child whose opening turn fails is stopped, not orphaned.

The role map is never read.

## Human rows: Direct tab

- Window: `Direct.window_id`.
- Chip: the vault family's chip, as `ChipForRole` resolves it.
- Launcher per matrix Rule 4: the task's own `launcher:`, else the `-claude` sibling of
  `claude_script`, else `manager_launcher`, else `claude_script`.
- `create`: the work command `<first_step>\n\n/vault-cli:work-on-task "<task>"`, sent
  ready-gated after `/color <chip>`.
- `resume`: the tab starts the launcher with `--resume <session_id> -n "<task>" "/color <chip>"`
  and then sends the same work command, ready-gated.

## Manager rows: goal and topic recipe

Ported from `commands/open.md` Steps 2B item 4 and 2C item 4. Window `Managers.window_id`, tab
name `<subject> Goal Manager` or `<subject> Topic Manager` (`pkg.ManagerName`), chip by kind:
`pink` for a topic manager, `orange` for a goal manager (`pkg.ManagerChip`). The role map's
`Managers` chip is not read for a manager.

**Launcher.**

```
<python3> manager-launcher.py "<manager_launcher absolute path>" "<goals_or_topics_dir>/<subject>.md" --default-source manager-default
```

- It prints `<launcher>\t<source>`.
- A non-zero exit → `spawn-refused` with its output. The wrapper does not fall back to the
  goal's member tasks; that choice stays with the caller.
- `<subject>` reaches argv as one element, never through a shell. A subject containing `/` or
  `..` was already refused at request validation.

**Topic ceiling (topic `create` only).**

In-process since 2026-12-10 (`pkg/open_tab.go` `runTopicCeiling`); `scripts/topic-spawn.py`
is deleted.

- The topic page must exist under `<vault>/23 Topics/` (exact basename, case-insensitive)
  and declare `page_type: topic` → else `spawn-refused` naming the page or the missing
  declaration.
- The manager ceiling is not re-checked here: `enforceCaps` runs immediately after and
  applies `spawn.maxManagersSoft` from the spawn ledger. The deleted script read the same
  ceiling from `fleet-board --manager-count`, so the two count sources can disagree — see
  `TestTopicCeilingCountsCanDisagree`.

**Spawn.** The tab starts `<launcher> -n "<subject> Goal Manager|Topic Manager" "/color <chip>"`
(`/color pink` for a topic manager, `/color orange` for a goal manager), with the existing
pane hygiene the tab client applies: exit recorder, `CLAUDE_CODE_ENTRYPOINT=cli`, and the
inherited-session variables unset. On `resume` it starts
`<launcher> --resume <session_id> -n "<subject> Goal Manager|Topic Manager" "/color <chip>"`.

**Start commands.** Every send waits on the wrapper's pane readiness verdict, the same gate
`SendWhenReady` uses. It is never a fixed sleep. A send that never reaches a ready composer is
not made.

| Subject | Commands, in order | Ready wait before each |
|---|---|---|
| goal | `/vault-cli:work-on-goal "<goal>"`, then `/supervisor:goal-loop "<goal>"` | 60 s, then 300 s |
| topic | `/supervisor:goal-loop "<topic>"` | 60 s |

- A start-command timeout is logged and reported in the verdict message. The tab is open, so the
  branch stays `create`/`resume` rather than `refused`.
- `resume` sends the same commands: a resumed manager with no turn is idle, and its loop must
  re-arm.

## Daemon flags

Each defaults to the deployed marketplace clone the running fleet uses, matching
`--flagged-rows-script`.

| Flag | Default | Script it locates |
|---|---|---|
| `--answer-path-check-script` | `~/.claude/plugins/marketplaces/claude-supervisor/scripts/answer-path-check.py` | the answer-path probe |
| `--manager-launcher-script` | `~/.claude/plugins/marketplaces/claude-supervisor/scripts/manager-launcher.py` | resolves a goal or topic manager's launcher |

## Known limitations

- **Duplicate create across calls.** The `in-flight` guard is per-daemon and in-memory. A
  `create` whose session has not yet registered can be opened a second time by a later call. The
  flagged tick's recently-spawned ledger guard covers the tick path only.
- **`goal_loop: true` and non-local `target:`** are refused rather than ported.
- **The probe exemption on the tick path** (above).
