# restart-worker.py

⚠️ **Deleted 2026-12-21 — the guard library is Go now.** `scripts/restart-worker.py` is gone:
`claude-wrapper restart-worker` (`pkg/restartworker`) serves its one entry point
(`restart-worker <session-id> --dry-run`, same stdout and exit codes) and the JSON query
verbs the Python consumers call (`--entries`, `--resolve-owned`, `--find-target`,
`--held-reason`), reusing `pkg/stalledtabs`, `pkg/closeidletab`, `pkg/sessionidentity` and
`pkg/managerfleet`. The kill+resume this page was written about lives in
`claude-wrapper`'s `restart_session` verb (`claude-wrapper --restart-session`,
`pkg/restart.go`). The refusal table below describes the tokens the restart serves,
wherever the code that raises them lives — read it as the contract, not as a map of this
one file. The `--fresh-prompt*` flags named in the Usage section went with the resume path;
a worker's opening turn is now composed by the verb itself.

Restart ONE stale idle session — worker **or manager** — under a narrow allow rule.

A manager's standing mandate (`65 Runbooks/Manager Session.md` § Gate triage class A)
covers killing and restarting a live session whose loaded code is stale. This script is
the narrow, allowlistable way to exercise it: one session id in, one registry pid killed,
the same session resumed in a new tab — never a broad `kill` rule.

⚠️ **The target set is workers AND managers.** Until 2026-10-18 a manager was refused with
`manager-target`. That refusal is gone: the class-A judgement applies to a manager whose
loaded code is stale exactly as it does to a worker's, and a manager was never exempt — it
was merely not covered. Role is still derived (see § *How role is decided*), but it now
selects the **resume colour** and the **re-arm note** rather than a refusal, and
`role-undetermined` is the only role-based stop left.

## Usage

```
scripts/restart-worker.py <session-id> [--dry-run] [--sessions-dir DIR]
                          [--reason code|lapse]
                          [--fresh-prompt <allowlisted>|--fresh-prompt-task]
                          [--allow-busy-lapse]
```

`--dry-run` runs every check and reports what it *would* do, killing nothing. It is the
right way to ask "would this restart be allowed?" without acting.

`--fresh-prompt-task` starts a fresh session whose first turn is
`/vault-cli:work-on-task <this session's anchored task>`, so a restarted worker comes back
on **its own** task instead of unanchored. It is the worker-shaped sibling of
`--fresh-prompt`, and it exists because a fresh session carries no conversation: a literal
`/supervisor:worker-drive` would fall through that command's anchor ladder to
`vault-cli task list --status in_progress` and drive whichever in-progress task it found
first. ⚠️ **The allowlist property survives the task name.** The command is a constant
(`TASK_FRESH_PROMPT_COMMAND`) and only the task name varies; it is escaped for the
double-quoted `bash -lc` context (`bash_dq_escape`) before it is embedded, so no caller can
reach the shell with a command of its own choosing.

⚠️ **`--allow-busy-lapse` is confined to this path.** It requires `--reason lapse` **and** one
of the two fresh-prompt flags, so it can never widen a code-staleness restart or a plain
resume. A `stalled` tab worker is `busy`/`shell` by definition, so the lift is not optional
for that case — and the operator's answer on the card is what authorises it.

The registry is read from `SUPERVISOR_SESSIONS_DIR`, else `~/.claude/sessions`. The load
path is read from `SUPERVISOR_LOAD_PATH`, else
`~/.claude/plugins/cache/claude-supervisor/supervisor`.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success — the pid was signalled and the session resumed (or, under `--dry-run`, would have been). |
| `1` | Refusal. The first line of stdout is the reason token below; the second is the sentence. **Or** an operational failure, printed with an `❌ error:` prefix instead of a token — see below. |
| `2` | Usage error (argparse) — a missing or empty session id, an unknown flag. |
| `3` | Environment fault — **not** a refusal. The first line is `environment-fault`; `vault-cli` could be found neither on `PATH` nor at `$GOPATH/bin` or a known install location, so no launcher can be resolved for any session. Checked before every refusal, so a broken caller environment never reads as a guard declining. |

A refusal is a printed reason, never a traceback.

## The restart refusals

Each exits `1` with its token as the first line of stdout. Every one fires **before**
anything is signalled, so no code path reaches `os.kill` on a target it has not cleared.

