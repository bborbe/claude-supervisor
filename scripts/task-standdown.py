#!/usr/bin/env python3
"""`task-standdown.py` — the task tier's deliberate-stop marker, and its only clear verb.

Why this exists
---------------
`/supervisor:stop` has always meant "stand this subject down" for a **manager**: it writes
`<branch>--<base>.stopped` into the liveness state dir, the keepalive reads `STOPPED` as
not-a-lapse, and only `--arm --resume` or `--clear-standdown` clears it. A **task** had no such tier. A worker
that ran `/supervisor:stop` either wrote nothing (`commands/stop.md` § `<constraints>`:
*"Write no page, and no state file except the stop marker"*) or — worse — fell through
step 2b's `(none recorded)` fallback onto its task's **goal** and stood down a goal
manager's loop it did not own.

The operator's ruling is the distinction the fleet must draw everywhere:

    "restart crashed session is fine … but session i want to stop"   and   "worker should work too"

So: **crashed → restart, stopped → never reopen**, uniformly.

Why frontmatter, and not the state file
---------------------------------------
The manager marker is a machine-local file keyed by a slug. The page field is the primary
task stop, for three reasons:

  * **A worker stopping itself must not write `sweep-gate/*.stopped`.** It must leave every
    manager's stand-down state byte-identical, so the self-stop limb writes the page field
    and nothing else. A `task--<slug>.stopped` file exists only when `/supervisor:stop` was
    run by name, and it is a record of that act — but claude-wrapper's flagged tick now
    reads it for every kind, so `--clear` must remove it as well as the page fields.
  * **Task titles collide across vaults.** `~/.claude/state` is per-user, not per-vault, so
    `<base_slug>` would let two same-titled tasks in different vaults share one marker —
    the exact reason `/supervisor:stop`'s own docs make `--vault` mandatory.
  * **The row is the record.** Both readers that must honour a stop (`open-queue.py`'s
    `guards()`, `worker-keepalive.py`'s park check) already hold the task's frontmatter and
    read nothing else. A page field is one read they already do.

`stopped: true` is a NEW key, and `status` is deliberately not reused: `hold`/`blocked`
already mean "blocked, wait of unknown length", and reclassifying a deliberate stop as a
blocker would make the two indistinguishable in every surface that reads `status`.

Written through `vault-cli task set`, never by editing the file — the same rule and the
same reason as `park-event.py`'s `park_event` key: the vault owns its own frontmatter, and
an unattended writer that bypasses the CLI is how a page ends up with a key no reader
expects. `park_event` also proves the CLI accepts an arbitrary key.

Usage
-----
    task-standdown.py --session <session-id> [--cwd <dir>]      stamp the anchored task
    task-standdown.py --clear --subject "<task>" [--vault <n>]  clear it (operator verb)

Output contract — one line on stdout, `<verdict>` TAB `<path-or-empty>`, where `<verdict>`:

  stopped      the anchored task was stamped `stopped: true` + `stop_date`
  cleared      both keys were removed, and the `task--<slug>.stopped` marker with them
  no-task      no task page carries this session id as `claude_session_id`
  handed-off   the id appears only in `metrics_sessions` — the session gave the task away,
               so it is not this session's to stop. ⚠️ NOT treated as `no-task`: a
               handed-off session that stamped the row would stop a task another session
               now owns.
  cannot-tell  the read failed (unreadable vault config, unresolvable name), or a
               `--clear` could not remove the stand-down marker — the row would still be
               held. ⚠️ Never collapsed into `no-task`: "no task claims me" and "I could
               not look" license opposite acts, and only one of them is a fact.
  ambiguous    the name matched more than one task; the candidates are on stderr

Exit codes: 0 for `stopped`/`cleared`, 1 for every refusal, 2 for usage.
"""
import argparse
import importlib.util
import json
import os
import subprocess
import sys
from datetime import datetime, timezone

HERE = os.path.dirname(os.path.abspath(__file__))

