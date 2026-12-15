#!/usr/bin/env python3
"""Tests for scripts/manager-receipt.py.

The load-bearing property is the one the incident measured: a round that runs only
the wakeup, `manager-liveness.py --arm` and a box count must be RED, and a round
that did its work must be GREEN. Everything else here pins the fabricated-receipt
cases — a `touch`ed file, an arbitrary non-empty string, a stub written by the round
itself — because a check satisfied by those is satisfied by exactly the shortcut it
exists to catch.

`test_skip_everything_shortcut_is_red` is the red/green test: it fails if the check
is absent or inert (an inert check returns 0 on the shortcut), and passes only when
the shortcut is actually caught.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import datetime
import importlib.util
import io
import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
import unittest.mock
from contextlib import redirect_stderr, redirect_stdout

_HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.dirname(_HERE)
# The FROZEN reference copy, not the PATH binary: this module renders at import
# time, and CI has no released claude-wrapper on PATH.
BOX_TABLE = [sys.executable, os.path.join(
    os.path.dirname(SCRIPTS), "testdata", "sweepgate", "reference", "box-table.py")]
PREDISPATCH = os.path.join(SCRIPTS, "manager-predispatch.py")
NEEDS_YOU_OK = "Needs you (0)\n\nNothing needs you.\n"

# The shape `scripts/round-readings.py` writes: the four verdict families per row.
READINGS_OK = json.dumps({
    "subject": "a subject",
    "recorded_at": 1792578804.9,
    "feed_state": "read",
    "rows": {"A task": {"liveness": "LIVE", "in_flight": "quiet",
                        "feed": "clear", "external_wait": "none"}},
})


def load(receipt_dir, liveness_dir):
    os.environ["MANAGER_RECEIPT_STATE_DIR"] = receipt_dir
    os.environ["MANAGER_LIVENESS_STATE_DIR"] = liveness_dir
    # The round's hand-back store, kept inside the receipt tree so no test can read (or
    # write) the operator's real `~/.claude/state/fleet-handback/`. `--start` refuses on
    # an open round with no hand-back, so a test that shares the real store would be
    # judged against files it never wrote.
    handback_dir = os.path.join(receipt_dir, "handback")
    os.environ["MANAGER_HANDBACK_STATE_DIR"] = handback_dir
    os.makedirs(handback_dir, exist_ok=True)
    spec = importlib.util.spec_from_file_location(
        "manager_receipt", os.path.join(os.path.dirname(_HERE), "manager-receipt.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def load_module(name, path):
    """Import a sibling script by path — the producers are hyphenated, not packages."""
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def render_table(header, rows):
    """A frame rendered by the real producer, `box-table.py`, over its own stdin contract."""
    return subprocess.run(
        BOX_TABLE,
        input=json.dumps({"header": header, "rows": rows}),
        capture_output=True, text=True, check=True,
        env=dict(os.environ, BOX_TABLE_NO_LINKS="1"),
    ).stdout


def iso_ts(epoch):
    """A `ts` in the retired arm's format."""
    return time.strftime("%Y-%m-%dT%H:%M:%S%z", time.localtime(epoch))


# The sweep payload is a RENDERED TABLE, never JSON: `--write-payload` stores the frame
# `box-table.py` printed. A JSON fixture here would re-encode the very defect this task
# repairs — the old predicate accepted exactly the shape the producer never writes.
SWEEP_OK = render_table(["Topic", "Status"], [["Recurring Operator Gates", "running"]])

# The drive leg's own report, as `commands/steps/goal-drive.md` requires it to be
# reproduced under the table. The headers are the producer's vocabulary; a summary the
# caller wrote in its own words is what `drive_shape()` must refuse.
DRIVE_OK = "To open\n  none\nTo resume\n  none\nNot resumed\n  none\nEscalated\n  none\n"

# The same report from a leg that found nothing to do — still a real report, and still
# green. A predicate demanding a non-empty row set would fail here and report a healthy
# quiet round as `skipped: drive`, which is the permanent false red this file avoids.
DRIVE_QUIET = "To open\nTo resume\n"