| Token | Fires when | Why it is a refusal |
|---|---|---|
| `unknown-session-id` | No registry entry carries that id — or the registry directory itself could not be read. The message says which. | An id that cannot be resolved cannot be safely acted on, and an unreadable registry cannot prove the id is absent. |
| `ambiguous-pid` | More than one registry pid claims that session id, or the entry carries no integer pid. | The pid must be unique. Killing one of two claimants is a coin flip on someone else's work. |
| `busy-target` | `status` is not `idle`. | A mid-turn kill loses the in-flight work. |
| `headless-target` | `kind` is not `interactive`. | A headless worker has no reliable resume guard, so its liveness stays undetermined — see `a separate task`. |
| `held-session` | The session carries an operator hold (`${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/session-holds.json`, default `~/.local/state/claude-supervisor/session-holds.json`; or `~/.claude/state/session-holds.json` when the moved store does not exist yet; written by `/supervisor:hold`). | A hold says the session is not yours to touch at all, which outranks `busy-target`'s "the moment is wrong". Restarting is exactly the act the hold prevents, and only the operator releases it. |
| `role-undetermined` | No role signal could be read. | Fail closed. An unreadable index proves nothing about a role; never assume worker. |
| `stale-load-path` | None of the three inputs — newest load-path copy, the worker's MCP config file(s), the launcher script — is newer than the session's own start, or the session carries no parseable start time. | Nothing would load differently — the restart buys nothing. |
| `task-terminal` | The session's anchored task reads `completed`, `aborted` or `hold`, or carries a `defer_date` in the future. The message names the session id, the task and its status. | The work is finished, so a resume restarts a session for a closed task and undoes the close. Measured 2026-11-11: session `2e540d65` was reaped at 07:18:34Z with a `completed` task and was live again at 07:33:55Z. The status is read from disk at resume time, never from a census taken earlier in the round — a task that flips between enumeration and the spawn must be refused. |
| `no-task-anchor` | A resume needed an opening turn composed from the session's own task, and no task claims it (absent or unreadable). The verb's `restartPrompt` returns it; a caller-supplied `prompt` never reaches this refusal. | A resumed session starts with no conversation, so its first turn is the only thing that can bind it to work. An unanchored resume spends a spawn slot to produce a session that drives nothing. |
| `task-handed-off` | A resume needed an opening turn composed from the session's own task, and that task has moved to a successor — its `claude_session_id:` names another session while ours survives only in `metrics_sessions`. | Restarting would put a second worker on a row this session no longer owns. |

## Operational failures — not refusals

Exit `1` with an `❌ error:` prefix is an **operational failure**, not a refusal about the
target. The one case today is `PermissionError` from `os.kill`: the pid resolved and the
session id is known, but the caller may not signal it. It is deliberately *not* reported
under a refusal token — reporting it as `unknown-session-id` would send the operator
hunting for a typo in an id that was in fact found. The tokens above stay exactly
those; this is a different class of failure, and the prefix is what distinguishes them.

## How "stale" is decided

Runbook precondition 4 says: *"Something must actually load differently. Verify the fix is
present in the copy that will be executed — the load path, not the marketplace clone —
before killing anything."*

The script enforces it rather than leaving it to memory. It takes the newest directory
under the **load path** (never the marketplace clone, which updates independently of what
a running session loaded) and compares its mtime against the session's own `startedAt`.
Code is not the only thing a restart reloads. Claude Code spawns MCP servers from the
config it read at session start, and `/mcp` Reconnect never re-reads that file — so a
changed `env` in the MCP config, or a changed launcher, reaches the worker only through a
restart. The script therefore compares **three** inputs against `startedAt`:

1. the newest load-path directory (as above);
2. every `--mcp-config` path in the worker's **live argv** — `ps -o args= -p <pid>`, read
   before the kill, because the registry carries no argv and afterwards there is no
   process left to read;
3. the launcher script the resume will run — the worker's own, resolved as in
   § *Which launcher the resume runs* below.

Any one newer accepts, and the output's `changed:` line names which input changed. Only
when **all** are no newer does it refuse as `stale-load-path`, and the refusal lists what
it checked. An input that cannot be read — no argv, an unresolved launcher, a
missing file — contributes nothing: it can never turn a refusal into an accept, so the
check falls back to the load path alone. A session with no parseable start time refuses
too, because "cannot be shown to differ" is not "differs".

## How role is decided

