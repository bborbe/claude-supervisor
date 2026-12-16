#!/usr/bin/env python3
"""Approved-but-unstarted tasks — the count, the oldest age, and the rows over one tick.

Why this exists
---------------
Measured 2026-10-01 21:00-21:40: approved rows sat unopened (`Build claude-interactive`
since 14:06, `Stop the Interactive Agent Pod Dying` since 21:25, Manager Layer's four
answered approvals) and no fleet round showed it. The operator noticed only by asking
"we have still not more task open".

The sweep classifies **live sessions**, so it is structurally blind to a row nobody ever
opened — there is no session to sweep from. This is the reverse index for that gap, in
the shape `orphan-candidates.py` already uses for dead-session work: it walks the other
direction, from the task files.

What counts as "approved, not started"
--------------------------------------
A row is **approved** when `flag_provenance.is_approved()` says so: its frontmatter
carries `approved_at` (written by `vault-cli task approve`), **or** `flag: true` with
`flag_set_by` `operator`/`legacy` — operator ruling 2026-11-15, *"we should not set the
approved fields. We should handle flag tasks as they are approved."* Both are the vault's
own record of the operator's decision, never a proxy inferred from `status`/`phase`. A
flag-approved row's instant is `flag_set_at`; one without it (a `legacy` row) falls back
to `created_date`, then to the file's mtime.

⚠️ **A row with a future `defer_date` is still counted here**, exactly as an
`approved_at` row always was: this script answers "approved and not started", and the
flagged tick's own `deferred` guard is what keeps it shut — filtering here would erase that
skip reason from the leg's tally.

⚠️ **This is deliberately NOT the runbook's "approved and unowned" clause.**
`agents/goal-sweep-reader.md` forbids hard-coding *that* predicate, because the two
vaults' runbooks disagree about it (the primary vault reads `status: next`, the other is
phase-based) — it decides which rows a manager may **spawn** on. This script answers a
different question, and answers it from the approval's own record, so that disagreement
does not reach it. Do not "fix" this to read the runbook clause; doing so would make the
reporting line vault-dependent for no gain.

A row is **not started** when no LIVE session owns it: its `claude_session_id` is absent,
or names a session the liveness authority does not report live. A recorded id is not an
owner — measured 2026-09-30, 127 of the primary vault's 557 `phase: todo` rows carried a
`claude_session_id` whose session had already ended.

The two halves are reported separately, because they need different levers: a row with
no id is **never started** (the lever is open), and a row whose id is not live is
**orphaned** — its worker died (the lever is reopen). Each row carries its `class`, and
the second output line prints both counts.

Liveness is delegated, never re-derived
---------------------------------------
`liveness-oracle.py` is the plugin's single liveness instrument (registry + heartbeat,
one answer). This script calls it once with `--list --json` and does a set membership
test. It never globs `~/.claude/sessions` itself: two readers over one directory is the
defect `liveness-oracle.py`'s own header records, and it does not become acceptable by
being written twice in one repo instead of twice in one week.

⚠️ **A failed read is `unknown`, never `0`.** Per `docs/pane-reads.md`, a failed transport
read must never be representable as an empty result. If the registry cannot be read this
script prints `unknown` and exits non-zero, because "0 approved rows" and "I could not
ask" must not render the same. The probe is `--registry-dir /nonexistent`.

Frontmatter only
----------------
Task bodies quote these keys in prose, so a whole-file scan reads a task as approved on
the strength of a sentence *about* approval. Same rule, same reason as
`orphan-candidates.py`.
"""
import argparse
import json
import os
import re
import subprocess
import sys
from datetime import datetime, timezone

# One tick. A row waiting longer than this is listed with its owning manager; the tick is
# a constant rather than a flag because both callers (fleet-loop, manager-loop) must agree
# on it, and a per-call override is how two rounds start disagreeing about the same row.
TICK_MINUTES = 30

# Non-terminal scheduling states. A row that is completed, aborted, on hold or parked in
# backlog is not "waiting to start" whatever its approval record says.
LIVE_STATUSES = {"next", "todo", "in_progress", ""}

