"""Both closer readers agree on the dialect set — the drift guard.

There are two of them, and they answer one question from two channels:

* `drive-unverifiable.py` reads a **pane** and returns the closer *line*. Its empty string
  is what prints `pane <N> renders no closer line` and posts an escalation card.
* `who-needs-me.py` reads a **transcript** and returns a *class*. Its `none` is what the
  digest renders as `CLOSERS class=none`.

`docs/closer-classes.md` already documents one duplicated mapping (class -> verdict) and
pins it with `test_closer_verdict.py`, because two copies of one rule drift. This is the
same guard for the *dialect set*: a shape recognised by one reader and not the other is
exactly the defect that reported a healthy session as silent for three consecutive rounds
(measured 2026-11-22, session `da114b4b`; again 2026-11-23 and 2026-12-08).

Each fixture below is asserted on BOTH readers, so adding a dialect to one and forgetting
the other fails here rather than in the fleet.
"""
import importlib.util
import json
import os
import pathlib
import tempfile
import unittest

SCRIPTS = pathlib.Path(__file__).resolve().parent.parent


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


drive_unverifiable = _load("drive_unverifiable_dialects", "drive-unverifiable.py")
wnm = _load("who_needs_me_dialects", "who-needs-me.py")

#: The condensed closer a goal manager renders — state inline in the `📌` line, no
#: `👤 You:` line anywhere. Pane 19 / session `da114b4b`, 2026-11-22.
CONDENSED = (
    "🎯 Goal: Trading Services Move One by One to Their Own Repos — 8/8 SC · 4/4 DoD\n"
    "📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · 19 parks answered · "
    "2 PRs open, 0 merged · ⏰ Ends: either PR's reviewDecision turning APPROVED or a "
    "task file's Status: leaving in_progress\n"
    "✻ Brewed for 7s · done 8:55 PM\n"
    "❯\n"
)

#: The four-label resume block `/vault-cli:post-compact` emits — frozen schema
#: (`commands/post-compact.md`), and no `👤 You:` line by contract. Pane 18, 2026-12-08.
RESUME = (
    "Next action: Drive the AI Character Studio topic's 5 open boxes\n"
    "Live background: nothing running\n"
    "Un-pushed / uncommitted: none\n"
    "Open decision: approve the topic-spawn for Trading Strategy Factory\n"
    "✻ Worked for 49s · done 9:42 AM\n"
    "❯\n"
)

#: A clock-bound wait declared on its own line. Pane 137, 2026-11-23.
ENDS_ONLY = (
    "⏰ Ends: topic-spawn.py --topic \"Trading Strategy Factory\" --topic-open --print "
    "returning open-ok (fleet loop, 15m)\n"
    "❯\n"
)

#: A session with no closer at all — the case both readers must keep reporting as absent.
ABSENT = "✻ Worked for 49s · done 9:42 AM\n⏵⏵ auto mode on\n❯\n"


class DialectAgreement(unittest.TestCase):
    """One fixture, two readers, both must see the closer (or both must not)."""

    def transcript(self, text):
        """A one-block transcript the `who-needs-me.py` reader can consume.

        The session id is unique per call: `recent_assistant_texts()` memoises on it, and
        a shared id would hand every case the first fixture's blocks.
        """
        fd, path = tempfile.mkstemp(prefix="closer-dialects-", suffix=".jsonl")
        os.close(fd)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(json.dumps({
                "type": "assistant",
                "message": {"content": [{"type": "text", "text": text}]},
            }) + "\n")
        self.addCleanup(os.unlink, path)
        return {"session_id": "dialects-%s" % os.path.basename(path), "transcript": path}

    def assert_both_read_it(self, pane, expected_class):
        self.assertNotEqual(
            drive_unverifiable.last_closer(pane), "",
            "the pane reader found no closer in a shape the transcript reader classes %r"
            % expected_class,
        )
        self.assertEqual(wnm.closer_class(self.transcript(pane)), expected_class)

    def test_the_condensed_closer_is_read_by_both(self):
        self.assert_both_read_it(CONDENSED, "parked-wait")

    def test_the_post_compact_resume_block_is_read_by_both(self):
        self.assert_both_read_it(RESUME, "ask")

    def test_a_standalone_ends_line_is_read_by_both(self):
        self.assert_both_read_it(ENDS_ONLY, "parked-wait")

    def test_an_absent_closer_is_absent_in_both(self):
        self.assertEqual(drive_unverifiable.last_closer(ABSENT), "")
        self.assertEqual(wnm.closer_class(self.transcript(ABSENT)), "none")

    def test_the_inline_declaration_is_extracted_from_the_condensed_line(self):
        """The `⏰ Ends:` sits mid-line in the `📌` anchor, and the declaration is the ask.

        Returning the whole line would also satisfy "found the closer", so the extraction
        is asserted separately: it is the value a reader re-probes, and a bare `📌` marker
        added to the tuple would not produce it.
        """
        line = drive_unverifiable.last_closer(CONDENSED)
        self.assertEqual(
            wnm._declared_wait().ends_text(line),
            "either PR's reviewDecision turning APPROVED or a task file's Status: "
            "leaving in_progress",
        )

    def test_the_pane_reader_reports_the_same_dialects_as_the_class_reader(self):
        """Neither reader recognises a shape the other misses.

        This is the drift assertion proper: it fails the moment a dialect is added to one
        side only, which is how the prefix-only read survived three live instances.
        """
        for pane in (CONDENSED, RESUME, ENDS_ONLY):
            with self.subTest(pane=pane.splitlines()[0][:40]):
                self.assertNotEqual(drive_unverifiable.last_closer(pane), "")
                self.assertNotEqual(wnm.closer_class(self.transcript(pane)), "none")


if __name__ == "__main__":
    unittest.main()
