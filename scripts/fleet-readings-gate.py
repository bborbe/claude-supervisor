#!/usr/bin/env python3
"""The fleet readings gate — measure whether the classification moved. It never skips.

⚠️ **This gate does not suppress anything, and its docstring used to say it did.**
`commands/steps/readings.md` runs every reading on every round regardless of this
verdict; the line exists to measure how often the classification is quiet. The skip it
was originally written for was withdrawn because the digest cannot cover every input
the readings block renders (registry status, `approved_at`, goal pages, the weekly
plan, the acting `service-guard --apply`, the keeper census).

⚠️ **The baseline is written by the step, AFTER the readings** (`--save`). Writing it
before would let a round whose readings then failed still be recorded as seen; writing
it never would make `stored is None` always win, so `NOCHANGE` would be unreachable and
the comparison dead overhead.

`commands/steps/readings.md` runs its readings on **every** fleet round. They render
state the round already holds in files and stores: the plugin census, the saturation
ratio, the approved-not-started split, the unarmed goals, the next-focus list, the
service guard and the keeper census. A round whose classification inputs are unchanged
re-derives all of it, so this gate answers `NOCHANGE` and the delegate skips the block.

Contract (`docs/sweep-gate.md` § Modes): stdout carries `CHANGE <reason>` or
`NOCHANGE`; every failure path writes to stderr only and exits `2`; a successful
resolve prints `park: <basis>` on stderr, so a correct run that prints nothing on
stdout is still citable. Exit codes: `0` no change, `10` change, `2` failure.

⚠️ **Fail-open, never fail-closed.** A missing, unreadable or malformed state file, a
missing tasks dir and an unparseable digest all report `CHANGE`. The gate authorises
the readings; it never suppresses them on a read it could not complete.

⚠️ **The input set is what the readings render, not the task file's text.** The fields
are `name`, `status`, `phase`, liveness of the row's owned ids (DEATH only — a
live/parked flip is churn and must not authorise a dispatch), `blocked_by`,
`defer_date` and membership. `progress_hash` and `mtime` are deliberately excluded: a
worker appending a `# Progress` line changes no reading, and hashing it is the defect
that made the goal tier's gate fire on every write.

⚠️ **The attention inputs are hashed too.** The keeper census and the approved-not-started
split read the attention store, so a new card or a closed one changes what they render.
Each owned session contributes the content hash of its `events.jsonl` and its open-card
state; without that, a gate keyed on task files alone would replay a stale attention read.

⚠️ **The frozen-file threshold rides BESIDE the digest, never inside it.** A row that
crosses the "no write for N intervals" threshold changes no input, but the readings
would render it differently. Hashing a clock would make every round a change, so the
caller keeps that clause: `--frozen-crossing` forces `CHANGE` regardless of the digest.

Run: python3 scripts/fleet-readings-gate.py --tasks-dir <vault>/25\\ Tasks [--save]
"""

from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
import os
import sys
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))
_PREDISPATCH = os.path.join(_HERE, "predispatch-api.py")

DEFAULT_STATE_DIR = os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "fleet-readings",
))
#: Where the digests lived before the move off `~/.claude/state`. Read as a fallback so
#: a manager's first round after the move still compares against its own previous digest;
#: the next `--save` writes to the new directory.
LEGACY_STATE_DIR = os.path.expanduser("~/.claude/state/fleet-readings")
DEFAULT_ATTENTION = os.environ.get("ATTENTION_STATE_DIR") or os.path.expanduser(
    "~/.claude/state/attention"
)

EXIT_NOCHANGE = 0
EXIT_CHANGE = 10
EXIT_FAILED = 2

TERMINAL_STATUSES = ("completed", "aborted")


def _load_predispatch():
    """Load the Go `manager-predispatch --api` client by path — its filename is hyphenated."""
    spec = importlib.util.spec_from_file_location("predispatch_api", _PREDISPATCH)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {_PREDISPATCH}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _defer_term(raw: str, today: str) -> str:
    """The parsed defer state: `none`, `expired`, or the date itself.

    A raw value that does not parse is hashed as `raw:<value>` rather than dropped:
    an unreadable defer is a different input from an absent one, and the difference
    must move the digest.
    """
    value = (raw or "").strip().strip("'\"")
    if not value:
        return "none"
    date_part = value[:10]
    if len(date_part) == 10 and date_part[4] == "-" and date_part[7] == "-":
        return "expired" if date_part < today else date_part
    return f"raw:{value}"


