#!/usr/bin/env python3
"""Tests for the subject-scoped ownership predicate.

`own-park-check.verdict()` used to admit a worker only when THIS session had spawned it, so a
manager holding a card raised by a peer's worker escalated every time — measured 2026-11-19,
0 cards answered in 24 dispatches while the operator answered 14. `session-scope.Scope`
supplies the durable second input: the vault says whose work a session's page is.

⚠️ **The two defaults point opposite ways, and that is the whole design.** `Scope.exclusion()`
feeds the FEED and fails open, because hiding a row on a failed read silences the fleet.
`Scope.admission()` feeds the ANSWERER and fails closed, because admitting on a failed read is
the blanket widening the manager contract forbids. Each refusal below is paired with the
admission it must not collapse into.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_SCRIPTS, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


ss = _load("session_scope", "session-scope.py")
opc = _load("own_park_check", "own-park-check.py")
gac = _load("gate_answer_check", "gate-answer-check.py")

SELF = "11111111-1111-1111-1111-111111111111"
PEER = "22222222-2222-2222-2222-222222222222"
IN_SUBJECT = "33333333-3333-3333-3333-333333333333"
OTHER_SUBJECT = "44444444-4444-4444-4444-444444444444"
NO_PAGE = "55555555-5555-5555-5555-555555555555"
TWO_PAGES = "66666666-6666-6666-6666-666666666666"

GOAL = "Managers Unblock Their Own Workers"
OTHER_GOAL = "Some Other Goal"


def _scope(sessions=None, own_titles=None, reason="", self_goals=None, manager=True,
           self_topics=None, is_fleet_manager=False):
    return ss.Scope(
        sessions if sessions is not None else {},
        {},
        set(own_titles or ()),
        list(self_goals or ()),
        reason,
        manager,
        self_topics=list(self_topics or ()),
        is_fleet_manager=is_fleet_manager,
    )


def _resolved_scope():
    return _scope(
        sessions={
            IN_SUBJECT: [ss.Entry("Task In Subject", "task", [GOAL])],
            OTHER_SUBJECT: [ss.Entry("Task Elsewhere", "task", [OTHER_GOAL])],
            TWO_PAGES: [
                ss.Entry("Task A", "task", [GOAL]),
                ss.Entry("Task B", "task", [GOAL]),
            ],
        },
        own_titles={"Task In Subject", GOAL},
        self_goals=[GOAL],
    )


class AdmissionTest(unittest.TestCase):
    """`Scope.admission()` — the answerer's half of the predicate."""

    def setUp(self):
        self.scope = _resolved_scope()

    def test_admits_a_worker_whose_task_is_in_the_subject(self):
        admit, why = self.scope.admission(IN_SUBJECT, SELF)
        self.assertTrue(admit, why)
        self.assertIn("in this manager's subject", why)

    def test_refuses_a_worker_from_another_subject(self):
        admit, why = self.scope.admission(OTHER_SUBJECT, SELF)
        self.assertFalse(admit)
        self.assertEqual(why, "foreign-goal:%s" % OTHER_GOAL)

    def test_refuses_a_session_with_no_page(self):
        admit, why = self.scope.admission(NO_PAGE, SELF)
        self.assertFalse(admit)
        self.assertIn("no vault page", why)

    def test_refuses_a_session_stamped_on_two_pages(self):
        admit, why = self.scope.admission(TWO_PAGES, SELF)
        self.assertFalse(admit)
        self.assertIn("2 vault pages", why)

    def test_refuses_everything_when_the_manager_has_no_page(self):
        """An UNRESOLVED scope still refuses — the fleet tier is the one that now resolves.

        A session stamped on no task or goal page keeps the pre-existing refusal. The
        registered Fleet Manager used to land here too, which is why every card it was woken
        for escalated; `FleetTierTest` covers the branch that now resolves it instead.
        """
        unresolved = _scope(
            sessions={IN_SUBJECT: [ss.Entry("Task In Subject", "task", [GOAL])]},
            reason="session 11111111 is stamped on no task or goal page",
        )
        self.assertFalse(unresolved.resolved)
        for sid in (IN_SUBJECT, OTHER_SUBJECT, NO_PAGE):
            admit, why = unresolved.admission(sid, SELF)
            self.assertFalse(admit, sid)
            self.assertIn("scope unresolved", why)

    def test_refuses_this_sessions_own_gate(self):
        """`exclusion()` keeps a manager's own row; admission refuses it — self-approval."""
        admit, why = self.scope.admission(SELF, SELF)
        self.assertFalse(admit)
        self.assertIn("self-approval", why)

    def test_refuses_its_own_card_even_when_it_is_stamped_on_an_in_scope_task(self):
        """The refusal is explicit, not inferred from the session having no page.

        A manager resumed from a worker role, or recorded in a task's `metrics_sessions`,
        resolves to `own_titles` — so without this arm the scope lookup would admit it.
        """
        stamped = _scope(
            sessions={SELF: [ss.Entry("Task In Subject", "task", [GOAL])]},
            own_titles={"Task In Subject", GOAL},
            self_goals=[GOAL],
        )
        admit, why = stamped.admission(SELF, SELF)
        self.assertFalse(admit)
        self.assertIn("self-approval", why)

    def test_refuses_a_worker_scoped_session(self):
        """A task-stamped session inherits its goal's task set but may not answer with it."""
        worker = _scope(
            sessions=self.scope.sessions,
            own_titles={"Task In Subject", GOAL},
            self_goals=[GOAL],
            manager=False,
        )
        admit, why = worker.admission(IN_SUBJECT, SELF)
        self.assertFalse(admit)
        self.assertIn("not a manager", why)

    def test_unresolved_scope_refuses_to_answer_but_keeps_the_feed_row(self):
        """The one asymmetry: same input, opposite defaults, and neither may drift."""
        unresolved = _scope()
        self.assertEqual(unresolved.admission(IN_SUBJECT, SELF)[0], False)
        self.assertEqual(unresolved.exclusion(IN_SUBJECT, SELF), (False, ""))


