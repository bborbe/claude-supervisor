#!/usr/bin/env python3
"""Capture the `scripts/ownership-claim.py` CLI parity fixture from the Python.

Run from the repo root, with `scripts/ownership-claim.py` still present:

    python3 pkg/ownershipclaim/testdata/capture_ownership_claim.py

Writes two files beside this script:

  * `golden.jsonl` — one JSON object per line, the fixture table the Go parity
    test replays: argv, env, the claims seed, the registry session ids, and the
    Python's own exit code, stdout, stderr and resulting claims store.
  * `held_out.json` — a JSON array of cases captured the same way, kept out of
    the golden table so a fixture-keyed stub that replays recorded outputs
    cannot pass.

Each case runs the reference script in a temp directory with
`SUPERVISOR_OWNERSHIP_CLAIMS` and `HOME` pinned. The `claimed_at` of an entry
the case itself writes is normalised to `<now>` so the Go test can compare the
store against its own fixed clock.

Source: scripts/ownership-claim.py at the commit recorded in README.md.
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
    return {"session": session, "manager": manager, "note": note,
            "claimed_at": claimed_at}


def seed_store(claims):
    return {"version": 1, "claims": claims}


def run_case(case):
    with tempfile.TemporaryDirectory(prefix="ownership-claim-parity-") as tmp:
        home = os.path.join(tmp, "home")
        claims_path = os.path.join(tmp, "state", "ownership-claims.json")
        seed = case["claims_seed"]
        if seed is not None:
            os.makedirs(os.path.dirname(claims_path), exist_ok=True)
            with open(claims_path, "w", encoding="utf-8") as handle:
                json.dump(seed, handle, indent=2, sort_keys=True)
        registry = case["registry"]
        if registry is not None:
            sessions_dir = os.path.join(home, ".claude", "sessions")
            os.makedirs(sessions_dir, exist_ok=True)
            for sid in registry:
                with open(os.path.join(sessions_dir, sid + ".json"), "w",
                          encoding="utf-8") as handle:
                    json.dump({"sessionId": sid, "pid": 1}, handle)
        env = {
            "PATH": os.environ.get("PATH", ""),
            "HOME": home,
            "SUPERVISOR_OWNERSHIP_CLAIMS": claims_path,
        }
        env.update(case.get("env", {}))
        proc = subprocess.run(
            [sys.executable, SCRIPT] + case["argv"],
            capture_output=True, text=True, env=env)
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
        return {
            "name": case["name"],
            "argv": case["argv"],
            "env": case.get("env", {}),
            "claims_seed": seed,
            "registry": registry,
            "exit": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "claims_after": after,
        }


GOLDEN = [
    {
        "name": "claim:new",
        "argv": ["claim", "--session", "sess-aaa", "--manager", "manager-alpha-123",
                 "--note", "taking it over"],
        "claims_seed": seed_store({}),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "claim:reclaim-own-refreshes-note",
        "argv": ["claim", "--session", "sess-bbb", "--manager", "manager-alpha-123",
                 "--note", "  updated   reason "],
        "claims_seed": seed_store({
            "sess-bbb": entry("sess-bbb", "manager-alpha-123", "old note"),
        }),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "claim:held-by-live-manager",
        "argv": ["claim", "--session", "sess-ccc", "--manager", "manager-beta-456",
                 "--note", "mine now"],
        "claims_seed": seed_store({
            "sess-ccc": entry("sess-ccc", "manager-alpha-123", "note"),
        }),
        "registry": ["manager-alpha-123", "manager-beta-456"],
    },
    {
        "name": "claim:held-registry-unreadable",
        "argv": ["claim", "--session", "sess-ddd", "--manager", "manager-beta-456",
                 "--note", "mine now"],
        "claims_seed": seed_store({
            "sess-ddd": entry("sess-ddd", "manager-alpha-123", "note"),
        }),
        "registry": None,
    },
    {
        "name": "claim:takeover-dead-holder",
        "argv": ["claim", "--session", "sess-eee", "--manager", "manager-beta-456",
                 "--note", "new owner"],
        "claims_seed": seed_store({
            "sess-eee": entry("sess-eee", "manager-dead-999", "old"),
        }),
        "registry": ["manager-beta-456"],
    },
    {
        "name": "claim:no-manager-id",
        "argv": ["claim", "--session", "sess-fff", "--note", "no manager"],
        "claims_seed": seed_store({}),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "claim:manager-from-env",
        "argv": ["claim", "--session", "sess-ggg", "--note", "via env"],
        "env": {"CLAUDE_CODE_SESSION_ID": "manager-env-777"},
        "claims_seed": seed_store({}),
        "registry": ["manager-env-777"],
    },
    {
        "name": "claim:malformed-entry-treated-as-absent",
        "argv": ["claim", "--session", "sess-hhh", "--manager", "manager-alpha-123"],
        "claims_seed": {"version": 1, "claims": {"sess-hhh": "garbage"}},
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "release:existing",
        "argv": ["release", "--session", "sess-iii"],
        "claims_seed": seed_store({
            "sess-iii": entry("sess-iii", "manager-alpha-123", "note"),
        }),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "release:absent",
        "argv": ["release", "--session", "sess-jjj"],
        "claims_seed": seed_store({}),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "list:empty",
        "argv": ["list"],
        "claims_seed": seed_store({}),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "list:mixed",
        "argv": ["list"],
        "claims_seed": seed_store({
            "sess-b": entry("sess-b", "manager-alpha-123", "why b"),
            "sess-a": entry("sess-a", "manager-dead-999", ""),
            "sess-c": "not-a-dict",
            "sess-d": {"session": "sess-d", "note": "note d",
                       "claimed_at": "2026-12-19T00:00:00Z"},
        }),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "list:registry-unreadable",
        "argv": ["list"],
        "claims_seed": seed_store({
            "sess-kkk": entry("sess-kkk", "manager-alpha-123", "note"),
        }),
        "registry": None,
    },
]

HELD_OUT = [
    {
        "name": "claim:reclaim-with-empty-note-keeps-existing",
        "argv": ["claim", "--session", "sess-lll", "--manager", "manager-alpha-123",
                 "--note", ""],
        "claims_seed": seed_store({
            "sess-lll": entry("sess-lll", "manager-alpha-123", "keep me"),
        }),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "claim:takeover-entry-without-manager",
        "argv": ["claim", "--session", "sess-mmm", "--manager", "manager-beta-456"],
        "claims_seed": seed_store({
            "sess-mmm": {"session": "sess-mmm", "note": "orphan",
                         "claimed_at": "2026-12-20T09:00:00Z"},
        }),
        "registry": ["manager-beta-456"],
    },
    {
        "name": "list:null-manager-note-and-claimed-at",
        "argv": ["list"],
        "claims_seed": seed_store({
            "sess-nnn": {"manager": None, "note": None, "claimed_at": None},
        }),
        "registry": [],
    },
    {
        "name": "release:malformed-entry",
        "argv": ["release", "--session", "sess-ooo"],
        "claims_seed": {"version": 1, "claims": {"sess-ooo": ["not", "dict"]}},
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "claim:manager-from-CLAUDE_SESSION_ID",
        "argv": ["claim", "--session", "sess-ppp", "--note", "via legacy env"],
        "env": {"CLAUDE_SESSION_ID": "manager-legacy-555"},
        "claims_seed": seed_store({}),
        "registry": ["manager-legacy-555"],
    },
    {
        "name": "claim:equals-flag-syntax",
        "argv": ["claim", "--session=sess-sss", "--manager=manager-alpha-123",
                 "--note=equals form"],
        "claims_seed": seed_store({}),
        "registry": ["manager-alpha-123"],
    },
    {
        "name": "list:numeric-values",
        "argv": ["list"],
        "claims_seed": seed_store({
            "sess-qqq": {"manager": "manager-alpha-123", "note": 12345,
                         "claimed_at": 1.0},
            "sess-rrr": {"manager": "manager-dead-999", "note": 2.5,
                         "claimed_at": 1.5},
            "sess-ttt": {"manager": "manager-alpha-123", "note": 0.0,
                         "claimed_at": 0e0},
        }),
        "registry": ["manager-alpha-123"],
    },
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
