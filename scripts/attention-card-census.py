#!/usr/bin/env python3
"""Classify every attention card in a window and report what reached the operator.

One command reads `GET /api/1.0/attention/history` for a whole window, classifies
each card into one of nine classes, and prints per class: count, percent, median
wait, p90 wait, answerer split and producer tier.

⚠️ Card bodies never reach disk. `payload` is read in memory to classify and is
never written; the CSV and the summary carry ids, classes, timestamps, answerers
and aggregates only. `scripts/tests/test_attention_card_census.py` pins this with
a marker string planted in a fixture card's body.

⚠️ `answered_by` is NEVER an input to the classifier. It is the outcome the census
measures ("did this class reach the operator?"). Classifying by it would make the
answerer split trivially correlated with the class.

## The nine classes — decision procedure, first match wins

| class | matched when (first match wins) |
|---|---|
| `manager-produced` | `producer_kind: manager`, or `producer_kind: session` whose `producer_id` is a registered manager session |
| `cron-produced` | `producer_kind: cron` |
| `hook-mirror` | `provenance_class: hook` — a copy of a session's own closer line |
| `operator-only` | `interrupt_class == decision`, a `you run:` hand-over, a payload matching the irreversible-verb pattern, or an **answerable** card whose payload/option labels match the shared operator-word set (`scripts/attention_operator_words.py`: prod, deploy / make apply / make buca, merge, release, secret / credential / token, live trade, TDR, `approve:`) |
| `routine-permission` | a tool-permission prompt (`Bash:` / `Write(` / `Edit(` / `Monitor:` …), or an approve card whose option is `run it` |
| `noise` | no `options` and no choice listed in the payload — informational/status |
| `scope` | text names a scope or plan choice |
| `manager-answerable` | any other answerable card — a routine yes/no a manager answers under policy |
| `unclear` | none of the above |

## The producer and provenance exclusions (operator's ruling, 2026-12-04)

Two producer-side populations have no manager above them, and one provenance class
is not a question at all — none of the three can be answered by a manager, however
long it stays open:

* **`manager-produced`** — a card a manager session raised has no manager above it.
  `producer_kind` names `manager` directly, but a manager session is filed as
  `producer_kind: session`, so it is resolved through the worker-manager registry
  at `~/.claude/state/worker-manager/<sid>.json`: the file is named after the
  manager's own session id, `branch` carries its tier (`goal` / `topic` / `fleet`)
  and `subject` its name. ⚠️ A session with **no** registry file is a worker — the
  absence is the signal, never a promotion. ⚠️ Do not resolve by `target` or by the
  anchor page: the census's ledger carries no tier, and keying role on the anchor
  exported the fleet manager as a worker (measured 2026-11-11). The registry path
  is overridable with `SUPERVISOR_WORKER_MANAGER_DIR` for tests.
* **`cron-produced`** — a cron job's card, likewise with no manager above it.
* **`hook-mirror`** — a `provenance_class: hook` card is a mirror of a session's own
  closer line, superseded in a median of 66 s. It is not a question anyone could
  answer: 83 % of manager-targeted cards closed this way, unanswered by
  construction rather than by neglect.

**Precedence is producer → provenance → content**, and it is checked first so a card
that is both a manager-produced card and a hook mirror lands in the producer class.
Excluding them leaves `manager-answerable` measuring what its name claims: the
routine yes/no a **worker** raises for its manager. Every class still counts into
the same total, so nothing is silently dropped.

The scope versus manager-answerable boundary is the weak one and the confusion
table names it. `routine-permission` is checked before the irreversible-verb rule
on purpose: a permission prompt describes a *command*, not the decision's owner —
`Bash: rm -rf …` is a routine tool permission, while "deploy this to prod" is an
operator decision. Classification reads the payload **and the option labels**,
because the intent usually lives in the option, not the body.

## The operator-word exclusion (operator's ruling, 2026-12-03)

`manager-answerable` is narrowed by payload: a card asking to merge, deploy / apply,
release, or touch a secret, credential or token, prod, a live trade or a TDR ack is
**not** a manager's routine call — the standing rules reserve those to the operator and
`operatorTier` routes them there on purpose, so counting them here measured a bar the
routing can never reach. The word set is defined once, in
`scripts/attention_operator_words.py`, and is the same set the Personal vault's
`attention-placement.py` uses to place a worker pick; a re-typed copy is caught by
`scripts/tests/test_attention_card_census.py`. The exclusion reads payload text and
option labels only — the census cannot read `target` (its ledger resolves no tier), and
**every report must state the pattern it used** so two readings are comparable.

## Completeness

The history read pages by `offset`, NEWEST-FIRST (the store's own order), and
stops as soon as a page's oldest card predates the window start — so the whole
window is covered without walking months of history. It refuses when
`--max-pages` is hit (a truncation is never a clean census).

⚠️ The store caps a response at 10 000 items and its index shifts as cards are
added, so an offset read over a live store can repeat a card. Repeats are
de-duplicated and counted in `shifted`, never refused: an insertion at the head
shifts cards DOWN and produces a repeat, which is harmless; only a deletion
(an expired open card) shifts them UP and could skip one. `shifted` makes that
visible rather than silent.

Usage:
    attention-card-census.py --start 2026-11-28 --days 7
    attention-card-census.py --start 2026-11-21T00:00:00+01:00 --days 7 --json
"""