class VerdictTest(unittest.TestCase):
    """`own-park-check.verdict()` — spawn edge OR subject, and the spawn edge alone is enough."""

    def setUp(self):
        self.scope = _resolved_scope()

    def test_spawn_edge_still_admits_without_a_scope(self):
        own, why = opc.verdict(SELF, IN_SUBJECT, {IN_SUBJECT: {"spawner_session_id": SELF}})
        self.assertTrue(own, why)
        self.assertEqual(why, "spawned by this session")

    def test_subject_admits_a_peer_spawned_worker(self):
        own, why = opc.verdict(SELF, IN_SUBJECT,
                               {IN_SUBJECT: {"spawner_session_id": PEER}}, scope=self.scope)
        self.assertTrue(own, why)
        self.assertIn("in this manager's subject", why)

    def test_subject_does_not_admit_another_managers_worker(self):
        own, why = opc.verdict(SELF, OTHER_SUBJECT,
                               {OTHER_SUBJECT: {"spawner_session_id": PEER}}, scope=self.scope)
        self.assertFalse(own)
        self.assertIn("foreign-goal", why)

    def test_subject_admits_when_the_spawn_ledger_is_unreadable(self):
        own, why = opc.verdict(SELF, IN_SUBJECT, None, scope=self.scope)
        self.assertTrue(own, why)

    def test_unresolved_scope_keeps_the_old_refusal(self):
        own, why = opc.verdict(SELF, IN_SUBJECT,
                               {IN_SUBJECT: {"spawner_session_id": PEER}}, scope=_scope())
        self.assertFalse(own)
        self.assertIn("scope unresolved", why)

    def test_no_scope_keeps_the_old_refusal(self):
        own, why = opc.verdict(SELF, IN_SUBJECT, {IN_SUBJECT: {"spawner_session_id": PEER}})
        self.assertFalse(own)
        self.assertIn("spawned by", why)


