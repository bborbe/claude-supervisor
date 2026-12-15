#!/usr/bin/env python3
"""One table classifying every live session: running / idle / needs-input / problem.

Emits box-table JSON on stdout — `{"header", "rows", "widths", ...}` — for
`box-table.py`. Extra keys are safe there: it reads only `header`, `rows` and
`widths` (`data[...]` and `data.get(...)`), so the counts, the saturation ratio,
the per-row detail and the coverage assertion ride in the same document.

The row set is the SESSION REGISTRY, `~/.claude/sessions/<pid>.json` — one row per
entry, which is what makes the row count checkable at all. `fleet-sessions.py` is
a lookup (session id -> task title), never a roster: measured 2026-09-21 it
returns 2352 rows, every stamped task ever, so treating it as the row set renders
the table useless.

Four buckets, EACH WITH A SECOND SIGNAL the registry status cannot supply, so no
bucket is a guess off one ambiguous field:

  problem      -- inside one tool call >= --stuck-min (the tool record's `ts`)
  needs-input  -- an open gate in the attention store (independent of status)
  running      -- registry status `busy` or `shell`, the only two the status
                  table calls conclusive
  idle         -- everything else, including the transient `waiting`, carrying
                  the transcript age

Precedence is problem -> needs-input -> running -> idle, so the classification is
total: every registry entry lands in exactly one bucket.

Both second signals come from `who-needs-me.py` rather than from a second
definition of "live" or "stuck": `read_registry()`, `load("tool")`,
`load("needs")`, `is_open_gate()`, `is_live()`, `quiet_session_ids()` and
`session_transcript_age()`.

⚠️ An empty result must never be read as a clean fleet. The coverage assertion
below is the positive control: it fails loudly (exit 1) if a transcript-fresh
session the registry carries is missing from the rows, which is exactly the
silent-drop failure this table exists to prevent.

The Session column is a TREE, so a row's role is readable at a glance: who
manages whom, and who nobody manages. Four rules, applied in this order (the
operator chose them 2026-09-24; the frame they render into is owned by the Fleet
Manager Session runbook § Sweep output):

  1. manager   -- its name resolves to a `23 Topics` or `24 Goals` page, or its
                  colour is orange. The session named `Fleet Manager` is the root.
  2. worker    -- parent is the LIVE manager its task resolves to. Which manager
                  that is follows the order stated in one place,
                  `docs/fleet-surface.md` § Which manager owns a subject; the
                  chain is deliberately not restated here, so this docstring
                  cannot drift from `manager_on_chain`.
  3. no goal link, or no live manager on the chain -> the root, since the fleet
                  layer covers it.
  4. no task file at all -> `Unmanaged`.

A manager's SUBJECT is resolved from two sources in order: the loop record its
manager wrote under `~/.claude/state/sweep-gate/<branch>--<base>.*`, then its
registry name matching a topic or goal title (case-insensitively; a `<X> Manager`
suffix allowed). ⚠️ Never from the session's `claude_session_id` stamp — measured
2026-09-24, `Sample Agent`'s stamp points at an unrelated task. ⚠️ The two
sources are not independent: `manager-liveness`'s slug is
`f"{branch}--" + re.sub(r"[^a-z0-9]+", "-", subject.lower()).strip("-")`, a lossy
transform that carries no session id, so source 1 narrows the SUBJECT and the
session still comes
from the registry — the same name the fallback reads. A manager that resolves
neither way is still a manager (colour is the signal); it just has no subject, so
nothing nests under it.
"""

import argparse
import glob
import importlib.util
import json
import math
import os
import re
import subprocess
import sys
import time
import unicodedata

_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


#: The declared-wait reader's one home is the Go subcommand that replaced
#: `declared-wait.py` on 2026-12-12 (arguments, stdout and exit codes unchanged).
#: ⚠️ An ABSOLUTE default, never a bare name: a launchd-run board has
#: PATH=/usr/bin:/bin:/usr/sbin:/sbin and no CLAUDE_WRAPPER_BIN.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def declared_wait_ids(state_dir):
    """The live `⏰ Ends:` ids, one call for the whole board."""
    env = dict(os.environ)
    env["ATTENTION_STATE_DIR"] = state_dir
    out = subprocess.run(
        [CLAUDE_WRAPPER, "declared-wait", "--json"],
        capture_output=True, text=True, env=env, timeout=120,
    )
    if out.returncode != 0:
        raise RuntimeError("declared-wait refused: %s" % (out.stderr or "").strip())
    return set(json.loads(out.stdout or "[]"))


wnm = _load("who_needs_me", "who-needs-me.py")
fs = _load("fleet_sessions", "fleet-sessions.py")
dd = _load("leaf_port", "leaf-port.py")
erc = _load("exit_record_coverage", "exit-record-coverage.py")

# --- the tree's inputs -------------------------------------------------------

# The vault subdirs the grouping reads. Both generations of the goals/tasks names
# are listed because the renumbering (2026-09-13: `23 Goals` -> `24 Goals`,
# `24 Tasks` -> `25 Tasks`) left older vaults on the previous pair, exactly as
# `fleet-sessions.py`'s PROBE_DIRS does — one reader must not disagree with another
# about where a vault keeps its pages.
TOPIC_SUBDIRS = ("23 Topics",)
GOAL_SUBDIRS = ("24 Goals", "23 Goals")
TASK_SUBDIRS = ("25 Tasks", "24 Tasks", "tasks")

# The task pass visits every task file in every vault, so it reads only the head:
# frontmatter is at the top by definition, and a `goals:` key below this many
# bytes is not frontmatter.
TASK_HEAD = 2048

# `manager-liveness`'s own namespace and slug, read not re-derived: the state
# dir is overridable there, so honouring the same override keeps the two readers
# of one directory from disagreeing.
SWEEP_GATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "sweep-gate",
    )
)
LOOP_EXTS = ("cadence", "stopped")

ROOT_NAME = "Fleet Manager"
MANAGER_COLOUR = "orange"

ROLE_MANAGER, ROLE_WORKER, ROLE_UNMANAGED = "manager", "worker", "unmanaged"
UNMANAGED = "unmanaged"  # the `parent` value for a session no manager covers

# Why a `sessions` entry carries no `task_title`. One wording per distinct
# absence: a manager never has one by design, an unmanaged session has no task
# file at all, and a worker can be a worker without binding to anything. A single
# shared sentence would make three different states read as one.
TASK_TITLE_NO_MANAGER = "manager — manages a subject page, not a task"
TASK_TITLE_NO_TASK_FILE = "unmanaged — no stamped title and no task file of that name"
TASK_TITLE_NO_BINDING = "worker — bound by neither a stamped title nor a task file"

_WIKILINK = re.compile(r"\[\[([^\]|#]+)")
_LIST_ITEM = re.compile(r"^\s*-\s")
_MANAGER_SUFFIX = re.compile(r"\s+manager$", re.IGNORECASE)
# A manager's name carries its tier before ` Manager` (`<Title> Goal Manager`,
# `<Title> Topic Manager`). Stripping only ` Manager` would leave `<Title> Goal`,
# which matches no page.
_TIER_MANAGER_SUFFIX = re.compile(r"\s+(goal|topic)\s+manager$", re.IGNORECASE)


def manager_name_candidates(name):
    """Every subject title a manager session name may reduce to.

    `X Goal Manager` and `X Topic Manager` reduce to `X`, and the legacy
    `X Manager` reduces to `X` too — a manager opened before the rename is
    still live under the bare form. BOTH the bare and the tier-stripped form
    are returned, because a subject's own title may end in `Goal` or `Topic`
    and the tier rule then reads it lossily (`Some Topic Manager` reduces to
    both `Some Topic` and `Some`).
    """
    name = name or ""
    out = [name]
    bare = _MANAGER_SUFFIX.sub("", name)
    if bare != name and bare not in out:
        out.append(bare)
    tier = _TIER_MANAGER_SUFFIX.sub("", name)
    if tier != name and tier not in out:
        out.append(tier)
    return out


def slug(text):
    """The BASE slug — `manager-liveness`'s own transform, one definition, two readers."""
    return re.sub(r"[^a-z0-9]+", "-", (text or "").lower()).strip("-")


def subject_slug(text, branch):
    """`manager-liveness`'s state slug, verbatim: `goal--<base>` / `topic--<base>`.

    ⚠️ The branch prefix is what keeps a topic and a goal that share a name from
    colliding in one flat state directory. Reading the unprefixed form here would
    find neither record — every manager would silently lose its subject and the tree
    would collapse to the root.
    """
    return f"{branch}--{slug(text)}"


def frontmatter(text):
    """The frontmatter block of a vault page, or `''` when it carries none."""
    if not text.startswith("---"):
        return ""
    end = text.find("\n---", 3)
    return text[3:end] if end != -1 else ""


def _unescape_yaml_scalar(text):
    """Undo YAML's `''` escape for an apostrophe inside a single-quoted scalar.

    ⚠️ **The FRONTMATTER side of a cross-file name comparison, and only that side.**
    The vault writes these lists as `- '[[Name]]'`, and a name carrying an
    apostrophe is stored as `- '[[The controller''s cost fix]]'`. `_WIKILINK` reads
    the serialized text, so the target comes back still escaped and matches no
    page title — and "no page" is the tier resolver's fall-through direction.
    Measured 2026-12-08: `goals_of` returned
    `The attention-controller''s Cost Fix Stays Fixed`, `keeper_detail` found no
    goal and fell to the **fleet** tier, while `manager-for.py --goal` resolved
    the same goal correctly. Every task under an apostrophe-named goal was
    mis-tiered, and the fleet manager received parks it does not own.

    `_goals_section_links` reads markdown, not YAML, so it never carries the
    escape and is deliberately NOT unescaped — the asymmetry is the fix, the same
    rule `manager-predispatch.unescape_scalar` states. A no-op for every name
    carrying no `''`, which is every other name in the vault.
    """
    return text.replace("''", "'")


