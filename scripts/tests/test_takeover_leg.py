#!/usr/bin/env python3
"""The takeover gate's behaviour — `scripts/takeover-leg.py`.

This is the behavioural half of the parent task's SC6/SC9 that had none: the nudge and reap
legs are prose in `agents/goal-drive.md`, so nothing failed when a prompt kept the sentence
and dropped the call. `scripts/takeover-leg.py` is that call, and these tests drive it against
a fixture vault rather than asserting its strings.

The fixture pair is the one the parent's criteria name: a goal whose own manager reads `owner`
(the lower tier owns it — the takeover must hold) and a goal whose manager is gone under a
live topic manager (the takeover acts). `cannot-tell` and every error path must answer `hold`.
"""
import importlib.util
import io
import os
import pathlib
import re
import subprocess
import tempfile
import unittest
from contextlib import redirect_stdout

_HERE = pathlib.Path(__file__).resolve().parent
_ROOT = _HERE.parent.parent


def load():
    spec = importlib.util.spec_from_file_location(
        "takeover_leg", str(_HERE.parent / "takeover-leg.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def read(path):
    with open(path, encoding="utf-8") as fh:
        return fh.read()


class GateFixture(unittest.TestCase):
    """A temp vault and an injected resolver — never a fabricated session id."""

    def setUp(self):
        self.g = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = pathlib.Path(self.tmp.name)
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "23 Topics").mkdir(parents=True)
        self._orig = (self.g.owner.session_verdict, self.g.owner.loop_state)
        self.addCleanup(self._restore)
        self.g.owner.loop_state = lambda subject, branch="goal", vault="": ("OK", "")
        self.g.owner.session_verdict = lambda sid: "ABSENT"

    def _restore(self):
        self.g.owner.session_verdict, self.g.owner.loop_state = self._orig

    def _live(self, *sessions):
        self.g.owner.session_verdict = lambda sid: "LIVE" if sid in sessions else "ABSENT"

    def _goal(self, name, session):
        (self.vault / "24 Goals" / (name + ".md")).write_text(
            "---\nclaude_session_id: %s\n---\n" % session, encoding="utf-8")

    def _topic(self, name, session, goals):
        body = "".join("- [[%s]]\n" % g for g in goals)
        (self.vault / "23 Topics" / (name + ".md")).write_text(
            "---\nclaude_session_id: %s\n---\n## Goals\n\n%s" % (session, body),
            encoding="utf-8")

    def gate(self, tier="topic", action="nudge", goal="A Goal", vault=None):
        """Run the CLI and return `(decision, keeper, reason, exit_code)`."""
        out = io.StringIO()
        argv = ["--tier", tier, "--action", action, "--goal", goal]
        if vault is not False:
            argv += ["--vault", str(vault or self.vault)]
        with redirect_stdout(out):
            rc = self.g.main(argv)
        fields = out.getvalue().splitlines()[0].split("\t")
        while len(fields) < 3:
            fields.append("")
        return fields[0], fields[1], fields[2], rc


class NudgeTest(GateFixture):
    """SC1/SC2 — the takeover's nudge leg acts only on a row no lower manager owns."""

    def test_sc1_a_live_goal_manager_holds_the_nudge(self):
        """SC1 — with a live lower manager reading owner, the takeover does not nudge."""
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(action="nudge")
        self.assertEqual("hold", decision)
        self.assertEqual("goal", keeper)
        self.assertEqual(0, rc)

    def test_sc2_a_taken_over_goal_is_nudged_by_the_topic(self):
        """SC2 — with the goal manager gone, the topic tier nudges the row."""
        self._live("tm-1")
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(action="nudge")
        self.assertEqual("act", decision)
        self.assertEqual("topic", keeper)
        self.assertEqual(0, rc)


class ReapTest(GateFixture):
    """SC3/SC4 — the same gate on the reap leg."""

    def test_sc3_a_live_goal_manager_holds_the_reap(self):
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(action="reap")
        self.assertEqual("hold", decision)
        self.assertEqual("goal", keeper)
        self.assertEqual(0, rc)

    def test_sc4_a_taken_over_goal_is_reaped_by_the_topic(self):
        self._live("tm-1")
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(action="reap")
        self.assertEqual("act", decision)
        self.assertEqual("topic", keeper)
        self.assertEqual(0, rc)


class NoSpawnTest(GateFixture):
    """SC5 — a takeover is open workers only."""

    def test_sc5_a_takeover_never_opens_a_worker(self):
        self._live("tm-1")
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, keeper, reason, rc = self.gate(action="open")
        self.assertEqual("waiting", decision)
        self.assertEqual("topic", keeper)
        self.assertIn("never opens a worker", reason)
        self.assertEqual(0, rc)

    def test_the_gate_never_authorises_an_open(self):
        """SC5 across every asking tier: opening is `/supervisor:open`'s question.

        The canonical opener rule is contested in `docs/session-tiers.md` (its tier table says
        a goal manager opens none of its own, its takeover paragraph says only a goal manager
        opens them), so this gate refuses the question for `goal`, `topic` and `fleet` alike.
        """
        for tier in ("goal", "topic", "fleet"):
            decision, keeper, reason, rc = self.gate(tier=tier, action="open")
            self.assertEqual("waiting", decision, tier)
            self.assertIn("never opens", reason)
            self.assertEqual(0, rc)

    def test_a_goal_tier_may_nudge_its_own_row(self):
        """The same gate for a goal manager's own round: keeper goal + asking goal → act."""
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        decision, keeper, _reason, rc = self.gate(tier="goal", action="nudge")
        self.assertEqual("act", decision)
        self.assertEqual("goal", keeper)
        self.assertEqual(0, rc)

    def test_a_fleet_tier_may_nudge_a_fleet_owned_row(self):
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-gone", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(tier="fleet", action="nudge")
        self.assertEqual("act", decision)
        self.assertEqual("fleet", keeper)
        self.assertEqual(0, rc)

    def test_a_goal_less_task_under_a_live_topic_is_the_topics(self):
        self._live("tm-1")
        self._topic("A Topic", "tm-1", [])
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.g.main(["--vault", str(self.vault), "--tier", "topic",
                              "--action", "nudge", "--task-topic", "A Topic"])
        fields = out.getvalue().splitlines()[0].split("\t")
        self.assertEqual("act", fields[0])
        self.assertEqual("topic", fields[1])
        self.assertEqual(0, rc)


class FailClosedTest(GateFixture):
    """Every unresolved path answers `hold`, never `act`."""

    def test_a_cannot_tell_owner_holds(self):
        """SC9's second half — an undecidable lower manager hands nothing over."""
        self.g.owner.session_verdict = lambda sid: "UNKNOWN"
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        decision, _keeper, reason, rc = self.gate(action="nudge")
        self.assertEqual("hold", decision)
        self.assertIn("cannot-tell", reason)
        self.assertEqual(0, rc)

    def test_a_missing_vault_holds(self):
        decision, _keeper, reason, rc = self.gate(vault=False)
        self.assertEqual("hold", decision)
        self.assertIn("--vault", reason)
        self.assertEqual(2, rc)

    def test_a_vault_path_that_does_not_exist_holds(self):
        """A typo'd root resolves no page and would otherwise read as `fleet` → `act`."""
        decision, _keeper, reason, rc = self.gate(vault="/tmp/does-not-exist-xyz")
        self.assertEqual("hold", decision)
        self.assertIn("vault not found", reason)
        self.assertEqual(2, rc)

    def test_a_resolver_that_will_not_load_holds(self):
        """The module-level import failure: `owner = None` must still answer `hold`."""
        orig = self.g.owner
        self.g.owner = None
        self.addCleanup(setattr, self.g, "owner", orig)
        decision, _keeper, reason, rc = self.gate(action="nudge")
        self.assertEqual("hold", decision)
        self.assertIn("resolver unavailable", reason)
        self.assertEqual(2, rc)

    def test_a_resolver_error_holds(self):
        """A crashed resolver must not read as an `act`."""
        def boom(*_a, **_k):
            raise RuntimeError("probe exploded")
        self.g.owner.keeper_detail = boom
        decision, _keeper, reason, rc = self.gate(action="nudge")
        self.assertEqual("hold", decision)
        self.assertIn("resolver error", reason)
        self.assertEqual(2, rc)

    def test_a_missing_subject_holds(self):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.g.main(["--vault", str(self.vault), "--tier", "topic"])
        self.assertEqual("hold", out.getvalue().splitlines()[0].split("\t")[0])
        self.assertEqual(2, rc)


class ReportTest(GateFixture):
    """A higher tier owns the row — leave it to that tier."""

    def test_a_fleet_owned_row_is_reported_not_driven(self):
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-gone", ["A Goal"])
        decision, keeper, _reason, rc = self.gate(tier="topic", action="nudge")
        self.assertEqual("report", decision)
        self.assertEqual("fleet", keeper)
        self.assertEqual(0, rc)


class TheAgentDocsCallTheGate(unittest.TestCase):
    """The rule's one home is the script; the docs ask it rather than restating it.

    ⚠️ This is a wiring pin, not the behaviour test — the behaviour is the classes above.
    Its job is to catch a doc that drops the call, and its fallback clause (`hold`) is what
    keeps an absent or broken script from reading as permission to act.
    """

    def test_the_topic_leg_calls_the_gate(self):
        text = read(_ROOT / "agents" / "topic-drive-act.md")
        self.assertIn("takeover-leg.py", text)
        self.assertIn("hold", text)

    def test_the_goal_leg_calls_the_gate(self):
        text = read(_ROOT / "agents" / "goal-drive.md")
        self.assertIn("takeover-leg.py", text)
        self.assertIn("hold", text)


class TheDocsInvocationRuns(unittest.TestCase):
    """The docs' commands are EXECUTED, not merely grepped.

    The 2026-11-29 review found `agents/goal-drive.md` calling a repo-relative,
    non-executable `scripts/takeover-leg.py` with no interpreter: a substring pin passed while
    the call always errored and the doc's `hold` fallback made the goal manager inert. These
    tests extract each doc's fenced block, substitute the placeholders, and run it against a
    fixture vault.
    """

    def _block(self, doc):
        text = read(_ROOT / "agents" / doc)
        blocks = re.findall(r"```bash\n(.*?)```", text, re.S)
        matches = [b for b in blocks if "takeover-leg.py" in b]
        self.assertEqual(1, len(matches), "expected exactly one gate block in %s" % doc)
        return matches[0]

    def _run(self, doc, tier, action):
        block = self._block(doc)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        vault = pathlib.Path(tmp.name)
        (vault / "24 Goals").mkdir(parents=True)
        (vault / "23 Topics").mkdir(parents=True)
        # A goal page with no recorded session: the resolver answers `fleet`, which is a
        # valid decision. The point is that the documented command RUNS.
        (vault / "24 Goals" / "A Goal.md").write_text(
            "---\nclaude_session_id:\n---\n", encoding="utf-8")
        state = pathlib.Path(tmp.name) / "state"
        state.mkdir()
        cmd = block
        cmd = cmd.replace(
            "${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}",
            str(_ROOT))
        cmd = cmd.replace("${CLAUDE_PLUGIN_ROOT}", str(_ROOT))
        cmd = cmd.replace('"<vault-root>"', '"%s"' % vault)
        cmd = cmd.replace('"<vault>"', '"%s"' % vault)
        cmd = cmd.replace("<this leg's tier>", tier)
        cmd = cmd.replace("<the tier your dispatch named: topic, else goal>", tier)
        cmd = cmd.replace("<nudge|reap|open>", action)
        cmd = cmd.replace("<reap|nudge>", action)
        cmd = cmd.replace('"<goal>"', '"A Goal"')
        env = dict(os.environ, SUPERVISOR_WORKER_MANAGER_DIR=str(state),
                   WORKER_MANAGER_STATE_DIR=str(state))
        proc = subprocess.run(cmd, shell=True, capture_output=True, text=True,
                              cwd=str(_ROOT), env=env, timeout=60)
        self.assertEqual(0, proc.returncode, proc.stderr)
        first = (proc.stdout.splitlines() or [""])[0].split("\t")[0]
        self.assertIn(first, ("act", "hold", "waiting", "report"),
                      "unexpected decision %r from %s" % (first, doc))

    def test_the_goal_leg_block_runs(self):
        self._run("goal-drive.md", "goal", "reap")

    def test_the_topic_leg_block_runs(self):
        self._run("topic-drive-act.md", "topic", "nudge")


if __name__ == "__main__":
    unittest.main()
