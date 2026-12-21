#!/usr/bin/env python3
"""The fleet round's keeper census: every live session has exactly one keeper.

**Rule source: `docs/session-tiers.md` § Keep-alive** (the chain table, § Owner, § Adopt or
close) — this file implements it and never restates it. The block, the exit codes and the
card's contract are `commands/steps/readings.md` § The keeper-census reading; read both
before changing a rule here.

  exit 0   clean — the count line is the last line
  exit 1   at least one row is unkept or double-kept — each red row is named on its line
  exit 2   the registry or the vault could not be read — a refusal, never a clean fleet

⚠️ The fleet round's own liveness is not re-read: the census is *run by* the round, so a
stopped round runs no census.
⚠️ A page whose session is not live is `not-live`, never red — that is
the worker keep-alive's population.
"""

from __future__ import annotations

import argparse
import datetime
import glob
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


#: `scripts/owner.py` — the one place ownership is decided (see `owner()` below).
OWNER = _load("owner", "owner.py")

#: `claude-wrapper goals-declaration` is the one home for the `goals:` declaration, with five
#: live shapes and YAML's `''` escape undone. A local extractor here would be the fourth
#: copy, and its failure direction is a silent drop — a name that matches no page reads as
#: "this worker has no goal", which the census reports green.
class _GoGoalsDeclaration:
    """The shared `goals:` reader, delegating to `claude-wrapper goals-declaration`."""

    def goal_names(self, front):
        return self.goal_names_batch([front])[0]

    def goal_names_batch(self, fronts):
        """`[[goal, ...], ...]` for a list of frontmatter blocks, via one `--batch` call.

        ⚠️ Refuses (raises ValueError → exit 2) on a non-zero exit, spawn failure, unreadable
        output or a short answer: an empty goal list per page reads as "no worker declares a
        goal" and reports a green census naming the wrong keeper.
        """
        if not fronts:
            return []
        payload = "".join(json.dumps({"frontmatter": front or ""}) + "\n" for front in fronts)
        try:
            proc = subprocess.run(
                [CLAUDE_WRAPPER, "goals-declaration", "--batch"],
                input=payload, capture_output=True, text=True, timeout=120)
        except (OSError, subprocess.SubprocessError) as exc:
            raise ValueError(f"claude-wrapper goals-declaration --batch failed: {exc!r}")
        if proc.returncode != 0:
            raise ValueError(
                f"claude-wrapper goals-declaration --batch exited {proc.returncode}")
        try:
            lines = [json.loads(line) for line in (proc.stdout or "").splitlines() if line.strip()]
        except ValueError as exc:
            raise ValueError(
                f"claude-wrapper goals-declaration --batch output unreadable: {exc!r}")
        if len(lines) < len(fronts):
            raise ValueError(
                f"claude-wrapper goals-declaration --batch answered {len(lines)} of {len(fronts)}")
        out = []
        for index in range(len(fronts)):
            entry = lines[index] if isinstance(lines[index], dict) else {}
            out.append([str(name) for name in (entry.get("goals") or [])])
        return out


GOALS = _GoGoalsDeclaration()

SESSION_LIVENESS = os.path.join(HERE, "liveness-oracle.py")


def _attention_ask_bin():
    """The attention-ask client: $ATTENTION_ASK_BIN, PATH, then ~/.local/bin."""
    override = os.environ.get("ATTENTION_ASK_BIN", "").strip()
    if override:
        return override
    return shutil.which("attention-ask") or os.path.expanduser(
        "~/.local/bin/attention-ask"
    )


ATTENTION_ASK = _attention_ask_bin()

#: Where a keeper leg is declared: every `commands/steps/keepalive*.md`. Globbing is the point —
#: a leg added in a new step file is picked up without editing this list. The round's keep-alive
#: acting leg was RETIRED in v0.367.0 (`0bfff171`) and the wrapper's keeper is now the sole
#: keep-alive authority, so no round actor is listed here; the glob may legitimately be empty.
LEG_FILES = sorted(glob.glob(os.path.join(REPO, "commands", "steps", "keepalive*.md")))

#: The branch token may be bare (`--branch topic`) or quoted (`"--branch", "topic"`).
#: ⚠️ The WORKER leg is deliberately absent: it is compiled into the daemon
#: (`pkg/worker_keepalive_decider.go`, wired in `main_keepalive.go`), so it cannot
#: be missing from a leg file the way a script invocation can. It is reported
#: True unconditionally below.
LEG_PATTERNS = {
    "topic": re.compile(r"--branch[\"',\s]{0,12}topic"),
    "goal": re.compile(r"--branch[\"',\s]{0,12}goal"),
}

#: Every leg the census reports on, including the compiled one.
LEG_NAMES = ("topic", "goal", "worker")

#: Newest naming first; the satellite vaults still carry the pre-2026-09-13 layer names.
TOPIC_DIRS = ("23 Topics", "22 Topics")
GOAL_DIRS = ("24 Goals", "23 Goals")
TASK_DIRS = ("25 Tasks", "24 Tasks")

TERMINAL = {"completed", "aborted"}