class _OperatorTier:
    """`permission-tier.py` as the deny-wins case needs it: every card reads operator."""

    @staticmethod
    def tier_for(tool, inp, allowlist):
        return {"tier": "operator", "form": "secret", "reason": "here-string feeds stdin"}

    @staticmethod
    def tier_for_payload(payload, allowlist):
        return {"tier": "operator", "form": "secret", "reason": "payload reads operator"}

    @staticmethod
    def parse_payload(payload):
        return ("Bash", "")

    @staticmethod
    def load_allowlist():
        return {}


def _card(producer):
    return {
        "state": "open",
        "answer_mechanism": "permission",
        "producer_id": producer,
        "payload": "tool=Bash",
        "created_at": "2026-11-19T08:00:00Z",
    }


def _sessions(producer):
    return [{
        "id": producer,
        "cwd": "/tmp",
        "question": {
            "kind": "permission",
            "request_id": "req-1",
            "tool_name": "Bash",
            "input": {"command": "ls"},
            "created_at": "2026-11-19T08:00:00Z",
            "requested_at": "2026-11-19T08:00:00Z",
        },
    }]


class DecideTest(unittest.TestCase):
    """The end-to-end verdict: subject scope widens WHO may answer, never WHAT may be answered."""

    def setUp(self):
        self.scope = _resolved_scope()

    def _decide(self, producer, tier_mod, task_files):
        return gac.decide(
            "item-1", _card(producer), SELF, {}, {}, set(), _sessions(producer),
            task_files, tier_mod, {}, opc, scope=self.scope, is_human=lambda sid, led: False,
        )

    def test_an_in_subject_card_the_classifier_rates_operator_still_escalates(self):
        """Deny-wins survives the widening — SC1's fourth fixture."""
        verdict = self._decide(IN_SUBJECT, _OperatorTier, ["25 Tasks/Task In Subject.md"])
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertIn("operator tier", verdict["why"])

    def test_an_out_of_subject_card_escalates_at_ownership_not_at_the_tier(self):
        verdict = self._decide(OTHER_SUBJECT, _OperatorTier, ["25 Tasks/Task Elsewhere.md"])
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertIn("not this session's worker", verdict["why"])

    def test_a_card_whose_session_has_no_page_escalates(self):
        verdict = self._decide(NO_PAGE, _OperatorTier, ["25 Tasks/Unrelated.md"])
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertIn("no vault page", verdict["why"])


class _ManagerTier:
    """`permission-tier.py` as the approve path needs it: every command reads `manager`."""

    @staticmethod
    def tier_for(tool, inp, allowlist):
        return {"tier": "manager", "form": "plain", "reason": "stub"}

    @staticmethod
    def tier_for_payload(payload, allowlist):
        return {"tier": "manager", "form": "plain", "reason": "stub"}

    @staticmethod
    def parse_payload(payload):
        return ("Bash", "")

    @staticmethod
    def load_allowlist():
        return {}

    @staticmethod
    def lex(cmd):
        return [], [], {}


def _pick_card(producer):
    """A routine `pick` card: one recommended option, nothing operator-only in it."""
    return {
        "item_id": "item-1",
        "state": "open",
        "answer_mechanism": "message",
        "interrupt_class": "pick",
        "producer_kind": "session",
        "producer_id": producer,
        "dedup_key": "probe:one",
        "payload": "which branch should this land on",
        "options": [{"label": "main (recommended)", "recommended": True},
                    {"label": "dev"}],
        "created_at": "2026-12-13T08:00:00Z",
    }