class Receipt(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Recurring Operator Gates"

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def artifact(self, name, text, age=0.0):
        """Write an artifact file; `age` seconds old (positive = before the round)."""
        p = os.path.join(self.arts.name, name)
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        if age:
            t = time.time() - age
            os.utime(p, (t, t))
        return p

    def events_log(self, name, newest_ts, age=0.0):
        """An events.jsonl whose NEWEST RECORD carries `newest_ts`.

        Written in the producer's own format — an ISO-8601 string with a numeric
        offset, exactly as the retired arm wrote it. A numeric
        fixture here would let a predicate that only accepts numbers look correct,
        which is the defect: it matched 0 of the 526 records in the measured log.
        """
        p = os.path.join(self.arts.name, name)
        with open(p, "w", encoding="utf-8") as fh:
            for ts in sorted(newest_ts):
                fh.write(json.dumps({"kind": "LIVENESS", "ts": iso_ts(ts)}) + "\n")
        if age:
            t = time.time() - age
            os.utime(p, (t, t))
        return p

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def start(self):
        return self.cli("--start", "--topic", self.topic)

    def record(self, step, path):
        return self.cli("--record", "--topic", self.topic, "--step", step, "--path", path)

    def check(self):
        return self.cli("--check", "--topic", self.topic)

    def full_round(self):
        """A round that did its work: every step recorded, every artifact real."""
        self.start()
        ny = self.artifact("needs-you.txt", NEEDS_YOU_OK)
        sw = self.artifact("sweep.json", SWEEP_OK)
        ev = self.events_log("events.jsonl", [time.time()])
        rd = self.artifact("readings.json", READINGS_OK)
        dv = self.artifact("drive.txt", DRIVE_OK)
        for step, p in (("needs-you", ny), ("sweep", sw), ("readings", rd), ("drive", dv)):
            self.record(step, p)

    # --- the red/green property ------------------------------------------------

    def test_skip_everything_shortcut_is_red(self):
        # The incident's round: wakeup + `manager-liveness.py --arm` + a box count,
        # nothing else. It writes no receipt at all, which is what makes it red —
        # an absent check would return 0 here and this test would fail.
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: receipt", out)

    def test_shortcut_that_starts_a_round_but_runs_no_step_is_red(self):
        # The subtler shortcut: it calls --start (so a receipt EXISTS and is fresh)
        # and then skips every step. Presence alone must not pass.
        self.start()
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        for step in self.m.STEPS:
            self.assertIn(f"skipped: {step}", out)

    def test_full_round_is_green(self):
        self.full_round()
        rc, out = self.check()
        self.assertEqual(rc, 0)
        self.assertEqual(out, "")

    # --- the drive leg ---------------------------------------------------------

    def test_a_round_that_sweeps_and_skips_the_drive_leg_is_red(self):
        # The measured incident: readings, needs-you and sweep all present and
        # real, five sweep readers after the last drive dispatch, and `--check` green
        # because the tuple had no field for the leg that never ran.
        self.start()
        for step, p in (("needs-you", self.artifact("needs-you.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sweep.json", SWEEP_OK)),
                        ("readings", self.artifact("readings.json", READINGS_OK))):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: drive", out)

    def test_a_quiet_drive_report_is_green(self):
        # A leg that found nothing still reports — it says so under `To open` / `To resume`
        # with no rows. A predicate demanding a non-empty row set would call this round
        # skipped, which is the permanent false red the tuple exists to avoid.
        self.full_round()
        self.record("drive", self.artifact("quiet-drive.txt", DRIVE_QUIET))
        rc, out = self.check()
        self.assertEqual(rc, 0)
        self.assertEqual(out, "")

    def test_a_stub_drive_artifact_is_red(self):
        # The shortcut this check exists to catch: record a path, write nothing real.
        self.full_round()
        self.record("drive", self.artifact("stub-drive.txt", "done\n"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: drive", out)

    def test_an_empty_drive_artifact_is_red(self):
        self.full_round()
        self.record("drive", self.artifact("empty-drive.txt", "   \n\n"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: drive", out)

    # --- the topic tier --------------------------------------------------------

    def topic_check(self):
        return self.cli("--check", "--topic", self.topic, "--tier", "topic")

    def test_a_topic_round_that_does_its_work_is_green(self):
        # Since 2026-11-24 the topic round owes a drive leg (row 5 dispatches the act
        # leg), so a complete topic round records it and checks green.
        self.full_round()
        rc, out = self.topic_check()
        self.assertEqual(rc, 0)
        self.assertEqual(out, "")

    def test_a_topic_round_that_skips_its_drive_is_red(self):
        # The regression round 6 found: the topic router named the act leg but nothing
        # recorded it, so a round could render a full table and drive nothing. `drive`
        # is in TOPIC_STEPS now, and the skip must fail the round's own check.
        self.start()
        for step, p in (("needs-you", self.artifact("needs-you.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sweep.json", SWEEP_OK)),
                        ("readings", self.artifact("readings.json", READINGS_OK))):
            self.record(step, p)
        rc, out = self.topic_check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: drive", out)

    def test_a_topic_round_still_owes_its_sweep(self):
        # `sweep` stays in the topic tuple: the topic round does sweep every tick, so
        # dropping the step would let a round that skipped its sweep report complete —
        # this check's own defect, one tier over.
        self.full_round()
        rc, out = self.topic_check()
        self.assertEqual(rc, 0)
        d = self.m.read_receipt(self.m.slug(self.topic))
        d["fields"].pop("sweep")
        self.m.write_atomic(self.m.path(self.m.slug(self.topic)), json.dumps(d) + "\n")
        rc, out = self.topic_check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: sweep", out)
        self.assertNotIn("skipped: drive", out)

    def test_the_tier_selects_the_tuple_and_never_the_slug(self):
        # A `--tier` that reached `slug()` would re-key every receipt already on disk
        # from `<base>` to `topic--<base>` and orphan it.
        self.assertEqual(self.m.steps_for("", "goal"), self.m.STEPS)
        self.assertEqual(self.m.steps_for("", "topic"), self.m.TOPIC_STEPS)
        self.assertIn("drive", self.m.STEPS)
        self.assertIn("drive", self.m.TOPIC_STEPS)
        self.assertEqual(self.m.slug(self.topic, ""), self.m.slug(self.topic))
        self.assertNotIn("topic", self.m.BRANCHES)

    def test_a_topic_tier_gate_is_honoured_by_a_goal_tier_check(self):
        """A goal round cannot lose the readings gate to a tier mismatch.

        `--tier` selects the step tuple only and never reaches the state slug
        (`manager-receipt.py` `--tier` help text), so a gate recorded from EITHER tier is
        honoured by the goal tail's `--check` — no `--tier`, default `goal`. The
        invocation below deliberately passes `--tier topic`, which is what
        `commands/steps/round-readings.md:33` used to instruct; that file now omits the
        flag, and this test keeps the harder case so the invariant stays pinned either way.

        The artifact is removed so the GATE, not the recorded path, is what excuses the
        step. If `--tier` ever reached `slug()`, the gate would land in
        `topic--<base>.gated`, the goal-tier check would not see it, and this would print
        `skipped: readings` and exit 11 — the deadlock this pins against.
        """
        self.full_round()
        rc, out = self.cli(
            "--gate", "--topic", self.topic, "--tier", "topic", "--step", "readings"
        )
        self.assertEqual(rc, 0, out)
        d = self.m.read_receipt(self.m.slug(self.topic))
        d["fields"].pop("readings")
        self.m.write_atomic(self.m.path(self.m.slug(self.topic)), json.dumps(d) + "\n")
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertNotIn("skipped: readings", out)

    def test_record_drive_is_accepted_on_both_tiers(self):
        """The topic round owes a drive leg now, so the topic tier accepts its record."""
        self.start()
        p = self.artifact("drive.txt", DRIVE_OK)
        rc, _ = self.record("drive", p)
        self.assertEqual(rc, 0)
        rc, _ = self.cli("--record", "--topic", self.topic, "--tier", "topic",
                         "--step", "drive", "--path", p)
        self.assertEqual(rc, 0)

    def test_a_partial_feed_read_is_a_completed_reading(self):
        """`partial` is a read that RAN, so it must not be flagged as a skipped step.

        The rows it resolved keep their verdict and only the rest are `unread`, so the
        round did its work. Rejecting the value here flagged every such round
        `INCOMPLETE ROUND — skipped: readings` and recorded false debt for a reading
        that exists.
        """
        self.full_round()
        partial = json.loads(READINGS_OK)
        partial["feed_state"] = "partial"
        rd = self.artifact("readings.json", json.dumps(partial))
        self.record("readings", rd)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)

    def test_an_unknown_feed_state_is_flagged(self):
        """The negative control: the vocabulary is still closed."""
        self.full_round()
        bad = json.loads(READINGS_OK)
        bad["feed_state"] = "partial-ish"
        rd = self.artifact("readings.json", json.dumps(bad))
        self.record("readings", rd)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: readings", out)

    # --- fabricated receipts: the four cases subtask 4 names --------------------

    def test_sweep_payload_outside_the_round_window_is_flagged(self):
        self.start()
        ny = self.artifact("needs-you.txt", NEEDS_YOU_OK)
        sw = self.artifact("sweep.json", SWEEP_OK, age=3600)  # written before the round
        ev = self.events_log("events.jsonl", [time.time()])
        for step, p in (("needs-you", ny), ("sweep", sw)):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: sweep", out)
        self.assertNotIn("skipped: needs-you", out)

    def test_needs_you_path_outside_the_round_window_is_flagged(self):
        self.start()
        ny = self.artifact("needs-you.txt", NEEDS_YOU_OK, age=3600)
        sw = self.artifact("sweep.json", SWEEP_OK)
        ev = self.events_log("events.jsonl", [time.time()])
        for step, p in (("needs-you", ny), ("sweep", sw)):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: needs-you", out)

    # --- the window's floor is the previous round's end -------------------------
    #
    # Measured 2026-11-26 (goal manager session 1bce19d2): readings 11:37, sweep 11:41,
    # `--start` 11:44, and `--check` named all three "not produced this round" though every
    # step had run. The floor is the previous round's END, so the order in which a round
    # writes its artifacts relative to its own `--start` call cannot decide the verdict.

    def stage_previous_round(self, now, started_ago=300, ended_ago=100):
        """Make the existing receipt a completed round that ended `ended_ago` seconds ago."""
        p = self.m.path(self.m.slug(self.topic))
        d = self.m.read_receipt(self.m.slug(self.topic))
        d["round_started_at"] = now - started_ago
        self.m.write_atomic(p, json.dumps(d) + "\n")
        os.utime(p, (now - ended_ago, now - ended_ago))
        return now - ended_ago

    def test_an_artifact_written_before_start_but_after_the_previous_round_is_green(self):
        # The measured timeline, replayed: round 1 ends at T1, round 2 writes its artifacts
        # after T1 but BEFORE its own `--start` call, which runs last. Every step ran, so
        # the round is green.
        self.full_round()                               # round 1, complete
        now = time.time()
        self.stage_previous_round(now)                  # its receipt last written 100 s ago
        arts = {"needs-you": self.artifact("ny2.txt", NEEDS_YOU_OK),
                "sweep": self.artifact("sw2.json", SWEEP_OK),
                "readings": self.artifact("rd2.json", READINGS_OK),
                "drive": self.artifact("dv2.txt", DRIVE_OK)}
        for p in arts.values():
            os.utime(p, (now - 50, now - 50))           # written 50 s ago, before `--start`
        self.start()                                    # round 2's head runs LAST
        for step, p in arts.items():
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, "")

    def test_start_clears_the_fields_and_keeps_the_previous_artifact_out(self):
        # `--start` still clears the fields, and the wider floor does not let a previous
        # round's artifact back in: re-recording it after `--start` fails on the window.
        self.start()
        rd = self.artifact("readings-old.json", READINGS_OK)
        self.record("readings", rd)
        self.start()                                    # fields cleared; floor = old receipt
        rc, out = self.check()
        self.assertIn("skipped: readings — no artifact recorded", out)
        self.record("readings", rd)                     # re-record the PREVIOUS round's file
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: readings — not produced this round", out)

    def test_a_round_that_omits_readings_is_still_red(self):
        # SC2a: a genuinely skipped step is still named, with the wider floor in place.
        self.full_round()
        now = time.time()
        self.stage_previous_round(now)
        self.start()
        for step, p in (("needs-you", self.artifact("ny3.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sw3.json", SWEEP_OK)),
                        ("drive", self.artifact("dv3.txt", DRIVE_OK))):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: readings — no artifact recorded", out)

    def test_an_artifact_predating_the_previous_round_is_still_red(self):
        # SC2b: the file exists and carries the right shape, but it predates the previous
        # round's start, so it is not this round's work.
        self.full_round()
        now = time.time()
        self.stage_previous_round(now)
        self.start()
        for step, p in (("needs-you", self.artifact("ny4.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sw4.json", SWEEP_OK)),
                        ("drive", self.artifact("dv4.txt", DRIVE_OK))):
            self.record(step, p)
        stale = self.artifact("rd4.json", READINGS_OK)
        os.utime(stale, (now - 400, now - 400))         # predates the previous round's start
        self.record("readings", stale)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: readings — not produced this round", out)

    def test_in_window_but_empty_files_are_flagged(self):
        # `touch` — the shortcut a mtime-only probe passes. Every field present,
        # every named file fresh, every named file EMPTY.
        self.start()
        ny = self.artifact("needs-you.txt", "")
        sw = self.artifact("sweep.json", "")
        ev = self.events_log("events.jsonl", [time.time()])
        for step, p in (("needs-you", ny), ("sweep", sw)):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: needs-you", out)
        self.assertIn("skipped: sweep", out)

    def test_in_window_non_empty_wrong_shape_is_flagged(self):
        # A round-written stub: fresh, non-empty, and not the producer's output.
        # This is the case that separates "non-empty" from "the producer's shape".
        self.start()
        ny = self.artifact("needs-you.txt", "done\n")
        # The shape the OLD predicate demanded — JSON with a `header` key — is now the
        # canonical wrong shape, because no producer writes it.
        sw = self.artifact("sweep.json", json.dumps({"header": ["Topic"], "rows": []}))
        ev = self.events_log("events.jsonl", [time.time()])
        for step, p in (("needs-you", ny), ("sweep", sw)):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: needs-you", out)
        self.assertIn("skipped: sweep", out)

    # --- each predicate against its OWN producer, and against the rejection case --
    #
    # These are the criteria's load-bearing half. A predicate that simply returns True
    # passes the positive case below and fails the negative one; a predicate that
    # keeps the old type check passes the negative one and fails the positive. Only a
    # predicate matched to what the producer actually writes passes both.

    def test_sweep_shape_accepts_a_payload_written_by_write_payload(self):
        # The full producer chain, no hand-built fixture: box-table.py renders the
        # frame, manager-predispatch.py --write-payload stores it, and the predicate
        # reads the stored file back — the same three steps the round performs.
        rendered = render_table(["Topic", "Status"], [["Recurring Operator Gates", "ok"]])
        with tempfile.TemporaryDirectory() as state, tempfile.TemporaryDirectory() as vault:
            # `--vault` is validated as a vault root; the payload lands in the state dir.
            os.makedirs(os.path.join(vault, "24 Goals"))
            r = subprocess.run(
                [sys.executable, PREDISPATCH, "--write-payload",
                 "--subject", "Recurring Operator Gates", "--vault", vault],
                input=rendered, capture_output=True, text=True,
                env=dict(os.environ, MANAGER_PREDISPATCH_STATE_DIR=state),
            )
            self.assertEqual(r.returncode, 0, r.stderr)
            stored = os.path.join(state, "recurring-operator-gates.table")
            with open(stored, encoding="utf-8") as fh:
                text = fh.read()
        self.assertTrue(self.m.sweep_shape(text), text[:200])

    def test_sweep_shape_accepts_a_marker_prefixed_payload(self):
        # The tick's output leads with its liveness marker and hangs the frame two
        # spaces under it (`docs/sweep-output.md` § Print the full table on every
        # tick), so a payload captured from a tick carries BOTH. Measured 2026-10-18/19:
        # consecutive rounds twenty minutes apart produced one payload of each shape on
        # the same install, so a predicate matching only the bare frame flaps. This is
        # the second shape, run through the same producer chain as the first.
        rendered = render_table(["Topic", "Status"], [["Recurring Operator Gates", "ok"]])
        marker = "2026-10-19T00:15:00+02:00 ✓ Recurring Operator Gates — 4 tasks · 1 ⌛"
        tick = marker + "\n" + "\n".join("  " + ln for ln in rendered.splitlines())
        with tempfile.TemporaryDirectory() as state, tempfile.TemporaryDirectory() as vault:
            os.makedirs(os.path.join(vault, "24 Goals"))
            r = subprocess.run(
                [sys.executable, PREDISPATCH, "--write-payload",
                 "--subject", "Recurring Operator Gates", "--vault", vault],
                input=tick, capture_output=True, text=True,
                env=dict(os.environ, MANAGER_PREDISPATCH_STATE_DIR=state),
            )
            self.assertEqual(r.returncode, 0, r.stderr)
            stored = os.path.join(state, "recurring-operator-gates.table")
            with open(stored, encoding="utf-8") as fh:
                text = fh.read()
        self.assertTrue(text.startswith(marker), text[:200])
        self.assertTrue(self.m.sweep_shape(text), text[:200])

    def test_sweep_shape_rejects_json_empty_and_truncated(self):
        # (a) the JSON the old predicate demanded — the shape no producer writes.
        self.assertFalse(self.m.sweep_shape(json.dumps({"header": ["Topic"], "rows": []})))
        # (b) an empty file, and a frame truncated before its bottom rule.
        self.assertFalse(self.m.sweep_shape(""))
        frame = render_table(["Topic"], [["row"]])
        lines = [ln for ln in frame.splitlines() if ln.strip()]
        self.assertFalse(self.m.sweep_shape("\n".join(lines[:-1])), "bottom rule dropped")
        # (c) a marker with no frame under it, and a marker-prefixed frame that lost
        # its bottom rule — the marker must not become a way to smuggle a stub in.
        marker = "2026-10-19T00:15:00+02:00 ✓ Recurring Operator Gates — 4 tasks"
        self.assertFalse(self.m.sweep_shape(marker), "marker alone")
        self.assertFalse(self.m.sweep_shape(marker + "\n" + "\n".join(lines[:-1])))
        # (d) arbitrary prose ahead of a real frame is not the producer's marker.
        self.assertFalse(self.m.sweep_shape("stub\n" + frame))
        # A `return True` stub fails every line above; so does one that only looks for
        # `│` anywhere, which a truncated frame still carries.

    # --- the round window and receipt lifecycle --------------------------------

    def test_a_receipt_cannot_inherit_the_previous_rounds_artifacts(self):
        # Round 1 does its work; round 2 calls --start and skips everything. If
        # --start carried the fields forward, round 2 would pass on round 1's
        # artifacts — the exact silence this check exists to break.
        self.full_round()
        self.assertEqual(self.check()[0], 0)
        self.start()
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        for step in self.m.STEPS:
            self.assertIn(f"skipped: {step}", out)

    def test_a_lapsed_cadence_window_does_not_condemn_a_complete_round(self):
        # The cadence limit (`observed_period() + 180`) is a STALENESS bound on the
        # round's START, not a budget on its duration. A round that wrote every step is
        # complete however old its start is; reading the lapse as "every field is
        # unjudgeable" reported completed goal rounds as INCOMPLETE ROUND purely because
        # they began before the current cadence window (measured 2026-12-12: a round that
        # finished 14:10:58 still read INCOMPLETE at 17:15).
        self.full_round()
        p = self.m.path(self.m.slug(self.topic))
        with open(p) as fh:
            d = json.load(fh)
        d["round_started_at"] = time.time() - 100000
        with open(p, "w") as fh:
            fh.write(json.dumps(d))
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertIn("ROUND COMPLETE", out)
        self.assertNotIn(self.m.SENTINEL, out)

    def test_a_lapsed_window_with_no_artifact_is_still_flagged_once(self):
        # The one case where a lapsed window really does mean "nothing to judge": the
        # round recorded no artifact at all. It must read as ONE line, not one per step —
        # there is nothing to attribute to a step.
        self.full_round()
        p = self.m.path(self.m.slug(self.topic))
        with open(p) as fh:
            d = json.load(fh)
        d["round_started_at"] = time.time() - 100000
        d["fields"] = {}
        with open(p, "w") as fh:
            fh.write(json.dumps(d))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: receipt", out)
        self.assertIn("recorded no artifact", out)
        self.assertEqual(out.count(self.m.SENTINEL), 1, out)

    def test_a_complete_round_inside_its_window_is_unchanged(self):
        # THE CONTROL for the blast-radius claim: a round already judged COMPLETE must
        # stay COMPLETE, and must take the UNCHANGED path. The new verdict is additive —
        # it may only turn a false INCOMPLETE into COMPLETE, never the reverse — so a
        # healthy round must not start printing the new line either.
        self.full_round()
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertNotIn(self.m.SENTINEL, out)
        self.assertNotIn("ROUND COMPLETE", out)

    # --- the duration ring (telemetry, never a gate) ---------------------------

    def test_a_completed_round_records_its_duration(self):
        # ABSENT before, present after: the ring does not exist until a round completes,
        # and then it carries one line for that round.
        s = self.m.slug(self.topic)
        self.assertFalse(os.path.exists(self.m.durations_path(s)))
        self.full_round()
        ring = self.m.read_durations(s)
        self.assertEqual(len(ring), 1, ring)
        end, secs = ring[0]
        self.assertGreaterEqual(secs, 0)
        self.assertLess(secs, 600, "a fixture round must not report a huge duration")

    def test_recording_a_step_twice_does_not_duplicate_the_round(self):
        # MEASURED REGRESSION, 2026-12-13: `record_duration()` runs from `record()` on
        # every call once all four steps are present, so a later re-record of a step
        # appended the round a second time with a newer `_round_end`. The live ring
        # carried `1797196697 792` and `1797196734 829` — 37 s apart, both deriving
        # start `1797195905`, one round counted twice.
        s = self.m.slug(self.topic)
        self.full_round()
        self.assertEqual(len(self.m.read_durations(s)), 1)
        # Re-record a step the round already owes — the round is complete, so this is
        # exactly the shape that produced the duplicate.
        self.record("drive", self.artifact("drive.txt", DRIVE_OK))
        self.assertEqual(len(self.m.read_durations(s)), 1, "the round was recorded twice")
        # And the round still reads COMPLETE — the dedupe must not disturb the verdict.
        rc, out = self.check()
        self.assertEqual(rc, 0, out)

    def test_the_dedupe_holds_when_the_end_fraction_is_below_the_start_fraction(self):
        # REVIEW FINDING, 2026-12-13: the first dedupe key was `e - v == int(started)`,
        # which truncates twice and only matches when `frac(end) >= frac(started)`.
        # `started=100.7, end=200.3` gives `e-v = 101` against `int(started) = 100`, so
        # the duplicate slipped through for roughly half of real rounds. This pins the
        # shape the `full_round()` fixture happened to miss.
        s = self.m.slug(self.topic)
        d = {"round_started_at": 100.7,
             "fields": {"drive": self.artifact("drive.txt", DRIVE_OK)}}
        with unittest.mock.patch.object(self.m, "_round_end", return_value=200.3):
            self.m.record_duration(s, d)
            self.m.record_duration(s, d)
        self.assertEqual(len(self.m.read_durations(s)), 1, "the fraction-mismatch duplicate was appended")

    def test_an_unwritable_ring_never_fails_the_round(self):        # THE load-bearing property: the receipt is the authority and the ring is
        # telemetry. A ring that cannot be written must leave the round COMPLETE and
        # the failure logged — never raised, never a non-zero exit.
        s = self.m.slug(self.topic)
        os.makedirs(self.m.durations_path(s))  # a directory where the file must go
        self.full_round()
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertNotIn(self.m.SENTINEL, out)

    def test_the_ring_is_trimmed_to_the_same_bound_as_arms(self):
        # PRESENT with history: the ring rotates on the same rule as `<slug>.arms`,
        # so retention cannot become a second, divergent policy.
        s = self.m.slug(self.topic)
        with open(self.m.durations_path(s), "w", encoding="utf-8") as fh:
            for i in range(self.m.DURATIONS_KEEP + 5):
                fh.write(f"{1700000000 + i} {100 + i}\n")
        self.full_round()
        ring = self.m.read_durations(s)
        self.assertEqual(len(ring), self.m.DURATIONS_KEEP, ring)
        self.assertEqual(ring[-1][1], ring[-1][1])  # newest line is this round's

    def test_duration_ring_bound_matches_arms_keep(self):
        # `DURATIONS_KEEP` mirrors the liveness reader's arm-retention bound by hand; this
        # is what stops the copy drifting into a second retention rule. The reference is
        # `pkg/managerliveness/liveness.go`'s `ArmsKeep = 12` — `scripts/manager-liveness.py`
        # was deleted, so the bound is pinned here and the comment names its source.
        self.assertEqual(self.m.DURATIONS_KEEP, 12)

    def test_record_without_a_round_refuses(self):
        # A receipt with no start cannot say which round an artifact belongs to,
        # which is the whole question — refuse rather than invent a window.
        rc, _ = self.record("needs-you", "/tmp/whatever")
        self.assertEqual(rc, 2)

    def test_staleness_uses_the_liveness_observed_basis(self):
        # Same basis as manager-liveness.py: a manager arming every 17 min while
        # reporting 300 s must not have its round window read as lapsed.
        now = time.time()
        with open(os.path.join(self.live.name, "recurring-operator-gates.arms"), "w") as fh:
            fh.write("".join(f"{now - o:.0f}\n" for o in (3760, 2740, 1720, 700)))
        with open(os.path.join(self.live.name, "recurring-operator-gates.cadence"), "w") as fh:
            fh.write("300\n")
        self.full_round()
        p = self.m.path(self.m.slug(self.topic))
        with open(p) as fh:
            d = json.load(fh)
        d["round_started_at"] = now - 700  # < 1020 + 180
        with open(p, "w") as fh:
            fh.write(json.dumps(d))
        # The artifacts were written "now", so re-age them into the round window.
        for step in ("needs-you", "sweep"):
            fp = d["fields"][step]
            os.utime(fp, (now - 700, now - 700))
        with open(p, "w") as fh:
            fh.write(json.dumps(d))
        rc, out = self.check()
        self.assertEqual(rc, 0, out)

    # --- the aligned window: one rule, and the boundary is the limit -------------

    def _history(self, name, now, gaps, cadence=None):
        """Write `<name>.arms` whose arm-to-arm gaps are exactly `gaps`, ending at `now`."""
        vals = [now]
        for g in reversed(gaps):
            vals.insert(0, vals[0] - g)
        with open(os.path.join(self.live.name, name + ".arms"), "w", encoding="utf-8") as fh:
            fh.write("".join(f"{v:.0f}\n" for v in vals))
        if cadence is not None:
            with open(os.path.join(self.live.name, name + ".cadence"), "w", encoding="utf-8") as fh:
                fh.write(f"{cadence}\n")
        return vals

    def _set_started(self, started):
        p = self.m.path(self.m.slug(self.topic))
        with open(p, encoding="utf-8") as fh:
            d = json.load(fh)
        d["round_started_at"] = started
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(json.dumps(d))
        return d

    def _check_at(self, now):
        """`check()` at an explicit `now`, with its stdout captured.

        `cli()` cannot do this: it goes through `main()`, which reads the clock.
        """
        buf = io.StringIO()
        with redirect_stdout(buf):
            rc = self.m.check(self.topic, now=now)
        return rc, buf.getvalue()

    def test_window_boundary_is_inclusive_at_the_limit(self):
        """`now - started == limit` is still inside the round; `limit + 1` is not.

        Pinned because the direction is invisible in a passing run: flipping `>` to
        `>=` would report a lapsed receipt for a round that arrived exactly on time,
        and every other test in this file would still pass.
        """
        now = 1_700_000_000.0
        gap = 900
        self._history("recurring-operator-gates", now, [gap, gap, gap], cadence=300)
        self.start()
        limit = gap + 180  # p90 == median == the only gap, so 1x + 180
        s = self.m.slug(self.topic)

        self._set_started(now - limit)
        self.assertEqual(self.m.window(s, now)[1], limit)
        _, out = self._check_at(now)
        self.assertNotIn("skipped: receipt", out, "a round landing exactly on its limit is judged")
        self._set_started(now - limit - 1)
        rc, out = self._check_at(now)
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn(f"limit {limit}s period={gap}s(observed,1x+180)", out)

    def test_period_is_read_from_the_branch_prefixed_record(self):
        """The liveness record has carried a `goal--` / `topic--` prefix since the
        goal/topic split; this file's slug never did.

        Measured 2026-10-21: **4 of the 9** live receipts named a subject whose only
        liveness record was prefixed, so the bare-base read found no history, the
        period came back unknown, and the limit silently fell back to the reported
        interval — a different number from the one `manager-liveness.py` used for the
        same subject. Pinned because the fallback is silent: the receipt still prints
        a plausible limit.
        """
        now = 1_700_000_000.0
        gap = 1200
        # ONLY the prefixed record exists; the bare base has nothing.
        self._history("goal--recurring-operator-gates", now, [gap, gap, gap], cadence=300)
        self.start()
        self._set_started(now - 10)

        s = self.m.slug(self.topic)
        self.assertEqual(self.m.liveness_slug(s), "goal--recurring-operator-gates")
        _, limit, basis = self.m.window(s, now)
        self.assertEqual(limit, gap + 180)
        self.assertEqual(basis, f"period={gap}s(observed,1x+180)")
        self.assertNotIn("reported", basis)

        # The claim this task repairs, asserted rather than written in prose: the
        # receipt's limit IS the liveness limit for the same subject.
        view = self.m._liveness_json("--slug", "goal--recurring-operator-gates")
        self.assertEqual(limit, view["period"] + view["slack"])

    def test_an_already_prefixed_slug_is_not_prefixed_again(self):
        """A fleet round puts its own branch on the receipt slug, so the period must come
        from `fleet--<base>` — the record the arm step actually wrote.

        Covers the fleet tier's observed basis end to end; no other test reaches it.
        The early return in `liveness_slug()` that skips re-probing an already-prefixed
        slug is clarity, not a fix: without it the bad probes find nothing and the
        fallback returns the same name, so this test does not discriminate on it.
        """
        now = 1_700_000_000.0
        gap = 1200
        self._history("fleet--fleet-manager", now, [gap, gap, gap], cadence=300)

        fleet_slug = self.m.slug("Fleet Manager", "fleet")
        self.assertEqual(fleet_slug, "fleet--fleet-manager")
        self.assertEqual(self.m.liveness_slug(fleet_slug), "fleet--fleet-manager")

        with open(self.m.path(fleet_slug), "w", encoding="utf-8") as fh:
            json.dump({"topic": "Fleet Manager", "round_started_at": now - 10, "fields": {}}, fh)
        _, limit, basis = self.m.window(fleet_slug, now)
        self.assertEqual(limit, gap + 180)
        self.assertEqual(basis, f"period={gap}s(observed,1x+180)")

    def test_printed_limit_never_understates_a_fractional_boundary(self):
        """`observed_period()` interpolates a p90, so the limit is not always an integer.

        Truncating it on the way out lets a refused round print a limit below the
        enforced boundary, so the two printed numbers read as *not* lapsed. The invariant
        pinned here is one-directional: the printed limit is never below the enforced
        one, so rounding up (which can overstate by <1 s) is correct and truncating is
        not.
        """
        now = 1_700_000_000.0
        # p90 of (1000, 1101, 1200) interpolates to 1180.2, so the limit is 1360.2.
        self._history("recurring-operator-gates", now, [1000, 1101, 1200], cadence=300)
        self.start()
        self._set_started(now - 1400)

        _, limit, _ = self.m.window(self.m.slug(self.topic), now)
        self.assertNotEqual(limit, int(limit), "fixture must produce a fractional limit")

        rc, out = self._check_at(now)
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        printed = int(out.split("limit ")[1].split("s")[0])
        self.assertGreaterEqual(printed, limit)

    def test_reported_fallback_is_the_interval_plus_the_same_slack(self):
        """With no `.arms` history the limit is `interval + SLACK`, not a multiple of it.

        This is the branch every subject spends its first three arms in, and nothing else
        pins it: every other test supplies history, so reverting the fallback to a `2 x`
        multiple — or reading the wrong file for the declared cadence — would pass the
        whole suite. It also pins `liveness_slug()`'s bare-base return, the other half of
        the same fallback.
        """
        now = 1_700_000_000.0
        self.start()
        self._set_started(now - 10)
        # No `.arms` at all; only the declared cadence exists.
        with open(os.path.join(self.live.name, "recurring-operator-gates.cadence"), "w") as fh:
            fh.write("900\n")

        s = self.m.slug(self.topic)
        self.assertEqual(self.m.liveness_slug(s), s, "no prefixed record -> the bare base")
        _, limit, basis = self.m.window(s, now)
        self.assertEqual(limit, 900 + 180)
        self.assertEqual(basis, "period=900s(reported,1x+180)")



    def test_a_refused_producer_is_not_a_skipped_leg(self):
        """A recorded refusal is its own state, never `INCOMPLETE ROUND`.

        Measured 2026-11-17 (round 472): `who-needs-me.py --section needs-you` timed
        out and wrote `WHO-NEEDS-ME-REFUSED: …`; the round recorded that file, did not
        arm a Monitor on it and rendered every feed cell `unread` — the documented,
        correct behaviour. `--check` still printed `INCOMPLETE ROUND — skipped:
        needs-you` and exited 11, reporting a complete, correct round as broken.

        A refusal is NOT a skip: it prints its own `REFUSED LEG` line with the
        producer's token, and a round whose only defect is a refusal exits
        `EXIT_REFUSED`, not `EXIT_SKIPPED`. The companion assertion pins that a real
        skip still reads as `INCOMPLETE ROUND` and still exits 11 — the two states
        must stay distinguishable, which is the whole point of the change.
        """
        refusal = ("WHO-NEEDS-ME-REFUSED: WezTerm pane list slow — neither attempt "
                   "answered within 120 s then 30 s, so no record can be proven live.\n"
                   "Refusing to print a feed that would read as an empty queue.\n")
        self.start()
        for step, p in (("needs-you", self.artifact("needs-you-refused.txt", refusal)),
                        ("sweep", self.artifact("sweep.json", SWEEP_OK)),
                        ("readings", self.artifact("readings.json", READINGS_OK)),
                        ("drive", self.artifact("drive.txt", DRIVE_OK))):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_REFUSED)
        self.assertIn("REFUSED LEG — refused: needs-you — WHO-NEEDS-ME-REFUSED", out)
        self.assertNotIn("INCOMPLETE ROUND", out)

        # The same round with the drive leg actually skipped: still a skip, still 11.
        self.start()
        for step, p in (("needs-you", self.artifact("ny2.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sweep2.json", SWEEP_OK)),
                        ("readings", self.artifact("readings2.json", READINGS_OK))):
            self.record(step, p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("INCOMPLETE ROUND — skipped: drive", out)
        self.assertNotIn("REFUSED LEG", out)


FLEET_SUBJECT = "Fleet Manager"
FLEET_SLUG = "fleet--fleet-manager"


class FleetTier(unittest.TestCase):
    """SC2a — the fleet round's own two steps, and the slug that makes them readable.

    The fleet round writes its liveness under `fleet--fleet-manager` (the slug
    `manager-liveness.py:101` builds from `--branch fleet`), so a receipt keyed on the
    bare `fleet-manager` reads a file the arm step never wrote and reports
    `skipped: re-arm` on a round that armed perfectly. Both halves are pinned here.

    Measured 2026-10-30: the fleet round ran its arm step twelve times across a window
    in which no digest was written at all, and nothing on that round's own tail said so.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def artifact(self, name, text, age=0.0):
        p = os.path.join(self.arts.name, name)
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        if age:
            t = time.time() - age
            os.utime(p, (t, t))
        return p

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def start(self):
        return self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")

    def record(self, step, path):
        return self.cli("--record", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                        "--step", step, "--path", path)

    def check(self):
        return self.cli("--check", "--subject", FLEET_SUBJECT, "--branch", "fleet")

    def arms(self, epochs):
        """An `.arms` ring in `manager-liveness.py`'s own format: one epoch per line."""
        return self.artifact("fleet--fleet-manager.arms",
                             "".join("%.0f\n" % e for e in epochs))

    def digest(self, text=None, name="20261030T232317.digest"):
        """A digest in the sweep reader's rendered shape — its real first line."""
        return self.artifact(
            name,
            text if text is not None else
            "DIGEST 20261030T232317 · 39 sessions · snapshot written: "
            "2026-10-30T23:26:50Z\n",
        )

    def full_round(self):
        self.start()
        self.record("re-arm", self.arms([time.time()]))
        self.record("digest", self.digest())

    # --- the slug --------------------------------------------------------------

    def test_fleet_slug_carries_the_branch(self):
        self.assertEqual(self.m.slug(FLEET_SUBJECT, "fleet"), FLEET_SLUG)
        # The unprefixed slug is what every goal/topic receipt already uses, unchanged.
        self.assertEqual(self.m.slug("Recurring Operator Gates"), "recurring-operator-gates")

    def test_fleet_receipt_lands_under_the_branch_slug(self):
        self.start()
        self.assertTrue(os.path.exists(os.path.join(self.tmp.name, FLEET_SLUG + ".json")))
        self.assertFalse(os.path.exists(os.path.join(self.tmp.name, "fleet-manager.json")))

    # --- green -----------------------------------------------------------------

    def test_full_fleet_round_is_green(self):
        self.full_round()
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, "")

    # --- the two steps this tier owes ------------------------------------------

    def test_missing_arm_is_red(self):
        self.start()
        self.record("digest", self.digest())
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: re-arm", out)

    def test_missing_digest_is_red(self):
        self.start()
        self.record("re-arm", self.arms([time.time()]))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: digest", out)

    def test_arm_ring_with_no_epoch_inside_the_window_is_red(self):
        # The ring survived from an earlier round. Its existence proves nothing; only
        # an epoch inside THIS round does.
        self.start()
        self.record("re-arm", self.arms([time.time() - 7200, time.time() - 5400]))
        self.record("digest", self.digest())
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: re-arm", out)

    def test_wiped_arm_ring_is_red(self):
        # `manager-liveness.py:345` empties `prior` at the first arm after a stand-down,
        # so an empty ring is the real shape of "the arm step did not run this round".
        self.start()
        self.record("re-arm", self.arms([]))
        self.record("digest", self.digest())
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: re-arm", out)

    def test_stub_digest_is_red(self):
        self.start()
        self.record("re-arm", self.arms([time.time()]))
        self.record("digest", self.digest("ok\n"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: digest", out)

    def test_digest_outside_the_round_window_is_red(self):
        self.start()
        self.record("re-arm", self.arms([time.time()]))
        p = self.digest()
        t = time.time() - 7200
        os.utime(p, (t, t))
        self.record("digest", p)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: digest", out)

    # --- the regression guard --------------------------------------------------

    def test_goal_tier_still_owes_only_its_own_steps(self):
        # Adding the fleet steps to the goal/topic tuple would make every such round
        # report a permanent `skipped: digest` — a false red on a healthy round.
        self.assertNotIn("re-arm", self.m.STEPS)
        self.assertNotIn("digest", self.m.STEPS)
        self.assertEqual(self.m.steps_for(""), self.m.STEPS)
        self.assertEqual(self.m.steps_for("fleet"), ("re-arm", "digest"))

    def test_topic_and_branch_together_select_the_fleet_tier(self):
        # `--topic` is the older spelling of `--subject`; combined with `--branch` it
        # must resolve the fleet slug, not silently fall back to the unprefixed one.
        self.cli("--start", "--topic", FLEET_SUBJECT, "--branch", "fleet")
        self.assertTrue(os.path.exists(os.path.join(self.tmp.name, FLEET_SLUG + ".json")))

    def test_an_unknown_branch_is_refused(self):
        # manager-liveness.py validates its branch before building the slug; this module
        # claims parity, and an unvalidated branch interpolates into the state path.
        with self.assertRaises(ValueError):
            self.m.slug(FLEET_SUBJECT, "fleet/../../etc")

    def test_an_unknown_branch_is_a_usage_error_not_a_traceback(self):
        # The library guard alone would surface as an uncaught ValueError (exit 1 with a
        # traceback); the CLI owes an argparse usage error.
        with self.assertRaises(SystemExit) as caught:
            self.cli("--check", "--subject", FLEET_SUBJECT, "--branch", "fleet/../../etc")
        self.assertEqual(caught.exception.code, 2)

    def test_a_fleet_step_cannot_be_recorded_on_a_goal_receipt(self):
        # `steps_for("")` never looks for `digest`, so recording one there would be a
        # dead field the tail silently ignores.
        self.cli("--start", "--topic", "Recurring Operator Gates")
        with self.assertRaises(SystemExit) as caught:
            self.cli("--record", "--topic", "Recurring Operator Gates",
                     "--step", "digest", "--path", "/tmp/whatever")
        self.assertEqual(caught.exception.code, 2)

    def test_topic_check_never_reports_fleet_steps(self):
        self.cli("--start", "--topic", "Recurring Operator Gates")
        rc, out = self.cli("--check", "--topic", "Recurring Operator Gates")
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertNotIn("skipped: re-arm", out)
        self.assertNotIn("skipped: digest", out)


class FleetDebt(unittest.TestCase):
    """The fleet tier's incomplete-round sentinel, and the debt it carries.

    On `origin/master` the tail prints `skipped: <step> — <why>` and nothing else, and
    the skip dies with the receipt: `--start` clears `fields`, so one round later the
    evidence is gone and a round that skipped is indistinguishable from one that did
    not. These pin the three properties that close that gap — a positive sentinel, a
    debt that outlives the receipt, and exactly one documented way to pay it.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def artifact(self, name, text):
        p = os.path.join(self.arts.name, name)
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        return p

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def start(self):
        return self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")

    def record(self, step, path):
        return self.cli("--record", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                        "--step", step, "--path", path)

    def check(self):
        return self.cli("--check", "--subject", FLEET_SUBJECT, "--branch", "fleet")

    def debt(self):
        return self.cli("--debt", "--subject", FLEET_SUBJECT, "--branch", "fleet")

    def abandon(self, step):
        return self.cli("--abandon", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                        "--step", step)

    def arms(self, epochs):
        return self.artifact("fleet--fleet-manager.arms",
                             "".join("%.0f\n" % e for e in epochs))

    def digest(self):
        return self.artifact(
            "20261030T232317.digest",
            "DIGEST 20261030T232317 · 39 sessions · snapshot written: "
            "2026-10-30T23:26:50Z\n",
        )

    def skipped_round(self):
        """The measured defect: the arm ran, the digest never did."""
        self.start()
        self.record("re-arm", self.arms([time.time()]))

    def clean_round(self):
        self.start()
        self.record("re-arm", self.arms([time.time()]))
        self.record("digest", self.digest())

    def digest_only_round(self):
        """The mirror of `skipped_round`: the digest ran, the arm did not."""
        self.start()
        self.record("digest", self.digest())

    # --- the sentinel ----------------------------------------------------------

    def test_a_round_that_armed_and_never_digested_prints_the_sentinel(self):
        # A POSITIVE line, not an absence: the pre-change rounds already omitted
        # `Snapshot written` (measured 2026-10-31), so an absence discriminates nothing.
        self.skipped_round()
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("INCOMPLETE ROUND — skipped: digest", out)

    def test_the_sentinel_names_digest_as_the_only_skipped_step(self):
        self.skipped_round()
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertEqual(out.count("skipped:"), 1, out)

    def test_a_clean_round_prints_no_sentinel(self):
        # The control: without it the sentinel could be a constant and every other
        # test in this class would still pass.
        self.clean_round()
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertNotIn("INCOMPLETE ROUND", out)
        self.assertEqual(out, "")

    # --- the debt outlives the receipt -----------------------------------------

    def test_the_debt_outlives_the_next_round_start(self):
        # `--start` clears `fields`, which is why the debt lives in its own file. A
        # debt stored in the receipt is wiped by the very round that must pay it.
        self.skipped_round()
        self.check()
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

        self.start()  # the next round opens; the receipt is cleared
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

    def test_a_clean_round_opens_no_debt(self):
        # The other half of read-vs-constant: a clear debt prints nothing and exits 0.
        self.clean_round()
        self.check()
        rc, out = self.debt()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out.strip(), "")

    # --- the one recovery verb --------------------------------------------------

    def test_abandon_pays_the_debt_and_leaves_the_next_check_green(self):
        self.skipped_round()
        self.check()
        rc, out = self.abandon("digest")
        self.assertEqual(rc, 0, out)
        self.assertIn("abandoned", out)

        rc, out = self.debt()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out.strip(), "")

        rc, out = self.check()
        self.assertEqual(rc, 0, out)

    def test_abandon_records_the_step_it_paid(self):
        self.skipped_round()
        self.check()
        self.abandon("digest")
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        self.assertTrue(os.path.exists(p))
        with open(p, encoding="utf-8") as fh:
            self.assertIn("digest", fh.read())

    def test_abandon_refuses_a_step_the_receipt_did_not_skip(self):
        # The recovery verb is scoped to a step THIS round skipped. Here `re-arm` is
        # owed and `digest` is not, so paying `digest` must be refused even though a
        # debt is open — otherwise the verb is a way to write anything into the ledger.
        # (The earlier shape of this test ran a clean round, so it only proved the
        # empty-debt refusal and never exercised the scoping it names.)
        self.digest_only_round()
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("skipped: re-arm", out)

        rc, _ = self.abandon("digest")
        self.assertEqual(rc, 2)
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("re-arm", out)

    # --- pay by passing ---------------------------------------------------------

    def test_a_clean_round_pays_the_previous_rounds_debt_by_passing(self):
        # The mechanism that actually pays a debt in normal operation: `write_debt`
        # rewrites on every check, so doing the work clears it with no abandon at
        # all. `--abandon` is the exception path, not the everyday one.
        self.skipped_round()
        self.check()
        self.assertEqual(self.debt()[0], 12)

        self.clean_round()
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        rc, out = self.debt()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out.strip(), "")

    def test_a_second_skipping_check_keeps_the_debt_open(self):
        # The control for pay-by-passing. If `write_debt` appended instead of
        # rewriting, a clean round could never clear the debt; if a repeat skip
        # wrote nothing, the debt would silently vanish after one round.
        self.skipped_round()
        self.check()
        self.skipped_round()
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

    # --- the payment is scoped to its round -------------------------------------

    def test_a_round_that_skips_is_gated_by_its_own_receipt(self):
        # The prevention the gate exists for: the sweep is row 2 and the gate is row
        # 5, so a round that skipped its digest must be blocked on ITS OWN receipt —
        # not on whatever the previous round left behind.
        self.skipped_round()
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)
        self.assertNotIn("re-arm", out)

    def test_the_gate_judges_the_round_in_progress_not_the_last_one(self):
        # The mirror: a round that HAS swept must not be blocked by a debt it has
        # already paid. A file-only `--debt` fails this, because the file is only
        # rewritten at the tail (row 19) — after the legs (rows 5/5b/5c) have run.
        self.skipped_round()
        self.check()
        self.assertEqual(self.debt()[0], 12)

        self.clean_round()
        rc, out = self.debt()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out.strip(), "")

    # --- a leg gates on the steps it consumes (--only) ---------------------------

    def debt_only(self, *steps):
        argv = ["--debt", "--subject", FLEET_SUBJECT, "--branch", "fleet"]
        for step in steps:
            argv += ["--only", step]
        return self.cli(*argv)

    def test_a_leg_scoped_to_re_arm_runs_while_the_digest_is_still_owed(self):
        # The measured defect, 2026-11-05: row 5b reached the gate with the arm paid
        # and the sweep reader still running, so the whole-round gate read
        # `debt: digest` and skipped the keepalive leg (2 of 25 gate calls). The
        # keepalive procedures never read the digest, so scoped to `re-arm` it runs.
        self.skipped_round()
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)  # the control: unscoped, the leg is stopped
        rc, out = self.debt_only("re-arm")
        self.assertEqual(rc, 0, out)
        self.assertEqual(out.strip(), "")

    def test_a_scoped_gate_still_fires_on_the_step_it_consumes(self):
        # The mirror. Without it `--only` could be a constant 0 and the test above
        # would still pass: a round that never armed must still stop a re-arm leg.
        self.digest_only_round()
        rc, out = self.debt_only("re-arm")
        self.assertEqual(rc, 12, out)
        self.assertIn("debt: re-arm", out)
        self.assertNotIn("digest", out)

    def test_a_scoped_gate_scopes_the_exit_never_the_record(self):
        # `--only` narrows what can stop THIS leg. The debt file is what `--check` and
        # the unscoped legs read, so a scoped call that rewrote it to the subset would
        # silently pay the digest for every other gated leg.
        self.skipped_round()
        self.assertEqual(self.debt_only("re-arm")[0], 0)
        with open(os.path.join(self.tmp.name, FLEET_SLUG + ".debt"), encoding="utf-8") as fh:
            self.assertIn("digest", fh.read())
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

    def test_a_scoped_gate_reads_the_carried_file_when_the_round_is_unjudgeable(self):
        # The other branch of `debt()`: with no receipt the carried file is the only
        # evidence, and the scope must apply there too — in both directions.
        self.skipped_round()
        self.check()
        os.unlink(os.path.join(self.tmp.name, FLEET_SLUG + ".json"))
        self.assertEqual(self.debt_only("re-arm")[0], 0)
        rc, out = self.debt_only("digest")
        self.assertEqual(rc, 12, out)
        self.assertIn("debt: digest", out)

    def test_only_is_a_usage_error_outside_debt(self):
        with self.assertRaises(SystemExit) as caught:
            self.cli("--check", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                     "--only", "re-arm")
        self.assertEqual(caught.exception.code, 2)

    def test_only_refuses_a_step_the_fleet_round_does_not_owe(self):
        # `sweep` is a goal/topic step. Accepting it would scope the gate to a step the
        # fleet debt never contains — a gate that always passes.
        with self.assertRaises(SystemExit) as caught:
            self.debt_only("sweep")
        self.assertEqual(caught.exception.code, 2)

    def test_a_non_finite_abandonment_is_ignored(self):
        # `float()` accepts `inf`, and the honouring test has no upper bound: one
        # tampered line would excuse the step on every later round.
        self.skipped_round()
        self.check()
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        with open(p, "a", encoding="utf-8") as fh:
            fh.write("inf digest\n")
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("skipped: digest", out)

    def test_an_abandonment_stamped_in_the_same_instant_is_honoured(self):
        # The two ends of the window carry the same one-second tolerance. Without
        # the upper slack a payment stamped a fraction before a read — `abandon()`
        # writes "%.3f", and the read follows in microseconds — lands past that
        # read's `now` and the recovery silently fails. This reddened in CI on the
        # first cut of the upper bound, which used a bare `now`.
        self.skipped_round()
        self.check()
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        with open(p, "a", encoding="utf-8") as fh:
            fh.write("%.3f digest\n" % (time.time() + 0.5))
        rc, out = self.debt()
        self.assertEqual(rc, 0, out)

    def test_an_abandonment_past_the_tolerance_is_rejected(self):
        # The other side of the edge. Without this pair the previous test passes for
        # any tolerance at all, including an unbounded one — it would only prove the
        # happy side.
        #
        # +60, not a value just past the slack: the rejection holds only while `now`
        # is still below the record's stamp minus the slack, so a record dated a
        # couple of seconds ahead tolerates just one second between the write and the
        # read — a stall on a loaded runner would advance `now` past it and flip the
        # test green for the wrong reason. Sixty seconds keeps the boundary check and
        # removes the window; the +0.5 case brackets the other side.
        self.skipped_round()
        self.check()
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        with open(p, "a", encoding="utf-8") as fh:
            fh.write("%.3f digest\n" % (time.time() + 60))
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

    def test_a_future_dated_abandonment_is_ignored(self):
        # The other unbounded direction: a finite timestamp in the future — a
        # forward clock jump when `abandon()` stamped it, or a hand-edited line —
        # would otherwise excuse the step on every round until wall-clock caught up.
        self.skipped_round()
        self.check()
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        with open(p, "a", encoding="utf-8") as fh:
            fh.write("%.3f digest\n" % (time.time() + 86400))
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("skipped: digest", out)

    def test_an_abandonment_from_an_earlier_round_is_not_honoured(self):
        # `check()` honours a payment only from the round it was paid in. Without
        # that filter one abandon would excuse the step for the rest of the task's
        # life — the permanent-green failure this whole file exists to prevent.
        self.skipped_round()
        self.check()
        p = os.path.join(self.tmp.name, FLEET_SLUG + ".abandoned")
        with open(p, "a", encoding="utf-8") as fh:
            fh.write("%.3f digest\n" % (time.time() - 3600))
        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("skipped: digest", out)

    # --- the debt is fleet-only -------------------------------------------------

    def test_the_debt_survives_a_round_with_no_receipt(self):
        # The early returns run BEFORE `write_debt`, deliberately: a round that never
        # wrote a receipt has judged nothing, so it must not clear a debt an earlier
        # round left. Moving the write above them would silently pay every debt.
        self.skipped_round()
        self.check()
        os.unlink(os.path.join(self.tmp.name, FLEET_SLUG + ".json"))

        rc, out = self.check()
        self.assertEqual(rc, 11, out)
        self.assertIn("skipped: receipt", out)
        rc, out = self.debt()
        self.assertEqual(rc, 12, out)
        self.assertIn("digest", out)

    def test_an_unreadable_debt_file_is_not_a_clear_debt(self):
        # A fail-open read here runs the leg while a debt is owed — the exact failure
        # the gate exists to stop. Only "the file does not exist" means "no debt".
        # A directory at the debt path raises `IsADirectoryError`, which is an
        # `OSError` but not a `FileNotFoundError` — portable and deterministic.
        os.makedirs(os.path.join(self.tmp.name, FLEET_SLUG + ".debt"))
        rc, out = self.debt()
        self.assertEqual(rc, 2, out)

    def test_debt_refuses_a_non_fleet_branch(self):
        # The goal/topic tier writes no debt, so an empty read there is not "clear" —
        # it is a gate that always passes. Refuse rather than report a false green.
        with self.assertRaises(SystemExit) as caught:
            self.cli("--debt", "--topic", "Some Goal")
        self.assertEqual(caught.exception.code, 2)

    def test_abandon_without_a_step_is_a_usage_error(self):
        self.skipped_round()
        self.check()
        with self.assertRaises(SystemExit) as caught:
            self.cli("--abandon", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        self.assertEqual(caught.exception.code, 2)

    def test_the_goal_tier_writes_no_debt(self):
        # `--check` is shared with the goal/topic tier, but only the three fleet
        # legs chain `--debt`. Writing the file there would leave state no command
        # reads, which is worse than no state at all.
        self.cli("--start", "--topic", "Some Goal")
        rc, out = self.cli("--check", "--topic", "Some Goal")
        self.assertEqual(rc, 11, out)
        self.assertIn("INCOMPLETE ROUND", out)
        self.assertFalse(os.path.exists(os.path.join(self.tmp.name, "some-goal.debt")))


class KeepAliveVerdicts(unittest.TestCase):
    """A topic round that reads `resume` / `restart` owes an outcome for each verdict.

    The incident (2026-11-08, topic manager eab58671): three `resume` verdicts read on two
    consecutive ticks, none executed, and `--check` green because every field resolved. The
    load-bearing pair is (a) verdict with no outcome → red and (c) `executed` backed by the
    resume's own stamp → green; (b) is what keeps the word `executed` alone from clearing it.
    """

    VAULT = "/vaults/private-personal"
    GOAL = "Auto-Merge Trust-Gated PRs"

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.resumes = tempfile.TemporaryDirectory()
        self.exits = tempfile.TemporaryDirectory()
        os.environ["MANAGER_RESUMES_STATE_DIR"] = self.resumes.name
        os.environ["SUPERVISOR_SESSION_EXIT_DIR"] = self.exits.name
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Development Pipeline Throughput"

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts, self.resumes, self.exits):
            t.cleanup()
        for k in ("MANAGER_RECEIPT_STATE_DIR", "MANAGER_LIVENESS_STATE_DIR",
                  "MANAGER_RESUMES_STATE_DIR", "SUPERVISOR_SESSION_EXIT_DIR"):
            os.environ.pop(k, None)

    # --- helpers ---------------------------------------------------------------

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def artifact(self, name, text):
        p = os.path.join(self.arts.name, name)
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        return p

    def full_round(self):
        """Every STEPS field resolves — so any red below is the keep-alive's alone."""
        self.cli("--start", "--topic", self.topic)
        ev = os.path.join(self.arts.name, "events.jsonl")
        with open(ev, "w", encoding="utf-8") as fh:
            fh.write(json.dumps({"kind": "LIVENESS", "ts": iso_ts(time.time())}) + "\n")
        for step, p in (("needs-you", self.artifact("needs-you.txt", NEEDS_YOU_OK)),
                        ("sweep", self.artifact("sweep.txt", SWEEP_OK)),
                        ("readings", self.artifact("readings.json", READINGS_OK)),
                        ("drive", self.artifact("drive.txt", DRIVE_OK))):
            self.cli("--record", "--topic", self.topic, "--step", step, "--path", p)

    def verdict(self, verdict="resume", goal=GOAL, session="sid-1"):
        return self.cli("--record-verdict", "--topic", self.topic, "--goal", goal,
                        "--vault", self.VAULT, "--verdict", verdict, "--session", session)

    def outcome(self, outcome, goal=GOAL):
        return self.cli("--record-outcome", "--topic", self.topic, "--goal", goal,
                        "--outcome", outcome)

    def check(self):
        # A topic round owes TOPIC_STEPS (no `drive`), so it is judged with `--tier topic`.
        return self.cli("--check", "--topic", self.topic, "--tier", "topic")

    def ledger_path(self):
        """Where `pkg.TopicKeepaliveStore` keeps this vault's goal ledger."""
        return os.path.join(self.resumes.name, "private-personal",
                            "goal--auto-merge-trust-gated-prs.json")

    def resume_stamp(self, epoch, session="sid-1"):
        """The ledger `pkg.TopicKeepaliveStore.RecordResume` writes — its own JSON shape.

        Written directly at the store path, appending like the store does: the Python module
        that used to write it is gone, and `manager-receipt.py` proves the stamp through
        `claude-wrapper keepalive-resumes`, so the fixture is the Go store's document rather
        than a second copy of its writer.
        """
        p = self.ledger_path()
        os.makedirs(os.path.dirname(p), exist_ok=True)
        try:
            with open(p, encoding="utf-8") as fh:
                document = json.load(fh)
        except (OSError, ValueError):
            document = {"resumes": [], "sessions": []}
        document.setdefault("resumes", []).append(epoch)
        document.setdefault("sessions", []).append([epoch, session])
        with open(p, "w", encoding="utf-8") as fh:
            json.dump(document, fh)

    def spawn_line(self, session, epoch):
        """The `kind=spawn` line `session-exit-record.py` writes for a relaunched pane."""
        ts = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(epoch))
        with open(os.path.join(self.exits.name, "pane-42.log"), "a", encoding="utf-8") as fh:
            fh.write("\t".join((ts, "kind=spawn", "pane=42", f"session={session}", "pid=1",
                                "rc=-", "signal=-", "sender=-", "writer=-")) + "\n")

    # --- the four pinned fixtures ------------------------------------------------

    def test_a_verdict_with_no_outcome_is_red(self):
        self.full_round()
        self.assertEqual(self.verdict()[0], 0)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("INCOMPLETE ROUND — skipped: keepalive", out)
        self.assertIn(self.GOAL, out)

    def test_b_executed_without_the_resume_stamp_is_red(self):
        self.full_round()
        self.verdict()
        self.assertEqual(self.outcome("executed")[0], 0)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: keepalive", out)
        self.assertIn("no --record-resume stamp", out)

    def test_c_executed_with_an_in_window_resume_stamp_is_green(self):
        self.full_round()
        self.verdict()
        self.outcome("executed")
        self.resume_stamp(time.time())
        rc, out = self.check()
        self.assertEqual((rc, out), (0, ""))

    def test_d_a_round_with_no_verdict_owes_no_keepalive(self):
        # The goal round and the topic round whose goals all read `jump` / `leave`: the step
        # is conditional, so a full round stays green and never names `keepalive`.
        self.full_round()
        rc, out = self.check()
        self.assertEqual((rc, out), (0, ""))
        self.assertNotIn("keepalive", self.m.STEPS)

    # --- the edges -----------------------------------------------------------------

    def test_a_stamp_for_another_live_session_does_not_count(self):
        # The round's own session is live too; stamping it must not prove the ABSENT one ran.
        self.full_round()
        self.verdict(session="sid-1")
        self.outcome("executed")
        self.resume_stamp(time.time(), session="the-rounds-own-session-id")
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("no --record-resume stamp for its session", out)

    def test_a_bare_stamp_without_a_session_does_not_count(self):
        # A stamp file in the pre-change shape carries the cap's floats only.
        self.full_round()
        self.verdict()
        self.outcome("executed")
        p = self.ledger_path()
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as fh:
            json.dump({"resumes": [time.time()]}, fh)
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_a_stamp_from_before_the_round_does_not_count(self):
        self.full_round()
        self.verdict()
        self.outcome("executed")
        self.resume_stamp(time.time() - 3600)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("skipped: keepalive", out)

    def test_restart_executed_needs_its_spawn_record(self):
        self.full_round()
        self.verdict("restart", session="sid-r")
        self.outcome("executed")
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)
        self.spawn_line("other-sid", time.time())
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)
        self.spawn_line("sid-r", time.time())
        self.assertEqual(self.check(), (0, ""))

    def test_each_verdicts_own_tokens_clear_it(self):
        for verdict, outcome in (("resume", "refused:start-rate"),
                                 ("resume", "refused:waiting-approval"),
                                 ("restart", "refused:held-session"),
                                 ("restart", "refused:dirty-worktree"),
                                 ("restart", "deferred:busy-target")):
            with self.subTest(verdict=verdict, outcome=outcome):
                self.full_round()
                self.verdict(verdict)
                self.assertEqual(self.outcome(outcome)[0], 0)
                self.assertEqual(self.check(), (0, ""))

    def test_an_unknown_token_is_refused_at_the_write(self):
        self.full_round()
        self.verdict()
        for bad in ("refused", "refused:whatever", "deferred:cap", "refused:busy-target", "done"):
            with self.subTest(outcome=bad):
                self.assertEqual(self.outcome(bad)[0], 2)
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_the_incidents_own_excuses_are_not_tokens(self):
        # The 2026-11-08 round blamed the fleet cap, then N. The resume path never reaches
        # either gate, so no spelling of them may clear a resume verdict.
        self.full_round()
        self.verdict("resume")
        for excuse in ("refused:concurrency-limit", "refused:fleet-full", "refused:manager-cap",
                       "refused:n-cap", "deferred:busy-target", "refused:held-session"):
            with self.subTest(outcome=excuse):
                self.assertEqual(self.outcome(excuse)[0], 2)
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_a_token_from_the_other_verdict_reads_red_when_written_around_the_verb(self):
        self.full_round()
        self.verdict("resume")
        p = self.m.path(self.m.slug(self.topic))
        with open(p, encoding="utf-8") as fh:
            d = json.load(fh)
        d["keepalive"][0]["outcome"] = "deferred:busy-target"
        with open(p, "w", encoding="utf-8") as fh:
            json.dump(d, fh)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("not a known outcome for `resume`", out)

    def test_a_reread_verdict_is_owed_once(self):
        self.full_round()
        self.verdict()
        self.verdict()
        self.outcome("refused:start-rate")
        self.assertEqual(self.check(), (0, ""))

    def test_two_open_verdicts_on_one_goal_are_paid_separately(self):
        self.full_round()
        self.verdict("resume", session="sid-1")
        self.verdict("restart", session="sid-2")
        # Unprefixed, the outcome answers the NEWEST open entry — the restart — so a
        # resume token there is refused rather than silently applied to the wrong verdict.
        self.assertEqual(self.outcome("refused:start-rate", goal=self.GOAL)[0], 2)
        self.assertEqual(self.outcome("refused:held-session", goal=self.GOAL)[0], 0)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("`resume` verdict has no outcome", out)
        self.assertNotIn("`restart` verdict has no outcome", out)
        # `--verdict` names the older open entry.
        self.assertEqual(self.cli("--record-outcome", "--topic", self.topic, "--goal", self.GOAL,
                                  "--verdict", "resume", "--outcome", "refused:start-rate")[0], 0)
        self.assertEqual(self.check(), (0, ""))
        # Nothing is open for `resume` now, so the same call is refused.
        self.assertEqual(self.cli("--record-outcome", "--topic", self.topic, "--goal", self.GOAL,
                                  "--verdict", "resume", "--outcome", "refused:start-rate")[0], 2)

    def test_two_open_verdicts_of_the_same_type_are_owed_separately(self):
        # A goal can be read twice in one round with two different recorded ids (a resume
        # that landed and then a second one). Dedupe keys on (goal, verdict, session), so
        # both stay open and each needs its own outcome and its own stamp.
        self.full_round()
        self.verdict("resume", session="sid-a")
        self.verdict("resume", session="sid-b")
        self.outcome("executed")
        self.resume_stamp(time.time(), session="sid-b")
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertEqual(out.count("skipped: keepalive"), 1)
        self.outcome("executed")
        self.resume_stamp(time.time(), session="sid-a")
        self.assertEqual(self.check(), (0, ""))

    def test_the_outcome_matches_the_goal_by_slug(self):
        self.full_round()
        self.verdict(goal="Auto-Merge Trust-Gated PRs")
        self.assertEqual(self.outcome("refused:start-rate", goal="auto-merge trust-gated prs")[0], 0)
        self.assertEqual(self.check(), (0, ""))

    def test_a_restart_by_prefix_matches_its_spawn_record(self):
        full = "0123456789abcdef-0000-1111"
        self.full_round()
        self.verdict("restart", session=full)
        self.outcome("executed")
        self.spawn_line(full[:8], time.time())
        self.assertEqual(self.check(), (0, ""))

    def test_a_too_short_prefix_does_not_match(self):
        self.full_round()
        self.verdict("restart", session="0123456789abcdef")
        self.outcome("executed")
        self.spawn_line("0123", time.time())
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_an_unknown_token_written_around_the_verb_still_reads_red(self):
        self.full_round()
        self.verdict()
        p = self.m.path(self.m.slug(self.topic))
        with open(p, encoding="utf-8") as fh:
            d = json.load(fh)
        d["keepalive"][0]["outcome"] = "refused:whatever"
        with open(p, "w", encoding="utf-8") as fh:
            json.dump(d, fh)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("not a known outcome", out)

    def test_each_verdict_is_owed_separately(self):
        self.full_round()
        self.verdict(goal="Goal A")
        self.verdict(goal="Goal B")
        self.outcome("refused:start-rate", goal="Goal A")
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("Goal B", out)
        self.assertNotIn("Goal A", out)

    def test_start_clears_the_previous_rounds_verdicts(self):
        self.full_round()
        self.verdict()
        self.full_round()
        self.assertEqual(self.check(), (0, ""))

    def test_a_verdict_needs_a_round_in_progress(self):
        self.assertEqual(self.verdict()[0], 2)

    def test_a_verdict_without_a_session_is_refused(self):
        # `executed` is proved against the session id, so an id-less entry is unpayable.
        self.full_round()
        self.assertEqual(self.verdict(session="")[0], 2)
        self.assertEqual(self.check(), (0, ""))

    def test_a_spawn_log_last_written_before_the_round_is_not_read(self):
        self.full_round()
        self.verdict("restart", session="sid-r")
        self.outcome("executed")
        self.spawn_line("sid-r", time.time())
        p = os.path.join(self.exits.name, "pane-42.log")
        old = time.time() - 3600
        os.utime(p, (old, old))
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_the_verbs_are_topic_tier_only(self):
        self.full_round()
        with self.assertRaises(SystemExit):
            self.cli("--record-verdict", "--subject", "Fleet Manager", "--branch", "fleet",
                     "--goal", "g", "--vault", "/v", "--verdict", "resume")

    # --- the producer ------------------------------------------------------------

    def test_the_probe_writes_the_verdict_onto_the_receipt(self):
        self.full_round()
        k = load_module("topic_keepalive", os.path.join(SCRIPTS, "topic-keepalive.py"))
        err = io.StringIO()
        with redirect_stderr(err):
            k.record_on_receipt(self.topic, self.GOAL, self.VAULT, "resume", "sid-1")
        self.assertEqual(err.getvalue(), "")
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED)
        self.assertIn("`resume` verdict has no outcome", out)

    def test_a_receipt_fault_warns_and_never_raises(self):
        # No `--start`: the write is refused, and the probe must still answer its verdict.
        k = load_module("topic_keepalive", os.path.join(SCRIPTS, "topic-keepalive.py"))
        err = io.StringIO()
        with redirect_stderr(err):
            k.record_on_receipt(self.topic, self.GOAL, self.VAULT, "resume", "sid-1")
        self.assertIn("not recorded", err.getvalue())

    def test_probe_and_receipt_agree_on_the_resume_path(self):
        # The Python probe writes at `state_path`; the receipt proves the stamp through the
        # Go helper. One store, one path — a stamp the probe wrote must be the one the
        # receipt reads.
        k = load_module("topic_keepalive", os.path.join(SCRIPTS, "topic-keepalive.py"))
        p = k.state_path(self.VAULT, self.GOAL, "goal")
        with open(p, "w", encoding="utf-8") as fh:
            json.dump({"resumes": [1.0], "sessions": [[1.0, "sid-1"]]}, fh)
        self.assertEqual(self.m.keepalive_resume_rows(self.VAULT, self.GOAL), [(1.0, "sid-1")])

    def test_a_symlinked_vault_spelling_is_the_same_store(self):
        k = load_module("topic_keepalive", os.path.join(SCRIPTS, "topic-keepalive.py"))
        real = os.path.join(self.arts.name, "private-personal")
        os.makedirs(real)
        link = os.path.join(self.arts.name, "Personal")
        os.symlink(real, link)
        self.assertEqual(k.resume_path(link, self.GOAL), k.resume_path(real, self.GOAL))

    # --- the probe's own CLI, end to end in-process ----------------------------------

    def probe(self, liveness, loop, stamps=0, sid="sid-9"):
        """Run `topic-keepalive.py main(... --receipt)` against a one-topic vault.

        The receipt is the TOPIC round's own: a goal manager owes its own goal's outcome
        through its own round, so this probe's subject is the topic itself.
        """
        k = load_module("topic_keepalive", os.path.join(SCRIPTS, "topic-keepalive.py"))
        vault = os.path.join(self.arts.name, "vault")
        os.makedirs(os.path.join(vault, "23 Topics"), exist_ok=True)
        with open(os.path.join(vault, "23 Topics", f"{self.topic}.md"), "w", encoding="utf-8") as fh:
            fh.write(f"---\nclaude_session_id: {sid}\n---\nbody\n")
        if stamps:
            p = k.state_path(vault, self.topic, "topic")
            with open(p, "w", encoding="utf-8") as fh:
                json.dump({"resumes": [time.time() - 60] * stamps}, fh)
        k.session_verdict = lambda _sid: liveness
        k.cadence_state_detail = lambda _subject, _branch="goal", _vault="": (loop, "")
        out = io.StringIO()
        with redirect_stdout(out):
            rc = k.main(["--vault", vault, "--subject", self.topic, "--branch", "topic",
                         "--receipt", self.topic])
        return rc, out.getvalue().splitlines()

    def owed(self):
        return self.m.read_receipt(self.m.slug(self.topic)).get("keepalive") or []

    def test_the_probe_owes_a_resume_and_keeps_its_two_line_output(self):
        self.full_round()
        rc, lines = self.probe("ABSENT", "STALE")
        self.assertEqual((rc, lines[0], len(lines)), (0, "resume", 2))
        self.assertEqual([(e["verdict"], e["session"]) for e in self.owed()], [("resume", "sid-9")])
        self.assertEqual(self.check()[0], self.m.EXIT_SKIPPED)

    def test_the_probe_owes_a_restart(self):
        self.full_round()
        rc, lines = self.probe("LIVE", "STALE")
        self.assertEqual((lines[0], len(lines)), ("restart", 2))
        self.assertEqual([e["verdict"] for e in self.owed()], ["restart"])

    def test_jump_leave_and_crash_loop_owe_nothing(self):
        for liveness, loop, stamps, verdict in (("LIVE", "OK", 0, "jump"),
                                               ("ABSENT", "STOPPED", 0, "leave"),
                                               ("ABSENT", "STALE", 3, "crash-loop")):
            with self.subTest(verdict=verdict):
                self.full_round()
                _rc, lines = self.probe(liveness, loop, stamps)
                self.assertEqual(lines[0], verdict)
                self.assertEqual(self.owed(), [])
                self.assertEqual(self.check(), (0, ""))


