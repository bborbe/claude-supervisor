#!/usr/bin/env python3
"""Adopt the live workers an exited manager left behind, so their gates have one owner.

When a manager exits, the workers it spawned do not. `gate-owner-filter.py` resolves
ownership from the spawn edge, so those workers keep a `parent_session` pointing at a
session that is gone: hop 3 still reads it as a manager, hop 4 finds it absent from the
registry, and the pane is emitted `dead-manager` -- to EVERY manager's watcher, because a
dead manager's panes are deliberately kept rather than dropped. Nobody owns them, and
everybody is woken by them.

Measured 2026-10-06 20:27-21:01: spawner `b34530bd` (exited) left panes 192 and 188, and
spawner `f37d6f6a` (exited) left pane 283. Attention Manager and UI Manager each reported
the same gates independently -- duplicate escalation of gates no one had taken on.

This script is the missing step: it finds those workers on a fleet tick and records an
adoption, so the filter's claim arm can route each gate to exactly one manager.

⚠️ **Adoption is a CLAIM, never a re-parent.** `parent_session` is not rewritten. The
filter's own header records why: re-pointing it falsifies provenance, and while both
managers are live it moves the blindness to the other session. The claim store
(`ownership-claim.py`) is the record, and the filter already reads it.

⚠️ **The adopter is resolved by subject, with the tick's own session as the fallback.**
The rule, decided 2026-10-06: a same-subject live successor manager if exactly one
exists, else the session running the tick (the Fleet Manager, on a fleet tick). Subject
comes from `~/.claude/state/worker-manager/<sid>.json`, written by the recording block in
`docs/subject-resolution.md` § Recording.

  * Exactly one live session recording the exited manager's subject adopts.
  * Zero matches, MORE THAN ONE match, or no subject file at all fall back. Ambiguity
    falls back rather than picking: two managers sharing a subject are two managers whose
    gates this script cannot tell apart, and guessing would silence one of them.
  * The no-subject-file case is common, not exotic -- a manager that armed no loop writes
    none. Measured against the two managers in the incident above: `b34530bd` has a
    subject file (`BRO-21389 MDM via REST`), `f37d6f6a` has none. Both branches are real.

⚠️ **A stood-down subject is skipped, and the skip is REPORTED.** `/supervisor:stop` writes
`<branch>--<slug>.stopped` in the sweep-gate state dir and the operator's act says that
subject's work is not to be picked up. Adoption would hand its stranded workers to a new
owner and re-open exactly that work by another door, so the row is skipped before the claim
is attempted and printed as `skipped: manager <sid8> — subject "<subject>" stood down
(<marker>)`. The marker read is `claude-wrapper manager-liveness --json`'s `stopped`
field -- the one reader, shared with `open-queue.py`, never a second copy of the path.
That field is computed from the marker file alone (`pkg/managerliveness/json.go`); the
Python `is_subject_stopped()` helper prefers the page's `running` but has no live caller.

⚠️ **Liveness is registry ∪ heartbeat, and the worker must be LIVE.** The registry is
pid-keyed and cannot see a headless in-process worker; the heartbeat store covers exactly
those. Reading either alone answers `0` or misses a population -- `worker-sessions.py`
carries the measurement. This script builds the same union from the same primitives
(`session-identity.py` and `live-workers.py`, both loaded directly) rather than calling
`live_workers()`, because that function also
excludes auto-resumes, and that exclusion belongs to the fleet's spawn-target count: an
auto-resumed worker whose manager exited is stranded like any other.

⚠️ **The ledger's own `status` is not a liveness source.** Measured 2026-10-01: 824 of
1075 entries read `running` against 26 live registry sessions. Neither is `ended_at`,
which 179 of 1392 records carry -- the registry and the heartbeat store are the channels.

Storage: claims are written through `ownership-claim.py`, never here. Its `claim` is the
single writer, and its lock is what makes "claimed exactly once" true when two managers
tick at the same moment.

Exit codes: 0 on a completed read (including "nothing to adopt"), 1 when a store the
decision depends on could not be read -- an unreadable registry is NOT an empty one, and
adopting against it would move ownership on evidence nobody has.
"""

import argparse
import importlib.util
import json
import os
import subprocess
import sys

_HERE = os.path.dirname(os.path.abspath(__file__))

