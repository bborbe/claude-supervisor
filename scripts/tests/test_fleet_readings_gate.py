#!/usr/bin/env python3
"""Tests for scripts/fleet-readings-gate.py.

The load-bearing properties, in the order the criteria grade them:

1. **An unrelated write does not move the digest** — a `# Progress` append, a
   `metrics_sessions` timestamp, a `progress_hash` bump. Without this the gate fires on
   every write and the readings block is never skipped.
2. **Every reading's input moves it** — one assertion per source in the gate's coverage
   table: task fields, the approval age bucket, goal/topic/objective pages, plan pages,
   manager records, dismissals, plugin state, live membership, entrypoints, service
   state, the alert firing set, capacity and the calendar day. One assertion per source,
   never a single "something changed" test: a digest that hashed the whole tree passes
   that and fails property 1.
3. **Fail-open** — a missing, unreadable or non-object state file reports `CHANGE`; an
   unreadable tasks dir is a failure with nothing on stdout.
4. **The frozen-file threshold rides beside the digest** — `--frozen-crossing` forces
   `CHANGE` on an otherwise unchanged tree.

Run: python3 -m unittest scripts.tests.test_fleet_readings_gate -v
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
from datetime import datetime, timezone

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
approved_at: {approved}
{extra}---
Tags: [[Task]]

---
{body}
"""

NOW = datetime(2026, 12, 10, 12, 0, tzinfo=timezone.utc)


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
        "approved": "",
        "extra": "",
        "body": "Body text.",
    }
    values.update(overrides)
    path = os.path.join(directory, f"{name}.md")
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(TASK_TEMPLATE.format(**values))
    return path


def _fake_flag_provenance(blocks):
    """Test double for `claude-wrapper flag-provenance --batch` (the Go port).

    Mirrors the predicate on the shapes this suite writes: a non-empty `approved_at`
    approves on its own; otherwise an operator/legacy flag approves, its instant read
    from `flag_set_at`. The real rule lives in `main_subcmd_flag_provenance.go`.
    """
    import re as _re

    def scalar(block, key):
        m = _re.search(r"^%s:[ \t]*(.*)$" % _re.escape(key), block or "", _re.MULTILINE)
        if not m:
            return None
        return _re.sub(r"\s+#.*$", "", m.group(1)).strip().strip("\"'")

    out = []
    for block in blocks:
        flag = (scalar(block, "flag") or "").lower() in ("true", "yes", "on", "1")
        by = scalar(block, "flag_set_by")
        admits = flag and by in ("operator", "legacy")
        approved_at = scalar(block, "approved_at")
        approved = bool(approved_at) or admits
        instant = approved_at if approved_at else ((scalar(block, "flag_set_at") or "") if admits else None)
        out.append({
            "flag_set": flag,
            "admits": admits,
            "approved": approved,
            "refusal": None if admits or not flag else "agent-set-flag",
            "approval_instant": instant,
        })
    return out


class Fixture:
    """A temp vault + the state stores the gate reads, with its module constants patched."""

    def __init__(self, mod):
        self.mod = mod
        self.tmp = tempfile.TemporaryDirectory()
        root = self.tmp.name
        self.vault = os.path.join(root, "vault")
        self.tasks = os.path.join(self.vault, "25 Tasks")
        self.goals = os.path.join(self.vault, "24 Goals")
        self.topics = os.path.join(self.vault, "23 Topics")
        self.objectives = os.path.join(self.vault, "22 Objectives")
        self.plans = os.path.join(self.vault, "60 Periodic Notes")
        self.manager = os.path.join(root, "sweep-gate")
        self.dismissed = os.path.join(root, "dismissed")
        self.sessions = os.path.join(root, "sessions")
        self.cache = os.path.join(root, "cache")
        self.installed = os.path.join(root, "installed_plugins.json")
        self.episodes = os.path.join(root, "keeper-episodes.json")
        for d in (self.tasks, self.goals, self.topics, self.objectives,
                  self.manager, self.dismissed, self.sessions):
            os.makedirs(d)
        self._saved = {}
        for attr, value in (
            ("MANAGER_STATE", self.manager),
            ("DISMISSED_DIR", self.dismissed),
            ("SESSIONS_DIR", self.sessions),
            ("DEFAULT_CACHE", self.cache),
            ("DEFAULT_INSTALLED", self.installed),
            ("KEEPER_EPISODES", self.episodes),
            ("_flag_provenance_batch", _fake_flag_provenance),
            ("_manager_state_terms", lambda vault: []),
        ):
            self._saved[attr] = getattr(mod, attr)
            setattr(mod, attr, value)
        self.write_installed("0.442.1")

    def write_installed(self, version):
        with open(self.installed, "w", encoding="utf-8") as fh:
            json.dump(
                {"plugins": {"supervisor@claude-supervisor": [
                    {"installPath": f"/x/cache/claude-supervisor/supervisor/{version}"}
                ]}},
                fh,
            )

    def marker(self, pid, version):
        d = os.path.join(self.cache, "claude-supervisor", "supervisor", version, ".in_use")
        os.makedirs(d, exist_ok=True)
        open(os.path.join(d, str(pid)), "w").close()

    def write_page(self, directory, name, fm="status: in_progress\n", body="body\n"):
        path = os.path.join(directory, f"{name}.md")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(f"---\n{fm}---\n\n{body}")

    def write_plan(self, period, key, text="plan\n"):
        d = os.path.join(self.plans, period)
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, f"{key}.md"), "w", encoding="utf-8") as fh:
            fh.write(text)

    def terms(self, records=None, entrypoints=None, **probes):
        probes.setdefault("service_probe", lambda: ["service|none"])
        probes.setdefault("alerts_probe", lambda: "alerts|clear|abc")
        probes.setdefault("capacity_probe", lambda: "capacity|target=6|below=0")
        return self.mod.collect_inputs(
            self.tasks,
            self.vault,
            NOW,
            records=[] if records is None else records,
            entrypoints={} if entrypoints is None else entrypoints,
            **probes,
        )

    def digest(self, **kwargs):
        return self.mod.digest_of(self.terms(**kwargs))

    def close(self):
        for attr, value in self._saved.items():
            setattr(self.mod, attr, value)
        self.tmp.cleanup()


