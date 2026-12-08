"""Tests for scripts/crashed-managers.py — the uncovered live-but-lapsed card.

The predicate has three conditions and every one of them is a way the card must NOT fire, so
each gets a case. `cadence_state` and `session_state` are stubbed: both shell out to another
script, and this file is about the *decision*, not about re-testing those two instruments.
"""

import contextlib
import importlib.util
import io
import json
import os
import subprocess
import tempfile
import unittest

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
_spec = importlib.util.spec_from_file_location(
    "crashed_managers", os.path.join(REPO, "scripts", "crashed-managers.py")
)
cm = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cm)


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(text)


class EvaluateTest(unittest.TestCase):
    def setUp(self):
        cm._MEMO.clear()
        self.tmp = tempfile.TemporaryDirectory()
        self.vault = os.path.join(self.tmp.name, "vault")
        self.goals = os.path.join(self.vault, "24 Goals")
        self.topics = os.path.join(self.vault, "23 Topics")
        os.makedirs(self.goals)
        os.makedirs(self.topics)
        self._cadence = cm.cadence_state
        self._verdict = cm.session_state

    def tearDown(self):
        cm.cadence_state = self._cadence
        cm.session_state = self._verdict
        self.tmp.cleanup()

    def goal(self, name, sid="aaaa1111-0000-0000-0000-000000000000"):
        write(os.path.join(self.goals, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: goal\n---\n\n# Impact\n")

    def topic(self, name, goals, sid="bbbb2222-0000-0000-0000-000000000000"):
        body = "\n".join(f"- [ ] [[{g}]]" for g in goals)
        write(os.path.join(self.topics, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: topic\n---\n\n## Goals\n\n{body}\n")

    def stub(self, state, verdict):
        cm.cadence_state = lambda name, branch: state
        cm.session_state = lambda sid: verdict

    def kept_goal(self, name, phase="execution", status="in_progress",
                  sid="aaaa1111-0000-0000-0000-000000000000"):
        write(os.path.join(self.goals, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: goal\nstatus: {status}\n"
              f"phase: {phase}\n---\n\n# Impact\n")

    # --- the goal branch is revived (2026-11-28): an in_progress goal is carded ---------

    def test_a_live_lapsed_in_progress_goal_is_carded(self):
        """Revived 2026-11-28 (PR #1122): a LIVE-but-lapsed goal manager is uncovered and is
        carded, exactly like a topic — the retirement that suppressed it is gone."""
        self.kept_goal("Topicless Goal")
        self.stub("STALE", "LIVE")
        row = cm.evaluate(self.vault, "goal", "topicless-goal")
        self.assertTrue(row["card"], row["reason"])

    def test_a_live_lapsed_goal_manager_is_carded(self):
        """`LAPSED` is a lapse (2026-12-08): the arm file is past the hard cap while the
        session's transcript still moves, so the manager is alive but will not be re-armed.
        Before this change `evaluate()` rejected every state but `STALE`, so a `LAPSED`
        manager raised nothing — the defect this test pins."""
        self.kept_goal("Lapsed Goal")
        self.stub("LAPSED", "LIVE")
        row = cm.evaluate(self.vault, "goal", "lapsed-goal")
        self.assertTrue(row["card"], row["reason"])
        self.assertEqual(row["state"], "LAPSED")

    def test_a_goal_with_no_status_is_not_carded(self):
        """A goal page with no status has no running manager to keep, so it is reported, never
        carded — even when nothing covers it."""
        self.goal("Lonely Goal")
        self.stub("STALE", "LIVE")
        row = cm.evaluate(self.vault, "goal", "lonely-goal")
        self.assertFalse(row["card"], row["reason"])
        self.assertIn("status", row["reason"])

    def test_a_non_in_progress_goal_is_not_carded(self):
        """Only an in_progress goal has a manager to keep; todo/backlog goals are reported,
        never carded, whatever their phase."""
        for name, phase, status in (("Todo Goal", "todo", "todo"),
                                    ("Backlog Goal", "execution", "backlog")):
            with self.subTest(name=name):
                self.kept_goal(name, phase=phase, status=status)
                self.stub("STALE", "LIVE")
                row = cm.evaluate(self.vault, "goal", name.lower().replace(" ", "-"))
                self.assertFalse(row["card"], row["reason"])

    def test_a_live_in_progress_goal_whose_session_is_absent_is_not_carded(self):
        """An in_progress goal whose manager session is gone is an abandoned record, not a
        live-but-lapsed manager — the card is for a LIVE session whose loop lapsed."""
        self.kept_goal("Gone Goal")
        self.stub("STALE", "ABSENT")
        row = cm.evaluate(self.vault, "goal", "gone-goal")
        self.assertFalse(row["card"], row["reason"])

    def test_a_stood_down_in_progress_goal_is_not_carded(self):
        """A deliberate stand-down (STOPPED cadence) is never a crash — the goal reads
        card false with a STOPPED reason, the exact pair the operator E2E checks."""
        self.kept_goal("Stopped Goal")
        self.stub("STOPPED", "LIVE")
        row = cm.evaluate(self.vault, "goal", "stopped-goal")
        self.assertFalse(row["card"], row["reason"])
        self.assertIn("STOPPED", row["reason"])

    def test_fleet_keeps_reads_the_four_conditions(self):
        """The predicate survives for the census and the ownership resolver; `evaluate` no
        longer consults it, but its contract must not rot."""
        self.kept_goal("Kept")
        self.kept_goal("No Id", sid="")
        self.kept_goal("Declared")
        self.topic("T", ["Declared"])
        self.assertTrue(cm.fleet_keeps(self.vault, "Kept"))
        self.assertFalse(cm.fleet_keeps(self.vault, "No Id"))
        self.assertFalse(cm.fleet_keeps(self.vault, "Declared"))
        self.assertFalse(cm.fleet_keeps(self.vault, "Missing Page"))

    # --- `declares()`: the topic→goal membership predicate --------------------
    # `evaluate` does not consult it (goal status gates carding), but `declaring_topics`
    # and the ownership resolver still do, so its link semantics are pinned directly.

    def test_alias_and_heading_link_forms_declare(self):
        for body in ("- [[Covered Goal|alias]]", "- [[Covered Goal#Some Heading]]",
                     "- [[covered goal]]"):
            with self.subTest(body=body):
                self.assertTrue(cm.declares(f"## Goals\n\n{body}\n", "Covered Goal"), body)

    def test_prose_inside_the_goals_section_does_not_declare(self):
        """A `## Goals` section records removals in prose; that is not a declaration."""
        text = ("## Goals\n\n- [[In Scope Goal]]\n\n"
                "Removed 2026-09-20: [[Lonely Goal]] was re-homed.\n")
        self.assertFalse(cm.declares(text, "Lonely Goal"))

    def test_a_link_after_another_link_is_not_a_declaration(self):
        """Only a bullet whose FIRST wikilink is the goal declares it — a mention in the
        same bullet is not membership."""
        self.assertFalse(cm.declares("## Goals\n\n- [[Other]] and [[Covered Goal]]\n",
                                     "Covered Goal"))

    def test_declaring_topics_names_every_declaring_topic_sorted(self):
        self.topic("Zeta Topic", ["Covered Goal"])
        self.topic("Alpha Topic", ["Covered Goal"])
        self.topic("Unrelated Topic", ["Another Goal"])
        self.assertEqual(cm.declaring_topics(self.vault, "Covered Goal"),
                         ["Alpha Topic", "Zeta Topic"])

    # --- the generic pipeline, on the live topic branch ----------------------

    def topic_page(self, name, sid="cccc3333-0000-0000-0000-000000000000", extra=""):
        write(os.path.join(self.topics, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: topic\n{extra}---\n\n# Goals\n")

    def test_stopped_is_a_stand_down_never_a_crash(self):
        self.topic_page("Stood Down")
        self.stub("STOPPED", "LIVE")
        row = cm.evaluate(self.vault, "topic", "stood-down")
        self.assertFalse(row["card"])
        self.assertIn("STOPPED", row["reason"])

    def test_an_absent_session_is_an_abandoned_record(self):
        self.topic_page("Abandoned")
        self.stub("STALE", "ABSENT")
        row = cm.evaluate(self.vault, "topic", "abandoned")
        self.assertFalse(row["card"])
        self.assertIn("ABSENT", row["reason"])

    def test_an_undecidable_probe_is_never_a_card(self):
        self.topic_page("Undecidable")
        self.stub("STALE", "UNKNOWN")
        row = cm.evaluate(self.vault, "topic", "undecidable")
        self.assertFalse(row["card"])
        self.assertIn("UNKNOWN", row["reason"])

    def test_a_page_without_a_session_id_is_unverifiable(self):
        write(os.path.join(self.topics, "No Sid.md"), "---\npage_type: topic\n---\n")
        self.stub("STALE", "LIVE")
        row = cm.evaluate(self.vault, "topic", "no-sid")
        self.assertFalse(row["card"])
        # The reason names no field: `claude_session_id` is the only key a page records
        # its manager in, so "no session id" is the honest phrasing rather than naming
        # a key the reader happened to miss.
        self.assertIn("no session id", row["reason"])

    def test_a_page_carrying_only_the_retired_key_resolves_to_nothing(self):
        # The retired key is gone from every page in both vaults and nothing writes it.
        # Reading it would resurrect an id no writer produces, so a page carrying only
        # the retired key must read as having no recorded manager.
        write(os.path.join(self.topics, "Legacy.md"),
              "---\nmanager_session_id: cccc3333-0000-0000-0000-000000000000\n"
              "page_type: topic\n---\n\n# Goals\n")
        cm.cadence_state = lambda name, branch: "STALE"
        row = cm.evaluate(self.vault, "topic", "legacy")
        self.assertFalse(row["card"])
        self.assertIn("no session id", row["reason"])

    def test_a_mixed_page_resolves_to_claude_session_id(self):
        # A page left over from the tolerance window carries both keys. `claude_session_id`
        # is the one read, so the retired id can never be probed in its place.
        write(os.path.join(self.topics, "Mixed.md"),
              "---\nmanager_session_id: cccc3333-0000-0000-0000-000000000000\n"
              "claude_session_id: dddd4444-0000-0000-0000-000000000000\n"
              "page_type: topic\n---\n\n# Goals\n")
        cm.cadence_state = lambda name, branch: "STALE"
        seen = []

        def verdict(sid):
            seen.append(sid)
            return "LIVE"

        cm.session_state = verdict
        cm.evaluate(self.vault, "topic", "mixed")
        # The surviving key is the one probed; the retired id is never consulted while
        # the surviving one is present.
        self.assertEqual(seen, ["dddd4444-0000-0000-0000-000000000000"])

    def test_a_record_with_no_page_is_abandoned(self):
        self.stub("STALE", "LIVE")
        row = cm.evaluate(self.vault, "topic", "no-such-topic")
        self.assertFalse(row["card"])
        self.assertIn("abandoned record", row["reason"])

    def test_a_topic_manager_is_never_covered(self):
        write(os.path.join(self.topics, "Lapsed Topic.md"),
              "---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n\n# Goals\n")
        self.stub("STALE", "LIVE")
        row = cm.evaluate(self.vault, "topic", "lapsed-topic")
        self.assertTrue(row["card"], row["reason"])


class RetainedPredicateTest(unittest.TestCase):
    """The two goal-coverage predicates survive (the keeper census and the ownership resolver
    use the declaring-topic map); `evaluate` no longer consults them, so they are pinned here
    directly rather than through a card that can no longer fire."""

    def setUp(self):
        cm._MEMO.clear()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = os.path.join(self.tmp.name, "vault")
        self.goals = os.path.join(self.vault, "24 Goals")
        self.topics = os.path.join(self.vault, "23 Topics")
        os.makedirs(self.goals)
        os.makedirs(self.topics)
        self._cadence = cm.cadence_state
        self._verdict = cm.session_state
        self.addCleanup(lambda: (setattr(cm, "cadence_state", self._cadence),
                                 setattr(cm, "session_state", self._verdict)))

    def topic(self, name, goals, sid="bbbb2222-0000-0000-0000-000000000000"):
        body = "\n".join(f"- [ ] [[{g}]]" for g in goals)
        write(os.path.join(self.topics, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: topic\n---\n\n## Goals\n\n{body}\n")

    def test_topic_manager_live_is_true_for_a_live_armed_topic_that_declares_the_goal(self):
        self.topic("A Topic", ["A Goal"])
        cm.session_state = lambda sid: "LIVE"
        cm.cadence_state = lambda name, branch: "OK"
        self.assertTrue(cm.topic_manager_live(self.vault, "A Goal"))

    def test_topic_manager_live_is_false_when_the_topics_loop_is_stopped(self):
        """A LIVE session with a STOPPED loop covers nothing — `/supervisor:stop` disarms it."""
        self.topic("A Topic", ["A Goal"])
        cm.session_state = lambda sid: "LIVE"
        cm.cadence_state = lambda name, branch: "STOPPED"
        self.assertFalse(cm.topic_manager_live(self.vault, "A Goal"))

    def test_topic_manager_live_is_false_when_no_topic_declares_the_goal(self):
        self.topic("A Topic", ["Another Goal"])
        cm.session_state = lambda sid: "LIVE"
        cm.cadence_state = lambda name, branch: "OK"
        self.assertFalse(cm.topic_manager_live(self.vault, "A Goal"))

    def test_unkept_topics_maps_dead_to_resume_and_undecidable_to_cannot_tell(self):
        self.topic("Dead Topic", ["G"], sid="dead0000-0000-0000-0000-000000000000")
        self.topic("Unknown Topic", ["G"], sid="unk00000-0000-0000-0000-000000000000")
        self.topic("Live Topic", ["G"], sid="live0000-0000-0000-0000-000000000000")
        cm.session_state = lambda sid: (
            "ABSENT" if sid.startswith("dead")
            else "UNKNOWN" if sid.startswith("unk")
            else "LIVE")
        self.assertEqual(cm.unkept_topics(self.vault), {
            "Dead Topic": "resume", "Unknown Topic": "cannot-tell"})

    def test_unkept_topics_skips_a_topic_with_no_session_id(self):
        self.topic("No Sid Topic", ["G"], sid="")
        self.assertEqual(cm.unkept_topics(self.vault), {})


class SubjectsTest(unittest.TestCase):
    def setUp(self):
        cm._MEMO.clear()
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = self.tmp.name

    def tearDown(self):
        self.tmp.cleanup()

    def test_legacy_records_are_counted_and_never_attributed(self):
        for name in ("goal--a-goal.cadence", "topic--a-topic.cadence", "flat-legacy.cadence"):
            write(os.path.join(self.dir, name), "900\n")
        pairs, legacy = cm.subjects(self.dir)
        self.assertEqual(pairs, [("goal", "a-goal"), ("topic", "a-topic")])
        self.assertEqual(legacy, 1)

    def test_an_unreadable_dir_refuses_rather_than_reads_empty(self):
        with self.assertRaises(cm.Refused):
            cm.subjects(os.path.join(self.dir, "does-not-exist"))


class Proc:
    """A `subprocess.run` result, shaped like the real one."""

    def __init__(self, stdout="", stderr="", returncode=0):
        self.stdout = stdout
        self.stderr = stderr
        self.returncode = returncode


class Recorder:
    """A `subprocess.run` replacement that records argv and answers by script name."""

    def __init__(self, answer=None):
        self.calls = []
        self._answer = answer or (lambda argv: Proc(stdout="posted item-1\n"))

    def __call__(self, argv, **kwargs):
        self.calls.append(list(argv))
        return self._answer(list(argv))

    def posted(self):
        """The argv lists that invoked attention-ask.py post."""
        return [c for c in self.calls if any("attention-ask.py" in str(a) for a in c)]


class MainTest(unittest.TestCase):
    """`main()` and `post()` — the exit-code contract and the card loop."""

    def setUp(self):
        cm._MEMO.clear()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = os.path.join(self.tmp.name, "vault")
        self.goals = os.path.join(self.vault, "24 Goals")
        self.topics = os.path.join(self.vault, "23 Topics")
        self.statedir = os.path.join(self.tmp.name, "state")
        for d in (self.goals, self.topics, self.statedir):
            os.makedirs(d)
        self._run = cm.subprocess.run
        self._cadence = cm.cadence_state
        self._verdict = cm.session_state
        self.addCleanup(self.restore)

    def restore(self):
        cm.subprocess.run = self._run
        cm.cadence_state = self._cadence
        cm.session_state = self._verdict

    def goal(self, name, sid="aaaa1111-0000-0000-0000-000000000000"):
        write(os.path.join(self.goals, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: goal\n---\n\n# Impact\n")

    def topic_page(self, name, sid="cccc3333-0000-0000-0000-000000000000"):
        write(os.path.join(self.topics, f"{name}.md"),
              f"---\nclaude_session_id: {sid}\npage_type: topic\n---\n\n# Goals\n")

    def cadence(self, branch, base):
        write(os.path.join(self.statedir, f"{branch}--{base}.cadence"), "900\n")

    def stub(self, state="STALE", verdict="LIVE"):
        cm.cadence_state = lambda name, branch: state
        cm.session_state = lambda sid: verdict

    def run_main(self, *argv):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = cm.main(list(argv))
        return code, out.getvalue(), err.getvalue()

    def test_a_refused_post_raises_rather_than_reporting_success(self):
        cm.subprocess.run = Recorder(lambda argv: Proc(stderr="store unreachable", returncode=2))
        with self.assertRaises(cm.Refused) as ctx:
            cm.post({"branch": "goal", "base": "lonely-goal", "subject": "Lonely Goal",
                 "session": "aaaa1111-0000-0000-0000-000000000000"})
        self.assertIn("store unreachable", str(ctx.exception))

    def test_a_failed_post_refuses_the_whole_round(self):
        self.topic_page("Lonely Topic")
        self.cadence("topic", "lonely-topic")
        self.stub()
        cm.subprocess.run = Recorder(lambda argv: Proc(stderr="store unreachable", returncode=2))
        code, out, err = self.run_main("--post", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 2, out)
        self.assertIn("REFUSED", err)
        self.assertNotIn("crashed-managers:", out)

    def test_one_card_per_crashed_subject_with_distinct_dedup_keys(self):
        for name, base in (("Lonely Topic", "lonely-topic"), ("Other Crash", "other-crash")):
            self.topic_page(name)
            self.cadence("topic", base)
        self.stub()
        rec = Recorder()
        cm.subprocess.run = rec
        code, out, _ = self.run_main("--post", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 0, out)
        posts = rec.posted()
        self.assertEqual(len(posts), 2, posts)
        keys = []
        for argv in posts:
            keys.append(argv[argv.index("--dedup-key") + 1])
        self.assertEqual(len(set(keys)), 2, f"colliding dedup keys: {keys}")
        self.assertIn("2 card(s)", out)

    def test_a_goal_and_a_topic_with_one_base_get_distinct_dedup_keys(self):
        """The branch is the only thing telling the two apart — a subject-only key collides.
        A goal record is never carded now, but `post()` still keys on the branch, so the
        builder is pinned directly."""
        rec = Recorder()
        cm.subprocess.run = rec
        for branch in ("goal", "topic"):
            cm.post({"branch": branch, "base": "shared-name", "subject": "Shared Name",
                     "session": "aaaa1111-0000-0000-0000-000000000000"})
        keys = [a[a.index("--dedup-key") + 1] for a in rec.posted()]
        self.assertEqual(len(keys), 2, keys)
        self.assertTrue(any("goal--shared-name" in k for k in keys), keys)
        self.assertTrue(any("topic--shared-name" in k for k in keys), keys)
        for argv in rec.posted():
            self.assertIn("--producer-kind", argv)
            self.assertEqual(argv[argv.index("--producer-kind") + 1], "manager")

    def test_a_bare_invocation_is_a_dry_run(self):
        self.topic_page("Lonely Topic")
        self.cadence("topic", "lonely-topic")
        self.stub()
        rec = Recorder()
        cm.subprocess.run = rec
        code, out, _ = self.run_main("--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 0, out)
        self.assertEqual(rec.posted(), [], "a bare invocation posted a card")
        self.assertEqual(json.loads(out)["cards"], 1)

    def test_json_posts_nothing(self):
        self.topic_page("Lonely Topic")
        self.cadence("topic", "lonely-topic")
        self.stub()
        rec = Recorder()
        cm.subprocess.run = rec
        code, out, _ = self.run_main("--json", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 0, out)
        self.assertEqual(rec.posted(), [], "--json posted a card")
        self.assertEqual(json.loads(out)["cards"], 1)

    def test_a_lapsed_subject_posts_one_card_naming_it(self):
        """The `--post` leg is the fleet round's card raiser: a `LAPSED` subject must produce
        exactly one card whose payload names the subject and its tier."""
        self.topic_page("Lapsed Topic")
        self.cadence("topic", "lapsed-topic")
        self.stub(state="LAPSED", verdict="LIVE")
        rec = Recorder()
        cm.subprocess.run = rec
        code, out, _ = self.run_main("--post", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 0, out)
        posts = rec.posted()
        self.assertEqual(len(posts), 1, posts)
        payload = posts[0][posts[0].index("--payload") + 1]
        self.assertIn("Lapsed Topic", payload)
        self.assertIn("[topic]", payload)

    def test_repeated_runs_reuse_one_dedup_key_per_lapsed_subject(self):
        """One open card, not one per check: the store's open-scoped suppression is keyed on
        the dedup key, so repeated `--post` runs must carry the SAME key for one subject."""
        self.topic_page("Lapsed Topic")
        self.cadence("topic", "lapsed-topic")
        self.stub(state="LAPSED", verdict="LIVE")
        rec = Recorder()
        cm.subprocess.run = rec
        for _ in range(3):
            self.run_main("--post", "--vault", self.vault, "--state-dir", self.statedir)
        keys = {a[a.index("--dedup-key") + 1] for a in rec.posted()}
        self.assertEqual(keys, {"fleet-crashed-manager:topic--lapsed-topic"})
        self.assertEqual(len(rec.posted()), 3)

    def test_a_healthy_subject_reads_card_false_in_json(self):
        """SC4's positive assertion: the diagnosis form names the healthy subject with
        `card: false` — a reporter that never looked would also return zero cards."""
        self.topic_page("Healthy Topic")
        self.cadence("topic", "healthy-topic")
        self.stub(state="OK", verdict="LIVE")
        rec = Recorder()
        cm.subprocess.run = rec
        code, out, _ = self.run_main("--json", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(code, 0, out)
        rows = json.loads(out)["rows"]
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["subject"], "Healthy Topic")
        self.assertFalse(rows[0]["card"])
        self.assertEqual(rows[0]["state"], "OK")
        self.assertEqual(rec.posted(), [])

    def test_an_unreadable_state_dir_refuses_with_two(self):
        code, out, err = self.run_main("--json", "--vault", self.vault,
                                       "--state-dir", os.path.join(self.tmp.name, "gone"))
        self.assertEqual(code, 2, out)
        self.assertIn("REFUSED", err)
        self.assertNotIn("crashed-managers:", out)
        self.assertNotIn("0 card", out)

    def test_json_and_post_together_are_refused_by_argparse(self):
        with self.assertRaises(SystemExit) as ctx:
            self.run_main("--json", "--post", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertEqual(ctx.exception.code, 2)

    def test_an_unreadable_subject_page_does_not_escape_as_a_traceback(self):
        self.topic_page("Lonely Topic")
        self.cadence("topic", "lonely-topic")
        self.stub()
        page = os.path.join(self.topics, "Lonely Topic.md")
        os.chmod(page, 0o000)
        self.addCleanup(os.chmod, page, 0o644)
        code, out, err = self.run_main("--json", "--vault", self.vault, "--state-dir", self.statedir)
        self.assertNotIn("Traceback", err)
        self.assertIn(code, (0, 2), out)

    def test_an_unreadable_vault_is_not_reported_as_no_crashed_managers(self):
        self.cadence("topic", "lonely-topic")
        self.stub()
        code, out, err = self.run_main("--json", "--vault", os.path.join(self.tmp.name, "nope"),
                                       "--state-dir", self.statedir)
        self.assertFalse(
            code == 0 and json.loads(out)["cards"] == 0 and "abandoned" in out,
            "an unreadable vault read as a clean, empty fleet",
        )

    def test_a_hung_or_unrunnable_store_refuses(self):
        for exc in (subprocess.TimeoutExpired(["attention-ask.py"], 60), OSError("no exec")):
            with self.subTest(exc=type(exc).__name__):
                def boom(argv, **kw):
                    raise exc
                cm.subprocess.run = boom
                with self.assertRaises(cm.Refused):
                    cm.post({"branch": "goal", "base": "lonely-goal", "subject": "Lonely Goal",
                             "session": "aaaa1111-0000-0000-0000-000000000000"})

    def test_the_age_vs_limit_reaches_the_card_payload(self):
        rec = Recorder()
        cm.subprocess.run = rec
        cm.post({"branch": "goal", "base": "lonely-goal", "subject": "Lonely Goal",
                 "session": "aaaa1111-0000-0000-0000-000000000000",
                 "detail": "age=78742s limit=4648s period=4468s(observed)"})
        payload = rec.calls[0][rec.calls[0].index("--payload") + 1]
        self.assertIn("age=78742s", payload)
        self.assertIn("limit=4648s", payload)

    def test_a_post_with_empty_stdout_still_returns_a_string(self):
        cm.subprocess.run = Recorder(lambda argv: Proc(stdout="", returncode=0))
        got = cm.post({"branch": "goal", "base": "lonely-goal", "subject": "Lonely Goal",
                 "session": "aaaa1111-0000-0000-0000-000000000000"})
        self.assertTrue(isinstance(got, str) and got)


class CadenceStateTest(unittest.TestCase):
    def setUp(self):
        cm._MEMO.clear()
        self._run = cm.subprocess.run
        self.addCleanup(lambda: setattr(cm.subprocess, "run", self._run))

    def test_the_state_is_the_first_tab_field_of_the_first_line(self):
        cm.subprocess.run = lambda argv, **kw: Proc(stdout="STALE\t300\t2026-10-29T22:00:00Z\n")
        self.assertEqual(cm.cadence_state("Lonely Goal", "goal"), "STALE")

    def test_an_unparseable_or_failed_probe_is_invalid_and_never_cards(self):
        for proc in (Proc(stdout="", returncode=2), Proc(stdout="Traceback...\n", returncode=1)):
            cm._MEMO.clear()  # or the second case is answered by the first case's memo
            cm.subprocess.run = lambda argv, **kw: proc
            self.assertEqual(cm.cadence_state("Lonely Goal", "goal"), cm.PROBE_FAILED)

    def test_the_probe_is_asked_about_this_subject_on_this_branch(self):
        rec = Recorder()
        cm.subprocess.run = rec
        cm.cadence_state("Lapsed Topic", "topic")
        argv = rec.calls[-1]
        self.assertIn("--state", argv)
        self.assertEqual(argv[argv.index("--subject") + 1], "Lapsed Topic")
        self.assertEqual(argv[argv.index("--branch") + 1], "topic")


class SessionStateTest(unittest.TestCase):
    """The one channel that can tell ABSENT from LIVE — read from exit codes, never stdout.

    ⚠️ Every other test stubs this, so a regression back to stdout matching, a wrong code map,
    or a dropped exception branch would leave the suite green while an `ABSENT` session became
    invisible again — the measured bug this script exists to avoid.
    """

    def setUp(self):
        cm._MEMO.clear()
        self._run = cm.subprocess.run
        self.addCleanup(lambda: setattr(cm.subprocess, "run", self._run))

    def test_each_exit_code_maps_to_its_verdict(self):
        for code, want in ((0, "LIVE"), (1, "ABSENT"), (2, "UNKNOWN"),
                           (3, "AMBIGUOUS"), (4, "MALFORMED")):
            cm._MEMO.clear()
            cm.subprocess.run = lambda argv, **kw: Proc(stdout="", stderr="", returncode=code)
            self.assertEqual(cm.session_state("aaaa1111-0000-0000-0000-000000000000"), want,
                             f"exit {code}")

    def test_an_undocumented_code_is_unknown_never_death(self):
        cm.subprocess.run = lambda argv, **kw: Proc(returncode=99)
        self.assertEqual(cm.session_state("aaaa1111-0000-0000-0000-000000000000"), "UNKNOWN")

    def test_a_timeout_is_unknown_never_death(self):
        def boom(argv, **kw):
            raise subprocess.TimeoutExpired(argv, 30)
        cm.subprocess.run = boom
        self.assertEqual(cm.session_state("aaaa1111-0000-0000-0000-000000000000"), "UNKNOWN")

    def test_an_oserror_is_unknown_never_death(self):
        def boom(argv, **kw):
            raise OSError("cannot exec")
        cm.subprocess.run = boom
        self.assertEqual(cm.session_state("aaaa1111-0000-0000-0000-000000000000"), "UNKNOWN")


class CoverageTest(unittest.TestCase):
    """The goal branch is revived (an in_progress live-lapsed goal is carded) and reads fail closed."""

    def setUp(self):
        cm._MEMO.clear()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = os.path.join(self.tmp.name, "vault")
        self.goals = os.path.join(self.vault, "24 Goals")
        self.topics = os.path.join(self.vault, "23 Topics")
        os.makedirs(self.goals)
        os.makedirs(self.topics)
        self._cadence = cm.cadence_state
        self._verdict = cm.session_state
        orig_cadence, orig_session = self._cadence, self._verdict
        self.addCleanup(lambda: (setattr(cm, "cadence_state", orig_cadence),
                                 setattr(cm, "session_state", orig_session)))

    def test_an_in_progress_goal_is_carded_regardless_of_topic_declarations(self):
        """Revived 2026-11-28: a live-but-lapsed in_progress goal manager is carded whether or
        not a topic declares it — a declaring topic's manager drives the goal's rows, not its
        manager's loop, so it does not cover a lapsed goal manager."""
        write(os.path.join(self.goals, "Orphan Goal.md"),
              "---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\n"
              "status: in_progress\n---\n")
        write(os.path.join(self.topics, "A Topic.md"),
              "---\nclaude_session_id: bbbb2222-0000-0000-0000-000000000000\n---\n\n"
              "## Goals\n\n- [[Orphan Goal]]\n")
        cm.cadence_state = lambda n, b: "STALE"
        cm.session_state = lambda s: "LIVE"
        row = cm.evaluate(self.vault, "goal", "orphan-goal")
        self.assertTrue(row["card"], row["reason"])

    def test_a_goal_mentioned_only_under_non_goals_is_not_declared(self):
        text = ("## Scope\n\n## Goals\n\n- [[In Scope Goal]]\n\n"
                "## Non-goals\n\n- [[Lonely Goal]]\n\n# Progress\n\n- restarted [[Lonely Goal]]\n")
        self.assertFalse(cm.declares(text, "Lonely Goal"))

    def test_an_unreadable_topic_page_refuses_rather_than_cards(self):
        """On the live topic branch the page IS the subject: an unreadable page must refuse,
        never read as "no page" and produce a card. A broken symlink is used because the
        failure is real under root too (the repo's documented test environment), where
        `chmod 000` does not deny root."""
        os.symlink(os.path.join(self.topics, "missing.md"),
                   os.path.join(self.topics, "A Topic.md"))
        cm.cadence_state = lambda n, b: "STALE"
        cm.session_state = lambda s: "LIVE"
        try:
            row = cm.evaluate(self.vault, "topic", "a-topic")
        except cm.Refused:
            return  # refusing is the stronger form of "no card"
        self.assertFalse(
            row["card"],
            "an unreadable page read as 'no page', carding an unverifiable manager",
        )

    def test_a_goal_under_a_heading_subsection_is_still_declared(self):
        """A topic groups goals under `### Lever …` sub-headings; those are inside `## Goals`.

        Measured 2026-11-25: `23 Topics/Development Pipeline Throughput.md` lists 54 goals
        under four `###` levers, and the old any-heading rule saw only the 6 intro lines and
        declared none of them — so the merged ownership resolver answered `no-declaring-topic`
        for a goal the topic plainly declares.
        """
        text = "## Goals\n\n- [[Intro Goal]]\n\n### Lever A\n\n- [[Nested Goal]] — x\n"
        self.assertTrue(cm.declares(text, "Intro Goal"))
        self.assertTrue(cm.declares(text, "Nested Goal"))

    def test_a_goal_after_the_goals_section_is_not_declared(self):
        """A level-2 heading still ends the section; only `###` subsections stay inside."""
        text = "## Goals\n\n- [[Intro Goal]]\n\n## Priority\n\n- [[Later Goal]]\n"
        self.assertTrue(cm.declares(text, "Intro Goal"))
        self.assertFalse(cm.declares(text, "Later Goal"))

    def test_a_fleet_subject_never_cards(self):
        cm.cadence_state = lambda n, b: "STALE"
        cm.session_state = lambda s: "LIVE"
        self.assertFalse(cm.evaluate(self.vault, "fleet", "fleet-manager")["card"])


if __name__ == "__main__":
    unittest.main()
