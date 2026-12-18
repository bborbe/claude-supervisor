#!/usr/bin/env python3
"""Capture the parity fixture for `fleet-legs` from the PYTHON, before deletion.

`fleet-legs` touches no external instrument — it edits a `LEGS` section inside a round's
`.digest` file — so every case is fully determined by the digest it is seeded with and the
argv it is run with. The fixture records the digest AFTER the run as well as the three
streams, because a write that silently did not land is the defect the script exists to
prevent and stdout alone cannot show it.

⚠️ The digest's mtime is preserved across a write (the attention-controller `fleet-digest-notify` tick ages a round by it), so
each case also records whether the mtime moved.

Usage: python3 testdata/cmdhelpers/capture_batch19.py > testdata/cmdhelpers/fleet_legs.json
"""
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "fleet-legs.py")

SEEDED = """fleet digest 2026-12-14T13:00Z

SESSIONS
  1 running

LEGS
  keep-alive: unactioned: 2 lapsed-managers
  keep-alive: not run — the round skipped it · topicless-goal-managers, dead-workers

NOTES
  nothing to report
"""

NO_SECTION = """fleet digest 2026-12-14T13:00Z

SESSIONS
  1 running

NOTES
  nothing to report
"""

COMPLETE = """fleet digest 2026-12-14T13:00Z

LEGS
  keep-alive: unactioned: 2 lapsed-managers
  keep-alive: unactioned: 0 topicless-goal-managers
  keep-alive: unactioned: 5 dead-workers (lower bound, scan incomplete)

NOTES
  done
"""

SEED_ONLY = """fleet digest 2026-12-14T13:00Z

LEGS
  keep-alive: not run — no reading recorded this round

NOTES
  done
"""

DUPLICATE = """fleet digest 2026-12-14T13:00Z

LEGS
  keep-alive: unactioned: 2 lapsed-managers
  keep-alive: unactioned: 3 lapsed-managers
  keep-alive: unactioned: 0 topicless-goal-managers
  keep-alive: unactioned: 5 dead-workers (lower bound, scan incomplete)

NOTES
  done
"""

GARBAGE = """fleet digest 2026-12-14T13:00Z

LEGS
  this line is not a reading

NOTES
  done
"""


def build_case(name, digest_text, argv, unreadable=False):
    root = tempfile.mkdtemp(prefix="fleet-legs-")
    digest = os.path.join(root, "round.digest")
    if unreadable:
        # A directory where a file is expected: every read fails with EISDIR.
        os.makedirs(digest)
    elif digest_text is not None:
        with io.open(digest, "w", encoding="utf-8") as handle:
            handle.write(digest_text)

    before_mtime = None
    if not unreadable and digest_text is not None:
        before_mtime = os.stat(digest).st_mtime

    proc = subprocess.run(
        [sys.executable, SCRIPT, "--digest", digest] + argv,
        capture_output=True, text=True,
    )

    after = None
    mtime_moved = None
    if not unreadable and os.path.isfile(digest):
        after = io.open(digest, encoding="utf-8").read().replace(root, "<ROOT>")
        mtime_moved = os.stat(digest).st_mtime != before_mtime

    case = {
        "name": name,
        "digest": digest_text,
        "argv": argv,
        "unreadable": unreadable,
        "stdout": proc.stdout.replace(root, "<ROOT>").replace(digest, "<DIGEST>"),
        "stderr": proc.stderr.replace(root, "<ROOT>").replace(digest, "<DIGEST>"),
        "exit": proc.returncode,
        "digest_after": after,
        "mtime_moved": mtime_moved,
    }
    shutil.rmtree(root, ignore_errors=True)
    return case


CASES = [
    build_case("count a lapsed-managers reading", SEEDED, ["--leg", "lapsed-managers", "--count", "7"]),
    build_case("a dead-workers floor", SEEDED, ["--leg", "dead-workers", "--count", "2", "--floor"]),
    build_case("a dead-workers exact count", SEEDED, ["--leg", "dead-workers", "--count", "2", "--exact"]),
    build_case("a bare dead-workers count is refused", SEEDED, ["--leg", "dead-workers", "--count", "2"]),
    build_case("a floor on another key is refused", SEEDED, ["--leg", "lapsed-managers", "--count", "1", "--floor"]),
    build_case("a count needs one key, not a leg", SEEDED, ["--leg", "keep-alive", "--count", "1"]),
    build_case("not-run records a reason", SEEDED, ["--leg", "keep-alive", "--not-run", "scan timed out"]),
    build_case("not-run refuses the key-list separator", SEEDED, ["--leg", "keep-alive", "--not-run", "a · b"]),
    build_case("not-run refuses an empty reason", SEEDED, ["--leg", "keep-alive", "--not-run", "   "]),
    build_case("an unknown leg is refused", SEEDED, ["--leg", "nope", "--count", "1"]),
    build_case("check passes a complete digest", COMPLETE, ["--check"]),
    build_case("check fails a digest with no LEGS section", NO_SECTION, ["--check"]),
    build_case("check fails the sweep's seed", SEED_ONLY, ["--check"]),
    build_case("check fails a duplicated key", DUPLICATE, ["--check"]),
    build_case("check fails an unparseable line", GARBAGE, ["--check"]),
    build_case("status OK", COMPLETE, ["--status"]),
    build_case("status INCOMPLETE with no section", NO_SECTION, ["--status"]),
    build_case("status UNKNOWN on an unreadable digest", None, ["--status"], unreadable=True),
    build_case("a count creates the section before NOTES", NO_SECTION, ["--leg", "lapsed-managers", "--count", "3"]),
    build_case("no verb is a usage error", SEEDED, []),
]

json.dump(CASES, sys.stdout, indent=2, ensure_ascii=False)
sys.stdout.write("\n")
