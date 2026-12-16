#!/usr/bin/env python3
"""Per-round receipt for manager loops: make a round that skipped its steps visible.

`commands/goal-drive.md` is a router map — it names the steps and the condition
under which each is read, and carries no mechanical check that any of them ran. A
round can therefore arm its wakeup, run `manager-liveness --arm`, count the
task-file boxes and render exactly like a full one: `manager-liveness --check`
proves only that the WAKEUP was armed, never that the round did its work.

Measured 2026-10-17 (goal manager session 956f6f82): from 18:01 to 21:50 local the
session made 15 `ScheduleWakeup` calls and **0** `Agent` dispatches and **0**
`Monitor` arms — the sweep leg never ran and neither watcher was armed — while a
worker held an in-tab question for 34+ minutes unrelayed. Nothing in the round's own
output distinguished it from a full one.

This script is that check. The round records the artifact each load-bearing step
produced; the tail re-arm reads the receipt back and prints
`INCOMPLETE ROUND — skipped: <step> — <why>` for every field that does not resolve
to an artifact produced THIS round.

Three verbs, one receipt per subject. `--subject` is an alias for `--topic` (the fleet
tier's name for it), and `--branch` selects the tier: `""` (the default) is the goal or
topic round, `fleet` is the fleet round, whose slug carries the branch exactly as
`manager-liveness` writes it (`fleet--fleet-manager`).

  --start  --topic T            begin a round: writes `round_started_at` and clears
                                every field, so a receipt can only ever describe the
                                round that wrote it. Run at the tick's head. It also
                                records `window_started_at` — the PREVIOUS round's end,
                                read from the receipt before this write replaces it —
                                which is the artifact window's floor.
  --record --topic T --step S --path P
                                step S produced artifact P. Steps are `needs-you`
                                (the file the round persisted
                                `who-needs-me.py --section needs-you` to), `sweep`
                                (the sweep reader's payload), `watcher` (the
                                tracked-set arm's `events.jsonl`) and `readings`
                                (the `<slug>.readings` document
                                `scripts/round-readings.py` writes).
                                The **fleet tier** (`--branch fleet`) owes a different
                                pair instead: `re-arm` (the `fleet--<subject>.arms` ring
                                `manager-liveness --arm` appends to) and `digest` (the
                                sweep reader's rendered payload under
                                `~/.claude/state/fleet-handback/`).
  --sweep-seconds N --subject T --branch fleet
                                the sweep leg's own dispatch-to-return wall clock, in
                                seconds, recorded at the receipt's top level (a
                                MEASUREMENT, not a step artifact: it never reaches
                                `fields`, and `--start` clears it with the round). Refused
                                when no round is open or N is not finite and
                                non-negative -- a guessed `0` would read as a fast sweep.
                                The fleet round measures it and carries `sweep_seconds=`
                                on its hand-back; `scripts/fleet-sweep-budget.py` bounds the
                                sweep's share of the round's limit.
  --check  --topic T            validate against the round window. Prints
                                `INCOMPLETE ROUND — skipped: <step> — <why>` per
                                unresolved field and exits 11 if any; prints nothing
                                and exits 0 on a full round. A step the round recorded
                                whose upstream producer refused (`<TOOL>-REFUSED:`) is
                                NOT a skip: it prints `REFUSED LEG — refused: <step> —
                                <token>` and, when every unresolved leg is a refusal,
                                exits 15. A round whose sole defect is a refusal is
                                complete, so it never prints `INCOMPLETE ROUND`. Run at
                                the tail re-arm, validating the round that just ran.

The spend-per-change readout — the round's own `tokens spent ÷ cells moved` line:

  --tokens  --topic T           print the COMPLETED PREVIOUS round's output-token
                                spend: the parent transcript PLUS
                                `<session-id>/subagents/*.jsonl`, windowed
                                `previous_round_started_at` → `previous_round_ended_at`
                                (one-tick lag — a same-instant window cannot see the
                                current turn's own spend) and deduped by
                                `message.id`. `n/a (baseline)` on the first tick;
                                refuses when the receipt carries no previous round end,
                                because the window would then be the idle gap, not a round.
  --snapshot --topic T          copy the tier's sweep payload (`manager-predispatch/
                                <slug>.table` on the goal tier, `manager-receipts/
                                <slug>.sweep` on the topic tier) to `<payload>.prev` —
                                run at the sweep leg's HEAD, BEFORE the leg rewrites it.
  --count   --topic T           print the moved-row count: goal rows whose
                                `Status`/`Phase`/`Met` changed since `.prev`;
                                `n/a (baseline)` on the first tick, never `0`.
                                Run AFTER the sweep and BEFORE the print.

Two more verbs carry the topic round's keep-alive, a CONDITIONAL step owed only for a
verdict the round actually read:

  --record-verdict --topic T --goal G --vault V --verdict resume|restart --session ID
                                written by the round when it reads the verdict; the Go
                                keep-alive tick writes no receipt, never record by hand.
  --record-outcome --topic T --goal G --outcome O
                                what the round did: `executed`, `refused:<token>` or
                                `deferred:busy-target`. `executed` resolves only
                                against the work's own record inside the round window
                                — the `--record-resume` stamp for a resume, a
                                `kind=spawn` exit record for a restart — so writing
                                the word alone does not clear the step.

**A field resolves only when its artifact proves the step RAN, not that a path
exists.** The file must sit inside the round window AND carry the producer's own
shape: a `touch`ed empty file, an arbitrary non-empty string and a round-written
stub all fail. Existence-plus-recency is satisfied by the very shortcut this check
exists to catch — measured by audit 2026-10-18, where a probe keyed on mtime passed
against a round that never ran the read.

**The window is `previous round's end → now`, not `round_started_at → now`.** A
round's steps run in whatever order the round runs them, and `--start` is one more
event in that order rather than a guarantee that it came first. Judging artifacts
from `round_started_at` alone reported a round that ran every step as `INCOMPLETE`
whenever a leg wrote before `--start` — measured 2026-11-26 (session 1bce19d2):
readings 11:37, sweep 11:41, `--start` 11:44, all three named "not produced this
round". `--start` therefore records the previous round's end (the explicit
`round_ended_at` when there is one, else the receipt's own last write, captured
before the new write) and the floor is that value. The floor is exclusive, so an
artifact re-recorded after a `--start` still fails — `--start` clearing `fields` is
what keeps a round from being judged on a previous round's paths, and the window
keeps it from being judged on a previous round's bytes.

**The honest bound.** The receipt is written by the round, so no probe here can tell
a fabricated receipt from a real one — only raise what fabrication costs. What the
check does guarantee is that a round cannot skip a step *silently*: omitting it is
now a visible act rather than an invisible one.

Staleness is `manager-liveness`'s rule, applied to this round: the SAME
`observed_period()` and the SAME `SLACK`, IMPORTED from that file rather than
restated here. The limit is `period + SLACK` — 1x the observed period plus 180 s —
falling back to `interval + 180` when there is too little history.

**One rule, one definition.** Until 2026-10-21 this file carried its own basis while
its docstring asserted that the two checks were aligned, and the assertion was false in
three ways: the multiple was `2x` against liveness's `1x`; the slack was 60 s against
liveness's 180 s; and the statistic was the UPPER median (`gaps[len//2]`) against the
true `median()`, which differs on every even gap count — so even the number being
multiplied was not the same one. (Liveness's period is the p90 capped at `PERIOD_CAP` x
that median, not the median itself.) Measured 2026-10-21 over the retained `.arms`
history, the two limits differed on 46 of 46 subjects, and the band between them was
the defect: a manager liveness had already called stale could still have its round's
fields judged current. The receipt now imports the rule, so agreement holds by
construction rather than by assertion.
"""
import argparse, datetime, glob, importlib.util, json, math, os, re, subprocess, sys, time

STATE_DIR = os.path.expanduser(os.environ.get("MANAGER_RECEIPT_STATE_DIR") or os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "manager-receipts",
))
# Where a round's legs leave their payloads and the delegate leaves its hand-back.
# The same directory the step files name; overridable so a test never touches the real one.
HANDBACK_DIR = os.path.expanduser(os.environ.get("MANAGER_HANDBACK_STATE_DIR") or os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "fleet-handback",
))
EXIT_SKIPPED = 11
# The debt's own code, distinct from EXIT_SKIPPED so a leg chained `--debt && <leg>`
# is stopped by a debt it owes rather than by a verdict it cannot act on.
EXIT_DEBT_OPEN = 12
# A round is still IN FLIGHT: both `--start` and `--finish` refuse with this code, so a
# caller can tell "the round is still running" from "the round is broken". Distinct from
# EXIT_SKIPPED because the caller's response differs: skipped means act on a defect,
# in-flight means take no reading and re-arm.
EXIT_IN_FLIGHT = 13
# The round's time bound is spent: a delegate that sees this must stop dispatching legs
# and hand back, marking every leg not yet returned as `not-run`. Distinct from
# EXIT_IN_FLIGHT — this one is the DELEGATE's brake, not the manager's.
EXIT_BUDGET_SPENT = 14
# A leg RAN and its upstream producer refused, which is not the round skipping work.
# Distinct from EXIT_SKIPPED because the caller's response differs: a skip means the
# round owes that step and must be repaired, while a refusal is a documented, correct
# producer behaviour the round honoured — the round is not broken, the transport is.
# Measured 2026-11-17/18: `who-needs-me.py --section needs-you` timed out and wrote
# `WHO-NEEDS-ME-REFUSED: …`; the round recorded that file, did not arm a Monitor on it
# and rendered every feed cell `unread`, and `--check` still called it a skip.
EXIT_REFUSED = 15
# The round ran past its OWN duration budget. A third state, distinct from every code
# above: it is neither a skip (the round may have written every step), nor a refusal
# (no upstream producer refused), nor `EXIT_BUDGET_SPENT` (14 — the DELEGATE's in-round
# brake, measured from the live clock, not a retrospective verdict on a finished round).
# The round is STALLED: it ran longer than this subject ever runs.
EXIT_OVER_BUDGET = 16
# The round ran past its duration budget AND recorded no sweep artifact. A fourth
# state: distinct from `EXIT_OVER_BUDGET` (16 — the round produced its sweep, just
# slowly) and from `EXIT_SKIPPED` (11 — a round that owes a step inside its budget).
# The round was over budget and its sweep produced nothing at all.
EXIT_NO_ARTIFACT = 17

# The positive marker a skipped round prints.
#
# It is POSITIVE on purpose. The rounds measured on 2026-10-31 that skipped their
# digest already omitted `Snapshot written` from their render, so an absence-based
# signal would have passed on exactly the rounds this one exists to catch. This
# string cannot exist at the pre-change revision, which is what makes it evidence.
SENTINEL = "INCOMPLETE ROUND"

# The positive marker a round prints when the ONLY unresolved legs are upstream
# refusals. Deliberately NOT `SENTINEL`: a round whose sole defect is a refusal is
# complete and correct, and reporting it as `INCOMPLETE ROUND` is the conflation this
# distinction exists to end (measured 2026-11-17, round 472).
REFUSED_SENTINEL = "REFUSED LEG"

# The positive marker a round prints when it exceeded its own duration budget.
#
# Deliberately NOT `SENTINEL`, and that distinction is the whole point: the lapsed
# branch at `check()` exists because a round that did its work in a normal span was
# called `INCOMPLETE ROUND` purely for an old start (measured 2026-12-12, start
# 11 439 s old). This marker makes the opposite claim — the round's own span was too
# long — so reusing `SENTINEL` would re-open exactly the conflation that repair closed.
OVER_BUDGET_SENTINEL = "ROUND OVER BUDGET"

# The positive marker a round prints when it ran past its budget and recorded no sweep
# artifact at all. Deliberately NOT `SENTINEL` and NOT `OVER_BUDGET_SENTINEL`: the round
# is not merely incomplete (a short round with no sweep is `INCOMPLETE ROUND`) and not
# merely slow (a sweep that landed after a long run is `ROUND OVER BUDGET`) — it ran
# long and its sweep produced nothing.
NO_ARTIFACT_SENTINEL = "NO-ARTIFACT ROUND"

# The refusal a producer emits instead of its normal payload: `<TOOL>-REFUSED: <why>`.
# `who-needs-me.py` documents exactly this prefix (`WHO-NEEDS-ME-REFUSED:`), and the
# convention is general — a producer that cannot certify its output refuses rather than
# printing a feed that would read as an empty queue.
_REFUSAL_LINE = re.compile(r"^[A-Z0-9][A-Z0-9-]*-REFUSED:")

# The steps whose artifacts the receipt must name. Order is the print order.
#
# `readings` is step 2's own output — `scripts/round-readings.py` writes the four
# verdict families to `<slug>.readings`. It is the step the 12:17 round skipped while
# still rendering a complete-looking table, so it is the one this receipt most needs
# to name.
STEPS = ("needs-you", "sweep", "readings", "drive")

# The steps a TOPIC round owes, and the reason this tuple exists at all.
#
# `steps_for()` used to return `STEPS` for every non-fleet round, so one list judged a
# goal round and a topic round alike. The two are not alike — the fleet tier's own comment
# below names the same failure mode — but since 2026-11-24 the topic round DOES owe a
# `drive` leg: its row 5 dispatches `agents/topic-drive-act.md`, which drives each declared
# goal's rows through `agents/goal-drive.md`. A topic round that skips that dispatch renders
# a complete-looking table while driving nothing, so `drive` is a member here; dropping it
# would be exactly the permanent-false-green this check exists to prevent.
#
# `sweep` stays IN this tuple. The topic round sweeps every tick (`commands/topic-drive.md`
# row 3), so dropping the step would let a round that skips its sweep report complete.
TOPIC_STEPS = ("needs-you", "readings", "sweep", "drive")

# The fleet round's own two load-bearing steps, in their own tuple rather than appended
# to STEPS. A goal or topic round owes no digest, so a shared tuple would make every such
# round report `skipped: digest` forever — a permanent false red on a healthy round, which
# is the failure mode this whole check exists to avoid. The fleet round is the only tier
# that owes both a per-round arm and a per-round digest.
FLEET_STEPS = ("re-arm", "digest")
ALL_STEPS = STEPS + FLEET_STEPS

# The tiers a round can belong to. This is NOT `BRANCHES`: `branch` is interpolated into
# the state slug by `slug()`, so a third branch value would re-key every receipt already
# on disk from `<base>` to `topic--<base>` and orphan it. The tier therefore selects the
# step tuple only, and never reaches `slug()`.
TIERS = ("goal", "topic")

# The branches this receipt knows: `""` (the goal/topic tier, which carries no prefix) and
# `fleet`. `manager-liveness:110-112` validates its own set before building the same
# slug, and this module mirrors the validation so an unknown branch cannot interpolate into
# the state path.
#
# ⚠️ The two sets are deliberately NOT identical, and the asymmetry has a consequence worth
# stating rather than discovering: a goal or topic round passes no branch here, so its
# receipt is keyed on the bare `<base>`, while `manager-liveness` writes
# `goal--<base>` / `topic--<base>`. `liveness_slug()` bridges that by resolving the record
# from an existing prefixed twin, so the observed period DOES engage for those tiers and the
# reported interval is the fallback only. (Until 2026-10-21 it did not, and every goal and
# topic round silently used the reported 900 s. The alternative remedy — having those call
# sites pass `--branch` — is unnecessary while the record itself names the branch, and would
# leave a caller that forgets it reading the wrong file again.)
BRANCHES = ("", "fleet")


def steps_for(branch: str, tier: str = "goal") -> tuple:
    """The steps a round of `branch`/`tier` owes.

    No branch is the goal/topic tier, and `tier` separates those two: both tuples carry
    `drive` since 2026-11-24 (the topic round dispatches the act leg), and the tuples stay
    separate so a future divergence has one home. `tier` is deliberately NOT a `branch` value
    — see `TIERS`.
    """
    if branch == "fleet":
        return FLEET_STEPS
    return TOPIC_STEPS if tier == "topic" else STEPS


