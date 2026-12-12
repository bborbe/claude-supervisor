#!/usr/bin/env python3
"""The fleet round's blocker card — classify every unclaimed blocker, and map the answer to acts.

Called by `commands/steps/flagged-drive.md` (router row 16b). Four subcommands:

    flagged-blockers.py classify --census <openable.json> --out <plan.json>
    flagged-blockers.py card     --plan <plan.json> --part rowcards|routing|render
    flagged-blockers.py confirm  --plan <plan.json> --answer "<the operator's answer text>"
    flagged-blockers.py act      --state-dir <dir> --attention-ask <attention-ask.py>

`classify` reads three sources and writes the plan the round acts from:

- the wrapper's census (`GET /api/1.0/openable`) — the ONLY decider of which flagged rows are
  `blocked`, and the source of the `reason` of every flagged row;
- each blocker's page through vault-api (`GET /api/v1/tasks?status=…`, `GET /api/v1/goals`,
  and `GET /api/v1/tasks/<id>` for the frontmatter of an `approve` candidate) — status, phase,
  flag, `approved_at`, `blocked_by`, `defer_date` and the recorded session;
- the wrapper's liveness endpoint (`GET /api/1.0/liveness`) — whether that session is live;
- `scripts/manager-for.py` (through `vault-cli config list`) — whether an unapproved row's own
  manager subjects resolve a live manager, which decides `approve` vs `needs manager`.

⚠️ **`classify` never offers an action that cannot land.** A row the vault's approval gate
would refuse is `needs manager` (escalated, never carded), and a row whose `defer_date` is still
in the future is `parked` (silent). Both exist so the operator's answer is never spent on a
click nothing can act on.

⚠️ **The `needs manager` split assumes `require_manager_on_approve` is on.** That flag is a
top-level vault-cli setting (`pkg/config/config.go:26`), off by default and on for the vaults
this fleet drives; `vault-cli config list` does not expose it, so the round cannot read it and
does not guess at it. Where the flag is off the vault would have accepted the approval, and the
row is escalated instead of carded — a false escalation, never a spent answer. If the flag is
ever turned off, this split must be turned off with it.

`classify` never writes a vault field. `act` writes only what an **answered** operator card
authorises, and only through `vault-cli`: `approve` for an `approve` row, `task set … status
in_progress` for a `decide` row the operator started. Before either, it re-reads the row and drops
the answer when the row has moved since the card was posted (`stale_reason`) — a late answer never
approves or starts a row somebody already resolved. Both are then appended to `to-open.txt`; the
manager's round tail opens them with `/supervisor:open`, since this script holds no open path.

⚠️ **Every operator row gets its own card; the other kinds are routed, not carded.** An `open`
row is opened by the tail under the standing spawn mandate, a `goal` or `drop blocker` row is one
`SendMessage` to the manager that owns it, and `stalled` / `approval card` rows are already carded
elsewhere. Packing them onto one card was the defect this split removes: a single free-text reply
over 19 rows, labelled with a blast radius taken from one row's title.

Python rather than Go: this ships inside the plugin, which has no build step, and it runs beside
the per-round scripts it is called with (`attention-ask.py`, `flagged-rows.py`).

⚠️ **The census decides `blocked`; this script never re-derives it.** The page read only chooses
the ACTION for a blocker the census already named, and follows that blocker's own `blocked_by`
to the end of its chain. A second reader of the blocked predicate would drift from the
classifier (`flagged-drive.md` § the census rule).
"""

import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import urllib.parse
import urllib.request

VAULT_API = "http://localhost:9091"
WRAPPER = "http://127.0.0.1:18090"

HERE = os.path.dirname(os.path.abspath(__file__))