class DigestPureTests(unittest.TestCase):
    def setUp(self):
        self.mod = load_module()

    def test_order_independent_and_stable(self):
        self.assertEqual(self.mod.digest_of(["a", "b"]), self.mod.digest_of(["b", "a"]))

    def test_any_term_moves(self):
        self.assertNotEqual(self.mod.digest_of(["a"]), self.mod.digest_of(["a", "b"]))

    def test_strip_churn_drops_the_metrics_block(self):
        fm = "status: in_progress\nmetrics_sessions:\n    - session_id: abc\n      started_at: x\nphase: execution"
        self.assertEqual(self.mod._strip_churn(fm), "status: in_progress\nphase: execution")

    def test_strip_churn_keeps_other_keys(self):
        fm = "status: in_progress\nprogress_hash: abc\napproved_at: 2026-01-01"
        self.assertEqual(self.mod._strip_churn(fm), "status: in_progress\napproved_at: 2026-01-01")

    def test_section_reads_to_next_heading(self):
        text = "## Goals\n[[A]]\n[[B]]\n## Other\nx\n"
        self.assertEqual(self.mod._section(text, "Goals"), "[[A]]\n[[B]]")

    def test_parse_dt_offsetless_is_utc(self):
        """An offset-less timestamp must not stay naive — subtracting it from `now`
        raises TypeError and the gate refuses every round."""
        dt = self.mod._parse_dt("2026-12-10T21:57:14.244091")
        self.assertIsNotNone(dt)
        self.assertEqual(dt.tzinfo, timezone.utc)
        self.assertIsInstance((NOW - dt).total_seconds(), float)