# The two classes of a not-started row. `never_started`: no `claude_session_id` — nobody
# ever opened it, so the lever is OPEN. `orphaned`: the id names a session that is not
# live — its worker died, so the lever is REOPEN (resume). A live id is neither: it is
# started and never reaches the row list.
NEVER_STARTED = "never_started"
ORPHANED = "orphaned"
CLASS_LABEL = {NEVER_STARTED: "never started", ORPHANED: "orphaned"}

FRONTMATTER = re.compile(r"\A---\n(.*?)\n---\n", re.DOTALL)

HERE = os.path.dirname(os.path.abspath(__file__))
SESSION_LIVENESS = os.path.join(HERE, "liveness-oracle.py")

# The task-claim ledger, written only by `claude-wrapper task-claim`. An absent file is the
# empty ledger; one that exists and will not parse is UNKNOWN, never "no claims".
_DEFAULT_TASK_CLAIMS = os.path.join(
    os.environ.get("XDG_STATE_HOME") or os.path.expanduser("~/.local/state"),
    "claude-supervisor",
    "task-claims.json",
)
TASK_CLAIMS = os.environ.get("SUPERVISOR_TASK_CLAIMS") or _DEFAULT_TASK_CLAIMS
#: Where the ledger lived before the move off `~/.claude/state`. Read as a fallback so
#: pre-move claims stay visible; writes never target this path.
LEGACY_TASK_CLAIMS = os.path.expanduser("~/.claude/state/task-claims.json")



def _load(name, filename):
    """Import a sibling script by path, like `open-queue.py` — never via `sys.path`."""
    import importlib.util
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


#: The one approval predicate — `approved_at`, or an operator-set flag (ruling 2026-11-15).
#: Reached through `claude-wrapper flag-provenance`; the rule lives in Go.
leaf_port = _load("leaf_port", "leaf-port.py")


def frontmatter(text):
    """Return the frontmatter block, or '' when the file has none."""
    match = FRONTMATTER.match(text)
    return match.group(1) if match else ""


def field(block, key):
    """First value of a scalar frontmatter key, or None."""
    match = re.search(rf"^{re.escape(key)}:\s*(.+)$", block, re.MULTILINE)
    if not match:
        return None
    return match.group(1).strip().strip('"').strip("'")


def list_field(block, key):
    """The items of a YAML block list under `key`, or []."""
    out = []
    collecting = False
    for line in block.splitlines():
        if re.match(rf"^{re.escape(key)}:\s*$", line):
            collecting = True
            continue
        if collecting:
            item = re.match(r"^\s+-\s+(.*)$", line)
            if item:
                out.append(item.group(1).strip().strip('"').strip("'"))
            elif line.strip() and not line.startswith(" "):
                break
    return out


def parse_iso(value):
    """Parse an ISO-8601 frontmatter date, or None when it is absent/unparseable."""
    if not value:
        return None
    text = value.strip().strip('"').strip("'")
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        parsed = datetime.fromisoformat(text)
    except ValueError:
        return None
    return parsed if parsed.tzinfo else parsed.replace(tzinfo=timezone.utc)


def load_claims(tasks_dir):
    """The claim ledger for this vault, keyed by task name, or `None` when unreadable.

    `None` is the third state (`docs/pane-reads.md`): an absent file is the empty
    ledger, but a file that exists and will not parse is UNKNOWN — never "no claims",
    because a live claim read as absent is exactly the bypass SC3's cohort read exists
    to catch. Entries are filtered to this vault by basename, so a same-titled task in
    another vault's ledger can never answer for this one.
    """
    path = TASK_CLAIMS
    if (
        path == _DEFAULT_TASK_CLAIMS
        and not os.path.exists(path)
        and os.path.exists(LEGACY_TASK_CLAIMS)
    ):
        path = LEGACY_TASK_CLAIMS
    try:
        with open(path, encoding="utf-8") as handle:
            data = json.load(handle)
    except FileNotFoundError:
        return {}
    except (OSError, ValueError):
        return None
    claims = data.get("claims") if isinstance(data, dict) else None
    if not isinstance(claims, dict):
        return None
    vault = os.path.basename(os.path.dirname(os.path.abspath(tasks_dir)))
    out = {}
    for entry in claims.values():
        if not isinstance(entry, dict):
            continue
        if os.path.basename(str(entry.get("vault") or "")) != vault:
            continue
        task = " ".join(str(entry.get("task") or "").split())
        if task:
            out[task] = entry
    return out


