# The session census

| | |
|---|---|
| Reference | the vault-side `claude-session-census.py` and its launchd job `de.bborbe.claude-session-census` (`StartInterval 60`), both retired once the Go tick is proven live |
| Ported | 2026-12-09 |
| Package | `pkg/sessioncensus` |
| Owner | `claude-wrapper` |
| Cadence | 60 s (`DefaultInterval`) |

## Why it lives here

This repo owns "spawn/control **and periodic fleet ticks**", and the census is a fleet tick.

## The classification matrix

Every live registry entry becomes one `Session`, classified on four axes. `Classify` is pure:
no clock, no I/O, no error.

| axis | source | values | default | folds |
|---|---|---|---|---|
| `kind` | the registry name (a manager name) or the anchor page type | `manager`, `worker`, `invalid` | `worker` when neither resolves, counted on `axis="kind"` | a manager on a headless session → `invalid` |
| `mode` | the registry entry's `entrypoint` | `interactive`, `headless`, `invalid` | `headless` when absent, counted on `axis="mode"` | `cli` → `interactive`; `sdk-cli` → `headless`; anything else → `invalid` with `reason="entrypoint"` |
| `role` | a manager name or a goal/topic anchor → `manager`; else the anchor task's `role` | `manager`, `agent`, `human`, `unknown` | `unknown` | any other task value (e.g. `operator`) → `unknown` |
| `task_mode` | the anchor task's `mode` | `interactive`, `headless`, `unknown` | `unknown` (no task anchor) | `non_interactive` → `headless` |

Every session resolves a `kind` and a `mode`, and neither is ever `unknown`: a session that cannot
be classified on those axes is `invalid` on the axis that failed. `claude_sessions_total` always
equals the number of live registry entries, so the mix panel's stack height stays equal to the
total.

The classification order is load-bearing: `mode` is resolved first, then the registry name, then
the anchor, then the manager/headless contradiction. A manager that landed on a headless session
is `kind="invalid"` and still carries `role="manager"`.

## The manager-name rule

`ManagerNameResolves` decides whether a registry name names a manager. The root, `Fleet Manager`,
matches by exact name (case-insensitive). Every other manager matches by the goal or topic page its
name resolves to:

1. the name as given;
2. the name with one trailing ` Manager` removed;
3. that stripped form with one trailing ` Goal` or ` Topic` removed.

All comparisons are lower-cased and trimmed. A name that merely ends in ` Manager` but resolves to
no page is a worker.

The rule is not anchor presence, and that is the reason it exists: the fleet manager has no subject
page, so keying `kind` on the anchor alone exported it as a worker. The name is the only evidence
that a subjectless manager is a manager.

## The two invalid reasons

`reason` has exactly two values:

- `entrypoint` — an entrypoint outside `{cli, sdk-cli}`;
- `manager_headless` — a manager, by name or by a goal/topic anchor, on an `sdk-cli` session, a
  combination that cannot exist.

An `invalid` session still contributes exactly one `claude_sessions` series, on the axis that
failed. `role` and `task_mode` have no invalid state: an unrecognised value folds to `unknown`
rather than producing a third reason.

## The series

Twelve families are rendered. The eleven original series and their label keys are frozen; the
twelfth, `claude_session_census_partial`, is the run marker.

| series | label keys | omitted when |
|---|---|---|
| `claude_sessions` | `kind`, `mode`, `role`, `task_mode` | never declared omitted; one sample per tuple present, so no sample when there are no sessions |
| `claude_sessions_total` | — | never |
| `claude_session_census_last_success_timestamp_seconds` | — | never |
| `claude_session_census_defaulted_sessions` | `axis` (`kind`, `mode`) | never; both axis samples are always written |
| `claude_session_census_invalid_sessions` | `reason` (`entrypoint`, `manager_headless`) | never; both reason samples are always written |
| `claude_session_census_manager_named_sessions` | — | never |
| `claude_session_output_tokens` | `session_id`, `role`, `census_role`, `kind` | one sample per distinct non-empty session id; none when there are no ids |
| `claude_fleet_rows` | `kind`, `role`, `state` | the samples are omitted when the classifier is unavailable (`Fleet` is nil); the header still renders |
| `claude_fleet_absent_age_seconds` | `role`, `quantile` | present only while a role has absent rows — a zero time-to-open is not a reading |
| `claude_fleet_startup_kills` | — | omitted when the wrapper log is unreadable; never zeroed |
| `claude_fleet_rows_census_ok` | — | never; `1` when the fleet family was published, `0` when the classifier was unavailable |
| `claude_session_census_partial` | — | never; `1` when a bounded reader did not finish, `0` on a clean run |

`claude_fleet_rows` renders every kind/role pair present with all five states — `live`, `absent`,
`unknown`, `parked`, `held` — a missing state as `0`, so a zero-absent tick still emits `absent=0`.
Coverage is `live/(live+absent+unknown)`; `parked` and `held` are excluded from the denominator.

