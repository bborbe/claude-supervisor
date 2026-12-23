#!/usr/bin/env python3
"""Capture the parity fixture for `task-claim` from the PYTHON, before it is deleted.

Two instruments are stubbed, and the stubbing is the interesting part:

  * `manager-for.py` is resolved as `<HERE>/manager-for.py`, where `HERE` is the
    script's OWN directory — an absolute sibling path with no environment override.
    So the script is COPIED into a temp dir beside a stub, which is the only way to
    drive the ownership rule deterministically.
  * `vault-cli` IS overridable (`SUPERVISOR_VAULT_CLI`) and takes a stub that exits
    with a chosen code, so the assignee-failure rollback can be captured.

The ledger lives at `$SUPERVISOR_TASK_CLAIMS`, one file per case, and the fixture
records it AFTER the run: the rollback branch is a claim that must be gone again,
and only the ledger shows whether it is.

The fixture has since dropped the rollback case and the `vault_cli_exit` field: a claim
no longer writes the task page. The captured script is deleted, so this stays as record.

Usage: python3 testdata/cmdhelpers/capture_batch16.py > testdata/cmdhelpers/task_claim.json
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "task-claim.py")

MANAGER_FOR_STUB = '''#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
goal = args[args.index("--goal") + 1]
answer = json.load(open(os.environ["STUB_MANAGERS"], encoding="utf-8"))
if goal not in answer:
    sys.stderr.write("no live manager for %s\\n" % goal)
    sys.exit(2)
print(json.dumps({"manager": answer[goal]}))
'''

VAULT_CLI_STUB = '''#!/bin/sh
exit "${STUB_VAULT_CLI_EXIT:-0}"
'''

VAULT = "/tmp/stubvault/private-personal"


def build_case(name, args, managers=None, seed=None, vault_cli_exit=0, held_out=False):
    root = tempfile.mkdtemp(prefix="taskclaim-")
    bindir = os.path.join(root, "bin")
    os.makedirs(bindir)
    shutil.copy(SCRIPT, os.path.join(bindir, "task-claim.py"))
    with open(os.path.join(bindir, "manager-for.py"), "w", encoding="utf-8") as handle:
        handle.write(MANAGER_FOR_STUB)
    vault_cli = os.path.join(bindir, "vault-cli")
    with open(vault_cli, "w", encoding="utf-8") as handle:
        handle.write(VAULT_CLI_STUB)
    os.chmod(vault_cli, 0o755)
    managers_path = os.path.join(root, "managers.json")
    with open(managers_path, "w", encoding="utf-8") as handle:
        json.dump(managers or {}, handle)
    ledger = os.path.join(root, "task-claims.json")
    if seed is not None:
        with open(ledger, "w", encoding="utf-8") as handle:
            json.dump(seed, handle)

    env = dict(os.environ)
    env["SUPERVISOR_TASK_CLAIMS"] = ledger
    env["SUPERVISOR_VAULT_CLI"] = vault_cli
    env["STUB_MANAGERS"] = managers_path
    env["STUB_VAULT_CLI_EXIT"] = str(vault_cli_exit)
    env.pop("CLAUDE_CODE_SESSION_ID", None)
    env.pop("CLAUDE_SESSION_ID", None)

    proc = subprocess.run(
        [sys.executable, os.path.join(bindir, "task-claim.py")] + args,
        capture_output=True, text=True, env=env,
    )
    after = None
    if os.path.exists(ledger):
        try:
            after = json.load(open(ledger, encoding="utf-8"))
        except ValueError:
            after = "UNPARSEABLE"

    case = {
        "name": name,
        "args": args,
        "managers": managers or {},
        "seed": seed,
        "vault_cli_exit": vault_cli_exit,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
        "ledger_after": after,
        "held_out": held_out,
    }
    shutil.rmtree(root, ignore_errors=True)
    return case


CLAIM = ["claim", "--vault", VAULT, "--task", "Some Task", "--manager", "Goal Manager",
         "--manager-session-id", "aaaa-1111", "--goal", "A Goal", "--round", "r-1"]

CASES = [
    build_case("claim an owned goal", CLAIM, managers={"A Goal": "Goal Manager"}),
    build_case("claim a goal owned by someone else", CLAIM,
               managers={"A Goal": "Other Manager"}),
    build_case("claim an unknown goal", CLAIM, managers={}),
    build_case("claim with an empty manager",
               ["claim", "--vault", VAULT, "--task", "Some Task", "--manager", "  ",
                "--goal", "A Goal", "--round", "r-1"],
               managers={"A Goal": "Goal Manager"}),
    build_case("a failed assignee write rolls the claim back", CLAIM,
               managers={"A Goal": "Goal Manager"}, vault_cli_exit=3),
    build_case("a claim takes over a different manager's entry", CLAIM,
               managers={"A Goal": "Goal Manager"},
               seed={"version": 1, "claims": {
                   "private-personal/Some Task": {"manager": "Old Manager",
                                                  "worker_session_id": "wwww-2222"}}}),
    build_case("start records the worker session",
               ["start", "--vault", VAULT, "--task", "Some Task",
                "--worker-session-id", "wwww-2222"],
               seed={"version": 1, "claims": {
                   "private-personal/Some Task": {"manager": "Goal Manager",
                                                  "worker_session_id": None}}}),
    build_case("start with no claim refuses",
               ["start", "--vault", VAULT, "--task", "Some Task",
                "--worker-session-id", "wwww-2222"]),
    build_case("release a held claim",
               ["release", "--vault", VAULT, "--task", "Some Task"],
               seed={"version": 1, "claims": {
                   "private-personal/Some Task": {"manager": "Goal Manager"}}}),
    build_case("release an absent claim is not an error",
               ["release", "--vault", VAULT, "--task", "Some Task"]),
    build_case("list an empty ledger", ["list"]),
    build_case("list renders every claim",
               ["list"],
               seed={"version": 1, "claims": {
                   "private-personal/Some Task": {"manager": "Goal Manager",
                                                  "worker_session_id": "wwww-2222",
                                                  "round": "r-1",
                                                  "claimed_at": "2026-12-13T10:00:00Z"}}}),
    build_case("list --json", ["list", "--json"],
               seed={"version": 1, "claims": {
                   "private-personal/Some Task": {"manager": "Goal Manager",
                                                  "worker_session_id": None,
                                                  "round": "r-1",
                                                  "claimed_at": "2026-12-13T10:00:00Z"}}}),
    build_case("claim with no manager session id records null",
               ["claim", "--vault", VAULT, "--task", "Some Task", "--manager", "Goal Manager",
                "--goal", "A Goal", "--round", "r-1"],
               managers={"A Goal": "Goal Manager"}, held_out=True),
    build_case("a vault path and a vault name key the same entry",
               ["claim", "--vault", "private-personal", "--task", "Some  Task ",
                "--manager", "Goal Manager", "--manager-session-id", "aaaa-1111",
                "--goal", "A Goal", "--round", "r-1"],
               managers={"A Goal": "Goal Manager"}),
]

# The broken-ledger case needs a file that is not a claims map; build it by hand.
root = tempfile.mkdtemp(prefix="taskclaim-bad-")
bindir = os.path.join(root, "bin")
os.makedirs(bindir)
shutil.copy(SCRIPT, os.path.join(bindir, "task-claim.py"))
with open(os.path.join(bindir, "manager-for.py"), "w", encoding="utf-8") as handle:
    handle.write(MANAGER_FOR_STUB)
vault_cli = os.path.join(bindir, "vault-cli")
with open(vault_cli, "w", encoding="utf-8") as handle:
    handle.write(VAULT_CLI_STUB)
os.chmod(vault_cli, 0o755)
ledger = os.path.join(root, "task-claims.json")
with open(ledger, "w", encoding="utf-8") as handle:
    handle.write("not json at all")
env = dict(os.environ)
env["SUPERVISOR_TASK_CLAIMS"] = ledger
env["SUPERVISOR_VAULT_CLI"] = vault_cli
env["STUB_MANAGERS"] = os.path.join(root, "managers.json")
with open(env["STUB_MANAGERS"], "w", encoding="utf-8") as handle:
    handle.write("{}")
proc = subprocess.run([sys.executable, os.path.join(bindir, "task-claim.py"), "list"],
                      capture_output=True, text=True, env=env)
CASES.append({
    "name": "an unparseable ledger refuses rather than reading as empty",
    "args": ["list"],
    "managers": {},
    "seed": None,
    "vault_cli_exit": 0,
    "stdout": proc.stdout,
    "stderr": proc.stderr.replace(ledger, "<LEDGER>"),
    "exit": proc.returncode,
    "ledger_after": "UNPARSEABLE",
})
shutil.rmtree(root, ignore_errors=True)

json.dump(CASES, sys.stdout, indent=2, ensure_ascii=False)
sys.stdout.write("\n")
