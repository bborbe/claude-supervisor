#!/usr/bin/env python3
"""Capture the `scripts/reap-idle-headless.py` registry/transcript parity fixture.

Run from the repo root with the script still present:

    python3 pkg/reapheadless/testdata/capture_reapheadless_registry.py

Writes `registry_golden.jsonl` and `registry_held_out.json` beside this script.
Each row names the function, the files the case seeds (in a temp directory) and
the Python's own answer. Timestamps are far past or far future so the Python's
`time.time()` clock cannot make a row flaky.
"""
import importlib.util
import json
import os
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "reap-idle-headless.py")

spec = importlib.util.spec_from_file_location("reap_idle_headless", SCRIPT)
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


def write_files(directory, files):
    os.makedirs(directory, exist_ok=True)
    for name, content in files:
        path = os.path.join(directory, name)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as handle:
            if isinstance(content, str):
                handle.write(content)
            else:
                json.dump(content, handle)


FIXED_NOW = 1797847200.0  # 2026-12-21T10:00:00Z


class _FrozenTime:
    @staticmethod
    def time():
        return FIXED_NOW


def candidate_case(name, files):
    original = m.time
    m.time = _FrozenTime
    try:
        with tempfile.TemporaryDirectory() as tmp:
            write_files(tmp, files)
            got = m.candidate_session_ids(tmp)
    finally:
        m.time = original
    return {"fn": "candidate_session_ids", "name": name,
            "input": {"files": files, "now": FIXED_NOW}, "got": got}


def registry_case(name, files, session_id):
    with tempfile.TemporaryDirectory() as tmp:
        write_files(tmp, files)
        got = [os.path.basename(path) for path, _ in m.registry_entries(session_id, tmp)]
    return {"fn": "registry_entries", "name": name,
            "input": {"files": files, "session_id": session_id}, "got": got}


def transcript_case(name, cwd, session_id, files):
    with tempfile.TemporaryDirectory() as tmp:
        write_files(tmp, [(path, "{}") for path in files])
        got = m.resolve_transcript(cwd, session_id, tmp)
        relative = os.path.relpath(got, tmp) if got else None
    return {"fn": "resolve_transcript", "name": name,
            "input": {"cwd": cwd, "session_id": session_id, "files": files},
            "got": relative}


GOLDEN = [
    candidate_case("candidate:idle-headless", [
        ("a.json", {"sessionId": "s-idle", "entrypoint": "sdk-cli", "status": "idle"})]),
    candidate_case("candidate:tab-excluded", [
        ("a.json", {"sessionId": "s-tab", "entrypoint": "cli", "status": "idle"})]),
    candidate_case("candidate:busy-old-stamp", [
        ("a.json", {"sessionId": "s-busy", "entrypoint": "sdk-cli", "status": "busy",
                    "statusUpdatedAt": 1797845200000})]),
    candidate_case("candidate:busy-future-stamp", [
        ("a.json", {"sessionId": "s-recent", "entrypoint": "sdk-cli", "status": "busy",
                    "statusUpdatedAt": 1797847100000})]),
    candidate_case("candidate:busy-no-stamp", [
        ("a.json", {"sessionId": "s-nostamp", "entrypoint": "sdk-cli", "status": "busy"})]),
    candidate_case("candidate:no-session-id", [
        ("a.json", {"entrypoint": "sdk-cli", "status": "idle"})]),
    candidate_case("candidate:duplicate-id", [
        ("a.json", {"sessionId": "s-dup", "entrypoint": "sdk-cli", "status": "idle"}),
        ("b.json", {"sessionId": "s-dup", "entrypoint": "sdk-cli", "status": "idle"})]),
    candidate_case("candidate:malformed-file", [
        ("a.json", "{not json"),
        ("b.json", {"sessionId": "s-ok", "entrypoint": "sdk-cli", "status": "idle"})]),
    candidate_case("candidate:status-missing-old-stamp", [
        ("a.json", {"sessionId": "s-nostatus", "entrypoint": "sdk-cli",
                    "statusUpdatedAt": 1797845200000})]),
    candidate_case("candidate:sorted-order", [
        ("b.json", {"sessionId": "s-b", "entrypoint": "sdk-cli", "status": "idle"}),
        ("a.json", {"sessionId": "s-a", "entrypoint": "sdk-cli", "status": "idle"})]),
    registry_case("registry:two-records", [
        ("a.json", {"sessionId": "s1", "pid": 1}),
        ("b.json", {"sessionId": "s1", "pid": 2}),
        ("c.json", {"sessionId": "other", "pid": 3})], "s1"),
    registry_case("registry:malformed-skipped", [
        ("a.json", "{not json"),
        ("b.json", {"sessionId": "s1", "pid": 1})], "s1"),
    registry_case("registry:none", [
        ("a.json", {"sessionId": "other", "pid": 1})], "s1"),
    transcript_case("transcript:derived-exists", "/a/b.c", "sid1", ["-a-b-c/sid1.jsonl"]),
    transcript_case("transcript:glob-fallback", "/a/b.c", "sid2", ["other/sid2.jsonl"]),
    transcript_case("transcript:none", "/a/b.c", "sid3", []),
    transcript_case("transcript:glob-metachar-bracket", "/a/b.c", "sid[1", ["other/sid[1.jsonl"]),
    transcript_case("transcript:glob-metachar-star-no-match", "/a/b.c", "sid*",
                    ["other/sid-other.jsonl"]),
    transcript_case("transcript:glob-metachar-star-literal", "/a/b.c", "sid*",
                    ["other/sid*.jsonl"]),
    registry_case("registry:trailing-data-skipped", [
        ("a.json", '{"sessionId": "s1"}{}'),
        ("b.json", {"sessionId": "s1", "pid": 1})], "s1"),
]

HELD_OUT = [
    candidate_case("candidate:idle-with-stamp", [
        ("a.json", {"sessionId": "s-idle-stamp", "entrypoint": "sdk-cli", "status": "idle",
                    "statusUpdatedAt": 1797847100000})]),
    candidate_case("candidate:entrypoint-missing", [
        ("a.json", {"sessionId": "s-noep", "status": "idle"})]),
    registry_case("registry:two-of-three-match", [
        ("a.json", {"sessionId": "s1", "pid": 1}),
        ("b.json", {"sessionId": "s2", "pid": 2}),
        ("c.json", {"sessionId": "s1", "pid": 3})], "s1"),
    transcript_case("transcript:derived-preferred-over-glob", "/a/b.c", "sid1",
                    ["-a-b-c/sid1.jsonl", "other/sid1.jsonl"]),
    registry_case("registry:trailing-junk-skipped", [
        ("a.json", '{"sessionId": "s1"}junk'),
        ("b.json", {"sessionId": "s1", "pid": 1})], "s1"),
]


def main():
    with open(os.path.join(HERE, "registry_golden.jsonl"), "w", encoding="utf-8") as handle:
        for row in GOLDEN:
            handle.write(json.dumps(row, sort_keys=True) + "\n")
    with open(os.path.join(HERE, "registry_held_out.json"), "w", encoding="utf-8") as handle:
        json.dump(HELD_OUT, handle, sort_keys=True)
        handle.write("\n")
    print("registry golden: %d cases, held_out: %d cases" % (len(GOLDEN), len(HELD_OUT)))


if __name__ == "__main__":
    main()