#: The compiled wrapper that carries the ported helpers — `worker-sessions` replaced
#: `scripts/worker-sessions.py` on 2026-12-10. An ABSOLUTE default, never a bare name:
#: a launchd job runs with `PATH=/usr/bin:/bin:/usr/sbin:/sbin`, where a bare
#: `claude-wrapper` does not resolve and the count would fail closed every tick.
#: `CLAUDE_WRAPPER_BIN` is the seam a test (or a host with a non-standard install)
#: overrides — the same convention `fleet-keeper` and `stalled-tab-restart.py` use.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _sibling(name, filename):
    """Load a sibling script by path — these filenames carry a hyphen, so no `import`."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The one `defer_date` parser in this repo. A row deferred to a future instant is `parked`,
# never offered or opened, and the comparison must be an aware datetime — a `[:10]` slice
# surfaces a task deferred to 02:00 at midnight.
defer_date = _sibling("defer_date", "defer-date.py")

# Fetched on every run. `completed` is never fetched (~45k rows, ~30 MB): the census already
# drops a completed blocker, and a chain link that resolves to nothing open ends there.
OPEN_STATUSES = ("in_progress", "next", "backlog", "hold")
# Fetched only when a name is still unresolved after the open statuses (~7k rows).
LAZY_STATUSES = ("aborted",)
CLOSED = ("completed", "aborted")

# The actions, in the order the card lists them. Only `approve` and `open` are ever acted on.
# `needs manager` and `parked` are the two the round never offers: the first has no live
# manager to route an approval to (the vault's own gate would refuse it), the second is not
# due yet — offering either would spend an operator answer on a row nothing can do with.
ACTIONS = ("approve", "needs manager", "open", "parked", "approval card", "stalled",
           "drop blocker", "decide", "goal", "check")
ACTED = ("approve", "open")

WIKILINK = re.compile(r"^\[\[(.*?)(?:\|.*)?\]\]$")


def strip_link(name):
    name = (name or "").strip()
    m = WIKILINK.match(name)
    return m.group(1).strip() if m else name


def normalise_goal_link(link):
    """vault-cli's `normaliseGoalLink` (`pkg/ops/closure_gate.go:536`), ported in its order.

    `[[`/`]]` removed, then everything from `|`, then from `#`, then the last `/` segment — in
    that order. A port rather than a new rule: the subjects this script checks must be the
    subjects the gate checks. A `[[24 Goals/Foo]]` link resolved here as the literal
    `24 Goals/Foo` would match no goal, so the row would read `needs manager` here and be
    approvable there — the same split this read exists to remove.
    """
    name = (link or "").strip()
    if name.startswith("[["):
        name = name[2:]
    if name.endswith("]]"):
        name = name[:-2]
    for sep in ("|", "#"):
        index = name.find(sep)
        if index >= 0:
            name = name[:index]
    index = name.rfind("/")
    if index >= 0:
        name = name[index + 1:]
    return name.strip()


# --------------------------------------------------------------------------- sources


def _get_json(url, timeout=30):
    with urllib.request.urlopen(url, timeout=timeout) as resp:
        return json.load(resp)


class Index:
    """Pages by (vault, title). Fetches open statuses up front and `aborted` only on a miss."""

    def __init__(self, fetch=_get_json, base=VAULT_API):
        self._fetch = fetch
        self._base = base.rstrip("/")
        self._pages = {}
        self._lazy_done = False
        for status in OPEN_STATUSES:
            self._load(f"/api/v1/tasks?status={status}", "task")
        self._load("/api/v1/goals", "goal")

    def _load(self, path, kind):
        data = self._fetch(self._base + path)
        for item in data.get("items", []):
            page = dict(item)
            page["kind"] = kind
            # A task loads before a goal of the same title and is never shadowed by it.
            self._pages.setdefault((page.get("vault", ""), page.get("title", "")), page)

    def get(self, vault, title):
        page = self._pages.get((vault, title))
        if page is None and not self._lazy_done:
            self._lazy_done = True
            for status in LAZY_STATUSES:
                self._load(f"/api/v1/tasks?status={status}", "task")
            page = self._pages.get((vault, title))
        return page

    def frontmatter(self, page):
        """The full frontmatter of one task — the `approved_at` read for an `approve` candidate."""
        pid = page.get("id")
        if not pid:
            return {}
        data = self._fetch(f"{self._base}/api/v1/tasks/{urllib.parse.quote(pid, safe='')}")
        return data.get("frontmatter") or {}


def live_sessions(rows):
    return {r["session_id"] for r in rows if r.get("liveness") == "live" and r.get("session_id")}


def _run_bounded(cmd, timeout=30):
    """`subprocess.run` with a timeout — a hung `vault-cli` must not stall the round."""
    return subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True,
                          text=True, timeout=timeout)


def vault_paths():
    """`{vault name: absolute path}` from `vault-cli config list`; raises when unreadable.

    A plan row carries the vault's NAME, while `manager-for.py --vault` needs its absolute
    path. vault-cli's own config is the single source for that mapping — a sibling guess would
    resolve the wrong tree for a vault it does not know.
    """
    res = _run_bounded(["vault-cli", "--output", "json", "config", "list"])
    if res.returncode != 0:
        raise RuntimeError(f"vault-cli config list exited {res.returncode}")
    try:
        entries = json.loads(res.stdout)
    except ValueError as exc:
        raise RuntimeError(f"vault-cli config list is not JSON: {exc}") from exc
    if not isinstance(entries, list):
        raise RuntimeError("vault-cli config list returned something other than a list")
    return {e["name"]: e["path"] for e in entries if e.get("name") and e.get("path")}


def manager_resolver(paths=None):
    """A `(vault, subject) -> live manager or None` reader, backed by `scripts/manager-for.py`.

    That script is the one vault-cli's own gate runs (`pkg/ops/manager_resolver.go:77`), so the
    round and the gate cannot disagree about who owns a goal.

    ⚠️ **Exit 2 is UNKNOWN, not "no manager".** `manager-for.py`'s contract says so, and the
    point of this read is to keep the operator's answer from being spent on a row the vault will
    refuse: a read that never happened must refuse the plan (`main`'s unreadable-source branch),
    never classify the row `needs manager` — or `approve` — on a guess.

    ⚠️ **`vault_paths()` is read on the first resolution, not up front.** Eager, a failing
    `vault-cli config list` would refuse a round whose rows never needed a manager read at all
    (every `open` / `decide` / `check` row). `paths` is injectable so a fixture needs no config.
    """
    script = os.path.join(HERE, "manager-for.py")
    resolved_paths = paths
    cache = {}

    def resolve(vault, subject):
        nonlocal resolved_paths
        if resolved_paths is None:
            resolved_paths = vault_paths()
        path = resolved_paths.get(vault)
        if not path:
            raise RuntimeError(f"vault {vault!r} is not in vault-cli's config")
        key = (path, subject)
        if key not in cache:
            res = _run_bounded([sys.executable, script, "--goal", subject,
                                "--vault", path, "--json"])
            if res.returncode != 0:
                raise RuntimeError(
                    f"manager-for.py exited {res.returncode} for {subject!r}: {res.stderr.strip()}")
            try:
                cache[key] = (json.loads(res.stdout) or {}).get("manager") or None
            except ValueError as exc:
                raise RuntimeError(f"manager-for.py printed unparseable JSON: {exc}") from exc
        return cache[key]

    return resolve


# --------------------------------------------------------------------------- classification


def _open_blockers(page, index):
    """The page's own `blocked_by` links that do not resolve to a closed page."""
    out = []
    for link in page.get("blocked_by") or []:
        name = strip_link(link)
        if not name:
            continue
        target = index.get(page.get("vault", ""), name)
        # A link that resolves to no page is treated as finished: `completed` pages are never
        # loaded, and keeping such a link would make it the chain's end and hide the real
        # blocker behind it. (A *direct* blocker the census names is different: `chain_ends`
        # keeps it and the card shows it as `check`.) An `aborted` link stays in the chain —
        # the wrapper still reads it as open (`openBlockersOf` drops only `completed`), so it
        # ends the chain as `drop blocker` rather than letting the row it holds look free.
        if target is None or target.get("status") == "completed":
            continue
        out.append(name)
    return out


def chain_ends(vault, name, index, path=()):
    """Follow `blocked_by` from `name` to the rows nothing further blocks.

    Returns (ends, cycles): `ends` names rows with no open blocker of their own; `cycles` holds
    one tuple per loop found. A cycle is named on the card and never acted on.
    """
    if name in path:
        return [], [path[path.index(name):] + (name,)]
    page = index.get(vault, name)
    if page is None or page.get("kind") != "task" or page.get("status") in CLOSED:
        return [name], []
    nxt = _open_blockers(page, index)
    if not nxt:
        return [name], []
    ends, cycles = [], []
    for child in nxt:
        e, c = chain_ends(vault, child, index, path + (name,))
        ends.extend(e)
        cycles.extend(c)
    return ends, cycles


def approval_subjects(page, frontmatter):
    """The subjects vault-cli's approval gate tries, in order: `managed_by`, then `goals:`.

    Mirrors `approvalSubjects` (`pkg/ops/task_approve.go:300`): `managed_by` comes from the
    page's frontmatter (the `?status=` list projection carries none), each `goals:` entry from
    the list item, and an empty list becomes the literal `(no goal)` the gate itself probes.

    ⚠️ **The gate is the source of this list, not this function.** The round must refuse to
    offer an approval the vault will refuse, so the subjects it checks are exactly the subjects
    the gate checks — a second, slightly different list would read as "approved here, refused
    there", which is the defect this whole read removes.
    """
    out = []
    managed_by = frontmatter.get("managed_by")
    if not isinstance(managed_by, str):
        managed_by = page.get("managed_by")
    if isinstance(managed_by, str):
        name = normalise_goal_link(managed_by)
        if name:
            out.append(name)
    goals = page.get("goals") or []
    if isinstance(goals, str):
        goals = [goals]
    for goal in goals:
        name = normalise_goal_link(goal)
        if name:
            out.append(name)
    return out or ["(no goal)"]


def _any_live_manager(page, subjects, manager_of):
    """True when one of `subjects` resolves a live manager — the gate's own first-wins read."""
    vault = page.get("vault", "")
    for subject in subjects:
        if manager_of(vault, subject):
            return True
    return False


def _parked(page, now):
    """The `why` for a row that must not be offered or opened yet, or None.

    Read from the row's own task-list item — `GET /api/v1/tasks?status=<status>` carries
    `defer_date`, so this costs no fetch of its own — and decided by `scripts/defer-date.py`,
    the one date parser in this repo.

    ⚠️ **`invalid` is withheld, not read as due.** `defer-date.py`'s contract says an
    unparseable value is never "available now"; a row whose schedule cannot be read must not be
    offered for approval or opened on the assumption that it was not deferred.
    """
    state, _ = defer_date.defer_state(page.get("defer_date"), now)
    if state == "deferred":
        return f"deferred until {defer_date.display(page.get('defer_date'))}"
    if state == "invalid":
        return f"defer_date {page.get('defer_date')!r} is unreadable — withheld"
    return None


def action_for(page, census_reason, live, frontmatter_of, manager_of=None, now=None):
    """One action per end-of-chain blocker: (action, why), or (None, why) when it is claimed.

    `census_reason` is None for an unflagged blocker — the census lists flagged rows only, so
    `stalled` can only ever be a flagged blocker's action.

    `manager_of` is the live-manager resolver `classify` supplies the way it supplies
    `frontmatter_of`. It is `None` in a unit fixture that does not model the fleet, and then the
    manager read is skipped rather than guessed — a caller with no resolver has not asked for
    the `needs manager` split.
    """
    if page is None:
        return "check", "no open page of that name in vault-api, while the census reads it open"
    if page.get("kind") == "goal":
        return "goal", "a goal page; its own manager drives it"
    status = page.get("status") or ""
    phase = page.get("phase") or ""
    if status == "aborted":
        return "drop blocker", "aborted, so it can never complete; remove the edge (the round never does)"
    if status in ("hold", "backlog", "next"):
        return "decide", f"status {status}; nothing is running it"
    session = page.get("claude_session_id") or ""
    if session and session in live:
        return None, "live"
    if census_reason == "progress-stalled":
        return "stalled", "flagged, opened, and its progress stalled; the wrapper's stall card owns it"
    if phase in ("todo", ""):
        if page.get("flag"):
            return "approval card", "flagged and awaiting approval; approve it on the flagged batch card"
        fm = frontmatter_of(page)
        if fm.get("approved_at") or fm.get("approved_by"):
            return "check", "carries an approval but is still at phase todo"
        # A deferred row is not due yet: neither carding it nor opening it can land, so it is
        # parked before the approval question is even asked.
        parked = _parked(page, now)
        if parked:
            return "parked", parked
        subjects = approval_subjects(page, fm)
        if manager_of is not None and not _any_live_manager(page, subjects, manager_of):
            # The vault refuses `task approve` for this row (`require_manager_on_approve`), so a
            # card offering `approve and open` would spend the operator's answer on nothing.
            return "needs manager", f"no live manager for {subjects[0]}"
        return "approve", "unapproved at phase todo"
    if phase in ("ai_review", "human_review"):
        return "decide", f"phase {phase}; it waits on a review, not a session"
    if phase == "done":
        return "check", "phase done while its status is still open"
    parked = _parked(page, now)
    if parked:
        return "parked", parked
    return "open", f"approved (phase {phase}) with no live session"


def classify(census, index, live, manager_of=None, now=None, slot=None):
    """One plan per census: every end-of-chain blocker, its action, and the rows it frees.

    `manager_of` is `(vault, subject) -> manager or None`, backed in `main` by
    `scripts/manager-for.py`. It raises when the fleet cannot be read, which refuses the whole
    plan — never a `needs manager` classification on a read that did not happen.
    """
    rows = census.get("rows", [])
    reasons = {(r.get("vault"), r.get("name")): r.get("reason") for r in rows}
    census_live = {(r.get("vault"), r.get("name")) for r in rows if r.get("reason") == "not-absent"}

    raw = {}  # (vault, blocker) -> the blocked flagged rows it gates
    for r in rows:
        if r.get("reason") != "blocked":
            continue
        for link in (r.get("waiting_on") or {}).get("blockers") or []:
            b = strip_link(link)
            if b and (r.get("vault"), b) not in census_live:
                raw.setdefault((r.get("vault"), b), set()).add(r.get("name"))

    ends, cycles = {}, []
    for (vault, b), freed in sorted(raw.items()):
        e, c = chain_ends(vault, b, index)
        cycles.extend((vault, loop) for loop in c)
        for name in e:
            ends.setdefault((vault, name), set()).update(freed)

    fm_cache = {}

    def frontmatter_of(page):
        key = (page.get("vault"), page.get("title"))
        if key not in fm_cache:
            fm_cache[key] = index.frontmatter(page)
        return fm_cache[key]

    blockers, claimed = [], 0
    for (vault, name), freed in sorted(ends.items()):
        if (vault, name) in census_live:
            claimed += 1
            continue
        page = index.get(vault, name)
        action, why = action_for(page, reasons.get((vault, name)), live, frontmatter_of,
                                 manager_of, now)
        if action is None:
            claimed += 1
            continue
        own = (page or {}).get("claude_session_id") or ""
        blockers.append({
            "vault": vault,
            "name": name,
            "kind": (page or {}).get("kind", "task"),
            "status": (page or {}).get("status") or "",
            "phase": (page or {}).get("phase") or "",
            "assignee": (page or {}).get("assignee") or "",
            "action": action,
            "why": why,
            "frees": sorted(freed),
            # The freed rows whose own session is live — running, and stuck on this blocker.
            # The card names these first, as the reason to start it.
            "frees_live": sorted(
                f for f in freed
                for s in [((index.get(vault, f) or {}).get("claude_session_id") or "")]
                if s and s in live
            ),
            # Routing targets for the non-operator kinds. `own_manager` is the blocker's own
            # recorded session (a goal's manager); `freed_managers` are the live sessions of the
            # blocked rows it holds — the managers that own the edge a `drop blocker` asks them to
            # remove. Both are filtered to LIVE sessions here, so the step never messages a
            # session it would have to re-verify.
            "own_manager": own if own in live else "",
            "freed_managers": sorted({
                s for f in sorted(freed)
                for s in [((index.get(vault, f) or {}).get("claude_session_id") or "")]
                if s and s in live
            }),
        })
    blockers.sort(key=lambda b: (ACTIONS.index(b["action"]), b["name"]))
    seen, uniq_cycles = set(), []
    for vault, loop in cycles:
        key = (vault, frozenset(loop))
        if key not in seen:
            seen.add(key)
            uniq_cycles.append({"vault": vault, "loop": list(loop)})
    return {
        "blocked_rows": len({n for fr in raw.values() for n in fr}),
        "raw_blockers": len(raw),
        "end_blockers": len(blockers),
        "claimed": claimed,
        "blockers": blockers,
        "cycles": uniq_cycles,
        # The worker count and target read this round (`read_slot`); `row_cards` recommends an
        # option that opens a session only when it shows a free slot.
        "slot": slot,
    }


# --------------------------------------------------------------------------- card

# The two actions that become an operator card, and the option pair each offers. `decide`'s
# second option names the row's own status, so the answer reads as "leave it where it is"
# rather than an abstract "no" — and the operator can tell what they are declining.
OPERATOR_KINDS = ("approve", "decide")


def row_card_options(row):
    """The option pair for one operator row, and which of them is recommended.

    A `decide` row is one of two shapes, and the "leave it" label names whichever field actually
    holds the row: a `hold` / `backlog` / `next` STATUS, or an `ai_review` / `human_review` PHASE
    (whose status is already `in_progress`, so naming the status would read as "leave it running").
    """
    if row["action"] == "approve":
        return ["approve and open", "not now"], "approve and open"
    status = row.get("status") or ""
    phase = row.get("phase") or ""
    label = phase if phase in ("ai_review", "human_review") else (status or phase or "it is")
    return ["start now", f"leave as {label}"], "start now"


def read_slot(run=None):
    """`{"count": int|None, "target": int|"unlimited"|None}` — the live worker count and target.

    Both halves come from the scripts that own them: the target from `worker-target.py` (which
    calls the server's own `resolveMaxConcurrent`), the count from `worker-sessions.py --count`.
    A failed or unparseable read is `None`, never a default — `slot_free` reads `None` as "do not
    recommend", so an unreadable fleet can never be reported as having room.
    """
    run = run or _run_bounded

    def one_command(argv):
        try:
            res = run(argv)
        except Exception:  # noqa: BLE001 — a hung or missing script is an unknown read
            return None
        out = (res.stdout or "").strip()
        if res.returncode != 0 or not out:
            return None
        if out == "unlimited":
            return out
        try:
            return int(out)
        except ValueError:
            return None

    def one(script, *args):
        return one_command([sys.executable, os.path.join(HERE, script), *args])

    count = one_command([CLAUDE_WRAPPER, "worker-sessions", "--count"])
    return {"count": count if isinstance(count, int) else None, "target": one("worker-target.py")}


def slot_free(slot):
    """True only when a live count is under a known target. Any unknown half is False."""
    slot = slot or {}
    count, target = slot.get("count"), slot.get("target")
    if not isinstance(count, int):
        return False
    if target == "unlimited":
        return True
    return isinstance(target, int) and count < target


def _slot_line(slot, recommended):
    slot = slot or {}
    count, target = slot.get("count"), slot.get("target")
    if not isinstance(count, int) or target is None:
        return "The worker count or target could not be read, so nothing is recommended."
    if slot_free(slot):
        return f"A session slot is free ({count} of {target} workers), so `{recommended}` is recommended."
    return f"No session slot is free ({count} of {target} workers), so nothing is recommended."


def freed_label(row, name):
    """Why freeing `name` matters: it is running and stuck, or flagged and waiting to start.

    Every freed row is operator-flagged by construction — `classify` builds `frees` from census
    rows only, and the census lists flagged rows only — so the state that separates them is
    whether the row's own session is live.
    """
    if name in (row.get("frees_live") or ()):
        return f"{name} (running, cannot continue without it)"
    return f"{name} (flagged, waiting)"


def row_card_payload(row, slot=None):
    """One row's card body: what starting it frees, what it is, and what each option does.

    The FIRST line is the causal fact — starting this row is what frees the flagged rows waiting
    on it — because that is the consequence the operator is deciding about. The row's own state
    (its status, or why it waits) is the second clause, never the headline: a card leading with
    "status next; scheduling it is yours" tells the operator how to schedule, not why it matters.
    """
    options, recommended = row_card_options(row)
    n = len(row["frees"])
    live = set(row.get("frees_live") or ())
    ordered = sorted(row["frees"], key=lambda f: (f not in live, f))
    freed = ", ".join(freed_label(row, f) for f in ordered[:3]) + (f" +{n - 3} more" if n > 3 else "")
    counted = f"{n} row{'' if n == 1 else 's'}"
    effect = "approves it and opens it" if row["action"] == "approve" else "sets it in_progress and opens it"
    return (
        f"Start {row['name']} to unblock {counted}" + (f": {freed}." if freed else ".") + "\n"
        f"`{recommended}` {effect} — {row['why']}."
        + f"\n`{options[1]}` leaves the row and its {counted} as they are."
        + f"\n{_slot_line(slot, recommended)}"
    )


def row_card_key(row):
    """One dedup key per row, so the same row's card is never re-posted while it is open.

    Keyed on the row and its action, never on the whole set: a second round over the same
    set must not re-ask a row whose card is still open, and must not suppress a row whose
    card was answered.
    """
    raw = f"{row['vault']}|{row['name']}|{row['action']}"
    return "flagged-row-card:" + hashlib.sha256(raw.encode()).hexdigest()[:16]


def row_cards(plan):
    """The operator cards this plan posts — one per `approve` / `decide` row, ranked.

    Ranked rows-freed-first then by name. The page projection vault-api serves carries no
    creation date, so name is the stable tiebreak where the Design says "then age"; a row's
    age cannot be read without a second per-row fetch, which this ranking does not spend.
    """
    rows = [b for b in plan["blockers"] if b["action"] in OPERATOR_KINDS]
    rows.sort(key=lambda b: (-len(b["frees"]), b["name"]))
    slot = plan.get("slot")
    # Both options open a session, so neither is recommended unless a slot is known to be free.
    room = slot_free(slot)
    out = []
    for b in rows:
        options, recommended = row_card_options(b)
        recommended = recommended if room else ""
        out.append({
            "vault": b["vault"],
            "name": b["name"],
            "action": b["action"],
            # `status` and `phase` are carried so the stored one-row plan is self-describing:
            # `act` re-derives both the `decide` option label and the staleness comparison from
            # this record alone, without a second fetch.
            "status": b.get("status") or "",
            "phase": b.get("phase") or "",
            "options": options,
            "recommend": recommended,
            "payload": row_card_payload(b, slot),
            "frees": b["frees"],
            "dedup_key": row_card_key(b),
            # The liveness ref names the blocked row's own session, so the board can tell the
            # operator which live worker this answer unblocks. Empty when nothing is live.
            "liveness_ref": f"owner:{b['freed_managers'][0]}" if b["freed_managers"] else "",
            # ⚠️ The card is ABOUT the task row, which is not the session that raised it —
            # the fleet manager owns no task, so the board's render-time join resolves the
            # manager and never this row. The subject is the only thing that names it.
            # kind:vault:name, and the store resolves the path and checks it exists.
            "subject_page": f"task:{b['vault']}:{b['name']}" if b.get("vault") else "",
        })
    return out


def routing(plan):
    """What the round does with every non-operator row.

    `open` rows carry no card — the round tail opens them under the standing spawn mandate.
    `message` rows are one `SendMessage` each, to the managers that own them. `fallback` rows
    are `goal` / `drop blocker` rows with no live manager, plus every `needs manager` row — a
    task whose own goal resolves no live manager, so there is nobody to message: they are
    **escalated to the Fleet Manager**, never carded for the operator, because there is no
    answer the operator could give that this step can act on (the vault refuses the approval).
    `silent` rows are already carded elsewhere, or not due yet (`parked`). `render_only` rows
    are reported in the render and carded only after a second unresolved round.
    """
    out = {"open": [], "message": [], "fallback": [], "silent": [], "render_only": []}
    for b in plan["blockers"]:
        action = b["action"]
        if action in OPERATOR_KINDS:
            # Carded one-per-row by step 4 — never routed, and never a `check` row.
            continue
        if action == "open":
            out["open"].append({"vault": b["vault"], "name": b["name"]})
        elif action in ("goal", "drop blocker"):
            targets = [b["own_manager"]] if action == "goal" else list(b["freed_managers"])
            targets = sorted({t for t in targets if t})
            row = {"vault": b["vault"], "name": b["name"], "action": action,
                   "why": b["why"], "frees": b["frees"]}
            if targets:
                out["message"].append(dict(row, to=targets))
            else:
                out["fallback"].append(row)
        elif action == "needs manager":
            # No live manager resolved for ANY of its subjects, so there is nobody to message.
            out["fallback"].append({"vault": b["vault"], "name": b["name"], "action": action,
                                    "why": b["why"], "frees": b["frees"]})
        elif action in ("stalled", "approval card", "parked"):
            out["silent"].append({"vault": b["vault"], "name": b["name"], "action": action})
        else:  # check
            out["render_only"].append({"vault": b["vault"], "name": b["name"], "why": b["why"]})
    return out


def check_lines(plan):
    """One `vault|name|why` line per `check` row, for the step's second-round marker loop.

    `|`-separated and read with `IFS='|'`, never space-separated: a task name routinely contains
    spaces, and a `for x in $(...)` loop would tear it into fragments and then key the marker file
    on a fragment — marking one row and carding another.
    """
    return [f"{b['vault']}|{b['name']}|{b['why']}" for b in routing(plan)["render_only"]]


def render_lines(plan):
    """The round's own `flagged drive:` line, plus every row it did not card.

    One line for the whole set — the operator gets a pointer, never a notification per row.
    """
    r = routing(plan)
    lines = [
        f"flagged drive: {len(row_cards(plan))} operator card(s), {len(r['open'])} open request(s), "
        f"{len(r['message'])} message(s), {len(r['fallback'])} fallback card(s), "
        f"{len(r['render_only'])} check row(s)"
    ]
    for b in r["render_only"]:
        lines.append(f"  check: {b['name']} — {b['why']}")
    for b in r["fallback"]:
        lines.append(f"  no manager: {b['name']} — {b['action']}, escalate to the Fleet Manager")
    for b in plan["blockers"]:
        if b["action"] == "parked":
            lines.append(f"  parked: {b['name']} — {b['why']}")
    for c in plan["cycles"]:
        lines.append(f"  cycle, no action: {' -> '.join(c['loop'])}")
    return lines


# --------------------------------------------------------------------------- answer

YES = re.compile(r"^\s*(y|yes|ok|all|go|approve( all)?)\s*[.!]?\s*$", re.I)
# `attention-ask.py poll` prints `ANSWERED: <kind>: <value>` (`describe_answer`), so the text a
# caller passes carries the kind as a prefix; it is stripped before matching.
KIND = re.compile(r"^\s*(text|option|options|skip)\s*:\s*", re.I)
NEGATION = re.compile(r"\b(no|not|none|nothing|don'?t|skip|cancel)\b", re.I)
NUMBER = re.compile(r"(?<![\w-])(\d{1,3})(?![\w-])")


def interpret(plan, answer):
    """Read an answer against the plan its card was posted from.

    Returns (verdict, rows): `rows` holds the confirmed `approve` and `open` rows — never any other
    action. `verdict` is `confirmed` (rows non-empty), `declined` (a `skip` answer, or an answer
    whose words outside the named rows carry a negation) or `unmatched` (nothing recognised).

    A **row card** (`plan["row_card"]`) is read by its option pair instead: the answer is the
    option label the operator clicked, so a `decide` row's `start now` and a `approve` row's
    `approve and open` are the same read, and its "no" option is the exact label the card
    offered rather than a generic negation.
    """
    text = answer or ""
    m = KIND.match(text)
    if m:
        if m.group(1).lower() == "skip":
            return "declined", []
        text = text[m.end():]
    if text.strip().lower() == "skip":
        return "declined", []
    if not text.strip():
        return "unmatched", []
    if plan.get("row_card"):
        return _interpret_row_card(plan["blockers"][0], text)
    acted = [(i, b) for i, b in enumerate(plan["blockers"], 1) if b["action"] in ACTED]
    if not acted:
        # Nothing on this card can be acted on, so any answer is an acknowledgement. Reading it
        # as `unmatched` would delete the card and re-post the same set every round.
        return "declined", []
    if YES.match(text):
        rows = [b for _, b in acted]
        return ("confirmed" if rows else "unmatched"), _rows(rows)
    # Every row's name is removed before the negation and number reads, longest first, so a
    # row named "Do not merge drafts" is neither a negation nor a source of card numbers, and
    # a short name inside a longer one is not confirmed by it.
    rest, named = text.lower(), set()
    by_len = sorted(enumerate(plan["blockers"], 1), key=lambda ib: -len(ib[1]["name"]))
    for i, b in by_len:
        pat = re.compile(r"(?<!\w)" + re.escape(b["name"].lower()) + r"(?!\w)")
        if pat.search(rest):
            named.add(i)
            rest = pat.sub(" ", rest)
    if NEGATION.search(rest):
        return "declined", []
    numbers = {int(n) for n in NUMBER.findall(rest)}
    rows = [b for i, b in acted if i in named or i in numbers]
    return ("confirmed" if rows else "unmatched"), _rows(rows)


def _interpret_row_card(row, text):
    """One row card's answer: the option the operator picked, or the row's own name.

    The option labels are matched before anything else, so `not now` declines and `start now`
    confirms without either being read as a negation or a bare affirmative. A free-text answer
    still works — a plain `y` confirms, a negation declines, and the row's name confirms — so
    the card does not require a click to be answerable.
    """
    options, _ = row_card_options(row)
    norm = " ".join(text.split()).lower().rstrip(".!")
    if norm == options[0].lower():
        return "confirmed", _rows([row])
    if norm == options[1].lower():
        return "declined", []
    if YES.match(text):
        return "confirmed", _rows([row])
    if NEGATION.search(text):
        return "declined", []
    if row["name"].lower() in norm:
        return "confirmed", _rows([row])
    return "unmatched", []


def _rows(blockers):
    """The confirmed rows, carrying the snapshot fields `stale_reason` compares against.

    `status` and `phase` are the row's state AT POST TIME; dropping them here would make every
    row look changed the moment it is answered, because `stale_reason` would compare a missing
    value against the live page.
    """
    return [{"vault": b["vault"], "name": b["name"], "action": b["action"],
             "assignee": b.get("assignee", ""), "status": b.get("status") or "",
             "phase": b.get("phase") or ""} for b in blockers]


def confirm(plan, answer):
    """The rows an answer confirms (see `interpret`)."""
    return interpret(plan, answer)[1]


# --------------------------------------------------------------------------- act

ANSWER_TAIL = re.compile(r"^(ANSWERED_BY|ANSWERED_CLIENT|ANSWERED_AT):")


def parse_poll(out):
    """`attention-ask.py poll` output → (state, answer). State is the first line's token."""
    lines = (out or "").splitlines()
    if not lines:
        return "unreadable", ""
    head = lines[0]
    if head.startswith("ANSWERED:"):
        body = [head[len("ANSWERED:"):].strip()]
        for line in lines[1:]:
            if ANSWER_TAIL.match(line):
                break
            body.append(line)
        return "answered", "\n".join(body).strip()
    token = head.split(":", 1)[0].strip()
    if token in ("DECLINED", "HIDDEN"):
        return "declined", ""
    if token == "FAILED" and "no such item" in head:
        return "gone", ""
    return "open", ""


def _run(cmd):
    import subprocess
    return subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True)


