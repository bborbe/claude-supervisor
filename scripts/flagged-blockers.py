#!/usr/bin/env python3
"""The fleet round's blocker card — classify every unclaimed blocker, and map the answer to acts.

Called by `commands/steps/flagged-drive.md` (router row 16b). Three subcommands:

    flagged-blockers.py classify --census <openable.json> --out <plan.json>
    flagged-blockers.py card     --plan <plan.json> --part intro|tasks|set
    flagged-blockers.py confirm  --plan <plan.json> --answer "<the operator's answer text>"

`classify` reads three sources and writes the plan the card is posted from:

- the wrapper's census (`GET /api/1.0/openable`) — the ONLY decider of which flagged rows are
  `blocked`, and the source of the `reason` of every flagged row;
- each blocker's page through vault-api (`GET /api/v1/tasks?status=…`, `GET /api/v1/goals`,
  and `GET /api/v1/tasks/<id>` for the frontmatter of an `approve` candidate) — status, phase,
  flag, `approved_at`, `blocked_by` and the recorded session;
- the wrapper's liveness endpoint (`GET /api/1.0/liveness`) — whether that session is live.

It never writes a vault field. `confirm` prints the rows an answer confirms; the step approves
them with `vault-cli task approve` and hands them to the manager's round tail, which opens them
with `/supervisor:open`.

Python rather than Go: this ships inside the plugin, which has no build step, and it runs beside
the per-round scripts it is called with (`attention-ask.py`, `flagged-rows.py`).

⚠️ **The census decides `blocked`; this script never re-derives it.** The page read only chooses
the ACTION for a blocker the census already named, and follows that blocker's own `blocked_by`
to the end of its chain. A second reader of the blocked predicate would drift from the
classifier (`flagged-drive.md` § the census rule).
"""

import argparse
import json
import re
import sys
import urllib.parse
import urllib.request

VAULT_API = "http://localhost:9091"
WRAPPER = "http://127.0.0.1:18090"

# Fetched on every run. `completed` is never fetched (~45k rows, ~30 MB): the census already
# drops a completed blocker, and a chain link that resolves to nothing open ends there.
OPEN_STATUSES = ("in_progress", "next", "backlog", "hold")
# Fetched only when a name is still unresolved after the open statuses (~7k rows).
LAZY_STATUSES = ("aborted",)
CLOSED = ("completed", "aborted")

# The actions, in the order the card lists them. Only `approve` and `open` are ever acted on.
ACTIONS = ("approve", "open", "approval card", "stalled", "drop blocker", "decide", "goal", "check")
ACTED = ("approve", "open")

WIKILINK = re.compile(r"^\[\[(.*?)(?:\|.*)?\]\]$")


def strip_link(name):
    name = (name or "").strip()
    m = WIKILINK.match(name)
    return m.group(1).strip() if m else name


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


# --------------------------------------------------------------------------- classification


def _open_blockers(page, index):
    """The page's own `blocked_by` links that do not resolve to a closed page."""
    out = []
    for link in page.get("blocked_by") or []:
        name = strip_link(link)
        if not name:
            continue
        target = index.get(page.get("vault", ""), name)
        # A chain link that resolves to no open page is treated as closed. `completed` pages are
        # never loaded, so an unresolved link is most often a finished task; keeping it would
        # make it the chain's end and hide the real blocker behind it. (A *direct* blocker the
        # census names is different: `chain_ends` keeps it and the card shows it as `check`.)
        if target is None or target.get("status") in CLOSED:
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
    if page is None or page.get("kind") != "task":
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