from __future__ import annotations

import argparse
import csv
import importlib.util
import json
import os
import re
import sys
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone

# The shared operator-word table lives beside this script; loading by path keeps the
# import working whether the script is run directly or loaded by the test harness.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from attention_operator_words import OPERATOR_WORD_PATTERN, OPERATOR_WORDS  # noqa: E402

_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


store_tls = _load("store_tls", "store-tls.py")

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
STORE_TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "20"))

# The store's default page is 1000 and it caps a response at 10 000; ask for the cap.
PAGE_SIZE = int(os.environ.get("ATTENTION_CENSUS_PAGE_SIZE", "10000"))
MAX_PAGES = int(os.environ.get("ATTENTION_CENSUS_MAX_PAGES", "40"))

LEDGER_DIR = os.environ.get(
    "SUPERVISOR_LEDGER_DIR", os.path.expanduser("~/.local/state/claude-supervisor/sessions")
)
# One file per manager session, named after that manager's own session id. Presence
# is the signal: a session with no file here is a worker, never the reverse.
MANAGER_DIR = os.environ.get(
    "SUPERVISOR_WORKER_MANAGER_DIR", os.path.expanduser("~/.claude/state/worker-manager")
)
OUT_DIR = os.environ.get(
    "ATTENTION_CENSUS_OUT",
    os.path.join(
        os.environ.get("XDG_STATE_HOME") or os.path.expanduser("~/.local/state"),
        "claude-supervisor",
        "attention-census",
    ),
)

CLASSES = (
    "manager-produced",
    "cron-produced",
    "hook-mirror",
    "operator-only",
    "scope",
    "routine-permission",
    "manager-answerable",
    "noise",
    "unclear",
)

# A verb that makes a card operator-only regardless of its interrupt class.
IRREVERSIBLE = re.compile(
    r"(\bnukeprod\b|\bprod\b|\bproduction\b|--admin|docker\s+push|docker\.io|"
    r"\bregistry\b|\bsecret\b|\bcredential\b|\btrade\b|force[- ]push|\bdelete\b|"
    r"rm\s+-|\bwipe\b|\bdestroy\b|\blaunchd\b|\breboot\b|make\s+apply|"
    r"restart\s+(the\s+)?(live\s+)?(controller|board))",
    re.IGNORECASE,
)
# A genuine scope or plan choice. Deliberately NOT `plan`/`spec` alone — every
# "add it to the plan" card carries those words and is a routine yes/no.
SCOPE = re.compile(
    r"\b(scope|re-scope|approach|proposal|which\s+(option|one|of)|"
    r"proceed\s+with)\b",
    re.IGNORECASE,
)
# A tool-permission prompt — a hook or auto-mode card asking to run a tool.
TOOL_PREFIXES = (
    "Bash:", "Write(", "Edit(", "MultiEdit(", "WebFetch", "NotebookEdit(", "Monitor:",
)
# A payload that itself lists a choice even when the card carries no `options`.
PICKISH = re.compile(r"^(pick\s*[—-]|approve\s*[:—]|review\s*[:—])", re.IGNORECASE)
UUID = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")


