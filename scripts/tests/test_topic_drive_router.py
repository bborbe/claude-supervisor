#!/usr/bin/env python3
"""The topic round must DISPATCH its act leg — a router row, not prose.

Measured 2026-11-24: `commands/topic-drive.md` pointed at `agents/topic-drive-act.md` /
`agents/goal-drive.md` in prose but its router had no step that dispatched either, so the
topic round drove no goal at all. The router row is the only thing that makes a round read
the dispatch, and the step file is the only thing that names the sub-agent — both are pinned.
"""

import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_ROOT = os.path.dirname(os.path.dirname(_HERE))
_CMD = os.path.join(_ROOT, "commands", "topic-drive.md")
_STEP = os.path.join(_ROOT, "commands", "steps", "topic-drive-act.md")
_AGENT = os.path.join(_ROOT, "agents", "topic-drive-act.md")


def read(path):
    with open(path, encoding="utf-8") as fh:
        return fh.read()


class TopicRoundDispatchesItsActLeg(unittest.TestCase):
    def test_the_router_names_the_drive_step(self):
        text = read(_CMD)
        rows = [line for line in text.splitlines() if line.startswith("| 5 |")]
        self.assertEqual(1, len(rows), "the router has no single row 5: %r" % rows)
        self.assertIn("topic-drive-act.md", rows[0])

    def test_the_drive_step_dispatches_the_topic_drive_agent(self):
        text = read(_STEP)
        self.assertIn('subagent_type: "supervisor:topic-drive-act"', text)

    def test_the_agent_produces_the_legs_inputs(self):
        """The round-6 finding: the leg needs a tracked-set path and bucket classification,
        and nothing in the topic tier produced them. The agent must run the goal sweep first."""
        text = read(_AGENT)
        self.assertIn("supervisor:goal-sweep-reader", text,
                      "the act leg gets no sweep — it has no population to drive")
        self.assertIn("--save", text)
        self.assertIn("--write-payload", text)
        self.assertIn("--write-buckets", text)
        self.assertIn("goal-drive", text)

    def test_the_drive_step_records_on_the_topic_tier(self):
        text = read(_STEP)
        self.assertIn("--tier topic", text)
        self.assertIn("--step drive", text)

    def test_the_router_no_longer_runs_a_goal_keep_alive(self):
        text = read(_CMD)
        self.assertNotIn("--receipt", text,
                         "the router still runs the retired goal-manager receipt")
        self.assertNotIn("topic-keepalive.py \\\n  --vault", text,
                         "the router still invokes the retired per-goal keeper")


class TheActLegAsksTheChain(unittest.TestCase):
    """SC5/SC6 — the act leg asks ONE resolver, and a takeover is open workers only.

    The leg is prose an agent executes, so its rules are pinned the same way the dispatch rows
    are: a rule that is not in the file is not a rule the leg can follow.
    """

    def test_the_leg_asks_the_takeover_gate(self):
        """The keeper decision has one executable home; the doc never calls the resolver itself.

        The 2026-11-29 review found three competing `scripts/owner.py --keeper` instructions
        that bypassed the gate's cannot-tell guard. The gate is the single source now, and
        `test_takeover_leg.py::TheDocsInvocationRuns` runs the block rather than grepping it.
        """
        text = read(_AGENT)
        self.assertIn("takeover-leg.py", text, "the leg never asks the gate")
        self.assertNotIn("`scripts/owner.py --keeper`", text,
                         "the leg still instructs a direct resolver call")
        self.assertIn("keeper_detail", text, "the gate's resolver is not named")
        for answer in ("`act`", "`hold`", "`waiting`", "`report`"):
            self.assertIn(answer, text, "the leg does not carry the %s answer" % answer)

    def test_a_live_goal_manager_is_never_driven_here(self):
        """Goal-manager-first: the topic tier does not act on a goal its goal manager owns."""
        text = read(_AGENT)
        self.assertIn("Do not drive it", text)
        self.assertIn("Kept by goal manager", text)

    def test_a_takeover_opens_no_new_worker(self):
        text = read(_AGENT)
        self.assertIn("Open no new worker", text)
        self.assertIn("WAITING", text)
        # The takeover still acts on what is already open — reap, nudge, answer, resume.
        self.assertIn("reap the finished ones", text)

    def test_the_report_carries_the_takeover_rows(self):
        """A takeover row and a waiting row must be renderable, not merely described."""
        text = read(_AGENT)
        self.assertIn("Waiting\n", text)
        self.assertIn("Kept by goal manager\n", text)


if __name__ == "__main__":
    unittest.main()