def frontmatter_links(fm, key):
    """The wikilink targets under one frontmatter list key (`goals:`), in order.

    Reads only the list form. `goals: []` (the explicit "serves no goal" stamp)
    and an absent key both answer `[]`, which is the same answer the grouping
    wants for both — a task linked to no goal has no goal chain.

    Targets are YAML-unescaped (see `_unescape_yaml_scalar`), so an apostrophe-named
    goal matches its page instead of falling through to the fleet tier.
    """
    out, capturing = [], False
    key_re = re.compile(rf"^{re.escape(key)}\s*:")
    for line in fm.splitlines():
        if key_re.match(line):
            capturing = True
            out.extend(_unescape_yaml_scalar(t) for t in _WIKILINK.findall(line))
            continue
        if capturing:
            if _LIST_ITEM.match(line):
                out.extend(_unescape_yaml_scalar(t) for t in _WIKILINK.findall(line))
            elif line.strip():
                capturing = False
    return out


def _norm_session_name(name):
    """Casefolded, decoration-stripped session label, for the task-file match.

    A registry label carries the `⚙ ` marker a task title does not, so a raw equality
    test never matches. Mirrors `manager-predispatch.py`'s helper of the same name and
    job, so the two name fallbacks agree about what a name *is*.
    """
    text = unicodedata.normalize("NFKC", name or "").strip()
    text = re.sub(r"^[^\w(]+", "", text)
    return re.sub(r"\s+", " ", text).strip().casefold()


# A registry name is a *truncated* title, and the truncation is long — measured 46
# characters on 2026-10-07 (`⚙ A Renamed Task's Session Becomes Unaddressable` against a
# 108-character title). A short name that happens to open a title is a coincidence, not a
# truncation, so the prefix branch is gated on a length no role name reaches
# (`boss`, `alerts`, `agent_7`). ⚠️ **The length floor is what excludes those, not rule
# 1** — a role name is not manager-detected and does reach this predicate; it is refused
# by the floor, not by the classification.
#
# ⚠️ **The same constant is duplicated in `manager-predispatch.py` and
# `resolve-task-file.py`; all three values must agree**, and
# `test_manager_predispatch.py` pins them together.
_TRUNCATION_MIN_PREFIX = 20


def _matches_one_title(key, titles):
    """Does the normalized `key` name exactly one entry of `titles`?

    ⚠️ **One rule, two callers — deliberately.** `has_task_file` and
    `name_title_mismatches` both answer "does this name name this task?", and when they
    answered it differently the mismatch report called every long-titled, correctly
    managed session a drift (measured 2026-10-08: the bot review's one CRITICAL). A
    truncated name is the *normal* shape after this change, not evidence of drift.

    Exact first; then a **prefix**, gated on the same length floor and on identifying
    exactly one title. A guess about which title was truncated must never displace a
    certainty, and an ambiguous one must never become a confident one.
    """
    if key in titles:
        return True
    if len(key) < _TRUNCATION_MIN_PREFIX:
        return False
    return sum(1 for t in titles if t.startswith(key)) == 1


def _prefix_title(key, titles):
    """The single title `key` unambiguously prefixes, or `None`.

    The same two guards `_matches_one_title` applies — a length floor and "exactly
    one" — but returning the title rather than a boolean, because a manager's
    subject has to be named, not merely confirmed.
    """
    if not key or len(key) < _TRUNCATION_MIN_PREFIX:
        return None
    hits = [t for k, t in titles.items() if k.startswith(key)]
    return hits[0] if len(hits) == 1 else None


class VaultIndex:
    """Topic and goal titles, and the links between them — read once per run.

    Titles are matched case-insensitively (the design's own rule for the name
    fallback), so both the exact-title set and a lowered lookup are kept. A vault
    page's title is its filename stem, which is how every other reader in this
    repo resolves one.
    """

    def __init__(self, topics=(), goals=(), task_titles=(), task_goals=None, goal_topics=None,
                 task_managed_by=None, task_topics=None, task_paths=None):
        self.topics = {t.lower(): t for t in topics}
        self.goals = {g.lower(): g for g in goals}
        self.task_titles = {t.lower(): t for t in task_titles}
        self.task_goals = task_goals or {}
        self.goal_topics = goal_topics or {}
        self.task_managed_by = task_managed_by or {}
        # A topic's `## Goals` section admits tasks as well as goals — the design's
        # "a task whose task has no goal is managed by its topic's manager when it
        # sits directly under a topic". Kept separate from `goal_topics` because the
        # two name different populations: a goal entry resolves a goal page, a task
        # entry resolves a task file, and collapsing them would let a task title
        # masquerade as a goal in every goal-chain read.
        self.task_topics = task_topics or {}
        self._norm_titles = None
        # `{lowered task title: [paths]}` whose frontmatter is read on first ask. See
        # `vault_index()`: reading every task file up front cost one open per file
        # (~69 k on 2026-12-07) to answer about the handful of tasks live sessions hold.
        self._task_paths = dict(task_paths or {})

    def _load_task(self, key):
        """Read one task's `goals` / `managed_by` into the eager maps, once."""
        for path in self._task_paths.pop(key, ()):
            block = frontmatter(_read_task_head(path))
            links = frontmatter_links(block, "goals")
            if links:
                self.task_goals[key] = [l.strip() for l in links]
            owner = frontmatter_links(block, "managed_by")
            if owner:
                self.task_managed_by[key] = owner[0].strip()

    def subject(self, title):
        """`('topic'|'goal', title)` when `title` names a page, else `None`."""
        if not title:
            return None
        key = title.strip().lower()
        if key in self.topics:
            return ("topic", self.topics[key])
        if key in self.goals:
            return ("goal", self.goals[key])
        return None

    def goals_of(self, task_title):
        """The goal titles a task's `goals:` frontmatter names, in order."""
        key = (task_title or "").lower()
        self._load_task(key)
        return self.task_goals.get(key, [])

    def managed_by_of(self, task_title):
        """The subject a task's `managed_by` names, or `None` — tier 1 of the order.

        Hand-authored, so absent is the common case and never an error; the caller
        falls through to `goals_of` when this answers `None`.
        """
        key = (task_title or "").lower()
        self._load_task(key)
        return self.task_managed_by.get(key)

    def topics_of(self, goal_title):
        """The topics whose `## Goals` lists this goal, alphabetically.

        ⚠️ **Sorted — one rule with `owner.declaring_topic`.** The ownership resolver takes the
        first declaring topic; this board takes the first declaring topic that has a live
        manager. An unsorted list (filesystem order) made both answers machine-dependent, so a
        goal declared by two topics could parent differently on two hosts.
        """
        return sorted(self.goal_topics.get((goal_title or "").lower(), []))

    def topics_of_task(self, task_title):
        """The topics whose `## Goals` lists this TASK directly, alphabetically.

        The design's "a task whose task has no goal is managed by the nearest
        existing ancestor — its topic's manager if the task sits directly under a
        topic". Without this the branch was unreachable: `goal_topics` keeps only
        entries that resolve to a goal page, so a task entry was dropped and the
        task fell through to the fleet manager.
        """
        return sorted(self.task_topics.get((task_title or "").lower(), []))

    def _normalized_titles(self):
        """`{normalized title: title}`, built once — the index is read-only.

        `task_titles` is keyed by `.lower()` while the match normalizes with
        `casefold()`, so comparing the two directly would miss a title carrying a
        case-foldable character. Both sides go through the same normalizer here.
        """
        if self._norm_titles is None:
            self._norm_titles = {_norm_session_name(t): t for t in self.task_titles.values()}
        return self._norm_titles

    def has_task_file(self, name):
        """Does a task file correspond to this session's registry `name`?

        ⚠️ **Not an equality test, and that is the point.** A registry name is a
        **truncated** form of a long task title, so an exact match misses it. Measured
        2026-10-07: the session working `A Renamed Task's Session Becomes Unaddressable,
        Because the Registry Name Is Write-Once and the Title Is Not` held the registry
        name `⚙ A Renamed Task's Session Becomes Unaddressable` — decoration *and*
        truncation — so the exact test returned False and `build_grouping` filed a
        session that owns a task under `UNMANAGED`, with no vault task. The name is
        stripped of its decoration, then accepted when it is a **prefix** of a title.

        ⚠️ **Two guards keep this from inventing a task.** A prefix match is a guess
        about which title was truncated, and the failure this method removes is a
        *silent* one, so a guess must never become a confident one:

        1. the prefix must identify **exactly one** title — when two titles share it the
           guess has no single answer, and the row stays unmanaged;
        2. the prefix must be at least `_TRUNCATION_MIN_PREFIX` characters, so a short
           role name that happens to open a title (`boss`) is not read as a truncation.
        """
        key = _norm_session_name(name)
        if not key:
            return False
        return _matches_one_title(key, self._normalized_titles())


