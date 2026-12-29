# The sweep gate

| | |
|---|---|
| Reference | `testdata/sweepgate/reference/sweep-gate.py` |
| Table renderer reference | `testdata/sweepgate/reference/box-table.py` |
| Pinned revision | `5beb8bf6c8df3acdbed387b0d9c7bba7bff0785f911c5b99462346fdf0b262a3` |
| Ported | 2026-11-18 |
| Package | `pkg/sweepgate` |
| Owner | `claude-wrapper` |

Both reference copies are retained permanently: `testdata/sweepgate/reference/README.md`
records their origins, and every line number on this page is cited against the
pinned revision above. Deleting either copy would delete the only record of what
was ported and invalidate those line numbers.

## Why it lives here

This repo owns "spawn/control **and periodic fleet ticks**". The sweep gate renders
a fleet table and produces a periodic tick, so it is a fleet tick rather than a
ranker or a renderer belonging to the attention service. The two candidate homes
exclude it by their own stated boundary: `attention-controller`'s `CLAUDE.md`
reads *"What it is not. No ranking …, no arms or renderers"*, and this repo's own
phase-1 description names spawn/list/inspect/answer/stop and did not name a change
gate. The parent goal's clause — "and periodic fleet ticks" — supplies the missing
one, and this tracked page is where that boundary is recorded. `CLAUDE.md` in this
repo is gitignored and cannot enter a PR, so the boundary cannot rest on editing
it.

## Modes

| Mode | stdout | stderr | exit |
|---|---|---|---|
| --check | `CHANGE <reason>` or `NOCHANGE` | park: <basis> after a successful resolve; every failure path writes here only | 0 (`ExitNoChange`) or 10 (`ExitChange`); 2 (`ExitUsage`/`ExitFailed`) on a failure |
| --render | the frame | park: <basis> after a successful resolve; every failure path writes here only | 0 or 10; 2 on a failure |
| --tick | the frame and `VERDICT change (<reason>)` ONLY on a change; nothing on a no-change tick | park: <basis> on every tick; every failure path writes here only | 0 or 10; 2 on a failure |
| --invariant | the card payload ONLY when the card fires | park: <basis>; skip / suppress lines | 0 ALWAYS |

Every mode prints `park: <basis>` to stderr after a successful resolve, so a
correct run that prints nothing on stdout is still citable. Every failure path
writes to stderr only: stdout is a caller's event stream, so a `CHANGE` line on an
unreadable subject would wake a model on every tick. The exit constants are named
in `pkg/sweepgate/exit.go` as `ExitNoChange` (0), `ExitChange` (10) and
`ExitUsage`/`ExitFailed` (2); no mode returns a bare integer.

`--invariant` is the exception to the exit contract: the caller treats any non-zero
exit other than its own reserved `3` as "the vault-side script is unavailable", so
this mode answers an unreadable subject with `0` and no stdout rather than a
failure. The port never invents the caller's `3`.

## Which subjects a pass ticks

A daemon pass ticks two sets, in this order, each subject once:

1. **Configured** — `--sweep-gate-topics`, in the order given. Always ticked.
2. **Armed** — every subject a live manager has armed a loop for, read fresh on
   each pass (`ArmedSubjects`, `pkg/sweepgate/armed.go`). On by default;
   `--sweep-gate-armed-subjects=false` restores the configured list alone.

The tick is a manager loop's only wake source, so a subject outside both sets has
a loop that never runs while its liveness record keeps reading healthy. Before the
armed set existed that was every manager armed outside the configured list.

The walk starts from the arm markers, and a subject is armed when all six hold.
Each is read from a store the arm itself writes (`claude-wrapper manager-liveness --arm` in
`bborbe/claude-supervisor`):

