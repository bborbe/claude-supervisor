#!/usr/bin/env python3
"""The unmanaged-row card census — SC4's counter over the attention store.

Task C of [[Give Every Approved Task a Manager Who Owns Its Start, Not Just an
Assignee]]. SC4 asks two things of a pinned window `W = [W_START, W_START + 7d]`:

  * **Negative:** 0 `fleet-propose-manager:<goal>` cards for a goal that still holds
    an approved-not-started row whose approval bypassed the gate — such a card is the
    operator being asked to dispatch a row the gate should have owned.
  * **Control:** >=1 `fleet-approve-manager:<goal>` card. The counter passes only when
    the control fires, because a zero from a counter that can never return non-zero
    proves nothing.

⚠️ **The store is the authority, never task state.** A card is counted from its
`created_at` in the attention store, because the criterion is about *asks* — the
operator being interrupted — not about rows. Reading task files instead would count
rows, which is a different question.

⚠️ **An unreadable store is UNKNOWN, never 0** (`docs/pane-reads.md`): a failed read
must not render as "no cards", because that is the passing answer.

Store shape (`GET <store>/api/1.0/attention`): a JSON list of items carrying
`item_id`, `dedup_key`, `payload`, `context`, `state`, `created_at`. `dedup_key` is
the card's class and subject — `fleet-propose-manager:<goal>` /
`fleet-approve-manager:<goal>` (`scripts/propose-managers.py`).

Pinned exclusions: a card naming a `role: human` row is not counted (the operator's
own workspace is never a manager's to route); the same read reports it as `excluded`.
"""
import argparse
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timezone

HERE = os.path.dirname(os.path.abspath(__file__))
APPROVED = os.path.join(HERE, "approved-not-started.py")

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
TOKEN = os.environ.get("ATTENTION_STORE_TOKEN", "").strip()

TARGET = "fleet-propose-manager:"
CONTROL = "fleet-approve-manager:"


def parse_iso(value):
    """Parse an ISO-8601 instant, or None when it is absent/unparseable."""
    if not value:
        return None
    text = str(value).strip()
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        parsed = datetime.fromisoformat(text)
    except ValueError:
        return None
    return parsed if parsed.tzinfo else parsed.replace(tzinfo=timezone.utc)


def fetch_items(store=STORE, token=TOKEN, timeout=10.0):
    """The store's items, or None when the read failed — UNKNOWN, never `[]`.

    ⚠️ The bearer token travels only to the configured store's own origin. A
    `--store-url` pointing somewhere else is honoured for the read but never handed
    the credential, so a mistyped or hostile URL cannot harvest it.
    """
    request = urllib.request.Request(store + "/api/1.0/attention")
    configured = urllib.parse.urlparse(STORE)
    target = urllib.parse.urlparse(store)
    if token and (target.scheme, target.netloc) == (configured.scheme, configured.netloc):
        request.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            data = json.load(response)
    except (urllib.error.URLError, OSError, ValueError):
        return None
    return data if isinstance(data, list) else None


