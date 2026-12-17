---
description: Which Claude Code sessions need me right now — permission prompts, open questions, and sessions stuck in one tool call too long — each with a WezTerm pane jump. Read-only on the fleet; reads the attention endpoint.
allowed-tools:
  - Bash(curl:*)
  - Bash(jq:*)
  - Bash(python3:*)
  - Bash(curl:*)
argument-hint: "[--jump N]"
---

Read the attention endpoint and print the rendered feed:

```bash
if [ -n "$ARGUMENTS" ]; then python3 "${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/who-needs-me.py" $ARGUMENTS; exit $?; fi
base="${ATTENTION_STORE_URL:-http://localhost:18080}"; base="${base%/}"; me="${CLAUDE_CODE_SESSION_ID:-}"; if feed=$(curl -fsS --max-time 15 "$base/api/1.0/who-needs-me") && [ -n "$feed" ]; then printf '%s' "$feed" | jq -r --arg me "$me" '
  . as $f |
  def norm: ((. // "") | gsub("&nbsp;|&#160;|&#xa0;"; " ") | gsub("\\s+"; " ") | gsub("^ +| +$"; ""));
  def base_gate: (((.kind // "") == "permission" or (.kind // "") == "question") and ((.state // "open") == "open") and (($me == "") or ((.session_id // "") != $me)) and (((.target // "") == "") or (.target == "operator")) and ((((.text // "") | norm) | startswith("later (on ")) | not));
  def others: map(select((.session_id // "") != $me));
  def in_sec($name): (.item_id as $i | .dedup_key as $d | any($f[$name][]?; (.item_id == $i) or (.item_id == $d)));
  def pane_refs: ((.text // "") | [match("pane\\s*#?\\s*([0-9]+)"; "gi").captures[0].string]);
  def pane_col: if (.pane // "") != "" then .pane elif .headless then " hst" else "   ?" end;
  def jump_line: if (.pane // "") != "" then "\n         curl -sS -X POST http://localhost:18090/api/1.0/panes/\(.pane)/activate" elif (.headless // false) then "\n         headless — no pane to jump to; answer with the command below\n         answer: claude-wrapper attention-answer answer \(.item_id) --decision allow|deny" elif (.recorded_pane // "") != "" then "\n         unroutable — pane \(.recorded_pane) does not resolve to this session" else "\n         unroutable — no pane recorded for this item" end;
  def srow: "  [\(if (.pane // "") != "" then .pane else " ?" end)] \(.age_seconds)s  \(.session_id)  \(.detail // "")";
  ([($f.items // [])[] | select(base_gate)] | map(select((in_sec("rendered_panels") or in_sec("reapable")) | not))) as $cand |
  ([$cand[] | (.pane // "") | select(. != "")] | unique) as $panes |
  ([$cand[] | . as $it | select(any(($it | pane_refs)[]; . as $p | ($p != ($it.pane // "")) and (($panes | index($p)) != null)) | not)] | sort_by(.age_seconds) | reverse) as $open |
  (if ($f.source // "") != "store" or (($f.sources.store // "") != "ok") then "⚠️ PARTIAL READ — store \($f.sources.store // "unknown"), source \($f.source // "unknown"); ⟳ rows are not live" else empty end),
  "Needs you (\($open | length))",
  ($open[] | "  [\(pane_col)] \(.age_seconds // 0)s  \(if (.session_name // "") != "" then .session_name else "-" end)  \(.kind): \(((.text // "") | gsub("\n"; " "))[0:60])\(if .replayed then "  ⟳replay" else "" end)\(jump_line)"),
  "Rendered panels (\(($f.rendered_panels // [] | others) | length))",
  (($f.rendered_panels // [] | others)[] | srow),
  "Probably stuck (\(($f.stuck // [] | others) | length))",
  (($f.stuck // [] | others)[] | srow),
  "Reapable (\(($f.reapable // [] | others) | length))",
  (($f.reapable // [] | others)[] | srow),
  "Board card missing (\(($f.board_missing // [] | others) | length))",
  (($f.board_missing // [] | others)[] | srow),
  "Idle, turn ended: \(($f.idle_turn_ended // [] | others) | length)",
  "Last closers (\(($f.last_closers // [] | others) | length))",
  (($f.last_closers // [] | others)[] | "  [\(if (.pane // "") != "" then .pane else " hst" end)] \(.age_seconds // 0)s  \(.session_id)  \(.class // "none"): \(.closer // "")\(if (.item_id // "") != "" then "  · item=\(.item_id)" else "" end)")
'
else echo "who-needs-me: UNREADABLE — the store did not answer or returned an empty body; every gate is unread, never clear"; fi
```

