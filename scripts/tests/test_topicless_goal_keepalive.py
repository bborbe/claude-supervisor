#!/usr/bin/env python3
"""Tests for scripts/topicless-goal-keepalive.py — the fleet tier's keeper for a topicless goal.

Revived 2026-11-28 with the goal-manager tier. The leg answers one question — what should the
fleet tier do about a goal manager whose goal no topic declares — and these tests pin every
answer it may give:

  * `jump` when the goal manager is live and armed (its own round is running);
  * `resume` when it is ABSENT — the only verdict that licenses a resume;
  * `leave` when it deliberately stood down (`manager-liveness.py --stop` → STOPPED);
  * `absent` when no session was ever recorded — REPORTED, never opened;
  * `not-topicless` (exit 1) when a topic declares the goal — another tier keeps it;
  * `cannot-tell` (exit 1) when a read is undecidable — never a resume.

⚠️ **Driven through the real `scripts/owner.py`, over a real temp vault.** Only the two probes
are injected (`session_verdict`, `loop_state`) — the page reads, the verdict table, the
declaring-topic scan and `keeper_detail()` all run. An earlier version of this file replaced
the whole owner module with a fake that returned a canned `Ownership`, and so asserted a
`resume` on a reason the resolver never produces (`no-session-recorded`) while the leg itself
read the DECLARING TOPIC's verdict as the goal manager's. Neither could be seen from behind
the fake.

⚠️ The leg must never print `open`. Opening a goal manager belongs to the wrapper's flagged
tick; a keeper that opened would be a second spawn route outside every gate.
"""

import importlib.util
import io
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from unittest import mock

_HERE = pathlib.Path(__file__).resolve().parent
_SCRIPTS = _HERE.parent