def name_title_mismatches(registry, task_titles):
    """Sessions whose registry name no longer names the task their id resolves to.

    ⚠️ **This is a two-sided test, and the second side is the whole point.** A session
    whose name matches no task title is **not** evidence that it owns nothing: its
    `sessionId` may still resolve to a task file's `claude_session_id`. That case is a
    **mismatch** — the row exists, the name has drifted — and it is a different fact from
    a session that owns no task at all. Reporting the first as the second is the defect
    this exists to remove: an unaddressable live worker reads as an absent one.

    ⚠️ **Compared against the session's OWN titles, not the vault's.** The weaker test —
    "names no task anywhere in the vault" — silently skips a session that stamps task X
    while holding task Y's exact title, which is the same name-drift class this mode
    exists to surface. The stronger one also needs no vault index, so it cannot reach
    into one.

    ⚠️ **"Names" means `_matches_one_title` — the same rule `has_task_file` applies**,
    not equality. A truncated registry name is the normal healthy shape after this change;
    testing it by equality reported every long-titled, correctly managed session as drift.
    What this mode is for is a name that no longer names the row **under the rule the
    board itself applies**.

    Returns `[(sid, held_name, [titles])]`, sorted, for **mismatches only**. A session
    whose id resolves to no task is **absent**, not a mismatch, and is not returned here —
    the board already renders that one under `Unmanaged`.
    """
    out = []
    for sid, rec in registry.items():
        name = (rec.get("name") or "").strip()
        titles = task_titles.get(sid) or []
        if not name or not titles:
            continue                      # nothing held, or no row to have diverged from
        # ⚠️ **The SAME rule `has_task_file` uses — `_matches_one_title`, not equality.**
        # A truncated registry name is the normal healthy shape after this change, not
        # drift; testing it by equality here reported every long-titled, correctly managed
        # session as a mismatch (the bot review's one CRITICAL, 2026-10-08). What this
        # mode is for is a name that no longer names the row *under the rule the board
        # itself applies*.
        if _matches_one_title(_norm_session_name(name),
                              {_norm_session_name(t): t for t in titles}):
            continue
        out.append((sid, name, sorted(set(titles))))
    return sorted(out)


def _vault_roots():
    """Every vault directory under `OBSIDIAN_DIR` that holds one of the subdirs."""
    root = os.path.expanduser(os.environ.get("OBSIDIAN_DIR", "~/Documents/Obsidian"))
    try:
        return [os.path.join(root, d) for d in sorted(os.listdir(root))
                if os.path.isdir(os.path.join(root, d))]
    except OSError:
        return []


def _pages(vault, subdirs):
    for sub in subdirs:
        d = os.path.join(vault, sub)
        if os.path.isdir(d):
            yield from sorted(glob.glob(os.path.join(d, "*.md")))


def _read(path):
    """A page's text, or `''`."""
    try:
        with open(path, encoding="utf-8", errors="replace") as fh:
            return fh.read()
    except OSError:
        return ""


def _read_task_head(path):
    """A task page's frontmatter-bearing head, widened when the block does not
    close inside `TASK_HEAD`.

    The task pass visits every task file, so it reads only the head — but
    `metrics_sessions` grows by one entry per resume and a task that outgrows the
    cap loses its whole frontmatter to `frontmatter()`: no closing `---` in the
    head returns `''`, `goals:` reads `[]`, and the tier resolver falls through to
    the fleet manager, which cannot release a headless park. Measured 2026-12-09:
    134 of 15,122 task files in the private-personal vault sat past the cap. The
    widening costs the full read only for those files — the same rule
    `session-scope.py`'s `_read_task` already applies to the same pages.
    """
    try:
        with open(path, encoding="utf-8", errors="replace") as fh:
            head = fh.read(TASK_HEAD)
            if head.startswith("---") and head.find("\n---", 3) < 0:
                head += fh.read()
            return head
    except OSError:
        return ""


_CRASHED = None


def _crashed():
    """`scripts/owner.py` loaded lazily — the one home of the `## Goals` region walk.

    Lazy because `owner.py` is the module the whole membership question lives in; a
    module-level load is unnecessary here and `fleet-board` keeps its own link
    extraction. The section boundary must be the same one the ownership verdict uses,
    or a link in a later heading counts as membership for one and not the others.
    """
    global _CRASHED
    if _CRASHED is None:
        _CRASHED = _load("owner_for_board", "owner.py")
    return _CRASHED


def _goals_section_links(text):
    """The wikilinks under a page's `## Goals` heading, one per list item.

    Three narrowings, each closing a measured false positive:

    * **Stops at the next heading, any level** — the section is the declaration, so a
      link in a later section (including a `# Progress` entry) cannot claim membership.
      ⚠️ **The region walk is `owner.goals_section`** — one home, so the
      board, the crash card and the ownership verdict cannot disagree on the boundary.
    * **List items only** — the section carries prose notes too, and a paragraph
      recording that a goal was *removed* from the list names it. Read whole,
      `a page in 23 Topics`'s removal note claimed that goal as a
      member, and it resolved to a live manager the goal no longer belongs to.
    * **The first link on the line only** — an entry is `- [[Goal]] — added …`,
      and the annotation after the dash routinely links other goals and tasks.
      The entry admits one member; the rest are provenance.
    """
    out = []
    for line in _crashed().goals_section(text):
        if _LIST_ITEM.match(line):
            links = _WIKILINK.findall(line)
            if links:
                out.append(links[0])
    return out


def vault_index(roots=None):
    """Every vault read once: topic titles, goal titles, and the two link maps.

    `roots` scopes the read to the named vault directories; `None` keeps the
    board's fleet-wide behaviour. The scoped form exists for callers that must
    answer about ONE vault (the manager resolver), because goal titles are not
    namespaced across vaults and a fleet-wide index can resolve a same-titled
    goal in the wrong vault.

    A missing `~/Documents/Obsidian` degrades to an empty index rather than
    aborting the board: the buckets and the coverage assertion do not depend on
    the vault, and a board that renders flat beats no board at all.
    """
    topics, goals, task_titles, task_goals, task_managed_by = {}, {}, {}, {}, {}
    task_paths = {}  # read lazily — see VaultIndex._load_task
    goal_pages = []  # (goal key, page text) deferred to the second pass
    topic_pages = []
    for vault in (roots if roots is not None else _vault_roots()):
        for path in _pages(vault, TOPIC_SUBDIRS):
            topics[os.path.basename(path)[:-3].lower()] = os.path.basename(path)[:-3]
            topic_pages.append(path)
        for path in _pages(vault, GOAL_SUBDIRS):
            title = os.path.basename(path)[:-3]
            goals[title.lower()] = title
            goal_pages.append(title)
        for path in _pages(vault, TASK_SUBDIRS):
            title = os.path.basename(path)[:-3]
            task_titles[title.lower()] = title
            # Every same-titled path, in walk order: `_load_task` replays them exactly as
            # the eager read did, so a later file with links still overrides an earlier one.
            task_paths.setdefault(title.lower(), []).append(path)

    goal_topics, task_topics = {}, {}
    for path in topic_pages:
        topic = os.path.basename(path)[:-3]
        for link in _goals_section_links(_read(path)):
            key = link.strip().lower()
            if key in goals:
                goal_topics.setdefault(key, [])
                if topic not in goal_topics[key]:
                    goal_topics[key].append(topic)
            elif key in task_titles:
                # A task named directly in a topic's `## Goals` is a member of that
                # topic — the nearest-ancestor case the tier design states. It is
                # matched against task titles only, never goals, so an entry that
                # resolves to neither page (F2's prose artifact) is still dropped.
                task_topics.setdefault(key, [])
                if topic not in task_topics[key]:
                    task_topics[key].append(topic)

    index = VaultIndex(topics.values(), goals.values(),
                       task_titles.values(), task_goals, goal_topics, task_managed_by,
                       task_topics, task_paths)
    return index


def loop_slugs(state_dir=None):
    """The subject slugs whose manager loop left a record, from the sweep-gate dir.

    `cadence` is written at every re-arm and `stopped` at a deliberate stand-down,
    so either one is evidence a manager loop owns that subject. An unreadable dir
    is an empty set — an absent record is "not recorded", never "not a manager".
    """
    d = state_dir or SWEEP_GATE_DIR
    try:
        names = os.listdir(d)
    except OSError:
        return set()
    return {f.rsplit(".", 1)[0] for f in names if f.rsplit(".", 1)[-1] in LOOP_EXTS}


