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
`closes-no-open-item`, `not-approved`, `parked`, `live-manager`, `goal-terminal`, `topic-cap`,
`manager-cap` and `page-unreadable`. Print each as `<goal> — <reason>` in the round's table.

## 1. Read the topic and its declared goals

Read the topic page (the sweep's read this tick — `Read` the topic page, never a stale copy) for
its `## Goals` entries and its open closing items. The candidates are the topic's declared
goals, in the order the `## Goals` list gives them.

## 2. Read each goal's manager state

For each declared goal, ask the ownership gate whether a live goal manager already owns it:

```bash
claude-wrapper takeover-leg --vault "<vault root>" --tier topic --action nudge --goal "<goal>"
```

Line 1 is `act`, `hold`, `report` or `waiting`; act on line 1, never on a goal page's
`claude_session_id` alone:

- **`hold`** with field 3 `owned by the goal manager` → a live goal manager owns it:
  `live_manager: true`.
- **`act`** → this tier is the keeper, so no live goal manager owns it: `live_manager: false`.
- **`report`** → the fleet tier owns it (a goal this topic does not declare): pass it as a
  candidate with `live_manager: false` and let the decision refuse it `goal-of-another-topic`.
- **`waiting`**, **`page-defect`**, or the script absent/erroring → **hold**: start nothing for
  that goal this tick and report it `Unverified: <the line>`; never read an unresolved owner as
  "no manager".

Count `topic_live`: the number of this topic's declared goals whose read above answered `hold`.

## 3. Count the fleet

Read the live manager census (`mcp__supervisor__manager_census`, no arguments) and count its
`managers` rows — every live goal and topic manager, the fleet manager excluded. `fleet_live`
is that count; the fleet's manager ceiling is resolved by the decision command from the
supervisor config (`spawn.maxManagersSoft`).

## 4. Decide

```bash
claude-wrapper topic-start decide --vault "<vault>" --topic "<topic>" <<'PAYLOAD'
{"cap": {"topic_live": <n>, "topic_soft": 3, "fleet_live": <n>},
 "candidates": [{"name": "<goal>", "live_manager": <true|false>}]}
PAYLOAD
```

⚠️ **The heredoc delimiter is QUOTED** — goal names are vault prose. `topic_soft` is the
per-topic bound (3, `topicstart.DefaultPerTopic`). Exit 2 means no decision: print the stderr
line and start nothing this tick.

## 5. Act on the answer

- **`start[]`** — open each goal's manager through `/supervisor:open --goal "<goal>"` (never a
  bare `spawn_agent`, never a hand-rolled tab). Report one table line per started goal carrying
  the goal name, its `item` (the open closing item it was opened for) and the open verdict.
- **`refused[]`** — print `<name> — <reason>` in the round's table. Nothing is opened for a
  refused goal.

⚠️ **The bounds hold:** at most 3 goal managers per topic and never past the fleet's manager
ceiling. A `topic-cap` or `manager-cap` refusal is reported, never worked around — the next
tick re-decides.
