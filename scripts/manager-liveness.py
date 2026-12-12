#!/usr/bin/env python3
"""Model-free liveness for manager loops: tell a lapsed manager apart from a stopped one.

A manager loop is one-shot per re-arm (`ScheduleWakeup`), so a missed re-arm (after
`/compact`, a crash, or a tick that ends without re-arming) stops the loop with no
signal. Nothing a peer session can probe (`ListAgents`, sockets, `ps`, transcript
mtime) tells a lapsed manager from a healthy one between ticks, so the manager leaves
evidence on disk itself. This script writes that evidence and checks it.

Five verbs, one file each, all in the sweep-gate state dir. **`<slug>` carries the
branch — `goal--<base>`, `topic--<base>` or `fleet--<base>`** — because a topic and a goal may share a
name, and a flat slug let one subject's cadence record overwrite the other's:



  --arm   --subject T --branch B --interval S [--resume]
                                  <slug>.cadence = "<S>\\n" and an epoch appended to
                                    <slug>.arms; clears <slug>.sleeping and CONSUMES
                                    <slug>.reset. Run by the
                                    manager at EVERY re-arm, so the cadence file's mtime
                                    marks the last re-arm that actually happened and
                                    <slug>.arms is the history the limit is measured
                                    against. The interval is recorded, never assumed:
                                    managers change it at runtime (a 20-min idle tick
                                    was set 2026-09-22), so a fixed limit false-positives.
                                    ⚠️ **It NEVER clears <slug>.stopped.** An arm is a
                                    READING — every round takes one — so an arm that
                                    cleared the marker made measuring a stand-down the act
                                    that erased it: measured 2026-11-07, a manager stood
                                    down at 12:13 took its 12:51 round's reading, the
                                    marker vanished, the Fleet Manager read STALE and
                                    restarted a session that had deliberately stopped.
                                    Only --resume resumes.
  --arm --resume                    ALSO clears <slug>.stopped. This is the arm that
                                    resumes a stood-down subject; the topic and fleet
                                    loop-start arms (`commands/topic-loop.md` step 3,
                                    `commands/fleet-loop.md`) pass it. The goal tier's
                                    step 3 arms plainly and clears with
                                    `--clear-standdown`, so the documented
                                    `Restart: /supervisor:goal-loop "<subject>"` still
                                    comes back. A plain --arm (a round's liveness
                                    reading) must never pass it. `--clear-standdown` is
                                    the other verb that clears the marker, and it arms
                                    nothing.
  --clear-standdown --subject T    <slug>.stopped removed, nothing else written. The
                                    explicit reopen: unlike `--arm --resume` it records
                                    no liveness beat, starts no cadence sample and
                                    consumes no reset epoch, so a reopen that is not
                                    starting a loop stays distinguishable from one that
                                    is. Idempotent — a subject with no marker exits 0.
  --stop  --subject T --branch B   <slug>.stopped + <slug>.reset. Run by `/supervisor:stop`,
                                    so a deliberately stood-down manager is not reported
                                    as a lapse. `.reset` is the epoch an arm consumes to
                                    start a NEW cadence sample: the outage gap is not
                                    cadence and cannot be filtered at read time, which is
                                    why the reset is its own file rather than something
                                    inferred from the marker the arm must now preserve.
                                    ⚠️ `is_subject_stopped()` is the ONE reader of that
                                    marker, imported by `open-queue.py` and
                                    `adopt-orphans.py`; the manager tier reads it through
                                    `--state` / `--check`, which classify STOPPED.
  --sleep --subject T --branch B --until ISO
                                  <slug>.sleeping = the ISO instant. A date-gated
                                    subject whose remaining work is all future
                                    `defer_date`s does not re-arm until that instant, so
                                    its cadence file ages past the stale limit BY DESIGN.
                                    While the instant is in the future the subject reads
                                    SLEEPING, never STALE; once it has PASSED the marker
                                    stops suppressing anything and the normal age
                                    arithmetic runs, so a manager that failed to wake
                                    still reads STALE. The next --arm clears it.
                                    ⚠️ Distinct from --stop: a stop says "nothing left to
                                    drive" and needs a human; a sleep says "nothing can
                                    happen before this instant" and expires by itself.
  --check                          every <slug>.cadence -> OK / STALE / STOPPED.
                                    STALE = no marker AND age > PERIOD + SLACK,
                                    where PERIOD is the p90 of the manager's observed
                                    arm-to-arm gaps capped at 2.5x their median (>=3
                                    gaps), falling back to the reported interval until
                                    that history exists. The p90 absorbs an ordinary
                                    slow tick; the cap stops one historic stop from
                                    inflating the limit for ever.
                                    A CONDITIONAL FLOOR applies while the window still
                                    holds a gap armed under a shorter interval: the
                                    period is then floored at the declared one, so a
                                    manager that LENGTHENS its interval is not reported
                                    on its first healthy tick at the new cadence. It
                                    switches off once a completed gap at the declared
                                    interval comes in under half of it — the DISPROOF
                                    that the manager really ticks at a shorter cadence
                                    (goal--deploy-and-merge-gates declares 3600 and
                                    ticks at ~900; a bare floor would hide its lapse).
                                    A re-arm after a stand-down resets the history,
                                    so an outage gap never counts as cadence.
                                    A STOPPED subject (a `.stopped` marker) is reported
                                    once its marker is older than 2 x its own observed
                                    period, as `STOPPED <slug> ... age=<s>`, and
                                    re-emitted with `retry=1` until delivered — so a
                                    deliberate stand-down is visible to the notification
                                    path, not only to `--state`. A stand-down is not a
                                    lapse: it keeps its own token and is never counted
                                    as one.
                                    Prints one line per subject that TURNED stale (or
                                    recovered) since the last check; exits 10 if any
                                    turned stale, else 0.
                                    ⚠️ A lapse is re-emitted on EVERY poll until a
                                    delivery is ACKED (`--delivered`), because the
                                    transport that carries the report is a network call
                                    that fails routinely — measured 2026-11-07: 43
                                    failed sends in one ledger, none retried. Marking
                                    the lapse reported at detection time made the next
                                    poll silent, so a send that died left nothing behind
                                    and the operator never learned the manager had
                                    lapsed. The set of owed reports lives in
                                    liveness-pending.json; the delivered set lives in
                                    liveness-notified.json and is written ONLY by the
                                    ack. One lapse still notifies once, not on every
                                    poll — "once" now means once *delivered*, not once
                                    *detected*.
                                    ⚠️ This verb measures ROUND CADENCE. A subject that is
                                    armed and gate-watched but has produced neither a round
                                    nor any work reads `IDLE`, not `OK`; `--check` does not
                                    report it (it is not stale), but `--state` answers it.
                                    See the WORK SIGNAL paragraph under `--state`.
  --stood-down-past MINUTES        every subject whose <slug>.stopped marker is older
                                    than MINUTES, as `<age-seconds>\t<slug>`, oldest
                                    first. The selection half of the stood-down-manager
                                    close: `--stop` writes that marker and `--arm`
                                    clears it, so the path and the timestamp format
                                    have one owner and a caller never re-derives them.
                                    ⚠️ The marker outlives the session it describes —
                                    measured 2026-11-09: 83 markers, 41 on pages still
                                    holding a `claude_session_id`, only 2 of them LIVE —
                                    so the caller must still join this to session
                                    liveness and to the page before acting.
                                    ⚠️ SLEEPING cannot appear: a sleep writes
                                    <slug>.sleeping, so a date-gated manager is excluded
                                    structurally rather than by a filter a caller must
                                    remember. Exit 0 whenever the scan completed (an
                                    empty list is a real answer); exit 2 when the state
                                    dir cannot be read, never 0 on a failed scan.
  --delivered SLUG                 ACK a lapse: move SLUG from the owed set to the
                                    delivered set. Called by the sender after the
                                    transport returns success. Carries the CROSSING
                                    time, not the ack time, so a manager that re-armed
                                    while the report was owed still starts a NEW lapse
                                    on its next STALE. Idempotent: a slug that is not
                                    owed prints `not-pending` and exits 0.
  --failed SLUG --error TEXT       Record one failed delivery attempt against SLUG
                                    (attempt count + the transport error), so the
                                    durable record names why it could not be sent. The
                                    entry stays owed, which is what makes the next poll
                                    re-attempt it.
  --state --subject T --branch B   ONE subject's state, as `<STATE>\t<slug>\t<detail>`.
                                    **WORK SIGNAL — the record carries two readings, not
                                    one.** `age` is the ROUND cadence (the age of
                                    `<slug>.cadence`, refreshed only by `--arm`). The detail
                                    also carries `work=<seconds>s`: the age of the
                                    manager's own transcript, resolved from the session id
                                    `--arm` records in `<slug>.session`
                                    (`~/.claude/projects/*/<session-id>.jsonl`), which
                                    Claude Code appends to on every turn — so it moves on
                                    ANY work, round or not. `work=none` means the signal
                                    cannot be read (no session marker, or no transcript),
                                    never "idle". The two readings are what separate a
                                    manager WORKING WITHOUT A ROUND (cadence old, work
                                    fresh) from one ARMED WITHOUT WORKING (both old).
                                    `IDLE` is the eighth state: no round and no work within
                                    the limit, but the gate is alive and watching this
                                    goal, so the manager will be woken — armed and watched,
                                    producing nothing, and NOT lapsed. It is the reading
                                    that replaces the old gate-driven `OK`, which certified
                                    a slot on a tick alone. A `topic--` / `fleet--` /
                                    `task--` subject with no round and no work is `STALE`
                                    (those tiers arm their own cadence).
                                    `SLEEPING` is a fifth state: a future `.sleeping`
                                    instant, which suppresses the STALE report a frozen
                                    cadence file would otherwise produce.
                                    `--check` now reports a stood-down subject too (past
                                    two of its own observed periods), but `--state`
                                    remains the verb that answers a stand-down ON DEMAND:
                                    it returns STOPPED immediately, without waiting for
                                    the bound. A reader that must tell a stood-down
                                    manager from a lapsed one asks about the subject
                                    directly, which is what this verb is for.
                                    Exits 0 for every state: the state IS the answer,
                                    and a non-zero exit would make a stood-down manager
                                    read as a failure to every `if` that wraps it.
                                    `WRONG-BRANCH` is a seventh state: no record on the
                                    probed branch but one on another, detail `record is
                                    on branch <b>` -- a probe that names the wrong tier,
                                    not a subject nothing armed.
                                    ⚠️ **Exits 3 with nothing on stdout** when the subject
                                    resolves neither a record under any branch nor a page
                                    under --vault (`24 Goals/` / `23 Goals/` / `23 Topics/`,
                                    exact name, any case): an abbreviated or mistyped name,
                                    which is not a fact about the fleet and must never read
                                    as `UNARMED` -- acting on that arms a live loop or
                                    reverses a stand-down (measured 2026-11-07: five arm
                                    instructions to managers that needed none). `--branch
                                    fleet` is exempt: the fleet manager has no page by
                                    design, so a missing fleet record is still `UNARMED`.
                                    ⚠️ `UNARMED` means NO record exists under either the
                                    prefixed or the pre-split name -- a subject nothing has
                                    ever armed, which is a fact about the fleet. `INVALID`
                                    means a record EXISTS and cannot be read -- a probe
                                    failure. Collapsing the two is how a never-armed goal
                                    reads as a measurement error (measured 2026-10-20: all
                                    of them did).
                                    ⚠️ A pre-split record is resolved rather than
                                    ignored: `migrate_legacy` deletes one once its prefixed
                                    twin is written, but a subject that never re-armed
                                    keeps it, and reading only the prefixed path reported
                                    such a subject INVALID -- including one that had armed
                                    the same day, and one that was deliberately stood down.

`--check` reads files only: no model, no network. A host loop (launchd) runs it and
turns exit 10 into a push.
"""
from __future__ import annotations

import argparse, glob, importlib.util, json, math, os, re, subprocess, sys, threading, time, urllib.error, urllib.parse, urllib.request
from datetime import datetime

# This namespace is the liveness layer's OWN. `arm`, `stop` and `check` all resolve
# through it, so its reads and writes agree — it is a live namespace, not a retired
# one, and it is deliberately NOT the gate's per-vault tree. Converting it to
# `sweep-gate-loop/<vault>/` would need a --vault on all three verbs and would turn
# `check`'s single listdir into a walk of per-vault subdirs, for no defect to fix.
# (Audited 2026-09-23 alongside the stop-probe path fix; left flat on purpose.)
STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "sweep-gate",
    )
)
NOTIFIED = "liveness-notified.json"
# ⚠️ The OWED set is a second file, not a second field in `notified`. The two answer
# different questions — "which lapses has the operator been told about" and "which are
# still owed a report" — and collapsing them is what produced the defect this file's
# `--check` now fixes: one entry meant both, so it was written at detection time and
# the report it stood for was never sent.
PENDING = "liveness-pending.json"
# ⚠️ `fleet` is a THIRD tier, not a synonym for either of the others. The fleet loop answers
# headless workers' parked prompts exactly as a goal manager does — it runs the wrangler and
# watches the queue — but it manages no subject page, so it could not honestly register under
# `goal` or `topic`. Leaving it unregistered was not neutral: `scripts/answer-path-check.py`
# reads a session with no record as having no answer path, which refuses every headless spawn
# the Fleet Manager makes (measured 2026-10-23 — the refusal was correct for the probe and
# wrong for that session, and the fix is the record, not a bypass).
BRANCHES = ("goal", "topic", "fleet", "task")
SLACK = 180  # seconds: the tick's own runtime plus ordinary jitter before a re-arm lands
PERIOD_CAP = 2.5  # the p90 period estimate never exceeds this multiple of the median
ARMS_KEEP = 12  # re-arm epochs retained per topic — enough for a stable percentile
IDLE_GAP_SECONDS = 7200  # a span longer than this is an idle gap, never a round cadence
# The observed period never stretches the limit past this multiple of the DECLARED
# cadence. Without the bound a manager that stops rounding teaches the record its own
# silence: The Attention Board goal declared 900 s, its gaps grew to a 51 030 s median,
# and its limit followed them to 127 755 s, so 18 h with no round read `OK` (2026-11-15).
# Measured 2026-11-15 as the largest p90-gap ÷ declared ratio among the subjects ticking
# at their cadence that day: the Fleet Manager (declared 900 s; steady gaps 1552-1676 s,
# p90 4534 s → 5.04) and Development Pipeline Throughput (1.12). 5 × 900 + SLACK = 4680 s
# still covers the Fleet Manager's measured 4534 s. The bound only ever lowers a limit.
DECLARED_K = 5
# The goal tier's cap is a multiple of its OBSERVED period, not of the declared interval:
# the goal loop arms no `ScheduleWakeup` (`commands/goal-loop.md` § The goal loop arms no
# wakeup), so the declared value describes the gate prompt, not this manager's cadence.
# `DECLARED_K x declared` lapsed a live goal manager ~6x early — measured 2026-11-16,
# `limit=4680s` against `observed=30105s` on `Manager Token Overhead Falls and the Worker
# Share Rises`, which had missed no round. The cap stays, because a manager that stops
# rounding must not teach the record its own silence: two observed periods is the
# detection limit the parent goal states, and it bounds the work-fresh `LAPSED` path the
# 2026-11-15 guard introduced. A gate-watched goal manager still reads `IDLE` at any age.
GOAL_BOUND_K = 2
EXIT_STALE = 10
# `--state` for a subject that resolves no record under any branch and no page: a refusal,
# distinct from argparse's 2 so a caller can tell "unresolvable name" from "bad flags".
EXIT_UNRESOLVED = 3
# The detached sweep gate is the goal tier's sole wake source once the model cadence is
# removed, so a goal manager legitimately sits with an ageing `.cadence` between gate
# wakes. Its liveness is then the gate's own per-subject heartbeat — written model-free
# on every tick to `~/.claude/state/sweep-gate-loop/<vault>/<base>.heartbeat` — not the
# model round that used to refresh `.cadence`. `--state` reads it so a gate-driven
# manager is `OK` rather than `STALE`; a STALE reading is what makes
# `topic-keepalive.py` restart a healthy manager. Scope is the `goal--` branch only:
# the topic and fleet tiers still arm their own cadence.
GATE_LOOP_STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_GATE_LOOP_STATE_DIR")
    or "~/Library/Application Support/attention-controller/sweep-gate-loop"
)
GATE_ALIVE = 1800  # seconds: the loop is alive if ANY subject heartbeat is this fresh
GATE_SUBJECT_FRESH = 7200  # seconds: a subject's own heartbeat this old is not being ticked
# ⚠️ The WORK SIGNAL's one source: the manager session's transcript. `--arm` already
# records the session id (`<slug>.session`), and Claude Code appends to
# `~/.claude/projects/<escaped-cwd>/<session-id>.jsonl` on every turn, so the file's mtime
# is how long since the manager last DID anything — a round or a non-round work step alike.
# No new writer and no instruction the fleet must follow: the transcript is the artifact the
# session produces by existing. The override exists so a test (or a drill) can isolate the
# read from the host's real project tree; without it a suite running inside a Claude session
# would resolve the runner's own transcript and make the signal non-deterministic.
PROJECTS_DIR = os.path.expanduser(
    os.environ.get("MANAGER_TRANSCRIPT_PROJECTS_DIR", "~/.claude/projects")
)
# A session id is a uuid, but the field is validated as a conservative allow-list rather
# than a 36-char match: the id is spliced into a glob, so a metacharacter would widen the
# search past PROJECTS_DIR and lend one session's age to another.
SESSION_ID_SHAPE = re.compile(r"[0-9a-zA-Z-]{1,64}")