# --------------------------------------------------------------------- the read


def items_of(payload):
    """The item list from a store read, tolerating a bare list or a wrapper."""
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        items = payload.get("items")
        if isinstance(items, list):
            return items
    return []


def ts_of(item):
    """The card's ordering timestamp: asked_at, else created_at, else None."""
    return parse_ts(item.get("asked_at")) or parse_ts(item.get("created_at"))


def fetch_page(store, timeout, limit, offset):
    url = f"{store}/api/1.0/attention/history?limit={limit}&offset={offset}"
    with urllib.request.urlopen(
        url, timeout=timeout, context=store_tls._ssl_context()
    ) as resp:
        return items_of(json.loads(resp.read().decode("utf-8")))


def fetch_until(store, timeout, stop_before, page_size=PAGE_SIZE, max_pages=MAX_PAGES,
                fetch=fetch_page):
    """(items, meta) — cards down to `stop_before`, or a REFUSAL in meta["refused"].

    Pages NEWEST-FIRST and stops once a page's oldest card predates `stop_before`,
    so the window is fully covered without walking the whole history.

    ⚠️ Refuses rather than returning a partial read when `max_pages` is hit: a
    truncated history renders as a smaller, plausible census and is
    indistinguishable from a quiet window. A repeated `item_id` is counted in
    `shifted` (a live store's index moved) and de-duplicated, never refused.
    """
    items, seen, offset, shifted = [], set(), 0, 0
    for page_no in range(max_pages):
        page = fetch(store, timeout, page_size, offset)
        if not page:
            return items, {"pages": page_no + 1, "complete": True, "shifted": shifted}
        for it in page:
            iid = str(it.get("item_id", ""))
            if iid and iid in seen:
                shifted += 1
                continue
            if iid:
                seen.add(iid)
            items.append(it)
        oldest = min(
            (ts for ts in (ts_of(it) for it in page) if ts is not None), default=None
        )
        if len(page) < page_size or (oldest is not None and oldest < stop_before):
            return items, {"pages": page_no + 1, "complete": True, "shifted": shifted}
        offset += len(page)
    return items, {
        "refused": f"hit --max-pages {max_pages} at offset {offset} — the read is truncated",
        "pages": max_pages,
        "shifted": shifted,
    }


# ----------------------------------------------------------------- the classify


