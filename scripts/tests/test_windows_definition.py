#!/usr/bin/env python3
"""The plugin's hook windows must equal attention-controller's one definition.

Rule R17: a channel's waiting window must outlast the card's route to its last
answerer. The definition is `pkg/windows/windows.json` in
`bborbe/attention-controller`; this plugin's `hooks/hooks.json` and
`scripts/worker-question-router.py` carry copies of those numbers because a hook
manifest is static JSON and cannot import Go.

⚠️ A copy that nothing checks is the defect, not the fix: the numbers can drift
below the route again and every test still passes. This module is the check — it
reads the canonical definition at the pinned release and fails when the plugin's
copies disagree with it, so changing the definition upstream without updating the
plugin here is a red test rather than a silent regression.

A skip is NOT a pass. `make check-windows` runs this with the network available;
an offline run reports the skip explicitly so it cannot be mistaken for coverage.
"""

import importlib.util
import json
import re
import types
import os
import unittest
import urllib.request

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ROUTER_GO = os.path.join(HERE, "..", "pkg", "workerquestion", "router.go")
HOOKS = os.path.join(os.path.dirname(HERE), "hooks", "hooks.json")

#: The release the plugin's copies were taken from. Bump it together with the
#: numbers, never on its own — the version is what makes the comparison pinned
#: rather than a race against whatever master happens to hold.
SOURCE_VERSION = "v0.122.0"
CANONICAL_URL = (
    "https://raw.githubusercontent.com/bborbe/attention-controller/"
    + SOURCE_VERSION
    + "/pkg/windows/windows.json"
)

#: The hooks' own startup/teardown allowances, per hook — they are not the same
#: hook and do not carry the same overhead. The router's is its own
#: `OVERHEAD_S` (80 s: the ledger read, the card post and the loop's last
#: subprocess call, rounded up); the permission hook's is its two 10 s graces
#: plus process startup, rounded to 60 s. The manifest `timeout` is the kill
#: deadline, so it must exceed the window by at least its own allowance or the
#: hook is cancelled before it can return a verdict.
ROUTER_OVERHEAD_S = 80
PERMISSION_OVERHEAD_S = 60

#: Set to `1` to allow an offline run to pass. Unset (the default, and what CI
#: and `make check-windows` use) makes an unreadable definition a FAILURE — a
#: skip that exits 0 is indistinguishable from a pass, which is the defect this
#: whole module exists to remove.
OFFLINE_ENV = "WINDOWS_CHECK_OFFLINE"

ROUTE_S = 120 + 300 + 600


def load_router():
    """Read the poll budget from the Go port, which is where it lives now.

    The Python carried its own copies of these numbers; the Go constants are the single source
    after the port, so this parses them rather than importing a module that no longer exists.
    """
    source = open(ROUTER_GO, encoding="utf-8").read()

    def seconds(name):
        match = re.search(rf"{name}\s*=\s*(\d+)\s*\*\s*time\.Second", source)
        if match is None:
            raise AssertionError(f"router.go carries no {name}")
        return int(match.group(1))

    manifest = seconds("ManifestTimeout")
    overhead = seconds("OverheadBudget")
    return types.SimpleNamespace(
        MANIFEST_TIMEOUT_S=float(manifest),
        OVERHEAD_S=float(overhead),
        MAX_BUDGET_S=float(manifest - overhead),
        DEFAULT_TIMEOUT_S=float(seconds("DefaultTimeout")),
    )


def fetch_definition():
    with urllib.request.urlopen(CANONICAL_URL, timeout=20) as response:
        return json.loads(response.read().decode("utf-8"))


class WindowsDefinitionTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        try:
            cls.definition = fetch_definition()
        except Exception as err:  # noqa: BLE001 — any failure is "cannot read"
            if os.environ.get(OFFLINE_ENV) == "1":
                raise unittest.SkipTest(
                    "offline run ("
                    + OFFLINE_ENV
                    + "=1) — the definition at "
                    + CANONICAL_URL
                    + " was not read ("
                    + str(err)
                    + "). This pass says NOTHING about whether the copies agree."
                )
            raise AssertionError(
                "could not read the canonical definition at "
                + CANONICAL_URL
                + " ("
                + str(err)
                + "). A skip that exits 0 is not a pass; set "
                + OFFLINE_ENV
                + "=1 only when you knowingly want an unverified run."
            )
        cls.router = load_router()
        with open(HOOKS, encoding="utf-8") as handle:
            cls.hooks = json.load(handle)

    def permission_hook_timeout(self):
        hook = self.hooks["hooks"]["PermissionRequest"][0]["hooks"][0]
        return hook["timeout"]

    def worker_question_timeout(self):
        # The hook is the Go subcommand now, not the script: match the command and its verb,
        # because `worker-question-router.py` no longer appears in any hook's args.
        for group in self.hooks["hooks"]["PreToolUse"]:
            for hook in group["hooks"]:
                if hook.get("command") == "claude-wrapper" and hook.get("args") == [
                    "worker-question"
                ]:
                    return hook["timeout"]
        self.fail("hooks.json declares no `claude-wrapper worker-question` hook")

    def test_the_definition_itself_satisfies_r17(self):
        self.assertGreaterEqual(
            self.definition["tab_hook_seconds"],
            ROUTE_S,
            "the tab hook's own window is below the escalation route",
        )
        self.assertGreaterEqual(
            self.definition["headless_park_seconds"],
            ROUTE_S,
            "the headless park's own window is below the escalation route",
        )

    def test_the_router_budget_equals_the_definition(self):
        self.assertEqual(
            self.router.MAX_BUDGET_S,
            self.definition["worker_question_seconds"],
            "the router's poll budget has drifted from the shared definition",
        )
        self.assertEqual(
            self.router.DEFAULT_TIMEOUT_S,
            self.definition["worker_question_seconds"],
            "the router's default budget has drifted from the shared definition",
        )

    def test_the_permission_hook_manifest_outlasts_the_definition(self):
        self.assertGreaterEqual(
            self.permission_hook_timeout(),
            self.definition["tab_hook_seconds"] + PERMISSION_OVERHEAD_S,
            "the permission hook's manifest timeout would kill it before its window closes",
        )

    def test_the_question_hook_manifest_outlasts_the_router_budget(self):
        self.assertGreaterEqual(
            self.worker_question_timeout(),
            self.router.MAX_BUDGET_S + ROUTER_OVERHEAD_S,
            "the question hook's manifest timeout would kill it before its budget closes",
        )


if __name__ == "__main__":
    unittest.main()