def stale_reason(row, page, live):
    """Why an answered row must NOT be acted on, or "" when it is still the row the card asked about.

    The card was posted from a snapshot; a manager (or the operator, elsewhere) can resolve the
    row before the answer is read. Applying a late answer would approve a row somebody already
    approved, or open one already running — so the row is re-read and the answer is dropped when
    the state it asked about is gone.

    ⚠️ **Liveness, not the mere presence of a session id.** `action_for` only calls a row claimed
    when its recorded session is in `live`; a row carrying a DEAD session id is still a legitimate
    `approve` / `decide` candidate. Testing `claude_session_id` for truthiness here would make
    every such row permanently unanswerable — measured at ~23% of rows by this repo's own figures.

    `page is None` counts as changed: a row vault-api can no longer resolve open is not the row
    the card named.
    """
    if page is None:
        return "the row no longer resolves open"
    session = page.get("claude_session_id") or ""
    if session and session in live:
        return "it now has a live session"
    if row["action"] == "approve":
        if page.get("flag"):
            return "it is now flagged, so the flagged batch card owns its approval"
        # ⚠️ No `approved_at` read here, deliberately. The `?status=` list projection this reader
        # uses carries no `approved_at` / `approved_by` — `classify` has to fetch those separately
        # through `Index.frontmatter` — so a branch on them would never fire. It is also
        # unnecessary: `vault-cli task approve` moves the row `todo → planning` in the same write,
        # so the phase comparison below is the guard that catches an approval made since the card.
        if (page.get("phase") or "") != (row.get("phase") or ""):
            return f"its phase is now {page.get('phase') or '(none)'}"
        return ""
    if row["action"] == "decide":
        # A `decide` row is a scheduling call over a `hold`/`backlog`/`next` status OR a row
        # parked at `ai_review`/`human_review`. Both are live states for this action, so the test
        # is "did either field move", never "is the status one of three values".
        if (page.get("status") or "") != (row.get("status") or ""):
            return f"its status is now {page.get('status') or '(none)'}"
        if (page.get("phase") or "") != (row.get("phase") or ""):
            return f"its phase is now {page.get('phase') or '(none)'}"
        return ""
    return ""


