#!/usr/bin/env python3
"""manager-quiet.py — the zero-runnable-tasks check for ONE manager's subject.

A subject manager whose subject has nothing left to drive keeps paying a full-context
model call every tick until the operator stands it down by hand. Measured 2026-10-15:
two managers (goal `Recurring Operator Gates …`, goal `Drive Rounds Report …`) each
carried a hand-written `<slug>.stopped` marker, both at the 900 s default cadence,
because nothing in the loop could tell "this subject is quiet" from "this tick had no
news". This script is that check.

**It is a COUNTER, not a verdict.** One quiet tick is ordinary — a round may land
between two writes. Only `QUIET_TICKS_TO_STAND_DOWN` consecutive quiet ticks mean the
subject has gone quiet, and the count lives on disk because ticks outlive the process.
⚠️ **A tick is identified by `<slug>.cadence`'s mtime, never by the call** — the count
records which tick it belongs to, so a second read of the same tick is inert:
`<slug>.quiet` in the liveness state dir, beside the `<slug>.cadence` / `<slug>.arms` /
`<slug>.stopped` files `manager-liveness` already owns. Same namespace, same
`slug()` — deliberately, so the two readers cannot disagree about which subject a file
describes.

⚠️ **It fails toward ARMED, never toward stood-down.** A task this check cannot prove
quiet is counted **runnable**, and one runnable task resets the counter to zero. The
asymmetric cost is the whole reason: a manager left armed on a quiet subject wastes a
model call, while a manager stood down on a subject that still had work silently stops
driving it and nothing announces the loss. So every unreadable status, unparseable
date and unresolved blocker is read as *work may remain*.

⚠️ **`clock-bound` is only as mechanical as `defer_date`.** The criterion names three
quiet shapes — `blocked_by` an open task, deferred to a future date, clock-bound — and
the first two are frontmatter reads. The third is not: a body saying "re-measure on
2026-10-22" is prose, and no reader here parses prose into a date. It is therefore
covered only where the author also set `defer_date` (the vault's own convention for
exactly this), and elsewhere it lands in the *runnable* bucket above — the safe
direction. A subject whose clock-bound work is not deferred stays armed, which is a
missed stand-down, not a false one.

**A subject whose page is wake-counted is never offered `sleep-until`.** For some
subjects this check's own remedy is the defect: a goal whose success criterion is advanced
only by the manager's wakes — a soak counted as "≥N wakable ticks" — loses a tick for every
hour slept, because `pane-wake-guard.py` returns `skip:sleeping` for a `SLEEPING` subject
and nothing types into a parked manager. The check therefore reads a marker from the
**subject page** and, when it is set, answers `armed` instead of `sleep-until`.

⚠️ **The marker is `quiet_check_exempt`, and its value IS the reason.** It lives in the
frontmatter of the subject page and is read through the **tracked rows' `goals:`** — never
from the `--subject` argument alone, and never from the tracked set itself: `read_task`
returns `goals` but no criterion (`status` / `phase` / `session(s)` / `progress_hash` /
`met`, with `defer_date` and `blocked_by` derived later by `classify`), so the criterion
the marker protects has no producer on that side. Resolving through the rows is what keeps
the
exemption attached to the tree this manager actually drives — a subject with no tracked
rows has nothing to exempt, and a row cross-listed to an unrelated goal does not lend that
goal's marker. The value is echoed verbatim on an `Exempt:` line, so the line names the
protected criterion by construction rather than by convention.

⚠️ **It blocks `sleep-until` only, never `stood-down`.** The two verdicts answer different
questions: a sleep is "every quiet row waits on a clock", where a wake would have mattered;
a stand-down is "no row advances without a human", where no wake helps. Exempting the
second would keep a genuinely finished subject paying a full-context tick every interval —
the cost this check exists to remove.

**Quiet shapes**, each read from frontmatter or the blocker resolver, never inferred:

  * `status` in `completed` / `aborted`  -> TERMINAL, excluded from the set entirely
  * `status` in `backlog` / `hold`       -> not surfaced; the manager drives none
  * `phase` is `todo`                    -> waiting-approval; the operator's boundary
  * `defer_date` on a future date        -> deferred
  * `blocked_by` with an unmet entry     -> blocked (`blocked_by_verdict`, reused)
  * anything else                        -> RUNNABLE

⚠️ **`status: next` is RUNNABLE, and that is deliberate.** `vault-cli task approve`
writes `phase: todo -> planning` and leaves `status` at `next` — "the row stays queued,
not owned" (commit `1804f59`, 2026-10-09). Counting `next` quiet here made a subject
full of approved rows read as *empty* to the stand-down counter: two ticks later the
manager retired itself and drove none of them, which is the loss this script exists to
prevent. The approval boundary is `phase: todo`, not `status: next`, because `phase` is
the field `approve` actually moves. This mirrors `sweep-gate.py`'s `_classify`, whose
ready-to-start arm is `status == "next" or (in_progress and phase == "planning")` — the
runbook's rule is that the two renderers must agree, and this file was the third copy
that did not.

The readers are `claude-wrapper manager-predispatch`'s, reached through the Python client
`predispatch-api.py` rather than re-implemented: `split_frontmatter`, `fm_scalar`,
`blocked_by_verdict`, `resolve_tracked`. A second
copy of "what is a task" is how the sweep, the gate and this check would come to
disagree about a row.

**Usage**

    manager-quiet.py --subject "<goal or topic>" --vault <path> [--today YYYY-MM-DD]
    manager-quiet.py --subject "<goal or topic>" --vault <path> --reset

**Output contract** — one line on stdout, `<verdict>` TAB `<n_runnable>` TAB `<n_quiet>`
TAB `<consecutive_quiet>`, where `<verdict>` is `armed`, `sleep-until`, `self-close` or
`stood-down`.
`armed` means the caller must leave the loop alone. `stood-down` means
`QUIET_TICKS_TO_STAND_DOWN` consecutive quiet ticks were reached and the caller may
disarm. `sleep-until` means the same threshold was reached but **every** quiet row is
quiet for a future `defer_date`, so the subject is waiting on a clock rather than
finished: the caller arms a wakeup at the trigger instead of disarming, and a second line
on stdout names that instant (`Sleep until <instant>`). When the subject page carries
`quiet_check_exempt`, a further line beginning `Exempt:` names the key and the reason it
holds — printed LAST, after any action line, so the action line stays the second line this
contract and `commands/steps/round-quiet.md` both name. On the date-gated shape the verdict
is `armed`, never `sleep-until`; the exemption does not reach `stood-down`, which still
prints its own action line. An unreadable
subject exits 2 with a reason on stderr and **writes nothing** — a failed read must not
advance a counter toward a stand-down.
"""
import argparse
import importlib.util
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