STOPPED = "stopped"
STOP_DATE = "stop_date"
# RUNNING is the preferred reopen signal the readers now honour: an explicit
# `running: false` retires the subject outright, and an explicit `true` outranks a
# stale marker. The stop path must WRITE it, or the field is dead on write and only
# the legacy markers ever decide.
RUNNING = "running"


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def vaults():
    """`[(name, realpath)]` for every configured vault, or `None` when unreadable.

    `None` is the third state. An empty list would read as "no vaults configured", which
    would turn every session into `no-task` — a false answer about a task that exists.
    """
    try:
        proc = subprocess.run(
            ["vault-cli", "--output", "json", "config", "list"],
            capture_output=True, text=True, timeout=15,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    if proc.returncode != 0:
        return None
    try:
        payload = json.loads(proc.stdout)
    except ValueError:
        return None
    if not isinstance(payload, list):
        return None
    out = []
    for entry in payload:
        if not isinstance(entry, dict):
            continue
        name = (entry.get("name") or "").strip()
        path = os.path.expanduser(entry.get("path") or "")
        if name and path:
            out.append((name, os.path.realpath(path)))
    return out or None


def vault_name_for(path, known):
    """The configured vault containing `path`, by longest matching root, or `None`."""
    real = os.path.realpath(path)
    best = None
    for name, root in known:
        if real == root or real.startswith(root + os.sep):
            if best is None or len(root) > len(best[1]):
                best = (name, root)
    return best[0] if best else None


def task_name(path):
    """The task's name — its filename stem.

    ⚠️ **`vault-cli task set` does not accept a path.** It joins its argument under the
    vault's `tasks_dir`, so an absolute path resolves to `<tasks_dir>/<absolute path>` and
    fails with *"find task file: … file not found"* (measured 2026-11-10). The stem plus
    `--vault` is unambiguous, and the vault name is always resolved here — a bare stem is
    the one form that collides across vaults.
    """
    return os.path.basename(path)[:-3] if path.endswith(".md") else os.path.basename(path)


def set_field(task, key, value, vault):
    """One `vault-cli task set`. Returns `None` on success, a reason string on failure."""
    cmd = ["vault-cli", "task", "set", task, key, value]
    if vault:
        cmd += ["--vault", vault]
    try:
        done = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return str(exc)
    if done.returncode != 0:
        detail = (done.stderr or done.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % done.returncode
    return None


def remove_field(task, key, vault):
    """Clear one field. `vault-cli task clear` is the repo's verb for this."""
    cmd = ["vault-cli", "task", "clear", task, key]
    if vault:
        cmd += ["--vault", vault]
    try:
        done = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return str(exc)
    if done.returncode != 0:
        detail = (done.stderr or done.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % done.returncode
    return None


def manager_liveness_script():
    """The `claude-wrapper` binary — the Go `manager-liveness` subcommand owns the
    stand-down marker's path. `CLAUDE_WRAPPER_BIN` is the test/host override."""
    return os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
        "/opt/homebrew/bin/claude-wrapper")


def clear_state_marker(task):
    """Remove `task--<slug>.stopped` via the script that owns its path.

    `None` on success, a reason string on failure. The marker exists only when
    `/supervisor:stop` ran by name; the self-stop limb never writes it. The path is never
    re-composed here — `--clear-standdown` resolves the prefixed record and its legacy
    twin, which a local `<branch>--<slug>` guess would miss.

    ⚠️ The marker is keyed by SLUG, not by vault. Clearing lifts every twin of the slug —
    including a same-titled task in another vault, and a legacy unprefixed `<slug>.stopped`
    that may have been written for a goal or topic of that name. That is the accepted cost
    of a machine-local marker file, and the reason the page field stays the primary stop.
    """
    cmd = [manager_liveness_script(), "manager-liveness",
           "--clear-standdown", "--subject", task, "--branch", "task"]
    try:
        done = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return str(exc)
    if done.returncode != 0:
        detail = (done.stderr or done.stdout or "").strip().splitlines()
        return detail[-1] if detail else "exit %d" % done.returncode
    return None


def now_iso():
    """RFC3339 with the local offset — the shape `vault-cli` writes for a datetime."""
    return datetime.now(timezone.utc).astimezone().isoformat(timespec="seconds")


def write_vault(explicit, path, known):
    """`(vault, reason)` — which vault to write the stem under, or why not.

    ⚠️ **`--vault` must agree with the path's own vault, and an earlier version let it
    silently override.** The stem is written through `vault-cli task set`, which resolves
    it against the vault it is *given* — so a page resolved in vault A plus `--vault B`
    would write B's same-titled task, a wrong-target write reached through the very flag
    meant to prevent one. A disagreement is `cannot-tell`, not a preference.
    """
    resolved = vault_name_for(path, known)
    if explicit:
        if resolved and resolved != explicit:
            return "", (
                "%s belongs to vault %r but --vault names %r; refusing to write a stem "
                "into the wrong vault" % (path, resolved, explicit)
            )
        return explicit, ""
    if not resolved:
        # ⚠️ **Never hand `vault-cli` a bare stem.** It resolves the stem against its
        # *configured default* vault, so a page this process could not attribute would be
        # written into a same-titled task in a different vault — a silent wrong-target
        # write, and exactly the failure the stem-plus-`--vault` rule exists to prevent.
        # An unattributable path is `cannot-tell`, never "the default is probably right".
        return "", (
            "cannot attribute %s to a configured vault; pass --vault (a bare stem would "
            "be written against vault-cli's default vault instead)" % path
        )
    return resolved, ""


def anchored_task(session_id, cwd, vault_root):
    """`(path, handed_off, reason)` for the task this session is anchored to.

    Delegates to `close-worker.py`'s `find_task` rather than re-deriving the join: that
    function is the repo's single `claude_session_id` reader, and a second copy is how the
    stop and the close would come to disagree about which task a session owns.
    """
    if not session_id:
        return "", False, "no session id given"
    close_worker = _load("close_worker", "close-worker.py")
    found = close_worker.find_task(session_id, cwd, vault_root)
    if found is None:
        return "", False, "no task claims this session"
    path, _fm, handed_off = found
    return path, handed_off, ""


def stamp(args):
    """Write the marker, resolving the task by session id or by name.

    ⚠️ **Both entry points reach this function.** The bare form passes `--session` (the
    caller's own anchor); the by-name form passes `--subject`, because
    `/supervisor:stop "<task>"` writes the `task--<base>.stopped` state marker and
    **neither `open-queue.py` nor `worker-keepalive.py` reads that file** — without this
    second write a task stopped by name was still reopened and resumed, which is the
    half-merge the by-name PR's own SC3 deferred to this change.
    """
    # ⚠️ **Read the vault list FIRST, before any resolution.** `close-worker.find_task()`
    # answers `None` for both "no task claims this session" and a failed read — its
    # `_vault_config()` returns `{}` on a non-zero exit, a timeout or an OSError — so a
    # resolution attempted while the config is unreadable renders `no-task`, the collapse
    # this module's own contract forbids. Checking here is what makes the third state
    # reachable on the session path at all.
    known = vaults()
    if known is None:
        print("cannot-tell\t")
        print(
            "vault-cli config list is unreadable — 'no task claims this session' would be "
            "indistinguishable from a failed read, so neither is claimed",
            file=sys.stderr,
        )
        return 1

    if args.subject.strip():
        path, ambiguous, degraded, reason = by_name(args.subject)
        if ambiguous:
            print("ambiguous\t")
            return 1
        if degraded:
            print("cannot-tell\t")
            print(reason, file=sys.stderr)
            return 1
        if not path:
            print("no-task\t")
            print(reason or "no task named %r" % args.subject, file=sys.stderr)
            return 1
        handed_off = False
    else:
        path, handed_off, reason = anchored_task(
            args.session, args.cwd or os.getcwd(), args.vault_path
        )
        if not path:
            print("no-task\t")
            print(reason or "no task claims this session", file=sys.stderr)
            return 1
        if handed_off:
            print("handed-off\t%s" % path)
            print(
                "this session handed the task off; its current owner holds it as "
                "claude_session_id — refusing to stop a task this session no longer owns",
                file=sys.stderr,
            )
            return 1

    vault, reason = write_vault(args.vault, path, known)
    if not vault:
        print("cannot-tell\t%s" % path)
        print(reason, file=sys.stderr)
        return 1
    name = task_name(path)

    # ⚠️ `running: false` is written FIRST. It is the key every current reader prefers,
    # so a `stopped: true` written before a FAILED `running` write would sit beside a
    # stale `running: true` that wins — the stop would report success and read as
    # running. Writing the operative key first makes a failure leave nothing behind.
    running_reason = set_field(name, RUNNING, "false", vault)
    if running_reason:
        print("cannot-tell\t%s" % path)
        print("could not write %s: %s" % (RUNNING, running_reason), file=sys.stderr)
        return 1
    reason = set_field(name, STOPPED, "true", vault)
    if reason:
        print("cannot-tell\t%s" % path)
        print("could not write %s: %s" % (STOPPED, reason), file=sys.stderr)
        return 1
    # The date is informational, so a failure here is reported and does not undo the stop:
    # `stopped` and `running` are the operative keys and every reader gates on them.
    date_reason = set_field(name, STOP_DATE, now_iso(), vault)
    if date_reason:
        print("stopped\t%s" % path)
        print(
            "⚠️ %s was not written (%s); %s stands and is what the readers honour"
            % (STOP_DATE, date_reason, STOPPED),
            file=sys.stderr,
        )
        return 0
    print("stopped\t%s" % path)
    return 0


def by_name(subject):
    """`(path, ambiguous, degraded, reason)` for a task resolved by NAME.

    Delegates to `resolve-task-file.py`, the repo's own "never guesses" resolver: zero
    hits or more than one inside the tier reached resolves nothing, and the colliding
    paths go to stderr. Shared by the by-name stamp and the `--clear` verb, so the two
    cannot disagree about which page a name means.

    ⚠️ **`degraded` is a returned flag, never inferred from the reason text.** The
    resolver's degraded reasons read *"vault-cli config list exited 2"*, *"timed out
    after 10s"*, *"not found on PATH"*, *"returned dict, not a list"* and *"yielded no
    usable vault"* — none of which contains "unreadable", so an earlier version that
    sniffed the string rendered `no-task` on a failed read, the exact collapse this
    module's contract forbids.
    """
    resolve = _load("resolve_task_file", "resolve-task-file.py")
    payload, degraded = resolve.vault_dirs()
    if degraded:
        return "", [], True, degraded
    path, ambiguous = resolve.resolve(subject, payload)
    if ambiguous:
        for candidate in ambiguous:
            print("AMBIGUOUS %s\t%s" % (subject, candidate), file=sys.stderr)
        return "", ambiguous, False, "ambiguous name"
    if not path:
        return "", [], False, "no task named %r" % subject
    return path, [], False, ""


def clear(args):
    """Clear the marker by NAME — the operator's verb, resolved by the repo's own rule."""
    known = vaults()
    if known is None:
        print("cannot-tell\t")
        print("vault-cli config list is unreadable", file=sys.stderr)
        return 1
    path, ambiguous, degraded, reason = by_name(args.subject)
    if ambiguous:
        print("ambiguous\t")
        return 1
    if degraded:
        print("cannot-tell\t")
        print(reason, file=sys.stderr)
        return 1
    if not path:
        print("no-task\t")
        print(reason, file=sys.stderr)
        return 1
    vault, reason = write_vault(args.vault, path, known)
    if not vault:
        print("cannot-tell\t%s" % path)
        print(reason, file=sys.stderr)
        return 1
    name = task_name(path)

    # RUNNING is cleared with the stop keys: absent `running` plus no marker is the
    # awake state, and leaving `running: false` behind would retire a subject the
    # operator just released.
    for key in (STOPPED, STOP_DATE, RUNNING):
        reason = remove_field(name, key, vault)
        # A key that is already absent is the state we want, so a refusal here is only a
        # failure when the field is still present afterwards — checked by re-reading.
        if reason:
            try:
                with open(path, encoding="utf-8") as handle:
                    text = handle.read()
            except OSError as exc:
                # ⚠️ Guarded: an unreadable page after a failed clear is `cannot-tell`,
                # never a traceback out of a verb whose whole contract is three verdicts.
                print("cannot-tell\t%s" % path)
                print("could not clear %s: %s; page unreadable (%s)" % (key, reason, exc),
                      file=sys.stderr)
                return 1
            if ("\n%s:" % key) in text:
                print("cannot-tell\t%s" % path)
                print("could not clear %s: %s" % (key, reason), file=sys.stderr)
                return 1
    # A `task--<slug>.stopped` marker written by `/supervisor:stop` is a consumer too:
    # claude-wrapper's flagged tick reads it for every kind, so clearing only the page
    # fields would leave the row held. Absent is the state we want, so the verb is
    # idempotent; a real failure is `cannot-tell`.
    reason = clear_state_marker(name)
    if reason:
        print("cannot-tell\t%s" % path)
        print("could not clear the stand-down marker: %s" % reason, file=sys.stderr)
        return 1
    print("cleared\t%s" % path)
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Stamp or clear the task-tier deliberate-stop marker"
    )
    parser.add_argument("--session", default="", help="the caller's session id (stamp)")
    parser.add_argument("--clear", action="store_true", help="clear the marker (operator verb)")
    parser.add_argument("--subject", default="",
                        help="task name — stamps it, or names the row to clear with --clear")
    parser.add_argument("--vault", default="", help="vault name (overrides path detection)")
    parser.add_argument("--vault-path", default=None,
                        help="vault root for the task lookup (default: derive from cwd)")
    parser.add_argument("--cwd", default=None, help="cwd for the task lookup")
    args = parser.parse_args(argv)

    if args.clear:
        if not args.subject.strip():
            parser.error("--clear needs --subject")
        return clear(args)
    if not args.session.strip() and not args.subject.strip():
        parser.error("one of --session, --subject or --clear is required")
    return stamp(args)


if __name__ == "__main__":
    sys.exit(main())