_UNSET = object()


def identifiers_by_name(tasks_dir):
    """`{task_identifier: task name}` over every task file, started or not.

    The pinned cohort carries `task_identifier` only, so an absent-from-the-live-set
    member — one that started, and therefore left the approved-not-started set — has
    no `name` to join its claim by. The task file still exists on disk and still
    carries the identifier; this map is that join, so a started row is never
    misclassified as a bypass.
    """
    out = {}
    try:
        entries = os.listdir(tasks_dir)
    except OSError:
        return out
    for entry in entries:
        if not entry.endswith(".md"):
            continue
        try:
            with open(os.path.join(tasks_dir, entry), encoding="utf-8") as handle:
                block = frontmatter(handle.read())
        except OSError:
            continue
        ident = field(block, "task_identifier")
        if ident:
            out[str(ident)] = entry[:-3]
    return out


def cohort_read(rows, cohort_path, claims=_UNSET, tasks_dir=None):
    """SC3's cohort read — `(result, error)` over the pinned `task_identifier` set.

    Each cohort member lands in exactly one bucket, and the buckets are disjoint by
    construction so no row can be counted twice:

      * `remaining` — still approved-not-started, `assignee: bborbe`, no claim.
      * `claimed_not_started` — a claim record whose `worker_session_id` is empty.
      * `moved` — a claim record with a `worker_session_id` (started).
      * `unclaimed_moved` — not in the live set, off `bborbe` with no claim, or a
        claim column that could not be read. It is reported, never folded into
        `moved`: SC3 says a row moved off `bborbe` without a record does not count.
    """
    try:
        with open(cohort_path, encoding="utf-8") as handle:
            cohort = json.load(handle)
    except (OSError, ValueError) as exc:
        return None, "cannot read cohort file %s: %s" % (cohort_path, exc)
    members = cohort.get("rows") if isinstance(cohort, dict) else cohort
    if not isinstance(members, list):
        return None, "cohort file %s carries no rows list" % cohort_path
    members = [item for item in members if isinstance(item, dict)]
    malformed = sum(1 for item in members if not item.get("task_identifier"))
    ids = []
    seen = set()
    for item in members:
        ident = item.get("task_identifier")
        if not ident:
            continue
        ident = str(ident)
        if ident in seen:
            continue
        seen.add(ident)
        ids.append(ident)
    by_id = {str(item.get("task_identifier")): item for item in members if item.get("task_identifier")}
    names = identifiers_by_name(tasks_dir) if tasks_dir else {}
    live = {}
    for row in rows:
        ident = row.get("task_identifier")
        if ident:
            live[str(ident)] = row
    if claims is _UNSET:
        claims = {}
    result = {
        "cohort": len(ids),
        "malformed": malformed,
        "remaining": 0,
        "moved": 0,
        "claimed_not_started": 0,
        "unclaimed_moved": 0,
    }
    for ident in ids:
        row = live.get(ident)
        if row is None:
            # The row is no longer approved-not-started — it started, completed, or
            # was disposed of. Its claim still decides the bucket: a started row
            # carries a `worker_session_id`, and reporting it as a bypass would
            # count a row that did start as one that never did.
            name = " ".join(
                str(by_id.get(ident, {}).get("name") or names.get(ident) or "").split()
            )
            claim = (claims or {}).get(name) if claims is not None else "unknown"
        else:
            claim = row.get("claim")
        if claim == "unknown":
            result["unclaimed_moved"] += 1
            continue
        if claim:
            if (claim.get("worker_session_id") or "").strip():
                result["moved"] += 1
            else:
                result["claimed_not_started"] += 1
            continue
        if row is not None and (row.get("assignee") or "").strip() == "bborbe":
            result["remaining"] += 1
        else:
            result["unclaimed_moved"] += 1
    return result, None


