#!/usr/bin/env python3
"""worker-question-router — the fail-open contract, the worker gate and the answered path.

The hook sits on `PreToolUse: AskUserQuestion` for every session that loads the
plugin, so three things are worth pinning: every failure exits 0 (the modal
renders as it does today), only a session the spawn ledger proves is a worker is
routed at all, and only an answer that names one of the question's own options
produces the deny.
"""

import importlib.util
import io
import json
import os
import sys
import tempfile
import textwrap
import time
import unittest

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ROUTER = os.path.join(HERE, "worker-question-router.py")
OWNERSHIP = os.path.join(HERE, "session-ownership.py")

SID = "11111111-2222-3333-4444-555555555555"

#: A stand-in for `attention-ask.py`: `poll` prints the terminal the test wants.
#: The router shells out, so the seam is a real process.
FAKE_ASK = textwrap.dedent(
    """\
    #!/usr/bin/env python3
    import os, sys
    cmd = sys.argv[1]
    if cmd == "post":
        print("ITEM_ID: " + "a" * 32)
    elif cmd == "poll":
        print(os.environ.get("FAKE_POLL", "OPEN"))
    """
)

#: A stand-in module for `post_card`'s `_load("attention_ask", …)`. It records the
#: kwargs it was called with so a test can assert the card's shape.
FAKE_ATTENTION_ASK = textwrap.dedent(
    """\
    import json, os

    def producer_kind_for(producer_id, declared):
        return "worker"

    def build_options(labels, recommended):
        return [{"label": label, "recommended": label == recommended} for label in labels]

    def post_question(**kwargs):
        with open(os.environ["FAKE_ASK_CALLS"], "w", encoding="utf-8") as fh:
            json.dump(kwargs, fh)
        return {"item_id": "a" * 32}
    """
)


def load_module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def load_router():
    return load_module("worker_question_router", ROUTER)


class FakeOwnership:
    """The real ledger predicates over a fixed ledger, so no test reads the store."""

    is_manager = staticmethod(load_module("session_ownership", OWNERSHIP).is_manager)
    is_human = staticmethod(load_module("session_ownership", OWNERSHIP).is_human)
    is_headless = staticmethod(load_module("session_ownership", OWNERSHIP).is_headless)

    def __init__(self, ledger):
        self._ledger = ledger

    def load_ledger_checked(self):
        return self._ledger


def payload(
    questions,
    tool="AskUserQuestion",
    session=SID,
    tool_use_id="toolu_01",
):
    return {
        "tool_name": tool,
        "session_id": session,
        "tool_use_id": tool_use_id,
        "tool_input": {"questions": questions},
    }


ONE_QUESTION = [
    {
        "question": "Which branch?",
        "header": "Branch",
        "options": [{"label": "feat/a"}, {"label": "feat/b"}],
    }
]

MULTI_QUESTION = [
    {
        "question": "Which branches?",
        "header": "Branch",
        "multiSelect": True,
        "options": [{"label": "feat/a"}, {"label": "feat/b"}, {"label": "feat/c"}],
    }
]


class RouterTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.ask = os.path.join(self.tmp.name, "fake-ask.py")
        with open(self.ask, "w") as fh:
            fh.write(FAKE_ASK)
        os.chmod(self.ask, 0o755)
        self.router = load_router()
        self.router.ASK = self.ask
        self.router.state_dir = lambda: os.path.join(self.tmp.name, "state")
        # `post_card` talks to the real attention store; the verdict logic is what
        # this suite pins, so the seam is replaced with a fixed item id.
        self.router.post_card = lambda *a, **k: ("a" * 32, "")
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "agent"}})
        self.old_stdin, self.old_stderr = sys.stdin, sys.stderr
        self.old_env = dict(os.environ)
        os.environ["CLAUDE_CODE_ENTRYPOINT"] = "cli"
        os.environ["ATTENTION_STATE_DIR"] = os.path.join(self.tmp.name, "attn")

    def tearDown(self):
        sys.stdin, sys.stderr = self.old_stdin, self.old_stderr
        os.environ.clear()
        os.environ.update(self.old_env)

    def run_hook(self, doc, poll="OPEN", env=None):
        sys.stdin = io.StringIO(json.dumps(doc))
        err = io.StringIO()
        sys.stderr = err
        os.environ["FAKE_POLL"] = poll
        os.environ["ATTENTION_STATE_DIR"] = os.path.join(self.tmp.name, "attn")
        for k, v in (env or {}).items():
            os.environ[k] = v
        code = self.router.main()
        return code, err.getvalue()

    def records(self):
        d = os.path.join(self.tmp.name, "state")
        out = []
        if not os.path.isdir(d):
            return out
        for name in os.listdir(d):
            with open(os.path.join(d, name)) as fh:
                out += [json.loads(line) for line in fh if line.strip()]
        return out

    # --- the worker gate -------------------------------------------------

    def test_operator_session_with_no_ledger_record_is_not_routed(self):
        # A session the supervisor never spawned (the operator's own Direct
        # window) has no ledger record, and `is_manager` reads absence as a
        # manager. Its modal must render untouched — no card, no wait.
        self.router._OWNERSHIP = FakeOwnership({})
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "not-a-worker")

    def test_role_human_session_is_not_routed(self):
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "human"}})
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "operator-session")

    def test_role_manager_session_is_not_routed(self):
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "manager"}})
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "not-a-worker")

    def test_headless_worker_falls_through(self):
        # A headless worker's question already parks for the manager; this hook
        # serves the tab population SC8 counts.
        code, err = self.run_hook(
            payload(ONE_QUESTION),
            poll="ANSWERED: feat/b",
            env={"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"},
        )
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "not-a-tab-session")

    def test_ledger_headless_session_is_not_routed_even_when_entrypoint_says_cli(self):
        # The two 2026-12-10 coverage gaps: a headless-spawned session resumed
        # under another launcher reports `cli` at question time, was routed, had
        # no covering manager, and timed out. The ledger `mode` wins.
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "agent", "mode": "headless"}})
        code, err = self.run_hook(
            payload(ONE_QUESTION),
            poll="ANSWERED: feat/b",
            env={"CLAUDE_CODE_ENTRYPOINT": "cli"},
        )
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "headless-session")

    def test_ledger_interactive_session_still_routes(self):
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "agent", "mode": "interactive"}})
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")

    def test_missing_ledger_mode_falls_through_to_the_entrypoint(self):
        # Only an explicit `headless` excludes; a pre-field row still routes.
        self.router._OWNERSHIP = FakeOwnership({SID: {"role": "agent"}})
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")

    def test_unreadable_ledger_allows(self):
        self.router._OWNERSHIP = FakeOwnership(None)
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "ledger-unreadable")

    def test_invalid_session_id_is_never_used_as_a_path(self):
        code, err = self.run_hook(payload(ONE_QUESTION, session="../../etc/passwd"))
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "invalid-session-id")
        self.assertFalse(os.path.exists(os.path.join(self.tmp.name, "etc")))

    # --- the verdict -----------------------------------------------------

    def test_kill_switch_allows_and_records(self):
        code, _ = self.run_hook(payload(ONE_QUESTION), env={"SUPERVISOR_WORKER_QUESTION_ROUTING": "off"})
        self.assertEqual(code, 0)
        self.assertEqual(self.records()[-1]["reason"], "kill-switch")

    def test_other_tool_is_ignored(self):
        code, _ = self.run_hook(payload(ONE_QUESTION, tool="Bash"))
        self.assertEqual(code, 0)
        self.assertEqual(self.records(), [])

    def test_wizard_is_a_handover(self):
        two = ONE_QUESTION * 2
        code, err = self.run_hook(payload(two))
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertTrue(self.records()[-1]["reason"].startswith("not-a-single-question"))

    def test_no_options_allows(self):
        q = [{"question": "Free text?", "options": []}]
        code, _ = self.run_hook(payload(q))
        self.assertEqual(code, 0)
        self.assertEqual(self.records()[-1]["reason"], "no-options")

    def test_answered_card_denies_with_the_option(self):
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")
        self.assertEqual(self.records()[-1]["reason"], "manager-answered")

    def test_multi_select_names_every_selected_label(self):
        code, err = self.run_hook(payload(MULTI_QUESTION), poll="ANSWERED: option: feat/a, feat/c")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/a, feat/c")
        self.assertEqual(self.records()[-1]["options"], ["feat/a", "feat/c"])

    def test_multi_select_single_answer_still_denies(self):
        code, err = self.run_hook(payload(MULTI_QUESTION), poll="ANSWERED: feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")

    def test_answer_naming_no_option_allows(self):
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: something else entirely")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "answer-named-no-option")

    def test_poll_render_prefix_is_stripped(self):
        # `poll` renders `<kind>: <value>`; the option must still be found.
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: option: feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")

    def test_negated_label_is_not_picked(self):
        # A substring match read `do not use feat/b` as `feat/b`.
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: text: do not use feat/b")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")
        self.assertEqual(self.records()[-1]["reason"], "answer-named-no-option")

    def test_negation_scope_ends_at_a_comma(self):
        # `not sure, feat/b` names feat/b; the cue does not govern it.
        code, err = self.run_hook(payload(ONE_QUESTION), poll="ANSWERED: text: not sure, feat/b")
        self.assertEqual(code, 2)
        self.assertEqual(err, "Manager answer, via supervisor: feat/b")

    def test_short_labels_are_not_substring_matched(self):
        q = [{"question": "Pick", "options": [{"label": "a"}, {"label": "b"}]}]
        code, err = self.run_hook(payload(q), poll="ANSWERED: text: maybe later")
        self.assertEqual(code, 0)
        self.assertEqual(err, "")

    def test_declined_allows(self):
        code, _ = self.run_hook(payload(ONE_QUESTION), poll="DECLINED: declined (no answer given)")
        self.assertEqual(code, 0)
        self.assertEqual(self.records()[-1]["reason"], "DECLINED")

    def test_timeout_is_the_coverage_gap(self):
        code, _ = self.run_hook(
            payload(ONE_QUESTION),
            poll="OPEN",
            env={"SUPERVISOR_WORKER_QUESTION_TIMEOUT_S": "0.05"},
        )
        self.assertEqual(code, 0)
        self.assertEqual(self.records()[-1]["reason"], "no_covering_manager")

    # --- the budget and the dedup key -----------------------------------

    def test_timeout_is_clamped_below_the_manifest_budget(self):
        os.environ["SUPERVISOR_WORKER_QUESTION_TIMEOUT_S"] = "100000"
        self.assertEqual(self.router._timeout_s(), self.router.MAX_BUDGET_S)
        self.assertLess(self.router.MAX_BUDGET_S, self.router.MANIFEST_TIMEOUT_S)

    def test_dedup_key_is_unique_per_tool_call(self):
        one = self.router.dedup_key(SID, "Which branch?", "toolu_01")
        two = self.router.dedup_key(SID, "Which branch?", "toolu_02")
        self.assertNotEqual(one, two)
        self.assertEqual(one, self.router.dedup_key(SID, "Which branch?", "toolu_01"))

    def test_dedup_key_without_tool_use_id_uses_a_time_bucket(self):
        class Clock:
            def __init__(self, value):
                self.value = value

            def time(self):
                return self.value

        old = self.router.time
        try:
            self.router.time = Clock(1000.0)
            same_a = self.router.dedup_key(SID, "Which branch?")
            same_b = self.router.dedup_key(SID, "Which branch?")
            self.router.time = Clock(1300.0)
            later = self.router.dedup_key(SID, "Which branch?")
        finally:
            self.router.time = old
        self.assertEqual(same_a, same_b)
        self.assertNotEqual(same_a, later)

    # --- the card shape and the marker ----------------------------------

    def test_post_card_bounds_the_card_and_recommends_nothing(self):
        calls = os.path.join(self.tmp.name, "calls.json")
        module = os.path.join(self.tmp.name, "fake_attention_ask.py")
        with open(module, "w") as fh:
            fh.write(FAKE_ATTENTION_ASK)
        # A fresh router module: `setUp` stubs `post_card` on the shared one.
        real = load_router()
        real.ASK = module
        os.environ["FAKE_ASK_CALLS"] = calls
        item_id, why = real.post_card(
            SID, "Which branch?", ["feat/a", "feat/b"], "toolu_01", 210
        )
        self.assertEqual(item_id, "a" * 32)
        self.assertEqual(why, "")
        with open(calls) as fh:
            recorded = json.load(fh)
        self.assertTrue(recorded["expires_at"])
        self.assertEqual([o["recommended"] for o in recorded["options"]], [False, False])
        self.assertTrue(recorded["dedup_key"].startswith("worker-question:"))

    def marker_path(self):
        return os.path.join(self.tmp.name, "attn", f"{SID}.answer.json")

    def test_existing_marker_is_never_overwritten(self):
        os.makedirs(os.path.join(self.tmp.name, "attn"), exist_ok=True)
        with open(self.marker_path(), "w") as fh:
            json.dump(
                {"answerer_session": "mgr", "answerer_kind": "operator", "ts": time.time()},
                fh,
            )
        self.assertTrue(self.router.write_marker(SID, "supervisor:gate-answerer"))
        with open(self.marker_path()) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "operator")

    def test_marker_operator_arm(self):
        self.assertTrue(self.router.write_marker(SID, "attention-board"))
        with open(self.marker_path()) as fh:
            record = json.load(fh)
        self.assertEqual(record["answerer_kind"], "operator")
        self.assertEqual(record["answerer_session"], "")

    def test_marker_gate_answerer_is_manager(self):
        self.assertTrue(self.router.write_marker(SID, "supervisor:gate-answerer"))
        with open(self.marker_path()) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "manager")

    def test_marker_unknown_arm_is_other(self):
        self.assertTrue(self.router.write_marker(SID, "someone:else"))
        with open(self.marker_path()) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "other")

    def test_manager_first_carrier_is_merged_not_clobbered(self):
        os.makedirs(os.path.join(self.tmp.name, "attn"), exist_ok=True)
        with open(self.marker_path(), "w") as fh:
            json.dump({"answers": {"dedup-1": {"verdict": "declined"}}}, fh)
        self.assertTrue(self.router.write_marker(SID, "supervisor:gate-answerer"))
        with open(self.marker_path()) as fh:
            record = json.load(fh)
        self.assertEqual(record["answers"], {"dedup-1": {"verdict": "declined"}})
        self.assertEqual(record["answerer_kind"], "manager")

    def test_stale_marker_is_replaced(self):
        os.makedirs(os.path.join(self.tmp.name, "attn"), exist_ok=True)
        with open(self.marker_path(), "w") as fh:
            json.dump(
                {"answerer_session": "old", "answerer_kind": "manager", "ts": time.time() - 10000},
                fh,
            )
        self.assertTrue(self.router.write_marker(SID, "attention-board"))
        with open(self.marker_path()) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "operator")


if __name__ == "__main__":
    unittest.main()