def base_slug(subject: str) -> str:
    # Same base transform as sweep-gate.py and stop-probe.py, so the files sit side by side.
    return re.sub(r"[^a-z0-9]+", "-", subject.lower()).strip("-")


def slug(subject: str, branch: str) -> str:
    """The state slug, carrying the BRANCH: `goal--<base>` / `topic--<base>` / `fleet--<base>`.

    ⚠️ The prefix is not decoration. A topic and a goal may share a name — that is
    exactly why `docs/subject-resolution.md` requires exact-basename matching — so a
    flat slug let one subject's cadence record overwrite the other's in this one
    directory. The branch is the only thing that tells the two apart, and the
    directory can stay flat.
    """
    if branch not in BRANCHES:
        raise ValueError(f"branch must be one of {BRANCHES}, got {branch!r}")
    return f"{branch}--{base_slug(subject)}"



def path(name: str, ext: str) -> str:
    return os.path.join(STATE_DIR, f"{name}.{ext}")


def legacy_base(s: str):
    """The unprefixed base of a branch-prefixed slug, or None when it has no prefix.

    Records written before the goal/topic split live under the bare base name.
    `migrate_legacy` deletes one once its prefixed twin is written, but a subject
    that never re-armed keeps it — and a reader that looks only at the prefixed
    path reports that subject INVALID, i.e. as a probe failure rather than as the
    lapse (or deliberate stand-down) the record actually describes.
    """
    return s.split("--", 1)[1] if "--" in s else None


def resolve(s: str, ext: str):
    """(path, is_legacy) — the prefixed record, else its pre-split twin.

    Falls back to the prefixed path when neither exists, so the caller's open()
    raises FileNotFoundError and can tell "no record at all" from "unreadable".
    """
    prefixed = path(s, ext)
    if os.path.exists(prefixed):
        return prefixed, False
    base = legacy_base(s)
    if base:
        legacy = path(base, ext)
        if os.path.exists(legacy):
            return legacy, True
    return prefixed, False


def stopped_marker(subject: str, branch: str):
    """The marker file that stands this subject down, or None — THE one marker read.

    `open-queue.py` (the goal and topic tiers) and `adopt-orphans.py` call this rather
    than re-deriving the path: a second copy would drift from `stop()`'s writer, and the
    drift is silent in the worst direction — the fleet round would keep reopening a
    subject the operator had deliberately ended.

    ⚠️ **Existence, not the timestamp.** Later stops rewrite the marker's content, so the
    file existing is the load-bearing fact; `--arm --resume` and `--clear-standdown` are
    the two verbs that clear it, and a plain `--arm` never does. The RESOLVED path is returned, never a re-composed `<branch>--<slug>`: a legacy
    pre-split record (`<slug>.stopped`, no branch prefix) counts too, through `resolve()`,
    and a caller that re-derived the name would report a file that does not exist.

    A branch outside `BRANCHES` raises rather than answering None: the caller named a tier
    that does not exist, and a silent "not stopped" would hide that bug behind a reopened
    row.
    """
    marker, _legacy = resolve(slug(subject, branch), "stopped")
    return marker if os.path.exists(marker) else None


_PAGE_RUNNING_CACHE = {}


def page_running(subject: str, branch: str):
    """`(running, present)` from the subject's page, or `(False, False)` when absent.

    `running` is the cutover field: an explicit false is the operator's retirement and
    an explicit true is a re-arm. An ABSENT value — no page, no field, an unreadable
    vault, a `vault-cli` failure — reports `present=False` so the caller falls back to
    the marker. The marker is still the live stop source, and flipping the answer on a
    read failure would either stop every row or reopen every retired one.

    ⚠️ **Read with `get`, not `show`.** Measured against the real CLI 2026-12-10:
    `task show --output json` returns a FLAT projection that does not expose `running`
    at all (it appears only inside the raw `content` blob), while `goal show` and
    `topic show` nest it under `fields`. A JSON reader written to either shape silently
    misses one tier. `get <name> running` prints the bare value for all three kinds —
    `false` / `true` / empty — so there is no shape to get wrong. One call covers every
    configured vault: `show`/`get` resolve the name themselves and report
    `not found in any vault (tried: …)` on stderr.
    """
    if branch not in ("task", "goal", "topic"):
        return False, False
    # One `vault-cli` per subject per process, not per call: `open-queue.py` asks once
    # per row and `adopt-orphans.py` asks twice for the same row. The page cannot change
    # inside a single round, so the memo is safe for the life of the process.
    key = (subject, branch)
    if key in _PAGE_RUNNING_CACHE:
        return _PAGE_RUNNING_CACHE[key]
    argv = ["vault-cli", branch, "get", subject, "running"]
    try:
        proc = subprocess.run(
            argv, check=False, capture_output=True, timeout=30, text=True,
        )
    except FileNotFoundError:
        # No `vault-cli` on this host: the page cannot be read, so the markers decide.
        return False, False
    except (OSError, subprocess.SubprocessError):
        return False, False
    if proc.returncode != 0:
        return False, False
    low = (proc.stdout or "").strip().lower()
    result = (False, False)
    if low in ("true", "yes", "1"):
        result = (True, True)
    elif low in ("false", "no", "0"):
        result = (False, True)
    _PAGE_RUNNING_CACHE[key] = result
    return result


def is_subject_stopped(subject: str, branch: str) -> bool:
    """Is this subject stood down? The page's `running` first, the marker as fallback.

    ⚠️ CUTOVER-DELETABLE: the `.stopped` marker is still the live stop state while the
    writers write it, so a page without `running` falls back to it. The cutover deletes
    the files and this fallback with them.
    """
    running, present = page_running(subject, branch)
    if present:
        return not running
    return stopped_marker(subject, branch) is not None


def session_marker(subject: str, branch: str) -> str:
    """Where this subject's OWN session id is recorded, beside its cadence.

    ⚠️ **This is the one POSITIVE statement of manager tier on disk.** Every other
    candidate signal is an absence — not in the spawn ledger, no `.stopped` marker —
    and absence is shared with the operator's own tabs and with a worker whose
    session id never resolved. `--arm` runs inside the manager's own session, so the
    id it writes is the manager's and never the round's.
    """
    return path(slug(subject, branch), "session")


def manager_sessions(state_dir: str = None) -> dict:
    """{session id -> slug} for every manager that has armed at least once.

    The reader for a consumer that holds a SESSION ID and must decide whether it
    belongs to the manager tier — `scripts/park-nudge.py`, which must never apply a
    worker-tier park mechanism to a manager whose pane is its only wake path.

    ⚠️ **An empty answer is "tier-unknown", never "no managers".** A manager that
    armed before the marker existed carries none until its next arm — one interval
    away — so a caller must treat a miss as a miss and fall through to its other
    guards, never read it as proof of worker tier. That is why this returns a plain
    dict with no sentinel: the two answers a caller acts on are "this id is a
    manager" and "this id is not on record".
    """
    directory = os.path.expanduser(state_dir or STATE_DIR)
    out = {}
    try:
        names = os.listdir(directory)
    except OSError:
        return out
    for name in names:
        if not name.endswith(".session"):
            continue
        try:
            with open(os.path.join(directory, name), encoding="utf-8") as fh:
                sid = fh.read().strip()
        except OSError:
            continue
        if sid:
            out[sid] = name[: -len(".session")]
    return out


def write_atomic(p: str, text: str) -> None:
    os.makedirs(STATE_DIR, exist_ok=True)
    tmp = p + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        fh.write(text)
    os.replace(tmp, p)


def parse_arm_lines(text: str) -> list:
    """(epoch, declared interval or None, is_tail) per line of a `<slug>.arms` ring.

    Three formats are on disk and all keep working: the original single column, the
    `<epoch> <interval>` written since per-arm recording, and `<epoch> <interval> tail`
    written by the round's closing beat before the marker moved to `<slug>.tail`. That
    third column is now READ-ONLY legacy — `arm()` no longer writes it, because a
    pre-upgrade session rebuilds the ring from two-tuples and erases it. A line
    carrying no interval is LEGACY and reads as None rather than a guess — a guessed
    value would either floor a subject that never lengthened its interval or hide a
    real lapse.

    `is_tail` is what lets `observed_period` measure ROUND-to-round. A tail beat is the
    same round's closing write, so the gap ending on one is intra-round and must stay
    out of the period. The two cannot be told apart by gap size — a tail sits wherever
    the round happened to end — so the marker is the only honest discriminator.
    """
    out = []
    for line in text.splitlines():
        parts = line.split()
        if not parts:
            continue
        try:
            epoch = float(parts[0])
        except ValueError:
            continue
        interval = None
        if len(parts) > 1:
            try:
                interval = int(float(parts[1]))
            except ValueError:
                interval = None
        out.append((epoch, interval, len(parts) > 2 and parts[2] == "tail"))
    return out


def tail_store_path(s: str) -> str:
    """`<slug>.tail` — the tail-marker store, the `<slug>.arms` ring's sibling."""
    return path(s, "tail")


def read_tail_epochs(s: str) -> set:
    """Epoch keys marked as tail beats, one per line, formatted like the ring column."""
    try:
        with open(tail_store_path(s), encoding="utf-8") as fh:
            return {line.strip() for line in fh if line.strip()}
    except OSError:
        return set()


def write_tail_epochs(s: str, epochs) -> None:
    """Rewrite the store; an empty set removes the file rather than leaving it blank."""
    p = tail_store_path(s)
    if not epochs:
        try:
            os.remove(p)
        except OSError:
            pass
        return
    write_atomic(p, "".join(f"{e}\n" for e in sorted(epochs)))


def read_arm_pairs(s: str) -> list:
    """(epoch, interval-or-None, is_tail) from the ring, marker from its own store.

    The tail marker lives in `<slug>.tail`, NOT in a third column of the ring: a
    session still running a pre-upgrade copy of this script rebuilds the ring from
    two-tuples and writes `{epoch} {interval}`, which erases a column marker on every
    arm it takes. A separate file is the one home that writer never touches.

    A third column is still honoured when present. Rings written before the move carry
    `tail` there, and dropping it would silently turn every one of those tail beats
    into a head — collapsing the median and manufacturing the false STALE the marker
    exists to prevent.
    """
    p, _ = resolve(s, "arms")
    try:
        with open(p, encoding="utf-8") as fh:
            text = fh.read()
    except OSError:
        return []
    stored = read_tail_epochs(s)
    return [
        (epoch, interval, column_tail or f"{epoch:.0f}" in stored)
        for epoch, interval, column_tail in parse_arm_lines(text)
    ]


def read_arms(s: str) -> list:
    """Epochs only — the shape `observed_gaps` and `manager-receipt.py` consume."""
    return [epoch for epoch, _, _ in read_arm_pairs(s)]


def declared_interval(s: str):
    """The interval the manager last reported to `--arm`, or None when unreadable."""
    p, _ = resolve(s, "cadence")
    try:
        with open(p, encoding="utf-8") as fh:
            return int(fh.read().strip())
    except (OSError, ValueError):
        return None


def observed_gaps(s: str):
    """Sorted arm-to-arm gaps in seconds, or None when there is too little history."""
    vals = read_arms(s)[-ARMS_KEEP:]
    if len(vals) < 4:
        return None
    gaps = sorted(b - a for a, b in zip(vals, vals[1:]))
    if len(gaps) < 3:
        return None
    return gaps


def median(xs):
    """True median of an already-sorted list.

    `xs[len(xs) // 2]` is the UPPER median on an even count, and it is not a cosmetic
    difference: it is what `PERIOD_CAP` is measured against, so a subject with 10 gaps
    got a cap 2.5x an over-estimate — measured 2026-10-20, one subject's limit came out
    at 4478 s against a 3590 s cap.
    """
    n = len(xs)
    mid = n // 2
    return xs[mid] if n % 2 else (xs[mid - 1] + xs[mid]) / 2


def observed_interval(s: str):
    """Median arm-to-arm gap in seconds, or None when there is too little history."""
    gaps = observed_gaps(s)
    return None if gaps is None else median(gaps)


