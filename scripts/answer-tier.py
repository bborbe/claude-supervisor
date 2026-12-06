#!/usr/bin/env python3
"""Resolve the manager tier a headless worker's park must be answered by.

    goal        — the worker's goal manager
    topic       — the topic that declares the worker's goal
    fleet       — the Fleet Manager, when neither tier above is live
    cannot-tell — the tier could not be resolved

One JSON object on stdout:

    {"allowed": bool, "expected": "<session id or ''>", "tier": "<tier>",
     "answerer": "<session id>", "reason": "<why>"}

Exit 0 when the answerer IS the expected tier, 1 when it is not (or the tier
cannot be resolved), 2 on a malformed call.

⚠️ **It reuses the ladder; it does not build a second one.** The chain is
`owner.py`'s `keeper_detail` (goal manager → declaring topic → fleet, stopping at
the first live rung) over `fleet-board.py`'s vault index — the same resolver the
ownership verdict and the board already read. A private copy here would be the
two-counters defect this repo refuses everywhere else: the day `owner.py` changes,
the two disagree with no error on either.

⚠️ **`cannot-tell` is never folded into `fleet`.** A tier that could not be read
is not an absent one; reporting it as `fleet` would hand the park to the fleet
manager over a goal manager that may be live, which is the second-keeper defect
`owner.py` exists to withhold.

⚠️ **This resolves; the caller decides whether to refuse.** `answer_permission`
calls this to learn the expected tier. Refusing the spawner without a delivery
path would strand the worker on the 15-minute deny, so the caller surfaces a
mismatch rather than blocking on one until the routing exists.
"""

import argparse
import json
import os
import sys

_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    import importlib.util
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


fb = _load("fleet_board", "fleet-board.py")
owner = _load("owner", "owner.py")
fs = _load("fleet_sessions", "fleet-sessions.py")

CANNOT_TELL = "cannot-tell"


def vault_root_for(path, roots):
    """The deepest vault root `path` sits under, or `''`.

    A task file's path names the vault it lives in; the ownership resolver needs
    the vault ROOT, and goal titles are not namespaced across vaults, so reading
    the wrong root would resolve a same-titled goal in another vault.
    """
    best = ""
    for root in roots or ():
        if path == root or path.startswith(root + os.sep):
            if len(root) > len(best):
                best = root
    return best


def fleet_manager_session(registry):
    """The session id whose registry name is the Fleet Manager root, or `''`."""
    for sid, rec in registry.items():
        if (rec.get("name") or "").strip() == fb.ROOT_NAME:
            return sid
    return ""


def _managed_by_owner(vault, index, managed_by):
    """`(kind, Ownership|None)` for a task's `managed_by` subject, or `(None, None)`.

    ⚠️ **`managed_by` may name a goal OR a topic** — `docs/fleet-surface.md` § Which
    manager owns a subject tier 1. It is tier 1, so it is resolved BEFORE the goal
    chain, and its kind decides which page is read: a topic-valued `managed_by`
    passed into `keeper_detail`'s goals slot reads the wrong page and falls through
    to `cannot-tell`/`fleet`, refusing the true topic manager's answer. That was a
    real CHANGES_REQUESTED on this script (2026-12-01).
    """
    found = index.subject(managed_by) if managed_by else None
    if not found:
        return None, None
    kind, title = found
    return kind, owner.of_subject(vault, title, kind)


def resolve(worker, registry, titles=None, meta=None, roots=None, index_for=None):
    """`(tier, expected_session_id, reason)` for one worker.

    `registry` is the session registry; the task index, vault roots and vault
    index are injectable so a test can drive this without a live fleet. When they
    are omitted the live readers are used.
    """
    if titles is None or meta is None:
        titles, meta = fs.build_task_index()
    if roots is None:
        roots = fb._vault_roots()
    if worker not in meta:
        # No task file: no goal and no topic name it, so the fleet owns it.
        sid = fleet_manager_session(registry)
        if not sid:
            return CANNOT_TELL, "", "the worker has no task file and no Fleet Manager is registered"
        return "fleet", sid, "the worker has no task file, so no goal or topic owns it"
    task = meta[worker]
    vault = vault_root_for(task["path"], roots)
    if not vault:
        return CANNOT_TELL, "", "the worker's task file is outside every vault"
    index = index_for(vault) if index_for else fb.vault_index([vault])
    title = task["title"]
    goals = index.goals_of(title)
    managed_by = index.managed_by_of(title)
    task_topics = index.topics_of_task(title)
    # Tier 1 — the task's own `managed_by`, which may name a goal OR a topic. It is
    # resolved first and by its own kind; a topic-valued `managed_by` must reach its
    # topic manager, not be read as a goal name and fall through.
    if managed_by:
        kind, managed_own = _managed_by_owner(vault, index, managed_by)
        if managed_own is not None and managed_own.is_owner:
            return kind, managed_own.session_id, f"the {kind} manager owns {title!r} via managed_by"
        if managed_own is not None and managed_own.is_cannot_tell:
            return CANNOT_TELL, "", f"the managed_by {kind} rung is undecidable: {managed_own.reason}"
    # Tiers 2-4 — the goal chain, then the task's own topic, then the fleet.
    tier, own, _fell = owner.keeper_detail(vault, goals, task_topics)
    if own is not None and own.is_owner:
        return tier, own.session_id, f"the {tier} manager owns {title!r}"
    if own is not None and own.is_cannot_tell:
        return CANNOT_TELL, "", f"the {tier} rung is undecidable: {own.reason}"
    sid = fleet_manager_session(registry)
    if not sid:
        return CANNOT_TELL, "", "no goal or topic manager keeps the worker and no Fleet Manager is registered"
    return "fleet", sid, f"no goal or topic manager keeps {title!r}"


def verdict(worker, answerer, registry, **resolve_inputs):
    """The JSON object the caller prints, and the exit code that goes with it."""
    tier, expected, reason = resolve(worker, registry, **resolve_inputs)
    allowed = bool(expected) and answerer == expected
    return {
        "allowed": allowed,
        "expected": expected,
        "tier": tier,
        "answerer": answerer,
        "reason": reason,
    }, (0 if allowed else 1)


def main(argv=None):
    ap = argparse.ArgumentParser(
        description="Resolve the manager tier a worker's park must be answered by.")
    ap.add_argument("--worker", required=True, help="the parked worker's session id")
    ap.add_argument("--answerer", required=True, help="the session id about to answer")
    a = ap.parse_args(argv)
    if not a.worker.strip() or not a.answerer.strip():
        print("answer-tier.py: --worker and --answerer must be non-empty", file=sys.stderr)
        return 2
    registry = fb.registry_records()
    if registry is None:
        # An unreadable registry cannot prove the fleet is empty; it is cannot-tell.
        print(json.dumps({
            "allowed": False, "expected": "", "tier": CANNOT_TELL,
            "answerer": a.answerer, "reason": "the session registry could not be read",
        }))
        return 1
    out, code = verdict(a.worker, a.answerer, registry)
    print(json.dumps(out))
    return code


if __name__ == "__main__":
    sys.exit(main())
