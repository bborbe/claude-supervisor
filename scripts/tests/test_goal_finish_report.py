#!/usr/bin/env python3
"""Tests for scripts/goal-finish-report.py — a finished goal manager reports UP, then stands down.

When every task is done and the goal is `completed`, the goal manager reports to its nearest
live manager and then closes itself. Three targets, one per test:

  * a live declaring topic  → report to the TOPIC manager;
  * a topic that is not running → report to the FLEET manager;
  * a goal no topic declares → report to the FLEET manager.

⚠️ **The goal's OWN manager is never the answer.** A report to itself is no report at all, so
the walk starts one rung up (`owner.keeper_above`). And a goal that is not finished is a
REFUSAL — no stand-down is recorded and no page is cleared — which is the half that would
otherwise let a manager close itself over unfinished work.

⚠️ **Nothing between the page and the stop is faked.** The resolver is the real
`scripts/owner.py` over a real temp vault, with only its two probes injected
(`session_verdict`, `loop_state`); the stand-down is the real `manager-liveness --stop
--branch goal` (recording the `.reset` epoch, no `.stopped` marker) plus the page clear of
`running: false`, writing into a temp state dir through that script's own override. An
earlier version replaced `keeper_above()` with a stub that returned whatever the test set
and `stand_down()` with a list append, so "the topic is not running" was the stub's default,
an undecidable topic was never produced at all, and nothing showed that the stop this leg
records is the one `owner.py` reads back as `STOPPED`.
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

GOAL_PAGE = """---
status: {status}
{session}---
# Success Criteria

- [x] one
{extra}"""

FIELDS = ("report-to", "session", "subject", "finished", "action")


def load():
    spec = importlib.util.spec_from_file_location(
        "goal_finish_report", str(_SCRIPTS / "goal-finish-report.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def load_owner():
    spec = importlib.util.spec_from_file_location("owner", str(_SCRIPTS / "owner.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class Harness(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name)
        self.vault = root / "vault"
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "23 Topics").mkdir(parents=True)
        # ⚠️ The state tree is redirected BEFORE anything can write: the stand-down below is
        # the real verb, and without the override it would mark a goal in this machine's own
        # `~/.claude/state/sweep-gate`.
        self.state = root / "state" / "sweep-gate"
        # A fake `vault-cli` that applies the `running: false` write to the temp goal page —
        # CI has no vault-cli on PATH, and a missing binary is a reported failure by design.
        self.bindir = root / "bin"
        self.bindir.mkdir()
        fake = self.bindir / "vault-cli"
        fake.write_text("""#!/usr/bin/env python3
import json, os, sys
VAULT_PATH = "__VAULT__"
VAULT_NAME = "testvault"
argv = sys.argv[1:]
if argv[:2] == ["config", "list"]:
    print(json.dumps([{"name": VAULT_NAME, "path": VAULT_PATH}]))
    sys.exit(0)
vault = ""
if "--vault" in argv:
    i = argv.index("--vault")
    vault = argv[i + 1]
    del argv[i:i + 2]