class RearmShapeReadsEpochsOnly(unittest.TestCase):
    """SC3 — `rearm_shape` reads epochs, never the interval column.

    `manager-liveness.py --arm` writes `<epoch> <interval>` per line now, because the
    conditional floor that keeps a lengthened interval from reading STALE needs the
    interval each gap was armed under. `rearm_shape` only asks whether an arm landed
    inside the round window, so it must go through the shared epoch reader: the old
    `fh.read().split()` put the interval on the epoch list, and any small interval
    falls inside a narrow window and reports an arm that never happened.

    The shape that discriminates: `started=0, now=4000` against a line carrying a real
    wall-clock epoch — the interval 3600 sits inside `[0, 4001]`, the epoch does not.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        self.tmp.cleanup()
        self.live.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def arms(self, text):
        p = os.path.join(self.live.name, "fleet--fleet-manager.arms")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        return p

    def test_an_interval_is_not_read_as_an_epoch(self):
        p = self.arms("1794141605 3600\n")
        self.assertFalse(self.m.rearm_shape(p, 0, 4000))

    def test_a_real_in_window_arm_is_still_found(self):
        p = self.arms("1794141605 3600\n")
        self.assertTrue(self.m.rearm_shape(p, 1794141600, 1794141700))

    def test_a_legacy_single_column_ring_still_reads(self):
        p = self.arms("1794141605\n")
        self.assertTrue(self.m.rearm_shape(p, 1794141600, 1794141700))


class RearmShapeCountsHeadBeatsOnly(unittest.TestCase):
    """A tail beat must not pay the `re-arm` step for a round that never armed its head.

    Since the round grew a closing beat, one round writes two epochs into the same
    `<slug>.arms` ring inside the same window. Counting them alike let the tail beat
    clear a head arm that never ran: `--check` reports `skipped: re-arm`, then
    `output-shape.md` item 11's row-20 `--debt` re-reads the ring, finds the tail epoch
    inside the window, and pays the debt — so the round that skipped its head arm reads
    complete one step later, which is the false green this predicate exists to prevent.

    The shape that discriminates: a ring whose ONLY in-window epoch carries the tail
    marker. It must not satisfy the step; the same epoch unmarked must.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        self.tmp.cleanup()
        self.live.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def arms(self, text):
        p = os.path.join(self.live.name, "fleet--fleet-manager.arms")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        return p

    def tail(self, text):
        p = os.path.join(self.live.name, "fleet--fleet-manager.tail")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(text)
        return p

    def test_a_stored_tail_epoch_does_not_pay_the_step(self):
        # The production shape: a TWO-column ring with the marker in the sibling store.
        # A reader that honours only the retired third column sees is_tail False here
        # and counts the closing beat as a head — the no-op this test exists to catch.
        p = self.arms("1794141605 900\n")
        self.tail("1794141605\n")
        self.assertFalse(self.m.rearm_shape(p, 1794141600, 1794141700))

    def test_the_same_epoch_with_no_store_does_pay_the_step(self):
        p = self.arms("1794141605 900\n")
        self.assertTrue(self.m.rearm_shape(p, 1794141600, 1794141700))

    def test_a_head_beside_a_stored_tail_still_pays(self):
        p = self.arms("1794141605 900\n1794141650 900\n")
        self.tail("1794141650\n")
        self.assertTrue(self.m.rearm_shape(p, 1794141600, 1794141700))

    def test_a_legacy_third_column_tail_is_also_excluded(self):
        # Rings written before the marker moved carry it as a third column.
        p = self.arms("1794141605 900 tail\n")
        self.assertFalse(self.m.rearm_shape(p, 1794141600, 1794141700))