#: `defer_date` is an instant, not a date. It lives in Go now; this reaches it
#: through `claude-wrapper defer-date`.
defer_date = _load("leaf_port", "leaf-port.py")

QUIET_TICKS_TO_STAND_DOWN = 2

STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "sweep-gate",
    )
)

TERMINAL_STATUSES = frozenset({"completed", "aborted"})
# Not surfaced: the manager drives none of these, so they are quiet rather than runnable.
# `backlog` is someday and `hold` is paused with no resume date — the vault's own Task
# Status Semantics.
#
# ⚠️ **`next` is NOT in this set.** `vault-cli task approve` writes `phase: todo ->
# planning` and deliberately leaves `status` at `next` ("the row stays queued, not
# owned"), so an approved, never-started row carries `status: next`. Counting it quiet
# here made a subject full of approved rows read as empty, and the stand-down counter
# then retired the manager that had just approved them. The approval boundary moved to
# `UNAPPROVED_PHASE` below, which is the field `approve` actually writes.
UNSURFACED_STATUSES = frozenset({"backlog", "hold"})

# The operator's approval boundary, mirroring `sweep-gate.py`'s `_classify`: a row at
# `phase: todo` is waiting on a human by construction — agents file there and stop, and
# the operator's `todo -> planning` flip IS the approval. It must read quiet even though
# it now carries `status: next`, which the set above no longer covers.
UNAPPROVED_PHASE = "todo"