# --- the keep-alive verdicts --------------------------------------------------
#
# Measured 2026-11-08 on a topic manager (session eab58671, ticks 15:55 and 16:15):
# `topic-keepalive.py` answered `resume` for three goal managers on two consecutive ticks
# and the round executed none, attributing the skip first to `spawn.maxWorkerSoft` and then
# to the per-topic N = 3 — neither of which gates a resume. Every field above resolved, so
# `--check` reported a full round while three managers stayed down.
#
# ⚠️ **A CONDITIONAL step, never a member of `STEPS` or `TOPIC_STEPS`.** A round owes a
# keep-alive outcome only for a verdict it actually read: a goal round reads none, and a
# topic round whose goals all read `jump` / `leave` reads none either. A fixed tuple entry
# would print `skipped: keepalive` on those rounds forever — the permanent false red this
# file refuses elsewhere. The verdict list is what makes the debt: no verdict, nothing owed.
#
# ⚠️ **The round records both the verdict and the outcome.** The Go keep-alive tick writes
# no receipt (`--receipt` was deliberately not ported — `pkg/topic_keepalive.go`), so the
# round records each `resume` / `restart` it read with `--record-verdict`, then what it did
# with it with `--record-outcome`.
KEEPALIVE = "keepalive"
OWING_VERDICTS = ("resume", "restart")

# `refused:<token>` must name a refusal the verdict's OWN command can emit — a free-form
# token, or one borrowed from another path, would let a round label an unexecuted resume
# and pass. So the vocabulary is per verdict:
#
#   resume  → `/supervisor:open --goal`, Step 2B item 3 → Step 3. That path's refusals:
#             `⌛ waiting-approval` (item 0), the registry read's "cannot tell" (item 1)
#             and `resolve-launcher.py` non-zero (3.1). ⚠️ `start-rate` is RETIRED
#             (2026-11-26): the `scripts/start-rate.mjs` it named was deleted and
#             `commands/open.md` no longer references it. The token stays in
#             `REFUSAL_TOKENS` so receipts written before that date still parse.
#   restart → `/supervisor:restart`: `restart-worker.py`'s first-line tokens (its module
#             docstring, plus `environment-fault` and `hold-unreadable`, which it returns
#             when the hold store cannot be read), and `restart-precheck.py`'s
#             `dirty-worktree`.
#
# ⚠️ **No cap token on either path, by design.** The resume path never reaches Step 1.5's
# Gate 3, so `spawn.maxWorkerSoft` and the per-topic N cannot refuse it — and they are
# exactly the excuses the 2026-11-08 round gave. A vocabulary carrying them would let that
# round pass.
#
# `busy-target` is a restart deferral (`deferred:busy-target`), never a refusal and never
# valid on a resume: the round is told to wait a tick for a mid-turn session, and a resume
# targets a session that is ABSENT, so it cannot be mid-turn.
REFUSAL_TOKENS = {
    "resume": ("waiting-approval", "cannot-tell", "start-rate", "launcher-refused"),
    "restart": ("unknown-session-id", "ambiguous-pid", "headless-target", "held-session",
                "hold-unreadable", "role-undetermined", "stale-load-path",
                "environment-fault", "dirty-worktree"),
}
DEFER_TOKENS = {"resume": (), "restart": ("busy-target",)}


def outcome_valid(outcome: str, verdict: str) -> bool:
    """`executed`, or a refusal / deferral token the verdict's own command emits."""
    if outcome == "executed":
        return True
    kind, _, token = (outcome or "").partition(":")
    if kind == "refused":
        return token in REFUSAL_TOKENS.get(verdict, ())
    if kind == "deferred":
        return token in DEFER_TOKENS.get(verdict, ())
    return False


def _same_session(recorded: str, seen: str) -> bool:
    """Equal, or one an 8+-char prefix of the other — `/supervisor:restart` takes a prefix."""
    if not recorded or not seen:
        return False
    if recorded == seen:
        return True
    short, long_ = sorted((recorded, seen), key=len)
    return len(short) >= 8 and long_.startswith(short)


def keepalive_resume_rows(vault: str, goal: str, branch: str = "goal") -> list:
    """`[(stamp, session id), …]` from `claude-wrapper keepalive-resumes`.

    The ledger's path and its shape are `pkg.TopicKeepaliveStore`'s, and that helper is the
    one reader of them — the Python module that used to own the path is gone. An absent
    ledger, an unreadable binary or a malformed document all read as no rows, the same
    tolerance the decision path applies to a hand-edited file.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "keepalive-resumes", "--vault", vault,
             "--subject", goal, "--branch", branch],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return []
    if proc.returncode != 0 or not (proc.stdout or "").strip():
        return []
    try:
        document = json.loads(proc.stdout)
    except ValueError:
        return []
    rows = []
    for row in document.get("sessions") or []:
        if not isinstance(row, list) or len(row) != 2:
            continue
        stamp, session = row
        if isinstance(stamp, (int, float)) and isinstance(session, str):
            rows.append((float(stamp), session))
    return rows


def session_exit_dir() -> str:
    # Same override and default as `scripts/session-exit-record.py:state_dir()`.
    return os.path.expanduser(
        os.environ.get("SUPERVISOR_SESSION_EXIT_DIR") or os.path.join(
            os.environ.get("XDG_STATE_HOME") or "~/.local/state",
            "claude-supervisor",
            "session-exit",
        )
    )


def resume_recorded(vault: str, goal: str, session: str, started: float, now: float) -> bool:
    """A `--record-resume` stamp for this goal AND the verdict's session, in the round window.

    The topic tier's Go tick records it only once the liveness instrument reads the
    resumed id `LIVE` (`pkg.NewTopicKeepaliveRecordResume`), so the stamp is the resume's
    own proof — not the round's say-so.
    ⚠️ **Matched on the session too.** A stamp alone proves only that SOME live id was
    handed over — the round's own session would do — so the stamp must name the id the
    verdict said was `ABSENT`.
    """
    if not vault:
        return False
    rows = keepalive_resume_rows(vault, goal, "goal")
    return any(int(started) <= t <= now + 1 and _same_session(session, s) for t, s in rows)


def restart_spawned(session: str, started: float, now: float) -> bool:
    """A `kind=spawn` line for `session` in the exit-record store, inside the round window.

    `restart-worker.py` wires `session-exit-record.py append --kind spawn --session <id>`
    into the relaunched pane before the launcher runs, so the line exists only when the
    restart actually spawned the session. Timestamps are UTC, second resolution.
    """
    if not session:
        return False
    directory = session_exit_dir()
    try:
        names = os.listdir(directory)
    except OSError:
        return False
    for name in names:
        if not (name.startswith("pane-") and name.endswith(".log")):
            continue
        p = os.path.join(directory, name)
        try:
            # The store is append-only, so a log last written before the round opened
            # cannot hold an in-window line — skip it rather than read the whole history.
            if os.path.getmtime(p) < int(started):
                continue
            with open(p, encoding="utf-8") as fh:
                lines = fh.readlines()
        except OSError:
            continue
        for line in lines:
            fields = line.rstrip("\n").split("\t")
            if "kind=spawn" not in fields:
                continue
            seen = next((f[len("session="):] for f in fields if f.startswith("session=")), "")
            if not _same_session(session, seen):
                continue
            try:
                ts = datetime.datetime.strptime(fields[0], "%Y-%m-%dT%H:%M:%SZ").replace(
                    tzinfo=datetime.timezone.utc).timestamp()
            except ValueError:
                continue
            if int(started) <= ts <= now + 1:
                return True
    return False


def keepalive_skips(d: dict, started: float, now: float) -> list:
    """`[(KEEPALIVE, why), …]` — one per verdict the round read and did not account for."""
    out = []
    for entry in d.get(KEEPALIVE) or []:
        if not isinstance(entry, dict):
            continue
        goal = entry.get("goal") or "?"
        verdict = entry.get("verdict") or "?"
        outcome = entry.get("outcome") or ""
        if not outcome:
            out.append((KEEPALIVE, f"{goal}: `{verdict}` verdict has no outcome"))
            continue
        if not outcome_valid(outcome, verdict):
            out.append((KEEPALIVE, f"{goal}: `{outcome}` is not a known outcome for `{verdict}`"))
            continue
        if outcome != "executed":
            continue
        if verdict == "resume":
            ok = resume_recorded(entry.get("vault") or "", goal, entry.get("session") or "",
                                 started, now)
            proof = "no --record-resume stamp for its session"
        else:
            ok = restart_spawned(entry.get("session") or "", started, now)
            proof = "no kind=spawn exit record for its session"
        if not ok:
            out.append((KEEPALIVE, f"{goal}: `{verdict}` marked executed but {proof} inside the round window"))
    return out

# OSC 8 hyperlink: ESC ] 8 ; params ; URI ST. The payload `--write-payload` stores is
# already link-free, but a frame captured from the screen carries them, and they are
# zero-width — so they must never decide a shape question either way.
OSC8_RE = re.compile(r"\x1b\]8;;[^\x1b\x07]*(?:\x1b\\|\x07)")

#: The `claude-wrapper` binary — the Go `manager-liveness` subcommand is the ONE
#: definition of the staleness rule. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper")
_LIVENESS_STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "sweep-gate",
    ))
_LIVENESS_BRANCHES = ("goal", "topic", "fleet", "task")


def _liveness_json(*args, state_dir=None):
    """`claude-wrapper manager-liveness --json` as a dict, or None on failure.

    `state_dir` overrides `MANAGER_LIVENESS_STATE_DIR` for this call — the re-arm
    check parses a ring at an artifact path that may sit outside the default store.
    """
    env = None
    if state_dir is not None:
        env = dict(os.environ)
        env["MANAGER_LIVENESS_STATE_DIR"] = state_dir
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "manager-liveness", "--json", *args],
            capture_output=True, text=True, timeout=20, env=env)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0 or not (proc.stdout or "").strip():
        return None
    try:
        return json.loads(proc.stdout)
    except ValueError:
        return None


def _liveness_path(name: str, ext: str) -> str:
    return os.path.join(_LIVENESS_STATE_DIR, f"{name}.{ext}")


def _liveness_resolve(name: str, ext: str) -> str:
    """The prefixed record, else its pre-split twin, else the prefixed path."""
    prefixed = _liveness_path(name, ext)
    if os.path.exists(prefixed):
        return prefixed
    base = name.split("--", 1)[1] if "--" in name else None
    if base:
        legacy = _liveness_path(base, ext)
        if os.path.exists(legacy):
            return legacy
    return prefixed


def liveness_slug(s: str) -> str:
    """The liveness record's name for this receipt's slug.

    ⚠️ **A goal or topic receipt slug is the bare base; the record is not.** Since the
    goal/topic split `manager-liveness` writes `goal--<base>` / `topic--<base>`, while
    a goal or topic round passes no `--branch` here and so keys its receipt on the bare
    base. Reading the bare base therefore found no history at all for every subject whose
    record had been prefixed — measured 2026-10-21: **4 of the 9** live receipts, each
    silently falling back to the reported interval while a full `.arms` history sat under
    the prefixed name. The receipt's `base_slug()` and liveness's are the same transform,
    which is what makes the prefixed names derivable from `s` alone.

    ⚠️ **An already-prefixed slug is returned unchanged.** A fleet round (or any caller
    that passed `--branch`) has `slug()` put the branch on the front itself, so `s` is
    already `fleet--<base>` — the correct liveness name. Probing `goal--fleet--<base>`
    first would find nothing and fall through to the right answer by luck; say it
    explicitly instead, so the fallback stays a fallback.

    Falls back to `s` — a pre-split record, or none — so `resolve()` can still apply its
    own legacy lookup rather than this function inventing a name.

    ⚠️ **Residual: a name that is both a goal and a topic resolves to `goal--`.** The
    probe walks `ml.BRANCHES` in order and takes the first record that exists, so a
    subject present under both prefixes gets `goal--<base>` on the topic tier as well.
    The arm side uses the same order (`detect_branch`), so the two agree with each
    other — which is the property this file needs — but `manager-liveness --check`
    classifies both records, so "the receipt's limit is the liveness limit" holds per
    record, not per subject. Named rather than left to be discovered; it is the same
    slug ambiguity the branch prefix exists to narrow, and it is not introduced here.
    """
    if any(s.startswith(f"{b}--") for b in _LIVENESS_BRANCHES if b):
        return s
    for branch in _LIVENESS_BRANCHES:
        name = f"{branch}--{s}"
        if os.path.exists(_liveness_path(name, "cadence")) or os.path.exists(
                _liveness_path(name, "arms")):
            return name
    return s


def base_slug(subject: str) -> str:
    # Same base transform as sweep-gate.py, stop-probe.py and manager-liveness.
    return re.sub(r"[^a-z0-9]+", "-", subject.lower()).strip("-")


def slug(subject: str, branch: str = "") -> str:
    """The state slug, carrying the BRANCH exactly as `manager-liveness:101` does.

    A fleet round writes its liveness under `fleet--fleet-manager`, so a receipt keyed
    on the bare `fleet-manager` reads a file the arm step never wrote and reports
    `skipped: re-arm` on a round that armed perfectly. Every goal/topic caller passes no
    branch and keeps the unprefixed slug it has always used.
    """
    if branch not in BRANCHES:
        raise ValueError(f"branch must be one of {BRANCHES}, got {branch!r}")
    base = base_slug(subject)
    return f"{branch}--{base}" if branch else base


def path(s: str) -> str:
    return os.path.join(STATE_DIR, f"{s}.json")


def write_atomic(p: str, text: str) -> None:
    os.makedirs(STATE_DIR, exist_ok=True)
    write_atomic_at(p, text)


def write_atomic_at(p: str, text: str) -> None:
    """Atomic write to an arbitrary path — the hand-back store is not `STATE_DIR`."""
    os.makedirs(os.path.dirname(p), exist_ok=True)
    tmp = p + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        fh.write(text)
    os.replace(tmp, p)


def read_receipt(s: str) -> dict:
    try:
        with open(path(s), encoding="utf-8") as fh:
            d = json.load(fh)
    except (OSError, ValueError):
        return {}
    return d if isinstance(d, dict) else {}


# --- the round's hand-back ----------------------------------------------------
#
# A hand-back is a RETURN VALUE today, and that is the whole defect: a round's delegate
# can still be running when the next firing lands, and the receipt has nothing to say so
# — it reports an over-budget round as `INCOMPLETE` (a failure verdict), never as
# *in flight*. Measured 2026-11-18 on the Fleet Manager: round `1795010135` was closed at
# 15:07:41 and its successor dispatched at 15:08:37 while the first delegate ran until
# 15:22 — a 14-minute overlap, with `round_ended_at` stamped 15 minutes short.
#
# So the delegate leaves a file, `<round>.round`, in the same directory its legs write
# their payloads. Its PRESENCE is the signal that the round's work returned; its ABSENCE
# while the receipt is open is what "in flight" means. Nothing in this repo wrote that
# path before this change (checked at f273dc65), so the one existing file was the
# manager's own ad-hoc record — the producer is `agents/fleet-round.md`.
#
# The stem is the receipt's own `round_started_at`, formatted the way the incident's file
# already was (`1795010135.451426`): six decimals, no rounding, so the id in the receipt
# and the id in the filename cannot drift.
#
# ⚠️ **FLEET ONLY, deliberately.** The gate is applied only when `branch == "fleet"`,
# because the fleet round is the one whose delegate outlives its tick — and the only one
# with a hand-back producer. A goal/topic round has no `<round>.round` writer, so a
# refusal there would fire on every round and wedge the loop with no legal way to close
# it. Extending the gate to those tiers needs their producer first; until then their
# behaviour is unchanged, and the fleet round is where the measured defect lives.

def round_started(d: dict):
    """The round's start as a float, or `None` when the receipt carries no usable one.

    ⚠️ **Validated, never assumed.** `round_started_at` comes from JSON, and a receipt
    written by an older version — or hand-edited — can carry a string. Formatting that
    with `:.6f` raises `ValueError`, and the same value reaches the round head, the round
    tail AND the delegate's completion signal, so one bad receipt would take out all
    three at once. A start that is not a number is treated as *no round*, which every
    caller already handles.
    """
    v = d.get("round_started_at")
    if isinstance(v, bool) or not isinstance(v, (int, float)):
        return None
    return float(v)


def handback_stem(started):
    """The round's id, exactly as the receipt records it — `None` when it has none."""
    return None if started is None else f"{float(started):.6f}"


def handback_path(started):
    stem = handback_stem(started)
    return os.path.join(HANDBACK_DIR, f"{stem}.round") if stem else None


def leg_payload_path(started, leg: str):
    """The epoch-stem form a round's payloads may carry — never a substitute for the
    path the receipt RECORDED (`leg_in_flight` prefers that one)."""
    stem = handback_stem(started)
    return os.path.join(HANDBACK_DIR, f"{stem}.{leg}") if stem else None


