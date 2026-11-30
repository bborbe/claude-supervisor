#!/usr/bin/env python3
"""Tests for scripts/resource-lock.py — the topic-page resource lock.

The task's own probes live here:

  * two goal managers contending for one locked resource → exactly one starts (SC2);
  * the second waits and its WAITING names the holder (SC3);
  * the lock releases when the holder's worker finishes, and the waiter then proceeds (SC5);
  * the lock is checked before both the start and the nudge path (SC4 is exercised at the
    script level — `check()` is what both paths call).

⚠️ The liveness probe is injected, never manufactured. A fabricated session id would read
`UNKNOWN`/`ABSENT` from the real instrument and turn a "held" case into a "stale" one, which
is the opposite verdict.
"""

import importlib.util
import io
import os
import pathlib
import tempfile
import threading
import unittest
from contextlib import redirect_stdout

_HERE = pathlib.Path(__file__).resolve().parent

TOPIC = "Test Topic"

PAGE = """---
page_type: topic
status: in_progress
---

# Resource Locks

## gpu

- **Resource:** sun GPU, 16 GB
- **Exclusive:** yes
- **Order:**
  1. [[Elin Carries a VYRMA-Style Music Video]]
  2. [[Create AI-Generated Videos with Consistent Character]]
  3. [[Poppy Presents Her First Educational Video]]

## render-farm

- **Resource:** shared render farm
- **Exclusive:** no
- **Order:**
  1. [[Some Goal]]
"""


