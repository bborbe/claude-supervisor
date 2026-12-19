#!/usr/bin/env python3
"""Capture the keeper-census census/render parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_census.py \
        > pkg/keepercensus/testdata/census_golden.jsonl

One JSON object per line: `fn` names the Python function, `name` the case, the
inputs, and `want` the Python's answer. Each case builds a temp vault, runs the
real `scan()`, and injects only the probes the way the Python test suite does.
"""
import importlib.util
import json
import os
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "keeper-census.py")

spec = importlib.util.spec_from_file_location("keeper_census", SCRIPT)
k = importlib.util.module_from_spec(spec)
spec.loader.exec_module(k)


def emit(row):
    print(json.dumps(row, ensure_ascii=False, sort_keys=True))


def page(kind, name, sid="", status="in_progress", phase="execution", goals=(), topics=(),
         body=""):
    lines = ["---", f"page_type: {kind}", f"status: {status}", f"phase: {phase}"]
    if sid:
        lines.append(f"claude_session_id: {sid}")
    if goals:
        lines.append("goals:")
        lines += [f"    - '[[{g}]]'" for g in goals]
    if topics:
        lines.append("topics:")
        lines += [f"    - '[[{t}]]'" for t in topics]
    lines.append("---")
    return "\n".join(lines) + "\n\n" + body


def flagged(kind, name, flag="true", flag_set_by="operator", **kwargs):
    text = page(kind, name, **kwargs)
    head, rest = text.split("\n---\n", 1)
    return head + f"\nflag: {flag}\nflag_set_by: {flag_set_by}\n---\n" + rest


PAGE_DIRS = {"topic": "23 Topics", "goal": "24 Goals", "task": "25 Tasks"}


def build(files, live=None, states=None, legs=None, fleet=None):
    """Write the pages into a temp vault, scan it, and return (world, texts)."""
    tmp = tempfile.mkdtemp()
    for kind_dir in ("23 Topics", "24 Goals", "25 Tasks"):
        os.makedirs(os.path.join(tmp, kind_dir), exist_ok=True)
    texts = {}
    for spec_ in files:
        kind, name = spec_["kind"], spec_["name"]
        text = spec_.get("text")
        if text is None:
            if spec_.get("flagged"):
                text = flagged(kind, name, flag=spec_.get("flag", "true"),
                               flag_set_by=spec_.get("flag_set_by", "operator"),
                               sid=spec_.get("sid", ""),
                               status=spec_.get("status", "in_progress"),
                               phase=spec_.get("phase", "execution"),
                               goals=spec_.get("goals", ()),
                               topics=spec_.get("topics", ()),
                               body=spec_.get("body", ""))
            else:
                text = page(kind, name, sid=spec_.get("sid", ""),
                            status=spec_.get("status", "in_progress"),
                            phase=spec_.get("phase", "execution"),
                            goals=spec_.get("goals", ()),
                            topics=spec_.get("topics", ()),
                            body=spec_.get("body", ""))
        rel = PAGE_DIRS[kind] + "/" + name + ".md"
        texts[rel] = text
        with open(os.path.join(tmp, rel), "w", encoding="utf-8") as fh:
            fh.write(text)
    pages, by_session, by_name, goal_topics = k.scan(tmp)
    states = states or {}
    live_records = live or {}
    world = {
        "vault": tmp,
        "live": {sid: {"sessionId": sid, "name": live_records.get(sid, sid)}
                 for sid in live_records},
        "by_session": by_session,
        "by_name": by_name,
        "goal_topics": goal_topics,
        "legs": legs if legs is not None else {"topic": True, "goal": True, "worker": True},
        "cadence": lambda subject, branch, vault: states.get(f"{branch}:{subject}",
                                                             "UNREADABLE"),
        "fleet": fleet,
    }
    return world, texts


def rows_json(rows):
    return [{"state": r["state"], "tier": r["tier"], "name": r["name"], "sid": r["sid"],
             "keepers": r["keepers"], "red": r["red"], "why": r["why"]} for r in rows]


ALL_LEGS = {"topic": True, "goal": True, "worker": True}
NO_GOAL_LEG = {"topic": True, "goal": False, "worker": True}