#: The subject-page marker that keeps a wake-counted subject off `sleep-until`. Its value
#: is the reason, echoed verbatim on the `Exempt:` line — see the module docstring.
EXEMPT_KEY = "quiet_check_exempt"

#: The two folders `resolve_subject` reads. Repeated here so the marker's page lookup
#: agrees with that resolution rather than inventing a third convention.
SUBJECT_DIRNAMES = ("24 Goals", "23 Topics")

EXIT_OK = 0
EXIT_UNREADABLE = 2

_PREDISPATCH = None


def load_predispatch():
    """The Go `manager-predispatch --api` client, loaded by path and memoized.

    Its filename is hyphenated, so it is not importable as a module name — the same
    reason `scripts/tests/*` load these by `spec_from_file_location`. Importing runs
    only module-level constants; every reader this uses is a pure function.

    ⚠️ **The memo is load-bearing, not a micro-optimization.** `exec_module` re-executes
    the module body on every call — unlike a normal `import`, which caches in
    `sys.modules` — and `classify` calls this **once per tracked task**, so an
    unmemoized loader re-parsed the client once per row per tick. It also
    reset that module's own module-level state on every call, so two readers within one
    tick could in principle observe different constants.
    """
    global _PREDISPATCH
    if _PREDISPATCH is None:
        spec = importlib.util.spec_from_file_location(
            "predispatch_api", os.path.join(HERE, "predispatch-api.py")
        )
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _PREDISPATCH = mod
    return _PREDISPATCH


def slug(subject: str) -> str:
    """Same slug as `manager-liveness`, `sweep-gate.py` and `stop-probe.py`.

    ⚠️ **Duplicated on purpose, and pinned by a test.** The four files must agree or a
    stand-down would be recorded against a slug nothing else reads; they live in
    different plugins' namespaces, so a shared import is not available. The test
    asserts this function and `manager-liveness`'s produce the same value for the
    same input.
    """
    return re.sub(r"[^a-z0-9]+", "-", subject.lower()).strip("-")


def quiet_path(s: str, state_dir: str | None = None) -> str:
    return os.path.join(state_dir or STATE_DIR, f"{s}.quiet")


def cadence_path(s: str, state_dir: str | None = None) -> str:
    return os.path.join(state_dir or STATE_DIR, f"{s}.cadence")


def tick_key(s: str, state_dir: str | None = None) -> int | None:
    """The identity of the CURRENT tick: the mtime of `<slug>.cadence`.

    The manager arms at the head of every round, so that file's mtime marks the tick a
    call belongs to — which is what makes a second read of the same tick recognisable.
    `None` when there is no cadence file: a subject with no loop has no tick to be
    counted against, and the caller falls back rather than inventing one.
    """
    try:
        return int(os.path.getmtime(cadence_path(s, state_dir)))
    except OSError:
        return None


def read_quiet_state(s: str, state_dir: str | None = None) -> tuple:
    """`(count, tick)` for one subject; `(0, None)` when absent or unreadable.

    Unreadable reads as 0, never as a large number: a corrupt counter must restart the
    count, not hand the caller a stand-down it did not earn. A bare integer is the
    pre-tick-key format and reads as `tick = None`, so a counter written by an older
    version still counts — it simply cannot tell a re-read from a new tick.
    """
    try:
        with open(quiet_path(s, state_dir), encoding="utf-8") as fh:
            raw = fh.read().strip()
    except OSError:
        return 0, None
    try:
        return max(0, int(raw)), None
    except ValueError:
        pass
    try:
        d = json.loads(raw)
        return max(0, int(d["count"])), int(d["tick"])
    except (ValueError, KeyError, TypeError):
        return 0, None


