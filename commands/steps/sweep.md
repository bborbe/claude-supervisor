---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Sweep

When: every tick

⚠️ **Read a task or goal page's state in-process — never an inline `awk`/`grep`/`sed` pipeline over the page.** A page's frontmatter fields, section headings, checkbox counts and a named section body are on `vault-cli task show <name>` / `vault-cli task get <name> <key>` / `vault-cli goal show <name>`; a raw page read is the `Read` tool. The ad-hoc shell pipeline is the round's largest inline cost (`inline/awk`+`inline/grep`+`inline/sed` = 37.5% of Bash, measured over 8 rounds of a topic-drive manager, `2026-12-08`). The drive commands keep `Bash(awk:*)` for the resolve step's own frontmatter read; a page's state is still read with `vault-cli task show` / `Read`. File mtimes are the one exception — one batched `stat`/`vault-cli task list --json` call, never a per-file loop.

## Steps 0–3 — Read half, delegated to `supervisor:fleet-sweep-reader`

**Step 0 — roster.** Call `ListAgents` — the only place this command calls it. (Do not reimplement `/fleet-status`'s roster join here.)
**Steps 0b–3 — delegate.** Dispatch:

`Task(subagent_type: "supervisor:fleet-sweep-reader", prompt: <this round's ListAgents roster verbatim + SID + vault path and tasks dir + round timestamp>)`

The plugin prefix is required — a bare `fleet-sweep-reader` resolves to a personal `~/.claude/agents/` copy. The agent (Sonnet) reads the four channels and the ledger, loads the previous snapshot, stats each `busy`/`shell` task file, runs the orphan reverse index (`claude-wrapper orphan-candidates --tasks-dir . --max-age-days 7`, park filter + 7-day upper bound, exit code checked), finds collision and unmanaged-topic candidates, classifies every session, persists the next snapshot through `claude-wrapper fleet-snapshot`, and returns a **≤ 1 KB `key=value` hand-back** — the bucket counts plus the `payload=` path it wrote the full digest render to (a fixed 49-line body plus one `CLOSERS` row per live session). It owns those rules — read them in `agents/fleet-sweep-reader.md`; this command does not restate them. ⚠️ **Keep the `payload=` path.** The render no longer rides the hand-back: Step 5 forwards this path to the drive leg, and Steps 3, 11 and 14 read the file for their rows. A round that drops the path has no rows to render and no drive input.
⚠️ **Record the digest on the round's receipt.** `manager-receipt --record --subject "Fleet Manager" --branch fleet --step digest --path "<the payload= path>"` — the digest is this step's artifact, and a round that never dispatched the reader leaves no payload, so this record is what lets the tail check tell a round that swept from one that never ran. It is a token **distinct from `sweep`**, so a missing digest and a missing sweep payload never collapse into one.

**When the delegation returns no usable hand-back** — it errored, came back empty, or resolved to something that returned no hand-back — run the reads yourself for this round (`/fleet-status`, then `/supervisor:open-items list`, `claude-wrapper orphan-candidates` as above), compacting `claude-wrapper fleet-sessions` through `grep -oE '\b[0-9a-f]{8}\b'`. Trigger on the missing hand-back, never on a matched error string.

⚠️ **The fallback round receives no hand-back — you are the reader, so you produce both artifacts yourself.** Compute the counts and render the rows exactly as `agents/fleet-sweep-reader.md` § `<output_format>` specifies, write that render to `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round timestamp>.digest` under that file's own sanitization and atomic-write rules, and carry that path as `payload=`. Steps 3, 11 and 14 then test the counts you derived, and Steps 3, 5, 11 and 14 open the file you wrote — the same shape as a delegated round. ⚠️ **The receipt record above applies to this path too** — run `manager-receipt --record --subject "Fleet Manager" --branch fleet --step digest --path "<that path>"` here as well. The instruction is framed around the delegated reader, but a fallback round writes its own digest and would otherwise leave it unrecorded, so the tail reports a false `skipped: digest` on a round that produced one. ⚠️ **Never invent a `payload=` value that is not a path** — a sentinel like `inline` reads as a filename to those four consumers, and each of them would report a missing file rather than a fallback.