def _vault_reader():
    """A `(vault, name) -> page` reader backed by vault-api, built once per `act` run."""
    index = Index()

    def read(vault, name):
        return index.get(vault, name)
    return read


def _live_reader():
    """The set of live session ids, read once per `act` run.

    An unreadable liveness endpoint returns an empty set, which makes `stale_reason` fall back to
    the phase/status comparison alone — never to "everything is stale", which would drop every
    answer on a probe outage.
    """
    try:
        return live_sessions(_get_json(WRAPPER.rstrip("/") + "/api/1.0/liveness"))
    except Exception:  # noqa: BLE001 — see the docstring
        return set()


def act(state_dir, attention_ask, run=_run, out=sys.stdout, read_row=None, live_of=None):
    """Act once on every stored card that has an answer. Returns the number of cards acted on.

    Per card `<stem>.item` with no `<stem>.acted`: poll it; on an answer, re-read the row and
    drop the answer when the row has moved since the card was posted (SC3); otherwise interpret
    it against `<stem>.plan.json`, approve or start the confirmed row, append it to
    `to-open.txt`, and write `.acted`. An unmatched answer removes the stored card instead, so
    the next post asks again.
    """
    import glob
    import os
    reader = read_row or _vault_reader()
    live = live_of() if live_of else _live_reader()
    done = 0
    for item in sorted(glob.glob(os.path.join(state_dir, "*.item"))):
        stem = item[: -len(".item")]
        if os.path.exists(stem + ".acted"):
            continue
        with open(item, encoding="utf-8") as fh:
            item_id = fh.read().strip()
        short = item_id[:8]
        res = run(["python3", attention_ask, "poll", item_id])
        state, answer = parse_poll(res.stdout)
        if state in ("declined", "gone"):
            with open(stem + ".acted", "w", encoding="utf-8") as fh:
                fh.write(state + "\n")
            print(f"flagged drive: card {short} {state} — nothing acted, the set is not re-asked", file=out)
            done += 1
            continue
        if state != "answered":
            continue
        try:
            with open(stem + ".plan.json", encoding="utf-8") as fh:
                plan = json.load(fh)
        except (OSError, ValueError):
            print(f"flagged drive: card {short} answered but its plan is unreadable — nothing acted", file=out)
            continue
        verdict, rows = interpret(plan, answer)
        flat = " ".join(answer.split())
        if verdict == "unmatched":
            for suffix in (".item", ".plan.json"):
                try:
                    os.remove(stem + suffix)
                except OSError:
                    pass
            print(f'flagged drive: card {short} answered "{flat}" — matched no row; the card will be asked again', file=out)
            done += 1
            continue
        approved = started = handed = 0
        retry = False
        for row in rows:
            try:
                page = reader(row["vault"], row["name"])
            except Exception as err:  # noqa: BLE001 — an unreadable row must not be written blind
                print(
                    f"flagged drive: card {short} answered but the row could not be re-read "
                    f"({err}) — nothing acted, the card stays for a retry",
                    file=out,
                )
                retry = True
                break
            why_stale = stale_reason(row, page, live)
            if why_stale:
                # SC3: the row moved after the card was posted, so this answer is about a state
                # that no longer exists. Record it as acted so it is not re-asked, and say why.
                with open(stem + ".acted", "w", encoding="utf-8") as fh:
                    fh.write("stale\n")
                print(
                    f"flagged drive: card {short} answered but {row['name']} changed since it was "
                    f"posted — {why_stale}; nothing written",
                    file=out,
                )
                done += 1
                break
            if row["action"] == "approve":
                # No `--assignee`: without it vault-cli keeps the task's CURRENT assignee and
                # falls back to the current user only when there is none; passing the value the
                # plan read at post time would undo a reassignment made since.
                cmd = ["vault-cli", "--vault", row["vault"], "task", "approve", row["name"], "--by", "operator"]
                if run(cmd).returncode != 0:
                    print(f"flagged drive: approve failed: {row['name']} — not handed to the tail", file=out)
                    continue
                approved += 1
            elif row["action"] == "decide":
                # `start now` on a `hold` / `backlog` / `next` row: the operator has answered, so
                # promoting it to `in_progress` is the scheduling call the row was waiting on.
                # Only then is it handed to the tail — a row the set failed on stays where it was.
                cmd = ["vault-cli", "--vault", row["vault"], "task", "set", row["name"],
                       "status", "in_progress"]
                if run(cmd).returncode != 0:
                    print(f"flagged drive: start failed: {row['name']} — not handed to the tail", file=out)
                    continue
                started += 1
            with open(os.path.join(state_dir, "to-open.txt"), "a", encoding="utf-8") as fh:
                fh.write(f"{row['vault']}|{row['name']}\n")
            handed += 1
        if retry:
            # The row could not be re-read, so nothing was written and `.acted` stays absent —
            # the next round polls this card again rather than losing the answer.
            continue
        if os.path.exists(stem + ".acted"):
            # The stale branch above already recorded this card and printed its own line.
            continue
        with open(stem + ".acted", "w", encoding="utf-8") as fh:
            fh.write(verdict + "\n")
        if verdict == "declined":
            print(f'flagged drive: card {short} answered "{flat}" — declined, nothing acted', file=out)
        else:
            print(
                f"flagged drive: card {short} answered — approved {approved}, started {started}, "
                f"handed {handed} row(s) to the tail to open",
                file=out,
            )
        done += 1
    return done


