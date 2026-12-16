#!/usr/bin/env python3
"""Capture the `owner_named` parity golden from `scripts/closer-gate-lint.py`.

`owner_named(body, text="")` decides whether a 🔴 BLOCKED closer names an owner the
fleet can route to. It reads two haystacks on purpose: the `👤 You:` body and the
whole row text (the `⏰ Ends:` line sits on its own line below the body).

Run from the repo root:

    python3 scripts/tests/testdata/closer-gate-lint-owner-named/capture.py

It rewrites `golden.jsonl` next to this script from the live Python implementation.
The Go port `pkg/closergatelint.OwnerNamed` must agree with every row.
"""
import importlib.util
import json
import os

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.abspath(os.path.join(_HERE, "..", "..", "..", "closer-gate-lint.py"))

_spec = importlib.util.spec_from_file_location("closer_gate_lint", _SCRIPT)
lint = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(lint)

# Six required row classes plus edge rows:
#   * owner-named body match  — a card id / role / verb in the `👤 You:` body
#   * body-only owner row     — owner named in the body only, empty row text
#   * `⏰ Ends:` text match    — ownerless body, `⏰ Ends:` observable on the row
#   * `⏰ Ends:`-only owner    — empty body, owner only on the `⏰ Ends:` line
#   * not-named row           — a wait naming no recipient
#   * empty-body row          — nothing to read at all
ROWS = [
    {
        "fixture": "body-card-id",
        "body": "waiting on card 3f2a9c1e4b5d6f7a8b9c0d1e2f3a4b5c",
        "text": "",
    },
    {
        "fixture": "body-manager-role",
        "body": "waiting on the manager to unblock",
        "text": "",
    },
    {
        "fixture": "body-operator-verb",
        "body": "pick — 1. Restart (recommended) · 2. Wait",
        "text": "",
    },
    {
        "fixture": "body-later-on-trigger",
        "body": "later (on the PR merge): re-run the check",
        "text": "",
    },
    {
        "fixture": "body-ends-inline",
        "body": "waiting on build; ⏰ Ends: tag v1.2.3",
        "text": "",
    },
    {
        "fixture": "body-session-id-prefix",
        "body": "waiting on 42293578 to finish",
        "text": "",
    },
    {
        "fixture": "ends-text-match",
        "body": "waiting on the build",
        "text": "waiting on the build\n⏰ Ends: tag v1.2.3 exists on origin",
    },
    {
        "fixture": "ends-only-owner",
        "body": "",
        "text": "⏰ Ends: PR owner/repo#123 merged",
    },
    {
        "fixture": "not-named",
        "body": "waiting on someone",
        "text": "",
    },
    {
        "fixture": "not-named-with-unrelated-text",
        "body": "waiting on the build",
        "text": "waiting on the build",
    },
    {
        "fixture": "ends-marker-without-observable",
        "body": "waiting on the build",
        "text": "waiting on the build\n⏰ Ends:",
    },
    {
        "fixture": "empty-body",
        "body": "",
        "text": "",
    },
]


def main():
    out = os.path.join(_HERE, "golden.jsonl")
    with open(out, "w", encoding="utf-8") as handle:
        for row in ROWS:
            record = dict(row)
            record["owner_named"] = bool(lint.owner_named(row["body"], row["text"]))
            handle.write(json.dumps(record, ensure_ascii=False) + "\n")
    print(f"wrote {len(ROWS)} rows to {out}")


if __name__ == "__main__":
    main()
