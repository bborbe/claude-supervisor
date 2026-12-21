#!/usr/bin/env python3
"""Capture the `scripts/ownership-claim.py` CLI parity fixture from the Python.

Run from the repo root, with `scripts/ownership-claim.py` still present:

    python3 pkg/ownershipclaim/testdata/capture_ownership_claim.py

Writes `golden.jsonl` (the fixture table the Go parity test replays) and
`held_out.json` (cases kept out of the golden table so a fixture-keyed stub
cannot pass) beside this script. Each case runs the reference script in a temp
directory with `SUPERVISOR_OWNERSHIP_CLAIMS` and `HOME` pinned, and records
argv, env, the claims seed, the registry session ids, the script's exit code,
stdout, stderr and resulting claims store (a `claimed_at` the case itself wrote
is normalised to `<now>` so the Go test can compare against its fixed clock).
"""
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "ownership-claim.py")


def entry(session, manager, note, claimed_at="2026-12-20T09:00:00Z"):
    return {"session": session, "manager": manager, "note": note, "claimed_at": claimed_at}


def store(claims):
    return {"version": 1, "claims": claims}


def run_case(case):
    name, argv, env, seed, registry = case
    with tempfile.TemporaryDirectory(prefix="ownership-claim-parity-") as tmp:
        home = os.path.join(tmp, "home")
        claims_path = os.path.join(tmp, "state", "ownership-claims.json")
        if seed is not None:
            os.makedirs(os.path.dirname(claims_path), exist_ok=True)
            with open(claims_path, "w", encoding="utf-8") as handle:
                json.dump(seed, handle, indent=2, sort_keys=True)
        if registry is not None:
            sessions_dir = os.path.join(home, ".claude", "sessions")
            os.makedirs(sessions_dir, exist_ok=True)
            for sid in registry:
                with open(os.path.join(sessions_dir, sid + ".json"), "w",
                          encoding="utf-8") as handle:
                    json.dump({"sessionId": sid, "pid": 1}, handle)
        proc_env = {
            "PATH": os.environ.get("PATH", ""),
            "HOME": home,
            "SUPERVISOR_OWNERSHIP_CLAIMS": claims_path,
        }
        proc_env.update(env or {})
        proc = subprocess.run([sys.executable, SCRIPT] + argv,
                              capture_output=True, text=True, env=proc_env)
        after = None
        if os.path.exists(claims_path):
            with open(claims_path, encoding="utf-8") as handle:
                after = json.load(handle)
            seeded = set()
            for value in (seed or {}).get("claims", {}).values():
                if isinstance(value, dict) and isinstance(value.get("claimed_at"), str):
                    seeded.add(value["claimed_at"])
            for value in after.get("claims", {}).values():
                if (isinstance(value, dict)
                        and isinstance(value.get("claimed_at"), str)
                        and value["claimed_at"] not in seeded):
                    value["claimed_at"] = "<now>"
        return {"name": name, "argv": argv, "env": env or {}, "claims_seed": seed,
                "registry": registry, "exit": proc.returncode, "stdout": proc.stdout,
                "stderr": proc.stderr, "claims_after": after}


