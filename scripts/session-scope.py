#!/usr/bin/env python3
"""Which goal a session belongs to, read from the vault — the ownership input the spawn edge cannot give.

`gate-owner-filter.py` decides ownership from the **spawn edge plus liveness**: a gate is
dropped only when its spawner is a live manager, the gated session is itself a live manager,
or a live manager holds an ownership claim. Every one of those inputs is a *live* store, and
every one of them fails open — an unreadable ledger, a dead spawner, an unresolved
`parent_session` and a registry miss all land on `EMIT`. So a manager whose goal is one of
thirty on the machine is handed gates raised by **other goals' workers** whenever that live
chain does not resolve, and the filter has no vocabulary to say whose they are: it has no
notion of goals or tasks at all.

Measured 2026-10-29 on goal manager `49b471f1` (goal *Managers Unblock Their Own Workers and
Approve Routine Permissions Within Policy*): **five foreign gates in one afternoon, across
five sessions and four goals** — panes 269/`695c311f`, 260/`0eacc5e4`, 272/`2767ba96`,
278/`0b7d28a7`, 279/`51e78933`. None of the five is in that goal's tracked set. The same five
read `peer-manager` when the spawn edge *does* resolve, so the filter's answer for one gate
depended on the liveness of a manager that had nothing to do with it.

This module answers the durable question instead: **which page owns this session, and does
that page belong to the asking manager's goal?** The vault is the source, because the stamps
are written at spawn and outlive the manager that wrote them.

⚠️ **It is deliberately a second, INDEPENDENT input, not a replacement for the spawn edge.**
The spawn edge answers "who opened this" and the vault answers "whose work is this". They
disagree legitimately — a handover, a predecessor manager, a worker spawned by a peer for a
task that belongs to this goal — and the caller keeps the spawn edge's answer for every case
this module cannot resolve.

## The four reads

  1. `claude_session_id:` on a **goal** page — the goal manager's own session. Its scope is
     that goal's `# Tasks` list. This is how an operator-opened manager is identified at all:
     it was never spawned, so the spawn ledger has no record of it. ⚠️ **The stamp names a
     candidate, never an owner:** `scripts/owner.py` decides whether that session still owns
     the goal (session `LIVE` **and** loop `OK`/`STALE`), and a `not-owner` verdict leaves the
     scope unresolved rather than half-built — see `load()`.
  2. `claude_session_id:` on a **task** page — the task's owning session.
  3. `- session_id:` entries under `metrics_sessions:` on a task page — every session that
     WORKED that task. ⚠️ Not optional: one of the five measured cases (`0eacc5e4`, pane 260)
     resolves through this field only, so a reader keyed on `claude_session_id` alone would
     call it unattributed and keep emitting it.
  4. `goals:` on a task page — the goal that owns the task, which is the name reported as
     `foreign-goal:<goal>`.

A task is **in scope** when it is the asking session's own task, is listed in one of its
goals' `# Tasks` list, or declares one of those goals itself. The third arm is a deliberate
widening: a task whose `goals:` names this goal but which the goal page forgot to list is
still this manager's work, and the failure direction of NOT widening is the dangerous one — an
own gate excluded from the feed the manager exists to see.

## Fail open, and say so

Unresolvable is not foreign. A session with no page, a session stamped on two pages, an asking
session with no page of its own, and a vault list that cannot be read at all answer **"not
foreign"** — the gate is kept exactly as it was before this module existed, and the caller
carries the reason on stderr. That is the same asymmetry every hop in `gate-owner-filter.py`
takes: one wasted wake against a fleet-wide silence. ⚠️ A `vault-cli` that cannot answer
falls back to probing every vault directory under `VAULTS_ROOT` (widening, never guessing)
before it reports a reason.

⚠️ **`owner-unknown` is the one exclusion that names nobody**, and it is still an exclusion by
contract: a task that declares no goal is nobody's tracked work,
so no manager is its owner and this watcher has no channel to answer it either. It leaves
THIS manager's feed and is still carried in `--explain --json` — never dropped from the row
set, because a row that disappears from a sweep is indistinguishable from a row that got
fixed (`65 Runbooks/Manager Session.md` § Sweep output). ⚠️ **It is also still an open item on
the attention board**, which is the channel that does not depend on any manager's scope: the
exclusion removes a WAKE, never the gate.

⚠️ **A TOPIC manager's scope is the union of its member goals' scopes.** `--self` is matched
against task pages, goal pages and topic pages (`claude_session_id`). A topic page
(`23 Topics/`) names its member goals in its `## Goals` list, and a topic owns no tasks of its
own — so its scope is the transitive closure over those goals, the same loop the goal branch
runs over one goal. Its own topic title joins `own_titles` too, so a card targeted
`topic:<title>` resolves here.

⚠️ **This was a named limitation until 2026-12-13, and reversing it was deliberate.** The
previous text said a topic manager "resolves no scope, prints the `SCOPE unresolved:` line, and
excludes nothing … Widening it to topics is a separate question (a topic's scope is its member
goals, not a `# Tasks` list) and is deliberately not guessed here." That question is now
answered rather than guessed: `owner.declared_goals` reads the `## Goals` edge (one parser,
shared with `owner.declares`), and the closure is over member goals. ⚠️ **The old text's
warning still binds:** a topic page is not walked for a task's keeper either, and `exclusion()`
now DOES have a scope to exclude with — see its docstring for why a member goal's task is
still KEPT, never excluded.

⚠️ **A topic manager's OWN scope and a task's keeper are still two questions.** The first is
now answered above. The second is unchanged: `Scope.keeper_of` resolves a goal-less task's
topic (`owner.declaring_topic`) before the fleet — so a task listed in a topic's `## Goals`
routes to that topic's manager. Walking topic pages for `--self` does not merge the two: the
first asks "what may this session answer", the second "who should this row be handed to", and
they read the same edge in opposite directions.

## Cost, measured

One `load()` walks every configured vault's task, goal and topic folders — **35 159 task
pages, 894 goal pages and a few dozen topic pages, ~7 s** on 2026-10-29 (the four largest trees
are `private-agent/tasks`, `private-personal/25 Tasks`, `seibert-agent/tasks` and
`seibert-brogrammers/25 Tasks`). The topic leg is the cheapest of the three by orders of
magnitude — topic pages are counted in tens, not thousands — so it does not move this figure.
The caller reads the walk **once per arm**, never per poll: a page stamped mid-arm is simply
absent from the map until the next arm, which reads as unattributed and KEEPS the gate — the
same conservative residual `gate-owner-filter.py` already documents for its event-log read.

## Usage

    session-scope.py --self <session-id> [--vault <path> ...] [--session <id> ...] [--json]

`gate-owner-filter.py` imports `load()` through `importlib`, the same way it reaches
`spawn-ledger.py`.
"""
import glob
import importlib.util
import json
import os
import re
import subprocess
import sys
import time
from dataclasses import dataclass, field