| Condition | Read from | Why |
|---|---|---|
| an arm marker for branch `goal` or `topic` names a session with a running pid | `<StateDir>/<branch>--<slug>.session` + the session registry | the arm's own evidence; a subject a session merely resolved is not a loop |
| that session's own registration names a subject with the same branch and slug | `<WorkerManagerDir>/<session>.json` | the marker carries a slug, not a name; a session that has since registered another subject no longer manages this one |
| the registration's `vault` is the gate's vault | the same record, against `--sweep-gate-vault` | both stores are global to the machine, so another vault's manager would otherwise get a same-named page here ticked and woken as its own |
| the page does not say `running: false`, unless the operator's flag keeps it running | the page's `running` field, through the index | a stand-down is a decision, never a lapse; an absent field on an unfinished page is not one |
| the page is not `completed` or `aborted`, flagged or not | the page's `status` field, through the index | a finished subject has no work left to wake for, and completing a page removes its `running` field, so the row above cannot say so |
| it resolves to a page of that branch in `--sweep-gate-vault` | `ResolveSubject` | the tick fails open on anything else |

The vault is compared by directory name, case-folded, with a path reduced to its
last element and the retired names `personal` and `brogrammers` mapped to
`private-personal` and `seibert-brogrammers`. The mapping is stated, never
inferred: `personal` is a suffix of two live vaults.

**An arming session with no registration is named from the vault.** An arm
writes the marker; the registration comes from a separate step, and a manager
that armed without one is resolved by the wake command and was withheld by the
gate. For such a session the vault is taken from its working directory in the
session registry, which must be the gate's vault or inside it, and the name from
the one page of that branch whose name slugs to the marker. A session running
anywhere else stays withheld and named.

A `.sleeping` marker is deliberately not a filter: the wake command's guard
refuses a sleeper by reading the instant, and filtering on the file here would
also drop a sleeper that is due. The `fleet` and `task` tiers are never
enumerated — neither has a subject page.

**A newly armed subject's first tick is a baseline and wakes nobody.** Its
manager has just run the round that armed it, and its stored digest is missing or
stale, so the tick reads as a change. Without this rule the pass that first
enables armed subjects would type one wake prompt per armed manager, back to
back. The tick still records the digest and writes the table, so the next real
change wakes; the log line is `WAKE skipped (baseline tick of a newly armed
subject)`. A configured subject keeps its wake-on-first-tick behaviour.

"Newly armed" means the previous pass did not derive the subject — a fact about
the arm, kept in memory. One exception keeps a daemon restart from swallowing a
change: a subject the (new) process has not seen whose stored digest is younger
than two intervals was ticked just before the restart, so it is not new and its
change wakes.

**A digest change that moves no wake input wakes nobody.** The tick stores the
wake inputs it saw (`wake` in the state file) and compares them with the previous
tick's: a change to `met`, `defer_date`, `deferred`, `blocked_by`,
`operator_flagged`, `declared_wait`, `status` or `phase` wakes; `stuck` wakes on
its rising edge only; a row added wakes unless its inputs equal a removed row's
(a rename). A session-id change, a row removed, a rename and a stuck falling wake
nobody, and the skip is logged as `WAKE skipped (non-actionable change:
<reasons>)`. A sleep-state flip wakes on its own — the digest's `|asleep` suffix
moves while the rows are identical. A state written before the `wake` map
existed, or an unreadable state, fails open and wakes.

Every pass logs `sweep-gate subjects: configured=N armed=M added=K [<names>]`,
including a pass that adds nothing, and a second `withheld=` line naming each
live arm marker it could not tick and why — another subject, another vault, an
unregistered session outside the vault, an unreadable stand-down, no page — and
an unreadable session registry, which would otherwise log the same `armed=0` as
a machine with no managers. A marker whose session is gone
and a stood-down subject are silent: neither is a finding.
`GET /api/1.0/sweep/subjects` serves the same union through the same enumeration,
and the configured list verbatim when the flag is off.

**The wake checks the page again.** A configured subject, and the wake route
`POST /api/1.0/sweep/wake`, do not go through the armed rules above. The wake guard
therefore reads `claude-wrapper manager-liveness --state` before it types: a stood-down or
finished subject reads `STOPPED` and is answered `SKIP skip:stopped`, a sleeping one
`SKIP skip:sleeping`.

**The end of a sleep is a change.** A refused wake is not retried: the tick stores its digest
before it wakes. The subject's own sleep (its `.sleeping` marker, or a future `defer_date` on
its own page) is therefore part of the digest, read through the same function the guard uses
(`WakeSubjectAsleep`). When the instant passes, the digest moves and the manager is woken once,
whether or not a task row changed meanwhile.