def read_quiet_count(s: str, state_dir: str | None = None) -> int:
    """The persisted consecutive-quiet-tick count; 0 when absent or unreadable."""
    return read_quiet_state(s, state_dir)[0]


def write_quiet_state(s: str, n: int, tick: int, state_dir: str | None = None) -> None:
    p = quiet_path(s, state_dir)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    tmp = p + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        fh.write(json.dumps({"tick": int(tick), "count": int(n)}) + "\n")
    os.replace(tmp, p)


def write_quiet_count(s: str, n: int, state_dir: str | None = None) -> None:
    write_quiet_state(s, n, 0, state_dir)


def _date_key(value):
    """The instant a `defer_date` names, or None — `defer-date.py` is the one parser.

    ⚠️ **Both spellings reach here.** The vault normalizes an *unquoted* date scalar to
    RFC3339 (`2026-10-22T00:00:00Z`) and keeps the date-only form only when quoted, and
    a full timestamp carries a time of day — all three are read as the same kind of
    thing, an aware datetime, so the comparison below is against an instant rather than
    a date string.
    """
    parsed, _ = defer_date.parse_defer_date(value)
    return parsed


def _date_text(value) -> str:
    """The form a reader is shown: `YYYY-MM-DD`, or ISO 8601 when a time is set."""
    return defer_date.display(value)


def classify(fm: str, tasks_dir: str, index, today_key) -> dict:
    """`{"kind", "defer", "blocked", "unapproved"}` for one task's frontmatter.

    `kind` is `terminal` | `quiet` | `runnable`. `defer` carries the row's future
    `defer_date` when it has one, and `blocked` its unmet blocker names — both exist so
    the reopen trigger can be named from the **same read that decided the verdict**,
    rather than re-derived later from a second one that could disagree.

    `unapproved` is True for a row sitting at `phase: todo`. It is carried **separately
    from `defer`** because the two answer different questions: `defer` says a date will
    reopen the row, `unapproved` says a human must approve it. A row can be both, and
    `verdict_for()` must still stand the subject down for the approval half while
    `reopen_trigger()` names the date — an approval is not something a clock delivers.

    ⚠️ **Every branch below reads a field; none infers.** An absent or unparseable
    value falls through to `runnable` — see the module docstring on failing toward
    armed.
    """
    pd = load_predispatch()
    status = (pd.fm_scalar(fm, "status") or "").strip().lower()
    if status in TERMINAL_STATUSES:
        return {"kind": "terminal", "defer": None, "blocked": [], "unapproved": False}
    if status in UNSURFACED_STATUSES:
        return {"kind": "quiet", "defer": None, "blocked": [], "unapproved": False}
    phase = (pd.fm_scalar(fm, "phase") or "").strip().lower()
    unapproved = phase == UNAPPROVED_PHASE
    raw_due = pd.fm_scalar(fm, "defer_date")
    state, detail = defer_date.defer_state(raw_due, today_key)
    if state == "invalid":
        # Fail toward ARMED, as this module has always documented: a defer this check
        # cannot read is not one it can rule the row out on, so the row stays runnable —
        # and the reason is said rather than swallowed, so the garbage is still visible.
        print(f"manager-quiet: {detail} — not counted as a defer", file=sys.stderr)
    # ⚠️ The deferred read sits ABOVE the unapproved-phase read, and that order is
    # load-bearing: a `phase: todo` row with a future `defer_date` is quiet for TWO
    # reasons, and returning on the phase alone drops the date the stand-down line needs.
    # Measured 2026-11-07: the only quiet row carried `defer_date: "2026-11-14"` and the
    # line read `reopen on no named trigger` — the one case `round-quiet.md` says a
    # reader cannot act on. Only a FUTURE date is named here; a due or absent one still
    # falls through to the phase branch, so an unapproved row never becomes runnable.
    if state == "deferred":
        return {
            "kind": "quiet",
            "defer": _date_text(raw_due),
            "blocked": [],
            "unapproved": unapproved,
        }
    if unapproved:
        return {"kind": "quiet", "defer": None, "blocked": [], "unapproved": True}
    verdict = pd.blocked_by_verdict(fm, tasks_dir, index)
    if verdict["blocked"]:
        return {
            "kind": "quiet",
            "defer": None,
            "blocked": list(verdict["unmet"]),
            "unapproved": False,
        }
    return {"kind": "runnable", "defer": None, "blocked": [], "unapproved": False}