def manager_subject(name, index, slugs):
    """`('topic'|'goal', title)` for a manager, or `None` when neither source resolves.

    Source 1 is the manager loop's own record: its slug names the subject, and the
    subject's page is found by slugging candidate titles (the slug is lossy and
    not invertible, so the page is matched, never decoded). Source 2 is the
    registry name against a topic or goal title, exactly and case-insensitively,
    with a `<X> Manager` suffix allowed. A record that resolves to no page falls
    through to source 2 rather than answering `None` — the loop proves a manager
    exists, not what it covers.
    """
    if any(subject_slug(name, b) in slugs for b in ("topic", "goal")):
        for branch, table in (("topic", index.topics), ("goal", index.goals)):
            for title in table:
                if subject_slug(title, branch) in slugs and slug(title) == slug(name):
                    return index.subject(title)
    for candidate in manager_name_candidates(name):
        found = index.subject(candidate)
        if found:
            return found
    # Source 3 — a TRUNCATED registry name, the same normal shape `has_task_file`
    # documents for tasks. Without this a goal manager whose name the registry
    # clipped resolved to no subject at all: measured 2026-10-20, the live goal
    # manager `985c00e8` held the name `Topics and Goals Run on the Same Phase
    # Lifecycle a` against the goal `… and Manager Tree as Tasks`, so the topic
    # tier's N-slot count read zero and the round would start a second manager.
    # ⚠️ Exactly ONE hit across BOTH tables, so an ambiguous prefix stays `None`
    # rather than becoming a confident guess.
    keys = {_norm_session_name(c) for c in manager_name_candidates(name)}
    hits = []
    for kind, table in (("goal", index.goals), ("topic", index.topics)):
        normalized = {_norm_session_name(title): title for title in table.values()}
        for key in keys:
            hit = _prefix_title(key, normalized)
            if hit and (kind, hit) not in hits:
                hits.append((kind, hit))
    return hits[0] if len(hits) == 1 else None

# Session 26 · Bucket 16 · Vault task 34 · Unblocks 18 · Inactive 9 -> sum 103,
# and `box-table.py` renders `sum(widths) + 3n + 1` = 119 of the operator's 119
# columns — exactly the ceiling, with nothing left over.
#
# `Project` was dropped to pay for `Unblocks` (2026-10-01): the Fleet Manager
# Session runbook § Sweep output names it as the column to cut when the task
# titles need room, and a wrapping box is worse than a truncated cell. The
# bucket column REPLACES the old Status column rather than joining it, and the
# raw busy/shell/idle counts stay in the marker line instead.
#
# ⚠️ `Inactive` is the former `Last` column, renamed: it always rendered the
# session's transcript age, and the rename is what makes it nameable as the
# inactive-for the operator asked for. The value did not change.
#
# ⚠️ Any further column, or any width bump, breaches 119. These widths ARE the
# budget — `test_fleet_board.py` asserts the rendered sum rather than trusting
# this comment to stay true.
HEADER = ["Session", "Bucket", "Vault task", "Unblocks", "Inactive"]
WIDTHS = [26, 16, 34, 18, 9]

BUCKET_ICON = {
    "running": "🔄",
    "idle": "⏸️",
    "needs-input": "⌛",
    "problem": "⚠️",
}

# The two statuses the fleet-status status table calls conclusive. Everything
# else — `waiting` (transient, explicitly NOT blocked-on-a-human) and a blank —
# falls through to `idle`, which is why the classification stays total.
RUNNING_STATUSES = ("busy", "shell")

BUCKET_ORDER = ("problem", "needs-input", "running", "idle")

# `Unblocks` — what would move this session forward. Display-only, in the
# operator's vocabulary: it answers "what do I do about this row", and it
# deliberately does NOT replace `agents/fleet-drive.md`'s
# revive/blocked/unverifiable/finished/wrote-nothing verdicts, which drive the fleet round's
# act leg over these same sessions. Two taxonomies over one population is a
# drift risk; this one is a column, that one is a decision.
UNBLOCKS_OPERATOR = "operator-keystroke"
UNBLOCKS_NUDGE = "nudge"
UNBLOCKS_REAP = "reap/close"
UNBLOCKS_WORKING = "working"
UNBLOCKS_VALUES = (UNBLOCKS_OPERATOR, UNBLOCKS_NUDGE, UNBLOCKS_REAP, UNBLOCKS_WORKING)

# Value-only alignment with `manager-predispatch.py`'s `STUCK_SECONDS` (30 min).
# ⚠️ The SIGNAL differs, and the shared number hides it: that rule measures the
# *task file's* mtime, this one the *transcript's* age. A session can carry a
# freshly-written task file and a stale transcript, or the reverse, so the two
# classify different populations despite agreeing on the threshold.
NUDGE_SECONDS = 30 * 60


def unblocks_for(sid, age, meta, panel_ids, declared_wait=frozenset(), now=None):
    """Which of the four `Unblocks` values this session carries.

    Order is the whole rule — first match wins, and the classes are disjoint by
    construction, so every live row lands in exactly one:

    1. `operator-keystroke` — the session is in who-needs-me's Rendered-panels
       set, i.e. it ended its turn on a closer line only the operator can clear.
       Membership is read from that module's own `rendered_panels()` rather than
       re-derived, which is what makes the board's set and the operator's
       `Needs you` list the same set *by construction* instead of by agreement
       that has to be maintained.
    2. `reap/close` — the anchored task is `completed`; nothing is left to nudge,
       so the session wants closing.
    3. `nudge` — inactive past the threshold, in `execution`, holding an open
       box: the one shape where "go on" is both allowed and useful.
       ⚠️ **A session that DECLARED a wait is never `nudge`.** `declared_wait`
       carries the ids from `scripts/declared-wait.py` — the `⏰ Ends:` slot — and a
       declared wait is the one case where a session is inactive *by design*: its
       turn ended and a machine will wake it. Nudging it is the false positive this
       parameter exists to remove. `reap/close` and `operator-keystroke` still
       outrank it, because a finished task wants closing whatever the session
       declared, and a keystroke row is the operator's to press.
       ⚠️ **Neither is a session whose task carries a FUTURE `defer_date`.** That
       is the second inactive-by-design shape, and the `⏰ Ends:` reader cannot
       see it: a defer is a task-file field, not a closer slot, so a row parked
       on one reached this rule with an empty `details` and read `nudge` — which
       is how a `/fleet-triage` pass nudged a worker whose only blocker was the
       clock (2026-10-28, then 20 such rows in one 2026-11-10 pass). The field is
       parsed by `scripts/defer-date.py`, the tree's single reader, and only
       `deferred` suppresses the nudge: a `defer_date` that has PASSED leaves the
       row `nudge` again, so the defer parks work rather than muting it forever.
    4. `working` — everything else, including a session with no stamped task
       (`meta` is None). ⚠️ `working` is the DEFAULT, not a finding: a session
       with no task cannot be shown to be idle, and inventing a nudge for it
       would be a guess wearing a classification's clothes.

    `age` of `inf` (no transcript at all) counts as past the threshold rather
    than as unknown — `session_transcript_age()`'s own reading, "nothing has been
    written", is the maximal inactive case, and the cell renders it `—`.

    `now` pins the clock for the `defer_date` comparison, so a test can construct
    a deferred and an expired row without waiting for either.
    """
    if sid in panel_ids:
        return UNBLOCKS_OPERATOR
    if meta:
        if meta.get("status") == "completed":
            return UNBLOCKS_REAP
        if (sid not in declared_wait
                and age is not None and age >= NUDGE_SECONDS
                and meta.get("phase") == "execution"
                and meta.get("open_boxes", 0) >= 1
                and not _is_deferred(meta, now)):
            return UNBLOCKS_NUDGE
    return UNBLOCKS_WORKING


def _defer_reading(meta, now=None):
    """`(state, detail)` for a row's `defer_date`, or `("none", None)` when absent.

    Reads through `scripts/defer-date.py` rather than slicing the scalar: that
    module is the tree's ONE `defer_date` reader, and its header records what
    the seven ad-hoc readers it replaced got wrong (an offset shifting the day,
    a bare date surfacing at midnight instead of start-of-local-day).
    """
    value = (meta or {}).get("defer_date") or ""
    if not value:
        return "none", None
    return dd.defer_state(value, now)


def _is_deferred(meta, now=None):
    """Is this row's task deferred into the future?

    Only `deferred` answers True. `due` is a wait that has expired, `none` is no
    defer at all, and `invalid` is a value that could not be parsed — the last
    deliberately falls through to the ordinary nudge rule rather than silently
    parking a row forever on a typo. `build_rows` reports that case in `details`.
    """
    return _defer_reading(meta, now=now)[0] == "deferred"


def registry_records(sessions_dir=None):
    """`session id -> {status, name, cwd}` from the registry; `None` if unreadable.

    Read through the plugin's single reader — `session-identity.py` — rather than
    globbing the directory here. This function used to open it directly, on the
    reasoning that the shared reader returned only an id -> name map and this table
    needs `status` too. That reasoning expired: the shared reader now carries
    `status`, `cwd`, `formerNames` and `nameSource`, and a second reader over one
    directory is precisely the defect that reader's own header records — on
    2026-09-26 a hand-rolled copy read an 8-char prefix as `ABSENT` for two live
    sessions and published it as a confirmed verdict.

    `None` is a distinct answer from `{}`: an unreadable registry cannot prove a
    fleet is empty, and reporting `{}` would render a clean table for a probe that
    simply failed.
    """
    d = sessions_dir or os.environ.get("SESSIONS_DIR") or wnm.SESSIONS_DIR
    records = _load("session_identity", "session-identity.py").read_registry(d)
    if records is None:
        return None
    # Every entry, not only the `alive` ones: the board's row set has always been "one row per
    # registry entry", and `coverage_errors()` cross-checks that set. Filtering on the pid check
    # here would silently shrink the row set and turn the coverage assertion into a tautology.
    return {
        sid: {
            "status": (rec.get("status") or "").strip(),
            "name": rec.get("name") or "",
            "cwd": rec.get("cwd") or "",
        }
        for sid, rec in records.items()
    }


