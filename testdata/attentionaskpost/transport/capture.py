#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s TRANSPORT slice helpers into `fixtures.json`.

Slice 3 of six; slices 4-6 get their own directories. The helper functions are
imported from the frozen Python module at `a4561d23e` — the last revision that
carries all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in 8b54316a5). Usage:
    ATTENTION_ASK_SCRIPTS=/path/to/scripts \
        python3 testdata/attentionaskpost/transport/capture.py > fixtures.json
"""

import importlib.util
import json
import os
import sys
import tempfile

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
            "point ATTENTION_ASK_SCRIPTS at a checkout of a4561d23e",
            file=sys.stderr,
        )
        return 2
    # Never inherit the operator's live store token/state: a captured `_headers`
    # case would otherwise leak the bearer token into fixtures.json.
    for key in ("ATTENTION_STORE_TOKEN", "ATTENTION_STATE_DIR", "CLAUDE_CODE_SESSION_ID"):
        os.environ.pop(key, None)
    os.environ["ATTENTION_STORE_URL"] = "http://127.0.0.1:9"
    module = load()

    cases = []

    def add(name, call, value):
        cases.append({"name": name, "call": call, "value": value})

    add("store-item-id-valid",
        'is_store_item_id("0123456789abcdef0123456789abcdef")',
        module.is_store_item_id("0123456789abcdef0123456789abcdef"))
    add("store-item-id-short",
        'is_store_item_id("abc")',
        module.is_store_item_id("abc"))
    add("keeper-tag-manager",
        'keeper_tag("goal", "abc123", "OK")',
        module.keeper_tag("goal", "abc123", "OK"))
    add("keeper-tag-operator",
        'keeper_tag("", "", "")',
        module.keeper_tag("", "", ""))
    add("headers-no-token",
        "_headers({}) with ATTENTION_STORE_TOKEN unset",
        module._headers({}))
    module.TOKEN = "tok"
    add("headers-with-token",
        "_headers({'Content-Type': 'application/json'}) with TOKEN='tok'",
        module._headers({"Content-Type": "application/json"}))
    module.TOKEN = ""
    add("truncated-ref-hex-short",
        '_truncated_ref("owner:abc123")',
        module._truncated_ref("owner:abc123"))
    add("truncated-ref-dashless-uuid",
        '_truncated_ref("owner:" + "0123456789abcdef0123456789abcdef")',
        module._truncated_ref("owner:0123456789abcdef0123456789abcdef"))

    with tempfile.TemporaryDirectory() as tmp:
        module.STATE_DIR = tmp
        wrote = module._write_carrier("p1", module.ASKED_SUFFIX, {"questions": {}})
        read = module.read_carrier("p1", module.ASKED_SUFFIX)
        add("carrier-roundtrip",
            '_write_carrier("p1", ASKED_SUFFIX, {"questions": {}}) then read_carrier',
            {"written": wrote, "read": read})
        add("carrier-missing",
            'read_carrier("missing", ASKED_SUFFIX)',
            module.read_carrier("missing", module.ASKED_SUFFIX))

    rendered = json.dumps(cases, indent=2, sort_keys=True)
    if OUT:
        with open(OUT, "w", encoding="utf-8") as handle:
            handle.write(rendered + "\n")
    else:
        print(rendered)
    return 0


if __name__ == "__main__":
    sys.exit(main())
