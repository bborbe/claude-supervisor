#!/usr/bin/env python3
"""Tests for the deliberate-end stop `/supervisor:close` records.

A closed manager and a crashed one both end as an `ABSENT` session, so without a stop record
every keeper and crash detector reads them the same — the fleet can reopen what the operator
deliberately ended and burn a start slot against the cap. `close-worker.py` records the stop
(`manager-liveness --stop` for the `.reset` epoch, then clears the subject page's `running`
field — no `.stopped` marker) and `owner.py` reads the page. These tests pin the four
properties the fix must hold:

  * SC2 — the resolver reads what the writer wrote: a manager closed through the close path
    resolves `not-owner / loop-stopped`, not `session-absent`.
  * SC3 — the crash still reads as a crash: the same fixture with NO stop record resolves
    `session-absent`, so the stop does not swallow legitimate recovery.
  * SC4 — a missing stop record fails open (no deliberate end recorded, still recoverable), and
    an unreadable legacy marker keeps the module's documented fail-closed policy (treated as a
    stand-down).

SC1 (close records the stop) is asserted through the whole CLI in `test_close_worker.py`
(`test_a_manager_close_records_the_stop_reset_epoch`), where the close harness already
lives; this file exercises the writer→resolver seam at the module boundary.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import subprocess
import tempfile
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)

SID = "abababab-7777-4777-8777-777777777777"
SUBJECT = "Some Goal"


def _load(name):
    spec = importlib.util.spec_from_file_location(
        name.replace("-", "_"), os.path.join(_SCRIPTS, name)
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class DeliberateEndSeamTest(unittest.TestCase):
    """The writer (`close-worker.py`) and the resolver (`owner.py`) share one marker path."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="deliberate-end-")
        self.state = os.path.join(self.tmp, "sweep-gate")
        self.manager_dir = os.path.join(self.tmp, "worker-manager")
        self.vault = os.path.join(self.tmp, "vault")
        self.bindir = os.path.join(self.tmp, "bin")
        os.makedirs(self.state)
        os.makedirs(self.manager_dir)
        os.makedirs(os.path.join(self.vault, "24 Goals"))
        os.makedirs(self.bindir)
        with open(os.path.join(self.vault, "24 Goals", SUBJECT + ".md"), "w", encoding="utf-8") as fh:
            fh.write("---\nrunning: true\n---\n")
        # A fake `vault-cli` that applies the `running: false` write to the temp page — CI has
        # no vault-cli on PATH, and a missing binary is a reported failure by design.
        fake = os.path.join(self.bindir, "vault-cli")
        with open(fake, "w", encoding="utf-8") as fh:
            fh.write("""#!/usr/bin/env python3
import os, sys
argv = sys.argv[1:]
vault = ""
if "--vault" in argv:
    i = argv.index("--vault")
    vault = argv[i + 1]
    del argv[i:i + 2]
if len(argv) >= 5 and argv[0] == "goal" and argv[1] == "set":
    rest = argv[2:]
    if rest and rest[0] == "--":
        rest = rest[1:]
    name, key, value = rest[0], rest[1], rest[2]
    path = os.path.join(vault, "24 Goals", name + ".md")
    text = open(path, encoding="utf-8").read()
    lines = text.splitlines(True)
    if lines and lines[0].strip() == "---":
        body, seen, closed = [], False, False
        for ln in lines[1:]:
            if not closed and ln.strip() == "---":
                if not seen:
                    body.append(f"{key}: {value}\\n")
                body.append(ln)
                closed = True
            elif not closed and ln.startswith(key + ":"):
                body.append(f"{key}: {value}\\n")
                seen = True
            else:
                body.append(ln)
        text = lines[0] + "".join(body)
    else:
        text = f"---\\n{key}: {value}\\n---\\n" + text
    open(path, "w", encoding="utf-8").write(text)
    sys.exit(0)
sys.exit(0)
""")
        os.chmod(fake, 0o755)
        # Fresh modules per test so `STATE_DIR` / `MANAGER_DIR` are this test's, never the
        # operator's real state — a stray marker in the real liveness state dir would stand a
        # real subject down.
        self.own = _load("owner.py")
        self.own.MANAGER_DIR = self.manager_dir
        self.cw = _load("close-worker.py")
        self.cw._OWNER = self.own
        # `loop_state` spawns `claude-wrapper manager-liveness --state`; the child reads the
        # state dir from the environment, not from this process's module globals.
        patcher = mock.patch.dict(
            os.environ,
            {"MANAGER_LIVENESS_STATE_DIR": self.state,
             "PATH": self.bindir + os.pathsep + os.environ.get("PATH", "")},
            clear=False,
        )
        patcher.start()
        self.addCleanup(patcher.stop)

    def go_stopped(self, subject=SUBJECT, branch="goal"):
        """The Go `--json` `stopped` field is the predicate's only home now.

        The Python `is_subject_stopped` this file used to call was deleted with
        `scripts/manager-liveness.py`; asking the binary keeps the assertion on the
        implementation that actually runs.
        """
        done = subprocess.run(
            [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
             "manager-liveness", "--json", "--subject", subject, "--branch", branch],
            capture_output=True, text=True, check=False,
            env={**os.environ, "MANAGER_LIVENESS_STATE_DIR": self.state},
        )
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        return json.loads(done.stdout).get("stopped")

    def register(self, sid=SID, subject=SUBJECT, branch="goal"):
        with open(os.path.join(self.manager_dir, f"{sid}.json"), "w", encoding="utf-8") as fh:
            json.dump({"subject": subject, "branch": branch, "vault": self.vault}, fh)

    def page(self):
        return os.path.join(self.vault, "24 Goals", SUBJECT + ".md")

    def page_text(self):
        with open(self.page(), encoding="utf-8") as fh:
            return fh.read()

    # ---- SC2 — the resolver reads what the writer wrote --------------------------------

    def test_a_closed_manager_resolves_not_owner_loop_stopped(self):
        self.register()
        slug = self.cw.write_deliberate_end_marker(SID)
        self.assertEqual(slug, "goal--some-goal")
        # No `.stopped` marker is written — the page's `running: false` is the stop signal.
        self.assertFalse(os.path.exists(os.path.join(self.state, "goal--some-goal.stopped")))
        self.assertIn("running: false", self.page_text())
        # The session is gone: that is what a close leaves behind.
        self.own.session_verdict = lambda sid: "ABSENT"
        o = self.own.of_session(SID)
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("loop-stopped", o.reason)

    def test_a_failed_running_clear_is_reported_and_still_returns_the_slug(self):
        self.register()
        bad = os.path.join(self.tmp, "bad-bin")
        os.makedirs(bad)
        stub = os.path.join(bad, "vault-cli")
        with open(stub, "w", encoding="utf-8") as fh:
            fh.write("#!/bin/sh\necho 'vault not found' >&2\nexit 1\n")
        os.chmod(stub, 0o755)
        err = io.StringIO()
        with mock.patch.dict(os.environ, {"PATH": bad + os.pathsep + os.environ.get("PATH", "")}):
            with contextlib.redirect_stderr(err):
                slug = self.cw.write_deliberate_end_marker(SID)
        self.assertEqual("goal--some-goal", slug)
        self.assertIn("running not cleared", err.getvalue())
        self.assertIn("running: true", self.page_text())

    # ---- SC3 — the crash still reads as a crash ---------------------------------------

    def test_the_crash_still_resolves_as_session_absent(self):
        self.register()
        # No marker written: the same fixture, crashed instead of closed.
        self.own.session_verdict = lambda sid: "ABSENT"
        o = self.own.of_session(SID)
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("session-absent", o.reason)
        self.assertNotEqual("loop-stopped", o.reason)

    # ---- SC4 — missing marker fails open; unreadable marker fails closed ---------------

    def test_a_missing_marker_is_no_deliberate_end(self):
        # No registration -> the close writes nothing, and the resolver reads "no marker".
        self.assertIsNone(self.cw.write_deliberate_end_marker("no-such-session"))
        self.assertFalse(os.path.exists(os.path.join(self.state, "goal--some-goal.stopped")))
        self.assertFalse(self.go_stopped())

    def test_an_unreadable_marker_is_still_a_deliberate_end(self):
        # Existence, not readability, is the load-bearing fact: an unreadable marker keeps the
        # module's fail-closed policy and is never woken.
        path = os.path.join(self.state, "goal--some-goal.stopped")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("garbage")
        os.chmod(path, 0o000)
        self.addCleanup(os.chmod, path, 0o600)
        self.assertTrue(self.go_stopped())


if __name__ == "__main__":
    unittest.main()