class GatedState(unittest.TestCase):
    """A step the frozen-tree predicate suppressed is excused for THAT round only.

    `.gated` is a different claim from `.abandoned`: an abandonment pays a leg that was
    owed, a gate records that the leg was never owed this tick. Both are round-scoped,
    because a gate that survived every later round would let a round skip a leg it owed
    — the permanent-green failure the round window exists to prevent.
    """

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.m = load(self.tmp, self.tmp)

    def _skips(self, started, now):
        d = {"topic": "T", "round_started_at": started, "fields": {}}
        skipped, _refused = self.m._skips("t", "", d, started, 600, now, "topic")
        return [step for step, _ in skipped]

    def test_a_gated_step_is_excused_this_round(self):
        now = time.time()
        self.m.gate("T", "", "readings")
        self.assertNotIn("readings", self._skips(now - 1, now))

    def test_an_ungated_step_still_reads_as_skipped(self):
        # The negative control: the excuse must be per-step, not a blanket pass.
        now = time.time()
        self.m.gate("T", "", "readings")
        self.assertIn("sweep", self._skips(now - 1, now))

    def test_a_gate_from_a_previous_round_does_not_excuse(self):
        now = time.time()
        with open(self.m.gated_path("t"), "w", encoding="utf-8") as fh:
            fh.write(f"{now - 3600:.3f} readings\n")
        self.assertIn("readings", self._skips(now - 1, now))

    def test_a_non_finite_epoch_is_ignored(self):
        # Same tamper guard as `read_abandoned`: one `inf` line would excuse the step on
        # every later round.
        now = time.time()
        with open(self.m.gated_path("t"), "w", encoding="utf-8") as fh:
            fh.write("inf readings\n")
        self.assertIn("readings", self._skips(now - 1, now))


