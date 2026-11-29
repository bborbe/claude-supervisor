"""changelog-fold.py: fragments never conflict, and the fold reproduces the old block.

SC1 — two branches, each adding its own fragment, merge in either order with no
conflict marker. That is the whole point of the change: the shared `## Unreleased`
block made every merge re-conflict every open PR.

SC2 — the assembled section is byte-identical to what the single-block convention
would have produced for the same change set. The expectation is a fixture standing
in for a released section, never something the fold itself wrote.
"""
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent.parent / "changelog-fold.py"
PREAMBLE = "# Changelog\n\nPlease choose versions by Semantic Versioning.\n\n"
RELEASED = PREAMBLE + "## v1.0.0\n\n- feat: shipped\n"


def run(root, *args):
    return subprocess.run([sys.executable, str(SCRIPT), "--root", str(root), *args],
                          capture_output=True, text=True)


class FoldTest(unittest.TestCase):
    def setUp(self):
        self.dir = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        (self.dir / "changelog.d").mkdir()
        (self.dir / "CHANGELOG.md").write_text(RELEASED)

    def fragment(self, name, text):
        (self.dir / "changelog.d" / name).write_text(text)

    def test_assembly_order_is_filename_sort(self):
        self.fragment("b-second.md", "- fix: second\n")
        self.fragment("a-first.md", "- feat: first\n")
        out = run(self.dir).stdout
        self.assertEqual(out.splitlines(), ["- feat: first", "- fix: second"])

    def test_fold_creates_unreleased_above_released_heading(self):
        self.fragment("a.md", "- feat: new thing\n")
        self.assertEqual(run(self.dir, "--write").returncode, 0)
        text = (self.dir / "CHANGELOG.md").read_text()
        self.assertEqual(
            text,
            PREAMBLE + "## Unreleased\n\n- feat: new thing\n\n## v1.0.0\n\n- feat: shipped\n")

    def test_fold_appends_to_existing_unreleased(self):
        (self.dir / "CHANGELOG.md").write_text(
            PREAMBLE + "## Unreleased\n\n- fix: in flight\n\n## v1.0.0\n\n- feat: shipped\n")
        self.fragment("a.md", "- feat: another\n")
        run(self.dir, "--write")
        text = (self.dir / "CHANGELOG.md").read_text()
        self.assertIn("- fix: in flight\n- feat: another\n", text)
        self.assertEqual(text.count("## Unreleased"), 1)

    def test_fold_consumes_the_fragments(self):
        self.fragment("a.md", "- feat: one\n")
        run(self.dir, "--write")
        self.assertEqual(list((self.dir / "changelog.d").glob("*.md")), [])

    def test_readme_is_not_a_fragment(self):
        self.fragment("README.md", "# how to write a fragment\n")
        self.assertEqual(run(self.dir, "--check").returncode, 0)

    def test_check_fails_while_a_fragment_is_pending(self):
        self.fragment("a.md", "- feat: pending\n")
        result = run(self.dir, "--check")
        self.assertEqual(result.returncode, 1)
        self.assertIn("pending a fold", result.stderr)

    def test_unprefixed_entry_is_rejected(self):
        self.fragment("a.md", "- no prefix here\n")
        result = run(self.dir, "--write")
        self.assertEqual(result.returncode, 1)
        self.assertIn("conventional prefix", result.stderr)
        self.assertTrue((self.dir / "changelog.d" / "a.md").exists())


class TwoBranchNoConflictTest(unittest.TestCase):
    """SC1: merge two branches that each add their own fragment, in both orders."""

    def setUp(self):
        self.dir = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        self.git("init", "-q", "-b", "master")
        self.git("config", "user.email", "test@example.com")
        self.git("config", "user.name", "test")
        (self.dir / "CHANGELOG.md").write_text(RELEASED)
        (self.dir / "changelog.d").mkdir()
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "base")
        self.base = self.git("rev-parse", "HEAD").stdout.strip()

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.dir, capture_output=True,
                              text=True, check=True)

    def branch_adding(self, name, fragment, bullet):
        self.git("checkout", "-q", "-b", name, "master")
        # git removes the now-empty untracked changelog.d/ on checkout, so recreate it.
        (self.dir / "changelog.d").mkdir(exist_ok=True)
        (self.dir / "changelog.d" / fragment).write_text(bullet)
        self.git("add", "-A")
        self.git("commit", "-q", "-m", f"{name}: add fragment")
        self.git("checkout", "-q", "master")

    def assert_merges_clean(self, first, second):
        # SC1: neither branch may touch CHANGELOG.md — that is the property that
        # removes the collision, and an empty fragment file would otherwise merge
        # clean without exercising it.
        for br in (first, second):
            touched = subprocess.run(
                ["git", "diff", "--name-only", self.base, br, "--", "CHANGELOG.md"],
                cwd=self.dir, capture_output=True, text=True)
            self.assertEqual(touched.stdout, "", f"{br} modified CHANGELOG.md")
        self.git("merge", "--no-ff", "-q", "-m", f"merge {first}", first)
        result = self.git("merge", "--no-ff", "-m", f"merge {second}", second)
        self.assertNotIn("CONFLICT", result.stdout)
        self.assertIn("Merge made by", result.stdout)
        tracked = subprocess.run(
            ["git", "grep", "-n", "^<<<<<<<"], cwd=self.dir, capture_output=True, text=True)
        self.assertEqual(tracked.stdout, "")
        self.assertEqual(
            sorted(p.name for p in (self.dir / "changelog.d").glob("*.md")),
            sorted(["a-one.md", "b-two.md"]))
        after = subprocess.run(
            ["git", "diff", "--name-only", self.base, "HEAD", "--", "CHANGELOG.md"],
            cwd=self.dir, capture_output=True, text=True)
        self.assertEqual(after.stdout, "", "the merge touched CHANGELOG.md")

    def test_merge_order_a_then_b(self):
        self.branch_adding("feat-a", "a-one.md", "- feat: one\n")
        self.branch_adding("feat-b", "b-two.md", "- fix: two\n")
        self.assert_merges_clean("feat-a", "feat-b")

    def test_merge_order_b_then_a(self):
        self.branch_adding("feat-a", "a-one.md", "- feat: one\n")
        self.branch_adding("feat-b", "b-two.md", "- fix: two\n")
        self.assert_merges_clean("feat-b", "feat-a")


if __name__ == "__main__":
    unittest.main()