# --------------------------------------------------------------------------- cli


def main(argv=None):
    p = argparse.ArgumentParser(description="The fleet round's blocker card.")
    sub = p.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("classify")
    c.add_argument("--census", required=True)
    c.add_argument("--out", required=True)
    c.add_argument("--vault-api", default=VAULT_API)
    c.add_argument("--wrapper", default=WRAPPER)
    k = sub.add_parser("card")
    k.add_argument("--plan", required=True)
    k.add_argument("--part", choices=("rowcards", "routing", "render", "checks"), required=True)
    a = sub.add_parser("act")
    a.add_argument("--state-dir", required=True)
    a.add_argument("--attention-ask", required=True)
    f = sub.add_parser("confirm")
    f.add_argument("--plan", required=True)
    f.add_argument("--answer", required=True)
    args = p.parse_args(argv)

    if args.cmd == "classify":
        with open(args.census, encoding="utf-8") as fh:
            census = json.load(fh)
        try:
            index = Index(base=args.vault_api)
            live = live_sessions(_get_json(args.wrapper.rstrip("/") + "/api/1.0/liveness"))
            plan = classify(census, index, live, manager_of=manager_resolver(), slot=read_slot())
        except Exception as err:  # noqa: BLE001 — any unreadable source refuses the card
            print(f"flagged drive: page, liveness or manager read failed ({err}) — no card")
            return 3
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump(plan, fh, indent=1)
        print(
            f"flagged drive: {plan['blocked_rows']} blocked row(s), {plan['raw_blockers']} unclaimed "
            f"blocker(s), {plan['end_blockers']} end-of-chain blocker(s), {len(plan['cycles'])} cycle(s)"
        )
        return 0

    if args.cmd == "act":
        act(args.state_dir, args.attention_ask)
        return 0
    with open(args.plan, encoding="utf-8") as fh:
        plan = json.load(fh)
    if args.cmd == "card":
        if args.part == "rowcards":
            for c in row_cards(plan):
                print(json.dumps(c))
        elif args.part == "routing":
            print(json.dumps(routing(plan)))
        elif args.part == "checks":
            print("\n".join(check_lines(plan)))
        else:
            print("\n".join(render_lines(plan)))
        return 0
    for row in confirm(plan, args.answer):
        print(f"{row['vault']}|{row['action']}|{row['name']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