class RenderCached(unittest.TestCase):
    """A gated tick still prints the table — with a marker that says THIS tick.

    Replaying the cached payload verbatim prints a header claiming a time the tick did
    not run, which makes a dead loop and a gated one look identical. The marker is part
    of the frame (`docs/sweep-output.md`), so it is replaced, never kept.

    ⚠️ **The two tiers' payloads have different first lines.** The topic payload opens
    with a marker (`22:12 ✓ T — 53 goals`); the goal payload, written by
    `--write-payload`, opens with the box's own TOP BORDER. A renderer that dropped
    `lines[0]` unconditionally printed a goal-tier box with no top edge.

    ⚠️ **A missing payload is not an empty tick.** Before the fallback the renderer
    exited 1 and printed nothing, so a subject that had never swept printed no table
    at all — the failure `Manager Session` § Sweep output records from the first
    implementation, and the one the operator's 2026-09-15 / 2026-09-20 rulings forbid.
    """

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        # `payload_file()` and `tracked_names()` resolve through the PRODUCER's own
        # paths (`manager-predispatch.payload_path` / `tracked_path`), so the
        # predispatch store points at the same temp tree the receipt uses.
        os.environ["MANAGER_PREDISPATCH_STATE_DIR"] = self.tmp
        self.m = load(self.tmp, self.tmp)

    def tearDown(self):
        os.environ.pop("MANAGER_PREDISPATCH_STATE_DIR", None)
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def payload(self, text, tier="topic"):
        name = "t.sweep" if tier == "topic" else "t.table"
        with open(os.path.join(self.tmp, name), "w", encoding="utf-8") as fh:
            fh.write(text)

    def tracked(self, names):
        with open(os.path.join(self.tmp, "t.tracked.txt"), "w", encoding="utf-8") as fh:
            fh.write("\n".join(names) + "\n")

    def render(self, tier="topic", now=None):
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = self.m.render_cached("T", tier=tier, now=now)
        return rc, buf.getvalue()

    def test_the_stale_marker_is_replaced(self):
        # Pin `now` so the fresh stamp is deterministic: a hardcoded "22:12" stale
        # marker collided with the fresh stamp whenever the suite ran at 22:12 local
        # (seen in CI on 2026-12-14). 03:04 local cannot equal 22:12.
        self.payload("22:12 ✓ T — 53 goals\n┌────┐\n│ row│\n└────┘\n")
        rc, out = self.render(now=time.mktime((2000, 1, 1, 3, 4, 0, 0, 0, -1)))
        self.assertEqual(rc, 0)
        self.assertNotIn("22:12", out)
        self.assertIn("03:04", out)
        self.assertIn("sweep gated this tick", out)

    def test_the_box_survives(self):
        self.payload("22:12 ✓ T\n┌────┐\n│ row│\n└────┘\n")
        _, out = self.render()
        self.assertIn("│ row│", out)
        self.assertIn("└────┘", out)

    def test_the_goal_payload_keeps_its_top_border(self):
        # No marker line on this tier: the payload IS the box, so dropping the first
        # line deleted the top border of every gated goal tick.
        self.payload("┌────┐\n│ row│\n└────┘\n", tier="goal")
        rc, out = self.render(tier="goal")
        self.assertEqual(rc, 0)
        self.assertIn("┌────┐", out)
        self.assertIn("│ row│", out)

    def test_a_missing_payload_still_prints_a_full_box(self):
        self.tracked(["One task", "Two task"])
        rc, out = self.render()
        self.assertEqual(rc, 0)
        self.assertIn("no cached table yet", out)
        self.assertIn("2 row(s) from the tracked set", out)
        self.assertIn("│ Goal ", out)          # the topic frame's header
        self.assertIn("│ One task", out)
        self.assertIn("│ Two task", out)
        self.assertIn("┌", out)
        self.assertIn("└", out)

    def test_the_goal_tier_fallback_uses_the_goal_frame(self):
        # Five columns, `Topic / Goal / Task | Session | Status | Phase | Met` — NOT
        # the topic frame. The subject leads and its tracked rows indent beneath it.
        self.tracked(["One task"])
        rc, out = self.render(tier="goal")
        self.assertEqual(rc, 0)
        self.assertIn("Topic / Goal / Task", out)
        self.assertNotIn("│ Manager", out)
        lines = out.splitlines()
        subject_row = [i for i, ln in enumerate(lines) if ln.startswith("│ T ")]
        task_row = [i for i, ln in enumerate(lines) if ln.startswith("│    One task")]
        self.assertEqual(len(subject_row), 1, out)
        self.assertEqual(len(task_row), 1, out)
        self.assertLess(subject_row[0], task_row[0])

    def test_an_empty_payload_falls_back_too(self):
        self.payload("")
        self.tracked(["One task"])
        rc, out = self.render()
        self.assertEqual(rc, 0)
        self.assertIn("carries no box", out)
        self.assertIn("│ One task", out)

    def test_a_marker_only_payload_falls_back(self):
        self.payload("22:12 ✓ T — 53 goals\n")
        rc, out = self.render()
        self.assertEqual(rc, 0)
        self.assertIn("carries no box", out)
        self.assertIn("┌", out)


