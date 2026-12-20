#!/usr/bin/env python3
"""Tests for scripts/close-worker.py.

The script's whole claim is that a close happens only when the task is finished, so the
tests pin the three properties that make that claim true:

  1. **The task join is on `claude_session_id`, never on a body mention.** A session id
     quoted inside a task's prose is not a claim of ownership; treating it as one would
     let any task close any session.
  2. **Neither terminal nor deferred refuses.** `completed`/`aborted`/`hold` and a future
     `defer_date` are the two accepted end states; a past defer and a live status are not.
  3. **The guards are reused, and each refusal token is the first line of stdout.** The
     caller branches on that token, so a refusal that printed its report first would read
     as success.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)
_spec = importlib.util.spec_from_file_location(
    "close_worker", os.path.join(_SCRIPTS, "close-worker.py")
)
cw = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cw)

SCRIPT = os.path.join(_SCRIPTS, "close-worker.py")
SID = "cccccccc-3333-4333-8333-333333333333"
OTHER = "dddddddd-4444-4444-8444-444444444444"


def entry(sid, **over):
    """A registry record with the fields the script reads."""
    rec = {
        "sessionId": sid,
        "pid": 4242,
        "status": "idle",
        "kind": "interactive",
        "entrypoint": "cli",
        "name": "fixture",
        "cwd": "/tmp",
    }
    rec.update(over)
    return rec


class TestLiveSpawnedWorkers(unittest.TestCase):
    """The manager-close guard's join: live workers whose spawn edge points at the manager."""

    def test_returns_only_live_children_of_the_manager(self):
        ledger = {
            "w-live": {"spawner_session_id": SID},
            "w-dead": {"spawner_session_id": SID},
            "other": {"spawner_session_id": "someone-else"},
            "w-old-field": {"parent_session": SID},
        }
        live = {"w-live", "other", "w-old-field"}
        self.assertEqual(
            cw.live_spawned_workers(SID, ledger, live),
            ["w-live", "w-old-field"],
        )

    def test_no_children_is_empty_not_none(self):
        self.assertEqual(cw.live_spawned_workers(SID, {}, set()), [])

    def test_unreadable_ledger_is_none(self):
        """`None` (unreadable) must stay distinct from `[]` (no children)."""
        with mock.patch.object(cw, "load_sibling") as ls:
            so = mock.Mock()
            so.load_ledger_checked.return_value = None
            ls.return_value = so
            self.assertIsNone(cw.read_live_spawned_workers(SID))


class TestOwnSessionId(unittest.TestCase):
    """`--self` keys on the shell's own session id (`CLAUDE_CODE_SESSION_ID`)."""

    def test_reads_the_env_session_id(self):
        with mock.patch.dict(os.environ, {"CLAUDE_CODE_SESSION_ID": "sess-abc"}, clear=False):
            self.assertEqual(cw._own_session_id(), "sess-abc")

    def test_none_when_unset(self):
        with mock.patch.dict(
            os.environ, {"CLAUDE_CODE_SESSION_ID": "", "CLAUDE_SESSION_ID": ""}, clear=False
        ):
            self.assertIsNone(cw._own_session_id())


