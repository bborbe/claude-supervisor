# Parked waits

`claude-wrapper`'s flagged reopen tick reopens a flagged row whose session reads
`ABSENT`. A session that parked on something outside its control also reads
`ABSENT`, so the tick reads that session's last closer from its own event stream
and holds the row while the declared observable is unchanged.

This page is the contract for that second decision. It exists because the spec
that introduced the gate is not a durable home for it: specs are archived once
the work lands, and the four class tokens are part of a vocabulary shared with
another repo. Without a page saying so, a later reader would treat the tokens
here as a competing taxonomy and either duplicate or replace them.

The tick's other decision — which rows are eligible in the first place — has its
own contract, [`eligibility-predicate.md`](eligibility-predicate.md).

## What a park is

A park is a closer that names an end-observable. The tick reads the last text the
row's session produced in its **current turn** — the last assistant record
carrying text after the last `result` event, or that result event's own text when
the current turn carries no assistant text and the result is the turn's last
record — takes the last line carrying the machine-wait marker, and classifies
that declaration into exactly one class. Reading the last assistant record that
carries text, not only the final record, is what lets a session whose last act
was a tool call still report the wait it stated one or more records earlier in
the same turn. The walk stops at the last `result` event deliberately: a closer
stated before it belongs to a previous turn, and returning it for a new tool-only
turn would report a wait the session already moved past. The `result` fallback is
gated the same way: a result with any record after it is a finished turn's, so it
is used only when it ends the turn (nothing follows it). A closer with no such
line is **not** a park, with one exception (§ A pull request wait on `⏰ Next:`).
No probe runs, but the row is not reopened on the clock either: it is held under
`held-no-park`, below.

The tick records the observable's first reading as a baseline and holds the row
while that reading is unchanged. A later tick opens the row when the observable
is satisfied. A resumed session that parks again on different words starts a new
baseline, because the baseline is tied to the session id and to a hash of the
closer text.

## `held-no-park` — the hold for a closer that declares nothing

A row whose last closer carries no `⏰ Ends:` used to reopen on the resume-delay
clock on every tick, with nothing changed. That is the same churn the park gate
exists to stop, reached by a path the four classes do not cover: there is no
declaration to probe, so "has the wait ended" has no answer.

`held-no-park` holds it instead. It observes the row's session **event stream**:
the baseline is the file's byte size at first sighting, plus the task page's
`# Progress` hash. The row is held while both are unchanged, and released when
either moves — a resumed turn appends to the stream, and a sibling or the
operator can move a page without the session writing anything. It is also
released when `noDeclarationHold` (one hour) has elapsed since the first
sighting.

⚠️ **A first sighting holds, and `Opened` deletes the baseline.** This is what
keeps the hold from releasing on its own reopen: the reopened session appends a
closer, so an advanced baseline would read that growth as movement and reopen on
the very next tick. Deleting instead makes the first tick after the reopen
record the stream as it then stands, and only growth *after* that point counts.

The token is deliberately outside the `parked-on-*` family: a reader can tell
"nothing was declared" from "a declared wait is unsatisfied". An unreadable event
stream is not evidence that nothing changed, so it fails open to the clock
resume rather than holding on a failed read.

⚠️ **It yields to the progress-stall gate.** A task row in `phase: execution`
with an open box is held by that gate, which also posts an escalation card once
`# Progress` has not moved for `progressStallThreshold`. The park gate runs
first, so holding here would shadow the card; those rows are left to it.

## The row's own open question holds it

Before the closer is read at all, the gate asks the attention store whether the
row's own session posted an open card that still asks the operator something.
When it has, the row is held under `parked-on-card` — whether or not its last
message names the card and whether or not it carries an `⏰ Ends:` line.

This is the other half of the stop path's `keeping worker — open-card`: a worker
that ended its turn on an `approve:` / `pick —` / `you run:` / `review:` card is
waiting on the operator, so the tick must neither nudge its idle child nor
reopen its row. The closer's wording is not consulted — a worker that writes
`⏰ Next: operator answers card …` without an `⏰ Ends:` line is waiting just the
same (measured 2027-01-02: worker `b045f1c5` was nudged two minutes after its
turn ended, while its card stayed unanswered for nine minutes more).

Three exclusions keep the hold narrow:

- **A card the store already holds an answer for does not hold.** `answered_at`
  set means settled even while the card still reads open — the store keeps a
  permission answer open until an arm observes delivery. A manager-answered
  permission card (measured `c88d51b2…`, `f49259f5…`) holds nobody.