SCRIPTS = os.path.dirname(os.path.abspath(__file__))

#: The `claude-wrapper` binary — the Go `goals-declaration` subcommand owns the shared
#: `goals:` reader. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)

_OWNER = None


def _owner():
    """Import `scripts/owner.py` — the ONE ownership definition (`docs/session-tiers.md` § Keep-alive).

    Loaded lazily and cached, so a run that never needs an ownership verdict never pays for it.
    ⚠️ **This module does not re-derive ownership from a stamp plus a liveness probe.** That was
    the defect: a page's `claude_session_id` was taken as ownership of the session's work with
    the loop never read, so a manager stood down with `/supervisor:stop` kept its scope and its
    watcher kept filtering as though it were a manager.
    """
    global _OWNER
    if _OWNER is None:
        spec = importlib.util.spec_from_file_location(
            "owner", os.path.join(SCRIPTS, "owner.py"))
        _OWNER = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(_OWNER)
    return _OWNER


#: The `branch` value a Fleet Manager registration carries in the worker-manager store.
FLEET_BRANCH = "fleet"


def _worker_manager_dir():
    """The registration store `fleet-register.py` writes — the fleet tier's only identity.

    ⚠️ **The same two overrides its writer reads** — `attention-ask`'s
    `_worker_manager_dir()` carries the same warning: a writer pointed at one
    directory while a reader reads another is a silent no-op, and the scripted E2E
    drives this path through `SUPERVISOR_WORKER_MANAGER_DIR`.
    """
    return os.path.expanduser(
        os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")
        or os.environ.get("WORKER_MANAGER_STATE_DIR")
        or "~/.claude/state/worker-manager")


def fleet_manager_sid():
    """The registered Fleet Manager session id, or `""`.

    ⚠️ **The latest `resolved_at` wins**, exactly as `attention-ask`'s
    `_fleet_manager_sid()` reads the same store — so exactly one session is the
    fleet manager at a time and a stale registration never inherits its scope.
    A different rule here would give every session that has ever been registered
    the top rung's answerability, which is the blanket widening `admission()`
    exists to refuse.
    """
    directory = _worker_manager_dir()
    best_sid, best_at = "", ""
    try:
        names = os.listdir(directory)
    except OSError:
        return ""
    for name in names:
        if not name.endswith(".json"):
            continue
        try:
            with open(os.path.join(directory, name), encoding="utf-8") as fh:
                rec = json.load(fh)
        except (OSError, ValueError):
            continue
        if not isinstance(rec, dict) or rec.get("branch") != FLEET_BRANCH:
            continue
        at = str(rec.get("resolved_at") or "")
        if at >= best_at:
            best_sid, best_at = name[: -len(".json")], at
    return best_sid


#: Vault folder names that hold tasks, goals and topics. Both generations are listed so a
#: vault left on the pre-2026-09-13 names (`24 Tasks` / `23 Goals`) still resolves, exactly as
#: `fleet-sessions.py`'s `PROBE_DIRS` does. ⚠️ `PROBE_TOPICS` was the missing third leg: a
#: topic manager's stamp was invisible because its page was never read (see § *A TOPIC
#: manager's scope* in the module docstring).
PROBE_TASKS = ("25 Tasks", "24 Tasks", "tasks")
PROBE_GOALS = ("24 Goals", "23 Goals", "goals")
PROBE_TOPICS = ("23 Topics", "topics")

#: Obsidian's vault root. `SUPERVISOR_VAULTS_ROOT` first, for the same reason the session
#: registry's override exists: a reader pointed at a different root must not silently read
#: this machine's vaults.
VAULTS_ROOT = os.environ.get("SUPERVISOR_VAULTS_ROOT") or os.path.expanduser(
    "~/Documents/Obsidian"
)

_UUID = r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
_CLAUDE_STAMP = re.compile(r'^claude_session_id:\s*["\']?(' + _UUID + r')', re.M)
_SESSION_ENTRY = re.compile(r'^\s*-\s+session_id:\s*["\']?(' + _UUID + r')', re.M)
#: The `# Tasks`-section link reader's pattern. ⚠️ Not used for `goals:` — that declaration
#: has five shapes, and only one of them is a wikilink (see `_goals`).
_WIKILINK = re.compile(r"\[\[([^\]|#]+)")
_TASKS_HEADING = re.compile(r"^# Tasks\s*$", re.M)
_NEXT_HEADING = re.compile(r"^# ", re.M)

#: How much of a TASK page to read before giving up on finding the frontmatter's closing
#: delimiter. Its frontmatter is all this module needs, and task pages carry long `# Progress`
#: tails. Measured 2026-10-29: 35 000 task pages across the configured vaults, so the head is
#: read first and the whole page only when the frontmatter does not close inside it — a
#: truncation loses stamps, and a lost stamp only ever KEEPS a gate (the fail-open direction).
TASK_HEAD_BYTES = 1200

#: How long one keeper answer is believed, in seconds — see `Scope.keeper_of`. A `Scope` lives
#: for a whole arm (up to 30 minutes), and "which manager is live" is exactly the fact that is
#: supposed to change inside one. ⚠️ **This bound is the size of the window in which a gate can
#: be dropped to a manager that has just died**, so it is kept near the filter's own poll
#: period rather than near the arm's length; the price is one resolution per distinct goal
#: list per minute instead of per arm (two probes per rung — measured 2026-11-28 at ~0.2 s for
#: `liveness-oracle.py --check` and ~0.1 s for `manager-liveness --state`).
KEEPER_TTL_SECONDS = 60.0


def _frontmatter(text):
    """The YAML block's text, or "" when the page has none.

    Scopes the stamp regexes to frontmatter: a `- session_id:` line quoted in a task's own
    `# Progress` prose must never be read as a stamp. `fleet-sessions.py` takes the same
    precaution by reading `text[:600]`; this reads the real delimiter so a task with many
    metrics sessions is not truncated mid-block.
    """
    if not text.startswith("---"):
        return ""
    end = text.find("\n---", 3)
    return text[3:end] if end > 0 else ""


_GOALS_DECLARATION = None


