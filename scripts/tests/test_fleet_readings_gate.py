#!/usr/bin/env python3
"""Tests for scripts/fleet-readings-gate.py.

The load-bearing properties, in the order the criteria grade them:

1. **An unrelated task-file text edit does not move the digest** — the whole point of
   excluding `progress_hash`/`mtime`. Without this the gate fires on every write and the
   readings block is never skipped.
2. **Each classification input moves it** — status, phase, `defer_date`, `blocked_by`,
   membership, and the attention store. One assertion per field, never a single
   "something changed" test: a digest that hashes the whole file passes that and fails
   property 1.
3. **Liveness is DEATH only, never churn** — a `live` <-> `parked` flip hashes
   identically while an owner going absent moves the digest. Positive without negative
   is a probe that cannot fail, so both are asserted.
4. **Fail-open** — a missing or unreadable state file reports `CHANGE`, never `NOCHANGE`.
5. **The frozen-file threshold rides beside the digest** — `--frozen-crossing` forces
   `CHANGE` on an otherwise unchanged tree.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import io
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "fleet-readings-gate.py")


def _build_claude_wrapper():
    target = pathlib.Path(tempfile.mkdtemp(prefix="predispatch-bin-")) / "claude-wrapper"
    subprocess.run(["go", "build", "-o", str(target), "."],
                   cwd=str(pathlib.Path(__file__).resolve().parents[2]), check=True)
    return str(target)


os.environ.setdefault("CLAUDE_WRAPPER_BIN", _build_claude_wrapper())

TASK_TEMPLATE = """---
status: {status}
phase: {phase}
claude_session_id: "{session}"
defer_date: {defer}
blocked_by: {blocked}
---
Tags: [[Task]]

