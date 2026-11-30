"""check-topic-goal-row-legend.py: the goal-row legend must stay `status`-keyed.

The defect this guards against was measured twice in one day. First in production: the legend
keyed `⌛` on `phase: todo`, `🔄` on the topic manager being live and `🚀` on it *not* being
live, so inside a topic round — where the manager is live every time it runs — `🚀` was
unreachable and every non-terminal goal read `🔄`. Then in this guard's own first version: the
`⌛`-absence rule read `if "⌛" in bullets`, and because the bullet key is the WHOLE backticked
label (`⌛ waiting-approval`), that membership test was always False and guarded nothing.

That second one is why `test_clock_bucket_fails` exists and is the load-bearing case here. The
guard's negative control — run against the pre-change file — still failed, but it failed on the
`FORBIDDEN` loop, so the dead branch was invisible to exactly the evidence that was supposed to
prove the guard worked. A check that is only ever run against a tree that passes is
indistinguishable from a check that does nothing.

`test_missing_alias_fails` pins the second regression found in review: `status: todo` is a
documented legacy alias for `next`, 9 goal pages in the operator's vault carry it, and a legend
keyed only on `next` renders those blank.

The script takes an optional path argument, so these fixtures are plain files rather than the
temp-repo copies `test_check_goal_row_clause.py` needs — that guard scans the whole tree, this
one reads a single document.
"""
import pathlib
import subprocess
import sys
import tempfile
import unittest

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "check-topic-goal-row-legend.py"
REAL = REPO / "agents" / "topic-sweep-reader.md"

#: The legend as the fixed file carries it, in the shape the guard parses.
GOOD_BUCKETS = """
   - **`✅ done`** — `status: completed`. ` · aborted` suffix when `status: aborted`.
   - **`⏸️ blocked/hold`** — `status: hold`. ⚠️ **`status: backlog` renders NO glyph** per the
     render doc.
   - **`⚠️ problem`** — `status: in_progress`, `phase: execution`, and no `claude_session_id`.
   - **`🔄 progressing`** — `status: in_progress`, and not `⚠️ problem` above.
   - **`🚀 ready-to-start`** — `status: next`, **or its legacy alias `status: todo`**. ⚠️ **A
     `next` goal renders `🚀` whatever its `phase`.**
"""

HEAD = "3. **Classify each goal row.** One cell per goal, keyed on `status`.\n\n"
TAIL = "\n4. **Count the goals.** The topic tier has no per-goal slot.\n"


def render(buckets: str = GOOD_BUCKETS) -> str:
    return HEAD + buckets + TAIL


class Base(unittest.TestCase):
    def run_guard(self, text: str) -> subprocess.CompletedProcess:
        with tempfile.NamedTemporaryFile("w", suffix=".md", delete=False, encoding="utf-8") as f:
            f.write(text)
            path = f.name
        self.addCleanup(pathlib.Path(path).unlink)
        return subprocess.run(
            [sys.executable, str(SCRIPT), path], capture_output=True, text=True
        )

    def assertFails(self, text: str, needle: str) -> None:
        r = self.run_guard(text)
        self.assertEqual(r.returncode, 1, f"expected failure, got {r.returncode}: {r.stdout}{r.stderr}")
        self.assertIn(needle, r.stderr)


class TestPassing(Base):
    def test_the_repo_legend_passes(self):
        r = subprocess.run([sys.executable, str(SCRIPT)], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("status-keyed", r.stdout)

    def test_the_fixture_shape_passes(self):
        r = self.run_guard(render())
        self.assertEqual(r.returncode, 0, r.stderr)


class TestRetractedKeys(Base):
    def test_clock_bucket_fails(self):
        # The dead-branch regression: the bullet key is the whole label, so a membership test
        # on the glyph alone never fires. This case is what proves the branch is reachable.
        bad = render(GOOD_BUCKETS + "   - **`⌛ waiting-approval`** — `phase: todo`.\n")
        self.assertFails(render(GOOD_BUCKETS.replace("`status: next`", "`phase` `planning`")), "does not name its key")
        self.assertFails(bad, "`⌛` is a bucket again")

    def test_liveness_predicate_fails(self):
        for phrase in ("the topic manager is live", "is not live", "LIVE"):
            with self.subTest(phrase=phrase):
                bad = GOOD_BUCKETS.replace(
                    "`status: in_progress`, and not `⚠️ problem` above.",
                    f"`status: in_progress` and {phrase}.",
                )
                self.assertFails(render(bad), "carries the retracted key")

    def test_phase_todo_as_a_key_fails(self):
        bad = GOOD_BUCKETS.replace("`status: next`, **or its legacy alias `status: todo`**", "`phase: todo`")
        self.assertFails(render(bad), "does not name its key")

    def test_missing_alias_fails(self):
        # `status: todo` is a documented legacy alias for `next`; 9 goal pages carry it.
        bad = GOOD_BUCKETS.replace(", **or its legacy alias `status: todo`**", "")
        self.assertFails(render(bad), "legacy alias")


class TestRequiredStatements(Base):
    def test_backlog_no_glyph_is_required(self):
        bad = GOOD_BUCKETS.replace("renders NO glyph", "renders a glyph")
        self.assertFails(render(bad), "backlog")

    def test_a_missing_bucket_fails(self):
        bad = GOOD_BUCKETS.replace("   - **`🔄 progressing`**", "   - removed")
        self.assertFails(render(bad), "missing bucket")

    def test_an_unbounded_block_fails_loudly(self):
        r = self.run_guard(HEAD + GOOD_BUCKETS)  # no step 4
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("Count the goals", r.stderr)


if __name__ == "__main__":
    unittest.main()
