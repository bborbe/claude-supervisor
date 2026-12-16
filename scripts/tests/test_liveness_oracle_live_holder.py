#!/usr/bin/env python3
"""`_holder_gate` — a live process holding a session outranks a missing or dead record.

⚠️ **The population, and why it needs its own suite.** Every other ABSENT licence in
`liveness-oracle.py` asks the endpoint, the identity registry, or the transcript. None of them
asks the process table, and the registry's `alive` is a statement about the RECORD's pid: a
record that is missing (a session resumed before its entry was rewritten) or whose pid the OS
recycled reads as death for a session that is still running. Measured 2026-12-01:
`--check 4202db3e-…` answered ABSENT while pid 64531 ran `claude --resume 4202db3e-…`, and
`4046cac2` showed the same split.

The two directions are asserted independently on purpose:

  * SC1 — a fixture of that exact shape (missing or `alive: False` record, quiet transcript) with
    a live `--resume <sid>` holder reads LIVE, and the SAME fixture with a completed scan that
    finds no holder reads ABSENT. That pair is the discriminator: the second reading is what the
    registry-only build printed for the first fixture.
  * SC2 — the two ABSENT shapes keep distinct wordings, so a reader can tell "no record" from
    "record present, holder dead".
  * SC3 — a genuinely gone session still reads ABSENT, so a blanket UNKNOWN cannot pass.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import io
import json
import os
import tempfile
import time
import unittest
from contextlib import redirect_stderr, redirect_stdout

from endpoint_fixture import FixtureEndpoint, dead_url, row as heartbeat_row

_HERE = os.path.dirname(os.path.abspath(__file__))

LIVE, ABSENT, UNKNOWN, AMBIGUOUS = 0, 1, 2, 3

# A pid beyond this OS's range, so `session-identity.read_registry` computes `alive: False` from
# a fixture record without a real process — the recycled-pid shape.
DEAD_PID = 4194303

# Five times `TRANSCRIPT_RECENT_SECONDS`, so the transcript cannot keep UNKNOWN.
DEAD_TRANSCRIPT_IDLE_SECONDS = 600


def load():
    spec = importlib.util.spec_from_file_location(
        "session_liveness", os.path.join(os.path.dirname(_HERE), "liveness-oracle.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class LiveHolder(unittest.TestCase):
    def setUp(self):
        self.m = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.registry = os.path.join(self.tmp.name, "registry")
        os.makedirs(self.registry)
        self._prior_cache_env = os.environ.get("SUPERVISOR_START_CACHE")
        os.environ["SUPERVISOR_START_CACHE"] = os.path.join(self.tmp.name, "starts.json")
        self.config = os.path.join(self.tmp.name, "config")
        os.makedirs(os.path.join(self.config, "projects", "-some-project"))
        self._prior_config_env = os.environ.get("CLAUDE_CONFIG_DIR")
        os.environ["CLAUDE_CONFIG_DIR"] = self.config
        # The wrapper oracle is the verdict source in production; isolated to a dead port so
        # this suite exercises the store read (`_check`) the fixture stubs, not the local
        # daemon's live fleet — a real session id would otherwise decide the fixture's verdict.
        self._prior_oracle_env = os.environ.get("WRAPPER_LIVENESS_ORACLE_URL")
        os.environ["WRAPPER_LIVENESS_ORACLE_URL"] = dead_url()

    def tearDown(self):
        if self._prior_config_env is None:
            os.environ.pop("CLAUDE_CONFIG_DIR", None)
        else:
            os.environ["CLAUDE_CONFIG_DIR"] = self._prior_config_env
        if self._prior_cache_env is None:
            os.environ.pop("SUPERVISOR_START_CACHE", None)
        else:
            os.environ["SUPERVISOR_START_CACHE"] = self._prior_cache_env
        if self._prior_oracle_env is None:
            os.environ.pop("WRAPPER_LIVENESS_ORACLE_URL", None)
        else:
            os.environ["WRAPPER_LIVENESS_ORACLE_URL"] = self._prior_oracle_env
        self.tmp.cleanup()

    def plant(self, session_id, pid=DEAD_PID, **extra):
        rec = {"sessionId": session_id, "pid": pid, "name": "synth", "status": "busy"}
        rec.update(extra)
        with open(os.path.join(self.registry, "%s.json" % session_id), "w", encoding="utf-8") as fh:
            json.dump(rec, fh)

    def transcript(self, session_id, idle_seconds, project="-some-project"):
        directory = os.path.join(self.config, "projects", project)
        os.makedirs(directory, exist_ok=True)
        path = os.path.join(directory, "%s.jsonl" % session_id)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        then = time.time() - idle_seconds
        os.utime(path, (then, then))
        return path

    def table(self, *entries):
        """A synthetic `ps` table: `(pid, command)` pairs, or `None` for an unreadable table."""
        if entries == (None,):
            self.m._ps_table = lambda: None
        else:
            rows = list(entries)
            self.m._ps_table = lambda: rows

    def check(self, session_id, rows):
        out, err = io.StringIO(), io.StringIO()
        with FixtureEndpoint(rows) as fx, redirect_stdout(out), redirect_stderr(err):
            rc = self.m.main(["--check", session_id, "--endpoint", fx.url, "--dir", self.registry])
        return rc, out.getvalue() + err.getvalue()

    # ---- SC1: a live holder outranks a missing record --------------------------------

    def test_missing_record_with_a_live_holder_reads_live(self):
        """The 2026-12-01 shape: no registry entry, a stale row, a quiet transcript, a live pid."""
        sid = "4202db3e-1268-4253-aff4-40e0ce1ff888"
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(("64531", "claude --resume %s --dangerously-skip-permissions" % sid))
        rc, out = self.check(sid, [heartbeat_row(sid, live=False, age_seconds=900)])
        self.assertEqual(rc, LIVE, out)
        self.assertIn("64531", out)

    def test_dead_record_with_a_live_holder_reads_live(self):
        """`alive: False` plus a quiet transcript is not death when a live pid holds the id."""
        sid = "4046cac2-1111-2222-3333-444455556666"
        self.plant(sid)
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(("70001", "claude --resume %s" % sid))
        rc, out = self.check(sid, [])
        self.assertEqual(rc, LIVE, out)

    def test_the_same_fixture_with_no_holder_reads_absent(self):
        """The discriminator: the registry-only answer for the fixture above was ABSENT.

        ⚠️ **This is the pair that proves the fix, not a happy-path check.** Both cases share
        every input except the process table, so only the table can explain the difference.
        """
        sid = "4202db3e-1268-4253-aff4-40e0ce1ff889"
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table()
        rc, out = self.check(sid, [heartbeat_row(sid, live=False, age_seconds=900)])
        self.assertEqual(rc, ABSENT, out)

    def test_a_resume_equals_form_is_read(self):
        """`--resume=<sid>` is the same fact as `--resume <sid>`."""
        sid = "beefcafe-1111-2222-3333-444455556666"
        self.plant(sid)
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(("80001", "claude --resume=%s" % sid))
        rc, out = self.check(sid, [])
        self.assertEqual(rc, LIVE, out)

    def test_a_session_id_form_is_read(self):
        """`--session-id <sid>` is the headless spawn form and holds the session just the same."""
        sid = "feedface-1111-2222-3333-444455556666"
        self.plant(sid)
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(("81001", "claude --print --session-id %s --permission-mode acceptEdits" % sid))
        rc, out = self.check(sid, [])
        self.assertEqual(rc, LIVE, out)

    def test_an_unreadable_table_is_unknown_never_absent(self):
        """A wedged `ps` must not become permission to resume."""
        sid = "deadbeef-1111-2222-3333-444455556666"
        self.plant(sid)
        self.transcript(sid, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(None)
        rc, out = self.check(sid, [])
        self.assertEqual(rc, UNKNOWN, out)

    def test_a_prefix_held_by_two_sessions_is_ambiguous(self):
        """A prefix that names two live holders is a refusal, not a guess."""
        prefix = "aaaa1111"
        self.plant(prefix + "-1111-2222-3333-444455556666")
        self.transcript(prefix + "-1111-2222-3333-444455556666", DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.table(
            ("90001", "claude --resume %s-aaaa-bbbb" % prefix),
            ("90002", "claude --resume %s-cccc-dddd" % prefix),
        )
        rc, out = self.check(prefix, [])
        self.assertEqual(rc, AMBIGUOUS, out)

    # ---- SC2: the two ABSENT shapes keep distinct wordings ---------------------------

    def test_the_two_absent_shapes_carry_different_wordings(self):
        no_record = "c0ffee00-1111-2222-3333-444455556666"
        dead_record = "c0ffee01-1111-2222-3333-444455556666"
        self.transcript(no_record, DEAD_TRANSCRIPT_IDLE_SECONDS)
        self.plant(dead_record)
        self.transcript(dead_record, DEAD_TRANSCRIPT_IDLE_SECONDS)

        self.table()
        rc_missing, out_missing = self.check(
            no_record, [heartbeat_row(no_record, live=False, age_seconds=900)]
        )
        rc_dead, out_dead = self.check(dead_record, [])

        self.assertEqual(rc_missing, ABSENT, out_missing)
        self.assertEqual(rc_dead, ABSENT, out_dead)
        self.assertIn("no identity-registry record", out_missing)
        self.assertIn("holds", out_dead)
        self.assertIn("as dead", out_dead)
        self.assertNotEqual(out_missing.strip(), out_dead.strip())
        # Both name the scan, so a reader knows ABSENT followed a completed one.
        self.assertIn("no live process holds", out_missing)
        self.assertIn("no live process holds", out_dead)


if __name__ == "__main__":
    unittest.main()
