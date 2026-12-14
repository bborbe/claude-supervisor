---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Pre-dispatch gate

When: by-hand rounds only

A by-hand round asks first whether it is worth a dispatch at all; a wakeup round does not — it is the loop's own cadence, and stopping here would skip the tail's re-arm.

```bash
python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py --vault "<vault-root>" --subject "<subject>" --print
```

- **exit 0 — nothing changed.** The gate has already printed the stored table under its `NO-CHANGE` marker. Reproduce that output as this round's whole result and **STOP** — dispatch no agent, run no step below. The stored table carries **no jump coordinates**, so say in one line that pane ids must be re-resolved by a fresh run; never present a replayed link as live.
- **exit 10 — something changed, the gate could not tell, OR the stored classification places a row in an actionable bucket.** Run the round, persist the fresh snapshot at the sweep. ⚠️ **That third reason is why a round runs on an untouched tree** — ready-to-start is a steady state; print the gate's own reason line (`N actionable row(s) waiting: …`), never "the tree moved".
- **exit 2 — usage error.** A malformed invocation (missing `--vault`, bad flag), not a verdict. Fix the call; do not read it as "changed".

⚠️ **The rule has one home:** `scripts/manager-predispatch.py` — digest inputs, why liveness is in them and mtime is not, and the fail-open cases. Read it there; **not** restated here. ⚠️ **Fail-open is the contract** — every unreadable or unresolvable input exits 10; never route around a non-zero exit, and never hand-roll a second classifier: this gate is the only pre-dispatch decision.
