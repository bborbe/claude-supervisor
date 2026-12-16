#!/usr/bin/env python3
"""`goal-standdown.py` — the goal tier's deliberate-stop page clear.

Why this exists
---------------
`/supervisor:stop <goal>` clears the page's `running` field so the flagged tick and the
by-name open read the goal as stopped. `running` is the key every current reader
prefers; a stop writes no `stopped`/`stop_date` field and no `.stopped` state file.

`manager-liveness --stop` records the `.reset` epoch the next arm consumes to start a
fresh cadence sample, and writes no `.stopped` marker. `--clear` removes the legacy
`stopped`/`stop_date`/`running` fields and any leftover `.stopped` marker.

Usage
-----
    goal-standdown.py --subject "<goal>" [--vault <name-or-path>]          clear running on the page
    goal-standdown.py --clear --subject "<goal>" [--vault <name-or-path>]  clear both, page and marker
    goal-standdown.py --check --subject "<goal>" [--vault <name-or-path>]  report, write nothing

`--vault` takes a registered vault NAME or its absolute path. `vault-cli` matches
`--vault` against a registry name only (and lowercases a path before matching), so a
path forwarded verbatim fails with `vault not found`; the path form is translated to
the registered name here, and refused with a usage error only when no registered vault
owns it.

Output — one line on stdout, `<verdict>` TAB `<name-or-empty>`:

  stopped      `running: false` written
  cleared      both keys removed, and the `<goal--slug>.stopped` marker with them
  would-stamp  `--check`: the goal is unstamped, a stamp would write `running: false`
  would-clear  `--check`: the goal is stamped, a clear would remove both keys and the marker
  no-goal      no goal named <subject> resolves in the vault
  ambiguous    the name matched more than one goal
  cannot-tell  the vault read or the write failed. ⚠️ Never collapsed into `no-goal`:
               "no such goal" and "I could not look" license opposite acts.

Exit codes: 0 for `stopped`/`cleared`/`would-stamp`/`would-clear`, 1 for every refusal,
2 for usage.
"""
import argparse
import json
import os
import subprocess
import sys

STOPPED = "stopped"
STOP_DATE = "stop_date"
# RUNNING is the preferred reopen signal the readers now honour: an explicit
# `running: false` retires the subject outright, and an explicit `true` outranks a
# stale marker. The stop path must WRITE it, or the field is dead on write and only
# the legacy markers ever decide.
RUNNING = "running"
TRUTHY = ("true", "yes", "1")
FALSY = ("false", "no", "0")


def run(cmd, timeout=60):
    """Run a command; `None` on an OSError or timeout, else the CompletedProcess."""
    try:
        return subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired):
        return None


def goals(vault):
    """`[name, ...]` for the vault's goals, or `None` when the list is unreadable.

    `None` is the third state. An empty list would read as "the vault has no goals",
    which would turn every name into `no-goal` — a false answer about a goal that exists.

    ⚠️ This list **omits a stopped goal by design** (`vault-cli`'s `stoppedAfterFlag`
    retires it), so it is the readability probe and the canonical-name source, never the
    only resolution source — see `_lookup`.
    """
    cmd = ["vault-cli", "goal", "list", "--output", "json"]
    if vault:
        cmd += ["--vault", vault]
    proc = run(cmd, timeout=30)
    if proc is None or proc.returncode != 0:
        return None
    try:
        payload = json.loads(proc.stdout)
    except ValueError:
        return None
    # `vault-cli goal list --output json` renders an empty result as `null`, not `[]`.
    # That is "no rows", not "could not look" — the command exited 0.
    if payload is None:
        return []
    if not isinstance(payload, list):
        return None
    names = []
    for entry in payload:
        if isinstance(entry, dict):
            name = (entry.get("name") or "").strip()
            if name:
                names.append(name)
    return names


def resolve(subject, names):
    """`(name, ambiguous, reason)` for the goal matching `subject`.

    Exact match first, then a case-insensitive pass. More than one match at either tier
    is `ambiguous` — never a first-wins guess, which would stamp the wrong page.
    """
    for match in (
        [n for n in names if n == subject],
        [n for n in names if n.lower() == subject.lower()],
    ):
        if len(match) == 1:
            return match[0], False, ""
        if len(match) > 1:
            return "", True, "ambiguous name"
    return "", False, "no goal named %r" % subject


