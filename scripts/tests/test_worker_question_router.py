#!/usr/bin/env python3
"""worker-question-router — the fail-open contract and the answered path.

The hook sits on `PreToolUse: AskUserQuestion` for every session that loads the
plugin, so the two things worth pinning are the ones that decide whether a worker
can be blocked at all: every failure exits 0 (the modal renders as it does today),
and only an answer that names one of the question's own options produces the deny.
"""

import importlib.util
import io
import json
import os
import sys
import tempfile
import textwrap
import unittest

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ROUTER = os.path.join(HERE, "worker-question-router.py")

#: A stand-in for `attention-ask.py`: `post` prints an item id, `poll` prints the
#: terminal the test wants. The router shells out, so the seam is a real process.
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


def load_router():
    spec = importlib.util.spec_from_file_location("worker_question_router", ROUTER)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def payload(questions, tool="AskUserQuestion", session="11111111-2222-3333-4444-555555555555"):
    return {
        "tool_name": tool,
        "session_id": session,
        "tool_input": {"questions": questions},
    }


ONE_QUESTION = [
    {
        "question": "Which branch?",
        "header": "Branch",
        "options": [{"label": "feat/a"}, {"label": "feat/b"}],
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
        self.old_stdin, self.old_stderr = sys.stdin, sys.stderr
        self.old_env = dict(os.environ)

    def tearDown(self):
        sys.stdin, sys.stderr = self.old_stdin, self.old_stderr
        os.environ.clear()
        os.environ.update(self.old_env)

    def run_hook(self, doc, poll="OPEN", env=None):
        sys.stdin = io.StringIO(json.dumps(doc))
        err = io.StringIO()
        sys.stderr = err
        os.environ["FAKE_POLL"] = poll
        os.environ["SUPERVISOR_ATTENTION_STATE_DIR"] = os.path.join(self.tmp.name, "attn")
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


if __name__ == "__main__":
    unittest.main()