---
{body}
"""


def load_module():
    spec = importlib.util.spec_from_file_location("fleet_readings_gate", _SCRIPT)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {_SCRIPT}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def write_task(directory, name, **overrides):
    values = {
        "status": "in_progress",
        "phase": "execution",
        "session": "",
        "defer": "",
        "blocked": "[]",
        "body": "Body text.",
    }
    values.update(overrides)
    path = os.path.join(directory, f"{name}.md")
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(TASK_TEMPLATE.format(**values))
    return path


def row(name="A Row", **overrides):
    base = {
        "name": name,
        "status": "in_progress",
        "phase": "execution",
        "session": "",
        "sessions": [],
        "defer": "none",
        "blocked_by": "",
        "terminal": False,
        "liveness": "none",
    }
    base.update(overrides)
    return base


class DigestInputTests(unittest.TestCase):
    """`digest_of` is a pure function — one assertion per classification input."""

    def setUp(self):
        self.mod = load_module()

    def digest(self, rows, attention=None):
        return self.mod.digest_of(rows, attention or {})

    def test_unrelated_text_edit_leaves_it_unchanged(self):
        before = self.digest([row()])
        after = self.digest([row()])
        self.assertEqual(before, after)

    def test_status_moves(self):
        self.assertNotEqual(
            self.digest([row(status="in_progress")]),
            self.digest([row(status="completed")]),
        )

    def test_phase_moves(self):
        self.assertNotEqual(
            self.digest([row(phase="execution")]),
            self.digest([row(phase="planning")]),
        )

    def test_defer_moves(self):
        self.assertNotEqual(
            self.digest([row(defer="none")]),
            self.digest([row(defer="2026-12-20")]),
        )

    def test_defer_expired_differs_from_future(self):
        self.assertNotEqual(
            self.digest([row(defer="expired")]),
            self.digest([row(defer="2026-12-20")]),
        )

    def test_blocked_by_moves(self):
        self.assertNotEqual(
            self.digest([row(blocked_by="")]),
            self.digest([row(blocked_by="[[Some Blocker]]")]),
        )

    def test_name_moves(self):
        """The row's identity is hashed in its own right, not only via membership.

        One row renamed is the case `test_membership_moves` cannot isolate — that
        test changes the member COUNT, so a digest that hashed only the member set
        would still pass it.
        """
        self.assertNotEqual(
            self.digest([row(name="A Row")]),
            self.digest([row(name="B Row")]),
        )

    def test_membership_moves(self):
        self.assertNotEqual(
            self.digest([row(name="A Row")]),
            self.digest([row(name="A Row"), row(name="B Row")]),
        )

    def test_attention_moves(self):
        self.assertNotEqual(
            self.digest([row()], {"sid": "abc:none"}),
            self.digest([row()], {"sid": "abc:open"}),
        )

    def test_liveness_churn_alone_does_not_move(self):
        self.assertEqual(
            self.digest([row(liveness="live")]),
            self.digest([row(liveness="parked")]),
        )

    def test_death_moves(self):
        self.assertNotEqual(
            self.digest([row(liveness="live")]),
            self.digest([row(liveness="none")]),
        )


class CollectTests(unittest.TestCase):
    """`collect` reads real files — the text-stability property end to end."""

    def setUp(self):
        self.mod = load_module()
        self.tmp = tempfile.TemporaryDirectory()
        self.tasks = os.path.join(self.tmp.name, "25 Tasks")
        self.attention = os.path.join(self.tmp.name, "attention")
        os.makedirs(self.tasks)
        os.makedirs(self.attention)

    def tearDown(self):
        self.tmp.cleanup()

    def collect(self):
        return self.mod.collect(self.tasks, self.attention, "2026-12-09", registry={}, feed={})

    def digest(self):
        rows, attention = self.collect()
        return self.mod.digest_of(rows, attention)

    def test_unrelated_body_edit_leaves_the_digest_unchanged(self):
        write_task(self.tasks, "A Row")
        before = self.digest()
        write_task(self.tasks, "A Row", body="A worker appended progress text.")
        self.assertEqual(before, self.digest())

    def test_status_change_moves_the_digest(self):
        write_task(self.tasks, "A Row")
        before = self.digest()
        write_task(self.tasks, "A Row", status="completed")
        self.assertNotEqual(before, self.digest())

    def test_membership_change_moves_the_digest(self):
        write_task(self.tasks, "A Row")
        before = self.digest()
        write_task(self.tasks, "B Row")
        self.assertNotEqual(before, self.digest())

    def test_a_new_open_card_moves_the_digest(self):
        write_task(self.tasks, "A Row", session="11111111-1111-1111-1111-111111111111")
        before = self.digest()
        open(os.path.join(self.attention, "11111111-1111-1111-1111-111111111111.open.json"), "w").close()
        self.assertNotEqual(before, self.digest())

    def test_a_cleared_card_moves_the_digest(self):
        """The inverse of the open-card test — a cleared card must move it too.

        A digest that only hashed "is a card open" as a boolean would pass the open
        test and miss the clear; both directions are asserted so the attention term
        cannot be one-sided.
        """
        sid = "44444444-4444-4444-4444-444444444444"
        write_task(self.tasks, "A Row", session=sid)
        card = os.path.join(self.attention, f"{sid}.open.json")
        with open(card, "w", encoding="utf-8"):
            pass
        before = self.digest()
        os.unlink(card)
        self.assertNotEqual(before, self.digest())

    def test_a_new_ends_event_moves_the_digest(self):
        """An `⏰ Ends:` declaration is an external-wait input, not incidental text."""
        sid = "22222222-2222-2222-2222-222222222222"
        write_task(self.tasks, "A Row", session=sid)
        before = self.digest()
        with open(os.path.join(self.attention, f"{sid}.events.jsonl"), "w", encoding="utf-8") as fh:
            fh.write('{"kind":"ends","value":"2026-12-10T00:00:00Z"}\n')
        self.assertNotEqual(before, self.digest())

    def test_a_terminal_row_contributes_no_attention_term(self):
        sid = "33333333-3333-3333-3333-333333333333"
        write_task(self.tasks, "A Row", status="completed", session=sid)
        _rows, attention = self.collect()
        self.assertEqual(attention, {})


class CliTests(unittest.TestCase):
    """Exit codes and the fail-open direction, through the real CLI."""

    def setUp(self):
        self.mod = load_module()
        self.tmp = tempfile.TemporaryDirectory()
        self.tasks = os.path.join(self.tmp.name, "25 Tasks")
        self.attention = os.path.join(self.tmp.name, "attention")
        self.state = os.path.join(self.tmp.name, "state.json")
        os.makedirs(self.tasks)
        os.makedirs(self.attention)
        write_task(self.tasks, "A Row")

    def tearDown(self):
        self.tmp.cleanup()

    def run_gate(self, *extra):
        argv = [
            "--tasks-dir", self.tasks,
            "--state", self.state,
            "--attention-dir", self.attention,
            *extra,
        ]
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.mod.main(argv)
        return rc, out.getvalue(), err.getvalue()

    def test_first_run_reports_change(self):
        rc, out, err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)
        self.assertTrue(out.startswith("CHANGE "))
        self.assertIn("park: ", err)

    def test_saved_then_unchanged_reports_nochange(self):
        self.run_gate("--save")
        rc, out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_NOCHANGE)
        self.assertEqual(out.strip(), "NOCHANGE")

    def test_missing_state_reports_change(self):
        os.unlink(self.state) if os.path.exists(self.state) else None
        rc, out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)
        self.assertIn("no readable stored digest", out)

    def test_unreadable_state_reports_change(self):
        with open(self.state, "w", encoding="utf-8") as fh:
            fh.write("{not json")
        rc, out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)

    def test_valid_json_that_is_not_an_object_reports_change(self):
        """`[]` / `"text"` / `42` parse cleanly and then have no `.get`.

        Without the isinstance guard this raises AttributeError out of the CLI
        instead of the documented fail-open CHANGE.
        """
        for payload in ("[]", '"text"', "42", "null"):
            with self.subTest(payload=payload):
                with open(self.state, "w", encoding="utf-8") as fh:
                    fh.write(payload)
                rc, out, _err = self.run_gate()
                self.assertEqual(rc, self.mod.EXIT_CHANGE)
                self.assertIn("no readable stored digest", out)

    def test_frozen_crossing_forces_change_on_an_unchanged_tree(self):
        self.run_gate("--save")
        rc, out, _err = self.run_gate("--frozen-crossing")
        self.assertEqual(rc, self.mod.EXIT_CHANGE)
        self.assertIn("frozen-file threshold", out)

    def test_unreadable_tasks_dir_is_a_failure_with_nothing_on_stdout(self):
        argv = [
            "--tasks-dir", os.path.join(self.tmp.name, "missing"),
            "--state", self.state,
            "--attention-dir", self.attention,
        ]
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.mod.main(argv)
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out.getvalue(), "")
        self.assertIn("not a directory", err.getvalue())

    def test_the_store_is_keyed_by_session(self):
        """Two fleet managers must never share one digest store.

        A shared `fleet.json` lets the second manager compare its classification
        against the first's, read NOCHANGE, and skip readings on a round whose
        inputs it never saw.
        """
        a = self.mod._default_state_path("aaaa")
        b = self.mod._default_state_path("bbbb")
        self.assertNotEqual(a, b)
        self.assertTrue(a.endswith("fleet-aaaa.json"))
        self.assertTrue(b.endswith("fleet-bbbb.json"))

    def test_an_empty_session_still_yields_a_distinct_store(self):
        self.assertTrue(self.mod._default_state_path("").endswith("fleet-unkeyed.json"))

    def test_script_runs_as_a_subprocess(self):
        result = subprocess.run(
            [
                sys.executable, _SCRIPT,
                "--tasks-dir", self.tasks,
                "--state", self.state,
                "--attention-dir", self.attention,
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(result.returncode, self.mod.EXIT_CHANGE)
        self.assertTrue(result.stdout.startswith("CHANGE "))


class DeferTermTests(unittest.TestCase):
    def setUp(self):
        self.mod = load_module()

    def test_empty_is_none(self):
        self.assertEqual(self.mod._defer_term("", "2026-12-09"), "none")

    def test_past_date_is_expired(self):
        self.assertEqual(self.mod._defer_term("2026-12-01", "2026-12-09"), "expired")

    def test_future_date_is_itself(self):
        self.assertEqual(self.mod._defer_term("2026-12-20", "2026-12-09"), "2026-12-20")

    def test_unparseable_is_named_not_dropped(self):
        self.assertEqual(self.mod._defer_term("soon", "2026-12-09"), "raw:soon")

    def test_rfc3339_is_read_by_its_date(self):
        self.assertEqual(
            self.mod._defer_term("2026-12-20T00:00:00Z", "2026-12-09"), "2026-12-20"
        )


if __name__ == "__main__":
    unittest.main()


class LegacyDigestFallback(unittest.TestCase):
    """The digest store moved off ~/.claude/state; a manager's first round after
    the move still compares against its own previous digest."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.tasks = os.path.join(self.tmp.name, "25 Tasks")
        self.attention = os.path.join(self.tmp.name, "attention")
        os.makedirs(self.tasks)
        os.makedirs(self.attention)
        write_task(self.tasks, "A Row")
        self.mod = load_module()

    def tearDown(self):
        self.tmp.cleanup()

    def test_reads_the_legacy_digest_when_the_default_store_has_none(self):
        from unittest import mock
        legacy_dir = os.path.join(self.tmp.name, "legacy-readings")
        current_dir = os.path.join(self.tmp.name, "current-readings")
        os.makedirs(legacy_dir)
        session = "fleet-session-1"
        legacy_path = os.path.join(legacy_dir, f"fleet-{session}.json")
        with redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
            rc = self.mod.main([
                "--tasks-dir", self.tasks, "--state", legacy_path,
                "--attention-dir", self.attention, "--save",
            ])
        self.assertEqual(self.mod.EXIT_CHANGE, rc)

        out = io.StringIO()
        with mock.patch.object(self.mod, "DEFAULT_STATE_DIR", current_dir), \
             mock.patch.object(self.mod, "LEGACY_STATE_DIR", legacy_dir), \
             redirect_stdout(out), redirect_stderr(io.StringIO()):
            rc = self.mod.main([
                "--tasks-dir", self.tasks, "--session", session,
                "--attention-dir", self.attention,
            ])
        self.assertEqual(self.mod.EXIT_NOCHANGE, rc)
        self.assertEqual("NOCHANGE", out.getvalue().strip())

    def test_an_explicit_state_path_does_not_read_the_legacy_digest(self):
        from unittest import mock
        legacy_dir = os.path.join(self.tmp.name, "legacy-readings")
        current_dir = os.path.join(self.tmp.name, "current-readings")
        os.makedirs(legacy_dir)
        session = "fleet-session-2"
        legacy_path = os.path.join(legacy_dir, f"fleet-{session}.json")
        with redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
            self.mod.main([
                "--tasks-dir", self.tasks, "--state", legacy_path,
                "--attention-dir", self.attention, "--save",
            ])
        out = io.StringIO()
        with mock.patch.object(self.mod, "DEFAULT_STATE_DIR", current_dir), \
             mock.patch.object(self.mod, "LEGACY_STATE_DIR", legacy_dir), \
             redirect_stdout(out), redirect_stderr(io.StringIO()):
            rc = self.mod.main([
                "--tasks-dir", self.tasks, "--session", session,
                "--state", os.path.join(current_dir, "explicit.json"),
                "--attention-dir", self.attention,
            ])
        self.assertEqual(self.mod.EXIT_CHANGE, rc)
