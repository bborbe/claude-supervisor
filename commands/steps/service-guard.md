---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Service guard

When: every tick, as the fifth reading of `steps/readings.md` (router row 15) — run: `claude-wrapper service-guard --apply`

A standing resource guard for the long-running local services the fleet depends on. Each round reads every guarded service's memory footprint and CPU against its bar, and on a breach reopens the task row that owns the service — so a service that drifts back is caught by the round, not by the operator reading Activity Monitor.

## What it reads

The config is `~/.claude/state/service-guard.json` — one entry per service: its `max_footprint_mb`, optional `max_cpu_pct`, and the owning `task` + `vault`. The bars are the owning tasks' own success criteria; change them there first, then here. No config prints `service-guard: no config` — the machine is unguarded, which is a statement, not an error.

An entry names its processes with `label`, with `match`, or with **both** (`validate()` refuses an entry carrying neither, and refuses the whole list on one bad entry):

- **`label`** — one launchd job, resolved by `launchctl list <label>`. The entry's own `label` is its display name.
- **`match`** — a set of processes with no launchd job, resolved by `pgrep -f <pattern>`. This is for a per-session daemon: `session-exit-record.py` runs once per live session, so it has no single label to ask for. Such an entry carries `"match": {"pgrep": "<pattern>"}` plus a display name — `name`, or `label` when both keys are present:

```json
{"name": "session-exit-record.py",
 "match": {"pgrep": "session-exit-record.py"},
 "max_footprint_mb": 150, "max_cpu_pct": 5,
 "task": "<owning task title>", "vault": "private-personal"}
```

⚠️ **An entry may carry both keys — but which shape is safe depends on the versions still running, and the three bands must be read together.** `match` resolves the pids; `label` is the display name.

| entry shape | ≤0.410.x (no `match`) | 0.411.0–0.415.0 (exactly-one-of) | this version |
|---|---|---|---|
| `label` only | measured | measured | measured |
| `match` only | **REFUSED** (whole list) | measured | measured |
| `label` + `match` | one entry `UNKNOWN` | **REFUSED** (whole list) | measured |

The band edges are exact and were measured, not read off the code: `0.409.2` accepts a dual entry and prints `session-exit-record.py UNKNOWN — launchctl list failed`; `0.411.0` and `0.414.1` both print `REFUSED — entry 4 must carry exactly one of label / match`. Everything from `0.411.0` up to and including the release before this change carries that rule, so the upper edge moves with each release until the fleet passes it.

`REFUSED` means that session measures **nothing at all** — every entry in the file goes unguarded while it runs the guard step, so a stale session is worse than no guard. 0.411.0 introduced `match` together with the exactly-one-of rule, which is why the dual shape is rejected there and not by ≤0.410.x, which simply ignores the unknown key.

**So do not switch the live config to a `match` or dual entry until the fleet has moved past the band that refuses it.** Check before writing: `python3 $P/plugin-version-census.py --no-panes`, and count the sessions in `0.411.0`–`0.415.0` (for a dual entry) or `≤0.410.x` (for a `match`-only entry). Measured 2026-12-08 on 44 live sessions: 8 on ≤0.409.2, 36 on 0.411.0–0.414.1 — a dual entry would have been refused by 36 of 44.

The dual shape is still the target: it is the only one under which an ancient straggler reads one entry `UNKNOWN` instead of refusing everything. `label`-only is the only shape every band accepts, and it guards no pattern.

```json
{"label": "session-exit-record.py",
 "match": {"pgrep": "session-exit-record.py"},
 "max_footprint_mb": 150, "max_cpu_pct": 5,
 "task": "<owning task title>", "vault": "private-personal"}
```

A `match` entry's bars apply to the **aggregate**, not to each process: the **sum** of every instance's CPU and the **max** of their footprints. One line per instance is printed under the aggregate line, so a drift inside one process stays visible even when the total is within bounds. Comparing each pid to the bar separately would let N modest instances pass a limit none of them individually meets — the exact drift a per-session daemon produces.

⚠️ `pgrep -f` matches against the **whole command line** and treats the pattern as an extended regex, so keep it specific: a bare `session-exit-record` also matches an editor or a `grep` holding that filename, and `.` matches any character. Anchor on the executable's own name (`.py`) rather than a prefix, and re-read the printed instance list if the count ever looks higher than the session count.

Memory is `footprint -p <pid>` → `phys_footprint`, **never `ps -o rss`**: on macOS the two diverge by more than an order of magnitude (measured 2026-11-02 — 18 MB RSS against 5,522 MB footprint), and every earlier reading that used RSS was wrong. CPU is `ps -o pcpu=`.

## What it does

- `OK` — nothing.
- `BREACH` — with `--apply`, a `completed` owning row is set back to `phase: execution`, its `completed_date` cleared, then `status: in_progress` (written last, so a failed write leaves the row terminal and the next round retries); the line reads `REOPENED`. An open row is left as it is. An `aborted` row is the operator's rejection — it is reported (`aborted — not reopened`) and never reopened. Print every `BREACH` and `REOPENED` line in the round's report; a reopened row carries its original approval and is opened by the wrapper's flagged tick like any other.
- `OFF` — the entry carries `"enabled": false`: a service stopped on purpose. Nothing is measured and the round stays green; delete the flag to guard it again.
- `UNKNOWN` — the pid or footprint could not be read, **or a `match` entry's pattern matched no process**; the script exits non-zero. Print it as it comes back and never round it to `OK`: "within bounds" and "could not measure" must not render the same, and a vanished session must not render green just because there was nothing left to measure.

## Exit codes

`0` — every service measured (`OK` or `BREACH`) and every reopen succeeded. `1` — any `UNKNOWN` reading (including a zero-match pattern), any `REOPEN FAILED` line, or a `REFUSED` config (unreadable, an entry missing `max_footprint_mb` / `task` / `vault`, an entry carrying neither `label` nor `match`, or a `match` with no display name). A reopen reads the row with `--output json` and requires its `value`: an unknown task answers exit 0 with an error payload, which is a `REOPEN FAILED`, never an "already open" row. `--json` prints `{readings, outcomes}` for a caller that wants the fields; a `match` reading also carries its `instances` list.

⚠️ **The guard reopens; it never restarts.** A restart returns a process to its baseline and proves nothing about the leak, and it is production-touching besides. Restarting a guarded service stays the owning row's decision, under its own approval.