The tick never opens or resumes a session. An armed subject whose manager dies
drops out at the next pass; reopening it stays with the flagged tick.

## State files

A consolidated daemon (`-family` more than once) gives each family its own output
root: `<StateDir>/vaults/<family>/`, and every per-subject file below lives there
instead of directly under `<StateDir>`. The directory name is
`sweepgate.GateOutputDirName` (non-safe characters become `-`, plus a short digest
suffix), and it is the same rule the reader uses for `?vault=<family>`.

| Purpose | Path | Notes |
|---|---|---|
| digest state | `<OutputDir>/<slug>.json` | `topic`, `digest`, `members`, `busy_since`, `recorded_at` |
| rows (data) | `<OutputDir>/<slug>.rows.json` | the same classification as the tick file, as JSON |
| tick file | `<OutputDir>/<slug>.tick.txt` | the operator-facing table; link-free; mode 0600 |
| card payload | `<OutputDir>/<slug>.card.json` | written by `--tick` too, not only `--invariant` |
| cadence arm | `<StateDir>/<branch>--<slug>.cadence` | the branch prefix keeps a topic and a goal with one name from colliding |
| settled ask | `<SettledDir>/<slug>.json` | a separate directory, `<SettledDir>` |

`<OutputDir>` is `<StateDir>` on a single-family daemon and
`<StateDir>/vaults/<family>` otherwise. The arm markers and the cadence files stay
in the shared `<StateDir>`: they are machine-global, and each gate must read every
marker so it can withhold the arms belonging to another vault.

**`<slug>.rows.json` is written only for subjects the gate ticks** — the configured
list and the armed set. A takeover goal with no manager of its own is not in
either, so no rows file exists for it. The manager sweep's bucket writer
(`claude-wrapper manager-predispatch --write-buckets`) therefore does not read
the cache at all: it classifies the subject on demand through
`sweepgate.ClassifiedRows` (the same `Bucket`/`Classify` the frame uses), scoped
to the one vault and subject, maps the classifier's bucket keys onto the vault
runbook's declared bucket names, and refuses malformed, empty or stale output
and a row set that differs from the staged tracked set. It writes the bucket
record and, beside it, `<slug>.classifier-rows.json` — that tick's classifier
rows — so the saved store can be compared against the classifier's own output.
A cached rows file older than `sweepgate.StaleRowsLimit(interval)` is named and
refused, never used.

**Readers resolve the newest candidate**, not the flat path first:
`RowsPathForRead` and `StatePathForRead` compare the flat primary against every
`vaults/*/` match and serve whichever was written last. The old primary-first
order was a real outage (2026-12-11): the flat files stopped being written when the
per-family split landed, yet they shadowed every fresh per-family file, so
`/api/1.0/sweep` answered 503 with a four-day-old age while a fresh copy sat one
directory away. A reader that names `?vault=<family>` reads only that family's
file, so a slug two vaults both track cannot cross-serve.

The slug transform is part of the contract, not an implementation detail:

```
re.sub(r"[^a-z0-9]+", "-", topic.lower()).strip("-")
```

Subjects carry spaces — today's live one is `Stop Nil-Slice → Null Crashes on MDM`,
which slugs to `stop-nil-slice-null-crashes-on-mdm` — so the transform is the only
thing between a vault-authored subject and a file name. `Slug` additionally refuses
an empty result, `.`/`..`, and a path separator rather than normalising a traversal.

Six `SWEEP_GATE_*` environment variables are preserved as overrides:
`SWEEP_GATE_STATE_DIR`, `SWEEP_GATE_SETTLED_DIR`, `SWEEP_GATE_FEED_DIR`,
`SWEEP_GATE_HOLDS`, `SWEEP_GATE_PREDISPATCH_DIR` and `SWEEP_GATE_WORKER_MANAGER_DIR`.
A second host relies on `STATE_DIR`; the rest keep the fixture suite able to point
every read at a temporary tree.

## Divergences from the reference

