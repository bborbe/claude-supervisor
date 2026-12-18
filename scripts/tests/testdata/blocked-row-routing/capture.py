#!/usr/bin/env python3
"""Capture the `blocked-row-routing` parity golden from `scripts/blocked-row-routing.py`.

The cases mirror `scripts/tests/test_blocked_row_routing.py`: the positive route, the
three owner-named negatives, `waiting on someone`, the known hex false negatives, the
`⏰ Ends:` row haystack, and an unresolvable manager.

Run from the repo root:

    python3 scripts/tests/testdata/blocked-row-routing/capture.py

It rewrites `golden.json` next to this script from the live Python implementation.
The Go port `pkg/blockedrowrouting.Routing` must agree with every case.
"""
import importlib.util
import json
import os

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.abspath(os.path.join(_HERE, "..", "..", "..", "blocked-row-routing.py"))

_spec = importlib.util.spec_from_file_location("blocked_row_routing", _SCRIPT)
brr = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(brr)

TASK = "Some Blocked Subject"


def _resolver(manager="Topic Manager", source="chain"):
    def resolve(_title):
        return manager, source

    return resolve


def _boom(_title):
    raise RuntimeError("the registry could not be read")


def _case(name, closer, row, resolver, resolver_record):
    try:
        record = brr.routing(closer, row, TASK, resolver=resolver)
    except Exception as exc:  # noqa: BLE001 — the error branch is the recorded outcome
        return {
            "name": name,
            "closer_body": closer,
            "row_text": row,
            "task_title": TASK,
            "resolver": resolver_record,
            "route": None,
            "error": str(exc),
        }
    return {
        "name": name,
        "closer_body": closer,
        "row_text": row,
        "task_title": TASK,
        "resolver": resolver_record,
        "route": record,
        "error": None,
    }


def main():
    cases = [
        _case(
            "closer-naming-no-owner-is-routed",
            "waiting on the build",
            "",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "closer-naming-a-card-id-is-not-routed",
            "approve: reply `go` — card " + "7e55adaf" * 4,
            "approve: reply `go` — card " + "7e55adaf" * 4,
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "closer-naming-a-manager-is-not-routed",
            "escalate to the manager",
            "escalate to the manager",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "closer-naming-a-supervisor-is-not-routed",
            "the supervisor is handling it",
            "the supervisor is handling it",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "closer-declaring-an-ends-observable-is-not-routed",
            "blocked on the release",
            "blocked on the release\n⏰ Ends: v0.295.0 tagged",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "waiting-on-someone-is-treated-as-no-owner",
            "waiting on someone",
            "waiting on someone",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "hex-wait-commit-sha-is-a-known-false-no-route",
            "waiting on commit 64b708ab",
            "waiting on commit 64b708ab",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "hex-wait-date-is-a-known-false-no-route",
            "waiting on 20261112 nightly",
            "waiting on 20261112 nightly",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "hex-wait-short-hex-is-a-known-false-no-route",
            "waiting on abc12345",
            "waiting on abc12345",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "ends-marker-without-observable-routes",
            "waiting on the build",
            "waiting on the build\n⏰ Ends:",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "empty-closer-routes",
            "",
            "",
            _resolver(),
            {"manager": "Topic Manager", "source": "chain"},
        ),
        _case(
            "unresolvable-manager-propagates",
            "waiting on the build",
            "",
            _boom,
            None,
        ),
    ]
    out = os.path.join(_HERE, "golden.json")
    with open(out, "w", encoding="utf-8") as handle:
        json.dump({"cases": cases}, handle, ensure_ascii=False, indent=2)
        handle.write("\n")
    print(f"wrote {len(cases)} cases to {out}")


if __name__ == "__main__":
    main()