def _attention_terms(session_ids: list[str], attention_dir: str) -> dict[str, str]:
    """Per session: the events-file content hash plus its open-card state."""
    out: dict[str, str] = {}
    for sid in sorted(set(s for s in session_ids if s)):
        events = os.path.join(attention_dir, f"{sid}.events.jsonl")
        try:
            with open(events, "rb") as fh:
                events_hash = hashlib.sha256(fh.read()).hexdigest()
        except OSError:
            events_hash = "absent"
        open_card = os.path.join(attention_dir, f"{sid}.open.json")
        out[sid] = f"{events_hash}:{'open' if os.path.exists(open_card) else 'none'}"
    return out


def collect(
    tasks_dir: str,
    attention_dir: str,
    today: str,
    registry: dict | None = None,
    feed: dict | None = None,
) -> tuple[list[dict], dict[str, str]]:
    """Build the tracked rows and the attention terms from disk.

    `registry` and `feed` are injectable so a test can pin liveness without writing to
    the real `~/.claude/sessions`; production callers pass neither.
    """
    mp = _load_predispatch()
    if registry is None:
        registry = mp.read_registry()
    if feed is None:
        feed = mp.read_feed()

    rows: list[dict] = []
    for entry in sorted(os.listdir(tasks_dir)):
        if not entry.endswith(".md"):
            continue
        path = os.path.join(tasks_dir, entry)
        try:
            with open(path, encoding="utf-8", errors="replace") as fh:
                text = fh.read()
        except OSError:
            continue
        fm = mp.split_frontmatter(text)
        if fm is None:
            continue
        status = mp.fm_scalar(fm, "status")
        sessions = mp.session_id_set(fm)
        rows.append(
            {
                "name": entry[:-3],
                "status": status,
                "phase": mp.fm_scalar(fm, "phase"),
                "session": mp.fm_scalar(fm, "claude_session_id").strip("'\""),
                "sessions": sessions,
                "defer": _defer_term(mp.fm_scalar(fm, "defer_date"), today),
                "blocked_by": ",".join(mp.fm_list_body(fm, "blocked_by") or []),
                "terminal": status in TERMINAL_STATUSES,
            }
        )

    # Liveness is enriched for every row: `liveness_change_term` reads `liveness`, and
    # an unenriched row would hash a constant that cannot notice a death.
    mp.enrich_liveness(rows, registry, feed)

    session_ids: list[str] = []
    for row in rows:
        if not row["terminal"]:
            session_ids.extend(row["sessions"])
    return rows, _attention_terms(session_ids, attention_dir)


def digest_of(rows: list[dict], attention: dict[str, str]) -> str:
    """A pure function over the classification inputs — no clock, no filesystem."""
    h = hashlib.sha256()
    for row in sorted(rows, key=lambda r: r["name"]):
        h.update(
            (
                f"{row['name']}|{row['status']}|{row['phase']}"
                f"|{_liveness_term(row)}|{row['blocked_by']}|{row['defer']}\n"
            ).encode()
        )
    h.update(b"--members--\n")
    for row in sorted(rows, key=lambda r: r["name"]):
        h.update(f"{row['name']}\n".encode())
    h.update(b"--attention--\n")
    for sid in sorted(attention):
        h.update(f"{sid}|{attention[sid]}\n".encode())
    return h.hexdigest()


def _liveness_term(row: dict) -> int:
    """DEATH only, never churn — the shared collapse, restated for a loaded module.

    `enrich_liveness` sets `liveness` to `live` / `parked` / `none`; the first two are
    both alive and must hash identically, or a worker merely starting a turn would
    authorise a dispatch on every tick.
    """
    return int(row.get("liveness", "none") == "none")


