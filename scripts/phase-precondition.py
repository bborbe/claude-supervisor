#!/usr/bin/env python3
"""The phase precondition's verdict for ONE subject page — `arm`, `run-gate` or `refuse`.

`docs/subject-resolution.md` § The phase precondition is the rule; this script is its
decision, so the four places that apply it (`commands/goal-loop.md` 5b,
`commands/topic-loop.md` 4b, `commands/steps/goal-resolve.md`,
`commands/steps/topic-resolve.md` 4c) read one verdict instead of re-deriving it in prose.

  arm       the page reads `phase: execution` — arm the loop.
  run-gate  the page is OPERATOR-FLAGGED (`flag_provenance.flag_admits`) and reads
            `phase: todo` or `phase: planning` — the flag is the operator's approval
            (ruling 2026-11-15), so the manager runs the level's gate itself
            (`/vault-cli:execute-goal` / `execute-topic`) and re-reads this verdict.
  refuse    anything else — an unflagged, agent-flagged or unattributed subject below
            `execution`, an absent `phase:`, a terminal phase, or an unreadable page.
            The loop refuses, names the gate, and stands down, exactly as before.

⚠️ An absent `phase:` is a refusal even for a flagged subject: the gate itself refuses an
unentered page, so running it would only print its own refusal one hop later.

Output: one line, `verdict=<arm|run-gate|refuse> phase=<value|none> gate=<command>`.
Exit 0 on every verdict (the verdict is on stdout); exit 2 on a usage error.
"""
import argparse
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from flag_provenance import flag_admits, scalar  # noqa: E402

GATES = {"goal": "/vault-cli:execute-goal", "topic": "/vault-cli:execute-topic"}

#: The phases an operator flag lifts. `todo` is the approval inbox the flag already
#: approved; `planning` is the state the gate's hard checks decide.
GATEABLE_PHASES = ("todo", "planning")


def frontmatter(text):
    """The first `---` block, CR stripped off every line first — None when absent."""
    lines = [line.rstrip("\r") for line in text.split("\n")]
    if not lines or lines[0].strip() != "---":
        return None
    for index in range(1, len(lines)):
        if lines[index].strip() == "---":
            return "\n".join(lines[1:index])
    return None


def verdict(block, branch):
    """(verdict, phase) for one frontmatter block on BRANCH (`goal` | `topic`)."""
    if block is None:
        return "refuse", None
    phase = (scalar(block, "phase") or "").strip().lower() or None
    if phase == "execution":
        return "arm", phase
    if phase in GATEABLE_PHASES and flag_admits(block, branch):
        return "run-gate", phase
    return "refuse", phase


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--page", required=True, help="the subject page § The page test found")
    parser.add_argument("--branch", required=True, choices=sorted(GATES))
    args = parser.parse_args(argv)
    try:
        with open(args.page, encoding="utf-8") as handle:
            block = frontmatter(handle.read())
    except OSError:
        block = None
    result, phase = verdict(block, args.branch)
    print("verdict=%s phase=%s gate=%s" % (result, phase or "none", GATES[args.branch]))
    return 0


if __name__ == "__main__":
    sys.exit(main())