def classify(status, sid, stuck_ids, gate_ids):
    """The bucket for one registry entry. Precedence is deliberate and total.

    `problem` outranks `running` on purpose: a `busy` session inside one tool call
    for >= --stuck-min is the stuck case, and reporting it as `running` would hide
    the very thing the bucket exists to surface. `needs-input` outranks `running`
    for the same reason — a gate is a blocker whatever the status field says.
    """
    if sid in stuck_ids:
        return "problem"
    if sid in gate_ids:
        return "needs-input"
    if status in RUNNING_STATUSES:
        return "running"
    return "idle"


def gate_attribution(needs, gate_ids):
    """`session id -> "pane <id> — open <kind> gate"` for every gated session.

    Pure. `needs` are the live gate records `collect_signals()` already holds —
    each passed `is_live()`, so its pane was in `wezterm cli list` at read time and
    no second lookup is needed. The pane was being discarded, and every
    `needs-input` detail read the same literal sentence (measured 2026-09-23: 4 of
    4 rows), which ties no bucket to any pane — `/supervisor:fleet-verify` check 4
    reported UNKNOWN for want of one.

    The `pane <id>` form is the one `who-needs-me.py`'s `_PANE_REF` parses, so the
    string a reader joins on is the string the feed already speaks.
    """
    panes, kinds = {}, {}
    for r in needs:
        sid = r.get("session_id")
        if sid not in gate_ids or r.get("pane") in (None, ""):
            continue
        # Only a gate kind attributes a gate; an `idle` record of a gated session
        # is not one.
        if r.get("kind") not in ("permission", "question"):
            continue
        panes.setdefault(sid, set()).add(str(r["pane"]))
        kinds.setdefault(sid, set()).add(r["kind"])
    out = {}
    for sid, ps in panes.items():
        ids = sorted(ps, key=lambda p: (len(p), p))
        ks = sorted(kinds[sid])
        if len(ids) == 1 and len(ks) == 1:
            out[sid] = f"pane {ids[0]} — open {ks[0]} gate"
        else:
            noun = "panes" if len(ids) > 1 else "pane"
            out[sid] = f"{noun} {', '.join(ids)} — open {', '.join(ks)} gates"
    return out


def fleet_saturation(registry):
    """The fleet working ratio: how much of the live fleet is actually working.

    The numerator counts the RAW REGISTRY STATUS in `RUNNING_STATUSES`, never
    `counts["running"]`. The buckets apply a precedence (`problem` -> `needs-input`
    -> `running` -> `idle`), so a `busy` session holding an open gate is bucketed
    `needs-input` and a bucket-based numerator would drop it — undercounting
    precisely the sessions that are working. The raw status is also what
    `ListAgents` reports, which is what makes the printed numerator/denominator
    cross-checkable by hand against the same moment.

    `ratio` is `None`, not `0.0`, for an empty fleet: "no live sessions" and "no
    session working" are different answers and must not render alike.

    Offline by construction — no Prometheus, no credentials. The tok/s figure that
    sits beside this ratio is the caller's job (`claude-metrics.sh` resolves six
    credentialed sources); reading it here would make a script that runs every
    sweep tick depend on them.
    """
    numerator = sum(1 for rec in registry.values() if rec.get("status") in RUNNING_STATUSES)
    denominator = len(registry)
    return {
        "numerator": numerator,
        "denominator": denominator,
        "ratio": (numerator / denominator) if denominator else None,
    }


def collect_signals(stuck_min):
    """The two independent signals, keyed by session id, plus each gate's pane.

    Mirrors `who-needs-me.py`'s own pipeline (its `main()`), so the gate predicate
    and the stuck predicate are the same ones the operator's `Needs you` section
    is built from — one definition, two renderings.

    The fourth return value is the pane map itself — `{pane_id: record}`, or `None`
    when the read failed. A failed read is `None`, which `is_live()` keeps every row
    on — the board degrades to the registry's own verdict rather than rendering a
    false empty — but it must say so, or a board whose pane filter never ran looks
    identical to one that ran. It is the MAP and not a bool so the exit-record check
    downstream can reuse this one read instead of spawning a second `wezterm cli
    list` (up to its 5 s timeout) on every render.

    The fifth is the Rendered-panels session-id set — the `operator-keystroke`
    input. It is composed here rather than in `build_rows()` because it needs
    the same `needs`/`open_panes` pair the gate predicate above was built from,
    and re-deriving those in the row builder is exactly the second definition
    this function exists to prevent.

    The sixth is the declared-wait session-id set — the ids whose newest `Stop`
    record carries a non-empty `⏰ Ends:`, read whole-store through the shared
    `scripts/declared-wait.py`. It is what suppresses the `Unblocks: nudge`
    value in `unblocks_for`, and it is returned rather than re-read per row for
    the same reason the fifth is: one read, one definition.
    """
    registry = wnm.read_registry()
    live_ids = None if registry is None else set(registry)
    records = wnm.load("needs")
    quiet = wnm.quiet_session_ids(records, live_ids)
    pmap = wnm.wezterm_panes()
    live = lambda r: wnm.is_live(r, pmap, quiet)
    needs = [wnm.reclassify_idle(r) for r in records if live(r)]
    open_panes = {
        str(r.get("pane"))
        for r in needs
        if wnm.is_open_gate(r, task_status=wnm.task_status_from_closer)
    }
    # The gate records themselves, not every record of a gated session: a gated
    # session also holds its `idle` record, which is not a gate and must not lend
    # its kind or its pane to the attribution.
    gates = [
        r for r in needs
        if wnm.is_open_gate(
            r, open_panes=open_panes, task_status=wnm.task_status_from_closer
        )
    ]
    gate_ids = {r["session_id"] for r in gates}
    cutoff = time.time() - stuck_min * 60
    stuck_ids = {r["session_id"] for r in wnm.load("tool") if live(r) and r["ts"] < cutoff}
    # ⚠️ **A declared wait is not stuck, and must not be nudged.** Read once, from the
    # shared reader (`scripts/declared-wait.py`) — the same `⏰ Ends:` slot the manager
    # tier's input 13 reads and the fleet sweep's `parked-on-watcher` class keys on.
    # ⚠️ **The `stuck_ids` subtraction below is forward-compat, not the live fix:**
    # `stuck_ids` is built from `*.tool.json`, and `agents/manager-drive.md:130` records
    # that marker as *"effectively dead today — nothing writes the marker any more"*, so
    # that bucket is inert until the writer returns. **The live route is the `nudge`
    # value**, which reads transcript age — see `unblocks_for`.
    # ⚠️ **Untested by design:** no test asserts this subtraction, because the writer is
    # dead and the bucket is inert. Read the absence of a test as that, not as coverage.
    wait_ids = declared_wait_ids(wnm.STATE)
    stuck_ids = {sid for sid in stuck_ids if sid not in wait_ids}
    # The Rendered-panels set, read from who-needs-me's own composition so the
    # board's `operator-keystroke` rows and the operator's `Needs you` section
    # cannot drift apart. The `busy`/`resumed` sets are left at their empty
    # defaults deliberately: both can only *remove* a row, so a blind reader
    # lists more, never fewer — the safe direction for a column that tells the
    # operator to go press a key.
    panel_ids = {
        r["session_id"]
        for r in wnm.rendered_panels(needs, open_panes=open_panes,
                                     task_status=wnm.task_status_from_closer)
    }
    return (gate_ids, stuck_ids, gate_attribution(gates, gate_ids), pmap,
            panel_ids, wait_ids)


def transcript_fresh_ids(window=None):
    """Session ids whose transcript was written within `window` seconds.

    The independently-derived half of the coverage assertion. Deliberately NOT the
    registry: a check that re-reads the source it is checking proves nothing.
    """
    window = wnm.LIVE_WINDOW if window is None else window
    now = time.time()
    out = set()
    for path in glob.glob(os.path.join(wnm.PROJECTS_DIR, "*", "*.jsonl")):
        try:
            if now - os.path.getmtime(path) < window:
                out.add(os.path.basename(path)[:-6])
        except OSError:
            continue
    return out


def coverage_errors(row_ids, registry_ids, fresh_ids, heartbeat_ids=frozenset()):
    """SC3's assertion: (a) one row per source entry, (b) no carried row dropped.

    (a) alone is tautological when the rows are built from the registry, so (b) is
    the real control — it fails if a row is silently dropped, which is the failure
    this table exists to prevent. (c), the residual, is returned separately rather
    than asserted on: a transcript-fresh session holding no registry entry is a
    real population (a headless worker holds no entry at all — it is an in-process
    SDK query, not a process), so it is reported, never dropped and never
    asserted equal.

    ⚠️ **The row set now has TWO sources, and the `extra` assertion is written over
    both.** It used to read `rows - registry`, which was correct while the registry
    was the only source. Left unchanged it would fire on every heartbeat row; relaxed
    to `rows - (registry | heartbeat)` it stays a real control — a row invented by
    neither source is still caught. Dropping the assertion instead, because it "now
    fails", would be the same false-clean this function exists to catch, one level up.
    """
    errors = []
    if len(row_ids) != len(set(row_ids)):
        errors.append("duplicate rows for one session id")
    missing = registry_ids - set(row_ids)
    if missing:
        errors.append(f"registry entries with no row: {sorted(missing)}")
    beat_missing = heartbeat_ids - set(row_ids)
    if beat_missing:
        errors.append(f"heartbeat sessions with no row: {sorted(beat_missing)}")
    extra = set(row_ids) - registry_ids - heartbeat_ids
    if extra:
        errors.append(f"rows from neither the registry nor the heartbeat store: {sorted(extra)}")
    dropped = (fresh_ids & registry_ids) - set(row_ids)
    if dropped:
        errors.append(f"transcript-fresh sessions missing from the rows: {sorted(dropped)}")
    return errors