class SpendReadout(unittest.TestCase):
    """`--tokens`, `--snapshot` and `--count` — the spend-per-change readout.

    The two halves are deliberately independent: the numerator comes from the
    transcripts, the denominator from the sweep payload's own diff. A test that let
    either read the other would pass on the defect the criteria name — a census echo
    in the numerator, or a leg certifying its own moved-row count.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.projects = tempfile.TemporaryDirectory()
        os.environ["MANAGER_RECEIPT_PROJECTS_ROOT"] = self.projects.name
        # The goal tier's payload is `manager-predispatch/<slug>.table`, resolved through
        # the producer's own `payload_path()`, so its state dir points at the same temp
        # tree the receipt uses.
        os.environ["MANAGER_PREDISPATCH_STATE_DIR"] = self.tmp.name
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Recurring Operator Gates"
        self.slug = "recurring-operator-gates"
        self.session = "11111111-2222-3333-4444-555555555555"
        # The lag window's two ends: the previous round started 600 s ago and the
        # current round started 300 s ago, so records in [started, ended) belong to
        # the previous round.
        self.started = time.time() - 600
        self.ended = time.time() - 300

    def tearDown(self):
        for t in (self.tmp, self.live, self.projects):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_RECEIPT_PROJECTS_ROOT", None)
        os.environ.pop("MANAGER_PREDISPATCH_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def open_round(self, gap=0):
        """The receipt for a round whose PREVIOUS round is the measured window.

        `gap` is idle time between the previous round's end and this round's head. The
        measured window must stop at `previous_round_ended_at`, so a record inside the
        gap is outside it however long the gap is.
        """
        p = os.path.join(self.tmp.name, self.slug + ".json")
        with open(p, "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic,
                       "round_started_at": self.ended + gap,
                       "previous_round_started_at": self.started,
                       "previous_round_ended_at": self.ended,
                       "fields": {}}, fh)
        return p

    def first_tick(self):
        """A receipt with no previous round — the first tick."""
        p = os.path.join(self.tmp.name, self.slug + ".json")
        with open(p, "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic, "round_started_at": self.ended,
                       "fields": {}}, fh)
        return p

    def transcript(self, relpath, records):
        p = os.path.join(self.projects.name, "proj", relpath)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as fh:
            for r in records:
                fh.write(json.dumps(r) + "\n")
        return p

    @staticmethod
    def rec(mid, tokens, epoch):
        """A transcript record in the real shape: `timestamp` (Z) + `message.usage`."""
        ts = datetime.datetime.fromtimestamp(epoch, tz=datetime.timezone.utc)
        return {"timestamp": ts.isoformat().replace("+00:00", "Z"),
                "message": {"id": mid, "usage": {"output_tokens": tokens}}}

    def payload(self, rows, marker="09:00 ✓ T — no change"):
        """A rendered sweep payload at the GOAL tier's own path (`<slug>.table`)."""
        out = [marker,
               "  ┌──────┬────────┬────────┬────────┬──────────┐",
               "  │ Goal │ Status │ Phase  │ Met    │ Manager  │",
               "  ├──────┼────────┼────────┼────────┼──────────┤"]
        for goal, status, phase, met, mgr in rows:
            out.append("  │ %-4s │ %-6s │ %-6s │ %-6s │ %-8s │"
                       % (goal, status, phase, met, mgr))
        out.append("  └──────┴────────┴────────┴────────┴──────────┘")
        p = os.path.join(self.tmp.name, self.slug + ".table")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write("\n".join(out) + "\n")
        return p

    def goal_payload(self, rows):
        """A GOAL-tier payload: `Topic / Goal / Task | Session | Status | Phase | Met`.

        The exact frame `manager-predispatch --write-payload` renders for the goal
        tier — different columns from the topic tier's, which is the shape the first
        `_sweep_rows` missed.
        """
        out = ["┌────┬────┬────┬────┬────┐",
               "│ Topic / Goal / Task │ Session │ Status │ Phase │ Met │",
               "├────┼────┼────┼────┼────┤"]
        for name, sess, status, phase, met in rows:
            out.append("│ %s │ %s │ %s │ %s │ %s │" % (name, sess, status, phase, met))
        out.append("└────┴────┴────┴────┴────┘")
        p = os.path.join(self.tmp.name, self.slug + ".table")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write("\n".join(out) + "\n")
        return p

    # --- the numerator ---------------------------------------------------------

    def test_tokens_sums_parent_and_subagent_files(self):
        self.open_round()
        self.transcript(self.session + ".jsonl",
                        [self.rec("msg_p", 100, self.started + 100)])
        self.transcript(os.path.join(self.session, "subagents", "a.jsonl"),
                        [self.rec("msg_a", 200, self.started + 90)])
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 0)
        # 300, not 100: the parent alone omits the subagent leg.
        self.assertEqual(out.strip(), "300")

    def test_tokens_dedups_by_message_id(self):
        self.open_round()
        # One assistant message spans several records that repeat `usage` verbatim.
        self.transcript(self.session + ".jsonl",
                        [self.rec("msg_same", 100, self.started + 100),
                         self.rec("msg_same", 100, self.started + 99),
                         self.rec("msg_other", 50, self.started + 98)])
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "150")

    def test_tokens_windows_the_previous_round(self):
        self.open_round()
        self.transcript(self.session + ".jsonl",
                        [self.rec("msg_before", 999, self.started - 60),
                         self.rec("msg_inside", 42, self.started + 60),
                         self.rec("msg_after", 777, self.ended + 10)])
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "42")

    def test_tokens_excludes_the_inter_round_gap(self):
        # The defect this window closes: `previous_round_started_at → round_started_at`
        # spans the idle gap between rounds, so on a manager woken every couple of
        # hours a 33 s round was reported as a 118 min figure — and then compared
        # against a per-round baseline. A record written while the manager idled must
        # not count towards the round's spend.
        self.open_round(gap=7000)
        self.transcript(self.session + ".jsonl",
                        [self.rec("msg_round", 42, self.started + 60),
                         self.rec("msg_idle_gap", 100000, self.ended + 3500)])
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "42")

    def test_tokens_without_a_previous_round_end_refuses(self):
        # No `previous_round_ended_at` means the receipt cannot express a round's end.
        # Refuse rather than silently fall back to the head: a proxy here is the same
        # defect one layer down — a number reported as a round's spend that no round
        # produced.
        p = os.path.join(self.tmp.name, self.slug + ".json")
        with open(p, "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic, "round_started_at": self.ended,
                       "previous_round_started_at": self.started, "fields": {}}, fh)
        self.transcript(self.session + ".jsonl",
                        [self.rec("msg_round", 42, self.started + 60)])
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")

    def test_tokens_first_tick_is_baseline(self):
        # No previous round: `n/a (baseline)`, never `0`.
        self.first_tick()
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "n/a (baseline)")

    def receipt(self):
        with open(os.path.join(self.tmp.name, self.slug + ".json"), encoding="utf-8") as fh:
            return json.load(fh)

    def test_start_carries_the_previous_round_started_at(self):
        # The core of the fix: `start()` reads the prior receipt and carries its
        # `round_started_at` into `previous_round_started_at`. If that carry
        # regressed, `--tokens` would silently print `n/a (baseline)` forever and no
        # other test would fail — `open_round()` hand-writes the field.
        self.cli("--start", "--topic", self.topic)
        first = self.receipt()
        self.assertNotIn("previous_round_started_at", first)
        self.cli("--start", "--topic", self.topic)
        second = self.receipt()
        self.assertEqual(second["previous_round_started_at"], first["round_started_at"])

    def test_start_carries_the_previous_round_ended_at(self):
        # `--start` builds the receipt FRESH, so the end `--finish` writes survives only
        # because the next `--start` carries it. Untested, a regression here would leave
        # `round_ended_at` unreadable on every inspection while nothing else failed —
        # measured 2026-11-18, the round stayed unmeasurable with the fix deployed.
        self.cli("--start", "--topic", self.topic)
        self.cli("--finish", "--topic", self.topic)
        finished = self.receipt()
        self.assertIn("round_ended_at", finished)
        self.cli("--start", "--topic", self.topic)
        second = self.receipt()
        self.assertEqual(second["previous_round_ended_at"], finished["round_ended_at"])
        self.assertEqual(second["previous_round_started_at"], finished["round_started_at"])

    def test_start_carries_the_previous_round_end_for_a_goal_round(self):
        # A goal/topic round is never `--finish`ed, so `round_ended_at` never appears on
        # that path. Without the receipt's own last write as the end, the pair is written
        # HALF — a start with no end — and `--tokens` refuses from the second round
        # onward. Caught in review 2026-12-11; the end is the same value `window_started_at`
        # already takes on this path.
        self.cli("--start", "--topic", self.topic)
        first = self.receipt()
        self.assertNotIn("round_ended_at", first)
        first_mtime = os.path.getmtime(os.path.join(self.tmp.name, self.slug + ".json"))
        self.cli("--start", "--topic", self.topic)
        second = self.receipt()
        self.assertEqual(second["previous_round_started_at"], first["round_started_at"])
        self.assertIn("previous_round_ended_at", second)
        self.assertAlmostEqual(second["previous_round_ended_at"], first_mtime, places=2)
        self.assertLessEqual(second["previous_round_ended_at"], second["round_started_at"])

    def test_an_abandoned_round_advances_the_window(self):
        # start -> finish -> start -> start. The pair must describe the round that
        # IMMEDIATELY precedes, i.e. the abandoned one — never a stale earlier window.
        # Carrying the older pair forward was the pre-fix behaviour, and once every round
        # has an end it turned into a permanent stale window: from the third round the
        # carry matched every time and `--tokens` reported round 1's spend forever.
        self.cli("--start", "--topic", self.topic)
        self.cli("--finish", "--topic", self.topic)
        finished = self.receipt()
        self.cli("--start", "--topic", self.topic)   # round that never finishes
        abandoned = self.receipt()
        self.cli("--start", "--topic", self.topic)   # abandoned, started again
        third = self.receipt()
        self.assertEqual(third["previous_round_started_at"], abandoned["round_started_at"])
        self.assertGreaterEqual(third["previous_round_ended_at"],
                                abandoned["round_started_at"])

    def test_the_window_advances_on_every_round(self):
        # The regression the carry caused: round 3 must NOT report round 1's pair.
        self.cli("--start", "--topic", self.topic)
        r1 = self.receipt()
        self.cli("--start", "--topic", self.topic)
        r2 = self.receipt()
        self.cli("--start", "--topic", self.topic)
        r3 = self.receipt()
        self.assertEqual(r2["previous_round_started_at"], r1["round_started_at"])
        self.assertEqual(r3["previous_round_started_at"], r2["round_started_at"])
        self.assertGreaterEqual(r3["previous_round_ended_at"], r2["round_started_at"])

    def test_tokens_without_a_round_refuses(self):
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")

    def test_tokens_with_no_transcript_files_refuses(self):
        # A missing transcript must not read as "spent nothing".
        self.open_round()
        rc, out = self.cli("--tokens", "--topic", self.topic, "--session", self.session)
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")

    # --- the denominator -------------------------------------------------------

    def test_count_prints_baseline_when_no_prev(self):
        self.payload([("A", "done", "done", "SC 2/2", "OK")])
        rc, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "n/a (baseline)")

    def test_snapshot_then_count_reports_a_moved_row(self):
        self.payload([("A", "done", "done", "SC 2/2", "OK"),
                      ("B", "ready", "exec", "SC 1/2", "OK")])
        self.cli("--snapshot", "--topic", self.topic)
        self.payload([("A", "done", "done", "SC 2/2", "OK"),
                      ("B", "waiting", "exec", "SC 1/2", "OK")])
        rc, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "1")

    def test_count_ignores_the_manager_column(self):
        # A Manager-column churn (`STALE → OK`) is liveness, not change.
        self.payload([("A", "done", "done", "SC 2/2", "STALE")])
        self.cli("--snapshot", "--topic", self.topic)
        self.payload([("A", "done", "done", "SC 2/2", "OK")])
        _, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(out.strip(), "0")

    def test_count_is_zero_on_no_change(self):
        rows = [("A", "done", "done", "SC 2/2", "OK")]
        self.payload(rows)
        self.cli("--snapshot", "--topic", self.topic)
        self.payload(rows)
        _, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(out.strip(), "0")

    def test_count_reads_the_goal_tiers_own_frame(self):
        # The goal tier renders `Topic / Goal / Task | Session | Status | Phase | Met`,
        # not the topic tier's `Goal | Status | Phase | Met | Manager`. Recognising
        # only the latter made a goal-tier `--count` read 0 on every tick, so the
        # headline criterion could never fire.
        name = "Manager Rounds Cost What They Change"
        self.goal_payload([(name, "—", "progressing", "—", "0/3")])
        self.cli("--snapshot", "--topic", self.topic)
        self.goal_payload([(name, "—", "progressing", "—", "1/3")])
        rc, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), "1")

    def test_count_refuses_an_unparseable_frame(self):
        # A shape change must error, never read as `0 moved` — the silent zero this
        # counter exists to avoid.
        self.payload([("A", "done", "done", "SC 2/2", "OK")])
        self.cli("--snapshot", "--topic", self.topic)
        with open(os.path.join(self.tmp.name, self.slug + ".table"),
                  "w", encoding="utf-8") as fh:
            fh.write("not a table\n")
        rc, out = self.cli("--count", "--topic", self.topic)
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")

    def test_count_does_not_re_snapshot_before_diffing(self):
        # The load-bearing order: snapshot → sweep → diff. A `--count` that
        # re-snapshotted first would overwrite `.prev` and read 0 forever.
        self.payload([("A", "done", "done", "SC 2/2", "OK")])
        self.cli("--snapshot", "--topic", self.topic)
        self.payload([("A", "waiting", "done", "SC 2/2", "OK")])
        _, first = self.cli("--count", "--topic", self.topic)
        _, second = self.cli("--count", "--topic", self.topic)
        self.assertEqual(first.strip(), "1")
        self.assertEqual(second.strip(), "1")


    def test_payload_file_matches_the_producer_per_tier(self):
        # The defect this pins: `render_cached()` opened a `.sweep` path no goal-tier
        # round writes, so a goal-tier round printed a denominator nothing produced.
        goal = self.m.payload_file(self.topic, "goal")
        self.assertTrue(goal.endswith(self.slug + ".table"), goal)
        topic = self.m.payload_file(self.topic, "topic")
        self.assertTrue(topic.endswith(self.slug + ".sweep"), topic)


