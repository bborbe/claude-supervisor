---
description: Restart ONE named session — worker or manager — in a single verb: kill its registry pid, resume the same session id in a new tab in its own role colour, and tell it what changed (a manager is told to re-arm its loop). Takes a session id (or a pid). Refuses on a dirty worktree the target owns alone, and leaves a resumed session holding a human gate untouched.
argument-hint: "<session-id | pid>"
allowed-tools:
  - Read
  - Bash(curl -fsS http://localhost:18090/api/1.0/panes:*)
  - Bash(curl -fsS -X POST http://localhost:18090/api/1.0/panes:*)
  - Bash(python3:*)
  - Bash(ls:*)
  - Bash(sort:*)
  - Bash(tail:*)
  - Bash(~/.claude/plugins/cache/claude-supervisor/supervisor/*/scripts/restart-precheck.py:*)
  - Bash(claude-wrapper --restart-session:*)
---

Collapse kill → resume → re-orient into one verb, for a **worker or a manager**. The Fleet Manager did this by hand on 2026-09-20 — killed a pid, re-spawned with `claude --resume`, then told the resumed session it had been restarted — and the third step was forgotten on the first pass, because a resumed session replays its own pre-kill transcript and cannot tell on its own that the thing it was waiting for already happened.

**This command is the orchestrator. It is not a second kill mechanism.** The kill+resume leg belongs to `claude-wrapper`'s `restart_session` verb (`claude-wrapper --restart-session`, the same verb the `mcp__supervisor__restart_session` tool serves), which carries the single-pid kill, the target refusals, the ledger row and the caps. Calling it is the whole point: a second copy of the resume recipe is how the fleet ends up with two mechanisms that disagree. What this file owns is what the verb does not — the pre-kill worktree probe, the cause-of-death branch, the conditional message, and the report.

⚠️ **Tier: manager and fleet manager. Never from a worker.** A restart resumes a session, and resuming is dispatch — a worker never opens or resumes a session (`docs/session-tiers.md` § The worker boundary). The script's own `busy-target` refusal independently stops a session restarting itself, because a session running this command is mid-turn by definition.

⚠️ **`/supervisor:worker-restart` is a deprecated alias for this verb.** It keeps working, so anything already calling it is not broken; new callers use `/supervisor:restart`. The alias is why the `worker-` prefix exception in `docs/session-tiers.md` survives at all.

**The two-axis contract is `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Spawn a worker — read it there, do not restate it here.** The row's declared `mode:` picks the path first, liveness then decides only among the rows path A can serve, and cause of death picks whether anything is typed afterwards. That section is the single home of the rule.

## Argument

A session id, or a pid. A pid resolves through `~/.claude/sessions/<pid>.json` — the registry is authoritative because Claude Code deletes the entry on exit. **Never resolve a target from a process listing**: `pgrep -fl` and `ps` print command lines that carry MCP `Authorization:` headers, and they can confirm life but never death. ⚠️ That includes `ps -o comm=` — it reads like the safe column and is not: on macOS it prints the full argv (observed 2026-10-01).

## Step 0 — Resolve the load path and the target

```bash
LOAD_PATH=$(ls -d ~/.claude/plugins/cache/claude-supervisor/supervisor/[0-9]*/ | sort -V | tail -1)
```

The **cache** path, never the marketplace clone: the clone updates independently of what a running session loaded, and the `settings.json` allow rule is scoped to the cache. Order by version numerically — two versions installed in one operation get near-identical mtimes and an mtime sort picks the older one (measured 2026-09-24, PR #194).

⚠️ **`[0-9]*` is load-bearing, not tidier.** The sibling directory `builtin/` holds no `scripts/`, and `*/` matches it; `sort -V` then orders a non-numeric name after every version, so `tail -1` selects `builtin/` and the script path below resolves to nothing. The command fails before it reaches any refusal token. This file uses the form that works.

Then read the registry entry and confirm you have a session id. **A manager target is NOT refused** — the script restarts it and this command re-orients it like any other target.

## Step 1 — Pre-check, read-only

```bash
"$LOAD_PATH"scripts/restart-precheck.py <session-id>
```

Three probes, all read-only, and **the refusal token is the first line of stdout** — branch on it, never on the prose below it:

| Token | Then |
|---|---|
| `dirty-worktree` | **Stop.** The target is the only live session in that worktree and it carries tracked changes. Print the paths the report listed and hand the operator the choice: commit, stash, or pick another target. |
| `ambiguous-pid` | **Stop.** More than one registry pid claims that id; killing one is a coin flip on someone else's work. |
| `unknown-session-id` | **Stop.** No entry carries it, or the registry could not be read. |

**A dirty worktree does NOT refuse when other live sessions share it** — the report says so, with the occupancy count, and the run continues. Measured 2026-09-25: 19 of 25 live interactive sessions sat in a dirty worktree, and all 17 primary-vault sessions were dirty by the *same three* tracked files, none of them the target's. Sharing is the discriminator, so it is measured rather than assumed; refusing on dirt alone would have blocked most of the fleet on somebody else's work.

**Carry the report's `classification:` line forward — Step 4 branches on it.** The three values and what they mean are the script's docstring; the short form is `mid-work` (nothing is waiting on a human), `gate-held` (a real `👤 You:` gate is open), `undetermined` (no transcript — fail closed).

## Step 2 — Kill and resume, via the wrapper

```bash
SUBJECT_RECORD="${SUPERVISOR_WORKER_MANAGER_DIR:-$HOME/.claude/state/worker-manager}/<session-id>.json"
PROMPT=""
if [ -f "$SUBJECT_RECORD" ]; then
  PROMPT=$(python3 - "$SUBJECT_RECORD" <<'PY'
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
branch = (record.get("branch") or "").strip()
subject = (record.get("subject") or "").strip()
if branch in ("goal", "topic") and subject:
    print('/supervisor:%s-loop "%s"' % (branch, subject))
elif branch == "fleet":
    print("/supervisor:fleet-loop")
PY
)
fi
claude-wrapper --restart-session <session-id> --restart-mode carried ${PROMPT:+--restart-prompt "$PROMPT"}
```

**The wrapper owns the kill, the resume, the ledger row and the caps.** A worker's opening turn is built by the wrapper from its own task (`/vault-cli:work-on-task "<title>"`); a manager's is the loop command above, because only the caller can name its subject — the wrapper refuses a manager restart that carries neither.

**A refusal carries a stable token as its first word** — `unknown-session-id`, `ambiguous-pid`, `busy-target`, `held-session`, `role-undetermined`, `override-not-permitted`, `launcher-unresolved`, `kill-not-confirmed`. Surface it verbatim and stop. `busy-target` is what "the session is mid-turn" reduces to here — do not re-derive it, and do not retry around it.

⚠️ **A refused path is terminal — never fall back to another resume route.** A fallback resume is not a retry — it is a second resume the gate never authorised.

## Step 3 — Take the new pane id from the wrapper's reply

The wrapper prints one JSON line — `{"session_id": "<id>", "pane_id": "<n>", "mode_source": "carried|override", "launcher": "<script>", "launcher_source": "<rule>", ...}`. **Parse `pane_id` and `session_id` from it and use them for everything below.**

⚠️ **The pre-kill pane id is not the resumed one, and the old id is never handed to anyone.** The report may name it once as the before-value; nothing downstream may. WezTerm renumbers panes on a restart, so a recorded coordinate goes stale within the hour.

## Step 4 — The message, gated on cause of death

Branch on Step 1's `classification:`. **The transcript tail classifies; the pane vetoes. Where they disagree the veto wins.**

| `classification:` | Then |
|---|---|
| `gate-held` | **Type nothing.** The resumed pane comes up holding its own unanswered gate; idling there is the correct state. Driving it answers a question on the operator's behalf. |
| `gate-unanswerable` | **Type nothing.** Pane-less only: a gate no channel can answer. Treat as `gate-held` here; it exists so `/supervisor:close` can free the slot. |
| `undetermined` | **Type nothing.** An unreadable transcript proves nothing about what the pane is holding. |
| `mid-work` | **Check the pane, then type.** Read it first — the veto is not optional. |

⚠️ **The gate rule outranks the note rule, and the conflict is real for a manager.** A manager's loop is armed by the resume prompt (`manager_loop_prompt`, § below), so the pane note is informational — but a manager that came up holding a gate still gets no note typed, because a note typed into a live gate is read as the answer to it. That is the correct trade: withhold the note, and say so in the report rather than resolving it by typing.

**Read the pane before typing:**

```bash
curl -fsS http://localhost:18090/api/1.0/panes/<NEW-PANE-ID>/text
```

The pane's visible screen is the JSON `text` field of that response.

**Veto — type nothing, and report `vetoed` with the pane's `claude-wrapper jump-link` line — when either holds:**

- the pane carries `Enter to select` at the start of a line (a selection modal), or
- the composer is not empty.

A pane that came up holding a modal is precisely the state the 2026-09-20 run misread as a live gate. Typing into it turns any keystroke into a menu selection, and handing the operator the pane is the honest alternative to answering for them.

**If the veto clears, deliver the note.** The script's last line names which note applies — it branches on the role it resolved. Keep it what it is: *you were restarted, here is what changed underneath you*. It is **not** an answer to anything, and it must not read as one.

For a **worker**:

```bash
curl -fsS -X POST http://localhost:18090/api/1.0/panes/<NEW-PANE-ID>/text -H 'content-type: application/json' -d '{"text":"You were restarted by /supervisor:restart. Nothing about your task changed — re-read anything you concluded from the old plugin version. This is not an answer to any gate; if you are holding one, it is still yours."}'
```

For a **manager**, the loop is **already armed by the resume prompt** — Step 2's loop command (`/supervisor:goal-loop "<subject>"`, `/supervisor:topic-loop "<subject>"`, or `/supervisor:fleet-loop`) rides as the resumed session's first turn, so a manager that comes back is sweeping again with no keystroke. The note is therefore **informational only** — never tell it to re-arm a second time, which would run the loop command twice:

```bash
curl -fsS -X POST http://localhost:18090/api/1.0/panes/<NEW-PANE-ID>/text -H 'content-type: application/json' -d '{"text":"You were restarted by /supervisor:restart. Your loop was armed by the resume prompt. Nothing about your subject changed — re-read anything you concluded from the old plugin version. This is not an answer to any gate; if you are holding one, it is still yours."}'
```

**How to submit it.** The pane text POST types the text without submitting it: after the text POST, send Enter as a second POST carrying a bare carriage return (`{"text":"\r"}`). `docs/fleet-surface.md` § Spawn a worker's shared recipe is outside this conversion and still names the old CLI command; the route form here is authoritative for this command.

⚠️ **Typing is legitimate only into the pane this command just spawned, while it is idle** — the idle-only rule stated above applies to every call site. Answering another session's operator gate by a pane text POST stays forbidden.

## Step 5 — Report

One block. Name the **new** pane id, the session id, the killed pid, the role, the branch taken (`noted` / `vetoed` / `gate-held` / `undetermined`), and the `MCP source:` line with its warning when it printed one. A manager whose note was withheld by a gate is reported as `gate-held` **with the loop still down** — never as re-armed.

Hand over the jump link, generated — never hand-built, never a tab id:

```bash
claude-wrapper jump-link <NEW-PANE-ID>
```

## Rules

- **One target per run, named by the operator.** This command never hunts for which session needs restarting.
- **Workers and managers alike.** A manager holds fleet-wide state no task file carries, so a manager restart owes one extra thing a worker's does not: the informational note. The loop itself is armed by the resume prompt, not by the note.
- **Never reimplement the kill, the resume, or the liveness probe.** One mechanism, called.
- **Never type into a pane the veto flagged.** The asymmetry is the whole design: an undriven mid-work resume wastes a session, a driven gate-death resume answers a question nobody gave.
