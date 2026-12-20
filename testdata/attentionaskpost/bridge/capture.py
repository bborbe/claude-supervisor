#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s SIBLING BRIDGE slice into `fixtures.json`.

Slice 6 of six. Captures the bridge functions whose values the Go port can
reproduce — `_self_goals` (the stdout of `session-scope.py --self <id> --json`,
filtered) and `producer_kind_for` / `session_role` — from the frozen Python at
`a4561d23e`. `_load`, `_scripts_dir` and `_run_script` are Python-only
mechanics replaced by static Go imports; the README names them. Usage:
    ATTENTION_ASK_SCRIPTS=/path/to/scripts \
        python3 testdata/attentionaskpost/bridge/capture.py > fixtures.json
"""

import importlib.util
import json
import os
import shutil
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
ATTRIBUTION = os.path.join(SCRIPTS, "answered-attribution.py")


def load_from(directory):
    spec = importlib.util.spec_from_file_location(
        "attention_ask_frozen", os.path.join(directory, "attention-ask.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def self_goals_case(name, call, stub_source=None):
    """Run `_self_goals("p")` against a stub `session-scope.py` in a temp scripts dir."""
    with tempfile.TemporaryDirectory() as tmp:
        shutil.copy(SCRIPT, os.path.join(tmp, "attention-ask.py"))
        shutil.copy(ATTRIBUTION, os.path.join(tmp, "answered-attribution.py"))
        if stub_source is not None:
            with open(os.path.join(tmp, "session-scope.py"), "w", encoding="utf-8") as handle:
                handle.write(stub_source)
        module = load_from(tmp)
        value = module._self_goals("p")
    return {"name": name, "call": call, "value": value}


def main():
    if not os.path.isfile(SCRIPT):
        print(
            f"missing {SCRIPT}: scripts/attention-ask.py was deleted in 8b54316a5; "
            "point --scripts at a checkout of a4561d23e",
            file=sys.stderr,
        )
        return 2
    # Never inherit the operator's live store token/state or vault: a capture must
    # not touch the real attention store or read the real Obsidian vault.
    for key in (
        "ATTENTION_STORE_TOKEN", "ATTENTION_STATE_DIR", "CLAUDE_CODE_SESSION_ID",
        "OBSIDIAN_DIR", "ATTENTION_SESSION_ROLE_TIMEOUT",
    ):
        os.environ.pop(key, None)
    os.environ["ATTENTION_STORE_URL"] = "http://127.0.0.1:9"

    cases = []

    cases.append(self_goals_case(
        "self-goals-two",
        '_self_goals("p") with session-scope.py printing {"self_goals": ["Goal A", "Goal B"]}',
        'import sys\nsys.stdout.write(\'{"self_goals": ["Goal A", "Goal B"]}\')\n',
    ))
    cases.append(self_goals_case(
        "self-goals-filtered",
        '_self_goals("p") with session-scope.py printing '
        '{"self_goals": ["", "Goal A", 7, null, "Goal B"]}',
        'import sys\nsys.stdout.write(\'{"self_goals": ["", "Goal A", 7, null, "Goal B"]}\')\n',
    ))
    cases.append(self_goals_case(
        "self-goals-invalid-json",
        '_self_goals("p") with session-scope.py printing not-json',
        'import sys\nsys.stdout.write("not-json")\n',
    ))
    cases.append(self_goals_case(
        "self-goals-nonzero-exit",
        '_self_goals("p") with session-scope.py printing {"self_goals": ["Goal A"]} and exiting 1',
        'import sys\nsys.stdout.write(\'{"self_goals": ["Goal A"]}\')\nsys.exit(1)\n',
    ))
    cases.append(self_goals_case(
        "self-goals-missing-sibling",
        '_self_goals("p") with session-scope.py absent',
        None,
    ))
    cases.append(self_goals_case(
        "self-goals-non-list",
        '_self_goals("p") with session-scope.py printing {"self_goals": "Goal A"}',
        'import sys\nsys.stdout.write(\'{"self_goals": "Goal A"}\')\n',
    ))
    cases.append(self_goals_case(
        "self-goals-non-object",
        '_self_goals("p") with session-scope.py printing ["Goal A"]',
        'import sys\nsys.stdout.write(\'["Goal A"]\')\n',
    ))
    cases.append(self_goals_case(
        "self-goals-whitespace-kept",
        '_self_goals("p") with session-scope.py printing {"self_goals": ["  ", "Goal A"]}',
        'import sys\nsys.stdout.write(\'{"self_goals": ["  ", "Goal A"]}\')\n',
    ))

    module = load_from(SCRIPTS)
    cases.append({
        "name": "producer-kind-declared-worker",
        "call": 'producer_kind_for("p", "worker")',
        "value": module.producer_kind_for("p", "worker"),
    })
    cases.append({
        "name": "producer-kind-declared-goal",
        "call": 'producer_kind_for("p", "goal")',
        "value": module.producer_kind_for("p", "goal"),
    })
    cases.append({
        "name": "producer-kind-empty-session",
        "call": 'producer_kind_for("", "session")',
        "value": module.producer_kind_for("", "session"),
    })
    cases.append({
        "name": "session-role-loaded",
        "call": 'session_role() is not None and hasattr(session_role(), "resolve_producer_kind")',
        "value": (module.session_role() is not None
                  and hasattr(module.session_role(), "resolve_producer_kind")),
    })
    cases.append({
        "name": "session-role-memoized",
        "call": "session_role() is session_role()",
        "value": module.session_role() is module.session_role(),
    })

    rendered = json.dumps(cases, indent=2, sort_keys=True)
    if OUT:
        with open(OUT, "w", encoding="utf-8") as handle:
            handle.write(rendered + "\n")
    else:
        print(rendered)
    return 0


if __name__ == "__main__":
    sys.exit(main())