def action_for(page, census_reason, live, frontmatter_of):
    """One action per end-of-chain blocker: (action, why), or (None, why) when it is claimed.

    `census_reason` is None for an unflagged blocker — the census lists flagged rows only, so
    `stalled` can only ever be a flagged blocker's action.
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
        return "decide", f"status {status}; scheduling it is yours"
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
        return "approve", "unapproved at phase todo"
    if phase in ("ai_review", "human_review"):
        return "decide", f"phase {phase}; it waits on a review, not a session"
    if phase == "done":
        return "check", "phase done while its status is still open"
    return "open", f"approved (phase {phase}) with no live session"


def classify(census, index, live):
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
        action, why = action_for(page, reasons.get((vault, name)), live, frontmatter_of)
        if action is None:
            claimed += 1
            continue
        blockers.append({
            "vault": vault,
            "name": name,
            "kind": (page or {}).get("kind", "task"),
            "action": action,
            "why": why,
            "frees": sorted(freed),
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
    }


def set_lines(plan):
    """The dedup set: every listed blocker with its action, and every cycle."""
    lines = [f"{b['vault']}|{b['name']}|{b['action']}" for b in plan["blockers"]]
    lines += [f"{c['vault']}|cycle|{' -> '.join(c['loop'])}" for c in plan["cycles"]]
    return sorted(lines)


# --------------------------------------------------------------------------- card

INTRO = (
    "{n} blocker(s) hold {rows} flagged row(s), and nobody is working them. Each line names what "
    "it needs. Reply `y` to approve every `approve` row and open every `approve` and `open` row, "
    "or name the numbers to act on only those. Nothing else here is acted on: an `approval card` "
    "row is approved on the flagged batch card, and `drop blocker`, `decide`, `stalled`, `goal` "
    "and `check` rows are yours to act on directly."
)


def card_intro(plan):
    return INTRO.format(n=plan["end_blockers"], rows=plan["blocked_rows"])


def card_tasks(plan):
    """One `--task` entry per blocker, the name verbatim first; cycles last, with no action."""
    out = []
    for b in plan["blockers"]:
        n = len(b["frees"])
        out.append(f"{b['name']} — {b['action']}: {b['why']} (frees {n} row{'' if n == 1 else 's'})")
    for c in plan["cycles"]:
        out.append(f"cycle, no action: {' → '.join(c['loop'])}")
    return out


# --------------------------------------------------------------------------- answer

YES = re.compile(r"^\s*(y|yes|ok|all|go|approve( all)?)\s*[.!]?\s*$", re.I)
# `attention-ask.py poll` prints `ANSWERED: <kind>: <value>` (`describe_answer`), so the text a
# caller passes carries the kind as a prefix; it is stripped before matching.
KIND = re.compile(r"^\s*(text|option|options|skip)\s*:\s*", re.I)
NEGATION = re.compile(r"\b(no|not|none|nothing|don'?t|skip|cancel)\b", re.I)
NUMBER = re.compile(r"(?<![\w-])(\d{1,3})(?![\w-])")


def confirm(plan, answer):
    """The `approve` and `open` rows an answer confirms — never any other action.

    `y` (or a plain synonym) confirms every acted row. Otherwise a row is confirmed when the answer
    names its full name or its card number as a standalone token. A `skip` answer, an answer
    carrying a negation, and an empty or unmatched answer confirm nothing.
    """
    text = answer or ""
    m = KIND.match(text)
    if m:
        if m.group(1).lower() == "skip":
            return []
        text = text[m.end():]
    if not text.strip() or NEGATION.search(text):
        return []
    acted = [(i, b) for i, b in enumerate(plan["blockers"], 1) if b["action"] in ACTED]
    if YES.match(text):
        chosen = [b for _, b in acted]
    else:
        rest, named = text.lower(), set()
        # Longest names first, each removed once matched, so a short name inside a longer one
        # is not confirmed by it, and digits inside a name are never read as card numbers.
        for i, b in sorted(acted, key=lambda ib: -len(ib[1]["name"])):
            low = b["name"].lower()
            if low in rest:
                named.add(i)
                rest = rest.replace(low, " ")
        numbers = {int(n) for n in NUMBER.findall(rest)}
        chosen = [b for i, b in acted if i in named or i in numbers]
    return [{"vault": b["vault"], "name": b["name"], "action": b["action"]} for b in chosen]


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
    k.add_argument("--part", choices=("intro", "tasks", "set"), required=True)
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
            plan = classify(census, index, live)
        except Exception as err:  # noqa: BLE001 — any unreadable source refuses the card
            print(f"flagged drive: page or liveness read failed ({err}) — no card")
            return 3
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump(plan, fh, indent=1)
        print(
            f"flagged drive: {plan['blocked_rows']} blocked row(s), {plan['raw_blockers']} unclaimed "
            f"blocker(s), {plan['end_blockers']} end-of-chain blocker(s), {len(plan['cycles'])} cycle(s)"
        )
        return 0

    with open(args.plan, encoding="utf-8") as fh:
        plan = json.load(fh)
    if args.cmd == "card":
        part = {"intro": [card_intro(plan)], "tasks": card_tasks(plan), "set": set_lines(plan)}[args.part]
        print("\n".join(part))
        return 0
    for row in confirm(plan, args.answer):
        print(f"{row['vault']}|{row['action']}|{row['name']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