GOLDEN = [
    ("claim:new", ["claim", "--session", "sess-aaa", "--manager", "manager-alpha-123",
                   "--note", "taking it over"], None, store({}), ["manager-alpha-123"]),
    ("claim:reclaim-own-refreshes-note",
     ["claim", "--session", "sess-bbb", "--manager", "manager-alpha-123",
      "--note", "  updated   reason "],
     None, store({"sess-bbb": entry("sess-bbb", "manager-alpha-123", "old note")}),
     ["manager-alpha-123"]),
    ("claim:held-by-live-manager",
     ["claim", "--session", "sess-ccc", "--manager", "manager-beta-456", "--note", "mine now"],
     None, store({"sess-ccc": entry("sess-ccc", "manager-alpha-123", "note")}),
     ["manager-alpha-123", "manager-beta-456"]),
    ("claim:held-registry-unreadable",
     ["claim", "--session", "sess-ddd", "--manager", "manager-beta-456", "--note", "mine now"],
     None, store({"sess-ddd": entry("sess-ddd", "manager-alpha-123", "note")}), None),
    ("claim:takeover-dead-holder",
     ["claim", "--session", "sess-eee", "--manager", "manager-beta-456", "--note", "new owner"],
     None, store({"sess-eee": entry("sess-eee", "manager-dead-999", "old")}),
     ["manager-beta-456"]),
    ("claim:no-manager-id", ["claim", "--session", "sess-fff", "--note", "no manager"],
     None, store({}), ["manager-alpha-123"]),
    ("claim:manager-from-env", ["claim", "--session", "sess-ggg", "--note", "via env"],
     {"CLAUDE_CODE_SESSION_ID": "manager-env-777"}, store({}), ["manager-env-777"]),
    ("claim:malformed-entry-treated-as-absent",
     ["claim", "--session", "sess-hhh", "--manager", "manager-alpha-123"],
     None, {"version": 1, "claims": {"sess-hhh": "garbage"}}, ["manager-alpha-123"]),
    ("release:existing", ["release", "--session", "sess-iii"], None,
     store({"sess-iii": entry("sess-iii", "manager-alpha-123", "note")}),
     ["manager-alpha-123"]),
    ("release:absent", ["release", "--session", "sess-jjj"], None, store({}),
     ["manager-alpha-123"]),
    ("list:empty", ["list"], None, store({}), ["manager-alpha-123"]),
    ("list:mixed", ["list"], None, store({
        "sess-b": entry("sess-b", "manager-alpha-123", "why b"),
        "sess-a": entry("sess-a", "manager-dead-999", ""),
        "sess-c": "not-a-dict",
        "sess-d": {"session": "sess-d", "note": "note d",
                   "claimed_at": "2026-12-19T00:00:00Z"},
    }), ["manager-alpha-123"]),
    ("list:registry-unreadable", ["list"], None,
     store({"sess-kkk": entry("sess-kkk", "manager-alpha-123", "note")}), None),
]

HELD_OUT = [
    ("claim:reclaim-with-empty-note-keeps-existing",
     ["claim", "--session", "sess-lll", "--manager", "manager-alpha-123", "--note", ""],
     None, store({"sess-lll": entry("sess-lll", "manager-alpha-123", "keep me")}),
     ["manager-alpha-123"]),
    ("claim:takeover-entry-without-manager",
     ["claim", "--session", "sess-mmm", "--manager", "manager-beta-456"], None,
     store({"sess-mmm": {"session": "sess-mmm", "note": "orphan",
                         "claimed_at": "2026-12-20T09:00:00Z"}}),
     ["manager-beta-456"]),
    ("list:null-manager-note-and-claimed-at", ["list"], None,
     store({"sess-nnn": {"manager": None, "note": None, "claimed_at": None}}), []),
    ("release:malformed-entry", ["release", "--session", "sess-ooo"], None,
     {"version": 1, "claims": {"sess-ooo": ["not", "dict"]}}, ["manager-alpha-123"]),
    ("claim:manager-from-CLAUDE_SESSION_ID",
     ["claim", "--session", "sess-ppp", "--note", "via legacy env"],
     {"CLAUDE_SESSION_ID": "manager-legacy-555"}, store({}), ["manager-legacy-555"]),
    ("claim:equals-flag-syntax",
     ["claim", "--session=sess-sss", "--manager=manager-alpha-123", "--note=equals form"],
     None, store({}), ["manager-alpha-123"]),
    ("list:numeric-values", ["list"], None, store({
        "sess-qqq": {"manager": "manager-alpha-123", "note": 12345, "claimed_at": 1.0},
        "sess-rrr": {"manager": "manager-dead-999", "note": 2.5, "claimed_at": 1.5},
        "sess-ttt": {"manager": "manager-alpha-123", "note": 0.0, "claimed_at": 0e0},
    }), ["manager-alpha-123"]),
]


def main():
    golden = [run_case(case) for case in GOLDEN]
    with open(os.path.join(HERE, "golden.jsonl"), "w", encoding="utf-8") as handle:
        for case in golden:
            handle.write(json.dumps(case, sort_keys=True) + "\n")
    held_out = [run_case(case) for case in HELD_OUT]
    with open(os.path.join(HERE, "held_out.json"), "w", encoding="utf-8") as handle:
        json.dump(held_out, handle, sort_keys=True)
        handle.write("\n")
    print("golden: %d cases, held_out: %d cases" % (len(golden), len(held_out)))


if __name__ == "__main__":
    main()