def handback_present(started) -> bool:
    """Whether the round's delegate has handed back.

    ⚠️ **A missing receipt start is NOT a hand-back.** `False` here means the caller has
    no round to judge, which every caller already handles separately; returning `True`
    would make a start-less receipt read as a finished round.
    """
    p = handback_path(started)
    return bool(p) and os.path.exists(p)


def round_end_from_handback(started):
    """The round's end as PERSISTED in its own hand-back, or `None`.

    ⚠️ **This is the only end that survives the round, and its absence is a measurement
    defect, not a detail.** The receipt keeps the current and previous round only, so a
    metric sampled over 24 h had no end for **18 of 19** rounds — measured 2026-11-19 —
    and the max-mtime fallback it used instead was gameable in both directions: a late
    rewrite landing after the successor started read as an overlap, while excluding those
    pairs let a genuinely overlapping gate pass. The hand-back is written by the delegate
    at completion, so the stamp it carries is the round's real end.

    ⚠️ **First write wins.** A late delegate re-running `--handback` for the same round
    rewrites the file; keeping the EARLIER stamp is what stops that rewrite from moving
    the end (which is the confound this field exists to remove).
    """
    p = handback_path(started)
    if not p:
        return None
    try:
        with open(p, encoding="utf-8") as fh:
            for line in fh:
                if line.startswith("ended_at="):
                    return float(line.split("=", 1)[1].strip())
    except (OSError, ValueError):
        return None
    return None


def leg_in_flight(d: dict, started) -> str:
    """The leg the round is waiting on, in the pinned line's own vocabulary.

    The rule names two values — `sweep reader` and `drive leg` — and the line is pinned
    to that shape so a reader can tell an absorbed firing from a quiet tick.

    ⚠️ **The digest path is READ, not recomputed.** `commands/steps/confirm-candidates.md`
    states the repo rule: never rebuild a payload path from the round stamp, because a
    recomputed template names a file that does not exist. The receipt records the path the
    sweep actually wrote (`--record --step digest --path`), so that record is the first
    answer; the epoch-stem guess is only a fallback for a round that recorded nothing.
    """
    fields = d.get("fields") or {}
    recorded = fields.get("digest") if isinstance(fields, dict) else None
    if isinstance(recorded, str) and recorded and os.path.exists(recorded):
        return "drive leg"
    if not recorded:
        guessed = leg_payload_path(started, "digest")
        if guessed and os.path.exists(guessed):
            return "drive leg"
    return "sweep reader"


def round_lapsed(s: str, started) -> bool:
    """Whether the open round is older than its own limit — the dead-delegate signal.

    A round whose delegate was killed with its turn can never hand back, so the refusal
    would otherwise repeat forever with no in-loop way out. Past the limit the round is
    not *in flight*, it is dead, and the head says so with the recovery it needs.
    """
    _started, limit, _basis = window(s, time.time())
    return bool(limit) and (time.time() - started) > limit


def budget(topic: str, branch: str = "") -> int:
    """The DELEGATE's brake: exit 14 once the round's own time bound is spent.

    ⚠️ **Prose could not hold this bound, and the incident is why.** `agents/fleet-round.md`
    already said "a leg still in flight is `not-run`" (`CHANGELOG v0.344.2`, *waiting is not
    a verdict*), and the delegate still polled — five minutes, then five more — pushing the
    round past its limit and producing the 14-minute overlap this task exists to remove. A
    rule a model can re-read and still override is not an enforcement.

    So the bound is a call the delegate makes at every leg boundary. Zero means the next leg
    may be dispatched; 14 means stop dispatching and hand back, with every leg not yet
    returned marked `not-run` and its reason on the payload. It cannot interrupt a leg that
    is already running — nothing can — but it is what stops the SECOND wait, and the second
    wait is what made the round long.

    The limit is `window()`'s, imported from `manager-liveness`: the same
    `observed_period + SLACK` the manager's `--check` uses, so a delegate and its manager
    cannot disagree about how long the round is allowed to take.

    ⚠️ **That is the CADENCE bound, and it is not the round's duration bound.** It is
    measured start-to-start, so it says how recently a round must have STARTED — not how
    long one may RUN. The duration bound is `duration_budget()`, calibrated from the
    subject's own `.durations` ring, and it is the manager's retrospective verdict. The
    two are near-homonyms on purpose-adjacent names and are not interchangeable: this
    one is the delegate's in-round brake on the live clock, that one is a post-hoc
    judgement on the round's last artifact.
    """
    s = slug(topic, branch)
    started = round_started(read_receipt(s))
    if started is None:
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    _started, limit, basis = window(s, time.time())
    elapsed = time.time() - started
    left = (limit or 0) - elapsed
    if left > 0:
        print(f"budget left {int(left)}s (round started {int(elapsed)}s ago, "
              f"limit {math.ceil(limit)}s {basis})")
        return 0
    print(f"{SENTINEL} — budget spent: round started {int(elapsed)}s ago, limit "
          f"{math.ceil(limit)}s {basis}. Hand back NOW: dispatch no further leg, mark "
          f"every leg not yet returned `not-run`, and put each reason on the payload")
    return EXIT_BUDGET_SPENT


def rearm_seconds(s: str) -> int:
    """The interval the manager will re-arm for, read the way `window()` reads it.

    Deliberately NOT the round's limit: the limit is `period + SLACK` and bounds a round
    in progress, while the re-arm is the cadence itself. The fallback is the declared
    15-minute default, the same one `window()` falls back to.
    """
    live = liveness_slug(s)
    try:
        with open(_liveness_resolve(live, "cadence"), encoding="utf-8") as fh:
            return int(fh.read().strip())
    except (OSError, ValueError):
        return 900


def in_flight_line(topic: str, d: dict, started, s: str) -> str:
    """The pinned ABSORBED line, built here so its shape cannot drift into prose."""
    return (f"ABSORBED  {topic}  in flight: {leg_in_flight(d, started)}  "
            f"re-armed {rearm_seconds(s)}s")


def handback(topic: str, branch: str = "", text: str = "", round_id=None) -> int:
    """Write a round's hand-back file — the delegate's completion signal.

    ⚠️ **The round id comes from the DELEGATE, never from the current receipt.** Reading
    it from the receipt was the first cut's defect: a delegate that outlives a forced
    close would then write its *successor's* `<round>.round`, and the successor's tail
    would find a hand-back and close early — recording a window far shorter than the
    round it names. The id in `<inputs>` is the delegate's own round, so it is the only
    correct source.

    Refused, not invented, when the id is missing or not a number: a hand-back names the
    round it ends.
    """
    if round_id is None:
        print("--handback needs --round: the delegate's own round id from <inputs>",
              file=sys.stderr)
        return 2
    try:
        started = float(round_id)
    except (TypeError, ValueError):
        print(f"--round must be the numeric round id, got {round_id!r}", file=sys.stderr)
        return 2
    p = handback_path(started)
    # ⚠️ **First write wins on `ended_at`.** A delegate that re-runs `--handback` for the
    # same round (a late finish) must not move the round's end — that rewrite is exactly
    # the confound the field exists to remove.
    prior = round_end_from_handback(started)
    end = prior if prior is not None else time.time()
    body = f"ended_at={end:.6f}\n" + text
    try:
        write_atomic_at(p, body if body.endswith("\n") else body + "\n")
    except OSError as exc:
        # ⚠️ **This write is the delegate's LAST step, so it must not traceback.** An
        # unwritable store would otherwise kill the delegate after its payloads and
        # before its hand-back — the exact wedge the hand-back exists to prevent — with
        # a stack trace instead of a reason.
        print(f"cannot write the hand-back at {p}: {exc}", file=sys.stderr)
        return 2
    print(p)
    return 0


# --- the debt -----------------------------------------------------------------
#
# The debt lives BESIDE the receipt, never in it. `start()` clears `fields`, so a
# debt stored there would be wiped by the very round that must pay it — the carry
# would be unimplementable, and a round could skip the same step forever while every
# individual receipt read clean. A separate file is what makes the skip outlive the
# round that caused it, and it is what lets `--debt` fire on a round that never ran
# its tail at all (measured: two of the five 2026-10-31 skips never ran `--check`).


def debt_path(s: str) -> str:
    return os.path.join(STATE_DIR, f"{s}.debt")


def abandoned_path(s: str) -> str:
    return os.path.join(STATE_DIR, f"{s}.abandoned")


def read_debt(s: str) -> list:
    """The open steps, or `[]` when there is genuinely no debt file.

    ⚠️ **Only `FileNotFoundError` means "no debt".** Every other `OSError` — an
    unreadable file, a permission-denied state dir — propagates, because this is
    the file a `--debt && <leg>` gate is chained on and swallowing it would be a
    fail-open on the one check built to fail closed: the leg would run while a
    debt exists. The caller decides how to report it; `--debt` exits non-zero.
    """
    try:
        with open(debt_path(s), encoding="utf-8") as fh:
            return [ln.strip() for ln in fh if ln.strip()]
    except FileNotFoundError:
        return []


def write_debt(s: str, steps) -> None:
    """Replace the debt with `steps`; an empty set removes the file entirely."""
    steps = list(dict.fromkeys(steps))
    if not steps:
        try:
            os.unlink(debt_path(s))
        except OSError:
            pass
        return
    write_atomic(debt_path(s), "\n".join(steps) + "\n")


def read_abandoned(s: str) -> list:
    """`[(epoch, step), …]` — when each step was paid, and which."""
    try:
        with open(abandoned_path(s), encoding="utf-8") as fh:
            out = []
            for line in fh:
                parts = line.split()
                if len(parts) != 2:
                    continue
                try:
                    ts = float(parts[0])
                except ValueError:
                    continue
                # ⚠️ `float()` accepts `inf`, and `ts >= int(started)` has no upper
                # bound — one tampered `inf` line would excuse the step on every later
                # round, the permanent green the round-scoping exists to prevent.
                # Nothing here writes a non-finite value, so this is a tamper guard.
                if not math.isfinite(ts):
                    continue
                out.append((ts, parts[1]))
            return out
    except OSError:
        return []


def gated_path(s: str) -> str:
    return os.path.join(STATE_DIR, f"{s}.gated")


def read_gated(s: str) -> list:
    """`[(epoch, step), …]` — which steps the frozen-tree predicate suppressed, and when.

    A **different claim** from `.abandoned`, and kept in its own file for that reason: an
    abandonment is a recovery (a human or manager decided a leg was owed and waived), while
    a gate is the predicate deciding the leg was never owed this tick. Collapsing the two
    would make "the round skipped a leg by design" indistinguishable from "the round
    skipped a leg it owed", which is exactly the distinction the criteria grade on.

    Same tamper guards as `read_abandoned`: a non-finite epoch would excuse the step on
    every later round, the permanent green the round-scoping exists to prevent.
    """
    try:
        with open(gated_path(s), encoding="utf-8") as fh:
            out = []
            for line in fh:
                parts = line.split()
                if len(parts) != 2:
                    continue
                try:
                    ts = float(parts[0])
                except ValueError:
                    continue
                if not math.isfinite(ts):
                    continue
                out.append((ts, parts[1]))
            return out
    except OSError:
        return []




#: The goal tier's frame — `Topic / Goal / Task | Session | Status | Phase | Met`
#: (`docs/sweep-output.md` § The frame). ⚠️ **NOT the topic frame:** the topic tier
#: renders `Goal | Status | Phase | Met | Manager`. Recognising only one of them is
#: the defect the sibling task found in `_sweep_rows`, where a goal-tier `--count`
#: read `0` on every tick.
GOAL_FRAME_HEADER = ("Topic / Goal / Task", "Session", "Status", "Phase", "Met")
GOAL_FRAME_WIDTHS = (42, 10, 34, 9, 17)
#: The topic tier's frame, measured off the payload `manager-receipts/<slug>.sweep`
#: itself (2026-11-12): content widths 42 · 20 · 10 · 9 · 16.
TOPIC_FRAME_HEADER = ("Goal", "Status", "Phase", "Met", "Manager")
TOPIC_FRAME_WIDTHS = (42, 20, 10, 9, 16)


def tracked_names(subject: str) -> list[str]:
    """The tracked set the round resolved, names only — `[]` when it never ran.

    Read from `manager-predispatch.tracked_path()` (the caller's own input file), so
    the fallback names the rows this round is actually watching rather than a set
    re-derived here. Names only, by design: a gated tick read no statuses, and
    inventing them would print a table claiming reads it never made.
    """
    try:
        with open(predispatch().tracked_path(subject), encoding="utf-8") as fh:
            return [ln.strip() for ln in fh if ln.strip()]
    except OSError:
        return []


def _fallback_box(subject: str, tier: str, names: list[str]) -> str:
    """The full frame built from the tracked set, for a tick with no payload to replay.

    One row per tracked name with every other cell `—` (this frame's value for
    *nothing recorded*), and on the goal tier the subject's own row first with its
    rows indented beneath it — the shape a real goal payload renders.
    """
    if tier == "topic":
        header, widths = TOPIC_FRAME_HEADER, TOPIC_FRAME_WIDTHS
        rows = [[n, "—", "—", "—", "—"] for n in names]
    else:
        header, widths = GOAL_FRAME_HEADER, GOAL_FRAME_WIDTHS
        rows = [[subject, "—", "—", "—", "—"]]
        rows += [["   " + n, "—", "—", "—", "—"] for n in names]
    # The renderer is the Go subcommand now. `link=False` means no PaneFor/JumpURL is
    # needed, so the call is a plain pipe: JSON in, box out.
    payload = json.dumps(
        {"header": list(header), "rows": rows, "widths": list(widths)}
    )
    try:
        proc = subprocess.run(
            ["claude-wrapper", "box-table"],
            input=payload,
            capture_output=True,
            text=True,
            env=dict(os.environ, BOX_TABLE_NO_LINKS="1"),
            timeout=30,
        )
        if proc.returncode == 0:
            return proc.stdout.rstrip("\n")
        reason = f"claude-wrapper box-table failed ({proc.returncode}): {proc.stderr.strip()}"
    except (OSError, subprocess.SubprocessError) as error:
        reason = f"claude-wrapper box-table unavailable: {error}"
    # ⚠️ The Go binary is not on PATH on a machine that has not installed the release
    # (CI, a fresh clone). The frozen reference copy renders identically and ships in
    # the repo, so it is the fallback — never a hand-drawn box.
    reference = os.path.join(
        os.path.dirname(os.path.dirname(os.path.abspath(__file__))),
        "testdata", "sweepgate", "reference", "box-table.py",
    )
    if not os.path.exists(reference):
        raise RuntimeError(reason)
    proc = subprocess.run(
        [sys.executable, reference],
        input=payload,
        capture_output=True,
        text=True,
        env=dict(os.environ, BOX_TABLE_NO_LINKS="1"),
        timeout=30,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"{reason}; reference fallback failed ({proc.returncode}): {proc.stderr.strip()}")
    return proc.stdout.rstrip("\n")


def _payload_body(lines: list[str]) -> list[str]:
    """The payload's box, with the payload's OWN leading marker dropped.

    ⚠️ **Never `lines[1:]`.** The two tiers' payloads differ: the topic payload opens
    with a marker line (`16:41 ✓ … — 53 goals`), while the goal payload — written by
    `--write-payload` — opens with the box's own TOP BORDER. Dropping the first line
    unconditionally removed that border, so a gated goal tick printed a box with no
    top edge: the frame the operator's rulings require, one cell short. The marker is
    whatever precedes the first `┌`, so the split holds for both shapes.
    """
    i = 0
    while i < len(lines) and not lines[i].lstrip().startswith("┌"):
        i += 1
    return lines[i:]