def percentile(xs, p: float):
    """Linear-interpolated percentile over an already-sorted list."""
    k = (len(xs) - 1) * p
    lo = int(k)
    hi = min(lo + 1, len(xs) - 1)
    return xs[lo] + (xs[hi] - xs[lo]) * (k - lo)


def period_floor_applies(spans, declared: int) -> bool:
    """Whether the CONDITIONAL FLOOR applies to this window — see `observed_period`.

    `spans` is (gap seconds, interval recorded on the arm that started it). The floor
    needs both a RISE and the absence of a DISPROOF:

      - **Rise, recorded** — some gap was armed under a recorded interval SHORTER than
        the one declared now. This is the precise case and it catches a transition on
        its first tick, when only one arm carries the new interval.
      - **Rise, by gap** — the window's p75 gap already reaches half the declared
        interval. A LEGACY window carries no interval at all, so the recorded test
        cannot see anything in it: every one of the 118 `.arms` files on this machine
        is single-column today, and without this limb the floor could not fire on the
        subject that motivated it. The p75 is what separates the two shapes — on the
        measured histories the right-skewed subject's p75 is 3642 s against a declared
        3600, while `goal--deploy-and-merge-gates` (declared 3600, really ticking at
        ~900) has a p75 of 994 s, and one historic stop cannot lift a p75 the way it
        lifts a max.
      - **Disproof** — a completed gap armed under the declared interval that came in
        under half of it. That proves the manager does not actually tick at the
        interval it declares, so the floor would only hide a lapse.

    A manager ticking steadily at the interval it declares is unaffected either way:
    its p75 is about `declared`, so the floored period and the uncapped one agree.
    """
    recorded_rise = any(iv is not None and iv < declared for _, iv in spans)
    gaps = sorted(gap for gap, _ in spans)
    gap_rise = percentile(gaps, 0.75) >= declared / 2
    if not (recorded_rise or gap_rise):
        return False
    return not any(iv == declared and gap < declared / 2 for gap, iv in spans)


def read_high_water(s: str) -> float:
    """The persisted high-water mark for a subject, or 0.0 when unusable.

    ⚠️ **There is deliberately NO expiry timer.** An earlier version expired the mark
    by mtime, and because the file is only rewritten when the mark grows, a stable mark
    aged out while still in use — the bound then dropped back to the p90 shortly after
    the ring rolled, which is the exact regression the mark exists to prevent. Decay is
    handled by the `2 x median` cap applied on every read instead: as the subject's own
    median falls, the cap falls with it, and a mark seeded by an outage cannot hold the
    limit up.

    A non-finite or non-positive value is discarded rather than honoured: `nan` parses
    happily and then poisons every comparison, silently disabling `--state`.
    """
    p = path(s, "hwm")
    try:
        with open(p, encoding="utf-8") as fh:
            val = float(fh.read().strip())
    except (OSError, ValueError):
        return 0.0
    if not math.isfinite(val) or val <= 0:
        return 0.0
    return val


def write_high_water(s: str, seconds: float) -> None:
    """Persist a mark beside the arm ring so it outlives the ring's roll.

    ⚠️ **This is the fix for the regression a ring-recomputed maximum has.** `.arms`
    keeps only `ARMS_KEEP` rows, so a long gap ages out within ~10 arms and a value
    recomputed from the ring alone falls back to the ordinary cadence — the false
    `STALE` returns a couple of hours after it was fixed. The mark is written on every
    read, so it tracks the ring without needing a separate write path. Failure to
    persist is swallowed deliberately: an unwritable state dir must degrade to today's
    behaviour, never break a liveness read.
    """
    try:
        write_atomic(path(s, "hwm"), f"{int(seconds)}\n")
    except OSError:
        pass


def observed_period(s: str):
    """The p90 ROUND-to-round gap, capped at PERIOD_CAP x the median; None without history.

    Head beats only: a tail beat is the same round's closing write, and counting it
    would make the population bimodal (see the filter below).

    The MEDIAN alone is what a healthy tick costs, so a limit built from it fires on
    every ordinary slow tick: measured 2026-10-20 over the retained `.arms` history,
    5.02 events/manager-day against the old 2x rule's 1.35, and 33 of the 46 extra
    events were near-misses (inside 1.5x the median), i.e. jitter rather than lapses.

    The UNCAPPED p90 is the other failure: one historic stop stays in the retained
    window, so a subject that once sat down for hours would keep a limit ~13x its own
    median for ever. The cap bounds that while leaving the p90 to absorb jitter.

    The CONDITIONAL FLOOR covers the third failure. A manager that LENGTHENS its
    interval (900 s -> 3600 s) keeps the old short gaps in its 12-arm window, so the
    cap is taken from a cadence it no longer runs and the limit lands BELOW the
    interval it just declared — every healthy tick then reads STALE until the window
    rolls. While `period_floor_applies()` holds, the period is floored at the declared
    interval and the cap base is `max(median, declared)`.

    It is conditional, and both conditions are load-bearing. Without the rise test the
    floor would lift `goal--deploy-and-merge-gates-become-standing-allow-rules` — which
    declares 3600 and really ticks at ~900 — from a 1740 s limit to 3780 s and hide its
    lapse for an hour. Without the DISPROOF test a rise followed by a manager that
    keeps ticking at the old cadence would stay floored for the eleven ticks it takes
    the old gaps to age out. Together they bound the floor to the transition itself.
    """
    # ROUND-to-round, never beat-to-beat. Since the tail step a round writes a head
    # beat and a closing tail beat, so the full population alternates `D` and `I-D`.
    # The MEDIAN then collapses to the smaller of the two, which puts the 2.5x cap
    # BELOW the round-to-round gap it has to cover. Measured on a 900 s interval with
    # 120 s rounds: median 120, cap 300, p90 780 -> period 300, limit 480, against a
    # 900 s gap — a false STALE on every quiet round, which is exactly the defect the
    # tail beat exists to remove. A tail beat is the SAME round's closing write, so
    # its gap is intra-round and stays out of the population entirely.
    #
    # A ring with too few heads returns None rather than falling back to the mixed
    # population: None means "no observed cadence", and every caller then uses the
    # DECLARED interval plus SLACK — the safe direction, and the honest answer for a
    # ring that has not yet accumulated four complete rounds.
    heads = [(e, iv) for e, iv, tail in read_arm_pairs(s)[-ARMS_KEEP:] if not tail]
    if len(heads) < 4:
        return None
    pairs = heads
    spans = [(b[0] - a[0], a[1]) for a, b in zip(pairs, pairs[1:])]
    if len(spans) < 3:
        return None
    gaps = sorted(gap for gap, _ in spans)
    p90 = percentile(gaps, 0.90)
    med = median(gaps)
    # ⚠️ A ring that straddles an idle gap measures the IDLE, not the cadence. A
    # manager that stops overnight and resumes writes one span of ~17 h into its
    # 12-arm window; the p90 and the median both follow it, and the limit stretches
    # until a genuinely stopped loop reads OK for most of a day (measured 2026-11-18:
    # period=23997 s from a 17 h gap, limit=24177 s ≈ 6.7 h). Cut the ring at its
    # last idle break and measure only the gap-free tail.
    #
    # The break test is ABSOLUTE, not a multiple of the observed cadence. A relative
    # threshold has to estimate the cadence first, and on this population that
    # estimate is exactly what the gap corrupts: a p25-based threshold collapsed on
    # rings carrying tail beats and trimmed ordinary rings, moving four tests that
    # have nothing to do with idle gaps. Two hours is unambiguous — no round cadence
    # in this fleet is near it, and every genuine idle gap is far past it.
    #
    # A tail too short to measure keeps the old capped reading rather than returning
    # None: None moves every caller onto the declared interval, a bigger change than
    # the gap it would be correcting for.
    breaks = [i for i, (gap, _) in enumerate(spans) if gap > IDLE_GAP_SECONDS]
    if breaks:
        tail = spans[breaks[-1] + 1:]
        if len(tail) >= 3:
            spans = tail
            gaps = sorted(gap for gap, _ in spans)
            p90 = percentile(gaps, 0.90)
            med = median(gaps)
    declared = declared_interval(s)
    # ⚠️ FLEET ONLY: the p90 is the wrong statistic for the fleet subject, because the
    # round's own duration sits in the tail the p90 discards BY CONSTRUCTION. An arm
    # gap is start-to-start, so a round that runs long sets a floor on its own gap —
    # and a healthy long round then reads STALE. Measured 2026-11-18: one round ran
    # 1355 s start-to-start against a 1157 s limit (p90 977 + SLACK 180).
    #
    # The fleet therefore takes the MAXIMUM of (its ring, its persisted high-water
    # mark). The mark is load-bearing, not a nicety: `.arms` keeps only ARMS_KEEP rows,
    # so a ring-recomputed maximum forgets the 1355 s gap within ~10 arms and the limit
    # drops back to the ordinary cadence — the false STALE returns hours after the fix.
    # The mark is what makes the bound survive the ring's roll.
    #
    # Its upper bound is 2x the median, not PERIOD_CAP (2.5x): the goal's own detection
    # bound is two observed periods, and a 2.5x cap would let a single historic stop
    # breach it. Every other branch keeps the p90 and the 2.5x cap — a topic or goal
    # manager's limit must not move with this change.
    fleet = s.startswith("fleet--")
    if fleet:
        # ⚠️ Seed only from a population with NO idle gap in it. A ring that straddles
        # an outage carries that outage as a span, and seeding the mark from it would
        # pin the limit at the cap for ever — the mark would then cause the over-wide
        # limit the p90 was chosen to avoid. Decay is the `2 x median` cap below, applied
        # on every read: as the median falls the cap falls, so the mark cannot pin the
        # bound. There is no timer — a timer would age out a mark that is still in use,
        # which is the regression this mark exists to prevent.
        clean = not any(g > IDLE_GAP_SECONDS for g, _ in spans)
        ring_max = max(gaps) if clean else 0.0
        mark = read_high_water(s)
        seed = min(ring_max, 2.0 * med) if ring_max else 0.0
        if seed > mark:
            write_high_water(s, seed)
            mark = seed
        period = max(mark, ring_max) or p90
    else:
        period = p90
    if declared and period_floor_applies(spans, declared):
        floor_cap = 2.0 * max(med, declared) if fleet else PERIOD_CAP * max(med, declared)
        return max(declared, min(period, floor_cap))
    return min(period, 2.0 * med if fleet else PERIOD_CAP * med)


# ⚠️ `stopped` is NOT here, and its absence is the fix this list is part of. Migration
# used to DELETE a pre-split stand-down, so the first `--arm` after the upgrade erased a
# deliberate stop through the legacy path even once `arm()` stopped touching the marker —
# the same defect one surface out. A legacy `.stopped` is MIGRATED (renamed to its
# prefixed twin, see `migrate_legacy`) and never removed.
LEGACY_EXTS = ("cadence", "arms", "reset")
GOALS_DIR = "24 Goals"
DEFAULT_TOPICS_DIR = "23 Topics"
# The page folders `--state` accepts as proof a subject exists. `private-personal` /
# `seibert-*` keep goals in `24 Goals`, the `24 Tasks` vaults in `23 Goals` — the same pair
# `scripts/close-worker.py` resolves.
PAGE_DIRS = (
    ("goal", "24 Goals"),
    ("goal", "23 Goals"),
    ("topic", DEFAULT_TOPICS_DIR),
    ("task", "25 Tasks"),
    ("task", "24 Tasks"),
    ("task", "tasks"),
)
# The task folders `detect_branch()` probes. Same pair as `owner.py`'s `SUBJECT_DIRS["task"]`.
TASK_DIRS = ("25 Tasks", "24 Tasks", "tasks")
# What counts as "a record exists on this branch" — the files `--arm` / `--stop` /
# `--sleep` write. `.arms` alone is history, never written without a `.cadence`.
RECORD_EXTS = ("cadence", "stopped", "sleeping")


def record_branches(subject: str) -> list:
    """Every branch holding a prefixed record for `subject`, in BRANCHES order."""
    base = base_slug(subject)
    return [
        b for b in BRANCHES
        if any(os.path.exists(path(f"{b}--{base}", ext)) for ext in RECORD_EXTS)
    ]


def page_kinds(subject: str, vault: str) -> set:
    """EVERY tier with a `<vault>/<page dir>/<subject>.md` (exact name, any case).

    Exact basename, never a substring — `docs/subject-resolution.md` § The page test: a
    topic's member goals are named after it, so a wildcard resolves one label in both
    folders. Case-insensitive for the same reason that doc uses `-iname`.

    ⚠️ **A SET, not the first match.** Goal and topic pages are named independently, so one
    name routinely has a page in both folders — and the tier question below is "does THIS
    subject exist on the branch I probed", which a goal-first first-match cannot answer.
    """
    root = os.path.abspath(os.path.expanduser(vault))
    want = subject.lower() + ".md"
    found = set()
    for kind, folder in PAGE_DIRS:
        try:
            if any(e.lower() == want for e in os.listdir(os.path.join(root, folder))):
                found.add(kind)
        except OSError:
            continue
    return found


def page_kind(subject: str, vault: str):
    """The first tier `page_kinds` reports, in `PAGE_DIRS` order — or None."""
    kinds = page_kinds(subject, vault)
    for kind, _ in PAGE_DIRS:
        if kind in kinds:
            return kind
    return None


