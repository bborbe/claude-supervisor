#!/usr/bin/env python3
"""Capture the parity fixture for `closer-gate-lint` from the Python before the Go port.

Usage: python3 -I testdata/cmdhelpers/capture_closer_gate_lint.py <checkout>/scripts <out-dir>

The oracle is `scripts/closer-gate-lint.py` at the revision that still carries it.
The Go port (`pkg/closergatelint`) is asserted against this file; it is never
regenerated from the Go's own output.
"""

import importlib.util
import json
import os
import sys
import tempfile

FIELDS = ("decision", "reason", "verb", "matched", "closer", "ends", "class", "phrase")
PANELESS = {"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}
# Built rather than written as a literal home path: the paneless slash-command
# check must not treat a home-relative `exit` as a harness slash command.
HOME_EXIT = "~" + os.sep + "exit"


def load(scripts_dir):
    path = os.path.join(scripts_dir, "closer-gate-lint.py")
    spec = importlib.util.spec_from_file_location("closer_gate_lint", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def summary(code, text, record):
    return {
        "exit": code,
        "stderr": text,
        "record": {key: record.get(key) for key in FIELDS},
    }


def write_transcript(directory, name, text, prefix):
    path = os.path.join(directory, name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(json.dumps({
            "type": "assistant",
            "timestamp": "2026-11-05T20:00:00Z",
            "message": {"role": "assistant", "content": [
                {"type": "text", "text": prefix + "👤 You: " + text}]},
        }) + "\n")
    return path


def probe_for(spec):
    """A deterministic store probe: True, False, or None ("cannot tell")."""
    value = None if spec is None else spec is True

    def probe(_item_id, _environ):
        return value

    return probe


def capture_fixtures(module, scripts_dir, workdir):
    fixtures_dir = os.path.join(scripts_dir, "tests", "fixtures", "closer-gate-lint")
    rows = []
    for name in sorted(os.listdir(fixtures_dir)):
        if not name.endswith(".jsonl"):
            continue
        for env_name, env in (("", {}), ("paneless", PANELESS)):
            payload = {
                "transcript_path": os.path.join(fixtures_dir, name),
                "stop_hook_active": False,
                "session_id": "test-session",
            }
            code, text, record = module.evaluate(
                payload, environ=env, card_probe=lambda _item, _environ: None)
            default = module.evaluate(payload, environ=env)
            if (code, text, record.get("reason")) != (default[0], default[1], default[2].get("reason")):
                raise SystemExit(f"card probe changed fixture {name}: {code} vs {default[0]}")
            rows.append({"fixture": name, "env": env_name, **summary(code, text, record)})
    return rows


CASES = [
    {"name": "allow-listed github-pr-watch",
     "text": "approve: reply `watch` — I run /github-pr-watch on bborbe/x#1"},
    {"name": "allow-listed prose local review",
     "text": "review: draft PR bborbe/trading#380 — reply `go` and I run the local review"},
    {"name": "allow-listed gh pr merge",
     "text": "approve: merge bborbe/claude-supervisor#1 — reply `merge` and I run gh pr merge 1 --merge"},
    {"name": "gh pr merge admin stays gated",
     "text": "approve: merge with gh pr merge 1 --merge --admin"},
    {"name": "kill switch",
     "text": "approve: reply `watch` — I run /github-pr-watch on bborbe/x#1",
     "env": {"SUPERVISOR_CLOSER_GATE_LINT": "off"}},
    {"name": "manager-owned pick",
     "text": 'pick — 1. Flag "pr-review Claims Fail" so I can open it (recommended) · '
             '2. leave it'},
    {"name": "conformant pick",
     "text": "pick — 1. keep the session open (recommended) · 2. leave it unchanged"},
    {"name": "only first recommended marker is judged",
     "text": "pick — 1. keep the session open (recommended) · 2. Open the row"},
    {"name": "pick any manager-owned recommended",
     "text": "pick any — 1. Resume the row (recommended — it is approved) · 2. nothing — close"},
    {"name": "pick part not numbered fails open",
     "text": "pick — 1. Open the row (recommended) · leave it"},
    {"name": "pick single option fails open",
     "text": "pick — 1. Open the row (recommended)"},
    {"name": "approve not a pick",
     "text": "approve: Open the row — reply go"},
    {"name": "truncated card handle under review",
     "text": "review: dismiss card `7e55adaf` — reply `ok`"},
    {"name": "truncated card handle under you run",
     "text": "you run: python3 attention-ask.py poll 7e55adaf"},
    {"name": "full store id passes",
     "text": "review: card " + "7e55adaf" * 4 + " — reply `seen`",
     "card_probe": True},
    {"name": "full store id absent",
     "text": "review: card " + "7e55adaf" * 4 + " — reply `seen`",
     "card_probe": False},
    {"name": "unaskable store never blocks",
     "text": "review: card " + "7e55adaf" * 4 + " — reply `seen`",
     "card_probe": None},
    {"name": "blocked closer naming no owner",
     "text": "nothing",
     "prefix": "🔴 BLOCKED · nothing running · needs intervention\n"},
    {"name": "blocked closer naming a card owner",
     "text": "approve: reply `go` — card " + "7e55adaf" * 4,
     "prefix": "🔴 BLOCKED · nothing running · needs intervention\n",
     "card_probe": True},
    {"name": "blocked closer naming a manager owner",
     "text": "you run: wait on the manager to re-arm the loop",
     "prefix": "🔴 BLOCKED · nothing running · needs intervention\n"},
    {"name": "pane-only ask in a tab",
     "text": "you run: switch this tab to accept edits (Shift+Tab), then reply go"},
    {"name": "pane-only ask paneless",
     "text": "you run: switch this tab to accept edits (Shift+Tab), then reply go",
     "env": PANELESS},
    {"name": "card routed ask mentioning shift tab paneless",
     "text": "review: card 0123456789abcdef0123456789abcdef — the merge, posted via "
             "approve-run.py (Shift+Tab unavailable here)",
     "env": PANELESS,
     "card_probe": True},
    {"name": "reload phrase paneless",
     "text": "review: reply `go` — then type /reload-plugins in this tab",
     "env": PANELESS},
    {"name": "path containing slash command paneless",
     "text": "review: see /exit-codes.md and " + HOME_EXIT + " and ./rename-notes.md — reply `ok`",
     "env": PANELESS},
    {"name": "paneless pick shift tab",
     "text": "pick — 1. press Shift+Tab to accept edits (recommended) · 2. leave it",
     "env": PANELESS},
    {"name": "paneless prose mention only",
     "text": "nothing — Shift+Tab is mentioned in prose only",
     "env": PANELESS},
    {"name": "paneless unicode entrypoint is a tab",
     "text": "you run: switch this tab to accept edits (Shift+Tab), then reply go",
     "env": {"CLAUDE_CODE_ENTRYPOINT": "SDK-CLI "}},
]

SEQUENCES = [
    {"name": "paneless shift-tab retry bound",
     "text": "you run: switch this tab to accept edits (Shift+Tab), then reply go",
     "env": PANELESS},
    {"name": "allow-listed retry bound",
     "text": "approve: reply `watch` — I run /github-pr-watch on bborbe/x#1",
     "env": {}},
]


def capture_cases(module, workdir):
    rows = []
    for index, case in enumerate(CASES):
        path = write_transcript(
            workdir, f"case-{index}.jsonl", case["text"], case.get("prefix", "done\n"))
        payload = {
            "transcript_path": path,
            "stop_hook_active": False,
            "session_id": "test-session",
        }
        code, text, record = module.evaluate(
            payload, environ=case.get("env", {}), card_probe=probe_for(case.get("card_probe")))
        rows.append({"name": case["name"], "text": case["text"],
                     "prefix": case.get("prefix", "done\n"), "env": case.get("env", {}),
                     "card_probe": case.get("card_probe"), **summary(code, text, record)})
    return rows


def capture_sequences(module, workdir):
    rows = []
    for index, case in enumerate(SEQUENCES):
        path = write_transcript(
            workdir, f"seq-{index}.jsonl", case["text"], case.get("prefix", "done\n"))
        state = os.path.join(workdir, f"seq-state-{index}")
        env = dict(case.get("env", {}), SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR=state)
        steps = []
        for active in (False, True, True):
            payload = {
                "transcript_path": path,
                "stop_hook_active": active,
                "session_id": "test-session",
            }
            code, text, record = module.evaluate(payload, environ=env)
            module.write_record(record, directory=state)
            steps.append({"stop_hook_active": active, **summary(code, text, record)})
        rows.append({"name": case["name"], "text": case["text"],
                     "prefix": case.get("prefix", "done\n"), "env": case.get("env", {}),
                     "steps": steps})
    return rows


def main(argv):
    if len(argv) != 3:
        sys.stderr.write("usage: capture_closer_gate_lint.py <checkout>/scripts <out-dir>\n")
        return 2
    scripts_dir, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    os.makedirs(outdir, exist_ok=True)
    module = load(scripts_dir)
    with tempfile.TemporaryDirectory() as workdir:
        payload = {
            "fixtures": capture_fixtures(module, scripts_dir, workdir),
            "cases": capture_cases(module, workdir),
            "sequences": capture_sequences(module, workdir),
        }
    with open(os.path.join(outdir, "closer_gate_lint.json"), "w", encoding="utf-8") as handle:
        json.dump(payload, handle, indent=2, sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