# The same override the inbox view honours, so a reader pointed at a fixture directory and the
# writer that fills it cannot drift.
SUBJECTS = os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR") or os.path.expanduser(
    "~/.claude/state/worker-manager"
)

OWNERSHIP_SCRIPT = os.path.join(_HERE, "ownership-claim.py")

#: The `claude-wrapper` binary — the Go `manager-liveness` subcommand owns the
#: stand-down marker read. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _go_timeout():
    """The outer subprocess timeout for a `claude-wrapper` read, ABOVE its internal ps budget.

    The Go `session-identity` read spends up to `SUPERVISOR_PS_BUDGET` seconds (default 20 s)
    inside its own `ps` probe and answers UNKNOWN when the budget is exhausted. An outer
    timeout equal to that budget kills the process at the same instant, before its answer is
    printed — a slow-but-answerable read would read as unreadable and refuse adoption.
    """
    raw = os.environ.get("SUPERVISOR_PS_BUDGET", "")
    try:
        budget = float(raw)
    except ValueError:
        budget = 20.0
    if not (budget > 0) or budget == float("inf"):
        budget = 20.0
    return budget + 10.0

#: The manager tier's branches, in probe order — the set `manager-liveness --json`
#: answers. A literal, not the predicate: the Go binary owns `is_subject_stopped`.
LIVENESS_BRANCHES = ("goal", "topic", "fleet", "task")


def _liveness_json(*args):
    """`claude-wrapper manager-liveness --json` as a dict, or None on failure."""
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "manager-liveness", "--json", *args],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0 or not (proc.stdout or "").strip():
        return None
    try:
        return json.loads(proc.stdout)
    except ValueError:
        return None


def _wrapper_json(args, timeout=None):
    """`claude-wrapper <args…>` as a parsed JSON object, or None on failure."""
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, *args],
            capture_output=True, text=True,
            timeout=_go_timeout() if timeout is None else timeout)
    except (OSError, subprocess.SubprocessError):
        return None
    if not (proc.stdout or "").strip():
        return None
    try:
        payload = json.loads(proc.stdout)
    except ValueError:
        return None
    return payload if isinstance(payload, dict) else None


def _registry(directory=None):
    """`{sid: record}` via `claude-wrapper session-identity --json`, or None unreadable."""
    args = ["session-identity", "--json"]
    if directory:
        args += ["--dir", str(directory)]
    payload = _wrapper_json(args)
    if payload is None or not payload.get("ok"):
        return None
    return payload.get("registry") or {}


def _registry_entries(directory=None):
    """`[(path, rec), ...]` via `claude-wrapper session-identity --json --entries`, or None."""
    args = ["session-identity", "--json", "--entries"]
    if directory:
        args += ["--dir", str(directory)]
    payload = _wrapper_json(args)
    if payload is None or not payload.get("ok"):
        return None
    return [(entry.get("path", ""), entry.get("record") or {})
            for entry in (payload.get("entries") or [])]


def _live_workers(directory=None, ttl=60):
    """`claude-wrapper live-workers --json` payload, or None when the store is unreadable."""
    args = ["live-workers", "--json", "--ttl", str(ttl)]
    if directory is not None:
        args += ["--dir", str(directory)]
    payload = _wrapper_json(args)
    if payload is None or not payload.get("ok"):
        return None
    return payload

# Exit code `ownership-claim.py claim` returns when a LIVE manager already holds the
# session. Not an error: it is the single-owner guarantee doing its job.
HELD = 3