_DEFAULT_STATE_DIR = os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "keeper-census",
))
STATE_DIR = os.path.expanduser(
    os.environ.get("KEEPER_CENSUS_DIR") or _DEFAULT_STATE_DIR
)
EPISODES = os.path.join(STATE_DIR, "episodes.json")


def _legacy_episodes():
    """Pre-move episodes file, read as a fallback only while the default moved
    dir is in use (tests and an explicit KEEPER_CENSUS_DIR have no legacy twin)."""
    if os.environ.get("KEEPER_CENSUS_DIR") or STATE_DIR != _DEFAULT_STATE_DIR:
        return None
    return os.path.expanduser("~/.claude/state/keeper-census/episodes.json")

#: Not `$CLAUDE_CODE_SESSION_ID`: unset by hand and in a sub-agent, where `attention-ask.py`
#: Not `$CLAUDE_CODE_SESSION_ID`: unset by hand and in a sub-agent, where `attention-ask`
#: REFUSES the post (the trap `fleet-keeper` documents).
PRODUCER_ID = "keeper-census"

#: The `claude-wrapper` binary — the Go `fleet-keeper` subcommand is the one home for
#: the fleet manager's registration read. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper")


def _fleet_session():
    """The newest registered fleet manager's session id, or None — `fleet-keeper
    --fleet-session`."""
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "fleet-keeper", "--fleet-session"],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        return None
    sid = (proc.stdout or "").strip()
    return sid or None

#: The wrapper's flagged tick decides what it opens with these two, and this module asks the
#: same two rather than restating either: `claude-wrapper flagged-eligible` (the Go home of
#: `flagged-rows.py`'s `eligible()`, the consumer's gate) and `flag_provenance.py`'s
#: `flag_admits()` (the one rule for whether a SET flag opens anything). A second copy of
#: either drifts the moment the tick's own gate changes.
class FlaggedEligibleUnavailable(Exception):
    """The Go `flagged-eligible` gate could not be read — cannot tell, never ineligible."""


class _GoFlaggedEligible:
    """`flagged-rows.py`'s `eligible()` — the consumer's gate — via `claude-wrapper
    flagged-eligible`. Returns a reason string when ineligible, `None` when eligible.

    ⚠️ **A failed read is NOT "ineligible".** A spawn failure, a non-zero exit or an
    unreadable answer raises `FlaggedEligibleUnavailable`, which the caller reports as
    cannot-tell — folding it into an ineligible reason turned a broken read into a red
    census row (exit 1) instead of the documented exit-2 refusal.
    """

    def eligible(self, block, kind, now):
        instant = now.isoformat() if hasattr(now, "isoformat") else str(now)
        request = json.dumps({"block": block or "", "kind": kind, "now": instant}) + "\n"
        try:
            proc = subprocess.run(
                [CLAUDE_WRAPPER, "flagged-eligible", "--batch"],
                input=request, capture_output=True, text=True, timeout=20)
        except (OSError, subprocess.SubprocessError) as exc:
            raise FlaggedEligibleUnavailable(
                f"claude-wrapper flagged-eligible --batch could not run: {exc!r}") from exc
        if proc.returncode != 0:
            raise FlaggedEligibleUnavailable(
                f"claude-wrapper flagged-eligible --batch exited {proc.returncode}")
        try:
            result = json.loads((proc.stdout or "").splitlines()[0])
        except (ValueError, IndexError) as exc:
            raise FlaggedEligibleUnavailable(
                f"claude-wrapper flagged-eligible --batch output unreadable: {exc!r}") from exc
        if not isinstance(result, dict):
            raise FlaggedEligibleUnavailable(
                "claude-wrapper flagged-eligible --batch answered a non-object")
        reason = result.get("reason") or ""
        return None if reason == "" else reason


class _GoFlagProvenance:
    """`claude-wrapper flag-provenance --batch` — the Go home of the deleted leaf-port module.

    The one call this script makes is `flag_admits(block, "goal")`: the page's
    frontmatter block judged as a goal row, answering whether a SET flag admits it.
    """

    def flag_admits(self, block, kind="task"):
        request = json.dumps({"block": block or "", "kind": kind}) + "\n"
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "flag-provenance", "--batch"],
            input=request, capture_output=True, text=True, timeout=20)
        if proc.returncode != 0:
            detail = (proc.stderr or proc.stdout or "").strip().splitlines()
            raise RuntimeError("flag-provenance --batch: %s" % (
                detail[-1] if detail else "exit %d" % proc.returncode))
        lines = [line for line in (proc.stdout or "").splitlines() if line.strip()]
        return bool(json.loads(lines[0]).get("admits", False))


FLAGGED = _GoFlaggedEligible()
FLAG = _GoFlagProvenance()

PROBE_TIMEOUT = 30  # seconds; a hung probe must not wedge the round

# page reads

def _read(path):
    try:
        with open(path, encoding="utf-8") as fh:
            return fh.read()
    except OSError:
        return ""


def frontmatter(text):
    """The frontmatter block, or "" — a page with none carries no session id either."""
    m = re.match(r"---\r?\n(.*?)\r?\n---", text, re.S)
    return m.group(1) if m else ""