def _subject_page(vault: str, name: str) -> str | None:
    """The page for one member name, in the folders `resolve_subject` reads."""
    for dirname in SUBJECT_DIRNAMES:
        path = os.path.join(vault, dirname, f"{name}.md")
        if os.path.exists(path):
            return path
    return None


def exemption(vault: str, members: list, tracked: list) -> dict:
    """`{"reason", "pages"}` — the wake-counted marker on this subject's own pages.

    Resolved through the **tracked rows' `goals:`** rather than from the subject name.
    A task row carries only `status` / `phase` / `defer_date` / `blocked_by`, so the
    criterion this marker protects has no producer on the tracked side; the page is where
    it lives. Intersecting with `members` keeps the read on the subject's own pages — a
    row cross-listed to an unrelated goal must not lend that goal's marker to a subject
    that does not own it.

    ⚠️ **An unreadable or absent page is NOT an exemption.** The marker is an opt-in
    exception, so its absence is the default. This module's fail-toward-ARMED rule governs
    task rows — an unreadable row counts as runnable — and it does not turn a missing
    exception into a granted one.
    """
    pd = load_predispatch()
    named = {g for task in tracked for g in (task.get("goals") or [])}
    reasons, pages = [], []
    for name in sorted(named & set(members)):
        path = _subject_page(vault, name)
        if path is None:
            continue
        try:
            with open(path, encoding="utf-8", errors="replace") as fh:
                fm = pd.split_frontmatter(fh.read())
        except OSError:
            continue
        reason = (pd.fm_scalar(fm or "", EXEMPT_KEY) or "").strip().strip("'\"")
        if reason:
            reasons.append(reason)
            pages.append(name)
    return {"reason": reasons[0] if reasons else "", "pages": pages}


def survey(vault: str, members: list, today_key) -> dict:
    """`{"runnable", "quiet", "terminal", "defer", "blocked", "unapproved", "exempt"}`.

    The task set is `claude-wrapper manager-predispatch`'s `resolve_tracked` — a member may be a
    goal (admits tasks whose `goals:` name it) or a task named directly — so this check
    and the sweep see the same rows. `defer` and `blocked` are keyed by task name and
    carry only the rows that are quiet *for that reason*; `unapproved` lists the quiet
    rows sitting at `phase: todo`, whose reopening needs an approval rather than a date.
    `exempt` is the subject page's `quiet_check_exempt` marker, resolved from the same
    tracked set — see `exemption()`.
    """
    pd = load_predispatch()
    tasks_dir = os.path.join(vault, pd.TASKS_DIRNAME)
    index = pd.task_index(tasks_dir)
    tracked = pd.resolve_tracked(vault, members)
    out = {"runnable": [], "quiet": [], "terminal": [], "defer": {}, "blocked": {},
           "unapproved": [], "exempt": exemption(vault, members, tracked)}
    for task in tracked:
        path = os.path.join(tasks_dir, task["name"] + ".md")
        try:
            with open(path, encoding="utf-8", errors="replace") as fh:
                fm = pd.split_frontmatter(fh.read())
        except OSError:
            # An unreadable row is work this check cannot rule out -> runnable.
            out["runnable"].append(task["name"])
            continue
        verdict = classify(fm or "", tasks_dir, index, today_key)
        out[verdict["kind"]].append(task["name"])
        if verdict["defer"]:
            out["defer"][task["name"]] = verdict["defer"]
        if verdict["blocked"]:
            out["blocked"][task["name"]] = verdict["blocked"]
        if verdict["unapproved"]:
            out["unapproved"].append(task["name"])
    return out