def load():
    spec = importlib.util.spec_from_file_location(
        "topicless_goal_keepalive", str(_SCRIPTS / "topicless-goal-keepalive.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def load_owner():
    spec = importlib.util.spec_from_file_location("owner", str(_SCRIPTS / "owner.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class RealOwnerHarness(unittest.TestCase):
    """A temp vault, the real resolver, and the two probes answered by the fixture."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = pathlib.Path(self.tmp.name) / "vault"
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "23 Topics").mkdir(parents=True)
        self.leg = load()
        # ONE owner module for the whole test: the leg loads a fresh one per call, which would
        # silently drop every probe stub set here.
        self.o = load_owner()
        self.real_loop_state = self.o.loop_state
        self.leg._owner = lambda: self.o
        #: session id → the liveness instrument's word; anything unlisted is ABSENT.
        self.sessions = {}
        #: `(branch, subject)` → loop state; anything unlisted is OK (an armed loop).
        self.loops = {}
        self.probed = []

        def session_verdict(sid):
            self.probed.append(sid)
            return self.sessions.get(sid, "ABSENT")

        self.o.session_verdict = session_verdict
        self.o.loop_state = lambda subject, branch="goal", vault="": (
            self.loops.get((branch, subject), "OK"), "")

    def goal(self, session="gm-1", name="A Goal", folder="24 Goals"):
        line = "claude_session_id: %s\n" % session if session is not None else ""
        (self.vault / folder).mkdir(parents=True, exist_ok=True)
        (self.vault / folder / (name + ".md")).write_text(
            "---\npage_type: goal\n%s---\n# Success Criteria\n" % line, encoding="utf-8")

    def topic(self, session="tm-1", goals=("A Goal",), name="A Topic", folder="23 Topics"):
        body = "".join("- [[%s]]\n" % g for g in goals)
        (self.vault / folder).mkdir(parents=True, exist_ok=True)
        (self.vault / folder / (name + ".md")).write_text(
            "---\nclaude_session_id: %s\n---\n## Goals\n\n%s" % (session, body),
            encoding="utf-8")

    def run_leg(self, argv=(), goal="A Goal"):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.leg.main(["--vault", str(self.vault), "--goal", goal, *argv])
        return rc, out.getvalue().splitlines()


class TopiclessGoalTest(RealOwnerHarness):
    """The leg's own population: a goal no topic declares."""

    def test_a_live_armed_goal_manager_needs_no_action(self):
        self.goal("gm-1")
        self.sessions["gm-1"] = "LIVE"
        rc, lines = self.run_leg()
        self.assertEqual(0, rc)
        self.assertEqual("jump", lines[0])
        self.assertIn("goal manager gm-1 is live (session LIVE, loop OK)", lines[1])

    def test_an_absent_goal_manager_is_resumed(self):
        """A crash: the recorded session is gone and nothing stood it down."""
        self.goal("gm-1")
        rc, lines = self.run_leg()
        self.assertEqual(0, rc)
        self.assertEqual("resume", lines[0])
        self.assertIn("gm-1", lines[1])
        self.assertIn("session ABSENT", lines[1])
        self.assertIn('/supervisor:open --goal "A Goal"', lines[1])

    def test_a_deliberate_stand_down_is_left_alone(self):
        """STOPPED is a decision, not a lapse — whatever the session reads.

        Both session words are run: a stood-down manager whose tab is still open reads `LIVE`,
        and one whose tab was closed afterwards reads `ABSENT`. The second is the case a
        session-only keeper restarts, undoing the stand-down on its next tick.
        """
        self.goal("gm-1")
        self.loops[("goal", "A Goal")] = "STOPPED"
        for word in ("LIVE", "ABSENT"):
            with self.subTest(session=word):
                self.sessions["gm-1"] = word
                rc, lines = self.run_leg()
                self.assertEqual(0, rc)
                self.assertEqual("leave", lines[0])
                self.assertIn("deliberate stand-down", lines[1])

    def test_the_same_goal_without_the_stand_down_is_resumed(self):
        """The control for the case above: one fact flipped, the verdict flips with it."""
        self.goal("gm-1")
        self.loops[("goal", "A Goal")] = "OK"
        rc, lines = self.run_leg()
        self.assertEqual("resume", lines[0])

    def test_no_recorded_session_is_reported_never_opened(self):
        """Every spelling of "no id" is one fact, and none of them is probed."""
        for name, session in (("absent key", None), ("empty", ""), ("literal null", "null")):
            with self.subTest(shape=name):
                self.goal(session)
                self.probed.clear()
                rc, lines = self.run_leg()
                self.assertEqual(0, rc)
                self.assertEqual("absent", lines[0])
                self.assertIn("flagged tick", lines[1])
                self.assertEqual([], self.probed)

    def test_a_goal_with_no_page_is_reported_and_names_the_dangling_page(self):
        rc, lines = self.run_leg(goal="No Such Goal")
        self.assertEqual(0, rc)
        self.assertEqual("absent", lines[0])
        self.assertIn("no page for No Such Goal", lines[1])

    def test_an_undecidable_session_probe_never_resumes(self):
        self.goal("gm-1")
        for word in ("UNKNOWN", "AMBIGUOUS", "MALFORMED"):
            with self.subTest(session=word):
                self.sessions["gm-1"] = word
                rc, lines = self.run_leg()
                self.assertEqual(1, rc)
                self.assertEqual("cannot-tell", lines[0])
                self.assertIn("session-undecidable", lines[1])

    def test_a_loop_that_is_deliberately_not_running_never_resumes(self):
        """`SLEEPING` outranks `ABSENT`: a date-gated goal whose session died is not due."""
        self.goal("gm-1")
        self.loops[("goal", "A Goal")] = "SLEEPING"
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("cannot-tell", lines[0])

    def test_an_unreadable_goal_page_never_resumes(self):
        # A DIRECTORY named `<goal>.md` matches the page lookup and fails the read.
        (self.vault / "24 Goals" / "A Goal.md").mkdir()
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("cannot-tell", lines[0])

    def test_an_unknown_not_owner_reason_never_resumes(self):
        """`resume` is matched by name, so a reason the leg has not learned is not a licence."""
        self.goal("gm-1")
        own = self.o.Ownership(self.o.NOT_OWNER, "a-reason-from-the-future", "LIVE", "OK", "gm-1")
        self.o.keeper_detail = lambda *args, **kwargs: (
            self.o.KEEPER_FLEET, None, [("A Goal", own)])
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("cannot-tell", lines[0])
        self.assertIn("a-reason-from-the-future", lines[1])

    def test_the_folder_overrides_reach_both_reads(self):
        self.goal("gm-1", folder="goals-elsewhere")
        self.sessions["gm-1"] = "LIVE"
        rc, lines = self.run_leg(["--goals-dir", "goals-elsewhere"])
        self.assertEqual("jump", lines[0])
        # The same goal, now declared by a topic that lives in an overridden topics folder.
        self.topic("tm-1", folder="topics-elsewhere")
        rc, lines = self.run_leg(
            ["--goals-dir", "goals-elsewhere", "--topics-dir", "topics-elsewhere"])
        self.assertEqual(1, rc)
        self.assertEqual("not-topicless", lines[0])


class DeclaredGoalTest(RealOwnerHarness):
    """A goal a topic declares is not this leg's population, whatever its manager reads."""

    def test_a_dead_goal_manager_under_a_live_topic_is_never_reported_live(self):
        """THE DEFECT this class exists for.

        `of_subject(branch="goal")` answers with the declaring topic's ownership once the
        goal's own manager reads `not-owner`. The leg printed that as *"goal manager tm-1 is
        live"* — a `jump` over a goal manager that was dead. It must name the topic as the
        reason it does nothing, never borrow the topic's session as the goal's manager.
        """
        self.goal("gm-gone")
        self.topic("tm-1")
        self.sessions["tm-1"] = "LIVE"
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("not-topicless", lines[0])
        self.assertIn("declared by topic A Topic", lines[1])
        self.assertNotIn("is live", lines[1])
        self.assertNotIn("tm-1", lines[1])

    def test_no_manager_state_makes_a_declared_goal_this_legs_to_resume(self):
        """Neither a dead topic manager nor a live goal manager changes whose goal it is."""
        for goal_word, topic_word in (("ABSENT", "ABSENT"), ("LIVE", "ABSENT"),
                                      ("LIVE", "LIVE"), ("UNKNOWN", "UNKNOWN")):
            with self.subTest(goal=goal_word, topic=topic_word):
                self.goal("gm-1")
                self.topic("tm-1")
                self.sessions = {"gm-1": goal_word, "tm-1": topic_word}
                rc, lines = self.run_leg()
                self.assertEqual(1, rc)
                self.assertEqual("not-topicless", lines[0])

    def test_a_topic_that_does_not_declare_the_goal_leaves_it_topicless(self):
        """The control: a topic page beside the goal is not a declaration of it."""
        self.goal("gm-1")
        self.topic("tm-1", goals=("Another Goal",))
        self.sessions["tm-1"] = "LIVE"
        rc, lines = self.run_leg()
        self.assertEqual(0, rc)
        self.assertEqual("resume", lines[0])

    def test_an_unreadable_topics_folder_is_cannot_tell_never_topicless(self):
        """"Could not read the topics" is not "no topic declares it" — and never a resume."""
        self.goal("gm-1")
        # A DIRECTORY named `<topic>.md` makes the declaring-topic scan fail on the read.
        (self.vault / "23 Topics" / "A Topic.md").mkdir()
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("cannot-tell", lines[0])
        self.assertIn("no topic declares it", lines[1])

    def test_a_topics_folder_that_changes_between_the_two_reads_is_cannot_tell(self):
        self.goal("gm-gone")
        own = self.o.Ownership(self.o.OWNER, "live-armed", "LIVE", "OK", "tm-1")
        self.o.keeper_detail = lambda *args, **kwargs: (self.o.KEEPER_TOPIC, own, [])
        rc, lines = self.run_leg()
        self.assertEqual(1, rc)
        self.assertEqual("cannot-tell", lines[0])


class NeverOpensTest(RealOwnerHarness):
    def test_the_leg_never_opens_a_goal_manager(self):
        """Every verdict the leg can reach, and `open` is the first word of none of them."""
        shapes = (
            # (goal session, session word, goal loop, declaring topic?)
            ("gm-1", "LIVE", "OK", False),
            ("gm-1", "ABSENT", "OK", False),
            ("gm-1", "LIVE", "STOPPED", False),
            (None, "ABSENT", "OK", False),
            (None, "ABSENT", "UNARMED", False),
            ("gm-1", "UNKNOWN", "OK", False),
            ("gm-1", "ABSENT", "OK", True),
        )
        seen = set()
        for session, word, loop, declared in shapes:
            with self.subTest(session=session, word=word, loop=loop, declared=declared):
                for entry in (self.vault / "23 Topics").iterdir():
                    entry.unlink()
                self.goal(session)
                if declared:
                    self.topic("tm-1")
                self.sessions = {"gm-1": word}
                self.loops = {("goal", "A Goal"): loop}
                _, lines = self.run_leg()
                seen.add(lines[0])
                self.assertNotEqual("open", lines[0])
                self.assertNotIn("open", lines[0])
        self.assertEqual({"jump", "resume", "leave", "absent", "cannot-tell", "not-topicless"},
                         seen, "the sweep above must reach every verdict the leg can print")


class RealStandDownMarkerTest(RealOwnerHarness):
    """The stand-down this leg honours is the one `manager-liveness.py --stop` writes.

    The loop probe is the REAL one here — `owner.loop_state()` shelling out to
    `manager-liveness.py --state` — pointed at a temp state dir through the module's own
    override. A stub that returned `STOPPED` proves the leg reads a word; this proves the word
    is what the marker on disk produces, which is the half a renamed marker or a retired
    `--branch goal` would break without failing any stubbed test.
    """

    def setUp(self):
        super().setUp()
        self.o.loop_state = self.real_loop_state
        state = pathlib.Path(self.tmp.name) / "state"
        env = mock.patch.dict(os.environ, {
            "MANAGER_LIVENESS_STATE_DIR": str(state / "sweep-gate"),
            "MANAGER_GATE_LOOP_STATE_DIR": str(state / "gate-loop"),
            "MANAGER_TRANSCRIPT_PROJECTS_DIR": str(state / "projects"),
        })
        env.start()
        self.addCleanup(env.stop)
        # `--stop` guards a caller's live spawned workers when it knows who the caller is. A
        # suite run inside a Claude session must not have that guard read the runner's fleet.
        for key in ("CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID"):
            os.environ.pop(key, None)
        self.state = state / "sweep-gate"

    def stop(self):
        return subprocess.run(
            [sys.executable, str(_SCRIPTS / "manager-liveness.py"),
             "--stop", "--subject", "A Goal", "--branch", "goal"],
            capture_output=True, text=True, check=False)

    def test_a_goal_manager_stopped_by_the_real_verb_is_not_restarted(self):
        self.goal("gm-1")
        self.sessions["gm-1"] = "ABSENT"
        # The control, on the same page and the same dead session: with no marker written the
        # absence is a crash, and the leg resumes it.
        rc, lines = self.run_leg()
        self.assertEqual("resume", lines[0], lines)
        done = self.stop()
        self.assertEqual(0, done.returncode, done.stderr)
        self.assertTrue((self.state / "goal--a-goal.stopped").exists(),
                        sorted(p.name for p in self.state.iterdir()))
        self.assertEqual("STOPPED", self.o.loop_state("A Goal", "goal", str(self.vault))[0])
        rc, lines = self.run_leg()
        self.assertEqual(0, rc)
        self.assertEqual("leave", lines[0])


if __name__ == "__main__":
    unittest.main()