def format_age(seconds):
    """`45m` / `7h35m` / `2d3h` — the coarse shape an operator scans."""
    minutes = max(0, int(seconds)) // 60
    if minutes < 60:
        return "%dm" % minutes
    hours, minutes = divmod(minutes, 60)
    if hours < 24:
        return "%dh%02dm" % (hours, minutes)
    days, hours = divmod(hours, 24)
    return "%dd%dh" % (days, hours)


def read_live(registry_dir=None, heartbeat_dir=None):
    """The live session records, or None when the liveness read failed.

    Delegates to `liveness-oracle.py --list --json`, whose exit code is the two-state
    answer: 0 means the list was produced, non-zero means it could not be — and a partial
    list presented as complete reads as "this session is not live" for every session in
    the half that failed. `None` preserves that; it is never collapsed to `[]`.

    ⚠️ **Exit 0 no longer means "every session was stamped", and this caller needs no
    change for that.** Since 2026-10-18 the list DEGRADES per row: a registry-live session
    with no live heartbeat row is carried with `degraded: true` rather than withholding the
    whole list, which is the shape this caller wants — it asks for every registry-live
    session, and those rows now arrive where exit 2 previously returned `None` for the
    entire fleet. A caller that needs the distinction reads the field; the branch below is
    unchanged because `returncode != 0` is false on the degraded path, not true.
    """
    cmd = [sys.executable, SESSION_LIVENESS, "--list", "--json"]
    if registry_dir:
        cmd += ["--dir", registry_dir]
    if heartbeat_dir:
        cmd += ["--heartbeat-dir", heartbeat_dir]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True)
    except OSError:
        return None
    if proc.returncode != 0:
        return None
    try:
        records = json.loads(proc.stdout)
    except ValueError:
        return None
    return records if isinstance(records, list) else None


_FLEET_BOARD = None


def fleet_board():
    """`fleet-board.py` loaded once. The ownership rule lives there, never here."""
    global _FLEET_BOARD
    if _FLEET_BOARD is None:
        _FLEET_BOARD = _load("fleet_board", "fleet-board.py")
    return _FLEET_BOARD


def subject_title(value):
    """A goal title from a frontmatter link or a plain title, without `[[ ]]`."""
    return (value or "").strip().strip("[]").strip()


def live_registry(live):
    """`{session id: {status, name, cwd}}` for the live records.

    The shape `fleet-board.build_grouping` reads. A record without a `sessionId`
    cannot key a session, and one not marked alive is not a manager whatever its
    name — a dead manager must never satisfy this column.
    """
    registry = {}
    for rec in live:
        sid = rec.get("sessionId")
        if not sid or not rec.get("alive", True):
            continue
        registry[sid] = {
            "status": rec.get("state") or rec.get("status") or "",
            "name": rec.get("name") or "",
            "cwd": rec.get("cwd") or "",
        }
    return registry


def manager_for(goals, managed_by, index, registry, colours, slugs, cache=None):
    """The live manager session for a row, or None.

    ⚠️ **One rule, not a second matcher.** This delegates to
    `fleet-board.py:manager_for_goal` — the same helper `manager-for.py` hands the
    approval gate — so this column and the gate's answer cannot disagree. Before
    2026-11-28 this function re-derived a tier-1 name match of its own, and a
    topic-managed goal read `manager: null` here while the gate accepted it.

    Precedence is the one `docs/fleet-surface.md` § *Which manager owns a subject*
    states: the row's own `managed_by` subject first, then each `goals:` entry. A
    subject that names no goal or topic page resolves no manager — a fact about the
    fleet, not a failure. That is why a bare session name no longer matches: the
    subject must resolve to a page, exactly as it must for the gate.

    `cache` memoises the answer per subject title for one round, and is not an
    optimisation detail. `manager_for_goal` rebuilds the whole grouping on every
    call, and a round asks the same handful of goal titles once per row — measured
    2026-11-28 on the primary vault, without it a round cost **7.3 s** against the
    previous **1.4 s**, because 209 rows produced ~300 groupings. The cache is
    per-round (passed by `collect`), never module-level: the fleet moves between
    rounds and a stale answer would be a dead manager filling a live column.
    """
    fb = fleet_board()
    for subject in ([managed_by] if managed_by else []) + list(goals):
        title = subject_title(subject)
        if not title:
            continue
        if cache is not None and title in cache:
            name = cache[title]
        else:
            name, _source = fb.manager_for_goal(title, index, registry, colours, slugs, {})
            if cache is not None:
                cache[title] = name
        if name:
            return name
    return None