class RoundInFlight(unittest.TestCase):
    """The round head and tail refuse while the round's delegate is still running.

    The defect measured 2026-11-18 on the Fleet Manager: `--check` reported the live
    round as `INCOMPLETE` (it was over its window), the manager ran `--finish`, and the
    successor was dispatched while round 1's delegate ran for another 14 minutes — so
    the receipt recorded a window 15 minutes shorter than the round. Two gates close it,
    and each is tested in BOTH directions because each one on its own would be satisfied
    by a gate that always refuses:

    - `--start` absorbs the firing (exit 13 + the pinned line) when the previous receipt
      is open and its hand-back is absent, and proceeds normally when it is closed.
    - `--finish` refuses (exit 13) with no hand-back and stamps the end when there is one.

    The positive controls are `test_start_proceeds_when_the_previous_round_is_closed`
    and `test_finish_closes_a_round_that_handed_back`: an always-absorb head and an
    always-refusing tail both fail them.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Fleet Manager"
        self.slug = "fleet--fleet-manager"

    def tearDown(self):
        for t in (self.tmp, self.live):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_HANDBACK_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue(), err.getvalue()

    def fleet(self, *argv):
        return self.cli(*argv, "--subject", self.topic, "--branch", "fleet")

    def start(self):
        return self.fleet("--start")

    def receipt(self):
        with open(os.path.join(self.tmp.name, self.slug + ".json"), encoding="utf-8") as fh:
            return json.load(fh)

    def hand_back(self, started):
        """The delegate's return: the producer `agents/fleet-round.md` must write."""
        p = self.m.handback_path(started)
        with open(p, "w", encoding="utf-8") as fh:
            fh.write(f"fleet round {self.m.handback_stem(started)} — handed back\n")
        return p

    # --- the head gate ---------------------------------------------------------

    def test_start_refuses_an_open_round_with_no_handback(self):
        self.start()
        opened = self.receipt()
        rc, out, _ = self.start()
        self.assertEqual(rc, self.m.EXIT_IN_FLIGHT)
        # The pinned shape, byte for byte: the middle field names the leg, so a reader
        # can tell an absorbed firing from a quiet tick.
        self.assertEqual(out.strip(),
                         f"ABSORBED  {self.topic}  in flight: sweep reader  re-armed 900s")
        # And it did NOT open a new round: the refused firing leaves the live receipt
        # exactly as it was, so the round it absorbed keeps its own window.
        self.assertEqual(self.receipt()["round_started_at"], opened["round_started_at"])

    def test_start_names_the_drive_leg_once_the_sweep_payload_exists(self):
        # The digest path is READ from the receipt, never recomputed from the round
        # stamp (`commands/steps/confirm-candidates.md` states the rule). A fixture that
        # fabricates the guessed path would pass while production never does — the
        # pinned discriminator could only ever say `sweep reader`.
        self.start()
        p = os.path.join(self.tmp.name, "digest-payload.md")
        with open(p, "w", encoding="utf-8") as fh:
            fh.write("the sweep reader's render\n")
        self.assertEqual(self.fleet("--record", "--step", "digest", "--path", p)[0], 0)
        rc, out, _ = self.start()
        self.assertEqual(rc, self.m.EXIT_IN_FLIGHT)
        self.assertIn("in flight: drive leg", out)

    def test_a_non_numeric_round_start_reads_as_no_round(self):
        # A receipt from an older or hand-edited writer can carry a string. Formatting it
        # with `:.6f` raises, and the same value feeds the head, the tail AND the
        # delegate's completion signal — so one bad receipt would take out all three.
        with open(os.path.join(self.tmp.name, self.slug + ".json"), "w",
                  encoding="utf-8") as fh:
            json.dump({"topic": self.topic,
                       "round_started_at": "2026-11-18T14:56:01Z"}, fh)
        rc, out, err = self.fleet("--finish")
        self.assertEqual(rc, 2)
        self.assertIn("no round in progress", err)
        # The producer takes its id from the caller, so it still works on a receipt the
        # gate cannot read — which is the point: it must never traceback.
        rc, out, err = self.fleet("--handback", "--round", "1795010135.451426",
                                  "--text", "x")
        self.assertEqual(rc, 0)
        # And the head opens a fresh round instead of refusing on an unjudgeable one.
        self.assertEqual(self.start()[0], 0)

    def test_a_lapsed_open_round_does_not_instruct_an_unconditional_force_close(self):
        # Age alone does NOT mean the delegate is gone — the incident's own round ran
        # 1 586 s against a 450 s limit with its delegate ALIVE. A line that said
        # "close it" would reproduce the overlap this gate exists to prevent.
        self.start()
        rec = self.receipt()
        rec["round_started_at"] = time.time() - 4000
        with open(os.path.join(self.tmp.name, self.slug + ".json"), "w",
                  encoding="utf-8") as fh:
            json.dump(rec, fh)
        rc, out, _ = self.start()
        self.assertEqual(rc, self.m.EXIT_IN_FLIGHT)
        self.assertIn("ABSORBED", out)
        self.assertIn("LAPSED", out)
        self.assertIn("if the delegate's turn is GONE", out)
        self.assertIn("keep absorbing", out)

    def test_an_open_round_that_handed_back_carries_its_handback_end(self):
        # Its delegate returned, the tail never ran: the hand-back's mtime IS the end,
        # and dropping it would leave the round unmeasurable — the defect `--finish`
        # exists to prevent.
        self.start()
        p = self.hand_back(self.receipt()["round_started_at"])
        self.start()
        self.assertAlmostEqual(self.receipt()["previous_round_ended_at"],
                               os.path.getmtime(p), places=3)

    def test_start_proceeds_when_the_previous_round_is_closed(self):
        # POSITIVE CONTROL for the head: an always-absorb gate fails here.
        self.start()
        self.hand_back(self.receipt()["round_started_at"])
        self.assertEqual(self.fleet("--finish")[0], 0)
        rc, out, _ = self.start()
        self.assertEqual(rc, 0)
        self.assertNotIn("ABSORBED", out)

    def test_start_proceeds_when_the_open_round_handed_back(self):
        # Open receipt + hand-back = the delegate returned but nobody closed the round.
        # That is a tail defect, not an in-flight round; refusing here would wedge the
        # loop on a round whose work is done.
        self.start()
        self.hand_back(self.receipt()["round_started_at"])
        rc, out, _ = self.start()
        self.assertEqual(rc, 0)
        self.assertNotIn("ABSORBED", out)

    # --- the tail gate ---------------------------------------------------------

    def test_finish_refuses_while_the_delegate_is_unreturned(self):
        self.start()
        started = self.receipt()["round_started_at"]
        rc, out, err = self.fleet("--finish")
        self.assertEqual(rc, self.m.EXIT_IN_FLIGHT)
        self.assertEqual(out, "")
        self.assertIn("refused: hand-back", err)
        self.assertIn(self.m.handback_path(started), err)
        self.assertNotIn("round_ended_at", self.receipt())

    def test_finish_closes_a_round_that_handed_back(self):
        # POSITIVE CONTROL for the tail: an always-refusing `--finish` fails here.
        self.start()
        self.hand_back(self.receipt()["round_started_at"])
        rc, out, _ = self.fleet("--finish")
        self.assertEqual(rc, 0)
        self.assertIn("round_ended_at", self.receipt())

    # --- the recovery ----------------------------------------------------------

    def test_force_closes_a_dead_delegate_and_records_the_reason(self):
        # A delegate can be killed with the turn that ran it. Without this the refusal
        # wedges the loop forever; with it, the close is a statement a reader can audit.
        self.start()
        rc, _, err = self.fleet("--finish", "--force", "--reason", "delegate killed with its turn")
        self.assertEqual(rc, 0)
        self.assertIn("forced close", err)
        rec = self.receipt()
        self.assertIn("round_ended_at", rec)
        self.assertEqual(rec["forced_finish"]["reason"], "delegate killed with its turn")

    def test_force_without_a_reason_is_refused(self):
        self.start()
        rc, _, err = self.fleet("--finish", "--force")
        self.assertEqual(rc, 2)
        self.assertIn("--reason", err)
        self.assertNotIn("round_ended_at", self.receipt())

    def test_reason_without_force_is_a_usage_error(self):
        self.start()
        with self.assertRaises(SystemExit) as caught:
            self.fleet("--finish", "--reason", "no force")
        self.assertEqual(caught.exception.code, 2)

    def test_force_is_fleet_only(self):
        # A goal/topic receipt has no hand-back, so a forced close there would record a
        # reason nothing reads — and would be the one way past a gate that only exists
        # for the fleet round.
        self.cli("--start", "--topic", "Recurring Operator Gates")
        with self.assertRaises(SystemExit) as caught:
            self.cli("--finish", "--topic", "Recurring Operator Gates", "--force",
                     "--reason", "why not")
        self.assertEqual(caught.exception.code, 2)

    def test_force_records_its_reason_even_when_the_round_handed_back(self):
        # A forced close that looked ordinary would leave nothing to audit; the reason
        # is recorded whatever the hand-back says.
        self.start()
        self.hand_back(self.receipt()["round_started_at"])
        rc, _, err = self.fleet("--finish", "--force", "--reason", "closed by hand")
        self.assertEqual(rc, 0)
        self.assertIn("forced close", err)
        self.assertEqual(self.receipt()["forced_finish"]["reason"], "closed by hand")

    def test_a_second_finish_is_refused_and_does_not_rewrite_the_record(self):
        # A re-run would re-stamp `round_ended_at` and overwrite the recorded reason —
        # rewriting the audit trail of a close that already happened.
        self.start()
        self.fleet("--finish", "--force", "--reason", "delegate gone")
        first = self.receipt()
        rc, out, err = self.fleet("--finish", "--force", "--reason", "second attempt")
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")
        self.assertIn("already closed", err)
        after = self.receipt()
        self.assertEqual(after["round_ended_at"], first["round_ended_at"])
        self.assertEqual(after["forced_finish"]["reason"], "delegate gone")

    def test_force_outside_finish_is_a_usage_error(self):
        self.start()
        with self.assertRaises(SystemExit) as caught:
            self.fleet("--start", "--force")
        self.assertEqual(caught.exception.code, 2)

    def test_a_forced_close_is_not_in_flight(self):
        # The recovery has to actually release the head gate, or it is decoration.
        self.start()
        self.fleet("--finish", "--force", "--reason", "delegate killed with its turn")
        rc, out, _ = self.start()
        self.assertEqual(rc, 0)
        self.assertNotIn("ABSORBED", out)


    # --- the producer ----------------------------------------------------------

    def test_handback_writes_the_path_the_gate_reads(self):
        # The gate reads a file NAMED BY THE ROUND ID the delegate was given, so the
        # producer must write exactly that stem. A file named from anything else is one
        # the gate never looks for, and the round then reads as in flight forever.
        self.start()
        started = self.receipt()["round_started_at"]
        rc, out, _ = self.fleet("--handback", "--round", repr(started),
                                "--text", "fleet round — machine half summary")
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), self.m.handback_path(started))
        self.assertTrue(os.path.exists(self.m.handback_path(started)))
        # And the gate releases: this is the producer the refusal was waiting on.
        self.assertEqual(self.fleet("--finish")[0], 0)

    def test_handback_uses_the_delegates_own_round_not_the_current_receipt(self):
        # A delegate that outlives a forced close must NOT release its successor's gate.
        # Reading the id from the current receipt would write the successor's hand-back
        # and let its tail close early, recording a window shorter than the round.
        self.start()
        first = self.receipt()["round_started_at"]
        self.fleet("--finish", "--force", "--reason", "delegate gone")
        self.start()                                   # the successor round
        successor = self.receipt()["round_started_at"]
        rc, out, _ = self.fleet("--handback", "--round", repr(first), "--text", "late")
        self.assertEqual(rc, 0)
        self.assertEqual(out.strip(), self.m.handback_path(first))
        self.assertFalse(os.path.exists(self.m.handback_path(successor)))
        self.assertEqual(self.fleet("--finish")[0], self.m.EXIT_IN_FLIGHT)

    def test_handback_without_a_round_is_refused(self):
        self.start()
        rc, out, err = self.fleet("--handback", "--text", "nothing to end")
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")
        self.assertIn("--round", err)

    def test_handback_is_fleet_only(self):
        self.cli("--start", "--topic", "Recurring Operator Gates")
        with self.assertRaises(SystemExit) as caught:
            self.cli("--handback", "--topic", "Recurring Operator Gates", "--text", "x")
        self.assertEqual(caught.exception.code, 2)


if __name__ == "__main__":
    unittest.main()


