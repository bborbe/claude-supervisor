#!/usr/bin/env python3
"""The fleet tier's worker keep-alive: did this worker's session die, and may we resume it?

Which workers the fleet round keeps, and which fall to a goal manager's auto-resume gate, is
`docs/session-tiers.md` § Keep-alive. Before this script, `agents/fleet-drive.md` reported a
worker whose session simply died to the operator and left it dead.

⚠️ **This is not `claude-wrapper stuck-heal`.** That ladder heals a *stuck* headless worker — one
whose permission channel died while the session lives — and its two rungs (resume headless,
then reopen as a tab) stay exactly as they are. This script covers the other shape: the
session is **gone**. The two are disjoint populations and neither replaces the other.

⚠️ **`scripts/restart-worker.py` is a third, different act** — it kills and resumes a LIVE,
idle session whose loaded code is stale. It refuses `busy-target` and `headless-target`, and
it never applies to a dead session, which has no pid left to kill.

The first line of stdout is the verdict, one token:

  jump          a live session — hand the operator the pane
  resume        the recorded id is ABSENT; resume it with `/supervisor:open --task`
  crash-loop    the resume cap is spent; stop resuming and hand the row to the fleet round
  cannot-tell   the probe could not decide, or the task records no id; report, never act

⚠️ **`/supervisor:open --task` resumes the recorded id in place** (`docs/session-tiers.md`
§ Keep-alive).

⚠️ **The cap counts close→resume cycles, not a time window.** It used to count resumes inside
a 30-minute window, so a loop that closed and resumed every ~40 minutes never tripped it while
a healthy burst of resumes did. The count now resets only on **progress** — an open box ticked,
a new `# Progress` entry, or a new commit on the task's `repo:` branch — so three cycles with
no progress stop the loop however far apart they are.

⚠️ **The cap counts only resumes that took** — `--record-resume` refuses an id the liveness
instrument does not read `LIVE`, so a resume that never landed does not arm the cap against
its own retry. Store: `~/.claude/state/manager-resumes/<vault>/worker--<slug>.json`, beside
the manager caps and deliberately not on the task page.

⚠️ **A crash loop posts no attention card.** The card recommended `keep stopped`, and a
crash-looping row is already stopped, so it asked the operator to ratify the no-op the system
performs on its own — 189 cards in 24 h, none of them answered. `post_card()` refuses a card
whose recommendation equals the row's current state, so the mint is suppressed for every row.
**The `crash-loop:` row in this leg's hand-back is the channel**: a task with a resolvable goal
page is manager-owned even when that goal's manager is dead right now, and a fleet-tier row is
this leg's own. This deliberately supersedes the routing #1056 (v0.362.9) added for a task with
no resolvable goal page — that card is a no-op whatever the row's parentage.
"""

from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import time
from datetime import datetime

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


#: `defer_date` is an instant, not a date — see `defer-date.py`.
defer_date = _load("defer_date", "defer-date.py")

TASKS_DIR = "25 Tasks"
RESUME_CAP = 3
TERMINAL = {"completed", "aborted"}
#: A parked worker is not a dead one. `hold`/`blocked` is a deliberate pause, `human_review`
#: is waiting on the operator, `todo` is the operator's approval boundary, and `done` is
#: finished — resuming any of them would undo a decision rather than recover from a death.
#: `phase: done` is listed because `agents/goal-drive.md` treats it as terminal while `status`
#: may still read `in_progress`.
PARKED_STATUS = {"hold", "blocked"}
PARKED_PHASE = {"human_review", "todo", "done"}

#: The task tier's deliberate-stop marker, written by `scripts/task-standdown.py` when
#: `/supervisor:stop` runs from a worker. ⚠️ **This is the restart half of the crash-vs-stop
#: distinction, and without it the marker only closed the *reopen* path.** Before this read
#: existed, a worker the operator stopped and whose process then died was resumed on the
#: next keepalive sweep — the marker was on the page and nothing here looked at it.
#: The verdict is `scripts/standdown-order.py`'s, shared with `open-queue.is_stopped()`
#: so the two readers cannot drift: a row the operator re-flagged after its stop is NOT
#: stopped, and this leg may resume it.
standdown_order = _load("standdown_order", "standdown-order.py")


