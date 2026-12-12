#!/usr/bin/env python3
"""`defer-teardown.py` — the three reads `/supervisor:defer` needs beyond the cascade.

`commands/defer.md` defers a subject and every live row beneath it, records the sleep and
registers the park watch. Before this script the operator then closed the tree by hand —
enumerate the live sessions, close workers, close goal managers, clear each `gate-held`
through its owner, close yourself (runbook *Manager - Defer a Topic, Goal or Task and Stand
Down Its Loop*, Steps 2–5, measured on Echo Sky Run 2026-12-03). This script answers the
parts of that a slash command cannot do reliably in prose:

  time     `18:00` -> today's local instant with offset; a past bare time refuses.
           Every other accepted form (`YYYY-MM-DD`, ISO instant, `+Nd`, weekday) is passed
           through untouched — `vault-cli` already parses them.
  subject  which subject the calling session owns: its manager registration
           (`<MANAGER_DIR>/<sid>.json`: subject + branch), else the one non-terminal task
           whose `claude_session_id` is that session. Nothing resolves -> exit 1.
  close    enumerate the LIVE sessions under a subject and close them bottom-up with
           `close-worker.py`: workers, then goal managers (each only after every worker
           beneath it closed), then the subject's own manager unless it is the caller.
           `--dry-run` passes `--dry-run` to every close and closes nothing.

⚠️ **No second kill mechanism.** Every close is `close-worker.py <sid>`; its refusals are
reported verbatim as the row's result. `gate-held` and `busy-target` are the two the
command's owner path clears (message the session, wait for idle, retry once) — this script
never retries, never forces, never kills a pane.

⚠️ **A SLEEP, never a STOP.** Nothing here writes `.stopped` or `stopped: true`.
`close-worker.py` writes the SLEEPING marker itself for a page with a future `defer_date`.

Exit codes: 0 ok, 1 refusal / nothing resolved / a row stayed up, 2 usage.
"""

import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))

MANAGER_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")
    or os.environ.get("WORKER_MANAGER_STATE_DIR")
    or "~/.claude/state/worker-manager"
)

SUBJECT_DIRS = {
    "goal": ("24 Goals", "23 Goals", "goals"),
    "topic": ("23 Topics", "topics"),
    "task": ("25 Tasks", "24 Tasks", "tasks"),
}

TERMINAL = {"completed", "aborted"}
CLOSED = ("closed", "would-close", "unanchored-closed")
ORDER = {"worker": 0, "goal-manager": 1, "topic-manager": 2}

_BARE_TIME = re.compile(r"^([01]?\d|2[0-3]):([0-5]\d)$")
_LINK = re.compile(r"\[\[([^\]|#]+)(?:[#|][^\]]*)?\]\]")


# ---------------------------------------------------------------- time


def resolve_time(arg, now=None):
    """`(value, None)` or `(None, reason)`. Only a bare `HH:MM` is rewritten."""
    text = (arg or "").strip()
    m = _BARE_TIME.match(text)
    if not m:
        return text, None
    now = now or dt.datetime.now().astimezone()
    instant = now.replace(hour=int(m.group(1)), minute=int(m.group(2)), second=0, microsecond=0)
    if instant <= now:
        return None, (
            f"{text} today ({instant.isoformat()}) has already passed — never rolled to "
            f"tomorrow silently; pass a date or an ISO instant"
        )
    return instant.isoformat(), None


# ---------------------------------------------------------------- pages


def frontmatter(path):
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
    except OSError:
        return {}, ""
    if not text.startswith("---\n"):
        return {}, text
    end = text.find("\n---", 4)
    if end < 0:
        return {}, text
    fm = {}
    for line in text[4:end].splitlines():
        if ":" in line and not line.startswith((" ", "\t", "-")):
            k, v = line.split(":", 1)
            fm[k.strip()] = v.strip().strip("'\"")
    return fm, text[end + 4:]


def find_page(root, kind, name):
    for d in SUBJECT_DIRS[kind]:
        p = os.path.join(root, d, name + ".md")
        if os.path.isfile(p):
            return p
    return None