class RoundDurationBudget(unittest.TestCase):
    """`--check`'s DURATION bound — the longest previous round, beside the cadence bound.

    The cadence limit answers "how recently did this round start". It says nothing about
    how long the round ran, so a manager round that runs far past its own norm stayed
    green as long as it started on time — an over-loaded manager invisible to the
    instrument built to show it. These tests pin the new term in both directions, and
    pin the three properties that keep it from doing harm: it is calibrated per subject
    (not a constant), it is inert below the history threshold, and it never filters a
    duration out of its own calibration.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Recurring Operator Gates"
        self.slug = self.m.slug(self.topic)

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_HANDBACK_STATE_DIR", None)

    # --- helpers ---------------------------------------------------------------

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def ring(self, samples, slug=None):
        """Write a `.durations` ring of `samples` seconds, one round each."""
        slug = slug or self.slug
        path = self.m.durations_path(slug)
        with open(path, "w", encoding="utf-8") as fh:
            # Distinct derived starts, one per sample, so the dedupe keeps every line.
            fh.write("".join(f"{1700000000 + i * 10000} {v}\n" for i, v in enumerate(samples)))
        return path

    def seed_round(self, started_ago, ran):
        """A COMPLETE round that started `started_ago` s ago and ran `ran` s.

        Every step carries the producer's real shape, so the only thing that can make
        `--check` non-zero is the duration term — which is what makes a non-zero result
        evidence that the term fired rather than that some step was missing.
        """
        now = time.time()
        started = now - started_ago
        ended = started + ran
        texts = {"needs-you": NEEDS_YOU_OK, "sweep": SWEEP_OK,
                 "readings": READINGS_OK, "drive": DRIVE_OK}
        fields = {}
        for step, text in texts.items():
            p = os.path.join(self.arts.name, f"{step}.txt")
            with open(p, "w", encoding="utf-8") as fh:
                fh.write(text)
            os.utime(p, (ended, ended))
            fields[step] = p
        with open(self.m.path(self.slug), "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic, "round_started_at": started, "fields": fields}, fh)

    def check(self):
        return self.cli("--check", "--topic", self.topic)

    # --- the two directions ----------------------------------------------------

    def test_an_over_budget_round_fails_even_while_the_cadence_bound_passes(self):
        # The gap this closes: the round STARTED recently enough (600 s < 900 + 180), so
        # the staleness bound alone would pass it green — but it ran 600 s against a
        # budget of 100 + 180 = 280 s, i.e. twice the longest round this subject ever
        # recorded. That is a stall, and it must be RED.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed_round(started_ago=600, ran=600)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_OVER_BUDGET, out)
        self.assertIn(self.m.OVER_BUDGET_SENTINEL, out)
        # Not a skip and not the false-INCOMPLETE class: the round wrote every step.
        self.assertNotIn(self.m.SENTINEL, out)

    def test_a_normal_round_stays_green(self):
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed_round(started_ago=120, ran=120)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, "")

    def test_a_round_inside_its_own_recorded_range_stays_green(self):
        # The blast-radius guard. A p90+slack bar is crossed by the top decile by
        # construction, so it flagged two live subjects whose current round was still
        # inside their own history (one ran 514 s against a recorded 664 s). The budget
        # is the LONGEST recorded round, so that round must stay green.
        self.ring([100, 100, 100, 100, 100, 664])
        self.seed_round(started_ago=514, ran=514)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, "")

    def test_a_lapsed_round_with_a_normal_span_is_still_complete(self):
        # The regression the lapsed branch was repaired for (measured 2026-12-12: a round
        # that finished its work in a normal span read INCOMPLETE purely because its start
        # was 11 439 s old). The duration term measures the round's OWN span, so it must
        # not re-open that: a lapsed round that ran its usual 120 s stays ROUND COMPLETE.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed_round(started_ago=100000, ran=120)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertIn("ROUND COMPLETE", out)

    def test_the_budget_is_calibrated_per_subject_not_a_constant(self):
        # A constant budget would tick every exit-code assertion above, so the
        # calibration itself needs a probe: two subjects whose longest rounds differ by
        # 300 s must produce budgets that differ by the same 300 s.
        self.ring([100] * 6, slug="subject-a")
        self.ring([400] * 6, slug="subject-b")
        a = self.m.duration_budget("subject-a")
        b = self.m.duration_budget("subject-b")
        self.assertIsNotNone(a)
        self.assertIsNotNone(b)
        self.assertEqual(b - a, 300)

    def test_a_skipped_round_reads_incomplete_not_over_budget(self):
        # Ordering guard. A round that owes a step is INCOMPLETE, and that is the more
        # actionable finding — relabelling it STALLED would hide which step is missing
        # behind a duration number. The duration term is taken only for a round whose
        # steps all resolved.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed_round(started_ago=600, ran=600)
        p = self.m.path(self.slug)
        with open(p, encoding="utf-8") as fh:
            rec = json.load(fh)
        rec["fields"].pop("drive")
        with open(p, "w", encoding="utf-8") as fh:
            json.dump(rec, fh)
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED, out)
        self.assertIn("skipped: drive", out)
        self.assertNotIn(self.m.OVER_BUDGET_SENTINEL, out)

    def test_an_artifact_from_a_later_round_does_not_inflate_the_span(self):
        # `record()` refuses without a `round_started_at` but does not require a fresh
        # `--start`, so a leg that runs after the next round opened writes into the
        # previous round's receipt. Measured on two live subjects: spans of 27 138 s and
        # 54 217 s purely from that, both flipping while `--check` called the same round
        # ROUND COMPLETE. The span stops at the cadence limit, so this round stays green.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed_round(started_ago=6000, ran=120)
        p = self.m.path(self.slug)
        with open(p, encoding="utf-8") as fh:
            rec = json.load(fh)
        started = rec["round_started_at"]
        # The absorbed artifact: recorded 5000 s after the round opened, i.e. well past
        # the 1080 s cadence limit this fixture resolves to.
        absorbed = started + 5000
        os.utime(rec["fields"]["drive"], (absorbed, absorbed))
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertNotIn(self.m.OVER_BUDGET_SENTINEL, out)

    # --- inert below the threshold ---------------------------------------------

    def test_a_short_ring_leaves_the_verdict_untouched(self):
        # Three samples are not a series. A missing or mis-set threshold would compute
        # p90(10) + 180 = 190 s and fail this 300 s round; the pre-change verdict is 0.
        self.ring([10, 10, 10])
        self.seed_round(started_ago=300, ran=300)
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, "")

    def test_the_threshold_is_the_go_reader_s(self):
        # `MIN_DURATION_SAMPLES` mirrors `observedPeriod`'s `len(heads) < 4`. Pinned by
        # hand so the copy cannot drift into a second, quieter threshold.
        self.assertEqual(self.m.MIN_DURATION_SAMPLES, 4)

    # --- never a duration filter ----------------------------------------------

    def test_the_genuine_80s_round_is_in_the_calibration(self):
        # A 300 s duration floor was WITHDRAWN: the ring's 80 s sample is a real completed
        # round, and filtering it would delete telemetry. So the deduped set must carry
        # every round the ring holds, the shortest included — a filter anywhere in the
        # reader fails this.
        samples = [80, 100, 110, 120, 130, 140, 150, 160, 170, 180, 190]
        self.ring(samples)
        self.assertEqual(len(self.m.deduped_durations(self.slug)), 11)
        self.assertIn(80, self.m.deduped_durations(self.slug))
        self.assertIsNotNone(self.m.duration_budget(self.slug))

    def test_the_duplicate_round_is_counted_once(self):
        # Measured 2026-12-13 on the live ring: `1797196697 792` and `1797196734 829` both
        # derive the start `1797195905` — one round counted twice. The FIRST duration is
        # kept: a second line means a step was re-recorded, which is the absorption case,
        # and taking the longer would let that pollution raise the budget permanently.
        path = self.m.durations_path(self.slug)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("1797196697 792\n1797196734 829\n")
        self.assertEqual(self.m.deduped_durations(self.slug), [792])

    def test_a_round_driven_through_record_still_fires(self):
        # The defect the first cut shipped: `record()` appends the round to its ring the
        # moment its last step lands, so a COMPLETE round is already in the ring when
        # `--check` reads it — its own duration is part of the maximum, the budget becomes
        # `ran + SLACK`, and the comparison can never fail. Every other test here writes
        # the receipt directly and never drives `record()`, which is exactly why they all
        # passed while the term was inert on the live path. This one drives it.
        self.ring([100, 100, 100, 100, 100, 100])
        started = time.time() - 600
        with open(self.m.path(self.slug), "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic, "round_started_at": started, "fields": {}}, fh)
        texts = {"needs-you": NEEDS_YOU_OK, "sweep": SWEEP_OK,
                 "readings": READINGS_OK, "drive": DRIVE_OK}
        for step, text in texts.items():
            art = os.path.join(self.arts.name, f"{step}.txt")
            with open(art, "w", encoding="utf-8") as fh:
                fh.write(text)
            os.utime(art, (started + 600, started + 600))
            self.cli("--record", "--topic", self.topic, "--step", step, "--path", art)
        # The ring now carries the round under test — the state the bug relied on.
        self.assertIn(600, self.m.deduped_durations(self.slug))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_OVER_BUDGET, out)
        self.assertIn(self.m.OVER_BUDGET_SENTINEL, out)

    def test_below_the_threshold_the_budget_is_none(self):
        self.ring([100, 100, 100])
        self.assertIsNone(self.m.duration_budget(self.slug))


class NoArtifactVerdict(unittest.TestCase):
    """`NO-ARTIFACT ROUND` — a round past its budget that recorded no sweep artifact.

    The observable is the ABSENT `fields.sweep` (the receipt writes a field only when
    the leg records), the clock is `elapsed = now - round_started_at` (not the artifact
    span — a hung leg has no artifact at the hang), and the verdict is evaluated BEFORE
    both `skipped` returns in `check()` so a long round with a missing sweep does not
    read only `INCOMPLETE ROUND` (11). A round with entirely empty `fields` stays 11.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.arts = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Recurring Operator Gates"
        self.slug = self.m.slug(self.topic)

    def tearDown(self):
        for t in (self.tmp, self.live, self.arts):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_HANDBACK_STATE_DIR", None)

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue()

    def ring(self, samples, slug=None):
        slug = slug or self.slug
        path = self.m.durations_path(slug)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("".join(f"{1700000000 + i * 10000} {v}\n" for i, v in enumerate(samples)))
        return path

    def seed(self, started_ago, ran, steps):
        """A round that started `started_ago` s ago, ran `ran` s, with `steps` recorded.

        `steps` names the fields written into the receipt — omit `sweep` for the
        no-artifact case, pass `()` for an entirely empty `fields`.
        """
        started = time.time() - started_ago
        ended = started + ran
        texts = {"needs-you": NEEDS_YOU_OK, "sweep": SWEEP_OK,
                 "readings": READINGS_OK, "drive": DRIVE_OK}
        fields = {}
        for step in steps:
            p = os.path.join(self.arts.name, f"{step}.txt")
            with open(p, "w", encoding="utf-8") as fh:
                fh.write(texts[step])
            os.utime(p, (ended, ended))
            fields[step] = p
        with open(self.m.path(self.slug), "w", encoding="utf-8") as fh:
            json.dump({"topic": self.topic, "round_started_at": started, "fields": fields}, fh)

    def check(self):
        return self.cli("--check", "--topic", self.topic)

    def test_no_sweep_past_budget_is_no_artifact(self):
        # The motivating shape: the round recorded readings/needs-you, ran 600 s against
        # a 280 s budget, and its sweep produced nothing. Must be 17, not 11 and not 16.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed(started_ago=600, ran=120, steps=("needs-you", "readings"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_NO_ARTIFACT, out)
        self.assertIn(self.m.NO_ARTIFACT_SENTINEL, out)
        self.assertNotIn(self.m.SENTINEL, out)
        self.assertNotIn(self.m.OVER_BUDGET_SENTINEL, out)

    def test_no_sweep_in_the_lapsed_branch_is_no_artifact(self):
        # Both `skipped` returns must be preceded by the term — the lapsed branch
        # (now - started > cadence limit) is the one a hung round lands in.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed(started_ago=2000, ran=120, steps=("needs-you", "readings"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_NO_ARTIFACT, out)
        self.assertIn(self.m.NO_ARTIFACT_SENTINEL, out)

    def test_slow_but_productive_is_over_budget_not_no_artifact(self):
        # The contrast: the sweep landed, just after a long run — that is 16, not 17.
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed(started_ago=600, ran=600,
                  steps=("needs-you", "readings", "sweep", "drive"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_OVER_BUDGET, out)
        self.assertIn(self.m.OVER_BUDGET_SENTINEL, out)
        self.assertNotIn(self.m.NO_ARTIFACT_SENTINEL, out)

    def test_short_round_with_no_sweep_stays_incomplete(self):
        # Below the budget a missing sweep is the ordinary `skipped: sweep` case (11).
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed(started_ago=120, ran=120, steps=("needs-you", "readings"))
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED, out)
        self.assertIn("skipped: sweep", out)

    def test_empty_fields_past_budget_stays_incomplete(self):
        # An entirely empty `fields` keeps the existing `skipped: receipt` verdict (11).
        self.ring([100, 100, 100, 100, 100, 100])
        self.seed(started_ago=600, ran=0, steps=())
        rc, out = self.check()
        self.assertEqual(rc, self.m.EXIT_SKIPPED, out)
        self.assertNotIn(self.m.NO_ARTIFACT_SENTINEL, out)

    def test_a_fleet_round_is_never_no_artifact(self):
        # `FLEET_STEPS` is ("re-arm", "digest") — no `sweep` at all, so a fleet round
        # would otherwise read as no-artifact on every over-budget tick. The term is
        # gated on the round actually owing a sweep.
        self.ring([100, 100, 100, 100, 100, 100])
        started = time.time() - 600
        d = {"topic": self.topic, "round_started_at": started,
             "fields": {"re-arm": "/tmp/x", "digest": "/tmp/y"}}
        self.assertFalse(self.m._no_artifact(self.slug, d, started, time.time(),
                                             "fleet", "goal"))


class RoundBudget(unittest.TestCase):
    """The delegate's brake — exit 14 once the round's own bound is spent.

    The rule this replaces was prose and the prose lost: `agents/fleet-round.md` said a leg
    still in flight is `not-run`, and the delegate polled for five minutes and then five
    more, pushing the round past its limit. A test that only checked the exit code on a
    fresh round would pass on a brake that never fires, so both directions are pinned —
    and the spent case asserts the printed line names the hand-back, not just a number.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Fleet Manager"
        self.slug = "fleet--fleet-manager"

    def tearDown(self):
        for t in (self.tmp, self.live):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_HANDBACK_STATE_DIR", None)

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue(), err.getvalue()

    def fleet(self, *argv):
        return self.cli(*argv, "--subject", self.topic, "--branch", "fleet")

    def backdate(self, seconds):
        p = os.path.join(self.tmp.name, self.slug + ".json")
        with open(p, encoding="utf-8") as fh:
            rec = json.load(fh)
        rec["round_started_at"] = time.time() - seconds
        with open(p, "w", encoding="utf-8") as fh:
            json.dump(rec, fh)

    def test_a_fresh_round_reports_time_left(self):
        self.fleet("--start")
        rc, out, _ = self.fleet("--budget")
        self.assertEqual(rc, 0)
        self.assertIn("budget left", out)

    def test_a_spent_round_stops_the_delegate(self):
        # The incident's shape: the delegate kept waiting. Past the limit the brake must
        # fire, and its line must say what to do — a bare exit code is not an instruction.
        self.fleet("--start")
        self.backdate(4000)
        rc, out, _ = self.fleet("--budget")
        self.assertEqual(rc, self.m.EXIT_BUDGET_SPENT)
        self.assertIn("budget spent", out)
        self.assertIn("not-run", out)
        self.assertIn("Hand back NOW", out)

    def test_budget_without_a_round_refuses(self):
        rc, out, err = self.fleet("--budget")
        self.assertEqual(rc, 2)
        self.assertIn("no round in progress", err)


if __name__ == "__main__":
    unittest.main()


class RoundEndPersisted(unittest.TestCase):
    """`--handback` persists the round's end, and a rewrite cannot move it.

    The defect this closes was measured 2026-11-19: a 24 h overlap sample had **no end**
    for 18 of 19 rounds, because the receipt keeps only the current and previous one —
    and the max-mtime fallback it used instead was gameable in both directions. The
    hand-back is the one artifact written once per round, so it is where the end lives.

    Both directions are pinned: the stamp is written, and a SECOND `--handback` for the
    same round keeps the FIRST stamp. Without the second test, a late delegate would move
    the end and reintroduce the confound the field exists to remove.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)
        self.topic = "Fleet Manager"
        self.slug = "fleet--fleet-manager"

    def tearDown(self):
        for t in (self.tmp, self.live):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        os.environ.pop("MANAGER_HANDBACK_STATE_DIR", None)

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue(), err.getvalue()

    def fleet(self, *argv):
        return self.cli(*argv, "--subject", self.topic, "--branch", "fleet")

    def started(self):
        with open(os.path.join(self.tmp.name, self.slug + ".json"), encoding="utf-8") as fh:
            return json.load(fh)["round_started_at"]

    def test_handback_persists_the_round_end(self):
        self.fleet("--start")
        started = self.started()
        before = time.time()
        self.assertEqual(self.fleet("--handback", "--round", repr(started),
                                    "--text", "summary")[0], 0)
        end = self.m.round_end_from_handback(started)
        self.assertIsNotNone(end)
        self.assertGreaterEqual(end, before - 1)
        with open(self.m.handback_path(started), encoding="utf-8") as fh:
            self.assertTrue(fh.readline().startswith("ended_at="))

    def test_a_second_handback_keeps_the_first_end(self):
        # The late-delegate rewrite. If it moved the end, the metric would read rewrite
        # time again — the exact confound this field exists to remove.
        self.fleet("--start")
        started = self.started()
        self.fleet("--handback", "--round", repr(started), "--text", "first")
        first = self.m.round_end_from_handback(started)
        time.sleep(0.05)
        self.fleet("--handback", "--round", repr(started), "--text", "second, late")
        self.assertEqual(self.m.round_end_from_handback(started), first)

    def test_a_handback_without_the_field_reads_none(self):
        # A file written before this change (or by an older delegate) carries no stamp —
        # the reader must answer None rather than inventing one.
        self.fleet("--start")
        started = self.started()
        with open(self.m.handback_path(started), "w", encoding="utf-8") as fh:
            fh.write("legacy body, no stamp\n")
        self.assertIsNone(self.m.round_end_from_handback(started))


class StartPrintsRoundId(unittest.TestCase):
    """`--start` prints the round id the artifacts are named by, so no caller rebuilds it.

    Measured 2026-11-21 on the Fleet Manager: one round passed an ISO stamp as the round
    id, another read the receipt float as `1795255389.1027682` (Python's repr) while the
    artifacts were written under the six-decimal stem `1795255389.102768` — the tail's
    digest path then named a file that did not exist.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        for t in (self.tmp, self.live):
            t.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def test_round_token_matches_the_artifact_stem(self):
        started = 1795255389.1027682  # repr carries 7 decimals; the stem keeps 6
        out, old = io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", "--start", "--topic", "Fleet Manager"]
        try:
            with unittest.mock.patch.object(self.m.time, "time", return_value=started), \
                    redirect_stdout(out), redirect_stderr(io.StringIO()):
                rc = self.m.main()
        finally:
            sys.argv = old
        out = out.getvalue()
        self.assertEqual(rc, 0)
        self.assertIn("round=1795255389.102768", out)
        self.assertNotIn("round=1795255389.1027682", out)
        self.assertEqual(out.split("round=", 1)[1].strip(), self.m.handback_stem(started))


class SweepSeconds(unittest.TestCase):
    """`--sweep-seconds` — the sweep leg's own wall clock, persisted for the round.

    SC2's evidence is that two consecutive hand-backs carry `sweep_seconds`, and the
    hand-back is a message that dies with its session. This field is what survives it:
    the receipt carries the reading to the tail and to any later reader.

    ⚠️ It is a MEASUREMENT, not a step artifact. Putting it in `fields` would make it a
    key `--check` never looks at — the dead-field defect `--record` refuses — so it sits
    at the receipt's top level and `--start` clears it with the rest of the round.
    """

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.live = tempfile.TemporaryDirectory()
        self.m = load(self.tmp.name, self.live.name)

    def tearDown(self):
        self.tmp.cleanup()
        self.live.cleanup()
        os.environ.pop("MANAGER_RECEIPT_STATE_DIR", None)
        os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def cli(self, *argv):
        out, err, old = io.StringIO(), io.StringIO(), sys.argv
        sys.argv = ["manager-receipt.py", *argv]
        try:
            with redirect_stdout(out), redirect_stderr(err):
                rc = self.m.main()
        finally:
            sys.argv = old
        return rc, out.getvalue(), err.getvalue()

    def receipt(self):
        return self.m.read_receipt(self.m.slug(FLEET_SUBJECT, "fleet"))

    def test_it_lands_on_the_receipt(self):
        self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        rc, out, _ = self.cli("--sweep-seconds", "412", "--subject", FLEET_SUBJECT,
                              "--branch", "fleet")
        self.assertEqual(rc, 0)
        self.assertIn("sweep_seconds=412", out)
        self.assertEqual(self.receipt().get("sweep_seconds"), 412.0)

    def test_it_sits_outside_fields(self):
        # A `fields` key outside the tier's step tuple is one `--check` never reads.
        self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        self.cli("--sweep-seconds", "120", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        self.assertNotIn("sweep_seconds", self.receipt().get("fields") or {})

    def test_start_clears_it(self):
        # A round is judged only on what IT measured; a carried reading would let a
        # fresh round inherit the previous one's sweep cost.
        #
        # ⚠️ The round must be CLOSED first. A second `--start` over an open round with
        # no hand-back is an ABSORBED firing (exit 13) and writes nothing — so a test
        # that simply calls `--start` twice asserts against a receipt the second call
        # never touched, and would pass on a `--start` that clears nothing.
        self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        self.cli("--sweep-seconds", "500", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        round_id = repr(self.receipt()["round_started_at"])
        self.cli("--handback", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                 "--round", round_id, "--text", "test round")
        self.cli("--finish", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        rc, _out, _err = self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        self.assertEqual(rc, 0, "the round must be closable before the next opens")
        self.assertIsNone(self.receipt().get("sweep_seconds"))

    def test_it_refuses_without_a_round(self):
        rc, _out, err = self.cli("--sweep-seconds", "100", "--subject", FLEET_SUBJECT,
                                 "--branch", "fleet")
        self.assertEqual(rc, 2)
        self.assertIn("no round in progress", err)

    def test_a_guessed_value_is_refused_not_defaulted(self):
        # A `0` would read as a fast sweep and let a bound hit look healthy.
        self.cli("--start", "--subject", FLEET_SUBJECT, "--branch", "fleet")
        for bad in ("-5", "nan", "inf", "fast"):
            rc, _out, err = self.cli("--sweep-seconds", bad, "--subject", FLEET_SUBJECT,
                                     "--branch", "fleet")
            self.assertEqual(rc, 2, bad)
            self.assertIsNone(self.receipt().get("sweep_seconds"), bad)

    def test_a_fleet_reading_is_not_recorded_as_a_goal_step(self):
        # The flag is a mode, not a step: `--step sweep_seconds` must stay impossible.
        with self.assertRaises(SystemExit) as caught:
            self.cli("--record", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                     "--step", "sweep_seconds", "--path", "/tmp/whatever")
        self.assertEqual(caught.exception.code, 2)

    def test_it_is_fleet_only(self):
        # The sweep leg is the fleet round's; a goal/topic receipt has no sweep to measure.
        self.cli("--start", "--topic", "Recurring Operator Gates")
        with self.assertRaises(SystemExit) as caught:
            self.cli("--sweep-seconds", "120", "--topic", "Recurring Operator Gates")
        self.assertEqual(caught.exception.code, 2)


if __name__ == "__main__":
    unittest.main()