def _load(module_name, filename):
    """Import a sibling script by path. They are shipped side by side, not installed."""
    spec = importlib.util.spec_from_file_location(module_name, os.path.join(_HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The shared ownership readers (`is_manager`, `load_ledger_checked`, `load_claims`) live in
# `session-ownership.py`, extracted from the filter so this script no longer imports the
# filter at all. Imported rather than reimplemented: two copies of "what is a manager" would
# drift, and the drift would be silent -- this script would adopt on a predicate the router
# does not use.
so = _load("session_ownership", "session-ownership.py")
# The vault-root resolver and the stand-down page read (`running: false`), shared
# with `owner.py` so the two readers of the same page cannot drift.
owner = _load("owner", "owner.py")

# The ONE stand-down marker read (`<branch>--<slug>.stopped`), owned by the Go
# `manager-liveness` subcommand that writes it (`/supervisor:stop` -> `--stop`).
# Delegated for the same reason as `is_manager`: a copy would drift from the writer,
# and the drift would be silent -- this script would hand a deliberately stood-down
# subject's workers to a new owner, which is the defect it exists to avoid.


def normalise(text):
    """Fold a subject for comparison.

    Casefolded and whitespace-collapsed, because the store's subjects are free text
    written by hand: `Personal` and `personal` are the same subject, and the filter's
    header records the same unnormalized-subject problem as the reason it refused to
    scope itself by topic. Here the cost of a miss is a fallback, not a wrong verdict.
    """
    return " ".join((text or "").split()).casefold()


def subject_of(session_id, subjects_dir=SUBJECTS):
    """The normalized subject `session_id` recorded, or None when it recorded none."""
    if not session_id:
        return None
    try:
        with open(os.path.join(subjects_dir, session_id + ".json"), encoding="utf-8") as handle:
            record = json.load(handle)
    except (OSError, ValueError):
        return None
    if not isinstance(record, dict):
        return None
    return normalise(record.get("subject")) or None


def live_session_ids(registry_dir=None, heartbeat_dir=None, registry_out=None):
    """Registry ∪ heartbeat as a set of session ids, or None when a store is unreadable.

    `registry_out` is an optional dict this fills with the registry records it read, so a
    caller that also needs a worker's own `status` does not re-read the same store. It is
    an out-parameter rather than a second return value so every existing caller and test
    keeps its signature.

    None is not "nothing is live" -- it is unknown, and the caller must refuse rather than
    adopt. A missing registry would otherwise read every manager as exited and hand its
    workers to the fallback, which is a silent ownership move on no evidence.
    """
    registry = _registry(registry_dir)
    if registry is None:
        return None
    # The heartbeat store is read through its own reader, `claude-wrapper live-workers
    # --json` — the Go home of `live-workers.py`. The store still holds the rows this
    # union needs.
    live_payload = _live_workers(heartbeat_dir, ttl=60)
    if live_payload is None:
        return None
    heartbeats = live_payload.get("workers") or []
    if registry_out is not None:
        # ⚠️ **The RAW records, not the dict's normalised view.** That view carries
        # only `{pid, status, name, alive}` — `entrypoint` is dropped — so a caller keying
        # its population on `entrypoint` would read `None` on every row and report nothing
        # while looking correct. `session-identity --entries` is the same file read as the
        # list shape, and it keeps the field.
        entries = _registry_entries(registry_dir)
        if entries is None:
            # ⚠️ **Not silent.** An unreadable registry here means the parked population
            # was never read, so the `parked:` line reports nothing for a reason — and an
            # empty line and a clean fleet must not render the same.
            sys.stderr.write(
                "adopt-orphans: registry re-read failed -- the parked population was not "
                "measured this round\n"
            )
        for _path, rec in entries or []:
            session_id = rec.get("sessionId") or rec.get("session_id")
            if session_id:
                registry_out[session_id] = rec
    live = set(registry)
    for stamp in heartbeats:
        session_id = stamp.get("session_id")
        # `state` defaults to `live` for a stamp written before the field existed;
        # `unknown` is a cluster stamp whose own store could not be read, which is
        # "cannot tell" and never liveness.
        if session_id and stamp.get("state", "live") == "live":
            live.add(session_id)
    return live


def stranded_workers(ledger, live):
    """{exited manager sid: [worker sid, ...]} for LIVE workers whose spawner is gone.

    The worker must be live: a worker that also exited holds no gate, so claiming it would
    inflate the count with sessions nothing routes to. The spawner must be a manager that
    is not live -- `is_manager` is imported from `session-ownership.py` rather than
    reimplemented, so the two cannot disagree about what a manager is.
    """
    out = {}
    for session_id, record in ledger.items():
        if session_id not in live:
            continue
        # ⚠️ **Two spellings, one field.** The file record called the spawn edge
        # `parent_session`; the endpoint's row calls it `spawner_session_id`. Both are read,
        # matching `gate-owner-filter.py`'s `evaluate` and `server/registry-rehydrate.mjs`'s
        # `toAgentRecord`. ⚠️ A wrong name here is not an error — it is `None`, which this
        # function reads as "this worker has no spawner" and skips, so the whole adoption
        # round would silently find nothing.
        parent = record.get("spawner_session_id") or record.get("parent_session")
        if not parent or parent in live:
            continue
        if not so.is_manager(parent, ledger):
            continue
        out.setdefault(parent, []).append(session_id)
    return {parent: sorted(workers) for parent, workers in out.items()}


def parked_workers(workers, registry):
    """The adopted workers parked on a prompt whose responder is gone — E13's population.

    ⚠️ **Adoption gives a worker an owner for its NEXT gate; it does not answer the one it
    is sitting on.** A parked prompt is held by the spawning session's own server process,
    so when that process exits the request has no responder at all: the worker waits out
    the 15-minute auto-deny and then continues on a denial nobody was ever asked about.
    The recovery is therefore a RESUME, not a claim — the fresh process re-raises the
    request against the live spawner the adoption just named.

    ⚠️ **`waiting` is the registry's own word for parked**, the same field
    the manager-wake job reads for `registry:waiting`. A worker that is `busy` is
    mid-turn and a worker that is `idle` is between turns; neither is waiting on an answer
    that will never come, so neither belongs here.

    ⚠️ **HEADLESS ONLY, and this is the difference between a recovery and a duplicate
    process.** A tab worker parked on its own tab is waiting on a person looking at that
    tab — its transport is the pane, which outlived the spawner, so nothing about its
    prompt is orphaned. Resuming it would put a SECOND process on a live conversation.
    E13 is specifically the headless worker, whose prompt is served by the spawner's own
    server process and dies with it; `entrypoint: sdk-cli` is the registry's marker for
    that kind, the same one `reap-idle-headless.py` gates its own population on.
    """
    out = []
    for worker in workers:
        record = registry.get(worker) or {}
        if not isinstance(record, dict):
            continue
        if record.get("status") != "waiting":
            continue
        if record.get("entrypoint") != "sdk-cli":
            continue
        out.append(worker)
    return out


def already_owned(worker, claims, live):
    """True when a LIVE manager already holds this worker -- the adoption has happened.

    ⚠️ **Without this, every later tick re-reports the same adoption forever.** The
    stranded set is derived from the spawn edge, which does not change when a worker is
    adopted: the manager stays exited, so the worker keeps reading as stranded and the
    tick keeps printing its exit line and a zero adoption count. Measured cost of that
    shape elsewhere in this plugin is the same one the filter was built for -- a line
    that repeats every round stops being read, and the round it matters reads like the
    rounds it did not. A claim held by a manager that is GONE is not ownership (the
    filter fails open on a dead holder for the same reason), so the holder must be live.
    """
    holder = claims.get(worker)
    return bool(holder) and holder in live


def vault_of(session_id, subjects_dir=SUBJECTS):
    """The vault name or path `session_id` recorded, or "" when it recorded none."""
    if not session_id:
        return ""
    try:
        with open(os.path.join(subjects_dir, session_id + ".json"), encoding="utf-8") as handle:
            record = json.load(handle)
    except (OSError, ValueError):
        return ""
    if not isinstance(record, dict):
        return ""
    vault = record.get("vault")
    return vault if isinstance(vault, str) else ""


def standdown_marker(subject, vault=""):
    """The stand-down evidence for this subject, or None.

    The page's `running: false` is the only stand-down signal: the stop path no
    longer writes `.stopped` markers, so the Go `--json` view's `stopped` reads the
    subject page (with `--vault` resolved from the session's registration).

    ⚠️ **Every tier is checked, because the exited session is a MANAGER and a manager can
    have been stood down as a goal, a topic or a fleet subject.** A same-named subject
    on ANOTHER tier therefore also skips this one, and that is the deliberate direction:
    over-skipping costs an adoption, which the next round repeats; under-skipping costs
    the operator's decision.
    """
    if not subject:
        return None
    root = owner.vault_root(vault) if vault else ""
    if not root:
        # Fail CLOSED: without the vault root the page read would default to
        # `.` and find no page, reading a stood-down subject as not stopped.
        return "vault unresolved"
    for branch in LIVENESS_BRANCHES:
        # `--json`'s `stopped` is the decision (the same predicate `open-queue.py`
        # reads). One call into ONE implementation, never a second derivation.
        args = ["--subject", subject, "--branch", branch]
        if root:
            args += ["--vault", root]
        view = _liveness_json(*args)
        if view and view.get("stopped"):
            return "running: false"
    return None


def resolve_adopter(exited, live, self_id, subjects_dir=SUBJECTS):
    """(adopter sid, how) for one exited manager -- successor when unique, else fallback."""
    subject = subject_of(exited, subjects_dir)
    if subject:
        matches = [
            session_id
            for session_id in sorted(live)
            if session_id != exited and subject_of(session_id, subjects_dir) == subject
        ]
        if len(matches) == 1:
            return matches[0], "successor"
    return self_id, "fallback"


def claim(session_id, manager, note, claims_file=None):
    """(exit code, output) from the single claim writer. Never writes the store itself."""
    env = dict(os.environ)
    if claims_file:
        env["SUPERVISOR_OWNERSHIP_CLAIMS"] = claims_file
    proc = subprocess.run(
        [
            sys.executable,
            OWNERSHIP_SCRIPT,
            "claim",
            "--session",
            session_id,
            "--manager",
            manager,
            "--note",
            note,
        ],
        capture_output=True,
        text=True,
        env=env,
    )
    return proc.returncode, (proc.stdout or proc.stderr or "").strip()


def sid8(session_id):
    return (session_id or "")[:8]


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Adopt the live workers an exited manager left behind."
    )
    parser.add_argument(
        "--self",
        dest="self_id",
        default=None,
        help="this tick's session id; the fallback adopter (defaults to CLAUDE_CODE_SESSION_ID)",
    )
    parser.add_argument("--dry-run", action="store_true", help="report, claim nothing")
    parser.add_argument("--json", action="store_true", help="emit JSON instead of lines")
    parser.add_argument("--endpoint", default=None, help="override the attention store base URL")
    parser.add_argument("--ledger-dir", default=None, help="ACCEPTED AND IGNORED — the ledger comes from the endpoint")
    parser.add_argument("--registry-dir", default=None)
    parser.add_argument("--heartbeat-dir", default=None)
    parser.add_argument("--subjects-dir", default=SUBJECTS)
    parser.add_argument("--claims-file", default=None)
    args = parser.parse_args(argv)

    # ⚠️ Kept and IGNORED rather than removed, the same call `worker-sessions.py` made: the
    # callers and tests pass it, so removing it breaks them, while accepting it in silence
    # would let a caller believe it had redirected a read that still went to the endpoint.
    if args.ledger_dir:
        sys.stderr.write(
            "warning: --ledger-dir is accepted and IGNORED — the ledger is read from the "
            "session-ledger endpoint; use --endpoint to point at the store\n"
        )

    self_id = (
        args.self_id
        or os.environ.get("CLAUDE_CODE_SESSION_ID")
        or os.environ.get("CLAUDE_SESSION_ID")
    )
    if not self_id:
        sys.stderr.write(
            "adopt-orphans: no tick session id. Pass --self <session-id>; the fallback "
            "adopter is the session running the tick.\n"
        )
        return 1

    # ⚠️ **`load_ledger_checked`, never `load_ledger`.** `gate-owner-filter.py`'s `load_ledger`
    # wrapper returns `{}` for an unreadable store AND for a genuinely empty one, and its own
    # docstring requires the caller to treat `{}` as UNKNOWN rather than as "no spawns". This
    # file must not collapse the two: an unreadable ledger means the spawn edges were never
    # read, so a round that adopted on it would move ownership on no evidence. The checked
    # variant keeps `None` distinct, so an unreadable store exits 1 like an unreadable registry
    # instead of reporting a clean round it never measured — while a store that IS readable and
    # empty still exits 0, because that one is a real answer.
    # ⚠️ This reaches the store TRANSITIVELY, through `session-ownership.py`, and deliberately
    # has no endpoint client of its own — the same one-reader rule `liveness-oracle.py` keeps.
    ledger = so.load_ledger_checked(args.endpoint)
    if ledger is None:
        sys.stderr.write(
            "adopt-orphans: spawn ledger endpoint unreadable -- adopting nothing.\n"
        )
        return 1

    registry = {}
    live = live_session_ids(args.registry_dir, args.heartbeat_dir, registry)
    if live is None:
        sys.stderr.write(
            "adopt-orphans: registry or heartbeat store unreadable -- liveness is unknown, "
            "adopting nothing rather than moving ownership on no evidence.\n"
        )
        return 1

    claims = so.load_claims(args.claims_file) if args.claims_file else so.load_claims()

    # Drop the workers a live manager already holds, and then the managers left with
    # nothing to do. A row that survives is one this round actually acts on.
    stranded = {
        exited: [w for w in workers if not already_owned(w, claims, live)]
        for exited, workers in stranded_workers(ledger, live).items()
    }
    stranded = {exited: workers for exited, workers in stranded.items() if workers}

    rows = []
    for exited in sorted(stranded):
        workers = stranded[exited]
        adopter, how = resolve_adopter(exited, live, self_id, args.subjects_dir)
        # ⚠️ **Before the claim, not after it.** `/supervisor:stop` says the subject's work
        # is not to be picked up; adopting its stranded workers hands that work to a new
        # owner and re-opens it by another door. The skip is REPORTED (`skipped` on the row
        # and a `skipped:` line in text mode) rather than silent: an adoption leg that
        # quietly drops a manager's workers is indistinguishable from one that found none.
        subject = subject_of(exited, args.subjects_dir)
        standdown = standdown_marker(subject, vault_of(exited, args.subjects_dir))
        if standdown:
            rows.append(
                {
                    "exited": exited,
                    "adopter": adopter,
                    "how": how,
                    "workers": workers,
                    "adopted": [],
                    "held": [],
                    "parked": [],
                    "skipped": {
                        "subject": subject,
                        "reason": "stood down",
                        "marker": standdown,
                    },
                }
            )
            continue
        adopted, held = [], []
        for worker in workers:
            if args.dry_run:
                adopted.append(worker)
                continue
            code, _ = claim(
                worker,
                adopter,
                "adopted from exited manager %s" % sid8(exited),
                args.claims_file,
            )
            if code == HELD:
                held.append(worker)
            elif code == 0:
                adopted.append(worker)
            else:
                sys.stderr.write(
                    "adopt-orphans: claim failed for %s (exit %d)\n" % (sid8(worker), code)
                )
        rows.append(
            {
                "exited": exited,
                "adopter": adopter,
                "how": how,
                "workers": workers,
                "adopted": adopted,
                "held": held,
                "parked": parked_workers(workers, registry),
            }
        )

    if args.json:
        json.dump(rows, sys.stdout, indent=2)
        print()
        return 0

    for row in rows:
        if row.get("skipped"):
            # ⚠️ The marker is named, not just the fact. "skipped" alone reads as a
            # judgement; `(goal--<slug>.stopped)` says it is the operator's stand-down and
            # which file to delete to undo it.
            print(
                'skipped: manager %s — subject "%s" stood down (%s)'
                % (sid8(row["exited"]), row["skipped"]["subject"], row["skipped"]["marker"])
            )
            continue
        print("manager %s exited" % sid8(row["exited"]))
        print(
            "%d workers adopted from exited manager %s"
            % (len(row["adopted"]), sid8(row["exited"]))
        )
        # ⚠️ The adopter and WHICH BRANCH resolved it are on their own line, never folded
        # into the count line above: that line's format is pinned by the criterion, and a
        # reader matching it should not have to account for a suffix. Without this the
        # round cannot tell whether a same-subject successor took the workers or this
        # session did -- which is the adoption rule's headline decision, and the one thing
        # an operator cannot recover from the claim store without a second command.
        print("  adopted by %s (%s)" % (sid8(row["adopter"]), row["how"]))
        if row["held"]:
            # A held claim is the single-owner guarantee, not a failure -- but it is also
            # not this round's adoption, so it is reported apart from the count above.
            print(
                "%d workers already held by a live manager (exited manager %s)"
                % (len(row["held"]), sid8(row["exited"]))
            )
        # ⚠️ A parked worker is the adoption's LOOSE END, and it is printed as its own
        # line so the round cannot read "adopted: 1" as "recovered". The claim routes the
        # worker's next gate; the prompt it is sitting on died with the spawner, so the
        # recovery is a resume (E13).
        for worker in row["parked"]:
            print(
                "  parked: %s -- its prompt died with the spawner; resume it"
                % sid8(worker)
            )

    # Loud on the count, so an empty run reads as "nothing stranded" rather than as a
    # script that never matched -- the same reason `gate-owner-filter.py` prints its
    # verdict census.
    sys.stderr.write(
        "adopt-orphans: exited managers with live workers: %d  adopted: %d  held: %d  "
        "skipped: %d\n"
        % (
            len(rows),
            sum(len(r["adopted"]) for r in rows),
            sum(len(r["held"]) for r in rows),
            sum(len(r["workers"]) for r in rows if r.get("skipped")),
        )
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