- **The box table is rendered in Go**, not by a second Python process. The
  reference resolves `BOX_TABLE` to a marketplace clone and shells out to it; the
  port draws the same bytes in `pkg/sweepgate/boxtable.go`. This is why the parity
  comparison is byte-level: there is no second process whose output could be
  normalised.
- **The card payload is compact JSON**, not the Python's default `, ` / `: `
  spacing. It is a whitespace-only difference; the caller posts the payload and
  does not diff it.
- **The parity test normalises the marker's leading `HH:MM` on both sides.** The
  Python reads the wall clock and the port reads the injected clock, so an
  un-normalised comparison fails whenever the minute changes. Nothing else is
  normalised.
- **The parity goldens carry a provenance marker line** (`# generated by
  sweep-gate.py@<sha>`) that the Python does not emit. It proves the golden came
  from the reference rather than from the port.
- **The live-vault capture under `testdata/sweepgate/live/` is preserved only as
  the post-deploy diff reference**, not as a parity golden: it cannot be reproduced
  from the fixture vault.
- **The digest is classification-keyed, and the reference's is text-keyed.** The
  port's `Digest` hashes `name|status|phase|session|defer_date|blocked_by|met|
  operator_flagged|stuck|declared_wait|deferred`; the reference hashes
  `name|status|phase|session|progress_hash|liveness|stuck`. Two inputs are dropped
  and five are added, so the two digests differ by construction and
  `digest_test.go` asserts that they do rather than that they match.
  ⚠️ **Measurement probe (task a867ceb9-76c3-403b-aada-44108dddc246): `liveness`
  is not hashed at all in this branch** — the `liveness_dead` death term is
  removed too, so `LIVE → ABSENT` no longer moves the digest. The probe tests
  whether session deaths drive the gate in a 66-session fleet; if the measured
  `VERDICT change` share does not fall, the suspect is eliminated and the term is
  restored (or the next suspect tested).
  - **Dropped — `progress_hash`.** The `# Progress` body moves on every worker page
    write and every manager bookkeeping write while moving no classification, so it
    turned bookkeeping into a wake offer. Measured 2026-12-14 on
    `Manager Token Overhead Falls and the Worker Share Rises`: 26 of 42 ticks
    reported `CHANGE` (20/hour) while only 5.4 wakes/hour started a round, each
    ~7.1M main-thread tokens.
  - **Dropped — the raw `liveness` word, and in this probe branch the death term
    too.** `live` and `parked` are both alive; hashing the word made a worker
    merely starting or ending a turn move the digest. The death term (`none` ⇒ 1)
    was kept at `v0.488.0` to preserve the `LIVE → ABSENT` transition; this probe
    removes it to measure whether session deaths are the churn driver.
  - **Added — `defer_date`, `blocked_by`, `met`, `operator_flagged`,
    `declared_wait`, `deferred`.** All six are classification inputs the reference
    never hashed, so on the reference a checkbox tick, a defer coming due, a blocker
    being declared or an operator flag landing woke nobody. This is the half that
    keeps the dropped inputs from buying a missed change. ⚠️ **`deferred` is the
    time-derived bit that makes "a defer coming due" true rather than assumed**:
    `defer_date` is the same string before and after the date passes, so hashing the
    value alone only moved on the field being set or edited. `Deferred` is
    `IsDeferred(now, t)` at the tick's instant (`ApplyDeferred` in PrepareShared), so
    a row crossing from future to due flips the bit and wakes the manager — the gate
    is the topic tier's only wake source once its `ScheduleWakeup` timer is gone.
  - **The two gates now agree.** `claude-wrapper manager-predispatch`'s `digest_of` made
    the same move on 2026-12-09; the sweep gate was the outlier. The first tick after
    the upgrade reports one spurious `CHANGE` per subject (the stored record carries
    no version), which is fail-open and self-heals on that pass's `--save`.
  - ⚠️ **The trade-off, stated rather than hidden.** Collapsing liveness means a row
    going `live → parked` — a worker opening a gate — no longer moves the digest by
    itself. That is deliberate and it is covered elsewhere: the wake job and the
    feed-Monitor arm fire `NEW GATE` off the registry and the attention feed, never
    off this digest, so a newly opened gate still reaches its manager. What the
    collapse removes is the churn that informed nothing — the same split
    `digest_of`'s `liveness_change_term` docstring records. A `stuck` flip, a
    `defer_date` crossing, a checkbox tick and a status change all still move the
    digest.

