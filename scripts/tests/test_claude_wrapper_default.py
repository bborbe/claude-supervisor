"""Every script that resolves the claude-wrapper binary must resolve the installed one.

The stale dev build at `~/.local/bin/claude-wrapper` registered no
`manager-liveness` subcommand, so `claude-wrapper manager-liveness …` fell through
to daemon mode: the daemon booted, its liveness tick spawned a child, and the
caller's `subprocess.run(timeout=…)` killed the daemon and orphaned the child to
ppid 1 (2026-12-10).

A caller that defaults back to a dev path reintroduces that, so the default is
asserted here rather than only grepped: a rename to a dummy path passes a grep and
fails this test.
"""

import importlib.util
import os
import pathlib
import unittest

SCRIPTS = pathlib.Path(__file__).resolve().parent.parent
INSTALLED = "/opt/homebrew/bin/claude-wrapper"


def load(path):
    spec = importlib.util.spec_from_file_location(
        "caller_" + path.stem.replace("-", "_"), path
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def callers():
    """Every script that assigns CLAUDE_WRAPPER, keyed by filename.

    Selected by source text first so this never imports the ~100 scripts that do
    not resolve the binary.
    """
    found = {}
    for path in sorted(SCRIPTS.glob("*.py")):
        if "CLAUDE_WRAPPER =" not in path.read_text(encoding="utf-8"):
            continue
        module = load(path)
        found[path.name] = getattr(module, "CLAUDE_WRAPPER", None)
    return found


class TestClaudeWrapperDefault(unittest.TestCase):
    def test_every_caller_defaults_to_the_installed_binary(self):
        # The suite runs with CLAUDE_WRAPPER_BIN pointing at the test build; the
        # default is what is under test, so it is cleared for the load and restored
        # afterwards — other tests in this process still need the override.
        saved = os.environ.pop("CLAUDE_WRAPPER_BIN", None)
        try:
            resolved = callers()
        finally:
            if saved is not None:
                os.environ["CLAUDE_WRAPPER_BIN"] = saved

        self.assertTrue(resolved, "no caller assigns CLAUDE_WRAPPER — the probe is blind")
        for name, value in resolved.items():
            self.assertEqual(value, INSTALLED, f"{name} defaults to {value!r}")

    def test_the_installed_binary_is_executable(self):
        # Skipped where the cask is absent (CI runs ubuntu-latest, which has no
        # Homebrew): executability is the operator-machine half of the criterion.
        if not os.path.exists(INSTALLED):
            self.skipTest(f"{INSTALLED} is not installed on this host")
        self.assertTrue(os.access(INSTALLED, os.X_OK))


if __name__ == "__main__":
    unittest.main()