def collect(tasks_dir, live, now, claims=_UNSET):
    """Every approved-not-started row, oldest first.

    `live` is never None here — the caller refuses before this runs, so an unreadable
    registry can never reach the point where it would be indistinguishable from an empty
    fleet.
    """
    live_ids = {(r.get("sessionId") or "").lower() for r in live if r.get("alive", True)}
    # Read once per round, never per row: the index walk is the expensive half, and
    # every row in one round must be judged against the same fleet snapshot.
    fb = fleet_board()
    index = fb.vault_index([os.path.dirname(os.path.abspath(tasks_dir))])
    registry = live_registry(live)
    colours = fb.colour_census()
    slugs = fb.loop_slugs()
    manager_cache = {}
    if claims is _UNSET:
        claims = load_claims(tasks_dir)

    rows = []
    for entry in sorted(os.listdir(tasks_dir)):
        if not entry.endswith(".md"):
            continue
        try:
            with open(os.path.join(tasks_dir, entry), encoding="utf-8") as handle:
                block = frontmatter(handle.read())
        except OSError:
            continue
        if not block:
            continue
        # ⚠️ Approved means `approved_at` OR an operator-set flag — `flag_provenance` owns
        # the rule (2026-11-15). A flag-approved row's instant is `flag_set_at`; one
        # without it falls back to `created_date`, then the file's mtime — never to
        # `now`, which would rank it newest forever. (mtime moves on every write, so
        # it is the last resort, not the first.)
        instant = leaf_port.approval_instant(block, "task")
        if instant is None:
            continue
        approved = parse_iso(instant)
        if approved is None:
            if field(block, "approved_at"):
                continue  # an unparseable approval record is not an approval
            approved = parse_iso(field(block, "created_date")) or datetime.fromtimestamp(
                os.path.getmtime(os.path.join(tasks_dir, entry)), timezone.utc)
        if (field(block, "status") or "") not in LIVE_STATUSES:
            continue
        sid = (field(block, "claude_session_id") or "").strip().lower()
        if sid and sid in live_ids:
            continue  # a live session owns it — started
        rows.append(
            {
                "name": entry[:-3],
                "approved_at": approved.isoformat(),
                "age_seconds": (now - approved).total_seconds(),
                "manager": manager_for(list_field(block, "goals"),
                                       field(block, "managed_by"),
                                       index, registry, colours, slugs,
                                       manager_cache),
                "class": ORPHANED if sid else NEVER_STARTED,
                "assignee": field(block, "assignee"),
                "role": field(block, "role"),
                "task_identifier": field(block, "task_identifier"),
                "goals": list_field(block, "goals"),
                "manager_at_approval": field(block, "manager_at_approval"),
                "claim": "unknown" if claims is None else claims.get(entry[:-3]),
            }
        )
    rows.sort(key=lambda r: r["age_seconds"], reverse=True)
    return rows


def split(rows):
    """`(never_started, orphaned)` — each counted on its own predicate, never by remainder.

    The two classes need opposite levers. A row with no `claude_session_id` was never
    opened, and the wrapper's flagged tick opens it. A row whose id names a session that is no longer
    live was started and its worker died, and the reopen rule
    (`the wrapper's keep-alive tick` § Resume a worker whose session died) resumes it.
    Measured 2026-10-30: 81 of 122 rows were orphans, invisible as a class inside the
    single total.

    ⚠️ **Count both, never derive one as `total − the other`.** A remainder makes the
    sum check pass by construction, so a row classed as neither — the defect the sum
    exists to catch — would vanish into whichever number was derived.
    """
    never = sum(1 for r in rows if r.get("class") == NEVER_STARTED)
    orphaned = sum(1 for r in rows if r.get("class") == ORPHANED)
    return never, orphaned


def split_line(never, orphaned):
    """The line beneath the head that names each class and the lever it implies."""
    return "  never started: %s → open · orphaned: %s → reopen" % (never, orphaned)


