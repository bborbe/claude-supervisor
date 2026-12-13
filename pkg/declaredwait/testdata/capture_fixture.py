#!/usr/bin/env python3
"""Capture the declared-wait parity fixture from the Python before it is deleted.

Run from the repo root, with `scripts/declared-wait.py` still present:

    python3 pkg/declaredwait/testdata/capture_fixture.py > pkg/declaredwait/testdata/cli_parity.jsonl

One JSON object per line. Each case writes its `files` into a fresh temp dir,
points ATTENTION_STATE_DIR at it, runs the script, and records the exit code,
stdout and stderr. The Go test replays every case and requires byte-identical
output after the two normalisations the fixture itself applies:

  - the temp dir becomes `<TMP>`;
  - a `--verdicts` age column becomes `<AGE>` (it is `(time.time() - ts) // 60`,
    which cannot be byte-stable).

Timestamps are chosen far in the past or far in the future so the verdict
(`declared` / `expired`) is stable for every run, not just today's clock.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "declared-wait.py")

#: 2100-01-01 — a render that is always "fresh".
FUTURE_TS = 4102444800
#: 2001-09-09 — a render that is always older than the default 1 h bound.
PAST_TS = 1000000000


def stop(ts, detail):
    return json.dumps({"event": "Stop", "ts": ts, "detail": detail})


def log(*lines):
    return "\n".join(lines) + "\n"


def case(name, argv, files=None, env=None):
    return {"name": name, "argv": argv, "files": files or {}, "env": env or {}}


DECLARED = {
    "aaaa1111.events.jsonl": log(
        stop(FUTURE_TS, "⏰ Ends: the pod exits (Monitor, id)"),
    ),
    "bbbb2222.events.jsonl": log(
        stop(FUTURE_TS, "⏰ Ends: card 3f2a1b9c answered"),
    ),
    "cccc3333.events.jsonl": log(
        stop(FUTURE_TS, "⚪ DONE — nothing declared"),
    ),
}

EXPIRED = {
    "dddd4444.events.jsonl": log(
        stop(PAST_TS, "⏰ Ends: the vendor replies"),
    ),
    "eeee5555.events.jsonl": log(
        stop(PAST_TS, "⏰ Ends: the release on 2099-12-31"),
    ),
}

CASES = [
    # --- default: the id list ------------------------------------------------
    case("list-empty", []),
    case("list-two", [], DECLARED),
    case("list-empty-json", ["--json"]),
    case("list-two-json", ["--json"], DECLARED),

    # --- --detail-json: one record per declaring session ---------------------
    case("detail-empty", ["--detail-json"]),
    case("detail-two", ["--detail-json"], DECLARED),
    case("detail-expired", ["--detail-json"], EXPIRED),
    case("detail-both", ["--detail-json"], {**DECLARED, **EXPIRED}),

    # --- --verdicts: TSV + summary on stderr ---------------------------------
    case("verdicts-empty", ["--verdicts"]),
    case("verdicts-two", ["--verdicts"], DECLARED),
    case("verdicts-expired", ["--verdicts"], EXPIRED),

    # --- flag precedence -----------------------------------------------------
    case("detail-json-wins-over-verdicts", ["--verdicts", "--detail-json"], DECLARED),
    case("verdicts-wins-over-json", ["--json", "--verdicts"], DECLARED),

    # --- env overrides -------------------------------------------------------
    case("max-age-zero-expires-everything", ["--detail-json"], DECLARED,
         {"SUPERVISOR_WAIT_MAX_AGE_S": "0"}),
    case("max-age-large-holds-everything", ["--detail-json"], EXPIRED,
         {"SUPERVISOR_WAIT_MAX_AGE_S": "999999999"}),
]


def run_case(c):
    tmp = tempfile.mkdtemp(prefix="declared-wait-fixture-")
    try:
        for name, content in c["files"].items():
            with open(os.path.join(tmp, name), "w", encoding="utf-8") as handle:
                handle.write(content)
        env = dict(os.environ)
        env["ATTENTION_STATE_DIR"] = tmp
        env.pop("SUPERVISOR_WAIT_MAX_AGE_S", None)
        env.update(c["env"])
        proc = subprocess.run(
            [sys.executable, SCRIPT] + c["argv"],
            capture_output=True, text=True, env=env, cwd=tmp, timeout=60,
        )
        return {
            "name": c["name"],
            "argv": c["argv"],
            "files": c["files"],
            "env": c["env"],
            "exit": proc.returncode,
            "stdout": normalise(tmp, proc.stdout),
            "stderr": normalise(tmp, proc.stderr),
        }
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def normalise(tmp, text):
    out = text.replace(tmp, "<TMP>")
    if "\t" in out:
        rows = []
        for line in out.split("\n"):
            parts = line.split("\t")
            if len(parts) == 5:
                parts[3] = "<AGE>"
                line = "\t".join(parts)
            rows.append(line)
        out = "\n".join(rows)
    return out


def main():
    for c in CASES:
        print(json.dumps(run_case(c), sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