def _default_state_path(session: str) -> str:
    """One store per fleet manager, never one shared file.

    ⚠️ **A single shared `fleet.json` is a correctness bug, not a convenience.** Two
    fleet managers running concurrently would read each other's digest: the second
    manager's round compares its own classification against the first's, reads
    `NOCHANGE`, and skips readings on a round whose inputs it never saw. Keying the
    store by the manager session makes that impossible — a manager only ever compares
    against its own previous round.

    `session` is the **manager's** id, not the delegate's: the fleet round runs in a
    per-round subagent whose own session id changes every tick and would produce a
    fresh store (and therefore a permanent `CHANGE`) each round.
    """
    slug = session.strip() or "unkeyed"
    return os.path.join(DEFAULT_STATE_DIR, f"fleet-{slug}.json")


def _legacy_state_path(session: str) -> str:
    """The pre-move digest path for `session`, under `~/.claude/state`."""
    slug = session.strip() or "unkeyed"
    return os.path.join(LEGACY_STATE_DIR, f"fleet-{slug}.json")


def _stored_digest(path: str) -> str | None:
    """The stored digest, or `None` for anything unreadable — including valid JSON
    that is not an object.

    ⚠️ **`json.load` succeeding is not the same as a usable record.** A file holding
    `[]`, `"text"` or `42` parses cleanly and then raises `AttributeError` on `.get`,
    which escapes the caller as a traceback instead of the documented fail-open
    `CHANGE`. The `isinstance` guard is what makes "unreadable state" mean what the
    contract says it means.
    """
    try:
        with open(path, encoding="utf-8") as fh:
            data = json.load(fh)
    except (OSError, json.JSONDecodeError):
        return None
    if not isinstance(data, dict):
        return None
    digest = data.get("digest")
    return digest if isinstance(digest, str) and digest else None


def _save(path: str, digest: str, basis: str) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = f"{path}.tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(
            {
                "digest": digest,
                "basis": basis,
                "saved_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
            },
            fh,
            indent=2,
            sort_keys=True,
        )
        fh.write("\n")
    os.replace(tmp, path)


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--tasks-dir", required=True, help="the vault's tasks directory")
    ap.add_argument(
        "--session",
        default=os.environ.get("CLAUDE_CODE_SESSION_ID", ""),
        help="the fleet manager's session id; keys the digest store",
    )
    ap.add_argument(
        "--state",
        default="",
        help="the digest store (default: one per --session under $XDG_STATE_HOME/claude-supervisor/fleet-readings)",
    )
    ap.add_argument("--attention-dir", default=DEFAULT_ATTENTION)
    ap.add_argument("--save", action="store_true", help="record the digest after the verdict")
    ap.add_argument(
        "--frozen-crossing",
        action="store_true",
        help="a row crossed the frozen-file threshold — force CHANGE",
    )
    ap.add_argument("--now", help="ISO date to compare defer dates against")
    args = ap.parse_args(argv)

    if not os.path.isdir(args.tasks_dir):
        print(f"fleet-readings-gate: not a directory: {args.tasks_dir}", file=sys.stderr)
        return EXIT_FAILED

    state = args.state or _default_state_path(args.session)
    read_state = state
    if not args.state and not os.path.exists(state):
        legacy = _legacy_state_path(args.session)
        if os.path.exists(legacy):
            read_state = legacy

    today = (args.now or datetime.now(timezone.utc).date().isoformat())[:10]
    try:
        rows, attention = collect(args.tasks_dir, args.attention_dir, today)
    except Exception as exc:  # noqa: BLE001 - every failure is a refusal, never a skip
        print(f"fleet-readings-gate: refused: {type(exc).__name__}: {exc}", file=sys.stderr)
        return EXIT_FAILED

    digest = digest_of(rows, attention)
    basis = f"{len(rows)} rows · {len(attention)} attention terms"
    stored = _stored_digest(read_state)

    if stored is None:
        verdict, reason = "CHANGE", "no readable stored digest (first run or unreadable state)"
    elif args.frozen_crossing:
        verdict, reason = "CHANGE", "frozen-file threshold crossed"
    elif stored == digest:
        verdict, reason = "NOCHANGE", ""
    else:
        verdict, reason = "CHANGE", "classification inputs moved"

    if verdict == "CHANGE":
        print(f"CHANGE {reason}")
    else:
        print("NOCHANGE")
    print(f"park: {basis}", file=sys.stderr)

    if args.save:
        _save(state, digest, basis)
    return EXIT_CHANGE if verdict == "CHANGE" else EXIT_NOCHANGE


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