- **Only an `approve` or `pick` card is a question.** An `ack` or `routine` card
  only informs, and a card with no class is not a decision.
- **A card whose producer id is another session** is not the row's own question.

An unreadable store, or a reader that cannot list cards, holds nothing: the tick
behaves as it did before this check existed, so a broken store can never freeze
every row. This check runs before the closer, so it also holds a row whose
session event stream is missing.

## The four classes

Classification follows a fixed precedence — card, then pull request, then clock,
then host — so a declaration matching more than one pattern still yields exactly
one class and at most one probe runs per row per tick. A pull-request probe reads
every pull request the line names, all inside one probe timeout. ⚠️ The clock outranks the
host deliberately: a declaration naming both a clock and a host token must bound
at the clock, because a `parked-on-host` row is never released by `MAX_AGE_S` —
classifying it as a host would pin the row past the clock it named.

| Class | Observes | Satisfied when | Expires |
|---|---|---|---|
| `parked-on-card` | the card the declaration names, by its item id when the line names one (32 hex); otherwise whether the row's session still owns an open attention card | every named card has left the open set, or the session no longer owns one | no |
| `parked-on-pr` | a pull request's head, review decision and state | the state is `MERGED` or `CLOSED`, or any of the three fields changed since the recorded fingerprint — the row opens once and the advanced fingerprint is committed only after that open succeeds, so an unchanged reading holds on every later tick | no, unless bounded (below) |
| `parked-on-host` | whether a host accepts a TCP connection | the host is reachable | no |
| `parked-until` | a declared clock, or the age of the park when no clock is named | the clock has passed, or the park is older than `MAX_AGE_S` | only the unprobeable form |

The pull-request probe reads exactly three fields — `headRefOid`,
`reviewDecision` and `state` — through a fixed `gh pr view` argv. The card probe
reads the open-card set: when the declaration names one or more card item ids
(32 hex), the row is held while any named card is open and released when all
have left it — whichever session posted them. A card posted by a manager session
carries the manager's producer id, so a probe keyed only on the row's own
session id would never find it (measured 2027-01-01: the Fleet Manager's card
`952a0064…` for a worker row reopened the row twice). A declaration naming no
item id falls back to asking whether the row's session id is still in the
open-card set. The host probe makes one bounded TCP dial and writes no bytes. The
clock probe compares the declared deadline against the injected clock.

A declaration may name several pull requests. A change on **any** of them
releases the row. Only the first one's `MERGED` or `CLOSED` state satisfies the
wait: a further one may have merged before the park began, and must not release
the row on every tick. A further pull request that cannot be read is recorded as
unknown, which is neither movement nor a failed probe.

A reference may be wrapped in backticks, asterisks or brackets, or followed by
`.`, `,`, `;` or `:`. When a line names **only** such decorated references, they
are checked after every other class and the park is **bounded**.

## `⏰ Ends:` is the declaration

`⏰ Ends:` is the marker a wait is declared with. That marker has exactly one home
in this repo: `machineWaitEnds` in `pkg/pane_guard.go`. This page names it and
does not define it a second time; a change to the marker belongs in the pane
guard, not here.

## A pull request wait on `⏰ Next:`

`⏰ Next:` is the general forward pointer. A closer carrying only `⏰ Next:` is
not a park as a rule: it describes what the worker would do next, not what it is
waiting on.

One shape is read as a park. Workers write a review wait there, and an execution
row that does so is resumed with nothing to do until the resume cap holds it as
`resume-churn`; the review then does not release it (measured 2026-12-22, three
resumes in eight minutes). A closer without `⏰ Ends:` parks as `parked-on-pr`
when all of these hold:

- its last state line reads 🟡 WAITING
- its `👤 You:` line is absent or reads `nothing`
- its `⏰ Next:` line names a qualified pull request and no card

## Bounded pull request parks

⚠️ **A park read from `⏰ Next:`, or named only by decorated references, expires
after `MAX_AGE_S`. One declared with a bare reference on `⏰ Ends:` does not.** The
probe reads neither CI nor a review that landed before the first sighting, so an
unbounded hold could outlast the event it waits for. The hour also runs while the
probe fails, so a mistyped number cannot hold the row forever. The release
deletes the baseline once the row opens, so a worker that repeats the same closer
is held for a fresh hour.

A bounded park is released by movement or by its age, never because a pull
request was already merged when it was first seen: that would release the row on
every tick.

⚠️ Each hourly release is a resume. Three of them without a log-file write or
a ticked box still reach the resume cap, so a review slower than about three
hours can end in `resume-churn`.