def tree_errors(ordered_ids, row_ids):
    """The assertion on the DRAWN tree: every session row appears exactly once.

    `coverage_errors()` proves the rows exist; this proves they reach the paper. A
    row that is built and then never drawn is the same silent drop one step later,
    and it is the failure a tree layout can introduce and a flat list cannot.
    """
    errors = []
    if len(ordered_ids) != len(set(ordered_ids)):
        errors.append("a session appears more than once in the tree")
    missing = set(row_ids) - set(ordered_ids)
    if missing:
        errors.append(f"session rows missing from the tree: {sorted(missing)}")
    extra = set(ordered_ids) - set(row_ids)
    if extra:
        errors.append(f"tree rows with no session row behind them: {sorted(extra)}")
    return errors


def colour_census():
    """`session id -> colour` from `claude-wrapper fleet-colours --json`; `{}` when it cannot be read.

    Orange is the manager signal in rule 1, so a failed census costs the colour
    half of that rule and leaves the page half — it never costs the board. An
    empty map is "not recorded", which is why it must not be read as "no managers".
    """
    # ⚠️ The Go subcommand, not the Python module: `fc.census(None)[0]` was the last
    # import of `fleet-colours.py` (since deleted), and the port exists so that import could go. A failed
    # call returns {} — "not recorded" — which must never be read as "no managers".
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "fleet-colours", "--json"],
            capture_output=True, text=True, timeout=30,
        )
        if proc.returncode != 0:
            return {}
        doc = json.loads(proc.stdout)
        # `or []` is load-bearing: a producer that emits `"sessions": null` would
        # otherwise raise a TypeError this except tuple does not catch, crashing the board.
        return {r["session_id"]: (r.get("colour") or "") for r in (doc.get("sessions") or [])}
    except (OSError, ValueError, subprocess.SubprocessError):
        return {}


class Grouping:
    """Who each session answers to, and in what role. Pure data — tests build one.

    `parents[sid]` is a session id, `UNMANAGED`, or `None` (a top-level row).
    `subjects[sid]` is `(kind, title)` for a manager whose scope resolved, else
    `None`. Absent entries default to a top-level worker, which is what a caller
    with no vault to read gets — the board degrades flat rather than failing.
    """

    def __init__(self, root=None, roles=None, parents=None, subjects=None):
        self.root = root
        self.roles = roles or {}
        self.parents = parents or {}
        self.subjects = subjects or {}

    def role_of(self, sid):
        return self.roles.get(sid, ROLE_WORKER)

    def parent_of(self, sid):
        return self.parents.get(sid)

    def subject_of(self, sid):
        return self.subjects.get(sid)

    def subject_title_of(self, sid):
        """The managed page's title, or `None` — the tuple's second element.

        `subject_of` answers `('goal'|'topic'|'root', title)`; readers that only
        need the name (the topic tier's N-slot count) should not have to unpack a
        tuple that may also be `None`.
        """
        found = self.subjects.get(sid)
        return found[1] if found else None


def manager_on_chain(goal_titles, index, roles, subjects, managed_by=None, task_title=None):
    """The live manager covering a task, or `None`.

    The order is the one `docs/fleet-surface.md` § *Which manager owns a subject* states,
    and this function reads tier 1: a task's own `managed_by` subject is tried before its
    `goals:`. The field is hand-authored — nothing writes it automatically — so an absent
    or unresolvable value is not an error; it falls through to `goals:`.

    A worker is parented to a manager whose subject IS one of its declared
    subjects (`managed_by`, then each goal), then — since 2026-11-28, when the
    goal page's own session is an ownership source again — to the goal's
    **declaring topic manager**, then to the task's own topic. A goal in no topic
    resolves no declaring-topic rung, so the walk falls through to the task's own
    topic; with no match on any rung the function returns `None` (the caller
    decides what an unmanaged row is; this function never invents a fleet parent).

    ⚠️ **The goal chain is not the whole order — the task's OWN topic is the last
    rung.** The design says a task with no goal is managed by the nearest existing
    ancestor, "its topic's manager if the task sits directly under a topic". Before
    `task_title` was threaded here that branch was unreachable: a task named directly
    in a topic's `## Goals` carries no `goals:` and no `managed_by`, so it fell
    straight to the root and the fleet manager claimed it.
    """
    for subject in ([managed_by] if managed_by else []) + list(goal_titles):
        for sid, found in subjects.items():
            if roles.get(sid) != ROLE_MANAGER or not found:
                continue
            if found[1].lower() == subject.lower():
                return sid
    # The goal's DECLARING TOPIC is a rung (the goal's own manager is tried above by
    # subject; when it is gone the topic that declares the goal takes its open workers),
    # so a worker whose task declares the goal parents to it before the task's own topic.
    for goal in goal_titles:
        for subject in index.topics_of(goal):
            for sid, found in subjects.items():
                if roles.get(sid) != ROLE_MANAGER or not found:
                    continue
                if found[1].lower() == subject.lower():
                    return sid
    for subject in index.topics_of_task(task_title):
        for sid, found in subjects.items():
            if roles.get(sid) != ROLE_MANAGER or not found:
                continue
            if found[1].lower() == subject.lower():
                return sid
    return None


def manager_for_goal(goal_title, index, registry, colours, slugs, task_titles):
    """`(manager name, source)` for a live manager owning a goal, else `(None, None)`.

    One rule, shared with the board: this calls `build_grouping` and its
    `subjects` map rather than re-deriving a matcher, so the approval gate and
    the board's manager classification cannot disagree. `source` is `"goal"` when a live
    manager's subject IS the goal, `"topic"` when it is a topic that declares the
    goal under `## Goals` (the normal answer since the goal tier merged into the
    topic tier on 2026-11-24), and `None` when neither resolves.

    A goal title that names no page resolves `(None, None)` — the caller must not
    read that as "the fleet is unreadable"; unreadability is the registry read
    returning `None` before this is called.
    """
    wanted = (goal_title or "").strip()
    if not wanted:
        return None, None
    grouping = build_grouping(registry, index, colours, slugs, task_titles)
    for sid, found in grouping.subjects.items():
        if grouping.roles.get(sid) != ROLE_MANAGER or not found:
            continue
        if found[1].lower() == wanted.lower():
            return registry[sid]["name"], "goal"
    for topic in index.topics_of(wanted):
        for sid, found in grouping.subjects.items():
            if grouping.roles.get(sid) != ROLE_MANAGER or not found:
                continue
            if found[1].lower() == topic.lower():
                return registry[sid]["name"], "topic"
    return None, None


def build_grouping(registry, index, colours, slugs, task_titles):
    """Roles and parents for every registry entry, per the Design rules 1-4.

    Pure: the vault index, the colour census, the sweep-gate slugs and the work
    map are all passed in, so the grouping fixtures in
    `scripts/tests/test_fleet_board.py` exercise it without a live fleet.
    """
    names = {sid: (rec.get("name") or "").strip() for sid, rec in registry.items()}
    root = next((sid for sid, n in names.items() if n == ROOT_NAME), None)

    roles, parents, subjects = {}, {}, {}

    # Rule 1 — managers. Detection is by colour OR by a page the name resolves to,
    # so a manager whose SUBJECT cannot be resolved is still a manager; it simply
    # has no subject, and nothing nests under it.
    for sid, name in names.items():
        if sid == root:
            roles[sid], parents[sid], subjects[sid] = ROLE_MANAGER, None, ("root", ROOT_NAME)
            continue
        found = manager_subject(name, index, slugs)
        if found or (colours.get(sid) or "").strip().lower() == MANAGER_COLOUR:
            roles[sid], parents[sid], subjects[sid] = ROLE_MANAGER, root, found

    for sid, name in names.items():
        if sid in roles:
            continue
        titles = task_titles.get(sid) or []
        # Rule 4 — no task file at all. A stamped title and a `<name>.md` in a
        # tasks dir are the two ways a session has a task; neither is a guess.
        if not titles and not index.has_task_file(name):
            roles[sid], parents[sid] = ROLE_UNMANAGED, UNMANAGED
            continue
        # Rule 2 — the goal chain; rule 3's fallback to the root is the default.
        roles[sid], parents[sid] = ROLE_WORKER, root
        for title in titles:
            manager = manager_on_chain(index.goals_of(title), index, roles, subjects,
                                       index.managed_by_of(title), task_title=title)
            if manager:
                parents[sid] = manager
                break
    return Grouping(root, roles, parents, subjects)


def _task_title_reason(role, titles):
    """Why a row has no resolved task title — `None` when it has one.

    The reason is a named value, never a sentence the reader has to interpret:
    a consumer filtering rows it cannot attribute reads the constant, and each
    distinct absence carries its own, so a manager and an unmanaged session are
    never collapsed into one unexplained `null`.
    """
    if titles:
        return None
    if role == ROLE_MANAGER:
        return TASK_TITLE_NO_MANAGER
    if role == ROLE_UNMANAGED:
        return TASK_TITLE_NO_TASK_FILE
    return TASK_TITLE_NO_BINDING