def _load_sibling(filename: str):
    """Import a sibling script by path — the repo's own convention for sharing code.

    ⚠️ **`realpath`, not `abspath`.** This script is routinely invoked through a symlink
    into a partial directory — `commands/steps/round-liveness.md` is exercised that way by
    `scripts/tests/test_round_liveness_step.py`, which symlinks ONLY this file into a bare
    `<plugin>/scripts/`. Resolving the link to the real repo is what makes the siblings
    reachable; without it the load fails at IMPORT time and every `--state` call in that
    harness dies, which reads as "subject unresolvable" rather than as a missing module.
    """
    name = os.path.basename(filename).replace(".py", "").replace("-", "_")
    here = os.path.dirname(os.path.realpath(__file__))
    spec = importlib.util.spec_from_file_location(name, os.path.join(here, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


#: The one `defer_date` parser (`defer-date.py`) and the one flat frontmatter reader
#: (`close-worker.py`'s). Loaded rather than re-implemented: a second slice of the scalar
#: is exactly the class `defer-date.py` exists to prevent, and `close-worker.py` is
#: import-safe (module constants only, `main` behind a `__name__` guard).
_defer_date = _load_sibling("defer-date.py")
_close_worker = _load_sibling("close-worker.py")
#: The fleet tier's registration writer. `--arm --branch fleet` writes the record
#: `answer-path-check.py` gates every headless spawn on, so an arm can no longer leave a
#: session registered-nowhere-but-armed. Loaded rather than shelled out: the repo already
#: shares code through `_load_sibling`, and a subprocess here would add its startup to the
#: arm-to-arm gap `observed_period()` measures.
_fleet_register = _load_sibling("fleet-register.py")


def page_path(subject: str, vault: str, kind: str):
    """The `<vault>/<page dir>/<subject>.md` for the subject's OWN tier, or None.

    ⚠️ **`kind` is required, and it is the branch `state()` has already probed.** A
    goal-first scan across every tier would let a topic or task whose name collides with
    a goal page read *that goal's* `defer_date` — and a collision is routine, not exotic:
    goal and topic pages are named independently, which is exactly why `page_kinds()`
    returns a SET and `detect_branch()` treats a same-named page on another tier as a
    different subject (`docs/subject-resolution.md` § The page test). The tier is not a
    detail here; it decides which file is read, and so whether this subject is asleep.

    `kind` values are `PAGE_DIRS`' own — `goal` / `topic` / `task`. A `fleet` probe
    manages no page by design and resolves to None.
    """
    root = os.path.abspath(os.path.expanduser(vault))
    want = subject.lower() + ".md"
    for page_kind, folder in PAGE_DIRS:
        if page_kind != kind:
            continue
        directory = os.path.join(root, folder)
        try:
            entries = os.listdir(directory)
        except OSError:
            continue
        for entry in entries:
            if entry.lower() == want:
                return os.path.join(directory, entry)
    return None


def subject_defer_date(subject: str, vault: str, kind: str):
    """`(instant, reason)` from the subject page's `defer_date`, or `(None, None)`.

    `reason` is set ONLY when a value exists and cannot be parsed. The caller reads that
    as "no gate", which leaves a stand-down standing — fail closed. Reading garbage as an
    expired gate would wake a deliberately stopped subject on a typo.
    """
    page = page_path(subject, vault, kind)
    if page is None:
        return None, None
    value = _close_worker.frontmatter(page).get("defer_date")
    if not value:
        return None, None
    return _defer_date.parse_defer_date(value)


def subject_running(subject: str, vault: str, kind: str):
    """`(running, present)` from the subject page's `running` field, or `(None, False)`.

    Read through the same `page_path` seam as `subject_defer_date` — not through
    `page_running`, which shells `vault-cli` and would put a subprocess on every
    `--state` call and bypass the page seam the callers already stub.

    An unparseable value reports "absent" so the marker decides, the same
    fail-to-the-legacy-source rule the rest of this module keeps.
    """
    page = page_path(subject, vault, kind)
    if page is None:
        return None, False
    raw = _close_worker.frontmatter(page).get("running")
    if raw is None:
        return None, False
    low = str(raw).strip().lower()
    if low in ("true", "yes", "1"):
        return True, True
    if low in ("false", "no", "0"):
        return False, True
    return None, False


def state(subject: str, branch, vault: str, now: float) -> int:
    """`--state`: print `<STATE>\\t<slug>\\t<detail>` and exit 0, or refuse with EXIT_UNRESOLVED.

    `UNARMED` is a claim about a SUBJECT — "nothing ever armed it" — so it is printed only
    once the subject is known to exist. Two answers used to collapse into it:

      * **A record on another branch** → `WRONG-BRANCH`. Measured 2026-11-07: a stood-down
        subject probed with `--branch fleet` read `UNARMED`, while `--branch topic`
        read `STOPPED`. The record was right; the probe named the wrong tier.
      * **No record anywhere and no page** → a refusal on stderr, exit 3, nothing on stdout.
        An abbreviated label (`"No Session Sits Idle"`) slugs to a different base, finds no
        record, and read `UNARMED` for a manager that was armed and `OK` under its full name.

    `--branch fleet` skips the page test: the fleet manager manages no page by design.

    ⚠️ **A record on another branch is only a wrong-branch probe when the subject's own page
    says that branch is its tier.** Goal and topic pages are named independently, so two
    different subjects routinely share a name — a never-armed goal whose name an armed topic
    also uses must still read `UNARMED`, not `WRONG-BRANCH`, or `commands/steps/round-liveness.md`
    never arms it. `page_kind`'s KIND is what decides: no page anywhere is the one case where
    the other branch's record is the only evidence the subject exists at all.
    """
    branch = branch or detect_branch(subject, vault)
    s = slug(subject, branch)
    # The page's `defer_date` is the gate a `/supervisor:stop` is set alongside, and the
    # marker files cannot carry it. Read here because this is the only caller holding both
    # the page name and the vault root; the marker-only callers (`inbox.py`,
    # `park-nudge.py`, the `--check` sweep) keep the `None` default and are unchanged.
    defer_instant, defer_reason = subject_defer_date(subject, vault, branch)
    if defer_reason:
        print(
            f"manager-liveness: --state: {defer_reason} — treating as no defer_date "
            f"(a stand-down stays standing on a read error)",
            file=sys.stderr,
        )
    st, detail = classify(
        s, now, defer_date=defer_instant, running=subject_running(subject, vault, branch)
    )
    if st == "UNARMED" and branch != "fleet":
        kinds = page_kinds(subject, vault)
        elsewhere = [b for b in record_branches(subject) if b != branch]
        # ⚠️ **A page ON THE PROBED BRANCH settles it: the subject exists here and was never
        # armed.** Another tier holding a same-named page AND a record is a DIFFERENT subject
        # that happens to share the name — reporting WRONG-BRANCH for it would leave this
        # one's loop unarmed forever, which is the failure the tier check exists to prevent.
        if branch in kinds:
            elsewhere = []
        tier = (sorted(kinds - {branch}) or elsewhere or [None])[0]
        if elsewhere and tier in elsewhere:
            st, detail = "WRONG-BRANCH", f"record is on branch {tier}" + (
                f" (also {', '.join(b for b in elsewhere if b != tier)})"
                if len(elsewhere) > 1 else ""
            )
        elif not kinds and not elsewhere:
            root = os.path.abspath(os.path.expanduser(vault))
            print(
                f"manager-liveness: --state refused: {subject!r} resolves no record under any "
                f"branch and no page under {root} ('24 Goals/', '23 Goals/', '23 Topics/', "
                "'25 Tasks/', '24 Tasks/') — an "
                "abbreviated or mistyped subject is not an unarmed one; pass the full page name "
                "and --vault <vault root>",
                file=sys.stderr,
            )
            return EXIT_UNRESOLVED
    print(f"{st}\t{s}\t{detail}")
    return 0


def detect_branch(subject: str, vault: str = ".") -> str:
    """The branch for `subject`, or `goal` when nothing resolves.

    Three sources, in order, because the caller may be a manager that has never
    resolved a page in this process:

      1. **An existing prefixed record** — a manager already running under
         `goal--<base>`, `topic--<base>` or `fleet--<base>` keeps its branch, whatever the
         page says now. `fleet` is checked like the others because the Fleet Manager arms a
         loop and manages no page: it has no other way to be resolved.
         ⚠️ The order is goal → topic → fleet, so a goal or topic literally named
         "Fleet Manager" shadows the fleet record. The arm path is unaffected — every arm
         passes `--branch fleet` explicitly — but a branch-less call (`commands/stop.md`
         runs `--stop --topic <subject>` with no branch) would mark the wrong record. The
         goal-vs-topic ambiguity of the same shape predates this branch.
      2. **The vault's pages** — `24 Goals/<subject>.md` is a goal; the topics folder
         holding `<subject>.md` is a topic.
      3. **`goal`** — the default, announced on stderr so a wrong guess is visible
         rather than silent. It is the common case: a goal manager is the tier that
         arms a loop.
    """
    base = base_slug(subject)
    for branch in BRANCHES:
        if os.path.exists(path(f"{branch}--{base}", "cadence")) or os.path.exists(
            path(f"{branch}--{base}", "stopped")
        ):
            return branch
    root = os.path.abspath(os.path.expanduser(vault))
    for name in (subject + ".md",):
        if os.path.isfile(os.path.join(root, GOALS_DIR, name)):
            return "goal"
    topics = os.path.join(root, DEFAULT_TOPICS_DIR)
    try:
        if any(e.lower() == subject.lower() + ".md" for e in os.listdir(topics)):
            return "topic"
    except OSError:
        pass
    # A task page is proof the subject exists, and `task` is a tier since `/supervisor:stop`
    # gained its by-name form. Resolved AFTER goal and topic, so a task and a goal sharing a
    # title still prefers the goal — the ambiguity that predates this tier.
    for task_dir in TASK_DIRS:
        try:
            if any(e.lower() == subject.lower() + ".md" for e in os.listdir(os.path.join(root, task_dir))):
                return "task"
        except OSError:
            pass
    print(f"branch=goal (defaulted — no page resolved for {subject!r})", file=sys.stderr)
    return "goal"


def migrate_legacy(subject: str, s: str = None) -> None:
    """Retire a pre-split unprefixed record once its prefixed twin is written.

    ⚠️ Without this, `--check` keeps reading the flat `<base>.cadence` the old
    release wrote, and every manager that re-arms under the new name leaves it to age
    into a false STALE — measured 2026-10-20: **55** unprefixed records against **0**
    prefixed ones, so the first `--check` after the split would have reported every
    live manager as lapsed.

    ⚠️ **A legacy `.stopped` is RENAMED, never removed.** Deleting it was the same
    defect the arm path fixes, one surface out: a manager stood down before the split
    would have had its marker destroyed by the first arm after the upgrade, and read
    STALE for a stop that was still in force. The rename keeps the stand-down, retires
    the unprefixed file, and leaves it clearable by `--arm --resume` like any other.
    """
    base = base_slug(subject)
    removed = []
    for ext in LEGACY_EXTS:
        legacy = path(base, ext)
        if os.path.exists(legacy):
            try:
                os.remove(legacy)
                removed.append(ext)
            except OSError:
                pass
    if removed:
        print(f"migrated legacy {base} ({', '.join(removed)})", file=sys.stderr)
    legacy_stop = path(base, "stopped")
    if s and os.path.exists(legacy_stop):
        prefixed_stop = path(s, "stopped")
        try:
            if os.path.exists(prefixed_stop):
                os.remove(legacy_stop)
            else:
                os.rename(legacy_stop, prefixed_stop)
            print(f"migrated legacy {base}.stopped -> {s}.stopped", file=sys.stderr)
        except OSError:
            pass


def read_notified() -> dict:
    """slug -> the epoch at which that lapse was reported.

    A plain list is the shape older releases wrote; those entries load at the
    file's own mtime (see below), so the upgrade reports no subject twice and a
    manager that re-arms afterwards still re-notifies on its next lapse.
    """
    try:
        with open(os.path.join(STATE_DIR, NOTIFIED), encoding="utf-8") as fh:
            raw = json.load(fh)
    except (OSError, ValueError):
        return {}
    if isinstance(raw, dict):
        out = {}
        for k, v in raw.items():
            try:
                out[str(k)] = float(v)
            except (TypeError, ValueError):
                out[str(k)] = 0.0
        return out
    # Legacy list: stamp each entry with the file's own mtime rather than 0. At 0 the
    # upgrade would re-announce every subject that was already known-lapsed — a
    # notification burst on the first tick after deploy. A subject that armed after
    # that write still re-notifies, which is the lapse this change exists to catch.
    try:
        legacy_epoch = os.path.getmtime(os.path.join(STATE_DIR, NOTIFIED))
    except OSError:
        legacy_epoch = 0.0
    return {str(k): legacy_epoch for k in raw}


def write_notified(notified: dict) -> None:
    write_atomic(
        os.path.join(STATE_DIR, NOTIFIED),
        json.dumps({k: notified[k] for k in sorted(notified)}) + "\n",
    )


def iso(epoch: float) -> str:
    """An epoch as the UTC ISO-8601 second the ledger and the sender both speak."""
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(epoch))


def read_pending() -> dict:
    """slug -> the lapse owed a report: {detected_at, detail, attempts, last_error, emits}.

    ⚠️ `detected_at` is the CROSSING time, and it is what the sender puts in the report
    and what `--delivered` moves into `notified`. A poll timestamp would differ between
    the failed attempt and the retry, so the same lapse would look like two.

    ⚠️ `emits` counts how many times this crossing has been PRINTED, so the first
    emission can be told apart from a retry of it. It is not `attempts`, which counts
    failed DELIVERIES — a poll that prints and succeeds still increments `emits`.
    """
    try:
        with open(os.path.join(STATE_DIR, PENDING), encoding="utf-8") as fh:
            raw = json.load(fh)
    except (OSError, ValueError):
        return {}
    if not isinstance(raw, dict):
        return {}
    out = {}
    for k, v in raw.items():
        if not isinstance(v, dict):
            continue
        try:
            detected = float(v.get("detected_at", 0.0))
        except (TypeError, ValueError):
            detected = 0.0
        try:
            attempts = int(v.get("attempts", 0) or 0)
        except (TypeError, ValueError):
            attempts = 0
        try:
            emits = int(v.get("emits", 0) or 0)
        except (TypeError, ValueError):
            emits = 0
        out[str(k)] = {
            "detected_at": detected,
            "detail": str(v.get("detail", "")),
            "attempts": attempts,
            "last_error": v.get("last_error"),
            "emits": emits,
            # ⚠️ `kind` separates a LAPSE episode from a STAND-DOWN episode. Both live in
            # this one store keyed by slug, and a resume that ends a stand-down must be
            # dropped rather than re-emitted as `RECOVERED-PENDING` — a deliberate stop
            # that ends is not a lapse anyone recovered from. Carried through every
            # rewrite like the producer identity fields, or the distinction is lost on
            # the first normalising read.
            "kind": v.get("kind"),
            # Producer identity, carried through every rewrite: a normalising reader
            # that dropped these would make the record indistinguishable from one
            # written by hand, which is the property they exist to give it.
            "pid": v.get("pid"),
            "row_ts": v.get("row_ts"),
        }
    return out


def write_pending(pending: dict) -> None:
    write_atomic(
        os.path.join(STATE_DIR, PENDING),
        json.dumps({k: pending[k] for k in sorted(pending)}) + "\n",
    )


def delivered(s: str) -> int:
    """Ack ONE lapse: it moves from owed to reported. Written ONLY by the sender.

    The ack is the one event that proves the transport carried the report, so it is the
    only thing allowed to stop `--check` re-emitting the lapse. It stores the CROSSING
    time rather than now: a manager that re-armed while the report was owed has a newer
    arm than the crossing, so `notified[s] < last_arm(s)` still starts a new lapse.
    """
    pending = read_pending()
    entry = pending.pop(s, None)
    if entry is None:
        # Idempotent by design: the sender acks every slug it was told about, and a slug
        # can be superseded between the check and the ack.
        print(f"not-pending {s}")
        return 0
    notified = read_notified()
    notified[s] = entry["detected_at"]
    write_pending(pending)
    write_notified(notified)
    print(f"delivered {s}")
    return 0


def failed(s: str, error: str, pid: str = None, row_ts: str = None) -> int:
    """Record ONE failed delivery attempt. The entry STAYS owed — that is the retry.

    ⚠️ `pid` and `row_ts` are the PRODUCER's identity: the sender's own process id and
    the timestamp of the ledger row it wrote in the same run. They exist so a durable
    record can be shown to have been written by a real failed send rather than by hand —
    a hand-written file reproduces every other field exactly.
    """
    pending = read_pending()
    entry = pending.get(s)
    if entry is None:
        print(f"not-pending {s}")
        return 0
    entry["attempts"] = int(entry.get("attempts", 0)) + 1
    entry["last_error"] = (error or "")[:500]
    if pid:
        entry["pid"] = str(pid)[:40]
    if row_ts:
        entry["row_ts"] = str(row_ts)[:40]
    write_pending(pending)
    print(f"failed {s} attempts={entry['attempts']}")
    return 0


def last_arm(s: str) -> float:
    """When the subject last armed, from its cadence file's mtime; 0 when unreadable."""
    p, _ = resolve(s, "cadence")
    try:
        return os.path.getmtime(p)
    except OSError:
        return 0.0


def read_sleep(s: str):
    """`(epoch, text)` for `<slug>.sleeping`, or `(None, None)`.

    ⚠️ **An unreadable or empty marker reads as ABSENT, never as a future instant.**
    This module fails toward ARMED everywhere else, and the same asymmetry applies here:
    an unreadable sleep must not suppress a real `STALE` report, because a lapsed manager
    hidden behind a corrupt file is exactly the loss the liveness layer exists to catch.
    """
    p, _ = resolve(s, "sleeping")
    try:
        with open(p, encoding="utf-8") as fh:
            text = fh.read().strip()
    except OSError:
        return None, None
    if not text:
        return None, None
    try:
        return datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp(), text
    except ValueError:
        return None, None


def sleep(subject: str, branch: str, until: str) -> int:
    """Record a sleep until `until` — a date-gated subject waiting on its own clock.

    Distinct from `--stop` on purpose. A stand-down says "nothing left to drive"; a sleep
    says "nothing can happen before this instant". They render differently to every reader
    (SLEEPING vs STOPPED), and a sleep expires by itself while a stop needs a human.
    """
    s = slug(subject, branch)
    try:
        datetime.fromisoformat(until.replace("Z", "+00:00"))
    except ValueError:
        print(f"manager-liveness: --until is not an ISO 8601 instant: {until}", file=sys.stderr)
        return 2
    write_atomic(path(s, "sleeping"), until + "\n")
    migrate_legacy(subject, s)
    print(f"sleeping {s} until {until}")
    return 0



# The reach thread, joined at exit so a short-lived CLI cannot drop the write.
_REACH_THREAD = None


def join_reach_thread(timeout=20):
    """Wait for the reach emission to finish, bounded. Never raises."""
    if _REACH_THREAD is not None and _REACH_THREAD.is_alive():
        _REACH_THREAD.join(timeout=timeout)


def emit_wrapper_reach():
    """Emit this session's `wrapper` answer-reach, best-effort, beside the arm.

    ⚠️ **Folded into `--arm` on purpose.** The wrapper leg is a Bash `curl` plus a
    recorder call, and across days of measurement managers ran the tool call and not
    these two commands — 4 fresh `mcp` reaches against 1 fresh `wrapper` reach on
    2026-11-13. An instruction the fleet reliably does not follow is not a gate it can
    pass, so the arm emits it instead: one command, no extra step to skip.

    ⚠️ **This certifies a WEAKER claim than the manual curl did, and that is a deliberate
    choice.** `scripts/answer-reach.py`'s docstring says the wrapper leg exists to prove the
    session's *answer* command reached the wrapper, and the permission classifier gates that
    command. Folding the call in here makes the gated command `manager-liveness.py --arm` —
    which must be allowed every round for the loop to run at all. So a reach now says "this
    arm could POST to the answer route", not "this manager's own answer command is allowed".
    It still separates a session whose wrapper is unreachable from one whose is not, and it
    still writes nothing when the classifier denies the arm. Operators chose this over an
    instruction the fleet reliably did not follow (4 fresh `mcp` reaches against 1 fresh
    `wrapper` reach, 2026-11-13).

    ⚠️ **Best-effort, never fatal.** An arm is the liveness reading and must succeed
    even when the wrapper is down, so every failure here is reported and swallowed.
    A missing session id, an unreachable wrapper and a non-404/409 status all leave
    the arm intact and simply write no reach — which is the correct signal for the
    probe, since this session then has not shown it can reach the route.
    """
    session_id = os.environ.get("CLAUDE_CODE_SESSION_ID", "")
    if not session_id:
        return
    raw = os.environ.get("SUPERVISOR_WRAPPER_URL", "http://localhost:18090")
    # ⚠️ An ORIGIN, with no path. `config.mjs` resolves the same variable to `url.origin`,
    # so a value carrying a path would make this call hit `<path>/api/1.0/...` and get a
    # route-level 404 — which `answer-reach.py` accepts as a valid reach, certifying a
    # route never reached. `rstrip("/")` does not enforce that; `urlsplit` does.
    parts = urllib.parse.urlsplit(raw)
    base = f"{parts.scheme}://{parts.netloc}" if parts.scheme and parts.netloc else ""
    if not base:
        print(f"reach: SUPERVISOR_WRAPPER_URL {raw!r} is not an origin — no wrapper reach written", file=sys.stderr)
        return
    body = b'{"request_id": "answer-path-reach-sentinel", "behavior": "allow"}'
    try:
        # ⚠️ Built INSIDE the try: a malformed value raises ValueError here, and an
        # uncaught traceback from a background thread is not "reported and swallowed".
        request = urllib.request.Request(
            f"{base}/api/1.0/sessions/{urllib.parse.quote(session_id, safe='')}/answer",
            data=body,
            headers={"content-type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(request, timeout=10) as response:
            status = response.status
    except urllib.error.HTTPError as err:
        status = err.code
    except (urllib.error.URLError, OSError, ValueError) as err:
        print(f"reach: wrapper call failed ({err}) — no wrapper reach written", file=sys.stderr)
        return
    recorder = os.path.join(os.path.dirname(os.path.abspath(__file__)), "answer-reach.py")
    try:
        subprocess.run(
            [sys.executable, recorder, "--session-id", session_id, "--status", str(status)],
            check=False, capture_output=True, timeout=20,
        )
    except (OSError, subprocess.SubprocessError) as err:
        print(f"reach: recorder could not run ({err}) — no wrapper reach written", file=sys.stderr)


def arm(subject: str, branch: str, interval: int, resume: bool = False,
        beat: str = "head", vault: str = ".") -> int:
    """Record a re-arm. **Never** resumes a stood-down subject unless `resume` is set.

    ⚠️ **The arm does not touch `<slug>.stopped`, and that is the whole point.** An arm
    runs at EVERY round — it is the liveness reading, not a decision about the subject —
    so an arm that cleared the marker made taking a measurement destroy the evidence
    that the subject had deliberately stopped. Measured 2026-11-07: stood down at 12:13,
    read at 12:51, marker gone, the Fleet Manager read STALE and restarted the session at
    13:14. Only `--resume` — the explicit "this subject is being restarted" verb, passed
    by the two loop-start arms — clears it.
    """
    s = slug(subject, branch)
    write_atomic(path(s, "cadence"), f"{interval}\n")
    # Set when a `--resume` could not clear the page: the liveness beat is still
    # recorded, but the command reports failure rather than claiming a resume that
    # left the subject reading stopped.
    resume_failed = False
    # The tier marker, beside the cadence it belongs to: THIS process's session id,
    # which is the manager's because `--arm` runs inside the manager's own session.
    # `scripts/park-nudge.py` reads it to keep a worker-tier park mechanism off the
    # manager tier, where the pane — not a `defer_date` — is the only wake path.
    # ⚠️ Absent outside a Claude session (a drill, a test, a hand-run probe), where
    # there is no tier to record; the reader treats that as tier-unknown.
    session_id = os.environ.get("CLAUDE_CODE_SESSION_ID", "")
    if session_id:
        write_atomic(session_marker(subject, branch), f"{session_id}\n")
    # ⚠️ **The fleet tier's registration is written HERE, by the arm itself.** The
    # registration — not the cadence — is what `scripts/answer-path-check.py` reads, and
    # it refuses at that gate before it asks this script anything. So an arm that wrote
    # the cadence without the registration produced exactly the
    # registered-nowhere-but-armed state `commands/steps/re-arm.md` forbids, reached from
    # the OTHER arm site: `commands/fleet-loop.md`'s loop-start arm, which must pass
    # `--resume` and so cannot reuse the round's block. Measured 2026-12-05: seven flagged
    # agent rows were refused `answer-path` after a fleet loop had been armed. Writing it
    # here makes both arm sites register, and removes the doc step a loop can skip from
    # being the only thing that ever does.
    # ⚠️ **NON-FATAL, deliberately.** `arm()` is the liveness READING — the epochs it
    # records are what `observed_period()` measures — so a registration that cannot be
    # written must not destroy the cadence record. It reports and the arm still lands,
    # which leaves the session visibly UNREGISTERED rather than unarmed and unregistered.
    # ⚠️ Skipped outside a Claude session (a drill, a test, a hand-run probe), where there
    # is no session id to name the file with — the same condition `session_marker` uses.
    if branch == "fleet" and session_id:
        try:
            _fleet_register.write_registration(
                session_id, os.path.basename(os.path.abspath(vault))
            )
        except (OSError, ValueError) as err:
            print(f"registration not written: {err}", file=sys.stderr)
    # ⚠️ **Fire-and-forget, in a daemon thread.** `arm()` is the liveness READING: the
    # epochs it records are what `observed_period` measures, so a network call on this
    # path would lengthen every arm-to-arm gap by its own latency and drift the period
    # it is measuring. Measured 2026-11-13: an inline call moved an observed period from
    # 2250s to 2251s and broke a test that asserts exact seconds. The reach is
    # best-effort and must never delay or fail the reading.
    global _REACH_THREAD
    _REACH_THREAD = threading.Thread(target=emit_wrapper_reach, daemon=True)
    _REACH_THREAD.start()
    # A re-arm after a stand-down starts a NEW cadence sample: the outage gap is not
    # cadence. That cannot be inferred from the marker any more — the arm preserves it —
    # so `--stop` leaves a separate `.reset` epoch and this is the one arm that consumes
    # it. Consumed, not merely read: the SECOND arm after a stop must keep its history,
    # or `observed_period` would never return and every subject would sit on its
    # reported interval for ever.
    # The ring is rebuilt from (epoch, interval) PAIRS, never from `read_arms()`: that
    # returns epochs only, so rebuilding from it would strip every earlier line's
    # interval and the conditional floor in `observed_period()` could never fire on a
    # live subject. A legacy line keeps its single-column shape — inventing an interval
    # for it would floor a subject that never lengthened anything.
    reset_path, _ = resolve(s, "reset")
    has_reset = os.path.exists(reset_path)
    prior = [] if has_reset else read_arm_pairs(s)
    now = time.time()
    # `beat` arrives as a string ("head" / "tail"); store a bool so every entry in the
    # ring carries the same shape and `if b` cannot read "head" as marked.
    arms = (prior + [(now, interval, beat == "tail")])[-ARMS_KEEP:]
    # The ring keeps TWO columns: the tail marker moved to `<slug>.tail`, because a
    # session still running a pre-upgrade copy rebuilds this ring from two-tuples and
    # erases a third-column marker on every arm it takes. A legacy line (no interval)
    # keeps its single-column shape.
    #
    # The store is rebuilt from `arms`' own beat flags, so it stays bounded by
    # ARMS_KEEP — and those epochs SURVIVE the two-tuple rebuild, which is what makes
    # the marker outlive it. `read_arm_pairs` already ORs a stored marker into the
    # flag, so this is the union of store-marked and legacy column-marked arms,
    # pruned to the ring. Seeding from the store alone would be wrong: this writer
    # drops the legacy third column, so a pre-move marker not carried over here would
    # be erased by the very arm meant to preserve it.
    tail_keys = {f"{epoch:.0f}" for epoch, _, b in arms if b}
    if beat == "tail":
        tail_keys.add(f"{now:.0f}")
    write_atomic(path(s, "arms"), "".join(
        f"{epoch:.0f}\n" if iv is None else f"{epoch:.0f} {iv}\n"
        for epoch, iv, _ in arms
    ))
    write_tail_epochs(s, tail_keys)
    # BEFORE the reset is consumed, so a pre-split `.reset` is migrated (and reported)
    # rather than silently deleted by the consumption a line below.
    migrate_legacy(subject, s)
    if has_reset:
        try:
            os.remove(reset_path)
        except OSError:
            pass
    if resume:
        # ⚠️ The PAGE goes first. The marker is the legacy half and every current reader
        # prefers `running`, so removing the marker before a failed page clear would
        # leave the subject stopped with its marker already gone — an arm that reports
        # failure and cannot be retried from the same state.
        resume_reasons = page_resume(subject, branch)
        if resume_reasons:
            print(
                f"refused: page not cleared ({'; '.join(resume_reasons)}) — the subject would still read stopped",
                file=sys.stderr,
            )
            resume_failed = True
        else:
            stop_path, _ = resolve(s, "stopped")
            try:
                os.remove(stop_path)
            except FileNotFoundError:
                pass
    # An arm ENDS a sleep: the manager woke up (or a human woke it), so the marker that
    # suppressed the STALE report must not outlive the state it described.
    try:
        os.remove(path(s, "sleeping"))
    except FileNotFoundError:
        pass
    print(f"armed {s} interval={interval}s" + (" resumed" if resume else ""))
    return 1 if resume_failed else 0


def _page_run(subject: str, branch: str, verb: str, key: str, value: str = None):
    """One `vault-cli <kind> <verb> <subject> <key> [value]`. Returns None or a reason."""
    if branch not in ("task", "goal", "topic"):
        # The fleet tier has a marker and no page; that is not a failed write.
        return "no page for branch"
    argv = ["vault-cli", branch, verb, subject, key]
    if value is not None:
        argv.append(value)
    try:
        proc = subprocess.run(
            argv, check=False, capture_output=True, timeout=30, text=True,
        )
    except FileNotFoundError:
        # No `vault-cli` on this host (CI, a bare container): there is no page to read
        # or write, which is "absent", not a failed write.
        return "no page for branch"
    except (OSError, subprocess.SubprocessError) as err:
        return str(err)
    if proc.returncode != 0:
        detail = (proc.stderr or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % proc.returncode
    return None


def _page_set_ignoring(subject: str, branch: str, key: str, value: str):
    """`_page_run(set)` whose failure is reported but never raised."""
    reason = _page_run(subject, branch, "set", key, value)
    if reason:
        print(f"page {key} not written ({reason})", file=sys.stderr)


def _page_absent(reason: str) -> bool:
    """Is this failure "there is no such page", rather than "the write failed"?

    ⚠️ The distinction is load-bearing. A subject with no page — a drill, a test, a
    hand-run probe, a worker whose task was never filed — has nothing to stamp, and the
    marker is then the only stop source. Treating that as a write failure would make
    every such stop refuse. A page that EXISTS and refuses the write is the dangerous
    case, and only that one aborts.
    """
    return (
        "not found" in (reason or "").lower()
        or "no page for branch" in (reason or "").lower()
    )


def page_stand_down(subject: str, branch: str):
    """Stamp the page's stand-down fields. Returns a reason when `running` could not be written.

    ⚠️ **The marker file is no longer the only stop source.** `subject_state.go`'s
    `pageRunning` reads the page's `running` ahead of any marker, and a topic stop wrote
    no page field at all — so a stopped topic read awake. Writing `running: false` (and
    the legacy `stopped`/`stop_date` pair, which the pre-cutover readers still key on)
    here makes the stop visible to all of them.

    ⚠️ **`running` is written FIRST and its failure is returned.** Every current reader
    prefers it, so a `stopped: true` written before a failed `running: false` would leave
    a stale `running: true` that wins — the stop would read as running. The caller aborts.
    The legacy pair is written after it and is best-effort: it is the fallback, not the
    decision.
    """
    reason = _page_run(subject, branch, "set", "running", "false")
    if reason and not _page_absent(reason):
        return reason
    if reason:
        # No page to stamp: the marker is the only stop source, and it is written next.
        return None
    _page_set_ignoring(subject, branch, "stopped", "true")
    _page_set_ignoring(subject, branch, "stop_date", time.strftime("%Y-%m-%dT%H:%M:%S%z"))
    return None


def page_resume(subject: str, branch: str):
    """Clear the page's stand-down fields. Returns the reasons a clear failed.

    ⚠️ **Removing `<slug>.stopped` is not enough.** `task-standdown.py` and
    `goal-standdown.py` stamp `running: false` on the page, and `pageRunning` treats
    that as stopped ahead of any marker — so a resume that cleared only the file left
    the subject stopped, reading its own page.

    `running` is cleared FIRST: if it survives, the subject stays stopped whatever else
    the page says, so that is the failure worth reporting.
    """
    reasons = []
    for key in ("running", "stopped", "stop_date"):
        reason = _page_run(subject, branch, "clear", key)
        # A key already absent, and a page that does not exist, are both the state we
        # want — only a page that exists and refuses the clear is a failure.
        if reason and not _page_absent(reason):
            reasons.append(f"{key}: {reason}")
    return reasons


def write_standdown_marker(subject: str, branch: str, stamp_page: bool = True) -> str:
    """Write the deliberate-end marker (`.stopped` + `.reset`) for a subject; return the slug.

    The WRITER half of `stop()`, without the caller-liveness guard. `stop()` runs that guard
    because it is a manager standing ITSELF down, so it must refuse while it still has live
    spawned workers. A caller that has already established the TARGET's liveness — `close-worker.py`,
    closing a finished session — must not run it: the guard reads the CALLER's spawned workers,
    not the target's, so it would refuse on an unrelated count.

    Both callers share this one write so the path and shape cannot drift. `stopped_marker()` and
    every reader (`owner.py`, the crashed-managers card, `open-queue.py`, `adopt-orphans.py`) key on
    the `<branch>--<base>.stopped` path this produces, so a second writer that re-derived the
    name would be the silent drift the module's own docstring warns about.
    """
    s = slug(subject, branch)
    write_atomic(path(s, "stopped"), time.strftime("%Y-%m-%dT%H:%M:%S%z") + "\n")
    # The epoch an arm consumes to start a fresh cadence sample. Written here rather
    # than derived from the marker's mtime because the marker now OUTLIVES the arm, so
    # "when did this subject stop" and "has the history been reset" are two different
    # questions and the second must be answered once, not once per arm.
    write_atomic(path(s, "reset"), f"{time.time():.0f}\n")
    # The page half of the stand-down. Without it a topic stop (which wrote no page
    # field) and a resumed subject (whose page still said `running: false`) both read
    # the wrong way to the Go guard. Reported, not raised: `close-worker.py` reaches
    # this path for a cleanup whose own verdicts are the outcome. `stop()` passes
    # `stamp_page=False` and does the checked write itself, so the page is written once.
    if stamp_page:
        page_reason = page_stand_down(subject, branch)
        if page_reason:
            print(f"page running not written ({page_reason})", file=sys.stderr)
    migrate_legacy(subject, s)
    return s


def stop(subject: str, branch: str) -> int:
    # Refuse to stand a manager down while it still has live spawned workers: their
    # permission prompts park with it, and only it can release them. The join is the same
    # one close-worker's close guard uses (ledger + registry ∪ heartbeat); an unreadable
    # source refuses rather than standing down on no evidence. A caller with no session id
    # (a script or a test) skips the guard — there is no manager to protect.
    caller = os.environ.get("CLAUDE_CODE_SESSION_ID") or os.environ.get("CLAUDE_SESSION_ID")
    if caller:
        children = _close_worker.read_live_spawned_workers(caller)
        if children:
            # Positive evidence of live workers: refuse. The manager must close them first.
            print(
                f"refused: live-workers {', '.join(c[:8] for c in children)} — "
                f"{caller} still has {len(children)} live worker(s); a stand-down would "
                "leave them without an answer path",
                file=sys.stderr,
            )
            return 1
        if children is None:
            # Liveness unknown: the marker is LOAD-BEARING — it is what stops the keep-alive
            # restarting the subject — so write it and warn rather than skip it. Refusing
            # here would reintroduce the uncapped restart loop the marker exists to prevent.
            print(
                f"warning: liveness-unknown — {caller}'s live workers could not be counted; "
                "writing the stand-down marker unverified",
                file=sys.stderr,
            )
    # ⚠️ The page's `running: false` is the DECISION every current reader prefers, so a
    # failure to write it aborts the stop: the marker alone would be outranked by a
    # stale `running: true` and the subject would read as running. Stamped here, once —
    # `write_standdown_marker` is told not to repeat it.
    page_reason = page_stand_down(subject, branch)
    if page_reason:
        print(
            f"refused: page running not written ({page_reason}) — the stop would read as running",
            file=sys.stderr,
        )
        return 1
    s = write_standdown_marker(subject, branch, stamp_page=False)
    print(f"stopped {s}")
    return 0


def clear_standdown(subject: str, branch: str) -> int:
    """Clear a stand-down marker WITHOUT arming anything.

    The operator's explicit reopen. `--arm --resume` also clears the marker, but it is an
    arm: it records a liveness beat and starts a fresh cadence sample. That is the right
    act for a loop start and the wrong one for a reopen that is not starting a loop — the
    clear must be observable as a decision, not as a side effect of taking a reading.

    ⚠️ **Arms nothing.** No `.cadence`, no `.arms`, no `.session`, no `.reset` epoch. A
    clear that armed would be indistinguishable from a round's reading, and a reading
    that cleared the marker is exactly the 2026-11-07 defect (`docs/subject-resolution.md`).

    ⚠️ **Every twin goes.** `resolve()` returns the prefixed record first, so deleting only
    that would leave a legacy `<slug>.stopped` standing and the subject still stood down —
    `stopped_marker()` would then report the twin and `open-queue.py` would keep skipping.
    Both candidates are removed when present.

    Idempotent: a subject carrying no marker is a success, not an error — the operator
    asked for "not stood down", which is the state it is already in.
    """
    s = slug(subject, branch)
    # ⚠️ The PAGE goes first. The marker is the legacy half and every current reader
    # prefers `running`, so removing the marker before a failed page clear would leave
    # the subject stopped with its marker already gone — a reopen that reports failure
    # and cannot be retried from the same state.
    clear_reasons = page_resume(subject, branch)
    if clear_reasons:
        print(
            f"page not cleared ({'; '.join(clear_reasons)}) — the subject still reads stopped",
            file=sys.stderr,
        )
        return 1
    removed = []
    candidates = [path(s, "stopped")]
    base = legacy_base(s)
    if base:
        candidates.append(path(base, "stopped"))
    for candidate in candidates:
        try:
            os.remove(candidate)
            removed.append(candidate)
        except FileNotFoundError:
            pass
    print(f"cleared {s}" if removed else f"not stopped {s}")
    return 0


def stood_down_past(minutes: float, now: float | None = None) -> int:
    """Every subject whose stand-down is older than MINUTES: `<age-seconds>\\t<slug>`.

    The selection half of the stood-down-manager close. `--stop` writes the marker and
    `--arm` clears it, so this script already owns both the path and the timestamp
    format; a caller that globbed the state dir itself would re-derive both, and drift
    the moment either changed.

    ⚠️ **The marker's existence is not the population.** Measured 2026-11-09: 83
    `<slug>.stopped` markers in the state dir, 41 of them on pages still carrying a
    `claude_session_id`, and only **2** whose session the registry read LIVE — the
    marker outlives the session it describes. This verb answers "how long has this
    subject read STOPPED", which is the half the close leg needs; the caller must still
    join it to session liveness and to the page before acting.

    ⚠️ **`SLEEPING` never appears here, and that is the point.** A sleep writes
    `<slug>.sleeping`, not `<slug>.stopped`, so a date-gated manager cannot be selected
    however long it waits — the exclusion is structural, not a filter a caller must
    remember to apply.

    Order: oldest first, so a leg that acts on a prefix acts on the longest-standing
    stand-downs. Exit 0 whenever the scan completed — an empty list is a real answer.
    Exit 2 when the state dir cannot be read; never 0 on a failed scan.
    """
    now = time.time() if now is None else now
    bound = minutes * 60
    try:
        names = os.listdir(STATE_DIR)
    except OSError as e:
        print(f"state dir unreadable: {e}", file=sys.stderr)
        return 2
    rows = []
    for name in names:
        if not name.endswith(".stopped"):
            continue
        s = name[: -len(".stopped")]
        try:
            with open(os.path.join(STATE_DIR, name), encoding="utf-8") as fh:
                text = fh.read().strip()
            when = datetime.strptime(text, "%Y-%m-%dT%H:%M:%S%z").timestamp()
        except (OSError, ValueError):
            # An unreadable marker is not a close candidate: report it, never guess an age.
            print(f"unreadable stopped marker: {name}", file=sys.stderr)
            continue
        age = now - when
        if age > bound:
            rows.append((age, s))
    rows.sort(reverse=True)
    for age, s in rows:
        print(f"{int(age)}\t{s}")
    return 0


def gate_watched(s: str, now: float):
    """`(subject_age, loop_alive)` from the detached gate's heartbeats, or `(None, None)`.

    The detached sweep gate writes one `<base>.heartbeat` per subject on every tick,
    model-free. A goal manager has no model cadence any more, so its `.cadence` ages
    between gate wakes; the gate heartbeat is the live signal. `loop_alive` says whether
    ANY subject was ticked within `GATE_ALIVE` (a dead loop), and `subject_age` says how
    long ago THIS subject was ticked (a subject dropped from enumeration, whose old
    heartbeat would otherwise read as watched forever). The two are separate so the
    caller can tell "the gate is down" from "the gate is up but not watching this
    subject": the first must not restart-storm the tier, the second is a real lapse.

    ⚠️ **Known limitation: the match is by bare filename across every vault directory.**
    The liveness namespace is deliberately flat (see `STATE_DIR`'s note), and `classify`
    has no vault to scope by, so a same-named goal in another vault can keep this
    subject's heartbeat fresh for up to `GATE_SUBJECT_FRESH`. Bounded, not new.
    """
    base = s.split("--", 1)[1] if "--" in s else s
    subject_hb = None
    newest = None
    try:
        for vdir in os.listdir(GATE_LOOP_STATE_DIR):
            d = os.path.join(GATE_LOOP_STATE_DIR, vdir)
            if not os.path.isdir(d):
                continue
            for f in os.listdir(d):
                if not f.endswith(".heartbeat"):
                    continue
                try:
                    m = os.path.getmtime(os.path.join(d, f))
                except OSError:
                    continue
                newest = m if newest is None else max(newest, m)
                if f == f"{base}.heartbeat":
                    subject_hb = m if subject_hb is None else max(subject_hb, m)
    except OSError:
        return (None, None)
    if subject_hb is None or newest is None:
        return (None, None)
    return (int(now - subject_hb), (now - newest) <= GATE_ALIVE)


def work_age(s: str, now: float):
    """Seconds since the manager session last did anything, or None when it cannot be read.

    **This is the record's WORK SIGNAL, and it answers a different question from `age`.**
    `age` is the ROUND cadence — the age of `<slug>.cadence`, which `--arm` refreshes once
    per round. A manager does a great deal between rounds (answer an operator ask, approve a
    row, drive a gate, spawn a worker) and none of it arms, so `age` alone read 72 320 s of
    real work as a dead cadence on 2026-11-13, and the gate fallback read a session that had
    not rounded in three hours as `OK`. This signal is the second reading: the age of the
    manager's own transcript, which grows on every turn whether or not a round ran.

    ⚠️ **The transcript, not a marker, and not the gate heartbeat.** A marker would be an
    instruction the fleet has to follow, and this repo has already measured that an
    instruction the fleet does not follow is not a signal (`emit_wrapper_reach`). The gate
    heartbeat is the OTHER false reading: it proves the timer works, never that the manager
    did anything (the fleet-keepalive probe says the same of the fleet round). The transcript is
    the artifact the session writes by existing, so it needs no cooperation.

    `None` — never `inf` — means "cannot tell": no `<slug>.session`, an unreadable one, or
    no transcript under `PROJECTS_DIR`. That is distinct from a large age (a transcript that
    exists but has not moved), and the caller prints them differently (`work=none` vs
    `work=1234s`) so an unknown is never rendered as an idle reading.
    """
    marker, _legacy = resolve(s, "session")
    try:
        with open(marker, encoding="utf-8") as fh:
            sid = fh.read().strip()
    except OSError:
        return None
    if not sid or not SESSION_ID_SHAPE.fullmatch(sid):
        return None
    try:
        hits = glob.glob(os.path.join(PROJECTS_DIR, "*", f"{sid}.jsonl"))
    except OSError:
        return None
    if not hits:
        return None
    try:
        return int(now - max(os.path.getmtime(h) for h in hits))
    except OSError:
        return None


def read_session_marker(s: str):
    """The session id this subject's arm record names, or `None` when there is none.

    The same marker `work_age` reads, split out so the EXITED check and the work signal
    cannot disagree about which id the subject claims.
    """
    marker, _legacy = resolve(s, "session")
    try:
        with open(marker, encoding="utf-8") as fh:
            sid = fh.read().strip()
    except OSError:
        return None
    if not sid or not SESSION_ID_SHAPE.fullmatch(sid):
        return None
    return sid


def registry_holds(session_id):
    """`True`/`False`/`None` — does the identity registry still hold this id as non-dead?

    ⚠️ **`None` is "could not tell" and must never be read as death.** It is the same
    three-state `session-identity.read_registry` returns (`alive` is `True` / `False` /
    `None`), and the same rule `session-liveness.py` applies: only `False` is death.

    ⚠️ **`False` is not death either, on its own** — Claude Code deletes the registry row on
    exit, so an absent row covers a session that died AND one spawned moments ago. `classify`
    requires a second signal (an idle transcript) before it says EXITED, exactly as
    `_absent_licensed` does on the liveness path.
    """
    try:
        identity = _load_sibling("session-identity.py").read_registry()
    except Exception:  # noqa: BLE001 — an unreadable registry is UNKNOWN, never a death verdict
        return None
    if identity is None:
        return None
    keys = [k for k in identity if k.lower() == session_id.lower()]
    if not keys:
        return False
    return any((identity.get(k) or {}).get("alive") is not False for k in keys)


def classify(s: str, now: float, defer_date=None, running=None) -> tuple:
    """(state, detail) for one subject: OK, WORKING, LAPSED, IDLE, STALE, STOPPED, SLEEPING, UNARMED, INVALID, EXITED or WRONG-BRANCH.

    `OK` means a round ran inside the limit, and only that. Past the limit a moving
    transcript reads `WORKING` and an armed manager that produced nothing reads `IDLE`;
    neither is a lapse and nothing restarts either. Past the HARD CAP
    (`DECLARED_K x declared`) a moving transcript reads `LAPSED` — the manager is alive but
    will not be woken again, which is a lapse to report and still not a restart. Only
    `STALE` / `INVALID` are acted on.

    ⚠️ `UNARMED` and `INVALID` are different answers and must never be collapsed.
    `INVALID` means a record EXISTS and cannot be read — a probe failure, the
    manager's state is unknown. `UNARMED` means there is no record under either
    the prefixed or the pre-split name — no manager has ever armed this subject,
    which is a fact about the fleet, not a failure to measure it. Measured
    2026-10-20: every never-armed goal read `INVALID`, so a reader could not tell
    "needs a manager started" from "cannot tell".
    """
    stopped_path, stopped_legacy = resolve(s, "stopped")
    stopped = os.path.exists(stopped_path)
    # ⚠️ The page's `running` OUTRANKS the marker, exactly as it does in
    # `is_subject_stopped`. An explicit true is a re-arm, and a marker the old writer
    # left behind must not keep a re-armed subject stood down; an explicit false is a
    # stop even with no marker (a topic stop wrote no marker of its own). ABSENT leaves
    # the marker deciding, which is the pre-cutover behaviour. Measured 2026-12-10 on the
    # deployed build: without this, `--state` reported STOPPED for a page saying
    # `running: true`.
    if running is not None:
        running_value, running_present = running
        if running_present:
            stopped = not running_value
    # One epoch for the page gate, so every comparison below is float-vs-float and the
    # caller may hand in either shape.
    defer_epoch = None if defer_date is None else defer_date.timestamp()
    # SLEEPING, checked BEFORE the cadence age. A date-gated subject does not re-arm
    # until its instant, so its cadence file ages far past the stale limit by design —
    # measuring it as a lapse is the false STALE this state exists to remove. Once the
    # instant has PASSED the marker stops suppressing anything and the normal age
    # arithmetic runs, so a manager that failed to wake still reads STALE.
    until, until_text = read_sleep(s)
    if until is not None and now < until:
        return "SLEEPING", f"until {until_text} ({int(until - now)}s remaining)"
    # The page's `defer_date` is the SECOND date gate, and it is the one a stand-down is
    # actually set alongside: `/supervisor:stop` after `vault-cli goal set … defer_date`
    # is the documented "defer to the <date> and close this session" pair (see
    # `65 Runbooks/Manager - Defer a Goal and Stand Down Its Loop.md`), and it writes no
    # `.sleeping` marker at all. Passed in by `state()`, which is the only caller holding
    # both the page name and the vault root; the marker-only callers default it to None.
    if defer_epoch is not None and now < defer_epoch:
        return "SLEEPING", (
            f"defer_date until {iso(defer_epoch)} "
            f"({int(defer_epoch - now)}s remaining)"
        )
    # ⚠️ **Only the `defer_date` releases a stand-down — never a `.sleeping` marker.**
    # The two date gates are not interchangeable. `defer_date` is page frontmatter the
    # operator writes in the SAME act as `/supervisor:stop` (`vault-cli goal set …
    # defer_date` then `--stop`), so it is the one gate provably *set alongside* the
    # stand-down, and it is the only one whose expiry may release it.
    #
    # ⚠️ **A `.sleeping` marker is deliberately excluded, and folding it in is a
    # regression, not a widening.** `--arm` is what clears `.sleeping`, so an expired
    # marker routinely LINGERS on subjects that were slept for some unrelated reason —
    # it is leftover state, not a statement that this stand-down had an expiry. Letting
    # it release the stand-down meant any stale marker from a past sleep cycle could
    # resurrect a session the operator deliberately stopped, which is the exact harm this
    # state exists to prevent, arriving from the opposite direction. It also made
    # `--check` emit a false lapse for those subjects, because `--check` calls this with
    # no page data (`defer_date=None`) and would have read the leftover marker as a
    # passed gate. Measured 2026-11-17: the bot filed it as a blocking regression.
    #
    # The pre-instant half is unaffected: a FUTURE `.sleeping` still outranks the
    # stand-down and reads `SLEEPING` (the arm above), which resumes nothing.
    #
    # ⚠️ **The marker is NOT removed here.** A reading that deleted it would erase a
    # deliberate stand-down — the 2026-11-07 defect (`docs/subject-resolution.md`): a
    # round's liveness reading cleared the marker and the fleet restarted a session that
    # had deliberately stopped. An expired gate only stops the marker MASKING the reading;
    # `--arm --resume` remains the verb that clears it, and the marker stays observable
    # through `stopped_marker()` and `--stood-down-past`.
    #
    # Keyed on a PARSED instant, never on the marker file's existence: an unparseable
    # `defer_date` is not evidence that a gate passed, so it leaves the stand-down
    # standing — fail closed, never wake a stood-down subject on a read error.
    gate_passed = defer_epoch is not None and now >= defer_epoch
    if stopped and not gate_passed:
        return "STOPPED", (
            "marker present (legacy record)" if stopped_legacy else "marker present"
        )
    # A sleep marker that has EXPIRED (only `--arm` removes it) must stay STALE: the gate
    # cannot see a `defer_date` arrive (`manager-predispatch.digest_of` carries no
    # defer_date), so `topic-keepalive.py` recovers the manager off the STALE reading. The
    # gate-driven OK fallback below must not suppress that, or a date-gated goal manager
    # sleeps for ever.
    # Keyed on the FILE's existence, not the parsed instant: an unparseable `.sleeping`
    # marker reads as absent from `read_sleep`, and keying on the parse would let the
    # gate-driven fallback return OK for a date-gated goal the gate cannot wake. The file
    # existing is the fact that a sleep was recorded; its contents are only how long.
    sleep_path, _ = resolve(s, "sleeping")
    sleep_pending = os.path.exists(sleep_path)
    p, legacy = resolve(s, "cadence")
    try:
        with open(p, encoding="utf-8") as fh:
            interval = int(fh.read().strip())
        age = int(now - os.path.getmtime(p))
    except FileNotFoundError:
        return "UNARMED", "no cadence file under either name"
    except (OSError, ValueError) as exc:
        return "INVALID", f"unreadable cadence file ({exc})"
    # Measure against the manager's OBSERVED period, never the delay it reports. A
    # tick costs real time on top of the delay, so a limit built from the delay alone
    # sits below the true period and fires on a live manager every cycle. Measured
    # 2026-09-23: reported 300 s, real arm-to-arm 17 min — five false pushes in 32 min.
    #
    # ONE period, not two. A two-period limit reports a lapse only after the manager
    # has missed its next re-arm AND that whole cycle has elapsed again: the live
    # ledger shows every production report landing at 1860-2040 s against a 900-960 s
    # cadence, and a planted-lapse probe took 681 s on a 300 s cadence. One period
    # plus SLACK reports the first missed re-arm instead.
    #
    # ⚠️ BOUNDED. The observed period is learnt from the manager's own re-arms, so a
    # manager that stops rounding stretches it: every long gap raises the p90 and the
    # limit follows, until a manager silent for most of a day reads OK. The bound caps
    # what the observation may excuse, and it only ever lowers. The model-cadence tiers
    # are bounded by `DECLARED_K x declared`; the goal tier, whose declared interval is
    # not its cadence, by `GOAL_BOUND_K x observed` — a different multiple of a different
    # quantity, but the same principle: the cap must not grow with the observed period.
    period = observed_period(s)
    if s.startswith("goal--") and period:
        # The goal tier's cadence IS the observed period: the detached sweep gate is its
        # sole wake source, so an ageing `.cadence` between gate wakes is expected and the
        # declared interval is not the cadence. The cap moves to `GOAL_BOUND_K x observed`
        # (see that constant) and the limit follows one observed period, which is when the
        # next gate wake is due.
        # `period=` carries the OBSERVED value here, unlike the model-cadence branch: the
        # goal tier's cadence IS the observed period, and `answer-path-check.py` multiplies
        # it by two to size its reach window, which is then the same two-period detection
        # limit the bound uses. The cap goes in its own field.
        bound = GOAL_BOUND_K * period
        limit = period + SLACK
        basis = (
            f"period={int(period)}s(goal-tier observed)"
            f" bound={int(bound)}s({GOAL_BOUND_K}x observed)"
        )
    else:
        bound = DECLARED_K * interval
        if period and period > bound:
            # `period=` carries the BOUNDED value: `answer-path-check.py` sizes its reach window
            # from that field, so the unbounded observation goes in a field of its own.
            limit = bound + SLACK
            basis = f"period={bound}s(bounded {DECLARED_K}x declared) observed={int(period)}s"
        elif period:
            limit, basis = period + SLACK, f"period={int(period)}s(observed)"
        else:
            limit, basis = interval + SLACK, f"period={interval}s(reported)"
    if legacy:
        # Say so: a pre-split record is a manager that has not re-armed since the
        # split, and the age is measured against a file nothing will refresh.
        basis += " legacy-record"
    work = work_age(s, now)
    work_field = f" work={work}s" if work is not None else " work=none"
    detail = f"age={age}s limit={int(limit)}s {basis}{work_field}"
    # ⚠️ **EXITED covers the FRESH-cadence case only, and `age <= limit` is load-bearing.**
    # A `.cadence` file is written by `--arm` and nothing deletes it when the session exits, so
    # a manager that died minutes ago keeps a FRESH record and read `OK` — that masking is the
    # defect. Measured 2026-11-18: five flagged managers had exited while `--state` reported
    # `OK`, so the board showed them closed and the fleet showed them healthy.
    #
    # ⚠️ **A STALE cadence must keep reading STALE.** Every consumer acts on STALE / INVALID
    # only — the `--check` sweep, `topic-keepalive.py`'s restart and the crashed-managers card —
    # so claiming this population for EXITED would drop the very managers that need
    # restarting out of both the alert set and the restart set. EXITED is therefore the
    # narrow answer for a record that still looks healthy.
    #
    # ⚠️ **Agreement, not a single negative channel.** A missing registry row is not death:
    # Claude Code deletes the row on exit, so "no entry" also covers a session spawned moments
    # ago, and `docs/fleet-surface.md` records a live session whose row was removed. EXITED
    # therefore requires BOTH — no non-dead registry entry for the recorded id, AND a
    # transcript that has not moved for longer than the subject's own limit. A subject with no
    # `.session` marker, an unreadable registry, or a moving transcript is never EXITED.
    #
    # ⚠️ **A gate-watched goal manager is never EXITED, and this guard is not optional.** The
    # goal tier's liveness is its detached sweep gate, not a live model session: the gate holds
    # the subject between wakes, so an unregistered `.session` id and a still transcript are the
    # NORMAL state, not death. Without this, every gate-driven goal manager reads EXITED and the
    # IDLE branch below can never be reached — measured as a regression on the suite's own
    # `test_an_armed_but_unworking_goal_reads_idle_not_ok` the first time this branch was added.
    # The same predicate the IDLE branch uses, so the two cannot disagree about what "watched"
    # means.
    session_id = read_session_marker(s)
    if (
        age <= limit
        and session_id is not None
        and work is not None
        and work > limit
    ):
        # ⚠️ **`gate_watched` is called LAZILY, only for a subject that could otherwise be
        # EXITED.** It costs an `os.listdir` plus a `getmtime` per subject, and hoisting it
        # above the age test would pay that for every FRESH goal subject — the larger
        # population — to answer a question only the `age <= limit` branch asks. The IDLE
        # branch below keeps its own call; the two branches are disjoint age ranges, so a
        # single subject never pays twice.
        gate_subject_age, gate_loop_alive = (
            gate_watched(s, now) if s.startswith("goal--") else (None, None)
        )
        gate_held = bool(
            gate_loop_alive
            and gate_subject_age is not None
            and gate_subject_age <= GATE_SUBJECT_FRESH
        )
        if not gate_held and registry_holds(session_id) is False:
            return "EXITED", detail + (
                f" exited (fresh cadence, no NON-DEAD registry entry for "
                f"{session_id[:8]}; transcript idle {work}s)"
            )
    if age > limit:
        # A ROUND did not happen inside the limit — but a round is not the only thing a
        # manager does. `work` is the manager's transcript age, refreshed by ANY turn, so
        # this is the direction the record used to miss: a session working without a round
        # read STALE and could be restarted mid-work.
        # ⚠️ WORKING, never OK. The work signal proves the session is alive and busy, so
        # nothing may restart it mid-turn — but it is not running its loop, and `OK` said
        # it was. WORKING is its own word so every reader can tell the two apart; every
        # restart path acts on STALE / INVALID only, so it acts on neither.
        if work is not None and work <= limit:
            if age > bound:
                # ⚠️ **LAPSED, never WORKING, once the arm file is past the hard cap.** The
                # work signal proves the session is ALIVE and busy; it does not prove it will
                # ever round again. Past `DECLARED_K x declared` the manager has missed enough
                # re-arms that its next wake is not coming, and calling that WORKING is how a
                # manager that stopped arming stayed invisible: measured 2026-11-15, seven
                # goal-manager loops sat dead for up to 15 hours while every keep-alive round
                # counted a fresh `work=` as healthy. LAPSED is deliberately NOT in any restart
                # set (`topic-keepalive.py` acts on STALE / INVALID only), so this names the
                # lapse without reintroducing the mid-turn restart WORKING exists to prevent.
                return "LAPSED", detail + f" lapsed (no round past the cap; work {work}s ago)"
            return "WORKING", detail + f" working (no round; work {work}s ago)"
        # Goal tier only: the detached sweep gate is its sole wake source, so an ageing
        # `.cadence` between gate wakes is expected, not a lapse. A fresh gate heartbeat
        # means the manager is watched; without it, STALE stands. An EXPIRED sleep marker
        # is the exception (see above): it stays STALE so `topic-keepalive.py` recovers it.
        if s.startswith("goal--") and not sleep_pending:
            subject_age, loop_alive = gate_watched(s, now)
            if loop_alive and subject_age is not None and subject_age <= GATE_SUBJECT_FRESH:
                # ⚠️ IDLE, never OK. A gate tick proves the TIMER works and that this
                # manager will be woken; it proves nothing about whether the manager has
                # produced anything. `OK` here was the false reading — the gate can poll
                # every 15 minutes for 20 hours while no round runs, and the topic tier
                # then counts a slot that produces nothing as healthy. IDLE says exactly
                # what is true: armed and watched, but no round and no work.
                return "IDLE", detail + (
                    f" gate-driven (gate tick {subject_age}s ago; no round, no work)")
            if loop_alive is False:
                # The gate is down: the manager cannot be woken, but restarting it will not
                # help, and reporting STALE here turns one dead gate into an uncapped
                # restart storm across the tier. The gate's own stale watcher alerts on the
                # outage; this reading names it without acting on it.
                # ⚠️ IDLE, never OK: no round and no work ran, and nothing will wake it
                # while the gate is down. IDLE is never restarted, so the storm stays shut.
                return "IDLE", detail + " gate-down (no gate tick in the window; no round, no work)"
        return "STALE", detail
    return "OK", detail


def emit_lapse(state: str, subject: str, detail: str, entry: dict) -> None:
    """Print ONE emission of an owed lapse, marking a retry of an earlier one.

    ⚠️ The FIRST emission of a crossing is the firing; every later one is a RETRY of
    that same firing and carries `retry=1`. Both are printed and both exit 10 — the
    sender must keep retrying — but a consumer counting FIRINGS now gets one per
    episode instead of one per poll, which is the whole difference between a failure
    rate and a poll count.

    ⚠️ `retry=1` is a TRAILING token, never a prefix. The sender matches the kind in
    field 1 (`isLapseKind` in `bborbe/claude-wrapper/pkg/manager_liveness.go`, which
    admits STALE / INVALID / RECOVERED-PENDING / STOPPED) and reads the subject from
    field 2; a `RETRY STALE …` spelling would satisfy every test here and silently drop
    every retry from delivery.

    One home for all three call sites: the STALE branch, the RECOVERED-PENDING branch
    and the STOPPED branch print the same line shape, and a marker added to only one of
    them would leave the others inflating the count it exists to fix.
    """
    entry["emits"] = int(entry.get("emits", 0)) + 1
    retry = " retry=1" if entry["emits"] > 1 else ""
    print(f"{state} {subject} {detail} crossing={iso(entry['detected_at'])}{retry}")


def stood_down_age(s: str, now: float):
    """Seconds since this subject's `.stopped` marker was written, or None.

    The marker's mtime is the stand-down instant: `--stop` writes the file, and only
    `--arm --resume` / `--clear-standdown` remove it, so its age is how long the
    operator's deliberate stop has stood. `None` means the marker vanished between
    `classify()` and here (a resume raced the poll), which is not evidence of an age.
    """
    marker, _legacy = resolve(s, "stopped")
    try:
        return int(now - os.path.getmtime(marker))
    except OSError:
        return None


def check(now: float = None) -> int:
    now = time.time() if now is None else now
    try:
        names = sorted(f[: -len(".cadence")] for f in os.listdir(STATE_DIR) if f.endswith(".cadence"))
    except FileNotFoundError:
        names = []
    # ⚠️ A pre-split record is superseded the moment its prefixed twin exists. Without
    # this skip, every manager that migrated leaves its old flat record behind and
    # `--check` reports it STALE forever while the manager is healthy — the same false
    # alarm `migrate_legacy` prevents on the write side, kept here as the read-side guard
    # for a record an older release already wrote and nothing will ever re-arm.
    prefixed_bases = {
        n.split("--", 1)[1] for n in names if "--" in n
    }
    names = [n for n in names if "--" in n or n not in prefixed_bases]
    notified = read_notified()
    before = dict(notified)
    pending = read_pending()
    before_pending = {k: dict(v) for k, v in pending.items()}

    turned_stale = False
    still = set()
    for s in names:
        state, detail = classify(s, now)
        if state in ("STALE", "INVALID"):
            still.add(s)
            # ⚠️ A pending entry recorded BEFORE the subject's last re-arm describes a
            # lapse the manager has already come back from; the newer lapse supersedes
            # it. Without this, a subject that armed while its report was owed would
            # keep re-announcing the old crossing.
            if s in pending and pending[s]["detected_at"] < last_arm(s):
                del pending[s]
            if s not in pending and (s not in notified or notified[s] < last_arm(s)):
                pending[s] = {
                    "detected_at": now,
                    "detail": detail,
                    "attempts": 0,
                    "last_error": None,
                    "emits": 0,
                }
            if s in pending:
                # ⚠️ Re-emitted on EVERY poll until a delivery is acked. This is the
                # retry: the transport is a network call that fails routinely, and a
                # single failed send used to mark the lapse reported for ever.
                emit_lapse(state, s, detail, pending[s])
                turned_stale = True
        elif state == "STOPPED":
            # ⚠️ **A deliberate stand-down IS reported, but only past two of its own
            # periods.** `classify()` returns STOPPED for a subject carrying a `.stopped`
            # marker, and until this branch existed `check()` acted only on STALE /
            # INVALID — so a stood-down manager was observable through `--state` and
            # invisible to the notification path, which is why every forced-lapse probe
            # was voided: nothing pushed the condition, so nothing acted on it.
            #
            # ⚠️ **The threshold is what keeps a stand-down from reading as a failure.**
            # `--stop` is a deliberate act, so the subject is stood down the instant the
            # marker is written; reporting it at once would fire on every ordinary
            # stand-down. Two observed periods is the grace that lets the operator's own
            # decision stand before the fleet is told it is still standing.
            #
            # ⚠️ **A stand-down is NOT a lapse, and must never be counted as one.** The
            # line carries the `STOPPED` token, never `STALE`; the pending entry carries
            # `kind="stopped"` so a resume that ends the episode is dropped rather than
            # re-emitted as `RECOVERED-PENDING`. The `retry=1` discipline is shared with
            # `emit_lapse()`: the first poll of a crossing is the firing, every later one
            # is a retry.
            age = stood_down_age(s, now)
            period = observed_period(s) or declared_interval(s)
            threshold = 2 * period if period else None
            if age is not None and threshold is not None and age > threshold:
                still.add(s)
                # ⚠️ **Always NORMALISE to a stopped episode — never reuse an owed LAPSE
                # entry.** A subject can lapse (its report still owed) and then be stood
                # down inside the ack window; reusing that entry would print the
                # stand-down with the lapse's `crossing=` and leave `kind=None`, so the
                # later resume would emit `RECOVERED-PENDING` — the very "a stand-down is
                # not a lapse" invariant this branch exists to hold.
                if s in pending and pending[s].get("kind") != "stopped":
                    del pending[s]
                if s not in pending and (s not in notified or notified[s] < last_arm(s)):
                    pending[s] = {
                        "detected_at": now,
                        "detail": detail,
                        "attempts": 0,
                        "last_error": None,
                        "emits": 0,
                        "kind": "stopped",
                    }
                if s in pending:
                    emit_lapse(
                        "STOPPED",
                        s,
                        f"{detail} age={age}s threshold={int(threshold)}s",
                        pending[s],
                    )
                    turned_stale = True
            elif (
                s in pending
                and pending[s].get("kind") == "stopped"
                and pending[s].get("emits", 0) == 0
            ):
                # Drop only an UN-EMITTED stopped episode that is no longer reportable.
                # An episode already emitted and still awaiting ack is kept, so a marker
                # mtime reset (a repeated `--stop` rewrites the file) cannot silence a
                # delivery that is still owed — it resumes as a `retry=1`, not a new
                # crossing.
                del pending[s]
        elif s in pending:
            if pending[s].get("kind") == "stopped":
                # A stand-down that ended is not a recovered lapse: the operator withdrew
                # a deliberate stop, so there is nothing to recover and nothing owed.
                del pending[s]
            else:
                # The manager came back before anyone was told. The lapse still happened and
                # the operator is still owed the report, so it stays owed — but saying STALE
                # would be a lie, so it is named for what it is.
                emit_lapse("RECOVERED-PENDING", s, detail, pending[s])
                turned_stale = True
        elif s in notified:
            print(f"RECOVERED {s} {state} {detail}")
            del notified[s]
    notified = {k: v for k, v in notified.items() if k in still}
    if notified != before:
        write_notified(notified)
    if pending != before_pending:
        write_pending(pending)
    return EXIT_STALE if turned_stale else 0


def main() -> int:
    ap = argparse.ArgumentParser(description="Model-free manager-loop liveness.")
    mode = ap.add_mutually_exclusive_group(required=True)
    mode.add_argument("--arm", action="store_true", help="record a re-arm (manager, every tick)")
    mode.add_argument("--stop", action="store_true", help="mark a deliberate stand-down")
    mode.add_argument(
        "--clear-standdown",
        action="store_true",
        dest="clear_standdown",
        help="clear a stand-down marker and arm NOTHING — no cadence, no arms, no "
             "session, no reset epoch. The explicit reopen; `--arm --resume` also "
             "clears the marker but records a liveness beat, which is the wrong act "
             "for a reopen that is not starting a loop",
    )
    mode.add_argument("--check", action="store_true", help="report subjects that turned stale")
    mode.add_argument(
        "--stood-down-past",
        metavar="MINUTES",
        type=float,
        help="every subject whose <slug>.stopped marker is older than MINUTES -> "
             "`<age-seconds>\\t<slug>`, oldest first. The selection half of the "
             "stood-down-manager close; a sleep writes .sleeping, so SLEEPING is "
             "excluded structurally. Exit 0 whenever the scan completed, 2 when the "
             "state dir cannot be read",
    )
    mode.add_argument(
        "--sleep",
        action="store_true",
        help="record a sleep until --until (a date-gated subject, waiting on its own clock)",
    )
    mode.add_argument(
        "--state",
        action="store_true",
        help="print ONE subject's state: OK / WORKING / IDLE / STALE / STOPPED / SLEEPING / "
             "UNARMED / INVALID / EXITED / WRONG-BRANCH, with `work=` (the work signal) in the "
             "detail; EXITED = the arm record names a session the identity registry no longer "
             "holds AND whose transcript has stopped moving, so a fresh `.cadence` cannot mask "
             "a manager that died; WORKING = no round inside the limit but the manager's transcript moved "
             "(never restarted); IDLE = armed but no round and no work, gate-watched or "
             "gate-down (never restarted); "
             "exits 3 (stdout empty) for a subject with no record and no page",
    )
    mode.add_argument(
        "--delivered",
        metavar="SLUG",
        help="ack a lapse as DELIVERED — only this stops --check re-emitting it",
    )
    mode.add_argument(
        "--failed",
        metavar="SLUG",
        help="record one failed delivery attempt for SLUG (needs --error)",
    )
    ap.add_argument("--error", help="the transport error --failed records")
    ap.add_argument("--pid", help="--failed: the sender's pid, so the record names its producer")
    ap.add_argument("--row-ts", dest="row_ts", help="--failed: the ledger row's timestamp")
    ap.add_argument("--subject", help="the goal or topic name")
    ap.add_argument(
        "--topic",
        dest="topic_alias",
        help="DEPRECATED alias for --subject, kept so an armed loop's wakeup prompt "
             "from a pre-0.187 release keeps working",
    )
    ap.add_argument(
        "--branch",
        choices=BRANCHES,
        help="goal | topic | fleet | task — auto-detected when omitted (existing record, then the vault's pages)",
    )
    ap.add_argument(
        "--vault",
        default=".",
        help="vault ROOT: auto-detects --branch, and --state's page test for a subject with no record",
    )
    ap.add_argument(
        "--resume",
        action="store_true",
        help="with --arm: ALSO clear a stand-down marker. The one verb that resumes a "
             "stood-down subject; a round's ordinary liveness arm must never pass it",
    )
    ap.add_argument(
        "--beat",
        choices=("head", "tail"),
        default="head",
        help="with --arm: `head` (the default, the round's opening write) or `tail` "
             "(the round's closing write). Only the period reads the marker: a tail "
             "beat's gap is intra-round and is excluded from observed_period()",
    )
    ap.add_argument("--interval", type=int, help="the ScheduleWakeup delay just armed, seconds")
    ap.add_argument(
        "--until",
        help="the ISO 8601 instant a sleep ends (with --sleep) — the earliest defer_date",
    )
    a = ap.parse_args()
    if a.topic_alias and not a.subject:
        a.subject = a.topic_alias
        print("--topic is deprecated; use --subject", file=sys.stderr)
    elif a.topic_alias and a.subject and a.topic_alias != a.subject:
        ap.error("--topic and --subject disagree")
    if a.stood_down_past is not None:
        if a.stood_down_past <= 0:
            ap.error("--stood-down-past needs MINUTES > 0")
        return stood_down_past(a.stood_down_past)
    if a.check:
        return check()
    if a.delivered:
        return delivered(a.delivered)
    if a.failed:
        if not a.error:
            ap.error("--failed needs --error (the transport error it records)")
        return failed(a.failed, a.error, pid=a.pid, row_ts=a.row_ts)
    if a.state:
        if not a.subject:
            ap.error("--state requires --subject (or the deprecated --topic)")
        return state(a.subject, a.branch, a.vault, time.time())
    if not a.subject:
        ap.error("--subject (or the deprecated --topic) is required with --arm/--stop/--sleep/--clear-standdown")
    a.branch = a.branch or detect_branch(a.subject, a.vault)
    if a.arm:
        if not a.interval or a.interval <= 0:
            ap.error("--arm needs --interval > 0")
        code = arm(a.subject, a.branch, a.interval, resume=a.resume, beat=a.beat,
                   vault=a.vault)
        # Bounded join so the reach lands before the CLI exits, without the network call
        # sitting on the arm's own path.
        join_reach_thread()
        return code
    if a.clear_standdown:
        # The explicit reopen. Deliberately NOT an arm: an arm is the round's liveness
        # reading, and a reading that cleared the marker erased the stand-down (measured
        # 2026-11-07). This verb exists so the clear can be a decision of its own.
        return clear_standdown(a.subject, a.branch)
    if a.resume:
        # Resuming is an ARM, never a stop: the flag clears a marker, so silently
        # ignoring it on `--stop` would leave the operator believing they had resumed.
        ap.error("--resume only applies with --arm")
    if a.sleep:
        if not a.until:
            ap.error("--sleep needs --until <ISO 8601 instant>")
        return sleep(a.subject, a.branch, a.until)
    return stop(a.subject, a.branch)


if __name__ == "__main__":
    sys.exit(main())