A closer may carry both markers, in which case only the `⏰ Ends:` line is
classified.

## `MAX_AGE_S`

`MAX_AGE_S = 3600` seconds. It mirrors
`claude-supervisor/scripts/declared-wait.py`'s rule for a declaration naming no
future clock: one extra hour, never an indefinite pin. A park on something this
build cannot probe therefore opens within one hour plus one tick.

`MAX_AGE_S` is a package constant in `pkg/parked_baseline.go`, not a config key,
and there is no per-class variant of it. A bounded pull request park uses the
same constant. No other bound is configurable either:
the probe timeout and the TCP dial timeout are constants too.

## Releasing a park early

The closer outlives the park, so clearing the page's `defer_date` alone frees nothing: the gate reads
the same closer, holds the row and writes the date back. `claude-wrapper flagged-triage wake`
therefore writes a release record for the session (`pkg.ReleasePark`), a file of its own beside the row's
baseline, so the tick's baseline write cannot overwrite it. While the session id and the closer hash
match and the stamp is under one hour old, neither a declared wait nor `held-no-park` holds the row, and
no `defer_date` is written. The open that follows deletes the release and the baseline, so the release counts once: a
session that parks again, even on the identical closer, is held as usual. `parked-on-card` is not
covered; only its card releases it. Operator holds, `status: hold`, `blocked_by`, caps, the
recently-spawned guard, resume-churn and flag provenance are separate gates and still apply; a row
they refuse for longer than the hour needs a new release.

The gate sees a card only when `⏰ Ends:` names it. A caller therefore refuses a session with any open
card before it releases. Only the tick's own open spends the release: after an open by name the stamp
stays until it expires.

## What is not probeable

A declaration must name an observable this build can address safely. A bare
`#412` names no owner and repo, and a bare `sun` names no port, so neither is
probeable here; both classify as `parked-until` and expire under `MAX_AGE_S`. A
classifier that treated every declaration as probeable would send a bare number
to `gh` and a bare word to the network.

The same rule rejects an owner beginning with `-`, a pull-request number of
zero, and a port or IPv4 octet out of range. Such a declaration falls through to
`parked-until` with no deadline rather than reaching a command or a dial. The
owner/repo/number token is split into separate argv elements, so no shell is
involved and no token can become a flag.

## A probe that cannot be read holds the row

When a probe fails — the attention store cannot be read, `gh` exits non-zero or
times out, the clock is unconfigured — the row is held. The skip reason is the
class, with the cause appended after it as `: <cause>`. The gate fails closed:
an unreadable observable is never taken as an answered one.

A hold is a skip, not a refusal. It does not spend a reservation, does not end
the tick's opening pass, and does not count against the per-tick row budget. The
next tick simply probes again.

⚠️ **A failing probe holds the row for as long as it keeps failing**, except for a
bounded pull request park, which records its first failure and expires. Otherwise no baseline
is recorded on the error path, and `MAX_AGE_S` releases only a row that carries
one — so a probe that never succeeds (an expired `gh` credential, an unreachable
attention store) holds its rows indefinitely rather than for one hour. That is
deliberate: the alternative is reopening rows on a broken probe, which is the
duplicate-session hazard the gate exists to prevent. It is bounded by the probe
being fixed, not by the clock, and "a broken probe costs freshness" describes the
successful-but-stale case only.

## Event wake

The sections above are about a flagged row whose session closed on `⏰ Ends:`. A
row parked with `park-event register` is a different case: its future
`defer_date` keeps it out of the tick altogether, and it comes back when its
watch's `recheck_at` passes. A watch can also name **one machine-checkable
event**, and then the daemon wakes the task when that event happens.

```
park-event register --task "<task>" --event "<words>" --recheck "<instant>" --wake-on <event>
```

| `--wake-on` | Happens when |
|---|---|
| `pr:owner/repo#N:reviewed` | a review (approve, request changes or comment) is submitted on the current head **after** the registration |
| `pr:owner/repo#N:merged` | the state is `MERGED` |
| `pr:owner/repo#N:closed` | the state is `CLOSED` or `MERGED` |
| `pr:owner/repo#N:conflicting` | the pull request is open and `mergeable` is `CONFLICTING` |
| `release:owner/repo@<sha>[:<tag prefix>]` | one of the repo's 20 newest tags (with that prefix) contains the commit |
| `task:[<vault>/]<title>` | the task's `status` is `completed`; without a vault, `--vault` names it |