The registry carries no role field, so role is **derived**, and the script derives it by
calling `fleet-board.py`'s own functions through the repo's existing importlib
sibling-import — `vault_index()`, `loop_slugs()`, `manager_subject()`, `colour_census()`.
It is not a reimplementation, so the script and the fleet board can never disagree about
who is a manager.

All four of `build_grouping()` Rule 1's signals are honoured:

1. **The root** — the registry `name` is `Fleet Manager`. There is no `Fleet Manager` page
   in `23 Topics`/`24 Goals`, so no other signal catches it, and missing it would restart
   the root manager.
2. **`manager_subject()` Source 1** — `slug(name)` is a member of `loop_slugs()`'s set
   (from the `*.cadence` / `*.stopped` records in `~/.local/state/claude-supervisor/sweep-gate/`) *and* a
   topic/goal title slugs to the same value.
3. **`manager_subject()` Source 2** — the registry `name`, or the name with a
   `<X> Manager` suffix stripped, matches a topic/goal title exactly and case-insensitively.
4. **Colour** — the session's colour is orange (`MANAGER_COLOUR`) for a goal or fleet manager, or pink for a topic manager (`pkg.ManagerChip`).

A predicate covering only signals 2 and 3 would classify the root manager as a worker and
restart it. Note also that the colour comes from `claude-wrapper fleet-colours` (the `Census` read), which reads
the last `agent-color` record in the session **transcript** — *not* from
`~/.cache/wezterm-role-map.json`, which is read at spawn time by `server/config.mjs` and is
what *sets* a manager's colour in the first place.

## The MCP launch-source report

A restart refreshes a session's supervisor MCP server only if the tree that server
**launches from** is current. `~/.claude/mcp-<vault>.json` may point the `supervisor`
server at a workspace checkout rather than the plugin cache, and a checkout lags the
release until someone pulls it — so a restart onto a stale checkout brings the session
back with the same old server code and reads as a success. Measured 2026-10-17:
`spawn_agent` still lacked `mounts`/`secrets` after a fresh process, because the launched
checkout was behind.

The report names the tree and **both versions, read live** — the checkout's
`.claude-plugin/plugin.json` against the newest installed copy under the load path. A
plain file read, deliberately not `git -C` / `git describe`: the question is what the tree
on disk says it is, and a checkout mid-pull has no useful git answer.

```
   MCP source: /Users/…/workspaces/claude-supervisor (0.171.1) · installed 0.171.1
```

When both versions are known and differ, a second line warns:

```
   ⚠️ MCP source version 0.170.0 ≠ installed 0.171.1 — a restart reloads /Users/…/workspaces/claude-supervisor; pull it or the server code stays stale
```

**The warning is keyed on the two versions being known AND unequal**, so a hardcoded
warning cannot pass: equal versions print the source line alone, and that is the control
case. A source whose version cannot be read is reported `unreadable` and never as current
— the failure this report exists to catch is a restart that reloads stale code while
reading as a success, so an unreadable version must not be silent. `unknown` is printed
when the session's `--mcp-config` carries no supervisor entry.

## The allow rule to add

Scope the rule to this script's path only. Never allow bare `kill` / `killall` / `pkill` —
a rule on those is exactly what this script exists to avoid.

```json
{
  "permissions": {
    "allow": [
      "Bash(~/.claude/plugins/cache/claude-supervisor/supervisor/*/scripts/restart-worker.py:*)"
    ]
  }
}
```

Verify live, with two probes — the second must stay anchored on `Bash(`, because an allow
rule is shaped `Bash(<cmd>:*)` and a whitespace-delimited pattern matches no real rule:

```bash
jq -r '.permissions.allow[]' ~/.claude/settings.json | grep restart-worker.py   # exactly 1 line
jq -r '.permissions.allow[]' ~/.claude/settings.json | grep -E 'Bash\([^)]*p?kill(all)?'  # 0 lines
```

## What this script does NOT do

- **It never restarts a held session.** Class A covers a stale session; it does not
  override an operator hold, and adding a hold to that list is an operator decision.
- **It does not fix the headless resume guard.** Headless workers are refused, not handled.
- **It is not the orchestrator.** `commands/restart.md` collapses kill → resume →
  re-orient into one verb and calls THIS script for the kill+resume leg rather than
  reimplementing it, so exactly one kill+resume mechanism exists. Its read-only pre-kill
  probe is the sibling `scripts/restart-precheck.py`, which owns the worktree check and the
  cause-of-death classification; the two scripts share the registry read but not the
  refusal vocabulary — the eight tokens above stay exactly eight.