def _approve_card(producer, target):
    """A routine `command-approval:` card, targeted at `target`."""
    return {
        "item_id": "item-1",
        "state": "open",
        "answer_mechanism": "message",
        "interrupt_class": "approve",
        "producer_kind": "session",
        "producer_id": producer,
        "dedup_key": "command-approval:probe",
        "target": target,
        "payload": "```\nmake test\n```\ncwd: `/tmp`",
        "options": [{"label": "run it (recommended)", "recommended": True},
                    {"label": "skip"}],
        "created_at": "2026-12-13T08:00:00Z",
    }


class TopicSubjectTest(unittest.TestCase):
    """A topic manager's `topic:<title>` card is its own subject — SC1's target clause.

    ⚠️ **The negative control is the half that matters:** a topic the manager does not declare
    must still escalate at the target clause, or the widening became blanket admission.
    """

    TOPIC = "Fleet Services Have One Owner Each"

    def setUp(self):
        self.scope = _scope(
            sessions={IN_SUBJECT: [ss.Entry("Task In Subject", "task", [GOAL])]},
            own_titles={"Task In Subject", GOAL, self.TOPIC},
            self_goals=[GOAL],
            self_topics=[self.TOPIC],
        )

    def _decide(self, target):
        return gac.decide(
            "item-1", _approve_card(IN_SUBJECT, target), SELF, {}, {}, set(), [],
            ["25 Tasks/Task In Subject.md"], _ManagerTier, {}, opc, scope=self.scope,
            is_human=lambda sid, led: False, live=set(),
        )

    def test_manager_subjects_carries_both_kinds(self):
        self.assertEqual(gac.manager_subjects(self.scope),
                         {"goal:%s" % GOAL, "topic:%s" % self.TOPIC})

    def test_a_goal_target_is_still_answerable(self):
        """The pre-existing arm must not regress while the topic kind is added."""
        verdict = self._decide("goal:" + GOAL)
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])

    def test_a_topic_targeted_card_is_answerable(self):
        verdict = self._decide("topic:" + self.TOPIC)
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])
        self.assertEqual(verdict["target"], "topic:" + self.TOPIC)

    def test_an_undeclared_topic_target_still_escalates(self):
        verdict = self._decide("topic:Some Other Topic")
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertIn("not this manager's subject", verdict["why"])

    def test_an_unresolved_scope_carries_no_subjects(self):
        self.assertEqual(gac.manager_subjects(_scope()), set())


