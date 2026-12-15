#!/usr/bin/env python3
"""Tests for scripts/task-standdown.py.

The script's two write paths both shell out to `vault-cli`, so the writer is injected:
a test that ran the real CLI would mutate a real vault page, and a test that asserted
against a fake CLI's argv would assert the shape of the call rather than the verdict.

Each case guards one claim the task file makes:

  * **the stamp writes the stop keys** — `stopped`, `running: false` and `stop_date`.
    `running` is the preferred stand-down the readers now honour and `stopped` is the
    legacy key they fall back to; writing only the legacy pair would leave the preferred
    signal dead on write.
  * **a handed-off session refuses** — the id appears only in `metrics_sessions`, so the
    task belongs to a successor. ⚠️ This is the case a `find_task`-is-not-None check would
    get wrong, and it would stop a task another session now owns.
  * **an unreadable vault list is `cannot-tell`, never `no-task`** — the third state.
  * **`--clear` removes both keys**, and a clear that cannot run is reported, not swallowed.
"""

import importlib.util
import io
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "task-standdown.py")

_spec = importlib.util.spec_from_file_location("task_standdown", _SCRIPT)
ts = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ts)


class TaskStanddownTest(unittest.TestCase):
    def setUp(self):
        self.writes = []
        self.removals = []
        self.marker_clears = []
        self._orig = (
            ts.set_field,
            ts.remove_field,
            ts.vaults,
            ts.anchored_task,
            ts._load,
            ts.clear_state_marker,
        )
        # ⚠️ A realpath root, because `vault_name_for()` compares realpaths: on macOS
        # `/tmp` is a symlink to `/private/tmp`, so a literal root would never match and
        # the vault would resolve to None.
        ts.vaults = lambda: [("v", os.path.realpath("/tmp/v"))]
        ts.set_field = lambda task, key, value, vault: (
            self.writes.append((task, key, value, vault)) or None
        )
        ts.remove_field = lambda task, key, vault: (
            self.removals.append((task, key, vault)) or None
        )
        # The sweep-gate marker clear shells out to a sibling script; stub the seam.
        ts.clear_state_marker = lambda task: (
            self.marker_clears.append(task) or None
        )

    def tearDown(self):
        (
            ts.set_field,
            ts.remove_field,
            ts.vaults,
            ts.anchored_task,
            ts._load,
            ts.clear_state_marker,
        ) = self._orig

    def stub_resolve(self, path, ambiguous=(), degraded=""):
        """Replace the `resolve-task-file.py` seam.

        ⚠️ **Patched on `_load`, not on a loaded module.** `clear()` calls `_load()` on
        every invocation, so it gets a freshly executed module object each time — a patch
        applied to a previously loaded instance is silently discarded and the real
        resolver runs against this machine's vaults.
        """
        class Resolver:
            @staticmethod
            def vault_dirs():
                return ([], degraded)

            @staticmethod
            def resolve(name, payload):
                return path, list(ambiguous)

        original = ts._load
        ts._load = lambda name, filename: (
            Resolver() if filename == "resolve-task-file.py" else original(name, filename)
        )

    def run_main(self, argv):
        out = io.StringIO()
        with redirect_stdout(out):
            code = ts.main(argv)
        return code, out.getvalue().splitlines()

    # -- stamp ------------------------------------------------------------

    def test_the_stamp_writes_the_stop_keys_and_running_false(self):
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\t/tmp/v/25 Tasks/A Task.md", out[0])
        # `running: false` is written BESIDE `stopped`: it is the preferred stand-down
        # the readers now honour, and a stop that left it alone would be visible only to
        # the legacy marker readers.
        # `running: false` is written FIRST: it is the key every current reader prefers,
        # so a `stopped: true` written before a FAILED `running` write would sit beside a
        # stale `running: true` that wins and the stop would read as running.
        self.assertEqual([w[1] for w in self.writes], [ts.RUNNING, ts.STOPPED, ts.STOP_DATE])
        self.assertEqual(self.writes[0][2], "false")
        self.assertEqual(self.writes[1][2], "true")
        self.assertEqual(self.writes[0][3], "v", "the vault must be resolved from the path")
        # ⚠️ The writer takes the task's NAME, never its path. `vault-cli task set` joins
        # its argument under `<vault>/<tasks_dir>`, so a path resolves to
        # `<tasks_dir>/<absolute path>` and fails — measured 2026-11-10, and the failure is
        # silent from this script's side because it only sees a non-zero exit.
        self.assertEqual(self.writes[0][0], "A Task")

    def test_an_unattributable_path_is_refused_not_written_to_a_default_vault(self):
        """⚠️ The wrong-target write.

        `vault_name_for()` answers None for a page under no configured root, and a bare
        stem handed to `vault-cli task set` resolves against its **configured default**
        vault — so the stop would land on a same-titled task in a different vault. The
        stem-plus-`--vault` rule exists to prevent exactly that; an unattributable path
        must refuse.
        """
        ts.anchored_task = lambda sid, cwd, root: ("/elsewhere/25 Tasks/A Task.md", False, "")
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t/elsewhere/25 Tasks/A Task.md", out[0])
        self.assertEqual([], self.writes, "a bare stem must never reach vault-cli")

    def test_an_explicit_vault_overrides_the_path_detection(self):
        """`--vault` is the escape hatch the refusal above names."""
        ts.anchored_task = lambda sid, cwd, root: ("/elsewhere/25 Tasks/A Task.md", False, "")
        code, out = self.run_main(["--session", "sid-1", "--vault", "explicit"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\t/elsewhere/25 Tasks/A Task.md", out[0])
        self.assertEqual(self.writes[0][3], "explicit")

    def test_a_vault_that_disagrees_with_the_page_is_refused(self):
        """⚠️ The wrong-target write `--vault` could cause.

        The stem is written through `vault-cli task set`, which resolves it against the
        vault it is *given* — so a page resolved in vault `v` plus `--vault other` would
        write `other`'s same-titled task. The flag exists to disambiguate, never to
        redirect, so a disagreement refuses.
        """
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")
        code, out = self.run_main(["--session", "sid-1", "--vault", "other"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t/tmp/v/25 Tasks/A Task.md", out[0])
        self.assertEqual([], self.writes)

    def test_the_writer_gets_the_stem_not_the_path(self):
        self.assertEqual(ts.task_name("/v/25 Tasks/Some Long Title.md"), "Some Long Title")
        self.assertEqual(ts.task_name("Bare Name"), "Bare Name")

    def test_a_by_name_stamp_writes_the_same_keys(self):
        """The by-name form must reach the same page field.

        ⚠️ Without this path a task stopped by name writes only the
        `task--<base>.stopped` state file, which **no reader consumes** — so the row was
        still reopened by the flagged tick and resumed by the keepalive. That was the
        half-merge the by-name PR's own SC3 deferred to this change, and the local review
        caught it.
        """
        self.stub_resolve("/tmp/v/25 Tasks/A Task.md")
        code, out = self.run_main(["--subject", "A Task"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\t/tmp/v/25 Tasks/A Task.md", out[0])
        self.assertEqual([w[1] for w in self.writes], [ts.RUNNING, ts.STOPPED, ts.STOP_DATE])
        self.assertEqual(self.writes[0][0], "A Task")

    def test_a_by_name_stamp_of_an_unknown_name_writes_nothing(self):
        self.stub_resolve("")
        code, out = self.run_main(["--subject", "Nope"])

        self.assertEqual(1, code)
        self.assertEqual("no-task\t", out[0])
        self.assertEqual([], self.writes)

    def test_a_handed_off_task_refuses(self):
        """The id is only in `metrics_sessions` — the task belongs to a successor."""
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", True, "")
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("handed-off\t/tmp/v/25 Tasks/A Task.md", out[0])
        self.assertEqual([], self.writes, "a handed-off task must not be stamped")

    def test_no_anchored_task_is_a_refusal(self):
        ts.anchored_task = lambda sid, cwd, root: ("", False, "no task claims this session")
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("no-task\t", out[0])
        self.assertEqual([], self.writes)

    def test_an_unreadable_vault_list_is_cannot_tell(self):
        """The third state: 'I could not look' must never render as 'no task'.

        ⚠️ The vault read now happens **before** resolution, because
        `close-worker.find_task()` answers `None` for both "no task claims this session"
        and a failed read — so a resolution attempted on an unreadable config would have
        rendered `no-task`, the collapse this module forbids.
        """
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")
        ts.vaults = lambda: None
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t", out[0])
        self.assertEqual([], self.writes)

    def test_a_failed_stop_write_is_reported_not_swallowed(self):
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")
        ts.set_field = lambda task, key, value, vault: "boom"
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t/tmp/v/25 Tasks/A Task.md", out[0])

    def test_a_failed_running_write_is_cannot_tell(self):
        """`running: false` is operative, so a failed write refuses rather than half-stopping.

        The opposite of `stop_date`: leaving a page with `stopped: true` but no
        `running: false` would let the preferred signal — still reading `true` — outrank
        the very stop just written.
        """
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")

        def write(task, key, value, vault):
            self.writes.append((task, key, value, vault))
            return "boom" if key == ts.RUNNING else None

        ts.set_field = write
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t/tmp/v/25 Tasks/A Task.md", out[0])

    def test_a_failed_date_write_keeps_the_stop(self):
        """`stopped` is the operative key; a missing `stop_date` must not undo it."""
        ts.anchored_task = lambda sid, cwd, root: ("/tmp/v/25 Tasks/A Task.md", False, "")

        def write(task, key, value, vault):
            self.writes.append((task, key, value, vault))
            return "boom" if key == ts.STOP_DATE else None

        ts.set_field = write
        code, out = self.run_main(["--session", "sid-1"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\t/tmp/v/25 Tasks/A Task.md", out[0])

    # -- clear ------------------------------------------------------------

    def test_clear_removes_the_stop_keys_and_running(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "A Task.md")
            with open(path, "w", encoding="utf-8") as handle:
                handle.write("---\nstopped: true\nstop_date: 2026-11-10\nrunning: false\n---\n")
            self.stub_resolve(path)
            # `--vault` named explicitly: the fixture page lives in a temp dir that is not
            # under the stubbed vault root, and an unattributable path is now refused.
            code, out = self.run_main(["--clear", "--subject", "A Task", "--vault", "v"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\t%s" % path, out[0])
        # `running` is cleared too: leaving `running: false` behind would retire a
        # subject the operator just released.
        self.assertEqual([r[1] for r in self.removals], [ts.STOPPED, ts.STOP_DATE, ts.RUNNING])

    def test_an_ambiguous_name_writes_nothing(self):
        self.stub_resolve("", ambiguous=["/a.md", "/b.md"])
        code, out = self.run_main(["--clear", "--subject", "A Task"])

        self.assertEqual(1, code)
        self.assertEqual("ambiguous\t", out[0])
        self.assertEqual([], self.removals)

    def test_a_degraded_resolver_is_cannot_tell_not_no_task(self):
        """⚠️ The collapse the docstring forbids, pinned.

        `resolve-task-file.py`'s degraded reasons read *"vault-cli config list exited 2"*,
        *"timed out after 10s"*, *"not found on PATH"* — **none** contains "unreadable".
        An earlier version sniffed the reason text for that word and rendered `no-task` on
        a failed read, which licenses a caller to conclude the task does not exist. The
        flag is now typed, so the wording cannot reach the verdict.
        """
        for argv in (["--clear", "--subject", "A Task"], ["--subject", "A Task"]):
            with self.subTest(argv=argv):
                self.stub_resolve("", degraded="vault-cli config list exited 2")
                code, out = self.run_main(argv)
                self.assertEqual(1, code)
                self.assertEqual("cannot-tell\t", out[0])
                self.assertEqual([], self.writes)

    def test_clear_also_removes_the_state_marker(self):
        """The marker is a consumer now: a clear that leaves it holds the row."""
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "A Task.md")
            with open(path, "w", encoding="utf-8") as handle:
                handle.write("---\nstopped: true\nstop_date: 2026-11-10\n---\n")
            self.stub_resolve(path)
            code, out = self.run_main(["--clear", "--subject", "A Task", "--vault", "v"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\t%s" % path, out[0])
        self.assertEqual(self.marker_clears, ["A Task"])

    def test_a_clear_that_cannot_remove_the_marker_is_cannot_tell(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "A Task.md")
            with open(path, "w", encoding="utf-8") as handle:
                handle.write("---\nstopped: true\n---\n")
            self.stub_resolve(path)
            ts.clear_state_marker = lambda task: "manager-liveness.py timed out"
            code, out = self.run_main(["--clear", "--subject", "A Task", "--vault", "v"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t%s" % path, out[0])

    def test_clear_state_marker_removes_the_file_through_manager_liveness(self):
        """The argv is load-bearing: the stubs above would pass on a wrong flag or branch."""
        real = self._orig[5]
        with tempfile.TemporaryDirectory() as tmp:
            marker = os.path.join(tmp, "task--a-task.stopped")
            with open(marker, "w", encoding="utf-8") as handle:
                handle.write("2026-11-30T12:08:21+0100")
            # The Go clear shells `vault-cli <kind> clear`; CI has no vault-cli on
            # PATH, and a missing binary is a reported failure by design — so stand a
            # no-op stub in for it.
            stub = os.path.join(tmp, "vault-cli")
            with open(stub, "w", encoding="utf-8") as handle:
                handle.write("#!/bin/sh\nexit 0\n")
            os.chmod(stub, 0o755)
            env = {
                "MANAGER_LIVENESS_STATE_DIR": tmp,
                "PATH": tmp + os.pathsep + os.environ.get("PATH", ""),
            }
            with mock.patch.dict(os.environ, env):
                reason = real("A Task")
            self.assertIsNone(reason)
            self.assertFalse(os.path.exists(marker))

    def test_clear_needs_a_subject(self):
        with self.assertRaises(SystemExit):
            ts.main(["--clear"])


if __name__ == "__main__":
    unittest.main()