## `--absent`: resuming a session whose process is gone

The normal path cannot bring back a dead session: it refuses `unknown-session-id` when no
registry entry carries the id, and a dead session's `~/.claude/sessions/<pid>.json` is deleted
with it. `--absent` is a separate entry that inverts that precondition and **holds no kill
path at all** — it never reaches `os.kill`, so it cannot signal a live process. ⚠️ That is not
the same as being harmless: it CAN start a second copy of a live conversation, which is the real
hazard. So it also refuses while any registry entry is unparseable, while a pane record names
the session within the last 10 min with no end after it (a resume through another path
heartbeats before it registers), and while another `--absent` of the same session holds its
lock. Its only caller is `claude-wrapper fleet-keeper`, and only behind the operator's `resume it`
answer on a dead-Fleet-Manager card.

`wezterm` is resolved by absolute path (`SUPERVISOR_WEZTERM`, then `PATH`, then known install
locations), never looked up on `PATH` alone: the keeper runs under launchd with a system-only
`PATH`, where a bare `wezterm` is not found.

It sources what the registry used to carry from the manager registration
(`~/.claude/state/worker-manager/<sid>.json`, written by `claude-wrapper fleet-register`), which outlives
death: the vault gives the `cwd`, and the launcher is resolved with an explicit
`(branch, subject)` manager subject, so a fleet manager takes the vault's `manager_launcher`.
⚠️ Not `manager_subject()`: it knows only topic and goal, so a fleet manager resolved through
it falls to the **worker** launcher rule — still the case on the normal path, recorded as a
known gap.

**The registration's `vault` value is resolved, never matched exactly.** Three writers produce
it and none validates against the configured names: `claude-wrapper fleet-register` defaults `--vault` to
the cwd's basename, `docs/subject-resolution.md` § Recording lowercases whatever it is handed,
and records written before 2026-09-23 may carry a display-case name. Measured 2026-11-18: **42
of 198 live registrations** carried a value that was not a configured name — 6 paths and 36
stale or renamed names — and an exact-name lookup refused every one of them, making the
supported resume path unusable for exactly the sessions it exists to recover.

Resolution is first-match-wins: exact configured name → a path-shaped value whose directory is
a configured vault's path (compared by `samefile`, so a case-only difference resolves on this
host's APFS) → a case-insensitive name match → the legacy alias table (`personal`/`Personal` →
`private-personal`, `Brogrammers`/`brogrammers` → `seibert-brogrammers`). A value matching none
of these is **refused rather than guessed** — resuming a manager into the wrong vault is worse
than refusing it — and the refusal names the value and the configured names it was compared
against. It does not claim a directory is missing, because no directory was named.

Its refusals — first-line token, exit 1, all before the spawn — are its own vocabulary and
leave the eight above unchanged:

| Token | Fires when |
|---|---|
| `not-absent` | a registry entry carries the id, or the registry cannot be read — the process may be alive |
| `held-session` | an operator hold, exactly as on the normal path |
| `unknown-session-id` | no manager registration, so no vault to resume into |
| `task-terminal` | the session's anchored task is already finished — the same guard and the same token as on the normal path, because this is the only resume this script performs for a headless worker and it is the path the 2026-11-11 incident took |

An unresolvable vault or launcher **for this session** is an `❌ error:` operational failure
(exit 1), never a refusal, and fires before anything is spawned.