def load():
    spec = importlib.util.spec_from_file_location(
        "resource_lock", str(_HERE.parent / "resource-lock.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class ResourceLockTest(unittest.TestCase):
    def setUp(self):
        self.rl = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.vault = self.tmp.name
        os.makedirs(os.path.join(self.vault, "23 Topics"))
        with open(os.path.join(self.vault, "23 Topics", TOPIC + ".md"), "w",
                  encoding="utf-8") as fh:
            fh.write(PAGE)
        self._old = os.environ.get("RESOURCE_LOCK_DIR")
        os.environ["RESOURCE_LOCK_DIR"] = os.path.join(self.vault, "locks")

    def tearDown(self):
        if self._old is None:
            os.environ.pop("RESOURCE_LOCK_DIR", None)
        else:
            os.environ["RESOURCE_LOCK_DIR"] = self._old
        self.tmp.cleanup()

    # --- parsing -----------------------------------------------------------

    def test_parses_resources_and_order(self):
        locks = self.rl.parse_locks(PAGE)
        self.assertEqual({"gpu", "render-farm"}, set(locks))
        self.assertEqual(True, locks["gpu"]["exclusive"])
        self.assertEqual(
            ["Elin Carries a VYRMA-Style Music Video",
             "Create AI-Generated Videos with Consistent Character",
             "Poppy Presents Her First Educational Video"],
            locks["gpu"]["order"])
        self.assertEqual(False, locks["render-farm"]["exclusive"])

    def test_absent_section_declares_nothing(self):
        self.assertEqual({}, self.rl.parse_locks("# Impact\n\n- something\n"))

    # --- check -------------------------------------------------------------

    def test_a_free_lock_is_go(self):
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal A")
        self.assertEqual("go", verdict)

    def test_an_undeclared_resource_is_not_declared(self):
        verdict, _ = self.rl.check(self.vault, TOPIC, "nope", "Goal A")
        self.assertEqual("not-declared", verdict)

    def test_a_non_exclusive_resource_is_always_go(self):
        self.rl.acquire(self.vault, TOPIC, "render-farm", "Goal A", "s1")
        verdict, _ = self.rl.check(self.vault, TOPIC, "render-farm", "Goal B")
        self.assertEqual("go", verdict)

    def test_an_unreadable_topic_page_is_cannot_tell_never_go(self):
        os.unlink(os.path.join(self.vault, "23 Topics", TOPIC + ".md"))
        verdict, holder = self.rl.check(self.vault, TOPIC, "gpu", "Goal A")
        self.assertEqual("cannot-tell", verdict)
        self.assertIn("reason", holder)

    # --- the contention probes (SC2, SC3, SC5) -----------------------------

    def test_two_managers_contending_start_exactly_one(self):
        # SC2: first manager acquires, second is refused — exactly one start.
        v1, _ = self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                                liveness=lambda sid: True)
        v2, holder = self.rl.acquire(self.vault, TOPIC, "gpu", "Goal B", "sess-b",
                                     liveness=lambda sid: True)
        self.assertEqual("acquired", v1)
        self.assertEqual("held", v2)
        self.assertEqual("Goal A", holder["holder_goal"])

    def test_the_second_manager_waits_and_names_the_holder(self):
        # SC3: the check that the WAITING render is built from names the holder.
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        verdict, holder = self.rl.check(self.vault, TOPIC, "gpu", "Goal B",
                                        liveness=lambda sid: True)
        self.assertEqual("wait", verdict)
        self.assertEqual("Goal A", holder["holder_goal"])
        self.assertEqual("sess-a", holder["holder_session"])

    def test_release_lets_the_waiter_proceed(self):
        # SC5: holder finishes → release → the waiter's next check is go.
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        self.assertEqual(("wait", "Goal A"),
                         (lambda t: (t[0], t[1]["holder_goal"]))(
                             self.rl.check(self.vault, TOPIC, "gpu", "Goal B",
                                           liveness=lambda sid: True)))
        verdict, _ = self.rl.release(self.vault, TOPIC, "gpu", "Goal A")
        self.assertEqual("released", verdict)
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B",
                                   liveness=lambda sid: True)
        self.assertEqual("go", verdict)

    def test_release_by_a_non_holder_is_refused(self):
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        verdict, holder = self.rl.release(self.vault, TOPIC, "gpu", "Goal B")
        self.assertEqual("not-holder", verdict)
        self.assertEqual("Goal A", holder["holder_goal"])

    def test_a_dead_holder_is_stale_and_reclaimable(self):
        # The holder's session is gone → the lock is stale, the waiter may take it.
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B",
                                   liveness=lambda sid: False)
        self.assertEqual("go", verdict)
        verdict, holder = self.rl.acquire(self.vault, TOPIC, "gpu", "Goal B", "sess-b",
                                          liveness=lambda sid: False)
        self.assertEqual("acquired", verdict)
        self.assertEqual("Goal B", holder["holder_goal"])

    def test_an_unreadable_liveness_never_steals_the_lock(self):
        # Fail closed: a probe that raises is cannot-tell, not stale.
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)

        def boom(sid):
            raise RuntimeError("instrument down")

        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B", liveness=boom)
        self.assertEqual("cannot-tell", verdict)

    def test_an_unknown_liveness_is_cannot_tell_not_stale(self):
        # The blocking defect: default_liveness must NOT map UNKNOWN to "stale".
        class FakeOwner:
            def session_verdict(self, sid):
                return "UNKNOWN"

        self.rl._OWNER = FakeOwner()
        self.rl.write_holder(self.vault, TOPIC, "gpu",
                             {"holder_goal": "Goal A", "holder_session": "sess-a",
                              "resource": "gpu", "topic": TOPIC})
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B")
        self.assertEqual("cannot-tell", verdict)

    def test_an_absent_liveness_is_stale_and_reclaimable(self):
        class FakeOwner:
            def session_verdict(self, sid):
                return "ABSENT"

        self.rl._OWNER = FakeOwner()
        self.rl.write_holder(self.vault, TOPIC, "gpu",
                             {"holder_goal": "Goal A", "holder_session": "sess-a",
                              "resource": "gpu", "topic": TOPIC})
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B")
        self.assertEqual("go", verdict)

    def test_a_non_exclusive_resource_takes_no_lock(self):
        verdict, holder = self.rl.acquire(self.vault, TOPIC, "render-farm", "Goal A", "sess-a",
                                          liveness=lambda s: True)
        self.assertEqual("acquired", verdict)
        self.assertEqual({}, holder)
        self.assertEqual({}, self.rl.read_holder(self.vault, TOPIC, "render-farm"))

    def test_a_restarted_goal_refreshes_the_holder_session(self):
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-old",
                        liveness=lambda s: True)
        v, holder = self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-new",
                                    liveness=lambda s: True)
        self.assertEqual("acquired", v)
        self.assertEqual("sess-new", holder["holder_session"])
        # a rival now sees it held under the new session, not stale under the old one
        v2, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal B",
                              liveness=lambda s: s == "sess-new")
        self.assertEqual("wait", v2)

    def test_resolve_goal_finds_the_declared_resource(self):
        class FakeOwner:
            def declaring_topic(self, vault, goal):
                return TOPIC

        self.rl._OWNER = FakeOwner()
        topic, resources, reason = self.rl.resolve_goal(
            self.vault, "Elin Carries a VYRMA-Style Music Video")
        self.assertEqual(TOPIC, topic)
        self.assertEqual(["gpu"], resources)
        self.assertEqual("", reason)
        # a goal in no Order list resolves to no resource
        _, none, _ = self.rl.resolve_goal(self.vault, "Some Other Goal")
        self.assertEqual([], none)

    def test_multi_resource_acquire_releases_on_partial_failure(self):
        # a goal on two resources; the second is held, so the first must not leak
        td = tempfile.TemporaryDirectory()
        vault2 = td.name
        os.makedirs(os.path.join(vault2, "23 Topics"))
        page = ("# Resource Locks\n\n## a\n\n- **Resource:** A\n- **Order:**\n  1. [[Goal X]]\n\n"
                "## b\n\n- **Resource:** B\n- **Order:**\n  1. [[Goal X]]\n")
        with open(os.path.join(vault2, "23 Topics", "Two.md"), "w", encoding="utf-8") as fh:
            fh.write(page)
        self.rl.write_holder(vault2, "Two", "b",
                             {"holder_goal": "Goal Y", "holder_session": "s-y",
                              "resource": "b", "topic": "Two"})
        try:
            v, _ = self.rl.acquire_all(vault2, "Two", ["a", "b"], "Goal X", "s-x",
                                       liveness=lambda s: True)
            self.assertEqual("held", v)
            self.assertEqual({}, self.rl.read_holder(vault2, "Two", "a"))
        finally:
            td.cleanup()

    def test_acquire_on_an_undeclared_resource_reports_not_declared(self):
        buf = io.StringIO()
        with redirect_stdout(buf):
            code = self.rl.main(["--vault", self.vault, "--topic", TOPIC,
                                 "--resource", "nope", "--goal", "Goal A",
                                 "--acquire", "--session", "s-a"])
        self.assertEqual(0, code)
        self.assertEqual("not-declared", buf.getvalue().strip())
        self.assertEqual({}, self.rl.read_holder(self.vault, TOPIC, "nope"))

    def test_a_topicless_goal_resolves_to_no_lock_not_cannot_tell(self):
        # a supported partial-tree goal manager (no declaring topic) must proceed unlocked
        class FakeOwner:
            def declaring_topic(self, vault, goal):
                return ""

        self.rl._OWNER = FakeOwner()
        topic, resources, reason = self.rl.resolve_goal(self.vault, "Lone Goal")
        self.assertEqual("", topic)
        self.assertEqual([], resources)
        self.assertEqual("", reason)

        buf = io.StringIO()
        with redirect_stdout(buf):
            code = self.rl.main(["--vault", self.vault, "--goal", "Lone Goal", "--check"])
        self.assertEqual(0, code)
        self.assertEqual("not-declared", buf.getvalue().strip())

    def test_concurrent_acquire_lets_exactly_one_win(self):
        # SC2 under real concurrency: the O_EXCL claim must let only one manager take it.
        results = []
        barrier = threading.Barrier(2)

        def worker(goal, sid):
            barrier.wait()
            v, _ = self.rl.acquire(self.vault, TOPIC, "gpu", goal, sid,
                                   liveness=lambda s: True)
            results.append(v)

        threads = [threading.Thread(target=worker, args=("Goal A", "sess-a")),
                   threading.Thread(target=worker, args=("Goal B", "sess-b"))]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        self.assertEqual(1, results.count("acquired"), results)

    def test_the_holder_may_re_check_itself(self):
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        verdict, _ = self.rl.check(self.vault, TOPIC, "gpu", "Goal A",
                                   liveness=lambda sid: True)
        self.assertEqual("go", verdict)

    # --- show / CLI --------------------------------------------------------

    def test_show_renders_resource_order_and_holder(self):
        self.rl.acquire(self.vault, TOPIC, "gpu", "Goal A", "sess-a",
                        liveness=lambda sid: True)
        lines, code = self.rl.show(self.vault, TOPIC)
        self.assertEqual(0, code)
        text = "\n".join(lines)
        self.assertIn("resource: sun GPU, 16 GB", text)
        self.assertIn("exclusive: yes", text)
        self.assertIn("order: Elin Carries a VYRMA-Style Music Video -> ", text)
        self.assertIn("holder: Goal A/sess-a", text)

    def test_show_reports_an_absent_holder_as_none(self):
        lines, _ = self.rl.show(self.vault, TOPIC)
        self.assertIn("holder: none", "\n".join(lines))

    def test_cli_acquire_then_check_then_release(self):
        # The CLI path the goal manager actually runs.
        self.rl._OWNER = None
        base = ["--vault", self.vault, "--topic", TOPIC, "--resource", "gpu"]

        def run(*extra):
            buf = io.StringIO()
            with redirect_stdout(buf):
                code = self.rl.main(list(base) + list(extra))
            return code, buf.getvalue().strip()

        # A check on a free lock is `go`.
        code, out = run("--check", "--goal", "Goal A")
        self.assertEqual((0, "go"), (code, out))

        # Acquire. `default_liveness` reads the real instrument; the holder is recorded and
        # its session is not a real live id, so a later *check* would read it stale. Assert
        # only the acquire itself, which does not consult liveness on an empty store.
        code, out = run("--acquire", "--goal", "Goal A", "--session", "sess-a")
        self.assertEqual((0, "acquired"), (code, out))

        # Show names the holder.
        code, out = run("--show")
        self.assertIn("holder: Goal A/sess-a", out)

        # Release.
        code, out = run("--release", "--goal", "Goal A")
        self.assertEqual((0, "released"), (code, out))


if __name__ == "__main__":
    unittest.main()