- **The port adds the `orphaned` bucket the reference never had.** A row at
  `status: in_progress` with at least one recorded session id (its `claude_session_id`
  or a `metrics_sessions` id) and no live owner now returns `⚠️ ORPHANED` / `orphaned`
  from `Classify`, placed after the role carve-out and before `stuck` and the
  `progressing` fallthrough. The reference's `_classify` falls through to
  `🔄 progressing` for that row; the sweep reader (`agents/goal-sweep-reader.md`)
  and the vault runbook's Orphaned cell call it `orphaned`, and the gate now
  agrees. An empty id set is still NOT orphaned (it never had an owner). The
  `orphaned` key is in `Glyphs` (`⚠️`) and `BucketOrder` (after `problem`), and
  `ActionLines` emits no line for it — the orphan line is the caller's to print
  after its liveness probe. The reader-side counterpart of these fixtures is
  `scripts/check-sweep-reader-fixtures.sh` (runs the real sweep reader on the same
  pages in a scratch vault and exits non-zero on a bucket difference).
- **The port reads the external wait from the NEWEST `Stop` record per session.**
  `ApplyExternalWaits` is handed `NewestStopRecords(cfg.eventLogItems())`, not the
  collapsed one-record-per-session feed the reference passes. The attention log is
  append-only, so the reference's `feed.get(sid)` (first record, or a raised gate)
  could read an older Stop's `⏰ Ends:` forever and miss a newer Stop's; the reader's
  `pkg/roundreadings/wait.go` `EndsSlot` tie-break is the settled rule. The slot
  value must be non-empty (`⏰ Ends:` with a blank value is not a declaration), and
  a row with an open gate (`FeedGate`) is never an external wait.
- **`parked` means an open gate, not the registry's `waiting` status.** `LivenessOf`
  no longer folds `rec.Status == "waiting"` into `LivenessParked`; a live session
  whose turn ended is `live`. The runbook's waiting-on-human says the roster's
  `waiting` status is transient and the gate is the confirm; a turn that ended with
  a machine-watched wait is waiting-external, and an unapproved `phase: todo` row is
  waiting-approval. `Classify`'s waiting-on-human arm now reads `FeedGate` as well as
  `phase: human_review` and `LivenessParked`, so an open gate left by a dead session
  still reads waiting-on-human instead of falling to `stuck`.
