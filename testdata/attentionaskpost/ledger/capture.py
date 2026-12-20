#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s LEDGER slice helpers into `fixtures.json`.

Slice 4 of six; slices 5-6 get their own directories. The helper functions are
imported from the frozen Python module at `a4561d23e` — the last revision that
carries all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in 8b54316a5). Usage:
    python3 testdata/attentionaskpost/ledger/capture.py \
        --scripts <checkout>/scripts --out testdata/attentionaskpost/ledger/fixtures.json
"""

import importlib.util
import json
import os
import sys
import tempfile
import types

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
SCRIPTS = os.environ.get("ATTENTION_ASK_SCRIPTS") or os.path.join(REPO, "scripts")
OUT = None
if "--scripts" in sys.argv:
    SCRIPTS = sys.argv[sys.argv.index("--scripts") + 1]
if "--out" in sys.argv:
    OUT = sys.argv[sys.argv.index("--out") + 1]
SCRIPT = os.path.join(SCRIPTS, "attention-ask.py")


def load():
    spec = importlib.util.spec_from_file_location("attention_ask_frozen", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    if not os.path.isfile(SCRIPT):
        print(
            f"missing {SCRIPT}: scripts/attention-ask.py was deleted in 8b54316a5; "
            "point --scripts at a checkout of a4561d23e",
            file=sys.stderr,
        )
        return 2
    for key in ("ATTENTION_STORE_TOKEN", "ATTENTION_STATE_DIR", "CLAUDE_CODE_SESSION_ID"):
        os.environ.pop(key, None)
    os.environ["ATTENTION_STORE_URL"] = "http://127.0.0.1:9"
    module = load()
    module.time = types.SimpleNamespace(time=lambda: 1800000000.0)
    module.resolved_session_id = lambda: "sess-1"

    cases = []

    def add(name, call, value):
        cases.append({"name": name, "call": call, "value": value})

    with tempfile.TemporaryDirectory() as tmp:
        module.STATE_DIR = tmp
        wrote = module.record_asked("p1", "dedup-1", "mgr-1", 900)
        asked = module.read_carrier("p1", module.ASKED_SUFFIX)
        add("record-asked-roundtrip",
            'record_asked("p1", "dedup-1", "mgr-1", 900)',
            {"written": wrote, "read": asked})

        module.record_posted_closer("prod-1", "pick — a", "dedup-1", item_id="item-1")
        posted_prod = module.read_carrier("prod-1", ".posted.json")
        posted_sess = module.read_carrier("sess-1", ".posted.json")
        add("record-posted-closer-both-keys",
            'record_posted_closer("prod-1", "pick — a", "dedup-1", item_id="item-1")',
            {"producer": posted_prod, "session": posted_sess})

        module.record_posted_closer("prod-1", "", "dedup-2")
        add("record-posted-closer-empty-closer",
            'record_posted_closer("prod-1", "", "dedup-2")',
            {"noop": True})

    module.STORE = "http://127.0.0.1:9"
    module.STORE_TIMEOUT = 1
    try:
        module.fetch_item("abc")
        fetch_error = None
    except Exception as exc:  # noqa: BLE001 - the error class is the captured value
        fetch_error = type(exc).__name__
    add("fetch-item-dead-store",
        'fetch_item("abc") against http://127.0.0.1:9',
        {"error": fetch_error})

    rendered = json.dumps(cases, indent=2, sort_keys=True, ensure_ascii=False)
    if OUT:
        with open(OUT, "w", encoding="utf-8") as handle:
            handle.write(rendered + "\n")
    else:
        print(rendered)
    return 0


if __name__ == "__main__":
    sys.exit(main())