def build_rows(registry, gate_ids, stuck_ids, task_titles, ages, widths=None, grouping=None,
               gate_attribution=None, task_meta=None, panel_ids=frozenset(),
               declared_wait=frozenset()):
    """One row per registry entry, sorted by bucket precedence then name.

    Pure: every input is passed in, so the bucket fixtures in
    `scripts/tests/test_fleet_board.py` exercise this directly without a live
    fleet. `grouping` is optional so a caller with no vault to read still gets a
    complete, flat board. `gate_attribution` maps a gated session to its own pane
    (see `gate_attribution()`); a gated session missing from it is reported with
    its own reason, never a sentence shared by every row.
    """
    gate_attribution = gate_attribution or {}
    task_meta = task_meta or {}
    widths = widths or WIDTHS
    rows, details = [], {}
    for sid, rec in registry.items():
        status = rec.get("status") or ""
        bucket = classify(status, sid, stuck_ids, gate_ids)
        # `session_transcript_age()` returns `inf` for a session with no transcript
        # — the honest "nothing has been written" answer — which is not a duration
        # and must render as an absent value, never as `inf`.
        age = ages.get(sid)
        last = "—" if age is None or not math.isfinite(age) else fs.human_age(age)
        meta = task_meta.get(sid)
        unblocks = unblocks_for(sid, age, meta, panel_ids, declared_wait=declared_wait)
        titles = task_titles.get(sid) or []
        # Glyph-stripped, matching `who-needs-me.py`'s display: the registry's
        # `name` may carry a leading `⚙` the operator did not type, and a name
        # rendered two ways across two readers of the same field is a defect
        # waiting to be mistaken for a rename.
        label = wnm.strip_status_glyph(rec.get("name") or "") or "—"
        role = grouping.role_of(sid) if grouping else ROLE_WORKER
        rows.append(
            {
                "session_id": sid,
                "bucket": bucket,
                "label": label,
                "role": role,
                # The task this row resolved to, from the same `task_titles` the
                # parent chain is built from. Kept beside `cells[2]` so the
                # `sessions` projection can publish it: a registry label that
                # differs from the task title otherwise leaves a consumer with no
                # way to match the two, and the row reads as an unresolvable
                # session rather than a resolved one under a stale name.
                "task_title": titles[0] if titles else None,
                "task_title_reason": _task_title_reason(role, titles),
                # The page this session manages, when it manages one. Emitted so the
                # topic tier's N-slot count can see a live goal manager the goal page
                # never recorded — the page id is a write the resolve step may miss,
                # and a manager the registry knows about must still count.
                "subject": grouping.subject_title_of(sid) if grouping else None,
                "parent": grouping.parent_of(sid) if grouping else None,
                # Raw seconds, kept beside the rendered cell: the sibling-group
                # ordering reads this, never the width-9 string — "20h ago" and
                # "3h59m ago" do not sort the way their durations do.
                "age": age,
                "unblocks": unblocks,
                "cells": [
                    label,
                    f"{BUCKET_ICON[bucket]} {bucket}",
                    titles[0] if titles else "—",
                    unblocks,
                    last,
                ],
            }
        )
        if bucket == "needs-input":
            details[sid] = gate_attribution.get(sid) or (
                f"no pane — gate for {sid[:8]} carries no pane id in the attention store"
            )
        # `operator-keystroke` is 18 chars — the whole column — so the pending
        # closer cannot ride in the cell. It goes on the action line below the
        # box, the same place a `needs-input` row's gate already reports itself.
        #
        # ⚠️ `and sid not in details` is load-bearing, not defensive. The two
        # sets overlap — a session holding an open gate has also ended its turn,
        # so it can be `needs-input` and `operator-keystroke` at once — and the
        # gate detail carries the *pane*, which is what the blocked-by-you list
        # jumps to. Overwriting it with the closer text would trade an
        # actionable link for a restatement of the cell.
        if unblocks == UNBLOCKS_OPERATOR and sid not in details:
            closer = wnm.closer_from_transcript({"session_id": sid})
            details[sid] = (
                f"waiting on your keystroke: {closer}" if closer else
                f"waiting on your keystroke for {sid[:8]} — closer not readable from the transcript"
            )
        # An unparseable `defer_date` is the one case where the defer field says
        # something and the classification ignores it, so it reports itself
        # rather than passing as a plain `nudge`. `setdefault`, so a gate's pane
        # detail and a closer both outrank it — they name something actionable,
        # this names a vault value to correct.
        _state, _detail = _defer_reading(meta)
        if _state == "invalid":
            details.setdefault(
                sid, f"defer_date invalid: {_detail} — the row is classified as if it had no defer"
            )
    rows.sort(key=lambda r: (BUCKET_ORDER.index(r["bucket"]), r["label"].lower()))
    return rows, details


def build_sessions(rows):
    """The `sessions` projection of the drawn rows — the documented consumer view.

    Pure, so the projection is testable without a live fleet. `task_title` is the
    task the row resolved to, the same value `build_rows` renders into `cells[2]`;
    `task_title_reason` names why it is absent. Publishing both is what lets a
    consumer tell a row whose registry label drifted from its task title apart
    from a row that genuinely has no task — reading `label` alone, the two look
    identical and the resolved one reads as unresolvable.
    """
    return [
        {
            "session_id": r["session_id"],
            "label": r["label"],
            "role": r["role"],
            "subject": r["subject"],
            "task_title": r["task_title"],
            "task_title_reason": r["task_title_reason"],
            "parent": r["parent"],
            "bucket": r["bucket"],
            "unblocks": r["unblocks"],
            # The raw seconds the `Inactive` cell was rendered from, so the
            # sibling-group ordering is checkable against the value that
            # decided it rather than against the 9-char string it printed.
            # `inf` (no transcript) is emitted as `null`: it is not a
            # duration, and a literal `Infinity` is not valid JSON — `jq`
            # and every strict parser reject it.
            "age": (None if r["age"] is None or not math.isfinite(r["age"])
                    else round(r["age"], 3)),
        }
        for r in rows
    ]


TREE_BRANCH, TREE_LAST, TREE_PIPE, TREE_BLANK = "├ ", "└ ", "│   ", "    "
UNMANAGED_LABEL = "Unmanaged"


def _subject_suffix(found):
    """` (topic)` / ` (goal)` on a manager row, so its scope reads at a glance."""
    return f" ({found[0]})" if found and found[0] in ("topic", "goal") else ""


def _age_key(row):
    """Sort key ordering a sibling group longest-inactive first.

    Reads the row's **raw seconds**, never the rendered cell: the widths are 9
    characters, so `20h ago` and `3h59m ago` do not sort the way their durations
    do, and a probe that eyeballed the column would be checking the formatter.

    `inf` — a session with no transcript — is the most stale reading there is,
    so it leads its group. A **missing** age sorts last and is kept distinct
    from `inf` rather than coerced into it: "nothing was ever written" and "we
    could not read it" are different facts and must not tie.
    """
    age = row.get("age")
    return (1, 0.0) if age is None else (0, -age)


def build_tree(rows, grouping):
    """The drawable rows: group headers plus one row per session, in tree order.

    Returns `(render_rows, ordered_ids, sids)`. A header row is a label in the
    Session column with every other cell blank — it names a group, not a session,
    so it is deliberately absent from `ordered_ids`, which is what the coverage
    assertion counts. Every session row appears exactly once.

    `sids` is parallel to `render_rows` — the session id per drawn row, `None`
    for a group header — and exists so the renderer can link each Session cell
    without parsing the glyphs back into ids.

    Glyphs follow the operator's chosen design: the root is flush left, its
    children branch from it, and a grandchild carries its parent's continuation
    bar. `Unmanaged` is a second root-level group — its members are the sessions
    no manager covers, so they draw as its children rather than under a manager.

    Within each sibling group the order is **longest-inactive first**, read from
    the raw transcript age (`_age_key`); managers still lead their group. The
    global order stays tree order, and that is deliberate — the grouping is the
    operator's own choice (2026-09-24) and carries the manager/worker/unmanaged
    reading, which a globally age-sorted table would trade away for an ordering
    the per-group rule already delivers.

    ⚠️ With no live root (the `Fleet Manager` session is not running) every
    top-level row draws flush, so the tree loses its single spine but stays
    complete. That is the honest degradation: inventing a root row would put a
    session in the table that does not exist.
    """
    by_parent = {}
    for r in rows:
        by_parent.setdefault(r["parent"], []).append(r)
    for kids in by_parent.values():
        kids.sort(key=lambda r: (r["role"] != ROLE_MANAGER, _age_key(r), r["label"].lower()))

    out, ordered, sids = [], [], []

    def draw(row, prefix, last, top=False):
        cells = list(row["cells"])
        cells[0] = (row["label"] if top
                    else f"{prefix}{TREE_LAST if last else TREE_BRANCH}{row['label']}"
                         f"{_subject_suffix(grouping.subject_of(row['session_id']))}")
        out.append(cells)
        ordered.append(row["session_id"])
        # Parallel to `out`, so the renderer can link the Session cell — whose
        # text is a name and therefore carries nothing it could resolve from.
        sids.append(row["session_id"])
        kids = by_parent.get(row["session_id"], [])
        child_prefix = "" if top else prefix + (TREE_BLANK if last else TREE_PIPE)
        for i, kid in enumerate(kids):
            draw(kid, child_prefix, i == len(kids) - 1)

    root_row = next((r for r in rows if r["session_id"] == grouping.root), None) if grouping.root else None
    if root_row:
        draw(root_row, "", True, top=True)
    else:
        tops = by_parent.get(None, [])
        for i, r in enumerate(tops):
            draw(r, "", i == len(tops) - 1, top=True)

    unmanaged = by_parent.get(UNMANAGED, [])
    if unmanaged:
        out.append([UNMANAGED_LABEL, "", "", "", ""])
        sids.append(None)  # a group header, not a session — nothing to link
        for i, r in enumerate(unmanaged):
            draw(r, "", i == len(unmanaged) - 1)
    return out, ordered, sids


