---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Unowned

When: before declaring any member task unowned

9. **Before declaring a task unowned, check the registry, not only the roster** — headless workers appear in `ListAgents`, but its mode column cannot tell them apart and rows vanish at turn end; read `~/.claude/sessions/<pid>.json`.

   ⚠️ **Only when the `supervisor` tools are bound in THIS session.**

   - Tools bound → call `mcp__supervisor__list_agents` with `{"compact": true}` before concluding a member task has no owner — the compact read omits each row's `last_message` and keeps `label`, `session_id` and `session_status`, the fields the ownership join reads. Interactive workers appear in the roster prefixed `⚙`; headless workers appear too (the roster's mode column reports `interactive` for both, so it cannot tell them apart — read `~/.claude/sessions/<pid>.json` for liveness).
   - Tools **not** bound → say so in the verdict, explicitly: *"roster-only — the supervisor check could not be run in this session."* Never let it read as though the check ran.

   Advisory, never a gate on dispatch. Install and traps: the supervisor install guide.