def config_vaults():
    """`[(name, path), ...]` from `vault-cli config list --output json`, or `None`."""
    proc = run(["vault-cli", "config", "list", "--output", "json"], timeout=30)
    if proc is None or proc.returncode != 0:
        return None
    try:
        payload = json.loads(proc.stdout)
    except ValueError:
        return None
    if not isinstance(payload, list):
        return None
    vaults = []
    for entry in payload:
        if not isinstance(entry, dict):
            continue
        name = (entry.get("name") or "").strip()
        path = (entry.get("path") or "").strip()
        if name and path:
            vaults.append((name, path))
    return vaults


def resolve_vault(arg):
    """`(name, error)` — a registered name passes through; an absolute path maps to its name.

    `vault-cli` matches `--vault` against a registry NAME only (and lowercases a path
    before matching), so a path forwarded verbatim fails with `vault not found`. The path
    form is translated here rather than refused, and refused only when no registered
    vault owns that path.
    """
    if not arg:
        return "", None
    if not os.path.isabs(arg):
        return arg, None
    vaults = config_vaults()
    if vaults is None:
        return "", "cannot read `vault-cli config list`"
    target = os.path.realpath(arg)
    for name, path in vaults:
        if os.path.realpath(path) == target:
            return name, None
    return "", "no registered vault matches %r" % arg


def goal_show(subject, vault):
    """`(name, fields, ok)` for the goal matching `subject`.

    `goal show` resolves through the same `FindGoalByName` the writers use, so it sees a
    stopped goal that `goal list` hides. `ok` is False only when the read could not be
    performed; a readable vault with no match is `("", {}, True)`.
    """
    cmd = ["vault-cli", "goal", "show", subject]
    if vault:
        cmd += ["--vault", vault]
    proc = run(cmd, timeout=30)
    if proc is None:
        return "", {}, False
    if proc.returncode != 0:
        return "", {}, True
    name = ""
    fields = {}
    for index, line in enumerate((proc.stdout or "").strip().splitlines()):
        if ":" not in line:
            continue
        key, value = line.split(":", 1)
        key, value = key.strip(), value.strip()
        if index == 0 and key == "goal":
            name = value
            continue
        fields[key] = value
    return name, fields, True


def set_field(name, key, value, vault):
    """One `vault-cli goal set`. Returns `None` on success, a reason string on failure."""
    cmd = ["vault-cli", "goal", "set", name, key, value]
    if vault:
        cmd += ["--vault", vault]
    proc = run(cmd)
    if proc is None:
        return "timed out"
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % proc.returncode
    return None


def clear_field(name, key, vault):
    """Clear one field via `vault-cli goal clear`. Returns `None` on success."""
    cmd = ["vault-cli", "goal", "clear", name, key]
    if vault:
        cmd += ["--vault", vault]
    proc = run(cmd)
    if proc is None:
        return "timed out"
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % proc.returncode
    return None


def manager_liveness_script():
    """The `claude-wrapper` binary — the Go `manager-liveness` subcommand owns the
    stand-down marker's path. `CLAUDE_WRAPPER_BIN` is the test/host override."""
    return os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
        "/opt/homebrew/bin/claude-wrapper")


def clear_state_marker(name, branch):
    """Remove `<branch>--<slug>.stopped` via the script that owns its path.

    `None` on success, a reason string on failure. The path is never re-composed here:
    `manager-liveness --clear-standdown` resolves the prefixed record AND its legacy
    twin, which a local `<branch>--<slug>` guess would miss.

    ⚠️ The marker is keyed by SLUG, not by vault. Clearing lifts every twin of the slug —
    including a same-titled subject in another vault, and a legacy unprefixed
    `<slug>.stopped` that may have been written for a goal or topic of that name. That is
    the accepted cost of a machine-local marker file, and the reason the page field stays
    the primary stop.
    """
    proc = run([manager_liveness_script(), "manager-liveness",
                "--clear-standdown", "--subject", name, "--branch", branch], timeout=30)
    if proc is None:
        # `run()` collapses OSError and TimeoutExpired into None, so the message must
        # not claim a timeout: a missing or unexecutable sibling lands here too.
        return "could not run manager-liveness (missing, unexecutable or timed out)"
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % proc.returncode
    return None


def field_present(name, key, vault):
    """Whether `key` still resolves on the goal — the clear's own verification."""
    cmd = ["vault-cli", "goal", "get", name, key]
    if vault:
        cmd += ["--vault", vault]
    proc = run(cmd, timeout=30)
    return proc is not None and proc.returncode == 0


