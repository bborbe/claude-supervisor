#!/usr/bin/env python3
"""Capture the parity fixture for `incident-ledger` from the PYTHON, before deletion.

Each case seeds a temp root (ledger, optional drive ledger, transcripts), runs
`scripts/incident-ledger.py`, and records the seeded files, env, argv, stdout, stderr
and exit. Timestamps that come from the wall clock (`now()`) are normalised to <TS>.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch27.py

Writes testdata/cmdhelpers/incident_ledger.json. Never regenerated from the Go.
"""
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "incident-ledger.py"
OUT = REPO / "testdata" / "cmdhelpers" / "incident_ledger.json"
TS = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z")


def ledger(*incidents):
    return json.dumps({"version": 1, "incidents": list(incidents)})


def incident(dedup_key, session="sid", kind="question", outcome="pending", **extra):
    row = {
        "dedup_key": dedup_key,
        "session_id": session,
        "kind": kind,
        "owner": "mgr",
        "opened_at": "2026-01-01T00:00:00Z",
        "deadline": "2026-01-01T00:15:00Z",
        "outcome": outcome,
        "closed_at": None,
        "detected_by": "card:item-1",
        "escalated_by": None,
        "card_id": "",
        "resume_evidence": None,
    }
    row.update(extra)
    return row


class World:
    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self._tmp.name)
        self.files = {}
        self.env = {"SUPERVISOR_INCIDENTS_LEDGER": "<ROOT>/ledger.json"}
        self.argv = []

    def file(self, rel, content):
        self.files[rel] = content

    def run(self):
        for rel, content in self.files.items():
            path = self.root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content.replace("<ROOT>", str(self.root)), encoding="utf-8")
        env = dict(os.environ)
        for key in ("SUPERVISOR_INCIDENTS_LEDGER", "SUPERVISOR_DRIVE_LEDGER", "CLAUDE_CODE_SESSION_ID",
                    "CLAUDE_SESSION_ID", "SUPERVISOR_INCIDENT_DEADLINE_SECONDS",
                    "SUPERVISOR_INCIDENT_STALL_ROUNDS", "SUPERVISOR_INCIDENT_STALL_BUDGET"):
            env.pop(key, None)
        env["HOME"] = str(self.root)
        for key, value in self.env.items():
            env[key] = value.replace("<ROOT>", str(self.root))
        argv = [a.replace("<ROOT>", str(self.root)) for a in self.argv]
        proc = subprocess.run([sys.executable, str(SCRIPT)] + argv, capture_output=True, text=True,
                              check=False, cwd=str(REPO), env=env)
        root_texts = sorted({str(self.root), os.path.realpath(str(self.root))}, key=len, reverse=True)
        stdout, stderr = proc.stdout, proc.stderr
        for text in root_texts:
            stdout = stdout.replace(text, "<ROOT>")
            stderr = stderr.replace(text, "<ROOT>")
        stdout = TS.sub("<TS>", stdout)
        stderr = TS.sub("<TS>", stderr)
        return stdout, stderr, proc.returncode


def make_case(name, build, held_out=False):
    w = World()
    try:
        build(w)
        stdout, stderr, exit_code = w.run()
        return {
            "name": name, "held_out": held_out, "argv": w.argv, "env": w.env,
            "files": w.files, "stdout": stdout, "stderr": stderr, "exit": exit_code,
        }
    finally:
        w._tmp.cleanup()


