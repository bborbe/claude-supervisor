---
description: "Run one allowlisted slash command in other sessions — `/reload-plugins`, `/compact`, `/mcp reconnect <server>`, `/effort <level>`, `/model <name>` — in one named session, several, or `--all`. Headless and tab sessions alike; `/effort` and `/model` need named sessions."
argument-hint: "<command> [<session-id>… | --all]"
allowed-tools: mcp__supervisor__fleet_slash_command, mcp__supervisor__list_agents
---
Deliver one slash command to other sessions: $ARGUMENTS

This is the operator surface over the daemon's `fleet_slash_command` tool, which runs the
command in the named sessions or in every live one. Its allowlist is fixed in the daemon
(`pkg/run_slash_command.go`). This command adds no entry of its own and never rewrites what
it was given.

## 1. Split the arguments

The command is the first token starting with `/`, together with the argument that belongs to
it:

| Command | Takes |
|---|---|
| `/reload-plugins` | nothing |
| `/compact` | nothing |
| `/mcp reconnect <server>` | one server name |
| `/effort <level>` | one of `low`, `medium`, `high`, `xhigh`, `max`, `auto` |
| `/model <name>` | one model id or alias, no spaces |

Everything after it is the target: one or more session ids, or the literal `--all`.

Pass the command to the tool exactly as typed. Never correct a level, expand an alias or pick
a model: the daemon refuses what it does not admit, and its refusal names the allowlist.

No command in the arguments: print the table above and stop.

## 2. Resolve the target

- **Session ids**: use them as given — full ids only. A value that is not a full session id
  (a prefix, a title, a label) is not resolved here: print the live sessions from
  `mcp__supervisor__list_agents` (`session_id` and label) and stop. Never guess.
- **`--all`**: every live session.
- **No target**: stop and say a target is required. This command never defaults to the
  whole fleet.

⚠️ **`/effort` and `/model` need named sessions.** A headless worker applies them to itself
only. A tab session also saves the value as the default for every new session, so one fleet
run would rewrite the operator's default once per idle tab. With `--all` or no target, refuse
before calling any tool:

```
❌ /effort and /model need named sessions: a tab saves the value as the default for new sessions.
```

## 3. Call the tool

- **Named sessions, one or several**: `mcp__supervisor__fleet_slash_command` with `command`
  and `sessions` listing them.
- **`--all`**: `mcp__supervisor__fleet_slash_command` with `command` and no `sessions`.

Always the fleet tool, even for one session, and one call, never a loop: it checks each
session first, queues the command for a busy headless session and skips a busy tab. The
single-session `run_slash_command` has no busy check — it writes into a running turn — so
this command never calls it.

## 4. Print the outcome

One line per session, then stop:

```
<session id, first 8>  <outcome>  <detail>
```

| Outcome | Meaning |
|---|---|
| `delivered` | the command reached the session |
| `queued` | the session is a busy headless worker; the command runs at its next turn boundary (print the `item_id`) |
| `busy` | a tab session mid-turn; skipped, never typed into |
| `refused` | the pane's composer holds a draft or a modal; nothing was typed |
| `no-pane` | no pane and no child this daemon holds |
| `failed` | delivery returned an error; print it |

`delivered` means the command arrived, not that it took effect. For `/model`, which model
then served a turn is read back by the daemon's `set_model` tool on its `/mcp` face, not here.

A tool refusal (`not allowlisted`, `needs named sessions`) is printed verbatim. Do not retry
it with a different spelling.

## Who runs it

The operator, from any tab session, and the fleet and topic managers. A worker never runs it
on another session: changing a peer's model, effort or context is dispatch.