def _defer_instant(text):
    """Sort key for a rendered `defer_date` — the instant it names, never the string."""
    parsed, _ = defer_date.parse_defer_date(text)
    # `parsed` alone: the caller already filters falsy values, and falling back to "now"
    # here would sort an unreadable defer as the EARLIEST, naming the wrong trigger.
    return parsed


def reopen_trigger(seen: dict) -> str:
    """What would make this subject live again — the line SC3 requires.

    The **earliest** future `defer_date` when any quiet row carries one, because that is
    the first date the subject can change on its own; otherwise the blocking task names;
    otherwise an explicit `no named trigger`. ⚠️ **The no-trigger case says so in words
    rather than returning `""`** — an empty tail would satisfy SC3's literal probe while
    naming nothing, and a reader cannot tell "no trigger exists" from "the trigger
    failed to compute".
    """
    # Sorted by the INSTANT, not by the rendered string: two rows in different UTC
    # offsets sort by their digits otherwise, naming the wrong "earliest".
    dates = sorted((d for d in seen["defer"].values() if d), key=_defer_instant)
    if dates:
        return dates[0]
    if seen["blocked"]:
        # The BLOCKERS, never the blocked rows: the subject reopens when a blocker
        # completes, so naming the row that is waiting would name the wrong end of the
        # edge — and a reader acting on it would go and look at a task that is fine.
        names = sorted({b for blockers in seen["blocked"].values() for b in blockers})
        return "blocked by " + ", ".join(names)
    return "no named trigger"


def verdict_for(seen: dict, count: int) -> str:
    """`armed` | `sleep-until` | `stood-down` for one surveyed subject.

    ⚠️ **A date-gated subject SLEEPS; it does not stand down.** When every quiet row is
    quiet *because* it carries a future `defer_date`, the subject is not finished and not
    blocked — it is waiting on a date it already knows, and standing it down puts a human
    in the loop every morning to re-arm it. `sleep-until` is that third verdict; the
    caller arms a wakeup at `trigger` instead of disarming.

    The test is set equality, not a count: `seen["quiet"]` is every quiet row and
    `seen["defer"]` the subset quiet for a future defer, so equality means **every** quiet
    row carries one. A subject with even one row quiet for another reason — `backlog`,
    `hold`, `phase: todo`, or an unmet `blocked_by` — fails it and still stands down: a
    blocker reopens on a human's action, not on a clock, and auto-reopening that is out
    of scope.

    ⚠️ **`unapproved` is the explicit form of the `phase: todo` half**, and it is a
    separate field precisely because such a row now ALSO carries its `defer_date` into
    `seen["defer"]` (so the stand-down line can name it). Without this check the date
    alone would flip an unapproved row into `sleep-until` — sleeping past an approval
    nobody has given. The row's date is named by `reopen_trigger()`; the verdict still
    stands the subject down.

    ⚠️ **`exempt` turns the date-gated branch into `armed`, and only that branch.** A
    subject whose page carries `quiet_check_exempt` is one whose criterion is advanced by
    its own wakes, so a sleep suppresses the very thing it is counted on. The exemption is
    a resolved input, never a vault read here — `survey()` resolves it once, so this stays
    a pure function of `(seen, count)`.

    ⚠️ **The runnable guard is not redundant.** A runnable row resets `count` to 0 before
    this is called, so the two conditions cannot both hold today — but this module's whole
    invariant is failing toward ARMED, and a future change to the counter must not be able
    to turn a subject with live work into a sleeping one.
    """
    if count < QUIET_TICKS_TO_STAND_DOWN:
        return "armed"
    if seen["runnable"]:
        return "armed"
    if (
        seen["quiet"]
        and set(seen["quiet"]) == set(seen["defer"])
        and not seen["unapproved"]
    ):
        # The wake-counted exemption: this subject is quiet on a clock, which is exactly
        # the shape `sleep-until` would answer — but its criterion advances only through
        # wakes, and `pane-wake-guard.py` skips a `SLEEPING` subject. Staying armed is the
        # whole point of the marker; the module docstring states why it stops here and
        # does not also block `stood-down`.
        if (seen.get("exempt") or {}).get("reason"):
            return "armed"
        return "sleep-until"
    # Every tracked task is TERMINAL (done) — no runnable row, no quiet-but-blocked /
    # unapproved / deferred row — and no worker of this session is live: the manager has
    # nothing left to drive and no worker to answer for, so it closes ITSELF rather than
    # standing down and lingering. A live worker keeps the loop ARMED (wait for it); an
    # unreadable count keeps it ARMED too (fail toward armed, never toward a close).
    if not seen["runnable"] and not seen["quiet"] and seen.get("terminal"):
        live = seen.get("live_workers")
        if live is None:
            # Cannot confirm the worker count (no session id, or an unreadable ledger):
            # keep the existing STAND-DOWN (a marker, the session stays alive), never a
            # close — a close on an unconfirmed count is the one direction that orphans.
            return "stood-down"
        if live:
            return "armed"
        return "self-close"
    return "stood-down"