class _GoGoalsDeclaration:
    """The shared `goals:` reader, delegating to `claude-wrapper goals-declaration` — the Go
    home of `goals-declaration.py`'s `goal_names()`."""

    def goal_names(self, front):
        try:
            proc = subprocess.run(
                [CLAUDE_WRAPPER, "goals-declaration", "--json", "--frontmatter=" + (front or "")],
                capture_output=True, text=True, timeout=20)
            if proc.returncode != 0:
                return []
            payload = json.loads(proc.stdout or "{}")
            if not isinstance(payload, dict):
                return []
            return [str(name) for name in (payload.get("goals") or [])]
        except (OSError, ValueError, subprocess.SubprocessError):
            return []

    def goal_names_batch(self, fronts):
        """`goal_names()` for many frontmatter blocks in ONE `--batch` call, order-preserving.

        ⚠️ `load()` walks every task page; a process per page would spawn tens of thousands
        of interpreters on the live gate-answer path. The Go verb's `--batch` stream answers
        them in one process, one JSON result per request line.

        Returns `None` on any failure (spawn failure, non-zero exit, unreadable or short
        answer) — NEVER an empty list per page: that would read as "no task declares a goal"
        and narrow a manager's scope, excluding its own workers.
        """
        if not fronts:
            return []
        request = "".join(
            json.dumps({"frontmatter": front or ""}) + "\n" for front in fronts)
        try:
            proc = subprocess.run(
                [CLAUDE_WRAPPER, "goals-declaration", "--batch"],
                input=request, capture_output=True, text=True, timeout=120)
        except (OSError, ValueError, subprocess.SubprocessError):
            return None
        if proc.returncode != 0:
            return None
        lines = (proc.stdout or "").splitlines()
        if len(lines) < len(fronts):
            return None
        out = []
        for index in range(len(fronts)):
            try:
                payload = json.loads(lines[index])
            except ValueError:
                return None
            if not isinstance(payload, dict):
                return None
            out.append([str(name) for name in (payload.get("goals") or [])])
        return out


def _goals_declaration():
    """The shared `goals:` reader — `claude-wrapper goals-declaration`.

    ⚠️ **This module carried its own wikilink-only extractor, and it dropped three of the
    four block/scalar shapes silently.** A bare list item (`goals:` then `    - Some Goal`),
    a plain scalar and a nested list-of-list all returned `[]`, so a foreign page named no
    owner (`owner-unknown` instead of `foreign-goal:<goal>`) and a manager whose own task
    declared its goal that way never widened its scope — its own workers' gates left the
    feed it exists to see.
    """
    global _GOALS_DECLARATION
    if _GOALS_DECLARATION is None:
        _GOALS_DECLARATION = _GoGoalsDeclaration()
    return _GOALS_DECLARATION


def _goals(front):
    """The goal names `goals:` declares, in file order, in every shape the vault writes.

    The parsing is the shared module's. ⚠️ `front` comes from `_frontmatter()`, whose
    `text[3:end]` drops the closing delimiter's newline, so a `goals:` block that is the LAST
    key ends mid-line — the shared reader walks lines rather than requiring a trailing `\\n`,
    which is the shape a previous regex here regressed on.
    """
    return _goals_declaration().goal_names(front)


def _goals_batch(fronts):
    """`_goals()` for many frontmatter blocks in one `claude-wrapper` process."""
    return _goals_declaration().goal_names_batch(fronts)


def _task_links(text):
    """Every `[[...]]` named in a goal page's `# Tasks` list, first link per bullet.

    ⚠️ **The FIRST link on the line, not every link.** A bullet's shape is
    `- [ ] <prose> (→ SC1) — [[The Task]]`, so the first link is the task; a bullet carrying
    two links (a task plus a cross-reference) would otherwise drag the second page into the
    scope, and that failure direction is an own gate excluded.
    """
    match = _TASKS_HEADING.search(text)
    if not match:
        return []
    rest = text[match.end():]
    nxt = _NEXT_HEADING.search(rest)
    section = rest[: nxt.start()] if nxt else rest
    out = []
    for line in section.splitlines():
        if not line.lstrip().startswith("-"):
            continue
        links = _WIKILINK.findall(line)
        if links:
            out.append(links[0].strip())
    return out


def _probe(root, names):
    """Existing probe folders under `root`, as absolute paths."""
    return [os.path.join(root, name) for name in names
            if os.path.isdir(os.path.join(root, name))]


def _dirs_under(root):
    """`(task_dirs, goal_dirs, topic_dirs)` for an explicitly named vault root."""
    return (_probe(root, PROBE_TASKS), _probe(root, PROBE_GOALS),
            _probe(root, PROBE_TOPICS))