A missing `vault-cli` is a different fault: it is the caller's environment, not this
session's state. This path reports it under the `environment-fault` token and exits **3**,
exactly as the normal path does — and, per the [exit-code table](#exit-codes), that check
runs **before every refusal**, so `environment-fault` outranks `not-absent`, `held-session`
and `unknown-session-id` on a host with no `vault-cli`. The probe is suppressed when
`SUPERVISOR_VAULT_CONFIG` names a vault list, so a drill or test that supplies its own
config still runs on such a host.

## Which launcher the resume runs

The resume runs the **worker's own launcher**, never the caller's. A launcher script exports
what the session needs before it execs `claude` — the router base URL, the model, and the
`--mcp-config` file — so a resume through bare `claude` brings the session back on a reduced
MCP surface and possibly the wrong backend, while still exiting `0`. Measured 2026-10-10: a
manager with no `CLAUDE_SCRIPT` restarted a worker, the `changed:` line named bare
`~/.local/bin/claude` as the launcher, and the resumed process had no `--mcp-config` and no
`a2a` server.

Precedence is the spawn path's (`server/spawn-cwd.mjs` `resolveTaskLauncher`): the task bound
to the session — matched on its whole id set, `claude_session_id` plus every
`metrics_sessions[].session_id` — names a `launcher:`; else the vault's configured
`worker_launcher`; else the `claude_script` of the vault whose path holds the session's `cwd`
(from `vault-cli config list`). A bare name resolves beside the vault launcher. A value that
is not a plain path, two task pages claiming the session, a `cwd` under no vault, or a
launcher file that does not exist all leave it **unresolved** — and an unresolved launcher
refuses **before the kill** with an `❌ error:` line, the same operational class as a missing
`cwd`. It is not a target refusal, so the eight tokens stay eight. The output's `launcher:`
line names the file and its source (`task` / `worker-default` / `vault`).

⚠️ **A goal's `launcher:` is not consulted**, on this path or the spawn path. It states how
the goal's MANAGER runs; inheriting it resumed every worker under such a goal on its manager's
Opus launcher (measured 2026-10-22, 12 private-personal goals). A manager resumed through this
script takes the manager rule instead — the subject page's `manager_launcher:`, then the vault's
configured `manager_launcher` (`manager-default`), then the `-claude` sibling (`claude-sibling`)
for a vault-cli too old to emit the key.

⚠️ **A `role: human` task resolves exactly like a worker** (operator ruling 2026-11-20,
matrix Rule 4): the task's own `launcher:` (`task`), then the vault's `worker_launcher`
(`worker-default`), then `claude_script` (`vault`). The `-claude` sibling and
`manager_launcher` are never consulted for a human row — the earlier 2026-11-06 rule that
sent every human row to the Claude launcher is removed, because it put routine operator rows
on Opus 5.5 for no reason (measured 2026-11-20: BRO-22863 Check Alerts). The manager rule
above still applies to managers only.

**`restart_session` runs the same rule in-process** (`pkg/restart.go` `restartLauncher`, through
`resolvelauncher.Resolve`), before the kill, for a tab and a headless restart alike. Until
v0.577.3 it took the vault's worker launcher for every session, so a manager whose page named
`manager_launcher: cc-private-claude` came back on the worker model (measured 2026-12-21).

- The reply carries `launcher`, the script the session was started with, and `launcher_source`,
  the rule that chose it.
- Only a goal or topic page whose `claude_session_id` is this session decides; `metrics_sessions`
  is history. A manager no page claims, such as the fleet manager, takes the vault's
  `manager_launcher`.
- A **manager** whose launcher cannot be resolved or executed is refused `launcher-unresolved` and stays
  alive: a fallback would change its model silently.
- A **worker** whose page cannot decide keeps the worker chain, and `launcher_source` says why.

## The one deliberate copy

The resume recipe (`wezterm cli spawn … --resume <session-id>`, with the four
`CLAUDE_CODE_*` variables unset and `CLAUDE_CODE_ENTRYPOINT=cli` set in the `env` prefix) is
copied from `commands/open.md` Step 3.1. A markdown command is not executable, so the two are
kept in lockstep by hand. ⚠️ The positive assignment is not optional: `wezterm cli spawn`
forwards the CALLER's environment, so a resume driven by a headless leg would register a real
tab as `sdk-cli` and the census would chart it `invalid / headless` (measured 2026-11-12 on
five live goal managers).

⚠️ **The LAUNCHER is no longer part of that copy, and must never become part of it again.**
`commands/open.md` § 3.1 used to state the precedence in prose — *"apply the rule yourself"* —
so whichever session ran the resume picked the value and nothing checked the result. Measured
2026-11-07: two `role: agent` rows with no `launcher:` were resumed as
`cc-private-claude --resume … /color cyan` because the manager session that resumed them ran on
Opus. The rule is exposed as `claude-wrapper resolve-launcher` (Go port; the open endpoint applies the same rule in code), which prints
`<launcher>\t<source>\t<role>\t<chip>` from `resolve_launcher` — so the resume and the restart
share one rule and one answer, and the chip follows the ROLE rather than the caller.