def approved_rows(tasks_dir):
    """`approved-not-started.py --json` rows, or None when that read failed."""
    try:
        proc = subprocess.run(
            [sys.executable, APPROVED, "--tasks-dir", tasks_dir, "--json"],
            capture_output=True,
            text=True,
            timeout=120,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    if proc.returncode != 0:
        return None
    try:
        return json.loads(proc.stdout).get("rows")
    except ValueError:
        return None


def goal_names(rows, since=None):
    """Goals holding a GATE-BYPASSED row, wikilink brackets stripped.

    SC4's negative is scoped to a goal holding at least one row that was approved at
    or after `since` **and** carries no `manager_at_approval` — that row is the gate
    bypass the card would be asking the operator to dispatch. A goal whose rows all
    carry a manager is not in the population, so its legitimate card must not count
    against the criterion. `since=None` disables the approval cutoff (the plain
    "which goals hold rows" read).
    """
    out = set()
    for row in rows or []:
        if since is not None:
            approved = parse_iso(row.get("approved_at"))
            if approved is None or approved < since:
                continue
        if (row.get("manager_at_approval") or "").strip():
            continue
        for goal in row.get("goals") or []:
            name = str(goal).strip().strip("[]").strip()
            if name:
                out.add(name)
    return out


def human_rows(tasks_dir):
    """Names of `role: human` task files — the pinned exclusion class."""
    out = set()
    try:
        entries = os.listdir(tasks_dir)
    except OSError:
        return out
    for entry in entries:
        if not entry.endswith(".md"):
            continue
        try:
            with open(os.path.join(tasks_dir, entry), encoding="utf-8") as handle:
                text = handle.read()
        except OSError:
            continue
        if not text.startswith("---\n"):
            continue
        block = text.split("---\n", 2)[1]
        if any(line.strip() == "role: human" for line in block.splitlines()):
            out.add(entry[:-3])
    return out


def census(items, start, end, goals=None, humans=None):
    """Count target / control / excluded cards created in `[start, end)`.

    Disjoint by construction: an excluded card is counted once and never also as a
    target or a control.
    """
    humans = humans or set()
    result = {
        "target": 0,
        "control": 0,
        "excluded": 0,
        "target_items": [],
        "control_items": [],
        "excluded_items": [],
    }
    for item in items or []:
        if not isinstance(item, dict):
            continue
        created = parse_iso(item.get("created_at"))
        if created is None or created < start or created >= end:
            continue
        key = item.get("dedup_key") or ""
        text = " ".join(str(item.get(f) or "") for f in ("payload", "context"))
        # ⚠️ Whole-word, never a bare substring: a row named `Ann` must not exclude a
        # card that mentions `Announcement`, or the exclusion silently swallows the
        # target cards SC4's negative read is counting.
        if any(
            name and re.search(r"(?<!\w)" + re.escape(name) + r"(?!\w)", text)
            for name in humans
        ):
            result["excluded"] += 1
            result["excluded_items"].append(item.get("item_id"))
            continue
        if key.startswith(TARGET):
            goal = key[len(TARGET):]
            # ⚠️ `None` means no filter was requested; an EMPTY set means the filter
            # was requested and the vault holds no approved-not-started rows. Those
            # are opposite answers — `goals or set()` made the steady state count
            # every card, the false non-zero SC4's negative read must not report.
            if goals is not None and goal not in goals:
                continue
            result["target"] += 1
            result["target_items"].append(
                {"item_id": item.get("item_id"), "goal": goal,
                 "created_at": item.get("created_at")}
            )
            continue
        if key.startswith(CONTROL):
            result["control"] += 1
            result["control_items"].append(
                {"item_id": item.get("item_id"), "goal": key[len(CONTROL):],
                 "created_at": item.get("created_at")}
            )
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description="SC4's unmanaged-row card census")
    parser.add_argument("--from", dest="start", required=True)
    parser.add_argument("--to", dest="end", required=True)
    parser.add_argument(
        "--tasks-dir",
        default=None,
        help="scope target cards to goals holding approved-not-started rows, and "
        "apply the role: human exclusion",
    )
    parser.add_argument("--store-url", default=STORE)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args(argv)

    start, end = parse_iso(args.start), parse_iso(args.end)
    if start is None or end is None:
        print("❌ --from/--to must be ISO-8601 timestamps", file=sys.stderr)
        return 1

    items = fetch_items(args.store_url)
    if items is None:
        print("unmanaged-row-cards: unknown")
        print(
            "⚠️ attention store unreadable — this is not a count of 0",
            file=sys.stderr,
        )
        return 2

    goals = None
    humans = set()
    if args.tasks_dir:
        rows = approved_rows(args.tasks_dir)
        if rows is None:
            print("unmanaged-row-cards: unknown")
            print(
                "⚠️ approved-not-started unreadable — the goal filter is unavailable; "
                "this is not a count of 0",
                file=sys.stderr,
            )
            return 2
        goals = goal_names(rows, start)
        humans = human_rows(args.tasks_dir)

    result = census(items, start, end, goals, humans)
    result["window"] = {"from": start.isoformat(), "to": end.isoformat()}
    result["goal_filter"] = bool(args.tasks_dir)

    if args.json:
        json.dump(result, sys.stdout, indent=2)
        sys.stdout.write("\n")
        return 0

    print(
        "unmanaged-row-cards: target %d · control %d · excluded %d"
        % (result["target"], result["control"], result["excluded"])
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