`claude_fleet_startup_kills` is counted incrementally: `StartupKillReader` remembers the wrapper
log's file identity and the byte offset of the last complete line, and each tick reads only the
bytes appended since the previous tick. A replaced or truncated log re-reads from byte 0, a new
local day restarts the count (the timestamp check already excludes the previous day's lines), and
a trailing line with no newline yet stays unread until it is complete. The pure `StartupKills`
remains the full-scan reference for parity tests.

## Bounds

Each bound is named, never "reasonable".

| bound | value | a reader that exceeds it |
|---|---|---|
| `VAULT_READ_TIMEOUT` | 45 s | the source read is cancelled, the notes name it, and the run pushes a **partial** payload rather than a missed one |
| `FLEET_ROWS_TIMEOUT` | 45 s | the rows read fails, so `claude_fleet_rows_census_ok` is `0` and no `claude_fleet_rows` sample is emitted |
| push timeout | 25 s | the push fails, the rendered body is buffered, the tick writes a `FAIL` line and the next tick replays it |
| `TOKEN_WINDOW_MIN` | 15 min | not a timeout: it is the counting span, and a transcript untouched since the window opened is skipped without being parsed |

A cancelled token read is a partial count: the map built so far is returned and the run is marked
partial, so a bound on the token phase costs freshness rather than the whole push.

## The log line

Every run appends **one outcome line** to `~/Library/Logs/claude-session-census.log` — `ok` or
`FAIL` — plus a `FLUSH` line on any run that replayed buffered payloads. The formats are frozen:

```
<stamp> claude-session-census: ok total=<n> series=<n> <stats> | <mix> | tok 15m manager=<sum> worker=<sum> | fleet <note>
<stamp> claude-session-census: FAIL <reason>
<stamp> claude-session-census: FLUSH replayed=<n> sha256=<h1,…> last_success=<epoch>
```

- `<stamp>` is `%Y-%m-%dT%H:%M:%S%z` — no colon in the offset.
- `series=<n>` is the number of distinct `(kind, mode, role, task_mode)` tuples.
- `<stats>` is the sorted `key=value` stats slot (`anchored`, `defaulted_kind`, `defaulted_mode`,
  `ids`, `invalid_entrypoint`, `invalid_manager_headless`, `manager_named`, `subjects`,
  `tok_sessions`).
- `<mix>` is the sorted tuple mix.
- `<note>` carries the published fleet counts, or `unavailable: <reason>`, prefixed by
  `partial: <reason>;` when a bounded reader did not finish.

The consumer is `commands/steps/round-readings.md`, which reads `tok 15m manager=` and fails the
round when the line is missing. Only a hard failure — an unreadable registry, an out-of-enum label,
or a push that did not land — writes `FAIL <reason>` and no `tok` slot, because a run that pushed
nothing has no token sum to report. A degraded run still writes the `ok` line, with its reason in
the `fleet` note.

### The FLUSH line

A payload that cannot be pushed is written verbatim to
`~/.claude/state/claude-wrapper/session-census-buffer/` and replayed by the next tick that can
reach the Pushgateway. `FLUSH` is the line that run writes, before its own outcome line:

- `replayed=<n>` is how many buffered payloads this run landed, oldest first.
- `sha256=<h1,…>` is each replayed body's hash, in replay order, so a reader can compare it against
  the file it saw in the buffer directory during the outage.
- `last_success=<epoch>` is the **newest replayed body's own** `last_success_timestamp_seconds`,
  not the flush clock. A re-render made at flush time would report the flush clock instead; that
  difference is the whole point of the line.

The line is written as soon as the replay lands, **before** this tick's own push. A replay that
landed therefore stays recorded even when the current body then fails, and the `FAIL` line that
follows cannot be read as the replay's outcome. Replay runs before the snapshot for the same
reason: a vault-read failure must not hold a recovery back another interval.

Entries are capped at `DefaultBufferLimit` (120 — two hours at the 60 s cadence), oldest evicted
first, and each is written through a temp file + `fsync` + `rename` so a crash can never leave a
truncated `.prom` that would replay a partial body.

## The fleet family's source

The fleet family is produced in-process by the Go flagged-rows source
(`pkg.VaultAPIFlaggedRowsSource`, the same source the flagged tick reads), not by a
`claude-wrapper flagged-rows` subprocess. It reads the eligible rows through vault-api, enriches
each with liveness, owner and branch, and wires the declared-wait park signal so a parked row
classifies `parked` exactly as the Python classifier did with `--no-pane`. A source read that
fails yields `claude_fleet_rows_census_ok 0` and no `claude_fleet_rows` samples. A branch
outside the classifier's vocabulary is an error, never a quiet zero.

The source also applies the Python classifier's stale-id namesake rule: a row whose recorded
session reads `ABSENT` or `none` is `LIVE` when a live session carries the row's page name
(`LiveSessionNames` — raw, glyph-stripped and manager-name forms, the port of
`live_session_names()`), so a dead declared `claude_session_id` no longer makes the row read
`absent` while a live session of that name runs.

## Difference from the manager census

[`docs/manager-census.md`](manager-census.md) is a different census. It classifies *managers* into
lifecycle buckets and answers over HTTP (`GET /api/1.0/managers`) and the `manager_census` MCP
tool, with no push. This page classifies *sessions* into four label axes and pushes to a
pushgateway every minute. Neither replaces the other.

## Known limits

- Anchors come from the local vault-api index, which serves a page's `claude_session_id` only. A
  session named only in a task's `metrics_sessions` list reads as unanchored.
- An unparseable registry entry is not counted as a session.
- A cancelled read produces a partial push rather than a complete one.
- The Python's `no_active_session()` idle skip is **not** ported. The launchd job skipped a run when
  the display had been idle for five minutes, because a launchd process could not read `~/Documents`
  with the screen off. The daemon runs as the operator's own uid, so the skip is unnecessary; if that
  is wrong, the 24 h push-gap reading is the detector.
- The log line's stats block reports only the counters the Go tick has. The Python's
  `files=`/`vaults_unread=`/`vaults_warned=` are ripgrep-specific and are absent; the frozen
  `… | tok 15m manager=<n> worker=<n> | fleet <note>` tail is unchanged, and that tail is what
  `commands/steps/round-readings.md:33` reads.
