---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Start — the goal managers the topic's open boxes need (R10)

When: every tick, after row 5d

The operator's rule (2026-12-28, `docs/design.md` R10): a topic manager opens the approved goals
its own open boxes need. A goal is needed when it is one of the topic's declared goals and its
`## Goals` entry names a closing item (`closes G<n>` / `closes SC<n>`) that is still open — an
open `- [ ]` / `- [/]` box of the topic's `# Success Criteria` or `# Completion Gate`.

⚠️ **The decision has ONE home — `claude-wrapper topic-start decide`.** It reads the topic page
and the goal pages from vault-api (membership, the open items, each goal's phase, status and
defer date) and returns `start[]` and `refused[]` with a named reason per refusal. Never
re-derive its verdict, and never open a goal it did not return in `start[]`.

⚠️ **A refusal is a table line, never a start.** The named reasons are `goal-of-another-topic`,
`closes-no-open-item`, `not-approved`, `parked`, `live-manager`, `goal-terminal`,
`duplicate-candidate`, `topic-cap`, `manager-cap`, `page-unreadable` and `cap-not-given`. Print
each as `<goal> — <reason>` in the round's table.

⚠️ **Every shell snippet below is self-contained — run it as ONE Bash call, and define its
variables inside that same call.** Each Bash call is a fresh shell, so a variable set in one
call is gone in the next; a snippet that references a variable it does not define exits 2 and
starts nothing. ⚠️ **Goal names are vault prose** — read each through a QUOTED heredoc into a
variable in the same call, never inline in a command line or a JSON string. A name may carry
`'`, `"`, `$`, a backtick or `;`; a single-quoted argument or an unquoted heredoc ends the
literal at the first quote and hands the rest to the shell, and a hand-written JSON string
breaks on a quote.

## 1. Read the topic and its declared goals

Read the topic page (the sweep's read this tick — `Read` the topic page, never a stale copy) for
its `## Goals` entries and its open closing items. The candidates are the topic's declared
goals, in the order the `## Goals` list gives them.

## 2. Read each goal's manager state

For each declared goal, one Bash call that defines `GOAL` and asks the ownership gate whether a
live goal manager already owns it:

```bash
GOAL="$(cat <<'GOAL'
<the goal name, verbatim>
GOAL
)"
claude-wrapper takeover-leg --vault "<vault root>" --tier topic --action nudge --goal "$GOAL"
```

The gate prints ONE tab-separated line: `<decision>\t<keeper>\t<reason>`. Act on fields 1 and
3, never on a goal page's `claude_session_id` alone:

- **`hold`** with field 3 `owned by the goal manager` → a live goal manager owns it:
  `live_manager: true`.
- **`act`** → this tier is the keeper, so no live goal manager owns it: `live_manager: false`.
- **`report`** → the fleet tier owns it (a goal this topic does not declare): pass it as a
  candidate with `live_manager: false`; the decision refuses it `goal-of-another-topic`.
- **`hold`** with field 3 `cannot-tell (…)`, `missing --vault`, `vault not found: …` or
  `no subject (…)`, or the script absent or erroring → **unresolved**: start nothing for that
  goal this tick and report it `Unverified: <the line>`; never read an unresolved owner as
  "no manager", and never count it as a live manager.

Count `topic_live`: **only** the declared goals whose read answered `hold` with field 3
`owned by the goal manager` — a `cannot-tell` hold is unresolved, not a live manager.

## 3. Count the fleet

Read the live manager census (`mcp__supervisor__manager_census`, no arguments) and count its
`managers` rows — every live goal and topic manager, the fleet manager excluded. `fleet_live`
is that count; the fleet's manager ceiling is resolved by the decision command from the
supervisor config (`spawn.maxManagersSoft`).

## 4. Decide — one self-contained Bash call

Fill `TOPIC_LIVE` (step 2) and `FLEET_LIVE` (step 3) with the counts, and list one candidate per
line in the heredoc as `<true|false>\t<goal name>` (tab-separated; `true` for a live manager).
The script's `json.dumps` escapes every name — never paste a goal name into JSON by hand:

```bash
TOPIC="$(cat <<'TOPIC'
<the topic name, verbatim>
TOPIC
)"
VAULT="$(cat <<'VAULT'
<the vault name>
VAULT
)"
TOPIC_LIVE=<the count from step 2>
FLEET_LIVE=<the count from step 3>
PAYLOAD="$(cat <<'ROWS' | python3 -c '
import json, sys
topic_live, fleet_live = int(sys.argv[1]), int(sys.argv[2])
rows = []
for line in sys.stdin:
    line = line.rstrip("\n")
    if not line:
        continue
    flag, name = line.split("\t", 1)
    rows.append({"name": name, "live_manager": flag == "true"})
print(json.dumps({"cap": {"topic_live": topic_live, "topic_soft": 3,
                          "fleet_live": fleet_live},
                  "candidates": rows}))
' "$TOPIC_LIVE" "$FLEET_LIVE"
false	<goal name 1>
true	<goal name 2>
ROWS
)"
printf '%s' "$PAYLOAD" | claude-wrapper topic-start decide --vault "$VAULT" --topic "$TOPIC"
```

`topic_soft` is the per-topic bound (3, `topicstart.DefaultPerTopic`; a higher value is clamped
to 3). Exit 2 means no decision: print the stderr line and start nothing this tick.

## 5. Act on the answer

- **`start[]`** — open each goal's manager through `/supervisor:open --goal "<goal>"` (never a
  bare `spawn_agent`, never a hand-rolled tab). Report one table line per started goal carrying
  the goal name, its `item` (the open closing item it was opened for) and the open verdict.
- **`refused[]`** — print `<name> — <reason>` in the round's table. Nothing is opened for a
  refused goal.

⚠️ **The bounds hold:** at most 3 goal managers per topic and never past the fleet's manager
ceiling. A `topic-cap` or `manager-cap` refusal is reported, never worked around — the next
tick re-decides.