def section_links(body, heading):
    """Wikilinks under `heading` (e.g. `# Tasks`, `## Goals`) up to the next heading of
    the same or a higher level.

    ⚠️ The heading is matched by PREFIX, exactly as `commands/defer.md` step 4's
    `awk '/^# Tasks/'` matches it. An exact match would read `# Tasks (open)` as no
    section at all, so the teardown would see zero workers on a tree the defer step
    had just walked — an under-close with no error."""
    level = len(heading.split(" ")[0])
    out, on = [], False
    for line in body.splitlines():
        if not on and line.startswith(heading):
            on = True
            continue
        if on and re.match(r"^#{1,%d} " % level, line):
            break
        if on:
            out.extend(m.strip() for m in _LINK.findall(line))
    return out


def resolve_subject(session_id, vault_root, manager_dir=None):
    """`(branch, name, source)` or `None`."""
    reg = os.path.join(manager_dir or MANAGER_DIR, f"{session_id}.json")
    try:
        with open(reg, encoding="utf-8") as fh:
            rec = json.load(fh)
        if rec.get("subject") and rec.get("branch") in ("topic", "goal", "task"):
            return rec["branch"], rec["subject"], "manager registration"
    except (OSError, ValueError):
        pass
    hits = []
    for d in SUBJECT_DIRS["task"]:
        tdir = os.path.join(vault_root, d)
        if not os.path.isdir(tdir):
            continue
        for fn in sorted(os.listdir(tdir)):
            if not fn.endswith(".md"):
                continue
            fm, _ = frontmatter(os.path.join(tdir, fn))
            if fm.get("claude_session_id") == session_id and fm.get("status") not in TERMINAL:
                hits.append(fn[:-3])
    if len(hits) == 1:
        return "task", hits[0], "anchored task"
    return None


# ---------------------------------------------------------------- tree


def build_tree(vault_root, branch, name):
    """`[(tier, page, session_id, parent_goals)]` for every non-terminal page in the
    subject's tree that carries a `claude_session_id`, deduped by session. Liveness is
    not read here.

    `parent_goals` is a frozenset: a task listed under two goals has BOTH as parents, so
    a worker that stays up blocks every goal manager above it, not only the first one
    the walk happened to reach."""
    rows = []

    def add(kind, page, tier, parent):
        p = find_page(vault_root, kind, page)
        if not p:
            return None
        fm, body = frontmatter(p)
        sid = fm.get("claude_session_id", "")
        if sid and fm.get("status") not in TERMINAL:
            rows.append((tier, page, sid, parent))
        return body

    def goal_tasks(goal, body):
        for t in section_links(body or "", "# Tasks"):
            add("task", t, "worker", goal)

    if branch == "task":
        add("task", name, "worker", None)
    elif branch == "goal":
        goal_tasks(name, add("goal", name, "goal-manager", None))
    elif branch == "topic":
        body = add("topic", name, "topic-manager", None)
        for link in section_links(body or "", "## Goals"):
            if find_page(vault_root, "goal", link):
                goal_tasks(link, add("goal", link, "goal-manager", None))
            elif find_page(vault_root, "task", link):
                add("task", link, "worker", None)
    first, parents = {}, {}
    for tier, page, sid, parent in rows:
        first.setdefault(sid, (tier, page))
        parents.setdefault(sid, set())
        if parent:
            parents[sid].add(parent)
    return [(t, p, sid, frozenset(parents[sid])) for sid, (t, p) in first.items()]


