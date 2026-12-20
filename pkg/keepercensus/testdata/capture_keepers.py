#!/usr/bin/env python3
"""Capture the keeper-census keepers parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_keepers.py \
        > pkg/keepercensus/testdata/keepers_golden.jsonl

One JSON object per line: `fn` names the Python function, `name` the case, the
inputs, and `want` the Python's answer. Each case builds a temp vault, runs the
real `scan()`, and injects only the probes (`read_live`, `cadence`,
`fleet_session`, `notify`) the way the Python test suite does.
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
    """Write the pages into a temp vault, scan it, and return (world, by_session, texts)."""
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
                               topics=spec_.get("topics", ()))
            else:
                text = page(kind, name, sid=spec_.get("sid", ""),
                            status=spec_.get("status", "in_progress"),
                            phase=spec_.get("phase", "execution"),
                            goals=spec_.get("goals", ()),
                            topics=spec_.get("topics", ()))
        rel = PAGE_DIRS[kind] + "/" + name + ".md"
        texts[rel] = text
        with open(os.path.join(tmp, rel), "w", encoding="utf-8") as fh:
            fh.write(text)
    pages, by_session, by_name, goal_topics = k.scan(tmp)
    states = states or {}
    world = {
        "vault": tmp,
        "live": {sid: {"sessionId": sid, "name": sid} for sid in (live or [])},
        "by_session": by_session,
        "by_name": by_name,
        "goal_topics": goal_topics,
        "legs": legs if legs is not None else {"topic": True, "goal": True, "worker": True},
        "cadence": lambda subject, branch, vault: states.get(f"{branch}:{subject}",
                                                             "UNREADABLE"),
        "fleet": fleet,
    }
    return world, by_session, texts


def find(by_name, kind, name):
    return by_name[(kind, name)]


ALL_LEGS = {"topic": True, "goal": True, "worker": True}
NO_GOAL_LEG = {"topic": True, "goal": False, "worker": True}

KEEPER_CASES = [
    # topic pages: kept by the fleet round when the topic leg exists, else unkept
    ("topic-kept", [{"kind": "topic", "name": "T", "sid": "t-sid"}], ["t-sid"], {}, ALL_LEGS,
     ("topic", "T")),
    ("topic-no-leg", [{"kind": "topic", "name": "T", "sid": "t-sid"}], ["t-sid"], {},
     {"topic": False, "goal": True, "worker": True}, ("topic", "T")),
    # topicless goal: kept by the fleet round only inside its population
    ("topicless-goal-kept", [{"kind": "goal", "name": "G", "sid": "g-sid"}], ["g-sid"], {},
     ALL_LEGS, ("goal", "G")),
    ("topicless-goal-no-leg", [{"kind": "goal", "name": "G", "sid": "g-sid"}], ["g-sid"], {},
     NO_GOAL_LEG, ("goal", "G")),
    ("topicless-goal-outside-population",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "status": "next", "phase": "todo"}],
     ["g-sid"], {}, ALL_LEGS, ("goal", "G")),
    # a topic-declared goal: topic manager owns it when armed
    ("goal-under-armed-topic",
     [{"kind": "topic", "name": "T", "sid": "t-sid"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"]}],
     ["t-sid", "g-sid"], {"topic:T": "OK"}, ALL_LEGS, ("goal", "G")),
    # flagged goal under an unkept (unarmed, no session) topic: the tick keeps it
    ("flagged-goal-under-unkept-topic",
     [{"kind": "topic", "name": "T"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"], "flagged": True}],
     ["g-sid"], {"topic:T": "UNARMED"}, ALL_LEGS, ("goal", "G")),
    ("unflagged-goal-under-unkept-topic",
     [{"kind": "topic", "name": "T"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"]}],
     ["g-sid"], {"topic:T": "UNARMED"}, ALL_LEGS, ("goal", "G")),
    ("agent-flagged-goal-not-kept-by-tick",
     [{"kind": "topic", "name": "T"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"], "flagged": True,
       "flag_set_by": "agent"}],
     ["g-sid"], {"topic:T": "UNARMED"}, ALL_LEGS, ("goal", "G")),
    ("cannot-tell-topic-hands-nothing-to-tick",
     [{"kind": "topic", "name": "T", "sid": "topic-sid"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"], "flagged": True}],
     ["g-sid", "topic-sid"], {"topic:T": "UNARMED"}, ALL_LEGS, ("goal", "G")),
    ("live-topic-stopped-loop-keeps-goal-unkept",
     [{"kind": "topic", "name": "T", "sid": "topic-sid"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"], "flagged": True}],
     ["g-sid", "topic-sid"], {"topic:T": "STOPPED"}, ALL_LEGS, ("goal", "G")),
    ("flagged-goal-outside-eligible-population",
     [{"kind": "topic", "name": "T"},
      {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"], "flagged": True,
       "status": "hold"}],
     ["g-sid"], {"topic:T": "UNARMED"}, ALL_LEGS, ("goal", "G")),
    # worker pages: a live goal manager's loop unread defers the worker
    ("live-stopped-goal-manager-leaves-worker-unkept",
     [{"kind": "goal", "name": "G", "sid": "g-sid"},
      {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G"]}],
     ["g-sid", "w-sid"], {"goal:G": "STOPPED"}, ALL_LEGS, ("task", "W")),
    ("worker-kept-by-goal-manager",
     [{"kind": "goal", "name": "G", "sid": "g-sid"},
      {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G"]}],
     ["g-sid", "w-sid"], {"goal:G": "OK"}, ALL_LEGS, ("task", "W")),
    ("worker-fleet-round-no-goal",
     [{"kind": "task", "name": "W", "sid": "w-sid"}],
     ["w-sid"], {}, ALL_LEGS, ("task", "W")),
    ("unreadable-loop-probe-cannot-tell",
     [{"kind": "topic", "name": "T", "sid": "t-sid", "body": "## Goals\n- [[G]]\n"},
      {"kind": "goal", "name": "G", "sid": "g-sid"},
      {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G"]}],
     ["t-sid", "g-sid", "w-sid"], {"topic:T": "OK", "goal:G": "UNREADABLE"}, ALL_LEGS,
     ("task", "W")),
    ("double-kept-worker-two-goal-managers",
     [{"kind": "goal", "name": "G1", "sid": "g1-sid"},
      {"kind": "goal", "name": "G2", "sid": "g2-sid"},
      {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G1", "G2"]}],
     ["g1-sid", "g2-sid", "w-sid"], {"goal:G1": "OK", "goal:G2": "OK"}, ALL_LEGS,
     ("task", "W")),
]

for name, files, live, states, legs, (kind, pname) in KEEPER_CASES:
    world, _, texts = build(files, live, states, legs)
    p = find(world["by_name"], kind, pname)
    keepers, why, cannot = k.keepers_of(p, world)
    emit({"fn": "keepers_of", "name": name, "page_texts": texts, "live": live,
          "states": states, "legs": legs, "page": [kind, pname],
          "want": {"keepers": keepers, "why": why, "cannot": cannot}})

# --- owner ----------------------------------------------------------------
OWNER_CASES = [
    ("owner-no-page", [], [], {}, ("topic", "Missing")),
    ("owner-no-session", [{"kind": "topic", "name": "T"}], [], {"topic:T": "OK"},
     ("topic", "T")),
    ("owner-live-armed", [{"kind": "topic", "name": "T", "sid": "t-sid"}], ["t-sid"],
     {"topic:T": "OK"}, ("topic", "T")),
    ("owner-live-unarmed", [{"kind": "topic", "name": "T", "sid": "t-sid"}], ["t-sid"],
     {"topic:T": "UNARMED"}, ("topic", "T")),
    ("owner-absent", [{"kind": "topic", "name": "T", "sid": "t-sid"}], [],
     {"topic:T": "OK"}, ("topic", "T")),
]
for name, files, live, states, (kind, pname) in OWNER_CASES:
    world, _, texts = build(files, live, states)
    got = k.owner(kind, pname, world)
    emit({"fn": "owner", "name": name, "page_texts": texts, "live": live, "states": states,
          "page": [kind, pname], "want": got})

# --- _red -----------------------------------------------------------------
for name, keepers in [("red-unkept", []), ("red-double-kept", ["a", "b"]),
                      ("red-single", ["a"])]:
    emit({"fn": "red", "name": name, "keepers": keepers, "want": k._red(keepers)})

# --- _page_for ------------------------------------------------------------
PAGE_FOR_CASES = [
    ("page-for-none", []),
    ("page-for-single", [["topic", "T"]]),
    ("page-for-precedence", [["task", "W"], ["goal", "G"], ["topic", "T"]]),
]
for name, pages in PAGE_FOR_CASES:
    by_session = {"sid": [{"kind": kd, "name": nm} for kd, nm in pages]}
    got = k._page_for("sid", by_session)
    emit({"fn": "page_for", "name": name, "pages": pages,
          "want": None if got is None else f"{got['kind']}:{got['name']}"})

# --- goal_rung_cannot -----------------------------------------------------
GOAL_RUNG_CASES = [
    ("goal-rung-cannot-none", [{"kind": "goal", "name": "G", "sid": "g-sid"}], ["g-sid"],
     {"goal:G": "OK"}),
    ("goal-rung-cannot-one", [{"kind": "goal", "name": "G", "sid": "g-sid"}], ["g-sid"],
     {"goal:G": "UNREADABLE"}),
    ("goal-rung-cannot-skips-non-in-progress",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "status": "next", "phase": "todo"}],
     ["g-sid"], {"goal:G": "UNREADABLE"}),
]
for name, files, live, states in GOAL_RUNG_CASES:
    world, _, texts = build(files, live, states)
    emit({"fn": "goal_rung_cannot", "name": name, "page_texts": texts, "live": live,
          "states": states, "want": k.goal_rung_cannot(world)})

# --- flagged_tick_keeps ---------------------------------------------------
TICK_CASES = [
    ("tick-keeps-operator-flag",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "flagged": True}], ["g-sid"],
     ALL_LEGS, True),
    ("tick-not-kept-no-goal-leg",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "flagged": True}], ["g-sid"],
     NO_GOAL_LEG, False),
    ("tick-not-kept-unflagged",
     [{"kind": "goal", "name": "G", "sid": "g-sid"}], ["g-sid"], ALL_LEGS, False),
    ("tick-not-kept-agent-flag",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "flagged": True,
       "flag_set_by": "agent"}], ["g-sid"], ALL_LEGS, False),
    ("tick-not-kept-status-next",
     [{"kind": "goal", "name": "G", "sid": "g-sid", "flagged": True, "status": "next",
       "phase": "todo"}], ["g-sid"], ALL_LEGS, False),
]
for name, files, live, legs, want in TICK_CASES:
    world, _, texts = build(files, live, {}, legs)
    p = find(world["by_name"], "goal", "G")
    got = k.flagged_tick_keeps(p, world)
    emit({"fn": "flagged_tick_keeps", "name": name, "page_texts": texts, "live": live,
          "legs": legs, "page": ["goal", "G"], "want": got})

# --- prefetch_owners ------------------------------------------------------
files = [{"kind": "topic", "name": "T", "sid": "t-sid"},
         {"kind": "goal", "name": "G", "sid": "g-sid", "topics": ["T"]},
         {"kind": "task", "name": "W", "sid": "w-sid", "goals": ["G"]}]
world, _, texts = build(files, ["t-sid", "g-sid", "w-sid"], {"topic:T": "OK", "goal:G": "OK"})
k.prefetch_owners(world)
warm = {}
for key, value in sorted(world["owners"].items()):
    warm[f"{key[0]}:{key[1]}"] = {
        "live": value["live"], "cadence": value["cadence"], "owns": value["owns"],
        "cannot": value["cannot"], "why": value["why"],
    }
emit({"fn": "prefetch_owners", "name": "prefetch-warms-owner-cache", "page_texts": texts,
      "live": ["t-sid", "g-sid", "w-sid"],
      "states": {"topic:T": "OK", "goal:G": "OK"}, "want": warm})
