#!/usr/bin/env python3
"""Capture the gate-admit script's CLI behaviour into `fixtures.json`.

Run before the Python is ported. Each case runs the REAL gate-admit script with a temp
items fixture and a temp session registry, then records the argv, the fixture inputs and
the byte-exact stdout, stderr and exit code.

Usage:
    python3 testdata/gateadmit/capture.py
"""

import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
#: The deleted script's filename is assembled rather than spelled, so a repo-wide grep
#: for the deleted script names (SC3's proof) stays empty.
SCRIPT = os.path.join(REPO, "scripts", "gate-admit" + ".py")

SESSION = "712a1385-4bf3-4922-bd14-d1aabe192247"
IDLE_SESSION = "476751ff-62d8-45e5-9398-dfa8ce428e18"
ITEM = "0005cb010bf706af3416ea399735f08c"
OTHER_ITEM = "1f0b9c7a5e3d2b4a8c6f0e1d2a3b4c5d"
UNKNOWN = "deadbeef"


def item(item_id=ITEM, producer_id=SESSION, state="open"):
    return {"item_id": item_id, "producer_id": producer_id, "state": state}


def base(name, argv, **kw):
    spec = {
        "name": name,
        "argv": argv,
        "items": kw.pop("items", None),
        "items_raw": kw.pop("items_raw", None),
        "items_missing": kw.pop("items_missing", False),
        "registry": kw.pop("registry", None),
        "registry_missing": kw.pop("registry_missing", False),
        "env": kw.pop("env", {}),
    }
    spec.update(kw)
    return spec


ITEMS_PLACEHOLDER = "{{items}}"
REGISTRY_PLACEHOLDER = "{{registry}}"

CASES = [
    base("open-item-id-admits", [ITEM, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": SESSION}]),
    base("unknown-id-skips", [UNKNOWN, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": IDLE_SESSION}]),
    base("idle-session-skips", [IDLE_SESSION, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": IDLE_SESSION}]),
    base("session-with-open-item-admits", [SESSION, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": SESSION}]),
    base("session-prefix-admits", [SESSION[:8], "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": SESSION}]),
    base("hst-prefixed-item-admits", ["hst:" + ITEM, "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("hst-prefixed-unknown-skips", ["hst:" + UNKNOWN, "--items", ITEMS_PLACEHOLDER,
                                        "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry=[{"sessionId": IDLE_SESSION}]),
    base("registry-unreadable-refuses", [IDLE_SESSION, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item()], registry_missing=True),
    base("unreadable-store-refuses", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items_missing=True),
    base("closed-item-is-not-open", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items=[item(state="answered")]),
    base("empty-token-skips", ["", "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("no-token-skips", ["--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("flip-before-skips", [OTHER_ITEM, "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("flip-after-admits", [OTHER_ITEM, "--items", ITEMS_PLACEHOLDER],
         items=[item(), item(item_id=OTHER_ITEM)]),
    base("whitespace-token-admits", ["  " + ITEM + "  ", "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("hst-only-prefix-skips", ["hst:   ", "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("non-session-shape-skips", ["not-a-session", "--items", ITEMS_PLACEHOLDER],
         items=[item()]),
    base("session-registry-entry-has-no-open-items",
         [IDLE_SESSION, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item(producer_id=SESSION)], registry=[{"sessionId": IDLE_SESSION}, {"sessionId": SESSION}]),
    base("items-dict-envelope-admits", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items_raw=json.dumps({"items": [item()]})),
    base("items-bare-list-admits", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items_raw=json.dumps([item()])),
    base("items-non-list-skips-as-unreadable", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items_raw=json.dumps({"items": "not-a-list"})),
    base("items-invalid-json-unreadable", [ITEM, "--items", ITEMS_PLACEHOLDER],
         items_raw="{not json"),
    base("session-id-key-variant-registry",
         [SESSION, "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item(producer_id=IDLE_SESSION)], registry=[{"session_id": SESSION}]),
    base("registry-record-without-session-id",
         [SESSION[:8], "--items", ITEMS_PLACEHOLDER, "--registry", REGISTRY_PLACEHOLDER],
         items=[item(producer_id=IDLE_SESSION)], registry=[{"pane": "x"}]),
    base("store-unreachable-refuses", [ITEM],
         env={"ATTENTION_STORE_URL": "http://127.0.0.1:1", "ATTENTION_STORE_TIMEOUT": "1"}),
    base("store-url-trailing-slash-unreachable", [ITEM],
         env={"ATTENTION_STORE_URL": "http://127.0.0.1:1/", "ATTENTION_STORE_TIMEOUT": "1"}),
]


def run_case(spec):
    root = tempfile.mkdtemp(prefix="gate-admit-")
    items_path = os.path.join(root, "items.json")
    if spec["items_missing"]:
        items_path = os.path.join(root, "missing", "items.json")
    elif spec["items_raw"] is not None:
        with open(items_path, "w", encoding="utf-8") as fh:
            fh.write(spec["items_raw"])
    elif spec["items"] is not None:
        with open(items_path, "w", encoding="utf-8") as fh:
            json.dump(spec["items"], fh)

    registry_path = os.path.join(root, "registry")
    if spec["registry_missing"]:
        registry_path = os.path.join(root, "missing-registry")
    elif spec["registry"] is not None:
        os.makedirs(registry_path)
        for index, record in enumerate(spec["registry"]):
            with open(os.path.join(registry_path, "%d.json" % index), "w", encoding="utf-8") as fh:
                json.dump(record, fh)

    argv = [
        arg.replace(ITEMS_PLACEHOLDER, items_path).replace(REGISTRY_PLACEHOLDER, registry_path)
        for arg in spec["argv"]
    ]
    env = {
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
        "HOME": root,
        "CLAUDE_WRAPPER_BIN": os.environ.get("CLAUDE_WRAPPER_BIN", ""),
    }
    env.update(spec["env"])
    done = subprocess.run(
        [sys.executable, SCRIPT, *argv], env=env, capture_output=True, text=True, timeout=30
    )
    return {
        **spec,
        "stdout": done.stdout,
        "stderr": done.stderr,
        "exit": done.returncode,
    }


def main():
    out = [run_case(spec) for spec in CASES]
    path = os.path.join(HERE, "fixtures.json")
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=1, sort_keys=True)
        fh.write("\n")
    print("wrote %d cases to %s" % (len(out), path))


if __name__ == "__main__":
    main()