def is_stopped(fm: str) -> bool:
    """The stand-down marker's ordering verdict for this page — see `standdown-order.py`."""
    return standdown_order.is_stopped(fm, _keepalive().scalar)


_KEEPALIVE = None


def _keepalive():
    """`scripts/topic-keepalive.py` loaded as a module — the filename is not importable.

    Cached on purpose: the helpers (`session_verdict`, `state_path`) are the seams a test
    patches, and a fresh module per call would silently ignore every patch.
    """
    global _KEEPALIVE
    if _KEEPALIVE is None:
        path = os.path.join(REPO, "scripts", "topic-keepalive.py")
        spec = importlib.util.spec_from_file_location("topic_keepalive", path)
        _KEEPALIVE = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(_KEEPALIVE)
    return _KEEPALIVE


_OWNER = None


def _owner():
    """`scripts/owner.py` loaded as a module — the ONE ownership definition.

    ⚠️ **This file must not decide ownership itself.** Its predecessor, `goal_manager_live()`,
    read a goal page's `claude_session_id` and the session's liveness verdict and nothing else,
    so a goal manager stood down with `/supervisor:stop` — session `LIVE`, loop `STOPPED` —
    still counted as an owner, and the worker it "owned" was kept by nobody: the fleet leg
    deferred to the goal tier, and the goal round is exactly what stopped.
    """
    global _OWNER
    if _OWNER is None:
        spec = importlib.util.spec_from_file_location(
            "owner", os.path.join(REPO, "scripts", "owner.py"))
        _OWNER = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(_OWNER)
    return _OWNER


def state_path(vault: str, task: str) -> str:
    return _keepalive().state_path(vault, task, "worker")


def open_boxes(text: str) -> int:
    """Unchecked `- [ ]` / `- [/]` boxes — a task with none has nothing left to do."""
    n = 0
    for line in text.splitlines():
        stripped = line.strip()
        if stripped.startswith("- [ ]") or stripped.startswith("- [/]"):
            n += 1
    return n


def _progress_section(text: str) -> str:
    """The body of the `# Progress` section, or "" when the page has none."""
    out = []
    inside = False
    for line in text.splitlines():
        if line.startswith("# "):
            inside = line.strip().lower() == "# progress"
            continue
        if inside:
            out.append(line)
    return "\n".join(out).strip()


def progress_signature(text: str) -> tuple:
    """(open boxes, hash of the `# Progress` section) — the file-side progress signal."""
    return (open_boxes(text),
            hashlib.sha256(_progress_section(text).encode("utf-8")).hexdigest())


def load_state(path: str) -> dict:
    """The worker resume store: `{"resumes": [epoch...], "progress": {...}}`.

    ⚠️ A legacy store holds only `{"resumes": [...]}` and is read with `progress: None`, so
    a task already in a crash loop keeps counting until it makes progress — the honest
    reading, not a silent reset.
    """
    try:
        with open(path, encoding="utf-8") as fh:
            data = json.load(fh)
    except (OSError, ValueError):
        return {"resumes": [], "progress": None}
    if not isinstance(data, dict):
        return {"resumes": [], "progress": None}
    resumes = data.get("resumes")
    if not isinstance(resumes, list):
        resumes = []
    progress = data.get("progress")
    if not isinstance(progress, dict):
        progress = None
    return {"resumes": [float(x) for x in resumes if isinstance(x, (int, float))],
            "progress": progress}


def save_state(path: str, state: dict) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(state, fh)
    os.replace(tmp, path)


def repo_head(fm: str) -> str:
    """HEAD sha of the task's `repo:` checkout, or "" when it names none / cannot be read.

    ⚠️ The commit signal requires a **local** checkout path (`~` expanded). A URL, a bare
    repo name, or an absent path returns "" and the commit signal is inert for that task.
    """
    repo = _keepalive().scalar(fm, "repo")
    if not repo:
        return ""
    try:
        return subprocess.check_output(
            ["git", "-C", os.path.expanduser(repo), "rev-parse", "HEAD"],
            stderr=subprocess.DEVNULL, text=True).strip()
    except (OSError, subprocess.SubprocessError):
        return ""