def is_live(session_id):
    """`True` (LIVE), `False` (a definite not-live answer), or `None` (the probe could
    not answer). ⚠️ `None` is never folded into `False`: an unreadable session may be
    running, and skipping it as idle would close the manager above it."""
    try:
        res = subprocess.run(
            [sys.executable, os.path.join(HERE, "liveness-oracle.py"), "--check", session_id],
            capture_output=True, text=True, timeout=40,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    return liveness_word(res.stdout, res.stderr)


def liveness_word(stdout, stderr):
    """Read `liveness-oracle.py --check`'s verdict. ⚠️ Only `LIVE` goes to stdout;
    `ABSENT`, `AMBIGUOUS` and `UNKNOWN` go to STDERR — reading stdout alone turns every
    dead session into `unknown` and blocks the whole tree."""
    text = ((stdout or "").strip() or (stderr or "").strip())
    word = (text.split() or [""])[0]
    if word == "LIVE":
        return True
    if word == "ABSENT":
        return False
    return None


def plan(rows, live, caller):
    """Bottom-up close order over the rows not known to be idle (LIVE, or liveness
    unknown); the caller is never in the plan."""
    todo = [r for r in rows if live.get(r[2]) is not False and r[2] != caller]
    return sorted(todo, key=lambda r: ORDER[r[0]])


def close_one(session_id, dry_run):
    cmd = [sys.executable, os.path.join(HERE, "close-worker.py"), session_id]
    if dry_run:
        cmd.append("--dry-run")
    try:
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return "error", str(exc)
    first = (res.stdout or res.stderr or "").strip().split("\n")[0]
    if res.returncode == 0:
        if first.startswith("unanchored-closed"):
            return "unanchored-closed", first
        return ("would-close" if dry_run else "closed"), first
    return (first.split()[0] if first else "error"), first


def teardown(rows, live, caller, dry_run, closer=close_one):
    """Run the plan. A goal manager with a worker that stayed up is `blocked-below`, and so
    is the topic manager when anything beneath it stayed up — a tier that will not close
    blocks the tier above it."""
    results = []
    up_under = set()
    any_up = False
    for tier, page, sid, parents in plan(rows, live, caller):
        if tier == "goal-manager" and page in up_under:
            results.append((sid, tier, page, "blocked-below", "a worker beneath it stayed up"))
            any_up = True
            continue
        if tier == "topic-manager" and any_up:
            results.append((sid, tier, page, "blocked-below", "a session beneath it stayed up"))
            any_up = True
            continue
        if live.get(sid) is None:
            verdict, detail = "liveness-unknown", "the liveness oracle could not answer — not closed"
        else:
            verdict, detail = closer(sid, dry_run)
        results.append((sid, tier, page, verdict, detail))
        if verdict not in CLOSED:
            any_up = True
            if tier == "worker":
                up_under.update(parents)
    return results


# ---------------------------------------------------------------- cli


def main(argv=None):
    ap = argparse.ArgumentParser(description="the reads /supervisor:defer needs beyond the cascade")
    sub = ap.add_subparsers(dest="cmd", required=True)

    t = sub.add_parser("time", help="resolve a bare HH:MM to today's instant")
    t.add_argument("value")

    s = sub.add_parser("subject", help="the subject the calling session owns")
    s.add_argument("--session", default=os.environ.get("CLAUDE_CODE_SESSION_ID", ""))
    s.add_argument("--vault-root", required=True)

    c = sub.add_parser("close", help="close the live sessions under a subject, bottom-up")
    c.add_argument("--subject", required=True)
    c.add_argument("--branch", required=True, choices=("topic", "goal", "task"))
    c.add_argument("--vault-root", required=True)
    c.add_argument("--caller", default=os.environ.get("CLAUDE_CODE_SESSION_ID", ""))
    c.add_argument("--dry-run", action="store_true")

    a = ap.parse_args(argv)

    if a.cmd == "time":
        value, err = resolve_time(a.value)
        if err:
            print(f"past-time\t{err}")
            return 1
        print(value)
        return 0

    if a.cmd == "subject":
        if not a.session:
            print("no-session\tno --session and no CLAUDE_CODE_SESSION_ID")
            return 1
        hit = resolve_subject(a.session, a.vault_root)
        if not hit:
            print(f"unresolved\tsession {a.session[:8]} owns no subject — pass a name")
            return 1
        print("\t".join(hit))
        return 0

    rows = build_tree(a.vault_root, a.branch, a.subject)
    live = {r[2]: is_live(r[2]) for r in rows}
    results = teardown(rows, live, a.caller, a.dry_run)
    print(f"🧹 TEARDOWN — {a.subject} ({a.branch}){' · dry-run' if a.dry_run else ''}")
    print("session\ttier\tpage\tresult\tdetail")
    for sid, tier, page, verdict, detail in results:
        print(f"{sid}\t{tier}\t{page}\t{verdict}\t{detail}")
    idle = sum(1 for r in rows if live.get(r[2]) is False)
    if idle:
        print(f"not live: {idle} (untouched)")
    caller_in_tree = any(r[2] == a.caller for r in rows)
    up = [r for r in results if r[3] not in CLOSED]
    print(
        f"caller: {'in tree — closes last' if caller_in_tree else 'outside tree'} · "
        f"{'blocking: ' + str(len(up)) if up else 'all closed'}"
    )
    return 1 if up else 0


if __name__ == "__main__":
    sys.exit(main())