def _vault_dirs(explicit=None):
    """`[(task_dirs, goal_dirs, topic_dirs)]` per vault, plus a degradation reason.

    `explicit` is a list of vault ROOTS (a fixture's stub vault, or an operator override).
    When absent the list comes from `vault-cli`'s own config, which is the single source of
    truth for where each vault keeps its tasks, goals and topics; a vault missing from the
    config falls back to the probe names. A failure returns `([], reason)` and the caller
    keeps every gate — never an empty scope that would read as "nothing is mine".
    """
    if explicit:
        out = []
        for root in explicit:
            root = os.path.expanduser(root)
            if not os.path.isdir(root):
                return [], f"vault path does not exist: {root}"
            out.append(_dirs_under(root))
        return out, ""
    try:
        res = subprocess.run(
            ["vault-cli", "--output", "json", "config", "list"],
            capture_output=True, text=True, timeout=10,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return _probe_root(f"vault-cli config list failed: {type(exc).__name__}")
    if res.returncode != 0:
        return _probe_root(f"vault-cli config list exited {res.returncode}")
    try:
        payload = json.loads(res.stdout)
    except ValueError:
        return _probe_root("vault-cli config list returned unparseable JSON")
    if not isinstance(payload, list):
        return _probe_root("vault-cli config list returned something other than a list")
    out = []
    for vault in payload:
        if not isinstance(vault, dict):
            continue
        path = os.path.expanduser(vault.get("path") or "")
        if not path or not os.path.isdir(path):
            continue
        tasks = [os.path.join(path, vault["tasks_dir"])] if vault.get("tasks_dir") else []
        goals = [os.path.join(path, vault["goals_dir"])] if vault.get("goals_dir") else []
        topics = [os.path.join(path, vault["topics_dir"])] if vault.get("topics_dir") else []
        out.append((
            tasks + _probe(path, PROBE_TASKS),
            goals + _probe(path, PROBE_GOALS),
            topics + _probe(path, PROBE_TOPICS),
        ))
    if not out:
        return _probe_root("no configured vault is readable")
    return out, ""


def _probe_root(reason):
    """The fallback: every vault directory under `VAULTS_ROOT`, probed for the folder names.

    ⚠️ **Widening, not guessing, and it is the same fallback `fleet-sessions.py` takes.** A
    `vault-cli` that cannot answer must not turn into "no vault" — that would read as "nothing
    is mine" and exclude on a broken instrument, the failure this module fails open to avoid.
    Probing can only find MORE vaults than the config would, which can only make an own gate
    more likely to stay own. The reason is still reported when the probe finds nothing, so a
    genuinely broken environment is not silent.
    """
    out = []
    try:
        entries = sorted(os.listdir(VAULTS_ROOT))
    except OSError:
        entries = []
    for name in entries:
        path = os.path.join(VAULTS_ROOT, name)
        if not os.path.isdir(path):
            continue
        tasks, goals, topics = _dirs_under(path)
        if tasks or goals or topics:
            out.append((tasks, goals, topics))
    if not out:
        return [], reason
    return out, ""


@dataclass(slots=True)
class Entry:
    """One page a session id is stamped on.

    A value record, not a service: `kind` is `"task"` or `"goal"`, and `goals` is the page's
    own `goals:` list (a goal page carries its own title). `root` is the vault root the page
    was read from — the vault whose goal and topic pages a keeper lookup must read first — and
    `""` when the caller recorded none.
    """

    title: str
    kind: str
    goals: list
    root: str = ""


@dataclass
class Scope:
    """The asking manager's tracked set, and what a session's page says about it.

    `sessions` is `{session_id: [Entry, ...]}`, `goals` is `{goal title: set(task titles)}`,
    `own_titles` is every title in this manager's scope, `self_goals` is the asking session's
    goals (empty when it resolves to a task), and `reason` is `""` when scoped and otherwise
    says why not.
    """

    sessions: dict
    goals: dict
    own_titles: set
    self_goals: list
    reason: str
    manager_scope: bool = False
    #: True only for the registered Fleet Manager. `admission()` admits a card whose stored
    #: `target` is `fleet` for this manager — the routing decision the escalation ladder
    #: already made — and refuses everything else exactly as it does for every other tier.
    is_fleet_manager: bool = False
    #: The asking session's topic titles, when it is a TOPIC manager — `[]` otherwise. Read by
    #: `gate-answer-check.py`'s `manager_subjects()`, so a `topic:<title>` card is recognised as
    #: this manager's own subject instead of escalating at the target clause.
    self_topics: list = field(default_factory=list)
    #: `{session_id: [goal title, ...]}` — the goal pages' `claude_session_id` stamps, i.e.
    #: sessions that are managers by SUBJECT. Read by `gate-owner-filter.py`'s
    #: `_subject_is_manager()` to recognise a manager whose ledger record carries no `role`.
    managers: dict = field(default_factory=dict)
    #: The vault roots this walk covered, so a keeper lookup can re-read one page by name.
    roots: list = field(default_factory=list)
    #: `{vault root: [goal folder names that held a page]}` — what `owner.locate()` is handed
    #: as its `directory`, so a vault whose goals folder carries a name outside the resolver's
    #: own probe list is still read.
    goal_folders: dict = field(default_factory=dict)
    #: `{goal title, lower-cased: [vault roots holding a page of that name]}`.
    goal_homes: dict = field(default_factory=dict)
    #: `{(task root, goals): (expires, (tier, Ownership|None))}` — one keeper answer per
    #: declared goal list, believed for `KEEPER_TTL_SECONDS` and never for the whole arm.
    keepers: dict = field(default_factory=dict)
    #: The ASKING session's ownership verdict (`owner.of_session`), or `None` when no verdict
    #: was resolved (a `--no-scope` run, a `--pane` diagnostic, or a caller that supplied none).
    #:
    #: ⚠️ **This is a second reading of the same resolver, not a second definition.** It exists
    #: because `resolved` cannot answer "am I stood down": an unresolved scope is also what a
    #: worker and a bare session get, and those must keep answering their gates. The gate filter
    #: reads this to stop a stood-down manager's watcher emitting its own workers' gates — the
    #: spend the ownership scope exists to remove.
    self_ownership: object = None
    #: `{session_id: (expires, stood_down_bool)}` — one peer-ownership answer per session,
    #: believed for the filter's own bound. Kept here (not module-global) so it lives and dies
    #: with the arm, and so a test's stub scope never shares a cache with another test's.
    peer_owners: dict = field(default_factory=dict)

    @property
    def resolved(self):
        """True only when the asking session has a page this module could scope.

        ⚠️ **Unresolved means "keep everything", never "nothing is mine".** A manager opened
        outside the vault's stamps (a bare session, a worker, a test harness) would otherwise
        have every gate excluded as foreign — a fleet-wide silence produced by a missing page.
        """
        return bool(self.own_titles)

    def _attributed(self, session_id):
        """The ONE page the gated session is stamped on, or `None`.

        The same read `exclusion()` takes, and the same fail-open: no page, or two pages, is
        unattributed — never a guess.
        """
        entries = self.sessions.get(session_id) or []
        if len({entry.title for entry in entries}) != 1:
            return None
        return entries[0]

    def _keeper_roots(self, entry):
        """The vault roots to ask about `entry`'s goals, the task's own vault first.

        ⚠️ **Only vaults that can answer are asked.** Every root that does not hold the goal
        page still costs the resolver a loop probe and a read of every topic page, and a walk
        covers a dozen vaults — so asking them all multiplied the cost by the vault count for
        an answer only one of them can give. The task's own vault leads because a goal name
        is not unique across vaults (`load()` merges same-named goal pages for that reason),
        and the manager of a same-named goal in another vault is not this row's keeper.
        """
        roots = [entry.root] if entry.root else []
        for goal in entry.goals:
            for root in sorted(self.goal_homes.get(goal.lower(), ())):
                if root not in roots:
                    roots.append(root)
        return roots or list(self.roots)

    def _goal_folder(self, root):
        """The goals folder to name for `root`, or `""` for the resolver's own probe list.

        Named only when exactly one folder under the root held a goal page. With two the
        resolver takes ONE directory per call, so naming either would hide the other's pages;
        its own probe list (`24 Goals`, `23 Goals`, `goals`) is the wider read then.
        """
        folders = self.goal_folders.get(root) or []
        return folders[0] if len(folders) == 1 else ""

    def _task_topics(self, root, entry):
        """The topic whose `## Goals` lists this TASK — the nearest-ancestor rung.

        `docs/session-tiers.md` puts a task's own topic between its goal rungs and the fleet,
        and `fleet-board.py` folds the same edge into `task_topics` from a topic page's
        `## Goals` (`- [[Title]]`, first link only). ⚠️ **The predicate is
        `owner.declaring_topic`, not a second reader** — one home for "which topic declares
        this title", so the gate route and the board cannot disagree.

        ⚠️ **An unreadable topics folder answers no topic**, never `not-owner`: an empty list
        skips this rung and leaves the row on the fleet route, which KEEPS the gate (the
        fail-open direction). Handing the row elsewhere on a failed read is how a second
        writer lands.
        """
        try:
            topic = _owner().declaring_topic(root, entry.title)
        except _owner().Unreadable:
            return []
        return [topic] if topic else []

    def keeper_of(self, session_id, now=None):
        """`(tier, Ownership|None)` for the row — the nearest live manager, or `(None, None)`.

        `(None, None)` is "this row cannot be attributed to a manager" (no page, two pages, a
        page naming neither a goal nor a topic) and the caller keeps its fleet route.
        Otherwise the answer is `owner.keeper_detail()`'s own: the tier that keeps the row
        and the rung that decided it — a `cannot-tell` rung included, which the caller must
        not read as a keeper.

        ⚠️ **EVERY declared goal is handed over, in declaration order — not only the first.**
        `docs/fleet-surface.md` § Which manager owns a subject tries each goal in turn, and
        the worker keep-alive hands the resolver the whole list for the same reason: a task
        whose SECOND goal has a live manager is that manager's row. Passing only `goals[0]`
        would route that row to the fleet here while the keep-alive defers it to the goal
        manager — two answers to one question.

        ⚠️ **A goal-less task is not unattributed when a topic page lists it.** The walk is
        goal → declaring topic → the task's own topic → fleet (`keeper_detail()`'s order), so
        a task carrying no `goals:` is resolved against the topic whose `## Goals` lists it
        before the fleet. Without this rung the row went to the fleet manager while the topic
        manager that declares it sat one level up — the misroute this method's
        `owner-unknown` note described, now closed. The topic rung is tried **only after**
        the goal rungs fall through, so a task with a live goal manager pays no topic read.

        ⚠️ **One answer per row per `KEEPER_TTL_SECONDS`, never per arm.** The resolver costs
        two probes per rung and the filter asks on every row of every poll, so the answer is
        cached — but a `Scope` lives for a whole arm, and an answer pinned that long fails in
        the dangerous direction: a goal manager that dies mid-arm stays the cached keeper,
        every tier above keeps dropping its workers' gates to it, and its own watcher died
        with it, so the gates wake nobody until the re-arm. That is the opposite of the
        residual `load()` documents for the vault walk, which only ever KEEPS a gate. The
        bound makes the takeover reach the topic manager within a minute instead.

        `now` is a monotonic-clock reading, for tests.
        """
        entry = self._attributed(session_id)
        if entry is None:
            return None, None
        now = time.monotonic() if now is None else now
        # A goal-less row is cached by its own title: two such rows share `(root, ())` and
        # would otherwise receive each other's answer.
        key = (entry.root, tuple(entry.goals), entry.title if not entry.goals else "")
        cached = self.keepers.get(key)
        if cached is not None and now < cached[0]:
            return cached[1]
        o = _owner()
        answer = (o.KEEPER_FLEET, None)
        answered = False
        for root in self._keeper_roots(entry):
            tier, own, _ = o.keeper_detail(
                root, goals=list(entry.goals), directory=self._goal_folder(root))
            if tier != o.KEEPER_FLEET:
                answer, answered = (tier, own), True
                break
        tried_topic = False
        if not answered:
            for root in self._keeper_roots(entry):
                topics = self._task_topics(root, entry)
                if not topics:
                    continue
                tried_topic = True
                tier, own, _ = o.keeper_detail(root, task_topics=topics)
                if tier != o.KEEPER_FLEET:
                    answer, answered = (tier, own), True
                    break
        if not entry.goals and not tried_topic:
            # A page naming neither a goal nor a topic is unattributed — `(None, None)`, never
            # a fleet answer, so the caller's own fallback (and its "asks nobody" contract) is
            # unchanged.
            return None, None
        self.keepers[key] = (now + KEEPER_TTL_SECONDS, answer)
        return answer

    def exclusion(self, session_id, self_id):
        """`(exclude?, reason)` for one gated session.

        `reason` is `foreign-goal:<goal>` when the owning page declares one, and
        `owner-unknown` when it declares none. Both are exclusions; neither is a drop from the
        row set — the caller keeps the row and marks it.

        ⚠️ **A topic manager now HAS a scope, so this method starts excluding for one.** The
        hazard is satisfied by construction rather than by the old "walk nothing" rule: a
        member goal's task is in `own_titles`, so it is KEPT here and still reaches
        `keeper_of()`'s topic rung. What this method excludes for a topic manager is only a
        task under a goal the topic does NOT declare — which is foreign to it by definition.
        ⚠️ **The rule that made the old text true still binds:** never exclude a member goal's
        task while that goal's own manager is `not-owner`, because the row would be dropped
        here and never reach the keeper route that hands it to the topic tier. `own_titles`
        is built from the topic's `## Goals` list, not from the goal page's live manager, so
        the two cannot disagree.
        """
        if not self.resolved or not session_id or session_id == self_id:
            return False, ""
        entries = self.sessions.get(session_id) or []
        titles = {entry.title for entry in entries}
        # No page at all, or the id is stamped on two pages: unattributed. Keeping it is the
        # same fail-open every other ownership input takes.
        if len(titles) != 1:
            return False, ""
        entry = entries[0]
        if entry.title in self.own_titles:
            return False, ""
        goal = entry.goals[0] if entry.goals else None
        if goal:
            return True, f"foreign-goal:{goal}"
        return True, "owner-unknown"

    def admission(self, session_id, self_id, target=""):
        """`(admit?, reason)` for one gated session — the fail-CLOSED twin of `exclusion()`.

        ⚠️ **The two answer different questions and therefore take opposite defaults.**
        `exclusion()` asks "may this row be hidden from the feed", where hiding on a failed
        read silences the fleet — so it fails open. This asks "may this manager ANSWER this
        row's gate", where admitting on a failed read is the blanket widening the manager
        contract forbids — so it fails closed. Same four reads, same vault, opposite default;
        a caller that swaps one for the other turns it into the other.

        Admit only when the session resolves to exactly one page whose title is in this
        manager's own scope. Everything else refuses: unresolved scope, no page, two pages, a
        foreign goal, a page declaring none.

        ⚠️ **Two rungs admit on the routing instead of the page.** The registered Fleet
        Manager (`is_fleet_manager`) admits a card whose stored `target` is `fleet` — the
        escalation ladder's own decision — and refuses every other target explicitly, because
        its scope is every goal and the page checks below would otherwise admit any card at
        all. A goal or topic manager admits a card whose stored `target` names its own tier
        (`goal:<a goal it serves>`, `topic:<a topic it serves>`) — the climbed owner: the
        escalation ladder routed the card to this manager, which need not be the worker's
        spawner and may hold no page for the producer.
        """
        if not self.resolved:
            return False, "scope unresolved: %s" % (self.reason or "no page for this manager")
        # ⚠️ Only a MANAGER may answer, and `manager_scope` is the only proof of that: it is
        # set by `load()`'s goal-page and topic-page branches alone. Without it a session
        # stamped on a TASK page — a worker — inherits its goal's whole task set and could
        # answer its siblings' cards. `exclusion()` may keep those rows (it fails open);
        # admission may not.
        if not self.manager_scope:
            return False, "not a manager session — no goal or topic page names %s" % self_id[:8]
        if not session_id:
            return False, "card names no producing session"
        # ⚠️ **EXPLICIT self-refusal, never an inference.** `exclusion()` keeps a manager's own
        # row because the feed must not hide it; admission must refuse it, or the background
        # answerer approves the manager's own parked card — self-approval.
        # ⚠️ This cannot be left to the scope lookup below: a manager session that is ALSO
        # stamped on a task page of its own goal (resumed from a worker role, or recorded in a
        # task's `metrics_sessions`) resolves to `own_titles` and would be admitted there.
        if session_id == self_id:
            return False, "this session's own card — self-approval"
        # THE FLEET TIER — the one rung whose subject IS the routing decision.
        #
        # `pkg/manager-wake-job.go`'s `keeps()` sends a card here only when the escalation
        # ladder stored `target: fleet` (`pkg/escalation-job.go:143`: the goal declared no
        # topic, or the card already climbed). Admitting on that stored target is admitting
        # the routing, never a shape inferred from the producer — and it is the only way the
        # top rung can answer, since a fleet manager is stamped on no task or goal page and
        # therefore has no `own_titles` edge to the producer's page.
        #
        # ⚠️ **Scoped to the target, never blanket.** A card whose target is a goal or topic
        # still runs every page check below, so a fleet manager cannot answer a lower tier's
        # fresh card — only the ones the ladder escalated to it.
        if self.is_fleet_manager:
            if str(target or "") == FLEET_BRANCH:
                return True, "fleet tier: card is targeted %r" % FLEET_BRANCH
            # ⚠️ **Explicit, never inferred.** The fleet branch in `load()` sets `self_goals` to
            # every goal the walk saw, so `own_titles` covers every task — the page checks
            # below would admit ANY card whose producer sits under some goal. That is a wider
            # admission than the routing decision, so it is refused here rather than left to
            # a page lookup that would pass. The fleet manager answers exactly the class the
            # ladder escalated to it, and nothing else.
            return False, ("fleet manager answers only fleet-targeted cards (target %r)"
                           % (target or "unset"))
        # THE CLIMBED OWNER — the rung the escalation ladder routed the card to.
        #
        # `pkg/escalation-job.go` climbs a card `goal:` → `topic:` → `fleet`, and
        # `pkg/manager-wake-job.go`'s `keeps()` wakes the manager whose own tier the stored
        # `target` names (`ownsTier(manager, target)`). That manager did not spawn the worker
        # and may hold no page for the producer (the producer's page may be missing, or sit
        # under another goal), so the spawn-edge and page checks below refuse it — the
        # ownership refusal (`not this session's worker`) this branch closes.
        #
        # ⚠️ **Scoped to the target, never blanket.** `goal:<g>` admits only when `<g>` is in
        # `self_goals` (a goal manager's goal, or a topic manager's declared member goals —
        # the same set `gate-answer-check.py`'s `manager_subjects()` builds for approve
        # cards); `topic:<t>` admits only when `<t>` is in `self_topics`. A `fleet` target
        # belongs to the Fleet Manager alone (handled above), and an operator or unknown
        # target matches nothing — fail closed. Self-approval was refused above.
        if self._own_tier_target(target):
            return True, "climbed tier: card is targeted %r" % target
        entries = self.sessions.get(session_id) or []
        titles = {entry.title for entry in entries}
        if not titles:
            return False, "no vault page stamps %s" % session_id[:8]
        if len(titles) != 1:
            return False, "%d vault pages stamp %s" % (len(titles), session_id[:8])
        entry = entries[0]
        if entry.title in self.own_titles:
            return True, "in this manager's subject: %s" % entry.title
        goal = entry.goals[0] if entry.goals else None
        if goal:
            return False, "foreign-goal:%s" % goal
        return False, "owner-unknown"

    def _own_tier_target(self, target):
        """Whether the stored `target` names this manager's own goal or topic tier.

        The target spellings `attention-controller` `resolveTarget` writes
        (`pkg/attention-target.go:28-30`): `goal:<goal title>` and `topic:<topic title>`.
        `fleet` is the Fleet Manager's tier alone (handled in `admission()` before this
        call), and any other value (`operator`, empty, unknown) matches nothing.
        """
        target = str(target or "")
        if target.startswith("goal:"):
            name = target[len("goal:"):]
            return bool(name) and name in (self.self_goals or ())
        if target.startswith("topic:"):
            name = target[len("topic:"):]
            return bool(name) and name in (self.self_topics or ())
        return False


def _read_task(path):
    """A task page's frontmatter-bearing head, widened when the block does not close in it."""
    try:
        with open(path, encoding="utf-8", errors="replace") as handle:
            head = handle.read(TASK_HEAD_BYTES)
            if head.startswith("---") and head.find("\n---", 3) < 0:
                head += handle.read()
            return head
    except OSError:
        return None


def _walk(task_dirs, goal_dirs, topic_dirs):
    """`(task pages, goal pages, topic pages)` as `(path, text)` pairs.

    ⚠️ **Directories are de-duplicated by realpath.** A vault whose configured `tasks_dir` is
    itself one of the probe names (`private-agent` configures `tasks`, and `tasks` is also a
    probe name) otherwise contributes the same tree twice, which doubled this walk's page
    count in the first cut.

    Task pages are read head-first (`_read_task`); goal and topic pages are read whole,
    because their `# Tasks` / `## Goals` lists sit below the frontmatter and a truncated read
    would silently declare nothing.
    """
    tasks, goals, topics, seen = [], [], [], set()
    for directory in task_dirs:
        real = os.path.realpath(directory)
        if real in seen:
            continue
        seen.add(real)
        for path in glob.glob(os.path.join(directory, "*.md")):
            head = _read_task(path)
            if head is not None:
                tasks.append((path, head))
    for directory, bucket in ((goal_dirs, goals), (topic_dirs, topics)):
        seen = set()
        for d in directory:
            real = os.path.realpath(d)
            if real in seen:
                continue
            seen.add(real)
            for path in glob.glob(os.path.join(d, "*.md")):
                try:
                    with open(path, encoding="utf-8", errors="replace") as handle:
                        bucket.append((path, handle.read()))
                except OSError:
                    continue
    return tasks, goals, topics


def load(self_id, vault_paths=None, ownership=None):
    """Build the `Scope` for `self_id`, or one whose `reason` says why it could not.

    Never raises, and never returns a scope that would exclude on a failed read.

    ⚠️ **`ownership` is this module's ownership input, and it is resolved by `scripts/owner.py`
    — never here.** A goal page's `claude_session_id` names WHICH session serves that goal; it
    does not say whether that session still owns it. Only a `not-owner` verdict (a deliberate
    stand-down, or a session that is gone) drops the stamp, and it drops it into the unresolved
    branch — which excludes NOTHING, the fail-open direction. A `cannot-tell` verdict keeps the
    scope exactly as it was, for the same reason.
    """
    # ⚠️ Checked BEFORE the walk. A `--pane` diagnostic with no `--self` cannot be scoped,
    # and the walk is ~7 s over 35 000 pages — paying it to learn a fact already known is the
    # one cost this input must not add to a call that never asked for it.
    if not self_id:
        return Scope({}, {}, set(), [], "no --self session id supplied")
    dirs, reason = _vault_dirs(vault_paths)
    if reason:
        return Scope({}, {}, set(), [], reason)

    task_pages, goal_pages, topic_pages = _walk(
        [d for triple in dirs for d in triple[0]],
        [d for triple in dirs for d in triple[1]],
        [d for triple in dirs for d in triple[2]],
    )
    if not task_pages and not goal_pages and not topic_pages:
        return Scope({}, {}, set(), [], "no task, goal or topic page found in any configured vault")

    # ⚠️ **A vault ROOT, derived from the folders this walk already probed.** The keeper lookup
    # re-reads one page by name through `owner.py`, whose `locate()` joins root + folder name,
    # and `dirname("…/25 Tasks")` is the root. Deriving it here rather than threading a new
    # return value through `_vault_dirs()` keeps that function's contract unchanged.
    roots = sorted({os.path.dirname(d)
                    for tasks, goals_, topics in dirs for d in (tasks + goals_ + topics)})

    sessions, goals, managers, declaring = {}, {}, {}, {}
    goal_homes, goal_folders = {}, {}
    #: `{topic title: [member goal titles]}` — a topic page's `## Goals` list, read by
    #: `owner.declared_goals` so the edge has ONE parser. A topic owns no tasks of its own.
    topics = {}
    #: `{session id: [topic titles]}` — the topic pages' `claude_session_id` stamps.
    topic_managers = {}

    def stamp(session_id, entry):
        bucket = sessions.setdefault(session_id, [])
        if all(other.title != entry.title for other in bucket):
            bucket.append(entry)

    task_fronts = [_frontmatter(text) for _, text in task_pages]
    declared_batch = _goals_batch(task_fronts)
    if declared_batch is None:
        # A failed `goals-declaration` read is NOT "no task declares a goal": that narrows
        # every manager's scope and excludes its own workers. Return an unresolved scope,
        # which excludes NOTHING — the fail-open direction `load()` promises.
        return Scope({}, {}, set(), [], "claude-wrapper goals-declaration --batch failed")
    for (path, _text), front, declared in zip(task_pages, task_fronts, declared_batch):
        if not front:
            continue
        title = os.path.splitext(os.path.basename(path))[0]
        entry = Entry(title, "task", declared, os.path.dirname(os.path.dirname(path)))
        for goal in declared:
            declaring.setdefault(goal, set()).add(title)
        match = _CLAUDE_STAMP.search(front)
        if match:
            stamp(match.group(1), entry)
        for session_id in _SESSION_ENTRY.findall(front):
            stamp(session_id, entry)

    for path, text in goal_pages:
        title = os.path.splitext(os.path.basename(path))[0]
        # MERGE, never overwrite. `goals` is keyed by page basename and every `private-*` /
        # `seibert-*` vault carries a `24 Goals/…` tree, so a shared basename is routine.
        # Overwriting let the last vault's `# Tasks` replace -- or, with no `# Tasks`
        # heading, WIPE -- the set `own_titles` is built from, so an own task linked only
        # from the first vault's page was EXCLUDEd as foreign. That is the fleet-silence
        # direction this module exists to prevent. `declaring` merges and `managers`
        # appends for the same reason; this walk was the one that did not.
        goals.setdefault(title, set()).update(_task_links(text))
        # WHERE the page lives, for the keeper lookup: which vault to ask, and under which
        # folder name. Recorded from the pages this walk actually read, so a folder that
        # exists and holds no goal is never named.
        folder = os.path.dirname(path)
        home = os.path.dirname(folder)
        homes = goal_homes.setdefault(title.lower(), [])
        if home not in homes:
            homes.append(home)
        goal_folders.setdefault(home, set()).add(os.path.basename(folder))
        front = _frontmatter(text)
        if front:
            # `claude_session_id` is the only field a goal page records its manager in.
            # The retired-key fallback was removed once every page in both vaults was
            # migrated, so a page carrying only the retired key now
            # resolves to no manager — which is the correct answer, since nothing writes it.
            match = _CLAUDE_STAMP.search(front)
            if match:
                managers.setdefault(match.group(1), []).append(title)

    for path, text in topic_pages:
        title = os.path.splitext(os.path.basename(path))[0]
        # MERGE, never overwrite — the same reason `goals` merges: a topic title is not unique
        # across vaults, and overwriting would WIPE the first vault's member list, which is the
        # fleet-silence direction.
        topics.setdefault(title, set()).update(_owner().declared_goals(text))
        front = _frontmatter(text)
        if front:
            match = _CLAUDE_STAMP.search(front)
            if match:
                topic_managers.setdefault(match.group(1), []).append(title)

    own_titles, self_goals, self_topics, why, manager = set(), [], [], "", False
    #: True only for the registered Fleet Manager — the top rung, which `admission()` must
    #: admit for a `fleet`-targeted card or the escalation ladder climbs to a tier that
    #: cannot answer. See the branch below.
    fleet_scope = False
    #: The asking session's ownership verdict, carried out on the Scope so a reader can tell
    #: "stood down" from "never scoped" — `resolved` cannot (see `Scope.self_ownership`).
    resolved_ownership = ownership
    if self_id in managers:
        stamped = sorted(set(managers[self_id]))
        # THE OWNERSHIP READ — one per `load()`, never per page, and only for the asking
        # session (a task page's stamp names a worker, which is not a manager at all).
        o = ownership if ownership is not None else _owner().of_session(self_id)
        resolved_ownership = o
        if o.verdict == _owner().NOT_OWNER:
            why = (
                f"session {self_id[:8]} is stamped as the manager of "
                f"{', '.join(stamped)} but is not an owner ({o.reason})"
            )
        else:
            self_goals, manager = stamped, True
    elif self_id in topic_managers:
        # A TOPIC manager's scope is the union of its member goals' scopes — a topic owns no
        # tasks, its only edge to work is `## Goals`, so the transitive closure over those
        # goals is the only scope that is both non-empty and non-inventing. The same ownership
        # read as the goal branch: a stamp names a candidate, `owner.py` says whether it still
        # owns. ⚠️ A session stamped as BOTH a goal and a topic manager takes the goal branch —
        # its goal scope is the narrower, already-proven one.
        stamped_topics = sorted(set(topic_managers[self_id]))
        o = ownership if ownership is not None else _owner().of_session(self_id)
        resolved_ownership = o
        if o.verdict == _owner().NOT_OWNER:
            why = (
                f"session {self_id[:8]} is stamped as the manager of topic "
                f"{', '.join(stamped_topics)} but is not an owner ({o.reason})"
            )
        else:
            self_topics = stamped_topics
            # ⚠️ **Case-folded join, because Obsidian resolves `[[link]]` case-insensitively.**
            # `owner.declares()` already states the rule ("`[[my goal]]` against `My Goal.md`
            # DOES declare it; a case-sensitive test would card a covered manager") and
            # case-folds for it. This join is the second reader of that same edge, so it must
            # fold too: `goals` is keyed by the goal page's basename, while `declared_goals`
            # returns the wikilink text verbatim. A topic page writing `[[my goal]]` would
            # otherwise resolve NO member goal, and the answerability this change exists to
            # add would silently not fire — an under-resolve, which is the failure direction
            # this module must never take.
            canon = {title.casefold(): title for title in goals}
            self_goals = sorted({canon.get(goal.casefold(), goal)
                                 for topic in stamped_topics
                                 for goal in topics.get(topic, ())})
            manager = True
    elif self_id and self_id == fleet_manager_sid():
        # THE FLEET TIER — the top rung of the escalation ladder, and the one that absorbs
        # the classes no lower manager owns: `pkg/escalation-job.go:143` climbs `goal:` →
        # `fleet` when the goal declares no topic, and `pkg/manager-wake-job.go`'s
        # `keeps()` then routes that card to this manager ALONE.
        #
        # ⚠️ **Without this branch the ladder climbed to a tier `admission()` refuses by
        # construction.** The fleet manager is stamped on no task or goal page, so it fell
        # to the `else` below, `manager_scope` stayed False, and every card it was woken
        # for escalated — the manager did its part and the answerer refused. Measured
        # 2026-12-14: 68 of 70 gate-answer verdicts for the fleet manager escalated, 47 of
        # them on exactly `not this session's worker; scope unresolved`.
        #
        # Its scope is every goal the vault walk saw: the fleet is the catch-all, so a
        # narrower set would reproduce the same silence one rung down. This widens nothing
        # blanket — `admission()` still admits a card only when its stored `target` is
        # `fleet` (see `is_fleet_manager` there), which is the routing decision, not a
        # shape the answerer infers.
        self_goals = sorted(goals)
        # ⚠️ `manager`, NOT `manager_scope`: the constructor takes the positional `manager`
        # arg, which `Scope.__init__` stores as `manager_scope`. Assigning a local named
        # `manager_scope` sets nothing and left `admission()` refusing every fleet card —
        # the whole fix was a no-op until the bot review caught it.
        manager = True
        fleet_scope = True
    else:
        entries = sessions.get(self_id) or []
        titles = {entry.title for entry in entries}
        if len(titles) != 1:
            why = (
                f"session {self_id[:8]} is stamped on {len(titles)} pages"
                if titles
                else f"session {self_id[:8]} is stamped on no task or goal page"
            )
        elif entries[0].kind == "goal":
            self_goals = [entries[0].title]
        else:
            own_titles.add(entries[0].title)
            self_goals = list(entries[0].goals)

    if not why:
        # A topic manager's own topic is part of its scope, so a card targeted `topic:<title>`
        # resolves here as well as one targeted at a member goal.
        own_titles |= set(self_topics)
        for goal in self_goals:
            own_titles.add(goal)
            own_titles |= goals.get(goal, set())
            own_titles |= declaring.get(goal, set())
        if not own_titles:
            why = (
                f"session {self_id[:8]} resolves to "
                f"{self_goals[0] if self_goals else 'a page'} with no tasks"
            )

    return Scope(
        sessions, goals, own_titles, self_goals, why, manager, roots=roots,
        managers=managers,
        goal_folders={root: sorted(names) for root, names in goal_folders.items()},
        goal_homes=goal_homes,
        self_ownership=resolved_ownership,
        self_topics=self_topics,
        is_fleet_manager=fleet_scope,
    )


def main(argv=None):
    import argparse

    parser = argparse.ArgumentParser(description="Which goal a session belongs to.")
    parser.add_argument("--self", dest="self_id", required=True)
    parser.add_argument(
        "--vault", action="append", default=[],
        help="vault ROOT to read instead of vault-cli's config (repeatable)",
    )
    parser.add_argument("--json", action="store_true", help="dump the scope as JSON")
    parser.add_argument(
        "--session", action="append", default=[],
        help="attribute one session (repeatable)",
    )
    args = parser.parse_args(argv)

    scope = load(args.self_id, args.vault or None)
    if args.json:
        json.dump(
            {
                "self_goals": scope.self_goals,
                "self_topics": scope.self_topics,
                "own_titles": sorted(scope.own_titles),
                "reason": scope.reason,
                "sessions": {
                    session_id: [
                        {"title": entry.title, "kind": entry.kind, "goals": entry.goals}
                        for entry in entries
                    ]
                    for session_id, entries in scope.sessions.items()
                },
            },
            sys.stdout, indent=2,
        )
        print()
        return 0

    if not scope.resolved:
        print(f"SCOPE  unresolved: {scope.reason} — every gate emits", file=sys.stderr)
        return 0
    print(
        f"SCOPE  goals: {len(scope.self_goals)}  own titles: {len(scope.own_titles)}  "
        f"sessions: {len(scope.sessions)}"
    )
    for session_id in args.session:
        excluded, reason = scope.exclusion(session_id, args.self_id)
        print(f"{session_id[:8]}  {'excluded ' + reason if excluded else 'own'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