def _lookup(args):
    """`(name, ambiguous)` — printing the refusal verdict and returning `(None, ...)`.

    The vault list is read first so `cannot-tell` stays reachable: an unreadable list must
    never render as `no-goal`. When the list is readable but the name is absent, the goal
    may still exist — a stopped goal is omitted from `goal list` by design — so the
    fallback is `goal show`, which resolves through the same `FindGoalByName` the writers
    use.
    """
    names = goals(args.vault)
    if names is None:
        print("cannot-tell\t")
        print("vault-cli goal list is unreadable — 'no such goal' would be "
              "indistinguishable from a failed read", file=sys.stderr)
        return None, False
    name, ambiguous, reason = resolve(args.subject.strip(), names)
    if ambiguous:
        print("ambiguous\t")
        return None, True
    if not name:
        shown, _, ok = goal_show(args.subject.strip(), args.vault)
        if not ok:
            print("cannot-tell\t")
            print("vault-cli goal show is unreadable — 'no such goal' would be "
                  "indistinguishable from a failed read", file=sys.stderr)
            return None, False
        name = shown
    if not name:
        print("no-goal\t")
        print(reason, file=sys.stderr)
        return None, False
    return name, False


def stamp(args):
    name, _ = _lookup(args)
    if not name:
        return 1
    # `running: false` is the stop — the key every current reader prefers. No
    # `stopped`/`stop_date` field is written.
    running_reason = set_field(name, RUNNING, "false", args.vault)
    if running_reason:
        print("cannot-tell\t%s" % name)
        print("could not write %s: %s" % (RUNNING, running_reason), file=sys.stderr)
        return 1
    print("stopped\t%s" % name)
    return 0


def clear(args):
    name, _ = _lookup(args)
    if not name:
        return 1
    # RUNNING is cleared with the stop keys: absent `running` plus no marker is the
    # awake state, and leaving `running: false` behind would retire a subject the
    # operator just released.
    for key in (STOPPED, STOP_DATE, RUNNING):
        reason = clear_field(name, key, args.vault)
        # A key that is already absent is the state we want, so a refusal here is only a
        # failure when the field is still present afterwards — checked by re-reading.
        if reason and field_present(name, key, args.vault):
            print("cannot-tell\t%s" % name)
            print("could not clear %s: %s" % (key, reason), file=sys.stderr)
            return 1
    # The sweep-gate marker is a consumer as well as a record (claude-wrapper's flagged
    # tick reads it for every kind), so a clear that leaves it behind does not clear the
    # stand-down. Failure here is `cannot-tell`: the row would still be held.
    reason = clear_state_marker(name, "goal")
    if reason:
        print("cannot-tell\t%s" % name)
        print("could not clear the stand-down marker: %s" % reason, file=sys.stderr)
        return 1
    print("cleared\t%s" % name)
    return 0


def check(args):
    """Report what `stamp`/`clear` would do, writing nothing.

    The state comes from the same `goal show` read `_lookup` falls back to, so a
    `--check` cannot report a goal it did not resolve. A tool whose only mode is
    "mutate" turns a diagnostic into an outage; this is the read-only mode.
    """
    name, _ = _lookup(args)
    if not name:
        return 1
    _, fields, ok = goal_show(name, args.vault)
    if not ok:
        print("cannot-tell\t%s" % name)
        print("vault-cli goal show is unreadable — a verdict would be a guess",
              file=sys.stderr)
        return 1
    stamped = page_stopped(fields)
    print("%s\t%s" % ("would-clear" if stamped else "would-stamp", name))
    return 0


def page_stopped(fields):
    """Does the page read stopped? `running: false` is the stop signal; the legacy pair still counts.

    `running: true` wins over a stale `stopped: true`, matching the Go readers. A leftover
    `stop_date` counts too, so a partial clear is retried rather than skipped.
    """
    running = fields.get(RUNNING, "").strip().lower()
    if running in TRUTHY:
        return False
    return (
        fields.get(STOPPED, "").strip().lower() in TRUTHY
        or running in FALSY
        or bool(fields.get(STOP_DATE, "").strip())
    )


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Stamp or clear the goal-tier deliberate-stop marker"
    )
    parser.add_argument("--subject", default="", help="goal name")
    parser.add_argument(
        "--vault",
        default="",
        help="vault name or absolute path (default: vault-cli's)",
    )
    parser.add_argument("--clear", action="store_true", help="clear the marker")
    parser.add_argument(
        "--check",
        action="store_true",
        help="report what would be stamped or cleared; write nothing",
    )
    args = parser.parse_args(argv)

    if not args.subject.strip():
        parser.error("--subject is required")
    if args.check and args.clear:
        parser.error("--check and --clear are mutually exclusive")
    vault, error = resolve_vault(args.vault)
    if error:
        parser.error("--vault: %s" % error)
    args.vault = vault

    if args.check:
        return check(args)
    if args.clear:
        return clear(args)
    return stamp(args)


if __name__ == "__main__":
    sys.exit(main())