- **An empty-id `in_progress` row at `phase: execution` is an offer, not
  `progressing` and not `stuck` (2026-12-27).** The pinned reference's
  `_classify` offers only `status: next` and `in_progress` at `phase: planning`,
  so an `in_progress` row at `phase: execution` that records no session id falls
  to `🔄 progressing`, and the reference's `idle_stuck` flags it `⚠️ problem`
  once its file is 30 minutes stale. The port offers that row (`ready-to-start`,
  or `blocked/upstream` while a `blocked_by` is unmet) and refuses it the stuck
  flag — it never had a worker to nudge or resume, and nothing else claims it
  (the reader's empty-id exemption already excluded it from the orphan path).
  A row at `execution` that records **any** session id keeps the reference's
  outcome. The `parity-topic` render golden and the hand-derived `Second Topic`
  frame carry the new output; that golden's provenance line carries a
  `; diverged by pkg/sweepgate: …` suffix naming this change, and the `stuck`
  classify fixture's task now carries a `metrics_sessions` id so the stuck
  branch still has a worker (its `session` field stays `""`, so the golden
  tasks map is unchanged).
- **The frame carries a HELD self-check line (2026-12-29).** After the box, the
  frame prints `HELD: <rendered> rendered · <held> held in store` — the HELD
  Status cells the table text actually rendered against the tracked rows whose
  `claude_session_id` the hold store holds — or `⚠️ HELD mismatch: …` when the
  two differ, so a dropped overlay is named rather than silent. The reference has
  no such line; the `parity-topic` goldens and the hand-derived `Second Topic`
  frame carry it, and that golden's provenance line gains the `; HELD self-check
  line (2026-12-29)` suffix.

Both reference copies are kept permanently. `generate.sh` stays re-runnable against
them, and the line numbers cited in this page stay checkable after the vault's own
copies are retired.

## Refusals

The list below is derived by one recorded sweep of the pinned reference. Run from
the repository root:

```
grep -nE 'return (None|EXIT_FAILED|EXIT_USAGE|LIVENESS_NONE|""|\[\]|False)\b|raise (ValueError|RuntimeError)|print\(f?"(fail-open|skip|suppress|refuse)' testdata/sweepgate/reference/sweep-gate.py
```

unfiltered hits: 65

Excluded classes — sweep hits that are not refusals:

- **predicate absence controls** (18): `return False` / `return None` for an absent input (`if not rec`, `if not sid`, an end-of-predicate default) is the predicate's negative answer, not a refusal.
- **duplicate park-predicate conditions** (2): the phase and open-box conditions at `sweep-gate.py:2296` and `:2298` repeat predicates already carried by the idle-stuck rows.
- **renderer spawn failure** (1): `sweep-gate.py:2865` is the Python's `box-table` subprocess failure; the port renders in Go and has no subprocess to fail.
- **paired failure return** (2): `sweep-gate.py:3314` and `:3329` are the `return EXIT_FAILED` halves of handlers already counted at their `print(f"fail-open: …")` line.
- **unreadable owner directory** (1): `sweep-gate.py:1358` reads an unreadable worker-manager directory as "no owner", the same fail-safe the record guard already carries.

excluded: 24

raw hits: 41

|Guard|Line|Test|Why|
|-|-|-|-|
| topic page with no ## Goals | `sweep-gate.py:553` | refuses a topic page with no Goals section | a topic with no declared membership must fail open rather than resolve to an empty set |
| unreadable task file | `sweep-gate.py:631` | returns false with no error for an unreadable task | one unreadable task must not stop the sweep |
| task with no frontmatter | `sweep-gate.py:634` | returns false when there is no frontmatter | a page without frontmatter is not a task row |
| unreadable heartbeat store | `sweep-gate.py:859` | degrades an unreadable heartbeat store to not live | a store that cannot be read must not report a dead worker live |
| store item with no kind | `sweep-gate.py:1089` | drops a store item whose mechanism has no kind | an unknown answer mechanism is not a gate |
| answered record as a gate | `sweep-gate.py:1207` | refuses an answered record as a gate | an answered item is not a raised gate |
| idle record as a gate | `sweep-gate.py:1209` | refuses an idle record as a gate | the dominant idle record is not a gate |
| rendered Stop panel as a gate | `sweep-gate.py:1228` | refuses a rendered Stop panel as a gate | a rendered closer panel is not a parked gate |
| unreadable worker-manager record | `sweep-gate.py:1306` | degrades an unreadable worker-manager record to no subject | a malformed registration must not attribute a card |
| row that is not the operator's | `sweep-gate.py:1418` | refuses a card to a subject that is not operator-blocked | one non-operator row means the subject is not blocked on the operator |
| existing card for the subject | `sweep-gate.py:1463` | refuses a card while the subject already has one | a second card would duplicate an open ask |
| subject with no owner | `sweep-gate.py:1471` | refuses a card to a subject with no owner | a card for an unowned subject is addressed to nobody |
| subject not blocked on the operator | `sweep-gate.py:1473` | refuses a card to a subject that is not operator-blocked | the invariant fires only when every non-terminal row is the operator's move |
| settled ask unchanged | `sweep-gate.py:1482` | refuses a re-post of a settled ask | an unchanged row set is an answered ask, not a new one |
| external wait on a non-Stop closer | `sweep-gate.py:1528` | detects an external wait only on a Stop closer | only a stopped worker's declaration is a machine-watched wait |
| headless session with no fresh heartbeat | `sweep-gate.py:1559` | falls through to the heartbeat for a headless worker | a headless worker without a fresh stamp is not live |
| parked row for the stuck flag | `sweep-gate.py:1624` | refuses a parked row the stuck flag | a parked row is waiting, not stalled |
| non-execution row for the stuck flag | `sweep-gate.py:1626` | refuses a non-execution row | only an execution row can be stuck |
| row with no open box for the stuck flag | `sweep-gate.py:1628` | refuses a row with no open box | a row with nothing open has no work to stall |
| row with no mtime | `sweep-gate.py:1631` | refuses a row with no mtime | an absent mtime cannot prove a freeze |
| missing state file | `sweep-gate.py:1817` | reports first run when the state file is missing | a first run is a full sweep, not a change |
| unreadable state file | `sweep-gate.py:1822` | reports unreadable for a directory in place of the file | an unreadable state forces a full sweep rather than a silent no-change |
| malformed state JSON | `sweep-gate.py:1826` | reports a parse error for malformed JSON | a parse error forces a full sweep |
| state object with no digest key | `sweep-gate.py:1828` | reports a parse error when the digest key is absent | a state without a digest cannot be trusted |
| non-object hold entry | `sweep-gate.py:2035` | treats a non-object entry as not held | a malformed hold must not suppress a wake |
| unreadable hold stamp | `sweep-gate.py:2052` | renders an unreadable stamp as a question mark | a malformed stamp must not read as a hold set seconds ago |
| terminal row for the park cell | `sweep-gate.py:2294` | refuses the park cell to a terminal row | a completed or aborted row is not parked |
| working row for the park cell | `sweep-gate.py:2303` | refuses the park cell to a working row | a file that moved inside two intervals is working |
| registered gate for the park cell | `sweep-gate.py:2305` | refuses the park cell to a registered gate | a feed row is already the report |
| ownerless row for the park cell | `sweep-gate.py:2307` | refuses the park cell to an ownerless row | no live owner is an orphan or stuck, not a park |
| in-flight row for the park cell | `sweep-gate.py:2309` | refuses the park cell to an in-flight row | a mid-tool-call session is working, not parked |
| registry waiting status as in-flight | `sweep-gate.py:2355` | trusts the registry's waiting status | a waiting registry record is decisive against in-flight |
| close-line candidate verdict | `pkg/closeline.Render` | renders the close line in-process: a live verdict is runnable, absent declines | a non-runnable verdict renders the candidate, never a bare close |
| close-line closed/parked closer | `pkg/closeline.Render` | renders the close line in-process: a live verdict is runnable, absent declines | a closed or parked newest closer suppresses the runnable line |
| ambiguous subject | `sweep-gate.py:3162` | refuses an ambiguous subject naming both paths | a subject resolving both a goal and a topic is a caller error |
| subject that resolves no page | `sweep-gate.py:3167` | refuses a subject that resolves no page | a missing subject page is a caller error |
| unreadable subject | `sweep-gate.py:3213` | prints nothing for an unreadable subject | a fail-open line goes to stderr; stdout must stay silent |
| invariant on an unreadable subject | `sweep-gate.py:3230` | prints nothing for an unreadable subject | `--invariant` returns 0 on every path, including an unreadable subject |
| card file write failure | `sweep-gate.py:3287` | degrades a card write failure to a named stderr line | a failed side-channel write is named, never read as a verdict |
| tick file write failure | `sweep-gate.py:3313` | refuses a tick it cannot write the tick file for | an unwritable tick file must not wake the model on every tick |
| state save failure | `sweep-gate.py:3328` | refuses a tick it cannot record its state | a tick that rendered nothing must not send the host down the change-wake path |

Guards whose reference form the recorded regex does not match — a `continue`, a
positive return, or a dict assignment — are not rows above, but they are carried by
tests and belong to the same contract: the held, deferred, approval, external and
declared action silences (`refuses action lines to held, deferred, approval, external and declared rows`);
the role carve-out (`refuses a spawn offer to a non-spawnable role`); stuck
suppression (`refuses the problem cell to a waiting row`); the blocked-upstream rule
(`refuses blocked-upstream to a row whose blockers all completed`); and the
unreadable hold store, registry record, feed and malformed feed line degradations
(`degrades an unreadable hold store to nothing held`, `degrades an unreadable registry record to no record`,
`degrades an unreadable feed to the event-log fallback`, `degrades a malformed feed line to a skipped line`).