def _live_workers_of_this_session():
    """Live workers this session spawned, or None when the count is unreadable.

    Reuses `close-worker.py`'s join (the same one the close guard uses) so the round-tail
    and the guard cannot disagree about what "a live worker" is. `None` on an unreadable
    ledger or a caller with no session id — the verdict treats both as ARMED, never a
    close.
    """
    sid = (
        os.environ.get("CLAUDE_CODE_SESSION_ID")
        or os.environ.get("CLAUDE_SESSION_ID")
        or ""
    ).strip()
    if not sid:
        return None
    try:
        children = _load("close_worker", "close-worker.py").read_live_spawned_workers(sid)
    except Exception:
        return None
    return None if children is None else len(children)


def tick(subject: str, vault: str, today_key, state_dir: str | None = None,
         record: bool = True) -> dict:
    """Record one tick and return the verdict. This is the whole rule.

    A runnable task resets the counter to 0 — the reset is what makes the count
    *consecutive*, and a counter that only ever incremented would stand a subject down
    two ticks after its last quiet one, however much work arrived in between.

    **A tick is identified by `<slug>.cadence`'s mtime, not by the call.** A manager
    that reads its subject twice in one tick must not count two ticks: see the counter
    block below.

    ⚠️ **`record=False` answers the same question WITHOUT writing**, reporting the STORED
    count. A caller that is only reading — the wake's `read_blocked_reason` — must not
    advance the stand-down counter: every wake tick would otherwise be an extra quiet tick
    for every subject it looked at, and enough of them would stand a live manager down.
    That is the silent-loss direction this module's docstring calls out.
    """
    pd = load_predispatch()
    bad_vault = pd.vault_root_error(vault)
    if bad_vault:
        return {"error": bad_vault}
    try:
        # `resolve_subject` returns `(branch, members)` and RAISES on both-match and
        # no-match — never a silent preference, which is the failure both commands'
        # resolution section exists to prevent. A refusal here must not touch the
        # counter, so it is caught before any write.
        _branch, members = pd.resolve_subject(vault, subject)
    except ValueError as exc:
        return {"error": str(exc)}
    s = slug(subject)
    seen = survey(vault, members, today_key)
    seen["live_workers"] = _live_workers_of_this_session()
    prior, prior_tick = read_quiet_state(s, state_dir)
    key = tick_key(s, state_dir)
    if seen["runnable"]:
        count = 0
    elif key is not None and key == prior_tick:
        # A SECOND read of the SAME tick. The count already reflects this tick, so this
        # read is INERT — never an extra tick. Counting invocations instead of ticks
        # stands a subject down EARLY, and early is the one direction that loses work
        # silently: the rule's whole asymmetry is that a manager left armed costs a model
        # call, while one stood down on live work stops driving it and nothing announces
        # the loss. Found 2026-10-16 by a goal manager that read its subject twice in one
        # tick and watched the counter go 1 -> 2 -> 3.
        count = prior
    else:
        count = prior + 1
    if record:
        write_quiet_state(s, count, key if key is not None else (prior_tick or 0), state_dir)
    else:
        # A read-only caller reports the STORED count and writes nothing.
        count = prior
    return {
        "subject": subject,
        "slug": s,
        "runnable": seen["runnable"],
        "quiet": seen["quiet"],
        "terminal": seen["terminal"],
        "consecutive_quiet": count,
        "verdict": verdict_for(seen, count),
        "trigger": reopen_trigger(seen),
        "exempt": seen["exempt"],
    }