def made_progress(prev: dict, signature: tuple, head: str) -> bool:
    """Did the task advance since the last recorded resume?

    Progress is an open box ticked, a new `# Progress` entry, or a new commit on the task's
    branch. A first record (no `prev`) is NOT progress — it only sets the baseline, so a task
    that has never been resumed does not start with a free reset.
    """
    if not prev:
        return False
    if signature[0] < prev.get("open_boxes", signature[0]):
        return True
    if signature[1] != prev.get("progress_hash", ""):
        return True
    if head and head != prev.get("head_sha", ""):
        return True
    return False


def card_is_noop(recommend: str, current: str) -> bool:
    """Whether a card's recommended option is the state the system is already in.

    One predicate, used by `post_card()` and by the tests that stub it, so the guard cannot
    be bypassed by a stub that appends unconditionally.
    """
    return recommend == current


def post_card(task: str, spent: int, recommend: str = "keep stopped",
              current: str = "keep stopped") -> None:
    """Post ONE attention card for a crash loop (`dedup_key` `crash-loop:<slug>`).

    ⚠️ **A card whose recommended option equals the row's current state is not posted.**
    `keep stopped` is the recommendation, and a crash-looping row is already stopped, so the
    card asked the operator to ratify the no-op the system performs on its own: 189 of them
    in 24 h, not one answered. The routing it used to carry is the `crash-loop:` row in the
    fleet leg's hand-back, which still fires.

    ⚠️ **This supersedes #1056 (v0.362.9), deliberately.** That change routed a task with no
    resolvable goal page to the operator, on the reasoning that "the operator is the only
    decision left". The card is a no-op whatever the row's parentage, so the routing is
    withdrawn for all of them; a genuinely dangling `goals:` link is its own question, not
    this card's.

    `recommend`/`current` are parameters rather than constants so the guard is a filter and
    not a blanket suppression: a card whose recommendation differs from the current state
    still posts, and the tests pin both directions.

    Best-effort: a missing `attention-ask.py` must not turn a crash-loop verdict into a
    traceback, so the failure is swallowed and the verdict still stands.
    """
    if card_is_noop(recommend, current):
        return
    slug = _keepalive().base_slug(task)
    script = os.path.join(HERE, "attention-ask.py")
    if not os.path.exists(script):
        return
    try:
        subprocess.run(
            [sys.executable, script, "post",
             "--dedup-key", f"crash-loop:{slug}",
             "--payload", (f"WORKER CRASH-LOOP: {task} — {spent} resumes with no progress. "
                           f"Resume anyway?"),
             "--option", "keep stopped", "--option", "resume anyway",
             "--recommend", recommend, "--interrupt-class", "pick"],
            check=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=30)
    except (OSError, subprocess.SubprocessError):
        pass


def read_task(vault: str, dirname: str, task: str):
    """`(path, text)` for the task page, or `(None, None)` when it is absent."""
    directory = os.path.join(vault, dirname or TASKS_DIR)
    try:
        for entry in os.listdir(directory):
            if entry.lower() == task.lower() + ".md":
                path = os.path.join(directory, entry)
                with open(path, encoding="utf-8") as fh:
                    return path, fh.read()
    except OSError:
        pass
    return None, None


def declared_goals(fm: str) -> list:
    """The goal names this task's `goals:` declares, in order.

    `goals:` is a YAML list, so `scalar` cannot read it. Scope the scan to that key's own
    block: a wikilink in ANY other frontmatter field (a `themes:` or a stray `related:`)
    would otherwise match a page with a live manager and silently skip a dead worker.
    """
    block = re.search(r"^goals:[ \t]*(.*(?:\n[ \t-].*)*)", fm, re.MULTILINE)
    if not block:
        return []
    return [name.strip() for name in re.findall(r"\[\[([^\]|]+)", block.group(1))]