class FleetTierTest(unittest.TestCase):
    """The registered Fleet Manager answers what the escalation ladder routed to it.

    `pkg/escalation-job.go:143` climbs a `goal:` card with no topic straight to `fleet`, and
    `pkg/manager-wake-job.go`'s `keeps()` then routes it to this manager ALONE. Before this
    branch the answerer refused it by construction — the fleet manager is stamped on no task
    or goal page, so its scope never resolved. Measured 2026-12-14: 68 of 70 gate-answer
    verdicts for the fleet manager escalated, 47 on exactly that reason.

    ⚠️ **The negatives are the half that matters.** The widening is scoped to the stored
    `target`, so a fleet manager still refuses another subject's card, and every other
    manager still refuses a `fleet` card.
    """

    def _fleet_scope(self):
        return _scope(
            sessions={
                IN_SUBJECT: [ss.Entry("Task In Subject", "task", [GOAL])],
                OTHER_SUBJECT: [ss.Entry("Task Elsewhere", "task", [OTHER_GOAL])],
            },
            own_titles={"Task In Subject", GOAL},
            self_goals=[GOAL],
            is_fleet_manager=True,
        )

    def test_admits_a_fleet_targeted_card(self):
        admit, why = self._fleet_scope().admission(IN_SUBJECT, SELF, target="fleet")
        self.assertTrue(admit, why)
        self.assertIn("fleet tier", why)

    def test_admits_a_fleet_card_whose_producer_has_no_page(self):
        """The unowned class is exactly what the fleet tier exists for."""
        admit, why = self._fleet_scope().admission(NO_PAGE, SELF, target="fleet")
        self.assertTrue(admit, why)

    def test_refuses_a_goal_targeted_card_even_from_an_in_scope_producer(self):
        """The refusal is explicit, not a page miss.

        `load()`'s fleet branch puts EVERY goal in `own_titles`, so the page checks would
        admit any producer under some goal. The target gate must refuse it before they run,
        or the fleet manager could answer a lower tier's fresh card.
        """
        admit, why = self._fleet_scope().admission(
            IN_SUBJECT, SELF, target="goal:%s" % GOAL)
        self.assertFalse(admit)
        self.assertIn("only fleet-targeted cards", why)

    def test_refuses_a_topic_targeted_card(self):
        admit, why = self._fleet_scope().admission(
            IN_SUBJECT, SELF, target="topic:Some Topic")
        self.assertFalse(admit)
        self.assertIn("only fleet-targeted cards", why)

    def test_refuses_an_unset_target(self):
        admit, why = self._fleet_scope().admission(IN_SUBJECT, SELF)
        self.assertFalse(admit)
        self.assertIn("only fleet-targeted cards", why)

    def test_refuses_its_own_card_even_on_a_fleet_target(self):
        admit, why = self._fleet_scope().admission(SELF, SELF, target="fleet")
        self.assertFalse(admit)
        self.assertIn("self-approval", why)

    def test_a_non_fleet_manager_refuses_a_fleet_card(self):
        """Negative control: the widening is the registration, not the target alone."""
        admit, why = _resolved_scope().admission(NO_PAGE, SELF, target="fleet")
        self.assertFalse(admit)
        self.assertIn("no vault page", why)

    def test_verdict_passes_the_target_through(self):
        own, why = opc.verdict(SELF, NO_PAGE, {NO_PAGE: {"spawner_session_id": PEER}},
                               scope=self._fleet_scope(), target="fleet")
        self.assertTrue(own, why)
        self.assertIn("fleet tier", why)

    def test_manager_subjects_carries_fleet_only_for_the_fleet_manager(self):
        """⚠️ `{"fleet"}` and nothing else — `self_goals` is every goal, so deriving
        subjects from it would hand a fleet-spawned worker's goal-targeted approve card
        to the fleet manager, bypassing the fleet-only admission contract."""
        self.assertEqual(gac.manager_subjects(self._fleet_scope()), {"fleet"})
        self.assertEqual(gac.manager_subjects(_resolved_scope()), {"goal:%s" % GOAL})

    def test_a_fleet_approve_card_is_answerable(self):
        verdict = gac.decide(
            "item-1", _approve_card(IN_SUBJECT, "fleet"), SELF, {}, {}, set(), [],
            ["25 Tasks/Task In Subject.md"], _ManagerTier, {}, opc,
            scope=self._fleet_scope(), is_human=lambda sid, led: False, live=set(),
        )
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])
        self.assertEqual(verdict["target"], "fleet")