def render_cached(topic: str, branch: str = "", now: float = None, tier: str = "goal") -> int:
    """Print the cached sweep payload with a FRESH marker for this tick.

    The operator's rulings require the table on every tick, including a gated one where
    the reader never ran. The cached payload's own first line carries the tick that
    produced it, so replaying it verbatim prints a header claiming a time this tick did
    not run — and that makes a dead loop and a gated one look identical, which is the
    ambiguity the marker exists to remove. The first line is therefore replaced, never
    kept.

    ⚠️ **A tick with no payload to replay still prints a full box**, built from the
    tracked set by `_fallback_box`, with the marker naming the absence. Before this,
    the renderer exited 1 and printed nothing, so a subject that had never swept — or
    whose payload path disagreed with its producer's — printed no table at all, which
    is the failure `Manager Session` § Sweep output records from the first
    implementation. An empty box would read as *the sweep ran and had no rows*; the
    explicit `no cached table yet` is what keeps "no table yet" visible.
    """
    s = slug(topic, branch)
    path = payload_file(topic, tier)
    stamp = time.strftime("%H:%M", time.localtime(time.time() if now is None else now))
    try:
        with open(path, encoding="utf-8") as fh:
            body = _payload_body(fh.read().splitlines())
    except OSError:
        body = []
        why = f"no cached table yet at {path}"
    else:
        why = f"the cached payload for {s} carries no box"

    if not body:
        names = tracked_names(topic)
        print(f"{stamp} ✓ {topic} — sweep gated this tick, {why} — "
              f"{len(names)} row(s) from the tracked set, statuses not read")
        print(_fallback_box(topic, tier, names))
        return 0

    # The marker names the gate explicitly: a reader comparing ticks must be able to
    # tell "the table is here because nothing changed" from "the table is here and the
    # round ran". Never claim the goal/slot counts — this tick did not read them.
    print(f"{stamp} ✓ {topic} — sweep gated this tick, table from cache")
    for line in body:
        print(line)
    return 0


# --- the spend-per-change readout ---------------------------------------------
#
# The goal this serves — "a manager round costs what it changes" — needs the round to
# print `tokens spent ÷ cells moved`. Two independent producers feed that line, and
# neither may certify itself:
#
#   * `--tokens` sums `usage.output_tokens` over the round's PARENT transcript plus its
#     `subagents/*.jsonl`. The two legs are subagent dispatches, so the parent alone
#     omits both of them. One assistant message spans several records that repeat
#     `usage` verbatim, so the sum is deduped by `message.id` (measured 2.33x inflation
#     on 2026-11-11, 2.06x on an independent 40-transcript probe 2026-11-12).
#   * `--snapshot` copies the sweep payload before the sweep leg rewrites it, and
#     `--count` diffs the new payload against that copy afterwards. The order is
#     load-bearing: snapshot → sweep → diff. A diff taken after re-snapshotting the
#     same payload reads `0` forever, so the denominator could never fail.
#
# The residual limit, stated rather than implied: the diff removes the sweep leg's
# self-REPORT (its `N change` first line), not its self-RENDERING. A leg that renders
# no moved cell still yields `0`. The metric's trust boundary is the leg's render.

PROJECTS_ROOT = os.path.expanduser(
    os.environ.get("MANAGER_RECEIPT_PROJECTS_ROOT", "~/.claude/projects")
)


_PREDISPATCH = None


def predispatch():
    """`manager-predispatch.py`, imported — the ONE definition of the payload path.

    ⚠️ **Imported, never restated.** The sweep reader's `--write-payload` resolves its
    destination through `payload_path()`, so a copy of that rule here would drift from
    the file the reader actually writes. Measured 2026-11-12: `render_cached()` opened
    `$XDG_STATE_HOME/claude-supervisor/manager-receipts/<slug>.sweep`, and no goal-tier
    round writes that
    file — the payload lands at `~/.claude/state/manager-predispatch/<slug>.table`. The
    counter and the render must read the producer's own path, not a remembered one.
    """
    global _PREDISPATCH
    if _PREDISPATCH is None:
        p = os.path.join(os.path.dirname(os.path.abspath(__file__)), "manager-predispatch.py")
        spec = importlib.util.spec_from_file_location("manager_predispatch", p)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _PREDISPATCH = mod
    return _PREDISPATCH


def payload_file(subject: str, tier: str = "goal") -> str:
    """The sweep payload the round at this tier actually produces.

    Goal tier: `manager-predispatch.payload_path` — `<predispatch>/<slug>.table`, the
    file `--write-payload` writes. Topic tier: `$XDG_STATE_HOME/claude-supervisor/
    manager-receipts/<slug>.sweep` (default `~/.local/state/…`), the path
    `commands/steps/topic-sweep.md` names for its reader. The
    two are different files by design; a single hardcoded name is what made the
    counter read a path nothing wrote.
    """
    if tier == "topic":
        return os.path.join(STATE_DIR, f"{slug(subject)}.sweep")
    return predispatch().payload_path(subject)


def prev_file(subject: str, tier: str = "goal") -> str:
    """The snapshot the counter diffs against — beside the payload it snapshots."""
    return payload_file(subject, tier) + ".prev"


def _sweep_rows(text: str):
    """`{row name: (status, phase, met)}`, or `None` when no header is recognised.

    **Two frames are real, and both must parse.** The topic tier renders
    `Goal | Status | Phase | Met | Manager`; the goal tier renders
    `Topic / Goal / Task | Session | Status | Phase | Met`. Recognising only the
    first made a goal-tier `--count` read `0` on every tick — the denominator could
    never fire, which is the defect the metric exists to expose. Columns are found
    by NAME, so a frame with a different first column still works.

    The header line and the `Manager` / `Session` column are excluded: both churn on
    ticks where no tracked goal moved (`STALE → OK` flips are liveness, not change),
    and the metric is the table's goal cells.

    `None` is a SHAPE FAILURE, never "no rows". A caller that read it as `0 moved`
    would restore the silent zero; `count_moved` refuses instead.
    """
    rows = {}
    header = None
    for ln in text.splitlines():
        stripped = OSC8_RE.sub("", ln).strip()
        if not (stripped.startswith("│") and stripped.endswith("│")):
            continue
        cells = [c.strip() for c in stripped.strip("│").split("│")]
        if header is None:
            if "Status" in cells and "Phase" in cells and "Met" in cells:
                header = cells
            continue
        if len(cells) < len(header):
            continue
        rows[cells[0]] = tuple(cells[header.index(name)]
                               for name in ("Status", "Phase", "Met"))
    return rows if header is not None else None


def snapshot(topic: str, branch: str = "", tier: str = "goal") -> int:
    """Copy the sweep payload to `<payload>.prev` BEFORE the sweep leg rewrites it.

    Called at the sweep leg's head. The copy is what `--count` diffs against after the
    sweep; taking it after the sweep would copy the new payload onto itself and make
    the denominator `0` forever.
    """
    s = slug(topic, branch)
    try:
        with open(payload_file(topic, tier), encoding="utf-8") as fh:
            text = fh.read()
    except OSError as e:
        # No prior payload is the first tick, not an error: `--count` will print
        # `n/a (baseline)` because `.prev` does not exist.
        print(f"no sweep payload to snapshot for {s}: {e}", file=sys.stderr)
        return 0
    write_atomic(prev_file(topic, tier), text)
    print(f"snapshot {s}")
    return 0


def count_moved(topic: str, branch: str = "", tier: str = "goal") -> int:
    """Print the moved-row count: goal rows whose Status/Phase/Met changed.

    Prints `n/a (baseline)` when no `.prev` exists (the first tick), never `0` — a
    baseline is not a measurement of no change. Otherwise prints the integer, so a
    no-change tick prints `0`.
    """
    s = slug(topic, branch)
    prev = prev_file(topic, tier)
    if not os.path.exists(prev):
        print("n/a (baseline)")
        return 0
    try:
        with open(prev, encoding="utf-8") as fh:
            before = _sweep_rows(fh.read())
        with open(payload_file(topic, tier), encoding="utf-8") as fh:
            after = _sweep_rows(fh.read())
    except OSError as e:
        print(f"cannot read the sweep payload for {s}: {e}", file=sys.stderr)
        return 2
    if before is None or after is None:
        # A frame we cannot parse must not read as `0 moved` — that is the silent
        # zero this counter exists to avoid, and it would let the criterion pass
        # forever on a shape change.
        print(f"cannot parse the sweep frame for {s}: no Status/Phase/Met header — "
              f"refusing to report 0 moved", file=sys.stderr)
        return 2
    moved = sum(1 for goal, cells in after.items()
                if goal in before and before[goal] != cells)
    print(moved)
    return 0