def managers_of(registry, grouping):
    """`{session id: name}` for every registry session the grouping calls a manager.

    The registry only: a heartbeat-only row is headless or a cluster pod, and owns no pane
    to carry an exit recorder.
    """
    return {sid: (rec.get("name") or "") for sid, rec in registry.items()
            if grouping.role_of(sid) == ROLE_MANAGER}


def manager_sessions():
    """`managers_of()` over the live registry and vault, or `None` if the registry is unreadable."""
    registry = registry_records()
    if registry is None:
        return None
    # No task map: `build_grouping` decides the manager role in Rule 1 alone, from the
    # name, the vault index, the colour and the sweep slugs — the task titles feed only
    # the worker / unmanaged split that follows. Passing `{}` skips the vault-wide stamp
    # walk (7–12 s on a loaded host, 2026-12-07) without changing which sessions are
    # managers; `test_manager_sessions_ignore_task_titles` pins that.
    grouping = build_grouping(registry, vault_index(), colour_census(), loop_slugs(), {})
    return managers_of(registry, grouping)


def manager_count(managers):
    """Live managers, the fleet manager excluded — the cap's count, from `manager_sessions()`.

    Matched on the glyph-stripped name, the same `label` the board renders, so this and a
    count over `--json`'s `sessions[].role` agree by construction.
    """
    return sum(1 for name in managers.values()
               if wnm.strip_status_glyph(name or "") != ROOT_NAME)


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--stuck-min", type=int, default=20)
    ap.add_argument("--json", action="store_true", help="emit the document, not just the box JSON")
    ap.add_argument("--mismatches", action="store_true",
                    help="report sessions whose registry name no longer names the task their id resolves to")
    ap.add_argument("--manager-count", action="store_true",
                    help="print only the live manager count (fleet manager excluded) and exit")
    a = ap.parse_args()

    if a.manager_count:
        managers = manager_sessions()
        if managers is None:
            print("fleet-board: session registry unreadable — no manager count", file=sys.stderr)
            return 1
        print(manager_count(managers))
        return 0

    registry = registry_records()
    if registry is None:
        print("fleet-board: session registry unreadable — refusing to render a table", file=sys.stderr)
        return 1

    gate_ids, stuck_ids, attribution, pane_map, panel_ids, wait_ids = collect_signals(a.stuck_min)
    if pane_map is None:
        print(
            "fleet-board: ⚠️ `wezterm cli list` unreadable — pane data withheld. Every row is kept "
            "on the session registry's verdict alone: a pane that cannot be checked is UNKNOWN, "
            "not gone. The table below is not evidence that the fleet is quiet.",
            file=sys.stderr,
        )
    # The heartbeat store's half of the row set. A headless or cluster worker holds no registry
    # entry at all — a headless one is an in-process SDK query, a cluster one runs as a pod on
    # another machine — so a row set built from the registry alone omits both, and an omitted
    # session is the exact failure this board exists to prevent.
    #
    # A live stamp is the store saying the worker is still being worked, which is precisely what
    # the registry's `busy` means, so those rows classify as `running`.
    #
    # ⚠️ **A stamp in the `unknown` state is deliberately NOT a row.** That state means the
    # cluster could not be read, so neither `running` nor `idle` is true of the worker and every
    # bucket would assert something false about it. It is surfaced where it belongs:
    # `session-liveness.py --check` returns `UNKNOWN` for it, and `UNKNOWN` is what SC4 tests.
    beats = _load("live_workers", "live-workers.py").read_live(
        _load("live_workers", "live-workers.py").heartbeat_dir()
    )
    beat_ids = set()
    merged = dict(registry)
    for beat in beats or []:
        sid = beat.get("session_id")
        if beat.get("state", "live") != "live" or not sid or sid in merged:
            continue
        beat_ids.add(sid)
        merged[sid] = {"status": "busy", "name": "", "cwd": ""}

    # One walk, both outputs. `build_work_map()` gives the titles the grouping
    # needs and `build_task_meta()` the `status`/`phase`/open-box count the
    # `Unblocks` classification needs — but calling them separately walked every
    # vault twice for the same data (measured 6.47s against 3.6s).
    task_titles, task_meta = fs.build_task_index()
    if a.mismatches:
        # ⚠️ Reported from the SAME two stores the board joins, deliberately. A fourth
        # reader of the session registry is the defect `Give the Session Registry's Join
        # Reads One Home Too` owns, so this mode lives where the join already happens
        # rather than in a script of its own.
        found = name_title_mismatches(merged, task_titles)
        def cell(text):
            """⚠️ This is the script's only TAB-separated output path — the board's other
            output is box-rendered. A registry name carrying a tab or a newline would
            corrupt the row, so both are folded to spaces here rather than left to the
            reader."""
            return " ".join(str(text).split())

        for sid, name, titles in found:
            print(f"MISMATCH\t{sid[:8]}\t{cell(name)}\t{cell(' | '.join(titles))}")
        print(f"mismatches: {len(found)} of {len(merged)} sessions", file=sys.stderr)
        return 0
    ages = {sid: wnm.session_transcript_age(sid) for sid in merged}
    grouping = build_grouping(merged, vault_index(), colour_census(), loop_slugs(), task_titles)
    rows, details = build_rows(merged, gate_ids, stuck_ids, task_titles, ages, grouping=grouping,
                               gate_attribution=attribution, task_meta=task_meta,
                               panel_ids=panel_ids, declared_wait=wait_ids)
    tree, ordered, sids = build_tree(rows, grouping)

    fresh = transcript_fresh_ids()
    # The coverage assertion counts SESSION rows; a group header names a group, not
    # a session, so it is deliberately absent from `ordered`. The tree assertion is
    # the second control: a row that exists but is never drawn is the same silent
    # drop one step later, and only this one can see it.
    errors = coverage_errors([r["session_id"] for r in rows], set(registry), fresh, beat_ids)
    errors += tree_errors(ordered, [r["session_id"] for r in rows])
    # Manager panes running without the exit recorder. Not a column — the box is at its
    # 119-character budget — so it rides the doc and the below-box action lines (stderr,
    # beside the coverage and pane-read warnings). The line text is the coverage script's
    # own; this board only relays it, so it cannot special-case one pane.
    # A side check must never take the board down with it: on any failure every manager
    # reads `unknown`, which is honest, rather than the table not rendering at all.
    managers = managers_of(registry, grouping)
    try:
        exit_record = erc.live_coverage(managers, pane_map)
    except Exception as exc:  # noqa: BLE001 — degrade to unknown, never crash the board
        print(f"fleet-board: exit-record check failed: {exc}", file=sys.stderr)
        exit_record = erc.all_unknown(managers)
    counts = {b: sum(1 for r in rows if r["bucket"] == b) for b in BUCKET_ORDER}
    # Every value in the fixed set, always present — a class with no rows reads
    # `0`, never an absent key, so a consumer cannot mistake "none this round"
    # for "this build does not know that class".
    unblocks_counts = {u: sum(1 for r in rows if r["unblocks"] == u) for u in UNBLOCKS_VALUES}

    doc = {
        "header": HEADER,
        "rows": tree,
        "widths": WIDTHS,
        # Parallel to `rows`: each drawn row's session id, or `None` for a group
        # header. `box-table.py` links the Session cell from this, because that
        # cell holds a name and a name resolves to nothing on its own.
        "urls": sids,
        "counts": counts,
        "unblocks_counts": unblocks_counts,
        "saturation": fleet_saturation(registry),
        "registry_count": len(registry),
        "row_count": len(rows),
        "tree_rows": len(tree),
        "residual": sorted(fresh - set(registry)),
        "details": details,
        "sessions": build_sessions(rows),
        "coverage_ok": not errors,
        "coverage_errors": errors,
        # The drawn tree's session ids in emission order — a row's position in
        # this list is its position in the box. Published because the ordering
        # claim is otherwise only checkable by parsing the glyphs, and a probe
        # that reads the rendered cell is testing the formatter, not the sort.
        "order": ordered,
        "exit_record": exit_record,
    }
    print(json.dumps(doc if a.json else {k: doc[k] for k in ("header", "rows", "widths")}))
    for row in exit_record["unrecorded"]:
        print(row["line"], file=sys.stderr)
    unknown = erc.unknown_line(exit_record)
    if unknown:
        print(unknown, file=sys.stderr)
    # The keeper that re-arms dead writers has no other reader: if it dies, the cards stop and
    # the panes above stay unrecorded. This board is what renders it, so the instrument has a
    # consumer — which is the whole reason the heartbeat is a file and not a probe.
    keeper = erc.keeper_line(*erc.keeper_health())
    if keeper:
        print(keeper, file=sys.stderr)

    if errors:
        # Loud, never silent: a table that renders correctly and omits sessions is
        # the exact failure this script exists to prevent.
        for e in errors:
            print(f"fleet-board: COVERAGE FAILURE: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