Print the output verbatim. Do not add analysis, do not run `ListAgents`, do not message peers.

⚠️ The endpoint serves the default feed with its fixed 20-minute stuck threshold (`--stuck-min` is not a query parameter); `--jump N` (a user-supplied `--jump N` argument or "jump N" / "go to N") stays in `scripts/who-needs-me.py` and is the only arm of the script this command still runs. The read is guarded: a bare `curl … | jq …` reports jq's status, so an unreachable store or a zero-length body would print nothing and exit 0. The `if feed=$(…) && [ -n "$feed" ]` prints `UNREADABLE` in that case, and a 200 answered from the event log prints a `⚠️ PARTIAL READ` line (its rows are not live).

- `Needs you` — open `permission` and `question` items whose `target` is `operator` (or empty), excluding this session's own cards, parked-wait closers (`later (on …)`), items listed in the endpoint's `rendered_panels` or `reapable` sections, and peer-gate restatements (an item naming another open gate's pane). Oldest first. Each row carries its pane column, age, session name, kind and gate text (clipped to 60 characters). The endpoint does not carry a cause class or a board flag on the row, so neither is rendered.

Only cards whose `target` is `operator` appear here. A card the controller addressed to `goal:<title>`, `topic:<title>` or `fleet` belongs to that manager's feed and climbs to the operator at its `escalate_at`; an empty target reads as `operator`.
- `Board card missing` — parked panes the attention board carries no card for. Its own section, never counted under `Needs you`: these rows have not had their liveness decided by the store, so counting them would put a re-judged row into the number a manager triages by.
- `Probably stuck` — sessions inside a single tool call longer than the threshold (20 min). Usually a PR watch or a build that overran.
- `Idle` — turn ended, waiting for a prompt. Counted on the last line, never listed individually.

A row's pane column carries the endpoint's resolved, owned pane id **when that pane is provably the session's own**, and the row then ends with its `curl -sS -X POST http://localhost:18090/api/1.0/panes/N/activate` line. When it is not, the row is one of two shapes:

- **`[ hst]`** — a headless worker, which owns no pane by construction. The row reads `headless — no pane to jump to; answer with the command below` and then carries an `answer:` line naming the `claude-wrapper attention-answer answer <item_id> --decision allow|deny` command that clears the gate. There is no pane to jump to, so that line is the handover.
- **`[   ?]`** — a row with no pane *and* nothing to answer (a replayed log row, or one kept because the pane list was unreadable). It reads `unroutable — no pane recorded for this item` and carries no handover: it may be an exited session, and the feed does not claim otherwise.

A row whose recorded pane does not resolve to its session reads `unroutable — pane N does not resolve to this session`; pane ids are recycled, so that id may now belong to another session entirely. If the user says "jump N" / "go to N", run `python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/who-needs-me.py --jump N`.

Data source: the attention endpoint at `${ATTENTION_STORE_URL:-http://localhost:18080}/api/1.0/who-needs-me`, which joins `~/.claude/state/attention/` (written by `~/.claude/hooks/attention-log.py` on `PermissionRequest`, `PreToolUse`, `PostToolUse`, `Notification`, `Stop`, `UserPromptSubmit`, `SessionEnd`), the session registry and the WezTerm pane list. Sessions whose pane is gone are dropped. Sessions started before the hook was wired have no state until their next tool call.

A recurring-cause tally at `~/.claude/state/who-needs-me/causes.json` is written only by `scripts/who-needs-me.py` itself (one run is one invocation, deduped per calendar day; `--resolve-owners` fills its `owners` map from `vault-cli task search`, slow because the search loads a model). This command's endpoint read does not write that file.