The free text of `--event` never wakes anything. `register` prints a `hint:` when
it names a pull request and no `--wake-on` was given, and infers nothing: "PR
merged, then a 24 h window" must not wake at the merge.

⚠️ A merged or closed pull request ends every wait on it, whichever state the
park named: no review, conflict or merge follows, so the task wakes and reads what
happened instead of sleeping until its clock.

### The watch record

`wake_on`, `fired_at` and `fired_event` are optional fields of the watch file. A
record without `wake_on` — every record older than the field, and every date-only
or free-text park — is woken by the clock alone. While the watch is armed, the
page's `park_event` is the event text followed by ` [wake-on <event>]`; that value
still names the watch wherever an event key is accepted.

A re-park under a **new** event text without `--wake-on` drops the old event. The
same text keeps it, but an event that has already fired stays **not armed** until
`--wake-on` is passed again; `register` prints which of the two it is.

A register that would change or drop the event another task on the watch is still
waiting for is refused, a re-park included. A peer that joins with an earlier
`--recheck` moves the others' pages along with the watch, except a page whose
`defer_date` was moved on purpose; `register` names each page it left.

A subject's `.sleeping` marker is checked before `defer_date` and an event wake does
not move it, so `/supervisor:defer` leaves none for a task parked with `--wake-on`.

### Where it runs

`EventWakeJob` (`pkg/event_wake.go`) is its own job in the `-keepalive` daemon. It
is not a step of the keep-alive tick, because that tick runs every 15 minutes. It
looks at the store every 15 seconds and at most every 2 minutes runs a probe cycle:

1. **Probe** every armed watch, longest unprobed first. One read answers every
   watch on the same pull request, release or task.
2. **Fire**: move the member pages' `defer_date` and the watch's `recheck_at` to
   now, stamp `fired_at`, lift the rows' `resume-churn` hold. Firing opens nothing.
3. **Resume** through the ordinary due-park procedure over the fired watches only,
   at most three per run, so the terminal, blocker and live-session checks are the
   clock wake's own. A refused open is retried for 10 minutes; after that the
   keep-alive's due scan still has the watch.

### Bounds

| Bound | Value | Constant |
|---|---|---|
| time between two probe cycles | 2 min | `eventWakeProbeInterval` |
| GitHub reads per cycle | 20 (at most 600 an hour) | `eventWakeMaxGitHubReads` |
| one read | 10 s | `eventWakeReadTimeout` |
| one cycle | 45 s | `eventWakeCycleTimeout` |

An event is seen at most 2 min 15 s after it happens plus the cycle's own reads,
and the open follows in the same tick or, when the vault index has not caught up,
15 to 45 seconds later. That stays under 5 minutes while GitHub and the vault index
answer and at most 20 distinct pull requests and releases are armed; each further
20 add 2 minutes.

### What holds the park

Any doubt leaves the park exactly as it was, with one
`job=event-wake action=probe … result=hold reason=…` line:

- the read failed, timed out, was rate-limited or could not be decoded, or the
  watch file is unreadable;
- a member page is `hold`, or no member is left that is not `completed` or
  `aborted`;
- another process is writing the watch;
- a member session carries an operator hold, or its hold cannot be read;
- a page's `defer_date` is no longer the watch's `recheck_at` instant: someone
  moved it on purpose.

One watch has one instant, so one member that must not wake holds the others too.
A `completed` or `aborted` member is passed over and holds nobody. The clock still
wakes them at `recheck_at`.

A daemon killed between moving a page and stamping the watch leaves a page that is
due and a watch that has not fired. Later probes then hold on the moved
`defer_date`, and the task is woken by the clock at `recheck_at`, or earlier by the
flagged tick when its row is flagged.

### Once per occurrence

A watch with `fired_at` is not probed again. Registering the same event again
re-arms it, but `fired_event` remembers the occurrence, so parking a second time on
a pull request that has already merged does not wake for that merge. A new review is
a new occurrence. Once the task is resumed the watch follows the ordinary clock rule
and is re-parked like every other due watch.

## Where the vocabulary comes from

The four class names are `claude-supervisor`'s `parked-wait` vocabulary refined
for this one decision, not replaced. `claude-wrapper closer-verdict`,
`scripts/who-needs-me.py` and `claude-wrapper declared-wait` remain the owners of
that vocabulary, and they are read-only references from this repo. This page
describes what `claude-wrapper` does with the vocabulary and nothing more; it
does not restate their rules, and a change to them is a change in
`claude-supervisor`.
