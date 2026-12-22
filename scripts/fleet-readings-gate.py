#!/usr/bin/env python3
"""The fleet readings gate — decide whether the readings block would render differently.

`commands/steps/readings.md` runs this gate **first**. On `NOCHANGE` it prints
`readings: skipped (digest unchanged)` and takes none of the readings; on `CHANGE` it
takes them and records the baseline afterwards (`--save`). The block costs
4,147–9,265 output tokens a round (median 5,441), so a quiet round that skips it is the
whole saving.

⚠️ **This gate ENFORCES the skip. The parent row shipped it advisory because its digest
covered only task fields, while the block also renders plugin versions, saturation,
`approved_at`, goal pages, the weekly plan, the acting `service-guard --apply` and the
keeper census — so a skip silently suppressed inputs it never hashed. This file widens
the digest to cover every input the block reads; see the table below.**

Contract (`docs/sweep-gate.md` § Modes): stdout carries `CHANGE <reason>` or
`NOCHANGE`; every failure path writes to stderr only and exits `2`; a successful
resolve prints `park: <basis>` on stderr. Exit codes: `0` no change, `10` change, `2`
failure. ⚠️ **Fail-open, never fail-closed.** A missing, unreadable or malformed store,
a missing tasks dir and an unreadable page all report `CHANGE` (or exit `2`, which the
step treats as `CHANGE`). The gate authorises the readings; it never suppresses them on a
read it could not complete.

⚠️ **A probe that fails is hashed by the state its reading renders, not raised on.**
`service-guard` renders an unmeasurable service as an `UNKNOWN` line, `next-focus`
renders an unreadable capacity as `held — workers unknown` and an unreadable alert script
as `alerts: unread`/`unavailable`. Those renders are deterministic, so hashing the state
lets a standing failure skip (the block would print the same line) while a transition
into or out of it fires. A read whose *render* would be undefined is what forces
`CHANGE` — the store, the pages and the tasks dir.

## What the digest covers — the input set, and the churn it separates

The readings render the fleet from these sources. Each is hashed, except where a source
is churn *with respect to this block* (it moves every tick and no leg acts on it):

| Source | Hashed as |
|---|---|
| task pages | `name`, the frontmatter block (minus `metrics_sessions`/`progress_hash`/`updated`/**`defer_date`**), the whole session-id set, the approval age bucket |
| goal / topic / objective pages | frontmatter block (minus churn keys, **keeping `defer_date`** — `keeper-census` reads a goal's defer through `flagged-ticks.eligible`) + a topic's `## Goals` section |
| the four current periodic plans | file content |
| manager-liveness records (`~/.claude/state/sweep-gate/*.cadence|*.stopped`) | subject → (cadence session live?, stopped?) — **never** the cadence epoch, which every arm rewrites |
| `~/.claude/state/next-focus-dismissed/` | file content |
| plugin state | installed version + per-live-session (loaded version, state) |
| live membership | the live session ids + their `entrypoint` |
| `service-guard.json` | per-service `OK`/`BREACH`/`UNKNOWN` — **never** the footprint/CPU numbers, which churn |
| the vault alert script (or a `--alerts-script` override) | its rendered state + firing set (the lines `next-focus` reads) — the PATH is not hashed because only what it renders reaches the block, so an override that yields the same set is the same render |
| capacity | `held` (live workers below target) — **never** the exact live count |
| the calendar day | the date (defer/due/plan boundaries) |

⚠️ **Saturation is deliberately NOT hashed, and this is the task's own sanctioned
churn separation.** It is `(busy+shell)/live` from the registry `status`, which moves
every tick; `readings.md` says no leg acts on the ratio. Hashing it would fire the gate
on every round and save nothing — the exact trap the parent's docstring names. A skipped
round renders no saturation line; the next `CHANGE` round re-renders it.

⚠️ **The attention store is deliberately NOT hashed.** It is not an input to any
reading's render: `keeper-census` reads pages + liveness + `episodes.json`,
`approved-not-started` reads `task-claims.json`, `next-focus` reads
`next-focus-dismissed`. The parent hashed it on a claim that did not hold, and that
fired the gate on every card open/close.

⚠️ **`keeper-census`'s `episodes.json` IS hashed, as its episode-day counter only.**
A red census re-posts one card per episode-day, and that boundary is crossed by the
clock rather than by any field — so without the counter a quiet round would skip the
round that re-asks. The `item` id (new on every post) and `since` (rewritten on every
re-arm) are never hashed.

⚠️ **The approval 30-min tick rides INSIDE the digest as an age bucket, not beside it.**
`approved-not-started` lists rows older than one tick; a row crossing 30 min changes
that list without any field moving, so an approved, non-terminal, not-live row
contributes `min(age//1800, 1)`. A legacy row whose instant falls back to the file mtime
is not bucketed (mtime churns on every write); the tick for such a row is re-rendered on
the next change round.

⚠️ **A TASK's `defer_date` is excluded; a GOAL's is not.** No skippable reading renders a
task's defer (`approved-not-started` counts a future-deferred row all the same; the keeper
census reads defer only on a goal page), and `next-focus` — which does read it — always
runs, so a task defer move is noise for the skip and is stripped from the task term. A
goal page's `defer_date` IS read, by `keeper-census` through `flagged-ticks.eligible`, so
it stays hashed on the page term.

⚠️ **The frozen-file threshold rides BESIDE the digest, never inside it.** A row crossing
the "no write for N intervals" threshold changes no hashed input, so the caller keeps
that clause: `--frozen-crossing` forces `CHANGE` regardless of the digest.

⚠️ **The store is keyed by the fleet MANAGER's session, never the delegate's.** A shared
`fleet.json` would let two concurrent managers read each other's digest and skip on a
round whose inputs they never saw; a delegate-scoped id would mint a fresh store every
tick and answer `CHANGE` forever.

Run: python3 scripts/fleet-readings-gate.py --tasks-dir <vault>/25\\ Tasks --vault <vault> [--save]
"""

from __future__ import annotations

import argparse
import atexit
import glob
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_PLUGIN_ROOT = os.path.dirname(_HERE)

