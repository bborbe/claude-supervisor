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
`duplicate-candidate`, `topic-cap`, `manager-cap` and `page-unreadable`. Print each as
`<goal> — <reason>` in the round's table.

⚠️ **Goal names are vault prose — read each into a shell variable through a QUOTED heredoc, and
never interpolate one into a command line or a JSON string by hand.** A name may carry `'`, `"`,
`$`, a backtick or `;`; a single-quoted argument or an unquoted heredoc ends the literal at the
first quote and hands the rest to the shell, and a hand-written JSON string breaks on a quote.
The quoted-heredoc form below is load-bearing:

```bash
TOPIC="$(cat <<'TOPIC'
<the topic name, verbatim>
TOPIC
)"
VAULT="$(cat <<'VAULT'
<the vault name>
VAULT
)"
GOAL="$(cat <<'GOAL'
<the goal name, verbatim>
GOAL
)"
```

## 1. Read the topic and its declared goals

Read the topic page (the sweep's read this tick — `Read` the topic page, never a stale copy) for
its `## Goals` entries and its open closing items. The candidates are the topic's declared
goals, in the order the `## Goals` list gives them.

## 2. Read each goal's manager state

For each declared goal, ask the ownership gate whether a live goal manager already owns it
(`$GOAL` is the quoted-heredoc variable above, never an inline name):

```bash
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

## 4. Decide

Build the payload with `python3` from the raw lines — never by pasting a goal name into JSON.
Each row is `<true|false>\t<goal name>`, tab-separated, one per candidate, and the script's
`json.dumps` escapes every name:

```bash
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

`topic_soft` is the per-topic bound (3, `topicstart.DefaultPerTopic`). Exit 2 means no decision:
print the stderr line and start nothing this tick.

## 5. Act on the answer

- **`start[]`** — open each goal's manager through `/supervisor:open --goal "<goal>"` (never a
  bare `spawn_agent`, never a hand-rolled tab), quoting the goal name through its quoted-heredoc
  variable (`"/supervisor:open --goal \"$GOAL\""`). Report one table line per started goal
  carrying the goal name, its `item` (the open closing item it was opened for) and the open
  verdict.
- **`refused[]`** — print `<name> — <reason>` in the round's table. Nothing is opened for a
  refused goal.

⚠️ **The bounds hold:** at most 3 goal managers per topic and never past the fleet's manager
ceiling. A `topic-cap` or `manager-cap` refusal is reported, never worked around — the next
tick re-decides.
