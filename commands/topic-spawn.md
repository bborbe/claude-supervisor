---
description: The topic manager ceiling check (`--topic-open`) — may a manager be opened for this TOPIC page? Refuses `topic-unflagged` (the topic page carries no operator-set flag) or `manager-cap` (the fleet manager ceiling). Invoked by the wrapper's open endpoint before a topic create; holds no spawn tool, starts no session.
argument-hint: "(no argument — the wrapper passes --vault/--topic)"
allowed-tools:
  - Read
  - Bash(python3:*)
  - Bash(find:*)
  - Bash(awk:*)
  - Bash(grep:*)
---

The topic tier's spawn-adjacent surface is now **one gate**: the ceiling the wrapper's open
endpoint runs before a topic create. `topic-spawn` starts nothing: a goal manager is started by
the topic round's own step (`commands/steps/topic-start-goals.md`, `claude-wrapper topic-start
decide` — R10, an approved goal that closes a named open item of the topic), or opened by the
wrapper's flagged tick on an operator flag. `topic-spawn` answers the topic tier's own
question, "may a manager be opened for this TOPIC page?".

⚠️ **This command holds no `spawn_agent` tool, deliberately.** A topic manager is created by
the wrapper's open endpoint; a second, hand-rolled spawn route in the topic tier would be a
session created outside every gate — the failure the wrapper's open endpoint exists to prevent.

⚠️ **A topic-tier surface — never run it from a worker session.** A worker carries a task; it
never starts a session (`docs/session-tiers.md` § The worker boundary).

## Opening a topic's manager — `--topic-open`

The ceiling runs **in-process** since 2026-12-10 (`pkg/open_tab.go` `runTopicCeiling`);
`scripts/topic-spawn.py` is deleted, so there is no invocation to run by hand.

It answers one question on a topic **create** only (`runTopicCeiling` returns early on a
resume): does the topic page exist under `<vault>/23 Topics/` and declare `page_type: topic`?
A refusal names the missing page or the missing declaration and nothing is spawned.

The manager ceiling is **not** re-checked here. `enforceCaps` runs immediately after and
applies `spawn.maxManagersSoft` from the spawn ledger; the deleted script read the same
ceiling from `fleet-board --manager-count`, so the two count sources can disagree — recorded
on `TestTopicCeilingCountsCanDisagree`.