DEFAULT_STATE_DIR = os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "fleet-readings",
))
#: Where the digests lived before the move off `~/.claude/state`. Read as a fallback so
#: a manager's first round after the move still compares against its own previous digest;
#: the next `--save` writes to the new directory.
LEGACY_STATE_DIR = os.path.expanduser("~/.claude/state/fleet-readings")
DEFAULT_CACHE = os.path.expanduser("~/.claude/plugins/cache")
DEFAULT_INSTALLED = os.path.expanduser("~/.claude/plugins/installed_plugins.json")
SERVICE_CONFIG = os.path.expanduser("~/.claude/state/service-guard.json")
MARKETPLACE = "claude-supervisor"
PLUGIN = "supervisor"
MANAGER_STATE = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR")
    or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                    "claude-supervisor", "sweep-gate")
)
#: Pre-move sweep-gate dir, read as a fallback when the moved dir lacks the file.
#: An explicit MANAGER_LIVENESS_STATE_DIR disables the fallback.
LEGACY_MANAGER_STATE = (
    None
    if os.environ.get("MANAGER_LIVENESS_STATE_DIR")
    else os.path.expanduser("~/.claude/state/sweep-gate")
)
DISMISSED_DIR = os.path.expanduser("~/.claude/state/next-focus-dismissed")
KEEPER_CENSUS_DIR = os.path.expanduser(
    os.environ.get("KEEPER_CENSUS_DIR")
    or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                    "claude-supervisor", "keeper-census")
)
KEEPER_EPISODES = os.path.join(KEEPER_CENSUS_DIR, "episodes.json")
LEGACY_KEEPER_EPISODES = (
    None
    if os.environ.get("KEEPER_CENSUS_DIR")
    else os.path.expanduser("~/.claude/state/keeper-census/episodes.json")
)
SESSIONS_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_SESSIONS_DIR", "~/.claude/sessions")
)
GOAL_DIRS = ("24 Goals", "23 Goals")
TOPIC_DIRS = ("23 Topics", "22 Topics")
OBJECTIVE_DIRS = ("22 Objectives",)

EXIT_NOCHANGE = 0
EXIT_CHANGE = 10
EXIT_FAILED = 2

#: How long a `--check`'s pending digest stays promotable. A check→save pair lives
#: inside one round (minutes); a pending older than this is a crashed round's
#: leftover and must never be recorded as the baseline.
PENDING_MAX_AGE = 30 * 60

TERMINAL_STATUSES = ("completed", "aborted")
#: Frontmatter keys whose value churns on every write without changing any reading.
CHURN_FM_KEYS = ("metrics_sessions", "progress_hash", "updated", "last_updated")
#: A TASK's `defer_date` is noise for the seven skippable readings — none of them renders it
#: (`approved-not-started` explicitly does not filter on a future defer; `keeper-census`
#: reads defer only on a GOAL page, via `flagged-ticks.eligible`). Only `next-focus` reads
#: it, and `next-focus` always runs, so a task defer move must not fire the gate. A GOAL's
#: defer is a real `keeper-census` input and stays hashed on the page term.
TASK_CHURN_KEYS = CHURN_FM_KEYS + ("defer_date",)
TICK_SECONDS = 1800
#: `_manager_state_terms` runs one `claude-wrapper manager-liveness --state` per
#: goal/topic page; the calls fan out across threads. The gate hashes live inputs, so a
#: slow collect widens the window in which an input can move between two checks.
#: (Threads do NOT help the task-file reads — measured 14.1 s parallel vs 6.5 s
#: sequential on 16,683 files — and the `manager-predispatch --api` child pipe is
#: single-threaded, so `_task_terms` stays sequential.)
COLLECT_WORKERS = 16


# ------------------------------------------------------------------ loading


