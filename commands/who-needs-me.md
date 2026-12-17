---
description: Which Claude Code sessions need me right now — permission prompts, open questions, and sessions stuck in one tool call too long — each with a WezTerm pane jump. Read-only on the fleet; writes its own cause tally under ~/.claude/state/who-needs-me/.
allowed-tools:
  - Bash(curl:*)
  - Bash(jq:*)
  - Bash(python3:*)
  - Bash(wezterm cli activate-pane:*)
argument-hint: "[--stuck-min N]"
---

Read the attention endpoint and print the rendered feed:

```bash
base="${ATTENTION_STORE_URL:-http://localhost:18080}"; base="${base%/}"; curl -fsS --max-time 15 "$base/api/1.0/who-needs-me" | jq -r '
  def srow: "  [\(.pane // " ?")] \(.age_seconds)s  \(.session_id)  \(.detail // "")";
  "Needs you (\((.items // []) | length))",
  ((.items // [])[] | "  [\(.pane // " ?")] \(.detail // "")"),
  "Rendered panels (\((.rendered_panels // []) | length))",
  ((.rendered_panels // [])[] | srow),
  "Probably stuck (\((.stuck // []) | length))",
  ((.stuck // [])[] | srow),
  "Reapable (\((.reapable // []) | length))",
  ((.reapable // [])[] | srow),
  "Board card missing (\((.board_missing // []) | length))",
  ((.board_missing // [])[] | srow),
  "Idle, turn ended: \((.idle_turn_ended // []) | length)",
  "Last closers (\((.last_closers // []) | length))",
  ((.last_closers // [])[] | "  [\(.pane // " hst")] \(.closer // "")")
'
```

Print the output verbatim. Do not add analysis, do not run `ListAgents`, do not message peers.

⚠️ The endpoint serves the default feed (`--stuck-min` is the server's 20-minute default); the `--jump N` arm below stays in the script.

- `Needs you` — sessions blocked on a permission prompt or an `AskUserQuestion`. Oldest first. Each row leads with its cause class (`awaiting-operator`, `waiting-on-task`, `waiting-on-clock`, `cap-blocked`, `unknown`) and any board flag, so the reason a pane is parked is on the row rather than inferred.

Only cards whose `target` is `operator` appear here. A card the controller addressed to `goal:<title>`, `topic:<title>` or `fleet` belongs to that manager's feed and climbs to the operator at its `escalate_at`; an empty target reads as `operator`.
- `Board card missing` — parked panes the attention board carries no card for, flagged `board-card-missing` or `board-card-expired`. Its own section, never counted under `Needs you`: these rows have not had their liveness decided by the store, so counting them would put a re-judged row into the number a manager triages by.
- `Probably stuck` — sessions inside a single tool call longer than the threshold (default 20 min). Usually a PR watch or a build that overran.
- `Idle` — turn ended, waiting for a prompt. Counted on the last line, never listed individually.

A row ends with the `wezterm cli activate-pane --pane-id N` line **when that pane is provably the session's own**. When it is not, the row is one of two shapes, and the pane column tells them apart:

- **`[ hst]`** — a headless worker, which owns no pane by construction. The row reads `headless — no pane to jump to; answer with the command below` and then carries an `answer:` line naming the `claude-wrapper attention-answer answer <item_id> --decision allow|deny` command that clears the gate. There is no pane to jump to, so that line is the handover.
- **`[   ?]`** — a row with no pane *and* nothing to answer (a replayed log row, or one kept because the pane list was unreadable). It reads `unroutable — no pane recorded for this item` and carries no handover: it may be an exited session, and the feed does not claim otherwise.

A row carrying a pane that does not resolve to its session reads `unroutable — pane N does not resolve to this session`; pane ids are recycled, so that id may now belong to another session entirely. If the user says "jump N" / "go to N", run `python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/who-needs-me.py --jump N`.

Data source: `~/.claude/state/attention/`, written by `~/.claude/hooks/attention-log.py` on `PermissionRequest`, `PreToolUse`, `PostToolUse`, `Notification`, `Stop`, `UserPromptSubmit`, `SessionEnd`. Sessions whose pane is gone are dropped. Sessions started before the hook was wired have no state until their next tool call.

A recurring-cause tally is kept at `~/.claude/state/who-needs-me/causes.json` — one run is one invocation, deduped per calendar day — and a cause class seen on 3 or more days with no owning task is flagged at the foot of the output. `--resolve-owners` fills that file's `owners` map from `vault-cli task search`; it is slow (the search loads a model) and is never on the default path.