def main(argv: list) -> int:
    ap = argparse.ArgumentParser(description="Zero-runnable-tasks check for one subject.")
    ap.add_argument("--subject", required=True)
    ap.add_argument("--vault", required=True)
    ap.add_argument("--today", help="YYYY-MM-DD or a full datetime; defaults to now")
    ap.add_argument("--state-dir", default=None)
    ap.add_argument("--read-only", action="store_true",
                    help="report the verdict without recording a tick or moving the "
                         "counter — for callers that only read (the wake)")
    ap.add_argument("--reset", action="store_true", help="clear the counter and exit")
    a = ap.parse_args(argv)

    if a.reset:
        write_quiet_count(slug(a.subject), 0, a.state_dir)
        return EXIT_OK

    # Default to the CURRENT INSTANT: local midnight would keep a row quiet until the
    # next day even after its defer time passed.
    today_key = _date_key(a.today) if a.today else defer_date.as_now()
    if today_key is None:
        # A bad --today must REFUSE, never fall through as "now": that would read future
        # defers as quiet and stand the manager down, the opposite of this module's
        # fail-toward-armed invariant. `next-focus.py` and `open-queue.py` refuse too.
        print(f"manager-quiet: REFUSED — bad --today: {a.today}", file=sys.stderr)
        return EXIT_UNREADABLE
    result = tick(a.subject, a.vault, today_key, a.state_dir, record=not a.read_only)
    if result.get("error"):
        print(result["error"], file=sys.stderr)
        return EXIT_UNREADABLE
    print(
        f"{result['verdict']}\t{len(result['runnable'])}\t"
        f"{len(result['quiet'])}\t{result['consecutive_quiet']}"
    )
    exempt = result.get("exempt") or {}
    if result["verdict"] == "sleep-until":
        # The wake instant comes from the SAME read that produced the verdict — a caller
        # that recomputed it could arm the wakeup for a different date than the one the
        # sleep was decided on.
        print(f"Sleep until {result['trigger']}")
    if result["verdict"] == "stood-down":
        # SC3's line. Emitted HERE rather than by the caller so the trigger and the
        # verdict come from one read of the tree — a step that recomputed the trigger
        # could name a different date than the one the stand-down was decided on.
        print(f"Stood down: zero runnable tasks; reopen on {result['trigger']}")
    if result["verdict"] == "self-close":
        # The wait-then-close arm: every task terminal and no live worker. The step closes
        # this session with `close-worker.py --self` AFTER `manager-receipt --finish`.
        print("Self-close: every task terminal, no live workers — close this session (close-worker.py --self)")
    if exempt.get("reason"):
        # LAST, never between the verdict and the action line: `commands/steps/round-quiet.md`
        # calls the second line the action line and tells the round to print it verbatim, so
        # an `Exempt:` line printed earlier would displace the stand-down report in the
        # exempt+stood-down case. Echoed verbatim from the marker's own value, so the line
        # names the protected criterion by construction rather than by convention.
        print(f"Exempt: {EXEMPT_KEY} — {exempt['reason']}")
    if result["runnable"]:
        # The reason a subject is still armed is the row that kept it armed; a bare
        # count would send a reader looking for which task it was.
        print("runnable: " + ", ".join(result["runnable"]), file=sys.stderr)
    return EXIT_OK


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