def render(rows, tick_minutes):
    """The round's line, the class split beneath it, plus the over-tick block."""
    if not rows:
        return "approved, not started: 0\n" + split_line(0, 0)
    oldest = rows[0]
    head = "approved, not started: %d · oldest %s (%s)" % (
        len(rows),
        format_age(oldest["age_seconds"]),
        oldest["name"],
    )
    lines = [head, split_line(*split(rows))]
    over = [r for r in rows if r["age_seconds"] > tick_minutes * 60]
    if not over:
        return "\n".join(lines)
    lines.append("  over one tick (%dm):" % tick_minutes)
    for row in over:
        lines.append(
            "    · %s — %s — %s — manager %s"
            % (
                row["name"],
                format_age(row["age_seconds"]),
                CLASS_LABEL.get(row.get("class"), "unclassified"),
                row["manager"] or "unmanaged",
            )
        )
    return "\n".join(lines)


def main(argv=None):
    parser = argparse.ArgumentParser(description="Approved-but-unstarted tasks (fleet/manager loop)")
    parser.add_argument("--tasks-dir", required=True, help="the vault's task directory")
    parser.add_argument("--registry-dir", default=None, help="override the session registry path")
    parser.add_argument("--heartbeat-dir", default=None, help="override the heartbeat store")
    parser.add_argument(
        "--tick-minutes",
        type=int,
        default=TICK_MINUTES,
        help="rows older than this are listed (default %d)" % TICK_MINUTES,
    )
    parser.add_argument("--now", default=None, help="ISO-8601 'now' for tests")
    parser.add_argument("--json", action="store_true", help="emit the rows as JSON")
    parser.add_argument(
        "--cohort",
        default=None,
        help="read the pinned cohort file by task_identifier (SC3) and emit "
        "remaining / moved / claimed_not_started",
    )
    args = parser.parse_args(argv)

    if not os.path.isdir(args.tasks_dir):
        print("❌ tasks dir not found: %s" % args.tasks_dir, file=sys.stderr)
        return 1

    now = parse_iso(args.now) if args.now else datetime.now(timezone.utc)
    if now is None:
        print("❌ --now is not an ISO-8601 timestamp: %s" % args.now, file=sys.stderr)
        return 1

    live = read_live(args.registry_dir, args.heartbeat_dir)
    if live is None:
        # The third state. Never `0` — an unreadable registry and an empty fleet must not
        # render the same, because only one of them is a fact about the fleet.
        #
        # The line goes to BOTH streams on purpose. `docs/pane-reads.md`'s third response
        # is "already exits non-zero on failure — refuse non-zero, naming the transport",
        # and the exit code is the signal; but a caller that captured only stdout would
        # otherwise render nothing at all, which reads as a clean round rather than a
        # failed one. The line is honest on either stream and is never a number.
        print("approved, not started: unknown")
        # Both class counts inherit the same third state: without the live set a recorded
        # id cannot be told from a live owner, so neither class is countable.
        print(split_line("unknown", "unknown"))
        print(
            "⚠️ session registry unreadable — cannot tell started from unstarted; "
            "this is not a count of 0",
            file=sys.stderr,
        )
        return 2

    claims = load_claims(args.tasks_dir)
    rows = collect(args.tasks_dir, live, now, claims=claims)

    if args.cohort:
        result, error = cohort_read(rows, args.cohort, claims, args.tasks_dir)
        if error:
            print("❌ %s" % error, file=sys.stderr)
            return 1
        json.dump(result, sys.stdout, indent=2)
        sys.stdout.write("\n")
        return 0

    if args.json:
        never, orphaned = split(rows)
        json.dump(
            {
                "rows": rows,
                "tick_minutes": args.tick_minutes,
                "count": len(rows),
                "never_started": never,
                "orphaned": orphaned,
                "claimed": "unknown"
                if claims is None
                else sum(1 for r in rows if r.get("claim")),
            },
            sys.stdout,
            indent=2,
        )
        sys.stdout.write("\n")
        return 0

    print(render(rows, args.tick_minutes))
    return 0


if __name__ == "__main__":
    sys.exit(main())