def parse_ts(value):
    """The store's RFC3339 stamps as aware datetimes; None when unparseable."""
    if not value:
        return None
    try:
        parsed = datetime.fromisoformat(str(value).replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return parsed


def payload_text(item):
    """The card's payload as text, for matching only. Never written to disk."""
    payload = item.get("payload")
    if isinstance(payload, str):
        return payload
    if payload is None:
        return ""
    try:
        return json.dumps(payload, ensure_ascii=False)
    except (TypeError, ValueError):
        return str(payload)


def classify_text(item):
    """Payload + option labels/descriptions, for matching only. Never written."""
    parts = [payload_text(item)]
    for opt in item.get("options") or []:
        if isinstance(opt, dict):
            parts.append(str(opt.get("label", "")))
            parts.append(str(opt.get("description", "")))
    return " ".join(parts)


def is_manager_session(sid, manager_dir=MANAGER_DIR):
    """True when `sid` is a registered manager session.

    The registry writes one file per manager session, named after that manager's
    own sid (`branch` carries the tier, `subject` the name). A session with no
    file is a worker — absence is the signal, and a read failure must never
    promote a worker into the producer class.
    """
    sid = str(sid or "")
    if not UUID.match(sid):
        return False
    try:
        return os.path.exists(os.path.join(manager_dir, f"{sid}.json"))
    except OSError:
        return False


def producer_class(item, manager_dir=MANAGER_DIR):
    """`manager-produced` / `cron-produced`, or None for a worker's card.

    `producer_kind` names `manager` and `cron` directly; a manager session is
    filed as `session`, so it is resolved through the worker-manager registry by
    its `producer_id`. ⚠️ Never resolve by `target` or by the anchor page — the
    census's ledger carries no tier, and keying role on the anchor exported the
    fleet manager as a worker (measured 2026-11-11).
    """
    kind = str(item.get("producer_kind") or "").strip().lower()
    if kind == "cron":
        return "cron-produced"
    if kind == "manager":
        return "manager-produced"
    if kind == "session" and is_manager_session(item.get("producer_id"), manager_dir):
        return "manager-produced"
    return None


def classify(item, manager_dir=MANAGER_DIR):
    """One of CLASSES. Content, producer and provenance — never `answered_by`."""
    options = item.get("options") or []
    interrupt = str(item.get("interrupt_class") or "").lower()
    stripped = payload_text(item).lstrip()
    text = classify_text(item)

    # 0. Producer, then provenance — both before any content rule. A card its own
    #    manager or a cron job raised has no manager above it, and a Stop-hook
    #    mirror is a copy of a session's own closer line nobody could answer, so
    #    counting either measured a bar the routing can never reach. Producer
    #    first, so a card that is both lands in the producer class.
    produced = producer_class(item, manager_dir)
    if produced:
        return produced
    if str(item.get("provenance_class") or "").strip().lower() == "hook":
        return "hook-mirror"

    # 1. A `decision` card or an explicit `you run:` hand-over is the operator's.
    if interrupt == "decision":
        return "operator-only"
    if stripped.lower().startswith("you run:"):
        return "operator-only"
    # 2. A tool-permission prompt is a routine permission even with no `options`,
    #    and is checked BEFORE the irreversible-verb rule: the verb inside a
    #    permission prompt describes the command, not the decision's owner.
    if stripped.startswith(TOOL_PREFIXES):
        return "routine-permission"
    # 3. Production / registry / secrets / live restarts are the operator's.
    if IRREVERSIBLE.search(text):
        return "operator-only"
    if interrupt == "approve" and any(
        str((o or {}).get("value", "")).strip().lower() == "run it" for o in options
    ):
        return "routine-permission"
    # 4. Nothing to answer and no choice listed in the payload -> noise.
    if not options and not PICKISH.match(stripped):
        return "noise"
    # 5. A genuine scope/plan choice.
    if SCOPE.search(text):
        return "scope"
    # 6. An answerable card whose payload asks for an operator-only decision — merge,
    #    deploy / apply, release, a secret / credential / token, prod, a live trade, a
    #    TDR ack, an `approve:` verb — is not a manager's routine call. Checked HERE,
    #    not in step 3: a tool-permission prompt and a `run it` card describe a command,
    #    not the decision's owner, and a status/noise card is not a decision at all.
    if OPERATOR_WORDS.search(text):
        return "operator-only"
    # 7. Everything else answerable is a manager's routine call.
    if interrupt in ("approve", "pick", "routine", "ack") or options:
        return "manager-answerable"
    return "unclear"


def resolve_tier(item, ledger_dir=LEDGER_DIR):
    """worker | goal-manager | topic-manager | fleet-manager | unknown.

    ⚠️ `producer_kind` is {cron, manager, session} — none names a tier. The spawn
    ledger carries `role` (agent / manager / human) on newer records only; an
    agent is a worker, and a manager's tier is NOT recorded there, so it stays
    `unknown` rather than being guessed from a label. The durable tier source is
    the sibling task [[Measure a Full Day of Relayed-Gate Closer Cards,
    Worker-Tier Filtered]]; until it ships, unresolvable stays `unknown`.
    """
    sid = str(item.get("producer_id") or "")
    if not UUID.match(sid):
        return "unknown"
    path = os.path.join(ledger_dir, f"{sid}.json")
    try:
        with open(path, encoding="utf-8") as handle:
            record = json.load(handle)
    except (OSError, ValueError):
        return "unknown"
    if record.get("role") == "agent":
        return "worker"
    return "unknown"


# The bounded answerer surfaces. `answered_by` can carry an answer's own text
# (observed 2026-11-29: a long "manager answer, via supervisor: …" sentence), so
# the census never writes it raw — it maps to one of these, or `other`.
ANSWERER_SURFACES = (
    "attention-board",
    "attention-watch-auto",
    "fleet-manager",
    "goal-manager",
    "topic-manager",
    "manager",
    "supervisor",
    "operator",
    "session",
)


def answerer_surface(item):
    """A bounded surface label for `answered_by` — never the raw string."""
    raw = str(item.get("answered_by") or "").strip().lower()
    if not raw:
        return "<unanswered>"
    for surface in ANSWERER_SURFACES:
        if raw == surface or raw.startswith(surface + ":") or raw.startswith(surface + " "):
            return surface
    return "other"


def wait_seconds(item):
    """Answered wait in seconds, or None when unanswered / unparseable."""
    asked = parse_ts(item.get("asked_at")) or parse_ts(item.get("created_at"))
    answered = parse_ts(item.get("answered_at"))
    if asked is None or answered is None:
        return None
    return max(0.0, (answered - asked).total_seconds())


def percentile(values, fraction):
    """Nearest-rank percentile over a non-empty list."""
    if not values:
        return None
    ordered = sorted(values)
    index = max(0, min(len(ordered) - 1, int(round(fraction * (len(ordered) - 1)))))
    return ordered[index]


def aggregate(items, ledger_dir=LEDGER_DIR, manager_dir=MANAGER_DIR):
    """Per-class stats, in CLASSES order."""
    buckets = {cls: [] for cls in CLASSES}
    for item in items:
        buckets[classify(item, manager_dir)].append(item)

    total = len(items) or 1
    rows = []
    for cls in CLASSES:
        group = buckets[cls]
        waits = [w for w in (wait_seconds(it) for it in group) if w is not None]
        answerers = {}
        tiers = {}
        for it in group:
            who = answerer_surface(it)
            answerers[who] = answerers.get(who, 0) + 1
            tier = resolve_tier(it, ledger_dir)
            tiers[tier] = tiers.get(tier, 0) + 1
        rows.append(
            {
                "class": cls,
                "count": len(group),
                "percent": round(100.0 * len(group) / total, 1),
                "answered": len(waits),
                "median_wait_s": percentile(waits, 0.50),
                "p90_wait_s": percentile(waits, 0.90),
                "answerers": answerers,
                "tiers": tiers,
            }
        )
    return rows


# ------------------------------------------------------------------- the output


def write_csv(path, items, ledger_dir=LEDGER_DIR, manager_dir=MANAGER_DIR):
    """Ids, classes, timestamps, answerers, tiers — never a payload."""
    with open(path, "w", encoding="utf-8", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(
            [
                "item_id",
                "class",
                "asked_at",
                "answered_at",
                "wait_seconds",
                "answerer",
                "producer_tier",
                "interrupt_class",
                "provenance_class",
            ]
        )
        for item in items:
            wait = wait_seconds(item)
            writer.writerow(
                [
                    item.get("item_id", ""),
                    classify(item, manager_dir),
                    item.get("asked_at", ""),
                    item.get("answered_at", ""),
                    "" if wait is None else round(wait, 1),
                    answerer_surface(item),
                    resolve_tier(item, ledger_dir),
                    item.get("interrupt_class", ""),
                    item.get("provenance_class", ""),
                ]
            )


def render_markdown(rows, meta):
    lines = [
        f"# Attention card census — {meta['since']} → {meta['until']}",
        "",
        f"Total: {meta['total']} cards · pages read: {meta['pages']} · "
        f"window: {meta['since']} → {meta['until']}",
        "",
        "| class | count | % | answered | median wait | p90 wait | answerers | tiers |",
        "|---|---|---|---|---|---|---|---|",
    ]
    for row in rows:
        median = "-" if row["median_wait_s"] is None else f"{row['median_wait_s']:.0f}s"
        p90 = "-" if row["p90_wait_s"] is None else f"{row['p90_wait_s']:.0f}s"
        answerers = ", ".join(f"{k}={v}" for k, v in sorted(row["answerers"].items()))
        tiers = ", ".join(f"{k}={v}" for k, v in sorted(row["tiers"].items()))
        lines.append(
            f"| {row['class']} | {row['count']} | {row['percent']}% | "
            f"{row['answered']} | {median} | {p90} | {answerers} | {tiers} |"
        )
    return "\n".join(lines) + "\n"


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Classify every attention card in a window and report by class.",
        epilog=(
            "manager-answerable excludes, in this order: (1) cards a manager or cron "
            "job produced — a manager session is resolved through "
            f"{MANAGER_DIR}/<sid>.json; (2) provenance_class=hook mirrors of a "
            "session's own closer line; (3) any card whose payload or option labels "
            "match the operator-only word set (scripts/attention_operator_words.py): "
            f"{OPERATOR_WORD_PATTERN}"
        ),
    )
    parser.add_argument("--start", required=True, help="window start, ISO date or datetime")
    parser.add_argument("--days", type=int, default=7, help="window length in days (default 7)")
    parser.add_argument("--store", default=STORE)
    parser.add_argument("--page-size", type=int, default=PAGE_SIZE)
    parser.add_argument("--max-pages", type=int, default=MAX_PAGES)
    parser.add_argument("--out", default=OUT_DIR, help="output directory")
    parser.add_argument("--json", action="store_true", help="print the aggregate as JSON")
    args = parser.parse_args(argv)

    since = parse_ts(args.start)
    if since is None:
        print(f"REFUSED: unparseable --start {args.start!r}")
        return 2
    if args.days <= 0:
        print(f"REFUSED: --days must be positive, got {args.days}")
        return 2
    until = since + timedelta(days=args.days)

    try:
        items, meta = fetch_until(
            args.store, STORE_TIMEOUT, since, args.page_size, args.max_pages
        )
    except (urllib.error.URLError, OSError) as err:
        print(f"FAILED: attention store unreachable at {args.store} ({err})")
        return 1
    except json.JSONDecodeError as err:
        print(f"FAILED: attention store returned unparseable history ({err})")
        return 1

    if meta.get("refused"):
        print(f"REFUSED: {meta['refused']}")
        return 2

    window = []
    for item in items:
        ts = ts_of(item)
        if ts is not None and since <= ts < until:
            window.append(item)

    rows = aggregate(window)
    report_meta = {
        "since": since.isoformat(),
        "until": until.isoformat(),
        "total": len(window),
        "pages": meta.get("pages", 0),
        "shifted": meta.get("shifted", 0),
    }

    os.makedirs(args.out, exist_ok=True)
    stem = f"census-{since.date()}-{args.days}d"
    write_csv(os.path.join(args.out, f"{stem}.csv"), window)
    markdown = render_markdown(rows, report_meta)
    with open(os.path.join(args.out, f"{stem}.md"), "w", encoding="utf-8") as handle:
        handle.write(markdown)

    if args.json:
        print(json.dumps({"meta": report_meta, "rows": rows}, indent=2))
    else:
        print(markdown, end="")
    return 0


if __name__ == "__main__":
    sys.exit(main())