if vault == VAULT_NAME:
    vault = VAULT_PATH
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
""".replace("__VAULT__", str(self.vault)), encoding="utf-8")
        fake.chmod(0o755)
        env = mock.patch.dict(os.environ, {
            "MANAGER_LIVENESS_STATE_DIR": str(self.state),
            "MANAGER_GATE_LOOP_STATE_DIR": str(root / "state" / "gate-loop"),
            "MANAGER_TRANSCRIPT_PROJECTS_DIR": str(root / "state" / "projects"),
            "PATH": str(self.bindir) + os.pathsep + os.environ.get("PATH", ""),
        })
        env.start()
        self.addCleanup(env.stop)
        # `--stop` guards a caller's live spawned workers when it knows who the caller is. A
        # suite run inside a Claude session must not have that guard read the runner's fleet.
        for key in ("CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID"):
            os.environ.pop(key, None)

        self.leg = load()
        self.o = load_owner()
        self.real_loop_state = self.o.loop_state
        self.leg._owner = lambda: self.o
        #: session id → the liveness instrument's word; anything unlisted is ABSENT.
        self.sessions = {}
        #: `(branch, subject)` → loop state; anything unlisted is OK (an armed loop).
        self.loops = {}
        #: Branches whose loop is read from the real `manager-liveness.py --state`.
        self.real_branches = set()
        self.o.session_verdict = lambda sid: self.sessions.get(sid, "ABSENT")

        def loop_state(subject, branch="goal", vault=""):
            if branch in self.real_branches:
                return self.real_loop_state(subject, branch, vault)
            return self.loops.get((branch, subject), "OK"), ""

        self.o.loop_state = loop_state

    def goal(self, status="completed", extra="", session=""):
        line = "claude_session_id: %s\n" % session if session else ""
        (self.vault / "24 Goals" / "A Goal.md").write_text(
            GOAL_PAGE.format(status=status, extra=extra, session=line), encoding="utf-8")

    def topic(self, session="tm-1", declares=True):
        body = "- [[A Goal]]\n" if declares else ""
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: %s\n---\n## Goals\n\n%s" % (session, body),
            encoding="utf-8")

    def live_topic(self, session="tm-1"):
        self.topic(session=session)
        self.sessions[session] = "LIVE"

    def run_it(self, argv=()):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.leg.main(["--vault", str(self.vault), "--goal", "A Goal", *argv])
        return rc, out.getvalue().splitlines()

    def field(self, lines, name):
        return next(line.split(": ", 1)[1] for line in lines if line.startswith(name + ": "))

    def marker(self):
        return self.state / "goal--a-goal.stopped"

    def goal_page_text(self):
        return (self.vault / "24 Goals" / "A Goal.md").read_text(encoding="utf-8")

    def assert_nothing_written(self):
        written = sorted(p.name for p in self.state.iterdir()) if self.state.exists() else []
        self.assertEqual([], written, "a refusal must leave the state tree untouched")


class ReportTargetTest(Harness):
    """Three targets, one per ruling — each resolved by the real `keeper_above()`."""

    def test_a_live_declaring_topic_is_the_report_target(self):
        self.goal()
        self.live_topic("tm-1")
        rc, lines = self.run_it()
        self.assertEqual(0, rc)
        self.assertEqual("topic", self.field(lines, "report-to"))
        self.assertEqual("tm-1", self.field(lines, "session"))
        self.assertEqual("A Topic", self.field(lines, "subject"))
        self.assertEqual("report", self.field(lines, "action"))

    def test_a_topic_that_is_not_running_falls_to_the_fleet(self):
        """Gone two ways: the session is absent, or the manager stood its loop down."""
        self.goal()
        for name, word, loop in (("session absent", "ABSENT", "OK"),
                                 ("loop stopped", "LIVE", "STOPPED")):
            with self.subTest(shape=name):
                self.topic(session="tm-1")
                self.sessions["tm-1"] = word
                self.loops[("topic", "A Topic")] = loop
                rc, lines = self.run_it()
                self.assertEqual(0, rc)
                self.assertEqual("fleet", self.field(lines, "report-to"))
                self.assertEqual("-", self.field(lines, "session"))
                self.assertEqual("Fleet Manager", self.field(lines, "subject"))

    def test_a_goal_no_topic_declares_falls_to_the_fleet(self):
        """A live topic manager beside the goal is not its manager unless it declares it."""
        self.goal()
        self.topic(session="tm-1", declares=False)
        self.sessions["tm-1"] = "LIVE"
        rc, lines = self.run_it()
        self.assertEqual(0, rc)
        self.assertEqual("fleet", self.field(lines, "report-to"))
        self.assertEqual("-", self.field(lines, "session"))

    def test_the_goals_own_live_manager_is_never_the_target(self):
        self.goal(session="gm-1")
        self.sessions["gm-1"] = "LIVE"
        rc, lines = self.run_it()
        self.assertEqual(0, rc)
        self.assertEqual("fleet", self.field(lines, "report-to"))
        self.assertNotIn("gm-1", "\n".join(lines))


class UndecidableTopicTest(Harness):
    """`cannot-tell` hands nothing over — not to the topic, and not past it to the fleet."""

    def assert_refused(self, lines, rc):
        self.assertEqual(1, rc, lines)
        self.assertEqual("cannot-tell", self.field(lines, "report-to"))
        self.assertEqual("-", self.field(lines, "session"))
        self.assertEqual("yes", self.field(lines, "finished"))
        self.assertEqual("refused", self.field(lines, "action"))
        self.assertNotIn("Fleet Manager", "\n".join(lines))
        self.assert_nothing_written()

    def test_an_undecidable_topic_session_is_refused_not_reported_to(self):
        """THE DEFECT: the topic rung with a recorded id was printed as the target.

        `keeper_above()` returns the topic rung for `cannot-tell` as well as `owner`, and the
        session id is on the page either way. Reading the tier alone named a manager nobody
        had established as live — the report goes to a session that may be dead, the goal
        manager stands down, and the only session that knew the goal finished is gone.
        """
        self.goal()
        self.topic(session="tm-1")
        for word in ("UNKNOWN", "AMBIGUOUS", "MALFORMED"):
            with self.subTest(session=word):
                self.sessions["tm-1"] = word
                for argv in ((), ("--apply",)):
                    rc, lines = self.run_it(argv)
                    self.assert_refused(lines, rc)
                    self.assertNotIn("session: tm-1", lines)
                    self.assertIn("session-undecidable", lines[-1])
                    self.assertIn("A Topic", lines[-1])

    def test_a_topic_whose_loop_is_not_running_by_design_is_refused(self):
        self.goal()
        self.live_topic("tm-1")
        for loop in ("SLEEPING", "UNARMED", "INVALID"):
            with self.subTest(loop=loop):
                self.loops[("topic", "A Topic")] = loop
                rc, lines = self.run_it(["--apply"])
                self.assert_refused(lines, rc)

    def test_an_unreadable_topics_folder_is_refused_not_sent_to_the_fleet(self):
        """THE OTHER HALF: with no session id to print, the undecidable read fell to the fleet."""
        self.goal()
        # A DIRECTORY named `<topic>.md` makes the declaring-topic scan fail on the read.
        (self.vault / "23 Topics" / "A Topic.md").mkdir()
        rc, lines = self.run_it(["--apply"])
        self.assert_refused(lines, rc)
        self.assertIn("topic-unreadable", lines[-1])

    def test_the_same_page_with_a_decidable_topic_stands_down(self):
        """The control: flip the one probe word and the refusal becomes a stand-down."""
        self.goal()
        self.topic(session="tm-1")
        self.sessions["tm-1"] = "UNKNOWN"
        rc, _ = self.run_it(["--apply"])
        self.assertEqual(1, rc)
        self.sessions["tm-1"] = "LIVE"
        rc, lines = self.run_it(["--apply"])
        self.assertEqual(0, rc)
        self.assertEqual("stand-down", self.field(lines, "action"))
        self.assertFalse(self.marker().exists())
        self.assertIn("running: false", self.goal_page_text())


class StandDownGateTest(Harness):
    def test_an_unfinished_goal_is_refused_and_writes_nothing(self):
        self.goal(status="in_progress")
        self.live_topic("tm-1")
        rc, lines = self.run_it(["--apply"])
        self.assertEqual(1, rc)
        self.assertEqual("no", self.field(lines, "finished"))
        self.assertEqual("refused", self.field(lines, "action"))
        self.assert_nothing_written()

    def test_an_open_box_blocks_the_stand_down_even_when_completed(self):
        """Both halves are required: a status ticked over an open box is not finished."""
        for box in ("- [ ] two\n", "- [/] two\n"):
            with self.subTest(box=box.strip()):
                self.goal(extra=box)
                self.live_topic("tm-1")
                rc, lines = self.run_it(["--apply"])
                self.assertEqual(1, rc)
                self.assertEqual("no", self.field(lines, "finished"))
                self.assert_nothing_written()

    def test_a_status_line_in_the_body_does_not_finish_the_page(self):
        (self.vault / "24 Goals" / "A Goal.md").write_text(
            "---\npage_type: goal\n---\n# Success Criteria\n\n- [x] one\n\n"
            "status: completed\n", encoding="utf-8")
        rc, lines = self.run_it(["--apply"])
        self.assertEqual(1, rc)
        self.assertEqual("no", self.field(lines, "finished"))
        self.assert_nothing_written()

    def test_a_finished_goal_stands_down_only_when_asked(self):
        self.goal()
        self.live_topic("tm-1")
        rc, lines = self.run_it()
        self.assertEqual(0, rc)
        self.assertEqual("report", self.field(lines, "action"))
        self.assert_nothing_written()

        rc, lines = self.run_it(["--apply"])
        self.assertEqual(0, rc)
        self.assertEqual("stand-down", self.field(lines, "action"))
        self.assertFalse(self.marker().exists())
        self.assertIn("running: false", self.goal_page_text())

    def test_a_missing_goal_page_is_a_refusal(self):
        rc, _ = self.run_it()
        self.assertEqual(2, rc)

    def test_a_stand_down_the_verb_could_not_write_is_reported_not_claimed(self):
        """A failed `--stop` must never read `action: stand-down`."""
        self.goal()
        # The state dir's PARENT is a regular file, so the verb cannot create its directory.
        blocker = pathlib.Path(self.tmp.name) / "blocker"
        blocker.write_text("", encoding="utf-8")
        os.environ["MANAGER_LIVENESS_STATE_DIR"] = str(blocker / "sweep-gate")
        rc, lines = self.run_it(["--apply"])
        self.assertEqual(2, rc)
        self.assertEqual("refused", self.field(lines, "action"))
        self.assertIn("no stand-down was written", lines[-1])
        self.assertNotIn("action: stand-down", lines)

    def test_a_failed_running_clear_is_reported_not_claimed(self):
        """A vault-cli refusal must never read `action: stand-down`."""
        self.goal()
        self.live_topic("tm-1")
        bad = pathlib.Path(self.tmp.name) / "bad-bin"
        bad.mkdir()
        stub = bad / "vault-cli"
        stub.write_text("#!/bin/sh\necho 'vault not found' >&2\nexit 1\n", encoding="utf-8")
        stub.chmod(0o755)
        with mock.patch.dict(os.environ, {"PATH": f"{bad}:{os.environ.get('PATH', '')}"}):
            rc, lines = self.run_it(["--apply"])
        self.assertEqual(2, rc)
        self.assertEqual("refused", self.field(lines, "action"))
        self.assertIn("vault-cli could not clear running", "\n".join(lines))
        self.assertNotIn("action: stand-down", lines)


class MarkerIsTheOneTheResolverReadsTest(Harness):
    """The stand-down this leg writes is the stand-down `owner.py` reads — end to end.

    `--apply` runs the real `manager-liveness.py --stop --branch goal`; the goal branch's loop
    is then read by the real `owner.loop_state()` (`manager-liveness.py --state`). A session
    that lingers after standing down reads `LIVE`, and a session-only reader would call it an
    owner — so the verdict asserted is the resolver's, with that lingering session in place.
    """

    def test_the_marker_written_is_read_back_as_stopped(self):
        self.goal(session="gm-1")
        self.live_topic("tm-1")
        self.sessions["gm-1"] = "LIVE"
        self.real_branches.add("goal")
        vault = str(self.vault)

        # Before: the goal page exists and nothing ever armed or stopped its loop.
        self.assertEqual("UNARMED", self.o.loop_state("A Goal", "goal", vault)[0])

        rc, lines = self.run_it(["--apply"])
        self.assertEqual(0, rc, lines)
        self.assertEqual("stand-down", self.field(lines, "action"))
        self.assertFalse(self.marker().exists())
        self.assertIn("running: false", self.goal_page_text())

        self.assertEqual("STOPPED", self.o.loop_state("A Goal", "goal", vault)[0])
        tier, own, fell = self.o.keeper_detail(vault, goals=["A Goal"])
        self.assertEqual("topic", tier, "the manager above takes the goal's open workers")
        self.assertEqual("tm-1", own.session_id)
        self.assertEqual([("A Goal", "not-owner", "loop-stopped")],
                         [(goal, o.verdict, o.reason) for goal, o in fell])

    def test_the_cli_prints_the_five_fields_first_and_the_verbs_own_output_nowhere(self):
        """Through a pipe, line 1 is `report-to:` — never the stand-down verb's own line.

        `manager-liveness.py --stop` prints `stopped <slug>`. Inherited, a child's write
        reaches the pipe before this script's buffered lines do, so a caller reading line 1
        as the report target read `stopped goal--a-goal`. Run as a real subprocess, because
        the ordering only exists across a process boundary.
        """
        # A goal no topic declares: `keeper_above()` answers `fleet` from the pages alone, so
        # no liveness probe runs in the child and the run reads nothing off this machine.
        self.goal()
        done = subprocess.run(
            [sys.executable, str(_SCRIPTS / "goal-finish-report.py"),
             "--vault", str(self.vault), "--goal", "A Goal", "--apply"],
            capture_output=True, text=True, check=False)
        self.assertEqual(0, done.returncode, done.stderr)
        lines = done.stdout.splitlines()
        self.assertEqual(list(FIELDS), [line.split(":", 1)[0] for line in lines[:5]], lines)
        self.assertEqual("report-to: fleet", lines[0])
        self.assertEqual("action: stand-down", lines[4])
        self.assertFalse([line for line in lines if line.startswith("stopped ")], lines)
        self.assertFalse(self.marker().exists())
        self.assertIn("running: false", self.goal_page_text())
        state = subprocess.run(
            [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
             "manager-liveness", "--state",
             "--subject", "A Goal", "--branch", "goal", "--vault", str(self.vault)],
            capture_output=True, text=True, check=False)
        self.assertEqual("STOPPED", state.stdout.split("\t")[0], state.stderr)


if __name__ == "__main__":
    unittest.main()