CENSUS_CASES = [
    ("census-two-rows-plus-stale-mismatch",
     [{"kind": "topic", "name": "T", "sid": "topic-sid"},
      {"kind": "goal", "name": "G", "sid": "goal-sid"}],
     {"topic-sid": "manager"}, {"topic:T": "OK"}, ALL_LEGS, None),
    ("census-fully-kept",
     [{"kind": "topic", "name": "T", "sid": "topic-sid",
       "body": "## Goals\n- [[G]]\n\n## Non-goals\n"},
      {"kind": "goal", "name": "G", "sid": "goal-sid"},
      {"kind": "task", "name": "W", "sid": "worker-sid", "goals": ["G"]}],
     {"topic-sid": "topic", "goal-sid": "goal", "worker-sid": "worker"},
     {"topic:T": "OK", "goal:G": "OK"}, ALL_LEGS, None),
    ("census-unrecorded-live-session",
     [], {"stray-sid": "private-personal-xx"}, {}, ALL_LEGS, None),
    ("census-fleet-manager-kept-by-operator",
     [], {"fleet-sid": "Fleet Manager"}, {}, ALL_LEGS, None),
    ("census-not-live-page",
     [{"kind": "goal", "name": "G", "sid": "dead-sid"}], {}, {}, ALL_LEGS, None),
    ("census-page-shares-session",
     [{"kind": "topic", "name": "T", "sid": "shared-sid"},
      {"kind": "goal", "name": "G", "sid": "shared-sid"}], {}, {}, ALL_LEGS, None),
    ("census-session-pages-of-kinds",
     [{"kind": "topic", "name": "T", "sid": "shared-sid"},
      {"kind": "goal", "name": "G", "sid": "shared-sid"}],
     {"shared-sid": "manager"}, {"topic:T": "OK"}, ALL_LEGS, None),
    ("census-double-kept",
     [{"kind": "topic", "name": "T1", "sid": "t1-sid",
       "body": "## Goals\n- [[Shared]]\n\n## Non-goals\n"},
      {"kind": "topic", "name": "T2", "sid": "t2-sid",
       "body": "## Goals\n- [[Shared]]\n\n## Non-goals\n"},
      {"kind": "goal", "name": "Shared", "sid": "g-sid"}],
     {"t1-sid": "m1", "t2-sid": "m2", "g-sid": "m3"},
     {"topic:T1": "OK", "topic:T2": "OK"}, ALL_LEGS, None),
    ("census-unkept-topicless-goal",
     [{"kind": "goal", "name": "Orphan", "sid": "g-sid"}],
     {"g-sid": "manager"}, {"goal:Orphan": "OK"}, NO_GOAL_LEG, None),
    ("census-cannot-tell",
     [{"kind": "topic", "name": "T", "sid": "t-sid", "body": "## Goals\n- [[G]]\n"},
      {"kind": "goal", "name": "G", "sid": "g-sid"},
      {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G"]}],
     {"t-sid": "t", "g-sid": "g", "w-sid": "w"},
     {"topic:T": "OK", "goal:G": "UNREADABLE"}, ALL_LEGS, None),
    ("census-stale-truncation",
     [{"kind": "goal", "name": f"G{i:02d}", "sid": f"dead-{i:02d}"} for i in range(12)],
     {}, {}, ALL_LEGS, None),
]

for name, files, live, states, legs, fleet in CENSUS_CASES:
    world, texts = build(files, live, states, legs, fleet)
    rows, mismatches = k.census(world)
    emit({"fn": "census", "name": name, "page_texts": texts,
          "live": live, "states": states, "legs": legs,
          "fleet": fleet, "want": {"rows": rows_json(rows), "mismatches": mismatches}})

# --- render ---------------------------------------------------------------
render_rows = []
for name, files, live, states, legs, fleet in CENSUS_CASES[:3]:
    world, texts = build(files, live, states, legs, fleet)
    rows, mismatches = k.census(world)
    render_rows.append((name, rows, mismatches, len(world["live"]), legs, world["vault"]))

for name, rows, mismatches, live_count, legs, vault in render_rows:
    text, unkept, double = k.render(rows, mismatches, live_count, legs, "/vault")
    emit({"fn": "render", "name": "render-" + name, "rows": rows_json(rows),
          "mismatches": mismatches, "live_count": live_count, "legs": legs,
          "vault": "/vault", "card": None, "goal_cannot": 0,
          "want": {"text": text, "unkept": unkept, "double": double}})

world, texts = build(
    [{"kind": "goal", "name": "Orphan", "sid": "g-sid"}], {"g-sid": "manager"},
    {"goal:Orphan": "OK"}, NO_GOAL_LEG)
rows, mismatches = k.census(world)
text, unkept, double = k.render(rows, mismatches, 1, NO_GOAL_LEG, "/vault",
                                card="item-1", goal_cannot=2)
emit({"fn": "render", "name": "render-card-and-goal-cannot",
      "rows": rows_json(rows), "mismatches": mismatches, "live_count": 1,
      "legs": NO_GOAL_LEG, "vault": "/vault", "card": "item-1", "goal_cannot": 2,
      "want": {"text": text, "unkept": unkept, "double": double}})

# a not-live truncation case: 12 dead pages -> 10 printed, 2 counted
world, texts = build(
    [{"kind": "goal", "name": f"G{i:02d}", "sid": f"dead-{i:02d}"} for i in range(12)],
    {}, {}, ALL_LEGS)
rows, mismatches = k.census(world)
text, unkept, double = k.render(rows, mismatches, 0, ALL_LEGS, "/vault")
emit({"fn": "render", "name": "render-not-live-truncation",
      "rows": rows_json(rows), "mismatches": mismatches, "live_count": 0,
      "legs": ALL_LEGS, "vault": "/vault", "card": None, "goal_cannot": 0,
      "want": {"text": text, "unkept": unkept, "double": double}})

# --- _kind_of -------------------------------------------------------------
for tier, want in (("fleet-mgr", "fleet"), ("topic-mgr", "topic"), ("goal-mgr", "goal"),
                   ("worker", "task"), ("none", "none")):
    emit({"fn": "kind_of", "name": "kind-of-" + tier, "tier": tier, "want": want})