class FleetRegistrationTest(unittest.TestCase):
    """`fleet_manager_sid()` — the latest `resolved_at` wins, so a stale row inherits nothing."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self._orig = ss._worker_manager_dir
        ss._worker_manager_dir = lambda: self.tmp.name

    def tearDown(self):
        ss._worker_manager_dir = self._orig
        self.tmp.cleanup()

    def _write(self, sid, branch, resolved_at):
        import json
        with open(os.path.join(self.tmp.name, sid + ".json"), "w", encoding="utf-8") as fh:
            json.dump({"branch": branch, "resolved_at": resolved_at}, fh)

    def test_picks_the_latest_registration(self):
        self._write("old", "fleet", "2026-12-14T08:55:06+00:00")
        self._write("new", "fleet", "2026-12-14T13:55:52+00:00")
        self.assertEqual(ss.fleet_manager_sid(), "new")

    def test_ignores_other_branches(self):
        self._write("goal", "goal", "2026-12-14T23:00:00+00:00")
        self._write("fleet", "fleet", "2026-12-14T08:00:00+00:00")
        self.assertEqual(ss.fleet_manager_sid(), "fleet")

    def test_returns_empty_with_no_registration(self):
        self.assertEqual(ss.fleet_manager_sid(), "")

    def test_worker_manager_dir_honours_the_env_override(self):
        """`SUPERVISOR_WORKER_MANAGER_DIR` — the same override its writer reads.

        A reader pointed at a different directory than the writer is a silent no-op, and
        the scripted E2E drives this path through that variable. ⚠️ Restores `self._orig`
        (the REAL function saved in setUp), never `ss._worker_manager_dir` — that is the
        patched lambda, so restoring it left the override unexercised.
        """
        import os as _os
        saved_env = _os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")

        def restore():
            ss._worker_manager_dir = self._orig
            if saved_env is None:
                _os.environ.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
            else:
                _os.environ["SUPERVISOR_WORKER_MANAGER_DIR"] = saved_env

        self.addCleanup(restore)
        ss._worker_manager_dir = self._orig  # the real function, not the patched one
        _os.environ["SUPERVISOR_WORKER_MANAGER_DIR"] = self.tmp.name
        self._write("fleetenv", "fleet", "2026-12-14T09:00:00+00:00")
        self.assertEqual(ss.fleet_manager_sid(), "fleetenv")


class FleetLoadTest(unittest.TestCase):
    """`load()` end-to-end for the registered Fleet Manager — the bug FleetTierTest missed.

    ⚠️ `FleetTierTest` builds `Scope` directly, so it cannot see what `load()` passes as the
    `manager` positional arg. The fleet branch once set a local `manager_scope = True`
    instead of `manager = True`, so `manager_scope` stayed False and `admission()` refused
    every fleet-targeted card — the fix was a no-op while the direct-construction tests
    were green. This drives `load()` over a stub vault.
    """

    FLEET = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
    WORKER = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"

    def setUp(self):
        import json
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self._orig = ss._worker_manager_dir
        ss._worker_manager_dir = lambda: self.tmp.name
        vault = os.path.join(self.tmp.name, "vault")
        os.makedirs(os.path.join(vault, "24 Goals"))
        os.makedirs(os.path.join(vault, "25 Tasks"))
        with open(os.path.join(vault, "24 Goals", "Some Goal.md"), "w", encoding="utf-8") as fh:
            fh.write("---\npage_type: goal\n---\n\n# Tasks\n\n- [[Some Task]]\n")
        with open(os.path.join(vault, "25 Tasks", "Some Task.md"), "w", encoding="utf-8") as fh:
            fh.write("---\npage_type: task\ngoals:\n  - '[[Some Goal]]'\n---\n\nbody\n")
        with open(os.path.join(self.tmp.name, self.FLEET + ".json"), "w", encoding="utf-8") as fh:
            json.dump({"branch": "fleet", "resolved_at": "2026-12-14T09:00:00+00:00"}, fh)
        self.vault = vault

    def tearDown(self):
        ss._worker_manager_dir = self._orig
        self.tmp.cleanup()

    def test_load_gives_the_fleet_manager_a_manager_scope(self):
        scope = ss.load(self.FLEET, vault_paths=[self.vault])
        self.assertTrue(scope.manager_scope, scope.reason)
        self.assertTrue(scope.is_fleet_manager)
        admit, why = scope.admission(self.WORKER, self.FLEET, target="fleet")
        self.assertTrue(admit, why)
        self.assertIn("fleet tier", why)

    def test_load_still_refuses_a_non_fleet_target_for_the_fleet_manager(self):
        scope = ss.load(self.FLEET, vault_paths=[self.vault])
        admit, why = scope.admission(self.WORKER, self.FLEET, target="goal:Some Goal")
        self.assertFalse(admit)
        self.assertIn("only fleet-targeted cards", why)


class ClimbedOwnerTest(unittest.TestCase):
    """A manager the escalation ladder climbed a card to answers it — the climbed owner.

    `pkg/escalation-job.go` climbs `goal:` → `topic:` → `fleet`, and
    `pkg/manager-wake-job.go`'s `keeps()` wakes the manager whose own tier the stored `target`
    names. That manager did not spawn the worker and may hold no page for the producer, so the
    spawn edge and the page checks refused it (`not this session's worker`) — measured
    2026-12-07..12: 75 of 87 escalated tier-manager entries. The widening is scoped to the
    stored target: a foreign target, an operator target, a worker session and self-approval
    all still refuse.
    """

    def _goal_scope(self):
        return _scope(
            sessions={OTHER_SUBJECT: [ss.Entry("Task Elsewhere", "task", [OTHER_GOAL])]},
            own_titles={"Task In Subject", GOAL},
            self_goals=[GOAL],
        )

    def _topic_scope(self):
        return _scope(
            sessions={},
            own_titles={"Task In Subject", GOAL, "Some Topic"},
            self_goals=[GOAL],
            self_topics=["Some Topic"],
        )

    def test_admits_a_goal_targeted_card_whose_producer_has_no_page(self):
        admit, why = self._goal_scope().admission(NO_PAGE, SELF, target="goal:%s" % GOAL)
        self.assertTrue(admit, why)
        self.assertIn("climbed tier", why)

    def test_admits_a_goal_targeted_card_from_a_foreign_producer(self):
        admit, why = self._goal_scope().admission(
            OTHER_SUBJECT, SELF, target="goal:%s" % GOAL)
        self.assertTrue(admit, why)
        self.assertIn("climbed tier", why)

    def test_refuses_a_goal_target_for_another_goal(self):
        admit, why = self._goal_scope().admission(
            NO_PAGE, SELF, target="goal:%s" % OTHER_GOAL)
        self.assertFalse(admit)

    def test_admits_a_topic_targeted_card_for_its_topic_manager(self):
        admit, why = self._topic_scope().admission(NO_PAGE, SELF, target="topic:Some Topic")
        self.assertTrue(admit, why)
        self.assertIn("climbed tier", why)

    def test_refuses_a_topic_target_for_another_topic(self):
        admit, why = self._topic_scope().admission(NO_PAGE, SELF, target="topic:Other Topic")
        self.assertFalse(admit)

    def test_refuses_a_fleet_target(self):
        """`fleet` is the Fleet Manager's tier alone — handled before the climbed branch."""
        admit, why = self._goal_scope().admission(NO_PAGE, SELF, target="fleet")
        self.assertFalse(admit)

    def test_refuses_an_operator_target(self):
        """Fail closed: the operator-only class is never a manager's climbed tier."""
        admit, why = self._goal_scope().admission(NO_PAGE, SELF, target="operator")
        self.assertFalse(admit)

    def test_refuses_its_own_card_on_its_own_target(self):
        admit, why = self._goal_scope().admission(SELF, SELF, target="goal:%s" % GOAL)
        self.assertFalse(admit)
        self.assertIn("self-approval", why)

    def test_refuses_a_worker_scoped_session_on_its_own_target(self):
        worker = _scope(
            sessions={}, own_titles={"Task In Subject", GOAL},
            self_goals=[GOAL], manager=False,
        )
        admit, why = worker.admission(NO_PAGE, SELF, target="goal:%s" % GOAL)
        self.assertFalse(admit)
        self.assertIn("not a manager", why)

    def test_refuses_when_the_scope_is_unresolved(self):
        unresolved = _scope(self_goals=[GOAL])
        admit, why = unresolved.admission(NO_PAGE, SELF, target="goal:%s" % GOAL)
        self.assertFalse(admit)
        self.assertIn("scope unresolved", why)

    def test_verdict_admits_the_climbed_owner(self):
        own, why = opc.verdict(SELF, NO_PAGE, {NO_PAGE: {"spawner_session_id": PEER}},
                               scope=self._goal_scope(), target="goal:%s" % GOAL)
        self.assertTrue(own, why)
        self.assertIn("climbed tier", why)

    def test_decide_answers_a_goal_targeted_pick_from_a_foreign_producer(self):
        """End to end: the ownership refusal is gone, the brief gate still runs."""
        card = _pick_card(OTHER_SUBJECT)
        card["target"] = "goal:%s" % GOAL
        verdict = gac.decide(
            "item-1", card, SELF, {}, {}, set(), [], ["25 Tasks/Task Elsewhere.md"],
            _ManagerTier, {}, opc, scope=self._goal_scope(),
            is_human=lambda sid, led: False, live=set(),
        )
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])
        self.assertIn("climbed tier", verdict["why"])