#: YAML's spellings of "nothing". Read as a literal, `null` joins every such page into one row.
NULLS = {"", "~", "null", "none", "nil"}


def scalar(fm, key):
    # `[ \t]*`, never `\s*`: `\s` eats the newline, so an empty key captured the NEXT key.
    m = re.search(rf"^{key}:[ \t]*(.*)$", fm, re.M)
    if not m:
        return ""
    value = m.group(1).strip().strip('"').strip("'")
    return "" if value.lower() in NULLS else value


def links(fm, key):
    """Wikilink targets of a list key. `goals:` goes through `GOALS.goal_names` instead."""
    m = re.search(rf"^{key}:[ \t]*(.*(?:\n[ \t-].*)*)", fm, re.M)
    return re.findall(r"\[\[([^\]|#]+)", m.group(1)) if m else []


def section_links(text, heading):
    """The wikilinks of a `## <heading>` bullet list — the topic page's declared goals.

    The section ends at the next H1 **or H2**, or at EOF: a topic page carries `# Split`
    sections after `## Goals`, and a `## Goals` that ends the file still declares.
    """
    m = re.search(rf"^## {re.escape(heading)}$(.*?)(?=^#{{1,2}} |\Z)", text, re.M | re.S)
    return re.findall(r"^[ \t]*[-*][ \t]+\[\[([^\]|#]+)", m.group(1), re.M) if m else []


def page_dirs(vault):
    """The page directories that exist under `vault` — the census's own layout probe."""
    return [os.path.join(vault, name)
            for name in TOPIC_DIRS + GOAL_DIRS + TASK_DIRS
            if os.path.isdir(os.path.join(vault, name))]


def session_ids(fm):
    """Every session id the page records — `claude_session_id` plus `metrics_sessions[].session_id`
    (the field set `claude-wrapper session-ids` owns). 26 task pages on `private-personal` record
    only the latter, one of them live — reading one field reported it as a false red.

    ⚠️ This is the JOIN (which live session is this page?), never an ownership read: ownership
    is `OWNER.verdict_of`, and the manager a goal or topic page records is
    `OWNER.page_session_id`. Do not let a second ownership decision grow here.
    """
    ids = set()
    primary = scalar(fm, "claude_session_id")
    if primary:
        ids.add(primary)
    in_block = False
    for line in fm.splitlines():
        if line and not line[0].isspace():
            in_block = line.partition(":")[0].strip() == "metrics_sessions"
            continue
        if not in_block:
            continue
        key, sep, value = line.strip().lstrip("- ").partition(":")
        if sep and key.strip() == "session_id":
            value = value.strip().strip("'\"")
            if value and value.lower() not in NULLS:
                ids.add(value)
    return ids


def scan(vault):
    """Every non-terminal page, its session ids, and the topic→goal edges.

    Returns `(pages, by_session, by_name, goal_topics)`. `by_name` indexes **every**
    non-terminal page ("no such page" must not read like "a page with no session id");
    `by_session` indexes only pages that record one.
    """
    pages, by_session, by_name = [], {}, {}
    goal_topics = {}

    for kind, dirnames in (("topic", TOPIC_DIRS), ("goal", GOAL_DIRS), ("task", TASK_DIRS)):
        for dirname in dirnames:
            directory = os.path.join(vault, dirname)
            if not os.path.isdir(directory):
                continue
            for filename in sorted(os.listdir(directory)):
                if not filename.endswith(".md"):
                    continue
                text = _read(os.path.join(directory, filename))
                fm = frontmatter(text)
                if scalar(fm, "status") in TERMINAL:
                    continue
                ids = session_ids(fm)
                page = {
                    "kind": kind,
                    "name": filename[:-3],
                    "fm": fm,
                    "sids": ids,
                    "status": scalar(fm, "status"),
                    "phase": scalar(fm, "phase"),
                    "goals": [],
                    "topics": links(fm, "topics") if kind == "goal" else [],
                }
                pages.append(page)
                by_name.setdefault((kind, page["name"]), page)
                for sid in ids:
                    by_session.setdefault(sid, []).append(page)
                if kind == "topic":
                    for goal in section_links(text, "Goals"):
                        goal_topics.setdefault(goal, []).append(page["name"])

    # The task pages' `goals:` declarations come from the Go reader in one batch call: the
    # vault holds thousands of task pages and a process start per page would cost more than
    # the interpreter start the port removes.
    task_pages = [page for page in pages if page["kind"] == "task"]
    if task_pages:
        names = GOALS.goal_names_batch([page["fm"] for page in task_pages])
        for page, goals in zip(task_pages, names):
            page["goals"] = goals

    # A goal's `topics:` frontmatter is the declaring side that survives its topic page being
    # archived, so it is unioned with the topic's own `## Goals` list rather than replacing it.
    for page in pages:
        if page["kind"] != "goal":
            continue
        for topic in page["topics"]:
            if topic not in goal_topics.setdefault(page["name"], []):
                goal_topics[page["name"]].append(topic)

    return pages, by_session, by_name, goal_topics


# probes — the seams every test patches