class TestFrontmatter(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()

    def _write(self, body):
        path = os.path.join(self.tmp, "task.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(body)
        return path

    def test_parses_flat_scalars(self):
        path = self._write("---\nstatus: completed\nphase: done\n---\n\n# Body\n")
        self.assertEqual(cw.frontmatter(path)["status"], "completed")

    def test_strips_quotes(self):
        """`vault-cli` quotes date scalars to keep them date-only."""
        path = self._write('---\ndefer_date: "2026-12-01"\n---\n')
        self.assertEqual(cw.frontmatter(path)["defer_date"], "2026-12-01")

    def test_body_keys_are_not_frontmatter(self):
        path = self._write("---\nstatus: next\n---\n\nstatus: completed\n")
        self.assertEqual(cw.frontmatter(path)["status"], "next")

    def test_no_frontmatter_is_empty(self):
        self.assertEqual(cw.frontmatter(self._write("# no frontmatter\n")), {})


class TestIsFuture(unittest.TestCase):
    def setUp(self):
        import datetime
        self.today = datetime.date(2026, 10, 20)

    def test_future_date_only(self):
        self.assertTrue(cw.is_future("2026-12-01", self.today))

    def test_past_date_only(self):
        self.assertFalse(cw.is_future("2026-01-01", self.today))

    def test_today_is_not_future(self):
        self.assertFalse(cw.is_future("2026-10-20", self.today))

    def test_rfc3339_form(self):
        """An unquoted date scalar is normalised to RFC3339 by `vault-cli`."""
        self.assertTrue(cw.is_future("2026-12-01T00:00:00Z", self.today))

    def test_unparseable_is_not_a_deferral(self):
        self.assertFalse(cw.is_future("soon", self.today))

    def test_empty_is_not_a_deferral(self):
        self.assertFalse(cw.is_future("", self.today))


class TestTaskVerdict(unittest.TestCase):
    def setUp(self):
        import datetime
        self.today = datetime.date(2026, 10, 20)

    def _verdict(self, handed_off=False, **fm):
        return cw.task_verdict(("/v/25 Tasks/x.md", fm, handed_off), self.today)

    def test_unresolved_task_refuses(self):
        refusal, _ = cw.task_verdict(None, self.today)
        self.assertEqual(refusal, "task-unresolved")

    def test_completed_passes(self):
        self.assertIsNone(self._verdict(status="completed"))

    def test_aborted_passes(self):
        self.assertIsNone(self._verdict(status="aborted"))

    def test_hold_passes(self):
        self.assertIsNone(self._verdict(status="hold"))

    def test_future_defer_passes(self):
        self.assertIsNone(self._verdict(status="in_progress", defer_date="2026-12-01"))

    def test_live_task_refuses(self):
        refusal, _ = self._verdict(status="in_progress")
        self.assertEqual(refusal, "task-not-terminal")

    def test_past_defer_refuses(self):
        refusal, _ = self._verdict(status="in_progress", defer_date="2026-01-01")
        self.assertEqual(refusal, "task-not-terminal")

    def test_missing_status_refuses(self):
        """An absent status is not a terminal one — fail closed."""
        refusal, _ = self._verdict()
        self.assertEqual(refusal, "task-not-terminal")

    def test_handed_off_passes_while_in_progress(self):
        """A session the task was handed off from closes without waiting for terminality."""
        self.assertIsNone(self._verdict(handed_off=True, status="in_progress"))

    def test_handed_off_passes_after_completion(self):
        self.assertIsNone(self._verdict(handed_off=True, status="completed"))

    def test_stopped_task_passes(self):
        """The operator's stop is an end state, like a future defer_date."""
        self.assertIsNone(self._verdict(
            status="in_progress", stopped="true", stop_date="2026-10-20T10:00:00+02:00"))

    def test_stopped_without_stop_date_passes(self):
        self.assertIsNone(self._verdict(status="in_progress", stopped="true"))

    def test_operator_reflag_after_stop_refuses(self):
        """A newer operator re-flag reopens the row, so the stop no longer ends it."""
        refusal, _ = self._verdict(
            status="in_progress", stopped="true", stop_date="2026-10-20T10:00:00+02:00",
            flag="true", flag_set_by="operator", flag_set_at="2026-10-20T11:00:00+02:00")
        self.assertEqual(refusal, "task-not-terminal")

    def test_agent_reflag_after_stop_still_passes(self):
        """An agent-set flag opens nothing, so it cannot cancel the operator's stop."""
        self.assertIsNone(self._verdict(
            status="in_progress", stopped="true", stop_date="2026-10-20T10:00:00+02:00",
            flag="true", flag_set_by="unknown", flag_set_at="2026-10-20T11:00:00+02:00"))

    def test_stopped_false_refuses(self):
        refusal, _ = self._verdict(status="in_progress", stopped="false")
        self.assertEqual(refusal, "task-not-terminal")


class TestFindTask(unittest.TestCase):
    def setUp(self):
        self.tmp = os.path.realpath(tempfile.mkdtemp())
        self.vaults = os.path.join(self.tmp, "vaults")
        self.tasks = os.path.join(self.vaults, "somevault", "25 Tasks")
        os.makedirs(self.tasks)
        self._config({"somevault": "25 Tasks"})

    def _config(self, mapping):
        """Pin the vault config to the fixture: {vault name: tasks_dir}."""
        prior = cw._VAULT_CONFIG
        cw._VAULT_CONFIG = {
            os.path.realpath(os.path.join(self.vaults, name)): tasks_dir
            for name, tasks_dir in mapping.items()
        }
        self.addCleanup(setattr, cw, "_VAULT_CONFIG", prior)

    def _write(self, name, body):
        path = os.path.join(self.tasks, name)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(body)
        return path

    def test_finds_by_frontmatter_field(self):
        path = self._write("a.md", f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        found = cw.find_task(SID, self.tmp, self.vaults)
        self.assertIsNotNone(found)
        self.assertEqual(found[0], path)

    def test_body_mention_is_not_ownership(self):
        """A session id quoted in prose must not let that task close the session."""
        self._write("a.md", f"---\nstatus: completed\n---\n\nsee session {SID}\n")
        self.assertIsNone(cw.find_task(SID, self.tmp, self.vaults))

    def test_other_session_does_not_match(self):
        self._write("a.md", f"---\nclaude_session_id: {OTHER}\nstatus: completed\n---\n")
        self.assertIsNone(cw.find_task(SID, self.tmp, self.vaults))

    def test_finds_by_metrics_session_membership(self):
        """The id in `metrics_sessions` while another session owns the task is a handoff."""
        path = self._write(
            "a.md",
            f"---\nclaude_session_id: {OTHER}\nstatus: in_progress\n"
            f"metrics_sessions:\n"
            f"    - session_id: {SID}\n"
            f"      started_at: \"2026-10-20T11:51:47+02:00\"\n"
            f"    - session_id: {OTHER}\n"
            f"      started_at: \"2026-10-20T11:52:00+02:00\"\n---\n",
        )
        found = cw.find_task(SID, self.tmp, self.vaults)
        self.assertIsNotNone(found)
        self.assertEqual(found[0], path)
        self.assertTrue(found[2])

    def test_own_anchor_wins_over_membership(self):
        path = self._write(
            "a.md",
            f"---\nclaude_session_id: {SID}\n"
            f"metrics_sessions:\n"
            f"    - session_id: {SID}\n"
            f"      started_at: \"2026-10-20T11:51:47+02:00\"\n---\n",
        )
        found = cw.find_task(SID, self.tmp, self.vaults)
        self.assertEqual(found[0], path)
        self.assertFalse(found[2])

    def test_vault_walk_up_finds_the_task(self):
        """A worker whose cwd is inside its vault resolves without the vault scan."""
        nested = os.path.join(self.vaults, "somevault", "deep", "dir")
        os.makedirs(nested)
        self._write("a.md", f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        found = cw.find_task(SID, nested, os.path.join(self.tmp, "elsewhere"))
        self.assertIsNotNone(found)

    def test_the_cwd_vault_answers_before_the_vault_scan(self):
        """The first pass must be the cwd-derived directories, not every known vault.

        One grep over all of them exceeds its timeout on a loaded host, and `find_task`
        then reads that as "no task claims this session" — a false `task-unresolved` for a
        session that has an anchor. Measured 2026-11-09: 29 directories, 15.0 s timeout
        exceeded, the same session flipping between `would close` and `task-unresolved`.
        """
        nested = os.path.join(self.vaults, "somevault", "deep")
        os.makedirs(nested)
        self._write("a.md", f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        calls = []
        real = cw._grep_task

        def spy(session_id, dirs, timeout=15):
            calls.append(list(dirs))
            return real(session_id, dirs, timeout)

        cw._grep_task = spy
        try:
            found = cw.find_task(SID, nested, self.vaults)
        finally:
            cw._grep_task = real
        self.assertIsNotNone(found)
        self.assertEqual(len(calls), 1, "the cwd vault answered; no full scan should run")
        self.assertEqual(calls[0], [self.tasks])

    def test_a_task_in_another_vault_is_still_found(self):
        """The repo-worktree case: a cwd with no task dir must still reach the vault scan."""
        self._config({"somevault": "25 Tasks", "othervault": "25 Tasks"})
        nested = os.path.join(self.vaults, "somevault", "deep")
        os.makedirs(nested)
        other = os.path.join(self.vaults, "othervault", "25 Tasks")
        os.makedirs(other)
        path = os.path.join(other, "b.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        found = cw.find_task(SID, nested, self.vaults)
        self.assertIsNotNone(found)
        self.assertEqual(found[0], path)

    def test_a_novel_tasks_dir_resolves_without_a_code_change(self):
        """The config names the directory; the script carries no name list.

        The other fixtures use `25 Tasks`, which the old hardcoded `TASK_DIRS` also
        matched — so they would pass against the broken implementation. This one uses a
        name no code mentions, which is the only shape that proves the config is read.
        """
        novel = os.path.join(self.vaults, "novelvault", "Task Queue")
        os.makedirs(novel)
        path = os.path.join(novel, "a.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        self._config({"somevault": "25 Tasks", "novelvault": "Task Queue"})
        found = cw.find_task(SID, self.tmp, self.vaults)
        self.assertIsNotNone(found)
        self.assertEqual(found[0], path)

    def test_a_vault_with_no_tasks_dir_contributes_nothing(self):
        """`tasks_dir: null` contributes no directory and is named as the excluded vault."""
        self._config({"somevault": None})
        self.assertEqual(cw.task_dirs_for(self.tmp, self.vaults), [])
        refusal = cw.resolution_refusal(SID, os.path.join(self.vaults, "somevault"))
        self.assertEqual(refusal[0], "task-unresolved")
        self.assertIn("not among them", refusal[1])

    def test_a_random_uuid_reports_the_no_page_cause(self):
        """The two `task-unresolved` causes are distinguishable in the message."""
        self._config({"somevault": "25 Tasks"})
        refusal = cw.resolution_refusal(OTHER, self.tmp, self.vaults)
        self.assertEqual(refusal[0], "task-unresolved")
        self.assertEqual(refusal[1], f"no page carries {OTHER}")


class TestFindTasks(unittest.TestCase):
    """The collect-all resolution the close path uses.

    `find_task` returns the FIRST `claude_session_id` match, which is the defect pinned
    here: a session bound to a finished task and a live one closed on whichever sorted
    first. `find_tasks` collects the whole set so the gate can judge all of it, and it
    leaves `find_task`'s contract alone for its five other importers.
    """

    def setUp(self):
        self.tmp = os.path.realpath(tempfile.mkdtemp())
        self.vaults = os.path.join(self.tmp, "vaults")
        self.tasks = os.path.join(self.vaults, "somevault", "25 Tasks")
        os.makedirs(self.tasks)
        prior = cw._VAULT_CONFIG
        cw._VAULT_CONFIG = {
            os.path.realpath(os.path.join(self.vaults, "somevault")): "25 Tasks"
        }
        self.addCleanup(setattr, cw, "_VAULT_CONFIG", prior)

    def _write(self, name, body):
        path = os.path.join(self.tasks, name)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(body)
        return path

    def test_collects_every_held_task(self):
        a = self._write(
            "a-terminal.md", f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n"
        )
        z = self._write(
            "z-live.md", f"---\nclaude_session_id: {SID}\nstatus: in_progress\n---\n"
        )
        held, handed, error = cw.find_tasks(SID, self.tmp, self.vaults)
        self.assertIsNone(error)
        self.assertEqual([path for path, _, _ in held], [a, z])
        self.assertEqual(handed, [])

    def test_a_body_mention_is_not_collected(self):
        self._write("a.md", f"---\nstatus: completed\n---\n\nsee session {SID}\n")
        held, handed, _ = cw.find_tasks(SID, self.tmp, self.vaults)
        self.assertEqual(held, [])
        self.assertEqual(handed, [])

    def test_a_handed_off_task_is_collected_separately(self):
        path = self._write(
            "a.md",
            f"---\nclaude_session_id: {OTHER}\nstatus: in_progress\n"
            f"metrics_sessions:\n    - session_id: {SID}\n"
            f'      started_at: "2026-10-20T11:51:47+02:00"\n---\n',
        )
        held, handed, _ = cw.find_tasks(SID, self.tmp, self.vaults)
        self.assertEqual(held, [])
        self.assertEqual([p for p, _, _ in handed], [path])
        self.assertTrue(handed[0][2])

    def test_an_own_anchor_beats_a_handed_off_one(self):
        """A file whose `claude_session_id` is this session is held, never handed off."""
        own = self._write(
            "a.md", f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n"
        )
        self._write(
            "z.md",
            f"---\nclaude_session_id: {OTHER}\nmetrics_sessions:\n"
            f'    - session_id: {SID}\n      started_at: "2026-10-20T11:51:47+02:00"\n---\n',
        )
        held, handed, _ = cw.find_tasks(SID, self.tmp, self.vaults)
        self.assertEqual([p for p, _, _ in held], [own])
        self.assertEqual([os.path.basename(p) for p, _, _ in handed], ["z.md"])


class TestHeldTaskGate(unittest.TestCase):
    """The multi-task close rule: any live task refuses, whatever sorts first.

    The motivating case is session `f8544288` (2026-11-09): a `completed` row and an
    `in_progress`/`execution` row both bound to one session, and the reap closed it off
    the completed one. `_grep_task` iterates `sorted(paths)`, so the fixture names pin the
    order the old first-candidate return would have followed — `a-terminal` before
    `z-live` is the exact case that wrongly closed.
    """

    def setUp(self):
        import datetime
        self.today = datetime.date(2026, 11, 22)

    def _task(self, name, **fm):
        return (f"/v/25 Tasks/{name}", fm, False)

    def test_terminal_sorts_first_and_the_live_task_still_refuses(self):
        """The defect: `a-terminal` sorts first, so a first-candidate return closed here."""
        tasks = [
            self._task("a-terminal.md", status="completed"),
            self._task("z-live.md", status="in_progress"),
        ]
        refusal, detail = cw.held_task_gate(tasks, self.today)
        self.assertEqual(refusal, "task-not-terminal")
        self.assertIn("z-live.md", detail)
        self.assertNotIn("a-terminal.md", detail)

    def test_live_sorts_first_and_refuses(self):
        tasks = [
            self._task("a-live.md", status="in_progress"),
            self._task("z-terminal.md", status="completed"),
        ]
        refusal, detail = cw.held_task_gate(tasks, self.today)
        self.assertEqual(refusal, "task-not-terminal")
        self.assertIn("a-live.md", detail)

    def test_two_terminal_tasks_still_close(self):
        """The fix must not over-refuse: two finished tasks are not a reason to hold."""
        tasks = [
            self._task("a.md", status="completed"),
            self._task("b.md", status="aborted"),
        ]
        self.assertIsNone(cw.held_task_gate(tasks, self.today))

    def test_a_single_terminal_task_still_closes(self):
        self.assertIsNone(cw.held_task_gate([self._task("a.md", status="completed")], self.today))

    def test_a_handed_off_live_task_still_closes(self):
        """A task the session handed over is the successor's business, not this session's."""
        handed = ("/v/25 Tasks/h.md", {"status": "in_progress"}, True)
        self.assertIsNone(cw.held_task_gate([handed], self.today))

    def test_a_live_task_behind_a_handed_off_one_still_refuses(self):
        tasks = [
            ("/v/25 Tasks/a-handed.md", {"status": "in_progress"}, True),
            self._task("z-live.md", status="in_progress"),
        ]
        refusal, detail = cw.held_task_gate(tasks, self.today)
        self.assertEqual(refusal, "task-not-terminal")
        self.assertIn("z-live.md", detail)


class _StubStore:
    """A local attention store: open list, per-item reads and delivery reports.

    ⚠️ Every CLI test points at one of these — without it a headless gate check would
    read the operator's live store and the verdict would depend on the machine.
    """

    def __init__(self, case):
        import http.server

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                path = self.path.split("?", 1)[0]
                prefix = "/api/1.0/attention"
                body = None
                if path == "/api/1.0/panes":
                    body = case.store_panes
                elif path == prefix:
                    body = case.store_open
                elif path.endswith("/attempt"):
                    body = case.store_attempts.get(path[len(prefix) + 1:-len("/attempt")])
                elif path.startswith(prefix + "/"):
                    body = case.store_items.get(path[len(prefix) + 1:])
                elif path == "/api/1.0/session-ledger":
                    body = case.store_ledger
                if body is None:
                    self.send_response(404)
                    self.end_headers()
                    return
                data = json.dumps(body).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(data)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class TestCliRefusals(unittest.TestCase):
    """The exit code and first-line token are the caller's contract."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.sessions = os.path.join(self.tmp, "sessions")
        self.repo = os.path.join(self.tmp, "repo")
        self.vaults = os.path.join(self.tmp, "vaults")
        self.tasks = os.path.join(self.vaults, "somevault", "25 Tasks")
        self.attention = os.path.join(self.tmp, "attention")
        self.projects = os.path.join(self.tmp, "projects")
        self.manager_dir = os.path.join(self.tmp, "worker-manager")
        self.marker_state = os.path.join(self.tmp, "sweep-gate")
        os.makedirs(self.sessions)
        os.makedirs(self.tasks)
        os.makedirs(self.attention)
        os.makedirs(self.projects)
        os.makedirs(self.manager_dir)
        os.makedirs(self.marker_state)
        os.makedirs(self.repo)
        self.vault_config = os.path.join(self.tmp, "vault-config.json")
        with open(self.vault_config, "w", encoding="utf-8") as handle:
            json.dump(
                [{"path": os.path.join(self.vaults, "somevault"),
                  "tasks_dir": "25 Tasks"}],
                handle,
            )
        subprocess.run(["git", "init", "-q", self.repo], check=True)
        with open(os.path.join(self.repo, "a.txt"), "w", encoding="utf-8") as handle:
            handle.write("one\n")
        subprocess.run(["git", "-C", self.repo, "add", "a.txt"], check=True)
        subprocess.run(
            ["git", "-C", self.repo, "-c", "user.email=t@t", "-c", "user.name=t",
             "commit", "-qm", "init"],
            check=True,
        )
        self.store_open = []
        self.store_items = {}
        self.store_attempts = {}
        # The spawn ledger the live-worker guard reads. `[]` is a readable, empty ledger
        # (no workers); `None` makes the stub answer 404, which is "unreadable".
        self.store_ledger = []
        # The claude-wrapper pane listing `jump.wezterm_panes()` reads. None makes the
        # stub answer 404, which reads as a failed pane list.
        self.store_panes = None
        self.store = _StubStore(self)
        self.addCleanup(self.store.close)
        self.store_url = self.store.url

    def _registry(self, **over):
        rec = entry(SID, cwd=self.repo)
        rec.update(over)
        with open(os.path.join(self.sessions, f"{rec['pid']}.json"), "w", encoding="utf-8") as handle:
            json.dump(rec, handle)

    def _task(self, name="t.md", **fm):
        lines = ["---"] + [f"{k}: {v}" for k, v in fm.items()] + ["---", ""]
        with open(os.path.join(self.tasks, name), "w", encoding="utf-8") as handle:
            handle.write("\n".join(lines))

    def _empty_config(self):
        """A config declaring no vault — so no configured `tasks_dir` is searched."""
        path = os.path.join(self.tmp, "empty-vault-config.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump([], handle)
        return path

    def _empty_root(self):
        """A vault root holding no vault, so the fleet-wide probe finds nothing either."""
        path = os.path.join(self.tmp, "empty-root")
        os.makedirs(path, exist_ok=True)
        return path

    def _run(self, *extra, holds=None, bin_dir=None, home=None, vault_config=None,
             vaults_root=None):
        env = dict(os.environ)
        env["SUPERVISOR_SESSIONS_DIR"] = self.sessions
        env["SUPERVISOR_VAULTS_ROOT"] = vaults_root or self.vaults
        env["SUPERVISOR_VAULT_CONFIG"] = vault_config or self.vault_config
        env["SUPERVISOR_SESSION_HOLDS"] = holds or os.path.join(self.tmp, "no-holds.json")
        env["ATTENTION_STATE_DIR"] = self.attention
        env["ATTENTION_STORE_URL"] = self.store_url
        env["SUPERVISOR_WRAPPER_URL"] = self.store_url
        env["PROJECTS_DIR"] = self.projects
        # The live-worker guard reads the heartbeat store too; point it at an empty temp
        # dir so the verdict never depends on the operator's real store.
        env["SUPERVISOR_HEARTBEAT_DIR"] = os.path.join(self.tmp, "heartbeat")
        # The deliberate-end marker write reads the manager registration and writes into the
        # liveness state dir. Point both at temp so a close test never stands a real subject
        # down in the operator's real liveness state dir.
        env["SUPERVISOR_WORKER_MANAGER_DIR"] = self.manager_dir
        env["MANAGER_LIVENESS_STATE_DIR"] = self.marker_state
        env.pop("ATTENTION_STORE_TOKEN", None)
        if bin_dir:
            env["PATH"] = bin_dir + os.pathsep + env.get("PATH", "")
        if home:
            env["HOME"] = home
        return subprocess.run(
            [sys.executable, SCRIPT, SID, *extra],
            capture_output=True, text=True, env=env, timeout=60,
        )

    def test_a_second_live_task_blocks_the_close(self):
        """A session bound to a terminal task AND a live one refuses, naming the live one.

        The motivating defect: `_grep_task` returned the first `claude_session_id` match, so
        `a-terminal.md` sorting first closed the session while `z-live.md` was still being
        worked. This runs the whole CLI, so reverting `main()` to `find_task` fails here even
        though every helper-level test still passes.
        """
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("a-terminal.md", **{"claude_session_id": SID, "status": "completed"})
        self._task("z-live.md", **{"claude_session_id": SID, "status": "in_progress"})
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertIn("z-live.md", done.stdout)
        self.assertNotIn("a-terminal.md", done.stdout)

    def test_a_single_terminal_task_still_closes(self):
        """The multi-task gate must not over-refuse: one finished task still closes."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("a-terminal.md", **{"claude_session_id": SID, "status": "completed"})
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0)
        self.assertIn("would close", done.stdout)

    def test_a_manager_close_records_the_stop_reset_epoch(self):
        """SC1: a close records the stop's `.reset` epoch and writes no `.stopped` marker.

        Without a stop record a deliberately closed manager reads exactly like a crashed one —
        both an `ABSENT` session — so the fleet reopens what the operator ended. The stop path
        writes no `.stopped` marker; the stop signal is the subject page's `running: false`,
        cleared through the vault the registration names. The registration is the manager's own
        subject record, the same source `owner.py` resolves a session's loop from.
        """
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        with open(os.path.join(self.manager_dir, f"{SID}.json"), "w", encoding="utf-8") as fh:
            json.dump({"subject": "Some Goal", "branch": "goal", "vault": "/v"}, fh)
        done = self._run()
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertFalse(
            os.path.exists(os.path.join(self.marker_state, "goal--some-goal.stopped")),
            done.stdout + done.stderr,
        )
        self.assertTrue(
            os.path.exists(os.path.join(self.marker_state, "goal--some-goal.reset")),
            done.stdout + done.stderr,
        )

    def test_a_manager_close_clears_running_on_the_subject_page(self):
        """The stop signal is the page's `running: false` — no `.stopped` marker."""
        vault = os.path.join(self.tmp, "goal-vault")
        os.makedirs(os.path.join(vault, "24 Goals"))
        page = os.path.join(vault, "24 Goals", "Some Goal.md")
        with open(page, "w", encoding="utf-8") as fh:
            fh.write("---\nrunning: true\n---\n")
        bindir = os.path.join(self.tmp, "bin")
        os.makedirs(bindir)
        fake = os.path.join(bindir, "vault-cli")
        with open(fake, "w", encoding="utf-8") as fh:
            fh.write(
                "#!/usr/bin/env python3\n"
                "import sys\n"
                "if len(sys.argv) > 1 and sys.argv[1] == 'config':\n"
                "    print('[]')\n"
                "    sys.exit(0)\n"
                "p = %r\n"
                "s = open(p, encoding='utf-8').read().replace('running: true', 'running: false')\n"
                "open(p, 'w', encoding='utf-8').write(s)\n" % page
            )
        os.chmod(fake, 0o755)
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        with open(os.path.join(self.manager_dir, f"{SID}.json"), "w", encoding="utf-8") as fh:
            json.dump({"subject": "Some Goal", "branch": "goal", "vault": vault}, fh)
        done = self._run(bin_dir=bindir)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        with open(page, encoding="utf-8") as fh:
            self.assertIn("running: false", fh.read())
        self.assertFalse(
            os.path.exists(os.path.join(self.marker_state, "goal--some-goal.stopped"))
        )

    def test_a_live_worker_blocks_a_manager_close(self):
        """A manager with a live spawned worker refuses, naming the worker.

        The defect: a manager closed while a worker it spawned was live, leaving the
        worker's permission gates with no answer path. Runs the whole CLI, so a regression
        to a `claude_session_id` check (which a dead worker keeps) fails here.
        """
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        worker = "eeeeeeee-5555-4555-8555-eeeeeeeeeeee"
        with open(os.path.join(self.sessions, "4242.json"), "w", encoding="utf-8") as handle:
            json.dump(entry(worker, pid=4242), handle)
        self.store_ledger = [{"session_id": worker, "spawner_session_id": SID}]
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "live-workers")
        self.assertIn(worker[:8], done.stdout)

    def test_a_dead_worker_does_not_block_the_close(self):
        """Negative control: a ledger row for a worker that is NOT live does not refuse."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        dead = "eeeeeeee-5555-4555-8555-eeeeeeeeeeee"
        # No registry entry for `dead`, no heartbeat -> not live.
        self.store_ledger = [{"session_id": dead, "spawner_session_id": SID}]
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0)
        self.assertIn("would close", done.stdout)

    def test_an_unreadable_ledger_refuses(self):
        """An unreadable ledger is not "no workers": refuse rather than close blind."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        self.store_ledger = None  # the stub answers 404 -> load_ledger_checked -> None
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "liveness-unknown")

    def test_self_flag_with_a_foreign_target_refuses_not_self(self):
        """`--self` only exempts a session closing itself; a foreign id refuses `not-self`."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("t.md", **{"claude_session_id": SID, "status": "completed"})
        done = self._run("--self", "--dry-run")
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "not-self")

    def test_unknown_session_id(self):
        done = self._run()
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "unknown-session-id")

    def test_a_live_unregistered_session_refuses_as_unregistered_not_unknown(self):
        # A live session with no registry entry must be NAMED, not refused as unknown —
        # but this verb destroys, so the answer stays a refusal and never a close verdict
        # for a session it cannot prove it owns.
        project = os.path.join(self.projects, "-some-project")
        os.makedirs(project, exist_ok=True)
        with open(os.path.join(project, "%s.jsonl" % SID), "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        done = self._run()
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "unregistered-live")
        self.assertIn("No sanctioned verb reaches it yet", done.stdout)

    def test_a_stale_unregistered_transcript_reports_gone(self):
        """No registry entry and a stale transcript means the session already ended.

        The answer is a settled `gone` the caller can act on (clear the stale
        session marker), not `unknown-session-id`, which no verb could resolve.
        """
        project = os.path.join(self.projects, "-some-project")
        os.makedirs(project, exist_ok=True)
        path = os.path.join(project, "%s.jsonl" % SID)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        old = time.time() - 3600
        os.utime(path, (old, old))
        done = self._run()
        self.assertEqual(done.returncode, 0)
        self.assertEqual(done.stdout.splitlines()[0], "gone")
        self.assertIn("nothing was closed because nothing is running", done.stdout)

    def test_ambiguous_pid(self):
        """Two registry entries claiming one session id are refused, never guessed at.

        ⚠️ **The pids are above both platforms' `pid_max` on purpose.** `pid_alive` probes the
        real process table, and `resolve_owned_target` returns the single LIVE claimant as the
        owner — so a plausible-looking fixture pid that happens to exist on the host (a busy CI
        runner has thousands) turns "two dead claimants" into "one live owner", and the verb
        then fails at the pane join instead of refusing `ambiguous-pid`. Measured 2026-12-13:
        this passed locally and failed on CI with `no single live pane maps to it (wezterm cli
        list unavailable)`. A pid beyond `pid_max` (4194304 on Linux, 99999 on macOS) can never
        be alive, so the fixture tests the ambiguity rather than the host's process table.
        """
        self._registry(pid=999999999)
        self._registry(pid=999999998)
        done = self._run()
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "ambiguous-pid")

    def _shim(self, name, body):
        d = os.path.join(self.tmp, "bin")
        os.makedirs(d, exist_ok=True)
        path = os.path.join(d, name)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write("#!/bin/sh\n" + body + "\n")
        os.chmod(path, 0o755)
        return d

    def test_tab_close_prints_the_success_line(self):
        """The tab arm closes, and the round reads `✅ closed pane …`, never `would close`.

        This line is the round's close record — the one a caller quotes to prove a tab
        row was closed rather than messaged. `jump.py` resolves the pane join from the
        session registry under the home directory, not the script's own registry env
        var, so `HOME` is redirected too; the pid sits above macOS's ceiling so the
        liveness wait is a no-op and the line always reads `dead`.
        """
        pid = 999999
        self._registry(pid=pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        home = os.path.join(self.tmp, "home")
        jump_sessions = os.path.join(home, ".claude", "sessions")
        os.makedirs(jump_sessions, exist_ok=True)
        with open(os.path.join(jump_sessions, "%d.json" % pid), "w", encoding="utf-8") as handle:
            json.dump(entry(SID, pid=pid), handle)
        bin_dir = self._shim(
            "wezterm",
            'case "$1 $2" in\n'
            '  *) exit 0 ;;\n'
            'esac',
        )
        self.store_panes = {"panes": [
            {"pane_id": 238, "tab_id": 1, "window_id": 0, "title": "", "tty_name": "/dev/ttys042"}
        ]}
        self._shim("ps", 'echo "%d 1 ttys042 claude"' % pid)
        done = self._run(bin_dir=bin_dir, home=home)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn(
            "✅ closed pane 238 · pid %d dead · registry entry removed" % pid, done.stdout
        )
        self.assertNotIn("would close", done.stdout)

    def test_busy_target(self):
        self._registry(status="busy")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "busy-target")

    def test_kind_is_not_the_headless_signal(self):
        # Pins the fix: a record claiming `kind: headless` but carrying a real tab entrypoint
        # is a TAB session. Keying on `kind` again would send it down the SIGTERM path.
        # `sdk-cli` is the value a real SDK worker writes; `kind` is `interactive` for both
        # (measured 2026-10-20), which is why the old `kind`-keyed guard was unreachable.
        self._registry(kind="headless", entrypoint="cli")
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run("--dry-run")
        self.assertIn("pane", done.stdout)
        self.assertNotIn("no pane", done.stdout)

    # --- headless (`sdk-cli`) targets -------------------------------------------------
    #
    # The same guards, and SIGTERM where the pane kill used to be. Every one of these uses a
    # REAL child process rather than a fixture pid: a fixture pid could name something else
    # on the machine, and the close path signals whatever the registry names.

    def _spawn_child(self):
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        # Reap in the background. A terminated-but-unreaped child is a ZOMBIE, and `kill -0`
        # succeeds on a zombie — without this the script's liveness probe reads it as alive
        # for the whole deadline and reports `STILL ALIVE` on a close that worked. (A real
        # worker's parent reaps it; only a test process holds the corpse.)
        threading.Thread(target=child.wait, daemon=True).start()
        self.addCleanup(lambda: None if child.poll() is not None else child.kill())
        return child

    def _transcript(self, closer):
        """A transcript private to this test — `who-needs-me.py` reads `PROJECTS_DIR`.

        The override is what makes it private, and it is load-bearing: every gate-held case
        writes the same fixture session id, and `transcript_path()` resolves it as
        `next(iter(glob(PROJECTS_DIR/*/<sid>.jsonl)))` — an arbitrary pick among matches,
        memoized. Written into the shared user-level projects dir, a transcript collides with
        any concurrent run's and with any earlier run's whose cleanup never ran (SIGKILL, a
        timeout), and the gate check then reads the wrong closer. Measured 2026-11-09:
        38/50 failures with one such leftover present, 0/50 without it.
        """
        proj = tempfile.mkdtemp(prefix="close-worker-test-", dir=self.projects)
        self.addCleanup(shutil.rmtree, proj, True)
        with open(os.path.join(proj, f"{SID}.jsonl"), "w", encoding="utf-8") as handle:
            handle.write(json.dumps({
                "type": "assistant",
                "message": {"content": [{"type": "text", "text": f"Working.\n\n👤 You: {closer}"}]},
            }) + "\n")

    def test_sdk_cli_refuses_on_non_terminal_task(self):
        """No pane is not a finished task: the task gate still runs for a headless record."""
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "in_progress"})
        done = self._run()
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_sdk_cli_refuses_on_busy(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid, status="busy")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "busy-target")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_sdk_cli_refuses_on_gate(self):
        """The gate check is not skipped just because the target has no pane.

        Its own mirrored card is open, so the board can still answer it.
        """
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        self._transcript("approve: rm -rf /tmp/nothing")
        self.store_open.append({"item_id": "f" * 32, "producer_id": SID, "state": "open"})
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "gate-held")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_sdk_cli_refuses_on_a_named_open_card(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        card = "a" * 32
        self.store_items[card] = {"item_id": card, "state": "open"}
        self._transcript(f"review: card {card} — reply `ok`")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "gate-held")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_sdk_cli_closes_on_a_gate_no_channel_can_answer(self):
        """No pane, no open card of its own, the named card closed unanswered."""
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        card = "b" * 32
        self.store_items[card] = {"item_id": card, "state": "closed"}
        self._transcript(f"review: dismiss card {card} — reply `dismissed`")
        done = self._run()
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("closed", done.stdout)
        self.assertEqual(child.wait(timeout=10), -signal.SIGTERM)

    def test_sdk_cli_answered_but_never_delivered_is_unanswerable(self):
        """`ANSWERED` in the store is not a release until a delivery is recorded."""
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        card = "c" * 32
        self.store_items[card] = {"item_id": card, "state": "answered",
                                  "answered_at": "2026-11-05T20:00:00Z"}
        self.store_attempts[card] = {"item_id": card, "status": "never_attempted"}
        self._transcript(f"approve: card {card} — allow")
        done = self._run("--dry-run")
        self.assertNotEqual(done.stdout.splitlines()[0], "gate-held", done.stdout)
        self.assertIsNone(child.poll(), "a dry run must send no signal")

    def test_sdk_cli_store_down_fails_closed(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        self._transcript("review: dismiss card " + "d" * 32)
        self.store_url = "http://127.0.0.1:9"
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "gate-held")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_sdk_cli_closes_a_terminal_idle_worker(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run()
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("closed", done.stdout)
        self.assertEqual(child.wait(timeout=10), -signal.SIGTERM)
        self.assertFalse(os.path.exists(os.path.join(self.sessions, f"{child.pid}.json")))

    def _marker(self, state="open", age=0.0, sid=SID):
        with open(os.path.join(self.attention, f"{sid}.tool.json"), "w", encoding="utf-8") as handle:
            json.dump({"session_id": sid, "state": state, "ts": time.time() - age,
                       "detail": "Bash"}, handle)

    def test_open_tool_marker_refuses_as_busy(self):
        """A session parked inside a call reads `idle` and writes no closer — the marker is it.

        Without this guard a headless worker parked on the supervisor's permission channel
        looks idle, looks ungated, and is SIGTERMed with its question discarded.
        """
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        self._marker(age=60)
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "busy-target")
        self.assertIsNone(child.poll(), "a refusal must send no signal")

    def test_tab_session_ignores_the_tool_marker(self):
        """`status` already moves for a tab session; the marker must not add a 20-min delay."""
        self._registry(entrypoint="cli")
        self._task(**{"claude_session_id": SID, "status": "completed"})
        self._marker(age=60)
        done = self._run("--dry-run")
        self.assertNotEqual(done.stdout.splitlines()[0], "busy-target")

    def test_stale_tool_marker_does_not_refuse(self):
        """Past the window an open marker is the stuck path's shape, not a live call."""
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        self._marker(age=cw.TOOL_MARKER_WINDOW + 60)
        done = self._run()
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("closed", done.stdout)

    def test_unmeasured_entrypoint_is_never_signalled(self):
        """Only `sdk-cli` is measured pane-less; an unknown value must not aim a SIGTERM.

        It falls through to the pane join, which is fail-safe — an operational `❌ error:`,
        never a close.
        """
        child = self._spawn_child()
        self._registry(entrypoint="something-new", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run()
        self.assertIsNone(child.poll(), "an unmeasured entrypoint must not be signalled")
        self.assertIn("no single live pane", done.stdout)

    def test_sdk_cli_dry_run_signals_nothing(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("would close", done.stdout)
        self.assertIsNone(child.poll(), "--dry-run must not signal")

    def test_the_close_record_names_the_full_session_id(self):
        """The round prints this header as its close record, and the refusal that follows a
        close (`restart-worker.py`'s `task-terminal`) names the same full id. The two are
        joined on it, so an 8-char prefix here leaves the refusal unjoinable and it reads as
        an unrelated event — the defect measured on session 2e540d65, 2026-11-11."""
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn(f"session {SID}", done.stdout)

    def test_held_session(self):
        self._registry()
        holds = os.path.join(self.tmp, "holds.json")
        with open(holds, "w", encoding="utf-8") as handle:
            json.dump({"holds": {SID: {"reason": "fixture hold"}}}, handle)
        done = self._run(holds=holds)
        self.assertEqual(done.stdout.splitlines()[0], "held-session")

    def test_dirty_worktree(self):
        self._registry()
        with open(os.path.join(self.repo, "a.txt"), "a", encoding="utf-8") as handle:
            handle.write("two\n")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "dirty-worktree")

    def test_task_unresolved_when_nothing_was_searched(self):
        """No task claims the session AND nothing was searched — still fails closed.

        A *proven* absence is no longer this refusal; it closes as `unanchored-closed`.
        What remains under `task-unresolved` is the config defect, where the anchor may
        live in a directory this process cannot read.
        """
        self._registry()
        done = self._run(vault_config=self._empty_config(), vaults_root=self._empty_root())
        self.assertEqual(done.stdout.splitlines()[0], "task-unresolved")
        self.assertNotIn("unanchored-closed", done.stdout)

    def test_task_not_terminal(self):
        self._registry()
        self._task(**{"claude_session_id": SID, "status": "in_progress"})
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        # The round joins this refusal to the close line that follows it on the full id, so
        # a detail naming only the task path cannot be joined. Measured 2026-11-11: two of
        # four refusal lines in a live round were unjoinable for exactly this reason.
        self.assertIn(SID, done.stdout)

    def test_dry_run_passes_every_guard_and_closes_nothing(self):
        """A terminal task passes every guard; `--dry-run` must stop before the close."""
        self._registry()
        self._task(**{"claude_session_id": SID, "status": "completed"})
        done = self._run("--dry-run")
        out = done.stdout
        # The pane join is unreachable from a fixture registry (no tty), so the run ends
        # in the operational-error branch — never a refusal token, and never a close.
        self.assertNotIn(done.stdout.splitlines()[0], {
            "unknown-session-id", "ambiguous-pid", "held-session", "busy-target",
            "dirty-worktree", "gate-held", "task-unresolved", "task-not-terminal",
        })
        # Every guard passed, so the only remaining stop is the pane join. That branch is
        # an operational error (`❌ error:`), never a refusal token — the distinction the
        # command file's caller branches on.
        self.assertIn("❌ error:", out)
        self.assertIn("no single live pane", out)

    # --- goal / topic anchor -------------------------------------------------------------

    def _page(self, kind, **fm):
        sub = "24 Goals" if kind == "goal" else "23 Topics"
        d = os.path.join(self.vaults, "somevault", sub)
        os.makedirs(d, exist_ok=True)
        lines = ["---"] + [f"{k}: {v}" for k, v in fm.items()] + ["---", ""]
        path = os.path.join(d, "p.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write("\n".join(lines))
        return path

    def test_goal_holder_on_live_goal_refuses(self):
        for kind in ("goal", "topic"):
            with self.subTest(kind=kind):
                self._registry()
                path = self._page(kind, claude_session_id=SID, status="in_progress")
                done = self._run()
                self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
                self.assertIn(path, done.stdout)
                os.remove(path)

    def test_completed_goal_resolves_and_passes_every_guard(self):
        """A completed goal resolves the session; `--dry-run` names the page and closes nothing."""
        for kind in ("goal", "topic"):
            with self.subTest(kind=kind):
                child = self._spawn_child()
                self._registry(entrypoint="sdk-cli", pid=child.pid)
                path = self._page(kind, claude_session_id=SID, status="completed")
                done = self._run("--dry-run")
                self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
                self.assertIn(f"{kind}: {path} (status completed, held, session {SID})", done.stdout)
                self.assertIn("would close", done.stdout)
                self.assertIsNone(child.poll(), "--dry-run must not signal")
                os.remove(path)
                os.remove(os.path.join(self.sessions, f"{child.pid}.json"))

    def test_a_goal_page_decides_when_the_task_search_failed(self):
        """Review finding: a failed TASK lookup must not refuse a session a page resolves.

        Removing the task directory makes the task grep exit 2. The goal page still holds
        the session, so the page verdict decides — the same answer the close gave before the
        multi-task gate existed. Reading the task error first refused the close with
        `task-unresolved` and made a goal-only session unclosable on the no-ripgrep path.
        """
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        path = self._page("goal", claude_session_id=SID, status="completed")
        os.rmdir(self.tasks)
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("would close", done.stdout)
        self.assertNotIn("task-unresolved", done.stdout)
        self.assertIn(path, done.stdout)

    def test_handed_off_task_does_not_outrank_a_held_live_goal(self):
        """Review finding: a metrics-only task match is weaker than a page still held."""
        self._registry()
        with open(os.path.join(self.tasks, "t.md"), "w", encoding="utf-8") as handle:
            handle.write(
                f"---\nclaude_session_id: {OTHER}\nstatus: in_progress\nmetrics_sessions:\n"
                f"    - session_id: {SID}\n      started_at: \"2026-11-04T10:00:00+01:00\"\n---\n"
            )
        path = self._page("goal", claude_session_id=SID, status="in_progress")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertIn(path, done.stdout)

    def test_completed_goal_does_not_free_a_held_live_topic(self):
        self._registry()
        self._page("goal", claude_session_id=SID, status="completed")
        path = self._page("topic", claude_session_id=SID, status="in_progress")
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertIn(path, done.stdout)

    def test_handed_over_goal_closes_while_in_progress(self):
        child = self._spawn_child()
        self._registry(entrypoint="sdk-cli", pid=child.pid)
        d = os.path.join(self.vaults, "somevault", "24 Goals")
        os.makedirs(d, exist_ok=True)
        path = os.path.join(d, "p.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(
                f"---\nclaude_session_id: {OTHER}\nstatus: in_progress\nmetrics_sessions:\n"
                f"    - session_id: {SID}\n      started_at: \"2026-11-04T10:00:00+01:00\"\n---\n"
            )
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn(f"goal: {path} (status in_progress, handed off to {OTHER}, session {SID})", done.stdout)
        self.assertIsNone(child.poll(), "--dry-run must not signal")

    def test_live_task_wins_over_completed_goal(self):
        self._registry()
        self._page("goal", claude_session_id=SID, status="completed")
        self._task(**{"claude_session_id": SID, "status": "in_progress"})
        done = self._run()
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertIn("t.md", done.stdout)


    # --- the unanchored shape -------------------------------------------------------
    #
    # A session that recorded itself nowhere: no `claude_session_id`, no
    # `metrics_sessions` entry, no goal/topic anchor. Before this change the verb refused
    # `task-unresolved` and the session was closable by no sanctioned path at all — the
    # `kill` the fleet rules forbid was the only lever left.

    def test_an_unanchored_session_closes(self):
        """SC1: a proven absence is evidence, not a refusal."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        # No task page anywhere, and the vault's tasks dir exists — so the search was real.
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual(done.stdout.splitlines()[0], "unanchored-closed")
        self.assertIn("would close", done.stdout)
        self.assertIn("anchor: none", done.stdout)
        self.assertNotIn("task-unresolved", done.stdout)

    def test_an_unsearched_vault_keeps_refusing(self):
        """SC2: an absent SEARCH is not an absent anchor — nothing was read."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        done = self._run(
            "--dry-run",
            vault_config=self._empty_config(),
            vaults_root=self._empty_root(),
        )
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "task-unresolved")
        self.assertNotIn("unanchored-closed", done.stdout)

    def test_a_busy_unanchored_session_still_refuses(self):
        """SC3: the busy guard is untouched, and the same fixture idle does close.

        Paired on purpose — a no-op change cannot satisfy both halves.
        """
        self._registry(pid=999999, entrypoint="sdk-cli", status="working")
        busy = self._run("--dry-run")
        self.assertEqual(busy.returncode, 1)
        self.assertEqual(busy.stdout.splitlines()[0], "busy-target")
        self.assertNotIn("unanchored-closed", busy.stdout)

        self._registry(pid=999999, entrypoint="sdk-cli", status="idle")
        idle = self._run("--dry-run")
        self.assertEqual(idle.returncode, 0, idle.stdout + idle.stderr)
        self.assertIn("would close", idle.stdout)

    def test_a_task_in_an_unconfigured_vault_still_anchors(self):
        """A page outside `vault-cli` config must anchor, not be declared absent.

        `find_pages` already probed the goal/topic names root-wide while `find_tasks` read
        only the configured set, so a live task here resolved to nothing — and a proof
        taken over the wider directory list called that a proven absence, which would have
        closed a live anchored session.
        """
        self._registry(pid=999999, entrypoint="sdk-cli")
        other = os.path.join(self.vaults, "other", "25 Tasks")
        os.makedirs(other)
        with open(os.path.join(other, "live.md"), "w", encoding="utf-8") as handle:
            handle.write(f"---\nclaude_session_id: {SID}\nstatus: in_progress\n---\n")
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertNotIn("unanchored-closed", done.stdout)

    def test_a_live_anchored_task_still_refuses(self):
        """SC4: the new branch is reached only when resolution fails."""
        self._registry(pid=999999, entrypoint="sdk-cli")
        self._task("live.md", **{"claude_session_id": SID, "status": "in_progress"})
        done = self._run("--dry-run")
        self.assertEqual(done.returncode, 1)
        self.assertEqual(done.stdout.splitlines()[0], "task-not-terminal")
        self.assertNotIn("unanchored-closed", done.stdout)


class TestUnanchoredVerdict(unittest.TestCase):
    """The predicate both `close-worker.py` and `close-idle-tab.py` call."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.vaults = os.path.join(self.tmp, "vaults")
        self.tasks = os.path.join(self.vaults, "v", "25 Tasks")
        os.makedirs(self.tasks)
        self.config = os.path.join(self.tmp, "cfg.json")
        self._write_config([{"path": os.path.join(self.vaults, "v"), "tasks_dir": "25 Tasks"}])
        patcher = mock.patch.dict(os.environ, {"SUPERVISOR_VAULT_CONFIG": self.config})
        patcher.start()
        self.addCleanup(patcher.stop)
        self._reset_cache()

    def _reset_cache(self):
        """`_vault_config()` memoises per process, so a rewritten config needs a reset."""
        cw._VAULT_CONFIG = None
        cw._VAULT_CONFIG_ERROR = None
        self.addCleanup(setattr, cw, "_VAULT_CONFIG", None)
        self.addCleanup(setattr, cw, "_VAULT_CONFIG_ERROR", None)

    def _write_config(self, payload):
        with open(self.config, "w", encoding="utf-8") as handle:
            json.dump(payload, handle)

    def test_a_proven_absence_is_unanchored(self):
        token, _detail = cw.unanchored_verdict(SID, self.tasks, self.vaults)
        self.assertEqual(token, "unanchored-closed")

    def test_an_empty_config_is_unresolved(self):
        """An empty config AND an empty root search nothing — closing would empty the fleet.

        The cwd is `self.tmp`, not a task dir: `FLEET_PROBE_DIRS` includes `25 Tasks`, so a
        cwd inside one would still be probed and the absence would be a proven one.
        """
        empty_root = os.path.join(self.tmp, "empty-root")
        os.makedirs(empty_root)
        self._write_config([])
        self._reset_cache()
        token, _detail = cw.unanchored_verdict(SID, self.tmp, empty_root)
        self.assertEqual(token, "task-unresolved")

    def test_an_unreadable_config_is_unresolved(self):
        """A failed config read must not pass for 'no vault declares a tasks_dir'.

        With `{}` the own-vault check goes vacuously False while the root-wide task probe
        still yields directories, so a session anchored in a configured vault's
        non-standard `tasks_dir` would be declared unanchored and closed.
        """
        broken = os.path.join(self.tmp, "broken.json")
        with open(broken, "w", encoding="utf-8") as handle:
            handle.write("{not json")
        with mock.patch.dict(os.environ, {"SUPERVISOR_VAULT_CONFIG": broken}):
            self._reset_cache()
            token, _detail = cw.unanchored_verdict(SID, self.tasks, self.vaults)
        self.assertEqual(token, "task-unresolved")

    def test_a_different_sessions_page_does_not_anchor_this_one(self):
        """A page carrying ANOTHER id is not an anchor for this session.

        `unanchored_verdict` reports on the search alone, so it must not read a neighbour's
        stamp as this session's — the id it is asked about is the one that decides.
        """
        path = os.path.join(self.tasks, "t.md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        token, _detail = cw.unanchored_verdict(OTHER, self.tasks, self.vaults)
        self.assertEqual(token, "unanchored-closed")


class TestPageVerdict(unittest.TestCase):
    def setUp(self):
        import datetime
        self.today = datetime.date(2026, 10, 20)
        # `page_verdict` reads the manager tier's `.stopped` marker through
        # `subject_stopped`, and the fake subject here is `g`. Without an isolated marker
        # set, a real `~/.claude/state/sweep-gate/goal--g.stopped` makes every case read as
        # stopped and `page_verdict` returns `None` — a result that depends on the
        # developer's disk rather than on the code under test. Tests that exercise the
        # marker re-stub via `_with_marker`.
        self._with_marker(set())

    def _verdict(self, handed_off=False, kind="goal", **fm):
        return cw.page_verdict((kind, "/v/24 Goals/g.md", fm, handed_off), self.today)

    def test_holder_of_live_goal_refuses(self):
        refusal, detail = self._verdict(status="in_progress")
        self.assertEqual(refusal, "task-not-terminal")
        self.assertIn("still holds it", detail)

    def test_hold_closes_for_goal_and_topic(self):
        """A goal or topic on `hold` closes: it is the operator's park, not live work.

        The row keeps its flag and its `running` field, so the flagged tick reopens it when
        the hold is lifted — leaving the session alive only costs a fleet slot. Refusing it
        was the dead branch: the tick offers the row as `reason=hold`, and a
        `task-not-terminal` answer meant a held goal or topic was never auto-closed.
        """
        for kind in ("goal", "topic"):
            with self.subTest(kind=kind):
                self.assertIsNone(self._verdict(kind=kind, status="hold"))

    def test_live_statuses_still_refuse(self):
        """`hold` closing must not widen to the statuses that mean work is in flight."""
        for status in ("in_progress", "next", "backlog", "planning", ""):
            with self.subTest(status=status):
                refusal, _ = self._verdict(status=status)
                self.assertEqual(refusal, "task-not-terminal")

    def test_completed_and_aborted_pass(self):
        self.assertIsNone(self._verdict(status="completed"))
        self.assertIsNone(self._verdict(status="aborted"))

    def test_future_defer_passes(self):
        self.assertIsNone(self._verdict(status="in_progress", defer_date="2026-12-01"))

    def test_past_defer_refuses(self):
        refusal, _ = self._verdict(status="in_progress", defer_date="2026-01-01")
        self.assertEqual(refusal, "task-not-terminal")

    def test_handed_over_passes_while_in_progress(self):
        self.assertIsNone(self._verdict(handed_off=True, status="in_progress"))

    def test_topic_same_terms(self):
        self.assertIsNone(self._verdict(kind="topic", status="completed"))
        refusal, _ = self._verdict(kind="topic", status="in_progress")
        self.assertEqual(refusal, "task-not-terminal")

    def _with_marker(self, stopped_subjects):
        """Stub the manager tier's `.stopped` marker read for (name, branch) pairs."""
        original = cw._stopped
        cw._stopped = lambda name, branch: (name, branch) in stopped_subjects
        self.addCleanup(setattr, cw, "_stopped", original)

    def test_stopped_goal_marker_passes(self):
        """A goal stood down by `/supervisor:stop` (the `.stopped` marker) is closable."""
        self._with_marker({("g", "goal")})
        self.assertIsNone(self._verdict(status="in_progress"))

    def test_marker_on_other_branch_refuses(self):
        """A stopped topic named `g` does not end the goal `g`."""
        self._with_marker({("g", "topic")})
        refusal, _ = self._verdict(status="in_progress")
        self.assertEqual(refusal, "task-not-terminal")

    def test_stopped_page_field_passes(self):
        self._with_marker(set())
        self.assertIsNone(self._verdict(status="in_progress", stopped="true"))


class TestFindPages(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.vaults = os.path.join(self.tmp, "vaults")
        self.goals = os.path.join(self.vaults, "somevault", "24 Goals")
        self.topics = os.path.join(self.vaults, "somevault", "23 Topics")
        os.makedirs(self.goals)
        os.makedirs(self.topics)

    def _write(self, d, body, name="p.md"):
        path = os.path.join(d, name)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(body)
        return path

    def _find(self):
        return cw.find_pages(SID, self.tmp, self.vaults)

    def test_finds_goal_by_claude_session_id(self):
        path = self._write(self.goals, f"---\nclaude_session_id: {SID}\nstatus: in_progress\n---\n")
        self.assertEqual(self._find(), ([("goal", path, cw.frontmatter(path), False)], [], None))

    def test_finds_topic_by_claude_session_id(self):
        path = self._write(self.topics, f"---\nclaude_session_id: {SID}\n---\n")
        held, _, _ = self._find()
        self.assertEqual([h[:2] for h in held], [("topic", path)])

    def test_finds_handover_by_metrics_session(self):
        path = self._write(
            self.goals,
            f"---\nclaude_session_id: {OTHER}\nstatus: in_progress\n"
            f"metrics_sessions:\n    - session_id: {SID}\n"
            f"      started_at: \"2026-11-04T10:00:00+01:00\"\n---\n",
        )
        held, handed, _ = self._find()
        self.assertEqual(held, [])
        self.assertEqual([h[:2] for h in handed], [("goal", path)])
        self.assertTrue(handed[0][3])

    def test_collects_every_held_page(self):
        """Pages stay stamped after they end, so all of them are returned, not the first."""
        self._write(self.goals, f"---\nclaude_session_id: {SID}\nstatus: completed\n---\n")
        self._write(self.topics, f"---\nclaude_session_id: {SID}\nstatus: in_progress\n---\n")
        held, _, _ = self._find()
        self.assertEqual([h[0] for h in held], ["goal", "topic"])

    def test_body_mention_is_not_ownership(self):
        self._write(self.goals, f"---\nclaude_session_id: {OTHER}\n---\n\nsee {SID}\n")
        self.assertEqual(self._find(), ([], [], None))

    def test_23_goals_is_a_goal_dir(self):
        d = os.path.join(self.vaults, "othervault", "23 Goals")
        os.makedirs(d)
        path = self._write(d, f"---\nclaude_session_id: {SID}\n---\n")
        held, _, _ = self._find()
        self.assertEqual([h[:2] for h in held], [("goal", path)])

    def test_grep_error_is_reported_not_skipped(self):
        """grep exit 2 is an error, not "no match" — the caller must refuse on it."""
        path = self._write(self.goals, f"---\nclaude_session_id: {SID}\n---\n")
        os.chmod(path, 0)
        self.addCleanup(os.chmod, path, 0o644)
        _, _, error = self._find()
        self.assertIsNotNone(error)
        self.assertIn("goal lookup failed", error)


class _FakeJump:
    """A `jump.py` stand-in whose WezTerm listing changes between calls.

    `pane_for_session` is exercised for real — only the transport is faked — so the
    successive-listing race is driven without a `sleep` or a live mux.
    """

    def __init__(self, *listings):
        self._listings = list(listings)
        self.list_calls = 0

    def wezterm_panes(self):
        index = min(self.list_calls, len(self._listings) - 1)
        self.list_calls += 1
        return self._listings[index]

    def pane_sessions(self, pmap):
        return {pane: p["session"] for pane, p in pmap.items() if p.get("session")}


def _pane(pane_id, session):
    return {"pane_id": pane_id, "tty_name": f"/dev/ttys{pane_id}", "session": session}


class _Kill:
    """Records every `wezterm` invocation, so a refusal can prove none happened."""

    def __init__(self, returncode=0, stderr=""):
        self.calls = []
        self.returncode = returncode
        self.stderr = stderr

    def __call__(self, argv, **_kwargs):
        self.calls.append(argv)
        return self


class TestTabKill(unittest.TestCase):
    """A pane id is a lease: the tab arm must re-resolve it before it kills."""

    def _kill(self, jump, pane):
        out = io.StringIO()
        runner = _Kill()
        with contextlib.redirect_stdout(out):
            rc = cw.tab_kill(jump, SID, pane, runner=runner)
        return rc, runner, out.getvalue()

    def test_unchanged_pane_is_killed(self):
        """`tab_kill` re-resolves; the same id means the lease still holds."""
        rc, runner, out = self._kill(_FakeJump({"238": _pane(238, SID)}), "238")
        self.assertEqual(rc, 0, out)
        self.assertEqual(runner.calls, [["wezterm", "cli", "kill-pane", "--pane-id", "238"]])

    def test_reassigned_pane_id_refuses_and_never_kills(self):
        """The race: the session moved to 301 and 238 now belongs to someone else."""
        after = {"238": _pane(238, OTHER), "301": _pane(301, SID)}
        rc, runner, out = self._kill(_FakeJump(after), "238")
        self.assertEqual(rc, 1, out)
        self.assertEqual(runner.calls, [], "a reassigned id must never be killed")
        self.assertIn("changed before the kill", out)
        self.assertIn("pane 238 → 301", out)

    def test_pane_gone_refuses(self):
        after = {"238": _pane(238, OTHER)}
        rc, runner, out = self._kill(_FakeJump(after), "238")
        self.assertEqual(rc, 1, out)
        self.assertEqual(runner.calls, [])
        self.assertIn("no single live pane maps to it", out)

    def test_unreadable_listing_refuses(self):
        """A failed `wezterm cli list` is not an empty answer — it is not a clearance."""
        rc, runner, out = self._kill(_FakeJump(None), "238")
        self.assertEqual(rc, 1, out)
        self.assertEqual(runner.calls, [])
        self.assertIn("wezterm cli list unavailable", out)

    def test_wezterm_refusal_is_an_error(self):
        runner = _Kill(returncode=1, stderr="no such pane")
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = cw.tab_kill(_FakeJump({"238": _pane(238, SID)}), SID, "238", runner=runner)
        self.assertEqual(rc, 1)
        self.assertIn("wezterm refused to close pane 238", out.getvalue())


class TestGrepTask(unittest.TestCase):
    """The task lookup must not silently miss a task that is there.

    Measured 2026-11-12: `grep -rl` over the 11 375-file `private-personal/25 Tasks` took
    19.6 s, past `_grep_task`'s 15 s timeout, and a timeout is indistinguishable from "no
    task claims this session" — a false `task-unresolved` on the close side, and on the
    resume side `task is None` means "no anchor, allow the resume", so the terminal-task
    guard went inert for a task that was plainly there. `rg -l -F` over the same dir: 0.7 s.
    """

    def test_finds_a_matching_file(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "A Task.md")
            with open(path, "w", encoding="utf-8") as fh:
                fh.write("---\nclaude_session_id: abc-123\nstatus: completed\n---\n")
            own, handed, error = cw._grep_task("abc-123", [d])
            self.assertIsNotNone(own, "the matcher missed a task that is plainly there")
            self.assertEqual(own[0], path)
            self.assertIsNone(handed)
            self.assertIsNone(error, "a successful search reports no error")

    def test_prefers_ripgrep_when_it_is_installed(self):
        seen = {}

        class _Done:
            stdout = ""
            returncode = 1

        def fake_run(argv, **kw):
            seen["argv"] = argv
            return _Done()

        orig_which, orig_run = cw.shutil.which, cw.subprocess.run
        cw.shutil.which = lambda name: "/opt/homebrew/bin/rg" if name == "rg" else None
        cw.subprocess.run = fake_run
        try:
            cw._grep_task("sid", ["/tmp"])
        finally:
            cw.shutil.which, cw.subprocess.run = orig_which, orig_run
        self.assertEqual(seen["argv"][0], "rg", seen["argv"])

    def test_falls_back_to_grep_without_ripgrep(self):
        seen = {}

        class _Done:
            stdout = ""
            returncode = 1

        def fake_run(argv, **kw):
            seen["argv"] = argv
            return _Done()

        orig_which, orig_run = cw.shutil.which, cw.subprocess.run
        cw.shutil.which = lambda name: None
        cw.subprocess.run = fake_run
        try:
            cw._grep_task("sid", ["/tmp"])
        finally:
            cw.shutil.which, cw.subprocess.run = orig_which, orig_run
        self.assertEqual(seen["argv"][0], "grep", seen["argv"])

    def test_a_partial_read_that_found_the_task_still_finds_it(self):
        # ⚠️ `grep -rl` can exit ≥ 2 AND have printed every match it found before the
        # error. Discarding that stdout would lose a task that is plainly there — the
        # very failure the exit-code check exists to prevent, reached from the other side.
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "A Task.md")
            with open(path, "w", encoding="utf-8") as fh:
                fh.write("---\nclaude_session_id: abc-123\nstatus: completed\n---\n")

            class _Done:
                stdout = path + "\n"
                returncode = 2

            orig_run = cw.subprocess.run
            cw.subprocess.run = lambda argv, **kw: _Done()
            try:
                own, handed, error = cw._grep_task("abc-123", [d])
            finally:
                cw.subprocess.run = orig_run
        self.assertIsNotNone(own, "a partial read that carries the match is still a match")
        self.assertEqual(own[0], path)
        self.assertIsNone(handed)
        self.assertIsNone(error, "a found task outranks the search's exit code")

    def test_a_failed_search_with_no_match_reports_an_error(self):
        class _Done:
            stdout = ""
            returncode = 2

        orig_run = cw.subprocess.run
        cw.subprocess.run = lambda argv, **kw: _Done()
        try:
            own, handed, error = cw._grep_task("abc-123", ["/tmp"])
        finally:
            cw.subprocess.run = orig_run
        self.assertIsNone(own)
        self.assertIsNone(handed)
        self.assertIsNotNone(error, "no match plus a failed search is not an absence")


class TestFleetTaskDirs(unittest.TestCase):
    """⚠️ An absence proof must be as WIDE as the population it quantifies over.

    `task_dirs_for` answers from `vault-cli` config, so a vault missing from that config
    contributes nothing and its sessions look unanchored — while the fleet sweep, which
    decides what may be closed, probes every vault under the Obsidian root. A close taken
    over the narrower set kills a live anchored tab.
    """

    def test_includes_an_unconfigured_vault_under_the_root(self):
        with tempfile.TemporaryDirectory() as root:
            vault = os.path.join(root, "unconfigured-vault", "25 Tasks")
            os.makedirs(vault)
            with mock.patch.object(cw, "_vault_config", return_value={}):
                dirs = cw.fleet_task_dirs("/tmp/nowhere", root)
        self.assertIn(vault, dirs)

    def test_find_task_checked_finds_a_task_in_an_unconfigured_vault(self):
        with tempfile.TemporaryDirectory() as root:
            vault = os.path.join(root, "unconfigured-vault", "25 Tasks")
            os.makedirs(vault)
            path = os.path.join(vault, "A Task.md")
            with open(path, "w", encoding="utf-8") as fh:
                fh.write("---\nclaude_session_id: abc-123\nstatus: completed\n---\n")
            with mock.patch.object(cw, "_vault_config", return_value={}):
                task, error = cw.find_task_checked("abc-123", "/tmp/nowhere", root)
        self.assertIsNotNone(
            task, "an unconfigured vault's task must not read as absent"
        )
        self.assertEqual(task[0], path)
        self.assertIsNone(error)


if __name__ == "__main__":
    unittest.main()
