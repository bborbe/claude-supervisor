---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Persist

When: this round's `.digest` marker is missing — run: `claude-wrapper fleet-snapshot --digest-path <this round's payload path>`

⚠️ **The snapshot itself is no longer written by this path.** `bborbe/claude-wrapper`'s sweep tick owns `~/.claude/state/fleet-snapshot.json` (verified 2026-11-20: 2496 ids vs 49 live, 0 missing). This script now stamps only the round's own `.digest` marker. A missing SNAPSHOT is the wrapper's to fix, not this round's — never hand-write it.

  - **Persist:** Step 6, via `claude-wrapper fleet-snapshot --digest-path …` only, and it writes the MARKER — never hand-write `~/.claude/state/fleet-snapshot.json`.
## Step 6 — Stamp the round's digest

The sweep reader stamps it (its hand-back carries `snapshot=written|skipped|UNKNOWN` — `UNKNOWN` means the stamp pass did not run, never that it failed; the word `written` is retained for compatibility and means the MARKER landed). On the fallback path, stamp it yourself — pipe the sessions JSON (schema: `agents/fleet-sweep-reader.md` step 9) into `claude-wrapper fleet-snapshot --digest-path <this round's payload path>`. ⚠️ **The flag is mandatory:** without it the script exits 1, because the snapshot is the wrapper's and the marker is the only thing left to write.