class InputTests(unittest.TestCase):
    def setUp(self):
        self.mod = load_module()
        self.fx = Fixture(self.mod)

    def tearDown(self):
        self.fx.close()

    # --- stability -------------------------------------------------------

    def test_body_edit_does_not_move(self):
        write_task(self.fx.tasks, "A Row")
        before = self.fx.digest()
        write_task(self.fx.tasks, "A Row", body="a worker appended progress text")
        self.assertEqual(before, self.fx.digest())

    def test_a_metrics_timestamp_does_not_move(self):
        write_task(self.fx.tasks, "A Row", session="sid")
        before = self.fx.digest()
        write_task(
            self.fx.tasks, "A Row", session="sid",
            extra="metrics_sessions:\n    - session_id: sid\n      started_at: \"2026-12-10\"\n",
        )
        self.assertEqual(before, self.fx.digest())

    def test_an_unchanged_fixture_is_stable(self):
        write_task(self.fx.tasks, "A Row")
        self.assertEqual(self.fx.digest(), self.fx.digest())

    # --- one per input source -------------------------------------------

    def test_task_status_moves(self):
        write_task(self.fx.tasks, "A Row", status="in_progress")
        before = self.fx.digest()
        write_task(self.fx.tasks, "A Row", status="completed")
        self.assertNotEqual(before, self.fx.digest())

    def test_task_membership_moves(self):
        write_task(self.fx.tasks, "A Row")
        before = self.fx.digest()
        write_task(self.fx.tasks, "B Row")
        self.assertNotEqual(before, self.fx.digest())

    def test_session_id_set_moves(self):
        write_task(self.fx.tasks, "A Row", session="one")
        before = self.fx.digest()
        write_task(self.fx.tasks, "A Row", session="two")
        self.assertNotEqual(before, self.fx.digest())

    def test_approval_bucket_crossing_moves(self):
        write_task(self.fx.tasks, "A Row", approved="2026-12-10T11:50:00Z")  # 10 min old
        early = self.fx.digest()
        # Re-evaluate 40 minutes later: the row crossed the 30-min tick.
        later = self.mod.digest_of(
            self.mod.collect_inputs(
                self.fx.tasks, self.fx.vault,
                datetime(2026, 12, 10, 12, 40, tzinfo=timezone.utc),
                records=[], entrypoints={},
                service_probe=lambda: ["service|none"],
                alerts_probe=lambda: "alerts|clear|abc",
                capacity_probe=lambda: "capacity|target=6|below=0",
            )
        )
        self.assertNotEqual(early, later)

    def test_an_unapproved_row_does_not_bucket(self):
        """A `created_date` alone is not an approval — it must not mint a bucket.

        `approved-not-started` counts only `flag_provenance.is_approved` rows; a digest
        that bucketed every dated row would fire on the 30-min tick of rows the reading
        never lists.
        """
        write_task(
            self.fx.tasks, "A Row",
            extra="created_date: 2026-12-10T11:50:00Z\n",
        )
        early = self.fx.digest()
        later = self.mod.digest_of(
            self.mod.collect_inputs(
                self.fx.tasks, self.fx.vault,
                datetime(2026, 12, 10, 12, 40, tzinfo=timezone.utc),
                records=[], entrypoints={},
                service_probe=lambda: ["service|none"],
                alerts_probe=lambda: "alerts|clear|abc",
                capacity_probe=lambda: "capacity|target=6|below=0",
            )
        )
        self.assertEqual(early, later)

    def test_task_defer_does_not_move(self):
        """A TASK's `defer_date` is noise for the six skippable readings — only the
        always-run `next-focus` reads it, so moving it must not fire the gate."""
        write_task(self.fx.tasks, "A Row", extra="defer_date: 2026-12-20\n")
        before = self.fx.digest()
        write_task(self.fx.tasks, "A Row", extra="defer_date: 2026-12-25\n")
        self.assertEqual(before, self.fx.digest())

    def test_goal_defer_moves(self):
        """A GOAL's `defer_date` IS read — `keeper-census` reads it through
        `flagged-ticks.eligible` — so it must move the digest."""
        self.fx.write_page(self.fx.goals, "G", fm="status: in_progress\ndefer_date: 2026-12-20\n")
        before = self.fx.digest()
        self.fx.write_page(self.fx.goals, "G", fm="status: in_progress\ndefer_date: 2026-12-25\n")
        self.assertNotEqual(before, self.fx.digest())

    def test_goal_page_moves(self):
        self.fx.write_page(self.fx.goals, "G", fm="status: in_progress\n")
        before = self.fx.digest()
        self.fx.write_page(self.fx.goals, "G", fm="status: completed\n")
        self.assertNotEqual(before, self.fx.digest())

    def test_page_session_id_set_moves(self):
        """A goal page's `metrics_sessions` id must move the digest even though the raw
        block is stripped as churn — keeper-census reads that id as its join."""
        self.fx.write_page(self.fx.goals, "G", fm="status: in_progress\n")
        before = self.fx.digest()
        self.fx.write_page(
            self.fx.goals, "G",
            fm="status: in_progress\nmetrics_sessions:\n    - session_id: abc\n",
        )
        self.assertNotEqual(before, self.fx.digest())

    def test_objective_page_moves(self):
        """The module docstring claims objective-page coverage; exercise it."""
        self.fx.write_page(self.fx.objectives, "O", fm="stated_share: '35.0%'\n")
        before = self.fx.digest()
        self.fx.write_page(self.fx.objectives, "O", fm="stated_share: '40.0%'\n")
        self.assertNotEqual(before, self.fx.digest())

    def test_topic_goals_section_moves(self):
        self.fx.write_page(self.fx.topics, "T", body="## Goals\n[[G]]\n")
        before = self.fx.digest()
        self.fx.write_page(self.fx.topics, "T", body="## Goals\n[[G]]\n[[H]]\n")
        self.assertNotEqual(before, self.fx.digest())

    def test_plan_page_moves(self):
        self.fx.write_plan("Weekly", "2026-W50", "## Plan\nA\n")
        before = self.fx.digest()
        self.fx.write_plan("Weekly", "2026-W50", "## Plan\nB\n")
        self.assertNotEqual(before, self.fx.digest())

    def _write_arm(self, subject, sid):
        """The live producer's shape: the INTERVAL in `.cadence`, the id in `.session`."""
        with open(os.path.join(self.fx.manager, f"{subject}.cadence"), "w") as fh:
            fh.write("900\n")
        with open(os.path.join(self.fx.manager, f"{subject}.session"), "w") as fh:
            fh.write(f"{sid}\n")

    def test_manager_record_moves(self):
        """The manager term must move on the RECORD, not on the registry.

        Holding the registry fixed and adding a `.stopped` marker isolates the manager
        term: a digest that only reacted to registry membership would pass a
        registry-only test and miss a manager stand-down entirely.
        """
        self._write_arm("goal--g", "sid")
        records = [{"sessionId": "sid", "pid": 1, "degraded": False}]
        before = self.fx.digest(records=records)
        with open(os.path.join(self.fx.manager, "goal--g.stopped"), "w") as fh:
            fh.write("")
        self.assertNotEqual(before, self.fx.digest(records=records))

    def test_manager_sleeping_moves(self):
        """`.sleeping` is a hold `manager-liveness --state` classifies, so it must move."""
        self._write_arm("goal--g", "sid")
        records = [{"sessionId": "sid", "pid": 1, "degraded": False}]
        before = self.fx.digest(records=records)
        with open(os.path.join(self.fx.manager, "goal--g.sleeping"), "w") as fh:
            fh.write("")
        self.assertNotEqual(before, self.fx.digest(records=records))

    def test_manager_sleep_expiry_moves(self):
        """A `.sleeping` marker expires by itself when the clock passes its `until`.

        No file changes at that instant, so the bit is `now < until`: an expired sleep
        reads `sleeping=0` (the same as no marker) and a live one reads `sleeping=1`.
        """
        self._write_arm("goal--g", "sid")
        records = [{"sessionId": "sid", "pid": 1, "degraded": False}]
        sleep_path = os.path.join(self.fx.manager, "goal--g.sleeping")
        with open(sleep_path, "w") as fh:
            fh.write("2026-12-10T13:00:00Z\n")   # still asleep at NOW (12:00Z)
        asleep = self.fx.digest(records=records)
        with open(sleep_path, "w") as fh:
            fh.write("2026-12-10T11:00:00Z\n")   # expired before NOW
        expired = self.fx.digest(records=records)
        self.assertNotEqual(asleep, expired)
        os.remove(sleep_path)
        self.assertEqual(expired, self.fx.digest(records=records))

    def _write_episode(self, since, item="card-1", day=0):
        with open(self.fx.episodes, "w", encoding="utf-8") as fh:
            json.dump({"red": {"since": since, "item": item, "day": day}}, fh)

    def test_keeper_episode_day_boundary_moves(self):
        """The re-ask round is a rendered change with no field moving: only the clock.

        `keeper-census` re-posts once per episode-day, so the digest must flip when the
        day counter crosses — otherwise the skip swallows the round that re-asks.
        """
        since = NOW.timestamp() - 86400 - 1  # already one whole day past `since`
        self._write_episode(since)
        before = self.fx.digest()
        self._write_episode(since - 86400)   # one day further back: day counter +1
        self.assertNotEqual(before, self.fx.digest())

    def test_keeper_episode_item_and_since_do_not_move(self):
        """The card id and the raw `since` churn on every post, so neither is hashed.

        `since` is varied by ten minutes, which stays inside the same episode-day, so the
        only thing that could move the digest is `since` itself — the claim this pins.
        """
        since = NOW.timestamp() - 3600
        self._write_episode(since, item="card-1")
        before = self.fx.digest()
        self._write_episode(since, item="card-2")
        self.assertEqual(before, self.fx.digest())
        self._write_episode(since - 600, item="card-1")
        self.assertEqual(before, self.fx.digest())

    def test_keeper_episode_start_moves(self):
        """A red episode starting is a render change (`none` → `day=0`), so it moves."""
        before = self.fx.digest()
        self._write_episode(NOW.timestamp(), item="card-1")
        # A fresh episode's day counter is 0 on both sides, so only the term's presence
        # changes — and `none` → `day=0` is a real render change (a red census started).
        self.assertNotEqual(before, self.fx.digest())

    def test_manager_liveness_reads_the_session_file(self):
        """`live` must come from `.session`, not `.cadence`.

        The live producer writes the interval to `.cadence` and the id to `.session`.
        Assert on the manager term itself: with only the interval string alive the
        subject must read `live=0`, and with only the `.session` id alive `live=1`. A
        reader that took `.cadence`'s first line as the id inverts both. A digest
        comparison cannot isolate this — varying the live set moves the membership and
        plugin terms too, so a `.cadence`-reading regression would still change the
        digest and pass.
        """
        self._write_arm("goal--g", "sid")
        interval_alive = self.mod._manager_terms(
            [{"sessionId": "900", "pid": 1, "degraded": False}]
        )
        session_alive = self.mod._manager_terms(
            [{"sessionId": "sid", "pid": 1, "degraded": False}]
        )
        self.assertIn("manager|goal--g|live=0|stopped=0|sleeping=0", interval_alive)
        self.assertIn("manager|goal--g|live=1|stopped=0|sleeping=0", session_alive)

    def test_manager_interval_alone_does_not_move(self):
        """The `.cadence` interval is not an input any reading acts on — it must not fire."""
        self._write_arm("goal--g", "sid")
        records = [{"sessionId": "sid", "pid": 1, "degraded": False}]
        before = self.fx.digest(records=records)
        with open(os.path.join(self.fx.manager, "goal--g.cadence"), "w") as fh:
            fh.write("600\n")
        self.assertEqual(before, self.fx.digest(records=records))

    def test_dismissal_moves(self):
        before = self.fx.digest()
        with open(os.path.join(self.fx.dismissed, "x.json"), "w") as fh:
            fh.write("{}")
        self.assertNotEqual(before, self.fx.digest())

    def test_plugin_installed_moves(self):
        before = self.fx.digest()
        self.fx.write_installed("0.500.0")
        self.assertNotEqual(before, self.fx.digest())

    def test_plugin_loaded_version_moves(self):
        """A newer marker for the same pid must move the digest (loaded version changes).

        The mtimes are pinned: two markers written in the same second tie, and
        `newest_marker` breaks a tie by nothing but mtime, so an unpinned test is flaky.
        """
        self.fx.marker(pid=99, version="0.442.1")
        os.utime(
            os.path.join(self.fx.cache, "claude-supervisor", "supervisor", "0.442.1",
                         ".in_use", "99"),
            (1_700_000_000, 1_700_000_000),
        )
        records = [{"sessionId": "sid", "pid": 99, "degraded": False}]
        before = self.fx.digest(records=records)
        self.fx.marker(pid=99, version="0.441.0")
        os.utime(
            os.path.join(self.fx.cache, "claude-supervisor", "supervisor", "0.441.0",
                         ".in_use", "99"),
            (1_700_000_100, 1_700_000_100),
        )
        self.assertNotEqual(before, self.fx.digest(records=records))

    def test_plugin_session_name_moves(self):
        """A rename reorders the census render without moving `loaded` or `state`.

        The census sorts its rows by `name`, so the digest hashes it; without that, a
        renamed session changes the rendered plugin-staleness block and the skip hides it.
        """
        self.fx.marker(pid=99, version="0.442.1")
        records = [{"sessionId": "sid", "pid": 99, "degraded": False, "name": "alpha"}]
        before = self.fx.digest(records=records)
        renamed = [{"sessionId": "sid", "pid": 99, "degraded": False, "name": "beta"}]
        self.assertNotEqual(before, self.fx.digest(records=renamed))

    def test_membership_moves(self):
        before = self.fx.digest(records=[{"sessionId": "a", "pid": 1, "degraded": False}])
        after = self.fx.digest(
            records=[{"sessionId": "a", "pid": 1, "degraded": False}, {"sessionId": "b", "pid": 2, "degraded": False}]
        )
        self.assertNotEqual(before, after)

    def test_a_heartbeat_only_session_moves(self):
        """SC3's heartbeat case: a session in `session-liveness --list` that the identity
        registry does not carry must still move the digest. `records` IS that source, so
        a record with no registry entry is a real member."""
        before = self.fx.digest(records=[])
        after = self.fx.digest(
            records=[{"sessionId": "hb-only", "pid": 7, "degraded": False, "source": "heartbeat"}]
        )
        self.assertNotEqual(before, after)

    def test_partial_degradation_moves(self):
        before = self.fx.digest(records=[{"sessionId": "a", "pid": 1, "degraded": False}])
        after = self.fx.digest(records=[{"sessionId": "a", "pid": 1, "degraded": True}])
        self.assertNotEqual(before, after)

    def test_fully_degraded_is_hashed_not_refused(self):
        """The heartbeat endpoint can have no live rows for days; that is the set the
        readings render from, so it is hashed (each row `degraded|sid`) — not refused."""
        self.mod._check_degraded([{"sessionId": "a", "degraded": True},
                                  {"sessionId": "b", "degraded": True}])
        degraded = self.fx.digest(records=[{"sessionId": "a", "degraded": True}])
        healthy = self.fx.digest(records=[{"sessionId": "a", "degraded": False}])
        self.assertNotEqual(degraded, healthy)

    def test_partial_degradation_is_not_a_refusal(self):
        self.mod._check_degraded([{"sessionId": "a", "degraded": True},
                                  {"sessionId": "b", "degraded": False}])

    def test_entrypoint_moves(self):
        records = [{"sessionId": "a", "pid": 1, "degraded": False}]
        before = self.fx.digest(records=records, entrypoints={"a": "cli"})
        after = self.fx.digest(records=records, entrypoints={"a": "sdk-cli"})
        self.assertNotEqual(before, after)

    def test_service_state_moves(self):
        before = self.fx.digest(service_probe=lambda: ["service|svc|OK"])
        after = self.fx.digest(service_probe=lambda: ["service|svc|BREACH"])
        self.assertNotEqual(before, after)

    def test_alert_firing_set_moves(self):
        before = self.fx.digest(alerts_probe=lambda: "alerts|clear|abc")
        after = self.fx.digest(alerts_probe=lambda: "alerts|firing|def")
        self.assertNotEqual(before, after)

    def test_capacity_below_moves(self):
        before = self.fx.digest(capacity_probe=lambda: "capacity|target=6|below=0")
        after = self.fx.digest(capacity_probe=lambda: "capacity|target=6|below=1")
        self.assertNotEqual(before, after)

    def test_day_moves(self):
        terms_today = self.fx.terms()
        terms_tomorrow = self.mod.collect_inputs(
            self.fx.tasks, self.fx.vault,
            datetime(2026, 12, 11, 12, 0, tzinfo=timezone.utc),
            records=[], entrypoints={},
            service_probe=lambda: ["service|none"],
            alerts_probe=lambda: "alerts|clear|abc",
            capacity_probe=lambda: "capacity|target=6|below=0",
        )
        self.assertNotEqual(self.mod.digest_of(terms_today), self.mod.digest_of(terms_tomorrow))

    def test_local_day_term_is_hashed(self):
        """The UTC day misses a local-midnight date-only `defer_date` crossing."""
        terms = self.fx.terms()
        self.assertTrue(any(t.startswith("day-local|") for t in terms), terms)