def _no_owner_note(fell: list, outcome: str = "this leg keeps it") -> str:
    """`"; declared goal … → not-owner (…)"` for every goal that resolved no owner, or `""`.

    ⚠️ **It is appended to the reason line, never printed as its own line** — callers take
    `lines[:2]`, so a third line never reaches the operator (`the wrapper's keep-alive tick`).
    A declared `goals:` link whose page is missing resolves `not-owner` and would otherwise be
    invisible: the row looks goal-less and this leg resumes it with nothing said. `detail`
    names the subject (`no page for <subject> under <branch>` from `owner.py`), so a dangling
    link stays distinguishable from a stood-down manager (`loop-stopped`, with the session id
    the page still records) and from a crashed one (`session-absent`).

    `fell` is `owner.keeper_detail()`'s own third element — the goals whose manager read
    `not-owner`, or a `cannot-tell` whose cause handed the row up (`owner.HANDS_UP`) — so this
    note never walks the chain a second time.

    ⚠️ **The closing clause says what became of the row, so the caller supplies it.** The
    note rides on a `jump` and a `cannot-tell` as well as on a `resume`: a goal manager that
    stood down under a live topic manager is a `jump` to the topic. Ending that line with
    "this leg keeps it" said the opposite of the verdict printed above it.
    """
    parts = []
    for goal, own in fell:
        parts.append(f"{goal} (goal manager {own.session_id or 'none recorded'}) → "
                     f"{own.verdict} ({own.reason}: {own.describe()})"
                     + (f"; {own.detail}" if own.detail else ""))
    if not parts:
        return ""
    return ("; declared goal with no owner: " + " / ".join(parts)
            + f" — its own goal manager does not own this row, so {outcome}")


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--vault", required=True, help="the vault ROOT path")
    ap.add_argument("--task", required=True)
    ap.add_argument("--dir", help="override the task directory (a vault may rename `25 Tasks`; "
                                  "read it from `vault-cli config list`)")
    ap.add_argument("--goals-dir", default="24 Goals",
                    help="where the goal pages live, for the ownership check")
    ap.add_argument("--record-resume", metavar="SESSION_ID",
                    help="record a resume that the liveness instrument confirmed LIVE")
    ap.add_argument("--now", type=float, help="epoch seconds (tests only)")
    a = ap.parse_args(argv)

    k = _keepalive()
    now = a.now if a.now is not None else time.time()
    vault = os.path.abspath(os.path.expanduser(a.vault))
    path = state_path(vault, a.task)

    if a.record_resume:
        if k.session_verdict(a.record_resume) != "LIVE":
            print("cannot-tell")
            print(f"resume {a.record_resume} is not LIVE; the cap is not armed against a retry")
            return 1
        task_file, text = read_task(vault, a.dir, a.task)
        state = load_state(path)
        if task_file is None:
            # No page to measure progress against: count the resume with no progress signal.
            state["resumes"] = state["resumes"] + [now]
            save_state(path, state)
            print("recorded")
            return 0
        fm = k.frontmatter(text)
        signature = progress_signature(text)
        head = repo_head(fm)
        if made_progress(state.get("progress"), signature, head):
            state["resumes"] = [now]
        else:
            state["resumes"] = state["resumes"] + [now]
        state["progress"] = {"open_boxes": signature[0], "progress_hash": signature[1],
                             "head_sha": head, "recorded_at": now}
        save_state(path, state)
        print("recorded")
        return 0

    task_file, text = read_task(vault, a.dir, a.task)
    if not task_file:
        directory = os.path.join(vault, a.dir or TASKS_DIR)
        print("cannot-tell")
        print(f"no task page at {directory}/{a.task}.md")
        return 1
    fm = k.frontmatter(text)

    status = k.scalar(fm, "status")
    if status in TERMINAL:
        print("jump")
        print(f"task is {status}; nothing to resume")
        return 0
    # ⚠️ **Ahead of the parked check and of every derived state**, on the same footing as
    # `TERMINAL`: the operator ended this row deliberately, so a dead process is not a
    # death to recover from. Placed before `defer_date` for the reason `guards()` places it
    # before `blocked` — a stop outranks a derived state, and a row that is both stopped
    # and deferred must read `stopped` rather than reappear when the defer expires.
    if is_stopped(fm):
        print("jump")
        print("task is stopped by the operator; a stop is not a death")
        return 0
    phase = k.scalar(fm, "phase")
    if status in PARKED_STATUS or phase in PARKED_PHASE:
        print("jump")
        print(f"task is parked (status {status}, phase {phase}); a park is not a death")
        return 0
    # The same instant the resume window is measured at, so an injected `--now`
    # (the suite's clock) moves the defer guard with it.
    state, reason = defer_date.defer_state(
        k.scalar(fm, "defer_date"), datetime.fromtimestamp(now).astimezone()
    )
    if state == "invalid":
        # Not "due now": an unreadable defer parks the row rather than earning a resume.
        print("jump")
        print(f"{reason} — a defer this script cannot read is not an invitation to resume")
        return 0
    if state == "deferred":
        print("jump")
        print(f"task is deferred to {defer_date.display(k.scalar(fm, 'defer_date'))}; "
              "a snooze is not a death")
        return 0
    if open_boxes(text) == 0:
        print("jump")
        print("no open boxes; the worker has nothing left to drive")
        return 0

    # ONE resolver decides the keeper: `owner.keeper_detail()` walks goal manager →
    # declaring topic → fleet, so this leg defers to whichever tier owns the row rather than
    # re-deriving the goal tier from the goal pages alone. `owner.keeper_for()` is the
    # tier-only view of the same walk. `fell` is the goals whose own manager read `not-owner` —
    # carried on the reason line so a dangling link stays visible.
    # ⚠️ **The task's OWN topic is the last rung, and it has to be handed in.** Without it a
    # goal-less task listed directly under a live topic manager falls to the fleet and is
    # resumed here — the topic manager that sits right above it never sees the row. A unit
    # test that supplies `task_topics` itself cannot catch that, so the value comes from the
    # page, not from the caller's convenience.
    # `declaring_topic()` is the cheap reader: it scans topic pages only, never the whole
    # vault, so this adds no index build to a per-tick script.
    # ⚠️ **A topic page that cannot be read is `cannot-tell`, never "no topic".** An absent
    # topics folder is a known absence and `declaring_topic()` answers `""` for it; it raises
    # only when a folder or page exists and the read failed. Reading that as "no topic" would
    # drop the rung and resume a worker whose live topic manager was merely unreadable.
    try:
        own_topic = _owner().declaring_topic(vault, a.task)
    except _owner().Unreadable as err:
        print("cannot-tell")
        print(f"the task's own topic could not be read ({err}); an undecidable owner read "
              f"never hands the worker to the fleet leg")
        return 1
    tier, own, fell = _owner().keeper_detail(
        vault, goals=declared_goals(fm),
        task_topics=[own_topic] if own_topic else [],
        directory=a.goals_dir)
    lower = tier in (_owner().KEEPER_GOAL, _owner().KEEPER_TOPIC)
    label = "goal manager" if tier == _owner().KEEPER_GOAL else "topic manager"
    if not lower:
        outcome = "this leg keeps it"
    elif own.is_cannot_tell:
        # A SLEEPING goal manager is a definite fact — date-gated, re-arming at its instant —
        # not an undecidable read, so its row is not "handed to nobody": it is waiting on its
        # own clock. The other `cannot-tell` causes are failed reads and stay undecidable.
        if own.reason == "loop-sleeping":
            outcome = f"the {label} is deliberately not running and re-arms at its instant"
        else:
            outcome = f"the walk stopped at an undecidable {label} and the row was handed to nobody"
    else:
        outcome = f"the live {label} keeps it"

    def say(word: str, why: str) -> None:
        """The verdict on line 1; its reason — with any `not-owner` goal answers appended — on
        line 2.

        ⚠️ **Exactly TWO lines, never a third.** Callers read line 1 as the action and line 2 as
        the reason, and `the wrapper's keep-alive tick` slices `lines[:2]` into one TSV row —
        a third line is discarded before the operator ever sees it. So a `not-owner` answer (a
        declared `goals:` link whose page is missing, otherwise invisible: the row looks
        goal-less and is resumed with nothing said about the broken link) rides on line 2
        rather than below it. The detail names the page, so a dangling link and a stood-down
        manager stay distinguishable.
        """
        print(word)
        print(why + _no_owner_note(fell, outcome))

    # ⚠️ **A live LOWER tier defers the row, and that is the no-double-drive rule.** The
    # goal manager resumes its own workers; when it is gone the topic manager that declares the
    # goal takes them over, and this fleet leg still does not act. Only the `fleet` answer
    # licenses a resume here — the same verdict `docs/session-tiers.md` § Keep-alive states.
    if lower:
        who = "the goal round" if tier == _owner().KEEPER_GOAL else "the topic round"
        # ⚠️ A goal whose ownership could not be decided is NOT "no owner". `not-owner` is what
        # licenses this leg to resume; answering it on a read that failed is the second writer
        # the whole keep-alive exists to prevent — here, a fleet resume of a worker whose
        # manager is merely unmeasurable. `keeper_detail` stops the walk at a `cannot-tell`
        # rung (except a cause that proves no keeper is running, `owner.HANDS_UP`), so the
        # tier above is never asked and this is the only place it surfaces.
        if own.is_cannot_tell:
            # A SLEEPING goal manager is a definite fact, not a failed read: it is date-gated
            # and re-arms at its instant, so its workers are deliberately not running now.
            # Report that, rather than the generic "undecidable … handed to nobody" — the row
            # is not orphaned, it is waiting on its own clock.
            if own.reason == "loop-sleeping":
                say("cannot-tell",
                    f"{label} {own.session_id or '(none recorded)'} is deliberately not running "
                    f"({own.reason}: {own.detail or 'date-gated'}); its instant re-arms it — "
                    f"not handed to the fleet leg")
            else:
                say("cannot-tell",
                    f"{label} {own.session_id or '(none recorded)'} → {own.verdict} "
                    f"({own.reason}: {own.describe()}); an undecidable owner read never hands the "
                    f"worker to the fleet leg")
            return 1
        say("jump", f"{label} {own.session_id} is an owner ({own.describe()}); "
                    f"{who} resumes it")
        return 0
    if tier != _owner().KEEPER_FLEET:
        # The licence below is the `fleet` answer by NAME, not "anything that is not a lower
        # tier": a tier word this leg has not learned must not read as permission to resume.
        say("cannot-tell", f"the keeper resolver answered an unknown tier {tier!r}; only "
                           f"`fleet` licenses a resume here")
        return 1

    sid = k.session_id(fm)
    if not sid:
        say("cannot-tell", "no claude_session_id recorded — nothing to resume; report the row")
        return 1

    live = k.session_verdict(sid)
    if live in ("UNKNOWN", "AMBIGUOUS", "MALFORMED"):
        say("cannot-tell", f"session {sid} → {live}; an undecidable probe is never death")
        return 1
    if live == "LIVE":
        say("jump", f"session {sid} is live")
        return 0

    # ABSENT — the only verdict that licenses a resume. The count is the close→resume cycles
    # since the last progress, NOT resumes inside a time window: a loop that closes and
    # resumes every ~40 minutes with no progress must still stop. Progress since the last
    # record resets the count here too — a worker that advanced and then died must not be
    # refused for the cycles it ran before it advanced.
    state = load_state(path)
    if state.get("progress") is None:
        # Legacy store (written before the progress marker existed): it has no baseline, so
        # its old resumes cannot be read as a live crash loop. Fall back to the retired
        # 30-minute window; the next --record-resume writes the marker and migrates it.
        spent = len([t for t in state["resumes"] if now - t < k.RESUME_WINDOW])
    elif made_progress(state["progress"], progress_signature(text), repo_head(fm)):
        spent = 0
    else:
        spent = len(state["resumes"])
    if spent >= RESUME_CAP:
        say("crash-loop",
            f"⚠️ WORKER CRASH-LOOP: {a.task} — {spent} resumes with no progress; stop resuming")
        # No card reaches the operator: `post_card()` refuses a recommendation that equals the
        # row's current state, and a crash-looping row is already stopped. The `crash-loop:`
        # row in this leg's hand-back is the channel — a resolvable goal means a manager owns
        # the row even when that manager is dead, and a goal-less row is this leg's own.
        #
        # ⚠️ **Reaching this line means the keeper IS the fleet.** The defer branch above
        # returns for BOTH lower tiers and for both of their verdicts — `owner` is a `jump`,
        # `cannot-tell` is a `cannot-tell` — so the only way past it is `keeper_detail()`
        # answering `fleet`: every declared goal's manager and every topic declaring one of
        # those goals read `not-owner`. So the mint is unconditional here, and the parentage
        # question that used to gate it (`any owner in the list`) is answered by the resolver.
        # (This leg hands the resolver the task's `goals:` only; a goal-less task's own topic
        # is not a rung it walks.)
        post_card(a.task, spent)
        return 1
    say("resume", f'session {sid} is ABSENT; resume with /supervisor:open --task "{a.task}" '
                  f'— attempt {spent + 1} of {RESUME_CAP}')
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
