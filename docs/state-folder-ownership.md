# State folder ownership

`~/.claude/state` is shared by several programs. The table records, per folder, which program owns it and which only read it. **The target state is one writer per folder; today only `state/command-approval` holds it.**

| Folder | Writer | Readers | Exceptions |
|---|---|---|---|
| `state/worker-manager` | **`claude-supervisor`** — from **four** paths, all load-bearing: `scripts/fleet-register.py` and the Go `NewFileFleetRegistrar` (`pkg/managerliveness/effects.go:142`) write the fleet record; `scripts/reset.py:338` writes the tier-specific record `/supervisor:reset` depends on; `scripts/fleet-reset.py:742` clears the directory on a deliberate wipe | `claude-supervisor` (`pkg/managerliveness/liveness.go`), `attention-controller` (`pkg/fleet-manager-registry.go`) | None removable. The four write **different things** on purpose — two are one fleet record in two languages, one is the reset command's own effect, one is a wipe. |
| `state/attention` | **`attention-controller`** (`pkg/attnlog/store.go`) — the store writes `<sid>.open.json` and `<sid>.events.jsonl` from the push | `claude-supervisor` (`pkg/roundreadings/readers.go:28`) | **Three.** (1) `.events.jsonl` stays with the `attention-log.py` hook: the store appends only `open` and close records, while the hook appends every event kind. (2) `.answer.json` stays with `scripts/attention-answer.py`, `scripts/worker-question-router.py` and `server/answer-marker.mjs`: `attention-log.py` reads it and nothing else records a real answerer. (3) `.posted.json` stays with `scripts/attention-ask.py`: the hook's `Stop` branch reads it to suppress a duplicate echo. |
| `state/command-approval` | **`attention-controller`** (`cmd/approve-run`) | — | None. The only folder at the target state. |

**What this means in practice.** `state/attention` reaches one writer only for `.open.json`; the three exceptions above are permanent until the hook's read path moves to the store, which is tracked separately. `state/worker-manager` does not reach one writer at all, and that is a documentation fact rather than open work: its four writers each have a job.

> **Status 2026-12-11.** Measured, not aspirational. This replaced an earlier version that described a migration which turned out not to be possible — the store's record was verified complete for every field the hook reads, and the four `worker-manager` writers were each read in turn and found load-bearing.
