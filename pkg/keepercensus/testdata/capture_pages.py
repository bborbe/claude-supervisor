#!/usr/bin/env python3
"""Capture the keeper-census page-reads parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_pages.py \
        > pkg/keepercensus/testdata/pages_golden.jsonl

One JSON object per line: `fn` names the Python function, `name` the case, the
inputs, and `want` the Python's answer. `scan` rows carry a `files` map (relative
path → page text) that the Go test writes into a fresh temp vault and scans.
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


# --- _read ----------------------------------------------------------------
with tempfile.TemporaryDirectory() as tmp:
    good = os.path.join(tmp, "p.md")
    with open(good, "w", encoding="utf-8") as fh:
        fh.write("---\nstatus: next\n---\n")
    emit({"fn": "_read", "name": "read-existing", "text": "---\nstatus: next\n---\n",
          "want": k._read(good)})
    emit({"fn": "_read", "name": "read-missing", "want": k._read(os.path.join(tmp, "nope.md"))})

# --- frontmatter ----------------------------------------------------------
FRONTMATTER = [
    ("frontmatter-basic", "---\nstatus: in_progress\nphase: execution\n---\nbody"),
    ("frontmatter-crlf", "---\r\nstatus: next\r\n---\r\nbody"),
    ("frontmatter-absent", "no frontmatter here"),
    ("frontmatter-unterminated", "---\nstatus: next\n"),
    ("frontmatter-midfile-not-a-block", "body\n---\nstatus: next\n---\n"),
    ("frontmatter-empty-block", "---\n---\nbody"),
]
for name, text in FRONTMATTER:
    emit({"fn": "frontmatter", "name": name, "text": text, "want": k.frontmatter(text)})

# --- scalar ---------------------------------------------------------------
SCALAR = [
    ("scalar-plain", "status: in_progress\nphase: execution", "status"),
    ("scalar-quoted-double", 'name: "Alpha"', "name"),
    ("scalar-quoted-single", "name: 'Alpha'", "name"),
    ("scalar-null-word", "claude_session_id: null", "claude_session_id"),
    ("scalar-tilde", "claude_session_id: ~", "claude_session_id"),
    ("scalar-none-word", "claude_session_id: none", "claude_session_id"),
    ("scalar-nil-word", "claude_session_id: nil", "claude_session_id"),
    ("scalar-null-uppercase", "status: NULL", "status"),
    ("scalar-empty-value", "phase:\nstatus: in_progress", "phase"),
    ("scalar-missing-key", "status: next", "phase"),
    ("scalar-inline-comment-kept", "status: in_progress  # note", "status"),
]
for name, fm, key in SCALAR:
    emit({"fn": "scalar", "name": name, "fm": fm, "key": key, "want": k.scalar(fm, key)})

# --- links ----------------------------------------------------------------
LINKS = [
    ("links-inline", "topics: ['[[A]]', '[[B|alias]]']", "topics"),
    ("links-block", "topics:\n  - '[[Alpha]]'\n  - '[[Beta#h]]'", "topics"),
    ("links-absent", "status: next", "topics"),
    ("links-goals-block", "goals:\n    - '[[Goal One]]'\n    - '[[Goal Two]]'", "goals"),
]
for name, fm, key in LINKS:
    emit({"fn": "links", "name": name, "fm": fm, "key": key, "want": k.links(fm, key)})

# --- section_links --------------------------------------------------------
SECTION = [
    ("section-goals-h2", "## Goals\n- [[A]]\n- [[B]]\n## Split\n- [[C]]\n", "Goals"),
    ("section-goals-eof", "## Goals\n- [[A]]\n* [[B]]\n", "Goals"),
    ("section-goals-ends-at-h1", "## Goals\n- [[A]]\n# Split\n- [[B]]\n", "Goals"),
    ("section-absent", "# Title\n- [[A]]\n", "Goals"),
    ("section-aliased", "## Goals\n- [[A|alias]]\n- [[B#h]]\n", "Goals"),
    ("section-empty", "## Goals\n## Split\n- [[C]]\n", "Goals"),
]
for name, text, heading in SECTION:
    emit({"fn": "section_links", "name": name, "text": text, "heading": heading,
          "want": k.section_links(text, heading)})

# --- page_dirs ------------------------------------------------------------
with tempfile.TemporaryDirectory() as tmp:
    for d in ("23 Topics", "24 Goals"):
        os.makedirs(os.path.join(tmp, d))
    emit({"fn": "page_dirs", "name": "page-dirs-some", "dirs": ["23 Topics", "24 Goals"],
          "want": [os.path.basename(p) for p in k.page_dirs(tmp)]})
    emit({"fn": "page_dirs", "name": "page-dirs-empty", "dirs": [], "want": []})

# --- session_ids ----------------------------------------------------------
SIDS = [
    ("sids-primary", "claude_session_id: abc-123\nstatus: in_progress"),
    ("sids-metrics", "metrics_sessions:\n    - session_id: s1\n      started_at: x\n"
                     "    - session_id: s2\n      started_at: y"),
    ("sids-both", "claude_session_id: abc-123\nmetrics_sessions:\n    - session_id: s1\n"),
    ("sids-empty-primary", "claude_session_id:\nstatus: next"),
    ("sids-null-primary", "claude_session_id: null"),
    ("sids-null-in-metrics", "metrics_sessions:\n    - session_id: null\n    - session_id: s2"),
    ("sids-absent", "status: in_progress"),
    ("sids-quoted-metrics", 'metrics_sessions:\n    - session_id: "s1"\n'),
    ("sids-dash-line", "metrics_sessions:\n- session_id: s9\n"),
]
for name, fm in SIDS:
    emit({"fn": "session_ids", "name": name, "fm": fm, "want": sorted(k.session_ids(fm))})

# --- scan -----------------------------------------------------------------
SCAN_VAULT = {
    "23 Topics/Topic A.md": (
        "---\npage_type: topic\nstatus: in_progress\nphase: execution\n"
        "claude_session_id: topic-sid\n---\n## Goals\n- [[Goal One]]\n- [[Goal Two]]\n"
    ),
    "24 Goals/Goal One.md": (
        "---\npage_type: goal\nstatus: in_progress\nphase: execution\n"
        "claude_session_id: goal-sid\ntopics:\n    - '[[Topic A]]'\n---\nbody\n"
    ),
    "24 Goals/Goal Two.md": (
        "---\npage_type: goal\nstatus: next\nphase: todo\n---\nbody\n"
    ),
    "25 Tasks/Task W.md": (
        "---\npage_type: task\nstatus: in_progress\nphase: execution\n"
        "goals:\n    - '[[Goal One]]'\nmetrics_sessions:\n"
        "    - session_id: w1\n      started_at: x\n---\nbody\n"
    ),
    "25 Tasks/Task Done.md": (
        "---\npage_type: task\nstatus: completed\nclaude_session_id: dead-sid\n---\n"
    ),
    "25 Tasks/notes.txt": "not a page\n",
}
with tempfile.TemporaryDirectory() as tmp:
    for rel, text in SCAN_VAULT.items():
        path = os.path.join(tmp, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)
    pages, by_session, by_name, goal_topics = k.scan(tmp)
    emit({
        "fn": "scan",
        "name": "scan-basic",
        "files": SCAN_VAULT,
        "want": {
            "pages": [
                {"kind": p["kind"], "name": p["name"], "fm": p["fm"],
                 "sids": sorted(p["sids"]), "status": p["status"], "phase": p["phase"],
                 "goals": p["goals"], "topics": p["topics"]}
                for p in pages
            ],
            "by_session": {sid: [f"{p['kind']}:{p['name']}" for p in ps]
                           for sid, ps in by_session.items()},
            "by_name": [f"{kind}:{name}" for kind, name in by_name.keys()],
            "goal_topics": goal_topics,
        },
    })