def _record_epoch(rec: dict):
    ts = rec.get("timestamp")
    if not ts:
        return None
    try:
        return datetime.datetime.fromisoformat(str(ts).replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def _transcript_files(session: str) -> list:
    """Every transcript file for `session`: the parent plus each subagent file.

    The parent is `<projects-root>/*/<session>.jsonl`; a session's subagent files live
    in the sibling directory `<session>/subagents/*.jsonl`. Both are searched across
    every project dir because a round may run from any cwd and the session id is
    globally unique.
    """
    out = []
    for project in sorted(glob.glob(os.path.join(PROJECTS_ROOT, "*"))):
        parent = os.path.join(project, f"{session}.jsonl")
        if os.path.isfile(parent):
            out.append(parent)
        sub = os.path.join(project, session, "subagents")
        if os.path.isdir(sub):
            out.extend(sorted(glob.glob(os.path.join(sub, "*.jsonl"))))
    return out


def spend_tokens(topic: str, branch: str = "", session: str = "") -> int:
    """Print the COMPLETED PREVIOUS round's output-token spend.

    Windowed `previous_round_started_at → previous_round_ended_at` and deduped by
    `message.id`. The parent alone omits both legs (they are subagent dispatches), and
    one assistant message spans several records that repeat `usage` verbatim, so both
    halves are mandatory.

    ⚠️ **The lag is structural, not a convenience.** The parent transcript for the
    CURRENT turn is written as that turn progresses, so at the instant the round
    prints, its own spend is not yet on disk — a same-instant window reads `0` on a
    gated tick however long the round took (measured 2026-11-12). Measuring the
    previous round at this round's head is the only window that can. On the first
    tick there is no previous round: print `n/a (baseline)`, never `0`. Do not
    "simplify" this back to a same-instant window.

    ⚠️ **The window END is the previous round's end, never this round's head.** The
    head sits across the idle gap between rounds, so `previous_round_started_at →
    round_started_at` measures the round PLUS however long the manager idled — on a
    goal manager woken every couple of hours the gap dwarfs the round (measured
    2026-12-10: a 33 s round read as a 118 min window, and the figure was then
    compared against a per-round baseline). `--start` carries `previous_round_ended_at`
    for exactly this read. When it is absent the window is not a round, so refuse: a
    proxy here is the same defect one layer down from the mtime-keyed digest — a
    number reported as a round's spend that no round produced.
    """
    s = slug(topic, branch)
    d = read_receipt(s)
    in_progress = d.get("round_started_at")
    started = d.get("previous_round_started_at")
    ended = d.get("previous_round_ended_at")
    if not in_progress:
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    if not started:
        print("n/a (baseline)")
        return 0
    if not ended:
        print(f"no previous_round_ended_at for {s} — cannot measure a round; the "
              f"receipt carries no round end to window to", file=sys.stderr)
        return 2
    session = session or os.environ.get("CLAUDE_CODE_SESSION_ID", "")
    if not session:
        print("--tokens needs a session: pass --session or set $CLAUDE_CODE_SESSION_ID",
              file=sys.stderr)
        return 2
    files = _transcript_files(session)
    if not files:
        # A missing transcript must not read as "the round spent nothing" — that is a
        # silent zero, and the numerator would then never fail.
        print(f"no transcript files for session {session} — refusing to report 0 tokens",
              file=sys.stderr)
        return 2
    seen = set()
    total = 0
    for fn in files:
        try:
            with open(fn, encoding="utf-8") as fh:
                for line in fh:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        rec = json.loads(line)
                    except ValueError:
                        continue
                    ts = _record_epoch(rec)
                    if ts is None or ts < started or ts >= ended:
                        continue
                    msg = rec.get("message")
                    if not isinstance(msg, dict):
                        continue
                    mid = msg.get("id")
                    if not mid or mid in seen:
                        continue
                    usage = msg.get("usage")
                    if not isinstance(usage, dict):
                        continue
                    out = usage.get("output_tokens")
                    if not isinstance(out, int) or isinstance(out, bool):
                        continue
                    seen.add(mid)
                    total += out
        except OSError:
            continue
    print(total)
    return 0


def gate(topic: str, branch: str, step: str) -> int:
    """Record that the frozen-tree predicate suppressed `step` for this round.

    ⚠️ **Only the predicate may call this.** A leg recorded here is excused from the
    round's `--check` with no artifact, so writing it for a leg that was owed would let a
    round report complete while skipping work — the failure the receipt exists to catch.
    The caller states the predicate's verdict; this function does not re-derive it.
    """
    s = slug(topic, branch)
    with open(gated_path(s), "a", encoding="utf-8") as fh:
        fh.write(f"{time.time():.3f} {step}\n")
    print(f"gated {s}: {step}")
    return 0


def start(topic: str, branch: str = "") -> int:
    s = slug(topic, branch)
    # Fields are CLEARED, not carried: a receipt that survived its own round would
    # let a skipped round inherit the previous round's artifacts and pass.
    #
    # The two PREVIOUS values are CARRIED, not cleared — they are the lag window's two
    # ends. The current turn's transcript is written as the turn progresses, so a window
    # ending "now" cannot see the round's own spend — measured 2026-11-12, a gated tick
    # printed `spent: 0` however long it took. `previous_round_started_at →
    # round_started_at` is the only window that can measure a completed round, at the
    # cost of a one-tick lag.
    #
    # ⚠️ **`previous_round_ended_at` is carried for exactly that reason, and its absence
    # was a defect in the `--finish` change.** This dict is built FRESH, so a bare
    # `{"round_started_at": …}` silently DROPS the end `--finish` just wrote: the completed
    # window then survives only from one round's tail to the next round's head, which
    # nothing can read. Measured 2026-11-18 — `--finish` had run, the very next `--start`
    # wiped it, `round_ended_at` read `None` on every inspection, and the round stayed
    # unmeasurable with the fix already deployed. Carrying it makes
    # `previous_round_started_at → previous_round_ended_at` the one window that IS a
    # completed round, mirroring the start pair exactly.
    previous = read_receipt(s)
    # ⚠️ **THE IN-FLIGHT GATE — the round's head, not its readings.** A firing that lands
    # while the previous round is still running must take no reading and dispatch
    # nothing (`commands/steps/round-readings.md`), and until this refusal the only
    # instrument was the receipt, which reports an over-budget round as a FAILURE — a
    # verdict the manager acted on by closing it. Measured 2026-11-18: round
    # `1795010135` was `--finish`ed at 15:07:41 and its successor dispatched at 15:08:37
    # while the first delegate ran until 15:22.
    #
    # The predicate, and nothing else: an open receipt (`round_started_at`, no
    # `round_ended_at`) whose delegate left no hand-back file is IN FLIGHT. A forced
    # close (`forced_finish`) is a deliberate record that the delegate is gone, so it is
    # not in flight — that is the only recovery from a delegate that died mid-round.
    started = round_started(previous)
    if (branch == "fleet"
            and started is not None and not previous.get("round_ended_at")
            and not previous.get("forced_finish")
            and not handback_present(started)):
        # The line is printed HERE, not by the manager, because the rule pins its shape
        # and a model paraphrasing it is a model that can soften an absorbed tick into a
        # quiet one.
        print(in_flight_line(topic, previous, started, s))
        # ⚠️ **Past its own limit the round is dead, not in flight — and the head must
        # say how to close it.** A delegate killed with its turn never writes a hand-back,
        # so without this the refusal repeats forever and the only recovery (`--finish
        # --force`) sits in a tail the loop can no longer reach.
        if round_lapsed(s, started):
            # ⚠️ **Age alone does NOT mean the delegate is gone.** The incident's own
            # round ran 1 586 s against a 450 s limit with its delegate ALIVE, so a
            # force-close offered purely on age would reproduce the very overlap this
            # gate exists to prevent. The line therefore states the condition and leaves
            # the judgement to the caller, who can check whether the turn is gone.
            print(f"LAPSED  {topic}  round open {int(time.time() - started)}s, past its "
                  f"limit, no hand-back — if the delegate's turn is GONE close it with "
                  f"--finish --subject \"{topic}\" --branch fleet --force --reason "
                  f"\"<why>\"; if it may still be running, keep absorbing and raise it "
                  f"to the operator")
        return EXIT_IN_FLIGHT
    # ⚠️ **The artifact window's lower bound is the PREVIOUS round's end, captured before
    # this write overwrites the receipt.** A round produces its artifacts in whatever order
    # it happens to run them, and the `--start` call is one more event in that order — not
    # necessarily the first. Judging every artifact against `round_started_at` alone
    # therefore reports a round that ran all its steps as INCOMPLETE whenever a leg wrote
    # before `--start` ran: measured 2026-11-26 (goal manager session 1bce19d2), readings
    # 11:37, sweep 11:41, `--start` 11:44, and `--check` named all three "not produced this
    # round". Widening the window's floor to the previous round's end makes the verdict
    # independent of that order while `--start` still clears `fields`, so a round is still
    # judged only on artifacts it recorded itself.
    #
    # The end is the explicit `round_ended_at` when one exists (`--finish`, or the fleet
    # delegate's hand-back). A goal/topic round is never `--finish`ed, so there the
    # receipt's own last write IS the previous round's end — every act that outlives the
    # round's head stamps the receipt (`--record`). Reading the mtime HERE, before
    # `write_atomic` replaces the file, is what keeps it the previous round's.
    previous_end = previous.get("round_ended_at")
    if previous_end is None and started is not None:
        if branch == "fleet" and handback_present(started):
            previous_end = os.path.getmtime(handback_path(started))
        else:
            try:
                previous_end = os.path.getmtime(path(s))
            except OSError:
                previous_end = None
    d = {"topic": topic, "round_started_at": time.time(), "fields": {}}
    # Carried only when a previous round existed. A first round has no earlier end, so
    # `_skips` falls back to `round_started_at` and the first round is judged as before.
    if previous_end is not None:
        d["window_started_at"] = previous_end
    if previous.get("round_ended_at") and started is not None:
        # the round that just finished is the window to carry
        d["previous_round_started_at"] = started
        d["previous_round_ended_at"] = previous["round_ended_at"]
    elif started is not None and branch == "fleet" and handback_present(started):
        # ⚠️ **An open round that DID hand back is over, and its end is the hand-back's
        # mtime.** Its delegate returned, the tail never ran, so the receipt holds no
        # `round_ended_at` — and carrying only the start would leave the round
        # unmeasurable, the exact defect `--finish` exists to prevent. The file's mtime is
        # the round's last write, which is the end a reader wants.
        d["previous_round_started_at"] = started
        d["previous_round_ended_at"] = os.path.getmtime(handback_path(started))
    elif started is not None:
        # ⚠️ **The pair describes the round that IMMEDIATELY precedes this one, always.**
        # A goal/topic round is never `--finish`ed, so its end is the receipt's own last
        # write — `previous_end`, read above before this write replaced the file, the same
        # value `window_started_at` takes.
        #
        # ⚠️ **Never carry an OLDER pair forward instead.** An earlier version did, to keep
        # an abandoned round's predecessor measurable. Once every round has an end that
        # carry stops being a rescue and becomes a stale window: from the third round on it
        # matched every time and `--tokens` reported round 1's spend as the previous
        # round's, forever. Caught in review 2026-12-11.
        d["previous_round_started_at"] = started
        if previous_end is not None:
            d["previous_round_ended_at"] = previous_end
    write_atomic(path(s), json.dumps(d) + "\n")
    # ⚠️ **The round id is printed, never reconstructed by the caller.** Artifacts are
    # named by `handback_stem` (six decimals); a caller re-reading the receipt float gets
    # Python's repr (`1795255389.1027682`) and names a digest that does not exist.
    # Measured 2026-11-21: one round passed an ISO stamp, another the 7-decimal repr.
    print(f"started {s} round={handback_stem(d['round_started_at'])}")
    return 0


def finish(topic: str, branch: str = "", force: bool = False, reason: str = "") -> int:
    """Close the round: stamp `round_ended_at` on the receipt.

    ⚠️ **The end is what makes a round measurable, and its absence is not a detail.**
    A receipt carrying only `round_started_at` leaves every consumer to infer where a
    round ended — the next fire, or the first closer — and each inference charges
    unrelated work to the round. Measured 2026-11-18 on one transcript: **75.4 KB**
    bounding by the next fire, **8.3 KB** bounding by the first closer, and **233.1 KB**
    after the delegate under the same closer rule. Three answers, one dataset, no
    measurement among them. `round_started_at → round_ended_at` is the only window that
    is the round.

    Refused, not invented, when no round is open: an end with no start names nothing.

    ⚠️ **And refused when the round's delegate has not handed back.** This is the second
    half of the 2026-11-18 defect: `--check` reported the live round as `INCOMPLETE`
    (over its window), the manager ran `--finish`, and the round was stamped closed
    while its delegate kept running for another 14 minutes — so the receipt recorded a
    window 15 minutes shorter than the round. An over-budget round is not a failed
    round, and `--finish` is not the instrument that decides it. The hand-back file
    `<round>.round` is the signal; absent it, this refuses and names the path.

    `force` closes a round whose delegate is GONE (a crashed or killed turn) and requires
    a non-empty `reason`, which is recorded on the receipt as `forced_finish`. It exists
    so the refusal cannot wedge the loop forever, and it is deliberately not the default:
    a forced close is a statement a reader can audit, never a silent one.
    """
    s = slug(topic, branch)
    d = read_receipt(s)
    started = round_started(d)
    if started is None:
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    # ⚠️ **A round is closed ONCE.** A second `--finish` would re-stamp `round_ended_at`
    # and, on the forced path, overwrite the recorded reason — rewriting the audit trail
    # of a close that already happened. Refused rather than idempotent, because the
    # second call's reason is not the one that closed the round.
    if d.get("round_ended_at"):
        print(f"round already closed for {s} — round_ended_at is set; a close is "
              f"recorded once. Run --start to open the next round.", file=sys.stderr)
        return 2
    # ⚠️ **`force` is validated and recorded WHATEVER the hand-back says.** Leaving it
    # inside the absent-hand-back branch silently discarded both the reason and the
    # record on a round that had already handed back — a forced close that looked
    # ordinary and left nothing to audit.
    if force:
        if not reason.strip():
            print("--force needs --reason: a forced close is recorded on the receipt",
                  file=sys.stderr)
            return 2
        d["forced_finish"] = {"at": time.time(), "reason": reason.strip()}
        print(f"{SENTINEL} — forced close: {reason.strip()}", file=sys.stderr)
    elif not handback_present(started) and branch == "fleet":
        print(f"{SENTINEL} — refused: hand-back — no {handback_path(started)}; "
              f"the delegate has not returned, so this round is in flight, not "
              f"over. Close a round whose delegate is GONE with "
              f"--finish --subject \"{topic}\" --branch fleet --force --reason "
              f"\"<why>\"", file=sys.stderr)
        return EXIT_IN_FLIGHT
    d["round_ended_at"] = time.time()
    write_atomic(path(s), json.dumps(d) + "\n")
    print(f"finished {s}")
    return 0


# The duration ring's bound. Mirrors `ARMS_KEEP` in `manager-liveness` — the same
# rotation, one line per completed round — and `test_duration_ring_bound_matches_arms_keep`
# asserts the two agree, so this cannot quietly become a second retention rule.
DURATIONS_KEEP = 12

# The duration budget's history threshold, in DEDUPED samples. Mirrors
# `observedPeriod`'s `len(heads) < 4` (`pkg/managerliveness/period.go`): one or two
# samples are not a series, and a budget derived from them would flag ordinary rounds
# as stalls. Below this the budget is None and `--check` behaves exactly as it did
# before the budget existed.
MIN_DURATION_SAMPLES = 4


def durations_path(s: str) -> str:
    """`<slug>.durations` — the ring's home, beside the receipt it describes."""
    return os.path.join(STATE_DIR, f"{s}.durations")


def read_durations(s: str) -> list:
    """`[(round_end_epoch, seconds), …]` from the ring, oldest first.

    Unreadable or malformed lines are dropped rather than raised: this is telemetry,
    and a damaged ring must not be able to fail a round that has already completed.
    """
    out = []
    try:
        with open(durations_path(s), encoding="utf-8") as fh:
            for line in fh:
                parts = line.split()
                if len(parts) != 2:
                    continue
                try:
                    out.append((int(float(parts[0])), int(float(parts[1]))))
                except ValueError:
                    continue
    except OSError:
        return []
    return out


def deduped_rounds(s: str) -> list:
    """`[(derived_start, seconds), …]` — the ring, ONE ENTRY PER ROUND, oldest first.

    ⚠️ **The dedupe key is the derived start, not the duration.** `record_duration()`
    writes `(end, seconds)`, and a round re-recorded before PR #1648 appended a second
    line — measured 2026-12-13: `1797196697 792` and `1797196734 829`, both deriving
    the start `1797195905`, i.e. one round counted twice. Any statistic over that ring
    would weight the round twice. `end - seconds` reconstructs the start, which needs no
    format change and cannot collide across rounds: `--start` overwrites
    `round_started_at`, so two rounds cannot share one.

    The 1 s tolerance is the same one `record_duration()` applies, and for the same
    reason: both values are truncated ints, so `e - v` reproduces the start only when
    the end's fraction is at least the start's. Two distinct rounds cannot start within
    a second of each other — a round lasts hundreds of seconds.

    Of a duplicate pair the FIRST (shorter) duration is kept, and that direction is
    deliberate: a second line for the same start means a step was re-recorded, which is
    the absorption case — the later write sees an artifact a later round produced. Taking
    the longer would let that pollution raise the subject's budget permanently. Measured
    2026-12-14: keeping the longer took `trading-strategy-factory` to a 28 271 s budget
    and `fleet--fleet-manager` to 11 212 s, both inert.

    ⚠️ **Dedupe is not a duration filter.** It removes a second copy of one round; it
    never removes a round. A 300 s floor was withdrawn precisely because the ring's
    80 s sample is a genuine completed round.
    """
    rounds = []
    for end, seconds in read_durations(s):
        start = end - seconds
        if any(abs(start - other) <= 1 for other, _ in rounds):
            continue
        rounds.append((start, seconds))
    return rounds


def deduped_durations(s: str) -> list:
    """The ring's durations in seconds, one per round — `deduped_rounds` without the keys."""
    return [seconds for _, seconds in deduped_rounds(s)]


def duration_budget(s: str, started: float = None, slack: float = None) -> float:
    """The subject's own round-duration budget in seconds, or None below the threshold.

    The DURATION bound: how long a round may RUN. Deliberately not `window()`'s limit,
    which is the CADENCE bound — how recently a round must have STARTED — and is
    measured start-to-start, not start-to-end.

    The rule is **the subject's longest PREVIOUS round, plus SLACK**: a round is STALLED
    only when it runs longer than anything this subject has run before it.

    ⚠️ **The round being judged is excluded from its own calibration, and without that
    the term is inert.** `record()` calls `record_duration()` the moment a round's last
    step lands, so a COMPLETE round is already in the ring when `--check` reads it: its
    own duration is then part of the maximum, the budget is `ran + SLACK`, and the
    comparison can never fail. Measured on this change's first cut: every unit test
    passed because the fixtures write the receipt directly and never drive `record()`,
    while on the live path a completed round could never fire. Passing `started` drops
    the sample whose derived start matches it (1 s tolerance, the same rule as the
    dedupe).

    ⚠️ **Why the longest and not the p90.** `observedPeriod`'s p90 rule describes a
    cadence, where the statistic has to track a moving normal. A round's LENGTH does
    not need that: the top decile of a p90+slack bar is ordinary variance, so on the 24
    live rings that rule flipped 5 subjects — 2 of them still inside their own recorded
    range (one has a 664 s round on file against a 514 s current one). A flag-only check
    that fires on ordinary work is one readers learn to ignore, which is the same
    invisibility it exists to end.

    ⚠️ **Two further guards carry the blast radius**, both added after the live
    measurement showed they were needed: the span stops at the cadence limit
    (`_round_end_within`), and the verdict is only taken for a round whose steps all
    resolved (`_over_budget`). Measured before and after over every existing ring at
    2026-12-14T16:33: **3 of the 24 subjects change verdict**, each from green to
    STALLED, and each a round that ran longer than any round the subject had run before
    it — 308 s against a 278 s budget, and two more against 871 s and 1299 s.

    ⚠️ **One polluted sample raises a subject's budget for good**, because `max` is not
    robust to an outlier the way a percentile is. The ring's samples come from
    `_round_end()`, which takes the latest artifact mtime recorded against the receipt —
    so a leg that records without a fresh `--start` extends the previous round's
    receipt, and that inflated span lands in the ring. `vault-ui-reads…` carries one:
    its deduped samples are `[432, 648, 714, 772, 835, 1192, 1261, 4218]` against a
    median of 1013, so the 4218 s outlier sets its budget at 4398 s. Named rather than
    fixed: capping the maximum at a multiple of the median would bound it.

    `None` below `MIN_DURATION_SAMPLES` rounds, counted AFTER the exclusion: a budget
    calibrated from one or two rounds would flag ordinary work as a stall, so a subject
    with a short ring must behave exactly as it did before this term existed.
    """
    rounds = [seconds for start, seconds in deduped_rounds(s)
              if started is None or abs(start - started) > 1]
    if len(rounds) < MIN_DURATION_SAMPLES:
        return None
    return float(max(rounds)) + (_slack(s) if slack is None else slack)


def _slack(s: str) -> float:
    """`SLACK` as `window()` reads it: the liveness view's value, 180 s by default.

    Read rather than restated so the duration budget and the staleness bound cannot
    disagree about the slack the rule uses.
    """
    view = _liveness_json("--slug", liveness_slug(s)) or {}
    return float(view.get("slack", 180))


def record_duration(s: str, d: dict) -> None:
    """Append this round's duration to `<slug>.durations`, trimmed to `DURATIONS_KEEP`.

    ⚠️ **Nothing reads this ring yet.** The budget that will is a later change, so this
    is additive by construction: a subject that never accrues a ring behaves exactly as
    it does today, and no verdict consults one.

    ⚠️ **The receipt is the authority; the ring is telemetry.** A round's duration is
    only knowable once every step it owes is recorded, and goal/topic rounds are never
    `--finish`ed — so `_round_end` (the latest artifact mtime) is the round's end, and
    this runs from `record()` at the moment the last step lands. The caller swallows a
    failed write: the receipt has already been written, and telemetry must never fail
    the thing it measures.

    ⚠️ **One sample is not a series.** A ring with a single line must not be calibrated
    from; the budget's own change states the threshold it requires.

    ⚠️ **Idempotent per round, and that is a measured fix, not a precaution.** This runs
    from `record()` on EVERY call once all four steps are present, so any later
    re-record of a step appended the round a second time with a newer `_round_end`.
    Measured 2026-12-13 on the live ring: `1797196697 792` and `1797196734 829` —
    37 s apart, both deriving the start `1797195905`, i.e. ONE round counted twice.
    A p90 over that ring would weight the round twice. The dedupe key is the derived
    start (`end - seconds`), which needs no format change and cannot collide across
    rounds: two rounds cannot share a `round_started_at`, because `--start` overwrites it.
    """
    started = d.get("round_started_at")
    if isinstance(started, bool) or not isinstance(started, (int, float)):
        return
    end = _round_end(d, started)
    if end is None:
        return
    seconds = int(max(end - started, 0))
    ring = read_durations(s)
    # `end - seconds` reconstructs this round's start; a ring that already carries it
    # has recorded this round and must not record it again.
    #
    # ⚠️ **A tolerance, not an equality, and the equality was wrong.** `e` and `v` are
    # both truncated ints, so `e - v` reproduces `started` only when
    # `frac(end) >= frac(started)`: `started=100.7, end=200.3` gives `e-v = 101` against
    # `int(started) = 100` and the duplicate slipped through — roughly half of real
    # rounds, since timestamps carry fractions. One second is safe as a tolerance
    # because two distinct rounds cannot start within a second of each other: a round
    # lasts hundreds of seconds, so a 1 s window cannot span two `round_started_at`s.
    if any(abs((e - v) - started) <= 1 for e, v in ring):
        return
    ring = (ring + [(int(end), seconds)])[-DURATIONS_KEEP:]
    write_atomic(durations_path(s), "".join(f"{e} {v}\n" for e, v in ring))


def record(topic: str, branch: str, step: str, artifact: str) -> int:
    s = slug(topic, branch)
    d = read_receipt(s)
    if not d.get("round_started_at"):
        # Refuse rather than invent a window: a receipt with no start cannot say
        # which round an artifact belongs to, which is the whole question.
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    fields = d.setdefault("fields", {})
    fields[step] = artifact
    write_atomic(path(s), json.dumps(d) + "\n")
    # ⚠️ The round is complete once every step it OWES is recorded — the only moment
    # its duration is knowable, since goal and topic rounds are never `--finish`ed.
    # NON-FATAL: the receipt is the authority and has just been written, so a ring
    # that cannot be written must not fail the round. Nothing reads the ring yet, so
    # a subject that never accrues one behaves exactly as it does today.
    if all(fields.get(x) for x in steps_for(branch)):
        try:
            record_duration(s, d)
        except OSError as err:
            print(f"duration not recorded for {s}: {err}", file=sys.stderr)
    print(f"recorded {s} {step}")
    return 0


def record_sweep_seconds(topic: str, branch: str, seconds: str) -> int:
    """Record the sweep leg's own dispatch-to-return wall clock on this round's receipt.

    ⚠️ **Top-level, never in `fields`.** `fields` is keyed by the step tuples
    (`steps_for()`), and a key outside them is a field `--check` never looks at — the
    dead-field defect `--record` refuses outright. `sweep_seconds` is a MEASUREMENT of a
    leg, not an artifact a step produced, so it sits beside `round_started_at` and is
    cleared by `--start`'s fresh dict exactly as the round's other bookkeeping is.

    ⚠️ **Refused, not defaulted.** A sweep that could not measure itself must leave the
    field ABSENT: a `0` would read as a fast sweep and would let a bound hit look like a
    healthy round. The caller omits the call rather than passing a guess.

    This is what makes SC2's evidence survive the round. The hand-back carries
    `sweep_seconds` to the manager; the receipt carries it to the tail, the next round's
    `--start` window, and any later reader — `docs/handback-contract.md` § Which readings
    survive the round is the rule this satisfies.
    """
    s = slug(topic, branch)
    d = read_receipt(s)
    if not d.get("round_started_at"):
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    try:
        value = float(seconds)
    except (TypeError, ValueError):
        print(f"--sweep-seconds must be a number, got {seconds!r}", file=sys.stderr)
        return 2
    if not math.isfinite(value) or value < 0:
        print(f"--sweep-seconds must be a finite non-negative number, got {seconds!r}",
              file=sys.stderr)
        return 2
    d["sweep_seconds"] = value
    write_atomic(path(s), json.dumps(d) + "\n")
    print(f"sweep_seconds={int(value)} {s}")
    return 0


def record_verdict(topic: str, goal: str, vault: str, verdict: str, session: str) -> int:
    """Append one keep-alive verdict the round now owes an outcome for.

    Called by the round when it reads a `resume` / `restart` verdict. Lives in
    the receipt rather than the round's `fields`, under its own key, because a round can
    read several verdicts and every one of them is owed separately.
    """
    if verdict not in OWING_VERDICTS:
        print(f"verdict must be one of {OWING_VERDICTS}, got {verdict!r}", file=sys.stderr)
        return 2
    if not session:
        # `executed` is proved against this id; an entry without one could never be paid.
        print("--record-verdict needs the verdict's --session id", file=sys.stderr)
        return 2
    s = slug(topic)
    d = read_receipt(s)
    if not d.get("round_started_at"):
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    entries = d.setdefault(KEEPALIVE, [])
    # A probe re-run in the same round reads the same verdict again; one owed entry per
    # (goal, verdict, session) while it is open, or one outcome would leave a twin red.
    for e in entries:
        if (isinstance(e, dict) and not e.get("outcome")
                and base_slug(e.get("goal") or "") == base_slug(goal)
                and e.get("verdict") == verdict and e.get("session") == session):
            print(f"already owed {s} {KEEPALIVE} {goal} {verdict}")
            return 0
    entries.append({
        "goal": goal, "vault": vault, "verdict": verdict, "session": session,
        "read_at": time.time(), "outcome": "",
    })
    write_atomic(path(s), json.dumps(d) + "\n")
    print(f"recorded {s} {KEEPALIVE} {goal} {verdict}")
    return 0


def record_outcome(topic: str, goal: str, outcome: str, verdict: str = "") -> int:
    """Account for the newest open verdict on `goal`: `executed`, `refused:<t>`, `deferred:<t>`.

    Refuses an outcome outside that verdict's vocabulary here, at the write, so the round
    learns of a bad token while it can still correct it — `--check` would only report it at
    the tail. The goal is matched on its slug, as the probe matches goal pages
    case-insensitively.
    """
    s = slug(topic)
    d = read_receipt(s)
    if not d.get("round_started_at"):
        print(f"no round in progress for {s} — run --start first", file=sys.stderr)
        return 2
    open_entries = [e for e in d.get(KEEPALIVE) or []
                    if isinstance(e, dict) and not e.get("outcome")
                    and base_slug(e.get("goal") or "") == base_slug(goal)
                    and (not verdict or e.get("verdict") == verdict)]
    if not open_entries:
        which = f" `{verdict}`" if verdict else ""
        print(f"no open{which} keep-alive verdict for {goal!r} on {s}", file=sys.stderr)
        return 2
    entry = open_entries[-1]
    verdict = entry.get("verdict") or ""
    if not outcome_valid(outcome, verdict):
        refusals = ", ".join(REFUSAL_TOKENS.get(verdict, ())) or "none"
        defers = ", ".join(DEFER_TOKENS.get(verdict, ())) or "none"
        print(f"unknown outcome {outcome!r} for a `{verdict}` verdict: use `executed`, "
              f"`refused:<token>` ({refusals}) or `deferred:<token>` ({defers})",
              file=sys.stderr)
        return 2
    entry["outcome"] = outcome
    write_atomic(path(s), json.dumps(d) + "\n")
    print(f"recorded {s} {KEEPALIVE} {goal} {outcome}")
    return 0


def window(s: str, now: float) -> tuple:
    """(started_at, limit, basis) for the round in progress.

    The limit is `manager-liveness`'s own, computed by its own function: the
    observed period plus its SLACK, or the declared interval plus the same SLACK
    when there is too little history. Nothing here re-derives a statistic or a
    multiple — the basis string NAMES the rule that ran (`1x+180`) so the printed
    line, not just the number, says which one applied.

    `now` is accepted rather than read so the boundary is testable without racing
    the clock; `check()` passes its own.
    """
    d = read_receipt(s)
    started = d.get("round_started_at")
    if not started:
        return None, None, "no receipt"
    live = liveness_slug(s)
    view = _liveness_json("--slug", live) or {}
    slack = view.get("slack", 180)
    period = view.get("period", 0) if view.get("period_ok") else 0
    if period:
        return started, period + slack, f"period={int(period)}s(observed,1x+{slack})"
    try:
        with open(_liveness_resolve(live, "cadence"), encoding="utf-8") as fh:
            interval = int(fh.read().strip())
    except (OSError, ValueError):
        interval = 900
    return started, interval + slack, f"period={interval}s(reported,1x+{slack})"


def in_window(mtime: float, started: float, now: float, limit: float,
              window_start: float = None) -> bool:
    """Produced THIS round, and not so long ago that the round itself lapsed.

    `window_start` is the previous round's END when the receipt recorded one; the artifact
    window then opens there, not at `round_started_at`, so a leg that wrote before the
    `--start` call is still this round's work. The comparison at that floor is STRICT
    (`>`): the previous round's own last artifact is written before its final `--record`,
    which is the receipt write that supplies this floor — so only an artifact written
    strictly after the previous round stopped can be this round's. A previous-round artifact
    re-recorded after a `--start` therefore stays out, which is the property that keeps
    `--start`'s field-clearing from being undone by the wider window.

    `window_start` absent means no previous round (a first round), and the floor stays
    `round_started_at` exactly as before. The lapsed term stays on `started` either way: it
    bounds how long the round may run, not which artifacts belong to it.
    """
    lower = started <= mtime if window_start is None else float(window_start) < mtime
    return lower and mtime <= now and (now - started) <= limit


def refusal_token(text: str) -> str:
    """The `<TOOL>-REFUSED` token on the artifact's first non-empty line, or `""`.

    A refusal is a documented, correct producer behaviour — `who-needs-me.py` writes
    `WHO-NEEDS-ME-REFUSED: …` and refuses to print a feed that would read as an empty
    queue. It must not be graded by a payload predicate (that would call a correct
    refusal a skipped leg), and it must not clear the step either (nothing was read).
    It is its own state, carried by the producer's own token so the receipt names the
    exact producer that declined rather than a generic "refused".
    """
    for line in text.splitlines():
        stripped = line.strip()
        if not stripped:
            continue
        m = _REFUSAL_LINE.match(stripped)
        return stripped[:m.end() - 1] if m else ""
    return ""


def needs_you_shape(text: str) -> bool:
    """The producer's own section shape, not merely non-empty.

    `who-needs-me.py --section needs-you` prints `Needs you (<n>)` and its rows, or
    `Nothing needs you.` when the section is empty. Anything else is a stub.
    """
    body = text.strip()
    return body.startswith("Needs you (") or "Nothing needs you." in body


def _frame_top(line: str) -> bool:
    return line.startswith("┌") and line.endswith("┐")


def _frame_bottom(line: str) -> bool:
    return line.startswith("└") and line.endswith("┘")


def _liveness_marker(line: str) -> bool:
    """The tick's leading liveness marker: timestamp + `✓` + topic + counts.

    `docs/sweep-output.md` § Print the full table on every tick mandates it as
    "always the first line of the tick's output" and calls it "part of the frame,
    not decoration". The `✓` is the glyph that spec names as the marker's
    distinguishing shape, so it is the test here rather than "any leading line" —
    a stub that prepends arbitrary prose must still fail.
    """
    return "✓" in line


def sweep_shape(text: str) -> bool:
    """The sweep reader's payload: the RENDERED box-table `--write-payload` stores.

    `--write-payload` (`manager-predispatch.py`) does `table = sys.stdin.read()` and
    writes what it was handed, so `--save` can read the table back and the operator
    can see it. It is not JSON, and never was: the predicate this replaced required
    `"header" in json.loads(text)`, which no artifact the producer writes can
    satisfy, so every round reported `skipped: sweep` whether or not the leg ran
    (measured 2026-10-18, round 19:49–20:05 on goal manager session `beac5fd0`).

    **Two payload shapes are real, and both are accepted.** The tick's output is a
    liveness marker followed by the frame — "The marker leads, and the box hangs two
    spaces under it" (`docs/sweep-output.md`) — so a payload captured from a tick
    starts with the marker, while one captured from the frame alone does not.
    Measured 2026-10-18/19 on consecutive rounds twenty minutes apart: same code,
    same install, one payload of each shape. A predicate requiring the frame at
    line 0 flaps between green and red on rounds identical in substance, which is
    the defect this predicate exists to close. The marker is accepted only as
    line 0 and only with a real frame starting on the next line; stripping it is
    deliberately the producer's business, not this predicate's.

    The frame's own contract is `box-table.py:render()`: a top rule opening `┌` and
    closing `┐`, `│`-framed rows, and a bottom rule opening `└` and closing `┘`.
    Both rules are required — a truncated file loses its bottom rule, and an empty
    file has neither — so the shape still refuses the stub this check exists to
    catch, while accepting every real payload.
    """
    lines = [ln.strip() for ln in OSC8_RE.sub("", text).splitlines() if ln.strip()]
    if len(lines) >= 2 and _liveness_marker(lines[0]) and _frame_top(lines[1]):
        lines = lines[1:]
    if len(lines) < 4:
        return False
    if not _frame_top(lines[0]):
        return False
    if not _frame_bottom(lines[-1]):
        return False
    return any(ln.startswith("│") and ln.endswith("│") for ln in lines[1:-1])


READINGS_VERDICTS = {
    "liveness": {"LIVE", "ABSENT", "UNKNOWN"},
    "in_flight": {"in-flight", "parked", "quiet", "unread"},
    "feed": {"gated", "clear", "unread"},
    "external_wait": {"external", "none", "unread"},
}


def readings_shape(text: str) -> bool:
    """The readings document `scripts/round-readings.py` writes — not merely JSON.

    The producer's own shape is asserted rather than "it parses": the defect this check
    exists to catch is a round that wrote *something* plausible and did none of the
    work. A `{}`, an all-`UNKNOWN` row and a hand-written stub all parse as JSON, so
    the predicate requires the four verdict keys on **every** row and each value inside
    its declared vocabulary — the two facts a fabricated file is least likely to carry
    consistently.

    An empty `rows` map is accepted: a tracked set with no resolvable task is a real
    (if alarming) outcome, and the reader refuses on its own terms. It is not accepted
    as a *substitute* for a populated one, because nothing here can tell the two apart
    — that is the honest bound, and `--verify` plus the reader's own refusal are the
    checks that do.
    """
    try:
        doc = json.loads(text)
    except ValueError:
        return False
    if not isinstance(doc, dict):
        return False
    if not isinstance(doc.get("recorded_at"), (int, float)):
        return False
    # `partial` is a read that RAN but could not attribute every gate it saw: the
    # rows it did resolve keep their verdict and only the rest are `unread`. It is a
    # completed reading, not a skipped step — rejecting it here flagged every such
    # round `INCOMPLETE ROUND — skipped: readings` and recorded false debt for work
    # the round actually did.
    if doc.get("feed_state") not in ("read", "partial", "unread"):
        return False
    rows = doc.get("rows")
    if not isinstance(rows, dict):
        return False
    for row in rows.values():
        if not isinstance(row, dict):
            return False
        for key, allowed in READINGS_VERDICTS.items():
            if row.get(key) not in allowed:
                return False
    return True


def drive_shape(text: str) -> bool:
    """The drive leg's own report: the action lines it hands back.

    `commands/steps/goal-drive.md` requires the manager to "reproduce them under the
    table, including `Not resumed` and `Escalated`", so a real drive report carries at
    least one of the leg's action headers. The test is therefore a POSITIVE token test
    rather than non-emptiness: a `touch`ed file, an arbitrary string and a round-written
    stub must all fail, exactly as they do for every other step.

    ⚠️ The predicate is deliberately loose about WHICH header, because a leg that found
    nothing still reports — it says so under `To open` / `To resume` with no rows. A
    predicate requiring a non-empty row set would report `skipped: drive` on a healthy
    round that had nothing to do, which is the permanent-false-red this whole file
    exists to avoid.
    """
    body = text.strip()
    if not body:
        return False
    markers = ("To open", "To resume", "Not resumed", "Escalated", "Nudged", "Reaped")
    return any(marker in body for marker in markers)


def _tail_epochs_beside(artifact: str) -> set:
    """The `<slug>.tail` store beside a `<slug>.arms` ring, as epoch keys.

    `manager-liveness`'s `arm()` writes the ring as TWO columns and keeps the tail
    marker in this sibling store — a session still running a pre-upgrade copy rebuilds
    the ring from two-tuples and would erase a third-column marker on every arm it
    takes. `parse_arm_lines` still recognises the retired column, so a reader that
    honours only the column sees `is_tail` False on every ring this build writes and
    silently counts tail beats as head beats.
    """
    if not artifact.endswith(".arms"):
        return set()
    try:
        with open(artifact[: -len(".arms")] + ".tail", encoding="utf-8") as fh:
            return {line.strip() for line in fh if line.strip()}
    except OSError:
        return set()


def rearm_shape(artifact: str, started: float, now: float) -> bool:
    """An arm epoch INSIDE the round window — the step, not the file's existence.

    `manager-liveness --arm` appends an epoch to `<slug>.arms`, so the ring is the
    arm step's own record. But a ring inherited from an earlier round, or one emptied by
    `manager-liveness:345` at the first arm after a stand-down, would pass an
    existence test and prove nothing about THIS round. The newest epoch must fall inside
    it — the same rule `watcher_shape` applies to its own log.

    ⚠️ Parsed through `manager-liveness.parse_arm_lines`, never `fh.read().split()`.
    Each line carries `<epoch> <interval>` now, and a flat split puts the interval on
    the epoch list — where a small number lands inside a narrow window and reports an
    arm that never happened. This file asks only *when*, so it wants the epochs.

    ⚠️ **HEAD beats only — a tail beat is a different write and must not pay this step.**
    Since the round grew a closing beat, a round writes an epoch at its head AND one at
    its tail, and both land in the same ring inside the same window. Counting them alike
    made the tail beat able to CLEAR a head arm that never ran: `--check` correctly reports
    `skipped: re-arm` when the round's head is missing, and then `output-shape.md` item
    11's row-20 `--debt` re-evaluation re-reads the ring, finds the tail epoch inside the
    window, and pays the debt — so the round that skipped its head arm reads complete one
    step later. That is the precise false green this predicate exists to prevent, and it
    is why the tail marker has to be honoured here rather than only in `observed_period`.
    """
    slug_name = os.path.basename(artifact)[: -len(".arms")] if artifact.endswith(".arms") else ""
    view = _liveness_json(
        "--slug", slug_name, state_dir=os.path.dirname(artifact) or "."
    ) if slug_name else None
    if not view:
        return False
    pairs = [(a[0], a[1], a[2]) for a in view.get("arms", [])]
    # Both marker shapes have to be honoured. The store is the one this build writes;
    # the third column survives only as read-only legacy on rings from before the move.
    # Checking the column alone is a no-op against every current ring.
    tail = _tail_epochs_beside(artifact)
    vals = [epoch for epoch, _, column_tail in pairs
            if not column_tail and f"{epoch:.0f}" not in tail]
    # The ring stores WHOLE seconds, so both bounds are floored to that resolution: an arm
    # stamped in the same wall-clock second as `round_started_at` can round *below* it, and
    # one stamped in the same second the check runs can read as *after* a fractional `now`.
    # Flooring both is the honest cost of a one-second timestamp — the same flooring
    # `watcher_shape` documents for its own log. The residual is that an arm up to ~1s
    # before the window can pass; unreachable in practice, since a previous round's arm is
    # minutes earlier and the round opens its window before it arms.
    return any(int(started) <= v <= int(now) + 1 for v in vals)


def digest_shape(text: str) -> bool:
    """The sweep reader's rendered digest, by its own opening line.

    `agents/fleet-sweep-reader.md` renders `DIGEST <round timestamp> · <N> sessions ·
    snapshot written: <swept_at>` as the file's first line. A truncated file loses it
    and a stub written by anything else never had it, so these three ASCII markers are
    the shape — not "it parses", and not "it is non-empty".
    """
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        return (line.startswith("DIGEST ")
                and "sessions" in line
                and "snapshot written:" in line)
    return False


def _skips(s: str, branch: str, d: dict, started: float, limit: float, now: float,
           tier: str = "goal") -> tuple:
    """`(skipped, refused)` — each `[(step, why), …]` for the round in progress.

    Pure — writes nothing. `skipped` is a step the round OWES and did not do;
    `refused` is a step the round DID record whose upstream producer declined with a
    `<TOOL>-REFUSED:` line. The two are kept apart because the caller's response
    differs: a skip is a defect to repair, a refusal is a correct producer behaviour
    to report. Conflating them (the pre-fix behaviour) made a complete, correct round
    print `INCOMPLETE ROUND` and exit 11 (measured 2026-11-17, round 472).

    Shared by `--check` (the tail's verdict) and `--debt` (the legs' gate), because
    both must judge the SAME round. A `--debt` that read the file alone would gate on
    whatever the last check happened to leave, which is the previous round's verdict.
    """
    # A paid step is satisfied only for the round it was paid in. The record is
    # timestamped for that reason: an abandonment that survived every later round
    # would silently excuse the step forever, which is the same permanent-green
    # failure a debt stored in `fields` would have had in the other direction.
    # `int(started)`, not `started`: the record stores a float, but a payment made in
    # the same wall-clock second the round opened can read fractionally below a
    # fractional `round_started_at`. Flooring the start is the same one-second cost
    # `rearm_shape` documents, and the alternative is a recovery that silently fails
    # whenever the operator is fast.
    # ⚠️ Bounded on BOTH sides. The lower bound is the round's own start; the upper
    # bound keeps a record dated in the future from excusing the step until
    # wall-clock caught up — a forward clock jump when `abandon()` stamped it, or a
    # hand-edited line. `math.isfinite` in `read_abandoned` rejects inf/nan; this
    # rejects a finite future.
    #
    # ⚠️ `now + 1`, not `now`, and the slack is deliberate: it is the SAME
    # one-second tolerance `int(started)` already grants at the lower bound, so the
    # two ends of the window are equally forgiving of a sub-second skew between when
    # a payment was stamped and when the round it belongs to opened or was read.
    # `abandon()` writes `"%.3f"`, so a payment made immediately before a read can
    # land fractionally after that read's `now`; without the slack that recovery
    # fails whenever the operator is fast. A record dated a minute or a day ahead
    # still fails, which is what the guard is for.
    abandoned = {step for ts, step in read_abandoned(s) if int(started) <= ts <= now + 1}
    # A gated step is excused on the same round-scoped window as a paid one: the gate
    # applies to the round that took the verdict, never to a later round that must
    # re-evaluate the predicate for itself.
    gated = {step for ts, step in read_gated(s) if int(started) <= ts <= now + 1}
    # The artifact window's floor: the previous round's end, when `--start` recorded one.
    # Validated like every other value read back from the receipt — a string or a non-finite
    # number must not reach the comparison, and falling back to `round_started_at` is the
    # pre-change behaviour rather than a crash.
    window_start = d.get("window_started_at")
    if (isinstance(window_start, bool) or not isinstance(window_start, (int, float))
            or not math.isfinite(float(window_start))):
        window_start = None
    fields = d.get("fields") or {}
    skipped = []
    refused = []
    for step in steps_for(branch, tier):
        if step in abandoned or step in gated:
            continue
        artifact = fields.get(step)
        if not artifact:
            skipped.append((step, "no artifact recorded"))
            continue
        if step == "re-arm":
            if not rearm_shape(artifact, started, now):
                skipped.append((step, f"no arm epoch inside the round window ({artifact})"))
            continue
        try:
            mtime = os.path.getmtime(artifact)
        except OSError:
            skipped.append((step, f"missing ({artifact})"))
            continue
        if not in_window(mtime, started, now, limit, window_start):
            skipped.append((step, f"not produced this round ({artifact})"))
            continue
        try:
            with open(artifact, encoding="utf-8") as fh:
                text = fh.read()
        except OSError:
            skipped.append((step, f"unreadable ({artifact})"))
            continue
        if step == "needs-you":
            ok = needs_you_shape(text)
        elif step == "readings":
            ok = readings_shape(text)
        elif step == "digest":
            ok = digest_shape(text)
        elif step == "drive":
            ok = drive_shape(text)
        else:
            ok = sweep_shape(text)
        if not ok:
            token = refusal_token(text)
            if token:
                refused.append((step, f"{token} ({artifact})"))
            else:
                skipped.append((step, f"not the producer's shape ({artifact})"))
    # The fleet tier reads no goal verdicts; only the goal/topic receipt can carry them.
    if branch != "fleet":
        skipped.extend(keepalive_skips(d, started, now))
    return skipped, refused


def _write_debt_for(s: str, branch: str, skipped: list) -> bool:
    """Rewrite the debt from `skipped`. Returns False when the write failed.

    Rewritten on EVERY evaluation, never appended to: a round that did its work pays
    the previous round's debt simply by passing, and a round that skips again re-opens
    it. `--start` deliberately does not touch this file.

    FLEET ONLY. The goal/topic tier shares `--check`, but nothing there chains
    `--debt` — only `drive.md` does now (the keep-alive leg that also chained it was retired) — so writing
    the file for that tier would create state no command reads. The sentinel still
    fires there; only the carry is fleet-scoped, which is what it was designed for.
    """
    if branch != "fleet":
        return True
    try:
        write_debt(s, [step for step, _ in skipped])
        return True
    except OSError as e:
        # A read-only or full state dir must not turn a verdict into a traceback: the
        # caller reads the exit code. The debt is left as it was — stale, not cleared.
        print(f"could not write {debt_path(s)}: {e}", file=sys.stderr)
        return False


def _latest_mtime(d: dict, ceiling: float = None):
    """The latest artifact mtime recorded against the receipt, or None if there is none.

    `ceiling` bounds it: an artifact written after it is not counted.
    """
    latest = None
    for artifact in (d.get("fields") or {}).values():
        try:
            mtime = os.path.getmtime(artifact)
        except OSError:
            continue
        if ceiling is not None and mtime > ceiling:
            continue
        if latest is None or mtime > latest:
            latest = mtime
    return latest


def _round_end(d: dict, started: float):
    """The round's own end: the latest mtime among the artifacts it recorded.

    `None` when the round recorded no artifact at all — the one case where a lapsed
    window genuinely means "nothing to judge". Goal and topic rounds are never
    `--finish`ed, so `round_ended_at` is permanently absent for them and the receipt
    holds no end; the last artifact's mtime is the only end they have.

    ⚠️ Never below `started`: an artifact dated before the round opened (a stale file
    re-recorded) must not make the round look negative-length.
    """
    latest = _latest_mtime(d)
    return None if latest is None else max(latest, started)


def _round_end_within(d: dict, started: float, ceiling: float):
    """The latest artifact mtime at or before `ceiling`, or None if none is.

    ⚠️ **Why the duration term needs its own end.** `_round_end()` takes the latest
    mtime over every recorded field, and a receipt can absorb an artifact from a LATER
    round: `record()` refuses without a `round_started_at`, but it does not require a
    fresh `--start`, so a leg that runs after the next round opened writes into the
    previous round's receipt. Measured 2026-12-14 over the live state: two subjects
    whose rounds completed normally showed spans of 27 138 s and 54 217 s purely from
    that, and both flipped to `ROUND OVER BUDGET` while `--check` called the same round
    `ROUND COMPLETE`. The cadence limit is the principled ceiling — an artifact written
    after `started + limit` cannot belong to a round that was due to be superseded by
    then — so the duration term measures only what the round itself produced.

    `_round_end()` keeps its unbounded reading: the lapsed branch uses it to decide
    whether the round recorded ANY artifact, which absorption does not change.
    """
    latest = _latest_mtime(d, ceiling)
    return None if latest is None else max(latest, started)


def _over_budget(s: str, d: dict, started: float, limit: float) -> bool:
    """True (and prints the verdict) when the round ran past its own duration budget.

    ⚠️ **Evaluated only for a round whose steps all resolved.** A round that skipped a
    step is `INCOMPLETE ROUND`, and that is the more actionable finding: reporting it as
    STALLED would hide which step is missing behind a duration number. So the duration
    term runs where the round is otherwise complete, and it ADDS a verdict rather than
    reordering the existing ones.

    ⚠️ **The DURATION bound, beside the cadence bound and never replacing it.** The
    cadence limit answers "how recently did this round start"; it says nothing about how
    long the round ran, so a round that runs far past its own norm stays green as long
    as it starts on time — an over-loaded manager invisible to the instrument built to
    show it.

    The span is the round's OWN: start to the last artifact it produced. It is never
    `now - started`, and it stops at the cadence limit, which keeps this out of two
    false-positive classes at once — the false-`INCOMPLETE` class the lapsed branch was
    repaired for (a round that did its work in a normal span passes however long ago it
    started), and an artifact a LATER round recorded into this receipt (see
    `_round_end_within`).
    """
    slack = _slack(s)
    budget_seconds = duration_budget(s, started, slack)
    if budget_seconds is None:
        return False
    duration_end = _round_end_within(d, started, started + limit)
    if duration_end is None:
        return False
    ran = duration_end - started
    if ran <= budget_seconds:
        return False
    earlier = sum(1 for start, _ in deduped_rounds(s) if abs(start - started) > 1)
    print(f"{OVER_BUDGET_SENTINEL} — ran {int(ran)}s, duration budget "
          f"{math.ceil(budget_seconds)}s (longest of {earlier} earlier rounds + "
          f"{int(slack)}s); the round ran longer than this subject ever runs")
    return True


def _no_artifact(s: str, d: dict, started: float, now: float,
                 branch: str = "", tier: str = "goal") -> bool:
    """True (and prints the verdict) when a round ran past its budget and recorded no sweep.

    ⚠️ **The observable is the ABSENT `fields.sweep`** — `record()` writes a field only
    when the leg records it, so a sweep that was dispatched and died without producing
    leaves the field out. This is NOT a payload-mtime-vs-`recorded_at` check:
    `recorded_at` in the predispatch store is an identity ("when the digest last
    changed"), not a freshness value, and a quiet tick writes nothing — that probe would
    fire on healthy rounds.

    ⚠️ **The clock is `elapsed = now - started`, not the artifact span.** `_over_budget`
    measures `_round_end_within(d, started, started + limit) - started`; a leg that hangs
    after the earlier artifacts landed has no artifact at the hang, so a span-based check
    would read `INCOMPLETE ROUND` on the motivating sample (round `1797259267`: sweep
    dispatched over 155 rows, 17 min, nothing produced).

    ⚠️ **An entirely empty `fields` stays `EXIT_SKIPPED`** — the existing
    `skipped: receipt — … recorded no artifact` verdict. This term fires only when the
    round recorded SOME artifact and `sweep` is the missing one, and only above the
    duration budget: below it, a missing sweep is the ordinary `skipped: sweep` case.
    """
    # Only a round that OWES a sweep can lack one: the fleet tier's steps are
    # (`re-arm`, `digest`) — `sweep` is not among them, so a fleet round would read as
    # no-artifact on every over-budget tick.
    if "sweep" not in steps_for(branch, tier):
        return False
    budget_seconds = duration_budget(s, started)
    if budget_seconds is None:
        return False
    fields = d.get("fields") or {}
    if not fields or fields.get("sweep"):
        return False
    elapsed = max(now - started, 0.0)
    if elapsed <= budget_seconds:
        return False
    print(f"{NO_ARTIFACT_SENTINEL} — ran {int(elapsed)}s, duration budget "
          f"{math.ceil(budget_seconds)}s; no sweep artifact recorded — the round ran past "
          f"its budget and produced nothing")
    return True


def check(topic: str, branch: str = "", now: float = None, tier: str = "goal") -> int:
    now = time.time() if now is None else now
    s = slug(topic, branch)
    d = read_receipt(s)
    started, limit, basis = window(s, now)

    if started is None:
        print(f"{SENTINEL} — skipped: receipt — no receipt for {s}; the round did not write one")
        return EXIT_SKIPPED
    if (now - started) > limit:
        # ⚠️ **The cadence limit has lapsed — that is a fact about the round's START,
        # never evidence that its work is missing.** `limit` is `observed_period() + 180`
        # (the p90 of the arm-to-arm gaps, imported from `manager-liveness`), so it
        # answers "how often do rounds fire", not "how long may a round run". Bailing
        # here reported a round that wrote every step as `INCOMPLETE ROUND` — measured
        # 2026-12-12: the 13:46:59 goal round wrote needs-you, readings, sweep and drive
        # and finished 14:10:58, yet `--check` still called it INCOMPLETE at 17:15
        # purely because its start was 11 439 s old.
        #
        # So judge the round by its OWN step evidence: the span from its start to the
        # last artifact it recorded. `_skips` then asks whether each step was produced
        # inside the round it belongs to — the question the receipt can answer — rather
        # than whether the round began inside the current cadence window.
        round_end = _round_end(d, started)
        if round_end is None:
            print(f"{SENTINEL} — skipped: receipt — round started {int(now - started)}s ago, "
                  f"limit {math.ceil(limit)}s {basis}; the round recorded no artifact, so it "
                  f"cannot be judged complete")
            return EXIT_SKIPPED
        span = max(round_end - started, 0.0)
        skipped, refused = _skips(s, branch, d, started, span, round_end, tier)
        _write_debt_for(s, branch, skipped)
        # ⚠️ BEFORE the `skipped` print loop and return: a round that ran past its budget
        # with no sweep artifact is NO-ARTIFACT ROUND (17), not merely INCOMPLETE ROUND
        # (11) — printing both sentinels would contradict itself.
        if _no_artifact(s, d, started, now, branch, tier):
            return EXIT_NO_ARTIFACT
        for step, why in skipped:
            print(f"{SENTINEL} — skipped: {step} — {why}")
        for step, why in refused:
            print(f"{REFUSED_SENTINEL} — refused: {step} — {why}")
        if skipped:
            return EXIT_SKIPPED
        if refused:
            return EXIT_REFUSED
        if _over_budget(s, d, started, limit):
            return EXIT_OVER_BUDGET
        print(f"ROUND COMPLETE — started {int(now - started)}s ago, ran {int(span)}s "
              f"(the cadence limit of {math.ceil(limit)}s had lapsed; judged on the round's "
              f"own step evidence, {basis})")
        return 0

    skipped, refused = _skips(s, branch, d, started, limit, now, tier)
    _write_debt_for(s, branch, skipped)

    # ⚠️ BEFORE the `skipped` print loop and return, same as the lapsed branch: a round
    # past its budget with no sweep artifact is NO-ARTIFACT ROUND (17), not merely
    # INCOMPLETE ROUND (11) — printing both sentinels would contradict itself.
    if _no_artifact(s, d, started, now, branch, tier):
        return EXIT_NO_ARTIFACT
    for step, why in skipped:
        print(f"{SENTINEL} — skipped: {step} — {why}")
    for step, why in refused:
        print(f"{REFUSED_SENTINEL} — refused: {step} — {why}")
    # A skip outranks a refusal: the round still owes a step, so it is INCOMPLETE and
    # the refusal is reported alongside it. Only when every unresolved leg is a refusal
    # does the round read as complete-but-refused, with its own exit code.
    if skipped:
        return EXIT_SKIPPED
    if refused:
        return EXIT_REFUSED
    if _over_budget(s, d, started, limit):
        return EXIT_OVER_BUDGET
    return 0


def debt(topic: str, branch: str = "", now: float = None, only=None) -> int:
    """Print the open debt; exit EXIT_DEBT_OPEN while any step is unpaid.

    ⚠️ **`only` scopes the GATE, never the record.** A leg passes the steps it actually
    consumes, and only those can stop it; the debt file is still rewritten with every
    step the round owes, so `--check` and the other gated legs see exactly what they
    saw before. Measured 2026-11-05 on the Fleet Manager: 2 of 25 keepalive gate
    calls exited 12 on `debt: digest` because the round reached row 5b while the
    sweep reader was still running in the background (06:57:39; digest recorded at
    07:05:35). The keepalive procedures read `park-event.py` and `park-nudge.py`
    (both since deleted), the worker keep-alive (`pkg/worker_keepalive_decider.go`)
    and the topic keep-alive (`pkg/topic_keepalive.go`), never the digest, so a digest
    owed is no reason to skip them.

    ⚠️ **It RE-EVALUATES the round in progress, it does not merely read the file.**
    The gate runs at router rows 5 / 5b / 5c, and the tail's `--check` is row 19 — so
    a file-only read would gate every round on the *previous* round's verdict. That is
    wrong in both directions: a round that has already swept its digest would still be
    blocked by a debt it has paid, and the round that actually skipped would not be
    blocked at all. Judging the current receipt fixes both, and it is what makes
    `--debt && <leg>` a prevention rather than a one-round penalty.

    The file is still what the verdict is written to, so a round that never runs the
    tail but does run its legs still records its own skip. When the round cannot be
    judged at all — no receipt, or its window lapsed — the carried file is the only
    evidence there is, and it is what gets read.
    """
    s = slug(topic, branch)
    now = time.time() if now is None else now
    started, limit, _basis = window(s, now)
    if started is not None and (now - started) <= limit:
        skipped, _refused = _skips(s, branch, read_receipt(s), started, limit, now)
        steps = [step for step, _ in skipped]
        if not _write_debt_for(s, branch, [(step, "") for step in steps]):
            return 2
    else:
        try:
            steps = read_debt(s)
        except OSError as e:
            # Unreadable, not empty. Exiting 0 here would run a leg while a debt is
            # owed, which is the exact failure the gate exists to stop.
            print(f"cannot read {debt_path(s)}: {e}", file=sys.stderr)
            return 2
    if only:
        steps = [step for step in steps if step in only]
    for step in steps:
        print(f"debt: {step}")
    return EXIT_DEBT_OPEN if steps else 0


def abandon(topic: str, branch: str, step: str) -> int:
    """Pay ONE skipped step: drop it from the debt, record when it was paid.

    This is the task's single recovery verb. It is deliberately not a way to silence
    the arm: blocking the arm is what makes `fleet-keeper` (launchd, 60 s) see a
    false lapse and resurrect the round, so the recovery has to be an explicit,
    recorded statement that this step will not be done — never a refusal to re-arm.
    """
    s = slug(topic, branch)
    try:
        steps = read_debt(s)
    except OSError as e:
        print(f"cannot read {debt_path(s)}: {e}", file=sys.stderr)
        return 2
    if step not in steps:
        print(f"no open debt for {step} on {s}", file=sys.stderr)
        return 2
    write_debt(s, [x for x in steps if x != step])
    # `write_debt`'s empty branch unlinks and swallows an OSError, while its
    # non-empty branch goes through `write_atomic` and raises. Reporting success on
    # the silent path would leave `--debt` exiting 12 while this verb claimed the
    # step was paid — so read the result back rather than trusting the write.
    try:
        still_owed = step in read_debt(s)
    except OSError as e:
        print(f"cannot re-read {debt_path(s)}: {e}", file=sys.stderr)
        return 2
    if still_owed:
        print(f"could not pay {step} on {s}: the debt file is unchanged", file=sys.stderr)
        return 2
    with open(abandoned_path(s), "a", encoding="utf-8") as fh:
        fh.write("%.3f %s\n" % (time.time(), step))
    print(f"abandoned {s} {step}")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Per-round receipt for manager loops.",
        epilog=(
            "A skipped round prints `INCOMPLETE ROUND — skipped: <step> — <why>` and "
            "exits 11; on the fleet tier the skipped steps are also written to "
            "`<slug>.debt` beside the receipt. A leg whose upstream producer refused "
            "(`<TOOL>-REFUSED:`) is not a skip: it prints `REFUSED LEG — refused: "
            "<step> — <token>` and, when it is the only unresolved leg, exits 15 — a "
            "complete, correct round is never reported as `INCOMPLETE ROUND`. `--debt` "
            "exits 12 while that file is non-empty, so a leg chained `--debt && <leg>` "
            "cannot run ahead of the step that is owed. `--start` does not clear it: the "
            "debt outlives the round that caused it. `--abandon --step <step>` is the one "
            "recovery verb — it pays a step the round genuinely will not do and records it "
            "in `<slug>.abandoned`, which `--check` honours for the round it was paid in "
            "and no later one, so re-running that same round's `--check` exits 0 while "
            "an old payment cannot excuse the step forever."
        ),
    )
    mode = ap.add_mutually_exclusive_group(required=True)
    mode.add_argument("--start", action="store_true",
                      help="begin a round (manager, tick head); opens the artifact window "
                           "at the previous round's end")
    mode.add_argument("--finish", action="store_true",
                      help="close the round: stamp round_ended_at (manager, round tail); "
                           "refuses with exit 13 while the round is in flight (no "
                           "<round>.round hand-back)")
    mode.add_argument("--record", action="store_true", help="record a step's artifact")
    mode.add_argument("--sweep-seconds", metavar="N",
                      help="record the sweep leg's own dispatch-to-return wall clock, in "
                           "seconds, on this round's receipt (a measurement, not an "
                           "artifact: it sits at the receipt's top level and --start clears "
                           "it with the rest of the round's bookkeeping)")
    mode.add_argument("--handback", action="store_true",
                      help="fleet only: write a round's `<round>.round` hand-back file "
                           "(the delegate's completion signal) and print its path; needs "
                           "--round, the id the delegate was dispatched with")
    mode.add_argument("--check", action="store_true", help="validate the round (manager, tail)")
    mode.add_argument("--budget", action="store_true",
                      help="the delegate's brake: prints the time left in the round and "
                           "exits 14 once it is spent, so the delegate stops dispatching "
                           "legs and hands back with the rest `not-run`")
    mode.add_argument("--debt", action="store_true",
                      help="print the open debt; exits 12 while any step is unpaid, 0 when clear")
    mode.add_argument("--abandon", action="store_true",
                      help="pay ONE skipped step (needs --step): removes it from the debt "
                           "and records it in <slug>.abandoned, which --check honours for "
                           "the round it was paid in and no later one")
    mode.add_argument("--gate", action="store_true",
                      help="record that the frozen-tree predicate suppressed ONE step "
                           "(needs --step): writes <slug>.gated, which --check honours for "
                           "THIS round only, so the round reports complete instead of "
                           "carrying debt for a leg it never owed. A different claim from "
                           "--abandon: that one pays an owed leg, this one records that the "
                           "leg was not owed. Only the predicate may call it")
    mode.add_argument("--render-cached", action="store_true",
                      help="print the cached sweep payload with a FRESH timestamped marker "
                           "for this tick — the gated tick's table, per the operator's "
                           "2026-09-15 and 2026-09-20 rulings. The payload's own first line "
                           "is stale and is replaced, never replayed. With no payload to "
                           "replay it still prints the marker plus a full box built from the "
                           "tracked set, naming the absence — never a silent empty tick")
    mode.add_argument("--tokens", action="store_true",
                      help="print the COMPLETED PREVIOUS round's output-token spend: parent "
                           "transcript plus subagents/*.jsonl, windowed "
                           "previous_round_started_at → previous_round_ended_at (one-tick "
                           "lag), deduped by message.id; n/a (baseline) on the first tick; "
                           "refuses when the receipt carries no previous round end")
    mode.add_argument("--snapshot", action="store_true",
                      help="copy the tier's sweep payload to <payload>.prev — run at the "
                           "sweep leg's HEAD, before the leg rewrites the payload")
    mode.add_argument("--count", action="store_true",
                      help="print the moved-row count: goal rows whose Status/Phase/Met "
                           "changed since <payload>.prev; `n/a (baseline)` on the first tick")
    mode.add_argument("--record-verdict", action="store_true",
                      help="topic tier: a `resume`/`restart` keep-alive verdict the round now "
                           "owes an outcome for (needs --goal --vault --verdict --session); "
                           "the round writes it when it reads the verdict")
    mode.add_argument("--record-outcome", action="store_true",
                      help="topic tier: what the round did with --goal's open verdict "
                           "(needs --goal --outcome)")
    ap.add_argument("--goal", help="with --record-verdict/--record-outcome: the goal")
    ap.add_argument("--vault", help="with --record-verdict: the vault root the probe read")
    ap.add_argument("--verdict", choices=OWING_VERDICTS, help="with --record-verdict")
    ap.add_argument("--session", default="",
                    help="with --record-verdict: the recorded id; with --tokens: the "
                         "transcript's session (defaults to $CLAUDE_CODE_SESSION_ID)")
    ap.add_argument("--outcome",
                    help="with --record-outcome: `executed`, `refused:<token>` or "
                         "`deferred:busy-target`")
    ap.add_argument("--topic")
    ap.add_argument("--subject", help="alias for --topic; the fleet tier's name for it")
    ap.add_argument("--branch", default="",
                    help="the session tier; `fleet` selects the fleet round's steps")
    ap.add_argument("--tier", default="goal", choices=TIERS,
                    help="which round owes which steps: `goal` (the default, owes `drive`) "
                         "or `topic` (owes no drive leg). Selects the step tuple only and "
                         "never reaches the state slug, so it cannot orphan a receipt")
    ap.add_argument("--step", choices=ALL_STEPS)
    ap.add_argument("--path", help="the artifact the step produced")
    ap.add_argument("--force", action="store_true",
                    help="with --finish --branch fleet: close a round whose delegate is "
                         "GONE (crashed turn). Needs --reason; the close is recorded on "
                         "the receipt as forced_finish")
    ap.add_argument("--reason", help="with --finish --force: why the round is closed "
                                     "without a hand-back")
    ap.add_argument("--text", default="",
                    help="with --handback: the file's body (a one-line summary)")
    ap.add_argument("--round", help="with --handback: the delegate's OWN round id, taken "
                                    "from the dispatch inputs — never the current "
                                    "receipt's, which a stale delegate would mislabel")
    ap.add_argument("--only", action="append", choices=FLEET_STEPS, metavar="STEP",
                    help="with --debt: gate only on this step (repeatable). The debt "
                         "file still records every owed step; only the exit code and "
                         "the printed lines are scoped")
    a = ap.parse_args()
    subject = a.subject or a.topic
    # Validate here as well as in `slug()`: the CLI owes an argparse usage error, not a
    # traceback, and the tier check keeps a fleet step off a goal receipt where
    # `steps_for()` would never look for it.
    if a.branch not in BRANCHES:
        ap.error(f"--branch must be one of {BRANCHES}, got {a.branch!r}")
    # `--tier` selects the goal/topic step tuple and nothing else, so pairing it with the
    # fleet branch is a silent no-op — the fleet round is the only tier that owes neither
    # tuple. Refuse rather than accept a flag that changes nothing: a caller that passes
    # it believes it selected something.
    if a.tier != "goal" and a.branch == "fleet":
        ap.error("--tier selects the goal/topic tuple and means nothing with --branch fleet")
    if a.step and a.step not in steps_for(a.branch, a.tier):
        ap.error(f"--step {a.step!r} is not a {a.branch or a.tier} step")
    if not subject:
        ap.error("--topic or --subject is required with every mode")
    if a.only and not a.debt:
        ap.error("--only scopes the --debt gate and means nothing with any other mode")
    # A flag that changes nothing is refused, not ignored: a caller that passes --force
    # believes it is forcing something.
    if (a.force or a.reason) and not a.finish:
        ap.error("--force/--reason belong to --finish")
    if a.check:
        return check(subject, a.branch, tier=a.tier)
    if a.budget:
        return budget(subject, a.branch)
    if a.render_cached:
        return render_cached(subject, a.branch, tier=a.tier)
    if a.tokens:
        return spend_tokens(subject, a.branch, session=a.session or "")
    if a.snapshot:
        return snapshot(subject, a.branch, tier=a.tier)
    if a.count:
        return count_moved(subject, a.branch, tier=a.tier)
    # `--debt` and `--abandon` are fleet-only by construction: `check()` writes the
    # file only for `--branch fleet`, so the goal/topic tier would read an empty file
    # and exit 0 — a gate that always passes. Refusing is the only honest answer; a
    # leg that forgot `--branch fleet` would otherwise run while a debt is owed.
    if a.debt:
        if a.branch != "fleet":
            ap.error("--debt is fleet-only: the goal/topic tier writes no debt, so an "
                     "empty read there would be a false clear. Pass --branch fleet.")
        return debt(subject, a.branch, only=a.only)
    if a.abandon:
        if a.branch != "fleet":
            ap.error("--abandon is fleet-only: only the fleet tier opens a debt. "
                     "Pass --branch fleet.")
        if not a.step:
            ap.error("--abandon needs --step")
        return abandon(subject, a.branch, a.step)
    if a.gate:
        # Deliberately NOT fleet-scoped, unlike `--abandon`. The predicate applies to
        # every tier, and the goal/topic tier is where it is most needed — `--abandon`
        # refuses there because no debt file is written, but `--gate` writes a state
        # `--check` honours directly, so it is that tier's only recovery path.
        if not a.step:
            ap.error("--gate needs --step")
        return gate(subject, a.branch, a.step)
    if a.sweep_seconds is not None:
        # Fleet-tier measurement: the sweep leg's own wall clock. Not a step artifact, so
        # it never reaches `--record`/`fields`; the receipt's top level is its home.
        if a.branch != "fleet":
            ap.error("--sweep-seconds is fleet-only: the sweep leg is the fleet round's, "
                     "and a goal/topic receipt has no sweep to measure. Pass --branch fleet.")
        return record_sweep_seconds(subject, a.branch, a.sweep_seconds)
    if a.record_verdict or a.record_outcome:
        # Goal verdicts ride the goal/topic receipt only; the fleet tier owes none.
        if a.branch:
            ap.error("--record-verdict/--record-outcome are topic-tier: pass no --branch")
        if not a.goal:
            ap.error("--record-verdict/--record-outcome need --goal")
        if a.record_verdict:
            if not a.vault or not a.verdict:
                ap.error("--record-verdict needs --vault and --verdict")
            return record_verdict(subject, a.goal, a.vault, a.verdict, a.session)
        if not a.outcome:
            ap.error("--record-outcome needs --outcome")
        return record_outcome(subject, a.goal, a.outcome, a.verdict or "")
    if a.handback:
        if a.branch != "fleet":
            ap.error("--handback is fleet-only: only the fleet round reads the hand-back "
                     "file, so a goal/topic write here would be a dead artifact. "
                     "Pass --branch fleet.")
        return handback(subject, a.branch, a.text, a.round)
    if a.start:
        return start(subject, a.branch)
    if a.finish:
        # `--force`/`--reason` are fleet-only for the same reason `--abandon` is: the
        # hand-back refusal exists for the fleet round, and a goal/topic receipt that
        # accepted a forced close would record a reason nothing reads.
        if (a.force or a.reason) and a.branch != "fleet":
            ap.error("--force/--reason are fleet-only: only the fleet round writes a "
                     "hand-back. Pass --branch fleet.")
        if a.reason and not a.force:
            ap.error("--reason is the forced close's record; it needs --force")
        return finish(subject, a.branch, force=a.force, reason=a.reason or "")
    if not a.step or not a.path:
        ap.error("--record needs --step and --path")
    return record(subject, a.branch, a.step, a.path)


if __name__ == "__main__":
    sys.exit(main())
