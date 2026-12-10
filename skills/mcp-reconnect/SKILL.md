---
name: mcp-reconnect
description: Restore a dead MCP binding in one or more sessions by delivering `/mcp reconnect <server>` through the daemon, instead of handing the operator a `/mcp` → Reconnect menu. Use when an MCP tool has vanished, when a session's connection is stale after a server restart, or when deciding whether the fix is a reconnect or a restart.
argument-hint: "<server> [<session-id>… | --all]"
allowed-tools: mcp__supervisor__fleet_slash_command, mcp__supervisor__list_agents
---

The single home of the reconnect decision. `commands/slash.md` owns the generic command surface; this skill owns which action a dead binding takes.

## Which case is this

Three causes look identical from the agent's side, and only two are fixed by a reconnect.

| What you observe | Cause | Action |
|---|---|---|
| `mcp__<server>__*` tools are absent from the session's tool list, with no error | the client dropped the binding | **reconnect** — this skill |
| the tool exists but each call errors while `curl <url>/health` from a shell returns ok | the session's MCP session is stale against a restarted server | **reconnect** — this skill |
| the MCP config changed since the session started — `env`, launcher, args | the config is read once, at session start | **restart** — `/supervisor:restart <session>`; `/mcp` Reconnect never re-reads that file (`docs/restart-worker.md:104`) |

A session reconnected after a config change reports a healthy binding while running the old definition. That is the failure this table exists to prevent.

## Who may deliver

`docs/session-tiers.md:375`: `/supervisor:slash` is fleet manager, topic manager, and any tab session the operator types it in. A **worker may not** run it. A worker holding a dead binding reports to its manager and stops — it does not deliver, and it does not hand the operator a menu as a substitute.

## Deliver

`mcp__supervisor__fleet_slash_command` with `command: "/mcp reconnect <server>"` and `sessions: [<full session ids>]`, or no `sessions` for every live session. One call, never a loop. Full ids only — a prefix or a title is not resolved.

## Outcome, and what it obliges

| Outcome | Meaning | What you do |
|---|---|---|
| `delivered` | the command reached the pane | verify the binding; do not stop here |
| `queued` | busy headless worker; runs at its next turn boundary | nothing |
| `busy` | tab mid-turn; skipped by design, never typed into | retry when idle, or name the session for the operator |
| `no-pane` | no pane and no child — a shell session, or headless with no live child | nothing — name it |
| `refused` | the composer held a draft or a modal; nothing was typed | retry once it clears |
| `failed` | the keystrokes did not run | never report as delivered; retry once, then name it |

## Verify

A reconnect is done when the tools answer, not when the command landed. In the target session, confirm `mcp__<server>__*` is back in the tool list and one read-only call through it succeeds — the server's cheapest read (`get_status`, `get_voices`, or its equivalent). `delivered` alone is not evidence.

## Name what you could not reach

`busy`, `refused`, `no-pane` and `failed` sessions did not get the reconnect. List each one with its outcome, so the operator's menu is the exception rather than the mechanism.