class CliTests(unittest.TestCase):
    """Exit codes and the fail-open direction, through the real CLI.

    The machine's real registry, manager state and live probes are replaced with empty
    temp stores and constant probes so the verdicts are deterministic: a CLI test that
    read the live fleet would pass or fail by what happens to be running.
    """

    def setUp(self):
        self.mod = load_module()
        self.tmp = tempfile.TemporaryDirectory()
        self.tasks = os.path.join(self.tmp.name, "25 Tasks")
        self.state = os.path.join(self.tmp.name, "state.json")
        os.makedirs(self.tasks)
        write_task(self.tasks, "A Row")

        self._saved = {}
        for attr, value in (
            ("MANAGER_STATE", os.path.join(self.tmp.name, "sweep-gate")),
            ("DISMISSED_DIR", os.path.join(self.tmp.name, "dismissed")),
            ("SESSIONS_DIR", os.path.join(self.tmp.name, "sessions")),
            ("DEFAULT_CACHE", os.path.join(self.tmp.name, "cache")),
            ("DEFAULT_INSTALLED", os.path.join(self.tmp.name, "installed.json")),
            ("_service_terms", lambda: ["service|none"]),
            ("_alerts_term", lambda vault, script: "alerts|clear|abc"),
            ("_capacity_term", lambda root: "capacity|target=6|below=0"),
            ("_flag_provenance_batch", _fake_flag_provenance),
            ("_manager_state_terms", lambda vault: []),
        ):
            self._saved[attr] = getattr(self.mod, attr)
            setattr(self.mod, attr, value)

        self._saved["_live_records"] = self.mod._live_records
        self.mod._live_records = lambda: []

    def tearDown(self):
        for attr, value in self._saved.items():
            setattr(self.mod, attr, value)
        self.tmp.cleanup()

    def run_gate(self, *extra):
        argv = [
            "--tasks-dir", self.tasks,
            "--vault", self.tmp.name,
            "--state", self.state,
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
        self.run_gate()            # check -> CHANGE, writes pending
        self.run_gate("--save")    # promotes the pending digest
        rc, out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_NOCHANGE)
        self.assertEqual(out.strip(), "NOCHANGE")

    def test_save_with_no_pending_refuses(self):
        """A `--save` with no prior `--check` has nothing authorised to promote.

        Re-collecting here would record the post-readings state as seen, so the next
        round could skip a state the readings never rendered — the stale-skip class.
        """
        rc, out, err = self.run_gate("--save")
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out, "")
        self.assertIn("no pending", err)

    def test_a_failed_check_clears_a_leftover_pending(self):
        """A refused check must not leave an earlier round's pending for `--save`.

        Otherwise a later `--save` promotes a digest THIS round never checked.
        """
        # An earlier round's pending, still fresh.
        self.run_gate()  # writes pending
        self.assertTrue(os.path.exists(self.state + ".pending"))
        # Now the check refuses: the live-records probe blows up.
        self.mod._live_records = lambda: (_ for _ in ()).throw(RuntimeError("boom"))
        rc, _out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertFalse(os.path.exists(self.state + ".pending"))
        rc, _out, err = self.run_gate("--save")
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertIn("no pending", err)

    def test_check_then_save_records_the_check_digest(self):
        """A `--save` that re-derived would mark an input that moved mid-round as seen.

        The check authorises the readings against state A; a task then moves to state B
        before the save. The save must record A, so the next check sees B ≠ A and fires.
        """
        self.run_gate()  # check -> CHANGE, writes pending = digest(state A)
        write_task(self.tasks, "A Row", status="completed")  # state B, between check and save
        self.run_gate("--save")  # must promote A, not re-derive B
        rc, _out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)

    def test_save_ignores_a_stale_pending(self):
        """A crashed round's pending must never be promoted as this round's baseline.

        The pending carries its own check time; one older than the bound is ignored, the
        baseline is not advanced, and the file is cleared so it cannot be picked up later.
        """
        # Establish a baseline the only way the gate allows: a check, then the save that
        # promotes it. A bare `--save` REFUSES (no pending), so it would leave no baseline
        # and this spec would pass for the wrong reason.
        self.assertEqual(self.run_gate()[0], self.mod.EXIT_CHANGE)
        self.assertEqual(self.run_gate("--save")[0], self.mod.EXIT_NOCHANGE)
        with open(self.state + ".pending", "w", encoding="utf-8") as fh:
            json.dump({"digest": "deadbeef", "checked_at": "2020-01-01T00:00:00+00:00"}, fh)
        rc, _out, err = self.run_gate("--save")
        self.assertEqual(rc, self.mod.EXIT_NOCHANGE)
        self.assertIn("stale pending", err)
        self.assertFalse(os.path.exists(self.state + ".pending"))

    def test_a_refused_probe_is_a_failure(self):
        def boom():
            raise RuntimeError("probe refused")

        self.mod._service_terms = boom
        rc, out, err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out, "")
        self.assertIn("refused", err)

    def test_missing_state_reports_change(self):
        if os.path.exists(self.state):
            os.unlink(self.state)
        rc, out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)
        self.assertIn("no readable stored digest", out)

    def test_unreadable_state_reports_change(self):
        with open(self.state, "w", encoding="utf-8") as fh:
            fh.write("{not json")
        rc, _out, _err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_CHANGE)

    def test_valid_json_that_is_not_an_object_reports_change(self):
        for payload in ("[]", '"text"', "42", "null"):
            with self.subTest(payload=payload):
                with open(self.state, "w", encoding="utf-8") as fh:
                    fh.write(payload)
                rc, out, _err = self.run_gate()
                self.assertEqual(rc, self.mod.EXIT_CHANGE)
                self.assertIn("no readable stored digest", out)

    def test_frozen_crossing_forces_change_on_an_unchanged_tree(self):
        self.run_gate()            # check -> CHANGE, writes pending
        self.run_gate("--save")    # promote the pending digest
        rc, out, _err = self.run_gate("--frozen-crossing")
        self.assertEqual(rc, self.mod.EXIT_CHANGE)
        self.assertIn("frozen-file threshold", out)

    def test_unwritable_state_dir_is_exit_2(self):
        """An unwritable state dir is a refusal (exit 2), never a traceback."""
        blocker = os.path.join(self.tmp.name, "blocker")
        open(blocker, "w").close()
        self.state = os.path.join(blocker, "state.json")
        rc, out, err = self.run_gate()
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out, "")
        self.assertIn("refused", err)

    def test_save_store_write_failure_is_exit_2(self):
        """The `--save` store write is the same refusal contract as the pending write.

        An OSError there must exit 2 with nothing on stdout, never raise a traceback;
        the pending is kept so a retry inside its window can still promote it.
        """
        self.run_gate()  # check -> writes the pending digest

        def boom(path, digest, basis):
            raise OSError("disk full")

        self.mod._save = boom
        rc, out, err = self.run_gate("--save")
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out, "")
        self.assertIn("cannot write digest store", err)
        self.assertTrue(os.path.exists(self.state + ".pending"))

    def test_unreadable_tasks_dir_is_a_failure_with_nothing_on_stdout(self):
        argv = [
            "--tasks-dir", os.path.join(self.tmp.name, "missing"),
            "--state", self.state,
        ]
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.mod.main(argv)
        self.assertEqual(rc, self.mod.EXIT_FAILED)
        self.assertEqual(out.getvalue(), "")
        self.assertIn("not a directory", err.getvalue())

    def test_the_store_is_keyed_by_session(self):
        a = self.mod._default_state_path("aaaa")
        b = self.mod._default_state_path("bbbb")
        self.assertNotEqual(a, b)
        self.assertTrue(a.endswith("fleet-aaaa.json"))
        self.assertTrue(b.endswith("fleet-bbbb.json"))

    def test_an_empty_session_still_yields_a_distinct_store(self):
        self.assertTrue(self.mod._default_state_path("").endswith("fleet-unkeyed.json"))

    def test_script_runs_as_a_subprocess(self):
        """The file is executable as a script, not only importable.

        Its probes read the real machine, so the verdict is either `CHANGE` (a first
        run) or `EXIT_FAILED` (a probe that could not complete — still fail-open); the
        assertion is that it exits on the contract, never on a traceback.
        """
        result = subprocess.run(
            [
                sys.executable, _SCRIPT,
                "--tasks-dir", self.tasks,
                "--vault", self.tmp.name,
                "--state", self.state,
                "--alerts-script", os.path.join(self.tmp.name, "missing-alerts.sh"),
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertIn(result.returncode, (self.mod.EXIT_CHANGE, self.mod.EXIT_FAILED))
        self.assertNotIn("Traceback", result.stderr)


class LegacyDigestFallback(unittest.TestCase):
    """The digest store moved off ~/.claude/state; a manager's first round after
    the move still compares against its own previous digest."""

    def setUp(self):
        self.mod = load_module()
        self.fx = Fixture(self.mod)
        self.tasks = self.fx.tasks
        write_task(self.tasks, "A Row")
        self._saved = {}
        for attr, value in (
            ("_live_records", lambda: []),
            ("_service_terms", lambda: ["service|none"]),
            ("_alerts_term", lambda vault, script: "alerts|clear|abc"),
            ("_capacity_term", lambda root: "capacity|target=6|below=0"),
            ("_manager_state_terms", lambda vault: []),
        ):
            self._saved[attr] = getattr(self.mod, attr)
            setattr(self.mod, attr, value)

    def tearDown(self):
        for attr, value in self._saved.items():
            setattr(self.mod, attr, value)
        self.fx.close()

    def _baseline(self, path):
        """Establish a stored digest the only way the gate allows: check, then save."""
        with redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
            rc = self.mod.main(["--tasks-dir", self.tasks, "--state", path])
        self.assertEqual(self.mod.EXIT_CHANGE, rc)
        with redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
            rc = self.mod.main(["--tasks-dir", self.tasks, "--state", path, "--save"])
        self.assertEqual(self.mod.EXIT_NOCHANGE, rc)

    def test_reads_the_legacy_digest_when_the_default_store_has_none(self):
        from unittest import mock
        legacy_dir = os.path.join(self.fx.tmp.name, "legacy-readings")
        current_dir = os.path.join(self.fx.tmp.name, "current-readings")
        os.makedirs(legacy_dir)
        session = "fleet-session-1"
        legacy_path = os.path.join(legacy_dir, f"fleet-{session}.json")
        self._baseline(legacy_path)

        out = io.StringIO()
        with mock.patch.object(self.mod, "DEFAULT_STATE_DIR", current_dir), \
             mock.patch.object(self.mod, "LEGACY_STATE_DIR", legacy_dir), \
             redirect_stdout(out), redirect_stderr(io.StringIO()):
            rc = self.mod.main([
                "--tasks-dir", self.tasks, "--session", session,
            ])
        self.assertEqual(self.mod.EXIT_NOCHANGE, rc)
        self.assertEqual("NOCHANGE", out.getvalue().strip())

    def test_an_explicit_state_path_does_not_read_the_legacy_digest(self):
        from unittest import mock
        legacy_dir = os.path.join(self.fx.tmp.name, "legacy-readings")
        current_dir = os.path.join(self.fx.tmp.name, "current-readings")
        os.makedirs(legacy_dir)
        session = "fleet-session-2"
        legacy_path = os.path.join(legacy_dir, f"fleet-{session}.json")
        self._baseline(legacy_path)
        out = io.StringIO()
        with mock.patch.object(self.mod, "DEFAULT_STATE_DIR", current_dir), \
             mock.patch.object(self.mod, "LEGACY_STATE_DIR", legacy_dir), \
             redirect_stdout(out), redirect_stderr(io.StringIO()):
            rc = self.mod.main([
                "--tasks-dir", self.tasks, "--session", session,
                "--state", os.path.join(current_dir, "explicit.json"),
            ])
        self.assertEqual(self.mod.EXIT_CHANGE, rc)


class ServiceTermsTests(unittest.TestCase):
    """`_service_terms` reads `claude-wrapper service-guard --json`."""

    def setUp(self):
        self.mod = load_module()
        self.tmp = tempfile.TemporaryDirectory()
        self.config = os.path.join(self.tmp.name, "service-guard.json")
        self._write_config("T")
        self._saved = self.mod.SERVICE_CONFIG
        self.mod.SERVICE_CONFIG = self.config

    def tearDown(self):
        self.mod.SERVICE_CONFIG = self._saved
        self.tmp.cleanup()

    def _write_config(self, task):
        with open(self.config, "w", encoding="utf-8") as fh:
            json.dump([{"label": "svc", "vault": "v", "task": task}], fh)

    def _run(self, payload, rc):
        from unittest import mock
        proc = subprocess.CompletedProcess(
            ["service-guard"], rc, stdout=json.dumps(payload), stderr=""
        )
        with mock.patch.object(self.mod.subprocess, "run", return_value=proc):
            return self.mod._service_terms()

    def test_unknown_exit_one_is_a_state_not_a_refusal(self):
        """`service-guard` exits 1 when a reading is UNKNOWN — a hashed state, not a refusal.

        Raising on the exit code made the gate refuse on every round a single service
        was unmeasurable, so the skip never fired.
        """
        terms = self._run(
            {"readings": [{"label": "svc", "state": "UNKNOWN"}], "outcomes": []}, 1
        )
        self.assertIn("service|svc|UNKNOWN|v|T", terms)

    def test_config_refusal_raises(self):
        with self.assertRaises(RuntimeError):
            self._run({"readings": [], "outcomes": [], "error": "bad config"}, 1)

    def test_owning_row_change_moves_the_term(self):
        """A config edit that points a breach at another task changes `--apply`'s row."""
        before = self._run({"readings": [{"label": "svc", "state": "BREACH"}], "outcomes": []}, 0)
        self._write_config("Other Task")
        after = self._run({"readings": [{"label": "svc", "state": "BREACH"}], "outcomes": []}, 0)
        self.assertNotEqual(before, after)

    def test_failed_reopen_outcome_moves_the_term(self):
        """A failed `--apply` reopen is the action the next round must retry."""
        before = self._run(
            {"readings": [{"label": "svc", "state": "BREACH"}], "outcomes": []}, 0
        )
        after = self._run(
            {"readings": [{"label": "svc", "state": "BREACH"}],
             "outcomes": ["service-guard: svc REOPEN FAILED — boom"]}, 0
        )
        self.assertNotEqual(before, after)

    def test_manager_state_terms_hash_only_the_state_token(self):
        """The derived state token is hashed; the detail's live `age=` churns."""
        from unittest import mock
        goal_dir = os.path.join(self.tmp.name, "24 Goals")
        os.makedirs(goal_dir, exist_ok=True)
        with open(os.path.join(goal_dir, "Some Goal.md"), "w", encoding="utf-8") as fh:
            fh.write("---\nstatus: in_progress\n---\n")
        proc = subprocess.CompletedProcess(
            ["manager-liveness"], 0,
            stdout="STALE\tgoal--some-goal\tage=99999s limit=1080s\n", stderr="",
        )
        with mock.patch.object(self.mod.subprocess, "run", return_value=proc):
            terms = self.mod._manager_state_terms(self.tmp.name)
        self.assertEqual(["mgr-state|goal|Some Goal|STALE"], terms)

    def test_manager_state_terms_cover_every_goal_and_topic_page(self):
        """The parallel state collector yields one term per goal and topic page."""
        from unittest import mock
        goal_dir = os.path.join(self.tmp.name, "24 Goals")
        topic_dir = os.path.join(self.tmp.name, "23 Topics")
        os.makedirs(goal_dir, exist_ok=True)
        os.makedirs(topic_dir, exist_ok=True)
        for directory, name in (
            (goal_dir, "Goal A"), (goal_dir, "Goal B"), (topic_dir, "Topic A"),
        ):
            with open(os.path.join(directory, name + ".md"), "w", encoding="utf-8") as fh:
                fh.write("---\nstatus: in_progress\n---\n")
        proc = subprocess.CompletedProcess(
            ["manager-liveness"], 0, stdout="WORKING\tx\tage=1s\n", stderr="",
        )
        with mock.patch.object(self.mod.subprocess, "run", return_value=proc):
            terms = self.mod._manager_state_terms(self.tmp.name)
        self.assertEqual(
            sorted([
                "mgr-state|goal|Goal A|WORKING",
                "mgr-state|goal|Goal B|WORKING",
                "mgr-state|topic|Topic A|WORKING",
            ]),
            sorted(terms),
        )


STUB_WRAPPER = """#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as fh:
    fh.write(json.dumps(args) + "\\n")
if not args or args[0] != "next-focus":
    sys.exit(2)
if "--gate-plan-paths" in args:
    vault = args[args.index("--vault") + 1]
    keys = {"weekly": "2026-W43", "monthly": "2026-10", "quarterly": "2026-Q4", "yearly": "2026"}
    paths = {p: os.path.join(vault, "60 Periodic Notes", p.capitalize(), k + ".md")
             for p, k in keys.items()}
    print(json.dumps({"period_keys": keys, "plan_paths": paths}))
elif "--gate-alerts" in args:
    print(os.environ.get("STUB_ALERTS", '{"state": "firing", "lines": ["B", "A"]}'))
elif "--gate-capacity" in args:
    print(os.environ.get("STUB_CAPACITY", '{"live": 3, "target": 6, "source": "scripts"}'))
else:
    sys.exit(2)
"""


class NextFocusGateWiringTests(unittest.TestCase):
    """The gate reaches next-focus's four helpers through the Go binary, not Python.

    `_plan_terms`, `_alerts_term` and `_capacity_term` used to `_load` the deleted
    Python ranking script and call `period_keys`/`plan_path`/`read_alerts`/
    `read_capacity` in-process. Those
    functions live in `claude-wrapper next-focus` now, so the gate must execute the
    binary (the `CLAUDE_WRAPPER_BIN` seam) — a gate that kept an inline Python copy
    would pass the before/after digest diff while the Python never reached Go.
    """

    def setUp(self):
        self.mod = load_module()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.stub = os.path.join(self.tmp.name, "claude-wrapper")
        with open(self.stub, "w", encoding="utf-8") as fh:
            fh.write(STUB_WRAPPER)
        os.chmod(self.stub, 0o755)
        self.log = os.path.join(self.tmp.name, "calls.log")
        self._saved_env = {k: os.environ.get(k) for k in
                           ("CLAUDE_WRAPPER_BIN", "STUB_LOG", "STUB_ALERTS", "STUB_CAPACITY")}
        os.environ["CLAUDE_WRAPPER_BIN"] = self.stub
        os.environ["STUB_LOG"] = self.log

    def tearDown(self):
        for key, value in self._saved_env.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    def calls(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log, encoding="utf-8") as fh:
            return [json.loads(line) for line in fh if line.strip()]

    def test_plan_terms_invoke_the_go_binary(self):
        terms = self.mod._plan_terms(self.tmp.name, NOW)
        self.assertEqual(terms, [
            "plan|weekly|2026-W43|absent",
            "plan|monthly|2026-10|absent",
            "plan|quarterly|2026-Q4|absent",
            "plan|yearly|2026|absent",
        ])
        self.assertEqual(len(self.calls()), 1, self.calls())
        call = self.calls()[0]
        self.assertEqual(call[:2], ["next-focus", "--gate-plan-paths"])
        self.assertIn("--vault", call)
        self.assertIn(NOW.isoformat(), call)

    def test_alerts_term_invokes_the_go_binary(self):
        term = self.mod._alerts_term(self.tmp.name, None)
        expected = "alerts|firing|" + self.mod._sha("A\nB")
        self.assertEqual(term, expected)
        call = self.calls()[-1]
        self.assertEqual(call[:2], ["next-focus", "--gate-alerts"])
        self.assertNotIn("--alerts-script", call)

    def test_alerts_term_passes_an_alerts_script_override(self):
        self.mod._alerts_term(self.tmp.name, "/outside/alerts.sh")
        call = self.calls()[-1]
        self.assertIn("--alerts-script", call)
        self.assertEqual(call[call.index("--alerts-script") + 1], "/outside/alerts.sh")

    def test_capacity_term_invokes_the_go_binary(self):
        term = self.mod._capacity_term("/some/plugin")
        self.assertEqual(term, "capacity|target=6|below=1")
        call = self.calls()[-1]
        self.assertEqual(call[:2], ["next-focus", "--gate-capacity"])
        self.assertEqual(call[call.index("--plugin") + 1], "/some/plugin")

    def test_capacity_term_hashes_unknown_as_a_state(self):
        os.environ["STUB_CAPACITY"] = '{"live": null, "target": null, "source": "unknown"}'
        self.assertEqual(self.mod._capacity_term("/some/plugin"), "capacity|unknown")

    def test_terms_fail_loudly_when_the_binary_is_missing(self):
        os.environ["CLAUDE_WRAPPER_BIN"] = os.path.join(self.tmp.name, "no-such-wrapper")
        with self.assertRaises(RuntimeError):
            self.mod._plan_terms(self.tmp.name, NOW)
        with self.assertRaises(RuntimeError):
            self.mod._alerts_term(self.tmp.name, None)
        with self.assertRaises(RuntimeError):
            self.mod._capacity_term("/some/plugin")

    def test_the_gate_no_longer_loads_next_focus_py(self):
        with open(_SCRIPT, encoding="utf-8") as fh:
            source = fh.read()
        self.assertNotIn("next-focus" + ".py", source)
        for name in ("period_keys", "plan_path", "read_alerts", "read_capacity"):
            self.assertNotIn("def " + name, source, name)
        self.assertIn("next-focus", source)


if __name__ == "__main__":
    unittest.main()