def _load(name: str, path: str):
    """Load a sibling script by path — its filename is hyphenated."""
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class _PredispatchAPI:
    """The Go `claude-wrapper manager-predispatch --api` child, as the three ops this gate
    needs: `split_frontmatter`, `fm_scalar`, `session_id_set`.

    One long-lived child keeps the per-page loop at IPC cost rather than one process
    start per page — the module API lives in `pkg/managerpredispatch`, and the former
    Python client module is gone.
    """

    def __init__(self):
        self._child = None
        self._bin = None
        atexit.register(self.close)

    def close(self):
        if self._child is not None:
            try:
                self._child.stdin.close()
            except Exception:
                pass
            try:
                self._child.wait(timeout=1)
            except Exception:
                try:
                    self._child.kill()
                except Exception:
                    pass
        self._child = None
        self._bin = None

    def _ensure_child(self):
        binary = _claude_wrapper()
        if self._child is not None and self._child.poll() is None and self._bin == binary:
            return self._child
        self.close()
        self._child = subprocess.Popen(
            [binary, "manager-predispatch", "--api"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, bufsize=1,
        )
        self._bin = binary
        return self._child

    def _call(self, op, **fields):
        child = self._ensure_child()
        request = {"op": op}
        request.update(fields)
        try:
            child.stdin.write(json.dumps(request) + "\n")
            child.stdin.flush()
            line = child.stdout.readline()
        except (OSError, ValueError) as exc:
            self.close()
            raise RuntimeError("manager-predispatch api: %s" % exc)
        if not line:
            detail = ""
            try:
                detail = (child.stderr.read() or "").strip()
            except Exception:
                pass
            self.close()
            raise RuntimeError("manager-predispatch api: no response%s" % (
                ": " + detail if detail else ""))
        return json.loads(line)

    def split_frontmatter(self, text):
        result = self._call("split_frontmatter", text=text)
        return result.get("fm") if result.get("ok") else None

    def fm_scalar(self, fm, key):
        return self._call("fm_scalar", fm=fm or "", key=key).get("value", "")

    def session_id_set(self, fm):
        return self._call("session_id_set", fm=fm or "").get("ids", [])

    def frontmatter_terms(self, fms):
        """Batch form: one request answers every page's id set and the three scalars."""
        return self._call("frontmatter_terms", fms=list(fms)).get("items", [])


_PREDISPATCH_CLIENT = None


def _predispatch():
    global _PREDISPATCH_CLIENT
    if _PREDISPATCH_CLIENT is None:
        _PREDISPATCH_CLIENT = _PredispatchAPI()
    return _PREDISPATCH_CLIENT


def _sha(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def _read(path: str) -> str:
    """Read a file whole. Raises on an unreadable path — the caller fails open."""
    with open(path, encoding="utf-8", errors="replace") as fh:
        return fh.read()


def _file_sha_or_absent(path: str) -> str:
    if not os.path.exists(path):
        return "absent"
    return _sha(_read(path))


def _strip_churn(fm: str, keys=CHURN_FM_KEYS) -> str:
    """Drop the frontmatter keys that churn on every write, keeping the rest verbatim.

    `metrics_sessions` is a multi-line block: its continuation lines are indented (or
    start `- `), so a key change ends the block. Everything else is kept, which is what
    makes this conservative — an unexpected key changing fires the gate rather than
    slipping past it. `keys` lets the task term drop `defer_date` (noise for the seven)
    while the page term keeps it (a real `keeper-census` input on a goal page).
    """
    out: list[str] = []
    skipping = False
    for line in fm.splitlines():
        if line and not line[0].isspace():
            key = line.partition(":")[0].strip()
            skipping = key in keys
            if skipping:
                continue
            out.append(line)
        elif skipping:
            continue
        else:
            out.append(line)
    return "\n".join(out)


def _section(text: str, heading: str) -> str:
    """The body of one `## <heading>` section, up to the next `## ` or EOF."""
    lines = text.splitlines()
    start = None
    for i, line in enumerate(lines):
        if line.strip() == f"## {heading}":
            start = i + 1
            break
    if start is None:
        return ""
    body: list[str] = []
    for line in lines[start:]:
        if line.startswith("## "):
            break
        body.append(line)
    return "\n".join(body)


def _parse_dt(raw: str) -> datetime | None:
    """Parse an ISO date or timestamp to an aware UTC datetime, or None.

    ⚠️ An offset-less timestamp (`2026-12-10T21:57:14.244091`) parses to a NAIVE
    datetime, and subtracting it from the aware `now` raises `TypeError` — which the
    caller turns into a refusal, so the gate would refuse EVERY round on a row carrying
    one. Assume UTC for a naive value; the vault writes local-offset timestamps, but a
    date-only or a bare `created_date` carries none.
    """
    value = (raw or "").strip().strip("'\"")
    if not value:
        return None
    try:
        if len(value) == 10 and value[4] == "-" and value[7] == "-":
            dt = datetime.fromisoformat(value)
        elif len(value) >= 10 and value[4] == "-" and value[7] == "-":
            dt = datetime.fromisoformat(value.replace("Z", "+00:00"))
        else:
            return None
    except ValueError:
        return None
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt


# ------------------------------------------------------------------ inputs


def _claude_wrapper() -> str:
    """The wrapper binary, as `flagged-rows.py` resolves it.

    CI has no installed wrapper: the suite runs against a binary built from this tree
    and points every script at it through `CLAUDE_WRAPPER_BIN`.
    """
    return os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
        "/opt/homebrew/bin/claude-wrapper"
    )


def _next_focus_json(*args: str) -> dict:
    """Run `claude-wrapper next-focus --gate-*` and decode its JSON.

    The four helpers this gate used to import from the deleted Python ranking script
    (`period_keys`, `plan_path`, `read_alerts`, `read_capacity`) live in the Go port
    now, so the gate reaches them through the binary — the same `_claude_wrapper()`
    seam every other wrapper call here uses (tests point `CLAUDE_WRAPPER_BIN` at a
    binary built from this tree). A failed call raises: the gate fails open, never
    suppresses.
    """
    try:
        proc = subprocess.run(
            [_claude_wrapper(), "next-focus", *args],
            capture_output=True, text=True, timeout=120,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        raise RuntimeError("next-focus %s: %s" % (" ".join(args), exc))
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip().splitlines()
        raise RuntimeError("next-focus %s: %s" % (
            " ".join(args), detail[-1] if detail else "exit %d" % proc.returncode))
    try:
        return json.loads(proc.stdout)
    except ValueError as exc:
        raise RuntimeError("next-focus %s: unreadable JSON: %s" % (" ".join(args), exc))


def _flag_provenance_batch(blocks: list[str]) -> list[dict]:
    """`claude-wrapper flag-provenance --batch` — one process for every row.

    ⚠️ The Python module this gate used to load was deleted with the Go port
    (`main_subcmd_flag_provenance.go`); the subcommand is the one predicate
    `approved-not-started` reads, so the gate asks the same source rather than
    restating the rule. `--batch` takes one `{"block","kind"}` per line and answers
    in order, so the cost is one process per round, not one per row.
    """
    if not blocks:
        return []
    payload = "\n".join(
        json.dumps({"block": b, "kind": "task"}) for b in blocks
    ) + "\n"
    proc = subprocess.run(
        [_claude_wrapper(), "flag-provenance", "--batch"],
        input=payload, capture_output=True, text=True, timeout=60,
    )
    if proc.returncode != 0:
        raise RuntimeError(
            f"flag-provenance --batch exited {proc.returncode}: {proc.stderr.strip()[:200]}"
        )
    out = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
    if len(out) != len(blocks):
        raise RuntimeError(
            f"flag-provenance returned {len(out)} results for {len(blocks)} blocks"
        )
    return out


_FRONTMATTER_RE = re.compile(r"^---\n(.*?)\n---", re.S)


def _split_frontmatter(text: str) -> str | None:
    """The page's frontmatter block, or None — `split_frontmatter`'s answer.

    Parsed locally: the Go `split_frontmatter` call sent the WHOLE page text over
    the NDJSON pipe, and one 16,786-file pass shipped 249 MB of page text to the
    Go child for the frontmatter the regex matches in its first kilobyte.
    """
    match = _FRONTMATTER_RE.match(text)
    return match.group(1) if match else None


def _approval_bucket(scalars: dict, prov: dict, now_dt: datetime, alive: set[str]) -> str:
    """`0` / `1` for an approved, non-terminal, not-live row; `-` otherwise.

    A row crossing the 30-min tick moves `0 -> 1`, which is exactly when
    `approved-not-started` starts listing it. Approval is the flag-provenance
    predicate — the same one the reading uses — so a `created_date` on an unapproved
    row cannot mint a bucket. A row whose only instant is the file mtime (no
    `approved_at`, `flag_set_at` or `created_date`) is `-`: the mtime churns on every
    write, and hashing it is the defect the parent row removed.

    `scalars` is the page's `frontmatter_terms` item (`status`,
    `claude_session_id`, `created_date`), read once for the whole directory.
    """
    if not prov.get("approved"):
        return "-"
    if scalars.get("status") in TERMINAL_STATUSES:
        return "-"
    sid = (scalars.get("claude_session_id") or "").strip("'\"")
    if sid and sid in alive:
        return "-"
    instant = prov.get("approval_instant") or scalars.get("created_date")
    dt = _parse_dt(instant)
    if dt is None:
        return "-"
    age = (now_dt - dt).total_seconds()
    return str(min(int(max(age, 0) // TICK_SECONDS), 1))


def _task_terms(tasks_dir: str, mp, now_dt: datetime, alive: set[str]) -> list[str]:
    rows = []
    for entry in sorted(os.listdir(tasks_dir)):
        if not entry.endswith(".md"):
            continue
        text = _read(os.path.join(tasks_dir, entry))
        rows.append((entry, _split_frontmatter(text)))
    provs = _flag_provenance_batch([fm for _, fm in rows if fm is not None])
    items = iter(mp.frontmatter_terms([fm for _, fm in rows if fm is not None]))
    it = iter(provs)
    terms: list[str] = []
    for entry, fm in rows:
        if fm is None:
            terms.append(f"task|{entry[:-3]}|nofm")
            continue
        item = next(items)
        ids = ",".join(sorted(item.get("ids") or []))
        terms.append(
            f"task|{entry[:-3]}|{_sha(_strip_churn(fm, TASK_CHURN_KEYS))}|{ids}"
            f"|{_approval_bucket(item, next(it), now_dt, alive)}"
        )
    return terms


def _page_terms(vault: str, mp) -> list[str]:
    """Goal / topic / objective pages — frontmatter, the session-id set, and a topic's
    `## Goals` body.

    The session-id set is hashed separately from the frontmatter because
    `metrics_sessions` is stripped from the frontmatter as churn (its timestamps change
    on every `work-on`), yet `keeper-census` reads those ids as its join — so a new id
    must move the digest even though the raw block must not.
    """
    pages = []
    for dirname in GOAL_DIRS + TOPIC_DIRS + OBJECTIVE_DIRS:
        directory = os.path.join(vault, dirname)
        if not os.path.isdir(directory):
            pages.append((dirname, None, None, None))
            continue
        for entry in sorted(os.listdir(directory)):
            if not entry.endswith(".md"):
                continue
            text = _read(os.path.join(directory, entry))
            pages.append((dirname, entry, text, _split_frontmatter(text) or ""))
    items = iter(mp.frontmatter_terms([fm for _, _, _, fm in pages if fm is not None]))
    terms: list[str] = []
    for dirname, entry, text, fm in pages:
        if entry is None:
            terms.append(f"dir|{dirname}|absent")
            continue
        item = next(items)
        ids = ",".join(sorted(item.get("ids") or []))
        extra = _sha(_section(text, "Goals")) if dirname in TOPIC_DIRS else ""
        terms.append(
            f"page|{dirname}|{entry[:-3]}|{_sha(_strip_churn(fm))}|{ids}|{extra}"
        )
    return terms


def _plan_terms(vault: str, day: datetime) -> list[str]:
    payload = _next_focus_json(
        "--gate-plan-paths", "--vault", vault, "--now", day.isoformat())
    keys = payload["period_keys"]
    paths = payload["plan_paths"]
    terms: list[str] = []
    for period in ("weekly", "monthly", "quarterly", "yearly"):
        terms.append(
            f"plan|{period}|{keys[period]}|{_file_sha_or_absent(paths[period])}")
    return terms


def _manager_terms(records: list[dict], now_dt: datetime | None = None) -> list[str]:
    """Manager-liveness state as subject → (armed, stopped, sleeping).

    ⚠️ The session id lives in `<slug>.session`, NOT in `.cadence`: the Go producer
    writes the declared INTERVAL to `.cadence` (`"%d\\n"`) and the id to `.session`
    (`pkg/managerliveness/commands.go` § arm). Reading the id from `.cadence` yields
    the interval — never a live session — so `live` would be 0 for every subject and a
    stale-cadence re-arm (the exact stale-skip class this digest exists to catch) would
    never move the gate. The armed fact `unarmed-goals` and `keeper-census` read is the
    `.session` id's LIVENESS, not its mere presence; a cadence naming a dead session is
    stale, not armed. Neither file's raw content is hashed — only the derived `live` bit
    — so a re-arm that keeps the same live session does not fire the gate. `.sleeping`
    is a hold `manager-liveness --state` classifies, so it moves the census too.

    ⚠️ **A `.sleeping` marker carries an expiry instant** (`until` in ISO 8601), and the
    sleep ENDS when the clock passes it — no file changes at that moment. Hashing mere
    presence would hold `sleeping=1` past the expiry while the census reads awake: the
    silent-skip class. The bit is therefore `now < until` — a sleep that has expired
    reads `sleeping=0` and the crossing itself moves the digest.
    """
    if not os.path.isdir(MANAGER_STATE) and not (
        LEGACY_MANAGER_STATE and os.path.isdir(LEGACY_MANAGER_STATE)
    ):
        return ["manager-state|absent"]
    alive = {rec.get("sessionId") for rec in records if rec.get("sessionId")}
    subjects: dict[str, dict] = {}
    moved_subjects: set[str] = set()
    dirs = []
    if os.path.isdir(MANAGER_STATE):
        dirs.append(MANAGER_STATE)
    if LEGACY_MANAGER_STATE and os.path.isdir(LEGACY_MANAGER_STATE):
        dirs.append(LEGACY_MANAGER_STATE)
    for directory in dirs:
        is_legacy = directory != MANAGER_STATE
        for name in sorted(os.listdir(directory)):
            if name.endswith(".cadence"):
                subject = name[: -len(".cadence")]
            elif name.endswith(".session"):
                subject = name[: -len(".session")]
            elif name.endswith(".stopped"):
                subject = name[: -len(".stopped")]
            elif name.endswith(".sleeping"):
                subject = name[: -len(".sleeping")]
            else:
                continue
            if is_legacy and subject in moved_subjects:
                continue
            if not is_legacy:
                moved_subjects.add(subject)
            entry = subjects.setdefault(subject, {})
            if name.endswith(".cadence"):
                entry.setdefault("cadence", True)
            elif name.endswith(".session"):
                entry.setdefault("session", os.path.join(directory, name))
            elif name.endswith(".stopped"):
                entry.setdefault("stopped", True)
            elif name.endswith(".sleeping"):
                entry.setdefault("sleeping", os.path.join(directory, name))
    terms: list[str] = []
    for subject in sorted(subjects):
        record = subjects[subject]
        live = 0
        if record.get("cadence") and "session" in record:
            sid = _read(record["session"]).strip().strip("'\"")
            live = 1 if sid and sid in alive else 0
        stopped = 1 if record.get("stopped") else 0
        sleeping = 0
        if record.get("sleeping"):
            until = _parse_dt(_read(record["sleeping"]).strip())
            if until is None or now_dt is None:
                sleeping = 1
            else:
                sleeping = 1 if now_dt < until else 0
        terms.append(
            f"manager|{subject}|live={live}|stopped={stopped}|sleeping={sleeping}"
        )
    return terms


def _manager_state_terms(vault: str) -> list[str]:
    """The derived manager-liveness loop state `keeper-census` renders, per page.

    ⚠️ `keeper-census` reads `owner.loop_state(name, kind, vault)` — the state token
    `claude-wrapper manager-liveness --state --subject <name> --branch <kind> --vault
    <vault>` prints first. That state is DERIVED (a manager goes STALE by transcript
    age, with no file changing), so the file-based manager term cannot see the
    transition. Only the token is hashed — the detail carries a live `age=` that
    churns every second.
    """
    subjects: list[tuple[str, str]] = []
    for dirs, branch in ((GOAL_DIRS, "goal"), (TOPIC_DIRS, "topic")):
        directory = next(
            (os.path.join(vault, d) for d in dirs if os.path.isdir(os.path.join(vault, d))),
            None,
        )
        if directory is None:
            continue
        for entry in sorted(os.listdir(directory)):
            if entry.endswith(".md"):
                subjects.append((branch, entry[:-3]))

    def state_term(subject: tuple[str, str]) -> str:
        branch, name = subject
        proc = subprocess.run(
            [_claude_wrapper(), "manager-liveness", "--state",
             "--subject", name, "--branch", branch, "--vault", vault],
            capture_output=True, text=True, timeout=30,
        )
        token = (proc.stdout.split("\t") or [""])[0].strip() or "UNREADABLE"
        return f"mgr-state|{branch}|{name}|{token}"

    with ThreadPoolExecutor(max_workers=COLLECT_WORKERS) as pool:
        return list(pool.map(state_term, subjects))


def _dismissal_terms() -> list[str]:
    if not os.path.isdir(DISMISSED_DIR):
        return ["dismissals|absent"]
    terms: list[str] = []
    for path in sorted(glob.glob(os.path.join(DISMISSED_DIR, "*"))):
        if os.path.isfile(path):
            terms.append(f"dismissal|{os.path.basename(path)}|{_file_sha_or_absent(path)}")
    return terms


def _live_records() -> list[dict]:
    """The live sessions from `session-liveness.py --list --json` — heartbeat-inclusive.

    ⚠️ This is the SAME source `keeper-census`, `approved-not-started` and
    `plugin-version-census` read. The identity registry alone (`read_registry`) omits
    heartbeat-only headless sessions, so a membership built from it could change the
    keeper census without moving the digest — the silent-skip class SC3 closes.

    ⚠️ **`--list` degrades instead of refusing** (`session-liveness.py` § docstring): with
    the endpoint unreadable it builds the list from the on-disk channels, every row
    `degraded: true`, and exits 0 — and a registry-built list structurally OMITS cluster
    and a2a sessions. So a FULLY-degraded list is a read the gate could not complete and
    must fail open (`CHANGE`), never hash a short set. A PARTIAL degradation is hashed as
    a per-session state, so a session entering or leaving degradation moves the digest
    while a standing one does not.
    """
    liveness = os.path.join(_HERE, "liveness-oracle.py")
    if not os.path.exists(liveness):
        raise RuntimeError(f"liveness-oracle.py not found at {liveness}")
    try:
        proc = subprocess.run(
            [sys.executable, liveness, "--list", "--json"],
            capture_output=True, text=True, timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        raise RuntimeError(f"could not run liveness-oracle.py: {exc}")
    if proc.returncode != 0:
        raise RuntimeError(
            f"liveness-oracle.py exited {proc.returncode}: {proc.stderr.strip()}"
        )
    try:
        records = json.loads(proc.stdout)
    except ValueError as exc:
        raise RuntimeError(f"liveness-oracle.py emitted unparseable JSON: {exc}")
    _check_degraded(records)
    return records


def _check_degraded(records: list[dict]) -> None:
    """A fully-degraded list is hashed as a state, never refused.

    ⚠️ With the heartbeat endpoint unreadable `--list` builds from the on-disk channels
    and every row is `degraded: true`. That is the SAME set `keeper-census`,
    `approved-not-started` and `plugin-version-census` render from, so refusing here made
    the gate refuse every round whenever the endpoint had no live rows — and it had none
    for four days, so the skip never fired. Each degraded row is hashed as `degraded|<sid>`
    in `_membership_terms`, so a session entering or leaving degradation moves the digest.
    """
    return None


def _plugin_terms(records: list[dict]) -> list[str]:
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as handle:
        json.dump(records, handle)
        sessions_path = handle.name
    try:
        proc = subprocess.run(
            [
                _claude_wrapper(), "plugin-version-census", "--json", "--no-panes",
                "--marketplace", MARKETPLACE, "--plugin", PLUGIN,
                "--cache-dir", DEFAULT_CACHE, "--installed-json", DEFAULT_INSTALLED,
                "--sessions-json", sessions_path,
            ],
            capture_output=True, text=True, timeout=30,
        )
    finally:
        try:
            os.unlink(sessions_path)
        except OSError:
            pass
    if proc.returncode != 0:
        raise RuntimeError(f"plugin-version-census failed: {proc.stderr.strip()}")
    try:
        payload = json.loads(proc.stdout)
    except ValueError as exc:
        raise RuntimeError(f"plugin-version-census emitted unparseable JSON: {exc}")
    installed = payload.get("installed") or ""
    terms = [f"plugin-installed|{installed or 'unknown'}"]
    for row in payload.get("rows") or []:
        # ⚠️ `name` is hashed because the census SORTS its rows by it, so a rename
        # reorders and relabels the rendered lines without moving `loaded` or `state`.
        terms.append(
            f"plugin|{row['session_id']}|{row.get('loaded') or '-'}|{row.get('state')}"
            f"|{row.get('name') or ''}"
        )
    return terms


def _identity_entrypoints() -> dict[str, str]:
    out: dict[str, str] = {}
    if not os.path.isdir(SESSIONS_DIR):
        return out
    for path in glob.glob(os.path.join(SESSIONS_DIR, "*.json")):
        try:
            with open(path, encoding="utf-8") as fh:
                rec = json.load(fh)
        except (OSError, ValueError):
            continue
        sid = rec.get("sessionId")
        if sid:
            out[sid] = rec.get("entrypoint") or ""
    return out


def _membership_terms(records: list[dict], entrypoints: dict[str, str] | None = None) -> list[str]:
    ids = sorted(rec.get("sessionId") or "" for rec in records if rec.get("sessionId"))
    terms = [f"live|{sid}" for sid in ids]
    for sid in sorted(
        rec.get("sessionId") or ""
        for rec in records
        if rec.get("degraded") and rec.get("sessionId")
    ):
        terms.append(f"degraded|{sid}")
    for sid in ids:
        if entrypoints and sid in entrypoints:
            terms.append(f"entry|{sid}|{entrypoints[sid]}")
    return terms


def _fast_run(cmd: list) -> str:
    return subprocess.run(cmd, check=True, capture_output=True, text=True, timeout=10).stdout


def _service_terms() -> list[str]:
    """Per-service `OK`/`BREACH`/`UNKNOWN` — the action the reading takes is the breach.

    ⚠️ `UNKNOWN` is hashed as a stable state, not raised on. The reading renders a
    service it could not measure as an `UNKNOWN` line, so the *render* is deterministic
    given that state; a standing `UNKNOWN` therefore does not fire the gate (a skipped
    round omits the report, and the next change round re-renders it), while a transition
    into or out of it — the actionable move — does.

    ⚠️ **`service-guard.py` was deleted in the Go port** (`ccdffb095`), so the measure
    now runs `claude-wrapper service-guard --json` — the same subcommand the reading
    runs, with `--json` so the per-service `state` is readable. Loading the deleted
    module made the gate refuse on every machine with a config, so the skip never fired.
    """
    if not os.path.exists(SERVICE_CONFIG):
        return ["service|no-config"]
    proc = subprocess.run(
        [_claude_wrapper(), "service-guard", "--json", "--config", SERVICE_CONFIG],
        capture_output=True, text=True, timeout=180,
    )
    try:
        payload = json.loads(proc.stdout or "{}")
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"service-guard --json unparseable: {exc}") from exc
    if payload.get("error"):
        raise RuntimeError(f"service-guard config refused: {payload['error']}")
    readings = payload.get("readings")
    if readings is None:
        raise RuntimeError(
            f"service-guard --json produced no readings (exit {proc.returncode}): "
            f"{proc.stderr.strip()[:200]}"
        )
    # ⚠️ `service-guard` EXITS 1 when any reading is UNKNOWN (or a reopen failed) — a
    # standing UNKNOWN is a hashed state, not a refusal. Raising on the exit code made
    # the gate refuse on every round a single service was unmeasurable, so the skip
    # never fired. The JSON `readings` is the answer; the exit code only distinguishes
    # 0 from "something was UNKNOWN / a reopen failed".
    #
    # ⚠️ The OWNING ROW (`vault` + `task`) is hashed too: a config edit that points a
    # breach at a different task changes which row `--apply` reopens, and the state
    # token alone cannot see it.
    owners: dict[str, tuple[str, str]] = {}
    try:
        with open(SERVICE_CONFIG, encoding="utf-8") as fh:
            raw_services = json.load(fh)
        for service in raw_services if isinstance(raw_services, list) else []:
            if not isinstance(service, dict):
                continue
            label = service.get("label") or service.get("name") or "?"
            owners[label] = (
                str(service.get("vault") or ""),
                str(service.get("task") or ""),
            )
    except (OSError, json.JSONDecodeError):
        owners = {}
    terms: list[str] = []
    for reading in readings:
        label = reading.get("label", "?")
        vault, task = owners.get(label, ("", ""))
        terms.append(
            f"service|{label}|{reading.get('state')}|{vault}|{task}"
        )
    # ⚠️ A failed `--apply` reopen (an outcome line, e.g. `REOPEN FAILED`) is the one
    # thing the reading ACTS on and the next round must retry. The state token does not
    # carry it, so hashing the outcomes keeps a quiet round from skipping the retry.
    outcomes = payload.get("outcomes") or []
    terms.append(f"service-outcomes|{_sha(chr(10).join(sorted(str(o) for o in outcomes)))}")
    return terms


def _alerts_term(vault: str, alerts_script: str | None) -> str:
    """The alert state and firing set.

    ⚠️ `unread` and `unavailable` are hashed as states, not raised on: `next-focus`
    renders each as its own stable line (`alerts: unread` / `alerts: unavailable`), so a
    standing failure does not fire the gate while a transition into a firing set — the
    time-critical move — does.
    """
    args = ["--gate-alerts", "--vault", vault]
    if alerts_script:
        args += ["--alerts-script", alerts_script]
    payload = _next_focus_json(*args)
    state = payload["state"]
    lines = payload["lines"]
    return f"alerts|{state}|{_sha(chr(10).join(sorted(lines)))}"


def _capacity_term(plugin_root: str) -> str:
    """`held` below target — never the exact live count.

    ⚠️ `unknown` is a state, not a refusal: `next-focus` renders an unreadable capacity
    as `Next focus: held — workers unknown`, a deterministic line. Hashing it as
    `capacity|unknown` lets a standing read failure skip (the render is the same), while
    a transition to a real number fires.
    """
    payload = _next_focus_json("--gate-capacity", "--plugin", plugin_root)
    live, target, source = payload.get("live"), payload.get("target"), payload.get("source")
    if source == "unknown" or live is None or target is None:
        return "capacity|unknown"
    below = 1 if target > 0 and live < target else 0
    return f"capacity|target={target}|below={below}"


def _keeper_episode_term(now_dt: datetime) -> str:
    """`keeper-census`'s re-ask clock, as an episode-day bucket.

    ⚠️ A red census posts ONE card per episode-day: `claude-wrapper keeper-census` stores the
    episode's `since` and re-posts when `int((now - since) // 86400)` moves past the
    stored day. That boundary is crossed by the CLOCK, not by any field, so without
    this term a quiet round would skip the one round that re-asks — the same class as
    the approval age bucket. Only the derived day counter is hashed, never the
    episode's `item` id (it changes on every post) or `since` (it churns on every
    re-arm), so the digest flips exactly on the re-ask round and holds still between.
    """
    episodes = None
    for path in [KEEPER_EPISODES] + ([LEGACY_KEEPER_EPISODES] if LEGACY_KEEPER_EPISODES else []):
        try:
            with open(path, encoding="utf-8") as fh:
                episodes = json.load(fh)
            break
        except (OSError, json.JSONDecodeError):
            continue
    if episodes is None:
        return "keeper-episode|unreadable"
    red = episodes.get("red") if isinstance(episodes, dict) else None
    if not isinstance(red, dict):
        return "keeper-episode|none"
    since = red.get("since")
    if not isinstance(since, (int, float)):
        return "keeper-episode|none"
    return f"keeper-episode|day={int((now_dt.timestamp() - since) // 86400)}"


def collect_inputs(
    tasks_dir: str,
    vault: str,
    now_dt: datetime,
    *,
    plugin_root: str = DEFAULT_PLUGIN_ROOT,
    alerts_script: str | None = None,
    records: list[dict] | None = None,
    entrypoints: dict[str, str] | None = None,
    service_probe=None,
    alerts_probe=None,
    capacity_probe=None,
) -> list[str]:
    """Every hashed input, as a list of terms. Injectable probes for tests."""
    mp = _predispatch()
    if records is None:
        records = _live_records()
    alive = {rec.get("sessionId") for rec in records if rec.get("sessionId")}
    if entrypoints is None:
        entrypoints = _identity_entrypoints()
    service_probe = service_probe or _service_terms
    alerts_probe = alerts_probe or (lambda: _alerts_term(vault, alerts_script))
    capacity_probe = capacity_probe or (lambda: _capacity_term(plugin_root))

    terms: list[str] = []
    terms += _task_terms(tasks_dir, mp, now_dt, alive)
    terms += _page_terms(vault, mp)
    terms += _plan_terms(vault, now_dt)
    terms += _manager_terms(records, now_dt)
    terms += _manager_state_terms(vault)
    terms += _dismissal_terms()
    terms += _plugin_terms(records)
    terms += _membership_terms(records, entrypoints)
    terms += list(service_probe())
    terms.append(alerts_probe())
    terms.append(capacity_probe())
    terms.append(_keeper_episode_term(now_dt))
    terms.append(f"day|{now_dt.date().isoformat()}")
    # ⚠️ The UTC day misses a LOCAL-midnight date-only `defer_date` crossing (the vault's
    # dates are local): hash the local date too so the crossing always moves the gate.
    terms.append(f"day-local|{now_dt.astimezone().date().isoformat()}")
    return terms


def digest_of(terms: list[str]) -> str:
    """A pure function over the term list — no clock, no filesystem."""
    h = hashlib.sha256()
    for term in sorted(terms):
        h.update(term.encode("utf-8"))
        h.update(b"\n")
    return h.hexdigest()


# ------------------------------------------------------------------ state


def _default_state_path(session: str) -> str:
    """One store per fleet manager, never one shared file."""
    slug = session.strip() or "unkeyed"
    return os.path.join(DEFAULT_STATE_DIR, f"fleet-{slug}.json")


def _legacy_state_path(session: str) -> str:
    """The pre-move digest path for `session`, under `~/.claude/state`."""
    slug = session.strip() or "unkeyed"
    return os.path.join(LEGACY_STATE_DIR, f"fleet-{slug}.json")


def _stored_digest(path: str) -> str | None:
    """The stored digest, or `None` for anything unreadable — including valid JSON
    that is not an object (`[]` / `"text"` / `42` parse cleanly and then have no
    `.get`)."""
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


def _pending_path(state: str) -> str:
    return f"{state}.pending"


def _write_pending(state: str, digest: str) -> None:
    """Record the digest THIS `--check` computed, for the later `--save` to promote.

    ⚠️ **The saved baseline must be the digest the readings were AUTHORISED against,
    never one re-derived after they ran.** A `--save` that re-collects would record an
    input that moved during the readings as already-seen, and the next round would then
    read `NOCHANGE` and skip the state those readings never rendered — the exact
    stale-skip class the widened digest exists to prevent. The `--check` invocation is
    the one that decided; its digest is the baseline.
    """
    os.makedirs(os.path.dirname(state), exist_ok=True)
    with open(_pending_path(state), "w", encoding="utf-8") as fh:
        json.dump(
            {
                "digest": digest,
                "checked_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
            },
            fh,
            sort_keys=True,
        )
        fh.write("\n")


def _pending_digest(state: str, now: datetime | None = None) -> str | None:
    """The digest the last `--check` computed, or `None` when absent, unreadable or STALE.

    ⚠️ **A stale pending is a crashed round's leftover, and promoting it records a
    digest THIS round's readings never authorised** — the next round would then skip a
    state nothing rendered. A pending older than `PENDING_MAX_AGE` is therefore ignored,
    never promoted.
    """
    try:
        with open(_pending_path(state), encoding="utf-8") as fh:
            raw = fh.read()
    except OSError:
        return None
    try:
        data = json.loads(raw)
    except json.JSONDecodeError:
        return None
    if not isinstance(data, dict):
        return None
    digest = data.get("digest")
    if not isinstance(digest, str) or not digest:
        return None
    checked_at = _parse_dt(str(data.get("checked_at", "")))
    if checked_at is None:
        return None
    now = now or datetime.now(timezone.utc)
    if (now - checked_at).total_seconds() > PENDING_MAX_AGE:
        return None
    return digest


def _clear_pending(state: str) -> None:
    try:
        os.remove(_pending_path(state))
    except OSError:
        pass


# ------------------------------------------------------------------ CLI


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--tasks-dir", required=True, help="the vault's tasks directory")
    ap.add_argument(
        "--vault",
        default="",
        help="the vault root (default: the tasks dir's parent)",
    )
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
    ap.add_argument("--plugin-root", default=DEFAULT_PLUGIN_ROOT)
    ap.add_argument("--alerts-script", default=None)
    ap.add_argument("--save", action="store_true", help="record the digest after the verdict")
    ap.add_argument(
        "--frozen-crossing",
        action="store_true",
        help="a row crossed the frozen-file threshold — force CHANGE",
    )
    ap.add_argument("--now", help="ISO date or timestamp to evaluate against")
    args = ap.parse_args(argv)

    if not os.path.isdir(args.tasks_dir):
        print(f"fleet-readings-gate: not a directory: {args.tasks_dir}", file=sys.stderr)
        return EXIT_FAILED

    vault = args.vault or os.path.dirname(os.path.abspath(args.tasks_dir))
    state = args.state or _default_state_path(args.session)
    read_state = state
    if not args.state and not os.path.exists(state):
        legacy = _legacy_state_path(args.session)
        if os.path.exists(legacy):
            read_state = legacy

    now_dt = _parse_dt(args.now) if args.now else datetime.now(timezone.utc)
    if now_dt is None:
        print(f"fleet-readings-gate: bad --now: {args.now}", file=sys.stderr)
        return EXIT_FAILED

    if args.save:
        # Promote the digest the `--check` invocation computed. With no pending check
        # there is nothing authorised to promote, so `--save` REFUSES rather than
        # re-collecting — a re-collect would record a state the readings never rendered.
        digest = _pending_digest(state)
        basis = "check-time digest"
        if digest is None:
            if os.path.exists(_pending_path(state)):
                # A pending that exists but is STALE is a crashed round's leftover:
                # promoting it (or re-collecting in its place) would record a state
                # this round never checked. Advance nothing; the next round's
                # `--check` re-authorises the readings.
                print(
                    "save: stale pending ignored — baseline not advanced",
                    file=sys.stderr,
                )
                _clear_pending(state)
                return EXIT_NOCHANGE
            # ⚠️ No pending at all means the `--check` did not complete (it failed
            # open). Re-collecting here would record the POST-readings state as seen,
            # so the next round could skip a state those readings never rendered — the
            # exact stale-skip class this gate exists to remove. Refuse instead; the
            # next round's `--check` re-authorises the readings.
            print(
                "save: refused — no pending digest (the --check did not complete); "
                "baseline not advanced",
                file=sys.stderr,
            )
            return EXIT_FAILED
        try:
            _save(state, digest, basis)
        except OSError as exc:
            # The same exit-2 contract as the pending write: a store that cannot be
            # written is a refusal the step treats as fail-open, never a traceback. The
            # pending is left in place so a retry within `PENDING_MAX_AGE` can promote
            # the digest this round's readings were authorised against.
            print(
                f"fleet-readings-gate: refused: cannot write digest store: {exc}",
                file=sys.stderr,
            )
            return EXIT_FAILED
        _clear_pending(state)
        print("saved")
        return EXIT_NOCHANGE

    try:
        terms = collect_inputs(
            args.tasks_dir,
            vault,
            now_dt,
            plugin_root=args.plugin_root,
            alerts_script=args.alerts_script,
        )
    except Exception as exc:  # noqa: BLE001 - every failure is a refusal, never a skip
        # ⚠️ A refused check must not leave a pending from an earlier round behind: a
        # later `--save` would promote it, recording a state this round never checked.
        _clear_pending(state)
        print(f"fleet-readings-gate: refused: {type(exc).__name__}: {exc}", file=sys.stderr)
        return EXIT_FAILED

    digest = digest_of(terms)
    basis = f"{len(terms)} terms"
    try:
        _write_pending(state, digest)
    except OSError as exc:
        # An unwritable state dir is a refusal on the documented exit-2 contract, never
        # a traceback — the step treats exit 2 as fail-open and takes the readings.
        print(f"fleet-readings-gate: refused: cannot write pending digest: {exc}", file=sys.stderr)
        return EXIT_FAILED
    stored = _stored_digest(read_state)

    if stored is None:
        verdict, reason = "CHANGE", "no readable stored digest (first run or unreadable state)"
    elif args.frozen_crossing:
        verdict, reason = "CHANGE", "frozen-file threshold crossed"
    elif stored == digest:
        verdict, reason = "NOCHANGE", ""
    else:
        verdict, reason = "CHANGE", "readings inputs moved"

    if verdict == "CHANGE":
        print(f"CHANGE {reason}")
    else:
        print("NOCHANGE")
    print(f"park: {basis}", file=sys.stderr)
    return EXIT_CHANGE if verdict == "CHANGE" else EXIT_NOCHANGE


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