class AdoptionTest(unittest.TestCase):
    """SC2 — a producer with NO ledger row is adopted; every fail-closed guard still holds.

    ⚠️ **Adoption is the `why` PREFIX, not the absence of a refusal.** A reworded escalate path
    would satisfy "no longer begins `not this session's worker:`" while still refusing the
    card, so each positive case asserts `adopted:` and each negative case asserts the refusal
    prefix.
    """

    def _decide(self, ledger, live, producer=PEER, self_id=SELF):
        return gac.decide(
            "item-1", _pick_card(producer), self_id, ledger, {}, set(), [],
            ["25 Tasks/Task In Subject.md"], _ManagerTier, {}, opc,
            scope=_scope(), is_human=lambda sid, led: False, live=live,
        )

    def test_an_absent_ledger_row_is_adopted(self):
        verdict = self._decide({}, set())
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])
        self.assertTrue(verdict["why"].startswith("adopted:"), verdict["why"])

    def test_an_unreadable_ledger_still_escalates(self):
        verdict = self._decide(None, set())
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertTrue(verdict["why"].startswith("not this session's worker:"), verdict["why"])

    def test_a_row_naming_no_spawner_still_escalates(self):
        verdict = self._decide({PEER: {}}, set())
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertTrue(verdict["why"].startswith("not this session's worker:"), verdict["why"])

    def test_an_unreadable_registry_still_escalates(self):
        verdict = self._decide({}, None)
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertTrue(verdict["why"].startswith("not this session's worker:"), verdict["why"])

    def test_its_own_card_is_never_adopted(self):
        """Self-approval stays refused — `Scope.admission()` refuses it and so must this arm."""
        verdict = self._decide({}, set(), producer=SELF, self_id=SELF)
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertTrue(verdict["why"].startswith("not this session's worker:"), verdict["why"])

    def test_its_own_card_is_never_adopted_even_with_a_dead_spawner(self):
        """⚠️ THE GUARD SITS ABOVE BOTH ARMS, and this is the case that proves it.

        A session's own ledger row names ITS spawner, so for its own card the spawn-edge check
        fails ("spawned by X, not this session") and `Scope.admission()` refuses explicitly as
        self-approval. If the dead-spawner arm could still fire there, a manager whose own row
        names a spawner that has since died would adopt and answer its own card — the exact
        self-approval the scope layer refuses.
        """
        verdict = self._decide({SELF: {"spawner_session_id": NO_PAGE}}, set(),
                               producer=SELF, self_id=SELF)
        self.assertEqual(verdict["verdict"], gac.ESCALATE)
        self.assertTrue(verdict["why"].startswith("not this session's worker:"), verdict["why"])

    def test_the_shipped_dead_spawner_arm_still_adopts(self):
        """The 2026-11-19 arm is extended, never re-implemented — it must still fire."""
        verdict = self._decide({PEER: {"spawner_session_id": NO_PAGE}}, set())
        self.assertEqual(verdict["verdict"], gac.ANSWERABLE, verdict["why"])
        self.assertTrue(verdict["why"].startswith("adopted: spawner"), verdict["why"])


if __name__ == "__main__":
    unittest.main()