def main():
    cases = []

    def one(name, build, held_out=False):
        cases.append(make_case(name, build, held_out))

    def open_case(w):
        w.argv = ["open", "--session", "sid", "--kind", "question", "--owner", "mgr", "--detected-by", "card:item-1"]
    one("open records a new incident", open_case)

    def open_twice(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["open", "--session", "sid", "--kind", "question", "--owner", "mgr"]
    one("open is idempotent for an open incident", open_twice)

    def open_deadline(w):
        w.argv = ["open", "--session", "sid", "--kind", "stall", "--owner", "mgr",
                  "--detected-by", "drive:stalled@r1", "--deadline-seconds", "60"]
    one("open honours --deadline-seconds", open_deadline)

    def open_bad_kind(w):
        w.argv = ["open", "--session", "sid", "--kind", "nope", "--owner", "mgr"]
    one("open refuses an unknown kind", open_bad_kind)

    def answer_case(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["answer", "--session", "sid", "--kind", "question", "--by", "operator", "--by-session", "s-9"]
    one("answer stamps the answer class", answer_case)

    def answer_none(w):
        w.argv = ["answer", "--session", "sid", "--kind", "question", "--by", "manager"]
    one("answer with no open incident is a no-op", answer_none)

    def close_no_evidence(w):
        w.argv = ["close", "--session", "sid", "--kind", "question"]
    one("close refuses without resume evidence", close_no_evidence)

    def close_blank_evidence(w):
        w.argv = ["close", "--session", "sid", "--kind", "question", "--resume-evidence", "   "]
    one("close refuses blank resume evidence", close_blank_evidence)

    def close_timed_out(w):
        w.argv = ["close", "--session", "sid", "--kind", "question", "--outcome", "timed-out",
                  "--resume-evidence", "tool call"]
    one("close refuses timed-out", close_timed_out)

    def close_skipped(w):
        w.argv = ["close", "--session", "sid", "--kind", "question", "--outcome", "skipped-gone",
                  "--resume-evidence", "tool call"]
    one("close refuses skipped-gone", close_skipped)

    def close_no_answer(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["close", "--session", "sid", "--kind", "question", "--outcome", "manager",
                  "--resume-evidence", "tool call"]
    one("close refuses a manager close without an answer", close_no_answer)

    def close_after_answer(w):
        w.file("ledger.json", ledger(incident("incident:sid:question", answered_at="2026-01-01T00:05:00Z",
                                              answered_by="operator", answered_by_session="s-9")))
        w.argv = ["close", "--session", "sid", "--kind", "question", "--resume-evidence", "tool call: Read"]
    one("close after answer records the outcome", close_after_answer)

    def close_self_cleared(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["close", "--session", "sid", "--kind", "question", "--outcome", "self-cleared",
                  "--resume-evidence", "tool call: Read"]
    one("close self-cleared needs no answer", close_self_cleared)

    def escalate_nothing(w):
        w.file("ledger.json", ledger(incident("incident:sid:question", deadline="2999-01-01T00:00:00Z")))
        w.argv = ["escalate", "--round-id", "r1"]
    one("escalate with nothing due prints a line", escalate_nothing)

    def escalate_due(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["escalate", "--round-id", "r1"]
    one("escalate stamps a due incident", escalate_due)

    def escalate_budget(w):
        w.file("ledger.json", ledger(incident("incident:s1:question"), incident("incident:s2:question", session="s2")))
        w.env["SUPERVISOR_INCIDENT_STALL_BUDGET"] = "1"
        w.argv = ["escalate", "--round-id", "r1"]
    one("escalate holds back past the budget", escalate_budget)

    def escalate_dry(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["escalate", "--round-id", "r1", "--dry-run"]
    one("escalate dry-run prints would escalate", escalate_dry)

    def share_empty(w):
        w.argv = ["share"]
    one("share on an empty ledger", share_empty)

    def share_mix(w):
        w.file("ledger.json", ledger(
            incident("incident:s1:question", outcome="manager"),
            incident("incident:s2:question", session="s2", outcome="operator"),
            incident("incident:s3:question", session="s3", outcome="skipped-gone"),
            incident("incident:s4:question", session="s4", outcome="pending"),
        ))
        w.argv = ["share"]
    one("share counts outcomes and excludes retired", share_mix, held_out=True)

    def share_days(w):
        w.file("ledger.json", ledger(incident("incident:old:question", opened_at="2020-01-01T00:00:00Z")))
        w.argv = ["share", "--days", "7"]
    one("share windows by days", share_days)

    def list_empty(w):
        w.argv = ["list"]
    one("list on an empty ledger", list_empty)

    def list_rows(w):
        w.file("ledger.json", ledger(
            incident("incident:s1:question", escalated_by="round:r1"),
            incident("incident:s2:stall", session="s2", kind="stall", outcome="timed-out"),
        ))
        w.argv = ["list"]
    one("list prints rows with escalation suffix", list_rows)

    def list_open(w):
        w.file("ledger.json", ledger(
            incident("incident:s1:question"),
            incident("incident:s2:question", session="s2", outcome="manager"),
        ))
        w.argv = ["list", "--open"]
    one("list --open filters terminal rows", list_open)

    def prune_old(w):
        w.file("ledger.json", ledger(
            incident("incident:old:question", outcome="manager", closed_at="2020-01-01T00:00:00Z"),
            incident("incident:new:question", session="s2", outcome="manager", closed_at="2999-01-01T00:00:00Z"),
        ))
        w.argv = ["prune", "--max-age-hours", "24"]
    one("prune drops old terminal incidents", prune_old)

    def resume_missing_root(w):
        w.argv = ["resume"]
    one("resume refuses without --projects-root", resume_missing_root)

    def resume_verified(w):
        w.file("ledger.json", ledger(incident(
            "incident:sid:question", answered_at="2026-01-01T00:05:00Z", answered_by="manager")))
        w.file("projects/proj/sid.jsonl", json.dumps({
            "type": "assistant", "timestamp": "2026-01-01T00:06:00Z",
            "message": {"content": [{"type": "tool_use", "name": "Read", "id": "t1", "input": {}}]}}) + "\n")
        w.argv = ["resume", "--projects-root", "<ROOT>/projects"]
    one("resume closes on a verified tool call", resume_verified)

    def resume_dry(w):
        w.file("ledger.json", ledger(incident(
            "incident:sid:question", answered_at="2026-01-01T00:05:00Z", answered_by="manager")))
        w.file("projects/proj/sid.jsonl", json.dumps({
            "type": "assistant", "timestamp": "2026-01-01T00:06:00Z",
            "message": {"content": [{"type": "tool_use", "name": "Read", "id": "t1", "input": {}}]}}) + "\n")
        w.argv = ["resume", "--projects-root", "<ROOT>/projects", "--dry-run"]
    one("resume dry-run prints would close", resume_dry)

    def resume_none(w):
        w.file("ledger.json", ledger(incident("incident:sid:question")))
        w.argv = ["resume", "--projects-root", "<ROOT>/projects"]
    one("resume with no answered incidents", resume_none)

    def stall_empty(w):
        w.file("drive.json", json.dumps({"round": "r1", "entries": []}))
        w.argv = ["stall", "--drive-ledger", "<ROOT>/drive.json", "--round-id", "r1"]
    one("stall with no stalled sessions", stall_empty)

    def unknown_sub(w):
        w.argv = ["nope"]
    one("unknown subcommand is a usage error", unknown_sub)

    def missing_required(w):
        w.argv = ["open", "--session", "sid"]
    one("missing required flags is a usage error", missing_required)

    lines = ",\n".join(json.dumps(one_case, ensure_ascii=False) for one_case in cases)
    OUT.write_text("[\n" + lines + "\n]\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