def read_live():
    """`{session_id: record}` from the registry, or `None` when it could not be read.

    `None` is a refusal and the caller exits 2: an unreadable registry must never render as
    a fleet with no live sessions, which has the same shape as a clean census.
    """
    try:
        out = subprocess.run(
            [sys.executable, SESSION_LIVENESS, "--list", "--json"],
            capture_output=True, text=True, timeout=PROBE_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    try:
        records = json.loads(out.stdout or "[]")
    except ValueError:
        return None
    return {r["sessionId"]: r for r in records if r.get("sessionId")}


def cadence(subject, branch, vault):
    """The manager's loop state, one token — `owner.py`'s own loop read, not a second copy."""
    state, _ = OWNER.loop_state(subject, branch, vault)
    return state or "UNREADABLE"


def legs(leg_file=None):
    """Which keeper legs exist, read from the leg files' own text.

    ⚠️ **No round leg files means the wrapper's keeper owns every tier, not that nothing is
    kept.** The round's keep-alive acting leg was RETIRED in v0.367.0 (`0bfff171`) and the
    wrapper's keep-alive tick is now the sole authority for topic, goal and worker. Returning
    all-`False` here would make every live session read `unkept` and card the whole fleet on
    every tick — the regression this branch would otherwise ship.
    """
    paths = [leg_file] if leg_file else LEG_FILES
    if not paths:
        return {name: True for name in LEG_NAMES}
    text = "\n".join(_read(path) for path in paths)
    state = {name: bool(pattern.search(text)) for name, pattern in LEG_PATTERNS.items()}
    state["worker"] = True
    return state


def fleet_session():
    """The newest registered fleet manager's session id — `fleet-keeper`'s own read.

    The fleet manager is the one row in `docs/session-tiers.md` § Keep-alive kept by the
    **operator**, and it holds no vault page, so this registration is the only way to know
    which live session it is. The reader has one home; this is a call, not a second copy.
    """
    return _fleet_session()


def notify(dedup_key, payload, options, context=""):
    """Post one attention card. Returns its item id, or `None` when the post failed."""
    # ⚠️ This is a cron script, not a manager session: `--producer-kind cron` is
    # what makes attention-controller derive the card's delivery as
    # `not_deliverable` instead of `failed` (the target `keeper-census` is not a
    # session id) and keeps the answer from being held open waiting for a
    # delivery arm that can never run.
    argv = [ATTENTION_ASK, "post",
            "--producer-id", PRODUCER_ID, "--producer-kind", "cron",
            "--dedup-key", dedup_key, "--payload", payload]
    if context:
        argv += ["--context", context]
    for option in options:
        argv += ["--option", option]
    try:
        out = subprocess.run(argv, capture_output=True, text=True, timeout=PROBE_TIMEOUT)
    except (OSError, subprocess.SubprocessError):
        return None
    for line in (out.stdout or "").splitlines():
        if line.startswith("ITEM_ID:"):
            return line.split(":", 1)[1].strip() or None
    return None


# ownership — decided by the shared resolver, never here

def owner(kind, name, world):
    """Whether the manager of `(kind, name)` is an owner — `scripts/owner.py` decides.

    ⚠️ **The verdict is `OWNER.verdict_of(session, loop)`, the one place in the tree that
    combines the two signals.** This function supplies the two *facts* and reads the answer;
    it never compares them itself, which is the defect the resolver exists to remove
    ([[Every Keeper Resolves Ownership Through One Resolver]]).

    The facts come from the census's own single reads rather than from `owner.of_page`, whose
    every call costs an HTTP `liveness-oracle.py --check`: the registry is already read once
    (`read_live`), so the session word is derived from it, and only the loop is probed — via
    `world["cadence"]`, the seam the tests inject.

    Returns `{"live", "cadence", "owns", "cannot", "why"}`. **`cannot` is a third answer, not
    `owns: False`** — a failed read never licenses a definite verdict, so it is counted in the
    header and never carded as a keeper gap. Cached per `(kind, name)`: one goal manager is
    consulted once per worker that names it (uncached, a 327-page vault took over two minutes).
    """
    cache = world.setdefault("owners", {})
    if (kind, name) not in cache:
        cache[(kind, name)] = _owner(kind, name, world)
    return cache[(kind, name)]


def _owner(kind, name, world):
    page = world["by_name"].get((kind, name))
    if page is None:
        # Not an ownership question the resolver can answer: there is no page to resolve.
        return {"live": None, "cadence": "NO-PAGE", "owns": False, "cannot": True,
                "why": f"no {kind} page named {name}"}
    sid = OWNER.page_session_id(page["fm"])
    if not sid:
        session = OWNER.NONE
    elif sid in world["live"]:
        session = "LIVE"
    else:
        session = "ABSENT"
    loop = world["cadence"](name, kind, world["vault"])
    verdict, reason = OWNER.verdict_of(session, loop)
    return {"live": session == "LIVE", "cadence": loop,
            "owns": verdict == OWNER.OWNER,
            "cannot": verdict == OWNER.CANNOT_TELL,
            "why": f"{kind} {name} {verdict} ({reason})"}


# the census

#: Page kind → the tier it makes the session. When several pages record one session the
#: highest tier decides (pages stay stamped after their work ends), and the overlap is
#: reported as a `MISMATCH`.
TIER_BY_KIND = {"topic": "topic-mgr", "goal": "goal-mgr", "task": "worker", "fleet": "fleet-mgr"}
PRECEDENCE = {"topic": 0, "goal": 1, "task": 2, "fleet": 3, "none": 4}

STALE_LIST_LIMIT = 10   #: stale-page lines printed before the remainder is counted
CARD_ROW_LIMIT = 8      #: red rows listed on the card before the remainder is counted
NOT_LIVE_LIMIT = 10     #: dead-session pages printed before the remainder is counted

#: Sessions the operator opens and nothing else keeps (`docs/session-tiers.md` § The four
#: tiers): the **Fleet Manager**, the **Fleet Pusher** and the **Fleet Triage** pass. None
#: holds a vault page.
OPERATOR_KEPT_NAMES = {"Fleet Manager", "fleet pusher", "Fleet Pusher", "Fleet Triage"}


def _page_for(sid, by_session):
    pages = by_session.get(sid) or []
    if not pages:
        return None
    return sorted(pages, key=lambda p: PRECEDENCE[p["kind"]])[0]


def flagged_tick_keeps(page, world):
    """Does the wrapper's flagged tick keep this goal?

    The tick opens a manager for every eligible operator-flagged page — `flagged-rows.py`
    emits `open-manager` for it and `bborbe/claude-wrapper` acts on that row — so the
    operator's own flag IS a resumer. Measured 2026-11-26: goal `Periodic Nuke Workloads
    Hold Resources Only While They Run` reads `flag: true` / `flag_set_by: operator`, its
    session reads `LIVE`, and `flagged-rows-cache.json` carries
    `{"kind": "goal", …, "branch": "open-manager"}` for it while its declaring topic
    `Nuke Cluster Capacity` reads `open-unflagged`.

    ⚠️ **Eligibility and provenance are two gates and both are required.** `eligible()`
    asks only whether the flag is SET — its docstring says so deliberately, so an
    agent-set flag stays visible to `refusals()` instead of being relabelled "not flagged".
    `flag_admits()` is the one place that decides whether a SET flag opens anything
    (operator ruling 2026-11-10). Reading only the first would report an agent-flagged goal
    as kept by a tick that skips it.

    `None` means the gate could not be read at all — cannot-tell, never "not kept".
    """
    if not world["legs"]["goal"]:
        return False
    block = page["fm"]
    # ⚠️ The CURRENT INSTANT, not today's date. `flagged-rows.py` passes the same to the same
    # gate, and its own comment says why: a date reads as local midnight, which would park a
    # defer that already came due today for another full day. A bare date here would disagree
    # with the tick about whether the row is due.
    now = datetime.datetime.now().astimezone()
    try:
        reason = FLAGGED.eligible(block, "goal", now)
    except FlaggedEligibleUnavailable:
        return None
    if reason is not None:
        return False
    return FLAG.flag_admits(block, "goal")  # claude-wrapper flag-provenance


def keepers_of(page, world):
    """`(keepers, why, cannot)` — who keeps this page's session alive, and whether the answer
    is a definite one. `cannot` means a keeper read failed: report it, never count it red."""
    kind = page["kind"]

    if kind == "topic":
        if world["legs"]["topic"]:
            return ["fleet round"], "", False
        return [], "the fleet round has no topic keep-alive leg", False

    if kind == "goal":
        verdicts = [(topic, owner("topic", topic, world))
                    for topic in world["goal_topics"].get(page["name"], [])]
        claimants = [f"topic mgr: {topic}" for topic, v in verdicts if v["owns"]]
        if claimants:
            return claimants, "", False
        # ⚠️ The fleet goal leg covers goals in NO topic, and only those
        # (`keepalive-topicless-goals.md`) — calling a topic-declared goal fleet-kept is the
        # false green this exists to remove. The one keeper that DOES reach it is the
        # wrapper's flagged tick, handled below.
        if not verdicts:
            if not world["legs"]["goal"]:
                return [], ("goal is in no topic and the fleet round has no goal keep-alive "
                            "leg"), False
            # The leg's population gate (`crashed-managers.fleet_keeps`): `in_progress` /
            # `execution` only, so any other row is a green with no keeper.
            if page["status"] != "in_progress" or page["phase"] != "execution":
                return ([], "goal is in no topic and outside the fleet leg's population "
                        f"(status {page['status'] or '—'}, phase {page['phase'] or '—'})",
                        False)
            return ["fleet round"], "", False
        # ⚠️ **One keeper does reach a topic-declared goal: the wrapper's flagged tick.**
        # The goal tier is merged into the topic tier (2026-11-24), so a goal page's own
        # `claude_session_id` is opened and re-opened by the flagged tick, not by a goal
        # round. Two guards keep this from becoming a false green:
        #   * a `cannot-tell` topic keeps the answer below — the second-writer guard;
        #   * a declaring topic whose SESSION is live keeps it too, because the tick's own
        #     `open-manager` branch fires only when the subject has no live manager
        #     (`flagged-rows.py` `chain_live`). A LIVE topic with a `STOPPED` loop is a
        #     definite `not-owner` here, but the tick would skip the goal — so reporting it
        #     kept would name a resumer that does not act.
        if not any(v["cannot"] for _, v in verdicts) and not any(v["live"] for _, v in verdicts):
            flagged = flagged_tick_keeps(page, world)
            if flagged is None:
                return ([], "claude-wrapper flagged-eligible failed — cannot tell whether "
                        "the wrapper's flagged tick keeps this goal", True)
            if flagged:
                return ["wrapper flagged tick"], "", False
        states = ", ".join(f"{t} [{v['cadence']}]" for t, v in verdicts)
        return ([], f"declaring topic(s) have no live armed manager: {states}",
                any(v["cannot"] for _, v in verdicts))

    if kind == "task":
        claimants, deferred = [], []
        for goal in page["goals"]:
            verdict = owner("goal", goal, world)
            if verdict["owns"]:
                claimants.append(f"goal mgr: {goal}")
            elif verdict["live"]:
                # the worker keep-alive defers whenever the goal manager's session is merely
                # LIVE, loop unread — so the fleet leg does not pick this worker up either.
                # `docs/session-tiers.md` § Keep-alive names that as the standing gap.
                deferred.append(f"{goal} [{verdict['cadence']}]")
        if claimants:
            return claimants, "", False
        # A goal name that resolves to no page is a page-record defect, and the answer it
        # leaves behind is cannot-tell — not "kept by the fleet round".
        unresolved = any(owner("goal", g, world)["cannot"] for g in page["goals"])
        if deferred:
            return ([], "goal manager session LIVE but its loop is not running: "
                    + ", ".join(deferred), unresolved)
        if world["legs"]["worker"]:
            return (["fleet round"], "", unresolved)
        if not page["goals"]:
            return [], "task has no goal and the fleet round has no worker keep-alive leg", False
        states = ", ".join(f"{g} [{owner('goal', g, world)['cadence']}]"
                           for g in page["goals"])
        return ([], "goal manager(s) absent and the fleet round has no worker keep-alive "
                f"leg: {states}", unresolved)

    return [], f"unhandled page kind {kind}", False


def _red(keepers):
    if not keepers:
        return "unkept"
    if len(keepers) > 1:
        return "double-kept"
    return None


#: Cadence probes are one subprocess each (~0.9 s) and a real fleet consults ~60: serial that
#: was 55 s of wall clock for a reading taken every tick. Only the scheduling is parallel.
PROBE_WORKERS = 8


def prefetch_owners(world):
    """Warm the owner cache concurrently, so `census()` is a lookup pass.

    The shared dict is written without a lock deliberately: a dict assignment is atomic, so
    the worst case is two threads probing one subject — a wasted probe, never a wrong verdict.
    """
    pairs = set()
    for sid in world["live"]:
        page = _page_for(sid, world["by_session"])
        if page is None:
            continue
        if page["kind"] in ("topic", "goal"):
            pairs.add((page["kind"], page["name"]))
        elif page["kind"] == "task":
            pairs.update(("goal", goal) for goal in page["goals"])
        if page["kind"] == "goal":
            # A goal row consults every topic that declares it — the expensive half the
            # first version left to run serially inside `census()`.
            pairs.update(("topic", topic)
                         for topic in world["goal_topics"].get(page["name"], []))
    if not pairs:
        return
    with ThreadPoolExecutor(max_workers=PROBE_WORKERS) as pool:
        list(pool.map(lambda pair: owner(pair[0], pair[1], world), sorted(pairs)))


def goal_rung_cannot(world):
    """`in_progress` goal pages whose OWN rung reads `cannot-tell` — the silently-unowned count.

    ⚠️ **A different population from the header's `cannot-tell=` count.** That one is the
    per-row state from `keepers_of()`, which for a goal page reads the DECLARING TOPICS (never
    the goal's own rung) and for a task page reads each declared goal's rung. A goal page whose
    own manager is SLEEPING or undecidable is invisible there — which is why this count exists:
    it is the number the worker keep-alive used to leave unowned with no line naming it.
    """
    return sum(1 for (kind, name), page in world["by_name"].items()
               if kind == "goal" and page.get("status") == "in_progress"
               and owner("goal", name, world)["cannot"])


def census(world):
    """Every row the census prints, red ones first, plus the mismatch lines."""
    rows, mismatches, stale = [], [], []

    for sid, record in world["live"].items():
        page = _page_for(sid, world["by_session"])
        name = record.get("name") or sid[:8]
        if sid == world.get("fleet") or name in OPERATOR_KEPT_NAMES:
            rows.append({"state": "live", "tier": "fleet-mgr", "name": name, "sid": sid,
                         "keepers": ["operator"], "red": None,
                         "why": "kept by the operator by design"})
            continue
        if page is None:
            # ⚠️ `unrecorded`, not `unkept`: a live session no page records is outside the
            # tree (§ Adopt or close says nothing about one). Counting those made the clean
            # line unreachable — 19 of 78 live sessions on 2026-11-08.
            rows.append({"state": "unrecorded", "tier": "none", "name": name, "sid": sid,
                         "keepers": [], "red": None,
                         "why": "no topic, goal or task page records this session"})
            mismatches.append(f"live session {sid} ({name}) — no page records it")
            continue
        keepers, why, cannot = keepers_of(page, world)
        rows.append({"state": "cannot-tell" if cannot else "live",
                     "tier": TIER_BY_KIND[page["kind"]],
                     "name": page["name"], "sid": sid, "keepers": keepers,
                     "red": None if cannot else _red(keepers), "why": why})

    for sid, pages in world["by_session"].items():
        if sid in world["live"]:
            continue
        page = _page_for(sid, world["by_session"])
        # No keeper read: the session is gone, and a probe per dead page is pure cost.
        rows.append({"state": "not-live", "tier": TIER_BY_KIND[page["kind"]],
                     "name": page["name"], "sid": sid, "keepers": [],
                     "red": None, "why": "session is not live"})
        stale.append(f"page \"{page['name']}\" records session {sid} — "
                     "the registry does not hold it")
        if len(pages) > 1:
            others = ", ".join(f"{p['kind']} \"{p['name']}\"" for p in pages[1:])
            mismatches.append(f"page \"{page['name']}\" shares session {sid} with {others}")

    for sid, pages in world["by_session"].items():
        if sid not in world["live"]:
            continue
        kinds = sorted({p["kind"] for p in pages})
        if len(kinds) > 1:
            named = ", ".join(f"{p['kind']} \"{p['name']}\"" for p in pages)
            mismatches.append(f"session {sid} is recorded by pages of {len(kinds)} kinds: {named}")

    # A page recording a session the registry no longer holds is the population
    # the worker keep-alive resumes, and a real vault carries a hundred of them — printing
    # one line each would bury the red rows. The fixture that proves the join names its
    # session; a real vault gets the count and the first few.
    if len(stale) <= STALE_LIST_LIMIT:
        mismatches.extend(stale)
    elif stale:
        mismatches.append(
            f"{len(stale)} page(s) record a session the registry does not hold — "
            + "; ".join(stale[:3]) + f"; … and {len(stale) - 3} more")

    rows.sort(key=lambda r: (r["red"] is None, PRECEDENCE[_kind_of(r["tier"])], r["name"]))
    return rows, mismatches


def _kind_of(tier):
    return {"fleet-mgr": "fleet", "topic-mgr": "topic", "goal-mgr": "goal",
            "worker": "task", "none": "none"}[tier]


# reporting

def render(rows, mismatches, live_count, leg_state, vault, card=None, goal_cannot=0):
    """The round's text block. Its LAST line is the count line, byte-stable — the `card:` line
    and every row sit above it."""
    unkept = sum(1 for r in rows if r["red"] == "unkept")
    double = sum(1 for r in rows if r["red"] == "double-kept")
    cannot = sum(1 for r in rows if r["state"] == "cannot-tell")
    unrecorded = sum(1 for r in rows if r["state"] == "unrecorded")
    out = [f"keeper-census: {vault}",
           "  legs: " + " ".join(f"{k}={'yes' if v else 'NO'}" for k, v in leg_state.items())
           + f" · live={live_count} rows={len(rows)} · unrecorded={unrecorded}"
           + f" · cannot-tell={cannot} · goal-rung-cannot={goal_cannot}"]
    dead_printed = dead_hidden = 0
    for row in rows:
        if row["red"]:
            out.append(f"  RED {row['red']:<11} {row['tier']:<10} {row['name'][:56]:<56} — "
                       f"{row['why'] or ', '.join(row['keepers'])}")
            continue
        if row["state"] == "not-live":
            # A real vault carries hundreds of these; printing all would bury the fleet.
            dead_printed += 1
            if dead_printed > NOT_LIVE_LIMIT:
                dead_hidden += 1
                continue
        detail = (f" · {row['why']}" if row["state"] == "cannot-tell" else "")
        out.append(f"      {row['state']:<12} "
                   f"{row['tier']:<10} {row['name'][:56]:<56} keeper: "
                   f"{', '.join(row['keepers']) or '—'}{detail}")
    if dead_hidden:
        out.append(f"      … and {dead_hidden} more page(s) whose session is not live "
                   "(the worker keep-alive's population — never counted red)")
    for line in mismatches:
        out.append(f"MISMATCH {line}")
    if card:
        out.append(f"  card: {card}")
    out.append(f"keeper-census: unkept={unkept} double-kept={double} sessions={live_count}")
    return "\n".join(out), unkept, double


def _load_episodes():
    record = None
    legacy = _legacy_episodes()
    for path in [EPISODES] + ([legacy] if legacy else []):
        try:
            with open(path, encoding="utf-8") as fh:
                record = json.load(fh)
            break
        except (OSError, ValueError):
            continue
    if record is None:
        return {}
    return record if isinstance(record, dict) else {}


def _save_episodes(record):
    """Persist the record — or delete it when empty, so a green fleet leaves no stale file
    (`fleet-keeper` § `end_episodes` ends an episode the same way)."""
    if not record:
        legacy = _legacy_episodes()
        for path in [EPISODES] + ([legacy] if legacy else []):
            try:
                os.remove(path)
            except FileNotFoundError:
                pass
            except OSError:
                return False
        return True
    try:
        os.makedirs(STATE_DIR, exist_ok=True)
        tmp = EPISODES + ".tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(record, fh)
        os.replace(tmp, EPISODES)
        return True
    except OSError:
        return False


def card_payload(rows):
    """The one card's text: every red row, capped so the card stays readable."""
    red = [r for r in rows if r["red"]]
    lines = [f"Keeper census: {len(red)} row(s) break the invariant that every live session "
             f"has exactly one keeper (`docs/session-tiers.md` § Keep-alive)."]
    for row in red[:CARD_ROW_LIMIT]:
        lines.append(f"• {row['red']} {row['tier']} \"{row['name']}\" — "
                     f"{row['why'] or ', '.join(row['keepers'])}")
    if len(red) > CARD_ROW_LIMIT:
        lines.append(f"… and {len(red) - CARD_ROW_LIMIT} more (run scripts/keeper-census.py).")
    return "\n".join(lines)


def raise_card(rows, now):
    """Post ONE card for a red census, once per episode-day. Returns its item id or `None`.

    ⚠️ The key carries the episode's start time and day (`fleet-keeper` § `raise_once` has
    the measurements): a constant key lets an ANSWERED card swallow every later episode, and a
    card expires after 24 h, so a fleet still red a day later must be asked again.
    """
    red = [r for r in rows if r["red"]]
    if not red:
        _save_episodes({})          # green: every episode ends
        return None
    episode = _load_episodes().get("red")
    since = episode["since"] if episode and isinstance(episode.get("since"), (int, float)) else now
    day = int((now - since) // 86400)
    if episode and episode.get("item") and episode.get("day", 0) == day:
        return episode["item"]
    dedup = f"keeper-census-red-{int(since)}-d{day}"
    item = notify(dedup, card_payload(rows), ["acknowledge"],
                  context=f"keeper census · unkept={sum(1 for r in red if r['red'] == 'unkept')}"
                          f" double-kept={sum(1 for r in red if r['red'] == 'double-kept')}")
    if not _save_episodes({"red": {"since": since, "item": item, "day": day}}):
        # ⚠️ An unwritable record cannot remember the key, so every tick would mint a new
        # episode and post again. One card says so instead.
        notify(f"keeper-census-state-unwritable-{int(now) // 86400}",
               f"The keeper census cannot write {EPISODES}, so it cannot remember which red "
               "reading it already reported; it may repost that card every round.",
               ["acknowledge"], context="keeper census")
    return item


def main(argv=None):
    """CLI. An internal failure exits 2, never 1 — `1` means "a red row", and a traceback
    read as a finding loses the count line."""
    try:
        return _main(argv)
    except (OSError, ValueError, KeyError, TypeError) as exc:  # noqa: BLE001 — see docstring
        print(f"keeper-census: refused — internal error: {exc!r}", file=sys.stderr)
        return 2


def _main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--vault", required=True, help="the vault ROOT path")
    parser.add_argument("--no-card", action="store_true",
                        help="print only — never post (the tests and a hand read use this)")
    parser.add_argument("--leg-file", help="override the keeper-leg file (tests only)")
    parser.add_argument("--now", type=float, help="epoch seconds (tests only)")
    args = parser.parse_args(argv)

    now = args.now if args.now is not None else time.time()

    if not os.path.isdir(args.vault):
        print(f"keeper-census: refused — no vault at {args.vault}", file=sys.stderr)
        return 2
    live = read_live()
    if live is None:
        print("keeper-census: refused — the session registry could not be read, so the "
              "live fleet is unknown (never 0)", file=sys.stderr)
        return 2
    if not page_dirs(args.vault):
        # An unrecognised layout has no pages to join, so every live session would read
        # unrecorded — a false fleet produced by a wrong path.
        print(f"keeper-census: refused — no topic, goal or task page directory under "
              f"{args.vault} (looked for {', '.join(TOPIC_DIRS + GOAL_DIRS + TASK_DIRS)}); "
              "a vault this script cannot read must not read as a fleet with no pages",
              file=sys.stderr)
        return 2

    _, by_session, by_name, goal_topics = scan(args.vault)
    world = {
        "vault": args.vault,
        "live": live,
        "by_session": by_session,
        "by_name": by_name,
        "goal_topics": goal_topics,
        "legs": legs(args.leg_file),
        "cadence": cadence,
        "fleet": fleet_session(),
    }

    prefetch_owners(world)
    rows, mismatches = census(world)
    # The card is posted BEFORE the block is rendered so its line lands above the count
    # line: the count line is the block's last line, by contract with the goal's criterion.
    item = None if args.no_card else raise_card(rows, now)
    text, unkept, double = render(rows, mismatches, len(live), world["legs"], args.vault,
                                  card=item, goal_cannot=goal_rung_cannot(world))
    print(text)
    return 1 if (unkept or double) else 0


if __name__ == "__main__":
    sys.exit(main())
